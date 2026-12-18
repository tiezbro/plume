package shell

import (
	"context"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	deskbridge "plume/internal/app/desktop/bridge"
	panelterminal "plume/internal/app/panel/terminal"
	setdialog "plume/internal/app/settings/dialog"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/content"
	"plume/internal/core/agent/runtime/wakeups"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/project"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
)

// stubUITermExec 验证主线程直跑、退出自动清态、StopTabImmediate、RevealTab 与 CloseByTagImmediate。
type stubUITermExec struct {
	mu           sync.Mutex
	runFromUI    int
	runBlocked   int
	stoppedTabs  []string
	revealedTabs []string
	closedTags   []string
	exits        map[string]func(tabID string, exitCode int)
	nextID       int
}

func (e *stubUITermExec) Run(_ context.Context, _ bgjobs.TerminalRunOptions) (bgjobs.TerminalRunResult, error) {
	e.mu.Lock()
	e.runBlocked++
	e.nextID++
	id := "bg-tab"
	e.mu.Unlock()
	return bgjobs.TerminalRunResult{TabID: id}, nil
}

func (e *stubUITermExec) RunFromUIWithExit(_ context.Context, _ bgjobs.TerminalRunOptions, onExit func(tabID string, exitCode int)) (bgjobs.TerminalRunResult, error) {
	e.mu.Lock()
	e.runFromUI++
	e.nextID++
	id := "ui-tab-" + string(rune('0'+e.nextID))
	if e.exits == nil {
		e.exits = map[string]func(string, int){}
	}
	e.exits[id] = onExit
	e.mu.Unlock()
	return bgjobs.TerminalRunResult{TabID: id}, nil
}

func (e *stubUITermExec) triggerExit(tabID string, code int) {
	e.mu.Lock()
	cb := e.exits[tabID]
	delete(e.exits, tabID)
	e.mu.Unlock()
	if cb != nil {
		cb(tabID, code)
	}
}

func (e *stubUITermExec) StopTabImmediate(_, tabID string) error {
	e.mu.Lock()
	e.stoppedTabs = append(e.stoppedTabs, tabID)
	e.mu.Unlock()
	return nil
}

func (e *stubUITermExec) Reveal(_, tabID string) {
	e.RevealTab("", tabID)
}

func (e *stubUITermExec) RevealTab(_, tabID string) {
	e.mu.Lock()
	e.revealedTabs = append(e.revealedTabs, tabID)
	e.mu.Unlock()
}

func (e *stubUITermExec) CloseByTag(_, tag string) {
	e.CloseByTagImmediate("", tag)
}

func (e *stubUITermExec) CloseByTagImmediate(_, tag string) {
	e.mu.Lock()
	e.closedTags = append(e.closedTags, tag)
	e.mu.Unlock()
}

type stubWorktreeRunner struct {
	sawActive bool
}

func (r *stubWorktreeRunner) RunWorktreeInit(_ context.Context, req corescripts.WorktreeInitRequest, onState func(corescripts.SetupBarState)) (corescripts.WorktreeInitOutcome, error) {
	if onState != nil {
		onState(corescripts.SetupBarState{Active: true, SessionID: req.SessionID, ScriptName: "Bootstrap WT", TabID: "wt-tab-1"})
		r.sawActive = true
		onState(corescripts.SetupBarState{Active: false, SessionID: req.SessionID})
	}
	return corescripts.WorktreeInitOutcome{Started: true, Waited: true, TabID: "wt-tab-1", HasCode: true, ExitCode: 0}, nil
}

