# Getting started

After the first batch deploys, have your coding agent follow the Spec and inspect metrics, logs and alerts before the next batch proceeds. [Watch the 30-second run](media/first-batch-run.mp4)

Downloaded **v0.1.0-alpha.1**? Follow the [native installation guide](native-install.md)
for its administrator setup, cleanup demo and CLI. The first-batch check below requires a newer build.

## Run the first-batch check

With Make, Python 3.9+ and the Go version in `go.mod` installed, open the checkout containing `examples/agent-demo/first_batch.py` in your coding agent (such as Claude Code, Cursor, Codex, or Antigravity) and send this message.

> Use $open-guardrail-demo to check the first batch and tell me whether the next batch can proceed.

The agent starts a temporary service, checks metrics, logs and alerts against the Spec, and shows its findings and the recorded decision in chat. In the default synthetic data, payment for `order-42` was captured while its state is still `pending`. Expect `BLOCKED / DENY`. No OpenGuardrail console login is needed.

The agent links a local JSON file with the Run report and the observations behind its decision. You can reopen it after the temporary service, database and credentials are removed. To inspect the live console, ask for it when starting the trial.

## Evaluation flow

[![OpenGuardrail evaluation flow: publish and activate a policy, create a Run, submit a complete assessment, read the Run and final Submission, and apply the decision in the calling system.](images/overview.png)](images/overview.svg)

Open the diagram for the full-size SVG. See [core concepts](concepts.md) for the
policy, assessment and decision model.

## Prerequisites

For a source checkout:

- The Go toolchain specified in `go.mod`.
- Make for `make build`.
- Python 3.9+ only if you run the local demo below.

Run commands from the checkout root. Building the server and CLI does not require
Node.js or Docker.

If you received a preview binary archive, first follow
[archive verification](releases.md#check-and-try-a-downloaded-archive).
Run commands from its extraction root. Use `./open-guardrail` and
`./guardrailctl` in place of the source build's `./bin/` paths; running the
binaries needs no Go, Node.js or Python.

## Optional file cleanup without a model

With Python 3.9+ available, run the following command from the source checkout
or archive root. A source checkout also needs Go:

```sh
python3 examples/cleanup-demo/demo.py
```

The script builds the commands from source or uses the binaries in an archive.
It starts a temporary direct-access local service and a controlled file cleanup tool. Source builds can download Go
dependencies on their first run. The demo needs Python 3.9+; release assembly
and the maintainer verification scripts separately require Python 3.12+.

Open the printed **Demo** URL first. No login is required for the cleanup task
or its Run details. Leave the default selection and click **Run cleanup task**:

1. The runner requests deletion of all four sample files, including protected
   orders and configuration. The service stores a `BLOCKED / DENY` Run.
2. The runner narrows its request to the two temporary files and submits a new
   assessment. The service stores a `PASS / ALLOW` Run.
3. The deletion tool rereads the Run and accepted evidence, verifies their
   identity and validity, and deletes only the approved temporary files.
4. Inspect both Runs in the page. Restore the files, change the selection or
   batch limit and rerun to compare the actual result.

Leave the terminal open while inspecting the records. Ctrl-C stops the service
and removes its temporary data and credentials. The original Recovery contract
self-check is available with `python3 examples/agent-demo/smoke.py`; it exits
and cleans up immediately. Its `--keep-running` option preserves the records for
browser inspection until Ctrl-C. With `v0.1.0-alpha.1`, set a temporary password
when prompted by `--keep-running` and sign in to the printed console URL as
`demo` with that password. Development builds require no sign-in.
Use the walkthrough below when you want persistent data or your own policy.

## Connect to your own workflow

Once you've seen how a Run works, connect OpenGuardrail directly to your agent or CD pipeline:

- **MCP tools (Cursor, Claude Code, Cline):** Install the `guardrailctl-mcp` plugin and wrap any stdio MCP server with `guardrailctl mcp` so ordinary unmatched calls pass through and configured or destructive calls require argument-bound evidence. See the [MCP Proxy guide](../integrations/mcp-proxy/README.md).
- **GitHub Actions CD gate:** Use the composite Action and 3-check `release-gate.yaml` Spec to independently verify an unexpired `ALLOW` before production deployment. See the [GitHub Actions guide](../integrations/github-actions/README.md).

## Manual walkthrough: create and inspect your first Run

Follow the [CLI walkthrough](run-walkthrough.md) to publish a policy, create a Run, submit a synthetic assessment and inspect the decision.

## Troubleshooting

| Symptom | Next step |
| --- | --- |
| Python version error | Check `python3 --version` and use Python 3.9+ for the demo. The native binaries and manual walkthrough do not require Python. |
| Go is missing or the build fails | A source checkout needs the Go version in `go.mod` and access to its public dependencies. Run `make build` for compiler diagnostics, or use a native archive. |
| Server exits or does not become ready | The cleanup demo reports a safe error category and the command's exit code when available. Run `./bin/open-guardrail serve` from source or `./open-guardrail serve` from an archive for detailed startup diagnostics. Check the data directory, native binaries and port. |
| Demo address returns 403 | Open exactly the printed `http://127.0.0.1:<port>` address. The cleanup demo does not accept `localhost` or other hostnames. |
| Recovery self-check exits before you can open Runs | Run `python3 examples/agent-demo/smoke.py --keep-running` and keep that terminal open. The default Recovery self-check deliberately removes its temporary records; the cleanup demo already stays running. |
