// plan13_ui_acceptance_test.go 实现 Plan 13 Step 3 主壳退役旧式插件注册表后的无头 UI 与 120fps 综合验收：
//  1. 旧 preferences.json 中 plugins.<id>.settings 一次性迁移至插件 KV 并彻底从磁盘 preferences.json 清洗；
//  2. 设置 › 插件页展示全部 14 个纯契约内置插件（SourceBuiltin）并完成逐个热停用与热启用闭环；
//  3. Cmd+K 命令面板与右侧开始页对纯契约插件独立页/面板槽位导航无回归；
//  4. 14 内置 + 1 额外纯契约插件全开状态下，覆盖侧栏、对话流、开始页与设置插件页的 120 帧耗时测量（记录 P50/P95/Max 且断言 P95 <= 8.33ms）。
//
// 全程零 time.Sleep，逐项显式断言 tt.Untracked()、tt.OwnedWrites() 与 tt.StaticEffects() 为空。
package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"

	deskoverlays "plume/internal/app/desktop/overlays"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/shell/pluginops/collab"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
)

var plan13BuiltinContractPluginIDs = []string{
	"plume.session-status-cards",
	"plume.usage",
	"plume.review",
	"plume.sessions",
	"plume.worktree",
	"plume.scheduled",
	"plume.spawn-session",
	"plume.side-chat",
	"plume.subagents",
	"plume.pull-requests",
	"plume.image",
	"plume.ssh",
	"plume.browser",
	"plume.preview",
}

