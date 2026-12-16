// cards.go 提供一体化命令行执行卡（ExecCard）、工具输出卡（OutputCard）与结构化代码框（CodeBox）。
package codeview

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/theme"
)

// ExecCardSpec 描述一体化命令行执行卡片（上半区命令高亮 + 下半区结果高亮，完整展开无内部滚动条）的全部参数。
type ExecCardSpec struct {
	Key         string
	Command     string
	Output      string
	HasOutput   bool
	IsError     bool
	Running     bool
	StatusText  string // 运行中计时文案或无输出/停止/取消语义文案
	StatusColor s.Color
	NoticeText  string // 额外终态提示（如后台任务状态）
	NoticeColor s.Color
	MaxRunes    int
	MaxHeight   float32
	FontFamily  string
	FontSize    float32
	CodeTheme   *editor.Theme
	CmdCopied   *ui.Signal[bool] // 可选外部命令已复制信号；nil 时组件内部托管
	OutCopied   *ui.Signal[bool] // 可选外部输出已复制信号；nil 时组件内部托管
	Reduced     bool
	Labels      Labels
}

// OutputCardSpec 描述独立工具输出卡片（如 ls / glob / grep / 通用输出）的参数。
type OutputCardSpec struct {
	Key        string
	Raw        string
	ToolHint   string
	Title      string // 可选覆盖顶栏标题；为空时按识别类型自动生成
	IsError    bool
	MaxRunes   int
	MaxHeight  float32
	FontFamily string
	FontSize   float32
	CodeTheme  *editor.Theme
	Copied     *ui.Signal[bool] // 可选外部已复制信号；nil 时组件内部托管
	Reduced    bool
	Labels     Labels
}

// CodeBoxSpec 描述独立命令框或 JSON 参数框（供审批卡与通用工具参数区复用）的参数。
type CodeBoxSpec struct {
	Key        string
	Title      string
	Raw        string
	IsShell    bool
	IsJSON     bool
	SoftFill   bool
	MaxHeight  float32
	FontFamily string
	FontSize   float32
	CodeTheme  *editor.Theme
	Copied     *ui.Signal[bool] // 可选外部已复制信号；nil 时组件内部托管
	Reduced    bool
	Labels     Labels
}

const (
	previewCommandLines = 6
	previewCommandChars = 480
	previewOutputLines  = 10
	previewOutputChars  = 720
	previewCodeBoxLines = 10
	previewCodeBoxChars = 640
)

