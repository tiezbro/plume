package shell

import (
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	deskbridge "plume/internal/app/desktop/bridge"
	setdialog "plume/internal/app/settings/dialog"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/core/commands"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func TestCommandsSettingsE2E(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "on"

	var openedPaths []string
	var openedFiles []string
	var trashedPaths []string
	h.app.Host.OpenPathFn = func(path string) error {
		openedPaths = append(openedPaths, path)
		return nil
	}
	h.app.Host.OpenCommandFileFn = func(path string) error {
		openedFiles = append(openedFiles, path)
		return nil
	}
	h.app.Host.TrashPathFn = func(path string) error {
		trashedPaths = append(trashedPaths, path)
		return os.Remove(path)
	}

	m := locales.In("zh")
	h.settle()

	// 1. 输入框键入 /commands 回车 -> 清空输入、打开设置页并定位到 secCommands，渲染空态与内置命令。
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("点击消息输入框失败：%v", err)
	}
	h.tester.Type("/commands")
	h.tester.Frame()
	h.tester.Key(0, ui.KeyEnter)
	h.tester.Frame()

	if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SecCommands || h.app.Composer.Input != "" {
		t.Fatalf("/commands 应清空输入并打开命令设置页：open=%v sec=%q input=%q", h.app.Settings.SettingsOpen, h.app.Settings.SettingsSection, h.app.Composer.Input)
	}
	h.applyUntil("命令页初始扫描完成", func() bool {
		return setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loaded && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading
	})
	h.settle()

	for _, want := range []string{m.SettingsNavGroupAgent(), m.SettingsNavCommands(), m.CmdInstalled(), m.CmdEmptyTitle(), m.CmdBuiltin(), "clear", "commands"} {
		if !h.tester.HasText(want) {
			t.Fatalf("命令设置页初始应渲染 %q，画面上是 %q", want, h.tester.Texts())
		}
	}

	// 2. 切去其他章节再关闭设置 -> 验证状态重置，随后通过 Cmd+K 搜索「命令」点击「设置 · 命令」直达 secCommands。
	if err := h.tester.Click(m.SettingsNavGeneral()); err != nil {
		t.Fatalf("切到常规设置页失败：%v", err)
	}
	h.tester.Frame()
	if h.app.Settings.SettingsCommandsActive || setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ScopeMenuOpen {
		t.Fatalf("切到非命令章节应重置 commandsActive 与瞬态菜单：active=%v menu=%v", h.app.Settings.SettingsCommandsActive, setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ScopeMenuOpen)
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.Settings.SettingsOpen {
		t.Fatal("按 Escape 应关闭设置页")
	}

	h.tester.Key(ui.Cmd, ui.KeyK)
	h.settle()
	h.tester.Type(m.SettingsNavCommands())
	h.tester.Frame()
	cmdKSettingsCmd := m.CmdKSettingsPrefix(m.SettingsNavCommands())
	if !h.tester.HasText(cmdKSettingsCmd) {
		t.Fatalf("Cmd+K 搜索 %q 应出现 %q，画面上是 %q", m.SettingsNavCommands(), cmdKSettingsCmd, h.tester.Texts())
	}
	if err := h.tester.Click(cmdKSettingsCmd); err != nil {
		t.Fatalf("点击 Cmd+K 条目 %q 失败：%v", cmdKSettingsCmd, err)
	}
	h.tester.Frame()
	if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SecCommands {
		t.Fatalf("点击 Cmd+K「设置 · 命令」应直达命令设置页：open=%v sec=%q", h.app.Settings.SettingsOpen, h.app.Settings.SettingsSection)
	}
	h.applyUntil("Cmd+K 打开命令页扫描完成", func() bool {
		return setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loaded && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading
	})

	// 3. 新建个人命令 ship -> 校验文件存在且含模板、openCommandFileFn 收到路径、列表刷新显示 /ship。
	if err := h.tester.Click(m.CmdNewCommand()); err != nil {
		t.Fatalf("点击新建命令按钮失败：%v", err)
	}
	h.tester.Frame()
	if !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Creating || !setdialog.HasSettingsChildOverlay(&h.app.App, &h.app.settings.dialog) {
		t.Fatalf("打开新建弹窗后 Creating 与 hasSettingsChildOverlay 应为 true：creating=%v child=%v", setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Creating, setdialog.HasSettingsChildOverlay(&h.app.App, &h.app.settings.dialog))
	}
	h.tester.Type("ship")
	h.tester.Frame()
	if err := h.tester.Click(m.CmdCreateAndEdit()); err != nil {
		t.Fatalf("点击创建并编辑按钮失败：%v", err)
	}
	shipPath := filepath.Join(h.app.DataDir, "commands", "ship.md")
	h.applyUntil("创建个人命令 ship 并刷新完成", func() bool {
		return !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Creating && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateBusy &&
			!setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading && hasLoadedCommand(setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands, "ship")
	})

	shipRaw, err := os.ReadFile(shipPath)
	if err != nil {
		t.Fatalf("新建的个人命令文件应存在 %s：%v", shipPath, err)
	}
	if string(shipRaw) != m.CmdTemplate("ship") {
		t.Fatalf("个人命令模板内容不符：\ngot=%q\nwant=%q", string(shipRaw), m.CmdTemplate("ship"))
	}
	if len(openedFiles) != 1 || openedFiles[0] != shipPath {
		t.Fatalf("创建成功后应通过 openCommandFileFn 打开 %q，实际=%v", shipPath, openedFiles)
	}
	if !h.tester.HasText("ship") {
		t.Fatalf("列表刷新后应显示 ship，画面上是 %q", h.tester.Texts())
	}

	// 4. 添加项目并切换到项目视图 -> 打开项目目录（触发 openPathFn 且目录已创建）-> 在项目视图新建项目命令 review。
	workDir := t.TempDir()
	proj := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
	if proj == nil {
		t.Fatal("添加项目失败")
	}
	projDir := proj.Path
	h.tester.Frame()

	if err := h.tester.Click(m.CmdProjectScope()); err != nil {
		t.Fatalf("点击范围切换胶囊失败：%v", err)
	}
	h.tester.Frame()
	if !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ScopeMenuOpen || !setdialog.HasSettingsChildOverlay(&h.app.App, &h.app.settings.dialog) {
		t.Fatalf("打开范围菜单后 ScopeMenuOpen 与 hasSettingsChildOverlay 应为 true")
	}
	if err := h.tester.Click(proj.Name); err != nil {
		t.Fatalf("选择项目 %q 失败：%v", proj.Name, err)
	}
	h.applyUntil("切至项目视图并扫描完成", func() bool {
		return setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ShownProject == projDir &&
			setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loaded && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading &&
			setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ProjectDir == commands.ProjectDir(projDir)
	})

	if err := h.tester.Click(m.CmdOpenProjectDir()); err != nil {
		t.Fatalf("点击打开项目命令目录失败：%v", err)
	}
	wantProjDir := filepath.Join(projDir, ".plume", "commands")
	if len(openedPaths) != 1 || openedPaths[0] != wantProjDir {
		t.Fatalf("打开项目目录应触发 openPathFn(%q)，实际=%v", wantProjDir, openedPaths)
	}
	if info, statErr := os.Stat(wantProjDir); statErr != nil || !info.IsDir() {
		t.Fatalf("打开项目命令目录前应已自动创建目录 %q：err=%v", wantProjDir, statErr)
	}

	if err := h.tester.Click(m.CmdNewCommand()); err != nil {
		t.Fatalf("项目视图点击新建命令失败：%v", err)
	}
	h.tester.Frame()
	h.tester.Type("review")
	h.tester.Frame()
	if err := h.tester.Click(m.CmdCreateAndEdit()); err != nil {
		t.Fatalf("项目视图提交新建命令 review 失败：%v", err)
	}
	reviewPath := filepath.Join(projDir, ".plume", "commands", "review.md")
	h.applyUntil("创建项目命令 review 并刷新完成", func() bool {
		return !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Creating && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateBusy &&
			!setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading && hasLoadedCommand(setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands, "review")
	})
	if _, err := os.Stat(reviewPath); err != nil {
		t.Fatalf("项目命令文件应落入 %q：%v", reviewPath, err)
	}
	if len(openedFiles) != 2 || openedFiles[1] != reviewPath {
		t.Fatalf("创建项目命令应打开 %q，实际=%v", reviewPath, openedFiles)
	}

	// 5. 在项目视图打开新建框并选「个人」创建 note -> 自动切回个人视图且列表显示 /note。
	if err := h.tester.Click(m.CmdNewCommand()); err != nil {
		t.Fatalf("打开新建框准备创建个人命令 note 失败：%v", err)
	}
	h.tester.Frame()
	h.tester.Type("note")
	h.tester.Frame()
	if err := h.tester.Click(m.CmdSourcePersonal()); err != nil {
		t.Fatalf("新建框选择「个人」作用域失败：%v", err)
	}
	h.tester.Frame()
	if err := h.tester.Click(m.CmdCreateAndEdit()); err != nil {
		t.Fatalf("提交创建个人命令 note 失败：%v", err)
	}
	notePath := filepath.Join(h.app.DataDir, "commands", "note.md")
	h.applyUntil("在项目视图建个人命令自动切回个人视图并刷新完成", func() bool {
		return !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Creating && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateBusy &&
			!setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading && setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ShownProject == "" &&
			hasLoadedCommand(setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands, "note")
	})
	if _, err := os.Stat(notePath); err != nil {
		t.Fatalf("个人命令 note 应落入 %q：%v", notePath, err)
	}
	if !h.tester.HasText("note") || !h.tester.HasText("ship") {
		t.Fatalf("自动切回个人视图后列表应显示 note 与 ship，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click(m.CmdEditNamed("note")); err != nil {
		t.Fatalf("点击编辑个人命令 note 失败：%v", err)
	}
	if len(openedFiles) != 4 || openedFiles[3] != notePath {
		t.Fatalf("点击编辑 note 应调用 openCommandFileFn(%q)，实际=%v", notePath, openedFiles)
	}

	// 6. 外部修改磁盘上的 ship.md 描述后调用 onMainWindowFocused() -> 设置页自动刷新展示新描述，同时失效补全缓存。
	const editedDesc = "外部编辑器更新后的发布命令"
	if err := os.WriteFile(shipPath, []byte("---\ndescription: "+editedDesc+"\n---\n发布到生产：$ARGUMENTS\n"), 0o644); err != nil {
		t.Fatalf("外部修改 ship.md 失败：%v", err)
	}
	h.app.Composer.Ac.ExtCacheAt = time.Now()
	h.app.Composer.Ac.CachedItemsValid = true
	h.app.onMainWindowFocused()
	if !h.app.Composer.Ac.ExtCacheAt.IsZero() || h.app.Composer.Ac.CachedItemsValid {
		t.Fatalf("onMainWindowFocused 应失效外部命令缓存：extCacheAt=%v valid=%v", h.app.Composer.Ac.ExtCacheAt, h.app.Composer.Ac.CachedItemsValid)
	}
	h.applyUntil("窗口获焦自动刷新 ship 新描述", func() bool {
		if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading {
			return false
		}
		for _, cmd := range setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands {
			if cmd.Name == "ship" && cmd.Description == editedDesc {
				return true
			}
		}
		return false
	})
	if !h.tester.HasText(editedDesc) {
		t.Fatalf("窗口获焦自动刷新后页面应展示新描述 %q，画面上是 %q", editedDesc, h.tester.Texts())
	}

	// 7. 删除确认框守护（hasSettingsChildOverlay=true、外侧点击不误关设置页）-> 确认删除 -> 未加载路径安全拦截。
	if err := h.tester.Click(m.CmdDeleteNamed("ship")); err != nil {
		t.Fatalf("点击 ship 删除按钮失败：%v", err)
	}
	h.tester.Frame()
	if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).DeleteTarget == nil || setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).DeleteTarget.Name != "ship" {
		t.Fatalf("点击删除应弹出 ship 确认框：target=%+v", setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).DeleteTarget)
	}
	if !setdialog.HasSettingsChildOverlay(&h.app.App, &h.app.settings.dialog) || !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatalf("删除确认框打开期间子浮层与模态遮罩守卫应为 true：child=%v modal=%v", setdialog.HasSettingsChildOverlay(&h.app.App, &h.app.settings.dialog), deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge))
	}
	// 点击设置卡片外侧暗幕 (10, 10)：仅关闭子确认框，绝不误关主设置弹窗。
	h.tester.Press(ui.Point{X: 10, Y: 10}, 0)
	h.tester.Frame()
	h.tester.Release(ui.Point{X: 10, Y: 10})
	h.tester.Frame()
	if !h.app.Settings.SettingsOpen {
		t.Fatal("删除确认框打开时点击设置外侧背景不得误关主设置页")
	}
	if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).DeleteTarget != nil {
		t.Fatalf("点击确认框外侧暗幕应先关闭确认框：target=%+v", setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).DeleteTarget)
	}

	// 再次打开确认框并点击确认删除。
	if err := h.tester.Click(m.CmdDeleteNamed("ship")); err != nil {
		t.Fatalf("再次点击 ship 删除按钮失败：%v", err)
	}
	h.tester.Frame()
	if err := h.tester.Click(m.CommonDelete()); err != nil {
		t.Fatalf("点击确认删除按钮失败：%v", err)
	}
	h.applyUntil("确认删除 ship 并刷新完成", func() bool {
		return !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).PendingPaths[shipPath] &&
			!setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading && !hasLoadedCommand(setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands, "ship")
	})
	if len(trashedPaths) != 1 || trashedPaths[0] != shipPath {
		t.Fatalf("确认删除应把 %q 交给 trashPathFn，实际=%v", shipPath, trashedPaths)
	}
	if _, err := os.Stat(shipPath); !os.IsNotExist(err) {
		t.Fatalf("ship.md 应已被移入废纸篓（删除）：err=%v", err)
	}

	// 安全校验：对不在已加载命令清单中的外部路径发起删除必须被拦截，绝不调用 trashPathFn。
	outsideFile := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.app.PendingToasts = nil
	setdialog.RemoveCommandFromSettings(&h.app.App, &h.app.settings.dialog, commands.DiskCommand{Name: "secret", Path: outsideFile}, "", m)
	var blockedToast ui.Toast
	h.applyUntil("拦截未加载路径删除并刷新完成", func() bool {
		if len(h.app.PendingToasts) > 0 && blockedToast.Title == "" {
			blockedToast = h.app.PendingToasts[0]
		}
		return !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).PendingPaths[outsideFile] &&
			!setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading && blockedToast.Title != ""
	})
	if len(trashedPaths) != 1 {
		t.Fatalf("未加载路径不得触发 trashPathFn：trashedPaths=%v", trashedPaths)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("被拦截的外部文件应保持完好：%v", err)
	}
	if blockedToast.Type != "error" || !strings.Contains(blockedToast.Title, m.CmdNotALoadedCommand()) {
		t.Fatalf("拦截未加载路径应弹包含 %q 的 error Toast，实际=%+v", m.CmdNotALoadedCommand(), blockedToast)
	}
	if !h.tester.HasText(m.CmdDeleteFailed(m.CmdNotALoadedCommand())) {
		t.Fatalf("拦截未加载路径应渲染错误 Toast，画面上是 %q", h.tester.Texts())
	}

	// 8. 改写项目命令 review.md 的展开正文 -> 关闭设置回到聊天输入框 -> 键入 / 立即出现 /review 并可展开发送给模拟模型。
	if err := os.WriteFile(reviewPath, []byte("---\ndescription: 审查当前改动\n---\n审查：$ARGUMENTS\n"), 0o644); err != nil {
		t.Fatalf("写入 review.md 正文失败：%v", err)
	}
	h.app.onMainWindowFocused()
	h.applyUntil("关闭设置前刷新完成", func() bool { return !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading })

	if err := h.tester.Click(m.SettingsCloseLabel()); err != nil {
		t.Fatalf("点击关闭设置按钮失败：%v", err)
	}
	h.settle()
	if h.app.Settings.SettingsOpen || h.app.Settings.SettingsCommandsActive {
		t.Fatalf("关闭设置后应重置状态：open=%v active=%v", h.app.Settings.SettingsOpen, h.app.Settings.SettingsCommandsActive)
	}

	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("回到聊天输入框失败：%v", err)
	}
	h.tester.Type("/")
	h.tester.Frame()
	h.applyUntil("输入框 / 立即加载新建的项目命令 /review", func() bool {
		return !h.app.Composer.Ac.ExtCacheLoading && hasLoadedCommand(h.app.Composer.Ac.Commands, "review")
	})
	h.tester.Frame()
	if !h.app.Composer.Ac.Open || !h.tester.HasText("/review") {
		t.Fatalf("输入 / 应立即弹出并包含刚新建的项目命令 /review：open=%v texts=%q", h.app.Composer.Ac.Open, h.tester.Texts())
	}

	h.tester.Type("review main.go")
	h.tester.Frame()
	if h.app.Composer.Input != "/review main.go" {
		t.Fatalf("输入后输入框应为 \"/review main.go\"，实际=%q (ac.open=%v)", h.app.Composer.Input, h.app.Composer.Ac.Open)
	}
	h.tester.Key(0, ui.KeyEnter)
	go func() {
		h.model.next <- "审查完成"
		close(h.model.next)
	}()
	h.applyUntil("展开项目命令 /review 发送给模拟模型并完成回复", func() bool {
		v := h.app.CurrentView()
		return v != nil && len(v.Messages) >= 2 && v.Messages[1].Done
	})
	v := h.app.CurrentView()
	if v.Messages[0].Text != "审查：main.go" || v.Messages[1].Text != "审查完成" {
		t.Fatalf("展开并发送给模拟模型的结果不符：user=%q assistant=%q failed=%q stopped=%v len=%d",
			v.Messages[0].Text, v.Messages[1].Text, v.Messages[1].Failed, v.Messages[1].Stopped, len(v.Messages))
	}
}

