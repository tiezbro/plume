// panel_header_toggle_overlap_test.go 真渲染回归测试右侧面板开合动画全过程，
// 验证顶栏标签与按钮严守右上角 panel-toggle 保护区，在毛玻璃与非毛玻璃下均零重叠遮挡。
package shell

import (
	"image"
	"runtime"
	"testing"
	"time"

	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

func diffRectPixels(a, b *image.RGBA, x0, y0, x1, y1 int) int {
	if a == nil || b == nil {
		return -1
	}
	bnds := a.Bounds()
	x0, y0 = max(x0, bnds.Min.X), max(y0, bnds.Min.Y)
	x1, y1 = min(x1, bnds.Max.X), min(y1, bnds.Max.Y)
	diff := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			pa, pb := a.RGBAAt(x, y), b.RGBAAt(x, y)
			if pa != pb {
				diff++
			}
		}
	}
	return diff
}

func captureToggleSlideFrames(t *testing.T, vibrancy, withTabs, closing bool) (toggleRect struct{ X, Y, W, H int }, frames []*image.RGBA) {
	t.Helper()
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "off"
	h.tester.SetVibrancy(vibrancy)
	h.settle()

	if withTabs {
		openPreviewTabs(t, h, "terminal-1.go", "workspace-long-preview-tab.go")
	} else {
		h.setPanelOpen(true)
		h.app.Signals.Notify(kit.DomainPanel)
		h.settle()
	}

	clickLabel := "收起面板"
	if !closing {
		h.setPanelOpen(false)
		h.app.Signals.Notify(kit.DomainPanel)
		h.settle()
		clickLabel = "打开面板"
	}

	rect, ok := h.tester.Find(clickLabel)
	if !ok {
		t.Fatalf("找不到右上角「%s」开关 (withTabs=%v)", clickLabel, withTabs)
	}
	toggleRect = struct{ X, Y, W, H int }{
		X: int(rect.X), Y: int(rect.Y), W: int(rect.W), H: int(rect.H),
	}

	// 点击触发真实展开/收起动画，逐帧（16ms 步进，覆盖全过程进度）采样图像。
	if err := h.tester.Click(clickLabel); err != nil {
		t.Fatalf("点击%s失败：%v", clickLabel, err)
	}
	for i := 0; i < 20; i++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		src := h.tester.Image()
		cp := image.NewRGBA(src.Bounds())
		copy(cp.Pix, src.Pix)
		frames = append(frames, cp)
	}
	return toggleRect, frames
}

func TestSidePanelSlideNeverOverlapsPanelToggle(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS 顶部外圈 panel-top-row 滑行回归仅在 darwin 顶行布局下运行")
	}
	for _, tc := range []struct {
		name     string
		vibrancy bool
		closing  bool
	}{
		{name: "close-vibrancy-on", vibrancy: true, closing: true},
		{name: "close-vibrancy-off", vibrancy: false, closing: true},
		{name: "open-vibrancy-on", vibrancy: true, closing: false},
		{name: "open-vibrancy-off", vibrancy: false, closing: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			toggleEmpty, emptyFrames := captureToggleSlideFrames(t, tc.vibrancy, false, tc.closing)
			toggleTabs, tabFrames := captureToggleSlideFrames(t, tc.vibrancy, true, tc.closing)
			if toggleEmpty != toggleTabs {
				t.Fatalf("panel-toggle 位置漂移：empty=%+v tabs=%+v", toggleEmpty, toggleTabs)
			}
			// 检查 panel-toggle 整块矩形（含左侧 2px 保护边界）：无论是否有宽标签，展开/收起任意帧内像素必须完全一致，
			// 不得有顶栏标签或胶囊滑入开关下方造成重叠穿帮。
			for i := range emptyFrames {
				leaked := diffRectPixels(
					emptyFrames[i], tabFrames[i],
					toggleTabs.X-2, toggleTabs.Y,
					toggleTabs.X+toggleTabs.W, toggleTabs.Y+toggleTabs.H,
				)
				if leaked > 0 {
					t.Fatalf("第 %d 帧（约 %dms）右侧面板顶栏标签侵入右上角 panel-toggle 保护区（rect=%+v）：差异像素=%d",
						i+1, (i+1)*16, toggleTabs, leaked)
				}
			}
		})
	}
}

