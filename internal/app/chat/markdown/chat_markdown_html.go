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
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// buildMarkdownDetails 对单个或跨空行合并闭合的 <details>...</details> HTMLBlock 渲染轻量折叠卡片
// （对齐 Electron Disclosure variant="framed"）。未闭合片段返回 false 交由默认渲染。
func (a *view) buildMarkdownDetails(d *parser.Document, blockIdx int, opts *markdown.Options, msgID int, sessionID, paneID string) bool {
	b := d.Block(blockIdx)
	raw := markdown.CurrentHTMLBlockSource()
	if raw == "" {
		raw = strings.TrimRight(d.Lines(blockIdx), "\n")
	}
	summary, body, defaultOpen, ok := ParseDetailsHTML(raw)
	if !ok {
		return false
	}
	c := ui.Current()
	pal := theme.Reader()
	readRed := func() bool { return a.app.ReduceMotion() || theme.ReducedOf(pal)() }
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
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.BorderColor(cur.LineSoft))
		}),
	)
	card.Children(func() {
		var getShrinking func() float32
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       "mddetails-hdr-" + detailsKey,
			Label:     headerLabelFn,
			Tone:      primitive.ToneBare,
			FillWidth: true,
			Padding:   s.Padding(8, 12),
			Gap:       6,
			Expanded:  open.Get,
			OnHover:   hovered.Set,
			OnClick: func() {
				next := !open.Peek()
				shrinking := float32(0)
				if !next && getShrinking != nil {
					shrinking = getShrinking()
				}
				if msgID > 0 {
					if view := a.resolveSessionView(sessionID); view != nil {
						now := time.Now()
						if cur := activeUICtx(c); cur != nil {
							now = cur.Now()
						}
						a.app.HoldTranscriptFor(a.app.WindowPopoutPane(), view, now, shrinking)
					}
				}
				open.Set(next)
			},
			Children: func(_ primitive.InteractiveState) {
				anim.RotatingChevron(open, 13, arrowCol.Get, 0, a.app.ReduceMotion())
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
			},
		})
		bodyShown := anim.PlumeCollapseDynamic("mddetails-body-"+detailsKey, open, readRed, func() {
			if body == "" {
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 12, 12, 12)).Children(func() {
				markdown.View(body, opts).Key("mddetails-md-" + detailsKey)
			})
		})
		getShrinking = func() float32 {
			if bodyShown != nil {
				return bodyShown.Peek()
			}
			return 0
		}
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

// ParseDetailsHTML 解析完整闭合的单个 <details>...</details> 源码块（含已合并的跨空行区间）。
func ParseDetailsHTML(raw string) (summary, body string, defaultOpen, ok bool) {
	parsed, ok := markdown.ParseHTMLDetails(raw)
	if !ok {
		return "", "", false, false
	}
	return parsed.Summary, strings.Trim(parsed.Body, "\r\n"), parsed.Open, true
}
