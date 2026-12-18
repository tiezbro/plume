package shell

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

// scriptedRichModel 实现 agent.RichModel，用于端到端测试多步工具调用循环与审批卡。
type scriptedRichModel struct {
	mu    sync.Mutex
	steps []func(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error)
	idx   int
}

func (m *scriptedRichModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return m.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (m *scriptedRichModel) StreamWithOptions(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	m.mu.Lock()
	i := m.idx
	m.idx++
	m.mu.Unlock()
	if i >= len(m.steps) {
		return llm.Message{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "done"}},
			StopReason: llm.StopDone,
			Timestamp:  time.Now().UnixMilli(),
		}, nil
	}
	return m.steps[i](ctx, history, opts, cb)
}

func runTempGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(gitutil.CleanEnv(os.Environ()),
		"GIT_AUTHOR_NAME=Plume Test",
		"GIT_AUTHOR_EMAIL=test@plume.local",
		"GIT_COMMITTER_NAME=Plume Test",
		"GIT_COMMITTER_EMAIL=test@plume.local",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v 失败: %v\n%s", args, err, string(out))
	}
}

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runTempGit(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package demo\n\nfunc Hello() string { return \"old\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTempGit(t, dir, "add", "main.go")
	runTempGit(t, dir, "commit", "-m", "init")
	return dir
}

func TestProjectsSidebarGroupingMultiFolderAndTerminalCWD(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	projA := filepath.Join(t.TempDir(), "alpha-repo")
	extraDir := filepath.Join(t.TempDir(), "shared-lib")
	projB := filepath.Join(t.TempDir(), "beta-repo")
	for _, d := range []string{projA, extraDir, projB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var gotTermDir string
	h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
		gotTermDir = opts.Dir
		opts.Command = []string{"/bin/sh"}
		opts.ShellIntegration = false
		return terminal.New(opts)
	}

	// 通过目录对话框钩子添加项目 A，并验证 projects.json 落盘与欢迎页副标题切换。
	h.app.Host.OpenDirDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
		if !opts.Directory {
			t.Errorf("选项目应传 Directory=true")
		}
		return []string{projA}, nil
	}
	h.settle()
	sidebarproj.AddProjectFromDialog(&h.app.App, &h.app.sidebar.projects)
	h.applyUntil("项目 A 已添加", func() bool { return len(h.app.Projects) == 1 })
	h.settle()

	if h.app.CurrentProject() == nil || h.app.CurrentProject().Name != "alpha-repo" {
		t.Fatalf("添加项目后当前项目应切换为 alpha-repo，实际=%+v", h.app.CurrentProject())
	}
	if r, ok := h.tester.Find("项目：alpha-repo"); ok && r.Y > kit.MainToolbarHeight {
		t.Fatalf("极简单层输入框不应再渲染顶部工作区项目签，rect=%+v 当前文本：%q", r, h.tester.Texts())
	}
	if h.tester.HasText("要在 alpha-repo 里开发什么？") {
		t.Fatalf("欢迎页不应再展示旧副标题，当前文本：%q", h.tester.Texts())
	}
	if !h.tester.HasText("项目") || !h.tester.HasText("alpha-repo") {
		t.Fatalf("侧栏应展示项目分组与项目名，当前文本：%q", h.tester.Texts())
	}

	// 验证 projects.json 原子落盘。
	var loaded []project.Project
	var loadErr error
	if !waitCondition(5*time.Second, 10*time.Millisecond, func() bool {
		loaded, loadErr = project.Load(h.app.DataDir)
		return loadErr == nil && len(loaded) == 1 && loaded[0].Name == "alpha-repo"
	}) {
		t.Fatalf("projects.json 未及时落盘，loaded=%+v err=%v", loaded, loadErr)
	}

	// 打开终端时默认工作目录应绑定到当前项目主目录。
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	wantDir, _ := filepath.EvalSymlinks(projA)
	if wantDir == "" {
		wantDir = projA
	}
	if filepath.Clean(gotTermDir) != filepath.Clean(wantDir) {
		t.Fatalf("终端工作目录应为项目目录 %q，实际 %q", wantDir, gotTermDir)
	}
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()

	// 给项目 A 追加额外源目录并校验 Scope.ExtraRoots。
	pA := h.app.Projects[0]
	sidebarproj.AddFolderToProject(&h.app.App, &h.app.sidebar.projects, pA.ID, extraDir)
	h.settle()
	if got := len(sidebarproj.CurrentScope(&h.app.App).ExtraRoots); got != 1 {
		t.Fatalf("追加源目录后 ExtraRoots 应为 1，实际 %d", got)
	}
	if h.tester.HasText("+1") {
		t.Fatalf("项目行不应再显示 +1 源文件夹数标记（改由项目悬停卡展示），画面上是 %q", h.tester.Texts())
	}

	// 在项目 A 中发一条消息 -> 会话归属于项目 A。
	h.sendByEnter("在 alpha-repo 开始开发")
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })
	close(h.model.next)
	h.applyUntil("首轮结束", func() bool { return h.app.CurrentView().Cancel == nil })
	sid := h.app.CurrentID
	s, ok := h.app.FindSession(sid)
	if !ok || s.ProjectID != pA.ID || filepath.Clean(s.CWD) != filepath.Clean(wantDir) {
		t.Fatalf("新会话应归属项目 A：got=%+v wantProject=%s", s, pA.ID)
	}

	// 添加项目 B 并将该会话移动到项目 B。
	pB := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projB)
	if pB == nil {
		t.Fatal("添加项目 B 失败")
	}
	sidebarproj.MoveSessionToProject(&h.app.App, &h.app.sidebar.projects, sid, pB.ID)
	h.applyUntil("会话已移到项目 B", func() bool {
		cur, ok := h.app.FindSession(sid)
		return ok && cur.ProjectID == pB.ID
	})
}

