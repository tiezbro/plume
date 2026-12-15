// profile.go 定义 Plume 全站四域交互动效的可配置整数参数模型（Parameters）、
// 严格可比较的运行时解析快照（Profile）以及边界校验与容器安全缩放计算。
package motion

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

// PresetID 标识内置交互动效方案。
type PresetID string

// 四套内置交互动效方案：清透（默认）、轻息、聚焦、瞬切。
const (
	PresetClear   PresetID = "clear"
	PresetBreathe PresetID = "breathe"
	PresetFocus   PresetID = "focus"
	PresetInstant PresetID = "instant"
)

// ContentStyle 描述页面与会话主内容切换的视觉表现方式。
type ContentStyle string

const (
	ContentFade    ContentStyle = "fade"
	ContentShift   ContentStyle = "shift"
	ContentFocus   ContentStyle = "focus"
	ContentInstant ContentStyle = "instant"
)

// SurfaceRhythm 描述菜单、弹窗、抽屉与右侧面板等层级开合的整体节奏档位。
type SurfaceRhythm string

const (
	RhythmQuick    SurfaceRhythm = "quick"
	RhythmStandard SurfaceRhythm = "standard"
	RhythmSoft     SurfaceRhythm = "soft"
)

// FeedbackLevel 描述按钮悬停、按压微缩放与图标微动效的控件反馈强度。
type FeedbackLevel string

const (
	FeedbackOff      FeedbackLevel = "off"
	FeedbackSubtle   FeedbackLevel = "subtle"
	FeedbackStandard FeedbackLevel = "standard"
)

// CurveID 描述内容切换与标题换字所使用的单调缓出曲线风格。
type CurveID string

const (
	CurveSoft  CurveID = "soft"
	CurveCrisp CurveID = "crisp"
)

// 交互动效自定义参数的合法范围常量（整数单位保证精确比较与 JSON 零值安全往返）。
const (
	MinContentMS        = 80
	MaxContentMS        = 240
	MinStartAlphaPct    = 70
	MaxStartAlphaPct    = 100
	MinOffsetQuarterDIP = 0
	MaxOffsetQuarterDIP = 12 // 对应 0–3.00 DIP（0.25 DIP / 格）
	MinScaleBasisPoints = 0
	MaxScaleBasisPoints = 60 // 对应 0–0.60%（0.05% / 格）
	MinSpeedPercent     = 80
	MaxSpeedPercent     = 140
	MinNavigationMS     = 60
	MaxNavigationMS     = 180
)

// Parameters 是用户可配置、可持久化的交互动效有限整数参数集。
// 所有字段均显式序列化（不加 omitempty），确保位移 0、缩放 0、透明度 100% 等有效边界值完整保留。
type Parameters struct {
	Base             PresetID      `json:"base"`
	ContentStyle     ContentStyle  `json:"contentStyle"`
	ContentMS        int           `json:"contentMs"`
	StartAlphaPct    int           `json:"startAlphaPct"`
	OffsetQuarterDIP int           `json:"offsetQuarterDip"`
	ScaleBasisPoints int           `json:"scaleBasisPoints"`
	SpeedPercent     int           `json:"speedPercent"`
	NavigationMS     int           `json:"navigationMs"`
	SurfaceRhythm    SurfaceRhythm `json:"surfaceRhythm"`
	Feedback         FeedbackLevel `json:"feedback"`
	Curve            CurveID       `json:"curve"`
}

// RevealProfile 描述单条内容或标题显影轨迹的最终已解析执行参数（严格可比较）。
type RevealProfile struct {
	Duration   time.Duration
	StartAlpha float32
	OffsetDIP  float32
	StartScale float32
	Curve      CurveID
}

// SurfaceProfile 描述单个浮层或模态弹窗的最终已解析开合参数（严格可比较）。
type SurfaceProfile struct {
	Enter      time.Duration
	Exit       time.Duration
	StartScale float32
	EndScale   float32
}

