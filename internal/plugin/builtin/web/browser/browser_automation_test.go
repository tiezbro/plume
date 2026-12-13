// browser_automation_test.go 验证内置浏览器 Agent 独占锁定 5 类自动解锁路径、批量 steps 流水线、wait_for 轮询与敏感字段脱敏。
package browser

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/core/agent"
)

type lockSyncFakePage struct {
	fakePage
	lockMu      sync.Mutex
	lockLog     []AgentLockState
	waitHits    atomic.Int32
	waitNeed    int32
	occludeAt   string
	mayNavDelay time.Duration
}

func (p *lockSyncFakePage) SyncAgentLock(st AgentLockState) {
	p.lockMu.Lock()
	p.lockLog = append(p.lockLog, st)
	p.lockMu.Unlock()
}

func (p *lockSyncFakePage) lastLock() (AgentLockState, bool) {
	p.lockMu.Lock()
	defer p.lockMu.Unlock()
	if len(p.lockLog) == 0 {
		return AgentLockState{}, false
	}
	return p.lockLog[len(p.lockLog)-1], true
}

func (p *lockSyncFakePage) Act(ctx context.Context, req ActRequest) (ActOutcome, error) {
	if req.Action == "wait_for" {
		n := p.waitHits.Add(1)
		if n >= p.waitNeed {
			return ActOutcome{OK: true, Message: "condition satisfied"}, nil
		}
		return ActOutcome{OK: false, Message: "still waiting"}, nil
	}
	if req.Action == "click" && p.occludeAt != "" && req.Selector == p.occludeAt {
		return ActOutcome{OK: false, Occluded: true, OccludedBy: "div.modal", OccludedSelector: "div.modal"}, nil
	}
	if req.Action == "click" {
		p.mu.Lock()
		delay := p.mayNavDelay
		p.mayNavDelay = 0
		p.mu.Unlock()
		if delay > 0 {
			go func() {
				time.Sleep(delay)
				p.mu.Lock()
				p.loading = true
				p.url = "https://example.com/async-nav"
				p.mu.Unlock()
			}()
			return ActOutcome{OK: true, Message: "clicked link", MayNavigate: true}, nil
		}
	}
	return p.fakePage.Act(ctx, req)
}

type lockSyncFakeDriver struct {
	mu    sync.Mutex
	pages map[string]*lockSyncFakePage
	wall  WallSignals
}

func (d *lockSyncFakeDriver) NewPage(_ context.Context, _, tabID string, target ResolvedTarget) (PageHandle, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pages == nil {
		d.pages = map[string]*lockSyncFakePage{}
	}
	pg := &lockSyncFakePage{
		fakePage: fakePage{
			url:         target.URL,
			title:       target.DisplayLabel,
			fullText:    "ready page body",
			wallSignals: d.wall,
		},
		waitNeed: 2,
	}
	d.pages[tabID] = pg
	return pg, nil
}

func newAutomationToolContext(sid string) *agent.ToolContext {
	return &agent.ToolContext{
		SessionID:  sid,
		TurnID:     "turn-auto-1",
		Permission: agent.PermissionFull,
	}
}

