# GuardrailSpec Authoring & Publication

This reference covers platform-managed `GuardrailSpec` lifecycle (`Draft -> Publish -> Activate`).

## 1. Strict `guardrail.open/v1alpha1` YAML Contract

The server enforces strict YAML and semantic validation. Unknown fields, duplicate keys, YAML anchors/aliases, custom tags, and implicit scalar coercions are rejected.

```yaml
apiVersion: guardrail.open/v1alpha1
kind: GuardrailSpec
metadata:
  name: release-precheck
spec:
  description: Pre-release semantic readiness check
  instructions: >-
    Inspect the frozen ChangeSet using read-only observation sources and submit
    verifiable evidence for every check. Report UNKNOWN if evidence is unavailable;
    never fabricate PASS.
  validForSeconds: 1800
  checks:
    - id: baseline-compatibility
      displayName: Baseline and dependency compatibility
      description: Verify target version compatibility with current dependencies
      instructions: >-
        Read the target version and application identity from the frozen ChangeSet,
        then verify against read-only baseline metadata.
      criteria:
        pass: Target version is on an approved baseline with no known conflicts
        block: Target version hits a forbidden baseline or known dependency conflict
        unknown: Baseline metadata or dependency inventory cannot be retrieved
      evidenceRequirements:
        - id: baseline-evidence
          description: Record queried application, versions, source, and comparison summary
          appliesToVerdicts: [PASS, BLOCKED, UNKNOWN]
```

**Pre-Submission Checklist (Common Rejection Causes)**:
1. **Identifier syntax**: `metadata.name`, `spec.checks[].id`, and `spec.checks[].evidenceRequirements[].id` must match `^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$` (**lowercase letters, digits, and hyphens only — no underscores, no uppercase**), length 1–128.
2. **Required `instructions`**: `spec.checks[].instructions` is **required** on every Check. Checks count: 1–20; evidence requirements per Check: 1–20; IDs must be unique within their scope.
3. **`validForSeconds` vs Run TTL**: `spec.validForSeconds` is an unquoted positive integer (`1`–`9007199254740991`, default `3600`) controlling terminal Decision validity. **Run timeout (`runTtlSeconds`) is not part of Spec YAML** and will be rejected as an unknown field.
4. **Size limits**: `displayName` <= 128 chars, `description` <= 1024 chars, `criteria.*` <= 2048 chars, `instructions` <= 8000 chars; use one YAML document with <= 4096 nodes and max nesting depth 16. Check the byte limit in the matching service version’s Scenes and Specs guide before submitting large documents. `appliesToVerdicts` must be a nonempty unique subset of `[PASS, BLOCKED, UNKNOWN]`.

## 2. Draft -> Publish -> Activate Workflow

Created Runs freeze their selected Revision and `specDigest` at creation time. Later draft edits or new publications never mutate active or historical Runs.

```sh
# 1. Inspect current Policy and Draft (returns not-found if no Draft exists)
guardrailctl policy get <policyId> -f json
guardrailctl policy draft get <policyId> -f json

# 2. Save and validate Draft (at most one Draft per Policy)
guardrailctl policy draft save <policyId> --spec ./spec.yaml -f json

# 3. Publish immutable Revision (pass stable --operation-id; omit --spec to publish stored Draft)
guardrailctl policy draft publish <policyId> \
  --spec ./spec.yaml \
  --operation-id <stable-publish-op-id> \
  -f json

# 4. Inspect immutable Revisions
guardrailctl policy revision list <policyId> -f json
guardrailctl policy revision get <revisionId> -f json

# 5. Activate published Revision (pass --expected-active for optimistic lock CAS)
guardrailctl policy revision activate <policyId> <revisionId> \
  --expected-active <currentActiveRevisionId> \
  -f json
```

## 3. Failure & Read-Back Discipline

- If `policy draft publish` fails with an uncertain transport/timeout error, inspect `guardrailctl policy revision list <policyId> -f json` first; retry with the same `--operation-id` only if the Revision was not created.
- If `policy revision activate` conflicts, read `guardrailctl policy get <policyId> -f json` to inspect the current `activeRevisionId` and confirm with the user before overwriting.
- When the user asks only for a draft or YAML preview, do not execute `draft save`, `draft publish`, or `activate`.
