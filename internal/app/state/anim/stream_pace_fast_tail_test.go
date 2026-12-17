package anim

import (
	"strings"
	"testing"
	"time"
)

func TestStreamPaceFastTailCompressesBacklogWithinWindow(t *testing.T) {
	text := strings.Repeat("澳门气象局四日预报与实况读数对比说明，多云有微风。", 22)
	t0 := time.Unix(1_700_000_000, 0)

	var normal *StreamPace
	var fast *StreamPace
	// 模拟高速模型一次性送入 500+ 字的积压，常规播放与快收尾播放起跑完全一致。
	n0, _ := AdvanceReplyPrefixFor(&normal, text, false, t0, false, "word", 100)
	f0, _ := AdvanceReplyPrefixFor(&fast, text, false, t0, false, "word", 100)
	if n0 != f0 || n0 >= len(text) {
		t.Fatalf("未结束时两路起跑前缀应一致且仍有积压：normal=%d fast=%d total=%d", n0, f0, len(text))
	}

	// 后端在 100ms 时结束流：常规模式走长尾缓释（>1.5s），有队列等待时开启快收尾应在 ~420ms 内顺滑扫完。
	tDone := t0.Add(100 * time.Millisecond)
	fast.EnableFastTail()
	nDone, _ := AdvanceReplyPrefixFor(&normal, text, true, tDone, false, "word", 100)
	fDone, _ := AdvanceReplyPrefixFor(&fast, text, true, tDone, false, "word", 100)
	if fDone >= len(text) {
		t.Fatalf("快收尾应在短窗口内顺滑扫完而非 0ms 整块跳出：shown=%d total=%d", fDone, len(text))
	}

	// 推进到 500ms（距 done 400ms）：快收尾应接近尾声且单调推进，推进到 550ms（距 done 450ms）必须彻底播完。
	prev := fDone
	for dt := 50 * time.Millisecond; dt <= 450*time.Millisecond; dt += 50 * time.Millisecond {
		cur, _ := AdvanceReplyPrefixFor(&fast, text, true, tDone.Add(dt), false, "word", 100)
		if cur < prev {
			t.Fatalf("快收尾前缀不可回退：dt=%v prev=%d cur=%d", dt, prev, cur)
		}
		prev = cur
	}
	if prev != len(text) || fast != nil {
		t.Fatalf("快收尾应在 450ms 内播完并释放 StreamPace：shown=%d/%d pace=%v", prev, len(text), fast)
	}

	// 同时间点常规无排队回复仍保留舒缓长尾，证明平时动画节奏未被改动。
	nLater, _ := AdvanceReplyPrefixFor(&normal, text, true, tDone.Add(450*time.Millisecond), false, "word", 100)
	if nLater >= len(text) || nLater < nDone {
		t.Fatalf("无排队常规模式在 450ms 时应保持原有舒缓长尾节奏：done=%d later=%d total=%d", nDone, nLater, len(text))
	}
}

func TestStreamPaceFastTailRecompressesNormalTailAndAdaptiveMode(t *testing.T) {
	text := strings.Repeat("长篇流式回复段落内容，用于验证动态收紧清尾窗口。", 22)
	t0 := time.Unix(1_700_000_000, 0)

	// 1. 先按常规 done 压缩成最长 3.5s 尾段，50ms 后再来排队开启快收尾，必须二次收紧至 <=420ms。
	var pace *StreamPace
	_, _ = AdvanceReplyPrefixFor(&pace, text, false, t0, false, "word", 100)
	_, _ = AdvanceReplyPrefixFor(&pace, text, true, t0.Add(50*time.Millisecond), false, "word", 100)
	tArm := t0.Add(100 * time.Millisecond)
	pace.EnableFastTail()
	shownMid, _ := AdvanceReplyPrefixFor(&pace, text, true, tArm, false, "word", 100)
	if shownMid >= len(text) {
		t.Fatalf("二次开启快收尾当帧不应瞬间吐完：%d/%d", shownMid, len(text))
	}
	shownEnd, _ := AdvanceReplyPrefixFor(&pace, text, true, tArm.Add(450*time.Millisecond), false, "word", 100)
	if shownEnd != len(text) || pace != nil {
		t.Fatalf("二次开启快收尾后应在 450ms 内播完：shown=%d/%d pace=%v", shownEnd, len(text), pace)
	}

	// 2. 自适应速率模式（speedChPerSec=0）开启快收尾同样收敛至 <=420ms。
	var adapt *StreamPace
	_, _ = AdvanceReplyPrefixFor(&adapt, text[:90], false, t0, false, "word", 0)
	_, _ = AdvanceReplyPrefixFor(&adapt, text, false, t0.Add(150*time.Millisecond), false, "word", 0)
	tAdaptDone := t0.Add(200 * time.Millisecond)
	adapt.EnableFastTail()
	_, _ = AdvanceReplyPrefixFor(&adapt, text, true, tAdaptDone, false, "word", 0)
	adaptEnd, _ := AdvanceReplyPrefixFor(&adapt, text, true, tAdaptDone.Add(450*time.Millisecond), false, "word", 0)
	if adaptEnd != len(text) || adapt != nil {
		t.Fatalf("自适应模式开启快收尾后应在 450ms 内播完：shown=%d/%d pace=%v", adaptEnd, len(text), adapt)
	}
}
