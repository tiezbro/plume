// chat_turn_anchor_test.go 回归验证发送消息后的回合首帧直达上顶留白、流式含表格与结束切换逐帧零闪烁、
// 短回复结束后底部操作栏立即可见、超屏无缝交还 FollowEnd、插话同步上顶与切换会话重置。
package transcript

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func setupTurnAnchorTranscript(
	t *testing.T,
	id string,
	rounds int,
	reduced bool,
	floating bool,
	viewH float32,
) (*state.App, *state.SessionView, *pane.ChatPane, *state.TranscriptViewport, *ui.Tester) {
	t.Helper()
	sv := makeMultiRoundView(id, rounds, false)
	if len(sv.Messages) >= 2 {
		sv.Messages[len(sv.Messages)-1].Text = "上一轮完整回复的最后一段，用来验证上顶后顶部仍保留上下文锚点 PREV-CONTEXT-TAIL。"
	}
	a := newWiringTestApp()
	if reduced {
		a.Prefs.ReduceMotion = "on"
	} else {
		a.Prefs.ReduceMotion = "off"
	}
	a.CurrentID = sv.Id
	a.Sessions = []session.Summary{{ID: sv.Id, Title: "回合上顶测试", CWD: "/tmp/proj"}}
	a.Views[sv.Id] = sv

	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	cp.SessionID = sv.Id
	cp.StageW = 840
	if floating {
		cp.SetComposerDockH(128)
	}
	a.Composer.Panes.Primary = cp
	a.Composer.Panes.ActiveID = cp.ID

	p := theme.Compute(false, s.RGB(59, 130, 246), 0.5)
	p.Reduced = reduced
	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(p, "")
		theme.Bind(ui.NewSignal(p))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
			if floating {
				newView(a, &Host{}).buildTranscriptForWithDock(sv, cp, nil, true)
			} else {
				BuildTranscriptFor(a, &Host{}, sv, cp)
			}
		})
	}, 840, viewH)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	vp := a.TranscriptViewportFor(cp, sv)
	if vp == nil || vp.ListEl == nil || vp.ScrollState == nil {
		t.Fatalf("对话流列表与滚动状态未挂载")
	}
	return a, sv, cp, vp, tt
}

func sendAnchoredTurn(a *state.App, sv *state.SessionView, id int, text string, steered bool) (*state.ChatMessage, *state.ChatMessage) {
	now := time.Now()
	user := &state.ChatMessage{
		Id: id, Seq: id, Mine: true, Done: true, Steered: steered,
		CreatedAt: now, SentAt: now, Text: text,
	}
	reply := &state.ChatMessage{
		Id: id + 1, Seq: id + 1, Mine: false, Done: false,
		CreatedAt: now, StartedAt: now, ModelID: "model-a",
	}
	sv.Messages = append(sv.Messages, user)
	a.AnchorTranscriptToSentMessageForSession(sv, user.Id)
	sv.Messages = append(sv.Messages, reply)
	sv.Cancel = func() {}
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer)
	return user, reply
}

func hasReplyFooterActionButtonBelow(tt *ui.Tester, minY float32) bool {
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleButton && acc.Bounds.H > 0 && acc.Bounds.Y > minY &&
			strings.Contains(acc.Name, "复制") {
			return true
		}
	}
	return false
}

func hasBackToLatestButton(tt *ui.Tester) bool {
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleButton && acc.Bounds.H > 0 && strings.Contains(acc.Name, "回到底部") {
			return true
		}
	}
	return false
}

