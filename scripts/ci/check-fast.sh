#!/usr/bin/env bash
# Plume 开发期极速并发校验脚本（L1 默认闭环，目标 5-15 秒）：
# 将格式、全仓 mygo vet + i18n、九项静态红线门禁、真渲染冒烟与本次改动子包单测全并行执行（零串行排队），
# 且每个调用使用进程隔离临时目录，多代理/多终端可同时并发执行互不阻塞。
#
# 常用参数与环境变量：
#   --race / PLUME_FAST_RACE=1  同步对改动子包并发运行定向 -race
#   PLUME_NO_CACHE=1            禁用 Go 测试缓存（追加 -count=1）
#   PLUME_FAST_SMOKE=1          强制运行 TestRegressionSmoke（默认触及 UI/App/Assets/Locales 时自动跑）
#   PLUME_FAST_BASE             变更比较基线（默认 origin/mygo）

set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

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
DEFAULT_P=$(( CPUS > 8 ? 8 : CPUS ))
[ "$DEFAULT_P" -lt 2 ] && DEFAULT_P=2
TEST_P="${PLUME_TEST_P:-$DEFAULT_P}"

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

while IFS= read -r f; do
	[ -z "$f" ] && continue
	case "$f" in
		scripts/ci/check-imports.sh|scripts/ci/lib/check_imports.py|scripts/ci/lib/test_imports.py)
			imports_gate_touched=1
			;;
		scripts/ci/check-app-concurrency.sh|scripts/ci/lib/app_concurrency_ast.go.tmpl|scripts/ci/lib/test_app_concurrency.py)
			concurrency_gate_touched=1
			;;
		scripts/ci/check-code-readability.sh|scripts/ci/lib/code_readability_ast.go.tmpl|scripts/ci/lib/test_code_readability.py|scripts/ci/code-readability-baseline.txt)
			readability_gate_touched=1
			;;
		scripts/ci/check-ui-composition.sh|scripts/ci/lib/ui_composition_ast.go.tmpl|scripts/ci/lib/test_ui_composition.py|scripts/ci/ui-composition-baseline.txt)
			ui_comp_gate_touched=1
			;;
		scripts/ci/check-backend-contracts.sh|scripts/ci/lib/backend_contracts_ast.go.tmpl|scripts/ci/lib/test_backend_contracts.py|scripts/ci/backend-contracts-baseline.txt)
			backend_contracts_gate_touched=1
			;;
	esac
	case "$f" in
		*/testdata/*)
			;;
		internal/app/*|internal/ui/*|internal/infra/assets/*|internal/infra/locales/*|main.go)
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

# 无任何改动（干净工作区）时仍跑一次真渲染冒烟，确保基础可用。
if [ -z "$(printf '%s' "$changed_files" | tr -d '[:space:]')" ]; then
	need_smoke=1
fi

test_flags=("-trimpath=false")
if [ "${PLUME_NO_CACHE:-0}" = "1" ] || [ -n "${CI:-}" ]; then
	test_flags+=("-count=1")
fi

task_pids=()
task_names=()
task_logs=()

launch_task() {
	local name="$1"
	shift
	local log="$TMP_DIR/${name}.log"
	"$@" >"$log" 2>&1 &
	task_pids+=("$!")
	task_names+=("$name")
	task_logs+=("$log")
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
		CGO_ENABLED=0 go test "${test_flags[@]}" -run '^TestRegressionSmoke' ./internal/app/shell
	else
		CGO_ENABLED=0 go test -run '^TestRegressionSmoke' ./internal/app/shell
	fi
}

echo "==> [check-fast] 并行启动静态门禁、mygo vet、真渲染冒烟与改动子包单测（-p ${TEST_P}）"

# 1. 全部静态门禁与 vet 并行启动（统一 CGO_ENABLED=0 与无头测试共用编译缓存，单次 mygo vet 覆盖全仓与 UI 生命周期）
launch_task "gofmt" run_gofmt
launch_task "mygo-vet" env CGO_ENABLED=0 go tool mygo vet .
launch_task "mygo-i18n" env CGO_ENABLED=0 go tool mygo i18n check
launch_task "check-imports" bash scripts/ci/check-imports.sh
if [ "$imports_gate_touched" -eq 1 ]; then
	launch_task "check-imports-selftest" python3 scripts/ci/lib/test_imports.py
fi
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

if [ "$pkg_touched" -eq 1 ]; then
	launch_task "pkg-vet" run_pkg_vet
fi

# 2. 真渲染冒烟与改动子包测试同步并行启动，不排队等待静态门禁
if [ "$need_smoke" -eq 1 ]; then
	launch_task "smoke" run_smoke
fi

if [ "${#pkg_subpkgs[@]}" -gt 0 ]; then
	echo "-> 检测到 pkg 改动包（${#pkg_subpkgs[@]} 个）：${pkg_subpkgs[*]}"
	launch_task "pkg-tests" run_pkg_tests
fi

if [ "${#internal_pkgs[@]}" -gt 0 ]; then
	echo "-> 检测到 internal 改动包（${#internal_pkgs[@]} 个，利用 Go 缓存增量并行执行）"
	launch_task "internal-tests" run_internal_tests
fi

if [ "$RUN_RACE" = "1" ]; then
	launch_task "race-changed" bash scripts/ci/race-changed.sh
fi

failed=0
for i in "${!task_pids[@]}"; do
	name="${task_names[$i]}"
	log="${task_logs[$i]}"
	if wait "${task_pids[$i]}"; then
		case "$name" in
			gofmt|check-imports|check-imports-selftest|check-theme|check-pitfalls|check-size|check-layout|check-concurrency|check-concurrency-selftest|check-readability|check-readability-selftest|check-ui-composition|check-ui-composition-selftest|check-backend-contracts|check-backend-contracts-selftest|pkg-vet|race-changed)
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

# 定时检查并按 LRU 裁剪超限 Go 缓存与过期 TMPDIR/go-build*（30m 节流、非阻塞锁、保留近 2h 热缓存）。
python3 scripts/ci/lib/trim_go_cache.py --auto || true

if [ "$failed" -ne 0 ]; then
	exit 1
fi

if [ "$need_smoke" -eq 0 ]; then
	echo "SKIP TestRegressionSmoke（本次仅改非 UI 后端包；如需强制运行可设 PLUME_FAST_SMOKE=1）"
fi
if [ "$shell_touched" -eq 1 ]; then
	echo "NOTE 检测到 internal/app/shell 改动：冒烟已通过；需跑全量 405 壳测试可执行 make test-shell。"
fi

echo "check-fast: L1 并发极速闭环全部通过（改并发/插件/状态代码可补跑 make race-changed；合并推送前跑 make check）。"