// FeedbackProfile 描述按钮、列表行与动态图标的最终已解析反馈参数（严格可比较）。
type FeedbackProfile struct {
	Hover      time.Duration
	Release    time.Duration
	PressScale float32
	IconMotion bool
}

// Profile 是当前窗口已完成倍率、上下限与辅助功能策略合并的不可变运行时快照。
// 结构体完全可比较（comparable），可直接承载于 ui.Signal / ui.Memo / ui.Watch 做精确等值去重。
type Profile struct {
	Reduced  bool
	Instant  bool
	Content  RevealProfile
	Label    RevealProfile
	Tab      time.Duration
	Menu     SurfaceProfile
	Crisp    SurfaceProfile
	Dialog   SurfaceProfile
	Drawer   time.Duration
	Feedback FeedbackProfile
}

// IsInstant 报告当前窗口动效快照是否应跳过所有过渡直达终态（减少动态效果或全局瞬切）。
func (prof Profile) IsInstant() bool {
	return prof.Reduced || prof.Instant
}

// Valid 报告 PresetID 是否为内置四套合法预设之一。
func (id PresetID) Valid() bool {
	switch id {
	case PresetClear, PresetBreathe, PresetFocus, PresetInstant:
		return true
	default:
		return false
	}
}

// Valid 报告 ContentStyle 是否合法。
func (c ContentStyle) Valid() bool {
	switch c {
	case ContentFade, ContentShift, ContentFocus, ContentInstant:
		return true
	default:
		return false
	}
}

// Valid 报告 SurfaceRhythm 是否合法。
func (r SurfaceRhythm) Valid() bool {
	switch r {
	case RhythmQuick, RhythmStandard, RhythmSoft:
		return true
	default:
		return false
	}
}

// Valid 报告 FeedbackLevel 是否合法。
func (f FeedbackLevel) Valid() bool {
	switch f {
	case FeedbackOff, FeedbackSubtle, FeedbackStandard:
		return true
	default:
		return false
	}
}

// Valid 报告 CurveID 是否合法。
func (c CurveID) Valid() bool {
	switch c {
	case CurveSoft, CurveCrisp:
		return true
	default:
		return false
	}
}

// Curve 将持久化缓动曲线枚举解析为实际单调缓出函数。
func Curve(id CurveID) ui.Easing {
	if id == CurveCrisp {
		return EaseEnter
	}
	return EaseOut
}

// Validate 严格校验 Parameters 的枚举、区间与互斥约束。
func (p Parameters) Validate() error {
	if !p.Base.Valid() {
		return fmt.Errorf("invalid motion base preset %q", p.Base)
	}
	if !p.ContentStyle.Valid() {
		return fmt.Errorf("invalid contentStyle %q", p.ContentStyle)
	}
	if p.Base == PresetInstant {
		return nil
	}
	if p.ContentStyle != ContentInstant {
		if p.ContentMS < MinContentMS || p.ContentMS > MaxContentMS {
			return fmt.Errorf("contentMs %d out of range [%d, %d]", p.ContentMS, MinContentMS, MaxContentMS)
		}
		if p.StartAlphaPct < MinStartAlphaPct || p.StartAlphaPct > MaxStartAlphaPct {
			return fmt.Errorf("startAlphaPct %d out of range [%d, %d]", p.StartAlphaPct, MinStartAlphaPct, MaxStartAlphaPct)
		}
	}
	if p.OffsetQuarterDIP < MinOffsetQuarterDIP || p.OffsetQuarterDIP > MaxOffsetQuarterDIP {
		return fmt.Errorf("offsetQuarterDip %d out of range [%d, %d]", p.OffsetQuarterDIP, MinOffsetQuarterDIP, MaxOffsetQuarterDIP)
	}
	if p.ScaleBasisPoints < MinScaleBasisPoints || p.ScaleBasisPoints > MaxScaleBasisPoints {
		return fmt.Errorf("scaleBasisPoints %d out of range [%d, %d]", p.ScaleBasisPoints, MinScaleBasisPoints, MaxScaleBasisPoints)
	}
	if p.SpeedPercent < MinSpeedPercent || p.SpeedPercent > MaxSpeedPercent {
		return fmt.Errorf("speedPercent %d out of range [%d, %d]", p.SpeedPercent, MinSpeedPercent, MaxSpeedPercent)
	}
	if p.NavigationMS < MinNavigationMS || p.NavigationMS > MaxNavigationMS {
		return fmt.Errorf("navigationMs %d out of range [%d, %d]", p.NavigationMS, MinNavigationMS, MaxNavigationMS)
	}
	if !p.SurfaceRhythm.Valid() {
		return fmt.Errorf("invalid surfaceRhythm %q", p.SurfaceRhythm)
	}
	if !p.Feedback.Valid() {
		return fmt.Errorf("invalid feedback %q", p.Feedback)
	}
	if !p.Curve.Valid() {
		return fmt.Errorf("invalid curve %q", p.Curve)
	}
	return nil
}

