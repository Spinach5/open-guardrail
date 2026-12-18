package hookcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/alibaba/open-guardrail/internal/localapi"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
	"github.com/spf13/cobra"
)

type commandRule struct {
	PackRoot   string          `json:"packRoot,omitempty"`
	Operation  *pack.Operation `json:"operation,omitempty"`
	Generation string          `json:"generation,omitempty"`
	Name       string          `json:"name"`
	Prefix     []string        `json:"prefix"`
	Agent      string          `json:"agent"`
	Enabled    bool            `json:"enabled"`
	Spec       string          `json:"spec"`
	Digest     string          `json:"digest"`
	Scene      string          `json:"scene"`
	Revision   string          `json:"revision"`
}

type commandRegistry struct {
	PackIndex bool          `json:"packIndex,omitempty"`
	Version   int           `json:"version"`
	Rules     []commandRule `json:"rules"`
}

func projectDirectory(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", errors.New("expected a project directory")
	}
	return root, nil
}

func registryPath(home, root string) string {
	return filepath.Join(home, "local", "commands", localdaemon.Digest([]byte(root))+".json")
}

func readRegistry(path string) (commandRegistry, error) {
	var reg commandRegistry
	if err := localdaemon.ReadJSON(path, &reg); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return commandRegistry{Version: 1, Rules: []commandRule{}}, nil
		}
		return reg, err
	}
	if reg.Version != 1 || reg.Rules == nil {
		return reg, errors.New("invalid command registry")
	}
	validAgents := []string{"all", "claude-code", "codex", "cline"}
	for _, r := range reg.Rules {
		if !spec.ValidName(r.Name) || !pack.ValidPrefix(r.Prefix) || !slices.Contains(validAgents, r.Agent) {
			return reg, errors.New("invalid command registration")
		}
	}
	return reg, nil
}

func registrationPaths(o *options) (string, string, error) {
	if o.scope != "project" {
		return "", "", errors.New("command rules require --scope project")
	}
	root, err := projectDirectory(o.repo)
	if err != nil {
		return "", "", err
	}
	home, err := localdaemon.Home()
	if err != nil {
		return "", "", err
	}
	return root, registryPath(home, root), nil
}

