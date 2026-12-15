package ctlcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

const rootHelp = `guardrailctl is the core CLI for OpenGuardrail — evidence-based action guardrails for AI agents, CI/CD, and operators.

Use "guardrailctl <command> --help" for command syntax, examples, and safety guidance.
Add "--format json" for structured output and structured help.

Usage:
  guardrailctl [command]

Core Commands:
  audit        Query and export redacted audit events [+]
  binding      Manage exact resource bindings for a Scene [+]
  policy       Inspect and manage Policy drafts and immutable Revisions [+]
  run          Create, inspect, wait, and submit evaluation Runs [+]
  scene        Inspect and initialize Scenes [+]
  workspace    List registered workspaces and their projects [+]

Utility Commands:
  capabilities Inspect server capabilities and API compatibility
  status       Check OpenGuardrail server readiness
  version      Print server version information

Global Flags:
  -f, --format string   output format: table, plain, json (default "table")
  -h, --help            help for guardrailctl
  -p, --project string  optional project ID (or GUARDRAIL_PROJECT)
  -q, --quiet           only output essential identifiers (e.g. runId, policyId)
      --server string   OpenGuardrail service origin (or OPEN_GUARDRAIL_URL / local runtime.json)
      --verbose         show request timings, resolved endpoint, and local diagnostics
  -v, --version         query the server version
      --client-version  print local client version offline (use alone)
  -w, --workspace string optional workspace ID (or GUARDRAIL_WORKSPACE)

Use "guardrailctl [command] --help" for more information about a command.
  [+] marks commands with subcommands.
  External plugins in PATH named "guardrailctl-<name>" can be invoked as "guardrailctl <name>".`

func runNormalized(args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "mcp-proxy" {
		return runMCPProxy(args[1:], os.Stdin, out, os.Stderr)
	}
	if handled, code := runPublicPlugin(args, out); handled {
		if code != 0 {
			return &pluginExitError{code: code}
		}
		return nil
	}
	format, quiet := "table", false
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		if (args[i] == "--format" || args[i] == "-format" || args[i] == "-f") && i+1 < len(args) {
			format = args[i+1]
			i++
		}
		if strings.HasPrefix(args[i], "--format=") || strings.HasPrefix(args[i], "-format=") || strings.HasPrefix(args[i], "-f=") {
			_, format, _ = strings.Cut(args[i], "=")
		}
		if args[i] == "--quiet" || args[i] == "-q" || args[i] == "--quiet=true" || args[i] == "-q=true" {
			quiet = true
		}
	}
	var buffer bytes.Buffer
	if err := runNormalizedCommand(args, &buffer); err != nil {
		return err
	}
	if bytes.Contains(buffer.Bytes(), []byte("Usage:")) && !json.Valid(buffer.Bytes()) {
		if format == "json" {
			return json.NewEncoder(out).Encode(map[string]string{"help": strings.TrimSpace(buffer.String())})
		}
		_, err := io.Copy(out, &buffer)
		return err
	}
	return RenderOutput(buffer.Bytes(), format, quiet, out)
}

type pluginExitError struct{ code int }

func (e *pluginExitError) Error() string { return "plugin exited" }

