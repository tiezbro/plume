// regression_p4_test.go 验证 Phase P4 输入区改造：流式期排队条不触发 OnCleanup 断拖拽、
// 附件条打字/流式零重建、补全菜单 ↑/↓ 零重建以及上下文圆环句柄不重建，且零响应式诊断告警。
package composer

import (
	"testing"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func assertP4ComposerClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	assertComposerReactiveClean(t, tt)
}

func newP4ComposerTestApp() *state.App {
	return &state.App{Views: map[string]*state.SessionView{}}
}

func TestQueueStripStreamDomainChatDoesNotBreakDragOrRebuild(t *testing.T) {
	a := newP4ComposerTestApp()
	a.Prefs.ReduceMotion = "on"
	sv := &state.SessionView{
		Id:     "sess-queue-p4",
		Cancel: func() {},
		Queue: []session.QueueItem{
			{ID: "q1", Text: "第一条排队消息"},
			{ID: "q2", Text: "第二条排队消息"},
		},
	}
	a.CurrentID = sv.Id
	a.Views[sv.Id] = sv

	pal := theme.Compute(false, s.Hex("#339cff"), 0.5)
	pal.Reduced = true
	v := newView(a, &Host{})

	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			v.buildQueueStripFor(sv, v.composerBinding(a.ActivePane()))
		})
	}, 640, 360)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// 模拟用户正在拖拽排序 q1。
	sv.QueueDragging = true
	sv.QueueDragID = "q1"
	sv.QueueDragFrom = 0
	sv.QueueDragTo = 1
	sv.QueueDragDeltaY = 24

	before := tt.Stats()
	for i := range 6 {
		sv.Messages = append(sv.Messages, &state.ChatMessage{Id: i + 1, Text: "流式输出中"})
		a.Signals.Notify(kit.DomainChat)
		tt.Frame()
	}
	after := tt.Stats()
	if !sv.QueueDragging || sv.QueueDragID != "q1" {
		t.Fatalf("流式期间 DomainChat 变更不应触发 OnCleanup 断开拖拽：dragging=%v id=%q", sv.QueueDragging, sv.QueueDragID)
	}
	if after.Made != before.Made {
		t.Fatalf("流式期间排队列表 ID 未变时应零节点重建：before=%d after=%d", before.Made, after.Made)
	}
	assertP4ComposerClean(t, tt)
}

func TestAttachmentStripTypingAndStreamZeroRebuild(t *testing.T) {
	a := newP4ComposerTestApp()
	a.Prefs.ReduceMotion = "on"
	cp := a.ActivePane()
	a.Composer.Attachments = []state.PendingAttachment{
		{Id: "att-1", Name: "shot-1.png", IsImage: true, MediaPath: "/tmp/shot-1.png"},
		{Id: "att-2", Name: "shot-2.png", IsImage: true, MediaPath: "/tmp/shot-2.png"},
	}
	a.Composer.AttachmentChips.Version = 1

	pal := theme.Compute(false, s.Hex("#339cff"), 0.5)
	pal.Reduced = true
	v := newView(a, &Host{})
	pc := v.composerBinding(cp)

	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			v.buildAttachmentStripFor(pc, func() float32 { return 560 })
		})
	}, 640, 240)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	before := tt.Stats()
	for _, ch := range []string{"h", "he", "hel", "hell", "hello"} {
		pc.draft.Input = ch
		a.Signals.Notify(kit.DomainComposer)
		a.Signals.Notify(kit.DomainChat)
		tt.Frame()
	}
	after := tt.Stats()
	if after.Made != before.Made {
		t.Fatalf("打字与流式期间附件缩略图条应零重建：before=%d after=%d", before.Made, after.Made)
	}
	assertP4ComposerClean(t, tt)
}

