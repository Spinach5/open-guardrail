package hookcmd

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alibaba/open-guardrail/internal/localdaemon"
)

func TestGitOutputLimitCannotBeBypassedByCopyFastPaths(t *testing.T) {
	var output boundedBuffer
	if _, err := io.Copy(&output, strings.NewReader(strings.Repeat("x", (1<<20)+1))); err == nil {
		t.Fatal("io.Copy bypassed the Git command output limit")
	}
	if len(output.String()) > 1<<20 {
		t.Fatal("oversized Git output was retained")
	}
}

func gitFixture(t *testing.T) (string, string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := t.TempDir()
	gitTest(t, repo, "init", "-q", "--initial-branch=main")
	gitTest(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	base := gitTest(t, repo, "rev-parse", "HEAD")
	gitTest(t, repo, "remote", "add", "origin", "https://example.invalid/repo.git")
	gitTest(t, repo, "update-ref", "refs/remotes/origin/main", base)
	gitTest(t, repo, "switch", "-q", "-c", "feature")
	gitTest(t, repo, "commit", "-q", "--allow-empty", "-m", "feature")
	head := gitTest(t, repo, "rev-parse", "HEAD")
	return repo, base, head
}

func gitTest(t *testing.T, repo string, args ...string) string {
	t.Helper()
	all := append([]string{"-C", repo, "-c", "core.hooksPath=" + os.DevNull, "-c", "commit.gpgsign=false",
		"-c", "user.name=ScenarioPack Test", "-c", "user.email=scenario@example.invalid"}, args...)
	output, err := exec.Command("git", all...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s %v", args, output, err)
	}
	return strings.TrimSpace(string(output))
}

func TestPushBindsActualSourceAndRejectsExtraEffects(t *testing.T) {
	repo, base, head := gitFixture(t)
	gitTest(t, repo, "branch", "other", base)
	action, root, matched, err := ResolvePush("git push origin other:refs/heads/main", repo)
	if err != nil || !matched || root == "" || action.SrcCommitSHA != base || action.SrcCommitSHA == head {
		t.Fatalf("wrong push source: %+v root=%s matched=%v err=%v", action, root, matched, err)
	}
	for _, command := range []string{`'git' "push" origin other:refs/heads/main`, `g'it' pu'sh' origin other:refs/heads/main`} {
		if action, _, matched, err := ResolvePush(command, repo); !matched || err != nil || action.SrcCommitSHA != base {
			t.Fatalf("literal quoted push was not resolved: %s matched=%v err=%v", command, matched, err)
		}
	}
	for _, command := range []string{
		"git push --all origin", "git push --tags origin", "git push origin :refs/heads/main",
		"git push origin feature:refs/heads/main other:refs/heads/other",
		"git push origin feature:refs/heads/main && echo finished",
		"sh -c 'git push origin feature'", "git push --follow-tags origin feature",
		"echo $(git push origin feature)", "echo \"$(git push origin feature)\"",

		"timeout 30 git push origin feature", "nice -n 5 git push origin feature",
		"time git push origin feature", "stdbuf -oL git push origin feature",
		"setsid git push origin feature", "custom-wrapper git push origin feature",
		"GIT_DIR=.git git push origin feature", "MODE=ci GIT_DIR=.git git push origin feature",
		"MODE=ci timeout 30 git -C . push origin feature",
		"git -c core.hooksPath=/dev/null push origin feature:refs/heads/main",
		"git -c alias.pp=push pp", "git pp", "git -C . pp",
	} {
		if _, _, matched, err := ResolvePush(command, repo); !matched || err == nil {
			t.Fatalf("unsupported push was not blocked: %s (matched=%v err=%v)", command, matched, err)
		}
	}
	gitTest(t, repo, "config", "push.followTags", "true")
	if _, _, _, err := ResolvePush("git push origin feature:refs/heads/main", repo); err == nil {
		t.Fatal("implicit follow-tags behavior was accepted")
	}
	if _, _, _, err := ResolvePush("git push --no-follow-tags origin feature:refs/heads/main", repo); err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "remote", "set-url", "--add", "--push", "origin", "https://example.invalid/one.git")
	gitTest(t, repo, "remote", "set-url", "--add", "--push", "origin", "https://example.invalid/two.git")
	if _, _, _, err := ResolvePush("git push --no-follow-tags origin feature:refs/heads/main", repo); err == nil {
		t.Fatal("multiple push URLs were accepted")
	}
}

