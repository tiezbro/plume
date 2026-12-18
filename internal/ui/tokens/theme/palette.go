// palette.go 定义 Plume 全站语义色板 Palette、分层圆角基准、强调色与对比度色阶计算及 Oklab 插值原语。
package theme

import (
	"math"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// CornerRadius 是全站主控件圆角基准（10px，推导克制和谐的 6/8/10/14/18 + 全胶囊 999 分层圆角阶梯）。
const CornerRadius float32 = 10

// Palette 汇总 Plume 全站语义色板、圆角梯度与当前明暗过渡态。
// 本包高内聚管理色板、Oklab 插值、毛玻璃与过渡安全门面，零业务逻辑依赖。
type Palette struct {
	Dark               bool
	DarkMix            float32 // 0.0 = 纯浅色，1.0 = 纯深色；明暗过渡期间在 (0, 1) 平滑推进
	Animating          bool    // 明暗、强调色或对比度处于连续插值期时为 true
	Reduced            bool    // 应用内三态「减少动态效果」最终生效状态（system/on/off）
	Epoch              uint64  // 主题稳态世代号：每次主题切换收敛后递增，防止局部 AnimateColor 从旧主题色回闪
	WindowBg           s.Color
	WindowTint         s.Color
	Shell              s.Color
	Sidebar            s.Color
	SidebarSurface     s.Color
	Card               s.Color
	CardHover          s.Color
	Elevated           s.Color
	Input              s.Color
	Float              s.Color
	Line               s.Color
	LineSoft           s.Color
	LineFloat          s.Color
	SettingsBg         s.Color // 设置弹窗右侧画布底色（默认浅色 #fafbfc，深色/皮肤/自定义基底跟随 Shell）
	SettingsNav        s.Color // 设置弹窗左侧导航底色（默认浅色 #f3f4f7，深色/皮肤/自定义基底跟随 Sidebar）
	SettingsNavActive  s.Color // 设置弹窗左侧导航选中胶囊底色
	SettingsNavHover   s.Color // 设置弹窗左侧导航悬停底色
	SettingsCard       s.Color // 设置页分组卡片表面底色（默认浅色 #ffffff，深色/皮肤/自定义基底跟随 Card）
	SettingsBorder     s.Color // 设置弹窗外框描边色
	SettingsCardBorder s.Color // 设置页分组卡片描边色
	Ink                s.Color
	InkMuted           s.Color
	InkFaint           s.Color
	Icon               s.Color // 全局可交互图标统一默认色（更深沉清晰，悬停/按下统一提亮至 Ink）
	IconMuted          s.Color // 次级装饰图标与折叠指示箭头默认色
	Accent             s.Color
	AccentDim          s.Color
	OnAccent           s.Color
	Violet             s.Color
	Ok                 s.Color
	Warning            s.Color
	Danger             s.Color
	Chart2             s.Color
	Chart3             s.Color
	Chart5             s.Color
	BubbleUserBg       s.Color
	ComposerTray       s.Color
	CodeBg             s.Color
	CodeFg             s.Color
	InlineCodeBg       s.Color
	InlineCodeFg       s.Color
	InlineCodeRing     s.Color
	SkinCodeSize       float32 // 皮肤可选推荐代码字号（0 表示未覆写）
	SkinCodeLineHeight float32 // 皮肤可选推荐代码行高（0 表示未覆写）
	SkinCodeTrackingEm float32 // 皮肤可选推荐代码字距（em）
	BackdropFrom       s.Color
	BackdropTo         s.Color
	BackdropAlpha      float32
	HasSkin            bool
	HasCustomColors    bool

	// 全站克制和谐圆角阶梯（宁克制不臃肿，半径随容器高度严格分层匹配）：
	RXS     float32 // 6px：微标签、状态徽章、小角标、行内短条（禁用于卡片外框）
	RSM     float32 // 8px：小图标钮、紧凑列表行、卡片内小操作按钮（禁用于大弹窗）
	RBtn    float32 // 10px：标准按钮、下拉菜单项、单行输入框、紧凑控制条
	RCard   float32 // 14px：内嵌业务卡片（Agent Plan 计划卡、展开态灵动岛、浮动审批/提问卡、侧边面板卡、菜单浮层）
	RDialog float32 // 18px：全屏大模态弹窗（设置、Cmd+K、换肤工坊、确认弹窗）与底部多行主输入框外框（禁用于矮卡片）
	RBubble float32 // 18px：用户消息气泡（与 RDialog 齐平，避免气泡比大窗更圆）
	RPill   float32 // 999px：全胶囊（仅限高度 <= 28px 的极矮药丸标签、工具胶囊与主次胶囊按钮）
}

// ComputeRadii 根据全站克制圆角规范推导五档阶梯（6 / 8 / 10 / 14 / 18），
// 实现同心嵌套（18px 大窗 → 14px 卡片 → 10px 按钮/菜单项 → 8px 紧凑行 → 6px 微徽章）。
func ComputeRadii() (rXS, rSM, rBtn, rCard, rDialog float32) {
	rXS = 6
	rSM = 8
	rBtn = CornerRadius
	rCard = 14
	rDialog = 18
	return
}

// Lerp 在 [a, b] 间按 t∈[0,1] 线性插值。
func Lerp(a, b, t float32) float32 {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	return a + (b-a)*t
}

// QuantizedDarkMix 将过渡中的 DarkMix 量化为 4 阶步进（0/0.25/0.5/0.75/1），
// 用于会触发整块重排/重新词法高亮的 Markdown 与原生 ui.Theme，兼顾顺滑视觉与极低 CPU 开销。
func QuantizedDarkMix(d float32) float32 {
	if d <= SnapEpsilon {
		return 0
	}
	if d >= 1-SnapEpsilon {
		return 1
	}
	return float32(math.Round(float64(d)*4)) / 4
}

// Compute 计算稳态浅色或深色下的完整语义色板。
func Compute(dark bool, accent s.Color, contrast float64) Palette {
	if accent.A == 0 {
		accent = s.Hex("#339cff")
	}
	rXS, rSM, rBtn, rCard, rDialog := ComputeRadii()
	k := float32(0.5 + contrast)
	if dark {
		bg := s.Hex("#191919")
		fg := s.Hex("#eeeeee")
		// 因为深色下各层级统一向前景提亮以保持对话主区（Shell）最深，所以外圈底色略浅于 Shell。
		windowBg := bg.Mix(fg, 0.03*k)
		sidebarBase := bg.Mix(fg, 0.042*k)
		sidebarSurface := bg.MixOklab(sidebarBase, 0.40)
		floatCol := bg.Mix(fg, 0.10*k)
		cardCol := bg.Mix(fg, 0.03)
		cardHoverCol := fg.Alpha(0.075)
		lineSoftCol := bg.Mix(fg, 0.05*k)
		return Palette{
			Dark:               true,
			DarkMix:            1,
			WindowBg:           windowBg,
			WindowTint:         windowBg.Alpha(0.76),
			Shell:              bg,
			Sidebar:            sidebarBase,
			SidebarSurface:     sidebarSurface,
			Card:               cardCol,
			CardHover:          cardHoverCol,
			Elevated:           fg.Alpha(0.15),
			Input:              bg.Mix(fg, 0.035*k),
			Float:              floatCol,
			Line:               bg.Mix(fg, 0.075*k),
			LineSoft:           lineSoftCol,
			LineFloat:          fg.Alpha(0.10),
			SettingsBg:         bg,
			SettingsNav:        sidebarBase,
			SettingsNavActive:  cardHoverCol,
			SettingsNavHover:   cardHoverCol,
			SettingsCard:       cardCol,
			SettingsBorder:     lineSoftCol,
			SettingsCardBorder: lineSoftCol,
			Ink:                fg,
			InkMuted:           bg.Mix(fg, 0.72),
			InkFaint:           bg.Mix(fg, 0.56),
			Icon:               bg.Mix(fg, 0.80),
			IconMuted:          bg.Mix(fg, 0.64),
			Accent:             accent,
			AccentDim:          accent.Alpha(0.14),
			OnAccent:           ReadableInk(accent, s.Color{}),
			Violet:             s.Hex("#b18cf5"),
			Ok:                 s.Hex("#3ecf8e"),
			Warning:            s.Hex("#fbbf24"),
			Danger:             s.Hex("#f2555a"),
			Chart2:             s.Hex("#42CFAF"),
			Chart3:             s.Hex("#F0BC56"),
			Chart5:             s.Hex("#EC8BB7"),
			BubbleUserBg:       bg.Mix(fg, 0.03),
			ComposerTray:       fg.Alpha(0.05),
			CodeBg:             bg.Mix(s.RGB(0, 0, 0), 0.18),
			CodeFg:             fg,
			InlineCodeBg:       fg.Alpha(0.075),
			InlineCodeFg:       bg.Mix(fg, 0.84),
			BackdropFrom:       bg,
			BackdropTo:         bg,
			RXS:                rXS,
			RSM:                rSM,
			RBtn:               rBtn,
			RCard:              rCard,
			RDialog:            rDialog,
			RBubble:            rDialog,
			RPill:              999,
		}
	}

	bg := s.Hex("#ffffff")
	fg := s.Hex("#262626")
	windowBg := s.Hex("#f7f7f8")
	sidebarBase := bg.Mix(fg, 0.042*k*0.45)
	sidebarSurface := bg.MixOklab(sidebarBase, 0.40)
	return Palette{
		Dark:               false,
		DarkMix:            0,
		WindowBg:           windowBg,
		WindowTint:         bg.Alpha(0.80),
		Shell:              bg,
		Sidebar:            sidebarBase,
		SidebarSurface:     sidebarSurface,
		Card:               bg.Mix(fg, 0.06*k*0.45),
		CardHover:          fg.Alpha(0.05),
		Elevated:           fg.Alpha(0.10),
		Input:              s.Hex("#ffffff"),
		Float:              s.Hex("#ffffff"),
		Line:               bg.Mix(fg, 0.075*k*1.7),
		LineSoft:           bg.Mix(fg, 0.05*k*1.7),
		LineFloat:          fg.Alpha(0.10),
		SettingsBg:         s.RGB(250, 251, 252),
		SettingsNav:        s.RGB(243, 244, 247),
		SettingsNavActive:  s.RGB(255, 255, 255),
		SettingsNavHover:   s.RGBA(15, 23, 42, 0.04),
		SettingsCard:       s.RGB(255, 255, 255),
		SettingsBorder:     s.RGBA(15, 23, 42, 0.08),
		SettingsCardBorder: s.RGBA(15, 23, 42, 0.055),
		Ink:                fg,
		InkMuted:           bg.Mix(fg, 0.72),
		InkFaint:           bg.Mix(fg, 0.54),
		Icon:               bg.Mix(fg, 0.80),
		IconMuted:          bg.Mix(fg, 0.64),
		Accent:             accent,
		AccentDim:          accent.Alpha(0.10),
		OnAccent:           ReadableInk(accent, s.Color{}),
		Violet:             s.Hex("#b18cf5"),
		Ok:                 s.Hex("#3ecf8e"),
		Warning:            s.Hex("#d97706"),
		Danger:             s.Hex("#c92a30"),
		Chart2:             s.Hex("#2BB69B"),
		Chart3:             s.Hex("#E5A93B"),
		Chart5:             s.Hex("#E272A4"),
		BubbleUserBg:       fg.Alpha(0.05),
		ComposerTray:       fg.Alpha(0.03),
		CodeBg:             bg.Mix(s.RGB(0, 0, 0), 0.04),
		CodeFg:             fg,
		InlineCodeBg:       fg.Alpha(0.05),
		InlineCodeFg:       bg.Mix(fg, 0.84),
		BackdropFrom:       bg,
		BackdropTo:         bg,
		RXS:                rXS,
		RSM:                rSM,
		RBtn:               rBtn,
		RCard:              rCard,
		RDialog:            rDialog,
		RBubble:            rDialog,
		RPill:              999,
	}
}

// lightChartColors 与 darkChartColors 定义感知明度均衡的 8 阶 Satin 数据可视化色板，
// 替代高饱和语义告警/危险色（避免浅色下出现暗土棕橙与猪肝红），供全仓原生图表统一消费。
var (
	lightChartColors = [8]s.Color{
		s.Hex("#4F7CFF"), // 沉稳靛蓝
		s.Hex("#2BB69B"), // 清润海沫青
		s.Hex("#8B7CF6"), // 柔雅薰衣草紫
		s.Hex("#F08A6C"), // 明快暖珊瑚桃
		s.Hex("#38A8D8"), // 清透晴空蓝
		s.Hex("#E5A93B"), // 柔亮暖琥珀金
		s.Hex("#E272A4"), // 柔蔷薇粉
		s.Hex("#68B984"), // 柔鼠尾草绿
	}
	darkChartColors = [8]s.Color{
		s.Hex("#6B93FF"),
		s.Hex("#42CFAF"),
		s.Hex("#A495FF"),
		s.Hex("#F59B80"),
		s.Hex("#52BCE8"),
		s.Hex("#F0BC56"),
		s.Hex("#EC8BB7"),
		s.Hex("#7CC998"),
	}
)

// ChartColors 返回随 Palette.DarkMix 在 Oklab 色彩空间平滑插值的 8 阶原生数据可视化柔和色板。
func ChartColors(p Palette) [8]s.Color {
	if p.DarkMix <= SnapEpsilon {
		return lightChartColors
	}
	if p.DarkMix >= 1-SnapEpsilon {
		return darkChartColors
	}
	var out [8]s.Color
	for i := range out {
		out[i] = lightChartColors[i].MixOklab(darkChartColors[i], p.DarkMix)
	}
	return out
}

var (
	lightChartExtColors = [2]s.Color{
		s.Hex("#A78BFA"), // 浅薰衣草紫
		s.Hex("#9CA3AF"), // 柔冷灰
	}
	darkChartExtColors = [2]s.Color{
		s.Hex("#B8A2FF"),
		s.Hex("#7C8594"),
	}
)

// ChartColors10 返回随 Palette.DarkMix 在 Oklab 空间平滑插值的 10 阶 Satin 数据可视化柔和色板，
// 前 8 阶与 ChartColors 完全一致，第 9/10 阶用于 10 类 Token 构成等宽维度图表。
func ChartColors10(p Palette) [10]s.Color {
	base := ChartColors(p)
	var out [10]s.Color
	copy(out[:8], base[:])
	if p.DarkMix <= SnapEpsilon {
		out[8], out[9] = lightChartExtColors[0], lightChartExtColors[1]
		return out
	}
	if p.DarkMix >= 1-SnapEpsilon {
		out[8], out[9] = darkChartExtColors[0], darkChartExtColors[1]
		return out
	}
	out[8] = lightChartExtColors[0].MixOklab(darkChartExtColors[0], p.DarkMix)
	out[9] = lightChartExtColors[1].MixOklab(darkChartExtColors[1], p.DarkMix)
	return out
}

// ChartTones 定义数据可视化专用的柔和 KPI / 状态徽标与单色比例条色板，避免高饱和荧光或深暗土棕色。
type ChartTones struct {
	Success s.Color
	Accent  s.Color
	Amber   s.Color
	Coral   s.Color
	MissBar s.Color
}

var (
	lightChartTones = ChartTones{
		Success: s.Hex("#23A389"),
		Accent:  s.Hex("#4F7CFF"),
		Amber:   s.Hex("#C98A2B"),
		Coral:   s.Hex("#DC6A56"),
		MissBar: s.Hex("#E59F52"),
	}
	darkChartTones = ChartTones{
		Success: s.Hex("#42CFAF"),
		Accent:  s.Hex("#6B93FF"),
		Amber:   s.Hex("#F0BC56"),
		Coral:   s.Hex("#F59B80"),
		MissBar: s.Hex("#E9AD64"),
	}
)

// ChartSoftTones 返回随 Palette.DarkMix 在 Oklab 空间平滑插值的数据可视化柔和状态色板。
func ChartSoftTones(p Palette) ChartTones {
	if p.DarkMix <= SnapEpsilon {
		return lightChartTones
	}
	if p.DarkMix >= 1-SnapEpsilon {
		return darkChartTones
	}
	return ChartTones{
		Success: lightChartTones.Success.MixOklab(darkChartTones.Success, p.DarkMix),
		Accent:  lightChartTones.Accent.MixOklab(darkChartTones.Accent, p.DarkMix),
		Amber:   lightChartTones.Amber.MixOklab(darkChartTones.Amber, p.DarkMix),
		Coral:   lightChartTones.Coral.MixOklab(darkChartTones.Coral, p.DarkMix),
		MissBar: lightChartTones.MissBar.MixOklab(darkChartTones.MissBar, p.DarkMix),
	}
}

// Mix 在感知均匀的 Oklab 色彩空间中对任意两套色板做连续插值，避免 sRGB 混合发灰与亮度断层。
func Mix(from, to Palette, t float32) Palette {
	if t <= SnapEpsilon {
		return from
	}
	if t >= 1-SnapEpsilon {
		return to
	}
	darkMix := Lerp(from.DarkMix, to.DarkMix, t)
	bdAlpha := Lerp(from.BackdropAlpha, to.BackdropAlpha, t)
	var bdFrom, bdTo s.Color
	switch {
	case from.BackdropAlpha <= SnapEpsilon && to.BackdropAlpha > SnapEpsilon:
		bdFrom, bdTo = to.BackdropFrom, to.BackdropTo
	case from.BackdropAlpha > SnapEpsilon && to.BackdropAlpha <= SnapEpsilon:
		bdFrom, bdTo = from.BackdropFrom, from.BackdropTo
	default:
		bdFrom = from.BackdropFrom.MixOklab(to.BackdropFrom, t)
		bdTo = from.BackdropTo.MixOklab(to.BackdropTo, t)
	}
	return Palette{
		Dark:               darkMix >= 0.5,
		DarkMix:            darkMix,
		WindowBg:           from.WindowBg.MixOklab(to.WindowBg, t),
		WindowTint:         from.WindowTint.MixOklab(to.WindowTint, t),
		Shell:              from.Shell.MixOklab(to.Shell, t),
		Sidebar:            from.Sidebar.MixOklab(to.Sidebar, t),
		SidebarSurface:     from.SidebarSurface.MixOklab(to.SidebarSurface, t),
		Card:               from.Card.MixOklab(to.Card, t),
		CardHover:          from.CardHover.MixOklab(to.CardHover, t),
		Elevated:           from.Elevated.MixOklab(to.Elevated, t),
		Input:              from.Input.MixOklab(to.Input, t),
		Float:              from.Float.MixOklab(to.Float, t),
		Line:               from.Line.MixOklab(to.Line, t),
		LineSoft:           from.LineSoft.MixOklab(to.LineSoft, t),
		LineFloat:          from.LineFloat.MixOklab(to.LineFloat, t),
		SettingsBg:         from.SettingsBg.MixOklab(to.SettingsBg, t),
		SettingsNav:        from.SettingsNav.MixOklab(to.SettingsNav, t),
		SettingsNavActive:  from.SettingsNavActive.MixOklab(to.SettingsNavActive, t),
		SettingsNavHover:   from.SettingsNavHover.MixOklab(to.SettingsNavHover, t),
		SettingsCard:       from.SettingsCard.MixOklab(to.SettingsCard, t),
		SettingsBorder:     from.SettingsBorder.MixOklab(to.SettingsBorder, t),
		SettingsCardBorder: from.SettingsCardBorder.MixOklab(to.SettingsCardBorder, t),
		Ink:                from.Ink.MixOklab(to.Ink, t),
		InkMuted:           from.InkMuted.MixOklab(to.InkMuted, t),
		InkFaint:           from.InkFaint.MixOklab(to.InkFaint, t),
		Icon:               from.Icon.MixOklab(to.Icon, t),
		IconMuted:          from.IconMuted.MixOklab(to.IconMuted, t),
		Accent:             from.Accent.MixOklab(to.Accent, t),
		AccentDim:          from.AccentDim.MixOklab(to.AccentDim, t),
		OnAccent:           from.OnAccent.MixOklab(to.OnAccent, t),
		Violet:             from.Violet.MixOklab(to.Violet, t),
		Ok:                 from.Ok.MixOklab(to.Ok, t),
		Warning:            from.Warning.MixOklab(to.Warning, t),
		Danger:             from.Danger.MixOklab(to.Danger, t),
		Chart2:             from.Chart2.MixOklab(to.Chart2, t),
		Chart3:             from.Chart3.MixOklab(to.Chart3, t),
		Chart5:             from.Chart5.MixOklab(to.Chart5, t),
		BubbleUserBg:       from.BubbleUserBg.MixOklab(to.BubbleUserBg, t),
		ComposerTray:       from.ComposerTray.MixOklab(to.ComposerTray, t),
		CodeBg:             from.CodeBg.MixOklab(to.CodeBg, t),
		CodeFg:             from.CodeFg.MixOklab(to.CodeFg, t),
		InlineCodeBg:       from.InlineCodeBg.MixOklab(to.InlineCodeBg, t),
		InlineCodeFg:       from.InlineCodeFg.MixOklab(to.InlineCodeFg, t),
		InlineCodeRing:     from.InlineCodeRing.MixOklab(to.InlineCodeRing, t),
		SkinCodeSize:       Lerp(from.SkinCodeSize, to.SkinCodeSize, t),
		SkinCodeLineHeight: Lerp(from.SkinCodeLineHeight, to.SkinCodeLineHeight, t),
		SkinCodeTrackingEm: Lerp(from.SkinCodeTrackingEm, to.SkinCodeTrackingEm, t),
		BackdropFrom:       bdFrom,
		BackdropTo:         bdTo,
		BackdropAlpha:      bdAlpha,
		HasSkin:            from.HasSkin || to.HasSkin,
		RXS:                Lerp(from.RXS, to.RXS, t),
		RSM:                Lerp(from.RSM, to.RSM, t),
		RBtn:               Lerp(from.RBtn, to.RBtn, t),
		RCard:              Lerp(from.RCard, to.RCard, t),
		RDialog:            Lerp(from.RDialog, to.RDialog, t),
		RBubble:            Lerp(from.RBubble, to.RBubble, t),
		RPill:              Lerp(from.RPill, to.RPill, t),
	}
}

// WindowOuterColor 返回窗口外圈底色：开启 macOS 毛玻璃且处于明暗过渡中时，
// 用平滑钟形包络柔和缓冲底层 NSVisualEffectView 的瞬时切换，过渡完成后无缝恢复清透毛玻璃。
func (p Palette) WindowOuterColor(vibrancy bool) s.Color {
	if !vibrancy {
		return p.WindowBg
	}
	if p.DarkMix <= SnapEpsilon || p.DarkMix >= 1-SnapEpsilon {
		return p.WindowTint
	}
	bell := float32(math.Sin(math.Pi * float64(p.DarkMix)))
	return p.WindowTint.MixOklab(p.WindowBg, bell*0.72)
}

var frostedBackdropShader = shader.MustCompile(`package main

var Tint vec4
var Opacity float

func Fragment(dst vec4, pos vec2) vec4 {
	b := backdropSample(pos)
	srcRGB := b.rgb / max(b.a, 0.001)
	blurLayer := vec4(mix(srcRGB, Tint.rgb, Tint.a), 1.0)
	holeLayer := vec4(Tint.rgb*Tint.a, Tint.a)
	return mix(holeLayer, blurLayer, b.a) * Opacity
}
`)

var (
	frostedTintVar    = frostedBackdropShader.Uniform("Tint")
	frostedOpacityVar = frostedBackdropShader.Uniform("Opacity")
	frostedValuesMu   sync.Mutex
	frostedValuesBuf  = frostedBackdropShader.NewValues()
)

// DrawFrostedSurface 在支持 GPU 时画实时毛玻璃背景，headless/软件渲染时自动回退到纯色填充。
func DrawFrostedSurface(painter *ui.Painter, r ui.Rect, blur float32, tint, fallback s.Color, radius float32) {
	DrawFrostedSurfaceOpacity(painter, r, blur, tint, fallback, radius, 1)
}

// DrawFrostedSurfaceOpacity 按固定模糊半径与整层不透明度 opacity（0..1）绘制实时毛玻璃，
// 用于纯重绘遮罩动画期间还原固定 backdrop-filter 配合整层 opacity 淡入淡出的视觉手感。
func DrawFrostedSurfaceOpacity(painter *ui.Painter, r ui.Rect, blur float32, tint, fallback s.Color, radius, opacity float32) {
	opacity = min(float32(1), max(float32(0), opacity))
	if opacity <= dialogEffectEpsilon {
		return
	}
	if painter.Accelerated() {
		frostedValuesMu.Lock()
		frostedValuesBuf.Color(frostedTintVar, tint)
		frostedValuesBuf.Float(frostedOpacityVar, opacity)
		frostedBackdropShader.Draw(painter, r, shader.Options{
			Radius:       radius,
			BackdropBlur: blur,
			Values:       frostedValuesBuf,
		})
		frostedValuesMu.Unlock()
		return
	}
	if fallback.A == 0 {
		fallback = tint
	}
	if opacity < 1-dialogEffectEpsilon {
		fallback.A = uint8(math.Round(float64(fallback.A) * float64(opacity)))
	}
	painter.Fill(r, fallback, radius)
}

var glassBackdropShader = shader.MustCompile(`package main

var Tint vec4
var Opacity float
var Saturation float
var Brightness float

func Fragment(dst vec4, pos vec2) vec4 {
	b := backdropSample(pos)
	srcRGB := b.rgb / max(b.a, 0.001)
	luma := srcRGB.r*0.2126 + srcRGB.g*0.7152 + srcRGB.b*0.0722
	satRGB := mix(vec3(luma, luma, luma), srcRGB, Saturation) * Brightness
	satRGB = clamp(satRGB, vec3(0.0, 0.0, 0.0), vec3(1.0, 1.0, 1.0))
	blurLayer := vec4(mix(satRGB, Tint.rgb, Tint.a), 1.0)
	holeLayer := vec4(Tint.rgb*Tint.a, Tint.a)
	return mix(holeLayer, blurLayer, b.a) * Opacity
}
`)

var (
	glassTintVar       = glassBackdropShader.Uniform("Tint")
	glassOpacityVar    = glassBackdropShader.Uniform("Opacity")
	glassSaturationVar = glassBackdropShader.Uniform("Saturation")
	glassBrightnessVar = glassBackdropShader.Uniform("Brightness")
	glassValuesBuf     = glassBackdropShader.NewValues()
)

// GlassSurfaceSpec 描述带饱和度与亮度调制的 Satin 实时毛玻璃表面参数。
type GlassSurfaceSpec struct {
	Blur       float32
	Saturation float32
	Brightness float32
	Tint       s.Color
	Fallback   s.Color
	Radius     float32
	Opacity    float32
}

// DrawGlassSurface 在 GPU 加速下绘制带饱和度、亮度调制及内外微描边的毛玻璃表面，软件渲染时平滑回退纯色。
func DrawGlassSurface(painter *ui.Painter, r ui.Rect, spec GlassSurfaceSpec) {
	opacity := min(float32(1), max(float32(0), spec.Opacity))
	if opacity <= dialogEffectEpsilon {
		return
	}
	sat := spec.Saturation
	if sat <= 0 {
		sat = 1
	}
	bright := spec.Brightness
	if bright <= 0 {
		bright = 1
	}
	if painter.Accelerated() {
		frostedValuesMu.Lock()
		glassValuesBuf.Color(glassTintVar, spec.Tint)
		glassValuesBuf.Float(glassOpacityVar, opacity)
		glassValuesBuf.Float(glassSaturationVar, sat)
		glassValuesBuf.Float(glassBrightnessVar, bright)
		glassBackdropShader.Draw(painter, r, shader.Options{
			Radius:       spec.Radius,
			BackdropBlur: spec.Blur,
			Values:       glassValuesBuf,
		})
		frostedValuesMu.Unlock()
	} else {
		fallback := spec.Fallback
		if fallback.A == 0 {
			fallback = spec.Tint
		}
		if opacity < 1-dialogEffectEpsilon {
			fallback.A = uint8(math.Round(float64(fallback.A) * float64(opacity)))
		}
		painter.Fill(r, fallback, spec.Radius)
	}
	// 叠加外暗细边与内亮细边，还原 Satin .sn-glass 在明暗视频画面上的清晰边界。
	painter.Border(r, s.RGBA(0, 0, 0, 0.30*opacity), 0.75, spec.Radius)
	if r.W > 2 && r.H > 2 {
		inner := ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: r.W - 1, H: r.H - 1}
		painter.Border(inner, s.RGBA(255, 255, 255, 0.14*opacity), 0.5, max(float32(0), spec.Radius-0.5))
	}
}
