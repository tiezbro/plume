// streaming_page_test.go 无头验证「设置 › 流式对话」实时预览、5 效果切换、独立参数调参、EN/中文切换、重播/停止/重置及明暗主题零异常。
package streaming

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现视图/绑定内写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func advancePreviewFrames(tt *ui.Tester, steps int, dt time.Duration) {
	for range steps {
		tt.Advance(dt)
		tt.Frame()
	}
}

func TestStreamingSettingsPageFullInteractiveFlow(t *testing.T) {
	st := NewState()
	stored := markdown.DefaultStreamTextConfig()
	var toasts []string
	reduced := false

	host := Host{
		ReadConfig: func() markdown.StreamTextConfig { return stored },
		SaveConfig: func(cfg markdown.StreamTextConfig) { stored = cfg },
		ResetAll: func() {
			stored = markdown.DefaultStreamTextConfig()
		},
		ReduceMotion: func() bool { return reduced },
		PushToast: func(toast ui.Toast) {
			toasts = append(toasts, toast.Title)
		},
	}

	m := locales.In("zh-Hans")
	darkSig := ui.NewSignal(false)

	tt := ui.NewTester(func() {
		pal := ui.NewMemo(func() theme.Palette {
			return theme.Compute(darkSig.Get(), s.RGB(59, 130, 246), 0)
		})
		theme.Bind(pal)
		BuildPage(m, st, host)
	}, 780, 960)

	// 1. 首次挂载：默认效果应为「模糊聚焦」且置首，默认等待态应为「模型 Logo」。
	tt.Frame()
	tt.Frame()
	if stored.Effect != markdown.StreamEffectBlurIn {
		t.Fatalf("默认流式效果应为 blur_in，got=%s", stored.Effect)
	}
	if stored.WaitIndicator != markdown.StreamWaitBrand {
		t.Fatalf("默认等待指示器应为 brand（模型 Logo），got=%q", stored.WaitIndicator)
	}
	blurRect, okBlur := tt.Find(m.SettingsStreamingEffectBlurIn())
	softRect, okSoft := tt.Find(m.SettingsStreamingEffectSoftEdge())
	if !okBlur || !okSoft || blurRect.X >= softRect.X {
		t.Fatalf("「模糊聚焦」Tab 应排在最开头，blur=%+v soft=%+v", blurRect, softRect)
	}
	if st.phaseSig.Peek() != phaseWaiting {
		t.Fatalf("首次进入应先进入等待态，got phase=%v", st.phaseSig.Peek())
	}
	advancePreviewFrames(tt, 6, 150*time.Millisecond)
	if st.phaseSig.Peek() != phaseStreaming && st.phaseSig.Peek() != phaseDone {
		t.Fatalf("等待态结束后应进入流式输出，got phase=%v", st.phaseSig.Peek())
	}
	// 推进足够时长完成全部输出与前沿滑出落定。
	advancePreviewFrames(tt, 140, 40*time.Millisecond)
	if st.phaseSig.Peek() != phaseDone {
		t.Fatalf("流式预览落定后应切回 phaseDone，got phase=%v textLen=%d done=%v",
			st.phaseSig.Peek(), len(st.previewTextSig.Peek()), st.previewDoneSig.Peek())
	}
	if !strings.Contains(st.previewTextSig.Peek(), "灯塔") {
		t.Fatalf("中文预览正文应包含灯塔故事，got=%q", st.previewTextSig.Peek())
	}

	// 2. 点击右上角 EN 切换英文预览，应切换提示词并重播。
	if err := tt.Click("EN"); err != nil {
		t.Fatalf("点击 EN 预览切换失败: %v", err)
	}
	tt.Frame()
	if !st.previewEnSig.Peek() {
		t.Fatalf("点击 EN 后 previewEnSig 应为 true")
	}
	if !slices.Contains(tt.Texts(), m.SettingsStreamingPreviewPromptEn()) {
		t.Fatalf("切到 EN 后应显示英文灯塔提示词，texts=%v", tt.Texts())
	}

	// 3. 在播放中点击底部停止按钮，应立即停在 phaseDone；再点一次（此时无障碍名称变为重播）应重新开播。
	if err := tt.Click(m.SettingsStreamingPreviewStopLabel()); err != nil {
		t.Fatalf("点击停止按钮失败: %v", err)
	}
	tt.Frame()
	if st.phaseSig.Peek() != phaseDone {
		t.Fatalf("点击停止按钮后应切为 phaseDone，got=%v", st.phaseSig.Peek())
	}
	if err := tt.Click(m.SettingsStreamingPreviewSendLabel()); err != nil {
		t.Fatalf("点击重播（↑）按钮失败: %v", err)
	}
	tt.Frame()
	if st.phaseSig.Peek() != phaseWaiting {
		t.Fatalf("再次点击底部按钮应重播并进入等待态，got=%v", st.phaseSig.Peek())
	}

	// 4. 在默认 Blur in 下微调模糊半径滑块，再切 Unit 为 Word。
	if err := tt.Click(m.SettingsStreamingParamBlur()); err != nil {
		t.Fatalf("点击 Blur in 模糊半径滑块失败: %v", err)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	blurAfterKey := stored.BlurIn.Blur
	if blurAfterKey == markdown.DefaultBlurInParams().Blur {
		tt.Key(0, ui.KeyRight)
		tt.Frame()
		blurAfterKey = stored.BlurIn.Blur
	}
	if blurAfterKey == markdown.DefaultBlurInParams().Blur {
		t.Fatalf("调整 Blur in 模糊半径后配置应立即更新，仍为默认 %v", blurAfterKey)
	}
	if err := tt.Click(m.SettingsStreamingUnitWord()); err != nil {
		t.Fatalf("切换 Unit=Word 失败: %v", err)
	}
	tt.Frame()
	if stored.BlurIn.Unit != markdown.StreamUnitWord {
		t.Fatalf("BlurIn Unit 应保存为 word，got=%q", stored.BlurIn.Unit)
	}

	// 5. 依次切换其余 4 个效果 Tab（Soft edge / Decode / Pixel trail / Rise），验证专属滑块和独立参数保留。
	tabChecks := []struct {
		eff         markdown.StreamEffectKind
		tabLabel    string
		sliderLabel string
		wantUnit    markdown.StreamUnitKind
	}{
		{markdown.StreamEffectSoftEdge, m.SettingsStreamingEffectSoftEdge(), m.SettingsStreamingParamEdge(), markdown.StreamUnitLetter},
		{markdown.StreamEffectDecode, m.SettingsStreamingEffectDecode(), m.SettingsStreamingParamTail(), markdown.StreamUnitLetter},
		{markdown.StreamEffectPixelTrail, m.SettingsStreamingEffectPixelTrail(), m.SettingsStreamingParamParticles(), markdown.StreamUnitLetter},
		{markdown.StreamEffectRise, m.SettingsStreamingEffectRise(), m.SettingsStreamingParamDistance(), markdown.StreamUnitPhrase},
	}
	for _, tc := range tabChecks {
		if err := tt.Click(tc.tabLabel); err != nil {
			t.Fatalf("点击效果标签 %s (%s) 失败: %v", tc.eff, tc.tabLabel, err)
		}
		tt.Frame()
		if stored.Effect != tc.eff {
			t.Fatalf("点击标签后存储的 Effect 应为 %s，got=%s", tc.eff, stored.Effect)
		}
		if stored.ActiveUnit() != tc.wantUnit {
			t.Fatalf("效果 %s 默认粒度应为 %s，got=%s", tc.eff, tc.wantUnit, stored.ActiveUnit())
		}
		if err := tt.Click(tc.sliderLabel); err != nil {
			t.Fatalf("效果 %s 的专属滑块 %s 应存在并可交互: %v", tc.eff, tc.sliderLabel, err)
		}
		tt.Key(0, ui.KeyRight)
		tt.Frame()
	}

	// 切回 Blur in，验证之前改过的 Blur 与 Word 独立保留，且 Rise 参数也独立保留。
	if err := tt.Click(m.SettingsStreamingEffectBlurIn()); err != nil {
		t.Fatalf("切回 Blur in 失败: %v", err)
	}
	tt.Frame()
	if stored.BlurIn.Blur != blurAfterKey || stored.BlurIn.Unit != markdown.StreamUnitWord {
		t.Fatalf("切回 Blur in 后独立参数丢失：got Blur=%v Unit=%q", stored.BlurIn.Blur, stored.BlurIn.Unit)
	}
	riseDistanceBeforeReset := stored.Rise.Distance

	// 6. 确认多余的无文字单效果重置按钮已被移除；点击「重播」仅重播预览且不改动已保存参数。
	if _, exists := tt.Find("恢复当前效果默认值"); exists {
		t.Fatalf("左栏不应再存在多余的单效果重置按钮")
	}
	if err := tt.Click(m.SettingsStreamingReplay()); err != nil {
		t.Fatalf("点击重播按钮失败: %v", err)
	}
	tt.Frame()
	if stored.BlurIn.Blur != blurAfterKey || stored.Rise.Distance != riseDistanceBeforeReset {
		t.Fatalf("点击重播不应改动参数：blur=%v rise=%v", stored.BlurIn.Blur, stored.Rise.Distance)
	}

	// 7. 依次点击全部 5 款流式等待指示器预览卡并验证持久化，再点击页头「恢复默认」回到 BlurIn + Brand。
	waitChecks := []struct {
		kind  string
		label string
	}{
		{markdown.StreamWaitOrb, m.SettingsStreamingWaitOrb()},
		{markdown.StreamWaitRose, m.SettingsStreamingWaitRose()},
		{markdown.StreamWaitOrbit, m.SettingsStreamingWaitOrbit()},
		{markdown.StreamWaitPulse, m.SettingsStreamingWaitPulse()},
		{markdown.StreamWaitBrand, m.SettingsStreamingWaitBrand()},
		{markdown.StreamWaitRose, m.SettingsStreamingWaitRose()},
	}
	for _, wc := range waitChecks {
		if err := tt.Click(wc.label); err != nil {
			t.Fatalf("切换等待指示器 %s (%s) 失败: %v", wc.kind, wc.label, err)
		}
		tt.Frame()
		if stored.WaitIndicator != wc.kind {
			t.Fatalf("等待指示器应保存为 %s，got=%q", wc.kind, stored.WaitIndicator)
		}
	}
	if err := tt.Click(m.SettingsStreamingResetAllShort()); err != nil {
		t.Fatalf("点击页头恢复默认失败: %v", err)
	}
	tt.Frame()
	if stored != markdown.DefaultStreamTextConfig() {
		t.Fatalf("全量重置后配置应完全恢复默认（BlurIn+Brand），got=%+v", stored)
	}
	if len(toasts) < 1 {
		t.Fatalf("页头全量重置应触发 Toast，got=%v", toasts)
	}

	// 8. 切换深色主题 + 开启减弱动效模式，推进帧并校验零响应式诊断异常。
	darkSig.Set(true)
	reduced = true
	if err := tt.Click(m.SettingsStreamingReplay()); err != nil {
		t.Fatalf("深色模式下点击 Replay 失败: %v", err)
	}
	advancePreviewFrames(tt, 25, 40*time.Millisecond)
	assertCleanReactive(t, tt)
}

func TestStreamingSettingsPageDeactivateStopsTimers(t *testing.T) {
	st := NewState()
	stored := markdown.DefaultStreamTextConfig()
	m := locales.In("en")
	p := theme.Compute(false, s.RGB(59, 130, 246), 0)

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			BuildPage(m, st, Host{
				ReadConfig: func() markdown.StreamTextConfig { return stored },
				SaveConfig: func(cfg markdown.StreamTextConfig) { stored = cfg },
			})
		})
	}, 760, 860)

	tt.Frame()
	tt.Frame()
	if !st.previewEnSig.Peek() {
		t.Fatalf("英文界面首次挂载应默认启用英文灯塔预览")
	}
	st.Deactivate()
	snapPhase := st.phaseSig.Peek()
	snapText := st.previewTextSig.Peek()
	advancePreviewFrames(tt, 20, 80*time.Millisecond)
	if st.phaseSig.Peek() != snapPhase || st.previewTextSig.Peek() != snapText {
		t.Fatalf("Deactivate 后预览定时器应全部取消，phase=%v->%v text=%q->%q",
			snapPhase, st.phaseSig.Peek(), snapText, st.previewTextSig.Peek())
	}
	assertCleanReactive(t, tt)
}