// TestTurnAnchorChoreographedGlideAndStaggeredReveal 验证发送时的联动编排：
// 1. 视口以 220ms EasePlumeOut 平滑上推且绝不闪现「回到底部」按钮；
// 2. 视口上推期间新气泡与尾槽保持隐藏跳过底端输入框区，滚到位后气泡原位播放 Plume 原生 UserBubbleArriveTransform 弹出，尾槽随后接力淡入；
// 3. 滑行中途向上滚动立即取消推顶并把控制权交还用户。
func TestTurnAnchorChoreographedGlideAndStaggeredReveal(t *testing.T) {
	// 校验等待滑行门控与原生弹出/尾槽接力曲线。
	baseT := time.Now()
	fakeVP := &state.TranscriptViewport{
		TurnAnchor: state.TranscriptTurnAnchor{Gliding: true, GlideEndAt: baseT.Add(turnAnchorGlideDuration)},
	}
	if !turnAnchorWaitingForGlide(fakeVP, baseT.Add(80*time.Millisecond), baseT) {
		t.Fatalf("视口快速上推前半段应继续隐藏气泡跳过底端区域")
	}
	if turnAnchorWaitingForGlide(fakeVP, baseT.Add(turnAnchorGlideDuration-turnAnchorBubbleLead), baseT) {
		t.Fatalf("视口进入顶部缓停尾段（完成约 96%% 位移）时应立即放行原位弹出，避免滚到位后干等")
	}
	fakeVP.TurnAnchor.Gliding = false
	if turnAnchorWaitingForGlide(fakeVP, baseT.Add(40*time.Millisecond), baseT) {
		t.Fatalf("用户中断或提前退出滑行后应立刻放行气泡，绝不卡死隐藏")
	}
	if y, sc, done := anim.UserBubbleArriveTransform(260 * time.Millisecond); sc <= 1.0 || y >= 0 || done {
		t.Fatalf("落位后应复用 Plume 原生过冲微弹曲线：y=%.2f sc=%.4f done=%v", y, sc, done)
	}
	if a, _, done := turnAnchorTailReveal(40 * time.Millisecond); a != 0 || done {
		t.Fatalf("滚到位后 40ms 内尾槽应稍晚于气泡接力浮现：a=%.3f done=%v", a, done)
	}
	if a, y, done := turnAnchorTailReveal(turnAnchorTailPostGlideDelay + turnAnchorTailDuration); a != 1 || y != 0 || !done {
		t.Fatalf("尾槽淡入结束态应精确归位停钟：a=%.3f y=%.2f done=%v", a, y, done)
	}

	a, sv, cp, vp, tt := setupTurnAnchorTranscript(t, "sess-anchor-choreo", 10, false, true, 760)
	beforeY := vp.ScrollState.Y()
	if beforeY <= 100 {
		t.Fatalf("前置长对话应溢出到底部：Y=%.1f MaxY=%.1f", beforeY, vp.ScrollState.MaxY())
	}

	const sentText = "大后天呢"
	sendAnchoredTurn(a, sv, 901, sentText, false)

	// 滑行前半段：视口平滑向上推进，且绝不可误闪「回到底部」悬浮按钮。
	tt.Advance(16 * time.Millisecond)
	tt.Advance(48 * time.Millisecond)
	if !vp.TurnAnchor.Gliding {
		t.Fatalf("发送后 64ms 应处于视口平滑上推滑行中：Y=%.1f MaxY=%.1f", vp.ScrollState.Y(), vp.ScrollState.MaxY())
	}
	if vp.ScrollState.Y() <= beforeY {
		t.Fatalf("滑行中滚动偏移应单调推进：beforeY=%.1f curY=%.1f", beforeY, vp.ScrollState.Y())
	}
	if hasBackToLatestButton(tt) {
		t.Fatalf("上推滑行期间绝不可误闪「回到底部」悬浮按钮")
	}

	// 推进至 220ms 视口滚到位 + 原生微弹落定。
	for range 45 {
		tt.Advance(16 * time.Millisecond)
	}
	if vp.TurnAnchor.Gliding {
		t.Fatalf("220ms 滑行结束后应退出 Gliding：Y=%.1f MaxY=%.1f", vp.ScrollState.Y(), vp.ScrollState.MaxY())
	}
	if vp.TurnAnchor.MinHeight < 300 {
		t.Fatalf("新消息落定后本回合容器应持有目标最小高供回复向下生长，实际 minH=%.1f", vp.TurnAnchor.MinHeight)
	}

	listRect := vp.ListEl.Bounds()
	dockInset := transcriptBottomPadding(true, cp.EnsureComposerDockH().Peek(), cp.EnsureComposerDockH().Peek(), listRect.H)
	readableH := listRect.H - dockInset
	bubbleSettled, ok := tt.Find(sentText)
	if !ok {
		t.Fatalf("落定后新用户气泡应在可视区可见，texts=%q", tt.Texts())
	}
	relY := bubbleSettled.Y - listRect.Y
	if relY < readableH*0.10 || relY > readableH*0.42 {
		t.Fatalf("落定后气泡应停在视口偏上方（预留约 20%% 上下文）：relY=%.1f readableH=%.1f (%.1f%%)",
			relY, readableH, relY/readableH*100)
	}
	prevCtx, hasPrev := findAccessRectContaining(tt, "PREV-CONTEXT-TAIL")
	if !hasPrev || prevCtx.Y+prevCtx.H > bubbleSettled.Y+2 {
		t.Fatalf("新气泡上方应保留上一轮上下文末尾：hasPrev=%v prev=%+v bubble=%+v", hasPrev, prevCtx, bubbleSettled)
	}
	if blankBelow := (listRect.Y + readableH) - (bubbleSettled.Y + bubbleSettled.H); blankBelow < readableH*0.45 {
		t.Fatalf("新气泡下方应留足生长画布：blankBelow=%.1f readableH=%.1f", blankBelow, readableH)
	}
	assertTranscriptCleanReactive(t, tt)

	// 另测：滑行中途向上滚动立即取消推顶，不反拉回底。
	a2, sv2, _, vp2, tt2 := setupTurnAnchorTranscript(t, "sess-anchor-interrupt", 10, false, true, 760)
	sendAnchoredTurn(a2, sv2, 905, "滑行中途打断测试", false)
	tt2.Advance(16 * time.Millisecond)
	tt2.Advance(32 * time.Millisecond)
	if !vp2.TurnAnchor.Gliding {
		t.Fatalf("前置应处于上推滑行中")
	}
	lr2 := vp2.ListEl.Bounds()
	tt2.Wheel(ui.Point{X: lr2.X + lr2.W/2, Y: lr2.Y + lr2.H/2}, 0, -140, true, 0)
	tt2.Advance(16 * time.Millisecond)
	if vp2.TurnAnchor.Gliding || (!vp2.TurnAnchor.Frozen && vp2.TurnAnchor.MsgID != 0) {
		t.Fatalf("滑行中途向上滚动应立刻停止滑行并冻结或清空未入屏留白：anchor=%+v", vp2.TurnAnchor)
	}
	yInt := vp2.ScrollState.Y()
	for range 12 {
		tt2.Advance(32 * time.Millisecond)
	}
	if vp2.ScrollState.Y() > yInt+4 {
		t.Fatalf("用户打断滑行后绝不可反拉回底：afterInterrupt=%.1f final=%.1f", yInt, vp2.ScrollState.Y())
	}
	assertTranscriptCleanReactive(t, tt2)
}

