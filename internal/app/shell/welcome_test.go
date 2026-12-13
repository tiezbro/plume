package shell

import (
	"image/color"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"
	chatcomposer "plume/internal/app/chat/composer"
	chatrun "plume/internal/app/chat/running"
	shellbuiltin "plume/internal/app/shell/builtin"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
)

func TestWelcomeGreetingPromptLocalizedByTimeOfDay(t *testing.T) {
	zh := locales.In("zh-Hans")
	en := locales.In("en")
	morning := time.Date(2026, 11, 30, 8, 15, 0, 0, time.Local)
	evening := time.Date(2026, 11, 30, 21, 15, 0, 0, time.Local)

	if got := chatrun.GreetingFor(zh, "Kittors", morning); got != "早上好 Kittors，今天想做点什么？" {
		t.Fatalf("中文早晨欢迎文案不符：got=%q", got)
	}
	if got := chatrun.GreetingFor(zh, "", evening); got != "晚上好，今天想做点什么？" {
		t.Fatalf("中文无名晚上欢迎文案不符：got=%q", got)
	}
	if got := chatrun.GreetingFor(en, "Kittors", morning); got != "Good morning Kittors, what should we build today?" {
		t.Fatalf("英文早晨欢迎文案不符：got=%q", got)
	}
	if got := chatrun.GreetingFor(en, "", evening); got != "Good evening, what should we build today?" {
		t.Fatalf("英文无名晚上欢迎文案不符：got=%q", got)
	}

	gMorning := chatrun.Greeting(morning)
	gEvening := chatrun.Greeting(evening)
	if gMorning == gEvening {
		t.Fatalf("欢迎文案应结合本机时段变化：morning=%q evening=%q", gMorning, gEvening)
	}
	if !strings.Contains(gMorning, "早上好") || !strings.Contains(gMorning, "今天想做点什么？") {
		t.Fatalf("早晨中文欢迎文案应结合时段与引导语：got=%q", gMorning)
	}
	if !strings.Contains(gEvening, "晚上好") || !strings.Contains(gEvening, "今天想做点什么？") {
		t.Fatalf("晚上中文欢迎文案应结合时段与引导语：got=%q", gEvening)
	}
}

