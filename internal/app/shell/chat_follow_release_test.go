package shell

import (
	"fmt"
	"math"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

type followMetrics struct {
	meanJump  float64
	reversals float64
	stalls    float64
	stdDev    float64
	meanSpeed float64
}

// streamFollowMetrics 在真实应用里按 gapAt(i) 的间隔灌入 chunk(i)，共 total 段，逐帧量屏幕上同一段字往上走了多少，
// 返回开始滚动以后、还在输出时的相邻帧速度差均值、变向占比、停住（< 0.1px/帧）占比及速度标准差。
func streamFollowMetrics(t *testing.T, h *harness, chunk func(i int) string, gapAt func(i int) time.Duration, total int, atEnd func()) followMetrics {
	t.Helper()
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Frame()
	h.sendByEnter("写长一点")
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })
	// MyGo 1.0 中 Tester.Frame() 恰好推进一帧（16ms），Advance(17ms) 会跑 2 帧（33ms）；
	// 为精准逐帧采样 60Hz 屏幕位移，此处每步恰好调用 1 次 Frame()（16ms），并在喂入新段时只排干 updates 队列不多推帧。
	const tick = 16 * time.Millisecond
	var speeds []float64
	elapsed, next := time.Duration(0), time.Duration(0)
	last, lastRef := 0.0, ""
	for sent := 0; sent < total; {
		if elapsed >= next {
			part := chunk(sent)
			want := h.app.CurrentView().Messages[1].Text + part
			h.model.next <- part
			deadline := time.After(5 * time.Second)
			for h.app.CurrentView().Messages[1].Text != want {
				select {
				case fn := <-h.updates:
					fn()
				case <-deadline:
					t.Fatalf("等不到收到正文增量")
				}
			}
			next += gapAt(sent)
			sent++
		}
		h.tester.Frame()
		elapsed += tick
		if kit.ScrollMaxY(h.app.CurrentView().ScrollState) < 1 {
			continue
		}
		// 跟住同一段字直到它接近顶边再换最靠下的一段；用 Find 读取未裁剪真实 Y，避免 MyGo 1.0 AccessInfo.Bounds 在顶边裁剪区卡在 clip.Y。
		ref, refY := "", math.Inf(-1)
		for _, acc := range h.tester.AccessAll() {
			if lastRef != "" && strings.HasPrefix(acc.Name, lastRef+"段") && acc.Bounds.Y > 60 {
				if r, ok := h.tester.Find(acc.Name); ok && r.Y > 60 {
					ref, refY = lastRef, float64(r.Y)
					break
				}
			}
		}
		if ref == "" {
			for _, acc := range h.tester.AccessAll() {
				if at := strings.Index(acc.Name, "段"); strings.HasPrefix(acc.Name, "第") && at > 0 && acc.Bounds.Y < 520 {
					if r, ok := h.tester.Find(acc.Name); ok && r.Y > 60 && r.Y < 520 && float64(r.Y) > refY {
						ref, refY = acc.Name[:at], float64(r.Y)
					}
				}
			}
		}
		if ref != "" && ref == lastRef {
			speeds = append(speeds, last-refY)
		} else {
			speeds = append(speeds, math.NaN())
		}
		last, lastRef = refY, ref
	}
	if atEnd != nil {
		atEnd()
	}
	close(h.model.next)
	var jumps, accels, valid []float64
	moving, stalled := false, 0
	for _, v := range speeds {
		if math.IsNaN(v) {
			continue
		}
		moving = moving || v >= 0.1
		if moving {
			valid = append(valid, v)
			if v < 0.1 {
				stalled++
			}
		}
	}
	for i := 1; i < len(speeds); i++ {
		if !math.IsNaN(speeds[i]) && !math.IsNaN(speeds[i-1]) {
			jumps = append(jumps, math.Abs(speeds[i]-speeds[i-1]))
			accels = append(accels, speeds[i]-speeds[i-1])
		} else {
			accels = append(accels, math.NaN())
		}
	}
	if len(jumps) < 150 || len(valid) < 150 {
		t.Fatalf("可比较的帧太少（jumps=%d valid=%d），测量无效", len(jumps), len(valid))
	}
	sumJump := 0.0
	for _, j := range jumps {
		sumJump += j
	}
	sumSpeed := 0.0
	for _, v := range valid {
		sumSpeed += v
	}
	meanSpeed := sumSpeed / float64(len(valid))
	sumSq := 0.0
	for _, v := range valid {
		d := v - meanSpeed
		sumSq += d * d
	}
	flips, pairs := 0, 0
	for i := 1; i < len(accels); i++ {
		a, b := accels[i-1], accels[i]
		if math.IsNaN(a) || math.IsNaN(b) {
			continue
		}
		pairs++
		if a*b < 0 && math.Abs(a) > 0.3 && math.Abs(b) > 0.3 {
			flips++
		}
	}
	return followMetrics{
		meanJump:  sumJump / float64(len(jumps)),
		reversals: float64(flips) / float64(pairs),
		stalls:    float64(stalled) / float64(len(valid)),
		stdDev:    math.Sqrt(sumSq / float64(len(valid))),
		meanSpeed: meanSpeed,
	}
}

