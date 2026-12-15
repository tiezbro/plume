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
	profSig := ui.NewSignal(motion.Resolve(motion.Preset(motion.PresetClear), false))
	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	var reveal *motion.ContentReveal

	tt := ui.NewTester(func() {
		motion.Bind(profSig)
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

	// 2. 默认「清透」方案向下切 s1 -> s2：零位移、高起手透明度（0.84）并在 192ms 内单调收敛至 1.0 停钟。
	curSig.Set(sessState{sid: "s2", sv: sv2})
	tt.Frame()
	if gotA := cp.TranscriptRevealAlpha(); gotA < 0.80 || gotA > 0.95 {
		t.Fatalf("清透默认下切首帧透明度应落入 [0.80, 0.95]，实际=%.3f", gotA)
	}
	if gotY := reveal.OffsetY(); gotY != 0 {
		t.Fatalf("清透默认下切 OffsetY 必须恒为 0，实际=%.2f", gotY)
	}
	for range 12 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if !reveal.Settled() || tt.Animating() {
		t.Fatalf("清透下切收敛后应停钟：alpha=%.3f y=%.3f animating=%v", reveal.Alpha(), reveal.OffsetY(), tt.Animating())
	}

	// 3. 切至「轻息」方案验证方向感知（±2 DIP）与单调无过冲。
	profSig.Set(motion.Resolve(motion.Preset(motion.PresetBreathe), false))
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	curSig.Set(sessState{sid: "s1", sv: sv1})
	tt.Frame()
	if gotY := reveal.OffsetY(); gotY >= 0 {
		t.Fatalf("轻息上切首帧 OffsetY 应为负（从上方轻落），实际=%.2f", gotY)
	}
	for range 16 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		if reveal.OffsetY() > 0.05 {
			t.Fatalf("轻息上切不应穿正：y=%.3f", reveal.OffsetY())
		}
	}
	tt.Advance(120 * time.Millisecond)
	curSig.Set(sessState{sid: "s2", sv: sv2})
	tt.Frame()
	if gotY := reveal.OffsetY(); gotY <= 0 {
		t.Fatalf("轻息下切首帧 OffsetY 应为正（从下方轻升），实际=%.2f", gotY)
	}
	for range 16 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		if reveal.OffsetY() < -0.05 {
			t.Fatalf("轻息下切不应穿负：y=%.3f", reveal.OffsetY())
		}
	}

	// 4. Draft -> Persisted 原地晋升（同 sv 指针仅 sid 改变）：严禁误触闪烁。
	curSig.Set(sessState{sid: "s2-persisted", sv: sv2})
	tt.Frame()
	if reveal.Alpha() < 0.999 || math.Abs(float64(reveal.OffsetY())) > 0.01 {
		t.Fatalf("Draft 原地晋升不得触发显影闪烁：alpha=%.3f y=%.2f", reveal.Alpha(), reveal.OffsetY())
	}

	// 5. ReduceMotion 开启后切会话单帧瞬达稳态。
	redSig.Set(true)
	curSig.Set(sessState{sid: "s1", sv: sv1})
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
	if reveal.Alpha() >= 0.96 || reveal.OffsetY() != 0 {
		t.Fatalf("默认清透方案挂载首帧应呈高起手零位移淡入：alpha=%.3f y=%.2f", reveal.Alpha(), reveal.OffsetY())
	}
	for range 14 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if !reveal.Settled() || tt.Animating() {
		t.Fatalf("入场显影后应彻底停钟：alpha=%.3f y=%.3f animating=%v", reveal.Alpha(), reveal.OffsetY(), tt.Animating())
	}
}
