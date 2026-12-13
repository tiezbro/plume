#!/usr/bin/env bash
# 校验 Plume 双模块（根 module plume + 独立纯标准库契约模块 pkg/）与外部夹具的生产依赖边界。
# 遵循两级默认拒绝门禁（Tier A 精确白名单 + 双向紧致；Tier B 显式跨域规则 + 同域 DAG），
# 默认对 Darwin/Linux/Windows 三端执行限流并发 go list 采集（去重后仅 14 条 go list）与按平台独立断言；
# 传 --host-only 时仅检查当前宿主平台（6 条 go list，供日常 check-fast.sh 极速闭环使用，三端全量留到推送前 make check 与 CI）。
# 兼容 macOS 默认 Bash 3.2 与 Linux Bash，显式 GOWORK=off，绝不吞退出码与空输出。

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

HOST_ONLY=0
PY_EXTRA_ARGS=()
for arg in ${1+"$@"}; do
	case "$arg" in
		--host-only)
			HOST_ONLY=1
			;;
		*)
			PY_EXTRA_ARGS+=("$arg")
			;;
	esac
done

if [ -n "${PLUME_CHECK_ROOT:-}" ]; then
	REPO_ROOT="$PLUME_CHECK_ROOT"
else
	REPO_ROOT="$(git rev-parse --show-toplevel)"
fi

if [ ! -f "$REPO_ROOT/go.mod" ] || [ ! -f "$REPO_ROOT/pkg/go.mod" ]; then
	echo "FAIL: 未找到根 go.mod 或 pkg/go.mod（root=${REPO_ROOT}）" >&2
	exit 1
fi

FIXTURE_DIR="$REPO_ROOT/internal/plugin/host/testdata/external"
if [ ! -f "$FIXTURE_DIR/go.mod" ]; then
	echo "FAIL: 缺少外部夹具模块 $FIXTURE_DIR/go.mod" >&2
	exit 1
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/plume-check-imports.XXXXXX")"
cleanup() {
	local rc=$?
	rm -rf "$TMP_DIR"
	return "$rc"
}
trap cleanup EXIT

detect_import_jobs() {
	if [ -n "${PLUME_IMPORTS_JOBS:-}" ]; then
		echo "$PLUME_IMPORTS_JOBS"
		return
	fi
	echo 4
}

detect_host_os() {
	local goos=""
	goos="$(GOWORK=off go env GOOS 2>/dev/null || true)"
	case "$goos" in
		darwin|linux|windows)
			echo "$goos"
			return
			;;
	esac
	case "$(uname -s 2>/dev/null || echo darwin)" in
		Darwin) echo darwin ;;
		Linux) echo linux ;;
		*) echo darwin ;;
	esac
}

if [ "$HOST_ONLY" -eq 1 ]; then
	HOST_OS="$(detect_host_os)"
	TARGET_OSES=("$HOST_OS")
	PY_EXTRA_ARGS+=("--no-strict-matrix")
else
	TARGET_OSES=(darwin linux windows)
fi

MAX_JOBS="$(detect_import_jobs)"
pids=()
err_msgs=()
out_files=()
empty_msgs=()
list_failed=0

wait_checked() {
	local pid="$1"
	local err_msg="$2"
	local out_file="${3:-}"
	local empty_msg="${4:-}"
	if ! wait "$pid"; then
		echo "FAIL: $err_msg" >&2
		return 1
	fi
	if [ -n "$out_file" ] && [ ! -s "$out_file" ]; then
		echo "FAIL: $empty_msg" >&2
		return 1
	fi
	return 0
}

flush_jobs() {
	if [ -z "${pids+x}" ]; then
		return 0
	fi
	local i
	for i in "${!pids[@]}"; do
		wait_checked "${pids[$i]}" "${err_msgs[$i]}" "${out_files[$i]}" "${empty_msgs[$i]}" || list_failed=1
	done
	pids=()
	err_msgs=()
	out_files=()
	empty_msgs=()
}

record_job() {
	pids+=("$1")
	err_msgs+=("$2")
	out_files+=("$3")
	empty_msgs+=("$4")
	if [ "${#pids[@]}" -ge "$MAX_JOBS" ]; then
		flush_jobs
	fi
}

