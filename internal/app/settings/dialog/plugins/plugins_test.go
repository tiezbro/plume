// plugins_test.go 使用 ui.NewTester 无头验证「设置 › 插件」页的内置+外部列表展示、二级配置详情页、热启停开关、空态与亮暗主题渲染。
package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type testTool struct{ name string }

func (t testTool) Definition() llm.ToolDefinition { return llm.ToolDefinition{Name: t.name} }
func (t testTool) ReadOnly() bool                 { return true }
func (t testTool) Execute(_ context.Context, _ *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{}
}

type testPlugin struct {
	manifest     stateplugins.BuiltinManifest
	tools        []agent.Tool
	settingsText string
	failActivate error
}

func (p *testPlugin) Manifest() stateplugins.BuiltinManifest { return p.manifest }
func (p *testPlugin) Activate(_ stateplugins.HostContext) error {
	return p.failActivate
}
func (p *testPlugin) Deactivate(_ context.Context) error   { return nil }
func (p *testPlugin) AgentTools() []agent.Tool             { return p.tools }
func (p *testPlugin) AgentHooks() []agent.Hook             { return nil }
func (p *testPlugin) AllowToolForSession(_, _ string) bool { return true }

type configurableTestPlugin struct {
	testPlugin
}

func (p *configurableTestPlugin) BuildSettingsBody(_ locales.Messages) {
	ui.Text(p.settingsText).Key("stub-settings-body-"+p.manifest.ID).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.Peek().Ink))
}

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现视图/绑定内写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func TestPluginsSettingsPageRenderToggleSettingsAndThemes(t *testing.T) {
	reg := stateplugins.NewRegistry()
	pSplit := &configurableTestPlugin{
		testPlugin: testPlugin{
			manifest: stateplugins.BuiltinManifest{
				ID:             "plume.sample-workspace",
				Version:        "1.0.0",
				Name:           func(locales.Messages) string { return "双会话分屏" },
				Desc:           func(locales.Messages) string { return "并排打开两个独立会话窗格" },
				Category:       stateplugins.CategoryWorkspace,
				Icon:           icons.Columns,
				DefaultEnabled: true,
				CanDisable:     true,
			},
			tools:        []agent.Tool{testTool{name: "split_open"}, testTool{name: "split_swap"}},
			settingsText: "分屏默认比例配置表单",
		},
	}
	pCore := &testPlugin{
		manifest: stateplugins.BuiltinManifest{
			ID:             "plume.core-guard",
			Version:        "1.0.0",
			Name:           func(locales.Messages) string { return "核心安全底座" },
			Desc:           func(locales.Messages) string { return "不可停用的内置能力" },
			Category:       stateplugins.CategoryExtension,
			DefaultEnabled: true,
			CanDisable:     false,
		},
	}
	if err := reg.Register(pSplit); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(pCore); err != nil {
		t.Fatal(err)
	}
	if err := reg.ActivateAll(nil); err != nil {
		t.Fatal(err)
	}
	extReadyEnabled := true
	var extToggleErr error
	var extToggles []string
	reg.SetExternalToggle(func(id string, enabled bool) error {
		if extToggleErr != nil {
			return extToggleErr
		}
		if id == "vendor.ext-ready" {
			extReadyEnabled = enabled
		}
		state := "off"
		if enabled {
			state = "on"
		}
		extToggles = append(extToggles, id+":"+state)
		return nil
	})
	reg.SetExternalProvider(func() []stateplugins.PluginOverview {
		readyStatus := stateplugins.StatusDisabled
		readyPhase := "stopped"
		if extReadyEnabled {
			readyStatus = stateplugins.StatusEnabled
			readyPhase = "ready"
		}
		return []stateplugins.PluginOverview{
			{
				ID:           "vendor.ext-denied",
				Name:         "External Sandbox Tool",
				Version:      "0.9.0",
				Source:       stateplugins.SourceExternal,
				Origin:       "market",
				Runtime:      "native-bin",
				Status:       stateplugins.StatusUnavailable,
				Phase:        "faulted",
				Reason:       "isolation_unavailable: sandbox disabled",
				ToolCount:    1,
				Capabilities: []string{"workspace.read"},
			},
			{
				ID:             "vendor.ext-ready",
				Name:           "External Ready Tool",
				Version:        "1.2.0",
				Source:         stateplugins.SourceExternal,
				Origin:         "local",
				Runtime:        "node",
				Status:         readyStatus,
				DesiredEnabled: extReadyEnabled,
				Phase:          readyPhase,
				CanDisable:     true,
				ToolCount:      3,
				Capabilities:   []string{"workspace.read", "workspace.write", "net.fetch", "store.read", "ui.publish", "model.complete"},
			},
		}
	})

	pref := prefs.Preferences{}
	st := NewState()
	m := locales.In("zh-Hans")
	dark := ui.NewSignal(false)
	toggleCalls := 0
	var openedDetails []string
	closedDetails := 0

	host := Host{
		Reduced: true,
		Catalog: reg.Catalog,
		SetEnabled: func(pluginID string, enabled bool) error {
			toggleCalls++
			if err := reg.SetEnabled(pluginID, enabled, nil); err != nil {
				return err
			}
			pref.SetPluginEnabled(pluginID, enabled)
			return nil
		},
		BuildSettingsBody: func(pluginID string, msg locales.Messages) bool {
			sc := reg.SettingsContributorFor(pluginID)
			if sc == nil {
				return false
			}
			sc.BuildSettingsBody(msg)
			return true
		},
		OnOpenDetail: func(pluginID string) {
			openedDetails = append(openedDetails, pluginID)
		},
		OnCloseDetail: func() {
			closedDetails++
		},
	}

	tester := ui.NewTester(func() {
		ui.DynamicOn(dark.Get, func(isDark bool) {
			p := theme.Compute(isDark, s.Hex("#3B82F6"), 0)
			theme.With(p, func() {
				ui.ScrollView().Key("test-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					BuildPage(m, st, host)
				})
			})
		})
	}, 760, 860)

	// 1. 首帧验证内置+外部列表、状态、运行时/来源/权限摘要徽标与 isolation_unavailable 原因徽标，且不再展示只读硬编码。
	tester.Frame()
	for _, want := range []string{
		m.SettingsPluginsTitle(),
		m.SettingsPluginsSectionBuiltin(),
		m.SettingsPluginsSectionExternal(),
		"双会话分屏",
		"核心安全底座",
		m.SettingsPluginsAlwaysOn(),
		m.SettingsPluginsToolCount(2),
		"External Sandbox Tool",
		"Native",
		"market",
		"isolation_unavailable",
		m.SettingsPluginsReasonIsolation(),
		"External Ready Tool",
		"Node",
		"local",
		"workspace.read",
		"workspace.write",
		"net.fetch",
		"store.read",
		"+2",
	} {
		if !tester.HasText(want) {
			t.Fatalf("插件设置页缺少预期文本 %q，实际文本：%q", want, tester.Texts())
		}
	}
	if tester.HasText("只读") || tester.HasText("Read-only") {
		t.Fatalf("外部插件行不应再展示静态只读徽标，实际文本：%q", tester.Texts())
	}
	if tester.HasText("ui.publish") || tester.HasText("model.complete") {
		t.Fatalf("权限摘要应最多展示前 4 项并以 +N 折叠溢出，实际文本：%q", tester.Texts())
	}

	// 2. 点击「配置」进入单插件二级配置详情页，隐藏列表项；点击「返回」退回插件列表。
	if tester.HasText("分屏默认比例配置表单") {
		t.Fatal("列表页不应渲染插件专属配置表单")
	}
	if err := tester.Click(m.SettingsPluginsConfigure()); err != nil {
		t.Fatalf("点击配置按钮失败: %v", err)
	}
	tester.Frame()
	if !st.InDetail() || st.SelectedID() != "plume.sample-workspace" || len(openedDetails) != 1 || openedDetails[0] != "plume.sample-workspace" {
		t.Fatalf("进入详情页状态异常: selected=%q opened=%v", st.SelectedID(), openedDetails)
	}
	if !tester.HasText("分屏默认比例配置表单") || !tester.HasText(m.SettingsPluginsConfigTitle()) || !tester.HasText(m.CommonBack()) {
		t.Fatalf("进入二级详情页后应渲染返回按钮与 SettingsContributor 内容，实际文本：%q", tester.Texts())
	}
	if tester.HasText("核心安全底座") || tester.HasText("External Sandbox Tool") {
		t.Fatalf("二级详情页不应同时保留其他插件列表行，实际文本：%q", tester.Texts())
	}

	// 2b. 在详情页内停用内置插件，应展示停用提示而非空白；重新启用后恢复配置表单。
	switchLabel := m.SettingsPluginsToggleLabel("双会话分屏")
	if err := tester.Click(switchLabel); err != nil {
		t.Fatalf("详情页点击内置插件开关失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.SettingsPluginDisabledGeneric()) || tester.HasText("分屏默认比例配置表单") {
		t.Fatalf("详情页停用内置插件后应显示停用提示并隐藏表单，实际文本：%q", tester.Texts())
	}
	if err := tester.Click(switchLabel); err != nil {
		t.Fatalf("详情页重新启用内置插件失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText("分屏默认比例配置表单") {
		t.Fatalf("详情页重新启用后应恢复渲染插件配置表单，实际文本：%q", tester.Texts())
	}

	if err := tester.Click(m.CommonBack()); err != nil {
		t.Fatalf("点击返回按钮失败: %v", err)
	}
	tester.Frame()
	if st.InDetail() || closedDetails != 1 || tester.HasText("分屏默认比例配置表单") || !tester.HasText("核心安全底座") {
		t.Fatalf("返回列表页失败: inDetail=%v closed=%d texts=%q", st.InDetail(), closedDetails, tester.Texts())
	}
	toggleCalls = 0

	// 3. 点击开关热停用内置插件，验证状态、偏好同步；再点击重新启用。
	if err := tester.Click(switchLabel); err != nil {
		t.Fatalf("点击内置插件开关失败: %v", err)
	}
	tester.Frame()
	if toggleCalls != 1 || reg.IsEnabled("plume.sample-workspace") || pref.PluginEnabled("plume.sample-workspace", true) {
		t.Fatalf("停用后注册表与偏好应同步为 false: calls=%d enabled=%v pref=%v",
			toggleCalls, reg.IsEnabled("plume.sample-workspace"), pref.PluginEnabled("plume.sample-workspace", true))
	}

	// 模拟重新启用失败：展示内联错误横幅。
	pSplit.failActivate = errors.New("backend missing")
	if err := tester.Click(switchLabel); err != nil {
		t.Fatalf("再次点击开关失败: %v", err)
	}
	tester.Frame()
	if st.Error == "" || !tester.HasText("backend missing") {
		t.Fatalf("启用失败应内联展示错误横幅，st.Error=%q texts=%q", st.Error, tester.Texts())
	}

	// 恢复后再次点击开关启用成功，错误清空。
	pSplit.failActivate = nil
	if err := tester.Click(switchLabel); err != nil {
		t.Fatalf("恢复后点击开关失败: %v", err)
	}
	tester.Frame()
	if !reg.IsEnabled("plume.sample-workspace") || !pref.PluginEnabled("plume.sample-workspace", false) || st.Error != "" {
		t.Fatalf("恢复启用失败: enabled=%v pref=%v err=%q", reg.IsEnabled("plume.sample-workspace"), pref.PluginEnabled("plume.sample-workspace", false), st.Error)
	}

	// 4. 点击外部插件开关：验证触发 host.SetEnabled、委托外部切换并支持失败报错与恢复。
	extSwitchLabel := m.SettingsPluginsToggleLabel("External Ready Tool")
	if err := tester.Click(extSwitchLabel); err != nil {
		t.Fatalf("点击外部插件开关失败: %v", err)
	}
	tester.Frame()
	if extReadyEnabled || pref.PluginEnabled("vendor.ext-ready", true) || len(extToggles) != 1 || extToggles[0] != "vendor.ext-ready:off" {
		t.Fatalf("外部插件停用未生效: enabled=%v pref=%v toggles=%v", extReadyEnabled, pref.PluginEnabled("vendor.ext-ready", true), extToggles)
	}
	extToggleErr = errors.New("quota_exceeded")
	if err := tester.Click(extSwitchLabel); err != nil {
		t.Fatalf("点击外部插件重试开关失败: %v", err)
	}
	tester.Frame()
	if st.Error == "" || !tester.HasText("quota_exceeded") {
		t.Fatalf("外部插件启用失败应写入 st.Error 并展示横幅，st.Error=%q texts=%q", st.Error, tester.Texts())
	}
	extToggleErr = nil
	if err := tester.Click(extSwitchLabel); err != nil {
		t.Fatalf("外部插件恢复点击开关失败: %v", err)
	}
	tester.Frame()
	if !extReadyEnabled || st.Error != "" || len(extToggles) != 2 || extToggles[1] != "vendor.ext-ready:on" {
		t.Fatalf("外部插件恢复启用失败: enabled=%v err=%q toggles=%v", extReadyEnabled, st.Error, extToggles)
	}

	// 5. 外部通过 OpenDetail / CloseDetail / Notify 同步二级详情态与切暗色主题多帧渲染无 panic，且零响应式缺陷。
	st.OpenDetail("plume.sample-workspace")
	tester.Frame()
	if !tester.HasText("分屏默认比例配置表单") {
		t.Fatalf("OpenDetail 应响应式切换至二级配置详情页，实际文本：%q", tester.Texts())
	}
	st.CloseDetail()
	tester.Frame()
	if tester.HasText("分屏默认比例配置表单") {
		t.Fatal("CloseDetail 应响应式返回插件列表页")
	}

	dark.Set(true)
	tester.Frame()
	tester.Frame()
	dark.Set(false)
	tester.Frame()
	assertNoReactiveIssues(t, tester)
}

func TestPluginsSettingsExternalDiagnosticsAndInlineSettings(t *testing.T) {
	st := NewState()
	m := locales.In("zh-Hans")
	var toggledID string
	var toggledVal bool
	host := Host{
		Reduced: true,
		Catalog: func(locales.Messages) []stateplugins.PluginOverview {
			return []stateplugins.PluginOverview{
				{
					ID:           "vendor.dep-missing",
					Name:         "Dep Missing Plugin",
					Version:      "2.0.0",
					Source:       stateplugins.SourceExternal,
					Origin:       "market",
					Runtime:      "node",
					Status:       stateplugins.StatusUnavailable,
					Reason:       "dependency_missing: auth.service",
					CanDisable:   true,
					HasSettings:  true,
					ToolCount:    1,
					Capabilities: []string{"settings.read", "store.read", "net.fetch", "workspace.read", "ui.publish"},
				},
				{
					ID:      "vendor.quota-hit",
					Name:    "Quota Plugin",
					Version: "2.1.0",
					Source:  stateplugins.SourceExternal,
					Origin:  "env",
					Runtime: "native-bin",
					Status:  stateplugins.StatusUnavailable,
					Reason:  "quota_exceeded",
				},
				{
					ID:                "vendor.local-pending",
					Name:              "Local Pending Plugin",
					Version:           "0.1.0",
					Source:            stateplugins.SourceExternal,
					Origin:            "env",
					Runtime:           "node",
					LocalTrustPending: true,
					Status:            stateplugins.StatusUnavailable,
					Reason:            "untrusted: local_approval_required",
				},
				{
					ID:                "vendor.local-changed",
					Name:              "Local Changed Plugin",
					Version:           "0.2.0",
					Source:            stateplugins.SourceExternal,
					Origin:            "env",
					Runtime:           "native-bin",
					LocalTrustPending: true,
					Status:            stateplugins.StatusUnavailable,
					Reason:            "untrusted: local_digest_changed",
				},
			}
		},
		SetEnabled: func(pluginID string, enabled bool) error {
			toggledID = pluginID
			toggledVal = enabled
			return nil
		},
		BuildSettingsBody: func(pluginID string, _ locales.Messages) bool {
			ui.Text("外部插件内联设置表单").Key("ext-settings-body-"+pluginID).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.Peek().Ink))
			return true
		},
	}

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#3B82F6"), 0)
		theme.With(p, func() {
			ui.ScrollView().Key("ext-diag-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				BuildPage(m, st, host)
			})
		})
	}, 780, 960)

	tester.Frame()
	for _, want := range []string{
		"dependency_missing",
		"auth.service",
		"quota_exceeded",
		"local_approval_required",
		"local_digest_changed",
		"env",
		"Node",
		"Native",
		"settings.read",
		"store.read",
	} {
		if !tester.HasText(want) {
			t.Fatalf("外部诊断与元数据缺少 %q，实际文本：%q", want, tester.Texts())
		}
	}
	if tester.HasText("只读") || tester.HasText("Read-only") {
		t.Fatalf("外部插件行不应出现只读徽标，实际文本：%q", tester.Texts())
	}

	// 验证外部插件点击「配置」进入二级详情页：渲染完整权限签与配置表单，点击返回退回列表。
	if tester.HasText("ui.publish") {
		t.Fatalf("列表页权限摘要应截断第 5 项权限，实际文本：%q", tester.Texts())
	}
	if err := tester.Click(m.SettingsPluginsConfigure()); err != nil {
		t.Fatalf("点击外部插件配置按钮失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText("外部插件内联设置表单") || !tester.HasText("ui.publish") || !tester.HasText("auth.service") {
		t.Fatalf("外部插件二级详情页应渲染设置表单、完整权限签与诊断信息，实际文本：%q", tester.Texts())
	}
	if err := tester.Click(m.CommonBack()); err != nil {
		t.Fatalf("点击外部插件详情返回失败: %v", err)
	}
	tester.Frame()
	if tester.HasText("外部插件内联设置表单") || !tester.HasText("Quota Plugin") {
		t.Fatalf("返回列表后应隐藏详情表单并恢复列表，实际文本：%q", tester.Texts())
	}

	// 验证选中了不存在的插件 ID 时自动回退回列表页。
	st.OpenDetail("vendor.removed")
	tester.Frame()
	if st.InDetail() || !tester.HasText("Quota Plugin") {
		t.Fatalf("不存在的插件 ID 应自动回退至列表页: selected=%q texts=%q", st.SelectedID(), tester.Texts())
	}

	// 验证外部插件开关点击调用 host.SetEnabled。
	if err := tester.Click(m.SettingsPluginsToggleLabel("Dep Missing Plugin")); err != nil {
		t.Fatalf("点击外部插件开关失败: %v", err)
	}
	tester.Frame()
	if toggledID != "vendor.dep-missing" || !toggledVal {
		t.Fatalf("期望触发 vendor.dep-missing enabled=true，实际 id=%q enabled=%v", toggledID, toggledVal)
	}
	assertNoReactiveIssues(t, tester)
}

