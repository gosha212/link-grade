#!/bin/sh
# Fetch a private local copy of the official Ookla Speedtest CLI for Link Grade.
set -eu

if [ "$#" -gt 1 ]; then
    echo "Usage: sh scripts/install-ookla.sh [config-directory]" >&2
    exit 2
fi
config_dir=${1:-${LINKGRADE_CONFIG_DIR:-./config}}
case "$(uname -m)" in
    aarch64|arm64)
        arch=aarch64
        checksum=3953d231da3783e2bf8904b6dd72767c5c6e533e163d3742fd0437affa431bd3
        ;;
    x86_64|amd64)
        arch=x86_64
        checksum=5690596c54ff9bed63fa3732f818a05dbc2db19ad36ed68f21ca5f64d5cfeeb7
        ;;
    *)
        echo "Ookla installation requires a Linux ARM64 or AMD64 target." >&2
        exit 1
        ;;
esac

workdir=$(mktemp -d)
trap 'rm -rf "$workdir"' EXIT HUP INT TERM
archive="$workdir/speedtest.tgz"
curl -fsSL --retry 2 "https://install.speedtest.net/app/cli/ookla-speedtest-1.2.0-linux-$arch.tgz" -o "$archive"
if command -v sha256sum >/dev/null 2>&1; then
    printf '%s  %s\n' "$checksum" "$archive" | sha256sum -c -
else
    printf '%s  %s\n' "$checksum" "$archive" | shasum -a 256 -c -
fi
tar -xzf "$archive" -C "$workdir" speedtest
mkdir -p "$config_dir/ookla"
install -m 0755 "$workdir/speedtest" "$config_dir/ookla/speedtest"
printf 'Installed Ookla Speedtest CLI 1.2.0 at %s/ookla/speedtest\n' "$config_dir"
