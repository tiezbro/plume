package shell

import (
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"

	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/ui/molecules/overlay"
)

func TestEffortTriggerOrderSliderHelpAndPersistence(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	// 输入框右侧工具栏中，模型选择器应在推理强度按钮左侧（对齐旧版 Composer.tsx）。
	modelRect, ok := h.tester.Find("模型 B")
	if !ok {
		t.Fatalf("找不到模型触发按钮，画面上是 %q", h.tester.Texts())
	}
	thinkRect, ok := h.tester.Find("推理强度：关")
	if !ok {
		t.Fatalf("找不到推理强度触发按钮，画面上是 %q", h.tester.Texts())
	}
	if modelRect.X+modelRect.W > thinkRect.X+1 {
		t.Fatalf("模型按钮应在推理强度按钮左侧：model=%+v think=%+v", modelRect, thinkRect)
	}

	// 点击打开推理强度点阵滑杆弹层。
	if err := h.tester.Click("推理强度：关"); err != nil {
		t.Fatalf("点击推理强度按钮失败：%v", err)
	}
	h.settle()

	cardRect, ok := h.tester.Find("推理强度")
	if !ok {
		t.Fatalf("未打开推理强度弹层，画面上是 %q", h.tester.Texts())
	}
	if math.Abs(float64(cardRect.W-overlay.PopoverWidthDefault)) > 2 {
		t.Fatalf("推理强度弹层宽度应为 %v，实际 %v", overlay.PopoverWidthDefault, cardRect.W)
	}
	for _, want := range []string{"更快", "更聪明", "不推理，直接作答。最快。"} {
		if !h.tester.HasText(want) {
			t.Fatalf("弹层缺少 %q，画面上是 %q", want, h.tester.Texts())
		}
	}
	if h.tester.HasText("供应商对推理档位的支持不一") {
		t.Fatal("默认状态下不应展开各档位详细说明")
	}

	sliderRect, ok := h.tester.Find("调整推理强度")
	if !ok {
		t.Fatalf("找不到点阵滑杆，画面上是 %q", h.tester.Texts())
	}
	baseSliderY := sliderRect.Y

	// 点击滑杆各个档位位置（内容盒 [X+8, X+W-8]），验证切档、说明切换且弹层保持打开、滑杆不上下跳动。
	clickRatio := func(ratio float32) {
		t.Helper()
		x := sliderRect.X + 8 + ratio*(sliderRect.W-16)
		y := sliderRect.Y + sliderRect.H/2
		h.tester.ClickAt(ui.Point{X: x, Y: y})
		h.settle()
	}

	cases := []struct {
		ratio  float32
		effort llm.ThinkingEffort
		label  string
		detail string
	}{
		{1.0 / 3.0, llm.ThinkingLow, "低", "简单任务够用。"},
		{2.0 / 3.0, llm.ThinkingMedium, "中", "日常编码的默认档。"},
		{1.0, llm.ThinkingHigh, "高", "复杂重构、疑难排查。"},
	}
	for _, tc := range cases {
		clickRatio(tc.ratio)
		if !h.app.ActivePaneScope().ThinkingOpen {
			t.Fatalf("切到 %s 档后弹层不应自动关闭", tc.label)
		}
		if got := chatmodelmenu.ActiveThinkingEffort(&h.app.App, &h.app.chat.modelmenu); got != tc.effort {
			t.Fatalf("点击比例 %.2f 后档位应为 %q，实际 %q", tc.ratio, tc.effort, got)
		}
		if got := h.app.Prefs.ResolvedThinkingEffort(); got != "" {
			t.Fatalf("空白页临时切档不应改写全局默认偏好，实际 %q", got)
		}
		if !h.tester.HasText(tc.detail) {
			t.Fatalf("切到 %s 档后缺少说明 %q，画面上是 %q", tc.label, tc.detail, h.tester.Texts())
		}
		if _, ok := h.tester.Find("推理强度：" + tc.label); !ok {
			t.Fatalf("触发按钮文案应更新为「推理强度：%s」，画面上是 %q", tc.label, h.tester.Texts())
		}
		curSlider, ok := h.tester.Find("调整推理强度")
		if !ok || math.Abs(float64(curSlider.Y-baseSliderY)) > 1 {
			t.Fatalf("切到 %s 档后滑杆纵坐标发生跳动：before=%v after=%+v", tc.label, baseSliderY, curSlider)
		}
	}

	// 键盘左方向键退回「中」档（滑杆在点击后已持焦点）。
	h.tester.Key(0, ui.KeyLeft)
	h.settle()
	if got := chatmodelmenu.ActiveThinkingEffort(&h.app.App, &h.app.chat.modelmenu); got != llm.ThinkingMedium {
		t.Fatalf("按左方向键后应退回 medium，实际 %q", got)
	}

	// 新对话（清空草稿临时档位）应继承最近一次显式选择的档位。
	h.app.Composer.DraftThinkingEffort = ""
	h.settle()
	if got := chatmodelmenu.ActiveThinkingEffort(&h.app.App, &h.app.chat.modelmenu); got != llm.ThinkingMedium {
		t.Fatalf("新会话应继承最近选择的 medium 档，实际 %q", got)
	}
	if got := h.app.Prefs.ResolvedThinkingEffort(); got != "" {
		t.Fatalf("继承记忆档位不应改写全局默认偏好，实际 %q", got)
	}

	// 点击右上角「?」展开各档位说明。
	if err := h.tester.Click("各档位说明"); err != nil {
		t.Fatalf("点击各档位说明按钮失败：%v", err)
	}
	h.settle()
	if !h.app.ActivePaneScope().ThinkingHelpOpen || !h.tester.HasText("供应商对推理档位的支持不一") || !h.tester.HasText("复杂重构、疑难排查。") {
		t.Fatalf("点击问号后应展开各档位说明，画面上是 %q", h.tester.Texts())
	}

	// 按 Escape 关闭弹层，再次打开时说明区应重置为收起状态。
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.ActivePaneScope().ThinkingOpen || h.app.ActivePaneScope().ThinkingHelpOpen {
		t.Fatalf("按 Escape 后弹层与说明展开态都应关闭：menu=%v help=%v", h.app.ActivePaneScope().ThinkingOpen, h.app.ActivePaneScope().ThinkingHelpOpen)
	}

	// 清除空白页临时档位与继承记忆后修改全局偏好，滑杆状态应同步对齐。
	h.app.Composer.DraftThinkingEffort = ""
	h.app.LastChosenThinkingEffort = ""
	h.app.Prefs.ThinkingEffort = string(llm.ThinkingLow)
	h.notifyAll()
	h.tester.Frame()
	h.settle()
	if err := h.tester.Click("推理强度：低"); err != nil {
		t.Fatalf("重新打开推理强度弹层失败：%v", err)
	}
	h.settle()
	if h.app.ActivePaneScope().ThinkingHelpOpen || h.tester.HasText("供应商对推理档位的支持不一") {
		t.Fatal("重新打开推理强度弹层时说明区应默认收起")
	}
	if int(math.Round(h.app.ActivePaneScope().ThinkingSliderVal)) != kit.ThinkingEffortIndex(llm.ThinkingLow) {
		t.Fatalf("外部修改后滑杆值应同步为低档下标，实际 %v", h.app.ActivePaneScope().ThinkingSliderVal)
	}
}

