// surface_test.go 验证 action.RowSurface 与 action.CardSurface 薄预设的默认圆角/宽度/防抖契约、
// 返回 ui.Element 链式绑定 .OnPointer 右键/左键事件以及 HostElement 透传不覆写宿主回调与零 Tooltip 行为。
package action

import (
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

func countSurfaceRoleButtons(tt *ui.Tester) int {
	n := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton {
			n++
		}
	}
	return n
}

func TestRowSurfaceDefaultsPointerChainAndThemeSwitch(t *testing.T) {
	palSig := ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0.5))
	selectedSig := ui.NewSignal(false)
	var rowEl, refEl ui.Element
	clicks := 0
	leftPointers := 0
	rightPointers := 0
	rootBuilds := 0

	tt := ui.NewTester(func() {
		rootBuilds++
		theme.Bind(palSig)
		ui.Column().Style(s.Width(320), s.Padding(12), s.Gap(8)).Children(func() {
			rowEl = RowSurface(primitive.ClickableBoxSpec{
				Key:        "row-surface-main",
				Label:      func() string { return "会话列表行" },
				Height:     34,
				Padding:    s.Padding(0, 10),
				PressScale: theme.PressScaleDown, // 应被 RowSurface 防抖策略清零
				Selected:   selectedSig.Get,
				Ref:        &refEl,
				OnClick:    func() { clicks++ },
				Children: func(st primitive.InteractiveState) {
					ui.Text("会话标题").Style(s.FontSize(theme.FontControl), s.TextColor(st.Fg), s.SingleLine(true))
				},
			})
			rowEl.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind != ui.PointerPress {
					return
				}
				if ev.Button == 1 {
					rightPointers++
				} else if ev.Button == 0 {
					leftPointers++
				}
			})
		})
	}, 360, 140)
	defer tt.Close()
	tt.Frame()

	if rootBuilds != 1 {
		t.Fatalf("初始根构建次数应为 1, got=%d", rootBuilds)
	}
	if !rowEl.Valid() || !refEl.Valid() || rowEl.ID() != refEl.ID() {
		t.Fatalf("RowSurface 返回值与 Ref 应指向同一有效元素: row=%v(%d) ref=%v(%d)", rowEl.Valid(), rowEl.ID(), refEl.Valid(), refEl.ID())
	}

	b := rowEl.Bounds()
	// 父容器宽 320，左右各 12px 内边距 -> FillWidth 默认撑满 296px。
	if math.Abs(float64(b.W-296)) > 1 || math.Abs(float64(b.H-34)) > 1 {
		t.Fatalf("RowSurface 默认 FillWidth 尺寸异常: bounds=%+v", b)
	}

	if err := tt.Click("会话列表行"); err != nil {
		t.Fatalf("左键点击 RowSurface 失败: %v", err)
	}
	if err := tt.RightClick("会话列表行"); err != nil {
		t.Fatalf("右键点击 RowSurface 失败: %v", err)
	}
	tt.Frame()
	if clicks != 1 || leftPointers != 1 || rightPointers != 1 {
		t.Fatalf("RowSurface 链式 OnPointer 与 OnClick 触发异常: clicks=%d left=%d right=%d", clicks, leftPointers, rightPointers)
	}

	selectedSig.Set(true)
	tt.Frame()
	if !tt.Checked("会话列表行") {
		t.Fatal("RowSurface Selected 应同步映射到无障碍 Checked 态")
	}

	palSig.Set(theme.Compute(true, theme.AccentBlue, 0.5))
	tt.Frame()
	if rootBuilds != 1 {
		t.Fatalf("深浅主题切换不应重建 RowSurface 视图树: rootBuilds=%d", rootBuilds)
	}
	assertCleanReactive(t, tt)
}

