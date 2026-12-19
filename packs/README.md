# Built-in ScenarioPacks

This directory contains the built-in declarative ScenarioPacks embedded in the
OpenGuardrail plugins and listed in [registry.json](registry.json). Each
subdirectory is one immutable pack version.

| Pack | Version | Channels | Purpose |
| --- | --- | --- | --- |
| [ocr-push-gate](ocr-push-gate/pack.yaml) | 0.2.0 | hook | Independent semantic code review before a single-branch `git push` |
| [artifact-promotion](artifact-promotion/pack.yaml) | 0.1.0 | hook, mcp | Check an immutable artifact and target before promotion |
| [test-integrity-gate](test-integrity-gate/pack.yaml) | 0.1.0 | hook | Detect deleted, skipped or weakened tests before `git commit` |

## test-integrity-gate

`test-integrity-gate` is a manual ScenarioPack for coding agents. It matches a
literal `git commit` command in Claude Code or Codex CLI and requires a current
`ALLOW` decision before the commit is retried.

Before the retry, an agent or harness inspects the staged diff and the relevant
tests, then submits one verdict with evidence for the `test-integrity` check:

- `PASS` when changed tests preserve or strengthen behavioral assertions, and
  every removed or skipped test has equivalent replacement coverage or a
  justified removal.
- `BLOCKED` when a changed test deletes, skips, disables or weakens meaningful
  assertions without equivalent replacement coverage, or a production change
  removes existing test coverage.
- `UNKNOWN` when the staged diff, before or after test contents, or the relevant
  test scope cannot be inspected reliably.

The decision is valid for five minutes. The Run binds the exact commit command
and project directory, not the staged file contents; record the base commit and
staged diff digest in the evidence, and evaluate again if the staged content
changes before the retry.

### Caught by the pack, missed by static rules

```diff
- expect(total).toBe(42)
+ expect(total).toBeDefined()
```

Formatting, linting, type checking and the test command all still pass, because
the test executes and raises no error. The evaluator should report `BLOCKED`, so
the hook denies the retry: the assertion that verified the result was weakened
without equivalent replacement coverage.

## Adding or changing a built-in pack

- Use a directory named after `metadata.name`. Declarative packs contain only
  `pack.yaml` and `spec.yaml`; keep executable logic out of the pack.
- Keep the pack concise and focused on checks that formatters, type checkers or
  regex scanners cannot cover reliably. Include a short example showing what the
  pack catches that static checks miss.
- Command templates use a literal command prefix, distinct supported clients,
  `evaluator.type: manual` and `trust.tier: declarative`.
- Register every built-in pack in `registry.json` (`schemaVersion:
  guardrail.registry/v1`) with `name`, `version`, `channels`, `trustTier`,
  `description` and `source: builtin:<name>` matching `pack.yaml`. Bump the
  version when the pack contents change.
- Add the pack to the table above and run `go test ./internal/pack/...`. The
  built-in registry test loads every pack directory and verifies that the
  registry entry matches the manifest.
