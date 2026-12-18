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
	"plume/internal/app/state/prefs"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/engines/markdown/diagram"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

// resolvedMarkdownProfile 非追踪读取当前生效的阅读排版 Profile，供构建期初始化与外部单测安全调用。
func (a *view) resolvedMarkdownProfile() markdownstyle.Profile {
	if markdownstyle.IsBound() {
		return markdownstyle.Peek()
	}
	if a == nil {
		return markdownstyle.DefaultProfile()
	}
	prof, _ := prefs.ResolveMarkdownStyleSnapshot(a.app.Prefs.MarkdownStyleSnapshot(), a.app.Appearance.View)
	return prof
}

// watchMarkdownProfile 在响应式追踪上下文（opts.Theme / Dynamic / Memo / Show）中订阅阅读排版 Profile。
func (a *view) watchMarkdownProfile() markdownstyle.Profile {
	if markdownstyle.IsBound() {
		return markdownstyle.Reader().Get()
	}
	return a.resolvedMarkdownProfile()
}

func applyInlineSurface(th *markdown.Theme, surf markdownstyle.InlineSurface, codeSize float32) {
	th.Code = surf.Foreground
	th.CodeBackground = surf.Background
	th.HideCodeBackground = surf.HideBackground
	th.CodePaddingX = surf.PaddingX
	th.CodeRadius = surf.Radius
	th.CodeRadiusExplicit = surf.RadiusExplicit
	th.InlineCodeMargin = surf.Margin
	th.InlineCodeInheritBold = surf.InheritBold
	if codeSize > 0 {
		th.CodeSize = codeSize
	}
}

func applyLinkUnderline(th *markdown.Theme, mode markdownstyle.LinkUnderlineMode) {
	switch mode {
	case markdownstyle.LinkUnderlineNever:
		th.LinkUnderline = -1
		th.LinkUnderlineHoverOnly = false
	case markdownstyle.LinkUnderlineAlways:
		th.LinkUnderline = 0.42
		th.LinkUnderlineHoverOnly = false
	default:
		th.LinkUnderline = 0.42
		th.LinkUnderlineHoverOnly = true
	}
}

func quoteBarColor(p theme.Palette, tone markdownstyle.QuoteTone) s.Color {
	if tone == markdownstyle.QuoteAccent {
		return p.Accent.Alpha(theme.Lerp(0.62, 0.72, p.DarkMix))
	}
	return p.LineSoft
}

