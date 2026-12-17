// main_test.go 提供 shell 无头交互测试脚手架（harness/scriptedModel），并验证基础发送、停止、运行指示器与网关模型选择。
package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chatrun "plume/internal/app/chat/running"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// scriptedModel 每收到 next 里的一段就吐一段，next 关掉时答完，ctx 取消时按停下收尾。
type scriptedModel struct {
	next chan string
}

func (m *scriptedModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	text := ""
	reply := func(stopReason string) (llm.Message, error) {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: text}}, StopReason: stopReason, Timestamp: time.Now().UnixMilli()}, nil
	}
	for {
		select {
		case <-ctx.Done():
			return reply(llm.StopAborted)
		case part, ok := <-m.next:
			if !ok {
				return reply(llm.StopDone)
			}
			text += part
			onText(part)
		}
	}
}

// harness 把后台送回主线程的更新排成队，由测试在自己的 goroutine 上执行，模拟 Window.Update。
type harness struct {
	t       *testing.T
	app     *app
	ctx     *ui.Context
	tester  *ui.Tester
	store   *session.Store
	model   *scriptedModel
	usedIDs []string
	updates chan func()
	// viewRuns 统计根视图函数的执行次数：1.0 保留模式下只应在挂载时执行一次，
	// 切换语言等操作若让它再次执行，说明整窗视图被销毁重建。
	viewRuns      int
	closedTesters map[*ui.Tester]bool
}

func (h *harness) now() time.Time {
	if h.ctx != nil {
		return h.ctx.Now()
	}
	return time.Unix(1_000_000, 0)
}

func (h *harness) notifyAll() {
	h.app.Signals.Notify()
}

func (h *harness) panelRect() ui.Rect {
	if h == nil || h.app == nil || h.app.panelCtrl == nil {
		return ui.Rect{}
	}
	handle := h.app.panelCtrl.PanelHandle()
	if !handle.Valid() {
		return ui.Rect{}
	}
	r := handle.Bounds()
	if r.W <= 0 || r.H <= 0 {
		return ui.Rect{}
	}
	return r
}

func (h *harness) setPanelOpen(open bool) {
	if h == nil || h.app == nil || h.app.panelCtrl == nil {
		return
	}
	if open {
		if !h.app.panelCtrl.IsPanelOpen() {
			panelframe.OpenPanel(&h.app.App, &h.app.panels.frame)
		}
		return
	}
	if h.app.panelCtrl.IsPanelOpen() {
		panelframe.TogglePanel(&h.app.App, &h.app.panels.frame)
	}
}

func (h *harness) activePanelTab() (statewf.PanelTabRef, bool) {
	if h == nil || h.app == nil || h.app.panelCtrl == nil {
		return statewf.PanelTabRef{}, false
	}
	return h.app.panelCtrl.ActiveTab()
}

func (h *harness) panelTabs() []statewf.PanelTabRef {
	if h == nil || h.app == nil || h.app.panelCtrl == nil {
		return nil
	}
	return h.app.panelCtrl.LayoutSnapshot(h.app.panelCtrl.CurrentScope().SessionID).Tabs
}

func (h *harness) findPanelTab(kind state.PanelTabKind) (statewf.PanelTabRef, bool) {
	for _, ref := range h.panelTabs() {
		if ref.Kind == string(kind) {
			return ref, true
		}
	}
	return statewf.PanelTabRef{}, false
}

func (h *harness) panelTabTooltip(ref statewf.PanelTabRef) string {
	if h == nil || h.app == nil {
		return ""
	}
	return panelframe.TabTooltipFor(&h.app.App, &h.app.panels.frame, ref, locales.In(i18n.Locale()))
}

func (h *harness) panelTabLabel(ref statewf.PanelTabRef) string {
	if h == nil || h.app == nil {
		return ""
	}
	return panelframe.TabLabelFor(&h.app.App, &h.app.panels.frame, ref, locales.In(i18n.Locale()))
}

