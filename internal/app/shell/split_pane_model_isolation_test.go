// split_pane_model_isolation_test.go 验证双会话分屏与子窗格的模型/思考档位读写隔离，防止切焦联动跳变与跨会话串写。
package shell

import (
	"context"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func paneButtonContainsText(t *testing.T, h *harness, btnBounds ui.Rect, want string) bool {
	t.Helper()
	if btnBounds.W <= 0 || btnBounds.H <= 0 {
		return false
	}
	for _, info := range h.tester.AccessAll() {
		if info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			continue
		}
		cx := info.Bounds.X + info.Bounds.W/2
		cy := info.Bounds.Y + info.Bounds.H/2
		inside := cx >= btnBounds.X-1 && cx <= btnBounds.X+btnBounds.W+1 &&
			cy >= btnBounds.Y-1 && cy <= btnBounds.Y+btnBounds.H+1
		if inside && (strings.Contains(info.Name, want) || strings.Contains(info.Description, want)) {
			return true
		}
	}
	return false
}

func TestSplitPaneModelAndThinkingIndependentAcrossFocusSwitch(t *testing.T) {
	h := newSplitE2EHarness(t)
	m := locales.In("zh-Hans")
	ctx := context.Background()

	modelA := h.app.Models[0].Id
	modelB := h.app.Models[1].Id
	s1, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title: "会话 A", TitleEdited: true, Model: modelA, ThinkingEffort: string(llm.ThinkingLow),
	})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title: "会话 B", TitleEdited: true, Model: modelB, ThinkingEffort: string(llm.ThinkingHigh),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = []session.Summary{s2, s1}

	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)
	openSplitViaSidebarMenu(t, h, m, s2.ID)
	h.settle()

	if !h.app.Composer.Panes.IsSplit() || h.app.Composer.Panes.Primary == nil || h.app.Composer.Panes.Secondary == nil {
		t.Fatalf("应进入双会话分屏态：primary=%v secondary=%v", h.app.Composer.Panes.Primary, h.app.Composer.Panes.Secondary)
	}

	assertBothPanesIndependent := func(stage string) {
		t.Helper()
		h.settle()
		lowLabel := m.SettingsThinkingLow()
		highLabel := m.SettingsThinkingHigh()
		if !h.tester.HasText("模型 A") || !h.tester.HasText("模型 B") {
			t.Fatalf("%s：双分屏应同时显示「模型 A」与「模型 B」，实际画面=%q", stage, h.tester.Texts())
		}
		if !h.tester.HasText(lowLabel) || !h.tester.HasText(highLabel) {
			t.Fatalf("%s：双分屏应同时显示「%s」与「%s」，实际画面=%q", stage, lowLabel, highLabel, h.tester.Texts())
		}
		leftRect := h.app.Composer.Panes.Primary.PaneRect
		rightRect := h.app.Composer.Panes.Secondary.PaneRect
		if !paneButtonContainsText(t, h, leftRect, "模型 A") {
			t.Fatalf("%s：左屏(%s) 应显示「模型 A」，rect=%+v", stage, h.app.Composer.Panes.Primary.SessionID, leftRect)
		}
		if !paneButtonContainsText(t, h, rightRect, "模型 B") {
			t.Fatalf("%s：右屏(%s) 应显示「模型 B」，rect=%+v", stage, h.app.Composer.Panes.Secondary.SessionID, rightRect)
		}
		if !paneButtonContainsText(t, h, leftRect, lowLabel) {
			t.Fatalf("%s：左屏(%s) 应显示思考档位「%s」", stage, h.app.Composer.Panes.Primary.SessionID, lowLabel)
		}
		if !paneButtonContainsText(t, h, rightRect, highLabel) {
			t.Fatalf("%s：右屏(%s) 应显示思考档位「%s」", stage, h.app.Composer.Panes.Secondary.SessionID, highLabel)
		}
		if sum1, ok := h.app.FindSession(s1.ID); !ok || sum1.Model != modelA || sum1.ThinkingEffort != string(llm.ThinkingLow) {
			t.Fatalf("%s：s1 持久化模型/思考不应被改写，got=%+v", stage, sum1)
		}
		if sum2, ok := h.app.FindSession(s2.ID); !ok || sum2.Model != modelB || sum2.ThinkingEffort != string(llm.ThinkingHigh) {
			t.Fatalf("%s：s2 持久化模型/思考不应被改写，got=%+v", stage, sum2)
		}
	}

	assertBothPanesIndependent("初始分屏(右屏聚焦 s2)")

	// 点击左屏内容区将焦点切到 s1。
	leftRect := h.app.Composer.Panes.Primary.PaneRect
	h.tester.ClickAt(ui.Point{X: leftRect.X + leftRect.W/2, Y: leftRect.Y + 80})
	if h.app.CurrentID != s1.ID {
		t.Fatalf("点击左屏后 CurrentID 应切到 %q，实际=%q", s1.ID, h.app.CurrentID)
	}
	assertBothPanesIndependent("切焦至左屏 s1 后")

	// 再点击右屏内容区将焦点切回 s2。
	rightRect := h.app.Composer.Panes.Secondary.PaneRect
	h.tester.ClickAt(ui.Point{X: rightRect.X + rightRect.W/2, Y: rightRect.Y + 80})
	if h.app.CurrentID != s2.ID {
		t.Fatalf("点击右屏后 CurrentID 应切到 %q，实际=%q", s2.ID, h.app.CurrentID)
	}
	assertBothPanesIndependent("切焦回右屏 s2 后")
}

