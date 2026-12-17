// motion_prefs_test.go 验证交互动效偏好的零值安全加载、五级来源优先级解析、皮肤插件覆盖权与卸载自动回退。
package prefs

import (
	"os"
	"path/filepath"
	"testing"

	"plume/internal/core/appearance"
	"plume/internal/ui/tokens/motion"
)

func TestInteractionMotionPriorityPluginAndAutoFallback(t *testing.T) {
	activeID := "ext:vendor.paper:paper:light"
	motionSug := &appearance.MotionSuggestion{
		Preset:        "focus",
		SpeedPercent:  112,
		SurfaceRhythm: "quick",
	}
	skin := appearance.ResolvedSkin{
		ID:             activeID,
		PluginID:       "vendor.paper",
		ManifestSkinID: "paper",
		Name:           "Paper",
		Base:           "light",
		Motion:         motionSug,
	}
	skinView := appearance.View{
		Active: appearance.ActiveState{
			Source:        appearance.SourceStatic,
			OwnerPluginID: "vendor.paper",
			Revision:      1,
			Skin:          &skin,
		},
		StaticSkins: []appearance.StaticSkin{
			{
				ID:             activeID,
				PluginID:       "vendor.paper",
				ManifestSkinID: "paper",
				Name:           "Paper",
				Base:           "light",
				Skin:           skin,
			},
		},
	}

	// 1. 缺省为「清透」（即使激活了带 motion 的皮肤，默认也不静默跟随）。
	p := DefaultPreferences()
	prof, meta := ResolveMotionSnapshot(p.MotionSnapshot(), skinView, false)
	if meta.EffectiveSource != MotionBuiltin || meta.Preset != motion.PresetClear || prof.Content.OffsetDIP != 0 {
		t.Fatalf("default must stay builtin clear, got meta=%+v prof=%+v", meta, prof.Content)
	}

	// 2. 主动开启跟随皮肤后采用皮肤动效建议；ReduceMotion 始终拥有最高优先级。
	p.SetInteractionMotion(InteractionMotionPref{
		Source:      MotionSkin,
		Preset:      motion.PresetBreathe,
		LocalSource: MotionBuiltin,
	})
	prof, meta = ResolveMotionSnapshot(p.MotionSnapshot(), skinView, false)
	if meta.EffectiveSource != MotionSkin || meta.Preset != motion.PresetFocus || meta.Params.SpeedPercent != 112 {
		t.Fatalf("follow skin mismatch: meta=%+v", meta)
	}
	profReduced, _ := ResolveMotionSnapshot(p.MotionSnapshot(), skinView, true)
	if !profReduced.Instant || !profReduced.Reduced {
		t.Fatalf("ReduceMotion must override follow-skin plugin motion")
	}

	// 3. 显式选用插件预设并在卸载该插件后自动恢复 LocalSource（此处为 breathe）。
	p.SetInteractionMotion(InteractionMotionPref{
		Source:      MotionPlugin,
		Preset:      motion.PresetBreathe,
		Plugin:      &MotionPluginRef{PluginID: "vendor.paper", SkinID: "paper"},
		LocalSource: MotionBuiltin,
	})
	prof, meta = ResolveMotionSnapshot(p.MotionSnapshot(), skinView, false)
	if meta.EffectiveSource != MotionPlugin || meta.PluginID != "vendor.paper" {
		t.Fatalf("plugin source mismatch: meta=%+v", meta)
	}
	// 其他无关插件同步为空时，不得误清 vendor.paper 的引用。
	if changed := p.ReconcileMotionPluginOwner("vendor.other", skinView); changed {
		t.Fatalf("unrelated owner sync must not clear vendor.paper ref")
	}
	// 卸载 vendor.paper 后，立即回退至 LocalSource（breathe）并清除 Plugin 引用。
	emptyView := appearance.View{}
	if changed := p.ReconcileMotionPluginOwner("vendor.paper", emptyView); !changed {
		t.Fatalf("removing vendor.paper must reconcile and return changed=true")
	}
	if p.InteractionMotion == nil || p.InteractionMotion.Source != MotionBuiltin || p.InteractionMotion.Preset != motion.PresetBreathe || p.InteractionMotion.Plugin != nil {
		t.Fatalf("post-uninstall fallback mismatch: %+v", p.InteractionMotion)
	}

	// 4. 用户自定义参数优先权独立于插件，卸载插件零影响。
	custom := motion.Preset(motion.PresetClear)
	custom.ContentStyle = motion.ContentShift
	custom.OffsetQuarterDIP = 0
	custom.StartAlphaPct = 100
	p.SetInteractionMotion(InteractionMotionPref{
		Source:      MotionCustom,
		Preset:      motion.PresetClear,
		Custom:      &custom,
		LocalSource: MotionCustom,
	})
	if changed := p.ReconcileMotionPluginOwner("vendor.paper", emptyView); changed {
		t.Fatalf("custom user config must never be touched by plugin uninstall")
	}
}

func TestLoadPreferencesInteractionMotionZeroValueAndPartialSeed(t *testing.T) {
	dir := t.TempDir()
	// 模拟部分字段 + 显式 0 位移 + 显式 100% 透明度落盘 JSON。
	raw := `{"theme":"system","interactionMotion":{"source":"custom","preset":"clear","localSource":"custom","custom":{"base":"breathe","contentStyle":"shift","offsetQuarterDip":0,"startAlphaPct":100}}}`
	if err := os.WriteFile(PreferencesPath(dir), []byte(raw), 0o600); err != nil {
		t.Fatalf("write prefs: %v", err)
	}
	loaded, err := LoadPreferences(dir)
	if err != nil {
		t.Fatalf("LoadPreferences failed: %v", err)
	}
	if loaded.InteractionMotion == nil || loaded.InteractionMotion.Custom == nil {
		t.Fatalf("expected custom interactionMotion")
	}
	c := *loaded.InteractionMotion.Custom
	if c.OffsetQuarterDIP != 0 || c.StartAlphaPct != 100 {
		t.Fatalf("explicit zero/100 boundary lost: %+v", c)
	}
	// 未在 JSON 写明的 ContentMS 应由 Base=breathe 种子（190ms）补齐而非归零钳位到 80ms。
	if c.ContentMS != 190 {
		t.Fatalf("partial custom JSON should seed missing fields from Base preset (190), got %d", c.ContentMS)
	}

	// 验证旧版缺少 interactionMotion 字段的文件仍默认清透。
	dir2 := filepath.Join(dir, "legacy")
	_ = os.MkdirAll(dir2, 0o700)
	_ = os.WriteFile(PreferencesPath(dir2), []byte(`{"theme":"light"}`), 0o600)
	legacy, err := LoadPreferences(dir2)
	if err != nil {
		t.Fatalf("load legacy failed: %v", err)
	}
	if legacy.InteractionMotion != nil || legacy.MotionSnapshot().Preset != motion.PresetClear {
		t.Fatalf("legacy prefs should default to clear: %+v", legacy.InteractionMotion)
	}
}
