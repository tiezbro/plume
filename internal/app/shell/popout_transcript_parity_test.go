// popout_transcript_parity_test.go 真渲染回归验证独立会话窗完整复用主窗口消息流、顶栏菜单、环境卡、双窗独立视口及跨窗动作隔离。
package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	style "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func TestPopoutTranscriptFullParityToolsThinkingAndFooter(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }
	seedPopoutParityModels(h.app)

	ctx := context.Background()
	s, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title: "完整消息流对齐", TitleEdited: true, Model: "magpie/m1",
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	h.app.Sessions = []session.Summary{s}
	h.app.Views[s.ID] = &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请帮我检查 README 并说明改动", Done: true, CreatedAt: now.Add(-5 * time.Second)},
			{
				Id:                 2,
				Seq:                1,
				Mine:               false,
				Thinking:           "先读取 README.md 确认结构，再整理结论。",
				ThinkingStartedAt:  now.Add(-4 * time.Second),
				ThinkingDurationMs: 2000,
				ToolCalls: []*state.ToolCallEntry{
					{
						Id:      "tc-1",
						Name:    "read",
						Input:   json.RawMessage(`{"path":"README.md"}`),
						Summary: "ok",
						Result:  "# Plume\nhello world",
						Done:    true,
					},
				},
				Text:       "已经核对完成，一切正常。",
				Done:       true,
				ModelID:    "magpie/m1",
				Usage:      &llm.Usage{Input: 1200, Output: 300, Total: 1500},
				CreatedAt:  now.Add(-4 * time.Second),
				FinishedAt: now,
			},
		},
	}

	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, s.ID)
	sw := h.app.Panels.SessionWindows[s.ID]
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 820, 660)
	swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
	swTester.Frame()

	m := locales.In("zh-Hans")
	joined := strings.Join(swTester.Texts(), "\n")

	// 1. 不再渲染旧版简化版静态工具计数，而是复用主窗口完整工具组、思考行与正文。
	if strings.Contains(joined, m.WindowToolCallsSummary(1)) {
		t.Fatalf("独立窗应复用主消息流工具组而非旧版静态摘要 %q，texts=%v", m.WindowToolCallsSummary(1), swTester.Texts())
	}
	if !strings.Contains(joined, "已经核对完成，一切正常。") {
		t.Fatalf("独立窗应渲染助手回复正文，texts=%v", swTester.Texts())
	}
	if !strings.Contains(joined, "README.md") {
		t.Fatalf("独立窗应渲染真实工具组条目（含 README.md），texts=%v", swTester.Texts())
	}

	// 2. 顶栏具备主窗口同款会话「更多」操作按钮与环境卡片开关。
	if _, ok := swTester.Find(m.SidebarSessionActions()); !ok {
		t.Fatalf("独立窗顶栏应渲染会话操作菜单按钮 %q，texts=%v", m.SidebarSessionActions(), swTester.Texts())
	}
	if _, ok := swTester.Find(m.EnvToggleLabel()); !ok {
		t.Fatalf("独立窗顶栏应渲染环境卡片开关按钮 %q，texts=%v", m.EnvToggleLabel(), swTester.Texts())
	}
}

