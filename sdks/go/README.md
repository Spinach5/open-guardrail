# OpenGuardrail Go SDK

A general-purpose client for the existing OpenGuardrail `v1alpha1` HTTP API.
External gateways and authorization proxies are integration consumers; their
authorization and user-interface protocols are outside the SDK.

## Install and contract

```sh
go get github.com/alibaba/open-guardrail/sdks/go@<sdk-version>
```

This independent Go 1.22 module has no third-party runtime dependencies.
Publish it with `sdks/go/vX.Y.Z` tags, independently of server/CLI releases.
No SDK release tag is created by this change.

Import models from `github.com/alibaba/open-guardrail/sdks/go/openapi`.
They are generated from the canonical [OpenAPI](../../api/openapi/openapi.yaml),
without importing server storage, adapters, CLI or its toolchain. Regenerate from
repository root with `make generate`; `make check-generated` checks both models.

## Assess and check a Run

For gateways that need the service to choose/reuse the current assessment,
use `Client.CheckAction`. Its binding-based enablement, business-round identity,
fresh ChangeSet observation, outcomes and credential recovery are documented in
[action checks](../../docs/action-checks.md). `CheckRun` below remains the strict
execution-time read for integrations that own their assessment rounds.

After verifying the caller's base authorization, route the result immediately
before execution. The application supplies the handlers and the current inputs.

```go
result, err := client.CheckAction(ctx, guardrail.CheckActionRequest{
    SceneKey: scene, BusinessID: operationID, Resources: resources, ChangeSet: changes,
}, nil)
if err != nil {
    return err
}
switch {
case result.IsNotEnabled():
    return proceedUnderBaseAuthorization()
case result.NeedsEvidence():
    if result.HasCredential() {
        return collectAndSubmitEvidence(result)
    }
    return resumePendingRun(result.Run.Id)
case result.IsDenied():
    return reportDenial(result)
case result.IsAllowed():
    return execute()
default:
    return fmt.Errorf("no valid action decision")
}
```

Keep clocks synchronized. Both response validation and `IsAllowed` require
expiry strictly after the current local Unix second. A decision can expire
between these checks. Check again with fresh inputs after a delay.

`CheckAction` ignores `RequestOptions.IdempotencyKey`. With `WithMaxRetries(n)`,
transport failures and HTTP 429/502/503/504 can trigger up to n fresh checks.
If the first response was lost, the next check may reuse the Run without
returning its credential. Resume the pending assessment and recheck after
submission. Never treat pending evidence as permission to execute.

The following is an integration outline; the application supplies `ctx`, input,
persisted operation IDs, actual evidence for every frozen Check, and error handling.

```go
import (
    guardrail "github.com/alibaba/open-guardrail/sdks/go"
    "github.com/alibaba/open-guardrail/sdks/go/openapi"
)

client, err := guardrail.NewClient("https://guardrail.example.com",
    guardrail.WithWorkspace("workspace-1"),
    guardrail.WithProject("project-1"),
)
if err != nil { return err }
handle, err := client.StartRun(ctx, "deploy", changeSet, &guardrail.StartRunOptions{
    RequestOptions: &guardrail.RequestOptions{IdempotencyKey: operationID},
})
if err != nil { return err }
if !handle.HasCredential() {
    // Replay does not reissue the original token. Recover a saved token,
    // or explicitly rotate it while the Run remains OPEN.
    return handleWithoutCredential(handle.ID(), handle.Replayed)
}
// Read handle.GetPolicyRevision(ctx), then collect all required evidence.
_, err = handle.SubmitFinal(ctx, openapi.PASS, summary, checks,
    &guardrail.RequestOptions{IdempotencyKey: submissionOperationID})
if err != nil { return err }
if err := handle.CheckAllowed(ctx); err != nil { return err }
```

`CheckAllowed` performs a fresh server read, requires matching frozen inputs and
an unexpired FINISHED/PASS/ALLOW decision. The resource platform still enforces
current permissions, business version/batch, and execution idempotency.
An independent executor can call `client.CheckRun(ctx, RunExpectation{...})`
using its trusted stored Run ID, Scene, ChangeSet digest and Spec digest.
Do not derive these expected inputs from evaluator-supplied output.

`EnsureAllowed` validates a supplied/cached snapshot and expiry; it performs no
server read. `GetRunReview` reads the Run, frozen Revision and final accepted
evidence for review interfaces. Neither method executes an action or creates an
execution claim.

## Credentials, retries and recovery

- `StartRun` exposes `Replayed` and `HasCredential()`. Replays do not reissue a
  token. `AttachRun(ctx, runID, savedToken)` restores a handle without rotation.
- Credential rotation is explicit, invalidates the old token, and requires an
  OPEN Run. The SDK never implicitly rotates, persists or logs credentials.
- Calls have no automatic retries by default. `WithMaxRetries(n)` opts into
  transport/transient-status retries for safe/idempotent operations, preserving
  the body and Idempotency-Key within one call. Context/timeout bounds the whole
  call, including backoff; `Retry-After` seconds and HTTP dates are supported.
- Persist stable operation keys for recovery across calls/process restarts.
  Auto-generated keys are stable only within one call. Keys apply only to
  endpoints declaring Idempotency-Key; `PutBinding` ignores that option and uses
  its documented If-None-Match behavior.
- `RequestError` preserves the underlying error, operation key and uncertain-write
  indication. `APIError` preserves HTTP status, server code, TraceID and operation
  key. Read back before retrying uncertain writes.
- `FinalizationError` carries the accepted final Submission if only the subsequent
  Run read failed. Retry `Refresh`/`GetRun`, rather than submitting again.
- `Client` is concurrent-safe; configure editors/transports that are also safe.
  `RunHandle` requires serialized access, including Refresh, submissions and rotation.

## Transport and authentication

Use `WithHTTPClient` for TLS/proxy/transport configuration and `WithRequestEditor`
for caller authentication derived from verified request context. The SDK copies
the supplied HTTP client and shares its connection pool. Redirects are disabled;
response bodies are bounded (default 4 MiB). Bearer credentials require HTTPS,
except for literal loopback addresses.

Editors must not change the target, body or protocol-controlled headers. Custom
headers cannot replace a Run's submission token or frozen Idempotency-Key.
Gateway authentication does not replace the Run credential for SubmitSnapshot.
Set gateway credentials only if `req.Header.Get("Authorization") == ""` in the
editor. Overwriting the submission token fails locally before transmission.
A positive `WithTimeout` overrides the copied client's timeout in either option order.
The default server has no management Bearer login; `WithBearerToken` requires a
compatible upstream authentication adapter. X-Operator alone verifies no identity.

Resource APIs support workspace/project scoping. Meta/health/workspace listing
remain unscoped. WithProject alone selects the default workspace explicitly.
Audit reads currently support only the default workspace/project; unsupported
scopes fail locally instead of reading another project's audit events.

## Checks

```sh
# From repository root; includes the independent module.
make test-go-sdk

# From this directory, against an explicitly provisioned disposable server:
OPEN_GUARDRAIL_TEST_URL=http://127.0.0.1:8080 go test -race ./...
```

Live tests create Scenes, Policies, bindings and Runs. They run only when
OPEN_GUARDRAIL_TEST_URL is provided. CI also checks the standalone module with
Go 1.22 and the server's Go version.
