# Action checks for gateways

`POST /runtime/v1alpha1/actions:check` selects the current business-risk
assessment. The gateway performs base authorization on every request and maps a trusted
route to a Scene. The resource platform validates the current version/batch and
executes the eventual action atomically. The SDK has no gateway-specific dependencies.
Runtime Override, new CLI commands and enforcement modes are outside this change.

## Enablement

Scene.defaultPolicyId is the existing nullable fallback policy. PolicyBinding
always requires a nonempty policyId. No separate activation flag or eligibility
SPI exists.

| Configuration | Check result |
| --- | --- |
| Matching complete PolicyBinding group | Enabled; use its policy/revision |
| No matching group, Scene has a default | Enabled; use the default policy |
| No matching group and no default | NOT_ENABLED; do not create a Run |

When configured, bindingCandidates SPI produces ordered candidate groups from the
current enriched ChangeSet; otherwise request resources form one group. Partial
or conflicting bindings, unusable policies, SPI and storage failures are errors,
not NOT_ENABLED. New Run creation rechecks enablement under the Scene lock in the
same transaction as policy selection. A disable committed before that lock
returns NOT_ENABLED without creating a Run or credential. Later configuration
changes do not retroactively revoke a check already in flight.

## Request and SPI

```json
{
  "sceneKey":"deployment",
  "businessId":"release-123",
  "resources":[{"kind":"application","id":"7"}],
  "changeSet":{"applicationId":"7","deployId":"123","targetVersion":"8","batch":2},
  "references":[{"kind":"release","id":"123"}]
}
```

sceneKey and businessId are required. ChangeSet defaults to an empty object;
The gateway or its configured enrichment SPI must supply the complete trusted business
state. Scene identifies the protected route; no separate action/checkpoint field
exists. Resources and references are bounded to 100 entries. Enrichment receives
sceneKey, businessId, resources and changeSet; the additional SPI context fields
remain optional for existing providers.

Every call rereads configuration and current SPI state. Caller Idempotency-Key
does not cache action-check responses or replay an old ALLOW. CSRF, trusted caller
identity and workspace/project URL rules apply. Submission credentials cannot
become management caller identities.

## Single-table generations and cross-operator reuse

Both APIs use guardrail_run and the existing scoped idempotency key.
CreateRun uses the caller's key. CheckAction derives its key after observing the
current ChangeSet. The business ID is a correlation field in both APIs.

The assessment identity is exactly workspace/project, Scene, businessId, the
canonical enriched ChangeSet digest, selected Policy ID and explicit Revision pin. Actor, resource lookup candidates and audit
references are excluded. References are frozen on first creation; retries that
add or change tags reuse the assessment and do not rewrite stored references.
Risk-relevant targets, operator attributes, version and batch must be present in
the trusted ChangeSet. Changing only tags cannot escape an existing DENY.

Changing the selected Policy or adding, changing or removing a Revision pin
selects a separate assessment. If no matching valid Run exists, the caller
receives NEED_EVIDENCE and a new credential. Switching back can reuse an
unexpired Run for the original selection. An unpinned active Revision update
leaves existing Runs frozen. The Scene lock covers policy selection, lookup and creation in one transaction.

The scoped idempotency index finds the maximum fixed-width generation through a
bounded reverse range lookup. Internal keys have the reserved form
`action-check/<fingerprint>/<20-digit-generation>`. Contenders use the same key
and request identity even when audit references differ. The unique constraint
chooses one Run and exactly one credential recipient.

An unexpired OPEN Run returns NEED_EVIDENCE. A matching FINISHED Run is reusable
until decision expiry. Expiry or a changed ChangeSet creates a new generation and
preserves old evidence. Every operator still needs fresh authorization from the gateway.

## Response and credential rules

HTTP 200 responses use Cache-Control no-store, outcome and replayed. OpenAPI names
are ActionCheckResponse and ActionCheckOutcome; the SDK wraps the generated
response in ActionCheckResult.

| outcome | Required result and gateway behavior |
| --- | --- |
| NOT_ENABLED | replayed=false; no Run, evidence or credential; apply explicit routing policy after base authorization |
| NEED_EVIDENCE | OPEN Run, frozen policyRevision and scoped submissionUrl; block execution |
| ALLOW | FINISHED/PASS/ALLOW and unexpired decision; resource platform still verifies current state and idempotency |
| DENY | FINISHED Run and accepted finalSubmission; retain original evidence and block execution |

New NEED_EVIDENCE returns its credential once. Reused OPEN Runs, including another
operator's check, never return plaintext tokens. The gateway securely persists the first
credential before dispatching work; recovery uses the existing explicit flow,
never automatic rotation. Agent submissions use the existing Run submission API.
submissionUrl is a service-relative scoped path resolved against a trusted origin.

OPEN expiry belongs to the service, avoiding client clock skew. ALLOW still uses
EnsureAllowed. Credential expiry must be positive and no later than the Run's
deadline; shorter TTL is accepted. Optional terminal Revision metadata must match
the Run. Terminal responses cannot carry submission credentials/URLs. Unknown or
contradictory outcomes fail closed. The server fetches Revision content for OPEN
and full final evidence for DENY; ALLOW omits the evidence body.

## Go SDK

```go
result, err := client.CheckAction(ctx, guardrail.CheckActionRequest{
    SceneKey: "deployment",
    BusinessID: "release-123",
    Resources: []openapi.ResourceReference{{Kind: "application", Id: "7"}},
    ChangeSet: map[string]any{
        "applicationId": "7", "deployId": "123", "targetVersion": "8", "batch": 2,
    },
}, nil) // explicit *RequestOptions; nil uses defaults
if err != nil { return err }
switch {
case result.NeedsEvidence():
    // Block and dispatch evidence collection; persist the first credential securely.
case result.IsAllowed():
    // Execute through the resource platform's state/idempotency check.
case result.IsDenied():
    // Present accepted evidence; keep execution blocked.
case result.IsNotEnabled():
    // Apply the gateway's explicit policy after base authorization.
}
```

Select the module using the [SDK installation guide](../sdks/go/README.md).
The SDK retries the action-check POST only when enabled with `WithMaxRetries(n)`
for positive n. Transport failures and HTTP 429/502/503/504 can trigger a fresh
check without an Idempotency-Key. If the first response was lost, the service
may reuse the Run without returning its credential. The SDK never rotates
credentials automatically.
