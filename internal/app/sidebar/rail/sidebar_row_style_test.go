package rail

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestSidebarRowStyleDecoratorRenderHoverAndHotDisable(t *testing.T) {
	now := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	approvalTip := locales.In("zh-Hans").SidebarStatusApproval()
	doneTip := locales.In("zh-Hans").SidebarStatusDoneUnread()

	surfState := pluginsurface.NewState(nil)
	surfState.SetSurfaces([]pluginsurface.Surface{
		{
			Owner:      "plume.session-status-cards",
			Generation: "g1",
			SessionID:  "s-wait",
			Revision:   1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:s-wait",
				Priority:      55,
				SessionMark: &uischema.SessionMarkSpec{
					Tone:              uischema.ToneWarning,
					PillText:          "01:43",
					PillTooltip:       approvalTip,
					PillMono:          true,
					TrailingIcon:      "circle-help",
					TrailingTooltip:   approvalTip,
					HideLeadingStatus: true,
					HideUpdatedAt:     true,
				},
			},
		},
		{
			Owner:      "plume.session-status-cards",
			Generation: "g1",
			SessionID:  "s-done",
			Revision:   1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:s-done",
				Priority:      55,
				SessionMark: &uischema.SessionMarkSpec{
					Tone:              uischema.ToneSuccess,
					PillIcon:          "check",
					PillText:          "02:27",
					PillTooltip:       doneTip,
					PillMono:          true,
					HideLeadingStatus: true,
					HideUpdatedAt:     true,
				},
			},
		},
		{
			// 外部第三方插件沿用旧式 session_mark 文档（无 SessionMarkSpec）。
			Owner:      "com.vendor.sync",
			Generation: "g1",
			Revision:   1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:s-ext",
				Badge:         "SYNC",
				Icon:          "clock",
				Tooltip:       "外部同步中",
				Nodes:         []uischema.Node{{Kind: uischema.NodeBadge, Text: "sync", Tone: uischema.ToneInfo}},
			},
		},
	})

	a := &state.App{
		Sessions: []session.Summary{
			{ID: "s-wait", Title: "待审批任务", MessageCount: 1, UpdatedAt: now.Add(-5 * time.Minute).UnixMilli()},
			{ID: "s-done", Title: "已完成任务", MessageCount: 1, UpdatedAt: now.Add(-10 * time.Minute).UnixMilli()},
			{ID: "s-ext", Title: "外部插件装饰会话", MessageCount: 1, UpdatedAt: now.Add(-15 * time.Minute).UnixMilli()},
			{ID: "s-idle", Title: "普通空闲会话", MessageCount: 1, UpdatedAt: now.Add(-20 * time.Minute).UnixMilli()},
		},
		CurrentID:      "s-idle",
		SessionList:    sidebarsess.NewSessionListState(),
		PluginSurfaces: surfState,
	}

	h := &Host{
		Sessions: &sidebarsess.Host{
			HasPendingApprovalForSession: func(sid string) bool { return sid == "s-wait" },
			HasAnyOverlayOpen:            func() bool { return false },
		},
		IsSessionHighlightedInSidebar: func(sid string) bool { return sid == a.CurrentID },
	}
	nodes := []state.SessionTreeNode{
		{Summary: a.Sessions[0]},
		{Summary: a.Sessions[1]},
		{Summary: a.Sessions[2]},
		{Summary: a.Sessions[3]},
	}
	pal := kit.PlumePalette(true, state.AccentPresets[0].Color, 0.5)
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Box().Style(s.Width(280), s.Height(360), s.Padding(8)).Children(func() {
				BuildSessionTreeNodes(a, h, "sess-", "", nodes, []string{"s-wait", "s-done", "s-ext", "s-idle"}, false, now)
			})
		})
	}, 320, 400)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	// 1. 待审批、已完成与外部第三方 session_mark 均正常渲染胶囊及尾部问号图标。
	if !tester.HasText("01:43") || !tester.HasText("02:27") || !tester.HasText("SYNC") {
		t.Fatalf("应渲染 01:43、02:27 与外部 SYNC 胶囊，实际文本=%q", tester.Texts())
	}
	if _, ok := tester.Find(approvalTip); !ok {
		t.Fatalf("待审批行应渲染带语义标签 %q 的尾部问号图标", approvalTip)
	}

	// 2. 悬停在待审批会话行上时，胶囊自动隐藏让位给原生操作按钮，移开后恢复。
	waitRect, ok := tester.Find("待审批任务")
	if !ok {
		t.Fatal("未找到待审批任务行")
	}
	tester.MoveTo(ui.Point{X: waitRect.X + waitRect.W/2, Y: waitRect.Y + waitRect.H/2})
	tester.Frame()
	if tester.HasText("01:43") {
		t.Fatalf("悬停展示三按钮时应隐藏待审批胶囊避免叠字，实际文本=%q", tester.Texts())
	}
	tester.MoveTo(ui.Point{X: 310, Y: 390})
	tester.Frame()
	if !tester.HasText("01:43") {
		t.Fatalf("移开悬停后应恢复显示待审批胶囊 01:43，实际文本=%q", tester.Texts())
	}

	// 3. 清空 PluginSurfaces（模拟停用插件）后无需手动通知 DomainPlugins 即立即回退原生样式，零残留胶囊。
	surfState.SetSurfaces(nil)
	tester.Frame()
	if tester.HasText("01:43") || tester.HasText("02:27") || tester.HasText("SYNC") {
		t.Fatalf("清空 session_mark 快照后不应再渲染插件胶囊，实际文本=%q", tester.Texts())
	}
	assertCleanRailSignals(t, tester)
}
