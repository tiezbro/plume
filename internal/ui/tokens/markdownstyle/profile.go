// profile.go 定义阅读排版预设枚举、完整可序列化参数结构体（保留 0 边界）、归一化规则与严格可比较的运行时 Profile。
package markdownstyle

// PresetID 标识内置四套阅读排版方案之一。
type PresetID string

const (
	// PresetAiry 表示「通透」默认方案：极淡雾底、宽舒行高与轻盈段落节奏。
	PresetAiry PresetID = "airy"
	// PresetCodex 表示「清雅」方案：柔和圆润胶囊与利落深炭字色。
	PresetCodex PresetID = "codex"
	// PresetMinimal 表示「纯净」方案：无底等宽行内代码与悬浮极简代码块。
	PresetMinimal PresetID = "minimal"
	// PresetCompact 表示「紧凑」方案：更高信息密度与精简留白。
	PresetCompact PresetID = "compact"
)

// AllPresets 按界面展示顺序列出四套内置阅读排版方案。
var AllPresets = []PresetID{
	PresetAiry,
	PresetCodex,
	PresetMinimal,
	PresetCompact,
}

// Valid 报告 preset 是否属于受支持的内置方案标识。
func (id PresetID) Valid() bool {
	switch id {
	case PresetAiry, PresetCodex, PresetMinimal, PresetCompact:
		return true
	default:
		return false
	}
}

// InlineCodeStyle 控制行内代码的底色与轮廓呈现形态。
type InlineCodeStyle string

const (
	// InlineNone 表示无底等宽：跳过行内代码背景绘制，仅以等宽字体与柔和字色区分。
	InlineNone InlineCodeStyle = "none"
	// InlineTint 表示极淡底：轻柔低浓度半透明填充。
	InlineTint InlineCodeStyle = "tint"
	// InlinePill 表示柔胶囊：略圆润且舒展的轻量胶囊底色。
	InlinePill InlineCodeStyle = "pill"
	// InlineOutline 表示细描边风格：在 MyGo span 暂不支持真 inline border 时以低噪声轮廓提亮呈现。
	InlineOutline InlineCodeStyle = "outline"
)

// CodeBlockStyle 控制多行围栏代码块的容器与顶栏风格。
type CodeBlockStyle string

const (
	// CodeCard 表示顶栏卡片：浅色顶栏展示语言标识与操作按钮，下方承载高亮正文。
	CodeCard CodeBlockStyle = "card"
	// CodeFloating 表示悬浮极简：隐藏顶栏，右上角按需浮现复制/运行操作按钮。
	CodeFloating CodeBlockStyle = "floating"
	// CodeBorderless 表示无框轻底：去除外框线，以柔和背景层次融入正文。
	CodeBorderless CodeBlockStyle = "borderless"
	// CodeTerminal 表示终端风格：沉稳顶栏搭配三点终端指示圆点与语言提示。
	CodeTerminal CodeBlockStyle = "terminal"
)

// BorderStrength 控制代码块外框线的可见强弱。
type BorderStrength string

const (
	BorderNone     BorderStrength = "none"
	BorderSubtle   BorderStrength = "subtle"
	BorderStandard BorderStrength = "standard"
)

// SurfaceContrast 控制代码块背景相对主画布的层次深浅。
type SurfaceContrast string

const (
	SurfaceBlend    SurfaceContrast = "blend"
	SurfaceSubtle   SurfaceContrast = "subtle"
	SurfaceDistinct SurfaceContrast = "distinct"
)

// HeadingScale 控制各级标题相对正文的字阶缩放幅度。
type HeadingScale string

const (
	HeadingSubtle    HeadingScale = "subtle"
	HeadingStandard  HeadingScale = "standard"
	HeadingProminent HeadingScale = "prominent"
)

// QuoteTone 控制引用块左侧竖线的色彩倾向。
type QuoteTone string

const (
	QuoteNeutral QuoteTone = "neutral"
	QuoteAccent  QuoteTone = "accent"
)

// RuleStrength 控制分割线与标题下横线的可见强弱。
type RuleStrength string

const (
	RuleSubtle   RuleStrength = "subtle"
	RuleStandard RuleStrength = "standard"
	RuleHidden   RuleStrength = "hidden"
)

// TableDensity 控制表格单元格的内边距紧凑度。
type TableDensity string

const (
	TableCompact  TableDensity = "compact"
	TableStandard TableDensity = "standard"
	TableRelaxed  TableDensity = "relaxed"
)

// LinkUnderlineMode 控制 Markdown 链接的下划线显示策略。
type LinkUnderlineMode string

