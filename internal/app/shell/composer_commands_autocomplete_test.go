// composer_commands_autocomplete_test.go 验证忙碌期插话/跟进投递、内置命令参数保留、自动补全失焦防复弹与缓存隔离。
package shell

import (
	"context"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
)

type blockingMultiTurnModel struct {
	mu      sync.Mutex
	turns   int
	started chan int
	release chan struct{}
}

func (m *blockingMultiTurnModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	m.mu.Lock()
	m.turns++
	turn := m.turns
	m.mu.Unlock()
	m.started <- turn

	select {
	case <-ctx.Done():
		return llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopAborted, Timestamp: time.Now().UnixMilli()}, nil
	case <-m.release:
		onText("ok")
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli()}, nil
	}
}

func TestComposerBusyDeliverySteerVsFollowUpAndCmdEnter(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	bm := &blockingMultiTurnModel{
		started: make(chan int, 8),
		release: make(chan struct{}),
	}
	t.Cleanup(func() { close(bm.release) })
	h.app.NewModel = func(gateway magpie.Gateway, modelID string) agent.Model {
		return bm
	}
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	workDir := t.TempDir()
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
	cmdDir := filepath.Join(workDir, ".plume", "commands")
	writeTestCommandFile(t, cmdDir, "nudge.md", "---\ndeliver: steer\n---\n立即纠偏：$ARGUMENTS\n")
	writeTestCommandFile(t, cmdDir, "later.md", "---\ndeliver: followUp\n---\n延后跟进：$ARGUMENTS\n")
	writeTestCommandFile(t, cmdDir, "plain.md", "默认投递：$ARGUMENTS\n")

	// 开启第 1 轮并停在运行中。
	h.app.turns.SendFromComposer("第 1 轮普通消息")
	h.applyUntil("第 1 轮会话建库并接管草稿", func() bool { return h.app.CurrentID != "" })
	select {
	case <-bm.started:
	case <-time.After(3 * time.Second):
		t.Fatal("第 1 轮未启动")
	}
	view := h.app.CurrentView()
	if view == nil || view.Cancel == nil {
		t.Fatal("第 1 轮应处于运行态")
	}

	// 1. deliver: followUp 排进队列，不打断当前轮。
	h.app.turns.SendFromComposerWithMode("/later 任务A", false)
	h.applyUntil("followUp 入队", func() bool { return !h.app.Composer.Ac.Expanding && len(view.Queue) == 1 })
	if view.Queue[0].Text != "延后跟进：任务A" || view.PendingSendNow != nil {
		t.Fatalf("followUp 应入队不打断：queue=%+v pendingSendNow=%+v", view.Queue, view.PendingSendNow)
	}

	// 2. 默认无 deliver 且普通 Enter（later=false）：对齐 Electron 走步骤边界插话（Steered=true 排在 followUp 之前，不强停当前步）。
	h.app.turns.SendFromComposerWithMode("/plain 任务B", false)
	h.applyUntil("默认命令步骤边界插话入队", func() bool { return !h.app.Composer.Ac.Expanding && len(view.Queue) == 2 })
	if view.Queue[0].Text != "默认投递：任务B" || !view.Queue[0].Steered || view.PendingSendNow != nil {
		t.Fatalf("默认 Enter 应走步骤边界插话且不强停：queue=%+v pendingSendNow=%+v", view.Queue, view.PendingSendNow)
	}

	// 3. deliver: steer 但按 ⌘+Enter（later=true）：仍排进普通队尾（Steered=false），不打断当前轮。
	h.app.turns.SendFromComposerWithMode("/nudge 稍后处理", true)
	h.applyUntil("⌘+Enter steer 强制入队", func() bool { return !h.app.Composer.Ac.Expanding && len(view.Queue) == 3 })
	if view.Queue[2].Text != "立即纠偏：稍后处理" || view.Queue[2].Steered || view.PendingSendNow != nil {
		t.Fatalf("⌘+Enter 下 steer 应强制排队：queue=%+v pendingSendNow=%+v", view.Queue, view.PendingSendNow)
	}

	// 4. deliver: steer 且普通提交（later=false）：对齐 Electron 走步骤边界插话（Steered=true，紧跟在已有插话后、followUp 前，不强制 Cancel 当前步）。
	h.app.turns.SendFromComposerWithMode("/nudge 立刻改方向", false)
	h.applyUntil("steer 写入步骤边界插话队列", func() bool { return !h.app.Composer.Ac.Expanding && len(view.Queue) == 4 })
	if view.Queue[1].Text != "立即纠偏：立刻改方向" || !view.Queue[1].Steered || view.PendingSendNow != nil {
		t.Fatalf("deliver: steer 应以步骤边界插话排队且不强停：queue=%+v pendingSendNow=%+v", view.Queue, view.PendingSendNow)
	}
	if view.Cancel == nil {
		t.Fatal("步骤边界插话不应强制取消正在执行的第 1 轮当前步")
	}
}

