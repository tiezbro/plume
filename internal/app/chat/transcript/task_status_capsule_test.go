// task_status_capsule_test.go 无头验证窄只读任务投影三层轮次归属、分组缓存、本地与 provider_native 胶囊点击定位，
// 以及 1,000 条历史子任务中流式更新最新轮次时的局部刷新零重建与零信号异常。
package transcript

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	agentstatus "plume/internal/ui/molecules/agentplan/status"
	"plume/internal/ui/tokens/theme"
)

type fakeTaskProjectionProvider struct {
	mu        sync.RWMutex
	versions  map[string]uint64
	tasks     map[string][]TaskCapsuleItem
	subs      map[int]func(parentID string)
	nextSubID int
	listCalls atomic.Int64
}

func newFakeTaskProjectionProvider() *fakeTaskProjectionProvider {
	return &fakeTaskProjectionProvider{
		versions: map[string]uint64{},
		tasks:    map[string][]TaskCapsuleItem{},
		subs:     map[int]func(parentID string){},
	}
}

func (p *fakeTaskProjectionProvider) Version(parentID string) uint64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.versions[parentID]
}

func (p *fakeTaskProjectionProvider) ListTasks(parentID string) []TaskCapsuleItem {
	p.listCalls.Add(1)
	p.mu.RLock()
	defer p.mu.RUnlock()
	return slices.Clone(p.tasks[parentID])
}

func (p *fakeTaskProjectionProvider) Subscribe(fn func(parentID string)) func() {
	if fn == nil {
		return func() {}
	}
	p.mu.Lock()
	id := p.nextSubID
	p.nextSubID++
	p.subs[id] = fn
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.subs, id)
		p.mu.Unlock()
	}
}

func (p *fakeTaskProjectionProvider) SetTasks(parentID string, items []TaskCapsuleItem) {
	p.mu.Lock()
	p.tasks[parentID] = slices.Clone(items)
	p.versions[parentID]++
	subs := make([]func(string), 0, len(p.subs))
	for _, fn := range p.subs {
		subs = append(subs, fn)
	}
	p.mu.Unlock()
	for _, fn := range subs {
		fn(parentID)
	}
}

func (p *fakeTaskProjectionProvider) MutateTask(parentID, taskID string, mutate func(*TaskCapsuleItem)) {
	p.mu.Lock()
	list := p.tasks[parentID]
	for i := range list {
		if list[i].ID == taskID {
			mutate(&list[i])
			break
		}
	}
	p.versions[parentID]++
	subs := make([]func(string), 0, len(p.subs))
	for _, fn := range p.subs {
		subs = append(subs, fn)
	}
	p.mu.Unlock()
	for _, fn := range subs {
		fn(parentID)
	}
}

