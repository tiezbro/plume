// status_ring.go 绘制灵动岛 5 态纯 GPU 活体状态指示器（working 3×2 六点呼吸脉冲点阵、paused 定格、
// needs-input 强调点单次轻柔 ping 后停钟、done 闭合圆盘+220ms 对勾描边、failed 红盘叉号）。
package status

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

const (
	liveRingSize      float32 = 16
	liveRingFPS       float32 = 30
	livePulsePeriodMs         = 1200.0
	liveRingCheckDur          = 220 * time.Millisecond
	liveRingPingDur           = 900 * time.Millisecond
)

// buildLiveRing 渲染 16×16 纯 GPU 活体状态指示器，严格遵循停稳/暂停/减弱动效零帧率停钟不变量。
func buildLiveRing(
	key string,
	pal ui.Reader[theme.Palette],
	stateFn func() State,
	reducedFn func() bool,
	paused bool,
) ui.Element {
	c := ui.Current()
	initState := ui.Untrack(stateFn)
	initReduced := paused || (reducedFn != nil && ui.Untrack(reducedFn))

	initCheck := float32(0)
	if initState == StateDone {
		initCheck = 1
	}
	checkAnim := ui.NewAnimated(initCheck, ui.Animation{Duration: liveRingCheckDur, Ease: theme.EasePlumeOut})

	curState := initState
	curReduced := initReduced
	var pingStart time.Time
	pingActive := false
	// 首帧挂载若已处于 needs-input 且未减弱动效，仅播放一次轻柔单次 ping 提示用户注意。
	if initState == StateNeedsInput && !initReduced {
		pingStart = c.Now()
		pingActive = true
	}

	box := ui.Box().Key(key).Style(s.Width(liveRingSize), s.Height(liveRingSize), s.NoShrink(true))

	type ringSample struct {
		state   State
		reduced bool
	}
	firstWatch := true
	ui.Watch(func() ringSample {
		return ringSample{
			state:   stateFn(),
			reduced: paused || (reducedFn != nil && reducedFn()),
		}
	}, func(next, prev ringSample) {
		curState, curReduced = next.state, next.reduced
		if firstWatch {
			firstWatch = false
			return
		}
		switch {
		case next.state == StateDone && prev.state != StateDone:
			if next.reduced {
				checkAnim.Jump(1)
			} else {
				checkAnim.Jump(0)
				checkAnim.Animate(1, ui.Animation{Duration: liveRingCheckDur, Ease: theme.EasePlumeOut})
			}
		case next.state != StateDone:
			checkAnim.Jump(0)
		case next.reduced:
			checkAnim.Jump(1)
		}

		if next.state == StateNeedsInput && prev.state != StateNeedsInput && !next.reduced {
			pingStart = c.Now()
			pingActive = true
		} else if next.state != StateNeedsInput || next.reduced {
			pingActive = false
		}
		box.Repaint()
	})
	ui.Watch(checkAnim.Get, func(_, _ float32) {
		box.Repaint()
	})
	theme.RepaintOn(box, pal)

	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		cur := pal.Peek()
		cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
		effectiveReduced := curReduced || painter.ReduceMotion()
		switch curState {
		case StateWorking:
			paintWorkingPulseMatrix(painter, cx, cy, cur.Ink, !effectiveReduced && !paused)
		case StatePaused:
			paintPausedRing(painter, cx, cy, cur.InkMuted)
		case StateNeedsInput:
			pingProgress := float32(-1)
			if pingActive && !effectiveReduced && !paused {
				elapsed := painter.Now().Sub(pingStart)
				if elapsed < 0 {
					elapsed = 0
				}
				if elapsed < liveRingPingDur {
					pingProgress = float32(elapsed.Seconds() / liveRingPingDur.Seconds())
					painter.AnimationFrameRate(liveRingFPS)
				} else {
					pingActive = false
				}
			}
			paintNeedsInputRing(painter, cx, cy, cur.Accent, pingProgress)
		case StateDone:
			doneDiscCol := cur.Ok.MixOklab(s.RGB(0, 0, 0), theme.Lerp(0.32, 0.20, cur.DarkMix))
			// 对勾笔画色按绿盘自身背景算，OnAccent 是强调色墨色，亮强调色下会画出暗勾。
			paintDoneRing(painter, cx, cy, doneDiscCol, theme.GlyphInk(doneDiscCol), checkAnim.Peek())
		case StateFailed:
			paintFailedRing(painter, cx, cy, cur.Danger, theme.GlyphInk(cur.Danger))
		}
	})
	return box
}

