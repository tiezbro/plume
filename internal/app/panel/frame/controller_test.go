// controller_test.go 覆盖 Controller 全部 10 个核心生命周期方法与单一写 Owner 拖拽落盘不变量（零 time.Sleep）。
package frame

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	mygoterm "github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	panelterminal "plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	storageprefs "plume/internal/infra/storage/prefs"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// attachPrefsSaveCounter 通过不可建目录的常规文件路径触发真实 PrefsWriter.onError 回调，
// 在不改生产代码的前提下精确统计 a.SavePreferences() 的落盘提交次数（调用返回函数时同步排空队列）。
func attachPrefsSaveCounter(t *testing.T, a *state.App) func() int {
	t.Helper()
	blocker := filepath.Join(t.TempDir(), "prefs-save-probe")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var count atomic.Int64
	if a.RT == nil {
		a.RT = &state.Runtime{}
	}
	if a.RT.Data == nil {
		a.RT.Data = &state.DataHub{}
	}
	newWriter := func() *storageprefs.Writer {
		return storageprefs.NewWriter(blocker, func(error) { count.Add(1) })
	}
	a.RT.Data.PrefsWriter = newWriter()
	t.Cleanup(func() {
		if a.RT != nil && a.RT.Data != nil && a.RT.Data.PrefsWriter != nil {
			a.RT.Data.PrefsWriter.Close()
		}
	})
	return func() int {
		a.RT.Data.PrefsWriter.Close()
		a.RT.Data.PrefsWriter = newWriter()
		return int(count.Load())
	}
}

type spyLeaf struct {
	restored    []statewf.PanelTabRef
	restoredMap map[int]json.RawMessage
	visibleLog  []visibleCall
	disposed    []int
	failWhen    func(ref statewf.PanelTabRef, blob json.RawMessage) error
	snapTitle   map[int]string
}

type visibleCall struct {
	tabID   int
	visible bool
}

func newSpyLeaf() *spyLeaf {
	return &spyLeaf{
		restoredMap: map[int]json.RawMessage{},
		snapTitle:   map[int]string{},
	}
}

func (l *spyLeaf) Restore(ref statewf.PanelTabRef, _ int, blob json.RawMessage) error {
	if l.failWhen != nil {
		if err := l.failWhen(ref, blob); err != nil {
			return err
		}
	}
	l.restored = append(l.restored, ref)
	l.restoredMap[ref.ID] = append(json.RawMessage(nil), blob...)
	return nil
}

func (l *spyLeaf) Snapshot(tabID int) (statewf.PanelLeafSnapshot, bool) {
	blob, ok := l.restoredMap[tabID]
	if !ok {
		return statewf.PanelLeafSnapshot{}, false
	}
	return statewf.PanelLeafSnapshot{
		Title:          l.snapTitle[tabID],
		RestoreVersion: statewf.PanelRestoreVersionV1,
		RestoreBlob:    blob,
	}, true
}

func (l *spyLeaf) SetVisible(tabID int, visible bool) {
	l.visibleLog = append(l.visibleLog, visibleCall{tabID: tabID, visible: visible})
}

func (l *spyLeaf) Dispose(tabID int) {
	l.disposed = append(l.disposed, tabID)
	delete(l.restoredMap, tabID)
}

func (l *spyLeaf) lastVisibleFor(tabID int) (bool, bool) {
	for i := len(l.visibleLog) - 1; i >= 0; i-- {
		if l.visibleLog[i].tabID == tabID {
			return l.visibleLog[i].visible, true
		}
	}
	return false, false
}

func (l *spyLeaf) disposeCount(tabID int) int {
	n := 0
	for _, id := range l.disposed {
		if id == tabID {
			n++
		}
	}
	return n
}

