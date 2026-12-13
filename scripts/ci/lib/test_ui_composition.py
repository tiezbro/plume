#!/usr/bin/env python3
"""独立单责正反例夹具自测矩阵：验证 scripts/ci/check-ui-composition.sh 的 U1–U7 Go AST 规则、
全部白名单、注释/测试/生成文件豁免、双向棘轮基线、CLI 校验与 0700 安全缓存回退精确生效且零误报。"""

from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tempfile
import time


def write_file(root: str, rel: str, content: str) -> None:
    full = os.path.join(root, rel)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "w", encoding="utf-8") as f:
        f.write(content)


def run_gate(
    repo_root: str,
    check_root: str,
    args: list[str] | None = None,
    extra_env: dict[str, str] | None = None,
) -> tuple[int, str, str]:
    script = os.path.join(repo_root, "scripts/ci/check-ui-composition.sh")
    env = os.environ.copy()
    env["PLUME_CHECK_ROOT"] = check_root
    env.pop("PLUME_UI_COMP_BASELINE", None)
    if extra_env:
        env.update(extra_env)
    cmd = ["bash", script] + (args or [])
    proc = subprocess.run(cmd, capture_output=True, text=True, env=env, cwd=repo_root)
    return proc.returncode, proc.stdout, proc.stderr


