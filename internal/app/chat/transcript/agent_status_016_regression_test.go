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
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/mascot"
	agentstatus "plume/internal/ui/molecules/agentplan/status"
	"plume/internal/ui/tokens/theme"
)

type spyTranscriptStatusSlots struct {
	hasStatus       atomic.Bool
	statusMounts    atomic.Int32
	composerMounts  atomic.Int32
	openSig         *ui.Signal[bool]
	snapSig         *ui.Signal[*agentstatus.Snapshot]
	selectedAgentID string
}

func (p *spyTranscriptStatusSlots) TranscriptStatusGroups(sessionID string, isChild bool, _ []stateplugins.TranscriptRoundRef) []stateplugins.TranscriptStatusGroup {
	if isChild || sessionID == "" || !p.hasStatus.Load() {
		return nil
	}
	return []stateplugins.TranscriptStatusGroup{{RoundIdx: -1, GroupKey: ""}}
}

func (p *spyTranscriptStatusSlots) BuildTranscriptStatus(_ locales.Messages, req stateplugins.TranscriptStatusReq) {
	p.statusMounts.Add(1)
	agentstatus.StatusIsland(agentstatus.Options{
		Key:      "spy-agent-status-" + req.PaneID + "-" + req.SessionID,
		Open:     p.openSig,
		Snapshot: func() agentstatus.Snapshot { return *p.snapSig.Get() },
		Callbacks: agentstatus.Callbacks{
			OnSelectAgent: func(id string) { p.selectedAgentID = id; p.openSig.Set(false) },
		},
	})
}

func (p *spyTranscriptStatusSlots) BuildComposerAbove(_ locales.Messages, req stateplugins.ComposerAboveReq) {
	p.composerMounts.Add(1)
	ui.Text("spy-above-"+req.SessionID).Style(s.FontSize(11), s.TextColor(theme.Color(func(cur theme.Palette) s.Color { return cur.InkFaint })))
}

func TestIssue016AgentStatusInlineTailZeroRebuildZeroTeleportAndComposerAboveStability(t *testing.T) {
	a := newWiringTestApp()
	a.RT = state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir()})
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })

	initSnap := &agentstatus.Snapshot{
		State: agentstatus.StateWorking, Headline: "2 个子智能体运行中", Activity: "扫描 internal/app",
		HeaderSummary: "2 个子智能体 · 2 运行中", Elapsed: "18s", Progress: 0.45,
		Items: []agentstatus.AgentItem{
			{ID: "sa-1", Title: "分析滚动状态机", Role: "explore", Avatar: display.Avatar{Color: "blue"}, MascotState: mascot.StateWriting, State: agentstatus.StateWorking, Activity: "read chat_transcript.go", CallsText: "5 次调用", CanStop: true},
			{ID: "sa-2", Title: "验证单测门禁", Role: "verify", Avatar: display.Avatar{Color: "violet"}, MascotState: mascot.StateThinking, State: agentstatus.StateWorking, Activity: "go test ./...", CallsText: "3 次调用", CanStop: true},
		},
	}
	spy := &spyTranscriptStatusSlots{
		openSig: ui.NewSignal(false),
		snapSig: ui.NewSignal(initSnap),
	}
	spy.hasStatus.Store(true)

	sv := &state.SessionView{
		Id: "sess-016",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请并行排查并修复 #016", Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: "正在统筹子智能体并行分析上下文…", Done: false},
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

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	h := &Host{
		Composer: &composer.Host{
			PluginSlotsHost: composer.PluginSlotsHost{
				BuildComposerAbove: spy.BuildComposerAbove,
			},
		},
		PluginSlotsHost: PluginSlotsHost{
			TranscriptStatusGroups: spy.TranscriptStatusGroups,
			BuildTranscriptStatus:  spy.BuildTranscriptStatus,
		},
	}

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				BuildChatPaneFor(a, h, cp)
			})
		})
	}, 960, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 验证落位：ItemAgentStatus 位于对话流正文下方、底部输入框上方（绝不脱离对话流）。
	replyRect, ok := tt.Find("正在统筹子智能体并行分析上下文…")
	if !ok {
		t.Fatalf("未找到流式回复文本，texts=%q", tt.Texts())
	}
	cardCollapsed, ok := tt.AccessByRole(ui.RoleRegion, "Agent status")
	if !ok {
		t.Fatalf("对话流上下文尾部未挂载 ItemAgentStatus RoleRegion，texts=%q", tt.Texts())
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
	statusMountsBefore := spy.statusMounts.Load()
	composerMountsBefore := spy.composerMounts.Load()

	// 2. 点击展开并验证高频流式更新 + 工具组新增 + 子智能体状态刷新期间 0 重建、0 瞬移！
	headerBtn, ok := tt.AccessByRole(ui.RoleButton, "2 个子智能体运行中 · 扫描 internal/app")
	if !ok {
		t.Fatalf("未找到状态胶囊触发按钮，texts=%q", tt.Texts())
	}
	tt.ClickAt(headerBtn.Bounds.Center())
	tt.Frame()
	tt.Frame()
	if !tt.HasText("分析滚动状态机") || !tt.HasText("验证单测门禁") {
		t.Fatalf("展开后应列出全部子智能体，texts=%q", tt.Texts())
	}
	cardExpanded, _ := tt.AccessByRole(ui.RoleRegion, "Agent status")
	if cardExpanded.Bounds.X < 30 || cardExpanded.Bounds.Y < 40 {
		t.Fatalf("展开态卡片不应落在窗口左上角：bounds=%+v", cardExpanded.Bounds)
	}

	// 高频模拟 15 次子智能体工具与调用计数刷新 + DomainPlugins + DomainChat 广播：
	// ItemAgentStatus 与 ComposerAbove 挂载次数必须均保持 0 增长，卡片 X 坐标 0.0px 漂移！
	for i := 1; i <= 15; i++ {
		next := *spy.snapSig.Peek()
		next.Items = append([]agentstatus.AgentItem(nil), next.Items...)
		next.Items[1].Activity = fmt.Sprintf("write / %d 次调用", 3+i)
		next.Items[1].CallsText = fmt.Sprintf("%d 次调用", 3+i)
		spy.snapSig.Set(&next)
		a.Signals.Notify(kit.DomainChat, kit.DomainPlugins)
		tt.Frame()

		curCard, ok := tt.AccessByRole(ui.RoleRegion, "Agent status")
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

	if got := spy.statusMounts.Load(); got != statusMountsBefore {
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
	if spy.selectedAgentID != "sa-2" || spy.openSig.Peek() {
		t.Fatalf("点击子智能体应回传 sa-2 并收拢胶囊：selected=%q open=%v", spy.selectedAgentID, spy.openSig.Peek())
	}
	assertCleanReactive(t, tt)
}

var _ = pane.PrimaryID
