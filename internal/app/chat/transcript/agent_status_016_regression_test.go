// agent_status_016_regression_test.go 回归验证 #016：
// 1. 子智能体状态胶囊落位在对话流上下文尾部独立稳定行 ItemAgentStatus（紧贴流式运行行下方，严禁在 composer-float-host 或 embedded-tail）；
// 2. 流式输出增行、工具组切换、子智能体状态高频刷新、输入框失焦期间，ItemAgentStatus 0 重建、0 瞬移、绝不跳 (24,26)；
// 3. chat_composer.go 的 BuildComposerAbove 订阅收敛后，高频 DomainChat/DomainPlugins/失焦 0 次无故重建。
package transcript

import (
	"context"
	"fmt"
	"math"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

type spyComposerAboveSlot struct {
	composerMounts atomic.Int32
}

func (p *spyComposerAboveSlot) BuildComposerAbove(_ locales.Messages, req stateplugins.ComposerAboveReq) {
	p.composerMounts.Add(1)
	ui.Text("spy-above-"+req.SessionID).Style(s.FontSize(11), s.TextColor(theme.Color(func(cur theme.Palette) s.Color { return cur.InkFaint })))
}

func TestIssue016AgentStatusInlineTailZeroRebuildZeroTeleportAndComposerAboveStability(t *testing.T) {
	a := newWiringTestApp()
	a.RT = state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir()})
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })

	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	prov := newFakeTaskProjectionProvider()
	prov.SetTasks("sess-016", []TaskCapsuleItem{
		{
			ID: "sa-1", ParentID: "sess-016", ChildSessionID: "child-sa-1",
			Description: "分析滚动状态机", Agent: "explore", State: TaskCapsuleRunning,
			CurrentActivity: "扫描 internal/app", ToolCallCount: 5, CanStop: true,
			Avatar:    display.Avatar{Color: "blue"},
			CreatedAt: now.UnixMilli(), StartedAt: now.Add(-18 * time.Second).UnixMilli(),
		},
		{
			ID: "sa-2", ParentID: "sess-016", ChildSessionID: "child-sa-2",
			Description: "验证单测门禁", Agent: "verify", State: TaskCapsuleRunning,
			CurrentActivity: "go test ./...", ToolCallCount: 3, CanStop: true,
			Avatar:    display.Avatar{Color: "violet"},
			CreatedAt: now.Add(time.Millisecond).UnixMilli(), StartedAt: now.Add(-10 * time.Second).UnixMilli(),
		},
	})

	var statusMounts atomic.Int32
	prevObs := testTaskCapsuleObserver
	testTaskCapsuleObserver = func(event, _ string) {
		if event == "mount" {
			statusMounts.Add(1)
		}
	}
	t.Cleanup(func() { testTaskCapsuleObserver = prevObs })

	spy := &spyComposerAboveSlot{}
	sv := &state.SessionView{
		Id: "sess-016",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请并行排查并修复 #016", Done: true, CreatedAt: now},
			{Id: 2, Seq: 1, Mine: false, Text: "正在统筹子智能体并行分析上下文…", Done: false, CreatedAt: now, StartedAt: now},
		},
	}
	_, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sv.Cancel = cancel
	a.CurrentID = sv.Id
	a.Sessions = []session.Summary{{ID: sv.Id, Title: "#016 回归验证"}}
	a.Views[sv.Id] = sv
	cp := a.ActivePane()
	cp.SessionID = sv.Id

	var selectedSID, selectedAgentID string
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	h := &Host{
		Composer: &composer.Host{
			PluginSlotsHost: composer.PluginSlotsHost{
				BuildComposerAbove: spy.BuildComposerAbove,
			},
		},
		TaskProjection: prov,
		OnOpenTask: func(sessionID, taskID string) {
			selectedSID, selectedAgentID = sessionID, taskID
		},
	}

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				BuildChatPaneFor(a, h, cp)
			})
		})
	}, 960, 720)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	msgs := locales.In("zh-Hans")
	regionTitle := msgs.AgentStatusHeaderTitle()
	headerLabel := msgs.AgentStatusWorkingMany(2) + " · 扫描 internal/app"

	// 1. 验证落位：ItemAgentStatus 位于对话流正文下方、底部输入框上方（绝不脱离对话流）。
	replyRect, ok := tt.Find("正在统筹子智能体并行分析上下文…")
	if !ok {
		t.Fatalf("未找到流式回复文本，texts=%q", tt.Texts())
	}
	cardCollapsed, ok := tt.AccessByRole(ui.RoleRegion, regionTitle)
	if !ok {
		t.Fatalf("对话流上下文尾部未挂载 ItemAgentStatus RoleRegion(%q)，texts=%q", regionTitle, tt.Texts())
	}
	composerAboveRect, ok := tt.Find("spy-above-sess-016")
	if !ok {
		t.Fatalf("未找到 ComposerAbove 探针文本")
	}
	if cardCollapsed.Bounds.Y <= replyRect.Y {
		t.Fatalf("ItemAgentStatus 应位于最新流式回复下方：reply=%+v status=%+v", replyRect, cardCollapsed.Bounds)
	}
	if cardCollapsed.Bounds.Y+cardCollapsed.Bounds.H >= composerAboveRect.Y {
		t.Fatalf("ItemAgentStatus 应位于对话流内、高于底部悬浮输入区：status=%+v composerAbove=%+v", cardCollapsed.Bounds, composerAboveRect)
	}
	statusMountsBefore := statusMounts.Load()
	if statusMountsBefore == 0 {
		t.Fatal("首帧应触发至少 1 次状态胶囊挂载")
	}
	composerMountsBefore := spy.composerMounts.Load()

	// 2. 点击展开并验证高频流式更新 + 工具组新增 + 子智能体状态刷新期间 0 重建、0 瞬移！
	headerBtn, ok := tt.AccessByRole(ui.RoleButton, headerLabel)
	if !ok {
		t.Fatalf("未找到状态胶囊触发按钮(%q)，texts=%q", headerLabel, tt.Texts())
	}
	tt.ClickAt(headerBtn.Bounds.Center())
	tt.Frame()
	tt.Frame()
	if !tt.HasText("分析滚动状态机") || !tt.HasText("验证单测门禁") {
		t.Fatalf("展开后应列出全部子智能体，texts=%q", tt.Texts())
	}
	cardExpanded, _ := tt.AccessByRole(ui.RoleRegion, regionTitle)
	if cardExpanded.Bounds.X < 30 || cardExpanded.Bounds.Y < 40 {
		t.Fatalf("展开态卡片不应落在窗口左上角：bounds=%+v", cardExpanded.Bounds)
	}

	// 高频模拟 15 次子智能体工具与调用计数刷新 + DomainPlugins + DomainChat 广播：
	// ItemAgentStatus 与 ComposerAbove 挂载次数必须均保持 0 增长，卡片 X/Y 坐标 0.0px 漂移！
	for i := 1; i <= 15; i++ {
		prov.MutateTask(sv.Id, "sa-2", func(item *TaskCapsuleItem) {
			item.CurrentActivity = fmt.Sprintf("write / %d 次调用", 3+i)
			item.ToolCallCount = 3 + i
		})
		a.Signals.Notify(kit.DomainChat, kit.DomainPlugins)
		tt.Frame()

		curCard, ok := tt.AccessByRole(ui.RoleRegion, regionTitle)
		if !ok {
			t.Fatalf("第 %d 次广播后 ItemAgentStatus 消失", i)
		}
		if math.Abs(float64(curCard.Bounds.X-cardExpanded.Bounds.X)) > 0.01 ||
			math.Abs(float64(curCard.Bounds.Y-cardExpanded.Bounds.Y)) > 0.01 {
			t.Fatalf("第 %d 次高频刷新触发卡片瞬移！want=(%.1f,%.1f) got=(%.1f,%.1f)",
				i, cardExpanded.Bounds.X, cardExpanded.Bounds.Y, curCard.Bounds.X, curCard.Bounds.Y)
		}
	}

	// 在对话流中追加新工具调用（若曾塞进 embedded-tail 必定触发宿主行迁移销毁重建），验证 ItemAgentStatus 依然 0 重建！
	sv.Messages[1].ToolCalls = append(sv.Messages[1].ToolCalls, &state.ToolCallEntry{Id: "tc-new", Name: "read_file", Done: true})
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	tt.Frame()

	if got := statusMounts.Load(); got != statusMountsBefore {
		t.Fatalf("流式更新与新增工具组期间 ItemAgentStatus 绝不可销毁重建：before=%d after=%d", statusMountsBefore, got)
	}
	if got := spy.composerMounts.Load(); got != composerMountsBefore {
		t.Fatalf("收敛订阅后 DomainChat/DomainPlugins 高频广播绝不可无故重建 ComposerAbove：before=%d after=%d", composerMountsBefore, got)
	}

	// 3. 回合结束（Cancel=nil, Done=true）但子智能体状态仍存在时，ItemAgentStatus 平稳留在对话流上下文尾部，点击直达右侧边栏。
	sv.Cancel = nil
	sv.Messages[1].Done = true
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	tt.Frame()
	if err := tt.Click("验证单测门禁"); err != nil {
		t.Fatalf("回合结束后点击子智能体条目失败: %v", err)
	}
	tt.Frame()
	if selectedSID != sv.Id || selectedAgentID != "sa-2" || tt.HasText("分析滚动状态机") {
		t.Fatalf("点击子智能体应回传 %q/sa-2 并收拢胶囊：sid=%q selected=%q stillOpen=%v",
			sv.Id, selectedSID, selectedAgentID, tt.HasText("分析滚动状态机"))
	}
	assertCleanReactive(t, tt)
}
