// chat_running_metrics.go 追踪流式输出速率滑动窗口、运行阶段状态与思考球情绪短语。
package running

import (
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/i18n"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/infra/locales"
)

const (
	runningRowStall        = 2 * time.Second
	runningStreamStall     = 4 * time.Second
	runningSilentThreshold = 15 * time.Second
	runningPhraseInterval  = 4200 * time.Millisecond
	runningLongPatience    = 45 * time.Second
	runningToolHold        = 2 * time.Second
	runningAnswerChars     = 150

	charsPerToken  = 3.5
	liveRateWindow = 4 * time.Second
	liveRateSettle = 1200 * time.Millisecond
)

var (
	MoodPhrases = map[string][]string{
		"listening":  {"Reading up", "Skimming", "Digging in", "Getting the lay of it", "Poking around the source"},
		"composing":  {"Writing", "Drafting", "Putting it down", "Getting it on paper", "Laying down code"},
		"shaping":    {"Reworking", "Editing", "Reshaping it", "Moving things around", "Knocking it into shape"},
		"working":    {"Running it", "Kicking it off", "Letting it rip", "Waiting on the shell", "Turning the crank"},
		"searching":  {"Hunting", "Rummaging", "Casting about", "Following the thread", "Combing through"},
		"solving":    {"Proving it", "Running the gauntlet", "Making sure", "Putting it through its paces"},
		"connecting": {"Having a look", "Reaching out"},
		"weaving":    {"Plotting", "Lining it up", "Sketching the order", "Working out the steps"},
		"breathing":  {"Thinking", "Mulling", "Turning it over", "Chewing on it", "Working it out", "Pondering"},
	}
	longPhrases     = []string{"Still at it", "This one's stubborn", "Taking its time", "Nearly there", "Wrestling with it"}
	runningTestHint = regexp.MustCompile(`(?i)\b(test|jest|vitest|pytest|spec|coverage)\b`)
)

func EstimateTokens(text string) int {
	return int(math.Round(float64(utf8.RuneCountInString(text)) / charsPerToken))
}

func replyActiveBytesAndChars(m *state.ChatMessage) (totalBytes, producedChars, draftChars int) {
	if m == nil {
		return 0, 0, 0
	}
	if strings.TrimSpace(m.Text) != "" {
		n := utf8.RuneCountInString(m.Text)
		totalBytes += len(m.Text)
		producedChars += n
		draftChars += n
	}
	if strings.TrimSpace(m.Thinking) != "" {
		n := utf8.RuneCountInString(m.Thinking)
		totalBytes += len(m.Thinking)
		producedChars += n
		draftChars += n
	}
	for _, tc := range m.ToolCalls {
		if tc.PartialInput != "" {
			totalBytes += len(tc.PartialInput)
			draftChars += utf8.RuneCountInString(tc.PartialInput)
		} else if len(tc.Input) > 0 {
			totalBytes += len(tc.Input)
			draftChars += utf8.RuneCountInString(string(tc.Input))
		}
	}
	return totalBytes, producedChars, draftChars
}

type latestCallInfo struct {
	name       string
	summary    string
	finishedAt time.Time
	running    bool
	ok         bool
}

func ensureTurnRunIdentity(run *state.TurnRunMetrics, turnMsgs []*state.ChatMessage, m *state.ChatMessage, now time.Time) {
	if run == nil || m == nil {
		return
	}
	turnKey := m.Id
	turnStart := m.RunStartedAt
	if len(turnMsgs) > 0 && turnMsgs[0] != nil {
		turnKey = turnMsgs[0].Id
		if !turnMsgs[0].RunStartedAt.IsZero() {
			turnStart = turnMsgs[0].RunStartedAt
		}
	}
	if run.TurnKey != turnKey {
		*run = state.TurnRunMetrics{TurnKey: turnKey}
	}
	if !turnStart.IsZero() && (run.StartedAt.IsZero() || turnStart.Before(run.StartedAt)) {
		run.StartedAt = turnStart
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = now
	}
	if len(turnMsgs) > 0 && turnMsgs[0] != nil && turnMsgs[0].RunStartedAt.IsZero() {
		turnMsgs[0].RunStartedAt = run.StartedAt
	}
	if m.RunStartedAt.IsZero() {
		m.RunStartedAt = now
	}
}