func (h *harness) resetPanelToStart() {
	for _, ref := range h.panelTabs() {
		panelframe.ForceClosePanelTab(&h.app.App, &h.app.panels.frame, ref.ID)
	}
	panelframe.OpenPanel(&h.app.App, &h.app.panels.frame)
}

var testGateway = magpie.Gateway{
	Connected:    true,
	BaseURL:      "http://127.0.0.1:1",
	APIKey:       "k",
	Models:       []magpie.Model{{ID: "company/a", Name: "模型 A", Context: 400_000}, {ID: "company/b", Name: "模型 B"}},
	DefaultModel: "company/b",
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dataDir := t.TempDir()
	store, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	h := &harness{t: t, store: store, model: &scriptedModel{next: make(chan string)}, updates: make(chan func(), 256)}
	h.app = newApp(dataDir, store, state.DefaultPreferences(), func(fn func()) { h.updates <- fn })
	h.app.RT.Ext.MarketClient = nil
	h.app.Host.ReadClipboardFiles = nil
	h.app.NewModel = func(gateway magpie.Gateway, modelID string) agent.Model {
		h.usedIDs = append(h.usedIDs, modelID)
		return h.model
	}
	h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
		opts.Command = []string{"/bin/sh"}
		opts.Dir = dataDir
		opts.ShellIntegration = false
		return terminal.New(opts)
	}
	t.Cleanup(func() { panelframe.CloseAll(&h.app.App, &h.app.panels.frame) })
	t.Cleanup(h.app.close)
	h.tester = ui.NewTester(func() {
		h.viewRuns++
		h.ctx = ui.Current()
		h.app.view()
	}, 1240, 760)
	initTester := h.tester
	h.closedTesters = map[*ui.Tester]bool{}
	t.Cleanup(func() {
		// 先审计再销毁当前与初始 Tester（LIFO：早于 h.app.close / CloseAllTerminals / store.Close）。
		// 注意 MyGo Tester 的三类诊断基于创建时游标切片 [from:]；仅审计尚未在 replaceTester 中关闭的实例，避免重复上报。
		cur := h.tester
		if cur != nil {
			h.auditAndCloseTester(cur)
			h.tester = nil
		}
		if initTester != nil && initTester != cur {
			h.auditAndCloseTester(initTester)
		}
	})
	h.app.Host.ApplyThemeSource = func(source mygo.ThemeSource) {
		switch source {
		case mygo.ThemeLight:
			h.tester.SetDark(false)
		case mygo.ThemeDark:
			h.tester.SetDark(true)
		}
	}
	return h
}

// replaceTester 切换测试窗口前先对旧 Tester 做三类信号审计并销毁，再构造新 Tester，
// 确保新旧 Tester 的 MyGo 诊断游标互不重叠且绝不重复上报或泄漏窗口订阅。
func (h *harness) replaceTester(makeNext func() *ui.Tester) {
	h.t.Helper()
	if h.tester != nil {
		h.auditAndCloseTester(h.tester)
		h.tester = nil
	}
	h.tester = makeNext()
}

// auditAndCloseTester 在 Tester 销毁前默认采集 Untracked / OwnedWrites / StaticEffects 三类诊断报告，
// 零白名单静默吞错，确保任何未追踪读取、反应体写信号或静态无依赖 Effect 都在测试结束前暴露源码位置。
func (h *harness) auditAndCloseTester(tt *ui.Tester) {
	h.t.Helper()
	if tt == nil || h.closedTesters[tt] {
		return
	}
	h.closedTesters[tt] = true
	defer tt.Close()
	assertTesterDiagnosticsClean(h.t, tt)
}

func assertTesterDiagnosticsClean(tb testing.TB, tt *ui.Tester) {
	tb.Helper()
	if tt == nil {
		return
	}
	if u := tt.Untracked(); len(u) > 0 {
		tb.Errorf("newHarness 销毁前审计检测到 Untracked 信号读取 (%d):\n  %s", len(u), strings.Join(u, "\n  "))
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		tb.Errorf("newHarness 销毁前审计检测到 OwnedWrites 反应体写信号 (%d):\n  %s", len(w), strings.Join(w, "\n  "))
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		tb.Errorf("newHarness 销毁前审计检测到 StaticEffects 静态无依赖 Effect (%d):\n  %s", len(se), strings.Join(se, "\n  "))
	}
}

