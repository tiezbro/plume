// motion_swap.go 实现换句动画内核（对齐旧 Plume SwapText / RollWords）与灯箱横滑切图轨迹（ImageSlideTrack）。
package anim

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// SwapStyle 描述一种换句动画的节奏：宽度弹簧时长、新旧句错峰入退场时长/曲线/位移及是否允许收缩。
type SwapStyle struct {
	slot       string
	widthDur   time.Duration
	enterDur   time.Duration
	enterEase  ui.Easing
	enterY     float32
	exitDur    time.Duration
	exitEase   ui.Easing
	exitY      float32
	afterExits bool
	shrinkable bool
}

var (
	// SwapStyleSwap 错峰净滚出/滚入：旧句 70ms 向上 5px 淡尽后，新句再由下方 5px 150ms 轻柔滑入，
	// 任意中间帧严格分离零原地叠字；宽度无过冲临界阻尼弹簧（260ms, bounce=0）。
	SwapStyleSwap = SwapStyle{
		slot:       "swap-w",
		widthDur:   260 * time.Millisecond,
		enterDur:   150 * time.Millisecond,
		enterEase:  ui.CubicBezier(0.22, 1, 0.36, 1),
		enterY:     5,
		exitDur:    70 * time.Millisecond,
		exitEase:   ui.CubicBezier(0.4, 0, 1, 1),
		exitY:      -5,
		afterExits: true,
		shrinkable: true,
	}
	// SwapStyleContinuous 无缝交叉滑切：旧句上滑淡出与新句下滑淡入并行交错，任意中间帧清晰可读、零 0% 空白死区帧。
	SwapStyleContinuous = SwapStyle{
		slot: "swap-w", widthDur: 260 * time.Millisecond, enterDur: 130 * time.Millisecond, enterEase: ui.CubicBezier(0.22, 1, 0.36, 1),
		enterY: 4, exitDur: 60 * time.Millisecond, exitEase: ui.CubicBezier(0.4, 0, 1, 1), exitY: -4, afterExits: false, shrinkable: true,
	}
	// SwapStyleRoll 对齐 RollWords：旧词 70ms 向下 5px 淡尽后，新词再由上方 5px 160ms 轻落，宽度弹簧平滑自适应。
	SwapStyleRoll = SwapStyle{
		slot:       "roll-w",
		widthDur:   260 * time.Millisecond,
		enterDur:   160 * time.Millisecond,
		enterEase:  ui.CubicBezier(0.22, 1, 0.36, 1),
		enterY:     -5,
		exitDur:    70 * time.Millisecond,
		exitEase:   ui.CubicBezier(0.4, 0, 1, 1),
		exitY:      5,
		afterExits: true,
	}
)

// PlumeSwapContentOnBg 画一格会换句的内容：swapKey 变了才交叉淡入淡出，同一 swapKey 里 contentW 变化通过弹簧平滑过渡宽度，
// 并允许显式指定所在容器表面色（如胶囊底色），避免增宽右缘渐隐误透出外层 Shell 颜色。
func PlumeSwapContentOnBg[K ui.StringValue, W motion.Float32Value](
	key string,
	swapKey K,
	contentW W,
	boxH float32,
	st SwapStyle,
	reduced bool,
	fadeBg func() s.Color,
	draw func(moving ui.Reader[bool]),
) {
	plumeSwapContentCore(key, swapKey, contentW, nil, boxH, st, reduced, fadeBg, draw)
}