func TestPopoutSameSessionDualWindowViewportAndEnvCardIsolation(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }
	seedPopoutParityModels(h.app)

	ctx := context.Background()
	s, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title: "双窗同开同一会话", TitleEdited: true, Model: "magpie/m1",
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	msgs := make([]*state.ChatMessage, 0, 24)
	for i := 0; i < 12; i++ {
		msgs = append(msgs,
			&state.ChatMessage{
				Id: i*2 + 1, Seq: i * 2, Mine: true,
				Text: fmt.Sprintf("第 %d 轮提问：请详细展开说明多窗口独立滚动视口的隔离行为。", i+1), Done: true, CreatedAt: now,
			},
			&state.ChatMessage{
				Id: i*2 + 2, Seq: i*2 + 1, Mine: false,
				Text: fmt.Sprintf("第 %d 轮回复：\n\n这是足够占满高度的回答段落，用于确认主窗口和独立窗口同时渲染同一会话时，滚动位置与未读提示互不覆写。", i+1), Done: true, CreatedAt: now, FinishedAt: now,
			},
		)
	}
	h.app.Sessions = []session.Summary{s}
	view := &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Messages:      msgs,
	}
	h.app.Views[s.ID] = view

	h.app.sessions.OpenSession(s.ID)
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, s.ID)
	sw := h.app.Panels.SessionWindows[s.ID]

	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 520)
	swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.tester.Frame()
	swTester.Frame()

	// 1. 两个窗口使用各自独立的 TranscriptViewport 与 EnvCard 实例。
	if h.app.TranscriptViewportFor(h.app.ActivePane(), view) != &view.TranscriptViewport {
		t.Fatal("主窗口应绑定 view.TranscriptViewport")
	}
	if h.app.TranscriptViewportFor(sw.Pane, view) != &sw.Viewport {
		t.Fatal("独立窗应绑定 sw.Viewport")
	}
	mainWin := h.app.MainWindow()
	swWin := sw.EnsureScope(&h.app.App)
	if h.app.EnvCardStateFor(h.app.ActivePane()) != &mainWin.EnvCard || h.app.EnvCardStateFor(sw.Pane) != &swWin.EnvCard {
		t.Fatal("主窗口与独立窗必须使用彼此独立的 EnvCard 状态")
	}

	// 2. 独立窗真实滚到顶部、主窗口保持贴底，流式新字到达仅在独立窗累计未读，不影响主窗口。
	sw.Viewport.ListEl.ScrollTo(0, style.Start)
	swTester.Frame()
	h.tester.Frame()
	if sw.Viewport.ListEl != nil && sw.Viewport.ListEl.AtEnd() {
		t.Fatal("独立窗滚动到顶部后应脱离贴底状态")
	}
	if view.ListEl == nil || !view.ListEl.AtEnd() {
		t.Fatal("主窗口未滚动时应继续保持贴底状态，不受独立窗滚动影响")
	}

	h.app.RecordUnreadIfAwayForSession(view)
	if view.UnreadWhileAway != 0 {
		t.Fatalf("主窗口仍在底部时不应累计未读：got=%d", view.UnreadWhileAway)
	}
	if sw.Viewport.UnreadWhileAway != 1 {
		t.Fatalf("独立窗已滚离底部时应独立累计未读：got=%d", sw.Viewport.UnreadWhileAway)
	}

	// 3. 在 780px 窄独立窗中点开悬浮环境卡片，仅独立窗打开，主窗口环境卡状态不受影响。
	mainWin.EnvCard.OverlayOpen = false
	swWin.EnvCard.OverlayOpen = false
	h.notifyAll()
	m := locales.In("zh-Hans")
	if err := swTester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("点击独立窗环境卡开关失败：%v", err)
	}
	swTester.Frame()
	h.tester.Frame()
	if !swWin.EnvCard.OverlayOpen {
		t.Fatal("窄独立窗点击环境卡开关后应打开独立窗的悬浮环境卡")
	}
	if mainWin.EnvCard.OverlayOpen {
		t.Fatal("打开独立窗环境卡不应串改主窗口的 EnvCard.OverlayOpen")
	}
}