// waitCondition 使用有界 time.Ticker 轮询直到 cond 成立，避免裸 time.Sleep。
func waitCondition(timeout, interval time.Duration, cond func() bool) bool {
	if cond() {
		return true
	}
	deadline := time.After(timeout)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if cond() {
				return true
			}
		case <-deadline:
			return cond()
		}
	}
}

// applyUntil 在“主线程”上执行送回来的更新，直到 done 成立。
func (h *harness) applyUntil(what string, done func() bool) {
	h.t.Helper()
	deadline := time.After(15 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !done() {
		select {
		case fn := <-h.updates:
			fn()
		case <-tick.C:
		case <-deadline:
			h.t.Fatalf("等不到%s", what)
		}
	}
	for {
		select {
		case fn := <-h.updates:
			fn()
		default:
			h.tester.Frame()
			return
		}
	}
}

// settle 让动效和渐显走完。
func (h *harness) settle() {
	h.tester.Advance(3 * time.Second)
	h.tester.Frame()
}

func (h *harness) sendByEnter(text string) {
	h.t.Helper()
	h.tester.Type(text)
	h.tester.Key(0, ui.KeyEnter)
	if view := h.app.CurrentView(); view == nil || view.Cancel == nil {
		h.t.Fatalf("按 Enter 没有发出去，输入框里是 %q", h.app.Composer.Input)
	}
}

func TestWithoutMagpie(t *testing.T) {
	h := newHarness(t)
	if h.tester.HasText("先在设置 › 模型里把 Plume 接到 Magpie") {
		t.Errorf("欢迎页不应再展示旧副标题提示，画面上是 %q", h.tester.Texts())
	}
	if !h.tester.HasText("连接 Magpie") {
		t.Errorf("没接 Magpie 时输入框底栏应展示连接 Magpie 按钮，画面上是 %q", h.tester.Texts())
	}
	h.tester.Type("你好")
	h.tester.Key(0, ui.KeyEnter)
	if h.app.CurrentView() != nil {
		t.Error("没有模型时不应发出消息")
	}
	if err := h.tester.Click("连接 Magpie"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SecModels || h.tester.HasText(magpie.AgentDir(h.app.DataDir)) {
		t.Errorf("应打开设置的模型页且不再渲染 Magpie 插件目录说明，open=%v sec=%v 画面上是 %q", h.app.Settings.SettingsOpen, h.app.Settings.SettingsSection, h.tester.Texts())
	}
}

func TestSendFromWelcome(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Frame()
	if !h.tester.HasText("模型 B") || h.app.Prefs.Model != "magpie/company/b" {
		t.Errorf("应选上 Magpie 给的默认模型，偏好 %+v，画面上是 %q", h.app.Prefs, h.tester.Texts())
	}

	h.sendByEnter("第一句话")
	if !h.tester.HasText("第一句话") || !h.tester.HasText("Thinking…") {
		t.Errorf("发出后画面上是 %q", h.tester.Texts())
	}
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })
	h.model.next <- "**流式**"
	h.model.next <- "回复"
	close(h.model.next)
	h.applyUntil("回复答完", func() bool { return h.app.CurrentView().Cancel == nil })
	h.applyUntil("侧栏拿到标题", func() bool { return len(h.app.Sessions) == 1 && h.app.Sessions[0].Title == "第一句话" })
	h.settle()

	if len(h.usedIDs) != 1 || h.usedIDs[0] != "company/b" {
		t.Errorf("用的模型 %q", h.usedIDs)
	}
	reply := h.app.CurrentView().Messages[1]
	if reply.Text != "**流式**回复" || h.tester.HasText("Thinking…") || h.tester.HasText("Writing…") || h.tester.HasText("tokens") {
		t.Errorf("回复 %q，画面上是 %q", reply.Text, h.tester.Texts())
	}
	stored, err := h.store.Messages(context.Background(), h.app.CurrentID)
	if err != nil || len(stored) != 2 || stored[1].Text() != "**流式**回复" {
		t.Errorf("会话库里 %+v，错误 %v", stored, err)
	}

	// 回到新对话，再从侧栏点回来：消息从会话库里读。
	sessionID := h.app.CurrentID
	h.app.sessions.OpenSession("")
	h.tester.Frame()
	if !h.tester.HasText(chatrun.Greeting(h.now())) {
		t.Errorf("新对话应是欢迎页，画面上是 %q", h.tester.Texts())
	}
	delete(h.app.Views, sessionID)
	h.app.sessions.OpenSession(sessionID)
	h.applyUntil("读出会话", func() bool { return !h.app.CurrentView().Loading })
	h.settle()
	if !h.tester.HasText("第一句话") || len(h.app.CurrentView().Messages) != 2 {
		t.Errorf("重新打开的会话，画面上是 %q", h.tester.Texts())
	}
	h.app.sessions.StepHistory(-1)
	if h.app.CurrentID != "" {
		t.Errorf("后退应回到新对话，现在是 %q", h.app.CurrentID)
	}
}

