// multi_agent_test.go 回归验证多 Agent 并发浏览器引擎：
// 1) 多 Agent 并行操作不同标签页零互相阻塞且互不踩脚；
// 2) 多 Agent 协作操作同一个标签页通过每标签可取消闸门有序串行、暴露 queued 态并毫秒接棒；
// 3) Per-Tab 增量锁态推送零跨页广播，QuickProbePage 显著减少稳定等待期间的完整回流读取。
package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/core/agent"
)

type probeTrackedPage struct {
	*fakePage
	syncCount   atomic.Int32
	lastSync    sync.Mutex
	syncStates  []AgentLockState
	readCount   atomic.Int32
	probeCount  atomic.Int32
	probeResult QuickProbe
}

func (p *probeTrackedPage) SyncAgentLock(st AgentLockState) {
	p.syncCount.Add(1)
	p.lastSync.Lock()
	p.syncStates = append(p.syncStates, st)
	p.lastSync.Unlock()
}

func (p *probeTrackedPage) ReadSnapshot(ctx context.Context, req PageReadRequest) (PageSnapshot, error) {
	p.readCount.Add(1)
	return p.fakePage.ReadSnapshot(ctx, req)
}

func (p *probeTrackedPage) ProbeStable(_ context.Context) (QuickProbe, bool) {
	p.probeCount.Add(1)
	return p.probeResult, true
}

func TestMultiAgentParallelDifferentTabsAndPoolSharing(t *testing.T) {
	drv := newFakeDriver()
	mgr := NewManager(drv, nil)

	// 将两个子 Agent 会话归入主会话 sess-root 的共享浏览器标签池。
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

	// 两个子 Agent 同时在各自的标签页内执行动作时用屏障证明真并行（绝不相互阻塞）。
	inFlight := atomic.Int32{}
	bothEntered := make(chan struct{})
	releaseBarrier := make(chan struct{})
	var once sync.Once
	drv.factory = func(tabID string, target ResolvedTarget) *fakePage {
		return &fakePage{
			url:      target.URL,
			title:    target.DisplayLabel,
			fullText: "body for " + target.URL,
			actFn: func(req ActRequest) (ActOutcome, error) {
				if inFlight.Add(1) == 2 {
					once.Do(func() { close(bothEntered) })
				}
				<-releaseBarrier
				inFlight.Add(-1)
				return ActOutcome{OK: true, Message: "parallel-" + tabID}, nil
			},
		}
	}

	// 1. 子 Agent A 与 B 各自打开不同网址：即使 newTab=false 也绝不覆盖对方正在操作的标签页。
	t1, err := mgr.PrepareOpenTabForActor("child-a", AgentActor{ID: "child-a", Label: "调研员 A"}, ResolvedTarget{URL: "https://docs.example.com/a", DisplayLabel: "Docs A"}, false, true)
	if err != nil {
		t.Fatalf("child-a open failed: %v", err)
	}
	mgr.SetTabAgentLock("child-a", t1.Info.ID, AgentActor{ID: "child-a", Label: "调研员 A"}, "点击文档", 1, 2)

	t2, err := mgr.PrepareOpenTabForActor("child-b", AgentActor{ID: "child-b", Label: "测试员 B"}, ResolvedTarget{URL: "https://app.example.com/b", DisplayLabel: "App B"}, false, true)
	if err != nil {
		t.Fatalf("child-b open failed: %v", err)
	}
	if t2.Info.ID == t1.Info.ID {
		t.Fatalf("不同 Agent 打开不同 URL 时不应覆盖对方正在操作的标签页：t1=%s t2=%s", t1.Info.ID, t2.Info.ID)
	}
	mgr.SetTabAgentLock("child-b", t2.Info.ID, AgentActor{ID: "child-b", Label: "测试员 B"}, "点击按钮", 1, 1)

	// 2. 池内审批共享：在主会话审批的站点，同池子 Agent 立刻可见，但独立主会话 sess-other 严禁越权共享。
	mgr.ApproveOrigin("sess-root", "https://docs.example.com")
	if !mgr.IsOriginApproved("child-a", "https://docs.example.com") || !mgr.IsOriginApproved("child-b", "https://docs.example.com") {
		t.Fatalf("同池子 Agent 应共享父会话的站点审批")
	}
	if mgr.IsOriginApproved("sess-other", "https://docs.example.com") {
		t.Fatalf("跨独立主会话不得泄漏站点审批")
	}

	// 3. 通过工具入口并发对 t1 与 t2 执行 browser_act，实测同时进入两个页面的 Act（证明零全局互斥卡顿）。
	tools, _ := NewTools(mgr, ToolOptions{})
	var actToolRef agent.Tool
	for _, tl := range tools {
		if tl.Definition().Name == ToolAct {
			actToolRef = tl
			break
		}
	}
	if actToolRef == nil {
		t.Fatalf("未找到 browser_act 工具")
	}
	mgr.ApproveOrigin("sess-root", "https://app.example.com")

	var wg sync.WaitGroup
	errs := make(chan string, 2)
	runAct := func(sid, tabID string) {
		defer wg.Done()
		raw, _ := json.Marshal(actInput{TabID: tabID, Action: "click", Selector: "#go"})
		out := actToolRef.Execute(context.Background(), &agent.ToolContext{
			SessionID:  sid,
			TurnID:     "turn-1",
			Permission: agent.PermissionAuto,
		}, raw)
		if out.IsError {
			errs <- fmt.Sprintf("%s failed: %s", sid, out.Content)
		}
	}
	wg.Add(2)
	go runAct("child-a", t1.Info.ID)
	go runAct("child-b", t2.Info.ID)

	select {
	case <-bothEntered:
		// 两个 Agent 确实同时进入各自标签页的 Act 回调！
		close(releaseBarrier)
	case <-time.After(2 * time.Second):
		close(releaseBarrier)
		t.Fatalf("两个不同标签页的 Agent 操作未能并发执行（疑似被错误串行化）")
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}

	// 4. 仅结束 child-a 的轮次：t1 必须立刻解锁，而 child-b 仍保持对 t2 的租约锁定，绝不误伤。
	mgr.OnTurnFinished("child-a")
	if st1 := mgr.TabLockState("sess-root", t1.Info.ID); st1.Locked {
		t.Fatalf("child-a 结束后 t1 应已解锁：%+v", st1)
	}
	if st2 := mgr.TabLockState("sess-root", t2.Info.ID); !st2.Locked || st2.AgentID != "child-b" {
		t.Fatalf("child-a 结束不应误解锁 child-b 的 t2：%+v", st2)
	}
	mgr.OnTurnFinished("child-b")
	if st2 := mgr.TabLockState("sess-root", t2.Info.ID); st2.Locked {
		t.Fatalf("child-b 结束后 t2 应已解锁：%+v", st2)
	}
}

