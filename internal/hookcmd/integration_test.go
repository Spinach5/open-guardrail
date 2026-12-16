package hookcmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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
	"github.com/alibaba/open-guardrail/internal/pack"
	builtin "github.com/alibaba/open-guardrail/packs"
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

func TestHookEvaluateAndGateWithRealSQLite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("OPEN_GUARDRAIL_URL", "")
	t.Setenv("GUARDRAIL_SERVER_EXPLICIT", "")
	t.Setenv("SCENARIO_PACK_HELPER_MODE", "complete")
	repo := t.TempDir()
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
		p, err := loadHookFixturePack(source)
		if err != nil {
			t.Fatal(err)
		}
		store, err := pack.NewStore(repo, "project")
		if err != nil {
			t.Fatal(err)
		}
		entry, err := store.Cache(p, source, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.CopyUserFiles(p); err != nil {
			t.Fatal(err)
		}
		client, err := localapi.New(t.Context(), server)
		if err != nil {
			t.Fatal(err)
		}
		project, err := store.ProjectPack(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.SyncProjectScene(t.Context(), project); err != nil {
			t.Fatal(err)
		}
		entry.Enabled = true
		if err := store.Put(entry); err != nil {
			t.Fatal(err)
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
	for _, ambiguous := range []string{
		`(git push origin feature:refs/heads/main)`,
		`git $'push' origin feature:refs/heads/main`,
		`verb=push; git "$verb" origin feature:refs/heads/main`,
		`echo "$(git "$verb" origin feature:refs/heads/main)"`,
		`cmd='git push origin feature:refs/heads/main'; timeout 30 $cmd`,
	} {
		command = ambiguous
		code, out, diagnostic := hook("check")
		if code != 2 || !strings.Contains(out+diagnostic, "split the push") {
			t.Fatalf("unsupported push bypassed installed gate: %s: code=%d %s %s", command, code, out, diagnostic)
		}
	}
	for _, alias := range []string{"git -c alias.pp=push pp", "git pp"} {
		command = alias
		if code, _, _ := hook("check"); code != 2 {
			t.Fatalf("Git alias bypassed installed gate: %s", alias)
		}
	}
	command = "git push origin feature:refs/heads/main"
	doctor := func(origin, want string) {
		t.Helper()
		var out, diagnostic bytes.Buffer
		code := hookcmd.Main([]string{"doctor", "--repo", repo, "--server", origin,
			"--ocr-bin", helper, "--format", "json"}, strings.NewReader(""), &out, &diagnostic)
		var value struct {
			Checker      string `json:"checker"`
			Dependencies []struct {
				Pack  string `json:"pack"`
				Scene string `json:"scene"`
			} `json:"dependencies"`
		}
		if code != 0 || json.Unmarshal(out.Bytes(), &value) != nil || value.Checker != want {
			t.Fatalf("doctor checker wanted %s: %s %s", want, out.String(), diagnostic.String())
		}
		for _, dep := range value.Dependencies {
			if dep.Pack != "" && dep.Scene == "" {
				t.Fatalf("pack diagnosis lacks Scene identity: %s", out.String())
			}
		}

	}
	testGit(t, repo, "remote", "rename", "origin", "upstream")
	doctor(server, "checker_ok")
	projectSpec := filepath.Join(repo, ".guardrail", "specs", "ocr-push-gate.yaml")
	savedSpec, err := os.ReadFile(projectSpec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(projectSpec); err != nil {
		t.Fatal(err)
	}
	doctor(server, "checker_unavailable")
	if err := os.WriteFile(projectSpec, savedSpec, 0600); err != nil {
		t.Fatal(err)
	}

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
	ledger, err := os.ReadFile(filepath.Join(stateHome, "local", "issued-runs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var issued hookcmd.Ledger
	if err := json.Unmarshal(ledger, &issued); err != nil || len(issued.Runs) != 1 {
		t.Fatal("expected a single issued Run")
	}
	client, err := localapi.New(t.Context(), server)
	if err != nil {
		t.Fatal(err)
	}
	run, err := client.Run(t.Context(), issued.Runs[0].RunID)
	if err != nil {
		t.Fatal(err)
	}
	digest := localdaemon.Digest([]byte("https://example.invalid/scenario.git"))
	for _, data := range [][]byte{ledger, run.ChangeSet} {
		if !bytes.Contains(data, []byte(digest)) || bytes.Contains(data, []byte("example.invalid")) || bytes.Contains(data, []byte("pushUrl")) {
			t.Fatal("expected only the push URL digest in the ledger and Run")
		}
	}
	testGit(t, repo, "config", "remote.origin.pushurl", "git@example.invalid:other.git")
	if code, _, diagnostic := hook("check"); code != 2 || !strings.Contains(diagnostic, "no independently issued Run") {
		t.Fatal("changing only the push URL did not invalidate the approval")
	}
	testGit(t, repo, "config", "--unset", "remote.origin.pushurl")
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
	if code, output, diagnostic := hook("eval"); code != 0 {
		t.Fatalf("review with changed rules failed: %s %s", output, diagnostic)
	}
	second := t.TempDir()
	p, err := loadHookFixturePack("ocr-push-gate")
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

	t.Setenv("SCENARIO_PACK_HELPER_MODE", "configuration-failed")
	if code, output, diagnostic := hook("eval"); code != 2 || !strings.Contains(diagnostic, "provider configuration is missing or invalid") || strings.Contains(diagnostic, "sk-TEST_SECRET") || strings.Contains(output, "sk-TEST_SECRET") {
		t.Fatalf("missing safe local failure guidance: %d %s %s", code, output, diagnostic)
	}
	probeLog := filepath.Join(t.TempDir(), "model-probes")
	t.Setenv("SCENARIO_PACK_PROBE_LOG", probeLog)
	for _, mode := range []string{"complete", "configuration-failed"} {
		if err := os.WriteFile(probeLog, nil, 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SCENARIO_PACK_HELPER_MODE", mode)
		var out, diagnostic bytes.Buffer
		code := hookcmd.Main([]string{"doctor", "--repo", repo, "--server", server, "--ocr-bin", helper, "--check-model", "--format", "json"}, strings.NewReader(""), &out, &diagnostic)
		want := `"state":"ready"`
		if mode == "configuration-failed" {
			want = `"state":"model_check_failed"`
		}
		calls, err := os.ReadFile(probeLog)
		if err != nil || string(calls) != "probe\n" {
			t.Fatalf("expected one model request for two packs: %q %v", calls, err)
		}
		if code != 0 || strings.Count(out.String(), want) != 2 || strings.Contains(out.String(), "sk-TEST_SECRET") {
			t.Fatalf("model probe: %d %s %s", code, out.String(), diagnostic.String())
		}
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
	if has("llm") && has("test") {
		if log := os.Getenv("SCENARIO_PACK_PROBE_LOG"); log != "" {
			file, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				os.Exit(1)
			}
			_, _ = file.WriteString("probe\n")
			_ = file.Close()
		}
	}
	if mode == "configuration-failed" {
		fmt.Fprintln(os.Stderr, "api_key is not configured: sk-TEST_SECRET token=PRIVATE")
		os.Exit(1)
	}
	if has("llm") && has("test") {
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

func loadHookFixturePack(source string) (*pack.Pack, error) {
	if source == "ocr-push-gate" {
		sub, err := fs.Sub(builtin.Files, source)
		if err != nil {
			return nil, err
		}
		return pack.LoadFS(sub)
	}
	return pack.LoadDir(source)
}
