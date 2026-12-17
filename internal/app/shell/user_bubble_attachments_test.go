package shell

import (
	"context"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskmedia "plume/internal/app/desktop/media"
	deskwin "plume/internal/app/desktop/windows"
	setdialog "plume/internal/app/settings/dialog"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

type staticEchoModel struct {
	reply string
}

func (m staticEchoModel) Stream(_ context.Context, _ []llm.Message, onText func(string)) (llm.Message, error) {
	onText(m.reply)
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: m.reply}},
		StopReason: llm.StopDone,
	}, nil
}

func TestUserBubbleFolderAndFilesRenderInlineChipsWithoutPromptLeak(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model {
		return staticEchoModel{reply: "已查看该目录与附件。"}
	}

	workDir := t.TempDir()
	folderPath := filepath.Join(workDir, "文件")
	if err := os.MkdirAll(folderPath, 0o755); err != nil {
		t.Fatal(err)
	}
	codePath := filepath.Join(workDir, "demo.go")
	if err := os.WriteFile(codePath, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(workDir, "pack.zip")
	if err := os.WriteFile(zipPath, []byte{'P', 'K', 0x03, 0x04, 0x00, 0x01}, 0o600); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
	h.settle()

	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦主输入框失败: %v", err)
	}
	h.tester.Frame()

	pngBytes := makeTinyPNG(t)
	h.app.Host.ReadClipboardImage = func() []byte { return pngBytes }
	h.app.sessions.AttachFilePaths([]string{folderPath, codePath, zipPath})
	if !h.app.sessions.TryPasteClipboardImage() {
		t.Fatal("粘贴图片失败")
	}
	typeComposerRunes(h.tester, "看下这个目录")
	h.settle()

	// 提交发送并等待助手完成。
	h.app.turns.SubmitComposer(h.app.Composer.Input, false, func(s string) {
		h.app.Composer.ComposerField.SetMarkdown(s, &h.app.Composer.Input)
	})
	h.applyUntil("等待含附件消息回合完成", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Id != "" && v.Cancel == nil && len(v.Messages) >= 2 && v.Messages[1].Done
	})
	h.settle()

	// 1. 整个界面（含气泡、顶栏与侧栏标题）绝不泄露发给模型的附件提示块；用户气泡正文不出现裸【label】。
	allText := strings.Join(h.tester.Texts(), "\n")
	for _, forbidden := range []string{"[Attached folder:", "[Attached file:", "contents not included", "// 附件："} {
		if strings.Contains(allText, forbidden) {
			t.Fatalf("界面不应泄露 %q，当前画面文本:\n%s", forbidden, allText)
		}
	}
	foundBubblePara := false
	for _, txt := range h.tester.Texts() {
		if strings.Contains(txt, "看下这个目录") && strings.ContainsRune(txt, '\uFFFC') {
			foundBubblePara = true
			if strings.Contains(txt, "【文件】") || strings.Contains(txt, "【demo.go】") || strings.Contains(txt, "【pack.zip】") || strings.Contains(txt, "【图片 1】") {
				t.Fatalf("用户气泡段落不应退化为裸方括号文本: %q", txt)
			}
		}
	}
	if !foundBubblePara {
		t.Fatalf("未找到含内联芯片对象与正文「看下这个目录」的气泡段落，画面=%q", h.tester.Texts())
	}

	// 2. 四枚内联芯片均可按标签定位，且点击工作区文件/图片触发对应预览动作。
	for _, label := range []string{"文件", "demo.go", "pack.zip", "图片 1"} {
		rect, ok := h.tester.Find(label)
		if !ok || rect.W <= 0 || rect.H <= 0 {
			t.Fatalf("气泡内应存在内联附件芯片 %q，画面=%q", label, h.tester.Texts())
		}
	}

	if err := h.tester.Click("demo.go"); err != nil {
		t.Fatalf("左键点击气泡内 demo.go 芯片失败: %v", err)
	}
	h.settle()
	if !h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("左键点击已发气泡内的工作区文件芯片应打开右侧预览面板")
	}
	h.setPanelOpen(false)
	h.notifyAll()
	h.settle()

	if err := h.tester.Click("图片 1"); err != nil {
		t.Fatalf("左键点击气泡内图片芯片失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().Lightbox.Active == nil || h.app.MainWindow().Lightbox.Active.Index != 0 {
		t.Fatalf("左键点击已发气泡内图片芯片应打开灯箱第 0 张，got=%+v", h.app.MainWindow().Lightbox.Active)
	}
	h.app.MainWindow().Lightbox.Active = nil
	h.notifyAll()
	h.settle()

	// 3. 右键已发芯片弹出只读附件菜单：含打开/复制路径，绝不含剪切/移除。
	m := locales.In("zh-Hans")
	folderRect, _ := h.tester.Find("文件")
	h.tester.RightClickAt(ui.Point{X: folderRect.X + folderRect.W/2, Y: folderRect.Y + folderRect.H/2})
	h.tester.Frame()
	menuJoined := strings.Join(h.tester.Menu(), "|")
	if !strings.Contains(menuJoined, m.ChatAttachmentMenuOpen()) || !strings.Contains(menuJoined, m.SettingsModelsCopyPath()) {
		t.Fatalf("已发文件夹芯片右键菜单缺少打开或复制路径: %v", h.tester.Menu())
	}
	if strings.Contains(menuJoined, m.CommonRemove()) || strings.Contains(menuJoined, m.ChatAttachmentMenuCut()) {
		t.Fatalf("已发消息芯片右键菜单不应包含剪切或移除: %v", h.tester.Menu())
	}
	// 点「复制路径」校验剪贴板并关菜单。
	if err := h.tester.ChooseMenuItem(m.SettingsModelsCopyPath()); err != nil {
		t.Fatalf("点击右键菜单复制路径失败: %v", err)
	}
	h.settle()
	if got := h.tester.Clipboard(); filepath.Clean(got) != filepath.Clean(folderPath) {
		t.Fatalf("复制路径应写入文件夹绝对路径，got=%q want=%q", got, folderPath)
	}

	// 4. 点击用户消息底部「复制」按钮，应只复制干净用户正文，不含 [Attached folder: ...] 或 // 附件：。
	if err := h.tester.Click(m.CommonCopy()); err != nil {
		t.Fatalf("点击消息复制按钮失败: %v", err)
	}
	h.settle()
	copied := h.tester.Clipboard()
	if strings.Contains(copied, "[Attached folder:") || strings.Contains(copied, "// 附件：") || !strings.Contains(copied, "【文件】") || !strings.Contains(copied, "看下这个目录") {
		t.Fatalf("气泡复制内容应为干净用户正文，got=%q", copied)
	}

	// 5. 空输入框按 ↑ 翻阅历史，不应把 [Attached folder: ...] 拉回输入框。
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦输入框失败: %v", err)
	}
	h.tester.Frame()
	h.tester.Key(0, ui.KeyUp)
	h.settle()
	if strings.Contains(h.app.Composer.Input, "[Attached folder:") || strings.Contains(h.app.Composer.Input, "// 附件：") || !strings.Contains(h.app.Composer.Input, "看下这个目录") {
		t.Fatalf("输入框历史翻阅不应泄露附件提示块，got=%q", h.app.Composer.Input)
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()

	// 6. 模拟重启从 SQLite 重载并切换到英文界面：持久化的 Label 保证【图片 1】与【文件】仍精确渲染为芯片。
	sid := h.app.CurrentID
	delete(h.app.Views, sid)
	h.app.CurrentID = ""
	h.tester.SetLocale("en")
	h.app.sessions.OpenSession(sid)
	h.applyUntil("从 SQLite 重载会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) >= 2
	})
	h.settle()
	for _, label := range []string{"文件", "demo.go", "pack.zip", "图片 1"} {
		if _, ok := h.tester.Find(label); !ok {
			t.Fatalf("重启并切英文后气泡芯片 %q 丢失，画面=%q", label, h.tester.Texts())
		}
	}
	reloadedText := strings.Join(h.tester.Texts(), "\n")
	if strings.Contains(reloadedText, "[Attached folder:") || strings.Contains(reloadedText, "// 附件：") {
		t.Fatalf("重启重载后界面（含标题栏/侧栏/气泡）不应泄露附件提示块，画面:\n%s", reloadedText)
	}
	foundReloadedBubble := false
	for _, txt := range h.tester.Texts() {
		if strings.Contains(txt, "看下这个目录") && strings.ContainsRune(txt, '\uFFFC') {
			foundReloadedBubble = true
			if strings.Contains(txt, "【图片 1】") || strings.Contains(txt, "【文件】") {
				t.Fatalf("重启并切英文后气泡段落不应退化回裸【label】文本: %q", txt)
			}
		}
	}
	if !foundReloadedBubble {
		t.Fatalf("重启并切英文后未找到含内联芯片对象的用户气泡段落，画面=%q", h.tester.Texts())
	}
	h.tester.SetLocale("zh-Hans")
	h.settle()

	// 7. 划词全选 + Cmd+C 复制：验证 CopyData 将气泡内联芯片 U+FFFC 还原为【label】，不含乱码。
	bubbleRect, ok := h.tester.Find("\uFFFC\uFFFC\uFFFC\uFFFC看下这个目录")
	if !ok {
		t.Fatalf("未找到带内联芯片对象的用户气泡文本节点，画面=%q", h.tester.Texts())
	}
	h.tester.ClickAt(ui.Point{X: bubbleRect.X + bubbleRect.W - 4, Y: bubbleRect.Y + bubbleRect.H/2})
	h.tester.Frame()
	h.tester.Command("selectAll")
	h.tester.Command("copy")
	h.tester.Frame()
	if selCopied := h.tester.Clipboard(); strings.ContainsRune(selCopied, '\uFFFC') || !strings.Contains(selCopied, "【文件】") || !strings.Contains(selCopied, "看下这个目录") {
		t.Fatalf("划词复制应还原【文件】且不含 U+FFFC，got=%q", selCopied)
	}
	// 清掉选区高亮，确保后续像素检查测量的是常态气泡与芯片底色。
	_ = h.tester.Focus("消息")
	h.settle()

	// 8. 明暗双主题真渲染像素校验：用户气泡中的芯片区域具备明显非气泡底色像素（胶囊底+图标+文字）。
	accent := setdialog.AccentPresets[0].Color
	for _, dark := range []bool{false, true} {
		if dark {
			h.app.Prefs.Theme = string(mygo.ThemeDark)
		} else {
			h.app.Prefs.Theme = string(mygo.ThemeLight)
		}
		h.tester.SetDark(dark)
		h.settle()
		rect, ok := h.tester.Find("文件")
		if !ok {
			t.Fatalf("dark=%v 未找到文件芯片", dark)
		}
		pal := kit.PlumePalette(dark, accent, h.app.Prefs.ContrastValueFor(dark))
		snap := h.tester.Image()
		if px := countNonBackgroundPixels(snap, rect, pal.BubbleUserBg); px < 40 {
			t.Fatalf("dark=%v 气泡芯片渲染像素过少: px=%d rect=%+v", dark, px, rect)
		}
	}
}

