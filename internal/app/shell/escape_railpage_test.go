// escape_railpage_test.go 验证激活纯契约插件独立页且存在主窗浮层时，宿主 Escape 不直接退出独立页。
package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
)

// TestEscapeProtectedByOverlayOnContractRailPage 验证独立页存在主窗浮层时 Escape 被保护不直接退出独立页，
// 浮层关闭后再按 Escape 正常返回主聊天视图。
func TestEscapeProtectedByOverlayOnContractRailPage(t *testing.T) {
	h := newHarness(t)
	pageKey := "ext:plume.test-rail-overlay:home"
	h.app.extUI = pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Surfaces: h.app.PluginSurfaces,
		CatalogFn: func() []pluginui.ExternalSlotEntry {
			return []pluginui.ExternalSlotEntry{{
				PluginID:    "plume.test-rail-overlay",
				DisplayName: "测试独立页",
				Generation:  "g1",
				Slot: pluginapi.UISlotDecl{
					Kind:  pluginapi.UISlotPage,
					ID:    "home",
					Title: "测试独立页",
				},
			}}
		},
	})
	h.app.actions.OpenRailPage(pageKey)
	h.app.MainWindow().NotifyOpen = true
	h.app.Signals.Notify()
	h.settle()

	if !h.app.hasAnyOverlayOpen() {
		t.Fatal("主窗浮层打开时 hasAnyOverlayOpen 应返回 true")
	}

	// 浮层打开期间按 Escape，必须保留在独立页中。
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != pageKey {
		t.Fatalf("浮层打开期间按 Escape 不得退出独立页，got=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	// 浮层关闭后再按 Escape，应正常退出独立页。
	h.app.MainWindow().NotifyOpen = false
	h.app.Signals.Notify()
	h.settle()
	if h.app.hasAnyOverlayOpen() {
		t.Fatal("浮层关闭后 hasAnyOverlayOpen 应返回 false")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("浮层关闭后按 Escape 应退出独立页，got=%q", h.app.MainWindow().ActivePluginRailPage)
	}
}