func TestWelcomeMinimalLayoutLogoAndBottomComposer(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.settle()

	// 已移除旧副标题、4 个快捷建议按钮、输入框顶部「聊天」条与底栏「计划」按钮。
	for _, removed := range []string{
		"想聊点什么？",
		"先在设置 › 模型里把 Plume 接到 Magpie",
		"理解代码",
		"开发功能",
		"审查改动",
		"报错修复",
		"计划",
	} {
		if h.tester.HasText(removed) {
			t.Fatalf("欢迎页不应再展示已移除元素 %q，画面上是 %q", removed, h.tester.Texts())
		}
	}
	if _, ok := h.tester.Find("项目：聊天"); ok {
		t.Fatal("极简单层输入框不应再渲染顶部「项目：聊天」工作区条")
	}

	// 欢迎页顶行不显示「新对话」标题；侧栏里的「新对话」按钮位于 40px 顶行下方。
	newChatBtn, ok := h.tester.Find("新对话")
	if !ok {
		t.Fatal("找不到侧栏新对话按钮")
	}
	if newChatBtn.Y < kit.MainToolbarHeight {
		t.Fatalf("欢迎页顶行不应显示「新对话」标题，命中的 rect=%v", newChatBtn)
	}

	// 居中柔灰渐变 Plume Logo + 单行问候语 + 紧随下方的极简单层垂直居中输入框。
	logoRect, ok := h.tester.Find("Plume Logo")
	if !ok {
		t.Fatalf("找不到欢迎页居中 Plume Logo，画面上是 %q", h.tester.Texts())
	}
	if math.Abs(float64(logoRect.W-70)) > 0.5 || math.Abs(float64(logoRect.H-70)) > 0.5 {
		t.Fatalf("常规窗口下欢迎页 Logo 应为 70×70，实际 %+v", logoRect)
	}
	greetRect, ok := h.tester.Find(chatrun.Greeting(h.now()))
	if !ok {
		t.Fatal("找不到欢迎页问候语")
	}
	inputRect, ok := h.tester.Find("消息")
	if !ok {
		t.Fatal("找不到输入框")
	}

	paneLeft := kit.RailWidth + kit.SidebarDefaultWidth
	paneRight := float32(1240) - kit.CardInset
	paneCenter := (paneLeft + paneRight) / 2

	if math.Abs(float64((logoRect.X+logoRect.W/2)-paneCenter)) > 3 {
		t.Fatalf("欢迎页 Logo 应在对话区水平居中：paneCenter=%.1f logo=%+v", paneCenter, logoRect)
	}
	if math.Abs(float64((greetRect.X+greetRect.W/2)-paneCenter)) > 4 {
		t.Fatalf("欢迎页问候语应在对话区水平居中：paneCenter=%.1f greet=%+v", paneCenter, greetRect)
	}
	if greetRect.Y <= logoRect.Y+logoRect.H {
		t.Fatalf("问候语应位于 Logo 下方：logo=%+v greet=%+v", logoRect, greetRect)
	}
	// 输入框紧跟问候语下方一起光学垂直居中（而非停在舞台底边），上下均保留显著画布留白。
	if gap := inputRect.Y - (greetRect.Y + greetRect.H); gap < 16 || gap > 64 {
		t.Fatalf("欢迎页输入框应紧随问候语下方垂直居中（间距 16~64px）：gap=%.1f greet=%+v input=%+v", gap, greetRect, inputRect)
	}
	if inputRect.Y > 520 {
		t.Fatalf("欢迎页输入框应处于垂直居中位置而非贴底：input=%+v", inputRect)
	}
	// 输入框外层托盘宽 kit.WelcomeMaxWidth（含 1px 描边 + 4px 同心内边距 + 内卡 1px 描边）。
	if inputRect.W > kit.WelcomeMaxWidth || inputRect.W < kit.WelcomeMaxWidth-16 {
		t.Fatalf("常规窗口下欢迎页输入框宽度应贴合 %v 同心内嵌卡片，实际 %+v", kit.WelcomeMaxWidth, inputRect)
	}
	if math.Abs(float64((inputRect.X+inputRect.W/2)-paneCenter)) > 3 {
		t.Fatalf("欢迎页输入框应在对话区水平居中：paneCenter=%.1f input=%+v", paneCenter, inputRect)
	}
	// 空态输入框采用单行扁平高度（约 20px），避免留出多余的空白行；多行输入时再自适应撑高。
	if inputRect.H < 18 || inputRect.H > 26 {
		t.Fatalf("空态输入框应保持单行扁平高度（18~26px），实际 %+v", inputRect)
	}

	// 浅色与深色模式下，Logo 区域均能渲染出柔和非背景像素（证明双主题柔灰渐变位图生效）。
	checkLogoRendered := func(dark bool) {
		t.Helper()
		h.tester.SetDark(dark)
		h.settle()
		img := h.tester.Image()
		bg := img.RGBAAt(int(paneLeft+24), int(kit.MainToolbarHeight+24))
		diff := 0
		for y := int(logoRect.Y); y < int(logoRect.Y+logoRect.H); y += 2 {
			for x := int(logoRect.X); x < int(logoRect.X+logoRect.W); x += 2 {
				if colorDiff(img.RGBAAt(x, y), bg) > 12 {
					diff++
				}
			}
		}
		if diff < 30 {
			t.Fatalf("dark=%v 时居中 Plume Logo 未有效绘出（异色采样点=%d，rect=%+v，底色=%v）", dark, diff, logoRect, bg)
		}
	}
	checkLogoRendered(false)
	checkLogoRendered(true)

	// 底部工具栏布局：模型选择按钮在左侧（紧跟 + 按钮），权限与正圆形 30×30 发送按钮在右侧。
	attachBtn, ok := h.tester.Find("添加附件")
	if !ok {
		t.Fatal("找不到左侧附件按钮")
	}
	modelBtn, ok := h.tester.Find("模型 B")
	if !ok {
		t.Fatal("找不到模型选择按钮")
	}
	permBtn, ok := h.tester.Find("权限模式：帮我批准")
	if !ok {
		t.Fatalf("找不到右侧权限选择按钮，画面上是 %q", h.tester.Texts())
	}
	sendBtn, ok := h.tester.Find("发送")
	if !ok {
		t.Fatal("找不到发送按钮")
	}
	if modelBtn.X <= attachBtn.X || modelBtn.X+modelBtn.W >= permBtn.X {
		t.Fatalf("模型选择按钮应位于 + 按钮右侧、权限按钮左侧：attach=%+v model=%+v perm=%+v", attachBtn, modelBtn, permBtn)
	}
	if permBtn.X+permBtn.W >= sendBtn.X || sendBtn.X < inputRect.X+inputRect.W-60 {
		t.Fatalf("权限与发送按钮应位于输入框底栏右端：perm=%+v send=%+v input=%+v", permBtn, sendBtn, inputRect)
	}
	if sendBtn.W != chatcomposer.ComposerSendButtonSize || sendBtn.H != chatcomposer.ComposerSendButtonSize {
		t.Fatalf("正圆发送按钮尺寸应为 %.0f×%.0f，实际 %+v", chatcomposer.ComposerSendButtonSize, chatcomposer.ComposerSendButtonSize, sendBtn)
	}
	// 内嵌白卡从输入区顶到发送按钮底总跨度应落在舒适扁平区间（54~72px，既不局促也不臃肿）。
	if span := (sendBtn.Y + sendBtn.H) - inputRect.Y; span < 54 || span > 72 {
		t.Fatalf("空态输入框输入区到发送按钮底部垂直跨度不在舒适区间（54~72px）：span=%.1f input=%+v send=%+v", span, inputRect, sendBtn)
	}

	// 多行输入应平滑撑高输入框，清空后回弹恢复单行扁平高度。
	h.app.Composer.Input = "第一行内容\n第二行内容\n第三行内容"
	h.notifyAll()
	h.settle()
	grownInput, ok := h.tester.Find("消息")
	if !ok || grownInput.H <= inputRect.H+20 {
		t.Fatalf("输入多行内容后输入框应自适应增高：empty=%+v grown=%+v", inputRect, grownInput)
	}
	h.app.Composer.Input = ""
	h.notifyAll()
	h.settle()
	restoredInput, ok := h.tester.Find("消息")
	if !ok || math.Abs(float64(restoredInput.H-inputRect.H)) > 1 {
		t.Fatalf("清空内容后输入框应恢复单行扁平高度：empty=%+v restored=%+v", inputRect, restoredInput)
	}

	// 窄窗（compact < 760px）：Logo 与问候语同步缩档且输入框不溢出窗口右缘。
	h.tester.SetDark(false)
	h.tester.Key(ui.Cmd, ui.KeyB)
	h.tester.Resize(640, 620)
	h.settle()
	compactLogo, ok := h.tester.Find("Plume Logo")
	if !ok || math.Abs(float64(compactLogo.W-56)) > 0.5 || math.Abs(float64(compactLogo.H-56)) > 0.5 {
		t.Fatalf("compact 档 Logo 应缩至 56×56，实际 ok=%v rect=%+v", ok, compactLogo)
	}
	compactGreet, ok := h.tester.Find(chatrun.Greeting(h.now()))
	if !ok {
		t.Fatal("窄窗下找不到问候语")
	}
	if compactGreet.H >= greetRect.H {
		t.Fatalf("compact 档问候字号应小于常规档：regularH=%.1f compactH=%.1f", greetRect.H, compactGreet.H)
	}
	compactSend, ok := h.tester.Find("发送")
	if !ok || compactSend.X+compactSend.W > 640-kit.CardInset {
		t.Fatalf("窄窗下发送按钮不应溢出窗口右缘：ok=%v rect=%+v", ok, compactSend)
	}
}

