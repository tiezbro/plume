// memory_page_test.go 无头测试「设置 › 个性化 › 记忆」与命令增强只读诊断片段：
// 3 独立开关与关闭项目记忆隐藏 learn 提示、Git 工作树归属主仓提示、生效记忆文件与最后进提示词时间、
// 只读查看弹窗、清空/删除二次确认弹窗（取消保留、确认删除），以及 4 目录优先级/遮蔽来源/加载错/内置只读命令。
package memory

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	corememory "plume/internal/core/commands/memory"
	"plume/internal/core/commands/skills"
	"plume/internal/infra/locales"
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

func TestMemoryPageThreeSwitchesWorktreeReadOnlyPreviewAndClearConfirm(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Date(2026, 12, 4, 22, 30, 0, 0, time.Local)
	store := corememory.NewStore(dataDir, func() time.Time { return now })

	// 构造真实主仓库 + Git 工作树结构，验证工作树自动归属主仓提示。
	mainRepo := filepath.Join(t.TempDir(), "main-repo")
	wtDir := filepath.Join(t.TempDir(), "wt-feature")
	wtGitAdmin := filepath.Join(mainRepo, ".git", "worktrees", "wt-feature")
	if err := os.MkdirAll(wtGitAdmin, 0o755); err != nil {
		t.Fatalf("创建主仓 worktrees 目录失败：%v", err)
	}
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatalf("创建工作树目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+wtGitAdmin+"\n"), 0o600); err != nil {
		t.Fatalf("写入工作树 .git 指针失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(wtGitAdmin, "gitdir"), []byte(filepath.Join(wtDir, ".git")+"\n"), 0o600); err != nil {
		t.Fatalf("写入主仓 worktrees 反向 gitdir 指针失败：%v", err)
	}

	// 准备用户记忆、项目 learned.md、项目 MEMORY.md 及最后进入提示词时间。
	if _, err := store.AddUserEntry("回答始终使用简体中文"); err != nil {
		t.Fatalf("添加用户记忆失败：%v", err)
	}
	if _, err := store.Learn(corememory.LearnInput{
		ProjectCWD: wtDir,
		Entry:      "所有 Go 命令必须显式设置 GOWORK=off",
	}); err != nil {
		t.Fatalf("写入 learned.md 失败：%v", err)
	}
	_, projDir, err := store.ProjectDir(wtDir)
	if err != nil {
		t.Fatalf("定位项目记忆目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "MEMORY.md"), []byte("## 项目摘要\n\n- 架构分层严格单向。\n"), 0o600); err != nil {
		t.Fatalf("写入 MEMORY.md 失败：%v", err)
	}
	// 触发首轮冻结并记录最后进入提示词时间。
	if _, err := store.SnapshotForSession("sess-1", wtDir); err != nil {
		t.Fatalf("冻结会话记忆失败：%v", err)
	}

	st := NewState()
	host := Host{
		Store:        store,
		WorkspaceDir: wtDir,
		Reduced:      true,
	}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	isInputFocused := func() bool {
		return st.NewUserHandle.Valid() && ui.Untrack(st.NewUserHandle.Focused)
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		BuildMemoryPage(st, host)
		BuildMemoryOverlays(st, host)
	}, 920, 1080)

	tester.Frame()

	// 1. 验证工作树自动归属主仓提示与最后进入提示词时间。
	if !st.IsWorktree {
		t.Fatalf("应识别当前目录为 Git 工作树：raw=%q canonical=%q", st.RawCWD, st.Project.CanonicalPath)
	}
	if _, ok := tester.Find("Git 工作树记忆已自动归属主仓库"); !ok {
		t.Fatalf("应渲染工作树归属主仓提示，texts=%v", tester.Texts())
	}
	wantTime := now.Local().Format("2006-01-02 15:04")
	if _, ok := tester.Find("最后进入提示词：" + wantTime); !ok {
		t.Fatalf("应展示最后进入提示词时间 %q，texts=%v", wantTime, tester.Texts())
	}

	// 2. 验证 3 个独立开关：切换用户记忆、关闭项目记忆（提示隐藏 learn）、开启空闲 5 分钟自动总结并全部持久化。
	if err := tester.Click("开关：启用用户记忆"); err != nil {
		t.Fatalf("点击用户记忆开关失败：%v", err)
	}
	tester.Frame()
	if st.Settings.UserEnabled {
		t.Fatal("关闭后 UserEnabled 应为 false")
	}
	if err := tester.Click("开关：启用用户记忆"); err != nil {
		t.Fatalf("重新开启用户记忆开关失败：%v", err)
	}
	tester.Frame()

	if err := tester.Click("开关：启用项目记忆"); err != nil {
		t.Fatalf("点击项目记忆开关失败：%v", err)
	}
	tester.Frame()
	if st.Settings.ProjectEnabled {
		t.Fatal("关闭后 ProjectEnabled 应为 false")
	}
	if _, ok := tester.Find("项目记忆已关闭：将隐藏 learn 工具"); !ok {
		t.Fatalf("关闭项目记忆时必须明确提示将隐藏 learn 工具，texts=%v", tester.Texts())
	}
	if expose, err := store.ShouldExposeLearnTool(wtDir); err != nil || expose {
		t.Fatalf("关闭项目记忆后 ShouldExposeLearnTool 必须返回 false：expose=%v err=%v", expose, err)
	}

	if err := tester.Click("开关：启用空闲 5 分钟自动总结"); err != nil {
		t.Fatalf("点击空闲自动总结开关失败：%v", err)
	}
	tester.Frame()
	savedCfg, err := store.Settings()
	if err != nil || !savedCfg.UserEnabled || savedCfg.ProjectEnabled || !savedCfg.AutoSummarizeEnabled {
		t.Fatalf("3 开关持久化结果异常：err=%v cfg=%+v", err, savedCfg)
	}

	// 3. 验证新增用户记忆输入框 FocusBind 按 Esc 真失焦。
	st.FocusField = "new-user-memory"
	st.Notify()
	tester.Frame()
	if !isInputFocused() {
		t.Fatal("设置 FocusField 后用户记忆输入框应获焦")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if st.FocusField != "" || isInputFocused() {
		t.Fatalf("用户记忆输入框按 Esc 应真失焦：focus=%q focused=%v", st.FocusField, isInputFocused())
	}

	// 4. 点击 learned.md 行打开只读查看弹窗，验证展示内容并关闭。
	if err := tester.Click("查看 项目学习教训（learned.md）"); err != nil {
		t.Fatalf("点击查看 learned.md 失败：%v", err)
	}
	tester.Frame()
	if st.Preview == nil || !strings.Contains(st.Preview.Content, "GOWORK=off") {
		t.Fatalf("只读查看弹窗内容异常：%+v", st.Preview)
	}
	foundPreviewBody := false
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "所有 Go 命令必须显式设置 GOWORK=off") {
			foundPreviewBody = true
			break
		}
	}
	if !foundPreviewBody {
		t.Fatalf("只读查看弹窗应展示 learned.md 正文，texts=%v", tester.Texts())
	}
	if err := tester.Click("关闭"); err != nil {
		t.Fatalf("点击关闭查看弹窗失败：%v", err)
	}
	tester.Frame()
	if st.Preview != nil {
		t.Fatal("点击关闭后只读查看弹窗应关闭")
	}

	// 5. 清空 MEMORY.md 二次确认：先点取消不删除，再点确认删除并保留 learned.md。
	if err := tester.Click("清空 项目自动总结（MEMORY.md）"); err != nil {
		t.Fatalf("点击清空 MEMORY.md 图标失败：%v", err)
	}
	tester.Frame()
	if st.ClearTarget == nil || st.ClearTarget.Kind != ClearKindSummary {
		t.Fatalf("点击清空应进入 MEMORY.md 二次确认态：%+v", st.ClearTarget)
	}
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("点击取消清空失败：%v", err)
	}
	tester.Frame()
	pmAfterCancel, err := store.LoadProjectMemory(wtDir)
	if err != nil || pmAfterCancel.SummaryRaw == "" {
		t.Fatalf("取消后不应删除 MEMORY.md：err=%v raw=%q", err, pmAfterCancel.SummaryRaw)
	}

	if err := tester.Click("清空 项目自动总结（MEMORY.md）"); err != nil {
		t.Fatalf("再次点击清空 MEMORY.md 失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click("确认删除"); err != nil {
		t.Fatalf("点击确认删除 MEMORY.md 失败：%v", err)
	}
	tester.Frame()
	pmAfterDel, err := store.LoadProjectMemory(wtDir)
	if err != nil || pmAfterDel.SummaryRaw != "" || len(pmAfterDel.LearnedEntries) != 1 {
		t.Fatalf("确认删除 MEMORY.md 后应清空总结且保留 learned.md：err=%v summary=%q learned=%d",
			err, pmAfterDel.SummaryRaw, len(pmAfterDel.LearnedEntries))
	}

	// 6. 清空 learned.md 与清空用户记忆的二次确认。
	if err := tester.Click("清空 项目学习教训（learned.md）"); err != nil {
		t.Fatalf("点击清空 learned.md 失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click("确认删除"); err != nil {
		t.Fatalf("确认清空 learned.md 失败：%v", err)
	}
	tester.Frame()
	if pmAfterLearned, err := store.LoadProjectMemory(wtDir); err != nil || len(pmAfterLearned.LearnedEntries) != 0 {
		t.Fatalf("确认清空后 learned.md 应为空：err=%v len=%d", err, len(pmAfterLearned.LearnedEntries))
	}

	if err := tester.Click("清空 用户记忆（USER_MEMORY.md）"); err != nil {
		t.Fatalf("点击清空用户记忆失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click("确认删除"); err != nil {
		t.Fatalf("确认清空用户记忆失败：%v", err)
	}
	tester.Frame()
	if usersAfter, err := store.ListUserEntries(); err != nil || len(usersAfter) != 0 {
		t.Fatalf("确认清空后用户记忆应为空：err=%v len=%d", err, len(usersAfter))
	}
	assertNoReactiveIssues(t, tester)
}

func TestCommandDiagnosticsSectionFourDirsShadowsErrorsAndBuiltins(t *testing.T) {
	appData := t.TempDir()
	ws := t.TempDir()
	claudeHome := t.TempDir()

	// 在 4 个扫描目录制造同名遮蔽 + 损坏 frontmatter 诊断。
	projPlume := filepath.Join(ws, ".plume", "commands")
	userPlume := filepath.Join(appData, "commands")
	projClaude := filepath.Join(ws, ".claude", "commands")
	userClaude := filepath.Join(claudeHome, "commands")
	for _, dir := range []string{projPlume, userPlume, projClaude, userClaude} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("创建命令目录 %s 失败：%v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(projPlume, "deploy.md"), []byte("---\ndescription: 项目发布\n---\n发布项目\n"), 0o600); err != nil {
		t.Fatalf("写入项目 deploy.md 失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(userClaude, "deploy.md"), []byte("---\ndescription: Claude 个人发布\n---\n被遮蔽\n"), 0o600); err != nil {
		t.Fatalf("写入个人 .claude deploy.md 失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(userPlume, "broken.md"), []byte("---\ndescription: 未闭合 frontmatter\n没有结束分隔符\n"), 0o600); err != nil {
		t.Fatalf("写入损坏 broken.md 失败：%v", err)
	}

	mgr := &skills.CommandManager{
		AppDataDir: appData,
		ClaudeHome: claudeHome,
	}

	p := theme.Compute(true, theme.AccentEmerald, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			BuildCommandDiagnosticsSection(CommandDiagnosticsHost{
				Manager:      mgr,
				WorkspaceDir: func() string { return ws },
			})
		})
	}, 900, 1080)

	tester.Frame()

	// 验证 4 目录优先级标签、遮蔽来源、加载错明细与内置只读命令均正确渲染。
	for _, expect := range []string{
		"#1", "#2", "#3", "#4",
		"项目 (.plume)", "个人 (.plume)", "项目 (.claude)", "个人 (.claude)",
		"/deploy", "frontmatter 未闭合",
		"/commands", "/clear", "/compact", "/plan", "只读",
	} {
		if _, ok := tester.Find(expect); !ok {
			t.Fatalf("命令诊断片段缺少预期项 %q，texts=%v", expect, tester.Texts())
		}
	}
	assertNoReactiveIssues(t, tester)
}

func TestCommandDiagnosticsCacheTTLWorkspaceSwitchAndManualRefresh(t *testing.T) {
	appData := t.TempDir()
	wsA := t.TempDir()
	wsB := t.TempDir()
	claudeHome := t.TempDir()
	mgr := &skills.CommandManager{
		AppDataDir: appData,
		ClaudeHome: claudeHome,
	}

	wsSig := ui.NewSignal(wsA)
	scanCount := 0
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		BuildCommandDiagnosticsSection(CommandDiagnosticsHost{
			Manager:      mgr,
			WorkspaceDir: wsSig.Get,
			CacheTTL:     2 * time.Second,
			OnScan:       func() { scanCount++ },
		})
	}, 900, 1080)

	// 1. 连续多帧（模拟 60Hz 重绘）在同一工作区与 2s TTL 内，只能扫盘 1 次。
	tester.Frame()
	tester.Advance(16 * time.Millisecond)
	tester.Frame()
	tester.Advance(16 * time.Millisecond)
	tester.Frame()
	if scanCount != 1 {
		t.Fatalf("60Hz 连续重绘在 TTL 内应命中缓存仅扫盘 1 次，got=%d", scanCount)
	}

	// 2. 超过 2s TTL 后自动重扫 1 次。
	tester.Advance(3 * time.Second)
	tester.Frame()
	if scanCount != 2 {
		t.Fatalf("超过 TTL 后应重扫 1 次，got=%d", scanCount)
	}

	// 3. 点击「刷新命令诊断」按钮立即强制重扫。
	if err := tester.Click("刷新命令诊断"); err != nil {
		t.Fatalf("点击刷新命令诊断按钮失败：%v", err)
	}
	tester.Frame()
	if scanCount != 3 {
		t.Fatalf("点击手动刷新后应立即重扫，got=%d", scanCount)
	}

	// 4. 切换工作区目录时缓存键变更，立即重扫。
	wsSig.Set(wsB)
	tester.Frame()
	if scanCount != 4 {
		t.Fatalf("切换工作区目录后应立即重扫，got=%d", scanCount)
	}
	assertNoReactiveIssues(t, tester)
}

