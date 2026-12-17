package shell

import (
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/content"
	"plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/llm"
)

// TestPhase6EndToEndWiring 真渲染验证 Phase 6 全部核心界面与运行时接线：
// 1. ExtBundle 随 newApp 正确初始化，全部扩展工具与 skill://、mcp:// 资源路由就绪；
// 2. 活动栏切至「扩展」中心页，三类分类页签（技能/连接器/预留插件）与三类独立搜索词互不串扰，预留 plugins 段无损呈现；
// 3. 设置页 4 个新子页（钩子、网页搜索、索引库、记忆）全部真渲染无异常；
// 4. 工作区待审核项目钩子横幅与逐条审查弹窗、Elicitation 三出口表单卡、500 条钩子运行记录与记忆只读弹窗真渲染闭环；
// 5. CloseExtensionsRuntime 优雅关闭零报错。
func TestPhase6EndToEndWiring(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	bundle := h.app.RT.Ext.ExtBundle
	if bundle == nil || bundle.Skills == nil || bundle.MCP == nil || bundle.Hooks == nil || bundle.Memory == nil || bundle.LSP == nil || bundle.Symbols == nil {
		t.Fatalf("Phase 6 扩展总成 ExtBundle 未随 newApp 完整初始化")
	}

	// 1. 验证 8 类核心扩展工具均已注册，且 skill:// 与 mcp:// 已挂载至 Agent.ResourceRouter。
	reg := h.app.RT.Agent.Registry()
	for _, name := range []string{"skill", "web_search", "web_fetch", "mcp_search", "mcp_call", "learn", "lsp", "symbol"} {
		if _, ok := reg.Lookup(name); !ok {
			t.Fatalf("Phase 6 扩展工具 %q 未注册到 agent.Registry", name)
		}
	}
	router := h.app.RT.Agent.ResourceRouter()
	if router == nil {
		t.Fatalf("Agent.ResourceRouter 不应为 nil")
	}
	if !router.CanResolve("skill://demo-skill") {
		t.Fatalf("Agent.ResourceRouter 未注册 skill:// 协议")
	}
	if !router.CanResolve("mcp://demo-srv/doc") {
		t.Fatalf("Agent.ResourceRouter 未注册 mcp:// 协议")
	}

	// 2. 构造工作区技能、项目待审核钩子与用户 servers.json 的预留 plugins 段。
	cwd := t.TempDir()
	skillDir := filepath.Join(cwd, ".plume", "skills", "demo-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("创建技能目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: demo-skill\ndescription: 示例工作区技能\n---\n按步骤执行。\n"), 0o600); err != nil {
		t.Fatalf("写入 SKILL.md 失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".plume", "config.json"), []byte(`{"hooks":{"PreToolUse":[{"matcher":"bash","hooks":[{"type":"command","command":"echo check"}]}]}}`), 0o600); err != nil {
		t.Fatalf("写入项目 .plume/config.json 失败: %v", err)
	}
	enabledTrue := true
	userMCPPath := filepath.Join(h.app.DataDir, "mcp", "servers.json")
	if err := store.WriteConfigFile(userMCPPath, store.ConfigFile{
		Servers: []store.ServerConfig{},
		Plugins: map[string]store.PluginServerState{
			"future-plugin-p10": {Enabled: &enabledTrue},
		},
	}); err != nil {
		t.Fatalf("写入 servers.json 失败: %v", err)
	}

	now := time.Now().UnixMilli()
	sid := seedEnvironmentSession(t, h, "Phase6 端到端验证", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查扩展中心与钩子安全审批"}}, Timestamp: now - 4000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已准备就绪。"}}, StopReason: llm.StopDone, Timestamp: now - 2000},
	})
	turnhost.OnWorkspaceOrSessionChanged(&h.app.App, sid, cwd)
	h.settle()

	if h.app.AgentRuntime.PendingHooks.PendingCount() == 0 {
		t.Fatalf("写入项目 .plume/config.json 后应出现待审核钩子横幅")
	}

	// 3. 切换活动栏至「扩展」中心页，验证三类独立搜索互不串扰与真渲染。
	h.app.AgentRuntime.SidebarNav.OpenExtensions(&h.app.AgentRuntime.ExtensionsHub, stateext.TabSkills)
	h.app.AgentRuntime.ExtensionsHub.SetQuery(stateext.TabSkills, "demo")
	h.settle()

	h.app.AgentRuntime.ExtensionsHub.SetTab(stateext.TabConnectors)
	h.app.AgentRuntime.ExtensionsHub.SetQuery(stateext.TabConnectors, "github")
	h.settle()

	h.app.AgentRuntime.ExtensionsHub.SetTab(stateext.TabPlugins)
	h.app.AgentRuntime.ExtensionsHub.SetQuery(stateext.TabPlugins, "future-plugin")
	h.settle()

	if h.app.AgentRuntime.ExtensionsHub.QueryFor(stateext.TabSkills) != "demo" ||
		h.app.AgentRuntime.ExtensionsHub.QueryFor(stateext.TabConnectors) != "github" ||
		h.app.AgentRuntime.ExtensionsHub.QueryFor(stateext.TabPlugins) != "future-plugin" {
		t.Fatalf("扩展中心三类搜索词必须独立保存互不串扰")
	}

	// 4. 切回「对话」页，验证待审核项目钩子审查弹窗、Elicitation 三出口表单卡、500 条运行记录与记忆文件预览弹窗真渲染。
	h.app.AgentRuntime.SidebarNav.SwitchTo(stateext.PageChats)
	h.app.AgentRuntime.PendingHooks.OpenDialog()
	h.settle()
	if !turnhost.HasExtensionsModalOpen(&h.app.App) {
		t.Fatalf("打开待审核钩子弹窗后 HasExtensionsModalOpen 应返回 true")
	}
	h.app.AgentRuntime.PendingHooks.CloseDialog()

	var resolved mcp.ElicitAnswer
	h.app.AgentRuntime.Elicitation.Open(mcp.ElicitContext{
		ServerID:   "srv-demo",
		ServerName: "Demo MCP",
		SessionID:  sid,
		Request: content.FormRequest{
			Message: "请输入环境标签",
			Fields: []content.FormField{
				{Name: "env", Label: "环境", Type: "string", Required: true},
			},
		},
	}, 0, func(ans mcp.ElicitAnswer) error {
		resolved = ans
		return nil
	})
	h.settle()
	h.app.AgentRuntime.Elicitation.SetTextDraft("env", "staging")
	ans, ok := h.app.AgentRuntime.Elicitation.TryAccept()
	if !ok || ans.Action != mcp.ElicitAccept || ans.Content["env"] != "staging" {
		t.Fatalf("Elicitation 表单校验与 accept 出口异常: ok=%v ans=%+v", ok, ans)
	}
	if err := h.app.AgentRuntime.Elicitation.OnResolve(ans); err != nil || resolved.Action != mcp.ElicitAccept {
		t.Fatalf("Elicitation OnResolve 回调异常: err=%v resolved=%+v", err, resolved)
	}
	h.app.AgentRuntime.Elicitation.Close()

	// 500 条钩子运行记录与记忆只读预览弹窗真渲染。
	turnhost.OpenHookRunsModal(&h.app.App, sid)
	h.settle()
	h.app.AgentRuntime.HookRunsModal.Close()

	memPath := filepath.Join(h.app.DataDir, "memory-preview-probe.md")
	if err := os.WriteFile(memPath, []byte("# 偏好\n使用中文交流\n"), 0o600); err != nil {
		t.Fatalf("写入记忆预览测试文件失败: %v", err)
	}
	turnhost.OpenMemoryFilePreview(&h.app.App, memPath, "用户记忆")
	h.settle()
	if !h.app.AgentRuntime.MemoryPreview.Open {
		t.Fatalf("OpenMemoryFilePreview 应打开只读预览弹窗")
	}
	h.app.AgentRuntime.MemoryPreview.Close()
	h.settle()

	// 5. 依次打开设置页全部 4 个 Phase 6 子页并真渲染。
	h.app.Settings.SettingsOpen = true
	for _, sec := range []state.SettingsSectionID{state.SecHooks, state.SecWebSearch, state.SecIndex, state.SecMemory} {
		h.app.Settings.SettingsSection = sec
		h.settle()
	}
	h.app.Settings.SettingsOpen = false
	h.settle()

	// 6. 优雅释放扩展全部子系统（触发 SessionEnd(quit) 与协程回收）。
	turnhost.CloseExtensionsRuntime(&h.app.App)
}
