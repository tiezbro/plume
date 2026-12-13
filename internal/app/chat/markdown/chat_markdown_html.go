// chat_markdown_html.go 负责安全渲染 Markdown 内的 HTML <details> 折叠卡片与受控块级容器。
package markdown

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/state/anim"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// buildMarkdownDetails 对单块完整闭合的 <details>...</details> HTMLBlock 渲染轻量折叠卡片
// （对齐旧 Plume Disclosure variant="framed"）。被空行拆分成多块的片段返回 false 交由默认渲染。
func (a *view) buildMarkdownDetails(d *parser.Document, blockIdx int, opts *markdown.Options, msgID int, sessionID, paneID string) bool {
	controlCursor := theme.ControlCursor()

	b := d.Block(blockIdx)
	raw := strings.TrimRight(d.Lines(blockIdx), "\n")
	summary, body, defaultOpen, ok := ParseDetailsHTML(raw)
	if !ok {
		return false
	}
	c := ui.Current()
	pal := theme.Reader()
	readRed := func() bool { return a.ReduceMotion() || theme.ReducedOf(pal)() }
	defaultSummaryFn := func() string {
		if c != nil {
			return locales.In(c.Locale()).MarkdownDetailsDefaultSummary()
		}
		return locales.In("").MarkdownDetailsDefaultSummary()
	}
	headerLabelFn := func() string {
		if summary != "" {
			return summary
		}
		return defaultSummaryFn()
	}
	detailsKey := fmt.Sprintf("%d:%d", msgID, b.Start)
	if paneID != "" {
		detailsKey = fmt.Sprintf("%s:%d:%d", paneID, msgID, b.Start)
	}

	open := ui.NewSignal(defaultOpen)
	hovered := ui.NewSignal(false)
	arrowCol := anim.ChevronHoverColor(pal, hovered,
		func(cur theme.Palette) s.Color { return cur.InkFaint },
		func(cur theme.Palette) s.Color { return cur.InkMuted },
	)

	card := ui.Column().Key("mddetails-"+detailsKey).Style(
		s.Width(s.Fill), s.Margin(2, 0), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.LineSoft))
		}),
	)
	card.Children(func() {
		hdr := ui.ButtonBase().Key("mddetails-hdr-"+detailsKey).Style(
			s.Width(s.Fill), s.Padding(8, 12), s.Gap(6), s.Align(s.Center), s.Cursor(controlCursor),
		).Label(headerLabelFn).Expanded(open).OnHover(hovered.Set)
		hdr.Children(func() {
			anim.RotatingChevron(open, 13, arrowCol.Get, 0, a.ReduceMotion())
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				if summary != "" {
					markdown.View(summary, opts).Key("mddetails-summary-md-" + detailsKey)
				} else {
					ui.Text(defaultSummaryFn).Style(
						s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
				}
			})
		})
		bodyShown := anim.PlumeCollapseDynamic("mddetails-body-"+detailsKey, open, readRed, func() {
			if body == "" {
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 12, 12, 12)).Children(func() {
				markdown.View(body, opts).Key("mddetails-md-" + detailsKey)
			})
		})
		hdr.OnClick(func() {
			next := !open.Peek()
			shrinking := float32(0)
			if !next && bodyShown != nil {
				shrinking = bodyShown.Peek()
			}
			if msgID > 0 {
				if view := a.resolveSessionView(sessionID); view != nil {
					now := time.Now()
					if cur := activeUICtx(c); cur != nil {
						now = cur.Now()
					}
					a.HoldTranscriptFor(a.WindowPopoutPane(), view, now, shrinking)
				}
			}
			open.Set(next)
		})
	})
	return true
}

// buildMarkdownHTMLContainer renders a safe block-level HTML container as nested Markdown.
func (a *view) buildMarkdownHTMLContainer(d *parser.Document, blockIdx int, opts *markdown.Options) bool {
	raw := strings.TrimRight(d.Lines(blockIdx), "\n")
	container, ok := markdown.ParseHTMLContainer(raw)
	if !ok {
		return false
	}
	attrs := []s.Attr{s.Width(s.Fill)}
	switch container.Align {
	case markdown.HTMLAlignCenter:
		attrs = append(attrs, s.TextAlign(s.Center))
	case markdown.HTMLAlignRight:
		attrs = append(attrs, s.TextAlign(s.End))
	case markdown.HTMLAlignLeft:
		attrs = append(attrs, s.TextAlign(s.Start))
	}
	ui.Column().Style(attrs...).Children(func() {
		if strings.TrimSpace(container.Body) != "" {
			markdown.View(container.Body, opts).Key(fmt.Sprintf("mdhtml-%d", blockIdx))
		}
	})
	return true
}

// ParseDetailsHTML 仅解析完整闭合在同一 HTMLBlock 内的单个 <details>...</details> 块。
// 按 CommonMark Type 6 规则，中间含空行的 <details> 会被解析器拆成多个块，此类片段返回 ok=false。
func ParseDetailsHTML(raw string) (summary, body string, defaultOpen, ok bool) {
	parsed, ok := markdown.ParseHTMLDetails(raw)
	if !ok {
		return "", "", false, false
	}
	return parsed.Summary, strings.Trim(parsed.Body, "\r\n"), parsed.Open, true
}