func TestGroupTaskCapsulesByRoundThreeTierAndCache(t *testing.T) {
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(10 * time.Minute)
	t2 := t0.Add(20 * time.Minute)

	rounds := []TaskRoundWindow{
		{RoundIdx: 0, ToolCallIDs: []string{"tc-r0-local", "tc-r0-native"}, StartMs: t0.UnixMilli(), EndMs: t1.UnixMilli()},
		{RoundIdx: 1, ToolCallIDs: nil, StartMs: t1.UnixMilli(), EndMs: t2.UnixMilli()},
		{RoundIdx: 2, ToolCallIDs: []string{"tc-r2-live"}, StartMs: t2.UnixMilli(), EndMs: 0},
	}

	tasks := []TaskCapsuleItem{
		// 规则 1：ToolCallID 精准命中（覆盖本地子会话与 ChildSessionID 为空的 provider_native 任务）。
		{ID: "t-r0-local", ChildSessionID: "child-0", ToolCallID: "tc-r0-local", State: TaskCapsuleDone, CreatedAt: t2.UnixMilli()},
		{ID: "t-r0-native", Origin: TaskCapsuleOriginProviderNative, ChildSessionID: "", ToolCallID: "tc-r0-native", State: TaskCapsuleDone, CreatedAt: t2.UnixMilli()},
		// 规则 2：无 ToolCallID 时按 CreatedAt / StartedAt 落入对应时间窗。
		{ID: "t-r1-window", ChildSessionID: "child-1", State: TaskCapsuleDone, CreatedAt: t1.Add(30 * time.Second).UnixMilli()},
		{ID: "t-pre-r0", ChildSessionID: "child-pre", State: TaskCapsuleDone, StartedAt: t0.Add(-5 * time.Second).UnixMilli()},
		// 规则 3：无 ToolCallID 且无时间戳的孤立任务：活跃归尾轮，终态归首轮。
		{ID: "t-orphan-done", State: TaskCapsuleDone},
		{ID: "t-orphan-active", State: TaskCapsuleRunning},
		// 第 3 轮 ToolCallID 命中。
		{ID: "t-r2-live", Origin: TaskCapsuleOriginProviderNative, ChildSessionID: "", ToolCallID: "tc-r2-live", State: TaskCapsuleRunning, CreatedAt: t2.Add(time.Second).UnixMilli()},
	}

	groups := GroupTaskCapsulesByRound(tasks, rounds)
	if len(groups) != 3 {
		t.Fatalf("应生成 3 个回合分组，实际=%d groups=%+v", len(groups), groups)
	}
	if groups[0].RoundIdx != 0 || groups[0].GroupKey != "r0" {
		t.Fatalf("首组应为 r0，实际=%+v", groups[0])
	}
	wantR0 := []string{"t-r0-local", "t-r0-native", "t-pre-r0", "t-orphan-done"}
	for _, id := range wantR0 {
		if !slices.Contains(groups[0].TaskIDs, id) {
			t.Fatalf("r0 缺少预期任务 %q，实际=%v", id, groups[0].TaskIDs)
		}
	}
	if groups[1].RoundIdx != 1 || !slices.Equal(groups[1].TaskIDs, []string{"t-r1-window"}) {
		t.Fatalf("r1 应仅包含时间窗命中的 t-r1-window，实际=%+v", groups[1])
	}
	if groups[2].RoundIdx != 2 || !slices.Contains(groups[2].TaskIDs, "t-r2-live") || !slices.Contains(groups[2].TaskIDs, "t-orphan-active") {
		t.Fatalf("r2 应包含 t-r2-live 与孤立活跃任务 t-orphan-active，实际=%+v", groups[2])
	}

	// 验证空回合时退化为单组 RoundIdx=-1。
	ungrouped := GroupTaskCapsulesByRound(tasks[:2], nil)
	if len(ungrouped) != 1 || ungrouped[0].RoundIdx != -1 || len(ungrouped[0].Tasks) != 2 {
		t.Fatalf("空 rounds 应返回单个 RoundIdx=-1 分组，实际=%+v", ungrouped)
	}

	// 验证 TaskCapsuleGroupCache 在 1,000 任务下命中缓存时零重复调用 ListTasks。
	prov := newFakeTaskProjectionProvider()
	const sid = "sess-cache-1000"
	many := make([]TaskCapsuleItem, 0, 1000)
	for i := range 1000 {
		many = append(many, TaskCapsuleItem{
			ID:             fmt.Sprintf("hist-%04d", i),
			ParentID:       sid,
			ChildSessionID: fmt.Sprintf("c-%04d", i),
			ToolCallID:     "tc-r0-local",
			Agent:          "explore",
			Description:    fmt.Sprintf("历史任务 %d", i),
			State:          TaskCapsuleDone,
			CreatedAt:      t0.Add(time.Duration(i) * time.Millisecond).UnixMilli(),
			StartedAt:      t0.Add(time.Duration(i) * time.Millisecond).UnixMilli(),
			FinishedAt:     t0.Add(time.Minute).UnixMilli(),
		})
	}
	prov.SetTasks(sid, many)
	msgs := []*state.ChatMessage{
		{Id: 1, Seq: 0, Mine: true, Text: "第 1 轮", Done: true, CreatedAt: t0},
		{Id: 2, Seq: 1, Mine: false, Text: "回复正文", Done: false, CreatedAt: t0, ToolCalls: []*state.ToolCallEntry{{Id: "tc-r0-local", Name: "task", Done: true}}},
	}

	var cache TaskCapsuleGroupCache
	g1, s1 := cache.Resolve(prov, sid, msgs)
	if len(g1) != 1 || len(s1) != 1 || len(g1[0].Tasks) != 1000 {
		t.Fatalf("首次分组结果异常：groups=%d tasks=%d", len(g1), len(g1[0].Tasks))
	}
	if got := prov.listCalls.Load(); got != 1 {
		t.Fatalf("首次 Resolve 应仅调用 1 次 ListTasks，got=%d", got)
	}

	// 连续 50 帧滚动/正文流式增量（回合与工具调用 ID 未变、Version 未变）：严格 0 次重复扫描。
	for i := range 50 {
		msgs[1].Text = fmt.Sprintf("流式正文增量 %d", i)
		gHit, _ := cache.Resolve(prov, sid, msgs)
		if len(gHit) != 1 || len(gHit[0].Tasks) != 1000 {
			t.Fatalf("缓存命中结果异常")
		}
	}
	if got := prov.listCalls.Load(); got != 1 {
		t.Fatalf("滚动与无关正文更新帧严禁重复调用 ListTasks，want=1 got=%d", got)
	}

	// 版本号推进后应精确失效并重算一次。
	prov.MutateTask(sid, "hist-0000", func(it *TaskCapsuleItem) { it.Description = "已更新" })
	_, _ = cache.Resolve(prov, sid, msgs)
	if got := prov.listCalls.Load(); got != 2 {
		t.Fatalf("Version 变更后应重算 1 次，want=2 got=%d", got)
	}
}

