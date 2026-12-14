package sessions

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func assertCleanSessionSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}

func TestSessionHoverCardOmitsPluginGridAndShowsMinimalSummary(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("open session store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	parent, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	if err := store.Append(ctx, parent.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "主提问"}},
	}); err != nil {
		t.Fatalf("append parent user msg: %v", err)
	}
	if err := store.Append(ctx, parent.ID, llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.Content{{Type: "text", Text: "主回复"}},
		Usage:   &llm.Usage{Input: 1000, Output: 500},
	}); err != nil {
		t.Fatalf("append parent msg: %v", err)
	}
	subAgent, err := store.CreateWithOptions(ctx, session.CreateOptions{
		Title:    "子任务",
		ParentID: parent.ID,
		Owner:    "plume.subagents",
	})
	if err != nil {
		t.Fatalf("create subagent child: %v", err)
	}
	if _, err := store.RecordSpend(ctx, session.SpendRecord{
		SessionID: subAgent.ID,
		Provider:  "anthropic",
		Model:     "claude-sonnet",
		Input:     2000,
		Output:    400,
		Cost:      0.02,
		Priced:    true,
	}); err != nil {
		t.Fatalf("record subagent spend: %v", err)
	}
	sideChat, err := store.CreateWithOptions(ctx, session.CreateOptions{
		Title:    "侧边讨论",
		ParentID: parent.ID,
		Owner:    "plume.side-chat",
	})
	if err != nil {
		t.Fatalf("create sidechat child: %v", err)
	}
	if _, err := store.RecordSpend(ctx, session.SpendRecord{
		SessionID: sideChat.ID,
		Provider:  "anthropic",
		Model:     "claude-sonnet",
		Input:     3000,
		Output:    200,
		Cost:      0.03,
		Priced:    true,
	}); err != nil {
		t.Fatalf("record sidechat spend: %v", err)
	}

	list, err := store.List(ctx)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	var parentSum session.Summary
	for _, item := range list {
		if item.ID == parent.ID {
			parentSum = item
			break
		}
	}

	doneCh := make(chan struct{}, 2)
	updates := make(chan func(), 8)
	a := &state.App{
		RT: &state.Runtime{
			UI:   state.NewUIDispatcher(nil, nil),
			Data: &state.DataHub{Store: store},
		},
		Sessions:    list,
		SessionList: NewSessionListState(),
	}
	a.RT.BindDispatch(func(fn func()) {
		updates <- fn
		select {
		case doneCh <- struct{}{}:
		default:
		}
	})
	h := &Host{
		HasAnyOverlayOpen:   func() bool { return false },
		AllDisplayProviders: func() []llm.ProviderConfig { return nil },
	}
	a.SessionList.HoverCard.ShownKind = state.HoverCardSession
	a.SessionList.HoverCard.ShownID = parentSum.ID
	a.SessionList.HoverCard.ShownRect = ui.Rect{X: 10, Y: 40, W: 220, H: 32}

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		BuildSidebarHoverCard(a, h, 40)
	}, 640, 480)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	select {
	case fn := <-updates:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待悬停卡异步统计加载超时")
	}
	tester.Frame()

	if !tester.HasText("1 轮 · 1 步 · 1.5k tokens") {
		t.Fatalf("极简悬停卡应仅展示单行摘要「1 轮 · 1 步 · 1.5k tokens」，texts=%q", tester.Texts())
	}
	for _, removed := range []string{"主会话", "子智能体", "侧边聊天", "未定价", "主会话缓存命中", "读缓存"} {
		if tester.HasText(removed) {
			t.Fatalf("极简悬停卡不应再展示已删除的子插件网格或报表字段 %q，texts=%q", removed, tester.Texts())
		}
	}
	assertCleanSessionSignals(t, tester)
}

