// chat_markdown_code.go 负责编辑器主题映射、自适应宽圆角代码块与右侧纯图标复制/终端运行操作区。
package markdown

import (
	"fmt"
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// plumeEditorTheme 返回与 Plume 色板和所选浅/深代码主题一致的 MyGo editor.Theme，供文件预览、Git Diff 与审批卡共用。
func (a *view) plumeEditorTheme(p theme.Palette, bg s.Color) *editor.Theme {
	ct := codetheme.SyntaxColors(p, bg, a.Prefs.CodeLightThemeID(), a.Prefs.CodeDarkThemeID())
	fg := ct.Text
	ct.LineNumber = fg.Alpha(0.45)
	ct.ActiveLineNumber = fg
	ct.ActiveLine = fg.Alpha(0.04)
	ct.Selection = p.Accent.Alpha(0.24)
	ct.InactiveSelection = fg.Alpha(0.10)
	ct.Cursor = fg
	ct.IndentGuide = fg.Alpha(0.10)
	ct.ActiveIndentGuide = fg.Alpha(0.22)
	if ct.Added.A == 0 {
		ct.Added = p.Ok
	}
	if ct.Deleted.A == 0 {
		ct.Deleted = p.Danger
	}
	ct.Modified = p.Accent
	return ct
}

func isRunnableShellLang(lang string) bool {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "bash", "sh", "zsh", "shell", "console", "terminal":
		return true
	default:
		return false
	}
}

func codeBlockHasRunnableShell(b *markdown.CodeBlockView) bool {
	if !isRunnableShellLang(b.Language) {
		return false
	}
	n := b.LineCount()
	for k := 0; k < n; k++ {
		trimmed := strings.TrimSpace(b.Line(k))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "$ ") {
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "$ "))
		}
		if trimmed != "" {
			return true
		}
	}
	return false
}

// buildCodeBlock 渲染对齐 Electron .markdown-code 的无顶栏两列自适应宽圆角代码块，
// 左侧展示高亮代码，右侧顶部仅保留纯图标复制按钮与可执行 Shell 的终端运行按钮。
func (a *view) buildCodeBlock(b *markdown.CodeBlockView, msgID int, sessionID, paneID string) {
	if a.tryBuildChoicesBlock(b, msgID, sessionID, paneID) {
		return
	}
	if a.mountPluginOrPlainCodeBlock(b, msgID, sessionID, paneID) {
		return
	}
	a.renderPlainCodeBlock(b, msgID, sessionID, paneID)
}

func (a *view) mountPluginOrPlainCodeBlock(b *markdown.CodeBlockView, msgID int, sessionID, paneID string) bool {
	if b == nil || strings.TrimSpace(b.Language) == "" || a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return false
	}
	hasContributor := ui.NewMemo(func() bool {
		_ = a.Signals.Watch(kit.DomainPlugins)
		if b.Open() {
			return false
		}
		code := strings.TrimSuffix(b.Code(), "\n")
		req := a.buildPluginCodeBlockReq(b, msgID, sessionID, paneID, code)
		return a.RT.Ext.Plugins.FindCodeBlockContributor(req) != nil
	})
	ui.Show(hasContributor, func() {
		code := ui.Untrack(b.Code)
		if !a.renderPluginCodeBlock(b, msgID, sessionID, paneID, strings.TrimSuffix(code, "\n")) {
			a.renderPlainCodeBlock(b, msgID, sessionID, paneID)
		}
	}, func() {
		a.renderPlainCodeBlock(b, msgID, sessionID, paneID)
	})
	return true
}

