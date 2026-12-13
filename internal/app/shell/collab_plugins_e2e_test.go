// collab_plugins_e2e_test.go 端到端验证 M3+M4 六大内置插件总装注册、设置页呈现、15 个协作工具热启停、
// plume.review 对 plume.subagents delegate 工具的动态发现与降级、/btw 与 /review 斜杠命令全链路接线，
// 以及动态右侧面板（AgentsPanel / SideChatPanel）与双会话分屏（split-view）共存。
package shell

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatcomposer "plume/internal/app/chat/composer"
	shellbuiltin "plume/internal/app/shell/builtin"
	"plume/internal/app/state"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
)

func attachContractPluginsForCollabE2E(t *testing.T, h *harness) *pluginruntime.Runtime {
	t.Helper()
	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return h.app.RT.Config().IsPluginEnabled(id, true)
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)
	h.app.initPluginUIManager(pluginRT, h.app.DataDir)
	if err := RegisterBuiltinContractPlugins(&h.app.App, pluginRT); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins 失败: %v", err)
	}
	if err := shellbuiltin.Init(&h.app.App, pluginRT, &h.app.builtinHost); err != nil {
		t.Fatalf("shellbuiltin.Init 失败: %v", err)
	}
	unregV2 := h.app.wirePluginRuntimeV2(pluginRT, h.app.RT.Data.Store)
	t.Cleanup(unregV2)
	h.applyUntil("全部 5 个协作纯契约插件就绪", func() bool {
		ready := map[string]bool{}
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.Phase == "ready" {
				ready[e.ID] = true
			}
		}
		return ready["plume.review"] && ready["plume.sessions"] &&
			ready["plume.subagents"] && ready["plume.side-chat"] && ready["plume.spawn-session"]
	})
	return pluginRT
}

