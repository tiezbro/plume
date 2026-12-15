// popover.go 提供全应用共用的锚点浮层容器（零 *app 耦合，支持完整内容零空壳退场、自动翻边、宽度模式、列边界约束与 Esc/外侧关闭）。
package overlay

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// 浮层布局与标准宽度四档（对齐 Satin Popover 规范）。
const (
	PopoverGap        float32 = 8   // 弹层与锚点控件之间的呼吸缝
	PopoverEdgeMargin float32 = 12  // 弹层与窗口四边的最小留白
	PopoverMenuInset  float32 = 4   // 菜单正文四边内衬
	PopoverMenuRowH   float32 = 28  // 标准菜单行高
	PopoverMaxHeight  float32 = 340 // 普通列表菜单默认上限

	PopoverWidthCompact float32 = 190
	PopoverWidthDefault float32 = 224
	PopoverWidthWide    float32 = 272
	PopoverWidthPanel   float32 = 300
)

// PopoverPlacement、PopoverAlign、PopoverSurface 分别定义浮层展开方向、对齐方式与正文内衬样式。
type (
	PopoverPlacement uint8
	PopoverAlign     uint8
	PopoverSurface   uint8
)

const (
	PlacementTop PopoverPlacement = iota
	PlacementBottom
	PlacementRight
)
const (
	AlignStart PopoverAlign = iota
	AlignCenter
	AlignEnd
)
const (
	SurfaceMenu  PopoverSurface = iota // 四边 4px 内衬 + 细滚动条 + 上下渐隐边
	SurfacePanel                       // 整块交给内容，不加外圈内衬与渐隐
)

// PopoverSpec 描述锚点浮层的受控开关、定位、尺寸、动效预设、槽位与关闭行为。
type PopoverSpec struct {
	Key             string
	Open            func() bool    // 可选受控开关；非空时内部托管打开与关闭生命周期
	Anchor          ui.Element     // 锚点元素（直接传持久 Element 或 .Ref 捕获值）
	AnchorRect      func() ui.Rect // 可选矩形锚点读取器（nil 表示使用元素 Anchor；供常驻浮层跟踪锚点几何变化）
	FromPoint       bool
	Point           ui.Point
	Placement       PopoverPlacement
	Align           PopoverAlign
	NoGap           bool
	WidthMode       WidthMode
	Width           float32
	MinWidth        float32
	MaxWidth        float32
	Height          float32
	MaxHeight       float32
	Column          ui.Element // 可选水平列边界约束容器
	Surface         PopoverSurface
	NoScroll        bool
	Role            ui.AccessRole
	Label           func() string // 可选无障碍标签读取器（nil 视为空串；支持语言切换原地更新）
	MotionPreset    MotionPreset
	CustomMotion    *DropdownMotionConfig
	ClosePolicy     ClosePolicy
	ScrollState     *ui.ScrollState
	Header          func()
	NoHeaderDivider bool // 为 true 时隐藏 Header 下方 1px 分隔线，用于清爽轻量菜单标题
	Search          func()
	ScrollEdgeFade  bool // 为 true 时即便带有 Header/Footer 仍在滚动溢出边绘制柔和渐隐，防止文字被边线硬切
	Aside           func()
	Body            func(card ui.Element)
	Footer          func()
	NoExit          bool // 兼容字段：为 true 时关闭当帧立刻卸载（0ms 退场）
	HandleEscape    bool
	CustomChrome    bool // 为 true 时跳过默认浮层描边与阴影，由 OnCard 声明定制极简外框，避免双重响应式绑定
	OnClose         func()
	OnCard          func(card ui.Element)
}

// PopoverRowRadius 返回与浮层卡片同心的响应式行圆角读取器（卡片圆角减去 4px 内衬）。
func PopoverRowRadius() func() float32 {
	r := theme.Reader()
	return func() float32 { return max(float32(0), r.Get().RCard-PopoverMenuInset) }
}

// Popover 在顶层 Overlay 中渲染并精确定位一个锚点浮层。
// 采用「透明定位壳 panel → 外层非裁切变换框 motionWrap → 内层圆角裁切卡片 card」三层解耦结构：
// 1) motionWrap 承载零位移 Opacity + 锚点极微缩，不带 Radius/Clip，彻底规避 CPU ClipMask；
// 2) 关闭时 MyGo leaveLayer 对唯一直接子节点 motionWrap 启动退场并保留完整 card 内容，零阻塞穿透底层点击。
func Popover(spec PopoverSpec) {
	if spec.Open != nil {
		openFn := spec.Open
		spec.Open = nil
		PopoverHost(openFn, PopoverHostOptions{
			MotionPreset: spec.MotionPreset,
			CustomMotion: spec.CustomMotion,
			NoExit:       spec.NoExit,
		}, func() {
			renderPopover(spec)
		})
		return
	}
	renderPopover(spec)
}

