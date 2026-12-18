// lifecycle_inspect_test.go 独立验证草稿移交（U020）、旧检查任务迟到退出不误删新项（A017）、
// 标题通知去重、面板控制器内联标签投影、挂载同步、存储删除订阅与 Close 幂等清理。
package web

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	toolsext "plume/internal/core/agent/tools/ext"
	"plume/internal/infra/locales"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
)

// TestAdoptDraftMigratesPanelEvenWhenSwitchedAway 验证 U020：
// 主窗已切走至其他会话时，调用 AdoptDraftPanel 仍正确交接面板归属并迁移草稿浏览器标签池，
// 且不抢占当前活跃会话焦点；SnapshotBrowserPanelContext 直接返回 []turnhost.BrowserPanelTabSnapshot 并在停用时返回 nil。
func TestAdoptDraftMigratesPanelEvenWhenSwitchedAway(t *testing.T) {
	ctx := context.Background()
	app, rt, store, dataDir := newTestRuntimeWithStore(t, true)
	otherSess, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create other session: %v", err)
	}
	promotedSess, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create promoted session: %v", err)
	}

	panelCtrl := newFakePanelController()
	browserKind := "ext:" + webbrowser.PluginID + ":" + webbrowser.PanelSlotID
	panelCtrl.addTab(statewf.PanelTabRef{
		ID:    11,
		Kind:  browserKind,
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: ""},
	}, false)

	pluginRT := pluginruntime.NewWithOptions(dataDir, rt.Dispatch, func(string) bool { return true })
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })
	bManifest, bRun := webbrowser.ContractSpec(pluginapi.Identity{ID: webbrowser.PluginID, Version: "1.0.0"})
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: bManifest, RunStream: bRun}); err != nil {
		t.Fatalf("register browser plugin: %v", err)
	}

	drv := newFakeWebDriver(t)
	drv.setPage("https://example.com/draft-u020", "Draft Spec", "Draft Body")
	host := New(Deps{
		App:           app,
		RT:            rt,
		PanelCtrl:     panelCtrl,
		DataDir:       dataDir,
		PluginRuntime: func() *pluginruntime.Runtime { return pluginRT },
		Driver:        drv,
	})
	t.Cleanup(host.Close)

	// 在草稿池（sessionID == ""）准备网页标签并绑定面板控制器状态。
	mgr := host.Service().BrowserManager()
	draftPrep, err := mgr.PrepareOpenTab("", deskweb.ResolvedTarget{
		URL:          "https://example.com/draft-u020",
		DisplayLabel: "Draft Spec",
	}, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab draft: %v", err)
	}
	host.BrowserController().BindPanelTabSession(11, "")
	host.BrowserController().SetUserPinnedTab("", true)
	host.BrowserController().MarkUserDismissed("")

	// 模拟用户已切换到其他会话，再对后台草稿执行 AdoptDraftPanel。
	app.CommitActiveSession(otherSess.ID)
	host.AdoptDraftPanel(promotedSess.ID)

	if app.ActiveSessionID() != otherSess.ID {
		t.Fatalf("AdoptDraftPanel must not steal active session focus: cur=%q want=%q", app.ActiveSessionID(), otherSess.ID)
	}
	if len(panelCtrl.adoptedTo) != 1 || panelCtrl.adoptedTo[0] != promotedSess.ID {
		t.Fatalf("PanelCtrl.AdoptDraft not called with promoted session: %+v", panelCtrl.adoptedTo)
	}
	if ref, ok := panelCtrl.TabByID(11); !ok || ref.Owner.SessionID != promotedSess.ID {
		t.Fatalf("draft panel tab owner not migrated: ok=%v ref=%+v", ok, ref)
	}
	if !host.BrowserController().IsUserPinnedTab(promotedSess.ID) {
		t.Fatal("userPinnedTab state should migrate from draft to promoted session")
	}

	snaps := host.SnapshotBrowserPanelContext(promotedSess.ID)
	if len(snaps) != 1 || snaps[0].TabID != draftPrep.Info.ID || snaps[0].URL != "https://example.com/draft-u020" {
		t.Fatalf("SnapshotBrowserPanelContext(promoted) mismatch: %+v", snaps)
	}
	if draftSnaps := host.SnapshotBrowserPanelContext(""); len(draftSnaps) != 0 {
		t.Fatalf("draft pool must be empty after adopt, got %+v", draftSnaps)
	}

	// 插件停用时 SnapshotBrowserPanelContext 必须返回 nil。
	if err := pluginRT.SetPluginEnabled(ctx, webbrowser.PluginID, false); err != nil {
		t.Fatalf("disable browser plugin: %v", err)
	}
	if disabledSnaps := host.SnapshotBrowserPanelContext(promotedSess.ID); disabledSnaps != nil {
		t.Fatalf("SnapshotBrowserPanelContext when disabled must return nil, got %+v", disabledSnaps)
	}
}

