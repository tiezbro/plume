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

	// 2. 注入 Available 更新（含完整双语标准 Markdown 日志）：顶栏右上角应渲染克制主题色胶囊，且位于右侧面板开关按钮左侧零重叠。
	h.app.Host.Upd = state.UpdateState{
		Status:       state.UpdateAvailable,
		Version:      "0.4.2",
		Notes:        "<!-- lang:zh-Hans -->\n### 在线更新体验升级\n- **顶栏实时进度浮层**：下载中显示 `42%` 与进度底槽，鼠标悬停即刻预览。\n- **安全二次确认**：就绪后统一「重启后更新」，保护进行中的对话与终端。\n<!-- lang:en -->\n### Update Upgrades\n- **Live hover progress**: Compact `42%` pill with hover bridge.\n- **Safe confirmation**: Unified Restart to Update dialog.",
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

	// 2b. Hover Bridge 与抑制重复 Tooltip 实测：
	// - Hover 移入胶囊应零坐标抖动、立刻展开轻浮层，并抑制重复 Tooltip；
	// - 穿缝移入浮层保持展开不闪关；
	// - 同时移出胶囊与浮层后约 220ms 自动收起；
	// - Hover 展开态下点击胶囊升级为 Pinned 固定展开，移出鼠标后保持打开。
	h.tester.MoveTo(ui.Point{X: pillRect.X + pillRect.W/2, Y: pillRect.Y + pillRect.H/2})
	for range 8 {
		h.tester.Advance(100 * time.Millisecond)
		h.tester.Frame()
	}
	hoverRect, okHover := h.tester.Find("更新 v0.4.2")
	if !okHover || math.Abs(float64(hoverRect.X-pillRect.X)) > 0.5 || math.Abs(float64(hoverRect.W-pillRect.W)) > 0.5 {
		t.Fatalf("顶栏更新胶囊 Hover 时不得发生坐标或宽度抖动：rest=%+v hover=%+v", pillRect, hoverRect)
	}
	if !deskupdater.IsHeaderUpdatePopoverOpen(&h.app.App) || !h.tester.HasText("发现新版本 v0.4.2") {
		t.Fatalf("Hover 顶栏更新胶囊应自动展开轻浮层，open=%v texts=%q", deskupdater.IsHeaderUpdatePopoverOpen(&h.app.App), h.tester.Texts())
	}
	if _, okTip := h.tester.AccessByRole(ui.RoleTooltip, ""); okTip {
		t.Fatal("轻浮层已展开时应抑制顶栏更新胶囊的重复 Tooltip")
	}
	dumpHeaderUpdateShot(t, h, "h01b_available_hover_popover_light")

	// 模拟鼠标离开胶囊穿过呼吸缝（80ms 内）进入轻浮层，浮层应保活不闪关。
	popRect, okPop := h.tester.Find("发现新版本 v0.4.2")
	if !okPop {
		t.Fatal("应能定位已展开轻浮层内容区域")
	}
	h.tester.MoveTo(ui.Point{X: pillRect.X + pillRect.W/2, Y: pillRect.Y + pillRect.H + 3})
	h.tester.Advance(80 * time.Millisecond)
	h.tester.Frame()
	if !deskupdater.IsHeaderUpdatePopoverOpen(&h.app.App) {
		t.Fatal("鼠标穿缝 80ms 内 Hover Bridge 应保持轻浮层展开不得闪关")
	}
	h.tester.MoveTo(ui.Point{X: popRect.X + popRect.W/2, Y: popRect.Y + popRect.H/2})
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	if !deskupdater.IsHeaderUpdatePopoverOpen(&h.app.App) {
		t.Fatal("鼠标进入轻浮层后应持续保活不关闭")
	}

	// 移出至空白区：100ms 内宽限保持，超过 220ms 后自动收起。
	h.tester.MoveTo(ui.Point{X: 300, Y: 300})
	h.tester.Advance(100 * time.Millisecond)
	h.tester.Frame()
	if !deskupdater.IsHeaderUpdatePopoverOpen(&h.app.App) {
		t.Fatal("离开浮层仅 100ms 时应在 220ms Hover Bridge 宽限期内保持打开")
	}
	h.tester.Advance(160 * time.Millisecond)
	h.tester.Frame()
	if deskupdater.IsHeaderUpdatePopoverOpen(&h.app.App) {
		t.Fatal("离开胶囊与浮层超过 220ms 后 Hover 预览浮层应自动收起")
	}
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

	// 4. 切至独立页（插件市场）：无面板切换钮时胶囊贴右自然落位；先 Hover 展开再点击胶囊，验证平滑升级为 Pinned 固定态。
	h.app.AgentRuntime.SidebarNav.SwitchTo("extensions")
	h.app.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
	h.settle()
	extPill, okExtPill := h.tester.Find("更新 v0.4.2")
	if !okExtPill {
		t.Fatal("独立页下顶栏更新胶囊应可见")
	}
	h.tester.MoveTo(ui.Point{X: extPill.X + extPill.W/2, Y: extPill.Y + extPill.H/2})
	h.settle()
	if err := h.tester.Click("更新 v0.4.2"); err != nil {
		t.Fatalf("Hover 展开态下点击顶栏更新胶囊升级固定态失败：%v", err)
	}
	h.settle()
	h.tester.MoveTo(ui.Point{X: 300, Y: 300})
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	if !h.app.Host.Upd.HeaderPopoverOpen || !h.tester.HasText("查看更新日志") {
		t.Fatalf("点击更新胶囊后应固定展开轻盈进度浮层，移走鼠标不得关闭：open=%v texts=%q", h.app.Host.Upd.HeaderPopoverOpen, h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h03_available_popover_standalone_light")

	// 4b. 模拟下载中 0% -> 42% -> 75% -> Paused -> Error(浅/深) -> Ready(深色) 全状态推进。
	h.app.Host.Upd.Status = state.UpdateDownloading
	h.app.Host.Upd.Downloaded = 0
	h.app.Host.Upd.Total = 3800 * 1024
	h.app.Host.Upd.SpeedBytesPerSec = 0
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("0%") {
		t.Fatalf("Downloading 0%% 态胶囊应显示紧凑百分比 0%%，texts=%q", h.tester.Texts())
	}

	h.app.Host.Upd.Downloaded = 1596 * 1024 // 42%
	h.app.Host.Upd.SpeedBytesPerSec = 1400 * 1024
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("42%") {
		t.Fatalf("Downloading 42%% 态胶囊应显示 42%%，texts=%q", h.tester.Texts())
	}
	dumpHeaderUpdateShot(t, h, "h04_downloading_42_popover_light")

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
