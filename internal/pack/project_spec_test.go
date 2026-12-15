package pack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectSpecMigrationIdentityAndIsolation(t *testing.T) {
	p, err := LoadFS(fixtureFiles(t))
	if err != nil {
		t.Fatal(err)
	}
	store := &Store{Home: t.TempDir(), Repo: t.TempDir(), Scope: "project"}
	legacy := filepath.Join(store.Repo, ".guardrail", "rules.md")
	if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("Never swallow database write errors."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.CopyUserFiles(p); err != nil {
		t.Fatal(err)
	}
	view, err := store.ProjectPack(p)
	if err != nil || !strings.Contains(view.Spec.Spec.Instructions, "Never swallow database write errors.") {
		t.Fatalf("migration lost rules: %+v %v", view, err)
	}
	if view.Digest != p.Digest || view.SceneKey() != p.ProjectSceneKey(store.Repo) {
		t.Fatal("project edit changed cached identity or Scene resolution")
	}
	originalDigest, scene := view.SpecDigest, view.SceneKey()
	if err := os.WriteFile(legacy, []byte("Obsolete file edit."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.CopyUserFiles(p); err != nil {
		t.Fatal(err)
	}
	unchanged, err := store.ProjectPack(p)
	if err != nil || unchanged.SpecDigest != originalDigest {
		t.Fatal("legacy file remained a second rule source")
	}
	file := filepath.Join(store.Repo, p.ProjectSpecPath())
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(strings.Replace(string(data), "Never swallow", "Always propagate", 1), "Report OCR coverage", "Custom check. Report OCR coverage", 1))
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := store.ProjectPack(p)
	if err != nil || changed.SpecDigest == originalDigest || changed.SceneKey() != scene {
		t.Fatal("Spec edit did not preserve Scene and change canonical identity")
	}
	if strings.Contains(p.Spec.Spec.Checks[0].Instructions, "Custom check.") {
		t.Fatal("project view mutated the cached template")
	}
	other := &Store{Home: store.Home, Repo: t.TempDir(), Scope: "project"}
	if err := other.CopyUserFiles(p); err != nil {
		t.Fatal(err)
	}
	isolated, err := other.ProjectPack(p)
	if err != nil || isolated.SceneKey() == scene || isolated.SpecDigest == originalDigest {
		t.Fatal("different projects share mutable Policy state")
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatal("migration deleted user data")
	}
}

func TestProjectSpecRejectsInvalidIdentityAndSymlinks(t *testing.T) {
	p, err := LoadFS(fixtureFiles(t))
	if err != nil {
		t.Fatal(err)
	}
	store := &Store{Repo: t.TempDir()}
	if err := store.PrepareProjectSpec(p); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(store.Repo, p.ProjectSpecPath())
	for _, raw := range []string{"invalid", strings.Replace(p.SpecYAML, "name: ocr-push-gate", "name: other-policy", 1)} {
		if err := os.WriteFile(name, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ProjectPack(p); err == nil {
			t.Fatal("invalid or renamed project Spec was accepted")
		}
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "private.yaml")
	if err := os.WriteFile(target, []byte(p.SpecYAML), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Skip(err)
	}
	if err := store.PrepareProjectSpec(p); err == nil {
		t.Fatal("symlinked Spec was accepted")
	}
}
