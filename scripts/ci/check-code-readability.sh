#!/usr/bin/env bash
# 基于 Go AST 检查 Plume 全仓手写生产 Go 文件的代码可读性与反恶意压行红线（5 条精确规则，零豁免）：
#   R1 超长压缩逻辑代码行：剥离注释并折算 >32 字符字符串字面量为 16 字符后，有效逻辑行宽 >= 180 字符；
#   R2 无关多变量并排单行赋值：单行 AssignStmt 且 len(Lhs)>=3 && len(Rhs)>=3，满足 (len(Rhs)>=4 && eff>=90) 或 (len(Rhs)==3 && eff>=120)；
#   R3 单行复杂/超长内联 func 闭包：单行 FuncLit 含 >=2 条语句，或所在行 eff>=180，或所在行 eff>=150 且（同行 >=2 闭包 或 闭包宽 >=90）；
#   R4 同行显式分号强拼多条语句：BlockStmt/CaseClause/CommClause 相邻语句同行（单行 FuncLit 自身函数体归口 R3 避免双计）；
#   R5 无语义机械碎拆文件名：剥离合法构建/架构后缀后拦截 *_part[0-9]*.go、*_extra.go、*_more.go（豁免 UI 交互 *_show/load/nav/view/see/read_more.go）、*_[0-9]+.go。
#
# 环境变量：
#   PLUME_CHECK_ROOT  指定待检查仓库根目录（默认 git 顶层，支持临时夹具隔离自测）
# 参数：
#   (无参数)          执行全仓零豁免严格校验
#   --self-test       运行 R1–R5 正反例自测
#   --report          只读输出全仓完整违规明细与按垂直域汇总统计（退出 0）
#   --summary-only    配合 --report 仅输出垂直域汇总与 Top 25 重灾文件
#   -h, --help        显示用法说明

set -euo pipefail

usage() {
	cat <<'EOF'
用法: scripts/ci/check-code-readability.sh [选项]

选项:
  (无参数)              对仓库（或 PLUME_CHECK_ROOT）执行 R1–R5 全仓零豁免 Go AST 可读性校验
  --self-test           运行全部 R1–R5 正反例自测
  --report              只读输出完整违规明细、垂直域分布与 Top 25 重灾文件（退出 0）
  --summary-only        仅配合 --report 使用，跳过逐行明细只输出分域统计与 Top 文件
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
SRC_TMPL="${REPO_ROOT}/scripts/ci/lib/code_readability_ast.go.tmpl"
CHECK_ROOT="${PLUME_CHECK_ROOT:-${REPO_ROOT}}"

if [ "$MODE" = "self-test" ]; then
	exec python3 "${REPO_ROOT}/scripts/ci/lib/test_code_readability.py" "${REPO_ROOT}"
fi

ARGS=(-root "$CHECK_ROOT")
if [ "$MODE" = "report" ]; then
	ARGS+=(-report)
	if [ "$SUMMARY_ONLY" -eq 1 ]; then
		ARGS+=(-summary-only)
	fi
fi
exec bash "${REPO_ROOT}/scripts/ci/lib/run_ast_checker.sh" "code-readability-ast" "$SRC_TMPL" "${ARGS[@]}"