func TestStreamingSliderDragSmoothAndSingleSave(t *testing.T) {
	st := NewState()
	stored := markdown.DefaultStreamTextConfig()
	saveCount := 0
	m := locales.In("zh-Hans")
	p := theme.Compute(false, s.RGB(59, 130, 246), 0)

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			BuildPage(m, st, Host{
				ReadConfig: func() markdown.StreamTextConfig { return stored },
				SaveConfig: func(cfg markdown.StreamTextConfig) {
					stored = cfg
					saveCount++
				},
			})
		})
	}, 780, 900)

	tt.Frame()
	tt.Frame()

	// 通过点击一次「模糊半径」控件定位滑块坐标（取滑块实际位置，跳过左侧标签）。
	labelRect, ok := tt.Find(m.SettingsStreamingParamBlur())
	if !ok {
		t.Fatalf("未找到模糊半径标签")
	}
	sliderStartX := labelRect.X + labelRect.W + 24
	cy := labelRect.Y + labelRect.H/2
	tt.Press(ui.Point{X: sliderStartX, Y: cy}, 0)
	tt.Frame()
	for i := 1; i <= 80; i++ {
		tt.MoveTo(ui.Point{X: sliderStartX + float32(i)*2.5, Y: cy})
		tt.Frame()
	}
	if saveCount != 0 {
		t.Fatalf("拖动滑块 80 步期间严禁执行 SaveConfig，got saveCount=%d", saveCount)
	}
	if st.cfgSig.Peek().BlurIn.Blur == stored.BlurIn.Blur {
		t.Fatalf("拖动期间本地预览 cfgSig 应已实时更新，preview=%v stored=%v", st.cfgSig.Peek().BlurIn.Blur, stored.BlurIn.Blur)
	}
	tt.Release(ui.Point{X: sliderStartX + 200, Y: cy})
	tt.Frame()
	if saveCount != 1 {
		t.Fatalf("松手后应恰好保存 1 次，got saveCount=%d", saveCount)
	}
	if stored.BlurIn.Blur != st.cfgSig.Peek().BlurIn.Blur {
		t.Fatalf("松手提交后的持久化值应与预览一致，stored=%v preview=%v", stored.BlurIn.Blur, st.cfgSig.Peek().BlurIn.Blur)
	}

	// 验证拖到新值未松手时直接触发 Deactivate（模拟立即关窗），草稿应自动 Flush 不丢配置。
	beforeDeactivate := stored.BlurIn.Blur
	tt.Press(ui.Point{X: sliderStartX + 200, Y: cy}, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: sliderStartX + 40, Y: cy})
	tt.Frame()
	if saveCount != 1 {
		t.Fatalf("第二轮拖动中不应落盘，got saveCount=%d", saveCount)
	}
	st.Deactivate()
	if saveCount != 2 || stored.BlurIn.Blur == beforeDeactivate {
		t.Fatalf("Deactivate 应自动收束未提交草稿防止丢修改，saveCount=%d before=%v after=%v",
			saveCount, beforeDeactivate, stored.BlurIn.Blur)
	}
	assertCleanReactive(t, tt)
}

