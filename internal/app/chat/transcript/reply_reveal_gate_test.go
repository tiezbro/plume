// reply_reveal_gate_test.go 验证真实转录挂载下前台流式回复的 LiveMounts、快收尾播完回调与卸载释放闭环。
package transcript

import (
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

func TestTranscriptReplyRevealGateFastTailWaiterAndUnmountRelease(t *testing.T) {
	a := newWiringTestApp()
	cfg := markdown.DefaultStreamTextConfig()
	a.Prefs.SetStreamText(cfg)
	a.Prefs.ReduceMotion = "off"

	now := time.Date(2026, 12, 17, 23, 20, 0, 0, time.Local)
	longText := strings.Repeat("澳门气象局四日预报与实况读数对比说明，多云有微风。", 18)
	user := &state.ChatMessage{Id: 1, Seq: 0, Mine: true, Done: true, Text: "12 月 13 号呢", CreatedAt: now}
	reply := &state.ChatMessage{Id: 2, Seq: 1, Mine: false, Done: false, ModelID: "deepseek-v4.1-flash", CreatedAt: now, StartedAt: now}
	sv := &state.SessionView{Id: "sess-reveal-gate", Messages: []*state.ChatMessage{user, reply}, Cancel: func() {}}
	a.CurrentID = sv.Id
	a.Views = map[string]*state.SessionView{sv.Id: sv}

	p := theme.Compute(false, s.RGB(59, 130, 246), 0)
	tt := ui.NewTester(func() {
		c := ui.Current()
		theme.With(p, func() {
			c.Root().Style(s.Background(p.Shell))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				BuildTranscript(a, &Host{}, sv)
			})
		})
	}, 720, 420)
	defer tt.Close()
	tt.SetLocale("zh-Hans")

	tt.Frame()
	// 模拟高速模型瞬间写入大段文本并结束流，同时交接门控开启快收尾等待播完。
	reply.Text = longText
	reply.SyncStream(true)
	a.Signals.Notify(kit.DomainChat)
	tt.Advance(32 * time.Millisecond)
	tt.Frame()

	if reply.RevealGate.LiveMounts != 1 {
		t.Fatalf("流式回复挂载后 LiveMounts 应为 1，got=%d", reply.RevealGate.LiveMounts)
	}
	if !reply.NeedsRevealHandoff(false) {
		t.Fatalf("高速回复尚有大量未播字数时应要求交接等待：settled=%v pace=%v revealed=%d/%d", reply.RevealGate.Settled, reply.Pace != nil, reply.RevealedPrefix, len(reply.Text))
	}

	settledAt := time.Duration(-1)
	elapsed := time.Duration(0)
	reply.Done = true
	reply.FinishedAt = now.Add(time.Second)
	reply.ArmFastTailReveal()
	reply.SyncStream(true)
	reply.AddRevealWaiter(func() {
		settledAt = elapsed
	})
	sv.Cancel = nil
	a.Signals.Notify(kit.DomainChat)

	// 前 160ms 内仍在快收尾扫字，回调不得提前触发。
	for range 5 {
		tt.Advance(32 * time.Millisecond)
		elapsed += 32 * time.Millisecond
		tt.Frame()
	}
	if settledAt >= 0 {
		t.Fatalf("回复尚未播完前交接回调不应提前触发：settledAt=%v revealed=%d/%d", settledAt, reply.RevealedPrefix, len(reply.Text))
	}

	// 推进到 1.2s 内（快收尾 ~420ms + 淡入 ~400ms）：应顺利触发播完回调，且远早于常规 3.5s 长尾。
	for elapsed < 1200*time.Millisecond && settledAt < 0 {
		tt.Advance(32 * time.Millisecond)
		elapsed += 32 * time.Millisecond
		tt.Frame()
	}
	if settledAt < 0 {
		t.Fatalf("快收尾应在 1.2s 内完成显影并触发交接回调：revealed=%d/%d pace=%v settled=%v", reply.RevealedPrefix, len(reply.Text), reply.Pace != nil, reply.RevealGate.Settled)
	}
	if reply.NeedsRevealHandoff(false) {
		t.Fatal("播完后 NeedsRevealHandoff 应返回 false")
	}
	assertTranscriptCleanReactive(t, tt)
}

func TestTranscriptReplyRevealGateReleasesWaiterOnUnmount(t *testing.T) {
	a := newWiringTestApp()
	a.Prefs.ReduceMotion = "off"

	now := time.Date(2026, 12, 17, 23, 21, 0, 0, time.Local)
	longText := strings.Repeat("切走会话时的未播完文本内容，", 24)
	user := &state.ChatMessage{Id: 1, Seq: 0, Mine: true, Done: true, Text: "问", CreatedAt: now}
	reply := &state.ChatMessage{Id: 2, Seq: 1, Mine: false, Done: false, Text: longText, ModelID: "deepseek-v4.1-flash", CreatedAt: now, StartedAt: now}
	sv := &state.SessionView{Id: "sess-reveal-unmount", Messages: []*state.ChatMessage{user, reply}, Cancel: func() {}}
	a.CurrentID = sv.Id
	a.Views = map[string]*state.SessionView{sv.Id: sv}

	mountedSig := ui.NewSignal(true)
	p := theme.Compute(false, s.RGB(59, 130, 246), 0)
	tt := ui.NewTester(func() {
		c := ui.Current()
		theme.With(p, func() {
			c.Root().Style(s.Background(p.Shell))
			ui.Show(mountedSig.Get, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					BuildTranscript(a, &Host{}, sv)
				})
			})
		})
	}, 720, 420)
	defer tt.Close()

	tt.Frame()
	if reply.RevealGate.LiveMounts != 1 {
		t.Fatalf("挂载后 LiveMounts 应为 1，got=%d", reply.RevealGate.LiveMounts)
	}
	woke := false
	reply.AddRevealWaiter(func() { woke = true })
	if woke {
		t.Fatal("挂载播尾期间不应立即唤醒")
	}

	// 模拟用户切换会话导致转录树卸载：LiveMounts 归零并立即释放等待者，避免后台队列卡死。
	mountedSig.Set(false)
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if reply.RevealGate.LiveMounts != 0 {
		t.Fatalf("卸载后 LiveMounts 应归零，got=%d", reply.RevealGate.LiveMounts)
	}
	if !woke {
		t.Fatal("卸载后必须立即唤醒挂起的交接等待者")
	}
	assertTranscriptCleanReactive(t, tt)
}