func addCommandRules(root *cobra.Command, o *options, emit func(any) error) {
	var file, replaceRevision string
	add := &cobra.Command{Use: "add", Short: "Register a project command prefix with Run-based admission", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		dir, path, err := registrationPaths(o)
		if err != nil {
			return err
		}
		prefix := strings.Fields(o.command)
		if !pack.ValidPrefix(prefix) {
			return errors.New("--command requires a literal program name and optional subcommands")
		}
		if file == "" {
			return errors.New("--spec FILE is required")
		}
		absolute, err := filepath.Abs(file)
		if err != nil {
			return err
		}
		raw, err := localdaemon.ReadRegular(absolute, spec.MaxYAMLBytes)
		if err != nil {
			return err
		}
		canonical, digest, err := spec.Validate(string(raw))
		if err != nil {
			return err
		}
		var doc spec.Document
		if err := json.Unmarshal([]byte(canonical), &doc); err != nil {
			return err
		}
		name := doc.Metadata.Name
		key := "command-" + localdaemon.Digest([]byte(dir + "\x00" + name))[:32]
		rule := commandRule{Name: name, Prefix: prefix, Agent: o.agent, Enabled: true, Spec: absolute, Digest: digest, Scene: key}
		err = localdaemon.WithLock(path+".lock", func() error {
			reg, err := readRegistry(path)
			if err != nil {
				return err
			}
			if reg.PackIndex {
				home, err := localdaemon.Home()
				if err != nil {
					return err
				}
				rules, err := projectRules(home, dir, reg, "")
				if err != nil {
					return err
				}
				for _, r := range rules {
					if r.Operation != nil && overlaps(r.Prefix, prefix) {
						return errors.New("command overlaps an enabled pack")
					}
				}
			}
			index := len(reg.Rules)
			for i, old := range reg.Rules {
				if old.Name != name {
					continue
				}
				if strings.Join(old.Prefix, " ") != strings.Join(prefix, " ") || old.Spec != absolute || old.Agent != o.agent {
					return fmt.Errorf("registration %s already exists with a different command, Spec path or agent", name)
				}
				rule.Revision = old.Revision
				if old.Enabled && old.Digest == rule.Digest {
					rule.Generation = old.Generation
				}
				index = i
			}
			if rule.Generation == "" {
				rule.Generation, err = localdaemon.ID()
				if err != nil {
					return err
				}
			}
			// Preflight the host configuration before any service mutation.
			if _, err := Setup(dir, "project", o.agent, true); err != nil {
				return err
			}
			client, err := connect(cmd.Context(), o, true)
			if err != nil {
				return err
			}
			// After remove (or an interrupted add) the registry may no longer
			// have the revision. Only replace the exact version reviewed.
			if replaceRevision != "" {
				rule.Revision = replaceRevision
			}
			revision, err := client.SyncCommandScene(cmd.Context(), localapi.SceneSpec{Key: key, Name: name, YAML: string(raw), Digest: digest}, rule.Revision)
			if errors.Is(err, localapi.ErrSceneSpecConflict) {
				return fmt.Errorf("%w. Inspect with guardrailctl policy revision get --server %s %s. "+
					"To replace that revision, repeat hook add with --replace-revision %s", err, client.Server, revision.Id, revision.Id)
			}
			if err != nil {
				return err
			}
			rule.Revision = revision.Id
			if _, err := Setup(dir, "project", o.agent, false); err != nil {
				return fmt.Errorf("Scene synchronized but host setup incomplete, retry hook add: %w", err)
			}
			if index == len(reg.Rules) {
				reg.Rules = append(reg.Rules, rule)
			} else {
				reg.Rules[index] = rule
			}
			return localdaemon.WriteJSON(path, reg)
		})
		if err != nil {
			return err
		}
		if o.agent == "codex" || o.agent == "all" {
			fmt.Fprintln(cmd.ErrOrStderr(), "Codex: review and trust the current Hook in /hooks.")
		}
		return emit(map[string]any{"rule": rule, "hostState": "pending_host_verification", "mode": "admission"})
	}}
	add.Flags().StringVar(&file, "spec", "", "GuardrailSpec YAML file")
	add.Flags().StringVar(&replaceRevision, "replace-revision", "", "allow replacing a different active Spec only at this exact revision ID")
	root.AddCommand(add)
	root.AddCommand(&cobra.Command{Use: "list", Short: "List direct and template command rules for this project", Args: cobra.NoArgs, RunE: func(_ *cobra.Command, _ []string) error {
		dir, path, err := registrationPaths(o)
		if err != nil {
			return err
		}
		reg, err := readRegistry(path)
		if err != nil {
			return err
		}
		home, err := localdaemon.Home()
		if err != nil {
			return err
		}
		reg.Rules, err = projectRules(home, dir, reg, "")
		if err != nil {
			return err
		}
		return emit(reg)
	}})
	for _, verb := range []string{"disable", "remove"} {
		root.AddCommand(&cobra.Command{Use: verb + " <name>", Short: verb + " a direct command rule without removing shared hooks", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
			_, path, err := registrationPaths(o)
			if err != nil {
				return err
			}
			err = localdaemon.WithLock(path+".lock", func() error {
				reg, err := readRegistry(path)
				if err != nil {
					return err
				}
				for i, r := range reg.Rules {
					if r.Name != args[0] {
						continue
					}
					if verb == "disable" {
						reg.Rules[i].Enabled = false
					} else {
						reg.Rules = append(reg.Rules[:i], reg.Rules[i+1:]...)
					}
					return localdaemon.WriteJSON(path, reg)
				}
				return errors.New("unknown command registration in this project")
			})
			if err != nil {
				return err
			}
			return emit(map[string]string{"operation": verb, "name": args[0]})
		}})
	}
}
