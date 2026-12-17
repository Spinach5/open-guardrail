// Package packcmd implements the separately distributed ScenarioPack manager.
package packcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/alibaba/open-guardrail/internal/ctlcmd"
	"github.com/alibaba/open-guardrail/internal/hookcmd"
	"github.com/alibaba/open-guardrail/internal/localapi"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
	builtin "github.com/alibaba/open-guardrail/packs"
	"github.com/spf13/cobra"
)

func Main(args []string, out, diagnostic io.Writer) int {
	root := NewCommand(out, diagnostic)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(diagnostic, err)
		return 2
	}
	return 0
}

type registryItem struct {
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Channels    []string `json:"channels"`
	TrustTier   string   `json:"trustTier"`
	Source      string   `json:"source"`
}

func registryItems() ([]registryItem, error) {
	data, err := builtin.Files.ReadFile("registry.json")
	if err != nil {
		return nil, err
	}
	var registry struct {
		Packs []registryItem `json:"packs"`
	}
	if json.Unmarshal(data, &registry) != nil {
		return nil, errors.New("invalid built-in registry")
	}
	return registry.Packs, nil
}

func resolveSource(source string) (*pack.Pack, string, error) {
	items, err := registryItems()
	if err != nil {
		return nil, "", err
	}
	for _, item := range items {
		if source != item.Name && source != item.Source {
			continue
		}
		if source == item.Name {
			if _, err := os.Lstat(source); err == nil {
				return nil, "", fmt.Errorf("ambiguous source: use %s for the built-in or ./%s for a local directory", item.Source, item.Name)
			} else if !os.IsNotExist(err) {
				return nil, "", err
			}
		}
		sub, err := fs.Sub(builtin.Files, item.Name)
		if err != nil {
			return nil, "", err
		}
		p, err := pack.LoadFS(sub)
		if err != nil {
			return nil, "", err
		}
		if p.Manifest.Metadata.Name != item.Name || p.Manifest.Metadata.Version != item.Version || item.Source != "builtin:"+item.Name || !slices.Equal(p.Manifest.Metadata.Channels, item.Channels) || p.Manifest.Trust.Tier != item.TrustTier {
			return nil, "", errors.New("built-in registry does not match manifest")
		}
		return p, item.Source, nil
	}
	if strings.Contains(source, "://") || strings.HasPrefix(source, "git@") || strings.HasPrefix(source, "builtin:") {
		return nil, "", errors.New("expected a registered built-in pack or local directory")
	}
	path, err := filepath.Abs(source)
	if err != nil {
		return nil, "", err
	}
	p, err := pack.LoadDir(path)
	return p, path, err
}
func loadSource(source string) (*pack.Pack, error) {
	p, _, err := resolveSource(source)
	return p, err
}
func activationSupported(p *pack.Pack, scope, agent string) error {
	if p.IsTemplate() {
		if p.HasChannel("hook") && agent != "all" && !slices.Contains(p.Manifest.Trigger.Hook.Clients, agent) {
			return errors.New("unsupported client for this template")
		}
		if scope != "project" {
			return errors.New("operation templates require project scope")
		}
		return nil
	}
	if !p.HasChannel("hook") || p.HasChannel("mcp") || p.Manifest.Evaluator.Type == "headless-agent" {
		return errors.New("Phase 1 activates hook packs with ocr, external-command or manual evaluators")
	}
	return nil
}

