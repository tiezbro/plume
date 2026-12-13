// personalization_test.go 无头验证个性化设置页的三段渲染、全局指令保存、预设草稿保留与取消原地确认。
package personalization

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/prompt"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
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

func TestPersonalizationPageAndEditorDraftLifecycle(t *testing.T) {
	store := prompt.NewPresetStore(t.TempDir(), nil)
	st := NewState()
	savedInst := ""
	selectedTone := prompt.ToneFriendly

	host := Host{
		GlobalInstructions: "",
		Tone:               selectedTone,
		Reduced:            true,
		LoadPresets:        func() prompt.PresetsView { return store.View() },
		SaveInstructions: func(text string) error {
			savedInst = text
			return nil
		},
		SelectTone:   func(tn prompt.Tone) { selectedTone = tn },
		SelectPreset: func(id string) error { return store.Select(id) },
		SavePreset:   func(in prompt.SavePresetInput) (prompt.PresetItem, error) { return store.Save(in) },
		ResetPreset:  func(id string) error { return store.Reset(id) },
		RemovePreset: func(id string) error { return store.Remove(id) },
	}

	m := locales.In("zh")
	p := theme.Compute(false, s.Hex("#3B82F6"), 0)

	tester := ui.NewTester(func() {
		theme.With(p, func() {
			BuildPage(m, st, host)
			BuildOverlays(m, st, host)
		})
	}, 800, 720)

	tester.Frame()
	if !st.PresetsLoaded || len(st.PresetsView.Presets) != 2 {
		t.Fatalf("应加载 2 套内置预设，got=%+v", st.PresetsView)
	}

	// 1. 点击「新建一套」，填写草稿后模拟 Esc/遮罩关闭 -> 草稿保留 -> 重开自动恢复。
	if err := tester.Click(m.PromptPresetCreate()); err != nil {
		t.Fatalf("点击新建一套失败: %v", err)
	}
	tester.Frame()
	if st.Editor == nil {
		t.Fatalf("点击新建一套后应打开编辑器弹窗")
	}
	st.Editor.Name = "My Custom"
	st.Editor.Identity = "You are My Custom Agent."
	st.StashEditorDraft()
	st.closeEditor()
	tester.Frame()

	st.OpenNewEditor(m.PromptPresetNewTitle())
	if st.Editor.Name != "My Custom" || st.Editor.Identity != "You are My Custom Agent." {
		t.Fatalf("重开同一新建弹窗应恢复未保存草稿，got=%+v", st.Editor)
	}

	// 2. 点击取消应进入原地放弃确认态，点放弃清空草稿。
	tester.Frame()
	if err := tester.Click(m.CommonCancel()); err != nil {
		t.Fatalf("点击取消失败: %v", err)
	}
	tester.Frame()
	if st.Editor == nil || !st.Editor.ConfirmCancel {
		t.Fatalf("有未保存改动点取消应切为底栏原地放弃确认")
	}
	if err := tester.Click(m.PromptPresetDiscard()); err != nil {
		t.Fatalf("点击放弃失败: %v", err)
	}
	tester.Frame()
	if st.Editor != nil || len(st.Drafts) != 0 {
		t.Fatalf("确认放弃后应关闭弹窗并清空草稿")
	}

	// 3. 保存全局自定义指令：进入 2 秒「已保存」反馈并在超时后自动回落。
	st.InstructionsDraft = "Always reply concisely."
	st.Notify()
	tester.Frame()
	if err := tester.Click(m.CommonSave()); err != nil {
		t.Fatalf("点击保存指令失败: %v", err)
	}
	tester.Frame()
	if savedInst != "Always reply concisely." {
		t.Fatalf("SaveInstructions 未写入期望值，got=%q", savedInst)
	}
	if !tester.HasText(m.CommonSaved()) {
		t.Fatalf("保存后应展示已保存反馈 %q，实际=%q", m.CommonSaved(), tester.Texts())
	}
	tester.Advance(savedFeedbackDuration + 50*time.Millisecond)
	tester.Frame()
	if tester.HasText(m.CommonSaved()) {
		t.Fatalf("2 秒后已保存反馈应自动回落，实际=%q", tester.Texts())
	}

	// 4. 语气下拉选择切换。
	if err := tester.Click(m.PersonalizationToneTitle()); err != nil {
		t.Fatalf("点击语气下拉失败: %v", err)
	}
	tester.Frame()
	if !st.ToneMenuOpen {
		t.Fatal("点击语气选择框后应打开下拉菜单")
	}
	if err := tester.Click(m.ToneTerse()); err != nil {
		t.Fatalf("选择精炼语气失败: %v", err)
	}
	tester.Frame()
	if st.ToneMenuOpen || selectedTone != prompt.ToneConcise {
		t.Fatalf("选择语气后状态异常：open=%v tone=%q", st.ToneMenuOpen, selectedTone)
	}

	assertNoReactiveIssues(t, tester)
}

func TestPersonalizationEditorScrollsAndKeepsFooterVisibleInShortViewport(t *testing.T) {
	store := prompt.NewPresetStore(t.TempDir(), nil)
	st := NewState()
	host := Host{
		Tone:         prompt.ToneFriendly,
		Reduced:      true,
		LoadPresets:  func() prompt.PresetsView { return store.View() },
		SavePreset:   func(in prompt.SavePresetInput) (prompt.PresetItem, error) { return store.Save(in) },
		ResetPreset:  func(id string) error { return store.Reset(id) },
		RemovePreset: func(id string) error { return store.Remove(id) },
	}
	m := locales.In("zh")
	p := theme.Compute(false, s.Hex("#3B82F6"), 0)

	// 440px 矮视口下打开 640px 预设编辑弹窗：中间表单必须包在滚动容器内，底栏保存/取消按钮保持在视口内可见可点击。
	const vpH = 440
	tester := ui.NewTester(func() {
		theme.With(p, func() {
			BuildPage(m, st, host)
			BuildOverlays(m, st, host)
		})
	}, 720, vpH)

	tester.Frame()
	st.OpenNewEditor(m.PromptPresetNewTitle())
	tester.Frame()

	_, hasCancel := tester.Find(m.CommonCancel())
	saveRect, hasSave := tester.Find(m.CommonSave())
	if !hasCancel || !hasSave {
		t.Fatalf("矮视口下预设编辑弹窗底栏取消/保存按钮应存在：cancel=%v save=%v", hasCancel, hasSave)
	}
	if saveRect.Y+saveRect.H > vpH {
		t.Fatalf("底栏保存按钮被矮视口裁切出屏幕：bounds=%+v vpH=%d", saveRect, vpH)
	}
	if err := tester.Click(m.CommonCancel()); err != nil {
		t.Fatalf("矮视口下应可直接点击取消关闭无改动弹窗：%v", err)
	}
	tester.Frame()
	if st.Editor != nil {
		t.Fatal("点击取消后弹窗应关闭")
	}
	assertNoReactiveIssues(t, tester)
}
