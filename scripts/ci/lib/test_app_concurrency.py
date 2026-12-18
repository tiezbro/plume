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
    """构造最小合法仓库骨架（覆盖全部 8 条 AST 红线、跨包 session.Summary 与复杂合法惯用法的正例基线）。"""
    write_file(
        root,
        "internal/core/session/summary.go",
        """package session

type TurnStop struct {
	Reason string
}

type SpawnedFromInfo struct {
	SessionID string
}

type Summary struct {
	ID              string
	Title           string
	TitleEdited     bool
	ProjectID       string
	CWD             string
	ParentSessionID string
	Owner           string
	ForkedFrom      string
	SpawnedFromMeta *SpawnedFromInfo
	Steward         string
	PinModel        bool
	Pinned          bool
	Archived        bool
	Unread          bool
	Model           string
	ThinkingEffort  string
	HarnessID       string
	Stop            *TurnStop
	MessageCount    int
	CreatedAt       int64
	UpdatedAt       int64
}

func (s Summary) IsChild() bool                                                  { return s.ParentSessionID != "" && s.Owner != "" }
func (s Summary) SessionKind() string                                            { return "top" }
func (s Summary) SpawnOriginID() string                                          { return "" }
func (s Summary) ParentID() string                                               { return s.ParentSessionID }
func (s Summary) TopLevelAncestor(lookup func(string) (Summary, bool)) (Summary, bool) { return Summary{}, false }
func (s Summary) IsSubsession() bool                                             { return s.IsChild() }
func (s *Summary) UnmarshalJSON(data []byte) error                               { return nil }
""",
    )
    write_file(
        root,
        app_file,
        """package state

import "plume/internal/core/session"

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
	Sessions       []session.Summary
	Draft          *SessionView
	History        []string
	HistoryIdx     int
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
        "internal/app/state/session_collections.go",
        """package state

import "plume/internal/core/session"

func (a *App) CreateDraftView() *SessionView {
	a.Draft = &SessionView{}
	return a.Draft
}
func (a *App) DetachDraftView(expected *SessionView) bool {
	if a.Draft != expected { return false }
	a.Draft = nil
	return true
}
func (a *App) PushHistory(id string) {
	a.History = append(a.History, id)
	a.HistoryIdx = len(a.History)-1
}
func (a *App) ReplaceCurrentHistory(expected, id string) {
	if a.History[a.HistoryIdx] == expected { a.History[a.HistoryIdx] = id }
}

func (a *App) ReplaceSessionList(list []session.Summary) {
	a.Sessions = list
}

func (a *App) InsertSessionSummary(sum session.Summary, index int) bool {
	if sum.ID == "" || index < 0 || index > len(a.Sessions) {
		return false
	}
	a.Sessions = append(a.Sessions, session.Summary{})
	copy(a.Sessions[index+1:], a.Sessions[index:])
	a.Sessions[index] = sum
	return true
}

func (a *App) PatchSessionSummary(id string, change func(*session.Summary)) bool {
	if id == "" || change == nil {
		return false
	}
	for i := range a.Sessions {
		if a.Sessions[i].ID == id {
			cp := a.Sessions[i]
			change(&cp)
			if cp.ID != id {
				return false
			}
			a.Sessions[i] = cp
			return true
		}
	}
	return false
}

func (a *App) RemoveSessionSummaries(removed map[string]bool) {
	if len(removed) == 0 || len(a.Sessions) == 0 {
		return
	}
	w := 0
	for _, s := range a.Sessions {
		if removed[s.ID] {
			continue
		}
		a.Sessions[w] = s
		w++
	}
	clear(a.Sessions[w:])
	a.Sessions = a.Sessions[:w]
}

func (a *App) AttachSessionView(id string, view *SessionView) bool {
	if id == "" || view == nil || view.Disposed {
		return false
	}
	if a.Views == nil {
		a.Views = map[string]*SessionView{}
	}
	if existing := a.Views[id]; existing != nil {
		return existing == view
	}
	view.Id = id
	a.Views[id] = view
	return true
}

func (a *App) EnsureSessionView(id string) (*SessionView, bool) {
	if id == "" {
		return nil, false
	}
	if v := a.Views[id]; v != nil {
		if v.Disposed {
			return nil, false
		}
		return v, false
	}
	v := &SessionView{Id: id}
	if !a.AttachSessionView(id, v) {
		return nil, false
	}
	return v, true
}

func (a *App) DetachSessionView(id string, expected *SessionView) bool {
	if id == "" || expected == nil || a.Views == nil || a.Views[id] != expected {
		return false
	}
	delete(a.Views, id)
	return true
}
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

func newApp() *app {
	return &app{App: state.App{
		Views: map[string]*state.SessionView{},
	}}
}
""",
    )
    write_file(
        root,
        "internal/app/shell/run.go",
        """package shell

import "plume/internal/core/session"

func Run() {
	a := newApp()
	a.ReplaceSessionList([]session.Summary{})
}
""",
    )
    write_file(
        root,
        "internal/app/shell/sessionctl/session_nav.go",
        """package sessionctl

import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)

type Controller struct {
	App *state.App
}

