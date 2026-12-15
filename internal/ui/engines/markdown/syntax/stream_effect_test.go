// stream_effect_test.go 验证流式效果配置归一化、OKLab/Decode 数学计算、缓出曲线与中英文粒度切分边界。
package syntax

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
)

func TestStreamTextConfigDefaultsAndNormalize(t *testing.T) {
	def := DefaultStreamTextConfig()
	if def.Effect != StreamEffectBlurIn {
		t.Fatalf("默认效果应为 blur_in，got=%q", def.Effect)
	}
	if len(AllStreamEffects) == 0 || AllStreamEffects[0] != StreamEffectBlurIn {
		t.Fatalf("效果列表首位应为 blur_in，got=%v", AllStreamEffects)
	}
	if def.WaitIndicator != StreamWaitBrand {
		t.Fatalf("默认等待态应为 brand，got=%q", def.WaitIndicator)
	}
	if len(AllStreamWaitIndicators) != 5 || AllStreamWaitIndicators[0] != StreamWaitBrand {
		t.Fatalf("等待态列表应包含 5 款且以 brand 居首，got=%v", AllStreamWaitIndicators)
	}
	for _, want := range AllStreamWaitIndicators {
		if got := NormalizeWaitIndicator(want); got != want {
			t.Fatalf("NormalizeWaitIndicator(%q)=%q", want, got)
		}
	}
	if got := NormalizeWaitIndicator("unknown-style"); got != StreamWaitBrand {
		t.Fatalf("未知等待态应回落 brand，got=%q", got)
	}
	if def.SoftEdge.Edge != 18 || def.SoftEdge.Tint != 85 || def.SoftEdge.Colours != 140 || def.SoftEdge.Unit != StreamUnitLetter || def.SoftEdge.Speed != 110 {
		t.Fatalf("Soft edge 默认值不符: %+v", def.SoftEdge)
	}
	if def.Decode.Tail != 7 || def.Decode.Flicker != 55 || def.Decode.Strength != 55 {
		t.Fatalf("Decode 默认值不符: %+v", def.Decode)
	}
	if def.PixelTrail.Width != 8 || def.PixelTrail.Pixel != 3 || def.PixelTrail.Tone != 45 || def.PixelTrail.Particles != 2 {
		t.Fatalf("Pixel trail 默认值不符: %+v", def.PixelTrail)
	}
	if def.BlurIn.Duration != 400 || def.BlurIn.Blur != 1.5 || def.BlurIn.Unit != StreamUnitLetter {
		t.Fatalf("Blur in 默认值不符: %+v", def.BlurIn)
	}
	if def.Rise.Duration != 500 || def.Rise.Distance != 2 || def.Rise.Unit != StreamUnitPhrase {
		t.Fatalf("Rise 默认值不符: %+v", def.Rise)
	}

	// 允许合法为 0 的配置值在归一化时不得被覆盖为默认值。
	zeroLegal := def
	zeroLegal.SoftEdge.Tint = 0
	zeroLegal.SoftEdge.Colours = 0
	zeroLegal.PixelTrail.Particles = 0
	zeroLegal.BlurIn.Blur = 0
	zeroLegal.Rise.Distance = 0
	norm := zeroLegal.Normalized()
	if norm.SoftEdge.Tint != 0 || norm.SoftEdge.Colours != 0 || norm.PixelTrail.Particles != 0 || norm.BlurIn.Blur != 0 || norm.Rise.Distance != 0 {
		t.Fatalf("合法 0 值被误重置: %+v", norm)
	}

	// 重置单个效果不影响其他效果的自定义参数。
	custom := def
	custom.SoftEdge.Edge = 32
	custom.Decode.Tail = 15
	afterReset := custom.ResetEffect(StreamEffectSoftEdge)
	if afterReset.SoftEdge.Edge != 18 || afterReset.Decode.Tail != 15 {
		t.Fatalf("ResetEffect 应仅重置目标效果: soft=%d decode=%d", afterReset.SoftEdge.Edge, afterReset.Decode.Tail)
	}
}

func TestStreamEaseOutMonotonic(t *testing.T) {
	if got := StreamEaseOut(0); got != 0 {
		t.Fatalf("ease(0)=%v want 0", got)
	}
	if got := StreamEaseOut(1); got != 1 {
		t.Fatalf("ease(1)=%v want 1", got)
	}
	prev := 0.0
	for i := 1; i <= 20; i++ {
		v := StreamEaseOut(float64(i) / 20.0)
		if v < prev {
			t.Fatalf("ease 不单调递增: i=%d v=%v prev=%v", i, v, prev)
		}
		prev = v
	}
	// cubic-bezier(0, 0, 0.2, 1) 在 p=0.5 处显著大于线性 0.5（快出缓落）。
	if mid := StreamEaseOut(0.5); mid <= 0.75 || mid >= 0.92 {
		t.Fatalf("ease(0.5)=%v 偏离 cubic-bezier(0,0,0.2,1) 预期区间", mid)
	}
}

