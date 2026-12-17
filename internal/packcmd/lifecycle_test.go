package packcmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alibaba/open-guardrail/internal/hookcmd"
	"github.com/alibaba/open-guardrail/internal/pack"
)

func packFixture(t *testing.T) (*pack.Store, *pack.Pack) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("OPEN_GUARDRAIL_URL", "")
	t.Setenv("GUARDRAIL_SERVER_EXPLICIT", "")
	repo := t.TempDir()
	testGit(t, repo, "init", "-q", "--initial-branch=main")
	store, err := pack.NewStore(repo, "project")
	if err != nil {
		t.Fatal(err)
	}
	p, err := loadSource("ocr-push-gate")
	if err != nil {
		t.Fatal(err)
	}
	return store, p
}

func TestInvalidActivationOptionsHaveNoSideEffects(t *testing.T) {
	for _, flags := range [][]string{
		{"--agent", "unknown"}, {"--scope", "unknown"},
		{"--server", "https://example.invalid"},
		{"--dry-run", "--agent", "unknown"},
		{"--dry-run", "--server", "https://example.invalid"},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			store, _ := packFixture(t)
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer server.Close()
			args := []string{"install", "ocr-push-gate", "--repo", store.Repo, "--server", server.URL, "--format", "json"}
			var out, diagnostic bytes.Buffer
			if code := Main(append(args, flags...), &out, &diagnostic); code != 2 {
				t.Fatalf("invalid options accepted: %d %s %s", code, out.String(), diagnostic.String())
			}
			if requests.Load() != 0 {
				t.Fatal("invalid options contacted the service")
			}
			for _, path := range []string{filepath.Join(store.Home, "packs"), filepath.Join(store.Repo, ".guardrail"), filepath.Join(store.Repo, ".claude"), filepath.Join(store.Repo, ".codex")} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("invalid options wrote %s: %v", path, err)
				}
			}
		})
	}
}

func TestBuiltinInstallKeepsCanonicalSource(t *testing.T) {
	server := testService(t)
	for _, source := range []string{"ocr-push-gate", "builtin:ocr-push-gate"} {
		t.Run(source, func(t *testing.T) {
			store, _ := packFixture(t)
			var out, diagnostic bytes.Buffer
			if code := Main([]string{"install", source, "--repo", store.Repo, "--server", server, "--no-setup", "--format", "json"}, &out, &diagnostic); code != 0 {
				t.Fatalf("install failed: %d %s %s", code, out.String(), diagnostic.String())
			}
			entries, err := store.Entries()
			if err != nil || entries["ocr-push-gate"].Source != "builtin:ocr-push-gate" || !entries["ocr-push-gate"].Enabled {
				t.Fatalf("wrong installed source: %+v %v", entries, err)
			}
		})
	}
}

