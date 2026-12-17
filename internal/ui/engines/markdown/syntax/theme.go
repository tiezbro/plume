// theme.go 定义独立离线 Markdown 语法默认色板与排版主题（含 GitHub Alerts 10 处标准色值）。
// 本包严格保持零本仓依赖以维持独立排版引擎边界，按需求 #015 E1 列入 U2 离线默认语法色板白名单。
package syntax

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Theme is how Markdown looks: fonts, colors and spacing for each kind
// of block and inline. What it leaves zero takes the value of
// DefaultTheme for the window's theme, so that a theme sets only what it
// changes:
//
//	app.md.Theme = &markdown.Theme{Link: ui.Hex("#7c3aed"), CodeFont: "JetBrains Mono"}
//
// Lengths in ems are times the FontSize.
type Theme struct {
	// FontSize is the size of body text in DIPs: the window theme's
	// FontSize when zero.
	FontSize float32
	// Font is the family of text, the window theme's when empty, and
	// CodeFont that of code, the system's monospaced font when empty.
	Font, CodeFont string
	// LineHeight is how many times its font's line height a line of text
	// is: 1.5 by default, and CodeLineHeight that of code, 1.4.
	LineHeight, CodeLineHeight float32
	// LetterSpacing is the extra space between characters of body text, in
	// ems: 0 leaves the font's default tracking.
	LetterSpacing float32

	// Text colors text, Muted what is secondary (list markers, quotes,
	// a code block's language, footnotes), Link links, and Strong strong
	// text, the Text color when zero by default.
	Text, Muted, Link, Strong Color
	// StrongWeight is the weight of strong text: 600.
	StrongWeight int
	// LinkWeight is the smallest weight of link text, so links stand out
	// among prose without lifting strong text down to it: 0 for no floor.
	LinkWeight int
	// LinkUnderline is the opacity of links' resting underline: 0.4. It
	// turns solid while hovered; a negative value disables it.
	LinkUnderline float32
	// LinkUnderlineHoverOnly 为真且 LinkUnderline >= 0 时，链接静息态隐藏下划线，仅在悬停或聚焦时显示。
	LinkUnderlineHoverOnly bool
	// Deleted colors struck text: Muted by default.
	Deleted Color

	// Code colors code spans, with CodeBackground behind them; CodeSize is
	// their size in ems: 0.875.
	Code, CodeBackground Color
	CodeSize             float32
	// CodePaddingX sets horizontal padding inside inline code backgrounds in DIPs (default 0 uses MyGo's small auto overhang).
	CodePaddingX float32
	// InlineCodeMargin 是行内代码底色与相邻正文的间距（em），零值沿用紧排。
	InlineCodeMargin float32
	// CodeRadius sets inline code corner radius in DIPs; zero falls back to max(3, size/4).
	CodeRadius float32
	// HideCodeBackground 为真时跳过行内代码背景绘制，防止 Resolve 将零值 CodeBackground 回退至默认底色。
	HideCodeBackground bool
	// CodeRadiusExplicit 为真时允许 CodeRadius == 0 精确呈现直角，不回退至默认圆角。
	CodeRadiusExplicit bool
	// InlineCodeInheritBold 为真时粗体与标题中的行内代码继承加粗字重。
	InlineCodeInheritBold bool
	// Kbd colors the background of <kbd> keys in the prose font. Its
	// padding is in DIPs, and its radius follows the window theme.
	// KbdBorder draws a 1px keycap outline with a 2px bottom edge when set.
	Kbd, KbdBorder         Color
	KbdRadius, KbdPaddingX float32
	// FileLinkMaxWidth caps visible file chip width in ems before ellipsizing the filename while preserving line suffix.
	FileLinkMaxWidth float32

	// BlockSpacing is the space between blocks, in ems: 0.75. ItemSpacing
	// is that between the items of a tight list: 0.25.
	BlockSpacing, ItemSpacing float32
	// Headings are the styles of headings of levels 1 to 6.
	Headings [6]HeadingStyle
	// ListIndent is how far list items are from their list's edge, their
	// markers in that room, in ems: 1.6.
	ListIndent float32

	// QuoteBar colors the bar along block quotes, QuoteBarWidth DIPs
	// wide (3), and QuoteText their text.
	QuoteBar, QuoteText Color
	QuoteBarWidth       float32
	// Alerts color the bar, icon and title of GitHub's alerts, by kind:
	// Note, Tip, Important, Warning and Caution, GitHub's colors by
	// default, in light or dark as the window theme is.
	Alerts [5]Color

	// Rule colors thematic breaks and the rules of headings.
	Rule Color
	// HideRule 为真时隐藏分割线与标题下横线，避免零值 Rule 回退默认线色。
	HideRule bool

	// CodeBlockBackground and CodeBlockBorder color code blocks, with
	// corners of CodeBlockRadius DIPs (the window theme's Radius plus 2)
	// and CodeBlockPadding ems of room inside (0.85). CodeColors colors
	// their code's tokens: editor.DefaultTheme's colors when nil.
	CodeBlockBackground, CodeBlockBorder Color
	CodeBlockRadius, CodeBlockPadding    float32
	CodeColors                           *editor.Theme
	// CodeWrapSet 为真时以 CodeWrap 覆盖 Options.WrapCode，支持切主题时原地切换代码块折行。
	CodeWrapSet bool
	CodeWrap    bool

	// TableBorder colors a table's lines, TableHeader the background of
	// its header row, and TableStripe that of every other row (none by
	// default). TableCellPadding is the room in cells, in ems: 0.6 across
	// and 0.4 down. TableMaxColumn is how wide a column grows before its
	// cells wrap, in ems: 24.
	TableBorder, TableHeader, TableStripe Color
	TableCellPadding                      [2]float32
	TableMaxColumn                        float32

	// Mark is the background of text marked with <mark>.
	Mark Color
	// Checkbox colors checked task boxes; CheckboxBorder colors unchecked
	// ones. Sizes and border widths are in DIPs. TaskDone colors completed
	// task text.
	Checkbox, CheckboxBorder, TaskDone Color
	CheckboxSize, CheckboxBorderWidth  float32
	CheckboxRadius                     float32
	// ImageRadius sets the corner radius of block images in DIPs (default 8).
	ImageRadius float32
}

