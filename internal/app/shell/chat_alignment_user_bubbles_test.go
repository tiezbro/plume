// chat_alignment_user_bubbles_test.go 提供聊天对齐测试图像辅助函数，并验证用户气泡布局、折叠编辑、问题导航与气泡到达动画对齐。
package shell

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

func makeDemoPNG(t *testing.T, w, h int, top, bottom color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		f := float64(y) / float64(max(1, h-1))
		c := color.RGBA{
			R: uint8(float64(top.R)*(1-f) + float64(bottom.R)*f),
			G: uint8(float64(top.G)*(1-f) + float64(bottom.G)*f),
			B: uint8(float64(top.B)*(1-f) + float64(bottom.B)*f),
			A: 255,
		}
		for x := 0; x < w; x++ {
			if (x/16+y/16)%2 == 0 && x > w/5 && x < w*4/5 && y > h/5 && y < h*4/5 {
				img.Set(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
			} else {
				img.Set(x, y, c)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func saveTesterPNG(t *testing.T, dir, name string, tester *ui.Tester) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, tester.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestChatUserBubbleLayoutFoldInlineEditRevertAndFork(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()

	var longLines []string
	for i := 1; i <= 18; i++ {
		longLines = append(longLines, fmt.Sprintf("第 %02d 行详细需求说明：保持旧版 Plume 对话气泡的折叠体验与渐隐遮罩", i))
	}
	longText := strings.Join(longLines, "\n")

	s := seedTestSession(t, h, "气泡对齐测试", []llm.Message{
		{
			Role:      llm.RoleUser,
			Content:   []llm.Content{{Type: "text", Text: "你好"}},
			Timestamp: now - 40_000,
		},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "你好，有什么可以帮你的？"}},
			StopReason: llm.StopDone,
			Timestamp:  now - 35_000,
		},
		{
			Role:      llm.RoleUser,
			Content:   []llm.Content{{Type: "text", Text: longText}},
			Timestamp: now - 20_000,
		},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "收到，已经按 18 行说明梳理清楚。"}},
			StopReason: llm.StopDone,
			Timestamp:  now - 10_000,
		},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 4
	})
	h.settle()

	// 1. 短消息气泡应紧贴内容，而不是铺满整个 75% 对话列宽。
	shortTextRect, ok := h.tester.Find("你好")
	if !ok {
		t.Fatalf("找不到短用户消息，画面上是 %q", h.tester.Texts())
	}
	if shortTextRect.W > 200 {
		t.Fatalf("短用户消息文本宽度异常撑满：rect=%v", shortTextRect)
	}

	// 2. 超过 14 行的用户消息默认折叠，显示「展开全文」，点击后变为「收起」。
	if !h.tester.HasText("展开全文") {
		t.Fatalf("长用户气泡应自动折叠并显示「展开全文」，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("展开全文"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("收起") {
		t.Fatalf("点击展开全文后应显示「收起」，画面上是 %q", h.tester.Texts())
	}

	// 3. 原地编辑：点击编辑按钮进入原地 MessageEditor，Esc 取消返回原气泡。
	v := h.app.CurrentView()
	lastUser := v.Messages[2]
	sessionops.BeginInlineEditFor(&h.app.App, "", lastUser)
	h.settle()
	if !lastUser.InlineEditing {
		t.Fatal("应进入原地编辑状态")
	}
	if _, ok := h.tester.Find("编辑消息"); !ok {
		t.Fatalf("原地编辑框未渲染，画面上是 %q", h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if lastUser.InlineEditing {
		t.Fatal("按 Esc 应取消原地编辑")
	}

	// 4. 分叉用户消息：停止在目标消息之前，并把原提问放回新会话输入框。
	sessionops.ForkAtMessageFor(&h.app.App, "", lastUser, h.app.sessions.OpenSession, h.app.sessions.ReloadSessions)
	h.applyUntil("等待用户消息分叉完成", func() bool {
		cv := h.app.CurrentView()
		return h.app.CurrentID != s.ID && h.app.CurrentID != "" && cv != nil && !cv.Loading
	})
	h.settle()
	forkView := h.app.CurrentView()
	if len(forkView.Messages) != 2 {
		t.Fatalf("从第 3 条用户消息分叉后新会话应保留前 2 条消息，实际 %d", len(forkView.Messages))
	}
	if h.app.Composer.Input != longText {
		t.Fatalf("分叉用户消息应把原文本恢复到新会话输入框，实际 %q", h.app.Composer.Input)
	}

	// 5. 切回原会话测试撤回：撤回更早消息弹出「撤销这轮对话？」确认框；撤回最后一条用户消息直接撤回不弹窗。
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("切回原会话", func() bool {
		cv := h.app.CurrentView()
		return cv != nil && !cv.Loading && len(cv.Messages) == 4
	})
	h.settle()

	firstUser := h.app.CurrentView().Messages[0]
	turnhost.RequestRevertWithFilesFor(&h.app.App, "", firstUser, false, func(sid string, msg *state.ChatMessage, last bool) {
		sessionops.RequestRevertMessageSimpleFor(&h.app.App, sid, msg, last, func() { sessionops.ConfirmRevertMessage(&h.app.App) })
	})
	h.settle()
	if h.app.MainWindow().Confirms.Revert == nil || !h.tester.HasText("撤销这轮对话？") {
		t.Fatalf("撤回更早一条用户消息应弹出确认框，画面上是 %q", h.tester.Texts())
	}
	h.app.MainWindow().Confirms.Revert = nil
	h.notifyAll()
	h.settle()

	lastUserNow := h.app.CurrentView().Messages[2]
	turnhost.RequestRevertWithFilesFor(&h.app.App, "", lastUserNow, true, func(sid string, msg *state.ChatMessage, last bool) {
		sessionops.RequestRevertMessageSimpleFor(&h.app.App, sid, msg, last, func() { sessionops.ConfirmRevertMessage(&h.app.App) })
	})
	h.applyUntil("最后一条用户消息直接撤回", func() bool {
		cv := h.app.CurrentView()
		return cv != nil && len(cv.Messages) == 2
	})
	h.settle()
	if h.app.MainWindow().Confirms.Revert != nil {
		t.Fatal("撤回最后一条用户消息不应弹出确认框")
	}
	if h.app.Composer.Input != longText {
		t.Fatalf("直接撤回后应把文本退回输入框，实际 %q", h.app.Composer.Input)
	}
}

func TestChatQuestionNavLeftHoverPreviewAndJump(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()

	var msgs []llm.Message
	for i := 1; i <= 5; i++ {
		msgs = append(msgs,
			llm.Message{
				Role:      llm.RoleUser,
				Content:   []llm.Content{{Type: "text", Text: fmt.Sprintf("第 %d 个架构问题", i)}},
				Timestamp: now - int64((10-i*2)*60_000),
			},
			llm.Message{
				Role:       llm.RoleAssistant,
				Content:    []llm.Content{{Type: "text", Text: fmt.Sprintf("## 回答 %d\n这里是 **第 %d 轮** 的详细结论与代码示例。\n\n```go\nfmt.Println(%d)\n```\n", i, i, i)}},
				StopReason: llm.StopDone,
				Timestamp:  now - int64((10-i*2)*60_000-5000),
			},
		)
	}
	s := seedTestSession(t, h, "问题导航对齐", msgs)
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载 5 轮消息", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 10
	})
	h.settle()

	navRect, ok := h.tester.Find("用户问题导航")
	if !ok {
		t.Fatalf("找不到左侧问题导航，画面上是 %q", h.tester.Texts())
	}
	chatLeft := kit.RailWidth + kit.SidebarDefaultWidth
	if navRect.X < chatLeft || navRect.X > chatLeft+40 {
		t.Fatalf("问题导航应贴在会话列左侧而不是右侧：nav=%v chatLeft=%.1f", navRect, chatLeft)
	}

	// 悬停第一道刻痕：应立即显示单问预览卡片（问题 + 去除 Markdown 标记的回答摘要）。
	mark1, ok := h.tester.Find("跳转到第 1 个问题：第 1 个架构问题")
	if !ok {
		t.Fatalf("找不到第 1 道问题刻痕，画面上是 %q", h.tester.Texts())
	}
	h.tester.MoveTo(ui.Point{X: mark1.X + mark1.W/2, Y: mark1.Y + mark1.H/2})
	h.tester.Frame()
	h.tester.Advance(200 * time.Millisecond)
	h.tester.Frame()
	if !h.tester.HasText("第 1 个架构问题") || !h.tester.HasText("回答 1") {
		t.Fatalf("悬停问题刻痕应在右侧浮出问题与回答摘要预览，画面上是 %q", h.tester.Texts())
	}

	// 点击刻痕：跳转并收起预览卡片。
	h.tester.ClickAt(ui.Point{X: mark1.X + mark1.W/2, Y: mark1.Y + mark1.H/2})
	h.settle()
	if !h.app.CurrentView().QnavDismissed {
		t.Fatal("点击刻痕跳转后应立刻收起悬停预览卡片")
	}
}

