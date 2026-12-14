// pluginui_p8_test.go 验证 P8 MyGo 1.0 化：隔离 HTML 视图零重建响应式主题同步、面板关闭守卫弹窗零 p.Reduced 与零信号异常。
package pluginui

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestPluginUIP8ReactiveThemeSyncAndCloseOverlayCleanSignals(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	t.Cleanup(mgr.Close)
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{Manager: mgr})

	darkSig := ui.NewSignal(false)
	builds := 0
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   s.Hex("#339cff"),
				Contrast: 0.6,
				Reduced:  true,
			}
		})
		theme.Bind(res)
		builds++
		ui.Column().Key("p8-pluginui-root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildHTMLSurface(SurfaceDescriptor{
				PluginID:  "com.demo.p8",
				SurfaceID: "ext:com.demo.p8:page",
				Slot:      uischema.SlotPage,
				Title:     "Demo Surface",
			}, 0, 260)
			adapter.BuildPanelTabOverlay(locales.In("zh-Hans"))
		})
	}, 640, 400)
	tester.Frame()

	if !strings.Contains(mgr.ResolveThemeCSS("com.demo.p8", "ext:com.demo.p8:page"), "color-scheme: light;") {
		t.Fatalf("expected initial light CSS theme, got:\n%s", mgr.ResolveThemeCSS("com.demo.p8", "ext:com.demo.p8:page"))
	}

	// 打开面板关闭守卫确认弹窗并切换明暗主题，验证零重建、CSS 变量实时同步与弹窗像素响应。
	confirmed := false
	adapter.closePrompt.Store(&panelClosePrompt{
		pluginID: "com.demo.p8", surfaceID: "ext:com.demo.p8:panel:1", tabID: 1, kind: "ext:com.demo.p8:panel",
		title: "未保存修改", message: "确认关闭此插件面板？",
		confirmClose: func() { confirmed = true },
	})
	adapter.promptNotif.Notify()
	tester.Frame()

	confirmText := locales.In("zh-Hans").BrowserCloseTab()
	if !tester.HasText("未保存修改") || !tester.HasText(confirmText) {
		t.Fatalf("expected panel close confirm dialog texts, got %q", tester.Texts())
	}

	darkSig.Set(true)
	tester.SetDark(true)
	tester.Frame()

	if builds != 1 {
		t.Fatalf("theme switch must not rebuild ExternalUIAdapter root, got builds=%d", builds)
	}
	if !strings.Contains(mgr.ResolveThemeCSS("com.demo.p8", "ext:com.demo.p8:page"), "color-scheme: dark;") {
		t.Fatalf("expected reactive dark CSS theme sync, got:\n%s", mgr.ResolveThemeCSS("com.demo.p8", "ext:com.demo.p8:page"))
	}

	if err := tester.Click(confirmText); err != nil {
		t.Fatalf("click confirm close failed: %v", err)
	}
	tester.Frame()
	if !confirmed || adapter.closePrompt.Load() != nil {
		t.Fatalf("expected close confirmation to run and clear prompt: confirmed=%v", confirmed)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", se)
	}
}
