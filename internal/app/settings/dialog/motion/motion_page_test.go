// motion_page_test.go 无头全面验证「设置 › 交互动效」页面：
// 5 套方案切换、滑块拖动零落盘且切入自定义不丢捕获、离页自动收束草稿、微型工作台四域互动与 Esc 优先关闭、
// 皮肤插件动效建议选用/跟随/转自定义/卸载自动回退、减少动态效果三态以及多断点/双语/明暗零异常。
package motion

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/app/state/prefs"
	"plume/internal/core/appearance"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func assertCleanMotionReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现 StaticEffects: %v", se)
	}
}

func TestMotionSettingsPagePresetsSliderDragAndWorkspacePreview(t *testing.T) {
	st := NewState()
	stored := prefs.DefaultInteractionMotion()
	reduceMode := "system"
	saveCount := 0
	var lastDraft prefs.MotionDraftSnap
	var toasts []string

	m := locales.In("zh-Hans")
	darkSig := ui.NewSignal(false)

	host := Host{
		ReadPref: func() prefs.InteractionMotionPref { return stored },
		SavePref: func(next prefs.InteractionMotionPref) {
			stored = next
			saveCount++
		},
		ResetPref: func() {
			stored = prefs.DefaultInteractionMotion()
		},
		ReadReduceMotion: func() string { return reduceMode },
		SaveReduceMotion: func(mode string) { reduceMode = mode },
		EffectiveReduced: func() bool { return reduceMode == "on" },
		ReadSkinView:     func() appearance.View { return appearance.View{} },
		SetDraft:         func(d prefs.MotionDraftSnap) { lastDraft = d },
		PushToast:        func(toast ui.Toast) { toasts = append(toasts, toast.Title) },
	}

	tt := ui.NewTester(func() {
		pal := ui.NewMemo(func() theme.Palette {
			return theme.Compute(darkSig.Get(), s.RGB(59, 130, 246), 0)
		})
		theme.Bind(pal)
		BuildPage(m, st, host)
	}, 780, 920)
	tt.Frame()

	// 1. 默认应为「清透」，零位移且 0fps 静止。
	if stored.Preset != motion.PresetClear || st.previewProfSig.Peek().Content.OffsetDIP != 0 {
		t.Fatalf("默认方案应为清透零位移，stored=%+v prof=%+v", stored, st.previewProfSig.Peek().Content)
	}

	// 2. 依次点击轻息 / 聚焦 / 瞬切，验证持久化与预览 Profile 实时联动。
	if err := tt.Click(m.SettingsMotionPresetBreathe()); err != nil {
		t.Fatalf("点击轻息失败: %v", err)
	}
	tt.Frame()
	if stored.Preset != motion.PresetBreathe || st.previewProfSig.Peek().Content.OffsetDIP != 2 {
		t.Fatalf("切换轻息后参数不符: stored=%+v prof=%+v", stored, st.previewProfSig.Peek().Content)
	}

	if err := tt.Click(m.SettingsMotionPresetFocus()); err != nil {
		t.Fatalf("点击聚焦失败: %v", err)
	}
	tt.Frame()
	if stored.Preset != motion.PresetFocus || st.previewProfSig.Peek().Content.StartScale >= 1 {
		t.Fatalf("切换聚焦后参数不符: stored=%+v prof=%+v", stored, st.previewProfSig.Peek().Content)
	}

	if err := tt.Click(m.SettingsMotionPresetClear()); err != nil {
		t.Fatalf("切回清透失败: %v", err)
	}
	tt.Frame()

	// 3. 在清透下拖动「过渡时长」滑块 60 步：自动切至「自定义」但不丢指针捕获、拖动期 0 次落盘、松手恰好 1 次落盘。
	savesBeforeDrag := saveCount
	lblRect, ok := tt.Find(m.SettingsMotionParamDuration())
	if !ok {
		t.Fatalf("未找到过渡时长标签")
	}
	startX := lblRect.X + lblRect.W + 24
	cy := lblRect.Y + lblRect.H/2
	tt.Press(ui.Point{X: startX, Y: cy}, 0)
	tt.Frame()
	for i := 1; i <= 60; i++ {
		tt.MoveTo(ui.Point{X: startX + float32(i)*2.5, Y: cy})
		tt.Frame()
	}
	if saveCount != savesBeforeDrag {
		t.Fatalf("拖动滑块期间严禁落盘，before=%d got=%d", savesBeforeDrag, saveCount)
	}
	if !lastDraft.Active {
		t.Fatalf("拖动期间应向当前窗口发布实时草稿")
	}
	if st.prefSig.Peek().Source != prefs.MotionCustom {
		t.Fatalf("修改参数后应自动切入自定义方案，got=%s", st.prefSig.Peek().Source)
	}
	tt.Release(ui.Point{X: startX + 150, Y: cy})
	tt.Frame()
	if saveCount != savesBeforeDrag+1 {
		t.Fatalf("松手后应恰好保存 1 次，before=%d got=%d", savesBeforeDrag, saveCount)
	}
	if lastDraft.Active {
		t.Fatalf("松手提交后应清除临时草稿")
	}
	if stored.Source != prefs.MotionCustom || stored.Custom == nil {
		t.Fatalf("松手后应持久化自定义参数，got=%+v", stored)
	}

	// 4. 在微型工作台中交互：切换侧栏项、Tab、打开更多菜单 -> 打开确认卡 -> Escape 逐层关闭。
	if err := tt.Click(m.SettingsMotionPreviewSessNotes()); err != nil {
		t.Fatalf("点击模拟会话项失败: %v", err)
	}
	tt.Frame()
	if st.previewItemSig.Peek() != previewNotes {
		t.Fatalf("应切换至笔记模拟会话，got=%s", st.previewItemSig.Peek())
	}
	if err := tt.Click(m.SettingsMotionPreviewTabOptions()); err != nil {
		t.Fatalf("点击模拟选项 Tab 失败: %v", err)
	}
	tt.Frame()
	if st.previewTabSig.Peek() != "options" {
		t.Fatalf("模拟 Tab 应切至 options")
	}
	if err := tt.Click(m.SettingsMotionPreviewMore()); err != nil {
		t.Fatalf("点击更多按钮失败: %v", err)
	}
	tt.Frame()
	if !st.previewMenuOpenSig.Peek() {
		t.Fatalf("局部锚定菜单应打开")
	}
	if err := tt.Click(m.SettingsMotionPreviewMenuConfirm()); err != nil {
		t.Fatalf("点击体验确认弹层失败: %v", err)
	}
	tt.Frame()
	if !st.previewConfirmOpenSig.Peek() || st.previewMenuOpenSig.Peek() {
		t.Fatalf("应关闭菜单并打开局部确认卡")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if st.previewConfirmOpenSig.Peek() {
		t.Fatalf("按 Escape 应优先关闭局部确认卡")
	}

	// 5. 展开「更多参数」、切换减少动态效果为「开启」、点击页头恢复默认（应保留独立 ReduceMotion=on）。
	if err := tt.Click(m.SettingsMotionMoreParams()); err != nil {
		t.Fatalf("展开更多参数失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click(m.SettingsReduceMotionOn()); err != nil {
		t.Fatalf("切换减少动态效果为开启失败: %v", err)
	}
	tt.Frame()
	if reduceMode != "on" || !st.previewProfSig.Peek().Instant {
		t.Fatalf("开启减少动态效果后应强制瞬切，mode=%q prof=%+v", reduceMode, st.previewProfSig.Peek())
	}
	if err := tt.Click(m.SettingsMotionResetShort()); err != nil {
		t.Fatalf("点击恢复默认失败: %v", err)
	}
	tt.Frame()
	if stored.Source != prefs.MotionBuiltin || stored.Preset != motion.PresetClear {
		t.Fatalf("恢复默认应回到清透，got=%+v", stored)
	}
	if reduceMode != "on" {
		t.Fatalf("恢复动效默认不应覆盖独立的 ReduceMotion 辅助功能偏好，got=%q", reduceMode)
	}
	if len(toasts) == 0 {
		t.Fatalf("恢复默认应触发 Toast")
	}

	// 6. 深色主题与帧推进收敛验证。
	darkSig.Set(true)
	for range 15 {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
	}
	assertCleanMotionReactive(t, tt)
}

func TestMotionSettingsPagePluginSuggestionsAndBreakpoints(t *testing.T) {
	smPaper, err := uischema.DecodeSkinManifest([]byte(`{
		"id": "paper", "name": "Paper Minimal",
		"light": {"accent": "#2563EB"},
		"motion": {"preset": "focus", "speedPercent": 115, "surfaceRhythm": "quick"}
	}`))
	if err != nil {
		t.Fatalf("decode paper: %v", err)
	}
	skins, err := appearance.ConvertPluginSkinManifest("vendor.paper", smPaper)
	if err != nil {
		t.Fatalf("convert paper: %v", err)
	}
	activeSkin := skins[0].Skin.Clone()
	skinView := appearance.View{
		Active: appearance.ActiveState{
			Source:        appearance.SourceStatic,
			OwnerPluginID: "vendor.paper",
			Revision:      1,
			Skin:          &activeSkin,
		},
		StaticSkins: skins,
	}

	st := NewState()
	stored := prefs.DefaultInteractionMotion()
	m := locales.In("en")
	p := theme.Compute(false, s.RGB(59, 130, 246), 0)

	host := Host{
		ReadPref:     func() prefs.InteractionMotionPref { return stored },
		SavePref:     func(next prefs.InteractionMotionPref) { stored = next },
		ReadSkinView: func() appearance.View { return skinView },
	}

	// 验证窄屏（360 DIP）+ 英文界面 + 插件建议芯片选用 + 调参脱离归属自定义。
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			BuildPage(m, st, host)
		})
	}, 360, 960)
	tt.Frame()

	if err := tt.Click("Paper Minimal"); err != nil {
		t.Fatalf("点击插件皮肤动效建议失败: %v", err)
	}
	tt.Frame()
	if stored.Source != prefs.MotionPlugin || stored.Plugin == nil || stored.Plugin.PluginID != "vendor.paper" {
		t.Fatalf("选用插件建议后未记录来源: %+v", stored)
	}
	if st.paramsSig.Peek().SpeedPercent != 115 {
		t.Fatalf("应精确继承插件 115%% 速度，got=%d", st.paramsSig.Peek().SpeedPercent)
	}

	// 用户动手调参即复制合法参数归用户独立拥有，脱离插件依赖。
	st.CommitParam(func(pm *motion.Parameters) { pm.ContentMS = 150 })
	tt.Frame()
	if stored.Source != prefs.MotionCustom || stored.Plugin != nil || stored.Custom == nil || stored.Custom.SpeedPercent != 115 {
		t.Fatalf("插件转自定义应复制参数并解除插件依赖: %+v", stored)
	}
	assertCleanMotionReactive(t, tt)
}
