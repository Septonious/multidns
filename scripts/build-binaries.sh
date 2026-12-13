#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
dest="${1:-build/bundle}"
mkdir -p "$dest"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOAMD64=v1 go build -mod=readonly \
  -buildvcs=false -trimpath -ldflags='-s -w' \
  -o "$dest/multidns-server-linux-amd64" ./cmd/server
