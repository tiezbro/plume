package shell

import (
	"context"
	"image"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	chatcomposer "plume/internal/app/chat/composer"
	deskwin "plume/internal/app/desktop/windows"
	setdialog "plume/internal/app/settings/dialog"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/richinput"
)

func typeComposerRunes(tt *ui.Tester, s string) {
	for _, r := range s {
		tt.Type(string(r))
	}
}

type captureReplyModel struct {
	mu      sync.Mutex
	prompts []string
	notify  func()
}

func (m *captureReplyModel) Stream(_ context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	prompt := ""
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == llm.RoleUser {
			prompt = history[i].Text()
			break
		}
	}
	m.mu.Lock()
	m.prompts = append(m.prompts, prompt)
	m.mu.Unlock()
	onText("已收到")
	if m.notify != nil {
		m.notify()
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "已收到"}},
		StopReason: llm.StopDone,
		Timestamp:  time.Now().UnixMilli(),
	}, nil
}

func (m *captureReplyModel) promptsCopy() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.prompts))
	copy(out, m.prompts)
	return out
}

func countAccentTintedPixels(img *image.RGBA, rect ui.Rect, accent, bg s.Color) int {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	x0 := max(b.Min.X, int(rect.X))
	y0 := max(b.Min.Y, int(rect.Y))
	x1 := min(b.Max.X, int(rect.X+rect.W))
	y1 := min(b.Max.Y, int(rect.Y+rect.H))
	// 默认强调色蓝色分量显著高于红色分量，而正文与背景为中性灰；比较 (B-R) 偏移即可稳健识别高亮像素。
	accentBias := int(accent.B) - int(accent.R)
	bgBias := int(bg.B) - int(bg.R)
	threshold := 14
	if accentBias < 0 {
		accentBias = -accentBias
	}
	if accentBias < 20 {
		return 0
	}
	count := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			bias := int(c.B) - int(c.R)
			if bias-bgBias >= threshold {
				count++
			}
		}
	}
	return count
}

