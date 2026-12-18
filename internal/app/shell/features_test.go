package shell

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	deskbridge "plume/internal/app/desktop/bridge"
	deskmedia "plume/internal/app/desktop/media"
	panelterminal "plume/internal/app/panel/terminal"
	setstorage "plume/internal/app/settings/storage"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
)

// richScriptedModel 支持测试思考块、重试通知、Token 用量和多轮步骤。
type richScriptedModel struct {
	mu      sync.Mutex
	handler func(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error)
}

func (m *richScriptedModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return m.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (m *richScriptedModel) StreamWithOptions(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	m.mu.Lock()
	fn := m.handler
	m.mu.Unlock()
	return fn(ctx, history, opts, cb)
}

func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 51, G: 156, B: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestTitleBarMenuHistoryShortcutsAndNarrowDrawer(t *testing.T) {
	h := newHarness(t)
	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "会话一", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "一"}}, Timestamp: now - 2000}})
	s2 := seedTestSession(t, h, "会话二", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "二"}}, Timestamp: now - 1000}})
	h.app.sessions.OpenSession(s1.ID)
	h.app.sessions.OpenSession(s2.ID)
	h.settle()

	// 点击顶行纯文本标题本身不弹菜单（仅用于显示与拖窗），点击右侧 28×28 的「⋯」按钮才打开下拉会话菜单。
	var titleRect ui.Rect
	ok := false
	for _, info := range h.tester.AccessAll() {
		if info.Name == "会话二" && info.Bounds.Y < kit.MainToolbarHeight {
			titleRect = info.Bounds
			ok = true
			break
		}
	}
	if !ok || titleRect.Y >= kit.MainToolbarHeight {
		t.Fatalf("找不到顶行会话标题：rect=%v ok=%v", titleRect, ok)
	}
	h.tester.MoveTo(ui.Point{X: titleRect.X + titleRect.W/2, Y: titleRect.Y + titleRect.H/2})
	h.tester.Frame()
	if h.tester.Cursor() == s.CursorPointer {
		t.Fatal("悬停顶行纯文本标题不应切换为指针光标")
	}
	h.tester.ClickAt(ui.Point{X: titleRect.X + titleRect.W/2, Y: titleRect.Y + titleRect.H/2})
	h.settle()
	if _, ok := h.tester.Find("会话选项"); ok {
		t.Fatal("点击顶行纯文本标题不应打开会话菜单")
	}

	actionBtn, ok := h.tester.Find("会话操作")
	if !ok || actionBtn.Y >= kit.MainToolbarHeight || actionBtn.W != 28 || actionBtn.H != 28 {
		t.Fatalf("顶行会话操作按钮应为 28×28：rect=%v ok=%v", actionBtn, ok)
	}
	if actionBtn.X < titleRect.X+titleRect.W {
		t.Fatalf("会话操作按钮应位于标题右侧：title=%v btn=%v", titleRect, actionBtn)
	}
	if err := h.tester.Click("会话操作"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("导出为 Markdown") || !h.tester.HasText("导出为 SQLite") {
		t.Fatalf("顶行会话菜单应包含导出项，画面上是 %q", h.tester.Texts())
	}
	// 再次点击顶行「⋯」按钮收起菜单。
	if err := h.tester.Click("会话操作"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if _, ok := h.tester.Find("会话选项"); ok {
		t.Fatal("再次点击顶行会话操作按钮应关闭会话菜单")
	}

	// 键盘回车打开菜单、Esc 关闭后焦点回到「⋯」按钮。
	if !h.tester.Focused("会话操作") {
		t.Fatal("点击切换后焦点应停在顶行会话操作按钮")
	}
	h.tester.Key(0, ui.KeyEnter)
	h.settle()
	if _, ok := h.tester.Find("会话选项"); !ok {
		t.Fatal("回车应打开顶行会话菜单")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if _, ok := h.tester.Find("会话选项"); ok {
		t.Fatal("按 Esc 应关闭顶行会话菜单")
	}
	if !h.tester.Focused("会话操作") {
		t.Fatal("按 Esc 关闭顶行会话菜单后焦点应回到「⋯」按钮")
	}

	// 通过顶行「⋯」菜单重命名为长标题，验证窄窗与矮窗下标题自动截断让位、按钮保持完整 28px 可见、菜单不越出窗口边界。
	longTitle := "这是一段用于验证窄窗口标题让位的很长会话标题，菜单按钮必须始终可见"
	if err := h.tester.Click("会话操作"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tester.Click("重命名"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.tester.Type(longTitle)
	h.tester.Key(0, ui.KeyEnter)
	h.applyUntil("顶行重命名落库", func() bool {
		got, found := h.app.FindSession(s2.ID)
		return found && got.Title == longTitle && h.app.SessionList.Rename == nil
	})
	h.settle()
	if err := h.tester.Click("会话操作"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	for _, size := range [][2]int{{380, 760}, {900, 440}, {380, 440}} {
		h.tester.Resize(float32(size[0]), float32(size[1]))
		h.settle()
		menuRect, ok := h.tester.Find("会话选项")
		if !ok {
			t.Fatalf("窗口缩至 %dx%d 后顶行菜单消失", size[0], size[1])
		}
		btnRect, ok := h.tester.Find("会话操作")
		if !ok {
			t.Fatalf("窗口缩至 %dx%d 后找不到顶行会话操作按钮", size[0], size[1])
		}
		curTitle, ok := h.tester.Find(longTitle)
		if !ok {
			t.Fatalf("窗口缩至 %dx%d 后找不到顶行长标题", size[0], size[1])
		}
		if btnRect.W != 28 || btnRect.X+btnRect.W > float32(size[0]) {
			t.Fatalf("窗口 %dx%d 下顶行按钮应完整保持 28px 且不越界：btn=%v", size[0], size[1], btnRect)
		}
		if curTitle.X+curTitle.W > btnRect.X+0.5 {
			t.Fatalf("窗口 %dx%d 下长标题应截断让位给按钮：title=%v btn=%v", size[0], size[1], curTitle, btnRect)
		}
		if menuRect.X < 0 || menuRect.X+menuRect.W > float32(size[0])+0.5 || menuRect.Y+menuRect.H > float32(size[1])+0.5 {
			t.Fatalf("窗口 %dx%d 下顶行菜单越出窗口边界：menu=%v", size[0], size[1], menuRect)
		}
	}
	h.tester.Resize(1280, 820)
	h.settle()

	// 切到新对话时关闭菜单并隐藏顶行入口，再切回会话不带回旧菜单。
	h.tester.Key(ui.Cmd, ui.KeyN)
	h.settle()
	if _, ok := h.tester.Find("会话选项"); ok {
		t.Fatal("切到新对话后应关闭旧会话菜单")
	}
	if _, ok := h.tester.Find("会话操作"); ok {
		t.Fatal("新对话欢迎页不应显示顶行会话操作按钮")
	}
	h.app.sessions.OpenSession(s2.ID)
	h.settle()
	if _, ok := h.tester.Find("会话选项"); ok {
		t.Fatal("切回会话不应带回旧菜单")
	}
	h.app.sessions.OpenSession(s1.ID)
	h.app.sessions.OpenSession(s2.ID)
	h.settle()

	// 键盘快捷键与鼠标侧键后退/前进。
	if runtime.GOOS == "darwin" {
		h.tester.Key(ui.Cmd, ui.KeyBracketLeft)
	} else {
		h.tester.Key(ui.Alt, ui.KeyLeft)
	}
	h.tester.Frame()
	if h.app.CurrentID != s1.ID {
		t.Fatalf("快捷键后退应回到会话一，实际 %q", h.app.CurrentID)
	}
	h.tester.Key(0, ui.KeyForward)
	h.tester.Frame()
	if h.app.CurrentID != s2.ID {
		t.Fatalf("KeyForward 前进应回到会话二，实际 %q", h.app.CurrentID)
	}

	// 窄窗口下侧栏转为浮层抽屉，按 Esc 收起。
	h.tester.Resize(640, 760)
	h.settle()
	if _, ok := h.tester.Find("会话侧栏"); !ok {
		t.Fatalf("窄窗口展开侧栏时应渲染为浮层抽屉，画面上是 %q", h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.SidebarOpen {
		t.Fatal("窄窗口按 Esc 应收起抽屉侧栏")
	}
}

func TestCodeBlockRunInTerminal(t *testing.T) {
	if got := panelterminal.CleanShellCommand("# 注释\n$ echo hi\n  ls -la\n"); got != "echo hi\nls -la" {
		t.Fatalf("cleanShellCommand 异常：%q", got)
	}

	h := newHarness(t)
	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "脚本会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "给条命令"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "```bash\n$ echo plume-run-ok\n```"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载消息", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	if err := h.tester.Click("在终端运行"); err != nil {
		t.Fatalf("找不到 shell 代码块的在终端运行按钮：%v", err)
	}
	h.settle()
	tab, ok := h.activePanelTab()
	if !h.app.panelCtrl.IsPanelOpen() || !ok || tab.Kind != string(state.PanelTerminal) || !panelterminal.HasLiveTerminal(&h.app.panels.terminal, tab.ID) {
		t.Fatal("点击在终端运行后应打开右侧终端面板")
	}
}

func TestThinkingBlockRetryContextMeterAndContinue(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	chatmodelmenu.ChooseModel(&h.app.App, &h.app.chat.modelmenu, 0) // 模型 A，400K 上下文
	h.app.Prefs.ThinkingEffort = string(llm.ThinkingMedium)
	h.app.Prefs.ShowThinking = true

	retryGate := make(chan struct{})
	finishGate := make(chan struct{})
	turnCalls := 0
	rich := &richScriptedModel{
		handler: func(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
			turnCalls++
			if turnCalls == 1 {
				if opts.Thinking != llm.ThinkingMedium {
					t.Errorf("应透传思考档位 medium，实际 %q", opts.Thinking)
				}
				cb.OnRetry(llm.RetryNotice{Attempt: 1, MaxAttempts: 3, Delay: 2 * time.Second, Reason: "触发限流（429）", Detail: "slow down"})
				<-retryGate
				cb.OnThinking("先拆解需求")
				cb.OnText("正文回复")
				<-finishGate
				return llm.Message{
					Role:       llm.RoleAssistant,
					Content:    []llm.Content{{Type: "thinking", Thinking: "先拆解需求", Signature: "sig"}, {Type: "text", Text: "正文回复"}},
					Usage:      &llm.Usage{Input: 40_000, Output: 10_000, CacheRead: 5_000, Total: 55_000},
					StopReason: llm.StopAborted,
					Timestamp:  time.Now().UnixMilli(),
				}, nil
			}
			cb.OnText("续写完成")
			return llm.Message{
				Role:       llm.RoleAssistant,
				Content:    []llm.Content{{Type: "text", Text: "续写完成"}},
				Usage:      &llm.Usage{Input: 50_000, Output: 5_000, Total: 55_000},
				StopReason: llm.StopDone,
				Timestamp:  time.Now().UnixMilli(),
			}, nil
		},
	}
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model { return rich }
	h.settle()

	h.sendByEnter("测试思考")
	h.applyUntil("重试通知到达", func() bool {
		v := h.app.CurrentView()
		return v != nil && len(v.Messages) == 2 && v.Messages[1].Retry != nil
	})
	if !h.tester.HasText("正在重试（第 1/3 次）· 触发限流（429）") {
		t.Fatalf("应展示重试状态行，画面上是 %q", h.tester.Texts())
	}
	close(retryGate)
	h.applyUntil("收到思考和正文", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Messages[1].Thinking != "" && v.Messages[1].Text != ""
	})
	close(finishGate)
	h.applyUntil("首轮结束", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Cancel == nil && v.Messages[1].Done
	})
	h.settle()

	if !h.tester.HasText("思考了一会儿") || !h.tester.HasText("已暂停") {
		t.Fatalf("结束后应展示折叠思考流水行与已暂停注脚，画面上是 %q", h.tester.Texts())
	}
	if _, ok := h.tester.Find("继续"); !ok {
		t.Fatalf("结束后应展示继续图标按钮，画面上是 %q", h.tester.Texts())
	}
	// 上下文用量圆环应出现，点开能看详细统计。
	if err := h.tester.Click("上下文用量"); err != nil {
		t.Fatalf("应出现上下文用量圆环：%v", err)
	}
	h.settle()
	if !h.tester.HasText("上下文窗口") || !h.tester.HasText("55.0k / 400.0k") {
		t.Fatalf("上下文用量弹层内容异常，画面上是 %q", h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()

	// 点击「继续」应直接续写且不新增用户气泡。
	if err := h.tester.Click("继续"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("续写结束", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Cancel == nil && len(v.Messages) == 3 && v.Messages[2].Text == "续写完成"
	})
	if h.app.CurrentView().Messages[2].Mine {
		t.Fatal("继续不应追加用户气泡")
	}
}

func TestEditRevertForkAndQuote(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "操作会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "原始问题"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "原始回答内容"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载消息", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	// 引用回复到输入框（多引用签 + 点击预览弹层）。
	h.app.sessions.QuoteMessage(h.app.Views[s.ID].Messages[1])
	h.settle()
	if len(h.app.Composer.Quotes) != 1 || !strings.Contains(h.app.Composer.Quotes[0].Text, "原始回答内容") || !h.tester.HasText("原始回答内容") {
		t.Fatalf("引用芯片未生效：quotes=%+v", h.app.Composer.Quotes)
	}

	// 从回复分叉会话。
	sessionops.ForkAtMessageFor(&h.app.App, "", h.app.Views[s.ID].Messages[1], h.app.sessions.OpenSession, h.app.sessions.ReloadSessions)
	h.applyUntil("分叉完成", func() bool { return h.app.CurrentID != s.ID && h.app.CurrentID != "" })
	forkedID := h.app.CurrentID
	if got := h.app.sessions.SessionTitleByID(forkedID); !strings.HasSuffix(got, "（分叉）") {
		t.Fatalf("分叉会话标题异常：%q", got)
	}

	// 回到原会话并测试撤回确认框。
	h.app.sessions.OpenSession(s.ID)
	h.settle()
	sessionops.OpenRevertConfirmFor(&h.app.App, "", h.app.Views[s.ID].Messages[0])
	h.settle()
	if !h.tester.HasText("撤销这轮对话？") {
		t.Fatalf("应弹出撤销确认框，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("撤回落盘", func() bool {
		msgs, _ := h.store.Messages(context.Background(), s.ID)
		return len(msgs) == 0
	})
	h.settle()
	if h.app.Composer.Input != "原始问题" {
		t.Fatalf("撤回后原文应放回输入框，实际 %q", h.app.Composer.Input)
	}
}

func TestQueueAutoDrainAndSendNow(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	ch1 := make(chan string, 2)
	ch2 := make(chan string, 2)
	ch3 := make(chan string, 2)
	calls := 0
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model {
		calls++
		switch calls {
		case 1:
			return &scriptedModel{next: ch1}
		case 2:
			return &scriptedModel{next: ch2}
		default:
			return &scriptedModel{next: ch3}
		}
	}

	h.sendByEnter("第一条")
	h.applyUntil("首会话建立", func() bool { return h.app.CurrentID != "" })
	sid := h.app.CurrentID

	// 运行期间再发两条 -> 依次进入队列。
	h.app.turns.SendMessage("排队一", nil, "")
	h.app.turns.SendMessage("排队二", nil, "")
	h.settle()
	if len(h.app.Views[sid].Queue) != 2 || !h.tester.HasText("排队一") || !h.tester.HasText("排队二") {
		t.Fatalf("运行期间发送应加入排队条：queue=%+v texts=%q", h.app.Views[sid].Queue, h.tester.Texts())
	}

	// 对「排队二」点「现在就发」：打断第一条并直接发出排队二。
	q2ID := h.app.Views[sid].Queue[1].ID
	h.app.turns.SendQueueItemNow(h.app.Views[sid], q2ID)
	h.applyUntil("切换执行排队二", func() bool {
		return len(h.app.Views[sid].Messages) >= 4 && h.app.Views[sid].Messages[2].Text == "排队二"
	})
	ch2 <- "答二"
	close(ch2)

	// 排队二正常完成后自动接着发出剩余的「排队一」。
	h.applyUntil("自动发出排队一", func() bool {
		return len(h.app.Views[sid].Messages) >= 6 && h.app.Views[sid].Messages[4].Text == "排队一"
	})
	ch3 <- "答一"
	close(ch3)
	h.applyUntil("全部队列跑完", func() bool {
		return h.app.Views[sid].Cancel == nil && len(h.app.Views[sid].Queue) == 0
	})
}

func TestAttachmentsPerSessionDraftAndInputHistory(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "草稿会话一", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "历史问一"}}, Timestamp: now - 3000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "答一"}}, StopReason: llm.StopDone, Timestamp: now - 2000},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "历史问二"}}, Timestamp: now - 1000},
	})
	s2 := seedTestSession(t, h, "草稿会话二", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "二"}}, Timestamp: now - 500},
	})

	// 准备文本文件与剪贴板 PNG 附件。
	txtPath := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(txtPath, []byte("hello attachment"), 0o600); err != nil {
		t.Fatal(err)
	}
	pngBytes := makeTinyPNG(t)
	h.app.Host.ReadClipboardImage = func() []byte { return pngBytes }

	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载 s1", func() bool { return h.app.Views[s1.ID] != nil && !h.app.Views[s1.ID].Loading })
	h.app.sessions.AttachFilePaths([]string{txtPath})
	if !h.app.sessions.TryPasteClipboardImage() {
		t.Fatal("应成功粘贴剪贴板图片")
	}
	h.app.Composer.Input = "未发草稿"
	h.app.Signals.Notify(kit.DomainComposer)
	h.settle()
	if len(h.app.Composer.Attachments) != 2 {
		t.Fatalf("应挂上 2 个附件，实际 %d", len(h.app.Composer.Attachments))
	}

	// 切换到 s2 再切回 s1：未发草稿和附件不丢。
	h.app.sessions.OpenSession(s2.ID)
	h.tester.Frame()
	if h.app.Composer.Input != "" || len(h.app.Composer.Attachments) != 0 {
		t.Fatalf("切到 s2 后输入框应为空：input=%q atts=%d", h.app.Composer.Input, len(h.app.Composer.Attachments))
	}
	h.app.sessions.OpenSession(s1.ID)
	h.tester.Frame()
	if h.app.Composer.Input != "未发草稿" || len(h.app.Composer.Attachments) != 2 {
		t.Fatalf("切回 s1 应恢复草稿与附件：input=%q atts=%d", h.app.Composer.Input, len(h.app.Composer.Attachments))
	}

	// 验证 composeOutgoingPayload 正确组装引文、文本附件和图片。
	outText, outImgs := deskmedia.ComposeOutgoingPayload(h.app.Composer.Input, "引文", h.app.Composer.Attachments)
	if !strings.Contains(outText, "> 引文") || !strings.Contains(outText, "hello attachment") || len(outImgs) != 1 {
		t.Fatalf("composeOutgoingPayload 异常：text=%q imgs=%+v", outText, outImgs)
	}

	// 清空草稿和附件，测试 ↑/↓ 翻阅输入历史。
	h.app.Composer.Input = ""
	h.app.Composer.Attachments = nil
	h.app.Composer.PendingFocus = true
	h.app.Signals.Notify(kit.DomainComposer)
	h.settle()
	h.tester.Key(0, ui.KeyUp)
	h.tester.Frame()
	if h.app.Composer.Input != "历史问二" {
		t.Fatalf("按 ↑ 应翻出最近一条提问，实际 %q", h.app.Composer.Input)
	}
	h.tester.Key(0, ui.KeyUp)
	h.tester.Frame()
	if h.app.Composer.Input != "历史问一" {
		t.Fatalf("再按 ↑ 应翻出更早提问，实际 %q", h.app.Composer.Input)
	}
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if h.app.Composer.Input != "" || h.app.Composer.InputHistoryCursor != -1 {
		t.Fatalf("按 Esc 应退出历史浏览并清空，实际 input=%q cursor=%d", h.app.Composer.Input, h.app.Composer.InputHistoryCursor)
	}
}

