#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
temporary=$(mktemp -d)
trap 'rm -rf "$temporary"' EXIT
trap 'exit 1' HUP INT TERM

mkdir -p "$temporary/scripts"
mkdir -p "$temporary/third_party"
mkdir -p "$temporary/docs" "$temporary/integrations"
cp "$root/scripts/check-public-release.sh" "$root/scripts/package_archive.py" "$root/scripts/reference_rules.py" "$temporary/scripts/"
printf '# Synthetic markers\ndomain:private-build.example\nprefix:secret_\nword:review\n' > "$temporary/reference-rules.txt"

cd "$temporary"
git init -q
printf 'readme\n' > README.md
printf 'contributing\n' > CONTRIBUTING.md
printf 'notice\n' > NOTICE
printf 'third-party guide\n' > third_party/README.md
mkdir -p third_party/licenses/example.com/dependency@v1.0.0
printf 'upstream license\n' > third_party/licenses/example.com/dependency@v1.0.0/LICENSE
"${PYTHON:-python3}" - <<'PYNOTICES'
from pathlib import Path
import hashlib
path = Path('third_party/licenses/example.com/dependency@v1.0.0/LICENSE')
Path('third_party/notices.tsv').write_text('path|sha256\n' + str(path) + '|' + hashlib.sha256(path.read_bytes()).hexdigest() + '\n')
PYNOTICES
mkdir -p skills/open-guardrail/references
printf 'cli skill\n' > skills/open-guardrail/SKILL.md
for ref in runs-and-submissions scenes-and-bindings spec-authoring; do
  printf '%s\n' "$ref" > "skills/open-guardrail/references/$ref.md"
done
mkdir -p deploy
printf 'config\n' > deploy/config.example.yaml
printf 'module open-guardrail\n' > go.mod
printf 'security\n' > SECURITY.md
printf 'conduct\n' > CODE_OF_CONDUCT.md
printf 'module|version|scope|license|status\nexample.com/dependency|v1.0.0|runtime|MIT|allowed\n' > third_party/go-modules.tsv
printf 'module example.com/open-guardrail\n' > go.mod
if VERSION=0.1.0 sh scripts/check-public-release.sh >output 2>&1; then
  echo "missing LICENSE passed the public release gate" >&2
  exit 1
fi
grep -q 'LICENSE is missing' output

printf 'license\n' > LICENSE
printf 'module open-guardrail\n' > go.mod
if VERSION=0.1.0 sh scripts/check-public-release.sh >output 2>&1; then
  echo "temporary module path passed the public release gate" >&2
  exit 1
fi
grep -q 'replace the temporary Go module path' output

printf 'module example.com/open-guardrail\n' > go.mod
git add .
VERSION=0.1.0 sh scripts/check-public-release.sh

for marker in service.internal private-build.example secret_table_ review; do
  for asset in docs/internal.md integrations/internal.md; do
    mkdir -p "$(dirname "$asset")"
    printf '%s\n' "$marker" > "$asset"
    git add "$asset"
    if REFERENCE_RULES_FILE="$temporary/reference-rules.txt" VERSION=0.1.0 sh scripts/check-public-release.sh >output 2>&1; then
      echo "internal reference passed the public release gate: $asset" >&2
      exit 1
    fi
    grep -q 'public release asset contains internal deployment references' output
    git rm -f -q "$asset"
  done
done

mkdir -p docs
printf 'reviewable\n' > docs/internal.md
git add docs/internal.md
VERSION=0.1.0 sh scripts/check-public-release.sh
REFERENCE_RULES_FILE="$temporary/reference-rules.txt" VERSION=0.1.0 sh scripts/check-public-release.sh
if REFERENCE_RULES_FILE="$temporary/missing-rules.txt" VERSION=0.1.0 sh scripts/check-public-release.sh >output 2>&1; then
  echo "missing explicit reference rules passed the public release gate" >&2
  exit 1
fi
git rm -f -q docs/internal.md

for asset in LICENSE NOTICE SECURITY.md CODE_OF_CONDUCT.md third_party/go-modules.tsv third_party/notices.tsv third_party/README.md; do
  git rm --cached -q "$asset"
  if VERSION=0.1.0 sh scripts/check-public-release.sh >output 2>&1; then
    echo "untracked public asset passed: $asset" >&2
    exit 1
  fi
  grep -q 'must be tracked and nonempty' output
  git add "$asset"
done

asset=third_party/licenses/example.com/dependency@v1.0.0/LICENSE
git rm --cached -q "$asset"
if VERSION=0.1.0 sh scripts/check-public-release.sh >output 2>&1; then
  echo "notice inventory accepted an untracked original license" >&2
  exit 1
fi
grep -q 'public notice file must be tracked and nonempty' output
git add "$asset"
