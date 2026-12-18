#!/bin/sh
# Keep the invocation last so a partial download cannot start installation.
set -eu

fail() {
    printf 'OpenGuardrail: %s\n' "$*" >&2
    exit 1
}

download() {
    curl -qfsSL --proto '=https' --proto-redir '=https' --retry 2 \
        --connect-timeout 15 --max-time 300 -o "$2" "$base/$1"
}

install_native() {
    umask 077
    tag=${1-v0.1.0-alpha.1}
    [ "$#" -le 1 ] || fail 'Usage: sh install.sh [release-tag]'
    for tool in uname curl tar awk grep mktemp mkdir rmdir rm readlink diff mv ln; do
        command -v "$tool" >/dev/null 2>&1 || fail "Missing required command: $tool"
    done
    command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1 ||
        fail 'Install sha256sum or shasum to verify downloads'
    case "$tag" in *[!0-9a-z.-]*) fail 'Invalid release tag' ;; esac
    printf '%s\n' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-(alpha|beta|rc)\.[0-9]+)?$' ||
        fail 'Invalid release tag. Expected a version such as v0.1.0-alpha.1'
    case "$(uname -s)" in
        Darwin) os=darwin ;;
        Linux) os=linux ;;
        *) fail 'Supported systems: macOS and Linux' ;;
    esac
    case "$(uname -m)" in
        arm64|aarch64) arch=arm64 ;;
        amd64|x86_64) arch=amd64 ;;
        *) fail 'Supported processors: arm64 and amd64' ;;
    esac
    case "${HOME:-}" in /*) ;; *) fail 'HOME must be an absolute path' ;; esac
    root="$HOME/.local/share/open-guardrail"
    bin="$HOME/.local/bin"
    release="$tag-$os-$arch"
    target="$root/$release"
    base="https://github.com/alibaba/open-guardrail/releases/download/$tag"
    archive="open-guardrail-${release#v}.tar.gz"

    mkdir -p "$root"
    stage=$(mktemp -d "$root/.install.XXXXXXXX")
    trap 'rm -rf "$stage"' EXIT
    trap 'exit 1' HUP INT TERM
    printf 'Downloading %s\n' "$archive"
    download SHA256SUMS "$stage/SHA256SUMS"
    expected=$(awk -v file="$archive" '$2 == file && NF == 2 {print $1}' "$stage/SHA256SUMS")
    case "$expected" in *[!0-9a-f]*) fail 'Invalid or duplicate checksum' ;; esac
    [ "${#expected}" -eq 64 ] || fail "Missing SHA-256 for $archive"
    download "$archive" "$stage/archive"
    if command -v sha256sum >/dev/null 2>&1; then
        actual=$(sha256sum < "$stage/archive")
    else
        actual=$(shasum -a 256 < "$stage/archive")
    fi
    [ "${actual%% *}" = "$expected" ] || fail "SHA-256 mismatch for $archive"

    # Release archives contain only regular files and directories.
    tar -tzf "$stage/archive" > "$stage/names"
    tar -tvzf "$stage/archive" > "$stage/types"
    if grep -Eq '^/|(^|/)\.\.(/|$)' "$stage/names" || grep -Eq '^[^d-]' "$stage/types"; then
        fail 'Unsafe archive entry'
    fi
    mkdir "$stage/package"
    tar -xzf "$stage/archive" -C "$stage/package"
    commands='open-guardrail guardrailctl'
    plugins='guardrailctl-hook guardrailctl-pack guardrailctl-mcp'
    for plugin in $plugins; do
        if [ -f "$stage/package/$plugin" ]; then commands="$commands $plugin"; fi
    done
    mkdir "$root/.lock" || fail "If no installation is running, remove the empty lock with: rmdir \"$root/.lock\""
    trap 'rmdir "$root/.lock"; rm -rf "$stage"' EXIT
    if [ -e "$root/current" ] && [ ! -L "$root/current" ]; then
        fail "Refusing to replace $root/current"
    fi
    for name in $commands; do
        file="$stage/package/$name"
        [ -f "$file" ] && [ -x "$file" ] || fail "Missing executable: $name"
        if [ -e "$bin/$name" ] || [ -L "$bin/$name" ]; then
            [ "$(readlink "$bin/$name")" = "$root/current/$name" ] ||
                fail "Refusing to replace $bin/$name"
        fi
    done

    # Keep the whole archive together. Prefer an atomic switch of the command links.
    mkdir -p "$bin"
    if [ -e "$target" ] || [ -L "$target" ]; then
        [ ! -L "$target" ] && diff -qr "$stage/package" "$target" >/dev/null ||
            fail "Existing directory differs from this release: $target"
        # diff compares contents, not executable permissions.
        for name in $commands; do
            [ -x "$target/$name" ] || fail "Not executable: $target/$name"
        done
    else
        mv "$stage/package" "$target"
    fi
    for name in $commands; do
        if [ ! -L "$bin/$name" ]; then ln -s "$root/current/$name" "$bin/$name"; fi
    done
    ln -s "$release" "$stage/current"
    # Probe inside staging so an unsupported option cannot touch the active link.
    switch_flag=-T
    if [ "$os" = darwin ]; then switch_flag=-h; fi
    if [ ! -L "$root/current" ]; then
        mv "$stage/current" "$root/current"
    elif mv "$switch_flag" "$stage/current" "$stage/replacement" 2>/dev/null; then
        mv "$switch_flag" -f "$stage/replacement" "$root/current"
    else
        # Older mv implementations lack -T or -h. Do not follow the directory link.
        ln -sfn "$release" "$root/current"
    fi
    # Only retire links we manage, after switching to a release without those plugins.
    for name in $plugins; do
        if [ ! -f "$target/$name" ] && [ -L "$bin/$name" ] &&
            [ "$(readlink "$bin/$name")" = "$root/current/$name" ]; then
            rm "$bin/$name"
        fi
    done
    printf 'Installed OpenGuardrail %s in %s\n' "$tag" "$target"
    case ":$PATH:" in
        *":$bin:"*) ;;
        *) printf '%s\n' 'Add to your shell profile and run: export PATH="$HOME/.local/bin:$PATH"' ;;
    esac
    printf '%s\n' 'Try: guardrailctl --help'
}

install_native "$@"