func hasLoadedCommand(cmds []commands.DiskCommand, name string) bool {
	for _, cmd := range cmds {
		if cmd.Name == name {
			return true
		}
	}
	return false
}

func writeSettingsTestCommand(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建命令目录失败 %s：%v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写入命令文件失败 %s：%v", path, err)
	}
}

func TestCommandsSettingsE2ECloseAnimationNoRescan(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "off"
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecCommands
	h.notifyAll()
	h.settle()
	h.applyUntil("初始命令扫描完成", func() bool {
		return setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loaded && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading
	})
	h.settle()

	genBefore := setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).LoadGen
	m := locales.In("zh")
	if err := h.tester.Click(m.SettingsCloseLabel()); err != nil {
		t.Fatalf("点击关闭设置失败：%v", err)
	}
	if h.app.Settings.SettingsOpen {
		t.Fatal("点击关闭后 settingsOpen 应立即为 false")
	}

	sawLeavingFrame := false
	for range 30 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		if h.tester.HasText(m.CmdInstalled()) {
			sawLeavingFrame = true
		}
		if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).LoadGen != genBefore {
			t.Fatalf("关闭退场动画期间不应触发额外扫盘：got LoadGen=%d want=%d", setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).LoadGen, genBefore)
		}
	}
	if !sawLeavingFrame {
		t.Fatal("测试应覆盖至少一帧退场动画渲染")
	}
	h.settle()
	if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).LoadGen != genBefore || h.app.Settings.SettingsCommandsActive {
		t.Fatalf("退场完成后状态异常：LoadGen=%d(want %d) active=%v", setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).LoadGen, genBefore, h.app.Settings.SettingsCommandsActive)
	}
}