// Normalized 将任意 Parameters 钳位并修正到合法安全区间，绝不出现越界或非法组合。
func (p Parameters) Normalized() Parameters {
	if !p.Base.Valid() {
		p.Base = PresetClear
	}
	if p.Base == PresetInstant {
		return Preset(PresetInstant)
	}
	base := Preset(p.Base)
	if !p.ContentStyle.Valid() {
		p.ContentStyle = base.ContentStyle
	}
	if p.ContentStyle == ContentInstant {
		p.ContentMS = 0
		p.StartAlphaPct = 100
		p.OffsetQuarterDIP = 0
		p.ScaleBasisPoints = 0
	} else {
		p.ContentMS = clampInt(p.ContentMS, MinContentMS, MaxContentMS)
		p.StartAlphaPct = clampInt(p.StartAlphaPct, MinStartAlphaPct, MaxStartAlphaPct)
		p.OffsetQuarterDIP = clampInt(p.OffsetQuarterDIP, MinOffsetQuarterDIP, MaxOffsetQuarterDIP)
		p.ScaleBasisPoints = clampInt(p.ScaleBasisPoints, MinScaleBasisPoints, MaxScaleBasisPoints)
		// 页面位移与页面缩放严格互斥。
		switch p.ContentStyle {
		case ContentFade:
			p.OffsetQuarterDIP = 0
			p.ScaleBasisPoints = 0
		case ContentShift:
			p.ScaleBasisPoints = 0
		case ContentFocus:
			p.OffsetQuarterDIP = 0
		}
	}
	p.SpeedPercent = clampInt(p.SpeedPercent, MinSpeedPercent, MaxSpeedPercent)
	p.NavigationMS = clampInt(p.NavigationMS, MinNavigationMS, MaxNavigationMS)
	if !p.SurfaceRhythm.Valid() {
		p.SurfaceRhythm = base.SurfaceRhythm
	}
	if !p.Feedback.Valid() {
		p.Feedback = base.Feedback
	}
	if !p.Curve.Valid() {
		p.Curve = base.Curve
	}
	return p
}

// EditableCopy 将任意参数复制为可编辑自定义参数（若当前源自瞬切则切换至清透底座解除全局瞬切）。
func (p Parameters) EditableCopy() Parameters {
	if p.Base == PresetInstant {
		cp := Preset(PresetClear)
		cp.ContentStyle = ContentInstant
		return cp
	}
	return p.Normalized()
}

// BoundedStartScale 按实际容器最大边长收缩起始缩放量，将大窗口单边视觉位移严控在 3 DIP 以内。
// 尚未完成布局测量（尺寸 <= 0）或无需缩放时返回 1（安全回退纯淡入）。
func BoundedStartScale(width, height, startScale float32) float32 {
	extent := max(width, height)
	if extent <= 0 || startScale >= 1 || startScale <= 0 {
		return 1
	}
	delta := 1 - startScale
	maxDelta := float32(6) / extent
	return 1 - min(delta, maxDelta)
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
