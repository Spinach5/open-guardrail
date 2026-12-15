# Runtime architecture

This document describes the code that exists today. Target product decisions are
recorded in [ADR 0001](adr/0001-product-baseline.md), and their implementation order
is tracked in the [development roadmap](development-roadmap.md).

For the caller-facing model and reading paths, see [core concepts](concepts.md)
and the [documentation index](README.md). The
[README diagram](../README.md#target-architecture) includes planned components;
the [getting-started diagram](getting-started.md#evaluation-flow) shows the
implemented evaluation loop.

The core evaluation model is scenario-independent. A caller supplies its Scene,
policy and JSON evaluation context, evaluators submit checks and evidence, and
the caller consumes the recorded decision. Production delivery and recovery are
the first reference integrations.

## Extension points

For additional Run inputs, configure [Scene HTTP plugins](extensions.md#optional-run-context-plugins).
For a new database driver, use [compiled-in registration](../storage/driver/driver.go).
The [provider proposal](extensions.md#planned-providers) covers future identity,
authorization, delivery and observability adapters.

## Runtime

`cmd/open-guardrail` delegates to `internal/servercmd`, which parses startup flags
and creates a signal-aware context.
`internal/config` loads strict YAML and environment settings.
`internal/bootstrap` connects storage, applies or verifies migrations according to
the configured mode, then opens the HTTP listener.
`internal/adapters/httpapi` implements the generated standard-library HTTP server
interface and serves diagnostics, management and runtime APIs, OpenAPI and embedded assets.
`cmd/guardrailctl` delegates to `internal/ctlcmd`, which communicates only over HTTP.

`api/openapi/openapi.yaml` is the source for public HTTP models, route interfaces
and the Go client. Generated code is committed and checked for drift. The generated
router does not replace authorization or complete request validation: the HTTP
adapter retains the origin, CSRF, credential, body-size and unknown-field checks.
Request bodies must be UTF-8 JSON objects with unique keys at every nesting
level; duplicate keys, including escaped spellings of the same key, are rejected
before application commands run.
The outer HTTP middleware generates an opaque trace identifier for every response;
error envelopes repeat it without returning internal error details.

Storage initialization has a 30-second deadline; readiness queries have a two-second
deadline. SIGINT/SIGTERM allow ten seconds to drain HTTP requests before storage
closes. A listener opens only after the database schema is ready.

## Storage

The application selects exactly one backend. `internal/adapters/storage/sqlite` uses a
pure-Go driver, WAL, foreign keys and a bounded busy timeout.
`internal/adapters/storage/postgres` uses pgx through database/sql with a bounded pool.
`internal/adapters/storage` owns lifecycle and Goose migrations embedded from
`migrations/sqlite` or `migrations/postgres`. Compiled-in extensions register a
connection factory, migration filesystem, dialect and conflict handling through
`storage/driver`. The shared repositories depend on these operations rather than
on a particular extension or its third-party driver.

The driver registry selects the backend and its migration dialect. Selection
errors never trigger a fallback to SQLite. Shared repositories implement
portable SQL. Driver packages handle database-specific behavior.

With `database.migrations: auto`, startup applies bundled migrations. With
`external`, the schema must already exist. See
[database initialization](configuration.md#schema-migration-mode).

Both drivers support one service instance per database. The capabilities
endpoint reports `multiInstance: false` and omits connection details and database
topology. The [roadmap](development-roadmap.md) covers shared deployments.

## Deliberate scope

The UI is embedded static management pages with no frontend build requirement.
See [Access](access.md) for standalone and trusted-operator modes.

Scene settings live in `scene`; Policy metadata lives in `policy`.
Both editable Drafts and published content live in `policy_revision`. `internal/domain/spec` owns document validation,
canonical JSON and the digest. Drafts may be saved before validation; publishing
validates and freezes a Revision. Activation is a separate compare-and-swap update.
Draft edits update the same Revision row with last-write-wins semantics.
See [ADR 0002](adr/0002-persistence-model.md) for keys, constraints and initialization.

`internal/application/spec.Service` validates and canonicalizes documents and
prepares the request identity for Scene initialization and Revision publication.
HTTP handlers call this service. The storage port accepts prepared commands and
retains project/Scene/Policy lock ordering, exact reviewed-Draft comparisons,
idempotent replay checks and atomic audit writes. Validation no longer requires
holding database write locks. Publication timestamps are still sampled after
the required persistence locks through a deferred application clock.

The runtime API freezes the selected Spec and `changeSet` when it creates a Run.
Each Run has its own Submission credential. See [Runs and submissions](runs.md).

## Build choices

The public module path is `github.com/alibaba/open-guardrail`, matching the
[canonical source repository](https://github.com/alibaba/open-guardrail).

The release matrix currently includes Linux/macOS amd64/arm64. Both commands build
with CGO disabled. PostgreSQL 17 is the shared-backend integration-test baseline.
Docker is an optional packaging tool; extracted binaries run directly on the host.

The code uses Go 1.27.5, `/livez` for process liveness and minimal `/readyz` for
dependency readiness.
Anonymous version/capability discovery excludes commit hashes and dependency
details.

## Request execution budget

HTTP handlers receive a 10-second context deadline, within the server's
15-second socket read/write timeouts. Repository calls pass that context to
`database/sql`, bounding connection-pool and row-lock waits. An earlier client
cancellation/deadline is preserved. Cancellation is cooperative: a handler does
not run in a detached goroutine, and writes retain their existing atomic
transaction and idempotent retry behavior. Storage cancellation maps to the
existing unavailable response; callers should retry writes with the same key
when the outcome is uncertain.

## Continuous integration

The repository workflow runs the shared test suite against disposable PostgreSQL,
alongside SQLite, and checks the frontend, Python integrations,
generated API client, dependency inventory and release archives. In a source
checkout, the workflow is `.github/workflows/ci.yaml`. Native archives contain
the [development guide](development.md) and [release verification](releases.md)
but do not include source-only CI configuration.
Deployment-specific runner setup belongs in the integrating platform, outside
the public source distribution.
