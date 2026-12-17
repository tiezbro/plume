#!/usr/bin/env bash
# 检查手写生产 Go 文件的 650 行硬上限。

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

if [ -n "${PLUME_CHECK_ROOT:-}" ]; then
	REPO_ROOT="$PLUME_CHECK_ROOT"
else
	REPO_ROOT="$(git rev-parse --show-toplevel)"
fi

python3 "$SCRIPT_DIR/lib/check_file_size.py" "$REPO_ROOT"