func TestCollabM3M4BuiltinPluginsCatalogToolsAndHotToggle(t *testing.T) {
	h := newSplitE2EHarness(t)
	m := locales.In("zh-Hans")
	reg := h.app.RT.Ext.Plugins
	agentReg := h.app.RT.Agent.Registry()

	// 1. 校验 shellbuiltin.Init 仅注册 5 个旧式内置插件（全部协作/工作树/定时/用量/状态卡已迁入纯契约插件运行时），
	//    随后接入 RegisterBuiltinContractPlugins 验证全部 14 个内置插件（5 旧式 + 9 纯契约）在目录与设置页统一呈现。
	wantLegacyPlugins := []string{
		"plume.pull-requests",
		"plume.ssh",
		"plume.browser",
		"plume.preview",
		"plume.image",
	}
	if legacyCat := reg.Catalog(m); len(legacyCat) != len(wantLegacyPlugins) {
		t.Fatalf("默认旧式内置插件目录应包含 %d 个插件，实际=%d (%+v)", len(wantLegacyPlugins), len(legacyCat), legacyCat)
	}
	for _, migrated := range []string{
		"plume.sessions", "plume.review", "plume.worktree", "plume.scheduled",
		"plume.subagents", "plume.side-chat", "plume.spawn-session",
	} {
		if _, exists := reg.Plugin(migrated); exists {
			t.Fatalf("已迁移纯契约插件 %q 不应继续注册为旧式 BuiltinPlugin", migrated)
		}
	}

	pluginRT := attachContractPluginsForCollabE2E(t, h)
	reg = h.app.RT.Ext.Plugins
	agentReg = h.app.RT.Agent.Registry()

	wantAllPlugins := append(append([]string{}, wantLegacyPlugins...),
		"plume.session-status-cards",
		"plume.usage",
		"plume.review",
		"plume.sessions",
		"plume.worktree",
		"plume.scheduled",
		"plume.spawn-session",
		"plume.side-chat",
		"plume.subagents",
	)
	cat := reg.Catalog(m)
	if len(cat) != len(wantAllPlugins) {
		t.Fatalf("合并纯契约插件后目录应包含 %d 个内置插件，实际=%d (%+v)", len(wantAllPlugins), len(cat), cat)
	}
	catByID := make(map[string]string, len(cat))
	for _, item := range cat {
		catByID[item.ID] = item.Name
	}
	for _, id := range wantLegacyPlugins {
		if !reg.IsEnabled(id) {
			t.Fatalf("默认旧式内置插件 %q 应处于启用态", id)
		}
	}
	for _, id := range wantAllPlugins {
		if catByID[id] == "" {
			t.Fatalf("Catalog 缺少内置插件 %q，实际目录=%+v", id, cat)
		}
	}

	// 2. 打开「设置 › 插件」，确认全部 14 个内置插件（含纯契约插件）均渲染呈现且无崩溃。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecPlugins
	h.app.Signals.Notify()
	h.settle()
	for _, id := range wantAllPlugins {
		name := catByID[id]
		if !h.tester.HasText(name) {
			t.Fatalf("设置 › 插件页未渲染 %q (%s)，实际文本=%q", name, id, h.tester.Texts())
		}
	}

	// 2b. 切到「设置 › 智能体」独立页，确认纯契约 plume.subagents 原生设置表单渲染呈现且包含角色与自定义编辑器分组。
	h.app.Settings.SettingsSection = state.SecAgents
	h.app.Signals.Notify()
	h.applyUntil("plume.subagents 原生设置页渲染就绪", func() bool {
		return h.tester.HasText("角色列表与模型配置") && h.tester.HasText("自定义角色编辑器")
	})
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify()
	h.settle()

	// 3. 校验全部 15 个纯契约协作工具均注册至 a.RT.Agent.Registry()，且会话级过滤器严格区分顶层与子会话资格。
	top := seedTestSession(t, h, "顶层主会话", nil)
	sideChild, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{
		ParentID: top.ID,
		Owner:    "plume.side-chat",
		Title:    "侧边子会话",
	})
	if err != nil {
		t.Fatalf("创建侧边子会话失败: %v", err)
	}
	h.app.Sessions = append(h.app.Sessions, sideChild)
	filter := func(sid string, tool agent.Tool) bool {
		if !reg.SessionToolFilter()(sid, tool) {
			return false
		}
		return pluginRT.ToolFilter()(sid, tool)
	}

	topTools := []string{
		"plume.subagents/task", "plume.subagents/stop_subagent",
		"plume.spawn-session/spawn_session", "plume.spawn-session/hand_off_to_session", "plume.spawn-session/dismiss_task", "plume.spawn-session/archive_session",
		"plume.sessions/list_sessions", "plume.sessions/read_session", "plume.sessions/send_message",
		"plume.review/review_brief",
	}
	sideOnlyTools := []string{
		"plume.side-chat/read_main_chat", "plume.side-chat/control_main", "plume.side-chat/dispatch_task", "plume.side-chat/send_to_session",
	}
	all15 := append(append([]string{}, topTools...), append(sideOnlyTools, "plume.subagents/yield")...)
	if len(all15) != 15 {
		t.Fatalf("协作工具期望 15 个，实际清单=%d", len(all15))
	}
	for _, name := range all15 {
		if _, ok := agentReg.Lookup(name); !ok {
			t.Fatalf("a.RT.Agent.Registry() 缺少已注册协作工具 %q", name)
		}
	}
	for _, name := range topTools {
		if _, ok := agentReg.LookupFor(top.ID, name, filter); !ok {
			t.Fatalf("顶层会话应可见协作工具 %q", name)
		}
	}
	for _, name := range sideOnlyTools {
		if _, ok := agentReg.LookupFor(sideChild.ID, name, filter); !ok {
			t.Fatalf("侧边聊天专属工具 %q 应对侧边子会话可见", name)
		}
	}

	// 4. 热停用各协作插件立即屏蔽其工具与钩子，且重新启用后恢复并不重复叠加具名钩子。
	hooksBefore := len(agentReg.Hooks())
	toggleChecks := []struct {
		pluginID  string
		sessionID string
		toolName  string
	}{
		{"plume.subagents", top.ID, "plume.subagents/task"},
		{"plume.side-chat", sideChild.ID, "plume.side-chat/read_main_chat"},
		{"plume.spawn-session", top.ID, "plume.spawn-session/spawn_session"},
		{"plume.sessions", top.ID, "plume.sessions/send_message"},
		{"plume.review", top.ID, "plume.review/review_brief"},
	}
	for _, tc := range toggleChecks {
		if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, tc.pluginID, false); err != nil {
			t.Fatalf("热停用 %s 失败: %v", tc.pluginID, err)
		}
		h.applyUntil("热停用 "+tc.pluginID+" 屏蔽工具 "+tc.toolName, func() bool {
			_, ok := agentReg.LookupFor(tc.sessionID, tc.toolName, filter)
			return !ok
		})

		if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, tc.pluginID, true); err != nil {
			t.Fatalf("热重启用 %s 失败: %v", tc.pluginID, err)
		}
		h.applyUntil("热重启用 "+tc.pluginID+" 恢复工具 "+tc.toolName, func() bool {
			_, ok := agentReg.LookupFor(tc.sessionID, tc.toolName, filter)
			return ok
		})
	}
	if hooksAfter := len(agentReg.Hooks()); hooksAfter != hooksBefore {
		t.Fatalf("热启停循环后具名钩子不得重复叠加：before=%d after=%d", hooksBefore, hooksAfter)
	}
}