const (
	LinkUnderlineHover  LinkUnderlineMode = "hover"
	LinkUnderlineAlways LinkUnderlineMode = "always"
	LinkUnderlineNever  LinkUnderlineMode = "never"
)

// InlineColorMode 控制行内代码的配色来源，与 codetheme.InlineMode* 数值一致。
type InlineColorMode string

const (
	ColorApp    InlineColorMode = "app"
	ColorSyntax InlineColorMode = "syntax"
	ColorCustom InlineColorMode = "custom"
)

// 参数合法边界常量（整数与枚举表示，避免浮点序列化抖动）。
const (
	MinInlineTintPct   = 0
	MaxInlineTintPct   = 14
	MinLineHeightPct   = 145
	MaxLineHeightPct   = 195
	MinInlineSizePct   = 80
	MaxInlineSizePct   = 96
	MinInlinePaddingX  = 0
	MaxInlinePaddingX  = 8
	MinInlineRadius    = 0
	MaxInlineRadius    = 8
	MinInlineMarginBp  = 0
	MaxInlineMarginBp  = 35
	MinCodeRadius      = 0
	MaxCodeRadius      = 14
	MinCodePadding     = 8
	MaxCodePadding     = 20
	MinBlockSpacingPct = 50
	MaxBlockSpacingPct = 130
	MinItemSpacingPct  = 18
	MaxItemSpacingPct  = 75
	MinListIndentPct   = 110
	MaxListIndentPct   = 200
	MinLetterSpacingBp = -20
	MaxLetterSpacingBp = 40
	MinHeadingGapPct   = 70
	MaxHeadingGapPct   = 140
	MinQuoteBarWidth   = 1
	MaxQuoteBarWidth   = 4
)

// Parameters 是可持久化、严格可比较的完整阅读排版参数集。
// 所有数值字段均不加 omitempty，以完整保留 0 浓度、0 圆角、0 内边距与 0 字距等有效边界值。
type Parameters struct {
	Base PresetID `json:"base"`

	InlineStyle   InlineCodeStyle `json:"inlineStyle"`
	InlineTintPct int             `json:"inlineTintPct"`
	CodeStyle     CodeBlockStyle  `json:"codeStyle"`
	LineHeightPct int             `json:"lineHeightPct"`

	InlineSizePct     int             `json:"inlineSizePct"`
	InlinePaddingX    int             `json:"inlinePaddingX"`
	InlineRadius      int             `json:"inlineRadius"`
	InlineMarginBp    int             `json:"inlineMarginBp"`
	InlineInheritBold bool            `json:"inlineInheritBold"`
	InlineColorMode   InlineColorMode `json:"inlineColorMode"`

	CodeHideEmptyHeader bool            `json:"codeHideEmptyHeader"`
	CodeBorder          BorderStrength  `json:"codeBorder"`
	CodeRadius          int             `json:"codeRadius"`
	CodePadding         int             `json:"codePadding"`
	CodeSurface         SurfaceContrast `json:"codeSurface"`
	CodeWrap            bool            `json:"codeWrap"`

	BlockSpacingPct int `json:"blockSpacingPct"`
	ItemSpacingPct  int `json:"itemSpacingPct"`
	ListIndentPct   int `json:"listIndentPct"`
	LetterSpacingBp int `json:"letterSpacingBp"`

	HeadingScale  HeadingScale      `json:"headingScale"`
	HeadingGapPct int               `json:"headingGapPct"`
	QuoteBarWidth int               `json:"quoteBarWidth"`
	QuoteTone     QuoteTone         `json:"quoteTone"`
	RuleStrength  RuleStrength      `json:"ruleStrength"`
	TableDensity  TableDensity      `json:"tableDensity"`
	TableZebra    bool              `json:"tableZebra"`
	LinkUnderline LinkUnderlineMode `json:"linkUnderline"`
}

