#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

mkdir -p dist
echo "[build-dev] running go vet..."
go vet ./...

echo "[build-dev] building local dev binary..."
go build -o dist/opensirius-server ./cmd/server
echo "[build-dev] done: $ROOT_DIR/dist/opensirius-server"
