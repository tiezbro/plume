// stream_units.go 实现流式文字的 Letter/Word/Phrase 粒度边界切分与 0.4s 缓冲平滑节拍器。
package syntax

import (
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// StreamUnitBoundary 在不超过 targetBytes 的前提下，将当前已展示字节位置 curBytes 推进到最新完整单元边界。
// Phrase 模式下要求句末标点已落入 targetBytes 内且自动排除数字（3.14/1,000）、属性（a.b）、URL 与代码围栏。
func StreamUnitBoundary(src string, curBytes, targetBytes int, unit StreamUnitKind, streaming bool) int {
	if targetBytes > len(src) {
		targetBytes = len(src)
	}
	if curBytes >= targetBytes {
		return curBytes
	}
	switch unit {
	case StreamUnitLetter:
		return snapRuneFloor(src, targetBytes)
	case StreamUnitWord:
		return snapStreamWord(src, curBytes, targetBytes, streaming)
	case StreamUnitPhrase:
		return snapStreamPhrase(src, curBytes, targetBytes, streaming)
	default:
		return snapRuneFloor(src, targetBytes)
	}
}

func snapRuneFloor(src string, i int) int {
	if i >= len(src) {
		return len(src)
	}
	for i > 0 && !utf8.RuneStart(src[i]) {
		i--
	}
	return i
}

func isCJKRunic(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func isClosingPunct(r rune) bool {
	switch r {
	case ',', '.', ';', ':', '!', '?', ')', ']', '}', '"', '\'', '…',
		'，', '。', '；', '：', '！', '？', '、', '）', '】', '」', '』', '》', '”', '’':
		return true
	default:
		return false
	}
}

func snapStreamWord(src string, cur, target int, streaming bool) int {
	i := snapRuneFloor(src, cur)
	lastComplete := i
	for i < target {
		r, n := utf8.DecodeRuneInString(src[i:])
		if isCJKRunic(r) {
			next := i + n
			for next < len(src) {
				nr, nn := utf8.DecodeRuneInString(src[next:])
				if !isClosingPunct(nr) {
					break
				}
				next += nn
			}
			if next > target {
				break
			}
			lastComplete = next
			i = next
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' {
			next := i + n
			if next > target {
				break
			}
			lastComplete = next
			i = next
			continue
		}
		wordEnd := i + n
		for wordEnd < len(src) {
			wr, wn := utf8.DecodeRuneInString(src[wordEnd:])
			if wr == ' ' || wr == '\t' || wr == '\n' || isCJKRunic(wr) {
				break
			}
			wordEnd += wn
		}
		hasDelimiter := wordEnd < len(src)
		for wordEnd < len(src) && (src[wordEnd] == ' ' || src[wordEnd] == '\t') {
			wordEnd++
		}
		if streaming && !hasDelimiter && wordEnd-i < 24 {
			break
		}
		if wordEnd > target {
			break
		}
		lastComplete = wordEnd
		i = wordEnd
	}
	if !streaming && target >= len(src) {
		return len(src)
	}
	return lastComplete
}

func isPhrasePunct(src string, at int, r rune) bool {
	switch r {
	case '，', '。', '；', '：', '！', '？', '…':
		return true
	case ',', '.', ';', ':', '!', '?':
		if r == '.' || r == ',' || r == ':' {
			_, n := utf8.DecodeRuneInString(src[at:])
			nextAt := at + n
			if at > 0 && nextAt < len(src) {
				pr, _ := utf8.DecodeLastRuneInString(src[:at])
				nr, _ := utf8.DecodeRuneInString(src[nextAt:])
				if unicode.IsDigit(pr) && unicode.IsDigit(nr) {
					return false
				}
				if r == '.' && isIdentRune(pr) && isIdentRune(nr) {
					return false
				}
				if r == ':' && (nr == '/' || unicode.IsDigit(nr)) {
					return false
				}
			}
		}
		return true
	default:
		return false
	}
}

func isIdentRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func inUnclosedCodeFence(src string, pos int) bool {
	fences := 0
	for i := 0; i < pos; {
		nl := strings.IndexByte(src[i:pos], '\n')
		end := pos
		if nl >= 0 {
			end = i + nl
		}
		trimmed := strings.TrimLeft(src[i:end], " \t")
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fences++
		}
		if nl < 0 {
			break
		}
		i = end + 1
	}
	return fences%2 == 1
}

func snapStreamPhrase(src string, cur, target int, streaming bool) int {
	if inUnclosedCodeFence(src, cur) {
		return snapRuneFloor(src, target)
	}
	i := snapRuneFloor(src, cur)
	lastComplete := i
	for i < target {
		r, n := utf8.DecodeRuneInString(src[i:])
		if r == '\n' {
			next := i + n
			if next <= target {
				lastComplete = next
			}
			i = next
			continue
		}
		if isPhrasePunct(src, i, r) {
			next := i + n
			for next < len(src) {
				nr, nn := utf8.DecodeRuneInString(src[next:])
				if nr == '"' || nr == '\'' || nr == ')' || nr == ']' || nr == '”' || nr == '’' || nr == '）' || nr == '」' || nr == '》' {
					next += nn
					continue
				}
				break
			}
			for next < len(src) && src[next] == ' ' {
				next++
			}
			if next <= target {
				lastComplete = next
			}
			i = next
			continue
		}
		i += n
	}
	if !streaming && target >= len(src) {
		return len(src)
	}
	return lastComplete
}

// ByteOffsetAtRune 返回 src 中第 runeIdx 个 rune 对应的字节偏移（越界时返回 len(src)）。
func ByteOffsetAtRune(src string, runeIdx int) int {
	if runeIdx <= 0 {
		return 0
	}
	count := 0
	for i := range src {
		if count == runeIdx {
			return i
		}
		count++
	}
	return len(src)
}

const streamIdleClearDelay = 120 * time.Millisecond

// StreamBufferPacer 实现 0.4s 缓冲平滑节拍、停顿 120ms 自动清尾与流结束 0.3s 收尾推进，同时维护前沿浮点游标 FrontRunes。
type StreamBufferPacer struct {
	FrontRunes     float64
	Rate           float64
	LastAt         time.Time
	EndAt          time.Time
	LastTotalRunes int
	LastGrowthAt   time.Time
}

// Advance 根据已到达总字数 totalRunes、是否仍在流式到达 streaming 与配置推进一帧，返回新前沿与是否还需续帧。
func (p *StreamBufferPacer) Advance(now time.Time, totalRunes int, streaming bool, cfg StreamTextConfig) (front float64, needMore bool) {
	return p.AdvanceWithRush(now, totalRunes, streaming, cfg, 0)
}

// AdvanceWithRush 与 Advance 相同，并在流结束时按 rush（>0 时）收缩残余积压与清尾时长，避免聊天底栏久等。
func (p *StreamBufferPacer) AdvanceWithRush(now time.Time, totalRunes int, streaming bool, cfg StreamTextConfig, rush time.Duration) (front float64, needMore bool) {
	dt := 0.016
	if !p.LastAt.IsZero() {
		raw := now.Sub(p.LastAt).Seconds()
		if raw >= 0 {
			dt = min(0.05, raw)
		}
	}
	p.LastAt = now

	if totalRunes > p.LastTotalRunes {
		p.LastTotalRunes = totalRunes
		p.LastGrowthAt = now
	} else if p.LastGrowthAt.IsZero() && totalRunes > 0 {
		p.LastTotalRunes = totalRunes
		p.LastGrowthAt = now
	}

	speed := float64(cfg.ActiveSpeed())
	if speed < 20 {
		speed = 110
	}
	tail := cfg.FrontTailRunes()
	maxFront := float64(totalRunes) + tail

	if streaming {
		p.EndAt = time.Time{}
		backlog := float64(totalRunes) - p.FrontRunes
		if backlog > 0 {
			// 保持约 0.4s 缓冲抹平突发与卡顿：target = max(0.4*speed, backlog/0.4)，平滑追踪。
			target := max(0.4*speed, backlog/0.4)
			if p.Rate <= 0 {
				p.Rate = target
			} else {
				p.Rate += (target - p.Rate) * min(1.0, dt*5.0)
			}
			p.FrontRunes = min(float64(totalRunes), p.FrontRunes+p.Rate*dt)
			return p.FrontRunes, p.FrontRunes < float64(totalRunes) || tail > 0
		}
		if tail <= 0 || totalRunes <= 0 || p.FrontRunes >= maxFront {
			return p.FrontRunes, false
		}
		// 文本暂停增长超过停顿阈值（如转去工具调用或网络卡顿）时，前沿自动平滑滑过末尾清尾并停钟 0fps。
		if !p.LastGrowthAt.IsZero() && now.Sub(p.LastGrowthAt) >= streamIdleClearDelay {
			clearRate := max(speed, math.Max(90, tail/0.30))
			p.FrontRunes = min(maxFront, p.FrontRunes+clearRate*dt)
		}
		return p.FrontRunes, p.FrontRunes < maxFront
	}

	// 流结束后：文本积压在收尾窗内放完，随后前沿滑过末尾清尾（指定 rush 时优先按 rush 收敛）。
	if p.EndAt.IsZero() {
		p.EndAt = now
	}
	finishSec := 0.28
	clearSec := 0.32
	if rush > 0 {
		rs := max(0.06, rush.Seconds())
		finishSec = min(finishSec, rs*0.75)
		clearSec = min(clearSec, rs*0.85)
	}
	if p.FrontRunes < float64(totalRunes) {
		backlog := float64(totalRunes) - p.FrontRunes
		target := max(speed, backlog/finishSec)
		if p.Rate <= 0 {
			p.Rate = target
		} else {
			p.Rate += (target - p.Rate) * min(1.0, dt*10.0)
		}
		p.FrontRunes = min(maxFront, p.FrontRunes+p.Rate*dt)
	} else if p.FrontRunes < maxFront {
		clearRate := max(speed, math.Max(90, tail/clearSec))
		p.FrontRunes = min(maxFront, p.FrontRunes+clearRate*dt)
	}
	return p.FrontRunes, p.FrontRunes < maxFront
}
