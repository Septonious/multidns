#!/usr/bin/env bash
set -euo pipefail
source "$(dirname "$0")/../deploy/multidns"
[[ $EUID == 0 ]] || { echo "run with sudo" >&2; exit 1; }
fixture="$(mktemp -d)"
trap 'rm -rf -- "$fixture"' EXIT
bin="$fixture/installed"
install -m 755 "$1" "$bin"
install -m 644 "$1" "$fixture/multidns-old.bin"
install -m 644 "$1" "$fixture/multidns-new.bin"
touch -d '2020-01-01' "$fixture/multidns-old.bin"
touch -d '2021-01-01' "$fixture/multidns-new.bin"
install -m 644 "${2:-/usr/bin/true}" "$fixture/multidns-client-newer"
install -m 644 "${3:-$1}" "$fixture/multidns-server-wrong-arch"
if [[ -z ${3:-} ]]; then
 # Set e_machine on a fixture copy to EM_AARCH64 without building a second server.
 printf '\267\000' | dd of="$fixture/multidns-server-wrong-arch" bs=1 seek=18 conv=notrunc status=none
fi
install -m 666 "$1" "$fixture/multidns-server-unsafe"
ln -s "$fixture/multidns-new.bin" "$fixture/multidns-server-link"
printf 'not an executable' > "$fixture/multidns-newest.zip"
touch -d '2022-01-01' "$fixture/multidns-client-newer" "$fixture/multidns-server-wrong-arch" "$fixture/multidns-server-unsafe" "$fixture/multidns-newest.zip"
[[ "$(select_candidate "$fixture")" == "$fixture/multidns-new.bin" ]]
echo "PASS: newest eligible server ELF selected; non-server, wrong architecture, writable file, symlink, and archive rejected"