func TestCommandsSettingsE2ERefreshSyncClearsAndProjectRemovedDuringAsync(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "on"

	writeSettingsTestCommand(t, filepath.Join(h.app.DataDir, "commands", "personal-cmd.md"), "个人命令")
	projADir := t.TempDir()
	projBDir := t.TempDir()
	writeSettingsTestCommand(t, filepath.Join(projADir, ".plume", "commands", "proj-cmd.md"), "项目 A 命令")
	projA := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projADir)
	projB := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projBDir)
	if projA == nil || projB == nil {
		t.Fatal("添加测试项目失败")
	}

	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecCommands
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ShownProject = projA.Path
	h.tester.Frame()
	h.applyUntil("项目 A 初始加载完成", func() bool {
		return setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loaded && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading &&
			hasLoadedCommand(setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands, "proj-cmd")
	})

	// 1. 切到项目 B 并发起刷新：在异步回调落地前，ProjectDir 应立即切至项目 B，
	// 同时保留旧的 Loaded/Result 防止过渡帧闪空，并用旧 LoadedKey 隔离新建重名校验。
	wantOldKey := h.app.DataDir + "\x00" + projA.Path
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ShownProject = projB.Path
	setdialog.RefreshSettingsCommands(&h.app.App, &h.app.settings.dialog, true)
	st := setdialog.CommandsState(&h.app.App, &h.app.settings.dialog)
	if got, want := st.ProjectDir, commands.ProjectDir(projB.Path); got != want {
		t.Fatalf("异步扫盘前 ProjectDir=%q，期望 %q", got, want)
	}
	if !st.Loaded || st.LoadedKey != wantOldKey || !hasLoadedCommand(st.Result.Commands, "proj-cmd") {
		t.Fatalf("异步扫盘前应保留旧项目结果防闪烁且保留旧 LoadedKey 隔离重名检测：loaded=%v key=%q(want %q) cmds=%d",
			st.Loaded, st.LoadedKey, wantOldKey, len(st.Result.Commands))
	}
	h.tester.Frame()
	if !h.tester.HasText("proj-cmd") {
		t.Fatalf("异步扫盘落地前画面不应闪空旧命令列表：%q", h.tester.Texts())
	}
	h.applyUntil("项目 B 扫描完成", func() bool {
		return st.Loaded && !st.Loading && st.LoadedKey == h.app.DataDir+"\x00"+projB.Path
	})
	h.tester.Frame()
	if hasLoadedCommand(st.Result.Commands, "proj-cmd") || h.tester.HasText("proj-cmd") {
		t.Fatalf("项目 B 扫描完成后不应残留项目 A 命令：%#v", st.Result.Commands)
	}

	// 2. 切回项目 A 并启动异步刷新，在扫描回调落主线程前移除全部项目：Loading 不得卡死，且自动重扫出个人命令。
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ShownProject = projA.Path
	setdialog.RefreshSettingsCommands(&h.app.App, &h.app.settings.dialog, true)
	if !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading {
		t.Fatal("发起异步刷新后 Loading 应为 true")
	}
	var staleApply func()
	select {
	case staleApply = <-h.updates:
	case <-time.After(5 * time.Second):
		t.Fatal("等待异步扫描回调超时")
	}
	h.app.Projects = nil
	staleApply()

	h.applyUntil("项目移除后自动回落加载个人命令", func() bool {
		return !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading && setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loaded &&
			hasLoadedCommand(setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands, "personal-cmd")
	})
	if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ProjectDir != "" || hasLoadedCommand(setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands, "proj-cmd") {
		t.Fatalf("回落个人作用域后不应残留项目目录或项目命令：projectDir=%q cmds=%+v",
			setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ProjectDir, setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands)
	}
}