func TestAgentLockLifecycleAndFiveAutoUnlockPaths(t *testing.T) {
	drv := &lockSyncFakeDriver{}
	mgr := NewManager(drv, NewSettingsStore(t.TempDir()))
	mgr.stableWaitFn = func(ctx context.Context, h PageHandle, _ time.Duration) (PageSnapshot, error) {
		return h.ReadSnapshot(ctx, PageReadRequest{MaxChars: DefaultReadChars})
	}
	tools, _ := NewTools(mgr, ToolOptions{})
	var openT, actT agent.Tool
	for _, tl := range tools {
		switch tl.Definition().Name {
		case ToolOpen:
			openT = tl
		case ToolAct:
			actT = tl
		}
	}
	tc := newAutomationToolContext("sess-lock")

	// 1) browser_open 成功后进入锁态并柔切至思考态（等待模型决定下一步），OnTurnFinished 正常完成时必须自动解锁。
	out := openT.Execute(context.Background(), tc, json.RawMessage(`{"url":"https://example.com"}`))
	if out.IsError {
		t.Fatalf("open failed: %s", out.Content)
	}
	if lk := mgr.AgentLock("sess-lock"); !lk.Locked || lk.TabID == "" || lk.Phase != LockPhaseThinking {
		t.Fatalf("expected session locked in thinking phase after browser_open, got %+v", lk)
	}
	if lk := mgr.SetAgentLock("sess-lock", "", "点击提交", 1, 2); !lk.Locked || lk.Phase != LockPhaseActing {
		t.Fatalf("expected SetAgentLock in acting phase, got %+v", lk)
	}
	mgr.OnTurnFinished("sess-lock")
	if lk := mgr.AgentLock("sess-lock"); lk.Locked {
		t.Fatalf("expected OnTurnFinished to release lock, got %+v", lk)
	}
	for _, pg := range drv.pages {
		if last, ok := pg.lastLock(); !ok || last.Locked {
			t.Fatalf("expected SyncAgentLock(false) pushed on turn finish, got ok=%v st=%+v", ok, last)
		}
	}

	// 2) 遇到登录墙（wall: sign-in）时自动临时解锁，允许用户接管输入。
	drv.mu.Lock()
	drv.wall = WallSignals{
		URL: "https://example.com/login",
		Inputs: []WallInputSignal{
			{Type: "password", Name: "pwd", Visible: true},
		},
	}
	drv.mu.Unlock()
	out = openT.Execute(context.Background(), tc, json.RawMessage(`{"url":"https://example.com/login","newTab":true}`))
	if out.IsError {
		t.Fatalf("open login failed: %s", out.Content)
	}
	if !strings.Contains(out.Content, `"wall":"sign-in"`) {
		t.Fatalf("expected sign-in wall signal, got %s", out.Content)
	}
	if lk := mgr.AgentLock("sess-lock"); lk.Locked {
		t.Fatalf("expected sign-in wall to auto-unlock browser, got %+v", lk)
	}
	drv.mu.Lock()
	drv.wall = WallSignals{}
	drv.mu.Unlock()

	// 3) 上下文取消（用户停止）时立即释放锁态。
	mgr.SetAgentLock("sess-lock", "", "点击按钮", 0, 0)
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	actOut := actT.Execute(cctx, tc, json.RawMessage(`{"action":"click","selector":"#go"}`))
	if !actOut.IsError {
		t.Fatalf("expected cancelled act to fail")
	}
	if lk := mgr.AgentLock("sess-lock"); lk.Locked {
		t.Fatalf("expected cancelled context to release lock, got %+v", lk)
	}

	// 4) 关闭锁定标签页时自动解锁。
	tabs := mgr.ListTabs("sess-lock")
	if len(tabs) == 0 {
		t.Fatal("expected tabs")
	}
	mgr.SetAgentLock("sess-lock", tabs[0].ID, "输入搜索词", 0, 0)
	if err := mgr.CloseTab("sess-lock", tabs[0].ID); err != nil {
		t.Fatalf("CloseTab failed: %v", err)
	}
	if lk := mgr.AgentLock("sess-lock"); lk.Locked {
		t.Fatalf("expected closing locked tab to release lock, got %+v", lk)
	}

	// 5) 删除会话与 CloseAll 均彻底清空锁态。
	mgr.SetAgentLock("sess-lock", "", "滚动页面", 0, 0)
	mgr.OnSessionDeleted("sess-lock")
	if lk := mgr.AgentLock("sess-lock"); lk.Locked {
		t.Fatalf("expected OnSessionDeleted to clear lock, got %+v", lk)
	}
	mgr.SetAgentLock("sess-2", "", "点击菜单", 0, 0)
	mgr.CloseAll()
	if lk := mgr.AgentLock("sess-2"); lk.Locked {
		t.Fatalf("expected CloseAll to clear all locks, got %+v", lk)
	}
}