func TestPluginsSettingsPageEmptyExternalAndEnglish(t *testing.T) {
	st := NewState()
	m := locales.In("en")
	host := Host{
		Reduced: true,
		Catalog: func(locales.Messages) []stateplugins.PluginOverview { return nil },
	}
	tester := ui.NewTester(func() {
		p := theme.Compute(true, s.Hex("#3B82F6"), 0)
		theme.With(p, func() {
			BuildPage(m, st, host)
		})
	}, 720, 600)

	tester.Frame()
	for _, want := range []string{
		m.SettingsPluginsSectionBuiltin(),
		m.SettingsPluginsSectionExternal(),
		m.SettingsPluginsEmptyBuiltin(),
		m.SettingsPluginsEmptyExternal(),
	} {
		if !tester.HasText(want) {
			t.Fatalf("英文空态插件页缺少 %q，实际文本：%q", want, tester.Texts())
		}
	}
	assertNoReactiveIssues(t, tester)
}

func TestPluginsSettingsExternalEngineProbeRowDetailAndErrors(t *testing.T) {
	st := NewState()
	m := locales.In("zh-Hans")
	dark := ui.NewSignal(false)

	status := "idle"
	modelCount := 0
	cmdCount := 0
	fromCache := true
	lastErr := ""
	probeCalls := 0
	var nextErr error
	var pendingDone func(error)
	deferMode := false

	host := Host{
		Reduced: true,
		Catalog: func(locales.Messages) []stateplugins.PluginOverview {
			return []stateplugins.PluginOverview{{
				ID:             "com.plume.codex",
				Name:           "Codex Plugin",
				Version:        "1.0.0",
				Source:         stateplugins.SourceExternal,
				Origin:         "local",
				Runtime:        "node",
				Status:         stateplugins.StatusEnabled,
				DesiredEnabled: true,
				Phase:          "ready",
				CanDisable:     true,
				HasSettings:    true,
				Engines: []stateplugins.PluginEngineOverview{{
					AgentID:      "codex",
					EngineID:     "codex",
					DisplayName:  "Codex CLI",
					ModelMode:    "own_models",
					Status:       status,
					ModelCount:   modelCount,
					CommandCount: cmdCount,
					FromCache:    fromCache,
					LastError:    lastErr,
					Refresh: func(onDone func(error)) {
						probeCalls++
						if deferMode {
							pendingDone = onDone
							return
						}
						err := nextErr
						if err != nil {
							status = "error"
							lastErr = err.Error()
						} else {
							status = "ready"
							modelCount = 3
							cmdCount = 4
							fromCache = false
							lastErr = ""
						}
						if onDone != nil {
							onDone(err)
						}
					},
				}},
			}}
		},
		BuildSettingsBody: func(pluginID string, _ locales.Messages) bool {
			ui.Text("Codex 插件配置区").Key("codex-cfg-"+pluginID).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.Peek().Ink))
			return true
		},
	}

	tester := ui.NewTester(func() {
		ui.DynamicOn(dark.Get, func(isDark bool) {
			p := theme.Compute(isDark, s.Hex("#3B82F6"), 0)
			theme.With(p, func() {
				ui.ScrollView().Key("engine-probe-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					BuildPage(m, st, host)
				})
			})
		})
	}, 780, 860)

	// 1. 列表页首帧渲染引擎摘要与「重新探测 CLI 与模型」按钮。
	tester.Frame()
	for _, want := range []string{
		m.SettingsPluginsEngineStatusIdle(),
		m.SettingsPluginsEngineModelCount(0),
		m.SettingsPluginsEngineCommandCount(0),
		m.SettingsPluginsEngineCachedBadge(),
		m.SettingsPluginsEngineProbe(),
	} {
		if !tester.HasText(want) {
			t.Fatalf("外部引擎插件行缺少预期文本 %q，实际：%q", want, tester.Texts())
		}
	}

	// 2. 点击强刷探测且后端报错：真实错误直接展示在 UI 横幅，绝不吞错。
	nextErr = errors.New("codex binary not found in PATH")
	if err := tester.Click(m.SettingsPluginsEngineProbe()); err != nil {
		t.Fatalf("点击列表行强刷探测按钮失败：%v", err)
	}
	tester.Frame()
	if probeCalls != 1 {
		t.Fatalf("期望调用 1 次 Refresh，实际 %d", probeCalls)
	}
	if !tester.HasText(m.SettingsPluginsEngineStatusError()) || !tester.HasText("codex binary not found in PATH") {
		t.Fatalf("探测报错必须直接展示失败状态与真实错误信息，实际：%q", tester.Texts())
	}

	// 3. 异步探测进行中按钮切换为「正在探测…」，完成后刷新模型/命令数并清除错误。
	deferMode = true
	nextErr = nil
	if err := tester.Click(m.SettingsPluginsEngineProbe()); err != nil {
		t.Fatalf("再次点击强刷探测按钮失败：%v", err)
	}
	tester.Frame()
	if !tester.HasText(m.SettingsPluginsEngineProbing()) {
		t.Fatalf("异步探测进行中应显示 %q，实际：%q", m.SettingsPluginsEngineProbing(), tester.Texts())
	}
	status = "ready"
	modelCount = 3
	cmdCount = 4
	fromCache = false
	lastErr = ""
	pendingDone(nil)
	tester.Frame()
	for _, want := range []string{
		m.SettingsPluginsEngineStatusReady(),
		m.SettingsPluginsEngineModelCount(3),
		m.SettingsPluginsEngineCommandCount(4),
	} {
		if !tester.HasText(want) {
			t.Fatalf("探测成功后缺少预期更新文本 %q，实际：%q", want, tester.Texts())
		}
	}
	if tester.HasText("codex binary not found in PATH") {
		t.Fatalf("探测成功后旧错误应清除，实际：%q", tester.Texts())
	}

	// 4. 进入插件二级详情页，校验引擎探测区块、错误回显与暗黑主题切换无响应式缺陷。
	deferMode = false
	if err := tester.Click(m.SettingsPluginsConfigure()); err != nil {
		t.Fatalf("进入外部引擎插件详情页失败：%v", err)
	}
	tester.Frame()
	for _, want := range []string{
		m.SettingsPluginsEngineTitle(),
		"Codex CLI",
		m.SettingsPluginsEngineModelCount(3),
		m.SettingsPluginsEngineCommandCount(4),
		m.SettingsPluginsEngineProbe(),
	} {
		if !tester.HasText(want) {
			t.Fatalf("插件详情页缺少引擎摘要文本 %q，实际：%q", want, tester.Texts())
		}
	}
	nextErr = errors.New("cli handshake timeout")
	if err := tester.Click(m.SettingsPluginsEngineProbe()); err != nil {
		t.Fatalf("点击详情页强刷探测按钮失败：%v", err)
	}
	tester.Frame()
	if !tester.HasText("cli handshake timeout") {
		t.Fatalf("详情页探测失败应直接展示真实错误，实际：%q", tester.Texts())
	}

	dark.Set(true)
	tester.Frame()
	dark.Set(false)
	tester.Frame()
	assertNoReactiveIssues(t, tester)
}

