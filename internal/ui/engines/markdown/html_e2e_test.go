package markdown

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestSafeHTMLContainersAndDetailsRenderNestedMarkdown(t *testing.T) {
	source := "<details open>\n<summary>**展开** &amp; 说明</summary>\n正文 `code`\n</details>\n\n<div align=\"center\">**容器**</div>"
	opts := &Options{}
	opts.Block = func(d *parser.Document, i int) bool {
		raw := strings.TrimRight(d.Lines(i), "\n")
		if details, ok := ParseHTMLDetails(raw); ok {
			ui.Column().Children(func() {
				View(details.Summary, opts)
				View(details.Body, opts)
			})
			return true
		}
		if container, ok := ParseHTMLContainer(raw); ok {
			ui.Column().Children(func() { View(container.Body, opts) })
			return true
		}
		return false
	}
	tt := ui.NewTester(func() { View(source, opts) }, 600, 240)
	tt.Frame()
	for _, text := range []string{"展开", "说明", "正文", "code", "容器"} {
		if !tt.HasText(text) {
			t.Fatalf("安全 HTML 嵌套 Markdown 未渲染 %q，画面为 %q", text, tt.Texts())
		}
	}
	assertCleanTester(t, tt)
}

func TestDetailsAcrossBlankLinesMergesIntoSingleBlock(t *testing.T) {
	source := "<details>\n<summary>折叠标题</summary>\n\n第一段跨空行内容。\n\n第二段跨空行内容。\n\n</details>\n\n外部段落。"
	var gotDetails HTMLDetails
	var matched int
	opts := &Options{BlockKinds: BlockKindMask(parser.HTMLBlock)}
	opts.Block = func(d *parser.Document, i int) bool {
		raw := CurrentHTMLBlockSource()
		if raw == "" {
			raw = strings.TrimRight(d.Lines(i), "\n")
		}
		if det, ok := ParseHTMLDetails(raw); ok {
			matched++
			gotDetails = det
			ui.Text(det.Summary)
			return true
		}
		return false
	}
	tt := ui.NewTester(func() { View(source, opts) }, 600, 240)
	tt.Frame()
	if matched != 1 {
		t.Fatalf("跨空行 <details> 应合并为 1 个折叠块，实际匹配 %d 次", matched)
	}
	if gotDetails.Summary != "折叠标题" || !strings.Contains(gotDetails.Body, "第一段跨空行内容") || !strings.Contains(gotDetails.Body, "第二段跨空行内容") {
		t.Fatalf("跨空行 <details> 合并内容不完整：%+v", gotDetails)
	}
	if tt.HasText("第一段跨空行内容") || !tt.HasText("折叠标题") || !tt.HasText("外部段落。") {
		t.Fatalf("被吞并的跨空行内部段落不应重复暴露在外部，画面=%q", tt.Texts())
	}
	assertCleanTester(t, tt)
}

func TestDetailsAcrossBlankLinesIgnoresClosingTagInFencedCode(t *testing.T) {
	source := "<details>\n<summary>代码折叠</summary>\n\n示例：\n\n```html\n</details>\n```\n\n尾部正文。\n\n</details>\n\n外部结尾。"
	var gotDetails HTMLDetails
	var matched int
	opts := &Options{BlockKinds: BlockKindMask(parser.HTMLBlock)}
	opts.Block = func(d *parser.Document, i int) bool {
		raw := CurrentHTMLBlockSource()
		if raw == "" {
			raw = strings.TrimRight(d.Lines(i), "\n")
		}
		if det, ok := ParseHTMLDetails(raw); ok {
			matched++
			gotDetails = det
			ui.Text(det.Summary)
			return true
		}
		return false
	}
	tt := ui.NewTester(func() { View(source, opts) }, 600, 240)
	tt.Frame()
	if matched != 1 {
		t.Fatalf("含代码块闭合标签的 <details> 应完整合并为 1 个折叠块，实际匹配 %d 次", matched)
	}
	if !strings.Contains(gotDetails.Body, "尾部正文。") || !strings.Contains(gotDetails.Body, "```html") {
		t.Fatalf("代码块内的 </details> 不得提前截断外层折叠块：body=%q", gotDetails.Body)
	}
	if tt.HasText("尾部正文。") || !tt.HasText("外部结尾。") {
		t.Fatalf("折叠块正文不应外泄且外部段落应正常展示，画面=%q", tt.Texts())
	}
	assertCleanTester(t, tt)
}
