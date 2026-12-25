#!/bin/sh
set -eu

cd "$(dirname "$0")"

if [ "$(go env GOOS)" != "darwin" ] || [ "$(go env GOARCH)" != "arm64" ]; then
  printf 'error: this script builds only for native Darwin/arm64; got %s/%s\n' \
    "$(go env GOOS)" "$(go env GOARCH)" >&2
  exit 1
fi

export CGO_ENABLED=1

printf 'toolchain: '
go version
printf 'target: %s/%s, CGO_ENABLED=%s\n' \
  "$(go env GOOS)" "$(go env GOARCH)" "$(go env CGO_ENABLED)"

go test ./...
go vet ./...

mkdir -p build
artifact=build/idle-overflow-darwin-arm64.so
go build -trimpath=true -buildmode=plugin -o "$artifact" .

go version -m "$artifact"
if command -v shasum >/dev/null 2>&1; then
  shasum -a 256 "$artifact"
elif command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$artifact"
fi

printf 'built %s\n' "$artifact"
printf 'target-host plugin.Open/Bifrost loader verification is still required\n'