func TestCollabM3M4ReviewDynamicDelegateDiscoveryAndDegradation(t *testing.T) {
	h := newSplitE2EHarness(t)
	pluginRT := attachContractPluginsForCollabE2E(t, h)
	s1 := seedTestSession(t, h, "代码审阅会话", nil)
	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)

	execReview := func(args string) pluginapi.CommandExecResponse {
		t.Helper()
		type cmdRes struct {
			resp pluginapi.CommandExecResponse
			err  error
		}
		ch := make(chan cmdRes, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			resp, _, err := pluginRT.CommandHub().Execute(ctx, "/review", args, s1.ID, h.app.SessionCWD(s1.ID))
			ch <- cmdRes{resp: resp, err: err}
		}()
		var got cmdRes
		h.applyUntil("执行纯契约 /review 命令", func() bool {
			select {
			case got = <-ch:
				return true
			default:
				return false
			}
		})
		if got.err != nil {
			t.Fatalf("执行 /review %q 失败: %v", args, got.err)
		}
		return got.resp
	}

	// 1. plume.subagents 启用时：/review 应经 tools.list 动态发现 Kind=="delegate" 的 task 工具（绝非 stop_subagent）。
	resEnabled := execReview("HEAD~1 --effort high")
	if !resEnabled.Handled || strings.TrimSpace(resEnabled.Prompt) == "" {
		t.Fatalf("启用 subagents 时 /review 应返回审阅编排提示词，got=%+v", resEnabled)
	}
	if !strings.Contains(resEnabled.Prompt, "Delegated via `plume.subagents/task`") || !strings.Contains(resEnabled.Prompt, "`review_brief`") {
		t.Fatalf("启用 subagents 时 /review 应动态发现 task delegate 工具并引用 review_brief，实际提示词：\n%s", resEnabled.Prompt)
	}
	if strings.Contains(resEnabled.Prompt, "stop_subagent") {
		t.Fatalf("/review 不得误将控制工具 stop_subagent 识别为 delegate 主工具：\n%s", resEnabled.Prompt)
	}

	// 2. 热停用 plume.subagents 后：对齐 Electron 策略，/review 拒绝单会话自审并引导开启子智能体，不发送伪审阅提示词。
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, "plume.subagents", false); err != nil {
		t.Fatalf("停用 plume.subagents 失败: %v", err)
	}
	resDisabled := execReview("HEAD~1 --effort high")
	if !resDisabled.Handled || strings.TrimSpace(resDisabled.Prompt) != "" || strings.TrimSpace(resDisabled.Output) == "" {
		t.Fatalf("停用 subagents 后 /review 不应返回审阅提示词而应给出开启引导，got=%+v", resDisabled)
	}

	// 3. 重新启用 plume.subagents 后立即恢复 delegate 动态发现。
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, "plume.subagents", true); err != nil {
		t.Fatalf("重启用 plume.subagents 失败: %v", err)
	}
	resReenabled := execReview("HEAD~1 --effort medium")
	if !resReenabled.Handled || !strings.Contains(resReenabled.Prompt, "Delegated via `plume.subagents/task`") {
		t.Fatalf("重启用 subagents 后 /review 应重新发现 task 工具，got=%+v", resReenabled)
	}
}