func TestWelcomeSendAndReturnToNewChat(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.app.Prefs.ReduceMotion = "off"
	h.settle()

	centeredInput, ok := h.tester.Find("消息")
	if !ok || centeredInput.Y > 520 {
		t.Fatalf("发送前欢迎页输入框应处于垂直居中位置：ok=%v rect=%+v", ok, centeredInput)
	}

	// 输入草稿并按回车发出：触发非线性 FLIP 弹簧飞落动画从中央飞到底部，进入对话并显示顶行标题。
	h.tester.Type("你好 Plume")
	h.tester.Key(0, ui.KeyEnter)
	h.tester.Frame()
	if !h.app.Composer.ComposerFlightActive || h.app.Composer.ComposerFlightDeltaY >= -80 {
		t.Fatalf("欢迎页发送消息首帧应激活大跨度非线性飞落动画：active=%v deltaY=%.1f",
			h.app.Composer.ComposerFlightActive, h.app.Composer.ComposerFlightDeltaY)
	}
	h.tester.Advance(120 * time.Millisecond)
	h.tester.Frame()
	if !h.app.Composer.ComposerFlightActive {
		t.Fatal("飞落 120ms 时应仍处于 380ms 非线性弹簧行程中")
	}
	h.tester.Advance(320 * time.Millisecond)
	h.tester.Frame()
	if h.app.Composer.ComposerFlightActive {
		t.Fatal("超过 380ms 飞行时长后应精准落定并结束飞行状态")
	}

	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })
	close(h.model.next)
	h.applyUntil("回复答完", func() bool { return h.app.CurrentView().Cancel == nil })
	h.applyUntil("侧栏拿到标题", func() bool { return len(h.app.Sessions) == 1 })
	if !h.app.sessions.HasActiveChatTitle() {
		t.Fatal("进入会话后顶行应显示标题")
	}
	dockedInput, ok := h.tester.Find("消息")
	if !ok || dockedInput.Y <= centeredInput.Y+120 {
		t.Fatalf("发送进入对话后输入框应停靠在底部：centered=%+v docked=%+v", centeredInput, dockedInput)
	}

	// 再按 Cmd+N 回到欢迎页并恢复居中 Logo、问候语与居中输入框。
	h.tester.Key(ui.Cmd, ui.KeyN)
	h.settle()
	if h.app.sessions.HasActiveChatTitle() {
		t.Fatal("Cmd+N 回到欢迎页后顶行不应显示标题")
	}
	if _, ok := h.tester.Find("Plume Logo"); !ok {
		t.Fatalf("回到欢迎页后应重新显示居中 Plume Logo，画面上是 %q", h.tester.Texts())
	}
	if !h.tester.HasText(chatrun.Greeting(h.now())) {
		t.Fatalf("回到欢迎页后应重新显示问候语，画面上是 %q", h.tester.Texts())
	}
	recenteredInput, ok := h.tester.Find("消息")
	if !ok || recenteredInput.Y > 520 {
		t.Fatalf("回到欢迎页后输入框应恢复垂直居中：ok=%v rect=%+v", ok, recenteredInput)
	}
}

