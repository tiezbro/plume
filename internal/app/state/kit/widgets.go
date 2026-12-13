// widgets.go 收口应用层常用的 UI 按钮、输入框、开关、拖拽分隔条、空态与统计微控件入口。
package kit

import (
	"bytes"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/theme"
)

const CopyFeedbackDuration = action.CopyFeedbackDuration

type (
	TooltipPlacement = theme.TooltipPlacement
	CopyButtonSpec   = action.CopySpec
	EdgeResizerState = layout.EdgeResizerState
	EdgeResizerSpec  = layout.EdgeResizerSpec
	SearchInputSpec  = form.SearchBoxSpec
	PlaceholderSpec  = feedback.EmptySpec
)

const (
	TooltipTop    = theme.TooltipTop
	TooltipBottom = theme.TooltipBottom
	TooltipRight  = theme.TooltipRight
	TooltipLeft   = theme.TooltipLeft
)

// AnimatedIcon 渲染支持 Lucide Animated 风格悬停微动效的矢量图标。
func AnimatedIcon[H ui.BoolValue](key string, icon *ui.SVG, size float32, fg s.Color, hovered H) {
	action.AnimatedIcon(key, icon, size, fg, hovered)
}

// AnimatedIconGroup 渲染跟随外层 .Group() 悬停态的 Lucide Animated 矢量图标。
func AnimatedIconGroup(key string, icon *ui.SVG, size float32, fg s.Color) {
	action.AnimatedIconGroup(key, icon, size, fg)
}

// CopyIconButton 渲染带复制成功短暂打勾反馈的图标按钮（自动填充默认本地化标签），返回元素与反馈态信号。
func CopyIconButton(spec CopyButtonSpec) (ui.Element, *ui.Signal[bool]) {
	if spec.Label == "" {
		// 包级函数走 i18n.Say，原样交给按钮 Label/Tooltip 时由 MyGo 认领为绑定，切语言原地更新、不重建视图。
		spec.Label = locales.CommonCopy()
	}
	return action.CopyButton(spec)
}

// CopyPillSpec 透传带文字标签的固定宽度复制按钮参数。
type CopyPillSpec = action.CopyPillSpec

// CopyPillButton 渲染固定宽度、零抖动的图标+文字复制按钮（自动填充默认本地化文案），返回元素与反馈态信号。
func CopyPillButton(spec CopyPillSpec) (ui.Element, *ui.Signal[bool]) {
	if spec.CopyText == nil {
		spec.CopyText = locales.CommonCopy
	}
	if spec.CopiedText == nil {
		spec.CopiedText = locales.CommonCopied
	}
	return action.CopyPillButton(spec)
}

// BuildEdgeResizer 渲染带统一 CardInset 底边距的面板边缘拖拽调节器。
func BuildEdgeResizer(st *EdgeResizerState, spec EdgeResizerSpec) ui.Element {
	if spec.BottomInset == 0 {
		spec.BottomInset = CardInset
	}
	return layout.EdgeResizer(st, spec)
}

// SplitPaneToggleButton 渲染侧栏/右侧面板折叠切换按钮。
func SplitPaneToggleButton[V ui.BoolValue, L ui.StringValue](key string, label, tip L, open V, rightSide bool, onClick func()) ui.Element {
	return layout.SplitPaneToggle(key, label, tip, open, rightSide, onClick)
}

// PlumeSwitch 渲染带平滑滑动旋钮的布尔开关，label 支持静态字符串与响应式读取器。
func PlumeSwitch[L ui.StringValue](key string, label L, checked *ui.Signal[bool], onChange func(bool)) ui.Element {
	return form.Switch(key, label, checked, onChange)
}

// DrawWhiteKnob 绘制开关或滑块上的白色高光圆钮。
func DrawWhiteKnob(painter *ui.Painter, rect ui.Rect, radius float32, darkMix float32) {
	form.DrawWhiteKnob(painter, rect, radius, darkMix)
}

// SearchInputBox 渲染带清除按钮的搜索输入框（自动填充默认响应式清除标签）。
func SearchInputBox(spec SearchInputSpec) ui.Element {
	if spec.ClearLabel == nil {
		spec.ClearLabel = locales.CommonClearSearch
	}
	return form.SearchBox(spec)
}

// PanelPlaceholder 渲染空状态提示块。
func PanelPlaceholder(spec PlaceholderSpec) {
	feedback.EmptyState(spec)
}

