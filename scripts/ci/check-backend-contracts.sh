#!/usr/bin/env bash
# 基于 Go AST 检查 Plume 后端内核、统一数据层与纯血 MyGo 1.0 单轨架构契约（7 条精确规则 B1–B7，零豁免）：
#   B1 零双轨结构体：禁止 pkg/**、internal/** 任意 struct 同名字段对 X + XFunc/XFn/XReader 或 X + XFor；全仓零白名单；
#   B2 零裸持久化写盘：禁止 internal/{infra,core,plugin,app}/** 裸调 os.WriteFile( / os.Rename(；精确白名单仅限 atomicfile、用户工作区文件操作、用户显式另存导出与 documents/sqlite.go 预览沙箱拷贝；
#   B3 SQLite 唯一引擎底座：禁止 internal/** 直调 sqlite.Open( 或散写 PRAGMA SQL；精确白名单仅限 infra/storage/sqlitedb/**、plugin/builtin/documents/sqlite.go；
#   B4 零旧世代兼容符号：拦截 IsLegacyPrimaryPane、MapLegacy、PlanReport、SynthesizePlanReport、DomainAll 与 *_legacy*.go / legacy_import* 文件；无白名单；
#   B5 doc.go 纯净度与包注释全覆盖：pkg/**、internal/** 每个非生成生产包须含紧邻 package 的 GoDoc；任何 doc.go 的 ast.File.Decls 必须为 0；
#   B6 L3 本地化单一事实源：禁止 internal/app/** 定义含 >=15 个 string 字段的 Labels 结构体或 pickExtText 内联双语函数；
#   B7 UI 构建函数零值传 Palette：禁止 internal/{ui,app}/**（排除 tokens/theme/**）UI 构建函数签名接收静态值参数 theme.Palette；精确豁免纯离屏计算函数。
#
# 环境变量：
#   PLUME_CHECK_ROOT  指定待检查仓库根目录（默认 git 顶层，支持临时夹具隔离自测）
# 参数：
#   (无参数)          默认执行 B1–B7 全仓零豁免严格校验
#   --self-test       运行 B1–B7 全规则正反例与白名单自测
#   --report          只读输出完整违规明细与按规则/垂直域汇总统计（退出 0）
#   --summary-only    配合 --report 仅输出汇总统计与 Top 25 重灾文件
#   -h, --help        显示用法说明

set -euo pipefail

usage() {
	cat <<'EOF'
用法: scripts/ci/check-backend-contracts.sh [选项]

选项:
  (无参数)              对仓库（或 PLUME_CHECK_ROOT）执行 B1–B7 全仓零豁免后端与单轨契约校验
  --self-test           运行全部 B1–B7 正反例与白名单自测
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

SRC_TMPL="${REPO_ROOT}/scripts/ci/lib/backend_contracts_ast.go.tmpl"
CHECK_ROOT="${PLUME_CHECK_ROOT:-${REPO_ROOT}}"

if [ "$MODE" = "self-test" ]; then
	exec python3 "${REPO_ROOT}/scripts/ci/lib/test_backend_contracts.py" "${REPO_ROOT}"
fi

ARGS=(-root "$CHECK_ROOT")
if [ "$MODE" = "report" ]; then
	ARGS+=(-report)
	if [ "$SUMMARY_ONLY" -eq 1 ]; then
		ARGS+=(-summary-only)
	fi
fi
exec bash "${REPO_ROOT}/scripts/ci/lib/run_ast_checker.sh" "backend-contracts-ast" "$SRC_TMPL" "${ARGS[@]}"
