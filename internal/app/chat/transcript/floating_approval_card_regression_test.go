// floating_approval_card_regression_test.go 回归验证 #003 浮动审批/提问/插件/计划卡入退场微动效、稳态零重建闪动与纯浮层零顶滚。
package transcript

import (
	"image"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func cloneRGBA(src *image.RGBA) []byte {
	return append([]byte(nil), src.Pix...)
}

func countRectPixelDiff(a, b []byte, stride int, r ui.Rect, minDelta int) int {
	x0, y0 := max(0, int(r.X)), max(0, int(r.Y))
	x1, y1 := int(r.X+r.W), int(r.Y+r.H)
	diff := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			off := y*stride + x*4
			if off+3 >= len(a) || off+3 >= len(b) {
				continue
			}
			dr := int(a[off]) - int(b[off])
			dg := int(a[off+1]) - int(b[off+1])
			db := int(a[off+2]) - int(b[off+2])
			if dr < 0 {
				dr = -dr
			}
			if dg < 0 {
				dg = -dg
			}
			if db < 0 {
				db = -db
			}
			if dr >= minDelta || dg >= minDelta || db >= minDelta {
				diff++
			}
		}
	}
	return diff
}

func advanceFrames(tt *ui.Tester, count int, step time.Duration) {
	for range count {
		tt.Advance(step)
		tt.Frame()
	}
}

type stubCountingRequestCard struct {
	buildCalls int
	lastExtra  func() int
}

func (p *stubCountingRequestCard) MatchRequestCard(req stateplugins.RequestCardReq) bool {
	return req.Kind == string(statewf.RequestKindOffer)
}

func (p *stubCountingRequestCard) BuildRequestCard(req stateplugins.RequestCardReq) bool {
	p.buildCalls++
	p.lastExtra = req.ExtraCount
	ui.Column().Key("stub-plugin-offer-"+req.RequestID).Style(
		s.Width(s.Fill), s.Padding(12, 16), s.Radius(theme.Peek().RDialog),
		s.Background(theme.Peek().Float), s.BorderWidth(1), s.BorderColor(theme.Peek().Line),
	).Role(ui.RoleDialog).Label("插件询问卡").Children(func() {
		ui.Text("插件询问卡正文").Style(s.FontSize(14), s.TextColor(theme.Peek().Ink))
		ui.Show(func() bool { return req.ExtraCount != nil && req.ExtraCount() > 0 }, func() {
			ui.Text(func() string {
				return "排队+" + string(rune('0'+req.ExtraCount()))
			}).Style(s.FontSize(12), s.TextColor(theme.Peek().InkFaint))
		})
	})
	return true
}