func (s *Controller) ReloadSessions() {
	a := s.App
	a.RT.Dispatch(func() {
		a.ReplaceSessionList([]session.Summary{})
	})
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


def run_gate(
    repo_root: str,
    check_root: str | None = None,
    args: list[str] | None = None,
    extra_env: dict[str, str | None] | None = None,
) -> tuple[int, str, str]:
    env = os.environ.copy()
    if check_root is not None:
        env["PLUME_CHECK_ROOT"] = check_root
    if extra_env:
        for k, v in extra_env.items():
            if v is None:
                env.pop(k, None)
            else:
                env[k] = v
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


def clean_git_env() -> dict[str, str]:
    env = os.environ.copy()
    for k in list(env.keys()):
        if k.startswith("GIT_"):
            env.pop(k, None)
    return env


def git_run(cwd: str, *args: str) -> None:
    proc = subprocess.run(
        ["git", *args],
        cwd=cwd,
        env=clean_git_env(),
        capture_output=True,
        text=True,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"git {' '.join(args)} failed: {proc.stderr}")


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
        (
            "POS-R5-reads-value-methods-iter-cmp-len",
            "internal/app/state/app.go",
            {
                "internal/app/sidebar/projects/good_r5_reads.go": """package projects
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func goodReadsAndValueMethods(a *state.App, id string, target *state.SessionView) bool {
	if len(a.Sessions) == 0 || len(a.Views) == 0 {
		return false
	}
	for _, s := range a.Sessions {
		_ = s.IsChild()
		_ = s.SessionKind()
		_ = s.SpawnOriginID()
		_ = s.ParentID()
		_, _ = s.TopLevelAncestor(func(string) (session.Summary, bool) { return session.Summary{}, false })
		_ = s.IsSubsession()
		s.Pinned = true
	}
	cp := a.Sessions[0]
	cp.Title = "local-value-copy"
	for k, v := range a.Views {
		if k == id && v == target {
			return a.Sessions[0].IsChild()
		}
	}
	return a.Views[id] == target && a.CurrentID == id
}
""",
            },
        ),
        (
            "POS-R5-independent-same-name-struct-and-external-fields",
            "internal/app/state/app.go",
            {
                "internal/app/state/extensions/views/ops/ssh/good_independent.go": """package ssh
import (
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/app/state"
	"plume/internal/core/session"
)
type sshPublishEvent struct {
	Sessions *[]pluginapi.SSHConnectionRef
}
type independentBox struct {
	CurrentID string
	Sessions  []session.Summary
	Views     map[string]*state.SessionView
}
func (b *independentBox) ReplaceSessionList(list []session.Summary) { b.Sessions = list }
func goodIndependent(ev sshPublishEvent, resp pluginapi.TerminalSessionStateResponse) {
	if ev.Sessions != nil {
		_ = *ev.Sessions
	}
	ev.Sessions = nil
	resp.Sessions = nil
	box := &independentBox{
		CurrentID: "ok",
		Sessions:  []session.Summary{{ID: "s1"}},
		Views:     map[string]*state.SessionView{"s1": {}},
	}
	box.CurrentID = "next"
	box.Sessions[0].Pinned = true
	box.Views["s2"] = &state.SessionView{}
	delete(box.Views, "s1")
	box.ReplaceSessionList(nil)
}
""",
            },
        ),
        (
            "POS-R5-shadowing-and-local-rebind",
            "internal/app/state/app.go",
            {
                "internal/app/sidebar/projects/good_r5_shadow_rebind.go": """package projects
import (
	"slices"
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func goodShadowAndRebind(a *state.App, flag bool) {
	list := a.Sessions
	{
		list := make([]session.Summary, 1)
		list[0].Pinned = true
	}
	_ = len(list)

	rebound := a.Sessions
	rebound = make([]session.Summary, 1)
	rebound[0].Pinned = true

	branchRebound := a.Sessions
	if flag {
		branchRebound = slices.Clone(a.Sessions)
	} else {
		branchRebound = make([]session.Summary, 1)
	}
	branchRebound[0].Title = "safe"

	views := a.Views
	views = map[string]*state.SessionView{}
	views["k"] = &state.SessionView{}
	delete(views, "k")
}
""",
            },
        ),
        (
            "POS-R5-independent-copy-sort-and-sources",
            "internal/app/state/app.go",
            {
                "internal/app/sidebar/projects/good_r5_copies.go": """package projects
import (
	"maps"
	"slices"
	"sort"
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func goodCopiesAndSources(a *state.App) {
	past := slices.Clone(a.History)
	slices.Sort(past)
	_ = a.HistoryIdx
	if a.Draft != nil { a.Draft.Loading = false }
	local := struct{ Draft, HistoryIdx int; History []string }{History: []string{"local"}}
	local.Draft++
	local.History[local.HistoryIdx] = "edited"
	x, y := make([]session.Summary, 1), a.Sessions
	x, y = y, x
	y[0].Title = "local"
	rows := a.Sessions
	edit := func() { rows[0].Pinned = true }
	rows = slices.Clone(rows)
	edit()

	cloned := slices.Clone(a.Sessions)
	sort.Slice(cloned, func(i, j int) bool { return cloned[i].UpdatedAt > cloned[j].UpdatedAt })
	slices.SortFunc(cloned, func(x, y session.Summary) int { return 0 })

	spread := append([]session.Summary(nil), a.Sessions...)
	sort.SliceStable(spread, func(i, j int) bool { return spread[i].ID < spread[j].ID })

	buf := make([]session.Summary, len(a.Sessions))
	copy(buf, a.Sessions)
	buf[0].Pinned = true

	var grouped []session.Summary
	for _, s := range a.Sessions {
		if s.Pinned {
			grouped = append(grouped, s)
		}
	}
	sort.SliceStable(grouped, func(i, j int) bool { return grouped[i].UpdatedAt > grouped[j].UpdatedAt })

	vClone := maps.Clone(a.Views)
	delete(vClone, "id")
	dst := map[string]*state.SessionView{}
	maps.Copy(dst, a.Views)
	delete(dst, "id")
}
""",
            },
        ),
        (
            "POS-R5-view-internal-fields-and-plugin-private",
            "internal/app/state/app.go",
            {
                "internal/app/shell/good_r5_view_fields.go": """package shell
import "plume/internal/app/state"
type pluginPrivateState struct {
	sessions []string
	views    map[string]int
}
func goodViewInternalAndPluginPrivate(a *state.App, id string) {
	if v := a.Views[id]; v != nil {
		v.Loading = true
		v.SetGroupOpen("k", true)
	}
	if a.Views[id] != nil {
		a.Views[id].Loading = false
	}
	ps := &pluginPrivateState{
		sessions: []string{"a"},
		views:    map[string]int{"a": 1},
	}
	ps.sessions[0] = "b"
	ps.views["b"] = 2
	delete(ps.views, "a")
}
""",
            },
        ),
        (
            "POS-R5-readonly-helpers-and-callbacks",
            "internal/app/state/app.go",
            {
                "internal/app/settings/dialog/good_r5_helpers.go": """package dialog
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
type dialogView struct {
	sessions func() []session.Summary
	views    func() map[string]*state.SessionView
}
func newDialogView(a *state.App) *dialogView {
	return &dialogView{
		sessions: func() []session.Summary { return a.Sessions },
		views:    func() map[string]*state.SessionView { return a.Views },
	}
}
func signatureReadOnlyHelper(sessions []session.Summary) int {
	total := 0
	for i := range sessions {
		item := &sessions[i]
		if item.Archived {
			continue
		}
		if item.SpawnOriginID() != "" || item.ID != "" {
			total++
		}
	}
	return total
}
func countViewsHelper(views map[string]*state.SessionView) int {
	n := 0
	for _, v := range views {
		if v != nil && v.Loading {
			n++
		}
	}
	return n
}
func (d *dialogView) goodReadCallbacks() int {
	return signatureReadOnlyHelper(d.sessions()) + countViewsHelper(d.views())
}
""",
            },
        ),
        (
            "POS-R4-domain-view-state-app-main-thread",
            "internal/app/state/app.go",
            {
                "internal/app/chat/composer/good_view_state_app.go": """package composer
import "plume/internal/app/state"
type view struct {
	a *state.App
}
func (v *view) saveOnMainThread() {
	v.a.SavePreferences()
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
    fields = {
        "CurrentID": "string",
        "Sessions": "[]string",
        "Views": "map[string]*SessionView",
        "Draft": "*SessionView",
        "History": "[]string",
        "HistoryIdx": "int",
    }
    for missing in fields:
        members = "\n".join(f"{key} {typ}" for key, typ in fields.items() if key != missing)
        guard_cases.append((
            f"GUARD-missing-state-{missing.lower()}",
            {
                "internal/app/state/agent_runtime.go": "package state\ntype Runtime struct{}\n",
                "internal/app/state/app.go": (
                    "package state\ntype SessionView struct{}\n"
                    f"type App struct {{\nRT *Runtime\n{members}\n}}\n"
                ),
                "internal/app/shell/app.go": "package shell\n",
            },
            f"state.App 缺少必需的受保护核心字段 {missing}",
        ))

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
        (
            "R4w-goroutine-domain-view-state-app-method",
            "internal/app/chat/composer/bad_view_state_app.go",
            """package composer
import "plume/internal/app/state"
type view struct {
	a *state.App
}
func (v *view) badSaveFromGoroutine() {
	go func() {
		v.a.SavePreferences()
	}()
}
""",
            "调用主线程方法 .SavePreferences()",
            "internal/app/chat/composer/bad_view_state_app.go:8:",
            False,
        ),
        (
            "R4x-goroutine-domain-view-indirect-method",
            "internal/app/chat/composer/bad_view_indirect_method.go",
            """package composer
import "plume/internal/app/state"
type view struct {
	app *state.App
}
func (v *view) helper() {
	v.app.SavePreferences()
}
func (v *view) badIndirectFromGoroutine() {
	go func() {
		v.helper()
	}()
}
""",
            "调用主线程方法 .SavePreferences()",
            "internal/app/chat/composer/bad_view_indirect_method.go:7:",
            False,
        ),
        (
            "R4y-goroutine-newview-call-state-app",
            "internal/app/chat/composer/bad_newview_call.go",
            """package composer
import "plume/internal/app/state"
type view struct {
	app *state.App
}
func newView(a *state.App) *view {
	return &view{app: a}
}
func BadEntryFromNewView(a *state.App) {
	v := newView(a)
	go func() {
		v.app.SavePreferences()
	}()
}
""",
            "调用主线程方法 .SavePreferences()",
            "internal/app/chat/composer/bad_newview_call.go:12:",
            False,
        ),
        (
            "R4z-goroutine-composite-lit-view-method",
            "internal/app/chat/composer/bad_complit_view_method.go",
            """package composer
import "plume/internal/app/state"
type view struct {
	app *state.App
}
func (v *view) helper() {
	v.app.SavePreferences()
}
func BadEntryFromCompLit(a *state.App) {
	v := &view{app: a}
	go v.helper()
}
""",
            "调用主线程方法 .SavePreferences()",
            "internal/app/chat/composer/bad_complit_view_method.go:7:",
            False,
        ),
        (
            "R4aa-goroutine-stage-controller-direct",
            "internal/app/shell/bad_stage_ctrl.go",
            """package shell
import "plume/internal/app/desktop/stage"
func badStageInGoroutine(c *stage.Controller) {
	go func() {
		c.SyncFocus()
	}()
}
""",
            "调用主线程 UI 状态方法 .SyncFocus()",
            "internal/app/shell/bad_stage_ctrl.go:5:",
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
            "R5h-current-id-domain-view-app-field",
            "internal/app/chat/composer/bad_view_current_id.go",
            """package composer
import "plume/internal/app/state"
type view struct {
	app *state.App
}
func (v *view) bad() {
	v.app.CurrentID = "x"
}
""",
            "state.App.CurrentID 只能在 (*App).CommitActiveSession 中写入",
            "internal/app/chat/composer/bad_view_current_id.go:7:",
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
        # Rule 5 扩展：R5 会话列表（单责反例）
        (
            "R5p01-sessions-whole-assign",
            "internal/app/shell/bad_sess_assign.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App, list []session.Summary) {
	a.Sessions = list
}
""",
            "state.App.Sessions 禁止直接整表赋值",
            "internal/app/shell/bad_sess_assign.go:7:",
            False,
        ),
        (
            "R5p02-sessions-literal-init",
            "internal/app/shell/bad_sess_lit.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
var bad = &state.App{Sessions: []session.Summary{}}
""",
            "state.App.Sessions 禁止直接字面量初始化",
            "internal/app/shell/bad_sess_lit.go:6:",
            False,
        ),
        (
            "R5p03-sessions-elem-replace",
            "internal/app/shell/bad_sess_elem.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App, sum session.Summary) {
	a.Sessions[0] = sum
}
""",
            "state.App.Sessions 禁止直接索引元素赋值",
            "internal/app/shell/bad_sess_elem.go:7:",
            False,
        ),
        (
            "R5p04-sessions-field-pinned",
            "internal/app/shell/bad_sess_pinned.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	a.Sessions[0].Pinned = true
}
""",
            "state.App.Sessions 禁止直接元素字段 .Pinned 赋值",
            "internal/app/shell/bad_sess_pinned.go:4:",
            False,
        ),
        (
            "R5p05-sessions-elem-ptr-method",
            "internal/app/shell/bad_sess_ptr_method.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	_ = a.Sessions[0].UnmarshalJSON(nil)
}
""",
            "state.App.Sessions 禁止直接对受保护元素调用指针接收者方法 .UnmarshalJSON()",
            "internal/app/shell/bad_sess_ptr_method.go:4:",
            False,
        ),
        (
            "R5p06-sessions-addr-whole",
            "internal/app/shell/bad_sess_addr.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	_ = &a.Sessions
}
""",
            "state.App.Sessions 禁止直接取址",
            "internal/app/shell/bad_sess_addr.go:4:",
            False,
        ),
        (
            "R5p07-sessions-addr-elem",
            "internal/app/shell/bad_sess_addr_elem.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	_ = &a.Sessions[0]
}
""",
            "state.App.Sessions 禁止直接元素取址",
            "internal/app/shell/bad_sess_addr_elem.go:4:",
            False,
        ),
        (
            "R5p08-sessions-addr-elem-field",
            "internal/app/shell/bad_sess_addr_field.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	_ = &a.Sessions[0].Title
}
""",
            "state.App.Sessions 禁止直接元素字段 .Title 取址",
            "internal/app/shell/bad_sess_addr_field.go:4:",
            False,
        ),
        (
            "R5p09-sessions-incdec",
            "internal/app/shell/bad_sess_inc.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	a.Sessions[0].MessageCount++
}
""",
            "state.App.Sessions 禁止直接元素字段 .MessageCount 自增/自减(++)",
            "internal/app/shell/bad_sess_inc.go:4:",
            False,
        ),
        (
            "R5p10-sessions-compound-assign",
            "internal/app/shell/bad_sess_compound.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	a.Sessions[0].Title += "!"
}
""",
            "state.App.Sessions 禁止直接元素字段 .Title 复合赋值(+=)",
            "internal/app/shell/bad_sess_compound.go:4:",
            False,
        ),
        (
            "R5p11-sessions-range-lhs",
            "internal/app/shell/bad_sess_range.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App, xs []session.Summary) {
	for _, a.Sessions[0] = range xs {
	}
}
""",
            "state.App.Sessions 禁止直接索引元素 range 赋值",
            "internal/app/shell/bad_sess_range.go:7:",
            False,
        ),
        (
            "R5p12-sessions-multi-assign",
            "internal/app/shell/bad_sess_multi.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	_, a.Sessions[0].Title = 0, "x"
}
""",
            "state.App.Sessions 禁止直接元素字段 .Title 赋值",
            "internal/app/shell/bad_sess_multi.go:4:",
            False,
        ),
        (
            "R5p13-sessions-append",
            "internal/app/shell/bad_sess_append.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App, sum session.Summary) {
	_ = append(a.Sessions, sum)
}
""",
            "state.App.Sessions 禁止直接 append 追加",
            "internal/app/shell/bad_sess_append.go:7:",
            False,
        ),
        (
            "R5p14-sessions-copy-dest",
            "internal/app/shell/bad_sess_copy.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App, src []session.Summary) {
	copy(a.Sessions, src)
}
""",
            "state.App.Sessions 禁止直接 copy 覆盖目的",
            "internal/app/shell/bad_sess_copy.go:7:",
            False,
        ),
        (
            "R5p15-sessions-clear",
            "internal/app/shell/bad_sess_clear.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	clear(a.Sessions)
}
""",
            "state.App.Sessions 禁止直接 clear 清空",
            "internal/app/shell/bad_sess_clear.go:4:",
            False,
        ),
        (
            "R5p16-sessions-subslice-sort",
            "internal/app/shell/bad_sess_subslice_sort.go",
            """package shell
import (
	"sort"
	"plume/internal/app/state"
)
func bad(a *state.App) {
	sub := a.Sessions[1:]
	sort.Slice(sub, func(i, j int) bool { return false })
}
""",
            "state.App.Sessions 禁止直接调用 sort.Slice 原地排序",
            "internal/app/shell/bad_sess_subslice_sort.go:8:",
            False,
        ),
        (
            "R5p17-sessions-slices-deletefunc",
            "internal/app/shell/bad_sess_slices_del.go",
            """package shell
import (
	"slices"
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App) {
	_ = slices.DeleteFunc(a.Sessions, func(s session.Summary) bool { return s.ID == "x" })
}
""",
            "state.App.Sessions 禁止直接调用 slices.DeleteFunc 原地修改",
            "internal/app/shell/bad_sess_slices_del.go:8:",
            False,
        ),
        (
            "R5p18-sessions-slices-insert",
            "internal/app/shell/bad_sess_slices_ins.go",
            """package shell
import (
	"slices"
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App, sum session.Summary) {
	_ = slices.Insert(a.Sessions, 0, sum)
}
""",
            "state.App.Sessions 禁止直接调用 slices.Insert 原地修改",
            "internal/app/shell/bad_sess_slices_ins.go:8:",
            False,
        ),
        (
            "R5p19-sessions-slices-reverse",
            "internal/app/shell/bad_sess_slices_rev.go",
            """package shell
import (
	"slices"
	"plume/internal/app/state"
)
func bad(a *state.App) {
	slices.Reverse(a.Sessions)
}
""",
            "state.App.Sessions 禁止直接调用 slices.Reverse 原地修改",
            "internal/app/shell/bad_sess_slices_rev.go:7:",
            False,
        ),
        (
            "R5p20-sessions-stdlib-renamed-import",
            "internal/app/shell/bad_sess_renamed_stdlib.go",
            """package shell
import (
	sl "slices"
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App) {
	sl.SortFunc(a.Sessions, func(x, y session.Summary) int { return 0 })
}
""",
            "state.App.Sessions 禁止直接调用 slices.SortFunc 原地修改",
            "internal/app/shell/bad_sess_renamed_stdlib.go:8:",
            False,
        ),
        (
            "R5p21-sessions-underlying-conversion",
            "internal/app/shell/bad_sess_conv.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
type namedSessions []session.Summary
func bad(a *state.App) {
	s := namedSessions(a.Sessions)
	s[0].Pinned = true
}
""",
            "state.App.Sessions 禁止直接元素字段 .Pinned 赋值",
            "internal/app/shell/bad_sess_conv.go:9:",
            False,
        ),
        (
            "R5p23-sessions-slices-replace",
            "internal/app/shell/bad_sess_slices_replace.go",
            """package shell
import (
	"slices"
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App, sum session.Summary) {
	_ = slices.Replace(a.Sessions, 0, 1, sum)
}
""",
            "state.App.Sessions 禁止直接调用 slices.Replace 原地修改",
            "internal/app/shell/bad_sess_slices_replace.go:8:",
            False,
        ),
        (
            "R5p24-sessions-slices-compact",
            "internal/app/shell/bad_sess_slices_compact.go",
            """package shell
import (
	"slices"
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App) {
	_ = slices.CompactFunc(a.Sessions, func(x, y session.Summary) bool { return x.ID == y.ID })
}
""",
            "state.App.Sessions 禁止直接调用 slices.CompactFunc 原地修改",
            "internal/app/shell/bad_sess_slices_compact.go:8:",
            False,
        ),
        # Rule 5 扩展：R5 视图表（单责反例）
        (
            "R5q01-views-empty-init-outside-newapp",
            "internal/app/shell/bad_views_init.go",
            """package shell
import "plume/internal/app/state"
func bad() {
	_ = &state.App{Views: map[string]*state.SessionView{}}
}
""",
            "state.App.Views 禁止直接字面量初始化",
            "internal/app/shell/bad_views_init.go:4:",
            False,
        ),
        (
            "R5q02-views-rebind",
            "internal/app/shell/bad_views_rebind.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	a.Views = map[string]*state.SessionView{}
}
""",
            "state.App.Views 禁止直接整表赋值",
            "internal/app/shell/bad_views_rebind.go:4:",
            False,
        ),
        (
            "R5q03-views-key-insert",
            "internal/app/shell/bad_views_insert.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App, v *state.SessionView) {
	a.Views["s1"] = v
}
""",
            "state.App.Views 禁止直接按键赋值",
            "internal/app/shell/bad_views_insert.go:4:",
            False,
        ),
        (
            "R5q04-views-key-overwrite",
            "internal/app/shell/bad_views_overwrite.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App, id string) {
	a.Views[id] = nil
}
""",
            "state.App.Views 禁止直接按键赋值",
            "internal/app/shell/bad_views_overwrite.go:4:",
            False,
        ),
        (
            "R5q05-views-delete",
            "internal/app/shell/bad_views_delete.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App, id string) {
	delete(a.Views, id)
}
""",
            "state.App.Views 禁止直接 delete，请通过 DetachSessionView / DiscardNewSessionView 按实例摘除，正式删除由 CleanupDeletedSessions 编排",
            "internal/app/shell/bad_views_delete.go:4:",
            False,
        ),
        (
            "R5q06-views-clear",
            "internal/app/shell/bad_views_clear.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	clear(a.Views)
}
""",
            "state.App.Views 禁止直接 clear 清空",
            "internal/app/shell/bad_views_clear.go:4:",
            False,
        ),
        (
            "R5q07-views-maps-copy-dest",
            "internal/app/shell/bad_views_maps_copy.go",
            """package shell
import (
	"maps"
	"plume/internal/app/state"
)
func bad(a *state.App, src map[string]*state.SessionView) {
	maps.Copy(a.Views, src)
}
""",
            "state.App.Views 禁止直接调用 maps.Copy 原地修改",
            "internal/app/shell/bad_views_maps_copy.go:7:",
            False,
        ),
        (
            "R5q08-views-maps-deletefunc-renamed",
            "internal/app/shell/bad_views_maps_del.go",
            """package shell
import (
	mp "maps"
	"plume/internal/app/state"
)
func bad(a *state.App) {
	mp.DeleteFunc(a.Views, func(k string, v *state.SessionView) bool { return true })
}
""",
            "state.App.Views 禁止直接调用 maps.DeleteFunc 原地修改",
            "internal/app/shell/bad_views_maps_del.go:7:",
            False,
        ),
        (
            "R5q09-views-local-alias",
            "internal/app/shell/bad_views_alias.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App, v *state.SessionView) {
	m := a.Views
	m["s1"] = v
}
""",
            "state.App.Views 禁止直接按键赋值",
            "internal/app/shell/bad_views_alias.go:5:",
            False,
        ),
        (
            "R5q10-views-closure-captured-alias",
            "internal/app/shell/bad_views_closure.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	m := a.Views
	cb := func() {
		delete(m, "s1")
	}
	_ = cb
}
""",
            "state.App.Views 禁止直接 delete",
            "internal/app/shell/bad_views_closure.go:6:",
            False,
        ),
        (
            "R5q11-views-addr-of",
            "internal/app/shell/bad_views_addr.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	_ = &a.Views
}
""",
            "state.App.Views 禁止直接取址",
            "internal/app/shell/bad_views_addr.go:4:",
            False,
        ),
        (
            "R5q14-views-domain-view-app-field",
            "internal/app/chat/composer/bad_view_views_write.go",
            """package composer