func TestUserBubbleLargeFileNoFalseFoldLegacyAndPopoutWindow(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model {
		return staticEchoModel{reply: "分析完成。"}
	}
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow {
		return &fakePopoutWindow{opts: opts}
	}

	dir := t.TempDir()
	bigPath := filepath.Join(dir, "big.log")
	bigLine := strings.Repeat("E", 60) + "\n"
	if err := os.WriteFile(bigPath, []byte(strings.Repeat(bigLine, 600)), 0o600); err != nil {
		t.Fatal(err)
	}
	bigAtt, err := deskmedia.LoadFileAttachment(&h.app.App, bigPath)
	if err != nil {
		t.Fatalf("加载大日志失败: %v", err)
	}
	bigAtt.Label = "big.log"

	// 1. 发送 1 行正文 + 36,000 字大文本附件，验证不泄出 // 附件：且不误触发 14 行折叠（「展开全文」）。
	h.app.turns.SendMessage("【big.log】分析一下错误", []state.PendingAttachment{bigAtt}, "")
	h.applyUntil("等待大文件首轮完成", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Id != "" && v.Cancel == nil && len(v.Messages) >= 2 && v.Messages[1].Done
	})
	h.settle()

	if h.tester.HasText("展开全文") {
		t.Fatalf("1 行用户正文带大文本附件不应误触发 14 行折叠，画面=%q", h.tester.Texts())
	}
	if _, ok := h.tester.Find("big.log"); !ok {
		t.Fatalf("大文件附件应渲染为 big.log 内联芯片，画面=%q", h.tester.Texts())
	}
	if strings.Contains(strings.Join(h.tester.Texts(), "\n"), "// 附件：") {
		t.Fatal("气泡中不应泄露 // 附件：围栏正文")
	}

	// 2. 再发一条消息，使第 1 条变为历史消息；点撤回弹出确认弹窗时预览应干净无围栏。
	h.app.turns.SendMessage("第二句追问", nil, "")
	h.applyUntil("等待第二轮完成", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Cancel == nil && len(v.Messages) >= 4 && v.Messages[3].Done
	})
	h.settle()

	firstUser := h.app.CurrentView().Messages[0]
	sessionops.OpenRevertConfirmFor(&h.app.App, "", firstUser)
	h.settle()
	if h.app.MainWindow().Confirms.Revert == nil || strings.Contains(h.app.MainWindow().Confirms.Revert.Preview, "// 附件：") || !strings.Contains(h.app.MainWindow().Confirms.Revert.Preview, "分析一下错误") {
		t.Fatalf("撤回确认摘要不应泄露附件围栏，got=%+v", h.app.MainWindow().Confirms.Revert)
	}
	h.app.MainWindow().Confirms.Revert = nil

	// 3. 打开独立弹出会话窗口，验证弹出窗中用户消息同样渲染为芯片、不泄露附件围栏。
	sid := h.app.CurrentID
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, sid)
	sw := h.app.SessionWindows[sid]
	if sw == nil {
		t.Fatal("独立会话窗口未创建")
	}
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.Frame()
	swJoined := strings.Join(swTester.Texts(), "\n")
	if strings.Contains(swJoined, "// 附件：") || strings.Contains(swJoined, "[Attached ") {
		t.Fatalf("独立弹出窗口不应泄露附件围栏或提示头:\n%s", swJoined)
	}
	foundPopoutBubble := false
	for _, txt := range swTester.Texts() {
		if strings.Contains(txt, "分析一下错误") && strings.ContainsRune(txt, '\uFFFC') {
			foundPopoutBubble = true
			if strings.Contains(txt, "【big.log】") {
				t.Fatalf("独立弹出窗口气泡段落不应退化为裸方括号: %q", txt)
			}
		}
	}
	if !foundPopoutBubble {
		t.Fatalf("独立弹出窗口未渲染含内联芯片的用户气泡段落，画面=%q", swTester.Texts())
	}
	if _, ok := swTester.Find("big.log"); !ok {
		t.Fatalf("独立弹出窗口应渲染 big.log 内联芯片，画面=%q", swTester.Texts())
	}

	// 4. 老会话缺失 DisplayText（如旧版本已落盘记录）加载后同样剥离 [Attached folder: ...] 并渲染芯片。
	legacyFolder := filepath.Join(dir, "legacy-dir")
	_ = os.MkdirAll(legacyFolder, 0o755)
	legacyRaw, _ := deskmedia.ComposeOutgoingPayloadWithQuotes("【legacy-dir】看看老消息", nil, []state.PendingAttachment{
		{Name: "legacy-dir", IsFolder: true, SourcePath: legacyFolder},
	})
	legacySess := seedTestSession(t, h, "老会话兼容", []llm.Message{
		{
			Role:        llm.RoleUser,
			Content:     []llm.Content{{Type: "text", Text: legacyRaw}},
			Attachments: []llm.FileAttachment{{Name: "legacy-dir", Path: legacyFolder, Kind: "folder"}},
			Timestamp:   time.Now().UnixMilli() - 2000,
		},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "好的。"}},
			StopReason: llm.StopDone,
			Timestamp:  time.Now().UnixMilli() - 1000,
		},
	})
	h.app.sessions.OpenSession(legacySess.ID)
	h.applyUntil("加载老会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Id == legacySess.ID && !v.Loading && len(v.Messages) == 2
	})
	h.settle()
	legacyJoined := strings.Join(h.tester.Texts(), "\n")
	if strings.Contains(legacyJoined, "[Attached folder:") || strings.Contains(legacyJoined, "【legacy-dir】") {
		t.Fatalf("老会话无 DisplayText 时仍应剥离提示头并渲染芯片:\n%s", legacyJoined)
	}
	if _, ok := h.tester.Find("legacy-dir"); !ok {
		t.Fatalf("老会话应渲染 legacy-dir 芯片，画面=%q", h.tester.Texts())
	}

	// 5. 步骤边界插话（Steered）落盘必须保留 DisplayText，重载后同样渲染为芯片不泄露附件头。
	steerFolder := filepath.Join(dir, "steer-dir")
	_ = os.MkdirAll(steerFolder, 0o755)
	steerRaw, _ := deskmedia.ComposeOutgoingPayloadWithQuotes("【steer-dir】插话检查", nil, []state.PendingAttachment{
		{Name: "steer-dir", IsFolder: true, SourcePath: steerFolder},
	})
	steerItem := sessionops.NewQueueItem(steerRaw, nil, llm.FileAttachment{Name: "steer-dir", Label: "steer-dir", Path: steerFolder, Kind: "folder"})
	steerItem.Steered = true
	if steerItem.DisplayText != "【steer-dir】插话检查" {
		t.Fatalf("Steered 排队项应保留干净 DisplayText，got=%q", steerItem.DisplayText)
	}
	steerSess, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Append(context.Background(), steerSess.ID, llm.Message{
		Role:        llm.RoleUser,
		Content:     []llm.Content{{Type: "text", Text: steerItem.Text}},
		DisplayText: steerItem.DisplayText,
		Attachments: steerItem.FileRefs,
		Steered:     true,
		Timestamp:   time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	gotSteerSummary, err := h.store.Get(context.Background(), steerSess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotSteerSummary.Title, "[Attached folder:") || !strings.Contains(gotSteerSummary.Title, "插话检查") {
		t.Fatalf("首条带文件夹附件消息的会话默认标题不应泄露附件提示块，got=%q", gotSteerSummary.Title)
	}
	_ = session.Summary(gotSteerSummary)
}
