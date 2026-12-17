#!/usr/bin/env bash
# Plume 开发期超轻规范与增量单测脚本（日常默认闭环，目标 2-8 秒）：
# 覆盖格式、全仓 mygo vet + i18n、全部九项静态/AST 规范红线与本次改动子包单测；
# 本机启用跨会话共享排队槽（最多 2 路轻门禁并发，且向全量 make check 让路）与低并发限流，
# 避免多会话同时触发校验打满 CPU。
#
# 常用参数与环境变量：
#   --race / PLUME_FAST_RACE=1  同步对改动子包运行定向 -race
#   PLUME_NO_CACHE=1            禁用 Go 测试缓存（追加 -count=1）
#   --smoke / PLUME_FAST_SMOKE=1 强制运行 TestRegressionSmoke（默认仅改 internal/app/shell 或 main.go 时自动跑）
#   PLUME_NO_LOCK=1             跳过本机跨会话排队槽
#   PLUME_FAST_JOBS             静态与测试并发任务上限（默认 3）
#   PLUME_FAST_BASE             变更比较基线（默认 origin/mygo）

set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
cd "$REPO_ROOT"

if [ -z "${CI:-}" ] && [ "${PLUME_NO_LOCK:-0}" != "1" ] && [ "${PLUME_SLOT_HELD:-0}" != "1" ]; then
	exec python3 "$REPO_ROOT/scripts/ci/lib/run_with_slot.py" \
		--mode shared --label check-fast -- \
		bash "$REPO_ROOT/scripts/ci/check-fast.sh" ${1+"$@"}
fi

export GOWORK=off
BASE_REF="${PLUME_FAST_BASE:-origin/mygo}"
RUN_RACE="${PLUME_FAST_RACE:-0}"

for arg in "$@"; do
	case "$arg" in
		--race) RUN_RACE=1 ;;
		--no-cache) PLUME_NO_CACHE=1 ;;
		--smoke) PLUME_FAST_SMOKE=1 ;;
	esac
done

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
MAX_JOBS="${PLUME_FAST_JOBS:-3}"
if [ -z "${CI:-}" ]; then
	export GOMAXPROCS="${GOMAXPROCS:-4}"
	export PLUME_IMPORTS_JOBS="${PLUME_IMPORTS_JOBS:-3}"
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/plume-check-fast.XXXXXX")"
cleanup() {
	local rc=$?
	rm -rf "$TMP_DIR"
	return "$rc"
}
trap cleanup EXIT

# 收集相对 merge-base 到工作区的变更文件，自动识别改动子包与是否需要真渲染冒烟。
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
need_smoke="${PLUME_FAST_SMOKE:-0}"
pkg_touched=0
shell_touched=0
imports_gate_touched=0
concurrency_gate_touched=0
readability_gate_touched=0
ui_comp_gate_touched=0
backend_contracts_gate_touched=0
builtin_views_gate_touched=0

