// model_brands.go 提供模型厂商识别、图标、搜索与思考档位元数据。
package kit

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/llm"
	"plume/internal/infra/assets"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// ModelBrand 对应模型菜单识别的厂商键。
type ModelBrand string

const (
	BrandOther       ModelBrand = "other"
	BrandOpenAI      ModelBrand = "openai"
	BrandClaude      ModelBrand = "claude"
	BrandDeepSeek    ModelBrand = "deepseek"
	BrandGemini      ModelBrand = "gemini"
	BrandQwen        ModelBrand = "qwen"
	BrandGrok        ModelBrand = "grok"
	BrandMistral     ModelBrand = "mistral"
	BrandHunyuan     ModelBrand = "hunyuan"
	BrandMiniMax     ModelBrand = "minimax"
	BrandStepFun     ModelBrand = "stepfun"
	BrandGLM         ModelBrand = "glm"
	BrandOpenCode    ModelBrand = "opencode"
	BrandKiro        ModelBrand = "kiro"
	BrandAntigravity ModelBrand = "antigravity"
	BrandPi          ModelBrand = "pi"
)

// BrandSpec 描述单个模型厂商的展示名、单色标记与 SVG 资源。
type BrandSpec struct {
	Name string
	Mono bool
	SVG  *ui.SVG
}

func mustBrandSVG(key string) *ui.SVG {
	raw, ok := assets.BrandSVG(key)
	if !ok {
		panic("missing embedded brand svg: " + key)
	}
	return ui.MustParseSVG(raw)
}

// BrandMarks 映射已知厂商键到对应内嵌图标规格。
var BrandMarks = map[ModelBrand]BrandSpec{
	BrandOpenAI:      {Name: "OpenAI", Mono: true, SVG: mustBrandSVG("openai")},
	BrandClaude:      {Name: "Claude", SVG: mustBrandSVG("claude")},
	BrandDeepSeek:    {Name: "DeepSeek", SVG: mustBrandSVG("deepseek")},
	BrandGemini:      {Name: "Gemini", SVG: mustBrandSVG("gemini")},
	BrandQwen:        {Name: "Qwen", SVG: mustBrandSVG("qwen")},
	BrandGrok:        {Name: "Grok", Mono: true, SVG: mustBrandSVG("grok")},
	BrandMistral:     {Name: "Mistral", SVG: mustBrandSVG("mistral")},
	BrandHunyuan:     {Name: "Hunyuan", SVG: mustBrandSVG("hunyuan")},
	BrandMiniMax:     {Name: "MiniMax", SVG: mustBrandSVG("minimax")},
	BrandStepFun:     {Name: "StepFun", SVG: mustBrandSVG("stepfun")},
	BrandGLM:         {Name: "GLM", Mono: true, SVG: mustBrandSVG("glm")},
	BrandOpenCode:    {Name: "OpenCode", Mono: true, SVG: mustBrandSVG("opencode")},
	BrandKiro:        {Name: "Kiro", SVG: mustBrandSVG("kiro")},
	BrandAntigravity: {Name: "Antigravity", Mono: true, SVG: mustBrandSVG("antigravity")},
	BrandPi:          {Name: "Pi", Mono: true, SVG: mustBrandSVG("pi")},
}

