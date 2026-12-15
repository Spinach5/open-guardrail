// Package pack implements immutable local ScenarioPacks and scoped activation.
package pack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/semver"
)

type Manifest struct {
	APIVersion string `yaml:"apiVersion" json:"apiVersion"`
	Kind       string `yaml:"kind" json:"kind"`
	Metadata   struct {
		Name        string   `yaml:"name" json:"name"`
		Version     string   `yaml:"version" json:"version"`
		Description string   `yaml:"description" json:"description"`
		Author      string   `yaml:"author" json:"author"`
		Channels    []string `yaml:"channels" json:"channels"`
	} `yaml:"metadata" json:"metadata"`
	Trust struct {
		Tier    string   `yaml:"tier" json:"tier"`
		Scripts []Script `yaml:"scripts" json:"scripts"`
	} `yaml:"trust" json:"trust"`
	Scene struct {
		Key      string `yaml:"key" json:"key"`
		Name     string `yaml:"name" json:"name"`
		SpecFile string `yaml:"specFile" json:"specFile"`
	} `yaml:"scene" json:"scene"`
	Trigger struct {
		Hook *HookTrigger `yaml:"hook" json:"hook,omitempty"`
		MCP  *MCPTrigger  `yaml:"mcp" json:"mcp,omitempty"`
	} `yaml:"trigger" json:"trigger"`
	Evaluator Evaluator  `yaml:"evaluator" json:"evaluator"`
	UserFiles []UserFile `yaml:"userFiles" json:"userFiles"`
}

type Script struct {
	Path   string `yaml:"path" json:"path"`
	SHA256 string `yaml:"sha256" json:"sha256"`
}
type UserFile struct {
	Source string `yaml:"source" json:"source"`
	Target string `yaml:"target" json:"target"`
}
type HookTrigger struct {
	Clients      []string `yaml:"clients" json:"clients"`
	ToolMatcher  string   `yaml:"toolMatcher" json:"toolMatcher"`
	MatchCommand string   `yaml:"matchCommand" json:"matchCommand"`
}
type MCPTrigger struct {
	Tools         []string       `yaml:"tools" json:"tools"`
	When          map[string]any `yaml:"when" json:"when,omitempty"`
	ReuseValidRun bool           `yaml:"reuseValidRun" json:"reuseValidRun"`
}
type Evaluator struct {
	Type           string  `yaml:"type" json:"type"`
	TimeoutSeconds int     `yaml:"timeoutSeconds" json:"timeoutSeconds"`
	Config         Config  `yaml:"config" json:"config"`
	Mapping        Mapping `yaml:"mapping" json:"mapping"`
}
type Config struct {
	BlockingSeverities []string `yaml:"blockingSeverities" json:"blockingSeverities,omitempty"`
	EnableAnalysis     bool     `yaml:"enableAnalysis" json:"enableAnalysis,omitempty"`
	SkipPreview        bool     `yaml:"skipPreview" json:"skipPreview,omitempty"`
	BackgroundFile     string   `yaml:"backgroundFile" json:"backgroundFile,omitempty"`
	MaxTokensBudget    int      `yaml:"maxTokensBudget" json:"maxTokensBudget,omitempty"`
	Command            string   `yaml:"command" json:"command,omitempty"`
	Args               []string `yaml:"args" json:"args,omitempty"`
}
type Mapping struct {
	CheckID               string `yaml:"checkId" json:"checkId"`
	ContextRequirementID  string `yaml:"contextRequirementId" json:"contextRequirementId"`
	FindingsRequirementID string `yaml:"findingsRequirementId" json:"findingsRequirementId"`
}
type Pack struct {
	Manifest    Manifest
	Spec        spec.Document
	SpecYAML    string
	SpecDigest  string
	Digest      string
	Files       map[string][]byte
	Root        string
	projectRoot string
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

// LoadFS captures the full pack once. The same bytes are validated, hashed and
// installed; later source edits cannot change what the installer publishes.
func LoadFS(source fs.FS) (*Pack, error) {
	p := &Pack{Files: map[string][]byte{}}
	total := 0
	err := fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("pack symlink is forbidden: %s", name)
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return fmt.Errorf("pack file must be regular and at most 1 MiB: %s", name)
		}
		total += int(info.Size())
		if total > 8<<20 || len(p.Files) >= 128 {
			return errors.New("pack exceeds 8 MiB or 128 files")
		}
		file, err := source.Open(name)
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(file, (1<<20)+1))
		file.Close()
		if readErr != nil || len(data) > 1<<20 {
			return fmt.Errorf("cannot read pack file %s", name)
		}
		p.Files[name] = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(p.Files["pack.yaml"]))
	decoder.KnownFields(true)
	if err := decoder.Decode(&p.Manifest); err != nil {
		return nil, fmt.Errorf("invalid pack.yaml: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("pack.yaml requires exactly one YAML document")
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(p.Files))
	for name := range p.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	var identity bytes.Buffer
	for _, name := range names {
		fmt.Fprintf(&identity, "%s\x00%s\n", name, localdaemon.Digest(p.Files[name]))
	}
	p.Digest = localdaemon.Digest(identity.Bytes())
	return p, nil
}

