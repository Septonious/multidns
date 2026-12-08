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
if [ -f docs/REV3_RC1.md ]; then cp docs/REV3_RC1.md dist/; fi
if [ -f docs/REV3_RC2.md ]; then cp docs/REV3_RC2.md dist/; fi
if [ -f docs/REV3_RC3.md ]; then cp docs/REV3_RC3.md dist/; fi
if [ -f docs/REV3_RC4.md ]; then cp docs/REV3_RC4.md dist/; fi
if [ -f docs/REV3_RC5.md ]; then cp docs/REV3_RC5.md dist/; fi
if [ -f docs/REV3_RC6.md ]; then cp docs/REV3_RC6.md dist/; fi
if [ -f docs/REV3_RC7.md ]; then cp docs/REV3_RC7.md dist/; fi
if [ -f docs/REV3_RC8.md ]; then cp docs/REV3_RC8.md dist/; fi
if [ -f docs/REV3_RC9.md ]; then cp docs/REV3_RC9.md dist/; fi
if [ -f examples/profile-rev3.json ]; then cp examples/profile-rev3.json dist/; fi
git rev-parse HEAD > dist/SOURCE_COMMIT
cd dist
sha256sum multidns multidns-* SOURCE_COMMIT > SHA256SUMS