func TestWelcomeScrollAndReduceMotion(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	// 很矮的窗口 + 多行草稿：欢迎页可滚动，滚到底部发送按钮完整可见。
	h.tester.Resize(1000, 320)
	h.app.Composer.Input = strings.Repeat("多行测试输入用来撑高输入框。\n", 9)
	h.notifyAll()
	h.tester.Frame()
	h.tester.Frame()

	if kit.ScrollMaxY(h.app.Composer.WelcomeScroll) <= 0 {
		t.Fatalf("矮窗下多行输入时欢迎页应允许纵向滚动，MaxY=%.1f", kit.ScrollMaxY(h.app.Composer.WelcomeScroll))
	}
	h.tester.Scroll(ui.Point{X: kit.RailWidth + kit.SidebarDefaultWidth + 40, Y: kit.MainToolbarHeight + 40}, 0, 400)
	h.tester.Frame()
	if kit.ScrollY(h.app.Composer.WelcomeScroll) <= 0 {
		t.Fatalf("向下滚动欢迎页应更新滚动偏移，Y=%.1f MaxY=%.1f", kit.ScrollY(h.app.Composer.WelcomeScroll), kit.ScrollMaxY(h.app.Composer.WelcomeScroll))
	}
	sendBtn, ok := h.tester.Find("发送")
	if !ok || sendBtn.Y+sendBtn.H > 320 {
		t.Fatalf("滚到底部后发送按钮应在视口内可见：ok=%v rect=%+v", ok, sendBtn)
	}

	// 回到新对话时重置欢迎页滚动位置。
	h.app.sessions.OpenSession("dummy")
	h.app.sessions.OpenSession("")
	if kit.ScrollY(h.app.Composer.WelcomeScroll) != 0 {
		t.Fatalf("切回新对话应重置欢迎页滚动偏移，实际 %.1f", kit.ScrollY(h.app.Composer.WelcomeScroll))
	}
}

