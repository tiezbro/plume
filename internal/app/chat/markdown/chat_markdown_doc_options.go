// chat_markdown_doc_options.go 专供文档预览与静态 Markdown 卡片装配受限渲染选项（不启用对话文件签）。
package markdown

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/chat/filelink"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// configureDocumentMarkdownOptions 专供文件面板 Markdown 预览使用：保留代码块、表格、折叠块与相对图片，
// 但刻意不注册 CodeLink / LinkIcon / FileLink（避免把对话行内代码文件签画进普通 Markdown 文件里）。
func (a *view) configureDocumentMarkdownOptions(opts *markdown.Options, p theme.Palette, docDir, docText string) {
	c := ui.Current()
	pal := theme.Reader()
	curP := p
	if theme.IsBound() {
		curP = pal.Peek()
	}
	opts.StripEmoji = false
	opts.HardBreaks = true
	opts.FileActionBar = nil
	opts.FileLink = nil
	opts.CodeLink = nil
	opts.LinkIcon = nil
	opts.Preview = nil
	opts.LinkTransition = linkHoverTransitionFor(curP)
	opts.CodeBlock = func(b *markdown.CodeBlockView) {
		a.buildCodeBlock(b, 0, "", "")
	}
	a.bindRichMarkdownOptions(opts, pal, docDir, "", "", false, 0, KindReply, false)
	opts.OnLink = func(dest string) {
		if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") || strings.HasPrefix(dest, "mailto:") {
			shiftHeld := a.currentWindow().ShiftHeld
			if a.host.OpenURL != nil && !strings.HasPrefix(dest, "mailto:") && !shiftHeld &&
				((a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil && a.rt.Ext.Plugins.IsEnabled("plume.browser")) || a.hasOpenExternalURL()) {
				if err := a.host.OpenURL(dest, a.activeSessionID(), shiftHeld); err != nil {
					a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
				}
			} else if ctx := activeUICtx(c); ctx != nil {
				ctx.OpenURL(dest)
			}
		}
	}
	opts.LinkMenu = func(m *ui.Menu, dest string) {
		ctx := activeUICtx(c)
		// 右键菜单打开时才取语言，避免在构建体内读取语言触发整窗重建。
		locale := ""
		if c != nil {
			locale = c.Locale()
		}
		msgs := locales.In(locale)
		if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") || strings.HasPrefix(dest, "mailto:") {
			browserLabel := msgs.MdContextOpenBrowser()
			if name := filelink.MarkdownDefaultAppName(dest, ctx); name != "" {
				browserLabel = msgs.MdContextOpenInBrowserName(name)
			} else if bn := kit.DetectDefaultBrowserName(); bn != "" && !strings.HasPrefix(dest, "mailto:") {
				browserLabel = msgs.MdContextOpenInBrowserName(bn)
			}
			m.Item(browserLabel).OnClick(func() {
				if ctx != nil {
					ctx.OpenURL(dest)
				}
			})
			m.Item(msgs.MdContextCopyLink()).OnClick(func() {
				a.copyMarkdownText(ctx, dest, msgs)
			})
			m.Separator()
		}
		m.EditItems()
	}
	opts.SetAllowRemoteImages(true)
	opts.ImageScope = "doc-local"
	if docDir != "" {
		opts.ImageScope = "doc:" + filepath.Clean(docDir)
	}
	validate := a.localImageValidator(docDir)
	opts.LoadImage = a.documentImageLoader(docDir)
	openDocImg := func(rawURL, title string) {
		if isHTTPSURL(rawURL) {
			if ctx := activeUICtx(c); ctx != nil {
				ctx.OpenURL(rawURL)
			}
			return
		}
		if a.host.OpenDocumentMarkdownImageLightbox != nil && strings.TrimSpace(docText) != "" {
			a.host.OpenDocumentMarkdownImageLightbox(docDir, docText, rawURL, title)
			return
		}
		resolved, err := markdown.LocalFileImagePath(docDir, rawURL, validate)
		if err != nil {
			return
		}
		if a.host.OpenSingleMarkdownImageLightbox != nil {
			a.host.OpenSingleMarkdownImageLightbox(docDir, resolved, title)
		}
	}
	opts.OpenImage = func(info markdown.ImageInfo) {
		title := info.Title
		if title == "" {
			title = info.Alt
		}
		openDocImg(info.URL, title)
	}
	opts.OnImageClick = func(dest, alt string) {
		openDocImg(dest, alt)
	}
	opts.BlockKinds = markdown.BlockKindMask(parser.Table, parser.HTMLBlock)
	opts.Block = func(d *parser.Document, i int) bool {
		switch d.Block(i).Kind {
		case parser.Table:
			a.buildMarkdownTable(d, i, opts, 0, docDir, "", "", opts.ImageRevision())
			return true
		case parser.HTMLBlock:
			if a.buildMarkdownDetails(d, i, opts, 0, "", "") {
				return true
			}
			return a.buildMarkdownHTMLContainer(d, i, opts)
		default:
			return false
		}
	}
}
