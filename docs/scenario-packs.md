# Local ScenarioPacks

ScenarioPacks add independently evaluated tool gates without expanding the core
CLI command tree. The local Phase 1 integration supports macOS and Linux, one
loopback SQLite service, and direct single-branch Git pushes through Claude Code
or Codex CLI Hooks. See [Cline CLI command hooks](cline-cli.md) for the
separate direct-command integration.

[简体中文](i18n/scenario-packs.zh-CN.md)

## Install the plugins

Choose a [verified native archive](native-install.md) that includes all three
plugins. Older releases such as v0.1.0-alpha.1 lack the full set. Extract into
a new private directory and run this check there. It needs no compiler or server.
For a source checkout, run `make build` and check from `bin/`.

```sh
export PATH="$PWD:$PATH"
(
  set -eu
  for name in open-guardrail guardrailctl guardrailctl-hook guardrailctl-pack guardrailctl-mcp; do
    [ -x "./$name" ] && [ "$(command -v "$name")" = "$PWD/$name" ] ||
      { echo "Missing or shadowed: $name" >&2; exit 1; }
  done
  expected=$(guardrailctl --client-version)
  printf 'guardrailctl %s\n' "$expected"
  for plugin in hook pack mcp; do
    actual=$(guardrailctl "$plugin" --client-version) &&
      [ -n "$actual" ] && [ "$actual" = "$expected" ] ||
      { echo "Incompatible: guardrailctl-$plugin" >&2; exit 1; }
    printf '%s %s\n' "$plugin" "$actual"
  done
)
```

On failure, reinstall the complete archive for your OS and CPU. Keep this
absolute directory first on the host's PATH and restart it. Compare the printed
versions with the archive label. `guardrailctl version` queries the server.
Copy `examples/policies/artifact-check.yaml` into the same relative location
in your project and change to that project. Only the OCR pack needs OCR.

## Register a command and prepare evidence

From the project directory, use the [example Spec](../examples/policies/artifact-check.yaml).
No Git repository, pack or OCR installation is required. Submitting evidence never executes the command.
Explicitly retry the exact command in the same host and directory. The Hook
checks the latest Run issued for that action online. Only an unexpired
FINISHED / PASS / ALLOW with the same registration and active Spec revision
can pass. Changing arguments or re-enabling a rule requires fresh evidence.
Existing pack evaluation and overrides do not authorize direct rules.

```sh
guardrailctl hook add --command 'artifact promote' --spec ./examples/policies/artifact-check.yaml
guardrailctl hook list
guardrailctl hook check --command 'artifact list'
guardrailctl hook check --command 'artifact promote --env staging'
```

Neither check executes the command. With this rule alone, expect silent exit 0,
then exit 2. Registration synchronizes the local Scene and Spec and configures
both project hosts by default. Select one with `--agent claude-code` or
`--agent codex`. Review and trust the Hook in Codex `/hooks`. The rule name
comes from `metadata.name`. Repeat add in the same directory to update the Spec
or re-enable the rule. Disable and remove preserve shared handlers, Spec files
and revision history.

For a single literal command matching one rule, follow the block message in
the original working directory within ten minutes. Run
`guardrailctl hook prepare --request <id> --format json`. The check records
a digest of the exact command, without saving its arguments or creating a Run.
Use immutable input identifiers. A digest cannot track changing tags or files.

Prepare verifies the registration, local Spec and active revision. It returns
the Run ID, frozen checks, private credential path and an editable submission
file. Fill in each verdict, summary and applicable observation using actual
evidence, then run the printed submit command and inspect the Run with
`guardrailctl run get <run-id>` on the same server. Repeating prepare for an
open Run keeps your edits. If creation was uncertain, inspect the server
before another attempt. Keep the private files out of version control.

After removal or an interrupted registration, a different Spec may still be
active. Follow the error's `guardrailctl policy revision get` command to inspect
it. If you intend to replace it, repeat the same `hook add` with
`--replace-revision <id>`. A different active Spec at another revision is
protected against replacement.

