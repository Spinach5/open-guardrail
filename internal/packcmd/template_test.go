package packcmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alibaba/open-guardrail/internal/hookcmd"
	"github.com/alibaba/open-guardrail/internal/localapi"
	"github.com/alibaba/open-guardrail/internal/pack"
)

func TestBuiltinNameCollision(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("artifact-promotion", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSource("artifact-promotion"); err == nil || !strings.Contains(err.Error(), "ambiguous source") {
		t.Fatal(err)
	}
	if _, err := loadSource("builtin:artifact-promotion"); err != nil {
		t.Fatal(err)
	}
}
func TestTemplateLifecycle(t *testing.T) {
	store, _ := packFixture(t)
	server := testService(t)
	const name = "artifact-promotion"
	const command = "artifact promote --digest sha256:abc"
	common := []string{"--repo", store.Repo, "--server", server, "--format", "json", "--agent", "claude-code"}
	manage := func(want int, args ...string) string {
		t.Helper()
		var out, diag bytes.Buffer
		if got := Main(append(append([]string{}, common...), args...), &out, &diag); got != want {
			t.Fatalf("%v: %d %s", args, got, diag.String())
		}
		return out.String() + diag.String()
	}
	hook := func(want int, args ...string) string {
		t.Helper()
		var out, diag bytes.Buffer
		if got := hookcmd.Main(append(append([]string{}, common...), args...), nil, &out, &diag); got != want {
			t.Fatalf("%v: %d %s", args, got, diag.String())
		}
		return out.String() + diag.String()
	}
	op := func() pack.Operation {
		entries, err := store.Entries()
		if err != nil || entries[name].Operation == nil {
			t.Fatal("missing operation", err)
		}
		return *entries[name].Operation
	}
	if err := os.WriteFile(filepath.Join(store.Repo, "guardrailctl-hook"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", store.Repo+string(os.PathListSeparator)+os.Getenv("PATH"))
	hook(0, "add", "--command", "artifact stage", "--spec", "../../examples/policies/artifact-check.yaml")
	preview := manage(0, "install", name, "--dry-run")
	if !strings.Contains(preview, "promote_artifact") || !strings.Contains(preview, "artifact promote") {
		t.Fatal(preview)
	}
	manage(0, "install", name)
	original := op()
	if s := hook(0, "list"); !strings.Contains(s, name) || !strings.Contains(s, "stage") {
		t.Fatal(s)
	}
	child := filepath.Join(store.Repo, "nested")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	testGit(t, child, "init", "-q")
	if s := manage(2, "install", name, "--repo", child); !strings.Contains(s, "ancestor") {
		t.Fatal(s)
	}

	manage(0, "install", "builtin:"+name)
	if op() != original {
		t.Fatal("reinstall changed registration")
	}
	if got := hook(0, "check", "--command", "artifact list"); got != "" {
		t.Fatal(got)
	}
	denial := hook(2, "check", "--command", command)
	_, id, ok := strings.Cut(denial, "hook prepare --request ")
	if !ok || !strings.Contains(denial, "test-report") {
		t.Fatal(denial)
	}
	var result struct{ RunID string }
	if json.Unmarshal([]byte(hook(0, "prepare", "--request", strings.TrimSpace(id))), &result) != nil || result.RunID == "" {
		t.Fatal("missing Run")
	}
	policy := filepath.Join(store.Repo, ".guardrail", "specs", name+".yaml")
	data, err := os.ReadFile(policy)
	if err != nil {
		t.Fatal(err)
	}
	custom := bytes.Replace(data, []byte("300"), []byte("301"), 1)
	if err := os.WriteFile(policy, custom, 0600); err != nil {
		t.Fatal(err)
	}
	if s := hook(2, "check", "--command", command); !strings.Contains(s, "Spec changed") {
		t.Fatal(s)
	}
	manage(0, "enable", name)
	edited := op()
	if edited.SpecDigest == original.SpecDigest || edited.Revision == original.Revision {
		t.Fatal("edited Spec not synchronized")
	}
	manage(0, "disable", name)
	hook(0, "check", "--command", command)
	hook(2, "check", "--command", "artifact stage")
	manage(0, "enable", name)
	if op().Generation == edited.Generation {
		t.Fatal("re-enabled stale registration")
	}
	hook(2, "check", "--command", command)
	cached := filepath.Join(store.Home, "packs", name, "0.1.0", "spec.yaml")
	if err := os.WriteFile(cached, custom, 0600); err != nil {
		t.Fatal(err)
	}
	hook(0, "check", "--command", "artifact list")
	if s := hook(2, "check", "--command", command); !strings.Contains(s, "cached pack") {
		t.Fatal(s)
	}
	manage(0, "remove", name)
	hook(0, "check", "--command", command)
	if s := hook(2, "check", "--command", "artifact stage"); !strings.Contains(s, "hook prepare") {
		t.Fatal(s)
	}
	client, err := localapi.New(t.Context(), server)
	if err != nil {
		t.Fatal(err)
	}
	run, err := client.Run(t.Context(), result.RunID)
	if err != nil || run.PolicyRevisionId != original.Revision {
		t.Fatal("lost historical Run", err)
	}
	if got, err := os.ReadFile(policy); err != nil || !bytes.Equal(got, custom) {
		t.Fatal("lost editable Spec")
	}
}
