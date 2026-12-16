// chat_markdown.go 负责代码主题预设、语法高亮配色与正文/气泡/思考区 Markdown 主题缓存。
package markdown

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/engines/markdown/diagram"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/theme"
)

// plumeMarkdownTheme 提供气泡、思考区、文件预览和助手回复共用的基础主题。
func plumeMarkdownTheme(
	p theme.Palette,
	uiFont, codeFont string,
	bodyFontSize, codeFontSize, codeLineHeight float32,
	lightThemeID, darkThemeID string,
	inline codetheme.InlineSpec,
	inlineCodeBorder bool,
) *markdown.Theme {
	if bodyFontSize <= 0 {
		bodyFontSize = 14
	}
	if codeFontSize <= 0 {
		codeFontSize = 13
	}
	if codeLineHeight < 1.0 || codeLineHeight > 3.0 {
		codeLineHeight = 1.6
	}
	strong, strongWeight := p.Shell.Mix(p.Ink, 0.95), 600
	// macOS 的苹方 / SF Pro 有真 500，配满色不发肥；其他平台用 600。
	if runtime.GOOS == "darwin" {
		strong, strongWeight = p.Ink, 500
	}

	d := p.DarkMix
	fallbackCodeBg := p.CodeBg
	if fallbackCodeBg.A == 0 {
		fallbackCodeBg = p.Shell.Mix(s.RGB(0, 0, 0), kit.LerpFloat32(0.04, 0.18, d))
	}
	lightSpec := codetheme.FindLight(lightThemeID)
	darkSpec := codetheme.FindDark(darkThemeID)
	codeColors := codetheme.SyntaxColors(p, fallbackCodeBg, lightThemeID, darkThemeID)
	inlineCodeBg, inlineCodeFg := codetheme.ResolveInlineColors(p, fallbackCodeBg, lightSpec, darkSpec, inline)
	// 默认继承主题的 fallbackCodeBg 已取自下沉过的 p.CodeBg（浅 4% / 深 18%），不可二次混黑；
	// 独立底色代码主题按 Electron markdown.css 同比例往黑色沉一档。
	sunkLightBg, sunkDarkBg := fallbackCodeBg, fallbackCodeBg
	if !lightSpec.Inherit {
		sunkLightBg = theme.ParseHexOr(lightSpec.Background, fallbackCodeBg).Mix(s.RGB(0, 0, 0), 0.04)
	}
	if !darkSpec.Inherit {
		sunkDarkBg = theme.ParseHexOr(darkSpec.Background, fallbackCodeBg).Mix(s.RGB(0, 0, 0), 0.18)
	}
	sunkCodeBg := codetheme.MixColor(sunkLightBg, sunkDarkBg, d)
	codeBlockBorder := codeColors.Text.Alpha(0.09)
	if inlineCodeBorder {
		// 行内代码描边开启时，柔和提升底色与代码框边界清晰度，避免浅色底变脏黑。
		inlineCodeBg = inlineCodeBg.Mix(p.Ink, kit.LerpFloat32(0.025, 0.04, d))
		codeBlockBorder = codeColors.Text.Alpha(0.15)
	}
	markBg := p.Warning.Alpha(kit.LerpFloat32(0.26, 0.32, d))

	const gap = 0.65
	th := &markdown.Theme{
		Font:                uiFont,
		CodeFont:            codeFont,
		FontSize:            bodyFontSize,
		LineHeight:          1.6,
		CodeLineHeight:      codeLineHeight,
		LetterSpacing:       0.012,
		Text:                p.Shell.Mix(p.Ink, 0.88),
		Muted:               p.InkMuted,
		Link:                p.Accent,
		Strong:              strong,
		StrongWeight:        strongWeight,
		Code:                inlineCodeFg,
		CodeBackground:      inlineCodeBg,
		CodeSize:            (codeFontSize * 0.88) / bodyFontSize,
		CodePaddingX:        5,
		CodeRadius:          5.5,
		BlockSpacing:        gap,
		ItemSpacing:         0.3333,
		ListIndent:          1.3333,
		QuoteBar:            p.LineSoft,
		QuoteText:           p.InkMuted,
		QuoteBarWidth:       2,
		Rule:                p.Ink.Alpha(0.20),
		CodeBlockBackground: sunkCodeBg,
		CodeBlockBorder:     codeBlockBorder,
		CodeBlockRadius:     p.RSM,
		CodeBlockPadding:    14 / bodyFontSize,
		CodeColors:          codeColors,
		TableBorder:         p.Line,
		TableHeader:         p.Card,
		TableCellPadding:    [2]float32{0.75, 0.4375},
		Mark:                markBg,
		Checkbox:            p.Ok,
		CheckboxBorder:      p.Line,
		CheckboxRadius:      p.RXS,
		TaskDone:            p.InkMuted,
		Kbd:                 p.Card,
		KbdBorder:           p.Line,
		KbdRadius:           p.RXS,
		FileLinkMaxWidth:    20,
		ImageRadius:         p.RSM,
	}

	sizes := [6]float32{1.33333, 1.2, 1.06667, 1, 1, 1}
	margins := [6]float32{0.65, 0.6, 0.55, 0.35, 0.35, 0.35}
	bottoms := [6]float32{0.05, 0.05, 0.05, 0, 0, 0}
	letterSpacings := [6]float32{-0.015, -0.012, -0.01, -0.005, -0.005, -0.005}
	for i := range th.Headings {
		th.Headings[i] = markdown.HeadingStyle{
			Size:          sizes[i],
			Weight:        600,
			LetterSpacing: letterSpacings[i],
			Color:         p.Ink,
			Top:           gap + margins[i]*sizes[i],
			Bottom:        gap + bottoms[i]*sizes[i],
		}
	}
	return th
}

