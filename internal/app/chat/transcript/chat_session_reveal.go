// chat_session_reveal.go 编排跨会话与「欢迎页 ↔ 对话流」切换的方向感知 ContentReveal 显影动效。
package transcript

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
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
