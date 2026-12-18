# Cline CLI command hooks

Use this opt-in integration for project command rules on macOS or Linux. It
targets the Cline CLI file hook for `run_commands`. The VS Code extension uses
a separate interface. The default `--agent all` still manages the two JSON
clients, Claude Code and Codex. It does not create executable Cline scripts. Once opted in, Cline checks
direct rules registered for either `cline` or `all`.

## Set up a project

From the project root, with the native tools on your PATH, preview the file
and add a command rule using a Spec you have reviewed. The example assumes
the [artifact-check Spec](../examples/policies/artifact-check.yaml) is in the
same relative location in your project.

```sh
guardrailctl hook setup --agent cline --dry-run
guardrailctl hook add --agent cline --command 'artifact promote' --spec ./examples/policies/artifact-check.yaml
guardrailctl hook doctor --agent cline --host-probe
```

Inspect `.cline/hooks/PreToolUse.sh` before loading it. It refers to local
checker binaries by absolute path. Keep it out of version control. If the file
already exists and is not managed by OpenGuardrail, setup stops without
replacing it. Other hooks are left alone.

Start a new Cline CLI session in this directory. Ask Cline to run exactly the
harmless probe printed by the doctor through `run_commands`. The hook should
stop the call. Run `guardrailctl hook doctor --agent cline` again and check for
`host_verified`. Installation alone does not verify that the host invokes the
hook. Use `guardrailctl hook setup --agent cline --skip-service` to repair a
missing hook. Use `guardrailctl hook uninstall --agent cline` to remove it.
Uninstall preserves locally edited scripts and leaves rules registered.

## File protocol and limits

Cline passes a [tool call](https://github.com/cline/cline/blob/main/sdk/examples/hooks/README.md)
on stdin. A minimal example is

```json
{"hookName":"tool_call","tool_call":{"name":"run_commands","input":{"commands":["git status","artifact promote"]}}}
```

The adapter reads the typed input, validates the whole batch, and checks each
command in order from the hook working directory. It never executes the commands.
A denial stops the entire tool call. The wrapper prints `{"cancel":false}` on
success or a cancellation with an error message on failure. Diagnostic output
goes to stderr. Malformed command payloads, conflicting command fields,
duplicate JSON keys and events larger than 256 KiB are rejected. Other tools
can omit input. Ordinary unmatched commands require no service request.

This adapter handles direct command rules. Installing a Cline hook does not
add Cline to ScenarioPacks that specify other clients. Existing client filters
remain in effect. This local hook depends on the host loading it, waiting for it
and applying its decision. It does not control a user's terminal or commands
inside external scripts.
