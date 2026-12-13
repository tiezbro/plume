// command_menu.go 提供面向 /、@、$ 等前缀补全的 L2 极简原生命令菜单分子组件（零业务与 *app 依赖）。
// 核心入口为 CommandMenu 与 CommandMenuActiveScrollY：外层 Popover 与 NativeScroll 常驻挂载，
// 悬停与键盘切项仅经响应式 Active 原地更新选中条，零重建、零弹顶；关键词高亮渲染见 command_menu_highlight.go。
package overlay

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// 命令菜单布局常量：统一 34px 极简单行密度，上下 4px 轻盈边距与左右通栏贴边，最多展示约 8 条后平滑滚动。
const (
	CommandMenuMaxWidth          float32 = 580
	CommandMenuDefaultWidth      float32 = 540
	CommandMenuMaxHeight         float32 = 280 // 8 * 34 + 2 * 4
	CommandMenuCompactBreakpoint float32 = 460 // 保留兼容常量；当前全宽度统一 34px 单行
	CommandMenuSingleRowH        float32 = 34
	CommandMenuTwoLineRowH       float32 = 34 // 统一单行密度，不再退化为 48px 双行块
	CommandMenuPadY              float32 = 4  // 列表顶部与底部轻盈呼吸边距

	commandMenuRowPadX        float32 = 14 // 通栏行水平内边距（左右 0 缩进、无圆角套盒）
	commandMenuRowScrollPadR  float32 = 20
	commandMenuRowGap         float32 = 9
	commandMenuIconSlot       float32 = 16
	commandMenuIconSize       float32 = 15
	commandMenuNameMaxWithSub float32 = 240
)

// CommandMenuItem 描述命令菜单中的单条候选项（支持 `/` 命令、`@` 引用与 `$` 技能统一投影）。
type CommandMenuItem struct {
	Key          string
	GroupKey     string
	Group        string
	Prefix       string // 例如 "/" 或 "$"；无前缀留空
	Name         string // 例如 "plan"、"git:commit" 或 "main.go"
	Title        string // 完整无障碍标签，例如 "/plan"
	ArgHint      string // 兼容字段；极简样式不再在行内堆叠方括号占位
	Description  string
	Source       string             // 右对齐淡雅来源标签（内置命令留空）
	Icon         *ui.SVG            // 16×16 槽位内线性/微色图标
	IconColor    func() s.Color     // 可选图标语义微色读取器（nil 或返回零色时跟随中性图标色，零重建响应主题切换）
	AvatarKey    string             // 稳定彩绘头像内容键（变更时触发列表重绘）
	RenderAvatar func(size float32) // 可选 16×16 彩绘头像槽位渲染器（非空时跳过单色 Icon 渲染并保留原彩）
}

// CommandMenuSpec 描述命令菜单浮层的定位、响应式数据源与交互回调。
// 所有可变数据源统一使用单入口读取函数，实现外层 Popover 常驻零重建；
// Active 为 nil 表示无选中，返回 0 明确选中首行。
type CommandMenuSpec struct {
	Key          string
	Open         func() bool
	Anchor       ui.Element
	Column       ui.Element
	WidthMode    WidthMode
	Width        float32
	MinWidth     float32
	MaxWidth     float32
	MaxHeight    float32
	Label        func() string // 可选无障碍标签读取器（nil 时回退 HeaderTitle，切语言原地零重建更新）
	HeaderTitle  string        // 兼容无障碍标签回退；极简模式不渲染顶栏
	Query        func() string
	EmptyText    func() string
	FooterHints  string // 兼容保留字段；极简模式不渲染底栏
	ShowGroups   bool   // 兼容保留字段；极简模式不渲染冗余分组头与横线
	Items        func() []CommandMenuItem
	Active       func() int // 活动行索引读取器（nil 表示无选中；0 为有效首行）
	ScrollState  *ui.ScrollState
	PointerGate  *PointerHoverGate // 可选持久键鼠防抢焦门控；未传时由组件挂载作用域自动创建
	HandleEscape bool
	OnClose      func()
	OnCard       func(ui.Element)
	OnHover      func(idx int)
	OnSelect     func(idx int)
}

// CommandMenuActiveScrollY 按统一 34px 单行行高计算使 active 项完整落入视口的纵向滚动偏移。
func CommandMenuActiveScrollY(items []CommandMenuItem, active int, _ bool, _ bool, _ string, viewH, curY float32) float32 {
	curY = max(float32(0), curY)
	if len(items) == 0 || active < 0 || active >= len(items) || viewH <= 0 {
		return curY
	}
	top := float32(active) * CommandMenuSingleRowH
	bot := top + CommandMenuSingleRowH
	if top < curY {
		return top
	}
	if bot > curY+viewH {
		return max(float32(0), bot-viewH)
	}
	return curY
}

// CommandMenu 渲染锚定于输入框上方的极简命令补全菜单（采用 MotionCrisp 极速动效预设，零重建响应主题与切项）。
func CommandMenu(spec CommandMenuSpec) {
	if spec.Open != nil {
		openFn := spec.Open
		spec.Open = nil
		PopoverHost(openFn, PopoverHostOptions{MotionPreset: MotionCrisp}, func() {
			renderCommandMenu(spec)
		})
		return
	}
	renderCommandMenu(spec)
}

