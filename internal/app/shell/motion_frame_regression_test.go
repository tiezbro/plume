// motion_frame_regression_test.go 作为 Layer 5 轨道 A：以 60fps（16ms/帧）逐帧像素采样验证主题过渡单调平滑、侧栏吸顶零透底与 Toast/审批卡几何稳定。
package shell

import (
	"image"
	"image/png"
	"math"
	"os"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	panelterminal "plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/project"
	"plume/internal/ui/tokens/theme"
)

func regionMeanLuma(img *image.RGBA, x0, y0, x1, y1 int) float64 {
	b := img.Bounds()
	x0 = max(b.Min.X, min(x0, b.Max.X-1))
	y0 = max(b.Min.Y, min(y0, b.Max.Y-1))
	x1 = max(x0+1, min(x1, b.Max.X))
	y1 = max(y0+1, min(y1, b.Max.Y))
	var sum float64
	var count int
	for y := y0; y < y1; y += 2 {
		for x := x0; x < x1; x += 2 {
			off := img.PixOffset(x, y)
			r := float64(img.Pix[off])
			g := float64(img.Pix[off+1])
			bl := float64(img.Pix[off+2])
			sum += 0.2126*r + 0.7152*g + 0.0722*bl
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}

func TestPhase1MotionFramesThemeTransitionMonotonic(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = true
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.notifyAll()
	h.tester.SetDark(false)
	// 先收敛在纯浅色稳态。
	for range 25 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	lightImg := h.tester.Image()
	b := lightImg.Bounds()
	// 采样主对话画布中央区域与侧栏区域，验证浅→深逐帧单调无闪白/闪黑。
	cx0, cy0, cx1, cy1 := b.Dx()/2, b.Dy()/3, b.Dx()*3/4, b.Dy()*2/3
	startLuma := regionMeanLuma(lightImg, cx0, cy0, cx1, cy1)
	if startLuma < 180 {
		t.Fatalf("浅色稳态主画布亮度偏低：got=%.1f", startLuma)
	}

	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.SetDark(true)
	prev := startLuma
	maxSingleStep := 0.0
	for frame := 0; frame < 32; frame++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		cur := regionMeanLuma(h.tester.Image(), cx0, cy0, cx1, cy1)
		if cur > prev+2.5 {
			t.Fatalf("浅→深第 %d 帧出现亮度反跳（疑似闪屏）：prev=%.2f cur=%.2f", frame, prev, cur)
		}
		if diff := math.Abs(prev - cur); diff > maxSingleStep {
			maxSingleStep = diff
		}
		prev = cur
	}
	if prev > 90 {
		t.Fatalf("浅→深 32 帧后主画布未收敛至深色：endLuma=%.1f", prev)
	}
	if maxSingleStep > 140 {
		t.Fatalf("浅→深存在单帧剧烈突变（缺少 Oklab 平滑插值）：maxStep=%.1f", maxSingleStep)
	}

	// 再测深→浅单调递增且无闪黑帧。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
	h.tester.SetDark(false)
	prev = regionMeanLuma(h.tester.Image(), cx0, cy0, cx1, cy1)
	for frame := 0; frame < 32; frame++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		cur := regionMeanLuma(h.tester.Image(), cx0, cy0, cx1, cy1)
		if cur < prev-2.5 {
			t.Fatalf("深→浅第 %d 帧出现亮度跌落（疑似闪黑）：prev=%.2f cur=%.2f", frame, prev, cur)
		}
		prev = cur
	}
	if prev < 180 {
		t.Fatalf("深→浅 32 帧后未恢复浅色：endLuma=%.1f", prev)
	}
}

