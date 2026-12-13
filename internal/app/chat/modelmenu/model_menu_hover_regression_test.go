// model_menu_hover_regression_test.go 回归测试聊天输入框模型选择菜单（搜索态 >=8 模型）的鼠标悬停高亮跟随与键盘防抢焦。
package modelmenu

import (
	"fmt"
	"image"
	"image/color"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/ui/tokens/theme"
)

func sampleRowTopStripeColor(img *image.RGBA, r ui.Rect) color.RGBA {
	y := int(r.Y) + 3
	if y < img.Bounds().Min.Y {
		y = img.Bounds().Min.Y
	}
	if y >= img.Bounds().Max.Y {
		y = img.Bounds().Max.Y - 1
	}
	x0 := max(img.Bounds().Min.X, int(r.X)+14)
	x1 := min(img.Bounds().Max.X-1, int(r.X+r.W)-14)
	counts := map[color.RGBA]int{}
	var best color.RGBA
	bestN := 0
	for x := x0; x <= x1; x++ {
		c := img.RGBAAt(x, y)
		counts[c]++
		if counts[c] > bestN {
			bestN = counts[c]
			best = c
		}
	}
	return best
}

func colorDiffRGBA(a, b color.RGBA) int {
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	return abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
}

func assertModelMenuReactiveClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
}

