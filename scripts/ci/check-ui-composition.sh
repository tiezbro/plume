#!/usr/bin/env bash
# 基于 Go AST 检查 Plume UI/UX 设计系统组合规范（7 条精确规则 U1–U7，零豁免）：
#   U1 禁止裸 ui.ButtonBase(：范围 internal/{ui,app}/**；白名单 internal/ui/atoms/primitive/clickable_box.go、internal/ui/engines/markdown/image.go（独立 markdown.Theme）；
#   U2 禁止硬编码 style.Hex("...")：范围 internal/{ui,app}/**；白名单 tokens/{theme,codetheme,icons}/**、atoms/mascot/**、engines/markdown/syntax/theme.go（独立离线语法色板）；
#   U3 禁止裸 ui.Scroll(：范围 internal/{ui,app}/**；唯一白名单 internal/ui/atoms/layout/**；
#   U4 禁止 .Mask( 与 ClipPath(：范围 internal/{ui,app}/**；无白名单（零 ClipMask 铁律）；
#   U5 禁止对 ui.Element 链调用 .Selected(1-arg)：范围 internal/{ui,app}/**；排除 spec.Selected() 等 0 参回调与非元素 getter；
#   U6 禁止 internal/ui/** 字符串字面量中嵌入 Emoji（U+1F300..U+1FAFF、U+2600..U+27BF，自动排除注释）；白名单 markdown/syntax/**、markdown/diagram/math_symbols.go；
#   U7 禁止裸 ui.Dynamic(：范围 internal/**；唯一白名单 internal/app/state/kit/overlay.go（允许 ui.DynamicOn / s.Dynamic / ui.Show）。
#
# 环境变量：
#   PLUME_CHECK_ROOT  指定待检查仓库根目录（默认 git 顶层，支持临时夹具隔离自测）
# 参数：
#   (无参数)          默认执行 U1–U7 全仓零豁免严格校验
#   --self-test       运行 U1–U7 全规则正反例与白名单自测
#   --report          只读输出完整违规明细与按规则/垂直域汇总统计（退出 0）
#   --summary-only    配合 --report 仅输出汇总统计与 Top 25 重灾文件
#   -h, --help        显示用法说明

set -euo pipefail

usage() {
	cat <<'EOF'
用法: scripts/ci/check-ui-composition.sh [选项]

选项:
  (无参数)              对仓库（或 PLUME_CHECK_ROOT）执行 U1–U7 全仓零豁免校验
  --self-test           运行全部 U1–U7 正反例与白名单自测
  --report              只读输出完整违规明细、分规则/分域分布与 Top 25 文件（退出 0）
  --summary-only        仅配合 --report 使用，跳过逐行明细只输出汇总统计与 Top 文件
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
		--report)
			if [ "$MODE" != "check" ]; then
				echo "FAIL: 选项互斥：$1 不能与 --${MODE} 同时使用" >&2
				usage >&2
				exit 2
			fi
			MODE="report"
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

if [ "$MODE" = "self-test" ]; then
	exec python3 "${REPO_ROOT}/scripts/ci/lib/test_ui_composition.py" "${REPO_ROOT}"
fi

ARGS=(-root "$CHECK_ROOT")
if [ "$MODE" = "report" ]; then
	ARGS+=(-report)
	if [ "$SUMMARY_ONLY" -eq 1 ]; then
		ARGS+=(-summary-only)
	fi
fi
exec bash "${REPO_ROOT}/scripts/ci/lib/run_ast_checker.sh" "ui-composition-ast" "$SRC_TMPL" "${ARGS[@]}"
