#!/usr/bin/env bash
# 协作合并与推送前体检护栏：委托给 scripts/ci/lib/check_merge_parity.py 执行。
# 用法：
#   bash scripts/ci/check-merge-parity.sh [--strict] [--base origin/main]

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(git rev-parse --show-toplevel)"

python3 "$SCRIPT_DIR/lib/check_merge_parity.py" "$REPO_ROOT" ${1+"$@"}
