// transcript_scrollbar_dock_test.go 验证全高会话画布的滚动条避开悬浮输入框并跟随多行输入高度。
package shell

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/core/llm"
	"testing"
	"time"
)

func TestTranscriptScrollbarDoesNotWakeBelowComposer(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Resize(1120, 760)
	msgs := make([]llm.Message, 0, 30)
	for i := range 15 {
		msgs = append(msgs, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: fmt.Sprintf("测试第 %d 轮", i)}}, Timestamp: time.Now().UnixMilli()}, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "这是滚动条边界回归所需的合成正文。\n\n此内容可在真实应用滚动列表中渲染。"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli()})
	}
	sess := seedTestSession(t, h, "滚动条底栏避让", msgs)
	h.app.sessions.OpenSession(sess.ID)
	h.applyUntil("加载会话", func() bool { return !h.app.CurrentView().Loading })
	h.settle()
	for _, draft := range []string{"", "第一行\n第二行\n第三行\n第四行\n第五行\n第六行"} {
		cp := h.app.ActivePane()
		cp.EnsureComposer().Input = draft
		h.app.Signals.Notify()
		h.settle()
		vp := h.app.TranscriptViewportFor(cp, h.app.CurrentView())
		if vp.ListEl == nil {
			t.Fatal("缺少真实 transcript 列表")
		}
		r := vp.ListEl.Bounds()
		dock := cp.EnsureComposer().ComposerHandle.Bounds()
		h.tester.MoveTo(ui.Point{X: r.X + 40, Y: r.Y + 40})
		h.tester.Advance(2 * time.Second)
		h.tester.Frame()
		x := r.X + r.W - 5
		y := r.Y + r.H - 42
		before := h.tester.Image().RGBAAt(int(x), int(y))
		h.tester.MoveTo(ui.Point{X: x, Y: y})
		h.tester.Advance(300 * time.Millisecond)
		h.tester.Frame()
		after := h.tester.Image().RGBAAt(int(x), int(y))
		if before != after {
			t.Errorf("输入框右侧唤醒了滚动条：draft=%q dock=%+v list=%+v pixel=%v→%v", draft, dock, r, before, after)
		}
	}
}
