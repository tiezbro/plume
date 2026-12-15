// presets.go 定义全站四套内置交互动效方案（清透、轻息、聚焦、瞬切）的标定基准参数。
package motion

// AllPresets 列出按界面展示顺序排列的四套内置交互动效方案。
var AllPresets = []PresetID{
	PresetClear,
	PresetBreathe,
	PresetFocus,
	PresetInstant,
}

// Preset 返回指定内置方案的标准参数集；未知标识安全回退至默认「清透」方案。
func Preset(id PresetID) Parameters {
	switch id {
	case PresetBreathe:
		return Parameters{
			Base:             PresetBreathe,
			ContentStyle:     ContentShift,
			ContentMS:        190,
			StartAlphaPct:    76,
			OffsetQuarterDIP: 8, // ±2.0 DIP
			ScaleBasisPoints: 0,
			SpeedPercent:     100,
			NavigationMS:     120,
			SurfaceRhythm:    RhythmSoft,
			Feedback:         FeedbackStandard,
			Curve:            CurveSoft,
		}
	case PresetFocus:
		return Parameters{
			Base:             PresetFocus,
			ContentStyle:     ContentFocus,
			ContentMS:        180,
			StartAlphaPct:    80,
			OffsetQuarterDIP: 0,
			ScaleBasisPoints: 50, // 0.50% -> 0.995
			SpeedPercent:     100,
			NavigationMS:     110,
			SurfaceRhythm:    RhythmStandard,
			Feedback:         FeedbackSubtle,
			Curve:            CurveCrisp,
		}
	case PresetInstant:
		return Parameters{
			Base:             PresetInstant,
			ContentStyle:     ContentInstant,
			ContentMS:        0,
			StartAlphaPct:    100,
			OffsetQuarterDIP: 0,
			ScaleBasisPoints: 0,
			SpeedPercent:     100,
			NavigationMS:     0,
			SurfaceRhythm:    RhythmQuick,
			Feedback:         FeedbackOff,
			Curve:            CurveCrisp,
		}
	default:
		// 默认「清透」：零位移、零缩放、高起手透明度（0.84）的 140ms 单层原位淡入。
		return Parameters{
			Base:             PresetClear,
			ContentStyle:     ContentFade,
			ContentMS:        140,
			StartAlphaPct:    84,
			OffsetQuarterDIP: 0,
			ScaleBasisPoints: 0,
			SpeedPercent:     100,
			NavigationMS:     90,
			SurfaceRhythm:    RhythmStandard,
			Feedback:         FeedbackSubtle,
			Curve:            CurveSoft,
		}
	}
}

// DefaultProfile 返回默认「清透」方案在非减弱动效态下的完整运行时快照。
func DefaultProfile() Profile {
	return Resolve(Preset(PresetClear), false)
}

// InstantProfile 返回瞬切 / 减弱动态效果态下的全零过渡运行时快照。
func InstantProfile(reduced bool) Profile {
	return Profile{
		Reduced: reduced,
		Instant: true,
		Content: RevealProfile{StartAlpha: 1, StartScale: 1, Curve: CurveCrisp},
		Label:   RevealProfile{StartAlpha: 1, StartScale: 1, Curve: CurveCrisp},
		Menu:    SurfaceProfile{StartScale: 1, EndScale: 1},
		Crisp:   SurfaceProfile{StartScale: 1, EndScale: 1},
		Dialog:  SurfaceProfile{StartScale: 1, EndScale: 1},
		Feedback: FeedbackProfile{
			PressScale: 1,
			IconMotion: false,
		},
	}
}