import "plume/internal/app/state"
type view struct {
	app *state.App
}
func (v *view) bad() {
	v.app.Views["x"] = nil
}
""",
            "state.App.Views 禁止直接按键赋值",
            "internal/app/chat/composer/bad_view_views_write.go:7:",
            False,
        ),
        # Rule 5 扩展：R5 来源、别名、授权伪造与 ReplaceSessionList 调用点（单责反例）
        (
            "R5r01-origin-embedded-promotion",
            "internal/app/shell/bad_orig_embed.go",
            """package shell
func (h *app) bad() {
	h.Sessions[0].Pinned = true
}
""",
            "state.App.Sessions 禁止直接元素字段 .Pinned 赋值",
            "internal/app/shell/bad_orig_embed.go:3:",
            False,
        ),
        (
            "R5r02-origin-explicit-dot-app",
            "internal/app/shell/bad_orig_dotapp.go",
            """package shell
func bad(h *app) {
	h.App.Views["s1"] = nil
}
""",
            "state.App.Views 禁止直接按键赋值",
            "internal/app/shell/bad_orig_dotapp.go:3:",
            False,
        ),
        (
            "R5r03-origin-receiver-alias",
            "internal/app/state/bad_orig_recv_alias.go",
            """package state
func (a *App) bad() {
	alias := a
	alias.Sessions[0].Pinned = true
}
""",
            "state.App.Sessions 禁止直接元素字段 .Pinned 赋值",
            "internal/app/state/bad_orig_recv_alias.go:4:",
            False,
        ),
        (
            "R5r04-origin-chained-local-alias",
            "internal/app/shell/bad_orig_chain.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	s1 := a.Sessions
	s2 := s1[1:]
	s3 := s2
	s3[0].Title = "mut"
}
""",
            "state.App.Sessions 禁止直接元素字段 .Title 赋值",
            "internal/app/shell/bad_orig_chain.go:7:",
            False,
        ),
        (
            "R5r05-origin-branch-merge",
            "internal/app/shell/bad_orig_branch.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App, flag bool) {
	var list []session.Summary
	if flag {
		list = a.Sessions
	} else {
		list = make([]session.Summary, 1)
	}
	list[0].Pinned = true
}
""",
            "state.App.Sessions 禁止直接元素字段 .Pinned 赋值",
            "internal/app/shell/bad_orig_branch.go:13:",
            False,
        ),
        (
            "R5r06-origin-borrowed-read-callback-sessions",
            "internal/app/sidebar/projects/bad_orig_cb_sess.go",
            """package projects
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
type sessReader struct {
	sessions func() []session.Summary
}
func newSessReader(a *state.App) *sessReader {
	return &sessReader{sessions: func() []session.Summary { return a.Sessions }}
}
func (r *sessReader) bad() {
	r.sessions()[0].Pinned = true
}
""",
            "state.App.Sessions 禁止直接元素字段 .Pinned 赋值",
            "internal/app/sidebar/projects/bad_orig_cb_sess.go:13:",
            False,
        ),
        (
            "R5r07-origin-borrowed-read-callback-views",
            "internal/app/sidebar/projects/bad_orig_cb_views.go",
            """package projects