func TestComposerRichTextLiveMarkdownEditAndSend(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	cm := &captureReplyModel{notify: func() { h.app.RT.Dispatch(func() {}) }}
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model { return cm }
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("点击主输入框失败：%v", err)
	}
	h.tester.Frame()

	typeComposerRunes(h.tester, "# 标题")
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "**粗体** *斜体* `code` ~~删除~~")
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "- 列表项")
	h.tester.Key(ui.Shift, ui.KeyEnter)
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "> 引用")
	h.tester.Key(ui.Shift, ui.KeyEnter)
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "```go")
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "x := 1")
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "```")
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "[文档](https://example.com)")
	h.tester.Frame()
	h.tester.Frame()

	var paras []richtext.Paragraph
	for _, para := range h.app.Composer.ComposerField.EnsureDoc().Text().Paragraphs() {
		paras = append(paras, para)
	}
	if len(paras) != 6 {
		t.Fatalf("富文本段落数异常：got=%d input=%q", len(paras), h.app.Composer.Input)
	}
	if paras[0].Style.Heading != 1 {
		t.Fatalf("第 0 段应为 Heading=1，实际 %+v", paras[0].Style)
	}
	var hasBold, hasItalic, hasCode, hasStrike bool
	for _, r := range paras[1].Runs {
		if r.Text == "粗体" && r.Attributes.Bold() {
			hasBold = true
		}
		if r.Text == "斜体" && r.Attributes.Italic {
			hasItalic = true
		}
		if r.Text == "code" && r.Attributes.Code {
			hasCode = true
		}
		if r.Text == "删除" && r.Attributes.Strikethrough {
			hasStrike = true
		}
	}
	if !hasBold || !hasItalic || !hasCode || !hasStrike {
		t.Fatalf("第 1 段缺少预期行内格式：bold=%v italic=%v code=%v strike=%v runs=%+v", hasBold, hasItalic, hasCode, hasStrike, paras[1].Runs)
	}
	if paras[2].Style.List != richtext.Bullets {
		t.Fatalf("第 2 段应为无序列表，实际 %+v", paras[2].Style)
	}
	if !paras[3].Style.Quote {
		t.Fatalf("第 3 段应为引用，实际 %+v", paras[3].Style)
	}
	if !paras[4].Style.CodeBlock || richinput.CodeBlockLang(paras[4].Style.ID) != "go" {
		t.Fatalf("第 4 段应为 lang:go 代码块，实际 %+v", paras[4].Style)
	}
	hasLink := false
	for _, r := range paras[5].Runs {
		if r.Text == "文档" && r.Attributes.Link == "https://example.com" {
			hasLink = true
		}
	}
	if !hasLink {
		t.Fatalf("第 5 段应实时转换为带 Link 属性的链接，实际 runs=%+v", paras[5].Runs)
	}

	wantMD := strings.Join([]string{
		"# 标题",
		"**粗体** *斜体* `code` ~~删除~~",
		"- 列表项",
		"> 引用",
		"```go",
		"x := 1",
		"```",
		"[文档](https://example.com)",
	}, "\n")
	if h.app.Composer.Input != wantMD {
		t.Fatalf("序列化 Markdown 不符：\ngot:  %q\nwant: %q", h.app.Composer.Input, wantMD)
	}
	if strings.Contains(h.app.Composer.Input, `\`) {
		t.Fatalf("序列化 Markdown 不应包含多余反斜杠转义：%q", h.app.Composer.Input)
	}

	h.tester.Key(0, ui.KeyEnter)
	h.tester.Frame()
	if h.app.CurrentView() == nil {
		t.Fatalf("按 Enter 后未创建会话视图：focused=%v input=%q expanding=%v acOpen=%v", h.tester.Focused("消息"), h.app.Composer.Input, h.app.Composer.Ac.Expanding, h.app.Composer.Ac.Open)
	}
	h.applyUntil("富文本消息发送完成", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Cancel == nil && len(v.Messages) >= 2 && v.Messages[1].Done && len(cm.promptsCopy()) >= 1
	})
	if got := cm.promptsCopy(); !slices.Contains(got, wantMD) {
		t.Fatalf("模型收到的 Markdown 不符：\ngot:  %q\nwant: %q", got, wantMD)
	}
	if v := h.app.CurrentView(); v == nil || len(v.Messages) < 1 || v.Messages[0].Text != wantMD {
		t.Fatalf("用户消息记录不符：view=%+v", v)
	}
	if h.app.Composer.Input != "" || h.app.Composer.ComposerField.PlainText() != "" {
		t.Fatalf("发送后主输入框应彻底清空：input=%q plain=%q", h.app.Composer.Input, h.app.Composer.ComposerField.PlainText())
	}
	h.settle()
	for _, visible := range []string{"标题", "列表项", "x := 1", "文档"} {
		if !h.tester.HasText(visible) {
			t.Fatalf("用户气泡应渲染 %q，画面上是 %q", visible, h.tester.Texts())
		}
	}
}

func TestComposerRichTextAutocompletePreservesFormatAndSkipsCode(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "alpha.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
	chatcomposer.EnsureWorkspaceFilesLoaded(&h.app.App, &h.app.chat.composer)
	h.applyUntil("工作区文件扫描完成", func() bool { return !h.app.Composer.Ac.FileCacheLoading && len(h.app.Composer.Ac.Files) > 0 })
	h.settle()

	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦输入框失败：%v", err)
	}
	h.tester.Frame()

	// 1. 标题段落后在新段落内触发 @al 补全：确认插入 @alpha.go 且首段 Heading=1 不丢失。
	typeComposerRunes(h.tester, "# 标题")
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "查看 @al")
	h.tester.Frame()
	if !h.app.Composer.Ac.Open || !h.tester.HasText("alpha.go") {
		t.Fatalf("输入查看 @al 应弹出包含 alpha.go 的补全菜单：open=%v texts=%q", h.app.Composer.Ac.Open, h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyTab)
	h.tester.Frame()

	if got, want := h.app.Composer.Input, "# 标题\n查看 @alpha.go "; got != want {
		t.Fatalf("富文本内补全结果不符：got=%q want=%q", got, want)
	}
	if st := h.app.Composer.ComposerField.EnsureDoc().Text().ParagraphStyleAt(0); st.Heading != 1 {
		t.Fatalf("补全后第 0 段 Heading=1 不应丢失：style=%+v", st)
	}

	// 2. 代码块内输入 @al 与 /cl 均不得弹出补全菜单。
	h.app.Composer.PendingDraft = ""
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Input = ""
	h.notifyAll()
	h.tester.Frame()

	typeComposerRunes(h.tester, "```go")
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "@al")
	h.tester.Frame()
	if h.app.Composer.Ac.Open {
		t.Fatalf("代码块内输入 @al 不应弹出补全菜单：items=%+v", h.app.Composer.Ac.Items)
	}
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "/cl")
	h.tester.Frame()
	if h.app.Composer.Ac.Open {
		t.Fatalf("代码块内输入 /cl 不应弹出补全菜单：items=%+v", h.app.Composer.Ac.Items)
	}
}