// TestTurnAnchorSmoothStreamingNoFlickerAndFooterAppearsImmediately 验证缺陷 #1 与 #3 修复：
// 1. 非减弱动效下流式输出表格+段落及 reply.Done 切换瞬间，逐 16ms 帧用户气泡 Y 坐标零上下跳动（<=1.5px）；
// 2. 短/中回复流式结束且留白仍在时，底部操作栏按钮立即显现，无需用户滚动清零留白。
func TestTurnAnchorSmoothStreamingNoFlickerAndFooterAppearsImmediately(t *testing.T) {
	a, sv, _, vp, tt := setupTurnAnchorTranscript(t, "sess-anchor-flicker-footer", 10, false, true, 840)
	const sentText = "大后天天气表格"
	_, reply := sendAnchoredTurn(a, sv, 911, sentText, false)
	for range 30 {
		tt.Advance(16 * time.Millisecond)
	}

	baseline, ok := tt.Find(sentText)
	if !ok {
		t.Fatalf("未找到新发送的用户气泡")
	}
	baseY := baseline.Y

	chunks := []string{
		"大后天（周日）转晴但很冷：天晴、部分时间多云，8-15°C。\n\n",
		"| 项目 | 预报 |\n| :--- | :--- |\n| 天气 | 天晴，部分时间多云，寒冷 |\n",
		"| 气温 | 8-15°C（比前一天调低了 1°C） |\n| 风 | 5-6 级偏北风，有阵风 |\n| 湿度 | 55%-85%，比周六干爽 |\n\n",
		"周日出门玩可行，但要按 10°C 上下的体感穿衣，带件挡风的外套。",
	}
	maxDrift := 0.0
	for idx, ch := range chunks {
		reply.Text += ch
		reply.SyncStream(true)
		a.Signals.Notify(kit.DomainChat)
		for f := range 10 {
			tt.Advance(16 * time.Millisecond)
			if cur, found := tt.Find(sentText); found {
				if d := math.Abs(float64(cur.Y - baseY)); d > maxDrift {
					maxDrift = d
				}
				if d := math.Abs(float64(cur.Y - baseY)); d > 2.0 {
					t.Fatalf("chunk=%d frame=%d 流式输出期间用户气泡发生上下闪烁跳动：baseY=%.1f curY=%.1f drift=%.1f minH=%.1f",
						idx, f, baseY, cur.Y, d, vp.TurnAnchor.MinHeight)
				}
			}
		}
	}

	// 模拟回复结束（reply.Done=true, sv.Cancel=nil），持续推进到逐字显影完毕，验证零跳动且底部操作栏立即现身。
	reply.Done = true
	reply.FinishedAt = time.Now()
	reply.SyncStream(false)
	sv.Cancel = nil
	a.Signals.Notify(kit.DomainChat)
	for f := range 90 {
		tt.Advance(32 * time.Millisecond)
		if cur, found := tt.Find(sentText); found {
			if d := math.Abs(float64(cur.Y - baseY)); d > maxDrift {
				maxDrift = d
			}
			if d := math.Abs(float64(cur.Y - baseY)); d > 2.0 {
				t.Fatalf("post-done frame=%d 回复收尾期间用户气泡发生闪烁跳动：baseY=%.1f curY=%.1f drift=%.1f minH=%.1f",
					f, baseY, cur.Y, d, vp.TurnAnchor.MinHeight)
			}
		}
	}

	if vp.TurnAnchor.MinHeight < 300 {
		t.Fatalf("该中等长度回复应仍持有最小高锚定在原位，实际 minH=%.1f", vp.TurnAnchor.MinHeight)
	}
	if !hasReplyFooterActionButtonBelow(tt, baseY+baseline.H) {
		t.Fatalf("回复结束后底部操作栏按钮必须立即渲染显示（maxDrift=%.1f minH=%.1f）", maxDrift, vp.TurnAnchor.MinHeight)
	}
	assertTranscriptCleanReactive(t, tt)
}