// Color is a color of ui.
type Color = style.Color

// HeadingStyle is how headings of one level look.
type HeadingStyle struct {
	// Size is their size in ems, and Weight their weight.
	Size   float32
	Weight int
	// Color colors them: Theme.Text when zero.
	Color Color
	// Top and Bottom are the room above and below them in ems, which
	// replaces Theme.BlockSpacing around them.
	Top, Bottom float32
	// LetterSpacing is the extra space between characters of the heading,
	// in ems of the heading's font size: 0 inherits Theme.LetterSpacing.
	LetterSpacing float32
	// LineHeight is the height of heading lines as a multiple of their
	// size: the document's LineHeight when zero.
	LineHeight float32
	// Rule draws a line below them, as GitHub does below headings of
	// levels 1 and 2.
	Rule bool
}

// DefaultTheme returns the Markdown theme of a window's theme: its font
// and colors, a code span tinted with its text color, code colored as the
// code editor colors it, and the spacing of the chat apps.
func DefaultTheme(t *ui.Theme) *Theme {
	sp := style.Palette
	th := &Theme{
		FontSize:            t.FontSize,
		Font:                t.Font,
		CodeFont:            "monospace",
		LineHeight:          1.5,
		CodeLineHeight:      1.4,
		Text:                sp.Text,
		Muted:               sp.TextMuted,
		Link:                sp.Accent,
		Strong:              sp.Text,
		StrongWeight:        600,
		Code:                sp.Text,
		CodeBackground:      sp.Text.Alpha(0.05),
		CodeSize:            0.86,
		CodePaddingX:        0,
		BlockSpacing:        0.75,
		ItemSpacing:         0.25,
		ListIndent:          1.6,
		QuoteBar:            sp.Border,
		QuoteText:           sp.TextMuted,
		QuoteBarWidth:       3,
		Alerts:              alertColors(t.Dark),
		Rule:                sp.Border,
		CodeBlockBackground: sp.Text.Alpha(0.04),
		CodeBlockBorder:     sp.Border,
		CodeBlockRadius:     t.Radius + 2,
		CodeBlockPadding:    0.85,
		CodeColors:          editor.DefaultTheme(t),
		TableBorder:         sp.Border,
		TableHeader:         sp.Text.Alpha(0.04),
		TableCellPadding:    [2]float32{0.6, 0.4},
		TableMaxColumn:      24,
		Mark:                style.RGBA(250, 204, 21, 0.35),
		Deleted:             sp.TextMuted,
		LinkUnderline:       0.4,
		Kbd:                 sp.Surface,
		KbdRadius:           t.Radius,
		KbdPaddingX:         5,
		Checkbox:            sp.Accent,
		CheckboxBorder:      sp.TextMuted,
		CheckboxSize:        13,
		CheckboxBorderWidth: 1,
		TaskDone:            sp.TextMuted,
		ImageRadius:         8,
	}
	if t.FontSize == 0 {
		th.FontSize = 14
	}
	sizes := [6]float32{1.6, 1.35, 1.15, 1, 0.95, 0.9}
	weights := [6]int{700, 650, 600, 600, 600, 600}
	lineHeights := [...]float32{1.25, 1.3, 1.35, 1.4, 1.4, 1.4}
	for i := range th.Headings {
		th.Headings[i] = HeadingStyle{Size: sizes[i], Weight: weights[i], Color: sp.Text, Top: 1.4, Bottom: 0.55, LineHeight: lineHeights[i]}
	}
	th.Headings[5].Color = sp.TextMuted
	return th
}