func plumeSwapContentCore[K ui.StringValue, W motion.Float32Value](
	key string,
	swapKey K,
	contentW W,
	capped func() bool,
	boxH float32,
	st SwapStyle,
	reduced bool,
	fadeBg func() s.Color,
	draw func(moving ui.Reader[bool]),
) {
	readKey, _, _ := stringValueReader(swapKey)
	readW, _, _ := motion.Float32ValueReader(contentW)
	readRed := reducedReader(reduced)
	lastW := float32(0)
	targetW := func() float32 {
		if w := readW(); w > 0 {
			lastW = w + 2
			return lastW
		}
		return lastW
	}

	widthAnim := theme.AnimateToOrJump(targetW, ui.Animation{
		Spring: ui.SpringOptions{Duration: st.widthDur, Bounce: 0},
	}, readRed)

	moving := ui.NewMemo(func() bool {
		if readRed() {
			return false
		}
		return math.Abs(float64(widthAnim.Get()-targetW())) > 0.5
	})

	shrinkAttr := s.NoShrink(true)
	if st.shrinkable {
		shrinkAttr = s.Of(s.Shrink(1), s.MinWidth(0))
	}
	wrap := ui.Box().Key(key).Style(
		s.Height(boxH), s.Justify(s.Center), s.Align(s.Start), s.Overflow(s.Clip),
		shrinkAttr, s.Width(func() s.Length { return s.Px(widthAnim.Get()) }),
	)
	wrap.DrawOver(func(painter *ui.Painter, r ui.Rect) {
		if !moving.Peek() || r.W <= 4 || r.H <= 0 {
			return
		}
		overflow := ui.Untrack(targetW) - r.W
		if overflow <= 0.5 {
			return
		}
		fadeW := min(float32(18), overflow, r.W)
		if fadeW <= 0.5 {
			return
		}
		bg := painter.Theme().Background
		if fadeBg != nil {
			if c := ui.Untrack(fadeBg); c.IsSet() {
				bg = c
			}
		}
		painter.FillGradient(
			ui.Rect{X: r.X + r.W - fadeW, Y: r.Y, W: fadeW, H: r.H},
			ui.LinearGradient{Angle: 90, From: bg.Alpha(0), To: bg},
			0,
		)
	})
	ui.Watch(moving.Get, func(_, _ bool) { wrap.Repaint() })

	exitDur := st.exitDur
	if exitDur <= 0 {
		exitDur = 70 * time.Millisecond
	}
	exitEase := st.exitEase
	if exitEase == nil {
		exitEase = ui.CubicBezier(0.4, 0, 1, 1)
	}
	exitY := st.exitY
	if exitY == 0 && st.enterY != 0 {
		exitY = -st.enterY
	}
	swapAnimAttr := s.Of(
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: st.enterDur, Ease: st.enterEase},
			Opacity:      true,
			Pose:         true,
			ExitDuration: exitDur,
			ExitEase:     exitEase,
			AfterExits:   st.afterExits,
		}),
		s.Enter(s.Y(st.enterY), s.Opacity(0)),
		s.Exit(s.Y(exitY), s.Opacity(0)),
	)

	wrap.Children(func() {
		ui.DynamicOn(readKey, func(k string) {
			inner := ui.Row().Key(key+"-in-"+k).Style(
				s.Height(boxH),
				s.Align(s.Center),
				s.When(func() bool { return !moving.Get() || (capped != nil && capped()) }, s.Width(s.Fill)),
				s.Dynamic(func() s.Attr {
					if readRed() {
						return s.Attr{}
					}
					return swapAnimAttr
				}),
			)
			inner.Children(func() {
				if draw != nil {
					draw(moving)
				}
			})
		})
	})
}

// OpticalSingleLineShiftY 按当前窗口字体的真实 Ascent/Descent 度量计算单行文本的视觉上移补偿量，
// 用于抵消 macOS 系统字体等顶部留白偏大导致的文字相对同行图标/容器偏下问题。
func OpticalSingleLineShiftY(c *ui.Context, fontSize float32) float32 {
	if c == nil || fontSize <= 0 {
		return 0
	}
	l := c.ShapeText("另外1A", s.Of(s.FontSize(fontSize), s.FontFeatures("tnum")), 0)
	if l == nil || len(l.Lines) == 0 {
		return 0
	}
	ln := l.Lines[0]
	boxMidAboveBase := ln.Baseline - ln.Height/2
	visualMidAboveBase := fontSize * 0.33
	shift := boxMidAboveBase - visualMidAboveBase
	if shift <= 0 {
		return 0
	}
	return min(shift, fontSize*0.14)
}

// OpticalSingleLineBoxHeight 返回规整到整数逻辑像素的单行换句容器高度，消除亚像素高度尾巴引起的上下取整错位。
func OpticalSingleLineBoxHeight(c *ui.Context, fontSize float32, sample string) float32 {
	boxH := float32(math.Round(float64(fontSize * 1.44)))
	if c != nil && sample != "" && fontSize > 0 {
		l := c.ShapeText(sample, s.Of(s.FontSize(fontSize), s.FontFeatures("tnum")), 0)
		if l != nil && l.Height > 0 {
			boxH = max(boxH, float32(math.Ceil(float64(l.Height))))
		}
	}
	return boxH
}

// OpticalSingleLineMarginAttr 返回响应主题字体变更的底部补偿边距，使单行文本墨水中线与同行图标/容器精准对齐。
func OpticalSingleLineMarginAttr(c *ui.Context, fontSize float32) s.Attr {
	if c == nil || fontSize <= 0 {
		return s.Attr{}
	}
	return s.Dynamic(func() s.Attr {
		// 订阅窗口主题字体变更，确保用户切换 UI 字体栈后零重建重算光学偏移。
		_ = c.Theme()
		shift := OpticalSingleLineShiftY(c, fontSize)
		if shift <= 0 {
			return s.Attr{}
		}
		return s.Margin(0, 0, shift*2, 0)
	})
}