func TestMultiAgentSameTabCollaborationSerialGateAndCancel(t *testing.T) {
	drv := newFakeDriver()
	mgr := NewManager(drv, nil)

	tab, err := mgr.PrepareOpenTabForActor("sess-collab", AgentActor{ID: "agent-1", Label: "前端 Agent"}, ResolvedTarget{URL: "https://collab.example.com", DisplayLabel: "Collab"}, false, true)
	if err != nil {
		t.Fatalf("open shared tab failed: %v", err)
	}

	// 同 URL 默认复用同一标签页，便于多 Agent 协同编辑/测试同一页面。
	tabSame, err := mgr.PrepareOpenTabForActor("sess-collab", AgentActor{ID: "agent-2", Label: "QA Agent"}, ResolvedTarget{URL: "https://collab.example.com", DisplayLabel: "Collab"}, false, true)
	if err != nil || tabSame.Info.ID != tab.Info.ID {
		t.Fatalf("同 URL 协作应复用同一标签页：tab=%s tabSame=%s err=%v", tab.Info.ID, tabSame.Info.ID, err)
	}

	// 1. Agent-1 先拿到共享页操作闸门。
	a1 := AgentActor{ID: "agent-1", Label: "前端 Agent"}
	a2 := AgentActor{ID: "agent-2", Label: "QA Agent"}
	a3 := AgentActor{ID: "agent-3", Label: "取消者"}

	rel1, err := mgr.AcquireTabOp(context.Background(), "sess-collab", tab.Info.ID, a1, "填写表单", 1, 2, true)
	if err != nil {
		t.Fatalf("agent-1 acquire failed: %v", err)
	}

	// 2. Agent-2 并发请求同一标签页操作：应进入 queued 排队态，绝不同步并发写入 DOM。
	a2Acquired := make(chan func(), 1)
	go func() {
		rel2, err2 := mgr.AcquireTabOp(context.Background(), "sess-collab", tab.Info.ID, a2, "校验提交", 1, 1, true)
		if err2 != nil {
			t.Errorf("agent-2 acquire failed: %v", err2)
			return
		}
		a2Acquired <- rel2
	}()

	// 等待 agent-2 登记为 queued。
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		st := mgr.TabLockState("sess-collab", tab.Info.ID)
		if st.ActiveCount == 2 && st.QueuedCount == 1 && st.AgentID == "agent-1" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	st := mgr.TabLockState("sess-collab", tab.Info.ID)
	if st.ActiveCount != 2 || st.QueuedCount != 1 || st.AgentID != "agent-1" {
		t.Fatalf("期望 agent-1 执行中 + agent-2 排队中，实际：%+v", st)
	}

	// 3. Agent-3 带短超时尝试排队：超时取消后必须立即退出并自动清理自身租约，不影响 agent-1 / agent-2。
	ctx3, cancel3 := context.WithTimeout(context.Background(), 35*time.Millisecond)
	defer cancel3()
	if _, err3 := mgr.AcquireTabOp(ctx3, "sess-collab", tab.Info.ID, a3, "等待超时", 1, 1, true); err3 == nil {
		t.Fatalf("agent-3 应因超时取消失败")
	}
	if entries := mgr.ActiveAgentSessions("sess-collab"); len(entries) != 2 {
		t.Fatalf("agent-3 取消后应已清理其租约，剩余应为 2 个 Agent，实际 %d", len(entries))
	}

	// 4. Agent-1 释放闸门并转 thinking，Agent-2 应毫秒接棒成为主操作者。
	mgr.SetTabAgentThinking("sess-collab", tab.Info.ID, a1)
	rel1()

	var rel2 func()
	select {
	case rel2 = <-a2Acquired:
	case <-time.After(time.Second):
		t.Fatalf("agent-1 释放闸门后 agent-2 未及时接棒")
	}
	stAfter := mgr.TabLockState("sess-collab", tab.Info.ID)
	if !stAfter.Locked || stAfter.AgentID != "agent-2" || stAfter.Phase != LockPhaseActing || stAfter.ActiveCount != 2 {
		t.Fatalf("agent-2 接棒后锁态异常：%+v", stAfter)
	}

	// 5. 仅释放 agent-1，同页因 agent-2 仍在执行必须保持锁定；再释放 agent-2 才完全解锁。
	mgr.ReleaseTabAgentLock("sess-collab", tab.Info.ID, a1.ID, "done")
	if mid := mgr.TabLockState("sess-collab", tab.Info.ID); !mid.Locked || mid.AgentID != "agent-2" || mid.ActiveCount != 1 {
		t.Fatalf("释放 agent-1 后同页仍应由 agent-2 锁定：%+v", mid)
	}
	rel2()
	mgr.ReleaseTabAgentLock("sess-collab", tab.Info.ID, a2.ID, "done")
	if final := mgr.TabLockState("sess-collab", tab.Info.ID); final.Locked {
		t.Fatalf("所有 Agent 释放后标签页应完全解锁：%+v", final)
	}
}