func TestTurnAnchorStreamingHoldsUserBubbleSteadyThenHandsOffToFollowEnd(t *testing.T) {
	a, sv, _, vp, tt := setupTurnAnchorTranscript(t, "sess-anchor-stream", 10, true, false, 600)
	const sentText = "请按步骤展开分析"
	_, reply := sendAnchoredTurn(a, sv, 921, sentText, false)
	for range 4 {
		tt.Frame()
	}

	initialMinH := vp.TurnAnchor.MinHeight
	if initialMinH < 300 {
		t.Fatalf("前置应具备足够回合最小高：minH=%.1f", initialMinH)
	}
	anchorBefore, ok := tt.Find(sentText)
	if !ok {
		t.Fatalf("未找到新发送的用户气泡")
	}
	baseScrollY := vp.ScrollState.Y()

	// 阶段 1：回复在最小高画布内逐段流式生长，用户气泡 Y 与 ScrollState.Y 必须纹丝不动。
	for step := 1; step <= 4; step++ {
		reply.Text += fmt.Sprintf("第 %d 段流式回复内容：在下方空白画布中自然向下展开，不推挤上方用户问题。\n\n", step)
		reply.SyncStream(true)
		a.Signals.Notify(kit.DomainChat)
		tt.Advance(32 * time.Millisecond)
		tt.Advance(32 * time.Millisecond)

		anchorNow, found := tt.Find(sentText)
		if !found {
			t.Fatalf("step=%d 空白区内流式生长期间用户气泡丢失", step)
		}
		if drift := math.Abs(float64(anchorNow.Y - anchorBefore.Y)); drift > 0.5 {
			t.Fatalf("step=%d 空白区内流式生长时用户气泡发生漂移：beforeY=%.1f nowY=%.1f drift=%.1f minH=%.1f",
				step, anchorBefore.Y, anchorNow.Y, drift, vp.TurnAnchor.MinHeight)
		}
		if sDrift := math.Abs(float64(vp.ScrollState.Y() - baseScrollY)); sDrift > 0.25 {
			t.Fatalf("step=%d 空白区内流式生长时滚动偏移不应漂移：baseY=%.2f nowY=%.2f", step, baseScrollY, vp.ScrollState.Y())
		}
	}

	// 阶段 2：继续流式输出超过一屏净高，最小高自然失效并由原生 FollowEnd 追底展示最新内容。
	for step := 5; step <= 26; step++ {
		reply.Text += fmt.Sprintf("超屏追底段落 %02d：持续拉长正文直至完全填满当前回合留白并触发自动跟底。\n\n", step)
	}
	reply.Text += "STREAM-TAIL-OVERFLOW-FINAL"
	reply.SyncStream(true)
	a.Signals.Notify(kit.DomainChat)
	for range 6 {
		tt.Advance(32 * time.Millisecond)
	}

	if vp.TurnAnchor.MinHeight > 0.5 {
		t.Fatalf("回复填满视口后最小高约束应归零：minH=%.1f msgID=%d", vp.TurnAnchor.MinHeight, vp.TurnAnchor.MsgID)
	}
	dist := vp.ScrollState.MaxY() - vp.ScrollState.Y()
	if !vp.ListEl.AtEnd() && dist > 2 {
		t.Fatalf("留白耗尽后应无缝交还 FollowEnd 贴底跟随：AtEnd=%v Y=%.1f MaxY=%.1f dist=%.1f",
			vp.ListEl.AtEnd(), vp.ScrollState.Y(), vp.ScrollState.MaxY(), dist)
	}
	if _, found := findAccessRectContaining(tt, "STREAM-TAIL-OVERFLOW-FINAL"); !found {
		t.Fatalf("交还 FollowEnd 后最末流式正文应在可视区内可见，texts=%q", tt.Texts())
	}
	assertTranscriptCleanReactive(t, tt)
}

