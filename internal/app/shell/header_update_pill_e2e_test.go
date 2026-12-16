// header_update_pill_e2e_test.go 验证顶栏更新胶囊在主壳单窗对话、右侧面板展开与独立页模式下的定位、防重叠避让与轻浮层联动。
package shell

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	deskbridge "plume/internal/app/desktop/bridge"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
)

func dumpHeaderUpdateShot(t *testing.T, h *harness, name string) {
	t.Helper()
	dir := os.Getenv("PLUME_DUMP_HEADER_UPDATE_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建更新胶囊截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("创建更新胶囊截图失败: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, h.tester.Image()); err != nil {
		t.Fatalf("编码更新胶囊截图失败: %v", err)
	}
}

func TestHeaderUpdatePillShellLayoutAvoidsOverlapAndOpensPopover(t *testing.T) {
	h := newSplitE2EHarness(t)
	h.app.SidebarOpen = true
	h.tester.Resize(1240, 760)
	h.tester.SetLocale("zh-Hans")
	h.settle()

	// 1. 默认无更新时，顶栏完全不渲染更新胶囊。
	if _, ok := h.tester.Find("更新 v"); ok {
		t.Fatal("无更新状态时顶栏不应渲染更新胶囊")
	}

	// 2. 注入 Available 更新：顶栏右上角应渲染克制主题色胶囊，且位于右侧面板开关按钮左侧零重叠。
	h.app.Host.Upd = state.UpdateState{
		Status:       state.UpdateAvailable,
		Version:      "0.4.2",
		IsDelta:      true,
		DeltaSize:    3800 * 1024,
		FullSize:     76 * 1024 * 1024,
		SavedBytes:   72 * 1024 * 1024,
		SavedPercent: 95,
	}
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()

	pillRect, okPill := h.tester.Find("更新 v0.4.2")
	if !okPill {
		t.Fatalf("Available 态主窗口顶栏应渲染更新胶囊，texts=%q", h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h01_available_single_light")
	toggleLabel := locales.In("zh-Hans").PanelToggleOpen()
	if toggleRect, okToggle := h.tester.Find(toggleLabel); okToggle {
		if pillRect.X+pillRect.W > toggleRect.X+1 {
			t.Fatalf("顶栏更新胶囊不得与右侧面板切换按钮重叠：pill=%+v toggle=%+v", pillRect, toggleRect)
		}
	}

	// 2b. 悬停微交互与 Tooltip 校验：Hover 进入顶栏更新胶囊并等待 800ms 触发悬停提示，
	// 核验胶囊坐标尺寸零抖动、Tooltip 清晰渲染且右边界不溢出窗口。
	h.tester.MoveTo(ui.Point{X: pillRect.X + pillRect.W/2, Y: pillRect.Y + pillRect.H/2})
	for range 8 {
		h.tester.Advance(100 * time.Millisecond)
		h.tester.Frame()
	}
	hoverRect, okHover := h.tester.Find("更新 v0.4.2")
	if !okHover || math.Abs(float64(hoverRect.X-pillRect.X)) > 0.5 || math.Abs(float64(hoverRect.W-pillRect.W)) > 0.5 {
		t.Fatalf("顶栏更新胶囊 Hover 时不得发生坐标或宽度抖动：rest=%+v hover=%+v", pillRect, hoverRect)
	}
	tipInfo, okTip := h.tester.AccessByRole(ui.RoleTooltip, "")
	if !okTip {
		t.Fatalf("Hover 停留 800ms 后顶栏更新胶囊应渲染 Tooltip，texts=%q", h.tester.Texts())
	}
	if tipInfo.Bounds.X+tipInfo.Bounds.W > 1240.5 {
		t.Fatalf("顶栏更新胶囊 Tooltip 不得超出窗口右边界 1240px：bounds=%+v", tipInfo.Bounds)
	}
	dumpHeaderUpdateShot(t, h, "h01b_available_hover_light")
	h.tester.MoveTo(ui.Point{X: 300, Y: 300})
	h.settle()

	// 2c. 开启双分屏（Split View）模式：验证双分屏顶栏下胶囊依然零重叠。
	if s2 := seedTestSession(t, h, "右分屏会话", nil); s2.ID != "" {
		openSplitViaSidebarMenu(t, h, locales.In("zh-Hans"), s2.ID)
		h.settle()
		pillSplit, okSplit := h.tester.Find("更新 v0.4.2")
		if !okSplit {
			t.Fatal("双分屏模式下顶栏更新胶囊应保持可见")
		}
		if toggleRect, okToggle := h.tester.Find(toggleLabel); okToggle {
			if pillSplit.X+pillSplit.W > toggleRect.X+1 {
				t.Fatalf("双分屏模式下胶囊不得与右侧面板按钮重叠：pill=%+v toggle=%+v", pillSplit, toggleRect)
			}
		}
		dumpHeaderUpdateShot(t, h, "h01c_available_split_light")
		h.app.Composer.Panes.ClosePane(pane.SecondaryID)
		h.app.Signals.Notify(kit.DomainLayout, kit.DomainChat)
		h.settle()
	}

	// 3. 展开右侧面板时胶囊仍保持可见且零重叠。
	if err := h.tester.Click(toggleLabel); err != nil {
		t.Fatalf("点击面板切换按钮失败：%v", err)
	}
	h.settle()
	pillPanelOpen, okPanelPill := h.tester.Find("更新 v0.4.2")
	if !okPanelPill {
		t.Fatal("右侧面板展开时顶栏更新胶囊应保持可见")
	}
	dumpHeaderUpdateShot(t, h, "h02_available_panel_open_light")
	if toggleRect, okToggle := h.tester.Find(locales.In("zh-Hans").PanelToggleClose()); okToggle {
		if pillPanelOpen.X+pillPanelOpen.W > toggleRect.X+1 {
			t.Fatalf("右侧面板展开时胶囊不得与面板关闭钮重叠：pill=%+v toggle=%+v", pillPanelOpen, toggleRect)
		}
	}

	// 4. 切至独立页（插件市场）：无面板切换钮时胶囊贴右自然落位，点击可弹出轻盈更新浮层并可 Esc 关闭。
	h.app.AgentRuntime.SidebarNav.SwitchTo("extensions")
	h.app.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
	h.settle()
	if err := h.tester.Click("更新 v0.4.2"); err != nil {
		t.Fatalf("独立页点击顶栏更新胶囊失败：%v", err)
	}
	h.settle()
	if !h.app.Host.Upd.HeaderPopoverOpen || !h.tester.HasText("查看更新日志") {
		t.Fatalf("点击更新胶囊后应打开轻盈进度浮层：open=%v texts=%q", h.app.Host.Upd.HeaderPopoverOpen, h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h03_available_popover_standalone_light")

	// 4b. 模拟下载中 0% -> 35% -> 75% -> Paused -> Error(浅/深) -> Ready(深色) 全状态推进。
	h.app.Host.Upd.Status = state.UpdateDownloading
	h.app.Host.Upd.Downloaded = 0
	h.app.Host.Upd.Total = 3800 * 1024
	h.app.Host.Upd.SpeedBytesPerSec = 0
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("更新中 0%") {
		t.Fatalf("Downloading 0%% 态应显示更新中 0%%，texts=%q", h.tester.Texts())
	}

	h.app.Host.Upd.Downloaded = 1330 * 1024
	h.app.Host.Upd.SpeedBytesPerSec = 1400 * 1024
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h04_downloading_35_popover_light")

	h.app.Host.Upd.Downloaded = 2850 * 1024
	h.app.Host.Upd.SpeedBytesPerSec = 2200 * 1024
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h04b_downloading_75_popover_light")

	h.app.Host.Upd.Status = state.UpdatePaused
	h.app.Host.Upd.SpeedBytesPerSec = 0
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("已暂停 75%") || !h.tester.HasText("继续") {
		t.Fatalf("Paused 态应显示已暂停 75%% 与继续按钮，texts=%q", h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h04c_paused_popover_light")

	h.app.Host.Upd.Status = state.UpdateError
	h.app.Host.Upd.ErrText = "连接远端校验清单超时，请检查网络后重试"
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("更新失败") || !h.tester.HasText("重试") {
		t.Fatalf("Error 态应保留错误胶囊与轻浮层重试入口，texts=%q", h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h04d_error_popover_light")

	h.tester.SetDark(true)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h04e_error_popover_dark")

	h.app.Host.Upd.Status = state.UpdateReady
	h.app.Host.Upd.ErrText = ""
	h.app.Host.Upd.PreDownloaded = true
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h05_ready_popover_dark")

	// 4c. 点击查看更新日志打开主模态弹窗，验证全局模态压暗信号（供 Windows 自绘三键同步压暗）准确生效。
	if err := h.tester.Click("查看更新日志"); err != nil {
		t.Fatalf("点击查看更新日志失败：%v", err)
	}
	h.settle()
	if !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatal("打开完整更新日志对话框后 HasModalBackdropOpen 必须为 true，以便 Windows 自绘三键同步压暗")
	}
	dumpHeaderUpdateShot(t, h, "h06_changelog_dialog_dark")

	h.tester.Key(0, ui.KeyEscape)
	h.tester.Advance(200 * time.Millisecond)
	h.settle()
	if deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatal("关闭更新对话框后 HasModalBackdropOpen 应恢复为 false")
	}
	h.settle()
	if h.app.Host.Upd.HeaderPopoverOpen {
		t.Fatal("按 Esc 后顶栏更新轻浮层应关闭")
	}
}