# 每平台仅采集 4 条无冗余 go list（pkg_pkgs / clean_deps / e2e_deps 均直接由对应 JSON 完整派生）。
for target_os in "${TARGET_OSES[@]}"; do
	out="$TMP_DIR/root-pkgs-${target_os}.json"
	(cd "$REPO_ROOT" && GOFLAGS="" GOOS="$target_os" GOWORK=off go list -json ./... >"$out") &
	record_job "$!" \
		"根模块 GOOS=${target_os} GOFLAGS=\"\" go list -json ./... 执行失败，拒绝放行。" \
		"$out" \
		"根模块 GOOS=${target_os} GOFLAGS=\"\" go list -json ./... 输出为空。"

	out="$TMP_DIR/pkg-deps-${target_os}.json"
	(cd "$REPO_ROOT/pkg" && GOOS="$target_os" GOWORK=off go list -deps -json ./... >"$out") &
	record_job "$!" \
		"pkg/ 模块 GOOS=${target_os} go list -deps -json ./... 执行失败，拒绝放行。" \
		"$out" \
		"pkg/ 模块 GOOS=${target_os} go list -deps -json ./... 输出为空。"

	out="$TMP_DIR/pluginhost-deps-${target_os}.json"
	(cd "$REPO_ROOT" && GOOS="$target_os" GOWORK=off go list -deps -json ./internal/plugin/host/... >"$out") &
	record_job "$!" \
		"internal/plugin/host/... GOOS=${target_os} go list -deps -json 执行失败，拒绝放行。" \
		"$out" \
		"internal/plugin/host/... GOOS=${target_os} go list -deps -json 输出为空。"

	out="$TMP_DIR/root-e2e-${target_os}.json"
	(cd "$REPO_ROOT" && GOFLAGS="" GOOS="$target_os" GOWORK=off go list -tags=e2e -json . >"$out") &
	record_job "$!" \
		"根包 GOOS=${target_os} GOFLAGS=\"\" go list -tags=e2e -json . 执行失败，拒绝放行。" \
		"$out" \
		"根包 GOOS=${target_os} GOFLAGS=\"\" go list -tags=e2e -json . 输出为空。"
done

PKG_MODS="$TMP_DIR/pkg-mods.txt"
(cd "$REPO_ROOT/pkg" && GOWORK=off go list -m all >"$PKG_MODS") &
record_job "$!" \
	"pkg/ 模块 go list -m all 执行失败，拒绝放行。" \
	"$PKG_MODS" \
	"pkg/ 模块 go list -m all 输出为空。"

FIXTURE_DEPS_JSON="$TMP_DIR/fixture-deps.json"
(cd "$FIXTURE_DIR" && GOWORK=off go list -deps -json ./... >"$FIXTURE_DEPS_JSON") &
record_job "$!" \
	"外部夹具 go list -deps -json ./... 执行失败，拒绝放行。" \
	"$FIXTURE_DEPS_JSON" \
	"外部夹具 go list -deps -json ./... 输出为空。"

flush_jobs

if [ "$list_failed" -ne 0 ]; then
	exit 1
fi

PRIMARY_OS="${TARGET_OSES[0]}"
PY_CMD=(
	python3 "$SCRIPT_DIR/lib/check_imports.py"
	"$TMP_DIR/root-pkgs-${PRIMARY_OS}.json"
	"-"
	"$TMP_DIR/pkg-deps-${PRIMARY_OS}.json"
	"$PKG_MODS"
	"$TMP_DIR/pluginhost-deps-${PRIMARY_OS}.json"
	"$FIXTURE_DEPS_JSON"
	"-"
	"-"
	"$TMP_DIR/root-e2e-${PRIMARY_OS}.json"
	"--derive-from-json"
)

if [ "${#TARGET_OSES[@]}" -gt 1 ]; then
	for target_os in "${TARGET_OSES[@]:1}"; do
		PY_CMD+=(
			"--extra-root-json" "$TMP_DIR/root-pkgs-${target_os}.json"
			"--extra-pkg-deps" "$TMP_DIR/pkg-deps-${target_os}.json"
			"--extra-host-deps" "$TMP_DIR/pluginhost-deps-${target_os}.json"
			"--extra-e2e-root-json" "$TMP_DIR/root-e2e-${target_os}.json"
		)
	done
fi

if [ -n "${PY_EXTRA_ARGS+x}" ]; then
	PY_CMD+=("${PY_EXTRA_ARGS[@]}")
fi

"${PY_CMD[@]}"
