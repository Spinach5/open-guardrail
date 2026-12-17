package hookcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"mvdan.cc/sh/v3/syntax"

	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
)

type Action struct {
	Source           string `json:"source"`
	RepoID           string `json:"repoId"` // SHA-256 of the exact push URL. Never serialize the URL.
	BaseSHA          string `json:"baseSha"`
	SrcCommitSHA     string `json:"srcCommitSha"`
	DstRef           string `json:"dstRef"`
	Force            string `json:"force"`
	PackName         string `json:"packName"`
	PackDigest       string `json:"packDigest"`
	SpecDigest       string `json:"specDigest"`
	EvalConfigDigest string `json:"evalConfigDigest"`
	Fingerprint      string `json:"fingerprint"`
}

var remotePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

func gitOutput(repo string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	command.WaitDelay = time.Second
	var output, diagnostic boundedBuffer
	command.Stdout, command.Stderr = &output, &diagnostic
	if err := command.Run(); err != nil {
		return "", errors.New("cannot resolve Git operation context")
	}
	return strings.TrimSpace(output.String()), nil
}

func gitConfig(repo, key string) string {
	value, _ := gitOutput(repo, "config", "--get", key)
	return value
}

func gitBool(repo, key string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "git", "-C", repo, "config", "--type=bool", "--get", key)
	data, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return false, nil
		}
		return false, fmt.Errorf("cannot resolve Git boolean setting %s", key)
	}
	return strings.TrimSpace(string(data)) == "true", nil
}

func shellWords(command string) ([]string, bool, error) {
	var words []string
	var word strings.Builder
	quote := rune(0)
	escaped, active, complex := false, false, false
	for _, r := range command {
		if escaped {
			word.WriteRune(r)
			active, escaped = true, false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped, active = true, true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				if quote == '"' && (r == '$' || r == '`') {
					complex = true
				}
				word.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote, active = r, true
			continue
		}
		if strings.ContainsRune(";&|$`<>()\n\r", r) {
			complex = true
		}
		if unicode.IsSpace(r) {
			if active {
				words = append(words, word.String())
				word.Reset()
				active = false
			}
			continue
		}
		word.WriteRune(r)
		active = true
	}
	if escaped || quote != 0 {
		return words, true, errors.New("unclosed shell quote or escape")
	}
	if active {
		words = append(words, word.String())
	}
	return words, complex, nil
}

func looksLikePush(command string) bool {
	return shellMayPush(command, 0)
}

// The prefilter must not skip potential pushes hidden by shell syntax. Parse
// structure without evaluating expansions or invoking any subprocess;
// ResolvePush remains responsible for rejecting unsupported push grammar.
func shellMayPush(command string, depth int) bool {
	if depth >= 16 {
		return true
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return true
	}
	return fileMayPush(file, depth)
}

func fileMayPush(file *syntax.File, depth int) bool {
	matched := false
	syntax.Walk(file, func(node syntax.Node) bool {
		if matched {
			return false
		}
		if call, ok := node.(*syntax.CallExpr); ok {
			matched = callMayPush(call.Args, depth)
		}
		// Walk also finds commands inside subshells, substitutions and
		// redirections, but never interprets a quoted literal as a command.
		return !matched
	})
	return matched
}

func literalShellWord(parts []syntax.WordPart) (string, bool) {
	var value strings.Builder
	for _, part := range parts {
		switch part := part.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(part.Value, "\\*?[~") {
				return "", false
			}
			value.WriteString(part.Value)
		case *syntax.SglQuoted:
			if part.Dollar { // ANSI-C quoting requires expansion.
				return "", false
			}
			value.WriteString(part.Value)
		case *syntax.DblQuoted:
			literal, known := literalShellWord(part.Parts)
			if !known || part.Dollar {
				return "", false
			}
			value.WriteString(literal)
		default:
			return "", false
		}
	}
	return value.String(), true
}