// TestInspectPollerLateExitNeverDeletesReplacement 验证 A017：
// 旧检查任务被同会话更高 MountSeq 新任务替换后故意迟到退出，其 defer 清理绝不能误删新任务；
// 旧代际/旧序号的取消事件和覆写请求同样不得影响存活的新任务。
func TestInspectPollerLateExitNeverDeletesReplacement(t *testing.T) {
	ctx := context.Background()
	app, rt, _, dataDir := newTestRuntimeWithStore(t, false)

	pluginRT := pluginruntime.NewWithOptions(dataDir, rt.Dispatch, func(string) bool { return true })
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })
	bManifest, bRun := webbrowser.ContractSpec(pluginapi.Identity{ID: webbrowser.PluginID, Version: "1.0.0"})
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: bManifest, RunStream: bRun}); err != nil {
		t.Fatalf("register browser plugin: %v", err)
	}
	if err := pluginRT.RefreshAndSync(ctx); err != nil {
		t.Fatalf("refresh plugin runtime: %v", err)
	}
	var liveGen uint64
	waitTicker := time.NewTicker(10 * time.Millisecond)
	defer waitTicker.Stop()
	deadline := time.After(3 * time.Second)
	for liveGen == 0 {
		if g := pluginRT.InstanceGen(webbrowser.PluginID); g > 0 {
			liveGen = g
			break
		}
		select {
		case <-deadline:
			t.Fatal("timed out waiting for positive instanceGen for browser plugin")
		case <-waitTicker.C:
		}
	}

	uiMgr := pluginui.NewManager(pluginui.ManagerConfig{
		Runtime:     pluginRT,
		SessionIDFn: rt.CurrentSessionID,
		OnError: func(pluginID string, err error) {
			t.Logf("pluginui %s OnError: %v", pluginID, err)
		},
	})
	t.Cleanup(uiMgr.Close)

	drv := newFakeWebDriver(t)
	enteredOld := make(chan struct{})
	releaseOld := make(chan struct{})
	enteredNew := make(chan struct{})
	var oldEnteredOnce atomic.Bool
	var newEnteredOnce atomic.Bool
	hook := func(popCtx context.Context) (*deskweb.InspectCapture, bool) {
		if oldEnteredOnce.CompareAndSwap(false, true) {
			close(enteredOld)
			// 故意不随 popCtx 立刻退出，模拟旧检视任务在新任务安装后才迟到退出并运行 defer。
			<-releaseOld
			return nil, false
		}
		if newEnteredOnce.CompareAndSwap(false, true) {
			close(enteredNew)
		}
		<-popCtx.Done()
		return nil, false
	}
	drv.popHook.Store(&hook)

	host := New(Deps{
		App:           app,
		RT:            rt,
		PluginUIMgr:   uiMgr,
		DataDir:       dataDir,
		PluginRuntime: func() *pluginruntime.Runtime { return pluginRT },
		Driver:        drv,
	})
	t.Cleanup(host.Close)

	sid := "sess-a017"
	surfID := host.PanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID)
	lease := deskweb.Lease{PluginID: webbrowser.PluginID, InstanceGen: liveGen}
	host.Service().RegisterLease(lease)
	target, err := deskweb.ResolveTarget("https://inspect.example.com/a", deskweb.PolicyOptions{DataDir: dataDir})
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	tabInfo, _, err := host.Service().BrowserManager().OpenTabWithLease(ctx, lease, sid, surfID, target, true, false)
	if err != nil {
		t.Fatalf("OpenTabWithLease: %v", err)
	}

	seq1, _ := uiMgr.EnsureNativeViewMounted(pluginui.NativeViewContext{
		PluginID:  webbrowser.PluginID,
		SlotID:    webbrowser.PanelSlotID,
		SurfaceID: surfID,
		SessionID: sid,
		Slot:      pluginapi.UISlotPanel,
	})
	waitCtx1, waitCancel1 := context.WithTimeout(ctx, 3*time.Second)
	defer waitCancel1()
	if _, _, _, err := uiMgr.WaitSurfaceIdentity(waitCtx1, webbrowser.PluginID, surfID); err != nil {
		t.Fatalf("WaitSurfaceIdentity seq1: %v", err)
	}
	host.StartInspectPoller(webbrowser.PluginID, liveGen, surfID, seq1, sid, tabInfo.ID)

	select {
	case <-enteredOld:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for old inspect poller to enter PopInspectCapture")
	}
	oldMeta, oldDone, ok := host.InspectPollerSnapshot(sid)
	if !ok || oldMeta.MountSeq != seq1 {
		t.Fatalf("expected old inspect poller at seq=%d, got ok=%v meta=%+v", seq1, ok, oldMeta)
	}

	// 移窗递增 MountSeq 到 seq2：同时推进 deskweb.Service 与 pluginui.Manager 挂载序号并重建新窗句柄，
	// 等待重挂提交后再启动新检查任务替换旧槽位。
	seq2 := seq1 + 1
	gotSvcSeq, _ := host.Service().SyncSurfaceMountSeq(lease, surfID, true, seq2, "popout-win-a017", true, nil)
	if gotSvcSeq != seq2 {
		t.Fatalf("SyncSurfaceMountSeq seq2 = %d, want %d", gotSvcSeq, seq2)
	}
	if _, _, err := host.Service().BrowserManager().ResolveHandle(ctx, sid, tabInfo.ID, false); err != nil {
		t.Fatalf("ResolveHandle seq2: %v", err)
	}
	uiMgr.SyncNativeViewMountSeq(surfID, "popout-win-a017", seq2)
	waitCtx2, waitCancel2 := context.WithTimeout(ctx, 3*time.Second)
	defer waitCancel2()
	if _, gotSeq, _, err := uiMgr.WaitSurfaceIdentity(waitCtx2, webbrowser.PluginID, surfID); err != nil || gotSeq != seq2 {
		t.Fatalf("WaitSurfaceIdentity seq2: gotSeq=%d want=%d err=%v", gotSeq, seq2, err)
	}
	host.StartInspectPoller(webbrowser.PluginID, liveGen, surfID, seq2, sid, tabInfo.ID)

	select {
	case <-enteredNew:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for replacement inspect poller to enter PopInspectCapture")
	}

	newMeta, newDone, ok := host.InspectPollerSnapshot(sid)
	if !ok || newMeta.MountSeq != seq2 {
		t.Fatalf("expected replacement inspect poller at seq=%d, got ok=%v meta=%+v", seq2, ok, newMeta)
	}

	// 放行旧任务使其迟到完成 defer 清理，新任务必须继续存活且留在 inspectCancels 表中。
	close(releaseOld)
	select {
	case <-oldDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for old inspect poller to exit")
	}

	curMeta, curDone, stillPresent := host.InspectPollerSnapshot(sid)
	if !stillPresent || curMeta.MountSeq != seq2 || curDone != newDone {
		t.Fatalf("late exit of old poller corrupted replacement: present=%v meta=%+v", stillPresent, curMeta)
	}
	select {
	case <-newDone:
		t.Fatal("replacement inspect poller must still be alive after old poller late exit")
	default:
	}

	// 旧 MountSeq 的取消事件与旧 MountSeq 覆写安装均必须被拒绝。
	host.CancelInspectPollerIfMatching(sid, webbrowser.PluginID, liveGen, seq1)
	if metaAfterStale, _, okAfterStale := host.InspectPollerSnapshot(sid); !okAfterStale || metaAfterStale.MountSeq != seq2 {
		t.Fatalf("stale cancel event killed active poller: ok=%v meta=%+v", okAfterStale, metaAfterStale)
	}

	staleCtx, staleCancel := context.WithCancel(context.Background())
	staleEntry := &webInspectPollerEntry{
		pluginID:    webbrowser.PluginID,
		instanceGen: liveGen,
		surfaceID:   surfID,
		mountSeq:    seq1,
		cancel:      staleCancel,
		done:        make(chan struct{}),
	}
	if host.bindWebInspectPoller(sid, staleEntry) {
		t.Fatal("bindWebInspectPoller must reject lower mountSeq overwriting newer active poller")
	}
	if staleCtx.Err() == nil {
		t.Fatal("rejected stale entry must cancel itself")
	}

	// 宿主关闭时取消所有活跃轮询并等待干净退出。
	host.Close()
	select {
	case <-newDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Close must stop remaining active inspect poller")
	}
}

