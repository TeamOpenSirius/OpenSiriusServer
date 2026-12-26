#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

CONFIG_PATH="${1:-${CONFIG_PATH:-config.yaml}}"
echo "[run-dev] starting OpenSiriusServer with config: $CONFIG_PATH"
exec go run ./cmd/server -config "$CONFIG_PATH"
