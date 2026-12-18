package hookcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/alibaba/open-guardrail/internal/localdaemon"
)

type SetupRecord struct {
	Client       string `json:"client"`
	Scope        string `json:"scope"`
	Repo         string `json:"repo"`
	Config       string `json:"config"`
	Command      string `json:"command"`
	ConfigDigest string `json:"configDigest"`
}

func setupRecordPath(home, config string) string {
	return filepath.Join(home, "local", "hooks", localdaemon.Digest([]byte(config))+".json")
}

func configPath(repo, scope, client string) (string, error) {
	root := repo
	if scope == "user" {
		var err error
		root, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	} else if scope != "project" {
		return "", errors.New("scope must be project or user")
	}
	switch client {
	case "claude-code":
		return filepath.Join(root, ".claude", "settings.json"), nil
	case "cline":
		return filepath.Join(root, ".cline", "hooks", "PreToolUse.sh"), nil
	case "codex":
		if scope == "user" && os.Getenv("CODEX_HOME") != "" {
			return filepath.Join(os.Getenv("CODEX_HOME"), "hooks.json"), nil
		}
		return filepath.Join(root, ".codex", "hooks.json"), nil
	default:
		return "", errors.New("agent must be claude-code, codex, cline or all")
	}
}

func hookExecutable() (string, error) {
	current, err := os.Executable()
	if err != nil {
		return "", err
	}
	if filepath.Base(current) == "guardrailctl-hook" {
		return current, nil
	}
	sibling := filepath.Join(filepath.Dir(current), "guardrailctl-hook")
	if info, err := os.Stat(sibling); err == nil && info.Mode().IsRegular() {
		return sibling, nil
	}
	name, err := exec.LookPath("guardrailctl-hook")
	if err != nil {
		return "", errors.New("put guardrailctl-hook in PATH or beside the invoking plugin")
	}
	return filepath.Abs(name)
}

func quote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }

func readConfig(name string) (map[string]any, []byte, error) {
	data, err := localdaemon.ReadRegular(name, 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var value map[string]any
	if json.Unmarshal(data, &value) != nil || value == nil {
		return nil, nil, errors.New("client configuration must be a JSON object")
	}
	return value, data, nil
}

func hookGroups(config map[string]any) (map[string]any, []any, error) {
	var hooks map[string]any
	if raw, exists := config["hooks"]; exists {
		var ok bool
		hooks, ok = raw.(map[string]any)
		if !ok {
			return nil, nil, errors.New("existing hooks field must be an object")
		}
	} else {
		hooks = map[string]any{}
	}
	groups := []any{}
	if raw, exists := hooks["PreToolUse"]; exists {
		var ok bool
		groups, ok = raw.([]any)
		if !ok {
			return nil, nil, errors.New("existing PreToolUse field must be an array")
		}
	}
	return hooks, groups, nil
}

func removeCommand(groups []any, command string) ([]any, error) {
	result := []any{}
	for _, raw := range groups {
		group, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("existing hook matcher group must be an object")
		}
		handlers, ok := group["hooks"].([]any)
		if !ok {
			return nil, errors.New("existing hook group must contain a hooks array")
		}
		kept := []any{}
		for _, handler := range handlers {
			object, ok := handler.(map[string]any)
			if !ok {
				return nil, errors.New("existing hook handler must be an object")
			}
			if command == "" || object["command"] != command {
				kept = append(kept, handler)
			}
		}
		if len(kept) > 0 {
			group["hooks"] = kept
			result = append(result, group)
		}
	}
	return result, nil
}

// Keep the registered checker independent of the installation path. A package
// upgrade can unlink or truncate the original, so a link is insufficient. The
// digest in the handler binds host review to the selected fallback version.
func checkerFallback(home, executable string, dryRun bool) (string, error) {
	source, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(source)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Mode().Perm()&0111 == 0 {
		return "", errors.New("hook checker must be a regular executable")
	}
	const limit = 128 << 20
	data, err := localdaemon.ReadRegular(source, limit)
	if err != nil {
		return "", err
	}
	digest := localdaemon.Digest(data)
	target := filepath.Join(home, "local", "hooks", "bin", digest, "guardrailctl-hook")
	if dryRun {
		return target, nil
	}
	if existing, err := os.Lstat(target); err == nil && existing.Mode().IsRegular() && existing.Mode().Perm() == 0700 {
		if cached, err := localdaemon.ReadRegular(target, limit); err == nil && localdaemon.Digest(cached) == digest {
			return target, nil
		}
	}
	if err := localdaemon.WriteFile(target, data, 0700); err != nil {
		return "", fmt.Errorf("install private hook checker: %w", err)
	}
	return target, nil
}

// Select before reading stdin. Never retry a denial, crash or partial check.
// Both hosts interpret status 2 as a block, but may ignore other failures.
func handlerCommand(primary, fallback, client, config string) string {
	return "og_checker=" + quote(primary) +
		`; if [ ! -f "$og_checker" ] || [ ! -s "$og_checker" ] || [ ! -x "$og_checker" ]; then og_checker=` + quote(fallback) +
		`; fi; if [ ! -s "$og_checker" ]; then echo 'OpenGuardrail checker unavailable; reinstall and rerun hook setup' >&2; exit 2; fi; ` +
		`"$og_checker" check --client ` + quote(client) + " --managed-config " + quote(config) + " || exit 2"
}