// DiffStat 渲染绿 +N / 红 −M 改动行数统计。
func DiffStat(added, removed int, fontSize, gap float32, grouped, showZero bool) {
	display.DiffStat(added, removed, fontSize, gap, grouped, showZero)
}

// StatusDot 渲染实心或空心状态指示圆点。
func StatusDot(size float32, col s.Color, hollow bool) ui.Element {
	return feedback.StatusDot(size, col, hollow)
}

// MarkNumber 渲染实心强调色圆形白字序号标（供计划审批卡与计划面板评论序号复用）。
func MarkNumber(n int) ui.Element {
	return display.MarkNumber(n)
}

// WallNow 返回用于与持久化 Unix 时间戳做日历/相对时长比对的当前墙钟时间：
// 真机或显式设置了墙钟起点的测试直接返回 c.Now()；无头 ui.NewTester 默认 1970 虚拟单调时钟下回退 time.Now()。
func WallNow(c *ui.Context) time.Time {
	if c != nil {
		if now := c.Now(); now.Year() >= 2000 {
			return now
		}
	}
	return time.Now()
}

// SetSignalIfChanged 仅在新值与当前信号值不同时写入，避免无意义触发下游响应式更新。
func SetSignalIfChanged[T comparable](sig *ui.Signal[T], v T) {
	if sig.Peek() != v {
		sig.Set(v)
	}
}

// StartIntervalTicker 在当前响应式作用域内按固定间隔触发回调，卸载时自动取消定时器。
func StartIntervalTicker(c *ui.Context, interval time.Duration, keepGoing func() bool, onTick func(time.Time)) {
	var cancel, arm func()
	arm = func() {
		cancel = c.After(interval, func() {
			cancel = nil
			onTick(c.Now())
			if keepGoing == nil || keepGoing() {
				arm()
			}
		})
	}
	arm()
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
}

// ShouldUpdateFollowAnim 判断跟底弹簧动画参数是否发生显著变化，避免同参重复覆盖重置虚拟列表动画。
func ShouldUpdateFollowAnim(followSet bool, prev, next ui.Animation) bool {
	if !followSet {
		return true
	}
	if prev.Spring == next.Spring && prev.Duration == next.Duration {
		return false
	}
	if prev.Spring.Duration > 0 && next.Spring.Duration > 0 {
		return prev.Spring.Duration-next.Spring.Duration >= 15*time.Millisecond || next.Spring.Duration-prev.Spring.Duration >= 15*time.Millisecond
	}
	if prev.Spring.Stiffness > 0 && next.Spring.Stiffness > 0 {
		r := next.Spring.Stiffness / prev.Spring.Stiffness
		return r > 1.06 || r < 0.94
	}
	return true
}

// AttachFollowListPhysics 为带自动跟底语义的虚拟列表统一挂载原生滚轮物理、Overlay 滚动条与拖拽脱离回调，
// 保证向上滚动与滑块按压第 0 帧立刻通知脱离跟底，并将拖拽态实时写入 userDragging 信号。
func AttachFollowListPhysics(
	key string, wrap, listEl ui.Element, st *ui.ScrollState,
	userDragging *ui.Signal[bool], topInset float32, bottomInset func() float32,
	onScrollAny, onReleaseFollow func(),
) {
	layout.AttachNativeListPhysics(key, wrap, listEl, st, layout.NativeScrollOptions{
		TopInset: topInset, BottomInset: bottomInset,
		OnScrollEvent: func(ev ui.ScrollEvent) {
			if onScrollAny != nil {
				onScrollAny()
			}
			if ev.DY < 0 && onReleaseFollow != nil {
				onReleaseFollow()
			}
		},
		OnUserDrag: onReleaseFollow,
		OnDragState: func(on bool) {
			if userDragging != nil {
				userDragging.Set(on)
			}
			if on && onReleaseFollow != nil {
				onReleaseFollow()
			}
		},
	})
}

const (
	diffImageMaxSide   = 1024
	diffImageMaxPixels = 64 * 1000 * 1000
)

// DecodeDiffImageBitmap 在校验像素上限防解压炸弹后，按最大边长 1024 缩放解码图片差异对比位图。
func DecodeDiffImageBitmap(raw []byte) (bmp *ui.Bitmap, w, h int) {
	if len(raw) == 0 {
		return nil, 0, 0
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil {
		if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > diffImageMaxPixels {
			return nil, 0, 0
		}
	}
	b, err := ui.DecodeBitmapScaled(raw, diffImageMaxSide)
	if err != nil || b == nil {
		return nil, 0, 0
	}
	iw, ih := b.Size()
	return b, iw, ih
}
