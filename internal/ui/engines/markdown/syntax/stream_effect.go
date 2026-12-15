// stream_effect.go 定义 5 种流式文字入场效果配置模型、默认值、归一化与 OKLab/Decode 数学计算。
package syntax

import (
	"math"
	"strings"
	"unicode"

	"github.com/egoist/mygo/style"
)

// StreamEffectKind 标识 5 种 AI 流式文字入场视觉效果。
type StreamEffectKind string

const (
	// StreamEffectSoftEdge 彩色柔和前沿淡入（OKLab 渐变前沿）。
	StreamEffectSoftEdge StreamEffectKind = "soft_edge"
	// StreamEffectDecode 尾部字符按宽度分级闪烁解码。
	StreamEffectDecode StreamEffectKind = "decode"
	// StreamEffectPixelTrail 像素拖尾与实心碎块粒子飘散。
	StreamEffectPixelTrail StreamEffectKind = "pixel_trail"
	// StreamEffectBlurIn 原地模糊聚焦淡入（安静默认）。
	StreamEffectBlurIn StreamEffectKind = "blur_in"
	// StreamEffectRise 逐句微幅上浮并伴轻模糊入场。
	StreamEffectRise StreamEffectKind = "rise"
)

// AllStreamEffects 按设置页标签顺序返回全部 5 种流式效果（默认「模糊聚焦」居首）。
var AllStreamEffects = [5]StreamEffectKind{
	StreamEffectBlurIn,
	StreamEffectSoftEdge,
	StreamEffectDecode,
	StreamEffectPixelTrail,
	StreamEffectRise,
}

// StreamUnitKind 标识流式文字每次入场的粒度单位。
type StreamUnitKind string

const (
	// StreamUnitLetter 逐字/逐字母入场。
	StreamUnitLetter StreamUnitKind = "letter"
	// StreamUnitWord 逐词入场（中日韩按单字并携带后置闭标点）。
	StreamUnitWord StreamUnitKind = "word"
	// StreamUnitPhrase 逐句入场（到齐标点后整句出现）。
	StreamUnitPhrase StreamUnitKind = "phrase"
)

// AllStreamUnits 按分段按钮顺序返回全部 3 种流式粒度。
var AllStreamUnits = [3]StreamUnitKind{
	StreamUnitLetter,
	StreamUnitWord,
	StreamUnitPhrase,
}

// 流式等待态指示器样式常量。
const (
	// StreamWaitBrand 默认使用模型厂商微动效 Logo 徽标（无匹配厂商时回落 Plume 徽标）。
	StreamWaitBrand = "brand"
	// StreamWaitOrb 使用 Plume 经典 3D 点阵情绪思考球（thinking-orbs）。
	StreamWaitOrb = "orb"
	// StreamWaitRose 使用零毛刺解析 SDF 三叶玫瑰曲线（r = cos 3θ）。
	StreamWaitRose = "rose"
	// StreamWaitOrbit 使用双倾角椭圆光轨与对向彗尾微粒（双轨星环）。
	StreamWaitOrbit = "orbit"
	// StreamWaitPulse 使用 3×3 对角相位呼吸微粒点阵（韵律矩阵）。
	StreamWaitPulse = "pulse"
)

// AllStreamWaitIndicators 按设置页展示顺序返回全部 5 款流式等待指示器（默认模型 Logo 居首）。
var AllStreamWaitIndicators = [5]string{
	StreamWaitBrand,
	StreamWaitOrb,
	StreamWaitRose,
	StreamWaitOrbit,
	StreamWaitPulse,
}

// SoftEdgeParams 定义 Soft edge 效果的专属参数与通用节奏参数。
type SoftEdgeParams struct {
	Edge    int            `json:"edge"`    // 2–40 chars，默认 18
	Tint    int            `json:"tint"`    // 0–100 %，默认 85
	Colours int            `json:"colours"` // 0–240 deg，默认 140
	Unit    StreamUnitKind `json:"unit"`    // 默认 letter
	Speed   int            `json:"speed"`   // 20–300 ch/s，默认 110
}

