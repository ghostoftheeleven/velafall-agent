#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
raw="$(tr -d '[:space:]' < VERSION)"
if ! [[ "$raw" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "VERSION должен быть в формате X.Y.Z, сейчас: $raw" >&2
  exit 1
fi
version="v$raw"
mkdir -p "dist/$version"
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -ldflags "-X main.agentRelease=$version" -trimpath -buildvcs=false -o "dist/$version/linux-$arch" .
  CGO_ENABLED=0 GOOS=windows GOARCH="$arch" go build -ldflags "-X main.agentRelease=$version" -trimpath -buildvcs=false -o "dist/$version/windows-$arch.exe" .
done
