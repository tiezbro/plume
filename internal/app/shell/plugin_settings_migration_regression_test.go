// plugin_settings_migration_regression_test.go 覆盖旧版 plugins.<id>.settings 迁移过程中的中断恢复、
// 提前保存偏好、部分插件写入失败重试、已有新设置/用户后续编辑优先以及侧边聊天 KV 空值不回退旧配置回归用例。
package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"plume/internal/app/state/prefs"
	"plume/internal/core/session"
	pluginruntime "plume/internal/plugin/runtime"
)

func compactMigrationJSON(t *testing.T, raw []byte) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatalf("compact json %q failed: %v", string(raw), err)
	}
	return buf.String()
}

func assertDiskPrefsHasNoLegacyPluginSettings(t *testing.T, prefsPath string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatalf("read preferences.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal preferences.json: %v\n%s", err, raw)
	}
	plugs, _ := doc["plugins"].(map[string]any)
	for id, v := range plugs {
		if entry, ok := v.(map[string]any); ok {
			if _, hasSettings := entry["settings"]; hasSettings {
				t.Fatalf("落盘后的 preferences.json 仍残留 plugins[%q].settings:\n%s", id, raw)
			}
		}
	}
	return doc
}

func assertPluginStoreSettingsJSON(t *testing.T, rt *pluginruntime.Runtime, pluginID, wantJSON string) {
	t.Helper()
	raw, found, err := rt.ReadPluginStoreKey(pluginID, "settings")
	if err != nil || !found {
		t.Fatalf("plugin %s settings missing: found=%v err=%v raw=%s", pluginID, found, err, raw)
	}
	if got := compactMigrationJSON(t, raw); got != wantJSON {
		t.Fatalf("plugin %s settings mismatch: got=%s want=%s", pluginID, got, wantJSON)
	}
}

