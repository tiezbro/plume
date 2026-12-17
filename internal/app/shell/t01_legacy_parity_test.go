// t01_legacy_parity_test.go 补齐 T01（c9e681b7）主壳层 6 项历史防回归测试缺口：
// #10 IsSessionRunning 超时/取消/无 RT 时 fail-closed、#22 定时任务叠跑守卫（子智能体/BgJobs/审批）、
// #122 预览复制整页缺写入器拒报成功/写合法 PNG/离屏抓图失败回退缓存静帧、
// #164/#165 浏览器标题与面板变更信号收窄（零 DomainPlugins、面板关闭无副窗零通知）、
// #167 独立弹出浏览器窗更新标签标题补发 DomainPanel 驱动副窗原地刷新。
package shell

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/runtime/wakeups"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace/scratch"
	"plume/internal/infra/locales"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

// #10: 验证 wire_collab_worktree.go 中 IsSessionRunning 在 sid=="" 返回 false、正常空闲返回 false、
// 运行中返回 true，而在 ctx 取消、ctx 超时或 a.RT==nil 时严格 fail-closed 返回 true。
func TestIsSessionRunningAsync_FailClosedOnTimeoutOrCancel(t *testing.T) {
	h := newHarness(t)
	restoreDispatch := func() {
		if h.app.RT != nil {
			h.app.RT.BindDispatch(func(fn func()) { h.updates <- fn })
		}
	}
	t.Cleanup(restoreDispatch)

	var deps capext.Deps
	deps.WorktreeOps = h.app.sessions.WorktreeOps(h.store)
	if deps.WorktreeOps == nil {
		t.Fatal("expected WorktreeOps wired by sessions.WorktreeOps")
	}

	// 1. 正常同步 UI 调度：空 sid -> false，空闲会话 -> false，运行中会话 -> true。
	h.app.RT.BindDispatch(func(fn func()) { fn() })
	h.app.Views["s-idle"] = &state.SessionView{Id: "s-idle"}
	h.app.Views["s-run"] = &state.SessionView{Id: "s-run", Cancel: func() {}}

	if resp, err := deps.WorktreeOps.Status(context.Background(), pluginapi.WorktreeStatusRequest{SessionID: ""}); err != nil || resp.Running {
		t.Fatalf("空 sessionID 应返回 Running=false：resp=%+v err=%v", resp, err)
	}
	if resp, err := deps.WorktreeOps.Status(context.Background(), pluginapi.WorktreeStatusRequest{SessionID: "s-idle"}); err != nil || resp.Running {
		t.Fatalf("正常非运行会话应返回 Running=false：resp=%+v err=%v", resp, err)
	}
	if resp, err := deps.WorktreeOps.Status(context.Background(), pluginapi.WorktreeStatusRequest{SessionID: "s-run"}); err != nil || !resp.Running {
		t.Fatalf("正常运行中会话应返回 Running=true：resp=%+v err=%v", resp, err)
	}

	// 2. 模拟主线程阻塞不消费队列：已取消 ctx 必须 fail-closed 返回 true。
	h.app.RT.BindDispatch(func(func()) {})
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if resp, err := deps.WorktreeOps.Status(canceledCtx, pluginapi.WorktreeStatusRequest{SessionID: "s-idle"}); err != nil || !resp.Running {
		t.Fatalf("已取消 ctx 下 IsSessionRunning 必须 fail-closed 返回 true：resp=%+v err=%v", resp, err)
	}

	// 3. 模拟主线程阻塞不消费队列：超时 ctx 必须 fail-closed 返回 true。
	timeoutCtx, timeoutCancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer timeoutCancel()
	if resp, err := deps.WorktreeOps.Status(timeoutCtx, pluginapi.WorktreeStatusRequest{SessionID: "s-idle"}); err != nil || !resp.Running {
		t.Fatalf("超时 ctx 下 IsSessionRunning 必须 fail-closed 返回 true：resp=%+v err=%v", resp, err)
	}

	// 4. a.RT == nil 时（sid != ""）必须 fail-closed 返回 true，同时 sid == "" 仍返回 false。
	origRT := h.app.RT
	h.app.RT = nil
	defer func() { h.app.RT = origRT }()
	nilRTOps := h.app.sessions.WorktreeOps(h.store)
	if resp, err := nilRTOps.Status(context.Background(), pluginapi.WorktreeStatusRequest{SessionID: "s-idle"}); err != nil || !resp.Running {
		t.Fatalf("a.RT == nil 时 IsSessionRunning 必须 fail-closed 返回 true：resp=%+v err=%v", resp, err)
	}
	if resp, err := nilRTOps.Status(context.Background(), pluginapi.WorktreeStatusRequest{SessionID: ""}); err != nil || resp.Running {
		t.Fatalf("a.RT == nil 但 sid == \"\" 时应返回 false：resp=%+v err=%v", resp, err)
	}
}

