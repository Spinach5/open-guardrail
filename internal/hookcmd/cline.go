package hookcmd

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
)

// Cline CLI consumes a JSON decision on stdout. A failing process alone does
// not cancel a tool call. Keep the checker's diagnostics on stderr and let
// every failure (including a missing checker) take the cancellation path.
func clineScript(command string) []byte {
	return []byte(`#!/bin/sh
if ( ` + command + ` ) >/dev/null; then
    printf '%s\n' '{"cancel":false}'
else
    printf '%s\n' '{"cancel":true,"errorMessage":"OpenGuardrail blocked this tool call. Check the hook diagnostics."}'
fi
`)
}

func verifyClineFile(path string, record SetupRecord) error {
	data, err := localdaemon.ReadRegular(path, 1<<20)
	if err != nil {
		return err
	}
	if record.Client != "cline" || record.Config != path || record.ConfigDigest != localdaemon.Digest(data) {
		return errors.New("Cline PreToolUse.sh is not the installed hook; preserve it and review before retrying")
	}
	return nil
}

// A Cline file hook is a whole script, not a JSON entry. Never overwrite an
// unrelated script or remove a user's edits. A nil script means uninstall.
func manageClineFile(home string, record SetupRecord, script []byte, dryRun bool) error {
	state := setupRecordPath(home, record.Config)
	uninstall := script == nil
	apply := func() error {
		var previous SetupRecord
		stateErr := localdaemon.ReadJSON(state, &previous)
		if stateErr != nil && !errors.Is(stateErr, os.ErrNotExist) {
			return stateErr
		}
		if uninstall && errors.Is(stateErr, os.ErrNotExist) {
			return nil // No record of an installation we own.
		}

		fileErr := verifyClineFile(record.Config, previous)
		if fileErr != nil && !errors.Is(fileErr, os.ErrNotExist) {
			return fileErr
		}
		fileExists := fileErr == nil
		if dryRun {
			return nil
		}
		if uninstall {
			// If the script is already gone, only the registration needs cleanup.
			if fileExists {
				if err := os.Remove(record.Config); err != nil {
					return err
				}
			}
			return os.Remove(state)
		}

		if fileExists && previous == record {
			return nil
		}
		if err := localdaemon.WriteFile(record.Config, script, 0700); err != nil {
			return err
		}
		return localdaemon.WriteJSON(state, record)
	}
	if dryRun {
		return apply()
	}
	return localdaemon.WithLock(state+".lock", apply)
}

var errClineInput = errors.New("invalid or ambiguous Cline CLI tool_call")

// Cline CLI's typed tool_call.input is authoritative. preToolUse is a
// compatibility view with stringified parameters. No shell is run here.
func clineCommands(in io.Reader) ([]string, error) {
	if in == nil {
		return nil, errClineInput
	}
	raw, err := io.ReadAll(io.LimitReader(in, domainrun.MaxChangeSetBytes+1))
	if err != nil {
		return nil, errClineInput
	}
	// Reuse the bounded object decoder to reject duplicate keys at any depth.
	canonical, _, err := domainrun.Canonicalize(raw)
	if err != nil {
		return nil, errClineInput
	}
	var event map[string]any
	if json.Unmarshal(canonical, &event) != nil || event["hookName"] != "tool_call" {
		return nil, errClineInput
	}
	call, _ := event["tool_call"].(map[string]any)
	name, _ := call["name"].(string)
	if name == "" || strings.TrimSpace(name) != name {
		return nil, errClineInput
	}
	if mirror, exists := event["preToolUse"]; exists {
		value, ok := mirror.(map[string]any)
		if !ok || value["toolName"] != name {
			return nil, errClineInput
		}
	}
	// Only run_commands requires command input. Other tools may omit it.
	if name != "run_commands" {
		return nil, nil
	}
	return clineBatch(call["input"])
}

// Validate the whole batch before passing any command to the checker.
func clineBatch(input any) ([]string, error) {
	// RunCommandsInputUnionSchema permits a single string or argv object
	// under "commands" as well as a list.
	if obj, ok := input.(map[string]any); ok {
		if batch, exists := obj["commands"]; exists {
			if len(obj) != 1 {
				return nil, errClineInput
			}
			input = batch
		}
	}
	entries, ok := input.([]any)
	if !ok {
		entries = []any{input}
	}
	if len(entries) == 0 {
		return nil, errClineInput
	}
	commands := make([]string, 0, len(entries))
	for _, entry := range entries {
		command, err := clineCommand(entry)
		if err != nil {
			return nil, err
		}
		commands = append(commands, command)
	}
	return commands, nil
}

func clineCommand(entry any) (string, error) {
	command, ok := entry.(string)
	if obj, isObject := entry.(map[string]any); isObject {
		command, ok = clineCommandObject(obj)
	}
	if !ok || strings.TrimSpace(command) == "" || strings.ContainsRune(command, 0) {
		return "", errClineInput
	}
	return command, nil
}

func clineCommandObject(value map[string]any) (string, bool) {
	command, hasCommand := value["command"].(string)
	switch len(value) {
	case 1:
		if hasCommand {
			return command, true
		}
		alias, ok := value["cmd"].(string)
		return alias, ok
	case 2:
		// Cline passes structured arguments directly to the executable.
		// Preserve the word boundaries in the shell syntax the checker reads.
		args, ok := value["args"].([]any)
		if !hasCommand || strings.TrimSpace(command) == "" || !ok {
			return "", false
		}
		words := []string{quote(command)}
		for _, raw := range args {
			arg, ok := raw.(string)
			if !ok {
				return "", false
			}
			words = append(words, quote(arg))
		}
		return strings.Join(words, " "), true
	default:
		return "", false
	}
}