func TestComposerBuiltinPopupPreservesTrailingArgs(t *testing.T) {
	h := newHarness(t)
	h.app.Composer.Input = "/commands 多余的话"
	h.app.Composer.Ac.Open = true
	h.app.Composer.Ac.Trigger = state.ComposerTrigger{Kind: state.TriggerSlash, StartRune: 0, EndRune: len([]rune("/commands")), Query: "commands"}
	chatcomposer.ApplyAutocompleteFromClick(&h.app.App, &h.app.chat.composer, state.AcItem{Id: "cmd-commands", Kind: state.AcKindManage, Title: "/commands"})
	if h.app.Settings.SettingsOpen || h.app.Composer.Input != "/commands 多余的话" {
		t.Fatalf("点击 /commands 应仅填词而不打开设置并保留输入：open=%v input=%q", h.app.Settings.SettingsOpen, h.app.Composer.Input)
	}
	h.app.turns.SubmitComposer(h.app.Composer.Input, false, nil)
	if h.app.Settings.SettingsOpen || h.app.Composer.Input != "/commands 多余的话" {
		t.Fatalf("带尾部参数提交 /commands 应拒绝打开设置并保留输入：open=%v input=%q", h.app.Settings.SettingsOpen, h.app.Composer.Input)
	}
}

