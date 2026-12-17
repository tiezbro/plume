package commands

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	domaincmd "plume/internal/core/commands"
)

func TestCreateDialogBusyErrorProjectDirFallbackAndEscape(t *testing.T) {
	m := testMessages()
	st := &State{
		ShownProject: "work/alpha",
		Loaded:       true,
		// 相对路径项目无有效绝对 ProjectDir，验证即使选中项目也强制回落个人作用域且不渲染 Segmented。
	}
	var gotName string
	var gotScope domaincmd.Scope
	var gotCWD string
	createCalls := 0

	host := &Host{
		Projects: func() []ProjectChoice { return []ProjectChoice{{Path: "work/alpha", Name: "Alpha"}} },
		DataDir:  "/app/data",
		Reduced:  true,
		OnCreate: func(name string, scope domaincmd.Scope, cwd string) {
			createCalls++
			gotName = name
			gotScope = scope
			gotCWD = cwd
		},
	}

	st.OpenCreate(domaincmd.ScopeWorkspace)
	st.CreateError = "disk full"
	tester := newViewTester(st, host, false)
	tester.Frame()

	// 项目路径非绝对路径时不应展示项目分段切换器，且应展示宿主错误与 DataDir 推导路径。
	if tester.HasText(m.CmdScopeProjectNamed("Alpha")) {
		t.Fatalf("非绝对路径项目不应渲染作用域分段器：%q", tester.Texts())
	}
	if !tester.HasText("disk full") {
		t.Fatalf("应展示 CreateError，实际=%q", tester.Texts())
	}
	wantPreview := filepath.Join("/app/data", "commands", "….md")
	if !tester.HasText(wantPreview) {
		t.Fatalf("Dir 为空时应回退 DataDir 推导路径 %q，实际=%q", wantPreview, tester.Texts())
	}

	// 输入前后带空格的合法名称：自动清空 CreateError，并按去空格后名称触发个人作用域创建。
	tester.Type("  quick-fix  ")
	tester.Frame()
	if st.CreateError != "" {
		t.Fatalf("继续输入后应清空 CreateError，实际=%q", st.CreateError)
	}
	if err := tester.Click(m.CmdCreateAndEdit()); err != nil {
		t.Fatalf("点击创建并编辑失败：%v", err)
	}
	tester.Frame()
	if createCalls != 1 || gotName != "quick-fix" || gotScope != domaincmd.ScopeUser || gotCWD != "work/alpha" {
		t.Fatalf("OnCreate 结果不符：calls=%d name=%q scope=%q cwd=%q", createCalls, gotName, gotScope, gotCWD)
	}

	// CreateBusy 期间按 Esc 或回车不得关闭弹窗或重复提交。
	st.CreateBusy = true
	st.Notify()
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !st.Creating {
		t.Fatal("CreateBusy=true 时按 Esc 不应关闭弹窗")
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if createCalls != 1 {
		t.Fatalf("CreateBusy=true 时回车不应重复提交，calls=%d", createCalls)
	}

	// 退出忙碌态后按 Esc 正常关闭弹窗。
	st.CreateBusy = false
	st.Notify()
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if st.Creating {
		t.Fatal("非忙碌态按 Esc 应关闭新建弹窗")
	}
	assertNoReactiveIssues(t, tester)
}

func TestDeleteCancelUnreadableDiagAndEmptyBuiltins(t *testing.T) {
	m := testMessages()
	cmd := domaincmd.DiskCommand{
		Name:   "clean",
		Path:   "/data/commands/clean.md",
		Scope:  domaincmd.ScopeUser,
		Origin: domaincmd.OriginPlume,
	}
	st := &State{
		Loaded: true,
		Dir:    "/data/commands",
		Result: domaincmd.LoadResult{
			Commands: []domaincmd.DiskCommand{cmd},
			Diagnostics: []domaincmd.Diagnostic{
				{Path: "/data/commands/locked.md", Problem: domaincmd.ProblemUnreadable},
			},
		},
	}
	removeCalls := 0
	host := &Host{
		Reduced: true,
		OnRemove: func(domaincmd.DiskCommand, string) {
			removeCalls++
		},
	}

	tester := newViewTester(st, host, false)
	tester.Frame()

	// Builtins 为空时不渲染「内置」区块；不可读文件归入「没能加载」。
	if tester.HasText(m.CmdBuiltin()) {
		t.Fatalf("Builtins 为空时不应显示内置区块：%q", tester.Texts())
	}
	if !tester.HasText(m.CmdFailedToLoad(1)) || !tester.HasText(m.CmdDiagUnreadable()) {
		t.Fatalf("未展示不可读诊断：%q", tester.Texts())
	}

	// 打开删除确认后点击取消：关闭弹窗且不触发 OnRemove。
	if err := tester.Click(m.CmdDeleteNamed("clean")); err != nil {
		t.Fatalf("点击删除按钮失败：%v", err)
	}
	tester.Frame()
	if st.DeleteTarget == nil {
		t.Fatal("点击删除按钮后应设置 DeleteTarget")
	}
	if err := tester.Click(m.CommonCancel()); err != nil {
		t.Fatalf("点击取消按钮失败：%v", err)
	}
	tester.Frame()
	if st.DeleteTarget != nil || removeCalls != 0 {
		t.Fatalf("取消删除后状态异常：target=%v removeCalls=%d", st.DeleteTarget, removeCalls)
	}
	assertNoReactiveIssues(t, tester)
}

func TestNilStateDoesNotPanic(t *testing.T) {
	host := &Host{Reduced: true}
	tester := newViewTester(nil, host, false)
	tester.Frame()
}

func TestScopeSwitchBeforeScanUpdatesProjectDirAndClearsStaleTaken(t *testing.T) {
	m := testMessages()
	st := &State{
		Loaded:    true,
		LoadedKey: "/data\x00",
		Dir:       "/data/commands",
	}
	var gotName string
	var gotScope domaincmd.Scope
	var gotCWD string
	createCalls := 0

	// OnScopeChanged 故意不回填 ProjectDir 或 Result，模拟异步扫盘尚未返回时的窗口期。
	host := &Host{
		DataDir: "/data",
		Projects: func() []ProjectChoice {
			return []ProjectChoice{
				{Path: "/work/alpha", Name: "Alpha"},
				{Path: "/work/beta", Name: "Beta"},
			}
		},
		Reduced:        true,
		OnScopeChanged: func(string) {},
		OnCreate: func(name string, scope domaincmd.Scope, cwd string) {
			createCalls++
			gotName = name
			gotScope = scope
			gotCWD = cwd
		},
	}

	tester := newViewTester(st, host, false)
	tester.Frame()

	// 1. 个人 -> 项目 A：扫盘完成前点新建，应默认落项目作用域、显示分段器并预览项目 A 目录。
	if err := tester.Click(m.CmdProjectScope()); err != nil {
		t.Fatalf("打开范围菜单失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click("Alpha"); err != nil {
		t.Fatalf("切换到项目 Alpha 失败：%v", err)
	}
	tester.Frame()

	wantAlphaDir := filepath.Join("/work/alpha", ".plume", "commands")
	if st.ShownProject != "/work/alpha" || st.ProjectDir != wantAlphaDir || !st.Loaded || !st.resultStale || st.LoadedKey != "/data\x00" {
		t.Fatalf("切到 Alpha 后同步状态异常：shown=%q projectDir=%q loaded=%v stale=%v key=%q",
			st.ShownProject, st.ProjectDir, st.Loaded, st.resultStale, st.LoadedKey)
	}
	if err := tester.Click(m.CmdNewCommand()); err != nil {
		t.Fatalf("切到 Alpha 后立即点击新建失败：%v", err)
	}
	tester.Frame()
	if !st.Creating || st.CreateScope != domaincmd.ScopeWorkspace {
		t.Fatalf("切到项目后点新建应默认落项目作用域：creating=%v scope=%q", st.Creating, st.CreateScope)
	}
	if !tester.HasText(m.CmdScopeProjectNamed("Alpha")) {
		t.Fatalf("扫盘前点新建应已渲染项目分段器：%q", tester.Texts())
	}
	if want := filepath.Join(wantAlphaDir, "….md"); !tester.HasText(want) {
		t.Fatalf("扫盘前点新建路径预览应为 %q，实际=%q", want, tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()

	// 2. 项目 A（含 deploy）-> 项目 B：扫盘完成前点新建并输入 deploy，应预览项目 B 路径且不误报项目 A 重名。
	st.Loaded = true
	st.LoadedKey = "/data\x00/work/alpha"
	st.Result = domaincmd.LoadResult{
		Commands: []domaincmd.DiskCommand{
			{
				Name:   "deploy",
				Path:   filepath.Join(wantAlphaDir, "deploy.md"),
				Scope:  domaincmd.ScopeWorkspace,
				Origin: domaincmd.OriginPlume,
			},
		},
	}
	st.Notify()
	tester.Frame()

	if err := tester.Click(m.CmdProjectScope()); err != nil {
		t.Fatalf("再次打开范围菜单失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click("Beta"); err != nil {
		t.Fatalf("切换到项目 Beta 失败：%v", err)
	}
	tester.Frame()

	wantBetaDir := filepath.Join("/work/beta", ".plume", "commands")
	if st.ProjectDir != wantBetaDir || len(st.Result.Commands) != 1 || !st.Loaded || !st.resultStale || st.LoadedKey != "/data\x00/work/alpha" {
		t.Fatalf("切到 Beta 后应保留旧结果防闪烁并标记过期：projectDir=%q cmds=%d loaded=%v stale=%v key=%q",
			st.ProjectDir, len(st.Result.Commands), st.Loaded, st.resultStale, st.LoadedKey)
	}
	if err := tester.Click(m.CmdNewCommand()); err != nil {
		t.Fatalf("切到 Beta 后立即点击新建失败：%v", err)
	}
	tester.Frame()
	tester.Type("deploy")
	tester.Frame()

	if tester.HasText(m.CmdNameTaken("deploy")) {
		t.Fatalf("切到项目 B 扫盘前不应误报项目 A 的重名提示：%q", tester.Texts())
	}
	wantBetaPreview := filepath.Join(wantBetaDir, "deploy.md")
	if !tester.HasText(wantBetaPreview) {
		t.Fatalf("切到项目 B 后路径预览应指向 %q，实际=%q", wantBetaPreview, tester.Texts())
	}
	if err := tester.Click(m.CmdCreateAndEdit()); err != nil {
		t.Fatalf("在项目 B 扫盘前提交 deploy 失败：%v", err)
	}
	tester.Frame()
	if createCalls != 1 || gotName != "deploy" || gotScope != domaincmd.ScopeWorkspace || gotCWD != "/work/beta" {
		t.Fatalf("OnCreate 参数不符：calls=%d name=%q scope=%q cwd=%q", createCalls, gotName, gotScope, gotCWD)
	}
	assertNoReactiveIssues(t, tester)
}

func TestResetOverlaysPreservesShownProject(t *testing.T) {
	var nilState *State
	nilState.ResetOverlays()

	st := &State{
		ShownProject:  "/work/alpha",
		ScopeMenuOpen: true,
		Creating:      true,
		CreateBusy:    true,
		CreateName:    "draft",
		CreateError:   "boom",
		CreateFocus:   true,
		DeleteTarget:  &domaincmd.DiskCommand{Name: "old", Path: "/work/alpha/.plume/commands/old.md"},
	}
	st.ResetOverlays()

	if st.ShownProject != "/work/alpha" {
		t.Fatalf("ResetOverlays 应保留 ShownProject，实际=%q", st.ShownProject)
	}
	if st.ScopeMenuOpen || st.Creating || st.CreateBusy || st.CreateName != "" || st.CreateError != "" || st.CreateFocus || st.DeleteTarget != nil {
		t.Fatalf("ResetOverlays 应清空全部浮层与表单状态：%+v", st)
	}
}

func TestScopeSwitchKeepsBodyMountedBeforeAsyncScanCompletes(t *testing.T) {
	m := testMessages()
	st := &State{
		ShownProject: "/work/alpha",
		Loaded:       true,
		LoadedKey:    "/data\x00/work/alpha",
		Dir:          "/data/commands",
		ProjectDir:   filepath.Join("/work/alpha", ".plume", "commands"),
	}
	var pendingApply func()
	host := &Host{
		DataDir: "/data",
		Projects: func() []ProjectChoice {
			return []ProjectChoice{
				{Path: "/work/alpha", Name: "Alpha"},
				{Path: "/work/beta", Name: "Beta"},
			}
		},
		Builtins: []BuiltinItem{
			{Name: "clear", Description: m.CmdClearDesc()},
			{Name: "commands", Description: m.CmdManageDesc()},
		},
		Reduced: true,
		OnScopeChanged: func(cwd string) {
			pendingApply = func() {
				st.Result = domaincmd.LoadResult{}
				st.Loaded = true
				st.Loading = false
				st.LoadedKey = "/data\x00" + cwd
				st.Notify()
			}
		},
	}

	tester := newViewTester(st, host, true)
	tester.Frame()

	// 1. 空态项目 A -> 空态项目 B：异步扫盘返回前不得卸载空态卡片，下方「内置」区块不得上跳。
	beforeBuiltin, ok := tester.Find(m.CmdBuiltin())
	if !ok {
		t.Fatal("切换前未找到内置命令区块标题")
	}
	if !tester.HasText(m.CmdEmptyTitle()) {
		t.Fatalf("切换前应展示空态卡片：%q", tester.Texts())
	}

	if err := tester.Click(m.CmdProjectScope()); err != nil {
		t.Fatalf("打开范围菜单失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click("Beta"); err != nil {
		t.Fatalf("切换到项目 Beta 失败：%v", err)
	}
	tester.Frame()

	if !tester.HasText("Beta") {
		t.Fatalf("切换后范围按钮应立即显示新项目名 Beta：%q", tester.Texts())
	}
	if !tester.HasText(m.CmdEmptyTitle()) {
		t.Fatalf("异步扫盘返回前空态卡片被提前卸载导致闪空：%q", tester.Texts())
	}
	midBuiltin, ok := tester.Find(m.CmdBuiltin())
	if !ok {
		t.Fatal("切换过渡帧未找到内置命令区块标题")
	}
	if math.Abs(float64(midBuiltin.Y-beforeBuiltin.Y)) > 0.5 {
		t.Fatalf("异步扫盘返回前内置区块发生垂直跳动：before=%.1f mid=%.1f", beforeBuiltin.Y, midBuiltin.Y)
	}

	if pendingApply == nil {
		t.Fatal("切换项目后应触发 OnScopeChanged 调度异步扫盘")
	}
	pendingApply()
	pendingApply = nil
	tester.Frame()

	afterBuiltin, ok := tester.Find(m.CmdBuiltin())
	if !ok {
		t.Fatal("异步回流后未找到内置命令区块标题")
	}
	if !tester.HasText(m.CmdEmptyTitle()) || math.Abs(float64(afterBuiltin.Y-beforeBuiltin.Y)) > 0.5 {
		t.Fatalf("异步回流后空态布局异常：hasEmpty=%v before=%.1f after=%.1f",
			tester.HasText(m.CmdEmptyTitle()), beforeBuiltin.Y, afterBuiltin.Y)
	}

	// 2. 有已安装命令的项目 B -> 空态个人：扫盘完成前保留旧列表避免闪空，完成后原子切至空态。
	st.Result = domaincmd.LoadResult{
		Commands: []domaincmd.DiskCommand{
			{
				Name:        "ship",
				Description: "发布命令",
				Path:        filepath.Join("/work/beta", ".plume", "commands", "ship.md"),
				Scope:       domaincmd.ScopeWorkspace,
				Origin:      domaincmd.OriginPlume,
			},
		},
	}
	st.Loaded = true
	st.LoadedKey = "/data\x00/work/beta"
	st.Notify()
	tester.Frame()
	if !tester.HasText("/ship") {
		t.Fatalf("刷新项目 B 命令后应渲染 /ship：%q", tester.Texts())
	}

	if err := tester.Click(m.CmdProjectScope()); err != nil {
		t.Fatalf("再次打开范围菜单失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(m.CmdSourcePersonal()); err != nil {
		t.Fatalf("切换到个人视图失败：%v", err)
	}
	tester.Frame()

	if !tester.HasText("/ship") {
		t.Fatalf("切换到个人视图且异步扫盘未返回前，应保留旧列表避免闪空：%q", tester.Texts())
	}
	if pendingApply == nil {
		t.Fatal("切换到个人视图后应触发 OnScopeChanged")
	}
	pendingApply()
	tester.Frame()

	if tester.HasText("/ship") || !tester.HasText(m.CmdEmptyTitle()) {
		t.Fatalf("异步扫盘回流后应原子切为个人空态：%q", tester.Texts())
	}
	assertNoReactiveIssues(t, tester)
}