func TestThinkingEffortNewSessionInheritancePriorityAndSettingsReset(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	// 1. 在已有会话显式切到 high，随后进入无项目新对话：应继承 high 且不污染全局默认。
	s := seedTestSession(t, h, "思考记忆源会话", nil)
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool { return h.app.CurrentID == s.ID })
	chatmodelmenu.ChooseThinkingEffortForCurrent(&h.app.App, &h.app.chat.modelmenu, llm.ThinkingHigh)
	h.settle()

	h.app.desktop.bridge.OpenLooseNewChat()
	h.settle()
	if got := h.app.ThinkingEffortForSession(""); got != llm.ThinkingHigh {
		t.Fatalf("新对话应继承上次在会话中显式选择的 high，实际 %q", got)
	}
	if got := h.app.Prefs.ResolvedThinkingEffort(); got != "" {
		t.Fatalf("继承跨会话记忆不应改写全局默认偏好，实际 %q", got)
	}

	// 2. 切入配置了 `.plume/config.json` thinking=low 的项目：项目专属配置必须优先于跨会话记忆。
	projDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projDir, ".plume"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".plume", "config.json"), []byte(`{"thinking":"low"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	proj := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)
	if proj == nil {
		t.Fatal("添加带项目配置的项目失败")
	}
	h.app.SelectDraftProject(proj.ID)
	sidebarproj.RefreshProjectConfigFor(&h.app.App, &h.app.sidebar.projects, projDir)
	h.applyUntil("加载项目思考配置", func() bool {
		return h.app.Workspace.ProjectCfgLoaded && h.app.Workspace.ProjectCfgCWD == projDir
	})
	if got := h.app.ThinkingEffortForSession(""); got != llm.ThinkingLow {
		t.Fatalf("项目 .plume/config.json 的 thinking=low 应优先于跨会话记忆，实际 %q", got)
	}

	// 切回无项目新对话：项目配置不再适用，应恢复继承上次记忆的 high。
	h.app.desktop.bridge.OpenLooseNewChat()
	h.settle()
	if got := h.app.ThinkingEffortForSession(""); got != llm.ThinkingHigh {
		t.Fatalf("离开带配置项目后新对话应恢复继承 high，实际 %q", got)
	}

	// 3. 在设置页显式修改全局默认思考档位为 medium：应清空跨会话记忆，使新会话立即生效新默认。
	h.app.OpenSettings("")
	h.settle()
	var selectBounds ui.Rect
	var foundSelect bool
	for _, acc := range h.tester.AccessAll() {
		if acc.Name == "默认推理强度" && (!foundSelect || acc.Bounds.X > selectBounds.X) {
			selectBounds, foundSelect = acc.Bounds, true
		}
	}
	if !foundSelect {
		t.Fatalf("未找到设置页「默认推理强度」下拉控件，texts=%q", h.tester.Texts())
	}
	h.tester.ClickAt(ui.Point{X: selectBounds.X + selectBounds.W/2, Y: selectBounds.Y + selectBounds.H/2})
	h.settle()
	if err := h.tester.ChooseMenuItem("中"); err != nil {
		t.Fatalf("在设置页选择「中」档失败：%v (menu=%v)", err, h.tester.Menu())
	}
	h.settle()
	if h.app.LastChosenThinkingEffort != "" {
		t.Fatalf("设置页修改全局默认后应清空跨会话记忆，实际 %q", h.app.LastChosenThinkingEffort)
	}
	if got := h.app.ThinkingEffortForSession(""); got != llm.ThinkingMedium {
		t.Fatalf("设置页修改全局默认后新会话应立即生效 medium，实际 %q", got)
	}
}