func TestComposerRichTextNoEscapeAndTokenHighlightPixels(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	workDir := t.TempDir()
	writeTestCommandFile(t, filepath.Join(workDir, ".plume", "commands"), "review.md", "---\ndescription: 审查\n---\nReview $ARGUMENTS\n")
	skillDir := filepath.Join(workDir, ".plume", "skills", "code-audit")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: code-audit\ndescription: 审计\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
	chatcomposer.EnsureLocalExtensionsLoaded(&h.app.App, &h.app.chat.composer)
	h.applyUntil("加载本地命令与技能", func() bool {
		if h.app.Composer.Ac.ExtCacheLoading || len(h.app.Composer.Ac.Commands) == 0 {
			return false
		}
		hasReview, hasSkill := false, false
		for _, cmd := range h.app.Composer.Ac.Commands {
			if cmd.Name == "review" {
				hasReview = true
				break
			}
		}
		for _, sk := range h.app.Composer.Ac.Skills {
			if sk.Name == "code-audit" {
				hasSkill = true
				break
			}
		}
		return hasReview && hasSkill
	})
	h.settle()

	// 1. 词元匹配纯函数边界校验：行首 /review 与正文中 $code-audit 命中，代码块与非首段 /review 跳过。
	m := locales.In("zh")
	tokens := kit.MatchComposerCommandTokens(m, h.app.Composer.Ac.Commands, []string{"code-audit"}, 0, richtext.ParagraphStyle{}, "/review 用 $code-audit，检查")
	if len(tokens) != 2 || tokens[0].StartByte != 0 || tokens[0].EndByte != len("/review") || tokens[0].Kind != richinput.TokenCommand {
		t.Fatalf("行首命令与技能词元匹配异常：got=%+v", tokens)
	}
	if got := "/review 用 $code-audit，检查"[tokens[1].StartByte:tokens[1].EndByte]; got != "$code-audit" {
		t.Fatalf("中文标点前 $技能 词元范围错误：got=%q", got)
	}
	if codeTokens := kit.MatchComposerCommandTokens(m, h.app.Composer.Ac.Commands, []string{"code-audit"}, 0, richtext.ParagraphStyle{CodeBlock: true}, "/review $code-audit"); len(codeTokens) != 0 {
		t.Fatalf("代码块内不应匹配命令或技能词元：got=%+v", codeTokens)
	}
	if para1Slash := kit.MatchComposerCommandTokens(m, h.app.Composer.Ac.Commands, nil, 1, richtext.ParagraphStyle{}, "/review foo"); len(para1Slash) != 0 {
		t.Fatalf("非首段行首 /命令不应匹配：got=%+v", para1Slash)
	}

	// 2. 命令与代码标识符原样输入零反斜杠转义。
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦输入框失败：%v", err)
	}
	h.tester.Frame()
	literal := "/git:commit-v2_a foo_bar a[0]"
	typeComposerRunes(h.tester, literal)
	h.tester.Frame()
	if h.app.Composer.Input != literal {
		t.Fatalf("代码标识符与命令字面量不应被转义：got=%q want=%q", h.app.Composer.Input, literal)
	}

	// 3. 浅色与深色模式下真渲染高亮词元（/review、@alpha.go、https://example.com），验证存在显著强调色着色像素。
	accent := setdialog.AccentPresets[0].Color
	for _, dark := range []bool{false, true} {
		if dark {
			h.app.Prefs.Theme = string(mygo.ThemeDark)
		} else {
			h.app.Prefs.Theme = string(mygo.ThemeLight)
		}
		h.tester.SetDark(dark)

		h.app.Composer.PendingDraft = "plain text sample"
		h.app.Composer.PendingDraftSet = true
		h.notifyAll()
		h.settle()
		inputRect, ok := h.tester.Find("消息")
		if !ok {
			t.Fatalf("dark=%v 未找到主输入框", dark)
		}
		pal := kit.PlumePalette(dark, accent, h.app.Prefs.ContrastValueFor(dark))
		plainAccent := countAccentTintedPixels(h.tester.Image(), inputRect, pal.Accent, pal.Float)

		h.app.Composer.PendingDraft = "/review @alpha.go https://example.com"
		h.app.Composer.PendingDraftSet = true
		h.notifyAll()
		h.settle()
		tokenAccent := countAccentTintedPixels(h.tester.Image(), inputRect, pal.Accent, pal.Float)
		if tokenAccent <= plainAccent+20 {
			t.Fatalf("dark=%v 词元高亮应渲染出明显强调色像素：plain=%d token=%d rect=%+v", dark, plainAccent, tokenAccent, inputRect)
		}
	}
}

