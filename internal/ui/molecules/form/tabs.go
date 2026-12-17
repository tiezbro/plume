// tabs.go 提供复刻 Arc UI 物理特性的通用滑动高亮 Tabs 原语（TabStrip），
// 支持底轨分段（Track）、浮动胶囊（GhostPill）与大标题底线（Underline）三种变体，
// 采用 240ms 临界阻尼零过冲弹簧底层滑行，触发器切换仅过渡文字颜色绝不抖宽，支持键盘导航与减弱动效瞬切。
package form

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	tabSliderSpringDur       = 240 * time.Millisecond
	tabSliderSettleThreshold = float64(0.9985)
)

var (
	tabSliderSpring = ui.SpringOptions{
		Duration: tabSliderSpringDur,
		Bounce:   0,
	}
	tabSliderSettle = tabSliderSpring.SettleTime()
)

// TabVariant 指定 TabStrip 的视觉呈现变体。
type TabVariant uint8

const (
	// TabVariantTrack 带柔和底轨与浮面滑块（对齐 uiarc.dev/components/tabs）。
	TabVariantTrack TabVariant = iota
	// TabVariantGhostPill 无外底轨、底层浮动胶囊滑行（对齐 Arc UI Agent gallery 筛选条）。
	TabVariantGhostPill
	// TabVariantUnderline 无外框页签 + 底部 2.5px 精致滑动指示条（用于一级大标题 Tabs）。
	TabVariantUnderline
)

// TabItem 描述 TabStrip 中的单个页签触发器。
type TabItem struct {
	ID             string        // 业务唯一标识
	Key            string        // 可选稳定元素 Key，空时自动按 stripKey + ID 拼装
	Label          func() string // 响应式文案读取器
	Icon           *ui.SVG       // 可选前导矢量图标（自动启用 AnimatedIconGroup 微动效）
	IconSize       float32       // <=0 时默认 15px
	LeadingDivider bool          // 在该项左侧插入 1×16px 细竖线分隔（共享同一滑轨）
}

// TabStripSpec 配置通用 Arc 风格滑动高亮 TabStrip。
type TabStripSpec struct {
	Key        string
	Variant    TabVariant
	Items      []TabItem
	ActiveID   func() string // 响应式当前激活项 ID；未命中时滑块自动收起
	OnSelect   func(id string)
	Height     float32
	FontSize   float32
	FontWeight s.Weight
	Gap        float32
	ItemPadX   float32
	FillWidth  bool
	ReadOnly   bool // 为 true 时仅作静态/退场镜像，禁用交互回调与键盘导航
	// Trailing 渲染在滑轨末尾的扩展区域（如溢出「更多」按钮或右端对齐辅助动作）。
	Trailing func()
	// TrailingActiveAnchor 在 ActiveID 未命中主列表但命中尾部溢出触发器（如「更多」中的隐藏分类）时，
	// 返回该尾部触发器元素，使底层滑动指示器同样可平滑滑入该锚点。
	TrailingActiveAnchor func() (ui.Element, bool)
}

// tabSliderTrack 使用临界阻尼零过冲弹簧（240ms, bounce: 0）追踪滑块左右边缘像素坐标，
// 支持中途连点实时打断续接、减弱动效零帧瞬切与稳态 0fps 停钟。
type tabSliderTrack struct {
	inited  bool
	active  bool
	lastKey string
	from    [2]float32
	target  [2]float32
	startAt time.Time
	spring  ui.SpringOptions
	settle  time.Duration
}

func (t *tabSliderTrack) snap(key string, left, right float32) {
	t.inited = true
	t.active = false
	t.lastKey = key
	t.from = [2]float32{left, right}
	t.target = [2]float32{left, right}
}

func (t *tabSliderTrack) sync(now time.Time, key string, left, right float32, reduced bool) {
	t.syncWithDuration(now, key, left, right, reduced, tabSliderSpring.Duration)
}

