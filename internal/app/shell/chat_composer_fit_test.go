// chat_composer_fit_test.go 覆盖窄栏下输入框底部工具栏分级退让与发送按钮防溢出回归。
package shell

import (
	"testing"
	"time"

	chatcomposer "plume/internal/app/chat/composer"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
)

func TestComposerFitSettleLevels(t *testing.T) {
	base := chatcomposer.ComposerFitMetrics{
		PermFullW:    112,
		PermIconW:    28,
		HasMeter:     true,
		HasModel:     true,
		ModelNameW:   160,
		ModelChromeW: chatcomposer.ComposerModelChromeWidth,
		ThinkingW:    64,
	}

	// 1. 足够宽时保持全量展示（Level 0）。
	wide := base
	wide.InnerW = 540
	if got := chatcomposer.ComposerFitSettle(wide); got != chatcomposer.ComposerFitAll {
		t.Fatalf("宽栏应保持 Level 0，实际 %d", got)
	}

	// 2. 模型名仅被截断几个像素且仍 >= 88px 时，不为几个像素藏权限文字（对齐 fit.ts）。
	slightTrunc := base
	slightTrunc.InnerW = 480 // Level 0 固定占位 329，剩余 151px >= 88px
	if got := chatcomposer.ComposerFitSettle(slightTrunc); got != chatcomposer.ComposerFitAll {
		t.Fatalf("轻微截断且可读宽度 >= 88px 时应保持 Level 0，实际 %d", got)
	}

	// 3. 缺权限文字宽度时收起权限文字即停在 Level 1（保留上下文圆环）。
	needLevel1 := base
	needLevel1.InnerW = 390 // Level 0 剩 61 < 88；Level 1 固定 245，剩 145 >= 88
	if got := chatcomposer.ComposerFitSettle(needLevel1); got != chatcomposer.ComposerFitNoPermLabel {
		t.Fatalf("收起权限文字后已够用时应停在 Level 1，实际 %d", got)
	}

	// 4. Level 1 仍放不下可读模型名（如 innerW=302），退到 Level 2 收起上下文圆环。
	needLevel2 := base
	needLevel2.InnerW = 302 // Level 1 剩 57 < 88；Level 2 固定 213，剩 89 >= 88
	if got := chatcomposer.ComposerFitSettle(needLevel2); got != chatcomposer.ComposerFitNoMeter {
		t.Fatalf("Level 1 仍紧时应退到 Level 2，实际 %d", got)
	}

	// 5. 短模型名（如 gpt-5 ≈ 40px）在 Level 1 不截断时不继续藏上下文圆环。
	shortModel := base
	shortModel.ModelNameW = 40
	shortModel.InnerW = 302 // Level 0 固定 329 会溢出 -> 进 Level 1；Level 1 剩 57 >= 40 不截断 -> 停在 Level 1
	if got := chatcomposer.ComposerFitSettle(shortModel); got != chatcomposer.ComposerFitNoPermLabel {
		t.Fatalf("短模型名在 Level 1 未截断时应停在 Level 1，实际 %d", got)
	}
}