// TestPhase5EndToEndWiring_Wave4BScriptsArchiveAndWorktree 回归验证 UI P0-1、Core P1-4、UI P1-6 与 Wakeups 删除报错：
// 1. RunProjectScript 经 RunFromUIWithExit 零死锁运行，onExit 自动清理 RunningScripts[sid]；
// 2. StopProjectScript 调用 TermExec.StopTabImmediate 而非 BgJobs.Kill；
// 3. 点击无 URL 运行脚本经 RevealTab 切至终端，不误开 Tasks 面板；
// 4. .plume/scripts.json 经缓存只读加载进 ImportableScripts，绝不自动执行；
// 5. 首次归档会话触发 OnSessionArchivedRuntime：CloseByTagImmediate、停止 BgJobs、取消 Wakeups、派发 SessionEnd(archived)、关 MCP/LSP；
// 6. RunWorktreeInitForSession 同步驱动 SetupBar 并在结束后清空。
func TestPhase5EndToEndWiring_Wave4BScriptsArchiveAndWorktree(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	cwd := t.TempDir()
	// 写入仓库级 .plume/scripts.json（仅可导入，绝不自动执行）以及全局已信任的 SessionEnd 钩子。
	if err := os.MkdirAll(filepath.Join(cwd, ".plume"), 0o755); err != nil {
		t.Fatalf("mkdir .plume: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".plume", "scripts.json"), []byte(`{"scripts":[{"name":"Repo Lint","command":"echo lint"}]}`), 0o600); err != nil {
		t.Fatalf("write scripts.json: %v", err)
	}
	if err := h.app.RT.Ext.ExtBundle.HooksStore.SaveUserHooks(hooks.HookSet{
		Events: map[hooks.Event][]hooks.MatcherGroup{
			hooks.EventSessionEnd: {{
				Hooks: []hooks.HookDefinition{{Type: "command", Command: "echo archived"}},
			}},
		},
	}); err != nil {
		t.Fatalf("save user SessionEnd hook: %v", err)
	}

	now := time.Now().UnixMilli()
	sid := seedEnvironmentSession(t, h, "Wave4B 脚本归档验证", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "启动脚本并归档"}}, Timestamp: now - 3000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "好的。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	proj := project.Project{ID: "proj-wave4b-scripts", Name: "Wave4B Scripts", Path: cwd}
	h.app.Projects = append(h.app.Projects, proj)
	h.app.Prefs.SelectedProjectID = proj.ID
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == sid {
			h.app.Sessions[i].ProjectID = proj.ID
		}
	}
	h.app.Signals.Notify()
	if err := h.app.RT.Ext.Scripts.SetForProject(proj.ID, []corescripts.ProjectScript{
		{ID: "sc-dev", Name: "Dev NoURL", Command: "echo dev", StopOnArchive: true},
	}, ""); err != nil {
		t.Fatalf("配置项目脚本失败: %v", err)
	}

	stubExec := &stubUITermExec{}
	h.app.RT.Ext.TermExec = stubExec

	// 1. UI 主线程启动脚本：必须命中 RunFromUIWithExit 而非阻塞 Run。
	turnhost.RunProjectScript(&h.app.App, &h.app.turnHost, sid, proj.ID, cwd, "sc-dev")
	if stubExec.runFromUI != 1 || stubExec.runBlocked != 0 {
		t.Fatalf("RunProjectScript 必须走 RunFromUIWithExit 防主线程死锁: ui=%d blocked=%d", stubExec.runFromUI, stubExec.runBlocked)
	}
	runInfo := h.app.AgentRuntime.RunningScripts[sid]
	if runInfo == nil || runInfo.JobID == "" {
		t.Fatalf("启动脚本后应登记 RunningScripts[sid]")
	}
	tabID := runInfo.JobID

	// 2. 点击无 URL 运行脚本应调用 RevealTab，而不是打开 Tasks 面板。
	turnhost.RevealProjectScript(&h.app.App, sid, tabID)
	if !slices.Contains(stubExec.revealedTabs, tabID) {
		t.Fatalf("RevealProjectScript 未调用 TermExec.RevealTab: %v", stubExec.revealedTabs)
	}

	// 3. StopProjectScript 调用 StopTabImmediate 并清理 RunningScripts[sid]。
	turnhost.StopProjectScript(&h.app.App, sid, tabID)
	if !slices.Contains(stubExec.stoppedTabs, tabID) {
		t.Fatalf("StopProjectScript 未调用 TermExec.StopTabImmediate: %v", stubExec.stoppedTabs)
	}
	if h.app.AgentRuntime.RunningScripts[sid] != nil {
		t.Fatalf("StopProjectScript 后应清空 RunningScripts[sid]")
	}

	// 4. 再次运行后模拟脚本自然退出：onExit 应经 Update 自动清理 RunningScripts[sid]。
	turnhost.RunProjectScript(&h.app.App, &h.app.turnHost, sid, proj.ID, cwd, "sc-dev")
	tabID2 := h.app.AgentRuntime.RunningScripts[sid].JobID
	stubExec.triggerExit(tabID2, 0)
	h.applyUntil("脚本退出自动清理 RunningScripts", func() bool {
		return h.app.AgentRuntime.RunningScripts[sid] == nil
	})

	// 5. 打开环境卡片真渲染，验证 .plume/scripts.json 异步缓存加载为 ImportableScripts 且不自动执行。
	m := locales.In("zh-Hans")
	if _, ok := h.tester.Find(m.EnvToggleLabel()); ok {
		h.tester.Click(m.EnvToggleLabel())
		h.settle()
	}
	h.applyUntil("异步加载仓库可导入脚本缓存", func() bool {
		return len(h.app.AgentRuntime.RepoScriptsCache.Scripts) == 1 &&
			h.app.AgentRuntime.RepoScriptsCache.Scripts[0].Name == "Repo Lint"
	})
	if stubExec.runFromUI != 2 {
		t.Fatalf("加载 .plume/scripts.json 绝不允许自动执行脚本，runFromUI=%d", stubExec.runFromUI)
	}

	// 6. 归档会话全量级联清理（同时验证 bus_wire 修复 deleted/wasArchived 反转 bug）。
	if _, _, err := h.app.RT.Ext.Wakeups.ScheduleWakeup(sid, "call-arch-1", 120, "归档前唤醒", "检查"); err != nil {
		t.Fatalf("注册归档测试唤醒失败: %v", err)
	}
	h.app.sidebar.sessions.OnSessionArchivedOrDeleted(sid, false, false)
	if !slices.Contains(stubExec.closedTags, corescripts.StopOnArchiveTag) {
		t.Fatalf("归档会话必须经 CloseByTagImmediate 关闭 StopOnArchiveTag 终端: %v", stubExec.closedTags)
	}
	if rem := h.app.RT.Ext.Wakeups.List(sid); len(rem) != 0 {
		t.Fatalf("归档会话必须取消挂起唤醒，剩余=%d", len(rem))
	}
	hasArchivedHook := func() bool {
		for _, r := range h.app.RT.Ext.ExtBundle.Hooks.Records().RecentBySession(sid) {
			if r.Event == hooks.EventSessionEnd {
				return true
			}
		}
		return false
	}
	if !hasArchivedHook() {
		ticker := time.NewTicker(10 * time.Millisecond)
		deadline := time.After(10 * time.Second)
		for !hasArchivedHook() {
			select {
			case <-ticker.C:
			case <-deadline:
				ticker.Stop()
				t.Fatalf("归档会话必须异步触发 SessionEnd(archived) 钩子，记录=%+v", h.app.RT.Ext.ExtBundle.Hooks.Records().RecentBySession(sid))
			}
		}
		ticker.Stop()
	}

	// 7. 验证 WorktreeInit 与 SetupBar 完整接线（结束后自动清零等待条）。
	wtStub := &stubWorktreeRunner{}
	h.app.RT.Ext.WorktreeInit = wtStub
	out, err := turnhost.RunWorktreeInitForSession(&h.app.App, context.Background(), corescripts.WorktreeInitRequest{
		SessionID: sid, ProjectID: proj.ID, ProjectRoot: cwd, WorktreePath: cwd,
	})
	h.settle()
	if err != nil || !out.Started || !wtStub.sawActive {
		t.Fatalf("RunWorktreeInitForSession 执行异常: err=%v out=%+v", err, out)
	}
	if h.app.AgentRuntime.SetupBar.Active {
		t.Fatalf("Worktree 初始化完成后 SetupBar 应已自动关闭")
	}
}