var brandRules = []struct {
	brand ModelBrand
	re    *regexp.Regexp
}{
	{BrandDeepSeek, regexp.MustCompile(`deepseek`)},
	{BrandClaude, regexp.MustCompile(`claude|anthropic|\bopus\b|\bsonnet\b|\bhaiku\b`)},
	{BrandMiniMax, regexp.MustCompile(`minimax|abab`)},
	{BrandStepFun, regexp.MustCompile(`stepfun|step-|阶跃`)},
	{BrandQwen, regexp.MustCompile(`qwen|qwq|qvq|tongyi|通义|千问`)},
	{BrandGemini, regexp.MustCompile(`gemini|gemma|\bpalm\b`)},
	{BrandGrok, regexp.MustCompile(`\bgrok\b|\bxai\b`)},
	{BrandMistral, regexp.MustCompile(`mistral|mixtral|codestral|devstral|magistral|ministral|pixtral`)},
	{BrandHunyuan, regexp.MustCompile(`hunyuan|混元`)},
	{BrandGLM, regexp.MustCompile(`\bglm|chatglm|zhipu|智谱`)},
	{BrandOpenAI, regexp.MustCompile(`openai|chatgpt|\bgpt|codex|davinci|\bo[1345](?:-[a-z]+)*\b`)},
	{BrandOpenCode, regexp.MustCompile(`opencode`)},
	{BrandKiro, regexp.MustCompile(`\bkiro\b|kiro[-_/]`)},
	{BrandAntigravity, regexp.MustCompile(`antigravity`)},
	{BrandPi, regexp.MustCompile(`(?:^|[\s._/-])pi(?:[\s._/-](?:coding|agent|mono)|$)|pi-coding-agent`)},
}

// BrandOfModel 根据模型 ID 与展示名识别所属厂商键。
func BrandOfModel(modelID, displayName string) ModelBrand {
	haystack := strings.ToLower(strings.TrimSpace(modelID + " " + displayName))
	if haystack == "" {
		return BrandOther
	}
	for _, r := range brandRules {
		if r.re.MatchString(haystack) {
			return r.brand
		}
	}
	return BrandOther
}

// BrandDisplayName 返回厂商本地化显示名称。
func BrandDisplayName(m locales.Messages, brand ModelBrand) string {
	if spec, ok := BrandMarks[brand]; ok {
		return spec.Name
	}
	return m.ModelBrandOther()
}

// BuildModelBrandIcon 渲染单色或彩色厂商图标，未知厂商退回通用 Box 图标。
func BuildModelBrandIcon(brand ModelBrand, size float32) ui.Element {
	r := theme.Reader()
	spec, ok := BrandMarks[brand]
	if !ok || spec.SVG == nil {
		return ui.Icon(icons.Box).Style(s.Width(size), s.Height(size), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Icon })), s.NoShrink(true))
	}
	if spec.Mono {
		return ui.Icon(spec.SVG).Style(s.Width(size), s.Height(size), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })), s.NoShrink(true))
	}
	return ui.Image(spec.SVG).Style(s.Width(size), s.Height(size), s.NoShrink(true))
}

// BuildModelBrandIconMuted 渲染禁用态低饱和灰化厂商图标：纯轮廓厂商单色着 InkFaint，双色圆底标降透明。
func BuildModelBrandIconMuted(brand ModelBrand, size float32) ui.Element {
	r := theme.Reader()
	faint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	spec, ok := BrandMarks[brand]
	if !ok || spec.SVG == nil {
		return ui.Icon(icons.Box).Style(s.Width(size), s.Height(size), s.TextColor(faint), s.NoShrink(true))
	}
	if brand == BrandHunyuan || brand == BrandStepFun {
		return ui.Image(spec.SVG).Style(s.Width(size), s.Height(size), s.Opacity(0.45), s.NoShrink(true))
	}
	return ui.Icon(spec.SVG).Style(s.Width(size), s.Height(size), s.TextColor(faint), s.NoShrink(true))
}

var (
	plumeBrandMarkOnce  sync.Once
	plumeBrandMarkLight *ui.Bitmap
	plumeBrandMarkDark  *ui.Bitmap
)

func plumeBrandMarkBitmaps() (light, dark *ui.Bitmap) {
	plumeBrandMarkOnce.Do(func() {
		src, err := png.Decode(bytes.NewReader(assets.BrandLogoPNG()))
		if err != nil {
			return
		}
		plumeBrandMarkLight = encodePlumeBrandMarkBitmap(src, false)
		plumeBrandMarkDark = encodePlumeBrandMarkBitmap(src, true)
	})
	return plumeBrandMarkLight, plumeBrandMarkDark
}