func TestComposerToolbarFitPreventsSendOverflow(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.app.Prefs.PermissionMode = string(agent.PermissionFull)
	h.app.Models = []state.ComposerModel{
		{
			Id:               "deepseek/deepseek-reasoner",
			Name:             "deepseek-reasoner-long-v3",
			Provider:         "DeepSeek",
			ModelID:          "deepseek-reasoner",
			Window:           "128K",
			ContextTokens:    128000,
			SupportsThinking: true,
		},
	}
	h.app.ModelIdx = 0
	h.app.Prefs.ThinkingEffort = string(llm.ThinkingHigh)

	// 造一条带 usage 的已完成会话，确保上下文圆环渲染出来（复现截图完整控件集合）。
	s := seedTestSession(t, h, "窄栏工具栏回归", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: time.Now().UnixMilli() - 2000},
		{
			Role:      llm.RoleAssistant,
			Content:   []llm.Content{{Type: "text", Text: "hello"}},
			Usage:     &llm.Usage{Input: 8000, Output: 1200, Total: 9200},
			Timestamp: time.Now().UnixMilli() - 1000,
		},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话完成", func() bool { return !h.app.CurrentView().Loading })

	// 场景 1：打开侧栏 + 右侧面板，窗口 980px（并排下对话列压至最小宽 ~424px），触发 Level 1 退让：
	// 权限签收起文字仅留 28×28 图标按钮、模型名保有可读宽度、发送按钮绝不溢出卡片右边界。
	h.app.SidebarOpen = true
	h.setPanelOpen(true)
	h.app.Prefs.PanelWidth = 300
	h.tester.Resize(980, 760)
	h.settle()

	inputRect, ok := h.tester.Find("消息")
	if !ok || inputRect.W <= 0 {
		t.Fatalf("未找到输入框文本域，画面上是 %q", h.tester.Texts())
	}
	sendRect, ok := h.tester.Find("发送")
	if !ok || sendRect.W <= 0 {
		t.Fatalf("未找到发送按钮，画面上是 %q", h.tester.Texts())
	}
	// 发送按钮右侧必须严格位于输入框卡片内（右侧留有内边距，禁止跨出卡片右边框）。
	cardRight := inputRect.X + inputRect.W + 1
	sendRight := sendRect.X + sendRect.W
	if sendRight > cardRight-8 {
		t.Fatalf("窄栏下发送按钮溢出卡片右边界：sendRect=%+v (right=%.1f) inputRect=%+v (cardRight=%.1f)",
			sendRect, sendRight, inputRect, cardRight)
	}

	permRect, ok := h.tester.Find("权限模式：完全访问")
	if !ok {
		t.Fatalf("权限签收起文字后仍应保留图标按钮与无障碍名，画面上是 %q", h.tester.Texts())
	}
	if permRect.W > 30 {
		t.Fatalf("窄栏下权限签应切换为 28×28 纯图标，实际 rect=%+v", permRect)
	}
	if studioRect, ok := h.tester.Find("换肤工坊"); ok && studioRect.X >= inputRect.X && studioRect.X+studioRect.W <= cardRight {
		t.Fatalf("窄栏下输入框内不应渲染换肤工坊按钮，实际 rect=%+v", studioRect)
	}
	modelRect, ok := h.tester.Find("deepseek-reasoner-long-v3")
	if !ok || modelRect.W < chatcomposer.ComposerMinModelNameWidth {
		t.Fatalf("退让后模型名应保有可读宽度 (>= %.0f)，实际 ok=%v rect=%+v", chatcomposer.ComposerMinModelNameWidth, ok, modelRect)
	}

	// 场景 2：极窄单列 350px 下触发 Level 2 退让：收起上下文圆环，权限保持纯图标，发送按钮绝不越界。
	h.app.SidebarOpen = false
	h.setPanelOpen(false)
	h.tester.Resize(350, 760)
	h.settle()

	inputRectNarrow, ok := h.tester.Find("消息")
	if !ok {
		t.Fatal("极窄窗口下未找到输入框文本域")
	}
	sendRectNarrow, ok := h.tester.Find("发送")
	if !ok {
		t.Fatal("极窄窗口下未找到发送按钮")
	}
	if got, limit := sendRectNarrow.X+sendRectNarrow.W, inputRectNarrow.X+inputRectNarrow.W+1-8; got > limit {
		t.Fatalf("350px 极窄窗口下发送按钮溢出卡片右边界：sendRight=%.1f > limit=%.1f (send=%+v input=%+v)",
			got, limit, sendRectNarrow, inputRectNarrow)
	}
	if _, ok := h.tester.Find("上下文用量"); ok {
		t.Fatalf("350px 极窄触发 Level 2 退让时应收起上下文圆环")
	}
	if permNarrow, ok := h.tester.Find("权限模式：完全访问"); !ok || permNarrow.W > 30 {
		t.Fatalf("350px 极窄下权限签应保持 28×28 纯图标，实际 ok=%v rect=%+v", ok, permNarrow)
	}

	// 场景 3：窗口拉宽到 1440px 并收起面板，退让级别自动恢复到全量展示。
	h.setPanelOpen(false)
	h.tester.Resize(1440, 760)
	h.settle()

	permRectWide, ok := h.tester.Find("权限模式：完全访问")
	if !ok || permRectWide.W < 80 {
		t.Fatalf("拉宽窗口后权限签应恢复带文字完整按钮，实际 ok=%v rect=%+v", ok, permRectWide)
	}
	inputRectWide, _ := h.tester.Find("消息")
	cardRightWide := inputRectWide.X + inputRectWide.W + 1
	if studioRectWide, ok := h.tester.Find("换肤工坊"); ok && studioRectWide.X >= inputRectWide.X {
		t.Fatalf("宽窗口下换肤工坊按钮不应出现在输入框内，实际 rect=%+v input=%+v", studioRectWide, inputRectWide)
	}
	if _, ok := h.tester.Find("上下文用量"); !ok {
		t.Fatalf("拉宽窗口后上下文圆环应恢复显示")
	}
	sendRectWide, _ := h.tester.Find("发送")
	if got, limit := sendRectWide.X+sendRectWide.W, cardRightWide-8; got > limit {
		t.Fatalf("宽窗口下发送按钮位置异常：sendRight=%.1f > limit=%.1f", got, limit)
	}
}
