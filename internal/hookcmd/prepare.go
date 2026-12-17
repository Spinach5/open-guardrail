package hookcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
	"github.com/spf13/cobra"
	"mvdan.cc/sh/v3/syntax"
)

// Bind the exact input without retaining shell arguments in state or Run history.
type commandAction struct {
	CommandDigest   string `json:"commandDigest"`
	DirectoryDigest string `json:"directoryDigest"`
	Client          string `json:"client"`
	Scene           string `json:"scene"`
	Revision        string `json:"revision"`
	SpecDigest      string `json:"specDigest"`
	Registration    string `json:"registration"`
}

func registrationDigest(rule commandRule) string {
	data, _ := json.Marshal(rule)
	return localdaemon.Digest(data)
}

type pendingCommand struct {
	Action  commandAction `json:"action"`
	Created int64         `json:"created"`
	Nonce   string        `json:"nonce"`
}

func (p pendingCommand) id() string {
	data, _ := json.Marshal(p)
	return "req_" + localdaemon.Digest(data)
}

func directRule(file *syntax.File, rules []commandRule) (commandRule, bool) {
	if len(file.Stmts) != 1 {
		return commandRule{}, false
	}
	stmt := file.Stmts[0]
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || stmt.Negated || stmt.Background || stmt.Coprocess || len(stmt.Redirs) != 0 || len(call.Assigns) != 0 || len(call.Args) == 0 {
		return commandRule{}, false
	}
	var argv []string
	for _, w := range call.Args {
		word, ok := literalShellWord(w.Parts)
		if !ok || strings.ContainsAny(word, "{}") {
			return commandRule{}, false
		}
		argv = append(argv, word)
	}
	var matched commandRule
	for _, r := range rules {
		if len(argv) >= len(r.Prefix) && slices.Equal(argv[:len(r.Prefix)], r.Prefix) {
			if matched.Name != "" {
				return commandRule{}, false
			}
			matched = r
		}
	}
	return matched, matched.Name != ""
}

func (r commandRule) revisionError() error {
	if r.Operation != nil {
		return fmt.Errorf("active revision changed; inspect pack %s before running pack enable %s", r.Name, r.Name)
	}
	return errors.New("active revision changed; review and repeat hook add")
}

func commandSpec(rule commandRule) (spec.Document, error) {
	var doc spec.Document
	if rule.Operation != nil {
		home, err := localdaemon.Home()
		if err != nil {
			return doc, err
		}
		store := pack.Store{Repo: rule.PackRoot, Scope: "project", Home: home}
		p, err := store.VerifyOperation(rule.Name, *rule.Operation)
		if err != nil {
			return doc, err
		}
		return p.Spec, nil
	}
	raw, err := localdaemon.ReadRegular(rule.Spec, spec.MaxYAMLBytes)
	if err != nil {
		return doc, err
	}
	canonical, digest, err := spec.Validate(string(raw))
	if err != nil || digest != rule.Digest || json.Unmarshal([]byte(canonical), &doc) != nil || doc.Metadata.Name != rule.Name {
		return doc, errors.New("registered Spec changed or invalid; review and repeat hook add")
	}
	return doc, nil
}

var requestIDPattern = regexp.MustCompile("^req_[a-f0-9]{64}$")

func requestDir(id string) (string, error) {
	if !requestIDPattern.MatchString(id) {
		return "", errors.New("invalid --request ID")
	}
	home, err := localdaemon.Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "local", "commands", "requests", id), nil
}

