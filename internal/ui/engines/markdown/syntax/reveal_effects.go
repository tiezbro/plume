// reveal_effects.go 实现 5 种流式入场效果（Soft edge / Decode / Pixel trail / Blur in / Rise）的步进与逐字节样式采样。
package syntax

import (
	"math"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
)

// StreamSpanEffect 描述某源字节位置在当前帧应呈现的流式样式。
type StreamSpanEffect struct {
	Settled     bool
	Color       style.Color
	Alpha       float32
	Transparent bool
	BlurPx      float32
	OffsetY     float32
	ShadowAlpha float32
}

// FrontRunes 返回当前前沿浮点字符游标，供 Soft edge / Decode / Pixel trail 计算距前沿字符距离。
func (rs *RevealState) FrontRunes() float64 {
	return rs.frontRunes
}

// RuneIndexAt 将源码字节偏移映射为当前可见源文本中的 rune 序号（二分查找 O(log N)）。
func (rs *RevealState) RuneIndexAt(srcByte int) int {
	rs.ensureRuneOffsets()
	offs := rs.runeOffsets
	if len(offs) == 0 || srcByte <= 0 {
		return 0
	}
	lo, hi := 0, len(offs)
	for lo < hi {
		m := (lo + hi) / 2
		if offs[m] <= srcByte {
			lo = m + 1
		} else {
			hi = m
		}
	}
	if lo <= 0 {
		return 0
	}
	return lo - 1
}

