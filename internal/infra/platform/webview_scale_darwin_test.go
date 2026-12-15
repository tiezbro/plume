//go:build darwin

package platform

import (
	"math"
	"testing"
)

func TestPlanWebViewScaleUpdateIdempotencyAndEps(t *testing.T) {
	cases := []struct {
		name        string
		curMode     uintptr
		hasCurMode  bool
		curScale    float64
		hasCurScale bool
		targetScale float64
		wantMode    uintptr
		wantScale   float64
		wantLayout  bool
		wantSet     bool
	}{
		{
			name:        "默认 1.0 收到 1.0 幂等双跳过",
			curMode:     wkLayoutModeViewSize,
			hasCurMode:  true,
			curScale:    1.0,
			hasCurScale: true,
			targetScale: 1.0,
			wantMode:    wkLayoutModeViewSize,
			wantScale:   1.0,
			wantLayout:  false,
			wantSet:     false,
		},
		{
			name:        "默认 1.0 收到阈值内微抖 1.004 归一化并双跳过",
			curMode:     wkLayoutModeViewSize,
			hasCurMode:  true,
			curScale:    1.0,
			hasCurScale: true,
			targetScale: 1.004,
			wantMode:    wkLayoutModeViewSize,
			wantScale:   1.0,
			wantLayout:  false,
			wantSet:     false,
		},
		{
			name:        "首次进入非整倍缩放 0.625 切换模式并下发缩放",
			curMode:     wkLayoutModeViewSize,
			hasCurMode:  true,
			curScale:    1.0,
			hasCurScale: true,
			targetScale: 0.625,
			wantMode:    wkLayoutModeDynamicFromScale,
			wantScale:   0.625,
			wantLayout:  true,
			wantSet:     true,
		},
		{
			name:        "缩放态极小浮点抖动 0.003 双跳过不触碰 SPI",
			curMode:     wkLayoutModeDynamicFromScale,
			hasCurMode:  true,
			curScale:    0.625,
			hasCurScale: true,
			targetScale: 0.628,
			wantMode:    wkLayoutModeDynamicFromScale,
			wantScale:   0.628,
			wantLayout:  false,
			wantSet:     false,
		},
		{
			name:        "同缩放模式实质变化仅更新 scale 不重复调用 layoutMode",
			curMode:     wkLayoutModeDynamicFromScale,
			hasCurMode:  true,
			curScale:    0.625,
			hasCurScale: true,
			targetScale: 0.75,
			wantMode:    wkLayoutModeDynamicFromScale,
			wantScale:   0.75,
			wantLayout:  false,
			wantSet:     true,
		},
		{
			name:        "从缩放态回到 0.998 恢复标准模式与 1.0",
			curMode:     wkLayoutModeDynamicFromScale,
			hasCurMode:  true,
			curScale:    0.625,
			hasCurScale: true,
			targetScale: 0.998,
			wantMode:    wkLayoutModeViewSize,
			wantScale:   1.0,
			wantLayout:  true,
			wantSet:     true,
		},
		{
			name:        "getter 不可用时兜底正常下发",
			hasCurMode:  false,
			hasCurScale: false,
			targetScale: 0.8,
			wantMode:    wkLayoutModeDynamicFromScale,
			wantScale:   0.8,
			wantLayout:  true,
			wantSet:     true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotMode, gotScale, gotLayout, gotSet := planWebViewScaleUpdate(
				tc.curMode, tc.hasCurMode, tc.curScale, tc.hasCurScale, tc.targetScale,
			)
			if gotMode != tc.wantMode || math.Abs(gotScale-tc.wantScale) > 1e-9 || gotLayout != tc.wantLayout || gotSet != tc.wantSet {
				t.Fatalf("planWebViewScaleUpdate = (mode=%d scale=%v setLayout=%v setScale=%v), want (mode=%d scale=%v setLayout=%v setScale=%v)",
					gotMode, gotScale, gotLayout, gotSet, tc.wantMode, tc.wantScale, tc.wantLayout, tc.wantSet)
			}
		})
	}
}

func TestSetWebViewScaleRejectsInvalidInputs(t *testing.T) {
	if SetWebViewScale(0, 1.0) {
		t.Fatal("nil native handle must return false")
	}
	for _, bad := range []float64{0, -0.5, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if SetWebViewScale(1, bad) {
			t.Fatalf("invalid scale %v must return false before touching handle", bad)
		}
	}
}