// baseMarkdownTheme 按色板与排版偏好缓存基础主题，所有派生主题随它一起失效。
// 主题过渡期间将 darkMix 量化到 4 阶步进，大幅削减 Markdown 全文重排与语法高亮重建次数。
func (a *view) baseMarkdownTheme(p theme.Palette) *markdown.Theme {
	if p.Animating && !p.HasSkin {
		q := kit.QuantizedDarkMix(p.DarkMix)
		lightC := a.prefs.ContrastValueFor(false)
		darkC := a.prefs.ContrastValueFor(true)
		contrast := lightC + (darkC-lightC)*float64(q)
		base := a.prefs.CustomBaseColors()
		animKey := state.MdAnimPaletteKey{Q: q, Accent: p.Accent, Contrast: contrast, Base: base}
		if !a.composer.MdAnimPalValid || a.composer.MdAnimPalKey != animKey {
			a.composer.MdAnimPal = kit.MixPalette(
				kit.PlumePaletteWithColors(false, p.Accent, lightC, base),
				kit.PlumePaletteWithColors(true, p.Accent, darkC, base),
				q,
			)
			a.composer.MdAnimPalKey = animKey
			a.composer.MdAnimPalValid = true
		}
		p = a.composer.MdAnimPal
	}
	cs := a.prefs.CodeStyle()
	cs.Font = a.resolvedCodeFont()
	key := state.MdThemeKey{
		Palette:         p,
		UiFont:          a.prefs.UiFontStackFor(p.DarkMix >= 0.5),
		CodeFont:        cs.Font,
		FontSize:        a.prefs.FontSizeValue(),
		CodeFontSize:    float32(a.prefs.CodeFontSize),
		CodeLineHeight:  cs.LineHeight,
		CodeLightTheme:  cs.LightThemeID,
		CodeDarkTheme:   cs.DarkThemeID,
		InlineCode:      cs.InlineCode,
		InlineBorder:    cs.InlineCodeBorder,
		LetterSpacingEm: cs.LetterSpacingEm,
	}
	if a.composer.BaseMDTheme == nil || a.composer.MdThemeKey != key {
		a.composer.BaseMDTheme = plumeMarkdownTheme(
			p,
			key.UiFont, key.CodeFont,
			key.FontSize, cs.FontSize, key.CodeLineHeight,
			key.CodeLightTheme, key.CodeDarkTheme,
			key.InlineCode, cs.InlineCodeBorder,
		)
		a.composer.MdThemeKey = key
		a.composer.MdTheme = nil
		a.composer.BubbleMDTheme = nil
		a.composer.ThinkingMDTheme = nil
		a.composer.DocumentMDTheme = nil
	}
	return a.composer.BaseMDTheme
}