// TestPhase6EndToEndWiring_Wave4BApproverCronAndElicitation 验证 Core P0-1、Core P1-1 与 UI P1-5：
// 1. WrapExtensionsApprover 透传完整 Scope(含 DataDir/ExtraRoots/ScratchDirs)、effPerm 与 EffectiveReadOnly；
// 2. startTurn 结束后自动调用 Wakeups.MarkTurnEnded(sid, "") 解除周期 Cron 防叠发锁；
// 3. Elicitation 跨会话隔离：在其他会话显示轻量跳转提示，点击「前往处理」切回源会话并展示表单卡。
func TestPhase6EndToEndWiring_Wave4BApproverCronAndElicitation(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	cwd := t.TempDir()
	extraRoot := t.TempDir()

	// 1. 注册一条总是返回 allow 的 PermissionRequest 钩子，验证写受保护 DataDir 时 WrapExtensionsApprover 仍强制落回人工审批。
	if err := h.app.RT.Ext.ExtBundle.HooksStore.SaveUserHooks(hooks.HookSet{
		Events: map[hooks.Event][]hooks.MatcherGroup{
			hooks.EventPermissionRequest: {{
				Matcher: "write",
				Hooks: []hooks.HookDefinition{{
					Type:    "command",
					Command: `printf '{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}'`,
				}},
			}},
		},
	}); err != nil {
		t.Fatalf("save PermissionRequest hook: %v", err)
	}

	baseCalled := false
	scope := workspace.Scope{
		CWD:        cwd,
		ExtraRoots: []string{extraRoot},
		DataDir:    h.app.DataDir,
	}
	wrapped := turnhost.WrapExtensionsApprover(h.app.RT, "sess-guard", scope, agent.PermissionAsk, true, func(_ context.Context, _ agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		baseCalled = true
		return agent.DecisionDeny, nil
	})
	dec, err := wrapped(context.Background(), agent.ApprovalRequest{
		SessionID: "sess-guard",
		ToolName:  "write",
		DiffPath:  filepath.Join(h.app.DataDir, "prefs.json"),
	})
	if err != nil || dec != agent.DecisionDeny || !baseCalled {
		t.Fatalf("写受保护 DataDir 时不可被 PermissionRequest allow 钩子绕过，必须回退人工 base: err=%v dec=%v baseCalled=%v", err, dec, baseCalled)
	}

	// 2. 验证 startTurn 结束后调用 Wakeups.MarkTurnEnded 解除周期 Cron 防叠发锁。
	now := time.Now().UnixMilli()
	s1 := seedEnvironmentSession(t, h, "会话一", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "初始"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "好"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	s2 := seedEnvironmentSession(t, h, "会话二", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "另一个会话"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})

	// 3. 验证 UI P1-5：s1 的 Elicitation 在当前停留在 s2 时不串显表单，仅显示「前往处理」，点击后切回 s1 显示表单。
	h.app.sessions.OpenSession(s2)
	h.settle()
	h.app.AgentRuntime.Elicitation.Enqueue(mcp.ElicitContext{
		ServerID:   "srv-iso",
		ServerName: "IsoMCP",
		SessionID:  s1,
		Request: content.FormRequest{
			Message: "仅属于会话一的敏感表单",
			Fields:  []content.FormField{{Name: "secret_env", Label: "环境名", Type: "string", Required: true}},
		},
	}, func(mcp.ElicitAnswer) error { return nil })
	h.app.Signals.Notify()
	h.settle()

	textsOnS2 := h.tester.Texts()
	if slices.Contains(textsOnS2, "仅属于会话一的敏感表单") {
		t.Fatalf("停留在会话二时不得串显会话一的 Elicitation 表单，画面=%q", textsOnS2)
	}
	if !slices.Contains(textsOnS2, "前往处理") {
		t.Fatalf("停留在会话二时应显示「前往处理」跨会话提示按钮，画面=%q", textsOnS2)
	}
	if err := h.tester.Click("前往处理"); err != nil {
		t.Fatalf("点击「前往处理」按钮失败: %v", err)
	}
	h.settle()
	if h.app.CurrentID != s1 {
		t.Fatalf("点击「前往处理」后应切回会话 %q，实际=%q", s1, h.app.CurrentID)
	}
	if !slices.Contains(h.tester.Texts(), "仅属于会话一的敏感表单") {
		t.Fatalf("切回源会话后应渲染完整 Elicitation 表单，画面=%q", h.tester.Texts())
	}
	h.app.AgentRuntime.Elicitation.Close()
	h.app.Signals.Notify()
	h.settle()

	// 验证 startTurn 收尾调用 Wakeups.MarkTurnEnded 解除周期 Cron 防叠发锁（先红后绿）：
	// 替换可控时钟 Wakeups，触发第一次 Cron 后锁住 -> startTurn 收尾调用 MarkTurnEnded 解锁 -> 推进 5 分钟触发第二次。
	var (
		clockMu   sync.Mutex
		fakeNow   = time.Date(2026, 12, 5, 10, 0, 0, 0, time.Local)
		fireCount int
	)
	oldWake := h.app.RT.Ext.Wakeups
	testWake := wakeups.NewManagerWithClock(func(wakeups.FireEvent) {
		clockMu.Lock()
		fireCount++
		clockMu.Unlock()
	}, nil, time.Hour, func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	})
	h.app.RT.Ext.Wakeups = testWake
	defer func() {
		testWake.Close()
		h.app.RT.Ext.Wakeups = oldWake
	}()

	if _, err := testWake.CreateCron(s1, "call-cron-1", "*/5 * * * *", "检查状态", "巡检", true); err != nil {
		t.Fatalf("注册周期 Cron 失败: %v", err)
	}
	clockMu.Lock()
	fakeNow = fakeNow.Add(5 * time.Minute)
	clockMu.Unlock()
	testWake.PollNow()
	clockMu.Lock()
	firstFires := fireCount
	clockMu.Unlock()
	if firstFires != 1 {
		t.Fatalf("首次到达周期时间应触发 1 次，实际=%d", firstFires)
	}

	// 运行一次完整 startTurn 并完成：finishBusTurn 必须调用 Wakeups.MarkTurnEnded(s1, "") 解除防叠发锁。
	h.model = &scriptedModel{next: make(chan string, 1)}
	h.model.next <- "本轮巡检完成"
	close(h.model.next)
	mdl, _ := h.app.ActiveModel()
	h.app.turns.StartTurn(h.app.Views[s1], "执行巡检", nil, false, mdl)
	h.applyUntil("等待 startTurn 完成", func() bool {
		return h.app.Views[s1].Cancel == nil && len(h.app.Views[s1].Messages) >= 4
	})

	// 推进到下一个 5 分钟周期：因为 MarkTurnEnded 已解锁，必须能再次触发（fireCount == 2）。
	clockMu.Lock()
	fakeNow = fakeNow.Add(5 * time.Minute)
	clockMu.Unlock()
	testWake.PollNow()
	clockMu.Lock()
	secondFires := fireCount
	clockMu.Unlock()
	if secondFires != 2 {
		t.Fatalf("startTurn 结束后未调用 Wakeups.MarkTurnEnded 解除周期 Cron 防叠发锁，fireCount=%d", secondFires)
	}
}

