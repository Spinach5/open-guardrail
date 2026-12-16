<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-wordmark-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/images/logo-wordmark-light.png">
  <img src="docs/images/logo-wordmark-light.png" width="260" alt="OpenGuardrail">
</picture>

English | [简体中文](docs/i18n/README.zh-CN.md)

### Evidence-based action guardrails for AI agents

[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

[See it in action](#see-it-in-action) · [Quickstart](#quickstart) · [How it works](#how-it-works) · [Reference integrations](#reference-integrations)

</div>

## Overview

**OpenGuardrail** helps execution tools decide whether to act on an agent's
request. A versioned policy defines what to check. The agent submits evidence,
and the tool verifies a time-limited `ALLOW` or `DENY` decision before it acts.

[![An agent submits evidence, OpenGuardrail records a decision, and the execution tool checks it before acting.](docs/images/readme-hero.png)](docs/images/readme-hero.svg)

## See it in action

**The first batch is live. Can the next batch proceed?**

At Alibaba we use OpenGuardrail to review the first batch of a production
rollout. This local demo uses synthetic data from a `checkout` service whose
latest change updates the order status after payment.

| Evidence | What the agent finds |
| --- | --- |
| Metrics and alerts | The error rate is within the threshold and there are no active alerts. |
| First-batch logs | The new instances report failed writes after deployment. |
| Code and data | The diff touches the failing write path. A read-only lookup shows payment was captured for `order-42`, but the order is still `pending`. |

The agent reports `BLOCKED`. OpenGuardrail records `DENY`. In production, the
release system would stop the next batch. The demo never contacts a release system.

[![First-batch Run replay. Metrics and alerts are clear, but a rejected write leaves a captured order pending. The agent submits BLOCKED and OpenGuardrail returns DENY.](docs/media/first-batch-run.en.gif)](docs/media/first-batch-run.en.gif)

## Quickstart

Install Make, Python 3.9+ and the Go version specified in [go.mod](go.mod).
Clone the repository and open it in your coding agent.

```sh
git clone https://github.com/alibaba/open-guardrail.git
cd open-guardrail
```

> Use $open-guardrail-demo to check the first batch and tell me whether the next batch can proceed.

If your agent does not discover the Skill, ask it to follow
[the demo instructions](.agents/skills/open-guardrail-demo/SKILL.md).
It starts a temporary service and links a local JSON report you can keep.

| Try in the same chat | Expected result |
| --- | --- |
| Run the default case above | `BLOCKED / DENY` |
| Run it again with healthy data | `PASS / ALLOW` |
| What if the required logs are unavailable? | `UNKNOWN / DENY` |

[Read the Spec](examples/agent-demo/first-batch.yaml) ·
[Inspect the Run report](docs/audit-and-reports.md#run-report) ·
[Try file cleanup without a model](examples/cleanup-demo/README.md)

## How it works

1. **Define the checks.** Publish a [GuardrailSpec](docs/guardrailspec-reference.md)
   for a class of actions, called a Scene.
2. **Create a Run.** The server freezes the selected policy and the exact
   operation context for this evaluation.
3. **Submit evidence.** An agent or CI job checks the target and submits a
   complete assessment with the Run's own credential. A final assessment
   needs every check to pass for `ALLOW`.
4. **Enforce the decision.** The execution tool reads the authoritative Run,
   verifies the target, decision expiry, evidence and current state, and
   checks its own permissions before acting.

OpenGuardrail checks evidence structure and completeness. The caller must
verify the underlying observations. An `ALLOW` grants no business permissions,
and actions that bypass the execution tool remain outside the gate.

[Walk through a Run](docs/run-walkthrough.md) · [Core concepts](docs/concepts.md)

## Reference integrations

| Goal | Guide |
| --- | --- |
| Check stdio tool calls against their exact arguments | [MCP proxy](integrations/mcp-proxy/README.md) |
| Explore the built-in single-branch push review and artifact promotion examples | [ScenarioPack registry](packs/registry.json) |
| Verify a release decision in a separate deployment job | [GitHub Actions](integrations/github-actions/README.md) |
| Try a simulated delivery workflow | [Jenkins](integrations/jenkins/README.md) or [Argo Rollouts](integrations/argo/README.md) |
| Connect your own application | [HTTP API](docs/api.md), [OpenAPI](api/openapi/openapi.yaml) or [CLI](cmd/guardrailctl/README.md) |

See [all integrations](integrations/README.md) for prerequisites and examples.

## Current capabilities and limits

The `v1alpha1` preview includes a standalone service, CLI and embedded console.
Run one service instance per SQLite or PostgreSQL database. API and storage
contracts may change during the preview.

The default console and management API are directly accessible to anyone who
can reach the service. Restrict shared deployments to a trusted network or
an authenticating proxy. See [access and Run credentials](docs/access.md).

[Native installation](docs/native-install.md) · [Configuration](docs/configuration.md) ·
[Docker behind HTTPS](docs/docker.md)

## Target architecture

The diagram includes planned execution claims, receipts and replaceable
providers. See [runtime architecture](docs/architecture.md) for what runs today
and the [roadmap](docs/development-roadmap.md) for future work.

[![Target architecture showing how the CLI, console, evaluation service and storage interact with the delivery platform.](docs/images/target-architecture.png)](docs/images/target-architecture.svg)

## Documentation

[Documentation index](docs/README.md) · [Runs and submissions](docs/runs.md) ·
[Extension boundaries](docs/extensions.md) · [Release notes](docs/release-notes.md)

## Contributing and support

[Contributing](CONTRIBUTING.md) · [GitHub Issues](https://github.com/alibaba/open-guardrail/issues) ·
[Code of Conduct](CODE_OF_CONDUCT.md). Report vulnerabilities privately through
[SECURITY.md](SECURITY.md).

## License

[Apache License 2.0](LICENSE) · [Third-party notices](third_party/README.md)
