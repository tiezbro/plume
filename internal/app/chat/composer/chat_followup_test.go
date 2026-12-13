package composer

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestComposerFollowupGhostAndTabAccept(t *testing.T) {
	sv := &state.SessionView{
		Id: "s-top",
		Messages: []*state.ChatMessage{
			{Id: 1, Mine: false, Done: true, Text: "分析已完成。\n:followup[顺便补充单元测试]"},
		},
	}
	a := &state.App{
		CurrentID: "s-top",
		Sessions: []session.Summary{
			{ID: "s-top"},
			{ID: "s-sub", ParentSessionID: "s-top", Owner: "plume.subagents"},
		},
		Views: map[string]*state.SessionView{
			"s-top": sv,
			"s-sub": {Id: "s-sub", Messages: sv.Messages},
		},
	}
	v := newView(a, nil)
	p := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.5)
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s-top"

	// 1. 条件矩阵校验：空框空闲顶层会话返回建议；生成中、有草稿、停在工具调用、子会话、插件停用均不返回。
	pc := v.composerBinding(cp)
	if got := v.activeFollowupSuggestionFor(sv, &pc, false); got != "顺便补充单元测试" {
		t.Fatalf("应提取 :followup 建议，got=%q", got)
	}
	if got := v.activeFollowupSuggestionFor(sv, &pc, true); got != "" {
		t.Fatalf("生成中不应展示 :followup，got=%q", got)
	}
	sv.Messages[0].ToolCalls = []*state.ToolCallEntry{{Id: "t1", Name: "read", Done: true}}
	if got := v.activeFollowupSuggestionFor(sv, &pc, false); got != "" {
		t.Fatalf("末条停在工具调用上不应展示 :followup，got=%q", got)
	}
	sv.Messages[0].ToolCalls = nil

	cp.SessionID = "s-sub"
	subPC := v.composerBinding(cp)
	if got := v.activeFollowupSuggestionFor(a.Views["s-sub"], &subPC, false); got != "" {
		t.Fatalf("子会话不应展示 :followup，got=%q", got)
	}
	cp.SessionID = "s-top"

	// 2. 真渲染空框显示幽灵建议，聚焦后按 Tab 一键填入输入框。
	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		v.buildComposerFor(false, cp)
	}, 900, 320)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("顺便补充单元测试") {
		t.Fatalf("空框应显示 :followup 幽灵建议，texts=%q", tt.Texts())
	}

	// 聚焦输入框并按 Tab 填入。
	if r, ok := tt.Find("顺便补充单元测试"); ok {
		tt.ClickAt(ui.Point{X: r.X + 10, Y: r.Y + r.H/2})
		tt.Frame()
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if a.Composer.Input != "顺便补充单元测试" {
		t.Fatalf("按 Tab 后应将幽灵建议填入输入框，got=%q", a.Composer.Input)
	}
	assertCleanReactive(t, tt)

	// 3. 关闭偏好开关后清空输入框也不再展示幽灵建议。
	a.Composer.Input = ""
	a.Prefs.SetNativeUIEnabled(false)
	a.Signals.Notify(kit.DomainComposer, kit.DomainSettings)
	pcAfter := v.composerBinding(cp)
	if got := v.activeFollowupSuggestionFor(sv, &pcAfter, false); got != "" {
		t.Fatalf("原生界面开关关闭后不应展示 :followup，got=%q", got)
	}
}

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked signal reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites detected: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("StaticEffects detected: %v", got)
	}
}

func TestQueueItemPreviewStripsInterfaceValues(t *testing.T) {
	q := session.QueueItem{
		ID:   "q1",
		Text: "确认上线\n\n<interface-values>\n{\"env\":\"prod\"}\n</interface-values>",
	}
	got := queueItemPreview(q, locales.In("zh-Hans"))
	if got != "确认上线" {
		t.Fatalf("队列预览回落 q.Text 时必须剥离 <interface-values>，实际=%q", got)
	}
}