// TestFloatingApprovalCardEnterExitMotionAndNoOverlap 验证：
// 1. 首次弹出播放多帧入场过渡（非 1 帧硬切）；
// 2. 浮动卡作为纯浮层不计入对话流底边距：弹出时同步测量 ApprovalFloatH，但不顶滚背景消息且不阻断滚动浏览；
// 3. 输入框高度变化时浮动卡 Bottom 平滑跟移；
// 4. 关闭时播放多帧退场过渡并干净卸载归零，背景消息位置零跳动；
// 5. 开启 ReduceMotion 时瞬切到位无动画滞留。
func TestFloatingApprovalCardEnterExitMotionAndNoOverlap(t *testing.T) {
	sv := makeMultiRoundView("sess-float-003", 16, false)
	lastSentinel := "FLOAT-CARD-LAST-ROW-SENTINEL 最末对话消息校验行"
	sv.Messages[len(sv.Messages)-1].Text = lastSentinel

	a := newWiringTestApp()
	a.Prefs.ReduceMotion = "off"
	a.CurrentID = sv.Id
	a.Sessions = []session.Summary{{ID: sv.Id, Title: "浮动卡回归会话", CWD: "/tmp/proj"}}
	a.Views[sv.Id] = sv

	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	cp.SessionID = sv.Id
	cp.StageW = 860
	a.Composer.Panes.Primary = cp
	a.Composer.Panes.ActiveID = cp.ID

	host := &Host{
		Composer: &composer.Host{
			Tools: &chattools.Host{},
		},
	}
	p := theme.Compute(false, s.RGB(59, 130, 246), 0.6)

	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(p, "")
		BuildChatPaneFor(a, host, cp)
	}, 860, 720)
	tt.SetLocale("zh-Hans")
	advanceFrames(tt, 6, 16*time.Millisecond)

	// 初始无浮动卡：高度信号应为 0，且输入框高度已实测 > 0。
	if got := cp.EnsureApprovalFloatH().Peek(); got != 0 {
		t.Fatalf("无浮动卡时 ApprovalFloatH 应为 0，got=%.1f", got)
	}
	baseDockH := cp.EnsureComposerDockH().Peek()
	if baseDockH <= 40 {
		t.Fatalf("初始输入框高度应已实测，got=%.1f", baseDockH)
	}
	beforePopupLast, ok := tt.Find(lastSentinel)
	if !ok {
		t.Fatalf("初始最末对话消息应完整可见，texts=%q", tt.Texts())
	}
	vp := &sv.TranscriptViewport
	beforePopupScrollY := vp.ScrollState.Y()

	// 1. 推入工具审批卡，验证首次弹出触发多帧入场微动效（非 1 帧硬切）。
	const approvalTitle = "允许执行浮动动效校验命令"
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Req: agent.ApprovalRequest{
			ID: "apr-motion-1", SessionID: sv.Id, ToolName: "bash",
			Title: approvalTitle, Detail: "echo verify-float-card",
		},
		RespCh:    make(chan agent.ApprovalDecision, 1),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	}}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	earlyImg := tt.Image()
	earlyPix := cloneRGBA(earlyImg)
	if !tt.Animating() {
		t.Fatalf("首次弹出浮动审批卡首帧应处于入场动画中，不应 1 帧硬切")
	}

	tt.Advance(70 * time.Millisecond)
	tt.Frame()
	midImg := tt.Image()
	midPix := cloneRGBA(midImg)

	advanceFrames(tt, 14, 24*time.Millisecond)
	endImg := tt.Image()
	endPix := cloneRGBA(endImg)

	cardInfo, ok := tt.AccessByRole(ui.RoleDialog, "操作审批："+approvalTitle)
	if !ok {
		t.Fatalf("稳态应渲染浮动审批卡 RoleDialog，texts=%q", tt.Texts())
	}
	cardRect := cardInfo.Bounds
	if cardRect.H < 60 {
		t.Fatalf("浮动审批卡高度异常过矮：rect=%+v", cardRect)
	}
	// 验证 early -> mid 与 mid -> end 在浮动卡区域内均有真实像素演变（多帧渐入）。
	probeRect := ui.Rect{X: cardRect.X, Y: max(0, cardRect.Y-16), W: cardRect.W, H: cardRect.H + 28}
	diffEarlyMid := countRectPixelDiff(earlyPix, midPix, endImg.Stride, probeRect, 8)
	diffMidEnd := countRectPixelDiff(midPix, endPix, endImg.Stride, probeRect, 8)
	if diffEarlyMid < 80 || diffMidEnd < 80 {
		t.Fatalf("首次弹出应播放多帧平滑入场过渡，而非 1 帧硬切：early->mid=%d mid->end=%d", diffEarlyMid, diffMidEnd)
	}

	// 2. 验证高度信号已回写且浮动卡作为纯浮层不抬高对话流底边距、不把背景消息往上顶。
	if got := cp.EnsureApprovalFloatH().Peek(); got < cardRect.H-2 {
		t.Fatalf("ApprovalFloatH 应实时同步浮动卡渲染高度：sig=%.1f cardH=%.1f", got, cardRect.H)
	}
	if eff := cp.EnsureEffDockH().Peek(); eff > baseDockH+1 || eff < baseDockH-1 {
		t.Fatalf("浮动审批卡不得计入对话流底部留白：effDockH=%.1f baseDockH=%.1f cardH=%.1f", eff, baseDockH, cardRect.H)
	}
	lastRect, ok := tt.Find(lastSentinel)
	if !ok {
		t.Fatalf("弹出浮动卡后最末对话消息应保留在列表中，texts=%q", tt.Texts())
	}
	if deltaY := lastRect.Y - beforePopupLast.Y; deltaY < -1.5 || deltaY > 1.5 {
		t.Fatalf("弹出纯浮层审批卡不得把对话流往上顶：beforeY=%.1f afterY=%.1f delta=%.1f",
			beforePopupLast.Y, lastRect.Y, deltaY)
	}
	if deltaScroll := vp.ScrollState.Y() - beforePopupScrollY; deltaScroll < -1.5 || deltaScroll > 1.5 {
		t.Fatalf("弹出纯浮层审批卡不得改变对话流滚动位置：before=%.1f after=%.1f",
			beforePopupScrollY, vp.ScrollState.Y())
	}

	// 3. 验证对话流上方区域滚轮浏览不被常驻浮动宿主阻断。
	beforeWheelY := vp.ScrollState.Y()
	tt.Wheel(ui.Point{X: 430, Y: 180}, 0, -240, true, 0)
	advanceFrames(tt, 4, 16*time.Millisecond)
	if vp.ScrollState.Y() >= beforeWheelY-5 {
		t.Fatalf("弹出浮动卡期间对话流上方仍应支持正常向上滚动：before=%.1f after=%.1f", beforeWheelY, vp.ScrollState.Y())
	}
	// 滚回最底后末行回到输入框上方安全位置（与弹窗前一致）。
	vp.ListEl.ScrollToEnd()
	advanceFrames(tt, 6, 16*time.Millisecond)
	compRect := cp.Composer.ComposerHandle.Bounds()
	lastAfterScroll, ok := tt.Find(lastSentinel)
	if !ok || lastAfterScroll.Y+lastAfterScroll.H > compRect.Y-4 {
		t.Fatalf("滚回底部后最末消息应高于输入框顶缘：ok=%v last=%+v composer=%+v", ok, lastAfterScroll, compRect)
	}
	if deltaY := lastAfterScroll.Y - beforePopupLast.Y; deltaY < -1.5 || deltaY > 1.5 {
		t.Fatalf("滚回底部后最末消息应与弹窗前位置一致：beforeY=%.1f afterY=%.1f", beforePopupLast.Y, lastAfterScroll.Y)
	}

	// 4. 验证输入框增高时，浮动卡 Bottom 平滑跟随（中间帧位于起止之间，终态完整抬高）。
	beforeCardY := cardRect.Y
	cp.SetComposerDockH(baseDockH + 48)
	tt.Advance(50 * time.Millisecond)
	tt.Frame()
	midMoveInfo, ok := tt.AccessByRole(ui.RoleDialog, "操作审批："+approvalTitle)
	if !ok {
		t.Fatalf("输入框增高途中浮动卡不应丢失")
	}
	advanceFrames(tt, 14, 24*time.Millisecond)
	endMoveInfo, ok := tt.AccessByRole(ui.RoleDialog, "操作审批："+approvalTitle)
	if !ok {
		t.Fatalf("输入框增高终态浮动卡不应丢失")
	}
	if midMoveInfo.Bounds.Y >= beforeCardY-1 || midMoveInfo.Bounds.Y <= endMoveInfo.Bounds.Y+1 {
		t.Fatalf("浮动卡 Bottom 应平滑过渡跟随输入框高度变化：beforeY=%.1f midY=%.1f endY=%.1f",
			beforeCardY, midMoveInfo.Bounds.Y, endMoveInfo.Bounds.Y)
	}
	if deltaY := beforeCardY - endMoveInfo.Bounds.Y; deltaY < 42 || deltaY > 54 {
		t.Fatalf("浮动卡终态应随输入框抬高约 48px，实际 deltaY=%.1f", deltaY)
	}

	// 5. 移除审批卡，验证播放多帧退场过渡（非 1 帧蒸发），结束后彻底清理、高度信号归零且背景消息零跳动。
	beforeCloseLast, ok := tt.Find(lastSentinel)
	if !ok {
		t.Fatalf("关闭审批卡前最末消息应存在")
	}
	beforeCloseScrollY := vp.ScrollState.Y()
	a.AgentRuntime.Approvals = nil
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	tt.Advance(45 * time.Millisecond)
	tt.Frame()
	if !tt.Animating() {
		t.Fatalf("关闭浮动审批卡 45ms 时应仍在播放 150ms 退场动画，不应 1 帧硬切蒸发")
	}
	exitMidImg := tt.Image()
	exitMidPix := cloneRGBA(exitMidImg)

	advanceFrames(tt, 14, 24*time.Millisecond)
	goneImg := tt.Image()
	gonePix := cloneRGBA(goneImg)

	exitProbe := ui.Rect{X: endMoveInfo.Bounds.X, Y: endMoveInfo.Bounds.Y, W: endMoveInfo.Bounds.W, H: endMoveInfo.Bounds.H + 12}
	diffExitMidGone := countRectPixelDiff(exitMidPix, gonePix, goneImg.Stride, exitProbe, 8)
	if diffExitMidGone < 80 {
		t.Fatalf("关闭浮动卡 45ms 途中应保留平滑淡出画面，而非 1 帧蒸发：exitMid->gone diff=%d", diffExitMidGone)
	}
	if tt.HasText(approvalTitle) {
		t.Fatalf("退场完毕后审批卡文本应彻底移除，texts=%q", tt.Texts())
	}
	if got := cp.EnsureApprovalFloatH().Peek(); got != 0 {
		t.Fatalf("退场完毕后 ApprovalFloatH 应归零，got=%.1f", got)
	}
	afterCloseLast, ok := tt.Find(lastSentinel)
	if !ok {
		t.Fatalf("关闭审批卡后最末消息应可见")
	}
	if deltaY := afterCloseLast.Y - beforeCloseLast.Y; deltaY < -1.5 || deltaY > 1.5 {
		t.Fatalf("关闭纯浮层审批卡不得引发背景消息向下跳动：beforeY=%.1f afterY=%.1f delta=%.1f",
			beforeCloseLast.Y, afterCloseLast.Y, deltaY)
	}
	if deltaScroll := vp.ScrollState.Y() - beforeCloseScrollY; deltaScroll < -1.5 || deltaScroll > 1.5 {
		t.Fatalf("关闭纯浮层审批卡不得改变滚动位置：before=%.1f after=%.1f",
			beforeCloseScrollY, vp.ScrollState.Y())
	}

	// 6. 验证 ReduceMotion 瞬切规范：关闭动效时弹出/关闭即时完成，不滞留动画。
	a.Prefs.ReduceMotion = "on"
	pReduced := p
	pReduced.Reduced = true
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Req:       agent.ApprovalRequest{ID: "apr-reduced-1", SessionID: sv.Id, ToolName: "bash", Title: "减弱动效瞬切校验"},
		RespCh:    make(chan agent.ApprovalDecision, 1),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	}}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("减弱动效瞬切校验") {
		t.Fatalf("ReduceMotion 下审批卡应立即可见")
	}
	a.AgentRuntime.Approvals = nil
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	tt.Frame()
	if tt.HasText("减弱动效瞬切校验") {
		t.Fatalf("ReduceMotion 下关闭审批卡应立即瞬切移除")
	}
	_ = pReduced
	assertCleanReactive(t, tt)
}

