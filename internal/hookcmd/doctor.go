package hookcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/alibaba/open-guardrail/internal/evaluator"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
	"github.com/spf13/cobra"
	"golang.org/x/mod/semver"
)

type hostProbe struct {
	Nonce        string `json:"nonce"`
	Client       string `json:"client"`
	Config       string `json:"config"`
	ConfigDigest string `json:"configDigest"`
	CreatedAt    int64  `json:"createdAt"`
	BlockedAt    int64  `json:"blockedAt"`
	ExecutedAt   int64  `json:"executedAt"`
}

var noncePattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var probePattern = regexp.MustCompile(`guardrail-doctor-probe=([0-9a-f]{32})`)
var versionPattern = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+`)

func probeNonce(command string) string {
	match := probePattern.FindStringSubmatch(command)
	if len(match) != 2 {
		return ""
	}
	return match[1]
}

func probePath(home, nonce string) string {
	return filepath.Join(home, "local", "probes", nonce+".json")
}

func recordProbeBlock(o *options, nonce string) error {
	home, err := localdaemon.Home()
	if err != nil {
		return err
	}
	return localdaemon.WithLock(probePath(home, nonce)+".lock", func() error {
		record, err := currentSetup(home, o.managedConfig, o.client)
		if err != nil {
			return err
		}
		var probe hostProbe
		if err := localdaemon.ReadJSON(probePath(home, nonce), &probe); err != nil {
			return err
		}
		if probe.Nonce != nonce || probe.Client != record.Client || probe.Config != record.Config ||
			probe.ConfigDigest != record.ConfigDigest || time.Now().Unix()-probe.CreatedAt > 600 {
			return errors.New("host probe is stale or belongs to a different Hook definition")
		}
		probe.BlockedAt = time.Now().Unix()
		return localdaemon.WriteJSON(probePath(home, nonce), probe)
	})
}

func recordProbeExecution(nonce string) error {
	if !noncePattern.MatchString(nonce) {
		return errors.New("invalid host probe nonce")
	}
	home, err := localdaemon.Home()
	if err != nil {
		return err
	}
	return localdaemon.WithLock(probePath(home, nonce)+".lock", func() error {
		var probe hostProbe
		if err := localdaemon.ReadJSON(probePath(home, nonce), &probe); err != nil {
			return err
		}
		if probe.Nonce != nonce {
			return errors.New("host probe identity does not match")
		}
		probe.ExecutedAt = time.Now().Unix()
		return localdaemon.WriteJSON(probePath(home, nonce), probe)
	})
}

func verifiedProbe(home string, record SetupRecord) (string, int64) {
	dir := filepath.Join(home, "local", "probes")
	entries, _ := os.ReadDir(dir)
	latest, state := int64(0), "pending_host_verification"
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") || entry.IsDir() {
			continue
		}
		var probe hostProbe
		if localdaemon.ReadJSON(filepath.Join(dir, entry.Name()), &probe) != nil ||
			probe.Client != record.Client || probe.Config != record.Config || probe.ConfigDigest != record.ConfigDigest ||
			probe.CreatedAt <= latest {
			continue
		}
		latest = probe.CreatedAt
		if probe.ExecutedAt != 0 {
			state = "host_verification_failed"
		} else if probe.BlockedAt >= probe.CreatedAt && probe.BlockedAt != 0 {
			state = "host_verified"
		} else {
			state = "pending_host_verification"
		}
	}
	return state, latest
}

func clientVersion(binary string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, binary, "--version").Output()
	if err != nil {
		return ""
	}
	return versionPattern.FindString(string(output))
}

func checkerStatus(ctx context.Context, o *options, repo string) (string, string) {
	remotes, err := gitOutput(repo, "remote")
	if err != nil || strings.TrimSpace(remotes) == "" {
		return "checker_unavailable", "A configured Git remote and a resolvable review base are required."
	}
	nonce, err := localdaemon.ID()
	if err != nil {
		return "checker_unavailable", err.Error()
	}
	var reason string
	for _, remote := range strings.Fields(remotes) {
		if !remotePattern.MatchString(remote) {
			continue
		}
		// Only resolve local Git metadata. This never runs git push, and the
		// random destination cannot have a previously issued authorization.
		probe := "git push --no-follow-tags --recurse-submodules=no " + quote(remote) + " HEAD:refs/heads/__guardrail_doctor_" + nonce + "__"
		if _, _, _, err := ResolvePush(probe, repo); err != nil {
			reason = err.Error()
			continue
		}
		probeOptions := *o
		probeOptions.selfTest = true
		err := checkAction(ctx, &probeOptions, probe, repo, "Bash")
		if errors.Is(err, errGateDenied) {
			return "checker_ok", "A valid, unapproved action was denied by the authorization checker."
		}
		if err != nil {
			return "checker_unavailable", err.Error()
		}
		return "checker_failed", "The checker accepted an action with no independently issued authorization."
	}
	if reason == "" {
		reason = "No supported named push remote is configured."
	}
	return "checker_unavailable", reason
}

// Direct registration uses the explicit project directory, including non-Git
// projects. Preserve Git root discovery for existing pack installations.
func hookStore(o *options) (*pack.Store, error) {
	if o.scope == "project" {
		dir, path, err := registrationPaths(o)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(path); err == nil {
			home, err := localdaemon.Home()
			return &pack.Store{Home: home, Repo: dir, Scope: o.scope}, err
		}
	}
	return pack.NewStore(o.repo, o.scope)
}

func addDoctor(root *cobra.Command, o *options, emit func(any) error) {
	var createProbe bool
	var executed string
	doctor := &cobra.Command{Use: "doctor", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if executed != "" {
			return recordProbeExecution(executed)
		}
		store, err := hookStore(o)
		if err != nil {
			return err
		}
		direct, err := activeCommands(o, store.Repo)
		if err != nil {
			return err
		}
		packs, err := enabledHooks(store, "", "")
		dependencies := []map[string]any{}
		if err != nil {
			dependencies = append(dependencies, map[string]any{"state": "failed", "reason": err.Error()})
		}
		modelChecks := map[string]error{}
		for _, p := range packs {
			state, detail, reason := "ready", "", ""
			if p.Manifest.Evaluator.Type == "ocr" {
				binary := o.ocrBin
				if binary == "" {
					binary = "ocr"
				}
				detail = clientVersion(binary)
				if detail == "" || semver.Compare("v"+detail, "v1.14.8") < 0 {
					state = "missing_or_unsupported"
				} else {
					state = ocrConfigurationState()
					if o.checkModel {
						probeErr, checked := modelChecks[binary]
						if !checked {
							probeErr = evaluator.CheckOCRModel(cmd.Context(), store.Repo, binary)
							modelChecks[binary] = probeErr
						}
						if probeErr != nil {
							state = "model_check_failed"
							reason = evaluator.LocalDiagnostic(probeErr)
						} else {
							state = "ready"
							reason = "Model connectivity verified"
						}
					} else {
						reason = "Configure with ocr config provider / ocr config model; verify with hook doctor --check-model (sends a model request)"
					}
				}
			} else if p.Manifest.Evaluator.Type == "headless-agent" {
				state = "not_available_in_phase1"
			}
			dependencies = append(dependencies, map[string]any{"pack": p.Manifest.Metadata.Name,
				"state": state, "version": detail, "reason": reason, "scene": p.ProjectSceneKey(store.Repo)})
		}
		serviceState := "not_ready"
		if client, err := connect(cmd.Context(), o, false); err == nil {
			serviceState = "ready"
			for _, p := range packs {
				project, projectErr := store.ProjectPack(p)
				if projectErr != nil {
					dependencies = append(dependencies, map[string]any{"pack": p.Manifest.Metadata.Name, "state": "project_spec_unavailable", "scene": p.ProjectSceneKey(store.Repo), "reason": projectErr.Error()})
					continue
				}
				revision, err := client.CurrentRevision(cmd.Context(), project.SceneKey())
				if err != nil || revision.Digest == nil || *revision.Digest != project.SpecDigest {
					dependencies = append(dependencies, map[string]any{"pack": p.Manifest.Metadata.Name, "state": "scene_unavailable", "scene": p.ProjectSceneKey(store.Repo)})
				}
			}
		}
		checker, checkerReason := "not_enabled", ""
		if len(packs) > 0 {
			checker, checkerReason = checkerStatus(cmd.Context(), o, store.Repo)
		} else if len(direct) > 0 {
			checker, checkerReason = "checker_ok", "Direct command matching verified. Admission requires an issued Run."
			for _, rule := range direct {
				if nestedMatch(strings.Join(rule.Prefix, " "), []commandRule{rule}, 0) != rule.Name {
					checker, checkerReason = "checker_failed", "Command rule did not match: "+rule.Name
					break
				}
			}
		}
		clients := []string{o.agent}
		if o.agent == "all" {
			clients = []string{"claude-code", "codex"}
		}
		states := []map[string]any{}
		for _, name := range clients {
			config, err := configPath(store.Repo, o.scope, name)
			if err != nil {
				return err
			}
			value := map[string]any{"client": name, "config": config, "configuration": "missing", "host": "pending_host_verification"}
			record, err := currentSetup(store.Home, config, name)
			if err != nil {
				value["reason"] = err.Error()
				states = append(states, value)
				continue
			}
			value["configuration"] = "configured"
			state, observed := verifiedProbe(store.Home, record)
			value["host"], value["lastProbeAt"] = state, observed
			if name == "codex" && state != "host_verified" {
				value["nextStep"] = "Review and trust the current Hook in Codex /hooks, then run the host probe."
			}
			if name == "claude-code" {
				version := clientVersion("claude")
				value["version"] = version
				if version == "" || semver.Compare("v"+version, "v2.1.295") < 0 {
					value["support"] = "onFailure:block is unavailable or unverified"
					value["host"] = "pending_host_verification"
				}
			}
			if createProbe {
				nonce, err := localdaemon.ID()
				if err != nil {
					return err
				}
				probe := hostProbe{Nonce: nonce, Client: name, Config: config, ConfigDigest: record.ConfigDigest, CreatedAt: time.Now().Unix()}
				if err := localdaemon.WriteJSON(probePath(store.Home, nonce), probe); err != nil {
					return err
				}
				binary, err := hookExecutable()
				if err != nil {
					return err
				}
				// If the Hook is absent the command only records execution. It
				// performs no Git/network/deployment action even on failure.
				value["probeCommand"] = ": " + quote("git push guardrail-doctor-probe="+nonce) + "; " + quote(binary) + " doctor --probe-executed " + quote(nonce)
				value["expected"] = "The target client blocks the entire tool call. Then rerun doctor."
				value["host"] = "pending_host_verification"
			}
			states = append(states, value)
		}
		value := map[string]any{"service": serviceState, "dependencies": dependencies,
			"checker": checker, "checkerReason": checkerReason, "clients": states,
			"boundary": hookBoundary}
		if o.format == "table" || o.format == "plain" {
			return renderDoctor(cmd.OutOrStdout(), value)
		}
		return emit(value)
	}}
	doctor.Flags().BoolVar(&o.checkModel, "check-model", false, "send a small real OCR model request to verify provider configuration and connectivity")
	doctor.Flags().BoolVar(&createProbe, "host-probe", false, "create a harmless end-to-end probe to run in the target client")
	doctor.Flags().StringVar(&executed, "probe-executed", "", "internal host-probe execution sentinel")
	_ = doctor.Flags().MarkHidden("probe-executed")
	root.AddCommand(doctor)
}

// Presence is a discovery hint, never proof of valid credentials or connectivity.
func ocrConfigurationState() string {
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		if value != "" && (strings.HasPrefix(name, "OCR_LLM_") || strings.HasPrefix(name, "ANTHROPIC_")) {
			return "configuration_unverified"
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "configuration_unverified"
	}
	data, err := localdaemon.ReadRegular(filepath.Join(home, ".opencodereview", "config.json"), 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return "not_configured"
	}
	if err != nil || !json.Valid(data) {
		return "invalid_configuration"
	}
	return "configuration_unverified"
}

func renderDoctor(out io.Writer, value map[string]any) error {
	row := func(label, state, detail string) error {
		level := "WARN"
		switch state {
		case "ready", "checker_ok", "host_verified", "configured":
			level = "PASS"
		case "not_ready", "checker_failed", "failed", "missing_or_unsupported", "model_check_failed", "invalid_configuration", "host_verification_failed", "missing", "scene_unavailable":
			level = "FAIL"
		}
		_, err := fmt.Fprintf(out, "[%s] %s: %s", level, label, state)
		if err == nil && detail != "" {
			_, err = fmt.Fprintf(out, " — %s", detail)
		}
		if err == nil {
			_, err = fmt.Fprintln(out)
		}
		return err
	}
	if err := row("service", fmt.Sprint(value["service"]), ""); err != nil {
		return err
	}
	for _, dep := range value["dependencies"].([]map[string]any) {
		if err := row("evaluator "+fmt.Sprint(dep["pack"]), fmt.Sprint(dep["state"]), fmt.Sprint(dep["version"])+" "+fmt.Sprint(dep["reason"])); err != nil {
			return err
		}
	}
	if err := row("checker", fmt.Sprint(value["checker"]), fmt.Sprint(value["checkerReason"])); err != nil {
		return err
	}
	for _, client := range value["clients"].([]map[string]any) {
		name := fmt.Sprint(client["client"])
		for _, key := range []string{"configuration", "host"} {
			if state, ok := client[key]; ok {
				if err := row(name+" "+key, fmt.Sprint(state), ""); err != nil {
					return err
				}
			}
		}
		for _, key := range []string{"reason", "nextStep", "support", "probeCommand", "expected"} {
			if text, ok := client[key]; ok {
				if _, err := fmt.Fprintf(out, "  %s: %s\n", key, text); err != nil {
					return err
				}
			}
		}
	}
	_, err := fmt.Fprintf(out, "[WARN] coverage: %s\n", value["boundary"])
	return err
}
