package hookcmd_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	"github.com/alibaba/open-guardrail/internal/ctlcmd"
	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
	"github.com/alibaba/open-guardrail/internal/hookcmd"
	"github.com/alibaba/open-guardrail/internal/localapi"
)

func TestDirectCommandLifecycleSQLite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	t.Setenv("PATH", root)
	if err := os.WriteFile(filepath.Join(root, "guardrailctl-hook"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	server := testService(t)
	client, err := localapi.New(t.Context(), server)
	if err != nil {
		t.Fatal(err)
	}
	specFile := filepath.Join(root, "policy.yaml")
	data, err := os.ReadFile("../../examples/policies/artifact-check.yaml")
	if err != nil {
		t.Fatal(err)
	}
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(specFile, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(code int, args ...string) string {
		t.Helper()
		var out, diag bytes.Buffer
		args = append(args, "--format", "json", "--server", server, "--repo", root, "--agent", "claude-code")
		if got := hookcmd.Main(args, nil, &out, &diag); got != code {
			t.Fatalf("%v: got %d, %s %s", args, got, out.String(), diag.String())
		}
		if code != 0 {
			return diag.String()
		}
		return out.String()
	}
	add := []string{"add", "--command", "artifact promote", "--spec", specFile}
	write("invalid")
	run(2, add...)
	write(string(data))
	run(2, "add", "--command", "artifact && other", "--spec", specFile)
	run(2, "add", "--scope", "user", "--command", "artifact promote", "--spec", specFile)
	config := filepath.Join(root, ".claude", "settings.json")
	if _, err := os.Stat(config); !os.IsNotExist(err) {
		t.Fatal("invalid rule modified host")
	}
	var policyID string
	read := func() string {
		t.Helper()
		var state struct {
			Rules []struct {
				Name, Scene, Digest, Revision string
				Enabled                       bool
			}
		}
		if json.Unmarshal([]byte(run(0, "list")), &state) != nil || len(state.Rules) != 1 {
			t.Fatal("expected one registration")
		}
		r := state.Rules[0]
		rev, err := client.CurrentRevision(t.Context(), r.Scene)
		if err != nil || !r.Enabled || r.Name != "artifact-check" || rev.Id != r.Revision || rev.Digest == nil || *rev.Digest != r.Digest {
			t.Fatalf("%+v %v", r, err)
		}
		policyID = rev.PolicyId
		return rev.Id
	}
	run(0, add...)
	initial := read()
	// Repair a registered non-Git project without recreating its Scene.
	run(0, "setup", "--skip-service")
	if read() != initial {
		t.Fatal("repair changed revision")
	}
	if got := run(0, "doctor"); !strings.Contains(got, "checker_ok") {
		t.Fatal(got)
	}
	run(0, add...)
	if read() != initial {
		t.Fatal("duplicate revision")
	}
	run(2, "add", "--command", "artifact list", "--spec", specFile)
	api, err := contract.NewClientWithResponses(server)
	if err != nil {
		t.Fatal(err)
	}
	const draft = "metadata:\n  name: in-progress\n"
	saved, err := api.SavePolicyDraftWithResponse(t.Context(), policyID, &contract.SavePolicyDraftParams{XGuardrailCSRF: "1"}, contract.PolicyDraftRequest{Yaml: draft})
	if err != nil || saved.JSON200 == nil {
		t.Fatalf("save draft: %v %+v", err, saved)
	}
	write(strings.Replace(string(data), "validForSeconds: 300", "validForSeconds: 301", 1))
	run(0, add...)
	if read() == initial {
		t.Fatal("updated Spec was not activated")
	}
	stored, err := api.GetPolicyDraftWithResponse(t.Context(), policyID)
	if err != nil || stored.JSON200 == nil || stored.JSON200.Id != saved.JSON200.Id || stored.JSON200.Yaml != draft {
		t.Fatalf("lost draft: %v %+v", err, stored)
	}
	write("broken")
	run(2, add...)
	run(0, "check", "--command", "artifact list")
	run(2, "check", "--command", "artifact promote")
	run(0, "disable", "artifact-check")
	run(0, "check", "--command", "artifact promote")
	write(string(data))
	run(0, add...)
	run(2, "check", "--command", "artifact promote")
	previous := read()
	run(0, "remove", "artifact-check")
	run(0, "check", "--command", "artifact promote")
	if strings.Contains(run(0, "list"), "artifact-check") {
		t.Fatal("registration still present")
	}
	write(strings.Replace(string(data), "validForSeconds: 300", "validForSeconds: 302", 1))
	if msg := run(2, add...); !strings.Contains(msg, "policy revision get") || !strings.Contains(msg, "--replace-revision "+previous) {
		t.Fatalf("missing recovery instructions: %s", msg)
	}
	run(2, append(add, "--replace-revision", initial)...)
	if strings.Contains(run(0, "list"), "artifact-check") {
		t.Fatal("stale revision restored the rule")
	}
	run(0, append(add, "--replace-revision", previous)...)
	current := read()
	if current == previous {
		t.Fatal("new Spec was not activated on re-registration")
	}
	write(string(data))
	run(2, append(add, "--replace-revision", previous)...)
	if read() != current {
		t.Fatal("replayed replacement overwrote a newer revision")
	}
	run(2, "check", "--command", "artifact promote")
	for _, name := range []string{config, specFile} {
		if _, err := os.Stat(name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSubmissionCLI(t *testing.T) {
	if os.Getenv("OG_TEST_SUBMIT") != "1" {
		return
	}
	os.Args = append([]string{"guardrailctl"}, os.Args[3:]...)
	ctlcmd.Main()
	os.Exit(0)
}

func TestPrepareCommandSQLite(t *testing.T) {
	server := testService(t)
	client, err := localapi.New(t.Context(), server)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", root)
	for _, name := range []string{"artifact", "guardrailctl-hook"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("#!/bin/sh\n: > "+testQuote(filepath.Join(root, "executed"))+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, "artifact.yaml")
	data, err := os.ReadFile("../../examples/policies/artifact-check.yaml")
	if err != nil {
		t.Fatal(err)
	}
	write := func(data []byte) {
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(data)
	cli := func(code int, args ...string) string {
		t.Helper()
		var out, diag bytes.Buffer
		args = append([]string{"--repo", root, "--server", server, "--format", "json"}, args...)
		if got := hookcmd.Main(args, nil, &out, &diag); got != code {
			t.Fatalf("exit %d: %s", got, diag.String())
		}
		return out.String() + diag.String()
	}
	cli(0, "add", "--command", "artifact promote", "--spec", file, "--agent", "claude-code")
	const command = "artifact promote --env staging --digest private-arg"
	deny := cli(2, "check", "--command", command)
	_, id, ok := strings.Cut(deny, "hook prepare --request ")
	id = strings.TrimSpace(id)
	if !ok || !strings.Contains(deny, "test-report") || strings.Contains(deny, "private-arg") {
		t.Fatal("invalid block instructions")
	}
	cli(2, "prepare", "--request", "../bad")
	cli(2, "prepare", "--request", id, "--repo", t.TempDir())
	cli(2, "prepare", "--request", id, "--command", "artifact promote --env prod")
	write([]byte("invalid"))
	cli(2, "prepare", "--request", id)
	write(data)
	prepare := func() string { return cli(0, "prepare", "--request", id) }
	ledger := filepath.Join(os.Getenv("HOME"), ".open-guardrail", "local", "issued-runs.json")
	if err := os.Mkdir(ledger, 0700); err != nil {
		t.Fatal(err)
	}
	if msg := cli(2, "prepare", "--request", id); !strings.Contains(msg, "cannot record issuance") {
		t.Fatal(msg)
	}
	if err := os.Remove(ledger); err != nil {
		t.Fatal(err)
	}
	got := prepare()
	cli(2, "check", "--command", command)
	var result struct{ RunID, CredentialFile, SubmissionFile, Submit string }
	if json.Unmarshal([]byte(got), &result) != nil || result.RunID == "" || strings.Contains(got, "ogrt_") || !strings.Contains(result.Submit, "run submission create") {
		t.Fatal("missing or unsafe instructions")
	}
	for _, path := range []string{result.CredentialFile, result.SubmissionFile} {
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
			t.Fatal("expected private output")
		}
	}
	draft, err := os.ReadFile(result.SubmissionFile)
	if err != nil || !bytes.Contains(draft, []byte("test-report")) || bytes.Contains(draft, []byte("PASS")) {
		t.Fatal("invalid draft")
	}
	var snapshot domainrun.SubmissionSnapshot
	if err := json.Unmarshal(draft, &snapshot); err != nil {
		t.Fatal(err)
	}
	snapshot.Verdict = "PASS"
	check := &snapshot.Checks[0]
	check.Verdict, check.Summary = "PASS", "fixture passed"
	evidence := &check.Evidence[0]
	evidence.ObservedAt = time.Now().UTC().Format(time.RFC3339)
	evidence.QuerySummary, evidence.ResultSummary = "fixture", "test passed"
	body, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(result.SubmissionFile, body, 0600); err != nil {
		t.Fatal(err)
	}
	if prepare() != got {
		t.Fatal("prepare did not reuse open run")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSubmissionCLI$", "--", "run", "submission", "create", "--server", server, "--credential-file", result.CredentialFile, "--file", result.SubmissionFile, result.RunID)
	cmd.Env = append(os.Environ(), "OG_TEST_SUBMIT=1")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("submit: %v %s", err, b)
	}
	r, err := client.Run(t.Context(), result.RunID)
	if err != nil || r.Status != "FINISHED" || r.Result == nil || *r.Result != "PASS" || bytes.Contains(r.ChangeSet, []byte("private-arg")) {
		t.Fatalf("unexpected Run: %v", err)
	}
	cli(2, "prepare", "--request", id)
	cli(0, "check", "--command", command)
	if msg := cli(2, "check", "--command", command, "--server", testService(t)); !strings.Contains(msg, "service changed") || !strings.Contains(msg, "hook prepare --request") {
		t.Fatal(msg)
	}
	cli(2, "check", "--command", command, "--client", "claude-code")
	cli(2, "check", "--command", strings.Replace(command, "staging", "prod", 1))
	cli(2, "check", "--command", command+"2")
	cli(2, "check", "--command", command+" && true")
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	cli(2, "check", "--repo", child, "--command", command)
	write([]byte("invalid"))
	cli(2, "check", "--command", command)
	write(data)
	add := func() { cli(0, "add", "--command", "artifact promote", "--spec", file, "--agent", "claude-code") }
	add()
	cli(0, "check", "--command", command)
	cli(0, "disable", "artifact-check")
	add()
	cli(2, "check", "--command", command)
	if _, err := os.Stat(filepath.Join(root, "executed")); !os.IsNotExist(err) {
		t.Fatal("executed command")
	}
}

func TestClineChecksEveryCommandAgainstProjectRules(t *testing.T) {
	for _, agent := range []string{"cline", "all"} {
		t.Run(agent, func(t *testing.T) {
			checkClineProjectRules(t, agent)
		})
	}
}

func checkClineProjectRules(t *testing.T, agent string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	t.Setenv("PATH", root)
	if err := os.WriteFile(filepath.Join(root, "guardrailctl-hook"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	server := testService(t)
	var out, diagnostic bytes.Buffer
	args := []string{"--agent", agent, "--repo", root, "--server", server}
	add := []string{"add", "--command", "artifact promote", "--spec", "../../examples/policies/artifact-check.yaml"}
	code := hookcmd.Main(append(add, args...), nil, &out, &diagnostic)
	if code != 0 || (agent == "cline" && strings.Contains(diagnostic.String(), "Codex")) {
		t.Fatalf("add: code %d, %s", code, diagnostic.String())
	}
	for _, tc := range []struct {
		commands string
		want     int
	}{
		{`["git status","artifact list"]`, 0},
		{`["git status","artifact promote"]`, 2},
		{`[{"command":"artifact","args":["promote"]}]`, 2},
	} {
		out.Reset()
		diagnostic.Reset()
		event := `{"hookName":"tool_call","tool_call":{"name":"run_commands","input":{"commands":` + tc.commands + `}}}`
		check := []string{"check", "--client", "cline"}
		code := hookcmd.Main(append(check, args...), strings.NewReader(event), &out, &diagnostic)
		if code != tc.want || (code != 0 && !strings.Contains(diagnostic.String(), "command rule artifact-check")) {
			t.Fatalf("%s: code %d, %s", tc.commands, code, diagnostic.String())
		}
	}
}
