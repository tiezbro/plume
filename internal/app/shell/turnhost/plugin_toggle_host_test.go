// plugin_toggle_host_test.go 验证 turnhost 仅在显式提供 SetPluginEnabled 契约时暴露插件市场启停能力，并正确转发与失效快照缓存。
package turnhost

import (
	"errors"
	"testing"

	"plume/internal/app/shell/turnhost/marketops"
	"plume/internal/app/state"
)

func TestBuildPluginHubOpsToggleContract(t *testing.T) {
	t.Run("unset host omits toggle callback instead of faking steward error", func(t *testing.T) {
		app := &state.App{}
		ops := buildPluginHubOps(app, &Host{}, marketops.Deps{}, func() {})
		if ops.OnTogglePlugin != nil {
			t.Fatal("未提供 Host.SetPluginEnabled 时，OnTogglePlugin 必须保持 nil 以隐藏不可用开关")
		}
	})

	t.Run("wired host forwards toggle, invalidates cache, and propagates real errors", func(t *testing.T) {
		app := &state.App{}
		var gotID string
		var gotEnabled bool
		var nextErr error
		notifyCount := 0

		ops := buildPluginHubOps(app, &Host{
			ExtensionOps: ExtensionOps{
				SetPluginEnabled: func(pluginID string, enabled bool) error {
					gotID, gotEnabled = pluginID, enabled
					return nextErr
				},
			},
		}, marketops.Deps{}, func() { notifyCount++ })
		if ops.OnTogglePlugin == nil {
			t.Fatal("提供 Host.SetPluginEnabled 时应挂载 OnTogglePlugin")
		}

		genBefore := app.AgentRuntime.ExtHubCacheGen
		if err := ops.OnTogglePlugin("com.plumeai.acp", false); err != nil {
			t.Fatalf("期望启停成功，got=%v", err)
		}
		if gotID != "com.plumeai.acp" || gotEnabled {
			t.Fatalf("期望透传 (com.plumeai.acp, false)，got=(%q, %v)", gotID, gotEnabled)
		}
		if app.AgentRuntime.ExtHubCacheGen <= genBefore {
			t.Fatalf("切换成功后应递增 ExtHubCacheGen 失效缓存，before=%d after=%d", genBefore, app.AgentRuntime.ExtHubCacheGen)
		}
		if notifyCount != 1 {
			t.Fatalf("切换成功后应触发 1 次通知，got=%d", notifyCount)
		}

		wantErr := errors.New("plugin runtime unavailable")
		nextErr = wantErr
		genBeforeErr := app.AgentRuntime.ExtHubCacheGen
		err := ops.OnTogglePlugin("com.plumeai.acp", true)
		if !errors.Is(err, wantErr) {
			t.Fatalf("底层报错必须原样透传，want=%v got=%v", wantErr, err)
		}
		if app.AgentRuntime.ExtHubCacheGen != genBeforeErr || notifyCount != 1 {
			t.Fatalf("底层失败时不应错误刷新缓存或通知，gen=%d->%d notify=%d", genBeforeErr, app.AgentRuntime.ExtHubCacheGen, notifyCount)
		}
	})
}
