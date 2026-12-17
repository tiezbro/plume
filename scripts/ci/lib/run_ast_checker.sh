#!/usr/bin/env bash
# 编译并运行 Go AST 检查器，按模板内容复用私有缓存。

set -euo pipefail

if [ "$#" -lt 2 ]; then
	echo "FAIL: run_ast_checker.sh 参数不足，用法: run_ast_checker.sh <bin-prefix> <tmpl-path> [checker-args...]" >&2
	exit 2
fi

BIN_PREFIX="$1"
SRC_TMPL="$2"
shift 2

if [ ! -f "$SRC_TMPL" ]; then
	echo "FAIL: 缺少 AST 门禁源码模板: ${SRC_TMPL}" >&2
	exit 1
fi

if command -v shasum >/dev/null 2>&1; then
	HASH="$(shasum -a 256 "$SRC_TMPL" | awk '{print substr($1,1,16)}')"
else
	HASH="$(sha256sum "$SRC_TMPL" | awk '{print substr($1,1,16)}')"
fi

stat_mode() {
	local p="$1"
	local m=""
	if m="$(stat -f '%Lp' "$p" 2>/dev/null)"; then
		printf '%s' "$m"
		return 0
	fi
	if m="$(stat -c '%a' "$p" 2>/dev/null)"; then
		printf '%s' "$m"
		return 0
	fi
	return 1
}

is_safe_private_dir() {
	local dir="$1"
	[ -d "$dir" ] && [ ! -L "$dir" ] && [ -O "$dir" ] || return 1
	local mode
	mode="$(stat_mode "$dir")" || return 1
	[ "$mode" = "700" ]
}

is_safe_private_bin() {
	local file="$1"
	[ -f "$file" ] && [ ! -L "$file" ] && [ -O "$file" ] && [ -x "$file" ] || return 1
	local mode
	mode="$(stat_mode "$file")" || return 1
	[ "$mode" = "700" ]
}

# 优先使用用户私有 0700 缓存目录（绝不信任共享 /tmp 下的可预测路径或符号链接目录）；
# 若目录属主/权限/符号链接核验不通过，则自动退化为进程私有 mktemp -d 编译执行后立即清理。
CACHE_DIR=""
if [ -n "${XDG_CACHE_HOME:-}" ]; then
	if [ ! -L "${XDG_CACHE_HOME}" ]; then
		CACHE_DIR="${XDG_CACHE_HOME}/plume-ci-ast"
	fi
elif [ -n "${HOME:-}" ] && [ -d "${HOME}" ] && [ ! -L "${HOME}" ] && [ -w "${HOME}" ]; then
	CACHE_DIR="${HOME}/.cache/plume-ci-ast"
fi

USE_CACHE=0
if [ -n "$CACHE_DIR" ]; then
	if [ ! -e "$CACHE_DIR" ] && [ ! -L "$CACHE_DIR" ]; then
		(umask 077 && mkdir -p "$CACHE_DIR" && chmod 0700 "$CACHE_DIR") 2>/dev/null || true
	fi
	if is_safe_private_dir "$CACHE_DIR"; then
		USE_CACHE=1
	fi
fi

if [ "$USE_CACHE" -eq 1 ]; then
	BIN="${CACHE_DIR}/${BIN_PREFIX}-${HASH}"
	if ! is_safe_private_bin "$BIN"; then
		BUILD_TMP="$(umask 077 && mktemp -d "${CACHE_DIR}/build.XXXXXX")"
		trap 'rm -rf "$BUILD_TMP"' EXIT
		cp "$SRC_TMPL" "${BUILD_TMP}/main.go"
		(
			cd "$BUILD_TMP"
			GOWORK=off CGO_ENABLED=0 go build -o "${BUILD_TMP}/checker" ./main.go
		)
		chmod 0700 "${BUILD_TMP}/checker"
		mv -f "${BUILD_TMP}/checker" "$BIN"
		rm -rf "$BUILD_TMP"
		trap - EXIT
	fi
	if is_safe_private_bin "$BIN"; then
		exec "$BIN" "$@"
	fi
fi

# 兜底：无可用安全用户缓存目录时，在 mktemp -d 进程私有 0700 目录编译并执行（仍复用 Go 原生 GOCACHE）。
RUN_TMP="$(umask 077 && mktemp -d "${TMPDIR:-/tmp}/plume-ast-run.XXXXXX")"
trap 'rm -rf "$RUN_TMP"' EXIT
cp "$SRC_TMPL" "${RUN_TMP}/main.go"
(
	cd "$RUN_TMP"
	GOWORK=off CGO_ENABLED=0 go build -o "${RUN_TMP}/checker" ./main.go
)
chmod 0700 "${RUN_TMP}/checker"
"${RUN_TMP}/checker" "$@"