func TestModelMenuSearchableHoverFollowAndKeyboardLock(t *testing.T) {
	models := make([]state.ComposerModel, 0, 10)
	for i := range 10 {
		prov := "OpenAI"
		provID := "openai"
		if i >= 5 {
			prov = "Anthropic"
			provID = "anthropic"
		}
		models = append(models, state.ComposerModel{
			Id:            fmt.Sprintf("%s/model-%02d", provID, i),
			ProviderID:    provID,
			Provider:      prov,
			ModelID:       fmt.Sprintf("model-%02d", i),
			Name:          fmt.Sprintf("model-%02d", i),
			Window:        "256K",
			ContextTokens: 256_000,
		})
	}
	a := &state.App{
		Models:    models,
		CurrentID: "s-hover-menu",
		ModelIdx:  9, // 当前选中模型放在末尾，确保前 3 行均为未选中普通行以便精确核验悬停背景色。
	}
	a.Prefs.ReduceMotion = "on"
	a.EnsurePanes()
	a.Composer.Panes.Primary.SessionID = "s-hover-menu"
	ps := a.PaneScopeFor(a.Composer.Panes.Primary)

	p := theme.Compute(false, s.Hex("#339cff"), 0.5)
	p.Reduced = true

	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(p, "")
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(24), s.Justify(s.End)).Children(func() {
			BuildModelTriggerFor(a, nil, false, a.Composer.Panes.Primary)
		})
		BuildModelMenu(a, nil)
	}, 640, 560)

	tt.Frame()
	if err := tt.Click("model-09"); err != nil {
		t.Fatalf("点击模型触发器失败：%v", err)
	}
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !ps.ModelMenu.Open {
		t.Fatal("模型菜单应已打开")
	}

	rowRect := func(name string) ui.Rect {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleMenuItem, name)
		if !ok {
			t.Fatalf("找不到模型菜单行 %q，texts=%q", name, tt.Texts())
		}
		return info.Bounds
	}
	r0 := rowRect("model-00")
	r1 := rowRect("model-01")
	r2 := rowRect("model-02")

	// 初始状态：第 0 行激活高亮，第 1/2 行无高亮背景。
	img0 := tt.Image()
	bgActiveRef := sampleRowTopStripeColor(img0, r0)
	bgIdleRef := sampleRowTopStripeColor(img0, r1)
	if colorDiffRGBA(bgActiveRef, bgIdleRef) < 8 {
		t.Fatalf("初始第 0 行高亮色(%v)应明显区别于非高亮第 1 行(%v)", bgActiveRef, bgIdleRef)
	}

	// 1. 指针依次滑过第 1、2、0 行：active 与真实行背景色 100% 实时跟手切换。
	for _, tc := range []struct {
		wantIdx int
		rect    ui.Rect
		other   ui.Rect
	}{
		{1, r1, r0},
		{2, r2, r1},
		{0, r0, r2},
	} {
		tt.MoveTo(tc.rect.Center())
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
		if ps.ModelMenu.Active != tc.wantIdx {
			t.Fatalf("鼠标移至第 %d 行后 ModelMenuActive 应为 %d，got=%d", tc.wantIdx, tc.wantIdx, ps.ModelMenu.Active)
		}
		img := tt.Image()
		gotCur := sampleRowTopStripeColor(img, tc.rect)
		gotOther := sampleRowTopStripeColor(img, tc.other)
		if colorDiffRGBA(gotCur, bgActiveRef) > 4 {
			t.Fatalf("第 %d 行悬停后背景色应匹配高亮态 %v，got=%v", tc.wantIdx, bgActiveRef, gotCur)
		}
		if colorDiffRGBA(gotOther, bgIdleRef) > 4 {
			t.Fatalf("离开原行后背景色应恢复透明底色 %v，got=%v", bgIdleRef, gotOther)
		}
	}

	// 2. 鼠标停在第 1 行后按键盘 ↓ 切到第 2 行：静止鼠标（含重绘、1px 微抖与修饰键变化）不得抢回焦点。
	pt1 := r1.Center()
	tt.MoveTo(pt1)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if ps.ModelMenu.Active != 1 {
		t.Fatalf("移至第 1 行后 active 应为 1，got=%d", ps.ModelMenu.Active)
	}
	tt.Key(0, ui.KeyDown)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if ps.ModelMenu.Active != 2 {
		t.Fatalf("按 ↓ 后 active 应为 2，got=%d", ps.ModelMenu.Active)
	}
	// 重绘、按修饰键、原地滚屏引发 rehover 以及 1px 微抖动均不得抢焦。
	ps.ModelMenu.Scroll.ScrollTo(0, 28)
	tt.Frame()
	ps.ModelMenu.Scroll.ScrollTo(0, 0)
	tt.Frame()
	tt.HoldModifiers(ui.Shift)
	tt.HoldModifiers(0)
	tt.MoveTo(ui.Point{X: pt1.X + 1, Y: pt1.Y})
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if ps.ModelMenu.Active != 2 {
		t.Fatalf("键盘锁定时静止/微抖鼠标不应抢焦，active 应保持 2，got=%d", ps.ModelMenu.Active)
	}
	imgLocked := tt.Image()
	if colorDiffRGBA(sampleRowTopStripeColor(imgLocked, r2), bgActiveRef) > 4 {
		t.Fatalf("键盘锁定期间第 2 行应保持高亮背景 %v，got=%v", bgActiveRef, sampleRowTopStripeColor(imgLocked, r2))
	}
	if colorDiffRGBA(sampleRowTopStripeColor(imgLocked, r1), bgIdleRef) > 4 {
		t.Fatalf("键盘锁定期间静止鼠标所在第 1 行不应双亮，应为 %v，got=%v", bgIdleRef, sampleRowTopStripeColor(imgLocked, r1))
	}

	// 3. 鼠标真实移动 >= 2px（仍在第 1 行内或移至第 0 行）：立刻解锁并切回鼠标跟随。
	tt.MoveTo(ui.Point{X: pt1.X + 4, Y: pt1.Y})
	tt.Frame()
	if ps.ModelMenu.Active != 1 {
		t.Fatalf("鼠标真实移动 >= 2px 后应立即切回第 1 行，got=%d", ps.ModelMenu.Active)
	}
	tt.MoveTo(r0.Center())
	tt.Frame()
	if ps.ModelMenu.Active != 0 {
		t.Fatalf("解锁后移至第 0 行应实时跟随，got=%d", ps.ModelMenu.Active)
	}

	assertModelMenuReactiveClean(t, tt)
}

