#!/usr/bin/env python3
"""独立单责正反例夹具自测矩阵：验证 scripts/ci/check-backend-contracts.sh 的 B1–B7 Go AST 规则、
全部白名单、注释/测试/生成文件豁免、双向棘轮基线、字典序校验、CLI 校验与 0700 安全缓存回退精确生效且零误报。"""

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
    script = os.path.join(repo_root, "scripts/ci/check-backend-contracts.sh")
    env = os.environ.copy()
    env["PLUME_CHECK_ROOT"] = check_root
    env.pop("PLUME_BACKEND_CONTRACTS_BASELINE", None)
    if extra_env:
        env.update(extra_env)
    cmd = ["bash", script] + (args or [])
    proc = subprocess.run(cmd, capture_output=True, text=True, env=env, cwd=repo_root)
    return proc.returncode, proc.stdout, proc.stderr


def make_clean_fixture(root: str) -> None:
    """构造覆盖 B1–B7 全部合法惯用法、白名单路径与豁免机制的洁净正例仓库。"""
    # 1. pkg/** 纯净包（B1/B4/B5 合规：单轨结构体、纯净 doc.go、非 os 写盘、命名边界）
    write_file(
        root,
        "pkg/sample/doc.go",
        """// Package sample 提供独立契约正例。
package sample
""",
    )
    write_file(
        root,
        "pkg/sample/types.go",
        """package sample

import "os"

// Spec 仅包含单轨字段与边界命名（Func/For/Reader/Fn 单独出现不算双轨）。
type Spec struct {
	Title       func() string
	Func        func()
	For         string
	Reader      string
	Fn          int
	Nested      struct {
		TitleFunc func() string
	}
}

// pkg/** 不在 B2 拦截范围（B2 范围限定 internal/{infra,core,plugin,app}/**）。
func SaveContract(p string, b []byte) error {
	return os.WriteFile(p, b, 0o600)
}
""",
    )

    # 2. B2 精确白名单路径全覆盖
    b2_whitelist_files = [
        ("internal/infra/storage/atomicfile/doc.go", "// Package atomicfile 提供原子落盘。\npackage atomicfile\n"),
        (
            "internal/infra/storage/atomicfile/write.go",
            """package atomicfile

import "os"

func WritePrivate(p string, b []byte) error {
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}
""",
        ),
        (
            "internal/core/workspace/fileops.go",
            """// Package workspace 处理用户工作区文件操作。
package workspace

import "os"

func RenameUserFile(a, b string) error { return os.Rename(a, b) }
""",
        ),
        (
            "internal/core/agent/tools/tool_write_atomic.go",
            """// Package tools 提供工作区原子写工具。
package tools

import "os"

func CommitTmp(a, b string) error { return os.Rename(a, b) }
""",
        ),
        (
            "internal/core/agent/runtime/lsp/workspace_edit.go",
            """// Package lsp 应用工作区编辑。
package lsp

import "os"

func ApplyEdit(a, b string) error { return os.Rename(a, b) }
""",
        ),
        (
            "internal/app/panel/files/panel_files_ops.go",
            """// Package files 提供工作区文件树操作。
package files

import "os"

func RenameEntry(a, b string) error { return os.Rename(a, b) }
""",
        ),
        (
            "internal/app/panel/files/panel_files_search.go",
            """package files

import "os"

func TouchEntry(p string) error { return os.WriteFile(p, nil, 0o644) }
""",
        ),
        (
            "internal/app/panel/frame/diagnostics/trace_history.go",
            """// Package diagnostics 提供用户另存导出轨迹能力。
package diagnostics

import "os"

func ExportTrace(dst string, data []byte) error { return os.WriteFile(dst, data, 0o600) }
""",
        ),
        (
            "internal/app/shell/builtin/ops/image/actions.go",
            """// Package image 提供图片显式另存导出能力。
package image

import "os"

func SaveExport(tmp, dst string) error { return os.Rename(tmp, dst) }
""",
        ),
    ]
    for rel, content in b2_whitelist_files:
        write_file(root, rel, content)

    # 3. B3 精确白名单路径全覆盖（含 B2+B3 共享白名单 documents/sqlite.go）
    write_file(
        root,
        "internal/infra/storage/sqlitedb/doc.go",
        """// Package sqlitedb 是全仓唯一 SQLite WAL 双句柄引擎底座。
package sqlitedb
""",
    )
    write_file(
        root,
        "internal/infra/storage/sqlitedb/engine.go",
        """package sqlitedb

import (
	"context"

	"github.com/egoist/mygo/plugins/sqlite"
)

func Open(ctx context.Context, path string) (*sqlite.DB, error) {
	_ = "PRAGMA journal_mode = WAL"
	return sqlite.Open(ctx, path, sqlite.OpenOptions{})
}
""",
    )
    write_file(
        root,
        "internal/plugin/builtin/documents/sqlite.go",
        """// Package documents 提供外部 SQLite 办公文档只读预览。
package documents

import (
	"context"
	"os"

	"github.com/egoist/mygo/plugins/sqlite"
)

func Preview(ctx context.Context, dst string, raw []byte) (*sqlite.DB, error) {
	_ = os.WriteFile(dst, raw, 0o600)
	_ = "PRAGMA query_only = ON"
	return sqlite.Open(ctx, dst, sqlite.OpenOptions{ReadOnly: true})
}
""",
    )
    write_file(
        root,
        "internal/plugin/builtin/web/browser/chrome_sync_darwin.go",
        """// Package browser 提供系统浏览器书签只读导入。
package browser

import (
	"context"

	"github.com/egoist/mygo/plugins/sqlite"
)

func ImportBookmarks(ctx context.Context, p string) (*sqlite.DB, error) {
	_ = "PRAGMA query_only = ON"
	return sqlite.Open(ctx, p, sqlite.OpenOptions{ReadOnly: true})
}
""",
    )

    # 4. 非白名单合规正例（注释/字符串豁免、非 os/sqlite 调用、B4 前缀相似名、B6 L2 放行与 L3 <15 字段放行）
    write_file(
        root,
        "internal/core/clean/doc.go",
        """// Package clean 验证非白名单目录的合规惯用法与注释豁免。
package clean
""",
    )
    write_file(
        root,
        "internal/core/clean/clean.go",
        """package clean

// 注释中的 os.WriteFile(、os.Rename(、sqlite.Open(、PRAGMA journal_mode = WAL、
// IsLegacyPrimaryPane、MapLegacy、PlanReport、SynthesizePlanReport、DomainAll 均须忽略。

type fakeFS struct{}

func (fakeFS) WriteFile(string, []byte) error { return nil }
func (fakeFS) Rename(string, string) error    { return nil }

type fakeDB struct{}

func (fakeDB) Open(string) error { return nil }

const (
	PlanReportTitle = "PlanReport is only inside a string literal"
	LegacyNote      = "IsLegacyPrimaryPane MapLegacy SynthesizePlanReport DomainAll"
	PragmaWordOnly  = "pragma"
)

func Run() {
	var fs fakeFS
	_ = fs.WriteFile("a", nil)
	_ = fs.Rename("a", "b")
	var db fakeDB
	_ = db.Open("x")
}
""",
    )

    # 5. B6 & B7 合规正例：L2 大 Labels 放行、tokens/theme 豁免、5 个离屏白名单、纯颜色计算、Painter 画布回调、响应式 Reader/回调
    write_file(
        root,
        "internal/ui/tokens/theme/doc.go",
        """// Package theme 提供全局响应式色板。
package theme
""",
    )
    write_file(
        root,
        "internal/ui/tokens/theme/palette.go",
        """package theme

import "github.com/egoist/mygo/ui"

type Palette struct {
	Dark bool
}

// internal/ui/tokens/theme/** 不受 B7 限制。
func BuildThemePreview(p Palette) ui.Element {
	return ui.Box()
}
""",
    )
    write_file(
        root,
        "internal/ui/molecules/cleanui/doc.go",
        """// Package cleanui 验证 L2 Labels、B7 离屏白名单与纯计算/绘制放行。
package cleanui
""",
    )
    write_file(
        root,
        "internal/ui/molecules/cleanui/widget.go",
        """package cleanui

import (
	"github.com/egoist/mygo/ui"
	"plume/internal/ui/tokens/theme"
)

// L2 internal/ui/** 允许 >= 15 字段 Labels 结构体。
type Labels struct {
	F1, F2, F3, F4, F5     string
	F6, F7, F8, F9, F10    string
	F11, F12, F13, F14, F15 string
	F16                    string
}

func RenderMermaid(src string, p theme.Palette) string          { return src }
func BuildPaletteCSS(p theme.Palette) string                    { return "" }
func buildSSHTerminalTheme(p theme.Palette) int                 { return 0 }
func buildMainBarSegments(p theme.Palette) []int                { return nil }
func buildCacheBarSegments(p theme.Palette) []int               { return nil }
func dayCellColor(p theme.Palette) int                          { return 1 }
func drawCanvasGlyph(painter *ui.Painter, p theme.Palette)      {}
func renderLive(r ui.Reader[theme.Palette]) ui.Element          { return ui.Box() }
func buildColorRow(colFn func(theme.Palette) int) ui.Element    { return ui.Box() }
func computeStruct(p theme.Palette) struct{ Ok bool }           { return struct{ Ok bool }{Ok: true} }
""",
    )

    write_file(
        root,
        "internal/app/cleanapp/doc.go",
        """// Package cleanapp 验证 L3 窄 Labels (<15 字段) 与非 string 字段放行。
package cleanapp
""",
    )
    write_file(
        root,
        "internal/app/cleanapp/view.go",
        """package cleanapp

import (
	"github.com/egoist/mygo/ui"
	"plume/internal/ui/tokens/theme"
)

// 14 个 string 字段 + 若干非 string 字段，未达 B6 >= 15 阈值。
type DialogLabels struct {
	S1, S2, S3, S4, S5, S6, S7     string
	S8, S9, S10, S11, S12, S13, S14 string
	N1, N2, N3                     int
}

func RenderClean(r ui.Reader[theme.Palette]) ui.Element {
	return ui.Box()
}
""",
    )

    # 6. 自动跳过的 *_test.go、testdata/、纯生成包（故意放全部违规验证不误报）
    write_file(
        root,
        "internal/app/cleanapp/clean_test.go",
        """package cleanapp

import (
	"context"
	"os"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/egoist/mygo/ui"
	"plume/internal/ui/tokens/theme"
)

type BadTestStruct struct {
	Val     string
	ValFunc func() string
}

func testIgnored(ctx context.Context, p theme.Palette) ui.Element {
	_ = os.WriteFile("x", nil, 0o600)
	_, _ = sqlite.Open(ctx, "x", sqlite.OpenOptions{})
	_ = "PRAGMA journal_mode = WAL"
	_ = IsLegacyPrimaryPane
	return ui.Box()
}
""",
    )
    write_file(
        root,
        "internal/app/cleanapp/testdata/fixture.go",
        """package testdata

import "os"

type BadFixture struct {
	X    int
	XFor func() int
}

func bad() { _ = os.Rename("a", "b") }
""",
    )
    write_file(
        root,
        "internal/infra/genonly/catalog_gen.go",
        """// Code generated by tool. DO NOT EDIT.

package genonly

import "os"

type GenDual struct {
	A     string
	AFunc func() string
}

func PlanReport() { _ = os.WriteFile("x", nil, 0o600) }
""",
    )