func TestComposerRichTextDraftHistoryAndPopoutSync(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	cm := &captureReplyModel{notify: func() { h.app.RT.Dispatch(func() {}) }}
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model { return cm }
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }

	now := time.Now().UnixMilli()
	histMD := "# 历史标题\n**重点**"
	s1 := seedTestSession(t, h, "富文本会话一", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: histMD}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	s2 := seedTestSession(t, h, "富文本会话二", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "会话二"}}, Timestamp: now - 500},
	})

	// 1. 会话切换保存与恢复含 Markdown 结构的草稿。
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载 s1", func() bool { return h.app.Views[s1.ID] != nil && !h.app.Views[s1.ID].Loading })
	h.settle()
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatal(err)
	}
	h.tester.Frame()
	typeComposerRunes(h.tester, "# 草稿标题")
	h.tester.Key(ui.Shift, ui.KeyEnter)
	typeComposerRunes(h.tester, "- 条目一")
	h.tester.Frame()
	draftMD := "# 草稿标题\n- 条目一"
	if h.app.Composer.Input != draftMD {
		t.Fatalf("草稿写入不符：got=%q want=%q", h.app.Composer.Input, draftMD)
	}

	h.app.sessions.OpenSession(s2.ID)
	h.applyUntil("加载 s2", func() bool { return h.app.Views[s2.ID] != nil && !h.app.Views[s2.ID].Loading })
	h.tester.Frame()
	if h.app.Composer.Input != "" {
		t.Fatalf("切到 s2 应清空输入框，实际 %q", h.app.Composer.Input)
	}

	h.app.sessions.OpenSession(s1.ID)
	h.tester.Frame()
	if h.app.Composer.Input != draftMD {
		t.Fatalf("切回 s1 应恢复 Markdown 草稿：got=%q want=%q", h.app.Composer.Input, draftMD)
	}
	var draftParas []richtext.Paragraph
	for _, p := range h.app.Composer.ComposerField.EnsureDoc().Text().Paragraphs() {
		draftParas = append(draftParas, p)
	}
	if len(draftParas) != 2 || draftParas[0].Style.Heading != 1 || draftParas[1].Style.List != richtext.Bullets {
		t.Fatalf("恢复草稿后文档应保留标题与列表结构：paras=%+v", draftParas)
	}

	// 2. 空框按 ↑ 翻阅含 Markdown 的历史消息，按 Esc 还原为空。
	h.app.Composer.PendingDraft = ""
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Input = ""
	h.app.Composer.PendingFocus = true
	h.notifyAll()
	h.tester.Frame()

	h.tester.Key(0, ui.KeyUp)
	h.tester.Frame()
	if h.app.Composer.Input != histMD {
		t.Fatalf("按 ↑ 应翻出含 Markdown 的历史消息：got=%q want=%q", h.app.Composer.Input, histMD)
	}
	if st := h.app.Composer.ComposerField.EnsureDoc().Text().ParagraphStyleAt(0); st.Heading != 1 {
		t.Fatalf("历史消息回填后第 0 段应保留 Heading=1：style=%+v", st)
	}
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if h.app.Composer.Input != "" || h.app.Composer.InputHistoryCursor != -1 {
		t.Fatalf("按 Esc 应还原为空并退出历史模式：input=%q cursor=%d", h.app.Composer.Input, h.app.Composer.InputHistoryCursor)
	}

	// 3. 独立会话窗与主窗双向同步富文本草稿，并在独立窗按 Enter 正常发送。
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, s1.ID)
	sw := h.app.SessionWindows[s1.ID]
	if sw == nil {
		t.Fatal("应已创建 s1 独立会话窗")
	}
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.Frame()

	if err := swTester.Focus(locales.In("zh-Hans").ChatComposerLabel()); err != nil {
		t.Fatalf("聚焦独立窗输入框失败：%v", err)
	}
	swTester.Frame()
	typeComposerRunes(swTester, "**popout**")
	swTester.Frame()
	swDraft := sw.EnsurePane().EnsureComposer()
	if swDraft.Input != "**popout**" {
		t.Fatalf("独立窗键入粗体失败：got=%q", swDraft.Input)
	}
	h.tester.Frame()
	if h.app.Composer.Input != "**popout**" {
		t.Fatalf("独立窗草稿应实时同步到主窗：got=%q", h.app.Composer.Input)
	}
	hasMainBold := false
	for _, r := range h.app.Composer.ComposerField.EnsureDoc().Text().Runs(0, h.app.Composer.ComposerField.EnsureDoc().Text().Len()) {
		if r.Text == "popout" && r.Attributes.Bold() {
			hasMainBold = true
		}
	}
	if !hasMainBold {
		t.Fatalf("同步到主窗后文档应解析为加粗富文本：plain=%q", h.app.Composer.ComposerField.PlainText())
	}

	// 主窗修改草稿 -> 同步到独立窗 -> 独立窗按 Enter 发送。
	h.app.Composer.PendingDraft = "# 主窗更新"
	h.app.Composer.PendingDraftSet = true
	h.notifyAll()
	h.tester.Frame()
	swTester.Frame()
	if swDraft.Input != "# 主窗更新" {
		t.Fatalf("主窗草稿应实时同步到独立窗：got=%q", swDraft.Input)
	}
	if st := swDraft.ComposerField.EnsureDoc().Text().ParagraphStyleAt(0); st.Heading != 1 {
		t.Fatalf("独立窗同步后第 0 段应保留 Heading=1：style=%+v", st)
	}

	swTester.Key(0, ui.KeyEnter)
	h.applyUntil("独立窗发送完成", func() bool {
		return len(cm.promptsCopy()) == 1 && h.app.Views[s1.ID].Cancel == nil
	})
	swTester.Frame()
	h.tester.Frame()
	if got := cm.promptsCopy()[0]; got != "# 主窗更新" {
		t.Fatalf("独立窗发送内容不符：got=%q", got)
	}
	if swDraft.Input != "" || h.app.Composer.Input != "" {
		t.Fatalf("独立窗发送后双窗输入均应清空：sw=%q main=%q", swDraft.Input, h.app.Composer.Input)
	}
}