func TestControllerActivateScopeRestoreVisibilityAndLegacyMigration(t *testing.T) {
	dir := t.TempDir()
	existingFile := filepath.Join(dir, "exists.md")
	if err := os.WriteFile(existingFile, []byte("# ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingFile := filepath.Join(dir, "missing.md")

	validBlob, _ := json.Marshal(struct {
		FilePath string `json:"filePath"`
	}{FilePath: existingFile})
	missingBlob, _ := json.Marshal(struct {
		FilePath string `json:"filePath"`
	}{FilePath: missingFile})

	syncGeomCalls := 0
	a := &state.App{
		DataDir: dir,
		Prefs: state.Preferences{
			PanelSessions: map[string]state.SavedPanelState{
				"sess-1": {
					Open:      true,
					Width:     440,
					ActiveKey: "preview:" + existingFile,
					Tabs: []state.SavedPanelTab{
						{Kind: "skin-studio", Key: "skin-studio"}, // 已废弃：必须跳过
						{Kind: string(state.PanelPreview), Key: "preview:" + missingFile, RestoreVersion: 1, RestoreBlob: missingBlob}, // 缺文件：Restore 失败跳过不留坏标签
						{Kind: string(state.PanelFiles), Key: string(state.PanelFiles), RestoreVersion: 1},
						{Kind: string(state.PanelPreview), Key: "preview:" + existingFile, RestoreVersion: 1, RestoreBlob: validBlob},
						{Kind: "side-chat", Key: "side-chat"}, // 旧短名：未直接注册时归一化并进入延迟队列
					},
				},
				"sess-2": {
					Open:      false,
					ActiveKey: string(state.PanelFiles),
					Tabs: []state.SavedPanelTab{
						{Kind: string(state.PanelFiles), Key: string(state.PanelFiles), RestoreVersion: 1},
					},
				},
			},
		},
	}
	h := &Host{
		SyncStageGeometry: func() { syncGeomCalls++ },
	}
	ctrl := NewController(a, h)

	filesSpy := newSpyLeaf()
	prevSpy := newSpyLeaf()
	prevSpy.failWhen = func(_ statewf.PanelTabRef, blob json.RawMessage) error {
		if extractPreviewBlobPath(blob) == missingFile {
			return errors.New("file missing")
		}
		return nil
	}
	ctrl.RegisterLeaf(state.PanelFiles, filesSpy)
	ctrl.RegisterLeaf(state.PanelPreview, prevSpy)

	// 1. 激活 sess-1：跳过 skin-studio 与缺文件预览，精确命中 ActiveKey，非激活标签置隐藏、激活标签置可见，旧插件进延迟队列。
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-1"})
	if syncGeomCalls != 1 {
		t.Fatalf("ActivateScope 应调用 SyncStageGeometry，got=%d", syncGeomCalls)
	}
	snap1 := ctrl.LayoutSnapshot("sess-1")
	if !snap1.Open || snap1.Width != 440 || len(snap1.Tabs) != 2 {
		t.Fatalf("sess-1 恢复快照异常：%+v", snap1)
	}
	if snap1.ActiveKey != "preview:"+existingFile {
		t.Fatalf("ActiveKey 应精确匹配有效预览标签，got=%q", snap1.ActiveKey)
	}
	if snap1.DeferredCount != 1 {
		t.Fatalf("未加载插件 side-chat 归一化后应进入延迟队列，got=%d", snap1.DeferredCount)
	}
	filesID, prevID := snap1.Tabs[0].ID, snap1.Tabs[1].ID
	if v, ok := filesSpy.lastVisibleFor(filesID); !ok || v {
		t.Fatalf("非激活 files 标签应收到 SetVisible(false)：v=%v ok=%v", v, ok)
	}
	if v, ok := prevSpy.lastVisibleFor(prevID); !ok || !v {
		t.Fatalf("激活 preview 标签应收到 SetVisible(true)：v=%v ok=%v", v, ok)
	}

	// 2. 切换到关闭态 sess-2：旧激活标签收到 SetVisible(false)，新作用域虽恢复标签但保持隐藏。
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-2"})
	if v, ok := prevSpy.lastVisibleFor(prevID); !ok || v {
		t.Fatalf("切离 sess-1 后原激活预览标签应收到 SetVisible(false)：v=%v ok=%v", v, ok)
	}
	snap2 := ctrl.LayoutSnapshot("sess-2")
	if snap2.Open || len(snap2.Tabs) != 1 {
		t.Fatalf("sess-2 应恢复 1 个关闭态标签：%+v", snap2)
	}
	if v, ok := filesSpy.lastVisibleFor(snap2.Tabs[0].ID); !ok || v {
		t.Fatalf("关闭态 sess-2 标签应保持 SetVisible(false)：v=%v ok=%v", v, ok)
	}

	// 3. 切回已水合的 sess-1：直接复用原活标签（不重复 Restore/Dispose），并恢复激活标签可见。
	restoredBefore := len(prevSpy.restored)
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-1"})
	if len(prevSpy.restored) != restoredBefore || len(prevSpy.disposed) != 0 {
		t.Fatalf("切回已水合作用域不应重复 Restore 或 Dispose：restored=%d->%d disposed=%v", restoredBefore, len(prevSpy.restored), prevSpy.disposed)
	}
	if v, ok := prevSpy.lastVisibleFor(prevID); !ok || !v {
		t.Fatalf("切回 sess-1 后激活预览标签应恢复 SetVisible(true)")
	}
}

func TestControllerAdoptDraftPreservesIDsAndMigratesPopout(t *testing.T) {
	var adoptedOld, adoptedNew string
	var updatedOwners []statewf.PanelOwnerKey
	a := &state.App{
		DataDir: t.TempDir(),
		Prefs: state.Preferences{
			PanelSessions: map[string]state.SavedPanelState{
				"": {Open: true, Width: 390},
			},
		},
	}
	h := &Host{
		OnPopoutSessionAdopted: func(oldSID, newSID string) {
			adoptedOld, adoptedNew = oldSID, newSID
		},
		UpdateExtraLeafOwner: func(_ state.PanelTabKind, _ int, owner statewf.PanelOwnerKey) {
			updatedOwners = append(updatedOwners, owner)
		},
	}
	ctrl := NewController(a, h)
	saveCalls := attachPrefsSaveCounter(t, a)

	customKind := state.PanelTabKind("custom-leaf")
	customSpy := newSpyLeaf()
	ctrl.RegisterLeaf(customKind, customSpy)

	dockedRef, ok := ctrl.Open(OpenRequest{Kind: customKind, OpenPanel: true})
	if !ok {
		t.Fatal("打开草稿停靠标签失败")
	}
	popSourceRef, ok := ctrl.Open(OpenRequest{Kind: state.PanelTerminal, Multiple: true, OpenPanel: true, SkipRestore: true})
	if !ok {
		t.Fatal("打开草稿待弹出标签失败")
	}
	popRef, ok := ctrl.Detach(popSourceRef.ID, "pop-draft-1")
	if !ok {
		t.Fatal("弹出草稿标签失败")
	}

	saveBefore := saveCalls()
	ctrl.AdoptDraft("sess-formal")

	if ctrl.CurrentScope().SessionID != "sess-formal" {
		t.Fatalf("AdoptDraft 后 activeScope 应切为 sess-formal，got=%+v", ctrl.CurrentScope())
	}
	if adoptedOld != "" || adoptedNew != "sess-formal" {
		t.Fatalf("应触发 OnPopoutSessionAdopted(\"\", \"sess-formal\")，got=(%q,%q)", adoptedOld, adoptedNew)
	}
	if customSpy.disposeCount(dockedRef.ID) != 0 {
		t.Fatalf("草稿转正不得 Dispose 活标签，disposed=%v", customSpy.disposed)
	}
	snap := ctrl.LayoutSnapshot("sess-formal")
	if len(snap.Tabs) != 1 || snap.Tabs[0].ID != dockedRef.ID || snap.Tabs[0].Key != dockedRef.Key || snap.Tabs[0].Owner.SessionID != "sess-formal" {
		t.Fatalf("停靠标签应原地保留 ID/Key 并过户 Owner：got=%+v wantID=%d", snap.Tabs, dockedRef.ID)
	}
	if len(snap.Detached) != 1 || snap.Detached[0].ID != popRef.ID || snap.Detached[0].Owner.SessionID != "sess-formal" {
		t.Fatalf("弹出草稿标签应同步过户到 sess-formal：got=%+v", snap.Detached)
	}
	if len(updatedOwners) == 0 || updatedOwners[len(updatedOwners)-1].SessionID != "sess-formal" {
		t.Fatalf("应通知叶子更新 Owner，got=%+v", updatedOwners)
	}
	if _, stillDraft := a.Prefs.PanelSessions[""]; stillDraft {
		t.Fatal("AdoptDraft 后应删除 prefs.PanelSessions[\"\"] 槽位")
	}
	if _, savedFormal := a.Prefs.PanelSessions["sess-formal"]; !savedFormal {
		t.Fatal("AdoptDraft 后应落盘 prefs.PanelSessions[\"sess-formal\"]")
	}
	if got := saveCalls() - saveBefore; got != 1 {
		t.Fatalf("AdoptDraft 应仅落盘 1 次，got=%d", got)
	}
}

func TestControllerOpenSelectCloseGuardsAndMultiInstance(t *testing.T) {
	guardActive := false
	guardTabID := 0
	var closedPopoutID int

	dataDir := t.TempDir()
	termDir := t.TempDir()
	uiQueue := make(chan func(), 64)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dataDir,
		Dispatch: func(fn func()) { uiQueue <- fn },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	a := &state.App{DataDir: dataDir, RT: rt, CurrentID: "sess-ops"}
	termHost := &panelterminal.Host{
		NewTerminal: func(opts mygoterm.Options) (*mygoterm.Terminal, error) {
			opts.Command = []string{"/bin/sh", "-c", "printf '\\033]0;node — ~/repo\\007'; exec sleep 30"}
			opts.Dir = termDir
			opts.ShellIntegration = false
			return mygoterm.New(opts)
		},
	}
	h := &Host{
		Terminal: termHost,
		PluginSlotsHost: PluginSlotsHost{
			HasPluginPanelKind: func(kind string) bool { return kind == "ext:demo:notes" },
			PluginPanelSpecs: func(locales.Messages) []stateplugins.PluginPanelSpec {
				return []stateplugins.PluginPanelSpec{{Kind: "ext:demo:notes", Title: "Notes", Multiple: false}}
			},
			InterceptClosePanelTab: func(tabID int, _ string, _ func()) bool {
				if !guardActive {
					return false
				}
				guardTabID = tabID
				return true
			},
		},
		ClosePopoutWindowByTabID: func(tabID int, _ bool) { closedPopoutID = tabID },
	}
	ctrl := NewController(a, h)
	filesSpy := newSpyLeaf()
	termSpy := newSpyLeaf()
	ctrl.RegisterLeaf(state.PanelFiles, filesSpy)
	ctrl.RegisterLeaf(state.PanelTerminal, termSpy)

	// 1. 打开开始页后再打开单实例文件面板：原地替换开始页；重复打开单实例复用同 ID。
	startRef, _ := ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true})
	filesRef, ok := ctrl.Open(OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
	if !ok || filesRef.ID == startRef.ID {
		t.Fatalf("打开单实例 files 应分配新 ID 替换开始页：start=%+v files=%+v", startRef, filesRef)
	}
	if snap := ctrl.LayoutSnapshot("sess-ops"); len(snap.Tabs) != 1 || snap.Tabs[0].ID != filesRef.ID {
		t.Fatalf("打开具体面板应原地替换唯一开始页，got=%+v", snap.Tabs)
	}
	// 再开一个开始页并切回已存在的单实例 files，应自动丢弃激活开始页并复用 filesRef。
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true})
	filesAgain, ok := ctrl.Open(OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
	if !ok || filesAgain.ID != filesRef.ID {
		t.Fatalf("单实例 files 应复用原 ID=%d，got=%+v", filesRef.ID, filesAgain)
	}
	if snap := ctrl.LayoutSnapshot("sess-ops"); len(snap.Tabs) != 1 {
		t.Fatalf("复用单实例时应丢弃当前激活开始页，tabs=%+v", snap.Tabs)
	}

	// 2. 多实例终端分配唯一递增 Key（terminal:1, terminal:2），Select 严格切换显隐。
	t1, _ := ctrl.Open(OpenRequest{Kind: state.PanelTerminal, OpenPanel: true})
	t2, _ := ctrl.Open(OpenRequest{Kind: state.PanelTerminal, OpenPanel: true})
	if t1.Key != "terminal:1" || t2.Key != "terminal:2" || t1.ID == t2.ID {
		t.Fatalf("多实例终端应分配唯一 Key 与 ID：t1=%+v t2=%+v", t1, t2)
	}
	if !ctrl.Select(filesRef.ID) {
		t.Fatal("Select(filesRef.ID) 应返回 true")
	}
	if v, _ := termSpy.lastVisibleFor(t2.ID); v {
		t.Fatal("Select 切走后旧终端标签应收到 SetVisible(false)")
	}
	if v, _ := filesSpy.lastVisibleFor(filesRef.ID); !v {
		t.Fatal("Select 切入后 files 标签应收到 SetVisible(true)")
	}

	// 3. Close(force=false) 拦截运行中终端与插件关闭守卫；Close(force=true) 强制释放。
	panelterminal.StartTab(a, termHost, t1, termDir)
	t.Cleanup(func() { panelterminal.StopTab(a, termHost, t1.ID) })
	deadline := time.After(5 * time.Second)
	for !panelterminal.NeedsCloseConfirm(a, termHost, t1.ID) {
		select {
		case fn := <-uiQueue:
			fn()
		case <-deadline:
			t.Fatalf("等待终端 t1 PTY 上报前台进程标题超时，title=%q", panelterminal.TabTooltip(termHost, t1.ID))
		}
	}
	if ctrl.Close(t1.ID, false) {
		t.Fatal("运行中终端 force=false 时应被拦截返回 false")
	}
	if a.MainWindow().Confirms.TerminalClose == nil || a.MainWindow().Confirms.TerminalClose.TabID != t1.ID {
		t.Fatalf("应写入 MainWindow.Confirms.TerminalClose(TabID=%d)，got=%+v", t1.ID, a.MainWindow().Confirms.TerminalClose)
	}
	if !ctrl.Close(t1.ID, true) || termSpy.disposeCount(t1.ID) != 1 {
		t.Fatalf("force=true 应关闭并 Dispose 终端 t1：disposed=%v", termSpy.disposed)
	}
	panelterminal.StopTab(a, termHost, t1.ID)

	plugRef, ok := ctrl.Open(OpenRequest{Kind: "ext:demo:notes", OpenPanel: true})
	if !ok {
		t.Fatal("打开插件标签失败")
	}
	guardActive = true
	if ctrl.Close(plugRef.ID, false) || guardTabID != plugRef.ID {
		t.Fatalf("插件关闭守卫生效时 Close(force=false) 应拦截：guardTabID=%d", guardTabID)
	}
	if !ctrl.Close(plugRef.ID, true) {
		t.Fatal("Close(force=true) 应绕过守卫强制关闭插件标签")
	}

	// 4. 关闭已弹出标签应清理资源并调用 ClosePopoutWindowByTabID(id, false)。
	popRef, ok := ctrl.Detach(t2.ID, "pop-term")
	if !ok {
		t.Fatal("弹出 t2 失败")
	}
	if !ctrl.Close(popRef.ID, true) || closedPopoutID != popRef.ID || ctrl.HasPopoutTab(popRef.ID) {
		t.Fatalf("关闭弹出标签应回调 ClosePopoutWindowByTabID 并注销登记：closed=%d still=%v", closedPopoutID, ctrl.HasPopoutTab(popRef.ID))
	}
}