func observeTurnProgress(run *state.TurnRunMetrics, turnMsgs []*state.ChatMessage, m *state.ChatMessage, now time.Time) {
	if run == nil || m == nil {
		return
	}
	ensureTurnRunIdentity(run, turnMsgs, m, now)

	totalBytes, producedChars, draftChars := replyActiveBytesAndChars(m)
	stepCount := len(turnMsgs)
	// 本轮进展：新增步骤消息或当前步草稿增长均重置静默计时（对齐 RunningIndicator useQuietFor）。
	if run.ProgressAt.IsZero() {
		run.ProgressAt = now
		run.ProgressStep = stepCount
		run.ProgressLen = totalBytes
		run.TraceMsgID = m.Id
		run.TraceChars = draftChars
	} else if stepCount != run.ProgressStep || totalBytes != run.ProgressLen {
		run.ProgressAt = now
		run.ProgressStep = stepCount
		run.ProgressLen = totalBytes
		run.SeenProgress = true
		if run.TraceMsgID != m.Id {
			run.TraceMsgID = m.Id
			run.TraceChars = 0
		}
		if grew := draftChars - run.TraceChars; grew > 0 {
			run.Arrivals = anim.AppendTextArrival(run.Arrivals, now, grew)
		}
		run.TraceChars = draftChars
	}

	proseChars := utf8.RuneCountInString(m.Text)
	if run.ProseAt.IsZero() || run.ProseMsgID != m.Id || proseChars != run.ProseLen {
		run.ProseMsgID = m.Id
		run.ProseLen = proseChars
		run.ProseAt = now
	}

	// 实时速率：跨步保持上一次可信读数；切步字数回落时仅重置采样窗，待 1.2s 攒稳后再替换（对齐 useLiveRate）。
	if producedChars > 0 {
		run.RateSamples = PushRateSample(run.RateSamples, now, producedChars)
		if rateTrustworthy(run.RateSamples) {
			run.LiveRate = rateFrom(run.RateSamples)
		}
	} else if len(run.RateSamples) > 0 {
		run.RateSamples = PushRateSample(run.RateSamples, now, 0)
	}
}

func PushRateSample(samples []state.RateSample, at time.Time, chars int) []state.RateSample {
	if n := len(samples); n > 0 {
		last := samples[n-1]
		if chars < last.Chars {
			return []state.RateSample{{At: at, Chars: chars}}
		}
		if !at.After(last.At) {
			samples[n-1] = state.RateSample{At: at, Chars: chars}
			return trimIdleRateHead(samples)
		}
		// 字符数未增长时仅原地刷新尾部心跳时间戳，避免动画帧堆叠大量同字数样本把增长基线错移到新字到达前夕。
		if chars == last.Chars && n >= 2 && samples[n-2].Chars == chars {
			samples[n-1].At = at
			return trimRateWindow(samples, at)
		}
		// 新字到达时移除此前等待期间的冗余同字数尾点，保持真实字符到达时间戳参与速率计算。
		if chars > last.Chars && n >= 2 && samples[n-2].Chars == last.Chars {
			samples = samples[:n-1]
		}
	}
	next := append(samples, state.RateSample{At: at, Chars: chars})
	return trimRateWindow(next, at)
}

func trimRateWindow(next []state.RateSample, at time.Time) []state.RateSample {
	cutoff := at.Add(-liveRateWindow)
	firstInside := len(next)
	for i, s := range next {
		if !s.At.Before(cutoff) {
			firstInside = i
			break
		}
	}
	if len(next)-firstInside >= 2 {
		next = compactRateSamples(next[firstInside:])
	} else if len(next) > 2 {
		next = compactRateSamples(next[len(next)-2:])
	}
	return trimIdleRateHead(next)
}

func trimIdleRateHead(samples []state.RateSample) []state.RateSample {
	head := 0
	for head+1 < len(samples) && samples[head+1].Chars == samples[head].Chars {
		head++
	}
	if limit := len(samples) - 2; head > limit {
		head = limit
	}
	if head <= 0 {
		return samples
	}
	return compactRateSamples(samples[head:])
}

func compactRateSamples(samples []state.RateSample) []state.RateSample {
	out := make([]state.RateSample, len(samples))
	copy(out, samples)
	return out
}

func rateFrom(samples []state.RateSample) float64 {
	if len(samples) < 2 {
		return 0
	}
	first, last := samples[0], samples[len(samples)-1]
	seconds := last.At.Sub(first.At).Seconds()
	if seconds <= 0 {
		return 0
	}
	chars := last.Chars - first.Chars
	if chars <= 0 {
		return 0
	}
	return float64(chars) / charsPerToken / seconds
}

func rateTrustworthy(samples []state.RateSample) bool {
	if len(samples) < 2 {
		return false
	}
	span := samples[len(samples)-1].At.Sub(samples[0].At)
	return span >= liveRateSettle && rateFrom(samples) > 0
}

