#!/usr/bin/env bash
# 基于 Go AST 检查 Plume UI/UX 设计系统组合规范（7 条精确规则 U1–U7 + 双向棘轮基线）：
#   U1 禁止裸 ui.ButtonBase(：范围 internal/{ui,app}/**；白名单 internal/ui/atoms/primitive/clickable_box.go、internal/ui/engines/markdown/image.go（独立 markdown.Theme）；
#   U2 禁止硬编码 style.Hex("...")：范围 internal/{ui,app}/**；白名单 tokens/{theme,codetheme,icons}/**、atoms/mascot/**、engines/markdown/syntax/theme.go（独立离线语法色板）；
#   U3 禁止裸 ui.Scroll(：范围 internal/{ui,app}/**；唯一白名单 internal/ui/atoms/layout/**；
#   U4 禁止 .Mask( 与 ClipPath(：范围 internal/{ui,app}/**；无白名单（零 ClipMask 铁律）；
#   U5 禁止对 ui.Element 链调用 .Selected(1-arg)：范围 internal/{ui,app}/**；排除 spec.Selected() 等 0 参回调与非元素 getter；
#   U6 禁止 internal/ui/** 字符串字面量中嵌入 Emoji（U+1F300..U+1FAFF、U+2600..U+27BF，自动排除注释）；白名单 markdown/syntax/**、markdown/diagram/math_symbols.go；
#   U7 禁止裸 ui.Dynamic(：范围 internal/**；唯一白名单 internal/app/state/kit/overlay.go（允许 ui.DynamicOn / s.Dynamic / ui.Show）。
#
# 环境变量：
#   PLUME_CHECK_ROOT          指定待检查仓库根目录（默认 git 顶层，支持临时夹具隔离自测）
#   PLUME_UI_COMP_BASELINE    显式启用双向棘轮基线文件路径（仅用于自测或专项基线校验；生产默认零豁免）
# 参数：
#   (无参数)                  默认执行全仓零豁免检查（等价 --no-baseline，并禁止默认基线文件回添条目）；显式设置 PLUME_UI_COMP_BASELINE 时按双向棘轮校验
#   --self-test               运行 U1–U7 全规则正反例、白名单、零豁免锁门与双向棘轮自测矩阵
#   --no-baseline             忽略基线执行全仓零容忍检查（有违规退出 1）
#   --report                  忽略基线输出完整违规明细与按规则/垂直域汇总统计（退出 0）
#   --summary-only            配合 --report 仅输出汇总统计与 Top 25 重灾文件
#   --update-baseline         按当前扫描结果重新生成字典序稳定的双向棘轮基线文件
#   -h, --help                显示用法说明

set -euo pipefail

usage() {
	cat <<'EOF'
用法: scripts/ci/check-ui-composition.sh [选项]

选项:
  (无参数)              默认对仓库（或 PLUME_CHECK_ROOT）执行 U1–U7 零豁免校验（且禁止默认基线回添条目）；设置 PLUME_UI_COMP_BASELINE 时走双向棘轮校验
  --self-test           运行全部 U1–U7 正反例、白名单、零豁免锁门及双向棘轮自测矩阵
  --no-baseline         忽略基线执行全仓扫描（存在违规返回非 0）
  --report              忽略基线输出完整违规明细、分规则/分域分布与 Top 25 文件（退出 0）
  --summary-only        仅配合 --report 使用，跳过逐行明细只输出汇总统计与 Top 文件
  --update-baseline     重新生成字典序稳定的 scripts/ci/ui-composition-baseline.txt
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

SRC_TMPL="${REPO_ROOT}/scripts/ci/lib/ui_composition_ast.go.tmpl"
CHECK_ROOT="${PLUME_CHECK_ROOT:-${REPO_ROOT}}"

if [ -n "${PLUME_UI_COMP_BASELINE:-}" ]; then
	BASELINE_PATH="${PLUME_UI_COMP_BASELINE}"
else
	BASELINE_PATH="${CHECK_ROOT}/scripts/ci/ui-composition-baseline.txt"
fi

if [ "$MODE" = "self-test" ]; then
	exec python3 "${REPO_ROOT}/scripts/ci/lib/test_ui_composition.py" "${REPO_ROOT}"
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
		if [ -n "${PLUME_UI_COMP_BASELINE:-}" ]; then
			ARGS+=(-baseline "$BASELINE_PATH")
		else
			# 生产默认零豁免锁门：U1–U7 历史基线已全部清零，严禁在默认基线文件中回添豁免条目。
			if [ -f "$BASELINE_PATH" ]; then
				non_empty_entries="$(awk '!/^[[:space:]]*($|#)/ { print NR ": " $0 }' "$BASELINE_PATH")"
				if [ -n "$non_empty_entries" ]; then
					echo "FAIL: check-ui-composition 生产门禁已锁死零基线（U1–U7 全清零），严禁在 ${BASELINE_PATH} 中回添豁免条目：" >&2
					printf '%s\n' "$non_empty_entries" >&2
					exit 1
				fi
			fi
			ARGS+=(-no-baseline)
		fi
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
	BIN="${CACHE_DIR}/ui-composition-ast-${HASH}"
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