func TestBatchStepsExecutionShortCircuitWaitForAndRedaction(t *testing.T) {
	drv := &lockSyncFakeDriver{}
	mgr := NewManager(drv, NewSettingsStore(t.TempDir()))
	mgr.stableWaitFn = func(ctx context.Context, h PageHandle, _ time.Duration) (PageSnapshot, error) {
		return h.ReadSnapshot(ctx, PageReadRequest{MaxChars: DefaultReadChars})
	}
	var activityCount atomic.Int32
	tools, _ := NewTools(mgr, ToolOptions{
		OnAgentActivity: func(_, _, _ string) { activityCount.Add(1) },
	})
	var openT, actT agent.Tool
	for _, tl := range tools {
		switch tl.Definition().Name {
		case ToolOpen:
			openT = tl
		case ToolAct:
			actT = tl
		}
	}
	tc := newAutomationToolContext("sess-batch")
	if out := openT.Execute(context.Background(), tc, json.RawMessage(`{"url":"https://example.com"}`)); out.IsError {
		t.Fatalf("open failed: %s", out.Content)
	}

	// 成功执行 4 步流水线（含 type / move / wait_for / drag + read）。
	batchReq := `{
		"steps": [
			{"action":"type","selector":"#q","text":"plume","label":"搜索框"},
			{"action":"move","selector":"#submit","label":"提交按钮"},
			{"action":"wait_for","selector":"#results","timeoutMs":1500,"label":"搜索结果"},
			{"action":"drag","selector":"#slider","toX":200,"toY":10,"label":"滑块"}
		],
		"read": true
	}`
	out := actT.Execute(context.Background(), tc, json.RawMessage(batchReq))
	if out.IsError {
		t.Fatalf("batch steps failed: %s", out.Content)
	}
	if activityCount.Load() < 4 {
		t.Fatalf("expected OnAgentActivity called per step, got %d", activityCount.Load())
	}

	// 中途遮挡失败立即停步，返回 completedSteps=1, failedStep=1 且绝不执行第 3 步。
	for _, pg := range drv.pages {
		pg.occludeAt = "#blocked-btn"
	}
	failReq := `{
		"steps": [
			{"action":"hover","selector":"#nav"},
			{"action":"click","selector":"#blocked-btn"},
			{"action":"click","selector":"#never-reached"}
		]
	}`
	failOut := actT.Execute(context.Background(), tc, json.RawMessage(failReq))
	if !failOut.IsError {
		t.Fatalf("expected occluded batch step to fail")
	}
	var failBody map[string]any
	if err := json.Unmarshal([]byte(failOut.Content), &failBody); err != nil {
		t.Fatalf("unmarshal fail payload: %v", err)
	}
	if got := int(failBody["completedSteps"].(float64)); got != 1 {
		t.Fatalf("expected completedSteps=1, got %d", got)
	}
	if got := int(failBody["failedStep"].(float64)); got != 1 {
		t.Fatalf("expected failedStep=1, got %d", got)
	}
	for _, pg := range drv.pages {
		pg.mu.Lock()
		acts := append([]ActRequest(nil), pg.acts...)
		pg.mu.Unlock()
		for _, a := range acts {
			if a.Selector == "#never-reached" {
				t.Fatal("step after occluded failure must NOT execute")
			}
		}
	}

	// 密码敏感字段描述不得包含明文。
	lbl := DescribeActLabel(ActRequest{Action: "type", Selector: "input[type=password]", Text: "s3cr3t!"})
	if strings.Contains(lbl, "s3cr3t") || !strings.Contains(lbl, "敏感") {
		t.Fatalf("expected password act label redacted, got %q", lbl)
	}
}