// #22: 通过 evalScheduledSessionLive、shellScheduledTurnHost.IsSessionBusy 与 inspectScheduledTaskSessions 校验：
// 子智能体（ChildTasks/子会话）、一次性后台命令（KindCommand）与待审批阻塞叠跑，
// 而 schedule_wakeup 与 monitor（KindMonitor）常驻任务不阻塞。
func TestOverlapGuardSubagentsBgJobsAndWaitingApprovalBadge(t *testing.T) {
	h := newHarness(t)
	h.app.RT.BindDispatch(func(fn func()) { fn() })
	t.Cleanup(func() { h.app.RT.BindDispatch(func(fn func()) { h.updates <- fn }) })

	ctx := context.Background()
	sess, err := h.store.Create(ctx)
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}
	sid := sess.ID
	turnHost := h.app.collab.Scheduled()

	if running, waiting := turnHost.EvalSessionLive(ctx, sid); running || waiting {
		t.Fatalf("idle session should not be running/waiting: running=%v waiting=%v", running, waiting)
	}
	if turnHost.IsSessionBusy(ctx, sid) {
		t.Fatal("idle session should not be considered busy")
	}
	if st := turnHost.InspectTaskSessions(ctx, []string{sid})[sid]; !st.Exists || st.Running || st.WaitingApproval {
		t.Fatalf("idle session inspect mismatch: %+v", st)
	}

	// 1. 未结束的子智能体（ChildTasks running）阻塞叠跑，完成后放行。
	h.app.RT.Collab.ChildTasks().Enqueue(delivery.ChildTask{
		ID: "ct-sub-1", ParentID: sid, ChildID: "sub-child-1", Title: "后台审阅", Status: delivery.ChildTaskRunning,
	})
	if running, _ := turnHost.EvalSessionLive(ctx, sid); !running || !turnHost.IsSessionBusy(ctx, sid) {
		t.Fatal("active subagent task must mark parent session running for overlap guard")
	}
	if st := turnHost.InspectTaskSessions(ctx, []string{sid})[sid]; !st.Running {
		t.Fatalf("InspectTaskSessions must report running for active subagent: %+v", st)
	}
	h.app.RT.Collab.ChildTasks().Complete("ct-sub-1")
	if running, waiting := turnHost.EvalSessionLive(ctx, sid); running || waiting || turnHost.IsSessionBusy(ctx, sid) {
		t.Fatal("completed subagent task should release overlap guard")
	}

	// 2. 独立子智能体会话（Owner=plume.subagents）待审批时必须阻塞并标记 waiting=true。
	childSID := "sub-child-approval"
	h.app.Sessions = append(h.app.Sessions, session.Summary{
		ID: childSID, ParentSessionID: sid, Owner: "plume.subagents",
	})
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{SessionID: childSID, ToolName: "bash", Title: "子智能体命令审批"},
	})
	if running, waiting := turnHost.EvalSessionLive(ctx, sid); running || !waiting || !turnHost.IsSessionBusy(ctx, sid) {
		t.Fatalf("subagent pending approval must mark waiting=true and busy: running=%v waiting=%v", running, waiting)
	}
	if st := turnHost.InspectTaskSessions(ctx, []string{sid})[sid]; st.Running || !st.WaitingApproval {
		t.Fatalf("InspectTaskSessions must report waiting=true for subagent approval: %+v", st)
	}
	h.app.AgentRuntime.Approvals = nil

	// 3. schedule_wakeup 唤醒定时器不阻塞叠跑。
	wMgr := wakeups.NewManager(nil, nil)
	t.Cleanup(func() { wMgr.Close() })
	h.app.RT.Ext.Wakeups = wMgr
	_, _, _ = wMgr.ScheduleWakeup(sid, "wc-1", 3600, "check status", "poll")
	if running, waiting := turnHost.EvalSessionLive(ctx, sid); running || waiting || turnHost.IsSessionBusy(ctx, sid) {
		t.Fatal("schedule_wakeup must NOT block scheduled overlap guard")
	}

	// 4. monitor 常驻后台任务（KindMonitor）不阻塞叠跑。
	bgMgr := bgjobs.NewManager(scratch.NewManager(t.TempDir()), nil, nil)
	bgMgr.SetSoftStopGrace(50 * time.Millisecond)
	t.Cleanup(func() { bgMgr.CloseAll() })
	h.app.RT.Ext.BgJobs = bgMgr

	monJob, err := bgMgr.Launch(bgjobs.LaunchRequest{
		SessionID: sid, Kind: bgjobs.KindMonitor, Command: "exec sleep 5", CWD: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("launch monitor job: %v", err)
	}
	if running, waiting := turnHost.EvalSessionLive(ctx, sid); running || waiting || turnHost.IsSessionBusy(ctx, sid) {
		t.Fatal("monitor background job must NOT block scheduled overlap guard")
	}
	_ = bgMgr.Kill(monJob.ID, true)

	// 5. 一次性后台命令（KindCommand）运行中必须阻塞叠跑，结束后放行。
	cmdJob, err := bgMgr.Launch(bgjobs.LaunchRequest{
		SessionID: sid, Kind: bgjobs.KindCommand, Command: "exec sleep 5", CWD: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("launch one-shot command job: %v", err)
	}
	if running, _ := turnHost.EvalSessionLive(ctx, sid); !running || !turnHost.IsSessionBusy(ctx, sid) {
		t.Fatal("running one-shot background command must block scheduled overlap guard")
	}
	_ = bgMgr.Kill(cmdJob.ID, true)
	deadline := time.After(3 * time.Second)
	tick := time.NewTicker(15 * time.Millisecond)
	defer tick.Stop()
	for turnHost.IsSessionBusy(ctx, sid) {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("stopped one-shot command should release overlap guard")
		}
	}

	// 6. 父会话 ask_user 审批/问答请求必须标记 waiting=true 并阻塞叠跑。
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Req:      agent.ApprovalRequest{SessionID: sid, ToolName: "ask_user", Title: "请确认发布环境"},
		HumanReq: &workflow.HumanRequest{SessionID: sid},
	})
	if _, waiting := turnHost.EvalSessionLive(ctx, sid); !waiting || !turnHost.IsSessionBusy(ctx, sid) {
		t.Fatal("pending ask_user approval on parent session must mark waiting=true and block overlap")
	}
	if st := turnHost.InspectTaskSessions(ctx, []string{sid})[sid]; !st.WaitingApproval {
		t.Fatalf("InspectTaskSessions must report waiting=true for ask_user: %+v", st)
	}
}