func TestOnPageTitleUpdatedPanelControllerAndCloseIdempotency(t *testing.T) {
	ctx := context.Background()
	app, rt, store, dataDir := newTestRuntimeWithStore(t, true)
	sess, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	app.CommitActiveSession(sess.ID)

	panelCtrl := newFakePanelController()
	browserKind := "ext:" + webbrowser.PluginID + ":" + webbrowser.PanelSlotID
	panelCtrl.open = true
	panelCtrl.addTab(statewf.PanelTabRef{
		ID:    7,
		Kind:  browserKind,
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sess.ID},
	}, false)
	panelCtrl.activeTab = panelCtrl.tabs[7]
	panelCtrl.hasActive = true

	pluginRT := pluginruntime.NewWithOptions(dataDir, rt.Dispatch, func(string) bool { return true })
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })
	bManifest, bRun := webbrowser.ContractSpec(pluginapi.Identity{ID: webbrowser.PluginID, Version: "1.0.0"})
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: bManifest, RunStream: bRun}); err != nil {
		t.Fatalf("register browser plugin: %v", err)
	}

	drv := newFakeWebDriver(t)
	drv.setPage("https://alpha.example.com/one", "Alpha One", "one")
	drv.setPage("https://beta.example.com/two", "Beta Two", "two")
	host := New(Deps{
		App:           app,
		RT:            rt,
		PanelCtrl:     panelCtrl,
		DataDir:       dataDir,
		PluginRuntime: func() *pluginruntime.Runtime { return pluginRT },
		Driver:        drv,
	})
	unsub := host.AttachRuntime(store)

	lease := deskweb.Lease{PluginID: webbrowser.PluginID, InstanceGen: 1}
	t1, _ := deskweb.ResolveTarget("https://alpha.example.com/one", deskweb.PolicyOptions{DataDir: dataDir})
	t2, _ := deskweb.ResolveTarget("https://beta.example.com/two", deskweb.PolicyOptions{DataDir: dataDir})
	tab1, _, err := host.Service().BrowserManager().OpenTabWithLease(ctx, lease, sess.ID, browserKind, t1, true, false)
	if err != nil {
		t.Fatalf("open tab1: %v", err)
	}
	tab2, _, err := host.Service().BrowserManager().OpenTabWithLease(ctx, lease, sess.ID, browserKind, t2, true, false)
	if err != nil {
		t.Fatalf("open tab2: %v", err)
	}

	panelSig := app.Signals.Signal(kit.DomainPanel)
	pluginsSig := app.Signals.Signal(kit.DomainPlugins)

	// 1. 活跃标签 tab2 标题变化推进 DomainPanel 且不广播 DomainPlugins。
	basePanel := panelSig.Peek()
	basePlugins := pluginsSig.Peek()
	host.NotifyBrowserPageMeta(sess.ID, tab2.ID)
	if panelSig.Peek() != basePanel+1 || pluginsSig.Peek() != basePlugins {
		t.Fatalf("active tab meta should only notify DomainPanel: panel %d->%d plugins %d->%d",
			basePanel, panelSig.Peek(), basePlugins, pluginsSig.Peek())
	}

	// 2. 相同标题重复触发严格去重、零通知；后台非活跃标签 tab1 零通知。
	dupPanel := panelSig.Peek()
	host.NotifyBrowserPageMeta(sess.ID, tab2.ID)
	host.NotifyBrowserPageMeta(sess.ID, tab1.ID)
	if panelSig.Peek() != dupPanel || pluginsSig.Peek() != basePlugins {
		t.Fatalf("duplicate or background tab meta must not notify: panel %d->%d", dupPanel, panelSig.Peek())
	}

	// 3. BrowserPanelTabMeta 展平平级内联标签，并能格式化徽章与关闭末页收起主面板。
	meta := host.BrowserPanelTabMeta(7, locales.In("zh"))
	if len(meta.InlineTabs) != 2 || meta.Title != "Beta Two" {
		t.Fatalf("unexpected inline tabs meta: title=%q len=%d", meta.Title, len(meta.InlineTabs))
	}
	if badge, _ := formatBrowserTabBadge("http://localhost:3000/app"); badge != "L" {
		t.Fatalf("localhost badge want L, got %q", badge)
	}
	if badge, _ := formatBrowserTabBadge("http://10.0.0.1/status"); badge != "H" {
		t.Fatalf("ip badge want H, got %q", badge)
	}
	meta.InlineTabs[0].OnClose()
	if len(panelCtrl.closedTabs) != 0 {
		t.Fatalf("closing non-last inline tab must keep outer panel tab open: %v", panelCtrl.closedTabs)
	}
	meta2 := host.BrowserPanelTabMeta(7, locales.In("zh"))
	meta2.InlineTabs[0].OnClose()
	if len(panelCtrl.closedTabs) != 1 || panelCtrl.closedTabs[0] != 7 {
		t.Fatalf("closing last inline tab in main window must close outer panel tab 7: %v", panelCtrl.closedTabs)
	}

	// 4. SyncSurfaceMount 同步弹出窗 MountSeq 与自定义 WebView 工厂。
	panelCtrl.addTab(statewf.PanelTabRef{
		ID:    9,
		Kind:  browserKind,
		Owner: statewf.PanelOwnerKey{WindowID: "popout-9", SessionID: sess.ID},
	}, true)
	panelCtrl.popoutWinID = "popout-9"
	panelCtrl.popoutWVFunc = func(mygo.WebViewOptions) *mygo.WebView { return nil }
	host.SyncSurfaceMount(pluginsurface.View{
		PluginID:  webbrowser.PluginID,
		SurfaceID: browserKind,
		TabID:     9,
		MountSeq:  3,
		Popout:    true,
	}, true)
	if seq := host.Service().CurrentSurfaceMountSeq(host.WebLease(webbrowser.PluginID), browserKind); seq < 3 {
		t.Fatalf("SyncSurfaceMount should sync mountSeq >= 3, got %d", seq)
	}

	// 5. AttachRuntime 订阅删除事件自动清理会话检视与资源，且反注册与 Close 均幂等。
	if err := store.Delete(ctx, sess.ID); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	unsub()
	unsub()

	host.Close()
	host.Close()
	if host.Service() != nil || host.EnsureService() != nil {
		t.Fatal("Close must dispose service and forbid recreating deskweb.Service")
	}
	host.RevokeLease(capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: 1})
	if !host.IsLeaseRevoked(capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: 1}) {
		t.Fatal("closed Host must report IsLeaseRevoked=true without recreating service")
	}
}

