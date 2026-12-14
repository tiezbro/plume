// panel_maximize_identity_test.go 验证放大、还原的面板与顶栏句柄稳定及正文定宽裁剪。
package frame

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// TestPanelMaximizeKeepsShellAndHeader 通过原面板构建入口核查放大与还原边界的句柄稳定性。
func TestPanelMaximizeKeepsShellAndHeader(t *testing.T) {
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "audit-maximize",
		Prefs:     state.Preferences{PanelWidth: 460},
		Sessions:  []session.Summary{{ID: "audit-maximize", Title: "合成放大核验"}},
	}
	h := &Host{PopoutPanelTab: func(int) {}}
	ctrl := NewController(a, h)
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true})

	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	sig := ui.NewSignal(pal)
	maxP := ui.NewSignal(float32(0))
	width := ui.NewSignal(float32(460))
	tester := ui.NewTester(func() {
		theme.Bind(sig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(36)).Children(func() {
				ui.Box().Style(s.Grow(1))
				BuildPanelTopRowLive(a, h, PanelTopRowLiveLayout{PanelW: width.Get, PanelProgress: func() float32 { return 1 }, MaxProgress: maxP.Get, LeftPad: func() float32 { return 10 }, RightPad: func() float32 { return 42 }})
			})
			ui.Row().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
				ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
				BuildPanelLive(a, h, PanelLiveLayout{InnerPanelW: width.Get, PanelProgress: func() float32 { return 1 }, MaxProgress: maxP.Get, InCardHeader: false, ToggleRightPad: func() float32 { return 42 }})
			})
		})
	}, 1280, 760)
	defer tester.Close()
	defer assertP6ReactiveClean(t, tester)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()
	shell0, add0 := ctrl.PanelHandle(), ctrl.AddBtnHandle()
	if !shell0.Valid() || !add0.Valid() {
		t.Fatal("初始句柄无效")
	}
	SetPanelMaximized(a, h, true)
	for i := 1; i <= 20; i++ {
		maxP.Set(float32(i) / 20)
		width.Set(460 + (1280-460)*float32(i)/20)
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		if ctrl.PanelHandle() != shell0 || ctrl.AddBtnHandle() != add0 {
			t.Errorf("放大进度 %.2f 重建 panel-shell=%v 顶栏加号=%v，旧句柄 valid=%v/%v", float32(i)/20, ctrl.PanelHandle() != shell0, ctrl.AddBtnHandle() != add0, shell0.Valid(), add0.Valid())
		}
	}
	shell1, add1 := ctrl.PanelHandle(), ctrl.AddBtnHandle()
	SetPanelMaximized(a, h, false)
	tester.Frame()
	if ctrl.PanelHandle() != shell1 || ctrl.AddBtnHandle() != add1 {
		t.Errorf("还原首帧重建 panel-shell=%v 顶栏加号=%v，旧句柄 valid=%v/%v", ctrl.PanelHandle() != shell1, ctrl.AddBtnHandle() != add1, shell1.Valid(), add1.Valid())
	}
}

// TestPanelMaximizeFreezesMarkdownWidth 使用真实 Markdown 预览内容核查动画插值宽度是否逐步重排。
func TestPanelMaximizeFreezesMarkdownWidth(t *testing.T) {
	paragraph := strings.Repeat("面板过渡期间的长段落用于观察折行高度。", 20)
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "audit-reflow.md")
	if err := os.WriteFile(mdPath, []byte(paragraph), 0o600); err != nil {
		t.Fatal(err)
	}

	uiQueue := make(chan func(), 64)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dir,
		Dispatch: func(fn func()) { uiQueue <- fn },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	a := &state.App{
		RT:        rt,
		DataDir:   dir,
		CurrentID: "audit-reflow",
		Prefs:     state.Preferences{PanelWidth: 460},
		Sessions:  []session.Summary{{ID: "audit-reflow", Title: "合成折行"}},
	}
	h := &Host{
		Preview: &preview.Host{
			ReplyMarkdownTheme: func(theme.Palette) *markdown.Theme { return markdown.DefaultTheme(ui.Current().Theme()) },
		},
		PopoutPanelTab: func(int) {},
	}
	_ = NewController(a, h)
	preview.OpenFilePreview(a, h.Preview, mdPath)

	sig := ui.NewSignal(kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5))
	maxP := ui.NewSignal(float32(0))
	width := ui.NewMemo(func() float32 { return 460 + 800*maxP.Get() })
	tester := ui.NewTester(func() {
		theme.Bind(sig)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			BuildPanelLive(a, h, PanelLiveLayout{InnerPanelW: width.Get, PanelProgress: func() float32 { return 1 }, MaxProgress: maxP.Get})
		})
	}, 1280, 760)
	defer tester.Close()
	defer assertP6ReactiveClean(t, tester)
	tester.SetLocale("zh-Hans")

	deadline := time.After(5 * time.Second)
	var initial ui.Rect
	for {
		for {
			select {
			case fn := <-uiQueue:
				fn()
			default:
				goto drained
			}
		}
	drained:
		tester.Frame()
		if r, ok := tester.Find(paragraph); ok {
			initial = r
			break
		}
		select {
		case fn := <-uiQueue:
			fn()
		case <-deadline:
			t.Fatalf("等待 Markdown 段落渲染超时，texts=%q", tester.Texts())
		}
	}

	for i := 1; i < 10; i++ {
		SetPanelMaximized(a, h, i > 0)
		maxP.Set(float32(i) / 10)
		tester.Advance(32 * time.Millisecond)
		tester.Frame()
		r, ok := tester.Find(paragraph)
		if !ok || r.H != initial.H || r.W != initial.W {
			t.Errorf("动画中段重排：p=%.1f initial=%+v current=%+v", float32(i)/10, initial, r)
		}
	}
}