// TestFollowReleaseSmoothsFastOutput 对齐旧 Plume useFollowBottom 的释放层 + 两级弹簧：快速输出时正文一段一段台阶式长高，
// 上移的速度不该每帧忽快忽慢。旧实现只有列表的单级弹簧，相邻帧速度差平均 3.1px、七成多的帧在变向；
// 两级串起来以后每长一段只减速一次、之后平稳加速（约 2.3px、三成）。
// 顺带验证追赶途中超出布局高度的最新一行照样画出来（不被行裁掉），从视口底边升上来。
func TestFollowReleaseSmoothsFastOutput(t *testing.T) {
	h := newHarness(t)
	fast := func(i int) string {
		return fmt.Sprintf("第%03d段这是一段较快输出的正文内容用来填满整行的文字测试滚动跟随的平滑程度。\n\n", i)
	}
	inked := false
	m := streamFollowMetrics(t, h, fast, func(int) time.Duration { return 40 * time.Millisecond }, 220, func() {
		// 输出中最靠下的那段字：它正落在追赶的那一截里，区域里应有字的墨迹。
		bottom := ""
		bottomY := float32(-1)
		for _, acc := range h.tester.AccessAll() {
			if strings.HasPrefix(acc.Name, "第") && acc.Bounds.Y > bottomY && acc.Bounds.Y < 600 {
				bottom, bottomY = acc.Name, acc.Bounds.Y
			}
		}
		r, ok := h.tester.Find(bottom)
		if !ok {
			return
		}
		img := h.tester.Image()
		ref := img.At(int(r.X)+2, int(r.Y)-6)
		for y := int(r.Y); y < int(r.Y+r.H) && y < img.Bounds().Dy(); y++ {
			for x := int(r.X); x < int(r.X+r.W) && x < img.Bounds().Dx(); x++ {
				if img.At(x, y) != ref {
					inked = true
					return
				}
			}
		}
	})
	if m.meanJump > 2.7 || m.reversals > 0.45 {
		t.Errorf("快速输出时正文上移不够平稳：相邻帧速度差平均 %.2fpx（应 ≤ 2.7），速度变向的帧占 %.0f%%（应 ≤ 45%%）", m.meanJump, m.reversals*100)
	}
	if !inked {
		t.Error("追赶途中最靠下的那段字应照样画出来，不该被布局高度裁掉")
	}
}