func TestTurnAnchorShortReplyHoldsThenTrimsOnUpScroll(t *testing.T) {
	a, sv, _, vp, tt := setupTurnAnchorTranscript(t, "sess-anchor-short", 10, true, false, 600)
	const sentText = "给我一句简短结论"
	_, reply := sendAnchoredTurn(a, sv, 941, sentText, false)
	for range 4 {
		tt.Frame()
	}

	reply.Text = "收到，方案可行。"
	reply.Done = true
	reply.FinishedAt = time.Now()
	reply.SyncStream(false)
	sv.Cancel = nil
	a.Signals.Notify(kit.DomainChat)
	for range 12 {
		tt.Advance(64 * time.Millisecond)
	}

	heldMinH := vp.TurnAnchor.MinHeight
	if heldMinH < 300 {
		t.Fatalf("短回复结束后最小高应暂留原地防整屏突坠，实际 minH=%.1f", heldMinH)
	}
	bubbleBefore, ok := tt.Find(sentText)
	if !ok {
		t.Fatalf("短回复结束后用户气泡应保持可见")
	}
	if !hasReplyFooterActionButtonBelow(tt, bubbleBefore.Y+bubbleBefore.H) {
		t.Fatalf("短回复结束后底部操作栏按钮应立即可见，不应等滚屏清零留白才出现")
	}
	listRect := vp.ListEl.Bounds()
	if bubbleBefore.Y-listRect.Y > listRect.H*0.45 {
		t.Fatalf("短回复结束后用户气泡不应掉回底部：bubbleY=%.1f listH=%.1f", bubbleBefore.Y-listRect.Y, listRect.H)
	}

	// 用户手动向上滚离底部超过留白高度：留白应平滑裁切归零，避免回底残余僵尸空白。
	midPt := ui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}
	for range 6 {
		tt.Wheel(midPt, 0, -90, true, 0)
		tt.Advance(16 * time.Millisecond)
	}
	tt.Advance(16 * time.Millisecond)

	if vp.TurnAnchor.MinHeight > 0.5 || vp.TurnAnchor.MsgID != 0 {
		t.Fatalf("大幅上滚离开底部后回合最小高应完全回收归零：minH=%.1f msgID=%d frozen=%v",
			vp.TurnAnchor.MinHeight, vp.TurnAnchor.MsgID, vp.TurnAnchor.Frozen)
	}
	assertTranscriptCleanReactive(t, tt)
}

func TestTurnAnchorMidTurnSteerAndConsecutiveShortTurns(t *testing.T) {
	a, sv, _, vp, tt := setupTurnAnchorTranscript(t, "sess-anchor-steer", 10, true, false, 600)

	const steerText = "运行中插话纠偏：改用方案一"
	_, reply1 := sendAnchoredTurn(a, sv, 961, steerText, true)
	for range 4 {
		tt.Frame()
	}
	if vp.TurnAnchor.MsgID != 961 || vp.TurnAnchor.MinHeight < 300 {
		t.Fatalf("运行中插话应同步触发上顶最小高：msgID=%d minH=%.1f", vp.TurnAnchor.MsgID, vp.TurnAnchor.MinHeight)
	}
	listRect := vp.ListEl.Bounds()
	steerRect, ok := tt.Find(steerText)
	if !ok || steerRect.Y-listRect.Y > listRect.H*0.45 {
		t.Fatalf("插话气泡应停在视口偏上方：ok=%v rect=%+v list=%+v", ok, steerRect, listRect)
	}

	reply1.Text = "好的，已切换到方案一。"
	reply1.Done = true
	reply1.SyncStream(false)
	sv.Cancel = nil
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	tt.Frame()

	const nextText = "紧接着第二个短问题"
	sendAnchoredTurn(a, sv, 963, nextText, false)
	for range 4 {
		tt.Frame()
	}
	if vp.TurnAnchor.MsgID != 963 || vp.TurnAnchor.MinHeight < 300 {
		t.Fatalf("连续短回合发送应切换锚定到新消息并重建最小高：msgID=%d minH=%.1f", vp.TurnAnchor.MsgID, vp.TurnAnchor.MinHeight)
	}
	nextRect, ok := tt.Find(nextText)
	if !ok || nextRect.Y-listRect.Y > listRect.H*0.45 {
		t.Fatalf("连续短回合新气泡应停在视口偏上方：ok=%v rect=%+v list=%+v", ok, nextRect, listRect)
	}
	assertTranscriptCleanReactive(t, tt)
}