Rules are private to the user and apply to the working directory and its
descendants. Literal program and subcommand tokens match whole arguments.
Neither `artifact promote-preview` nor `echo 'artifact promote'` matches.
Clear misses skip the service, Spec loading and pending writes. Compound calls
containing the protected action are blocked. Dynamic executables or subcommands
may be denied when their scope cannot be resolved. Coverage is limited to
host-reported shell events. Arbitrary helpers, aliases, script contents and
external terminals are outside this guarantee.

## Verify and remove a direct rule

Restart Claude Code in the trusted project and review its Hook settings. In
Codex review the exact handler in `/hooks`. Check registration with `hook list`,
then use `hook check` to test matching. Only the host probe described below
demonstrates interception. Test a harmless retry before using a real tool.
After testing, run `guardrailctl hook remove artifact-check`. When no rules or
packs need the handler, run `guardrailctl hook uninstall --agent all` in that
project, restart the hosts and verify other handlers remain. Stop the unused
daemon with `guardrailctl hook daemon stop` before removing binaries from PATH.

For MCP alone, launch `guardrailctl mcp --tool promote_artifact --spec ./examples/policies/artifact-check.yaml -- /absolute/path/to/artifact-mcp`.
Follow the blocked response to submit evidence, then retry the same arguments
with `_guardrail_run_id` in that session. Restore the original launch command
and restart the client to remove the proxy.

## Upgrade or repair host hooks

After upgrading, rerun `guardrailctl hook setup --skip-service` from the original
directory with the same scope and agent. Review the changed definition in Codex
`/hooks` and repeat the host probe. Replacing the binary alone leaves old handlers
unchanged. Direct rules can also repeat the original `hook add`.

Registration stores one private checker per content digest under
`~/.open-guardrail/local/hooks/bin/`. If the primary is missing, empty or not
executable, the backup checks current rules and allows clear misses. A failed
check blocks without retry. If neither executable can run, the registered handler
blocks all matching shell tool calls, including ordinary commands. Restore the
plugin and register again from a separate terminal. Removing one registration
leaves shared copies intact.

## Reuse a command and MCP template

From the Git project, preview and install the [artifact template](../packs/artifact-promotion/pack.yaml).
Use the last line as the MCP client's stdio launch command from the same project.

```sh
guardrailctl pack search --channel mcp
guardrailctl pack install artifact-promotion --dry-run
guardrailctl pack install artifact-promotion
guardrailctl pack mcp artifact-promotion -- /absolute/path/to/artifact-mcp
```

The project entry binds `artifact promote` and `promote_artifact` to the same
editable `.guardrail/specs/artifact-promotion.yaml`. Command retries follow
the prepare flow above. MCP returns the frozen requirements and submission
instructions. Retry with `_guardrail_run_id` in that session. Tickets cannot
cross channels. Ordinary calls skip Spec and service access.

After editing, run `guardrailctl pack enable artifact-promotion` and restart
the proxy. Disable or remove the template to stop command matching and retire
old proxy tickets. Remove the proxy from the client launch command to return
to direct access. Independent rules and historical Runs remain available.
A second declarative manual template needs a directory with `pack.yaml` and
`spec.yaml`, plus a registry entry for built-in distribution.

## Install the OCR pack