// TestFollowReleaseSmoothsSlowLineOutput 覆盖慢速逐行输出（主因）：
// 旧实现慢于 0.5px/ms 就不走释放层，两级弹簧二三百毫秒内把每一行单独追平、行间减速甚至停住，看上去一顶一顶的；
// 统一走按行间隔释放的释放层后，无论均匀慢速还是带停顿的不规则行间隔，上移速度都应保持连续平稳。
func TestFollowReleaseSmoothsSlowLineOutput(t *testing.T) {
	t.Run("uniform_slow_lines", func(t *testing.T) {
		h := newHarness(t)
		slow := func(i int) string {
			return fmt.Sprintf("第%03d段一行一行慢慢输出的正文。\n\n", i)
		}
		m := streamFollowMetrics(t, h, slow, func(int) time.Duration { return 300 * time.Millisecond }, 40, nil)
		t.Logf("均匀慢速：均速 %.2fpx/帧，标准差 %.2fpx，相邻帧速度差均值 %.2fpx，停住 %.1f%%", m.meanSpeed, m.stdDev, m.meanJump, m.stalls*100)
		if m.meanJump > 0.12 || m.stdDev > 0.35 || m.stalls > 0.01 {
			t.Errorf("均匀慢速逐行输出仍有明显脉冲：相邻帧速度差均值 %.2fpx（应 ≤ 0.12），标准差 %.2fpx（应 ≤ 0.35），停住 %.1f%%（应 ≤ 1%%）",
				m.meanJump, m.stdDev, m.stalls*100)
		}
	})

	t.Run("irregular_slow_lines", func(t *testing.T) {
		h := newHarness(t)
		// 贴近真实录屏的不规则行间隔（140ms–480ms，均值约 280ms），旧实现会在较长间隔里完全停住再猛起步。
		gaps := []time.Duration{
			160 * time.Millisecond, 320 * time.Millisecond, 460 * time.Millisecond,
			200 * time.Millisecond, 380 * time.Millisecond, 140 * time.Millisecond,
			420 * time.Millisecond, 260 * time.Millisecond, 480 * time.Millisecond,
			180 * time.Millisecond,
		}
		slow := func(i int) string {
			return fmt.Sprintf("第%03d段按不规则节奏慢慢冒出的正文。\n\n", i)
		}
		m := streamFollowMetrics(t, h, slow, func(i int) time.Duration { return gaps[i%len(gaps)] }, 45, nil)
		t.Logf("不规则慢速：均速 %.2fpx/帧，标准差 %.2fpx，相邻帧速度差均值 %.2fpx，停住 %.1f%%", m.meanSpeed, m.stdDev, m.meanJump, m.stalls*100)
		if m.meanJump > 0.15 || m.stalls > 0.02 {
			t.Errorf("不规则慢速输出仍有明显停顿或脉冲：相邻帧速度差均值 %.2fpx（应 ≤ 0.15），停住 %.1f%%（应 ≤ 2%%）",
				m.meanJump, m.stalls*100)
		}
	})
}