func callMayPush(words []*syntax.Word, depth int) bool {
	if len(words) == 0 {
		return false
	}
	command, known := literalShellWord(words[0].Parts)
	if !known {
		return true // An expanded executable could itself be Git.
	}
	switch filepath.Base(command) {
	case "git":
		i := 1
		for i < len(words) {
			arg, known := literalShellWord(words[i].Parts)
			if !known || arg == "push" {
				return true
			}
			if arg == "-C" {
				i += 2
				continue
			}
			if arg == "--version" || arg == "--help" || arg == "-h" {
				return false
			}
			if strings.HasPrefix(arg, "-") {
				return true // Global options can define aliases or alter dispatch.
			}
			return !knownNonPushGitCommand(arg)
		}
		return false
	case "echo", "printf", ":":
		return false // Substitutions in arguments are visited separately.
	case "eval":
		var args []string
		for _, word := range words[1:] {
			arg, known := literalShellWord(word.Parts)
			if !known {
				return true
			}
			args = append(args, arg)
		}
		return shellMayPush(strings.Join(args, " "), depth+1)
	case "sh", "bash", "zsh":
		for i := 1; i < len(words); i++ {
			arg, known := literalShellWord(words[i].Parts)
			if !known {
				return true
			}
			if strings.HasPrefix(arg, "-") && strings.Contains(arg, "c") && i+1 < len(words) {
				script, known := literalShellWord(words[i+1].Parts)
				return !known || shellMayPush(script, depth+1)
			}
		}
	case "env", "command", "sudo", "nohup", "exec", "builtin":
		for i := 1; i < len(words); i++ {
			arg, known := literalShellWord(words[i].Parts)
			if !known {
				return true // A wrapper can select an expanded executable.
			}
			if filepath.Base(command) == "env" {
				script := ""
				if (arg == "-S" || arg == "--split-string") && i+1 < len(words) {
					script, known = literalShellWord(words[i+1].Parts)
				} else if strings.HasPrefix(arg, "--split-string=") {
					script = strings.TrimPrefix(arg, "--split-string=")
				}
				if !known || (script != "" && shellMayPush(script, depth+1)) {
					return true
				}
			}
			switch filepath.Base(arg) {
			case "git", "sh", "bash", "zsh", "eval", "env", "command", "sudo", "nohup", "exec", "builtin":
				return callMayPush(words[i:], depth)
			case "echo", "printf", ":":
				return false
			}
		}
		return false
	}
	// Keep recognizing Git nested in arbitrary executable wrappers, including
	// a shell wrapper with a command string. Never run the wrapper to inspect it.
	for i := 1; i < len(words); i++ {
		arg, known := literalShellWord(words[i].Parts)
		if !known {
			return true // An unknown wrapper may execute this expanded argument.
		}
		switch filepath.Base(arg) {
		case "git", "sh", "bash", "zsh", "eval", "env", "command", "sudo", "nohup", "exec", "builtin":
			if callMayPush(words[i:], depth) {
				return true
			}
		}
	}
	return false
}

// Only explicit built-in commands may bypass push resolution. An unknown
// command can be a configured alias or a git-* executable; never expand it to
// discover what it does. Keep this list bounded rather than trusting aliases.
func knownNonPushGitCommand(command string) bool {
	switch command {
	case "add", "apply", "archive", "blame", "branch", "cat-file", "check-attr",
		"check-ignore", "check-ref-format", "checkout", "cherry-pick", "clean", "clone",
		"commit", "config", "describe", "diff", "diff-files", "diff-index", "diff-tree",
		"fetch", "for-each-ref", "format-patch", "fsck", "gc", "grep", "help", "init",
		"log", "ls-files", "ls-remote", "ls-tree", "merge", "merge-base", "mv", "pull",
		"rebase", "reflog", "remote", "reset", "restore", "revert", "rev-list", "rev-parse",
		"rm", "shortlog", "show", "show-ref", "stash", "status", "switch", "symbolic-ref",
		"tag", "update-index", "update-ref", "version", "worktree", "write-tree":
		return true
	}
	return false
}

// ResolvePush deliberately supports a bounded shell/Git grammar. Unsupported
// push forms deny with a useful explicit-refspec command instead of guessing.
func ResolvePush(command, cwd string) (Action, string, bool, error) {
	if !looksLikePush(command) {
		return Action{}, "", false, nil
	}
	return resolveMatchedPush(command, cwd)
}

