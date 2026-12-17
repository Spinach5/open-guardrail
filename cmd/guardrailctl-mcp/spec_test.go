package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/alibaba/open-guardrail/internal/packcmd"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alibaba/open-guardrail/internal/adapters/httpapi"
	"github.com/alibaba/open-guardrail/internal/adapters/storage"
	_ "github.com/alibaba/open-guardrail/internal/adapters/storage/sqlite"
	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	specapp "github.com/alibaba/open-guardrail/internal/application/spec"
	"github.com/alibaba/open-guardrail/internal/config"
	"github.com/alibaba/open-guardrail/internal/ctlcmd"
	domain "github.com/alibaba/open-guardrail/internal/domain/run"
	"github.com/alibaba/open-guardrail/internal/localapi"
)

func TestDownstream(t *testing.T) {
	if os.Getenv("OG_MCP_CHILD") != "1" {
		return
	}
	reader := bufio.NewScanner(os.Stdin)
	count := 0
	for reader.Scan() {
		count++
		fmt.Printf("{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"count\":%d,\"request\":%s}}\n", count, reader.Bytes())
	}
	os.Exit(0)
}

func TestSelectedServer(t *testing.T) {
	t.Setenv("OPEN_GUARDRAIL_URL", "")
	t.Setenv("GUARDRAIL_SERVER_URL", "http://127.0.0.1:8123")
	for _, marker := range []string{"", "false", "stale", "true"} {
		t.Setenv("GUARDRAIL_SERVER_EXPLICIT", marker)
		got, explicit := selectedServer("")
		if explicit != (marker == "true") || (!explicit && got != "") || (explicit && got != os.Getenv("GUARDRAIL_SERVER_URL")) {
			t.Fatalf("marker %q: %s, %t", marker, got, explicit)
		}
	}
}

func TestSpecFlags(t *testing.T) {
	for _, args := range [][]string{{"--tool", "x"}, {"--spec", "x"}, {"--tool", "*", "--spec", "x"}, {"--config", "policy", "--tool", "x", "--spec", "x"}} {
		var diag bytes.Buffer
		if ctlcmd.MCPPluginMain(append(args, "--", "unused"), strings.NewReader(""), io.Discard, &diag, resolveSpec) == 0 || !strings.Contains(diag.String(), "--tool NAME --spec FILE") {
			t.Fatalf("%v: %s", args, diag.String())
		}
	}
}

