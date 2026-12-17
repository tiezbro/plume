// bind.go 将窗口绑定（windowBinding）与局部预览作用域（scopedStack + ui.Themed 节点表）分别建模，
// 让全站组件、嵌套预览与延迟生成的列表行均能零重建响应明暗、皮肤、强调色、字体与减弱动效。
package theme

import (
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
)

type staticPaletteReader struct {
	p Palette
}

func (r staticPaletteReader) Get() Palette  { return r.p }
func (r staticPaletteReader) Peek() Palette { return r.p }

type fallbackContextReader struct {
	c *ui.Context
}

func (r fallbackContextReader) Get() Palette {
	if r.c == nil {
		return Compute(false, AccentBlue, 0.5)
	}
	p := Compute(r.c.Theme().Dark, AccentBlue, 0.5)
	p.Reduced = r.c.Preferences().ReduceMotion
	return p
}

func (r fallbackContextReader) Peek() Palette {
	if r.c == nil {
		return Compute(false, AccentBlue, 0.5)
	}
	p := Compute(ui.Untrack(r.c.Theme).Dark, AccentBlue, 0.5)
	p.Reduced = ui.Untrack(r.c.Preferences).ReduceMotion
	return p
}

type fontReaderProvider interface {
	Font() ui.Reader[string]
}

// windowBinding 表示单个窗口上下文绑定的色板读取器与可选字体同步读取器。
type windowBinding struct {
	palette ui.Reader[Palette]
	font    ui.Reader[string]
	pointer ui.Reader[bool]
}

var (
	boundMu        sync.RWMutex
	windowBindings = map[*ui.Context]windowBinding{}
	// scopedThemes 将 ThemedBox 挂在 MyGo 节点树上的 *ui.Theme 指针映射回完整 Plume Palette，
	// 使嵌套预览内延迟构建的列表行（ui.List/ui.Show/ui.For）无需手工 CaptureScope 也能读到同一预览色板。
	scopedThemes = map[*ui.Theme]Palette{}
	// scopedStack 仅在主线程视图构建期维护 theme.With 同步嵌套栈，优先级高于外层 ThemedBox 节点表。
	scopedStack []Palette
)

func safeCurrentContext() (c *ui.Context) {
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	return ui.Current()
}

func boundWindow(c *ui.Context) (windowBinding, bool) {
	if c == nil {
		return windowBinding{}, false
	}
	boundMu.RLock()
	wb, ok := windowBindings[c]
	boundMu.RUnlock()
	return wb, ok && wb.palette != nil
}

// Bind 将当前窗口的响应式 Palette 读取器（及 Resolver 携带的字体同步读取器）绑定到 ui.Context，
// 同步注册窗口原生 Tooltip 卡片样式，并在作用域卸载时自动解绑。
func Bind(r ui.Reader[Palette]) {
	c := safeCurrentContext()
	if c == nil || r == nil {
		return
	}
	boundMu.RLock()
	wb := windowBindings[c]
	boundMu.RUnlock()
	wb.palette = r
	if fp, ok := r.(fontReaderProvider); ok {
		wb.font = fp.Font()
	}
	boundMu.Lock()
	windowBindings[c] = wb
	boundMu.Unlock()
	c.SetTooltipStyle(tooltipCardStyle(r.Peek()))
	ui.OnCleanup(func() {
		cleared := false
		boundMu.Lock()
		if wb := windowBindings[c]; wb.palette == r {
			cleared = true
			wb.palette, wb.font = nil, nil
			if wb.pointer == nil {
				delete(windowBindings, c)
			} else {
				windowBindings[c] = wb
			}
		}
		boundMu.Unlock()
		if cleared {
			c.SetTooltipStyle(s.Attr{})
		}
	})
}

// With 在局部子树同步构建期间覆写静态 Palette（供皮肤预览卡、双主题缩略图使用），不污染外层窗口主题。
func With(p Palette, fn func()) {
	if fn == nil {
		return
	}
	scopedStack = append(scopedStack, p)
	defer func() {
		scopedStack = scopedStack[:len(scopedStack)-1]
	}()
	fn()
}

// Scoped 返回当前是否正处于局部预览作用域（同步 theme.With 栈或节点树 theme.ThemedBox）及其色板。
func Scoped() (Palette, bool) {
	if n := len(scopedStack); n > 0 {
		return scopedStack[n-1], true
	}
	c := safeCurrentContext()
	if c == nil {
		return Palette{}, false
	}
	th := ui.Untrack(c.Theme)
	if th == nil {
		return Palette{}, false
	}
	boundMu.RLock()
	p, ok := scopedThemes[th]
	boundMu.RUnlock()
	return p, ok
}

