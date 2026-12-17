// render_cache_regression_test.go 覆盖本轮深度审查 P1-1/2/3/5/10/12/13 与 P2-8/9 的渲染缓存与 UI 回归测试。
package shell

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	chatcomposer "plume/internal/app/chat/composer"
	chatmd "plume/internal/app/chat/markdown"
	"plume/internal/app/shell/appearancehost"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/molecules/overlay"
)

func encodeSolidPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// P1-1：同帧两条消息共享 mdOptionBinding，点击第一条消息的块级图片必须拿到第一条消息的 msgID（及其图片集）。
func TestMarkdownBlockImageClickUsesOwnMsgID(t *testing.T) {
	h := newHarness(t)
	cwd := t.TempDir()
	for _, name := range []string{"m1a.png", "m1b.png", "m2.png"} {
		if err := os.WriteFile(filepath.Join(cwd, name), encodeSolidPNG(t, 36, 36), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := seedTestSession(t, h, "块级图片跨消息回归", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "看图"}}, Timestamp: time.Now().UnixMilli() - 3000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "![首条图甲](m1a.png)\n\n![首条图乙](m1b.png)"}}, Timestamp: time.Now().UnixMilli() - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "![次条图丙](m2.png)"}}, Timestamp: time.Now().UnixMilli() - 1000},
	})
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == s.ID {
			h.app.Sessions[i].CWD = cwd
		}
	}
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载图片测试会话", func() bool { return !h.app.CurrentView().Loading })

	// 等待异步图片解码完成并使按钮渲染就绪。
	if !waitCondition(3*time.Second, 15*time.Millisecond, func() bool {
		h.tester.Frame()
		if _, ok := h.tester.Find("首条图甲"); ok {
			if err := h.tester.Click("首条图甲"); err == nil && h.app.MainWindow().Lightbox.Active != nil {
				return true
			}
		}
		return false
	}) {
		t.Fatal("点击第一条消息的块级图片后未打开灯箱")
	}
	// 第一条消息有 2 张图（m1a.png、m1b.png）；若误串读第二条消息的 msgID，则只会收集 1 张（或 m2.png）。
	if len(h.app.MainWindow().Lightbox.Active.Images) != 2 {
		t.Fatalf("点击第一条消息块级图片应收集第一条消息的 2 张图，而非串读后续消息：got=%+v", h.app.MainWindow().Lightbox.Active.Images)
	}
	if filepath.Base(h.app.MainWindow().Lightbox.Active.Images[0].Path) != "m1a.png" || filepath.Base(h.app.MainWindow().Lightbox.Active.Images[1].Path) != "m1b.png" {
		t.Fatalf("灯箱图片归属错误：got=%+v", h.app.MainWindow().Lightbox.Active.Images)
	}
}

