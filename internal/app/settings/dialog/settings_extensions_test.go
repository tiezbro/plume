// settings_extensions_test.go 回归验证设置子页宿主接线、默认模型集中管理页（5 项全覆盖）与常规页去重。
package dialog

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/settings/dialog/defaultmodels"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	toolsext "plume/internal/core/agent/tools/ext"
	coremarket "plume/internal/core/commands/market"
	corememory "plume/internal/core/commands/memory"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func TestMemorySettingsHostPassesProjects(t *testing.T) {
	v := newView(&state.App{
		Projects: []project.Project{
			{ID: "p1", Name: "Plume", Path: "/tmp/plume"},
		},
	}, nil)

	host := v.memorySettingsHost()
	if len(host.Projects) != 1 || host.Projects[0].Name != "Plume" {
		t.Fatalf("应正确透传项目列表：%+v", host.Projects)
	}
}

func TestPluginsHostToggleMarketAutoUpdatePersistsAndSyncsUpdater(t *testing.T) {
	dir := t.TempDir()
	upd := coremarket.NewAutoUpdater(coremarket.AutoUpdaterConfig{Enabled: true})
	app := &state.App{
		DataDir: dir,
		Prefs:   state.DefaultPreferences(),
		RT: &state.Runtime{
			Ext: &state.ExtensionHub{
				MarketAutoUpdater: upd,
			},
		},
	}
	v := newView(app, &Host{})
	host := v.pluginsHost()

	if !host.MarketAutoUpdateEnabled() || !upd.Enabled() {
		t.Fatalf("默认应开启外部扩展自动更新：host=%v updater=%v", host.MarketAutoUpdateEnabled(), upd.Enabled())
	}

	host.OnToggleMarketAutoUpdate(false)
	if app.Prefs.MarketAutoUpdate == nil || *app.Prefs.MarketAutoUpdate || host.MarketAutoUpdateEnabled() || upd.Enabled() {
		t.Fatalf("关闭开关后应写入 Prefs.MarketAutoUpdate=false 并同步 AutoUpdater：pref=%v host=%v updater=%v",
			app.Prefs.MarketAutoUpdate, host.MarketAutoUpdateEnabled(), upd.Enabled())
	}

	host.OnToggleMarketAutoUpdate(true)
	if app.Prefs.MarketAutoUpdate == nil || !*app.Prefs.MarketAutoUpdate || !host.MarketAutoUpdateEnabled() || !upd.Enabled() {
		t.Fatalf("重新开启开关后应写入 Prefs.MarketAutoUpdate=true 并同步 AutoUpdater：pref=%v host=%v updater=%v",
			app.Prefs.MarketAutoUpdate, host.MarketAutoUpdateEnabled(), upd.Enabled())
	}
}