// replyMarkdownTheme 只在助手回复中放大章节留白，气泡、思考和文档各自从基础主题派生。
func (a *view) replyMarkdownTheme(p theme.Palette) *markdown.Theme {
	base := a.baseMarkdownTheme(p)
	if a.composer.MdTheme != nil {
		return a.composer.MdTheme
	}
	key := a.composer.MdThemeKey
	p = key.Palette
	th := *base
	th.LineHeight = 1.72
	th.LetterSpacing = 0
	th.Strong = p.Ink
	th.StrongWeight = int(theme.WeightSemibold)
	const referenceSize = 14.0
	th.BlockSpacing = theme.Space12 / referenceSize
	th.ItemSpacing = theme.Space6 / referenceSize
	th.ListIndent = 22 / referenceSize
	th.QuoteBarWidth = 1
	th.Rule = p.LineSoft
	th.TableCellPadding = [2]float32{1, theme.Space8 / referenceSize}

	// 默认随正文字号缩放，显式设置的代码字号仍按用户指定的逻辑像素显示。
	th.CodeSize = 0.86
	if key.CodeFontSize > 0 {
		th.CodeSize = a.prefs.CodeFontSizeValue() / th.FontSize
	}
	th.InlineCodeMargin = 0.22
	th.CodePaddingX = 5
	th.CodeRadius = 5.5
	if key.InlineCode.Mode == codetheme.InlineModeApp && !key.InlineBorder {
		if !p.HasSkin {
			th.CodeBackground = p.Ink.Alpha(theme.Lerp(0.04, 0.07, p.DarkMix))
		} else {
			th.CodeBackground = softenSkinInlineCodeBg(p, th.CodeBackground)
		}
	}

	sizes := [...]float32{20, 17.5, 15.5, 14.5, 14, 14}
	tops := [...]float32{28, 24, 20, 16, 16, 16}
	bottoms := [...]float32{10, 8, 6, 6, 6, 6}
	for i := range th.Headings {
		th.Headings[i] = markdown.HeadingStyle{
			Size:       sizes[i] / referenceSize,
			Weight:     th.StrongWeight,
			Color:      p.Ink,
			Top:        tops[i] / referenceSize,
			Bottom:     bottoms[i] / referenceSize,
			LineHeight: 1.4,
		}
	}
	a.composer.MdTheme = &th
	return &th
}

// bubbleMarkdownTheme 对齐旧 Plume .plume-user-bubble .markdown：继承气泡字号、紧行高（24/14）和满墨色。
func (a *view) bubbleMarkdownTheme(p theme.Palette) *markdown.Theme {
	base := a.baseMarkdownTheme(p)
	if a.composer.BubbleMDTheme != nil {
		return a.composer.BubbleMDTheme
	}
	th := *base
	th.FontSize = a.prefs.FontSizeValue()
	th.LineHeight = 24.0 / 14.0
	th.LetterSpacing = 0
	th.Text = p.Ink
	th.Strong = p.Ink
	a.composer.BubbleMDTheme = &th
	return a.composer.BubbleMDTheme
}

// thinkingMarkdownTheme 对齐 Electron ThinkingBlock 展开后的 Markdown（text-label 带 1.5 行高 + text-ink-faint）。
func (a *view) thinkingMarkdownTheme(p theme.Palette) *markdown.Theme {
	base := a.baseMarkdownTheme(p)
	if a.composer.ThinkingMDTheme != nil {
		return a.composer.ThinkingMDTheme
	}
	th := *base
	th.FontSize = a.prefs.FontSizeValue()
	th.LineHeight = 1.5
	th.Text = p.InkFaint
	th.Muted = p.InkFaint
	th.Strong = p.InkMuted
	th.QuoteText = p.InkFaint
	th.CodeSize = 0.86
	th.CodePaddingX = 5
	th.CodeRadius = 5.5
	th.InlineCodeMargin = 0.22
	th.CodeBackground = p.Ink.Alpha(theme.Lerp(0.035, 0.06, p.DarkMix))
	for i := range th.Headings {
		th.Headings[i].Color = p.InkMuted
	}
	a.composer.ThinkingMDTheme = &th
	return a.composer.ThinkingMDTheme
}

