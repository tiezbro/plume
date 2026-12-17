package shell

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"plume/internal/app/state"
	"plume/internal/ui/atoms/action"
)

func regionPix(img *image.RGBA, r image.Rectangle) []byte {
	b := r.Intersect(img.Bounds())
	out := make([]byte, 0, b.Dx()*b.Dy()*4)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		off := img.PixOffset(b.Min.X, y)
		out = append(out, img.Pix[off:off+b.Dx()*4]...)
	}
	return out
}

func TestSettingsOverlayMotionMatchesLegacyPlume(t *testing.T) {
	h := newHarness(t)
	h.tester.SetDark(false)
	h.settle()

	// 1240x760 窗口下设置卡片为 x:[32,1208] y:[57,703]；采样上半区（含左侧导航、顶栏与外观卡片），
	// 避开底层欢迎页输入框（y:[337,442]）在失焦/归还焦点时的 180ms 边框过渡，以及左侧活动栏。
	cardRect := image.Rect(40, 62, 1200, 320)
	// 用浅色底上的深色对比：打开设置前先把主区域切为深色、再切浅色稳态前先测常规浅色弹窗在深色场景外框。
	h.tester.SetDark(true)
	h.settle()
	beforeCard := regionPix(h.tester.Image(), cardRect)
	beforeBackdropPx := h.tester.Image().RGBAAt(12, 380)

	// 1. 按 Cmd+, 打开设置：首帧轻柔起步（告别 cur=0 白顿一帧，同时严格克制 < 25% 稳态差，无硬弹）。
	h.tester.Key(ui.Cmd, ui.KeyComma)
	if !h.app.Settings.SettingsOpen {
		t.Fatal("按 Cmd+, 应打开设置弹窗")
	}
	firstCard := regionPix(h.tester.Image(), cardRect)
	firstBackdropPx := h.tester.Image().RGBAAt(12, 380)

	// 推进 40ms（200ms 入场中段）：画面应继续平滑推进，且尚未到达 200ms 稳态。
	h.tester.Advance(40 * time.Millisecond)
	h.tester.Frame()
	midCard := regionPix(h.tester.Image(), cardRect)
	h.tester.Advance(200 * time.Millisecond)
	h.tester.Frame()
	settledCard := regionPix(h.tester.Image(), cardRect)
	settledBackdropPx := h.tester.Image().RGBAAt(12, 380)

	firstDiff := imageDiffSum(beforeCard, firstCard)
	midDiff := imageDiffSum(beforeCard, midCard)
	settledDiff := imageDiffSum(beforeCard, settledCard)
	if firstDiff == 0 || firstDiff*4 >= settledDiff {
		t.Fatalf("设置弹窗首帧应轻柔起步于 (0, 25%%) 告别白顿与硬弹：first=%d settled=%d", firstDiff, settledDiff)
	}
	if firstBackdropPx == settledBackdropPx {
		t.Fatalf("磨砂遮罩首帧不应硬跳至稳态：before=%v first=%v settled=%v", beforeBackdropPx, firstBackdropPx, settledBackdropPx)
	}
	if midDiff <= firstDiff || midDiff >= settledDiff {
		t.Fatalf("打开 40ms 应位于首帧与稳态之间的平滑中段：first=%d mid=%d settled=%d", firstDiff, midDiff, settledDiff)
	}

	// 2. 稳态后按 Escape 退场：按 120ms easePlumeIn 缩隐淡出，50ms 仍在途中，150ms 后彻底卸载。
	h.tester.Key(0, ui.KeyEscape)
	if h.app.Settings.SettingsOpen {
		t.Fatal("按 Escape 应立即标记 settingsOpen=false")
	}
	h.tester.Advance(50 * time.Millisecond)
	h.tester.Frame()
	exitMidCard := regionPix(h.tester.Image(), cardRect)
	if bytes.Equal(beforeCard, exitMidCard) {
		t.Fatal("退场 50ms 时设置弹窗应仍在 120ms 淡出途中")
	}
	h.tester.Advance(100 * time.Millisecond)
	h.tester.Frame()
	if !bytes.Equal(beforeCard, regionPix(h.tester.Image(), cardRect)) {
		t.Fatal("退场 150ms 后设置弹窗应彻底消失并还原底层画面")
	}

	// 3. 入场途中打断关闭（对齐旧版 Overlay drawnNow）：直接从当前中间进度回退，不先跳到满不透明。
	h.tester.Key(ui.Cmd, ui.KeyComma)
	h.tester.Advance(32 * time.Millisecond)
	h.tester.Frame()
	beforeInterruptDiff := imageDiffSum(beforeCard, regionPix(h.tester.Image(), cardRect))
	if beforeInterruptDiff == 0 {
		t.Fatal("打开 32ms 后卡片区域应已有可见渲染差异")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Advance(24 * time.Millisecond)
	h.tester.Frame()
	afterInterruptDiff := imageDiffSum(beforeCard, regionPix(h.tester.Image(), cardRect))
	if afterInterruptDiff >= beforeInterruptDiff {
		t.Fatalf("入场途中关闭应从当前帧直接淡出而非先跳回满不透明：before=%d after=%d", beforeInterruptDiff, afterInterruptDiff)
	}
	h.tester.Advance(140 * time.Millisecond)
	h.tester.Frame()
	if !bytes.Equal(beforeCard, regionPix(h.tester.Image(), cardRect)) {
		t.Fatal("中途打断关闭后 140ms 应完全退场")
	}
}

func TestSettingsOverlayReduceMotionThreeStates(t *testing.T) {
	cardRect := image.Rect(40, 62, 1200, 320)

	// 1. 应用内 ReduceMotion="on"（系统未开启）：打开与关闭均单帧瞬时落定。
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: false})
	h.app.Prefs.ReduceMotion = "on"
	h.settle()
	beforeCard := regionPix(h.tester.Image(), cardRect)

	h.tester.Key(ui.Cmd, ui.KeyComma)
	openedCard := regionPix(h.tester.Image(), cardRect)
	if bytes.Equal(beforeCard, openedCard) {
		t.Fatal("ReduceMotion=on 时打开设置应单帧瞬间到位，不得停在 opacity=0")
	}
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	if !bytes.Equal(openedCard, regionPix(h.tester.Image(), cardRect)) {
		t.Fatal("ReduceMotion=on 时卡片首帧已落定，300ms 后卡片像素不应再变化")
	}

	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if after := regionPix(h.tester.Image(), cardRect); !bytes.Equal(beforeCard, after) {
		minX, minY, maxX, maxY, cnt := diffBounds(h.tester.Image(), cardRect, beforeCard)
		t.Fatalf("ReduceMotion=on 时关闭设置应单帧瞬时卸载：diffPixels=%d bounds=(%d,%d)-(%d,%d) hasSettings=%v",
			cnt, minX, minY, maxX, maxY, h.tester.HasText("关闭设置"))
	}

	// 2. 应用内 ReduceMotion="off"（即便系统开启了 ReduceMotion）：仍完整播放 200ms 入场动画。
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Prefs.ReduceMotion = "off"
	h.settle()
	beforeOffCard := regionPix(h.tester.Image(), cardRect)

	h.tester.Key(ui.Cmd, ui.KeyComma)
	firstOffCard := regionPix(h.tester.Image(), cardRect)
	h.tester.Advance(240 * time.Millisecond)
	h.tester.Frame()
	settledOffCard := regionPix(h.tester.Image(), cardRect)
	firstOffDiff := imageDiffSum(beforeOffCard, firstOffCard)
	settledOffDiff := imageDiffSum(beforeOffCard, settledOffCard)
	if settledOffDiff == 0 {
		t.Fatal("ReduceMotion=off 时 240ms 后应完整显示设置弹窗")
	}
	if firstOffDiff == 0 || firstOffDiff*3 >= settledOffDiff {
		t.Fatalf("ReduceMotion=off 时应忽略系统减少动态并播放 200ms 柔和入场：first=%d settled=%d", firstOffDiff, settledOffDiff)
	}
}