type mediaAwareBrowserPage struct {
	*fakeBrowserPage
	silenceCount atomic.Int32
	restoreCount atomic.Int32
	userMuted    atomic.Bool
}

func (p *mediaAwareBrowserPage) PauseAndMuteMedia()  { p.silenceCount.Add(1) }
func (p *mediaAwareBrowserPage) RestoreHiddenMute()  { p.restoreCount.Add(1) }
func (p *mediaAwareBrowserPage) SetUserMuted(m bool) { p.userMuted.Store(m) }
func (p *mediaAwareBrowserPage) IsAudible() bool     { return !p.userMuted.Load() }
func (p *mediaAwareBrowserPage) IsAudioMuted() bool  { return p.userMuted.Load() }

type mediaAwareWebDriver struct {
	*fakeWebDriver
	lastMedia atomic.Pointer[mediaAwareBrowserPage]
}

func (d *mediaAwareWebDriver) NewBrowserPage(ctx context.Context, req deskweb.BrowserPageCreateRequest) (deskweb.BrowserPageHandle, error) {
	raw, err := d.fakeWebDriver.NewBrowserPage(ctx, req)
	if err != nil {
		return nil, err
	}
	mp := &mediaAwareBrowserPage{fakeBrowserPage: raw.(*fakeBrowserPage)}
	d.lastMedia.Store(mp)
	return mp, nil
}