func runPlan13InterruptedStartupAndEarlySaveScenario(t *testing.T) {
	t.Helper()
	dataDir := t.TempDir()
	prefsPath := filepath.Join(dataDir, "preferences.json")

	// 预先为 vendor.alpha 写入一份更新的 KV 设置，验证已有新设置始终优先。
	seedRT := pluginruntime.New(dataDir, nil)
	if err := seedRT.WritePluginStoreKey("vendor.alpha", "settings", json.RawMessage(`{"mode":"newer-a","count":99}`)); err != nil {
		t.Fatalf("seed newer vendor.alpha settings: %v", err)
	}
	_ = seedRT.Close(context.Background())

	legacyJSON := `{
  "theme": "light",
  "accentColor": "#ff5500",
  "plugins": {
    "plume.split-view": { "enabled": false },
    "vendor.alpha": {
      "enabled": true,
      "settings": { "mode": "legacy-a", "count": 1 }
    },
    "vendor.beta": {
      "enabled": false,
      "settings": { "mode": "legacy-b", "count": 2 }
    }
  },
  "panelSessions": {
    "s-mig": {
      "open": true,
      "activeIdx": 0,
      "tabs": [
        { "kind": "side-chat", "title": "侧边聊天" }
      ]
    }
  }
}`
	if err := os.WriteFile(prefsPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy preferences.json: %v", err)
	}

	// 场景 A：读完偏好后直接退出（期间已伴随 accentColor/split-view/panelSessions 升级），重启仍应读到全部待迁移设置。
	first, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("first LoadPreferences failed: %v", err)
	}
	if got := first.LegacyPluginSettings(); len(got) != 2 {
		t.Fatalf("首次加载应提取 2 份待迁移设置，got=%+v", got)
	}
	if first.IsSplitViewEnabled() || !first.PluginEnabled("vendor.alpha", false) || first.PluginEnabled("vendor.beta", true) {
		t.Fatalf("首次加载不应破坏启停偏好: split=%v plugins=%+v", first.IsSplitViewEnabled(), first.Plugins)
	}

	afterExit, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("second LoadPreferences after early exit failed: %v", err)
	}
	if got := afterExit.LegacyPluginSettings(); len(got) != 2 {
		t.Fatalf("插件接收前退出后重启丢失待迁移设置：got=%d (%+v), want 2", len(got), got)
	}

	// 场景 B：模拟会话库打开失败（Run 在 LoadPreferences 后 openStore 失败退出），清故障重启仍应保留待迁移设置。
	sessionsDBPath := filepath.Join(dataDir, "sessions", "sessions.db")
	if err := os.MkdirAll(sessionsDBPath, 0o700); err != nil {
		t.Fatalf("create blocking sessions.db dir: %v", err)
	}
	if _, err := prefs.LoadPreferences(dataDir); err != nil {
		t.Fatalf("LoadPreferences before store failure failed: %v", err)
	}
	if failedStore, storeErr := openStore(dataDir); storeErr == nil {
		_ = failedStore.Close()
		t.Fatal("expected openStore to fail when sessions.db path is a directory")
	}
	if err := os.RemoveAll(sessionsDBPath); err != nil {
		t.Fatalf("remove blocking sessions.db dir: %v", err)
	}
	afterStoreFail, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("LoadPreferences after store failure recovery failed: %v", err)
	}
	if got := afterStoreFail.LegacyPluginSettings(); len(got) != 2 {
		t.Fatalf("会话库打开失败后重启丢失待迁移设置：got=%d (%+v), want 2", len(got), got)
	}

	// 场景 C：迁移前触发 newApp 提前 SavePreferences（如 native-ui 迁移）及保存其他偏好，重启仍应保留待迁移设置。
	afterStoreFail.SetPluginEnabled(prefs.NativeUIMigratedPluginID, false)
	store, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open session store: %v", err)
	}
	earlyApp := newApp(dataDir, store, afterStoreFail, nil)
	earlyApp.Prefs.Theme = "dark"
	earlyApp.Prefs.WideChat = true
	earlyApp.SavePreferences()
	earlyApp.close()
	_ = store.Close()

	afterEarlySave, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("LoadPreferences after early SavePreferences failed: %v", err)
	}
	if afterEarlySave.Theme != "dark" || !afterEarlySave.WideChat || afterEarlySave.IsNativeUIEnabled() {
		t.Fatalf("提前保存的其他偏好丢失: theme=%q wide=%v nativeUI=%v", afterEarlySave.Theme, afterEarlySave.WideChat, afterEarlySave.IsNativeUIEnabled())
	}
	if got := afterEarlySave.LegacyPluginSettings(); len(got) != 2 {
		t.Fatalf("迁移前保存其他偏好覆盖了待迁移插件设置：got=%d (%+v), want 2", len(got), got)
	}
	if !afterEarlySave.PluginEnabled("vendor.alpha", false) || afterEarlySave.PluginEnabled("vendor.beta", true) {
		t.Fatalf("提前保存其他偏好破坏了插件启停状态: %+v", afterEarlySave.Plugins)
	}
}