func TestSplitPaneChildPaneAnchorModelAndThinkingWriteDoesNotPolluteMainSession(t *testing.T) {
	h := newSplitE2EHarness(t)
	ctx := context.Background()

	mainSess, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	childSess, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	modelA := h.app.Models[0].Id
	modelB := h.app.Models[1].Id
	mainSess, err = h.store.SetModelAndThinking(ctx, mainSess.ID, modelA, string(llm.ThinkingLow))
	if err != nil {
		t.Fatal(err)
	}
	childSess, err = h.store.SetModelAndThinking(ctx, childSess.ID, modelA, string(llm.ThinkingLow))
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = []session.Summary{childSess, mainSess}

	h.app.sessions.OpenSession(mainSess.ID)
	waitSessionLoaded(t, h, mainSess.ID)
	if h.app.ModelIdx != 0 {
		t.Fatalf("主会话初始 ModelIdx 应为 0，实际=%d", h.app.ModelIdx)
	}

	childPane := pane.NewChatPane("child-sidechat-1", pane.ModeChild)
	childPane.SessionID = childSess.ID

	// 打开锚定到子窗格的模型菜单并通过界面点击选择「模型 B」。
	mainWin := h.app.MainWindow()
	childPS := mainWin.EnsurePane(childPane)
	childPS.ModelMenu.Open = true
	mainWin.SetAnchorPane(childPane)
	childPS.SyncModelMenuSignals()
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click("模型 B"); err != nil {
		t.Fatalf("点击模型菜单中的「模型 B」失败: %v，texts=%q", err, h.tester.Texts())
	}
	h.applyUntil("子会话模型写入完成", func() bool {
		got, err := h.store.Get(ctx, childSess.ID)
		return err == nil && got.Model == modelB
	})

	if mainGot, err := h.store.Get(ctx, mainSess.ID); err != nil || mainGot.Model != modelA {
		t.Fatalf("子窗格切模型不应污染主会话持久化模型：got=%q err=%v", mainGot.Model, err)
	}
	if sumMain, ok := h.app.FindSession(mainSess.ID); !ok || sumMain.Model != modelA {
		t.Fatalf("子窗格切模型不应污染主会话内存摘要：got=%+v", sumMain)
	}
	if h.app.ModelIdx != 0 {
		t.Fatalf("子窗格切模型不应改写主窗口 ModelIdx：got=%d want=0", h.app.ModelIdx)
	}

	// 打开锚定到子窗格的思考强度弹层，向最右端点击切换为最高档。
	childPS.ThinkingOpen = true
	mainWin.SetAnchorPane(childPane)
	childPS.SyncThinkingSignals()
	h.app.Signals.Notify()
	h.settle()
	var sliderRect ui.Rect
	for _, info := range h.tester.AccessAll() {
		if info.Role == ui.RoleSlider && info.Bounds.W > 0 {
			sliderRect = info.Bounds
			break
		}
	}
	if sliderRect.W <= 0 {
		t.Fatalf("未找到思考强度滑杆控件，access=%+v", h.tester.AccessAll())
	}
	h.tester.ClickAt(ui.Point{X: sliderRect.X + sliderRect.W - 4, Y: sliderRect.Y + sliderRect.H/2})
	h.applyUntil("子会话思考档位写入完成", func() bool {
		got, err := h.store.Get(ctx, childSess.ID)
		return err == nil && got.ThinkingEffort != string(llm.ThinkingLow) && got.ThinkingEffort != ""
	})

	if mainGot, err := h.store.Get(ctx, mainSess.ID); err != nil || mainGot.ThinkingEffort != string(llm.ThinkingLow) {
		t.Fatalf("子窗格改思考档位不应污染主会话：got=%q err=%v", mainGot.ThinkingEffort, err)
	}
}