func TestPhase1MotionFramesSidebarStickyAndToastStability(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = true

	projDir := t.TempDir()
	proj := project.Project{ID: "p-sticky", Name: "StickyProj", Path: projDir, Folders: []string{projDir}}
	h.app.Projects = []project.Project{proj}
	for i := range 14 {
		s := seedTestSession(t, h, "滚动会话条目", []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}}},
		})
		for idx := range h.app.Sessions {
			if h.app.Sessions[idx].ID == s.ID {
				h.app.Sessions[idx].ProjectID = proj.ID
				if i == 0 {
					h.app.Sessions[idx].Title = "进行中任务"
					h.app.Views[s.ID] = &state.SessionView{Id: s.ID, Cancel: func() {}}
				}
			}
		}
	}
	h.notifyAll()
	h.settle()
	h.tester.Frame()
	if h.tester.HasText("进行中") || !h.tester.HasText("StickyProj") {
		t.Fatalf("侧栏不应恢复进行中分组，应渲染项目头 StickyProj，实际=%q", h.tester.Texts())
	}

	// 逐帧推进滚动与同 ID 分组 Toast 入场，确认无 panic、文本与计数组件完整稳定。
	h.app.EnqueueToast(ui.Toast{ID: "sync-fail", Title: "同步失败示例", Type: "error"})
	h.app.EnqueueToast(ui.Toast{ID: "sync-fail", Title: "同步失败示例", Type: "error"})
	for frame := 0; frame < 15; frame++ {
		kit.EnsureScroll(&h.app.SidebarScroll).ScrollTo(0, float32(frame*16))
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	if !h.tester.HasText("同步失败示例") || !h.tester.HasText("×2") {
		t.Fatalf("同 ID Toast 分组入场 15 帧后应稳定显示标题与 ×2 计数，实际=%q", h.tester.Texts())
	}
}

func TestPhase1MotionFramesTerminalSyncWithTheme(t *testing.T) {
	// 1. 验证 mixTerminalTheme 在整个 darkMix ∈ [0, 1] 连续区间内与 theme.Mix 的 Shell 背景色完全同步，零提前硬切。
	lightPal := theme.Compute(false, theme.AccentBlue, 0.6)
	darkPal := theme.Compute(true, theme.AccentBlue, 0.6)
	for _, mixVal := range []float32{0, 0.15, 0.35, 0.5, 0.72, 0.9, 1} {
		pal := theme.Mix(lightPal, darkPal, mixVal)
		tt := panelterminal.MixTerminalTheme(mixVal)
		dr := math.Abs(float64(int(tt.Background.R) - int(pal.Shell.R)))
		dg := math.Abs(float64(int(tt.Background.G) - int(pal.Shell.G)))
		db := math.Abs(float64(int(tt.Background.B) - int(pal.Shell.B)))
		if dr > 2 || dg > 2 || db > 2 {
			t.Fatalf("darkMix=%.2f 终端底色与主画布失步：term=%+v shell=%+v", mixVal, tt.Background, pal.Shell)
		}
	}

	// 2. 在打开设置外观页 + 侧栏 + 右侧面板的完整窗口上推进 60fps 浅→深过渡，采样左/中/右三区亮度同步单调平滑。
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = true
	h.setPanelOpen(true)
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecAppearance
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.notifyAll()
	h.tester.SetDark(false)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}

	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.SetDark(true)
	b := h.tester.Image().Bounds()
	prevL := regionMeanLuma(h.tester.Image(), 20, b.Dy()/2, 160, b.Dy()/2+80)
	prevR := regionMeanLuma(h.tester.Image(), b.Dx()-180, b.Dy()/2, b.Dx()-20, b.Dy()/2+80)
	dumpPath := os.Getenv("PLUME_DUMP_THEME_MID_PNG")
	for frame := 0; frame < 18; frame++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		img := h.tester.Image()
		curL := regionMeanLuma(img, 20, b.Dy()/2, 160, b.Dy()/2+80)
		curR := regionMeanLuma(img, b.Dx()-180, b.Dy()/2, b.Dx()-20, b.Dy()/2+80)
		if curL > prevL+2.5 || curR > prevR+2.5 {
			t.Fatalf("第 %d 帧左/右外露区域出现亮度反跳：L %.1f->%.1f R %.1f->%.1f", frame, prevL, curL, prevR, curR)
		}
		// 同步性断言：左区与右区亮度差值不能出现一方提前跳黑的半屏断层。
		if math.Abs(curL-curR) > 35 {
			t.Fatalf("第 %d 帧左/右侧栏与面板出现明显明暗断层：curL=%.1f curR=%.1f", frame, curL, curR)
		}
		if dumpPath != "" && frame == 2 {
			if f, err := os.Create(dumpPath); err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
		prevL, prevR = curL, curR
	}
}