// plumeMarkdownTheme 提供气泡、思考区、文件预览和助手回复共用的基础主题。
func plumeMarkdownTheme(
	p theme.Palette,
	uiFont, codeFont string,
	bodyFontSize, codeFontSize, codeLineHeight float32,
	lightThemeID, darkThemeID string,
	inline codetheme.InlineSpec,
	prof markdownstyle.Profile,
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
	rawInlineBg, rawInlineFg := codetheme.ResolveInlineColors(p, fallbackCodeBg, lightSpec, darkSpec, inline)
	inlineSurf := markdownstyle.ResolveInlineSurface(p, prof, rawInlineBg, rawInlineFg, inline.Mode == codetheme.InlineModeApp)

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
	codeInk := codeColors.Text
	if !codeInk.IsSet() || codeInk.A == 0 {
		codeInk = p.Ink
	}
	codeSurf := markdownstyle.ResolveCodeSurface(p, prof, sunkCodeBg, codeInk)
	markBg := p.Warning.Alpha(kit.LerpFloat32(0.26, 0.32, d))

	var tableStripe s.Color
	if prof.Params.TableZebra {
		tableStripe = p.Ink.Alpha(theme.Lerp(0.036, 0.048, d))
	}
	ruleCol := markdownstyle.RuleColor(p, prof.Params.RuleStrength)

	gap := prof.BlockSpacing
	th := &markdown.Theme{
		Font:                uiFont,
		CodeFont:            codeFont,
		FontSize:            bodyFontSize,
		LineHeight:          prof.LineHeight,
		CodeLineHeight:      codeLineHeight,
		LetterSpacing:       prof.LetterSpacing,
		Text:                p.Shell.Mix(p.Ink, 0.88),
		Muted:               p.InkMuted,
		Link:                p.Accent,
		Strong:              strong,
		StrongWeight:        strongWeight,
		BlockSpacing:        gap,
		ItemSpacing:         prof.ItemSpacing,
		ListIndent:          prof.ListIndent,
		QuoteBar:            quoteBarColor(p, prof.Params.QuoteTone),
		QuoteText:           p.InkMuted,
		QuoteBarWidth:       prof.QuoteBarWidth,
		Rule:                ruleCol,
		HideRule:            prof.Params.RuleStrength == markdownstyle.RuleHidden,
		CodeBlockBackground: codeSurf.Background,
		CodeBlockBorder:     codeSurf.Border,
		CodeBlockRadius:     prof.CodeRadius,
		CodeBlockPadding:    prof.CodePadding / bodyFontSize,
		CodeColors:          codeColors,
		CodeWrapSet:         true,
		CodeWrap:            prof.Params.CodeWrap,
		TableBorder:         p.Line,
		TableHeader:         p.Card,
		TableStripe:         tableStripe,
		TableCellPadding:    markdownstyle.TableCellPaddingEm(prof.Params.TableDensity),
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
	applyInlineSurface(th, inlineSurf, prof.InlineSize)
	applyLinkUnderline(th, prof.Params.LinkUnderline)

	const referenceSize = 14.0
	sizes := markdownstyle.HeadingSizesPx(prof.Params.HeadingScale)
	tops := [...]float32{26, 22, 18, 15, 15, 15}
	bottoms := [...]float32{10, 8, 6, 6, 6, 6}
	for i := range th.Headings {
		th.Headings[i] = markdown.HeadingStyle{
			Size:       sizes[i] / referenceSize,
			Weight:     600,
			Color:      p.Ink,
			Top:        (tops[i] * prof.HeadingGap) / referenceSize,
			Bottom:     (bottoms[i] * prof.HeadingGap) / referenceSize,
			LineHeight: 1.38,
		}
	}
	return th
}

// baseMarkdownTheme 按色板与排版偏好缓存基础主题，所有派生主题随它一起失效。
// 主题过渡期间将 darkMix 量化到 4 阶步进，大幅削减 Markdown 全文重排与语法高亮重建次数。
func (a *view) baseMarkdownTheme(p theme.Palette) *markdown.Theme {
	if p.Animating && !p.HasSkin {
		q := kit.QuantizedDarkMix(p.DarkMix)
		lightC := a.app.Prefs.ContrastValueFor(false)
		darkC := a.app.Prefs.ContrastValueFor(true)
		contrast := lightC + (darkC-lightC)*float64(q)
		base := a.app.Prefs.CustomBaseColors()
		animKey := state.MdAnimPaletteKey{Q: q, Accent: p.Accent, Contrast: contrast, Base: base}
		if !a.app.Composer.MdAnimPalValid || a.app.Composer.MdAnimPalKey != animKey {
			a.app.Composer.MdAnimPal = kit.MixPalette(
				kit.PlumePaletteWithColors(false, p.Accent, lightC, base),
				kit.PlumePaletteWithColors(true, p.Accent, darkC, base),
				q,
			)
			a.app.Composer.MdAnimPalKey = animKey
			a.app.Composer.MdAnimPalValid = true
		}
		p = a.app.Composer.MdAnimPal
	}
	cs := a.app.Prefs.CodeStyle()
	cs.Font = a.app.ResolvedCodeFont()
	effCodeSize := cs.FontSize
	if a.app.Prefs.CodeFontSize == 0 && p.SkinCodeSize > 0 {
		effCodeSize = p.SkinCodeSize
	}
	effCodeLH := cs.LineHeight
	if a.app.Prefs.CodeLineHeight == 0 && p.SkinCodeLineHeight > 0 {
		effCodeLH = p.SkinCodeLineHeight
	}
	effCodeTrack := cs.LetterSpacingEm
	if a.app.Prefs.CodeLetterSpacing == 0 && p.SkinCodeTrackingEm != 0 {
		effCodeTrack = p.SkinCodeTrackingEm
	}
	prof := a.resolvedMarkdownProfile()
	inlineSpec := cs.InlineCode
	if prof.Params.InlineColorMode != "" {
		inlineSpec.Mode = string(prof.Params.InlineColorMode)
	}
	key := state.MdThemeKey{
		Palette:         p,
		UiFont:          a.app.Prefs.UiFontStackFor(p.DarkMix >= 0.5),
		CodeFont:        cs.Font,
		FontSize:        a.app.Prefs.FontSizeValue(),
		CodeFontSize:    float32(a.app.Prefs.CodeFontSize),
		CodeLineHeight:  effCodeLH,
		CodeLightTheme:  cs.LightThemeID,
		CodeDarkTheme:   cs.DarkThemeID,
		InlineCode:      inlineSpec,
		InlineBorder:    prof.Params.InlineStyle == markdownstyle.InlineOutline,
		LetterSpacingEm: effCodeTrack,
		MarkdownProfile: prof,
	}
	if a.app.Composer.BaseMDTheme == nil || a.app.Composer.MdThemeKey != key {
		a.app.Composer.BaseMDTheme = plumeMarkdownTheme(
			p,
			key.UiFont, key.CodeFont,
			key.FontSize, effCodeSize, effCodeLH,
			key.CodeLightTheme, key.CodeDarkTheme,
			inlineSpec, prof,
		)
		a.app.Composer.MdThemeKey = key
		a.app.Composer.MdTheme = nil
		a.app.Composer.BubbleMDTheme = nil
		a.app.Composer.ThinkingMDTheme = nil
		a.app.Composer.DocumentMDTheme = nil
	}
	return a.app.Composer.BaseMDTheme
}

// replyMarkdownTheme 完整遵循当前阅读排版 Profile，供助手回复正文使用。
func (a *view) replyMarkdownTheme(p theme.Palette) *markdown.Theme {
	base := a.baseMarkdownTheme(p)
	if a.app.Composer.MdTheme != nil {
		return a.app.Composer.MdTheme
	}
	key := a.app.Composer.MdThemeKey
	p = key.Palette
	prof := key.MarkdownProfile
	th := *base
	th.Strong = p.Ink
	th.StrongWeight = int(theme.WeightSemibold)
	// 默认遵循阅读排版的行内字号比例；若用户显式指定了绝对代码字号则按比例换算。
	if a.app.Prefs.CodeFontSize > 0 {
		th.CodeSize = a.app.Prefs.CodeFontSizeValue() / th.FontSize
	} else {
		th.CodeSize = prof.InlineSize
	}
	for i := range th.Headings {
		th.Headings[i].Weight = th.StrongWeight
		th.Headings[i].LineHeight = 1.4
	}
	a.app.Composer.MdTheme = &th
	return &th
}

// bubbleMarkdownTheme 继承气泡字号、紧行高与满墨色，同时统一复用当前阅读排版的行内代码与代码块风格。
func (a *view) bubbleMarkdownTheme(p theme.Palette) *markdown.Theme {
	base := a.baseMarkdownTheme(p)
	if a.app.Composer.BubbleMDTheme != nil {
		return a.app.Composer.BubbleMDTheme
	}
	th := *base
	th.FontSize = a.app.Prefs.FontSizeValue()
	th.LineHeight = 24.0 / 14.0
	th.LetterSpacing = 0
	th.Text = p.Ink
	th.Strong = p.Ink
	a.app.Composer.BubbleMDTheme = &th
	return a.app.Composer.BubbleMDTheme
}

// thinkingMarkdownTheme 保持思考区轻柔字色与紧致行高，同时统一复用行内代码底色保护与排版契约。
func (a *view) thinkingMarkdownTheme(p theme.Palette) *markdown.Theme {
	base := a.baseMarkdownTheme(p)
	if a.app.Composer.ThinkingMDTheme != nil {
		return a.app.Composer.ThinkingMDTheme
	}
	th := *base
	th.FontSize = a.app.Prefs.FontSizeValue()
	th.LineHeight = 1.5
	th.Text = p.InkFaint
	th.Muted = p.InkFaint
	th.Strong = p.InkMuted
	th.QuoteText = p.InkFaint
	for i := range th.Headings {
		th.Headings[i].Color = p.InkMuted
	}
	a.app.Composer.ThinkingMDTheme = &th
	return a.app.Composer.ThinkingMDTheme
}

// documentMarkdownTheme 供计划面板与计划卡正文使用，继承行内代码、代码块与核心阅读排版风格。
func (a *view) documentMarkdownTheme(p theme.Palette) *markdown.Theme {
	base := a.baseMarkdownTheme(p)
	if a.app.Composer.DocumentMDTheme != nil {
		return a.app.Composer.DocumentMDTheme
	}
	key := a.app.Composer.MdThemeKey
	prof := key.MarkdownProfile
	th := *base
	th.Text = p.Shell.Mix(p.Ink, 0.90)
	th.StrongWeight = 600
	th.Strong = p.Ink
	th.QuoteText = th.Text
	if prof.Params.QuoteTone == markdownstyle.QuoteNeutral {
		th.QuoteBar = th.Text.Alpha(0.32)
	}
	for i := range th.Headings {
		th.Headings[i].LineHeight = 1.32
	}
	a.app.Composer.DocumentMDTheme = &th
	return a.app.Composer.DocumentMDTheme
}

// buildDocumentMarkdown 以静态文档模式（无流式逐字揭示）渲染完整 Markdown 内容，供窄屏计划审批卡正文等处复用。
func (a *view) buildDocumentMarkdown(key, text, docDir string) {
	pal := theme.Reader()
	curP := pal.Peek()
	wrap := ui.Box().Key(key).Style(s.Width(s.Fill)).Selectable()
	initTheme := a.documentMarkdownTheme(curP)
	opts := &markdown.Options{
		Theme:          func() *markdown.Theme { return initTheme },
		WrapCode:       a.resolvedMarkdownProfile().Params.CodeWrap,
		ShareSelection: true,
	}
	if theme.IsBound() || markdownstyle.IsBound() {
		opts.Theme = func() *markdown.Theme {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			_ = a.watchMarkdownProfile()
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
	fontSize := a.app.Prefs.FontSizeValue()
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
