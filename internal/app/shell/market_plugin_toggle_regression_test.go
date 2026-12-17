// market_plugin_toggle_regression_test.go 验证插件市场详情页启停开关经 turnhost 显式契约直达单一 pluginruntime，并同步偏好与细粒度设置信号。
package shell

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"

	"plume/internal/app/shell/turnhost"
	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
)

func TestMarketPluginDetailToggleWiring(t *testing.T) {
	h := newHarness(t)
	h.tester.SetLocale("zh-Hans")
	t.Cleanup(func() { h.tester.SetLocale("") })

	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return h.app.Prefs.PluginEnabled(id, true)
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)
	if err := h.app.initPluginUIManager(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("initPluginUIManager failed: %v", err)
	}

	const demoID = "plume.side-chat"
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              demoID,
			Version:         "1.0.0",
			DisplayName:     "市场开关演示插件",
			Description:     "验证插件市场详情页启停开关接线与状态同步",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup},
		},
		RunStream: func(ctx context.Context, r io.Reader, w io.Writer) error {
			srv := pluginsdk.New(pluginapi.Identity{ID: demoID, Version: "1.0.0"})
			return srv.RunStream(ctx, r, w)
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin failed: %v", err)
	}
	unregV2, err := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	if err != nil {
		t.Fatalf("wirePluginRuntimeV2 failed: %v", err)
	}
	t.Cleanup(unregV2)

	h.app.SyncSideChatSettingsSignal("", true)
	h.applyUntil("插件就绪并处于启用态", func() bool {
		return h.app.actions.IsPluginEnabled(demoID)
	})

	// 打开扩展中心 -> 插件市场 -> 插件详情页，走真实 shell -> turnhost.BuildExtensionsHubPage 视图链。
	hub := &h.app.AgentRuntime.ExtensionsHub
	hub.Market.EnsureInit()
	hub.Market.Catalog = coremarket.CatalogSnapshot{
		Loaded: true,
		Entries: []coremarket.Entry{{
			ID:              demoID,
			Kind:            coremarket.KindPlugin,
			Name:            "市场开关演示插件",
			Description:     "验证插件市场详情页启停开关接线与状态同步",
			Version:         "1.0.0",
			Category:        "协作",
			Runtime:         coremarket.RuntimeNativeBin,
			ProtocolVersion: coremarket.ProtocolVersionV2,
		}},
		Installed: map[string]coremarket.InstalledItem{
			demoID: {ID: demoID, Kind: coremarket.KindPlugin, Version: "1.0.0"},
		},
	}
	h.app.AgentRuntime.SidebarNav.OpenExtensions(hub, stateext.TabPlugins)
	hub.Market.OpenDetail(demoID)
	turnhost.InvalidateExtensionsHubCache(&h.app.App)
	h.app.Signals.Notify()
	h.settle()

	m := locales.In("zh-Hans")
	toggleLabel := m.ExtMarketDetailToggleLabel()
	if !h.tester.HasText(toggleLabel) {
		t.Fatalf("插件市场详情页缺少启停开关 %q，实际文本：%q", toggleLabel, h.tester.Texts())
	}

	// 1. 首次点击开关：应成功停用，不得出现「当前宿主尚未接入插件代管运行时」等报错，并同步偏好与 SideChatEnabled 信号。
	if err := h.tester.Click(toggleLabel); err != nil {
		t.Fatalf("点击插件市场详情页启停开关失败: %v", err)
	}
	h.settle()
	if hub.ActionError != "" {
		t.Fatalf("插件市场详情页停用插件不应报错，got=%q", hub.ActionError)
	}
	h.applyUntil("停用后运行时、偏好与侧边聊天信号同步为关闭", func() bool {
		return !h.app.actions.IsPluginEnabled(demoID) &&
			!h.app.Prefs.PluginEnabled(demoID, true) &&
			!h.app.SettingsSignals().SideChatEnabled.Peek()
	})
	h.settle()

	// 2. 再次点击开关：应成功重新启用，零报错并同步恢复启用态。
	if err := h.tester.Click(toggleLabel); err != nil {
		t.Fatalf("重新点击插件市场详情页启停开关失败: %v", err)
	}
	h.settle()
	if hub.ActionError != "" {
		t.Fatalf("插件市场详情页重新启用插件不应报错，got=%q", hub.ActionError)
	}
	h.applyUntil("重新启用后运行时、偏好与侧边聊天信号同步为开启", func() bool {
		return h.app.actions.IsPluginEnabled(demoID) &&
			h.app.Prefs.PluginEnabled(demoID, false) &&
			h.app.SettingsSignals().SideChatEnabled.Peek()
	})
	h.settle()

	if untracked := h.tester.Untracked(); len(untracked) > 0 {
		t.Fatalf("插件市场详情页切换存在未追踪信号读取: %v", untracked)
	}
	if staticEffects := h.tester.StaticEffects(); len(staticEffects) > 0 {
		t.Fatalf("插件市场详情页切换存在静态副作用泄漏: %v", staticEffects)
	}
}
