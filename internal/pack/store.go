package pack

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alibaba/open-guardrail/internal/localdaemon"
)

const LockVersion = "guardrail.packs-lock/v1"

type Entry struct {
	Operation      *Operation `json:"operation,omitempty"`
	Name           string     `json:"name"`
	Version        string     `json:"version"`
	Digest         string     `json:"digest"`
	Source         string     `json:"source"`
	Channels       []string   `json:"channels"`
	Enabled        bool       `json:"enabled"`
	TrustedScripts bool       `json:"trustedScripts,omitempty"`
}
type Lock struct {
	SchemaVersion string           `json:"schemaVersion"`
	Packs         map[string]Entry `json:"packs"`
}
type Store struct {
	Home  string
	Repo  string
	Scope string
}

func NewStore(repo, scope string) (*Store, error) {
	if scope != "project" && scope != "user" {
		return nil, errors.New("scope must be project or user")
	}
	home, err := localdaemon.Home()
	if err != nil {
		return nil, err
	}
	root, err := ProjectRoot(repo)
	if err != nil {
		if scope != "user" {
			return nil, err
		}
		root = ""
	}
	return &Store{Home: home, Repo: root, Scope: scope}, nil
}

func ProjectRoot(dir string) (string, error) {
	if dir == "" {
		dir = "."
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", errors.New("--repo must be inside a Git working tree")
	}
	return filepath.EvalSymlinks(strings.TrimSpace(string(output)))
}

func LoadDir(root string) (*Pack, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("pack source must be a directory, not a symlink")
	}
	p, err := LoadFS(os.DirFS(absolute))
	if err == nil {
		p.Root = absolute
	}
	return p, err
}

func (s *Store) lockPath() string {
	if s.Scope == "user" {
		return filepath.Join(s.Home, "packs.lock.json")
	}
	return filepath.Join(s.Repo, ".guardrail", "packs.lock.json")
}

func readLock(name string) (Lock, error) {
	value := Lock{SchemaVersion: LockVersion, Packs: map[string]Entry{}}
	if err := localdaemon.ReadJSON(name, &value); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return value, nil
		}
		return value, err
	}
	if value.SchemaVersion != LockVersion || value.Packs == nil {
		return value, errors.New("unsupported packs.lock.json format")
	}
	for name, entry := range value.Packs {
		if !namePattern.MatchString(name) || name != entry.Name || len(entry.Digest) != 64 {
			return value, errors.New("invalid pack identity in lock file")
		}
	}
	return value, nil
}

func (s *Store) Entries() (map[string]Entry, error) {
	value, err := readLock(s.lockPath())
	return value.Packs, err
}

// Effective uses a union across scopes, with an explicit project entry (including
// a disabled entry) overriding the corresponding user entry.
func (s *Store) Effective() ([]Entry, error) {
	user, err := readLock(filepath.Join(s.Home, "packs.lock.json"))
	if err != nil {
		return nil, err
	}
	if s.Repo != "" {
		project, err := readLock(filepath.Join(s.Repo, ".guardrail", "packs.lock.json"))
		if err != nil {
			return nil, err
		}
		for name, entry := range project.Packs {
			user.Packs[name] = entry
		}
	}
	values := make([]Entry, 0, len(user.Packs))
	for _, entry := range user.Packs {
		if entry.Enabled {
			values = append(values, entry)
		}
	}
	sort.Slice(values, func(i, j int) bool { return values[i].Name < values[j].Name })
	return values, nil
}

func (s *Store) Put(entry Entry) error {
	return localdaemon.WithLock(s.lockPath()+".lck", func() error {
		value, err := readLock(s.lockPath())
		if err != nil {
			return err
		}
		value.Packs[entry.Name] = entry
		return localdaemon.WriteJSON(s.lockPath(), value)
	})
}

func (s *Store) Remove(name string) error {
	return localdaemon.WithLock(s.lockPath()+".lck", func() error {
		value, err := readLock(s.lockPath())
		if err != nil {
			return err
		}
		if _, exists := value.Packs[name]; !exists {
			return errors.New("pack is not installed in this scope")
		}
		delete(value.Packs, name)
		return localdaemon.WriteJSON(s.lockPath(), value)
	})
}

