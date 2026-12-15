// slider_interaction.go 提供全站滑块共享的连续视觉跟手与独立提交生命周期控制器：
// 保留 SliderBase 原生业务步长、指针捕获、键盘方向键与无障碍语义，同时将视觉把手与填充条解耦为像素级连续坐标，
// 严格分离拖拽期实时预览（OnPreview）与有效编辑结束后的单次提交（OnCommit），确保拖动期零全量落盘与稳态 0fps。
package form

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	// sliderSnapDuration 是松手后视觉把手从连续指针位置归位至最近合法刻度的短促单调过渡时长。
	sliderSnapDuration = 65 * time.Millisecond
	// sliderKeyCommitDelay 在缺失 KeyUp 或无障碍直接步进场景下收束连续键盘编辑，避免遗漏持久化提交。
	sliderKeyCommitDelay = 180 * time.Millisecond
	sliderValueEpsilon   = 1e-6
	sliderRatioEpsilon   = 0.001
)

// SliderCancelPolicy 指定指针事务被中断（PointerCancel）时的提交或回退语义。
type SliderCancelPolicy uint8

const (
	// SliderCancelCommit 适用于即时生效的偏好参数：系统中断或失焦时保留最后已展示的有效值并提交。
	SliderCancelCommit SliderCancelPolicy = iota
	// SliderCancelRevert 适用于媒体进度条或具副作用档位：中断时回退到拖动起始值而不提交。
	SliderCancelRevert
)

// SliderInteractionConfig 描述滑块连续视觉跟踪与提交状态机的配置参数。
type SliderInteractionConfig struct {
	Value        *ui.Signal[float64]
	Min          float64
	Max          float64
	Step         float64
	InsetLeft    float32
	InsetRight   float32
	Disabled     bool
	CancelPolicy SliderCancelPolicy
	// ResetGen 可选外部权威重置代数信号（如恢复默认），递增时立即失效在途编辑并重置视觉位置。
	ResetGen ui.Reader[uint64]
	// OnPreview 在用户操作产生新的量化业务值时立即回调，仅用于轻量实时预览，不应执行全量磁盘序列化。
	OnPreview func(float64)
	// OnCommit 在一次有效指针拖拽或键盘/无障碍编辑结束且值相对起始值发生变化时回调，最多触发 1 次。
	OnCommit func(float64)
	// OnDragState 可选回调，通知调用方当前指针拖动状态变化（例如媒体播放器在拖动期冻结回填）。
	OnDragState func(dragging bool)
}

// SliderInteraction 持有单个滑块的连续视觉比例、编辑世代与提交去重状态机。
type SliderInteraction struct {
	val          *ui.Signal[float64]
	minVal       float64
	maxVal       float64
	step         float64
	insetLeft    float32
	insetRight   float32
	disabled     bool
	cancelPolicy SliderCancelPolicy
	onPreview    func(float64)
	onCommit     func(float64)
	onDragState  func(bool)

	visualRatio *ui.Animated
	snapAnim    ui.Animation
	rtlMemo     ui.Reader[bool]
	pal         ui.Reader[theme.Palette]
	ctx         *ui.Context
	slider      ui.Element

	dragging        bool
	dirty           bool
	keyDirty        bool
	syncing         bool
	gestureInvalid  bool
	startValue      float64
	lastPreview     float64
	generation      uint64
	pressGen        uint64
	cancelKeyCommit func()
	unmounted       bool
}

// SliderRatio 将元素局部坐标 localX 映射为 [0, 1] 的滑轨连续比例，与 SliderBase 内容盒坐标严格一致。
func SliderRatio(localX, width, insetLeft, insetRight float32, rtl bool) float32 {
	innerWidth := max(float32(1), width-insetLeft-insetRight)
	ratio := (localX - insetLeft) / innerWidth
	ratio = min(float32(1), max(float32(0), ratio))
	if rtl {
		return 1 - ratio
	}
	return ratio
}

// QuantizeSliderValue 按 [minVal, maxVal] 与步长 step 归一化并量化业务值，过滤 NaN/Inf。
func QuantizeSliderValue(v, minVal, maxVal, step float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		v = minVal
	}
	if maxVal <= minVal {
		return minVal
	}
	v = min(maxVal, max(minVal, v))
	if step > 0 && !math.IsNaN(step) && !math.IsInf(step, 0) {
		steps := math.Round((v - minVal) / step)
		v = minVal + steps*step
		v = math.Round(v*1e6) / 1e6
		v = min(maxVal, max(minVal, v))
	}
	return v
}