func TestSidePanelSlideTopToolbarMonotonicNoBounce(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS 顶行 panel-top-row 滑行单调性回归仅在 darwin 下运行")
	}
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "off"
	h.tester.SetLocale("zh-Hans")
	sess := seedTestSession(t, h, "顶栏单调性回归", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}}, Timestamp: time.Now().UnixMilli() - 1000},
	})
	h.app.sessions.OpenSession(sess.ID)
	h.applyUntil("加载会话完成", func() bool {
		v := h.app.Views[sess.ID]
		return v != nil && !v.Loading
	})
	h.setPanelOpen(false)
	h.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	h.settle()

	envLabel := locales.In("zh-Hans").EnvToggleLabel()
	closedEnv, ok := h.tester.Find(envLabel)
	if !ok {
		t.Fatalf("关闭态找不到顶栏环境按钮 %q，texts=%q", envLabel, h.tester.Texts())
	}

	// 1. 展开右侧面板：0ms 首帧不得瞬向左跳，随后 60fps 逐帧单调向左收敛，不得出现首段左跳再向右回弹。
	if err := h.tester.Click(locales.In("zh-Hans").PanelToggleOpen()); err != nil {
		t.Fatalf("点击打开面板失败：%v", err)
	}
	prevX := closedEnv.X
	sawOpenMid := false
	for step := 0; step < 36; step++ {
		if step > 0 {
			h.tester.Frame()
		}
		cur, ok := h.tester.Find(envLabel)
		if !ok {
			t.Fatalf("展开第 %d 帧找不到顶栏环境按钮 %q", step, envLabel)
		}
		if step == 0 && cur.X < closedEnv.X-0.5 {
			t.Fatalf("展开第 0 帧（0ms）顶栏右侧按钮不应瞬向左跳：closedX=%.2f curX=%.2f", closedEnv.X, cur.X)
		}
		if cur.X > prevX+0.5 {
			t.Fatalf("展开第 %d 帧（%dms）顶栏右侧按钮反向右弹：prevX=%.2f curX=%.2f closedX=%.2f",
				step, step*16, prevX, cur.X, closedEnv.X)
		}
		if cur.X < closedEnv.X-20 && cur.X > closedEnv.X-300 {
			sawOpenMid = true
		}
		prevX = cur.X
	}
	h.settle()
	openEnv, ok := h.tester.Find(envLabel)
	if !ok {
		t.Fatalf("展开落位后找不到顶栏环境按钮 %q", envLabel)
	}
	if !sawOpenMid || openEnv.X >= closedEnv.X-200 {
		t.Fatalf("展开后顶栏右侧按钮未平滑左移：closedX=%.2f openX=%.2f sawOpenMid=%v", closedEnv.X, openEnv.X, sawOpenMid)
	}

	// 2. 收起右侧面板：60fps 逐帧单调向右收敛，面板缩入尾段（<=33dp）后图标平稳停在终态位，不得反向左弹或末帧右跳。
	if err := h.tester.Click(locales.In("zh-Hans").PanelToggleClose()); err != nil {
		t.Fatalf("点击收起面板失败：%v", err)
	}
	prevX = openEnv.X
	sawCloseMid := false
	sawTailParked := false
	for step := 0; step < 36; step++ {
		if step > 0 {
			h.tester.Frame()
		}
		cur, ok := h.tester.Find(envLabel)
		if !ok {
			t.Fatalf("收起第 %d 帧找不到顶栏环境按钮 %q", step, envLabel)
		}
		if cur.X < prevX-0.5 {
			t.Fatalf("收起第 %d 帧（%dms）顶栏右侧按钮反向左弹：prevX=%.2f curX=%.2f openX=%.2f closedX=%.2f",
				step, step*16, prevX, cur.X, openEnv.X, closedEnv.X)
		}
		if cur.X > closedEnv.X+0.5 {
			t.Fatalf("收起第 %d 帧（%dms）顶栏右侧按钮越过终态位置：curX=%.2f closedX=%.2f",
				step, step*16, cur.X, closedEnv.X)
		}
		if pr := h.panelRect(); pr.W > 0 && pr.W <= 33 {
			sawTailParked = true
			if cur.X < closedEnv.X-1 {
				t.Fatalf("收起第 %d 帧面板尾段（panelW=%.1f）顶栏右侧按钮应已稳停终态而非被 padding 顶左：curX=%.2f closedX=%.2f",
					step, pr.W, cur.X, closedEnv.X)
			}
		}
		if cur.X > openEnv.X+20 && cur.X < closedEnv.X-20 {
			sawCloseMid = true
		}
		prevX = cur.X
	}
	h.settle()
	finalEnv, ok := h.tester.Find(envLabel)
	if !ok {
		t.Fatalf("收起落位后找不到顶栏环境按钮 %q", envLabel)
	}
	if !sawCloseMid || !sawTailParked {
		t.Fatalf("收起过程应覆盖中段滑行与 <=33dp 尾段帧：sawCloseMid=%v sawTailParked=%v openX=%.2f finalX=%.2f",
			sawCloseMid, sawTailParked, openEnv.X, finalEnv.X)
	}
	if finalEnv.X < closedEnv.X-0.5 || finalEnv.X > closedEnv.X+0.5 {
		t.Fatalf("收起落位后顶栏右侧按钮未回到初始位置：want=%.2f got=%.2f", closedEnv.X, finalEnv.X)
	}
	if u := h.tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked 信号读：%v", u)
	}
	if se := h.tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects：%v", se)
	}
}