// Profile 是严格可比较的运行时阅读排版快照，可直接嵌入缓存键与响应式信号。
type Profile struct {
	Params Parameters

	LineHeight     float32
	BlockSpacing   float32
	ItemSpacing    float32
	ListIndent     float32
	LetterSpacing  float32
	InlineSize     float32
	InlinePaddingX float32
	InlineRadius   float32
	InlineMargin   float32
	InlineTint     float32
	CodeRadius     float32
	CodePadding    float32
	HeadingGap     float32
	QuoteBarWidth  float32
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Normalized 将所有枚举与数值字段收敛至合法区间，未知枚举安全回退至对应 Base 预设值。
func (p Parameters) Normalized() Parameters {
	if !p.Base.Valid() {
		p.Base = PresetAiry
	}
	def := Preset(p.Base)

	switch p.InlineStyle {
	case InlineNone, InlineTint, InlinePill, InlineOutline:
	default:
		p.InlineStyle = def.InlineStyle
	}
	p.InlineTintPct = clampInt(p.InlineTintPct, MinInlineTintPct, MaxInlineTintPct)

	switch p.CodeStyle {
	case CodeCard, CodeFloating, CodeBorderless, CodeTerminal:
	default:
		p.CodeStyle = def.CodeStyle
	}
	p.LineHeightPct = clampInt(p.LineHeightPct, MinLineHeightPct, MaxLineHeightPct)

	p.InlineSizePct = clampInt(p.InlineSizePct, MinInlineSizePct, MaxInlineSizePct)
	p.InlinePaddingX = clampInt(p.InlinePaddingX, MinInlinePaddingX, MaxInlinePaddingX)
	p.InlineRadius = clampInt(p.InlineRadius, MinInlineRadius, MaxInlineRadius)
	p.InlineMarginBp = clampInt(p.InlineMarginBp, MinInlineMarginBp, MaxInlineMarginBp)

	switch p.InlineColorMode {
	case ColorApp, ColorSyntax, ColorCustom:
	default:
		p.InlineColorMode = def.InlineColorMode
	}

	switch p.CodeBorder {
	case BorderNone, BorderSubtle, BorderStandard:
	default:
		p.CodeBorder = def.CodeBorder
	}
	p.CodeRadius = clampInt(p.CodeRadius, MinCodeRadius, MaxCodeRadius)
	p.CodePadding = clampInt(p.CodePadding, MinCodePadding, MaxCodePadding)

	switch p.CodeSurface {
	case SurfaceBlend, SurfaceSubtle, SurfaceDistinct:
	default:
		p.CodeSurface = def.CodeSurface
	}

	p.BlockSpacingPct = clampInt(p.BlockSpacingPct, MinBlockSpacingPct, MaxBlockSpacingPct)
	p.ItemSpacingPct = clampInt(p.ItemSpacingPct, MinItemSpacingPct, MaxItemSpacingPct)
	p.ListIndentPct = clampInt(p.ListIndentPct, MinListIndentPct, MaxListIndentPct)
	p.LetterSpacingBp = clampInt(p.LetterSpacingBp, MinLetterSpacingBp, MaxLetterSpacingBp)

	switch p.HeadingScale {
	case HeadingSubtle, HeadingStandard, HeadingProminent:
	default:
		p.HeadingScale = def.HeadingScale
	}
	p.HeadingGapPct = clampInt(p.HeadingGapPct, MinHeadingGapPct, MaxHeadingGapPct)
	p.QuoteBarWidth = clampInt(p.QuoteBarWidth, MinQuoteBarWidth, MaxQuoteBarWidth)

	switch p.QuoteTone {
	case QuoteNeutral, QuoteAccent:
	default:
		p.QuoteTone = def.QuoteTone
	}
	switch p.RuleStrength {
	case RuleSubtle, RuleStandard, RuleHidden:
	default:
		p.RuleStrength = def.RuleStrength
	}
	switch p.TableDensity {
	case TableCompact, TableStandard, TableRelaxed:
	default:
		p.TableDensity = def.TableDensity
	}
	switch p.LinkUnderline {
	case LinkUnderlineHover, LinkUnderlineAlways, LinkUnderlineNever:
	default:
		p.LinkUnderline = def.LinkUnderline
	}
	return p
}

// SpacingTier 根据当前段落与列表间距返回三档快捷序号（0=紧凑、1=舒适、2=舒朗），偏离标准档位时返回 -1。
func SpacingTier(p Parameters) int {
	switch {
	case p.BlockSpacingPct <= 70 && p.ItemSpacingPct <= 34:
		return 0
	case p.BlockSpacingPct >= 72 && p.BlockSpacingPct <= 96 && p.ItemSpacingPct >= 34 && p.ItemSpacingPct <= 50:
		return 1
	case p.BlockSpacingPct >= 100 && p.ItemSpacingPct >= 50:
		return 2
	default:
		return -1
	}
}

// ApplySpacingTier 将快捷内容间距档位（0=紧凑、1=舒适、2=舒朗）写入段落、列表项与缩进参数。
func ApplySpacingTier(p *Parameters, tier int) {
	if p == nil {
		return
	}
	switch tier {
	case 0:
		p.BlockSpacingPct = 62
		p.ItemSpacingPct = 26
		p.ListIndentPct = 132
	case 2:
		p.BlockSpacingPct = 108
		p.ItemSpacingPct = 56
		p.ListIndentPct = 172
	default:
		p.BlockSpacingPct = 86
		p.ItemSpacingPct = 43
		p.ListIndentPct = 155
	}
}