// AttachSliderInteraction 为原生 ui.SliderBase 挂载连续视觉坐标与独立提交状态机。
func AttachSliderInteraction(slider ui.Element, cfg SliderInteractionConfig) *SliderInteraction {
	c := ui.Current()
	pal := theme.Reader()
	minVal, maxVal := cfg.Min, cfg.Max
	if math.IsNaN(minVal) || math.IsInf(minVal, 0) || math.IsNaN(maxVal) || math.IsInf(maxVal, 0) || maxVal <= minVal {
		minVal, maxVal = 0, 1
	}
	step := cfg.Step
	if math.IsNaN(step) || math.IsInf(step, 0) || step < 0 {
		step = 0
	}
	val := cfg.Value
	if val == nil {
		val = ui.NewSignal(minVal)
	}
	initVal := QuantizeSliderValue(val.Peek(), minVal, maxVal, step)
	initRatio := valueToRatio(initVal, minVal, maxVal)
	// 松手归位使用普通 duration/ease 曲线而非弹簧，避免 MyGo Jump 的 100ms 速度记忆在快速拖动后引发甩动。
	snapAnim := ui.Animation{
		Duration: sliderSnapDuration,
		Ease:     motion.EaseOut,
	}
	rtlMemo := ui.NewMemo(func() bool {
		return c.Direction() == ui.RightToLeft
	})
	st := &SliderInteraction{
		val:          val,
		minVal:       minVal,
		maxVal:       maxVal,
		step:         step,
		insetLeft:    cfg.InsetLeft,
		insetRight:   cfg.InsetRight,
		disabled:     cfg.Disabled,
		cancelPolicy: cfg.CancelPolicy,
		onPreview:    cfg.OnPreview,
		onCommit:     cfg.OnCommit,
		onDragState:  cfg.OnDragState,
		visualRatio:  ui.NewAnimated(initRatio, snapAnim),
		snapAnim:     snapAnim,
		rtlMemo:      rtlMemo,
		pal:          pal,
		ctx:          c,
		slider:       slider,
		startValue:   initVal,
		lastPreview:  initVal,
	}

	ui.Watch(st.visualRatio.Get, func(_, _ float32) {
		slider.Repaint()
	})
	ui.Watch(rtlMemo.Get, func(_, _ bool) {
		slider.Repaint()
	})
	ui.Watch(val.Get, func(next, _ float64) {
		// 拖动期禁止普通外部回填覆写连续把手位置；非拖动期同步视觉轨道到最新业务值。
		if st.dragging || st.syncing {
			return
		}
		q := QuantizeSliderValue(next, st.minVal, st.maxVal, st.step)
		target := valueToRatio(q, st.minVal, st.maxVal)
		st.visualRatio.Jump(target)
		if !st.keyDirty {
			st.startValue = q
			st.lastPreview = q
		}
		slider.Repaint()
	})
	if cfg.ResetGen != nil {
		firstGen := true
		ui.Watch(cfg.ResetGen.Get, func(nextGen, _ uint64) {
			if firstGen {
				firstGen = false
				return
			}
			st.InvalidateExternal(val.Peek())
		})
	}
	ui.OnCleanup(func() {
		st.Flush()
		st.unmounted = true
		st.cancelTimers()
	})

	if cfg.Disabled {
		return st
	}

	slider.OnPointer(func(ev ui.PointerEvent) {
		st.handlePointer(ev)
	})
	slider.OnChange(func() {
		st.handleChange()
	})
	slider.OnKeyUp(func(k ui.KeyEvent) bool {
		if st.keyDirty && !st.dragging && isSliderCommitKey(k.Key) {
			st.commitKeyboard()
		}
		return false
	})

	return st
}

// VisualRatio 无订阅地返回当前 [0, 1] 连续视觉比例，供 Draw 阶段绘制填充条与把手。
func (st *SliderInteraction) VisualRatio() float32 {
	if st == nil || st.visualRatio == nil {
		return 0
	}
	return min(float32(1), max(float32(0), st.visualRatio.Peek()))
}

// IsRTL 无订阅地返回当前元素的书写方向是否为右到左，供 Draw 与键盘/指针保持同向。
func (st *SliderInteraction) IsRTL() bool {
	if st == nil || st.rtlMemo == nil {
		return false
	}
	return st.rtlMemo.Peek()
}

// Dragging 报告当前是否处于指针按住拖动事务中。
func (st *SliderInteraction) Dragging() bool {
	return st != nil && st.dragging
}