func assertPlan13DiagnosticsClean(t *testing.T, label string, tt *ui.Tester) {
	t.Helper()
	if tt == nil {
		return
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("%s 存在 Untracked 读取 (%d): %v", label, len(u), u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("%s 存在 OwnedWrites (%d): %v", label, len(w), w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("%s 存在 StaticEffects (%d): %v", label, len(se), se)
	}
}

func newPlan13HarnessWithPrefs(t *testing.T, dataDir string, initialPrefs state.Preferences) *harness {
	t.Helper()
	store, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open session store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	h := &harness{
		t:       t,
		store:   store,
		model:   &scriptedModel{next: make(chan string)},
		updates: make(chan func(), 256),
	}
	h.app = newApp(dataDir, store, initialPrefs, func(fn func()) { h.updates <- fn })
	h.app.RT.Ext.MarketClient = nil
	h.app.Host.ReadClipboardFiles = nil
	h.app.NewModel = func(gateway magpie.Gateway, modelID string) agent.Model {
		h.usedIDs = append(h.usedIDs, modelID)
		return h.model
	}
	t.Cleanup(h.app.close)
	h.tester = ui.NewTester(func() {
		h.viewRuns++
		h.ctx = ui.Current()
		h.app.view()
	}, 1280, 800)
	h.closedTesters = map[*ui.Tester]bool{}
	t.Cleanup(func() {
		if h.tester != nil {
			h.auditAndCloseTester(h.tester)
			h.tester = nil
		}
	})
	h.app.Host.ApplyThemeSource = func(source mygo.ThemeSource) {
		switch source {
		case mygo.ThemeLight:
			h.tester.SetDark(false)
		case mygo.ThemeDark:
			h.tester.SetDark(true)
		}
	}
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.SetLocale("zh-Hans")
	t.Cleanup(func() { h.tester.SetLocale("") })
	return h
}

func TestPlan13LegacyPluginSettingsMigrationAndDiskStripping(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	dataDir := t.TempDir()
	prefsPath := filepath.Join(dataDir, "preferences.json")

	// 1. 构造含旧版 plugins.<id>.settings 字段的 preferences.json 夹具。
	legacyJSON := `{
  "theme": "light",
  "plugins": {
    "plume.review": {
      "enabled": true,
      "settings": { "defaultEffort": "high" }
    },
    "plume.side-chat": {
      "enabled": true,
      "settings": { "defaultModelId": "company/a", "confirmCloseTab": true }
    },
    "plume.session-status-cards": {
      "enabled": true,
      "settings": { "showTimer": false, "clearDoneOnView": true }
    },
    "vendor.legacy-mig": {
      "enabled": true,
      "settings": { "customFlag": "migrated-ok", "limit": 42 }
    }
  }
}`
	if err := os.WriteFile(prefsPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy preferences.json: %v", err)
	}

	loaded, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("LoadPreferences failed: %v", err)
	}
	var probe map[string]any
	if decErr := json.Unmarshal(loaded.LegacyPluginSettings()["vendor.legacy-mig"], &probe); decErr != nil || probe["customFlag"] != "migrated-ok" {
		t.Fatalf("LegacyPluginSettings 应保留加载期旧配置供迁移：err=%v probe=%+v", decErr, probe)
	}

	h := newPlan13HarnessWithPrefs(t, dataDir, loaded)
	pluginRT := attachContractPluginsForCollabE2E(t, h)
	h.settle()

	// 2. 验证历史 settings 已一次性导入微内核插件 KV 存储（store.json 的 "settings" 键）。
	wantImported := []struct {
		pluginID string
		key      string
		want     any
	}{
		{"plume.review", "defaultEffort", "high"},
		{"plume.side-chat", "defaultModelId", "company/a"},
		{"plume.session-status-cards", "showTimer", false},
		{"vendor.legacy-mig", "customFlag", "migrated-ok"},
	}
	for _, tc := range wantImported {
		raw, found, rerr := pluginRT.ReadPluginStoreKey(tc.pluginID, "settings")
		if rerr != nil || !found {
			t.Fatalf("插件 %s 历史 settings 未迁入 KV：found=%v err=%v raw=%s", tc.pluginID, found, rerr, raw)
		}
		var got map[string]any
		if uerr := json.Unmarshal(raw, &got); uerr != nil || got[tc.key] != tc.want {
			t.Fatalf("插件 %s 迁入 KV 字段 %q 不符：got=%#v want=%#v raw=%s err=%v", tc.pluginID, tc.key, got[tc.key], tc.want, raw, uerr)
		}
	}

	// 3. 验证消费后的内存偏好不再携带旧 settings，且落盘后的 preferences.json 已彻底剥离所有 plugins.*.settings 字段。
	if rem := h.app.Prefs.ConsumeLegacyPluginSettings(); len(rem) != 0 {
		t.Fatalf("迁移完成后 ConsumeLegacyPluginSettings 必须为空，got=%+v", rem)
	}
	h.app.SavePreferences()
	if !waitCondition(3*time.Second, 10*time.Millisecond, func() bool {
		raw, rerr := os.ReadFile(prefsPath)
		if rerr != nil {
			return false
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			return false
		}
		plugs, _ := doc["plugins"].(map[string]any)
		for _, v := range plugs {
			if entry, ok := v.(map[string]any); ok {
				if _, hasSettings := entry["settings"]; hasSettings {
					return false
				}
			}
		}
		return len(plugs) > 0
	}) {
		raw, _ := os.ReadFile(prefsPath)
		t.Fatalf("落盘后的 preferences.json 仍残留旧版 plugins.*.settings 字段：\n%s", raw)
	}
	assertPlan13DiagnosticsClean(t, "场景1-旧设置迁移", h.tester)

	// 4. 重复加载已剥离的 preferences.json 应严格幂等且不再携带旧设置。
	reloaded, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("repeat LoadPreferences failed: %v", err)
	}
	if rem := reloaded.LegacyPluginSettings(); len(rem) != 0 {
		t.Fatalf("剥离后重复启动不应残留旧设置，got=%+v", rem)
	}

	t.Run("interrupted_startup_and_early_save", func(t *testing.T) {
		runPlan13InterruptedStartupAndEarlySaveScenario(t)
	})
	t.Run("partial_failure_retry_and_user_edit_precedence", func(t *testing.T) {
		runPlan13PartialFailureRetryAndUserEditScenario(t)
	})
}