func renderCommandMenu(spec CommandMenuSpec) {
	r := theme.Reader()
	scope := theme.CaptureScope()
	gate := spec.PointerGate
	if gate == nil {
		gate = NewPointerHoverGate()
	}
	scrollState := spec.ScrollState
	if scrollState == nil {
		scrollState = ui.NewScrollState()
	}
	widthMode, width := spec.WidthMode, spec.Width
	if widthMode == WidthAuto {
		if width > 0 {
			widthMode = WidthFixed
		} else {
			widthMode = WidthMatchAnchor
			width = CommandMenuDefaultWidth
		}
	}
	maxH := cmp.Or(spec.MaxHeight, CommandMenuMaxHeight)
	var labelFn func() string
	if spec.Label != nil || spec.HeaderTitle != "" {
		hdr := spec.HeaderTitle
		labelFn = func() string {
			if spec.Label != nil {
				if v := spec.Label(); v != "" {
					return v
				}
			}
			return hdr
		}
	}
	cardChromeAttr := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		// 极细低对比度单层柔和外边框 + 极轻微阴影，去除厚重卡片感与盒套盒层次。
		borderCol := cur.Ink.Alpha(theme.Lerp(0.065, 0.085, cur.DarkMix))
		return s.Of(
			s.BorderWidth(1),
			s.BorderColor(borderCol),
			s.Shadow(
				s.BoxShadow{Y: 2, Blur: 10, Spread: -3, Color: s.RGBA(0, 0, 0, theme.Lerp(0.045, 0.22, cur.DarkMix))},
				s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(0, 0, 0, theme.Lerp(0.025, 0.10, cur.DarkMix))},
			),
		)
	})

	Popover(PopoverSpec{
		Key:          spec.Key,
		Anchor:       spec.Anchor,
		Column:       spec.Column,
		Placement:    PlacementTop,
		Align:        AlignStart,
		Surface:      SurfacePanel,
		WidthMode:    widthMode,
		Width:        width,
		MinWidth:     spec.MinWidth,
		MaxWidth:     spec.MaxWidth,
		MaxHeight:    maxH,
		Role:         ui.RoleMenu,
		Label:        labelFn,
		MotionPreset: MotionCrisp,
		ScrollState:  scrollState,
		HandleEscape: spec.HandleEscape,
		CustomChrome: true,
		OnClose:      spec.OnClose,
		OnCard: func(card ui.Element) {
			card.Style(cardChromeAttr)
			card.OnPointerMove(func(lx, ly float32) { gate.ObserveMove(card, lx, ly) })
			if spec.OnCard != nil {
				spec.OnCard(card)
			}
		},
		Body: func(ui.Element) {
			renderCommandMenuBodyHost(r, scope, spec, gate, scrollState)
		},
	})
}

func renderCommandMenuBodyHost(r ui.Reader[theme.Palette], scope func(func()), spec CommandMenuSpec, gate *PointerHoverGate, scrollState *ui.ScrollState) {
	overflowing := ui.NewMemo(func() bool { return scrollState.MaxY() > 0.5 })
	readItems := func() []CommandMenuItem {
		if spec.Items != nil {
			return spec.Items()
		}
		return nil
	}
	readQuery := func() string {
		if spec.Query != nil {
			return spec.Query()
		}
		return ""
	}
	readEmpty := func() string {
		if spec.EmptyText != nil {
			return spec.EmptyText()
		}
		return ""
	}
	hasContent := spec.Items != nil || spec.Query != nil || spec.EmptyText != nil

	ui.Column().Key(spec.Key+"-list").Style(s.Width(s.Fill), s.Padding(CommandMenuPadY, 0)).Children(func() {
		if !hasContent {
			renderCommandMenuList(r, scope, spec, nil, "", "", gate, overflowing)
			return
		}
		contentRev := ui.NewMemo(func() uint64 {
			return commandMenuContentHash(readItems(), readQuery(), readEmpty())
		})
		ui.DynamicOn(contentRev.Get, func(uint64) {
			renderCommandMenuList(r, scope, spec, ui.Untrack(readItems), ui.Untrack(readQuery), ui.Untrack(readEmpty), gate, overflowing)
		})
	})
}

func commandMenuContentHash(items []CommandMenuItem, query, emptyText string) uint64 {
	h := fnv.New64a()
	writeStr := func(v string) {
		_, _ = h.Write([]byte(v))
		_, _ = h.Write([]byte{0})
	}
	writeStr(query)
	writeStr(emptyText)
	var buf [8]byte
	for i := range 8 {
		buf[i] = byte(len(items) >> (i * 8))
	}
	_, _ = h.Write(buf[:])
	for _, it := range items {
		writeStr(it.Key)
		writeStr(it.Prefix)
		writeStr(it.Name)
		writeStr(it.Title)
		writeStr(it.Description)
		writeStr(it.Source)
		writeStr(fmt.Sprintf("%p", it.Icon))
		writeStr(it.AvatarKey)
		if it.RenderAvatar != nil {
			_, _ = h.Write([]byte{2})
		} else {
			_, _ = h.Write([]byte{3})
		}
		if it.IconColor != nil {
			if col := ui.Untrack(it.IconColor); col.IsSet() {
				cb := [4]byte{
					byte(col.R * 255),
					byte(col.G * 255),
					byte(col.B * 255),
					byte(col.A * 255),
				}
				_, _ = h.Write(cb[:])
			} else {
				_, _ = h.Write([]byte{1})
			}
		} else {
			_, _ = h.Write([]byte{0})
		}
	}
	return h.Sum64()
}