// P1-2 & P2-8：自动补全扫描完成后即使条数相同也必须刷新缓存，切无工作区会话必须递增版本并停掉加载态。
func TestAutocompleteCacheInvalidatesOnSameLengthAndEmptyWorkspace(t *testing.T) {
	h := newHarness(t)
	dirA := t.TempDir()
	dirB := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "alpha.go"), []byte("package a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "beta.go"), []byte("package b"), 0o644); err != nil {
		t.Fatal(err)
	}

	sA := seedTestSession(t, h, "会话A", nil)
	sB := seedTestSession(t, h, "会话B", nil)
	sEmpty := seedTestSession(t, h, "无目录会话", nil)
	for i := range h.app.Sessions {
		switch h.app.Sessions[i].ID {
		case sA.ID:
			h.app.Sessions[i].CWD = dirA
		case sB.ID:
			h.app.Sessions[i].CWD = dirB
		case sEmpty.ID:
			h.app.Sessions[i].CWD = ""
		}
	}

	h.app.sessions.OpenSession(sA.ID)
	chatcomposer.EnsureWorkspaceFilesLoaded(&h.app.App, &h.app.chat.composer)
	h.applyUntil("目录A扫描完成", func() bool { return !h.app.Composer.Ac.FileCacheLoading && len(h.app.Composer.Ac.Files) == 1 })
	h.app.Composer.Ac.CachedItemsValid = true
	genAfterA := h.app.Composer.Ac.FileCacheGen

	// 切换到目录 B（文件数同样为 1），触发扫描并在完成前把 cachedItemsValid 标为 true 模拟热缓存。
	h.app.sessions.OpenSession(sB.ID)
	chatcomposer.EnsureWorkspaceFilesLoaded(&h.app.App, &h.app.chat.composer)
	h.app.Composer.Ac.CachedItemsValid = true
	h.applyUntil("目录B扫描完成", func() bool {
		return !h.app.Composer.Ac.FileCacheLoading && len(h.app.Composer.Ac.Files) == 1 && h.app.Composer.Ac.Files[0].Rel == "beta.go"
	})
	if h.app.Composer.Ac.CachedItemsValid {
		t.Fatal("扫描完成回写新文件列表后必须使 cachedItemsValid 失效，即使条目数相等")
	}
	if h.app.Composer.Ac.FileCacheGen <= genAfterA+1 {
		t.Fatalf("扫描启动与完成两阶段均应递增 fileCacheGen：before=%d after=%d", genAfterA, h.app.Composer.Ac.FileCacheGen)
	}

	// 切到无工作区会话时，即使有在途扫描也必须递增版本、清 loading 与清缓存。
	h.app.Composer.Ac.FileCacheLoading = true
	h.app.Composer.Ac.CachedItemsValid = true
	genBeforeEmpty := h.app.Composer.Ac.FileCacheGen
	h.app.sessions.OpenSession(sEmpty.ID)
	chatcomposer.EnsureWorkspaceFilesLoaded(&h.app.App, &h.app.chat.composer)
	if h.app.Composer.Ac.FileCacheLoading || h.app.Composer.Ac.CachedItemsValid || h.app.Composer.Ac.FileCacheGen == genBeforeEmpty || len(h.app.Composer.Ac.Files) != 0 {
		t.Fatalf("切无工作区会话应递增 fileCacheGen 并清空 loading/files/cachedItemsValid：loading=%v valid=%v gen=%d->%d files=%d",
			h.app.Composer.Ac.FileCacheLoading, h.app.Composer.Ac.CachedItemsValid, genBeforeEmpty, h.app.Composer.Ac.FileCacheGen, len(h.app.Composer.Ac.Files))
	}
}

// P1-3：最小合法三栏窗口（760px 同时开侧栏与面板）触发 Level 3 退让且发送按钮严格留在卡片内不溢出。
func TestComposerToolbarMinThreeColumn760pxNoOverflow(t *testing.T) {
	tight := chatcomposer.ComposerFitMetrics{
		InnerW:              214,
		PermFullW:           112,
		PermIconW:           28,
		HasMeter:            true,
		HasModel:            true,
		ModelNameW:          180,
		ModelChromeW:        chatcomposer.ComposerModelChromeWidth,
		ModelCompactChromeW: chatcomposer.ComposerModelCompactChromeWidth,
		ThinkingW:           78,
		ThinkingIconW:       chatcomposer.ComposerBarButtonSize,
	}
	if got := chatcomposer.ComposerFitSettle(tight); got != chatcomposer.ComposerFitNoThinkLabel {
		t.Fatalf("极窄三栏应退让到 Level 3（composerFitNoThinkLabel），实际 %d", got)
	}

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.PermissionMode = string(agent.PermissionFull)
	h.app.Models = []state.ComposerModel{{
		Id:               "deepseek/deepseek-reasoner-extremely-long",
		Name:             "deepseek-reasoner-extremely-long-v3",
		Provider:         "DeepSeek",
		ModelID:          "deepseek-reasoner-extremely-long",
		Window:           "128K",
		ContextTokens:    128000,
		SupportsThinking: true,
	}}
	h.app.ModelIdx = 0
	h.app.Prefs.ThinkingEffort = string(llm.ThinkingHigh)
	h.app.SidebarOpen = true
	h.setPanelOpen(true)
	h.app.Prefs.PanelWidth = 260
	// 使用已建会话并设为 760×450（工作区净高 < 单屏上下排 414px 门限），验证 760px 最小三栏横排下推理强度钮退让为 28×28 纯图标且发送不溢出。
	h.app.Views["s-narrow-3col"] = &state.SessionView{
		Id:       "s-narrow-3col",
		Messages: []*state.ChatMessage{{Id: 1, Seq: 0, Mine: true, Text: "hi", Done: true}},
	}
	h.app.CurrentID = "s-narrow-3col"
	h.app.Signals.Notify()
	h.tester.Resize(760, 450)
	h.settle()

	inputRect, ok := h.tester.Find("消息")
	if !ok || inputRect.W <= 0 {
		t.Fatalf("未找到输入框文本域，画面上是 %q", h.tester.Texts())
	}
	sendRect, ok := h.tester.Find("发送")
	if !ok || sendRect.W <= 0 {
		t.Fatalf("未找到发送按钮，画面上是 %q", h.tester.Texts())
	}
	cardRight := inputRect.X + inputRect.W + 1
	sendRight := sendRect.X + sendRect.W
	if sendRight > cardRight-6 {
		t.Fatalf("760px 最小三栏下发送按钮不应溢出卡片：sendRight=%.1f cardRight=%.1f", sendRight, cardRight)
	}
	thinkRect, ok := h.tester.Find("推理强度：高")
	if !ok || thinkRect.W > 32 {
		t.Fatalf("极窄三栏下推理强度钮应收起为 28×28 纯图标按钮，实际 ok=%v rect=%+v", ok, thinkRect)
	}
}