func TestFirstInstallActivationFailureCanBeRetried(t *testing.T) {
	store, p := packFixture(t)
	unavailable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer unavailable.Close()
	args := []string{"install", "ocr-push-gate", "--repo", store.Repo, "--no-setup", "--format", "json"}
	var out, diagnostic bytes.Buffer
	if code := Main(append(args, "--server", unavailable.URL), &out, &diagnostic); code != 2 ||
		!strings.Contains(diagnostic.String(), "rerun pack install with the same source and scope") {
		t.Fatalf("unexpected first-install failure: %d %s %s", code, out.String(), diagnostic.String())
	}
	if _, err := pack.LoadDir(filepath.Join(store.Home, "packs", p.Manifest.Metadata.Name, p.Manifest.Metadata.Version)); err != nil {
		t.Fatalf("failed activation lost cached pack: %v", err)
	}
	if entries, err := store.Entries(); err != nil || len(entries) != 0 {
		t.Fatalf("failed first installation recorded a lock entry: %+v %v", entries, err)
	}
	rules := filepath.Join(store.Repo, ".guardrail", "specs", "ocr-push-gate.yaml")
	if _, err := os.ReadFile(rules); err != nil {
		t.Fatalf("failed activation lost user rules: %v", err)
	}
	customRules := []byte(strings.Replace(p.SpecYAML, "Missing coverage", "Preserve user edits. Missing coverage", 1))
	if err := os.WriteFile(rules, customRules, 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	diagnostic.Reset()
	if code := Main(append(args, "--server", testService(t)), &out, &diagnostic); code != 0 {
		t.Fatalf("retry failed: %d %s %s", code, out.String(), diagnostic.String())
	}
	if entries, err := store.Entries(); err != nil || !entries[p.Manifest.Metadata.Name].Enabled {
		t.Fatalf("retry did not enable pack: %+v %v", entries, err)
	}
	if data, err := os.ReadFile(rules); err != nil || !bytes.Equal(data, customRules) {
		t.Fatalf("retry replaced user rules: %q %v", data, err)
	}
}

func TestSearchChannelValidation(t *testing.T) {
	store, _ := packFixture(t)
	for _, channel := range []string{"", "hook", "mcp", "hookk", "HOOK"} {
		t.Run(channel, func(t *testing.T) {
			var out, diagnostic bytes.Buffer
			code := Main([]string{"search", "--repo", store.Repo, "--channel", channel, "--format", "json"}, &out, &diagnostic)
			if channel == "hookk" || channel == "HOOK" {
				if code != 2 || !strings.Contains(diagnostic.String(), "--channel must be hook or mcp") {
					t.Fatalf("invalid channel accepted: %d %s %s", code, out.String(), diagnostic.String())
				}
				return
			}
			var values []map[string]any
			if code != 0 || json.Unmarshal(out.Bytes(), &values) != nil {
				t.Fatalf("valid search failed: %d %s %s", code, out.String(), diagnostic.String())
			}
			if len(values) == 0 || (channel == "mcp" && (len(values) != 1 || values[0]["name"] != "artifact-promotion")) {
				t.Fatalf("unexpected built-in channel results for %q: %s", channel, out.String())
			}
		})
	}
}

func TestEnableDryRunChecksIntegrityWithoutActivation(t *testing.T) {
	store, p := packFixture(t)
	entry, err := store.Cache(p, "builtin:ocr-push-gate", false)
	if err != nil {
		t.Fatal(err)
	}
	entry.Enabled = false
	if err := store.Put(entry); err != nil {
		t.Fatal(err)
	}
	args := []string{"enable", entry.Name, "--repo", store.Repo, "--server", "http://127.0.0.1:1", "--dry-run", "--format", "json"}
	var out, diagnostic bytes.Buffer
	if code := Main(args, &out, &diagnostic); code != 0 {
		t.Fatalf("valid preview failed: %s %s", out.String(), diagnostic.String())
	}
	entries, err := store.Entries()
	if err != nil || entries[entry.Name].Enabled {
		t.Fatal("dry-run enabled the pack")
	}
	if _, err := os.Stat(filepath.Join(store.Repo, ".guardrail", "specs", "ocr-push-gate.yaml")); !os.IsNotExist(err) {
		t.Fatal("dry-run copied rules")
	}
	if err := os.WriteFile(filepath.Join(store.Home, "packs", entry.Name, entry.Version, "spec.yaml"), []byte(strings.Replace(p.SpecYAML, "Missing coverage", "Tampered cache. Missing coverage", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	diagnostic.Reset()
	if code := Main(args, &out, &diagnostic); code != 2 || !strings.Contains(diagnostic.String(), "cached pack contents differ") {
		t.Fatalf("tampered preview succeeded: %d %s %s", code, out.String(), diagnostic.String())
	}
}

func TestPackRemovalPreservesSharedRegistrationAndOtherScope(t *testing.T) {
	for _, scope := range []string{"project", "user"} {
		t.Run(scope, func(t *testing.T) {
			store, p := packFixture(t)
			userStore, err := pack.NewStore(store.Repo, "user")
			if err != nil {
				t.Fatal(err)
			}
			entry, err := store.Cache(p, "builtin:ocr-push-gate", false)
			if err != nil {
				t.Fatal(err)
			}
			if err := userStore.Put(entry); err != nil {
				t.Fatal(err)
			}
			projectEntry := entry
			projectEntry.Enabled = scope == "user"
			if err := store.Put(projectEntry); err != nil {
				t.Fatal(err)
			}
			if err := store.CopyUserFiles(p); err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "guardrailctl-hook"), []byte("#!/bin/sh\nexit 2\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			records, err := hookcmd.Setup(store.Repo, scope, "claude-code", false)
			if err != nil || len(records) != 1 {
				t.Fatalf("setup failed: %v", err)
			}
			before, err := os.ReadFile(records[0].Config)
			if err != nil {
				t.Fatal(err)
			}
			var out, diagnostic bytes.Buffer
			if code := Main([]string{"remove", entry.Name, "--repo", store.Repo, "--scope", scope, "--agent", "claude-code", "--format", "json"}, &out, &diagnostic); code != 0 {
				t.Fatalf("remove failed: %d %s %s", code, out.String(), diagnostic.String())
			}
			after, err := os.ReadFile(records[0].Config)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("pack removal changed shared Hook registration")
			}
			selected := store
			if scope == "user" {
				selected = userStore
			}
			entries, err := selected.Entries()
			if err != nil || len(entries) != 0 {
				t.Fatalf("selected entry was not removed: %+v %v", entries, err)
			}
			effective, err := store.Effective()
			if err != nil || len(effective) != 1 || effective[0].Name != entry.Name {
				t.Fatalf("other scope lost protection: %+v %v", effective, err)
			}
			if _, err := store.Cached(entry); err != nil {
				t.Fatalf("shared cache was removed: %v", err)
			}
			if _, err := os.Stat(filepath.Join(store.Repo, ".guardrail", "specs", "ocr-push-gate.yaml")); err != nil {
				t.Fatal("user rules were removed")
			}
		})
	}
}

func TestUserInstallWithoutProjectReportsPendingScene(t *testing.T) {
	for _, dry := range []bool{true, false} {
		t.Run(map[bool]string{true: "dry-run", false: "install"}[dry], func(t *testing.T) {
			packFixture(t)
			outside := t.TempDir()
			var out, diagnostic bytes.Buffer
			args := []string{"install", "ocr-push-gate", "--scope", "user", "--repo", outside, "--no-setup", "--server", testService(t), "--format", "json"}
			if dry {
				args = append(args, "--dry-run")
			}
			if code := Main(args, &out, &diagnostic); code != 0 {
				t.Fatalf("install: %d %s %s", code, out.String(), diagnostic.String())
			}
			var value map[string]any
			if err := json.Unmarshal(out.Bytes(), &value); err != nil {
				t.Fatal(err)
			}
			if value["scene"] != nil || value["sceneState"] != "pending_project" || !strings.Contains(value["sceneNextStep"].(string), "hook eval --repo") {
				t.Fatalf("receipt invented a Scene: %s", out.String())
			}
		})
	}
}