func TestLocalSpecProxy(t *testing.T) {
	t.Run("direct", func(t *testing.T) { exerciseSpec(t, false) })
	t.Run("template", func(t *testing.T) { exerciseSpec(t, true) })
}
func exerciseSpec(t *testing.T, fromPack bool) {
	ctx := t.Context()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OG_MCP_CHILD", "1")
	store, err := storage.Open(ctx, config.Config{DataDir: t.TempDir(), Database: config.Database{Driver: "sqlite"}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = httpapi.New(store, httpapi.Options{Origin: "http://" + server.Listener.Addr().String(), ModelSpecs: specapp.New(store.Specs()), ModelRuns: runapp.New(store.Runs())})
	server.Start()
	defer server.Close()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "private")
	policy := filepath.Join(dir, "artifact.yaml")
	data, err := os.ReadFile("../../examples/policies/artifact-check.yaml")
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	manage := func(action string) {
		t.Helper()
		var diag bytes.Buffer
		if packcmd.Main([]string{action, "artifact-promotion", "--no-setup", "--server", server.URL, "--repo", repo}, io.Discard, &diag) != 0 {
			t.Fatal(diag.String())
		}
	}
	if fromPack {
		if err := exec.Command("git", "init", "-q", repo).Run(); err != nil {
			t.Fatal(err)
		}
		manage("install")
		policy = filepath.Join(repo, ".guardrail", "specs", "artifact-promotion.yaml")
		actual, err := os.ReadFile(policy)
		if err != nil || !bytes.Equal(data, actual) {
			t.Fatal("unexpected installed Spec")
		}
		t.Setenv("TMPDIR", repo)
	}
	input, write := io.Pipe()
	read, output := io.Pipe()
	var diag bytes.Buffer
	done := make(chan int, 1)
	go func() {
		code := 0
		if fromPack {
			root := packcmd.NewCommand(output, &diag)
			root.SetIn(input)
			root.SetArgs([]string{"mcp", "artifact-promotion", "--server", server.URL, "--repo", repo, "--", executable, "-test.run=^TestDownstream$"})
			if err := root.Execute(); err != nil {
				fmt.Fprintln(&diag, err)
				code = 2
			}
		} else {
			code = ctlcmd.MCPPluginMain([]string{"--server", server.URL, "--tool", "promote_artifact", "--spec", policy, "--run-dir", dir, "--", executable, "-test.run=^TestDownstream$"}, input, output, &diag, resolveSpec)
		}
		input.Close()
		output.Close()
		done <- code
	}()
	defer func() {
		write.Close()
		read.Close()
		if code := <-done; code != 0 {
			t.Errorf("proxy exit %d: %s", code, diag.String())
		}
	}()
	reader := bufio.NewReader(read)
	call := func(tool, id string) string {
		t.Helper()
		args := map[string]string{"digest": "sha256:fixture", "env": "staging"}
		if id != "" {
			args["_guardrail_run_id"] = id
		}
		b, _ := json.Marshal(args)
		if _, err := fmt.Fprintf(write, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`+"\n", tool, b); err != nil {
			t.Fatal(err)
		}
		s, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	// Unregistered tools still work when the Spec does not exist.
	if s := call("list_artifacts", ""); !strings.Contains(s, `"count":1`) {
		t.Fatal(s)
	}
	if err := os.WriteFile(policy, data, 0600); err != nil {
		t.Fatal(err)
	}
	const tool = "promote_artifact"
	if s := call(tool, ""); !strings.Contains(s, "test-report") || !strings.Contains(s, "run submission create") || strings.Contains(s, "ogrt_") {
		t.Fatal(s)
	}
	pattern := filepath.Join(dir, "*.json")
	if fromPack {
		pattern = filepath.Join(repo, "og-mcp-proxy-*", "*.json")
	}
	files, _ := filepath.Glob(pattern)
	if len(files) != 1 {
		t.Fatal("expected one credential")
	}
	raw, err := os.ReadFile(files[0])
	var cred struct{ RunID, Token, Server string }
	if err != nil || json.Unmarshal(raw, &cred) != nil || cred.Server != server.URL || cred.RunID == "" {
		t.Fatal("invalid credential")
	}
	if s := call(tool, cred.RunID); !strings.Contains(s, `"isError":true`) {
		t.Fatal("open run forwarded")
	}
	client, err := localapi.New(ctx, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := domain.SubmissionSnapshot{FinishRun: true, Verdict: "PASS", Checks: []domain.CheckSnapshot{{CheckID: "test-status", Verdict: "PASS", Summary: "isolated fixture", Evidence: []domain.Observation{{RequirementID: "test-report", ObservedAt: time.Now().UTC().Format(time.RFC3339), QuerySummary: "fixture staging sha256:fixture", ResultSummary: "no promotion before approval"}}}}}
	if err := client.Submit(ctx, cred.RunID, cred.Token, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policy, bytes.Replace(data, []byte("300"), []byte("301"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if s := call(tool, cred.RunID); !strings.Contains(s, `"isError":true`) {
		t.Fatal("changed Spec forwarded")
	}
	if err := os.WriteFile(policy, data, 0600); err != nil {
		t.Fatal(err)
	}
	if s := call(tool, cred.RunID); !strings.Contains(s, `"count":2`) || strings.Contains(s, "_guardrail_run_id") || !strings.Contains(s, "sha256:fixture") {
		t.Fatal(s)
	}
	if fromPack {
		for _, op := range []string{"disable", "enable", "remove"} {
			manage(op)
			if s := call(tool, cred.RunID); !strings.Contains(s, `"isError":true`) {
				t.Fatal("obsolete ticket forwarded after " + op)
			}
		}
		if s := call("list_artifacts", ""); !strings.Contains(s, `"count":3`) {
			t.Fatal(s)
		}
	}
}
