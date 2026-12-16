// tokens.go 定义 Plume UI 设计系统的统一视觉令牌：字阶、间距刻度、控件高度与 1.0 动效降级原语。
// 所有 internal/ui/* 组件与业务界面应优先引用本文件常量，杜绝散落魔法数字。
package theme

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 字阶刻度（对齐 Satin 桌面产品字阶，正文字重以 400/500/600 三档为主）。
const (
	FontDisplay float32 = 24
	FontH1      float32 = 20
	FontH2      float32 = 16
	FontH3      float32 = 14.5
	FontTitle   float32 = 14
	FontBody    float32 = 13.5
	FontControl float32 = 13
	FontSmall   float32 = 12.5
	FontCaption float32 = 12
	FontLabel   float32 = 11.5
	FontMicro   float32 = 10.5
)

// 标准字重三档（避免滥用 700/800 造成界面视觉沉重）。
const (
	WeightRegular  s.Weight = s.Regular
	WeightMedium   s.Weight = s.Medium
	WeightSemibold s.Weight = s.Semibold
)

// 间距刻度（4px 主阶梯；16 以下保留 2px 档仅用于控件内部紧凑排版）。
const (
	Space2  float32 = 2
	Space4  float32 = 4
	Space6  float32 = 6
	Space8  float32 = 8
	Space10 float32 = 10
	Space12 float32 = 12
	Space16 float32 = 16
	Space20 float32 = 20
	Space24 float32 = 24
	Space32 float32 = 32
)

// 控件高度档位（按钮、输入框、分段器、列表行共享统一节奏）。
const (
	HeightXS      float32 = 22 // 紧凑标签/内联小药丸
	HeightSM      float32 = 24 // 行内微型动作按钮/紧凑分段器
	HeightCompact float32 = 26 // 芯片选项/紧凑表单项
	HeightMD      float32 = 28 // 常规工具栏/面板/表格内按钮与搜索框
	HeightDefault float32 = 30 // 常规表单输入框/分段器/审批按钮
	HeightForm    float32 = 32 // 弹窗标准输入框/主导航图标钮
	HeightLG      float32 = 34 // 弹窗底部主操作按钮/浮层搜索条
)

// 面板与卡片布局基准（供分栏、浮层与窗口边界计算复用）。
const (
	CardInset float32 = 4
)

// 预设强调色（唯一色值源，供外观设置与主题计算复用，禁止业务层散落硬编码 #hex）。
var (
	AccentBlue    = s.Hex("#339cff")
	AccentViolet  = s.Hex("#8b5cf6")
	AccentEmerald = s.Hex("#10b981")
	AccentAmber   = s.Hex("#f59e0b")
	AccentRose    = s.Hex("#f43f5e")
)

// AppearancePreset 描述外观设置页内置的一组浅色或深色主题三色预设（强调色、背景、前景）。
type AppearancePreset struct {
	ID      string
	Label   string
	Accent  string
	Bg      string
	Fg      string
	Preview s.Color
}

// LightAppearancePresets 与 DarkAppearancePresets 集中提供外观设置页内置浅/深主题配色预设（唯一色值源）。
var (
	LightAppearancePresets = []AppearancePreset{
		{ID: "plume-light", Label: "Plume", Accent: "#007AFF", Bg: DefaultLightBgHex, Fg: DefaultLightFgHex, Preview: s.Hex("#007AFF")},
		{ID: "paper", Label: "Paper", Accent: "#6E6E73", Bg: "#FAF9F6", Fg: "#242424", Preview: s.Hex("#6E6E73")},
		{ID: "sage", Label: "Sage", Accent: "#1F9D6B", Bg: "#F4F9F6", Fg: "#1B2B23", Preview: s.Hex("#1F9D6B")},
		{ID: "apricot", Label: "Apricot", Accent: "#E06D2B", Bg: "#FBF7F4", Fg: "#2D211B", Preview: s.Hex("#E06D2B")},
	}
	DarkAppearancePresets = []AppearancePreset{
		{ID: "plume", Label: "Plume", Accent: "#339CFF", Bg: DefaultDarkBgHex, Fg: DefaultDarkFgHex, Preview: AccentBlue},
		{ID: "graphite", Label: "Graphite", Accent: "#8E8E93", Bg: "#1C1C1E", Fg: "#F2F2F7", Preview: s.Hex("#8E8E93")},
		{ID: "moss", Label: "Moss", Accent: "#3ECF8E", Bg: "#121614", Fg: "#E6F2EC", Preview: s.Hex("#3ECF8E")},
		{ID: "ember", Label: "Ember", Accent: "#FF8B3D", Bg: "#1A1412", Fg: "#F5E9E2", Preview: s.Hex("#FF8B3D")},
	}
)