func TestComposerInteractiveStatesAndPopovers(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.settle()

	// 1. 空草稿时正圆发送按钮为柔和灰禁用态；输入草稿后转为高对比实心深色可发态。
	sendRect, ok := h.tester.Find("发送")
	if !ok {
		t.Fatal("找不到发送按钮")
	}
	cx, cy := int(sendRect.X+sendRect.W/2), int(sendRect.Y+sendRect.H/2)
	sampleLuma := func(c color.RGBA) float64 {
		return 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
	}
	// 避开中心白色箭头线，采样圆形内环背景像素（左偏 9px）。
	disabledBg := h.tester.Image().RGBAAt(cx-9, cy)

	h.tester.Type("验证发送按钮实心深色态")
	h.settle()
	enabledBg := h.tester.Image().RGBAAt(cx-9, cy)
	if sampleLuma(enabledBg) >= sampleLuma(disabledBg)-40 {
		t.Fatalf("输入草稿后正圆发送按钮应切换为高对比深色实心态：disabled=%v enabled=%v", disabledBg, enabledBg)
	}

	// 2. 悬停并点击左侧模型按钮：弹出菜单左对齐展开并可切换模型，再次关闭正常。
	modelBtn, ok := h.tester.Find("模型 B")
	if !ok {
		t.Fatal("找不到左侧模型按钮")
	}
	h.tester.MoveTo(ui.Point{X: modelBtn.X + modelBtn.W/2, Y: modelBtn.Y + modelBtn.H/2})
	h.tester.Frame()
	if err := h.tester.Click("模型 B"); err != nil {
		t.Fatalf("点击模型按钮失败：%v", err)
	}
	h.settle()
	if !h.app.ActivePaneScope().ModelMenu.Open {
		t.Fatal("点击左侧模型按钮应打开模型菜单")
	}
	if err := h.tester.Click("模型 A"); err != nil {
		t.Fatalf("在模型菜单中切换模型 A 失败：%v", err)
	}
	h.settle()
	if h.app.ActivePaneScope().ModelMenu.Open {
		t.Fatal("选中模型后应自动关闭模型菜单")
	}
	if !h.tester.HasText("模型 A") {
		t.Fatalf("切换后左侧模型触发器应显示「模型 A」，画面上是 %q", h.tester.Texts())
	}

	// 3. 点击右侧权限盾牌按钮：弹出权限菜单并切换为「请求批准」。
	permBtn, ok := h.tester.Find("权限模式：帮我批准")
	if !ok {
		t.Fatal("找不到右侧权限按钮")
	}
	h.tester.MoveTo(ui.Point{X: permBtn.X + permBtn.W/2, Y: permBtn.Y + permBtn.H/2})
	h.tester.Frame()
	if err := h.tester.Click("权限模式：帮我批准"); err != nil {
		t.Fatalf("点击权限按钮失败：%v", err)
	}
	h.settle()
	if !h.app.ActivePaneScope().PermOpen {
		t.Fatal("点击权限按钮应打开权限菜单")
	}
	if err := h.tester.Click("请求批准"); err != nil {
		t.Fatalf("点击权限菜单「请求批准」项失败：%v", err)
	}
	h.settle()
	if h.app.ActivePaneScope().PermOpen {
		t.Fatal("切换权限后应关闭权限菜单")
	}
	if _, ok := h.tester.Find("权限模式：请求批准"); !ok {
		t.Fatalf("切换后权限按钮应更新为「请求批准」，画面上是 %q", h.tester.Texts())
	}

	// 4. 确认「计划」按钮与顶部「聊天」条均已移除，并验证悬停与点击正圆发送按钮发出消息。
	if h.tester.HasText("计划") {
		t.Fatal("极简输入框底栏不应再渲染已移除的「计划」按钮")
	}
	h.tester.MoveTo(ui.Point{X: sendRect.X + sendRect.W/2, Y: sendRect.Y + sendRect.H/2})
	h.tester.Frame()
	if err := h.tester.Click("发送"); err != nil {
		t.Fatalf("点击正圆发送按钮失败：%v", err)
	}
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })
	close(h.model.next)
	h.applyUntil("回复答完", func() bool { return h.app.CurrentView().Cancel == nil })
}

func colorDiff(a, b color.RGBA) int {
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	return abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
}