func TestPopoutHeaderMenuLightboxAndConfirmDialogsIsolatedAndCleaned(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }
	seedPopoutParityModels(h.app)

	ctx := context.Background()
	sA, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "主窗隔离会话", TitleEdited: true})
	if err != nil {
		t.Fatal(err)
	}
	sB, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "独立窗隔离会话", TitleEdited: true})
	if err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(t.TempDir(), "sample.png")
	if err := os.WriteFile(imgPath, makeTinyTestPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	h.app.Sessions = []session.Summary{sB, sA}
	h.app.Views[sA.ID] = &state.SessionView{
		Id:            sA.ID,
		GroupExpanded: map[string]bool{},
		Messages:      []*state.ChatMessage{{Id: 1, Seq: 0, Mine: true, Text: "主窗消息", Done: true, CreatedAt: now}},
	}
	h.app.Views[sB.ID] = &state.SessionView{
		Id:            sB.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{
				Id: 10, Seq: 0, Mine: true, Text: "看这张图", Done: true, CreatedAt: now,
				Images: []llm.Content{{Type: "image", Path: imgPath, MediaType: "image/png", Name: "sample.png"}},
			},
			{Id: 11, Seq: 1, Mine: false, Text: "已查看", Done: true, CreatedAt: now, FinishedAt: now},
		},
	}

	h.app.sessions.OpenSession(sA.ID)
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, sB.ID)
	sw := h.app.Panels.SessionWindows[sB.ID]
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.tester.Frame()
	swTester.Frame()

	m := locales.In("zh-Hans")

	// 1. 独立窗顶栏「更多」菜单仅在独立窗渲染，主窗不得串弹；点击「重命名」后重命名弹窗亦仅在独立窗渲染。
	if err := swTester.Click(m.SidebarSessionActions()); err != nil {
		t.Fatalf("点击独立窗顶栏更多菜单失败：%v", err)
	}
	swTester.Frame()
	h.tester.Frame()
	if !swTester.HasText(m.SessionMenuRename()) || !swTester.HasText(m.SessionMenuViewTrace()) {
		t.Fatalf("独立窗顶栏菜单应展开完整操作项，texts=%v", swTester.Texts())
	}
	if h.tester.HasText(m.SessionMenuViewTrace()) {
		t.Fatalf("独立窗顶栏会话菜单不得串弹到主窗，main texts=%v", h.tester.Texts())
	}

	if err := swTester.Click(m.SessionMenuRename()); err != nil {
		t.Fatalf("点击独立窗重命名菜单项失败：%v", err)
	}
	swTester.Frame()
	h.tester.Frame()
	if !swTester.HasText(m.SessionRenameTitle()) {
		t.Fatalf("独立窗重命名弹窗应在独立窗内弹出，texts=%v", swTester.Texts())
	}
	if h.tester.HasText(m.SessionRenameTitle()) {
		t.Fatalf("独立窗重命名弹窗不得串弹到主窗，main texts=%v", h.tester.Texts())
	}

	// 2. 独立窗内触发重试确认框与图片灯箱，均只渲染于独立窗。
	h.app.SessionList.Rename = nil
	h.app.RequestRetryConfirmation(sw.Pane.ID, sB.ID)
	h.app.OpenImageLightboxFor(sw.Pane.ID, []state.LightboxImage{{Path: imgPath, Title: "sample.png"}}, 0)
	h.notifyAll()
	swTester.Frame()
	h.tester.Frame()
	if !swTester.HasText(m.RetryConfirmTitle()) {
		t.Fatalf("独立窗重试确认框应渲染在独立窗内，texts=%v", swTester.Texts())
	}
	if h.tester.HasText(m.RetryConfirmTitle()) {
		t.Fatalf("独立窗重试确认框不得串弹到主窗，main texts=%v", h.tester.Texts())
	}
	swWin := sw.EnsureScope(&h.app.App)
	if swWin.Lightbox.Active == nil || swWin.Lightbox.Active.PaneID != sw.Pane.ID {
		t.Fatalf("灯箱应归属独立窗格 %q，got=%+v", sw.Pane.ID, swWin.Lightbox.Active)
	}
	if h.app.MainWindow().Lightbox.Active != nil {
		t.Fatalf("独立窗灯箱不得串写主窗：got=%+v", h.app.MainWindow().Lightbox.Active)
	}

	// 3. 挂载文件候选菜单与撤回确认后直接关闭独立窗，全部瞬态必须彻底清零。
	swWin.SetConfirmTarget(sw.Pane.ID, sB.ID)
	swWin.Confirms.Revert = &state.RevertConfirmState{SessionID: sB.ID}
	swWin.FileCandidates = &state.FileCandidatesMenuState{PaneID: sw.Pane.ID, Candidates: []string{"README.md"}}
	deskwin.CloseSessionWindow(&h.app.App, sB.ID)
	if h.app.Window(swWin.WindowID) != nil || swWin.Confirms.Retry != nil || swWin.Confirms.Revert != nil || swWin.Lightbox.Active != nil ||
		swWin.FileCandidates != nil || h.app.SessionList.Menu != nil ||
		swWin.AnchorPaneID != "" || swWin.Confirms.TargetPaneID != "" {
		t.Fatalf("关闭独立窗后必须清空所有归属浮层与确认框态：winAlive=%v retry=%v revert=%v lb=%v fc=%v menu=%v anchor=%q target=%q",
			h.app.Window(swWin.WindowID) != nil, swWin.Confirms.Retry != nil, swWin.Confirms.Revert != nil, swWin.Lightbox.Active != nil,
			swWin.FileCandidates != nil, h.app.SessionList.Menu != nil, swWin.AnchorPaneID, swWin.Confirms.TargetPaneID)
	}
}

func TestPopoutMainPanelActionsFocusMainWindow(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }
	seedPopoutParityModels(h.app)

	focusCalls := 0
	h.app.Host.FocusMainWindow = func() { focusCalls++ }

	ctx := context.Background()
	s, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "主窗聚焦测试", TitleEdited: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	h.app.Sessions = []session.Summary{s}
	h.app.Views[s.ID] = &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "试一下", Done: true, CreatedAt: now},
			{Id: 2, Seq: 1, Mine: false, Failed: "API key 无效", FailedHint: "check-key", Done: true, CreatedAt: now, FinishedAt: now},
		},
	}

	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, s.ID)
	sw := h.app.Panels.SessionWindows[s.ID]
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
	swTester.Frame()

	m := locales.In("zh-Hans")

	// 1. 独立窗顶栏菜单点击「查看诊断轨迹」，应在主窗打开面板并唤起主窗。
	if err := swTester.Click(m.SidebarSessionActions()); err != nil {
		t.Fatalf("点击顶栏更多菜单失败：%v", err)
	}
	swTester.Frame()
	if err := swTester.Click(m.SessionMenuViewTrace()); err != nil {
		t.Fatalf("点击查看诊断轨迹失败：%v", err)
	}
	swTester.Frame()
	if focusCalls != 1 {
		t.Fatalf("独立窗点击查看轨迹应唤起主窗口 1 次，got=%d", focusCalls)
	}

	// 2. 独立窗失败卡片点击「去设置」，应打开主窗设置并再次唤起主窗。
	if err := swTester.Click(m.ChatGoToSettings()); err != nil {
		t.Fatalf("点击失败卡片设置入口失败：%v", err)
	}
	swTester.Frame()
	if !h.app.Settings.SettingsOpen || focusCalls != 2 {
		t.Fatalf("独立窗点击失败卡设置按钮应打开设置并唤起主窗：settings=%v focusCalls=%d", h.app.Settings.SettingsOpen, focusCalls)
	}
}
