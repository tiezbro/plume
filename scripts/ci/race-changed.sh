#!/usr/bin/env bash
# Plume 定向竞态校验脚本：
# 仅对本次改动涉及的 pkg/ 与 internal/ 子包（或显式传入的包路径）并发执行 go test -race，
# 避免每次小改动都重跑全仓 135 个包的竞态编译与测试。
# 环境变量：
#   PLUME_FAST_BASE          比较基线（默认 origin/mygo）
#   PLUME_NO_CACHE=1         禁用 Go 测试缓存（追加 -count=1）
#   PLUME_NO_LOCK=1          跳过本机跨会话排队槽
#   PLUME_RACE_INCLUDE_SHELL=1  若改动含 internal/app/shell，是否纳入 -race（默认跳过重 UI 壳包）
#   PLUME_TEST_P             并发包数（默认按 CPU 核数保守计算）

set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
cd "$REPO_ROOT"

if [ -z "${CI:-}" ] && [ "${PLUME_NO_LOCK:-0}" != "1" ] && [ "${PLUME_SLOT_HELD:-0}" != "1" ]; then
	exec python3 "$REPO_ROOT/scripts/ci/lib/run_with_slot.py" \
		--mode shared --label race-changed -- \
		bash "$REPO_ROOT/scripts/ci/race-changed.sh" ${1+"$@"}
fi

export GOWORK=off
BASE_REF="${PLUME_FAST_BASE:-origin/mygo}"

detect_cpus() {
	if command -v sysctl >/dev/null 2>&1; then
		sysctl -n hw.ncpu 2>/dev/null || echo 4
	elif command -v nproc >/dev/null 2>&1; then
		nproc 2>/dev/null || echo 4
	else
		echo 4
	fi
}

CPUS="$(detect_cpus)"
DEFAULT_P=$(( CPUS / 4 ))
[ "$DEFAULT_P" -lt 2 ] && DEFAULT_P=2
[ "$DEFAULT_P" -gt 4 ] && DEFAULT_P=4
TEST_P="${PLUME_TEST_P:-$DEFAULT_P}"
if [ -z "${CI:-}" ]; then
	export GOMAXPROCS="${GOMAXPROCS:-4}"
fi

race_flags=("-trimpath=false" "-race" "-p" "$TEST_P")
if [ "${PLUME_NO_CACHE:-0}" = "1" ] || [ -n "${CI:-}" ]; then
	race_flags+=("-count=1")
fi

# 支持显式传入包路径参数，例如：bash scripts/ci/race-changed.sh ./internal/plugin/...
if [ "$#" -gt 0 ]; then
	echo "==> 定向竞态测试（显式包范围，-p ${TEST_P}）：$*"
	go test "${race_flags[@]}" "$@"
	exit 0
fi

changed_files=""
if git rev-parse --verify --quiet "$BASE_REF" >/dev/null 2>&1; then
	mb="$(git merge-base "$BASE_REF" HEAD 2>/dev/null || true)"
	if [ -n "$mb" ]; then
		changed_files+="$(git diff --name-only "$mb"..HEAD)"$'\n'
	fi
fi
changed_files+="$(git diff --name-only HEAD)"$'\n'
changed_files+="$(git ls-files --others --exclude-standard)"$'\n'

internal_pkgs=()
pkg_subpkgs=()
skipped_shell=0

while IFS= read -r f; do
	[ -z "$f" ] && continue
	case "$f" in
		*/testdata/*)
			;;
		internal/app/shell/*.go)
			dir="./$(dirname "$f")"
			if [ "$dir" = "./internal/app/shell" ]; then
				if [ "${PLUME_RACE_INCLUDE_SHELL:-0}" = "1" ]; then
					if [[ ! " ${internal_pkgs[*]-} " == *" $dir "* ]]; then
						internal_pkgs+=("$dir")
					fi
				else
					skipped_shell=1
				fi
			elif compgen -G "${dir#./}/*.go" >/dev/null && [[ ! " ${internal_pkgs[*]-} " == *" $dir "* ]]; then
				internal_pkgs+=("$dir")
			fi
			;;
		internal/*.go|internal/*/*.go|internal/*/*/*.go|internal/*/*/*/*.go|internal/*/*/*/*/*.go|internal/*/*/*/*/*/*.go)
			dir="./$(dirname "$f")"
			if compgen -G "${dir#./}/*.go" >/dev/null && [[ ! " ${internal_pkgs[*]-} " == *" $dir "* ]]; then
				internal_pkgs+=("$dir")
			fi
			;;
		pkg/*/*.go)
			sub="./$(dirname "${f#pkg/}")"
			if compgen -G "pkg/${sub#./}/*.go" >/dev/null && [[ ! " ${pkg_subpkgs[*]-} " == *" $sub "* ]]; then
				pkg_subpkgs+=("$sub")
			fi
			;;
	esac
done <<< "$changed_files"

if [ "${#pkg_subpkgs[@]}" -eq 0 ] && [ "${#internal_pkgs[@]}" -eq 0 ]; then
	if [ "$skipped_shell" -eq 1 ]; then
		echo "OK  仅检测到 internal/app/shell 改动，已跳过其 -race（如需包含请设 PLUME_RACE_INCLUDE_SHELL=1）。"
	else
		echo "OK  未检测到 internal/ 或 pkg/ Go 子包改动，跳过定向竞态测试。"
	fi
	exit 0
fi

pids=()
names=()

if [ "${#pkg_subpkgs[@]}" -gt 0 ]; then
	echo "==> [pkg] 定向竞态测试：${pkg_subpkgs[*]}"
	(cd pkg && go test "${race_flags[@]}" "${pkg_subpkgs[@]}") &
	pids+=("$!")
	names+=("pkg-race")
fi

if [ "${#internal_pkgs[@]}" -gt 0 ]; then
	echo "==> [root] 定向竞态测试（${#internal_pkgs[@]} 个改动包，-p ${TEST_P}）"
	go test "${race_flags[@]}" "${internal_pkgs[@]}" &
	pids+=("$!")
	names+=("root-race")
fi

rc=0
for i in "${!pids[@]}"; do
	if ! wait "${pids[$i]}"; then
		echo "FAIL: ${names[$i]} 未通过" >&2
		rc=1
	fi
done

if [ "$rc" -ne 0 ]; then
	exit "$rc"
fi

if [ "$skipped_shell" -eq 1 ]; then
	echo "NOTE 已跳过 internal/app/shell 的 -race（按需可设 PLUME_RACE_INCLUDE_SHELL=1）。"
fi
echo "race-changed: 定向竞态测试全部通过。"
