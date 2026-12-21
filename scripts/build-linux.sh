#!/usr/bin/env bash
set -euo pipefail

root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
architecture="${GOARCH:-amd64}"
output="${OUTPUT:-$root_dir/build/sunapi_linux_${architecture}}"

command -v npm >/dev/null || { echo "npm is required" >&2; exit 1; }
command -v go >/dev/null || { echo "Go is required" >&2; exit 1; }

cd "$root_dir/front"
npm ci
npm run build

cd "$root_dir"
rm -rf backend/internal/sunstatic/dist/*
mkdir -p backend/internal/sunstatic/dist "$(dirname "$output")"
cp -a front/dist/. backend/internal/sunstatic/dist/

cd "$root_dir/backend"
CGO_ENABLED=0 GOOS=linux GOARCH="$architecture" go build \
  -trimpath \
  -ldflags "-s -w" \
  -o "$output" \
  ./cmd/sunapi
chmod 0755 "$output"
printf 'Built %s\n' "$output"