func TestPlan13SettingsPluginsAll14HotToggleMatrix(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h := newSplitE2EHarness(t)
	h.tester.SetLocale("zh-Hans")
	t.Cleanup(func() { h.tester.SetLocale("") })
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Resize(1280, 820)
	_ = attachContractPluginsForCollabE2E(t, h)
	h.settle()

	// 1. 校验唯一目录快照精准包含全部 14 个纯契约内置插件（均为 SourceBuiltin / builtin / StatusEnabled）。
	m := locales.In("zh-Hans")
	cat := h.app.settings.dialog.Plugins.Catalog(m)
	if len(cat) != len(plan13BuiltinContractPluginIDs) {
		t.Fatalf("设置插件目录应精准包含 %d 个内置契约插件，实际=%d (%+v)", len(plan13BuiltinContractPluginIDs), len(cat), cat)
	}
	byID := make(map[string]stateplugins.PluginOverview, len(cat))
	for _, item := range cat {
		if item.Source != stateplugins.SourceBuiltin || item.Origin != "builtin" || item.Status != stateplugins.StatusEnabled {
			t.Fatalf("内置插件目录条目异常：%+v", item)
		}
		byID[item.ID] = item
	}
	for _, id := range plan13BuiltinContractPluginIDs {
		if _, ok := byID[id]; !ok {
			t.Fatalf("目录缺少内置契约插件 %q", id)
		}
	}

	// 2. 打开设置 › 插件页，验证真实渲染包含内置分组标题与插件条目且零响应式缺陷。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecPlugins
	h.app.Signals.Notify(kit.DomainSettings, kit.DomainPlugins)
	h.settle()
	if !h.tester.HasText(m.SettingsPluginsSectionBuiltin()) {
		t.Fatalf("设置 › 插件页缺少内置插件分组标题 %q，texts=%q", m.SettingsPluginsSectionBuiltin(), h.tester.Texts())
	}

	// 3. 逐个热停用全部 14 个插件，验证目录状态、isPluginEnabled 与 Prefs 持久态全部同步落为禁用。
	for _, id := range plan13BuiltinContractPluginIDs {
		if err := h.app.settings.dialog.Plugins.SetEnabled(id, false); err != nil {
			t.Fatalf("热停用插件 %s 失败: %v", id, err)
		}
		h.applyUntil("等待插件 "+id+" 热停用落稳", func() bool {
			return !h.app.actions.IsPluginEnabled(id) && !h.app.Prefs.PluginEnabled(id, true)
		})
		h.tester.Frame()
	}
	disabledCat := h.app.settings.dialog.Plugins.Catalog(m)
	for _, item := range disabledCat {
		if item.Status != stateplugins.StatusDisabled {
			t.Fatalf("全量热停用后插件 %s 状态应为 StatusDisabled，实际=%v", item.ID, item.Status)
		}
	}
	if len(h.app.extUI.RailPages(m)) != 0 || len(h.app.extUI.PanelSpecs(m)) != 0 {
		t.Fatalf("全量停用后预编译槽位快照应清空：railPages=%d panels=%d",
			len(h.app.extUI.RailPages(m)), len(h.app.extUI.PanelSpecs(m)))
	}

	// 4. 逐个热启用全部 14 个插件，验证目录、预编译槽位快照与 Agent 工具恢复。
	for _, id := range plan13BuiltinContractPluginIDs {
		if err := h.app.settings.dialog.Plugins.SetEnabled(id, true); err != nil {
			t.Fatalf("热启用插件 %s 失败: %v", id, err)
		}
		h.applyUntil("等待插件 "+id+" 热启用落稳", func() bool {
			return h.app.actions.IsPluginEnabled(id) && h.app.Prefs.PluginEnabled(id, false)
		})
		h.tester.Frame()
	}
	h.applyUntil("全量热启用后预编译槽位与目录恢复", func() bool {
		return h.app.extUI.HasRailPage(collab.ScheduledRailPageKey) &&
			h.app.extUI.HasPanelKind(prefs.CanonicalPanelKindSideChat) &&
			len(h.app.settings.dialog.Plugins.Catalog(m)) == len(plan13BuiltinContractPluginIDs)
	})
	h.settle()
	for _, item := range h.app.settings.dialog.Plugins.Catalog(m) {
		if item.Status != stateplugins.StatusEnabled {
			t.Fatalf("全量热启用后插件 %s 状态应为 StatusEnabled，实际=%v", item.ID, item.Status)
		}
	}
	assertPlan13DiagnosticsClean(t, "场景2-14插件热启停矩阵", h.tester)
}