import "plume/internal/app/state"
type viewReader struct {
	views func() map[string]*state.SessionView
}
func newViewReader(a *state.App) *viewReader {
	return &viewReader{views: func() map[string]*state.SessionView { return a.Views }}
}
func (r *viewReader) bad() {
	delete(r.views(), "s1")
}
""",
            "state.App.Views 禁止直接 delete",
            "internal/app/sidebar/projects/bad_orig_cb_views.go:10:",
            False,
        ),
        (
            "R5r08-origin-borrowed-struct-field",
            "internal/app/desktop/media/bad_orig_borrowed_field.go",
            """package media
import "plume/internal/app/state"
type mediaView struct {
	views map[string]*state.SessionView
}
func newMediaView(a *state.App) *mediaView {
	return &mediaView{views: a.Views}
}
func (m *mediaView) bad() {
	m.views["s1"] = nil
}
""",
            "state.App.Views 禁止直接按键赋值",
            "internal/app/desktop/media/bad_orig_borrowed_field.go:10:",
            False,
        ),
        (
            "R5r09-origin-same-pkg-write-helper",
            "internal/app/shell/bad_orig_helper.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func mutateSessions(list []session.Summary) {
	list[0].Pinned = true
}
func bad(a *state.App) {
	mutateSessions(a.Sessions)
}
""",
            "state.App.Sessions 禁止直接元素字段 .Pinned 赋值",
            "internal/app/shell/bad_orig_helper.go:7:",
            False,
        ),
        (
            "R5r10-origin-same-pkg-helper-ptr-escape",
            "internal/app/shell/bad_orig_helper_leak.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func leakElem(list []session.Summary) *session.Summary {
	return &list[0]
}
func bad(a *state.App) {
	_ = leakElem(a.Sessions)
}
""",
            "state.App.Sessions 禁止直接元素取址",
            "internal/app/shell/bad_orig_helper_leak.go:7:",
            False,
        ),
        (
            "R5r11-origin-same-pkg-helper-elem-ptr-write",
            "internal/app/shell/bad_orig_helper_ptr_write.go",
            """package shell
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func mutateElemPtr(list []session.Summary) {
	p := &list[0]
	p.Pinned = true
}
func bad(a *state.App) {
	mutateElemPtr(a.Sessions)
}
""",
            "state.App.Sessions 禁止直接元素字段 .Pinned 赋值",
            "internal/app/shell/bad_orig_helper_ptr_write.go:8:",
            False,
        ),
        (
            "R5r12-origin-forged-plain-func",
            "internal/app/state/bad_forged_func.go",
            """package state