func (p *Pack) validate() error {
	m := &p.Manifest
	if m.APIVersion != "guardrail.open/v1alpha1" || m.Kind != "ScenarioPack" ||
		!namePattern.MatchString(m.Metadata.Name) || !semver.IsValid("v"+m.Metadata.Version) ||
		strings.TrimSpace(m.Metadata.Description) == "" || strings.TrimSpace(m.Metadata.Author) == "" {
		return errors.New("ScenarioPack requires apiVersion, kind and valid name/version/description/author")
	}
	if !spec.ValidName(m.Scene.Key) || strings.TrimSpace(m.Scene.Name) == "" || m.Scene.SpecFile != "spec.yaml" {
		return errors.New("Scene requires a valid key, name and specFile: spec.yaml")
	}
	seen := map[string]bool{}
	for _, channel := range m.Metadata.Channels {
		if (channel != "hook" && channel != "mcp") || seen[channel] {
			return errors.New("channels must contain distinct hook or mcp entries")
		}
		seen[channel] = true
	}
	if len(seen) == 0 || (seen["hook"] && m.Trigger.Hook == nil) || (seen["mcp"] && m.Trigger.MCP == nil) {
		return errors.New("each declared channel requires its trigger")
	}
	if h := m.Trigger.Hook; h != nil {
		if len(h.Clients) == 0 {
			return errors.New("hook triggers require clients")
		}
		for _, client := range h.Clients {
			if client != "claude-code" && client != "codex" {
				return errors.New("unknown hook client")
			}
		}
		if h.ToolMatcher == "" {
			h.ToolMatcher = "Bash|shell|local_shell|exec_command"
		}
		if _, err := regexp.Compile(h.ToolMatcher); err != nil {
			return errors.New("invalid hook toolMatcher")
		}
	}
	if m.Trust.Tier == "" {
		m.Trust.Tier = "declarative"
	}
	if m.Trust.Tier != "declarative" && m.Trust.Tier != "scripted" {
		return errors.New("trust.tier must be declarative or scripted")
	}
	if p.IsTemplate() {
		if err := p.validateTemplate(); err != nil {
			return err
		}
	}
	if m.Trust.Tier == "declarative" {
		if len(m.Trust.Scripts) != 0 || m.Evaluator.Type == "external-command" {
			return errors.New("external commands require scripted trust")
		}
		for name := range p.Files {
			if name != "pack.yaml" && name != "spec.yaml" && name != "rules.md" {
				return fmt.Errorf("declarative pack contains an undeclared file: %s", name)
			}
		}
	}
	scripts := map[string]bool{}
	for _, script := range m.Trust.Scripts {
		if !safeRelative(script.Path) || scripts[script.Path] || p.Files[script.Path] == nil ||
			localdaemon.Digest(p.Files[script.Path]) != strings.TrimPrefix(script.SHA256, "sha256:") {
			return errors.New("script path or SHA-256 does not match pack contents")
		}
		scripts[script.Path] = true
	}
	switch m.Evaluator.Type {
	case "ocr", "headless-agent", "manual":
	case "external-command":
		if !scripts[m.Evaluator.Config.Command] {
			return errors.New("external-command config.command must name a hashed trust.scripts entry")
		}
	default:
		return errors.New("unsupported evaluator type")
	}
	if m.Evaluator.TimeoutSeconds == 0 {
		m.Evaluator.TimeoutSeconds = 120
	}
	if m.Evaluator.TimeoutSeconds < 1 || m.Evaluator.TimeoutSeconds > 300 || m.Evaluator.Config.MaxTokensBudget < 0 {
		return errors.New("evaluator timeout must be 1-300 seconds and token budget nonnegative")
	}
	if m.Evaluator.Config.BackgroundFile != "" && !safeTarget(m.Evaluator.Config.BackgroundFile) {
		return errors.New("evaluator backgroundFile must be inside .guardrail/")
	}
	for _, file := range m.UserFiles {
		if !safeRelative(file.Source) || p.Files[file.Source] == nil || !safeTarget(file.Target) {
			return errors.New("userFiles sources must be inside the pack and targets inside .guardrail/")
		}
	}
	p.SpecYAML = string(p.Files[m.Scene.SpecFile])
	canonical, digest, err := spec.Validate(p.SpecYAML)
	if err != nil {
		return fmt.Errorf("invalid pack Spec: %w", err)
	}
	if err := json.Unmarshal([]byte(canonical), &p.Spec); err != nil {
		return err
	}
	p.SpecDigest = digest
	unknownCount := 0
	for _, check := range p.Spec.Spec.Checks {
		for _, requirement := range check.EvidenceRequirements {
			for _, verdict := range requirement.AppliesToVerdicts {
				if verdict == "UNKNOWN" {
					unknownCount++
				}
			}
		}
	}
	if unknownCount > 100 {
		return errors.New("Spec UNKNOWN fallback exceeds the 100-observation submission limit")
	}
	if m.Evaluator.Type == "ocr" {
		for _, severity := range m.Evaluator.Config.BlockingSeverities {
			if severity != "critical" && severity != "high" && severity != "medium" && severity != "low" {
				return errors.New("blockingSeverities must contain critical, high, medium or low")
			}
		}
		if len(p.Spec.Spec.Checks) != 1 || p.Spec.Spec.Checks[0].ID != m.Evaluator.Mapping.CheckID {
			return errors.New("OCR packs require one Spec check matching evaluator.mapping.checkId")
		}
		ids := map[string]bool{}
		for _, requirement := range p.Spec.Spec.Checks[0].EvidenceRequirements {
			ids[requirement.ID] = true
		}
		if !ids[m.Evaluator.Mapping.ContextRequirementID] || !ids[m.Evaluator.Mapping.FindingsRequirementID] {
			return errors.New("OCR mapping must reference existing context and findings requirements")
		}
	}
	return nil
}

func safeRelative(name string) bool {
	if name == "" || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for _, component := range strings.Split(name, "/") {
		if component == "." || component == ".." {
			return false
		}
	}
	return path.Clean(name) == name
}

func safeTarget(name string) bool {
	if !safeRelative(name) || !strings.HasPrefix(name, ".guardrail/") {
		return false
	}
	for _, reserved := range []string{".guardrail/packs.lock.json", ".guardrail/packs.lock.json.lck"} {
		if name == reserved || strings.HasPrefix(name, reserved+"/") {
			return false
		}
	}
	return true
}

func (p *Pack) HasChannel(channel string) bool {
	for _, value := range p.Manifest.Metadata.Channels {
		if value == channel {
			return true
		}
	}
	return false
}

// SceneKey isolates concurrently installed pack versions in the shared local
// service. The manifest's declared Scene remains the human-readable prefix.
func (p *Pack) SceneKey() string {
	key := p.Manifest.Scene.Key
	if len(key) > 110 {
		key = key[:110]
	}
	return key + "-" + p.Digest[:12]
}
