// t1_delivery_diff_theme_test.go 验证 #011 T1 文件交付卡紧凑 Diff 悬停弹层在明暗换肤时原地刷新已挂载 DiffState。
package cards

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func t1DiffAvgLuma(img *image.RGBA, r ui.Rect) float64 {
	if img == nil || r.W <= 0 || r.H <= 0 {
		return -1
	}
	b := img.Bounds()
	x0 := max(b.Min.X, int(r.X))
	y0 := max(b.Min.Y, int(r.Y))
	x1 := min(b.Max.X, int(r.X+r.W))
	y1 := min(b.Max.Y, int(r.Y+r.H))
	if x0 >= x1 || y0 >= y1 {
		return -1
	}
	var sum float64
	var count int
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			sum += 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
			count++
		}
	}
	if count == 0 {
		return -1
	}
	return sum / float64(count)
}

func TestT1DeliveryPopoverRefreshesMountedDiffOnThemeFlip(t *testing.T) {
	dataDir := t.TempDir()
	ws := t.TempDir()
	mgr := filechanges.NewManager(dataDir)

	abs := filepath.Join(ws, "README.md")
	before := "# Title\nold line 1\nold line 2\n"
	after := "# Title\nnew line 1\nnew line 2\n"
	if err := os.WriteFile(abs, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	rel, bPtr, bStat, warn, err := mgr.CaptureBeforeToolWrite(abs, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(after), 0o644); err != nil {
		rel()
		t.Fatal(err)
	}
	ref := mgr.RecordAfterToolWrite("sess-diff-theme", ws, abs, bPtr, bStat, after, warn)
	rel()

	view := &state.SessionView{
		Id: "sess-diff-theme",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "edit readme", Done: true},
			{Id: 2, Seq: 1, Done: true, ToolCalls: []*state.ToolCallEntry{{Id: "tc-1", Name: "write", Done: true, Changes: ref}}},
		},
	}
	a := &state.App{
		DataDir:   dataDir,
		CurrentID: "sess-diff-theme",
		Views:     map[string]*state.SessionView{"sess-diff-theme": view},
		RT:        &state.Runtime{},
	}
	a.Prefs.ReduceMotion = "on"
	a.AgentRuntime.Workflow.FileChanges = mgr
	a.AgentRuntime.Workflow.EnsureInit()
	a.Sessions = []session.Summary{{ID: "sess-diff-theme", CWD: ws}}

	darkSig := ui.NewSignal(false)
	host := &Host{
		PlumeEditorTheme: func(p theme.Palette, bg s.Color) *editor.Theme {
			return &editor.Theme{
				Background: bg,
				Text:       p.Ink,
				LineNumber: p.InkFaint,
				Added:      p.Ok,
				Deleted:    p.Danger,
				Modified:   p.Accent,
			}
		},
	}
	turnMsgs := view.Messages[1:]

	tt := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:    darkSig.Get(),
				Accent:  theme.AccentBlue,
				Reduced: true,
			}
		})
		theme.Bind(palRes)
		ui.Column().Style(
			s.Width(s.Fill), s.Height(s.Fill),
			s.Background(theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.Shell })),
			s.Padding(240, 28, 24, 28),
		).Children(func() {
			BuildDeliveryCard(a, host, view, "delivery-t1-theme", turnMsgs)
		})
	}, 720, 480)
	defer tt.Close()
	tt.Frame()

	// 交付卡默认收起，先点击顶栏展开后再悬停文件行。
	if err := tt.Click(locales.In("").DeliveryCardTitle(1)); err != nil {
		t.Fatalf("展开交付卡失败：%v", err)
	}
	tt.Frame()

	rowRect, ok := tt.Find("README.md")
	if !ok {
		t.Fatalf("找不到文件行 README.md，texts=%q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: rowRect.X + rowRect.W/2, Y: rowRect.Y + rowRect.H/2})
	tt.Frame()
	tt.Advance(750 * time.Millisecond)
	tt.Frame()

	entry := a.AgentRuntime.Workflow.Delivery.Entry(view.UiKey() + ":delivery-t1-theme")
	if entry == nil || entry.PreviewPath == "" || entry.PreviewDiff == nil {
		t.Fatalf("悬停 750ms 后应打开交付卡 Diff 弹层，entry=%+v", entry)
	}
	// 采样位于文件行上方、属于 Diff 弹层主体区域的像素亮度。
	diffSampleRect := ui.Rect{X: rowRect.X + 20, Y: max(float32(20), rowRect.Y-110), W: 280, H: 60}
	lightLuma := t1DiffAvgLuma(tt.Image(), diffSampleRect)
	if lightLuma < 180 {
		t.Fatalf("浅色下 Diff 弹层主体应偏亮，lightLuma=%.1f sampleRect=%+v", lightLuma, diffSampleRect)
	}

	// 保持弹层打开状态，原地切换至深色主题。
	darkSig.Set(true)
	a.Signals.Notify(kit.DomainTheme)
	tt.Frame()
	tt.Frame()

	darkLuma := t1DiffAvgLuma(tt.Image(), diffSampleRect)
	if darkLuma > 90 {
		t.Fatalf("交付卡已挂载 Diff 弹层在切深色主题后未刷新渲染像素：lightLuma=%.1f darkLuma=%.1f", lightLuma, darkLuma)
	}
	if entry.PreviewDiff.Theme == nil || entry.PreviewDiff.Theme.Background.R > 80 {
		t.Fatalf("entry.PreviewDiff.Theme 未同步更新为深色背景：got=%+v", entry.PreviewDiff.Theme)
	}
}
