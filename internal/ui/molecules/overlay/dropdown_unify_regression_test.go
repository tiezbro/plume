// dropdown_unify_regression_test.go 逐帧像素回归测试 #010：
// 验证受控 Popover 关闭中途完整保留菜单文字/图标绝不出现惨白空壳、退场期 IgnoreInput 零拦截且不吞 Escape、
// 半途折返、MotionCrisp/Instant/ReduceMotion、Popover 固定右勾槽对齐、WidthMatchAnchor、ClosePolicy 与 MenuItemShell。
package overlay

import (
	"bytes"
	"image"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func countContrastPixels(img *image.RGBA, r ui.Rect, bg s.Color, minDelta int) int {
	b := img.Bounds()
	x0, y0 := max(b.Min.X, int(r.X)), max(b.Min.Y, int(r.Y))
	x1, y1 := min(b.Max.X, int(r.X+r.W)), min(b.Max.Y, int(r.Y+r.H))
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px := img.RGBAAt(x, y)
			d := abs(int(px.R)-int(bg.R)) + abs(int(px.G)-int(bg.G)) + abs(int(px.B)-int(bg.B))
			if d >= minDelta {
				n++
			}
		}
	}
	return n
}

func TestPopoverControlledExitRetainsFullContentNoWhiteShell(t *testing.T) {
	for _, dark := range []bool{false, true} {
		modeName := "light"
		if dark {
			modeName = "dark"
		}
		t.Run(modeName, func(t *testing.T) {
			p := theme.Compute(dark, s.Hex("#339cff"), 0.5)
			var anchor ui.Element
			open := ui.NewSignal(false)
			bgClicks, escFallthrough, closeCalls := 0, 0, 0

			tt := ui.NewTester(func() {
				c := ui.Current()
				c.Root().Style(s.Background(p.Shell))
				ui.Shortcut(0, ui.KeyEscape, func() { escFallthrough++ })
				ui.Column().Key("root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Gap(12)).Children(func() {
					ui.ButtonBase().Key("anchor-btn").Style(s.Width(180), s.Height(30), s.Background(p.Card)).Label("展开下拉").Ref(&anchor)
					// 放置于 Popover 下拉展开区域正下方的底层按钮，用于核验退场期 IgnoreInput(true) 穿透点击。
					ui.ButtonBase().Key("under-btn").Style(s.Width(180), s.Height(36), s.Background(p.Shell)).Label("底层按钮").OnClick(func() {
						bgClicks++
					})
				})
				theme.With(p, func() {
					Popover(PopoverSpec{
						Key:       "exit-content-pop",
						Open:      open.Get,
						Anchor:    anchor,
						Placement: PlacementBottom,
						Align:     AlignStart,
						Width:     220,
						Surface:   SurfaceMenu,
						Label:     func() string { return "菜单" },
						OnClose: func() {
							closeCalls++
							open.Set(false)
						},
						Body: func(_ ui.Element) {
							ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
								MenuItem(MenuItemSpec{
									Key:              "it-1",
									Title:            "深度代码审查报告",
									Icon:             icons.Sparkles,
									Selected:         func() bool { return true },
									ReserveCheckSlot: true,
								})
								MenuItem(MenuItemSpec{Key: "it-2", Title: "性能火焰图诊断", Icon: icons.Terminal, ReserveCheckSlot: true})
							})
						},
					})
				})
			}, 480, 360)
			tt.SetDark(dark)
			tt.Frame()
			basePix := bytes.Clone(tt.Image().Pix)

			// 1. 打开并推进 200ms 落定，记录第一行菜单文字区域与文字高对比像素数。
			open.Set(true)
			tt.Frame()
			tt.Advance(200 * time.Millisecond)
			tt.Frame()

			row1Rect, ok := tt.Find("深度代码审查报告")
			if !ok {
				t.Fatalf("mode=%s 打开后应找到第一行菜单项文字，texts=%q", modeName, tt.Texts())
			}
			settledInk := countContrastPixels(tt.Image(), row1Rect, p.Float, 40)
			if settledInk < 25 {
				t.Fatalf("mode=%s 落定帧第一行文字区域应包含清晰墨色像素（>=25），got=%d", modeName, settledInk)
			}

			// 2. 触发关闭：推进 40ms（处于 110ms 退场中途），验证绝非惨白空壳！
			open.Set(false)
			tt.Advance(40 * time.Millisecond)
			mid40Img := tt.Image()
			if bytes.Equal(basePix, mid40Img.Pix) {
				t.Fatalf("mode=%s 退场 40ms 时应处于平滑淡出途中，不应 0 帧硬消", modeName)
			}
			// 卡片背景在退场中途仍与底图混合，检查文字区域相对卡片中心底色仍存在清晰字形像素。
			midCardBg := mid40Img.RGBAAt(int(row1Rect.X+row1Rect.W)+4, int(row1Rect.Y+row1Rect.H/2))
			mid40Ink := countContrastPixels(mid40Img, row1Rect, s.RGBA(midCardBg.R, midCardBg.G, midCardBg.B, 1), 18)
			if mid40Ink < 15 {
				t.Fatalf("mode=%s 退场 40ms 菜单内部文字竟被提前删光（惨白空壳回归！），mid40Ink=%d settledInk=%d", modeName, mid40Ink, settledInk)
			}

			// 3. 退场期 AccessHidden + IgnoreInput：此时菜单从无障碍树隐藏、底层按钮可被直接穿透点击，且 Escape 不被退场菜单吞噬！
			if _, stillInAccess := tt.AccessByRole(ui.RoleMenuItem, "深度代码审查报告"); stillInAccess {
				t.Fatalf("mode=%s 退场期菜单应已 AccessHidden(true) 从无障碍树隐藏", modeName)
			}
			underRect, ok := tt.Find("底层按钮")
			if !ok {
				t.Fatalf("mode=%s 找不到底层按钮", modeName)
			}
			tt.ClickAt(underRect.Center())
			if bgClicks != 1 {
				t.Fatalf("mode=%s 退场期 IgnoreInput(true) 应允许直接穿透点击底层按钮，got bgClicks=%d", modeName, bgClicks)
			}
			tt.Key(0, ui.KeyEscape)
			if escFallthrough != 1 || closeCalls != 0 {
				t.Fatalf("mode=%s 退场期不应拦截 Escape（escFallthrough=%d closeCalls=%d）", modeName, escFallthrough, closeCalls)
			}

			// 4. 推进至超过 110ms 退场完成：必须彻底卸载并 100% 还原底图。
			tt.Advance(110 * time.Millisecond)
			tt.Frame()
			if !bytes.Equal(basePix, tt.Image().Pix) {
				t.Fatalf("mode=%s 退场 110ms 结束后应彻底卸载并 100%% 还原底图", modeName)
			}

			// 5. 半途折返测试：打开落定 -> 关闭 45ms -> 重新打开 -> 200ms 落定后菜单完好可见。
			open.Set(true)
			tt.Advance(200 * time.Millisecond)
			open.Set(false)
			tt.Advance(45 * time.Millisecond)
			open.Set(true)
			tt.Advance(200 * time.Millisecond)
			tt.Frame()
			if _, ok := tt.Find("深度代码审查报告"); !ok {
				t.Fatalf("mode=%s 退场半途折返重新打开后应完整恢复菜单内容", modeName)
			}
			open.Set(false)
			tt.Advance(140 * time.Millisecond)
			tt.Frame()
			if !bytes.Equal(basePix, tt.Image().Pix) {
				t.Fatalf("mode=%s 折返后再次关闭应干净卸载", modeName)
			}
			assertNoReactiveIssues(t, tt)
		})
	}
}

