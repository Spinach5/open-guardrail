package pack

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/alibaba/open-guardrail/internal/localdaemon"
	builtin "github.com/alibaba/open-guardrail/packs"
)

func fixtureFiles(t *testing.T) fstest.MapFS {
	t.Helper()
	files := fstest.MapFS{}
	for _, name := range []string{"pack.yaml", "spec.yaml"} {
		data, err := builtin.Files.ReadFile("ocr-push-gate/" + name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: data, Mode: 0600}
	}
	return files
}

func TestScriptedTrustAndContent(t *testing.T) {
	files := fixtureFiles(t)
	code := []byte("#!/bin/sh\nexit 0\n")
	files["check.sh"] = &fstest.MapFile{Data: code}
	raw := strings.Replace(string(files["pack.yaml"].Data), "tier: declarative", "tier: scripted\n  scripts:\n    - path: check.sh\n      sha256: "+localdaemon.Digest(code), 1)
	raw = strings.Replace(raw, "type: ocr", "type: external-command", 1)
	files["pack.yaml"].Data = []byte(strings.Replace(raw, "config:", "config:\n    command: check.sh", 1))
	p, err := LoadFS(files)
	if err != nil {
		t.Fatal(err)
	}
	store := Store{Home: t.TempDir()}
	if _, err = store.Cache(p, "local", false); err == nil {
		t.Fatal("missing explicit trust")
	}
	entry, err := store.Cache(p, "local", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Cached(entry); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(store.Home, "packs", entry.Name, entry.Version, "check.sh"), []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Cached(entry); err == nil {
		t.Fatal("trusted modified script")
	}
}

func TestPackRejectsUnknownFieldsAndEscapingTargets(t *testing.T) {
	for _, target := range []string{"../outside", ".guardrail/../../outside", "/tmp/outside",
		".claude/settings.json", ".codex/hooks.json", ".git/config", ".guardrail/packs.lock.json",
		".guardrail/packs.lock.json.lck", ".guardrail/packs.lock.json/child", ".guardrail/packs.lock.json.lck/child"} {
		t.Run(target, func(t *testing.T) {
			files := fixtureFiles(t)
			files["pack.yaml"].Data = []byte(strings.ReplaceAll(string(files["pack.yaml"].Data), "target: .guardrail/specs/ocr-push-gate.yaml", "target: "+target))
			if _, err := LoadFS(files); err == nil {
				t.Fatal("unsafe target was accepted")
			}
		})
	}
	files := fixtureFiles(t)
	files["pack.yaml"].Data = append(files["pack.yaml"].Data, []byte("\nunknownField: true\n")...)
	if _, err := LoadFS(files); err == nil {
		t.Fatal("unknown manifest field was accepted")
	}
	files = fixtureFiles(t)
	files["other.sh"] = &fstest.MapFile{Data: []byte("echo unexpected"), Mode: 0700}
	if _, err := LoadFS(files); err == nil {
		t.Fatal("declarative pack accepted an extra executable")
	}
	files = fixtureFiles(t)
	files["spec.yaml"].Mode = fs.ModeSymlink
	if _, err := LoadFS(files); err == nil {
		t.Fatal("pack symlink was accepted")
	}
}

func TestCopyUserFilesRejectsEmptyRepoBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	p, err := LoadFS(fixtureFiles(t))
	if err != nil {
		t.Fatal(err)
	}
	store := &Store{Home: t.TempDir(), Scope: "user"}
	if err := store.CopyUserFiles(p); err == nil {
		t.Fatal("empty project root wrote into the caller's working directory")
	}
	if _, err := os.Stat(filepath.Join(dir, ".guardrail")); !os.IsNotExist(err) {
		t.Fatalf("failed copy left files in the working directory: %v", err)
	}
}

func TestPackCacheIntegrityAndProjectTombstones(t *testing.T) {
	p, err := LoadFS(fixtureFiles(t))
	if err != nil {
		t.Fatal(err)
	}
	store := &Store{Home: t.TempDir(), Repo: t.TempDir(), Scope: "user"}
	entry, err := store.Cache(p, "builtin:ocr-push-gate", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(entry); err != nil {
		t.Fatal(err)
	}
	store.Scope = "project"
	effective, err := store.Effective()
	if err != nil || len(effective) != 1 {
		t.Fatalf("global pack not effective: %v %v", effective, err)
	}
	entry.Enabled = false
	if err := store.Put(entry); err != nil {
		t.Fatal(err)
	}
	effective, err = store.Effective()
	if err != nil || len(effective) != 0 {
		t.Fatalf("project disable did not override user enable: %v %v", effective, err)
	}
	cache := filepath.Join(store.Home, "packs", entry.Name, entry.Version, "spec.yaml")
	if err := os.WriteFile(cache, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Cached(entry); err == nil {
		t.Fatal("tampered cached pack was accepted")
	}
}

func TestUserFilesPreserveExistingContentAndRejectSymlinkParents(t *testing.T) {
	p, err := LoadFS(fixtureFiles(t))
	if err != nil {
		t.Fatal(err)
	}
	store := &Store{Home: t.TempDir(), Repo: t.TempDir(), Scope: "project"}
	if err := store.CopyUserFiles(p); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(store.Repo, ".guardrail", "specs", "ocr-push-gate.yaml")
	if err := os.WriteFile(name, []byte("user-owned rules"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.CopyUserFiles(p); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(name)
	if string(data) != "user-owned rules" {
		t.Fatal("existing rules were overwritten")
	}
	store.Repo = t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(store.Repo, ".guardrail")); err != nil {
		t.Skip(err)
	}
	if err := store.CopyUserFiles(p); err == nil {
		t.Fatal("symlink target directory was accepted")
	}
	if _, err := os.Stat(filepath.Join(outside, "specs", "ocr-push-gate.yaml")); !os.IsNotExist(err) {
		t.Fatal("user file escaped through the symlink")
	}
}