// TestBrowserPanelDepsPoolPriorityDynamicRereadAndMuteGuard 验证 browserPanelDeps 的 4 级会话池解析顺序、
// ResolveActor 归并、首帧 BindPanelTabSession、草稿过继后动态重读与同池副窗静音守卫。
func TestBrowserPanelDepsPoolPriorityDynamicRereadAndMuteGuard(t *testing.T) {
	ctx := context.Background()
	app, rt, _, dataDir := newTestRuntimeWithStore(t, false)
	app.CurrentID = "s-active"

	browserKind := "ext:" + webbrowser.PluginID + ":" + webbrowser.PanelSlotID
	panelCtrl := newFakePanelController()
	panelCtrl.open = true
	panelCtrl.addTab(statewf.PanelTabRef{
		ID:    11,
		Kind:  browserKind,
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "child-1"},
	}, false)

	baseDrv := newFakeWebDriver(t)
	baseDrv.setPage("https://media.example.com", "Media", "playing")
	drv := &mediaAwareWebDriver{fakeWebDriver: baseDrv}

	host := New(Deps{
		App:       app,
		RT:        rt,
		PanelCtrl: panelCtrl,
		DataDir:   dataDir,
		Driver:    drv,
	})
	t.Cleanup(host.Close)

	host.Service().BrowserManager().SetSessionPoolResolver(func(sid string) (string, deskweb.AgentActor) {
		if sid == "child-1" {
			return "parent-pool", deskweb.AgentActor{ID: "child-1"}
		}
		return sid, deskweb.AgentActor{ID: sid}
	})

	// 1. 优先级：标签所有者（经 ResolveActor） > View.SessionID > View.OwnerSessionID > ActiveSessionID。
	depsTabOwner := host.browserPanelDeps(pluginsurface.View{
		TabID:          11,
		SessionID:      "s-view",
		OwnerSessionID: "s-owner",
	})
	if got := host.browserCtrl.panelTabSessions[11]; got != "parent-pool" {
		t.Fatalf("tab owner + ResolveActor should bind parent-pool, got %q", got)
	}
	depsViewSID := host.browserPanelDeps(pluginsurface.View{SessionID: "s-view", OwnerSessionID: "s-owner"})
	depsViewSID.SetUserPinnedTab(true)
	if !host.browserCtrl.IsUserPinnedTab("s-view") {
		t.Fatal("View.SessionID should take precedence over OwnerSessionID and ActiveSessionID")
	}
	depsOwnerSID := host.browserPanelDeps(pluginsurface.View{OwnerSessionID: "s-owner"})
	depsOwnerSID.SetUserPinnedTab(true)
	if !host.browserCtrl.IsUserPinnedTab("s-owner") {
		t.Fatal("View.OwnerSessionID should take precedence over ActiveSessionID")
	}
	depsActiveSID := host.browserPanelDeps(pluginsurface.View{})
	depsActiveSID.SetUserPinnedTab(true)
	if !host.browserCtrl.IsUserPinnedTab("s-active") {
		t.Fatal("ActiveSessionID should be used as fallback pool")
	}

	// 2. 草稿过继后后续回调按原时机动态重读新归属会话，而非锁死首帧初值。
	panelCtrl.addTab(statewf.PanelTabRef{
		ID:    12,
		Kind:  browserKind,
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID},
	}, false)
	depsDraft := host.browserPanelDeps(pluginsurface.View{TabID: 12})
	if got := host.browserCtrl.panelTabSessions[12]; got != "s-active" {
		t.Fatalf("draft tab initial bind want s-active, got %q", got)
	}
	panelCtrl.AdoptDraft("adopted-sess")
	depsDraft.SetUserPinnedTab(true)
	if !host.browserCtrl.IsUserPinnedTab("adopted-sess") {
		t.Fatal("SetUserPinnedTab should dynamically re-read adopted tab owner session")
	}

	// 3. 同池副窗可见时不静音；关闭副窗后隐藏主面板触发硬件静音，重显恢复。
	lease := deskweb.Lease{PluginID: webbrowser.PluginID, InstanceGen: 1}
	tgt, err := deskweb.ResolveTarget("https://media.example.com", deskweb.PolicyOptions{DataDir: dataDir})
	if err != nil {
		t.Fatalf("resolve target: %v", err)
	}
	if _, _, err := host.Service().BrowserManager().OpenTabWithLease(ctx, lease, "parent-pool", browserKind, tgt, true, false); err != nil {
		t.Fatalf("open media tab: %v", err)
	}
	mediaPage := drv.lastMedia.Load()
	if mediaPage == nil {
		t.Fatal("expected mediaAwareBrowserPage to be created")
	}

	panelCtrl.addTab(statewf.PanelTabRef{
		ID:    22,
		Kind:  browserKind,
		Owner: statewf.PanelOwnerKey{WindowID: "popout-22", SessionID: "parent-pool"},
	}, true)
	depsTabOwner.OnVisibilityChange(false)
	if mediaPage.silenceCount.Load() != 0 {
		t.Fatalf("same-pool popout is visible, must not silence media: count=%d", mediaPage.silenceCount.Load())
	}

	panelCtrl.Close(22, true)
	depsTabOwner.OnVisibilityChange(false)
	if mediaPage.silenceCount.Load() != 1 {
		t.Fatalf("hiding last visible surface in pool must silence media once: count=%d", mediaPage.silenceCount.Load())
	}
	depsTabOwner.OnVisibilityChange(true)
	if mediaPage.restoreCount.Load() != 1 {
		t.Fatalf("reshowing browser surface must restore hidden mute once: count=%d", mediaPage.restoreCount.Load())
	}
}

