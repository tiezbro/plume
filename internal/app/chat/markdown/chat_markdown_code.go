// chat_markdown_code.go 负责编辑器主题映射、全宽圆角代码块与极简轻顶栏复制/终端运行操作区。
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
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

// plumeEditorTheme 返回与 Plume 色板和所选浅/深代码主题一致的 MyGo editor.Theme，供文件预览、Git Diff 与审批卡共用。
func (a *view) plumeEditorTheme(p theme.Palette, bg s.Color) *editor.Theme {
	ct := codetheme.SyntaxColors(p, bg, a.app.Prefs.CodeLightThemeID(), a.app.Prefs.CodeDarkThemeID())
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

// buildCodeBlock 渲染全宽撑满的圆角代码块：上方轻顶栏展示语言标识与操作按钮，下方承载对称留白的高亮代码。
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
	if b == nil || strings.TrimSpace(b.Language) == "" || a == nil || a.host.MatchCodeBlock == nil || a.host.BuildCodeBlock == nil {
		return false
	}
	hasPluginBlock := ui.NewMemo(func() bool {
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		if b.Open() {
			return false
		}
		code := strings.TrimSuffix(b.Code(), "\n")
		req := a.buildPluginCodeBlockReq(b, msgID, sessionID, paneID, code)
		return a.host.MatchCodeBlock(req)
	})
	ui.Show(hasPluginBlock, func() {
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
	cs := a.app.Prefs.CodeStyle()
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
	langText := strings.TrimSpace(b.Language)
	hoveredSig := ui.NewSignal(false)

	readProf := func() markdownstyle.Profile {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		return a.watchMarkdownProfile()
	}
	readSurface := func(cur theme.Palette) (markdownstyle.Profile, markdownstyle.CodeSurface) {
		prof := readProf()
		th := a.replyMarkdownTheme(cur)
		surf := markdownstyle.ResolveCodeSurface(cur, prof, th.CodeBlockBackground, codeInkOf(cur))
		// plumeMarkdownTheme 已完成背景层次混合，此处复用 th.CodeBlockBackground 避免二次混合。
		surf.Background = th.CodeBlockBackground
		return prof, surf
	}
	showHeaderMemo := ui.NewMemo(func() bool {
		prof := readProf()
		if prof.Params.CodeStyle == markdownstyle.CodeFloating {
			return false
		}
		if prof.Params.CodeStyle == markdownstyle.CodeBorderless && langText == "" {
			return false
		}
		if prof.Params.CodeHideEmptyHeader && langText == "" && prof.Params.CodeStyle != markdownstyle.CodeTerminal {
			return false
		}
		return true
	})

	renderActions := func(suffix string) {
		ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
			ui.Show(runnable, func() {
				action.IconButton(action.IconSpec{
					Key:        "code-run-" + suffix + copyKey,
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
				Key:      "code-copy-" + suffix + copyKey,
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
	}

	box := ui.Column().Key("mdcode-"+copyKey).Style(
		s.Position(s.Relative),
		s.AlignSelf(s.Stretch), s.Width(s.Fill),
		s.Margin(marginV, 0), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			prof, surf := readSurface(cur)
			attrs := s.Of(s.Background(surf.Background), s.Radius(prof.CodeRadius), s.BorderWidth(surf.BorderWidth))
			if surf.BorderWidth > 0 {
				attrs = s.Of(attrs, s.BorderColor(surf.Border))
			}
			return attrs
		}),
	).OnHover(hoveredSig.Set)

	box.Children(func() {
		ui.Show(showHeaderMemo, func() {
			ui.Row().Style(
				s.Width(s.Fill), s.Align(s.Center), s.Padding(5, 10, 5, 14), s.Gap(8),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					_, surf := readSurface(cur)
					if surf.HeaderBg.IsSet() && surf.HeaderBg.A > 0 {
						return s.Background(surf.HeaderBg)
					}
					return s.Attr{}
				}),
			).Children(func() {
				ui.Show(func() bool { return readProf().Params.CodeStyle == markdownstyle.CodeTerminal }, func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
						dot := func(pick func(theme.Palette) s.Color) {
							ui.Box().Style(
								s.Width(7), s.Height(7), s.Radius(999),
								s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
									return pick(cur).Alpha(0.75)
								})),
							)
						}
						dot(func(cur theme.Palette) s.Color { return cur.Danger })
						dot(func(cur theme.Palette) s.Color { return cur.Warning })
						dot(func(cur theme.Palette) s.Color { return cur.Ok })
					})
				})
				ui.Text(func() string {
					if langText != "" {
						return langText
					}
					if readProf().Params.CodeStyle == markdownstyle.CodeTerminal {
						return "terminal"
					}
					return ""
				}).Style(
					s.Font(initTh.CodeFont), s.FontSize(11.5), s.FontWeight(s.Weight(500)),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
						return codeInkOf(cur).Alpha(0.56)
					})),
				).Unselectable()
				ui.Spacer()
				renderActions("hdr-")
			})
			ui.Show(func() bool {
				return readProf().Params.CodeStyle != markdownstyle.CodeBorderless
			}, func() {
				ui.Box().Style(
					s.Width(s.Fill), s.Height(1),
					s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
						_, surf := readSurface(cur)
						return surf.HeaderDivider
					})),
				)
			})
		})

		ui.Show(func() bool { return !showHeaderMemo.Get() }, func() {
			ui.Row().Key("mdcode-float-"+copyKey).Style(
				s.Position(s.Absolute), s.Top(6), s.Right(8), s.ZIndex(8),
				s.Align(s.Center), s.Padding(2, 4), s.Radius(6),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					_, surf := readSurface(cur)
					op := float32(0.58)
					if hoveredSig.Get() {
						op = 1
					}
					return s.Of(s.Background(surf.Background.Alpha(0.88)), s.Opacity(op))
				}),
			).Children(func() {
				renderActions("flt-")
			})
		})

		ui.Box().Style(
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr {
				pad := readProf().CodePadding
				padV := max(float32(6), pad-2)
				return s.Padding(padV, pad, padV, pad)
			}),
		).Children(func() {
			effSize := codeSize
			if a.app.Prefs.CodeFontSize == 0 && initP.SkinCodeSize > 0 {
				effSize = initP.SkinCodeSize
			}
			bodyEl := b.BodyWithPadding(effSize, 0, 0, 0, 0)
			if letterSpacing != 0 {
				bodyEl.Style(s.LetterSpacing(letterSpacing))
			} else if a.app.Prefs.CodeLetterSpacing == 0 && initP.SkinCodeTrackingEm != 0 {
				bodyEl.Style(s.LetterSpacing(initP.SkinCodeTrackingEm))
			}
		})
	})
}

func (a *view) buildPluginCodeBlockReq(b *markdown.CodeBlockView, msgID int, sessionID, paneID, code string) stateplugins.CodeBlockReq {
	srcLine := b.SourceLine()
	blockID := fmt.Sprintf("%d:%d", msgID, srcLine)
	if paneID != "" {
		blockID = fmt.Sprintf("%s:%d:%d", paneID, msgID, srcLine)
	}
	popout, windowID, newWV := state.ResolveSessionWebViewTarget(a.app, nil)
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
	if b == nil || strings.TrimSpace(b.Language) == "" || a == nil || a.host.MatchCodeBlock == nil || a.host.BuildCodeBlock == nil {
		return false
	}
	req := a.buildPluginCodeBlockReq(b, msgID, sessionID, paneID, code)
	if !a.host.MatchCodeBlock(req) {
		return false
	}
	rendered := false
	ui.Column().Key("plugin-codeblock-"+req.BlockID).Style(s.Width(s.Fill), s.Margin(3, 0)).Children(func() {
		rendered = a.host.BuildCodeBlock(req)
	})
	if rendered && a.host.OnPluginCodeBlockRendered != nil {
		a.host.OnPluginCodeBlockRendered(paneID, req.BlockID)
	}
	return rendered
}