func TestCollabM3M4SlashCommandsBtwAndReviewEndToEnd(t *testing.T) {
	h := newSplitE2EHarness(t)
	_ = attachContractPluginsForCollabE2E(t, h)
	m := locales.In("zh-Hans")
	s1 := seedTestSession(t, h, "斜杠命令测试会话", nil)
	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)

	hasSlashItem := func(query, wantTitle string) bool {
		items := chatcomposer.BuildAutocompleteItems(&h.app.App, &h.app.chat.composer, m, state.ComposerTrigger{
			Kind:  state.TriggerSlash,
			Query: query,
		}, time.Now())
		for _, it := range items {
			if it.Title == wantTitle {
				return true
			}
		}
		return false
	}

	// 1. /btw 与 /review 均可在斜杠补全菜单中被发现，且随插件热停用实时隐藏。
	h.applyUntil("外部纯契约命令 /btw 与 /review 进入斜杠补全菜单", func() bool {
		return hasSlashItem("btw", "/btw") && hasSlashItem("rev", "/review")
	})
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, "plume.review", false); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("停用 plume.review 后斜杠补全菜单隐藏 /review", func() bool {
		return !hasSlashItem("rev", "/review")
	})
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, "plume.review", true); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("重启用 plume.review 后斜杠补全菜单恢复 /review", func() bool {
		return hasSlashItem("rev", "/review")
	})
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, "plume.side-chat", false); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("停用 plume.side-chat 后斜杠补全菜单隐藏 /btw", func() bool {
		return !hasSlashItem("btw", "/btw")
	})
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, "plume.side-chat", true); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("重新启用 plume.side-chat 后 /btw 恢复出现在补全菜单", func() bool {
		return hasSlashItem("btw", "/btw")
	})

	// 2. 通过主输入框 submitComposer 执行 /btw：自动打开侧边聊天右侧面板并建立子会话，同时清空草稿。
	draft := "/btw 顺便检查下错误码定义"
	h.app.Composer.Input = draft
	h.app.turns.SubmitComposer(draft, false, func(next string) { draft = next })
	h.applyUntil("执行 /btw 打开纯契约 side-chat 右侧面板并创建子会话", func() bool {
		if !h.app.Panels.PanelOpen || h.app.ActivePanelTab() == nil || h.app.ActivePanelTab().Kind != state.PanelTabKind(prefs.CanonicalPanelKindSideChat) {
			return false
		}
		children, err := h.store.ListChildren(context.Background(), s1.ID)
		if err != nil {
			return false
		}
		for _, ch := range children {
			if ch.Owner == "plume.side-chat" {
				return true
			}
		}
		return false
	})
	if draft != "" {
		t.Fatalf("执行 /btw 后应清空主输入框草稿，got=%q", draft)
	}
}

