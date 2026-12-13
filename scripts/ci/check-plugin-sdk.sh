#!/usr/bin/env bash
# 离线 Go module proxy 协议冷构建验证 + 仓库外依赖门禁反例自动化验证。
# 1. 按 Go module proxy 协议（含规范大写转义 github.com/w!jiaaa/plume/pkg/@v/）打包当前 pkg/ 为临时 file:// 代理；
# 2. 在全新独立消费者模块、空 GOMODCACHE、无 replace、无 go.work 下执行 go get github.com/wJiaaa/plume/pkg/pluginsdk@v1.0.0 并构建，
#    校验其传递依赖仅含 github.com/wJiaaa/plume/pkg/* 与标准库；
# 3. 在仓库外临时副本上构造 12 项违禁反例（含 go list 部分输出后失败与 ADR-0005 原子分层/同域白名单边界），确认 check-imports.sh 全部非零退出且绝不印“全部符合”。

set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
CHECK_IMPORTS="$REPO_ROOT/scripts/ci/check-imports.sh"

TMP_BASE="$(mktemp -d "${TMPDIR:-/tmp}/plume-check-sdk.XXXXXX")"
cleanup() {
	local rc=$?
	# Go mod cache 下载的文件为只读，清理前补写权限。
	chmod -R u+w "$TMP_BASE" 2>/dev/null || true
	rm -rf "$TMP_BASE"
	return "$rc"
}
trap cleanup EXIT

PROXY_ROOT="$TMP_BASE/proxy"
MOD_DIR="$PROXY_ROOT/github.com/w!jiaaa/plume/pkg/@v"
CONSUMER_DIR="$TMP_BASE/consumer"
EMPTY_MODCACHE="$TMP_BASE/modcache"

mkdir -p "$MOD_DIR" "$CONSUMER_DIR" "$EMPTY_MODCACHE"

# 1. 构造标准 file:// Go module proxy（list / v1.0.0.info / v1.0.0.mod / v1.0.0.zip）。
printf 'v1.0.0\n' >"$MOD_DIR/list"
printf '{"Version":"v1.0.0","Time":"2026-12-01T00:00:00Z"}\n' >"$MOD_DIR/v1.0.0.info"
cp "$REPO_ROOT/pkg/go.mod" "$MOD_DIR/v1.0.0.mod"

python3 - "$REPO_ROOT/pkg" "$MOD_DIR/v1.0.0.zip" <<'PYEOF'
import os
import sys
import zipfile

pkg_root, zip_path = sys.argv[1], sys.argv[2]
prefix = "github.com/wJiaaa/plume/pkg@v1.0.0"

with zipfile.ZipFile(zip_path, "w", compression=zipfile.ZIP_DEFLATED) as zf:
    for dirpath, dirnames, filenames in os.walk(pkg_root):
        dirnames.sort()
        filenames.sort()
        for fn in filenames:
            if fn.endswith("_test.go") or fn.startswith("."):
                continue
            full = os.path.join(dirpath, fn)
            rel = os.path.relpath(full, pkg_root).replace(os.sep, "/")
            arcname = f"{prefix}/{rel}"
            zf.write(full, arcname)
PYEOF

# 2. 在全新独立消费者模块、空 GOMODCACHE、无 replace、无 go.work 下冷拉取并编译。
cat >"$CONSUMER_DIR/go.mod" <<'EOF'
module example.invalid/private-consumer

go 1.22.0
EOF