// TerminalPalette 描述终端面板浅/深模式下的默认背景、前景、选区与 ANSI 16 色槽。
type TerminalPalette struct {
	Background s.Color
	Foreground s.Color
	Selection  s.Color
	ANSI       [16]s.Color
}

// TerminalLightPalette 与 TerminalDarkPalette 为 Plume 终端唯一 ANSI 16 色令牌源（对齐旧 look.ts，不随强调色偏移）。
var (
	TerminalLightPalette = TerminalPalette{
		Background: s.Hex(DefaultLightBgHex),
		Foreground: s.Hex(DefaultLightFgHex),
		Selection:  s.RGBA(0, 0, 0, 0.12),
		ANSI: [16]s.Color{
			s.Hex("#2c2c2c"), s.Hex("#c8402f"), s.Hex("#33803f"), s.Hex("#9a6a00"),
			s.Hex("#2b62c6"), s.Hex("#8a45a5"), s.Hex("#0f7d78"), s.Hex("#5f5f5f"),
			s.Hex("#8a8a8a"), s.Hex("#d94f3d"), s.Hex("#3d9950"), s.Hex("#b07d0d"),
			s.Hex("#3a76dd"), s.Hex("#9d59b8"), s.Hex("#12938d"), s.Hex("#2c2c2c"),
		},
	}
	TerminalDarkPalette = TerminalPalette{
		Background: s.Hex(DefaultDarkBgHex),
		Foreground: s.Hex(DefaultDarkFgHex),
		Selection:  s.RGBA(255, 255, 255, 0.16),
		ANSI: [16]s.Color{
			s.Hex("#3b3b3b"), s.Hex("#f07171"), s.Hex("#7fc98a"), s.Hex("#e3c07b"),
			s.Hex("#79b8ff"), s.Hex("#c39ac9"), s.Hex("#6fd2c8"), s.Hex("#d6d6d6"),
			s.Hex("#6b6b6b"), s.Hex("#ff8f8f"), s.Hex("#98e3a3"), s.Hex("#f2d69a"),
			s.Hex("#9ecbff"), s.Hex("#d6b3db"), s.Hex("#8fe4db"), s.Hex("#ffffff"),
		},
	}
)

// FolderIconColor 返回文件签与文件树中目录图标的语义蓝灰，随明暗平滑过渡。
func FolderIconColor(darkMix float32) s.Color {
	return s.Hex("#6f8ab0").MixOklab(s.Hex("#93aed6"), darkMix)
}

// FileExtColor 返回常见源代码与资源扩展名的语义图标色（集中于 theme 令牌源）。
func FileExtColor(ext string, p Palette) s.Color {
	switch ext {
	case ".go":
		return s.Hex("#1c7d8e").MixOklab(s.Hex("#5ec4d6"), p.DarkMix)
	case ".ts", ".tsx", ".cpp", ".hpp":
		return s.Hex("#2f74c0").MixOklab(s.Hex("#63a6e8"), p.DarkMix)
	case ".js", ".jsx", ".mjs", ".cjs":
		return s.Hex("#b8860b").MixOklab(s.Hex("#f7df1e"), p.DarkMix)
	case ".py":
		return s.Hex("#2f6fa8").MixOklab(s.Hex("#6fa8dc"), p.DarkMix)
	case ".rs":
		return s.Hex("#a3562a").MixOklab(s.Hex("#dd9160"), p.DarkMix)
	case ".java":
		return s.Hex("#a8442a").MixOklab(s.Hex("#e08668"), p.DarkMix)
	case ".kt":
		return p.Violet
	case ".swift":
		return s.Hex("#c1502a").MixOklab(s.Hex("#ec8a63"), p.DarkMix)
	case ".c", ".h":
		return s.Hex("#4a6f9c").MixOklab(s.Hex("#8fb2dd"), p.DarkMix)
	case ".cs":
		return s.Hex("#4a8a3a").MixOklab(s.Hex("#8ccb73"), p.DarkMix)
	case ".rb":
		return s.Hex("#a8242a").MixOklab(s.Hex("#e06d72"), p.DarkMix)
	case ".php":
		return s.Hex("#5b6ba8").MixOklab(s.Hex("#98a6e0"), p.DarkMix)
	case ".sql":
		return s.Hex("#b0632a").MixOklab(s.Hex("#e0955c"), p.DarkMix)
	case ".json", ".jsonc", ".yaml", ".yml", ".toml":
		return p.Warning
	case ".sh", ".bash", ".zsh":
		return p.Ok
	case ".css", ".scss", ".less":
		return p.Violet
	case ".html", ".htm", ".xml":
		return s.Hex("#c1502a").MixOklab(s.Hex("#ec8a63"), p.DarkMix)
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return p.Accent
	default:
		return p.InkMuted
	}
}

