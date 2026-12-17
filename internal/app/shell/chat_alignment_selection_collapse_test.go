// chat_alignment_selection_collapse_test.go 验证划词引用浮层定位生命周期、长对话反复折叠不溢出及底部折叠保位清松弛。
package shell

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

func TestSelectionQuotePopoverAnchoringAndLifecycle(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})

	now := time.Now().UnixMilli()
	targetLine := "项目里已有结构说明，我先读它，并同时看入口和模块目录。"
	userLine := "帮我梳理这个项目的整体架构和核心入口"
	s := seedTestSession(t, h, "划词引用浮条定位", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: userLine}}, Timestamp: now - 10_000},
		{
			Role: llm.RoleAssistant,
			Content: []llm.Content{{
				Type: "text",
				Text: "我来梳理这个项目，先看整体结构。\n\n" +
					"第一段背景说明用于把目标行推到对话区中下部。\n\n" +
					"第二段补充信息用来拉开和时间分隔线的距离。\n\n" +
					targetLine + "\n\n" +
					strings.Repeat("后续补充说明用于撑出滚动距离。\n\n", 36),
			}},
			StopReason: llm.StopDone,
			Timestamp:  now - 5_000,
		},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载划词测试会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	// 回到消息区顶部，使时间分隔线、用户气泡与目标回复行都在视口内。
	v := h.app.CurrentView()
	v.ListEl.HoldPlace()
	v.ListEl.ScrollTo(0, style.Start)
	h.settle()

	targetRect, ok := h.tester.Find(targetLine)
	if !ok {
		t.Fatalf("找不到目标回复行，画面上是 %q", h.tester.Texts())
	}
	listRect := v.SelQuote.ListRect
	if targetRect.Y < listRect.Y+90 {
		t.Fatalf("目标行位置不够靠下，无法区分顶部硬编码和就近锚定：target=%+v list=%+v", targetRect, listRect)
	}

	// 1. 双击目标行：先经过防抖等待，再浮在目标行正上方而非消息区顶部。
	clickX := targetRect.X + 120
	clickY := targetRect.Y + targetRect.H/2
	h.tester.ClickAt(ui.Point{X: clickX, Y: clickY})
	h.tester.Advance(50 * time.Millisecond)
	h.tester.ClickCount(ui.Point{X: clickX, Y: clickY}, 2)
	h.tester.Advance(50 * time.Millisecond)
	h.tester.Frame()
	if h.tester.HasText("引用到输入框") {
		t.Fatal("双击后在防抖窗口内不应立刻弹出浮条")
	}

	h.tester.Advance(chattranscript.SelectionDoubleClickWait + 40*time.Millisecond)
	h.tester.Frame()
	quoteBtn, ok := h.tester.Find("引用到输入框")
	if !ok {
		t.Fatalf("双击防抖结束后未弹出「引用到输入框」浮条，画面上是 %q", h.tester.Texts())
	}
	if outDir := os.Getenv("PLUME_SELQUOTE_SHOT_DIR"); outDir != "" {
		saveTesterPNG(t, outDir, "01-double-click-reply.png", h.tester)
	}
	// 浮条必须紧贴目标行上方（不能跑到消息区顶边 Top(10)）。
	if quoteBtn.Y+quoteBtn.H > targetRect.Y+2 {
		t.Fatalf("浮条应位于目标行上方：quoteBtn=%+v target=%+v", quoteBtn, targetRect)
	}
	if targetRect.Y-(quoteBtn.Y+quoteBtn.H) > 36 {
		t.Fatalf("浮条距离目标行过远（疑似跑回顶部）：quoteBtn=%+v target=%+v list=%+v", quoteBtn, targetRect, listRect)
	}
	quoteCenterX := quoteBtn.X + quoteBtn.W/2
	if math.Abs(float64(quoteCenterX-clickX)) > 24 {
		t.Fatalf("浮条水平中心应靠近双击位置：quoteCenterX=%.1f clickX=%.1f quoteBtn=%+v", quoteCenterX, clickX, quoteBtn)
	}

	// 2. 滚动消息流：浮条随选区纵坐标同步移动，滚出视口时隐藏。
	beforeScrollY := kit.ScrollY(v.ScrollState)
	beforeBtnY := quoteBtn.Y
	h.tester.Scroll(ui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}, 0, 60)
	h.tester.Frame()
	afterScrollY := kit.ScrollY(v.ScrollState)
	if afterScrollY <= beforeScrollY+10 {
		t.Fatalf("滚动消息流未生效：before=%.1f after=%.1f", beforeScrollY, afterScrollY)
	}
	movedBtn, ok := h.tester.Find("引用到输入框")
	if !ok {
		t.Fatal("小幅滚动后选区仍在视口内，浮条不应消失")
	}
	expectedY := beforeBtnY - (afterScrollY - beforeScrollY)
	if math.Abs(float64(movedBtn.Y-expectedY)) > 4 {
		t.Fatalf("滚动后浮条未跟随选区移动：got=%.1f want=%.1f (scrollDelta=%.1f)", movedBtn.Y, expectedY, afterScrollY-beforeScrollY)
	}
	// 大幅向下滚动使选区离开顶部视口，浮条应隐藏。
	h.tester.Scroll(ui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}, 0, 600)
	h.settle()
	if h.tester.HasText("引用到输入框") {
		t.Fatalf("选区滚出视口后浮条应隐藏：scrollY=%.1f maxY=%.1f anchorTopDocY=%.1f", kit.ScrollY(v.ScrollState), kit.ScrollMaxY(v.ScrollState), v.SelQuote.AnchorTopDocY)
	}
	// 滚回顶部后点击浮条，应成功添加 assistant 引用并立刻收起且不再残留。
	v.ListEl.ScrollTo(0, style.Start)
	h.settle()
	if err := h.tester.Click("引用到输入框"); err != nil {
		t.Fatalf("点击「引用到输入框」失败：%v", err)
	}
	h.settle()
	if len(h.app.Composer.Quotes) != 1 || h.app.Composer.Quotes[0].From != "assistant" || strings.TrimSpace(h.app.Composer.Quotes[0].Text) == "" {
		t.Fatalf("点击浮条后引用状态异常：%+v", h.app.Composer.Quotes)
	}
	if h.tester.HasText("引用到输入框") {
		t.Fatal("点击「引用到输入框」后浮条应立刻收起且不残留")
	}

	// 3. 拖选用户气泡文字：按压拖动期间不弹出，松手立刻弹出（无需等双击防抖）且来源记为 user。
	userRect, ok := h.tester.Find(userLine)
	if !ok {
		t.Fatalf("找不到用户气泡行，画面上是 %q", h.tester.Texts())
	}
	dragY := userRect.Y + userRect.H/2
	h.tester.Press(ui.Point{X: userRect.X + 8, Y: dragY}, 0)
	h.tester.MoveTo(ui.Point{X: userRect.X + min(userRect.W-8, 120), Y: dragY})
	h.tester.Frame()
	if h.tester.HasText("引用到输入框") {
		t.Fatal("拖拽划词尚未松开时不应弹出浮条")
	}
	h.tester.Release(ui.Point{X: userRect.X + min(userRect.W-8, 120), Y: dragY})
	h.tester.Frame()
	userBtn, ok := h.tester.Find("引用到输入框")
	if !ok {
		t.Fatalf("拖选用户气泡松手后应立刻弹出浮条：userRect=%+v selQuote=%+v scrollY=%.1f", userRect, v.SelQuote, kit.ScrollY(v.ScrollState))
	}
	h.settle()
	userBtn, _ = h.tester.Find("引用到输入框")
	if outDir := os.Getenv("PLUME_SELQUOTE_SHOT_DIR"); outDir != "" {
		saveTesterPNG(t, outDir, "02-drag-user-bubble.png", h.tester)
	}
	// 不能跑出消息区顶部压进标题栏。
	if userBtn.Y < listRect.Y-2 {
		t.Fatalf("用户气泡靠近顶边时浮条不应压进标题栏：userBtn=%+v list=%+v", userBtn, listRect)
	}
	if err := h.tester.Click("引用到输入框"); err != nil {
		t.Fatalf("点击用户气泡划词浮条失败：%v", err)
	}
	h.settle()
	if len(h.app.Composer.Quotes) != 2 || h.app.Composer.Quotes[1].From != "user" {
		t.Fatalf("用户气泡划词引用应标记为 user：%+v", h.app.Composer.Quotes)
	}
	if h.tester.HasText("引用到输入框") {
		t.Fatal("二次引用后浮条应立即收起")
	}

	// 4. 选区滚到消息流顶边附近（上方放不下 30px 浮条 + 6px 间距，同时避开 MyGo 32px 边缘自动滚动区），
	// 浮条应自动翻到选区下方且不压进顶部标题栏。
	h.tester.Advance(500 * time.Millisecond)
	targetRect, _ = h.tester.Find(targetLine)
	scrollNeeded := targetRect.Y - listRect.Y - 22
	if scrollNeeded > 0 {
		h.tester.Scroll(ui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}, 0, scrollNeeded)
		h.settle()
	}
	topTarget, ok := h.tester.Find(targetLine)
	if !ok {
		t.Fatalf("滚到顶边后找不到目标行")
	}
	topClickX := topTarget.X + 80
	topClickY := topTarget.Y + topTarget.H/2
	h.tester.ClickAt(ui.Point{X: topClickX, Y: topClickY})
	h.tester.Advance(50 * time.Millisecond)
	h.tester.ClickCount(ui.Point{X: topClickX, Y: topClickY}, 2)
	h.tester.Advance(chattranscript.SelectionDoubleClickWait + 40*time.Millisecond)
	h.settle()
	flippedBtn, ok := h.tester.Find("引用到输入框")
	if !ok {
		t.Fatalf("顶边双击后未弹出浮条")
	}
	if outDir := os.Getenv("PLUME_SELQUOTE_SHOT_DIR"); outDir != "" {
		saveTesterPNG(t, outDir, "03-top-edge-flip.png", h.tester)
	}
	if flippedBtn.Y < topTarget.Y+topTarget.H-2 {
		t.Fatalf("选区贴近消息区顶边时浮条应翻到选区下方避免压进标题栏：flippedBtn=%+v topTarget=%+v list=%+v", flippedBtn, topTarget, listRect)
	}
	if flippedBtn.Y < listRect.Y {
		t.Fatalf("浮条越过消息区顶边压进标题栏：flippedBtn=%+v list=%+v", flippedBtn, listRect)
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.tester.HasText("引用到输入框") {
		t.Fatal("按 Escape 应关闭划词浮条")
	}

	// 5. 滚回后重新双击，再点击消息流外部（输入框），浮条立即收起且不残留。
	v.ListEl.ScrollTo(0, style.Start)
	h.settle()
	h.tester.Advance(500 * time.Millisecond)
	targetRect, _ = h.tester.Find(targetLine)
	h.tester.ClickAt(ui.Point{X: targetRect.X + 40, Y: targetRect.Y + targetRect.H/2})
	h.tester.Advance(50 * time.Millisecond)
	h.tester.ClickCount(ui.Point{X: targetRect.X + 40, Y: targetRect.Y + targetRect.H/2}, 2)
	h.tester.Advance(chattranscript.SelectionDoubleClickWait + 40*time.Millisecond)
	h.settle()
	if !h.tester.HasText("引用到输入框") {
		t.Fatal("再次双击目标行应弹出浮条")
	}
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("点击输入框失败：%v", err)
	}
	h.settle()
	if h.tester.HasText("引用到输入框") {
		t.Fatal("点击消息流外部（输入框）后浮条应立即收起")
	}
}