func TestModelMenuTriggerReclickTogglesClosedAndSplitPanes(t *testing.T) {
	models := make([]state.ComposerModel, 0, 10)
	for i := range 10 {
		prov, provID := "OpenAI", "openai"
		if i >= 5 {
			prov, provID = "Anthropic", "anthropic"
		}
		models = append(models, state.ComposerModel{
			Id:            fmt.Sprintf("%s/model-%02d", provID, i),
			ProviderID:    provID,
			Provider:      prov,
			ModelID:       fmt.Sprintf("model-%02d", i),
			Name:          fmt.Sprintf("model-%02d", i),
			Window:        "256K",
			ContextTokens: 256_000,
		})
	}
	a := &state.App{
		Models:    models,
		CurrentID: "s-reclick-primary",
		ModelIdx:  9,
	}
	a.Prefs.ReduceMotion = "on"
	a.EnsurePanes()
	primary := a.Composer.Panes.Primary
	primary.SessionID = "s-reclick-primary"
	secondary, _ := a.Composer.Panes.OpenSecondary("s-reclick-secondary")
	if secondary == nil {
		t.Fatal("打开副窗格失败")
	}

	mainWin := a.MainWindow()
	primaryPS := mainWin.EnsurePane(primary)
	secondaryPS := mainWin.EnsurePane(secondary)

	p := theme.Compute(false, s.Hex("#339cff"), 0.5)
	p.Reduced = true

	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(p, "")
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(24), s.Gap(24), s.Align(s.End)).Children(func() {
			BuildModelTriggerFor(a, nil, false, primary)
			BuildModelTriggerFor(a, nil, false, secondary)
		})
		BuildModelMenuFor(a, nil, mainWin, primaryPS)
		BuildModelMenuFor(a, nil, mainWin, secondaryPS)
	}, 720, 560)
	defer tt.Close()

	tt.Frame()
	clickAt := func(pt ui.Point) {
		tt.Press(pt, 0)
		tt.Frame()
		tt.Release(pt)
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}

	primaryRect := primary.ModelBtnHandle.Bounds()
	secondaryRect := secondary.ModelBtnHandle.Bounds()
	if primaryRect.W <= 0 || secondaryRect.W <= 0 {
		t.Fatalf("模型触发按钮未完成布局：primary=%+v secondary=%+v", primaryRect, secondaryRect)
	}

	// 1. 主窗格按钮：打开 -> 再次点击同一坐标关闭 -> 重新打开 -> 再次关闭。
	clickAt(primaryRect.Center())
	if !primaryPS.ModelMenu.Open || secondaryPS.ModelMenu.Open || mainWin.AnchorPaneID != primary.ID {
		t.Fatalf("首次点击主窗格按钮应打开主窗格模型菜单：primary=%v secondary=%v anchor=%q",
			primaryPS.ModelMenu.Open, secondaryPS.ModelMenu.Open, mainWin.AnchorPaneID)
	}
	if _, ok := tt.Find("选择模型"); !ok {
		t.Fatal("模型菜单打开后应渲染弹层卡片")
	}

	clickAt(primaryRect.Center())
	if primaryPS.ModelMenu.Open {
		t.Fatal("再次点击主窗格模型触发按钮应关闭模型菜单")
	}
	if _, ok := tt.Find("选择模型"); ok {
		t.Fatal("关闭后不应继续残留模型菜单卡片")
	}

	clickAt(primaryRect.Center())
	if !primaryPS.ModelMenu.Open {
		t.Fatal("第三次点击主窗格模型触发按钮应重新打开模型菜单")
	}

	// 2. 分屏跨窗格切换：从主窗格已展开态转点副窗格按钮应切到副窗格，再点副窗格按钮应关闭。
	clickAt(secondaryRect.Center())
	if !secondaryPS.ModelMenu.Open || primaryPS.ModelMenu.Open || mainWin.AnchorPaneID != secondary.ID {
		t.Fatalf("转点副窗格按钮应切换至副窗格模型菜单：primary=%v secondary=%v anchor=%q",
			primaryPS.ModelMenu.Open, secondaryPS.ModelMenu.Open, mainWin.AnchorPaneID)
	}

	clickAt(secondaryRect.Center())
	if secondaryPS.ModelMenu.Open {
		t.Fatal("再次点击副窗格模型触发按钮应关闭模型菜单")
	}

	// 3. 程序化独立开关隔离：在副窗格打开菜单绝不误关主窗格已打开的模型菜单。
	v := newView(a, nil)
	v.openModelMenuFor(primary)
	v.openModelMenuFor(secondary)
	if !primaryPS.ModelMenu.Open || !secondaryPS.ModelMenu.Open {
		t.Fatalf("窗格级 openModelMenuFor 应严格按窗格隔离，primary=%v secondary=%v",
			primaryPS.ModelMenu.Open, secondaryPS.ModelMenu.Open)
	}
	v.closeModelMenuFor(primaryPS)
	v.closeModelMenuFor(secondaryPS)
	tt.Frame()

	assertModelMenuReactiveClean(t, tt)
}
