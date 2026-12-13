package shell

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/ui/molecules/overlay"
)

func TestEffortTriggerOrderSliderHelpAndPersistence(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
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

	// 清除空白页临时档位后修改全局偏好，滑杆状态应同步对齐。
	h.app.Composer.DraftThinkingEffort = ""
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
