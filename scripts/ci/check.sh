#!/usr/bin/env bash
# Plume 双模块统一全量门禁与无头测试入口（根 module plume + 独立纯标准库模块 pkg/）。
# 优化特性：
#   1. 根模块仅调用 1 次 go tool mygo vet .（其内部已递归执行 go vet ./... 与全包 uivet），消除 81 遍重复；
#   2. 阶段 1 全部静态门禁并发执行；阶段 2 双模块无头测试 + internal/app/shell 多进程分片 + Windows 交叉编译并发执行；
#   3. Windows 测试目标交叉编译由 145 次串行 go test -c 改为一次性并行 go build + go test -exec=true；
#   4. 全程使用进程隔离临时目录（mktemp -d），支持多终端/多代理同时并发执行、零排队；
#   5. CI 环境（CI 非空）或 PLUME_CHECK_FULL=1 强制无缓存并必跑 check-plugin-sdk.sh，确保 CI 门禁零削弱。

set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

export GOWORK=off
BASE_REF="${PLUME_FAST_BASE:-origin/mygo}"

detect_cpus() {
	if command -v sysctl >/dev/null 2>&1; then
		sysctl -n hw.ncpu 2>/dev/null || echo 2
	elif command -v nproc >/dev/null 2>&1; then
		nproc 2>/dev/null || echo 2
	else
		echo 2
	fi
}

CPUS="$(detect_cpus)"
if [ -n "${CI:-}" ]; then
	export GOMAXPROCS="${GOMAXPROCS:-2}"
	TEST_P="${PLUME_TEST_P:-2}"
	SHELL_SHARDS="${PLUME_SHELL_SHARDS:-2}"
	PARALLEL_WIN=0
else
	# 本地默认不人为锁死 GOMAXPROCS=2，按核数合理切分并发槽，既快又不至于饿死同机其它并发代理。
	DEFAULT_P=$(( CPUS / 2 ))
	[ "$DEFAULT_P" -lt 2 ] && DEFAULT_P=2
	[ "$DEFAULT_P" -gt 6 ] && DEFAULT_P=6
	TEST_P="${PLUME_TEST_P:-$DEFAULT_P}"
	SHELL_SHARDS="${PLUME_SHELL_SHARDS:-$DEFAULT_P}"
	if [ "$CPUS" -ge 4 ]; then
		PARALLEL_WIN=1
	else
		PARALLEL_WIN=0
	fi
fi

# 判定是否需要执行 check-plugin-sdk.sh（CI 或显式 PLUME_CHECK_FULL=1 必跑；本地仅当触及 SDK/插件/CI 脚本时跑）。
should_run_sdk_gate() {
	if [ -n "${CI:-}" ] || [ "${PLUME_CHECK_FULL:-0}" = "1" ]; then
		return 0
	fi
	local changed=""
	if git rev-parse --verify --quiet "$BASE_REF" >/dev/null 2>&1; then
		local mb
		mb="$(git merge-base "$BASE_REF" HEAD 2>/dev/null || true)"
		if [ -n "$mb" ]; then
			changed+="$(git diff --name-only "$mb"..HEAD)"$'\n'
		fi
	fi
	changed+="$(git diff --name-only HEAD)"$'\n'
	changed+="$(git ls-files --others --exclude-standard)"$'\n'
	if printf '%s' "$changed" | grep -Eq '^(pkg/|internal/plugin/|scripts/ci/|go\.mod$|go\.sum$)'; then
		return 0
	fi
	return 1
}

TRUE_BIN="/usr/bin/true"
if [ ! -x "$TRUE_BIN" ]; then
	TRUE_BIN="/bin/true"
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/plume-check.XXXXXX")"
cleanup() {
	local rc=$?
	rm -rf "$TMP_DIR"
	return "$rc"
}
trap cleanup EXIT