func TestDefaultModelsSectionIntegratesAllFiveModelsAndRemovesGeneralDuplicates(t *testing.T) {
	memStore := corememory.NewStore(t.TempDir(), nil)
	imgTrue := true
	var savedSideModel string
	sideEnabled := true

	app := &state.App{
		RT: &state.Runtime{
			Ext: &state.ExtensionHub{
				ExtBundle: &toolsext.Bundle{
					Memory: memStore,
				},
			},
		},
		Settings: state.SettingsUIState{
			SettingsOpen:    true,
			SettingsSection: state.SecDefaultModels,
		},
		Providers: []llm.ProviderConfig{
			{
				ID: "openai", Name: "OpenAI", Enabled: true,
				Models: []llm.ProviderModel{
					{ModelID: "gpt-5-mini", Name: "GPT-5 Mini", ContextWindow: 400000},
					{ModelID: "gpt-image-1", Name: "GPT Image 1", ImageOutput: &imgTrue},
				},
			},
			{
				ID: "anthropic", Name: "Anthropic", Enabled: true,
				Models: []llm.ProviderModel{
					{ModelID: "claude-haiku-4-5", Name: "Claude Haiku 4.5", ContextWindow: 200000},
				},
			},
		},
		Models: []state.ComposerModel{
			{Id: "anthropic/claude-haiku-4-5", ModelID: "claude-haiku-4-5", Name: "Claude Haiku 4.5", Provider: "Anthropic", Window: "200K"},
			{Id: "openai/gpt-5-mini", ModelID: "gpt-5-mini", Name: "GPT-5 Mini", Provider: "OpenAI", Window: "400K"},
		},
	}
	v := newView(app, &Host{
		Providers: &setproviders.Host{
			SyncSessionModelAndEffortOnSwitch: func() {},
		},
		SideChatDefaultModel: func() (string, bool) { return savedSideModel, sideEnabled },
		SetSideChatDefaultModel: func(id string) error {
			savedSideModel = id
			return nil
		},
	})

	p := theme.Compute(true, theme.AccentBlue, 0.5)
	p.Reduced = true
	m := locales.In("zh-Hans")

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(24)).Children(func() {
				v.buildDefaultModelsSettingsPage(m)
			})
			v.buildExtSettingsOverlays()
		})
	}, 760, 760)
	tester.Frame()

	if v.hasExtSettingsChildOverlay() {
		t.Fatal("初始未展开任何模型弹层时不应标记存在子浮层")
	}

	clickTrigger := func(label string) {
		t.Helper()
		for _, info := range tester.AccessAll() {
			if info.Name == label && (info.Role == ui.RoleButton || info.Role == ui.RoleComboBox) {
				tester.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
				return
			}
		}
		t.Fatalf("找不到模型选择器触发按钮 %q，access=%+v", label, tester.AccessAll())
	}

	// 1. 默认对话模型 -> GPT-5 Mini
	clickTrigger(m.SettingsDefaultChatModelTitle())
	tester.Frame()
	if v.defaultModelsState().ActiveSlot() != defaultmodels.SlotChat || !v.hasExtSettingsChildOverlay() {
		t.Fatal("点击默认对话模型触发器应打开弹层并登记为子浮层")
	}
	if err := tester.Click(m.SettingsDefaultChatModelTitle() + " · GPT-5 Mini"); err != nil {
		t.Fatalf("选择默认对话模型失败：%v", err)
	}
	tester.Frame()
	if app.Prefs.Model != "openai/gpt-5-mini" {
		t.Fatalf("选中默认对话模型后应保存 Prefs.Model，got=%q", app.Prefs.Model)
	}

	// 2. 默认生图模型 -> GPT Image 1
	clickTrigger(m.SettingsImageModelTitle())
	tester.Frame()
	if err := tester.Click(m.SettingsImageModelTitle() + " · GPT Image 1"); err != nil {
		t.Fatalf("选择默认生图模型失败：%v", err)
	}
	tester.Frame()
	if app.Prefs.ImageModel != "openai/gpt-image-1" {
		t.Fatalf("选中默认生图模型后应保存 Prefs.ImageModel，got=%q", app.Prefs.ImageModel)
	}

	// 3. 自动标题模型 -> GPT-5 Mini
	clickTrigger(m.SettingsTitleModel())
	tester.Frame()
	if err := tester.Click(m.SettingsTitleModel() + " · GPT-5 Mini"); err != nil {
		t.Fatalf("选择自动标题模型失败：%v", err)
	}
	tester.Frame()
	if app.Prefs.TitleModel != "openai/gpt-5-mini" {
		t.Fatalf("选中自动标题模型后应保存 Prefs.TitleModel，got=%q", app.Prefs.TitleModel)
	}

	// 4. 记忆整理模型 -> Claude Haiku 4.5（验证落盘且保留 3 个默认开关）
	clickTrigger(m.SettingsMemoryModelTitle())
	tester.Frame()
	if err := tester.Click(m.SettingsMemoryModelTitle() + " · Claude Haiku 4.5"); err != nil {
		t.Fatalf("选择记忆整理模型失败：%v", err)
	}
	tester.Frame()
	memCfg, err := memStore.Settings()
	if err != nil || memCfg.SummarizeModel != "anthropic/claude-haiku-4-5" || !memCfg.UserEnabled || !memCfg.ProjectEnabled {
		t.Fatalf("记忆整理模型应落盘并保留默认记忆开关：err=%v cfg=%+v", err, memCfg)
	}

	// 5. 侧边聊天默认模型 -> Claude Haiku 4.5
	clickTrigger(m.SettingsSideChatModelTitle())
	tester.Frame()
	if err := tester.Click(m.SettingsSideChatModelTitle() + " · Claude Haiku 4.5"); err != nil {
		t.Fatalf("选择侧边聊天默认模型失败：%v", err)
	}
	tester.Frame()
	if savedSideModel != "anthropic/claude-haiku-4-5" || v.hasExtSettingsChildOverlay() {
		t.Fatalf("侧边聊天默认模型应写入并收起弹层：saved=%q childOverlay=%v", savedSideModel, v.hasExtSettingsChildOverlay())
	}

	// 6. 验证原「常规」页不再出现自动标题模型和默认生图模型。
	genApp := newNarrowSettingsApp(t)
	genApp.Providers = app.Providers
	genApp.Models = app.Models
	genTester, _ := renderSettingsAt(t, genApp, state.SecGeneral, 960, 800)
	if genTester.HasText(m.SettingsTitleModel()) {
		t.Fatalf("常规页不应再渲染「%s」", m.SettingsTitleModel())
	}
	if genTester.HasText(m.SettingsImageModelTitle()) {
		t.Fatalf("常规页不应再渲染「%s」", m.SettingsImageModelTitle())
	}
	assertCleanDialogInternalSignals(t, tester)
	assertCleanDialogInternalSignals(t, genTester)
}

