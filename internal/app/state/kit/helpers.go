// helpers.go 提供跨垂直业务域共享的无状态路径、字号/字节格式化、文件图标、小型按钮、HTML ASCII 扫描与 UI 语言响应式读取辅助。
package kit

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// ThemeSources 列出应用支持的三种外观模式（跟随系统、浅色、深色）。
var ThemeSources = []mygo.ThemeSource{mygo.ThemeSystem, mygo.ThemeLight, mygo.ThemeDark}

// ThemeOptionLabels 返回三种外观模式对应的本地化文案。
func ThemeOptionLabels(m locales.Messages) []string {
	return []string{m.SettingsThemeSystem(), m.SettingsThemeLight(), m.SettingsThemeDark()}
}

var (
	cachedHomeOnce sync.Once
	cachedHomeDir  string
)

// ShortenHomePath 将用户主目录前缀折叠为 ~，便于在侧栏、工具栏与弹窗中简洁展示路径。
func ShortenHomePath(p string) string {
	cachedHomeOnce.Do(func() {
		if h, err := os.UserHomeDir(); err == nil {
			cachedHomeDir = h
		}
	})
	if cachedHomeDir != "" && strings.HasPrefix(p, cachedHomeDir) {
		rel := strings.TrimPrefix(p, cachedHomeDir)
		if rel == "" || strings.HasPrefix(rel, string(filepath.Separator)) {
			return "~" + rel
		}
	}
	return p
}

// ShiftShortcutLabel 按平台生成带 Shift 修饰键的快捷键文案（macOS 为 ⇧⌘K，其余为 Ctrl+Shift+K）。
func ShiftShortcutLabel(key string) string {
	if ShortcutLabel("A") == "⌘A" {
		return "⇧⌘" + key
	}
	return "Ctrl+Shift+" + key
}

// SplitShellWidth 将侧栏或面板滑行宽度吸附到整逻辑像素，保证顶栏与卡片内 1px 分隔线对齐。
func SplitShellWidth(fullW, progress float32) float32 {
	if fullW <= 0 || progress <= 0 {
		return 0
	}
	if progress >= 1 {
		return fullW
	}
	return float32(math.Round(float64(fullW * progress)))
}

// IsPreviewImageExt 判断扩展名是否支持内建图片预览。
func IsPreviewImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg", ".avif", ".ico":
		return true
	default:
		return false
	}
}

// IsPreviewVideoExt 判断扩展名是否支持内建视频预览（刻意排除 .ts 以免与 TypeScript 源码混淆）。
func IsPreviewVideoExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".mp4", ".mov", ".m4v", ".webm", ".mkv", ".avi", ".flv", ".wmv", ".mpeg", ".mpg", ".3gp", ".m2ts":
		return true
	default:
		return false
	}
}

// IsPreviewAudioExt 判断扩展名是否支持内建音频预览。
func IsPreviewAudioExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".wav", ".mp3", ".ogg", ".flac", ".aac", ".m4a":
		return true
	default:
		return false
	}
}

// FileIconForName 根据文件名后缀返回对应的语义图标（图片、视频、音频、文档、源码或通用文件）。
func FileIconForName(name string) *ui.SVG {
	ext := strings.ToLower(filepath.Ext(name))
	switch {
	case IsPreviewImageExt(ext):
		return icons.Image
	case IsPreviewVideoExt(ext):
		return icons.Film
	case IsPreviewAudioExt(ext):
		return icons.Music
	case ext == ".md" || ext == ".markdown" || ext == ".txt" || ext == ".pdf":
		return icons.FileText
	case editor.LanguageFor(filepath.Base(name)) != nil:
		return icons.FileCode
	default:
		return icons.File
	}
}

// FormatByteSize 将字节数格式化为人类可读的 B / KB / MB 文本。
func FormatByteSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

// PanelActionButton 渲染右侧面板空态与底部提示条使用的标准卡片操作按钮（文案由响应式读取器提供）。
func PanelActionButton(key string, label func() string, onClick func()) {
	action.Button(action.ButtonSpec{
		Key:     key,
		Label:   label,
		Tone:    action.ToneCard,
		Size:    action.SizeMD,
		OnClick: onClick,
	})
}

// PanelHeaderIconButton 渲染面板次级工具栏使用的 24px 图标按钮（标签与提示由响应式读取器提供）。
func PanelHeaderIconButton(key string, label, tip func() string, icon *ui.SVG, onClick func()) {
	action.IconButton(action.IconSpec{
		Key:        key,
		Icon:       icon,
		Label:      label,
		Tooltip:    tip,
		Size:       24,
		IconSize:   13,
		Radius:     theme.Peek().RSM,
		ShrinkZero: true,
		OnClick:    onClick,
	})
}