func TestPerTabIncrementalLockSyncAndQuickProbePerf(t *testing.T) {
	pages := map[string]*probeTrackedPage{}
	drv := &customProbeDriver{pages: pages}
	mgr := NewManager(drv, nil)

	// 1. 创建 12 个标签页并全部加载页面句柄。
	var tabIDs []string
	for i := range 12 {
		u := fmt.Sprintf("https://perf.example.com/p%d", i)
		info, _, err := mgr.OpenTab(context.Background(), "sess-perf", ResolvedTarget{URL: u, DisplayLabel: fmt.Sprintf("P%d", i)}, true, false)
		if err != nil {
			t.Fatalf("open tab %d failed: %v", i, err)
		}
		tabIDs = append(tabIDs, info.ID)
	}

	// 2. 仅锁定第 3 个标签页并重复以完全相同状态刷新 5 次：
	// 目标页仅收到 1 次增量同步，其余 11 个无关标签页同步次数必须严格为 0（零跨页广播风暴）。
	targetID := tabIDs[3]
	actor := AgentActor{ID: "agent-fast", Label: "高速 Agent"}
	for range 5 {
		mgr.SetTabAgentLock("sess-perf", targetID, actor, "检查卡片", 1, 3)
	}
	for id, pg := range pages {
		got := pg.syncCount.Load()
		if id == targetID && got != 1 {
			t.Fatalf("目标标签页同状态重复锁定应 diff 去重仅同步 1 次，实际 %d", got)
		}
		if id != targetID && got != 0 {
			t.Fatalf("无关标签页 %s 不应收到任何锁态广播，实际收到 %d 次", id, got)
		}
	}

	// 3. 验证 QuickProbePage 轻探针：WaitStable 期间先走无回流探针，稳定后仅做 1 次完整 ReadSnapshot。
	pg := pages[targetID]
	pg.probeResult = QuickProbe{ReadyState: "complete", URL: pg.url, Title: pg.title, BodyKids: 12, TextLen: 1280}
	pg.readCount.Store(0)
	pg.probeCount.Store(0)
	if _, err := mgr.WaitStable(context.Background(), pg, 2*time.Second); err != nil {
		t.Fatalf("WaitStable failed: %v", err)
	}
	if pg.probeCount.Load() < 2 {
		t.Fatalf("WaitStable 应优先使用 QuickProbePage 轻探针，实际 probeCount=%d", pg.probeCount.Load())
	}
	if pg.readCount.Load() != 1 {
		t.Fatalf("轻探针稳定后仅应触发 1 次完整 ReadSnapshot，实际 readCount=%d", pg.readCount.Load())
	}
}

type customProbeDriver struct {
	mu    sync.Mutex
	pages map[string]*probeTrackedPage
}

func (d *customProbeDriver) NewPage(_ context.Context, _, tabID string, target ResolvedTarget) (PageHandle, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	pg := &probeTrackedPage{
		fakePage: &fakePage{
			url:      target.URL,
			title:    target.DisplayLabel,
			fullText: "stable body text for " + target.URL,
		},
	}
	d.pages[tabID] = pg
	return pg, nil
}
