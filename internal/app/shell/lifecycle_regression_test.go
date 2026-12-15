package shell

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo"

	chatfilelink "plume/internal/app/chat/filelink"
	deskmedia "plume/internal/app/desktop/media"
	deskwin "plume/internal/app/desktop/windows"
	panelframe "plume/internal/app/panel/frame"
	setstorage "plume/internal/app/settings/storage"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/storage/prefs"
)

func TestRefreshProjectConfigForDedupesInFlightCWD(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()

	sidebarproj.RefreshProjectConfigFor(&h.app.App, &h.app.sidebar.projects, dir)
	if h.app.Workspace.ProjectCfgCWD != dir {
		t.Fatalf("入口应立即登记 projectCfgCWD=%q，实际 %q", dir, h.app.Workspace.ProjectCfgCWD)
	}
	if h.app.Workspace.ProjectCfgLoaded {
		t.Fatal("后台读盘完成前 projectCfgLoaded 应为 false")
	}
	gen := h.app.Workspace.ProjectCfgGen
	// 模拟连续多帧 UI 检查逻辑：因 projectCfgCWD 已等于 dir，不应再次触发刷新。
	for range 10 {
		if dir != "" && h.app.Workspace.ProjectCfgCWD != dir {
			sidebarproj.RefreshProjectConfigFor(&h.app.App, &h.app.sidebar.projects, dir)
		}
	}
	if h.app.Workspace.ProjectCfgGen != gen {
		t.Fatalf("同一目录进行中不应重复派发刷新：gen=%d, want %d", h.app.Workspace.ProjectCfgGen, gen)
	}
	h.applyUntil("加载项目配置", func() bool { return h.app.Workspace.ProjectCfgLoaded })
}

func TestWorkspacePanelSnapshotIsolatesDraftPopouts(t *testing.T) {
	h := newHarness(t)
	h.app.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{} }
	for _, sid := range []string{"existing", ""} {
		h.app.ActivePane().SessionID = sid
		h.app.CommitActiveSession(sid)
		h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid})
		ref, ok := h.app.panelCtrl.Open(panelframe.OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
		if !ok {
			t.Fatalf("无法为会话 %q 打开文件面板", sid)
		}
		deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, ref.ID)
		tabs := h.app.snapshotWorkspacePanelState(sid).PopoutTabs
		if len(tabs) != 1 || tabs[0].ID != ref.ID {
			t.Fatalf("会话 %q 应只采集弹窗 %d，实际 %+v", sid, ref.ID, tabs)
		}
	}
}

func TestCleanupSessionPanelsClosesAllPopoutWindows(t *testing.T) {
	h := newHarness(t)
	fw1, fw2, fw3, fwOther := &fakePopoutWindow{}, &fakePopoutWindow{}, &fakePopoutWindow{}, &fakePopoutWindow{}
	winQueue := []*fakePopoutWindow{fw1, fw2, fw3, fwOther}
	h.app.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow {
		w := winQueue[0]
		winQueue = winQueue[1:]
		return w
	}
	popForSession := func(sid string) {
		h.app.CurrentID = sid
		h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid})
		ref, ok := panelframe.NewTerminalTab(&h.app.App, &h.app.panels.frame)
		if !ok {
			t.Fatalf("创建会话 %q 终端标签失败", sid)
		}
		deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, ref.ID)
	}
	popForSession("s1")
	popForSession("s1")
	popForSession("s1")
	popForSession("s2")

	deskwin.OnSessionArchivedOrDeleted(&h.app.App, &h.app.desktop.windows, "s1", true, false)

	for idx, fw := range []*fakePopoutWindow{fw1, fw2, fw3} {
		if !fw.closed {
			t.Errorf("同会话第 %d 个弹出面板窗口未被关闭", idx+1)
		}
	}
	remaining := deskwin.PopoutPanelWindows(&h.app.desktop.windows)
	if fwOther.closed || len(remaining) != 1 || remaining[0].TabRef.Owner.SessionID != "s2" {
		t.Fatalf("其它会话面板窗口不应受影响：closed=%v remaining=%d", fwOther.closed, len(remaining))
	}
}

func TestDeleteAllArchivedCleansPopoutPanelsAndCancelsRunning(t *testing.T) {
	h := newHarness(t)
	s := seedTestSession(t, h, "待清空已归档", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}}},
	})
	if _, err := h.app.RT.Data.Store.SetArchived(context.Background(), s.ID, true); err != nil {
		t.Fatal(err)
	}
	h.app.sessions.ReloadSessions()
	h.applyUntil("加载归档状态", func() bool {
		return len(h.app.Sessions) == 1 && h.app.Sessions[0].Archived
	})

	var canceled atomic.Bool
	h.app.CurrentID = s.ID
	h.app.Views[s.ID] = &state.SessionView{
		Id:     s.ID,
		Cancel: func() { canceled.Store(true) },
	}
	sw := &fakePopoutWindow{}
	pw1, pw2 := &fakePopoutWindow{}, &fakePopoutWindow{}
	pwQueue := []*fakePopoutWindow{pw1, pw2}
	h.app.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow {
		w := pwQueue[0]
		pwQueue = pwQueue[1:]
		return w
	}
	h.app.SessionWindows[s.ID] = &state.SessionPopoutWindow{SessionID: s.ID, Win: sw}
	h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: s.ID})
	for range 2 {
		ref, ok := panelframe.NewTerminalTab(&h.app.App, &h.app.panels.frame)
		if !ok {
			t.Fatal("创建归档会话弹出终端失败")
		}
		deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, ref.ID)
	}

	setstorage.DeleteAllArchivedSessions(&h.app.App, &h.app.settings.storage)
	h.applyUntil("完成清空已归档会话", func() bool { return len(h.app.Sessions) == 0 })

	if !canceled.Load() {
		t.Error("批量删除已归档会话时应取消运行中的任务")
	}
	if !sw.closed || !pw1.closed || !pw2.closed {
		t.Errorf("应关闭全部关联独立窗口：sw=%v pw1=%v pw2=%v", sw.closed, pw1.closed, pw2.closed)
	}
	if h.app.CurrentID != "" || h.app.Views[s.ID] != nil {
		t.Fatalf("应重置当前会话并清除视图缓存：currentID=%q view=%v", h.app.CurrentID, h.app.Views[s.ID])
	}
}

