// vibrancy_edge_fade_regression_test.go 回归验证 #014：
// 在 浅色/深色 × 毛玻璃开启/关闭（4 组合）完整主界面下，像素级断言：
// 1) 左侧边栏滚动列表顶部（紧贴吸顶槽下沿）与底部均存在纯 GPU 真 Alpha 平滑虚化，且滚至最底时底缘自然清晰；
// 2) 左侧边栏 L1/L2 吸顶槽在毛玻璃态与实底态下推挤顶缘均平滑消融（非硬切刀口）；
// 3) 右侧面板顶栏多标签横向溢出时左右边缘平滑羽化（零半截字硬切、零白块色差）；
// 4) 边缘渐隐区零指针拦截（可正常点击边缘附近会话项与标签）且零信号泄漏。
package shell

import (
	"fmt"
	"image/color"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	panelfiles "plume/internal/app/panel/files"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	sidebarproj "plume/internal/app/sidebar/projects"
)

// TestVibrancyEdgeFadesSidebarAndPanelTabsAllModes 对 4 组合（浅/深 × 毛玻璃开/关）执行端到端像素回归校验。
func TestVibrancyEdgeFadesSidebarAndPanelTabsAllModes(t *testing.T) {
	cases := []struct {
		name     string
		dark     bool
		vibrancy bool
	}{
		{name: "light-vibrancy", dark: false, vibrancy: true},
		{name: "dark-vibrancy", dark: true, vibrancy: true},
		{name: "light-opaque", dark: false, vibrancy: false},
		{name: "dark-opaque", dark: true, vibrancy: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.app.Prefs.ReduceMotion = "on"
			projA := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "FadeProjA", []string{t.TempDir()})
			projB := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "FadeProjB", []string{t.TempDir()})
			for i := 1; i <= 5; i++ {
				seedNamedProjectSession(t, h, projA.ID, projA.Path, fmt.Sprintf("甲项目边缘虚化验证会话条目 %02d", i))
			}
			for i := 1; i <= 4; i++ {
				seedNamedProjectSession(t, h, projB.ID, projB.Path, fmt.Sprintf("乙项目边缘虚化验证会话条目 %02d", i))
			}
			for i := 1; i <= 18; i++ {
				seedNamedSession(t, h, fmt.Sprintf("自由聊天边缘虚化长列表验证会话 %02d", i))
			}
			// 同时打开 6 个右侧面板长标签，使顶栏横向溢出。
			h.app.Prefs.PanelWidth = 340
			for _, name := range []string{
				"design_doc_alpha_01.md",
				"architecture_beta_02.md",
				"performance_gamma_03.md",
				"security_delta_04.md",
			} {
				panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, "/tmp/"+name)
			}
			panelfiles.OpenFilesPanel(&h.app.App, &h.app.panels.files)
			panelgit.OpenGitPanel(&h.app.App, &h.app.panels.git)
			refreshHarnessSessions(t, h)
			h.tester.SetDark(tc.dark)
			h.tester.SetVibrancy(tc.vibrancy)
			h.settle()

			bgPx := h.tester.Image().RGBAAt(16, 20)
			if h.app.SidebarScroll == nil || ui.Untrack(h.app.SidebarScroll.MaxY) < 120 {
				t.Fatalf("侧栏列表应有充足竖向溢出，实际 MaxY=%.1f", ui.Untrack(h.app.SidebarScroll.MaxY))
			}

			// 1. 左侧边栏滚动至中段（双层吸顶 + 底部未尽），步进抽样确认：
			//    a) 紧贴 L2 吸顶槽下沿 2px（y=topLine..topLine+2）的列表墨迹已被真 Alpha 淡化（非硬切）；
			//    b) 紧贴底部设置栏上沿 2px（scrollBottom-2..scrollBottom）的列表墨迹已被真 Alpha 淡化（非硬切）；
			//    c) 中段安全区保持高对比度清晰文字。
			h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 72)
			h.settle()

			l2Rect, okL2 := h.tester.Find("项目 FadeProjA")
			footerRect, okFoot := h.tester.Find("设置")
			if !okL2 || !okFoot {
				t.Fatalf("未找到侧栏 L2 吸顶头或底栏设置按钮: okL2=%v okFoot=%v", okL2, okFoot)
			}
			// 列表视口顶边（吸顶槽下沿）与底边（底栏上方 padding 之上）。
			topEdgeY := int(math.Ceil(float64(l2Rect.Y + l2Rect.H)))
			botEdgeY := int(math.Floor(float64(footerRect.Y))) - 4
			sampleX0 := int(l2Rect.X) + 8
			sampleX1 := int(l2Rect.X+l2Rect.W) - 12

			midImg := h.tester.Image()
			centerInk := maxLumaDiffFrom(midImg, sampleX0, topEdgeY+36, sampleX1, botEdgeY-36, bgPx)
			if centerInk < 50 {
				t.Fatalf("侧栏中段安全区文字对比度过低: centerInk=%d bg=%v", centerInk, bgPx)
			}

			// 微调滚动使文字行切实压过顶缘与底缘，确认所有采样点最外 2px 均受平滑 Alpha 衰减约束（零硬切）。
			for _, dy := range []float32{0, 6, 12, 18} {
				if dy > 0 {
					h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 6)
					h.settle()
				}
				curL2, okCurL2 := h.tester.Find("项目 FadeProjA")
				if !okCurL2 {
					continue
				}
				yTop := int(math.Ceil(float64(curL2.Y + curL2.H)))
				snap := h.tester.Image()
				topBandInk := maxLumaDiffFrom(snap, sampleX0, yTop, sampleX1, yTop+2, bgPx)
				if topBandInk >= centerInk*45/100 {
					t.Fatalf("侧栏吸顶下沿 2px 存在硬切残留（dy=%.0f）: topBandInk=%d centerInk=%d bg=%v", dy, topBandInk, centerInk, bgPx)
				}
				botBandInk := maxLumaDiffFrom(snap, sampleX0, botEdgeY-2, sampleX1, botEdgeY, bgPx)
				if botBandInk >= centerInk*45/100 {
					t.Fatalf("侧栏底缘 2px 存在硬切残留（dy=%.0f）: botBandInk=%d centerInk=%d bg=%v", dy, botBandInk, centerInk, bgPx)
				}
			}

			// 2. 在开启毛玻璃与上下渐隐激活态下，验证 L1/L2 吸顶槽顶缘推挤同样存在真 Alpha 柔和消融。
			secBefore, okSec := h.tester.Find("项目")
			if !okSec {
				t.Fatal("未找到 L1「项目」吸顶头")
			}
			steadyL2Ink := maxLumaDiffFrom(h.tester.Image(), sampleX0, int(l2Rect.Y), sampleX0+96, int(l2Rect.Y+l2Rect.H), bgPx)
			verifiedL2TopFade := false
			for step := 0; step < 24; step++ {
				h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 8)
				h.settle()
				pA, okA := h.tester.Find("项目 FadeProjA")
				if okA && pA.Y <= l2Rect.Y-6 && pA.Y >= l2Rect.Y-18 {
					// 在 L2 推入 L1 下沿的交接帧，L1 下沿下方 2px（即 L2 裁剪顶缘）必须明显淡化。
					l2ClipTopY := int(math.Floor(float64(secBefore.Y + secBefore.H)))
					edgeInk := maxLumaDiffFrom(h.tester.Image(), sampleX0, l2ClipTopY, sampleX0+96, l2ClipTopY+2, bgPx)
					if edgeInk < steadyL2Ink/2 {
						verifiedL2TopFade = true
						break
					}
				}
			}
			if !verifiedL2TopFade {
				t.Fatalf("未观测到 L2 吸顶槽顶缘真 Alpha 柔化（vibrancy=%v dark=%v steadyL2Ink=%d）", tc.vibrancy, tc.dark, steadyL2Ink)
			}

			// 3. 右侧面板顶栏横向标签溢出验证（在切换会话清面板前执行）：左右最外 2px 平滑融底、中段清晰、零白/黑块色差。
			tabScroll := h.app.panelCtrl.TabScroll()
			tabMaxX := ui.Untrack(tabScroll.MaxX)
			if tabMaxX <= 30 {
				t.Fatalf("右侧面板多标签应横向溢出（maxX>30），实际 %.1f", tabMaxX)
			}
			tabScroll.ScrollTo(tabMaxX*0.45, 0)
			for range 4 {
				h.tester.Advance(16 * time.Millisecond)
				h.tester.Frame()
			}
			var tabRect ui.Rect
			foundTabList := false
			for _, acc := range h.tester.AccessAll() {
				if acc.Role == ui.RoleTabList && acc.Bounds.W > 40 {
					tabRect = acc.Bounds
					foundTabList = true
					break
				}
			}
			if !foundTabList {
				t.Fatal("完整主窗口中未定位到右侧顶栏 RoleTabList")
			}
			tabImg := h.tester.Image()
			tabBg := color.RGBAModel.Convert(tabImg.At(int(tabRect.X)-6, int(tabRect.Y+tabRect.H/2))).(color.RGBA)
			tLeft := int(math.Floor(float64(tabRect.X)))
			tRight := int(math.Ceil(float64(tabRect.X + tabRect.W)))
			tTop := int(math.Floor(float64(tabRect.Y)))
			tBot := int(math.Ceil(float64(tabRect.Y + tabRect.H)))
			tabCenterInk := maxLumaDiffFrom(tabImg, tLeft+24, tTop+2, tRight-24, tBot-2, tabBg)
			if tabCenterInk < 40 {
				t.Fatalf("右侧标签条中段对比度偏低: tabCenterInk=%d tabBg=%v", tabCenterInk, tabBg)
			}
			tabLeftInk := maxLumaDiffFrom(tabImg, tLeft, tTop+2, tLeft+2, tBot-2, tabBg)
			tabRightInk := maxLumaDiffFrom(tabImg, tRight-2, tTop+2, tRight, tBot-2, tabBg)
			if tabLeftInk >= tabCenterInk*35/100 || tabRightInk >= tabCenterInk*35/100 {
				t.Fatalf("右侧顶栏横向标签左右 2px 边缘存在硬切残留: left=%d right=%d center=%d bg=%v", tabLeftInk, tabRightInk, tabCenterInk, tabBg)
			}

			// 4. 滚到底部确认末项清晰无多余底缘渐隐，并直接点击最后一项确认指针穿透无阻断。
			maxY := ui.Untrack(h.app.SidebarScroll.MaxY)
			h.app.SidebarScroll.ScrollTo(0, maxY)
			h.settle()
			lastSessTitle := "自由聊天边缘虚化长列表验证会话 01"
			lastRect, okLast := h.tester.Find(lastSessTitle)
			if !okLast {
				lastSessTitle = "自由聊天边缘虚化长列表验证会话 18"
				lastRect, okLast = h.tester.Find(lastSessTitle)
			}
			if !okLast {
				t.Fatalf("滚到最底后未定位到末条自由聊天会话，texts=%q", h.tester.Texts())
			}
			imgBot := h.tester.Image()
			if ink := maxLumaDiffFrom(imgBot, int(lastRect.X), int(lastRect.Y), int(lastRect.X+lastRect.W), int(lastRect.Y+lastRect.H), bgPx); ink < 45 {
				t.Fatalf("滚至最底态时末条会话不应被底部渐隐压灰: ink=%d rect=%+v", ink, lastRect)
			}
			if err := h.tester.Click(lastSessTitle); err != nil {
				t.Fatalf("渐隐生效后点击底部会话项被阻断: %v", err)
			}
			h.settle()

			assertCleanTesterSignals(t, h.tester)
		})
	}
}