// CaptureScope 捕获挂载期的局部预览作用域；若存在则返回一个在延迟构建回调中自动重入该作用域的执行器。
func CaptureScope() func(func()) {
	if p, ok := Scoped(); ok {
		return func(fn func()) { With(p, fn) }
	}
	return func(fn func()) { fn() }
}

// ThemedBox 创建一个以局部静态 Palette p 渲染的预览容器：同时同步 MyGo 原生 ui.Themed、Plume 同步/延迟局部作用域，
// 并在窗口绑定了字体同步读取器时热同步外层 UI 字体，确保原生令牌、Plume 扩展色与延迟生成的列表行均取自同一预览色板。
func ThemedBox(p Palette, fn func()) ui.Element {
	c := safeCurrentContext()
	var fontReader ui.Reader[string]
	if wb, ok := boundWindow(c); ok && wb.font != nil {
		fontReader = wb.font
	}
	var el ui.Element
	if fontReader != nil {
		var curTheme *ui.Theme
		themeMemo := ui.NewMemo(func() *ui.Theme {
			uiTheme := BuildUITheme(p, p.Dark, fontReader.Get())
			nextPtr := &uiTheme
			boundMu.Lock()
			if curTheme != nil {
				delete(scopedThemes, curTheme)
			}
			scopedThemes[nextPtr] = p
			curTheme = nextPtr
			boundMu.Unlock()
			return nextPtr
		})
		ui.OnCleanup(func() {
			boundMu.Lock()
			if curTheme != nil {
				delete(scopedThemes, curTheme)
				curTheme = nil
			}
			boundMu.Unlock()
		})
		el = ui.Themed(themeMemo)
	} else {
		curFont := ""
		if c != nil {
			if th := ui.Untrack(c.Theme); th != nil {
				curFont = th.Font
			}
		}
		uiTheme := BuildUITheme(p, p.Dark, curFont)
		ptr := &uiTheme
		boundMu.Lock()
		scopedThemes[ptr] = p
		boundMu.Unlock()
		ui.OnCleanup(func() {
			boundMu.Lock()
			delete(scopedThemes, ptr)
			boundMu.Unlock()
		})
		el = ui.Themed(ptr)
	}
	if fn != nil {
		el.Children(func() {
			With(p, fn)
		})
	}
	return el
}

// BoundReader 返回当前局部预览作用域或窗口绑定的 Palette 读取器；未绑定时返回 (nil, false)。
func BoundReader() (ui.Reader[Palette], bool) {
	if p, ok := Scoped(); ok {
		return staticPaletteReader{p: p}, true
	}
	wb, ok := boundWindow(safeCurrentContext())
	if !ok {
		return nil, false
	}
	return wb.palette, true
}

// Reader 捕获当前窗口或局部 With 作用域的响应式 Palette 读取器；未显式 Bind 时回退至当前窗口的 ui.Theme。
func Reader() ui.Reader[Palette] {
	if r, ok := BoundReader(); ok {
		return r
	}
	return fallbackContextReader{c: safeCurrentContext()}
}

// Peek 零追踪读取当前作用域的最新 Palette，适用于 Draw / DrawOver 与事件处理函数。
func Peek() Palette {
	return Reader().Peek()
}

// Color 返回跟随当前窗口或局部 With 作用域的响应式单色绑定函数，可直接传入 s.Background / s.TextColor / s.BorderColor。
func Color(fn func(Palette) s.Color) func() s.Color {
	if fn == nil {
		return func() s.Color { return s.Color{} }
	}
	r := Reader()
	return func() s.Color {
		return fn(r.Get())
	}
}

// Style 返回跟随当前窗口或局部 With 作用域的响应式样式属性（始终包裹在 s.Dynamic 中以安全追踪闭包内组合的其他信号）。
func Style(fn func(Palette) s.Attr) s.Attr {
	if fn == nil {
		return s.Attr{}
	}
	r := Reader()
	return s.Dynamic(func() s.Attr {
		return fn(r.Get())
	})
}

// Reduced 返回响应当前窗口三态 ReduceMotion 的动态布尔读取函数，替代静态 p.Reduced。
func Reduced() func() bool {
	if p, ok := Scoped(); ok {
		fixed := p.Reduced
		return func() bool { return fixed }
	}
	r := Reader()
	return func() bool {
		return r.Get().Reduced
	}
}

// LiveHover 返回自动跟随当前窗口主题动画期的标准 120ms 悬停色过渡属性。
func LiveHover() s.Attr {
	return HoverOf(Reader())
}

// LiveHoverWith 返回自动跟随当前窗口主题动画期的自定义交互过渡属性。
func LiveHoverWith(sp motion.Spec) s.Attr {
	return HoverWithOf(Reader(), sp)
}