func (a *view) renderPlainCodeBlock(b *markdown.CodeBlockView, msgID int, sessionID, paneID string) {
	c := ui.Current()
	pal := theme.Reader()
	readLoc := func() string {
		if c != nil {
			return c.Locale()
		}
		return ""
	}
	codeInkOf := func(cur theme.Palette) s.Color {
		th := a.replyMarkdownTheme(cur)
		if th.CodeColors != nil && th.CodeColors.Text.A > 0 {
			return th.CodeColors.Text
		}
		return cur.Ink
	}
	initP := pal.Peek()
	initTh := a.replyMarkdownTheme(initP)
	cs := a.Prefs.CodeStyle()
	codeSize := cs.FontSize
	letterSpacing := cs.LetterSpacingEm
	srcLine := b.SourceLine()
	copyKey := fmt.Sprintf("%d:%d", msgID, srcLine)
	if paneID != "" {
		copyKey = fmt.Sprintf("%s:%d:%d", paneID, msgID, srcLine)
	}

	runnable := ui.NewMemo(func() bool {
		return codeBlockHasRunnableShell(b)
	})

	marginV := float32(math.Round(float64(0.2 * initTh.FontSize)))
	ch := codeSize * 0.6
	btnPadTop := max(float32(4), 12+(codeSize*initTh.CodeLineHeight-22)/2)

	box := ui.Row().Key("mdcode-"+copyKey).Style(
		s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.Align(s.Start),
		s.Margin(marginV, 0), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			th := a.replyMarkdownTheme(cur)
			return s.Of(s.Background(th.CodeBlockBackground), s.BorderColor(th.CodeBlockBorder), s.Radius(th.CodeBlockRadius))
		}),
	)
	box.Children(func() {
		bodyEl := b.BodyWithPadding(codeSize, 12, ch, 12, 10+ch)
		if letterSpacing != 0 {
			bodyEl.Style(s.LetterSpacing(letterSpacing))
		}

		ui.Row().Style(
			s.Align(s.Center), s.Gap(4), s.Padding(btnPadTop, 8, btnPadTop, 0), s.NoShrink(true),
		).Children(func() {
			ui.Show(runnable, func() {
				action.IconButton(action.IconSpec{
					Key:        "code-run-" + copyKey,
					Icon:       icons.Play,
					Label:      func() string { return locales.In(readLoc()).MdRunInTerminal() },
					Size:       22,
					IconSize:   13,
					Radius:     6,
					Ink:        codeInkOf,
					ShrinkZero: true,
					OnClick: func() {
						if a.host.RunCommandInTerminal != nil {
							a.host.RunCommandInTerminal(ui.Untrack(b.Code))
						}
					},
				})
			})

			action.CopyButton(action.CopySpec{
				Key:      "code-copy-" + copyKey,
				Label:    locales.MdCopyCode(),
				Size:     22,
				IconSize: 13.5,
				Radius:   6,
				Ink:      codeInkOf,
				Text: func() string {
					code := ui.Untrack(b.Code)
					if !ui.Untrack(b.Open) {
						return strings.TrimSuffix(code, "\n")
					}
					return code
				},
			})
		})
	})
}

func (a *view) buildPluginCodeBlockReq(b *markdown.CodeBlockView, msgID int, sessionID, paneID, code string) stateplugins.CodeBlockReq {
	srcLine := b.SourceLine()
	blockID := fmt.Sprintf("%d:%d", msgID, srcLine)
	if paneID != "" {
		blockID = fmt.Sprintf("%s:%d:%d", paneID, msgID, srcLine)
	}
	popout, windowID, newWV := state.ResolveSessionWebViewTarget(a.App, nil)
	return stateplugins.CodeBlockReq{
		SessionID:     sessionID,
		BlockID:       blockID,
		Language:      strings.TrimSpace(b.Language),
		Code:          code,
		Popout:        popout,
		WindowID:      windowID,
		NewWebView:    newWV,
		BuildFallback: func() {},
	}
}

func (a *view) renderPluginCodeBlock(b *markdown.CodeBlockView, msgID int, sessionID, paneID, code string) bool {
	if b == nil || strings.TrimSpace(b.Language) == "" || a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return false
	}
	req := a.buildPluginCodeBlockReq(b, msgID, sessionID, paneID, code)
	cb := a.RT.Ext.Plugins.FindCodeBlockContributor(req)
	if cb == nil {
		return false
	}
	rendered := false
	ui.Column().Key("plugin-codeblock-"+req.BlockID).Style(s.Width(s.Fill), s.Margin(3, 0)).Children(func() {
		rendered = cb.BuildCodeBlock(req)
	})
	if rendered && a.host.OnPluginCodeBlockRendered != nil {
		a.host.OnPluginCodeBlockRendered(paneID, req.BlockID)
	}
	return rendered
}