// plumeAnimatedText 是一句纯文字的换句：按 swapKey 错峰换句并隔离旧句快照（退场期冻结旧文案防重影），
// 同一 swapKey 里字变了仅平滑缓动宽度。
func plumeAnimatedText[K, T ui.StringValue, BC, LC ColorValue](
	key string,
	swapKey K,
	text T,
	fontSize float32,
	baseCol BC,
	litCol LC,
	glide bool,
	st SwapStyle,
	reduced bool,
	maxW func() float32,
) {
	readKey, _, keyStatic := stringValueReader(swapKey)
	readText, _, textStatic := stringValueReader(text)
	c := ui.Current()
	fontStyle := s.Of(s.FontSize(fontSize), s.FontFeatures("tnum"))
	initStr := ui.Untrack(readText)
	boxH := OpticalSingleLineBoxHeight(c, fontSize, initStr)
	opticalMargin := OpticalSingleLineMarginAttr(c, fontSize)

	lastText := ui.Untrack(readText)
	readSafeText := func() string {
		if s := readText(); s != "" {
			lastText = s
			return s
		}
		return lastText
	}
	textW := ui.NewMemo(func() float32 {
		str := readSafeText()
		if str == "" {
			return 0
		}
		return c.ShapeText(str, fontStyle, 0).Width
	})
	clampedW := ui.NewMemo(func() float32 {
		w := textW.Get()
		if maxW != nil {
			if capW := maxW(); capW > 0 && w > capW {
				return capW
			}
		}
		return w
	})
	var isCapped func() bool
	if maxW != nil {
		isCapped = func() bool {
			capW := maxW()
			return capW > 0 && textW.Get() > capW
		}
	}

	plumeSwapContentCore(key, swapKey, clampedW, isCapped, boxH, st, reduced, nil, func(moving ui.Reader[bool]) {
		// 为当前 swapKey 实例建立独立文案快照：仅同键期间跟随非空文案更新，切键退场期严格冻结旧句文案防止窜入新句或瞬态空串。
		scopedText := readSafeText
		if !keyStatic && !textStatic {
			ownKey := ui.Untrack(readKey)
			frozen := ui.Untrack(readSafeText)
			scopedText = func() string {
				if readKey() == ownKey {
					if cur := readSafeText(); cur != "" {
						frozen = cur
					}
				}
				return frozen
			}
		}
		if glide {
			readBase, _, _ := colorValueReader(baseCol)
			readLit, _, _ := colorValueReader(litCol)
			glideVal := scopedText
			if textStatic {
				glideVal = readText
			}
			primitive.Text(primitive.TextSpec{
				Value:         glideVal,
				FontSize:      fontSize,
				Color:         readBase,
				GlideLitColor: readLit,
				TabularNums:   true,
				SingleLine:    true,
				Glide:         func() bool { return !reduced },
				ExtraStyle:    []s.Attr{opticalMargin},
			})
			return
		}
		textStyle := s.Of(
			s.FontSize(fontSize),
			s.FontFeatures("tnum"),
			textColorAttr(baseCol),
			opticalMargin,
			s.Dynamic(func() s.Attr {
				if moving.Get() && (isCapped == nil || !isCapped()) {
					return s.NoWrap(true)
				}
				return s.Of(s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
			}),
		)
		if textStatic {
			ui.Text(text).Style(textStyle)
			return
		}
		ui.Text(scopedText).Style(textStyle)
	})
}

// PlumeRollText 对齐旧 Plume RollWords：rollKey 换了才错峰滚动切换，同一 rollKey 里字变了只缓宽度。
func PlumeRollText[K, T ui.StringValue, BC, LC ColorValue](key string, rollKey K, text T, fontSize float32, baseCol BC, litCol LC, glide, reduced bool) {
	plumeAnimatedText(key, rollKey, text, fontSize, baseCol, litCol, glide, SwapStyleRoll, reduced, nil)
}

// PlumeSwapTextContinuousMax 采用并行微错位交叉切句（零 0% 空白死区帧）渲染流式运行状态词，并受动态 maxW 上限钳制（<=0 表示不限宽），
// 用于严格单行容器中防止长短语撑爆右侧读数并保持流畅单行截断。
func PlumeSwapTextContinuousMax[K, T ui.StringValue, BC, LC ColorValue](
	key string, swapKey K, text T, fontSize float32,
	baseCol BC, litCol LC, glide, reduced bool, maxW func() float32,
) {
	plumeAnimatedText(key, swapKey, text, fontSize, baseCol, litCol, glide, SwapStyleContinuous, reduced, maxW)
}

// PlumeSwapText 渲染可平滑换句的单行文字：swapKey 变更时旧句冻结快照 70ms 净滚出后新句 150ms 净滚入（零原地叠字），
// 同一 swapKey 内文字增减仅缓动容器宽度；glide 控制扫光效果，reduced 控制减弱动效瞬切。
func PlumeSwapText[K, T ui.StringValue, BC, LC ColorValue](key string, swapKey K, text T, fontSize float32, baseCol BC, litCol LC, glide, reduced bool) {
	plumeAnimatedText(key, swapKey, text, fontSize, baseCol, litCol, glide, SwapStyleSwap, reduced, nil)
}

const (
	// LightboxSlideDuration 与 LightboxSlideGap 对齐旧版 Electron ImageViewer.tsx（300ms 横滑与 56px 间距）。
	LightboxSlideDuration = 300 * time.Millisecond
	LightboxSlideGap      = float32(56)
)

// ImageSlideTrack 驱动灯箱左右切图时旧图离场与新图入场的 300ms 同屏横滑轨迹（零 CPU ClipMask）。
type ImageSlideTrack struct {
	Active        bool
	Dir           int
	Span          float32
	PartingSource ui.ImageSource
	PartingStart  ui.Rect
	PartingRadius float32
	StartAt       time.Time
	StartPending  bool
	Duration      time.Duration
}

// Start 启动一次灯箱横滑切图；reduced 为 true 或参数无效时立即复位为瞬切。
func (t *ImageSlideTrack) Start(now time.Time, dir int, span float32, partingSource ui.ImageSource, partingStart ui.Rect, partingRadius float32, reduced bool) {
	if reduced || dir == 0 || partingSource == nil || partingStart.W <= 0 || partingStart.H <= 0 || span <= 0 {
		t.Reset()
		return
	}
	stepDir := 1
	if dir < 0 {
		stepDir = -1
	}
	*t = ImageSlideTrack{
		Active:        true,
		Dir:           stepDir,
		Span:          span,
		PartingSource: partingSource,
		PartingStart:  partingStart,
		PartingRadius: partingRadius,
		StartAt:       now,
		StartPending:  true,
		Duration:      LightboxSlideDuration,
	}
}

// Reset 彻底清空进行中的切图滑动轨迹。
func (t *ImageSlideTrack) Reset() { *t = ImageSlideTrack{} }

// Elapsed 返回距离横滑实际起点已经过的时长，并在首个更晚时刻完成首帧延后定锚。
func (t *ImageSlideTrack) Elapsed(now time.Time) time.Duration {
	if t == nil || !t.Active || t.Duration <= 0 {
		return 0
	}
	if t.StartPending && now.After(t.StartAt) {
		t.StartAt = now
		t.StartPending = false
	}
	if !now.After(t.StartAt) {
		return 0
	}
	return now.Sub(t.StartAt)
}

// Sample 按实时时钟采样当前横滑进度 k∈[0,1]、是否仍在运动及剩余时长。
func (t *ImageSlideTrack) Sample(now time.Time) (k float32, moving bool, remaining time.Duration) {
	if t == nil || !t.Active || t.Duration <= 0 {
		return 1, false, 0
	}
	elapsed := t.Elapsed(now)
	if elapsed <= 0 {
		return 0, true, t.Duration
	}
	if elapsed >= t.Duration {
		return 1, false, 0
	}
	u := float32(elapsed.Seconds() / t.Duration.Seconds())
	return clamp01(theme.EasePlumeOut(u)), true, t.Duration - elapsed
}

// SampleOffsets 计算时刻 now 下离场旧图与入场新图各自的横向偏移（DIP）及是否仍在运动。
func (t *ImageSlideTrack) SampleOffsets(now time.Time) (partingDX, enteringDX float32, moving bool) {
	if t == nil || !t.Active {
		return 0, 0, false
	}
	k, mov, _ := t.Sample(now)
	d := float32(t.Dir)
	return -d * t.Span * k, d * t.Span * (1 - k), mov
}

// SyncBuild 在视图构建阶段推进横滑状态机并在过渡期内调度落定重建。
func (t *ImageSlideTrack) SyncBuild(c *ui.Context, onTick ...func()) bool {
	if t == nil || !t.Active {
		return false
	}
	if c == nil {
		c = ui.Current()
	}
	_, moving, remaining := t.Sample(c.Now())
	if !moving {
		t.Reset()
		return false
	}
	if remaining > 0 {
		cb := func() {}
		if len(onTick) > 0 && onTick[0] != nil {
			cb = onTick[0]
		}
		c.After(remaining, cb)
	}
	return true
}
