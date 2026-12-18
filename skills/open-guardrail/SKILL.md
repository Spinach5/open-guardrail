---
name: open-guardrail
description: >-
  Assistant for the OpenGuardrail CLI (`guardrailctl`). Covers Scene, Policy, immutable Revision, and exact Resource Binding
  management; authoring, validating, publishing, and activating `guardrail.open/v1alpha1` GuardrailSpec YAML documents;
  creating, inspecting, waiting on, and exporting diagnostic reports for evaluation Runs; rotating Run credentials;
  and submitting complete Snapshot evidence with Fail-Closed verification.
  Use when the user mentions `guardrailctl`, OpenGuardrail Scenes/Policies/Bindings/Runs, `GuardrailSpec` YAML authoring,
  or CLI-based evidence submission and Run diagnostics.
---

# OpenGuardrail CLI Guide (`guardrailctl`)

Use `guardrailctl` to manage OpenGuardrail policies and run Fail-Closed evaluations safely.

## 1. Command Discovery & Transport

1. **Verify syntax with `--help`**: When a subcommand or flag is uncertain, run `guardrailctl <subcommand> --help` instead of guessing.
2. **Server selection**: Pass `--server <URL>` or set `OPEN_GUARDRAIL_URL` (optional `OPEN_GUARDRAIL_TOKEN` for authenticating proxies). Plain HTTP is allowed only for literal loopback addresses (`127.0.0.1`, `::1`).
3. **Structured output**: Prefer `-f json` (or `--format json`) when chaining commands; use `-q` when only IDs are needed. Omit unset flags instead of passing empty strings.

For an offline installation check, run `guardrailctl --client-version` and
`guardrailctl <plugin> --client-version` for each bundled plugin (`hook`, `pack`,
`mcp`). Compare all four build versions. The `version` command contacts the
server. Pack catalog versions describe individual scenarios.

## 2. Security & Fail-Closed Rules

- **Strict credential isolation**: `guardrailctl run create` and `guardrailctl run credential rotate` write the Run Submission credential to a new `0600` private file outside the Git working tree (`umask 077` + `mktemp -d`). **Never** print, log, commit, or echo the token.
- **Uncertain writes**: Save a stable `--operation-id` before mutating POSTs. Read back the target first when its ID is known. For an uncertain `run create` without a Run ID, follow [creation recovery](references/runs-and-submissions.md) using the original key and input with an unused credential path. Never guess from business history.
- **Select the exact assessment**: Save the Run ID returned for this attempt. A business ID can group several Runs. Use the operation ID for retries.
- **Fail-Closed verdict verification**: `guardrailctl run wait` exiting `0` only proves `status == FINISHED` — it does **not** prove `ALLOW`. Always verify `status == "FINISHED"`, `result == "PASS"`, `decision == "ALLOW"`, matching `sceneKey`/`businessId`/`changeSetDigest`, and `now < decisionExpiresAt` before permitting a guarded action.
- **Honest evidence**: Report `UNKNOWN` with explicit gap details when observations are unavailable or blocked. Never fabricate `PASS`.

## 3. Task Routing (Read Only What You Need)

| Task | Reference |
| --- | --- |
| Initialize or inspect Scenes, inspect Policies, manage exact Resource Bindings | [Scenes, Policies & Bindings](references/scenes-and-bindings.md) |
| Author/validate `guardrail.open/v1alpha1` Spec YAML, save Draft, publish & activate Revisions | [Spec Authoring & Publication](references/spec-authoring.md) |
| Create/inspect/list/wait/report Runs, rotate credentials, submit complete Snapshot evidence | [Runs & Evidence Submissions](references/runs-and-submissions.md) |
