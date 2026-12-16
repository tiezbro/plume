// plugins_test.go 使用 ui.NewTester 无头验证「设置 › 插件」页的内置+外部列表展示、二级配置详情页、热启停开关、空态与亮暗主题渲染。
package plugins

import (
	"errors"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/prefs"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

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
	splitEnabled := true
	var splitToggleErr error
	extReadyEnabled := true
	var extToggleErr error
	var extToggles []string

	pref := prefs.Preferences{}
	st := NewState()
	m := locales.In("zh-Hans")
	dark := ui.NewSignal(false)
	toggleCalls := 0
	var openedDetails []string
	closedDetails := 0

	host := Host{
		Reduced: true,
		Catalog: func(locales.Messages) []stateplugins.PluginOverview {
			splitStatus := stateplugins.StatusDisabled
			splitPhase := "stopped"
			if splitEnabled {
				splitStatus = stateplugins.StatusEnabled
				splitPhase = "ready"
			}
			readyStatus := stateplugins.StatusDisabled
			readyPhase := "stopped"
			if extReadyEnabled {
				readyStatus = stateplugins.StatusEnabled
				readyPhase = "ready"
			}
			return []stateplugins.PluginOverview{
				{
					ID:             "plume.sample-workspace",
					Name:           "双会话分屏",
					Desc:           "并排打开两个独立会话窗格",
					Version:        "1.0.0",
					Source:         stateplugins.SourceBuiltin,
					Category:       stateplugins.CategoryWorkspace,
					Icon:           icons.Columns,
					Status:         splitStatus,
					DesiredEnabled: splitEnabled,
					Phase:          splitPhase,
					CanDisable:     true,
					HasSettings:    true,
					ToolCount:      2,
				},
				{
					ID:             "plume.core-guard",
					Name:           "核心安全底座",
					Desc:           "不可停用的内置能力",
					Version:        "1.0.0",
					Source:         stateplugins.SourceBuiltin,
					Category:       stateplugins.CategoryExtension,
					Status:         stateplugins.StatusEnabled,
					DesiredEnabled: true,
					Phase:          "ready",
					CanDisable:     false,
				},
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
		},
		SetEnabled: func(pluginID string, enabled bool) error {
			toggleCalls++
			switch pluginID {
			case "plume.sample-workspace":
				if splitToggleErr != nil {
					return splitToggleErr
				}
				splitEnabled = enabled
				pref.SetPluginEnabled(pluginID, enabled)
				return nil
			case "vendor.ext-ready":
				if extToggleErr != nil {
					return extToggleErr
				}
				extReadyEnabled = enabled
				stateText := "off"
				if enabled {
					stateText = "on"
				}
				extToggles = append(extToggles, pluginID+":"+stateText)
				pref.SetPluginEnabled(pluginID, enabled)
				return nil
			default:
				return errors.New("plugin not found")
			}
		},
		BuildSettingsBody: func(pluginID string, _ locales.Messages) bool {
			if pluginID != "plume.sample-workspace" {
				return false
			}
			ui.Text("分屏默认比例配置表单").Key("stub-settings-body-"+pluginID).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.Peek().Ink))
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
		t.Fatalf("进入二级详情页后应渲染返回按钮与插件配置主体，实际文本：%q", tester.Texts())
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
	if toggleCalls != 1 || splitEnabled || pref.PluginEnabled("plume.sample-workspace", true) {
		t.Fatalf("停用后状态与偏好应同步为 false: calls=%d enabled=%v pref=%v",
			toggleCalls, splitEnabled, pref.PluginEnabled("plume.sample-workspace", true))
	}

	// 模拟重新启用失败：展示内联错误横幅。
	splitToggleErr = errors.New("backend missing")
	if err := tester.Click(switchLabel); err != nil {
		t.Fatalf("再次点击开关失败: %v", err)
	}
	tester.Frame()
	if st.Error == "" || !tester.HasText("backend missing") {
		t.Fatalf("启用失败应内联展示错误横幅，st.Error=%q texts=%q", st.Error, tester.Texts())
	}

	// 恢复后再次点击开关启用成功，错误清空。
	splitToggleErr = nil
	if err := tester.Click(switchLabel); err != nil {
		t.Fatalf("恢复后点击开关失败: %v", err)
	}
	tester.Frame()
	if !splitEnabled || !pref.PluginEnabled("plume.sample-workspace", false) || st.Error != "" {
		t.Fatalf("恢复启用失败: enabled=%v pref=%v err=%q", splitEnabled, pref.PluginEnabled("plume.sample-workspace", false), st.Error)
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

func TestPluginsSettingsExecutionBadgesAndDynamicRefresh(t *testing.T) {
	// 1. 验证中英文双语下 4 种执行模式与可信来源组合的徽标文案与语义色映射。
	for _, lang := range []string{"zh-Hans", "en"} {
		m := locales.In(lang)
		cases := []struct {
			name     string
			item     stateplugins.PluginOverview
			wantText string
			wantTone display.BadgeTone
		}{
			{
				name:     "official-direct",
				item:     stateplugins.PluginOverview{Execution: "direct", TrustSource: "official_key"},
				wantText: m.SettingsPluginsExecOfficialDirect(),
				wantTone: display.BadgeInfo,
			},
			{
				name:     "local-direct",
				item:     stateplugins.PluginOverview{Execution: "direct", TrustSource: "local_fingerprint"},
				wantText: m.SettingsPluginsExecLocalDirect(),
				wantTone: display.BadgeWarning,
			},
			{
				name:     "pending-direct",
				item:     stateplugins.PluginOverview{Execution: "direct", TrustSource: "sandbox_default", LocalTrustPending: true},
				wantText: m.SettingsPluginsExecDirectPending(),
				wantTone: display.BadgeWarning,
			},
			{
				name:     "sandbox-explicit",
				item:     stateplugins.PluginOverview{Execution: "sandbox", TrustSource: "sandbox_default"},
				wantText: m.SettingsPluginsExecSandbox(),
				wantTone: display.BadgeNeutral,
			},
			{
				name:     "sandbox-default-empty",
				item:     stateplugins.PluginOverview{},
				wantText: m.SettingsPluginsExecSandbox(),
				wantTone: display.BadgeNeutral,
			},
		}
		for _, tc := range cases {
			gotText, gotTone := externalExecutionBadge(tc.item, m)
			if gotText != tc.wantText || gotTone != tc.wantTone {
				t.Fatalf("[%s] externalExecutionBadge(%s) = (%q, %v), want (%q, %v)", lang, tc.name, gotText, gotTone, tc.wantText, tc.wantTone)
			}
		}
	}

	// 2. 验证列表页、二级详情页运行等级徽标渲染，以及 TrustSource 变更后通过 pluginTitleKey 实时刷新。
	m := locales.In("zh-Hans")
	st := NewState()
	localTrustSource := ""
	localPending := true
	host := Host{
		Reduced: true,
		Catalog: func(locales.Messages) []stateplugins.PluginOverview {
			return []stateplugins.PluginOverview{
				{
					ID:             "com.plumeai.acp",
					Name:           "ACP Official",
					Version:        "0.3.0",
					Source:         stateplugins.SourceExternal,
					Origin:         "market",
					Runtime:        "native-bin",
					Execution:      "direct",
					TrustSource:    "official_key",
					Status:         stateplugins.StatusEnabled,
					DesiredEnabled: true,
					Phase:          "ready",
					HasSettings:    true,
				},
				{
					ID:                "vendor.local-direct",
					Name:              "Local Direct Engine",
					Version:           "0.1.0",
					Source:            stateplugins.SourceExternal,
					Origin:            "local",
					Runtime:           "native-bin",
					Execution:         "direct",
					TrustSource:       localTrustSource,
					LocalTrustPending: localPending,
					Status:            stateplugins.StatusUnavailable,
					Phase:             "faulted",
				},
				{
					ID:             "vendor.market-sbx",
					Name:           "Market Sandboxed Tool",
					Version:        "1.0.0",
					Source:         stateplugins.SourceExternal,
					Origin:         "market",
					Runtime:        "node",
					Execution:      "sandbox",
					TrustSource:    "sandbox_default",
					Status:         stateplugins.StatusEnabled,
					DesiredEnabled: true,
					Phase:          "ready",
				},
			}
		},
		BuildSettingsBody: func(pluginID string, _ locales.Messages) bool {
			ui.Text("配置页-"+pluginID).Key("exec-badge-cfg-"+pluginID).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.Peek().Ink))
			return true
		},
	}

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#3B82F6"), 0)
		theme.With(p, func() {
			ui.ScrollView().Key("exec-badges-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				BuildPage(m, st, host)
			})
		})
	}, 800, 860)

	tester.Frame()
	for _, want := range []string{
		m.SettingsPluginsExecOfficialDirect(),
		m.SettingsPluginsExecDirectPending(),
		m.SettingsPluginsExecSandbox(),
	} {
		if !tester.HasText(want) {
			t.Fatalf("插件列表页缺少运行等级徽标 %q，texts=%v", want, tester.Texts())
		}
	}
	if tester.HasText(m.SettingsPluginsExecLocalDirect()) {
		t.Fatalf("未批准前不应展示已信任直跑徽标，texts=%v", tester.Texts())
	}

	// 模拟本地插件获得完整指纹批准：pluginTitleKey 捕获 TrustSource 变更并刷新徽标。
	localTrustSource = "local_fingerprint"
	localPending = false
	st.Notify()
	tester.Frame()
	if !tester.HasText(m.SettingsPluginsExecLocalDirect()) || tester.HasText(m.SettingsPluginsExecDirectPending()) {
		t.Fatalf("批准后应刷新为本地已信任直跑徽标，texts=%v", tester.Texts())
	}

	// 进入官方直跑插件二级详情页，确认详情标题区同步展示运行等级徽标。
	st.OpenDetail("com.plumeai.acp")
	tester.Frame()
	if !tester.HasText(m.SettingsPluginsExecOfficialDirect()) || !tester.HasText("配置页-com.plumeai.acp") {
		t.Fatalf("二级详情页缺少官方可信直跑徽标或配置主体，texts=%v", tester.Texts())
	}
	assertNoReactiveIssues(t, tester)

	// 3. 仅有内置插件时不应展示外部插件运行等级徽标。
	builtinTester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#3B82F6"), 0)
		theme.With(p, func() {
			BuildPage(locales.In("en"), NewState(), Host{
				Reduced: true,
				Catalog: func(locales.Messages) []stateplugins.PluginOverview {
					return []stateplugins.PluginOverview{{
						ID:             "plume.core-only",
						Name:           "Core Only",
						Version:        "1.0.0",
						Source:         stateplugins.SourceBuiltin,
						Category:       stateplugins.CategoryWorkspace,
						Status:         stateplugins.StatusEnabled,
						DesiredEnabled: true,
						Phase:          "ready",
					}}
				},
			})
		})
	}, 720, 480)
	builtinTester.Frame()
	enM := locales.In("en")
	for _, unexpected := range []string{
		enM.SettingsPluginsExecSandbox(),
		enM.SettingsPluginsExecOfficialDirect(),
		enM.SettingsPluginsExecLocalDirect(),
	} {
		if builtinTester.HasText(unexpected) {
			t.Fatalf("内置插件不应展示外部运行等级徽标 %q，texts=%v", unexpected, builtinTester.Texts())
		}
	}
	assertNoReactiveIssues(t, builtinTester)
}

