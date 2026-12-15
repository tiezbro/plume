// browser_multi_agent_migrate_test.go 回归验证多 Agent 并发协作引擎、草稿池原子过继、
// Agent 默认桌面视口升级、重定向循环熔断与加载失败状态记录。
package web

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/state/extensions/browserdata"
)

type spyMultiPage struct {
	sessionID   atomic.Value
	url         string
	title       string
	closed      atomic.Int32
	syncCount   atomic.Int32
	readCount   atomic.Int32
	probeCount  atomic.Int32
	probeResult QuickProbe
	actFn       func(ActRequest) (ActOutcome, error)
}

func newSpyMultiPage(sid, u, title string) *spyMultiPage {
	p := &spyMultiPage{url: u, title: title}
	p.sessionID.Store(sid)
	return p
}

func (p *spyMultiPage) Load(_ context.Context, target ResolvedTarget) error {
	p.url, p.title = target.URL, target.DisplayLabel
	return nil
}
func (p *spyMultiPage) URL() string                  { return p.url }
func (p *spyMultiPage) Title() string                { return p.title }
func (p *spyMultiPage) IsLoading() bool              { return false }
func (p *spyMultiPage) CanGoBack() bool              { return false }
func (p *spyMultiPage) CanGoForward() bool           { return false }
func (p *spyMultiPage) SetAgentMode(bool)            {}
func (p *spyMultiPage) SetSessionID(sid string)      { p.sessionID.Store(sid) }
func (p *spyMultiPage) SyncAgentLock(AgentLockState) { p.syncCount.Add(1) }
func (p *spyMultiPage) ReadSnapshot(_ context.Context, _ PageReadRequest) (PageSnapshot, error) {
	p.readCount.Add(1)
	return PageSnapshot{URL: p.url, Title: p.title, Text: "stable body text", TotalChars: 16}, nil
}
func (p *spyMultiPage) Act(_ context.Context, req ActRequest) (ActOutcome, error) {
	if p.actFn != nil {
		return p.actFn(req)
	}
	return ActOutcome{OK: true}, nil
}
func (p *spyMultiPage) SetViewport(_ context.Context, _ ViewportSpec) error { return nil }
func (p *spyMultiPage) Screenshot(_ context.Context) (ScreenshotResult, error) {
	return ScreenshotResult{}, nil
}
func (p *spyMultiPage) Close() { p.closed.Add(1) }
func (p *spyMultiPage) ProbeStable(_ context.Context) (QuickProbe, bool) {
	p.probeCount.Add(1)
	return p.probeResult, true
}

type spyMultiDriver struct {
	mu      sync.Mutex
	pages   map[string]*spyMultiPage
	created []*spyMultiPage
	factory func(tabID string, target ResolvedTarget) *spyMultiPage
}

func newSpyMultiDriver() *spyMultiDriver {
	return &spyMultiDriver{pages: map[string]*spyMultiPage{}}
}

func (d *spyMultiDriver) NewPreviewPage(context.Context, PageCreateRequest) (PageHandle, error) {
	return nil, ErrDriverUnavailable
}
func (d *spyMultiDriver) NewBrowserPage(_ context.Context, req BrowserPageCreateRequest) (BrowserPageHandle, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var pg *spyMultiPage
	if d.factory != nil {
		pg = d.factory(req.Binding.ResourceID, req.Target)
	} else {
		pg = newSpyMultiPage(req.Binding.SessionID, req.Target.URL, req.Target.DisplayLabel)
	}
	d.pages[req.Binding.ResourceID] = pg
	d.created = append(d.created, pg)
	return pg, nil
}
func (d *spyMultiDriver) BrowserSession() *mygo.Session { return nil }
func (d *spyMultiDriver) SetCookie(SyncCookie) error    { return nil }
func (d *spyMultiDriver) DeleteCookie(SyncCookie) error { return nil }
func (d *spyMultiDriver) ClearSiteData() error          { return nil }
func (d *spyMultiDriver) Close()                        {}

