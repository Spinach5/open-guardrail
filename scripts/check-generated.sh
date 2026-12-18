#!/bin/sh
set -eu

generated_files='api/openapi/generated.gen.go sdks/go/openapi/generated.gen.go'
go_command=${GO:-go}

snapshot=$(mktemp -d)
cleanup() {
  for generated in $generated_files; do
    if [ -f "$snapshot/$generated" ]; then
      cp "$snapshot/$generated" "$generated"
    fi
  done
  rm -rf "$snapshot"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

for generated in $generated_files; do
  if [ ! -f "$generated" ]; then
    echo "$generated is missing; run 'make generate'" >&2
    exit 1
  fi
  mkdir -p "$snapshot/$(dirname "$generated")"
  cp "$generated" "$snapshot/$generated"
done

"$go_command" generate ./api/openapi
for generated in $generated_files; do
  if ! cmp -s "$snapshot/$generated" "$generated"; then
    echo "$generated is stale; run 'make generate' and commit the result" >&2
    exit 1
  fi
done