func TestTaskStatusCapsuleLocalAndProviderNativeAnchoringClickAndStop(t *testing.T) {
	a := newWiringTestApp()
	const sid = "sess-capsule-mixed"
	prov := newFakeTaskProjectionProvider()

	t0 := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(20 * time.Minute)
	t2 := t0.Add(40 * time.Minute)

	prov.SetTasks(sid, []TaskCapsuleItem{
		{
			ID: "task-r0-local", ParentID: sid, ChildSessionID: "child-r0", ToolCallID: "tc-r0-local",
			Agent: "explore", Description: "本地代码结构梳理", State: TaskCapsuleDone,
			ToolCallCount: 6, CreatedAt: t0.Add(time.Second).UnixMilli(), StartedAt: t0.Add(time.Second).UnixMilli(),
			FinishedAt: t0.Add(2 * time.Minute).UnixMilli(),
		},
		{
			ID: "task-r0-native", ParentID: sid, ChildSessionID: "", Origin: TaskCapsuleOriginProviderNative, Provider: "codex",
			ToolCallID: "tc-r0-native", Agent: "audit", Description: "外部引擎审计模块", State: TaskCapsuleDone,
			ToolCallCount: 4, CreatedAt: t0.Add(2 * time.Second).UnixMilli(), StartedAt: t0.Add(2 * time.Second).UnixMilli(),
			FinishedAt: t0.Add(3 * time.Minute).UnixMilli(),
		},
		{
			ID: "task-r2-local", ParentID: sid, ChildSessionID: "child-r2", ToolCallID: "tc-r2-local",
			Agent: "verify", Description: "本地子会话补单测", State: TaskCapsuleRunning,
			CurrentActivity: "执行无头单测", ToolCallCount: 2,
			CreatedAt: t2.Add(time.Second).UnixMilli(), StartedAt: t2.Add(time.Second).UnixMilli(),
		},
		{
			ID: "task-r2-native", ParentID: sid, ChildSessionID: "", Origin: TaskCapsuleOriginProviderNative, Provider: "claude",
			ToolCallID: "tc-r2-native", Agent: "subagent", Description: "外部引擎并发排查", State: TaskCapsuleRunning,
			CurrentActivity: "扫描竞态日志", ToolCallCount: 5,
			CreatedAt: t2.Add(2 * time.Second).UnixMilli(), StartedAt: t2.Add(2 * time.Second).UnixMilli(),
		},
	})

	sv := &state.SessionView{
		Id: sid,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "第 1 轮：调研本地与外部子任务", Done: true, CreatedAt: t0},
			{
				Id: 2, Seq: 1, Mine: false, Text: "第 1 轮调研已汇总完成。", Done: true, CreatedAt: t0.Add(3 * time.Minute),
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-r0-local", Name: "task", Done: true, StartedAt: t0.Add(time.Second)},
					{Id: "tc-r0-native", Name: "agent", Done: true, StartedAt: t0.Add(2 * time.Second)},
				},
			},
			{Id: 3, Seq: 2, Mine: true, Text: "第 2 轮：纯问答不派发子任务", Done: true, CreatedAt: t1},
			{Id: 4, Seq: 3, Mine: false, Text: "第 2 轮直接作答完毕。", Done: true, CreatedAt: t1.Add(10 * time.Second)},
			{Id: 5, Seq: 4, Mine: true, Text: "第 3 轮：并行启动本地与外部引擎排查", Done: true, CreatedAt: t2},
			{
				Id: 6, Seq: 5, Mine: false, Text: "正在调度第 3 轮任务…", Done: false, CreatedAt: t2.Add(time.Second), StartedAt: t2.Add(time.Second),
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-r2-local", Name: "task", Done: false, StartedAt: t2.Add(time.Second)},
					{Id: "tc-r2-native", Name: "agent", Done: false, StartedAt: t2.Add(2 * time.Second)},
				},
			},
		},
	}
	_, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sv.Cancel = cancel
	a.CurrentID = sid
	a.Sessions = []session.Summary{{ID: sid, Title: "混合子任务投影验证"}}
	a.Views[sid] = sv
	cp := a.ActivePane()
	cp.SessionID = sid

	var opened []string
	var stopped []string
	selectedID := ""
	h := &Host{
		Composer:       &composer.Host{},
		TaskProjection: prov,
		OnOpenTask: func(sessionID, taskID string) {
			opened = append(opened, sessionID+":"+taskID)
			selectedID = taskID
		},
		OnStopTask: func(sessionID, taskID string) {
			stopped = append(stopped, sessionID+":"+taskID)
		},
		SelectedTaskID: func(sessionID string) string {
			if sessionID == sid {
				return selectedID
			}
			return ""
		},
	}

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				BuildChatPaneFor(a, h, cp)
			})
		})
	}, 960, 960)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 验证精准落轮次：共 2 枚状态胶囊（第 1 轮与第 3 轮；第 2 轮无胶囊），且第 1 轮胶囊位于第 1 轮回复下方、第 2 轮提问上方。
	r0Reply, ok := tt.Find("第 1 轮调研已汇总完成。")
	if !ok {
		t.Fatalf("未找到第 1 轮回复，texts=%q", tt.Texts())
	}
	r1User, ok := tt.Find("第 2 轮：纯问答不派发子任务")
	if !ok {
		t.Fatalf("未找到第 2 轮提问，texts=%q", tt.Texts())
	}
	r2Reply, ok := tt.Find("正在调度第 3 轮任务…")
	if !ok {
		t.Fatalf("未找到第 3 轮回复，texts=%q", tt.Texts())
	}
	var capsules []ui.AccessInfo
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleRegion && acc.Name == locales.In("zh-Hans").AgentStatusHeaderTitle() {
			capsules = append(capsules, acc)
		}
	}
	if len(capsules) != 2 {
		t.Fatalf("3 轮对话中仅 r0 与 r2 应有状态胶囊，实际=%d texts=%q", len(capsules), tt.Texts())
	}
	if capsules[0].Bounds.Y > capsules[1].Bounds.Y {
		capsules[0], capsules[1] = capsules[1], capsules[0]
	}
	if capsules[0].Bounds.Y <= r0Reply.Y || capsules[0].Bounds.Y >= r1User.Y {
		t.Fatalf("第 1 轮胶囊应锚定在第 1 轮回复与第 2 轮提问之间：r0Reply=%+v cap0=%+v r1User=%+v", r0Reply, capsules[0].Bounds, r1User)
	}
	if capsules[1].Bounds.Y <= r2Reply.Y {
		t.Fatalf("第 3 轮胶囊应锚定在第 3 轮回复下方：r2Reply=%+v cap1=%+v", r2Reply, capsules[1].Bounds)
	}

	// 2. 展开第 1 轮胶囊并点击无 ChildSessionID 的外部引擎原生任务 -> 直达 OnOpenTask(sid, "task-r0-native")。
	tt.ClickAt(capsules[0].Bounds.Center())
	tt.Frame()
	tt.Frame()
	if !tt.HasText("外部引擎审计模块") || !tt.HasText("本地代码结构梳理") {
		t.Fatalf("展开第 1 轮胶囊后应同时列出本地与外部引擎任务，texts=%q", tt.Texts())
	}
	if err := tt.Click("外部引擎审计模块"); err != nil {
		t.Fatalf("点击第 1 轮外部引擎原生任务失败: %v", err)
	}
	tt.Frame()
	if !slices.Equal(opened, []string{sid + ":task-r0-native"}) {
		t.Fatalf("点击外部引擎任务应回调 OnOpenTask(%q, %q)，got=%v", sid, "task-r0-native", opened)
	}

	// 3. 展开第 3 轮胶囊并分别点击本地运行任务与外部运行任务。
	tt.ClickAt(capsules[1].Bounds.Center())
	tt.Frame()
	tt.Frame()
	if err := tt.Click("本地子会话补单测"); err != nil {
		t.Fatalf("点击第 3 轮本地任务失败: %v", err)
	}
	tt.Frame()
	tt.ClickAt(capsules[1].Bounds.Center())
	tt.Frame()
	tt.Frame()
	if err := tt.Click("外部引擎并发排查"); err != nil {
		t.Fatalf("点击第 3 轮外部引擎任务失败: %v", err)
	}
	tt.Frame()
	wantOpened := []string{sid + ":task-r0-native", sid + ":task-r2-local", sid + ":task-r2-native"}
	if !slices.Equal(opened, wantOpened) {
		t.Fatalf("OnOpenTask 回调序列不符：want=%v got=%v", wantOpened, opened)
	}

	// 4. 校验 CanStop 策略与 OnStopTask 契约：本地活跃任务可停，无 ChildSessionID 的 provider_native 任务不可停。
	r2Tasks := prov.ListTasks(sid)[2:]
	snap := buildTaskCapsuleSnapshot(locales.In("zh-Hans"), r2Tasks, "", map[string]bool{}, true, t2.Add(15*time.Second))
	if len(snap.Items) != 2 || !snap.Items[0].CanStop || snap.Items[1].CanStop {
		t.Fatalf("CanStop 应仅对本地活跃任务为 true、provider_native 为 false，items=%+v", snap.Items)
	}
	if snap.State != agentstatus.StateWorking || snap.Elapsed != "14s" {
		t.Fatalf("第 3 轮快照应独立计时为 14s 且为 Working，got state=%v elapsed=%q", snap.State, snap.Elapsed)
	}
	h.OnStopTask(sid, "task-r2-local")
	if !slices.Equal(stopped, []string{sid + ":task-r2-local"}) {
		t.Fatalf("OnStopTask 应记录停止回调，got=%v", stopped)
	}

	// 5. 热切英文语言验证全量 locales 生效且零响应式异常。
	tt.SetLocale("en")
	tt.Frame()
	tt.Frame()
	if !tt.HasText(locales.In("en").AgentStatusWorkingMany(2)) {
		t.Fatalf("切英文后第 3 轮胶囊应响应更新为英文词条，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestTaskStatusCapsule1000HistoricalTasksStreamingOnlyRefreshesTargetRound(t *testing.T) {
	a := newWiringTestApp()
	const sid = "sess-1000-perf"
	prov := newFakeTaskProjectionProvider()

	base := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
	msgs := make([]*state.ChatMessage, 0, 10)
	tasks := make([]TaskCapsuleItem, 0, 1001)

	// 构造 4 个历史回合（r0..r3），每回合 250 条历史已完成子任务，共 1,000 条历史子任务。
	for r := range 4 {
		rStart := base.Add(time.Duration(r) * 15 * time.Minute)
		callID := fmt.Sprintf("tc-hist-r%d", r)
		msgs = append(msgs,
			&state.ChatMessage{Id: r*2 + 1, Seq: r * 2, Mine: true, Text: fmt.Sprintf("历史第 %d 轮", r+1), Done: true, CreatedAt: rStart},
			&state.ChatMessage{
				Id: r*2 + 2, Seq: r*2 + 1, Mine: false, Text: fmt.Sprintf("历史第 %d 轮完成。", r+1), Done: true, CreatedAt: rStart.Add(2 * time.Minute),
				ToolCalls: []*state.ToolCallEntry{{Id: callID, Name: "task", Done: true, StartedAt: rStart.Add(time.Second)}},
			},
		)
		for i := range 250 {
			idx := r*250 + i
			item := TaskCapsuleItem{
				ID:          fmt.Sprintf("hist-%04d", idx),
				ParentID:    sid,
				ToolCallID:  callID,
				Agent:       "explore",
				Description: fmt.Sprintf("历史任务 %d", idx),
				State:       TaskCapsuleDone,
				CreatedAt:   rStart.Add(time.Duration(i+1) * time.Millisecond).UnixMilli(),
				StartedAt:   rStart.Add(time.Duration(i+1) * time.Millisecond).UnixMilli(),
				FinishedAt:  rStart.Add(90 * time.Second).UnixMilli(),
			}
			if idx%3 == 0 {
				item.Origin = TaskCapsuleOriginProviderNative
			} else {
				item.ChildSessionID = fmt.Sprintf("child-hist-%04d", idx)
			}
			tasks = append(tasks, item)
		}
	}

	// 最新第 5 回合（r4）：1 条正在流式运行的子任务。
	r4Start := base.Add(60 * time.Minute)
	msgs = append(msgs,
		&state.ChatMessage{Id: 9, Seq: 8, Mine: true, Text: "第 5 轮实时流式任务", Done: true, CreatedAt: r4Start},
		&state.ChatMessage{
			Id: 10, Seq: 9, Mine: false, Text: "正在流式推进最新子任务…", Done: false, CreatedAt: r4Start.Add(time.Second), StartedAt: r4Start.Add(time.Second),
			ToolCalls: []*state.ToolCallEntry{{Id: "tc-live-r4", Name: "task", Done: false, StartedAt: r4Start.Add(time.Second)}},
		},
	)
	tasks = append(tasks, TaskCapsuleItem{
		ID:              "task-live-r4",
		ParentID:        sid,
		ChildSessionID:  "child-live-r4",
		ToolCallID:      "tc-live-r4",
		Agent:           "coder",
		Description:     "最新轮次核心实现",
		State:           TaskCapsuleRunning,
		CurrentActivity: "初始化流式上下文",
		ToolCallCount:   1,
		CreatedAt:       r4Start.Add(time.Second).UnixMilli(),
		StartedAt:       r4Start.Add(time.Second).UnixMilli(),
	})
	prov.SetTasks(sid, tasks)

	sv := &state.SessionView{Id: sid, Messages: msgs}
	_, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sv.Cancel = cancel
	a.CurrentID = sid
	a.Sessions = []session.Summary{{ID: sid, Title: "1000 历史任务局部刷新压测"}}
	a.Views[sid] = sv
	cp := a.ActivePane()
	cp.SessionID = sid

	var obsMu sync.Mutex
	mounts := map[string]int{}
	snaps := map[string]int{}
	prevObs := testTaskCapsuleObserver
	testTaskCapsuleObserver = func(event, groupKey string) {
		obsMu.Lock()
		defer obsMu.Unlock()
		if event == "mount" {
			mounts[groupKey]++
		} else if event == "snapshot" {
			snaps[groupKey]++
		}
	}
	t.Cleanup(func() { testTaskCapsuleObserver = prevObs })

	selectedID := ""
	h := &Host{
		Composer:       &composer.Host{},
		TaskProjection: prov,
		SelectedTaskID: func(sessionID string) string {
			if sessionID == sid {
				return selectedID
			}
			return ""
		},
	}

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	// 使用足够高的视口令 r0..r4 全部 5 个回合同时挂载在可视虚拟列表中，直接验证历史轮次零重建。
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				BuildChatPaneFor(a, h, cp)
			})
		})
	}, 960, 1400)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	obsMu.Lock()
	for _, rk := range []string{"r0", "r1", "r2", "r3", "r4"} {
		if mounts[rk] != 1 {
			obsMu.Unlock()
			t.Fatalf("初始渲染应同时挂载全部 5 个回合胶囊，%s mounts=%d all=%v", rk, mounts[rk], mounts)
		}
	}
	listCallsAfterInit := prov.listCalls.Load()
	mountsSnap := map[string]int{}
	snapsSnap := map[string]int{}
	for k, v := range mounts {
		mountsSnap[k] = v
	}
	for k, v := range snaps {
		snapsSnap[k] = v
	}
	obsMu.Unlock()

	// 1. 滚动/无关域重绘 10 帧：分组缓存必须命中，ListTasks 0 新增调用，全部回合 0 快照重建。
	for range 10 {
		a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
		tt.Frame()
	}
	if got := prov.listCalls.Load(); got != listCallsAfterInit {
		t.Fatalf("滚动/无关帧严禁重复扫描 1,000 任务：before=%d after=%d", listCallsAfterInit, got)
	}
	obsMu.Lock()
	for _, rk := range []string{"r0", "r1", "r2", "r3", "r4"} {
		if mounts[rk] != mountsSnap[rk] || snaps[rk] != snapsSnap[rk] {
			obsMu.Unlock()
			t.Fatalf("无关帧触发了冗余重建：round=%s mounts=%d->%d snaps=%d->%d", rk, mountsSnap[rk], mounts[rk], snapsSnap[rk], snaps[rk])
		}
	}
	obsMu.Unlock()

	// 2. 在 1,000 条历史子任务共存下对最新轮次 r4 连续流式更新 15 次（含后台协程通知）：
	// 仅允许 r4 局部刷新快照；r0..r3 必须严格 0 挂载增长且 0 快照重算！
	for step := 1; step <= 15; step++ {
		act := fmt.Sprintf("步骤 %d/15 扫描关键路径", step)
		done := make(chan struct{})
		go func(n int, phrase string) {
			prov.MutateTask(sid, "task-live-r4", func(it *TaskCapsuleItem) {
				it.CurrentActivity = phrase
				it.ToolCallCount = n + 1
				it.UpdatedAt = r4Start.Add(time.Duration(n+1) * time.Second).UnixMilli()
			})
			close(done)
		}(step, act)
		<-done
		tt.Frame()
		tt.Frame()
	}

	if !tt.HasText("步骤 15/15 扫描关键路径") {
		t.Fatalf("目标轮次 r4 应实时呈现最新流式活动文案，texts=%q", tt.Texts())
	}

	obsMu.Lock()
	for _, histKey := range []string{"r0", "r1", "r2", "r3"} {
		if mounts[histKey] != mountsSnap[histKey] {
			obsMu.Unlock()
			t.Fatalf("历史轮次 %s 发生重建：before=%d after=%d", histKey, mountsSnap[histKey], mounts[histKey])
		}
		if snaps[histKey] != snapsSnap[histKey] {
			obsMu.Unlock()
			t.Fatalf("历史轮次 %s 被最新轮次更新波及重算快照：before=%d after=%d", histKey, snapsSnap[histKey], snaps[histKey])
		}
	}
	if mounts["r4"] != mountsSnap["r4"] {
		obsMu.Unlock()
		t.Fatalf("目标轮次 r4 流式更新期间应原地刷新零重建：before=%d after=%d", mountsSnap["r4"], mounts["r4"])
	}
	if snaps["r4"] <= snapsSnap["r4"] {
		obsMu.Unlock()
		t.Fatalf("目标轮次 r4 应响应流式更新刷新快照：before=%d after=%d", snapsSnap["r4"], snaps["r4"])
	}
	r4SnapsAfterStream := snaps["r4"]
	obsMu.Unlock()

	// 3. 虚拟时钟推进 2 秒：仅运行中的 r4 推进计时，历史终态 r0..r3 保持 0fps 停钟。
	tt.Advance(2 * time.Second)
	tt.Frame()
	obsMu.Lock()
	for _, histKey := range []string{"r0", "r1", "r2", "r3"} {
		if snaps[histKey] != snapsSnap[histKey] {
			obsMu.Unlock()
			t.Fatalf("历史终态轮次 %s 应严格 0fps 停钟：before=%d after=%d", histKey, snapsSnap[histKey], snaps[histKey])
		}
	}
	if snaps["r4"] <= r4SnapsAfterStream {
		obsMu.Unlock()
		t.Fatalf("运行中轮次 r4 应随虚拟时钟每秒刷新计时：before=%d after=%d", r4SnapsAfterStream, snaps["r4"])
	}
	r4SnapsAfterTick := snaps["r4"]
	obsMu.Unlock()

	// 4. 选中 r4 中的任务：仅 r4 刷新选中态，历史轮次 r0..r3 依然 0 快照重算。
	selectedID = "task-live-r4"
	a.Signals.Notify(kit.DomainPanel)
	tt.Frame()
	obsMu.Lock()
	for _, histKey := range []string{"r0", "r1", "r2", "r3"} {
		if snaps[histKey] != snapsSnap[histKey] {
			obsMu.Unlock()
			t.Fatalf("选中 r4 任务不应触发历史轮次 %s 重算：before=%d after=%d", histKey, snapsSnap[histKey], snaps[histKey])
		}
	}
	if snaps["r4"] <= r4SnapsAfterTick {
		obsMu.Unlock()
		t.Fatalf("选中 r4 任务应局部刷新 r4 快照：before=%d after=%d", r4SnapsAfterTick, snaps["r4"])
	}
	obsMu.Unlock()

	assertCleanReactive(t, tt)
}