func TestMemoryPageOmitsSummarizeModelSelectorAndPreservesSavedModel(t *testing.T) {
	store := corememory.NewStore(t.TempDir(), nil)
	seed := corememory.DefaultSettings()
	seed.SummarizeModel = "anthropic/claude-haiku-4-5"
	if err := store.SaveSettings(seed); err != nil {
		t.Fatalf("预置记忆配置失败：%v", err)
	}

	st := NewState()
	host := Host{
		Store:   store,
		Reduced: true,
	}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		BuildMemoryPage(st, host)
		BuildMemoryOverlays(st, host)
	}, 920, 960)
	tester.Frame()

	// 记忆整理模型已统一归入「设置 › 默认模型」，记忆页不应重复渲染选择器。
	if _, ok := tester.Find("记忆整理模型"); ok {
		t.Fatalf("记忆设置页不应再重复渲染「记忆整理模型」行，texts=%v", tester.Texts())
	}

	// 切换记忆页开关时必须保留已持久化的 SummarizeModel，不得意外清零。
	next := st.Settings
	next.AutoSummarizeEnabled = false
	if err := SaveSettings(st, host, next); err != nil {
		t.Fatalf("保存记忆开关失败：%v", err)
	}
	saved, err := store.Settings()
	if err != nil || saved.SummarizeModel != "anthropic/claude-haiku-4-5" || saved.AutoSummarizeEnabled {
		t.Fatalf("切换记忆开关应保留 SummarizeModel：err=%v saved=%+v", err, saved)
	}
	assertNoReactiveIssues(t, tester)
}