// AttachmentKindColor 返回附件门类的约定语义色（与 Electron FileKindIcon KIND_LOOK 对齐，集中于 theme 令牌源）。
func AttachmentKindColor(kind string, p Palette) s.Color {
	switch kind {
	case "image":
		return s.Hex("#8b5cf6")
	case "video":
		return s.Hex("#ec4899")
	case "audio":
		return s.Hex("#f59e0b")
	case "pdf":
		return s.Hex("#ef4444")
	case "word":
		return s.Hex("#2b7cd3")
	case "excel":
		return s.Hex("#16a34a")
	case "powerpoint":
		return s.Hex("#ea580c")
	case "archive":
		return s.Hex("#a16207")
	case "design":
		return s.Hex("#d946ef")
	case "font":
		return s.Hex("#0ea5e9")
	case "binary":
		return p.InkFaint
	case "folder", "text":
		return p.InkMuted
	default:
		return p.InkMuted
	}
}

// ContextSegmentColor 返回上下文窗口各来源分段与缓存复用条的语义色（随 DarkMix 平滑适配明暗主题）。
func ContextSegmentColor(key string, p Palette) s.Color {
	mix := func(lightHex, darkHex string) s.Color {
		return s.Hex(lightHex).MixOklab(s.Hex(darkHex), p.DarkMix)
	}
	switch key {
	case "messages", "cacheReuse":
		return mix("#2563eb", "#339cff")
	case "tools":
		return mix("#9333ea", "#b18cf5")
	case "memoryFiles", "newInput":
		return mix("#d97706", "#fbbf24")
	case "skills":
		return mix("#10b981", "#3ecf8e")
	case "systemPrompt":
		return mix("#4f46e5", "#818cf8")
	case "subagents":
		return mix("#0891b2", "#38c6f4")
	case "plugins":
		return mix("#e11d48", "#fb7185")
	case "mcpTools":
		return mix("#0d9488", "#2dd4bf")
	default:
		return p.Line
	}
}

// 统一按压微动效令牌（全局图标按钮、胶囊按钮与动作按钮共用同一触感曲线）。
const (
	PressScaleDown     float32 = 0.94
	PressDownDuration          = 100 * time.Millisecond
	PressReleaseSpring         = 280 * time.Millisecond
	PressReleaseBounce         = 0.06
	IconDisabledAlpha          = float32(0.34)
)

var (
	pressMotionAttr = s.Of(
		s.Pressed(s.Scale(PressScaleDown)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Spring: ui.SpringOptions{Duration: PressReleaseSpring, Bounce: PressReleaseBounce}},
			Pose:      true,
		}),
	)
	pressMotionStateAttr = s.Pressed(s.Scale(PressScaleDown))
)

// ApplyPressMotion 对可交互按钮施加实时响应 ReduceMotion 的统一按压缩放与弹性回弹样式属性。
func ApplyPressMotion(el ui.Element) ui.Element {
	return el.Style(LivePressMotion())
}

// AnimateToOrJump 构造受 reduced 控制的 1.0 响应式动画数值：
// 未启用减少动态效果时按 anim 平滑过渡；reduced 为 true 时直接 Jump 瞬切，
// 避免传零时长 ui.Animation{} 退化为默认 500ms 弹簧。
func AnimateToOrJump(target func() float32, anim ui.Animation, reduced func() bool) *ui.Animated {
	initVal := ui.Untrack(target)
	val := ui.NewAnimated(initVal, anim)
	ui.Watch(target, func(v, _ float32) {
		if reduced != nil && reduced() {
			val.Jump(v)
			return
		}
		val.Animate(v, anim)
	})
	return val
}

// JumpOrAnimate 在已有 *ui.Animated 上执行尊重 instant 的目标更新：
// instant 为 true 时直接 Jump 立即到位，否则按 anim 推进。
func JumpOrAnimate(a *ui.Animated, target float32, anim ui.Animation, instant bool) {
	if a == nil {
		return
	}
	if instant {
		a.Jump(target)
		return
	}
	a.Animate(target, anim)
}
