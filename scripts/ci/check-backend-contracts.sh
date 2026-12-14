#!/usr/bin/env bash
# 基于 Go AST 检查 Plume 后端内核、统一数据层与纯血 MyGo 1.0 单轨架构契约（7 条精确规则 B1–B7 + 双向棘轮基线）：
#   B1 零双轨结构体：禁止 pkg/**、internal/** 任意 struct 同名字段对 X + XFunc/XFn/XReader 或 X + XFor；全仓零白名单；
#   B2 零裸持久化写盘：禁止 internal/{infra,core,plugin,app}/** 裸调 os.WriteFile( / os.Rename(；精确白名单仅限 atomicfile、用户工作区文件操作、用户显式另存导出与 documents/sqlite.go 预览沙箱拷贝；
#   B3 SQLite 唯一引擎底座：禁止 internal/** 直调 sqlite.Open( 或散写 PRAGMA SQL；精确白名单仅限 infra/storage/sqlitedb/**、plugin/builtin/documents/sqlite.go；
#   B4 零旧世代兼容符号：拦截 IsLegacyPrimaryPane、MapLegacy、PlanReport、SynthesizePlanReport、DomainAll 与 *_legacy*.go / legacy_import* 文件；无白名单；
#   B5 doc.go 纯净度与包注释全覆盖：pkg/**、internal/** 每个非生成生产包须含紧邻 package 的 GoDoc；任何 doc.go 的 ast.File.Decls 必须为 0；
#   B6 L3 本地化单一事实源：禁止 internal/app/** 定义含 >=15 个 string 字段的 Labels 结构体或 pickExtText 内联双语函数；
#   B7 UI 构建函数零值传 Palette：禁止 internal/{ui,app}/**（排除 tokens/theme/**）UI 构建函数签名接收静态值参数 theme.Palette；精确豁免纯离屏计算函数。
#
# 环境变量：
#   PLUME_CHECK_ROOT                  指定待检查仓库根目录（默认 git 顶层，支持临时夹具隔离自测）
#   PLUME_BACKEND_CONTRACTS_BASELINE  显式覆盖双向棘轮基线文件路径
# 参数：
#   (无参数)                          按双向棘轮基线执行校验（实际 > 基线或新文件违规 FAIL；实际 < 基线/清零/过期同样 FAIL）
#   --self-test                       运行 B1–B7 全规则正反例、白名单与双向棘轮自测矩阵
#   --no-baseline                     忽略基线执行全仓零容忍检查（有违规退出 1）
#   --report                          忽略基线输出完整违规明细与按规则/垂直域汇总统计（退出 0）
#   --summary-only                    配合 --report 仅输出汇总统计与 Top 25 重灾文件
#   --update-baseline                 按当前扫描结果重新生成字典序稳定的双向棘轮基线文件
#   -h, --help                        显示用法说明

set -euo pipefail

usage() {
	cat <<'EOF'
用法: scripts/ci/check-backend-contracts.sh [选项]

选项:
  (无参数)              按双向棘轮基线对仓库（或 PLUME_CHECK_ROOT）执行 Go AST 后端与单轨契约校验
  --self-test           运行全部 B1–B7 正反例、白名单及双向棘轮基线自测矩阵
  --no-baseline         忽略基线执行全仓扫描（存在违规返回非 0）
  --report              忽略基线输出完整违规明细、分规则/分域分布与 Top 25 文件（退出 0）
  --summary-only        仅配合 --report 使用，跳过逐行明细只输出汇总统计与 Top 文件
  --update-baseline     重新生成字典序稳定的 scripts/ci/backend-contracts-baseline.txt
  -h, --help            显示本帮助信息
EOF
}

MODE="check"
SUMMARY_ONLY=0

while [ "$#" -gt 0 ]; do
	case "$1" in
		--self-test)
			if [ "$MODE" != "check" ]; then
				echo "FAIL: 选项互斥：$1 不能与 --${MODE} 同时使用" >&2
				usage >&2
				exit 2
			fi
			MODE="self-test"
			;;
		--no-baseline)
			if [ "$MODE" != "check" ]; then
				echo "FAIL: 选项互斥：$1 不能与 --${MODE} 同时使用" >&2
				usage >&2
				exit 2
			fi
			MODE="no-baseline"
			;;
		--report)
			if [ "$MODE" != "check" ]; then
				echo "FAIL: 选项互斥：$1 不能与 --${MODE} 同时使用" >&2
				usage >&2
				exit 2
			fi
			MODE="report"
			;;
		--update-baseline)
			if [ "$MODE" != "check" ]; then
				echo "FAIL: 选项互斥：$1 不能与 --${MODE} 同时使用" >&2
				usage >&2
				exit 2
			fi
			MODE="update-baseline"
			;;
		--summary-only)
			SUMMARY_ONLY=1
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
	shift
done

if [ "$SUMMARY_ONLY" -eq 1 ] && [ "$MODE" != "report" ]; then
	echo "FAIL: --summary-only 仅支持配合 --report 使用" >&2
	usage >&2
	exit 2
fi

REPO_ROOT="$(git rev-parse --show-toplevel)"
cd "$REPO_ROOT"

SRC_TMPL="${REPO_ROOT}/scripts/ci/lib/backend_contracts_ast.go.tmpl"
CHECK_ROOT="${PLUME_CHECK_ROOT:-${REPO_ROOT}}"

if [ -n "${PLUME_BACKEND_CONTRACTS_BASELINE:-}" ]; then
	BASELINE_PATH="${PLUME_BACKEND_CONTRACTS_BASELINE}"
else
	BASELINE_PATH="${CHECK_ROOT}/scripts/ci/backend-contracts-baseline.txt"
fi

if [ "$MODE" = "self-test" ]; then
	exec python3 "${REPO_ROOT}/scripts/ci/lib/test_backend_contracts.py" "${REPO_ROOT}"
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

ARGS=(-root "$CHECK_ROOT")
case "$MODE" in
	check)
		ARGS+=(-baseline "$BASELINE_PATH")
		;;
	no-baseline)
		ARGS+=(-no-baseline)
		;;
	report)
		ARGS+=(-report)
		if [ "$SUMMARY_ONLY" -eq 1 ]; then
			ARGS+=(-summary-only)
		fi
		;;
	update-baseline)
		ARGS+=(-update-baseline -baseline "$BASELINE_PATH")
		;;
esac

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
	BIN="${CACHE_DIR}/backend-contracts-ast-${HASH}"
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
		exec "$BIN" "${ARGS[@]}"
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
"${RUN_TMP}/checker" "${ARGS[@]}"