func TestComposerAutocompleteNoReopenBlurEscapeAndClickFocus(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	workDir := t.TempDir()
	proj := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
	writeTestCommandFile(t, filepath.Join(workDir, ".plume", "commands"), "review.md", "---\ndescription: 代码审查\nargument-hint: <file>\n---\nReview: $ARGUMENTS\n")

	s1, err := h.store.CreateInProject(context.Background(), proj.ID, proj.Path)
	if err != nil {
		t.Fatal(err)
	}
	list, err := h.store.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = list
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载会话", func() bool { return !h.app.CurrentView().Loading })
	chatcomposer.EnsureLocalExtensionsLoaded(&h.app.App, &h.app.chat.composer)
	h.applyUntil("加载命令", func() bool { return !h.app.Composer.Ac.ExtCacheLoading && len(h.app.Composer.Ac.Commands) == 1 })
	h.settle()

	// 1. Finding #4：光标后已有空白时按 Tab 填词，下一帧菜单不得复弹。
	h.app.Composer.PendingDraft = "/rev foo"
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Ac.PendingCursor = len([]rune("/rev"))
	h.app.Composer.PendingFocus = true
	h.notifyAll()
	h.tester.Frame()
	if !h.app.Composer.Ac.Open || h.app.Composer.Ac.Trigger.Query != "rev" {
		t.Fatalf("光标在 /rev| foo 时应打开补全菜单：open=%v trig=%+v", h.app.Composer.Ac.Open, h.app.Composer.Ac.Trigger)
	}
	h.tester.Key(0, ui.KeyTab)
	h.tester.Frame()
	if h.app.Composer.Input != "/review foo" || h.app.Composer.Ac.Open {
		t.Fatalf("Tab 补全后不应复弹菜单：input=%q open=%v", h.app.Composer.Input, h.app.Composer.Ac.Open)
	}
	h.tester.Frame()
	if h.app.Composer.Ac.Open {
		t.Fatalf("Tab 补全后的再下一帧也不应复弹菜单：open=%v trig=%+v", h.app.Composer.Ac.Open, h.app.Composer.Ac.Trigger)
	}

	// 2. Finding #4：光标后已有空白时鼠标点击补全，下一帧菜单同样不得复弹，且输入框保持聚焦。
	h.app.Composer.PendingDraft = "/rev bar"
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Ac.PendingCursor = len([]rune("/rev"))
	h.app.Composer.PendingFocus = true
	h.notifyAll()
	h.tester.Frame()
	if !h.app.Composer.Ac.Open || !h.tester.HasText("/review") {
		t.Fatalf("光标在 /rev| bar 时应列出 /review：open=%v texts=%q", h.app.Composer.Ac.Open, h.tester.Texts())
	}
	if err := h.tester.Click("/review"); err != nil {
		t.Fatalf("点击 /review 失败：%v", err)
	}
	h.tester.Frame()
	if h.app.Composer.Input != "/review bar" || h.app.Composer.Ac.Open || !h.tester.Focused("消息") {
		t.Fatalf("点击 /review 后应填词、关闭菜单且保持聚焦：input=%q open=%v focused=%v", h.app.Composer.Input, h.app.Composer.Ac.Open, h.tester.Focused("消息"))
	}
	h.tester.Frame()
	if h.app.Composer.Ac.Open {
		t.Fatalf("点击补全后的再下一帧不应复弹菜单")
	}

	// 3. Finding #5 & #17：点击 /clear 与 /commands 仅填词不立即执行，且输入框不丢焦点；打全再按 Enter 才执行。
	h.app.Composer.PendingDraft = "/cl"
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Ac.PendingCursor = len([]rune("/cl"))
	h.app.Composer.PendingFocus = true
	h.notifyAll()
	h.tester.Frame()
	if err := h.tester.Click("/clear"); err != nil {
		t.Fatalf("点击 /clear 失败：%v", err)
	}
	h.tester.Frame()
	if h.app.Composer.Input != "/clear " || h.app.CurrentID != s1.ID || !h.tester.Focused("消息") {
		t.Fatalf("点击 /clear 应仅填词不切会话且保持聚焦：input=%q id=%q focused=%v", h.app.Composer.Input, h.app.CurrentID, h.tester.Focused("消息"))
	}

	h.app.Composer.PendingDraft = "/co"
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Ac.PendingCursor = len([]rune("/co"))
	h.app.Composer.PendingFocus = true
	h.notifyAll()
	h.tester.Frame()
	if err := h.tester.Click("/commands"); err != nil {
		t.Fatalf("点击 /commands 失败：%v", err)
	}
	h.tester.Frame()
	if h.app.Composer.Input != "/commands " || h.app.Settings.SettingsOpen || !h.tester.Focused("消息") {
		t.Fatalf("点击 /commands 应仅填词不打开设置且保持聚焦：input=%q settingsOpen=%v focused=%v", h.app.Composer.Input, h.app.Settings.SettingsOpen, h.tester.Focused("消息"))
	}

	// 未打全 /co 按 Enter 仅填词为 "/commands "，再次按 Enter 才打开命令设置。
	h.app.Composer.PendingDraft = "/co"
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Ac.PendingCursor = len([]rune("/co"))
	h.app.Composer.PendingFocus = true
	h.notifyAll()
	h.tester.Frame()
	h.tester.Key(0, ui.KeyEnter)
	h.tester.Frame()
	if h.app.Composer.Input != "/commands " || h.app.Settings.SettingsOpen {
		t.Fatalf("未打全 /co 按 Enter 应仅填词：input=%q open=%v", h.app.Composer.Input, h.app.Settings.SettingsOpen)
	}
	h.tester.Key(0, ui.KeyEnter)
	h.tester.Frame()
	if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SecCommands {
		t.Fatalf("补全为 /commands 后再按 Enter 应打开命令设置：open=%v sec=%q", h.app.Settings.SettingsOpen, h.app.Settings.SettingsSection)
	}
	h.app.Settings.SettingsOpen = false
	h.notifyAll()
	h.settle()

	// 打全 /clear（浮层打开、无尾随空格）按 Enter 直接执行。
	h.app.Composer.PendingDraft = "/clear"
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Ac.PendingCursor = len([]rune("/clear"))
	h.app.Composer.PendingFocus = true
	h.notifyAll()
	h.tester.Frame()
	if !h.app.Composer.Ac.Open {
		t.Fatal("输入打全的 /clear 仍应打开菜单")
	}
	h.tester.Key(0, ui.KeyEnter)
	h.settle()
	if h.app.CurrentID != "" {
		t.Fatalf("打全 /clear 按 Enter 应直接开启新对话：currentID=%q", h.app.CurrentID)
	}

	// 4. Finding #8：弹层打开时点击弹层标题使输入框失焦后，按 Escape 仍可关闭弹层。
	h.app.Composer.PendingDraft = "/rev"
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Ac.PendingCursor = len([]rune("/rev"))
	h.app.Composer.PendingFocus = true
	h.notifyAll()
	h.tester.Frame()
	h.applyUntil("等待 /clear 后重新扫描命令", func() bool { return !h.app.Composer.Ac.ExtCacheLoading && len(h.app.Composer.Ac.Commands) == 1 })
	h.tester.Frame()
	if !h.app.Composer.Ac.Open {
		t.Fatal("应打开 /rev 补全弹层")
	}
	m := locales.In("zh")
	menu, ok := h.tester.AccessByRole(ui.RoleMenu, m.AcGroupCommands())
	if !ok {
		t.Fatalf("找不到命令菜单 RoleMenu，texts=%q", h.tester.Texts())
	}
	// 点击极简菜单卡片顶部 5px 呼吸留白区（非条目区）使输入框失焦但弹层保持打开。
	h.tester.ClickAt(ui.Point{X: menu.Bounds.X + 12, Y: menu.Bounds.Y + 2})
	h.tester.Frame()
	if h.tester.Focused("消息") || !h.app.Composer.Ac.Open {
		t.Fatalf("点击弹层留白区后输入框应失焦且弹层仍保持打开：focused=%v open=%v", h.tester.Focused("消息"), h.app.Composer.Ac.Open)
	}
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if h.app.Composer.Ac.Open {
		t.Fatal("输入框失焦状态下按 Escape 应关闭补全弹层")
	}
}