func TestPluginsSettingsDetailLocalDirectTrustActions(t *testing.T) {
	m := locales.In("zh-Hans")
	st := NewState()
	st.SelectedPluginID = "vendor.local-direct-ui"

	pending := true
	trustSource := ""
	var approveCalls, revokeCalls int
	var nextApproveErr error

	host := Host{
		Reduced: true,
		Catalog: func(locales.Messages) []stateplugins.PluginOverview {
			phase := "faulted"
			if !pending {
				phase = "ready"
			}
			return []stateplugins.PluginOverview{{
				ID:                "vendor.local-direct-ui",
				Name:              "Local Direct Engine",
				Version:           "0.1.0",
				Source:            stateplugins.SourceExternal,
				Origin:            "local",
				Runtime:           "native-bin",
				Execution:         "direct",
				TrustSource:       trustSource,
				LocalTrustPending: pending,
				Status:            stateplugins.StatusEnabled,
				DesiredEnabled:    true,
				Phase:             phase,
				HasSettings:       true,
			}}
		},
		BuildSettingsBody: func(pluginID string, _ locales.Messages) bool {
			ui.Text("配置体-"+pluginID).Key("direct-trust-body-"+pluginID).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.Peek().Ink))
			return true
		},
		ApproveLocalDirect: func(pluginID string) error {
			approveCalls++
			if nextApproveErr != nil {
				return nextApproveErr
			}
			pending = false
			trustSource = "local_fingerprint"
			return nil
		},
		RevokeLocalTrust: func(pluginID string) error {
			revokeCalls++
			pending = true
			trustSource = ""
			return nil
		},
	}

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#3B82F6"), 0)
		theme.With(p, func() {
			ui.ScrollView().Key("detail-direct-trust-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				BuildPage(m, st, host)
			})
		})
	}, 820, 860)

	// 1. 待审直跑插件在详情页展示风险提示与「信任并允许直跑」按钮；审批报错时回显错误且保持待审。
	tester.Frame()
	if !tester.HasText(m.SettingsPluginsDirectTrustApprove()) || !tester.HasText(m.SettingsPluginsDirectTrustWarn()) {
		t.Fatalf("待审本地直跑详情页应展示审批按钮与警告，texts=%v", tester.Texts())
	}
	nextApproveErr = errors.New("local_digest_changed")
	if err := tester.Click(m.SettingsPluginsDirectTrustApprove()); err != nil {
		t.Fatalf("点击信任并允许直跑失败：%v", err)
	}
	tester.Frame()
	if !tester.HasText("local_digest_changed") || !pending {
		t.Fatalf("审批失败应展示错误并维持待审态，pending=%v texts=%v", pending, tester.Texts())
	}

	// 2. 审批通过后立即切换为「本地已信任 · 直跑」与「撤销本地信任」按钮；点击撤销后恢复待审态。
	nextApproveErr = nil
	if err := tester.Click(m.SettingsPluginsDirectTrustApprove()); err != nil {
		t.Fatalf("再次点击信任并允许直跑失败：%v", err)
	}
	tester.Frame()
	if approveCalls != 2 || pending || !tester.HasText(m.SettingsPluginsExecLocalDirect()) || !tester.HasText(m.SettingsPluginsDirectTrustRevoke()) {
		t.Fatalf("审批通过后应切至已信任态与撤销按钮，calls=%d pending=%v texts=%v", approveCalls, pending, tester.Texts())
	}
	if err := tester.Click(m.SettingsPluginsDirectTrustRevoke()); err != nil {
		t.Fatalf("点击撤销本地信任失败：%v", err)
	}
	tester.Frame()
	if revokeCalls != 1 || !pending || !tester.HasText(m.SettingsPluginsExecDirectPending()) || !tester.HasText(m.SettingsPluginsDirectTrustApprove()) {
		t.Fatalf("撤销后应回到待审态与审批按钮，revokeCalls=%d pending=%v texts=%v", revokeCalls, pending, tester.Texts())
	}
	assertNoReactiveIssues(t, tester)
}