// DecodeParams 定义 Decode 效果的专属参数与通用节奏参数。
type DecodeParams struct {
	Tail     int            `json:"tail"`     // 2–30 chars，默认 7
	Flicker  int            `json:"flicker"`  // 20–200 ms，默认 55
	Strength int            `json:"strength"` // 10–100 %，默认 55
	Unit     StreamUnitKind `json:"unit"`     // 默认 letter
	Speed    int            `json:"speed"`    // 20–300 ch/s，默认 110
}

// PixelTrailParams 定义 Pixel trail 效果的专属参数与通用节奏参数。
type PixelTrailParams struct {
	Width     int            `json:"width"`     // 1–12 chars，默认 8
	Pixel     int            `json:"pixel"`     // 1–5 px，默认 3
	Tone      int            `json:"tone"`      // 10–100 %，默认 45
	Particles int            `json:"particles"` // 0–8 each，默认 2
	Unit      StreamUnitKind `json:"unit"`      // 默认 letter
	Speed     int            `json:"speed"`     // 20–300 ch/s，默认 110
}

// BlurInParams 定义 Blur in 效果的专属参数与通用节奏参数。
type BlurInParams struct {
	Duration int            `json:"duration"` // 100–1200 ms，默认 400
	Blur     float64        `json:"blur"`     // 0–8 px，默认 1.5
	Unit     StreamUnitKind `json:"unit"`     // 默认 letter
	Speed    int            `json:"speed"`    // 20–300 ch/s，默认 110
}

// RiseParams 定义 Rise 效果的专属参数与通用节奏参数。
type RiseParams struct {
	Duration int            `json:"duration"` // 100–1200 ms，默认 500
	Distance float64        `json:"distance"` // 0–10 px，默认 2
	Unit     StreamUnitKind `json:"unit"`     // 默认 phrase
	Speed    int            `json:"speed"`    // 20–300 ch/s，默认 110
}

// StreamTextConfig 汇总 5 种流式文字效果的独立参数与当前激活项（纯值类型，可直接信号判等）。
type StreamTextConfig struct {
	Effect        StreamEffectKind `json:"effect"`
	WaitIndicator string           `json:"waitIndicator"`
	SoftEdge      SoftEdgeParams   `json:"softEdge"`
	Decode        DecodeParams     `json:"decode"`
	PixelTrail    PixelTrailParams `json:"pixelTrail"`
	BlurIn        BlurInParams     `json:"blurIn"`
	Rise          RiseParams       `json:"rise"`
}

// DefaultSoftEdgeParams 返回 Soft edge 效果的推荐默认参数。
func DefaultSoftEdgeParams() SoftEdgeParams {
	return SoftEdgeParams{Edge: 18, Tint: 85, Colours: 140, Unit: StreamUnitLetter, Speed: 110}
}

// DefaultDecodeParams 返回 Decode 效果的推荐默认参数。
func DefaultDecodeParams() DecodeParams {
	return DecodeParams{Tail: 7, Flicker: 55, Strength: 55, Unit: StreamUnitLetter, Speed: 110}
}

// DefaultPixelTrailParams 返回 Pixel trail 效果的推荐默认参数。
func DefaultPixelTrailParams() PixelTrailParams {
	return PixelTrailParams{Width: 8, Pixel: 3, Tone: 45, Particles: 2, Unit: StreamUnitLetter, Speed: 110}
}

// DefaultBlurInParams 返回 Blur in 效果的推荐默认参数。
func DefaultBlurInParams() BlurInParams {
	return BlurInParams{Duration: 400, Blur: 1.5, Unit: StreamUnitLetter, Speed: 110}
}

// DefaultRiseParams 返回 Rise 效果的推荐默认参数。
func DefaultRiseParams() RiseParams {
	return RiseParams{Duration: 500, Distance: 2, Unit: StreamUnitPhrase, Speed: 110}
}

