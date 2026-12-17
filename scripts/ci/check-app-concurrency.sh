#!/usr/bin/env bash
# 基于 Go AST 检查 internal/app/** 架构与并发所有权红线（8 条硬规则，零盲区）：
#   1. 禁止包级 UI 指针键（含 import 别名、命名 map 类型与嵌套结构体包装键）外挂 map，
#      及任意位置 map[*state.App/frame.Controller/Registry]（不误报包级函数值内的局部 map）；
#   2. 覆盖全 internal/app/**（含 state 与 shell 子包）严禁白名单外私加 sync.Mutex/RWMutex
#      （含类型别名、多字段同声明、new(sync.Mutex)）、严禁 uiMu/prefsMu/syncersMu 或新增包级锁；
#   3. 独立拦截 sync.Cond 值/指针声明与 sync.NewCond 调用（须用 internal/infra/storage/actor）；
#   4. 后台 go func / Spawn / AfterFunc 沿实际调用链追踪局部闭包、同包函数与方法接收者，
#      严禁在受控 UI 调度器回调外越界读写 *state.App / *state.SessionView 等 UI 字段或调 Prefs().Load/Save；
#   5. 强制校验关键包、state.App 及六项受保护核心字段（CurrentID / Sessions / Views / Draft / History / HistoryIdx）命中：
#      禁止匿名嵌入与回添 Bus，禁止五大垂直业务域生产结构体持有 state.App / *state.App，
#      将 CurrentID / Sessions / Views / Draft / History / HistoryIdx 生产写入收敛至 state 授权原语（含别名、子切片、标准库原地操作与同包回调/辅助追踪），
#      将 ReplaceSessionList 生产调用与方法值严格限制于 shell.Run 与 sessionctl.(*Controller).ReloadSessions，
#      并对 state.App 新增共享字段输出非阻断 WARN [APP_FIELD] 提醒；
#   6. 生产与测试严禁回添 ensureBus / EnsureCollabRuntime / RenderPopout；
#   7. 严禁回添 shell/compat_*_test.go、compat_bridge_* / compat_state_* 文件及 shell/*_test.go 裸 &app{}；
#   8. 按变量对象/作用域与控制流逐调用点校验 DispatchFn() 判空，禁止直接 DispatchFn()() 或以 HasDispatch/同名遮蔽掩盖。
#
# 环境变量：
#   PLUME_CHECK_ROOT          指定待检查仓库根目录（默认 git 顶层，支持临时夹具隔离自测）
#   PLUME_APP_FIELD_BASE_REF  覆盖 state.App 新增字段提醒的 Git 基线引用（默认本地 HEAD、CI 下 HEAD^1）
# 参数：
#   (无参数)          对 PLUME_CHECK_ROOT 执行全量 AST 架构与并发门禁校验
#   --self-test       运行 8 条红线的独立单责正反例夹具自测套件
#   -h, --help        显示用法说明

set -euo pipefail

usage() {
	cat <<'EOF'
用法: scripts/ci/check-app-concurrency.sh [--self-test | -h | --help]

参数:
  (无参数)      对仓库（或 PLUME_CHECK_ROOT）执行 Go AST 架构与并发红线扫描
  --self-test   运行全部正反例临时夹具自测矩阵
  -h, --help    显示本帮助信息
EOF
}

MODE="check"
if [ "$#" -gt 1 ]; then
	echo "FAIL: 参数过多（仅允许 0 或 1 个参数）：$*" >&2
	usage >&2
	exit 2
elif [ "$#" -eq 1 ]; then
	case "$1" in
		--self-test)
			MODE="self-test"
			;;
		-h|--help)
			usage
			exit 0
			;;
		*)
			echo "FAIL: 未知参数：$1" >&2
			usage >&2
			exit 2
			;;
	esac
fi

REPO_ROOT="$(git rev-parse --show-toplevel)"
SRC_TMPL="${REPO_ROOT}/scripts/ci/lib/app_concurrency_ast.go.tmpl"
CHECK_ROOT="${PLUME_CHECK_ROOT:-${REPO_ROOT}}"

if [ "$MODE" = "self-test" ]; then
	exec python3 "${REPO_ROOT}/scripts/ci/lib/test_app_concurrency.py" "${REPO_ROOT}"
fi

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

# 优先使用用户私有 0700 缓存目录（绝不信任共享 /tmp 下的可预测路径）；
# 若目录属主/权限/符号链接核验不通过，则自动退化为进程私有 mktemp -d 编译执行后立即清理。
CACHE_DIR=""
if [ -n "${XDG_CACHE_HOME:-}" ]; then
	CACHE_DIR="${XDG_CACHE_HOME}/plume-ci-ast"
elif [ -n "${HOME:-}" ] && [ -d "${HOME}" ] && [ -w "${HOME}" ]; then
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
	BIN="${CACHE_DIR}/app-concurrency-ast-${HASH}"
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
		exec "$BIN" -root "$CHECK_ROOT"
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
"${RUN_TMP}/checker" -root "$CHECK_ROOT"
