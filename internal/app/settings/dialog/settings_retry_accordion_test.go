package dialog_test

import (
	"bytes"
	"image"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

func retryChevronRect(rowRect ui.Rect) image.Rectangle {
	// 箭头位于标题行左内边距 16px 处、垂直居中，取覆盖图标的紧凑采样框。
	x0 := int(rowRect.X) + 12
	y0 := int(rowRect.Y + rowRect.H/2 - 10)
	return image.Rect(x0, y0, x0+22, y0+20)
}

func TestSettingsRetryAccordionSmoothExpandCollapseAndSwitch(t *testing.T) {
	h := newSettingsHarness(t)
	h.tester.SetDark(false)
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.app.Settings.RetryOpenKind = ""
	h.settle()

	// 滚动常规页，使「请求重试」整张卡片完整落在可见视口内。
	kit.EnsureScroll(&h.app.Settings.SettingsScroll).ScrollTo(0, 640)
	h.settle()

	netBefore, ok := h.tester.Find("网络中断")
	if !ok {
		t.Fatalf("找不到「网络中断」行，画面上是 %q", h.tester.Texts())
	}
	upBefore, ok := h.tester.Find("上游故障")
	if !ok {
		t.Fatalf("找不到「上游故障」行，画面上是 %q", h.tester.Texts())
	}
	t.Logf("initial: net=%+v up=%+v", netBefore, upBefore)

	// 1. 悬停「网络中断」行：按 Electron Disclosure 约定不铺整条灰底色，但箭头变深。
	bgSampleX := int(netBefore.X + netBefore.W*0.55)
	bgSampleY := int(netBefore.Y + 6)
	bgBefore := h.tester.Image().RGBAAt(bgSampleX, bgSampleY)
	chevRect := retryChevronRect(netBefore)
	chevBeforeHover := regionPix(h.tester.Image(), chevRect)

	// MyGo 1.0 的 Tester.Advance(d) 末尾会调用一次 Frame()（时钟再 +16ms），扣除一帧时长确保采样点精确落在目标毫秒。
	advanceBy := func(d time.Duration) {
		const frameStep = 16 * time.Millisecond
		if d > frameStep {
			h.tester.Advance(d - frameStep)
			return
		}
		h.tester.Frame()
	}

	h.tester.MoveTo(ui.Point{X: netBefore.X + netBefore.W*0.5, Y: netBefore.Y + netBefore.H/2})
	advanceBy(180 * time.Millisecond)
	bgHover := h.tester.Image().RGBAAt(bgSampleX, bgSampleY)
	chevAfterHover := regionPix(h.tester.Image(), chevRect)
	if bgHover != bgBefore {
		t.Fatalf("悬停标题行不应铺底色，对齐 Electron Disclosure：before=%v hover=%v", bgBefore, bgHover)
	}
	if bytes.Equal(chevBeforeHover, chevAfterHover) {
		t.Fatal("悬停标题行时折叠箭头应有可见的变深反馈")
	}

	// 移走鼠标恢复静息态。
	h.tester.MoveTo(ui.Point{X: 10, Y: 10})
	advanceBy(180 * time.Millisecond)

	// 2. 点击「网络中断」展开：先收集帧序列，核对兄弟行「上游故障」逐帧平滑下移且箭头平滑旋转。
	chevClosed := regionPix(h.tester.Image(), chevRect)
	if err := h.tester.Click("网络中断"); err != nil {
		t.Fatalf("点击「网络中断」失败：%v", err)
	}
	upAt0, ok := h.tester.Find("上游故障")
	if !ok {
		t.Fatal("展开首帧找不到「上游故障」")
	}
	advanceBy(45 * time.Millisecond)
	upAt45, _ := h.tester.Find("上游故障")
	chevAt45 := regionPix(h.tester.Image(), chevRect)

	advanceBy(65 * time.Millisecond)
	upAt110, _ := h.tester.Find("上游故障")

	advanceBy(260 * time.Millisecond)
	upSettled, _ := h.tester.Find("上游故障")
	chevOpen := regionPix(h.tester.Image(), chevRect)
	t.Logf("expand upstream Y: before=%.1f t0=%.1f t45=%.1f t110=%.1f settled=%.1f",
		upBefore.Y, upAt0.Y, upAt45.Y, upAt110.Y, upSettled.Y)

	deltaOpen := upSettled.Y - upBefore.Y
	if deltaOpen < 60 {
		t.Fatalf("「网络中断」完全展开后下方兄弟行应下移至少 60px，实际=%.1f", deltaOpen)
	}
	if upAt0.Y-upBefore.Y > deltaOpen*0.35 {
		t.Fatalf("展开首帧兄弟行不应瞬间跳到终态：before=%.1f t0=%.1f settled=%.1f", upBefore.Y, upAt0.Y, upSettled.Y)
	}
	if !(upAt45.Y > upBefore.Y+2 && upAt45.Y < upSettled.Y-4) {
		t.Fatalf("展开 45ms 时兄弟行应位于平滑过渡中段：before=%.1f t45=%.1f settled=%.1f", upBefore.Y, upAt45.Y, upSettled.Y)
	}
	if !(upAt110.Y > upAt45.Y+1 && upAt110.Y < upSettled.Y-1) {
		t.Fatalf("展开 110ms 时兄弟行应继续平滑推进：t45=%.1f t110=%.1f settled=%.1f", upAt45.Y, upAt110.Y, upSettled.Y)
	}
	if bytes.Equal(chevAt45, chevClosed) || bytes.Equal(chevAt45, chevOpen) {
		t.Fatal("展开 45ms 时折叠箭头应处于 0°→90° 旋转途中，而非瞬间硬切图标")
	}

	// 3. 手风琴互斥切换：点击「上游故障」，原展开的「网络中断」应平滑回缩而非首帧瞬塌。
	if err := h.tester.Click("上游故障"); err != nil {
		t.Fatalf("点击「上游故障」切换失败：%v", err)
	}
	upSwitch0, _ := h.tester.Find("上游故障")
	advanceBy(55 * time.Millisecond)
	upSwitch55, _ := h.tester.Find("上游故障")
	advanceBy(320 * time.Millisecond)
	upSwitchSettled, _ := h.tester.Find("上游故障")
	t.Logf("switch upstream Y: open=%.1f t0=%.1f t55=%.1f settled=%.1f",
		upSettled.Y, upSwitch0.Y, upSwitch55.Y, upSwitchSettled.Y)

	if math.Abs(float64(upSwitch0.Y-upBefore.Y)) < 10 {
		t.Fatalf("互斥切换首帧原展开区不应瞬间归零：t0=%.1f closedY=%.1f openY=%.1f", upSwitch0.Y, upBefore.Y, upSettled.Y)
	}
	if !(upSwitch55.Y < upSettled.Y-4 && upSwitch55.Y > upBefore.Y+4) {
		t.Fatalf("互斥切换 55ms 时原展开区应在平滑收起中段：t55=%.1f closedY=%.1f openY=%.1f", upSwitch55.Y, upBefore.Y, upSettled.Y)
	}
	if math.Abs(float64(upSwitchSettled.Y-upBefore.Y)) > 1 {
		t.Fatalf("切换落定后「上游故障」应回到初始纵坐标：got=%.1f want=%.1f", upSwitchSettled.Y, upBefore.Y)
	}

	// 4. 再次点击「上游故障」收起：收起途中内容区应仍有可见高度且内部字段不可点击，落定后卸载。
	if !h.tester.HasText("间隔方式") {
		t.Fatal("「上游故障」展开落定后应显示「间隔方式」")
	}
	if err := h.tester.Click("上游故障"); err != nil {
		t.Fatalf("点击收起「上游故障」失败：%v", err)
	}
	advanceBy(55 * time.Millisecond)
	if !h.tester.HasText("间隔方式") {
		t.Fatal("收起 55ms 时「上游故障」内容区不应瞬间被卸载裁没")
	}
	// 收起途中不应响应内部控件点击。
	wasUnlimited := h.app.Prefs.ResolvedRetryPolicy().Upstream.Retries == nil
	_ = h.tester.Click("不限")
	h.tester.Frame()
	if (h.app.Prefs.ResolvedRetryPolicy().Upstream.Retries == nil) != wasUnlimited {
		t.Fatal("收起动画途中内部开关不应接受点击输入")
	}
	advanceBy(320 * time.Millisecond)
	if h.tester.HasText("间隔方式") {
		t.Fatal("收起 375ms 后「上游故障」内容区应彻底卸载")
	}

	// 5. 展开中途立即反向点击：从当前中间高度平滑折返，无先跳满再回弹。
	if err := h.tester.Click("网络中断"); err != nil {
		t.Fatalf("再次展开「网络中断」失败：%v", err)
	}
	advanceBy(50 * time.Millisecond)
	upMidOpen, _ := h.tester.Find("上游故障")
	if err := h.tester.Click("网络中断"); err != nil {
		t.Fatalf("展开中途反点「网络中断」失败：%v", err)
	}
	upRev0, _ := h.tester.Find("上游故障")
	advanceBy(40 * time.Millisecond)
	upRev40, _ := h.tester.Find("上游故障")
	// MyGo 1.0 Click() 结束后会推进 1 帧（16ms）：反向收起应从当前中间高度平滑开始回落（既不先跳满，也不瞬间塌回关闭位）。
	midDelta := upMidOpen.Y - upBefore.Y
	if upRev0.Y > upMidOpen.Y+1.5 || upMidOpen.Y-upRev0.Y > midDelta*0.35 || upRev0.Y <= upBefore.Y+10 {
		t.Fatalf("中途反向收起首帧应衔接当前高度并平滑开始回落：closed=%.1f mid=%.1f rev0=%.1f", upBefore.Y, upMidOpen.Y, upRev0.Y)
	}
	if !(upRev40.Y < upRev0.Y-2 && upRev40.Y > upBefore.Y+1) {
		t.Fatalf("中途反向收起 40ms 应继续平滑回落：rev0=%.1f rev40=%.1f closed=%.1f", upRev0.Y, upRev40.Y, upBefore.Y)
	}
	advanceBy(320 * time.Millisecond)
	upRevFinal, _ := h.tester.Find("上游故障")
	if math.Abs(float64(upRevFinal.Y-upBefore.Y)) > 0.5 {
		t.Fatalf("中途反向收起落定后应回到原位：got=%.1f want=%.1f", upRevFinal.Y, upBefore.Y)
	}
	assertCleanDialogTestSignals(t, h.tester)
}

func TestSettingsRetryAccordionReduceMotionThreeStates(t *testing.T) {
	// 1. 应用内 ReduceMotion="on"：展开与收起单帧立刻到位。
	h := newSettingsHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: false})
	h.app.Prefs.ReduceMotion = "on"
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.app.Settings.RetryOpenKind = ""
	h.settle()
	kit.EnsureScroll(&h.app.Settings.SettingsScroll).ScrollTo(0, 560)
	h.settle()

	upBefore, ok := h.tester.Find("上游故障")
	if !ok {
		t.Fatal("找不到「上游故障」")
	}
	if err := h.tester.Click("网络中断"); err != nil {
		t.Fatalf("点击「网络中断」失败：%v", err)
	}
	upImmediate, _ := h.tester.Find("上游故障")
	if upImmediate.Y-upBefore.Y < 60 {
		t.Fatalf("ReduceMotion=on 时展开应单帧到位：before=%.1f immediate=%.1f", upBefore.Y, upImmediate.Y)
	}
	if err := h.tester.Click("网络中断"); err != nil {
		t.Fatalf("点击收起「网络中断」失败：%v", err)
	}
	upClosed, _ := h.tester.Find("上游故障")
	if math.Abs(float64(upClosed.Y-upBefore.Y)) > 1 {
		t.Fatalf("ReduceMotion=on 时收起应单帧回到原位：before=%.1f closed=%.1f", upBefore.Y, upClosed.Y)
	}

	// 2. 应用内 ReduceMotion="off" 且系统开启 ReduceMotion：仍完整播放平滑过渡。
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Prefs.ReduceMotion = "off"
	h.app.Signals.Notify(kit.DomainSettings, kit.DomainTheme)
	h.settle()
	kit.EnsureScroll(&h.app.Settings.SettingsScroll).ScrollTo(0, 560)
	h.settle()
	if err := h.tester.Click("网络中断"); err != nil {
		t.Fatalf("ReduceMotion=off 点击「网络中断」失败：%v", err)
	}
	h.tester.Advance(45 * time.Millisecond)
	h.tester.Frame()
	upOff45, _ := h.tester.Find("上游故障")
	h.tester.Advance(320 * time.Millisecond)
	h.tester.Frame()
	upOffSettled, _ := h.tester.Find("上游故障")
	if !(upOff45.Y > upBefore.Y+2 && upOff45.Y < upOffSettled.Y-4) {
		t.Fatalf("ReduceMotion=off 应覆盖系统减少动态并播放平滑展开：before=%.1f t45=%.1f settled=%.1f",
			upBefore.Y, upOff45.Y, upOffSettled.Y)
	}
	assertCleanDialogTestSignals(t, h.tester)
}
