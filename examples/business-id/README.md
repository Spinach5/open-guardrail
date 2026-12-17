# Release-order correlation

Group multiple evaluation attempts under one release order. Administrators
configure a Scene and publish its policy; callers create a Run with a business ID,
submit observations, then find its decision and frozen evidence by Run ID. No release or deployment is executed by this example.

```sh
make build
python3 -B examples/business-id/smoke.py
```

The example starts a real disposable SQLite service and uses `guardrailctl` for
creation, lookup, submission and report export. It verifies exact UTF-8 lookup,
credential preservation, content conflict, Scene isolation, eight concurrent
callers, completed and expired lookup, and report linkage. All state and synthetic
credentials are removed on exit. Database transaction semantics are additionally
covered by shared backend tests in the full quality gate.

Use `--business-id release-42` across all evaluations for one release order.
Keep `--operation-id release-42-attempt-1` and the request unchanged on retry.
Changing content under that key returns `IDEMPOTENCY_CONFLICT`. Use a new
operation ID for the next evaluation. Query history with `run list --scene
SCENE --business-id release-42` and verify the intended Run ID before acting.

Reusing an existing credential path exits 2 before the creation POST. If the
Run ID is unknown, retry the original input and key with an unused path.
Server replay exits 5 with the existing Run ID and no new credential.
Preserve the original file. Only rotate a lost credential for an OPEN
Run. Rotation invalidates the old credential. Business IDs are included in Run
responses and diagnostic reports, so avoid secrets and review reports before sharing.
See the [CLI guide](../../cmd/guardrailctl/README.md#associate-a-release-order-with-a-run).