func TestPluginsSettingsMarketAutoUpdateSwitch(t *testing.T) {
	m := locales.In("zh-Hans")
	autoUpdate := true
	var calls []bool
	st := &State{}
	host := Host{
		Reduced: true,
		Catalog: func(locales.Messages) []stateplugins.PluginOverview { return nil },
		MarketAutoUpdateEnabled: func() bool {
			return autoUpdate
		},
		OnToggleMarketAutoUpdate: func(on bool) {
			autoUpdate = on
			calls = append(calls, on)
		},
	}

	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			BuildPage(m, st, host)
		})
	}, 900, 600)
	tester.Frame()

	if !tester.HasText(m.SettingsPluginsAutoUpdateTitle()) || !tester.HasText(m.SettingsPluginsAutoUpdateDetail()) {
		t.Fatalf("设置 › 插件页应渲染外部扩展自动更新开关行，texts=%v", tester.Texts())
	}
	if err := tester.Click(m.SettingsPluginsAutoUpdateTitle()); err != nil {
		t.Fatalf("点击自动更新开关失败：%v", err)
	}
	tester.Frame()
	if autoUpdate || len(calls) != 1 || calls[0] {
		t.Fatalf("点击自动更新开关应置为 false，autoUpdate=%v calls=%v", autoUpdate, calls)
	}

	// 外部同步回开启态后 Notify 应驱动开关复原且无响应式问题。
	autoUpdate = true
	st.Notify()
	tester.Frame()
	if err := tester.Click(m.SettingsPluginsAutoUpdateTitle()); err != nil {
		t.Fatalf("再次点击自动更新开关失败：%v", err)
	}
	tester.Frame()
	if autoUpdate || len(calls) != 2 || calls[1] {
		t.Fatalf("外部同步后再次点击应再次关闭，autoUpdate=%v calls=%v", autoUpdate, calls)
	}
	assertNoReactiveIssues(t, tester)
}