func TestHasRunningSessionOrSubsessionsDetectsHiddenChildrenAndDisablesMove(t *testing.T) {
	now := time.Now().UnixMilli()
	a := &state.App{
		RT: state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir()}),
		Views: map[string]*state.SessionView{
			"sub-side": {Id: "sub-side", Cancel: func() {}},
		},
		Sessions: []session.Summary{
			{ID: "parent-1", Title: "主会话", MessageCount: 2, CreatedAt: now - 2000, UpdatedAt: now - 2000},
			{ID: "sub-side", Title: "侧边子会话", ParentSessionID: "parent-1", Owner: "plume.side-chat", CreatedAt: now - 1000, UpdatedAt: now - 1000},
			{ID: "parent-2", Title: "带子任务主会话", MessageCount: 2, CreatedAt: now - 2000, UpdatedAt: now - 2000},
		},
		SessionList: NewSessionListState(),
	}
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })
	a.RT.Collab.ChildTasks().Enqueue(delivery.ChildTask{
		ID:       "task-1",
		ParentID: "parent-2",
		ChildID:  "sub-agent-2",
		Status:   delivery.ChildTaskRunning,
	})

	if !HasRunningSessionOrSubsessions(a, "parent-1") {
		t.Fatal("主会话空闲但隐藏侧边聊天子会话在跑时应判定为运行中")
	}
	if !HasRunningSessionOrSubsessions(a, "parent-2") {
		t.Fatal("主会话空闲但存在活跃子 Agent 任务时应判定为运行中")
	}

	// 验证会话菜单中「项目」项因隐藏子会话在跑而被禁用。
	a.SessionList.Menu = &state.SessionMenuState{
		SessionID: "parent-1",
		FromPoint: true,
		Point:     ui.Point{X: 120, Y: 60},
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		BuildSessionMenu(a, nil)
	}, 480, 480)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	projTitle := locales.In("zh-Hans").SessionMenuProject()
	acc, ok := tester.AccessNamed(projTitle)
	if !ok {
		t.Fatalf("会话菜单应渲染「%s」项，all=%+v", projTitle, tester.AccessAll())
	}
	if !acc.Disabled {
		t.Fatalf("存在运行中隐藏子会话时「%s」菜单项必须禁用，got=%+v", projTitle, acc)
	}

	// 停止子会话后解除阻塞。
	delete(a.Views, "sub-side")
	if HasRunningSessionOrSubsessions(a, "parent-1") {
		t.Fatal("隐藏子会话结束后不应再阻断移动项目")
	}
	assertCleanSessionSignals(t, tester)
}

func TestBindSessionRowDragReorderAndZeroPxClickCleanup(t *testing.T) {
	a := &state.App{
		SessionList: NewSessionListState(),
	}
	a.SessionList.SessRects = map[string]ui.Rect{
		"proj-1:s1": {X: 0, Y: 0, W: 220, H: 32},
		"proj-1:s2": {X: 0, Y: 36, W: 220, H: 32},
	}
	var clicks int
	var reorders [][2]int

	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(220), s.Gap(4)).Children(func() {
			var row1 ui.Element
			row1 = ui.ButtonBase().Key("drag-s1").Style(s.Width(220), s.Height(32)).Label("会话一")
			suppressed := BindSessionRowDrag(a, row1, SessionRowDragSpec{
				ProjectID: "proj-1",
				SessionID: "s1",
				Title:     "会话一",
				Index:     0,
				RootIDs:   []string{"s1", "s2"},
				Shell:     func() ui.Element { return row1 },
				OnReorder: func(_ string, _ []string, from, to int) {
					reorders = append(reorders, [2]int{from, to})
				},
			})
			row1.OnClick(func() {
				if suppressed() {
					return
				}
				clicks++
			})
			ui.ButtonBase().Key("drag-s2").Style(s.Width(220), s.Height(32)).Label("会话二")
		})
	}, 260, 120)
	tester.Frame()

	// 1. 0px 原地单击：不应启动拖拽、不应抑制点击、松手后 SessDrag 干净清零。
	tester.ClickAt(ui.Point{X: 110, Y: 16})
	tester.Frame()
	if clicks != 1 || len(reorders) != 0 || a.SessionList.SessDrag.Active || a.SessionList.SessDrag.Started {
		t.Fatalf("0px 单击应正常触发点击并清态：clicks=%d reorders=%v drag=%+v", clicks, reorders, a.SessionList.SessDrag)
	}

	// 2. 真实拖动越过第二行中线并松手：触发重排 (0 -> 1)、抑制紧随点击、松手后 SessDrag 彻底清零。
	tester.Drag(ui.Point{X: 110, Y: 16}, ui.Point{X: 110, Y: 60})
	tester.Frame()
	if clicks != 1 || len(reorders) != 1 || reorders[0] != [2]int{0, 1} {
		t.Fatalf("拖拽重排结果不符：clicks=%d reorders=%v", clicks, reorders)
	}
	if a.SessionList.SessDrag.Active || a.SessionList.SessDrag.Started {
		t.Fatalf("拖拽松手后 SessDrag 必须彻底清零：%+v", a.SessionList.SessDrag)
	}
	assertCleanSessionSignals(t, tester)
}
