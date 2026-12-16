#!/usr/bin/env bash
# Plume 离线与 CI 发版 OTA 产物与滚动差分生成器入口（macOS / Linux）。
# 直接委托纯 Go 工具 internal/infra/platform/ota/otagen 执行，遵循 GOWORK=off 与零临时文件落盘约定。
#
# 用法示例：
#   bash scripts/release/gen_ota_artifacts.sh keygen
#   bash scripts/release/gen_ota_artifacts.sh pubkey
#   bash scripts/release/gen_ota_artifacts.sh release -version 0.1.1 -os darwin -arch arm64 -src build/darwin-arm64/Plume.app -out-dir dist-release -base-url https://github.com/wJiaaa/plume/releases/download/v0.1.1 -github-repo wJiaaa/plume -prev-count 3

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

if [ -n "${PLUME_OTAGEN_BIN:-}" ] && [ -x "$PLUME_OTAGEN_BIN" ]; then
	exec "$PLUME_OTAGEN_BIN" "$@"
fi
cd "$REPO_ROOT"
exec env GOWORK=off CGO_ENABLED=0 go run ./internal/infra/platform/ota/otagen "$@"