func TestCmdKNotificationsSettingsAndDeepLink(t *testing.T) {
	if sid, ok := deskbridge.ParseDeepLinkSessionID("plume://open-session?id=abc-123"); !ok || sid != "abc-123" {
		t.Fatalf("深链解析失败：sid=%q ok=%v", sid, ok)
	}
	if _, ok := deskbridge.ParseDeepLinkSessionID("https://example.com/open-session?id=1"); ok {
		t.Fatal("非法 scheme 不应通过深链解析")
	}

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "命令面板目标会话", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "1"}}, Timestamp: now - 2000}})
	sArch1 := seedTestSession(t, h, "旧归档阿尔法", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "a"}}, Timestamp: now - 4000}})
	sArch2 := seedTestSession(t, h, "旧归档贝塔", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "b"}}, Timestamp: now - 3000}})
	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, sArch1.ID, true)
	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, sArch2.ID, true)
	sidebarsess.SetSessionActivity(&h.app.App, s1.ID, state.ActivityDone)
	h.settle()

	// Cmd+K 打开命令面板并按关键字跳转到目标会话。
	h.tester.Key(ui.Cmd, ui.KeyK)
	h.settle()
	if !h.app.MainWindow().CmdK.Open {
		t.Fatal("按 Cmd+K 应打开命令面板")
	}
	h.app.MainWindow().CmdK.Query = "命令面板目标"
	h.app.Signals.Notify(kit.DomainOverlays)
	h.tester.Frame()
	if err := h.tester.Click("命令面板目标会话"); err != nil {
		t.Fatalf("命令面板应筛出目标会话：%v", err)
	}
	h.settle()
	if h.app.CurrentID != s1.ID || h.app.MainWindow().CmdK.Open {
		t.Fatalf("点击命令面板项应切换会话并关闭面板：current=%q open=%v", h.app.CurrentID, h.app.MainWindow().CmdK.Open)
	}

	// 通知菜单浮层逻辑保留：直接开启通知浮层仍能展示待查看失败会话并点击跳转。
	h.app.sessions.OpenSession("")
	sidebarsess.SetSessionActivity(&h.app.App, s1.ID, state.ActivityFailed)
	h.app.MainWindow().NotifyOpen = true
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("执行失败") {
		t.Fatalf("通知菜单应显示失败会话，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("命令面板目标会话 · 执行失败"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.app.CurrentID != s1.ID || h.app.SessionActivity(s1.ID) != state.ActivityNone {
		t.Fatalf("点击通知应跳转并清除状态：cur=%q act=%q", h.app.CurrentID, h.app.SessionActivity(s1.ID))
	}

	// 设置 › 常规 & 存储 & 已归档搜索和清空。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("智能标题总结") || !h.tester.HasText("请求重试") || !h.tester.HasText("运行时防止休眠") {
		t.Fatalf("常规设置页缺少关键项，画面上是 %q", h.tester.Texts())
	}

	h.app.Settings.SettingsSection = state.SecStorage
	h.app.Signals.Notify(kit.DomainSettings)
	setstorage.RefreshStorageInfo(&h.app.App)
	h.applyUntil("加载存储统计", func() bool { return h.app.Settings.StorageLoaded })
	h.settle()
	if !h.tester.HasText("导出全部 (SQLite)") || h.app.Settings.StorageStats.SessionCount < 3 {
		t.Fatalf("存储设置页异常：stats=%+v", h.app.Settings.StorageStats)
	}

	// 已归档页面：筛选 + 清空全部确认。
	h.app.Settings.SettingsSection = state.SecArchived
	h.app.Settings.ArchivedQuery = "阿尔法"
	h.app.Signals.Notify(kit.DomainSettings)
	h.settle()
	if !h.tester.HasText("旧归档阿尔法") || h.tester.HasText("旧归档贝塔") {
		t.Fatalf("已归档搜索筛选异常，画面上是 %q", h.tester.Texts())
	}
	h.app.Settings.ArchivedQuery = ""
	h.app.Signals.Notify(kit.DomainSettings)
	h.settle()
	if err := h.tester.Click("清空全部"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tester.Click("永久清空"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("清空已归档完成", func() bool {
		for _, s := range h.app.Sessions {
			if s.Archived {
				return false
			}
		}
		return true
	})

	// 单会话导出 Markdown 走注入 saveFileDialog 并弹成功 Toast。
	exportMD := filepath.Join(t.TempDir(), "out.md")
	h.app.Host.SaveFileDialog = func(_ mygo.SaveDialogOptions) (string, error) { return exportMD, nil }
	h.app.sessions.ExportSessionMarkdown(s1.ID)
	// 后台原子写文件与 UI 收到完成通知是两个独立步骤，不能用文件出现代替通知已送达。
	h.applyUntil("导出文件并显示成功通知", func() bool {
		h.tester.Frame()
		info, err := os.Stat(exportMD)
		return err == nil && info.Size() > 0 && h.tester.HasText("已导出为 Markdown")
	})
	h.tester.Frame()
	if !h.tester.HasText("已导出为 Markdown") {
		t.Fatalf("导出后应通过 MyGo Toast 提示，画面上是 %q", h.tester.Texts())
	}
}