func TestPushAllowsSSHUsernameWithoutPassword(t *testing.T) {
	repo, _, _ := gitFixture(t)
	const remote = "ssh://git@example.invalid/project.git"
	gitTest(t, repo, "config", "remote.origin.pushurl", remote)
	action, _, matched, err := ResolvePush("git push origin feature:refs/heads/main", repo)
	if err != nil || !matched || action.RepoID != localdaemon.Digest([]byte(remote)) {
		t.Fatalf("expected a push bound to the SSH URL digest, got matched=%v err=%v", matched, err)
	}
}

func TestPushRejectsSensitiveURLsWithoutEchoingThem(t *testing.T) {
	repo, _, _ := gitFixture(t)
	for _, tc := range []struct{ remote, reason string }{
		{"https://private-value@example.invalid/project.git", "credentials"},
		{"ssh://git:private-value@example.invalid/project.git", "credentials"},
		{"https://example.invalid/project.git?token=private-value", "query or fragment"},
		{"https://example.invalid/project.git#private-value", "query or fragment"},
		{"https://private-value%zz@example.invalid/project.git", "cannot parse Git push URL"},
	} {
		gitTest(t, repo, "config", "remote.origin.pushurl", tc.remote)
		_, _, matched, err := ResolvePush("git push origin feature:refs/heads/main", repo)
		if !matched || err == nil || strings.Contains(err.Error(), "private-value") {
			t.Fatal("sensitive push URL was accepted or echoed")
		}
		if !strings.Contains(err.Error(), tc.reason) {
			t.Fatalf("expected a redacted diagnostic about %q", tc.reason)
		}
	}
}

func TestUnprotectedCommandDoesNotNeedRepositoryOrService(t *testing.T) {
	for _, command := range []string{"echo ordinary command", "echo 'git push'", "echo git push",
		"printf '%s' 'git push'", ": git push", "MODE=ci echo git push", "git log --grep push",
		`git log --grep "$query"`, `(git log --grep push)`, `git -C "$repo" status`,
		`echo '$(git push origin feature)'`, `(echo 'git push')`, `bash -c 'echo git push'`,
		`printf '%s' 'git "$verb"'`, `echo "$verb"`, `# git push origin feature`,
		`command git log --grep "$query"`, `env MODE=ci git status`, `env -S 'echo git push'`,
		`git --version`, `git --help`, `git config alias.pp 'push origin main'`,
	} {
		if err := checkAction(t.Context(), &options{}, command, filepath.Join(t.TempDir(), "missing"), "Bash"); err != nil {
			t.Fatalf("unprotected command was intercepted: %s: %v", command, err)
		}
	}
}

func TestAmbiguousPushSyntaxIsRejectedBeforeGitOrServiceAccess(t *testing.T) {
	for _, command := range []string{
		`(git push origin feature:refs/heads/main)`,
		`( ( git push origin feature:refs/heads/main ) )`,
		`git $'push' origin feature:refs/heads/main`,
		`git $'\x70ush' origin feature:refs/heads/main`,
		`$'git' push origin feature:refs/heads/main`,
		`verb=push; git "$verb" origin feature:refs/heads/main`,
		`git -C . "$verb" origin feature:refs/heads/main`,
		`git --no-pager "$verb" origin feature:refs/heads/main`,
		`git p${suffix} origin feature:refs/heads/main`,
		`echo "$(git "$verb" origin feature:refs/heads/main)"`,
		`printf '%s' "$(git $'push' origin feature:refs/heads/main)"`,
		`bash -c 'git "$verb" origin feature:refs/heads/main'`,
		`timeout 30 bash -c 'git "$verb" origin feature:refs/heads/main'`,
		`sh -c "$command"`, `eval 'git "$verb" origin feature:refs/heads/main'`,
		`"$git" "$verb" origin feature:refs/heads/main`,
		`command "$git" "$verb" origin feature:refs/heads/main`,
		`env "$git" "$verb" origin feature:refs/heads/main`,
		`sudo -- "$git" "$verb" origin feature:refs/heads/main`,
		`exec "$git" "$verb" origin feature:refs/heads/main`,
		`timeout 30 command "$git" "$verb" origin feature:refs/heads/main`,
		`env -S 'git push origin feature:refs/heads/main'`,
		`env --split-string='git push origin feature:refs/heads/main'`,
		`cmd='git push origin feature:refs/heads/main'; timeout 30 $cmd`,
		`timeout 30 "$cmd" origin feature:refs/heads/main`,
		`nice -n 5 $cmd`, `custom-wrapper $cmd`, `ls $dir`,
	} {
		t.Run(command, func(t *testing.T) {
			_, _, matched, err := ResolvePush(command, filepath.Join(t.TempDir(), "missing"))
			if !matched || err == nil || !strings.Contains(err.Error(), "split the push") {
				t.Fatalf("ambiguous push was not rejected at syntax validation: matched=%v err=%v", matched, err)
			}
			if err := checkAction(t.Context(), &options{}, command, filepath.Join(t.TempDir(), "missing"), "Bash"); err == nil {
				t.Fatal("prefilter allowed the ambiguous push")
			}
		})
	}
}