// paintWorkingPulseMatrix 绘制与全站去转圈规范对齐的 3×2 横向六点顺时针波浪呼吸脉冲点阵：
// 上排左中右 → 下排右中左顺时针波浪流转，中性墨色响应明暗主题，ReduceMotion / 暂停时零帧率停钟绘清晰静帧。
func paintWorkingPulseMatrix(painter *ui.Painter, cx, cy float32, col s.Color, animate bool) {
	const (
		dx        float32 = 4.2
		dy        float32 = 4.2
		staticA   float32 = 0.88
		staticRad float32 = 1.38
	)
	pts := [6][2]float32{
		{-dx, -dy / 2}, {0, -dy / 2}, {dx, -dy / 2},
		{dx, dy / 2}, {0, dy / 2}, {-dx, dy / 2},
	}
	live := animate && !painter.ReduceMotion()
	var phase float64
	if live {
		painter.AnimationFrameRate(liveRingFPS)
		ms := math.Mod(float64(painter.Now().UnixMilli()), livePulsePeriodMs)
		if ms < 0 {
			ms += livePulsePeriodMs
		}
		phase = ms / livePulsePeriodMs * 2 * math.Pi
	}
	for i, pt := range pts {
		alpha, rad := staticA, staticRad
		if live {
			wave := 0.5 + 0.5*math.Sin(phase-float64(i)*math.Pi/3)
			alpha = float32(0.42 + 0.58*wave)
			rad = float32(1.25 + 0.30*wave)
		}
		dotRect := ui.Rect{X: cx + pt[0] - rad, Y: cy + pt[1] - rad, W: rad * 2, H: rad * 2}
		painter.Fill(dotRect, col.Alpha(alpha), rad)
	}
}

func paintPausedRing(painter *ui.Painter, cx, cy float32, col s.Color) {
	const rad float32 = 6.2
	painter.Border(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, col.Alpha(0.32), 1.35, rad)
	const barW, barH, gap float32 = 2.0, 6.4, 2.0
	leftX := cx - gap*0.5 - barW
	rightX := cx + gap*0.5
	topY := cy - barH*0.5
	painter.Fill(ui.Rect{X: leftX, Y: topY, W: barW, H: barH}, col, 0.9)
	painter.Fill(ui.Rect{X: rightX, Y: topY, W: barW, H: barH}, col, 0.9)
}

func paintNeedsInputRing(painter *ui.Painter, cx, cy float32, accent s.Color, pingProgress float32) {
	// 稳态柔和外环（高辨识度，零闪烁耗电）。
	const haloR float32 = 6.2
	painter.Fill(ui.Rect{X: cx - haloR, Y: cy - haloR, W: haloR * 2, H: haloR * 2}, accent.Alpha(0.18), haloR)
	// 单次轻柔 ping 波纹：仅在切入瞬间扩散一次后自然消散并停钟。
	if pingProgress >= 0 && pingProgress < 1 {
		k := theme.EasePlumeOut(pingProgress)
		waveR := theme.Lerp(3.2, 7.6, k)
		waveAlpha := 0.65 * (1 - k)
		if waveAlpha > 0.01 {
			painter.Border(ui.Rect{X: cx - waveR, Y: cy - waveR, W: waveR * 2, H: waveR * 2}, accent.Alpha(waveAlpha), 1.4, waveR)
		}
	}
	const dotR float32 = 3.3
	painter.Fill(ui.Rect{X: cx - dotR, Y: cy - dotR, W: dotR * 2, H: dotR * 2}, accent, dotR)
}

func paintDoneRing(painter *ui.Painter, cx, cy float32, discCol, checkCol s.Color, prog float32) {
	prog = min(float32(1), max(float32(0), prog))
	const rad float32 = 6.9
	discAlpha := min(float32(1), prog/0.45)
	if discAlpha > 0.01 {
		painter.Fill(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, discCol.Alpha(discAlpha), rad)
	}
	strokeT := min(float32(1), max(float32(0), (prog-0.16)/0.84))
	if strokeT <= 0.01 {
		return
	}
	p0x, p0y := cx-3.1, cy+0.15
	p1x, p1y := cx-0.8, cy+2.45
	p2x, p2y := cx+3.3, cy-2.25
	path := (&ui.Path{}).MoveTo(p0x, p0y).Cap(ui.RoundCap).Join(ui.RoundJoin)
	if strokeT <= 0.38 {
		k := strokeT / 0.38
		path.LineTo(theme.Lerp(p0x, p1x, k), theme.Lerp(p0y, p1y, k))
	} else {
		k := (strokeT - 0.38) / 0.62
		path.LineTo(p1x, p1y)
		path.LineTo(theme.Lerp(p1x, p2x, k), theme.Lerp(p1y, p2y, k))
	}
	painter.StrokePath(path, 1.7, checkCol)
}

func paintFailedRing(painter *ui.Painter, cx, cy float32, discCol, markCol s.Color) {
	const rad float32 = 6.9
	painter.Fill(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, discCol, rad)
	const d float32 = 2.65
	a := (&ui.Path{}).MoveTo(cx-d, cy-d).LineTo(cx+d, cy+d).Cap(ui.RoundCap)
	b := (&ui.Path{}).MoveTo(cx+d, cy-d).LineTo(cx-d, cy+d).Cap(ui.RoundCap)
	painter.StrokePath(a, 1.7, markCol)
	painter.StrokePath(b, 1.7, markCol)
}