Install and configure [Open Code Review](https://open-codereview.ai/docs/installation)
1.14.8 or later independently. The gate requires its `ocr.run-manifest/v1` coverage
contract. It neither installs OCR nor configures a model or provider credentials.

From the Git project to protect:

```sh
guardrailctl pack install ocr-push-gate --agent claude-code
# Or: --agent codex / --agent all
guardrailctl hook doctor --agent claude-code
```

Installation validates and caches the pack, preserves existing project rules,
starts the managed local service when needed, publishes the pack's Scene,
registers the Hook and finally enables the pack. A failure before activation
does not write an enabled lock entry. `--dry-run` performs no writes or startup;
`--no-setup` lets an operator manage client registration separately.

Invalid scope, client or explicit server options are rejected before writing
activation state. `enable --dry-run` also validates the cached manifest, digest
and declared scripts, without contacting the service. On activation failure,
cached files and any user files already created remain available. Inspect the
error and `hook doctor`, then rerun `pack install` with the same source and scope.
A failed first installation has no lock entry and does not appear in `pack list`;
`pack enable` is available only after a successful installation has recorded one.

Codex requires the user to review and trust the current definition in `/hooks`.
Claude Code requires a version supporting `onFailure: "block"` (2.1.295+).
Installation alone is not evidence that the host invokes or enforces a Hook.
The JSON shape follows the official [Codex Hooks configuration](https://learn.chatgpt.com/docs/hooks#config-shape),
including `hooks.PreToolUse`, matcher groups, command handlers, `timeout` and
`statusMessage`. Upstream also exercises this shape in its
[configuration tests](https://github.com/openai/codex/blob/main/codex-rs/config/src/hooks_tests.rs).
Contract matching does not establish end-to-end enforcement in a particular
installed client version: complete the host probe below after trusting the Hook.

## Review and retry a push

A push without a matching approval is blocked with all failed packs listed.
Evaluate the remembered action, or specify the exact action explicitly:

```sh
guardrailctl hook eval
guardrailctl hook eval --command 'git push origin feature:refs/heads/main'
```

Then retry the original push in the protected client. The evaluator holds its
SubmissionCredential in memory; its output contains the Run ID and a private
review report, not a token or credential path. Known blocking findings deny.
Missing evidence, invalid output, partial or budget-limited coverage, crashes and
timeouts become terminal UNKNOWN/DENY diagnostic submissions.
If saving the optional local report fails after a completed Run was recorded,
evaluation preserves that Run's decision and returns a warning with no report
path. The displayed decision and the next gate check remain consistent.

The approval binds the actual source commit, push URL digest, destination branch,
review base, force/lease options, pack contents, effective Spec, evaluator
configuration and project review inputs. Changing those inputs invalidates an
old approval. Among matching locally issued Runs, the newest attempt takes
precedence; a new failed review does not fall back to an older PASS.

The Hook uses the SHA-256 digest of the exact push URL as `repoId` in the Run,
local ledger and evaluator input. In the built-in OCR pack, the `git-context`
evidence records that same digest as `pushUrlSha256` and the SHA-256 digest of
the destination ref as `dstRefSha256`.

After upgrading from a version that stored
`pushUrl`, run `guardrailctl hook eval` again. Historical Runs retain their
original data. Avoid sharing them without checking for private addresses.
Use a credential helper or SSH key. URLs with HTTP user information, embedded
passwords, query parameters or fragments are rejected.

V1 supports named remotes resolving to exactly one push URL. Common commands
such as `git push origin feature`, `git push -u origin feature`, and configured
`git push` are supported. For `git push origin feature:target`, the source must
resolve to a local branch and the remote must have no custom push mapping. The
checker queries advertised refs at the unique push URL and accepts the short
target only when it is an unambiguous branch (or a new branch inferred from the
source). Tags, ambiguous names and unavailable remotes are rejected; use an
explicit `feature:refs/heads/target` destination to avoid this discovery query.
Implicit pushes require an unambiguous `simple`, `current` or `upstream` mapping.
Multiple refs, tags, deletion, mirror mode, compound shell commands, global Git
configuration overrides and recursive submodule pushes are rejected. Pushes
prefixed by environment assignments or executable wrappers such as `timeout`,
`nice` or `setsid` are also rejected; retry as a separate direct Git
command so its complete execution context can be resolved. When
`push.followTags=true`, use `--no-follow-tags`. Use `--recurse-submodules=no` to
disable inherited recursive behavior for this push.

Git aliases, unknown Git subcommands and unsupported global options are rejected;
use an explicit direct `git push` for review. Unknown executables with dynamic
arguments are conservatively treated as potential pushes, including when the
expanded executable is hidden behind a wrapper. Literal built-in commands such
as `git log` and literal `echo`/`printf` output retain their non-push behavior.

## Verify the actual host

```sh
guardrailctl hook doctor --agent codex --host-probe
```

Run the returned `probeCommand` as a tool call in that client, then rerun doctor.
The probe performs no Git or network operation. A functioning Hook blocks the
entire tool call and records its nonce and current definition digest. If the
tool actually executes, it writes a failure sentinel. Only a matching blocked
probe with no execution sentinel reports `host_verified`. Configuration state,
checker self-test and host verification are reported separately.
`checker_ok` requires a valid unapproved action to reach the authorization
checker and be denied. Missing remotes, unresolved bases, unavailable services
and malformed state report `checker_unavailable` with `checkerReason`. The
self-test uses an existing named remote and never replaces the pending action.

This confirms the local integration under its stated trust model; it is not a
cryptographic host or human identity attestation.

## Packs and scopes

```sh
guardrailctl pack search
guardrailctl pack install ./my-pack --dry-run
guardrailctl pack list
guardrailctl pack disable ocr-push-gate
guardrailctl pack enable ocr-push-gate
guardrailctl pack remove ocr-push-gate
```

`--scope project` is the default; `--scope user` enables a pack across projects.
Effective packs are the union of user and project entries. A project entry,
including a disabled entry, overrides the same user pack. Removal deletes only
the selected scope's entry and may reveal an inherited user entry; use `disable`
for a project exception. Shared cached versions remain available to other projects.
User-scoped activation creates project rule files only in the selected `--repo`.
Prepare missing project Specs with `pack enable` (or the first `hook eval`) in each additional repository;
use `--no-setup` when its client already uses the shared user Hook registration.
Both `ocr-push-gate` and `builtin:ocr-push-gate` identify the embedded pack and
are recorded as `builtin:ocr-push-gate`; local directory sources use absolute paths.

`pack remove` preserves client Hook registration, cached versions and user rules.
Registration can still protect inherited packs or other repositories. To remove
the integration itself, explicitly run `hook uninstall` with the matching
`--scope` and `--agent`.

Sources in Phase 1 are the embedded official registry and local directories.
Remote registry/Git installation, headless agents and
enterprise authentication are planned for later phases. The installer rejects
unsupported activation modes.

The package cache is `~/.open-guardrail/packs/<name>/<version>/`. Activation locks
are `.guardrail/packs.lock.json` or `~/.open-guardrail/packs.lock.json`. A cached
version is immutable: different contents require a new version. Pack Scenes
are namespaced by both canonical project root and package content digest, so
different projects and cached versions do not overwrite each other's Policies.

New declarative packs use `pack.yaml` and `spec.yaml`; optional `rules.md` is
accepted only for compatibility with old cached packs. The built-in 0.2.0 pack
no longer ships a separate rules file.
User files can only be created inside `.guardrail/`, cannot replace the lock file,
and never overwrite existing files. Paths escaping the pack or project and
symlink traversal are rejected. Scripted packs require explicit `--trust-scripts`
and matching declared script SHA-256 hashes at install and runtime.

For `external-command`, `evaluator.config.command` names a declared, hashed
pack-relative script; optional `args` are passed as an argument vector. It
receives `guardrail.evaluator-input/v1` JSON on stdin and returns
`guardrail.evaluator-output/v1` JSON on stdout. No Run credential is included.
The engine validates observations against the actual frozen Spec and uses the
server's domain validator before submitting the final snapshot.


## Customize the project Spec

Install copies the editable rule source to `.guardrail/specs/ocr-push-gate.yaml`.
Edit `spec.instructions`, check descriptions/instructions and PASS/BLOCKED/UNKNOWN
criteria there. Keep the policy name, mapped check and required evidence IDs.
For example, append this requirement to `spec.instructions`:

```yaml
instructions: >-
  Review the exact proposed change independently. Never swallow a database write
  error or remove the assertion that verifies it; report either as a blocking defect.
```

On explicit install, enable or eval, validated local changes are published directly
as an immutable Revision, preserving any draft, then activated using the previously
observed active Revision as a compare-and-swap guard. Concurrent activation or an
uncertain management response stops evaluation; inspect the Policy before retrying.
The local loopback service is the only target of this synchronization.

Hook check only reads: the local canonical Spec digest, active Revision digest and
issued Run Spec digest must agree. A local edit immediately invalidates old tickets;
run eval to synchronize and obtain a new review. Invalid YAML, renamed policies,
mismatched mappings, missing files and symlinks deny without publishing.

OCR receives a private temporary background derived solely from that Run's frozen
Spec, including each check's instructions and criteria. A frozen OCR catch-all rule
keeps mutable project/global OCR rule text from replacing this policy, while merging
OCR's built-in language rules. No independent `rulesDigest` remains. In the Web
Console, open a Run and its technical details to read the immutable Policy Revision
YAML: later edits do not alter the historical rule body.

For existing installations, the first preparation imports existing `.guardrail/rules.md`
(or a legacy pack's declared background file) into the new Spec instructions, only
when the project Spec does not yet exist. It preserves the old file and never
re-imports or overwrites an existing Spec. Move future edits to the Spec; edits to
the obsolete rules file no longer affect review. Oversized or invalid migration
fails without discarding user data. Run `pack install ocr-push-gate` to adopt the
0.2.0 built-in pack; old cached packs remain readable for migration, and old tickets
must be reevaluated under the new fingerprint.

## Local manual exceptions and service management

```sh
guardrailctl hook override run_EXAMPLE --reason 'Reviewed this false positive manually'
guardrailctl hook daemon status
guardrailctl hook daemon start
guardrailctl hook daemon stop
guardrailctl hook uninstall --agent all
```

Override requires a TTY confirmation and records one pack, exact fingerprint,
original denied Run, reason and at most five minutes of validity. A separate
audit Run records the local confirmation; the original review remains DENY.
The checker accepts either a current review ALLOW or that exact unexpired,
server-verified exception. Changing any bound input invalidates the exception.

State and reports live under `~/.open-guardrail/local/`. Service startup binds an
ephemeral loopback port itself, waits for readiness and atomically publishes
`runtime.json`. Stop checks the recorded process identity before signaling it.
An explicit `--server` or `OPEN_GUARDRAIL_URL` is never silently replaced.
Startup retains at most ten managed startup logs, protecting the new startup log
and the previous runtime's diagnostic log. Unrelated files and symlinks are preserved.

Hook removal preserves other client settings and handlers, including changes
made after installation. The first original configuration is backed up with
the `.openguardrail.bak` suffix; uninstall removes only this integration's handler
instead of restoring the entire old file.

## Trust boundary

The default local service has no caller authentication. A same-user process with
Shell/PTY access can modify local state or call the management API directly.
The feature separates review context and prevents ordinary mistaken execution;
it does not claim strong protection against a malicious local agent. TTY codes,
CSRF headers and local Console controls are not human identity authentication.
Manual terminal/IDE pushes, untrusted hooks and host failure modes outside the
supported matrix remain outside coverage. Script-file contents, helper executables
and persistent shell functions are outside static inspection coverage as well.

### OCR selection and deferred user-scoped activation

Project `.opencodereview/rule.json` remains a compatibility source for technical
`include` and `exclude` selection arrays. These fields are normalized, included in
the evaluator configuration fingerprint, and copied to the private OCR `--rule`
file used by both preview and review. Its `rules` text is ignored: the frozen
GuardrailSpec is the only project natural-language policy. Changing ignored rule
text or JSON formatting alone does not invalidate approvals; changing selection
does. Malformed selection configuration fails closed.

Installing with `--scope user` outside a Git project records a user-level pack
without a project Scene. Both install and dry-run return `scene: null` and
`sceneState: pending_project`, with a next-step hint. The first
`hook eval --repo <project>` prepares the project's Spec and Scene. A project-bound
receipt reports the derived Scene key, independently of dry-run versus activation.

### OCR readiness and local diagnostics

The default `hook doctor` output lists service, evaluator, checker and each
client's configuration and host verification separately. `--format json`
retains structured output. OCR version detection alone never proves model
readiness: absent configuration is `not_configured`; discovered environment or
JSON configuration remains `configuration_unverified`. Discovery is a hint,
including for custom authentication setups; it does not validate credentials.

Configure OCR with `ocr config provider` and `ocr config model`. To verify its
own provider selection and credentials, run `guardrailctl hook doctor --check-model`.
This explicitly invokes `ocr llm test`, sends a small model request and may incur
provider charges. Success reports `ready`; failure reports `model_check_failed`.
No model request is made by the default doctor.

When eval fails, the local terminal prints a fixed diagnostic category and next
steps derived from a bounded stderr prefix. Raw provider text and credentials
are never displayed or added to service audit summaries. Run `ocr llm test`
directly for provider-specific local troubleshooting. Failures still deny the
push; a working model does not establish client `host_verified` status.