func TestCollabM3M4DynamicRightPanelsCoexistWithSplitView(t *testing.T) {
	h := newSplitE2EHarness(t)
	_ = attachContractPluginsForCollabE2E(t, h)
	m := locales.In("zh-Hans")
	now := time.Now().UnixMilli()

	s1 := seedTestSession(t, h, "分屏左主会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "左侧对话内容"}}, Timestamp: now - 2000},
	})
	s2 := seedTestSession(t, h, "分屏右对照会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "右侧对话内容"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)

	// 1. 通过侧栏「打开方式 › 分屏」激活双会话分屏（对齐 Electron 入口）。
	openSplitViaSidebarMenu(t, h, m, s2.ID)
	if !h.app.Composer.Panes.IsSplit() {
		t.Fatal("通过侧栏「打开方式 › 分屏」应开启双会话分屏")
	}

	// 2. 验证动态右侧面板目录包含纯契约 subagents 与 side-chat，且在右侧开始页渲染可见。
	specs := h.app.RT.Ext.Plugins.PanelSpecs(m)
	specTitles := map[string]string{}
	for _, sp := range specs {
		specTitles[sp.Kind] = sp.Title
	}
	if specTitles[prefs.CanonicalPanelKindSubagents] == "" || specTitles[prefs.CanonicalPanelKindSideChat] == "" {
		t.Fatalf("动态面板目录应同时包含纯契约 subagents 与 side-chat，实际 specs=%+v", specs)
	}

	h.app.Panels.PanelOpen = true
	h.app.Panels.PanelTabs = []*state.PanelTab{{Id: 1, Kind: state.PanelStart}}
	h.app.Panels.ActivePanelTabID = 1
	h.app.Panels.NextPanelTabID = 1
	h.app.Signals.Notify()
	h.settle()
	// 纯契约扩展面板在右侧面板开始页统一收纳在「插件」子菜单中，点击展开核验两项入口可见。
	if err := h.tester.Click("插件"); err != nil {
		t.Fatalf("点击开始页「插件」子菜单入口失败: %v，画面=%q", err, h.tester.Texts())
	}
	h.settle()
	if !h.tester.HasText(specTitles[prefs.CanonicalPanelKindSubagents]) || !h.tester.HasText(specTitles[prefs.CanonicalPanelKindSideChat]) {
		t.Fatalf("右侧面板开始页「插件」子菜单应呈现子智能体与侧边聊天入口，画面=%q", h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()

	// 3. 通过全局快捷键 ⌥⌘U 打开子智能体面板，再按 ⌥⌘S 打开侧边聊天面板，与 split-view 明暗双主题同屏共存不崩溃。
	h.tester.Key(ui.Cmd|ui.Alt, ui.KeyU)
	h.settle()
	if !h.app.Panels.PanelOpen || h.app.ActivePanelTab() == nil || h.app.ActivePanelTab().Kind != state.PanelTabKind(prefs.CanonicalPanelKindSubagents) {
		t.Fatalf("按 ⌥⌘U 应打开纯契约 subagents 面板，open=%v active=%+v", h.app.Panels.PanelOpen, h.app.ActivePanelTab())
	}
	if !h.app.Composer.Panes.IsSplit() {
		t.Fatal("打开 subagents 面板不应破坏双会话分屏")
	}

	h.tester.Key(ui.Cmd|ui.Alt, ui.KeyS)
	h.settle()
	if !h.app.Panels.PanelOpen || h.app.ActivePanelTab() == nil || h.app.ActivePanelTab().Kind != state.PanelTabKind(prefs.CanonicalPanelKindSideChat) {
		t.Fatalf("按 ⌥⌘S 应打开纯契约 side-chat 面板，open=%v active=%+v", h.app.Panels.PanelOpen, h.app.ActivePanelTab())
	}
	if !h.app.Composer.Panes.IsSplit() {
		t.Fatal("打开 side-chat 面板不应破坏双会话分屏")
	}

	// 切换暗色主题渲染数帧，验证明暗双主题与分屏+协作面板同屏无崩溃。
	h.app.Prefs.Theme = "dark"
	h.app.Signals.Notify()
	h.settle()
	if !h.app.Composer.Panes.IsSplit() || !h.app.Panels.PanelOpen {
		t.Fatal("暗色主题切换后双分屏与右侧协作面板应持续保持稳定")
	}
	h.app.Prefs.Theme = "light"
	h.app.Signals.Notify()
	h.settle()

	// 4. 分屏与右侧面板同开时热停用 subagents 与 side-chat，优雅退场不崩溃且分屏保持完好。
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, "plume.subagents", false); err != nil {
		t.Fatal(err)
	}
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, "plume.side-chat", false); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.app.Composer.Panes.IsSplit() {
		t.Fatal("热停用协作面板插件后双会话分屏应继续正常工作")
	}
	_ = s2
}
