// profile_test.go 验证四套内置交互动效方案、自定义参数校验、零值 JSON 往返、容器安全缩放上限与窗口级隔离绑定。
package motion

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestMotionPresetsAndResolveBounds(t *testing.T) {
	// 1. 清透（默认）：零位移、零缩放、0.84 起始透明度、140ms。
	clearProf := Resolve(Preset(PresetClear), false)
	if clearProf.Instant || clearProf.Reduced {
		t.Fatalf("clear preset must not be instant/reduced")
	}
	if clearProf.Content.OffsetDIP != 0 || clearProf.Content.StartScale != 1 || clearProf.Content.Duration != 140*time.Millisecond || math.Abs(float64(clearProf.Content.StartAlpha-0.84)) > 1e-4 {
		t.Fatalf("clear content mismatch: %+v", clearProf.Content)
	}
	if clearProf.Label.OffsetDIP != 0 || clearProf.Label.Duration != 90*time.Millisecond {
		t.Fatalf("clear label mismatch: %+v", clearProf.Label)
	}

	// 2. 轻息：±2 DIP 微移、190ms。
	breatheProf := Resolve(Preset(PresetBreathe), false)
	if breatheProf.Content.OffsetDIP != 2 || breatheProf.Content.StartScale != 1 || breatheProf.Content.Duration != 190*time.Millisecond {
		t.Fatalf("breathe content mismatch: %+v", breatheProf.Content)
	}

	// 3. 聚焦：0 位移、0.995 缩放、180ms。
	focusProf := Resolve(Preset(PresetFocus), false)
	if focusProf.Content.OffsetDIP != 0 || math.Abs(float64(focusProf.Content.StartScale-0.995)) > 1e-4 || focusProf.Content.Duration != 180*time.Millisecond {
		t.Fatalf("focus content mismatch: %+v", focusProf.Content)
	}

	// 4. 瞬切与辅助功能减少动态效果强制全零。
	for _, prof := range []Profile{Resolve(Preset(PresetInstant), false), Resolve(Preset(PresetBreathe), true)} {
		if !prof.Instant || prof.Content.Duration != 0 || prof.Menu.Enter != 0 || prof.Dialog.Enter != 0 || prof.Feedback.IconMotion {
			t.Fatalf("instant/reduced profile must disable all transitions: %+v", prof)
		}
	}

	// 5. 局部内容瞬切不应强制关闭全局浮层与控件反馈。
	localInstant := Preset(PresetClear)
	localInstant.ContentStyle = ContentInstant
	lp := Resolve(localInstant, false)
	if lp.Instant || lp.Content.Duration != 0 || lp.Menu.Enter == 0 {
		t.Fatalf("local ContentInstant must only disable content reveal: %+v", lp)
	}
}

func TestMotionParametersJSONZeroRoundtrip(t *testing.T) {
	orig := Parameters{
		Base:             PresetClear,
		ContentStyle:     ContentShift,
		ContentMS:        120,
		StartAlphaPct:    100,
		OffsetQuarterDIP: 0,
		ScaleBasisPoints: 0,
		SpeedPercent:     100,
		NavigationMS:     90,
		SurfaceRhythm:    RhythmQuick,
		Feedback:         FeedbackOff,
		Curve:            CurveCrisp,
	}
	if err := orig.Validate(); err != nil {
		t.Fatalf("expected valid params, err=%v", err)
	}
	raw, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var decoded Parameters
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if decoded != orig {
		t.Fatalf("zero-value fields lost in JSON roundtrip:\n got=%+v\nwant=%+v", decoded, orig)
	}
}

func TestBoundedStartScaleEnforces3DIPCap(t *testing.T) {
	if s := BoundedStartScale(0, 0, 0.995); s != 1 {
		t.Fatalf("unmeasured bounds must fall back to scale 1, got %v", s)
	}
	if s := BoundedStartScale(740, 600, 0.995); math.Abs(float64(s-0.995)) > 1e-5 {
		t.Fatalf("740px container should keep 0.995, got %v", s)
	}
	s1920 := BoundedStartScale(1920, 1080, 0.995)
	edgeShift := (1 - s1920) * 1920 * 0.5
	if edgeShift > 3.01 {
		t.Fatalf("1920px container single-edge shift must be <= 3 DIP, got %.3f", edgeShift)
	}
}

func TestMotionWindowBindingAndScopedIsolation(t *testing.T) {
	profSig := ui.NewSignal(Resolve(Preset(PresetBreathe), false))
	var winSeen Profile
	var scopedSeen Profile

	tt := ui.NewTester(func() {
		Bind(profSig)
		r := Reader()
		ui.Effect(func() {
			winSeen = r.Get()
		})
		With(StaticReader(Resolve(Preset(PresetFocus), false)), func() {
			scopedSeen = Peek()
		})
	}, 200, 100)
	tt.Frame()

	if winSeen.Content.OffsetDIP != 2 {
		t.Fatalf("window reader should see breathe profile, got %+v", winSeen.Content)
	}
	if math.Abs(float64(scopedSeen.Content.StartScale-0.995)) > 1e-4 {
		t.Fatalf("scoped reader should see focus profile without polluting window, got %+v", scopedSeen.Content)
	}
	profSig.Set(Resolve(Preset(PresetClear), false))
	tt.Frame()
	if winSeen.Content.OffsetDIP != 0 {
		t.Fatalf("window reader should reactively update to clear, got %+v", winSeen.Content)
	}
}