func runPublicPlugin(args []string, out io.Writer) (bool, int) {
	server, workspace, project, format := "", os.Getenv("GUARDRAIL_WORKSPACE"), os.Getenv("GUARDRAIL_PROJECT"), "table"
	i := 0
	for i < len(args) {
		name := args[i]
		switch name {
		case "--server", "-server", "--workspace", "-workspace", "-w", "--project", "-project", "-p", "--format", "-format", "-f":
			if i+1 >= len(args) {
				return false, 0
			}
			value := args[i+1]
			switch name {
			case "--server", "-server":
				server = value
			case "--workspace", "-workspace", "-w":
				workspace = value
			case "--project", "-project", "-p":
				project = value
			case "--format", "-format", "-f":
				format = value
			}
			i += 2
		case "--quiet", "-q", "--verbose", "--quiet=true", "-q=true", "--verbose=true", "--quiet=false", "-q=false", "--verbose=false":
			i++
		default:
			if flagName, value, hasValue := strings.Cut(name, "="); hasValue {
				switch flagName {
				case "--server", "-server":
					server = value
				case "--workspace", "-workspace", "-w":
					workspace = value
				case "--project", "-project", "-p":
					project = value
				case "--format", "-format", "-f":
					format = value
				default:
					return false, 0
				}
				i++
				continue
			}
			if strings.HasPrefix(name, "-") {
				return false, 0
			}
			for _, core := range []string{"scene", "policy", "binding", "run", "audit", "workspace", "status", "capabilities", "version", "help", "completion", "mcp-proxy"} {
				if name == core {
					return false, 0
				}
			}
			explicit := server != "" || os.Getenv("OPEN_GUARDRAIL_URL") != ""
			if server == "" {
				server = defaultServerURL()
			}
			explicitValue := "false"
			if explicit {
				explicitValue = "true"
			}
			return RunExternalPlugin("guardrailctl", name, args[i+1:], map[string]string{
				"GUARDRAIL_SERVER_URL": server, "GUARDRAIL_WORKSPACE": workspace,
				"GUARDRAIL_PROJECT": project, "GUARDRAIL_FORMAT": format,
				"GUARDRAIL_SERVER_EXPLICIT": explicitValue,
			}, os.Stdin, out, os.Stderr)
		}
	}
	return false, 0
}

// RenderOutput applies the shared table, plain, JSON and quiet output contract.
func RenderOutput(data []byte, format string, quiet bool, out io.Writer) error {
	if len(data) == 0 {
		return nil
	}
	var value any
	if json.Unmarshal(data, &value) != nil {
		_, err := out.Write(data)
		return err
	}
	if quiet {
		ids := extractIDs(value)
		for _, id := range ids {
			if _, err := fmt.Fprintln(out, id); err != nil {
				return err
			}
		}
		return nil
	}
	if format == "json" {
		_, err := out.Write(data)
		return err
	}
	if format == "plain" {
		pretty, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(pretty))
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	switch typed := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			fmt.Fprintf(w, "%s\t%s\n", key, compactValue(typed[key]))
		}
	case []any:
		for _, item := range typed {
			fmt.Fprintln(w, compactValue(item))
		}
	default:
		fmt.Fprintln(w, compactValue(value))
	}
	return w.Flush()
}

func compactValue(value any) string { data, _ := json.Marshal(value); return string(data) }

func extractIDs(value any) []string {
	switch typed := value.(type) {
	case []any:
		var ids []string
		for _, item := range typed {
			ids = append(ids, extractIDs(item)...)
		}
		return ids
	case map[string]any:
		for _, key := range []string{"runId", "policyId", "revisionId", "id", "key"} {
			if id, ok := typed[key].(string); ok && id != "" {
				return []string{id}
			}
		}
		for _, key := range []string{"run", "scene", "policy", "revision", "items"} {
			if nested, ok := typed[key]; ok {
				return extractIDs(nested)
			}
		}
	}
	return nil
}