// softenSkinInlineCodeBg 收敛皮肤下偏重或冷灰的行内代码底色，兼容旧版已持久化的自定义皮肤副本。
func softenSkinInlineCodeBg(p theme.Palette, bg s.Color) s.Color {
	maxAlpha := theme.Lerp(0.06, 0.085, p.DarkMix)
	if !bg.IsSet() || bg.A == 0 {
		return p.Ink.Alpha(theme.Lerp(0.05, 0.075, p.DarkMix))
	}
	if bg.A < 255 {
		curAlpha := float32(bg.A) / 255.0
		if curAlpha <= maxAlpha {
			return bg
		}
		// 中性冷灰（R==G==B）叠在暖色或彩色底上易显脏灰，收敛到当前前景同色系。
		if bg.R == bg.G && bg.G == bg.B && (p.Ink.R != p.Ink.G || p.Ink.G != p.Ink.B) {
			return p.Ink.Alpha(maxAlpha)
		}
		return s.RGBA(bg.R, bg.G, bg.B, maxAlpha)
	}
	return p.Shell.Mix(bg, theme.Lerp(0.45, 0.60, p.DarkMix))
}

// documentMarkdownTheme 对齐 Electron .markdown.markdown-document 变体（供计划面板与计划卡正文使用）。
func (a *view) documentMarkdownTheme(p theme.Palette) *markdown.Theme {
	base := a.baseMarkdownTheme(p)
	if a.composer.DocumentMDTheme != nil {
		return a.composer.DocumentMDTheme
	}
	const gap = 0.65
	th := *base
	th.LineHeight = 1.625
	th.Text = p.Shell.Mix(p.Ink, 0.90)
	th.StrongWeight = 600
	th.Strong = p.Ink
	th.ItemSpacing = 0.25
	th.ListIndent = 1.25
	th.QuoteBar = th.Text.Alpha(0.35)
	th.QuoteText = th.Text
	th.CodeSize = 0.86
	th.CodePaddingX = 5
	th.CodeRadius = 5.5
	th.InlineCodeMargin = 0.22
	th.CodeBackground = p.Ink.Alpha(theme.Lerp(0.05, 0.075, p.DarkMix))

	sizes := [6]float32{1.42857, 1.28571, 1.14286, 1, 1, 1}
	tops := [6]float32{0.55, 0.6, 0.68, 0.78, 0.78, 0.78}
	for i := range th.Headings {
		th.Headings[i].Size = sizes[i]
		th.Headings[i].LineHeight = 1.3
		th.Headings[i].Top = gap + tops[i]*sizes[i]
		th.Headings[i].Bottom = gap
	}
	a.composer.DocumentMDTheme = &th
	return a.composer.DocumentMDTheme
}

// buildDocumentMarkdown 以静态文档模式（无流式逐字揭示）渲染完整 Markdown 内容，供窄屏计划审批卡正文等处复用。
func (a *view) buildDocumentMarkdown(key, text, docDir string) {
	pal := theme.Reader()
	curP := pal.Peek()
	wrap := ui.Box().Key(key).Style(s.Width(s.Fill)).Selectable()
	initTheme := a.documentMarkdownTheme(curP)
	opts := &markdown.Options{
		Theme:          func() *markdown.Theme { return initTheme },
		WrapCode:       true,
		ShareSelection: true,
	}
	if theme.IsBound() {
		opts.Theme = func() *markdown.Theme {
			_ = a.signals.Watch(kit.DomainSettings)
			return a.documentMarkdownTheme(pal.Get())
		}
	}
	a.configureDocumentMarkdownOptions(opts, curP, docDir, text)
	wrap.Children(func() {
		markdown.View(text, opts).Key(key + "-md")
	})
}

func quantizeChannel(v uint8) uint8 {
	if v == 255 {
		return 255
	}
	q := ((int(v) + 4) / 8) * 8
	if q > 255 {
		return 255
	}
	return uint8(q)
}

func inlineMathTargetColor(p theme.Palette, kind OptionKind) s.Color {
	col := p.Ink
	if kind == KindThinking {
		col = p.InkFaint
	}
	// 明暗过渡中间帧量化色阶，避免 60fps 逐帧插值撑爆 SVG 缓存；稳态保留精确色值。
	if p.DarkMix > 0.01 && p.DarkMix < 0.99 {
		col = s.RGBA(quantizeChannel(col.R), quantizeChannel(col.G), quantizeChannel(col.B), float32(quantizeChannel(col.A))/255.0)
	}
	return col
}

func cssRGBA(col s.Color) string {
	if col.A == 255 {
		return fmt.Sprintf("rgb(%d,%d,%d)", col.R, col.G, col.B)
	}
	a := math.Round(float64(col.A)/255.0*100) / 100
	str := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", a), "0"), ".")
	if str == "" {
		str = "0"
	}
	return fmt.Sprintf("rgba(%d,%d,%d,%s)", col.R, col.G, col.B, str)
}