def main() -> int:
    if len(sys.argv) != 2:
        print("用法: test_backend_contracts.py <repo_root>", file=sys.stderr)
        return 2
    repo_root = os.path.abspath(sys.argv[1])
    t0 = time.monotonic()
    failures: list[str] = []
    passed = 0

    def record_pass(_label: str) -> None:
        nonlocal passed
        passed += 1

    # 1. 洁净正例全通过测试（默认基线、--no-baseline、--report）
    pos_tmp = tempfile.mkdtemp(prefix="plume-backend-pos-")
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
        ("CLI-mutual-exclusive-1", ["--report", "--no-baseline"], 2, "选项互斥"),
        ("CLI-mutual-exclusive-2", ["--self-test", "--update-baseline"], 2, "选项互斥"),
        ("CLI-summary-without-report", ["--summary-only"], 2, "--summary-only 仅支持配合 --report"),
    ]
    cli_tmp = tempfile.mkdtemp(prefix="plume-backend-cli-")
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
    fb_tmp = tempfile.mkdtemp(prefix="plume-backend-fb-")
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

    # 4. 防空扫描误绿守卫（空仓库与仅含生成文件的仓库均拒绝误绿）
    for guard_name, only_gen in [("GUARD-empty-scan", False), ("GUARD-gen-only-scan", True)]:
        empty_tmp = tempfile.mkdtemp(prefix="plume-backend-empty-")
        try:
            if only_gen:
                write_file(
                    empty_tmp,
                    "internal/gen/a_gen.go",
                    "// Code generated by test. DO NOT EDIT.\n\npackage gen\n",
                )
            rc, out, err = run_gate(repo_root, empty_tmp)
            if rc == 0 or "拒绝空扫描误绿" not in err:
                failures.append(f"[{guard_name}] 期望拒绝空扫描误绿，实际 rc={rc} err={err}")
            else:
                record_pass(guard_name)
        finally:
            shutil.rmtree(empty_tmp, ignore_errors=True)

    # 5. B1–B7 独立单责反例矩阵（每条规则单点触发并校验精准行号、规则编号与无误报串扰）
    # 元素格式：(name, rel_path, content, expect_rule, expect_loc, forbid_substrs)
    neg_cases: list[tuple[str, str, str, str, str, list[str]]] = [
        # --- B1 ---
        (
            "B1a-pkg-value-func-dual",
            "pkg/badb1/host.go",
            """// Package badb1 触发 B1。
package badb1

type Host struct {
	Title     string
	TitleFunc func() string
}
""",
            "[B1]",
            "pkg/badb1/host.go:6",
            ["[B2]", "[B5]"],
        ),
        (
            "B1b-internal-fn-and-reader-dual",
            "internal/app/badb1/spec.go",
            """// Package badb1 触发 B1 Fn 与 Reader 双轨。
package badb1

type Spec struct {
	Count       int
	CountReader func() int
	Icon        string
	IconFn      func() string
}
""",
            "[B1]",
            "internal/app/badb1/spec.go:6",
            ["[B5]", "[B6]"],
        ),
        (
            "B1c-host-for-dual",
            "internal/app/badb1for/host.go",
            """// Package badb1for 触发 B1 Foo/FooFor 双轨。
package badb1for

type Host struct {
	AttachFiles    func([]string)
	AttachFilesFor func(string, []string)
}
""",
            "[B1]",
            "internal/app/badb1for/host.go:6",
            ["[B4]", "[B5]"],
        ),
        # --- B2 ---
        (
            "B2a-core-os-writefile",
            "internal/core/badb2/store.go",
            """// Package badb2 触发 B2 os.WriteFile。
package badb2

import "os"

func Save(p string, b []byte) error {
	return os.WriteFile(p, b, 0o600)
}
""",
            "[B2]",
            "internal/core/badb2/store.go:7",
            ["[B3]", "[B5]"],
        ),
        (
            "B2b-infra-aliased-os-rename",
            "internal/infra/badb2/store.go",
            """// Package badb2 触发 B2 别名 os.Rename。
package badb2

import myos "os"

func Commit(a, b string) error {
	return myos.Rename(a, b)
}
""",
            "[B2]",
            "internal/infra/badb2/store.go:7",
            ["[B5]"],
        ),
        (
            "B2c-shell-export-clipboard-not-whitelisted",
            "internal/app/shell/screenhost/export_clipboard.go",
            """// Package screenhost 验证待 Phase C 收口的 export_clipboard 不在白名单。
package screenhost

import "os"

func PersistDirs(p string, b []byte) error {
	return os.WriteFile(p, b, 0o600)
}
""",
            "[B2]",
            "internal/app/shell/screenhost/export_clipboard.go:7",
            ["[B5]"],
        ),
        (
            "B2d-plugin-builtin-os-rename",
            "internal/plugin/builtin/badb2/store.go",
            """// Package badb2 触发插件层 B2。
package badb2

import "os"

func Rotate(a, b string) error {
	return os.Rename(a, b)
}
""",
            "[B2]",
            "internal/plugin/builtin/badb2/store.go:7",
            ["[B5]"],
        ),
        # --- B3 ---
        (
            "B3a-sqlite-open-aliased",
            "internal/core/session/bad_open.go",
            """// Package session 触发 B3 sqlite.Open。
package session

import (
	"context"

	sq "github.com/egoist/mygo/plugins/sqlite"
)

func OpenDB(ctx context.Context, p string) error {
	_, err := sq.Open(ctx, p, sq.OpenOptions{})
	return err
}
""",
            "[B3]",
            "internal/core/session/bad_open.go:11",
            ["[B2]", "[B5]"],
        ),
        (
            "B3b-pragma-double-quoted",
            "internal/core/agent/runtime/diagnostics/bad_pragma.go",
            """// Package diagnostics 触发 B3 PRAGMA 字符串。
package diagnostics

const walSQL = "PRAGMA journal_mode = WAL"
""",
            "[B3]",
            "internal/core/agent/runtime/diagnostics/bad_pragma.go:4",
            ["[B5]"],
        ),
        (
            "B3c-pragma-raw-lowercase",
            "internal/plugin/runtime/badb3/pragma.go",
            """// Package badb3 触发 B3 小写反引号 pragma。
package badb3

var q = `pragma user_version = 6`
""",
            "[B3]",
            "internal/plugin/runtime/badb3/pragma.go:4",
            ["[B5]"],
        ),
        # --- B4 ---
        (
            "B4a-is-legacy-primary-pane",
            "internal/app/badb4/pane.go",
            """// Package badb4 触发 B4 IsLegacyPrimaryPane。
package badb4

type app struct{}

func (app) IsLegacyPrimaryPane() bool { return false }
""",
            "[B4]",
            "internal/app/badb4/pane.go:6",
            ["[B1]", "[B5]"],
        ),
        (
            "B4b-map-legacy-and-domain-all",
            "internal/app/badb4b/call.go",
            """// Package badb4b 触发 B4 MapLegacy 与 DomainAll。
package badb4b

type kit struct{ DomainAll int }

func Check(k kit) int {
	return k.DomainAll
}
""",
            "[B4]",
            "internal/app/badb4b/call.go:4",
            ["[B5]"],
        ),
        (
            "B4c-plan-report-and-synthesize",
            "internal/core/agent/workflow/bad_report.go",
            """// Package workflow 触发 B4 PlanReport 与 SynthesizePlanReport。
package workflow

type PlanReport struct{}

func SynthesizePlanReport() PlanReport { return PlanReport{} }
""",
            "[B4]",
            "internal/core/agent/workflow/bad_report.go:4",
            ["[B5]"],
        ),
        (
            "B4d-filename-suffix-legacy",
            "internal/app/panel/plan/panel_plan_legacy.go",
            """// Package plan 触发 B4 *_legacy*.go 文件名。
package plan

const ok = 1
""",
            "[B4]",
            "internal/app/panel/plan/panel_plan_legacy.go:2",
            ["[B5]"],
        ),
        (
            "B4e-filename-prefix-legacy-import",
            "internal/core/providers/legacy_import_read.go",
            """// Package providers 触发 B4 legacy_import* 文件名。
package providers

const ok = 1
""",
            "[B4]",
            "internal/core/providers/legacy_import_read.go:2",
            ["[B5]"],
        ),
        # --- B5 ---
        (
            "B5a-doc-go-with-decls",
            "internal/core/badb5doc/doc.go",
            """// Package badb5doc 含有越界类型声明。
package badb5doc

type Leaked struct{}
""",
            "[B5]",
            "internal/core/badb5doc/doc.go:4",
            ["[B1]", "[B6]"],
        ),
        (
            "B5b-missing-package-godoc",
            "internal/infra/badb5nodoc/store.go",
            """// store.go 这行注释与 package 之间有空行，不算紧邻 package 的 GoDoc。

package badb5nodoc

const version = 1
""",
            "[B5]",
            "internal/infra/badb5nodoc/store.go:1",
            ["[B2]"],
        ),
        # --- B6 ---
        (
            "B6a-l3-large-labels-struct",
            "internal/app/settings/badb6/labels.go",
            """// Package badb6 触发 B6 >=15 string 字段 Labels。
package badb6

type DialogLabels struct {
	A1, A2, A3, A4, A5     string
	A6, A7, A8, A9, A10    string
	A11, A12, A13, A14, A15 string
}
""",
            "[B6]",
            "internal/app/settings/badb6/labels.go:4",
            ["[B1]", "[B5]"],
        ),
        (
            "B6b-l3-pick-ext-text",
            "internal/app/sidebar/badb6b/i18n.go",
            """// Package badb6b 触发 B6 pickExtText。
package badb6b

func pickExtText(zh, en string) string { return zh }
""",
            "[B6]",
            "internal/app/sidebar/badb6b/i18n.go:4",
            ["[B5]"],
        ),
        # --- B7 ---
        (
            "B7a-return-ui-element-value-palette",
            "internal/app/badb7/view.go",
            """// Package badb7 触发 B7 返回 ui.Element 且值传 theme.Palette。
package badb7

import (
	"github.com/egoist/mygo/ui"
	"plume/internal/ui/tokens/theme"
)

func chipNode(p theme.Palette) ui.Element {
	return ui.Box()
}
""",
            "[B7]",
            "internal/app/badb7/view.go:9",
            ["[B5]"],
        ),
        (
            "B7b-codeview-dual-reader-and-init-palette",
            "internal/ui/molecules/badb7b/surface.go",
            """// Package badb7b 触发 B7 双传 Reader + initP theme.Palette。
package badb7b

import (
	"github.com/egoist/mygo/ui"
	"plume/internal/ui/tokens/theme"
)

func renderLiveSpans(r ui.Reader[theme.Palette], initP theme.Palette) {
	_ = ui.Spans(nil)
}
""",
            "[B7]",
            "internal/ui/molecules/badb7b/surface.go:9",
            ["[B5]"],
        ),
        (
            "B7c-build-prefix-value-palette",
            "internal/app/chat/badb7c/chips.go",
            """// Package badb7c 触发 B7 build* 函数接收值参数 theme.Palette。
package badb7c

import "plume/internal/ui/tokens/theme"

func buildInlineChips(p theme.Palette) []string {
	return nil
}
""",
            "[B7]",
            "internal/app/chat/badb7c/chips.go:6",
            ["[B5]"],
        ),
        (
            "B7d-implicit-ui-mount-value-palette",
            "internal/ui/atoms/badb7d/node.go",
            """// Package badb7d 触发 B7 隐式挂载 ui.Text 且接收值参数 theme.Palette。
package badb7d

import (
	"github.com/egoist/mygo/ui"
	"plume/internal/ui/tokens/theme"
)

func mountBadge(p theme.Palette) {
	ui.Text("ok")
}
""",
            "[B7]",
            "internal/ui/atoms/badb7d/node.go:9",
            ["[B5]"],
        ),
    ]

    for name, rel, content, expect_rule, expect_loc, forbid_substrs in neg_cases:
        tmp = tempfile.mkdtemp(prefix="plume-backend-neg-")
        try:
            make_clean_fixture(tmp)
            write_file(tmp, rel, content)
            rc, out, err = run_gate(repo_root, tmp, ["--no-baseline"])
            if rc == 0:
                failures.append(f"[NEG {name}] 期望报错却退出 0；stdout={out}")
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

    # 6. 双向棘轮基线全生命周期自测矩阵
    base_tmp = tempfile.mkdtemp(prefix="plume-backend-base-")
    try:
        make_clean_fixture(base_tmp)
        write_file(
            base_tmp,
            "internal/core/ratchet/store.go",
            """// Package ratchet 用于双向棘轮基线升降级验证。
package ratchet

import "os"

type Host struct {
	A     string
	AFunc func() string
	B     string
	BFunc func() string
}

func Save(p string, b []byte) error {
	return os.WriteFile(p, b, 0o600)
}
""",
        )

        # 6a. --update-baseline 生成规范 LC_ALL=C 字典序基线，且默认校验精确匹配 PASS
        rc, out, err = run_gate(repo_root, base_tmp, ["--update-baseline"])
        if rc != 0:
            failures.append(f"[BASE-update] --update-baseline 失败 (rc={rc}): {err}")
        else:
            base_file = os.path.join(base_tmp, "scripts/ci/backend-contracts-baseline.txt")
            with open(base_file, encoding="utf-8") as bf:
                data_lines = [
                    ln.strip()
                    for ln in bf.read().splitlines()
                    if ln.strip() and not ln.strip().startswith("#")
                ]
            expected_lines = [
                "B1 internal/core/ratchet/store.go 2",
                "B2 internal/core/ratchet/store.go 1",
            ]
            if data_lines != expected_lines:
                failures.append(f"[BASE-format] 期望基线 {expected_lines}，实际 {data_lines}")
            else:
                record_pass("BASE-update-and-format")

        rc, out, err = run_gate(repo_root, base_tmp)
        if rc != 0:
            failures.append(f"[BASE-exact-pass] 生成基线后校验应通过 (rc={rc}): {err}")
        else:
            record_pass("BASE-exact-pass")

        # 6b. PLUME_BACKEND_CONTRACTS_BASELINE 环境变量覆盖测试
        alt_base = os.path.join(base_tmp, "custom-baseline.txt")
        shutil.copyfile(os.path.join(base_tmp, "scripts/ci/backend-contracts-baseline.txt"), alt_base)
        rc, out, err = run_gate(repo_root, base_tmp, [], {"PLUME_BACKEND_CONTRACTS_BASELINE": alt_base})
        if rc != 0:
            failures.append(f"[BASE-env-override] 自定义基线路径应通过 (rc={rc}): {err}")
        else:
            record_pass("BASE-env-override")

        # 6c. --no-baseline 忽略基线报红；--report 返回 0 且包含汇总
        rc, out, err = run_gate(repo_root, base_tmp, ["--no-baseline"])
        if rc == 0 or "internal/core/ratchet/store.go:8 [B1]" not in err:
            failures.append(f"[BASE-no-baseline] 期望忽略基线报红，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-no-baseline")

        rc, out, err = run_gate(repo_root, base_tmp, ["--report"])
        if rc != 0 or "后端与单轨契约全仓扫描汇总" not in out:
            failures.append(f"[BASE-report] 期望 --report 返回 0 且含汇总，实际 rc={rc} out={out} err={err}")
        else:
            record_pass("BASE-report")

        # 6d. 基线外新文件新增违规 -> FAIL
        write_file(
            base_tmp,
            "internal/core/ratchet/new_bad.go",
            """package ratchet

import "os"

func NewBad(p string) error { return os.WriteFile(p, nil, 0o600) }
""",
        )
        rc, out, err = run_gate(repo_root, base_tmp)
        if rc == 0 or "internal/core/ratchet/new_bad.go" not in err:
            failures.append(f"[BASE-new-file-fail] 新增文件违规应被拦截，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-new-file-fail")
        os.remove(os.path.join(base_tmp, "internal/core/ratchet/new_bad.go"))

        # 6e. 基线内文件违规数超过基线（B1: 2 -> 3）-> FAIL
        write_file(
            base_tmp,
            "internal/core/ratchet/store.go",
            """// Package ratchet 超限验证。
package ratchet

import "os"

type Host struct {
	A     string
	AFunc func() string
	B     string
	BFunc func() string
	C     string
	CFunc func() string
}

func Save(p string, b []byte) error {
	return os.WriteFile(p, b, 0o600)
}
""",
        )
        rc, out, err = run_gate(repo_root, base_tmp)
        if rc == 0 or "实际 3 > 基线 2" not in err:
            failures.append(f"[BASE-exceed-fail] 超基线计数应拦截，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-exceed-fail")

        # 6f. 双向棘轮核心断言：实际下降（B1: 2 -> 1）-> FAIL 并提示下调计数！
        write_file(
            base_tmp,
            "internal/core/ratchet/store.go",
            """// Package ratchet 下降未更新验证。
package ratchet

import "os"

type Host struct {
	A     string
	AFunc func() string
}

func Save(p string, b []byte) error {
	return os.WriteFile(p, b, 0o600)
}
""",
        )
        rc, out, err = run_gate(repo_root, base_tmp)
        if rc == 0 or "实际 1 < 基线 2" not in err:
            failures.append(f"[BASE-ratchet-lower-fail] 实际低于基线必须 FAIL 提示下调，实际 rc={rc} out={out} err={err}")
        else:
            record_pass("BASE-ratchet-lower-fail")

        # 6g. 双向棘轮核心断言：文件已清零（B1: 2 -> 0, B2: 1 -> 0）但仍留基线 -> FAIL 并提示删除条目！
        write_file(
            base_tmp,
            "internal/core/ratchet/store.go",
            """// Package ratchet 清零未更新验证。
package ratchet

type Host struct {
	A func() string
}
""",
        )
        rc, out, err = run_gate(repo_root, base_tmp)
        if rc == 0 or "实际 0 < 基线 2" not in err or "实际 0 < 基线 1" not in err:
            failures.append(f"[BASE-ratchet-zero-fail] 已清零基线条目必须 FAIL 提示删除，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-ratchet-zero-fail")

        # 6h. 双向棘轮核心断言：基线内文件已被删除 -> FAIL 并提示清理过期项！
        os.remove(os.path.join(base_tmp, "internal/core/ratchet/store.go"))
        rc, out, err = run_gate(repo_root, base_tmp)
        if rc == 0 or "已不存在或非手写生产文件" not in err:
            failures.append(f"[BASE-stale-deleted-fail] 已删除基线文件必须 FAIL 提示清理，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-stale-deleted-fail")

        # 6i. 非法基线规则报错
        bad_base = os.path.join(base_tmp, "bad-baseline.txt")
        with open(bad_base, "w", encoding="utf-8") as f:
            f.write("B9 internal/core/ratchet/store.go 1\n")
        rc, out, err = run_gate(repo_root, base_tmp, [], {"PLUME_BACKEND_CONTRACTS_BASELINE": bad_base})
        if rc == 0 or "未知规则" not in err:
            failures.append(f"[BASE-invalid-rule] 非法基线规则应报错，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-invalid-rule")

        # 6j. 乱序基线文件报错（严格 LC_ALL=C 字典序守护）
        unsorted_base = os.path.join(base_tmp, "unsorted-baseline.txt")
        with open(unsorted_base, "w", encoding="utf-8") as f:
            f.write("B2 internal/core/ratchet/store.go 1\nB1 internal/core/ratchet/store.go 2\n")
        rc, out, err = run_gate(repo_root, base_tmp, [], {"PLUME_BACKEND_CONTRACTS_BASELINE": unsorted_base})
        if rc == 0 or "未按 LC_ALL=C 字典序排列" not in err:
            failures.append(f"[BASE-unsorted-fail] 乱序基线应报错，实际 rc={rc} err={err}")
        else:
            record_pass("BASE-unsorted-fail")
    finally:
        shutil.rmtree(base_tmp, ignore_errors=True)

    elapsed = time.monotonic() - t0
    if failures:
        for f in failures:
            print(f"FAIL: {f}", file=sys.stderr)
        return 1

    print(
        f"OK  check-backend-contracts --self-test: 3 正例 + {len(cli_cases)} 参数校验 + "
        f"1 安全缓存回退 + 2 防空扫描守卫 + {len(neg_cases)} 独立单责反例 + 12 双向棘轮基线用例"
        f"（共 {passed} 项）全部精确通过（{elapsed:.2f}s）！"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