// ExecCard 渲染一体化圆角细框命令行执行卡片：默认紧凑预览，超长时一键原地展开全部或收起，绝无内部滚动条。
func ExecCard(spec ExecCardSpec) ui.Element {
	r := theme.Reader()
	initP := r.Peek()
	lb := spec.Labels.resolved()
	size := spec.FontSize
	if size <= 0 {
		size = 12
	}
	card := ui.Column().Key(spec.Key + "-exec-card").Style(cardFrameStyle(r, spec.CodeTheme, false))
	cmdExpanded := ui.NewSignal(false)
	outExpanded := ui.NewSignal(false)

	card.Children(func() {
		if strings.TrimSpace(spec.Command) != "" {
			buildSectionBar(r, spec.Key+"-cmd", lb.Shell, "", false,
				spec.Command, lb.CopyCommand, lb.Copy, lb.Copied, spec.CmdCopied, spec.CodeTheme)
			renderSectionDivider(r)
			cmdSpans := TokenizeShell(spec.Command, spec.FontFamily, size, spec.CodeTheme, initP)
			previewCmd, cmdLines, cmdClipped := ClipSpansForPreview(cmdSpans, previewCommandLines, previewCommandChars, initP.InkFaint)
			ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12, 9, 12), s.Gap(7), s.Align(s.Start)).Children(func() {
				renderShellPromptMarker(r, spec.FontFamily, size, 1.48)
				renderLiveSpans(r, cmdSpans, previewCmd, cmdClipped, cmdExpanded, 1.48, true, func(cur theme.Palette) ([]ui.Span, []ui.Span) {
					full := TokenizeShell(spec.Command, spec.FontFamily, size, spec.CodeTheme, cur)
					prev, _, _ := ClipSpansForPreview(full, previewCommandLines, previewCommandChars, cur.InkFaint)
					return full, prev
				})
			})
			if cmdClipped {
				expandLabel := fmt.Sprintf(lb.ExpandAllFmt, cmdLines)
				BuildExpandToggleBar(spec.Key+"-cmd-toggle", func() string {
					if cmdExpanded.Get() {
						return lb.Collapse
					}
					return expandLabel
				}, cmdExpanded, true, spec.Reduced, func() {
					cmdExpanded.Set(!cmdExpanded.Peek())
				})
			}
		}

		hasBottom := spec.HasOutput || spec.Running || spec.StatusText != "" || spec.NoticeText != ""
		if !hasBottom {
			return
		}
		if strings.TrimSpace(spec.Command) != "" {
			renderSectionDivider(r)
		}
		if spec.NoticeText != "" {
			ui.Box().Style(s.Width(s.Fill), s.Padding(7, 12, 2, 12)).Children(func() {
				ui.Text(spec.NoticeText).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					if spec.NoticeColor.IsSet() && spec.NoticeColor.A > 0 {
						return spec.NoticeColor
					}
					return cur.InkMuted
				})))
			})
		}
		if spec.HasOutput {
			fmtOut := FormatOutput(spec.Output, "", spec.IsError, spec.MaxRunes, lb.TruncatedNotice, spec.FontFamily, size, spec.CodeTheme, initP)
			secTitle := lb.Result
			if spec.IsError {
				secTitle = lb.Error
			} else if fmtOut.KindTag != "" {
				secTitle = lb.Result + " · " + strings.ToUpper(fmtOut.KindTag)
			}
			meta := formatCountMeta(fmtOut, lb)
			buildSectionBar(r, spec.Key+"-out", secTitle, meta, spec.IsError,
				spec.Output, lb.CopyOutput, lb.Copy, lb.Copied, spec.OutCopied, spec.CodeTheme)
			renderExpandableSpans(r, spec.Key+"-out", fmtOut, lb, previewOutputLines, previewOutputChars, outExpanded, spec.Reduced, func(cur theme.Palette) []ui.Span {
				return FormatOutput(spec.Output, "", spec.IsError, spec.MaxRunes, lb.TruncatedNotice, spec.FontFamily, size, spec.CodeTheme, cur).Spans
			})
		}
		if spec.StatusText != "" {
			ui.Box().Style(s.Width(s.Fill), s.Padding(7, 12, 8, 12)).Children(func() {
				ui.Text(spec.StatusText).Style(s.FontSize(12), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					if spec.StatusColor.IsSet() && spec.StatusColor.A > 0 {
						return spec.StatusColor
					}
					return cur.InkFaint
				})), s.FontFeatures("tnum"))
			})
		}
	})
	return card
}

// OutputCard 渲染独立圆角细框工具输出卡片：默认紧凑预览，超长时支持一键原地展开全部或收起，无内部滚动条。
func OutputCard(spec OutputCardSpec) ui.Element {
	r := theme.Reader()
	initP := r.Peek()
	lb := spec.Labels.resolved()
	size := spec.FontSize
	if size <= 0 {
		size = 12
	}
	fmtOut := FormatOutput(spec.Raw, spec.ToolHint, spec.IsError, spec.MaxRunes, lb.TruncatedNotice, spec.FontFamily, size, spec.CodeTheme, initP)
	title := spec.Title
	if title == "" {
		title = outputTitleFor(fmtOut, lb)
	}
	meta := formatCountMeta(fmtOut, lb)

	card := ui.Column().Key(spec.Key + "-out-card").Style(cardFrameStyle(r, spec.CodeTheme, false))
	expanded := ui.NewSignal(false)

	card.Children(func() {
		buildSectionBar(r, spec.Key+"-hdr", title, meta, spec.IsError,
			spec.Raw, lb.CopyOutput, lb.Copy, lb.Copied, spec.Copied, spec.CodeTheme)
		renderSectionDivider(r)
		renderExpandableSpans(r, spec.Key+"-body", fmtOut, lb, previewOutputLines, previewOutputChars, expanded, spec.Reduced, func(cur theme.Palette) []ui.Span {
			return FormatOutput(spec.Raw, spec.ToolHint, spec.IsError, spec.MaxRunes, lb.TruncatedNotice, spec.FontFamily, size, spec.CodeTheme, cur).Spans
		})
	})
	return card
}

