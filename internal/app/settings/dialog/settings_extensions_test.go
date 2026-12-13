// settings_extensions_test.go 回归验证设置子页宿主接线、默认模型集中管理页（5 项全覆盖）与常规页去重。
package dialog

import (
	"context"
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
	"plume/internal/core/agent"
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

type dialogStubPlugin struct {
	manifest stateplugins.BuiltinManifest
}

func (p *dialogStubPlugin) Manifest() stateplugins.BuiltinManifest  { return p.manifest }
func (p *dialogStubPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *dialogStubPlugin) Deactivate(context.Context) error        { return nil }
func (p *dialogStubPlugin) AgentTools() []agent.Tool                { return nil }
func (p *dialogStubPlugin) AgentHooks() []agent.Hook                { return nil }
func (p *dialogStubPlugin) AllowToolForSession(_, _ string) bool    { return true }
func (p *dialogStubPlugin) BuildSettingsBody(_ locales.Messages) {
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

func TestPluginsDetailDrillDownBreadcrumbAndVisualSnapshots(t *testing.T) {
	reg := stateplugins.NewRegistry()
	if err := reg.Register(&dialogStubPlugin{
		manifest: stateplugins.BuiltinManifest{
			ID:      "plume.demo-shot",
			Version: "1.0.0",
			Name:    func(locales.Messages) string { return "全局截屏" },
			Desc: func(locales.Messages) string {
				return "系统级热键定格截屏、自动选窗、放大镜取色、标注与桌面置顶钉图。"
			},
			Category:       stateplugins.CategoryWorkflow,
			Icon:           icons.Camera,
			DefaultEnabled: true,
			CanDisable:     true,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.ActivateAll(nil); err != nil {
		t.Fatal(err)
	}
	reg.SetExternalProvider(func() []stateplugins.PluginOverview {
		return []stateplugins.PluginOverview{{
			ID:           "com.plumeai.codex",
			Name:         "Codex CLI",
			Version:      "0.1.0",
			Desc:         "使用本机 OpenAI Codex 原生 app-server 执行多步编程任务的外部引擎插件。",
			Source:       stateplugins.SourceExternal,
			Origin:       "local",
			Runtime:      "native-bin",
			Status:       stateplugins.StatusEnabled,
			CanDisable:   true,
			HasSettings:  true,
			Capabilities: []string{"process.stdio", "approval.request", "human.request", "session_store.read", "ui.publish", "settings.write"},
		}}
	})
	_ = reg.RegisterExternalContributor(stateplugins.ExternalContributor{
		ID:          "com.plumeai.codex",
		Contributor: dialogExtSettingsProvider{},
		Enabled:     func() bool { return true },
	})

	app := newNarrowSettingsApp(t)
	app.RT = &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}}
	app.Settings.SettingsOpen = true
	app.Settings.SettingsSection = state.SecPlugins

	m := locales.In("zh-Hans")
	dark := ui.NewSignal(true)
	host := newNarrowSettingsHost()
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

type dialogExtSettingsProvider struct{}

func (dialogExtSettingsProvider) HasPluginSettings(pluginID string) bool {
	return pluginID == "com.plumeai.codex"
}

func (dialogExtSettingsProvider) BuildPluginSettingsBody(_ string) {
	display.Card(display.CardSpec{Key: "ext-codex-card"}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space8)).Children(func() {
			ui.Text("Codex 引擎独立配置面板").Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.Peek().Ink))
			ui.Text("支持完整宽度的原生表单或隔离 HTML 设置页。").Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(theme.Peek().InkMuted))
		})
	})
}

type fixedLegacySettingsStub struct {
	manifest stateplugins.BuiltinManifest
}

func (p *fixedLegacySettingsStub) Manifest() stateplugins.BuiltinManifest  { return p.manifest }
func (p *fixedLegacySettingsStub) Activate(stateplugins.HostContext) error { return nil }
func (p *fixedLegacySettingsStub) Deactivate(context.Context) error        { return nil }
func (p *fixedLegacySettingsStub) BuildSettingsBody(_ locales.Messages) {
	r := theme.Reader()
	ui.Text("legacy-settings-body:"+p.manifest.ID).Style(
		s.FontSize(theme.FontControl),
		s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
	)
}

type fixedContractSettingsProvider struct {
	pluginID string
}

func (p fixedContractSettingsProvider) HasPluginSettings(pluginID string) bool {
	return pluginID == p.pluginID
}

func (p fixedContractSettingsProvider) BuildPluginSettingsBody(pluginID string) {
	r := theme.Reader()
	ui.Text("contract-settings-body:"+pluginID).Style(
		s.FontSize(theme.FontControl),
		s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
	)
}

