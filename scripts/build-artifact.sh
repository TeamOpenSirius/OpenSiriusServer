#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

OUT_DIR="${OUT_DIR:-dist}"
BIN_NAME="opensirius-server-linux-amd64"
mkdir -p "$OUT_DIR"

echo "[build-artifact] vetting..."
go vet ./...

echo "[build-artifact] building Linux x64 binary ($OUT_DIR/$BIN_NAME)..."
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" -o "$OUT_DIR/$BIN_NAME" ./cmd/server

if command -v sha256sum >/dev/null 2>&1; then
  (cd "$OUT_DIR" && sha256sum "$BIN_NAME" > "${BIN_NAME}.sha256")
  echo "[build-artifact] checksum: $OUT_DIR/${BIN_NAME}.sha256"
fi

echo "[build-artifact] done: $ROOT_DIR/$OUT_DIR/$BIN_NAME"