func TestMultiAgentPoolSharingParallelAndChildLifecycle(t *testing.T) {
	drv := newSpyMultiDriver()
	mgr := NewBrowserManager(nil, drv, nil)
	mgr.SetSessionPoolResolver(func(sid string) (string, AgentActor) {
		switch sid {
		case "child-a":
			return "sess-root", AgentActor{ID: "child-a", Label: "调研员 A"}
		case "child-b":
			return "sess-root", AgentActor{ID: "child-b", Label: "测试员 B"}
		default:
			return sid, AgentActor{ID: sid, Label: "主 Agent"}
		}
	})

	t1, err := mgr.PrepareOpenTabForActor(Lease{}, "child-a", "", AgentActor{ID: "child-a", Label: "调研员 A"}, ResolvedTarget{URL: "https://docs.example.com/a", DisplayLabel: "Docs A"}, false, true)
	if err != nil {
		t.Fatalf("child-a open failed: %v", err)
	}
	mgr.SetTabAgentLock("child-a", t1.Info.ID, AgentActor{ID: "child-a", Label: "调研员 A"}, "点击文档", 1, 2)

	t2, err := mgr.PrepareOpenTabForActor(Lease{}, "child-b", "", AgentActor{ID: "child-b", Label: "测试员 B"}, ResolvedTarget{URL: "https://app.example.com/b", DisplayLabel: "App B"}, false, true)
	if err != nil {
		t.Fatalf("child-b open failed: %v", err)
	}
	if t2.Info.ID == t1.Info.ID {
		t.Fatalf("不同 Agent 打开不同 URL 时不应覆盖对方正在操作的标签页：t1=%s t2=%s", t1.Info.ID, t2.Info.ID)
	}
	mgr.SetTabAgentLock("child-b", t2.Info.ID, AgentActor{ID: "child-b", Label: "测试员 B"}, "点击按钮", 1, 1)

	mgr.ApproveOrigin("sess-root", "https://docs.example.com")
	if !mgr.IsOriginApproved("child-a", "https://docs.example.com") || !mgr.IsOriginApproved("child-b", "https://docs.example.com") {
		t.Fatalf("同池子 Agent 应共享父会话的站点审批")
	}
	if mgr.IsOriginApproved("sess-other", "https://docs.example.com") {
		t.Fatalf("跨独立主会话不得泄漏站点审批")
	}

	mgr.OnTurnFinished("child-a")
	if st1 := mgr.TabLockState("sess-root", t1.Info.ID); st1.Locked {
		t.Fatalf("child-a 结束后 t1 应已解锁：%+v", st1)
	}
	if st2 := mgr.TabLockState("sess-root", t2.Info.ID); !st2.Locked || st2.AgentID != "child-b" {
		t.Fatalf("child-a 结束不应误解锁 child-b 的 t2：%+v", st2)
	}

	// 删除子会话仅释放该子 Agent 租约，绝不误删父池标签。
	mgr.OnSessionDeleted("child-b")
	if st2 := mgr.TabLockState("sess-root", t2.Info.ID); st2.Locked {
		t.Fatalf("child-b 删除后 t2 应解锁：%+v", st2)
	}
	if tabs := mgr.ListTabs("sess-root"); len(tabs) != 2 {
		t.Fatalf("删除子会话不应误删父池标签，实际剩余 %d", len(tabs))
	}
}

