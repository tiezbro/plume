// winbuttons_update_test.go 验证 Windows 自绘标题栏三键在顶栏存在更新胶囊时严格零重叠，
// 且当软件更新主模态弹窗（Upd.DialogOpen）打开时正确进入压暗态并阻断误触导航。
package bridge

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func dumpWinTitlebarShot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("PLUME_DUMP_HEADER_UPDATE_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir shot dir: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("create shot file: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("encode shot png: %v", err)
	}
}

func TestWindowsCaptionButtonsUpdateDialogDimmingAndPillAvoidance(t *testing.T) {
	a := &state.App{}
	a.HostRuntime.Upd = state.UpdateState{
		Status:  state.UpdateAvailable,
		Version: "0.3.1",
	}
	v := newView(a, nil)
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Row().Style(
			s.Width(s.Fill), s.Height(kit.MainToolbarHeight), s.Align(s.Center), s.Justify(s.End),
			s.Background(p.Shell), s.BorderWidth(1), s.BorderColor(p.LineSoft),
		).Children(func() {
			// 模拟与 Windows 顶栏流式行内胶囊等宽等高带下载图标的更新提示胶囊（rightMargin=8），
			// 当全局模态弹窗打开时由模态暗幕同步压暗。
			ui.Row().Key("win-header-pill-sim").Style(
				s.Height(24), s.Padding(0, 9), s.Gap(5), s.Radius(999), s.Margin(0, 8, 0, 0),
				s.Align(s.Center), s.Background(p.Accent.Alpha(0.10)), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(0.30)),
				s.TextColor(p.Accent.MixOklab(p.Ink, 0.46)),
				s.Opacity(func() float32 {
					a.Signals.Watch(kit.DomainOverlays)
					if v.hasModalBackdropOpen() {
						return 0.45
					}
					return 1
				}),
			).Children(func() {
				ui.Icon(icons.ArrowDownToLine).Style(s.Width(12), s.Height(12), s.NoShrink(true))
				ui.Text("更新 v0.3.1").Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true))
			})
			v.buildWindowsCaptionButtonsContentLive(kit.MainToolbarHeight, "win", func() bool {
				a.Signals.Watch(kit.DomainOverlays)
				return v.hasModalBackdropOpen()
			}, func() {}, func() {}, func() {})
		})
	}, 720, 120)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	pillRect, okPill := tt.Find("更新 v0.3.1")
	if !okPill {
		t.Fatalf("未渲染模拟更新胶囊，texts=%q", tt.Texts())
	}
	minBtn, okMin := tt.AccessByRole(ui.RoleButton, locales.In("zh-Hans").WindowMinimizeLabel())
	if !okMin {
		t.Fatal("未渲染 Windows 最小化自绘按钮")
	}
	if pillRect.X+pillRect.W > minBtn.Bounds.X-4 {
		t.Fatalf("Windows 顶栏更新胶囊与最小化按钮间距不足或重叠：pill=%+v minBtn=%+v", pillRect, minBtn.Bounds)
	}
	if v.hasModalBackdropOpen() || v.hasBlockingNavModal(true, true) {
		t.Fatal("未打开更新主弹窗时，Windows 标题栏三键不应处于压暗或阻塞态")
	}
	dumpWinTitlebarShot(t, tt, "h07_windows_titlebar_normal_light")

	// 打开软件更新主模态弹窗：三键同步压暗，阻塞后台导航。
	a.HostRuntime.Upd.DialogOpen = true
	a.Signals.Notify(kit.DomainOverlays)
	tt.Frame()
	if !v.hasModalBackdropOpen() || !v.hasBlockingNavModal(true, true) {
		t.Fatal("打开更新主模态弹窗时 hasModalBackdropOpen 与 hasBlockingNavModal 必须为 true")
	}
	dumpWinTitlebarShot(t, tt, "h08_windows_titlebar_dimmed_light")
}