// InvalidateExternal 在外部权威重置（如恢复默认）时立即废弃旧编辑世代与尾部提交并同步视觉位置。
func (st *SliderInteraction) InvalidateExternal(nextVal float64) {
	if st == nil {
		return
	}
	st.generation++
	st.cancelTimers()
	q := QuantizeSliderValue(nextVal, st.minVal, st.maxVal, st.step)
	st.startValue = q
	st.lastPreview = q
	st.dirty = false
	st.keyDirty = false
	if st.dragging {
		// 权威重置发生在指针仍按住期间，隔离剩余手势输入避免将旧指针位置写回业务值。
		st.gestureInvalid = true
		st.dragging = false
		st.notifyDrag(false)
	}
	st.setSignalSilent(q)
	st.visualRatio.Jump(valueToRatio(q, st.minVal, st.maxVal))
	st.slider.Repaint()
}

// Flush 立即收束尚未落盘的有效编辑（例如离页、关闭弹窗或应用退出前），保证幂等且最多提交 1 次。
func (st *SliderInteraction) Flush() {
	if st == nil || st.unmounted {
		return
	}
	st.cancelTimers()
	if st.dragging {
		st.dragging = false
		st.notifyDrag(false)
		if st.gestureInvalid {
			st.gestureInvalid = false
			return
		}
		if st.pressGen != st.generation {
			return
		}
		if st.cancelPolicy == SliderCancelRevert {
			st.revertToStart()
			return
		}
		st.finishCommit(true)
		return
	}
	if st.keyDirty {
		st.commitKeyboard()
	}
}

func (st *SliderInteraction) handlePointer(ev ui.PointerEvent) {
	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 {
			return
		}
		st.cancelTimers()
		if st.keyDirty {
			st.commitKeyboard()
		}
		cur := QuantizeSliderValue(st.val.Peek(), st.minVal, st.maxVal, st.step)
		st.startValue = cur
		st.lastPreview = cur
		st.dirty = false
		st.gestureInvalid = false
		st.dragging = true
		st.pressGen = st.generation
		st.notifyDrag(true)
		if w := st.slider.LayoutBounds().W; w > 0 {
			rawRatio := SliderRatio(ev.X, w, st.insetLeft, st.insetRight, st.IsRTL())
			st.visualRatio.Jump(rawRatio)
		}
	case ui.PointerMove:
		if !st.dragging || ev.Button != 0 {
			return
		}
		if st.gestureInvalid || st.pressGen != st.generation {
			return
		}
		if w := st.slider.LayoutBounds().W; w > 0 {
			rawRatio := SliderRatio(ev.X, w, st.insetLeft, st.insetRight, st.IsRTL())
			st.visualRatio.Jump(rawRatio)
		}
	case ui.PointerRelease:
		if !st.dragging && !st.gestureInvalid {
			return
		}
		wasInvalid := st.gestureInvalid || st.pressGen != st.generation
		st.dragging = false
		st.gestureInvalid = false
		st.notifyDrag(false)
		if wasInvalid {
			st.setSignalSilent(st.startValue)
			st.visualRatio.Jump(valueToRatio(st.startValue, st.minVal, st.maxVal))
			return
		}
		st.finishCommit(false)
	case ui.PointerCancel:
		if !st.dragging && !st.gestureInvalid {
			return
		}
		wasInvalid := st.gestureInvalid || st.pressGen != st.generation
		st.dragging = false
		st.gestureInvalid = false
		st.notifyDrag(false)
		if wasInvalid {
			st.setSignalSilent(st.startValue)
			st.visualRatio.Jump(valueToRatio(st.startValue, st.minVal, st.maxVal))
			return
		}
		if st.cancelPolicy == SliderCancelRevert {
			st.revertToStart()
			return
		}
		st.finishCommit(false)
	}
}

func (st *SliderInteraction) handleChange() {
	if st.syncing {
		return
	}
	if st.gestureInvalid {
		// 外部重置发生在手势期间，原生 SliderBase 仍可能改写 val，立即还原为权威值。
		st.setSignalSilent(st.startValue)
		return
	}
	q := QuantizeSliderValue(st.val.Peek(), st.minVal, st.maxVal, st.step)
	if math.Abs(q-st.val.Peek()) > sliderValueEpsilon {
		st.setSignalSilent(q)
	}
	if st.dragging {
		if st.pressGen != st.generation {
			return
		}
		if math.Abs(q-st.lastPreview) > sliderValueEpsilon {
			st.dirty = true
			st.lastPreview = q
			if st.onPreview != nil {
				st.onPreview(q)
			}
		}
		return
	}
	// 非指针拖动触发的 OnChange（键盘方向键、PageUp/Down、Home/End 或无障碍直接步进）。
	if !st.keyDirty {
		st.startValue = st.lastPreview
	}
	st.visualRatio.Jump(valueToRatio(q, st.minVal, st.maxVal))
	if math.Abs(q-st.lastPreview) > sliderValueEpsilon {
		st.keyDirty = true
		st.lastPreview = q
		if st.onPreview != nil {
			st.onPreview(q)
		}
		st.scheduleKeyCommit()
	}
}