func TestTranscriptRepeatedCollapseNoOverflow(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	now := time.Now().UnixMilli()
	readIn1, _ := json.Marshal(map[string]any{"path": "internal/agent/agent.go"})
	readIn2, _ := json.Marshal(map[string]any{"path": "internal/agent/extension.go"})
	var lines []string
	for i := 1; i <= 60; i++ {
		lines = append(lines, fmt.Sprintf("%d: // sample line %02d in internal/agent/agent.go", i, i))
	}
	readOut := strings.Join(lines, "\n")

	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "帮我梳理这个项目的整体架构"}}, Timestamp: now - 120_000},
		{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "text", Text: "核心逻辑集中在几个文件中，先读取 agent 循环。"},
			{Type: "tool_use", ID: "t-read-1", Name: "read", Input: readIn1},
			{Type: "tool_use", ID: "t-read-2", Name: "read", Input: readIn2},
		}, StopReason: llm.StopToolUse, Timestamp: now - 115_000},
		{Role: llm.RoleUser, Content: []llm.Content{
			{Type: "tool_result", ToolUseID: "t-read-1", Result: readOut},
			{Type: "tool_result", ToolUseID: "t-read-2", Result: readOut},
		}, Timestamp: now - 114_000},
	}
	for k := 0; k < 12; k++ {
		msgs = append(msgs,
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{
				Type: "text",
				Text: fmt.Sprintf("第 %02d 段架构核实说明：这行文字在视口底部及下方，绝不能在反复展开折叠后越过消息区压到输入框上。", k+1),
			}}, StopReason: llm.StopDone, Timestamp: now - 100_000 + int64(k)*1000},
		)
	}

	s := seedTestSession(t, h, "collapse-overflow", msgs)
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("load session", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) > 5
	})
	h.settle()

	v := h.app.CurrentView()
	// 滚到靠近顶部但 Y > 0（复现录屏里靠上反复展开折叠的场景）。
	v.ListEl.ScrollTo(0, style.Start)
	h.settle()
	baseListRect := v.SelQuote.ListRect
	if baseListRect.H < 200 {
		t.Fatalf("初始消息区高度异常：%+v", baseListRect)
	}
	h.tester.Scroll(ui.Point{X: baseListRect.X + baseListRect.W/2, Y: baseListRect.Y + baseListRect.H/2}, 0, 40)
	h.settle()

	// 先点开工具组，再反复展开/折叠第一个 read 详情多次（每次间隔小于 900ms 锁定窗口）。
	if err := h.tester.Click("查看 2 个文件"); err != nil {
		t.Fatalf("展开工具组失败：%v", err)
	}
	for range 12 {
		h.tester.Frame()
		h.tester.Advance(30 * time.Millisecond)
	}

	outDir := os.Getenv("PLUME_COLLAPSE_SHOT_DIR")
	for round := 0; round < 5; round++ {
		// 展开
		if err := h.tester.Click("查看 agent.go"); err != nil {
			t.Fatalf("第 %d 轮展开失败：%v", round+1, err)
		}
		for range 12 {
			h.tester.Frame()
			h.tester.Advance(30 * time.Millisecond)
		}
		// 收起
		if err := h.tester.Click("查看 agent.go"); err != nil {
			t.Fatalf("第 %d 轮收起失败：%v", round+1, err)
		}
		for range 8 {
			h.tester.Frame()
			h.tester.Advance(25 * time.Millisecond)
		}
		curListRect := v.SelQuote.ListRect
		if curListRect.H > baseListRect.H+1 {
			if outDir != "" {
				saveTesterPNG(t, outDir, "overflow-fail.png", h.tester)
			}
			t.Fatalf("第 %d 轮收起后消息区列表高度撑破容器：got=%.1f base=%.1f slack=%.1f listRect=%+v",
				round+1, curListRect.H, baseListRect.H, v.Slack, curListRect)
		}
		if outDir != "" && round == 4 {
			saveTesterPNG(t, outDir, "after-repeated-collapse.png", h.tester)
		}
		composerRect, ok := h.tester.Find("消息")
		if !ok {
			t.Fatal("找不到输入框")
		}
		if curListRect.Y+curListRect.H > baseListRect.Y+baseListRect.H+1 || composerRect.Y < curListRect.Y {
			t.Fatalf("第 %d 轮收起后全高消息区越界或悬浮输入框位置异常：listBottom=%.1f baseBottom=%.1f composerTop=%.1f slack=%.1f",
				round+1, curListRect.Y+curListRect.H, baseListRect.Y+baseListRect.H, composerRect.Y, v.Slack)
		}
		if v.Slack > baseListRect.H+1 {
			t.Fatalf("第 %d 轮收起后末尾空白不应超过一屏视口高度：slack=%.1f viewH=%.1f",
				round+1, v.Slack, baseListRect.H)
		}
	}

	// 900ms 锁定结束后，视口下方原本就有足够正文，末尾空白应回落清零。
	h.tester.Advance(chattranscript.TranscriptHoldDuration + 100*time.Millisecond)
	h.settle()
	if v.Slack != 0 {
		t.Fatalf("锁定结束后末尾空白应归零，实际 slack=%.1f", v.Slack)
	}
}