// BirthAt 返回源字节偏移 srcByte 首次露出时的时间戳；已落定或未记录时返回零值。
func (rs *RevealState) BirthAt(srcByte int) time.Time {
	if len(rs.Marks) == 0 || srcByte < rs.Marks[0].At {
		return time.Time{}
	}
	lo, hi := 0, len(rs.Marks)
	for lo < hi {
		m := (lo + hi) / 2
		if rs.Marks[m].At <= srcByte {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return rs.Marks[lo-1].T
}

func (rs *RevealState) ensureRuneOffsets() {
	if rs.runeOffsetSrc == rs.src && len(rs.runeOffsets) > 0 {
		return
	}
	rs.runeOffsetSrc = rs.src
	rs.runeOffsets = rs.runeOffsets[:0]
	for i := range rs.src {
		rs.runeOffsets = append(rs.runeOffsets, i)
	}
}

func (rs *RevealState) stepStreamEffect(src string, streaming bool, now time.Time, reduceMotion bool, r *Reveal) (int, bool) {
	cfg := r.StreamEffect().Normalized()
	rs.Last = now
	if reduceMotion {
		if len(src) > rs.shown {
			if !r.CompleteTail {
				rs.Marks = append(rs.Marks, RevealMark{At: rs.shown, T: now})
				rs.visibleShown = len(src)
			}
			rs.shown = len(src)
		}
		total := float64(utf8.RuneCountInString(src))
		rs.frontRunes = total + cfg.FrontTailRunes()
		rs.pacer.FrontRunes = rs.frontRunes
		rs.pacerMore = false
		if !streaming {
			rs.revealing = false
		}
		return rs.shown, false
	}

	totalRunes := utf8.RuneCountInString(src)
	if totalRunes > rs.pacer.LastTotalRunes {
		prevRunes := rs.pacer.LastTotalRunes
		if prevRunes > 0 && rs.pacer.FrontRunes > float64(prevRunes) {
			// 此前因停顿已滑过清尾的前文锁入不可逆高水位，防止恢复吐字时旧字闪回半透明或乱码替身。
			if prevBytes := ByteOffsetAtRune(src, prevRunes); prevBytes > rs.seededBytes {
				rs.seededBytes = prevBytes
			}
			rs.pacer.FrontRunes = float64(prevRunes)
		}
		rs.pacer.LastTotalRunes = totalRunes
		rs.pacer.LastGrowthAt = now
	} else if rs.pacer.LastGrowthAt.IsZero() && totalRunes > 0 {
		rs.pacer.LastTotalRunes = totalRunes
		rs.pacer.LastGrowthAt = now
	}

	var front float64
	var pacerMore bool
	if r.Direct {
		if rs.pacer.FrontRunes < float64(totalRunes) {
			rs.pacer.FrontRunes = float64(totalRunes)
		}
		front, pacerMore = rs.pacer.AdvanceWithRush(now, totalRunes, streaming, cfg, r.Rush)
	} else {
		front, pacerMore = rs.pacer.AdvanceWithRush(now, totalRunes, streaming, cfg, r.Rush)
	}
	rs.frontRunes = front
	rs.pacerMore = pacerMore

	var next int
	if r.Direct {
		next = len(src)
	} else {
		budgetBytes := ByteOffsetAtRune(src, int(math.Floor(front)))
		next = StreamUnitBoundary(src, rs.shown, budgetBytes, cfg.ActiveUnit(), streaming)
		if !streaming && front >= float64(totalRunes) {
			next = len(src)
		}
	}
	if next > rs.shown {
		if !r.CompleteTail {
			rs.Marks = append(rs.Marks, RevealMark{At: rs.shown, T: now})
			rs.visibleShown = next
		}
		rs.shown = next
	}
	more := pacerMore || rs.shown < len(src)
	if !streaming && !more && (!r.CompleteTail || rs.visibleShown >= len(src)) {
		rs.revealing = false
		if r.Rush > 0 && rs.EndAt.IsZero() && len(rs.Marks) > 0 {
			rs.EndAt = now
		}
	}
	return rs.shown, more
}

// StreamEffectAt 返回供段落 span 构建器使用的逐字节效果计算器；无活跃流式效果时返回 nil。
func (rs *RevealState) StreamEffectAt(now time.Time, reduceMotion bool, darkMix float32, r *Reveal) func(src int, base style.Color, fontSize float32) StreamSpanEffect {
	if r == nil || r.StreamEffect == nil {
		return nil
	}
	cfg := r.StreamEffect().Normalized()
	markTTL := streamEffectMarkTTL(cfg, reduceMotion)
	if markTTL <= 0 {
		rs.Marks = rs.Marks[:0]
	} else if len(rs.Marks) > 0 {
		k := 0
		for k < len(rs.Marks) && !now.Before(markDoneAt(rs.Marks[k].T, markTTL, rs.EndAt, r.Rush)) {
			k++
		}
		rs.Marks = append(rs.Marks[:0], rs.Marks[k:]...)
	}

	if reduceMotion {
		return rs.reducedMotionEffectFn(now, markTTL, r.Rush)
	}
	switch cfg.Effect {
	case StreamEffectSoftEdge:
		return rs.softEdgeEffectFn(cfg.SoftEdge, darkMix)
	case StreamEffectDecode:
		return rs.frontTransparentEffectFn(float64(cfg.Decode.Tail), false)
	case StreamEffectPixelTrail:
		totalTail := float64(cfg.PixelTrail.Width + (cfg.PixelTrail.Width+1)/2)
		return rs.frontTransparentEffectFn(totalTail, true)
	case StreamEffectBlurIn:
		return rs.blurInEffectFn(now, cfg.BlurIn, r.Rush)
	case StreamEffectRise:
		return rs.riseEffectFn(now, cfg.Rise, r.Rush)
	default:
		return nil
	}
}

func streamEffectMarkTTL(cfg StreamTextConfig, reduceMotion bool) time.Duration {
	if reduceMotion {
		return 150 * time.Millisecond
	}
	switch cfg.Effect {
	case StreamEffectBlurIn:
		return time.Duration(cfg.BlurIn.Duration) * time.Millisecond
	case StreamEffectRise:
		return time.Duration(cfg.Rise.Duration) * time.Millisecond
	case StreamEffectPixelTrail:
		return 300 * time.Millisecond
	default:
		return 0
	}
}

func (rs *RevealState) markProgress(now, birth time.Time, ttl, rush time.Duration) float64 {
	done := markDoneAt(birth, ttl, rs.EndAt, rush)
	if !now.Before(done) {
		return 1
	}
	span := float64(done.Sub(birth))
	if span <= 0 {
		return 1
	}
	return min(1.0, max(0.0, float64(now.Sub(birth))/span))
}

func (rs *RevealState) reducedMotionEffectFn(now time.Time, ttl, rush time.Duration) func(int, style.Color, float32) StreamSpanEffect {
	if len(rs.Marks) == 0 {
		return nil
	}
	return func(src int, _ style.Color, _ float32) StreamSpanEffect {
		birth := rs.BirthAt(src)
		if birth.IsZero() {
			return StreamSpanEffect{Settled: true, Alpha: 1}
		}
		p := rs.markProgress(now, birth, ttl, rush)
		if p >= 1 {
			return StreamSpanEffect{Settled: true, Alpha: 1}
		}
		return StreamSpanEffect{Alpha: float32(math.Round(p*100) / 100)}
	}
}

func (rs *RevealState) softEdgeEffectFn(params SoftEdgeParams, darkMix float32) func(int, style.Color, float32) StreamSpanEffect {
	if !rs.revealing && !rs.pacerMore {
		return nil
	}
	front := rs.frontRunes
	tailLimit := 2.4 * max(2.0, float64(params.Edge))
	if front >= float64(utf8.RuneCountInString(rs.src))+tailLimit {
		return nil
	}
	return func(src int, base style.Color, _ float32) StreamSpanEffect {
		if src < rs.seededBytes {
			return StreamSpanEffect{Settled: true, Alpha: 1}
		}
		dist := front - float64(rs.RuneIndexAt(src))
		if dist >= tailLimit {
			return StreamSpanEffect{Settled: true, Alpha: 1}
		}
		col, alpha := SoftEdgeColor(base, dist, darkMix, params)
		return StreamSpanEffect{Color: col, Alpha: alpha}
	}
}

func (rs *RevealState) frontTransparentEffectFn(tail float64, keepForMarks bool) func(int, style.Color, float32) StreamSpanEffect {
	if !rs.revealing && !rs.pacerMore && len(rs.Marks) == 0 {
		return nil
	}
	front := rs.frontRunes
	if front >= float64(utf8.RuneCountInString(rs.src))+tail && (!keepForMarks || len(rs.Marks) == 0) {
		return nil
	}
	return func(src int, _ style.Color, _ float32) StreamSpanEffect {
		if src < rs.seededBytes {
			return StreamSpanEffect{Settled: true, Alpha: 1}
		}
		dist := front - float64(rs.RuneIndexAt(src))
		if dist >= tail {
			return StreamSpanEffect{Settled: true, Alpha: 1}
		}
		return StreamSpanEffect{Transparent: true, Alpha: 0}
	}
}

func (rs *RevealState) blurInEffectFn(now time.Time, params BlurInParams, rush time.Duration) func(int, style.Color, float32) StreamSpanEffect {
	if len(rs.Marks) == 0 {
		return nil
	}
	ttl := time.Duration(params.Duration) * time.Millisecond
	maxBlur := params.Blur
	return func(src int, _ style.Color, fontSize float32) StreamSpanEffect {
		birth := rs.BirthAt(src)
		if birth.IsZero() {
			return StreamSpanEffect{Settled: true, Alpha: 1}
		}
		p := rs.markProgress(now, birth, ttl, rush)
		if p >= 1 {
			return StreamSpanEffect{Settled: true, Alpha: 1}
		}
		e := StreamEaseOut(p)
		blurP := min(1.0, p/0.6)
		blurPx := float32((maxBlur/16.0)*(1.0-StreamEaseOut(blurP))) * fontSize
		if blurPx <= 0.08 {
			return StreamSpanEffect{Alpha: float32(math.Round(e*100) / 100)}
		}
		maxPx := max(float32(0.5), float32(maxBlur/16.0)*fontSize)
		ratio := min(float32(1), blurPx/maxPx)
		return StreamSpanEffect{
			Alpha:       max(float32(0.01), float32(e)*(1-ratio*0.85)),
			BlurPx:      blurPx,
			ShadowAlpha: float32(e) * ratio,
		}
	}
}

func (rs *RevealState) riseEffectFn(now time.Time, params RiseParams, rush time.Duration) func(int, style.Color, float32) StreamSpanEffect {
	if len(rs.Marks) == 0 {
		return nil
	}
	ttl := time.Duration(params.Duration) * time.Millisecond
	distParam := params.Distance
	return func(src int, _ style.Color, fontSize float32) StreamSpanEffect {
		birth := rs.BirthAt(src)
		if birth.IsZero() {
			return StreamSpanEffect{Settled: true, Alpha: 1}
		}
		p := rs.markProgress(now, birth, ttl, rush)
		if p >= 1 {
			return StreamSpanEffect{Settled: true, Alpha: 1}
		}
		e := StreamEaseOut(p)
		dy := float32((distParam/16.0)*(1.0-e)) * fontSize
		blurP := min(1.0, p/0.65)
		blurPx := float32((1.0/16.0)*(1.0-StreamEaseOut(blurP))) * fontSize
		if dy <= 0.05 && blurPx <= 0.05 {
			return StreamSpanEffect{Alpha: float32(math.Round(e*100) / 100)}
		}
		var textA, shA float32
		if p > 0.85 {
			blend := float32((p - 0.85) / 0.15)
			textA = max(float32(0.01), float32(e)*blend)
			shA = float32(e) * (1 - blend)
		} else {
			textA = 0.01
			shA = float32(e)
		}
		return StreamSpanEffect{
			Alpha:       textA,
			BlurPx:      blurPx,
			OffsetY:     dy,
			ShadowAlpha: shA,
		}
	}
}