// LiveDialogShadow 返回随当前窗口 DarkMix 连续过渡的模态弹窗双层阴影属性。
func LiveDialogShadow() s.Attr {
	return Style(func(p Palette) s.Attr {
		return DialogShadowAttr(p.DarkMix)
	})
}

// LivePopoverShadow 返回随当前窗口 DarkMix 连续过渡的锚点浮层双层阴影属性。
func LivePopoverShadow() s.Attr {
	return Style(func(p Palette) s.Attr {
		return PopoverShadowAttr(p.DarkMix)
	})
}

// LivePressMotion 返回实时响应当前窗口 ReduceMotion 的统一按压缩放样式属性。
func LivePressMotion() s.Attr {
	if p, ok := Scoped(); ok {
		if p.Reduced {
			return s.Attr{}
		}
		return pressMotionAttr
	}
	reduced := Reduced()
	return s.Dynamic(func() s.Attr {
		if reduced() {
			return s.Attr{}
		}
		return pressMotionAttr
	})
}

// LivePressMotionState 返回实时响应当前窗口 ReduceMotion 的按下态缩放样式属性（供外层已有 Transition 的按钮组合）。
func LivePressMotionState() s.Attr {
	if p, ok := Scoped(); ok {
		if p.Reduced {
			return s.Attr{}
		}
		return pressMotionStateAttr
	}
	reduced := Reduced()
	return s.Dynamic(func() s.Attr {
		if reduced() {
			return s.Attr{}
		}
		return pressMotionStateAttr
	})
}

// LiveDialogBackdrop 返回实时响应当前窗口 ReduceMotion 的弹窗遮罩淡入淡出样式属性（唯一源自 motion.OverlayBackdrop）。
func LiveDialogBackdrop() s.Attr {
	return liveReducedOverlayAttr(dialogBackdropFadeAttr)
}

// LiveDialogSurface 返回实时响应当前窗口 ReduceMotion 的模态弹窗外层非裁切开合样式属性（唯一源自 motion.OverlayDialog）。
// 调用方须挂在无 Radius/Clip 的居中变换宿主上，内层再挂载圆角卡片，确保零 CPU ClipMask 与完整内容退场。
func LiveDialogSurface() s.Attr {
	return liveReducedOverlayAttr(dialogSurfaceMotionAttr)
}

func liveReducedOverlayAttr(activeAttr s.Attr) s.Attr {
	if p, ok := Scoped(); ok {
		if p.Reduced {
			return ui.Animate(nil)
		}
		return activeAttr
	}
	reducedMemo := ui.NewMemo(Reduced())
	return s.Dynamic(func() s.Attr {
		if reducedMemo.Get() {
			return ui.Animate(nil)
		}
		return activeAttr
	})
}

// IsBound 报告当前窗口或局部 With 作用域是否已挂载响应式主题绑定。
func IsBound() bool {
	_, ok := BoundReader()
	return ok
}

// ColorOf 基于指定读取器返回响应式单色绑定函数。
func ColorOf(r ui.Reader[Palette], fn func(Palette) s.Color) func() s.Color {
	if fn == nil {
		return func() s.Color { return s.Color{} }
	}
	if r == nil {
		r = Reader()
	}
	return func() s.Color {
		return fn(r.Get())
	}
}

// StyleOf 基于指定读取器返回响应式样式属性（始终包裹在 s.Dynamic 中以安全追踪闭包内组合的其他信号）。
func StyleOf(r ui.Reader[Palette], fn func(Palette) s.Attr) s.Attr {
	if fn == nil {
		return s.Attr{}
	}
	if r == nil {
		r = Reader()
	}
	return s.Dynamic(func() s.Attr {
		return fn(r.Get())
	})
}

// ReducedOf 基于指定读取器返回动态减弱动效判定函数，静态读取器返回常量闭包。
func ReducedOf(r ui.Reader[Palette]) func() bool {
	if r == nil {
		r = Reader()
	}
	if sr, ok := r.(staticPaletteReader); ok {
		fixed := sr.p.Reduced
		return func() bool { return fixed }
	}
	return func() bool {
		return r.Get().Reduced
	}
}

// ControlMotionEnabled 返回当前作用域与窗口是否允许播放控件/图标微动效（供 atoms/action 零白名单扩张复用）。
func ControlMotionEnabled(r ui.Reader[Palette], reducedFn func() bool) func() bool {
	mr := motion.Reader()
	if r != nil {
		if sr, ok := r.(staticPaletteReader); ok {
			if sr.p.Reduced {
				return func() bool { return false }
			}
			return func() bool {
				mp := mr.Get()
				return !mp.Reduced && !mp.Instant && mp.Feedback.IconMotion
			}
		}
		return func() bool {
			if r.Get().Reduced {
				return false
			}
			mp := mr.Get()
			return !mp.Reduced && !mp.Instant && mp.Feedback.IconMotion
		}
	}
	return func() bool {
		if reducedFn != nil && reducedFn() {
			return false
		}
		mp := mr.Get()
		return !mp.Reduced && !mp.Instant && mp.Feedback.IconMotion
	}
}