func TestMemoryPageProjectSelectorContextBarAndSwitch(t *testing.T) {
	store := corememory.NewStore(t.TempDir(), nil)
	projA := filepath.Join(t.TempDir(), "Eim")
	projB := filepath.Join(t.TempDir(), "Plume")
	for _, dir := range []string{projA, projB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("创建项目目录失败：%v", err)
		}
	}
	if _, err := store.AddUserEntry("回答始终简洁明了"); err != nil {
		t.Fatalf("写入用户记忆失败：%v", err)
	}
	if _, err := store.Learn(corememory.LearnInput{ProjectCWD: projA, Entry: "Eim 使用 pnpm 构建"}); err != nil {
		t.Fatalf("写入 Eim learned.md 失败：%v", err)
	}
	if _, err := store.Learn(corememory.LearnInput{ProjectCWD: projB, Entry: "Plume 所有 Go 命令需设 GOWORK=off"}); err != nil {
		t.Fatalf("写入 Plume learned.md 失败：%v", err)
	}

	st := NewState()
	host := Host{
		Store:        store,
		WorkspaceDir: projA,
		Projects: []ProjectChoice{
			{ID: "p-eim", Name: "Eim", RootPath: projA},
			{ID: "p-plume", Name: "Plume", RootPath: projB},
		},
		Reduced: true,
	}
	p := theme.Compute(true, theme.AccentBlue, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(24, 28, 24, 28)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(720)).Children(func() {
					BuildMemoryPage(st, host)
				})
			})
			BuildMemoryOverlays(st, host)
		})
	}, 800, 1080)
	tester.Frame()

	// 验证紧凑自适应项目切换按钮已嵌入项目记忆卡片顶栏，短项目名不再撑成 240px 空壳。
	var wsBounds ui.Rect
	foundWS := false
	for _, info := range tester.AccessAll() {
		if info.Name == "项目工作区" && (info.Role == ui.RoleButton || info.Role == ui.RoleComboBox) {
			wsBounds = info.Bounds
			foundWS = true
			break
		}
	}
	if !foundWS {
		t.Fatalf("找不到项目工作区切换按钮，access=%+v", tester.AccessAll())
	}
	if wsBounds.W <= 0 || wsBounds.W >= 180 {
		t.Fatalf("短项目名 Eim 的项目切换按钮应自适应紧凑宽度（<180px），got W=%.1f", wsBounds.W)
	}

	previewDir := strings.TrimSpace(os.Getenv("MEMORY_PREVIEW_DIR"))
	savePNG := func(name string) {
		if previewDir == "" {
			return
		}
		if err := os.MkdirAll(previewDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", previewDir, err)
		}
		f, err := os.Create(filepath.Join(previewDir, name))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		defer f.Close()
		if err := png.Encode(f, tester.Image()); err != nil {
			t.Fatalf("encode %s: %v", name, err)
		}
	}
	savePNG("memory_dark_closed.png")

	// 打开项目切换浮层，展示带路径副标题的项目选项。
	tester.ClickAt(ui.Point{X: wsBounds.X + wsBounds.W/2, Y: wsBounds.Y + wsBounds.H/2})
	tester.Frame()
	tester.Advance(250 * time.Millisecond)
	tester.Frame()
	if !st.ProjectMenuOpen {
		t.Fatalf("点击项目切换按钮后应打开项目菜单：proj=%v", st.ProjectMenuOpen)
	}
	savePNG("memory_dark_open.png")

	if err := tester.Click("项目工作区 · Plume"); err != nil {
		t.Fatalf("切换至 Plume 项目失败：%v", err)
	}
	tester.Frame()
	if st.ProjectMenuOpen {
		t.Fatal("选择项目后应关闭项目下拉浮层")
	}
	if !strings.Contains(st.Project.LearnedRaw, "GOWORK=off") {
		t.Fatalf("切换到 Plume 后应加载 Plume 的 learned.md，got=%q", st.Project.LearnedRaw)
	}
	assertNoReactiveIssues(t, tester)

	// 浅色主题独立渲染核验。
	lightP := theme.Compute(false, theme.AccentBlue, 0.5)
	lightP.Reduced = true
	lightTester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(lightP.Shell))
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(24, 28, 24, 28)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(720)).Children(func() {
				BuildMemoryPage(st, host)
			})
		})
		BuildMemoryOverlays(st, host)
	}, 800, 1080)
	lightTester.Frame()
	assertNoReactiveIssues(t, lightTester)
	if previewDir != "" {
		f, err := os.Create(filepath.Join(previewDir, "memory_light_switched.png"))
		if err != nil {
			t.Fatalf("create light png: %v", err)
		}
		defer f.Close()
		if err := png.Encode(f, lightTester.Image()); err != nil {
			t.Fatalf("encode light png: %v", err)
		}
	}
}