func TestFixedPluginSettingsPagesContractAndLegacyEnablement(t *testing.T) {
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

	renderSection := func(t *testing.T, reg *stateplugins.Registry, sec state.SettingsSectionID) (*view, *ui.Tester) {
		t.Helper()
		app := newNarrowSettingsApp(t)
		app.RT = &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}}
		app.Settings.SettingsOpen = true
		app.Settings.SettingsSection = sec
		v := newView(app, newNarrowSettingsHost())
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
		t.Run(tc.name+"/contract_enabled", func(t *testing.T) {
			reg := stateplugins.NewRegistry()
			reg.SetExternalProvider(func() []stateplugins.PluginOverview {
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
			})
			_ = reg.RegisterExternalContributor(stateplugins.ExternalContributor{
				ID:          tc.pluginID,
				Contributor: fixedContractSettingsProvider{pluginID: tc.pluginID},
				Enabled:     func() bool { return true },
			})

			v, tt := renderSection(t, reg, tc.sec)
			if reg.IsEnabled(tc.pluginID) {
				t.Fatalf("契约目录插件 %q 不应存在于旧内置注册表", tc.pluginID)
			}
			if !v.isPluginEnabledForSettings(m, tc.pluginID) {
				t.Fatalf("契约目录已启用插件 %q 应识别为启用态", tc.pluginID)
			}
			if !tt.HasText("contract-settings-body:" + tc.pluginID) {
				t.Fatalf("契约目录启用态应渲染设置主体，实际 texts=%q", tt.Texts())
			}
			if tt.HasText(m.SettingsPluginDisabledGeneric()) {
				t.Fatalf("契约目录启用态不应渲染停用提示，实际 texts=%q", tt.Texts())
			}
		})

		t.Run(tc.name+"/contract_disabled", func(t *testing.T) {
			reg := stateplugins.NewRegistry()
			reg.SetExternalProvider(func() []stateplugins.PluginOverview {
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
			})
			// 刻意保留外部设置提供者返回 HasPluginSettings=true，确保由 requireEnabled + isPluginEnabledForSettings 门控拦截。
			_ = reg.RegisterExternalContributor(stateplugins.ExternalContributor{
				ID:          tc.pluginID,
				Contributor: fixedContractSettingsProvider{pluginID: tc.pluginID},
				Enabled:     func() bool { return true },
			})

			v, tt := renderSection(t, reg, tc.sec)
			if v.isPluginEnabledForSettings(m, tc.pluginID) {
				t.Fatalf("契约目录停用插件 %q 不应识别为启用态", tc.pluginID)
			}
			if tt.HasText("contract-settings-body:" + tc.pluginID) {
				t.Fatalf("契约目录停用态不得渲染设置主体，实际 texts=%q", tt.Texts())
			}
			if !tt.HasText(m.SettingsPluginDisabledGeneric()) || !tt.HasText(m.SettingsAgentsOpenPlugins()) {
				t.Fatalf("契约目录停用态应渲染停用引导卡片与跳转按钮，实际 texts=%q", tt.Texts())
			}
		})

		t.Run(tc.name+"/contract_unavailable", func(t *testing.T) {
			reg := stateplugins.NewRegistry()
			reg.SetExternalProvider(func() []stateplugins.PluginOverview {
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
			})
			_ = reg.RegisterExternalContributor(stateplugins.ExternalContributor{
				ID:          tc.pluginID,
				Contributor: fixedContractSettingsProvider{pluginID: tc.pluginID},
				Enabled:     func() bool { return true },
			})

			v, tt := renderSection(t, reg, tc.sec)
			if v.isPluginEnabledForSettings(m, tc.pluginID) {
				t.Fatalf("契约目录不可用插件 %q（StatusUnavailable 且 DesiredEnabled=true）不应识别为启用态", tc.pluginID)
			}
			if tt.HasText("contract-settings-body:"+tc.pluginID) || !tt.HasText(m.SettingsPluginDisabledGeneric()) {
				t.Fatalf("契约目录不可用态应回落停用引导而非渲染主体，实际 texts=%q", tt.Texts())
			}
		})

		t.Run(tc.name+"/legacy_enabled", func(t *testing.T) {
			reg := stateplugins.NewRegistry()
			if err := reg.Register(&fixedLegacySettingsStub{
				manifest: stateplugins.BuiltinManifest{
					ID:             tc.pluginID,
					Version:        "1.0.0",
					DefaultEnabled: true,
					CanDisable:     true,
				},
			}); err != nil {
				t.Fatal(err)
			}
			if err := reg.ActivateAll(nil); err != nil {
				t.Fatal(err)
			}

			v, tt := renderSection(t, reg, tc.sec)
			if !v.isPluginEnabledForSettings(m, tc.pluginID) {
				t.Fatalf("旧注册表启用插件 %q 应识别为启用态", tc.pluginID)
			}
			if !tt.HasText("legacy-settings-body:" + tc.pluginID) {
				t.Fatalf("旧注册表启用态应渲染设置主体，实际 texts=%q", tt.Texts())
			}
			if tt.HasText(m.SettingsPluginDisabledGeneric()) {
				t.Fatalf("旧注册表启用态不应渲染停用提示，实际 texts=%q", tt.Texts())
			}
		})

		t.Run(tc.name+"/legacy_disabled", func(t *testing.T) {
			reg := stateplugins.NewRegistry()
			if err := reg.Register(&fixedLegacySettingsStub{
				manifest: stateplugins.BuiltinManifest{
					ID:             tc.pluginID,
					Version:        "1.0.0",
					DefaultEnabled: true,
					CanDisable:     true,
				},
			}); err != nil {
				t.Fatal(err)
			}
			if err := reg.ActivateAll(nil); err != nil {
				t.Fatal(err)
			}
			if err := reg.SetEnabled(tc.pluginID, false, nil); err != nil {
				t.Fatal(err)
			}

			v, tt := renderSection(t, reg, tc.sec)
			if v.isPluginEnabledForSettings(m, tc.pluginID) {
				t.Fatalf("旧注册表停用插件 %q 不应识别为启用态", tc.pluginID)
			}
			if tt.HasText("legacy-settings-body:" + tc.pluginID) {
				t.Fatalf("旧注册表停用态不得渲染设置主体，实际 texts=%q", tt.Texts())
			}
			if !tt.HasText(m.SettingsPluginDisabledGeneric()) || !tt.HasText(m.SettingsAgentsOpenPlugins()) {
				t.Fatalf("旧注册表停用态应渲染停用引导卡片与跳转按钮，实际 texts=%q", tt.Texts())
			}
		})
	}
}