func (t *tabSliderTrack) syncWithDuration(now time.Time, key string, left, right float32, reduced bool, dur time.Duration) {
	if right <= left {
		return
	}
	if !t.inited || reduced || dur <= 0 {
		t.snap(key, left, right)
		return
	}
	if key == t.lastKey {
		if !t.active {
			t.from = [2]float32{left, right}
			t.target = [2]float32{left, right}
		} else {
			t.target = [2]float32{left, right}
		}
		return
	}
	curL, curR, _ := t.sample(now)
	t.lastKey = key
	t.from = [2]float32{curL, curR}
	t.target = [2]float32{left, right}
	t.startAt = now
	t.spring = ui.SpringOptions{Duration: dur, Bounce: 0}
	t.settle = t.spring.SettleTime()
	t.active = true
}

func (t *tabSliderTrack) sample(now time.Time) (left, right float32, moving bool) {
	if !t.inited {
		return 0, 0, false
	}
	if !t.active {
		return t.target[0], t.target[1], false
	}
	elapsed := now.Sub(t.startAt)
	if elapsed < 0 {
		elapsed = 0
	}
	sp := t.spring
	settle := t.settle
	if sp.Duration <= 0 {
		sp = tabSliderSpring
		settle = tabSliderSettle
	}
	rawP := sp.Progress(elapsed)
	if elapsed >= settle || rawP >= tabSliderSettleThreshold {
		t.active = false
		t.from = t.target
		return t.target[0], t.target[1], false
	}
	prog := float32(max(0.0, min(1.0, rawP)))
	l := t.from[0] + (t.target[0]-t.from[0])*prog
	r := t.from[1] + (t.target[1]-t.from[1])*prog
	return l, r, true
}

// TabStrip 渲染通用 Arc 风格滑动高亮 Tabs 条。
// 底层滑块在 Draw 阶段按无 Pose 布局相对坐标推进，绝不遮挡文字；触发器统一字重仅变色，切换无布局抖宽。
func TabStrip(spec TabStripSpec) ui.Element {
	if len(spec.Items) == 0 {
		return ui.Element{}
	}
	pal := theme.Reader()
	isReducedFn := theme.ReducedOf(pal)
	readActive := func() string {
		if spec.ActiveID != nil {
			return spec.ActiveID()
		}
		return ""
	}

	itemH, fontSize, fontWeight, gap, padX := resolveTabStripMetrics(spec)
	trackAttrs := buildTabStripContainerAttrs(spec, pal, gap)
	track := ui.Row().Key(spec.Key).Role(ui.RoleTabList).Style(trackAttrs...)
	if !spec.ReadOnly && spec.OnSelect != nil {
		attachTabStripKeyboard(track, spec.Items, readActive, spec.OnSelect)
	}

	itemEls := make([]ui.Element, len(spec.Items))
	itemIndexByID := make(map[string]int, len(spec.Items))
	for i, it := range spec.Items {
		itemIndexByID[it.ID] = i
	}

	track.Children(func() {
		for i, item := range spec.Items {
			idx := i
			it := item
			if it.LeadingDivider {
				ui.Box().Style(
					s.Width(1), s.Height(16), s.Margin(0, theme.Space6), s.NoShrink(true),
					s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Line })),
				)
			}
			itemEls[idx] = buildTabStripItem(spec, pal, isReducedFn, it, idx, readActive, itemH, fontSize, fontWeight, padX)
		}
		if spec.Trailing != nil {
			spec.Trailing()
		}
	})

	trackSize := track.Size()
	ui.Effect(func() {
		_ = readActive()
		_ = trackSize.Get()
		if spec.TrailingActiveAnchor != nil {
			_, _ = spec.TrailingActiveAnchor()
		}
		track.Repaint()
	})

	mr := motion.Reader()
	slider := &tabSliderTrack{}
	track.Draw(func(painter *ui.Painter, tr ui.Rect) {
		activeID := ui.Untrack(readActive)
		targetEl, slideKey, ok := resolveTabSlideTarget(activeID, itemIndexByID, itemEls, spec.TrailingActiveAnchor)
		if !ok {
			*slider = tabSliderTrack{}
			return
		}
		origin := track.LayoutBounds()
		target := targetEl.LayoutBounds()
		if target.W <= 0 || origin.W <= 0 || tr.W <= 0 {
			return
		}
		left := target.X - origin.X
		right := left + target.W
		now := painter.Now()
		prof := mr.Peek()
		reduced := ui.Untrack(isReducedFn) || prof.Reduced || prof.Instant
		tabDur := prof.Tab
		if tabDur <= 0 && !reduced {
			tabDur = tabSliderSpring.Duration
		}
		slider.syncWithDuration(now, slideKey, left, right, reduced, tabDur)
		l, r, moving := slider.sample(now)
		if moving {
			painter.RepaintNext()
		}
		if r-l < 2 {
			return
		}
		drawTabSliderIndicator(painter, tr, l, r, spec.Variant, pal.Peek())
	})
	theme.RepaintOn(track, pal)
	return track
}

