// model_switch_motion_test.go 真渲染验证模型切换具备宽度弹簧微动效与先退后进零重影翻落，且下拉菜单关闭零残影。
package modelmenu

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func saveModelSwitchPNG(t *testing.T, name string, tt *ui.Tester) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("PLUME_MODEL_SWITCH_VISUAL_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestModelSwitchTriggerHasNoOverlapGhostAndMenuClosesCleanly(t *testing.T) {
	a := &state.App{
		Models: []state.ComposerModel{
			{Id: "qwen/qwen4", ProviderID: "qwen", Provider: "Qwen", ModelID: "qwen4", Name: "qwen4", ContextTokens: 128_000},
			{Id: "openai/gpt-6-astra", ProviderID: "openai", Provider: "OpenAI", ModelID: "gpt-6-astra", Name: "gpt-6-astra", ContextTokens: 400_000},
			{Id: "openai/gpt-5.6-sol", ProviderID: "openai", Provider: "OpenAI", ModelID: "gpt-5.6-sol", Name: "gpt-5.6-sol", ContextTokens: 256_000},
		},
		CurrentID: "s-model-switch",
		ModelIdx:  0,
	}
	a.Prefs.ReduceMotion = "off"
	a.EnsurePanes()
	a.Composer.Panes.Primary.SessionID = "s-model-switch"

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#339cff"), 0.5)
		p.Reduced = a.ReduceMotion()
		theme.ApplyContextWithFont(p, "")
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(24), s.Justify(s.End)).Children(func() {
			// 模拟输入框卡片（含上方占位文字 + 模型触发器 + 右侧思考档位哨兵），验证宽度弹簧平滑推动与零重影接力翻落。
			ui.Column().Key("mock-composer").Style(
				s.Width(s.Fill), s.Padding(14, 18, 10, 18), s.Gap(14),
				s.Radius(p.RDialog), s.Background(p.Float), s.BorderWidth(1), s.BorderColor(p.Line),
			).Children(func() {
				ui.Text("想到什么直接说，/ 命令、$ 技能、@ 引用随手可用").Style(s.FontSize(14), s.TextColor(p.InkFaint))
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					BuildModelTriggerFor(a, nil, false, a.Composer.Panes.Primary)
					ui.Text("高").Style(s.FontSize(13), s.TextColor(p.InkMuted), s.SingleLine(true), s.NoShrink(true))
				})
			})
		})
		BuildModelMenu(a, nil)
	}, 520, 340)

	tester.Frame()
	tester.Advance(300 * time.Millisecond)
	saveModelSwitchPNG(t, "01_initial_qwen4", tester)

	placeholderRect, okPH := tester.Find("想到什么直接说，/ 命令、$ 技能、@ 引用随手可用")
	if !okPH {
		t.Fatalf("未找到输入框占位文案，texts=%q", tester.Texts())
	}
	tail0, okTail := tester.Find("高")
	if !okTail {
		t.Fatalf("未找到右侧跟随控件哨兵，texts=%q", tester.Texts())
	}
	cropPlaceholder := func() []byte {
		img := tester.Image()
		x0 := max(0, int(placeholderRect.X)-4)
		y0 := max(0, int(placeholderRect.Y)-4)
		x1 := min(img.Bounds().Max.X, int(placeholderRect.X+placeholderRect.W)+4)
		y1 := min(img.Bounds().Max.Y, int(placeholderRect.Y+placeholderRect.H)+4)
		var out []byte
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				off := img.PixOffset(x, y)
				out = append(out, img.Pix[off:off+4]...)
			}
		}
		return out
	}
	cleanPlaceholderPix := cropPlaceholder()

	// 1. 打开模型菜单。
	ps := a.PaneScopeFor(a.Composer.Panes.Primary)
	if err := tester.Click("qwen4"); err != nil {
		t.Fatalf("点击 qwen4 打开模型菜单失败：%v", err)
	}
	tester.Advance(240 * time.Millisecond)
	if !ps.ModelMenu.Open || !tester.HasText("gpt-6-astra") {
		t.Fatalf("模型菜单应打开并展示 gpt-6-astra，open=%v texts=%q", ps.ModelMenu.Open, tester.Texts())
	}
	saveModelSwitchPNG(t, "02_menu_open", tester)

	// 2. 点击切换为 gpt-6-astra：
	// - 菜单立即关闭并从无障碍树隐藏，以 110ms 完整内容纯 GPU 轻收淡出（零惨白空壳），110ms 后彻底卸载还原占位区零残影；
	// - 0~75ms 仅旧项向下轻快淡出，新项因 AfterExits 保持隐藏，杜绝新旧叠绘拖影；
	// - 75~245ms 旧项彻底清零后新项优雅落入，且按钮宽度按临界阻尼弹簧平滑推开右侧「高」。
	if err := tester.Click("gpt-6-astra"); err != nil {
		t.Fatalf("点击选择 gpt-6-astra 失败：%v", err)
	}
	tester.Frame()
	saveModelSwitchPNG(t, "03_switch_0ms_exit_start", tester)
	if ps.ModelMenu.Open {
		t.Fatal("选中模型后菜单应关闭")
	}

	// +35ms（< 75ms 退旧期）：右侧哨兵正随弹簧平滑右移（尚未跳到终点）。
	tester.Advance(35 * time.Millisecond)
	saveModelSwitchPNG(t, "04_switch_35ms_exiting_old", tester)
	tail35, _ := tester.Find("高")

	// +115ms（> 110ms 菜单退场完成、> 75ms 退旧完毕处于接力入场中段）：菜单已彻底卸载占位区 100% 干净，旧项卸载仅新项柔和滑入。
	tester.Advance(80 * time.Millisecond)
	saveModelSwitchPNG(t, "05_switch_115ms_entering_new", tester)
	tail115, _ := tester.Find("高")
	if !bytes.Equal(cleanPlaceholderPix, cropPlaceholder()) {
		t.Fatal("切换 +115ms（菜单 110ms 退场完成后）输入框占位文字区不应残留任何菜单残影")
	}
	if tester.HasText("qwen4") {
		t.Fatalf("切换 +115ms（旧项 75ms 退场结束后）不得再残留 qwen4，texts=%q", tester.Texts())
	}
	if !tester.HasText("gpt-6-astra") {
		t.Fatalf("切换 +115ms 应已接力进入 gpt-6-astra，texts=%q", tester.Texts())
	}

	// +280ms（完全落定）：宽度弹簧平滑抵达终点。
	tester.Advance(165 * time.Millisecond)
	saveModelSwitchPNG(t, "06_switch_280ms_settled", tester)
	tailEnd, _ := tester.Find("高")

	if !(tail0.X < tail35.X && tail35.X < tail115.X && tail115.X <= tailEnd.X) || tailEnd.X-tail0.X < 24 {
		t.Fatalf("模型切换按钮宽度应按无过冲弹簧平滑推开右侧控件：t0=%.1f t35=%.1f t115=%.1f end=%.1f",
			tail0.X, tail35.X, tail115.X, tailEnd.X)
	}

	// 3. 验证 ReduceMotion 下瞬时切换无等待（菜单亦 0 帧瞬消、占位区当帧即 100% 干净）。
	a.Prefs.ReduceMotion = "on"
	if err := tester.Click("gpt-6-astra"); err != nil {
		t.Fatalf("ReduceMotion 下打开菜单失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click("gpt-5.6-sol"); err != nil {
		t.Fatalf("ReduceMotion 下选择 gpt-5.6-sol 失败：%v", err)
	}
	tester.Frame()
	if !bytes.Equal(cleanPlaceholderPix, cropPlaceholder()) {
		t.Fatal("ReduceMotion 下关闭菜单当帧输入框占位文字区应立即还原零残影")
	}
	if tester.HasText("gpt-6-astra") || !tester.HasText("gpt-5.6-sol") {
		t.Fatalf("ReduceMotion 下应单帧瞬切至 gpt-5.6-sol，texts=%q", tester.Texts())
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
}

func TestModelSwitchSessionChangeUpdatesInstantlyWithoutMotion(t *testing.T) {
	a := &state.App{
		Models: []state.ComposerModel{
			{Id: "qwen/qwen4", ProviderID: "qwen", Provider: "Qwen", ModelID: "qwen4", Name: "qwen4", ContextTokens: 128_000},
			{Id: "openai/gpt-6-astra", ProviderID: "openai", Provider: "OpenAI", ModelID: "gpt-6-astra", Name: "gpt-6-astra", ContextTokens: 400_000},
			{Id: "openai/gpt-5.6-sol", ProviderID: "openai", Provider: "OpenAI", ModelID: "gpt-5.6-sol", Name: "gpt-5.6-sol", ContextTokens: 256_000},
		},
		Sessions: []session.Summary{
			{ID: "s-short", Model: "qwen/qwen4"},
			{ID: "s-long", Model: "openai/gpt-6-astra"},
		},
		CurrentID: "s-short",
		ModelIdx:  0,
	}
	a.Prefs.ReduceMotion = "off"
	a.EnsurePanes()
	a.Composer.Panes.Primary.SessionID = "s-short"

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#339cff"), 0.5)
		p.Reduced = a.ReduceMotion()
		theme.ApplyContextWithFont(p, "")
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Align(s.Center), s.Gap(8)).Children(func() {
			BuildModelTriggerFor(a, nil, false, a.Composer.Panes.Primary)
			ui.Text("高").Style(s.FontSize(13), s.TextColor(p.InkMuted), s.SingleLine(true), s.NoShrink(true))
		})
		BuildModelMenu(a, nil)
	}, 480, 120)

	tester.Frame()
	tester.Advance(300 * time.Millisecond)
	tester.Frame()
	tailShort, ok := tester.Find("高")
	if !ok {
		t.Fatalf("未找到右侧哨兵，texts=%q", tester.Texts())
	}

	// 1. 切换到使用不同模型的另一会话：当帧必须直接落到目标模型与目标宽度，不播放退旧翻落与宽度弹簧。
	a.CurrentID = "s-long"
	a.Composer.Panes.Primary.SessionID = "s-long"
	a.SyncSessionModelAndEffortOnSwitch()
	tester.Frame()

	if tester.HasText("qwen4") {
		t.Fatalf("切换会话当帧不得残留旧模型 qwen4 的退场动画，texts=%q", tester.Texts())
	}
	if !tester.HasText("gpt-6-astra") {
		t.Fatalf("切换会话当帧应直接显示目标会话模型 gpt-6-astra（不应被 AfterExits 延后），texts=%q", tester.Texts())
	}
	switchPix0 := append([]byte(nil), tester.Image().Pix...)
	tailSwitch0, ok := tester.Find("高")
	if !ok {
		t.Fatalf("切换会话后未找到右侧哨兵，texts=%q", tester.Texts())
	}
	if tailSwitch0.X-tailShort.X < 24 {
		t.Fatalf("切换会话当帧模型宽度应直接到位，不应从旧宽度起步弹簧伸缩：short=%.1f switch0=%.1f", tailShort.X, tailSwitch0.X)
	}

	tester.Advance(35 * time.Millisecond)
	tester.Frame()
	switchPix35 := append([]byte(nil), tester.Image().Pix...)
	tailSwitch35, _ := tester.Find("高")
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	switchPix135 := append([]byte(nil), tester.Image().Pix...)
	tester.Advance(160 * time.Millisecond)
	tester.Frame()
	switchPixEnd := tester.Image().Pix
	tailSwitchEnd, _ := tester.Find("高")
	if tailSwitch0.X != tailSwitch35.X || tailSwitch35.X != tailSwitchEnd.X {
		t.Fatalf("切换会话后右侧哨兵位置应全程静止，不应继续弹簧推移：t0=%.1f t35=%.1f end=%.1f",
			tailSwitch0.X, tailSwitch35.X, tailSwitchEnd.X)
	}
	// #018 C2：跨会话切换不同模型时执行 110ms 轻量淡入，保持宽度一步到位、无上下滚字，且 135ms 后像素完全收敛静止。
	if bytes.Equal(switchPix0, switchPix35) {
		t.Fatal("跨会话切换不同模型时应播放 110ms 轻量淡切过渡")
	}
	if !bytes.Equal(switchPix135, switchPixEnd) {
		t.Fatal("跨会话模型淡切在 135ms 后应已完全收敛，不得残留多余动画")
	}

	// 2. 停在当前会话内手动选择模型：仍应保留先退后进翻落与宽度弹簧。
	// MyGo 1.0 下 AfterExits 节点当帧即占布局位置进入 Texts()，但像素保持 unseen 直到 75ms 旧项退场完毕后滑入，
	// 因此以真实像素帧与弹簧宽度共同核验过渡。
	ChooseModelForPane(a, nil, a.Composer.Panes.Primary, 0)
	tester.Frame()
	tester.Advance(35 * time.Millisecond)
	tester.Frame()
	manualPix35 := append([]byte(nil), tester.Image().Pix...)
	tailManual35, _ := tester.Find("高")
	tester.Advance(80 * time.Millisecond)
	tester.Frame()
	manualPix115 := append([]byte(nil), tester.Image().Pix...)
	tester.Advance(180 * time.Millisecond)
	tester.Frame()
	manualPixEnd := tester.Image().Pix
	tailManualEnd, _ := tester.Find("高")
	if !tester.HasText("qwen4") {
		t.Fatalf("同会话手动切换模型落定后应显示 qwen4，texts=%q", tester.Texts())
	}
	if bytes.Equal(manualPix35, manualPixEnd) || bytes.Equal(manualPix115, manualPixEnd) {
		t.Fatal("同会话手动切换模型应保留先退后进翻落像素过渡，而非单帧瞬切")
	}
	if !(tailManual35.X > tailManualEnd.X && tailManual35.X < tailSwitchEnd.X) {
		t.Fatalf("同会话手动切换模型仍应走宽度弹簧过渡：start=%.1f t35=%.1f end=%.1f",
			tailSwitchEnd.X, tailManual35.X, tailManualEnd.X)
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
}