func TestTurnAnchorFirstTurnHistoryWindowAndUnmountCleanup(t *testing.T) {
	t.Run("first_turn_has_no_bogus_spacer_or_overflow", func(t *testing.T) {
		sv := &state.SessionView{Id: "sess-anchor-first"}
		a := newWiringTestApp()
		a.Prefs.ReduceMotion = "on"
		a.CurrentID = sv.Id
		a.Sessions = []session.Summary{{ID: sv.Id, Title: "首轮对话"}}
		a.Views[sv.Id] = sv
		cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
		cp.SessionID = sv.Id
		cp.StageW = 840

		sendAnchoredTurn(a, sv, 101, "第一条欢迎页消息", false)
		p := theme.Compute(false, s.RGB(59, 130, 246), 0.5)
		p.Reduced = true
		tt := ui.NewTester(func() {
			theme.ApplyContextWithFont(p, "")
			theme.Bind(ui.NewSignal(p))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				BuildTranscriptFor(a, &Host{}, sv, cp)
			})
		}, 840, 600)
		tt.SetLocale("zh-Hans")
		tt.Frame()
		tt.Frame()

		vp := &sv.TranscriptViewport
		if vp.TurnAnchor.MinHeight > 0.5 {
			t.Fatalf("首轮上方无历史内容时不应产生多余最小高：minH=%.1f", vp.TurnAnchor.MinHeight)
		}
		if vp.ScrollState.MaxY() > 1 {
			t.Fatalf("首轮短消息不应撑出假滚动条：MaxY=%.1f", vp.ScrollState.MaxY())
		}
		assertTranscriptCleanReactive(t, tt)
	})

	t.Run("history_window_send_and_session_switch_cleanup", func(t *testing.T) {
		sv := makeMultiRoundView("sess-anchor-hist", 24, false)
		a := newWiringTestApp()
		a.Prefs.ReduceMotion = "on"
		a.CurrentID = sv.Id
		a.Sessions = []session.Summary{{ID: sv.Id, Title: "历史分窗发送"}}
		a.Views[sv.Id] = sv
		cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
		cp.SessionID = sv.Id
		cp.StageW = 840
		mounted := ui.NewSignal(true)

		p := theme.Compute(false, s.RGB(59, 130, 246), 0.5)
		p.Reduced = true
		tt := ui.NewTester(func() {
			theme.ApplyContextWithFont(p, "")
			theme.Bind(ui.NewSignal(p))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				ui.Show(mounted.Get, func() {
					BuildTranscriptFor(a, &Host{}, sv, cp)
				})
			})
		}, 840, 600)
		tt.SetLocale("zh-Hans")
		tt.Frame()
		tt.Frame()

		vp := &sv.TranscriptViewport
		vp.Window.End = 8
		vp.Window.Size = 8
		a.Signals.Notify(kit.DomainChat)
		tt.Frame()

		const histSend = "从历史分窗直接发送的新问题"
		sendAnchoredTurn(a, sv, 991, histSend, false)
		for range 4 {
			tt.Frame()
		}
		if vp.Window.End != 0 {
			t.Fatalf("历史分窗发消息应立即切回最新窗：End=%d", vp.Window.End)
		}
		if vp.TurnAnchor.MinHeight < 300 {
			t.Fatalf("历史分窗发消息后应保留回合上顶最小高：minH=%.1f", vp.TurnAnchor.MinHeight)
		}
		rect, ok := tt.Find(histSend)
		if !ok || rect.Y-vp.ListEl.Bounds().Y > vp.ListEl.Bounds().H*0.45 {
			t.Fatalf("历史分窗发消息后气泡应落在视口偏上方：ok=%v rect=%+v", ok, rect)
		}

		mounted.Set(false)
		tt.Frame()
		if vp.TurnAnchor.MsgID != 0 || vp.TurnAnchor.MinHeight != 0 {
			t.Fatalf("切离会话卸载时应清空回合锚定态：anchor=%+v", vp.TurnAnchor)
		}

		mounted.Set(true)
		tt.Frame()
		tt.Frame()
		if vp.TurnAnchor.MinHeight != 0 {
			t.Fatalf("重新打开会话不应恢复旧的回合最小高：minH=%.1f", vp.TurnAnchor.MinHeight)
		}
		assertTranscriptCleanReactive(t, tt)
	})
}