func TestControllerDetachDockMountSeqAndCrossScopeDraftPause(t *testing.T) {
	type mountEvent struct {
		tabID    int
		windowID string
		popout   bool
		seq      uint64
	}
	var mountEvents []mountEvent
	var ctrl *Controller

	a := &state.App{DataDir: t.TempDir(), CurrentID: ""}
	h := &Host{
		PluginSlotsHost: PluginSlotsHost{
			HasPluginPanelKind: func(kind string) bool { return kind == "ext:demo.plug:canvas" },
			PluginPanelSpecs: func(locales.Messages) []stateplugins.PluginPanelSpec {
				return []stateplugins.PluginPanelSpec{{Kind: "ext:demo.plug:canvas", Title: "Canvas", Multiple: false}}
			},
		},
		OnPanelTabMountSeq: func(tabID int, _, windowID string, popout bool, mountSeq uint64) {
			// Blocker 4 不变量：回调触发时内部表必须已提交完成，外部查询 TabMountSeq/TabByID/HasPopoutTab/ResolveWebViewTarget 完全一致。
			if gotSeq := ctrl.TabMountSeq(tabID); gotSeq != mountSeq {
				t.Errorf("OnPanelTabMountSeq 回调内 TabMountSeq(%d)=%d，期望 %d", tabID, gotSeq, mountSeq)
			}
			if _, ok := ctrl.TabByID(tabID); !ok {
				t.Errorf("OnPanelTabMountSeq 回调内 TabByID(%d) 应为 true", tabID)
			}
			if gotPop := ctrl.HasPopoutTab(tabID); gotPop != popout {
				t.Errorf("OnPanelTabMountSeq 回调内 HasPopoutTab(%d)=%v，期望 %v", tabID, gotPop, popout)
			}
			if gotPop, gotWin, _, _ := ctrl.ResolveWebViewTarget(tabID, nil); gotPop != popout || gotWin != windowID {
				t.Errorf("OnPanelTabMountSeq 回调内 ResolveWebViewTarget=(%v,%q)，期望 (%v,%q)", gotPop, gotWin, popout, windowID)
			}
			mountEvents = append(mountEvents, mountEvent{tabID: tabID, windowID: windowID, popout: popout, seq: mountSeq})
		},
	}
	ctrl = NewController(a, h)
	filesSpy := newSpyLeaf()
	prevSpy := newSpyLeaf()
	ctrl.RegisterLeaf(state.PanelFiles, filesSpy)
	ctrl.RegisterLeaf(state.PanelPreview, prevSpy)

	// 1. PanelStart 严禁弹出。
	startRef, _ := ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true})
	if _, ok := ctrl.Detach(startRef.ID, "pop-start"); ok {
		t.Fatal("PanelStart 不允许 Detach")
	}

	// 2. 内建叶子（PanelPreview）跨窗 Detach/Dock：保留 ID/Key、零 Dispose、且不向契约插件事件总线推送内建 MountSeq。
	draftPrev, ok := ctrl.Open(OpenRequest{Kind: state.PanelPreview, Key: "preview:/demo.mp4", OpenPanel: true})
	if !ok {
		t.Fatal("打开草稿预览失败")
	}
	popRef, ok := ctrl.Detach(draftPrev.ID, "pop-win-1")
	if !ok || popRef.ID != draftPrev.ID || popRef.Key != draftPrev.Key {
		t.Fatalf("Detach 应保留原 ID/Key：want=%+v got=%+v", draftPrev, popRef)
	}
	if prevSpy.disposeCount(draftPrev.ID) != 0 {
		t.Fatal("Detach 不得 Dispose 活标签")
	}
	if ctrl.TabMountSeq(draftPrev.ID) != 0 || len(mountEvents) != 0 {
		t.Fatalf("内建面板不应递增契约 MountSeq 或推送 OnPanelTabMountSeq：seq=%d events=%+v", ctrl.TabMountSeq(draftPrev.ID), mountEvents)
	}

	// 3. 主窗切至正式会话 sess-formal，再把草稿弹出页 Dock 回草稿槽位：
	// 必须停靠进隐藏草稿槽位并调用 SetVisible(false) 暂停媒体，不打扰正式会话。
	a.CurrentID = "sess-formal"
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-formal"})
	dockedDraft, ok := ctrl.Dock(popRef.ID, statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: ""})
	if !ok || dockedDraft.ID != draftPrev.ID || prevSpy.disposeCount(draftPrev.ID) != 0 {
		t.Fatalf("Dock 应原地收回且不 Dispose：got=%+v disposed=%v", dockedDraft, prevSpy.disposed)
	}
	if v, ok := prevSpy.lastVisibleFor(draftPrev.ID); !ok || v {
		t.Fatalf("草稿弹出页收回非激活草稿槽位时必须 SetVisible(false) 暂停媒体：v=%v ok=%v", v, ok)
	}
	if snapFormal := ctrl.LayoutSnapshot("sess-formal"); len(snapFormal.Tabs) != 0 {
		t.Fatalf("草稿弹出页收回不应污染当前正式会话：%+v", snapFormal.Tabs)
	}

	// 4. 契约插件面板 Open -> Detach -> Dock：MountSeq 严格单调递增且每次回调状态已提交。
	plugRef, ok := ctrl.Open(OpenRequest{Kind: "ext:demo.plug:canvas", OpenPanel: true})
	if !ok {
		t.Fatal("打开契约插件面板失败")
	}
	seq0 := ctrl.TabMountSeq(plugRef.ID)
	popPlug, ok := ctrl.Detach(plugRef.ID, "pop-canvas-1")
	if !ok || popPlug.ID != plugRef.ID || popPlug.Key != plugRef.Key {
		t.Fatalf("契约插件 Detach 应保留 ID/Key：want=%+v got=%+v", plugRef, popPlug)
	}
	seq1 := ctrl.TabMountSeq(plugRef.ID)
	dockPlug, ok := ctrl.Dock(popPlug.ID, statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-formal"})
	if !ok || dockPlug.ID != plugRef.ID || dockPlug.Key != plugRef.Key {
		t.Fatalf("契约插件 Dock 应保留 ID/Key：want=%+v got=%+v", plugRef, dockPlug)
	}
	seq2 := ctrl.TabMountSeq(plugRef.ID)
	if !(0 < seq0 && seq0 < seq1 && seq1 < seq2) || len(mountEvents) != 3 {
		t.Fatalf("契约插件 Open/Detach/Dock 应严格递增 MountSeq 并触发 3 次一致回调：seqs=(%d,%d,%d) events=%+v", seq0, seq1, seq2, mountEvents)
	}
	_ = ctrl.Close(plugRef.ID, true)

	// 5. 正式会话同类型单实例 Dock 去重：目标布局已有同种 files 标签时释放冲突旧实例并原地替换。
	f1, _ := ctrl.Open(OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
	popF1, ok := ctrl.Detach(f1.ID, "pop-files")
	if !ok {
		t.Fatal("弹出 f1 失败")
	}
	f2, _ := ctrl.Open(OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
	if f2.ID == f1.ID {
		t.Fatal("弹出 f1 后再打开 files 应创建新实例 f2")
	}
	dockedF1, ok := ctrl.Dock(popF1.ID, statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-formal"})
	if !ok || dockedF1.ID != f1.ID {
		t.Fatalf("Dock 应保留弹出实例 f1：got=%+v", dockedF1)
	}
	if filesSpy.disposeCount(f2.ID) != 1 || filesSpy.disposeCount(f1.ID) != 0 {
		t.Fatalf("Dock 单实例冲突应释放旧停靠实例 f2 并保留 f1：disposed=%v", filesSpy.disposed)
	}
	if snap := ctrl.LayoutSnapshot("sess-formal"); len(snap.Tabs) != 1 || snap.Tabs[0].ID != f1.ID {
		t.Fatalf("Dock 去重后目标会话应仅保留 f1：%+v", snap.Tabs)
	}
}

func TestControllerDeleteSessionAndReconcileCatalogAndSnapshotIsolation(t *testing.T) {
	pluginEnabled := false
	var closedPopouts []int
	var cleanedPlugins []int
	syncGeomCalls := 0
	var mountSeqs []uint64

	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "sess-cat",
		Prefs: state.Preferences{
			PanelSessions: map[string]state.SavedPanelState{
				"sess-cat": {
					Open:      true,
					Width:     480,
					ActiveKey: "ext:demo.plug:board",
					Tabs: []state.SavedPanelTab{
						{Kind: "ext:demo.plug:board", Key: "ext:demo.plug:board", Title: "Board"},
					},
				},
			},
		},
	}
	h := &Host{
		PluginSlotsHost: PluginSlotsHost{
			HasPluginPanelKind: func(kind string) bool { return pluginEnabled && kind == "ext:demo.plug:board" },
			PluginPanelSpecs: func(locales.Messages) []stateplugins.PluginPanelSpec {
				if !pluginEnabled {
					return nil
				}
				return []stateplugins.PluginPanelSpec{{
					Kind:  "ext:demo.plug:board",
					Title: "Board",
					Icon:  icons.Layers,
				}}
			},
			CleanupPanelTab: func(tabID int, _ string) {
				cleanedPlugins = append(cleanedPlugins, tabID)
			},
		},
		ClosePopoutWindowByTabID: func(tabID int, _ bool) { closedPopouts = append(closedPopouts, tabID) },
		SyncStageGeometry:        func() { syncGeomCalls++ },
		OnPanelTabMountSeq: func(_ int, _, _ string, _ bool, seq uint64) {
			mountSeqs = append(mountSeqs, seq)
		},
	}
	ctrl := NewController(a, h)
	saveCalls := attachPrefsSaveCounter(t, a)
	filesSpy := newSpyLeaf()
	ctrl.RegisterLeaf(state.PanelFiles, filesSpy)

	// 1. 插件未就绪时 ActivateScope：进入 DeferredTabs。
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-cat"})
	snapDeferred := ctrl.LayoutSnapshot("sess-cat")
	if snapDeferred.Open || len(snapDeferred.Tabs) != 0 || snapDeferred.DeferredCount != 1 {
		t.Fatalf("插件未就绪时应进入延迟队列：%+v", snapDeferred)
	}

	// 2. 插件上线后 ReconcileCatalog：延迟水合恢复原 Key、分配新 ID、递增 MountSeq、恢复 Open 与 ActiveKey 并触发 SyncStageGeometry。
	pluginEnabled = true
	syncBefore := syncGeomCalls
	if !ctrl.ReconcileCatalog() {
		t.Fatal("插件就绪后 ReconcileCatalog 应返回 changed=true")
	}
	snapLive := ctrl.LayoutSnapshot("sess-cat")
	if !snapLive.Open || snapLive.DeferredCount != 0 || len(snapLive.Tabs) != 1 ||
		snapLive.Tabs[0].Key != "ext:demo.plug:board" || snapLive.ActiveKey != "ext:demo.plug:board" {
		t.Fatalf("延迟水合后状态异常：%+v", snapLive)
	}
	if len(mountSeqs) == 0 || mountSeqs[len(mountSeqs)-1] == 0 || syncGeomCalls <= syncBefore {
		t.Fatalf("延迟水合应递增 MountSeq 并触发 SyncStageGeometry：seqs=%v sync=%d->%d", mountSeqs, syncBefore, syncGeomCalls)
	}

	// 3. LayoutSnapshot 不可变性：篡改返回切片绝不影响 Controller 内部布局。
	snapLive.Tabs[0].Key = "mutated-key"
	snapCheck := ctrl.LayoutSnapshot("sess-cat")
	if snapCheck.Tabs[0].Key != "ext:demo.plug:board" {
		t.Fatalf("LayoutSnapshot 应返回独立副本，内部已被篡改：%q", snapCheck.Tabs[0].Key)
	}

	// 4. 热停用插件：ReconcileCatalog 清理插件标签并触发 CleanupPanelTab。
	pluginTabID := snapCheck.Tabs[0].ID
	pluginEnabled = false
	if !ctrl.ReconcileCatalog() {
		t.Fatal("插件热停用后 ReconcileCatalog 应返回 changed=true")
	}
	if len(cleanedPlugins) != 1 || cleanedPlugins[0] != pluginTabID || ctrl.IsPanelOpen() {
		t.Fatalf("热停用应清理插件标签并收起空面板：cleaned=%v open=%v", cleanedPlugins, ctrl.IsPanelOpen())
	}

	// 5. DeleteSession：清理目标会话全部停靠 + 弹出标签、回调 ClosePopoutWindowByTabID、删除偏好并单次落盘。
	dockedFile, _ := ctrl.Open(OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
	tPopSrc, _ := ctrl.Open(OpenRequest{Kind: state.PanelTerminal, OpenPanel: true, SkipRestore: true})
	tPop, ok := ctrl.Detach(tPopSrc.ID, "pop-del")
	if !ok {
		t.Fatal("弹出待删除会话终端失败")
	}
	SetPanelMaximized(a, h, true)
	saveBefore := saveCalls()

	ctrl.DeleteSession("sess-cat")
	if filesSpy.disposeCount(dockedFile.ID) != 1 {
		t.Fatalf("DeleteSession 应释放停靠文件标签，disposed=%v", filesSpy.disposed)
	}
	if len(closedPopouts) != 1 || closedPopouts[0] != tPop.ID || ctrl.HasPopoutTab(tPop.ID) {
		t.Fatalf("DeleteSession 应关闭并清理弹出窗：closed=%v still=%v", closedPopouts, ctrl.HasPopoutTab(tPop.ID))
	}
	if ctrl.IsPanelOpen() || ctrl.IsMaximized() {
		t.Fatalf("删除激活会话后应重置打开与最大化态：open=%v max=%v", ctrl.IsPanelOpen(), ctrl.IsMaximized())
	}
	if _, exists := a.Prefs.PanelSessions["sess-cat"]; exists {
		t.Fatal("DeleteSession 后应移除 prefs.PanelSessions[sid]")
	}
	if got := saveCalls() - saveBefore; got != 1 {
		t.Fatalf("DeleteSession 应仅落盘 1 次，got=%d", got)
	}
}

func TestControllerResizerDragZeroDiskWritesSingleCommitAndReset(t *testing.T) {
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "sess-drag",
		Prefs: state.Preferences{
			PanelWidth: 420,
			PanelSessions: map[string]state.SavedPanelState{
				"sess-drag": {
					Open:  true,
					Width: 420,
					Tabs:  []state.SavedPanelTab{{Kind: string(state.PanelFiles), Key: string(state.PanelFiles)}},
				},
			},
		},
	}
	h := &Host{}
	ctrl := NewController(a, h)
	ctrl.RegisterLeaf(state.PanelFiles, newSpyLeaf())

	saveCalls := attachPrefsSaveCounter(t, a)
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-drag"})

	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	pal.Reduced = true
	widthSig := ui.NewSignal(float32(420))
	activeSig := ui.NewSignal(false)
	var resizerEl ui.Element

	tt := ui.NewTesterWith(func() {
		theme.Bind(ui.NewSignal(pal))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Grow(1), s.Height(s.Fill))
			BuildPanel(a, h, 420, 1, 0, false, false, 0)
		})
		resizerEl = BuildPanelResizer(a, h, 1100, 0, 420, kit.PanelMinWidth, 720, 1, 0, 0, widthSig, activeSig)
	}, 1100, 640, ui.TesterOptions{ReduceMotion: true})
	defer tt.Close()
	tt.Frame()

	rb := resizerEl.Bounds()
	if rb.W <= 0 || rb.H <= 0 {
		t.Fatalf("resizer 应完成布局，got=%+v", rb)
	}
	start := ui.Point{X: rb.X + rb.W/2, Y: rb.Y + rb.H/2}
	tt.MoveTo(start)
	tt.Press(start, 0)
	tt.Frame()
	if !ctrl.IsDraggingResizer() {
		t.Fatal("按下分隔条应进入拖拽态")
	}

	// 1. 连续 20 步拖拽：内存宽度实时变化，但落盘计数必须严格为 0。
	for i := 1; i <= 20; i++ {
		pt := ui.Point{X: start.X - float32(i*6), Y: start.Y}
		tt.MoveTo(pt)
		tt.Frame()
		if got := saveCalls(); got != 0 {
			t.Fatalf("第 %d 步拖拽期间严禁写盘，实际 saveCalls=%d", i, got)
		}
	}
	dragW := ctrl.LayoutSnapshot("sess-drag").Width
	if dragW <= 420 {
		t.Fatalf("拖拽拉宽后内存宽度应增大，got=%v", dragW)
	}

	// 2. 松手提交：恰好落盘 1 次，且偏好中记录最终宽度。
	tt.Release(ui.Point{X: start.X - 120, Y: start.Y})
	tt.Frame()
	if got := saveCalls(); got != 1 {
		t.Fatalf("松手提交应恰好落盘 1 次，实际 saveCalls=%d", got)
	}
	if savedW := a.Prefs.PanelSessions["sess-drag"].Width; savedW != dragW {
		t.Fatalf("松手落盘宽度应匹配内存态：want=%v got=%v", dragW, savedW)
	}

	// 3. 双击重置：再恰好落盘 1 次，宽度归零回默认档位。
	rb2 := resizerEl.Bounds()
	mid := ui.Point{X: rb2.X + rb2.W/2, Y: rb2.Y + rb2.H/2}
	tt.MoveTo(mid)
	tt.ClickCount(mid, 2)
	tt.Frame()
	if got := saveCalls(); got != 2 {
		t.Fatalf("双击重置应再恰好落盘 1 次（总计 2 次），实际 saveCalls=%d", got)
	}
	if resetW := ctrl.LayoutSnapshot("sess-drag").Width; resetW != 0 {
		t.Fatalf("双击重置后会话自定义宽度应清零，got=%v", resetW)
	}
	if _, ok := a.Prefs.PanelSessions["sess-drag"]; !ok || a.Prefs.PanelSessions["sess-drag"].Width != 0 {
		t.Fatalf("双击重置后偏好宽度应同步归零：%+v", a.Prefs.PanelSessions["sess-drag"])
	}
	_ = stateprefs.BuiltinPanelOwner
	assertP6ReactiveClean(t, tt)
}