func TestPluginsSettingsDesiredEnabledFaultedSwitchStaysOn(t *testing.T) {
	m := locales.In("zh-Hans")

	// 1. 验证全部 5 个运行阶段的徽章文案与语义色映射。
	badgeCases := []struct {
		name     string
		item     stateplugins.PluginOverview
		wantText string
		wantTone display.BadgeTone
	}{
		{"ready", stateplugins.PluginOverview{DesiredEnabled: true, Phase: "ready"}, m.SettingsPluginsStatusEnabled(), display.BadgeSuccess},
		{"starting", stateplugins.PluginOverview{DesiredEnabled: true, Phase: "starting"}, m.ExtStateConnecting(), display.BadgeInfo},
		{"stopped-desired-on", stateplugins.PluginOverview{DesiredEnabled: true, Phase: "stopped"}, m.ToolStatusStopped(), display.BadgeNeutral},
		{"stopped-desired-off", stateplugins.PluginOverview{DesiredEnabled: false, Phase: "stopped"}, m.SettingsPluginsStatusDisabled(), display.BadgeNeutral},
		{"degraded", stateplugins.PluginOverview{DesiredEnabled: true, Phase: "degraded"}, m.SettingsPluginsStatusUnavailable(), display.BadgeWarning},
		{"faulted", stateplugins.PluginOverview{DesiredEnabled: true, Phase: "faulted"}, m.ExtMarketStatusLoadFailed(), display.BadgeDanger},
		{"faulted-pending-trust", stateplugins.PluginOverview{DesiredEnabled: true, Phase: "faulted", LocalTrustPending: true}, m.ExtMarketStatusPendingTrust(), display.BadgeWarning},
	}
	for _, tc := range badgeCases {
		gotText, gotTone := pluginPhaseBadge(tc.item, m)
		if gotText != tc.wantText || gotTone != tc.wantTone {
			t.Fatalf("pluginPhaseBadge(%s) = (%q, %v), want (%q, %v)", tc.name, gotText, gotTone, tc.wantText, tc.wantTone)
		}
	}

	// 2. 验证 DesiredEnabled=true 且 Phase="faulted" 时开关保持开启、呈现故障徽章与诊断原因，且不因 Status=unavailable 误翻关闭。
	st := NewState()
	curDesired := true
	curPhase := "starting"
	curReason := ""
	var toggleEvents []bool
	host := Host{
		Reduced: true,
		Catalog: func(locales.Messages) []stateplugins.PluginOverview {
			return []stateplugins.PluginOverview{{
				ID:             "vendor.faulty",
				Name:           "Faulty Worker",
				Version:        "1.0.0",
				Source:         stateplugins.SourceExternal,
				Origin:         "local",
				Runtime:        "native-bin",
				Status:         stateplugins.StatusUnavailable,
				DesiredEnabled: curDesired,
				Phase:          curPhase,
				Reason:         curReason,
				CanDisable:     true,
			}}
		},
		SetEnabled: func(_ string, enabled bool) error {
			curDesired = enabled
			toggleEvents = append(toggleEvents, enabled)
			return nil
		},
	}

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#3B82F6"), 0)
		theme.With(p, func() {
			ui.ScrollView().Key("faulted-phase-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				BuildPage(m, st, host)
			})
		})
	}, 780, 720)

	tester.Frame()
	if !tester.HasText(m.ExtStateConnecting()) {
		t.Fatalf("starting 阶段应展示连接中徽章 %q，texts=%v", m.ExtStateConnecting(), tester.Texts())
	}

	// 阶段跃迁至 faulted 且携带诊断原因：徽章切为故障态、诊断原因可见，开关仍保持开启。
	curPhase = "faulted"
	curReason = "process_exited: crash on boot"
	st.Notify()
	tester.Frame()
	for _, want := range []string{m.ExtMarketStatusLoadFailed(), "process_exited", "crash on boot"} {
		if !tester.HasText(want) {
			t.Fatalf("faulted 阶段缺少预期文本 %q，texts=%v", want, tester.Texts())
		}
	}

	// 点击开关应发出 enabled=false（证明此前开关处于开启态，而非被 StatusUnavailable 覆写成关闭态）。
	if err := tester.Click(m.SettingsPluginsToggleLabel("Faulty Worker")); err != nil {
		t.Fatalf("点击故障插件开关失败：%v", err)
	}
	tester.Frame()
	if len(toggleEvents) != 1 || toggleEvents[0] != false {
		t.Fatalf("DesiredEnabled=true 且 Phase=faulted 时开关必须保持开启，首次点击应触发 false，got=%v", toggleEvents)
	}
	assertNoReactiveIssues(t, tester)
}