func encodePlumeBrandMarkBitmap(src image.Image, dark bool) *ui.Bitmap {
	b := src.Bounds()
	minY, maxY := b.Max.Y, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := src.At(x, y).RGBA(); a > 0x0400 {
				minY, maxY = min(minY, y), max(maxY, y)
			}
		}
	}
	if minY >= maxY {
		minY, maxY = b.Min.Y, b.Max.Y-1
	}
	spanY := float64(max(1, maxY-minY))
	type shadeSpec struct {
		topR, topG, topB float64
		botR, botG, botB float64
		lumaWeight       float64
	}
	spec := shadeSpec{
		topR: 52.0, topG: 56.0, topB: 64.0,
		botR: 112.0, botG: 118.0, botB: 128.0,
		lumaWeight: 28.0,
	}
	if dark {
		spec = shadeSpec{
			topR: 244.0, topG: 245.0, topB: 248.0,
			botR: 184.0, botG: 190.0, botB: 200.0,
			lumaWeight: 26.0,
		}
	}
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	clamp := func(v float64) uint8 { return uint8(math.Round(min(255, max(0, v)))) }
	for y := b.Min.Y; y < b.Max.Y; y++ {
		ty := math.Min(1, math.Max(0, float64(y-minY)/spanY))
		baseR := spec.topR + (spec.botR-spec.topR)*ty
		baseG := spec.topG + (spec.botG-spec.topG)*ty
		baseB := spec.topB + (spec.botB-spec.topB)*ty
		alphaMul := 0.98 - 0.18*ty
		for x := b.Min.X; x < b.Max.X; x++ {
			r16, g16, b16, a16 := src.At(x, y).RGBA()
			if a16 == 0 {
				continue
			}
			fa := float64(a16)
			luma := 0.299*(float64(r16)/fa) + 0.587*(float64(g16)/fa) + 0.114*(float64(b16)/fa)
			shade := (luma - 0.52) * spec.lumaWeight
			if outA := clamp((fa / 65535.0) * alphaMul * 255.0); outA > 0 {
				dst.SetNRGBA(x-b.Min.X, y-b.Min.Y, color.NRGBA{
					R: clamp(baseR + shade), G: clamp(baseG + shade), B: clamp(baseB + shade), A: outA,
				})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil
	}
	bmp, err := ui.DecodeBitmap(buf.Bytes())
	if err != nil {
		return nil
	}
	return bmp
}

func plumeBrandMarkTransform(elapsed time.Duration, active, hovered, reduced bool) (dy, rotDeg, scale, opacity float32) {
	if reduced {
		return 0, 0, 1, 1
	}
	if active {
		const cycleMs = 1800.0
		ms := math.Mod(float64(max(time.Duration(0), elapsed).Milliseconds()), cycleMs)
		phase := (ms / cycleMs) * 2 * math.Pi
		wave := float32(math.Sin(phase))
		sway := float32(math.Sin(phase - 0.65))
		breath := float32(0.5 + 0.5*math.Sin(phase-math.Pi/2))
		dy = -1.2 * wave
		rotDeg = 4.8 * sway
		scale = 1.0 + 0.042*wave
		opacity = 0.74 + 0.26*breath
		if hovered {
			scale += 0.04
			opacity = 1
		}
		return dy, rotDeg, scale, opacity
	}
	if hovered {
		return -1.0, -6.0, 1.09, 1
	}
	return 0, 0, 1, 1
}

func readBoolVal[V ui.BoolValue](v V) (func() bool, bool) {
	switch x := any(v).(type) {
	case bool:
		return func() bool { return x }, true
	case func() bool:
		if x == nil {
			return func() bool { return false }, true
		}
		return x, false
	case *ui.Signal[bool]:
		return x.Get, false
	case *ui.Memo[bool]:
		return x.Get, false
	case *ui.Async[bool]:
		return x.Get, false
	default:
		return func() bool { return false }, true
	}
}

func attachBrandMarkMotion[A, H ui.BoolValue](
	mark ui.Element, active A, hovered H, reduced bool,
	sample func(elapsed time.Duration, active, hovered, red bool) (dy, rotDeg, scale, opacity float32),
) {
	readActive, activeStatic := readBoolVal(active)
	readHovered, hoveredStatic := readBoolVal(hovered)
	redFn := theme.Reduced()
	readRed := func() bool { return reduced || redFn() }
	c := ui.Current()
	t0 := c.Now()
	initActive, initHovered, initRed := ui.Untrack(readActive), ui.Untrack(readHovered), ui.Untrack(readRed)
	dy0, rot0, sc0, op0 := sample(0, initActive, initHovered, initRed)
	poseSig, opSig := ui.NewSignal(s.Transform{Y: dy0, Rotate: rot0, Scale: sc0}), ui.NewSignal(op0)
	mark.Style(ui.LivePose(poseSig), ui.LiveOpacity(opSig))

	curActive, curHovered, curRed := initActive, initHovered, initRed
	loop := ui.OnFrame(func(f ui.Frame) bool {
		if !curActive || curRed {
			return false
		}
		dy, rot, sc, op := sample(max(time.Duration(0), f.Now.Sub(t0)), true, curHovered, false)
		poseSig.Set(s.Transform{Y: dy, Rotate: rot, Scale: sc})
		opSig.Set(op)
		return true
	})
	if !initActive || initRed {
		loop.Stop()
	}
	ui.OnCleanup(loop.Stop)

	if activeStatic && hoveredStatic && (reduced || !theme.IsBound() || (!initActive && !initHovered)) {
		return
	}
	type stateTri struct{ active, hovered, red bool }
	ui.Watch(func() stateTri {
		return stateTri{readActive(), readHovered(), readRed()}
	}, func(next, _ stateTri) {
		wasMoving := curActive && !curRed
		curActive, curHovered, curRed = next.active, next.hovered, next.red
		if next.active && !next.red {
			if !wasMoving {
				t0 = c.Now()
			}
			loop.Start()
			return
		}
		loop.Stop()
		dy, rot, sc, op := sample(0, next.active, next.hovered, next.red)
		poseSig.Set(s.Transform{Y: dy, Rotate: rot, Scale: sc})
		opSig.Set(op)
	})
}

// DrawPlumeBrandMark 渲染无圆圈底、纯透明本体的 Plume 双瓣羽毛微动效徽标（自动按 DarkMix 平滑切换明暗）。
func DrawPlumeBrandMark[A, H ui.BoolValue](key string, size float32, active A, hovered H, reduced bool) ui.Element {
	if size <= 0 {
		size = 20
	}
	r := theme.Reader()
	host := ui.Box().Key(key).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Label("Plume")
	lightBmp, darkBmp := plumeBrandMarkBitmaps()
	host.Children(func() {
		iconSide := max(float32(15), size*0.86)
		mark := ui.Box().Key(key+"-mark").Style(s.Width(iconSide), s.Height(iconSide), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center))
		attachBrandMarkMotion(mark, active, hovered, reduced, plumeBrandMarkTransform)
		mark.Children(func() {
			if lightBmp != nil {
				ui.Show(func() bool { return r.Get().DarkMix < 0.999 }, func() {
					ui.Image(lightBmp).Fit(ui.Contain).Key(key+"-light").Style(
						s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill),
						s.Opacity(func() float32 { return 1 - r.Get().DarkMix }),
					)
				})
			}
			if darkBmp != nil {
				ui.Show(func() bool { return r.Get().DarkMix > 0.001 }, func() {
					ui.Image(darkBmp).Fit(ui.Contain).Key(key+"-dark").Style(
						s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill),
						s.Opacity(func() float32 { return r.Get().DarkMix }),
					)
				})
			}
		})
	})
	return host
}