func TestAppCloseDrainsWritersAndCancelsViews(t *testing.T) {
	dataDir := t.TempDir()
	projDir := t.TempDir()
	a := newApp(dataDir, nil, state.DefaultPreferences(), func(fn func()) { fn() })

	var viewCanceled, updCanceled atomic.Bool
	a.Views["running"] = &state.SessionView{Id: "running", Cancel: func() { viewCanceled.Store(true) }}
	a.Host.Upd.Cancel = func() { updCanceled.Store(true) }

	a.Prefs.WideChat = true
	a.SavePreferences()
	if p, err := project.New(projDir, "demo"); err == nil {
		a.Projects = []project.Project{p}
		sidebarproj.SaveProjects(&a.App)
	}

	// close 必须幂等且等待后台写盘全部落盘返回。
	a.close()
	a.close()

	if !viewCanceled.Load() || !updCanceled.Load() {
		t.Fatalf("close 应取消所有运行中视图与更新任务：view=%v upd=%v", viewCanceled.Load(), updCanceled.Load())
	}
	if _, err := os.Stat(prefs.Path(dataDir)); err != nil {
		t.Fatalf("close 返回前偏好文件应已落盘：%v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "projects.json")); err != nil {
		t.Fatalf("close 返回前项目文件应已落盘：%v", err)
	}
}

func TestAttachmentSizeGuardWorkspaceLinkAndMultiStepQueueReorder(t *testing.T) {
	h := newHarness(t)

	// 1. 超过 10 MiB 的普通文件不得整文件读入内存（零 OOM），仅嗅探头部并按 Bodiless 附件挂接。
	hugePath := filepath.Join(t.TempDir(), "huge.bin")
	f, err := os.Create(hugePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(deskmedia.MaxImageAttachmentBytes + 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	hugeAtt, err := deskmedia.LoadFileAttachment(&h.app.App, hugePath)
	if err != nil {
		t.Fatalf("超过 10 MiB 的普通文件应降级为 Bodiless 附件而非报错：%v", err)
	}
	if !hugeAtt.Bodiless || hugeAtt.IsImage || hugeAtt.TextBody != "" || hugeAtt.SourcePath != filepath.Clean(hugePath) {
		t.Fatalf("超过 10 MiB 的普通文件应零正文挂接为 Bodiless：%+v", hugeAtt)
	}

	// 2. Markdown 链接解析拒绝工作区外 file:// 穿越，且识别 macOS .app 应用包。
	ws := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outside, []byte("x"), 0o600)
	if ref := chatfilelink.ParseWorkspaceFileRef(&h.app.App, &h.app.chat.filelink, ws, "file://"+outside); ref.Ok {
		t.Fatalf("工作区外 file:// 链接不应被识别为可打开工作区文件：%+v", ref)
	}
	if !chatfilelink.IsAppBundlePath("/Applications/Calculator.app") || chatfilelink.IsAppBundlePath("/tmp/docs") {
		t.Fatal("isAppBundlePath 判定异常")
	}

	// 3. selectWorkspaceProject 丢弃运行中草稿前必须先调用 cancel()。
	var draftCanceled atomic.Bool
	h.app.Draft = &state.SessionView{Cancel: func() { draftCanceled.Store(true) }}
	sidebarproj.SelectWorkspaceProject(&h.app.App, &h.app.sidebar.projects, "")
	if !draftCanceled.Load() {
		t.Fatal("selectWorkspaceProject 丢弃运行中草稿前应调用 cancel()")
	}

	// 4. 多步队列拖拽（[A, B, C] 移动 A delta=+2）在内存与 SQLite 中均应变为 [B, C, A]。
	s := seedTestSession(t, h, "队列拖拽", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}},
	})
	view := &state.SessionView{Id: s.ID}
	h.app.Views[s.ID] = view
	h.app.turns.EnqueueToView(view, "A", nil)
	h.app.turns.EnqueueToView(view, "B", nil)
	h.app.turns.EnqueueToView(view, "C", nil)
	firstID := view.Queue[0].ID
	h.app.turns.MoveQueueItem(view, firstID, 2)
	if len(view.Queue) != 3 || view.Queue[0].Text != "B" || view.Queue[1].Text != "C" || view.Queue[2].Text != "A" {
		t.Fatalf("内存多步拖拽顺序错误：%+v", view.Queue)
	}
	// 关闭队列写盘器确保串行队列全部落盘后核对 SQLite 顺序。
	h.app.RT.FlushDB()
	dbItems, err := h.app.RT.Data.Store.ListQueue(context.Background(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(dbItems) != 3 || dbItems[0].Text != "B" || dbItems[1].Text != "C" || dbItems[2].Text != "A" {
		t.Fatalf("SQLite 多步拖拽顺序与内存不一致：%+v", dbItems)
	}
}