func TestCommandsSettingsE2EResetOverlaysOnCloseAndSwitch(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "on"

	projDir := t.TempDir()
	writeSettingsTestCommand(t, filepath.Join(projDir, ".plume", "commands", "sample.md"), "示例")
	proj := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)
	if proj == nil {
		t.Fatal("添加项目失败")
	}

	m := locales.In("zh")
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecCommands
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ShownProject = proj.Path
	h.notifyAll()
	h.tester.Frame()
	h.applyUntil("初始扫描完成", func() bool {
		return setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loaded && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading &&
			hasLoadedCommand(setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands, "sample")
	})

	// 打开新建弹窗后关闭设置再重开：Creating 与表单瞬态清空，ShownProject 保留。
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).OpenCreate(commands.ScopeWorkspace)
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateName = "draft"
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateError = "err"
	h.tester.Frame()
	h.app.Settings.SettingsOpen = false
	h.notifyAll()
	h.settle()
	h.app.Settings.SettingsOpen = true
	h.notifyAll()
	h.tester.Frame()
	h.applyUntil("重开命令页扫描完成", func() bool {
		return setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loaded && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading
	})
	if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Creating || setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateName != "" || setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateError != "" || setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).DeleteTarget != nil {
		t.Fatalf("关闭重开后不应残留新建或删除弹窗状态：%+v", setdialog.CommandsState(&h.app.App, &h.app.settings.dialog))
	}
	if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ShownProject != proj.Path {
		t.Fatalf("关闭重开后应保留 ShownProject=%q，实际=%q", proj.Path, setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ShownProject)
	}

	// 打开删除确认框后切离章节再切回：DeleteTarget 应被清理。
	if err := h.tester.Click(m.CmdDeleteNamed("sample")); err != nil {
		t.Fatalf("点击删除按钮失败：%v", err)
	}
	h.tester.Frame()
	if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).DeleteTarget == nil {
		t.Fatal("点击删除按钮后应弹出删除确认框")
	}
	setdialog.SwitchSettingsSection(&h.app.App, &h.app.settings.dialog, state.SecGeneral)
	h.tester.Frame()
	setdialog.SwitchSettingsSection(&h.app.App, &h.app.settings.dialog, state.SecCommands)
	h.tester.Frame()
	if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).DeleteTarget != nil || setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Creating {
		t.Fatalf("切离章节再切回后弹窗应已清空：creating=%v target=%+v",
			setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Creating, setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).DeleteTarget)
	}
}