func runPlan13PartialFailureRetryAndUserEditScenario(t *testing.T) {
	t.Helper()
	dataDir := t.TempDir()
	prefsPath := filepath.Join(dataDir, "preferences.json")

	// 1. 准备 3 个插件 + plume.side-chat，其中 vendor.alpha 已有更新 KV 设置，vendor.gamma 注入写盘故障。
	seedRT := pluginruntime.New(dataDir, nil)
	if err := seedRT.WritePluginStoreKey("vendor.alpha", "settings", json.RawMessage(`{"mode":"newer-a"}`)); err != nil {
		t.Fatalf("seed vendor.alpha newer KV: %v", err)
	}
	_ = seedRT.Close(context.Background())

	legacyJSON := `{
  "theme": "light",
  "plugins": {
    "vendor.alpha": {
      "enabled": true,
      "settings": { "mode": "legacy-a" }
    },
    "vendor.beta": {
      "enabled": false,
      "settings": { "mode": "legacy-b" }
    },
    "vendor.gamma": {
      "enabled": true,
      "settings": { "mode": "legacy-c" }
    },
    "plume.side-chat": {
      "enabled": true,
      "settings": { "defaultModelId": "legacy-model" }
    }
  }
}`
	if err := os.WriteFile(prefsPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy preferences.json: %v", err)
	}
	gammaStorePath := filepath.Join(dataDir, "plugin-data", "vendor.gamma", "store.json")
	if err := os.MkdirAll(gammaStorePath, 0o700); err != nil {
		t.Fatalf("inject vendor.gamma store.json dir fault: %v", err)
	}

	// 2. 第一次启动：vendor.beta / plume.side-chat 导入成功，vendor.gamma 失败 -> 不应消费清理待迁移表。
	loaded1, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("run1 LoadPreferences failed: %v", err)
	}
	store1, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("run1 open store: %v", err)
	}
	app1 := newApp(dataDir, store1, loaded1, nil)
	rt1 := pluginruntime.NewWithOptions(dataDir, app1.RT.Dispatch, func(id string) bool {
		return app1.RT.Config().IsPluginEnabled(id, true)
	})
	app1.pluginRT.Store(rt1)
	if regErr := RegisterBuiltinContractPlugins(&app1.App, rt1); regErr == nil {
		t.Fatal("expected RegisterBuiltinContractPlugins to return error when vendor.gamma store.json fails")
	}
	assertPluginStoreSettingsJSON(t, rt1, "vendor.alpha", `{"mode":"newer-a"}`)
	assertPluginStoreSettingsJSON(t, rt1, "vendor.beta", `{"mode":"legacy-b"}`)
	assertPluginStoreSettingsJSON(t, rt1, "plume.side-chat", `{"defaultModelId":"legacy-model"}`)
	if rem := app1.Prefs.LegacyPluginSettings(); len(rem) != 4 {
		t.Fatalf("部分导入失败时不应提前清空内存待迁移设置，got=%d (%+v), want 4", len(rem), rem)
	}

	// 在待重试窗口期把 plume.side-chat 默认模型显式清空为跟随会话，验证不会回退读出旧设置。
	if err := rt1.WritePluginStoreKey("plume.side-chat", "settings", json.RawMessage(`{"defaultModelId":""}`)); err != nil {
		t.Fatalf("clear side-chat defaultModelId in KV: %v", err)
	}
	if modelID, _ := app1.sideChatDefaultModel(); modelID != "" {
		t.Fatalf("KV 已存在显式空 defaultModelId 时不应回退旧设置，got=%q", modelID)
	}

	// 模拟部分失败期间用户修改了其他偏好并触发 SavePreferences，随后退出。
	app1.Prefs.FontSize = 16
	app1.SavePreferences()
	ctx1, cancel1 := context.WithTimeout(context.Background(), 2*time.Second)
	_ = rt1.Close(ctx1)
	cancel1()
	app1.close()
	_ = store1.Close()

	// 3. 清除 vendor.gamma 故障并第一次重启恢复：失败项应继续迁入，已成功项与用户修改保留，且旧字段彻底清理。
	if err := os.RemoveAll(gammaStorePath); err != nil {
		t.Fatalf("clear vendor.gamma fault: %v", err)
	}
	loaded2, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("run2 LoadPreferences failed: %v", err)
	}
	if rem := loaded2.LegacyPluginSettings(); len(rem) != 4 {
		t.Fatalf("部分失败并保存其他偏好后重启应保留待迁移设置，got=%d (%+v), want 4", len(rem), rem)
	}
	if loaded2.FontSize != 16 || !loaded2.PluginEnabled("vendor.alpha", false) ||
		loaded2.PluginEnabled("vendor.beta", true) || !loaded2.PluginEnabled("vendor.gamma", false) {
		t.Fatalf("重启后其他偏好或插件启停状态异常: fontSize=%d plugins=%+v", loaded2.FontSize, loaded2.Plugins)
	}

	store2, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("run2 open store: %v", err)
	}
	app2 := newApp(dataDir, store2, loaded2, nil)
	rt2 := pluginruntime.NewWithOptions(dataDir, app2.RT.Dispatch, func(id string) bool {
		return app2.RT.Config().IsPluginEnabled(id, true)
	})
	app2.pluginRT.Store(rt2)
	if regErr := RegisterBuiltinContractPlugins(&app2.App, rt2); regErr != nil {
		t.Fatalf("run2 RegisterBuiltinContractPlugins should succeed after clearing fault: %v", regErr)
	}
	assertPluginStoreSettingsJSON(t, rt2, "vendor.alpha", `{"mode":"newer-a"}`)
	assertPluginStoreSettingsJSON(t, rt2, "vendor.beta", `{"mode":"legacy-b"}`)
	assertPluginStoreSettingsJSON(t, rt2, "vendor.gamma", `{"mode":"legacy-c"}`)
	assertPluginStoreSettingsJSON(t, rt2, "plume.side-chat", `{"defaultModelId":""}`)
	if rem := app2.Prefs.LegacyPluginSettings(); len(rem) != 0 {
		t.Fatalf("全部导入成功后应清空待迁移缓存，got=%+v", rem)
	}

	// 第一次恢复后手动修改已导入的设置，再关闭进程排空 PrefsWriter。
	if err := rt2.WritePluginStoreKey("vendor.beta", "settings", json.RawMessage(`{"mode":"user-edited-b"}`)); err != nil {
		t.Fatalf("manual edit vendor.beta KV: %v", err)
	}
	if err := rt2.WritePluginStoreKey("vendor.gamma", "settings", json.RawMessage(`{"mode":"user-edited-c"}`)); err != nil {
		t.Fatalf("manual edit vendor.gamma KV: %v", err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	_ = rt2.Close(ctx2)
	cancel2()
	app2.close()
	_ = store2.Close()

	// 验证磁盘 preferences.json 已彻底剥离旧版 plugins.*.settings，且启停状态与其他偏好完整保留。
	assertDiskPrefsHasNoLegacyPluginSettings(t, prefsPath)

	// 4. 第二次重启：不再读取或导入任何旧设置，手动修改后的配置与启停状态全部保持一致。
	loaded3, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("run3 LoadPreferences failed: %v", err)
	}
	if rem := loaded3.LegacyPluginSettings(); len(rem) != 0 {
		t.Fatalf("迁移完成后再次重启不应再发现旧设置，got=%+v", rem)
	}
	rawDisk, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatalf("read clean preferences.json: %v", err)
	}
	checkCopy := loaded3
	if upgraded, uerr := prefs.UpgradeRawPreferences(rawDisk, &checkCopy); uerr != nil || upgraded {
		t.Fatalf("迁移清理后的 preferences.json 再次升级检测必须幂等：upgraded=%v err=%v", upgraded, uerr)
	}
	if loaded3.FontSize != 16 || !loaded3.PluginEnabled("vendor.alpha", false) ||
		loaded3.PluginEnabled("vendor.beta", true) || !loaded3.PluginEnabled("vendor.gamma", false) {
		t.Fatalf("第二次重启后偏好或启停状态异常: fontSize=%d plugins=%+v", loaded3.FontSize, loaded3.Plugins)
	}

	store3, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("run3 open store: %v", err)
	}
	app3 := newApp(dataDir, store3, loaded3, nil)
	rt3 := pluginruntime.NewWithOptions(dataDir, app3.RT.Dispatch, func(id string) bool {
		return app3.RT.Config().IsPluginEnabled(id, true)
	})
	app3.pluginRT.Store(rt3)
	if regErr := RegisterBuiltinContractPlugins(&app3.App, rt3); regErr != nil {
		t.Fatalf("run3 RegisterBuiltinContractPlugins failed: %v", regErr)
	}
	assertPluginStoreSettingsJSON(t, rt3, "vendor.alpha", `{"mode":"newer-a"}`)
	assertPluginStoreSettingsJSON(t, rt3, "vendor.beta", `{"mode":"user-edited-b"}`)
	assertPluginStoreSettingsJSON(t, rt3, "vendor.gamma", `{"mode":"user-edited-c"}`)
	assertPluginStoreSettingsJSON(t, rt3, "plume.side-chat", `{"defaultModelId":""}`)
	ctx3, cancel3 := context.WithTimeout(context.Background(), 2*time.Second)
	_ = rt3.Close(ctx3)
	cancel3()
	app3.close()
	_ = store3.Close()
}
