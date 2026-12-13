// chat_markdown_table_narrow_test.go 验证折行九列表格的实际布局溢出仍可横向拖拽与滚轮移动。
package markdown

import (
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	uimd "plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
	"strings"
	"testing"
	"time"
)

func TestMarkdownTableWrappedNineColumnsScrollsRealOverflow(t *testing.T) {
	for _, ncols := range []int{5, 9} {
		t.Run(fmt.Sprintf("columns-%d", ncols), func(t *testing.T) {
			heads, vals := make([]string, ncols), make([]string, ncols)
			for i := range heads {
				heads[i] = fmt.Sprintf("Column-%02d", i)
				vals[i] = fmt.Sprintf("Sample-%02d-Test", i)
			}
			md := "| " + strings.Join(heads, " | ") + " |\n| " + strings.Repeat("--- | ", ncols) + "\n| " + strings.Join(vals, " | ") + " |"
			sid := fmt.Sprintf("narrow-%d", ncols)
			app := &state.App{CurrentID: sid, Sessions: []session.Summary{{ID: sid}}, Views: map[string]*state.SessionView{sid: {Id: sid, Messages: []*state.ChatMessage{{Id: 401, Seq: 1, Text: md, Done: true}}}}}
			cp := app.EnsurePanes().Primary
			cp.SessionID = sid
			key := formatTableKey(cp.ID, sid, 401, 0)
			app.Composer.MdTableWrap = map[string]bool{key: true}
			pal := kit.PlumePalette(true, s.RGB(51, 156, 255), 0.5)
			var opts *uimd.Options
			var host ui.Element
			tt := ui.NewTester(func() {
				theme.With(pal, func() {
					ui.Current().Root().Style(s.Background(pal.Shell))
					opts = OptionsForPane(app, nil, cp, pal, "", 401, KindReply)
					width := float32(260)
					if ncols == 9 {
						width = 380
					}
					host = ui.Column().Style(s.Width(width), s.Padding(16))
					host.Children(func() { uimd.View(md, opts) })
				})
			}, 460, 460)
			defer tt.Close()
			tt.Frame()
			tt.Frame()
			rt := lookupTableRuntime(key, 401, opts)
			if maxX := ui.Untrack(rt.scroll.MaxX); maxX < 150 {
				t.Fatalf("窄窗九列折行应存在真实横向溢出：MaxX=%.1f", maxX)
			}
			rt.scroll.ScrollTo(0, 0)
			tt.Frame()
			rect := tableWrapRectFromHost(host.Bounds())
			tt.MoveTo(ui.Point{X: rect.X + 40, Y: rect.Y + rect.H - 4})
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			start := ui.Point{X: rect.X + 36, Y: rect.Y + rect.H - 4}
			end := ui.Point{X: start.X + 110, Y: start.Y}
			before, _ := tt.Find(vals[0])
			tt.Press(start, 0)
			tt.MoveTo(end)
			tt.Release(end)
			tt.Frame()
			after, _ := tt.Find(vals[0])
			if x := ui.Untrack(rt.scroll.X); x < 30 || after.X >= before.X-20 {
				t.Fatalf("折行真实溢出拖拽应移动内容：X=%.1f before=%+v after=%+v", x, before, after)
			}
			tt.Scroll(ui.Point{X: rect.X + 40, Y: rect.Y + 30}, 200, 0)
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
			last, ok := tt.Find(vals[ncols-1])
			if !ok || last.X+last.W > rect.X+rect.W+2 {
				t.Fatalf("横滚后末列应完整可见：last=%+v viewport=%+v", last, rect)
			}
			assertCleanReactive(t, tt)
		})
	}
}