func TestCommandsSettingsE2ERelativeProjectIgnored(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Chdir(t.TempDir())

	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "on"
	writeSettingsTestCommand(t, filepath.Join("rel-proj", ".plume", "commands", "relcmd.md"), "相对路径项目命令")
	writeSettingsTestCommand(t, filepath.Join(h.app.DataDir, "commands", "usercmd.md"), "个人命令")

	h.app.Projects = []project.Project{{ID: "p-rel", Name: "RelProj", Path: "rel-proj"}}
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ShownProject = "rel-proj"
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecCommands
	h.notifyAll()
	h.tester.Frame()
	h.applyUntil("忽略相对路径项目并加载个人命令完成", func() bool {
		return setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loaded && !setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Loading
	})

	if len(setdialog.CommandsSettingsProjects(&h.app.App)) != 0 {
		t.Fatalf("相对路径项目应从范围选项中过滤：got=%+v", setdialog.CommandsSettingsProjects(&h.app.App))
	}
	if setdialog.CommandsSettingsActiveCWD(&h.app.App, &h.app.settings.dialog) != "" || setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ProjectDir != "" {
		t.Fatalf("相对路径项目应回落未选项目：cwd=%q projectDir=%q",
			setdialog.CommandsSettingsActiveCWD(&h.app.App, &h.app.settings.dialog), setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ProjectDir)
	}
	if hasLoadedCommand(setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands, "relcmd") {
		t.Fatalf("相对路径项目的工作区命令不得被加载：cmds=%+v", setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands)
	}
	if !hasLoadedCommand(setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands, "usercmd") {
		t.Fatalf("忽略相对路径项目后仍应正常加载个人命令：cmds=%+v", setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Result.Commands)
	}
}
