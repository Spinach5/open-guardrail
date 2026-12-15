package pack

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"go.yaml.in/yaml/v3"
)

func (p *Pack) ProjectSpecPath() string {
	return ".guardrail/specs/" + p.Manifest.Metadata.Name + ".yaml"
}

// ReadProjectFile refuses links in every path component, including .guardrail.
func ReadProjectFile(repo, relative string) ([]byte, error) {
	if repo == "" || relative == "" || filepath.IsAbs(relative) || strings.Contains(relative, "\\") {
		return nil, errors.New("input must be project-relative")
	}
	clean := filepath.Clean(relative)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, errors.New("input escapes project")
	}
	current := repo
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("project input crosses a symlink")
		}
	}
	return localdaemon.ReadRegular(current, 1<<20)
}

// PrepareProjectSpec creates the editable source once. Existing Specs are never
// replaced. Legacy rules are imported once; the original file is left untouched.
func (s *Store) PrepareProjectSpec(p *Pack) error {
	if s.Repo == "" {
		return errors.New("project Spec requires a project root")
	}
	if !namePattern.MatchString(p.Manifest.Metadata.Name) {
		return errors.New("invalid pack name")
	}
	if _, err := ReadProjectFile(s.Repo, p.ProjectSpecPath()); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw := p.SpecYAML
	legacy := p.Manifest.Evaluator.Config.BackgroundFile
	if legacy == "" && p.Manifest.Evaluator.Type == "ocr" {
		legacy = ".guardrail/rules.md"
	}
	if legacy != "" {
		data, err := ReadProjectFile(s.Repo, legacy)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if len(data) > 0 {
			doc := p.Spec
			doc.Spec.Instructions += "\n\nMigrated project rules:\n" + string(data)
			encoded, err := yaml.Marshal(doc)
			if err != nil {
				return err
			}
			raw = string(encoded)
		}
	}
	if _, _, err := spec.Validate(raw); err != nil {
		return fmt.Errorf("cannot migrate project Spec: %w", err)
	}
	parent := s.Repo
	for _, component := range []string{".guardrail", "specs"} {
		parent = filepath.Join(parent, component)
		if err := os.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := os.Lstat(parent)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("Spec directory crosses a symlink or non-directory")
		}
	}
	// Publish a fully written file without ever replacing a concurrent user edit.
	temp, err := os.CreateTemp(parent, ".spec-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.WriteString(raw); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Link(temp.Name(), filepath.Join(s.Repo, p.ProjectSpecPath())); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

// ProjectPack is a validated view over immutable cached pack identity. Spec edits
// do not change the installed pack digest. Scenes are isolated by project root.
func (s *Store) ProjectPack(p *Pack) (*Pack, error) {
	raw, err := ReadProjectFile(s.Repo, p.ProjectSpecPath())
	if err != nil {
		return nil, fmt.Errorf("read project Spec (run hook eval or pack install to prepare it): %w", err)
	}
	view := *p
	view.Spec = spec.Document{}
	view.Files = make(map[string][]byte, len(p.Files))
	for key, data := range p.Files {
		view.Files[key] = data
	}
	view.Files[p.Manifest.Scene.SpecFile] = raw
	if err := view.validate(); err != nil {
		return nil, err
	}
	if view.Spec.Metadata.Name != p.Spec.Metadata.Name {
		return nil, errors.New("project Spec cannot change policy metadata.name")
	}
	if view.projectRoot == "" {
		view.Manifest.Scene.Key = projectScenePrefix(view.Manifest.Scene.Key, s.Repo)
		view.projectRoot = s.Repo
	} else if view.projectRoot != s.Repo {
		return nil, errors.New("project Spec belongs to a different project")
	}
	return &view, nil
}

// ProjectSpecDigest uses the same canonical contract as the service.
func (s *Store) ProjectSpecDigest(p *Pack) (string, error) {
	view, err := s.ProjectPack(p)
	if err != nil {
		return "", err
	}
	return view.SpecDigest, nil
}

// DecodeFrozenSpec verifies the YAML against the declared digest before use.
func DecodeFrozenSpec(raw, digest string) (spec.Document, error) {
	var doc spec.Document
	canonical, actual, err := spec.Validate(raw)
	if err != nil || actual != digest {
		return doc, errors.New("frozen Spec digest does not match YAML")
	}
	if err := json.Unmarshal([]byte(canonical), &doc); err != nil {
		return doc, err
	}
	return doc, nil
}

func (p *Pack) ProjectSceneKey(repo string) string {
	if repo == "" || p.projectRoot == repo {
		return p.SceneKey()
	}
	view := *p
	view.Manifest.Scene.Key = projectScenePrefix(p.Manifest.Scene.Key, repo)
	return view.SceneKey()
}

func projectScenePrefix(prefix, repo string) string {
	if len(prefix) > 96 {
		prefix = prefix[:96]
	}
	return prefix + "-" + localdaemon.Digest([]byte(repo))[:12]
}
