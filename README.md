<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-wordmark-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/images/logo-wordmark-light.png">
  <img src="docs/images/logo-wordmark-light.png" width="260" alt="OpenGuardrail">
</picture>

English | [简体中文](docs/i18n/README.zh-CN.md)

### Verify evidence before AI agents act

**A scenario-agnostic guardrail core with reusable channel plugins and declarative Scenario Packs for high-impact AI actions where static rules are not enough.**

[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

[Why OpenGuardrail](#why-openguardrail) · [Architecture & Scenario Packs](#architecture--scenario-packs) · [Quickstart](#quickstart) · [Channels & Integrations](#channels--integrations) · [Docs](docs/README.md)

</div>

---

## Why OpenGuardrail?

Stop relying on system prompts alone and hoping AI agents won't break production—**no valid evidence, no execution**. When AI agents act on real systems—pushing code, calling MCP tools, promoting artifacts, or advancing production rollouts—many critical risks **cannot be enumerated by static rules**. Judging whether an action violates business invariants, omits key context, or introduces subtle side effects requires evaluating multi-source evidence against natural-language criteria.

| Approach | What it handles | Where it falls short |
| --- | --- | --- |
| **System prompts / approval popups** | Ad-hoc reminders | Easy to bypass or rubber-stamp; no structured evidence or audit trail |
| **Static rules (regex, linters, `pre-push`, blacklists)** | Fixed syntactic checks | Blind to semantic intent, cross-source context, and business invariants |
| **OpenGuardrail** | **Natural-language specs + independent read-only evaluators** | Freezes exact action context, validates structured evidence, and enforces time-limited `ALLOW` / `DENY` decisions |

*The agent proposes; an independent evaluator investigates; the gate decides.*
*Status: `v1alpha1` preview — see [boundaries and current status](#boundaries--current-status).*

[![An agent submits evidence, OpenGuardrail records a decision, and the execution tool checks it before acting.](docs/images/readme-hero.png)](docs/images/readme-hero.svg)

---

## Architecture & Scenario Packs

OpenGuardrail decouples the **scenario-agnostic guardrail core**, **reusable channel plugins**, and **declarative Scenario Packs**: authors publish new scenarios declaratively without modifying Go code, and users install, toggle, and compose only the scenarios they need.

[![OpenGuardrail three-layer architecture: Scenario Packs, Channel Plugins, and Core.](docs/images/scenario-packs-architecture.png)](docs/images/scenario-packs-architecture.svg)

- **Clear separation of concerns**: Channel rules (Hook / MCP Proxy) only decide **what to intercept**; once matched, the linked `GuardrailSpec` defines **what evidence is required before allowing execution**.
- **Declarative first**: Packs ship `pack.yaml` and `spec.yaml` with user-editable natural-language instructions in `.guardrail/specs/<pack>.yaml`—zero executable code.
- **Process-external evaluators**: The Go core stays model-agnostic; each scenario uses an independent read-only evaluator (e.g., `ocr`, a separate agent CLI, or a custom verifier).
- **Multi-pack & direct-rule support**: Multiple enabled packs on the same channel compose with strict `AND` semantics. You can also register direct project command guards (`guardrailctl hook add`) or wrap a single MCP tool (`guardrailctl mcp --tool ... --spec ...`) without Git, Scenario Packs, or `ocr`.

See the [Scenario Packs guide](docs/scenario-packs.md) to install, configure, or author your own pack.

---

## Quickstart

### 1. Install or build

Download a native release archive that includes `open-guardrail`, `guardrailctl`, `guardrailctl-hook`, `guardrailctl-pack`, `guardrailctl-mcp`, and the built-in `registry` from [GitHub Releases](https://github.com/alibaba/open-guardrail/releases), then verify offline plugin parity with `guardrailctl --client-version` (see [Native installation](docs/native-install.md); older releases such as `v0.1.0-alpha.1` do not include the full plugin set).

Or build all binaries from source with Go (version in [go.mod](go.mod)):

```sh
git clone https://github.com/alibaba/open-guardrail.git
cd open-guardrail && make build
export PATH="$PWD/bin:$PATH"
```

### 2. Enable your first guardrail in a project

**Option A — Built-in Scenario Pack (`ocr-push-gate`, requires [open-code-review (`ocr`)](https://github.com/alibaba/open-code-review) 1.14.8+):**

```sh
cd /path/to/your-repo
guardrailctl pack install ocr-push-gate --agent all --scope project
guardrailctl hook doctor --agent all --scope project
```

This starts a local SQLite service, registers non-destructive `PreToolUse` hooks for **Claude Code** (`.claude/settings.json`) and **Codex CLI** (`.codex/hooks.json`), and creates `.guardrail/specs/ocr-push-gate.yaml`.
*(For Codex CLI, review and trust the new hook once in `/hooks`.)*

**Option B — Direct command guard (no Git, Scenario Pack, or `ocr` required):**

```sh
guardrailctl hook add --command 'artifact promote' --spec ./examples/policies/artifact-check.yaml
guardrailctl hook check --command 'artifact promote --env staging'
```

### 3. Customize rules in plain language

For `ocr-push-gate`, edit `spec.instructions` in `.guardrail/specs/ocr-push-gate.yaml` (keeping the other fields and checks):

```yaml
spec:
  instructions: |-
    Block commits that weaken or delete existing tests just to make checks pass.
    Block silent error swallowing on database writes, payments, or auth flows.
    Block unrelated refactors or leftover debug code.
```

Run `guardrailctl hook eval` after editing to sync and freeze the project Spec. Spec changes invalidate older approvals, and every historical Run retains the exact rule text that was active. Ordinary commands pass through with zero HTTP overhead; remove hooks anytime with `guardrailctl hook uninstall --agent all`.

---

## See It in Action

OpenGuardrail can review the first batch of a production rollout. This demo uses simulated order data to show how consistency checks between payments and orders can reveal potential risks even when metrics and alerts show no signs of trouble.

![First-batch rollout review using simulated orders](docs/media/first-batch-run.en.gif)

[Try the local first-batch demo](examples/agent-demo/README.md) · [Offline GIF replay](docs/media/first-batch-run.en.gif) · [Try file cleanup without a model](examples/cleanup-demo/README.md)

---

## Channels & Integrations

The same scenario-agnostic policy, evidence, and decision contract powers local coding agents, MCP servers, and production delivery pipelines:

| Goal | Guide |
| --- | --- |
| **Coding Agent Hooks (`guardrailctl hook`)** — `PreToolUse` gates for Claude Code and Codex CLI via Scenario Packs or direct project command rules | [Local ScenarioPacks](docs/scenario-packs.md) |
| Check stdio tool calls against their exact arguments | [MCP proxy](integrations/mcp-proxy/README.md) |
| Explore the built-in single-branch push review and artifact promotion examples | [ScenarioPack registry](packs/registry.json) |
| Verify a release decision in a separate deployment job | [GitHub Actions](integrations/github-actions/README.md) |
| **Production First-Batch Rollout** — Correlate metrics, error logs, code changes, and simulated order states to decide whether to proceed with the next batch ([30s GIF](docs/media/first-batch-run.en.gif)) | [Agent demo](examples/agent-demo/README.md) |
| **Jenkins / Argo Rollouts** — Simulated delivery pipeline gates | [Jenkins](integrations/jenkins/README.md) · [Argo Rollouts](integrations/argo/README.md) |
| **Custom Applications** — Integrate directly over HTTP or CLI | [HTTP API](docs/api.md) · [OpenAPI](api/openapi/openapi.yaml) · [CLI](cmd/guardrailctl/README.md) |

**MCP Proxy (`guardrailctl mcp`)** — Wraps stdio MCP servers (Cursor, Claude Code, Cline); read-only calls pass through, guarded calls require argument-bound `ALLOW` and support lazy per-tool local Spec resolution.

See [all integrations](integrations/README.md) for prerequisites and examples.

---

## How It Works

1. **Define the checks.** Publish a [GuardrailSpec](docs/guardrailspec-reference.md) for a class of actions (a Scene).
2. **Freeze a Run.** The server captures the selected immutable policy revision and the exact operation context (`changeSet`).
3. **Evaluate independently.** A process-external evaluator or CI job checks the target and submits structured evidence with the Run's own credential. All checks must pass for `ALLOW`.
4. **Enforce and audit.** The execution tool verifies the authoritative Run (`PASS → ALLOW`; `BLOCKED` or `UNKNOWN → DENY`), target match, and validity window, with full history in the embedded Web Console (`open-guardrail serve` → `http://127.0.0.1:8080`).

[Walk through a Run](docs/run-walkthrough.md) · [Core concepts](docs/concepts.md)

---

## Boundaries & Current Status

- **Local personal mode**: Designed to catch LLM blind spots, self-rationalization, and accidental actions. It is **not** an OS-level sandbox against malicious shell/PTY processes running as the same OS user.
- **Channel coverage**: Each channel only enforces actions routed through it (e.g., hooks do not intercept manual terminal commands or IDE buttons; `guardrailctl hook doctor` reports coverage). `ALLOW` does not grant business permissions.
- **Preview & access model**: `v1alpha1` supports single-instance SQLite and PostgreSQL deployments; API and storage contracts may change during preview. The default console and management API are accessible to anyone who can reach the service—restrict shared deployments to a trusted network or authenticating proxy. See [access and Run credentials](docs/access.md).

[Native installation](docs/native-install.md) · [Configuration](docs/configuration.md) · [Docker behind HTTPS](docs/docker.md)

## Documentation & Community

- [Documentation index](docs/README.md) · [Runs and submissions](docs/runs.md) · [Runtime architecture](docs/architecture.md) · [Extension boundaries](docs/extensions.md) · [Roadmap](docs/development-roadmap.md) · [Release notes](docs/release-notes.md)
- [Contributing](CONTRIBUTING.md) · [GitHub Issues](https://github.com/alibaba/open-guardrail/issues) · [Code of Conduct](CODE_OF_CONDUCT.md) · [SECURITY.md](SECURITY.md)
- [Apache License 2.0](LICENSE) · [Third-party notices](third_party/README.md)