func TestTurnAnchorSmoothModeOverflowHandoff(t *testing.T) {
	a, sv, _, vp, tt := setupTurnAnchorTranscript(t, "sess-anchor-smooth-handoff", 10, false, false, 600)
	_, reply := sendAnchoredTurn(a, sv, 981, "平滑模式超屏交还测试", false)
	for range 30 {
		tt.Advance(16 * time.Millisecond)
	}
	if vp.TurnAnchor.MinHeight < 300 {
		t.Fatalf("首帧落稳后应持有回合最小高：minH=%.1f", vp.TurnAnchor.MinHeight)
	}

	for step := 1; step <= 26; step++ {
		reply.Text += fmt.Sprintf("平滑交还段落 %02d：填满空白区后平滑过渡到 FollowEnd 自动跟底。\n\n", step)
	}
	reply.Text += "SMOOTH-HANDOFF-SENTINEL"
	reply.SyncStream(true)
	a.Signals.Notify(kit.DomainChat)
	for range 120 {
		tt.Advance(32 * time.Millisecond)
	}

	if vp.TurnAnchor.MinHeight > 0.5 {
		t.Fatalf("超屏后最小高约束应归零：anchor=%+v", vp.TurnAnchor)
	}
	dist := vp.ScrollState.MaxY() - vp.ScrollState.Y()
	if !vp.ListEl.AtEnd() && dist > 2 {
		t.Fatalf("平滑交还完成后应稳定贴底并重挂 FollowEnd：AtEnd=%v Y=%.1f MaxY=%.1f dist=%.1f",
			vp.ListEl.AtEnd(), vp.ScrollState.Y(), vp.ScrollState.MaxY(), dist)
	}
	if _, found := findAccessRectContaining(tt, "SMOOTH-HANDOFF-SENTINEL"); !found {
		t.Fatalf("平滑交还后末尾哨兵文本应在可视区可见")
	}

	// 长回复结束后自动拆回普通虚拟化行（保留贴底位置且清空 TurnAnchor）。
	reply.Done = true
	reply.FinishedAt = time.Now()
	reply.SyncStream(false)
	sv.Cancel = nil
	a.Signals.Notify(kit.DomainChat)
	for range 60 {
		tt.Advance(32 * time.Millisecond)
	}
	if vp.TurnAnchor.MsgID != 0 || vp.TurnAnchor.MinHeight != 0 {
		t.Fatalf("超屏长回复结束后应自动清空锚定并拆回普通列表行：anchor=%+v", vp.TurnAnchor)
	}
	if dist := vp.ScrollState.MaxY() - vp.ScrollState.Y(); !vp.ListEl.AtEnd() && dist > 2 {
		t.Fatalf("超屏长回复拆回普通行后应保持贴底：AtEnd=%v dist=%.1f", vp.ListEl.AtEnd(), dist)
	}
	assertTranscriptCleanReactive(t, tt)
}