func resolveTabStripMetrics(spec TabStripSpec) (itemH, fontSize float32, fontWeight s.Weight, gap, padX float32) {
	switch spec.Variant {
	case TabVariantUnderline:
		itemH = 0
		fontSize = theme.FontH1
		fontWeight = theme.WeightSemibold
		gap = theme.Space20
		padX = 0
	case TabVariantTrack:
		itemH = theme.HeightCompact
		fontSize = theme.FontSmall
		fontWeight = theme.WeightMedium
		gap = 2
		padX = theme.Space12
	default:
		itemH = theme.HeightForm
		fontSize = theme.FontTitle
		fontWeight = theme.WeightMedium
		gap = theme.Space4
		padX = 12
	}
	if spec.Height > 0 {
		itemH = spec.Height
	}
	if spec.FontSize > 0 {
		fontSize = spec.FontSize
	}
	if spec.FontWeight != 0 {
		fontWeight = spec.FontWeight
	}
	if spec.Gap > 0 {
		gap = spec.Gap
	}
	if spec.ItemPadX > 0 {
		padX = spec.ItemPadX
	}
	return itemH, fontSize, fontWeight, gap, padX
}

func buildTabStripContainerAttrs(spec TabStripSpec, pal ui.Reader[theme.Palette], gap float32) []s.Attr {
	attrs := []s.Attr{s.Align(s.Center), s.Gap(gap)}
	if spec.FillWidth {
		attrs = append(attrs, s.Width(s.Fill))
	} else {
		attrs = append(attrs, s.NoShrink(true))
	}
	if spec.Variant == TabVariantTrack {
		attrs = append(attrs,
			s.Padding(2),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(primitive.ResolveRadius(cur, primitive.RadiusBtn)),
					s.Background(cur.Ink.Alpha(0.06)),
				)
			}),
		)
	}
	if spec.Variant == TabVariantUnderline {
		attrs = append(attrs, s.Padding(0, 0, 4, 0))
	}
	return attrs
}

func attachTabStripKeyboard(
	track ui.Element,
	items []TabItem,
	readActive func() string,
	onSelect func(string),
) {
	// 仅接管水平方向键与 Home/End，保留上下方向键用于外层页面滚动，并避免切页时强制点亮外扩焦环抢过滑块动画。
	track.OnKey(func(e ui.KeyEvent) bool {
		if e.Mods != 0 || len(items) == 0 {
			return false
		}
		curIdx := -1
		curID := ui.Untrack(readActive)
		for i, it := range items {
			if it.ID == curID {
				curIdx = i
				break
			}
		}
		var nextIdx int
		switch e.Key {
		case ui.KeyLeft:
			if curIdx <= 0 {
				nextIdx = len(items) - 1
			} else {
				nextIdx = curIdx - 1
			}
		case ui.KeyRight:
			if curIdx < 0 || curIdx >= len(items)-1 {
				nextIdx = 0
			} else {
				nextIdx = curIdx + 1
			}
		case ui.KeyHome:
			nextIdx = 0
		case ui.KeyEnd:
			nextIdx = len(items) - 1
		default:
			return false
		}
		onSelect(items[nextIdx].ID)
		return true
	})
}

