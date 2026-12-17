# Kubernetes Deployment scale-down

An operator approves reducing a Deployment from five replicas to three. While
the decision is valid, another controller raises the desired count to eight.
The original approval must not authorize a reduction from eight to three.

This reference integration for [issue #26](https://github.com/alibaba/open-guardrail/issues/26)
covers one Deployment per Run. It includes a [GuardrailSpec](k8s-ops-guard.yaml),
a [sample changeSet](scale-down.json) and a [Python execution gate](gate.py).

## Try it without a cluster

From a source checkout with the [development tools](../../docs/development.md),
run these commands at the repository root.

```sh
make build
python3 -B -m integrations.k8s_ops.demo
```

The [demo](demo.py) starts a temporary loopback SQLite service, creates the
Scene and Run with `guardrailctl`, and submits synthetic evidence. It prints
a simulated scale request for the approved 5 → 3 change. It then changes the
simulated state to eight replicas and shows the refusal. No Kubernetes client,
cluster, model or provider credentials are needed. The service and its data
are removed on exit.

## What to verify

The trusted application captures the cluster identity, namespace, Deployment
name, UID, resource version, current desired replica count and proposed count.
Freeze all seven fields in the Run's `changeSet`. A change of UID means that
a same-named Deployment was replaced. Treat `resourceVersion` as an opaque
string. Use `spec.replicas` for the desired count and collect available
replicas separately as evidence.

An independent evaluator reads the frozen Revision and submits a complete
[assessment](../../cmd/guardrailctl/README.md#runs-and-submissions) with the
Run's scoped Submission Credential. Both checks require evidence for `PASS`,
`BLOCKED` and `UNKNOWN`.

| Check | Evidence | Decision example |
| --- | --- | --- |
| Replica capacity | `capacity-snapshot` | Block an active rollout or autoscaler, or insufficient capacity after scaling. Missing or stale load data yields `UNKNOWN`. |
| Change authorization | `change-record` | Check the operator, exact transition, approval window and freezes. A verified freeze blocks the change. |

The server validates evidence structure and computes the decision. The
application owns the trustworthiness of the observations and approvals.
Keep credentials and sensitive records out of the Run.

## Integrate the gate

Call `scale_down_with_run(cli, server, run_id, change_set, read_scale, scale)`
from the trusted executor. It reads the authoritative Run using
`guardrailctl --format json run get`. Only an exact match for the Run ID,
Scene and changeSet with `FINISHED`, `PASS`, `ALLOW` and an unexpired decision
can proceed. This Spec gives decisions a 60-second lifetime.

- `read_scale(cluster, namespace, name)` reads the live target and returns
  the fields in [scale-down.json](scale-down.json) except `targetReplicas`.
  Resolve cluster identity through trusted configuration. The example's
  simulated read is for the demo only.
- `scale(approved)` receives an independent copy of the approved change.
  The gate checks expiry again after the read. To handle a concurrent change
  between read and write, enforce the original replica count and resource
  version on the write itself. For [kubectl scale](https://kubernetes.io/docs/reference/kubectl/generated/kubectl_scale/#synopsis),
  use `--current-replicas` and `--resource-version` together. Keep target
  selection and credentials under the executor's control.
- Recheck conditions that can change independently of the Deployment, such
  as operator permissions, a freeze or autoscaler ownership. Use a new
  assessment for a changed target. A denied gate raises `GateDenied`.
  Callback failures propagate without retry. Reconcile an uncertain write
  with the cluster before attempting another change.

## Tests

```sh
python3 -B -m unittest integrations.k8s_ops.test_gate -v
go test ./internal/domain/spec -run TestK8sOpsGuardExample -count=1
```

The Python tests simulate the CLI and Kubernetes callbacks. The Go test
loads the example with the production Spec validator.