func NewCommand(out, diagnostic io.Writer) *cobra.Command {
	var repo, scope, agent, server, format string
	var dryRun, trust, noSetup bool
	format = os.Getenv("GUARDRAIL_FORMAT")
	if format == "" {
		format = "table"
	}
	root := &cobra.Command{Use: "guardrailctl-pack", Short: "Install and activate local ScenarioPacks", SilenceUsage: true, SilenceErrors: true}
	root.SetOut(out)
	root.SetErr(diagnostic)
	root.PersistentFlags().StringVar(&repo, "repo", ".", "Git working tree")
	root.PersistentFlags().StringVar(&scope, "scope", "project", "project or user")
	root.PersistentFlags().StringVar(&agent, "agent", "all", "claude-code, codex or all")
	root.PersistentFlags().StringVar(&server, "server", "", "explicit loopback service origin")
	root.PersistentFlags().StringVar(&format, "format", format, "table, plain or json")
	root.PersistentFlags().BoolVar(&dryRun, "dry-run", false, "inspect the operation without writing state or starting services")
	root.PersistentFlags().BoolVar(&trust, "trust-scripts", false, "trust the displayed custom script paths and SHA-256 values")
	root.PersistentFlags().BoolVar(&noSetup, "no-setup", false, "activate without registering client Hooks")
	selectedServer := func() (string, bool) {
		if server != "" {
			return server, true
		}
		if value := os.Getenv("OPEN_GUARDRAIL_URL"); value != "" {
			return value, true
		}
		if os.Getenv("GUARDRAIL_SERVER_EXPLICIT") == "true" {
			return os.Getenv("GUARDRAIL_SERVER_URL"), true
		}
		return "", false
	}
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if scope != "project" && scope != "user" {
			return errors.New("scope must be project or user")
		}
		if agent != "all" && agent != "claude-code" && agent != "codex" {
			return errors.New("agent must be claude-code, codex or all")
		}
		if cmd.Name() == "install" || cmd.Name() == "enable" {
			if endpoint, explicit := selectedServer(); explicit {
				_, err := localdaemon.ValidateURL(endpoint)
				return err
			}
		}
		return nil
	}
	emit := func(value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return ctlcmd.RenderOutput(data, format, false, out)
	}
	connect := func(ctx context.Context, start bool) (*localapi.Client, error) {
		manager, err := localdaemon.New()
		if err != nil {
			return nil, err
		}
		value, explicit := selectedServer()
		value, err = manager.Resolve(ctx, value, explicit, start)
		if err != nil {
			return nil, err
		}
		return localapi.New(ctx, value)
	}
	activate := func(ctx context.Context, store *pack.Store, p *pack.Pack, entry *pack.Entry) error {
		commit := func() error {
			if err := activationSupported(p, scope, agent); err != nil {
				return err
			}
			if store.Repo != "" {
				if err := store.CopyUserFiles(p); err != nil {
					return err
				}
			}
			client, err := connect(ctx, true)
			if err != nil {
				return err
			}
			if store.Repo != "" {
				project, err := store.ProjectPack(p)
				if err != nil {
					return err
				}
				if p.IsTemplate() {
					if err := bindOperation(ctx, store, client, project, entry, agent); err != nil {
						return err
					}
				} else if _, err := client.SyncProjectScene(ctx, project); err != nil {
					return err
				}
			}
			if !noSetup && p.HasChannel("hook") {
				selected := agent
				if entry.Operation != nil {
					selected = entry.Operation.Agent
				}
				if _, err := hookcmd.Setup(store.Repo, scope, selected, false); err != nil {
					return err
				}
				if selected == "all" || selected == "codex" {
					fmt.Fprintln(diagnostic, "Codex: configuration is written; review and trust the current Hook in /hooks.")
				}
			}
			entry.Enabled = true
			return store.Put(*entry)
		}
		if p.IsTemplate() && p.HasChannel("hook") {
			return hookcmd.RegisterTemplate(store, entry.Name, p.Manifest.Trigger.Hook.MatchCommand, commit)
		}
		return commit()
	}
	root.AddCommand(&cobra.Command{Use: "mcp <name> -- <downstream> [args...]", Args: cobra.MinimumNArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		if scope != "project" || cmd.ArgsLenAtDash() != 1 || dryRun {
			return errors.New("use pack mcp <name> -- <downstream> [args...] in project scope")
		}
		store, err := pack.NewStore(repo, scope)
		if err != nil {
			return err
		}
		return serveMCP(cmd, store, args[0], args[1:], connect, cmd.InOrStdin())
	}})
	var channel string
	search := &cobra.Command{Use: "search [keyword]", Args: cobra.MaximumNArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		if channel != "" && channel != "hook" && channel != "mcp" {
			return errors.New("--channel must be hook or mcp")
		}
		items, err := registryItems()
		if err != nil {
			return err
		}
		values := []registryItem{}
		for _, item := range items {
			name, description := item.Name, item.Description
			if len(args) > 0 && !strings.Contains(strings.ToLower(name+" "+description), strings.ToLower(args[0])) {
				continue
			}
			if channel != "" && !slices.Contains(item.Channels, channel) {
				continue
			}
			values = append(values, item)
		}
		return emit(values)
	}}
	search.Flags().StringVar(&channel, "channel", "", "hook or mcp")
	root.AddCommand(search)
	root.AddCommand(&cobra.Command{Use: "install <name|path>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		p, source, err := resolveSource(args[0])
		if err != nil {
			return err
		}
		store, err := pack.NewStore(repo, scope)
		if err != nil {
			return err
		}
		if err := activationSupported(p, scope, agent); err != nil {
			return err
		}
		for _, script := range p.Manifest.Trust.Scripts {
			fmt.Fprintf(diagnostic, "Custom script: %s sha256:%s\n", script.Path, strings.TrimPrefix(script.SHA256, "sha256:"))
		}
		if p.Manifest.Trust.Tier == "scripted" && !trust && !dryRun {
			return errors.New("review the custom scripts and pass --trust-scripts to install")
		}
		var scene any
		sceneState, sceneNextStep := "pending_project", "Run hook eval --repo <project> to prepare the project Spec and create its Scene."
		if store.Repo != "" {
			scene = p.ProjectSceneKey(store.Repo)
			sceneState = "project_bound"
			sceneNextStep = ""
		}
		if dryRun {
			return emit(map[string]any{"dryRun": true, "name": p.Manifest.Metadata.Name, "version": p.Manifest.Metadata.Version,
				"digest": p.Digest, "scene": scene, "sceneState": sceneState, "sceneNextStep": sceneNextStep, "scope": scope, "setupHooks": !noSetup && p.HasChannel("hook"), "trigger": p.Manifest.Trigger, "specPath": p.ProjectSpecPath(), "userFiles": p.Manifest.UserFiles})
		}
		entry, err := store.Cache(p, source, trust)
		if err != nil {
			return err
		}
		if err := activate(cmd.Context(), store, p, &entry); err != nil {
			return fmt.Errorf("pack was cached but activation did not complete; inspect the error and rerun pack install with the same source and scope: %w", err)
		}
		hostState := "pending_host_verification"
		if !p.HasChannel("hook") {
			hostState = "start_pack_mcp"
		}
		return emit(map[string]any{"installed": entry, "scene": scene, "sceneState": sceneState, "sceneNextStep": sceneNextStep, "hostState": hostState})
	}})
	root.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(_ *cobra.Command, _ []string) error {
		store, err := pack.NewStore(repo, scope)
		if err != nil {
			return err
		}
		entries, err := store.Entries()
		if err != nil {
			return err
		}
		names := make([]string, 0, len(entries))
		for name := range entries {
			names = append(names, name)
		}
		sort.Strings(names)
		items := []map[string]any{}
		for _, name := range names {
			entry := entries[name]
			state := "disabled"
			if entry.Enabled {
				state = "enabled"
			}
			item := map[string]any{"pack": entry, "state": state}
			if _, err := store.Cached(entry); err != nil {
				item["state"], item["reason"] = "integrity_failed", err.Error()
			}
			items = append(items, item)
		}
		effective, err := store.Effective()
		if err != nil {
			return err
		}
		return emit(map[string]any{"scope": scope, "packs": items, "effective": effective})
	}})
	for _, verb := range []string{"enable", "disable", "remove"} {
		verb := verb
		root.AddCommand(&cobra.Command{Use: verb + " <name>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			store, err := pack.NewStore(repo, scope)
			if err != nil {
				return err
			}
			entries, err := store.Entries()
			if err != nil {
				return err
			}
			entry, exists := entries[args[0]]
			if !exists && verb != "remove" && scope == "project" {
				effective, err := store.Effective()
				if err != nil {
					return err
				}
				for _, value := range effective {
					if value.Name == args[0] {
						entry, exists = value, true
					}
				}
			}
			if !exists {
				return errors.New("pack is not installed in this scope")
			}
			var cached *pack.Pack
			if verb == "enable" {
				cached, err = store.Cached(entry)
				if err != nil {
					return err
				}
				if err := activationSupported(cached, scope, agent); err != nil {
					return err
				}
			}
			if dryRun {
				return emit(map[string]any{"dryRun": true, "operation": verb, "pack": entry, "setupHooks": verb == "enable" && !noSetup && cached.HasChannel("hook")})
			}
			switch verb {
			case "enable":
				if err := activate(cmd.Context(), store, cached, &entry); err != nil {
					return err
				}
			case "disable":
				entry.Enabled = false
				if err := store.Put(entry); err != nil {
					return err
				}
			case "remove":
				if err := store.Remove(args[0]); err != nil {
					return err
				}
			}
			// Registration can serve inherited packs and other repositories.
			// Pack removal only changes this scope; Hook teardown is explicit.
			return emit(map[string]any{"operation": verb, "pack": args[0], "scope": scope})
		}})
	}
	return root
}
