#!/usr/bin/env python3
"""独立单责正反例夹具自测矩阵：验证 scripts/ci/check-app-concurrency.sh 的全部 8 条 Go AST 红线、参数校验与空扫描守卫精确生效且零误报。"""

from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tempfile
import time
import unittest


def write_file(root: str, rel: str, content: str) -> None:
    full = os.path.join(root, rel)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "w", encoding="utf-8") as f:
        f.write(content)


def make_clean_fixture(root: str, app_file: str = "internal/app/state/app.go") -> None:
    """构造最小合法仓库骨架（覆盖全部 8 条 AST 红线与复杂合法惯用法的正例基线）。"""
    write_file(
        root,
        app_file,
        """package state

type Preferences struct{ Theme string }
func (p Preferences) Mode() string { return p.Theme }

type HostBridgeState struct{ Focus func() }
type WorkspaceUIState struct{}
type SettingsUIState struct{}
type ComposerUIState struct{}
type CmdKUIState struct{ Open bool }
type ModelMenuUIState struct{ Open bool }
type PopoutWindow interface{ Update(func()) }
type SessionPopoutWindow struct{ SessionID string }
type WindowScope struct {
	CmdK CmdKUIState
	Win  PopoutWindow
}
func (w *WindowScope) CloseTransientPopovers()          {}
func (w *WindowScope) EnsurePane(id string) *PaneScope { return nil }
type PaneScope struct {
	ModelMenu ModelMenuUIState
}
func (p *PaneScope) SyncModelMenuSignals() {}
type AcItemsCacheKey struct{ CurrentID string }

type SessionView struct {
	Id       string
	Loading  bool
	Disposed bool
}

func (v *SessionView) SetGroupOpen(key string, open bool) {}

type App struct {
	RT             *Runtime
	Prefs          Preferences
	Host           HostBridgeState
	Workspace      WorkspaceUIState
	SessionWindows map[string]*SessionPopoutWindow
	Settings       SettingsUIState
	Composer       ComposerUIState
	Draft          *SessionView
	Views          map[string]*SessionView
	CurrentID      string
	PendingToasts  []string
	ErrorText      string
}

func (a *App) FindSession(id string) (string, bool) { return "", false }
func (a *App) PushToast(msg string)                 {}
func (a *App) CurrentView() *SessionView            { return a.Draft }
func (a *App) SavePreferences()                     {}
func (a *App) CommitActiveSession(id string)        { a.CurrentID = id }
func (a *App) MainWindow() *WindowScope             { return nil }
func (a *App) PaneScopeFor(id string) *PaneScope    { return nil }
""",
    )
    write_file(
        root,
        "internal/app/panel/frame/controller.go",
        """package frame

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"plume/internal/app/state"
)

type Host struct {
	Ctrl *Controller
}

func (h *Host) Controller(a *state.App) *Controller { return h.Ctrl }

type Controller struct {
	rt          *state.Runtime
	addMenuOpen bool
}

func NewController(a *state.App, h *Host) *Controller { return &Controller{rt: a.RT} }
func (c *Controller) Open(kind string)                {}
func (c *Controller) Close(tabID int, force bool)     {}
func (c *Controller) Select(tabID int)                {}

// 正例：受控 UI 调度器（RT.Dispatch / Window.Update / c.Post）内访问 *frame.Controller 合法放行
func (c *Controller) goodControllerDispatch(nativeWin *mygo.Window, uiCtx *ui.Context) {
	rt := c.rt
	cur := ui.Current()
	rt.Spawn(func() {
		rt.Dispatch(func() {
			c.addMenuOpen = false
			c.Open("files")
		})
		nativeWin.Update(func() {
			c.Select(1)
		})
		uiCtx.Post(func() {
			c.Close(1, true)
		})
		cur.Post(func() {
			c.addMenuOpen = true
		})
	})
}

func (c *Controller) goodControllerDispatchFn() {
	dispatch := c.rt.DispatchFn()
	if dispatch == nil {
		return
	}
	go func() {
		dispatch(func() {
			c.Open("git")
		})
	}()
}
""",
    )
    write_file(
        root,
        "internal/app/state/agent_runtime.go",
        """package state

import (
	"context"
	"sync"
)

type Runtime struct {
	dispatchMu sync.Mutex
}

func (r *Runtime) HasDispatch() bool                        { return false }
func (r *Runtime) Dispatch(fn func())                       {}
func (r *Runtime) PostUI(fn func())                         {}
func (r *Runtime) CallUI(ctx context.Context, fn func()) bool { return true }
func (r *Runtime) DispatchFn() func(func())                 { return r.Dispatch }
func (r *Runtime) Spawn(fn func())                          { go fn() }
""",
    )
    write_file(
        root,
        "internal/app/shell/app.go",
        """package shell

import "plume/internal/app/state"

type app struct {
	state.App
	ok bool
}
""",
    )
    write_file(
        root,
        "internal/app/shell/good_test.go",
        """package shell

import "testing"

func TestGood(t *testing.T) {
	host := &app{ok: true}
	host.CurrentID = "fixture"
}
""",
    )
    write_file(
        root,
        "internal/app/shell/viewhost/valid.go",
        """package viewhost

import "plume/internal/app/state"

// 正例：internal/app/shell/** 允许嵌入 *state.App，且嵌入所有权传播继续生效
type View struct{ *state.App }

func goodShellShadowedCurrentID(host *state.App) {
	key := state.AcItemsCacheKey{CurrentID: host.CurrentID}
	view := struct { *state.App; CurrentID string }{App: host}
	view.CurrentID = key.CurrentID
	host.CommitActiveSession(key.CurrentID)
}
""",
    )
    write_file(
        root,
        "internal/app/sidebar/projects/valid.go",
        """package projects

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"plume/internal/app/state"
)

// 正例：五大业务域使用显式窄子状态与 *state.WindowScope / *state.PaneScope，零 state.App 结构体持有
type View struct {
	rt  *state.Runtime
	win *state.WindowScope
	ps  *state.PaneScope
}

func (v *View) goodScopeDispatch() {
	v.rt.Spawn(func() {
		v.rt.Dispatch(func() {
			v.win.CmdK.Open = true
			v.win.CloseTransientPopovers()
			v.ps.ModelMenu.Open = true
			v.ps.SyncModelMenuSignals()
		})
	})
}

func (v *View) goodScopeContextPost(c *ui.Context) {
	cur := ui.Current()
	v.rt.Spawn(func() {
		c.Post(func() {
			v.win.CmdK.Open = true
		})
		cur.Post(func() {
			v.ps.ModelMenu.Open = true
		})
	})
}

func (v *View) goodScopeWindowUpdate(nativeWin *mygo.Window, popWin state.PopoutWindow) {
	capturedWin := v.win.Win
	v.rt.Spawn(func() {
		nativeWin.Update(func() {
			v.win.CmdK.Open = true
		})
		popWin.Update(func() {
			v.ps.ModelMenu.Open = true
		})
		capturedWin.Update(func() {
			v.win.CloseTransientPopovers()
		})
	})
}

// 正例：包级函数值内的局部 map 不是包级外挂状态，不得误报
var helperFn = func() {
	local := map[*state.SessionView]int{}
	_ = local
}

type deps struct {
	Update func(func())
}

func goodCurrentID(host *state.App) {
	key := state.AcItemsCacheKey{CurrentID: host.CurrentID}
	key.CurrentID = host.CurrentID
	_ = &key.CurrentID
	host.CommitActiveSession(key.CurrentID)
}

func goodAsync(a *state.App) {
	rt := a.RT
	rt.Spawn(func() {
		res := "ok"
		rt.Dispatch(func() {
			a.ErrorText = res
		})
	})
}

func goodWrappedRunTrue(a *state.App) {
	rt := a.RT
	run := func(async bool) {
		res := "ok"
		apply := func() {
			a.ErrorText = res
		}
		if async {
			rt.Dispatch(apply)
			return
		}
		apply()
	}
	if !rt.HasDispatch() {
		run(false)
		return
	}
	rt.Spawn(func() { run(true) })
}

func goodWrappedRunUIHelper(a *state.App) {
	rt := a.RT
	run := func(async bool) {
		runUI := func(fn func()) {
			if async {
				rt.Dispatch(fn)
				return
			}
			fn()
		}
		runUI(func() {
			a.ErrorText = "ok"
		})
	}
	if !rt.HasDispatch() {
		run(false)
		return
	}
	rt.Spawn(func() { run(true) })
}

func goodPreGuardedElseInClosure(a *state.App) {
	update := a.RT.DispatchFn()
	run := func() {
		apply := func() { a.ErrorText = "ok" }
		if update != nil {
			update(apply)
		} else {
			apply()
		}
	}
	if update == nil {
		run()
		return
	}
	go func() {
		run()
	}()
}

func goodLogOnlyElseBranch(a *state.App) {
	update := a.RT.DispatchFn()
	rt := a.RT
	go func() {
		apply := func() { a.ErrorText = "ok" }
		if update != nil {
			update(apply)
		} else {
			log.Println("headless")
			return
		}
		if rt.HasDispatch() {
			rt.Dispatch(apply)
		} else {
			log.Println("closed")
			return
		}
	}()
}

func goodCompoundOrGuard(a *state.App, ready bool) {
	update := a.RT.DispatchFn()
	go func() {
		if !ready || update == nil {
			return
		}
		update(func() { a.ErrorText = "ok" })
	}()
}

func goodPreAssignedDispatchVar(a *state.App) {
	var update func(func())
	update = a.RT.DispatchFn()
	if update == nil {
		return
	}
	go func() {
		update(func() { a.ErrorText = "ok" })
	}()
}

func goodSiblingShadowedUpdates(a *state.App, flag bool) {
	if flag {
		update := a.RT.DispatchFn()
		go func() {
			if update != nil {
				update(func() { a.ErrorText = "a" })
			}
		}()
		return
	}
	update := a.RT.DispatchFn()
	if update == nil {
		return
	}
	go func() {
		update(func() { a.ErrorText = "b" })
	}()
}

func goodPassAndStoreDispatchFn(a *state.App) (deps, func(func())) {
	fn := a.RT.DispatchFn()
	return deps{Update: a.RT.DispatchFn()}, fn
}
""",
    )
    write_file(
        root,
        "internal/app/shell/turnhost/prefs_helper.go",
        """package turnhost

import (
	"plume/internal/app/state"
)

type prefStore interface {
	Save(any) error
	Load(any) error
}

type hostCtx interface {
	Prefs() prefStore
}

type PrefsHost struct {
	app *state.App
}

func (p *PrefsHost) dispatchUI(fn func()) {
	if fn == nil {
		return
	}
	if p.app != nil {
		p.app.RT.PostUI(fn)
		return
	}
	fn()
}

func (p *PrefsHost) safeSavePrefsFromBg(h hostCtx) {
	p.app.RT.Spawn(func() {
		p.dispatchUI(func() {
			_ = h.Prefs().Save("ok")
		})
	})
}
""",
    )


