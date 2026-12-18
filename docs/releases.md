# Release verification

The console, CLI and management API use direct access. Only assessment submission requires a Run credential. See [Access](access.md).

The [beta.1 candidate](upgrade-beta.1.md) includes the native `open-guardrail` server,
`guardrailctl`, its Hook, Pack and MCP executables, the optional `skills/open-guardrail` directory,
configuration and user guides, the OpenAPI document, policy/observation examples,
CD integration recipes and `.agents/skills/open-guardrail-demo`. Archives also retain
the Apache-2.0 LICENSE, project NOTICE and original third-party legal files and their
version/checksum inventory. The service and
CLI require no Go, Node.js or Python runtime. The optional self-check below needs
Python 3.9+.

See [release notes](release-notes.md) for the capabilities, compatibility and
limitations of a release. For official binary releases, see
[GitHub Releases](https://github.com/alibaba/open-guardrail/releases).

For a matched service/CLI/plugin bundle, see the [Agent plugin installation and trial guide](plugin-trial.md).

## Check and try a downloaded archive

Download the archive for your platform and `SHA256SUMS` from the same release.
For `v0.1.0-alpha.1` and later, one checksum file covers all five download archives.
In a directory containing only your chosen archive and the checksum file:

```sh
release_archive=open-guardrail-0.1.0-alpha.1-linux-amd64.tar.gz
awk -v name="$release_archive" '$2 == name { print }' SHA256SUMS | sha256sum -c -
# macOS: choose darwin-arm64 or darwin-amd64, then use:
# awk -v name="$release_archive" '$2 == name { print }' SHA256SUMS | shasum -a 256 -c -
```

Choose the version and platform you downloaded. For publisher authentication, follow
[provenance verification](#verify-release-provenance). Extract the verified native
archive into an empty directory and run `./open-guardrail serve`. With alpha.1,
follow [native installation](native-install.md) to initialize an administrator
and use the matching CLI. Development builds use [direct access](access.md).
Use a persistent `--data-dir` for data you want to keep.

The older `alpha.0` detached-checksum layout is described in its
[versioned verification guide](https://github.com/alibaba/open-guardrail/blob/v0.1.0-alpha.0/docs/releases.md).

For an interactive trial from the extraction root, set and confirm a temporary
console password when prompted by alpha.1. The cleanup Demo page itself needs no login.

```sh
python3 examples/cleanup-demo/demo.py
```

For the original isolated Recovery contract self-check:

```sh
python3 examples/agent-demo/smoke.py
```

This starts a separate loopback service on a free port with temporary data and
Run credentials, publishes the Recovery policy,
creates Runs, submits Snapshots through the delivery adapter, reads stored
Evidence and verifies the management queries. It checks healthy ALLOW, unhealthy
DENY, unknown DENY and delivery-side rejection of forged Evidence even when
the service reports ALLOW. It cleans up its process and temporary files.
An existing service is not used or modified.

To inspect those Runs in the browser before cleanup, use:

```sh
python3 examples/agent-demo/smoke.py --keep-running
```

With `v0.1.0-alpha.1`, set and confirm a temporary password when prompted by
`--keep-running`. Open the printed console URL and sign in as `demo` with that
password. Development builds open the console without signing in.
Select **Runs** to inspect the four records. Keep the terminal open while
inspecting them. Ctrl-C stops the service and removes its data and credentials.
Use Python 3.9+ for the demo. Release assembly still requires Python 3.12+. See
[troubleshooting](getting-started.md#troubleshooting) for dependency and startup
problems.

The test uses the packaged binaries and fixtures. It does not invoke a model,
Jenkins Controller or age encryption. For a separate reasoning-based trial, see the [demo guide](../examples/agent-demo/README.md) bundled with your version.

## Public artifact verification policy

From `v0.1.0-alpha.1`, a Release has six uploaded user assets:

| Download | Contents |
| --- | --- |
| `open-guardrail-VERSION-linux-amd64.tar.gz` | Linux amd64 server, CLI and runtime files |
| `open-guardrail-VERSION-linux-arm64.tar.gz` | Linux arm64 server, CLI and runtime files |
| `open-guardrail-VERSION-darwin-amd64.tar.gz` | macOS Intel server, CLI and runtime files |
| `open-guardrail-VERSION-darwin-arm64.tar.gz` | macOS Apple silicon server, CLI and runtime files |
| `openguardrail-agent-plugins-preview-VERSION-install.tar.gz` | The unchanged npm plugin archive, installer and matching native/plugin manifest |
| `SHA256SUMS` | SHA-256 hashes of the five archives above |

GitHub also provides its standard source archive links. The service and CLI need
only the native archive for their platform. Plugin users download their native
archive and the complete plugin installation archive from the same release.
See the [plugin installation guide](plugin-trial.md).

The public [preview release workflow](https://github.com/alibaba/open-guardrail/blob/main/.github/workflows/release.yaml)
generates SPDX 2.3 SBOMs for the four native archives and the shared npm plugin,
then signs build provenance and SBOM attestations with GitHub OIDC. Collection
authenticates every input and checks installation and live readiness using only
the six final download files. The complete plugin installation archive and `SHA256SUMS` also receive
build provenance before the workflow creates a draft pre-release.

SBOMs, individual checksum sidecars and signing bundles remain CI audit material,
rather than separate Release downloads. The signed attestations can be queried
through GitHub independently of the 14-day CI artifact retention. Local
`make plugin-release` produces unsigned candidate assets; the dependency-license
inventory is not an artifact SBOM. Consult the actual release run and verification
results before treating any archive as an attested release.

### Verify release provenance

Use a current GitHub CLI with `gh attestation verify`. It fetches attestations
from GitHub by default; downloading a separate signing file is unnecessary.
Replace the version, platform and expected 40-character public source commit with
values independently checked against the release tag:

```sh
release_version=0.1.0-alpha.1
release_commit=EXPECTED_PUBLIC_COMMIT
release_archive="open-guardrail-$release_version-linux-amd64.tar.gz"
for release_file in SHA256SUMS "$release_archive"; do
  gh attestation verify "$release_file" \
    --repo alibaba/open-guardrail \
    --signer-workflow alibaba/open-guardrail/.github/workflows/release.yaml \
    --source-ref "refs/tags/v$release_version" --source-digest "$release_commit" \
    --deny-self-hosted-runners
done
```

Plugin users repeat this command for
`openguardrail-agent-plugins-preview-VERSION-install.tar.gz` before extracting or
running its installer. Native archive SBOM attestations can be checked with the
same identity restrictions and `--predicate-type https://spdx.dev/Document/v2.3`.
For plugin SBOM verification, first authenticate and extract the installation
archive, then verify its inner `openguardrail-agent-plugins-preview-VERSION.tgz`
with that predicate type and the same source/workflow restrictions. The plugin
SBOM describes this npm component.

After authenticating `SHA256SUMS`, check the downloaded archives against it.
When all five archives are present, run `sha256sum -c SHA256SUMS` (macOS:
`shasum -a 256 -c SHA256SUMS`). For a single archive, use the filtered command
[above](#check-and-try-a-downloaded-archive). An attestation establishes signer
and source identity; it does not establish the absence of vulnerabilities.

## Prepare the public preview draft

After syncing the reviewed internal changes to the public repository, wait for
the final public `main` commit's CI to succeed. Commit notes at
`docs/releases/vVERSION.md` before tagging. From the public repository, create a
preview tag such as `v0.1.0-alpha.1` at that exact commit and push that tag. The
workflow accepts `alpha.N`, `beta.N` and `rc.N` tags and only runs in
`alibaba/open-guardrail`. It requires the tagged commit to belong to `main` and
to have a successful main push CI; an unfinished check stops preflight. Rerun
the failed jobs after CI succeeds rather than moving the tag. Preserve artifacts
from successful native jobs when retrying a partially completed run. Before any
push of an annotated tag, configure the public checkout's tagger identity to use
your GitHub noreply email and inspect that identity locally. A rejected push does
not guarantee that an uploaded Git object is no longer publicly retrievable.

One shared plugin job packs the npm archive once, generates its SBOM and signs
the archive, installer and plugin manifest. The four native jobs download and
authenticate that same artifact before using it. Each builds only its own native
server/CLI archive, runs the source-free native and shared-plugin checks, and
stages its archive plus a manifest identifying the tested plugin hash. Their
SBOM/provenance generation follows those checks. Collection verifies all four
native archives and the shared plugin against the same version, source and
workflow identity. It wraps the already-tested npm archive, installer and combined
manifest in one plugin installation archive without invoking npm again, and runs
a fresh installation and live-readiness check from the six final user assets. All platforms install
the same npm plugin bytes.

Preflight, shared plugin and draft jobs each have a 15-minute execution limit;
native jobs have 45 minutes each, and collection has 30 minutes. Native builds
must match their runner's OS/architecture. Local `make plugin-release` retains
its full-matrix behavior. The workflow uses these narrower script modes:

```sh
python3 scripts/plugin-release.py --version 0.1.0-alpha.1 --output-dir shared-plugin --plugin-only
python3 scripts/plugin-release.py --version 0.1.0-alpha.1 --output-dir native-pair \
  --platform linux-amd64 --plugin-assets shared-plugin
```

The second command produces one native pair without running `node pack.mjs` or
`npm pack`; authenticate downloaded shared assets first as the workflow does.
`PACKAGE_PLATFORMS=linux/amd64 make public-release VERSION=0.1.0-alpha.1` selects
one native archive, including the Hook, Pack and MCP executables. Omit
`PACKAGE_PLATFORMS` to build every target in the [platform list](../scripts/native-platforms.json).
Keep the native runners and independent smoke checks aligned when changing
this list. The website lists the assets of its pinned release.

The final job verifies provenance for all six user assets, checks the five archive
hashes and unchanged tag, then creates a new draft from an explicit six-file list.
Readback checks the draft state and exact attachment names. Audit files are stored
in separate workflow artifacts and are never added to this list. The workflow does
not replace an existing Release or its assets.
If creation/upload fails, inspect the draft and workflow state before retrying;
do not delete or overwrite an existing draft to make a rerun pass. Native jobs
are deterministic technical checks, not real-model or independent-user trials.
Record any real-model acceptance separately and describe the actual validated
host/platform scope in the release. Complete the repository distribution review
before publishing the draft. Creation of a draft does not publish the version.
For the first Alpha, require all four native jobs, proof verification, draft
creation and draft readback to succeed before publishing. A code fix changes the
source commit: use a new preview tag (for example `alpha.1`) with matching notes,
rather than moving the old tag. Network-only failures can retry failed jobs.
Stable tags such as `v0.1.0` remain outside this preview workflow.

## Build and verify before distribution

Review the source files and original third-party notices before distribution.

Assembly needs a Git checkout, the Go toolchain from `go.mod` and Python 3.12+.
Build and verify a preview from its source commit:

```sh
make test
make smoke-release VERSION=0.1.0-alpha.1
```

The second command builds Linux/macOS archives for amd64/arm64, checks the native
archive's checksum, extracts it outside the checkout, and runs its self-check
with Go and Node absent from PATH. It exercises the actual packaged assets rather
than falling back to source. Other platform binaries are cross-compiled; their
execution still requires native runners. CI performs this check before uploading
build artifacts. This workflow does not publish a Release or Tag.

On the development branch, the same check runs the packaged first-batch demo
with scripted verdicts for a failed write (`BLOCKED / DENY`), healthy data
(`PASS / ALLOW`) and unavailable logs (`UNKNOWN / DENY`). Each case checks that
metrics and alerts cover both first-batch instances and that submission fails
until alerts have been queried. After shutdown, the test reopens each report
and compares the Run, check verdict, evidence digests and saved observations
with the accepted submission and query results. It does not evaluate a model.
`make public-release VERSION=<version>` (also `make release`) separately checks
required tracked public assets, a non-placeholder module path and dependency
inventory status before assembly.

Public assets are selected with `git ls-files`: docs, examples, integrations, the
demo skill, third-party license inventory and explicit root/configuration/contract files. Untracked local notes,
credential files, caches and stale staging directories cannot be copied into
this asset set. Public archives require tracked LICENSE/NOTICE, community files and
the third-party inventory plus every original legal file it references. Missing
files or checksum changes stop public assembly. Adding a public asset requires
adding it to Git. Version/commit
metadata is injected into both binaries; implicit Go VCS stamping is disabled.

## Reproduce an archive

Archive assembly sorts entries and normalizes file ownership, permissions, tar
mtime and the gzip header. It uses the Git commit timestamp by default; to fix
that timestamp explicitly:

```sh
SOURCE_DATE_EPOCH=1700000000 make preview-release VERSION=0.1.0-alpha.1
```

With identical binary and public-asset bytes, VERSION, epoch, and Go/Python build
environment, repeated assembly produces identical archive bytes and SHA-256.
The packaging regression also checks reproducibility after source mtime/mode
changes, untracked-file exclusion and symlink rejection. Artifacts are assembled
in temporary paths and installed atomically after successful assembly.

The project uses Apache-2.0 and the public module path
`github.com/alibaba/open-guardrail`.

## Preview compatibility and storage

The `v1alpha1` label does not promise compatibility between every preview build.
Release notes must describe changes to API requests, CLI behavior, GuardrailSpec
semantics and storage before a new build is distributed. Use the server and CLI
from one archive by default. When mixing versions, inspect
`GET /api/v1alpha1/meta/capabilities` for the advertised CLI compatibility range;
the protocol range is independent of the server build version.

For the first user version, use a new SQLite or PostgreSQL database. In `auto`
mode, the service applies its bundled schema before opening the HTTP listener.
Historical development databases are outside the supported setup path.

In `external` mode, prepare the current business schema before startup; the
server does not require migration-version records or run migrations. Switching
drivers or database URLs does not transfer data. See
[database migration mode](configuration.md#schema-migration-mode).

Fixes target the default branch and subsequent preview builds. There are no
maintenance branches or backported security fixes during the preview. Security
reporting and support commitments are described in [SECURITY.md](../SECURITY.md).