func TestSettingsNavDefaultAndRowSpacing(t *testing.T) {
	h := newHarness(t)
	h.app.Settings.SettingsOpen = true
	h.settle()
	if h.app.Settings.SettingsSection != state.SecGeneral || !h.tester.Focused("常规") {
		t.Fatalf("首次打开设置应选中并聚焦常规，实际章节 %q", h.app.Settings.SettingsSection)
	}
	var prev ui.Rect
	for _, label := range []string{"常规", "外观", "阅读排版", "交互动效", "流式对话", "模型设置", "默认模型"} {
		r, ok := h.tester.Find(label)
		if !ok || math.Abs(float64(r.H-32)) > 0.01 || (prev.H != 0 && math.Abs(float64(r.Y-prev.Y-prev.H-1)) > 0.01) {
			t.Fatalf("基础设置应按顺序排列，高 32、间隔 1：%s=%v，上一项=%v", label, r, prev)
		}
		prev = r
	}
}

func TestSettingsOverlayInteractionsParity(t *testing.T) {
	h := newHarness(t)
	h.tester.SetDark(false)
	h.settle()

	searchBtnRect, ok := h.tester.Find("搜索")
	if !ok {
		t.Fatal("找不到顶栏搜索按钮")
	}

	// 1. 从模型入口打开设置（打开前先聚焦消息输入框）：焦点应落在当前选中章节「模型」，关闭后应归还给输入框。
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("点击消息输入框失败：%v", err)
	}
	h.settle()
	if !h.tester.Focused("消息") {
		t.Fatal("打开设置前消息输入框应处于聚焦态")
	}
	h.app.Settings.SettingsSection = state.SecModels
	h.app.Settings.SettingsOpen = true
	h.notifyAll()
	h.settle()
	if !h.tester.Focused("模型设置") {
		t.Fatalf("打开模型设置时焦点应落在当前选中章节「模型」上，而非默认第一章")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if !h.tester.Focused("消息") {
		t.Fatal("关闭设置后焦点应自动归还给打开前聚焦的消息输入框")
	}
	// 重新打开模型设置，继续验证其余交互。
	h.app.Settings.SettingsSection = state.SecModels
	h.app.Settings.SettingsOpen = true
	h.notifyAll()
	h.settle()

	// 2. 弹窗打开时按 Cmd+, 不应误关设置（对齐旧版与原生 macOS 习惯）。
	h.tester.Key(ui.Cmd, ui.KeyComma)
	h.tester.Frame()
	if !h.app.Settings.SettingsOpen {
		t.Fatal("设置已打开时再按 Cmd+, 不应关闭设置")
	}

	// 3. 嵌套子弹窗（添加供应商）打开时按 Escape 先关子弹窗、保持设置打开；再按一次 Escape 才关设置。
	if err := h.tester.Click("添加供应商"); err != nil {
		t.Fatalf("点击添加供应商失败：%v", err)
	}
	h.settle()
	if h.app.Settings.SettingsModels.AddModal == nil {
		t.Fatal("应已打开添加供应商子弹窗")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.Settings.SettingsModels.AddModal != nil {
		t.Fatal("首次 Escape 应关闭添加供应商子弹窗")
	}
	if !h.app.Settings.SettingsOpen {
		t.Fatal("关闭子弹窗时不得把底层设置弹窗一起关掉")
	}

	// 4. 点击磨砂遮罩上覆盖在顶栏「搜索」按钮的位置：
	// 按下即关闭设置，且彻底拦截点击不穿透到底层搜索按钮。
	clickX := searchBtnRect.X + searchBtnRect.W/2
	clickY := searchBtnRect.Y + searchBtnRect.H/2
	h.tester.Press(ui.Point{X: clickX, Y: clickY}, 0)
	h.tester.Frame()
	if h.app.Settings.SettingsOpen {
		t.Fatal("在磨砂遮罩上按下（mousedown）应立即关闭设置")
	}
	h.tester.Release(ui.Point{X: clickX, Y: clickY})
	h.tester.Frame()
	if h.app.MainWindow().CmdK.Open {
		t.Fatal("点击设置磨砂遮罩关闭时不得穿透触发底层搜索按钮")
	}

	// 5. 退场 120ms 动画途中底层界面应立刻恢复可交互（不等待退场播完）。
	h.tester.Advance(32 * time.Millisecond)
	h.tester.Frame()
	if err := h.tester.Click("搜索"); err != nil {
		t.Fatalf("退场动画期间应能立即点击底层顶栏按钮：%v", err)
	}
	if !h.app.MainWindow().CmdK.Open {
		t.Fatal("退场动画期间点击底层搜索按钮应立即打开命令面板")
	}
	h.app.MainWindow().CmdK.Open = false
	h.notifyAll()
	h.settle()

	// 6. 紧凑导航断点对齐 compactWindowWidth (760px)，且窄屏打开设置自动收起侧栏抽屉。
	h.tester.Resize(780, 760)
	h.app.Settings.SettingsOpen = true
	h.notifyAll()
	h.settle()
	navWide, ok := h.tester.Find("外观")
	if !ok {
		t.Fatal("780px 宽窗口下设置导航应可见")
	}
	if navWide.W < 100 {
		t.Fatalf("780px(>=760) 窗口下设置导航应保持展开态，实际按钮宽=%.1f", navWide.W)
	}

	h.app.Settings.SettingsOpen = false
	h.notifyAll()
	h.settle()
	h.tester.Resize(700, 760)
	h.app.SidebarOpen = true
	h.notifyAll()
	h.settle()
	h.app.Settings.SettingsOpen = true
	h.notifyAll()
	h.settle()
	if h.app.SidebarOpen {
		t.Fatal("窄屏(<760)打开设置时应自动收起侧栏抽屉")
	}
	navCompact, ok := h.tester.Find("外观")
	if !ok {
		t.Fatal("700px 窄窗口下设置紧凑导航应可见")
	}
	if navCompact.W > 56 {
		t.Fatalf("700px(<760) 窄窗口下设置导航应切为 56px 紧凑图标栏，实际按钮宽=%.1f", navCompact.W)
	}

	// 7. 切换设置章节：普通模式下执行 Arc UI 微升显影并在 350ms 内完全收敛停钟；
	//    ReduceMotion="on" 模式下首帧立即到位（首帧像素与 300ms 后完全一致）。
	h.tester.Resize(1240, 760)
	h.app.Settings.SettingsSection = state.SecAppearance
	h.app.Settings.SettingsOpen = true
	h.notifyAll()
	h.settle()
	if err := h.tester.Click("常规"); err != nil {
		t.Fatalf("点击常规章节失败：%v", err)
	}
	rightPane := image.Rect(300, 120, 1180, 680)
	switchedPix0 := regionPix(h.tester.Image(), rightPane)
	for range 24 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	settledPix := regionPix(h.tester.Image(), rightPane)
	if bytes.Equal(switchedPix0, settledPix) {
		t.Fatal("普通模式下切换设置章节应呈现平滑 Arc UI 显影过渡，而非生硬瞬切")
	}
	h.tester.Advance(200 * time.Millisecond)
	h.tester.Frame()
	if !bytes.Equal(settledPix, regionPix(h.tester.Image(), rightPane)) {
		t.Fatal("切换设置章节在 384ms 后应已完全收敛，不得继续漂移")
	}

	h.app.Prefs.ReduceMotion = "on"
	h.notifyAll()
	h.settle()
	if err := h.tester.Click("外观"); err != nil {
		t.Fatalf("ReduceMotion 模式下点击外观章节失败：%v", err)
	}
	rmPix0 := regionPix(h.tester.Image(), rightPane)
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	if !bytes.Equal(rmPix0, regionPix(h.tester.Image(), rightPane)) {
		t.Fatal("ReduceMotion=on 时切换设置章节应首帧立即到位，无过渡延迟")
	}
}

func TestCmdKOverlayMatchesLegacyPlumeMotionAndFocusReturn(t *testing.T) {
	h := newHarness(t)
	h.tester.SetDark(true)
	h.settle()

	settingsBtnRect, ok := h.tester.Find("设置")
	if !ok {
		t.Fatal("找不到侧栏左下角设置按钮")
	}
	// 打开前聚焦消息输入框，验证 Cmd+K 打开后聚焦搜索框、Esc 关闭后焦点准确归还给消息输入框。
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("点击消息输入框失败：%v", err)
	}
	h.settle()
	if !h.tester.Focused("消息") {
		t.Fatal("打开 Cmd+K 前消息输入框应处于聚焦态")
	}

	// 采样命令面板上半区（避开底层欢迎页输入框在失焦/回焦时的边框过渡）。
	cmdKTopRect := image.Rect(340, 140, 900, 320)
	beforeCmdK := regionPix(h.tester.Image(), cmdKTopRect)

	// 1. 按 Cmd+K 打开：首帧轻柔起步，40ms 处于 200ms 入场中段，240ms 落定并聚焦搜索框。
	h.tester.Key(ui.Cmd, ui.KeyK)
	if !h.app.MainWindow().CmdK.Open {
		t.Fatal("按 Cmd+K 应打开命令面板")
	}
	firstCmdK := regionPix(h.tester.Image(), cmdKTopRect)
	h.tester.Advance(40 * time.Millisecond)
	h.tester.Frame()
	midCmdK := regionPix(h.tester.Image(), cmdKTopRect)
	h.tester.Advance(200 * time.Millisecond)
	h.tester.Frame()
	settledCmdK := regionPix(h.tester.Image(), cmdKTopRect)
	firstCmdKDiff := imageDiffSum(beforeCmdK, firstCmdK)
	midCmdKDiff := imageDiffSum(beforeCmdK, midCmdK)
	settledCmdKDiff := imageDiffSum(beforeCmdK, settledCmdK)
	if firstCmdKDiff == 0 || firstCmdKDiff*4 >= settledCmdKDiff {
		t.Fatalf("Cmd+K 首帧应轻柔起步于 (0, 25%%) 告别白顿与硬弹：first=%d settled=%d", firstCmdKDiff, settledCmdKDiff)
	}
	if midCmdKDiff <= firstCmdKDiff || midCmdKDiff >= settledCmdKDiff {
		t.Fatalf("Cmd+K 打开 40ms 应位于首帧与稳态之间的平滑中段：first=%d mid=%d settled=%d", firstCmdKDiff, midCmdKDiff, settledCmdKDiff)
	}
	if !h.tester.Focused("搜索会话或命令") {
		t.Fatal("打开 Cmd+K 后焦点应落在命令搜索框")
	}

	// 2. 按 Esc 关闭：按 120ms 退场，完成后彻底卸载且焦点自动归还消息输入框。
	h.tester.Key(0, ui.KeyEscape)
	if h.app.MainWindow().CmdK.Open {
		t.Fatal("按 Esc 应立即关闭 Cmd+K")
	}
	h.tester.Advance(50 * time.Millisecond)
	h.tester.Frame()
	if bytes.Equal(beforeCmdK, regionPix(h.tester.Image(), cmdKTopRect)) {
		t.Fatal("Cmd+K 退场 50ms 时应仍在 120ms 淡出途中")
	}
	h.tester.Advance(100 * time.Millisecond)
	h.tester.Frame()
	if !bytes.Equal(beforeCmdK, regionPix(h.tester.Image(), cmdKTopRect)) {
		t.Fatal("Cmd+K 退场 150ms 后应彻底卸载")
	}
	if !h.tester.Focused("消息") {
		t.Fatal("关闭 Cmd+K 后焦点应归还给打开前聚焦的消息输入框")
	}

	// 3. 点击暗幕覆盖侧栏左下角设置按钮处：按下即关闭 Cmd+K 且不穿透打开设置；退场途中底层按钮立即响应。
	h.tester.Key(ui.Cmd, ui.KeyK)
	h.settle()
	cx, cy := settingsBtnRect.X+settingsBtnRect.W/2, settingsBtnRect.Y+settingsBtnRect.H/2
	h.tester.Press(ui.Point{X: cx, Y: cy}, 0)
	h.tester.Frame()
	if h.app.MainWindow().CmdK.Open {
		t.Fatal("按下 Cmd+K 暗幕（mousedown）应立即关闭命令面板")
	}
	h.tester.Release(ui.Point{X: cx, Y: cy})
	h.tester.Frame()
	if h.app.Settings.SettingsOpen {
		t.Fatal("按下 Cmd+K 暗幕关闭时不得穿透触发底层设置按钮")
	}
	h.tester.Advance(32 * time.Millisecond)
	h.tester.Frame()
	if err := h.tester.Click("设置"); err != nil {
		t.Fatalf("Cmd+K 退场动画途中应立即可点击底层设置按钮：%v", err)
	}
	if !h.app.Settings.SettingsOpen {
		t.Fatal("Cmd+K 退场途中点击底层设置按钮应打开设置弹窗")
	}
	h.app.Settings.SettingsOpen = false
	h.notifyAll()
	h.settle()

	// 4. 应用内 ReduceMotion="on"：打开与关闭单帧瞬时落定。
	h.app.Prefs.ReduceMotion = "on"
	h.settle()
	beforeReduced := regionPix(h.tester.Image(), cmdKTopRect)
	h.tester.Key(ui.Cmd, ui.KeyK)
	if bytes.Equal(beforeReduced, regionPix(h.tester.Image(), cmdKTopRect)) {
		t.Fatal("ReduceMotion=on 时 Cmd+K 打开应单帧瞬时落定")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if !bytes.Equal(beforeReduced, regionPix(h.tester.Image(), cmdKTopRect)) {
		t.Fatal("ReduceMotion=on 时 Cmd+K 关闭应单帧瞬时卸载")
	}
}

func imageDiffSum(a, b []byte) int64 {
	n := min(len(a), len(b))
	var sum int64
	for i := 0; i < n; i++ {
		sum += int64(math.Abs(float64(int(a[i]) - int(b[i]))))
	}
	return sum
}

func diffBounds(img *image.RGBA, r image.Rectangle, before []byte) (minX, minY, maxX, maxY, cnt int) {
	b := r.Intersect(img.Bounds())
	minX, minY = b.Max.X, b.Max.Y
	idx := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			off := img.PixOffset(x, y)
			if img.Pix[off] != before[idx] || img.Pix[off+1] != before[idx+1] || img.Pix[off+2] != before[idx+2] || img.Pix[off+3] != before[idx+3] {
				cnt++
				if x < minX {
					minX = x
				}
				if y < minY {
					minY = y
				}
				if x > maxX {
					maxX = x
				}
				if y > maxY {
					maxY = y
				}
			}
			idx += 4
		}
	}
	return minX, minY, maxX, maxY, cnt
}