func TestBuildPageSharesCatalogSnapshotPerPageRev(t *testing.T) {
	m := locales.In("zh-Hans")
	st := NewState()
	catalogCalls := 0
	items := []stateplugins.PluginOverview{
		{
			ID:             "plume.review",
			Name:           "Code Review",
			Source:         stateplugins.SourceBuiltin,
			Status:         stateplugins.StatusEnabled,
			DesiredEnabled: true,
			CanDisable:     true,
		},
		{
			ID:             "com.plumeai.acp",
			Name:           "ACP CLI Engines",
			Source:         stateplugins.SourceExternal,
			Origin:         "local",
			Execution:      "direct",
			TrustSource:    "local_fingerprint",
			Status:         stateplugins.StatusEnabled,
			DesiredEnabled: true,
			CanDisable:     true,
			HasSettings:    true,
			Engines: []stateplugins.PluginEngineOverview{
				{AgentID: "eng-acp-agy", EngineID: "antigravity", DisplayName: "Antigravity", Status: "ready", ModelCount: 8, CommandCount: 14},
				{AgentID: "eng-acp-gemini", EngineID: "gemini", DisplayName: "Gemini", Status: "idle"},
				{AgentID: "eng-acp-kiro", EngineID: "kiro", DisplayName: "Kiro", Status: "idle"},
			},
		},
		{
			ID:             "com.plumeai.pi",
			Name:           "Pi Coding Agent",
			Source:         stateplugins.SourceExternal,
			Origin:         "local",
			Execution:      "direct",
			TrustSource:    "local_fingerprint",
			Status:         stateplugins.StatusEnabled,
			DesiredEnabled: true,
			CanDisable:     true,
			Engines: []stateplugins.PluginEngineOverview{
				{AgentID: "eng-pi-pi", EngineID: "pi", DisplayName: "Pi", Status: "idle"},
			},
		},
	}

	host := Host{
		Reduced: true,
		Catalog: func(locales.Messages) []stateplugins.PluginOverview {
			catalogCalls++
			return items
		},
	}

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#3B82F6"), 0)
		theme.With(p, func() {
			ui.ScrollView().Key("plugins-cache-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				BuildPage(m, st, host)
			})
		})
	}, 820, 860)

	tester.Frame()
	if catalogCalls != 1 {
		t.Fatalf("首帧渲染整页应共享同一份目录快照（1 次 Catalog 调用），实际 %d 次", catalogCalls)
	}

	// 连续触发 3 次 Notify 刷新，每次修订最多只允许重新采样 1 次 Catalog。
	for i := 1; i <= 3; i++ {
		st.Notify()
		tester.Frame()
		if catalogCalls != 1+i {
			t.Fatalf("第 %d 次 Notify 后应共享同修订快照（累计 %d 次 Catalog），实际 %d 次", i, 1+i, catalogCalls)
		}
	}
	assertNoReactiveIssues(t, tester)
}

