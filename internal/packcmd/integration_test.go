package packcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	"github.com/alibaba/open-guardrail/internal/adapters/httpapi"
	"github.com/alibaba/open-guardrail/internal/adapters/storage"
	_ "github.com/alibaba/open-guardrail/internal/adapters/storage/sqlite"
	"github.com/alibaba/open-guardrail/internal/application/audit"
	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	specapp "github.com/alibaba/open-guardrail/internal/application/spec"
	"github.com/alibaba/open-guardrail/internal/config"
	"github.com/alibaba/open-guardrail/internal/hookcmd"
	"github.com/alibaba/open-guardrail/internal/localapi"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
)

func testService(t *testing.T) string {
	t.Helper()
	store, err := storage.Open(context.Background(), config.Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(),
		Database: config.Database{Driver: "sqlite", MaxConnections: 1, Migrations: "auto"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := httptest.NewUnstartedServer(nil)
	origin := "http://" + server.Listener.Addr().String()
	server.Config.Handler = httpapi.New(store, httpapi.Options{Origin: origin, Audits: audit.New(store.Audits()),
		ModelSpecs: specapp.New(store.Specs()), ModelRuns: runapp.New(store.Runs())})
	server.Start()
	t.Cleanup(server.Close)
	return server.URL
}

func testGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	all := append([]string{"-C", repo, "-c", "core.hooksPath=" + os.DevNull, "-c", "commit.gpgsign=false",
		"-c", "user.name=ScenarioPack Test", "-c", "user.email=scenario@example.invalid"}, args...)
	out, err := exec.Command("git", all...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

func testQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }

func TestInstallEvaluateAndGateWithRealSQLite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("OPEN_GUARDRAIL_URL", "")
	t.Setenv("GUARDRAIL_SERVER_EXPLICIT", "")
	t.Setenv("SCENARIO_PACK_HELPER_MODE", "complete")
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "guardrailctl-hook"), []byte("#!/bin/sh\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	settings := filepath.Join(repo, ".claude", "settings.json")
	if err := localdaemon.WriteJSON(settings, map[string]any{"userOwnedSetting": true}); err != nil {
		t.Fatal(err)
	}
	testGit(t, repo, "init", "-q", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\nfunc main() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	testGit(t, repo, "add", ".")
	testGit(t, repo, "commit", "-q", "-m", "base")
	base := testGit(t, repo, "rev-parse", "HEAD")
	testGit(t, repo, "remote", "add", "origin", "https://example.invalid/scenario.git")
	testGit(t, repo, "update-ref", "refs/remotes/origin/main", base)
	testGit(t, repo, "switch", "-q", "-c", "feature")
	testGit(t, repo, "commit", "-q", "--allow-empty", "-m", "proposed change")
	server := testService(t)
	helper := filepath.Join(t.TempDir(), "ocr")
	script := "#!/bin/sh\nexec " + testQuote(os.Args[0]) + " -test.run=TestOCRHelper -- \"$@\"\n"
	if err := os.WriteFile(helper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	install := func(source string) {
		t.Helper()
		var out, diagnostic bytes.Buffer
		code := Main([]string{"install", source, "--repo", repo, "--server", server, "--agent", "claude-code", "--format", "json"}, &out, &diagnostic)
		if code != 0 {
			t.Fatalf("install failed: %s %s", out.String(), diagnostic.String())
		}
	}
	command := "git push origin feature:refs/heads/main"
	hook := func(verb string) (int, string, string) {
		t.Helper()
		var out, diagnostic bytes.Buffer
		code := hookcmd.Main([]string{verb, "--repo", repo, "--server", server,
			"--command", command, "--ocr-bin", helper, "--format", "json"}, strings.NewReader(""), &out, &diagnostic)
		if strings.Contains(out.String()+diagnostic.String(), "ogrt_") || strings.Contains(out.String()+diagnostic.String(), "credential-file") {
			t.Fatal("Hook output exposed a submission credential or credential-file instruction")
		}
		return code, out.String(), diagnostic.String()
	}
	install("ocr-push-gate")
	var configured struct {
		UserOwnedSetting bool                         `json:"userOwnedSetting"`
		Hooks            map[string][]json.RawMessage `json:"hooks"`
	}
	if err := localdaemon.ReadJSON(settings, &configured); err != nil || !configured.UserOwnedSetting || len(configured.Hooks["PreToolUse"]) == 0 {
		t.Fatalf("install did not register Hook while preserving user settings: %v", err)
	}
	for _, verb := range []string{"disable", "enable"} {
		var out, diagnostic bytes.Buffer
		if code := Main([]string{verb, "ocr-push-gate", "--repo", repo, "--server", server, "--agent", "claude-code", "--format", "json"}, &out, &diagnostic); code != 0 {
			t.Fatalf("%s failed: %d %s %s", verb, code, out.String(), diagnostic.String())
		}
		if verb == "disable" {
			if code, _, diagnostic := hook("check"); code != 0 {
				t.Fatalf("disabled pack still gated: %s", diagnostic)
			}
		}
	}
	if code, _, _ := hook("check"); code != 2 {
		t.Fatal("unreviewed push was not blocked")
	}
	stateHome, err := localdaemon.Home()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := testGit(t, repo, "rev-parse", "--show-toplevel")
	pendingFile := filepath.Join(stateHome, "local", "pending", localdaemon.Digest([]byte(repoRoot))+".json")
	pendingBefore, err := os.ReadFile(pendingFile)
	if err != nil {
		t.Fatal(err)
	}
	doctor := func(origin, want string) {
		t.Helper()
		var out, diagnostic bytes.Buffer
		code := hookcmd.Main([]string{"doctor", "--repo", repo, "--server", origin,
			"--agent", "claude-code", "--ocr-bin", helper, "--format", "json"}, strings.NewReader(""), &out, &diagnostic)
		var value struct {
			Checker string `json:"checker"`
			Clients []struct {
				Configuration string `json:"configuration"`
				Host          string `json:"host"`
			} `json:"clients"`
		}
		if code != 0 || json.Unmarshal(out.Bytes(), &value) != nil || value.Checker != want {
			t.Fatalf("doctor checker wanted %s: %s %s", want, out.String(), diagnostic.String())
		}
		if len(value.Clients) != 1 || value.Clients[0].Configuration != "configured" || value.Clients[0].Host == "host_verified" {
			t.Fatalf("doctor confused installed configuration with verified host enforcement: %s", out.String())
		}
	}
	testGit(t, repo, "remote", "rename", "origin", "upstream")
	doctor(server, "checker_ok")
	testGit(t, repo, "remote", "remove", "upstream")
	doctor(server, "checker_unavailable")
	testGit(t, repo, "remote", "add", "origin", "https://example.invalid/scenario.git")
	testGit(t, repo, "update-ref", "refs/remotes/origin/main", base)
	testGit(t, repo, "update-ref", "-d", "refs/remotes/origin/main")
	testGit(t, repo, "update-ref", "-d", "refs/heads/main")
	doctor(server, "checker_unavailable")
	testGit(t, repo, "update-ref", "refs/heads/main", base)
	testGit(t, repo, "update-ref", "refs/remotes/origin/main", base)
	doctor("http://127.0.0.1:1", "checker_unavailable")
	pendingAfter, err := os.ReadFile(pendingFile)
	if err != nil || !bytes.Equal(pendingBefore, pendingAfter) {
		t.Fatal("doctor replaced the user's pending action")
	}
	if code, output, diagnostic := hook("eval"); code != 0 {
		t.Fatalf("complete review failed: %s %s", output, diagnostic)
	}
	if code, _, diagnostic := hook("check"); code != 0 {
		t.Fatalf("matching authoritative ALLOW did not pass: %s", diagnostic)
	}
	reports := filepath.Join(stateHome, "local", "reports")
	backupReports := reports + ".saved"
	if err := os.Rename(reports, backupReports); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reports, []byte("report directory unavailable\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code, output, diagnostic := hook("eval")
	var reportResults []hookcmd.EvalResult
	if code != 0 || json.Unmarshal([]byte(output), &reportResults) != nil || len(reportResults) != 1 ||
		reportResults[0].Decision != "ALLOW" || len(reportResults[0].Warnings) == 0 || reportResults[0].Report != "" {
		t.Fatalf("report failure changed the authoritative decision: %s %s", output, diagnostic)
	}
	if code, _, diagnostic := hook("check"); code != 0 {
		t.Fatalf("report warning and actual gate disagree: %s", diagnostic)
	}
	if err := os.Remove(reports); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backupReports, reports); err != nil {
		t.Fatal(err)
	}
	// Capture the immutable Run-bound YAML before editing the source.
	var oldResults []hookcmd.EvalResult
	code, output, diagnostic = hook("eval")
	if code != 0 || json.Unmarshal([]byte(output), &oldResults) != nil || len(oldResults) != 1 {
		t.Fatal(output, diagnostic)
	}
	auditClient, err := localapi.New(t.Context(), server)
	if err != nil {
		t.Fatal(err)
	}
	oldRun, err := auditClient.Run(t.Context(), oldResults[0].RunID)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := contract.NewClientWithResponses(server)
	if err != nil {
		t.Fatal(err)
	}
	oldRevision, err := wire.GetPolicyRevisionWithResponse(t.Context(), oldRun.PolicyRevisionId)
	if err != nil || oldRevision.JSON200 == nil {
		t.Fatalf("missing historical Spec: %v", err)
	}
	oldYAML := oldRevision.JSON200.Yaml
	specPath := filepath.Join(repo, ".guardrail", "specs", "ocr-push-gate.yaml")
	before, readErr := os.ReadFile(specPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	updated := strings.Replace(string(before), "Missing coverage", "Additional project invariant. Missing coverage", 1)
	if err := os.WriteFile(specPath, []byte(updated), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := hook("check"); code != 2 {
		t.Fatal("changed rules reused an old ALLOW")
	}
	var updatedResults []hookcmd.EvalResult
	code, output, diagnostic = hook("eval")
	if code != 0 || json.Unmarshal([]byte(output), &updatedResults) != nil || len(updatedResults) != 1 {
		t.Fatalf("Spec synchronization failed: %s %s", output, diagnostic)
	}
	newRun, err := auditClient.Run(t.Context(), updatedResults[0].RunID)
	if err != nil || newRun.SpecDigest == oldRun.SpecDigest || newRun.PolicyRevisionId == oldRun.PolicyRevisionId {
		t.Fatalf("changed Spec did not publish a new frozen revision: %+v %v", newRun, err)
	}
	latestRevision, err := wire.GetPolicyRevisionWithResponse(t.Context(), newRun.PolicyRevisionId)
	if err != nil || latestRevision.JSON200 == nil || !strings.Contains(latestRevision.JSON200.Yaml, "Additional project invariant.") {
		t.Fatalf("new Run lost rule body: %v", err)
	}
	historical, err := wire.GetPolicyRevisionWithResponse(t.Context(), oldRun.PolicyRevisionId)
	if err != nil || historical.JSON200 == nil || historical.JSON200.Yaml != oldYAML {
		t.Fatal("Spec edit mutated historical Run audit")
	}
	if code, _, diagnostic := hook("check"); code != 0 {
		t.Fatalf("new revision ticket rejected: %s", diagnostic)
	}
	if bytes.Contains(newRun.ChangeSet, []byte(`"rulesDigest"`)) {
		t.Fatal("redundant rules fingerprint remains")
	}
	// An invalid edit must fail before publishing or changing the active revision.
	current, err := auditClient.CurrentRevision(t.Context(), newRun.SceneKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(specPath, []byte("invalid: ["), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := hook("eval"); code != 2 {
		t.Fatal("invalid project Spec was evaluated")
	}
	afterInvalid, err := auditClient.CurrentRevision(t.Context(), newRun.SceneKey)
	if err != nil || afterInvalid.Id != current.Id {
		t.Fatal("invalid Spec changed active policy")
	}
	if err := os.WriteFile(specPath, []byte(updated), 0600); err != nil {
		t.Fatal(err)
	}
	second := t.TempDir()
	p, err := loadSource("ocr-push-gate")
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range p.Files {
		if name == "pack.yaml" {
			data = []byte(strings.ReplaceAll(string(data), "ocr-push-gate", "second-review-gate"))
		}
		if err := os.WriteFile(filepath.Join(second, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	install(second)
	if code, _, _ := hook("check"); code != 2 {
		t.Fatal("one pack's ALLOW bypassed the second enabled pack")
	}
	if code, output, diagnostic := hook("eval"); code != 0 {
		t.Fatalf("multi-pack review failed: %s %s", output, diagnostic)
	}
	if code, _, diagnostic := hook("check"); code != 0 {
		t.Fatalf("all packs approved but gate denied: %s", diagnostic)
	}
	t.Setenv("SCENARIO_PACK_HELPER_MODE", "partial")
	if code, output, diagnostic := hook("eval"); code != 2 {
		t.Fatalf("exit-0 partial OCR review was not denied: %s %s", output, diagnostic)
	}
	if code, _, _ := hook("check"); code != 2 {
		t.Fatal("latest partial review fell back to an older ALLOW")
	}
}

// TestOCRHelper is invoked only by the isolated shell fixture above. It never
// calls a model or network service.
func TestOCRHelper(t *testing.T) {
	mode := os.Getenv("SCENARIO_PACK_HELPER_MODE")
	if mode == "" {
		return
	}
	args := os.Args
	has := func(flag string) bool {
		for _, value := range args {
			if value == flag {
				return true
			}
		}
		return false
	}
	get := func(flag string) string {
		for i, value := range args {
			if value == flag && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	if has("--version") {
		fmt.Println("open-code-review v1.14.8")
		os.Exit(0)
	}
	if has("--preview") {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"total_files": 1, "reviewable_count": 1, "excluded_count": 0,
			"files": []map[string]any{{"path": "main.go", "will_review": true}}})
		os.Exit(0)
	}
	selected := []map[string]any{{"item_id": "main", "path": "main.go"}}
	complete, failed := selected, []map[string]any{}
	if mode == "partial" {
		complete, failed = []map[string]any{}, []map[string]any{{"item_id": "main", "path": "main.go", "classification": "budget"}}
	}
	value := map[string]any{"status": mode, "comments": []any{},
		"manifest": map[string]any{"schema_version": "ocr.run-manifest/v1", "operation": "review", "terminal_state": mode,
			"input":    map[string]any{"mode": "range", "resolved_base": get("--from"), "resolved_head": get("--to")},
			"coverage": map[string]any{"selected": selected, "completed": complete, "reused": []any{}, "failed": failed, "waived": []any{}}}}
	data, _ := json.Marshal(value)
	if err := os.WriteFile(get("--output"), data, 0600); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
