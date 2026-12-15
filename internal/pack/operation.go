package pack

import (
	"errors"
	"regexp"
	"strings"
)

// Operation is the local match index. It contains neither executable code nor a decision.
type Operation struct {
	Command    string `json:"command,omitempty"`
	Agent      string `json:"agent,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Scene      string `json:"scene"`
	Revision   string `json:"revision"`
	SpecDigest string `json:"specDigest"`
	Generation string `json:"generation"`
}

func (p *Pack) IsTemplate() bool {
	return p.HasChannel("mcp") || (p.HasChannel("hook") && p.Manifest.Trigger.Hook.MatchCommand != "git-push")
}

func (p *Pack) Operation() Operation {
	var op Operation
	if p.HasChannel("hook") {
		h := p.Manifest.Trigger.Hook
		op.Command = h.MatchCommand
		op.Agent = "all"
		if len(h.Clients) == 1 {
			op.Agent = h.Clients[0]
		}
	}
	if p.HasChannel("mcp") {
		op.Tool = p.Manifest.Trigger.MCP.Tools[0]
	}
	return op
}

// Only a matching call may load the cache and editable Spec.
func (s *Store) VerifyOperation(name string, op Operation) (*Pack, error) {
	entries, err := s.Entries()
	if err != nil {
		return nil, err
	}
	e := entries[name]
	if !e.Enabled || e.Operation == nil || *e.Operation != op || op.Generation == "" {
		return nil, errors.New("pack registration changed; check pack list")
	}
	cached, err := s.Cached(e)
	if err != nil {
		return nil, err
	}
	if !cached.IsTemplate() {
		return nil, errors.New("expected an operation template")
	}
	expected := cached.Operation()
	if op.Command != expected.Command || op.Tool != expected.Tool || (op.Agent != expected.Agent && (expected.Agent != "all" || (op.Agent != "codex" && op.Agent != "claude-code"))) {
		return nil, errors.New("installed triggers differ from the pack")
	}
	project, err := s.ProjectPack(cached)
	if err != nil {
		return nil, err
	}
	if op.Scene != project.SceneKey() || op.SpecDigest != project.SpecDigest {
		return nil, errors.New("project Spec changed; review and repeat pack enable")
	}
	return project, nil
}

func (p *Pack) validateTemplate() error {
	m := p.Manifest
	if m.Evaluator.Type != "manual" || m.Trust.Tier != "declarative" {
		return errors.New("command and MCP templates require manual evaluation and declarative trust")
	}
	if p.HasChannel("hook") {
		h := m.Trigger.Hook
		if h.MatchCommand == "git-push" || !ValidPrefix(strings.Fields(h.MatchCommand)) || h.ToolMatcher != "Bash|shell|local_shell|exec_command" || len(h.Clients) > 2 || (len(h.Clients) == 2 && h.Clients[0] == h.Clients[1]) {
			return errors.New("template requires a literal command, distinct clients and standard shell tools")
		}
	}
	if p.HasChannel("mcp") {
		t := m.Trigger.MCP
		if len(t.Tools) != 1 || strings.TrimSpace(t.Tools[0]) == "" || strings.TrimSpace(t.Tools[0]) != t.Tools[0] || strings.ContainsAny(t.Tools[0], "*?[]\\") || len(t.When) != 0 || t.ReuseValidRun {
			return errors.New("template requires one literal MCP tool without conditions or cached decisions")
		}
	}
	return nil
}

var commandToken = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:+-]*$`)

func ValidPrefix(words []string) bool {
	if len(words) == 0 {
		return false
	}
	for _, word := range words {
		if !commandToken.MatchString(word) {
			return false
		}
	}
	return true
}