func TestPluginsSettingsDetailActivatesSettingsAndEnginesAfterApproval(t *testing.T) {
	m := locales.In("zh-Hans")
	st := NewState()
	st.SelectedPluginID = "com.plumeai.acp"

	approved := false
	buildBodyCalls := 0
	host := Host{
		Reduced: true,
		Catalog: func(locales.Messages) []stateplugins.PluginOverview {
			status := stateplugins.StatusUnavailable
			phase := "degraded"
			trustSource := ""
			var engines []stateplugins.PluginEngineOverview
			if approved {
				status = stateplugins.StatusEnabled
				phase = "ready"
				trustSource = "local_fingerprint"
				engines = []stateplugins.PluginEngineOverview{
					{AgentID: "eng-acp-agy", EngineID: "antigravity", DisplayName: "Antigravity (ACP)", Status: "ready", ModelCount: 8, CommandCount: 14},
					{AgentID: "eng-acp-gemini", EngineID: "gemini", DisplayName: "Gemini CLI (ACP)", Status: "idle"},
				}
			}
			return []stateplugins.PluginOverview{{
				ID:                "com.plumeai.acp",
				Name:              "ACP CLI Engines",
				Version:           "0.3.0",
				Source:            stateplugins.SourceExternal,
				Origin:            "local",
				Runtime:           "native-bin",
				Execution:         "direct",
				TrustSource:       trustSource,
				LocalTrustPending: !approved,
				Status:            status,
				DesiredEnabled:    true,
				Phase:             phase,
				CanDisable:        true,
				HasSettings:       true,
				Engines:           engines,
			}}
		},
		BuildSettingsBody: func(pluginID string, _ locales.Messages) bool {
			buildBodyCalls++
			// 镜像真实 extUI：外部插件未处于 enabled 态时不暴露配置槽位。
			if !approved {
				return false
			}
			ui.Text("ACP分组配置表单-"+pluginID).Key("acp-body-"+pluginID).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.Peek().Ink))
			return true
		},
		ApproveLocalDirect: func(string) error {
			approved = true
			return nil
		},
	}

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#3B82F6"), 0)
		theme.With(p, func() {
			ui.ScrollView().Key("detail-approve-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				BuildPage(m, st, host)
			})
		})
	}, 820, 860)

	// 1. 待授信态：展示授信按钮，尚未出现外部表单与引擎列表。
	tester.Frame()
	if !tester.HasText(m.SettingsPluginsDirectTrustApprove()) {
		t.Fatalf("待授信详情页应展示审批按钮，texts=%v", tester.Texts())
	}
	if tester.HasText("ACP分组配置表单-com.plumeai.acp") || tester.HasText("Antigravity (ACP)") {
		t.Fatalf("待授信态不应渲染已启用表单或引擎，texts=%v", tester.Texts())
	}

	// 2. 点击「信任并允许直跑」后无需二次进页，StatusUnavailable -> StatusEnabled 触发重挂并即刻渲染引擎列表与配置表单。
	if err := tester.Click(m.SettingsPluginsDirectTrustApprove()); err != nil {
		t.Fatalf("点击审批按钮失败：%v", err)
	}
	tester.Frame()
	if buildBodyCalls != 2 || !tester.HasText("ACP分组配置表单-com.plumeai.acp") || !tester.HasText("Antigravity (ACP)") {
		t.Fatalf("授信生效后应立即重挂并渲染引擎与配置体，buildBodyCalls=%d texts=%v", buildBodyCalls, tester.Texts())
	}

	// 3. 稳态下无关 pageRev 通知不得误拆重建配置体。
	st.Notify()
	tester.Frame()
	if buildBodyCalls != 2 {
		t.Fatalf("稳态 pageRev 刷新不得重复重建配置体，got=%d", buildBodyCalls)
	}
	assertNoReactiveIssues(t, tester)
}
