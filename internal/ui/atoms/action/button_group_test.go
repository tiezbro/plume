// button_group_test.go 验证 Arc UI 风格 ButtonGroup 的连体胶囊、底层滑行高亮、
// 发丝分隔线自动隐显、原地微升交叉换字零宽度抖动、减弱动效瞬切与稳态 0fps 停钟。
package action

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func TestButtonGroupHoverGlideCrossfadeLabelAndZeroJitter(t *testing.T) {
	labelSig := ui.NewSignal("新建插件")
	menuOpenSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(false)
	primaryClicks, menuClicks := 0, 0

	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: false, Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reducedSig.Get()}
		})
		theme.Bind(res)
		ui.Box().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Padding(16),
			s.Background(theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			ButtonGroup(ButtonGroupSpec{
				Key:  "test-btn-group",
				Pill: true,
				Segments: []ButtonGroupSegment{
					{
						ID:       "primary",
						Key:      "test-bg-primary",
						Label:    labelSig.Get,
						Icon:     func() *ui.SVG { return icons.Plus },
						MinWidth: 124,
						OnClick:  func() { primaryClicks++ },
					},
				},
				Menu: &ButtonGroupMenuTrigger{
					Key:      "test-bg-menu",
					Label:    func() string { return "更多操作" },
					Open:     menuOpenSig.Get,
					OnToggle: func() { menuClicks++; menuOpenSig.Set(!menuOpenSig.Peek()) },
				},
			})
		})
	}, 420, 96)
	defer tester.Close()

	tester.Frame()
	rPrimaryBefore, ok1 := tester.Find("新建插件")
	rMenuBefore, ok2 := tester.Find("更多操作")
	if !ok1 || !ok2 {
		t.Fatalf("ButtonGroup 分段未全部渲染: ok=(%v,%v)", ok1, ok2)
	}

	// 1. 鼠标从主动作段划到菜单段再离开：验证底层滑行高亮收敛后严格 0fps 停钟。
	tester.MoveTo(ui.Point{X: rPrimaryBefore.X + rPrimaryBefore.W/2, Y: rPrimaryBefore.Y + rPrimaryBefore.H/2})
	for range 12 {
		tester.Advance(16 * time.Millisecond)
	}
	tester.MoveTo(ui.Point{X: rMenuBefore.X + rMenuBefore.W/2, Y: rMenuBefore.Y + rMenuBefore.H/2})
	for range 18 {
		tester.Advance(16 * time.Millisecond)
	}
	tester.MoveTo(ui.Point{X: 2, Y: 2})
	for range 16 {
		tester.Advance(16 * time.Millisecond)
	}
	if tester.Animating() {
		t.Fatal("鼠标移出 ButtonGroup 收敛后应严格 0fps 停钟")
	}

	// 2. 切换文案触发原地交叉微升换字（新建插件 -> 添加连接器）：验证外框与菜单段位置 0 抖动，250ms 内停钟。
	labelSig.Set("添加连接器")
	tester.Advance(16 * time.Millisecond)
	if !tester.HasText("新建插件") || !tester.HasText("添加连接器") {
		t.Fatalf("换字过渡中段应同时存在旧字离场与新字入场，texts=%v", tester.Texts())
	}
	for range 18 {
		tester.Advance(16 * time.Millisecond)
	}
	if tester.HasText("新建插件") || !tester.HasText("添加连接器") {
		t.Fatalf("换字收敛后应卸载旧文案并保留新文案，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("原地换字收敛后应严格 0fps 停钟")
	}
	rMenuAfter, _ := tester.Find("更多操作")
	if rMenuAfter.X != rMenuBefore.X || rMenuAfter.Y != rMenuBefore.Y || rMenuAfter.W != rMenuBefore.W {
		t.Fatalf("固定预留宽度下换字不得引起菜单段位置抖动: before=%+v after=%+v", rMenuBefore, rMenuAfter)
	}

	// 3. 点击回调验证 + ReduceMotion 下零帧瞬切换字。
	if err := tester.Click("添加连接器"); err != nil {
		t.Fatalf("点击主分段失败: %v", err)
	}
	if err := tester.Click("更多操作"); err != nil {
		t.Fatalf("点击菜单段失败: %v", err)
	}
	if primaryClicks != 1 || menuClicks != 1 || !menuOpenSig.Peek() {
		t.Fatalf("回调状态不符: primary=%d menu=%d open=%v", primaryClicks, menuClicks, menuOpenSig.Peek())
	}
	for range 16 {
		tester.Advance(16 * time.Millisecond)
	}

	reducedSig.Set(true)
	tester.Frame()
	labelSig.Set("添加技能")
	tester.Frame()
	if tester.HasText("添加连接器") || !tester.HasText("添加技能") {
		t.Fatalf("ReduceMotion 下换字应瞬切，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("ReduceMotion 下不应产生持续帧循环")
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects=%v", se)
	}
}

func TestButtonGroupHoverHighlightAndDarkDividerPixelContrast(t *testing.T) {
	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: true}
		})
		theme.Bind(res)
		ui.Box().Style(s.Padding(16), s.Background(theme.ColorOf(theme.Reader(), func(p theme.Palette) s.Color { return p.Shell }))).Children(func() {
			ButtonGroup(ButtonGroupSpec{
				Key:     "contrast-bg",
				Variant: ButtonGroupOutline,
				Pill:    true,
				Height:  theme.HeightLG,
				Segments: []ButtonGroupSegment{
					{ID: "p", Label: func() string { return "新建插件" }, MinWidth: 128, OnClick: func() {}},
				},
				Menu: &ButtonGroupMenuTrigger{
					Label:    func() string { return "更多操作" },
					Open:     func() bool { return false },
					OnToggle: func() {},
				},
			})
		})
	}, 320, 100)
	defer tester.Close()
	tester.Frame()

	rPrim, okP := tester.Find("新建插件")
	rMore, okM := tester.Find("更多操作")
	if !okP || !okM {
		t.Fatalf("未找到连体按钮组分段: prim=%v more=%v", okP, okM)
	}
	sampleLuma := func(x, y int) int {
		r, g, b, _ := tester.Image().At(x, y).RGBA()
		return (int(r>>8) + int(g>>8) + int(b>>8)) / 3
	}
	// 取主段内左上无文字处的纯底色采样点，避免命中文字抗锯齿。
	bgX := int(rPrim.X) + 8
	bgY := int(rPrim.Y) + 6

	// 1. 浅色模式：悬停主段后底色应从近纯白明显下沉为柔和浅灰（>=8 灰阶差，防双重 Alpha 衰减隐形）。
	lightIdle := sampleLuma(bgX, bgY)
	tester.MoveTo(ui.Point{X: rPrim.X + rPrim.W/2, Y: rPrim.Y + rPrim.H/2})
	tester.Frame()
	lightHover := sampleLuma(bgX, bgY)
	if lightIdle-lightHover < 8 {
		t.Fatalf("浅色模式 ButtonGroup 悬停高亮对比不足（可能存在双重 Alpha 衰减）: idle=%d hover=%d diff=%d", lightIdle, lightHover, lightIdle-lightHover)
	}

	// 2. 深色模式：先移开测发丝线（主段与菜单段交界处），再悬停主段测提亮对比。
	tester.MoveTo(ui.Point{X: 2, Y: 2})
	darkSig.Set(true)
	tester.Frame()
	tester.Frame()
	darkIdle := sampleLuma(bgX, bgY)
	divX := int(rMore.X)
	maxDivDelta := 0
	for dx := -1; dx <= 1; dx++ {
		if d := sampleLuma(divX+dx, int(rMore.Y+rMore.H/2)) - darkIdle; d > maxDivDelta {
			maxDivDelta = d
		}
	}
	if maxDivDelta < 15 {
		t.Fatalf("深色模式 ButtonGroup 中间发丝线对比不足（可能存在双重 Alpha 衰减）: darkIdle=%d maxDivDelta=%d", darkIdle, maxDivDelta)
	}
	tester.MoveTo(ui.Point{X: rPrim.X + rPrim.W/2, Y: rPrim.Y + rPrim.H/2})
	tester.Frame()
	darkHover := sampleLuma(bgX, bgY)
	if darkHover-darkIdle < 14 {
		t.Fatalf("深色模式 ButtonGroup 悬停高亮对比不足: idle=%d hover=%d diff=%d", darkIdle, darkHover, darkHover-darkIdle)
	}
}
