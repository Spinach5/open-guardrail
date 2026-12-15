# Meet OpenGuardrail

OpenGuardrail records the checks behind an agent's request to change data,
call a tool or advance a rollout. The execution tool can inspect that record
before deciding whether to proceed.

## Why use it?

For a release review, a low error rate can hide a failed order update.
A policy can require the agent to check logs and verify affected orders.
The resulting Run ties each finding to the policy version and operation.
[Try the first-batch example](getting-started.md#run-the-first-batch-check).

## How it works

1. Publish a [GuardrailSpec](guardrailspec-reference.md) defining checks and required evidence.
2. An evaluator investigates and uses the Run's credential to submit a complete assessment.
3. The service checks the evidence structure and records a decision. The execution
   tool verifies a current `ALLOW`, the exact target, supporting observations,
   current state and its own permissions before acting.

## Start where it fits your workflow

- [MCP proxy](../integrations/mcp-proxy/README.md) for stdio tool calls
- [GitHub Actions](../integrations/github-actions/README.md) for deployments
- [Native installation](native-install.md) and [Agent plugin](plugin-trial.md) for local trials
- [Integration guide](../integrations/README.md) for other workflows
