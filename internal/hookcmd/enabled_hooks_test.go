package hookcmd

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alibaba/open-guardrail/internal/pack"
	builtin "github.com/alibaba/open-guardrail/packs"
)

func TestEnabledHooksRejectsInvalidMatcherInCachedManifest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo, _, _ := gitFixture(t)
	source, err := fs.Sub(builtin.Files, "ocr-push-gate")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.LoadFS(source)
	if err != nil {
		t.Fatal(err)
	}
	store, err := pack.NewStore(repo, "project")
	if err != nil {
		t.Fatal(err)
	}
	entry, err := store.Cache(p, "builtin:ocr-push-gate", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(entry); err != nil {
		t.Fatal(err)
	}
	if packs, err := enabledHooks(store, "claude-code", "Bash"); err != nil || len(packs) != 1 {
		t.Fatalf("valid pack was not selected: %v", err)
	}
	path := filepath.Join(store.Home, "packs", entry.Name, entry.Version, "pack.yaml")
	data := strings.Replace(string(p.Files["pack.yaml"]), "toolMatcher: Bash|shell|local_shell|exec_command", `toolMatcher: "["`, 1)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := enabledHooks(store, "claude-code", "Bash"); err == nil || !strings.Contains(err.Error(), "invalid hook toolMatcher") {
		t.Fatalf("invalid matcher was silently skipped: %v", err)
	}
}
