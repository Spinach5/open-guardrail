# Package layout and extension boundaries

Use the [HTTP API](api.md) or [CLI](../cmd/guardrailctl/README.md) to connect
an evaluator or execution tool. See the [integration examples](../integrations/README.md)
for working clients. A deployment pipeline can use these interfaces without
compiling a custom server.

## Dependency boundaries

| Package | Responsibility |
| --- | --- |
| `internal/domain` | Spec validation, canonicalization and decision rules, independent of HTTP, SQL and platform SDKs |
| `internal/application` | Use cases and the repository and transaction interfaces they consume |
| `internal/adapters` | HTTP transport, storage transactions and translation of external data |
| `internal/bootstrap` | Configuration, storage, HTTP server startup and shutdown |
| `extension/resource` | Run context contracts and their HTTP client |
| `storage/driver` | Compiled-in storage driver registration |

Keep dependencies pointing inward. Application code uses domain rules and must
not import adapters or bootstrap. See [runtime architecture](architecture.md)
for request handling and storage.

## Core and adapter responsibilities

The core validates Specs, selects and freezes a Revision for each Run, checks
authorization and evidence, and records the decision and required audit events.
It owns expiry, idempotency and the Run state machine.

An evaluator gathers observations and submits a complete assessment. The
execution tool verifies the decision, evidence, current target and its own
permissions before acting. In a delivery workflow, the CD platform controls
batches, traffic and continuation. Keep platform recipes in `integrations/`
and private clients in the adopter's own module.

## Resource bindings

Trusted integrations supply binding candidates in `policySelection.resources`
when creating a Run. This example selects a Policy for application `app-1`.

```json
{
  "sceneKey": "recovery",
  "changeSet": {"changeSetRef": "change-1"},
  "policySelection": {"resources": [{"kind": "application", "id": "app-1"}]},
  "references": [{"kind": "release", "id": "release-1"}]
}
```

`changeSet` is opaque business context; its example field is not a standard
OpenGuardrail field. Resources are trusted selection inputs, not independently
verified business ownership. Missing resources or an entirely unbound set uses the
Scene default; partially bound resources or conflicting bindings return 409.
Explicit `policySelection.revisionId` selection requires permission and cannot
be combined with `policySelection.resources`. Top-level `references` are lookup
keys only. They neither select a Policy nor establish ownership.

A Run freezes the selected Spec, including its YAML and digest. For a Draft,
`selection.revisionStatus` records `DRAFT` even after publication. Read the
[Run's frozen Revision](runs.md) to inspect the original input.

## Optional Run context plugins

Set either or both endpoints on a Scene. This example shows the `plugins`
field of a Scene PATCH request.

```json
{
  "plugins": {
    "changeSet": {"url": "https://delivery.example.org/context"},
    "bindingCandidates": {"url": "https://delivery.example.org/resources"}
  }
}
```

Use complete HTTPS URLs without embedded credentials, query strings or fragments.
A PATCH containing `plugins` replaces both settings. Include any endpoint you
want to keep. Send `{"plugins": {}}` to clear both, or omit `plugins` to leave
them unchanged. See [ScenePlugins](../api/openapi/openapi.yaml) and
[endpoint validation](../extension/resource/plugins.go).

The `plugins.changeSet` plugin enriches the caller's opaque ChangeSet before Run selection.
The `plugins.bindingCandidates` plugin returns ordered groups of `{kind,id}` references;
OpenGuardrail then looks up its own bindings and freezes the chosen Revision.
Neither plugin writes Specs, bindings or decisions. OpenGuardrail sends a POST directly to each configured URL. Callers may provide
complete ChangeSets and resource references without configuring these plugins.

## Planned providers

The public server composition API and replaceable providers are design proposals.
The first provider should ship with a default implementation and a synthetic
consumer built as a separate Go module using only public types. Keep database
handles, internal services and private SDK objects behind the adapter.

- **Identity** adapters verify credentials and map delegated identities to actors.
  Wire login routes explicitly and preserve standalone access by default.
- **Authorization** providers supply role and permission facts. The application
  still checks scope, ownership and Run participation. Distinguish denial,
  cancellation and provider failure. None grants access.
- **Delivery** providers map change IDs, targets and checkpoints. Define retry
  identity and stale-input handling, then freeze decision inputs with the Run.
- **Observability** adapters use standard logging and telemetry APIs. Required
  audit records stay in the same transactions as the business operations.

Reuse the standard configuration validation, lifecycle, storage, migrations,
handlers and UI. Check equivalent behavior with default and external providers,
including retries, cancellation and failures. See the
[provider design rationale](adr/0001-product-baseline.md#provider-execution-clarification).
