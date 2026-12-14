#!/usr/bin/env bash
# Plume macOS .app 构建后无损瘦身与由内向外（Inside-Out）重签名脚本。
#
# 核心流程：
#   1. 提取原 .app 签名上下文（保留已有 Entitlements 与 Hardened Runtime 标志，支持 PLUME_CODESIGN_IDENTITY 覆盖）；
#   2. 对 Contents/{Resources,Frameworks} 下所有 Mach-O 动态库（libSqlitecore.dylib / libghostty-vt.dylib 等）
#      执行安全的 strip -x（仅剥离非全局局部调试符号，100% 保留 purego/dlopen 所需的全局导出符号）；
#   3. 清理 mygo build 重复拷入 Contents/Resources/icon.png 的冗余源图（macOS 已使用 AppIcon.icns），
#      并对 AppIcon.icns 内部 PNG 子块做像素级无损压缩；
#   4. 按 Apple 官方由内向外规范依次重签嵌套 .dylib、辅助二进制与外层 .app，刷新 CodeResources 密封哈希；
#   5. 强制执行 codesign --verify --deep --strict 与同架构 dlopen 动态加载核验，杜绝损坏签名流入产物。
#
# 用法：
#   bash scripts/build/slim_macos_app.sh [path/to/Plume.app ...]
#
# 可选环境变量：
#   PLUME_CODESIGN_IDENTITY     指定签名证书身份（默认 "-" 使用 ad-hoc 本地有效签名）
#   PLUME_CODESIGN_RUNTIME=1    使用正式证书签名时强制启用 Hardened Runtime (--options runtime)
#   PLUME_KEEP_BUNDLE_ICON_PNG=1 保留 Contents/Resources/icon.png（仅做无损压缩，不删除）

set -euo pipefail

if [ "$(uname -s)" != "Darwin" ]; then
	echo "SKIP slim_macos_app.sh: 当前宿主非 macOS，跳过 .app 动态库 strip 与 codesign。"
	exit 0
fi

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
OPTIMIZE_PY="$SCRIPT_DIR/optimize_assets.py"

for tool in strip codesign file plutil python3; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		echo "FAIL: 缺少 macOS 构建后处理必需系统工具: $tool" >&2
		exit 1
	fi
done

apps=()
if [ "$#" -gt 0 ]; then
	for arg in "$@"; do
		apps+=("$arg")
	done
else
	while IFS= read -r found; do
		[ -n "$found" ] && apps+=("$found")
	done < <(find "$REPO_ROOT/build" -maxdepth 3 -type d -name "*.app" 2>/dev/null | sort)
fi

if [ "${#apps[@]}" -eq 0 ]; then
	echo "FAIL: 未在 build/ 下找到待瘦身的 .app 包，请先执行 go tool mygo build 或显式传入 .app 路径。" >&2
	exit 1
fi

dir_bytes() {
	python3 - "$1" <<'PY'
import os, sys
total = 0
for root, _, files in os.walk(sys.argv[1]):
    for fn in files:
        fp = os.path.join(root, fn)
        if not os.path.islink(fp):
            total += os.path.getsize(fp)
print(total)
PY
}

TMP_WORK="$(umask 077 && mktemp -d "${TMPDIR:-/tmp}/plume-slim-app.XXXXXX")"
cleanup() {
	local rc=$?
	rm -rf "$TMP_WORK"
	return "$rc"
}
trap cleanup EXIT

HOST_ARCH="$(uname -m)"