func TestBuildMemoryPageDisablesAutoSummarizeWhenUnavailable(t *testing.T) {
	store := corememory.NewStore(t.TempDir(), nil)
	st := &State{Settings: corememory.DefaultSettings()}
	const reason = "当前外部引擎不支持单次纯文本整理（oneshot），且未配置可用的直连模型"
	host := Host{
		Store:                       store,
		Reduced:                     true,
		AutoSummarizeDisabledReason: reason,
	}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		BuildMemoryPage(st, host)
	}, 720, 900)
	tester.Frame()

	if !tester.HasText(reason) {
		t.Fatalf("记忆设置页应展示自动总结不可用原因，texts=%q", tester.Texts())
	}
	before := st.Settings.AutoSummarizeEnabled
	_ = tester.Click("开关：" + locales.MemSwitchAutoSumTitle())
	tester.Frame()
	if st.Settings.AutoSummarizeEnabled != before {
		t.Fatalf("置灰态点击自动总结开关不得改写 AutoSummarizeEnabled: before=%v after=%v", before, st.Settings.AutoSummarizeEnabled)
	}
	assertNoReactiveIssues(t, tester)
}

func TestExecuteClearRunsAsyncWithBusyGuardAndOnChanged(t *testing.T) {
	store := corememory.NewStore(t.TempDir(), nil)
	ws := t.TempDir()
	if _, err := store.AddUserEntry("全局偏好：优先使用简体中文"); err != nil {
		t.Fatalf("写入用户记忆失败：%v", err)
	}
	if _, err := store.Learn(corememory.LearnInput{ProjectCWD: ws, Entry: "测试项目教训 A"}); err != nil {
		t.Fatalf("写入项目教训失败：%v", err)
	}

	var (
		pendingWork   func() error
		pendingOnDone func(error)
		runAsyncCalls int
		changedCalls  int
	)
	host := Host{
		Store:        store,
		WorkspaceDir: ws,
		OnChanged: func() {
			changedCalls++
		},
		RunAsync: func(work func() error, onDone func(error)) {
			runAsyncCalls++
			pendingWork = work
			pendingOnDone = onDone
		},
	}

	st := NewState()
	Reload(st, host)
	if len(st.UserEntries) != 1 || len(st.Project.LearnedEntries) != 1 {
		t.Fatalf("预置记忆状态异常：users=%d learned=%d", len(st.UserEntries), len(st.Project.LearnedEntries))
	}

	// 1. 触发清空用户记忆：主线程应立刻置 ClearBusy=true 且把实际磁盘清空交给 RunAsync。
	st.setClearTarget(&ClearTarget{Kind: ClearKindUserAll, Title: "clear user"})
	if err := ExecuteClear(st, host); err != nil {
		t.Fatalf("ExecuteClear 异步派发不应报错：%v", err)
	}
	if !st.ClearBusy || st.ClearTarget != nil {
		t.Fatalf("异步清空期间应保持 ClearBusy=true 且关闭确认弹窗：busy=%v target=%v", st.ClearBusy, st.ClearTarget)
	}
	if runAsyncCalls != 1 || changedCalls != 0 || pendingWork == nil || pendingOnDone == nil {
		t.Fatalf("RunAsync 调用计数异常：runAsync=%d changed=%d", runAsyncCalls, changedCalls)
	}

	// 2. ClearBusy 期间拒绝再打开确认弹窗或重入 ExecuteClear。
	st.setClearTarget(&ClearTarget{Kind: ClearKindLearned, Workspace: ws})
	if st.ClearTarget != nil {
		t.Fatal("ClearBusy=true 期间 setClearTarget 不应打开新的确认弹窗")
	}
	st.ClearTarget = &ClearTarget{Kind: ClearKindLearned, Workspace: ws}
	if err := ExecuteClear(st, host); err != nil {
		t.Fatalf("重入 ExecuteClear 应直接短路返回 nil，got=%v", err)
	}
	if runAsyncCalls != 1 {
		t.Fatalf("ClearBusy=true 期间不得重复触发 RunAsync，got=%d", runAsyncCalls)
	}
	st.ClearTarget = nil

	// 3. 模拟后台清空完成并回流主线程：重置 ClearBusy、重载状态并触发 OnChanged。
	workErr := pendingWork()
	if workErr != nil {
		t.Fatalf("后台清空用户记忆失败：%v", workErr)
	}
	pendingOnDone(workErr)
	if st.ClearBusy || st.ActionError != "" || len(st.UserEntries) != 0 || changedCalls != 1 {
		t.Fatalf("异步清空回流后状态异常：busy=%v err=%q users=%d changed=%d",
			st.ClearBusy, st.ActionError, len(st.UserEntries), changedCalls)
	}
	if usersAfter, err := store.ListUserEntries(); err != nil || len(usersAfter) != 0 {
		t.Fatalf("磁盘用户记忆应已清空：len=%d err=%v", len(usersAfter), err)
	}

	// 4. 验证清空项目教训在页面重置（ResetOverlays）后过期回调不会覆盖新状态或误调 OnChanged。
	st.setClearTarget(&ClearTarget{Kind: ClearKindLearned, Workspace: ws})
	if err := ExecuteClear(st, host); err != nil {
		t.Fatalf("ExecuteClear(learned) 派发失败：%v", err)
	}
	staleWork, staleDone := pendingWork, pendingOnDone
	st.ResetOverlays()
	if st.ClearBusy {
		t.Fatal("ResetOverlays 后应复位 ClearBusy")
	}
	_ = staleWork()
	staleDone(nil)
	if changedCalls != 1 {
		t.Fatalf("ResetOverlays 后的陈旧 onDone 回调必须被 clearOpGen 忽略，changedCalls=%d", changedCalls)
	}
}