// DrawModelBrandMark 按当前消息/会话实际使用的模型动态渲染对应的官方厂商微动效徽标（透明无圆圈底）；
// 未识别出具体模型厂商时自动回退至纯净 Plume 羽毛微动效徽标。
func DrawModelBrandMark[A, H ui.BoolValue](key, modelID, displayName string, size float32, active A, hovered H, reduced bool) ui.Element {
	brand := BrandOfModel(modelID, displayName)
	spec, ok := BrandMarks[brand]
	if !ok || spec.SVG == nil {
		return DrawPlumeBrandMark(key, size, active, hovered, reduced)
	}
	if size <= 0 {
		size = 20
	}
	r := theme.Reader()
	host := ui.Box().Key(key).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Label(spec.Name)
	sampleFn := func(elapsed time.Duration, act, hov, red bool) (dy, rotDeg, scale, opacity float32) {
		if brand == BrandOpenAI || brand == BrandClaude {
			if red {
				return 0, 0, 1, 1
			}
			if act {
				const spinMs, breathMs = 5400.0, 1800.0
				spinPhase := math.Mod(float64(elapsed.Milliseconds()), spinMs) / spinMs
				breathPhase := (math.Mod(float64(elapsed.Milliseconds()), breathMs) / breathMs) * 2 * math.Pi
				rotDeg = float32(spinPhase * 360.0)
				scale = 1.0 + 0.036*float32(math.Sin(breathPhase))
				opacity = 0.84 + 0.16*float32(0.5+0.5*math.Sin(breathPhase-math.Pi/2))
				if hov {
					scale, opacity = scale+0.05, 1
				}
				return 0, rotDeg, scale, opacity
			}
			if hov {
				return 0, 18, 1.09, 1
			}
			return 0, 0, 1, 1
		}
		return plumeBrandMarkTransform(elapsed, act, hov, red)
	}
	host.Children(func() {
		iconSide := max(float32(15), size*0.82)
		mark := ui.Box().Key(key+"-mark").Style(s.Width(iconSide), s.Height(iconSide), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center))
		attachBrandMarkMotion(mark, active, hovered, reduced, sampleFn)
		mark.Children(func() {
			if spec.Mono {
				ui.Icon(spec.SVG).Key(key+"-svg").Style(s.Width(iconSide), s.Height(iconSide), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
				return
			}
			ui.Image(spec.SVG).Fit(ui.Contain).Key(key+"-svg").Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill))
		})
	})
	return host
}