def make_clean_fixture(root: str) -> None:
    """构造覆盖 U1–U7 全部合法惯用法、白名单路径与豁免机制的洁净正例仓库。"""
    # 1. U1 白名单：clickable_box.go（验证 U5 0 参 spec.Selected() 不误报）与 engines/markdown/image.go（独立 markdown.Theme 无主题辅助）
    write_file(
        root,
        "internal/ui/atoms/primitive/clickable_box.go",
        """package primitive

import "github.com/egoist/mygo/ui"

type BoxSpec struct {
	Selected func() bool
}

func ClickableBox(spec BoxSpec) ui.Element {
	readSel := func() bool { return spec.Selected != nil && spec.Selected() }
	return ui.ButtonBase().Checked(readSel)
}
""",
    )
    write_file(
        root,
        "internal/ui/engines/markdown/image.go",
        """package markdown

import "github.com/egoist/mygo/ui"

func newMarkdownImageActionButton() ui.Element {
	return ui.ButtonBase()
}
""",
    )

    # 2. U2 白名单目录与独立离线 Markdown 语法色板（engines/markdown/syntax/theme.go）
    for rel, pkg in [
        ("internal/ui/tokens/theme/palette.go", "theme"),
        ("internal/ui/tokens/codetheme/presets.go", "codetheme"),
        ("internal/ui/tokens/icons/brand.go", "icons"),
        ("internal/ui/atoms/mascot/colors.go", "mascot"),
        ("internal/ui/engines/markdown/syntax/theme.go", "syntax"),
    ]:
        write_file(
            root,
            rel,
            f"""package {pkg}

import s "github.com/egoist/mygo/style"

var AllowedColor = s.Hex("#007AFF")

func AllowedDynamic(norm string) s.Color {{ return s.Hex(norm) }}
""",
        )

    # 3. U3 唯一白名单：internal/ui/atoms/layout/**
    write_file(
        root,
        "internal/ui/atoms/layout/native_scroll.go",
        """package layout

import "github.com/egoist/mygo/ui"

func NativeScroll() ui.Element {
	return ui.Scroll()
}
""",
    )

    # 4. U6 白名单：markdown/syntax/** 与 markdown/diagram/math_symbols.go
    write_file(
        root,
        "internal/ui/engines/markdown/syntax/symbols.go",
        """package syntax

var SyntaxIcon = "🚀 ✅"
""",
    )
    write_file(
        root,
        "internal/ui/engines/markdown/diagram/math_symbols.go",
        """package diagram

var MathSymbols = map[string]string{
	"clubsuit": "♣",
	"spadesuit": "♠",
	"checkmark": "✓",
}
""",
    )

    # 5. U7 唯一白名单：internal/app/state/kit/overlay.go
    write_file(
        root,
        "internal/app/state/kit/overlay.go",
        """package kit

import "github.com/egoist/mygo/ui"

func MountDiffBarrier(fn func()) {
	ui.Dynamic(fn)
}
""",
    )

    # 6. 非白名单合规正例（验证注释豁免、非 style 包 Hex、U5 回调/getter/AccessSelected、U6 注释与码点表、U7 DynamicOn/s.Dynamic/Show）
    write_file(
        root,
        "internal/ui/molecules/sample/clean_widget.go",
        """package sample

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 注释里的 ui.ButtonBase()、s.Hex("#112233")、ui.Scroll()、el.Mask(m)、painter.ClipPath(&p, fn)、
// el.Selected(true)、ui.Dynamic(fn) 以及 Emoji 🚀 ✅ ✓ 全部必须被 AST 忽略，不得误报。
/* 块注释同理：ui.ButtonBase() s.Hex("#abcdef") ClipPath( 🔥 */

type Spec struct {
	Selected func() bool
}

type dataStore struct{}

func (dataStore) Selected(id string) bool { return id != "" }

type customParser struct{}

func (customParser) Hex(v string) string { return v }

var emojiRanges = [][2]rune{{0x1F300, 0x1FAFF}, {0x2600, 0x27BF}}

func RenderClean(spec Spec, norm string, store dataStore, keySig func() int, show func() bool) ui.Element {
	_ = emojiRanges
	var cp customParser
	_ = cp.Hex("#123456")
	_ = cp.Hex(norm)

	if spec.Selected != nil && spec.Selected() {
		_ = "plain-text-only"
	}
	if store.Selected("row-1") {
		_ = "ok"
	}
	ok := store.Selected("row-2")
	_ = ok

	// 局部遮蔽验证：块内 btn 为元素，块外同名 model 非元素不应污染。
	if show() {
		btn := ui.Box()
		btn.AccessSelected(spec.Selected)
	}

	ui.DynamicOn(keySig, func(int) {})
	ui.Show(show, func() {})
	return ui.Box().Style(s.Dynamic(func() s.Attr { return s.NoShrink(true) })).AccessSelected(spec.Selected)
}
""",
    )

    # 7. internal/app 合法示例（U6 仅限 internal/ui/**；U4 注释放行；U7 s.Dynamic 放行）
    write_file(
        root,
        "internal/app/chat/clean_chat.go",
        """package chat

import (
	st "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 注释：ui.ButtonBase() ClipPath( ui.Dynamic(
const appLabel = "🚀"

func RenderChat(show func() bool) ui.Element {
	ui.Show(show, func() {})
	return ui.Box().Style(st.Dynamic(func() st.Attr { return st.NoShrink(true) }))
}
""",
    )

    # 8. internal/core 合规示例（U1–U6 仅限 internal/{ui,app}，不误伤网络掩码 ip.Mask 等；U7 覆盖 internal/**）
    write_file(
        root,
        "internal/core/netutil/mask.go",
        """package netutil

type IP struct{}

func (IP) Mask(m int) int { return m }

func Apply(ip IP) int {
	return ip.Mask(24)
}
""",
    )

    # 9. 自动跳过的 *_test.go、testdata/、vendor/、// Code generated 文件（故意放全部违规验证不误报）
    write_file(
        root,
        "internal/ui/molecules/sample/clean_widget_test.go",
        """package sample

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func testViolations(p interface{ ClipPath(any, func()) }) {
	_ = ui.ButtonBase().Selected(true)
	_ = s.Hex("#ff0000")
	_ = ui.Scroll()
	p.ClipPath(nil, func() {})
	_ = "🚀"
	ui.Dynamic(func() {})
}
""",
    )
    write_file(
        root,
        "internal/ui/molecules/sample/testdata/fixture.go",
        """package testdata

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func bad() {
	_ = ui.ButtonBase()
	_ = s.Hex("#111111")
	_ = ui.Scroll()
	_ = "🔥"
	ui.Dynamic(func() {})
}
""",
    )
    write_file(
        root,
        "internal/ui/molecules/sample/generated_gen.go",
        """// Code generated by tool. DO NOT EDIT.

package sample

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func genBad() {
	_ = ui.ButtonBase().Selected(true)
	_ = s.Hex("#222222")
	_ = ui.Scroll()
	_ = "✅"
	ui.Dynamic(func() {})
}
""",
    )