// MiniActionButton 渲染消息栏与工具条使用的 26px 紧凑图标按钮（提示由响应式读取器提供）。
func MiniActionButton(key string, icon *ui.SVG, tip func() string, onClick func()) {
	MiniActionButtonDisabled(key, icon, tip, tip, false, false, onClick)
}

// MiniActionButtonDisabled 渲染支持禁用态与 90° 旋转的 26px 紧凑图标按钮。
func MiniActionButtonDisabled(key string, icon *ui.SVG, label, tip func() string, disabled, rotate90 bool, onClick func()) {
	action.IconButton(action.IconSpec{
		Key:      key,
		Icon:     icon,
		Label:    label,
		Tooltip:  tip,
		Size:     26,
		IconSize: 12.5,
		Radius:   theme.Peek().RBtn,
		Disabled: func() bool { return disabled },
		Rotate90: rotate90,
		OnClick:  onClick,
	})
}

// SidebarSmallIconButton 渲染侧栏行内 22×22 紧凑图标按钮（标签与提示由响应式读取器提供）。
func SidebarSmallIconButton(
	key string,
	label, tip func() string,
	icon *ui.SVG,
	active bool,
	onClick func(),
	onRightClick func(ui.Element),
) ui.Element {
	return action.IconButton(action.IconSpec{
		Key:          key,
		Icon:         icon,
		Label:        label,
		Tooltip:      tip,
		Size:         22,
		IconSize:     13,
		Radius:       theme.Peek().RBtn,
		Active:       func() bool { return active },
		OnClick:      onClick,
		OnRightClick: onRightClick,
	})
}

// SidebarSmallMenuButton 渲染侧栏行内 22×22 弹出菜单锚点按钮（声明 HasExpanded 禁用按压缩放，防右侧菜单随回弹抖动）。
func SidebarSmallMenuButton(
	key string,
	label, tip func() string,
	icon *ui.SVG,
	expanded func() bool,
	onClick func(),
	onRightClick func(ui.Element),
) ui.Element {
	return action.IconButton(action.IconSpec{
		Key:          key,
		Icon:         icon,
		Label:        label,
		Tooltip:      tip,
		Size:         22,
		IconSize:     13,
		Radius:       theme.Peek().RBtn,
		Active:       expanded,
		Expanded:     expanded,
		HasExpanded:  true,
		OnClick:      onClick,
		OnRightClick: onRightClick,
	})
}

// ComputeDropTargetIndex 根据拖拽指针纵坐标与各行包围盒计算重排目标下标。
func ComputeDropTargetIndex(ids []string, rects map[string]ui.Rect, keyPrefix string, from int, pointerY float32) int {
	target := from
	for idx, id := range ids {
		r, ok := rects[keyPrefix+id]
		if !ok || r.H <= 0 {
			continue
		}
		mid := r.Y + r.H/2
		if pointerY < mid {
			if idx < from {
				return idx
			}
			if idx > from {
				return idx - 1
			}
			return from
		}
		target = idx
	}
	return target
}

// ComputeHorizontalDropTargetIndex 根据拖拽指针横坐标与各槽位包围盒计算横向重排目标下标。
func ComputeHorizontalDropTargetIndex(ids []string, rects map[string]ui.Rect, keyPrefix string, from int, pointerX float32) int {
	target := from
	for idx, id := range ids {
		r, ok := rects[keyPrefix+id]
		if !ok || r.W <= 0 {
			continue
		}
		mid := r.X + r.W/2
		if pointerX < mid {
			if idx < from {
				return idx
			}
			if idx > from {
				return idx - 1
			}
			return from
		}
		target = idx
	}
	return target
}

// FreshWindow 定义消息流与输入框入场动画的新鲜度窗口。
const FreshWindow = 400 * time.Millisecond

// RelativeDisplayPath 将工作区路径优先折叠为相对目录展示，越界时退回 ~ 缩写。
func RelativeDisplayPath(cwd, rawPath string) string {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return ""
	}
	if cwd != "" && filepath.IsAbs(rawPath) {
		if rel, err := filepath.Rel(cwd, rawPath); err == nil && !strings.HasPrefix(rel, "..") {
			return rel
		}
	}
	return ShortenHomePath(rawPath)
}