func TestComposerCacheIsolationLoadingHideAndPastedArgHint(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	dirA := t.TempDir()
	dirB := t.TempDir()
	writeTestCommandFile(t, filepath.Join(dirA, ".plume", "commands"), "only-a.md", "Cmd A\n")
	writeTestCommandFile(t, filepath.Join(dirB, ".plume", "commands"), "review.md", "---\ndescription: 审查\nargument-hint: <file>\n---\nReview $ARGUMENTS\n")
	if err := os.WriteFile(filepath.Join(dirA, "file_a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	projA := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dirA)
	projB := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dirB)
	sidebarproj.SelectWorkspaceProject(&h.app.App, &h.app.sidebar.projects, projA.ID)

	chatcomposer.EnsureLocalExtensionsLoaded(&h.app.App, &h.app.chat.composer)
	chatcomposer.EnsureWorkspaceFilesLoaded(&h.app.App, &h.app.chat.composer)
	h.applyUntil("加载项目 A 缓存", func() bool {
		return !h.app.Composer.Ac.ExtCacheLoading && !h.app.Composer.Ac.FileCacheLoading &&
			len(h.app.Composer.Ac.Commands) == 1 && len(h.app.Composer.Ac.Files) >= 1
	})
	keyA := dirA + "\x00" + h.app.DataDir
	cmdsA := append([]commands.DiskCommand(nil), h.app.Composer.Ac.Commands...)

	// 1. Finding #6：切到项目 B 立即清空 A 的 commands/skills/files 并递增代数，迟到的 A 扫描结果绝不污染 B。
	sidebarproj.SelectWorkspaceProject(&h.app.App, &h.app.sidebar.projects, projB.ID)
	if len(h.app.Composer.Ac.Commands) != 0 || len(h.app.Composer.Ac.Skills) != 0 || len(h.app.Composer.Ac.Files) != 0 ||
		h.app.Composer.Ac.ExtCacheLoading || h.app.Composer.Ac.FileCacheLoading || !h.app.Composer.Ac.ExtCacheAt.IsZero() {
		t.Fatalf("切项目后应彻底清空旧项目补全缓存与加载态：cmds=%d files=%d extLoading=%v", len(h.app.Composer.Ac.Commands), len(h.app.Composer.Ac.Files), h.app.Composer.Ac.ExtCacheLoading)
	}
	chatcomposer.ApplyScannedLocalExtensions(&h.app.App, keyA, cmdsA, nil)
	if len(h.app.Composer.Ac.Commands) != 0 || h.app.Composer.Ac.ExtCacheKey != "" {
		t.Fatalf("旧项目迟到扩展结果不应写入当前项目缓存：cmds=%+v key=%q", h.app.Composer.Ac.Commands, h.app.Composer.Ac.ExtCacheKey)
	}

	// 2. Finding #12：扫盘中（extCacheLoading=true）无匹配命令时不得闪现空弹层。
	h.app.Composer.Ac.ExtCacheLoading = true
	h.app.Composer.Ac.ExtCacheKey = dirB + "\x00" + h.app.DataDir
	h.app.Composer.PendingDraft = "/zzzznotfound"
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Ac.PendingCursor = len([]rune("/zzzznotfound"))
	h.app.Composer.PendingFocus = true
	h.notifyAll()
	h.tester.Frame()
	if h.app.Composer.Ac.Open {
		t.Fatalf("扫盘中无匹配命令时不应闪现空弹层：items=%+v", h.app.Composer.Ac.Items)
	}
	h.app.Composer.Ac.ExtCacheLoading = false

	// 3. Finding #13：未触发 / 菜单时直接粘贴/回溯 "/review "，自动拉取命令清单（需求 #007 不再在输入框内渲染多余参数提示行）。
	chatcomposer.InvalidateAutocompleteCaches(&h.app.App)
	h.app.Composer.PendingDraft = "/review "
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Ac.PendingCursor = len([]rune("/review "))
	h.app.Composer.PendingFocus = true
	h.notifyAll()
	h.tester.Frame()
	h.applyUntil("粘贴 /review 后自动加载扩展清单", func() bool {
		return !h.app.Composer.Ac.ExtCacheLoading && !h.app.Composer.Ac.ExtCacheAt.IsZero()
	})
	h.tester.Frame()
	if h.tester.HasText("/review <file>") {
		t.Fatalf("需求 #007 移除输入框内多余提示行后不应渲染 /review <file>，画面上是 %q", h.tester.Texts())
	}
	if name, hint, ok := chatcomposer.ActiveCommandArgHint(&h.app.App, &h.app.chat.composer, locales.In("zh")); !ok || name != "review" || hint != "<file>" {
		t.Fatalf("粘贴 /review 后应已自动加载扩展清单并可解析参数提示：ok=%v name=%q hint=%q", ok, name, hint)
	}
}