func resolveMatchedPush(command, cwd string) (Action, string, bool, error) {
	var action Action
	words, complex, err := shellWords(command)
	if err != nil || complex || len(words) < 2 || filepath.Base(words[0]) != "git" {
		return action, "", true, errors.New("split the push into one direct Git command; shell wrappers and compound pushes are unsupported")
	}
	i := 1
	for i < len(words) && words[i] == "-C" {
		if i+1 >= len(words) {
			return action, "", true, errors.New("git -C requires a directory")
		}
		if filepath.IsAbs(words[i+1]) {
			cwd = words[i+1]
		} else {
			cwd = filepath.Join(cwd, words[i+1])
		}
		i += 2
	}
	if i >= len(words) || words[i] != "push" {
		return action, "", true, errors.New("unsupported Git subcommand or global option before push")
	}
	root, err := pack.ProjectRoot(cwd)
	if err != nil {
		return action, "", true, err
	}
	var positional []string
	force := []string{}
	noFollowTags, noSubmodules := false, false
	literal := false
	for _, arg := range words[i+1:] {
		if !literal && arg == "--" {
			literal = true
			continue
		}
		if !literal && strings.HasPrefix(arg, "-") {
			switch {
			case arg == "--no-follow-tags":
				noFollowTags = true
			case arg == "--recurse-submodules=no":
				noSubmodules = true
			case arg == "-f" || arg == "--force":
				force = append(force, "--force")
			case arg == "--force-with-lease" || strings.HasPrefix(arg, "--force-with-lease=") || arg == "--force-if-includes":
				force = append(force, arg)
			case arg == "-u" || arg == "--set-upstream" || arg == "-v" || arg == "--verbose" ||
				arg == "-q" || arg == "--quiet" || arg == "--porcelain" || arg == "--progress" ||
				arg == "--no-progress" || arg == "--no-verify" || arg == "--atomic" || arg == "--dry-run" || arg == "-n":
			default:
				return action, root, true, fmt.Errorf("unsupported push option %q; V1 permits one branch and one push URL", arg)
			}
			continue
		}
		positional = append(positional, arg)
	}
	if len(positional) > 2 {
		return action, root, true, errors.New("multiple refspecs are unsupported")
	}
	branch, _ := gitOutput(root, "symbolic-ref", "--quiet", "--short", "HEAD")
	remote := ""
	if len(positional) > 0 {
		remote = positional[0]
	} else {
		remote = gitConfig(root, "branch."+branch+".pushRemote")
		if remote == "" {
			remote = gitConfig(root, "remote.pushDefault")
		}
		if remote == "" {
			remote = gitConfig(root, "branch."+branch+".remote")
		}
		if remote == "" {
			remote = "origin"
		}
	}
	if !remotePattern.MatchString(remote) {
		return action, root, true, errors.New("V1 requires a named Git remote")
	}
	urls, err := gitOutput(root, "remote", "get-url", "--push", "--all", remote)
	if err != nil || urls == "" || strings.ContainsAny(urls, "\n\r\x00") {
		return action, root, true, errors.New("push remote must resolve to exactly one URL")
	}
	// Git also accepts SCP-style remotes and local paths, which are not URLs.
	if strings.Contains(urls, "://") {
		u, err := url.Parse(urls)
		if err != nil {
			// url.Parse errors can include the original URL and credentials.
			return action, root, true, errors.New("cannot parse Git push URL; check the URL syntax and percent encoding")
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return action, root, true, errors.New("Git push URLs with a query or fragment are unsupported")
		}
		if u.User != nil {
			if _, password := u.User.Password(); password || u.Scheme == "http" || u.Scheme == "https" {
				return action, root, true, errors.New("push URLs containing credentials are unsupported")
			}
		}
	}
	mirror, err := gitBool(root, "remote."+remote+".mirror")
	if err != nil {
		return action, root, true, err
	}
	if mirror {
		return action, root, true, errors.New("mirror-mode remotes are unsupported")
	}
	followTags, err := gitBool(root, "push.followTags")
	if err != nil {
		return action, root, true, err
	}
	if !noFollowTags && followTags {
		return action, root, true, errors.New("push.followTags can add unreviewed refs; use --no-follow-tags")
	}
	if !noSubmodules {
		mode := gitConfig(root, "push.recurseSubmodules")
		recursive, err := gitBool(root, "submodule.recurse")
		if err != nil {
			return action, root, true, err
		}
		if (mode != "" && mode != "no" && mode != "false") || recursive {
			return action, root, true, errors.New("recursive submodule pushes are unsupported; use --recurse-submodules=no")
		}
	}
	src, dst := "", ""
	if len(positional) == 2 {
		refspec := positional[1]
		if strings.HasPrefix(refspec, "+") {
			force = append(force, "+refspec")
			refspec = strings.TrimPrefix(refspec, "+")
		}
		var hasColon bool
		src, dst, hasColon = strings.Cut(refspec, ":")
		if strings.ContainsAny(refspec, "*^") || src == "" {
			return action, root, true, errors.New("wildcards, exclusions and deletion refspecs are unsupported")
		}
		if hasColon {
			if !strings.HasPrefix(dst, "refs/heads/") {
				resolved, err := resolveShortDestination(root, remote, urls, src, dst)
				if err != nil {
					return action, root, true, err
				}
				dst = resolved
			}
		} else {
			if value, _ := gitOutput(root, "config", "--get-all", "remote."+remote+".push"); value != "" {
				return action, root, true, errors.New("custom remote push mappings require an explicit <src>:refs/heads/<dst>")
			}
			resolved, err := gitOutput(root, "rev-parse", "--symbolic-full-name", src)
			if err != nil || !strings.HasPrefix(resolved, "refs/heads/") {
				return action, root, true, errors.New("source must be a local branch or use an explicit branch destination")
			}
			dst = resolved
		}
	} else {
		if branch == "" {
			return action, root, true, errors.New("implicit push requires a checked-out branch")
		}
		if value, _ := gitOutput(root, "config", "--get-all", "remote."+remote+".push"); value != "" {
			return action, root, true, errors.New("custom remote push mappings require an explicit single refspec")
		}
		mode := gitConfig(root, "push.default")
		if mode == "" {
			mode = "simple"
		}
		src, dst = "HEAD", "refs/heads/"+branch
		upstreamRemote := gitConfig(root, "branch."+branch+".remote")
		upstreamRef := gitConfig(root, "branch."+branch+".merge")
		switch mode {
		case "current":
		case "upstream":
			if upstreamRemote != remote || !strings.HasPrefix(upstreamRef, "refs/heads/") {
				return action, root, true, errors.New("cannot resolve a unique upstream destination")
			}
			dst = upstreamRef
		case "simple":
			if remote == upstreamRemote && upstreamRef != dst {
				return action, root, true, errors.New("upstream branch name differs; use an explicit single refspec")
			}
			if upstreamRemote == "" {
				return action, root, true, errors.New("implicit simple push requires an upstream; use an explicit single refspec")
			}
		default:
			return action, root, true, errors.New("push.default must be simple, current or upstream; use an explicit single refspec")
		}
	}
	if _, err := gitOutput(root, "check-ref-format", dst); err != nil {
		return action, root, true, errors.New("invalid destination branch ref")
	}
	head, err := gitOutput(root, "rev-parse", "--verify", "--end-of-options", src+"^{commit}")
	if err != nil || !commitPattern.MatchString(head) {
		return action, root, true, errors.New("source does not identify a commit")
	}
	candidates := []string{"refs/remotes/" + remote + "/" + strings.TrimPrefix(dst, "refs/heads/"),
		"refs/remotes/" + remote + "/HEAD", "refs/remotes/" + remote + "/main", "refs/remotes/" + remote + "/master",
		"refs/heads/main", "refs/heads/master"}
	base := ""
	for _, ref := range candidates {
		if value, err := gitOutput(root, "merge-base", ref, head); err == nil && commitPattern.MatchString(value) {
			base = value
			break
		}
	}
	if base == "" {
		return action, root, true, errors.New("cannot resolve a review base; fetch the destination or default branch first")
	}
	action = Action{Source: "scenario-pack-hook", RepoID: localdaemon.Digest([]byte(urls)),
		BaseSHA: base, SrcCommitSHA: head, DstRef: dst, Force: strings.Join(force, ",")}
	return action, root, true, nil
}