func RunningMood(toolName, summary string, retrying, writing bool) string {
	if retrying {
		return "connecting"
	}
	if summary != "" && runningTestHint.MatchString(summary) {
		return "solving"
	}
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name != "" {
		if strings.Contains(name, "todo") || strings.Contains(name, "checklist") || name == "plan" || strings.HasSuffix(name, "_plan") {
			return "weaving"
		}
		switch name {
		case "read", "view":
			return "listening"
		case "write", "create":
			return "composing"
		case "edit", "modify":
			return "shaping"
		case "bash", "command", "watch":
			return "working"
		case "ls", "glob", "grep", "find", "search", "list":
			return "searching"
		case "job":
			return "breathing"
		}
		return "breathing"
	}
	if writing {
		return "composing"
	}
	return "breathing"
}

func runningPhraseForMood(mood string, elapsed time.Duration) string {
	tick := max(0, int(elapsed/runningPhraseInterval))
	if elapsed >= runningLongPatience {
		return longPhrases[tick%len(longPhrases)] + "…"
	}
	pool := MoodPhrases[mood]
	if len(pool) == 0 {
		pool = MoodPhrases["breathing"]
	}
	return pool[tick%len(pool)] + "…"
}

func runningStageStatus(awaiting bool, quiet time.Duration) (text string, warn bool) {
	return runningStageStatusFor(locales.In(i18n.Locale()), awaiting, quiet)
}

func runningStageStatusFor(m locales.Messages, awaiting bool, quiet time.Duration) (text string, warn bool) {
	if awaiting {
		if quiet >= runningSilentThreshold {
			return m.ChatRunningIdleInitial(), true
		}
		return "", false
	}
	if quiet >= runningStreamStall {
		return m.ChatRunningIdleQuiet(int(quiet.Seconds())), quiet >= runningSilentThreshold
	}
	return "", false
}

func nextRunningWake(elapsed, quietFor time.Duration, awaiting bool) time.Duration {
	wait := time.Second - elapsed%time.Second
	if nextPhrase := runningPhraseInterval - elapsed%runningPhraseInterval; nextPhrase < wait {
		wait = nextPhrase
	}
	if elapsed < runningLongPatience {
		if toLong := runningLongPatience - elapsed; toLong < wait {
			wait = toLong
		}
	}
	switch {
	case awaiting && quietFor < runningSilentThreshold:
		if toSilent := runningSilentThreshold - quietFor; toSilent < wait {
			wait = toSilent
		}
	case !awaiting && quietFor < runningStreamStall:
		if toStall := runningStreamStall - quietFor; toStall < wait {
			wait = toStall
		}
	case !awaiting:
		if nextQuietSec := time.Second - quietFor%time.Second; nextQuietSec < wait {
			wait = nextQuietSec
		}
	}
	return wait
}

// effortThrustPulse 对齐旧 Plume models.css @keyframes plume-thrust：
// 周期 1.5s，起得陡（0%→18%）、拖得长（18%→70%），按离滑块远近错开让脉冲往回跑。
func effortThrustPulse(nowMs float64, col, row int, baseIntensity float32) (alpha, scale float32) {
	const periodMs = 1500.0
	delayMs := float64((effortSliderCols-1-col)*34 + row*60)
	phase := math.Mod(nowMs-delayMs, periodMs)
	if phase < 0 {
		phase += periodMs
	}
	t := float32(phase / periodMs)
	switch {
	case t < 0.18:
		k := anim.EasePlumeSoft(t / 0.18)
		return baseIntensity + (1-baseIntensity)*k, 1 + 0.35*k
	case t < 0.70:
		k := anim.EasePlumeSoft((t - 0.18) / 0.52)
		return 1 - (1-baseIntensity)*k, 1.35 - 0.35*k
	default:
		return baseIntensity, 1
	}
}

// TurnRunningCalls 返回本轮已开跑且未完成的调用，按开跑先后排序（对齐 RunningIndicator runningCalls）。
// 参数还在写、排着队或等批准（startedAt 为零）的不算。
func TurnRunningCalls(turnMsgs []*state.ChatMessage) []*state.ToolCallEntry {
	var running []*state.ToolCallEntry
	for _, tm := range turnMsgs {
		for _, tc := range tm.ToolCalls {
			if !tc.Done && !tc.StartedAt.IsZero() {
				running = append(running, tc)
			}
		}
	}
	slices.SortStableFunc(running, func(a, b *state.ToolCallEntry) int { return a.StartedAt.Compare(b.StartedAt) })
	return running
}

// RunningRowShouldHide 判断当前步正文是否应让运行行隐去（对齐 running-line.ts looksLikeAnswer || leadsTheTurn）。
func RunningRowShouldHide(turnMsgs []*state.ChatMessage, m *state.ChatMessage) bool {
	if m == nil || m.Done || len(m.ToolCalls) > 0 {
		return false
	}
	trimmed := strings.TrimSpace(m.Text)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "\n") || utf8.RuneCountInString(trimmed) > runningAnswerChars {
		return true
	}
	for _, tm := range turnMsgs {
		if len(tm.ToolCalls) > 0 {
			return false
		}
	}
	return true
}