def run_gate(repo_root: str, check_root: str | None = None, args: list[str] | None = None) -> tuple[int, str, str]:
    env = os.environ.copy()
    if check_root is not None:
        env["PLUME_CHECK_ROOT"] = check_root
    cmd = ["bash", os.path.join(repo_root, "scripts/ci/check-app-concurrency.sh")]
    if args:
        cmd.extend(args)
    proc = subprocess.run(
        cmd,
        cwd=repo_root,
        env=env,
        capture_output=True,
        text=True,
    )
    return proc.returncode, proc.stdout, proc.stderr


def main(repo_root: str | None = None) -> int:
    t0 = time.monotonic()
    if repo_root is None:
        repo_root = sys.argv[1] if len(sys.argv) > 1 else os.getcwd()
    failures: list[str] = []
    passed = 0

    def record_pass(label: str, detail: str) -> None:
        nonlocal passed
        passed += 1
        print(f"PASS [{label}]: {detail}")

    # --- A. 正例夹具 ---
    pos_cases: list[tuple[str, str, dict[str, str]]] = [
        ("POS-baseline", "internal/app/state/app.go", {}),
        ("POS-state-app-nonstandard-filename", "internal/app/state/app_types.go", {}),
        (
            "POS-struct-mutex-pluginui-manager",
            "internal/app/state/app.go",
            {
                "internal/app/shell/pluginui/manager.go": """package pluginui
import "sync"
type Manager struct {
	mu sync.RWMutex
}
func New() *Manager { return &Manager{} }
func (m *Manager) Snapshot() {
	m.mu.RLock()
	defer m.mu.RUnlock()
}
""",
            },
        ),
        (
            "POS-struct-mutex-screenhost-service",
            "internal/app/state/app.go",
            {
                "internal/app/shell/screenhost/service.go": """package screenhost
import "sync"
type Service struct {
	shortcutMu sync.RWMutex
	exportMu   sync.Mutex
}
func New() *Service { return &Service{} }
func (s *Service) Export() {
	s.exportMu.Lock()
	defer s.exportMu.Unlock()
}
""",
            },
        ),
        (
            "POS-shell-and-domain-test-state-app-allowed",
            "internal/app/state/app.go",
            {
                "internal/app/shell/extra_host.go": """package shell
import "plume/internal/app/state"
type hostHolder struct {
	*state.App
	raw state.App
}
""",
                "internal/app/chat/composer/fixture_test.go": """package composer
import (
	"testing"
	"plume/internal/app/state"
)
type testHarness struct {
	*state.App
	host *state.App
}
func TestHarness(t *testing.T) {
	_ = testHarness{}
}
""",
                "internal/app/panel/files/good_param.go": """package files
import "plume/internal/app/state"
type callbacks struct {
	OnApp func(*state.App)
}
func wire(a *state.App) callbacks {
	return callbacks{OnApp: func(*state.App) {}}
}
""",
            },
        ),
        (
            "POS-frame-controller-cross-pkg-controlled-dispatch",
            "internal/app/state/app.go",
            {
                "internal/app/shell/good_panel_ctrl.go": """package shell
import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/state"
)
type panelShellHolder struct {
	rt   *state.Runtime
	ctrl *panelframe.Controller
	host panelframe.Host
}
func (h *panelShellHolder) goodCrossPkgDispatch(nativeWin *mygo.Window, uiCtx *ui.Context) {
	h.rt.Spawn(func() {
		h.rt.Dispatch(func() {
			h.ctrl.Open("files")
			h.host.Ctrl.Select(1)
		})
		nativeWin.Update(func() {
			h.ctrl.Close(1, true)
		})
		uiCtx.Post(func() {
			h.host.Ctrl.Open("terminal")
		})
	})
}
""",
            },
        ),
    ]
    for name, app_file, extra_files in pos_cases:
        tmp = tempfile.mkdtemp(prefix=f"plume-ast-{name}-")
        try:
            make_clean_fixture(tmp, app_file=app_file)
            for rel, content in extra_files.items():
                write_file(tmp, rel, content)
            rc, out, err = run_gate(repo_root, tmp)
            if rc != 0:
                failures.append(f"[{name}] 期望通过却失败: rc={rc}\nstdout={out}\nstderr={err}")
            else:
                record_pass(name, out.strip())
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    # --- B. CLI 参数严格校验 ---
    cli_cases: list[tuple[str, list[str], str]] = [
        ("CLI-unknown-flag", ["--unknown-flag"], "未知参数"),
        ("CLI-extra-arg", ["--self-test", "extra"], "参数过多"),
    ]
    for name, cli_args, expect_substr in cli_cases:
        rc, out, err = run_gate(repo_root, None, cli_args)
        if rc == 0:
            failures.append(f"[{name}] 期望拒绝未知参数却返回 0: stdout={out}")
        elif expect_substr not in err:
            failures.append(f"[{name}] 未命中预期提示 {expect_substr!r}; stderr={err}")
        else:
            record_pass(name, f"精确拒绝 ({expect_substr}, rc={rc})")

    # --- B2. 不安全缓存目录（0777 权限）安全回退至 mktemp -d 校验 ---
    sec_tmp = tempfile.mkdtemp(prefix="plume-ast-sec-")
    sec_cache = tempfile.mkdtemp(prefix="plume-ast-badcache-")
    try:
        make_clean_fixture(sec_tmp)
        unsafe_dir = os.path.join(sec_cache, "plume-ci-ast")
        os.makedirs(unsafe_dir, exist_ok=True)
        os.chmod(unsafe_dir, 0o777)
        env = os.environ.copy()
        env["PLUME_CHECK_ROOT"] = sec_tmp
        env["XDG_CACHE_HOME"] = sec_cache
        proc = subprocess.run(
            ["bash", os.path.join(repo_root, "scripts/ci/check-app-concurrency.sh")],
            cwd=repo_root,
            env=env,
            capture_output=True,
            text=True,
        )
        if proc.returncode != 0:
            failures.append(f"[SEC-unsafe-cache-fallback] 安全回退失败: rc={proc.returncode}\nstderr={proc.stderr}")
        elif os.listdir(unsafe_dir):
            failures.append(f"[SEC-unsafe-cache-fallback] 不应向非 0700 缓存目录写入产物: {os.listdir(unsafe_dir)}")
        else:
            record_pass("SEC-unsafe-cache-fallback", "拒绝 0777 缓存目录并安全回退 mktemp -d 通过")
    finally:
        shutil.rmtree(sec_tmp, ignore_errors=True)
        shutil.rmtree(sec_cache, ignore_errors=True)

    # --- C. 空扫描与关键结构缺失防误绿守卫 ---
    guard_cases: list[tuple[str, dict[str, str], str]] = [
        ("GUARD-empty-internal-app", {}, "internal/app 下未扫描到任何生产 Go 文件"),
        (
            "GUARD-missing-state-pkg",
            {"internal/app/shell/app.go": "package shell\n"},
            "缺少必需的关键包 internal/app/state",
        ),
        (
            "GUARD-missing-state-app-struct",
            {
                "internal/app/state/agent_runtime.go": "package state\ntype Runtime struct{}\n",
                "internal/app/shell/app.go": "package shell\n",
            },
            "未找到 type App struct 定义",
        ),
    ]
    for name, files, expect_substr in guard_cases:
        tmp = tempfile.mkdtemp(prefix=f"plume-ast-{name}-")
        try:
            os.makedirs(os.path.join(tmp, "internal", "app"), exist_ok=True)
            for rel, content in files.items():
                write_file(tmp, rel, content)
            rc, out, err = run_gate(repo_root, tmp)
            if rc == 0:
                failures.append(f"[{name}] 期望防空扫描报错却误绿放行! stdout={out}")
            elif expect_substr not in err:
                failures.append(f"[{name}] 未命中预期提示 {expect_substr!r}; stderr:\n{err}")
            else:
                record_pass(name, f"防误绿命中 ({expect_substr})")
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    # --- D. 独立单责反例矩阵（每条验证预期提示与精确 文件:行）---
    # 元组：(用例名, 目标文件路径, 文件内容, 预期错误信息子串, 预期精确位置子串, 是否删去默认 state/app.go)
    neg_cases: list[tuple[str, str, str, str, str, bool]] = [
        # Rule 1: UI 指针外挂 Map
        (
            "R1a-var-block-ui-ptr-map",
            "internal/app/panel/git/bad_map.go",
            """package git
import "plume/internal/app/state"
var (
	other = 1
	leak  = map[*state.SessionView]int{}
)
""",
            "禁止声明包级 UI 指针外挂表",
            "internal/app/panel/git/bad_map.go:5:",
            False,
        ),
        (
            "R1b-import-alias-ui-ptr-map",
            "internal/app/panel/git/bad_alias_map.go",
            """package git
import st "plume/internal/app/state"
var leak = map[*st.SessionView]int{}
""",
            "禁止声明包级 UI 指针外挂表",
            "internal/app/panel/git/bad_alias_map.go:3:",
            False,
        ),
        (
            "R1c-named-map-type-ui-ptr",
            "internal/app/panel/git/bad_named_map.go",
            """package git
import st "plume/internal/app/state"
type viewIndex map[*st.SessionView]int
var globalIndex viewIndex
""",
            "禁止声明包级 UI 指针外挂表",
            "internal/app/panel/git/bad_named_map.go:4:",
            False,
        ),
        (
            "R1d-nested-struct-wrapped-ui-ptr-key",
            "internal/app/panel/git/bad_nested_struct_key.go",
            """package git
import st "plume/internal/app/state"
type inner struct {
	view *st.SessionView
}
type outer struct {
	in inner
	id string
}
var cache = map[outer]bool{}
""",
            "含 UI 指针字段的结构体键",
            "internal/app/panel/git/bad_nested_struct_key.go:10:",
            False,
        ),
        (
            "R1e-local-host-ptr-map-alias",
            "internal/app/panel/git/bad_local_map.go",
            """package git
import st "plume/internal/app/state"
func f() {
	_ = map[*st.App]bool{}
}
""",
            "禁止以顶层 UI 宿主指针为键",
            "internal/app/panel/git/bad_local_map.go:4:",
            False,
        ),
        (
            "R1f-pkg-map-windowscope",
            "internal/app/desktop/overlays/bad_win_map.go",
            """package overlays
import "plume/internal/app/state"
var leak = map[*state.WindowScope]int{}
""",
            "禁止声明包级 UI 指针外挂表 map[*state.WindowScope]...",
            "internal/app/desktop/overlays/bad_win_map.go:3:",
            False,
        ),
        (
            "R1g-pkg-map-panescope",
            "internal/app/chat/composer/bad_pane_map.go",
            """package composer
import st "plume/internal/app/state"
var leak = map[*st.PaneScope]int{}
""",
            "禁止声明包级 UI 指针外挂表 map[*state.PaneScope]...",
            "internal/app/chat/composer/bad_pane_map.go:3:",
            False,
        ),
        (
            "R1h-pkg-map-frame-controller",
            "internal/app/shell/bad_ctrl_pkg_map.go",
            """package shell
import "plume/internal/app/panel/frame"
var leak = map[*frame.Controller]int{}
""",
            "禁止声明包级 UI 指针外挂表 map[*frame.Controller]...",
            "internal/app/shell/bad_ctrl_pkg_map.go:3:",
            False,
        ),
        (
            "R1i-pkg-map-frame-controller-alias-nested",
            "internal/app/shell/bad_ctrl_nested_pkg_map.go",
            """package shell
import pf "plume/internal/app/panel/frame"
type inner struct {
	ctrl *pf.Controller
}
type outer struct {
	in inner
	id string
}
var leak = map[outer]bool{}
""",
            "含 UI 指针字段的结构体键",
            "internal/app/shell/bad_ctrl_nested_pkg_map.go:10:",
            False,
        ),
        (
            "R1j-local-map-frame-controller-alias",
            "internal/app/shell/bad_ctrl_local_map.go",
            """package shell
import pf "plume/internal/app/panel/frame"
func bad() {
	_ = map[*pf.Controller]bool{}
}
""",
            "禁止以顶层 UI 宿主指针为键的 map[*frame.Controller]...",
            "internal/app/shell/bad_ctrl_local_map.go:4:",
            False,
        ),
        (
            "R1k-local-map-frame-controller-type-alias",
            "internal/app/shell/bad_ctrl_type_alias_map.go",
            """package shell
import "plume/internal/app/panel/frame"
type ctrlPtr = *frame.Controller
func bad() {
	_ = map[ctrlPtr]bool{}
}
""",
            "禁止以顶层 UI 宿主指针为键的 map[*frame.Controller]...",
            "internal/app/shell/bad_ctrl_type_alias_map.go:5:",
            False,
        ),
        (
            "R1l-local-map-frame-controller-nested-struct",
            "internal/app/shell/bad_ctrl_local_nested.go",
            """package shell
import pf "plume/internal/app/panel/frame"
type inner struct {
	ctrl *pf.Controller
}
type outer struct {
	in inner
}
func bad() {
	_ = map[outer]bool{}
}
""",
            "含顶层 UI 宿主指针字段的结构体键",
            "internal/app/shell/bad_ctrl_local_nested.go:10:",
            False,
        ),
        (
            "R1m-same-pkg-map-frame-controller",
            "internal/app/panel/frame/bad_same_pkg_map.go",
            """package frame
func bad() {
	_ = map[*Controller]int{}
}
""",
            "禁止以顶层 UI 宿主指针为键的 map[*frame.Controller]...",
            "internal/app/panel/frame/bad_same_pkg_map.go:3:",
            False,
        ),
        # Rule 2: 互斥锁白名单、多字段配额、类型别名、new 分配与包级锁禁令
        (
            "R2a-non-allowlist-ui-mutex",
            "internal/app/settings/dialog/bad_lock.go",
            """package dialog
import "sync"
type S struct {
	mu sync.Mutex
}
""",
            "禁止引入 sync.Mutex/RWMutex",
            "internal/app/settings/dialog/bad_lock.go:4:",
            False,
        ),
        (
            "R2b-state-subdir-mutex",
            "internal/app/state/diagnostics/bad_lock.go",
            """package diagnostics
import "sync"
type S struct {
	mu sync.RWMutex
}
""",
            "禁止引入 sync.Mutex/RWMutex",
            "internal/app/state/diagnostics/bad_lock.go:4:",
            False,
        ),
        (
            "R2c-shell-non-allowlist-mutex",
            "internal/app/shell/turnhost/bad_lock.go",
            """package turnhost
import "sync"
type P struct {
	mu sync.RWMutex
}
""",
            "禁止引入 sync.Mutex/RWMutex",
            "internal/app/shell/turnhost/bad_lock.go:4:",
            False,
        ),
        (
            "R2c2-retired-plugins-registry-mutex",
            "internal/app/state/extensions/plugins/registry.go",
            """package plugins
import "sync"
type Registry struct {
	mu sync.Mutex
}
""",
            "禁止引入 sync.Mutex/RWMutex",
            "internal/app/state/extensions/plugins/registry.go:4:",
            False,
        ),
        (
            "R2d-forbidden-uiMu-name",
            "internal/app/desktop/bridge/desktop.go",
            """package bridge
import "sync"
type Plugin struct {
	uiMu sync.Mutex
}
""",
            "禁止回添已拆除的纯 UI/偏好互斥锁 uiMu",
            "internal/app/desktop/bridge/desktop.go:4:",
            False,
        ),
        (
            "R2e-multi-field-same-decl-overflow",
            "internal/app/desktop/bridge/desktop.go",
            """package bridge
import "sync"
type Plugin struct {
	a, b sync.Mutex
}
""",
            "白名单文件互斥锁数量超过上限（got=2 max=1）",
            "internal/app/desktop/bridge/desktop.go:4:",
            False,
        ),
        (
            "R2f-type-alias-mutex",
            "internal/app/panel/git/bad_alias_lock.go",
            """package git
import sy "sync"
type hiddenLock = sy.Mutex
type S struct {
	mu hiddenLock
}
""",
            "禁止引入 sync.Mutex/RWMutex",
            "internal/app/panel/git/bad_alias_lock.go:5:",
            False,
        ),
        (
            "R2g-new-mutex-alloc",
            "internal/app/panel/git/bad_new_lock.go",
            """package git
import "sync"
func f() {
	_ = new(sync.Mutex)
}
""",
            "禁止引入 sync.Mutex/RWMutex",
            "internal/app/panel/git/bad_new_lock.go:4:",
            False,
        ),
        (
            "R2h-new-pkg-level-mutex-in-allowlist",
            "internal/app/desktop/bridge/desktop.go",
            """package bridge
import "sync"
var pkgMu sync.Mutex
""",
            "禁止新增包级互斥锁（got=1 maxPkg=0）",
            "internal/app/desktop/bridge/desktop.go:3:",
            False,
        ),
        (
            "R2i-struct-allowlist-sibling-file",
            "internal/app/shell/pluginui/lifecycle.go",
            """package pluginui
import "sync"
type Manager struct {
	mu sync.RWMutex
}
""",
            "禁止引入 sync.Mutex/RWMutex",
            "internal/app/shell/pluginui/lifecycle.go:4:",
            False,
        ),
        (
            "R2j-struct-allowlist-other-struct",
            "internal/app/shell/pluginui/manager.go",
            """package pluginui
import "sync"
type Manager struct {
	mu sync.RWMutex
}
type Helper struct {
	mu sync.RWMutex
}
""",
            "结构体 Helper 不在精确锁字段白名单内",
            "internal/app/shell/pluginui/manager.go:7:",
            False,
        ),
        (
            "R2k-struct-allowlist-exported-field",
            "internal/app/shell/pluginui/manager.go",
            """package pluginui
import "sync"
type Manager struct {
	Mu sync.RWMutex
}
""",
            "结构体 Manager.Mu 为导出字段",
            "internal/app/shell/pluginui/manager.go:4:",
            False,
        ),
        (
            "R2l-struct-allowlist-wrong-type-rwmutex",
            "internal/app/shell/pluginui/manager.go",
            """package pluginui
import "sync"
type Manager struct {
	mu sync.Mutex
}
""",
            "结构体 Manager.mu 锁类型不匹配（got=sync.Mutex want=sync.RWMutex）",
            "internal/app/shell/pluginui/manager.go:4:",
            False,
        ),
        (
            "R2m-struct-allowlist-wrong-type-mutex",
            "internal/app/shell/screenhost/service.go",
            """package screenhost
import "sync"
type Service struct {
	shortcutMu sync.RWMutex
	exportMu   sync.RWMutex
}
""",
            "结构体 Service.exportMu 锁类型不匹配（got=sync.RWMutex want=sync.Mutex）",
            "internal/app/shell/screenhost/service.go:5:",
            False,
        ),
        (
            "R2n-struct-allowlist-pkg-level-mutex",
            "internal/app/shell/pluginui/manager.go",
            """package pluginui
import "sync"
var pkgMu sync.RWMutex
""",
            "禁止声明包级互斥锁",
            "internal/app/shell/pluginui/manager.go:3:",
            False,
        ),
        (
            "R2o-struct-allowlist-embedded-mutex",
            "internal/app/shell/pluginui/manager.go",
            """package pluginui
import "sync"
type Manager struct {
	sync.RWMutex
}
""",
            "结构体 Manager 禁止匿名嵌入互斥锁",
            "internal/app/shell/pluginui/manager.go:4:",
            False,
        ),
        (
            "R2p-struct-allowlist-local-mutex",
            "internal/app/shell/screenhost/service.go",
            """package screenhost
import "sync"
func bad() {
	var localMu sync.Mutex
	_ = localMu
}
""",
            "禁止声明局部互斥锁",
            "internal/app/shell/screenhost/service.go:4:",
            False,
        ),
        (
            "R2q-struct-allowlist-unlisted-field",
            "internal/app/shell/screenhost/service.go",
            """package screenhost
import "sync"
type Service struct {
	shortcutMu sync.RWMutex
	exportMu   sync.Mutex
	extraMu    sync.Mutex
}
""",
            "结构体 Service.extraMu 不在精确锁字段白名单内",
            "internal/app/shell/screenhost/service.go:6:",
            False,
        ),
        # Rule 3: 独立拆分 sync.Cond 声明与 sync.NewCond 调用
        (
            "R3a-sync-cond-decl-only",
            "internal/app/panel/git/bad_cond_decl.go",
            """package git
import "sync"
type S struct {
	cond *sync.Cond
}
""",
            "严禁使用 sync.Cond",
            "internal/app/panel/git/bad_cond_decl.go:4:",
            False,
        ),
        (
            "R3b-sync-newcond-call-only",
            "internal/app/panel/git/bad_newcond.go",
            """package git
import sy "sync"
func f() {
	_ = sy.NewCond(nil)
}
""",
            "严禁调用 sync.NewCond",
            "internal/app/panel/git/bad_newcond.go:4:",
            False,
        ),
        # Rule 4: 后台协程、包装闭包、接收者遍历、扩展字段、假 UI 调度器与 builtin Prefs
        (
            "R4a-goroutine-direct-ui-field-write",
            "internal/app/sidebar/projects/bad_goroutine.go",
            """package projects
import "plume/internal/app/state"
func bad(a *state.App) {
	go func() {
		a.ErrorText = "race"
	}()
}
""",
            "直接读写主线程 UI 字段 .ErrorText",
            "internal/app/sidebar/projects/bad_goroutine.go:5:",
            False,
        ),
        (
            "R4b-goroutine-method-receiver-prefs",
            "internal/app/sidebar/projects/bad_receiver.go",
            """package projects
import "plume/internal/app/state"
func bad(a *state.App) {
	go func() {
		_ = a.Prefs.Mode()
	}()
}
""",
            "直接读写主线程 UI 字段 .Prefs",
            "internal/app/sidebar/projects/bad_receiver.go:5:",
            False,
        ),
        (
            "R4c1-goroutine-pending-toasts",
            "internal/app/sidebar/projects/bad_pending_toasts.go",
            """package projects
import "plume/internal/app/state"
func bad(a *state.App) {
	go func() {
		a.PendingToasts = nil
	}()
}
""",
            "直接读写主线程 UI 字段 .PendingToasts",
            "internal/app/sidebar/projects/bad_pending_toasts.go:5:",
            False,
        ),
        (
            "R4c2-goroutine-draft-method",
            "internal/app/sidebar/projects/bad_draft.go",
            """package projects
import "plume/internal/app/state"
func bad(a *state.App) {
	go func() {
		a.Draft.SetGroupOpen("k", true)
	}()
}
""",
            "调用主线程 SessionView 方法 .SetGroupOpen()",
            "internal/app/sidebar/projects/bad_draft.go:5:",
            False,
        ),
        (
            "R4c3-goroutine-host-field-call",
            "internal/app/sidebar/projects/bad_host.go",
            """package projects
import "plume/internal/app/state"
func bad(a *state.App) {
	go func() {
		a.Host.Focus()
	}()
}
""",
            "直接读写主线程 UI 字段 .Host",
            "internal/app/sidebar/projects/bad_host.go:5:",
            False,
        ),
        (
            "R4c4-goroutine-sessionview-field",
            "internal/app/sidebar/projects/bad_sessionview.go",
            """package projects
import "plume/internal/app/state"
func bad(v *state.SessionView) {
	go func() {
		v.Loading = false
	}()
}
""",
            "直接读写主线程 SessionView 字段 .Loading",
            "internal/app/sidebar/projects/bad_sessionview.go:5:",
            False,
        ),
        (
            "R4d-spawn-wrapped-closure-call",
            "internal/app/sidebar/projects/bad_spawn_wrap.go",
            """package projects
import "plume/internal/app/state"
func bad(a *state.App) {
	rt := a.RT
	run := func(async bool) {
		a.ErrorText = "before-dispatch"
		if async {
			rt.Dispatch(func() {})
			return
		}
	}
	rt.Spawn(func() { run(true) })
}
""",
            "直接读写主线程 UI 字段 .ErrorText",
            "internal/app/sidebar/projects/bad_spawn_wrap.go:6:",
            False,
        ),
        (
            "R4e-spawn-wrapped-closure-missing-return",
            "internal/app/sidebar/projects/bad_spawn_fallthrough.go",
            """package projects
import "plume/internal/app/state"
func bad(a *state.App) {
	rt := a.RT
	run := func(async bool) {
		apply := func() {
			a.ErrorText = "fallthrough"
		}
		if async {
			rt.Dispatch(apply)
		}
		apply()
	}
	rt.Spawn(func() { run(true) })
}
""",
            "直接读写主线程 UI 字段 .ErrorText",
            "internal/app/sidebar/projects/bad_spawn_fallthrough.go:7:",
            False,
        ),
        (
            "R4f-fake-local-runOnUI-not-verified",
            "internal/app/sidebar/projects/bad_fake_local.go",
            """package projects
import "plume/internal/app/state"
func bad(a *state.App) {
	runOnUI := func(fn func()) { fn() }
	go func() {
		runOnUI(func() {
			a.ErrorText = "fake-runOnUI"
		})
	}()
}
""",
            "直接读写主线程 UI 字段 .ErrorText",
            "internal/app/sidebar/projects/bad_fake_local.go:7:",
            False,
        ),
        (
            "R4g-fake-pkg-dispatchUI-not-verified",
            "internal/app/sidebar/projects/bad_fake_pkg.go",
            """package projects
import "plume/internal/app/state"
func dispatchUI(fn func()) { fn() }
func bad(a *state.App) {
	go func() {
		dispatchUI(func() {
			a.ErrorText = "fake-dispatchUI"
		})
	}()
}
""",
            "直接读写主线程 UI 字段 .ErrorText",
            "internal/app/sidebar/projects/bad_fake_pkg.go:7:",
            False,
        ),
        (
            "R4h-unverified-opaque-param-runOnUI",
            "internal/app/sidebar/projects/bad_opaque_param.go",
            """package projects
import "plume/internal/app/state"
func bad(a *state.App, runOnUI func(func())) {
	go func() {
		runOnUI(func() {
			a.ErrorText = "opaque"
		})
	}()
}
""",
            "直接读写主线程 UI 字段 .ErrorText",
            "internal/app/sidebar/projects/bad_opaque_param.go:6:",
            False,
        ),
        (
            "R4i-goroutine-else-writes-ui",
            "internal/app/sidebar/projects/bad_else.go",
            """package projects
import "plume/internal/app/state"
func bad(a *state.App) {
	update := a.RT.DispatchFn()
	go func() {
		apply := func() {
			a.ErrorText = "else-race"
		}
		if update != nil {
			update(apply)
		} else {
			apply()
		}
	}()
}
""",
            "通过 else 回退分支直接读写主线程 UI 字段 .ErrorText",
            "internal/app/sidebar/projects/bad_else.go:7:",
            False,
        ),
        (
            "R4j-shell-goroutine-prefs-save",
            "internal/app/shell/turnhost/bad_prefs.go",
            """package turnhost
func bad(h hostCtx) {
	go func() {
		_ = h.Prefs().Save("x")
	}()
}
""",
            "直接调用 .Prefs().Load/Save",
            "internal/app/shell/turnhost/bad_prefs.go:4:",
            False,
        ),
        (
            "R4k-shell-goroutine-prefs-load-via-var",
            "internal/app/shell/turnhost/bad_prefs_var.go",
            """package turnhost
func bad(h hostCtx) {
	prefs := h.Prefs()
	go func() {
		var x string
		_ = prefs.Load(&x)
	}()
}
""",
            "直接调用 .Prefs().Load/Save",
            "internal/app/shell/turnhost/bad_prefs_var.go:6:",
            False,
        ),
        (
            "R4l-goroutine-frame-controller-param-method",
            "internal/app/shell/bad_ctrl_param_method.go",
            """package shell
import pf "plume/internal/app/panel/frame"
func bad(ctrl *pf.Controller) {
	go func() {
		ctrl.Open("files")
	}()
}
""",
            "调用主线程 UI 状态方法 .Open()",
            "internal/app/shell/bad_ctrl_param_method.go:5:",
            False,
        ),
        (
            "R4m-goroutine-frame-controller-same-pkg-field",
            "internal/app/panel/frame/bad_ctrl_field.go",
            """package frame
func (c *Controller) badField() {
	go func() {
		c.addMenuOpen = true
	}()
}
""",
            "直接读写主线程 UI 状态字段 .addMenuOpen",
            "internal/app/panel/frame/bad_ctrl_field.go:4:",
            False,
        ),
        (
            "R4m2-goroutine-frame-controller-same-pkg-method",
            "internal/app/panel/frame/bad_ctrl_method.go",
            """package frame
func (c *Controller) badMethod() {
	go func() {
		c.Close(1, true)
	}()
}
""",
            "调用主线程 UI 状态方法 .Close()",
            "internal/app/panel/frame/bad_ctrl_method.go:4:",
            False,
        ),
        (
            "R4m3-spawn-wrapper-struct-frame-controller",
            "internal/app/shell/bad_ctrl_wrapper.go",
            """package shell
import (
	pf "plume/internal/app/panel/frame"
	"plume/internal/app/state"
)
type ctrlHolder struct {
	rt   *state.Runtime
	ctrl *pf.Controller
}
func (h *ctrlHolder) bad() {
	h.rt.Spawn(func() {
		h.ctrl.Select(1)
	})
}
""",
            "调用主线程 UI 状态方法 .Select()",
            "internal/app/shell/bad_ctrl_wrapper.go:12:",
            False,
        ),
        (
            "R4m4-afterfunc-frame-controller",
            "internal/app/shell/bad_ctrl_afterfunc.go",
            """package shell
import (
	"time"
	"plume/internal/app/panel/frame"
)
func bad(ctrl *frame.Controller) {
	time.AfterFunc(time.Second, func() {
		ctrl.Open("git")
	})
}
""",
            "调用主线程 UI 状态方法 .Open()",
            "internal/app/shell/bad_ctrl_afterfunc.go:8:",
            False,
        ),
        (
            "R4m5-goroutine-embedded-wrapper-frame-controller",
            "internal/app/shell/bad_ctrl_embed_wrapper.go",
            """package shell
import "plume/internal/app/panel/frame"
type embeddedCtrl struct {
	*frame.Controller
}
func (w *embeddedCtrl) bad() {
	go func() {
		w.Close(1, true)
	}()
}
""",
            "调用主线程 UI 状态方法 .Close()",
            "internal/app/shell/bad_ctrl_embed_wrapper.go:8:",
            False,
        ),
        (
            "R4m6-goroutine-host-ctrl-cross-pkg",
            "internal/app/shell/bad_ctrl_host_field.go",
            """package shell
import (
	pf "plume/internal/app/panel/frame"
	"plume/internal/app/state"
)
type shellHost struct {
	rt   *state.Runtime
	host pf.Host
}
func (h *shellHost) bad() {
	h.rt.Spawn(func() {
		h.host.Ctrl.Open("terminal")
	})
}
""",
            "调用主线程 UI 状态方法 .Open()",
            "internal/app/shell/bad_ctrl_host_field.go:12:",
            False,
        ),
        (
            "R4m7-goroutine-newcontroller-var",
            "internal/app/shell/bad_new_ctrl.go",
            """package shell
import (
	"plume/internal/app/panel/frame"
	"plume/internal/app/state"
)
func bad(a *state.App, h *frame.Host) {
	ctrl := frame.NewController(a, h)
	go func() {
		ctrl.Select(2)
	}()
}
""",
            "调用主线程 UI 状态方法 .Select()",
            "internal/app/shell/bad_new_ctrl.go:9:",
            False,
        ),
        (
            "R4n-goroutine-windowscope-param-write",
            "internal/app/desktop/overlays/bad_win_param_write.go",
            """package overlays
import "plume/internal/app/state"
func bad(win *state.WindowScope) {
	go func() {
		win.CmdK.Open = true
	}()
}
""",
            "直接读写主线程 UI 状态字段 .CmdK",
            "internal/app/desktop/overlays/bad_win_param_write.go:5:",
            False,
        ),
        (
            "R4o-goroutine-windowscope-param-method",
            "internal/app/desktop/overlays/bad_win_param_method.go",
            """package overlays
import "plume/internal/app/state"
func bad(win *state.WindowScope) {
	go func() {
		win.CloseTransientPopovers()
	}()
}
""",
            "调用主线程 UI 状态方法 .CloseTransientPopovers()",
            "internal/app/desktop/overlays/bad_win_param_method.go:5:",
            False,
        ),
        (
            "R4p-goroutine-panescope-param-write",
            "internal/app/chat/composer/bad_pane_param_write.go",
            """package composer
import "plume/internal/app/state"
func bad(ps *state.PaneScope) {
	go func() {
		ps.ModelMenu.Open = true
	}()
}
""",
            "直接读写主线程 UI 状态字段 .ModelMenu",
            "internal/app/chat/composer/bad_pane_param_write.go:5:",
            False,
        ),
        (
            "R4q-goroutine-panescope-param-method",
            "internal/app/chat/composer/bad_pane_param_method.go",
            """package composer
import "plume/internal/app/state"
func bad(ps *state.PaneScope) {
	go func() {
		ps.SyncModelMenuSignals()
	}()
}
""",
            "调用主线程 UI 状态方法 .SyncModelMenuSignals()",
            "internal/app/chat/composer/bad_pane_param_method.go:5:",
            False,
        ),
        (
            "R4r-goroutine-narrow-view-win-field",
            "internal/app/sidebar/projects/bad_narrow_win_write.go",
            """package projects
func (v *View) badWinWrite() {
	v.rt.Spawn(func() {
		v.win.CmdK.Open = true
	})
}
""",
            "直接读写主线程 UI 状态字段 .CmdK",
            "internal/app/sidebar/projects/bad_narrow_win_write.go:4:",
            False,
        ),
        (
            "R4s-goroutine-narrow-view-ps-field",
            "internal/app/sidebar/projects/bad_narrow_ps_write.go",
            """package projects
func (v *View) badPaneWrite() {
	v.rt.Spawn(func() {
		v.ps.ModelMenu.Open = true
	})
}
""",
            "直接读写主线程 UI 状态字段 .ModelMenu",
            "internal/app/sidebar/projects/bad_narrow_ps_write.go:4:",
            False,
        ),
        (
            "R4t-goroutine-narrow-view-win-method",
            "internal/app/sidebar/projects/bad_narrow_win_method.go",
            """package projects
func (v *View) badWinMethod() {
	v.rt.Spawn(func() {
		v.win.CloseTransientPopovers()
	})
}
""",
            "调用主线程 UI 状态方法 .CloseTransientPopovers()",
            "internal/app/sidebar/projects/bad_narrow_win_method.go:4:",
            False,
        ),
        (
            "R4u-goroutine-narrow-view-ps-method",
            "internal/app/sidebar/projects/bad_narrow_ps_method.go",
            """package projects
func (v *View) badPaneMethod() {
	v.rt.Spawn(func() {
		v.ps.SyncModelMenuSignals()
	})
}
""",
            "调用主线程 UI 状态方法 .SyncModelMenuSignals()",
            "internal/app/sidebar/projects/bad_narrow_ps_method.go:4:",
            False,
        ),
        (
            "R4v-goroutine-mainwindow-var-write",
            "internal/app/desktop/overlays/bad_mainwin_var.go",
            """package overlays
import "plume/internal/app/state"
func bad(a *state.App) {
	win := a.MainWindow()
	go func() {
		win.CmdK.Open = true
	}()
}
""",
            "直接读写主线程 UI 状态字段 .CmdK",
            "internal/app/desktop/overlays/bad_mainwin_var.go:6:",
            False,
        ),
        # Rule 5: state.App 非 app.go 匿名嵌入、总线回流与 CurrentID 单写入口
        (
            "R5a-state-app-anonymous-embed-any-file",
            "internal/app/state/app_types.go",
            """package state
type HostBridgeState struct{}
type App struct {
	HostBridgeState
}
""",
            "state.App 禁止匿名嵌入子域结构体",
            "internal/app/state/app_types.go:4:",
            True,
        ),
        (
            "R5b-bus-file-resurrection-only",
            "internal/app/state/bus.go",
            """package state
var unrelated = 1
""",
            "禁止回添已拆除的总线文件: internal/app/state/bus.go",
            "internal/app/state/bus.go",
            False,
        ),
        (
            "R5c-bus-type-resurrection-only",
            "internal/app/state/other_bus.go",
            """package state
type Bus struct{}
""",
            "internal/app/state 禁止重新声明全局总线 type Bus",
            "internal/app/state/other_bus.go:2:",
            False,
        ),
        (
            "R5d-current-id-state-receiver",
            "internal/app/state/bad_current.go",
            """package state
func (host *App) bad() { host.CurrentID = "id" }
""",
            "state.App.CurrentID 只能在 (*App).CommitActiveSession 中写入",
            "internal/app/state/bad_current.go:2:",
            False,
        ),
        (
            "R5e-current-id-imported-view",
            "internal/app/shell/bad_view.go",
            """package shell
import "plume/internal/app/shell/viewhost"
func bad(view *viewhost.View) { view.CurrentID = "id" }
""",
            "state.App.CurrentID 只能在 (*App).CommitActiveSession 中写入",
            "internal/app/shell/bad_view.go:3:",
            False,
        ),
        *[
            (
                f"R5f-current-id-{case}",
                "internal/app/shell/bad_current.go",
                f"""package shell
import st "plume/internal/app/state"
type plugin struct {{ host *st.App }}
type appAlias = st.App
{declaration}
""",
                "state.App.CurrentID 只能在 (*App).CommitActiveSession 中写入",
                "internal/app/shell/bad_current.go:5:",
                False,
            )
            for case, declaration in [
                ("embedded", 'func (host *app) bad() { host.CurrentID = "id" }'),
                ("explicit", 'func bad(host *app) { host.App.CurrentID = "id" }'),
                ("alias", 'func bad(host *st.App) { local := host; local.CurrentID = "id" }'),
                ("dereference", 'func bad(host *appAlias) { (*host).CurrentID += "id" }'),
                ("multi", 'func bad(p *plugin) { _, p.host.CurrentID = 0, "id" }'),
                ("range", 'func bad(host *st.App) { for _, host.CurrentID = range []string{} {} }'),
                ("address", 'func bad(host *st.App) { _ = &(host.CurrentID) }'),
                ("literal", 'var bad = &st.App{CurrentID: "id"}'),
                ("new-local", 'func bad() { local := &st.App{}; local.CurrentID = "id" }'),
                ("wrong-owner", 'func (host *app) CommitActiveSession(id string) { host.CurrentID = id }'),
            ]
        ],
        (
            "R5g-current-id-unresolved",
            "internal/app/shell/bad_target.go",
            """package shell
func bad() { unknownHost().CurrentID = "id" }
""",
            "无法确认 CurrentID 写入目标",
            "internal/app/shell/bad_target.go:2:",
            False,
        ),
        (
            "R5h-domain-embed-ptr-state-app",
            "internal/app/chat/composer/bad_embed_ptr.go",
            """package composer
import "plume/internal/app/state"
type badView struct {
	*state.App
}
""",
            "业务域生产结构体禁止匿名嵌入 state.App / *state.App",
            "internal/app/chat/composer/bad_embed_ptr.go:4:",
            False,
        ),
        (
            "R5i-domain-embed-val-state-app",
            "internal/app/panel/terminal/bad_embed_val.go",
            """package terminal
import "plume/internal/app/state"
type badView struct {
	state.App
}
""",
            "业务域生产结构体禁止匿名嵌入 state.App / *state.App",
            "internal/app/panel/terminal/bad_embed_val.go:4:",
            False,
        ),
        (
            "R5j-domain-named-ptr-state-app",
            "internal/app/desktop/bridge/bad_named_ptr.go",
            """package bridge
import "plume/internal/app/state"
type badBridge struct {
	app *state.App
}
""",
            "业务域生产结构体禁止通过字段 app 持有 state.App / *state.App",
            "internal/app/desktop/bridge/bad_named_ptr.go:4:",
            False,
        ),
        (
            "R5k-domain-named-val-state-app",
            "internal/app/settings/dialog/bad_named_val.go",
            """package dialog
import "plume/internal/app/state"
type badDialog struct {
	App state.App
}
""",
            "业务域生产结构体禁止通过字段 App 持有 state.App / *state.App",
            "internal/app/settings/dialog/bad_named_val.go:4:",
            False,
        ),
        (
            "R5l-domain-import-alias-embed",
            "internal/app/sidebar/rail/bad_alias_embed.go",
            """package rail
import st "plume/internal/app/state"
type badRail struct {
	*st.App
}
""",
            "业务域生产结构体禁止匿名嵌入 state.App / *state.App",
            "internal/app/sidebar/rail/bad_alias_embed.go:4:",
            False,
        ),
        (
            "R5m-domain-import-alias-named",
            "internal/app/chat/transcript/cards/bad_alias_named.go",
            """package cards
import st "plume/internal/app/state"
type badCard struct {
	host st.App
}
""",
            "业务域生产结构体禁止通过字段 host 持有 state.App / *state.App",
            "internal/app/chat/transcript/cards/bad_alias_named.go:4:",
            False,
        ),
        (
            "R5n-domain-local-type-alias",
            "internal/app/panel/files/bad_type_alias.go",
            """package files
import "plume/internal/app/state"
type aliasApp = state.App
type badFiles struct {
	a *aliasApp
}
""",
            "业务域生产结构体禁止通过字段 a 持有 state.App / *state.App",
            "internal/app/panel/files/bad_type_alias.go:5:",
            False,
        ),
        (
            "R5o-domain-inline-anon-struct",
            "internal/app/desktop/overlays/bad_inline_struct.go",
            """package overlays
import "plume/internal/app/state"
func bad(a *state.App) {
	_ = struct {
		app *state.App
	}{app: a}
}
""",
            "业务域生产结构体禁止通过字段 app 持有 state.App / *state.App",
            "internal/app/desktop/overlays/bad_inline_struct.go:5:",
            False,
        ),
        # Rule 6: 旧符号拆分单责
        (
            "R6a-legacy-EnsureCollabRuntime",
            "internal/app/shell/bad_collab.go",
            """package shell
func EnsureCollabRuntime() {}
""",
            "禁止回添已拆除的旧符号 EnsureCollabRuntime",
            "internal/app/shell/bad_collab.go:2:",
            False,
        ),
        (
            "R6b-legacy-ensureBus",
            "internal/app/shell/bad_ensure_bus.go",
            """package shell
func ensureBus() {}
""",
            "禁止回添已拆除的旧符号 ensureBus",
            "internal/app/shell/bad_ensure_bus.go:2:",
            False,
        ),
        (
            "R6c-legacy-RenderPopout",
            "internal/app/desktop/overlays/bad_popout.go",
            """package overlays
func f() {
	var RenderPopout bool
	_ = RenderPopout
}
""",
            "禁止回添已拆除的旧符号 RenderPopout",
            "internal/app/desktop/overlays/bad_popout.go:3:",
            False,
        ),
        # Rule 7: 兼容测试文件与零值 &app{}
        (
            "R7a-compat-star-test-file",
            "internal/app/shell/compat_legacy_test.go",
            """package shell
""",
            "禁止回添测试兼容层文件: internal/app/shell/compat_legacy_test.go",
            "internal/app/shell/compat_legacy_test.go",
            False,
        ),
        (
            "R7b-shell-zero-value-app-test",
            "internal/app/shell/bad_zero_test.go",
            """package shell
import "testing"
func TestBad(t *testing.T) {
	_ = &app{}
}
""",
            "shell 测试禁止构造零值 &app{}",
            "internal/app/shell/bad_zero_test.go:4:",
            False,
        ),
        # Rule 8: DispatchFn() 逐调用点精确判空
        (
            "R8a-direct-call-DispatchFn",
            "internal/app/panel/git/bad_direct_dispatch.go",
            """package git
import "plume/internal/app/state"
func bad(a *state.App) {
	a.RT.DispatchFn()(func() {})
}
""",
            "禁止直接调用 DispatchFn() 返回值而不判空",
            "internal/app/panel/git/bad_direct_dispatch.go:4:",
            False,
        ),
        (
            "R8b-unchecked-var-call",
            "internal/app/panel/git/bad_dispatch_fn.go",
            """package git
import "plume/internal/app/state"
func bad(a *state.App) {
	update := a.RT.DispatchFn()
	go func() {
		update(func() { a.ErrorText = "boom" })
	}()
}
""",
            "变量 update 接收 DispatchFn() 后在当前调用点未做 nil 校验",
            "internal/app/panel/git/bad_dispatch_fn.go:6:",
            False,
        ),
        (
            "R8c-hasdispatch-cannot-exempt",
            "internal/app/panel/git/bad_hasdispatch_bypass.go",
            """package git
import "plume/internal/app/state"
func bad(a *state.App) {
	if a.RT.HasDispatch() {
		update := a.RT.DispatchFn()
		update(func() {})
	}
}
""",
            "变量 update 接收 DispatchFn() 后在当前调用点未做 nil 校验",
            "internal/app/panel/git/bad_hasdispatch_bypass.go:6:",
            False,
        ),
        (
            "R8d-shadowed-update-adoptdraft",
            "internal/app/panel/git/bad_shadow_update.go",
            """package git
import "plume/internal/app/state"
func bad(a *state.App, flag bool) {
	if flag {
		update := a.RT.DispatchFn()
		if update != nil {
			update(func() {})
		}
		return
	}
	update := a.RT.DispatchFn()
	update(func() {})
}
""",
            "变量 update 接收 DispatchFn() 后在当前调用点未做 nil 校验",
            "internal/app/panel/git/bad_shadow_update.go:12:",
            False,
        ),
        (
            "R8e-post-if-unchecked-call",
            "internal/app/panel/git/bad_post_if.go",
            """package git
import "plume/internal/app/state"
func bad(a *state.App) {
	update := a.RT.DispatchFn()
	if update != nil {
		update(func() {})
	}
	update(func() {})
}
""",
            "变量 update 接收 DispatchFn() 后在当前调用点未做 nil 校验",
            "internal/app/panel/git/bad_post_if.go:8:",
            False,
        ),
        (
            "R8f-reassigned-update-unchecked",
            "internal/app/panel/git/bad_reassigned.go",
            """package git
import "plume/internal/app/state"
func bad(a *state.App) {
	update := a.RT.DispatchFn()
	if update == nil {
		return
	}
	update = a.RT.DispatchFn()
	update(func() {})
}
""",
            "变量 update 接收 DispatchFn() 后在当前调用点未做 nil 校验",
            "internal/app/panel/git/bad_reassigned.go:9:",
            False,
        ),
    ]

    for name, rel, content, expect_msg, expect_loc, replace_app in neg_cases:
        tmp = tempfile.mkdtemp(prefix=f"plume-ast-{name}-")
        try:
            make_clean_fixture(tmp)
            if replace_app:
                os.remove(os.path.join(tmp, "internal/app/state/app.go"))
            write_file(tmp, rel, content)
            rc, out, err = run_gate(repo_root, tmp)
            if rc == 0:
                failures.append(f"[NEG {name}] 期望拦截失败却放行! stdout={out}")
            elif expect_msg not in err or expect_loc not in err:
                failures.append(
                    f"[NEG {name}] 未同时命中预期提示 {expect_msg!r} 与位置 {expect_loc!r}；实际 stderr:\n{err}"
                )
            else:
                record_pass(f"NEG {name}", f"精确拦截 ({expect_loc} {expect_msg})")
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    elapsed = time.monotonic() - t0
    if failures:
        for f in failures:
            print(f"FAIL: {f}", file=sys.stderr)
        return 1
    print(
        f"OK  check-app-concurrency --self-test: {len(pos_cases)} 正例 + {len(cli_cases)} 参数校验 + "
        f"1 安全缓存回退 + {len(guard_cases)} 防空扫描守卫 + {len(neg_cases)} 独立单责反例（共 {passed} 项）全部精确通过（{elapsed:.2f}s）！"
    )
    return 0


class TestAppConcurrencySelfTest(unittest.TestCase):
    def test_full_self_test_matrix(self) -> None:
        repo_root = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", ".."))
        self.assertEqual(main(repo_root), 0)


if __name__ == "__main__":
    sys.exit(main())