func renderDialogStubSettingsCard() {
	display.Card(display.CardSpec{Key: "stub-cfg-card"}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space10)).Children(func() {
			ui.Text("全局快捷键与截图保存位置").Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.Peek().Ink))
			ui.Text("二级详情页独享 720px 设置页宽度，不再嵌在列表行折叠区内。").Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(theme.Peek().InkMuted))
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				action.Button(action.ButtonSpec{
					Key:   "stub-cfg-btn",
					Label: func() string { return "测试配置操作" },
					Tone:  action.ToneOutline,
					Size:  action.SizeSM,
				})
			})
		})
	})
}

func renderDialogCodexSettingsCard() {
	display.Card(display.CardSpec{Key: "ext-codex-card"}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space8)).Children(func() {
			ui.Text("Codex 引擎独立配置面板").Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.Peek().Ink))
			ui.Text("支持完整宽度的原生表单或隔离 HTML 设置页。").Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(theme.Peek().InkMuted))
		})
	})
}

func TestPluginsDetailDrillDownBreadcrumbAndVisualSnapshots(t *testing.T) {
	app := newNarrowSettingsApp(t)
	app.Settings.SettingsOpen = true
	app.Settings.SettingsSection = state.SecPlugins

	m := locales.In("zh-Hans")
	dark := ui.NewSignal(true)
	host := newNarrowSettingsHost()
	host.Plugins = &PluginSlotsHost{
		Catalog: func(locales.Messages) []stateplugins.PluginOverview {
			return []stateplugins.PluginOverview{
				{
					ID:             "plume.demo-shot",
					Name:           "全局截屏",
					Version:        "1.0.0",
					Desc:           "系统级热键定格截屏、自动选窗、放大镜取色、标注与桌面置顶钉图。",
					Source:         stateplugins.SourceBuiltin,
					Category:       stateplugins.CategoryWorkflow,
					Icon:           icons.Camera,
					Status:         stateplugins.StatusEnabled,
					DesiredEnabled: true,
					Phase:          "ready",
					CanDisable:     true,
					HasSettings:    true,
				},
				{
					ID:             "com.plumeai.codex",
					Name:           "Codex CLI",
					Version:        "0.1.0",
					Desc:           "使用本机 OpenAI Codex 原生 app-server 执行多步编程任务的外部引擎插件。",
					Source:         stateplugins.SourceExternal,
					Origin:         "local",
					Runtime:        "native-bin",
					Status:         stateplugins.StatusEnabled,
					DesiredEnabled: true,
					Phase:          "ready",
					CanDisable:     true,
					HasSettings:    true,
					Capabilities:   []string{"process.stdio", "approval.request", "human.request", "session_store.read", "ui.publish", "settings.write"},
				},
			}
		},
		IsEnabled: func(pluginID string) bool {
			return pluginID == "plume.demo-shot" || pluginID == "com.plumeai.codex"
		},
		HasSettings: func(pluginID string) bool {
			return pluginID == "plume.demo-shot" || pluginID == "com.plumeai.codex"
		},
		BuildSettings: func(pluginID string, _ locales.Messages) {
			switch pluginID {
			case "plume.demo-shot":
				renderDialogStubSettingsCard()
			case "com.plumeai.codex":
				renderDialogCodexSettingsCard()
			}
		},
	}

	tester := ui.NewTester(func() {
		ui.DynamicOn(dark.Get, func(isDark bool) {
			p := theme.Compute(isDark, theme.AccentBlue, 0.5)
			p.Reduced = true
			ui.Current().Root().Style(s.Background(p.Shell))
			BuildSettingsOverlay(app, host)
		})
	}, 1080, 760)
	tester.SetDark(true)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	snapDir := os.Getenv("PLUME_PLUGINS_SNAPSHOT_DIR")
	saveSnap := func(name string) {
		if snapDir == "" {
			return
		}
		if err := os.MkdirAll(snapDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(snapDir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}

	saveSnap("01_dark_plugins_list")

	// 1. 点击「全局截屏」行尾「配置」按钮进入二级详情页，顶部应出现可点击面包屑「插件」与第三段「全局截屏」。
	if err := tester.Click(m.SettingsPluginsConfigure()); err != nil {
		t.Fatalf("点击插件配置按钮失败：%v", err)
	}
	tester.Frame()
	tester.Frame()
	if !tester.HasText("全局快捷键与截图保存位置") || !tester.HasText(m.CommonBack()) {
		t.Fatalf("进入二级详情页后缺少配置主体或返回按钮：%q", tester.Texts())
	}
	if tester.HasText("Codex CLI") {
		t.Fatalf("进入单插件详情页后不应同时渲染其余插件列表：%q", tester.Texts())
	}
	saveSnap("02_dark_builtin_detail")

	// 2. 点击顶部面包屑中的「插件」应退回列表页。
	clickedCrumb := false
	for _, info := range tester.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == m.SettingsNavPlugins() && info.Bounds.Y < 160 {
			tester.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
			clickedCrumb = true
			break
		}
	}
	if !clickedCrumb {
		t.Fatalf("未在顶部栏找到可点击的「%s」面包屑按钮：%#v", m.SettingsNavPlugins(), tester.AccessAll())
	}
	tester.Frame()
	tester.Frame()
	if !tester.HasText("Codex CLI") || tester.HasText("全局快捷键与截图保存位置") {
		t.Fatalf("点击顶部面包屑后应返回插件列表：%q", tester.Texts())
	}

	// 3. 深链进入外部插件详情页，验证展示全量权限签（含第 5/6 项），并支持暗/浅色渲染与 Esc 退回列表。
	OpenPluginSettings(app, host, "com.plumeai.codex")
	tester.Frame()
	tester.Frame()
	if !tester.HasText("Codex 引擎独立配置面板") || !tester.HasText("settings.write") {
		t.Fatalf("外部插件详情页应渲染设置表单与完整权限签：%q", tester.Texts())
	}
	saveSnap("03_dark_external_detail")

	dark.Set(false)
	tester.SetDark(false)
	tester.Frame()
	tester.Frame()
	saveSnap("04_light_external_detail")

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !app.Settings.SettingsOpen || !tester.HasText("全局截屏") || tester.HasText("Codex 引擎独立配置面板") {
		t.Fatalf("详情页按 Escape 应退回插件列表且保持设置弹窗打开：open=%v texts=%q", app.Settings.SettingsOpen, tester.Texts())
	}
	assertCleanDialogInternalSignals(t, tester)
}

func renderFixedPluginSettingsBody(pluginID string) {
	r := theme.Reader()
	ui.Text("contract-settings-body:"+pluginID).Style(
		s.FontSize(theme.FontControl),
		s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
	)
}

func TestFixedPluginSettingsPagesHostEnablement(t *testing.T) {
	cases := []struct {
		name     string
		sec      state.SettingsSectionID
		pluginID string
	}{
		{name: "usage", sec: state.SecUsage, pluginID: "plume.usage"},
		{name: "worktree", sec: state.SecWorktree, pluginID: "plume.worktree"},
		{name: "hosting", sec: state.SecHosting, pluginID: "plume.pull-requests"},
		{name: "browser", sec: state.SecBrowser, pluginID: "plume.browser"},
	}

	m := locales.In("zh-Hans")
	p := theme.Compute(true, theme.AccentBlue, 0.5)
	p.Reduced = true

	renderSection := func(t *testing.T, slots *PluginSlotsHost, sec state.SettingsSectionID) (*view, *ui.Tester) {
		t.Helper()
		app := newNarrowSettingsApp(t)
		app.Settings.SettingsOpen = true
		app.Settings.SettingsSection = sec
		host := newNarrowSettingsHost()
		host.Plugins = slots
		v := newView(app, host)
		tt := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			theme.With(p, func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space16)).Children(func() {
					v.buildExtOrPluginSettingsSection(sec, m)
				})
			})
		}, 760, 480)
		tt.SetDark(true)
		tt.SetLocale("zh-Hans")
		tt.Frame()
		assertCleanDialogInternalSignals(t, tt)
		return v, tt
	}

	for _, tc := range cases {
		t.Run(tc.name+"/host_enabled", func(t *testing.T) {
			slots := &PluginSlotsHost{
				IsEnabled:   func(id string) bool { return id == tc.pluginID },
				HasSettings: func(id string) bool { return id == tc.pluginID },
				BuildSettings: func(id string, _ locales.Messages) {
					renderFixedPluginSettingsBody(id)
				},
			}
			v, tt := renderSection(t, slots, tc.sec)
			if !v.isPluginEnabledForSettings(m, tc.pluginID) {
				t.Fatalf("已启用插件 %q 应识别为启用态", tc.pluginID)
			}
			if !tt.HasText("contract-settings-body:" + tc.pluginID) {
				t.Fatalf("启用态应渲染设置主体，实际 texts=%q", tt.Texts())
			}
			if tt.HasText(m.SettingsPluginDisabledGeneric()) {
				t.Fatalf("启用态不应渲染停用提示，实际 texts=%q", tt.Texts())
			}
		})

		t.Run(tc.name+"/host_disabled", func(t *testing.T) {
			// 刻意令 HasSettings=true，确保由 requireEnabled + isPluginEnabledForSettings 门控拦截。
			slots := &PluginSlotsHost{
				IsEnabled:   func(string) bool { return false },
				HasSettings: func(id string) bool { return id == tc.pluginID },
				BuildSettings: func(id string, _ locales.Messages) {
					renderFixedPluginSettingsBody(id)
				},
			}
			v, tt := renderSection(t, slots, tc.sec)
			if v.isPluginEnabledForSettings(m, tc.pluginID) {
				t.Fatalf("停用插件 %q 不应识别为启用态", tc.pluginID)
			}
			if tt.HasText("contract-settings-body:" + tc.pluginID) {
				t.Fatalf("停用态不得渲染设置主体，实际 texts=%q", tt.Texts())
			}
			if !tt.HasText(m.SettingsPluginDisabledGeneric()) || !tt.HasText(m.SettingsAgentsOpenPlugins()) {
				t.Fatalf("停用态应渲染停用引导卡片与跳转按钮，实际 texts=%q", tt.Texts())
			}
		})

		t.Run(tc.name+"/catalog_enabled", func(t *testing.T) {
			slots := &PluginSlotsHost{
				Catalog: func(locales.Messages) []stateplugins.PluginOverview {
					return []stateplugins.PluginOverview{{
						ID:             tc.pluginID,
						Name:           tc.name,
						Source:         stateplugins.SourceBuiltin,
						Origin:         "builtin",
						Status:         stateplugins.StatusEnabled,
						DesiredEnabled: true,
						Phase:          "ready",
						CanDisable:     true,
						HasSettings:    true,
					}}
				},
				HasSettings: func(id string) bool { return id == tc.pluginID },
				BuildSettings: func(id string, _ locales.Messages) {
					renderFixedPluginSettingsBody(id)
				},
			}
			v, tt := renderSection(t, slots, tc.sec)
			if !v.isPluginEnabledForSettings(m, tc.pluginID) {
				t.Fatalf("目录回退已启用插件 %q 应识别为启用态", tc.pluginID)
			}
			if !tt.HasText("contract-settings-body:" + tc.pluginID) {
				t.Fatalf("目录回退启用态应渲染设置主体，实际 texts=%q", tt.Texts())
			}
		})

		t.Run(tc.name+"/catalog_disabled", func(t *testing.T) {
			slots := &PluginSlotsHost{
				Catalog: func(locales.Messages) []stateplugins.PluginOverview {
					return []stateplugins.PluginOverview{{
						ID:             tc.pluginID,
						Name:           tc.name,
						Source:         stateplugins.SourceBuiltin,
						Origin:         "builtin",
						Status:         stateplugins.StatusDisabled,
						DesiredEnabled: false,
						Phase:          "stopped",
						CanDisable:     true,
						HasSettings:    true,
					}}
				},
				HasSettings: func(id string) bool { return id == tc.pluginID },
				BuildSettings: func(id string, _ locales.Messages) {
					renderFixedPluginSettingsBody(id)
				},
			}
			v, tt := renderSection(t, slots, tc.sec)
			if v.isPluginEnabledForSettings(m, tc.pluginID) {
				t.Fatalf("目录回退停用插件 %q 不应识别为启用态", tc.pluginID)
			}
			if tt.HasText("contract-settings-body:"+tc.pluginID) || !tt.HasText(m.SettingsPluginDisabledGeneric()) {
				t.Fatalf("目录回退停用态应渲染停用引导而非主体，实际 texts=%q", tt.Texts())
			}
		})

		t.Run(tc.name+"/catalog_unavailable", func(t *testing.T) {
			slots := &PluginSlotsHost{
				Catalog: func(locales.Messages) []stateplugins.PluginOverview {
					return []stateplugins.PluginOverview{{
						ID:             tc.pluginID,
						Name:           tc.name,
						Source:         stateplugins.SourceBuiltin,
						Origin:         "builtin",
						Status:         stateplugins.StatusUnavailable,
						DesiredEnabled: true,
						Phase:          "degraded",
						CanDisable:     true,
						HasSettings:    true,
					}}
				},
				HasSettings: func(id string) bool { return id == tc.pluginID },
				BuildSettings: func(id string, _ locales.Messages) {
					renderFixedPluginSettingsBody(id)
				},
			}
			v, tt := renderSection(t, slots, tc.sec)
			if v.isPluginEnabledForSettings(m, tc.pluginID) {
				t.Fatalf("目录回退不可用插件 %q（StatusUnavailable 且 DesiredEnabled=true）不应识别为启用态", tc.pluginID)
			}
			if tt.HasText("contract-settings-body:"+tc.pluginID) || !tt.HasText(m.SettingsPluginDisabledGeneric()) {
				t.Fatalf("目录回退不可用态应回落停用引导而非渲染主体，实际 texts=%q", tt.Texts())
			}
		})
	}
}