func TestAutocompleteMenuArrowKeysZeroRebuild(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kind  state.ComposerTriggerKind
		items []state.AcItem
	}{
		{
			name: "Slash",
			kind: state.TriggerSlash,
			items: []state.AcItem{
				{Id: "clear", Kind: state.AcKindClear, GroupKey: "builtin", Group: "命令", Title: "/clear", Subtitle: "开始新对话", Icon: icons.Eraser},
				{Id: "compact", Kind: state.AcKindCommand, GroupKey: "builtin", Group: "命令", Title: "/compact", Subtitle: "压缩上下文", Icon: icons.Minimize2},
				{Id: "plan", Kind: state.AcKindCommand, GroupKey: "builtin", Group: "命令", Title: "/plan", Subtitle: "规划模式", Icon: icons.Terminal},
			},
		},
		{
			name: "AtMention",
			kind: state.TriggerAt,
			items: []state.AcItem{
				{Id: "f1", Kind: state.AcKindFile, GroupKey: "files", Group: "文件", Title: "main.go", Subtitle: "cmd/main.go", Icon: icons.FileText},
				{Id: "f2", Kind: state.AcKindFile, GroupKey: "files", Group: "文件", Title: "chat.go", Subtitle: "internal/chat.go", Icon: icons.FileText},
				{Id: "f3", Kind: state.AcKindFile, GroupKey: "files", Group: "文件", Title: "view.go", Subtitle: "internal/view.go", Icon: icons.FileText},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newP4ComposerTestApp()
			a.Prefs.ReduceMotion = "on"
			a.Composer.Ac.Open = true
			a.Composer.Ac.Trigger = state.ComposerTrigger{Kind: tc.kind}
			a.Composer.Ac.Items = tc.items
			a.Composer.Ac.Active = 0

			pal := theme.Compute(false, s.Hex("#339cff"), 0.5)
			pal.Reduced = true

			tt := ui.NewTester(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End), s.Padding(24)).Children(func() {
					ui.Box().Key("anchor").Style(s.Width(480), s.Height(40)).Ref(&a.Composer.ComposerHandle)
				})
				BuildComposerAutocompletePopover(a, nil)
			}, 720, 480)
			defer tt.Close()
			tt.Frame()
			tt.Frame()

			before := tt.Stats()
			for _, step := range []struct {
				key  ui.Key
				want int
			}{
				{ui.KeyDown, 1},
				{ui.KeyDown, 2},
				{ui.KeyUp, 1},
				{ui.KeyUp, 0},
			} {
				if !HandleAutocompleteKey(a, nil, step.key, 0) {
					t.Fatalf("补全菜单应处理方向键 %v", step.key)
				}
				tt.Frame()
				if a.Composer.Ac.Active != step.want {
					t.Fatalf("方向键 %v 后 Active 应为 %d，got=%d", step.key, step.want, a.Composer.Ac.Active)
				}
			}
			after := tt.Stats()
			if after.Made != before.Made {
				t.Fatalf("补全菜单按 ↑/↓ 应零节点重建：before=%d after=%d", before.Made, after.Made)
			}
			assertP4ComposerClean(t, tt)
		})
	}
}

func TestComposerSteerPlaceholdersLocaleRoundTrip(t *testing.T) {
	zh := locales.In("zh-Hans")
	en := locales.In("en")

	compactZh := composerLivePlaceholderFor(zh, true, nil, 360)
	fullZh := composerLivePlaceholderFor(zh, true, nil, 640)
	if compactZh != zh.ChatComposerPlaceholderSteerCompact() || fullZh != zh.ChatComposerPlaceholderSteerFull() {
		t.Fatalf("中文态运行占位不符：compact=%q full=%q", compactZh, fullZh)
	}

	compactEn := composerLivePlaceholderFor(en, true, nil, 360)
	fullEn := composerLivePlaceholderFor(en, true, nil, 640)
	if compactEn != en.ChatComposerPlaceholderSteerCompact() || fullEn != en.ChatComposerPlaceholderSteerFull() {
		t.Fatalf("英文态运行占位不符：compact=%q full=%q", compactEn, fullEn)
	}
	for _, txt := range []string{compactEn, fullEn} {
		for _, r := range txt {
			if unicode.Is(unicode.Han, r) {
				t.Fatalf("英文态运行占位残留中文字符: %q", txt)
			}
		}
	}
}

func TestComposerPlaceholderShowsApprovalPromptWhenWaiting(t *testing.T) {
	zh := locales.In("zh-Hans")
	if got := composerPlaceholderWithApprovalFor(zh, true, true, nil, 640); got != zh.ChatComposerPlaceholderApproval() {
		t.Fatalf("等待审批且运行中应优先显示审批占位符：got=%q want=%q", got, zh.ChatComposerPlaceholderApproval())
	}
	if got := composerPlaceholderWithApprovalFor(zh, true, true, nil, 320); got != zh.ChatComposerPlaceholderApproval() {
		t.Fatalf("窄屏等待审批也应显示审批占位符：got=%q want=%q", got, zh.ChatComposerPlaceholderApproval())
	}

	a := newP4ComposerTestApp()
	a.CurrentID = "s-ap"
	a.Views["s-ap"] = &state.SessionView{Id: "s-ap", Cancel: func() {}}
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s-ap"
	v := newView(a, nil)
	pc := v.composerBinding(cp)

	if v.waitingApprovalForPane(pc) {
		t.Fatal("无挂起审批时 waitingApprovalForPane 应为 false")
	}
	// 普通审批请求（由 approvalBannerSuppressesInlineCard 捕获）。
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindApproval,
		Req:  agent.ApprovalRequest{ID: "ap-1", SessionID: "s-ap", ToolName: "bash"},
	}}
	if !v.waitingApprovalForPane(pc) {
		t.Fatal("存在挂起审批请求时 waitingApprovalForPane 应为 true")
	}
	// 主窗格计划审批请求（由对话流计划卡承接，也应返回 true）。
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind:        statewf.RequestKindPlan,
		Req:         agent.ApprovalRequest{ID: "plan-1", SessionID: "s-ap"},
		PlanPayload: &statewf.PlanPayload{Title: "计划"},
	}}
	if !v.waitingApprovalForPane(pc) {
		t.Fatal("存在主窗格挂起计划审批时 waitingApprovalForPane 应为 true")
	}
}