func TestSoftEdgeAndDecodeColors(t *testing.T) {
	base := style.RGB(20, 20, 20)
	p := DefaultSoftEdgeParams()
	cFront, aFront := SoftEdgeColor(base, 1.0, 0, p)
	cSettled, aSettled := SoftEdgeColor(base, 100.0, 0, p)
	if aFront >= 0.2 || aSettled != 1 {
		t.Fatalf("SoftEdge alpha 异常: front=%v settled=%v", aFront, aSettled)
	}
	if cSettled != base {
		t.Fatalf("落定字符颜色应完全退化为正文色: got=%+v want=%+v", cSettled, base)
	}
	if cFront.R == base.R && cFront.G == base.G && cFront.B == base.B {
		t.Fatalf("前沿字符应包含彩色 OKLab 混色: got=%+v", cFront)
	}

	lightDec := DecodeColor(1.0, 0, DefaultDecodeParams())
	darkDec := DecodeColor(1.0, 1, DefaultDecodeParams())
	if lightDec.A == 0 || darkDec.A == 0 {
		t.Fatalf("Decode 颜色不应完全透明: light=%+v dark=%+v", lightDec, darkDec)
	}
	// 深色模式提高亮度 L=0.80，sRGB 整体亮度应高于浅色模式 L=0.62。
	lightLum := float64(lightDec.R) + float64(lightDec.G) + float64(lightDec.B)
	darkLum := float64(darkDec.R) + float64(darkDec.G) + float64(darkDec.B)
	if darkLum <= lightLum {
		t.Fatalf("深色模式 Decode 亮度应高于浅色模式: dark=%v light=%v", darkLum, lightLum)
	}
}

func TestDecodeStandInWidthBuckets(t *testing.T) {
	narrow := DecodeStandInRune('i', 3, 5)
	if !containsRune(decodeNarrowRunes, narrow) {
		t.Fatalf("窄字母应落入窄替身字符集，got=%q", narrow)
	}
	cjk := DecodeStandInRune('灯', 3, 5)
	if !containsRune(decodeCJKRunes, cjk) {
		t.Fatalf("中文字符应落入汉字替身字符集，got=%q", cjk)
	}
	wide := DecodeStandInRune('a', 3, 5)
	if !containsRune(decodeNormalRunes, wide) {
		t.Fatalf("常规字母应落入常规替身字符集，got=%q", wide)
	}
}

func containsRune(set []rune, target rune) bool {
	for _, r := range set {
		if r == target {
			return true
		}
	}
	return false
}

func TestStreamUnitBoundaryWordAndPhrase(t *testing.T) {
	// 1. Word 模式下中文单字带闭标点：未到闭标点前不拆分，到齐后原子放出。
	zh := "你好，世界。"
	got := StreamUnitBoundary(zh, 0, len("你"), StreamUnitWord, true)
	if zh[:got] != "你" {
		t.Fatalf("中文首字应单独放出，got=%q", zh[:got])
	}
	held := StreamUnitBoundary(zh, got, got+len("好"), StreamUnitWord, true)
	if zh[:held] != "你" {
		t.Fatalf("闭标点未入预算前不应把前字与标点拆开，got=%q", zh[:held])
	}
	got2 := StreamUnitBoundary(zh, got, len("你好，"), StreamUnitWord, true)
	if zh[:got2] != "你好，" {
		t.Fatalf("中文后置闭标点应随前字一起放出，got=%q", zh[:got2])
	}

	// 2. Phrase 模式下未到达标点前不放出半句；数字 3.14 与属性 a.b 不误切。
	en := "Pi is 3.14 and a.b holds, then next"
	partial := StreamUnitBoundary(en, 0, len("Pi is 3.14 and a.b"), StreamUnitPhrase, true)
	if partial != 0 {
		t.Fatalf("数字小数点与代码点号不应提前切句，got=%q", en[:partial])
	}
	firstPhrase := StreamUnitBoundary(en, 0, len(en), StreamUnitPhrase, true)
	if en[:firstPhrase] != "Pi is 3.14 and a.b holds, " {
		t.Fatalf("Phrase 应精确切到逗号+空格，got=%q", en[:firstPhrase])
	}
	doneAll := StreamUnitBoundary(en, firstPhrase, len(en), StreamUnitPhrase, false)
	if doneAll != len(en) {
		t.Fatalf("流结束后应放出全部尾句，got=%d want=%d", doneAll, len(en))
	}

	// 3. 代码围栏内禁用 Phrase 切分，按字推进。
	code := "```go\nfmt.Println(a.b)\n"
	codeCut := StreamUnitBoundary(code, len("```go\n"), len("```go\nfmt."), StreamUnitPhrase, true)
	if math.Abs(float64(codeCut-len("```go\nfmt."))) > 0 {
		t.Fatalf("未闭合代码围栏内应退化逐字推进，got=%d want=%d", codeCut, len("```go\nfmt."))
	}
}

func TestStreamBufferPacerDrainAndTailClear(t *testing.T) {
	cfg := DefaultStreamTextConfig()
	var p StreamBufferPacer
	now := time.Unix(1000, 0)
	// 模拟突来到 120 字符，持续流式推进应保持平滑且不超过总量。
	for i := 0; i < 20; i++ {
		now = now.Add(16 * time.Millisecond)
		front, more := p.Advance(now, 120, true, cfg)
		if front <= 0 || front > 120 || !more {
			t.Fatalf("流式推进异常: step=%d front=%v more=%v", i, front, more)
		}
	}
	// 流结束后应在有限帧内放完正文并令前沿滑过 SoftEdge 清尾距离。
	finished := false
	for i := 0; i < 120; i++ {
		now = now.Add(16 * time.Millisecond)
		front, more := p.Advance(now, 120, false, cfg)
		if !more {
			if front < 120+cfg.FrontTailRunes() {
				t.Fatalf("结束清尾前沿不足: got=%v want>=%v", front, 120+cfg.FrontTailRunes())
			}
			finished = true
			break
		}
	}
	if !finished {
		t.Fatal("流结束后未能在预期帧数内完成收尾与清尾")
	}
}
