// chat_markdown_composer_regression_test.go 覆盖 P1-08 正文字号 +1、动态宽档、文件签 5 项、切会话不抢焦点与附件芯片点击回归。
package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	chatfilelink "plume/internal/app/chat/filelink"
	chatmd "plume/internal/app/chat/markdown"
	deskmedia "plume/internal/app/desktop/media"
	setdialog "plume/internal/app/settings/dialog"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/ui/tokens/markdownstyle"
)

func TestBodyMarkdownFontSizeIsInterfacePlusOneAndWideChatScalesWithWindow(t *testing.T) {
	h := newHarness(t)
	p := kit.PlumePalette(false, setdialog.AccentPresets[0].Color, 0.6)

	// 默认界面字号 14 -> 正文阅读字号 14，行高与间距遵循默认「通透」阅读排版预设。
	defProf := markdownstyle.DefaultProfile()
	th := chatmd.ReplyMarkdownTheme(&h.app.App, p)
	if th.FontSize != 14 || th.LineHeight != defProf.LineHeight || th.LetterSpacing != 0 || th.StrongWeight != 600 {
		t.Fatalf("默认正文主题参数不符：size=%v lh=%v ls=%v weight=%v wantLH=%v",
			th.FontSize, th.LineHeight, th.LetterSpacing, th.StrongWeight, defProf.LineHeight)
	}
	if th.BlockSpacing != defProf.BlockSpacing || th.ItemSpacing != defProf.ItemSpacing || th.ListIndent != defProf.ListIndent {
		t.Fatalf("正文段距、列表项间距与缩进不符：%v %v %v", th.BlockSpacing, th.ItemSpacing, th.ListIndent)
	}
	bth := chatmd.BubbleMarkdownTheme(&h.app.App, p)
	if bth.FontSize != 14 {
		t.Fatalf("用户气泡字号应保持界面字号 14，got=%v", bth.FontSize)
	}
	if th.CodeBackground != p.Ink.Alpha(0.04) || bth.CodeBackground != th.CodeBackground || bth.InlineCodeMargin != defProf.InlineMargin {
		t.Fatalf("助手回复与用户气泡的行内代码样式应统一遵循阅读排版：%v %v", th.CodeBackground, bth.CodeBackground)
	}

	h.app.Prefs.FontSize = 16
	th16 := chatmd.ReplyMarkdownTheme(&h.app.App, p)
	if th16.FontSize != 16 || th16.CodeSize != th.CodeSize || th16.BlockSpacing != th.BlockSpacing {
		t.Fatalf("正文调至 16 时行内代码和段距应同比缩放：%v %v %v", th16.FontSize, th16.CodeSize, th16.BlockSpacing)
	}
	h.app.Prefs.CodeFontSize = 13
	custom := chatmd.ReplyMarkdownTheme(&h.app.App, p)
	if custom.Em(custom.CodeSize) != 13 {
		t.Fatalf("显式选择代码字号 13 应覆盖随正文缩放的默认值，实际 %v", custom.Em(custom.CodeSize))
	}

	// 宽档固定为 1120px（与 95f1c993 基线一致），且侧栏开合不改目标列宽。
	h.app.Prefs.WideChat = false
	h.app.MainWindow().LastWinW = 1600
	if got := h.app.ChatMaxWidth(); got != kit.ContentMaxWidth {
		t.Fatalf("标准档应固定 864，got=%v", got)
	}
	h.app.Prefs.WideChat = true
	if got := h.app.ChatMaxWidth(); got != kit.ContentWideMaxWidth {
		t.Fatalf("宽档应固定 1120，got=%v", got)
	}
	h.app.MainWindow().LastWinW = 1320
	wOpen := h.app.ChatMaxWidth()
	h.app.SidebarOpen = !h.app.SidebarOpen
	wToggled := h.app.ChatMaxWidth()
	if wOpen != wToggled {
		t.Fatalf("切换侧栏开合不应改变对话目标宽档：%v vs %v", wOpen, wToggled)
	}
}