func countImageDiffPixels(a, b *image.RGBA, x0, y0, x1, y1 int) int {
	ab := a.Bounds().Intersect(b.Bounds())
	x0, y0 = max(ab.Min.X, x0), max(ab.Min.Y, y0)
	x1, y1 = min(ab.Max.X, x1), min(ab.Max.Y, y1)
	diff := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diff++
			}
		}
	}
	return diff
}

func TestComposerLongInputDoesNotOverflowCardBorder(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, t.TempDir())
	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "长文本溢出验证", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载会话", func() bool { return h.app.Views[s1.ID] != nil && !h.app.Views[s1.ID].Loading })
	h.settle()
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦输入框失败：%v", err)
	}
	h.tester.Frame()

	// 8 行短文本占满 MaxLines 且不滚动，用作上下留白、卡片边框、工作区条与底部工具栏的基线像素。
	h.app.Composer.PendingDraft = "1\n2\n3\n4\n5\n6\n7\n8"
	h.app.Composer.PendingDraftSet = true
	h.settle()
	baseRect, ok := h.tester.Find("消息")
	if !ok {
		t.Fatal("未找到主输入框")
	}
	baseImg := h.tester.Image()

	const longPrompt = "请为 Plume 设计一套温和、清晰、适合长时间阅读的数据皮肤，优先考虑我在这条消息里补充的风格偏好。" +
		"请使用 skin_studio_theme 工具，action=\"apply\"，提供 name、base (light 或 dark) 和完整的 12 色 colors，" +
		"把它保存为新作品并立即应用，不要只在回复中输出 JSON。colors 必须含 bgRoot、bgMain、bgSidebar、bgElevated、" +
		"bgHover、bgActive、textPrimary、textSecondary、textTertiary、accent、accentDim、border，所有值都用 #RRGGBB。" +
		"textPrimary 和 textSecondary 对全部六种背景的对比度至少为 4.5:1，textTertiary 至少为 3:1。如需进一步细化卡片/输入框/浮层分层、" +
		"半透明悬停与描边、状态色、代码与语法高亮或圆角，可通过可选的 tokens 覆盖对应 SkinToken。想让窗口外圈有渐变底纹时，" +
		"可以再给 backdrop：from、to 两个 #RRGGBB，文字对 from、to 也要满足同样的对比度。" +
		"继续补充一段同段落的长说明，确保在宽屏下单一段落自然折行超过 10 行，同时覆盖滚到底部与滚回顶部的上下边界裁剪。"

	h.app.Composer.PendingDraft = longPrompt
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.PendingFocusEnd = true
	h.settle()
	longRect, ok := h.tester.Find("消息")
	if !ok || longRect != baseRect {
		t.Fatalf("长文本态输入框几何异常：ok=%v base=%+v long=%+v", ok, baseRect, longRect)
	}
	x0, x1 := int(longRect.X), int(longRect.X+longRect.W)
	imgBottom := h.tester.Image()
	if n := countImageDiffPixels(baseImg, imgBottom, x0, int(longRect.Y)-28, x1, int(longRect.Y)); n > 0 {
		t.Errorf("滚到底部时文字侵入顶部留白或越过卡片边框：diffPixels=%d rect=%+v", n, longRect)
	}
	if n := countImageDiffPixels(baseImg, imgBottom, x0, int(longRect.Y+longRect.H), x1, int(longRect.Y+longRect.H)+40); n > 0 {
		t.Errorf("滚到底部时文字侵入底部留白或工具栏：diffPixels=%d rect=%+v", n, longRect)
	}

	h.app.Composer.ComposerField.SetCaret(0)
	h.settle()
	imgTop := h.tester.Image()
	if n := countImageDiffPixels(baseImg, imgTop, x0, int(longRect.Y)-28, x1, int(longRect.Y)); n > 0 {
		t.Errorf("滚回顶部时文字侵入顶部留白或越过卡片边框：diffPixels=%d rect=%+v", n, longRect)
	}
	if n := countImageDiffPixels(baseImg, imgTop, x0, int(longRect.Y+longRect.H), x1, int(longRect.Y+longRect.H)+40); n > 0 {
		t.Errorf("滚回顶部时文字侵入底部留白或工具栏：diffPixels=%d rect=%+v", n, longRect)
	}
}