func TestTranscriptBottomCollapseHoldsPlaceAndClearsSlack(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	now := time.Now().UnixMilli()
	readIn, _ := json.Marshal(map[string]any{"path": "desktop.go"})
	var lines []string
	for i := 1; i <= 80; i++ {
		lines = append(lines, fmt.Sprintf("%d: line_%02d := value", i, i))
	}
	readOut := strings.Join(lines, "\n")

	var msgs []llm.Message
	for k := 0; k < 6; k++ {
		msgs = append(msgs,
			llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: fmt.Sprintf("前期问题 %d", k+1)}}, Timestamp: now - 90_000 + int64(k)*2000},
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: strings.Repeat("较长的历史回答段落。", 12)}}, StopReason: llm.StopDone, Timestamp: now - 89_000 + int64(k)*2000},
		)
	}
	msgs = append(msgs,
		llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "看看最后一个文件"}}, Timestamp: now - 20_000},
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "text", Text: "我读一下 desktop.go。"},
			{Type: "tool_use", ID: "t-bottom-read", Name: "read", Input: readIn},
		}, StopReason: llm.StopToolUse, Timestamp: now - 18_000},
		llm.Message{Role: llm.RoleUser, Content: []llm.Content{
			{Type: "tool_result", ToolUseID: "t-bottom-read", Result: readOut},
		}, Timestamp: now - 17_000},
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "读完了。"}}, StopReason: llm.StopDone, Timestamp: now - 15_000},
	)

	s := seedTestSession(t, h, "bottom-collapse", msgs)
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("load bottom session", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) > 5
	})
	h.settle()

	v := h.app.CurrentView()
	baseListRect := v.SelQuote.ListRect

	// 在底部展开 read 工具，再滚到底部使展开后的文件框贴底展示。
	if err := h.tester.Click("查看 desktop.go"); err != nil {
		t.Fatalf("展开底部工具失败：%v（文本=%q）", err, h.tester.Texts())
	}
	for range 15 {
		h.tester.Frame()
		h.tester.Advance(30 * time.Millisecond)
	}
	v.ListEl.ScrollToEnd()
	h.settle()

	beforeHdr, ok := h.tester.Find("查看 desktop.go")
	if !ok {
		t.Fatal("贴底展开后找不到工具组标题")
	}

	// 收起它：标题应原地稳住不大幅下坠，且列表高度不撑破。
	if err := h.tester.Click("查看 desktop.go"); err != nil {
		t.Fatalf("收起底部工具失败：%v", err)
	}
	for range 14 {
		h.tester.Frame()
		h.tester.Advance(30 * time.Millisecond)
	}
	afterHdr, ok := h.tester.Find("查看 desktop.go")
	if !ok {
		t.Fatal("收起后找不到工具组标题")
	}
	if diff := math.Abs(float64(afterHdr.Y - beforeHdr.Y)); diff > 8 {
		t.Fatalf("贴底收起时标题应停在原处不往下掉：before=%.1f after=%.1f slack=%.1f", beforeHdr.Y, afterHdr.Y, v.Slack)
	}
	if v.SelQuote.ListRect.H > baseListRect.H+1 {
		t.Fatalf("贴底收起后列表高度撑破容器：got=%.1f base=%.1f", v.SelQuote.ListRect.H, baseListRect.H)
	}

	// 900ms 锁定结束后往上滚回顶部，末尾空白应彻底归零并恢复 FollowEnd。
	h.tester.Advance(chattranscript.TranscriptHoldDuration + 100*time.Millisecond)
	h.settle()
	v.ListEl.ScrollTo(0, style.Start)
	h.settle()
	if v.Slack != 0 {
		t.Fatalf("滚回顶部后末尾空白应清零，实际 slack=%.1f", v.Slack)
	}
	if h.now().Before(v.HoldUntil) {
		t.Fatal("滚回顶部且超过锁定窗口后 HoldUntil 应已结束")
	}
	v.ListEl.ScrollToEnd()
	h.settle()
	if v.ListEl == nil || !v.ListEl.AtEnd() {
		t.Fatal("末尾空白清零且锁定结束后应恢复 FollowEnd")
	}
}