func TestWelcomeExternalWelcomeLineSlotAndToggle(t *testing.T) {
	h := newHarness(t)
	if err := shellbuiltin.Init(&h.app.App, nil, &h.app.builtinHost); err != nil {
		t.Fatalf("shellbuiltin.Init 失败：%v", err)
	}
	h.app.setGateway(testGateway)
	h.settle()

	// 1. 未安装任何占用 welcome_line 的外部插件时，欢迎页保持极简空白且不冒出旧副标题。
	if h.app.RT.Ext.Plugins.ActiveWelcomeLineContributor() != nil {
		t.Fatal("未安装外部 welcome_line 插件时不应存在默认欢迎页副标题贡献者")
	}
	if h.tester.HasText("想聊点什么？") {
		t.Fatalf("未安装外部 welcome_line 插件时不应显示旧副标题，画面上是 %q", h.tester.Texts())
	}

	// 2. 挂载通用 ExternalUIAdapter 并投递外部 welcome_line 文档，验证居中渲染于问候语下方、输入框上方。
	adapter := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Surfaces: h.app.PluginSurfaces,
	})
	unreg := h.app.RT.Ext.Plugins.RegisterExternalContributor(stateplugins.ExternalContributor{
		ID:          "plume.external-ui-adapter",
		Contributor: adapter,
	})
	t.Cleanup(unreg)

	const wantLine = "少即是多，安静的工具更能陪你走得远。"
	h.app.PluginSurfaces.SetSurfaces([]pluginsurface.Surface{{
		Owner:      "com.demo.welcome",
		OwnerName:  "Welcome Line",
		Generation: "g1",
		Revision:   1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotWelcomeLine,
			ID:            "welcome-main",
			Title:         wantLine,
		},
	}})
	h.notifyAll()
	h.settle()

	if !h.tester.HasText(wantLine) {
		t.Fatalf("外部插件发布 welcome_line 后欢迎页应显示 %q，画面上是 %q", wantLine, h.tester.Texts())
	}
	greetRect, okG := h.tester.Find(chatrun.Greeting(h.now()))
	lineRect, okL := h.tester.Find(wantLine)
	inputRect, okI := h.tester.Find("消息")
	if !okG || !okL || !okI {
		t.Fatalf("应同时定位问候语/欢迎页扩展行/输入框：okG=%v okL=%v okI=%v", okG, okL, okI)
	}
	if lineRect.Y <= greetRect.Y+greetRect.H-1 || lineRect.Y+lineRect.H >= inputRect.Y {
		t.Fatalf("欢迎页扩展行应位于问候语下方且在输入框上方：greet=%+v line=%+v input=%+v", greetRect, lineRect, inputRect)
	}
	paneCenter := (kit.SidebarDefaultWidth + (1240 - kit.CardInset)) / 2
	if math.Abs(float64((lineRect.X+lineRect.W/2)-paneCenter)) > 5 {
		t.Fatalf("欢迎页扩展行应在对话区水平居中：paneCenter=%.1f line=%+v", paneCenter, lineRect)
	}

	// 3. 外部插件通过 Disabled 文档隐藏展示时，文案立即消失且不回退旧副标题。
	h.app.PluginSurfaces.SetSurfaces([]pluginsurface.Surface{{
		Owner:      "com.demo.welcome",
		OwnerName:  "Welcome Line",
		Generation: "g1",
		Revision:   2,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotWelcomeLine,
			ID:            "welcome-main",
			Badge:         "hidden",
			Icon:          "sparkles",
			Disabled:      true,
		},
	}})
	h.notifyAll()
	h.settle()
	if h.tester.HasText(wantLine) || h.tester.HasText("想聊点什么？") {
		t.Fatalf("welcome_line 置为 Disabled 后不应再显示文案或旧副标题，画面上是 %q", h.tester.Texts())
	}

	// 4. 外部插件停用/卸载清空快照后，欢迎页同样保持极简空白。
	h.app.PluginSurfaces.SetSurfaces(nil)
	h.notifyAll()
	h.settle()
	if h.tester.HasText(wantLine) || h.tester.HasText("想聊点什么？") {
		t.Fatalf("移除外部 welcome_line 后不应再显示文案或旧副标题，画面上是 %q", h.tester.Texts())
	}
}