// resolve returns th with what it leaves zero taken from def.
// Resolve fills every zero field of th from def.
func Resolve(th *Theme, def *Theme) Theme {
	if th == nil {
		return *def
	}
	out := *th
	f := func(v *float32, d float32) {
		if *v == 0 {
			*v = d
		}
	}
	c := func(v *Color, d Color) {
		if *v == (Color{}) {
			*v = d
		}
	}
	s := func(v *string, d string) {
		if *v == "" {
			*v = d
		}
	}
	f(&out.FontSize, def.FontSize)
	s(&out.Font, def.Font)
	s(&out.CodeFont, def.CodeFont)
	f(&out.LineHeight, def.LineHeight)
	f(&out.CodeLineHeight, def.CodeLineHeight)
	f(&out.LetterSpacing, def.LetterSpacing)
	c(&out.Text, def.Text)
	c(&out.Muted, def.Muted)
	c(&out.Link, def.Link)
	c(&out.Strong, out.Text)
	if out.StrongWeight == 0 {
		out.StrongWeight = def.StrongWeight
	}
	c(&out.Code, out.Text)
	if out.HideCodeBackground {
		out.CodeBackground = Color{}
	} else {
		c(&out.CodeBackground, def.CodeBackground)
	}
	f(&out.CodeSize, def.CodeSize)
	f(&out.CodePaddingX, def.CodePaddingX)
	f(&out.InlineCodeMargin, def.InlineCodeMargin)
	if !out.CodeRadiusExplicit {
		f(&out.CodeRadius, def.CodeRadius)
	}
	c(&out.Kbd, out.CodeBackground)
	c(&out.KbdBorder, def.KbdBorder)
	f(&out.KbdRadius, def.KbdRadius)
	f(&out.KbdPaddingX, def.KbdPaddingX)
	f(&out.FileLinkMaxWidth, def.FileLinkMaxWidth)
	c(&out.Deleted, out.Muted)
	f(&out.LinkUnderline, def.LinkUnderline)
	f(&out.BlockSpacing, def.BlockSpacing)
	f(&out.ItemSpacing, def.ItemSpacing)
	for i := range out.Headings {
		h, d := &out.Headings[i], def.Headings[i]
		f(&h.Size, d.Size)
		if h.Weight == 0 {
			h.Weight = d.Weight
		}
		if i == 5 {
			c(&h.Color, out.Muted)
		} else {
			c(&h.Color, out.Text)
		}
		f(&h.Top, d.Top)
		f(&h.Bottom, d.Bottom)
		f(&h.LetterSpacing, d.LetterSpacing)
		f(&h.LineHeight, d.LineHeight)
	}
	f(&out.ListIndent, def.ListIndent)
	c(&out.QuoteBar, def.QuoteBar)
	c(&out.QuoteText, out.Muted)
	f(&out.QuoteBarWidth, def.QuoteBarWidth)
	for k := range out.Alerts {
		c(&out.Alerts[k], def.Alerts[k])
	}
	if out.HideRule {
		out.Rule = Color{}
	} else {
		c(&out.Rule, def.Rule)
	}
	c(&out.CodeBlockBackground, def.CodeBlockBackground)
	c(&out.CodeBlockBorder, def.CodeBlockBorder)
	f(&out.CodeBlockRadius, def.CodeBlockRadius)
	f(&out.CodeBlockPadding, def.CodeBlockPadding)
	if out.CodeColors == nil {
		out.CodeColors = def.CodeColors
	}
	c(&out.TableBorder, def.TableBorder)
	c(&out.TableHeader, def.TableHeader)
	f(&out.TableCellPadding[0], def.TableCellPadding[0])
	f(&out.TableCellPadding[1], def.TableCellPadding[1])
	f(&out.TableMaxColumn, def.TableMaxColumn)
	c(&out.Mark, def.Mark)
	c(&out.Checkbox, def.Checkbox)
	c(&out.CheckboxBorder, def.CheckboxBorder)
	f(&out.CheckboxSize, def.CheckboxSize)
	f(&out.CheckboxBorderWidth, def.CheckboxBorderWidth)
	f(&out.CheckboxRadius, def.CheckboxRadius)
	c(&out.TaskDone, def.TaskDone)
	f(&out.ImageRadius, def.ImageRadius)
	return out
}

// em returns v ems in DIPs.
// Em converts an em-scaled length into DIPs using the theme's body FontSize.
func (th *Theme) Em(v float32) float32 { return v * th.FontSize }

// alertColors 为 GitHub Primer 标准的五类警示块离线默认色（fg.accent、success、done、attention、danger）。
// 独立离线 Markdown 语法默认色板，保持零本仓依赖，按 #015 E1 列入 U2 白名单。
func alertColors(dark bool) [5]Color {
	if dark {
		return [5]Color{style.Hex("#4493f8"), style.Hex("#3fb950"), style.Hex("#ab7df8"), style.Hex("#d29922"), style.Hex("#f85149")}
	}
	return [5]Color{style.Hex("#0969da"), style.Hex("#1a7f37"), style.Hex("#8250df"), style.Hex("#9a6700"), style.Hex("#d1242f")}
}