func saveTesterPNG(t *testing.T, tt *ui.Tester, dir, name string) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("创建截图文件失败: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("编码 PNG 失败: %v", err)
	}
}

// TestStreamingSettingsPageVisualAndInteractionSnapshots 实测明暗双主题、EN/中文、5 效果流式中帧、三叶玫瑰等待态及滑块悬停拖拽渲染，
// 当设置 PLUME_STREAM_SNAP_DIR 时导出全量真渲染 PNG 供像素级视觉审查。
func TestStreamingSettingsPageVisualAndInteractionSnapshots(t *testing.T) {
	snapDir := os.Getenv("PLUME_STREAM_SNAP_DIR")
	st := NewState()
	stored := markdown.DefaultStreamTextConfig()
	darkSig := ui.NewSignal(false)
	locSig := ui.NewSignal("en")

	host := Host{
		ReadConfig: func() markdown.StreamTextConfig { return stored },
		SaveConfig: func(cfg markdown.StreamTextConfig) { stored = cfg },
		ResetAll:   func() { stored = markdown.DefaultStreamTextConfig() },
	}

	tt := ui.NewTester(func() {
		pal := ui.NewMemo(func() theme.Palette {
			return theme.Compute(darkSig.Get(), s.RGB(59, 130, 246), 0)
		})
		theme.ApplyContextWithFont(ui.Untrack(pal.Get), "")
		theme.Bind(pal)
		ui.Watch(pal.Get, func(cur, _ theme.Palette) {
			theme.ApplyContextWithFont(cur, "")
		})
		c := ui.Current()
		c.Root().Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Shell), s.Padding(24))
		}))
		ui.DynamicOn(locSig.Get, func(loc string) {
			BuildPage(locales.In(loc), st, host)
		})
	}, 780, 920)

	advanceUntil := func(maxSteps int, step time.Duration, pred func() bool) {
		for range maxSteps {
			if pred() {
				return
			}
			tt.Advance(step)
			tt.Frame()
		}
	}

	// 1. 英文浅色：三叶玫瑰 Thinking 等待态（约 300ms 中段，确保玫瑰轨迹与扫光清晰可见）。
	tt.Frame()
	tt.Frame()
	advancePreviewFrames(tt, 6, 40*time.Millisecond)
	if st.phaseSig.Peek() != phaseWaiting {
		t.Fatalf("图 01 应停留在 phaseWaiting，实际 phase=%v", st.phaseSig.Peek())
	}
	saveTesterPNG(t, tt, snapDir, "01_thinking_rose_light_en.png")

	// 2. 英文浅色：切 Soft edge 流式输出中段（含彩色前沿渐显与底部停止按钮 ■），同时悬停并小幅拖拽柔边滑块。
	if err := tt.Click(locales.In("en").SettingsStreamingEffectSoftEdge()); err != nil {
		t.Fatalf("切 Soft edge 失败: %v", err)
	}
	tt.Frame()
	if r, ok := tt.Find(locales.In("en").SettingsStreamingParamEdge()); ok {
		tt.MoveTo(ui.Point{X: r.X + r.W*0.65, Y: r.Y + r.H*0.5})
		tt.Frame()
		tt.Drag(
			ui.Point{X: r.X + r.W*0.45, Y: r.Y + r.H*0.5},
			ui.Point{X: r.X + r.W*0.60, Y: r.Y + r.H*0.5},
		)
		tt.Frame()
	}
	// 等防抖触发并进入流式输出中段（英文约 90 字节）。
	advanceUntil(40, 25*time.Millisecond, func() bool {
		return st.phaseSig.Peek() == phaseStreaming && len(st.previewTextSig.Peek()) >= 85
	})
	saveTesterPNG(t, tt, snapDir, "02_soft_edge_streaming_light_en.png")

	// 3. 切中文界面 + 深色主题 + 中文预览，展示 Decode 字符解码流式中段（彩色替身清晰可见）。
	darkSig.Set(true)
	locSig.Set("zh-Hans")
	tt.Frame()
	tt.Frame()
	if err := tt.Click("中文"); err != nil {
		t.Fatalf("切中文预览失败: %v", err)
	}
	if err := tt.Click(locales.In("zh-Hans").SettingsStreamingEffectDecode()); err != nil {
		t.Fatalf("切 Decode 失败: %v", err)
	}
	advanceUntil(50, 25*time.Millisecond, func() bool {
		return st.phaseSig.Peek() == phaseStreaming && len([]rune(st.previewTextSig.Peek())) >= 38
	})
	saveTesterPNG(t, tt, snapDir, "03_decode_streaming_dark_zh.png")

	// 4. Pixel trail 浅色英文流式中段（带硬边像素块与紧凑粒子）。
	darkSig.Set(false)
	locSig.Set("en")
	tt.Frame()
	tt.Frame()
	if err := tt.Click("EN"); err != nil {
		t.Fatalf("切 EN 预览失败: %v", err)
	}
	if err := tt.Click(locales.In("en").SettingsStreamingEffectPixelTrail()); err != nil {
		t.Fatalf("切 Pixel trail 失败: %v", err)
	}
	advanceUntil(50, 25*time.Millisecond, func() bool {
		return st.phaseSig.Peek() == phaseStreaming && len(st.previewTextSig.Peek()) >= 90
	})
	saveTesterPNG(t, tt, snapDir, "04_pixel_trail_streaming_light_en.png")

	// 5. Blur in 浅色中文流式中段（柔焦模糊清晰可见）。
	locSig.Set("zh-Hans")
	tt.Frame()
	tt.Frame()
	if err := tt.Click("中文"); err != nil {
		t.Fatalf("切中文预览失败: %v", err)
	}
	if err := tt.Click(locales.In("zh-Hans").SettingsStreamingEffectBlurIn()); err != nil {
		t.Fatalf("切 Blur in 失败: %v", err)
	}
	advanceUntil(50, 25*time.Millisecond, func() bool {
		return st.phaseSig.Peek() == phaseStreaming && len([]rune(st.previewTextSig.Peek())) >= 35
	})
	saveTesterPNG(t, tt, snapDir, "05_blur_in_streaming_light_zh.png")

	// 6. Rise 浅色英文（默认 Phrase 逐句）流式中段。
	locSig.Set("en")
	tt.Frame()
	tt.Frame()
	if err := tt.Click("EN"); err != nil {
		t.Fatalf("切 EN 预览失败: %v", err)
	}
	if err := tt.Click(locales.In("en").SettingsStreamingEffectRise()); err != nil {
		t.Fatalf("切 Rise 失败: %v", err)
	}
	advanceUntil(55, 25*time.Millisecond, func() bool {
		return st.phaseSig.Peek() == phaseStreaming && len(st.previewTextSig.Peek()) >= 110
	})
	saveTesterPNG(t, tt, snapDir, "06_rise_phrase_streaming_light_en.png")

	assertCleanReactive(t, tt)
}