type t01FailingOffscreenPreviewPage struct {
	*e2eFakePreviewPage
	captureErr error
}

func (p *t01FailingOffscreenPreviewPage) CapturePage() ([]byte, error) {
	return nil, p.captureErr
}

type t01PreviewCaptureDriver struct {
	failOffscreen bool
	captureErr    error
}

func (d *t01PreviewCaptureDriver) NewPreviewPage(_ context.Context, req deskweb.PageCreateRequest) (deskweb.PageHandle, error) {
	if !d.failOffscreen {
		// 模拟无原生 WebView 环境：返回 (nil, nil) 以触发无头静帧路径。
		return nil, nil
	}
	pg := new(mygo.Page)
	if req.OnBeforeLoad != nil {
		if err := req.OnBeforeLoad(pg); err != nil {
			return nil, err
		}
	}
	if req.OnFinishLoad != nil {
		select {
		case req.OnFinishLoad <- struct{}{}:
		default:
		}
	}
	return &t01FailingOffscreenPreviewPage{
		e2eFakePreviewPage: &e2eFakePreviewPage{binding: req.Binding, pg: pg},
		captureErr:         d.captureErr,
	}, nil
}

func (d *t01PreviewCaptureDriver) NewBrowserPage(_ context.Context, _ deskweb.BrowserPageCreateRequest) (deskweb.BrowserPageHandle, error) {
	return nil, deskweb.ErrDriverUnavailable
}
func (d *t01PreviewCaptureDriver) BrowserSession() *mygo.Session         { return nil }
func (d *t01PreviewCaptureDriver) SetCookie(deskweb.SyncCookie) error    { return nil }
func (d *t01PreviewCaptureDriver) DeleteCookie(deskweb.SyncCookie) error { return nil }
func (d *t01PreviewCaptureDriver) ClearSiteData() error                  { return nil }
func (d *t01PreviewCaptureDriver) Close()                                {}

