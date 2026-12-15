// lightbox_chrome_backdrop_test.go 回归验证全屏看图器工具条/缩放条/页码胶囊空白区点击不穿透关闭看图器，
// 以及叠在模态弹窗暗幕之上的顶层 Toast 卡片点击正文空白区不穿透误关弹窗。
package overlays

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

const overlaysAccessActionPress uint8 = 1 << 0

func TestLightboxChromeBarsAndPagerClickDoesNotCloseBackdropCloses(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{DataDir: dir}
	a.Prefs.ReduceMotion = "on"
	mediaPath := saveGreenTestMedia(t, a, 640, 400)

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   state.AccentPresets[0].Color,
				Contrast: 0.5,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(255, 255, 255))).Children(func() {
			BuildGlobalOverlays(a, nil, 0)
		})
	}, 1000, 700)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()

	a.OpenImageLightbox([]state.LightboxImage{
		{Title: "first.png", Path: mediaPath},
		{Title: "second.png", Path: mediaPath},
		{Title: "third.png", Path: mediaPath},
	}, 0)
	tester.Frame()
	tester.Advance(100 * time.Millisecond)
	tester.Frame()

	m := locales.In("zh-Hans")
	copyRect, okCopy := tester.Find(m.LightboxCopyLabel())
	saveRect, okSave := tester.Find(m.LightboxSaveAsLabel())
	closeRect, okClose := tester.Find(m.LightboxCloseLabel())
	if !okCopy || !okSave || !okClose {
		t.Fatalf("找不到看图器顶栏工具条按钮：copy=%v save=%v close=%v all=%+v", okCopy, okSave, okClose, tester.AccessAll())
	}
	zoomOutRect, okOut := tester.Find(m.LightboxZoomOutLabel())
	zoomPctRect, okPct := tester.Find(m.LightboxZoomResetLabel())
	zoomInRect, okIn := tester.Find(m.LightboxZoomInLabel())
	if !okOut || !okPct || !okIn {
		t.Fatalf("找不到看图器左下角缩放条按钮：out=%v pct=%v in=%v", okOut, okPct, okIn)
	}
	pagerRect, okPager := tester.Find("1 / 3")
	if !okPager {
		t.Fatalf("找不到看图器底部页码胶囊 1 / 3，texts=%v", tester.Texts())
	}

	assertOpen := func(what string, pt ui.Point) {
		t.Helper()
		tester.ClickAt(pt)
		tester.Frame()
		if a.MainWindow().Lightbox.Active == nil {
			t.Fatalf("点击%s（%v）不应穿透关闭看图器", what, pt)
		}
	}

	// 1. 右上角工具条 lightbox-toolbar：按钮间 2px 间隙与右侧/顶部 4px 内边距。
	assertOpen("lightbox-toolbar 复制与另存为间隙", ui.Point{
		X: (copyRect.X + copyRect.W + saveRect.X) / 2,
		Y: copyRect.Y + copyRect.H/2,
	})
	assertOpen("lightbox-toolbar 右侧毛玻璃内边距", ui.Point{
		X: closeRect.X + closeRect.W + 2,
		Y: closeRect.Y + closeRect.H/2,
	})
	assertOpen("lightbox-toolbar 顶部毛玻璃内边距", ui.Point{
		X: saveRect.X + saveRect.W/2,
		Y: saveRect.Y - 2,
	})

	// 2. 左下角缩放条 lightbox-zoombar：按钮间间隙与左侧/右侧内边距。
	assertOpen("lightbox-zoombar 缩小与百分比间隙", ui.Point{
		X: (zoomOutRect.X + zoomOutRect.W + zoomPctRect.X) / 2,
		Y: zoomOutRect.Y + zoomOutRect.H/2,
	})
	assertOpen("lightbox-zoombar 百分比与放大间隙", ui.Point{
		X: (zoomPctRect.X + zoomPctRect.W + zoomInRect.X) / 2,
		Y: zoomInRect.Y + zoomInRect.H/2,
	})
	assertOpen("lightbox-zoombar 左侧毛玻璃内边距", ui.Point{
		X: zoomOutRect.X - 3,
		Y: zoomOutRect.Y + zoomOutRect.H/2,
	})

	// 3. 底部页码胶囊 lightbox-pager：页码正中与左右胶囊内边距（含动态切换深色主题后复核）。
	assertOpen("lightbox-pager 页码文字中心", ui.Point{
		X: pagerRect.X + pagerRect.W/2,
		Y: pagerRect.Y + pagerRect.H/2,
	})
	assertOpen("lightbox-pager 左侧胶囊内边距", ui.Point{
		X: pagerRect.X - 6,
		Y: pagerRect.Y + pagerRect.H/2,
	})
	darkSig.Set(true)
	tester.SetDark(true)
	tester.Frame()
	assertOpen("深色主题切换后 lightbox-pager 页码文字中心", ui.Point{
		X: pagerRect.X + pagerRect.W/2,
		Y: pagerRect.Y + pagerRect.H/2,
	})

	// 4. 点击暗幕空白区应正常关闭看图器。
	tester.ClickAt(ui.Point{X: 40, Y: 40})
	tester.Frame()
	if a.MainWindow().Lightbox.Active != nil {
		t.Fatal("点击看图器外部暗幕空白处应关闭看图器")
	}
	assertReactiveClean(t, tester)
}

