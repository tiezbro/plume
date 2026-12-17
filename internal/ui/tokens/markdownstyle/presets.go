// presets.go 定义全站四套内置阅读排版方案（通透、清雅、纯净、紧凑）的标定基准参数。
package markdownstyle

// Preset 返回指定内置方案的标准参数集；未知标识安全回退至默认「通透」方案。
func Preset(id PresetID) Parameters {
	switch id {
	case PresetCodex:
		// 清雅（参考 Codex App）：柔和中性胶囊、圆润边角与利落行高节奏。
		return Parameters{
			Base:                PresetCodex,
			InlineStyle:         InlinePill,
			InlineTintPct:       6,
			CodeStyle:           CodeCard,
			LineHeightPct:       162,
			InlineSizePct:       88,
			InlinePaddingX:      6,
			InlineRadius:        6,
			InlineMarginBp:      16,
			InlineInheritBold:   true,
			InlineColorMode:     ColorApp,
			CodeHideEmptyHeader: true,
			CodeBorder:          BorderSubtle,
			CodeRadius:          10,
			CodePadding:         14,
			CodeSurface:         SurfaceSubtle,
			CodeWrap:            true,
			BlockSpacingPct:     78,
			ItemSpacingPct:      36,
			ListIndentPct:       150,
			LetterSpacingBp:     0,
			HeadingScale:        HeadingSubtle,
			HeadingGapPct:       90,
			QuoteBarWidth:       2,
			QuoteTone:           QuoteNeutral,
			RuleStrength:        RuleSubtle,
			TableDensity:        TableStandard,
			TableZebra:          false,
			LinkUnderline:       LinkUnderlineHover,
		}
	case PresetMinimal:
		// 纯净：无底等宽行内代码、悬浮极简无框代码块与隐藏分割线，最大化阅读沉浸感。
		return Parameters{
			Base:                PresetMinimal,
			InlineStyle:         InlineNone,
			InlineTintPct:       0,
			CodeStyle:           CodeFloating,
			LineHeightPct:       170,
			InlineSizePct:       88,
			InlinePaddingX:      0,
			InlineRadius:        0,
			InlineMarginBp:      12,
			InlineInheritBold:   true,
			InlineColorMode:     ColorApp,
			CodeHideEmptyHeader: true,
			CodeBorder:          BorderNone,
			CodeRadius:          8,
			CodePadding:         14,
			CodeSurface:         SurfaceBlend,
			CodeWrap:            true,
			BlockSpacingPct:     90,
			ItemSpacingPct:      45,
			ListIndentPct:       150,
			LetterSpacingBp:     0,
			HeadingScale:        HeadingStandard,
			HeadingGapPct:       100,
			QuoteBarWidth:       2,
			QuoteTone:           QuoteNeutral,
			RuleStrength:        RuleHidden,
			TableDensity:        TableStandard,
			TableZebra:          false,
			LinkUnderline:       LinkUnderlineHover,
		}
	case PresetCompact:
		// 紧凑：收敛行高与块间距，搭配无框轻底代码块与斑马纹紧凑表格，适合高密度文档扫描。
		return Parameters{
			Base:                PresetCompact,
			InlineStyle:         InlineTint,
			InlineTintPct:       5,
			CodeStyle:           CodeBorderless,
			LineHeightPct:       150,
			InlineSizePct:       86,
			InlinePaddingX:      3,
			InlineRadius:        3,
			InlineMarginBp:      12,
			InlineInheritBold:   true,
			InlineColorMode:     ColorApp,
			CodeHideEmptyHeader: true,
			CodeBorder:          BorderSubtle,
			CodeRadius:          6,
			CodePadding:         10,
			CodeSurface:         SurfaceSubtle,
			CodeWrap:            true,
			BlockSpacingPct:     62,
			ItemSpacingPct:      26,
			ListIndentPct:       132,
			LetterSpacingBp:     0,
			HeadingScale:        HeadingSubtle,
			HeadingGapPct:       80,
			QuoteBarWidth:       2,
			QuoteTone:           QuoteNeutral,
			RuleStrength:        RuleSubtle,
			TableDensity:        TableCompact,
			TableZebra:          true,
			LinkUnderline:       LinkUnderlineAlways,
		}
	default:
		// 通透（默认，参考 Antigravity Desktop）：极淡雾底、舒朗行高与克制柔和的视觉层次。
		return Parameters{
			Base:                PresetAiry,
			InlineStyle:         InlineTint,
			InlineTintPct:       4,
			CodeStyle:           CodeCard,
			LineHeightPct:       168,
			InlineSizePct:       86,
			InlinePaddingX:      4,
			InlineRadius:        4,
			InlineMarginBp:      18,
			InlineInheritBold:   true,
			InlineColorMode:     ColorApp,
			CodeHideEmptyHeader: false,
			CodeBorder:          BorderSubtle,
			CodeRadius:          10,
			CodePadding:         14,
			CodeSurface:         SurfaceSubtle,
			CodeWrap:            true,
			BlockSpacingPct:     86,
			ItemSpacingPct:      43,
			ListIndentPct:       155,
			LetterSpacingBp:     0,
			HeadingScale:        HeadingStandard,
			HeadingGapPct:       100,
			QuoteBarWidth:       2,
			QuoteTone:           QuoteNeutral,
			RuleStrength:        RuleSubtle,
			TableDensity:        TableStandard,
			TableZebra:          false,
			LinkUnderline:       LinkUnderlineHover,
		}
	}
}

// DefaultProfile 返回默认「通透」方案的运行时快照。
func DefaultProfile() Profile {
	return Resolve(Preset(PresetAiry))
}