// #122: 直测 capext_web_preview.go：缺剪贴板写入器拒报成功、正常写入合法 PNG、
// 以及临时离屏 WebView 抓图失败时回退缓存静帧 PNG。
func TestPreviewCopyFullPageWritesClipboardAndRejectsMissingWriter(t *testing.T) {
	h := newHarness(t)
	h.app.RT.BindDispatch(func(fn func()) { fn() })
	t.Cleanup(func() { h.app.RT.BindDispatch(func(fn func()) { h.updates <- fn }) })

	drv := &t01PreviewCaptureDriver{}
	svc := h.app.web.EnsureServiceWithDriver(drv)
	webHost := h.app.web

	lease := capext.WebLease{PluginID: webpreview.PluginID, InstanceGen: 1}
	svc.RegisterLease(deskweb.Lease{PluginID: webpreview.PluginID, InstanceGen: 1})

	snap, err := svc.PreviewStore().Upsert(deskweb.PreviewSnapshot{
		SessionID:  "sess-copy",
		Title:      "Copy Card",
		SourceKind: deskweb.SourceHTML,
		HTML:       "<div>copy</div>",
		Published:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	posterPNG := mustTestPNG(t, 32, 24)
	svc.PreviewHost().StorePoster(snap.ID, posterPNG)

	// 1. WriteClipboardImage 为 nil 时：严禁假报复制成功，必须返回明确错误。
	h.app.Host.WriteClipboardImage = nil
	if _, err := webHost.PreviewCapture(context.Background(), lease, pluginapi.WebPreviewCaptureRequest{
		SnapshotID: snap.ID, FullPage: true,
	}); err == nil {
		t.Fatal("缺少剪贴板写入器时 PreviewCapture(FullPage=true) 严禁返回成功")
	}

	// 2. 注入 WriteClipboardImage 后：必须真实写入合法 32x24 PNG 字节并返回 MediaRef。
	writtenCh := make(chan []byte, 4)
	h.app.Host.WriteClipboardImage = func(b []byte) error {
		writtenCh <- append([]byte(nil), b...)
		return nil
	}
	resp, err := webHost.PreviewCapture(context.Background(), lease, pluginapi.WebPreviewCaptureRequest{
		SnapshotID: snap.ID, FullPage: true,
	})
	if err != nil {
		t.Fatalf("注入剪贴板写入器后 PreviewCapture 失败：%v", err)
	}
	if resp.MediaRef == "" || resp.MIME != "image/png" || resp.Width != 32 || resp.Height != 24 {
		t.Fatalf("unexpected PreviewCapture response: %+v", resp)
	}
	gotPNG := <-writtenCh
	img, decErr := png.Decode(bytes.NewReader(gotPNG))
	if decErr != nil || img.Bounds().Dx() != 32 || img.Bounds().Dy() != 24 {
		t.Fatalf("写入剪贴板的 PNG 字节非法：err=%v bounds=%v", decErr, img.Bounds())
	}

	// 3. 静帧态临时离屏 WebView 抓图失败时，若已有缓存静帧 PNG 应安全回退而不报错。
	drv.failOffscreen = true
	drv.captureErr = errors.New("offscreen snapshot unavailable")
	gotFallback, fbErr := svc.PreviewHost().CaptureFullPagePNG(context.Background(), deskweb.Lease{PluginID: webpreview.PluginID, InstanceGen: 1}, snap.ID)
	if fbErr != nil || !bytes.Equal(gotFallback, posterPNG) {
		t.Fatalf("临时离屏抓图失败时应回退缓存静帧 PNG：err=%v len=%d", fbErr, len(gotFallback))
	}
	if _, err := webHost.PreviewCapture(context.Background(), lease, pluginapi.WebPreviewCaptureRequest{
		SnapshotID: snap.ID, FullPage: true,
	}); err != nil {
		t.Fatalf("临时离屏抓图失败时 PreviewCapture 应回退缓存静帧并写入剪贴板：err=%v", err)
	}
	if clipFallback := <-writtenCh; !bytes.Equal(clipFallback, posterPNG) {
		t.Fatalf("回退后写入剪贴板的字节应等于缓存静帧 PNG：gotLen=%d wantLen=%d", len(clipFallback), len(posterPNG))
	}
}

func drainTestUpdates(h *harness) {
	for {
		select {
		case fn := <-h.updates:
			fn()
		default:
			h.tester.Frame()
			return
		}
	}
}

// attachBrowserPluginForTitleParity 仅启用内置浏览器插件并复用完整 wirePluginRuntimeV2 生产接线，
// 先等 plume.browser 启动期目录变更回调落稳再接管运行态回调，隔离其余内置插件的异步 StartPane/OnCatalogChanged 噪声。
func attachBrowserPluginForTitleParity(t *testing.T, h *harness) *pluginruntime.Runtime {
	t.Helper()
	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return id == webbrowser.PluginID
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)

	browserReadyCatCh := make(chan struct{})
	var readyCatOnce sync.Once
	pluginRT.SetOnCatalogChangedCallback(func() {
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.ID == webbrowser.PluginID && e.Phase == "ready" {
				readyCatOnce.Do(func() { close(browserReadyCatCh) })
				return
			}
		}
	})
	if err := h.app.bootstrapBuiltinPlugins(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("bootstrapBuiltinPlugins 失败: %v", err)
	}
	h.applyUntil("等待 plume.browser 启动就绪并完成启动目录回调", func() bool {
		select {
		case <-browserReadyCatCh:
			return true
		default:
			return false
		}
	})
	unregV2, err := h.app.wirePluginRuntimeV2(pluginRT, h.app.RT.Data.Store)
	if err != nil {
		t.Fatalf("wirePluginRuntimeV2 失败: %v", err)
	}
	t.Cleanup(unregV2)
	drainTestUpdates(h)
	return pluginRT
}