func TestToastCardAboveModalDialogDoesNotPenetrateBackdrop(t *testing.T) {
	a := &state.App{Prefs: state.Preferences{ReduceMotion: "on"}}
	modalOpen := ui.NewSignal(true)
	darkSig := ui.NewSignal(false)
	modalClosed := 0
	var winCtx *ui.Context

	tester := ui.NewTester(func() {
		winCtx = ui.Current()
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   state.AccentPresets[0].Color,
				Contrast: 0.5,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
		ui.Show(modalOpen, func() {
			overlay.ModalDialog(overlay.ModalDialogSpec{
				DialogKey: "toast-shield-modal",
				Label:     func() string { return "下层模态弹窗" },
				Width:     320,
				OnClose: func() {
					modalClosed++
					modalOpen.Set(false)
				},
				Body: func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(120), s.Padding(16)).Children(func() {
						ui.Text("弹窗内容")
					})
				},
			})
		})
		BuildToastViewportAt(a, 24)
	}, 800, 600)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()

	winCtx.AddToast(ui.Toast{
		ID:          "modal-top-toast",
		Title:       "保存成功",
		Description: "点击这条提示文字不应穿透关闭下层模态弹窗",
		Type:        "success",
	})
	tester.Frame()
	tester.Frame()

	titleRect, okTitle := tester.Find("保存成功")
	if !okTitle {
		t.Fatalf("未找到顶部 Toast 标题，texts=%v", tester.Texts())
	}
	toastNodeFound := false
	for _, n := range tester.Access().Nodes {
		if n.Role == ui.RoleStatus && n.Label == "保存成功" {
			toastNodeFound = true
			if uint8(n.Actions)&overlaysAccessActionPress != 0 {
				t.Fatalf("Toast RoleStatus 不应暴露 ActionPress，actions=%b", n.Actions)
			}
		}
	}
	if !toastNodeFound {
		t.Fatalf("Access 树中未找到 Toast RoleStatus 节点，nodes=%+v", tester.AccessAll())
	}

	// 点击 Toast 标题文字区（含切深色主题后）：不得穿透到下层模态暗幕误关弹窗。
	tester.ClickAt(ui.Point{X: titleRect.X + titleRect.W/2, Y: titleRect.Y + titleRect.H/2})
	tester.Frame()
	if !modalOpen.Peek() || modalClosed != 0 {
		t.Fatalf("点击 Toast 卡片正文不应穿透关闭下层模态弹窗：open=%v closed=%d", modalOpen.Peek(), modalClosed)
	}
	darkSig.Set(true)
	tester.SetDark(true)
	tester.Frame()
	tester.ClickAt(ui.Point{X: titleRect.X + titleRect.W/2, Y: titleRect.Y + titleRect.H/2})
	tester.Frame()
	if !modalOpen.Peek() || modalClosed != 0 {
		t.Fatalf("切换深色主题后点击 Toast 卡片正文不应穿透关闭下层模态弹窗：open=%v closed=%d", modalOpen.Peek(), modalClosed)
	}

	// 点击暗幕空白处仍正常关闭模态弹窗。
	tester.Press(ui.Point{X: 16, Y: 16}, 0)
	tester.Release(ui.Point{X: 16, Y: 16})
	tester.Frame()
	if modalOpen.Peek() || modalClosed != 1 {
		t.Fatalf("点击暗幕空白处应关闭下层模态弹窗：open=%v closed=%d", modalOpen.Peek(), modalClosed)
	}
	assertReactiveClean(t, tester)
}
