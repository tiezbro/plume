// chat_session_reveal.go 编排跨会话与「欢迎页 ↔ 对话流」切换的方向感知 ContentReveal 显影动效。
package transcript

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// sessionSwitchDir 按侧栏会话列表顺位计算切换方向：下切（含欢迎页进历史会话）返回 +1，上切（含切回新对话）返回 -1，同会话返回 0。
func sessionSwitchDir(sessions []session.Summary, prevID, nextID string) int {
	if prevID == nextID {
		return 0
	}
	if prevID == "" {
		return 1
	}
	if nextID == "" {
		return -1
	}
	prevIdx, nextIdx := -1, -1
	for i := range sessions {
		switch sessions[i].ID {
		case prevID:
			prevIdx = i
		case nextID:
			nextIdx = i
		}
		if prevIdx >= 0 && nextIdx >= 0 {
			break
		}
	}
	if prevIdx >= 0 && nextIdx >= 0 && prevIdx != nextIdx {
		if nextIdx < prevIdx {
			return -1
		}
		return 1
	}
	return 1
}

// setupTranscriptReveal 在跨会话切换时为中栏新内容施加统一 Arc UI 动效（210ms EaseEnter 0.28→1.0 + 280ms 零过冲 ±6px 微移），
// 按侧栏会话顺位感知上下方向；旧内容已同步卸载零叠字，Draft→Persisted 晋升与 ReduceMotion 不触发闪烁。
func setupTranscriptReveal(
	cp *pane.ChatPane,
	enterOnMount bool,
	readSession func() (string, *state.SessionView),
	readSessions func() []session.Summary,
	readRed func() bool,
) *motion.ContentReveal {
	var reveal *motion.ContentReveal
	if enterOnMount {
		reveal = motion.NewContentRevealEntering(motion.RevealContent, 1, ui.Untrack(readRed))
	} else {
		reveal = motion.NewContentReveal(motion.RevealContent)
	}
	if cp != nil {
		cp.TranscriptRevealAlpha = reveal.Alpha
	}
	type sessPair struct {
		sid string
		sv  *state.SessionView
	}
	initPair := ui.Untrack(func() sessPair {
		sid, sv := readSession()
		return sessPair{sid: sid, sv: sv}
	})
	lastSID, lastSV := initPair.sid, initPair.sv
	first := true
	ui.Watch(func() sessPair {
		sid, sv := readSession()
		return sessPair{sid: sid, sv: sv}
	}, func(cur, _ sessPair) {
		if first {
			first = false
			return
		}
		switched := cur.sv != nil && lastSV != nil && cur.sv != lastSV && cur.sid != lastSID
		prevSID := lastSID
		lastSID, lastSV = cur.sid, cur.sv
		if !switched {
			return
		}
		dir := 1
		if readSessions != nil {
			dir = sessionSwitchDir(readSessions(), prevSID, cur.sid)
		}
		reveal.Trigger(dir, ui.Untrack(readRed))
	})
	return reveal
}

