# Development roadmap

See [current capabilities and limits](../README.md#current-capabilities-and-limits)
and [reference integrations](../integrations/README.md) for what ships today,
including the [GitHub Actions release gate](../integrations/github-actions/README.md).
The [baseline ADR](adr/0001-product-baseline.md) records the original design.

## Remaining product work

1. **Execution control.** Define and implement Claims, execution attempts,
   ActionResults and manual resolution. Preserve decision validity, idempotency,
   authorization and audit requirements across every transition.
2. **Evaluator identity.** Establish process-external evaluator registration and
   attestation. Keep evidence acceptance and the calling system's verification
   responsibility explicit.
3. **Public composition and providers.** Ship the [first provider](extensions.md#planned-providers)
   with server wiring, a default implementation and a separate-module example.
4. **Shared deployment guarantees.** Prove cross-process concurrency and recovery
   for PostgreSQL before advertising multi-instance operation. Continue to
   document SQLite's single-instance boundary.
5. **Operational completeness.** Extend audit coverage, retention, observability and
   supported import/export interfaces alongside their user guides and CLI paths.
6. **Argo CD.** Implement and validate a sync hook. The existing Argo Rollouts
   example uses an Analysis Job with synthetic observations.

## Conformance for each capability

For each capability, provide matching SQLite and PostgreSQL migrations and
verify the same API, state transitions and errors on both drivers. Changes need evidence for idempotency, concurrent writes, expiry,
credential separation, rollback and required audit records where applicable.
A capability needs supported CLI and documented end-to-end usage alongside its
HTTP contract.

The current preview still advertises `multiInstance: false`. Do not infer a
cross-process guarantee from a successful connection or a single-process test.
Future execution-control work also needs Claim exclusivity and ActionResult
finality checks.

## Production readiness

Production adoption additionally requires backend concurrency and recovery
evidence, SLO/capacity validation, backup and recovery drills, and review of the
deployment's identity, access and evidence-verification boundaries. A migration
from another implementation also needs external behavior-differential tests.