// HoverOf 基于指定读取器返回自动跟随主题动画期与全局控件反馈规则的悬停过渡属性。
func HoverOf(r ui.Reader[Palette]) s.Attr {
	if r == nil {
		r = Reader()
	}
	mr := motion.Reader()
	if sr, ok := r.(staticPaletteReader); ok {
		if sr.p.Reduced {
			return ui.Animate(nil)
		}
		return s.Dynamic(func() s.Attr {
			mp := mr.Get()
			return motion.InteractiveTransitionWithProfile(mp, sr.p.Animating, false)
		})
	}
	return s.Dynamic(func() s.Attr {
		cur := r.Get()
		if cur.Reduced {
			return ui.Animate(nil)
		}
		mp := mr.Get()
		return motion.InteractiveTransitionWithProfile(mp, cur.Animating, false)
	})
}

// HoverWithOf 基于指定读取器返回自动跟随主题动画期与全局控件反馈规则的自定义交互过渡属性。
func HoverWithOf(r ui.Reader[Palette], sp motion.Spec) s.Attr {
	if r == nil {
		r = Reader()
	}
	mr := motion.Reader()
	applyProfile := func(base motion.Spec, mp motion.Profile, animating bool) s.Attr {
		if mp.Reduced || mp.Instant || mp.Feedback.Hover <= 0 {
			return ui.Animate(nil)
		}
		scaled := base
		if scaled.Transition.Animation.Duration > 0 {
			scaled.Transition.Animation.Duration = mp.Feedback.Hover
		}
		if mp.Feedback.PressScale >= 0.999 {
			scaled.Transition.Pose = false
		}
		return HoverWithAttr(scaled, animating)
	}
	if sr, ok := r.(staticPaletteReader); ok {
		if sr.p.Reduced {
			return ui.Animate(nil)
		}
		return s.Dynamic(func() s.Attr {
			return applyProfile(sp, mr.Get(), sr.p.Animating)
		})
	}
	return s.Dynamic(func() s.Attr {
		cur := r.Get()
		if cur.Reduced {
			return ui.Animate(nil)
		}
		return applyProfile(sp, mr.Get(), cur.Animating)
	})
}

// RepaintOn 监听指定读取器的主题变化并触发自定义绘制元素重绘；静态读取器下不创建无效 Watch（零 StaticEffects）。
func RepaintOn(el ui.Element, r ui.Reader[Palette]) {
	if !el.Valid() || r == nil {
		return
	}
	first := true
	WatchOn(r, func(_, _ Palette) {
		if first {
			first = false
			return
		}
		if el.Valid() {
			el.Repaint()
		}
	})
}

// WatchOn 监听指定读取器的主题变化并执行回调；静态 theme.With 读取器下不注册无效 Watch（零 StaticEffects）。
func WatchOn(r ui.Reader[Palette], fn func(next, prev Palette)) {
	if r == nil || fn == nil {
		return
	}
	if _, isStatic := r.(staticPaletteReader); isStatic {
		return
	}
	ui.Watch(r.Get, fn)
}

// RepaintOnTheme 监听当前窗口主题变化并自动触发自定义绘制元素的重绘（Draw/DrawOver 应通过 Peek 读色）。
func RepaintOnTheme(el ui.Element) {
	if !el.Valid() {
		return
	}
	if _, ok := Scoped(); ok {
		return
	}
	RepaintOn(el, Reader())
}

// BindPointerCursor 将当前窗口的普通控件光标绑定到宿主偏好，保留链接、文本与拖拽等专用光标。
func BindPointerCursor(enabled ui.Reader[bool]) {
	c := ui.Current()
	boundMu.Lock()
	wb := windowBindings[c]
	wb.pointer = enabled
	windowBindings[c] = wb
	boundMu.Unlock()
	ui.OnCleanup(func() {
		boundMu.Lock()
		wb := windowBindings[c]
		if wb.pointer == enabled {
			wb.pointer = nil
			if wb.palette == nil {
				delete(windowBindings, c)
			} else {
				windowBindings[c] = wb
			}
		}
		boundMu.Unlock()
	})
}

// ControlCursor 返回当前窗口普通交互控件的响应式光标，未接入宿主偏好的独立组件沿用默认手型。
func ControlCursor() func() s.CursorShape {
	c := safeCurrentContext()
	boundMu.RLock()
	pointer := windowBindings[c].pointer
	boundMu.RUnlock()
	return func() s.CursorShape {
		if pointer != nil && !pointer.Get() {
			return s.CursorDefault
		}
		return s.CursorPointer
	}
}
