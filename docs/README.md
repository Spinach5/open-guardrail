# OpenGuardrail documentation

Start with [Getting started](getting-started.md) to run the first-batch check with your coding agent or
[core concepts](concepts.md) for the policy, Run and evidence model.

## Use and integrate

| Goal | Guide |
| --- | --- |
| Understand and try the product | [Product overview](product-overview.md), [plan your integration](adoption-guide.md), [native installation](native-install.md), [Agent plugin](plugin-trial.md) |
| Configure storage and remote access | [Configuration](configuration.md), [Docker](docker.md), [access and Run credentials](access.md) |
| Register workspaces and use scoped URLs | [Workspace-scoped management](workspaces.md) |
| Write and publish a GuardrailSpec | [GuardrailSpec YAML reference](guardrailspec-reference.md), [Scenes and Specs](scenes-and-specs.md) |
| Inspect the decision and evidence | [Audit queries and Run reports](audit-and-reports.md#run-report) |
| Evaluate a Run | [CLI walkthrough](run-walkthrough.md), [Runs and submissions](runs.md), [resource bindings](../examples/resource-bindings/README.md) |
| Integrate an application or Agent | [API](api.md), [OpenAPI contract](../api/openapi/openapi.yaml), [CLI](../cmd/guardrailctl/README.md), [built-in ScenarioPack registry](../packs/registry.json), [integration examples](../integrations/README.md) |
| Try an Agent workflow | [Recovery Agent demo](../examples/agent-demo/README.md) |

## Develop and contribute

| Goal | Guide |
| --- | --- |
| Understand the implementation and plans | [Architecture](architecture.md), [extension boundaries](extensions.md), [roadmap](development-roadmap.md) ([中文](i18n/development-roadmap.zh-CN.md), contributor document), [baseline ADR](adr/0001-product-baseline.md) |
| Build or contribute | [Development](development.md), [contributing](../CONTRIBUTING.md) |
| Prepare or verify a release | [Release notes](release-notes.md), [release verification](releases.md), [dependency review](dependency-licenses.md) |
| Report a vulnerability | [Security policy](../SECURITY.md) |

Guides describe the current checkout unless marked as planned or historical.
Examples use synthetic data; use your own identifiers and keep credentials private.
For project status and current limitations, see the [README](../README.md).