# ==============================================================================
# 阶段 1：全部静态门禁、vet、i18n 与离线 SDK 门禁全并行执行
# ==============================================================================
echo "==> [阶段 1/2] 并行执行格式、双模块 vet、i18n、9 项静态红线与 SDK 门禁"

p1_pids=()
p1_names=()
p1_logs=()

launch_p1() {
	local name="$1"
	shift
	local log="$TMP_DIR/p1-${name}.log"
	"$@" >"$log" 2>&1 &
	p1_pids+=("$!")
	p1_names+=("$name")
	p1_logs+=("$log")
}

run_gofmt() {
	local unformatted
	unformatted="$(gofmt -l . pkg)"
	if [ -n "$unformatted" ]; then
		echo "FAIL: 以下文件未通过 gofmt 检查：" >&2
		echo "$unformatted" >&2
		return 1
	fi
	echo "OK  gofmt 通过"
}

run_pkg_vet() {
	(cd pkg && CGO_ENABLED=0 go vet ./...)
	echo "OK  pkg go vet 通过"
}

maybe_trim_go_cache() {
	python3 scripts/ci/lib/trim_go_cache.py --auto || true
}

launch_p1 "gofmt" run_gofmt
launch_p1 "mygo-vet" env CGO_ENABLED=0 go tool mygo vet .
launch_p1 "mygo-i18n" env CGO_ENABLED=0 go tool mygo i18n check
launch_p1 "pkg-vet" run_pkg_vet
launch_p1 "check-imports" bash scripts/ci/check-imports.sh
launch_p1 "check-imports-selftest" python3 scripts/ci/lib/test_imports.py
launch_p1 "check-theme" bash scripts/ci/check-theme-transitions.sh
launch_p1 "check-pitfalls" bash scripts/ci/check-mygo-pitfalls.sh
launch_p1 "check-size" bash scripts/ci/check-file-size.sh
launch_p1 "check-layout" bash scripts/ci/check-package-layout.sh
launch_p1 "check-concurrency" bash scripts/ci/check-app-concurrency.sh
launch_p1 "check-concurrency-selftest" bash scripts/ci/check-app-concurrency.sh --self-test
launch_p1 "check-readability" bash scripts/ci/check-code-readability.sh
launch_p1 "check-readability-selftest" bash scripts/ci/check-code-readability.sh --self-test
launch_p1 "check-ui-composition" bash scripts/ci/check-ui-composition.sh
launch_p1 "check-ui-composition-selftest" bash scripts/ci/check-ui-composition.sh --self-test
launch_p1 "check-backend-contracts" bash scripts/ci/check-backend-contracts.sh
launch_p1 "check-backend-contracts-selftest" bash scripts/ci/check-backend-contracts.sh --self-test

ran_sdk_gate=0
if should_run_sdk_gate; then
	ran_sdk_gate=1
	launch_p1 "check-plugin-sdk" bash scripts/ci/check-plugin-sdk.sh
fi

p1_failed=0
for i in "${!p1_pids[@]}"; do
	name="${p1_names[$i]}"
	log="${p1_logs[$i]}"
	if wait "${p1_pids[$i]}"; then
		case "$name" in
			mygo-vet)
				echo "OK  go tool mygo vet . 通过（覆盖全仓 go vet ./... 与全部 UI 包）"
				;;
			mygo-i18n)
				echo "OK  mygo i18n check 通过"
				;;
			*)
				[ -s "$log" ] && cat "$log"
				;;
		esac
	else
		p1_failed=1
		echo "FAIL: 阶段 1 [$name] 失败：" >&2
		[ -s "$log" ] && cat "$log" >&2
	fi
done

if [ "$ran_sdk_gate" -eq 0 ]; then
	echo "SKIP check-plugin-sdk（未改动 pkg/、internal/plugin/、scripts/ci/ 或 go.mod；强制运行可用 make check-sdk 或 PLUME_CHECK_FULL=1）"
fi

if [ "$p1_failed" -ne 0 ]; then
	maybe_trim_go_cache
	echo "FAIL: 阶段 1 静态门禁未通过，已快速中止（跳过后续测试）。" >&2
	exit 1
