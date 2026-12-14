// t4_locale_matrix_panels_test.go 实现需求 #011 T4 四行交互矩阵的矩阵 3（开始页与六大右侧面板）
// 与矩阵 4（内置功能页、SD-1 编辑连接器与主/会话/面板三窗独立根计数与焦点切换）。
package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	panelskinstudio "plume/internal/app/panel/skinstudio"
	panelterminal "plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/store"
	corewf "plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func initT4GitRepoWithChange(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "t4@example.com")
	runGit("config", "user.name", "T4 Tester")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\nworld\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestT4Matrix3RightPanelStartAndSixPanelsWithThemeAndLocale 覆盖矩阵行 3：
// 右侧开始页 + 文件/Git/计划/预览/终端/皮肤 6 个面板，覆盖有内容、空态与动态数量，同步执行中→英→中与明暗主题切换。
func TestT4Matrix3RightPanelStartAndSixPanelsWithThemeAndLocale(t *testing.T) {
	zh, en := locales.In("zh-Hans"), locales.In("en")

	t.Run("开始页_搜索词与焦点保留", func(t *testing.T) {
		h := newT4Harness(t)
		projDir := t.TempDir()
		proj := project.Project{ID: "proj-start", Name: "StartProj", Path: projDir}
		h.app.Projects = []project.Project{proj}
		h.app.Sessions = []session.Summary{{ID: "s-start", Title: "Start Chat", ProjectID: proj.ID, CWD: projDir, UpdatedAt: time.Now().UnixMilli()}}
		h.app.CurrentID = "s-start"
		h.app.Views["s-start"] = &state.SessionView{Id: "s-start"}
		h.app.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainPanel)
		h.settle()

		clickOrFatal(t, h, zh.PanelToggleOpen())
		sp := h.app.panelCtrl.StartPane()
		if !sp.QueryHandle.Valid() {
			t.Fatal("开始页搜索框未挂载")
		}
		sp.QueryHandle.Focus()
		h.tester.Frame()
		h.tester.Type("git")
		h.tester.Frame()
		initHandle := sp.QueryHandle
		rootBefore := h.viewRuns

		assertT4HasAnyTextOrLabel(t, "开始页-中文", h.tester, "自定义分区", "清除搜索", "Git")

		h.app.setThemeSource(mygo.ThemeDark)
		h.tester.SetLocale("en")
		h.settle()
		if h.viewRuns != rootBefore {
			t.Fatalf("开始页切英文+深色发生根重建：%d -> %d", rootBefore, h.viewRuns)
		}
		if sp.Query != "git" || sp.QueryHandle != initHandle || !sp.QueryHandle.Focused() {
			t.Fatalf("开始页切语言丢失搜索词或焦点：query=%q sameEl=%v focused=%v",
				sp.Query, sp.QueryHandle == initHandle, sp.QueryHandle.Focused())
		}
		assertT4HasAnyTextOrLabel(t, "开始页-英文", h.tester, "Customize Sections", "Clear search", "Git")

		h.app.setThemeSource(mygo.ThemeLight)
		h.tester.SetLocale("zh-Hans")
		h.settle()
		if h.viewRuns != rootBefore || sp.Query != "git" || !sp.QueryHandle.Focused() {
			t.Fatalf("开始页切回中文异常：root=%d->%d query=%q focused=%v",
				rootBefore, h.viewRuns, sp.Query, sp.QueryHandle.Focused())
		}
		assertT4HasAnyTextOrLabel(t, "开始页-回中文", h.tester, "自定义分区", "清除搜索", "Git")
		assertT4CleanSignals(t, "矩阵3-开始页", h.tester)
	})

	t.Run("文件面板_选中保留与工具栏按钮", func(t *testing.T) {
		h := newT4Harness(t)
		dir := t.TempDir()
		alphaPath := filepath.Join(dir, "alpha.go")
		if err := os.WriteFile(alphaPath, []byte("package demo\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		panelfiles.OpenFilesPanelFor(&h.app.App, &h.app.panels.files, dir, nil)
		h.applyUntil("等待文件面板目录加载完成", func() bool {
			if _, ok := h.findPanelTab(state.PanelFiles); !ok {
				return false
			}
			h.tester.Frame()
			return h.tester.HasText("alpha.go")
		})
		h.settle()
		tab, ok := h.findPanelTab(state.PanelFiles)
		if !ok {
			t.Fatal("文件面板未打开")
		}
		if err := h.tester.RightClick("alpha.go"); err == nil {
			h.tester.CloseMenu()
		}
		h.settle()
		rootBefore := h.viewRuns

		assertT4HasAnyTextOrLabel(t, "文件面板-中文", h.tester, zh.MenuProjectFiles(), zh.FilesNewFileLabel(), "alpha.go")

		h.app.setThemeSource(mygo.ThemeDark)
		h.tester.SetLocale("en")
		h.settle()
		if cur, ok := h.findPanelTab(state.PanelFiles); h.viewRuns != rootBefore || !ok || cur.ID != tab.ID {
			t.Fatalf("文件面板切英文异常：root=%d->%d tab=%+v", rootBefore, h.viewRuns, cur)
		}
		assertT4HasAnyTextOrLabel(t, "文件面板-英文", h.tester, en.MenuProjectFiles(), en.FilesNewFileLabel(), "alpha.go")

		h.app.setThemeSource(mygo.ThemeLight)
		h.tester.SetLocale("zh-Hans")
		h.settle()
		if cur, ok := h.findPanelTab(state.PanelFiles); h.viewRuns != rootBefore || !ok || cur.ID != tab.ID {
			t.Fatalf("文件面板切回中文异常：root=%d->%d tab=%+v", rootBefore, h.viewRuns, cur)
		}
		assertT4HasAnyTextOrLabel(t, "文件面板-回中文", h.tester, zh.MenuProjectFiles(), zh.FilesNewFileLabel())
		assertT4CleanSignals(t, "矩阵3-文件面板", h.tester)
	})

	t.Run("Git面板_空态非仓库与有变更仓库", func(t *testing.T) {
		h := newT4Harness(t)
		plainDir := t.TempDir()
		panelgit.OpenGitPanelFor(&h.app.App, &h.app.panels.git, plainDir)
		h.applyUntil("等待非仓库 Git 检测完成", func() bool {
			if _, ok := h.findPanelTab(state.PanelGit); !ok {
				return false
			}
			h.tester.Frame()
			return h.tester.HasText(zh.GitNoRepoTitle())
		})
		h.settle()
		rootBefore := h.viewRuns
		assertT4HasAnyTextOrLabel(t, "Git空态-中文", h.tester, zh.GitNoRepoTitle())

		h.app.setThemeSource(mygo.ThemeDark)
		h.tester.SetLocale("en")
		h.settle()
		assertT4HasAnyTextOrLabel(t, "Git空态-英文", h.tester, en.GitNoRepoTitle())

		h.app.setThemeSource(mygo.ThemeLight)
		h.tester.SetLocale("zh-Hans")
		h.settle()
		assertT4HasAnyTextOrLabel(t, "Git空态-回中文", h.tester, zh.GitNoRepoTitle())

		// 切至有变更文件的真实仓库，验证变更文件保留与词条双语更新。
		repoDir := initT4GitRepoWithChange(t)
		panelgit.OpenGitPanelFor(&h.app.App, &h.app.panels.git, repoDir)
		h.applyUntil("等待真实 Git 仓库状态加载", func() bool {
			if _, ok := h.findPanelTab(state.PanelGit); !ok {
				return false
			}
			h.tester.Frame()
			return h.tester.HasText("README.md")
		})
		h.settle()
		assertT4HasAnyTextOrLabel(t, "Git有内容-中文", h.tester, zh.GitDiffFileCount(1), zh.GitStageAll(), zh.GitScopeUnstaged(), "README.md")

		h.tester.SetLocale("en")
		h.settle()
		assertT4HasAnyTextOrLabel(t, "Git有内容-英文", h.tester, en.GitDiffFileCount(1), en.GitStageAll(), en.GitScopeUnstaged(), "README.md")

		h.tester.SetLocale("zh-Hans")
		h.settle()
		assertT4HasAnyTextOrLabel(t, "Git有内容-回中文", h.tester, zh.GitDiffFileCount(1), zh.GitStageAll(), "README.md")
		if h.viewRuns != rootBefore {
			t.Fatalf("Git 面板往返发生根重建：%d -> %d", rootBefore, h.viewRuns)
		}
		assertT4CleanSignals(t, "矩阵3-Git面板", h.tester)
	})

	t.Run("计划面板_动态步骤计数与选中保留", func(t *testing.T) {
		h := newT4Harness(t)
		sid := "s-t4-plan"
		h.app.Sessions = []session.Summary{{ID: sid, Title: "Plan Chat", UpdatedAt: time.Now().UnixMilli()}}
		h.app.CurrentID = sid
		h.app.Views[sid] = &state.SessionView{Id: sid}
		h.app.AgentRuntime.Workflow.EnsureInit()
		h.app.AgentRuntime.Workflow.Plans.LoadDraft(sid, "req-t4-plan", &corewf.UnifiedPlan{
			PlanID: "plan-t4", SessionID: sid, Title: "Locale Matrix Plan", Phase: corewf.PhaseDraft,
			Steps: []corewf.PlanStep{
				{ID: "st-1", Title: "Audit frozen labels", Files: []string{"a.go"}, State: corewf.TodoPending},
				{ID: "st-2", Title: "Verify round trip", Files: []string{"b.go"}, State: corewf.TodoPending},
			},
		})
		h.app.AgentRuntime.Workflow.Plans.SelectStep(sid, "st-1")
		h.app.openPlanPanel(sid, "req-t4-plan", "Locale Matrix Plan", "", "")
		h.app.Signals.Notify(kit.DomainPanel, kit.DomainChat)
		h.settle()

		rootBefore := h.viewRuns
		assertT4HasAnyTextOrLabel(t, "计划面板-中文", h.tester,
			zh.PlanDetailStepCounter(1, 2), zh.PlanNodeDesignHeading(), zh.PlanNodeFilesHeading(),
		)

		h.app.setThemeSource(mygo.ThemeDark)
		h.tester.SetLocale("en")
		h.settle()
		assertT4HasAnyTextOrLabel(t, "计划面板-英文", h.tester,
			en.PlanDetailStepCounter(1, 2), en.PlanNodeDesignHeading(), en.PlanNodeFilesHeading(),
		)

		h.app.setThemeSource(mygo.ThemeLight)
		h.tester.SetLocale("zh-Hans")
		h.settle()
		assertT4HasAnyTextOrLabel(t, "计划面板-回中文", h.tester, zh.PlanDetailStepCounter(1, 2), zh.PlanNodeDesignHeading())
		if h.viewRuns != rootBefore {
			t.Fatalf("计划面板往返发生根重建：%d -> %d", rootBefore, h.viewRuns)
		}
		assertT4CleanSignals(t, "矩阵3-计划面板", h.tester)
	})

	t.Run("预览面板_失败空态与代码预览态", func(t *testing.T) {
		h := newT4Harness(t)
		missingPath := filepath.Join(t.TempDir(), "does-not-exist.go")
		panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, missingPath)
		h.applyUntil("等待预览失败态返回", func() bool {
			if _, ok := h.findPanelTab(state.PanelPreview); !ok {
				return false
			}
			h.tester.Frame()
			return h.tester.HasText(zh.PreviewOpenFailedTitle())
		})
		h.settle()
		rootBefore := h.viewRuns

		assertT4HasAnyTextOrLabel(t, "预览失败态-中文", h.tester, zh.PreviewOpenFailedTitle(), zh.CommonRetry())

		h.app.setThemeSource(mygo.ThemeDark)
		h.tester.SetLocale("en")
		h.settle()
		assertT4HasAnyTextOrLabel(t, "预览失败态-英文", h.tester, en.PreviewOpenFailedTitle(), en.CommonRetry())

		h.app.setThemeSource(mygo.ThemeLight)
		h.tester.SetLocale("zh-Hans")
		h.settle()
		assertT4HasAnyTextOrLabel(t, "预览失败态-回中文", h.tester, zh.PreviewOpenFailedTitle(), zh.CommonRetry())

		codePath := filepath.Join(t.TempDir(), "demo.go")
		if err := os.WriteFile(codePath, []byte("package demo\nfunc Hi() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, codePath)
		h.applyUntil("等待代码预览文件加载", func() bool {
			tab, ok := h.activePanelTab()
			if !ok || tab.Kind != string(state.PanelPreview) || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(codePath) {
				return false
			}
			h.tester.Frame()
			return !h.tester.HasText(zh.PreviewLoading())
		})
		h.settle()
		tab, ok := h.activePanelTab()
		if !ok || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(codePath) {
			t.Fatalf("代码预览未加载目标文件：%v", tab)
		}
		h.tester.SetLocale("en")
		h.settle()
		h.tester.SetLocale("zh-Hans")
		h.settle()
		if h.viewRuns != rootBefore || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(codePath) {
			t.Fatalf("预览面板往返异常：root=%d->%d path=%q", rootBefore, h.viewRuns, h.panelTabTooltip(tab))
		}
		assertT4CleanSignals(t, "矩阵3-预览面板", h.tester)
	})

	t.Run("终端面板_保活实例与退出码动态文案", func(t *testing.T) {
		h := newT4Harness(t)
		var spawnedTerms []*terminal.Terminal
		h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
			opts.Command = []string{"/bin/sh", "-c", "exit 2"}
			opts.Dir = h.app.DataDir
			opts.ShellIntegration = false
			term, err := terminal.New(opts)
			if err == nil {
				spawnedTerms = append(spawnedTerms, term)
			}
			return term, err
		}
		clickOrFatal(t, h, zh.PanelToggleOpen())
		clickOrFatal(t, h, zh.PanelTerminalTitle())
		tab, ok := h.findPanelTab(state.PanelTerminal)
		if !ok || !panelterminal.HasLiveTerminal(&h.app.panels.terminal, tab.ID) {
			t.Fatal("终端面板未启动")
		}
		h.applyUntil("等待终端进程以退出码 2 退出", func() bool {
			h.tester.Frame()
			return h.tester.HasText(zh.PanelTerminalExited(2))
		})
		h.settle()

		rootBefore := h.viewRuns
		assertT4HasAnyTextOrLabel(t, "终端面板-中文", h.tester, zh.PanelTerminalExited(2), zh.PanelTerminalNew())

		h.app.setThemeSource(mygo.ThemeDark)
		h.tester.SetLocale("en")
		h.settle()
		if h.viewRuns != rootBefore || len(spawnedTerms) != 1 {
			t.Fatalf("终端面板切英文发生重建：root=%d->%d spawned=%d",
				rootBefore, h.viewRuns, len(spawnedTerms))
		}
		assertT4HasAnyTextOrLabel(t, "终端面板-英文", h.tester, en.PanelTerminalExited(2), en.PanelTerminalNew())

		h.app.setThemeSource(mygo.ThemeLight)
		h.tester.SetLocale("zh-Hans")
		h.settle()
		if h.viewRuns != rootBefore || len(spawnedTerms) != 1 {
			t.Fatalf("终端面板切回中文发生重建：root=%d->%d spawned=%d", rootBefore, h.viewRuns, len(spawnedTerms))
		}
		assertT4HasAnyTextOrLabel(t, "终端面板-回中文", h.tester, zh.PanelTerminalExited(2), zh.PanelTerminalNew())
		assertT4CleanSignals(t, "矩阵3-终端面板", h.tester)
	})

	t.Run("皮肤面板_背景卡与开关原位双语", func(t *testing.T) {
		h := newT4Harness(t)
		panelskinstudio.OpenSkinStudio(&h.app.App, &h.app.panels.skinstudio)
		h.settle()
		rootBefore := h.viewRuns
		assertT4HasAnyTextOrLabel(t, "皮肤面板-中文", h.tester, zh.BackdropCardTitle(), zh.BackdropUpload(), zh.BackdropGrainLabel())

		h.app.setThemeSource(mygo.ThemeDark)
		h.tester.SetLocale("en")
		h.settle()
		if h.viewRuns != rootBefore {
			t.Fatalf("皮肤面板切英文触发根重建：%d -> %d", rootBefore, h.viewRuns)
		}
		assertT4HasAnyTextOrLabel(t, "皮肤面板-英文", h.tester, en.BackdropCardTitle(), en.BackdropUpload(), en.BackdropGrainLabel())

		h.app.setThemeSource(mygo.ThemeLight)
		h.tester.SetLocale("zh-Hans")
		h.settle()
		if h.viewRuns != rootBefore {
			t.Fatalf("皮肤面板切回中文触发根重建：%d -> %d", rootBefore, h.viewRuns)
		}
		assertT4HasAnyTextOrLabel(t, "皮肤面板-回中文", h.tester, zh.BackdropCardTitle(), zh.BackdropUpload(), zh.BackdropGrainLabel())
		assertT4CleanSignals(t, "矩阵3-皮肤面板", h.tester)
	})
}

type t4PopoutWindow struct {
	*fakePopoutWindow
	isFocused bool
	onFocus   []func()
	onBlur    []func()
}

func (w *t4PopoutWindow) IsFocused() bool { return w.isFocused }
func (w *t4PopoutWindow) OnFocus(fn func()) func() {
	w.onFocus = append(w.onFocus, fn)
	return func() {}
}
func (w *t4PopoutWindow) OnBlur(fn func()) func() {
	w.onBlur = append(w.onBlur, fn)
	return func() {}
}
func (w *t4PopoutWindow) setFocused(on bool) {
	w.isFocused = on
	if on {
		for _, fn := range w.onFocus {
			fn()
		}
	} else {
		for _, fn := range w.onBlur {
			fn()
		}
	}
}

// TestT4Matrix4BuiltinPagesSD1AndPopoutSessionPanelWindows 覆盖矩阵行 4：
// 内置功能页（扩展中心 + SD-1 编辑连接器 + 子智能体面板）与独立会话窗、独立面板窗三窗并行。
func TestT4Matrix4BuiltinPagesSD1AndPopoutSessionPanelWindows(t *testing.T) {
	zh, en := locales.In("zh-Hans"), locales.In("en")

	t.Run("内置功能页_扩展中心SD1编辑连接器与子智能体", func(t *testing.T) {
		h := newT4Harness(t)
		pluginRT := attachContractPluginsForCollabE2E(t, h)
		h.settle()
		h.app.AgentRuntime.SidebarNav.OpenExtensions(&h.app.AgentRuntime.ExtensionsHub, stateext.TabConnectors)
		h.app.AgentRuntime.ExtensionsHub.ServerEditor.OpenEdit(mcp.ServerConfig{
			ID: "srv-t4", Name: "Postgres", Scope: store.ScopeUser, Transport: mcp.TransportStdio, Command: "npx",
		}, nil)
		h.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
		h.settle()

		rootBefore := h.viewRuns
		assertT4HasAnyTextOrLabel(t, "扩展中心SD1-中文", h.tester, "编辑连接器", "服务器名称", "启动命令", "保存")

		h.tester.SetLocale("en")
		h.settle()
		if h.viewRuns != rootBefore {
			t.Fatalf("扩展中心编辑连接器切英文发生根重建：%d -> %d", rootBefore, h.viewRuns)
		}
		assertT4HasAnyTextOrLabel(t, "扩展中心SD1-英文", h.tester, "Edit Connector", "Server name", "Command", "Save")
		if h.tester.HasText("编辑连接器") {
			t.Fatalf("切英文后不应残留「编辑连接器」")
		}

		h.tester.SetLocale("zh-Hans")
		h.settle()
		if h.viewRuns != rootBefore {
			t.Fatalf("扩展中心编辑连接器切回中文发生根重建：%d -> %d", rootBefore, h.viewRuns)
		}
		assertT4HasAnyTextOrLabel(t, "扩展中心SD1-回中文", h.tester, "编辑连接器", "服务器名称", "保存")

		// 两段式 Escape：输入框聚焦时第 1 次 Esc 仅退焦回 dialog，第 2 次 Esc 才关闭编辑连接器弹窗。
		h.tester.Key(0, ui.KeyEscape)
		h.settle()
		if !h.app.AgentRuntime.ExtensionsHub.ServerEditor.Open {
			t.Fatal("输入框聚焦时第 1 次 Escape 应仅退焦而不直接关闭弹窗")
		}
		h.tester.Key(0, ui.KeyEscape)
		h.settle()
		if h.app.AgentRuntime.ExtensionsHub.ServerEditor.Open {
			t.Fatal("退焦后第 2 次 Escape 应关闭编辑连接器弹窗")
		}

		// 切回带工作区的对话页并打开内置子智能体面板（空态），校验语言往返更新与零根重建。
		subDir := t.TempDir()
		h.app.Sessions = []session.Summary{{ID: "s-sub-t4", Title: "Sub Chat", CWD: subDir, UpdatedAt: time.Now().UnixMilli()}}
		h.app.CurrentID = "s-sub-t4"
		h.app.Views["s-sub-t4"] = &state.SessionView{Id: "s-sub-t4"}
		h.app.AgentRuntime.SidebarNav.SwitchTo(stateext.PageChats)
		h.app.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainPanel)
		h.settle()
		panelframe.LaunchPanelKind(&h.app.App, &h.app.panels.frame, state.PanelTabKind(prefs.CanonicalPanelKindSubagents))
		h.applyUntil("子智能体面板中文文案渲染就绪", func() bool {
			h.tester.Advance(16 * time.Millisecond)
			return h.tester.HasText("暂无子智能体任务")
		})
		assertT4HasAnyTextOrLabel(t, "子智能体面板-中文", h.tester, "子智能体")

		h.tester.SetLocale("en")
		pluginRT.SetLocale("en")
		h.applyUntil("子智能体面板英文文案渲染就绪", func() bool {
			h.tester.Advance(16 * time.Millisecond)
			return h.tester.HasText("No subagent tasks yet")
		})
		assertT4HasAnyTextOrLabel(t, "子智能体面板-英文", h.tester, "No subagent tasks yet")

		h.tester.SetLocale("zh-Hans")
		pluginRT.SetLocale("zh-Hans")
		h.applyUntil("子智能体面板切回中文文案渲染就绪", func() bool {
			h.tester.Advance(16 * time.Millisecond)
			return h.tester.HasText("暂无子智能体任务")
		})
		assertT4HasAnyTextOrLabel(t, "子智能体面板-回中文", h.tester, "子智能体")
		if h.viewRuns != rootBefore {
			t.Fatalf("内置子智能体面板往返切语言发生根重建：%d -> %d", rootBefore, h.viewRuns)
		}
		assertT4CleanSignals(t, "矩阵4-内置功能页", h.tester)
	})

	t.Run("主窗与独立会话窗和独立面板窗三窗独立根计数与焦点交互", func(t *testing.T) {
		h := newT4Harness(t)
		var popouts []*t4PopoutWindow
		h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow {
			w := &t4PopoutWindow{fakePopoutWindow: &fakePopoutWindow{opts: opts}}
			popouts = append(popouts, w)
			return w
		}

		ctx := context.Background()
		sMain, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "Main Chat", TitleEdited: true})
		if err != nil {
			t.Fatal(err)
		}
		sPop, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "Popout Chat", TitleEdited: true})
		if err != nil {
			t.Fatal(err)
		}
		h.app.Sessions = []session.Summary{sPop, sMain}
		h.app.sessions.OpenSession(sMain.ID)
		h.settle()

		// 1. 打开独立会话窗并挂载独立 ui.Tester，输入草稿。
		deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, sPop.ID)
		sw := h.app.SessionWindows[sPop.ID]
		if sw == nil {
			t.Fatal("独立会话窗未创建")
		}
		swWin := popouts[len(popouts)-1]
		swRootBuilds := 0
		swTester := ui.NewTester(func() {
			swRootBuilds++
			deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw)
		}, 780, 640)
		defer swTester.Close()
		defer swTester.SetLocale("")
		swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
		swTester.SetLocale("zh-Hans")
		swTester.Frame()

		swPane := sw.EnsurePane()
		if !swPane.Composer.InputHandle.Valid() {
			t.Fatal("独立会话窗输入框未挂载")
		}
		swPane.Composer.InputHandle.Focus()
		swTester.Frame()
		swTester.Type("副窗草稿")
		swTester.Frame()

		// 2. 打开文件面板并弹出为独立面板窗，挂载独立 ui.Tester。
		fileDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(fileDir, "pop.go"), []byte("package pop\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		panelfiles.OpenFilesPanelFor(&h.app.App, &h.app.panels.files, fileDir, nil)
		h.settle()
		fileTab, ok := h.findPanelTab(state.PanelFiles)
		if !ok {
			t.Fatal("文件面板未打开")
		}
		deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, fileTab.ID)
		pws := deskwin.PopoutPanelWindows(&h.app.desktop.windows)
		if len(pws) == 0 {
			t.Fatal("独立面板窗未创建")
		}
		pw := pws[len(pws)-1]
		pwWin := popouts[len(popouts)-1]
		pwRootBuilds := 0
		pwTester := ui.NewTester(func() {
			pwRootBuilds++
			deskwin.BuildPanelWindowView(&h.app.App, &h.app.desktop.windows, pw)
		}, 720, 560)
		defer pwTester.Close()
		defer pwTester.SetLocale("")
		pwTester.SetPreferences(ui.Preferences{ReduceMotion: true})
		pwTester.SetLocale("zh-Hans")
		pwTester.Frame()

		mainRootBefore := h.viewRuns
		if swRootBuilds != 1 || pwRootBuilds != 1 {
			t.Fatalf("独立窗初始根构建计数异常：sw=%d pw=%d", swRootBuilds, pwRootBuilds)
		}

		// 初始中文核对三窗。
		assertT4HasAnyTextOrLabel(t, "三窗中文-主窗", h.tester, zh.PanelToggleOpen())
		assertT4HasAnyTextOrLabel(t, "三窗中文-会话副窗", swTester, zh.WindowOpenInMain(), zh.WindowPin())
		assertT4HasAnyTextOrLabel(t, "三窗中文-面板副窗", pwTester, zh.WindowDockToMain(), zh.MenuProjectFiles(), zh.FilesNewFileLabel())

		// 交换焦点：主窗 → 会话副窗 → 面板副窗，并切英文。
		swWin.setFocused(true)
		h.tester.SetLocale("en")
		swTester.SetLocale("en")
		pwTester.SetLocale("en")
		h.settle()
		swTester.Frame()
		pwTester.Frame()

		if h.viewRuns != mainRootBefore || swRootBuilds != 1 || pwRootBuilds != 1 {
			t.Fatalf("切英文触发窗口根重建：main=%d->%d sw=%d pw=%d", mainRootBefore, h.viewRuns, swRootBuilds, pwRootBuilds)
		}
		assertT4HasAnyTextOrLabel(t, "三窗英文-主窗", h.tester, en.PanelToggleOpen())
		assertT4HasAnyTextOrLabel(t, "三窗英文-会话副窗", swTester, en.WindowOpenInMain(), en.WindowPin())
		assertT4HasAnyTextOrLabel(t, "三窗英文-面板副窗", pwTester, en.WindowDockToMain(), en.MenuProjectFiles(), en.FilesNewFileLabel())

		// 副窗焦点切换并验证点击作用在原目标（点击会话副窗与面板副窗各自置顶按钮）。
		swWin.setFocused(false)
		pwWin.setFocused(true)
		if err := swTester.Click(en.WindowPin()); err != nil {
			t.Fatalf("英文态点击独立会话窗置顶按钮失败：%v", err)
		}
		swTester.Frame()
		if !sw.AlwaysOnTop || !swWin.alwaysOnTop || pw.AlwaysOnTop {
			t.Fatalf("独立会话窗置顶点击未准确作用于会话副窗：sw=%v swWin=%v pw=%v", sw.AlwaysOnTop, swWin.alwaysOnTop, pw.AlwaysOnTop)
		}
		if err := pwTester.Click(en.WindowPin()); err != nil {
			t.Fatalf("英文态点击独立面板窗置顶按钮失败：%v", err)
		}
		pwTester.Frame()
		if !pw.AlwaysOnTop || !pwWin.alwaysOnTop {
			t.Fatalf("独立面板窗置顶点击未准确作用于面板副窗：pw=%v pwWin=%v", pw.AlwaysOnTop, pwWin.alwaysOnTop)
		}

		// 英文 → 中文，焦点切回主窗。
		pwWin.setFocused(false)
		h.tester.SetLocale("zh-Hans")
		swTester.SetLocale("zh-Hans")
		pwTester.SetLocale("zh-Hans")
		h.settle()
		swTester.Frame()
		pwTester.Frame()

		if h.viewRuns != mainRootBefore || swRootBuilds != 1 || pwRootBuilds != 1 {
			t.Fatalf("切回中文触发窗口根重建：main=%d->%d sw=%d pw=%d", mainRootBefore, h.viewRuns, swRootBuilds, pwRootBuilds)
		}
		assertT4HasAnyTextOrLabel(t, "三窗回中文-主窗", h.tester, zh.PanelToggleOpen())
		assertT4HasAnyTextOrLabel(t, "三窗回中文-会话副窗", swTester, zh.WindowOpenInMain(), zh.WindowUnpin())
		assertT4HasAnyTextOrLabel(t, "三窗回中文-面板副窗", pwTester, zh.WindowDockToMain(), zh.WindowUnpin(), zh.MenuProjectFiles())

		if swPane.Composer.Input != "副窗草稿" {
			t.Fatalf("独立会话窗语言往返后草稿丢失：got=%q", swPane.Composer.Input)
		}
		assertT4CleanSignals(t, "矩阵4-主窗", h.tester)
		assertT4CleanSignals(t, "矩阵4-会话副窗", swTester)
		assertT4CleanSignals(t, "矩阵4-面板副窗", pwTester)

		// 清理副窗状态，避免影响全局。
		deskwin.CloseSessionWindow(&h.app.App, sPop.ID)
		if pw.Win != nil {
			pw.Win.Close()
		}
	})
}