func TestControllerBackgroundOpenHydratesBeforeMutatingAndPreservesSavedTabs(t *testing.T) {
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "sess-A",
		Prefs: state.Preferences{
			PanelSessions: map[string]state.SavedPanelState{
				"sess-A": {
					Open: true,
					Tabs: []state.SavedPanelTab{{Kind: string(state.PanelFiles), Key: string(state.PanelFiles)}},
				},
				"sess-B": {
					Open:      true,
					Width:     460,
					ActiveKey: string(state.PanelFiles),
					Tabs: []state.SavedPanelTab{
						{Kind: string(state.PanelFiles), Key: string(state.PanelFiles)},
						{Kind: "ext:demo.plug:board", Key: "ext:demo.plug:board", Title: "Board"},
					},
				},
			},
		},
	}
	h := &Host{}
	ctrl := NewController(a, h)
	filesSpy := newSpyLeaf()
	planSpy := newSpyLeaf()
	ctrl.RegisterLeaf(state.PanelFiles, filesSpy)
	ctrl.RegisterLeaf(state.PanelPlan, planSpy)

	// 1. 冷启动仅激活 sess-A，此时 sess-B 尚未水合。
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-A"})

	// 2. 后台向尚未水合的 sess-B 打开计划标签：必须先水合保留原 files 与延迟插件，且 sess-B 全部标签均保持 SetVisible(false)。
	planRef, ok := ctrl.Open(OpenRequest{
		Kind:       state.PanelPlan,
		Scope:      statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-B"},
		Background: true,
	})
	if !ok || !planRef.Valid() {
		t.Fatal("向后台未水合会话 Open 应成功")
	}

	snapB := ctrl.LayoutSnapshot("sess-B")
	if len(snapB.Tabs) != 2 || snapB.Tabs[0].Kind != string(state.PanelFiles) || snapB.Tabs[1].Kind != string(state.PanelPlan) {
		t.Fatalf("后台 Open 不得抹除未水合会话的历史标签：got=%+v", snapB.Tabs)
	}
	if snapB.DeferredCount != 1 {
		t.Fatalf("后台 Open 不得丢失未水合会话的延迟插件标签：deferred=%d", snapB.DeferredCount)
	}
	if v, ok := filesSpy.lastVisibleFor(snapB.Tabs[0].ID); !ok || v {
		t.Fatalf("非激活后台会话恢复的 files 标签必须保持 SetVisible(false)：v=%v ok=%v", v, ok)
	}
	if v, ok := planSpy.lastVisibleFor(planRef.ID); !ok || v {
		t.Fatalf("后台新开 plan 标签必须保持 SetVisible(false)：v=%v ok=%v", v, ok)
	}
	savedB := a.Prefs.PanelSessions["sess-B"]
	if len(savedB.Tabs) != 3 {
		t.Fatalf("落盘结果应完整保留 files + plan + deferred ext: 共 3 项，实际=%+v", savedB.Tabs)
	}
	// Minor 3：空 RestoreBlob 落盘必须写 RestoreVersion == 0。
	for _, st := range savedB.Tabs {
		if len(st.RestoreBlob) == 0 && st.RestoreVersion != 0 {
			t.Fatalf("空 RestoreBlob 不得写入非零 RestoreVersion：%+v", st)
		}
	}
}