const inlineMathCacheCap = 400

type inlineMathSVGEntry struct {
	svg  *ui.SVG
	tick atomic.Int64
}

type inlineMathCache struct {
	items sync.Map
	count atomic.Int32
	clock atomic.Int64
}

var coloredInlineMathCache = &inlineMathCache{}

func (c *inlineMathCache) get(key string) (*ui.SVG, bool) {
	if raw, ok := c.items.Load(key); ok {
		entry := raw.(*inlineMathSVGEntry)
		entry.tick.Store(c.clock.Add(1))
		return entry.svg, true
	}
	return nil, false
}

func (c *inlineMathCache) put(key string, svg *ui.SVG) {
	if svg == nil {
		return
	}
	entry := &inlineMathSVGEntry{svg: svg}
	entry.tick.Store(c.clock.Add(1))
	if _, loaded := c.items.LoadOrStore(key, entry); !loaded {
		if c.count.Add(1) > inlineMathCacheCap {
			cutoff := c.clock.Load() - inlineMathCacheCap/2
			c.items.Range(func(k, v any) bool {
				if v.(*inlineMathSVGEntry).tick.Load() <= cutoff {
					if _, removed := c.items.LoadAndDelete(k); removed {
						c.count.Add(-1)
					}
				}
				return true
			})
		}
		return
	}
	c.items.Store(key, entry)
}

func coloredInlineMathSVG(tex, rawSVG string, fallback *ui.SVG, size float32, col s.Color) *ui.SVG {
	if rawSVG == "" || !strings.Contains(rawSVG, "currentColor") {
		return fallback
	}
	key := fmt.Sprintf("%s|%.1f|%02x%02x%02x%02x", tex, size, col.R, col.G, col.B, col.A)
	if cached, ok := coloredInlineMathCache.get(key); ok {
		return cached
	}
	parsed, err := ui.ParseSVG([]byte(strings.ReplaceAll(rawSVG, "currentColor", cssRGBA(col))))
	if err != nil || parsed == nil {
		return fallback
	}
	coloredInlineMathCache.put(key, parsed)
	return parsed
}

func buildCenteredHScroll(key string, marginV, padV, padH float32, child func()) {
	sc := ui.ScrollView()
	if key != "" {
		sc.Key(key)
	}
	attrs := []s.Attr{s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Width(s.Fill), s.Padding(padV, padH)}
	if marginV > 0 {
		attrs = append(attrs, s.Margin(marginV, 0))
	}
	sc.Style(attrs...)
	overX := layout.AttachNativeHorizontalPhysics(sc, nil, layout.NativeScrollHorizontalOptions{})
	sc.Children(func() {
		ui.Row().Style(
			s.MinWidth(s.Percent(100)), s.Justify(s.Center), s.Align(s.Center),
			ui.LivePose(func() s.Transform {
				if ox := overX.Get(); ox != 0 {
					return s.Transform{X: -ox}
				}
				return s.Transform{}
			}),
		).Children(child)
	})
}

func (a *view) buildDisplayMathBlock(tex string, pal ui.Reader[theme.Palette], kind OptionKind) {
	if pal == nil {
		pal = theme.Reader()
	}
	fontSize := a.prefs.FontSizeValue()
	if fontSize <= 0 {
		fontSize = theme.FontTitle
	}
	res, err := diagram.RenderMath(tex, true, fontSize*1.06)
	if err != nil || res.SVG == nil {
		buildCenteredHScroll("", 0, 2, 0, func() {
			ui.Text(tex).Style(
				s.Font("monospace"), s.FontSize(theme.FontSmall),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				s.NoWrap(true),
			).Selectable()
		})
		return
	}
	buildCenteredHScroll("", 0, 2, 0, func() {
		ui.Image(res.SVG).Fit(ui.Contain).Style(
			s.Width(res.Width), s.Height(res.Height), s.NoShrink(true),
			s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
				if kind == KindThinking {
					return cur.InkFaint
				}
				return cur.Ink
			})),
		)
	})
}

func findOwnerMessage(view *state.SessionView, msgID int) *state.ChatMessage {
	if view == nil {
		return nil
	}
	for _, m := range view.Messages {
		if m != nil && m.Id == msgID {
			return m
		}
	}
	return nil
}