// waitBrowserMountAndTitleSettled 同步等待浏览器原生挂载提交、commitPendingNativeMount 锁外 OnInvalidate 派发落稳及目标标题同步完成。
func waitBrowserMountAndTitleSettled(h *harness, browserKind, wantTitle string, pluginsBeforeMount uint64) {
	h.t.Helper()
	h.applyUntil("等待原生挂载、挂载域失效通知和初始面板标题同步完成", func() bool {
		h.tester.Frame()
		surfs := h.app.pluginUIMgr.ActiveNativeSurfaces(webbrowser.PluginID)
		if len(surfs) == 0 {
			return false
		}
		for _, surface := range surfs {
			if !surface.MountCommitted {
				return false
			}
		}
		if h.app.Signals.Signal(kit.DomainPlugins).Peek() <= pluginsBeforeMount {
			return false
		}
		meta, ok := h.app.pluginUIMgr.PanelMeta(0, browserKind)
		return ok && meta.HasTitle && strings.TrimSpace(meta.Title) == wantTitle
	})
	drainTestUpdates(h)
}

// #164: 验证浏览器标题与局部刷新仅通知 kit.DomainPanel，不广播 kit.DomainPlugins，
// 且空/重复标题零通知、后台标签变更不扰动外层面板域。
func TestOnPageTitleUpdatedNarrowsSignalsAndDeduplicates(t *testing.T) {
	h := newSplitE2EHarness(t)

	drv := newE2EFakeWebDriver(t)
	svc := h.app.web.EnsureServiceWithDriver(drv)
	pluginRT := attachBrowserPluginForTitleParity(t, h)
	h.settle()

	sess, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}
	sid := sess.ID
	h.app.CommitActiveSession(sid)
	drainTestUpdates(h)
	pluginsBeforeMount := h.app.Signals.Signal(kit.DomainPlugins).Peek()
	h.app.web.OpenBrowserPanel(sid)
	h.settle()

	lease := deskweb.Lease{PluginID: webbrowser.PluginID, InstanceGen: pluginRT.InstanceGen(webbrowser.PluginID)}
	svc.RegisterLease(lease)
	surfID := h.app.web.PanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID)

	t1Target, err := deskweb.ResolveTarget("https://example.com/one", deskweb.PolicyOptions{})
	if err != nil {
		t.Fatalf("ResolveTarget tab1: %v", err)
	}
	t2Target, err := deskweb.ResolveTarget("https://example.com/two", deskweb.PolicyOptions{})
	if err != nil {
		t.Fatalf("ResolveTarget tab2: %v", err)
	}
	tab1, _, err := svc.BrowserManager().OpenTabWithLease(context.Background(), lease, sid, surfID, t1Target, true, false)
	if err != nil {
		t.Fatalf("OpenTab tab1: %v", err)
	}
	tab2, _, err := svc.BrowserManager().OpenTabWithLease(context.Background(), lease, sid, surfID, t2Target, true, false)
	if err != nil {
		t.Fatalf("OpenTab tab2: %v", err)
	}
	browserKind := h.app.web.PanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID)
	// 首帧挂载完成会通过锁外 OnInvalidate 通知面板和插件域，采样前先确认挂载提交、失效通知与 tab2 标题同步全部落稳。
	waitBrowserMountAndTitleSettled(h, browserKind, tab2.URL, pluginsBeforeMount)

	panelSig := h.app.Signals.Signal(kit.DomainPanel)
	pluginsSig := h.app.Signals.Signal(kit.DomainPlugins)

	// 1. 活跃标签（tab2）元数据变化仅通知 kit.DomainPanel，严禁广播 kit.DomainPlugins。
	basePanel := panelSig.Peek()
	basePlugins := pluginsSig.Peek()
	h.app.web.NotifyBrowserPageMeta(sid, tab2.ID)
	drainTestUpdates(h)
	if panelSig.Peek() != basePanel+1 {
		t.Fatalf("活跃浏览器标签元数据更新应仅推进 1 次 kit.DomainPanel：got %d want %d", panelSig.Peek(), basePanel+1)
	}
	if pluginsSig.Peek() != basePlugins {
		t.Fatalf("浏览器活跃标签标题/元数据更新严禁广播 kit.DomainPlugins：%d -> %d", basePlugins, pluginsSig.Peek())
	}

	// 2. 后台非活跃标签（tab1）元数据变化不得打扰外层 kit.DomainPanel 或 kit.DomainPlugins。
	bgPanel := panelSig.Peek()
	bgPlugins := pluginsSig.Peek()
	h.app.web.NotifyBrowserPageMeta(sid, tab1.ID)
	drainTestUpdates(h)
	if panelSig.Peek() != bgPanel || pluginsSig.Peek() != bgPlugins {
		t.Fatalf("后台非活跃标签元数据变化不得通知 DomainPanel/DomainPlugins：panel %d->%d plugins %d->%d",
			bgPanel, panelSig.Peek(), bgPlugins, pluginsSig.Peek())
	}

	// 3. 活跃标签切换仅推进 kit.DomainPanel，严禁广播 kit.DomainPlugins。
	switchPanel := panelSig.Peek()
	switchPlugins := pluginsSig.Peek()
	if _, err := svc.BrowserManager().SwitchTab(sid, tab1.ID, false); err != nil {
		t.Fatalf("SwitchTab tab1: %v", err)
	}
	drainTestUpdates(h)
	if panelSig.Peek() <= switchPanel {
		t.Fatalf("活跃浏览器标签切换应通知 kit.DomainPanel：%d -> %d", switchPanel, panelSig.Peek())
	}
	if pluginsSig.Peek() != switchPlugins {
		t.Fatalf("浏览器标签切换严禁广播 kit.DomainPlugins：%d -> %d", switchPlugins, pluginsSig.Peek())
	}

	// 等待步骤 3 SwitchTab 触发的异步插件标题回写（tab1）落稳后再测手动 SetSlotTitle 去重，避免异步回调覆盖测试标题。
	h.applyUntil("等待 tab1 切换后插件标题同步落稳", func() bool {
		h.tester.Frame()
		meta, ok := h.app.pluginUIMgr.PanelMeta(0, browserKind)
		return ok && meta.HasTitle && strings.TrimSpace(meta.Title) == tab1.URL
	})
	drainTestUpdates(h)

	// 4. 通过宿主面板标题元数据更新（SetSlotTitle）验证：新标题仅刷 DomainPanel 不广播 DomainPlugins，
	// 相同标题（含空白变体）与空标题严格去重、零通知。
	beforeSetPanel := panelSig.Peek()
	beforeSetPlugins := pluginsSig.Peek()
	h.app.pluginUIMgr.SetSlotTitle(webbrowser.PluginID, webbrowser.PanelSlotID, "Docs Home")
	drainTestUpdates(h)
	if panelSig.Peek() <= beforeSetPanel {
		t.Fatalf("SetSlotTitle 变更标题应通知 kit.DomainPanel：%d -> %d", beforeSetPanel, panelSig.Peek())
	}
	if pluginsSig.Peek() != beforeSetPlugins {
		t.Fatalf("浏览器面板标题更新不得广播 kit.DomainPlugins：%d -> %d", beforeSetPlugins, pluginsSig.Peek())
	}

	dupPanel := panelSig.Peek()
	dupPlugins := pluginsSig.Peek()
	for _, dup := range []string{"Docs Home", "  Docs Home  "} {
		h.app.pluginUIMgr.SetSlotTitle(webbrowser.PluginID, webbrowser.PanelSlotID, dup)
	}
	drainTestUpdates(h)
	if panelSig.Peek() != dupPanel || pluginsSig.Peek() != dupPlugins {
		t.Fatalf("重复标题（含空白变体）必须零通知：panel %d->%d plugins %d->%d",
			dupPanel, panelSig.Peek(), dupPlugins, pluginsSig.Peek())
	}

	// 清除标题后再次传入空/纯空白标题亦必须零通知。
	h.app.pluginUIMgr.SetSlotTitle(webbrowser.PluginID, webbrowser.PanelSlotID, "")
	drainTestUpdates(h)
	emptyPanel := panelSig.Peek()
	emptyPlugins := pluginsSig.Peek()
	for _, empty := range []string{"", "   "} {
		h.app.pluginUIMgr.SetSlotTitle(webbrowser.PluginID, webbrowser.PanelSlotID, empty)
	}
	drainTestUpdates(h)
	if panelSig.Peek() != emptyPanel || pluginsSig.Peek() != emptyPlugins {
		t.Fatalf("空/空白标题重复提交必须零通知：panel %d->%d plugins %d->%d",
			emptyPanel, panelSig.Peek(), emptyPlugins, pluginsSig.Peek())
	}
}