func TestControllerShortcutReopenExistingActiveTabPersistsAndNotifiesLayout(t *testing.T) {
	a := &state.App{DataDir: t.TempDir(), CurrentID: "sess-reopen"}
	h := &Host{}
	ctrl := NewController(a, h)
	saveCalls := attachPrefsSaveCounter(t, a)

	termSpy := newSpyLeaf()
	prevSpy := newSpyLeaf()
	ctrl.RegisterLeaf(state.PanelTerminal, termSpy)
	ctrl.RegisterLeaf(state.PanelPreview, prevSpy)

	tRef, ok := ctrl.Open(OpenRequest{Kind: state.PanelTerminal, OpenPanel: true})
	if !ok {
		t.Fatal("打开终端标签失败")
	}
	// 先模拟未就绪插件留有 DeferredOpen=true，确认 closePanel 同步清零 DeferredOpen。
	ctrl.layouts["sess-reopen"].DeferredOpen = true
	ctrl.closePanel()
	if ctrl.IsPanelOpen() || ctrl.layouts["sess-reopen"].DeferredOpen || a.Prefs.PanelSessions["sess-reopen"].Open {
		t.Fatalf("closePanel 应收起面板并清零 DeferredOpen：open=%v defOpen=%v savedOpen=%v",
			ctrl.IsPanelOpen(), ctrl.layouts["sess-reopen"].DeferredOpen, a.Prefs.PanelSessions["sess-reopen"].Open)
	}

	layoutSig := a.Signals.Signal(kit.DomainLayout)
	revBefore := ui.Untrack(layoutSig.Get)
	savesBefore := saveCalls()

	// 1. 快捷键复开当前已激活的终端标签：必须发送 DomainLayout 并落盘 Open=true。
	ctrl.togglePanelKindShortcut(state.PanelTerminal)
	if !ctrl.IsPanelOpen() {
		t.Fatal("快捷键复开已激活终端后 IsPanelOpen 应为 true")
	}
	if ui.Untrack(layoutSig.Get) == revBefore {
		t.Fatal("快捷键复开已激活终端必须发送 kit.DomainLayout 信号")
	}
	if got := saveCalls(); got != savesBefore+1 || !a.Prefs.PanelSessions["sess-reopen"].Open {
		t.Fatalf("快捷键复开已激活终端必须落盘 1 次且 Open=true：saves=%d->%d savedOpen=%v",
			savesBefore, got, a.Prefs.PanelSessions["sess-reopen"].Open)
	}
	if v, ok := termSpy.lastVisibleFor(tRef.ID); !ok || !v {
		t.Fatal("复开后终端应收到 SetVisible(true)")
	}

	// 2. 同样验证 focusLatestPreviewTab 与 revealTab 命中原激活标签时均补发 DomainLayout 与落盘。
	pRef, _ := ctrl.Open(OpenRequest{Kind: state.PanelPreview, Key: "preview:/a.go", OpenPanel: true})
	ctrl.closePanel()
	revBefore = ui.Untrack(layoutSig.Get)
	savesBefore = saveCalls()
	if !ctrl.focusLatestPreviewTab() {
		t.Fatal("focusLatestPreviewTab 应命中已有预览标签")
	}
	if got := saveCalls(); !ctrl.IsPanelOpen() || ui.Untrack(layoutSig.Get) == revBefore || got != savesBefore+1 {
		t.Fatalf("focusLatestPreviewTab 复开原激活预览应发 DomainLayout 并落盘：open=%v saves=%d->%d",
			ctrl.IsPanelOpen(), savesBefore, got)
	}

	ctrl.closePanel()
	revBefore = ui.Untrack(layoutSig.Get)
	savesBefore = saveCalls()
	ctrl.revealTab("sess-reopen", pRef.ID)
	if got := saveCalls(); !ctrl.IsPanelOpen() || ui.Untrack(layoutSig.Get) == revBefore || got != savesBefore+1 {
		t.Fatalf("revealTab 复开原激活标签应发 DomainLayout 并落盘：open=%v saves=%d->%d",
			ctrl.IsPanelOpen(), savesBefore, got)
	}

	// Minor 1：验证 RepathPreviewTabs 同步改写停靠与弹出预览标签的 PanelTabRef.Key。
	pPopSrc, _ := ctrl.Open(OpenRequest{Kind: state.PanelPreview, Key: "preview:/dir/sub.go", OpenPanel: true})
	pPop, _ := ctrl.Detach(pPopSrc.ID, "pop-repath")
	ctrl.repathPreviewTabKeys("/a.go", "/b.go")
	ctrl.repathPreviewTabKeys("/dir", "/renamed-dir")
	if gotRef, ok := ctrl.TabByID(pRef.ID); !ok || gotRef.Key != "preview:/b.go" {
		t.Fatalf("停靠预览标签 Key 应同步更新为 preview:/b.go，实际=%+v", gotRef)
	}
	if gotPop, ok := ctrl.TabByID(pPop.ID); !ok || gotPop.Key != "preview:/renamed-dir/sub.go" {
		t.Fatalf("弹出预览标签 Key 应同步更新为 preview:/renamed-dir/sub.go，实际=%+v", gotPop)
	}
}