func bindAction(action Action, repo string, p *pack.Pack, specDigest string) (Action, error) {
	var selection pack.OCRSelection
	var err error
	if p.Manifest.Evaluator.Type == "ocr" {
		selection, err = pack.ReadOCRSelection(repo)
	}
	if err != nil {
		return action, err
	}
	return bindActionSelection(action, repo, p, specDigest, selection)
}

func bindActionSelection(action Action, repo string, p *pack.Pack, specDigest string, selection pack.OCRSelection) (Action, error) {
	action.PackName, action.PackDigest, action.SpecDigest = p.Manifest.Metadata.Name, p.Digest, specDigest
	// Hash exactly the selection snapshot supplied in evaluator Input.
	config, err := json.Marshal(struct {
		Evaluator pack.Evaluator
		Selection pack.OCRSelection
	}{p.Manifest.Evaluator, selection})
	if err != nil {
		return action, err
	}
	action.EvalConfigDigest = localdaemon.Digest(config)
	local, err := (&pack.Store{Repo: repo}).ProjectSpecDigest(p)
	if err != nil {
		return action, err
	}
	if local != specDigest {
		return action, errors.New("project Spec differs from the active Policy Revision; run hook eval to synchronize it")
	}
	action.Fingerprint = ""
	data, _ := json.Marshal(action)
	action.Fingerprint = localdaemon.Digest(data)
	return action, nil
}

