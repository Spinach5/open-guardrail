# Scenes, Policies & Resource Bindings

Use `-f json` when chaining commands or parsing fields programmatically.

## 1. Scene Management

```sh
# List all Scenes in the active project
guardrailctl scene list -f json

# Inspect a single Scene (default Policy, creator/updater metadata)
guardrailctl scene get <sceneKey> -f json

# Atomically initialize a Scene, default Policy, and Revision 1
guardrailctl scene create \
  --key <sceneKey> \
  --name "<Display Name>" \
  --spec ./spec.yaml \
  --operation-id <stable-op-id> \
  -f json
```

**Rules & Boundaries**:
- `sceneKey` must match `^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`. The Spec YAML file size limit is 256 KiB.
- Managed deployments may restrict self-service Scene creation; preserve permission errors instead of attempting workarounds.
- Soft-deleted `sceneKey` values remain permanently reserved and cannot be re-initialized. Historical Run snapshots remain readable, while new submissions are blocked.
- On uncertain timeout/transport errors for `scene create`, read back via `guardrailctl scene get <sceneKey> -f json` before retrying with the same `--operation-id`.

## 2. Policy Inspection & Authorization Inheritance

```sh
# List Policies under a Scene
guardrailctl policy list --scene <sceneKey> -f json

# Inspect one Policy (including activeRevisionId and direct maintainers)
guardrailctl policy get <policyId> -f json
```

- Resource administration inherits down the chain: `platform -> workspace -> project -> scene -> policy`.
- `maintainers` lists only direct Policy administrators (must remain nonempty). Saving drafts, publishing Revisions, and activating Revisions require Policy or ancestor administration.

## 3. Exact Resource Bindings

Resource Bindings map an exact `(kind, resourceId)` pair within a Scene to a Policy (tracking its active Revision by default, or pinning a specific published Revision).

```sh
# Page through bindings (limit: 1-100; pass previous next cursor to --after)
guardrailctl binding list --scene <sceneKey> --limit 20 -f json

# Idempotently create or replace a binding (omit --revision-id to track active Revision)
guardrailctl binding set \
  --scene <sceneKey> \
  --kind <resourceKind> \
  --resource-id <exactResourceId> \
  --policy-id <policyId> \
  [--revision-id <publishedRevisionId>] \
  -f json

# Remove a binding (idempotent; succeeds even when absent)
guardrailctl binding delete \
  --scene <sceneKey> \
  --kind <resourceKind> \
  --resource-id <exactResourceId>
```

**Pre-Write Verification**:
- Changing a binding immediately alters which Policy guards future Runs for that resource. Confirm external resource ownership, `sceneKey`, `kind`, `resourceId`, and `policyId` before writing.
- If a single Run references multiple bound resources that resolve to conflicting Policies/Revisions, Run creation fails closed. Verify multi-resource consistency before modifying or deleting bindings.
- Read back via `guardrailctl binding list --scene <sceneKey> -f json` after mutation.