func TestPlan13CmdKAndStartPaneNavigationRegression(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h := newSplitE2EHarness(t)
	h.tester.SetLocale("zh-Hans")
	t.Cleanup(func() { h.tester.SetLocale("") })
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Resize(1280, 820)
	_ = attachContractPluginsForCollabE2E(t, h)
	h.settle()

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "Plan13 导航回归会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "验证 Cmd+K 与开始页槽位跳转"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)
	h.settle()

	m := locales.In("zh-Hans")

	// 1. 验证 Cmd+K 收录纯契约插件独立页与异步缓存的插件命令条目，并在真实命令面板中导航打开定时任务页后按 Esc 退出。
	var scheduledEntry *deskoverlays.CmdKEntry
	var foundGalleryPage, foundPluginCmd bool
	h.applyUntil("Cmd+K 汇总纯契约插件独立页与命令条目", func() bool {
		scheduledEntry, foundGalleryPage, foundPluginCmd = nil, false, false
		entries := deskoverlays.CmdKEntries(&h.app.App, &h.app.desktop.overlays, m, "")
		for i := range entries {
			e := entries[i]
			if strings.Contains(e.Title, "定时任务") && strings.Contains(e.ID, "scheduled") {
				cp := e
				scheduledEntry = &cp
			}
			if strings.Contains(e.ID, "plume.image:gallery") || e.Title == "画廊" {
				foundGalleryPage = true
			}
			if strings.HasPrefix(e.ID, "plugin-ext-cmd:") {
				foundPluginCmd = true
			}
		}
		return scheduledEntry != nil && foundGalleryPage && foundPluginCmd
	})
	if err := h.tester.Click("搜索"); err != nil {
		t.Fatalf("打开 Cmd+K 失败: %v", err)
	}
	h.settle()
	h.tester.Type("定时任务")
	h.settle()
	if !h.tester.HasText("定时任务") {
		t.Fatalf("Cmd+K 搜索应展示「定时任务」，texts=%q", h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	// 移开停留在顶栏「搜索」按钮上的指针，避免原生 Tooltip 在 settle 停留后弹出并以 layerEscape 拦截后续独立页退出键。
	h.tester.MoveTo(ui.Point{X: 640, Y: 410})
	h.settle()
	if scheduledEntry.Run == nil {
		t.Fatal("定时任务 Cmd+K 条目缺少 Run 回调")
	}
	scheduledEntry.Run()
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != collab.ScheduledRailPageKey {
		t.Fatalf("通过 Cmd+K 导航应打开定时任务独立页 %q，实际=%q", collab.ScheduledRailPageKey, h.app.MainWindow().ActivePluginRailPage)
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("按 Esc 应退出独立页，实际=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	// 2. 验证开始页快照收集纯契约独立页列表，以及 openPluginSlot 精确路由面板与独立页两类目标。
	panelframe.OpenPanel(&h.app.App, &h.app.panels.frame)
	h.settle()
	startSnap := h.app.actions.CollectStartPanePlugins(s1.ID, "", m)
	foundScheduledInStart := false
	for _, rp := range startSnap.RailPages {
		if rp.ID == collab.ScheduledRailPageKey {
			foundScheduledInStart = true
			break
		}
	}
	if !foundScheduledInStart {
		t.Fatalf("StartPanePluginSnapshot 应包含纯契约独立页 %q，实际=%+v", collab.ScheduledRailPageKey, startSnap.RailPages)
	}

	h.app.actions.OpenPluginSlot("plume.side-chat", "side-chat")
	h.settle()
	if tab, ok := h.activePanelTab(); !ok || tab.Kind != string(prefs.CanonicalPanelKindSideChat) {
		t.Fatalf("openPluginSlot(side-chat) 应打开右侧侧边聊天面板，实际=%+v (ok=%v)", tab, ok)
	}

	h.app.actions.OpenPluginSlot("plume.scheduled", "scheduled")
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != collab.ScheduledRailPageKey {
		t.Fatalf("openPluginSlot(scheduled) 应打开独立页 %q，实际=%q", collab.ScheduledRailPageKey, h.app.MainWindow().ActivePluginRailPage)
	}
	assertPlan13DiagnosticsClean(t, "场景3-CmdK与开始页导航", h.tester)
}

func computePlan13FrameStatsMS(samples []time.Duration) (p50, p95, maxMS float64) {
	if len(samples) == 0 {
		return 0, 0, 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	toMS := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	idx := func(q float64) int {
		pos := int(math.Ceil(q*float64(len(sorted)))) - 1
		if pos < 0 {
			return 0
		}
		if pos >= len(sorted) {
			return len(sorted) - 1
		}
		return pos
	}
	return toMS(sorted[idx(0.50)]), toMS(sorted[idx(0.95)]), toMS(sorted[len(sorted)-1])
}

func TestPlan13All14PlusExternal120FPSFrameBudget(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h := newSplitE2EHarness(t)
	h.tester.SetLocale("zh-Hans")
	t.Cleanup(func() { h.tester.SetLocale("") })
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "on"
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.tester.Resize(1360, 860)

	pluginRT := attachContractPluginsForCollabE2E(t, h)

	// 叠加第 15 个外部形态纯契约插件（覆盖 page / panel / composer_above / tool_card / native_settings 槽位）。
	const extID = "vendor.plan13-ext"
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              extID,
			Version:         "1.0.0",
			DisplayName:     "Plan13 基准扩展",
			Description:     "120fps 多插件槽位帧预算验证扩展",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup},
			Capabilities: []pluginapi.CapabilityGrant{
				{Name: pluginapi.CapUIPublish, Reason: "publish settings and composer slot"},
			},
			UISlots: []pluginapi.UISlotDecl{
				{Kind: pluginapi.UISlotPage, ID: "board", Title: "基准看板", Icon: "grid", Order: 90},
				{Kind: pluginapi.UISlotPanel, ID: "inspector", Title: "基准检查器", Icon: "code", Order: 90},
				{Kind: pluginapi.UISlotComposerAbove, ID: "banner", Title: "基准提示条", Order: 90},
				{Kind: pluginapi.UISlotToolCard, ID: "card", Title: "基准工具卡", Tools: []string{"plan13_probe"}},
				{Kind: pluginapi.UISlotNativeSettings, ID: "settings", Title: "基准扩展设置"},
			},
		},
		RunStream: func(ctx context.Context, r io.Reader, w io.Writer) error {
			srv := pluginsdk.New(pluginapi.Identity{ID: extID, Version: "1.0.0"})
			_ = srv.OnStarted(func(sCtx context.Context, host *pluginsdk.Host) {
				_ = host.PublishDocument(sCtx, 1, uischema.Document{
					SchemaVersion: uischema.SchemaVersion,
					Slot:          uischema.SlotNativeSettings,
					ID:            "settings",
					Title:         "基准扩展设置",
					Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "120fps 基准配置正常"}},
				})
			})
			return srv.RunStream(ctx, r, w)
		},
	}); err != nil {
		t.Fatalf("注册第 15 个基准扩展插件失败: %v", err)
	}
	h.applyUntil("全部 14 内置 + 1 扩展插件就绪", func() bool {
		return len(pluginRT.CatalogSnapshot()) == len(plan13BuiltinContractPluginIDs)+1 &&
			h.app.actions.IsPluginEnabled(extID) &&
			h.app.extUI.HasRailPage("ext:"+extID+":board") &&
			h.app.extUI.HasPanelKind("ext:"+extID+":inspector") &&
			h.app.extUI.MatchToolCard(stateplugins.ToolCardReq{ToolName: "plan13_probe"})
	})

	// 构造 30 轮（60 条消息）对话 + 20 个侧栏会话 + 打开右侧开始页，全面覆盖侧栏/对话流/开始页/设置插件页热路径。
	now := time.Now().UnixMilli()
	msgs := make([]llm.Message, 0, 60)
	for i := 0; i < 30; i++ {
		msgs = append(msgs,
			llm.Message{
				Role:      llm.RoleUser,
				Content:   []llm.Content{{Type: "text", Text: fmt.Sprintf("第 %02d 轮：检查 14+1 纯契约插件零注册表后的主线程帧预算。", i+1)}},
				Timestamp: now - int64((60-i*2)*1000),
			},
			llm.Message{
				Role:       llm.RoleAssistant,
				Content:    []llm.Content{{Type: "text", Text: fmt.Sprintf("第 %02d 轮结论：预编译槽位快照全部 O(1) 无锁命中，零跨进程阻塞。\n\n- 目录版本稳定\n- 槽位读取无额外分配", i+1)}},
				StopReason: llm.StopDone,
				Timestamp:  now - int64((59-i*2)*1000),
			},
		)
	}
	mainSess := seedTestSession(t, h, "Plan13 120fps 主会话", msgs)
	for i := 0; i < 19; i++ {
		seedTestSession(t, h, fmt.Sprintf("侧栏并发会话 #%02d", i+1), []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "摘要"}}, Timestamp: now - int64((i+2)*60_000)},
		})
	}
	h.app.sessions.OpenSession(mainSess.ID)
	waitSessionLoaded(t, h, mainSess.ID)
	panelframe.OpenPanel(&h.app.App, &h.app.panels.frame)
	h.settle()

	m := locales.In("zh-Hans")
	chatPt := ui.Point{X: 540, Y: 420}
	sidePt := ui.Point{X: 140, Y: 420}

	// 预热 30 帧稳定字形缓存与布局池。
	for i := 0; i < 30; i++ {
		dy := float32(-60)
		if i%2 == 1 {
			dy = 60
		}
		h.tester.Scroll(chatPt, 0, dy)
		h.tester.Advance(8 * time.Millisecond)
		h.tester.Frame()
	}

	const measureFrames = 120
	samples := make([]time.Duration, 0, measureFrames)
	for i := 0; i < measureFrames; i++ {
		// 覆盖三段真实交互面：对话流+侧栏+开始页滚动（0..79）、设置 › 插件页（80..119），并同帧压测预编译槽位 O(1) 查询。
		if i == 80 {
			h.app.Settings.SettingsOpen = true
			h.app.Settings.SettingsSection = state.SecPlugins
			h.app.Signals.Notify(kit.DomainSettings, kit.DomainPlugins)
			h.tester.Frame()
		}
		start := time.Now()
		if i < 80 {
			dy := float32(-48)
			if i%20 >= 10 {
				dy = 48
			}
			if i%3 == 0 {
				h.tester.Scroll(sidePt, 0, dy)
			} else {
				h.tester.Scroll(chatPt, 0, dy)
			}
		} else {
			h.tester.Advance(8 * time.Millisecond)
		}
		_ = h.app.extUI.SlotSnapshotVersion()
		_ = h.app.extUI.ComposerAboveSignature()
		_ = h.app.extUI.PanelSpecs(m)
		_ = h.app.extUI.RailPages(m)
		_ = h.app.extUI.MatchToolCard(stateplugins.ToolCardReq{ToolName: "plan13_probe"})
		_ = h.app.extUI.MatchDeliveryRow(stateplugins.DeliveryRowReq{})
		_ = h.app.extUI.MatchRequestCard(stateplugins.RequestCardReq{ToolName: "bash"})
		_ = h.app.extUI.SessionBadges(stateplugins.SidebarSessionReq{SessionID: mainSess.ID}, m)
		h.tester.Frame()
		samples = append(samples, time.Since(start))
	}

	p50, p95, maxMS := computePlan13FrameStatsMS(samples)
	t.Logf("Plan13 14+1 插件 120fps 帧预算基准（%d 帧）：P50=%.2fms P95=%.2fms Max=%.2fms", measureFrames, p50, p95, maxMS)
	if p95 > 8.33 {
		t.Fatalf("Plan13 14+1 插件帧耗时 P95=%.2fms 超过 120fps 预算上限 8.33ms（P50=%.2fms Max=%.2fms）", p95, p50, maxMS)
	}
	assertPlan13DiagnosticsClean(t, "场景4-14+1插件120fps基准", h.tester)
}