func buildTabStripItem(
	spec TabStripSpec,
	pal ui.Reader[theme.Palette],
	isReducedFn func() bool,
	it TabItem,
	idx int,
	readActive func() string,
	itemH, fontSize float32,
	fontWeight s.Weight,
	padX float32,
) ui.Element {
	itemKey := it.Key
	if itemKey == "" {
		itemKey = fmt.Sprintf("%s-tab-%d-%s", spec.Key, idx, it.ID)
	}
	labelFn := it.Label
	if labelFn == nil {
		labelFn = func() string { return "" }
	}
	activeFn := func() bool { return readActive() == it.ID }
	padAttr := s.Padding(0, padX)
	if spec.Variant == TabVariantUnderline {
		padAttr = s.Padding(theme.Space2, padX)
	}
	customRad := float32(0)
	radTok := primitive.RadiusBtn
	if spec.Variant == TabVariantGhostPill {
		customRad = 16
	} else if spec.Variant == TabVariantUnderline {
		radTok = primitive.RadiusNone
	}

	extra := []s.Attr{
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			noLag := cur.Animating || isReducedFn()
			if spec.Variant == TabVariantGhostPill {
				// 仅非激活项在悬停时呈现极轻柔底色；激活项由底层共享胶囊统一承接，避免点击切换瞬间残留双底鬼影。
				hoverBg := cur.Ink.Alpha(theme.Lerp(0.04, 0.06, cur.DarkMix))
				if activeFn() {
					return s.Of(s.Background(s.Transparent), ui.Animate(nil))
				}
				return s.Of(
					s.Background(s.Transparent),
					s.Hover(s.Background(hoverBg)),
					theme.HoverAttr(noLag),
				)
			}
			return theme.HoverWithAttr(motion.TabLabelColorSpec(), noLag)
		}),
	}
	if spec.Variant == TabVariantUnderline {
		extra = append(extra, theme.LivePressMotion())
	}

	var onClick func()
	var selectedFn func() bool
	if !spec.ReadOnly {
		// 仅交互态绑定响应式 Checked 选态；ReadOnly 退场镜像走下方静态 bool，避免常量 ActiveID 触发 StaticEffects。
		selectedFn = activeFn
		if spec.OnSelect != nil {
			id := it.ID
			onClick = func() { spec.OnSelect(id) }
		}
	}
	iconSize := it.IconSize
	if iconSize <= 0 {
		iconSize = 15
	}

	el := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          itemKey,
		Label:        labelFn,
		Tone:         primitive.ToneBare,
		Radius:       radTok,
		CustomRadius: customRad,
		Height:       itemH,
		Padding:      padAttr,
		ShrinkZero:   true,
		Selected:     selectedFn,
		ExtraStyle:   extra,
		OnClick:      onClick,
		Children: func(_ primitive.InteractiveState) {
			textColorAttr := theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				idleCol := cur.InkMuted
				hoverCol := cur.Ink
				if spec.Variant == TabVariantUnderline {
					idleCol = cur.InkFaint
					hoverCol = cur.InkMuted
				}
				return s.Of(
					s.TextColor(idleCol),
					s.GroupHover(s.TextColor(hoverCol)),
					s.When(activeFn, s.TextColor(cur.Ink)),
					theme.HoverWithAttr(motion.TabLabelColorSpec(), cur.Animating || isReducedFn()),
				)
			})
			if it.Icon == nil {
				ui.Text(labelFn).Style(
					s.FontSize(fontSize), s.FontWeight(fontWeight),
					textColorAttr, s.SingleLine(true),
				)
				return
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Box().Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.TextColor(cur.Icon),
						s.GroupHover(s.TextColor(cur.Ink)),
						s.When(activeFn, s.TextColor(cur.Ink)),
						theme.HoverWithAttr(motion.TabLabelColorSpec(), cur.Animating || isReducedFn()),
					)
				})).Children(func() {
					action.AnimatedIconGroup(itemKey+"-ico", it.Icon, iconSize, s.Color{})
				})
				ui.Text(labelFn).Style(
					s.FontSize(fontSize), s.FontWeight(fontWeight),
					textColorAttr, s.SingleLine(true),
				)
			})
		},
	})
	el.Role(ui.RoleTab)
	if spec.ReadOnly {
		el.Checked(ui.Untrack(activeFn)).IgnoreInput(true).TabStop(false)
	}
	return el
}