// ChatColumnInsets 给出对话列宽 width 下消息流与输入框共用的左右对称留白，确保两者始终对齐且居中。
func ChatColumnInsets(width, maxW float32) (left, right float32) {
	if width < 520 {
		return 28, 28
	}
	pad := min(max((width-maxW)/2, 24), 48)
	return pad, pad
}

// LiveThinkingWord 返回实时思考态的阶梯提示词（使用当前全局语言）。
func LiveThinkingWord(elapsed time.Duration) string {
	return LiveThinkingWordFor(locales.In(i18n.Locale()), elapsed)
}

// LiveThinkingWordFor 返回指定语言包的实时思考阶梯词。
func LiveThinkingWordFor(m locales.Messages, elapsed time.Duration) string {
	ms := elapsed.Milliseconds()
	steps := []struct {
		at   int64
		word func() string
	}{
		{0, m.ChatThinkingPhase0},
		{8_000, m.ChatThinkingPhase1},
		{20_000, m.ChatThinkingPhase2},
		{40_000, m.ChatThinkingPhase3},
		{70_000, m.ChatThinkingPhase4},
		{110_000, m.ChatThinkingPhase5},
	}
	last := len(steps) - 1
	if ms >= steps[last].at {
		round := int((ms - steps[last].at) / 20_000)
		return steps[1+((last-1+round)%last)].word()
	}
	idx := 0
	for idx < last && ms >= steps[idx+1].at {
		idx++
	}
	return steps[idx].word()
}

// SmallPillButton 渲染审批条与工具条复用的紧凑卡片胶囊按钮（文案由响应式读取器提供）。
func SmallPillButton(key string, label func() string, disabled bool, onClick func()) {
	action.Button(action.ButtonSpec{
		Key:      key,
		Label:    label,
		Tone:     action.ToneCard,
		Size:     action.SizeXS,
		Disabled: func() bool { return disabled },
		OnClick:  onClick,
	})
}

// FindTagEndFoldASCII 在 s 中按纯 ASCII 大小写无关扫描查找指定起始标签前缀 lowerTag（调用方须传入全小写 ASCII，如 "<head" 或 "<html"）
// 对应的闭合 '>' 之后的字节偏移，可直接用于 s[:pos] + inject + s[pos:] 头部注入。
// 逐字节仅折叠 'A'..'Z'，避免 strings.ToLower 遇到 Unicode 变长折叠字符（如 'İ'）导致字节索引漂移；
// 标签名后须紧跟 '>'、ASCII 空白（' '、'\t'、'\r'、'\n'）或 '/'，防止 "<head" 误匹配 "<header>"。
// 当 lowerTag 为空、s 短于 lowerTag、未命中标签或命中标签缺少闭合 '>' 时返回 (0, false)。
func FindTagEndFoldASCII(s, lowerTag string) (int, bool) {
	n := len(s)
	m := len(lowerTag)
	if m == 0 || n < m {
		return 0, false
	}
	for i := 0; i <= n-m; i++ {
		if !MatchPrefixFoldASCII(s[i:], lowerTag) {
			continue
		}
		after := i + m
		if after < n {
			next := s[after]
			if next != '>' && next != ' ' && next != '\t' && next != '\r' && next != '\n' && next != '/' {
				continue
			}
		}
		if closeIdx := strings.IndexByte(s[after:], '>'); closeIdx >= 0 {
			return after + closeIdx + 1, true
		}
		return 0, false
	}
	return 0, false
}

// MatchPrefixFoldASCII 按纯 ASCII 大小写无关判断 s 是否以全小写 ASCII 前缀 lowerPrefix 开头。
// 仅将 s 中的 'A'..'Z' 按单字节折叠为 'a'..'z' 后逐字节比对，保持字节索引不变；
// lowerPrefix 为空时返回 true，len(s) < len(lowerPrefix) 时返回 false。
func MatchPrefixFoldASCII(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerPrefix[i] {
			return false
		}
	}
	return true
}

// ReadLocalesForUI 返回响应窗口语言变化的 locales.Messages 读取函数。
// 当 c 非空且 c.Locale() 返回非空语言码时，每次求值均按最新语言解析词表并自动订阅语言变更；
// 当 c 为空或语言码为空时退回 fallback。调用方应仅在响应式闭包、ui.NewMemo 或 ui.Watch 中调用，
// 切勿在视图挂载体中直接求值触发整窗重建。
func ReadLocalesForUI(c *ui.Context, fallback locales.Messages) func() locales.Messages {
	return func() locales.Messages {
		if c != nil {
			if loc := strings.TrimSpace(c.Locale()); loc != "" {
				return locales.In(loc)
			}
		}
		return fallback
	}
}