func renderPopover(spec PopoverSpec) {
	c := ui.Current()
	pal := theme.Reader()
	host := currentPopoverHost()
	reducedFn := theme.ReducedOf(pal)
	initCfg := host.resolve(spec, ui.Untrack(reducedFn))

	anchorEl := spec.Anchor
	hasRectAnchor := false
	if !spec.FromPoint && spec.AnchorRect != nil {
		if !anchorEl.Valid() {
			hasRectAnchor = true
		} else {
			initR := ui.Untrack(spec.AnchorRect)
			hasRectAnchor = initR.W > 0 && initR.H > 0
		}
	}
	if !spec.FromPoint && !hasRectAnchor && !anchorEl.Valid() {
		if spec.OnClose != nil {
			onClose := spec.OnClose
			c.Post(onClose)
		}
		return
	}

	winSize := c.Size()
	gap := PopoverGap
	if spec.FromPoint || spec.NoGap {
		gap = 0
	}
	role := spec.Role
	if role == 0 {
		role = ui.RoleMenu
	}
	place := popoverPlacement(spec.Placement, spec.Align, gap)
	readAnchorRect := func() ui.Rect {
		if spec.FromPoint {
			return ui.Rect{X: spec.Point.X, Y: spec.Point.Y}
		}
		if spec.AnchorRect != nil {
			return spec.AnchorRect()
		}
		return ui.Rect{}
	}

	// 坐标点或显式矩形锚点：先在独立 Overlay 放置不可交互锚盒，供紧随其后的 ui.AttachTo 统一自动翻边与贴边。
	target := anchorEl
	if spec.FromPoint || hasRectAnchor {
		anchorKey := spec.Key + "-rect"
		if spec.FromPoint {
			anchorKey = spec.Key + "-pt"
		}
		ui.Overlay(func() {
			target = ui.Box().Key(anchorKey).Style(
				style.Position(style.Absolute),
				style.Left(func() style.Length {
					r := readAnchorRect()
					return style.Px(min(max(float32(0), r.X), max(float32(0), winSize.Get().Width)))
				}),
				style.Top(func() style.Length {
					r := readAnchorRect()
					return style.Px(min(max(float32(0), r.Y), max(float32(0), winSize.Get().Height)))
				}),
				style.Width(func() style.Length { return style.Px(max(float32(0), readAnchorRect().W)) }),
				style.Height(func() style.Length { return style.Px(max(float32(0), readAnchorRect().H)) }),
			).IgnoreInput(true)
		})
	}

	var targetSize ui.Reader[ui.Size]
	if spec.WidthMode == WidthMatchAnchor && !spec.FromPoint && !hasRectAnchor && target.Valid() {
		targetSize = target.Size()
	}
	calcWantWidth, useFixedWidth := makePopoverWidthSolver(spec, hasRectAnchor, readAnchorRect, target, targetSize)

	enterSide := place.Side
	if enterSide == 0 {
		enterSide = ui.SideBottom
	}

	ui.AttachTo(target, place, func(panel ui.Element) {
		// 三层零位移零 ClipMask 分离结构：
		// 1) panel（l.root，parent==0，透明无 Radius/Clip）：独占 Enter 入场（150ms SatinOpen 淡入 + 锚点原位微展），
		//    确保 MyGo enters(panel)==true 100% 生效并自动享受 attachedOrigin 精确对齐与翻边自适应；
		// 2) motionWrap（panel 唯一直接子节点，透明无 Radius/Clip）：独占 Exit 退场（110ms EaseIn 轻收淡出），
		//    关闭时 MyGo leaveLayer 对 motionWrap 启动 startExit 并完整保留 card 与内部文字（零空壳、零阻塞穿透）；
		// 3) card（motionWrap 唯一子节点）：承载圆角、底色、描边、阴影与 Overflow(Clip) 滚动内容。
		panelAttrs := []style.Attr{
			style.Direction(style.Vertical),
			style.Align(style.Stretch),
			style.Overflow(style.Visible),
		}
		if !spec.FromPoint && spec.Placement != PlacementRight && spec.Column.Valid() {
			panelAttrs = append(panelAttrs, popoverColumnClampAttr(spec, winSize, target, hasRectAnchor, readAnchorRect, calcWantWidth))
		}
		_, isStaticScope := theme.Scoped()
		allowMotion := spec.MotionPreset != MotionInstant && (spec.CustomMotion == nil || !spec.CustomMotion.Instant)
		type popoverMotionSnap struct {
			reduced bool
			prof    motion.Profile
		}
		mr := motion.Reader()
		var motionMemo *ui.Memo[popoverMotionSnap]
		if allowMotion && !isStaticScope && theme.IsBound() {
			// 用可比较快照 Memo 隔离主题明暗逐帧插值，仅在 ReduceMotion 或窗口动效规则真正变更时重算样式。
			motionMemo = ui.NewMemo(func() popoverMotionSnap {
				return popoverMotionSnap{
					reduced: reducedFn(),
					prof:    mr.Get(),
				}
			})
		}
		if allowMotion {
			if motionMemo != nil {
				panelAttrs = append(panelAttrs, style.Dynamic(func() style.Attr {
					snap := motionMemo.Get()
					cfg := host.resolveWithProfile(spec, snap.reduced, snap.prof)
					if cfg.Instant || cfg.EnterDuration <= 0 {
						return ui.Animate(nil)
					}
					return theme.MotionAttr(popoverPanelEnterSpec(cfg))
				}))
			} else if !initCfg.Instant && initCfg.EnterDuration > 0 {
				panelAttrs = append(panelAttrs, theme.MotionAttr(popoverPanelEnterSpec(initCfg)))
			}
		}
		panel.Key(spec.Key + "-layer").Style(panelAttrs...)

		wrapAttrs := []style.Attr{
			style.Direction(style.Vertical),
			style.Align(style.Stretch),
			style.Shrink(1),
			style.MinHeight(0),
			style.Overflow(style.Visible),
		}
		if useFixedWidth {
			wrapAttrs = append(wrapAttrs, style.Width(func() style.Length {
				availW := max(float32(160), winSize.Get().Width-PopoverEdgeMargin*2)
				w, _ := calcWantWidth(availW)
				return style.Px(w)
			}))
		} else {
			if spec.MinWidth > 0 {
				wrapAttrs = append(wrapAttrs, style.MinWidth(func() style.Length {
					availW := max(float32(160), winSize.Get().Width-PopoverEdgeMargin*2)
					return style.Px(min(spec.MinWidth, availW))
				}))
			}
			wrapAttrs = append(wrapAttrs, style.MaxWidth(func() style.Length {
				availW := max(float32(160), winSize.Get().Width-PopoverEdgeMargin*2)
				if spec.MaxWidth > 0 {
					return style.Px(min(spec.MaxWidth, availW))
				}
				return style.Px(availW)
			}))
		}
		var cardMaxHAttr style.Attr
		if spec.Height > 0 {
			wrapAttrs = append(wrapAttrs, style.Height(func() style.Length {
				availH := max(float32(120), winSize.Get().Height-PopoverEdgeMargin*2)
				return style.Px(min(spec.Height, availH))
			}))
		} else if spec.MaxHeight > 0 {
			maxHFn := func() style.Length {
				availH := max(float32(120), winSize.Get().Height-PopoverEdgeMargin*2)
				return style.Px(min(spec.MaxHeight, availH))
			}
			wrapAttrs = append(wrapAttrs, style.MaxHeight(maxHFn))
			cardMaxHAttr = style.MaxHeight(maxHFn)
		}

		motionWrap := ui.Column().Key(spec.Key + "-motion").Style(wrapAttrs...)
		if allowMotion {
			// 退场缩放原点按 (enterSide, spec.Align) 在挂载期锁定，绝不监听次帧 AttachedPlacement 翻转重算导致二次跳动。
			if motionMemo != nil {
				motionWrap.Style(style.Dynamic(func() style.Attr {
					snap := motionMemo.Get()
					cfg := host.resolveWithProfile(spec, snap.reduced, snap.prof)
					if cfg.Instant || cfg.ExitDuration <= 0 {
						return ui.Animate(nil)
					}
					return theme.MotionAttr(popoverWrapExitSpec(cfg, enterSide, spec.Align))
				}))
			} else if !initCfg.Instant && initCfg.ExitDuration > 0 {
				motionWrap.Style(theme.MotionAttr(popoverWrapExitSpec(initCfg, enterSide, spec.Align)))
			}
		}

		cardAttrs := []style.Attr{
			style.Direction(style.Vertical),
			style.Align(style.Stretch),
			style.Shrink(1),
			style.MinHeight(0),
			style.Radius(func() float32 { return pal.Get().RCard }),
			style.Background(func() style.Color { return pal.Get().Float }),
			style.Overflow(style.Clip),
		}
		if useFixedWidth {
			cardAttrs = append(cardAttrs, style.Width(style.Fill))
		}
		if spec.Height > 0 {
			cardAttrs = append(cardAttrs, style.Height(style.Fill))
		} else if spec.MaxHeight > 0 {
			cardAttrs = append(cardAttrs, cardMaxHAttr)
		}
		if !spec.CustomChrome {
			cardAttrs = append(cardAttrs,
				style.BorderWidth(1),
				style.BorderColor(func() style.Color { return pal.Get().LineFloat }),
				style.Dynamic(func() style.Attr { return theme.PopoverShadowAttr(pal.Get().DarkMix) }),
			)
		}

		motionWrap.Children(func() {
			card := ui.Box().Key(spec.Key).Style(cardAttrs...).Role(role)
			if spec.Label != nil {
				card.Label(spec.Label)
			} else {
				card.Label("")
			}
			if spec.OnClose != nil {
				closed := false
				closeOnce := func() {
					if !closed {
						closed = true
						spec.OnClose()
					}
				}
				card.OnPressOutside(closeOnce)
				if !spec.HandleEscape {
					card.OverlayShortcut(0, ui.KeyEscape, closeOnce)
				}
			}
			// 内容与 OnCard 均挂载于 card 内部，确保 panel -> motionWrap -> card 维持单链独占子节点结构。
			card.Children(func() {
				if spec.OnCard != nil {
					spec.OnCard(card)
				}
				buildPopoverContent(spec, card)
			})
		})
	})
}