// Setup edits only this integration's exact handler and preserves unrelated
// configuration. Uninstall does not restore a stale whole-file backup.
func Setup(repo, scope, client string, dryRun bool) ([]SetupRecord, error) {
	if client == "all" {
		var records []SetupRecord
		for _, name := range []string{"claude-code", "codex"} {
			values, err := Setup(repo, scope, name, dryRun)
			if err != nil {
				return records, err
			}
			records = append(records, values...)
		}
		return records, nil
	}
	home, err := localdaemon.Home()
	if err != nil {
		return nil, err
	}
	config, err := configPath(repo, scope, client)
	if err != nil {
		return nil, err
	}
	executable, err := hookExecutable()
	if err != nil && !dryRun {
		return nil, err
	}
	fallback := "<private checker>"
	if executable == "" {
		executable = "guardrailctl-hook"
	} else {
		fallback, err = checkerFallback(home, executable, dryRun)
		if err != nil {
			return nil, err
		}
	}
	command := handlerCommand(executable, fallback, client, config)
	if client == "cline" {
		script := clineScript(command)
		record := SetupRecord{Client: client, Scope: scope, Repo: repo, Config: config,
			Command: command, ConfigDigest: localdaemon.Digest(script)}
		return []SetupRecord{record}, manageClineFile(home, record, script, dryRun)
	}
	handler := map[string]any{"type": "command", "command": command, "timeout": 15}
	if client == "claude-code" {
		handler["onFailure"] = "block"
	}
	group := map[string]any{"matcher": "Bash|shell|local_shell|exec_command", "hooks": []any{handler}}
	definition, _ := json.Marshal(group)
	record := SetupRecord{Client: client, Scope: scope, Repo: repo, Config: config,
		Command: command, ConfigDigest: localdaemon.Digest(definition)}
	apply := func() error {
		value, original, err := readConfig(config)
		if err != nil {
			return err
		}
		hooks, groups, err := hookGroups(value)
		if err != nil {
			return err
		}
		var previous SetupRecord
		if err := localdaemon.ReadJSON(setupRecordPath(home, config), &previous); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		groups, err = removeCommand(groups, previous.Command)
		if err != nil {
			return err
		}
		groups, err = removeCommand(groups, command)
		if err != nil {
			return err
		}
		hooks["PreToolUse"] = append(groups, group)
		value["hooks"] = hooks
		if dryRun {
			return nil
		}
		if original != nil {
			backup, err := os.OpenFile(config+".openguardrail.bak", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err == nil {
				_, writeErr := backup.Write(original)
				closeErr := backup.Close()
				if writeErr != nil {
					return writeErr
				}
				if closeErr != nil {
					return closeErr
				}
			} else if !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		if err := localdaemon.WriteJSON(config, value); err != nil {
			return err
		}
		return localdaemon.WriteJSON(setupRecordPath(home, config), record)
	}
	if dryRun {
		err = apply()
	} else {
		err = localdaemon.WithLock(config+".openguardrail.lock", apply)
	}
	return []SetupRecord{record}, err
}

func Uninstall(repo, scope, client string, dryRun bool) error {
	if client == "all" {
		for _, value := range []string{"claude-code", "codex"} {
			if err := Uninstall(repo, scope, value, dryRun); err != nil {
				return err
			}
		}
		return nil
	}
	home, err := localdaemon.Home()
	if err != nil {
		return err
	}
	config, err := configPath(repo, scope, client)
	if err != nil {
		return err
	}
	if client == "cline" {
		return manageClineFile(home, SetupRecord{Client: client, Config: config}, nil, dryRun)
	}
	var record SetupRecord
	if err := localdaemon.ReadJSON(setupRecordPath(home, config), &record); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	apply := func() error {
		value, original, err := readConfig(config)
		if err != nil {
			return err
		}
		if original == nil {
			if dryRun {
				return nil
			}
			return os.Remove(setupRecordPath(home, config))
		}
		hooks, groups, err := hookGroups(value)
		if err != nil {
			return err
		}
		groups, err = removeCommand(groups, record.Command)
		if err != nil {
			return err
		}
		hooks["PreToolUse"] = groups
		value["hooks"] = hooks
		if dryRun {
			return nil
		}
		if err := localdaemon.WriteJSON(config, value); err != nil {
			return err
		}
		return os.Remove(setupRecordPath(home, config))
	}
	if dryRun {
		return apply()
	}
	return localdaemon.WithLock(config+".openguardrail.lock", apply)
}

func currentSetup(home, config, client string) (SetupRecord, error) {
	var record SetupRecord
	if err := localdaemon.ReadJSON(setupRecordPath(home, config), &record); err != nil {
		return record, err
	}
	if client == "cline" {
		return record, verifyClineFile(config, record)
	}
	value, _, err := readConfig(config)
	if err != nil {
		return record, err
	}
	_, groups, err := hookGroups(value)
	if err != nil {
		return record, err
	}
	for _, raw := range groups {
		group, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		data, _ := json.Marshal(group)
		if localdaemon.Digest(data) == record.ConfigDigest && record.Client == client {
			return record, nil
		}
	}
	return record, fmt.Errorf("%s hook definition changed; run setup and review the current hook", client)
}