func (st *SliderInteraction) finishCommit(immediateSnap bool) {
	finalVal := QuantizeSliderValue(st.val.Peek(), st.minVal, st.maxVal, st.step)
	if math.Abs(finalVal-st.val.Peek()) > sliderValueEpsilon {
		st.setSignalSilent(finalVal)
	}
	if math.Abs(finalVal-st.lastPreview) > sliderValueEpsilon {
		st.lastPreview = finalVal
		if st.onPreview != nil {
			st.onPreview(finalVal)
		}
	}
	st.snapVisualTo(finalVal, immediateSnap)
	changed := math.Abs(finalVal-st.startValue) > sliderValueEpsilon
	st.dirty = false
	st.startValue = finalVal
	if changed && st.onCommit != nil {
		st.onCommit(finalVal)
	}
}

func (st *SliderInteraction) revertToStart() {
	orig := st.startValue
	changed := math.Abs(st.lastPreview-orig) > sliderValueEpsilon || math.Abs(st.val.Peek()-orig) > sliderValueEpsilon
	st.dirty = false
	st.lastPreview = orig
	st.setSignalSilent(orig)
	st.snapVisualTo(orig, true)
	if changed && st.onPreview != nil {
		st.onPreview(orig)
	}
}

func (st *SliderInteraction) scheduleKeyCommit() {
	if st.onCommit == nil || st.ctx == nil {
		return
	}
	st.cancelTimers()
	gen := st.generation
	st.cancelKeyCommit = st.ctx.After(sliderKeyCommitDelay, func() {
		st.cancelKeyCommit = nil
		if st.unmounted || st.generation != gen || st.dragging {
			return
		}
		st.commitKeyboard()
	})
}

func (st *SliderInteraction) commitKeyboard() {
	st.cancelTimers()
	if !st.keyDirty {
		return
	}
	finalVal := QuantizeSliderValue(st.val.Peek(), st.minVal, st.maxVal, st.step)
	changed := math.Abs(finalVal-st.startValue) > sliderValueEpsilon
	st.keyDirty = false
	st.startValue = finalVal
	st.lastPreview = finalVal
	if changed && st.onCommit != nil {
		st.onCommit(finalVal)
	}
}

func (st *SliderInteraction) snapVisualTo(val float64, immediate bool) {
	target := valueToRatio(val, st.minVal, st.maxVal)
	cur := st.visualRatio.Peek()
	reduced := immediate || (st.pal != nil && st.pal.Peek().Reduced)
	if reduced || float32(math.Abs(float64(target-cur))) <= sliderRatioEpsilon {
		st.visualRatio.Jump(target)
		return
	}
	st.visualRatio.Animate(target, st.snapAnim)
}

func (st *SliderInteraction) setSignalSilent(v float64) {
	if st.val == nil || math.Abs(st.val.Peek()-v) <= sliderValueEpsilon {
		return
	}
	st.syncing = true
	st.val.Set(v)
	st.syncing = false
}

func (st *SliderInteraction) cancelTimers() {
	if st.cancelKeyCommit != nil {
		st.cancelKeyCommit()
		st.cancelKeyCommit = nil
	}
}

func (st *SliderInteraction) notifyDrag(dragging bool) {
	if st.onDragState != nil {
		st.onDragState(dragging)
	}
}

func valueToRatio(v, minVal, maxVal float64) float32 {
	if maxVal <= minVal {
		return 0
	}
	r := (v - minVal) / (maxVal - minVal)
	if math.IsNaN(r) || math.IsInf(r, 0) {
		return 0
	}
	return float32(min(1, max(0, r)))
}

func isSliderCommitKey(k ui.Key) bool {
	switch k {
	case ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown, ui.KeyHome, ui.KeyEnd, ui.KeyPageUp, ui.KeyPageDown:
		return true
	default:
		return false
	}
}
