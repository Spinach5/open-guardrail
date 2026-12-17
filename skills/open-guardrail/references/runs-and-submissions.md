# Runs & Evidence Submissions

## 1. Create a Run & Protect the Submission Credential

```sh
# 1. Create a private 0700 directory outside the Git repository
umask 077
cred_dir=$(mktemp -d)

# 2. Idempotently create a Run (credential is written to a new 0600 file and never printed)
guardrailctl run create \
  --scene <sceneKey> \
  --change-set ./change-set.json \
  --credential-file "$cred_dir/run-cred.json" \
  --operation-id <stable-create-op-id> \
  [--business-id "<exact-business-id>"] \
  [--resources ./binding-candidates.json] \
  [--references ./references.json] \
  -f json
```

**Key Constraints**:
- **Private credential file**: `--credential-file` must point to a **new** file path (`O_EXCL`, mode `0600`) outside the repository checkout. Never print, log, commit, or echo the token inside the file.
- **New assessment**: Save an explicit, fresh `--operation-id`, use a new private credential path and retain the returned Run ID. Omitting the flag generates a fresh key on every invocation.
- **`--business-id`** groups assessments for lookup (1–128 UTF-8 bytes, exact match, no surrounding whitespace or ASCII controls). It is optional and can match multiple Runs. Never select a decision by list position.
- **`--resources` vs `--references`**: `--resources` (1–100 distinct `(kind, id)` items) drives Policy Binding selection; `--references` (up to 100 items) attaches external audit identifiers without affecting Policy selection.

### Recover a creation with an uncertain outcome

1. If only output was lost, preserve the private credential file. Read just its `server` and `runId` locally. Never display the token. Reusing an existing `--credential-file` path exits 2 before the creation POST.
2. If the Run ID is unavailable, use the same server, project, operation ID and request content with an unused credential path. Stop if the key or original request cannot be recovered. If creation never took effect, this creates the Run and saves its credential. A server replay exits 5 with the original Run ID and no new credential. A conflict also exits 5. On `IDEMPOTENCY_CONFLICT`, stop and reconcile the input.
3. With the exact ID, run `guardrailctl run get <runId> -f json` and verify the target, input and status. Retain the matching credential. If it is lost, seek authorized replacement only for an OPEN Run. Never start another assessment to recover a credential.
<!-- public-only:start -->
   Use `guardrailctl run credential rotate` as shown below with a new private path. Rotation revokes the old credential.
<!-- public-only:end -->

## 2. Inspect, List & Wait on Runs

```sh
# Read the current Run (includes changeSet, changeSetDigest, status, result, decision, deadlineAt, decisionExpiresAt)
guardrailctl run get <runId> -f json

# Read frozen Policy Revision YAML and digest for a Run
guardrailctl run revision get <runId> -f json

# List lightweight Run summaries (includes changeSetDigest; omits large changeSet; pass opaque nextCursor via --cursor)
guardrailctl run list --scene <sceneKey> --status OPEN --limit 20 -f json
guardrailctl run list --scene <sceneKey> --business-id "<exact-business-id>" -f json
guardrailctl run list --reference-kind release --reference-id <releaseId> -f json

# List and inspect persisted Submissions and Snapshot evidence
guardrailctl run submission list <runId> -f json
guardrailctl run submission get <runId> <submissionId> -f json

# Wait until Run reaches FINISHED or EXPIRED (default waits until Run deadline)
guardrailctl run wait <runId> --interval 5s -f json
```

<!-- public-only:start -->
```sh
# Export structured diagnostic report (guardrailctl only)
guardrailctl run report export <runId> --output "$cred_dir/run-report.json"

# Rotate lost credential while Run is still OPEN (guardrailctl only; revokes old credential, does not extend deadline)
guardrailctl run credential rotate <runId> \
  --output "$cred_dir/replacement-cred.json" \
  --operation-id <stable-rotate-op-id>
```
<!-- public-only:end -->

**Fail-Closed Decision Check**:
- `run wait` exiting `0` only confirms `status == "FINISHED"` (an `EXPIRED` Run exits nonzero).
- Fetch the exact Run ID saved for this attempt. Before execution verify all of: `status == "FINISHED"`, `result == "PASS"`, `decision == "ALLOW"`, matching `sceneKey`/`businessId`/`changeSetDigest`, and current time `< decisionExpiresAt`.

## 3. Submit a Complete Evidence Snapshot

```sh
guardrailctl run submission create <runId> \
  --credential-file "$cred_dir/run-cred.json" \
  --file ./submission.json \
  --operation-id <stable-submit-op-id> \
  -f json
```

**`submission.json` Schema**:
```json
{
  "baseSubmissionNo": 0,
  "finishRun": true,
  "verdict": "PASS",
  "summary": "All required pre-release checks passed with verified evidence",
  "checks": [
    {
      "checkId": "baseline-compatibility",
      "verdict": "PASS",
      "summary": "Target version matches approved baseline with no conflicts",
      "evidence": [
        {
          "requirementId": "baseline-evidence",
          "observedAt": "2026-12-10T12:00:00Z",
          "querySummary": "Queried dependency inventory and approved baseline registry",
          "resultSummary": "Target version is approved; zero conflicting dependencies",
          "reference": "https://guardrail.example.com/audit/123"
        }
      ]
    }
  ]
}
```

**Mandatory Submission Rules**:
1. **Complete Snapshot**: Every submission (both intermediate `finishRun: false` and final `finishRun: true`) must include **all** `checks[].id` defined in the Run's frozen Spec.
2. **CAS baseline**: `baseSubmissionNo` must equal the Run's current `latestSubmissionNo`. Re-read `run get` before any follow-up submission.
3. **Verdict aggregation**: Any `BLOCKED` check requires top-level `BLOCKED`; else any `UNKNOWN` requires `UNKNOWN`; only all `PASS` allows `PASS`.
4. **Field & size limits**:
   - `observedAt`: RFC3339 timestamp with timezone; optional `reference`: absolute URI (<= 2048 chars).
   - Top-level and Check `summary` <= 8192 UTF-16 code units; `querySummary` and `resultSummary` must be non-whitespace and <= 4096 UTF-16 code units.
   - Single Evidence entry <= 16 KiB serialized JSON; total request body <= 1 MiB. Never include secrets or tokens in evidence (rejected by the server).
5. **Uncertain submission recovery**: On timeout or transport error, run `run get <runId>` and `run submission list <runId>` first; retry with the exact same `--operation-id` only if the submission was not accepted.