func TestPluginSlotsNavEntriesToggleAndSideChatFallback(t *testing.T) {
	app := newNarrowSettingsApp(t)
	app.Settings.SettingsOpen = true
	app.Settings.SettingsSection = state.SettingsSectionID(externalSettingsSectionPrefix + "vendor.custom")

	var toggledID string
	var toggledEnabled bool
	sideEnabled := true
	host := newNarrowSettingsHost()
	host.SideChatDefaultModel = func() (string, bool) { return "openai/gpt-5", sideEnabled }
	host.Plugins = &PluginSlotsHost{
		SettingsNavEntries: func(locales.Messages) []stateplugins.SettingsNavEntry {
			return []stateplugins.SettingsNavEntry{{
				GroupID:   SettingsNavGroups[0].ID,
				SectionID: externalSettingsSectionPrefix + "vendor.custom",
				PluginID:  "vendor.custom",
				Title:     "自定义扩展页",
				Subtitle:  "来自窄契约动态导航",
				Icon:      icons.Puzzle,
			}}
		},
		SetEnabled: func(pluginID string, enabled bool) error {
			toggledID = pluginID
			toggledEnabled = enabled
			if pluginID == "plume.side-chat" {
				sideEnabled = enabled
			}
			return nil
		},
		HasSettings: func(pluginID string) bool {
			return pluginID == "vendor.custom"
		},
		BuildSettings: func(pluginID string, _ locales.Messages) {
			r := theme.Reader()
			ui.Text("dynamic-ext-settings:"+pluginID).Style(
				s.FontSize(theme.FontControl),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
		},
	}

	tester := ui.NewTester(func() {
		p := theme.Compute(true, theme.AccentBlue, 0.5)
		p.Reduced = true
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildSettingsOverlay(app, host)
	}, 1080, 760)
	tester.SetDark(true)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	if !tester.HasText("自定义扩展页") || !tester.HasText("dynamic-ext-settings:vendor.custom") {
		t.Fatalf("动态插件导航项与设置主体未渲染，texts=%q", tester.Texts())
	}
	assertCleanDialogInternalSignals(t, tester)

	// 验证 pluginsHost().SetEnabled 委派至 Host.Plugins.SetEnabled 并同步侧边聊天信号。
	v := newView(app, host)
	if err := v.pluginsHost().SetEnabled("plume.side-chat", false); err != nil {
		t.Fatalf("预期 SetEnabled 成功，实际错误：%v", err)
	}
	if toggledID != "plume.side-chat" || toggledEnabled || app.SettingsSignals().SideChatEnabled.Peek() {
		t.Fatalf("SetEnabled 未透传或未同步侧边聊天信号：id=%q enabled=%v sig=%v",
			toggledID, toggledEnabled, app.SettingsSignals().SideChatEnabled.Peek())
	}

	// 未注入 Plugins 或 SideChat 回调时须安全返回错误/零值且不回退读旧偏好。
	bare := newView(app, &Host{})
	if err := bare.pluginsHost().SetEnabled("plume.side-chat", true); !errors.Is(err, errPluginToggleUnavailable) {
		t.Fatalf("未注入 Plugins.SetEnabled 时应返回 errPluginToggleUnavailable，got=%v", err)
	}
	if gotID, gotOn := bare.sideChatDefaultModelValue(); gotID != "" || gotOn {
		t.Fatalf("未注入 SideChatDefaultModel 时应返回 (\"\", false)，got=(%q, %v)", gotID, gotOn)
	}
	if err := bare.saveSideChatDefaultModel("openai/gpt-5"); err != nil {
		t.Fatalf("未注入 SetSideChatDefaultModel 时应返回 nil，got=%v", err)
	}
}

func TestPluginNativeSettingsChildOverlayGuardBlocksSettingsClose(t *testing.T) {
	cases := []struct {
		sec     state.SettingsSectionID
		wantPID string
	}{
		{sec: state.SecWorktree, wantPID: "plume.worktree"},
		{sec: state.SecUsage, wantPID: "plume.usage"},
		{sec: state.SecAgents, wantPID: "plume.subagents"},
		{sec: state.SecHosting, wantPID: "plume.pull-requests"},
		{sec: state.SecBrowser, wantPID: "plume.browser"},
		{sec: state.SecPlugins, wantPID: ""},
		{sec: state.SettingsSectionID(externalSettingsSectionPrefix + "vendor.custom"), wantPID: "vendor.custom"},
	}
	for _, tc := range cases {
		activeOverlay := true
		var gotPID string
		app := newNarrowSettingsApp(t)
		app.Settings.SettingsOpen = true
		app.Settings.SettingsSection = tc.sec
		host := newNarrowSettingsHost()
		host.Plugins = &PluginSlotsHost{
			HasChildOverlay: func(pluginID string) bool {
				gotPID = pluginID
				return activeOverlay
			},
		}
		if !HasSettingsChildOverlay(app, host) {
			t.Fatalf("section %q 存在原生设置子弹层时 HasSettingsChildOverlay 必须返回 true", tc.sec)
		}
		if gotPID != tc.wantPID {
			t.Fatalf("section %q 查询插件 ID 错误: got=%q want=%q", tc.sec, gotPID, tc.wantPID)
		}
		activeOverlay = false
		if HasSettingsChildOverlay(app, host) {
			t.Fatalf("section %q 子弹层关闭后 HasSettingsChildOverlay 应返回 false", tc.sec)
		}
	}
}

func TestPluginsHostWiresLocalDirectTrustCallbacks(t *testing.T) {
	app := newNarrowSettingsApp(t)

	// 1. 未注入直跑审批/吊销契约时保持 nil，避免详情页渲染不可用按钮。
	bare := newView(app, &Host{Plugins: &PluginSlotsHost{}})
	if bareHost := bare.pluginsHost(); bareHost.ApproveLocalDirect != nil || bareHost.RevokeLocalTrust != nil {
		t.Fatalf("未提供契约时 ApproveLocalDirect/RevokeLocalTrust 应保持 nil")
	}

	// 2. 注入契约后须正确委派并在成功后通知 DomainPlugins 与 DomainSettings；错误透传不吞。
	var approvedID, revokedID string
	wantErr := errors.New("digest changed")
	failApprove := false
	host := &Host{
		Plugins: &PluginSlotsHost{
			ApproveLocalDirect: func(id string) error {
				approvedID = id
				if failApprove {
					return wantErr
				}
				return nil
			},
			RevokeLocalTrust: func(id string) error {
				revokedID = id
				return nil
			},
		},
	}
	v := newView(app, host)
	ph := v.pluginsHost()
	if ph.ApproveLocalDirect == nil || ph.RevokeLocalTrust == nil {
		t.Fatal("已注入直跑审批/吊销契约时 pluginsHost 必须透传两个回调")
	}

	prevPlugins := app.Signals.Signal(kit.DomainPlugins).Peek()
	prevSettings := app.Signals.Signal(kit.DomainSettings).Peek()
	if err := ph.ApproveLocalDirect("vendor.direct"); err != nil {
		t.Fatalf("ApproveLocalDirect unexpected err: %v", err)
	}
	if approvedID != "vendor.direct" || app.Signals.Signal(kit.DomainPlugins).Peek() <= prevPlugins || app.Signals.Signal(kit.DomainSettings).Peek() <= prevSettings {
		t.Fatalf("ApproveLocalDirect 未透传或未刷新信号：id=%q plugins=%d->%d settings=%d->%d",
			approvedID, prevPlugins, app.Signals.Signal(kit.DomainPlugins).Peek(), prevSettings, app.Signals.Signal(kit.DomainSettings).Peek())
	}

	prevPlugins = app.Signals.Signal(kit.DomainPlugins).Peek()
	prevSettings = app.Signals.Signal(kit.DomainSettings).Peek()
	if err := ph.RevokeLocalTrust("vendor.direct"); err != nil {
		t.Fatalf("RevokeLocalTrust unexpected err: %v", err)
	}
	if revokedID != "vendor.direct" || app.Signals.Signal(kit.DomainPlugins).Peek() <= prevPlugins || app.Signals.Signal(kit.DomainSettings).Peek() <= prevSettings {
		t.Fatalf("RevokeLocalTrust 未透传或未刷新信号：id=%q plugins=%d->%d settings=%d->%d",
			revokedID, prevPlugins, app.Signals.Signal(kit.DomainPlugins).Peek(), prevSettings, app.Signals.Signal(kit.DomainSettings).Peek())
	}

	failApprove = true
	if err := ph.ApproveLocalDirect("vendor.direct"); !errors.Is(err, wantErr) {
		t.Fatalf("ApproveLocalDirect 失败时应原样透传错误，got=%v", err)
	}
}
