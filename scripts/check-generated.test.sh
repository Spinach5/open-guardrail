#!/bin/sh
# Exercise the check in isolation; no network, toolchain or repository writes.
set -eu

root=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
temporary=$(mktemp -d)
trap 'rm -rf "$temporary"' EXIT
trap 'exit 1' HUP INT TERM
mkdir -p "$temporary/api/openapi" "$temporary/sdks/go/openapi"
cd "$temporary"
generated=api/openapi/generated.gen.go
printf 'original\n' > "$generated"
cp "$generated" expected
sdk_generated=sdks/go/openapi/generated.gen.go
printf 'sdk-original\n' > "$sdk_generated"
cp "$sdk_generated" sdk-expected

cat > generator <<'EOF'
#!/bin/sh
case "$GENERATOR_MODE" in
  drift) printf 'changed\n' > api/openapi/generated.gen.go ;;
  sdk-drift) printf 'changed\n' > sdks/go/openapi/generated.gen.go ;;
  fail) printf 'partial\n' > api/openapi/generated.gen.go; printf 'partial\n' > sdks/go/openapi/generated.gen.go; exit 1 ;;
  unchanged) ;;
  *) exit 2 ;;
esac
EOF
chmod +x generator
for mode in unchanged drift sdk-drift fail; do
  if GENERATOR_MODE="$mode" GO="$temporary/generator" sh "$root/scripts/check-generated.sh" > output 2>&1; then
    test "$mode" = unchanged
  else
    test "$mode" != unchanged
  fi
  cmp expected "$generated"
  cmp sdk-expected "$sdk_generated"
done