import "plume/internal/core/session"
func InsertSessionSummary(a *App, list []session.Summary) {
	a.Sessions = list
}
""",
            "state.App.Sessions 禁止直接整表赋值",
            "internal/app/state/bad_forged_func.go:4:",
            False,
        ),
        (
            "R5r13-origin-forged-same-name-method-other-pkg",
            "internal/app/shell/bad_forged_method.go",
            """package shell
import "plume/internal/app/state"
func (h *app) AttachSessionView(id string, v *state.SessionView) bool {
	h.Views[id] = v
	return true
}
""",
            "state.App.Views 禁止直接按键赋值",
            "internal/app/shell/bad_forged_method.go:4:",
            False,
        ),
        (
            "R5r14-origin-replace-list-unauthorized-call",
            "internal/app/sidebar/projects/bad_replace_call.go",
            """package projects
import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)
func bad(a *state.App, list []session.Summary) {
	a.ReplaceSessionList(list)
}
""",
            "(*state.App).ReplaceSessionList 仅允许在 internal/app/shell.Run 与 internal/app/shell/sessionctl.(*Controller).ReloadSessions 中直接调用",
            "internal/app/sidebar/projects/bad_replace_call.go:7:",
            False,
        ),
        (
            "R5r15-origin-replace-list-method-value",
            "internal/app/shell/bad_replace_methodval.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	fn := a.ReplaceSessionList
	_ = fn
}
""",
            "(*state.App).ReplaceSessionList 禁止作为方法值或方法表达式传递/缓存",
            "internal/app/shell/bad_replace_methodval.go:4:",
            False,
        ),
        (
            "R5r16-origin-unresolved-sessions-write",
            "internal/app/shell/bad_unresolved_sess.go",
            """package shell
func bad() {
	unknownHost().Sessions = nil
}
""",
            "无法确认 Sessions 写入目标",
            "internal/app/shell/bad_unresolved_sess.go:3:",
            False,
        ),
        (
            "R5r17-origin-unresolved-views-delete",
            "internal/app/shell/bad_unresolved_views.go",
            """package shell
func bad() {
	delete(unknownHost().Views, "s1")
}
""",
            "无法确认 Views 写入目标",
            "internal/app/shell/bad_unresolved_views.go:3:",
            False,
        ),
        (
            "R5r21-origin-deref-type-alias-sessions",
            "internal/app/shell/bad_orig_deref_sess.go",
            """package shell
import st "plume/internal/app/state"
type appAlias = st.App
func bad(host *appAlias) {
	(*host).Sessions[0].Pinned = true
}
""",
            "state.App.Sessions 禁止直接元素字段 .Pinned 赋值",
            "internal/app/shell/bad_orig_deref_sess.go:5:",
            False,
        ),
        (
            "R5r22-swap-sessions",
            "internal/app/shell/bad_swap_sessions.go",
            """package shell
import "plume/internal/app/state"
import "plume/internal/core/session"
func bad(a *state.App) {
	x, y := a.Sessions, make([]session.Summary, 1)
	x, y = y, x
	y[0].Title = "bad"
}
""",
            "state.App.Sessions 禁止直接元素字段 .Title 赋值",
            "internal/app/shell/bad_swap_sessions.go:7:",
            False,
        ),
        (
            "R5r23-swap-views",
            "internal/app/shell/bad_swap_views.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	x, y := a.Views, make(map[string]*state.SessionView)
	x, y = y, x
	clear(y)
}
""",
            "state.App.Views 禁止直接 clear 清空",
            "internal/app/shell/bad_swap_views.go:6:",
            False,
        ),
        (
            "R5r24-named-result",
            "internal/app/shell/bad_named_result.go",
            """package shell