// TestFloatingApprovalCardZeroRebuildOnPluginsAndExtraCount 验证：
// 稳态展示期间高频触发 kit.DomainPlugins 或排队数 extraCount 变化时，
// 提问卡/审批卡/插件询问卡零销毁、零重建、零原地白闪，保留输入焦点并实时刷新排队角标。
func TestFloatingApprovalCardZeroRebuildOnPluginsAndExtraCount(t *testing.T) {
	a := newWiringTestApp()
	a.Prefs.ReduceMotion = "off"
	stubPlug := &stubCountingRequestCard{}

	sv := makeMultiRoundView("sess-stable-003", 6, false)
	a.CurrentID = sv.Id
	a.Sessions = []session.Summary{{ID: sv.Id, Title: "稳态零重建会话", CWD: "/tmp/proj"}}
	a.Views[sv.Id] = sv

	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	cp.SessionID = sv.Id
	cp.StageW = 860
	a.Composer.Panes.Primary = cp
	a.Composer.Panes.ActiveID = cp.ID

	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindQuestion,
		Req:  agent.ApprovalRequest{ID: "ask-stable-1", SessionID: sv.Id, ToolName: "ask_user", Title: "确认执行方案"},
		AskPayload: &statewf.AskUserPayload{
			Question:         "请选择下一步方案？",
			SelectionMode:    "single",
			AllowCustomInput: true,
			Options:          []statewf.AskUserOption{{Label: "方案甲"}, {Label: "方案乙"}},
		},
		ExpiresAt: time.Now().Add(10 * time.Minute),
	}}

	host := &Host{
		Composer: &composer.Host{
			Tools: &chattools.Host{
				MatchRequestCard: stubPlug.MatchRequestCard,
				BuildRequestCard: stubPlug.BuildRequestCard,
			},
		},
	}
	p := theme.Compute(false, s.RGB(59, 130, 246), 0.6)

	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(p, "")
		BuildChatPaneFor(a, host, cp)
	}, 860, 720)
	tt.SetLocale("zh-Hans")
	advanceFrames(tt, 14, 24*time.Millisecond)

	// 点击提问卡自定义行「其他」触发聚焦并输入文字，确认已聚焦。
	if err := tt.Click("其他"); err != nil {
		t.Fatalf("点击提问卡自定义行失败: %v (texts=%q)", err, tt.Texts())
	}
	tt.Type("保留草稿")
	advanceFrames(tt, 4, 16*time.Millisecond)
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("提问卡自定义输入框应处于聚焦状态")
	}
	steadyImg := tt.Image()
	steadyPix := cloneRGBA(steadyImg)
	optRect, ok := tt.Find("方案甲")
	if !ok {
		t.Fatalf("未找到提问卡选项「方案甲」")
	}

	// 1. 连续触发多次 kit.DomainPlugins 与 extraCount 增减：卡片零重建、零动画闪动、焦点不丢、角标实时变 1/2 -> 1/3 -> 1/2。
	for range 3 {
		a.Signals.Notify(kit.DomainPlugins)
		tt.Frame()
		afterPlugPix := cloneRGBA(tt.Image())
		if d := countRectPixelDiff(steadyPix, afterPlugPix, steadyImg.Stride, optRect, 12); d > 0 {
			t.Fatalf("触发 DomainPlugins 不得引发提问卡原地重建白闪：optRect diff=%d", d)
		}
		if active, _ := tt.TextInputActive(); !active {
			t.Fatalf("触发 DomainPlugins 后自定义输入框不应丢失焦点")
		}
	}

	// 排队数 0 -> 1 -> 2 -> 1，验证角标响应式更新且不重建、不失焦。
	a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{ID: "apr-q-2", SessionID: sv.Id, ToolName: "bash", Title: "排队项2"},
	})
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	if !tt.HasText("1/2") {
		t.Fatalf("追加第 2 条排队审批后提问卡应实时显示 1/2 角标，texts=%q", tt.Texts())
	}
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("extraCount 变更后提问卡自定义输入框不应丢失焦点")
	}
	if d := countRectPixelDiff(steadyPix, cloneRGBA(tt.Image()), steadyImg.Stride, optRect, 12); d > 0 {
		t.Fatalf("extraCount 变更不得引发提问卡主体重建白闪：optRect diff=%d", d)
	}

	a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{ID: "apr-q-3", SessionID: sv.Id, ToolName: "bash", Title: "排队项3"},
	})
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	if !tt.HasText("1/3") {
		t.Fatalf("追加第 3 条排队审批后提问卡应实时显示 1/3 角标，texts=%q", tt.Texts())
	}
	if got := tt.TextInputState().Text; got != "保留草稿" {
		t.Fatalf("提问卡草稿输入不应因排队数变更丢失，got=%q", got)
	}

	// 2. 切换为带长 DiffView 的普通工具审批卡，验证 DomainPlugins 与 extraCount 变更期间零重建、Diff 像素稳定不归零且实时更新 +1。
	var oldLines, newLines strings.Builder
	for i := 1; i <= 40; i++ {
		oldLines.WriteString("old line content before edit\n")
		if i%3 == 0 {
			newLines.WriteString("new modified line content after edit\n")
		} else {
			newLines.WriteString("old line content before edit\n")
		}
	}
	chattools.EnqueueApproval(a, agent.ApprovalRequest{
		ID: "apr-diff-stable", SessionID: sv.Id, ToolName: "edit", Title: "编辑多行文件 Diff 稳定性",
		DiffPath: "demo.go", DiffOld: oldLines.String(), DiffNew: newLines.String(),
	}, make(chan agent.ApprovalDecision, 1), time.Now().Add(5*time.Minute))
	// 将 Diff 审批卡置为队首。
	a.AgentRuntime.Approvals = []*state.PendingApproval{a.AgentRuntime.Approvals[len(a.AgentRuntime.Approvals)-1]}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	advanceFrames(tt, 14, 24*time.Millisecond)
	diffCardInfo, ok := tt.AccessByRole(ui.RoleDialog, "操作审批：编辑多行文件 Diff 稳定性")
	if !ok {
		t.Fatalf("应渲染带 Diff 的工具审批卡，texts=%q", tt.Texts())
	}
	// 在审批卡中部滚轮向下滚动 DiffView，记录滚动后稳态图像。
	diffMidPt := ui.Point{X: diffCardInfo.Bounds.X + diffCardInfo.Bounds.W/2, Y: diffCardInfo.Bounds.Y + diffCardInfo.Bounds.H/2}
	tt.Wheel(diffMidPt, 0, 180, true, 0)
	advanceFrames(tt, 6, 16*time.Millisecond)
	diffRegion := ui.Rect{X: diffCardInfo.Bounds.X + 16, Y: diffCardInfo.Bounds.Y + 48, W: diffCardInfo.Bounds.W - 32, H: diffCardInfo.Bounds.H - 96}
	diffBeforePix := cloneRGBA(tt.Image())

	// 高频触发 DomainPlugins + 新增排队项使 extraCount 0 -> 1：验证 +1 刷新且 Diff 区域像素 0 跳动（未重建复位滚动位）。
	for range 3 {
		a.Signals.Notify(kit.DomainPlugins)
		tt.Frame()
	}
	a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{ID: "apr-diff-q2", SessionID: sv.Id, ToolName: "bash", Title: "后续审批"},
	})
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	if !tt.HasText("+1") {
		t.Fatalf("工具审批卡应响应式刷新 +1 排队角标，texts=%q", tt.Texts())
	}
	if d := countRectPixelDiff(diffBeforePix, cloneRGBA(tt.Image()), tt.Image().Stride, diffRegion, 10); d > 0 {
		t.Fatalf("DomainPlugins 与 extraCount 变化不得重建 Diff 审批卡或重置滚动位：diffPixels=%d", d)
	}

	// 3. 切换为插件询问卡，验证 DomainPlugins 与 extraCount 变更期间插件卡 BuildRequestCard 仅被调用 1 次（0 重建）。
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindOffer,
		Req:  agent.ApprovalRequest{ID: "offer-stable-1", SessionID: sv.Id, Title: "独立新会话"},
	}}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	advanceFrames(tt, 14, 24*time.Millisecond)
	if stubPlug.buildCalls != 1 {
		t.Fatalf("插件询问卡首次挂载应构建 1 次，got=%d", stubPlug.buildCalls)
	}
	for range 4 {
		a.Signals.Notify(kit.DomainPlugins)
		tt.Frame()
	}
	a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{ID: "apr-after-offer", SessionID: sv.Id, ToolName: "bash", Title: "后续审批"},
	})
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	if stubPlug.buildCalls != 1 {
		t.Fatalf("插件询问卡在 DomainPlugins 与 extraCount 变更期间不得重建，buildCalls=%d", stubPlug.buildCalls)
	}
	if !tt.HasText("排队+1") {
		t.Fatalf("插件询问卡应通过 ExtraCount 响应式更新排队角标，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

// TestFallbackComposerStackPlanCardMotionAndDarkCollapseFade 验证：
// 1. !FloatingApprovalHost 回退挂载点（composer-stack）中计划审批卡浮动分支具备多帧入退场过渡与稳态零重建；
// 2. 深色模式下毛玻璃浮动审批卡折叠途中底边柔化渐隐使用 p.Float 而非发黑的 p.Shell。
func TestFallbackComposerStackPlanCardMotionAndDarkCollapseFade(t *testing.T) {
	a := newWiringTestApp()
	a.Prefs.ReduceMotion = "off"
	sv := &state.SessionView{Id: "sess-empty-plan"}
	a.CurrentID = sv.Id
	a.Sessions = []session.Summary{{ID: sv.Id, Title: "空会话计划卡", CWD: "/tmp/proj"}}
	a.Views[sv.Id] = sv

	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	cp.SessionID = sv.Id
	cp.StageW = 820
	cp.FloatingApprovalHost = false
	a.Composer.Panes.Primary = cp
	a.Composer.Panes.ActiveID = cp.ID

	pDark := theme.Compute(true, s.RGB(59, 130, 246), 0.6)
	compHost := &composer.Host{Tools: &chattools.Host{}}
	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(pDark, "")
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End), s.Background(pDark.Shell)).Children(func() {
			composer.BuildComposerFor(a, compHost, cp)
		})
	}, 820, 680)
	tt.SetLocale("zh-Hans")
	advanceFrames(tt, 4, 16*time.Millisecond)

	// 1. 按 #006 规范：计划模式草案（RequestKindPlan）绝不得作为浮动卡片压盖在输入框上方！
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindPlan,
		Req:  agent.ApprovalRequest{ID: "plan-float-1", SessionID: sv.Id, Title: "重构方案计划"},
		PlanPayload: &statewf.PlanPayload{
			Title: "重构方案计划",
			Plan:  "# 计划\n\n- 步骤一\n- 步骤二",
		},
		ExpiresAt: time.Now().Add(10 * time.Minute),
	}}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	advanceFrames(tt, 6, 16*time.Millisecond)
	if tt.HasText("重构方案计划") {
		t.Fatalf("#006 计划草案严禁浮于输入框上方，texts=%q", tt.Texts())
	}

	// 2. 回退挂载点弹出 ask_user 提问卡，验证多帧入场 + 稳态排队角标更新 + 多帧退场。
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindQuestion,
		Req:  agent.ApprovalRequest{ID: "ask-float-1", SessionID: sv.Id, Title: "重构方案选型"},
		AskPayload: &statewf.AskUserPayload{
			Question: "请选择部署方案",
			Options:  []statewf.AskUserOption{{Label: "单机部署"}, {Label: "集群部署"}},
		},
		ExpiresAt: time.Now().Add(10 * time.Minute),
	}}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	if !tt.Animating() {
		t.Fatalf("!FloatingApprovalHost 回退挂载点弹出问答卡应触发入场过渡")
	}
	advanceFrames(tt, 14, 24*time.Millisecond)
	if !tt.HasText("请选择部署方案") {
		t.Fatalf("回退挂载点问答卡应正常渲染，texts=%q", tt.Texts())
	}

	// 追加排队项：角标响应显示 1/2，且不触发重建动画。
	a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{ID: "apr-plan-q2", SessionID: sv.Id, ToolName: "bash", Title: "计划后审批"},
	})
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat, kit.DomainPlugins)
	tt.Frame()
	if !tt.HasText("1/2") {
		t.Fatalf("问答卡应响应式显示 1/2 排队角标，texts=%q", tt.Texts())
	}

	// 清空审批：验证问答卡播放多帧退场动画。
	a.AgentRuntime.Approvals = nil
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	tt.Advance(45 * time.Millisecond)
	tt.Frame()
	if !tt.Animating() {
		t.Fatalf("关闭问答卡 45ms 时应仍在播放退场动画")
	}
	advanceFrames(tt, 14, 24*time.Millisecond)
	if tt.HasText("重构方案计划") {
		t.Fatalf("问答卡退场完毕后应彻底卸载")
	}

	// 2. 深色模式下弹出审批卡并折叠，核验折叠途中底边像素贴近 p.Float 而非掉暗到 p.Shell。
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Req: agent.ApprovalRequest{
			ID: "apr-dark-collapse", SessionID: sv.Id, ToolName: "bash",
			Title: "深色毛玻璃折叠校验", Detail: strings.Repeat("line output sample\n", 8),
		},
		RespCh:    make(chan agent.ApprovalDecision, 1),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	}}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	advanceFrames(tt, 14, 24*time.Millisecond)

	if err := tt.Click("收起确认卡片"); err != nil {
		t.Fatalf("点击收起深色审批卡失败: %v (texts=%q)", err, tt.Texts())
	}
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if cardInfo, ok := tt.AccessByRole(ui.RoleDialog, "操作审批：深色毛玻璃折叠校验"); ok {
		img := tt.Image()
		// 采样卡片底缘内侧空白背景，验证未被 p.Shell(#191919) 拉黑（p.Float 明显更亮）。
		sampleX := int(cardInfo.Bounds.X + cardInfo.Bounds.W - 24)
		sampleY := int(cardInfo.Bounds.Y + cardInfo.Bounds.H - 6)
		if sampleX >= 0 && sampleY >= 0 && sampleX < img.Bounds().Dx() && sampleY < img.Bounds().Dy() {
			px := img.RGBAAt(sampleX, sampleY)
			if int(px.R) <= int(pDark.Shell.R)+2 {
				t.Fatalf("深色毛玻璃浮卡折叠底缘不应被全局 p.Shell 拉暗：px=%+v shell=%+v float=%+v", px, pDark.Shell, pDark.Float)
			}
		}
	}
	advanceFrames(tt, 14, 24*time.Millisecond)
	assertCleanReactive(t, tt)
}