func TestProjectConfigTighteningAndPermissionModes(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	projDir := filepath.Join(t.TempDir(), "strict-proj")
	if err := os.MkdirAll(filepath.Join(projDir, ".plume"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".plume", "config.json"), []byte(`{"permissionMode":"ask"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)
	h.applyUntil("项目配置已加载", func() bool {
		_, ok := h.app.ProjectCfgFor(h.app.CurrentSessionCWD())
		return ok
	})
	h.settle()

	// 默认是 auto，被项目 .plume/config.json 收紧为 ask。
	eff, tightened, _ := sidebarproj.EffectivePermission(&h.app.App)
	if eff != agent.PermissionAsk || !tightened {
		t.Fatalf("应被项目配置收紧为 ask，实际 eff=%q tightened=%v", eff, tightened)
	}

	// 尝试切到「完全访问」必须弹确认对话框。
	chattools.RequestPermissionModeChange(&h.app.App, &h.app.chat.tools, agent.PermissionFull)
	h.settle()
	if !h.app.MainWindow().Confirms.FullAccess || !h.tester.HasText("开启完全访问？") {
		t.Fatalf("切到完全访问前应弹确认框，fullAccessConfirm=%v texts=%q", h.app.MainWindow().Confirms.FullAccess, h.tester.Texts())
	}
	if err := h.tester.Click("确认开启"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("项目配置重新计算", func() bool {
		_, ok := h.app.ProjectCfgFor(h.app.CurrentSessionCWD())
		return ok
	})
	h.settle()
	if h.app.Prefs.ResolvedPermissionMode() != agent.PermissionFull {
		t.Fatalf("确认后全局偏好应为 full，实际 %q", h.app.Prefs.ResolvedPermissionMode())
	}
	// 即使全局为 full，项目 config.json 仍把它收紧为 ask。
	eff, tightened, _ = sidebarproj.EffectivePermission(&h.app.App)
	if eff != agent.PermissionAsk || !tightened {
		t.Fatalf("全局 full 时项目 config.json 仍应收紧为 ask，实际 eff=%q tightened=%v", eff, tightened)
	}

	// 项目配置尝试放宽权限（global=ask, project=full）时必须被忽略，不放宽！
	if err := os.WriteFile(filepath.Join(projDir, ".plume", "config.json"), []byte(`{"permissionMode":"full"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	chattools.RequestPermissionModeChange(&h.app.App, &h.app.chat.tools, agent.PermissionAsk)
	h.applyUntil("项目配置重载完成", func() bool {
		cfg, ok := h.app.ProjectCfgFor(h.app.CurrentSessionCWD())
		return ok && len(cfg.Warnings) > 0
	})
	eff, tightened, warns := sidebarproj.EffectivePermission(&h.app.App)
	if eff != agent.PermissionAsk || tightened || len(warns) == 0 {
		t.Fatalf("项目配置不得放宽权限并应保留告警：eff=%q tightened=%v warns=%v", eff, tightened, warns)
	}
}

func TestFileTreeAndFilePreviewPanels(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	projDir := filepath.Join(t.TempDir(), "files-proj")
	if err := os.MkdirAll(filepath.Join(projDir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	goFile := filepath.Join(projDir, "hello.go")
	mdFile := filepath.Join(projDir, "notes.md")
	imgFile := filepath.Join(projDir, "pixel.png")
	if err := os.WriteFile(goFile, []byte("package main\n\nfunc main() { println(\"hi\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mdFile, []byte("# 标题\n\n正文 **加粗**\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgFile, makeTinyPNG(t), 0o644); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)
	projID := ""
	if len(h.app.Projects) > 0 {
		projID = h.app.Projects[len(h.app.Projects)-1].ID
	}
	h.app.Sessions = append(h.app.Sessions, session.Summary{ID: "s-files-preview", Title: "文件树会话", ProjectID: projID, CWD: projDir})
	h.app.CurrentID = "s-files-preview"
	h.app.Composer.Panes.EnsureInit()
	h.app.Composer.Panes.Primary.SessionID = "s-files-preview"
	h.app.Signals.Notify()
	h.settle()

	// ⌘P 打开「项目文件」面板并加载文件树。
	h.tester.Key(ui.Cmd, ui.KeyP)
	h.applyUntil("文件树根目录加载完", func() bool {
		if _, ok := h.findPanelTab(state.PanelFiles); !ok {
			return false
		}
		h.tester.Frame()
		return h.tester.HasText("hello.go")
	})
	h.settle()

	if !h.tester.HasText("hello.go") || !h.tester.HasText("notes.md") || !h.tester.HasText("pixel.png") {
		t.Fatalf("文件树应显示项目文件，画面上是 %q", h.tester.Texts())
	}

	// 点击 hello.go -> 打开只读代码预览（MyGo editor.View）。
	m := locales.In("zh-Hans")
	if err := h.tester.Click("hello.go"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("代码文件预览加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || tab.Kind != string(state.PanelPreview) || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(goFile) {
			return false
		}
		h.tester.Frame()
		return !h.tester.HasText(m.PreviewLoading())
	})
	h.settle()
	if _, ok := h.tester.Find(m.PreviewWrapLabel()); !ok {
		t.Fatalf("代码预览应渲染只读源码编辑器及换行按钮，texts=%q", h.tester.Texts())
	}

	// 打开 Markdown 预览并切换渲染 / 源码模式。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, mdFile)
	h.applyUntil("Markdown 预览加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || tab.Kind != string(state.PanelPreview) || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(mdFile) {
			return false
		}
		h.tester.Frame()
		return h.tester.HasText("标题")
	})
	h.settle()
	if !h.tester.HasText("标题") {
		t.Fatalf("Markdown 预览应渲染标题，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click(m.PreviewMarkdownToggleLabel(m.PreviewMarkdownSource())); err != nil {
		t.Fatalf("点击切换 Markdown 源码模式失败：%v，texts=%q", err, h.tester.Texts())
	}
	h.tester.Frame()

	// 打开图片预览 -> 解码为位图并显示缩放底栏。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, imgFile)
	h.applyUntil("图片预览加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || tab.Kind != string(state.PanelPreview) || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(imgFile) {
			return false
		}
		h.tester.Frame()
		return !h.tester.HasText(m.PreviewLoading()) && h.tester.HasText("2 × 2")
	})
	h.settle()
}

func TestGitPanelInspectDiffStageAndCommit(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	repo := initTempGitRepo(t)
	// 修改已跟踪文件 + 新增未跟踪文件。
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package demo\n\nfunc Hello() string { return \"new\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "extra.txt"), []byte("hello git\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, repo)
	h.applyUntil("工作区 Git 分支签加载完", func() bool {
		st, ok := h.app.GitStatusFor(h.app.CurrentSessionCWD())
		return ok && st.IsRepo && len(st.Changes) == 2
	})
	h.settle()

	if st, _ := h.app.GitStatusFor(h.app.CurrentSessionCWD()); st.Branch != "main" {
		t.Fatalf("工作区 Git 分支应为 main，实际=%q", st.Branch)
	}

	// ⇧⌘R 打开 Git 面板，校验工具栏、改动列表与手风琴内联 editor.DiffView 加载。
	h.tester.Key(ui.Cmd|ui.Shift, ui.KeyR)
	h.applyUntil("Git 面板状态加载完", func() bool {
		if _, ok := h.findPanelTab(state.PanelGit); !ok {
			return false
		}
		h.tester.Frame()
		return h.tester.HasText("main.go") && h.tester.HasText("extra.txt")
	})
	h.settle()

	gitTab, ok := h.findPanelTab(state.PanelGit)
	if !ok {
		t.Fatal("找不到 Git 面板标签")
	}
	// 点击展开 main.go 的手风琴内联 Diff 并验证分栏渲染不出错。
	if err := h.tester.Click("main.go"); err != nil {
		t.Fatalf("展开 main.go 手风琴 Diff 失败：%v", err)
	}
	h.applyUntil("main.go 内联 Diff 加载完", func() bool {
		h.tester.Frame()
		return !h.tester.HasText(locales.In("zh-Hans").GitDiffLoading())
	})
	h.app.Prefs.DiffSplit = true
	h.app.Signals.Notify(kit.DomainPanel)
	h.tester.Frame()

	// 点击分区头「全部暂存」并通过提交弹窗提交。
	if err := h.tester.Click("全部暂存"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("全部暂存完成", func() bool {
		h.tester.Frame()
		return h.tester.HasText("已暂存") && !h.tester.HasText("全部暂存")
	})
	h.settle()

	// 点击同步行提交入口打开提交弹窗并完成提交。
	if err := h.tester.Click("提交改动"); err != nil {
		t.Fatalf("打开提交弹窗失败：%v", err)
	}
	h.settle()
	if !panelgit.TabHasDialog(&h.app.panels.git, gitTab.ID) {
		t.Fatal("点击同步行提交按钮后应打开提交弹窗")
	}
	if err := h.tester.Focus(locales.In("zh-Hans").GitCommitMsgLabel()); err != nil {
		t.Fatalf("聚焦提交说明输入框失败：%v", err)
	}
	h.tester.Type("feat: update demo")
	h.tester.Frame()
	if err := h.tester.Click("提交"); err != nil {
		t.Fatalf("点击弹窗内提交按钮失败：%v", err)
	}
	h.applyUntil("提交后工作区干净", func() bool {
		h.tester.Frame()
		return h.tester.HasText("工作区干净")
	})
	h.settle()
	if !h.tester.HasText("工作区干净") {
		t.Fatalf("提交完成后应显示干净提示，画面上是 %q", h.tester.Texts())
	}
}

func TestMultiStepToolGroupCardsApprovalAndPersistence(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	projDir := filepath.Join(t.TempDir(), "agent-proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(projDir, "app.txt")
	if err := os.WriteFile(targetFile, []byte("line one\nline two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)
	// 切到「请求批准」档：read 自动放行，edit 会弹审批卡并带 editor.DiffView。
	h.app.Prefs.PermissionMode = string(agent.PermissionAsk)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Signals.Notify()
	h.settle()

	readArgs, _ := json.Marshal(map[string]any{"path": "app.txt"})
	editArgs, _ := json.Marshal(map[string]any{
		"path":       "app.txt",
		"old_string": "line two",
		"new_string": "line TWO updated",
	})

	rm := &scriptedRichModel{
		steps: []func(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error){
			func(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
				if len(opts.Tools) == 0 {
					t.Errorf("应向模型传入内置工具定义")
				}
				return llm.Message{
					Role: llm.RoleAssistant,
					Content: []llm.Content{
						{Type: "tool_use", ID: "tu-read", Name: "read", Input: readArgs},
						{Type: "tool_use", ID: "tu-edit", Name: "edit", Input: editArgs},
					},
					StopReason: llm.StopToolUse,
					Timestamp:  time.Now().UnixMilli(),
				}, nil
			},
			func(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
				// 第 2 步历史里必须包含 tool_result。
				foundResult := false
				for _, m := range history {
					for _, blk := range m.ToolResults() {
						if blk.ToolUseID == "tu-edit" && !blk.IsError {
							foundResult = true
						}
					}
				}
				if !foundResult {
					t.Errorf("第 2 步历史里缺少 tu-edit 的成功 tool_result")
				}
				if cb.OnText != nil {
					cb.OnText("已读取并完成更新。")
				}
				return llm.Message{
					Role:       llm.RoleAssistant,
					Content:    []llm.Content{{Type: "text", Text: "已读取并完成更新。"}},
					StopReason: llm.StopDone,
					Timestamp:  time.Now().UnixMilli(),
				}, nil
			},
		},
	}
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model { return rm }

	h.sendByEnter("把 app.txt 第二行改成大写")
	// 等待 edit 触发审批卡。
	h.applyUntil("审批卡出现", func() bool { return len(h.app.AgentRuntime.Approvals) == 1 })
	h.settle()

	if h.app.AgentRuntime.Approvals[0].DiffState == nil {
		t.Fatal("edit 审批卡应内嵌 editor.DiffState 预览")
	}
	if !h.tester.HasText("允许一次") || !h.tester.HasText("拒绝") {
		t.Fatalf("审批卡应显示允许/拒绝按钮，画面上是 %q", h.tester.Texts())
	}

	// 点击「允许一次」放行 edit 工具，完成第 2 步回答。
	if err := h.tester.Click("允许一次"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("多步工具循环结束", func() bool {
		return h.app.CurrentView() != nil && h.app.CurrentView().Cancel == nil
	})
	h.settle()

	// 磁盘文件应已被 edit 修改。
	gotDisk, err := os.ReadFile(targetFile)
	if err != nil || !strings.Contains(string(gotDisk), "line TWO updated") {
		t.Fatalf("edit 工具应修改磁盘文件，实际内容：%q err=%v", string(gotDisk), err)
	}

	// 对话区应将连续的工具调用合并为一个无框 Step 标题行（「查看 1 个文件，修改 1 个文件 +1 −1」）与最终回复。
	if !h.tester.HasText("查看 1 个文件，修改 1 个文件") || !h.tester.HasText("+1") || !h.tester.HasText("−1") {
		t.Fatalf("应显示对齐旧版的合并 Step 标题与增删行数，画面上是 %q", h.tester.Texts())
	}
	if !h.tester.HasText("已读取并完成更新。") {
		t.Fatalf("应显示第 2 步回复正文，画面上是 %q", h.tester.Texts())
	}

	// 先展开合并后的 Step 组，再点击其中的「修改 app.txt」展开内嵌 Diff 详情。
	if err := h.tester.Click("查看 1 个文件，修改 1 个文件"); err != nil {
		t.Fatalf("点击合并 Step 标题展开步骤列表失败：%v（画面上是 %q）", err, h.tester.Texts())
	}
	h.settle()
	if err := h.tester.Click("修改 app.txt"); err != nil {
		t.Fatalf("点击「修改 app.txt」展开详情失败：%v（画面上是 %q）", err, h.tester.Texts())
	}
	h.settle()
	view := h.app.CurrentView()
	var editEntry *state.ToolCallEntry
	for _, msg := range view.Messages {
		for _, tc := range msg.ToolCalls {
			if tc.Name == "edit" {
				editEntry = tc
			}
		}
	}
	if editEntry == nil {
		t.Fatal("找不到 edit 工具调用记录")
	}
	if editEntry.DiffState == nil {
		t.Fatal("点击展开单次 edit 工具组应直接构造内嵌 DiffState")
	}

	// 模拟重启从 SQLite 重新加载会话：tool_result 不应画成用户气泡，工具组卡片保留完整 diff。
	sid := h.app.CurrentID
	delete(h.app.Views, sid)
	h.app.sessions.ShowSession(sid)
	h.applyUntil("重读会话完成", func() bool {
		v := h.app.Views[sid]
		return v != nil && !v.Loading
	})
	h.settle()

	reloaded := h.app.Views[sid]
	userCount := 0
	toolCount := 0
	for _, m := range reloaded.Messages {
		if m.Mine {
			userCount++
		}
		toolCount += len(m.ToolCalls)
	}
	if userCount != 1 {
		t.Fatalf("重读会话后应只有 1 条真实用户消息（tool_result 不画成气泡），实际 %d", userCount)
	}
	if toolCount != 2 {
		t.Fatalf("重读会话后应恢复 2 条工具调用记录，实际 %d", toolCount)
	}
}

func TestApprovalDenyAndCancelCleanup(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	projDir := filepath.Join(t.TempDir(), "deny-proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(projDir, "keep.txt")
	if err := os.WriteFile(targetFile, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)
	h.app.Prefs.PermissionMode = string(agent.PermissionAsk)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Signals.Notify()
	h.settle()

	writeArgs, _ := json.Marshal(map[string]any{"path": "keep.txt", "content": "overwritten\n"})
	rm := &scriptedRichModel{
		steps: []func(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error){
			func(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
				return llm.Message{
					Role:       llm.RoleAssistant,
					Content:    []llm.Content{{Type: "tool_use", ID: "tu-w", Name: "write", Input: writeArgs}},
					StopReason: llm.StopToolUse,
					Timestamp:  time.Now().UnixMilli(),
				}, nil
			},
			func(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
				if cb.OnText != nil {
					cb.OnText("好的，已取消写入。")
				}
				return llm.Message{
					Role:       llm.RoleAssistant,
					Content:    []llm.Content{{Type: "text", Text: "好的，已取消写入。"}},
					StopReason: llm.StopDone,
					Timestamp:  time.Now().UnixMilli(),
				}, nil
			},
		},
	}
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model { return rm }

	h.sendByEnter("覆盖 keep.txt")
	h.applyUntil("等待写入审批", func() bool { return len(h.app.AgentRuntime.Approvals) == 1 })
	h.settle()

	if err := h.tester.Click("拒绝"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("拒绝后完成回合", func() bool {
		return h.app.CurrentView() != nil && h.app.CurrentView().Cancel == nil
	})
	h.settle()

	raw, _ := os.ReadFile(targetFile)
	if string(raw) != "original\n" {
		t.Fatalf("拒绝审批后文件不应被修改，实际 %q", string(raw))
	}
	if len(h.app.AgentRuntime.Approvals) != 0 {
		t.Fatalf("拒绝后审批队列应清空，实际 %d", len(h.app.AgentRuntime.Approvals))
	}

	// 验证在等待审批时直接停止回合（stopCurrent）不会卡死且清理审批卡。
	rm.mu.Lock()
	rm.idx = 0
	rm.mu.Unlock()
	h.sendByEnter("再试一次覆盖")
	h.applyUntil("第二次等待审批", func() bool { return len(h.app.AgentRuntime.Approvals) == 1 })
	h.app.turns.StopCurrent()
	h.applyUntil("停止后清理审批并结束回合", func() bool {
		return len(h.app.AgentRuntime.Approvals) == 0 && h.app.CurrentView().Cancel == nil
	})
}

func TestFormatGroupedInt(t *testing.T) {
	cases := []struct {
		in   int
		want string
	}{
		{0, "0"},
		{7, "7"},
		{722, "722"},
		{1000, "1,000"},
		{18085, "18,085"},
		{1234567, "1,234,567"},
	}
	for _, tc := range cases {
		if got := sidebarproj.FormatGroupedInt(tc.in); got != tc.want {
			t.Errorf("formatGroupedInt(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestComposerWorkspaceTrayProjectBranchAndChanges(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	// 极简单层输入框不再渲染顶部灰底工作区托盘条（「项目：聊天」/「打开项目文件」）。
	if _, ok := h.tester.Find("项目：聊天"); ok {
		t.Fatalf("极简单层输入框不应再渲染「项目：聊天」顶条，画面上是 %q", h.tester.Texts())
	}
	if _, ok := h.tester.Find("打开项目文件"); ok {
		t.Fatal("输入框不应出现旧「打开项目文件」按钮")
	}

	repo := initTempGitRepo(t)
	// 新建一个待切换的本地分支 dev。
	runTempGit(t, repo, "branch", "dev")
	// 修改 1 行成 2 行（+2/-1），新增未跟踪 3 行（+3），合计 +5 −1。
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package demo\n\nfunc Hello() string { return \"new\" }\nfunc Bye() string { return \"bye\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "extra.txt"), []byte("a\nb\nc\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, repo)
	h.applyUntil("Git 状态与改动行数加载完", func() bool {
		st, ok := h.app.GitStatusFor(h.app.CurrentSessionCWD())
		return ok && st.IsRepo && st.Added == 5 && st.Removed == 1
	})
	h.settle()

	if st, _ := h.app.GitStatusFor(h.app.CurrentSessionCWD()); st.Branch != "main" {
		t.Fatalf("当前仓库分支应为 main，实际 %q", st.Branch)
	}
	if r, ok := h.tester.Find("项目：" + filepath.Base(repo)); ok && r.Y > kit.MainToolbarHeight {
		t.Fatalf("极简单层输入框选中项目后也不应渲染顶部项目签，rect=%+v", r)
	}
	if _, ok := h.tester.Find("打开项目文件"); ok {
		t.Fatal("选中项目后输入框不应出现「打开项目文件」按钮")
	}

	// 通过快捷键 ⇧⌘R 打开 Git 面板核验当前项目 Git 改动面板正常挂载。
	h.tester.Key(ui.Cmd|ui.Shift, ui.KeyR)
	h.settle()
	if tab, ok := h.activePanelTab(); !h.app.panelCtrl.IsPanelOpen() || !ok || tab.Kind != string(state.PanelGit) {
		t.Fatalf("⇧⌘R 应打开 Git 面板：panelOpen=%v tab=%+v", h.app.panelCtrl.IsPanelOpen(), tab)
	}
	h.setPanelOpen(false)
	h.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	h.settle()

	// 加载分支列表并切换到 dev 分支，验证工作区 Git 状态同步更新。
	cwd := h.app.CurrentSessionCWD()
	sidebarproj.LoadBranchesFor(&h.app.App, &h.app.sidebar.projects, cwd)
	h.applyUntil("分支列表加载完", func() bool {
		br, ok := h.app.BranchesFor(cwd)
		return ok && len(br.Local) == 2
	})
	sidebarproj.SwitchGitBranch(&h.app.App, &h.app.sidebar.projects, cwd, "dev")
	h.applyUntil("切到 dev 分支完成", func() bool {
		st, ok := h.app.GitStatusFor(cwd)
		return !h.app.Workspace.BranchSwitching && ok && st.Branch == "dev"
	})

	// 清除当前项目选择应恢复无项目态。
	sidebarproj.SelectWorkspaceProject(&h.app.App, &h.app.sidebar.projects, "")
	h.settle()
	if h.app.CurrentProject() != nil {
		t.Fatal("清除项目选择后当前项目应为空")
	}
}

func TestComposerProjectPickerStartsNewSessionWithoutMovingCurrent(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	dirA := filepath.Join(t.TempDir(), "proj-alpha")
	dirB := filepath.Join(t.TempDir(), "proj-beta")
	for _, dir := range []string{dirA, dirB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pA := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dirA)
	pB := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dirB)
	if pA == nil || pB == nil {
		t.Fatal("添加测试项目失败")
	}

	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "项目内已有会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "在项目里提问"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "在项目里回复"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	sidebarproj.MoveSessionToProject(&h.app.App, &h.app.sidebar.projects, s.ID, pA.ID)
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("项目会话加载并落盘完成", func() bool {
		v := h.app.Views[s.ID]
		cur, ok := h.app.FindSession(s.ID)
		return v != nil && !v.Loading && ok && cur.ProjectID == pA.ID && h.app.CurrentProject() != nil && h.app.CurrentProject().ID == pA.ID
	})
	h.settle()

	assertSessionStillInA := func(step string) {
		t.Helper()
		cur, ok := h.app.FindSession(s.ID)
		if !ok || cur.ProjectID != pA.ID || filepath.Clean(cur.CWD) != filepath.Clean(pA.Path) {
			t.Fatalf("%s：内存中的原会话应仍归属项目 A，实际 %+v（want project=%s cwd=%s）", step, cur, pA.ID, pA.Path)
		}
		list, err := h.store.List(context.Background())
		if err != nil {
			t.Fatalf("%s：读取会话列表失败：%v", step, err)
		}
		found := false
		for _, item := range list {
			if item.ID == s.ID {
				found = true
				if item.ProjectID != pA.ID || filepath.Clean(item.CWD) != filepath.Clean(pA.Path) {
					t.Fatalf("%s：数据库中的原会话应仍归属项目 A，实际 %+v（want project=%s cwd=%s）", step, item, pA.ID, pA.Path)
				}
			}
		}
		if !found {
			t.Fatalf("%s：数据库中找不到原会话 %s", step, s.ID)
		}
	}

	// 1. 在项目会话里切回无项目工作区：应新开无项目会话回到欢迎页并聚焦输入框，原会话留在项目 A。
	sidebarproj.SelectWorkspaceProject(&h.app.App, &h.app.sidebar.projects, "")
	h.settle()
	if h.app.CurrentID != "" {
		t.Fatalf("切到无项目后应新开会话，实际 currentID=%q", h.app.CurrentID)
	}
	if h.app.CurrentProject() != nil {
		t.Fatalf("新开的会话不应归属任何项目，实际 %+v", h.app.CurrentProject())
	}
	if _, ok := h.tester.Find("Plume Logo"); !ok {
		t.Fatalf("新开无项目会话后应展示欢迎页 Plume Logo，画面上是 %q", h.tester.Texts())
	}
	if h.tester.HasText("想聊点什么？") {
		t.Fatalf("新开无项目会话后不应再展示旧副标题，画面上是 %q", h.tester.Texts())
	}
	if !h.tester.Focused("消息") {
		t.Fatal("新开无项目会话后消息输入框应自动聚焦")
	}
	assertSessionStillInA("切换至无项目工作区")

	// 2. 切回原会话后再切换到项目 B：应新开项目 B 的会话，原会话仍留在项目 A。
	h.app.sessions.OpenSession(s.ID)
	h.settle()
	sidebarproj.SelectWorkspaceProject(&h.app.App, &h.app.sidebar.projects, pB.ID)
	h.settle()
	if h.app.CurrentID != "" {
		t.Fatalf("在已有会话中选择其他项目应新开会话，实际 currentID=%q", h.app.CurrentID)
	}
	if h.app.CurrentProject() == nil || h.app.CurrentProject().ID != pB.ID {
		t.Fatalf("新开的会话应归属项目 B，实际 %+v", h.app.CurrentProject())
	}
	if h.tester.HasText("要在 " + pB.Name + " 里开发什么？") {
		t.Fatalf("新开项目 B 会话后不应再展示旧副标题，画面上是 %q", h.tester.Texts())
	}
	assertSessionStillInA("切换至项目 B")
}
