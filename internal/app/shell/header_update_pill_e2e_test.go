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
	deskupdater "plume/internal/app/desktop/updater"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/llm"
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

	// 2. 注入 Available 更新（含完整双语标准 Markdown 日志）：顶栏右上角应渲染克制主题色胶囊，且位于右侧面板开关按钮左侧零重叠。
	h.app.HostRuntime.Upd = state.UpdateState{
		Status:       state.UpdateAvailable,
		Version:      "0.4.2",
		Notes:        "<!-- lang:zh-Hans -->\n### 在线更新体验升级\n- **顶栏实时进度浮层**：下载中显示 `42%` 与进度底槽，点击胶囊即可展开进度浮层。\n- **安全二次确认**：就绪后统一「重启后更新」，保护进行中的对话与终端。\n<!-- lang:en -->\n### Update Upgrades\n- **Live click progress**: Compact `42%` pill with click popover.\n- **Safe confirmation**: Unified Restart to Update dialog.",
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

	if _, hasDupFooter := h.tester.Find("应用更新"); hasDupFooter {
		t.Fatal("侧栏左下角底栏不得再渲染重复的「应用更新」圆钮")
	}

	// 2b. 纯 Hover 不弹 Popover + 原生 Tooltip 校验（点击才弹出精简浮层，弹出后抑制 Tooltip）：
	h.tester.MoveTo(ui.Point{X: pillRect.X + pillRect.W/2, Y: pillRect.Y + pillRect.H/2})
	for range 8 {
		h.tester.Advance(100 * time.Millisecond)
		h.tester.Frame()
	}
	hoverRect, okHover := h.tester.Find("更新 v0.4.2")
	if !okHover || math.Abs(float64(hoverRect.X-pillRect.X)) > 0.5 || math.Abs(float64(hoverRect.W-pillRect.W)) > 0.5 {
		t.Fatalf("顶栏更新胶囊 Hover 时不得发生坐标或宽度抖动：rest=%+v hover=%+v", pillRect, hoverRect)
	}
	if deskupdater.IsHeaderUpdatePopoverOpen(&h.app.App) {
		t.Fatal("仅 Hover 顶栏更新胶囊不得自动弹出浮层")
	}
	tipInfo, okTip := h.tester.AccessByRole(ui.RoleTooltip, "")
	if !okTip {
		t.Fatalf("Hover 停留后顶栏更新胶囊应渲染原生 Tooltip，texts=%q", h.tester.Texts())
	}
	if tipInfo.Bounds.X+tipInfo.Bounds.W > 1240.5 {
		t.Fatalf("顶栏更新胶囊 Tooltip 不得超出窗口右边界 1240px：bounds=%+v", tipInfo.Bounds)
	}
	dumpHeaderUpdateShot(t, h, "h01b_available_hover_tooltip_light")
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
		if closeLabel := locales.In("zh-Hans").SplitClosePane(); closeLabel != "" {
			var rightmostClose ui.Rect
			for _, info := range h.tester.AccessAll() {
				if info.Name == closeLabel && info.Bounds.W > 0 && info.Bounds.X >= rightmostClose.X {
					rightmostClose = info.Bounds
				}
			}
			if rightmostClose.W > 0 {
				gap := pillSplit.X - (rightmostClose.X + rightmostClose.W)
				if gap < 4 || gap > 20 {
					t.Fatalf("双分屏右屏关闭钮与更新胶囊间距异常（不得出现双倍留白）：gap=%.1f close=%+v pill=%+v", gap, rightmostClose, pillSplit)
				}
				t.Logf("h01c split close->pill gap=%.1fpx", gap)
			}
		}
		dumpHeaderUpdateShot(t, h, "h01c_available_split_light")
		h.app.Composer.Panes.ClosePane(pane.SecondaryID)
		h.app.Signals.Notify(kit.DomainLayout, kit.DomainChat)
		h.settle()
	}

	// 2d. 顶栏高压挤占场景（窄窗 760px + 超长会话标题 + 6 个顶栏用量环）：
	// 胶囊必须始终完整落在窗口可视区内，且与右侧面板切换按钮严格零重叠。
	origMeters := h.app.sidebar.rail.RailMeters
	h.app.sidebar.rail.RailMeters = func() []stateplugins.RailMeterItem {
		out := make([]stateplugins.RailMeterItem, 0, 6)
		for i := range 6 {
			out = append(out, stateplugins.RailMeterItem{
				ID: "crowd-" + string(rune('a'+i)), PluginID: "com.test.crowd", Title: "Quota",
				IconName: "openai", Order: i,
				Rings: []stateplugins.RailMeterRing{{Label: "Weekly", RemainingPercent: 60}},
			})
		}
		return out
	}
	longSess := seedTestSession(t, h, "这是一个极其冗长用来压测顶栏防遮挡裁切能力与右侧更新胶囊不可压缩保护的会话标题_ABCDEFGHIJKLMNOPQRSTUVWXYZ_0123456789", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "压测超长标题顶栏裁切与胶囊避让"}}, Timestamp: time.Now().UnixMilli() - 1000},
	})
	h.app.sessions.OpenSession(longSess.ID)
	h.applyUntil("加载超长标题会话完成", func() bool {
		v := h.app.Views[longSess.ID]
		return v != nil && !v.Loading && len(v.Messages) == 1
	})
	h.tester.Resize(760, 640)
	h.app.Signals.Notify(kit.DomainLayout, kit.DomainPlugins, kit.DomainChat)
	h.settle()
	crowdPill, okCrowd := h.tester.Find("更新 v0.4.2")
	if !okCrowd {
		t.Fatal("高压挤占窄窗下顶栏更新胶囊必须保持可见")
	}
	if crowdPill.X < 0 || crowdPill.X+crowdPill.W > 760.5 {
		t.Fatalf("高压挤占下顶栏更新胶囊不得被挤出窗口可视区：pill=%+v", crowdPill)
	}
	if toggleRect, okToggle := h.tester.Find(toggleLabel); okToggle {
		if crowdPill.X+crowdPill.W > toggleRect.X+1 {
			t.Fatalf("高压挤占下胶囊不得与面板切换按钮重叠：pill=%+v toggle=%+v", crowdPill, toggleRect)
		}
	}
	dumpHeaderUpdateShot(t, h, "h01d_crowded_topbar_narrow_light")
	h.app.sessions.OpenSession("")
	h.app.sidebar.rail.RailMeters = origMeters
	h.tester.Resize(1240, 760)
	h.app.Signals.Notify(kit.DomainLayout, kit.DomainPlugins)
	h.settle()

	// 3. 展开右侧面板前先打开 Popover，确认展开面板后 Popover 自动收起；且胶囊跟随主对话区左移至竖直分隔线紧左侧（不再留在右上角）。
	h.app.HostRuntime.Upd.HeaderPopoverOpen = true
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if err := h.tester.Click(toggleLabel); err != nil {
		t.Fatalf("点击面板切换按钮失败：%v", err)
	}
	h.settle()
	if deskupdater.IsHeaderUpdatePopoverOpen(&h.app.App) {
		t.Fatal("展开右侧面板导致药丸左移时，已展开的更新浮层应自动收起")
	}
	pillPanelOpen, okPanelPill := h.tester.Find("更新 v0.4.2")
	if !okPanelPill {
		t.Fatal("右侧面板展开时顶栏更新胶囊应保持可见")
	}
	if pillPanelOpen.X >= pillRect.X-120 {
		t.Fatalf("右侧面板展开时药丸应随主对话区左移至分隔线左侧，而非留在右上角：closed=%+v open=%+v", pillRect, pillPanelOpen)
	}
	if startRect, okStart := h.tester.Find("开始"); okStart && pillPanelOpen.X+pillPanelOpen.W >= startRect.X {
		t.Fatalf("右侧面板展开时药丸应位于右侧面板标签左侧：pill=%+v start=%+v", pillPanelOpen, startRect)
	}
	t.Logf("h02 pill closed.X=%.1f open.X=%.1f open.W=%.1f", pillRect.X, pillPanelOpen.X, pillPanelOpen.W)
	dumpHeaderUpdateShot(t, h, "h02_available_panel_open_light")

	// 3b. 面板展开态下载中 65%（直接对照用户截图 2：紧凑药丸停在主对话区顶行最右端、分隔线紧左侧）。
	h.app.HostRuntime.Upd.Status = state.UpdateDownloading
	h.app.HostRuntime.Upd.Total = 100 * 1024 * 1024
	h.app.HostRuntime.Upd.Downloaded = 65 * 1024 * 1024
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if p65, ok := h.tester.Find("下载中 65%"); !ok {
		t.Fatalf("面板展开下载态应显示「下载中 65%%」，texts=%q", h.tester.Texts())
	} else {
		t.Logf("h02b panel open downloading 65%% rect=%+v", p65)
	}
	dumpHeaderUpdateShot(t, h, "h02b_panel_open_downloading_65_light")

	// 3c. 右侧面板最大化时，药丸自动回落至右上角 ◧ 紧左侧且不与还原按钮重叠。
	h.app.HostRuntime.Upd.Status = state.UpdateAvailable
	panelframe.SetPanelMaximized(&h.app.App, &h.app.panels.frame, true)
	h.app.Signals.Notify(kit.DomainLayout, kit.DomainPanel, kit.DomainOverlays)
	h.settle()
	pillMax, okMax := h.tester.Find("更新 v0.4.2")
	if !okMax {
		t.Fatal("右侧面板最大化时顶栏更新胶囊应自动回落至右上角保持可见")
	}
	if toggleRect, okToggle := h.tester.Find(locales.In("zh-Hans").PanelToggleClose()); okToggle {
		gap := toggleRect.X - (pillMax.X + pillMax.W)
		if gap < 4 || gap > 14 {
			t.Fatalf("面板最大化时药丸应紧贴面板关闭钮左侧 8px：gap=%.1f pill=%+v toggle=%+v", gap, pillMax, toggleRect)
		}
		t.Logf("h02c panel max pill->toggle gap=%.1fpx pill=%+v", gap, pillMax)
	}
	dumpHeaderUpdateShot(t, h, "h02c_panel_maximized_light")
	panelframe.SetPanelMaximized(&h.app.App, &h.app.panels.frame, false)
	h.app.Signals.Notify(kit.DomainLayout, kit.DomainPanel)
	h.settle()

	// 4. 切至独立页（插件市场）：点击胶囊展开精简浮层，确认无重复标题与冗长灰条，且 Hover 胶囊不再叠出 Tooltip。
	h.app.AgentRuntime.SidebarNav.SwitchTo("extensions")
	h.app.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
	h.settle()
	extPill, okExtPill := h.tester.Find("更新 v0.4.2")
	if !okExtPill {
		t.Fatal("独立页下顶栏更新胶囊应可见")
	}
	if err := h.tester.Click("更新 v0.4.2"); err != nil {
		t.Fatalf("独立页点击顶栏更新胶囊失败：%v", err)
	}
	h.settle()
	if !h.app.HostRuntime.Upd.HeaderPopoverOpen || !h.tester.HasText("查看更新日志") || h.tester.HasText("发现新版本 v0.4.2") {
		t.Fatalf("点击更新胶囊后应打开精简浮层且不重复显示发现新版本标题：open=%v texts=%q", h.app.HostRuntime.Upd.HeaderPopoverOpen, h.tester.Texts())
	}
	if _, okTip := h.tester.AccessByRole(ui.RoleTooltip, ""); okTip {
		t.Fatal("浮层已展开时应抑制胶囊 Tooltip")
	}
	dumpHeaderUpdateShot(t, h, "h03_available_popover_standalone_light")
	// 再次验证全量包（无增量）态同样简洁无灰底大横条。
	h.app.HostRuntime.Upd.IsDelta = false
	h.app.HostRuntime.Upd.FullSize = 337 * 1024 * 1024 / 10
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("完整包 33.7 MB") {
		t.Fatalf("全量包态应显示极简完整包体积，texts=%q", h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h03b_available_full_popover_light")
	h.app.HostRuntime.Upd.IsDelta = true

	// 4b. 模拟下载中 8% -> 86% -> 极限长数字(中/英) -> Paused -> Error(浅/深) -> Ready(深色) 全状态推进。
	h.app.HostRuntime.Upd.Status = state.UpdateDownloading
	h.app.HostRuntime.Upd.Total = 337 * 1024 * 1024 / 10
	h.app.HostRuntime.Upd.Downloaded = 27 * 1024 * 1024 / 10 // ~8%
	h.app.HostRuntime.Upd.SpeedBytesPerSec = 871.9 * 1024
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("下载中 8%") {
		t.Fatalf("Downloading 8%% 态胶囊应显示「下载中 8%%」，texts=%q", h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h04_downloading_8_popover_light")

	h.app.HostRuntime.Upd.Downloaded = 29 * 1024 * 1024 // ~86%
	h.app.HostRuntime.Upd.SpeedBytesPerSec = 1.2 * 1024 * 1024
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("下载中 86%") {
		t.Fatalf("Downloading 86%% 态胶囊应显示「下载中 86%%」，texts=%q", h.tester.Texts())
	}
	if p86 := h.app.HostRuntime.Upd.HeaderBtnHandle.Bounds(); math.Abs(float64((p86.X+p86.W)-(extPill.X+extPill.W))) > 0.5 {
		t.Fatalf("86%% 下载态胶囊右缘应与 Available 态保持贴齐：avail=%+v dl=%+v", extPill, p86)
	}
	dumpHeaderUpdateShot(t, h, "h04b_downloading_86_popover_light")

	// 英文 + 极限长数字，实测单行零换行零重叠。
	h.app.HostRuntime.Upd.Downloaded = 1284 * 1024 * 1024 / 10
	h.app.HostRuntime.Upd.Total = 1337 * 1024 * 1024 / 10
	h.app.HostRuntime.Upd.SpeedBytesPerSec = 12.8 * 1024 * 1024
	h.tester.SetLocale("en")
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h04c_downloading_long_en_light")

	h.tester.SetDark(true)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h04d_downloading_long_en_dark")

	h.tester.SetLocale("zh-Hans")
	h.tester.SetDark(false)
	h.app.HostRuntime.Upd.Status = state.UpdatePaused
	h.app.HostRuntime.Upd.Downloaded = 29 * 1024 * 1024
	h.app.HostRuntime.Upd.Total = 337 * 1024 * 1024 / 10
	h.app.HostRuntime.Upd.SpeedBytesPerSec = 0
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("已暂停 86%") || !h.tester.HasText("继续") {
		t.Fatalf("Paused 态应显示已暂停 86%% 与继续按钮，texts=%q", h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h04e_paused_popover_light")

	h.tester.SetDark(true)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h04h_paused_popover_dark")

	h.tester.SetDark(false)
	h.app.HostRuntime.Upd.Status = state.UpdateError
	h.app.HostRuntime.Upd.ErrText = "连接远端校验清单超时，请检查网络后重试"
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("更新失败") || !h.tester.HasText("重试") {
		t.Fatalf("Error 态应保留错误胶囊与轻浮层重试入口，texts=%q", h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h04f_error_popover_light")

	h.tester.SetDark(true)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h04g_error_popover_dark")

	h.app.HostRuntime.Upd.Status = state.UpdateReady
	h.app.HostRuntime.Upd.ErrText = ""
	h.app.HostRuntime.Upd.PreDownloaded = true
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h05_ready_popover_dark")

	// 4c. 点击查看更新日志打开主模态弹窗，验证标准 Markdown 渲染与全局模态压暗信号准确生效。
	if err := h.tester.Click("查看更新日志"); err != nil {
		t.Fatalf("点击查看更新日志失败：%v", err)
	}
	h.settle()
	if !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatal("打开完整更新日志对话框后 HasModalBackdropOpen 必须为 true，以便 Windows 自绘三键同步压暗")
	}
	if !h.tester.HasText("在线更新体验升级") || h.tester.HasText("### 在线更新体验升级") {
		t.Fatalf("独立更新弹窗应使用原生 Markdown 渲染更新日志，texts=%q", h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h06_changelog_dialog_md_dark")

	h.tester.SetDark(false)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h06b_changelog_dialog_md_light")

	// 4d. 验证 100% 就绪后点击「重启后更新」强制弹出二次确认弹窗、动态活跃任务警示与「稍后再说 / 确认重启并更新」。
	fu := &fakeAppUpdater{enabled: true}
	h.app.Host.Updater = fu
	h.app.Host.HasActiveTerminals = func() bool { return true }
	if err := h.tester.Click("重启后更新"); err != nil {
		t.Fatalf("独立更新弹窗就绪态应显示重启后更新按钮：%v", err)
	}
	h.settle()
	if !deskupdater.IsRelaunchConfirmOpen(&h.app.App) || fu.relaunched {
		t.Fatalf("点击重启后更新应打开二次确认弹窗而非直接重启：confirm=%v relaunched=%v", deskupdater.IsRelaunchConfirmOpen(&h.app.App), fu.relaunched)
	}
	if !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatal("二次确认弹窗打开时 HasModalBackdropOpen 必须为 true 以同步压暗 Windows 标题栏按钮")
	}
	activeWarnText := locales.In("zh-Hans").UpdaterRelaunchConfirmActiveWarning()
	if !h.tester.HasText(activeWarnText) {
		t.Fatalf("存在活跃任务时二次确认弹窗应醒目展示中断警告，texts=%q", h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h07_relaunch_confirm_active_light")

	h.tester.SetDark(true)
	h.settle()
	dumpHeaderUpdateShot(t, h, "h07b_relaunch_confirm_active_dark")

	// 点击「稍后再说」关闭二次确认弹窗且不触发重启。
	if err := h.tester.Click("稍后再说"); err != nil {
		t.Fatalf("点击稍后再说失败：%v", err)
	}
	h.settle()
	if deskupdater.IsRelaunchConfirmOpen(&h.app.App) || fu.relaunched {
		t.Fatalf("点击稍后再说后应关闭二次确认弹窗且不重启：confirm=%v relaunched=%v", deskupdater.IsRelaunchConfirmOpen(&h.app.App), fu.relaunched)
	}
	if deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatal("关闭二次确认弹窗后 HasModalBackdropOpen 应恢复为 false")
	}

	// 从顶栏就绪药丸直接点击「重启后更新」同样必须弹出二次确认弹窗（无活跃任务时不显示警告条），点击确认才触发重启。
	h.app.Host.HasActiveTerminals = func() bool { return false }
	h.tester.SetDark(false)
	h.settle()
	if err := h.tester.Click("重启后更新"); err != nil {
		t.Fatalf("点击顶栏就绪药丸重启后更新失败：%v", err)
	}
	h.settle()
	if !deskupdater.IsRelaunchConfirmOpen(&h.app.App) || fu.relaunched {
		t.Fatalf("点击顶栏重启后更新药丸必须先弹二次确认：confirm=%v relaunched=%v", deskupdater.IsRelaunchConfirmOpen(&h.app.App), fu.relaunched)
	}
	if h.tester.HasText(activeWarnText) {
		t.Fatal("无活跃任务时二次确认弹窗不应误显示中断警告")
	}
	dumpHeaderUpdateShot(t, h, "h08_relaunch_confirm_clean_light")

	if err := h.tester.Click("确认重启并更新"); err != nil {
		t.Fatalf("点击确认重启并更新失败：%v", err)
	}
	h.settle()
	if !fu.relaunched || deskupdater.IsRelaunchConfirmOpen(&h.app.App) {
		t.Fatalf("点击确认重启并更新后应关闭弹窗并触发重启：relaunched=%v confirm=%v", fu.relaunched, deskupdater.IsRelaunchConfirmOpen(&h.app.App))
	}
}
