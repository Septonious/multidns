#!/usr/bin/env bash
# Build the two field targets in isolation from historical dist/ binaries.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${ANDROID_HOME:?Set ANDROID_HOME to the Android SDK}"
tools="$ANDROID_HOME/build-tools/35.0.0"
mkdir -p build
work=$(mktemp -d "$PWD/build/bundle.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
server=multidns-server-linux-amd64
apk=multidns-arm64-v8a-debug.apk

bash scripts/build-binaries.sh "$work"
version=$("$work/$server" -version)
[[ $version =~ ^[0-9][A-Za-z0-9.-]*$ ]] || { echo "Invalid server version" >&2; exit 1; }
go version -m "$work/$server" | grep -Fx $'\tbuild\tGOARCH=amd64'
go version -m "$work/$server" | grep -Fx $'\tbuild\tGOOS=linux'

ANDROID_PACKAGE_ONLY=1 bash scripts/build-android.sh
install -m 0644 android/app/build/outputs/apk/debug/app-debug.apk "$work/$apk"
chmod 0755 "$work/$server"
"$tools/apksigner" verify --verbose "$work/$apk"
"$tools/zipalign" -c -P 16 4 "$work/$apk"
badging=$("$tools/aapt" dump badging "$work/$apk")
grep -F "versionName='$version'" <<<"$badging"
grep -Fx "native-code: 'arm64-v8a'" <<<"$badging"

name="multidns-$version-amd64-arm64-v8a.zip"
# Start with a new ZIP every time. Preserve the executable bit and omit directories.
(
  cd "$work"
  zip -q -X "$name" "$server" "$apk"
  unzip -tq "$name"
  [[ $(unzip -Z1 "$name") == "$server"$'\n'"$apk" ]]
)
mv -f "$work/$name" "build/$name"
sha256sum "build/$name"
if [[ -n ${GITHUB_OUTPUT:-} ]]; then
  echo "archive=build/$name" >> "$GITHUB_OUTPUT"
fi