func TestTurnAnchorToolGroupToReplyZeroShiftAndNoScrollbarWake(t *testing.T) {
	a, sv, _, vp, tt := setupTurnAnchorTranscript(t, "sess-anchor-tool-reply", 12, false, true, 840)
	const sentText = "12 月 15 号呢"
	_, reply := sendAnchoredTurn(a, sv, 951, sentText, false)
	for range 30 {
		tt.Advance(16 * time.Millisecond)
	}
	base, ok := tt.Find(sentText)
	if !ok {
		t.Fatalf("未找到新发送的用户气泡")
	}
	baseY := base.Y
	baseScrollY := vp.ScrollState.Y()
	baseMaxY := vp.ScrollState.MaxY()

	checkSteady := func(stage string, f int) {
		cur, found := tt.Find(sentText)
		if !found {
			t.Fatalf("%s f=%02d 用户气泡丢失", stage, f)
		}
		if d := math.Abs(float64(cur.Y - baseY)); d > 0.25 {
			t.Fatalf("%s f=%02d 活跃锚定期间用户气泡发生偏移：baseY=%.2f curY=%.2f drift=%.2f",
				stage, f, baseY, cur.Y, d)
		}
		// 核心第一性原理断言：无需任何滚动条屏蔽补丁，ScrollState.Y 与 MaxY 必须纹丝不动（<=0.25px），天然零唤醒滚动条。
		if sy := vp.ScrollState.Y(); math.Abs(float64(sy-baseScrollY)) > 0.25 {
			t.Fatalf("%s f=%02d ScrollState.Y 发生漂移将唤醒滚动条：base=%.2f cur=%.2f (d=%.2f)",
				stage, f, baseScrollY, sy, sy-baseScrollY)
		}
		if my := vp.ScrollState.MaxY(); math.Abs(float64(my-baseMaxY)) > 0.25 {
			t.Fatalf("%s f=%02d ScrollState.MaxY 发生漂移：base=%.2f cur=%.2f (d=%.2f)",
				stage, f, baseMaxY, my, my-baseMaxY)
		}
	}

	// Stage 1: 工具调用步开始（ItemTail -> ItemToolGroup 含 RevealEntrance + embedded-tail）
	tc := &state.ToolCallEntry{Id: "tc-1", Name: "web_search", Summary: `澳门 12月15日`, Done: false}
	reply.ToolCalls = append(reply.ToolCalls, tc)
	a.Signals.Notify(kit.DomainChat)
	for f := range 25 {
		tt.Advance(16 * time.Millisecond)
		checkSteady("tool-start", f)
	}

	// Stage 2: 工具步完成并进入下一条助手正文消息（对齐真实多步 Agent 链路）
	tc.Done = true
	reply.Done = true
	reply.FinishedAt = time.Now()
	finalReply := &state.ChatMessage{
		Id: 953, Seq: 953, Mine: false, Done: false,
		CreatedAt: time.Now(), StartedAt: time.Now(), ModelID: "model-a",
	}
	sv.Messages = append(sv.Messages, finalReply)
	a.Signals.Notify(kit.DomainChat)
	for f := range 10 {
		tt.Advance(16 * time.Millisecond)
		checkSteady("tool-done", f)
	}

	// Stage 3: 助手回复首字到达 → 嵌入 Mulling 指示行隐藏 → 流式继续增长
	finalReply.Text = "12 月 15"
	finalReply.SyncStream(true)
	a.Signals.Notify(kit.DomainChat)
	for f := range 15 {
		tt.Advance(16 * time.Millisecond)
		checkSteady("reply-1", f)
	}

	finalReply.Text += " 日（周二）澳门多云、部分时间有阳光，气温 15–22°C。\n\n白天微暖，早晚清凉。"
	finalReply.SyncStream(true)
	a.Signals.Notify(kit.DomainChat)
	for f := range 25 {
		tt.Advance(16 * time.Millisecond)
		checkSteady("reply-2", f)
	}

	finalReply.Done = true
	finalReply.FinishedAt = time.Now()
	finalReply.SyncStream(false)
	sv.Cancel = nil
	a.Signals.Notify(kit.DomainChat)
	for f := range 90 {
		tt.Advance(32 * time.Millisecond)
		checkSteady("reply-done", f)
	}
	finalRect, found := tt.Find(sentText)
	if !found || math.Abs(float64(finalRect.Y-baseY)) > 0.25 {
		t.Fatalf("完整工具组→流式回复→收尾全程用户气泡应零漂移：baseY=%.2f finalY=%.2f found=%v", baseY, finalRect.Y, found)
	}
	if dist := vp.ScrollState.MaxY() - vp.ScrollState.Y(); dist > 0.5 {
		t.Fatalf("短回复收尾后应精确贴底且无视口外多余可滚空白：Y=%.2f MaxY=%.2f dist=%.2f", vp.ScrollState.Y(), vp.ScrollState.MaxY(), dist)
	}
	if !hasReplyFooterActionButtonBelow(tt, baseY+base.H) {
		t.Fatalf("收尾后底部操作栏按钮应立即可见")
	}
	assertTranscriptCleanReactive(t, tt)
}

func TestTurnAnchorShortChatTopSendStillPlaysBubbleArrive(t *testing.T) {
	runCase := func(name string, rounds int, viewH float32, sendTwice bool) {
		t.Run(name, func(t *testing.T) {
			a, sv, _, _, tt := setupTurnAnchorTranscript(t, "sess-"+name, rounds, false, true, viewH)
			if sendTwice {
				_, r1 := sendAnchoredTurn(a, sv, 201, "第一条短消息", false)
				for range 25 {
					tt.Advance(16 * time.Millisecond)
				}
				r1.Text = "好的。有需要随时叫我。"
				r1.Done = true
				r1.SyncStream(false)
				sv.Cancel = nil
				a.Signals.Notify(kit.DomainChat)
				for range 10 {
					tt.Advance(16 * time.Millisecond)
				}
			}
			const sentText = "没事了"
			sendAnchoredTurn(a, sv, 211, sentText, false)
			minW, maxW, finalW := float32(1e9), float32(0), float32(0)
			for range 36 {
				tt.Advance(16 * time.Millisecond)
				if r, ok := tt.Find(sentText); ok && r.W > 0 {
					if r.W < minW {
						minW = r.W
					}
					if r.W > maxW {
						maxW = r.W
					}
					finalW = r.W
				}
			}
			if finalW <= 0 || minW >= finalW-1.5 || maxW <= finalW+0.02 {
				t.Fatalf("发送后必须完整播放 Plume 原生缩放微弹动效（含 0.92 起跳与 >1.0 过冲）：minW=%.2f maxW=%.2f finalW=%.2f",
					minW, maxW, finalW)
			}
			assertTranscriptCleanReactive(t, tt)
		})
	}
	runCase("tall_no_overflow", 1, 1100, false)
	runCase("short_then_second", 1, 900, true)
	runCase("long_chat_glide", 10, 760, false)
}
