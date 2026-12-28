#!/usr/bin/env bash
# Builds the release archives into dist/. Usage: scripts/package.sh <version>
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:?the version is missing}

rm -rf dist
for arch in amd64 arm64; do
  name="quadkeeper_${version#v}_linux_$arch"
  mkdir -p "dist/$name"
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X github.com/blackdark-org/quadkeeper/internal/cli.version=$version" \
    -o "dist/$name/quadkeeper" ./cmd/quadkeeper
  cp -R LICENSE README.md packaging/systemd packaging/monitoring "dist/$name/"
  tar -C dist -czf "dist/$name.tar.gz" "$name"
  rm -r "dist/${name:?}"
done
cd dist
if command -v sha256sum >/dev/null; then sha256sum -- *.tar.gz; else shasum -a 256 -- *.tar.gz; fi >checksums.txt
