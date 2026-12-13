// chat_markdown_code.go 负责编辑器主题映射、一体化全宽代码块与零抖动零遮罩的复制/终端运行工具栏。
package markdown

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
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

// buildCodeBlock 渲染一体化全宽圆角代码块（流式与完成态始终保持全宽零横向跳变）；
// 右上角提供固定宽度槽位、零遮罩零重影的复制按钮（点击对勾弹性弹出、1800ms 自动复原）与可执行 Shell 的终端运行按钮。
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
	controlCursor := theme.ControlCursor()

	c := ui.Current()
	pal := theme.Reader()
	readLoc := func() string {
		if c != nil {
			return c.Locale()
		}
		return ""
	}
	m := locales.In(ui.Untrack(readLoc))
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
	reduced := a.ReduceMotion()

	const codeCollapseThreshold = 22
	const codePreviewLines = 16

	expanded := ui.NewSignal(false)
	canFold := ui.NewMemo(func() bool {
		return !b.Open() && b.LineCount() > codeCollapseThreshold
	})
	runnable := ui.NewMemo(func() bool {
		return codeBlockHasRunnableShell(b)
	})
	previewH := float32(codePreviewLines)*codeSize*initTh.CodeLineHeight + 18

	box := ui.Column().Key("mdcode-"+copyKey).Style(
		s.Width(s.Fill), s.Margin(4, 0), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			th := a.replyMarkdownTheme(cur)
			return s.Of(s.Background(th.CodeBlockBackground), s.BorderColor(th.CodeBlockBorder), s.Radius(th.CodeBlockRadius))
		}),
	)
	box.Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Height(36), s.Padding(0, 8, 0, 14),
			s.Gap(6), s.Align(s.Center),
		).Children(func() {
			langLabel := strings.ToLower(strings.TrimSpace(b.Language))
			if langLabel != "" {
				ui.Text(langLabel).Style(
					s.Font("monospace"), s.FontSize(12),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return codeInkOf(cur).Alpha(0.55) })),
					s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
				).Unselectable()
			}
			ui.Spacer()
			ui.Show(runnable, func() {
				runTip := func() string { return locales.In(readLoc()).MdRunInTerminal() }
				runBtn := ui.ButtonBase().Key("code-run-"+copyKey).Group().Style(
					s.Width(26), s.Height(26), s.Align(s.Center), s.Justify(s.Center),
					s.Cursor(controlCursor), s.Background(s.Transparent),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						ink := codeInkOf(cur)
						return s.Of(
							s.Radius(cur.RSM), s.TextColor(ink.Alpha(0.76)),
							s.Hover(s.Background(ink.Alpha(0.07)), s.TextColor(ink)),
							s.Pressed(s.Background(ink.Alpha(0.12)), s.TextColor(ink)),
							theme.HoverAttr(cur.Animating),
						)
					}),
					theme.LivePressMotion(),
				).Label(runTip).Tooltip(runTip)
				runBtn.Children(func() {
					kit.AnimatedIconGroup("code-run-ico-"+copyKey, icons.Play, 12, s.Color{})
				})
				runBtn.OnClick(func() {
					if a.host.RunCommandInTerminal != nil {
						a.host.RunCommandInTerminal(ui.Untrack(b.Code))
					}
				})
			})

			kit.CopyPillButton(kit.CopyPillSpec{
				Key:        "code-copy-" + copyKey,
				Label:      func() string { return m.MdCopyCode() },
				Tooltip:    func() string { return m.MdCopyCode() },
				CopyText:   func() string { return m.CommonCopy() },
				CopiedText: func() string { return m.CommonCopied() },
				Text: func() string {
					code := ui.Untrack(b.Code)
					if !ui.Untrack(b.Open) {
						code = strings.TrimSuffix(code, "\n")
					}
					return code
				},
				Height:   26,
				FontSize: 12,
				IconSize: 13.5,
				Ink:      codeInkOf(initP),
			})
		})
		ui.Box().Style(
			s.Width(s.Fill), s.Height(1),
			s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return a.replyMarkdownTheme(cur).CodeBlockBorder.Alpha(0.68) })),
		)

		bodyWrap := ui.Column().Style(
			s.Width(s.Fill), s.Padding(8, 2, 10, 2), s.FontSize(codeSize),
			s.Dynamic(func() s.Attr {
				if canFold.Get() && !expanded.Get() {
					return s.Of(s.MaxHeight(previewH), s.Overflow(s.Clip))
				}
				return s.Attr{}
			}),
		)
		bodyWrap.Children(func() {
			bodyEl := b.BodyWithFontSize(codeSize)
			if letterSpacing != 0 {
				bodyEl.Style(s.LetterSpacing(letterSpacing))
			}
		})

		ui.Show(canFold, func() {
			ui.Box().Style(
				s.Width(s.Fill), s.Height(1),
				s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return a.replyMarkdownTheme(cur).CodeBlockBorder.Alpha(0.68) })),
			)
			toggleText := func() string {
				en := strings.HasPrefix(strings.ToLower(readLoc()), "en")
				if expanded.Get() {
					if en {
						return "Collapse"
					}
					return "收起"
				}
				n := b.LineCount()
				if en {
					return fmt.Sprintf("Show all (%d lines)", n)
				}
				return fmt.Sprintf("展开全部（共 %d 行）", n)
			}
			btn := ui.ButtonBase().Key("mdcode-toggle-"+copyKey).Style(
				s.Width(s.Fill), s.Height(28), s.Padding(0, 10), s.Gap(4),
				s.Justify(s.Center), s.Align(s.Center), s.Cursor(controlCursor), s.Background(s.Transparent),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.TextColor(cur.InkMuted),
						s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
						theme.HoverAttr(cur.Animating),
					)
				}),
			).Label(toggleText).Expanded(expanded)
			btn.Children(func() {
				ui.Text(toggleText).Style(s.FontSize(11.5), s.SingleLine(true))
				anim.RotatingDropdownChevron(expanded, 12, theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted }), reduced)
			})
			btn.OnClick(func() { expanded.Set(!expanded.Peek()) })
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
