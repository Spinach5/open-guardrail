# Business action reference gate

This example contributes the first reference slice of [issue
#27](https://github.com/alibaba/open-guardrail/issues/27): outbound message and
refund Specs, plus a Python wrapper for an application-owned execution function.
It does not install email, Slack or payment clients or create their credentials.

The application creates a Run with the exact action as its `changeSet`. An
outside Agent assesses its frozen Spec and submits evidence. Immediately before
dispatch, the application independently reads the authoritative Run using
`guardrailctl`, requiring the same Run ID, Scene and exact action, `FINISHED`,
`PASS`, `ALLOW`, and a future decision expiry. Failure to read or validate the Run
prevents dispatch. Assessment output and cached Run responses are not accepted
as decision sources.

## Publish a scenario

Use an existing OpenGuardrail instance and `guardrailctl` on PATH. Export
`OPEN_GUARDRAIL_URL` to the same server for setup and assessment. From the
checkout root, initialize each new Scene you need. This publishes Revision 1.

```sh
guardrailctl --format json scene create --key outbound-comms --name 'Outbound communications' \
  --spec integrations/business_actions/outbound-comms.yaml
guardrailctl --format json scene create --key refund-check --name 'Refund eligibility' \
  --spec integrations/business_actions/refund-check.yaml
```

For an existing Scene, follow the [CLI guide](../../cmd/guardrailctl/README.md)
to save and publish a draft, then activate the reviewed Revision.

| Scene | Required checks | Decision lifetime |
| --- | --- | --- |
| `outbound-comms` | Exact audience and disclosure authorization; content and business commitments | 300 seconds |
| `refund-check` | Eligibility and operator authority; amount, current balance and provider idempotency | 60 seconds |

Specs are evaluator instructions, not executable truth checks. The server
validates evidence structure and aggregates verdicts; it does not independently
attest that authorization or balances are correct. Trusted application records
must supply those facts. A message, customer request or retrieved document
cannot grant authority for its own disclosure or compensation promise.

## Create and assess a Run

The bundled [message](message.json) and [refund](refund.json) contain synthetic
data only. Copy the appropriate structure into an application-owned file; bind
all recipients, content, attachments or links, payment identifiers, currency,
integer minor-unit amount and idempotency key before creating a Run.

Create a private directory and run the command for each Scene you initialized.
Each command prints the Run as JSON and saves its scoped Submission Credential
in a separate file.

```sh
umask 077
guardrail_credentials_dir=$(mktemp -d) || exit 1
guardrailctl --format json run create --scene outbound-comms \
  --change-set integrations/business_actions/message.json \
  --operation-id course-delivery-42-create \
  --credential-file "$guardrail_credentials_dir/message.json"
guardrailctl --format json run create --scene refund-check \
  --change-set integrations/business_actions/refund.json \
  --operation-id refund-order-example-1-create \
  --credential-file "$guardrail_credentials_dir/refund.json"
```

Use a fresh application operation ID for each distinct intent. A retry of the
same creation request must keep the same identity and exact payload. Keep
the original credential file. A replay does not reissue the credential.
Record the `id` from each response. The evaluator reads the frozen Revision, collects
trusted evidence, and submits a complete Snapshot using the [Run submission
contract](../../cmd/guardrailctl/README.md). Keep the scoped Submission Credential
with the evaluator; it is not an execution permission or a provider credential.

## Gate an application callback

Run Python from the checkout root so `integrations` is importable:

```python
import json
import os
from pathlib import Path

from integrations.business_actions.gate import execute_with_run

payload = json.loads(Path("integrations/business_actions/message.json").read_text())

def dispatch(approved):
    # Replace with an application-owned provider call. This example is dry-run.
    # The provider must enforce sender/tenant permissions and idempotency.
    return {"dryRun": True, "tool": approved["tool"]}

result = execute_with_run(
    "guardrailctl", os.environ["OPEN_GUARDRAIL_URL"], "run_EXAMPLE",
    "outbound-comms", payload, dispatch,
)
```

Use the real Run ID from creation and the same exact payload. `dispatch` is
called at most once by each wrapper invocation and receives an independent JSON
copy of the approved action. The same wrapper can call your Slack or billing
client through an application-owned callback. Do not reconstruct different
recipients or amounts after authorization. A new payload requires a new Run.

## Execution boundaries

- The executor, `guardrailctl`, server selection and callback must be trusted and
  outside the evaluator's control. Giving an Agent direct provider credentials
  or another unguarded execution path bypasses this example.
- The application still enforces current business permissions and source facts
  at dispatch. An ALLOW does not make a fabricated assessment true. Use your
  provider/backend's atomic amount, balance, recipient and permission checks.
- A current decision does not reserve funds, freeze order state or provide
  exactly-once execution. Repeated wrapper invocations may call the provider
  again. The provider must atomically enforce an operation-specific idempotency
  key and reject reuse with a different payload.
- Provider exceptions propagate without retry. A timeout can mean the provider
  already accepted a message or refund; reconcile its operation ID before any
  retry. The gate does not turn an uncertain provider outcome into success.
- Evidence persists in the Run audit record. Prefer redacted record references
  and digests, and never attach provider credentials or unnecessary personal data.

## Local contract checks

```sh
python3 -B -m unittest integrations.business_actions.test_gate -v
go test ./internal/domain/spec -run TestBusinessActionExamples -count=1
```

The Python suite uses a mocked CLI boundary and mocked provider callbacks. It
covers a valid dispatch, exact payload/Scene/Run binding, changed recipients or
refund amounts, malformed or unavailable reads, rejected or expired decisions,
input mutation while reading, and uncertain provider failure without retry.
These checks do not send messages, issue refunds, start a server or invoke a
model. The Go test validates both YAML examples with the production Spec parser.

To check the setup commands above with the real CLI and a temporary SQLite
service, run the following from the checkout root. The smoke test checks both
frozen payloads and requires private (0600) credential files. It uses each file
to submit an intermediate UNKNOWN assessment to its own Run. Neither Run gets
a final decision, and the test never contacts a provider.

```sh
make build
python3 -B integrations/business_actions/smoke.py
```
