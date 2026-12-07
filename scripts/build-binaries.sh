#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p dist
for arch in amd64 arm64; do
 for command in server client scanner; do
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -buildvcs=false -trimpath -ldflags='-s -w' -o "dist/multidns-$command-linux-$arch" "./cmd/$command"
 done
done
install -m 0755 deploy/multidns dist/multidns
cp docs/SERVER_MANAGEMENT.md dist/SERVER_MANAGEMENT.md
cd dist
sha256sum multidns multidns-* > SHA256SUMS