func resolveTabSlideTarget(
	activeID string,
	itemIndexByID map[string]int,
	itemEls []ui.Element,
	trailingAnchor func() (ui.Element, bool),
) (ui.Element, string, bool) {
	// 允许业务使用空串作为合法默认项 ID（如市场筛选的 FilterAll=""），直接按索引表命中后再回退尾部锚点。
	if idx, ok := itemIndexByID[activeID]; ok && idx >= 0 && idx < len(itemEls) && itemEls[idx].Valid() {
		return itemEls[idx], "item:" + activeID, true
	}
	if trailingAnchor != nil {
		type trailingRes struct {
			el ui.Element
			ok bool
		}
		res := ui.Untrack(func() trailingRes {
			el, ok := trailingAnchor()
			return trailingRes{el: el, ok: ok}
		})
		if res.ok && res.el.Valid() {
			return res.el, "trailing:" + activeID, true
		}
	}
	return ui.Element{}, "", false
}

func drawTabSliderIndicator(
	painter *ui.Painter,
	tr ui.Rect,
	l, r float32,
	variant TabVariant,
	curPal theme.Palette,
) {
	d := curPal.DarkMix
	switch variant {
	case TabVariantUnderline:
		const barH float32 = 2.5
		const barR float32 = 1.25
		kr := ui.Rect{
			X: float32(math.Round(float64(tr.X + l))),
			Y: tr.Y + tr.H - barH,
			W: max(float32(2), float32(math.Round(float64(r-l)))),
			H: barH,
		}
		painter.Fill(kr, curPal.Ink.Alpha(theme.Lerp(0.88, 0.92, d)), barR)
	case TabVariantTrack:
		railR := max(float32(0), primitive.ResolveRadius(curPal, primitive.RadiusBtn)-2)
		kr := ui.Rect{X: tr.X + l, Y: tr.Y + 2, W: r - l, H: max(float32(4), tr.H-4)}
		if shadowAlpha := 0.12 * (1 - d); shadowAlpha > 0.005 {
			painter.Shadow(kr, railR, 0, 1, 2.5, 0, s.RGBA(0, 0, 0, shadowAlpha))
		}
		painter.Fill(kr, curPal.Shell.MixOklab(curPal.Elevated, d), railR)
		if strokeAlpha := 0.06 * (1 - d); strokeAlpha > 0.005 {
			painter.Border(kr, curPal.Ink.Alpha(strokeAlpha), 0.5, railR)
		}
	default:
		const pillR float32 = 16
		kr := ui.Rect{X: tr.X + l, Y: tr.Y, W: r - l, H: tr.H}
		// 统一浅深色浮动胶囊对比度：浅色白底稳定呈 #ECECEC，深色暗底稳定呈 #313131，全页一致不发虚。
		bg := curPal.Ink.Alpha(theme.Lerp(0.075, 0.115, d))
		painter.Fill(kr, bg, pillR)
		strokeAlpha := theme.Lerp(0.055, 0.085, d)
		painter.Border(kr, curPal.Ink.Alpha(strokeAlpha), 0.75, pillR)
	}
}