cat >"$CONSUMER_DIR/main.go" <<'EOF'
package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func main() {
	srv := pluginsdk.NewV2(pluginapi.Identity{
		ID:      "com.private.sample",
		Version: "1.0.0",
		API:     pluginapi.V2_0Range,
	})
	_ = srv.Tool("ping_echo", json.RawMessage(`{"type":"object","properties":{"msg":{"type":"string"}}}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		doc := uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            "status",
			Title:         "状态",
			Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "ok"}},
		}
		if err := doc.Validate(); err != nil {
			return pluginapi.ToolResult{}, err
		}
		_ = run.Host.PublishDocument(ctx, 1, doc)
		return pluginapi.ToolResult{Content: "ok", Output: json.RawMessage(`{"ok":true}`)}, nil
	})
	if len(os.Args) > 99 {
		_ = srv.Run(context.Background())
	}
}
EOF

echo "==> [1/2] & [2/2] 并行执行离线 file:// proxy 冷构建与 12 项仓库外反例门禁"

run_cold_proxy_build() {
	(
		cd "$CONSUMER_DIR"
		GOWORK=off GOSUMDB=off GOPROXY="file://$PROXY_ROOT" GOMODCACHE="$EMPTY_MODCACHE" \
			go get github.com/wJiaaa/plume/pkg/pluginsdk@v1.0.0
		GOWORK=off GOSUMDB=off GOPROXY="file://$PROXY_ROOT" GOMODCACHE="$EMPTY_MODCACHE" CGO_ENABLED=0 \
			go build -p "${PLUME_TEST_P:-2}" -o "$CONSUMER_DIR/consumer-bin" .
		GOWORK=off GOSUMDB=off GOPROXY="file://$PROXY_ROOT" GOMODCACHE="$EMPTY_MODCACHE" \
			go list -deps -json . >"$TMP_BASE/consumer-deps.json"
		GOWORK=off GOSUMDB=off GOPROXY="file://$PROXY_ROOT" GOMODCACHE="$EMPTY_MODCACHE" \
			go list -m all >"$TMP_BASE/consumer-mods.txt"
	)

	python3 - "$TMP_BASE/consumer-deps.json" "$TMP_BASE/consumer-mods.txt" <<'PYEOF'
import json
import sys

deps_path, mods_path = sys.argv[1], sys.argv[2]
with open(deps_path, "r", encoding="utf-8") as f:
    text = f.read()
dec = json.JSONDecoder()
idx, n = 0, len(text)
allowed = {
    "example.invalid/private-consumer",
    "github.com/wJiaaa/plume/pkg/internal/manifestcheck",
    "github.com/wJiaaa/plume/pkg/internal/strictjson",
    "github.com/wJiaaa/plume/pkg/pluginapi",
    "github.com/wJiaaa/plume/pkg/uischema",
    "github.com/wJiaaa/plume/pkg/pluginsdk",
    "github.com/wJiaaa/plume/pkg/pluginsdk/plugintest",
}
while idx < n:
    while idx < n and text[idx].isspace():
        idx += 1
    if idx >= n:
        break
    obj, idx = dec.raw_decode(text, idx)
    ip = obj.get("ImportPath", "")
    if ip not in allowed and not obj.get("Standard", False):
        print(f"FAIL: 外部消费者引入了非标准库/非 SDK 依赖: {ip}", file=sys.stderr)
        sys.exit(1)

with open(mods_path, "r", encoding="utf-8") as f:
    mods = [line.strip() for line in f if line.strip()]
want_mods = [
    "example.invalid/private-consumer",
    "github.com/wJiaaa/plume/pkg v1.0.0",
]
if mods != want_mods:
    print(f"FAIL: 消费者 go list -m all 异常: got={mods} want={want_mods}", file=sys.stderr)
    sys.exit(1)
print("OK  离线代理冷构建通过，消费者依赖图仅含 github.com/wJiaaa/plume/pkg/* 与标准库。")
PYEOF
}

# macOS APFS 优先使用 Copy-on-Write 克隆拷贝，Linux 或跨文件系统自动降级为 cp -R。
clone_copy_dir() {
	local src="$1"
	local dst="$2"
	cp -cR "$src" "$dst" 2>/dev/null || cp -R "$src" "$dst"
}

make_repo_copy() {
	local dest="$1"
	mkdir -p "$dest"
	cp "$REPO_ROOT/go.mod" "$REPO_ROOT/go.sum" "$dest/"
	cp "$REPO_ROOT"/*.go "$dest/"
	clone_copy_dir "$REPO_ROOT/resources" "$dest/resources"
	clone_copy_dir "$REPO_ROOT/internal" "$dest/internal"
	clone_copy_dir "$REPO_ROOT/pkg" "$dest/pkg"
}

assert_gate_fails() {
	local name="$1"
	local copy_dir="$2"
	local out_file="$TMP_BASE/neg-${name}.out"
	set +e
	PLUME_CHECK_ROOT="$copy_dir" PLUME_IMPORTS_JOBS="${PLUME_IMPORTS_JOBS:-2}" bash "$CHECK_IMPORTS" >"$out_file" 2>&1
	local rc=$?
	set -e
	if [ "$rc" -eq 0 ]; then
		echo "FAIL: 反例 [$name] 期望非零退出，但 check-imports.sh 返回 0" >&2
		cat "$out_file" >&2
		exit 1
	fi
	if grep -q "全部符合依赖白名单\|全部通过" "$out_file"; then
		echo "FAIL: 反例 [$name] 失败时不应输出通过文案" >&2
		cat "$out_file" >&2
		exit 1
	fi
	echo "OK  反例 [$name] 已被 check-imports.sh 拦截 (exit=$rc)"
}

# 启动离线代理冷构建，与下方反例并发执行。
run_cold_proxy_build >"$TMP_BASE/proxy.out" 2>&1 &
PROXY_PID=$!

# 并发槽控制（兼容 macOS Bash 3.2）：本地与 CI 默认 2 路并发（配内部 PLUME_IMPORTS_JOBS=2，峰值 <=4 路 go list），避免多会话叠加打满 CPU。
detect_neg_jobs() {
	if [ -n "${PLUME_SDK_JOBS:-}" ]; then
		echo "$PLUME_SDK_JOBS"
		return
	fi
	echo 2
}

MAX_JOBS="$(detect_neg_jobs)"
batch_pids=()
batch_names=()
batch_logs=()
any_failed=0

flush_batch() {
	local i
	for i in "${!batch_pids[@]}"; do
		if ! wait "${batch_pids[$i]}"; then
			any_failed=1
		fi
		if [ -f "${batch_logs[$i]}" ]; then
			cat "${batch_logs[$i]}"
		fi
	done
	batch_pids=()
	batch_names=()
	batch_logs=()
}

run_negative_case() {
	local name="$1"
	local rel_file="$2"
	local content="$3"
	local copy_dir="$TMP_BASE/neg-${name}"
	local log_file="$TMP_BASE/neg-${name}.log"
	(
		make_repo_copy "$copy_dir"
		printf '%s\n' "$content" >"$copy_dir/$rel_file"
		assert_gate_fails "$name" "$copy_dir"
	) >"$log_file" 2>&1 &
	batch_pids+=("$!")
	batch_names+=("$name")
	batch_logs+=("$log_file")
	if [ "${#batch_pids[@]}" -ge "$MAX_JOBS" ]; then
		flush_batch
	fi
}

# 反例 A：公共包 pkg/pluginapi 试图引入 internal 或 MyGo。
run_negative_case "pkg_imports_internal" "pkg/pluginapi/bad_import.go" \
'package pluginapi
import _ "plume/internal/infra/storage/prefs"'

# 反例 B：公共包 pkg/uischema 试图引入 MyGo。
run_negative_case "pkg_imports_mygo" "pkg/uischema/bad_mygo.go" \
'package uischema
import _ "github.com/egoist/mygo/ui"'

# 反例 C：UI 包 internal/ui/engines/pluginsurface 试图直引 plugin/host。
run_negative_case "ui_imports_pluginhost" "internal/ui/engines/pluginsurface/bad_host_import.go" \
'package pluginsurface
import _ "plume/internal/plugin/host"'

# 反例 D：宿主 internal/plugin/host 试图直引 pluginsdk。
run_negative_case "pluginhost_imports_pluginsdk" "internal/plugin/host/bad_sdk_import.go" \
'package pluginhost
import _ "github.com/wJiaaa/plume/pkg/pluginsdk"'

# 反例 E：根模块 go list 在输出部分合法包后遇到包声明冲突中途失败（验证绝不吞退出码或印通过）。
run_negative_case "root_golist_partial_failure" "internal/core/workspace/broken_pkg.go" \
'package conflicting_pkg'

# 反例 F：pkg/ 模块 go list 在输出部分合法包后遇到包声明冲突中途失败（验证绝不吞退出码或印通过）。
run_negative_case "pkg_golist_partial_failure" "pkg/uischema/broken_pkg.go" \
'package conflicting_pkg'

# 反例 G：pkg/pluginapi 越界互引 pkg/uischema（验证公共包内部零互依白名单矩阵）。
run_negative_case "pluginapi_imports_uischema" "pkg/pluginapi/bad_cross.go" \
'package pluginapi
import _ "github.com/wJiaaa/plume/pkg/uischema"'

# 反例 H：桌面主壳 internal/app/shell 越界直引 internal/plugin/host（ADR-0002 & ADR-0005 必须经 plugin/runtime）。
run_negative_case "shell_imports_pluginhost" "internal/app/shell/bad_host_import.go" \
'package shell
import _ "plume/internal/plugin/host"'

# 反例 I：底层领域包 internal/core/workspace 反向依赖 internal/app/shell（ADR-0005 严格单向分层）。
run_negative_case "domain_imports_shell" "internal/core/workspace/bad_shell_import.go" \
'package workspace
import _ "plume/internal/app/shell"'

# 反例 J：垂直业务域横向越界互引 panel/git -> settings/dialog（ADR-0005 严禁兄弟大域横向耦合）。
run_negative_case "cross_domain_panel_imports_settings" "internal/app/panel/git/bad_cross_domain.go" \
'package git
import _ "plume/internal/app/settings/dialog"'

# 反例 K：共享状态内核 internal/app/state 反向依赖业务域 panel/files（锁死 internal/app/* 白名单不可绕过）。
run_negative_case "state_imports_panel" "internal/app/state/bad_panel_import.go" \
'package state
import _ "plume/internal/app/panel/files"'

# 反例 L：同业务域内逆向越界依赖 settings/providers -> settings/dialog（锁死同大域原子包 DAG 不可绕过）。
run_negative_case "settings_providers_imports_dialog" "internal/app/settings/providers/bad_reverse.go" \
'package providers
import _ "plume/internal/app/settings/dialog"'

flush_batch

if ! wait "$PROXY_PID"; then
	any_failed=1
fi
cat "$TMP_BASE/proxy.out"

if [ "$any_failed" -ne 0 ]; then
	exit 1
fi

echo "check-plugin-sdk: 离线代理冷构建与 12 项仓库外反例门禁全部通过。"