import "plume/internal/app/state"
import "plume/internal/core/session"
func rows(a *state.App) (out []session.Summary) {
	out = a.Sessions
	return
}
func bad(a *state.App) {
	rows(a)[0].Title = "bad"
}
""",
            "state.App.Sessions 禁止直接元素字段 .Title 赋值",
            "internal/app/shell/bad_named_result.go:9:",
            False,
        ),
        (
            "R5r25-getter-alias",
            "internal/app/shell/bad_getter_alias.go",
            """package shell
import "plume/internal/app/state"
import "plume/internal/core/session"
func rows(a *state.App) []session.Summary { return a.Sessions }
func bad(a *state.App) {
	f := rows
	f(a)[0].Title = "bad"
}
""",
            "state.App.Sessions 禁止直接元素字段 .Title 赋值",
            "internal/app/shell/bad_getter_alias.go:7:",
            False,
        ),
        (
            "R5r26-reverse-alias",
            "internal/app/shell/bad_reverse_alias.go",
            """package shell
import "plume/internal/app/state"
import "slices"
import "plume/internal/core/session"
func bad(a *state.App) {
	reverse := slices.Reverse[[]session.Summary]
	reverse(a.Sessions)
}
""",
            "state.App.Sessions 禁止直接调用 slices.Reverse 原地修改",
            "internal/app/shell/bad_reverse_alias.go:7:",
            False,
        ),
        (
            "R5r27-app-overwrite",
            "internal/app/shell/bad_app_overwrite.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	*a = state.App{}
}
""",
            "state.App 禁止整体覆盖",
            "internal/app/shell/bad_app_overwrite.go:4:",
            False,
        ),
        (
            "R5r28-captured-rebound",
            "internal/app/shell/bad_captured_rebound.go",
            """package shell
import "plume/internal/app/state"
import "plume/internal/core/session"
func bad(a *state.App) {
	var rows []session.Summary
	f := func() { rows[0].Title = "bad" }
	rows = a.Sessions
	f()
}
""",
            "state.App.Sessions 禁止直接元素字段 .Title 赋值",
            "internal/app/shell/bad_captured_rebound.go:6:",
            False,
        ),
        (
            "R5s01-draft-write",
            "internal/app/shell/bad_draft_write.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	a.Draft = &state.SessionView{}
}
""",
            "state.App.Draft 禁止直接",
            "internal/app/shell/bad_draft_write.go:4:",
            False,
        ),
        (
            "R5s02-draft-address",
            "internal/app/shell/bad_draft_address.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	_ = &a.Draft
}
""",
            "state.App.Draft 禁止直接",
            "internal/app/shell/bad_draft_address.go:4:",
            False,
        ),
        (
            "R5s03-history-index",
            "internal/app/shell/bad_history_index.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	a.HistoryIdx++
}
""",
            "state.App.HistoryIdx 禁止直接",
            "internal/app/shell/bad_history_index.go:4:",
            False,
        ),
        (
            "R5s04-history-overwrite",
            "internal/app/shell/bad_history_overwrite.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	a.History = nil
}
""",
            "state.App.History 禁止直接",
            "internal/app/shell/bad_history_overwrite.go:4:",
            False,
        ),
        (
            "R5s05-history-alias",
            "internal/app/shell/bad_history_alias.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	entries := a.History[1:]
	entries[0] = "bad"
}
""",
            "state.App.History 禁止直接",
            "internal/app/shell/bad_history_alias.go:5:",
            False,
        ),
        (
            "R5s06-history-copy",
            "internal/app/shell/bad_history_copy.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	copy(a.History, []string{"bad"})
}
""",
            "state.App.History 禁止直接",
            "internal/app/shell/bad_history_copy.go:4:",
            False,
        ),
        (
            "R5s07-history-append",
            "internal/app/shell/bad_history_append.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	_ = append(a.History, "bad")
}
""",
            "state.App.History 禁止直接",
            "internal/app/shell/bad_history_append.go:4:",
            False,
        ),
        (
            "R5s08-history-sort",
            "internal/app/shell/bad_history_sort.go",
            """package shell
import "plume/internal/app/state"
import "slices"
func bad(a *state.App) {
	slices.Sort(a.History)
}
""",
            "state.App.History 禁止直接",
            "internal/app/shell/bad_history_sort.go:5:",
            False,
        ),
        (
            "R5s09-history-closure",
            "internal/app/shell/bad_history_closure.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	h := a.History
	run := func() { clear(h) }
	run()
}
""",
            "state.App.History 禁止直接",
            "internal/app/shell/bad_history_closure.go:5:",
            False,
        ),
        (
            "R5s10-history-elem-ref",
            "internal/app/shell/bad_history_elem_ref.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	_ = &a.History[0]
}
""",
            "state.App.History 禁止直接",
            "internal/app/shell/bad_history_elem_ref.go:4:",
            False,
        ),
        (
            "R5s11-history-helper",
            "internal/app/shell/bad_history_helper.go",
            """package shell
import "plume/internal/app/state"
func mutate(h []string) { h[0] = "bad" }
func bad(a *state.App) {
	mutate(a.History)
}
""",
            "state.App.History 禁止直接",
            "internal/app/shell/bad_history_helper.go:3:",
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

    # --- D2. 需覆写夹具基线文件的 Rule 5 单责反例 ---
    r5_override_neg_cases: list[tuple[str, dict[str, str], str, str]] = [
        (
            "R5p22-sessions-dynamic-new-summary-field",
            {
                "internal/core/session/summary.go": """package session