func TestSplitPaneModelForSessionWithoutExplicitModelDoesNotLeakActiveModelIdx(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.Model = ""
	h.app.Gateway.DefaultModel = "company/a" // Models[0]

	sA := session.Summary{ID: "sess-a", Model: h.app.Models[1].Id}
	sB := session.Summary{ID: "sess-b", Model: ""}
	h.app.Sessions = []session.Summary{sA, sB}
	h.app.CurrentID = sA.ID
	h.app.SyncSessionModelAndEffortOnSwitch()
	if h.app.ModelIdx != 1 {
		t.Fatalf("激活 sA 后 ModelIdx 应为 1，实际=%d", h.app.ModelIdx)
	}

	got, ok := h.app.ModelForSession(sB.ID)
	if !ok {
		t.Fatal("ModelForSession(sB) 应返回有效模型")
	}
	if got.Id != h.app.Models[0].Id {
		t.Fatalf("未显式指定模型的 sB 应回退网关默认模型 %q，不应串用激活面板模型 %q", h.app.Models[0].Id, got.Id)
	}
}

func TestSplitPaneConfirmModelSwitchResendDoesNotCorruptOtherActivePaneModelIdx(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	s1, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	modelA := h.app.Models[0].Id
	modelB := h.app.Models[1].Id
	s1, err = h.store.SetModelAndThinking(ctx, s1.ID, modelA, "")
	if err != nil {
		t.Fatal(err)
	}
	s2, err = h.store.SetModelAndThinking(ctx, s2.ID, modelA, "")
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = []session.Summary{s2, s1}
	h.app.Views[s1.ID] = &state.SessionView{
		Id:       s1.ID,
		Cancel:   func() {},
		Messages: []*state.ChatMessage{{Id: 1, Mine: true, Seq: 0, Text: "提问"}},
	}

	// s1 挂起切到 modelB 的确认弹窗后，用户将激活焦点切到 s2（使用 modelA，ModelIdx=0）。
	h.app.CurrentID = s2.ID
	h.app.SyncSessionModelAndEffortOnSwitch()
	if h.app.ModelIdx != 0 {
		t.Fatalf("s2 激活时 ModelIdx 应为 0，实际=%d", h.app.ModelIdx)
	}

	h.app.MainWindow().Confirms.ModelSwitch = &state.ModelSwitchConfirmState{
		SessionID: s1.ID,
		ModelID:   modelB,
		ModelIdx:  1,
	}
	chatmodelmenu.ConfirmModelSwitchAndResend(&h.app.App, &h.app.chat.modelmenu)

	if sum1, ok := h.app.FindSession(s1.ID); !ok || sum1.Model != modelB {
		t.Fatalf("确认后 s1 应切换为 %q，实际=%+v", modelB, sum1)
	}
	if h.app.ModelIdx != 0 {
		t.Fatalf("非激活会话 s1 确认切模型不应污染当前激活会话 s2 的 ModelIdx：got=%d want=0", h.app.ModelIdx)
	}
}

func TestModelWriteDoesNotReplaceConcurrentSessionFields(t *testing.T) {
	h := newSplitE2EHarness(t)
	a := h.app
	sum, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{Model: a.Models[0].Id})
	if err != nil {
		t.Fatal(err)
	}
	a.CurrentID = sum.ID
	a.Sessions = []session.Summary{sum}
	callbacks := make(chan func(), 32)
	a.RT.BindDispatch(func(fn func()) { callbacks <- fn })
	chatmodelmenu.ChooseModel(&a.App, &a.chat.modelmenu, 1)
	a.RT.FlushDB()
	a.Sessions[0].Title = "新标题"
	a.Sessions[0].Pinned = true
	a.Sessions[0].Unread = true
	for len(callbacks) > 0 {
		(<-callbacks)()
	}
	if got := a.Sessions[0]; got.Model != a.Models[1].Id || got.Title != "新标题" || !got.Pinned || !got.Unread {
		t.Fatalf("模型回包覆盖了其他字段 model=%q title=%q pinned=%v unread=%v", got.Model, got.Title, got.Pinned, got.Unread)
	}
	a.RT.Data.DBWriter.Close()
	chatmodelmenu.ChooseModel(&a.App, &a.chat.modelmenu, 0)
	if a.Sessions[0].Model != a.Models[1].Id || a.ModelIdx != 1 {
		t.Fatal("写队列拒绝后仍显示未保存的模型")
	}
}