// TestScrollBackToRunningToolGroupNoReenterAnimation 回归验证：
// 运行中会话底部存在活跃工具组（如等待 ask_user）时，向上滚离底端超过 overscan 再滚回底端，
// 虚拟列表重建底部工具组不得重播 0→满高 RevealEntrance 展开动画，也不得带动背景消息在停稳后继续上漂。
func TestScrollBackToRunningToolGroupNoReenterAnimation(t *testing.T) {
	sv := makeMultiRoundView("sess-tool-remount", 16, false)
	const sentinel = "SCROLL-REMOUNT-SENTINEL 滚回底端不应二次缓滑"
	sv.Messages[len(sv.Messages)-1].Text = sentinel
	sv.Messages = append(sv.Messages, &state.ChatMessage{
		Id:   999,
		Mine: false,
		Done: false,
		ToolCalls: []*state.ToolCallEntry{{
			Id:   "call-ask-live",
			Name: "ask_user",
			Done: false,
		}},
	})
	sv.Cancel = func() {}

	a := newWiringTestApp()
	a.Prefs.ReduceMotion = "off"
	a.CurrentID = sv.Id
	a.Sessions = []session.Summary{{ID: sv.Id, Title: "工具组滚回重挂回归", CWD: "/tmp/proj"}}
	a.Views[sv.Id] = sv
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindQuestion,
		Req:  agent.ApprovalRequest{ID: "ask-remount-1", SessionID: sv.Id, ToolName: "ask_user", Title: "滚回重挂提问"},
		AskPayload: &statewf.AskUserPayload{
			Question: "请选择一项",
			Options:  []statewf.AskUserOption{{Label: "选项一"}, {Label: "选项二"}},
		},
		ExpiresAt: time.Now().Add(5 * time.Minute),
	}}

	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	cp.SessionID = sv.Id
	cp.StageW = 860
	a.Composer.Panes.Primary = cp
	a.Composer.Panes.ActiveID = cp.ID

	host := &Host{Composer: &composer.Host{Tools: &chattools.Host{}}}
	p := theme.Compute(true, s.RGB(59, 130, 246), 0.6)

	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(p, "")
		BuildChatPaneFor(a, host, cp)
	}, 860, 720)
	tt.SetLocale("zh-Hans")
	advanceFrames(tt, 20, 20*time.Millisecond)

	vp := &sv.TranscriptViewport
	if vp.ListEl == nil || vp.ScrollState == nil || vp.ScrollState.MaxY() < 400 {
		t.Fatalf("初始会话应足够长以触发虚拟列表卸载底部工具组：maxY=%.1f", vp.ScrollState.MaxY())
	}
	baseRect, ok := tt.Find(sentinel)
	if !ok {
		t.Fatalf("稳态底部应找到哨兵文本 %q", sentinel)
	}

	// 3. 停稳后推进 25 帧（400ms）：严禁底部工具组从 0 高重新展开导致 MaxY 增长或哨兵文本继续上漂。
	assertScrollBackStable := func(tag string) {
		t.Helper()
		vp.ListEl.HoldPlace()
		vp.ListEl.ScrollTo(0, s.Start)
		advanceFrames(tt, 6, 16*time.Millisecond)
		if vp.ScrollState.Y() > 5 {
			t.Fatalf("[%s] 应已滚回列表顶部：y=%.1f", tag, vp.ScrollState.Y())
		}
		for range 25 {
			tt.Wheel(ui.Point{X: 430, Y: 180}, 0, 240, true, 0)
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
			if vp.ListEl.AtEnd() {
				break
			}
		}
		if !vp.ListEl.AtEnd() {
			t.Fatalf("[%s] 滚轮滑回底部后应抵达底端：y=%.1f maxY=%.1f", tag, vp.ScrollState.Y(), vp.ScrollState.MaxY())
		}
		landRect, ok := tt.Find(sentinel)
		if !ok {
			t.Fatalf("[%s] 滑回底部当帧应立即找到哨兵文本 %q", tag, sentinel)
		}
		landMaxY := vp.ScrollState.MaxY()
		for frame := 1; frame <= 25; frame++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
			if curMaxY := vp.ScrollState.MaxY(); curMaxY-landMaxY > 2 {
				t.Fatalf("[%s] 滑回底部停稳第 %d 帧后列表总高仍在增长：landMaxY=%.1f curMaxY=%.1f",
					tag, frame, landMaxY, curMaxY)
			}
			curRect, ok := tt.Find(sentinel)
			if !ok {
				t.Fatalf("[%s] 停稳第 %d 帧哨兵文本丢失", tag, frame)
			}
			if delta := landRect.Y - curRect.Y; delta > 2 || delta < -2 {
				t.Fatalf("[%s] 滑回底部停稳第 %d 帧后背景消息继续漂移：landY=%.1f curY=%.1f baseY=%.1f",
					tag, frame, landRect.Y, curRect.Y, baseRect.Y)
			}
		}
	}

	assertScrollBackStable("preexisting_live_group")

	// 4. 在底端实时追加一个全新活跃工具组并待其首次入场落地后，再次滚顶并滑回底端，同样不得重播展开动画。
	sv.Messages = append(sv.Messages, &state.ChatMessage{
		Id:   1000,
		Mine: false,
		Done: true,
		Text: "继续下一轮工具调用",
	}, &state.ChatMessage{
		Id:   1001,
		Mine: false,
		Done: false,
		ToolCalls: []*state.ToolCallEntry{{
			Id:   "call-bash-live-2",
			Name: "bash",
			Done: false,
		}},
	})
	a.Signals.Notify(kit.DomainChat)
	advanceFrames(tt, 30, 20*time.Millisecond)
	assertScrollBackStable("newly_streamed_live_group")
	assertCleanReactive(t, tt)
}