func TestConfiguredPushAliasesAreNotExpandedOrAllowed(t *testing.T) {
	repo, _, _ := gitFixture(t)
	gitTest(t, repo, "config", "alias.pp", "push origin feature:refs/heads/main")
	gitTest(t, repo, "config", "alias.shell-push", "!git push origin feature:refs/heads/main")
	for _, command := range []string{"git pp", "git shell-push", "git -c alias.pp=push pp"} {
		if _, _, matched, err := ResolvePush(command, repo); !matched || err == nil {
			t.Fatalf("Git alias was allowed: %s matched=%v err=%v", command, matched, err)
		}
	}
}

func TestExpandedSubcommandCannotBeReclassifiedAsNonPush(t *testing.T) {
	for _, command := range []string{"git p\\\nush origin feature:refs/heads/main", "git p??h origin feature:refs/heads/main"} {
		if _, _, matched, err := ResolvePush(command, filepath.Join(t.TempDir(), "missing")); !matched || err == nil {
			t.Fatalf("potential push was reclassified as a non-push: %q matched=%v err=%v", command, matched, err)
		}
	}
}

func TestConventionalPushFormsAndShortDestinations(t *testing.T) {
	repo, _, head := gitFixture(t)
	remote := t.TempDir()
	gitTest(t, remote, "init", "--bare", "-q")
	gitTest(t, repo, "remote", "set-url", "origin", remote)
	gitTest(t, repo, "config", "branch.feature.remote", "origin")
	gitTest(t, repo, "config", "branch.feature.merge", "refs/heads/feature")
	for _, command := range []string{"git push origin feature", "git push -u origin feature", "git push --set-upstream origin feature", "git push", "git push origin feature:feature"} {
		action, _, matched, err := ResolvePush(command, repo)
		if err != nil || !matched || action.DstRef != "refs/heads/feature" || action.SrcCommitSHA != head {
			t.Fatalf("%s: %+v %v", command, action, err)
		}
	}
	gitTest(t, repo, "push", "-q", "origin", "feature:refs/heads/feature")
	if _, _, _, err := ResolvePush("git push origin feature:feature", repo); err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "tag", "collision")
	gitTest(t, repo, "push", "-q", "origin", "refs/tags/collision")
	for _, command := range []string{"git push origin feature:collision", "git push origin HEAD~0:new", "git push origin feature:refs/tags/new"} {
		if _, _, _, err := ResolvePush(command, repo); err == nil {
			t.Fatalf("ambiguous destination accepted: %s", command)
		}
	}
	gitTest(t, repo, "config", "remote.origin.push", "refs/heads/*:refs/heads/*")
	if _, _, _, err := ResolvePush("git push origin feature:feature", repo); err == nil {
		t.Fatal("custom mapping accepted")
	}
}

func TestPushRefQueryErrorsAreClassifiedAndRedacted(t *testing.T) {
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	for _, tc := range []struct {
		ctx       context.Context
		raw, want string
	}{
		{expired, "secret", "timed out"}, {cancelled, "secret", "cancelled"},
		{t.Context(), "fatal: Authentication failed for https://secret@example.invalid", "authentication or authorization"},
		{t.Context(), "Permission denied (publickey) secret", "authentication or authorization"},
		{t.Context(), "Could not resolve host secret", "connectivity, access or remote configuration"},
	} {
		got := pushRefQueryError(tc.ctx, tc.raw).Error()
		if !strings.Contains(got, tc.want) || strings.Contains(got, "secret") || !strings.Contains(got, "refs/heads/") {
			t.Fatalf("unsafe or missing diagnostic: %s", got)
		}
	}
	repo, _, _ := gitFixture(t)
	if _, err := advertisedPushRefs(expired, repo, "https://secret@example.invalid", "main"); err == nil || !strings.Contains(err.Error(), "timed out") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("deadline lost: %v", err)
	}
}