func admitCommand(ctx context.Context, o *options, command, cwd string, rule commandRule) error {
	doc, err := commandSpec(rule)
	if err != nil {
		return err
	}
	dir, err := projectDirectory(cwd)
	if err != nil {
		return err
	}
	a := commandAction{
		CommandDigest: localdaemon.Digest([]byte(command)), DirectoryDigest: localdaemon.Digest([]byte(dir)),
		Client: o.client, Scene: rule.Scene, Revision: rule.Revision, SpecDigest: rule.Digest, Registration: registrationDigest(rule),
	}
	ok, err := commandAllowed(ctx, o, a, rule)
	reason := ""
	if errors.Is(err, errServiceChanged) {
		reason = err.Error() + ". "
	} else if err != nil || ok {
		return err
	}
	nonce, err := localdaemon.ID()
	if err != nil {
		return err
	}
	p := pendingCommand{Created: time.Now().Unix(), Nonce: nonce, Action: a}
	path, err := requestDir(p.id())
	if err != nil {
		return err
	}
	pruneRequests(filepath.Dir(path), time.Now())
	if err := localdaemon.WriteJSON(filepath.Join(path, "request.json"), p); err != nil {
		return err
	}
	var required []string
	for _, check := range doc.Spec.Checks {
		required = append(required, check.ID)
		for _, r := range check.EvidenceRequirements {
			required = append(required, r.ID)
		}
	}
	return fmt.Errorf("%srequired checks and evidence: %s\nNext in the same directory: guardrailctl hook prepare --request %s", reason, strings.Join(required, ", "), p.id())
}

func submissionDraft(doc spec.Document) domainrun.SubmissionSnapshot {
	draft := domainrun.SubmissionSnapshot{FinishRun: true}
	for _, c := range doc.Spec.Checks {
		check := domainrun.CheckSnapshot{CheckID: c.ID, Evidence: []domainrun.Observation{}}
		for _, r := range c.EvidenceRequirements {
			check.Evidence = append(check.Evidence, domainrun.Observation{RequirementID: r.ID})
		}
		draft.Checks = append(draft.Checks, check)
	}
	return draft
}

func addPrepare(root *cobra.Command, o *options, emit func(any) error) {
	var id string
	cmd := &cobra.Command{Use: "prepare --request ID", Short: "Prepare evidence for a blocked direct command without executing it", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		path, err := requestDir(id)
		if err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(path, "request.json")); err != nil {
			return errors.New("unknown command request")
		}
		return localdaemon.WithLock(filepath.Join(path, "prepare.lock"), func() error { return prepareCommand(cmd.Context(), o, path, id, emit) })
	}}
	cmd.Flags().StringVar(&id, "request", "", "pending command request ID")
	root.AddCommand(cmd)
}