type Summary struct {
	ID          string
	CustomBadge string
}
func (s Summary) IsChild() bool { return false }
func (s *Summary) UnmarshalJSON(data []byte) error { return nil }
""",
                "internal/app/shell/bad_new_field.go": """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	a.Sessions[0].CustomBadge = "vip"
}
""",
            },
            "state.App.Sessions 禁止直接元素字段 .CustomBadge 赋值",
            "internal/app/shell/bad_new_field.go:4:",
        ),
        (
            "R5q12-views-nonempty-init-in-newapp",
            {
                "internal/app/shell/app.go": """package shell
import "plume/internal/app/state"
type app struct {
	state.App
	ok bool
}
func newApp() *app {
	return &app{App: state.App{
		Views: map[string]*state.SessionView{"s1": nil},
	}}
}
""",
            },
            "state.App.Views 禁止直接字面量初始化",
            "internal/app/shell/app.go:9:",
        ),
        (
            "R5q13-views-ensure-direct-write",
            {
                "internal/app/state/session_collections.go": """package state
import "plume/internal/core/session"
func (a *App) ReplaceSessionList(list []session.Summary) { a.Sessions = list }
func (a *App) EnsureSessionView(id string) (*SessionView, bool) {
	v := &SessionView{Id: id}
	a.Views[id] = v
	return v, true
}
""",
            },
            "state.App.Views 禁止直接按键赋值",
            "internal/app/state/session_collections.go:6:",
        ),
        (
            "R5r18-origin-nested-closure-in-authorized",
            {
                "internal/app/state/session_collections.go": """package state
import "plume/internal/core/session"
func (a *App) ReplaceSessionList(list []session.Summary) {
	func() {
		a.Sessions = list
	}()
}
""",
            },
            "state.App.Sessions 禁止直接整表赋值",
            "internal/app/state/session_collections.go:5:",
        ),
        (
            "R5r19-origin-other-receiver-in-authorized",
            {
                "internal/app/state/session_collections.go": """package state
import "plume/internal/core/session"
func (a *App) ReplaceSessionList(other *App, list []session.Summary) {
	other.Sessions = list
}
""",
            },
            "state.App.Sessions 禁止直接整表赋值",
            "internal/app/state/session_collections.go:4:",
        ),
        (
            "R5r20-origin-forged-value-recv-commit",
            {
                "internal/app/state/bad_val_recv.go": """package state