func TestBrowserRefsNavSettleCustomViewportAndDefaultZoom(t *testing.T) {
	// 1) 自定义视口归一化、范围钳位与设置页 DefaultZoom 默认缩放生效。
	if got := NormalizeViewport(ViewportSpec{Width: 1024, Height: 768}); got.Preset != ViewportCustom || got.Width != 1024 || got.Height != 768 {
		t.Fatalf("expected custom viewport inferred from dimensions, got %+v", got)
	}
	if got := NormalizeViewport(ViewportSpec{Preset: ViewportCustom, Width: 100, Height: 9999}); got.Width != MinCustomViewportWidth || got.Height != MaxCustomViewportHeight {
		t.Fatalf("expected custom viewport clamped to bounds, got %+v", got)
	}
	if got := NormalizeViewport(ViewportSpec{Preset: ViewportResponsive, Width: 1024, Height: 768}); got.Preset != ViewportResponsive || got.Width != 0 || got.Height != 0 {
		t.Fatalf("expected responsive preset to clear custom dimensions, got %+v", got)
	}

	dir := t.TempDir()
	store := NewSettingsStore(dir)
	if _, err := store.Update(func(s *Settings) { s.DefaultZoom = 1.25 }); err != nil {
		t.Fatalf("update DefaultZoom failed: %v", err)
	}
	reloaded := NewSettingsStore(dir)
	if got := reloaded.Get().DefaultZoom; got != 1.25 {
		t.Fatalf("expected persisted DefaultZoom=1.25, got %v", got)
	}
	if clamped := (Settings{DefaultZoom: 5.0}).Normalize().DefaultZoom; clamped != 2.0 {
		t.Fatalf("expected DefaultZoom clamped to 2.0, got %v", clamped)
	}

	// 2) 新建标签页自动套用 DefaultZoom，并通过 SetViewport 推送到底层页面。
	drv := &lockSyncFakeDriver{}
	mgr := NewManager(drv, reloaded)
	var settleCalls atomic.Int32
	mgr.stableWaitFn = func(ctx context.Context, h PageHandle, _ time.Duration) (PageSnapshot, error) {
		settleCalls.Add(1)
		return h.ReadSnapshot(ctx, PageReadRequest{MaxChars: DefaultReadChars})
	}
	tools, _ := NewTools(mgr, ToolOptions{})
	var openT, actT, vpT agent.Tool
	for _, tl := range tools {
		switch tl.Definition().Name {
		case ToolOpen:
			openT = tl
		case ToolAct:
			actT = tl
		case ToolViewport:
			vpT = tl
		}
	}
	tc := newAutomationToolContext("sess-64")
	out := openT.Execute(context.Background(), tc, json.RawMessage(`{"url":"https://example.com/start"}`))
	if out.IsError {
		t.Fatalf("open failed: %s", out.Content)
	}
	tabs := mgr.ListTabs("sess-64")
	if len(tabs) != 1 || tabs[0].Viewport.Zoom != 1.25 {
		t.Fatalf("expected new tab to inherit DefaultZoom=1.25, got %+v", tabs)
	}
	pg := drv.pages[tabs[0].ID]
	pg.mu.Lock()
	gotAppliedZoom := pg.viewport.Zoom
	pg.mu.Unlock()
	if gotAppliedZoom != 1.25 {
		t.Fatalf("expected SetViewport called with DefaultZoom=1.25, got %v", gotAppliedZoom)
	}

	// 3) 短引用 ref / toRef 透传、wait_for(ref) 与 DescribeActLabel 回退。
	if lbl := DescribeActLabel(ActRequest{Action: "click", Ref: "e3"}); !strings.Contains(lbl, "e3") {
		t.Fatalf("expected DescribeActLabel to fall back to ref, got %q", lbl)
	}
	refSteps := `{"steps":[
		{"action":"click","ref":"e1"},
		{"action":"drag","ref":"e2","toRef":"e5"},
		{"action":"wait_for","ref":"e6","timeoutMs":1000}
	]}`
	beforeSettle := settleCalls.Load()
	if refOut := actT.Execute(context.Background(), tc, json.RawMessage(refSteps)); refOut.IsError {
		t.Fatalf("ref steps failed: %s", refOut.Content)
	}
	if settleCalls.Load() != beforeSettle {
		t.Fatalf("non-navigating click/drag/wait_for must NOT trigger extra WaitStable, before=%d after=%d", beforeSettle, settleCalls.Load())
	}
	pg.mu.Lock()
	recorded := append([]ActRequest(nil), pg.acts...)
	pg.mu.Unlock()
	if len(recorded) < 2 || recorded[0].Ref != "e1" || recorded[1].Ref != "e2" || recorded[1].ToRef != "e5" {
		t.Fatalf("expected ref/toRef forwarded to PageHandle.Act, got %+v", recorded)
	}

	// 4) back / forward / reload 与触发换页的 click 均自动触发 WaitStable。
	for _, navAct := range []string{"back", "forward", "reload"} {
		prev := settleCalls.Load()
		navOut := actT.Execute(context.Background(), tc, json.RawMessage(`{"action":"`+navAct+`"}`))
		if navOut.IsError {
			t.Fatalf("%s failed: %s", navAct, navOut.Content)
		}
		if settleCalls.Load() != prev+1 {
			t.Fatalf("expected %s to call WaitStable once, delta=%d", navAct, settleCalls.Load()-prev)
		}
	}

	// 模拟 click 触发页面跳转（URL 变更并命中登录墙）：必须触发 WaitStable 并自动解锁。
	pg.mu.Lock()
	pg.loading = true
	pg.url = "https://example.com/after-click"
	pg.wallSignals = WallSignals{URL: "https://example.com/after-click", Inputs: []WallInputSignal{{Type: "password", Visible: true}}}
	pg.mu.Unlock()
	prev := settleCalls.Load()
	if clickOut := actT.Execute(context.Background(), tc, json.RawMessage(`{"action":"click","ref":"e9"}`)); clickOut.IsError {
		t.Fatalf("navigating click failed: %s", clickOut.Content)
	}
	if settleCalls.Load() != prev+1 {
		t.Fatalf("expected navigating click to call WaitStable, delta=%d", settleCalls.Load()-prev)
	}
	if lk := mgr.AgentLock("sess-64"); lk.Locked {
		t.Fatalf("expected wall on settled navigation page to unlock agent lock, got %+v", lk)
	}

	// 5) browser_viewport 支持 custom 预设与自定义宽高；省略 zoom 时保留当前页缩放倍率而不回退 1.0。
	vpOut := vpT.Execute(context.Background(), tc, json.RawMessage(`{"preset":"custom","width":1100,"height":720,"zoom":1.1}`))
	if vpOut.IsError || !strings.Contains(vpOut.Content, `"custom"`) {
		t.Fatalf("expected custom viewport tool success, got %s", vpOut.Content)
	}
	vpPresetOnly := vpT.Execute(context.Background(), tc, json.RawMessage(`{"preset":"mobile"}`))
	if vpPresetOnly.IsError || !strings.Contains(vpPresetOnly.Content, `"zoom":1.1`) {
		t.Fatalf("切换预设且省略 zoom 时应保留当前缩放 1.1，got %s", vpPresetOnly.Content)
	}

	// 6) PopupLoginResult 写入后随首次 read 返回一次并立即消费清空，避免后续读取重复携带陈旧弹窗状态。
	mgr.RecordPopupLoginResult("sess-64", tabs[0].ID, PopupLoginResult{
		PopupURL: "https://oauth.example.com/done", OpenerURL: "https://example.com/home",
		OpenerTitle: "Home", Wall: WallNone, WallCleared: true,
	})
	pg.mu.Lock()
	pg.loading = false
	pg.wallSignals = WallSignals{}
	pg.mu.Unlock()
	readOut := actT.Execute(context.Background(), tc, json.RawMessage(`{"action":"read"}`))
	if readOut.IsError || !strings.Contains(readOut.Content, `"popupLogin"`) || !strings.Contains(readOut.Content, `"wallCleared":true`) {
		t.Fatalf("expected popupLogin metadata in first read snapshot, got %s", readOut.Content)
	}
	readOut2 := actT.Execute(context.Background(), tc, json.RawMessage(`{"action":"read"}`))
	if readOut2.IsError || strings.Contains(readOut2.Content, `"popupLogin"`) {
		t.Fatalf("消费后的第二次 read 不应重复携带陈旧 popupLogin 元数据，got %s", readOut2.Content)
	}

	// 7) 异步导航探测：点击链接后 15ms 原生回调才将 loading 置 true，MayNavigate 短探测应捕获并调用 WaitStable。
	pg.mu.Lock()
	pg.loading = false
	pg.mayNavDelay = 15 * time.Millisecond
	pg.mu.Unlock()
	prevAsync := settleCalls.Load()
	if asyncOut := actT.Execute(context.Background(), tc, json.RawMessage(`{"action":"click","ref":"e10"}`)); asyncOut.IsError {
		t.Fatalf("async navigating click failed: %s", asyncOut.Content)
	}
	if settleCalls.Load() != prevAsync+1 {
		t.Fatalf("MayNavigate 异步换页探测应捕获延迟到达的 loading 并触发 WaitStable，delta=%d", settleCalls.Load()-prevAsync)
	}
}
