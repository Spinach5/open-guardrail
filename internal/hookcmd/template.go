package hookcmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
)

// The project lock is the single owner of pack registrations. A private hint
// avoids scanning project files in directories without a local installation.
func projectRules(home, dir string, reg commandRegistry, except string) ([]commandRule, error) {
	rules := reg.Rules
	if !reg.PackIndex {
		return rules, nil
	}
	store := pack.Store{Home: home, Repo: dir, Scope: "project"}
	entries, err := store.Entries()
	if err != nil {
		return nil, err
	}
	for name, e := range entries {
		op := e.Operation
		if !e.Enabled || name == except || op == nil || op.Command == "" {
			continue
		}
		prefix := strings.Fields(op.Command)
		if !pack.ValidPrefix(prefix) {
			return nil, errors.New("invalid pack command index")
		}
		rules = append(rules, commandRule{Name: name, Prefix: prefix, Agent: op.Agent, Enabled: true, Generation: op.Generation, Spec: filepath.Join(dir, ".guardrail", "specs", name+".yaml"), Digest: op.SpecDigest, Revision: op.Revision, Scene: op.Scene, PackRoot: dir, Operation: op})
	}
	return rules, nil
}

func overlaps(a, b []string) bool {
	n := min(len(a), len(b))
	return slices.Equal(a[:n], b[:n])
}

// RegisterTemplate shares prefix validation and project matching with hook add.
// Commit only after provisioning. A failed install cannot activate a partial rule.
func RegisterTemplate(store *pack.Store, name, command string, commit func() error) error {
	path := registryPath(store.Home, store.Repo)
	return localdaemon.WithLock(path+".lock", func() error {
		reg, err := readRegistry(path)
		if err != nil {
			return err
		}
		indexed := reg.PackIndex
		reg.PackIndex = true
		rules, err := projectRules(store.Home, store.Repo, reg, name)
		if err != nil {
			return err
		}
		if parent := filepath.Dir(store.Repo); parent != store.Repo {
			ancestors, err := activeCommands(&options{}, parent)
			if err != nil {
				return err
			}
			rules = append(rules, ancestors...)
		}
		for _, rule := range rules {
			if rule.Enabled && overlaps(rule.Prefix, strings.Fields(command)) {
				return fmt.Errorf("pack command overlaps registration %q in this project or an ancestor", rule.Name)
			}
		}
		if indexed {
			return commit()
		}
		// Publish the discovery hint before activation so an enabled command
		// can never be skipped. Restore the previous state if provisioning fails.
		_, statErr := os.Lstat(path)
		if statErr != nil && !os.IsNotExist(statErr) {
			return statErr
		}
		if err := localdaemon.WriteJSON(path, reg); err != nil {
			return err
		}
		if err := commit(); err != nil {
			if os.IsNotExist(statErr) {
				return errors.Join(err, os.Remove(path))
			}
			reg.PackIndex = false
			return errors.Join(err, localdaemon.WriteJSON(path, reg))
		}
		return nil
	})
}