// #165: 验证主面板关闭且无副窗时浏览器变更零域通知，存在独立弹出浏览器窗时仅通知 DomainPanel 不广播 DomainPlugins。
func TestOnPageTitleUpdatedRefreshesPopoutWindowWithoutDomainPlugins(t *testing.T) {
	h := newSplitE2EHarness(t)

	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow {
		return &fakePopoutWindow{opts: opts}
	}

	drv := newE2EFakeWebDriver(t)
	svc := h.app.web.EnsureServiceWithDriver(drv)
	pluginRT := attachBrowserPluginForTitleParity(t, h)
	h.settle()

	sess, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}
	sid := sess.ID
	h.app.CommitActiveSession(sid)

	lease := deskweb.Lease{PluginID: webbrowser.PluginID, InstanceGen: pluginRT.InstanceGen(webbrowser.PluginID)}
	svc.RegisterLease(lease)
	surfID := h.app.web.PanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID)

	target, err := deskweb.ResolveTarget("https://example.com/popout", deskweb.PolicyOptions{})
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	tab1, _, err := svc.BrowserManager().OpenTabWithLease(context.Background(), lease, sid, surfID, target, true, false)
	if err != nil {
		t.Fatalf("OpenTab: %v", err)
	}
	target2, _ := deskweb.ResolveTarget("https://example.com/popout-2", deskweb.PolicyOptions{})
	_, _, err = svc.BrowserManager().OpenTabWithLease(context.Background(), lease, sid, surfID, target2, true, false)
	if err != nil {
		t.Fatalf("OpenTab 2: %v", err)
	}
	h.settle()
	drainTestUpdates(h)

	panelSig := h.app.Signals.Signal(kit.DomainPanel)
	pluginsSig := h.app.Signals.Signal(kit.DomainPlugins)

	// 1. 主窗面板关闭且无副窗时：浏览器页面/标签变更不得触发 DomainPanel 或 DomainPlugins。
	if h.app.panelCtrl.IsPanelOpen() || len(deskwin.PopoutPanelWindows(&h.app.desktop.windows)) != 0 {
		t.Fatalf("前置条件应为面板关闭且无弹出窗：open=%v popouts=%d",
			h.app.panelCtrl.IsPanelOpen(), len(deskwin.PopoutPanelWindows(&h.app.desktop.windows)))
	}
	basePanel := panelSig.Peek()
	basePlugins := pluginsSig.Peek()
	if _, err := svc.BrowserManager().SwitchTab(sid, tab1.ID, false); err != nil {
		t.Fatalf("SwitchTab while closed: %v", err)
	}
	drainTestUpdates(h)
	if panelSig.Peek() != basePanel || pluginsSig.Peek() != basePlugins {
		t.Fatalf("closed panel without popout should not notify DomainPanel/DomainPlugins: panel %d->%d plugins %d->%d",
			basePanel, panelSig.Peek(), basePlugins, pluginsSig.Peek())
	}

	// 2. 弹出独立浏览器窗后（主面板关闭）：标签变更必须通知 DomainPanel 刷新弹出窗，且不广播 DomainPlugins。
	pluginsBeforeMount := pluginsSig.Peek()
	h.app.web.OpenBrowserPanel(sid)
	// 因为首次打开浏览器面板触发的原生挂载与初始标题同步也会通知 DomainPlugins，
	// 所以先等待主窗首帧挂载、锁外 OnInvalidate 与初始标题全部落稳并排空事件队列，再弹出副窗采样，避免异步挂载迟落污染断言窗口。
	waitBrowserMountAndTitleSettled(h, surfID, tab1.URL, pluginsBeforeMount)
	activeTab, ok := h.activePanelTab()
	if !ok {
		t.Fatal("expected active browser panel tab before popout")
	}
	deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, activeTab.ID)
	drainTestUpdates(h)
	if len(deskwin.PopoutPanelWindows(&h.app.desktop.windows)) != 1 || h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("弹出后应仅存 1 个副窗且主面板收起：popouts=%d open=%v",
			len(deskwin.PopoutPanelWindows(&h.app.desktop.windows)), h.app.panelCtrl.IsPanelOpen())
	}

	popPanel := panelSig.Peek()
	popPlugins := pluginsSig.Peek()
	if _, err := svc.BrowserManager().SwitchTab(sid, tab1.ID, false); err != nil {
		t.Fatalf("SwitchTab with popout: %v", err)
	}
	drainTestUpdates(h)
	if panelSig.Peek() <= popPanel {
		t.Fatalf("expected popout active tab change to notify DomainPanel: %d -> %d", popPanel, panelSig.Peek())
	}
	if pluginsSig.Peek() != popPlugins {
		t.Fatalf("popout update must not broadcast DomainPlugins: %d -> %d", popPlugins, pluginsSig.Peek())
	}
}