func TestPopoverMotionPresetsCrispInstantAndReduced(t *testing.T) {
	p := theme.Compute(false, s.Hex("#339cff"), 0.5)
	var anchor ui.Element

	t.Run("crisp_75ms", func(t *testing.T) {
		open := ui.NewSignal(false)
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.Root().Style(s.Background(p.Shell))
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20)).Children(func() {
				ui.ButtonBase().Key("crisp-a").Style(s.Width(140), s.Height(28)).Label("触发").Ref(&anchor)
			})
			theme.With(p, func() {
				Popover(PopoverSpec{
					Key: "crisp-pop", Open: open.Get, Anchor: anchor,
					Placement: PlacementBottom, Width: 180, MotionPreset: MotionCrisp,
					Body: func(_ ui.Element) { MenuItem(MenuItemSpec{Key: "c1", Title: "/commit"}) },
				})
			})
		}, 400, 260)
		tt.Frame()
		basePix := bytes.Clone(tt.Image().Pix)

		open.Set(true)
		tt.Advance(160 * time.Millisecond)
		tt.Frame()
		if _, ok := tt.Find("/commit"); !ok {
			t.Fatalf("Crisp 菜单打开后应显示 /commit")
		}
		open.Set(false)
		tt.Advance(30 * time.Millisecond)
		if bytes.Equal(basePix, tt.Image().Pix) {
			t.Fatal("MotionCrisp 退场 30ms 时应处于 75ms 退场途中")
		}
		tt.Advance(70 * time.Millisecond)
		tt.Frame()
		if !bytes.Equal(basePix, tt.Image().Pix) {
			t.Fatal("MotionCrisp 退场超过 75ms 后应彻底卸载还原底图")
		}
		assertNoReactiveIssues(t, tt)
	})

	t.Run("instant_and_reduced", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			preset  MotionPreset
			reduced bool
		}{
			{"motion_instant", MotionInstant, false},
			{"reduced_motion", MotionStandard, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				pal := p
				pal.Reduced = tc.reduced
				open := ui.NewSignal(false)
				tt := ui.NewTester(func() {
					c := ui.Current()
					c.Root().Style(s.Background(pal.Shell))
					ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20)).Children(func() {
						ui.ButtonBase().Key("inst-a").Style(s.Width(140), s.Height(28)).Label("触发").Ref(&anchor)
					})
					theme.With(pal, func() {
						Popover(PopoverSpec{
							Key: "inst-pop", Open: open.Get, Anchor: anchor,
							Placement: PlacementBottom, Width: 180, MotionPreset: tc.preset,
							Body: func(_ ui.Element) { MenuItem(MenuItemSpec{Key: "i1", Title: "瞬切项"}) },
						})
					})
				}, 400, 260)
				tt.Frame()
				basePix := bytes.Clone(tt.Image().Pix)

				open.Set(true)
				tt.Frame()
				if _, ok := tt.Find("瞬切项"); !ok {
					t.Fatalf("%s 打开首帧即应可见", tc.name)
				}
				open.Set(false)
				tt.Frame()
				if !bytes.Equal(basePix, tt.Image().Pix) {
					t.Fatalf("%s 关闭当帧应立刻还原底图", tc.name)
				}
				assertNoReactiveIssues(t, tt)
			})
		}
	})
}