func (a App) CommitActiveSession(id string) {
	a.CurrentID = id
}
""",
            },
            "state.App.CurrentID 只能在 (*App).CommitActiveSession 中写入",
            "internal/app/state/bad_val_recv.go:3:",
        ),
    ]
    for name, files, expect_msg, expect_loc in r5_override_neg_cases:
        tmp = tempfile.mkdtemp(prefix=f"plume-ast-{name}-")
        try:
            make_clean_fixture(tmp)
            for rel, content in files.items():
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

    # --- E. state.App 新增共享字段提醒（WARN [APP_FIELD]，独立隔离 Git 仓库验证） ---
    def make_git_fixture(tmp: str, commit: bool = True) -> None:
        make_clean_fixture(tmp)
        git_run(tmp, "init", "-q")
        git_run(tmp, "config", "user.email", "ci@example.com")
        git_run(tmp, "config", "user.name", "Plume CI")
        if commit:
            git_run(tmp, "add", ".")
            git_run(tmp, "commit", "-q", "-m", "baseline")

    field_cases_count = 0

    def run_field_case(name: str, fn) -> None:
        nonlocal field_cases_count
        field_cases_count += 1
        tmp = tempfile.mkdtemp(prefix=f"plume-ast-{name}-")
        try:
            detail = fn(tmp)
            record_pass(name, detail)
        except AssertionError as exc:
            failures.append(f"[{name}] {exc}")
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def _field_single(tmp: str) -> str:
        make_git_fixture(tmp)
        p = os.path.join(tmp, "internal/app/state/app.go")
        src = open(p, encoding="utf-8").read().replace("ErrorText      string", "ErrorText      string\n\tSharedFlag     bool")
        write_file(tmp, "internal/app/state/app.go", src)
        rc, out, err = run_gate(repo_root, tmp, extra_env={"CI": None, "PLUME_APP_FIELD_BASE_REF": None})
        assert rc == 0, f"期望退出 0 却得 rc={rc}, stderr={err}"
        assert "WARN [APP_FIELD] SharedFlag (internal/app/state/app.go:" in out, f"stdout 缺少单字段提醒: {out}"
        assert err == "", f"不应输出 stderr: {err}"
        return "stdout 输出单字段提醒且退出 0"

    def _field_multi(tmp: str) -> str:
        make_git_fixture(tmp)
        p = os.path.join(tmp, "internal/app/state/app.go")
        src = open(p, encoding="utf-8").read().replace("ErrorText      string", "ErrorText      string\n\tAlphaShared, BetaShared string")
        write_file(tmp, "internal/app/state/app.go", src)
        rc, out, err = run_gate(repo_root, tmp, extra_env={"CI": None, "PLUME_APP_FIELD_BASE_REF": None})
        assert rc == 0, f"期望退出 0 却得 rc={rc}, stderr={err}"
        assert "WARN [APP_FIELD] AlphaShared (" in out and "WARN [APP_FIELD] BetaShared (" in out, f"多字段同行未逐个展开: {out}"
        return "多字段同行声明逐个输出 WARN [APP_FIELD] 且退出 0"

    def _field_rename(tmp: str) -> str:
        make_git_fixture(tmp)
        p = os.path.join(tmp, "internal/app/state/app.go")
        src = open(p, encoding="utf-8").read().replace("PendingToasts  []string", "ToastQueue     []string")
        write_file(tmp, "internal/app/state/app.go", src)
        rc, out, err = run_gate(repo_root, tmp, extra_env={"CI": None, "PLUME_APP_FIELD_BASE_REF": None})
        assert rc == 0, f"期望退出 0 却得 rc={rc}, stderr={err}"
        assert out.count("WARN [APP_FIELD] ToastQueue (") == 1, f"改名新字段应精确提醒一次: {out}"
        assert "PendingToasts" not in out, f"旧字段名不应出现在提醒中: {out}"
        return "字段改名仅提醒新名称一次且退出 0"

    def _field_reorder_delete(tmp: str) -> str:
        make_git_fixture(tmp)
        p = os.path.join(tmp, "internal/app/state/app.go")
        src = open(p, encoding="utf-8").read()
        src = src.replace("\tPendingToasts  []string\n\tErrorText      string", "\t// 仅调整顺序与注释并删除一个非受保护字段\n\tErrorText      string")
        write_file(tmp, "internal/app/state/app.go", src)
        rc, out, err = run_gate(repo_root, tmp, extra_env={"CI": None, "PLUME_APP_FIELD_BASE_REF": None})
        assert rc == 0, f"期望退出 0 却得 rc={rc}, stderr={err}"
        assert "WARN [APP_FIELD]" not in out, f"重排/注释/删字段不应触发提醒: {out}"
        return "重排/注释/删除零提醒且退出 0"

    def _field_no_diff(tmp: str) -> str:
        make_git_fixture(tmp)
        rc, out, err = run_gate(repo_root, tmp, extra_env={"CI": None, "PLUME_APP_FIELD_BASE_REF": None})
        assert rc == 0, f"期望退出 0 却得 rc={rc}, stderr={err}"
        assert "WARN [APP_FIELD]" not in out, f"无差异不应触发提醒: {out}"
        return "无差异零提醒且退出 0"

    def _field_missing_history(tmp: str) -> str:
        make_git_fixture(tmp, commit=False)
        rc, out, err = run_gate(repo_root, tmp, extra_env={"CI": None, "PLUME_APP_FIELD_BASE_REF": None})
        assert rc == 0, f"缺少历史对象应继续硬门禁并退出 0，实得 rc={rc}, stderr={err}"
        assert "WARN [APP_FIELD] 无法读取 Git 基线 HEAD:internal/app/state/app.go" in out, f"缺少历史对象应说明不可用原因: {out}"
        assert "OK  check-app-concurrency" in out, f"硬门禁仍须执行: {out}"
        return "缺少历史对象输出不可用原因并继续完整硬门禁"

    def _field_ci_head_parent(tmp: str) -> str:
        make_git_fixture(tmp)
        p = os.path.join(tmp, "internal/app/state/app.go")
        src = open(p, encoding="utf-8").read().replace("ErrorText      string", "ErrorText      string\n\tAddedInCommit2 int")
        write_file(tmp, "internal/app/state/app.go", src)
        git_run(tmp, "add", "internal/app/state/app.go")
        git_run(tmp, "commit", "-q", "-m", "add field in commit 2")
        rc_local, out_local, err_local = run_gate(repo_root, tmp, extra_env={"CI": None, "PLUME_APP_FIELD_BASE_REF": None})
        assert rc_local == 0 and "WARN [APP_FIELD]" not in out_local, f"本地洁净工作树对照 HEAD 应无提醒: rc={rc_local}, out={out_local}, err={err_local}"
        rc_ci, out_ci, err_ci = run_gate(repo_root, tmp, extra_env={"CI": "1", "PLUME_APP_FIELD_BASE_REF": None})
        assert rc_ci == 0, f"CI 模式期望退出 0，实得 rc={rc_ci}, stderr={err_ci}"
        assert "WARN [APP_FIELD] AddedInCommit2 (" in out_ci and "HEAD^1" in out_ci, f"CI=1 应切至 HEAD^1 并提醒 AddedInCommit2: {out_ci}"
        return "CI=1 切换 HEAD^1 精确提醒且本地 HEAD 洁净无噪音"

    def _field_base_ref_override(tmp: str) -> str:
        make_git_fixture(tmp)
        p = os.path.join(tmp, "internal/app/state/app.go")
        src = open(p, encoding="utf-8").read().replace("ErrorText      string", "ErrorText      string\n\tCommit2Field int")
        write_file(tmp, "internal/app/state/app.go", src)
        git_run(tmp, "add", "internal/app/state/app.go")
        git_run(tmp, "commit", "-q", "-m", "commit 2")
        src2 = open(p, encoding="utf-8").read().replace("Commit2Field int", "Commit2Field int\n\tCommit3Field int")
        write_file(tmp, "internal/app/state/app.go", src2)
        git_run(tmp, "add", "internal/app/state/app.go")
        git_run(tmp, "commit", "-q", "-m", "commit 3")
        rc, out, err = run_gate(repo_root, tmp, extra_env={"CI": "1", "PLUME_APP_FIELD_BASE_REF": "HEAD~2"})
        assert rc == 0, f"基线覆写期望退出 0，实得 rc={rc}, stderr={err}"
        assert "WARN [APP_FIELD] Commit2Field (" in out and "WARN [APP_FIELD] Commit3Field (" in out, f"PLUME_APP_FIELD_BASE_REF=HEAD~2 应同时提醒两笔新增字段: {out}"
        return "PLUME_APP_FIELD_BASE_REF 覆写基线精确生效"

    def _field_non_git_silent(tmp: str) -> str:
        make_clean_fixture(tmp)
        p = os.path.join(tmp, "internal/app/state/app.go")
        src = open(p, encoding="utf-8").read().replace("ErrorText      string", "ErrorText      string\n\tNonGitExtra bool")
        write_file(tmp, "internal/app/state/app.go", src)
        rc, out, err = run_gate(repo_root, tmp, extra_env={"CI": None, "PLUME_APP_FIELD_BASE_REF": None})
        assert rc == 0, f"非 Git 夹具期望退出 0，实得 rc={rc}, stderr={err}"
        assert "WARN [APP_FIELD]" not in out and "WARN [APP_FIELD]" not in err, f"非 Git 夹具应静默跳过对比: out={out}, err={err}"
        return "非 Git 临时夹具静默跳过且零噪音"

    def _field_warn_and_hard_error(tmp: str) -> str:
        make_git_fixture(tmp)
        p = os.path.join(tmp, "internal/app/state/app.go")
        src = open(p, encoding="utf-8").read().replace("ErrorText      string", "ErrorText      string\n\tCoexistField string")
        write_file(tmp, "internal/app/state/app.go", src)
        write_file(
            tmp,
            "internal/app/shell/bad_coexist.go",
            """package shell
import "plume/internal/app/state"
func bad(a *state.App) {
	a.Views["x"] = nil
}
""",
        )
        rc, out, err = run_gate(repo_root, tmp, extra_env={"CI": None, "PLUME_APP_FIELD_BASE_REF": None})
        assert rc != 0, f"存在硬错误时必须返回非零: rc={rc}, out={out}"
        assert "WARN [APP_FIELD] CoexistField (" in out, f"硬错误存在时 stdout 仍应输出字段提醒: out={out}"
        assert "state.App.Views 禁止直接按键赋值" in err, f"stderr 应包含硬错误: err={err}"
        return "字段提醒（stdout）与硬错误（stderr + 非零退出码）共存互不掩盖"

    for fname, fn in [
        ("FIELD-single-added", _field_single),
        ("FIELD-multi-name-decl", _field_multi),
        ("FIELD-renamed", _field_rename),
        ("FIELD-reordered-comments-deleted-no-warn", _field_reorder_delete),
        ("FIELD-no-diff-no-warn", _field_no_diff),
        ("FIELD-missing-history-object", _field_missing_history),
        ("FIELD-ci-head-parent-1", _field_ci_head_parent),
        ("FIELD-base-ref-override", _field_base_ref_override),
        ("FIELD-non-git-silent-skip", _field_non_git_silent),
        ("FIELD-warn-and-hard-error-coexist", _field_warn_and_hard_error),
    ]:
        run_field_case(fname, fn)

    elapsed = time.monotonic() - t0
    if failures:
        for f in failures:
            print(f"FAIL: {f}", file=sys.stderr)
        return 1
    total_neg = len(neg_cases) + len(r5_override_neg_cases)
    print(
        f"OK  check-app-concurrency --self-test: {len(pos_cases)} 正例 + {len(cli_cases)} 参数校验 + "
        f"1 安全缓存回退 + {len(guard_cases)} 防空扫描守卫 + {total_neg} 独立单责反例 + "
        f"{field_cases_count} 字段提醒校验（共 {passed} 项）全部精确通过（{elapsed:.2f}s）！"
    )
    return 0


class TestAppConcurrencySelfTest(unittest.TestCase):
    def test_full_self_test_matrix(self) -> None:
        repo_root = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", ".."))
        self.assertEqual(main(repo_root), 0)


if __name__ == "__main__":
    sys.exit(main())