slim_single_app() {
	local app_path="$1"
	if [ ! -d "$app_path" ] || [ ! -f "$app_path/Contents/Info.plist" ]; then
		echo "FAIL: 非合法的 macOS .app 目录: $app_path" >&2
		return 1
	fi

	local before_bytes
	before_bytes="$(dir_bytes "$app_path")"
	local app_label
	app_label="$(basename "$app_path")"
	echo "==> [slim-macos-app] 开始处理 ${app_path}（原始体积 $(python3 -c "print(f'{${before_bytes}/1048576:.2f} MiB')")）"

	# 1. 读取原有签名元数据（保留已有 Entitlements 与 Hardened Runtime 配置）
	local sign_id="${PLUME_CODESIGN_IDENTITY:--}"
	local sig_info=""
	sig_info="$(codesign -dvvv "$app_path" 2>&1 || true)"

	local use_runtime=0
	if [ "${PLUME_CODESIGN_RUNTIME:-0}" = "1" ]; then
		use_runtime=1
	elif printf '%s' "$sig_info" | grep -q "flags=.*runtime"; then
		use_runtime=1
	fi

	local ent_plist="$TMP_WORK/entitlements.plist"
	rm -f "$ent_plist"
	if codesign -d --entitlements :- --xml "$app_path" >"$ent_plist" 2>/dev/null; then
		if ! grep -q "<key>" "$ent_plist" 2>/dev/null; then
			rm -f "$ent_plist"
		fi
	else
		rm -f "$ent_plist"
	fi

	local main_exec=""
	main_exec="$(plutil -extract CFBundleExecutable raw -o - "$app_path/Contents/Info.plist" 2>/dev/null || true)"

	# 2. 扫描并 strip -x 全部嵌套 Mach-O 动态库（仅剥离非全局符号，保留全部导出符号供 purego/dlopen 调用）
	local dylibs=()
	local search_dirs=()
	[ -d "$app_path/Contents/Frameworks" ] && search_dirs+=("$app_path/Contents/Frameworks")
	[ -d "$app_path/Contents/Resources" ] && search_dirs+=("$app_path/Contents/Resources")

	if [ "${#search_dirs[@]}" -gt 0 ]; then
		while IFS= read -r cand; do
			[ -z "$cand" ] && continue
			local fdesc
			fdesc="$(file -b "$cand" 2>/dev/null || true)"
			if printf '%s' "$fdesc" | grep -qE "Mach-O.*(dynamically linked shared library|bundle)"; then
				dylibs+=("$cand")
			fi
		done < <(find "${search_dirs[@]}" -type f \( -name "*.dylib" -o -name "*.so" \) | sort)
	fi

	for dylib in "${dylibs[@]}"; do
		local orig_sz
		orig_sz="$(stat -f '%z' "$dylib")"
		local orig_mode
		orig_mode="$(stat -f '%Lp' "$dylib")"
		local tmp_dylib="$TMP_WORK/$(basename "$dylib").stripped"
		cp -p "$dylib" "$tmp_dylib"
		codesign --remove-signature "$tmp_dylib" >/dev/null 2>&1 || true
		local unsigned_orig_sz
		unsigned_orig_sz="$(stat -f '%z' "$tmp_dylib")"
		if ! strip -x "$tmp_dylib" 2>/dev/null; then
			# Zig 等非 Apple 链接器产出的 Mach-O（如 libghostty-vt.dylib）可能因 __LINKEDIT 尾隙被新版 cctools strip 拒绝，保留原样由后续重签与 dlopen 校验兜底。
			echo "  [strip -x] 跳过不兼容布局 $(basename "$dylib")（保留原样）"
			rm -f "$tmp_dylib"
			continue
		fi
		local new_sz
		new_sz="$(stat -f '%z' "$tmp_dylib")"
		if [ "$new_sz" -lt "$unsigned_orig_sz" ]; then
			chmod "$orig_mode" "$tmp_dylib"
			mv -f "$tmp_dylib" "$dylib"
			echo "  [strip -x] $(basename "$dylib"): $(python3 -c "print(f'{${orig_sz}/1024:.1f} KiB -> {${new_sz}/1024:.1f} KiB (-{(${unsigned_orig_sz}-${new_sz})/1024:.1f} KiB)')")"
		else
			rm -f "$tmp_dylib"
		fi
	done

	# 3. 清理冗余 Resources/icon.png 副本并无损压缩 AppIcon.icns 内嵌 PNG 流
	local bundle_icon_png="$app_path/Contents/Resources/icon.png"
	local bundle_icns="$app_path/Contents/Resources/AppIcon.icns"
	if [ -f "$bundle_icon_png" ] && [ -f "$bundle_icns" ] && [ "${PLUME_KEEP_BUNDLE_ICON_PNG:-0}" != "1" ]; then
		local icon_sz
		icon_sz="$(stat -f '%z' "$bundle_icon_png")"
		rm -f "$bundle_icon_png"
		echo "  [dedup-icon] 移除与 AppIcon.icns 重复的 Resources/icon.png（-$(python3 -c "print(f'{${icon_sz}/1024:.1f} KiB')")）"
	fi

	if [ -f "$OPTIMIZE_PY" ] && [ -d "$app_path/Contents/Resources" ]; then
		python3 "$OPTIMIZE_PY" --bundle-resources "$app_path/Contents/Resources"
	fi

	# 4. 由内向外（Inside-Out）重新签名，确保嵌套 Mach-O 与外层 CodeResources 哈希完全密封一致
	local inner_flags=(--force --sign "$sign_id")
	local outer_flags=(--force --sign "$sign_id")
	if [ "$sign_id" = "-" ]; then
		inner_flags+=(--timestamp=none)
		outer_flags+=(--timestamp=none)
	else
		inner_flags+=(--timestamp)
		outer_flags+=(--timestamp)
		if [ "$use_runtime" -eq 1 ]; then
			inner_flags+=(--options runtime)
			outer_flags+=(--options runtime)
		fi
	fi
	if [ -f "$ent_plist" ]; then
		outer_flags+=(--entitlements "$ent_plist")
	fi

	for dylib in "${dylibs[@]}"; do
		codesign "${inner_flags[@]}" "$dylib"
	done

	if [ -d "$app_path/Contents/MacOS" ]; then
		while IFS= read -r helper; do
			[ -z "$helper" ] && continue
			if [ "$(basename "$helper")" = "$main_exec" ]; then
				continue
			fi
			if file -b "$helper" 2>/dev/null | grep -q "Mach-O"; then
				codesign "${inner_flags[@]}" "$helper"
			fi
		done < <(find "$app_path/Contents/MacOS" -maxdepth 1 -type f | sort)
	fi

	codesign "${outer_flags[@]}" "$app_path"

	# 5. 严格验证整包签名、嵌套动态库签名与同架构内核 dlopen 可加载性
	codesign --verify --deep --strict "$app_path"
	for dylib in "${dylibs[@]}"; do
		codesign --verify --strict "$dylib"
		local fdesc
		fdesc="$(file -b "$dylib" 2>/dev/null || true)"
		if printf '%s' "$fdesc" | grep -q "$HOST_ARCH"; then
			python3 -c 'import ctypes, sys; ctypes.CDLL(sys.argv[1])' "$dylib"
		fi
	done

	local after_bytes
	after_bytes="$(dir_bytes "$app_path")"
	python3 - "$app_label" "$before_bytes" "$after_bytes" "${#dylibs[@]}" <<'PY'
import sys
name, b, a, n_dylib = sys.argv[1], int(sys.argv[2]), int(sys.argv[3]), int(sys.argv[4])
saved_kib = (b - a) / 1024.0
print(f"OK  [slim-macos-app] {name} 签名与 dlopen 校验通过（{n_dylib} 个 dylib 已 strip）："
      f"{b/1048576:.2f} MiB -> {a/1048576:.2f} MiB（净省 {saved_kib:.1f} KiB）")
PY
}

for app in "${apps[@]}"; do
	slim_single_app "$app"
done