func runNormalizedCommand(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, err := fmt.Fprintln(out, rootHelp)
		return err
	}
	if args[0] == "--version" || args[0] == "-v" {
		return run([]string{"version"}, out)
	}
	server, format, quiet, verbose := "", "table", false, false
	workspace, project := os.Getenv("GUARDRAIL_WORKSPACE"), os.Getenv("GUARDRAIL_PROJECT")
	remaining := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			remaining = append(remaining, args[i:]...)
			break
		}
		argName, argValue, hasEquals := strings.Cut(args[i], "=")
		switch argName {
		case "--server", "-server":
			if hasEquals {
				if argValue == "" {
					return usageError("--server requires a URL")
				}
				server = argValue
				continue
			}
			if i+1 >= len(args) || args[i+1] == "" {
				return usageError("--server requires a URL")
			}
			i++
			server = args[i]
		case "--format", "-format", "-f":
			if hasEquals {
				format = argValue
				continue
			}
			if i+1 >= len(args) {
				return usageError("--format requires a value")
			}
			i++
			format = args[i]
		case "--workspace", "-workspace", "-w":
			if hasEquals {
				workspace = argValue
				continue
			}
			if i+1 >= len(args) {
				return usageError("--workspace requires an ID")
			}
			i++
			workspace = args[i]
		case "--project", "-project", "-p":
			if hasEquals {
				project = argValue
				continue
			}
			if i+1 >= len(args) {
				return usageError("--project requires an ID")
			}
			i++
			project = args[i]
		case "--quiet", "-q":
			quiet = !hasEquals || argValue == "true"
		case "--verbose":
			verbose = !hasEquals || argValue == "true"
		default:
			remaining = append(remaining, args[i])
		}
	}
	args = remaining
	if format != "table" && format != "plain" && format != "json" {
		return usageError("--format must be table, plain or json")
	}
	if len(args) == 0 {
		_, err := fmt.Fprintln(out, rootHelp)
		return err
	}
	if helpRequested(args) && args[0] != "scene" && args[0] != "policy" && args[0] != "binding" && args[0] != "run" && args[0] != "help" && args[0] != "completion" {
		return printCommandHelp(args, out)
	}
	if server != "" && (args[0] == "status" || args[0] == "version" || args[0] == "capabilities") {
		return run([]string{"--server", server, args[0]}, out)
	}
	if verbose {
		resolved := server
		if resolved == "" {
			resolved = defaultServerURL()
		}
		started := time.Now()
		defer func() {
			fmt.Fprintf(os.Stderr, "server=%s elapsed=%s\n", resolved, time.Since(started).Round(time.Millisecond))
		}()
	}
	for _, core := range []string{"scene", "policy", "binding", "run", "help", "completion"} {
		if args[0] == core {
			return runPublicCore(args, server, workspace, project, format, quiet, out)
		}
	}
	if server != "" && args[0] != "workspace" {
		args = injectServer(args, server)
	}
	switch args[0] {
	case "mcp":
		return usageError("guardrailctl mcp requires the guardrailctl-mcp plugin; install it before retrying")
	case "mcp-proxy":
		return runMCPProxy(args[1:], os.Stdin, out, os.Stderr)
	case "audit":
		return runAudit(args, out)
	case "workspace":
		if len(args) != 2 || args[1] != "list" {
			return usageError("usage: guardrailctl workspace list")
		}
		if server == "" {
			server = defaultServerURL()
		}
		client, err := newAPIClient(server, os.Getenv("OPEN_GUARDRAIL_TOKEN"), 5*time.Second, diagnosticResponseLimit, false)
		if err != nil {
			return err
		}
		response, err := client.generated.ListWorkspacesWithResponse(context.Background())
		if err != nil {
			return transportError(err, false)
		}
		if err := validateResponse(response, diagnosticResponseLimit, "workspace list request", false); err != nil {
			return err
		}
		_, err = out.Write(response.Body)
		return err
	case "status", "version", "capabilities":
		return run(args, out)
	default:
		return usageError("unknown command: " + args[0])
	}
}

func helpRequested(args []string) bool {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

func printCommandHelp(args []string, out io.Writer) error {
	path := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			break
		}
		if strings.HasPrefix(arg, "-") {
			break
		}
		path = append(path, arg)
	}
	if len(path) == 0 {
		_, err := fmt.Fprintln(out, rootHelp)
		return err
	}
	usage := "Usage: guardrailctl " + strings.Join(path, " ")
	switch strings.Join(path, " ") {
	case "scene":
		usage += " list|get|create"
	case "policy":
		usage += " list|get|draft|revision"
	case "binding":
		usage += " list|set|delete"
	case "run":
		usage += " create|get|list|wait|submission|revision|report|credential"
	case "run submission":
		usage += " list|get|create"
	case "run revision":
		usage += " get"
	case "run report":
		usage += " export"
	case "run credential":
		usage += " rotate"
	case "policy draft":
		usage += " get|save|publish"
	case "policy revision":
		usage += " list|get|activate"
	case "workspace":
		usage += " list"
	default:
		usage += " [flags]"
	}
	_, err := fmt.Fprintln(out, usage+"\nUse --format json for structured output. Mutations may change server state; inspect the resource before retrying a failed request.")
	return err
}

func injectServer(args []string, server string) []string {
	depth := 1
	if len(args) > 1 && args[0] != "mcp-proxy" && !strings.HasPrefix(args[1], "-") {
		depth = 2
	}
	if len(args) > 2 && (args[1] == "submission" || args[1] == "revision" || args[1] == "report" || args[1] == "credential" || args[1] == "draft" || args[1] == "mcp") {
		depth = 3
	}
	result := append([]string{}, args[:depth]...)
	result = append(result, "--server", server)
	return append(result, args[depth:]...)
}