func TestCardSurfaceGridAndStackedInteractions(t *testing.T) {
	for _, dark := range []bool{false, true} {
		palSig := ui.NewSignal(theme.Compute(dark, theme.AccentBlue, 0.5))
		var leftCard, rightCard, stackedCard ui.Element
		clicks := 0
		rightClicks := 0

		tt := ui.NewTester(func() {
			theme.Bind(palSig)
			ui.Column().Style(s.Width(320), s.Padding(12), s.Gap(10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Stretch)).Children(func() {
					leftCard = CardSurface(primitive.ClickableBoxSpec{
						Key:        "card-left",
						Label:      func() string { return "左侧卡片" },
						Padding:    s.Padding(10),
						PressScale: theme.PressScaleDown,
						ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
						OnClick:    func() { clicks++ },
						Children: func(st primitive.InteractiveState) {
							ui.Text("左卡").Style(s.FontSize(theme.FontControl), s.TextColor(st.Fg))
						},
					})
					leftCard.OnPointer(func(ev ui.PointerEvent) {
						if ev.Kind == ui.PointerPress && ev.Button == 1 {
							rightClicks++
						}
					})
					rightCard = CardSurface(primitive.ClickableBoxSpec{
						Key:        "card-right",
						Label:      func() string { return "右侧卡片" },
						Tone:       primitive.ToneSoft,
						Padding:    s.Padding(10),
						ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
						OnClick:    func() { clicks++ },
						Children: func(st primitive.InteractiveState) {
							ui.Text("右卡").Style(s.FontSize(theme.FontControl), s.TextColor(st.Fg))
						},
					})
				})
				stackedCard = CardSurface(primitive.ClickableBoxSpec{
					Key:       "card-stacked",
					Label:     func() string { return "整行卡片" },
					FillWidth: true,
					Padding:   s.Padding(10),
					OnClick:   func() { clicks++ },
					Children: func(st primitive.InteractiveState) {
						ui.Text("整行").Style(s.FontSize(theme.FontControl), s.TextColor(st.Fg))
					},
				})
			})
		}, 360, 220)
		tt.SetDark(dark)
		tt.Frame()

		lb := leftCard.Bounds()
		rb := rightCard.Bounds()
		sb := stackedCard.Bounds()
		// 296px 内容宽按 8px 间距平分两张卡片 -> 每张约 144px，验证 CardSurface 不强行注入 FillWidth 干扰 s.Grow(1)。
		if math.Abs(float64(lb.W-144)) > 2 || math.Abs(float64(rb.W-144)) > 2 {
			t.Fatalf("dark=%v 横向网格 CardSurface 宽度异常: left=%+v right=%+v", dark, lb, rb)
		}
		if math.Abs(float64(sb.W-296)) > 2 {
			t.Fatalf("dark=%v FillWidth CardSurface 宽度异常: stacked=%+v", dark, sb)
		}

		if err := tt.Click("左侧卡片"); err != nil {
			t.Fatalf("dark=%v 点击左侧卡片失败: %v", dark, err)
		}
		if err := tt.RightClick("左侧卡片"); err != nil {
			t.Fatalf("dark=%v 右键左侧卡片失败: %v", dark, err)
		}
		if err := tt.Click("右侧卡片"); err != nil {
			t.Fatalf("dark=%v 点击右侧卡片失败: %v", dark, err)
		}
		if err := tt.Click("整行卡片"); err != nil {
			t.Fatalf("dark=%v 点击整行卡片失败: %v", dark, err)
		}
		tt.Frame()
		if clicks != 3 || rightClicks != 1 {
			t.Fatalf("dark=%v CardSurface 点击计数异常: clicks=%d rightClicks=%d", dark, clicks, rightClicks)
		}
		assertCleanReactive(t, tt)
		tt.Close()
	}
}

func TestSurfaceHostElementPassthroughNoTooltipAndPreservesHostClick(t *testing.T) {
	palSig := ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0.5))
	var rowHost, rowRet ui.Element
	var cardHost, cardRet ui.Element
	rowHostClicks := 0
	cardHostClicks := 0

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(280), s.Padding(12), s.Gap(8)).Children(func() {
			rowRet = RowSurface(primitive.ClickableBoxSpec{
				Key:    "host-row",
				Height: 30,
				HostElement: func() ui.Element {
					rowHost = ui.ButtonBase().Label("宿主行动作").OnClick(func() { rowHostClicks++ })
					return rowHost
				},
			})
			cardRet = CardSurface(primitive.ClickableBoxSpec{
				Key:       "host-card",
				FillWidth: true,
				Height:    36,
				HostElement: func() ui.Element {
					cardHost = ui.ButtonBase().Label("宿主卡片动作").OnClick(func() { cardHostClicks++ })
					return cardHost
				},
			})
		})
	}, 320, 140)
	defer tt.Close()
	tt.Frame()

	if !rowHost.Valid() || rowRet.ID() != rowHost.ID() {
		t.Fatalf("RowSurface 应原样复用 HostElement 节点: host=%d ret=%d", rowHost.ID(), rowRet.ID())
	}
	if !cardHost.Valid() || cardRet.ID() != cardHost.ID() {
		t.Fatalf("CardSurface 应原样复用 HostElement 节点: host=%d ret=%d", cardHost.ID(), cardRet.ID())
	}
	if got := countSurfaceRoleButtons(tt); got != 2 {
		t.Fatalf("复用两个 HostElement 后按钮总数应为 2（零额外 ButtonBase）, got=%d", got)
	}

	// 悬停超过 Tooltip 触发阈值：确认零 Tooltip 注入（满足 Toast 等 coreOverlay 红线）。
	rb := rowRet.Bounds()
	tt.MoveTo(ui.Point{X: rb.X + rb.W/2, Y: rb.Y + rb.H/2})
	tt.Advance(800 * time.Millisecond)
	tt.Frame()
	if info, ok := tt.AccessNamed("宿主行动作"); !ok || info.Description != "" {
		t.Fatalf("HostElement RowSurface 不应自动挂 Tooltip: ok=%v info=%+v", ok, info)
	}

	if err := tt.Click("宿主行动作"); err != nil {
		t.Fatalf("点击宿主行失败: %v", err)
	}
	if err := tt.Click("宿主卡片动作"); err != nil {
		t.Fatalf("点击宿主卡片失败: %v", err)
	}
	tt.Frame()
	if rowHostClicks != 1 || cardHostClicks != 1 {
		t.Fatalf("透传 HostElement 不应覆写宿主 OnClick: row=%d card=%d", rowHostClicks, cardHostClicks)
	}
	assertCleanReactive(t, tt)
}