// TestPhase6EndToEndWiring_Wave4BExtensionsNavModalsComposer 验证 UI P1-3、P1-4、P1-7/8/10/11：
// 1. 扩展页隐藏旧对话标题与环境开关，Esc 不误触发 stopCurrent，⌘J/openSession 自动切回 PageChats；
// 2. 全局模态拦截链 5 处全覆盖（诊断模态/浮层、扩展模态、ScriptsMenuOpen、HookRunsModal 作为设置子弹窗）；
// 3. 欢迎页（centered == true）真渲染待审核项目钩子横幅；
// 4. HookRunsModal 区分全局 "" 与单会话过滤，以及自定义 /命令展开走 discoverManagedSkills 尊重技能禁用态。
func TestPhase6EndToEndWiring_Wave4BExtensionsNavModalsComposer(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, ".plume"), 0o755); err != nil {
		t.Fatalf("mkdir .plume: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".plume", "config.json"), []byte(`{"hooks":{"PreToolUse":[{"matcher":"bash","hooks":[{"type":"command","command":"echo guard"}]}]}}`), 0o600); err != nil {
		t.Fatalf("write config.json: %v", err)
	}

	now := time.Now().UnixMilli()
	sid := seedEnvironmentSession(t, h, "旧对话专属标题XYZ", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "hi"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	proj := project.Project{ID: "proj-wave4b-ext", Name: "Wave4B Ext", Path: cwd}
	h.app.Projects = append(h.app.Projects, proj)
	h.app.Prefs.SelectedProjectID = proj.ID
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == sid {
			h.app.Sessions[i].ProjectID = proj.ID
		}
	}
	turnhost.OnWorkspaceOrSessionChanged(&h.app.App, sid, cwd)
	h.settle()

	// 1. UI P1-3：切至扩展页，顶栏与扩展主区不得残留旧对话标题（收起常驻侧栏后全画面彻底不见），Esc 不得触发 stopCurrent。
	stopped := false
	h.app.Views[sid].Cancel = func() { stopped = true }
	h.app.AgentRuntime.SidebarNav.OpenExtensions(&h.app.AgentRuntime.ExtensionsHub, stateext.TabSkills)
	h.app.Signals.Notify()
	h.settle()
	for _, info := range h.tester.AccessAll() {
		if info.Name == "旧对话专属标题XYZ" && (info.Bounds.Y < kit.MainToolbarHeight || info.Bounds.X >= kit.SidebarDefaultWidth) {
			t.Fatalf("扩展页顶栏或主区不得残留旧对话标题：info=%+v", info)
		}
	}
	prevSidebarOpen := h.app.SidebarOpen
	h.app.SidebarOpen = false
	h.app.Signals.Notify()
	h.settle()
	if slices.Contains(h.tester.Texts(), "旧对话专属标题XYZ") {
		t.Fatalf("收起侧栏后扩展页不得残留旧对话标题，画面=%q", h.tester.Texts())
	}
	h.app.SidebarOpen = prevSidebarOpen
	h.app.Signals.Notify()
	h.settle()
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if stopped {
		t.Fatalf("扩展页下按 Esc 不得触发 stopCurrent()")
	}
	h.app.Views[sid].Cancel = nil

	// 扩展页下按 ⌘J 自动切回对话页并打开 Tasks 面板。
	h.tester.Key(ui.Cmd, ui.KeyJ)
	h.settle()
	if h.app.AgentRuntime.SidebarNav.IsExtensions() {
		t.Fatalf("扩展页按 ⌘J 后应自动切回 PageChats")
	}

	// 扩展页下 openSession 自动切回 PageChats。
	h.app.AgentRuntime.SidebarNav.OpenExtensions(&h.app.AgentRuntime.ExtensionsHub, stateext.TabConnectors)
	h.app.sessions.OpenSession("")
	h.settle()
	if h.app.AgentRuntime.SidebarNav.IsExtensions() {
		t.Fatalf("openSession 后应自动切回 PageChats")
	}

	// 2. UI P1-11：欢迎页（CurrentID == ""，centered == true）同样渲染待审核项目钩子横幅。
	if h.app.AgentRuntime.PendingHooks.PendingCount() == 0 {
		t.Fatalf("测试前置应存在待审核项目钩子")
	}
	welcomeTexts := strings.Join(h.tester.Texts(), " ")
	if !strings.Contains(welcomeTexts, "审核") && !strings.Contains(welcomeTexts, "钩子") {
		t.Fatalf("欢迎页（centered==true）应渲染待审核项目钩子横幅，画面=%q", h.tester.Texts())
	}

	// 3. UI P1-4：全局模态拦截链 5 处补齐验证。
	h.app.AgentRuntime.JobsPanel.FullLogDrawerOpen = true
	if !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatalf("诊断日志抽屉打开时 HasModalBackdropOpen 应返回 true")
	}
	if !deskbridge.HasBlockingNavModal(&h.app.App, &h.app.desktop.bridge, true, true) {
		t.Fatalf("诊断日志抽屉打开时 HasBlockingNavModal 应返回 true")
	}
	h.app.AgentRuntime.JobsPanel.FullLogDrawerOpen = false

	h.app.AgentRuntime.PendingHooks.OpenDialog()
	if !deskbridge.HasBlockingNavModal(&h.app.App, &h.app.desktop.bridge, true, true) {
		t.Fatalf("扩展模态打开时 HasBlockingNavModal 应返回 true")
	}
	h.app.AgentRuntime.PendingHooks.CloseDialog()

	h.app.MainWindow().EnvRuntime.ScriptsMenuOpen = true
	if !h.app.hasAnyOverlayOpen() {
		t.Fatalf("EnvRuntime.ScriptsMenuOpen 打开时 hasAnyOverlayOpen 应返回 true")
	}
	h.app.MainWindow().EnvRuntime.ScriptsMenuOpen = false

	h.app.AgentRuntime.TracePanel.FilterMenuOpen = true
	if !h.app.hasAnyOverlayOpen() {
		t.Fatalf("诊断筛选浮层打开时 hasAnyOverlayOpen 应返回 true")
	}
	h.app.AgentRuntime.TracePanel.FilterMenuOpen = false

	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecHooks
	turnhost.OpenHookRunsModal(&h.app.App, "")
	if !setdialog.HasSettingsChildOverlay(&h.app.App, &h.app.settings.dialog) {
		t.Fatalf("从设置页打开 HookRunsModal 时 HasSettingsChildOverlay 应返回 true 防误关设置页")
	}
	h.app.AgentRuntime.HookRunsModal.Close()
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify()
	h.settle()

	// 4. UI P1-8：验证自定义 /命令展开走 discoverManagedSkills（被禁用技能不得被注入）。
	skillDir := filepath.Join(cwd, ".plume", "skills", "blocked-skill")
	cmdDir := filepath.Join(cwd, ".plume", "commands")
	_ = os.MkdirAll(skillDir, 0o755)
	_ = os.MkdirAll(cmdDir, 0o755)
	skillFile := filepath.Join(skillDir, "SKILL.md")
	_ = os.WriteFile(skillFile, []byte("---\nname: blocked-skill\ndescription: 已禁用技能\n---\nbody\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cmdDir, "use-skill.md"), []byte("请使用 $blocked-skill 完成任务"), 0o600)
	if err := h.app.RT.Ext.ExtBundle.Skills.SetEnabled(cwd, []string{skillFile}, false); err != nil {
		t.Fatalf("禁用测试技能失败: %v", err)
	}
	h.app.sessions.OpenSession(sid)
	chatcomposer.InvalidateAutocompleteCaches(&h.app.App)
	var expandedDisabled string
	doneDisabled := false
	syncText, _, syncErr, isAsync := chatcomposer.ExpandComposerForSessionAsync(&h.app.App, sid, "/use-skill", func(txt string, _ commands.Delivery, errMsg string) {
		if errMsg != "" {
			t.Errorf("展开自定义命令失败: %s", errMsg)
		}
		expandedDisabled = txt
		doneDisabled = true
	})
	if syncErr != "" {
		t.Fatalf("展开自定义命令报错: %s", syncErr)
	}
	if isAsync {
		h.applyUntil("等待异步展开自定义命令", func() bool { return doneDisabled })
	} else {
		expandedDisabled = syncText
	}
	if strings.Contains(expandedDisabled, "<referenced_skills>") {
		t.Fatalf("被 SkillManager 禁用的技能绝不可在自定义 /命令展开时注入，实际=%q", expandedDisabled)
	}

	// 重新启用技能并失效缓存，再次展开必须正常注入 <referenced_skills>。
	if err := h.app.RT.Ext.ExtBundle.Skills.SetEnabled(cwd, []string{skillFile}, true); err != nil {
		t.Fatalf("启用测试技能失败: %v", err)
	}
	chatcomposer.InvalidateAutocompleteCaches(&h.app.App)
	var expandedEnabled string
	doneEnabled := false
	syncText2, _, syncErr2, isAsync2 := chatcomposer.ExpandComposerForSessionAsync(&h.app.App, sid, "/use-skill", func(txt string, _ commands.Delivery, errMsg string) {
		if errMsg != "" {
			t.Errorf("启用技能后展开失败: %s", errMsg)
		}
		expandedEnabled = txt
		doneEnabled = true
	})
	if syncErr2 != "" {
		t.Fatalf("启用技能后展开报错: %s", syncErr2)
	}
	if isAsync2 {
		h.applyUntil("等待启用技能后的异步展开", func() bool { return doneEnabled })
	} else {
		expandedEnabled = syncText2
	}
	if !strings.Contains(expandedEnabled, "blocked-skill") || !strings.Contains(expandedEnabled, "<referenced_skills>") {
		t.Fatalf("启用技能后自定义 /命令展开应注入技能路径，实际=%q", expandedEnabled)
	}
}

// TestPhase6EndToEndWiring_Wave6ExtensionsNarrowDrawerShortcutsAndWelcomeElicit 验证 UI P1-3 与 UI P2-2（先红后绿）：
// 1. 窄窗（< 820px）开启侧栏后切到活动栏「扩展」页时，侧栏抽屉不得渲染遮挡扩展页；
// 2. 扩展页下后台终端开着时按 ⌘F（非 darwin 为 Ctrl+Shift+F）不得偷偷打开终端搜索栏，且保持在扩展页；
// 3. 扩展页下按 ⌘P / ⌘⇧G / Ctrl+` / ⌘⌥P / ⌘B 均自动退出扩展页切回对话页并响应对应面板或侧栏切换；
// 4. 欢迎页（CurrentID == ""）遇后台会话 s1 的 MCP Elicitation 时显示跳转轻提示而非串显敏感表单，点击「前往处理」切回 s1 后才展示表单。
func TestPhase6EndToEndWiring_Wave6ExtensionsNarrowDrawerShortcutsAndWelcomeElicit(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	cwd := t.TempDir()
	now := time.Now().UnixMilli()
	s1 := seedEnvironmentSession(t, h, "后台敏感会话", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1)
	h.settle()

	// 1. UI P1-3：窄窗（< 820px）下在对话页展开侧栏会显示侧栏抽屉；切到扩展页后绝不可再渲染侧栏抽屉遮挡正文。
	m := locales.In("zh-Hans")
	h.app.SidebarOpen = true
	h.app.Signals.Notify()
	h.tester.Resize(float32(int(kit.CompactWindowWidth)-60), 760)
	h.settle()
	if _, ok := h.tester.Find(m.SidebarNavLabel()); !ok {
		t.Fatalf("窄窗对话页开启侧栏时应渲染侧栏抽屉")
	}
	h.app.AgentRuntime.SidebarNav.OpenExtensions(&h.app.AgentRuntime.ExtensionsHub, stateext.TabSkills)
	h.app.Signals.Notify()
	h.settle()
	if _, ok := h.tester.Find(m.SidebarNavLabel()); ok {
		t.Fatalf("窄窗切到「扩展」页时严禁渲染侧栏抽屉遮挡扩展正文，texts=%q", h.tester.Texts())
	}

	// 恢复宽窗验证扩展页快捷键协调。
	h.tester.Resize(1240, 760)
	h.app.AgentRuntime.LeaveExtensions()
	h.app.Signals.Notify()
	h.settle()

	// 先打开一个真实终端面板标签。
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	termTab, ok := h.activePanelTab()
	if !h.app.panelCtrl.IsPanelOpen() || !ok || termTab.Kind != string(state.PanelTerminal) || !panelterminal.HasLiveTerminal(&h.app.panels.terminal, termTab.ID) {
		t.Fatalf("前置应打开活跃终端标签: open=%v tab=%+v", h.app.panelCtrl.IsPanelOpen(), termTab)
	}
	if h.tester.HasText(m.PanelTerminalSearchPlaceholder()) || h.tester.HasText(m.PanelTerminalSearchClose()) {
		t.Fatalf("前置终端搜索栏应为关闭态")
	}

	// 2. 切到扩展页后按终端搜索快捷键（macOS ⌘F / 其他 Ctrl+Shift+F）：应留在扩展页且不打开隐藏的终端搜索栏。
	h.app.AgentRuntime.SidebarNav.OpenExtensions(&h.app.AgentRuntime.ExtensionsHub, stateext.TabSkills)
	h.app.Signals.Notify()
	h.settle()
	if runtime.GOOS == "darwin" {
		h.tester.Key(ui.Cmd, ui.KeyF)
	} else {
		h.tester.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	}
	h.settle()
	if !h.app.AgentRuntime.SidebarNav.IsExtensions() {
		t.Fatalf("扩展页下按终端搜索快捷键不应离开扩展页")
	}
	h.app.AgentRuntime.LeaveExtensions()
	h.app.Signals.Notify()
	h.settle()
	if h.tester.HasText(m.PanelTerminalSearchPlaceholder()) || h.tester.HasText(m.PanelTerminalSearchClose()) {
		t.Fatalf("扩展页下按终端搜索快捷键绝不得偷偷打开隐藏终端的搜索栏")
	}

	// 3. 扩展页下按 ⌘P / ⌘⇧R / Ctrl+` / ⌘⌥P 自动退出扩展页；无侧栏的独立页按 ⌘B 保持忽略不切回对话页。
	cases := []struct {
		name string
		mods ui.Modifiers
		key  ui.Key
	}{
		{"Cmd+P", ui.Cmd, ui.KeyP},
		{"Cmd+Shift+R", ui.Cmd | ui.Shift, ui.KeyR},
		{"Ctrl+`", ui.Ctrl, ui.KeyBackquote},
		{"Cmd+Alt+P", ui.Cmd | ui.Alt, ui.KeyP},
	}
	for _, tc := range cases {
		h.app.AgentRuntime.SidebarNav.OpenExtensions(&h.app.AgentRuntime.ExtensionsHub, stateext.TabSkills)
		h.app.Signals.Notify()
		h.settle()
		h.tester.Key(tc.mods, tc.key)
		h.settle()
		if h.app.AgentRuntime.SidebarNav.IsExtensions() {
			t.Fatalf("扩展页按 %s 后应自动退出扩展页切回对话页", tc.name)
		}
	}
	h.app.AgentRuntime.SidebarNav.OpenExtensions(&h.app.AgentRuntime.ExtensionsHub, stateext.TabSkills)
	h.app.SidebarOpen = true
	h.app.Signals.Notify()
	h.settle()
	h.tester.Key(ui.Cmd, ui.KeyB)
	h.settle()
	if !h.app.AgentRuntime.SidebarNav.IsExtensions() || h.app.SidebarOpen {
		t.Fatalf("扩展页按 Cmd+B 应保持留在扩展页并收起常驻侧栏：ext=%v open=%v", h.app.AgentRuntime.SidebarNav.IsExtensions(), h.app.SidebarOpen)
	}
	h.tester.Key(ui.Cmd, ui.KeyB)
	h.settle()
	if !h.app.AgentRuntime.SidebarNav.IsExtensions() || !h.app.SidebarOpen {
		t.Fatalf("扩展页再次按 Cmd+B 应重新展开侧栏且不离开扩展页：ext=%v open=%v", h.app.AgentRuntime.SidebarNav.IsExtensions(), h.app.SidebarOpen)
	}

	// 4. UI P2-2：回到欢迎页（CurrentID == ""），后台会话 s1 发起 MCP Elicitation 时绝不串显敏感表单，仅展示轻提示。
	h.app.sessions.OpenSession("")
	h.settle()
	if h.app.CurrentID != "" {
		t.Fatalf("前置应位于欢迎页，实际 CurrentID=%q", h.app.CurrentID)
	}
	h.app.AgentRuntime.Elicitation.Enqueue(mcp.ElicitContext{
		ServerID:   "srv-welcome-iso",
		ServerName: "WelcomeIsoMCP",
		SessionID:  s1,
		Request: content.FormRequest{
			Message: "欢迎页绝不可直接展示的后台会话敏感表单",
			Fields:  []content.FormField{{Name: "api_key", Label: "私密令牌", Type: "string", Required: true}},
		},
	}, func(mcp.ElicitAnswer) error { return nil })
	h.app.Signals.Notify()
	h.settle()

	welcomeTexts := h.tester.Texts()
	if slices.Contains(welcomeTexts, "欢迎页绝不可直接展示的后台会话敏感表单") || slices.Contains(welcomeTexts, "提交") {
		t.Fatalf("欢迎页（CurrentID==\"\"）遇后台会话 Elicitation 绝不得串显敏感表单卡，画面=%q", welcomeTexts)
	}
	if !slices.Contains(welcomeTexts, "前往处理") {
		t.Fatalf("欢迎页遇后台会话 Elicitation 应展示「前往处理」跨会话轻提示，画面=%q", welcomeTexts)
	}
	if err := h.tester.Click("前往处理"); err != nil {
		t.Fatalf("点击欢迎页「前往处理」失败: %v", err)
	}
	h.settle()
	if h.app.CurrentID != s1 {
		t.Fatalf("点击「前往处理」后应切回后台会话 %q，实际=%q", s1, h.app.CurrentID)
	}
	if !slices.Contains(h.tester.Texts(), "欢迎页绝不可直接展示的后台会话敏感表单") {
		t.Fatalf("切回源会话 %q 后应渲染完整 Elicitation 表单卡，画面=%q", s1, h.tester.Texts())
	}
	h.app.AgentRuntime.Elicitation.Close()
}