// #167: 验证独立弹出浏览器窗已存在时，更新标签标题并再次触发 openBrowserPanel 后补发 kit.DomainPanel，
// 驱动订阅 DomainPanel 的副窗标题栏原地刷新且不在主窗克隆重复标签。
func TestT1EnsureBrowserPopoutNotifiesPanelDomain(t *testing.T) {
	h := newSplitE2EHarness(t)

	var popouts []*fakePopoutWindow
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow {
		fw := &fakePopoutWindow{opts: opts}
		popouts = append(popouts, fw)
		return fw
	}

	attachBrowserPluginForTitleParity(t, h)
	h.settle()

	sess, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}
	sid := sess.ID
	h.app.CommitActiveSession(sid)

	h.app.web.OpenBrowserPanel(sid)
	h.settle()
	activeTab, ok := h.activePanelTab()
	if !ok {
		t.Fatal("打开浏览器面板后应存在激活标签")
	}
	h.app.pluginUIMgr.SetSlotTitle(webbrowser.PluginID, webbrowser.PanelSlotID, "Stale Popout Title")
	h.settle()
	deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, activeTab.ID)
	h.settle()
	pws := deskwin.PopoutPanelWindows(&h.app.desktop.windows)
	if len(pws) != 1 {
		t.Fatalf("期望弹出 1 个独立浏览器窗口，实际=%d", len(pws))
	}
	pw := pws[0]
	mZH := locales.In("zh-Hans")

	panelWatches := 0
	tt := ui.NewTester(func() {
		ui.Text(func() string {
			h.app.Signals.Watch(kit.DomainPanel)
			panelWatches++
			return h.app.panelCtrl.TabLabelFor(pw.TabRef, mZH)
		})
	}, 320, 80)
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("Stale Popout Title") {
		t.Fatalf("初始弹出窗标题未渲染：texts=%v", tt.Texts())
	}
	beforeWatches := panelWatches

	// 更新浏览器标签标题并再次调用 openBrowserPanel：应聚焦现有副窗、不克隆主面板标签，并发出 DomainPanel 驱动标题原地刷新。
	const wantTitle = "Example Guide"
	h.app.pluginUIMgr.SetSlotTitle(webbrowser.PluginID, webbrowser.PanelSlotID, wantTitle)
	h.app.web.OpenBrowserPanel(sid)
	h.settle()
	tt.Frame()

	if len(h.panelTabs()) != 0 {
		t.Fatalf("已有独立弹出浏览器窗时 openBrowserPanel 不得在主窗克隆重复标签：tabs=%d", len(h.panelTabs()))
	}
	if len(popouts) != 1 || popouts[0].focused < 1 {
		t.Fatalf("openBrowserPanel 应聚焦已有弹出窗：popouts=%d focused=%d", len(popouts), popouts[0].focused)
	}
	gotLabel := strings.TrimSpace(h.app.panelCtrl.TabLabelFor(pw.TabRef, mZH))
	if gotLabel != wantTitle {
		t.Fatalf("弹出窗标签标题应更新为 %q，实际=%q", wantTitle, gotLabel)
	}
	if panelWatches <= beforeWatches {
		t.Fatalf("更新弹出窗标题并触发 openBrowserPanel 后应发出 kit.DomainPanel 通知：watches %d -> %d", beforeWatches, panelWatches)
	}
	if !tt.HasText(wantTitle) {
		t.Fatalf("订阅 kit.DomainPanel 的标题视图未原位刷新为 %q，texts=%v", wantTitle, tt.Texts())
	}
}