func TestSyncBrowserSearchRunnerSkipsCleanupAndToastsOnCorruptSettings(t *testing.T) {
	app, rt, _, dataDir := newTestRuntimeWithStore(t, true)
	if rt.Ext == nil {
		rt.Ext = &state.ExtensionHub{}
	}
	rt.Ext.ExtBundle = &toolsext.Bundle{}

	settingsPath := deskweb.BrowserSettingsFilePath(dataDir)
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, []byte(`{"chromeCookieSync": true, broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(dataDir, "plugins-data", deskweb.BrowserPluginID, "chrome-cleanup.json")
	if err := os.WriteFile(indexPath, []byte(`{"keys":[".example.com\u0000/\u0000sid"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	drv := newFakeWebDriver(t)
	host := New(Deps{
		App:     app,
		RT:      rt,
		DataDir: dataDir,
		Driver:  drv,
	})
	t.Cleanup(host.Close)

	host.SyncBrowserSearchRunner()
	host.SyncBrowserSearchRunner()

	wantTitle := locales.BrowserSettingsLoadFailed()
	warnCount := 0
	for _, toast := range app.PendingToasts {
		if toast.Type == "warning" && toast.Title == wantTitle {
			warnCount++
		}
	}
	if warnCount != 1 {
		t.Fatalf("损坏 browser.json 应仅弹出 1 次告警 Toast (%q)，got=%d all=%+v", wantTitle, warnCount, app.PendingToasts)
	}
	// 已同步的清理索引计数必须保留未被误清。
	if got := host.Service().ChromeSyncer().Status().SyncedCount; got != 1 {
		t.Fatalf("损坏 browser.json 启动对账不得误清已同步 Chrome Cookie：SyncedCount=%d want=1", got)
	}
}
