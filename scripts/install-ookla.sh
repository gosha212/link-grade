#!/bin/sh
# Record local opt-in or fetch the pinned CLI for Compose.
set -eu

accept_terms() {
    printf '%s\n' \
        'Review the Ookla CLI license, terms and privacy policy:' \
        '  https://www.speedtest.net/about/eula' \
        '  https://www.speedtest.net/about/terms' \
        '  https://www.speedtest.net/about/privacy'
    printf '%s' 'Type yes to accept the terms for this deployment: '
    if ! IFS= read -r answer || [ "$answer" != yes ]; then
        printf '%s\n' 'No change made.'
        return 1
    fi

    project_dir=$(CDPATH= cd "$(dirname "$0")/.." && pwd)
    env_file="$project_dir/.env"
    if [ -L "$env_file" ]; then
        echo 'Set LINKGRADE_OOKLA_ACCEPT_TERMS=true in your linked .env file.' >&2
        return 1
    fi
    staged_env=$(mktemp "$project_dir/.env.XXXXXXXX")
    trap 'rm -f "$staged_env"' EXIT
    if [ -f "$env_file" ]; then
        awk '!/^[[:space:]]*(export[[:space:]]+)?LINKGRADE_OOKLA_ACCEPT_TERMS[[:space:]]*([=#]|$)/' "$env_file" > "$staged_env"
    fi
    printf '%s\n' 'LINKGRADE_OOKLA_ACCEPT_TERMS=true' >> "$staged_env"
    mv -f "$staged_env" "$env_file"
    printf '%s\n' 'Saved Ookla opt-in to .env.'
}

if [ "$#" -eq 1 ] && [ "$1" = --accept-terms ]; then
    accept_terms
    exit
fi

if [ "$#" -gt 1 ]; then
    echo 'Usage: sh scripts/install-ookla.sh --accept-terms' >&2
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

target="$config_dir/ookla/speedtest"
stamp="$config_dir/ookla/.archive-sha256"
if [ -x "$target" ] && [ -r "$stamp" ] && [ "$(cat "$stamp")" = "$checksum" ]; then
    exit 0
fi

workdir=$(mktemp -d)
staged=""
staged_stamp=""
trap 'rm -f "$staged" "$staged_stamp"; rm -rf "$workdir"' EXIT HUP INT TERM
archive="$workdir/speedtest.tgz"
url="https://install.speedtest.net/app/cli/ookla-speedtest-1.2.0-linux-$arch.tgz"
if command -v curl >/dev/null 2>&1; then
    curl -fsSL --connect-timeout 10 --max-time 40 "$url" -o "$archive"
else
    wget -T 20 -O "$archive" "$url"
fi
if command -v sha256sum >/dev/null 2>&1; then
    printf '%s  %s\n' "$checksum" "$archive" | sha256sum -c -
else
    printf '%s  %s\n' "$checksum" "$archive" | shasum -a 256 -c -
fi
tar -xzf "$archive" -C "$workdir" speedtest
mkdir -p "$config_dir/ookla"
staged=$(mktemp "$config_dir/ookla/.speedtest.XXXXXXXX")
staged_stamp=$(mktemp "$config_dir/ookla/.archive-sha256.XXXXXXXX")
install -m 0755 "$workdir/speedtest" "$staged"
printf '%s\n' "$checksum" > "$staged_stamp"
mv -f "$staged" "$target"
mv -f "$staged_stamp" "$stamp"
printf 'Installed Ookla Speedtest CLI 1.2.0 at %s\n' "$target"