// TestSettingsOverlayDarkBorderUsesLineSoft 验证深色模式下设置大浮层使用 LineSoft 细边而非 LineFloat，
// 避免外框比左侧导航底色更亮而泛出一圈明显灰边（对齐旧版 controls.css 的 plume-page-surface 覆写）。
func TestSettingsOverlayDarkBorderUsesLineSoft(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.Theme = string(mygo.ThemeDark)
	h.tester.SetDark(true)
	h.app.Settings.SettingsOpen = true
	h.settle()

	img := h.tester.Image()
	b := img.Bounds()
	// 1240x760 窗口下设置卡片为 x:[32,1208] y:[57,703]，按实际图像尺寸推算像素缩放比。
	scaleX := float64(b.Dx()) / 1240.0
	scaleY := float64(b.Dy()) / 760.0
	borderX := int(math.Round(32 * scaleX))
	sidebarX := int(math.Round(38 * scaleX))
	midY := int(math.Round(380 * scaleY))

	borderPx := img.RGBAAt(borderX, midY)
	sidebarPx := img.RGBAAt(sidebarX, midY)
	// 深色下 LineSoft 与 Sidebar 底色几乎齐平（差值 <= 3），而 LineFloat 会比 Sidebar 亮出 10+ 阶。
	if int(borderPx.R)-int(sidebarPx.R) > 3 {
		t.Fatalf("深色模式下设置弹窗外框不应明显亮于左侧栏底色（疑似误用 LineFloat）：border=%v sidebar=%v", borderPx, sidebarPx)
	}
}