func prepareCommand(ctx context.Context, o *options, path, id string, emit func(any) error) error {
	var p pendingCommand
	if err := localdaemon.ReadJSON(filepath.Join(path, "request.json"), &p); err != nil {
		return err
	}
	age := time.Now().Unix() - p.Created
	if p.id() != id || age < 0 || age >= int64(requestLifetime/time.Second) {
		return errors.New("expired or modified request; check the command again")
	}
	a := p.Action
	dir, err := projectDirectory(o.repo)
	if err != nil || localdaemon.Digest([]byte(dir)) != a.DirectoryDigest {
		return errors.New("prepare in the original working directory")
	}
	if o.command != "" && localdaemon.Digest([]byte(o.command)) != a.CommandDigest {
		return errors.New("command differs from request")
	}
	rules, err := activeCommands(&options{client: a.Client}, dir)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(rules, func(r commandRule) bool { return registrationDigest(r) == a.Registration })
	if i < 0 {
		return errors.New("command registration changed; check the command again")
	}
	doc, err := commandSpec(rules[i])
	if err != nil {
		return err
	}
	client, err := connect(ctx, o, true)
	if err != nil {
		return err
	}
	rev, err := client.CurrentRevision(ctx, a.Scene)
	if err != nil {
		return err
	}
	if rev.Id != a.Revision || *rev.Digest != a.SpecDigest {
		return rules[i].revisionError()
	}
	credential := filepath.Join(path, "credential.json")
	draft := filepath.Join(path, "submission.json")
	var saved struct {
		IssuedAt  int64  `json:"issuedAt"`
		Server    string `json:"server"`
		RunID     string `json:"runId"`
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expiresAt"`
	}
	var run contract.PolicyRun
	err = localdaemon.ReadJSON(credential, &saved)
	if errors.Is(err, os.ErrNotExist) {
		// Reserve the attempt before calling the service. A crash or an ambiguous
		// response must not create another Run on the next prepare.
		data, e := json.MarshalIndent(submissionDraft(doc), "", "  ")
		if e != nil {
			return e
		}
		data = append(data, 10)
		f, e := os.OpenFile(filepath.Join(path, "attempt"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return errors.New("cannot reserve request; inspect previous attempt before retrying")
		}
		if _, e = f.WriteString(localdaemon.Digest(data)); e != nil {
			_ = f.Close()
			return e
		}
		if e = f.Close(); e != nil {
			return e
		}
		if e = localdaemon.WriteFile(draft, data, 0600); e != nil {
			return e
		}
		run, saved.Token, err = client.CreateRun(ctx, a.Scene, a, nil)
		if err != nil {
			return err
		}
		saved.IssuedAt = time.Now().UnixNano()
		saved.Server, saved.RunID, saved.ExpiresAt = client.Server, run.Id, run.DeadlineAt
		if err = localdaemon.WriteJSON(credential, saved); err != nil {
			return fmt.Errorf("Run %s created but credential not saved; inspect before retrying", run.Id)
		}
	} else if err != nil {
		return err
	} else {
		if saved.Server != client.Server || saved.Token == "" || saved.RunID == "" {
			return errors.New("invalid credential or different service")
		}
		run, err = client.Run(ctx, saved.RunID)
		if err != nil {
			return err
		}
	}
	if run.Status != "OPEN" || run.DeadlineAt <= time.Now().Unix() || run.Id != saved.RunID || !matchesCommandRun(run, a) {
		return errors.New("Run is no longer open or does not match the request")
	}
	if err := recordCommandIssue(commandIssue{IssuedAt: saved.IssuedAt, Action: a, Server: client.Server, RunID: run.Id}); err != nil {
		return fmt.Errorf("cannot record issuance for Run %s: %w", run.Id, err)
	}
	return emit(map[string]any{"runId": run.Id, "revision": a.Revision, "instructions": doc.Spec.Instructions, "checks": doc.Spec.Checks, "credentialFile": credential, "submissionFile": draft,
		"submit": "guardrailctl run submission create --server " + quote(client.Server) + " --credential-file " + quote(credential) + " --file " + quote(draft) + " " + quote(run.Id)})
}

const requestLifetime = 10 * time.Minute

// Reap only recognized files in expired requests. An OPEN Run can outlive
// its prepare window. Never delete edited evidence or unrelated files.
func pruneRequests(base string, now time.Time) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !requestIDPattern.MatchString(entry.Name()) {
			continue
		}
		path := filepath.Join(base, entry.Name())
		request := filepath.Join(path, "request.json")
		var p pendingCommand
		if localdaemon.ReadJSON(request, &p) != nil || p.id() != entry.Name() || now.Before(time.Unix(p.Created, 0).Add(requestLifetime)) {
			continue
		}
		lock := filepath.Join(path, "prepare.lock")
		_ = localdaemon.WithLock(lock, func() error {
			credential := filepath.Join(path, "credential.json")
			var expiry struct {
				ExpiresAt int64 `json:"expiresAt"`
			}
			err := localdaemon.ReadJSON(credential, &expiry)
			if err == nil {
				if expiry.ExpiresAt <= 0 || now.Unix() < expiry.ExpiresAt {
					return nil
				}
				if err := os.Remove(credential); err != nil {
					return err
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			attempt := filepath.Join(path, "attempt")
			draft := filepath.Join(path, "submission.json")
			if hash, err := localdaemon.ReadRegular(attempt, 64); err == nil {
				if data, err := localdaemon.ReadRegular(draft, 1<<20); err == nil && string(hash) == localdaemon.Digest(data) {
					_ = os.Remove(draft)
				}
			}
			_ = os.Remove(attempt)
			_ = os.Remove(request)
			_ = os.Remove(lock)
			return os.Remove(path)
		})
	}
}