// TestFollowReleasePinsHeightOnNewLineArrival 覆盖次因：
// 1. 仍在输出且上一行已追平时，新行进入布局当帧布局高度不应先整行撑高再回缩，列表 MaxY 须单调平滑增长；
// 2. 锁定高度期间即使没有新字淡入（例如窗口变窄导致折行增高），也能靠绘制后高度变化通知自动测量并追平，不卡在旧高度；
// 3. 回复完成并过尾窗后再缩放窗口，不再重播追赶动画，当帧一步到位。
func TestFollowReleasePinsHeightOnNewLineArrival(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Frame()
	h.sendByEnter("写长一点")
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })

	// 先输出足够撑满视口的正文（末尾不带空行，停在行中），保持流式未结束并等待 1.5s 让第一级弹簧完全追平。
	var initial strings.Builder
	for i := range 22 {
		fmt.Fprintf(&initial, "第%03d段铺底正文，用来让消息列表进入贴底滚动状态并随后进入追平态。\n\n", i)
	}
	initial.WriteString("末尾行开头")
	h.model.next <- initial.String()
	h.applyUntil("收到初始正文", func() bool { return h.app.CurrentView().Messages[1].Text == initial.String() })
	// 默认流式匀速节拍（110 ch/s）下需先放完初始 22 段正文并等一级弹簧追平，再测试新行到达的防跳变。
	for range 25 {
		h.tester.Advance(200 * time.Millisecond)
		h.tester.Frame()
		if view := h.app.CurrentView(); view != nil && kit.ScrollMaxY(view.ScrollState) >= 20 && view.Messages[1].Pace != nil && view.Messages[1].Pace.MaxShown() >= len(initial.String()) {
			break
		}
	}
	h.tester.Advance(1500 * time.Millisecond)
	h.tester.Frame()

	view := h.app.CurrentView()
	startMaxY := kit.ScrollMaxY(view.ScrollState)
	if startMaxY < 20 {
		t.Fatalf("初始正文未撑满视口：MaxY=%.1f", startMaxY)
	}
	refLabel := "第010段铺底正文，用来让消息列表进入贴底滚动状态并随后进入追平态。"
	refRect, ok := h.tester.Find(refLabel)
	if !ok {
		t.Fatalf("未找到参照段 %q", refLabel)
	}

	// 先补齐当前行再起新段：换行落在真实单帧 Advance 里，而不是被 applyUntil 的 Frame 一次性 settle 吞掉。
	// 旧实现会在新行进布局当帧把 MaxY 瞬间抬高整段（~31.5px）、下一帧又压回，正文先急跳上移再反向回弹。
	extra := "继续补齐同一行文字\n\n第022段新到达的正文内容，用于验证当帧不会被整段撑高后再压回。\n\n"
	want := view.Messages[1].Text + extra
	h.model.next <- extra
	h.applyUntil("收到新增正文", func() bool { return h.app.CurrentView().Messages[1].Text == want })

	const tick = 16666667 * time.Nanosecond
	prevMaxY := startMaxY
	peakMaxY := startMaxY
	minRefY := refRect.Y
	maxStep := float32(0)
	maxDrop := float32(0)
	maxBounceDown := float32(0)
	recordFrame := func() {
		cur := kit.ScrollMaxY(view.ScrollState)
		if d := cur - prevMaxY; d > maxStep {
			maxStep = d
		}
		if cur < peakMaxY-0.5 {
			if drop := peakMaxY - cur; drop > maxDrop {
				maxDrop = drop
			}
		}
		if cur > peakMaxY {
			peakMaxY = cur
		}
		prevMaxY = cur
		if r, found := h.tester.Find(refLabel); found {
			if r.Y > minRefY+0.5 {
				if bounce := r.Y - minRefY; bounce > maxBounceDown {
					maxBounceDown = bounce
				}
			}
			if r.Y < minRefY {
				minRefY = r.Y
			}
		}
	}
	recordFrame()
	for range 90 {
		h.tester.Advance(tick)
		recordFrame()
	}
	grew := prevMaxY - startMaxY
	t.Logf("新行追平：总增高 %.1fpx，最大单帧步长 %.1fpx，最大回缩 %.1fpx，正文反向回弹 %.1fpx", grew, maxStep, maxDrop, maxBounceDown)
	if grew < 20 {
		t.Fatalf("新增一段后列表高度应最终增长至少 20px，实际 %.1fpx", grew)
	}
	if maxDrop > 1.0 {
		t.Errorf("新行到达后布局高度出现先撑高再回缩：最大回缩 %.1fpx（应 ≤ 1.0）", maxDrop)
	}
	if maxStep > 10.0 {
		t.Errorf("新行到达当帧布局高度瞬间跳高过多：最大单帧步长 %.1fpx（应 ≤ 10.0）", maxStep)
	}
	if maxBounceDown > 0.5 {
		t.Errorf("新行到达后可见正文出现先急跳上移再向下回弹：最大回弹 %.1fpx（应 ≤ 0.5）", maxBounceDown)
	}

	// 仍在 live 且已追平、没有新字淡入时将窗口缩窄到触发正文折行，
	// 不手动触发 Frame、也不等运行行定时器：100ms 内就应靠 DrawOver 的高度变化通知开始重测并最终追平。
	settledMaxY := kit.ScrollMaxY(view.ScrollState)
	h.tester.Resize(420, 760)
	h.tester.Advance(100 * time.Millisecond)
	if mid := kit.ScrollMaxY(view.ScrollState); mid <= settledMaxY+10 {
		t.Errorf("锁定高度期间窗口变窄应在 100ms 内自动开始追赶（不依赖运行行定时器）：原 MaxY=%.1f，100ms 后 MaxY=%.1f", settledMaxY, mid)
	}
	h.tester.Advance(1500 * time.Millisecond)
	narrowMaxY := kit.ScrollMaxY(view.ScrollState)
	if narrowMaxY <= settledMaxY+60 {
		t.Errorf("锁定高度期间窗口变窄应自动测到折行增高并追平：原 MaxY=%.1f，缩窄后 MaxY=%.1f", settledMaxY, narrowMaxY)
	}

	// 结束流式并越过尾窗后再缩放窗口，确认历史消息不再滞后追赶。
	close(h.model.next)
	h.applyUntil("回复答完", func() bool { return h.app.CurrentView().Cancel == nil })
	h.settle()
	h.tester.Resize(272, 760)
	immediateMaxY := kit.ScrollMaxY(view.ScrollState)
	h.tester.Advance(600 * time.Millisecond)
	h.tester.Frame()
	afterMaxY := kit.ScrollMaxY(view.ScrollState)
	if afterMaxY <= narrowMaxY+40 {
		t.Fatalf("再次缩窄窗口应继续折行增高：前 %.1f，后 %.1f", narrowMaxY, afterMaxY)
	}
	if math.Abs(float64(afterMaxY-immediateMaxY)) > 1.0 {
		t.Errorf("已完成回复过尾窗后再缩窄窗口不应重播追赶动画：当帧 MaxY=%.1f，600ms 后 MaxY=%.1f", immediateMaxY, afterMaxY)
	}
}

