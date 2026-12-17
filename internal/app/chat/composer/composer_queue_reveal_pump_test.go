package composer

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestComposerQueueStripKeepsWaitingStatusDuringRevealPump(t *testing.T) {
	sv := &state.SessionView{
		Id:         "s-reveal-pump-strip",
		Cancel:     nil,
		RevealPump: state.RevealPumpState{Pending: true},
		Queue: []session.QueueItem{
			{ID: "q-1", Text: "播完再发"},
		},
	}
	a := &state.App{
		CurrentID: "s-reveal-pump-strip",
		Prefs:     state.DefaultPreferences(),
		Models:    []state.ComposerModel{{Id: "m1", Name: "Claude", Provider: "Anthropic", ContextTokens: 200000}},
		Views:     map[string]*state.SessionView{"s-reveal-pump-strip": sv},
	}
	v := newView(a, &Host{})
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s-reveal-pump-strip"
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	p.Reduced = true

	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Column().Style(s.Width(720), s.Background(p.Shell)).Children(func() {
			v.buildComposerFor(false, cp)
		})
	}, 760, 360)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Advance(50 * time.Millisecond)
	tt.Frame()

	m := locales.In("zh-Hans")
	if !tt.HasText(m.ChatQueueWaitingStatus()) {
		t.Fatalf("播尾交接等待期间排队条应保持等待文案，避免闪现已停止文案：texts=%q", tt.Texts())
	}
	if tt.HasText(m.ChatQueuePausedStatus()) {
		t.Fatalf("播尾交接等待期间排队条严禁显示已停止文案：texts=%q", tt.Texts())
	}

	sv.RevealPump.Pending = false
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer)
	tt.Frame()
	if !tt.HasText(m.ChatQueuePausedStatus()) {
		t.Fatalf("取消播尾等待且空闲后应切回已停止文案：texts=%q", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Fatalf("static effects: %v", st)
	}
}