// DefaultStreamTextConfig 返回完整的流式文字默认配置（默认模糊聚焦 + 模型 Logo 开头）。
func DefaultStreamTextConfig() StreamTextConfig {
	return StreamTextConfig{
		Effect:        StreamEffectBlurIn,
		WaitIndicator: StreamWaitBrand,
		SoftEdge:      DefaultSoftEdgeParams(),
		Decode:        DefaultDecodeParams(),
		PixelTrail:    DefaultPixelTrailParams(),
		BlurIn:        DefaultBlurInParams(),
		Rise:          DefaultRiseParams(),
	}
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

func clampFloat(v, lo, hi float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func normalizeSpeed(v int) int {
	if v <= 0 {
		return 110
	}
	return clampInt(v, 20, 300)
}

func normalizeUnit(u, fallback StreamUnitKind) StreamUnitKind {
	switch u {
	case StreamUnitLetter, StreamUnitWord, StreamUnitPhrase:
		return u
	default:
		return fallback
	}
}

// NormalizeStreamEffect 归一化效果枚举，非法或空值回落到 Blur in（默认方案）。
func NormalizeStreamEffect(k StreamEffectKind) StreamEffectKind {
	switch k {
	case StreamEffectSoftEdge, StreamEffectDecode, StreamEffectPixelTrail, StreamEffectBlurIn, StreamEffectRise:
		return k
	default:
		return StreamEffectBlurIn
	}
}

// NormalizeWaitIndicator 归一化等待指示器模式，空或未知值回落为 brand（默认模型 Logo）。
func NormalizeWaitIndicator(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case StreamWaitBrand:
		return StreamWaitBrand
	case StreamWaitOrb:
		return StreamWaitOrb
	case StreamWaitRose:
		return StreamWaitRose
	case StreamWaitOrbit:
		return StreamWaitOrbit
	case StreamWaitPulse:
		return StreamWaitPulse
	default:
		return StreamWaitBrand
	}
}

// Normalized 返回字段范围合法化后的配置副本，不覆盖允许合法为 0 的配置值。
func (c StreamTextConfig) Normalized() StreamTextConfig {
	c.Effect = NormalizeStreamEffect(c.Effect)
	c.WaitIndicator = NormalizeWaitIndicator(c.WaitIndicator)

	if c.SoftEdge.Edge <= 0 {
		c.SoftEdge.Edge = DefaultSoftEdgeParams().Edge
	}
	c.SoftEdge.Edge = clampInt(c.SoftEdge.Edge, 2, 40)
	c.SoftEdge.Tint = clampInt(c.SoftEdge.Tint, 0, 100)
	c.SoftEdge.Colours = clampInt(c.SoftEdge.Colours, 0, 240)
	c.SoftEdge.Unit = normalizeUnit(c.SoftEdge.Unit, StreamUnitLetter)
	c.SoftEdge.Speed = normalizeSpeed(c.SoftEdge.Speed)

	if c.Decode.Tail <= 0 {
		c.Decode.Tail = DefaultDecodeParams().Tail
	}
	c.Decode.Tail = clampInt(c.Decode.Tail, 2, 30)
	if c.Decode.Flicker <= 0 {
		c.Decode.Flicker = DefaultDecodeParams().Flicker
	}
	c.Decode.Flicker = clampInt(c.Decode.Flicker, 20, 200)
	if c.Decode.Strength <= 0 {
		c.Decode.Strength = DefaultDecodeParams().Strength
	}
	c.Decode.Strength = clampInt(c.Decode.Strength, 10, 100)
	c.Decode.Unit = normalizeUnit(c.Decode.Unit, StreamUnitLetter)
	c.Decode.Speed = normalizeSpeed(c.Decode.Speed)

	if c.PixelTrail.Width <= 0 {
		c.PixelTrail.Width = DefaultPixelTrailParams().Width
	}
	c.PixelTrail.Width = clampInt(c.PixelTrail.Width, 1, 12)
	if c.PixelTrail.Pixel <= 0 {
		c.PixelTrail.Pixel = DefaultPixelTrailParams().Pixel
	}
	c.PixelTrail.Pixel = clampInt(c.PixelTrail.Pixel, 1, 5)
	if c.PixelTrail.Tone <= 0 {
		c.PixelTrail.Tone = DefaultPixelTrailParams().Tone
	}
	c.PixelTrail.Tone = clampInt(c.PixelTrail.Tone, 10, 100)
	c.PixelTrail.Particles = clampInt(c.PixelTrail.Particles, 0, 8)
	c.PixelTrail.Unit = normalizeUnit(c.PixelTrail.Unit, StreamUnitLetter)
	c.PixelTrail.Speed = normalizeSpeed(c.PixelTrail.Speed)

	if c.BlurIn.Duration <= 0 {
		c.BlurIn.Duration = DefaultBlurInParams().Duration
	}
	c.BlurIn.Duration = clampInt(c.BlurIn.Duration, 100, 1200)
	c.BlurIn.Blur = math.Round(clampFloat(c.BlurIn.Blur, 0, 8)*2) / 2
	c.BlurIn.Unit = normalizeUnit(c.BlurIn.Unit, StreamUnitLetter)
	c.BlurIn.Speed = normalizeSpeed(c.BlurIn.Speed)

	if c.Rise.Duration <= 0 {
		c.Rise.Duration = DefaultRiseParams().Duration
	}
	c.Rise.Duration = clampInt(c.Rise.Duration, 100, 1200)
	c.Rise.Distance = math.Round(clampFloat(c.Rise.Distance, 0, 10)*2) / 2
	c.Rise.Unit = normalizeUnit(c.Rise.Unit, StreamUnitPhrase)
	c.Rise.Speed = normalizeSpeed(c.Rise.Speed)

	return c
}

// ActiveUnit 返回当前激活效果对应的入场粒度。
func (c StreamTextConfig) ActiveUnit() StreamUnitKind {
	switch NormalizeStreamEffect(c.Effect) {
	case StreamEffectDecode:
		return normalizeUnit(c.Decode.Unit, StreamUnitLetter)
	case StreamEffectPixelTrail:
		return normalizeUnit(c.PixelTrail.Unit, StreamUnitLetter)
	case StreamEffectBlurIn:
		return normalizeUnit(c.BlurIn.Unit, StreamUnitLetter)
	case StreamEffectRise:
		return normalizeUnit(c.Rise.Unit, StreamUnitPhrase)
	default:
		return normalizeUnit(c.SoftEdge.Unit, StreamUnitLetter)
	}
}

// ActiveSpeed 返回当前激活效果对应的目标速率（字/秒）。
func (c StreamTextConfig) ActiveSpeed() int {
	switch NormalizeStreamEffect(c.Effect) {
	case StreamEffectDecode:
		return normalizeSpeed(c.Decode.Speed)
	case StreamEffectPixelTrail:
		return normalizeSpeed(c.PixelTrail.Speed)
	case StreamEffectBlurIn:
		return normalizeSpeed(c.BlurIn.Speed)
	case StreamEffectRise:
		return normalizeSpeed(c.Rise.Speed)
	default:
		return normalizeSpeed(c.SoftEdge.Speed)
	}
}

// ResetEffect 将指定效果的参数恢复为推荐默认值并保持其他效果配置不变。
func (c StreamTextConfig) ResetEffect(kind StreamEffectKind) StreamTextConfig {
	switch NormalizeStreamEffect(kind) {
	case StreamEffectSoftEdge:
		c.SoftEdge = DefaultSoftEdgeParams()
	case StreamEffectDecode:
		c.Decode = DefaultDecodeParams()
	case StreamEffectPixelTrail:
		c.PixelTrail = DefaultPixelTrailParams()
	case StreamEffectBlurIn:
		c.BlurIn = DefaultBlurInParams()
	case StreamEffectRise:
		c.Rise = DefaultRiseParams()
	}
	return c.Normalized()
}

// FrontTailRunes 返回基于前沿距离的效果需要前端继续滑出末尾的字符距离。
func (c StreamTextConfig) FrontTailRunes() float64 {
	switch NormalizeStreamEffect(c.Effect) {
	case StreamEffectSoftEdge:
		return math.Ceil(2.4*float64(c.SoftEdge.Edge)) + 1
	case StreamEffectDecode:
		return float64(c.Decode.Tail) + 1
	case StreamEffectPixelTrail:
		fine := (c.PixelTrail.Width + 1) / 2
		return float64(c.PixelTrail.Width+fine) + 1
	default:
		return 0
	}
}

// IsFrontDriven 报告当前效果是否由距前沿的字符距离驱动（Soft edge / Decode / Pixel trail）。
func (c StreamTextConfig) IsFrontDriven() bool {
	switch NormalizeStreamEffect(c.Effect) {
	case StreamEffectSoftEdge, StreamEffectDecode, StreamEffectPixelTrail:
		return true
	default:
		return false
	}
}

// StreamEaseOut 计算标准缓出曲线 cubic-bezier(0, 0, 0.2, 1) 在进度 p ∈ [0, 1] 处的值。
func StreamEaseOut(p float64) float64 {
	if p <= 0 {
		return 0
	}
	if p >= 1 {
		return 1
	}
	t := p
	for i := 0; i < 6; i++ {
		x := t * t * (0.6 + 0.4*t)
		dx := t * (1.2 + 1.2*t)
		if dx < 1e-6 {
			break
		}
		t -= (x - p) / dx
		if t < 0 {
			t = 0
		} else if t > 1 {
			t = 1
		}
	}
	return t * t * (3 - 2*t)
}

// SoftEdgeColor 根据字符距前沿的字符距离 dist、明暗混色系数 darkMix 与参数计算 OKLab 混色与透明度。
func SoftEdgeColor(base style.Color, dist float64, darkMix float32, p SoftEdgeParams) (style.Color, float32) {
	edge := max(2.0, float64(p.Edge))
	if dist <= 0 {
		return base.Alpha(0.02), 0
	}
	alpha := min(1.0, dist/edge)
	u := min(1.0, dist/(2.4*edge))
	if alpha >= 1 && u >= 1 {
		return base, 1
	}
	l := float32(0.62) + (0.80-0.62)*darkMix
	ch := float32(0.21) + (0.15-0.21)*darkMix
	hue := float32(300.0) + float32(p.Colours)*(0.5-float32(u))
	if hue < 0 {
		hue += 360
	}
	accent := style.Oklch(l, ch, hue)
	tintW := float32(p.Tint) / 100.0 * float32(1-u*u)
	mixed := base.MixOklab(accent, tintW)
	return mixed.Alpha(max(float32(0.02), float32(alpha))), float32(alpha)
}

// DecodeColor 根据字符距前沿距离 dist 与明暗混色系数 darkMix 计算解码替身字符的颜色与透明度。
func DecodeColor(dist float64, darkMix float32, p DecodeParams) style.Color {
	tail := max(2.0, float64(p.Tail))
	t := min(1.0, max(0.0, dist/tail))
	l := float32(0.62) + (0.80-0.62)*darkMix
	ch := float32(0.21) + (0.15-0.21)*darkMix
	hue := float32(300.0) + 120.0*(0.5-float32(t))
	alpha := (float32(p.Strength) / 100.0) * (0.55 + 0.45*float32(t))
	return style.Oklch(l, ch, hue).Alpha(alpha)
}

var (
	decodeNormalRunes = []rune("acenorsuvxz0235689=+*")
	decodeNarrowRunes = []rune("il1!:;|.")
	decodeCJKRunes    = []rune("的一是不了人我在有他这为之大来以个中上们")
)

// StreamHash32 计算确定性 32 位无符号哈希，供解码字符与像素粒子挑选复用。
func StreamHash32(a, b uint32) uint32 {
	x := a*0x9e3779b1 ^ (b+0x85ebca77)*0xc2b2ae3d
	x ^= x >> 16
	x *= 0x7feb352d
	x ^= x >> 15
	x *= 0x846ca68b
	x ^= x >> 16
	return x
}

// DecodeStandInRune 按原字符视觉宽度分桶与 (pos, tick) 哈希选择不挤占邻字的替身字符。
func DecodeStandInRune(orig rune, pos, tick int) rune {
	h := StreamHash32(uint32(pos+17), uint32(tick+31))
	switch {
	case unicode.In(orig, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul):
		return decodeCJKRunes[int(h%uint32(len(decodeCJKRunes)))]
	case isNarrowDecodeRune(orig):
		return decodeNarrowRunes[int(h%uint32(len(decodeNarrowRunes)))]
	default:
		return decodeNormalRunes[int(h%uint32(len(decodeNormalRunes)))]
	}
}

func isNarrowDecodeRune(r rune) bool {
	switch r {
	case 'i', 'j', 'l', 'f', 't', 'r', 'I', '1', '!', '.', ',', ';', ':', '\'', '"', '|', '(', ')', '[', ']', '-':
		return true
	default:
		return false
	}
}