func TestStop(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Frame()
	h.sendByEnter("写长一点")
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })
	h.model.next <- "开头"
	h.applyUntil("第一段", func() bool { return h.app.CurrentView().Messages[1].Text == "开头" })
	if err := h.tester.Click("停止"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("停下", func() bool { return h.app.CurrentView().Cancel == nil })
	h.settle()
	if !h.tester.HasText("已暂停") {
		t.Errorf("画面上是 %q", h.tester.Texts())
	}
	stored, _ := h.store.Messages(context.Background(), h.app.CurrentID)
	if len(stored) != 2 || stored[1].StopReason != llm.StopAborted {
		t.Errorf("停下的回复应照样存下：%+v", stored)
	}
}

func TestRunningIndicatorLifecycle(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Frame()

	h.sendByEnter("讲一下运行行")
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })

	// 等首字期间显示运行行；纯空白还不算正文开口，满 15 秒提示「静候回音」。
	if !h.tester.HasText("Thinking…") || h.tester.HasText("tokens") || h.tester.HasText("tok/s") {
		t.Fatalf("等首字时应只显示思考短语与耗时，画面上是 %q", h.tester.Texts())
	}
	h.model.next <- "   \n"
	h.applyUntil("收到空白", func() bool { return h.app.CurrentView().Messages[1].Text == "   \n" })
	if !h.tester.HasText("Thinking…") || h.tester.HasText("tokens") {
		t.Fatalf("纯空白不应提前隐藏运行行，也不应报 token，画面上是 %q", h.tester.Texts())
	}
	h.tester.Advance(15 * time.Second)
	if !h.tester.HasText("静候回音") {
		t.Fatalf("等首字满 15 秒应提示静候回音，画面上是 %q", h.tester.Texts())
	}

	// 正文开始流式输出：等待态指示行经同位交接平滑淡出（90ms）后彻底卸载；持续出字超过 1.2s 攒稳速率期间仍保持隐藏。
	sendChunk := func(part string) {
		t.Helper()
		want := h.app.CurrentView().Messages[1].Text + part
		h.model.next <- part
		h.applyUntil("收到正文增量", func() bool { return h.app.CurrentView().Messages[1].Text == want })
	}
	sendChunk("第一段正文内容")
	h.tester.Advance(200 * time.Millisecond)
	if h.tester.HasText("Thinking…") || h.tester.HasText("Writing…") || h.tester.HasText("tokens") || h.tester.HasText("tok/s") || h.tester.HasText("静候回音") {
		t.Fatalf("正文开始输出并走完交接淡出后应彻底隐藏运行行，画面上是 %q", h.tester.Texts())
	}
	for range 3 {
		h.tester.Advance(500 * time.Millisecond)
		sendChunk("继续流式输出更多字数")
		if h.tester.HasText("Writing…") || h.tester.HasText("tokens") || h.tester.HasText("tok/s") {
			t.Fatalf("持续出字时运行行应保持隐藏，画面上是 %q", h.tester.Texts())
		}
	}

	// 停顿未满 2 秒仍隐藏；满 2 秒后运行行淡入，带 token 数与速率。
	h.tester.Advance(1500 * time.Millisecond)
	if h.tester.HasText("tokens") || h.tester.HasText("tok/s") {
		t.Fatalf("断流不足 2 秒不应显示运行行，画面上是 %q", h.tester.Texts())
	}
	h.tester.Advance(500 * time.Millisecond)
	if !h.tester.HasText("tokens") || !h.tester.HasText("tok/s") {
		t.Fatalf("断流满 2 秒应重新显出运行行与读数，画面上是 %q", h.tester.Texts())
	}

	// 断流满 4 秒：行尾当帧提示「静候下文 4 秒」，tok/s 读数宽度与透明度一起收起（300ms，对齐旧 Readout），收完卸掉。
	h.tester.Advance(2 * time.Second)
	if !h.tester.HasText("静候下文 4 秒") {
		t.Fatalf("断流满 4 秒应提示静候下文，画面上是 %q", h.tester.Texts())
	}
	h.tester.Advance(350 * time.Millisecond)
	if h.tester.HasText("tok/s") || !h.tester.HasText("静候下文 4 秒") {
		t.Fatalf("断流满 4 秒后 tok/s 应在 300ms 内收起，画面上是 %q", h.tester.Texts())
	}

	// 恢复出字后当帧再次隐藏；回复结束、末尾渐显期间也不闪回运行行。
	sendChunk("收尾一句")
	if h.tester.HasText("静候下文") || h.tester.HasText("tokens") || h.tester.HasText("tok/s") {
		t.Fatalf("恢复出字后应立即隐藏运行行，画面上是 %q", h.tester.Texts())
	}
	close(h.model.next)
	h.applyUntil("回复答完", func() bool { return h.app.CurrentView().Cancel == nil })
	if h.tester.HasText("tokens") || h.tester.HasText("tok/s") || h.tester.HasText("静候下文") {
		t.Fatalf("答完淡入收尾期间不应闪回运行行，画面上是 %q", h.tester.Texts())
	}
	h.settle()
}