// TestSettingsNavLucideAnimatedHoverAndUnifiedLinearIcons 验证设置弹窗左侧导航全部静态章节均具备专属 Lucide Animated 分段微动效、
// 悬停时真实驱动左侧图标区部件动画，并可按需输出真机等效设置弹窗截图核验。
func TestSettingsNavLucideAnimatedHoverAndUnifiedLinearIcons(t *testing.T) {
	// 1. 全量校验 SettingsNavGroups 每一项图标都已注册 Lucide Animated 专属分段图层。
	for _, g := range state.SettingsNavGroups {
		for _, item := range g.Items {
			if !action.HasAnimatedLayers(item.Icon) {
				t.Fatalf("设置导航项 %q 尚未注册 Lucide Animated 专属部件级分段图层", item.ID)
			}
		}
	}

	h := newHarness(t)
	h.tester.SetDark(false)
	h.app.Settings.SettingsSection = state.SecModels
	h.app.Settings.SettingsOpen = true
	h.settle()

	if dir := os.Getenv("PLUME_SETTINGS_VISUAL_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("创建设置截图目录失败：%v", err)
		}
		saveShot := func(name string) {
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("创建截图 %s 失败：%v", name, err)
			}
			_ = png.Encode(f, h.tester.Image())
			_ = f.Close()
		}
		saveShot("01_settings_light_models_nav.png")

		// 悬停到「智能体」推进弹簧动画至峰态，记录真实悬停帧。
		if r, ok := h.tester.Find("智能体"); ok {
			h.tester.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
			h.tester.Frame()
			for range 6 {
				h.tester.Advance(30 * time.Millisecond)
				h.tester.Frame()
			}
			saveShot("02_settings_light_hover_agents.png")
		}
		h.tester.SetDark(true)
		h.settle()
		saveShot("03_settings_dark_models_nav.png")
		h.tester.SetDark(false)
		h.settle()
	}

	// 2. 真实悬停到多组代表性设置导航项，验证左侧图标槽位在动画推进期间真实产生帧间部件运动。
	// 因为新增章节后靠下导航项可能位于左侧滚动视口之外，所以悬停前先按真实滚轮将其滚动至可视区内。
	winH := float32(h.tester.Image().Bounds().Dy())
	for _, label := range []string{"外观", "交互动效", "默认模型", "智能体", "网页搜索", "索引库", "项目脚本", "工作树"} {
		r, ok := h.tester.Find(label)
		if !ok {
			t.Fatalf("设置导航中找不到 %q", label)
		}
		for range 8 {
			if r.Y+r.H <= winH-24 {
				break
			}
			h.tester.Wheel(ui.Point{X: r.X + r.W/2, Y: winH / 2}, 0, 160, false, 0)
			h.settle()
			r, ok = h.tester.Find(label)
			if !ok {
				t.Fatalf("滚动设置导航后找不到 %q", label)
			}
		}
		h.tester.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		h.tester.Frame()
		iconBox := image.Rect(int(r.X)+6, int(r.Y)+4, int(r.X)+30, int(r.Y+r.H)-4)
		first := regionPix(h.tester.Image(), iconBox)
		for range 6 {
			h.tester.Advance(30 * time.Millisecond)
			h.tester.Frame()
		}
		peak := regionPix(h.tester.Image(), iconBox)
		if bytes.Equal(first, peak) {
			t.Fatalf("设置导航项 %q 悬停后左侧图标区未观测到 Lucide Animated 部件弹簧帧变化", label)
		}
	}
}