func TestChatUserBubbleArriveAnimationAlignment(t *testing.T) {
	// 1. 曲线数学采样：对齐旧版 theme.css --plume-t-arrive (450ms) 与 --plume-e-overshoot (0.34, 1.3, 0.64, 1)。
	t.Run("overshoot_curve_samples", func(t *testing.T) {
		y0, s0, done0 := anim.UserBubbleArriveTransform(0)
		if done0 || math.Abs(float64(y0-6)) > 1e-4 || math.Abs(float64(s0-0.92)) > 1e-4 {
			t.Fatalf("t=0 采样异常：y=%v scale=%v done=%v", y0, s0, done0)
		}
		// 5% (22.5ms) 即应高速起步（ease≈0.1808，y≈4.915，scale≈0.9345）。
		yEarly, sEarly, doneEarly := anim.UserBubbleArriveTransform(22500 * time.Microsecond)
		if doneEarly || yEarly > 5.0 || sEarly < 0.933 {
			t.Fatalf("起步斜率偏缓：t=22.5ms y=%.3f scale=%.5f", yEarly, sEarly)
		}
		// 65% (292.5ms) 应超过目标产生微弹（ease≈1.0294，y≈-0.176，scale≈1.00235）。
		yPeak, sPeak, donePeak := anim.UserBubbleArriveTransform(292500 * time.Microsecond)
		if donePeak || yPeak >= -0.15 || sPeak <= 1.002 {
			t.Fatalf("过冲峰值缺失：t=292.5ms y=%.4f scale=%.5f", yPeak, sPeak)
		}
		yEnd, sEnd, doneEnd := anim.UserBubbleArriveTransform(anim.PlumeDurationArrive)
		if !doneEnd || yEnd != 0 || sEnd != 1 {
			t.Fatalf("终点未落定：y=%v scale=%v done=%v", yEnd, sEnd, doneEnd)
		}
	})

	// 2. 已有会话发送新消息：首帧即处 0.92x 起点，下一帧（+16ms）立刻推进无停滞，中段微弹，450ms 落定，切回不重播。
	t.Run("existing_session_zero_stall_overshoot_and_no_replay", func(t *testing.T) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		now := time.Now().UnixMilli()
		s1 := seedTestSession(t, h, "气泡动画主会话", []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第一句"}}, Timestamp: now - 30_000},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到第一句"}}, StopReason: llm.StopDone, Timestamp: now - 25_000},
		})
		s2 := seedTestSession(t, h, "气泡动画切换对照", []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "另一会话"}}, Timestamp: now - 20_000},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到另一会话"}}, StopReason: llm.StopDone, Timestamp: now - 15_000},
		})
		h.app.sessions.OpenSession(s1.ID)
		h.applyUntil("加载 s1", func() bool {
			v := h.app.CurrentView()
			return v != nil && !v.Loading && len(v.Messages) == 2
		})
		// 先推进一帧（60Hz 单帧约 16.67ms），确保 isFreshMount 完成首次挂载帧进入实时到达态。
		h.tester.Advance(17 * time.Millisecond)
		h.tester.Frame()

		if err := h.tester.Focus("消息"); err != nil {
			t.Fatalf("聚焦输入框失败：%v", err)
		}
		h.sendByEnter("ok，我知道了")
		r0, ok := h.tester.Find("ok，我知道了")
		if !ok {
			t.Fatalf("发送首帧找不到新气泡，画面上是 %q", h.tester.Texts())
		}

		// 仅前进 1 个 60Hz 刷新周期（17ms）就应开始放大上移，不允许在起点停滞 2 帧。
		h.tester.Advance(17 * time.Millisecond)
		r16, ok := h.tester.Find("ok，我知道了")
		if !ok {
			t.Fatalf("17ms 找不到新气泡")
		}
		if r16.W <= r0.W+0.5 || r16.Y >= r0.Y-0.3 {
			t.Fatalf("第 1 帧未立即起步（疑似首帧停滞）：r0=%+v r16=%+v", r0, r16)
		}

		// 前进至过冲峰值附近（累计 292ms）。
		h.tester.Advance(275 * time.Millisecond)
		rPeak, ok := h.tester.Find("ok，我知道了")
		if !ok {
			t.Fatalf("峰值帧找不到新气泡")
		}

		// 落定（累计 > 450ms）。
		h.tester.Advance(220 * time.Millisecond)
		rEnd, ok := h.tester.Find("ok，我知道了")
		if !ok {
			t.Fatalf("落定帧找不到新气泡")
		}

		// 验证起点约为 0.92 倍、右缘近似锚定、峰值有微弹。
		scale0 := r0.W / rEnd.W
		if scale0 < 0.90 || scale0 > 0.94 {
			t.Fatalf("首帧缩放比例偏离 0.92：scale0=%.4f (r0.W=%.2f rEnd.W=%.2f)", scale0, r0.W, rEnd.W)
		}
		if r0.Y-rEnd.Y < 4.0 {
			t.Fatalf("首帧垂直下移偏小：r0.Y=%.2f rEnd.Y=%.2f", r0.Y, rEnd.Y)
		}
		if math.Abs(float64((r0.X+r0.W)-(rEnd.X+rEnd.W))) > 2.5 {
			t.Fatalf("变换原点未锚定右侧：r0Right=%.2f rEndRight=%.2f", r0.X+r0.W, rEnd.X+rEnd.W)
		}
		if rPeak.W <= rEnd.W || rPeak.Y >= rEnd.Y {
			t.Fatalf("未观察到 overshoot 微弹峰值：rPeak=%+v rEnd=%+v", rPeak, rEnd)
		}

		// 3 秒窗口内切到另一会话再切回，单条用户气泡绝不重播自身的右锚点缩放入场动画；
		// 切离会话时列表卸载会清空活跃回合的置顶锚定最小高（TurnAnchor），因此切回后纵向基准回归常规位置，
		// 外层容器仅相对该收敛基准执行 Arc UI 6px 纵向呼吸落位并在 384ms 内完全稳定。
		h.app.sessions.OpenSession(s2.ID)
		h.applyUntil("加载 s2", func() bool {
			v := h.app.CurrentView()
			return v != nil && v.Id == s2.ID && !v.Loading
		})
		h.app.sessions.OpenSession(s1.ID)
		h.tester.Frame()
		rBack, ok := h.tester.Find("ok，我知道了")
		if !ok {
			t.Fatalf("切回 s1 后找不到气泡")
		}
		if math.Abs(float64(rBack.W-rEnd.W)) > 0.5 || math.Abs(float64(rBack.X-rEnd.X)) > 0.5 {
			t.Fatalf("切回会话不应重播气泡缩放动画：rBack=%+v rEnd=%+v", rBack, rEnd)
		}
		for range 24 {
			h.tester.Advance(16 * time.Millisecond)
			h.tester.Frame()
		}
		rBackSettled, ok := h.tester.Find("ok，我知道了")
		if !ok {
			t.Fatalf("切回 s1 收敛后找不到气泡")
		}
		if v := h.app.CurrentView(); v == nil || v.TranscriptViewport.TurnAnchor.MinHeight != 0 {
			t.Fatalf("切回会话后旧回合置顶锚定最小高应已清空：view=%v", v)
		}
		if dy := rBack.Y - rBackSettled.Y; dy < -0.5 || dy > 6.5 {
			t.Fatalf("切回会话首帧纵向偏移超出容器微升上限 6.5px：rBack=%+v rBackSettled=%+v dy=%.2f", rBack, rBackSettled, dy)
		}
		if math.Abs(float64(rBackSettled.W-rEnd.W)) > 0.5 || math.Abs(float64(rBackSettled.X-rEnd.X)) > 0.5 {
			t.Fatalf("切回会话收敛后气泡宽度与水平锚点应与切走前一致：rBackSettled=%+v rEnd=%+v", rBackSettled, rEnd)
		}
		h.tester.Advance(120 * time.Millisecond)
		h.tester.Frame()
		rBackStable, ok := h.tester.Find("ok，我知道了")
		if !ok {
			t.Fatalf("切回 s1 稳态复核时找不到气泡")
		}
		if math.Abs(float64(rBackStable.Y-rBackSettled.Y)) > 0.5 || math.Abs(float64(rBackStable.W-rBackSettled.W)) > 0.5 {
			t.Fatalf("切回会话 384ms 后气泡应已完全收敛稳定：rBackSettled=%+v rBackStable=%+v", rBackSettled, rBackStable)
		}
	})

	// 3. 欢迎页发出的新对话首句不播气泡动画，且 adoptDraft 拿到正式 ID 后列表不重建不重播。
	t.Run("welcome_first_turn_no_bubble_arrive_and_adopt_stable", func(t *testing.T) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		h.tester.Frame()

		h.sendByEnter("新对话第一句")
		r0, ok := h.tester.Find("新对话第一句")
		if !ok {
			t.Fatalf("新对话首句未渲染，画面上是 %q", h.tester.Texts())
		}
		view := h.app.CurrentView()
		if view == nil {
			t.Fatal("新对话发出后 currentView 为空")
		}
		keyBefore := view.UiKey()

		// 等后台建库完成 adoptDraft 写入正式 id。
		h.applyUntil("新对话 adoptDraft", func() bool { return view.Id != "" })
		if keyAfter := view.UiKey(); keyAfter != keyBefore {
			t.Fatalf("adoptDraft 后 uiKey 发生变化会导致整树重建：before=%q after=%q", keyBefore, keyAfter)
		}
		rAfterAdopt, ok := h.tester.Find("新对话第一句")
		if !ok {
			t.Fatalf("adoptDraft 后找不到新对话首句")
		}

		h.tester.Advance(600 * time.Millisecond)
		rEnd, ok := h.tester.Find("新对话第一句")
		if !ok {
			t.Fatalf("落定后找不到新对话首句")
		}
		if math.Abs(float64(r0.W-rEnd.W)) > 0.5 || math.Abs(float64(r0.Y-rEnd.Y)) > 0.5 {
			t.Fatalf("欢迎页首句不应播气泡入场动画：r0=%+v rEnd=%+v", r0, rEnd)
		}
		if math.Abs(float64(rAfterAdopt.W-rEnd.W)) > 0.5 || math.Abs(float64(rAfterAdopt.Y-rEnd.Y)) > 0.5 {
			t.Fatalf("adoptDraft 后不应重播气泡动画：rAfterAdopt=%+v rEnd=%+v", rAfterAdopt, rEnd)
		}
	})

	// 4. 发送瞬间鼠标悬停在随发送消失的顶部附件缩略图上（同帧多 pass），气泡动画不得被吞掉。
	t.Run("same_frame_multipass_unhover_does_not_eat_animation", func(t *testing.T) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		now := time.Now().UnixMilli()
		s := seedTestSession(t, h, "多 pass 防吞动画", []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "前置问题"}}, Timestamp: now - 20_000},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "前置回答"}}, StopReason: llm.StopDone, Timestamp: now - 15_000},
		})
		h.app.sessions.OpenSession(s.ID)
		h.applyUntil("加载会话", func() bool {
			v := h.app.CurrentView()
			return v != nil && !v.Loading && len(v.Messages) == 2
		})
		h.app.Composer.Attachments = []state.PendingAttachment{
			{Id: "att-unhover", Name: "unhover.png", IsImage: true, MediaType: "image/png"},
		}
		h.notifyAll()
		h.tester.Advance(17 * time.Millisecond)
		h.tester.Frame()

		attRect, ok := h.tester.Find("预览图片：unhover.png")
		if !ok {
			t.Fatalf("找不到顶部图片附件缩略图，画面上是 %q", h.tester.Texts())
		}
		// 让指针停在顶部图片附件缩略图上，发送时附件条清空会触发 unhoverGone 同帧 Pass 2。
		if err := h.tester.Focus("消息"); err != nil {
			t.Fatalf("聚焦输入框失败：%v", err)
		}
		h.tester.MoveTo(ui.Point{X: attRect.X + attRect.W/2, Y: attRect.Y + attRect.H/2})
		h.tester.Frame()

		h.sendByEnter("带着图片发一句")
		r0, ok := h.tester.Find("带着图片发一句")
		if !ok {
			t.Fatalf("发送后找不到气泡")
		}
		h.tester.Advance(500 * time.Millisecond)
		rEnd, ok := h.tester.Find("带着图片发一句")
		if !ok {
			t.Fatalf("落定后找不到气泡")
		}
		if r0.W/rEnd.W > 0.95 {
			t.Fatalf("同帧多 pass 吞掉了气泡入场动画：r0=%+v rEnd=%+v", r0, rEnd)
		}
	})

	// 5. 三态 ReduceMotion：系统开启减少动态效果时，应用设为 "off" 仍应正常播气泡微弹；设为 "on"/"system" 则瞬切。
	t.Run("reduce_motion_three_state_override", func(t *testing.T) {
		runMode := func(sysReduce bool, appMode string, wantAnimate bool) {
			h := newHarness(t)
			setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
			h.app.Prefs.ReduceMotion = appMode
			h.tester.SetPreferences(ui.Preferences{ReduceMotion: sysReduce, TextScale: 1})
			now := time.Now().UnixMilli()
			s := seedTestSession(t, h, "减少动效三态", []llm.Message{
				{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "旧问"}}, Timestamp: now - 20_000},
				{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "旧答"}}, StopReason: llm.StopDone, Timestamp: now - 15_000},
			})
			h.app.sessions.OpenSession(s.ID)
			h.applyUntil("加载会话", func() bool {
				v := h.app.CurrentView()
				return v != nil && !v.Loading && len(v.Messages) == 2
			})
			h.tester.Advance(17 * time.Millisecond)
			h.tester.Frame()

			if err := h.tester.Focus("消息"); err != nil {
				t.Fatalf("聚焦输入框失败：%v", err)
			}
			h.sendByEnter("检验减少动效行为")
			r0, ok := h.tester.Find("检验减少动效行为")
			if !ok {
				t.Fatalf("sys=%v mode=%s 首帧找不到气泡", sysReduce, appMode)
			}
			h.tester.Advance(500 * time.Millisecond)
			rEnd, ok := h.tester.Find("检验减少动效行为")
			if !ok {
				t.Fatalf("sys=%v mode=%s 终帧找不到气泡", sysReduce, appMode)
			}
			animated := r0.W/rEnd.W < 0.95
			if animated != wantAnimate {
				t.Fatalf("sys=%v mode=%s animated=%v, want=%v (r0=%+v rEnd=%+v)", sysReduce, appMode, animated, wantAnimate, r0, rEnd)
			}
		}

		runMode(true, "system", false)
		runMode(true, "off", true)
		runMode(false, "on", false)
	})

	// 6. 独立会话窗口：新开窗时已有刚发消息不重播，窗口内接着发出的新气泡照常播放微弹入场。
	t.Run("popout_session_window_bubble_arrive", func(t *testing.T) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		now := time.Now().UnixMilli()
		s := seedTestSession(t, h, "独立窗口气泡动画", []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "历史问题"}}, Timestamp: now - 20_000},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "历史回答"}}, StopReason: llm.StopDone, Timestamp: now - 15_000},
		})
		h.app.sessions.ShowSession(s.ID)
		h.applyUntil("加载会话", func() bool {
			v := h.app.Views[s.ID]
			return v != nil && !v.Loading && len(v.Messages) == 2
		})
		// 模拟刚在主窗口发完 100ms 后打开独立窗口：独立窗口首帧不应对已有消息重播。
		h.app.Views[s.ID].Messages[0].SentAt = time.Now()
		sw := &state.SessionPopoutWindow{SessionID: s.ID}
		pop := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)

		old0, ok := pop.Find("历史问题")
		if !ok {
			t.Fatalf("独立窗口找不到历史问题")
		}
		pop.Advance(500 * time.Millisecond)
		oldEnd, ok := pop.Find("历史问题")
		if !ok {
			t.Fatalf("独立窗口落定后找不到历史问题")
		}
		if math.Abs(float64(old0.W-oldEnd.W)) > 0.5 {
			t.Fatalf("独立窗口首次打开不应重播已有消息动画：old0=%+v oldEnd=%+v", old0, oldEnd)
		}

		// 在已打开的独立窗口里发送一条新消息，应按同样曲线入场。
		deskwin.SendToSession(&h.app.App, &h.app.desktop.windows, s.ID, "独立窗口新发消息")
		pop.Frame()
		new0, ok := pop.Find("独立窗口新发消息")
		if !ok {
			t.Fatalf("独立窗口找不到新发消息")
		}
		pop.Advance(500 * time.Millisecond)
		newEnd, ok := pop.Find("独立窗口新发消息")
		if !ok {
			t.Fatalf("独立窗口落定后找不到新发消息")
		}
		if scale0 := new0.W / newEnd.W; scale0 < 0.90 || scale0 > 0.94 {
			t.Fatalf("独立窗口新发消息未按 0.92 起步：scale0=%.4f (new0=%+v newEnd=%+v)", scale0, new0, newEnd)
		}
	})
}