func renderCommandMenuList(
	r ui.Reader[theme.Palette],
	scope func(func()),
	spec CommandMenuSpec,
	items []CommandMenuItem,
	query, emptyText string,
	gate *PointerHoverGate,
	overflowing *ui.Memo[bool],
) {
	if len(items) == 0 {
		scope(func() { MenuEmpty(emptyText) })
		return
	}
	activeFn := spec.Active
	currentActive := func() int {
		if activeFn != nil {
			return ui.Untrack(activeFn)
		}
		return -1
	}
	notifyHover := func(hoverIdx int) {
		if spec.OnHover == nil || hoverIdx == currentActive() {
			return
		}
		spec.OnHover(hoverIdx)
	}
	for i, item := range items {
		renderCommandMenuRow(r, spec, activeFn, i, item, query, gate, overflowing, notifyHover)
	}
}

func renderCommandMenuRow(
	r ui.Reader[theme.Palette],
	spec CommandMenuSpec,
	activeFn func() int,
	idx int,
	item CommandMenuItem,
	query string,
	gate *PointerHoverGate,
	overflowing *ui.Memo[bool],
	notifyHover func(int),
) {
	rowKey := cmp.Or(item.Key, spec.Key+"-item-"+strconv.Itoa(idx))
	label := cmp.Or(item.Title, item.Prefix+item.Name)

	extraAttrs := []s.Attr{
		s.When(overflowing, s.Padding(0, commandMenuRowScrollPadR, 0, commandMenuRowPadX)),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			// 通栏满宽轻选中条（零圆角套盒），按压态微幅加深。
			return s.Pressed(s.Background(cur.Ink.Alpha(theme.Lerp(0.075, 0.11, cur.DarkMix))))
		}),
	}
	var activeMemo *ui.Memo[bool]
	if activeFn != nil {
		rowIdx := idx
		activeMemo = ui.NewMemo(func() bool { return activeFn() == rowIdx })
		extraAttrs = append(extraAttrs, s.Background(func() s.Color {
			if activeMemo.Get() {
				cur := r.Get()
				return cur.Ink.Alpha(theme.Lerp(0.048, 0.075, cur.DarkMix))
			}
			return s.Transparent
		}))
	}

	var onHover func(bool)
	if spec.OnHover != nil {
		hoverIdx := idx
		onHover = func(in bool) {
			if in && gate.CanHoverSelect() {
				notifyHover(hoverIdx)
			}
		}
	}
	var onClick func()
	if spec.OnSelect != nil {
		selectIdx := idx
		onClick = func() { spec.OnSelect(selectIdx) }
	}

	ic := cmp.Or(item.Icon, icons.Terminal)
	iconColorAttr := commandMenuIconColorAttr(r, item.IconColor, activeMemo)
	descColorAttr := commandMenuDescColorAttr(r, activeMemo)
	sourceColor := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.85) })

	// 键盘上下切项与鼠标跟随走 ToneBare 零过渡，保证通栏高亮零延迟秒切且零悬停双亮。
	row := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        rowKey,
		Label:      func() string { return label },
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusNone,
		Height:     CommandMenuSingleRowH,
		FillWidth:  true,
		Padding:    s.Padding(0, commandMenuRowPadX),
		Role:       ui.RoleMenuItem,
		ExtraStyle: extraAttrs,
		OnHover:    onHover,
		OnClick:    onClick,
		Children: func(primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Gap(commandMenuRowGap)).Children(func() {
				ui.Box().Style(
					s.Width(commandMenuIconSlot), s.Height(commandMenuIconSlot),
					s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
				).Children(func() {
					if item.RenderAvatar != nil {
						item.RenderAvatar(commandMenuIconSlot)
						return
					}
					ui.Icon(ic).Style(s.Width(commandMenuIconSize), s.Height(commandMenuIconSize), iconColorAttr)
				})
				renderCommandMenuName(r, item, query)
				if item.Description != "" {
					renderCommandMenuDescription(r, item.Description, query, descColorAttr)
				} else {
					ui.Spacer()
				}
				if item.Source != "" {
					ui.Text(item.Source).Style(
						s.FontSize(theme.FontMicro), s.TextColor(sourceColor),
						s.SingleLine(true), s.NoShrink(true),
					)
				}
			})
		},
	})
	if spec.OnHover != nil {
		hoverIdx := idx
		row.OnPointerMove(func(lx, ly float32) {
			if gate.OnPointerMove(row, lx, ly) {
				notifyHover(hoverIdx)
			}
		})
	}
}
