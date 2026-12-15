// session_reveal_test.go 验证跨会话切换方向推导与中栏 ContentReveal 在多方向、Draft 晋升、ReduceMotion 及入场挂载下的行为。
package transcript

import (
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/motion"
)

func TestSessionSwitchDirOrder(t *testing.T) {
	list := []session.Summary{
		{ID: "s1"},
		{ID: "s2"},
		{ID: "s3"},
	}
	if got := sessionSwitchDir(list, "s1", "s1"); got != 0 {
		t.Fatalf("同会话切换应返回 0，实际=%d", got)
	}
	if got := sessionSwitchDir(list, "", "s1"); got != 1 {
		t.Fatalf("欢迎页切进历史会话应返回 +1，实际=%d", got)
	}
	if got := sessionSwitchDir(list, "s2", ""); got != -1 {
		t.Fatalf("历史会话切回新对话应返回 -1，实际=%d", got)
	}
	if got := sessionSwitchDir(list, "s1", "s3"); got != 1 {
		t.Fatalf("列表下切应返回 +1，实际=%d", got)
	}
	if got := sessionSwitchDir(list, "s3", "s1"); got != -1 {
		t.Fatalf("列表上切应返回 -1，实际=%d", got)
	}
}

func TestSetupTranscriptRevealDirectionDraftAndReduceMotion(t *testing.T) {
	type sessState struct {
		sid string
		sv  *state.SessionView
	}
	sv1 := &state.SessionView{Id: "s1"}
	sv2 := &state.SessionView{Id: "s2"}
	list := []session.Summary{{ID: "s1"}, {ID: "s2"}}

	curSig := ui.NewSignal(sessState{sid: "s1", sv: sv1})
	redSig := ui.NewSignal(false)
	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	var reveal *motion.ContentReveal

	tt := ui.NewTester(func() {
		reveal = setupTranscriptReveal(cp, false, func() (string, *state.SessionView) {
			cur := curSig.Get()
			return cur.sid, cur.sv
		}, func() []session.Summary { return list }, redSig.Get)
		ui.Box().Style(s.Width(200), s.Height(200), reveal.Attr())
	}, 240, 240)
	tt.Frame()

	// 1. 首帧静止，不闪烁。
	if reveal.Alpha() < 0.999 || math.Abs(float64(reveal.OffsetY())) > 0.01 {
		t.Fatalf("首帧应静止：alpha=%.3f y=%.2f", reveal.Alpha(), reveal.OffsetY())
	}

	// 2. 向下切 s1 -> s2：从下方 +6px 轻升、透明度从 0.28 起步并在首帧落入 [0.25, 0.65] 区间后单调收敛至 1.0。
	curSig.Set(sessState{sid: "s2", sv: sv2})
	tt.Frame()
	if gotA := cp.TranscriptRevealAlpha(); gotA < 0.25 || gotA > 0.65 {
		t.Fatalf("下切首帧透明度应落入 [0.25, 0.65]，实际=%.3f", gotA)
	}
	if gotY := reveal.OffsetY(); gotY <= 0 {
		t.Fatalf("下切首帧 OffsetY 应为正（从下方升起），实际=%.2f", gotY)
	}
	for range 22 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		if reveal.OffsetY() < -0.05 {
			t.Fatalf("零过冲弹簧下切不应穿负：y=%.3f", reveal.OffsetY())
		}
	}
	if !reveal.Settled() || tt.Animating() {
		t.Fatalf("下切收敛后应停钟：alpha=%.3f y=%.3f animating=%v", reveal.Alpha(), reveal.OffsetY(), tt.Animating())
	}

	// 3. 向上切 s2 -> s1：从上方 -6px 轻落到位。
	curSig.Set(sessState{sid: "s1", sv: sv1})
	tt.Frame()
	if gotY := reveal.OffsetY(); gotY >= 0 {
		t.Fatalf("上切首帧 OffsetY 应为负（从上方落位），实际=%.2f", gotY)
	}
	for range 22 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		if reveal.OffsetY() > 0.05 {
			t.Fatalf("零过冲弹簧上切不应穿正：y=%.3f", reveal.OffsetY())
		}
	}

	// 4. Draft -> Persisted 原地晋升（同 sv 指针仅 sid 改变）：严禁误触闪烁。
	curSig.Set(sessState{sid: "s1-persisted", sv: sv1})
	tt.Frame()
	if reveal.Alpha() < 0.999 || math.Abs(float64(reveal.OffsetY())) > 0.01 {
		t.Fatalf("Draft 原地晋升不得触发显影闪烁：alpha=%.3f y=%.2f", reveal.Alpha(), reveal.OffsetY())
	}

	// 5. ReduceMotion 开启后切会话单帧瞬达稳态。
	redSig.Set(true)
	curSig.Set(sessState{sid: "s2", sv: sv2})
	tt.Frame()
	if reveal.Alpha() < 0.999 || math.Abs(float64(reveal.OffsetY())) > 0.01 {
		t.Fatalf("ReduceMotion 开启时应瞬达稳态：alpha=%.3f y=%.2f", reveal.Alpha(), reveal.OffsetY())
	}
}

func TestSetupTranscriptRevealEnterOnMount(t *testing.T) {
	sv := &state.SessionView{Id: "s1"}
	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	var reveal *motion.ContentReveal

	tt := ui.NewTester(func() {
		reveal = setupTranscriptReveal(cp, true, func() (string, *state.SessionView) {
			return "s1", sv
		}, nil, func() bool { return false })
		ui.Box().Style(s.Width(200), s.Height(200), reveal.Attr())
	}, 240, 240)
	tt.Frame()
	if reveal.Alpha() >= 0.9 || reveal.OffsetY() <= 0 {
		t.Fatalf("欢迎页切入历史会话挂载首帧应进入微升显影：alpha=%.3f y=%.2f", reveal.Alpha(), reveal.OffsetY())
	}
	for range 24 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if !reveal.Settled() || tt.Animating() {
		t.Fatalf("入场显影 384ms 后应彻底停钟：alpha=%.3f y=%.3f animating=%v", reveal.Alpha(), reveal.OffsetY(), tt.Animating())
	}
}