while IFS= read -r f; do
	[ -z "$f" ] && continue
	case "$f" in
		scripts/ci/check-imports.sh|scripts/ci/lib/check_imports.py|scripts/ci/lib/test_imports.py)
			imports_gate_touched=1
			;;
		scripts/ci/lib/run_ast_checker.sh)
			concurrency_gate_touched=1
			readability_gate_touched=1
			ui_comp_gate_touched=1
			backend_contracts_gate_touched=1
			;;
		scripts/ci/check-app-concurrency.sh|scripts/ci/lib/app_concurrency_ast.go.tmpl|scripts/ci/lib/test_app_concurrency.py)
			concurrency_gate_touched=1
			;;
		scripts/ci/check-code-readability.sh|scripts/ci/lib/code_readability_ast.go.tmpl|scripts/ci/lib/test_code_readability.py)
			readability_gate_touched=1
			;;
		scripts/ci/check-ui-composition.sh|scripts/ci/lib/ui_composition_ast.go.tmpl|scripts/ci/lib/test_ui_composition.py)
			ui_comp_gate_touched=1
			;;
		scripts/ci/check-backend-contracts.sh|scripts/ci/lib/backend_contracts_ast.go.tmpl|scripts/ci/lib/test_backend_contracts.py)
			backend_contracts_gate_touched=1
			;;
		scripts/ci/check_builtin_views.py)
			builtin_views_gate_touched=1
			;;
	esac
	case "$f" in
		*/testdata/*)
			;;
		main.go)
			need_smoke=1
			;;
	esac
	case "$f" in
		*/testdata/*)
			;;
		internal/infra/assets/*)
			dir="./internal/infra/assets"
			if [[ ! " ${internal_pkgs[*]-} " == *" $dir "* ]]; then
				internal_pkgs+=("$dir")
			fi
			;;
		internal/*.go)
			dir_rel="$(dirname "$f")"
			if [ "$dir_rel" = "internal/app/shell" ]; then
				# internal/app/shell 主包由常驻真渲染冒烟覆盖，全量 405 测试用 make test-shell 或 make check 并发分片跑。
				shell_touched=1
				need_smoke=1
			else
				dir="./$dir_rel"
				if compgen -G "${dir_rel}/*.go" >/dev/null && [[ ! " ${internal_pkgs[*]-} " == *" $dir "* ]]; then
					internal_pkgs+=("$dir")
				fi
			fi
			;;
		pkg/*.go)
			pkg_touched=1
			sub="./$(dirname "${f#pkg/}")"
			if [ "$sub" != "./." ] && compgen -G "pkg/${sub#./}/*.go" >/dev/null && [[ ! " ${pkg_subpkgs[*]-} " == *" $sub "* ]]; then
				pkg_subpkgs+=("$sub")
			fi
			;;
		pkg/go.mod|pkg/go.sum)
			pkg_touched=1
			;;
	esac
done <<< "$changed_files"

# 干净工作区不再强行编译重型 shell 冒烟（如需强制运行可加 --smoke）。
clean_tree=0
if [ -z "$(printf '%s' "$changed_files" | tr -d '[:space:]')" ]; then
	clean_tree=1
fi

test_flags=("-trimpath=false")
if [ "${PLUME_NO_CACHE:-0}" = "1" ] || [ -n "${CI:-}" ]; then
	test_flags+=("-count=1")
fi

task_pids=()
task_names=()
task_logs=()
failed=0

flush_tasks() {
	if [ -z "${task_pids+x}" ]; then
		return 0
	fi
	local i name log
	for i in "${!task_pids[@]}"; do
		name="${task_names[$i]}"
		log="${task_logs[$i]}"
		if wait "${task_pids[$i]}"; then
			case "$name" in
				gofmt|check-imports|check-imports-selftest|check-theme|check-pitfalls|check-size|check-layout|check-concurrency|check-concurrency-selftest|check-readability|check-readability-selftest|check-ui-composition|check-ui-composition-selftest|check-backend-contracts|check-backend-contracts-selftest|check-builtin-views|check-builtin-views-selftest|pkg-vet|race-changed)
					[ -s "$log" ] && cat "$log"
					;;
				mygo-vet)
					echo "OK  go tool mygo vet . 通过（含全仓 go vet 与全部 UI 包生命周期校验）"
					;;
				mygo-i18n)
					echo "OK  mygo i18n check 通过"
					;;
				smoke)
					echo "OK  TestRegressionSmoke 真渲染冒烟通过"
					;;
				pkg-tests|internal-tests)
					echo "OK  $name 通过"
					;;
			esac
		else
			failed=1
			echo "FAIL: [$name] 失败：" >&2
			if [ -s "$log" ]; then
				cat "$log" >&2
			fi
		fi
	done
	task_pids=()
	task_names=()
	task_logs=()
}

launch_task() {
	local name="$1"
	shift
	local log="$TMP_DIR/${name}.log"
	"$@" >"$log" 2>&1 &
	task_pids+=("$!")
	task_names+=("$name")
	task_logs+=("$log")
	if [ "${#task_pids[@]}" -ge "$MAX_JOBS" ]; then
		flush_tasks
	fi
}

run_gofmt() {
	local unformatted
	unformatted="$(gofmt -l . pkg)"
	if [ -n "$unformatted" ]; then
		echo "FAIL: 以下文件未通过 gofmt 检查（请运行 make fmt）：" >&2
		echo "$unformatted" >&2
		return 1
	fi
	echo "OK  gofmt 通过"
}

run_pkg_vet() {
	(cd pkg && CGO_ENABLED=0 go vet ./...)
	echo "OK  pkg go vet 通过"
}

run_pkg_tests() {
	if [ "${#test_flags[@]}" -gt 0 ]; then
		(cd pkg && CGO_ENABLED=0 go test "${test_flags[@]}" -p "$TEST_P" "${pkg_subpkgs[@]}")
	else
		(cd pkg && CGO_ENABLED=0 go test -p "$TEST_P" "${pkg_subpkgs[@]}")
	fi
}

run_internal_tests() {
	if [ "${#test_flags[@]}" -gt 0 ]; then
		CGO_ENABLED=0 go test "${test_flags[@]}" -p "$TEST_P" "${internal_pkgs[@]}"
	else
		CGO_ENABLED=0 go test -p "$TEST_P" "${internal_pkgs[@]}"
	fi
}

run_smoke() {
	if [ "${#test_flags[@]}" -gt 0 ]; then
		CGO_ENABLED=0 go test "${test_flags[@]}" -p "$TEST_P" -run '^TestRegressionSmoke' ./internal/app/shell
	else
		CGO_ENABLED=0 go test -p "$TEST_P" -run '^TestRegressionSmoke' ./internal/app/shell
	fi
}

echo "==> [check-fast] 低载限流执行全部规范门禁、全仓 mygo vet 与改动子包单测（jobs=${MAX_JOBS}，-p ${TEST_P}）"

# 1. 先跑极轻静态与 AST 红线（纯文件/缓存二进制扫描，毫秒级），再跑 Go 工具链与增量单测，避免 18 路瞬间打满本机。
launch_task "gofmt" run_gofmt
launch_task "check-theme" bash scripts/ci/check-theme-transitions.sh
launch_task "check-pitfalls" bash scripts/ci/check-mygo-pitfalls.sh
launch_task "check-size" bash scripts/ci/check-file-size.sh
launch_task "check-layout" bash scripts/ci/check-package-layout.sh
launch_task "check-concurrency" bash scripts/ci/check-app-concurrency.sh
if [ "$concurrency_gate_touched" -eq 1 ]; then
	launch_task "check-concurrency-selftest" bash scripts/ci/check-app-concurrency.sh --self-test
fi
launch_task "check-readability" bash scripts/ci/check-code-readability.sh
if [ "$readability_gate_touched" -eq 1 ]; then
	launch_task "check-readability-selftest" bash scripts/ci/check-code-readability.sh --self-test
fi
launch_task "check-ui-composition" bash scripts/ci/check-ui-composition.sh
if [ "$ui_comp_gate_touched" -eq 1 ]; then
	launch_task "check-ui-composition-selftest" bash scripts/ci/check-ui-composition.sh --self-test
fi
launch_task "check-backend-contracts" bash scripts/ci/check-backend-contracts.sh
if [ "$backend_contracts_gate_touched" -eq 1 ]; then
	launch_task "check-backend-contracts-selftest" bash scripts/ci/check-backend-contracts.sh --self-test
fi
launch_task "check-builtin-views" python3 scripts/ci/check_builtin_views.py
if [ "$builtin_views_gate_touched" -eq 1 ]; then
	launch_task "check-builtin-views-selftest" python3 scripts/ci/check_builtin_views.py --self-test
fi
flush_tasks

# 2. Go 编译/依赖/单测限流并行执行（复用 Go 缓存，单次 mygo vet 覆盖全仓与 UI 生命周期）。
#    日常未改依赖门禁本身时走 --host-only（6 条 go list），三端全量由推送前 make check 与 CI 统一兜底。
launch_task "mygo-vet" env CGO_ENABLED=0 go tool mygo vet .
launch_task "mygo-i18n" env CGO_ENABLED=0 go tool mygo i18n check
if [ "$imports_gate_touched" -eq 1 ]; then
	launch_task "check-imports" bash scripts/ci/check-imports.sh
	launch_task "check-imports-selftest" python3 scripts/ci/lib/test_imports.py
else
	launch_task "check-imports" bash scripts/ci/check-imports.sh --host-only
fi

if [ "$pkg_touched" -eq 1 ]; then
	launch_task "pkg-vet" run_pkg_vet
fi

if [ "$need_smoke" -eq 1 ]; then
	launch_task "smoke" run_smoke
fi

if [ "${#pkg_subpkgs[@]}" -gt 0 ]; then
	echo "-> 检测到 pkg 改动包（${#pkg_subpkgs[@]} 个）：${pkg_subpkgs[*]}"
	launch_task "pkg-tests" run_pkg_tests
fi

if [ "${#internal_pkgs[@]}" -gt 0 ]; then
	echo "-> 检测到 internal 改动包（${#internal_pkgs[@]} 个，利用 Go 缓存增量执行）"
	launch_task "internal-tests" run_internal_tests
fi

if [ "$RUN_RACE" = "1" ]; then
	launch_task "race-changed" bash scripts/ci/race-changed.sh
fi

flush_tasks

# 定时检查并按 LRU 裁剪超限 Go 缓存与过期 TMPDIR/go-build*（30m 节流、非阻塞锁、保留近 1h 热缓存）。
python3 scripts/ci/lib/trim_go_cache.py --auto || true

if [ "$failed" -ne 0 ]; then
	exit 1
fi

if [ "$need_smoke" -eq 0 ]; then
	if [ "$clean_tree" -eq 1 ]; then
		echo "SKIP TestRegressionSmoke（干净工作区；如需强跑可加 --smoke，全量测试在推送前由 make check 统一执行）"
	else
		echo "SKIP TestRegressionSmoke（未直接改动 internal/app/shell 或 main.go；按需可加 --smoke，全量 shell 测试在推送前由 make check 统一执行）"
	fi
fi
if [ "$shell_touched" -eq 1 ]; then
	echo "NOTE 检测到 internal/app/shell 改动：冒烟已通过；全量壳测试在推送前由 make check 统一执行（按需可单跑 make test-shell）。"
fi

echo "check-fast: 日常规范与增量单测全部通过（改并发/插件/状态补 make race-changed；推送代码前统一跑一次 make check）。"