// P1-5：表格测量缓存必须感知 codeSize、imageRev 与 cwd 变更并重测列宽。
func TestMarkdownTableMeasureCacheInvalidatesOnCodeSizeImageRevAndCWD(t *testing.T) {
	h := newHarness(t)
	src := "| 列名 | 值 |\n| --- | --- |\n| `inline_code_sample` | 123 |\n"

	codeSizeSig := ui.NewSignal(float32(12))
	cwdSig := ui.NewSignal("/tmp/a")
	imageRevSig := ui.NewSignal(uint64(1))
	var cache *chatmd.TableMeasureCache
	var widths []float32
	var seenCWD string
	var seenImgRev uint64
	tester := ui.NewTester(func() {
		ui.Dynamic(func() {
			codeSize := codeSizeSig.Get()
			cwd := cwdSig.Get()
			imageRev := imageRevSig.Get()
			p := appearancehost.ResolvedThemePalette(&h.app.App, &h.app.appearanceHost)
			th := chatmd.ReplyMarkdownTheme(&h.app.App, p)
			th.CodeSize = codeSize
			var opts markdown.Options
			opts.Theme = func() *markdown.Theme { return th }
			opts.BlockKinds = markdown.BlockKindMask(parser.Table)
			opts.Block = func(d *parser.Document, idx int) bool {
				if d.Block(idx).Kind != parser.Table {
					return false
				}
				ui.Box().Key("tbl-wrap").Style(s.Width(s.Fill))
				cache = chatmd.MeasureMarkdownTable(&h.app.App, &h.app.chat.markdown, cache, d, idx, th, 8, 18, cwd, imageRev)
				widths = append([]float32(nil), cache.ColWidths...)
				seenCWD = cache.Cwd
				seenImgRev = cache.ImageRev
				return true
			}
			markdown.View(src, &opts).Key("tbl-view")
		})
	}, 600, 400)

	tester.Frame()
	if len(widths) != 2 {
		t.Fatalf("预期 2 列宽，实际 %v", widths)
	}
	wSmall := widths[0]

	// 放大代码字号后必须触发重测使首列变宽。
	codeSizeSig.Set(24)
	tester.Frame()
	if widths[0] <= wSmall {
		t.Fatalf("放大 th.CodeSize 后表格首列应重新测量变宽：before=%.1f after=%.1f", wSmall, widths[0])
	}

	// 变更 cwd 与 imageRev 必须更新缓存元数据。
	cwdSig.Set("/tmp/b")
	imageRevSig.Set(9)
	tester.Frame()
	if seenCWD != "/tmp/b" || seenImgRev != 9 {
		t.Fatalf("表格测量缓存未更新 cwd/imageRev：cwd=%q rev=%d", seenCWD, seenImgRev)
	}
}