// TestFollowReleaseOpensFinishedReplyAtFullHeight 打开一个已经写完的会话：回复直接按全高排，不从短处长起来，
// 操作栏当帧就在。
func TestFollowReleaseOpensFinishedReplyAtFullHeight(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Frame()
	h.sendByEnter("写长一点")
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })
	var text strings.Builder
	for i := range 12 {
		fmt.Fprintf(&text, "第%03d段已经写完的回复内容。\n\n", i)
	}
	h.model.next <- text.String()
	h.applyUntil("收到正文", func() bool { return h.app.CurrentView().Messages[1].Text == text.String() })
	close(h.model.next)
	h.applyUntil("回复答完", func() bool { return h.app.CurrentView().Cancel == nil })
	h.settle()
	id := h.app.CurrentID
	settledEnd, _ := h.tester.Find("第011段已经写完的回复内容。")

	// 切走再切回来：重新挂上的回复当帧就是全高，最后一段在原处。
	now := time.Now().UnixMilli()
	other := seedTestSession(t, h, "另一个会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "别的问题"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "别的回答"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(other.ID)
	h.applyUntil("切到别的会话", func() bool { return h.app.CurrentID == other.ID })
	h.settle()
	h.app.sessions.OpenSession(id)
	h.applyUntil("切回会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.tester.Frame()
	h.tester.Frame()
	reopenedView := h.app.CurrentView()
	reopenedMaxY := kit.ScrollMaxY(reopenedView.ScrollState)
	reopened, ok := h.tester.Find("第011段已经写完的回复内容。")
	if !ok {
		t.Fatalf("切回后应看到最后一段，画面上是 %q", h.tester.Texts())
	}
	// 容器切会话显影允许 <=6.5px 纵向微升，但回复自身布局高度不得出现追赶长高。
	if math.Abs(float64(reopened.Y-settledEnd.Y)) > 6.5 {
		t.Errorf("打开写完的回复首帧偏移超出容器微升上限 6.5px：挂上时 y=%.1f（原先 %.1f）", reopened.Y, settledEnd.Y)
	}
	for range 24 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	settledReopen, _ := h.tester.Find("第011段已经写完的回复内容。")
	h.tester.Advance(500 * time.Millisecond)
	later, _ := h.tester.Find("第011段已经写完的回复内容。")
	laterMaxY := kit.ScrollMaxY(reopenedView.ScrollState)
	if math.Abs(float64(laterMaxY-reopenedMaxY)) > 1.0 {
		t.Errorf("打开写完的回复内容高度不应追赶增长：挂上时 MaxY=%.1f，之后 MaxY=%.1f", reopenedMaxY, laterMaxY)
	}
	if math.Abs(float64(settledReopen.Y-settledEnd.Y)) > 0.5 || math.Abs(float64(later.Y-settledReopen.Y)) > 0.5 {
		t.Errorf("打开写完的回复收敛后应稳停原处：settledReopen=%.1f，500ms 后 y=%.1f（原先 %.1f）", settledReopen.Y, later.Y, settledEnd.Y)
	}
}

// TestFollowReleaseCatchesUpBurstAndFinishQuickly 验证分层释放不会拖慢快速输出、慢速突发大块和停笔收尾：
//  1. 快速输出（rate >= 0.5px/ms）保持 Electron 原公式 rate + buffered/40ms；
//  2. 慢速输出积攒出约 300ms 行间隔后突然出现一整块多行代码块时，超出常规单行的积压按 40ms 快速吃掉，
//     不再被 300–400ms 的慢速窗口拖到 1 秒以上；
//  3. 停笔后末尾收尾迅速追平。
func TestFollowReleaseCatchesUpBurstAndFinishQuickly(t *testing.T) {
	if got, want := chattranscript.FollowReleaseSpeed(0.8, 40, 250, true), 0.8+40.0/chattranscript.FollowReleaseMs; math.Abs(got-want) > 1e-9 {
		t.Fatalf("快速输出释放速率 = %.4f, want %.4f", got, want)
	}
	if slowBig, slowLine := chattranscript.FollowReleaseSpeed(0.08, 220, 300, true), chattranscript.FollowReleaseSpeed(0.08, 21, 300, true); slowBig < slowLine*20 {
		t.Fatalf("慢速突发 220px 大块应远快于常规单行：大块 %.3fpx/ms，单行 %.3fpx/ms", slowBig, slowLine)
	}
	if tail, live := chattranscript.FollowReleaseSpeed(0.08, 24, 300, false), chattranscript.FollowReleaseSpeed(0.08, 24, 300, true); tail <= live*2 {
		t.Fatalf("停笔收尾释放速率应明显快于慢速行间匀速：收尾 %.3fpx/ms，慢速 %.3fpx/ms", tail, live)
	}

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Frame()
	h.sendByEnter("慢速后再出一段代码")
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })

	// 先慢速逐段铺底（每 300ms 一段，把行间隔估计建立到 ~300ms 并进入贴底滚动）。
	const tick = 16666667 * time.Nanosecond
	for i := range 22 {
		part := fmt.Sprintf("第%03d段慢速铺底正文内容。\n\n", i)
		want := h.app.CurrentView().Messages[1].Text + part
		h.model.next <- part
		h.applyUntil("收到慢速段", func() bool { return h.app.CurrentView().Messages[1].Text == want })
		for range 18 {
			h.tester.Advance(tick)
		}
	}

	// 突然吐出约 220px 的代码块并结束回复，校验 750ms 内完成绝大部分追赶而不拖泥带水。
	var code strings.Builder
	code.WriteString("```go\n")
	for i := range 10 {
		fmt.Fprintf(&code, "func step%d() int { return %d }\n", i, i)
	}
	code.WriteString("```\n")
	block := code.String()
	want := h.app.CurrentView().Messages[1].Text + block
	h.model.next <- block
	h.applyUntil("收到代码块", func() bool { return h.app.CurrentView().Messages[1].Text == want })
	close(h.model.next)
	h.applyUntil("回复答完", func() bool { return h.app.CurrentView().Cancel == nil })

	// 先推进到 streamPace 把代码块文字全部放出（pace == nil，live 转为 false），再计时追平耗时。
	view := h.app.CurrentView()
	for range 120 {
		if view.Messages[1].Pace == nil {
			break
		}
		h.tester.Advance(tick)
	}
	if view.Messages[1].Pace != nil {
		t.Fatal("等待 streamPace 放完代码块超时")
	}
	h.tester.Advance(450 * time.Millisecond)
	at450 := kit.ScrollMaxY(view.ScrollState)
	h.tester.Advance(2 * time.Second)
	h.tester.Frame()
	finalMaxY := kit.ScrollMaxY(view.ScrollState)
	remaining := finalMaxY - at450
	t.Logf("慢速后突发代码块并停笔：文字放完 450ms 时 MaxY=%.1f，最终 MaxY=%.1f，剩余 %.1fpx", at450, finalMaxY, remaining)
	if remaining > 2.0 {
		t.Errorf("慢速突发代码块并停笔后，文字放完 450ms 仍落后过多：剩余 %.1fpx（应 ≤ 2.0）", remaining)
	}
}