func TestFileChipAbsolutePathGitFuzzyCandidatesAndStreamingQuietWindow(t *testing.T) {
	h := newHarness(t)

	// 1. 工作区外本机普通绝对路径可识别为文件签；敏感路径与设备路径拒绝。
	outsideDir := t.TempDir()
	outsideNote := filepath.Join(outsideDir, "notes.md")
	outsideEnv := filepath.Join(outsideDir, ".env")
	if err := os.WriteFile(outsideNote, []byte("# hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideEnv, []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := chatfilelink.ParseWorkspaceFileRef(&h.app.App, &h.app.chat.filelink, "", outsideNote+":3")
	if !ref.Ok || !ref.External || ref.Line != 3 {
		t.Fatalf("应识别本机普通绝对路径文件签，got=%+v", ref)
	}
	if bad := chatfilelink.ParseWorkspaceFileRef(&h.app.App, &h.app.chat.filelink, "", outsideEnv); bad.Ok {
		t.Fatal("本机绝对路径 .env 敏感文件必须被拒绝")
	}
	if bad := chatfilelink.ParseWorkspaceFileRef(&h.app.App, &h.app.chat.filelink, "", "/dev/null"); bad.Ok {
		t.Fatal("系统设备路径 /dev/null 必须被拒绝")
	}

	// 2. 初始化真实 git 仓库，验证 git ls-files 模糊查找与多同名候选编码/选单。
	repo := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
	}
	runGit("init", "-q")
	for _, rel := range []string{"a/dup.go", "b/dup.go", "pkg/sub/unique_target.go"} {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("package p\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", ".")

	tracked, err := gitutil.ListTrackedFiles(context.Background(), repo)
	if err != nil || len(tracked) != 3 {
		t.Fatalf("ListTrackedFiles 应返回 3 个受追踪文件，got=%v err=%v", tracked, err)
	}
	entry := h.app.WorkspaceCacheEntryFor(repo)
	entry.GitFiles = tracked
	entry.GitFilesLoaded = true

	// 唯一模糊命中
	uRef := chatfilelink.ParseWorkspaceFileRefFor(&h.app.App, &h.app.chat.filelink, repo, "unique_target.go:7", true)
	if !uRef.Ok || filepath.Base(uRef.AbsPath) != "unique_target.go" || uRef.Line != 7 || len(uRef.Candidates) > 1 {
		t.Fatalf("唯一模糊匹配应直接解析目标文件与行号，got=%+v", uRef)
	}
	// 流式未停稳禁用模糊查找时返回未命中
	if blocked := chatfilelink.ParseWorkspaceFileRefFor(&h.app.App, &h.app.chat.filelink, repo, "unique_target.go:7", false); blocked.Ok {
		t.Fatal("allowFuzzy=false 时不应触发模糊匹配")
	}
	// 多同名候选 -> 编解码与点击弹出候选选单
	dRef := chatfilelink.ParseWorkspaceFileRefFor(&h.app.App, &h.app.chat.filelink, repo, "dup.go:12", true)
	if !dRef.Ok || len(dRef.Candidates) != 2 {
		t.Fatalf("同名文件应返回 2 个候选，got=%+v", dRef)
	}
	dest := chatfilelink.EncodeCandidatesLinkDest(repo, dRef.RelPath, dRef.Line, dRef.Candidates)
	raw, line, cands, ok := chatfilelink.DecodeCandidatesLinkDest(dest)
	if !ok || raw != "dup.go" || line != 12 || len(cands) != 2 {
		t.Fatalf("候选链接编解码不符：ok=%v raw=%q line=%d cands=%v", ok, raw, line, cands)
	}
	chatfilelink.HandleMarkdownLinkClick(&h.app.App, &h.app.chat.filelink, dest, repo)
	if h.app.MainWindow().FileCandidates == nil || len(h.app.MainWindow().FileCandidates.Candidates) != 2 {
		t.Fatalf("点击同名候选签应打开候选选单，got=%+v", h.app.MainWindow().FileCandidates)
	}

	// 3. 流式 300ms 停等判断
	now := time.Now()
	h.app.Draft = &state.SessionView{
		Messages: []*state.ChatMessage{
			{Id: 10, Done: false, ProgressAt: now.Add(-100 * time.Millisecond)},
			{Id: 11, Done: false, ProgressAt: now.Add(-450 * time.Millisecond)},
			{Id: 12, Done: true, ProgressAt: now},
		},
	}
	h.app.CurrentID = ""
	if chatfilelink.IsMessageQuietForFuzzyFileRef(&h.app.App, 10, now) {
		t.Fatal("流式更新后不足 300ms 时不应放行模糊查找")
	}
	if !chatfilelink.IsMessageQuietForFuzzyFileRef(&h.app.App, 11, now) {
		t.Fatal("流式停顿超过 300ms 后应放行模糊查找")
	}
	if !chatfilelink.IsMessageQuietForFuzzyFileRef(&h.app.App, 12, now) {
		t.Fatal("已完成消息应立即可做模糊查找")
	}
}

func TestSwitchToExistingSessionDoesNotStealFocusAndAttachmentOpensPreview(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	s1, err := h.app.RT.Data.Store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.app.RT.Data.Store.Append(ctx, s1.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "历史会话一"}},
	})
	s2, err := h.app.RT.Data.Store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.app.RT.Data.Store.Append(ctx, s2.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "历史会话二"}},
	})
	h.app.Sessions = []session.Summary{s1, s2}

	// 焦点不在输入框时切到已有会话，不应设置 pendingFocus（不抢焦点）。
	h.app.ActivePaneScope().ComposerFocusedLast = false
	h.app.Composer.PendingFocus = false
	h.app.sessions.OpenSession(s1.ID)
	if h.app.Composer.PendingFocus {
		t.Fatal("焦点不在输入框时切换到已有会话不得抢占输入框焦点")
	}

	// 焦点本来在输入框内时切会话，保留焦点在输入框（MyGo 1.0 Retained Mode 下 Notify 可能同步消费 PendingFocus 并通过 AutoFocus/Focus 在下一帧落焦）。
	h.app.ActivePaneScope().ComposerFocusedLast = true
	h.app.sessions.OpenSession(s2.ID)
	h.tester.Frame()
	if !h.app.Composer.PendingFocus && !(h.app.Composer.InputHandle.Valid() && h.app.Composer.InputHandle.Focused()) {
		t.Fatal("原焦点已在输入框内时切会话应保留聚焦")
	}

	// 切回空白新对话总是聚焦输入框。
	h.app.ActivePaneScope().ComposerFocusedLast = false
	h.app.Composer.PendingFocus = false
	h.app.sessions.OpenSession("")
	if !h.app.Composer.PendingFocus {
		t.Fatal("切到空白新对话应聚焦输入框")
	}

	// 加载工作区内文本附件保存 sourcePath，点击输入框正文内联芯片打开文件预览。
	workDir := t.TempDir()
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
	txtPath := filepath.Join(workDir, "guide.txt")
	if err := os.WriteFile(txtPath, []byte("hello guide"), 0o644); err != nil {
		t.Fatal(err)
	}
	att, err := deskmedia.LoadFileAttachment(&h.app.App, txtPath)
	if err != nil || att.SourcePath != filepath.Clean(txtPath) {
		t.Fatalf("文本附件应记录磁盘原路径：att=%+v err=%v", att, err)
	}
	h.app.sessions.AttachFilePaths([]string{txtPath})
	h.settle()
	if len(h.app.Composer.Attachments) != 1 {
		t.Fatalf("应挂载 1 份文本附件，实际 %d", len(h.app.Composer.Attachments))
	}
	chipRect := h.app.Composer.ComposerField.ChipRect(h.app.Composer.Attachments[0].Id)
	if chipRect.W <= 0 || chipRect.H <= 0 {
		t.Fatalf("正文内联文件芯片未记录有效绘制矩形：%+v", chipRect)
	}
	h.tester.ClickAt(ui.Point{X: chipRect.X + chipRect.W/2, Y: chipRect.Y + chipRect.H/2})
	h.applyUntil("点击文件附件芯片打开预览", func() bool {
		tab, ok := h.activePanelTab()
		return h.app.panelCtrl.IsPanelOpen() && ok && tab.Kind == string(state.PanelPreview) && filepath.Clean(h.panelTabTooltip(tab)) == filepath.Clean(txtPath)
	})
}