func TestModelMenuProviderEntryClearsPreviousSettings(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.notifyAll()
	h.settle()
	if err := h.tester.Click("模型 B"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	ps := h.app.ActivePaneScope()
	h.app.Models = nil
	ps.ModelMenu.Gen++
	h.app.Settings.ColorPickerKey = "accent"
	h.app.Settings.StorageDatePickerOpen = true
	ps.SyncModelMenuSignals()
	h.notifyAll()
	h.settle()
	if err := h.tester.Click("添加供应商"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	st := &h.app.Settings
	if ps.ModelMenu.Open || !st.SettingsOpen || st.SettingsSection != state.SecModels || st.SettingsModels.AddModal == nil {
		t.Fatal("菜单未打开模型设置和添加弹窗")
	}
	if st.ColorPickerKey != "" || st.StorageDatePickerOpen {
		t.Error("上个设置页的子浮层未清理")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if !st.SettingsOpen || st.SettingsModels.AddModal != nil {
		t.Fatal("首次 Escape 应只关添加弹窗")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if st.SettingsOpen {
		t.Fatal("第二次 Escape 未关闭设置")
	}
}

func TestSettingsMotionPreviewEscapeLayeredDismiss(t *testing.T) {
	h := newHarness(t)
	h.tester.SetDark(false)
	h.app.Settings.SettingsSection = state.SecMotion
	h.app.Settings.SettingsOpen = true
	h.settle()

	if err := h.tester.Click("更多选项"); err != nil {
		t.Fatalf("打开微型工作台更多菜单失败：%v", err)
	}
	h.settle()
	if err := h.tester.Click("体验确认弹层"); err != nil {
		t.Fatalf("打开微型工作台确认卡失败：%v", err)
	}
	h.settle()
	if _, ok := h.tester.Find("局部确认浮层"); !ok {
		t.Fatal("微型工作台局部确认卡未显示")
	}
	// 验证局部确认浮层完整居中于微型工作台内部，绝不沉底或被工作台圆角裁切。
	wsRect, okWS := h.tester.Find("偏好设置")
	cardTitleRect, okTitle := h.tester.Find("局部确认浮层")
	doneRect, okDone := h.tester.Find("知道了")
	if !okWS || !okTitle || !okDone {
		t.Fatalf("确认浮层几何核验缺少节点：ws=%v title=%v done=%v", okWS, okTitle, okDone)
	}
	if cardTitleRect.Y < wsRect.Y || doneRect.Y+doneRect.H > wsRect.Y+228 {
		t.Fatalf("确认浮层垂直位置越出工作台：wsY=%.1f titleY=%.1f doneBottom=%.1f", wsRect.Y, cardTitleRect.Y, doneRect.Y+doneRect.H)
	}
	if doneRect.Y <= cardTitleRect.Y {
		t.Fatalf("确认浮层按钮未排在标题下方：titleY=%.1f doneY=%.1f", cardTitleRect.Y, doneRect.Y)
	}

	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if !h.app.Settings.SettingsOpen {
		t.Fatal("首次 Escape 误关闭了外层设置弹窗")
	}
	if _, ok := h.tester.Find("局部确认浮层"); ok {
		t.Fatal("首次 Escape 未关闭微型工作台局部确认卡")
	}

	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.Settings.SettingsOpen {
		t.Fatal("第二次 Escape 未关闭外层设置弹窗")
	}
}

func TestSettingsNavActiveHighlightTracksSectionSwitch(t *testing.T) {
	h := newHarness(t)
	h.tester.SetDark(true)
	h.app.Settings.SettingsSection = state.SecStreaming
	h.app.Settings.SettingsOpen = true
	h.settle()

	blueScore := func(label string) int {
		r, ok := h.tester.Find(label)
		if !ok {
			t.Fatalf("找不到设置导航项 %q", label)
		}
		box := image.Rect(int(r.X)+6, int(r.Y)+4, int(r.X)+30, int(r.Y+r.H)-4)
		img := h.tester.Image()
		b := box.Intersect(img.Bounds())
		score := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				px := img.RGBAAt(x, y)
				if int(px.B)-int(px.R) > 35 {
					score++
				}
			}
		}
		return score
	}

	if s := blueScore("流式对话"); s == 0 {
		t.Fatalf("初始流式对话图标应为强调蓝色，score=%d", s)
	}
	if err := h.tester.Click("交互动效"); err != nil {
		t.Fatalf("点击交互动效失败：%v", err)
	}
	h.settle()
	motionBlue := blueScore("交互动效")
	streamBlue := blueScore("流式对话")
	t.Logf("切至交互动效后: sec=%s sig=%s motionBlue=%d streamBlue=%d", h.app.Settings.SettingsSection, h.app.SettingsSignals().Section.Peek(), motionBlue, streamBlue)
	if motionBlue == 0 || streamBlue > 0 {
		t.Fatalf("切至交互动效后左侧导航选中态未同步: motionBlue=%d streamBlue=%d", motionBlue, streamBlue)
	}
}