def main() -> int:
    if len(sys.argv) != 2:
        print("用法: test_ui_composition.py <repo_root>", file=sys.stderr)
        return 2
    repo_root = os.path.abspath(sys.argv[1])
    t0 = time.monotonic()
    failures: list[str] = []
    passed = 0

    def record_pass(_label: str) -> None:
        nonlocal passed
        passed += 1

    # 1. 洁净正例全通过测试（默认基线、--no-baseline、--report）
    pos_tmp = tempfile.mkdtemp(prefix="plume-uicomp-pos-")
    try:
        make_clean_fixture(pos_tmp)
        for label, args in [
            ("POS-clean-default", []),
            ("POS-clean-no-baseline", ["--no-baseline"]),
            ("POS-clean-report", ["--report", "--summary-only"]),
        ]:
            rc, out, err = run_gate(repo_root, pos_tmp, args)
            if rc != 0:
                failures.append(f"[{label}] 期望正例通过却失败 (rc={rc}):\nstdout={out}\nstderr={err}")
            else:
                record_pass(label)
    finally:
        shutil.rmtree(pos_tmp, ignore_errors=True)

    # 2. CLI 参数校验测试
    cli_cases = [
        ("CLI-help", ["--help"], 0, "用法:"),
        ("CLI-short-help", ["-h"], 0, "用法:"),
        ("CLI-unknown-flag", ["--bogus"], 2, "未知参数"),
        ("CLI-mutual-exclusive", ["--report", "--no-baseline"], 2, "选项互斥"),
        ("CLI-summary-without-report", ["--summary-only"], 2, "--summary-only 仅支持配合 --report"),
    ]
    cli_tmp = tempfile.mkdtemp(prefix="plume-uicomp-cli-")
    try:
        make_clean_fixture(cli_tmp)
        for name, args, expect_rc, expect_substr in cli_cases:
            rc, out, err = run_gate(repo_root, cli_tmp, args)
            combined = out + err
            if rc != expect_rc or expect_substr not in combined:
                failures.append(
                    f"[{name}] 期望 rc={expect_rc} 且含 {expect_substr!r}，实际 rc={rc}\nout={out}\nerr={err}"
                )
            else:
                record_pass(name)
    finally:
        shutil.rmtree(cli_tmp, ignore_errors=True)

    # 3. 安全缓存回退测试（XDG_CACHE_HOME 指向 0777 不可信目录时回退 mktemp -d 正常执行）
    fb_tmp = tempfile.mkdtemp(prefix="plume-uicomp-fb-")
    try:
        make_clean_fixture(fb_tmp)
        unsafe_cache = os.path.join(fb_tmp, "unsafe_xdg")
        os.makedirs(os.path.join(unsafe_cache, "plume-ci-ast"), exist_ok=True)
        os.chmod(os.path.join(unsafe_cache, "plume-ci-ast"), 0o777)
        rc, out, err = run_gate(repo_root, fb_tmp, [], {"XDG_CACHE_HOME": unsafe_cache})
        if rc != 0:
            failures.append(f"[SAFE-cache-fallback] 安全回退执行失败 (rc={rc}):\n{err}")
        else:
            record_pass("SAFE-cache-fallback")
    finally:
        shutil.rmtree(fb_tmp, ignore_errors=True)

    # 4. 防空扫描误绿守卫
    empty_tmp = tempfile.mkdtemp(prefix="plume-uicomp-empty-")
    try:
        rc, out, err = run_gate(repo_root, empty_tmp)
        if rc == 0 or "拒绝空扫描误绿" not in err:
            failures.append(f"[GUARD-empty-scan] 期望拒绝空扫描误绿，实际 rc={rc} err={err}")
        else:
            record_pass("GUARD-empty-scan")
    finally:
        shutil.rmtree(empty_tmp, ignore_errors=True)

    # 5. U1–U7 独立单责反例矩阵（每条规则单点触发并校验精准行号、规则编号与无误报串扰）
    neg_cases: list[tuple[str, str, str, str, str, list[str]]] = [
        (
            "U1a-bare-buttonbase-ui",
            "internal/ui/molecules/bad/btn.go",
            """package bad

import "github.com/egoist/mygo/ui"

func Make() ui.Element {
	return ui.ButtonBase()
}
""",
            "[U1]",
            "internal/ui/molecules/bad/btn.go:6",
            ["[U2]", "[U5]"],
        ),
        (
            "U1b-bare-buttonbase-aliased-app",
            "internal/app/chat/bad_btn.go",
            """package chat

import myui "github.com/egoist/mygo/ui"

func Make() myui.Element {
	return myui.ButtonBase()
}
""",
            "[U1]",
            "internal/app/chat/bad_btn.go:6",
            [],
        ),
        (
            "U2a-style-hex-literal",
            "internal/ui/molecules/bad/color.go",
            """package bad

import s "github.com/egoist/mygo/style"

var Red = s.Hex("#FF0000")
""",
            "[U2]",
            "internal/ui/molecules/bad/color.go:5",
            [],
        ),
        (
            "U2b-uistyle-hex-literal-concat",
            "internal/app/panel/bad_color.go",
            """package panel

import st "github.com/egoist/mygo/ui/style"

var Blue = st.Hex("#" + "007AFF")
""",
            "[U2]",
            "internal/app/panel/bad_color.go:5",
            [],
        ),
        (
            "U2c-style-hex-variable",
            "internal/app/panel/bad_color_var.go",
            """package panel

import s "github.com/egoist/mygo/style"

func DynamicBad(raw string) s.Color {
	return s.Hex(raw)
}
""",
            "[U2]",
            "internal/app/panel/bad_color_var.go:6",
            [],
        ),
        (
            "U3-bare-scroll",
            "internal/app/sidebar/bad_scroll.go",
            """package sidebar

import "github.com/egoist/mygo/ui"

func MakeScroll() ui.Element {
	return ui.Scroll()
}
""",
            "[U3]",
            "internal/app/sidebar/bad_scroll.go:6",
            [],
        ),
        (
            "U4a-element-mask",
            "internal/ui/atoms/bad/mask.go",
            """package bad

import "github.com/egoist/mygo/ui"

func BadMask(el, m ui.Element) {
	el.Mask(m)
}
""",
            "[U4]",
            "internal/ui/atoms/bad/mask.go:6",
            [],
        ),
        (
            "U4b-painter-clippath",
            "internal/app/settings/bad_clip.go",
            """package settings

type painter interface{ ClipPath(any, func()) }

func BadClip(p painter) {
	p.ClipPath(nil, func() {})
}
""",
            "[U4]",
            "internal/app/settings/bad_clip.go:6",
            [],
        ),
        (
            "U4c-bare-clippath",
            "internal/ui/engines/bad/clip.go",
            """package bad

func ClipPath(p any, fn func()) {}

func BadBareClip() {
	ClipPath(nil, func() {})
}
""",
            "[U4]",
            "internal/ui/engines/bad/clip.go:6",
            [],
        ),
        (
            "U5a-element-chain-selected",
            "internal/ui/engines/bad/tabs.go",
            """package bad

import "github.com/egoist/mygo/ui"

func BadTab(isSel func() bool) ui.Element {
	return ui.Box().Label("Tab").Selected(isSel)
}
""",
            "[U5]",
            "internal/ui/engines/bad/tabs.go:6",
            ["[U1]"],
        ),
        (
            "U5b-element-var-selected",
            "internal/app/panel/bad_sel.go",
            """package panel

import "github.com/egoist/mygo/ui"

func Decorate(el ui.Element, active bool) {
	el.Selected(active)
}
""",
            "[U5]",
            "internal/app/panel/bad_sel.go:6",
            [],
        ),
        (
            "U5c-local-assigned-element-selected",
            "internal/app/panel/bad_sel_local.go",
            """package panel

import "github.com/egoist/mygo/ui"

func Build(active func() bool) {
	item := ui.Row().Key("r1")
	item.Selected(active)
}
""",
            "[U5]",
            "internal/app/panel/bad_sel_local.go:7",
            [],
        ),
        (
            "U5d-chained-parent-selected",
            "internal/app/panel/bad_sel_chain.go",
            """package panel

type widget interface {
	Selected(any) widget
	OnClick(func()) widget
}

func Attach(w widget) {
	w.Selected(true).OnClick(func() {})
}
""",
            "[U5]",
            "internal/app/panel/bad_sel_chain.go:9",
            [],
        ),
        (
            "U5e-row-surface-selected",
            "internal/app/sidebar/bad_row_sel.go",
            """package sidebar

type rowSpec struct{}

type rowEl interface {
	Selected(any) rowEl
}

type actionPkg struct{}

func (actionPkg) RowSurface(rowSpec) rowEl { return nil }

func BuildRow(action actionPkg) {
	el := action.RowSurface(rowSpec{})
	el.Selected(true)
}
""",
            "[U5]",
            "internal/app/sidebar/bad_row_sel.go:15",
            [],
        ),
        (
            "U6a-emoji-direct-literal",
            "internal/ui/atoms/bad/emoji.go",
            """package bad

const Title = "Launch 🚀"
""",
            "[U6]",
            "internal/ui/atoms/bad/emoji.go:3",
            [],
        ),
        (
            "U6b-emoji-unicode-escape",
            "internal/ui/molecules/bad/emoji_esc.go",
            """package bad

const Badge = "\\u2705 done"
""",
            "[U6]",
            "internal/ui/molecules/bad/emoji_esc.go:3",
            [],
        ),
        (
            "U6c-emoji-raw-string-range-2600",
            "internal/ui/engines/bad/emoji_raw.go",
            """package bad

const Sun = `☀`
""",
            "[U6]",
            "internal/ui/engines/bad/emoji_raw.go:3",
            [],
        ),
        (
            "U7a-bare-dynamic-ui",
            "internal/ui/molecules/bad/dyn.go",
            """package bad

import "github.com/egoist/mygo/ui"

func BadDyn() {
	ui.Dynamic(func() {})
}
""",
            "[U7]",
            "internal/ui/molecules/bad/dyn.go:6",
            [],
        ),
        (
            "U7b-bare-dynamic-core-aliased",
            "internal/core/bad/dyn.go",
            """package bad

import myui "github.com/egoist/mygo/ui"

func BadDynCore() {
	myui.Dynamic(func() {})
}
""",
            "[U7]",
            "internal/core/bad/dyn.go:6",
            [],
        ),
    ]

    for name, rel, content, expect_rule, expect_loc, forbid_substrs in neg_cases:
        tmp = tempfile.mkdtemp(prefix=f"plume-uicomp-{name}-")
        try:
            make_clean_fixture(tmp)
            write_file(tmp, rel, content)
            rc, out, err = run_gate(repo_root, tmp)
            if rc == 0:
                failures.append(f"[NEG {name}] 期望拦截失败却放行! stdout={out}")
            elif expect_rule not in err or expect_loc not in err:
                failures.append(
                    f"[NEG {name}] 未同时命中 {expect_rule!r} 与 {expect_loc!r}；实际 stderr:\n{err}"
                )
            else:
                bad_forbid = [f for f in forbid_substrs if f in err]
                if bad_forbid:
                    failures.append(f"[NEG {name}] 出现不应同时触发的规则 {bad_forbid}；stderr:\n{err}")
                else:
                    record_pass(f"NEG {name}")
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    # 6. 默认零豁免锁门与显式双向棘轮基线全生命周期自测矩阵
    base_tmp = tempfile.mkdtemp(prefix="plume-uicomp-base-")
    try:
        make_clean_fixture(base_tmp)
        base_file = os.path.join(base_tmp, "scripts/ci/ui-composition-baseline.txt")
        ratchet_env = {"PLUME_UI_COMP_BASELINE": base_file}

        # 6a-0. 洁净仓库运行 --update-baseline 生成 0 条目基线，默认零豁免模式 PASS
        rc, out, err = run_gate(repo_root, base_tmp, ["--update-baseline"])
        if rc != 0:
            failures.append(f"[BASE-clean-update] 洁净仓库 --update-baseline 失败 (rc={rc}): {err}")
        else:
            rc2, out2, err2 = run_gate(repo_root, base_tmp)
            if rc2 != 0:
                failures.append(f"[BASE-clean-zero-default] 0 条目基线默认校验应通过 (rc={rc2}): {err2}")
            else:
                record_pass("BASE-clean-zero-default")

        write_file(
            base_tmp,
            "internal/app/legacy/legacy_view.go",
            """package legacy

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func LegacyButtons() (ui.Element, ui.Element, s.Color) {
	return ui.ButtonBase(), ui.ButtonBase(), s.Hex("#112233")
}
""",
        )

        # 6a. --update-baseline 生成规范字典序基线
        rc, out, err = run_gate(repo_root, base_tmp, ["--update-baseline"])
        if rc != 0:
            failures.append(f"[BASE-update] --update-baseline 失败 (rc={rc}): {err}")
        else:
            data_lines = [
                ln.strip()
                for ln in open(base_file, encoding="utf-8").read().splitlines()
                if ln.strip() and not ln.strip().startswith("#")
            ]
            expected_lines = [
                "U1 internal/app/legacy/legacy_view.go 2",
                "U2 internal/app/legacy/legacy_view.go 1",
            ]
            if data_lines != expected_lines:
                failures.append(f"[BASE-format] 期望基线 {expected_lines}，实际 {data_lines}")
            else:
                record_pass("BASE-update-and-format")

        # 6a-2. 生产默认零豁免锁门：即使默认基线文件含匹配条目，无 PLUME_UI_COMP_BASELINE 仍必须 FAIL
        rc, out, err = run_gate(repo_root, base_tmp)
        if rc == 0 or "已锁死零基线" not in err:
            failures.append(f"[BASE-default-zero-lock] 默认模式应拒绝非空基线豁免，实际 rc={rc} out={out} err={err}")
        else:
            record_pass("BASE-default-zero-lock")

        # 6b. 显式 PLUME_UI_COMP_BASELINE 启用双向棘轮：精确匹配 PASS（含自定义路径）
        rc, out, err = run_gate(repo_root, base_tmp, [], ratchet_env)
        if rc != 0:
            failures.append(f"[BASE-exact-pass] 显式基线精确匹配应通过 (rc={rc}): {err}")
        else:
            record_pass("BASE-exact-pass")

        alt_base = os.path.join(base_tmp, "custom-baseline.txt")
        shutil.copyfile(base_file, alt_base)
        rc, out, err = run_gate(repo_root, base_tmp, [], {"PLUME_UI_COMP_BASELINE": alt_base})
        if rc != 0:
            failures.append(f"[BASE-env-override] 自定义基线路径应通过 (rc={rc}): {err}")
        else:
            record_pass("BASE-env-override")

        # 6c. --no-baseline 忽略显式基线报红；--report 返回 0 且包含规则统计
        rc, out, err = run_gate(repo_root, base_tmp, ["--no-baseline"], ratchet_env)
        if rc == 0 or "internal/app/legacy/legacy_view.go:9 [U1]" not in err:
            failures.append(f"[BASE-no-baseline] 期望忽略基线报红，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-no-baseline")

        rc, out, err = run_gate(repo_root, base_tmp, ["--report"])
        if rc != 0 or "UI/UX 组合规范全仓扫描汇总" not in out:
            failures.append(f"[BASE-report] 期望 --report 返回 0 且含汇总，实际 rc={rc} out={out} err={err}")
        else:
            record_pass("BASE-report")

        # 6d. 基线外新文件新增违规 -> FAIL
        write_file(
            base_tmp,
            "internal/app/legacy/new_bad.go",
            """package legacy

import "github.com/egoist/mygo/ui"

func NewBad() ui.Element { return ui.ButtonBase() }
""",
        )
        rc, out, err = run_gate(repo_root, base_tmp, [], ratchet_env)
        if rc == 0 or "internal/app/legacy/new_bad.go" not in err:
            failures.append(f"[BASE-new-file-fail] 新增文件违规应被拦截，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-new-file-fail")
        os.remove(os.path.join(base_tmp, "internal/app/legacy/new_bad.go"))

        # 6e. 基线内文件违规数超过基线（U1: 2 -> 3）-> FAIL
        write_file(
            base_tmp,
            "internal/app/legacy/legacy_view.go",
            """package legacy

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func LegacyButtons() (ui.Element, ui.Element, ui.Element, s.Color) {
	return ui.ButtonBase(), ui.ButtonBase(), ui.ButtonBase(), s.Hex("#112233")
}
""",
        )
        rc, out, err = run_gate(repo_root, base_tmp, [], ratchet_env)
        if rc == 0 or "实际 3 > 基线 2" not in err:
            failures.append(f"[BASE-exceed-fail] 超基线计数应拦截，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-exceed-fail")

        # 6f. 双向棘轮核心断言：实际下降（U1: 2 -> 1）-> FAIL 并提示下调计数！
        write_file(
            base_tmp,
            "internal/app/legacy/legacy_view.go",
            """package legacy

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func LegacyButtons() (ui.Element, s.Color) {
	return ui.ButtonBase(), s.Hex("#112233")
}
""",
        )
        rc, out, err = run_gate(repo_root, base_tmp, [], ratchet_env)
        if rc == 0 or "实际 1 < 基线 2" not in err:
            failures.append(f"[BASE-ratchet-lower-fail] 实际低于基线必须 FAIL 提示下调，实际 rc={rc} out={out} err={err}")
        else:
            record_pass("BASE-ratchet-lower-fail")

        # 6g. 双向棘轮核心断言：文件已清零（U1: 2 -> 0, U2: 1 -> 0）但仍留基线 -> FAIL 并提示删除条目！
        write_file(
            base_tmp,
            "internal/app/legacy/legacy_view.go",
            """package legacy

func LegacyButtons() int { return 0 }
""",
        )
        rc, out, err = run_gate(repo_root, base_tmp, [], ratchet_env)
        if rc == 0 or "实际 0 < 基线 2" not in err or "实际 0 < 基线 1" not in err:
            failures.append(f"[BASE-ratchet-zero-fail] 已清零基线条目必须 FAIL 提示删除，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-ratchet-zero-fail")

        # 6h. 双向棘轮核心断言：基线内文件已被删除 -> FAIL 并提示清理过期项！
        os.remove(os.path.join(base_tmp, "internal/app/legacy/legacy_view.go"))
        rc, out, err = run_gate(repo_root, base_tmp, [], ratchet_env)
        if rc == 0 or "已不存在或非手写生产文件" not in err:
            failures.append(f"[BASE-stale-deleted-fail] 已删除基线文件必须 FAIL 提示清理，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-stale-deleted-fail")

        # 6i. 非法基线文件格式报错
        bad_base = os.path.join(base_tmp, "bad-baseline.txt")
        with open(bad_base, "w", encoding="utf-8") as f:
            f.write("U9 internal/app/legacy/x.go 1\n")
        rc, out, err = run_gate(repo_root, base_tmp, [], {"PLUME_UI_COMP_BASELINE": bad_base})
        if rc == 0 or "未知规则" not in err:
            failures.append(f"[BASE-invalid-rule] 非法基线规则应报错，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-invalid-rule")
    finally:
        shutil.rmtree(base_tmp, ignore_errors=True)

    elapsed = time.monotonic() - t0
    if failures:
        for f in failures:
            print(f"FAIL: {f}", file=sys.stderr)
        return 1

    print(
        f"OK  check-ui-composition --self-test: 3 正例 + {len(cli_cases)} 参数校验 + "
        f"1 安全缓存回退 + 1 防空扫描守卫 + {len(neg_cases)} 独立单责反例 + 13 零基线锁门与双向棘轮用例"
        f"（共 {passed} 项）全部精确通过（{elapsed:.2f}s）！"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
