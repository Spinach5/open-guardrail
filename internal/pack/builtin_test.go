package pack

import (
	"encoding/json"
	"io/fs"
	"slices"
	"sort"
	"testing"

	builtin "github.com/alibaba/open-guardrail/packs"
)

type registryPack struct {
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Channels    []string `json:"channels"`
	TrustTier   string   `json:"trustTier"`
	Description string   `json:"description"`
	Source      string   `json:"source"`
}

func readBuiltinRegistry(t *testing.T) []registryPack {
	t.Helper()
	data, err := builtin.Files.ReadFile("registry.json")
	if err != nil {
		t.Fatal(err)
	}
	var registry struct {
		SchemaVersion string         `json:"schemaVersion"`
		Packs         []registryPack `json:"packs"`
	}
	if err := json.Unmarshal(data, &registry); err != nil {
		t.Fatal(err)
	}
	if registry.SchemaVersion != "guardrail.registry/v1" {
		t.Fatalf("unexpected registry schema: %q", registry.SchemaVersion)
	}
	return registry.Packs
}

func TestBuiltinPacksMatchRegistry(t *testing.T) {
	entries, err := fs.ReadDir(builtin.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	directoryNames := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() {
			directoryNames[entry.Name()] = true
		}
	}
	if len(directoryNames) == 0 {
		t.Fatal("no built-in pack directories found")
	}

	registered := map[string]bool{}
	for _, item := range readBuiltinRegistry(t) {
		t.Run(item.Name, func(t *testing.T) {
			if registered[item.Name] {
				t.Fatalf("duplicate registry entry %q", item.Name)
			}
			registered[item.Name] = true
			if item.Source != "builtin:"+item.Name {
				t.Fatalf("source %q does not identify built-in pack %q", item.Source, item.Name)
			}
			if !directoryNames[item.Name] {
				t.Fatalf("registry entry has no pack directory %q", item.Name)
			}
			sub, err := fs.Sub(builtin.Files, item.Name)
			if err != nil {
				t.Fatal(err)
			}
			p, err := LoadFS(sub)
			if err != nil {
				t.Fatal(err)
			}
			if p.Manifest.Metadata.Name != item.Name || p.Manifest.Metadata.Version != item.Version ||
				p.Manifest.Metadata.Description != item.Description || !slices.Equal(p.Manifest.Metadata.Channels, item.Channels) ||
				p.Manifest.Trust.Tier != item.TrustTier {
				t.Fatalf("registry entry does not match pack.yaml: %+v", p.Manifest.Metadata)
			}
		})
	}

	var unregistered []string
	for name := range directoryNames {
		if !registered[name] {
			unregistered = append(unregistered, name)
		}
	}
	sort.Strings(unregistered)
	if len(unregistered) > 0 {
		t.Fatalf("built-in pack directories missing from registry.json: %v", unregistered)
	}
}

func TestTestIntegrityGateIsCommitTemplate(t *testing.T) {
	sub, err := fs.Sub(builtin.Files, "test-integrity-gate")
	if err != nil {
		t.Fatal(err)
	}
	p, err := LoadFS(sub)
	if err != nil {
		t.Fatal(err)
	}
	if !p.IsTemplate() {
		t.Fatal("test-integrity-gate must install as a command template")
	}
	op := p.Operation()
	if op.Command != "git commit" || op.Agent != "all" || op.Tool != "" {
		t.Fatalf("unexpected operation index: %+v", op)
	}
	if p.Manifest.Evaluator.Type != "manual" || p.Manifest.Trust.Tier != "declarative" {
		t.Fatalf("unexpected evaluator or trust tier: %+v %+v", p.Manifest.Evaluator, p.Manifest.Trust)
	}
	if len(p.Spec.Spec.Checks) != 1 || p.Spec.Spec.Checks[0].ID != "test-integrity" {
		t.Fatalf("unexpected checks: %+v", p.Spec.Spec.Checks)
	}
}