// CodeBox 渲染独立的结构化命令框或 JSON 参数框（默认紧凑预览，超长一键展开/收起，无内部滚动条）。
func CodeBox(spec CodeBoxSpec) ui.Element {
	r := theme.Reader()
	initP := r.Peek()
	lb := spec.Labels.resolved()
	size := spec.FontSize
	if size <= 0 {
		size = 12
	}
	src := strings.TrimSpace(spec.Raw)
	if spec.IsJSON {
		if pretty, ok := PrettyJSON([]byte(src)); ok {
			src = pretty
		}
	}
	title := spec.Title
	if title == "" {
		switch {
		case spec.IsShell:
			title = lb.Shell
		case spec.IsJSON:
			title = lb.JSON
		}
	}
	buildSpans := func(cur theme.Palette) []ui.Span {
		switch {
		case spec.IsShell:
			return TokenizeShell(src, spec.FontFamily, size, spec.CodeTheme, cur)
		case spec.IsJSON:
			return TokenizeJSON(src, spec.FontFamily, size, spec.CodeTheme, cur)
		default:
			return []ui.Span{{Text: src, Style: s.Of(s.Font(spec.FontFamily), s.FontSize(size), s.TextColor(codeInkOf(spec.CodeTheme, cur)))}}
		}
	}

	card := ui.Column().Key(spec.Key + "-codebox").Style(cardFrameStyle(r, spec.CodeTheme, spec.SoftFill))
	expanded := ui.NewSignal(false)
	spans := buildSpans(initP)
	previewSpans, totalLines, clipped := ClipSpansForPreview(spans, previewCodeBoxLines, previewCodeBoxChars, initP.InkFaint)
	rebuildSpans := func(cur theme.Palette) ([]ui.Span, []ui.Span) {
		full := buildSpans(cur)
		prev, _, _ := ClipSpansForPreview(full, previewCodeBoxLines, previewCodeBoxChars, cur.InkFaint)
		return full, prev
	}
	copyLabel := lb.Copy
	if spec.IsShell {
		copyLabel = lb.CopyCommand
	}
	renderCodeBody := func(padTop, padRight, padBottom, padLeft, gap, lh float32) {
		if spec.IsShell {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(padTop, padRight, padBottom, padLeft), s.Gap(gap), s.Align(s.Start)).Children(func() {
				renderShellPromptMarker(r, spec.FontFamily, size, lh)
				renderLiveSpans(r, spans, previewSpans, clipped, expanded, lh, true, rebuildSpans)
			})
			return
		}
		ui.Box().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(padTop, padRight, padBottom, padLeft)).Children(func() {
			renderLiveSpans(r, spans, previewSpans, clipped, expanded, lh, false, rebuildSpans)
		})
	}
	renderToggle := func() {
		if !clipped {
			return
		}
		expandLabel := fmt.Sprintf(lb.ExpandAllFmt, totalLines)
		BuildExpandToggleBar(spec.Key+"-toggle", func() string {
			if expanded.Get() {
				return lb.Collapse
			}
			return expandLabel
		}, expanded, true, spec.Reduced, func() { expanded.Set(!expanded.Peek()) })
	}
	if spec.SoftFill {
		// 嵌入式轻量代码框（如审批弹窗命令/JSON 区）：省略冗余标题栏以保持紧凑高度，悬停或已复制时在右上角展示轻量复制图标。
		hovered := ui.NewSignal(false)
		copied := spec.Copied
		if copied == nil {
			copied = ui.NewSignal(false)
		}
		card.OnHover(func(in bool) { hovered.Set(in) })
		card.Children(func() {
			renderCodeBody(7, 30, 7, 10, 6, 1.45)
			ui.Show(func() bool { return hovered.Get() || copied.Get() }, func() {
				btn, _ := action.CopyButton(action.CopySpec{
					Key:      spec.Key + "-copy",
					Label:    copyLabel,
					Text:     func() string { return src },
					Copied:   copied,
					Size:     22,
					IconSize: 12,
					Radius:   initP.RSM,
				})
				btn.Style(s.Position(s.Absolute), s.Top(5), s.Right(5))
			})
			renderToggle()
		})
		return card
	}
	card.Children(func() {
		buildSectionBar(r, spec.Key+"-hdr", title, "", false, src, copyLabel, lb.Copy, lb.Copied, spec.Copied, spec.CodeTheme)
		renderSectionDivider(r)
		renderCodeBody(8, 12, 9, 12, 7, 1.48)
		renderToggle()
	})
	return card
}