fi

# ==============================================================================
# 阶段 2：双模块全量无头测试（非 shell 包并行 + shell 多进程分片）+ Windows 全包交叉编译
# ==============================================================================
echo "==> [阶段 2/2] 并行执行双模块全量无头单元测试（-p ${TEST_P}，shell ${SHELL_SHARDS} 分片）与 Windows 交叉编译"

test_flags=("-trimpath=false")
if [ -n "${CI:-}" ] || [ "${PLUME_NO_CACHE:-0}" = "1" ]; then
	test_flags+=("-count=1")
fi

non_shell_pkgs=()
while IFS= read -r pkg; do
	[ -z "$pkg" ] && continue
	if [ "$pkg" != "plume/internal/app/shell" ]; then
		non_shell_pkgs+=("$pkg")
	fi
done < <(go list ./...)

run_pkg_tests() {
	if [ "${#test_flags[@]}" -gt 0 ]; then
		(cd pkg && CGO_ENABLED=0 go test "${test_flags[@]}" -p "$TEST_P" ./...)
	else
		(cd pkg && CGO_ENABLED=0 go test -p "$TEST_P" ./...)
	fi
}

run_non_shell_tests() {
	if [ "${#test_flags[@]}" -gt 0 ]; then
		CGO_ENABLED=0 go test "${test_flags[@]}" -p "$TEST_P" "${non_shell_pkgs[@]}"
	else
		CGO_ENABLED=0 go test -p "$TEST_P" "${non_shell_pkgs[@]}"
	fi
}

run_windows_cross() {
	# 同时执行 go build ./... 与 go test -exec=true ./...，覆盖全部生产包（含无测试包）与全部测试目标编译。
	(cd pkg && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./... && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -p "$TEST_P" -exec="$TRUE_BIN" ./...)
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -p "$TEST_P" ./...
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -p "$TEST_P" -exec="$TRUE_BIN" ./...
	echo "OK  Windows 双模块全包生产与测试目标交叉编译通过"
}

p2_pids=()
p2_names=()
p2_logs=()

launch_p2() {
	local name="$1"
	shift
	local log="$TMP_DIR/p2-${name}.log"
	"$@" >"$log" 2>&1 &
	p2_pids+=("$!")
	p2_names+=("$name")
	p2_logs+=("$log")
}

launch_p2 "pkg-tests" run_pkg_tests
launch_p2 "root-tests" run_non_shell_tests
launch_p2 "shell-tests" python3 scripts/ci/lib/run_sharded_test.py ./internal/app/shell --shards "$SHELL_SHARDS"

if [ "$PARALLEL_WIN" -eq 1 ]; then
	launch_p2 "windows-cross" run_windows_cross
fi

p2_failed=0
for i in "${!p2_pids[@]}"; do
	name="${p2_names[$i]}"
	log="${p2_logs[$i]}"
	if wait "${p2_pids[$i]}"; then
		case "$name" in
			shell-tests|windows-cross)
				[ -s "$log" ] && cat "$log"
				;;
			pkg-tests)
				echo "OK  pkg 模块全量无头单元测试通过"
				;;
			root-tests)
				echo "OK  根模块非 shell 全部 ${#non_shell_pkgs[@]} 个包无头单元测试通过"
				;;
		esac
	else
		p2_failed=1
		echo "FAIL: 阶段 2 [$name] 失败：" >&2
		[ -s "$log" ] && cat "$log" >&2
	fi
done

if [ "$p2_failed" -ne 0 ]; then
	maybe_trim_go_cache
	exit 1
fi

if [ "$PARALLEL_WIN" -eq 0 ]; then
	echo "==> [阶段 2b] Windows 双模块全包交叉编译校验"
	run_windows_cross
fi

maybe_trim_go_cache
echo "ci-check: 双模块全量门禁、无头测试与 Windows 交叉编译全部通过。"