func TestWelcomeComposerFirstFrameNoVerticalJump(t *testing.T) {
	runCase := func(name, reduceMotion string, setup func(h *harness), trigger func(h *harness)) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.app.setGateway(testGateway)
			h.app.Prefs.Theme = string(mygo.ThemeDark)
			h.app.Prefs.ReduceMotion = reduceMotion

			var (
				recording bool
				paintedYs []float32
			)
			sampleFrame := func() {
				_ = h.tester.Image()
				if !recording || h.app.CurrentID != "" || h.app.AgentRuntime.SidebarNav.IsExtensions() || h.app.MainWindow().ActivePluginRailPage != "" {
					return
				}
				if card := h.app.Composer.ComposerHandle; card.Valid() && card.Bounds().H > 0 {
					paintedYs = append(paintedYs, card.Bounds().Y)
				}
			}
			h.tester.Resize(1384, 860)
			h.tester.SetDark(true)
			h.notifyAll()
			h.settle()

			recording = true
			sampleFrame()
			recording = false
			if len(paintedYs) == 0 {
				t.Fatal("稳态欢迎页未绘制输入框卡片")
			}
			steadyY := paintedYs[len(paintedYs)-1]
			paintedYs = nil

			if setup != nil {
				setup(h)
				h.notifyAll()
				h.settle()
			}

			recording = true
			trigger(h)
			sampleFrame()
			for i := 0; i < 4; i++ {
				h.tester.Advance(16 * time.Millisecond)
				sampleFrame()
			}
			h.settle()
			sampleFrame()
			recording = false

			if len(paintedYs) == 0 {
				card := h.app.Composer.ComposerHandle
				t.Fatalf("%s 切回空白欢迎页后未采集到输入框绘制帧 (curID=%q ext=%v rail=%q valid=%v bounds=%+v)",
					name, h.app.CurrentID, h.app.AgentRuntime.SidebarNav.IsExtensions(), h.app.MainWindow().ActivePluginRailPage, card.Valid(), card.Bounds())
			}
			firstY := paintedYs[0]
			lastY := paintedYs[len(paintedYs)-1]
			minY, maxY := firstY, firstY
			for _, y := range paintedYs[1:] {
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
			if maxY-minY > 1.0 || math.Abs(float64(firstY-steadyY)) > 1.0 {
				t.Fatalf("%s 切回空白欢迎页首帧输入框发生垂直跳变：firstY=%.1f lastY=%.1f steadyY=%.1f minY=%.1f maxY=%.1f frames=%d",
					name, firstY, lastY, steadyY, minY, maxY, len(paintedYs))
			}
		})
	}

	// 1. 从插件市场点击顶栏「主页」切回空白对话（含动效开启与减弱动态效果两档）。
	for _, rm := range []string{"off", "on"} {
		runCase("extensions_to_home_rm_"+rm, rm,
			func(h *harness) { h.app.AgentRuntime.SidebarNav.SwitchTo("extensions") },
			func(h *harness) {
				btn, ok := h.tester.Find("主页")
				if !ok {
					t.Fatal("找不到顶栏主页按钮")
				}
				h.tester.ClickAt(ui.Point{X: btn.X + btn.W/2, Y: btn.Y + btn.H/2})
			},
		)
	}

	// 2. 从已有消息会话点击「新对话」切回空白欢迎页。
	runCase("session_to_new_chat", "off",
		func(h *harness) {
			s := session.Summary{ID: "s-welcome-jump", Title: "已有会话", MessageCount: 2, UpdatedAt: time.Now().UnixMilli()}
			h.app.Sessions = []session.Summary{s}
			h.app.CurrentID = s.ID
			h.app.Views[s.ID] = &state.SessionView{
				Id: s.ID,
				Messages: []*state.ChatMessage{
					{Id: 1, Mine: true, Text: "你好", Done: true},
					{Id: 2, Mine: false, Text: "你好！", Done: true},
				},
			}
		},
		func(h *harness) {
			btn, ok := h.tester.Find("新对话")
			if !ok {
				t.Fatal("找不到新对话按钮")
			}
			h.tester.ClickAt(ui.Point{X: btn.X + btn.W/2, Y: btn.Y + btn.H/2})
		},
	)

	// 3. 在空白页点击「新对话」递增 WelcomeShown 重建 screenKey 时同样不能首帧塌缩。
	runCase("welcome_shown_bump", "off",
		nil,
		func(h *harness) {
			h.app.Composer.WelcomeShown++
			h.notifyAll()
			h.tester.Frame()
		},
	)
}