// Match Git's branch inference only after checking actual advertised refs. Local
// tracking refs cannot rule out a same-name remote tag. Full refs remain offline.
func resolveShortDestination(repo, remote, pushURL, src, dst string) (string, error) {
	failure := errors.New("short push destination is ambiguous or unavailable; use <src>:refs/heads/<branch>")
	if dst == "" || strings.HasPrefix(dst, "refs/") {
		return "", failure
	}
	full := "refs/heads/" + dst
	if _, err := gitOutput(repo, "check-ref-format", full); err != nil {
		return "", failure
	}
	if mapping, _ := gitOutput(repo, "config", "--get-all", "remote."+remote+".push"); mapping != "" {
		return "", failure
	}
	source, err := gitOutput(repo, "rev-parse", "--symbolic-full-name", "--verify", "--end-of-options", src)
	if err != nil || !strings.HasPrefix(source, "refs/heads/") {
		return "", failure
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	refs, err := advertisedPushRefs(ctx, repo, pushURL, dst)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(refs, "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || !commitPattern.MatchString(fields[0]) || fields[1] != full {
			return "", failure
		}
	}
	return full, nil
}

// Network queries get their own budget. Never expose a remote URL, credentials,
// or raw Git stderr in an error returned to the host.
func advertisedPushRefs(ctx context.Context, repo, pushURL, dst string) (string, error) {
	command := exec.CommandContext(ctx, "git", "-C", repo, "ls-remote", "--refs", "--", pushURL, dst)
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	command.WaitDelay = time.Second
	var output, diagnostic boundedBuffer
	command.Stdout, command.Stderr = &output, &diagnostic
	if err := command.Run(); err != nil {
		return "", pushRefQueryError(ctx, diagnostic.String())
	}
	return strings.TrimSpace(output.String()), nil
}

func pushRefQueryError(ctx context.Context, diagnostic string) error {
	reason := "remote query failed (connectivity, access or remote configuration)"
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		reason = "remote query timed out"
	case errors.Is(ctx.Err(), context.Canceled):
		reason = "remote query cancelled"
	default:
		text := strings.ToLower(diagnostic)
		if strings.Contains(text, "authentication failed") || strings.Contains(text, "permission denied") ||
			strings.Contains(text, "could not read username") || strings.Contains(text, "terminal prompts disabled") {
			reason = "remote authentication or authorization failed"
		}
	}
	return fmt.Errorf("cannot resolve short push destination: %s; use <src>:refs/heads/<branch>", reason)
}