// P1-10：坐标锚定 overlay.Popover 与设置模型浮层按 Escape 必须正常关闭。
func TestPopoverEscapeClosesContextMenuAndSettingsPopovers(t *testing.T) {
	closed := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		ui.Show(func() bool { return !closed.Get() }, func() {
			overlay.Popover(overlay.PopoverSpec{
				Key:       "esc-test-ctx",
				FromPoint: true,
				Point:     ui.Point{X: 80, Y: 80},
				Role:      ui.RoleMenu,
				Label:     func() string { return "上下文测试菜单" },
				OnClose:   func() { closed.Set(true) },
				Body: func(ui.Element) {
					ui.Text("菜单项一")
				},
			})
		})
	}, 400, 300)
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !closed.Peek() {
		t.Fatal("坐标锚定 overlay.Popover 按 Escape 应关闭，不应因 HandleEscape 反转而失灵")
	}

	h := newHarness(t)
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecModels
	h.app.Settings.SettingsModels.TransferMenuOpen = true
	h.app.Signals.Notify()
	h.tester.Frame()
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if h.app.Settings.SettingsModels.TransferMenuOpen {
		t.Fatal("模型设置更多浮层按 Escape 应关闭")
	}
}

// P1-12：侧栏悬停卡异步加载被取消后 statsLoading 必须被清理，绝不永久卡死。
func TestSidebarHoverCardCancelClearsStatsLoading(t *testing.T) {
	h := newHarness(t)
	s := seedTestSession(t, h, "悬停取消回归", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: time.Now().UnixMilli() - 1000},
	})
	_, _, _, loaded := sidebarsess.EnsureSessionCardStats(&h.app.App, s)
	if loaded {
		t.Fatal("首次调用应触发异步加载而非同步完成")
	}
	// 立即取消正在进行的加载。
	h.app.SessionList.HoverCard.CancelLoad()
	h.applyUntil("取消后 statsLoading 被清除", func() bool {
		_, busy := h.app.SessionList.HoverCard.StatsLoading[s.ID]
		return !busy
	})

	// 再次悬停同一会话应能成功重新加载并拿到 stats。
	sidebarsess.EnsureSessionCardStats(&h.app.App, s)
	h.applyUntil("二次悬停加载完成", func() bool {
		c, ok := h.app.SessionList.HoverCard.StatsCache[s.ID]
		return ok && c.Loaded
	})
}

// P1-13：问题导航条在键盘聚焦（无鼠标悬停）状态下按方向键必须保留 qnavHovered 与预览卡。
func TestQuestionNavKeyboardFocusRetainsHighlightWithoutHover(t *testing.T) {
	h := newHarness(t)
	s := seedTestSession(t, h, "问题导航键盘回归", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第一个问题内容"}}, Timestamp: time.Now().UnixMilli() - 4000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "第一段回复"}}, Timestamp: time.Now().UnixMilli() - 3000},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第二个问题内容"}}, Timestamp: time.Now().UnixMilli() - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "第二段回复"}}, Timestamp: time.Now().UnixMilli() - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载多轮会话", func() bool { return !h.app.CurrentView().Loading })
	h.settle()

	// 先点击第一道刻痕获取焦点，再把鼠标移远（不悬停导轨）：鼠标点击残留焦点不应导致导轨卡死在展开态。
	if err := h.tester.Click("跳转到第 1 个问题：第一个问题内容"); err != nil {
		t.Fatalf("点击第一道刻痕失败：%v，画面上是 %q", err, h.tester.Texts())
	}
	h.tester.MoveTo(ui.Point{X: 700, Y: 300})
	h.tester.Frame()
	view := h.app.CurrentView()
	if view.QnavHovered != -1 || view.QnavEngaged {
		t.Fatalf("鼠标点击刻痕后移开鼠标，导轨应自动收回而非被残焦锁死：hovered=%d engaged=%v", view.QnavHovered, view.QnavEngaged)
	}

	// 在保持焦点时按 Down 方向键应切入键盘模式并稳定保留 qnavHovered 高亮与预览卡。
	h.tester.Key(0, ui.KeyDown)
	h.tester.Frame()
	h.tester.Frame()

	if view.QnavHovered < 0 {
		t.Fatalf("键盘聚焦问题导航条按方向键后，非悬停守卫不应每帧清空 qnavHovered（实际 %d）", view.QnavHovered)
	}
}
