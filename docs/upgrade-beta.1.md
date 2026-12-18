# Moving to v0.1.0-beta.1

[中文](i18n/upgrade-beta.1.zh-CN.md) · [Release notes](releases/v0.1.0-beta.1.md)

Beta.1 supersedes the unpublished alpha.2 candidate listed in the
[development changelog](release-notes.md). Use the [versioned notes](releases/v0.1.0-beta.1.md)
for the beta.1 download and installation command. For an existing alpha.1 download,
follow the [alpha.1 guide](https://github.com/alibaba/open-guardrail/blob/v0.1.0-alpha.1/docs/releases/v0.1.0-alpha.1.md#first-experience). Keep binaries, plugins and documentation together.

## Before switching

1. Stop writes. Back up the database, configuration, credentials and previous
   bundle together. Test restoring that backup in isolation. Start the candidate
   with a **new** SQLite or PostgreSQL database. There is no supported in-place
   conversion from historical development schemas.
2. Keep the listener on loopback. The console and management API now accept
   direct access. Protect shared deployments with access controls before exposing
   them. Keep the per-Run submission credential outside the repository.
3. For compatible databases, `auto` applies bundled migrations at startup.
   In `external` mode the operator applies the schema before switching.
   Migration 00018 replaces business ID uniqueness with a history index.
   Readiness alone cannot confirm the external schema. See [configuration](configuration.md#schema-migration-mode).
4. To roll back, stop new writes and restore the old bundle, configuration and
   matching database backup together. Reconcile newer assessments separately.
   Recreating the unique index can fail after multiple Runs share an ID.

## Update callers

| Previous usage | Candidate usage |
| --- | --- |
| `scene apply` | `scene create` for a new Scene. For updates use `policy draft save`, `policy draft publish`, then `policy revision activate`. |
| `binding put`, `run submit`, `run report` | `binding set`, `run submission create`, `run report export` |
| `--submission-credential-file`, `--submission` | `--credential-file`, `--file` |
| Implicit JSON output | Pass `--format json` explicitly. |

### Recover a Run after a timeout or lost output

Save an explicit `--operation-id` before creation. Omitting it generates a new
key per invocation. Only use a new key for a new assessment.

1. If you have the Run ID, use `guardrailctl run get <runId> -f json`. If only
   the CLI output was lost, check the original private file's `server` and
   `runId` locally without displaying its token. Preserve that file. Reusing an
   existing `--credential-file` path exits **2** before the creation POST.
2. If you have no Run ID, retry against the same project and server with the
   original operation ID, identical input and an **unused** credential path.
   If the first request never took effect, creation succeeds and saves a credential.
   A server replay exits **5** with the original Run ID and no new credential.
   Changed input can also exit **5** with `IDEMPOTENCY_CONFLICT`. Stop and
   reconcile the original request on conflict or if the original key is unknown.
3. Read back the exact Run and check its input and status. Keep a matching
   credential if available. Only for an OPEN Run with a lost credential, use
   `guardrailctl run credential rotate <runId> --output <new-private-path>`.
   Rotation invalidates the old credential.

A business ID may be absent or shared. Use it for history only:

```sh
guardrailctl run list --scene release-check --business-id release-42 --format json
```

Use the saved Run ID for execution. Never select the first row by business ID.
Check the exact target and change set, final verdict, ALLOW and expiry immediately
before execution. Completion alone is insufficient. See the [CLI guide](../cmd/guardrailctl/README.md).

## Try a verified native archive

Follow [release verification](releases.md#verify-release-provenance) with version
`0.1.0-beta.1` and the tag's full commit. From a fresh extraction directory or, after installing this version with the installer, from `~/.local/share/open-guardrail/current`:

```sh
export PATH="$PWD:$PATH"
guardrailctl --client-version
for plugin in hook pack mcp; do guardrailctl "$plugin" --client-version; done
guardrailctl pack search --channel mcp
python3 -B examples/agent-demo/smoke.py
python3 -B examples/business-id/smoke.py --binaries .
```

All four versions should match. The optional smoke tests require Python 3.9+. The second verifies replay, conflict and history using an isolated service.
For a temporary project, run `guardrailctl pack install artifact-promotion --dry-run`
from a disposable Git checkout and inspect the proposed changes before installing.
To try the CLI Skill, copy the entire `skills/open-guardrail` directory including
`references/` into a supported host's skills directory. Reload the host with the
verified CLI on PATH. Ask “Use open-guardrail to show how to list Runs for
release-42 in release-check without making changes.” Compare the command above.

## Release checklist

- [ ] Confirm the exact main commit passed CI and includes these versioned notes.
- [ ] Verify native builds, checksums, provenance and installation on Linux and
      macOS for amd64 and arm64. Repeat cold starts on a second Mac.
- [ ] Recheck downloaded draft assets without source or Go. Verify plugin discovery,
      denial, corrected retry and removal in disposable projects.
- [ ] Run the [first-batch demo](../examples/agent-demo/README.md) with healthy,
      inconsistent and unavailable observations. Expect PASS/ALLOW, BLOCKED/DENY
      and UNKNOWN/DENY respectively. Reopen each report after shutdown.
- [ ] Check the published downloads before updating the website and README.
