// escape_railpage_test.go 验证 L4-09：激活独立页报告页内弹窗打开时，宿主 Escape 不退出独立页。
package shell

import (
	"context"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
)

type stubRailPageOverlayPlugin struct {
	overlayOpen bool
}

func (p *stubRailPageOverlayPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-rail-overlay",
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *stubRailPageOverlayPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubRailPageOverlayPlugin) Deactivate(context.Context) error        { return nil }
func (p *stubRailPageOverlayPlugin) RailPages(locales.Messages) []stateplugins.RailPageSpec {
	return []stateplugins.RailPageSpec{{ID: "test-rail-page", Title: "测试独立页"}}
}
func (p *stubRailPageOverlayPlugin) BuildRailPage(_ locales.Messages, _ string, _, _ float32) {
	ui.Box().Key("test-rail-page-body").Style(s.Width(s.Fill), s.Height(s.Fill))
}
func (p *stubRailPageOverlayPlugin) HasRailPageOverlay() bool { return p.overlayOpen }

// TestEscapeProtectedByRailPageOverlayContributor 验证独立页存在页内浮层/弹窗时 Escape 被保护不直接退出独立页，
// 浮层关闭后再按 Escape 正常返回主聊天视图。
func TestEscapeProtectedByRailPageOverlayContributor(t *testing.T) {
	h := newHarness(t)
	reg := stateplugins.NewRegistry()
	stub := &stubRailPageOverlayPlugin{overlayOpen: true}
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })
	h.app.RT.Ext.Plugins = reg
	h.app.OpenPluginRailPage("test-rail-page")
	h.app.Signals.Notify()
	h.settle()

	if !h.app.hasAnyOverlayOpen() {
		t.Fatal("当 RailPageOverlayContributor.HasRailPageOverlay() 为 true 时，hasAnyOverlayOpen 应返回 true")
	}

	// 页内弹窗打开期间按 Escape，必须保留在独立页中。
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "test-rail-page" {
		t.Fatalf("页内弹窗打开期间按 Escape 不得退出独立页，got=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	// 页内弹窗关闭后再按 Escape，应正常退出独立页。
	stub.overlayOpen = false
	h.app.Signals.Notify()
	h.settle()
	if h.app.hasAnyOverlayOpen() {
		t.Fatal("页内弹窗关闭后 hasAnyOverlayOpen 应返回 false")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("页内弹窗关闭后按 Escape 应退出独立页，got=%q", h.app.MainWindow().ActivePluginRailPage)
	}
}