func TestGatewayModelChoice(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	chatmodelmenu.ChooseModel(&h.app.App, &h.app.chat.modelmenu, h.app.ModelIndexByID("magpie/company/a"))

	// Magpie 没换默认模型时，重读网关不会把人选的盖回去。
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	if model, _ := h.app.ActiveModel(); model.ModelID != "company/a" {
		t.Errorf("人选的模型被盖掉了：%q", model.ModelID)
	}
	// Magpie 在 Agent 页换了模型，跟着换。
	changed := testGateway
	changed.DefaultModel = "company/a"
	changed.Models = changed.Models[:1]
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, changed)
	if model, _ := h.app.ActiveModel(); model.ModelID != "company/a" || model.Window != "400K" {
		t.Errorf("模型 %+v", model)
	}
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, magpie.Gateway{})
	if _, ok := h.app.ActiveModel(); ok {
		t.Error("Magpie 断开后不应还有模型")
	}

	// 偏好按顺序写盘。
	var lastRaw []byte
	if !waitCondition(5*time.Second, 10*time.Millisecond, func() bool {
		raw, _ := os.ReadFile(state.PreferencesPath(h.app.DataDir))
		lastRaw = raw
		var saved state.Preferences
		return json.Unmarshal(raw, &saved) == nil && saved.MagpieDefault == "company/a" && saved.Model == "magpie/company/a"
	}) {
		t.Fatalf("偏好没写对：%s", lastRaw)
	}
}