func renderShellPromptMarker(r ui.Reader[theme.Palette], fontFamily string, size, lh float32) {
	ui.Text("$").Style(
		s.Font(fontFamily),
		s.FontSize(size),
		s.LineHeight(lh),
		s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
		s.NoShrink(true),
	).Unselectable()
}

func renderExpandableSpans(
	r ui.Reader[theme.Palette],
	key string, fmtOut FormattedOutput, lb Labels, maxLines, maxChars int,
	expanded *ui.Signal[bool], reduced bool, rebuildFull func(cur theme.Palette) []ui.Span,
) {
	initP := r.Peek()
	preview, totalLines, clipped := ClipSpansForPreview(fmtOut.Spans, maxLines, maxChars, initP.InkFaint)
	ui.Box().Style(s.Width(s.Fill), s.Padding(8, 14, 10, 12)).Children(func() {
		renderLiveSpans(r, fmtOut.Spans, preview, clipped, expanded, 1.5, false, func(cur theme.Palette) ([]ui.Span, []ui.Span) {
			full := rebuildFull(cur)
			prev, _, _ := ClipSpansForPreview(full, maxLines, maxChars, cur.InkFaint)
			return full, prev
		})
	})
	if clipped {
		count := fmtOut.LineCount
		if count <= 0 {
			count = totalLines
		}
		expandLabel := fmt.Sprintf(lb.ExpandAllFmt, count)
		if fmtOut.Kind == KindDirectory {
			expandLabel = fmt.Sprintf(lb.ExpandAllItemsFmt, count)
		}
		BuildExpandToggleBar(key+"-toggle", func() string {
			if expanded.Get() {
				return lb.Collapse
			}
			return expandLabel
		}, expanded, true, reduced, func() {
			expanded.Set(!expanded.Peek())
		})
	}
}

func outputTitleFor(f FormattedOutput, lb Labels) string {
	switch f.Kind {
	case KindError:
		return lb.Error
	case KindJSON:
		return strings.ToUpper(lb.JSON)
	case KindDirectory:
		return lb.Directory
	case KindGrep:
		return lb.Matches
	case KindCode:
		if f.KindTag != "" {
			return f.KindTag
		}
		return lb.Output
	default:
		return lb.Output
	}
}

func formatCountMeta(f FormattedOutput, lb Labels) string {
	if f.LineCount <= 1 {
		return ""
	}
	if f.Kind == KindDirectory {
		return fmt.Sprintf(lb.ItemsFmt, f.LineCount)
	}
	return fmt.Sprintf(lb.LinesFmt, f.LineCount)
}