func TestMultiAgentSameTabSerialGateCancelAndIncrementalQuickProbe(t *testing.T) {
	drv := newSpyMultiDriver()
	mgr := NewBrowserManager(nil, drv, nil)

	tab, err := mgr.PrepareOpenTabForActor(Lease{}, "sess-collab", "", AgentActor{ID: "agent-1"}, ResolvedTarget{URL: "https://collab.example.com", DisplayLabel: "Collab"}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	tabSame, err := mgr.PrepareOpenTabForActor(Lease{}, "sess-collab", "", AgentActor{ID: "agent-2"}, ResolvedTarget{URL: "https://collab.example.com", DisplayLabel: "Collab"}, false, true)
	if err != nil || tabSame.Info.ID != tab.Info.ID {
		t.Fatalf("同 URL 协作应复用同一标签页：tab=%s tabSame=%s err=%v", tab.Info.ID, tabSame.Info.ID, err)
	}

	a1, a2, a3 := AgentActor{ID: "agent-1", Label: "A1"}, AgentActor{ID: "agent-2", Label: "A2"}, AgentActor{ID: "agent-3", Label: "A3"}
	rel1, err := mgr.AcquireTabOp(context.Background(), "sess-collab", tab.Info.ID, a1, "填写表单", 1, 2, true)
	if err != nil {
		t.Fatal(err)
	}
	a2Acquired := make(chan func(), 1)
	go func() {
		rel2, err2 := mgr.AcquireTabOp(context.Background(), "sess-collab", tab.Info.ID, a2, "校验提交", 1, 1, true)
		if err2 == nil {
			a2Acquired <- rel2
		}
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		st := mgr.TabLockState("sess-collab", tab.Info.ID)
		if st.ActiveCount == 2 && st.QueuedCount == 1 && st.AgentID == "agent-1" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st := mgr.TabLockState("sess-collab", tab.Info.ID); st.ActiveCount != 2 || st.QueuedCount != 1 {
		t.Fatalf("期望 agent-1 执行中 + agent-2 排队中，实际 %+v", st)
	}

	ctx3, cancel3 := context.WithTimeout(context.Background(), 35*time.Millisecond)
	defer cancel3()
	if _, err3 := mgr.AcquireTabOp(ctx3, "sess-collab", tab.Info.ID, a3, "等待超时", 1, 1, true); err3 == nil {
		t.Fatal("agent-3 应因超时取消失败")
	}
	if entries := mgr.ActiveAgentSessions("sess-collab"); len(entries) != 2 {
		t.Fatalf("agent-3 取消后剩余应为 2 个 Agent，实际 %d", len(entries))
	}

	mgr.SetTabAgentThinking("sess-collab", tab.Info.ID, a1)
	rel1()
	var rel2 func()
	select {
	case rel2 = <-a2Acquired:
	case <-time.After(time.Second):
		t.Fatal("agent-2 未及时接棒")
	}
	mgr.ReleaseTabAgentLock("sess-collab", tab.Info.ID, a1.ID, "done")
	rel2()
	mgr.ReleaseTabAgentLock("sess-collab", tab.Info.ID, a2.ID, "done")
	if st := mgr.TabLockState("sess-collab", tab.Info.ID); st.Locked {
		t.Fatalf("全部释放后应解锁：%+v", st)
	}

	// 12 页 Per-Tab 增量推送去重 + QuickProbePage 轻探针校验
	var tabIDs []string
	for i := range 12 {
		info, _, oErr := mgr.OpenTab(context.Background(), "sess-perf", ResolvedTarget{
			URL: fmt.Sprintf("https://perf.example.com/p%d", i), DisplayLabel: fmt.Sprintf("P%d", i),
		}, true, false)
		if oErr != nil {
			t.Fatal(oErr)
		}
		tabIDs = append(tabIDs, info.ID)
	}
	targetID := tabIDs[3]
	for range 5 {
		mgr.SetTabAgentLock("sess-perf", targetID, AgentActor{ID: "fast"}, "检查卡片", 1, 3)
	}
	for id, pg := range drv.pages {
		if id == targetID && pg.syncCount.Load() != 1 {
			t.Fatalf("目标标签页同状态重复锁定应 diff 去重仅同步 1 次，实际 %d", pg.syncCount.Load())
		}
		if id != targetID && id != tab.Info.ID && pg.syncCount.Load() != 0 {
			t.Fatalf("无关标签页 %s 不应收到任何锁态广播，实际 %d", id, pg.syncCount.Load())
		}
	}
	pg := drv.pages[targetID]
	pg.probeResult = QuickProbe{ReadyState: "complete", URL: pg.url, Title: pg.title, BodyKids: 12, TextLen: 1280}
	pg.readCount.Store(0)
	pg.probeCount.Store(0)
	if _, err := mgr.WaitStable(context.Background(), pg, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if pg.probeCount.Load() < 2 || pg.readCount.Load() != 1 {
		t.Fatalf("QuickProbePage 期望 probe>=2 read==1，实际 probe=%d read=%d", pg.probeCount.Load(), pg.readCount.Load())
	}
}

func TestMigrateSessionDefaultViewportAndRedirectLoopBreaker(t *testing.T) {
	drv := newSpyMultiDriver()
	mgr := NewBrowserManager(nil, drv, NewBrowserSettingsStore(""))

	// 1. 用户开页与 Agent 复用/新建默认均遵循自适应 responsive 视口，仅显式请求时切 desktop 1280×800。
	userTab, _, err := mgr.OpenTab(context.Background(), "", ResolvedTarget{
		Kind: TargetHTTP, URL: "https://github.com/", DisplayLabel: "GitHub",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if userTab.Viewport.Preset != ViewportResponsive {
		t.Fatalf("用户开页应保持 responsive，实际 %+v", userTab.Viewport)
	}
	mgr.ApproveOrigin("", "https://github.com")
	origHandle := drv.created[0]

	if !mgr.MigrateSession("", "sess-new-1") {
		t.Fatal("MigrateSession 应返回 true")
	}
	if len(mgr.ListTabs("")) != 0 {
		t.Fatal("旧草稿池应已清空")
	}
	migrated := mgr.ListTabs("sess-new-1")
	if len(migrated) != 1 || migrated[0].ID != userTab.ID || migrated[0].SessionID != "sess-new-1" {
		t.Fatalf("新会话未完整承接草稿标签：%+v", migrated)
	}
	if origHandle.closed.Load() != 0 {
		t.Fatalf("草稿过继严禁销毁句柄，closed=%d", origHandle.closed.Load())
	}
	if gotSID, _ := origHandle.sessionID.Load().(string); gotSID != "sess-new-1" {
		t.Fatalf("句柄 sessionID 未更新：%q", gotSID)
	}
	if !mgr.IsOriginApproved("sess-new-1", "https://github.com") || mgr.IsOriginApproved("", "https://github.com") {
		t.Fatal("站点审批白名单迁移结果不符预期")
	}

	reused, err := mgr.PrepareOpenTab("sess-new-1", ResolvedTarget{
		Kind: TargetHTTP, URL: "https://github.com/", DisplayLabel: "GitHub",
	}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if reused.Info.Viewport.Preset != ViewportResponsive {
		t.Fatalf("Agent 复用 responsive 旧标签应保持自适应视口避免窄栏强制缩放，实际 %+v", reused.Info.Viewport)
	}
	// 显式请求桌面视口后应切换为 desktop 1280×800，且后续 Agent 复用继续保持显式设定。
	desktopTab, err := mgr.UpdateViewport(context.Background(), "sess-new-1", reused.Info.ID, ViewportSpec{Preset: ViewportDesktop}, true)
	if err != nil {
		t.Fatal(err)
	}
	if desktopTab.Viewport.Preset != ViewportDesktop || desktopTab.Viewport.Width != 1280 || desktopTab.Viewport.Height != 800 {
		t.Fatalf("显式切桌面视口应为 desktop 1280×800，实际 %+v", desktopTab.Viewport)
	}
	reusedDesktop, err := mgr.PrepareOpenTab("sess-new-1", ResolvedTarget{
		Kind: TargetHTTP, URL: "https://github.com/", DisplayLabel: "GitHub",
	}, false, true)
	if err != nil || reusedDesktop.Info.Viewport.Preset != ViewportDesktop {
		t.Fatalf("显式设置 desktop 后复用应保持 desktop，实际 %+v err=%v", reusedDesktop.Info.Viewport, err)
	}

	// 2. 重定向死循环熔断与加载失败记录
	bp := newBrowserPage(nil, nil, PageBinding{SessionID: "sess-loop", ResourceID: "tab-loop"}, nil, "https://example.com/start", "Start", PolicyOptions{}, false)
	base := time.Now()
	for i := range browserdata.RedirectLoopThreshold - 1 {
		allow, tripped, _ := bp.evaluateWillNavigate("https://example.com/404", false, base.Add(time.Duration(i)*100*time.Millisecond))
		if !allow || tripped {
			t.Fatalf("第 %d 次导航不应提前熔断", i+1)
		}
	}
	if allow, tripped, _ := bp.evaluateWillNavigate("https://example.com/404", false, base.Add(900*time.Millisecond)); allow || !tripped {
		t.Fatalf("第 %d 次自动导航应触发循环熔断", browserdata.RedirectLoopThreshold)
	}
	if blocked, _ := bp.RedirectLoopState(); !blocked || bp.IsLoading() {
		t.Fatalf("熔断后 RedirectLoopState 应为 true 且 loading 为 false")
	}
	if allow, tripped, _ := bp.evaluateWillNavigate("https://example.com/home", true, base.Add(time.Second)); !allow || tripped {
		t.Fatal("用户主动导航应放行并复位熔断")
	}
	bp.recordLoadFailure(&mygo.LoadError{URL: "https://example.com/home", Code: -999, Description: "cancelled"})
	if msg, _ := bp.LoadErrorState(); msg != "" {
		t.Fatalf("-999 取消错误不应记录为错误页：%q", msg)
	}
	bp.recordLoadFailure(&mygo.LoadError{URL: "https://example.com/down", Code: -1004, Description: "Could not connect"})
	if msg, u := bp.LoadErrorState(); msg == "" || u != "https://example.com/down" {
		t.Fatalf("加载失败状态未记录：msg=%q url=%q", msg, u)
	}
}