func TestPopoverReserveCheckSlotWidthMatchAnchorAndClosePolicy(t *testing.T) {
	p := theme.Compute(false, s.Hex("#339cff"), 0.5)
	p.Reduced = true
	var anchor ui.Element
	open := ui.NewSignal(false)
	keepOpen := ui.NewSignal(false)
	picked := ""
	keepPicked := 0

	tt := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Gap(12)).Children(func() {
			ui.ButtonBase().Key("dd-anchor").Style(s.Width(240), s.Height(32), s.Background(p.Card)).Label("选择器").Ref(&anchor)
		})
		theme.With(p, func() {
			Popover(PopoverSpec{
				Key:         "std-popover-menu",
				Open:        open.Get,
				Anchor:      anchor,
				Placement:   PlacementBottom,
				Align:       AlignStart,
				WidthMode:   WidthMatchAnchor,
				Surface:     SurfaceMenu,
				ClosePolicy: CloseOnSelect,
				Label:       func() string { return "统一菜单" },
				OnClose:     func() { open.Set(false) },
				Header:      func() { ui.Text("头部插槽").Style(s.Padding(6, 10), s.FontSize(11), s.TextColor(p.InkFaint)) },
				Footer:      func() { ui.Text("底栏插槽").Style(s.Padding(6, 10), s.FontSize(11), s.TextColor(p.InkFaint)) },
				Body: func(_ ui.Element) {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						MenuItem(MenuItemSpec{
							Key: "opt-a", Title: "任务甲", TrailingText: "21s",
							Selected: func() bool { return true }, ReserveCheckSlot: true,
							OnClick: func() {
								open.Set(false)
								picked = "A"
							},
						})
						MenuItem(MenuItemSpec{
							Key: "opt-disabled", Title: "禁用项", Disabled: true, ReserveCheckSlot: true,
							OnClick: func() { picked = "DISABLED" },
						})
						MenuItem(MenuItemSpec{
							Key: "opt-b", Title: "任务乙", TrailingText: "14s", ReserveCheckSlot: true,
							OnClick: func() {
								open.Set(false)
								picked = "B"
							},
						})
					})
				},
			})
			Popover(PopoverSpec{
				Key:         "keep-popover-menu",
				Open:        keepOpen.Get,
				Anchor:      anchor,
				Placement:   PlacementBottom,
				Width:       200,
				Surface:     SurfaceMenu,
				ClosePolicy: KeepOpen,
				Label:       func() string { return "多选保持打开" },
				OnClose:     func() { keepOpen.Set(false) },
				Body: func(_ ui.Element) {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						MenuItemShell(MenuItemShellSpec{
							Key:              "k-1-shell",
							Label:            func() string { return "多选项一" },
							Selected:         func() bool { return true },
							ReserveCheckSlot: true,
							OnClick:          func() { keepPicked++ },
						}, func() {
							ui.Text("多选项一").Style(s.FontSize(13), s.TextColor(p.Ink))
						})
					})
				},
			})
		})
	}, 520, 420)
	tt.Frame()

	// 1. 打开 Popover 菜单：校验 WidthMatchAnchor 对齐触发器宽 240px、插槽渲染与右勾占位槽消除元数据错位。
	open.Set(true)
	tt.Frame()
	tt.Frame()

	menuInfo, ok := tt.AccessByRole(ui.RoleMenu, "统一菜单")
	if !ok {
		t.Fatalf("未找到统一菜单，texts=%q", tt.Texts())
	}
	if diff := menuInfo.Bounds.W - 240; diff < -1 || diff > 1 {
		t.Fatalf("WidthMatchAnchor 应精确对齐 240px 锚点宽，got=%.1f", menuInfo.Bounds.W)
	}
	if !tt.HasText("头部插槽") || !tt.HasText("底栏插槽") {
		t.Fatalf("Header/Footer 插槽应完整渲染，texts=%q", tt.Texts())
	}

	t1, ok1 := tt.Find("21s")
	t2, ok2 := tt.Find("14s")
	if !ok1 || !ok2 {
		t.Fatalf("找不到右侧元数据 21s/14s：ok1=%v ok2=%v", ok1, ok2)
	}
	right1, right2 := t1.X+t1.W, t2.X+t2.W
	if d := right1 - right2; d < -1.5 || d > 1.5 {
		t.Fatalf("ReserveCheckSlot 应保证选中行与未选中行右侧元数据右缘严格对齐：selectedRight=%.1f unselectedRight=%.1f", right1, right2)
	}

	// 2. 点击「任务乙」触发回调并遵循 CloseOnSelect 自动关闭。
	if err := tt.Click("任务乙"); err != nil {
		t.Fatalf("点击任务乙失败：%v", err)
	}
	tt.Frame()
	if picked != "B" || open.Peek() {
		t.Fatalf("点击任务乙应选中 B 并自动关闭：picked=%q open=%v", picked, open.Peek())
	}

	// 3. 验证 KeepOpen + MenuItemShell：点击后触发回调且菜单保持打开。
	keepOpen.Set(true)
	tt.Frame()
	if err := tt.Click("多选项一"); err != nil {
		t.Fatalf("点击 MenuItemShell 失败：%v", err)
	}
	tt.Frame()
	if keepPicked != 1 || !keepOpen.Peek() {
		t.Fatalf("ClosePolicy=KeepOpen 点击条目后应保持打开：keepPicked=%d keepOpen=%v", keepPicked, keepOpen.Peek())
	}
	assertNoReactiveIssues(t, tt)
}