// NormalizeModelSearch 统一处理模型名、标识和提供商搜索中的大小写及分隔符。
func NormalizeModelSearch(str string) string {
	str = strings.ToLower(strings.TrimSpace(str))
	var b strings.Builder
	b.Grow(len(str))
	for _, r := range str {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '_' || r == '-' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// TrackModelName 按首次出现的供应商判定跨供应商重名，返回用于展示查找的键。
func TrackModelName(owners map[string]string, clashes map[string]bool, name, provider string) string {
	key := strings.ToLower(strings.TrimSpace(name))
	if owner, ok := owners[key]; !ok {
		owners[key] = provider
	} else if owner != provider {
		clashes[key] = true
	}
	return key
}

// ThinkingOption 描述单个推理强度档位及其标题/说明生成器。
type ThinkingOption struct {
	Value  llm.ThinkingEffort
	Label  func(locales.Messages) string
	Detail func(locales.Messages) string
}

func newThinkingOption(
	value llm.ThinkingEffort,
	label func(locales.Messages) string,
	detail func(locales.Messages) string,
) ThinkingOption {
	return ThinkingOption{Value: value, Label: label, Detail: detail}
}

// ThinkingOptions 保持默认四档顺序，避免既有偏好与菜单位置失配。
var ThinkingOptions = []ThinkingOption{
	newThinkingOption(llm.ThinkingOff, locales.Messages.SettingsThinkingOff, locales.Messages.EffortOffDetail),
	newThinkingOption(llm.ThinkingLow, locales.Messages.SettingsThinkingLow, locales.Messages.EffortLowDetail),
	newThinkingOption(llm.ThinkingMedium, locales.Messages.SettingsThinkingMedium, locales.Messages.EffortMediumDetail),
	newThinkingOption(llm.ThinkingHigh, locales.Messages.SettingsThinkingHigh, locales.Messages.EffortHighDetail),
}

var standardThinkingOptions = []ThinkingOption{
	ThinkingOptions[0],
	newThinkingOption(llm.ThinkingMinimal, locales.Messages.SettingsThinkingMinimal, locales.Messages.EffortMinimalDetail),
	ThinkingOptions[1],
	ThinkingOptions[2],
	ThinkingOptions[3],
	newThinkingOption(llm.ThinkingXHigh, locales.Messages.SettingsThinkingXHigh, locales.Messages.EffortXHighDetail),
	newThinkingOption(llm.ThinkingMax, locales.Messages.SettingsThinkingMax, locales.Messages.EffortMaxDetail),
	newThinkingOption(llm.ThinkingUltra, locales.Messages.SettingsThinkingUltra, locales.Messages.EffortUltraDetail),
}

// ThinkingEffortIndex 返回推理强度在默认四档中的下标。
func ThinkingEffortIndex(e llm.ThinkingEffort) int {
	norm := llm.NormalizeThinkingEffort(e)
	for i, opt := range ThinkingOptions {
		if opt.Value == norm {
			return i
		}
	}
	return 0
}

// ThinkingEffortOption 返回推理强度对应的标准选项元信息。
func ThinkingEffortOption(e llm.ThinkingEffort) ThinkingOption {
	norm := llm.NormalizeThinkingEffort(e)
	for _, option := range standardThinkingOptions {
		if option.Value == norm {
			return option
		}
	}
	return standardThinkingOptions[0]
}

// ThinkingOptionIndex 返回推理强度在模型候选档位列表中的最佳匹配下标。
func ThinkingOptionIndex(e llm.ThinkingEffort, options []ThinkingOption) int {
	if len(options) == 0 {
		return 0
	}
	e = llm.NormalizeThinkingEffort(e)
	for i, option := range options {
		if option.Value == e {
			return i
		}
	}
	llmOpts := make([]llm.ThinkingOption, len(options))
	for i, opt := range options {
		llmOpts[i] = llm.ThinkingOption{ID: opt.Value}
	}
	resolved := llm.ResolveThinkingOption(e, llmOpts)
	for i, option := range options {
		if option.Value == resolved.ID {
			return i
		}
	}
	return 0
}

// ThinkingOptionsForModel 根据模型是否支持思考及其自定义档位列表返回可展示的档位切片。
func ThinkingOptionsForModel(supportsThinking bool, configured []llm.ThinkingOption) []ThinkingOption {
	if !supportsThinking {
		return []ThinkingOption{ThinkingOptions[0]}
	}
	if len(configured) == 0 {
		return standardThinkingOptions
	}
	options := make([]ThinkingOption, 0, len(configured))
	for _, item := range configured {
		if standard := thinkingOptionByValue(item.ID); standard != nil {
			options = append(options, *standard)
			continue
		}
		label := item.Label
		detail := item.Detail
		if label == "" {
			label = string(item.ID)
		}
		if detail == "" {
			detail = string(item.ID)
		}
		options = append(options, ThinkingOption{
			Value:  item.ID,
			Label:  func(locales.Messages) string { return label },
			Detail: func(locales.Messages) string { return detail },
		})
	}
	if len(options) == 0 {
		return []ThinkingOption{ThinkingOptions[0]}
	}
	return options
}

func thinkingOptionByValue(value llm.ThinkingEffort) *ThinkingOption {
	for i := range standardThinkingOptions {
		if standardThinkingOptions[i].Value == value {
			return &standardThinkingOptions[i]
		}
	}
	return nil
}
