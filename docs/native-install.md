# Install the native preview

For the alpha.2 candidate, see [upgrade and smoke tests](upgrade-alpha.2.md).

This guide covers **v0.1.0-alpha.1**. The server and CLI run directly on
Linux or macOS without Go, Node.js or Python. The optional demo needs Python 3.9+.

## Download for your platform

Open the [release downloads](https://github.com/alibaba/open-guardrail/releases/tag/v0.1.0-alpha.1).
Choose the native archive for macOS or Linux and amd64 or arm64, plus `SHA256SUMS`
from the same release. Follow the [archive verification instructions](releases.md#check-and-try-a-downloaded-archive),
then extract the verified archive into an empty directory.

Use the [alpha.1 CLI guide](https://github.com/alibaba/open-guardrail/blob/v0.1.0-alpha.1/cmd/guardrailctl/README.md)
with these binaries. For example, alpha.1 uses `scene apply` and `run submit`.
The [main branch walkthrough](run-walkthrough.md) uses `scene create` and
`run submission create` and requires matching binaries.

For command and MCP gates, v0.1.0-alpha.1 lacks the full plugin set. Check
[GitHub Releases](https://github.com/alibaba/open-guardrail/releases) for a
release that explicitly includes Hook, Pack and MCP. Verify that release's
archive and [check all three plugins](scenario-packs.md) after extraction.
Until such a release is available, developers can run `make build` in a
checkout containing the plugins and put its absolute `bin/` path first on PATH.

For pi or DeepSeek Harness, also choose the complete plugin installation archive
from the same release. Follow the [alpha.1 plugin guide](https://github.com/alibaba/open-guardrail/blob/v0.1.0-alpha.1/docs/plugin-trial.md).

## Try the cleanup demo

From the extraction directory:

```sh
python3 examples/cleanup-demo/demo.py
```

Set and confirm a temporary password for the `demo` console account at the
hidden prompts. Open the printed **Demo** URL without signing in. The separate
**Console** URL uses that account. The runner uses no model and operates on
real disposable files. Press Ctrl-C to stop the trial and remove its data.

## Start a persistent service

From the extraction directory:

```sh
./open-guardrail serve
```

On first start with an empty data directory, open <http://127.0.0.1:8080>
on the same machine and [create an administrator](https://github.com/alibaba/open-guardrail/blob/v0.1.0-alpha.1/docs/local-administrator.md).
This service has its own account, separate from the temporary demo.
The [direct access instructions](access.md) apply to the development version.

## Try the first-batch check

This example is absent from alpha.1. Use a [source checkout](getting-started.md)
or an archive containing `examples/agent-demo/first_batch.py`. For that archive,
open the extraction directory in your coding agent with Python 3.9+ available.
The bundled binaries work without Go or Make.

> Use $open-guardrail-demo to check the first batch and tell me whether the next batch can proceed.

The default simulated order has a captured payment but is still pending.
Expect `BLOCKED / DENY`. The report under `data/first-batch-reports/` survives shutdown.
