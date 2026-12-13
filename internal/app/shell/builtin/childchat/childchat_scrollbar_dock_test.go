// childchat_scrollbar_dock_test.go 验证默认读写子会话的滚动条避让悬浮输入框，行内输入框与只读模式保持原布局。
package childchat

import (
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"plume/internal/app/state"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
	"testing"
	"time"
)

func TestChildPaneScrollbarAvoidsFloatingComposer(t *testing.T) {
	for _, mode := range []string{"floating", "above-slot", "readonly"} {
		t.Run(mode, func(t *testing.T) {
			a := newChildChatTestApp()
			const sid = "dock-child"
			a.Sessions = []session.Summary{{ID: sid, Title: "子会话滚动回归"}}
			sv := &state.SessionView{Id: sid}
			for i := range 20 {
				sv.Messages = append(sv.Messages, &state.ChatMessage{Id: i*2 + 1, Seq: i * 2, Mine: true, Text: fmt.Sprintf("第%d轮问题", i), Done: true}, &state.ChatMessage{Id: i*2 + 2, Seq: i*2 + 1, Text: "这是子会话用于验证滚动条的长消息。\n\n回复正文通过真实消息列表渲染。", Done: true})
			}
			a.Views[sid] = sv
			child := New(nil)
			pal := theme.Compute(false, s.RGB(59, 130, 246), 1)
			opts := Options{PaneID: "dock-child-pane", SessionID: sid, Width: 420, Height: 640, ReadOnly: mode == "readonly"}
			if mode == "above-slot" {
				opts.AboveComposerSlot = func() { ui.Text("输入框上方槽位") }
			}
			tt := ui.NewTester(func() {
				theme.With(pal, func() { ui.Current().Root().Style(s.Background(pal.Shell)); child.Build(a, opts) })
			}, 420, 640)
			defer tt.Close()
			tt.Frame()
			tt.Frame()
			tt.Advance(time.Second)
			cp := child.Lookup(opts.PaneID)
			vp := a.TranscriptViewportFor(cp, sv)
			r := vp.ListEl.Bounds()
			if mode != "floating" {
				if mode == "above-slot" && r.Y+r.H > cp.EnsureComposer().ComposerHandle.Bounds().Y {
					t.Fatal("行内输入框被消息列表覆盖")
				}
				return
			}
			x, y := r.X+r.W-5, r.Y+r.H-42
			tt.MoveTo(ui.Point{X: r.X + 30, Y: r.Y + 30})
			tt.Advance(2 * time.Second)
			tt.Frame()
			before := tt.Image().RGBAAt(int(x), int(y))
			tt.MoveTo(ui.Point{X: x, Y: y})
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
			after := tt.Image().RGBAAt(int(x), int(y))
			if before != after {
				t.Fatalf("子会话输入框右侧唤醒滚动条：%v→%v", before, after)
			}
		})
	}
}