// newTranscriptColMetricsMemo 计算对话流列宽与左右内边距；在右侧面板普通开合滑行期间（0 < PanelProgress < 1）
// 锁定正文折行宽为 min(当前宽, 终态宽) 并保持水平居中跟随，消除每帧重排换行与上下剧跳，仅在真正变宽/收窄那 1 帧轻呼吸淡入。
func (a *view) newTranscriptColMetricsMemo(
	cp *pane.ChatPane,
	stageWSig, listW *ui.Signal[float32],
	readDockW func() float32,
	maxWMemo *ui.Memo[float32],
	isChild bool,
	readRed func() bool,
) (*ui.Memo[transcriptColMetrics], *ui.Animated) {
	var handoverSig *ui.Signal[pane.PanelHandoverState]
	if cp != nil && !isChild && !cp.IsPopout() && !a.composer.Panes.IsSplit() {
		handoverSig = cp.EnsurePanelHandover()
	}
	var (
		wasSliding     bool
		lockedColW     float32
		lastSteadyColW float32
	)
	colMetrics := ui.NewMemo(func() transcriptColMetrics {
		a.watchDomains(kit.DomainLayout, kit.DomainPanel)
		_ = stageWSig.Get()
		w := a.paneInitialWidth(cp, 0)
		if w <= 0 {
			w = listW.Get()
		}
		dockW := safeDockWidth(readDockW)
		maxW := maxWMemo.Get()
		pl, pr, bw := kit.ComputeTranscriptColumnMetrics(w, dockW, maxW, isChild)
		availW := max(float32(0), w-dockW)
		minColW := float32(240)
		curColW := min(maxW, max(minColW, availW-pl-(pr-dockW)))
		if handoverSig == nil || w <= 0 {
			return transcriptColMetrics{padLeft: pl, padRight: pr, bubbleMaxW: bw, colMaxW: maxW}
		}
		ho := handoverSig.Get()
		sliding := ho.Active && ho.PanelProgress > 0.001 && ho.PanelProgress < 0.999
		if !sliding {
			wasSliding = false
			lockedColW = 0
			lastSteadyColW = curColW
			return transcriptColMetrics{padLeft: pl, padRight: pr, bubbleMaxW: bw, colMaxW: maxW}
		}
		if !wasSliding {
			wasSliding = true
			// 使用滑行前最后稳态列宽 lastSteadyColW，避免首帧因 stageW 已推进一小步导致列宽突增 +1 帧跳行。
			startColW := curColW
			if lastSteadyColW > 0 {
				startColW = lastSteadyColW
			}
			lockedColW = startColW
			if ho.PanelOpen && ho.TargetStageW > 0 {
				tPL, tPR, _ := kit.ComputeTranscriptColumnMetrics(ho.TargetStageW, 0, maxW, isChild)
				tColW := min(maxW, max(minColW, ho.TargetStageW-tPL-tPR))
				lockedColW = min(startColW, tColW)
			}
		}
		if lockedColW <= 0 || lockedColW >= maxW-0.5 {
			return transcriptColMetrics{padLeft: pl, padRight: pr, bubbleMaxW: bw, colMaxW: maxW, sliding: true}
		}
		useColW := min(lockedColW, max(minColW, availW-32))
		side := max(float32(16), (availW-useColW)*0.5)
		return transcriptColMetrics{
			padLeft:    side,
			padRight:   side + dockW,
			bubbleMaxW: useColW,
			colMaxW:    useColW,
			sliding:    true,
		}
	})

	reflowAlpha := ui.NewAnimated(float32(1), ui.Animation{Duration: 160 * time.Millisecond, Ease: motion.EaseOut})
	first := true
	ui.Watch(func() [2]float32 {
		cm := colMetrics.Get()
		sFlag := float32(0)
		if cm.sliding {
			sFlag = 1
		}
		return [2]float32{cm.bubbleMaxW, sFlag}
	}, func(cur, prev [2]float32) {
		if first {
			first = false
			return
		}
		if (cur[1] > 0.5 || prev[1] > 0.5) && math.Abs(float64(cur[0]-prev[0])) > 12 && !ui.Untrack(readRed) {
			reflowAlpha.Jump(0.76)
			reflowAlpha.Animate(1, ui.Animation{Duration: 160 * time.Millisecond, Ease: motion.EaseOut})
		}
	})
	return colMetrics, reflowAlpha
}

func (a *view) buildWelcomeWithReveal(cp *pane.ChatPane, animate bool, pal ui.Reader[theme.Palette]) {
	var revealAttr s.Attr
	if animate {
		// 欢迎页内部 welcome-hero 已自带微升缩放动效，而居中输入框要求首帧垂直位置零跳变，
		// 因此外层仅施加纯 GPU Opacity 显影，既柔和过渡又保持输入框稳落靶心。
		reveal := motion.NewContentRevealEntering(motion.RevealContent, -1, ui.Untrack(a.reducedReader(pal)))
		revealAttr = reveal.OpacityAttr()
	}
	ui.Column().Key(paneScopedKey(cp, "welcome-reveal-clip")).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
	).Children(func() {
		ui.Column().Key(paneScopedKey(cp, "welcome-reveal-host")).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), revealAttr,
		).Children(func() {
			a.buildWelcomeFor(cp, func() { a.buildComposerCenteredFor(true, cp) })
		})
	})
}