func TestControllerRenderPathReconcileHasZeroOwnedWrites(t *testing.T) {
	enabled := true
	popClosed := 0
	a := &state.App{DataDir: t.TempDir(), CurrentID: "sess-render-rec"}
	h := &Host{
		PluginSlotsHost: PluginSlotsHost{
			HasPluginPanelKind: func(kind string) bool { return enabled && kind == "ext:demo.plug:live" },
			PluginPanelSpecs: func(locales.Messages) []stateplugins.PluginPanelSpec {
				if !enabled {
					return nil
				}
				return []stateplugins.PluginPanelSpec{{Kind: "ext:demo.plug:live", Title: "Live", Multiple: true}}
			},
			BuildPluginPanelBody: func(_ locales.Messages, req stateplugins.PanelBodyReq) {
				ui.Box().Key("live-plug-body").Style(s.Grow(1), s.Width(s.Fill))
			},
		},
		ClosePopoutWindowByTabID: func(_ int, _ bool) {
			popClosed++
			// 模拟 Step 3B windows_panel.go 在关窗时写 DomainPanel/DomainOverlays，若在 DynamicOn 内同步触发将立刻暴露 OwnedWrites。
			a.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
		},
	}
	ctrl := NewController(a, h)
	_, _ = ctrl.Open(OpenRequest{Kind: "ext:demo.plug:live", OpenPanel: true})
	popSrc, _ := ctrl.Open(OpenRequest{Kind: "ext:demo.plug:live", OpenPanel: true})
	_, _ = ctrl.Detach(popSrc.ID, "pop-live")

	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	pal.Reduced = true
	tt := ui.NewTesterWith(func() {
		theme.Bind(ui.NewSignal(pal))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPanel(a, h, 420, 1, 0, true, false, 10)
		})
	}, 420, 620, ui.TesterOptions{ReduceMotion: true})
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 热停用插件并发送 DomainPlugins：渲染期仅延后至帧外队列执行 ReconcileCatalog，绝不触发 OwnedWrites。
	enabled = false
	a.Signals.Notify(kit.DomainPlugins)
	tt.Frame()
	tt.Frame()
	if popClosed != 1 || ctrl.IsPanelOpen() {
		t.Fatalf("帧外延后对账应清理停用插件的停靠与弹出标签：popClosed=%d open=%v", popClosed, ctrl.IsPanelOpen())
	}
	assertP6ReactiveClean(t, tt)
}