func (s *Store) Cached(entry Entry) (*Pack, error) {
	if !namePattern.MatchString(entry.Name) || !safeRelative(entry.Version) || strings.Contains(entry.Version, "/") {
		return nil, errors.New("invalid cached pack identity")
	}
	p, err := LoadDir(filepath.Join(s.Home, "packs", entry.Name, entry.Version))
	if err != nil {
		return nil, err
	}
	if p.Digest != entry.Digest || p.Manifest.Metadata.Name != entry.Name || p.Manifest.Metadata.Version != entry.Version {
		return nil, errors.New("cached pack contents differ from packs.lock.json; reinstall from a trusted source")
	}
	if p.Manifest.Trust.Tier == "scripted" && !entry.TrustedScripts {
		return nil, errors.New("scripted pack has not been explicitly trusted")
	}
	return p, nil
}

func (s *Store) Cache(p *Pack, source string, trust bool) (Entry, error) {
	entry := Entry{Name: p.Manifest.Metadata.Name, Version: p.Manifest.Metadata.Version,
		Digest: p.Digest, Source: source, Channels: p.Manifest.Metadata.Channels,
		Enabled: true, TrustedScripts: trust}
	if p.Manifest.Trust.Tier == "scripted" && !trust {
		var paths []string
		for _, script := range p.Manifest.Trust.Scripts {
			paths = append(paths, script.Path+" sha256:"+script.SHA256)
		}
		return entry, fmt.Errorf("scripted pack requires --trust-scripts after reviewing: %s", strings.Join(paths, ", "))
	}
	target := filepath.Join(s.Home, "packs", entry.Name, entry.Version)
	err := localdaemon.WithLock(filepath.Join(s.Home, "packs", ".cache.lock"), func() error {
		if _, err := os.Lstat(target); err == nil {
			existing, err := LoadDir(target)
			if err != nil || existing.Digest != entry.Digest {
				return errors.New("this pack version already has different contents; publish a new version")
			}
			return nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		temp, err := os.MkdirTemp(filepath.Dir(target), ".install-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(temp)
		scripts := map[string]bool{}
		for _, script := range p.Manifest.Trust.Scripts {
			scripts[script.Path] = true
		}
		for name, data := range p.Files {
			mode := os.FileMode(0600)
			if scripts[name] {
				mode = 0700
			}
			if err := localdaemon.WriteFile(filepath.Join(temp, filepath.FromSlash(name)), data, mode); err != nil {
				return err
			}
		}
		return os.Rename(temp, target)
	})
	return entry, err
}

func (s *Store) CopyUserFiles(p *Pack) error {
	if s.Repo == "" {
		return errors.New("copying user files requires a project root")
	}
	if err := s.PrepareProjectSpec(p); err != nil {
		return err
	}
	for _, file := range p.Manifest.UserFiles {
		if file.Source == p.Manifest.Scene.SpecFile || file.Target == p.Manifest.Evaluator.Config.BackgroundFile {
			continue
		}
		if !safeTarget(file.Target) {
			return errors.New("user file target must stay inside .guardrail/")
		}
		parts := strings.Split(file.Target, "/")
		parent := s.Repo
		for _, component := range parts[:len(parts)-1] {
			parent = filepath.Join(parent, component)
			if err := os.Mkdir(parent, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			info, err := os.Lstat(parent)
			if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return errors.New("user file target crosses a symlink or non-directory")
			}
		}
		name := filepath.Join(s.Repo, filepath.FromSlash(file.Target))
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, fs.ErrExist) {
			info, statErr := os.Lstat(name)
			if statErr != nil || !info.Mode().IsRegular() {
				return errors.New("existing user file is not a regular file")
			}
			continue
		}
		if err != nil {
			return err
		}
		_, writeErr := f.Write(p.Files[file.Source])
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
