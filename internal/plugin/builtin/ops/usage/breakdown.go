// breakdown.go 计算使用统计的 10 类 Token 构成、4 段耗时构成（含归档会话数/轮次/工具数）与 8 类缓存未命中明细。
package usage

import (
	"math"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const unixMillisThreshold int64 = 1_000_000_000_000

// AllMissCauses 按稳定展示顺序枚举全部 8 类缓存未命中原因。
var AllMissCauses = []CacheMissCause{
	MissCauseTools,
	MissCausePrompt,
	MissCauseRewrite,
	MissCauseProvider,
	MissCauseCompaction,
	MissCauseRewind,
	MissCauseModel,
	MissCauseUnknown,
}

func computeTokenBreakdown(rows []pluginsdk.UsageSpendRecord) TokenBreakdown {
	keys := []string{
		"system", "instructions", "skills", "tool_defs",
		"user", "injected", "assistant", "tool_results",
		"output_thinking", "output_reply",
	}
	sums := make([]float64, len(keys))
	var promptTot, cacheRead, cacheWrite, uncachedInput int64

	add := func(idx int, p *float64) {
		if p != nil && !math.IsNaN(*p) && !math.IsInf(*p, 0) && *p > 0 {
			sums[idx] += *p
		}
	}
	for _, r := range rows {
		inT := int64(max(0, r.InputTokens))
		crT := int64(max(0, r.CacheReadTokens))
		cwT := int64(max(0, r.CacheWriteTokens))
		promptTot += inT + crT + cwT
		cacheRead += crT
		cacheWrite += cwT
		uncachedInput += inT
		if r.Parts != nil {
			add(0, r.Parts.System)
			add(1, r.Parts.Instructions)
			add(2, r.Parts.Skills)
			add(3, r.Parts.ToolDefs)
			add(4, r.Parts.User)
			add(5, r.Parts.Injected)
			add(6, r.Parts.Assistant)
			add(7, r.Parts.ToolResults)
			add(8, r.Parts.OutputThinking)
			add(9, r.Parts.OutputReply)
		}
	}
	var total float64
	for _, v := range sums {
		total += v
	}
	slicesOut := make([]PartSlice, len(keys))
	for i, k := range keys {
		share := 0.0
		if total > 0 {
			share = sums[i] / total
		}
		slicesOut[i] = PartSlice{Key: k, Value: sums[i], Share: share}
	}
	var cacheShare, cacheWriteShare, uncachedShare float64
	if promptTot > 0 {
		denom := float64(promptTot)
		cacheShare = float64(cacheRead) / denom
		cacheWriteShare = float64(cacheWrite) / denom
		uncachedShare = float64(uncachedInput) / denom
	}
	return TokenBreakdown{
		Slices:             slicesOut,
		TotalParts:         total,
		PromptTotal:        promptTot,
		CacheReadTokens:    cacheRead,
		CacheWriteTokens:   cacheWrite,
		UncachedTokens:     uncachedInput,
		CacheInputShare:    cacheShare,
		CacheWriteShare:    cacheWriteShare,
		UncachedInputShare: uncachedShare,
	}
}

func normalizeSessionTimeMS(raw int64) int64 {
	if raw <= 0 {
		return 0
	}
	// 兼容 pluginsdk.SessionSummary.Updated 既可能传 Unix 秒也可能传宿主毫秒时间戳。
	if raw < unixMillisThreshold {
		return raw * 1000
	}
	return raw
}

func isSessionArchived(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "archived")
}

func computeTimingBreakdown(rows []pluginsdk.UsageSpendRecord, sessions []pluginsdk.SessionSummary, fromMs, toMs int64, unfilteredMeta bool) TimingBreakdown {
	var tb TimingBreakdown
	activeSIDs := map[string]bool{}
	maxTurnsBySID := map[string]int{}

	for _, r := range rows {
		if sid := strings.TrimSpace(r.SessionID); sid != "" {
			activeSIDs[sid] = true
			if r.Turns != nil && *r.Turns > maxTurnsBySID[sid] {
				maxTurnsBySID[sid] = *r.Turns
			}
		} else if r.Turns != nil && *r.Turns > 0 {
			tb.TotalTurns += *r.Turns
		}
		var waitMS, thinkMS, durMS int64
		if r.FirstTokenMS != nil && *r.FirstTokenMS > 0 {
			waitMS = *r.FirstTokenMS
		}
		if r.ThinkingMS != nil && *r.ThinkingMS > 0 {
			thinkMS = *r.ThinkingMS
		}
		if r.DurationMS != nil && *r.DurationMS > 0 {
			durMS = *r.DurationMS
		}
		replyMS := durMS - waitMS - thinkMS
		if replyMS < 0 {
			if r.StreamMS != nil && *r.StreamMS > 0 {
				replyMS = max(int64(0), *r.StreamMS-thinkMS)
			} else {
				replyMS = 0
			}
		}
		tb.WaitFirstMS += waitMS
		tb.ThinkingMS += thinkMS
		tb.ReplyMS += replyMS
		if r.ToolMS != nil && *r.ToolMS > 0 {
			tb.ToolMS += *r.ToolMS
		}
		if r.Tools != nil && *r.Tools > 0 {
			tb.TotalTools += *r.Tools
		}
		if r.ToolErrors != nil && *r.ToolErrors > 0 {
			tb.TotalToolErrors += *r.ToolErrors
		}
	}
	for _, n := range maxTurnsBySID {
		tb.TotalTurns += n
	}

	countedSIDs := map[string]bool{}
	for _, s := range sessions {
		matched := activeSIDs[s.ID]
		if !matched && unfilteredMeta {
			ts := normalizeSessionTimeMS(s.Updated)
			inRange := (fromMs <= 0 || ts >= fromMs) && (toMs <= 0 || ts <= toMs)
			matched = inRange && ts > 0
		}
		if matched {
			countedSIDs[s.ID] = true
			tb.SessionCount++
			if isSessionArchived(s.Status) {
				tb.ArchivedSessions++
			}
		}
	}
	for sid := range activeSIDs {
		if !countedSIDs[sid] {
			tb.SessionCount++
		}
	}

	tb.TotalMS = tb.WaitFirstMS + tb.ThinkingMS + tb.ReplyMS + tb.ToolMS
	vals := []struct {
		key string
		val float64
	}{
		{"wait_first", float64(tb.WaitFirstMS)},
		{"thinking", float64(tb.ThinkingMS)},
		{"reply", float64(tb.ReplyMS)},
		{"tools", float64(tb.ToolMS)},
	}
	tb.Slices = make([]PartSlice, len(vals))
	for i, item := range vals {
		share := 0.0
		if tb.TotalMS > 0 {
			share = item.val / float64(tb.TotalMS)
		}
		tb.Slices[i] = PartSlice{Key: item.key, Value: item.val, Share: share}
	}
	return tb
}

func computeCacheMiss(rows []pluginsdk.UsageSpendRecord) CacheMissSummary {
	summary := CacheMissSummary{Threshold: CacheMissThreshold}
	byCause := make(map[CacheMissCause]*CacheMissCauseStat, len(AllMissCauses))
	for _, c := range AllMissCauses {
		byCause[c] = &CacheMissCauseStat{Cause: c}
	}
	for _, r := range rows {
		summary.TotalPrompt += int64(max(0, r.InputTokens) + max(0, r.CacheReadTokens) + max(0, r.CacheWriteTokens))
		if r.MissTokens == nil || *r.MissTokens < CacheMissThreshold {
			continue
		}
		cause := MissCauseUnknown
		if r.MissCause != nil && *r.MissCause != "" {
			cause = CacheMissCause(*r.MissCause)
		}
		st, ok := byCause[cause]
		if !ok {
			st = byCause[MissCauseUnknown]
		}
		mt := int64(*r.MissTokens)
		mc := 0.0
		if r.MissCost != nil {
			mc = safeCost(*r.MissCost)
		}
		summary.MissCount++
		summary.TotalMissTokens += mt
		summary.TotalMissCost += mc
		st.Count++
		st.MissTokens += mt
		st.MissCost += mc
	}
	if summary.TotalPrompt > 0 {
		summary.MissRate = float64(summary.TotalMissTokens) / float64(summary.TotalPrompt)
	}
	summary.ByCause = make([]CacheMissCauseStat, 0, len(AllMissCauses))
	for _, c := range AllMissCauses {
		st := *byCause[c]
		if summary.TotalMissTokens > 0 {
			st.Share = float64(st.MissTokens) / float64(summary.TotalMissTokens)
		}
		summary.ByCause = append(summary.ByCause, st)
	}
	slices.SortStableFunc(summary.ByCause, func(a, b CacheMissCauseStat) int {
		if a.MissTokens > b.MissTokens {
			return -1
		}
		if a.MissTokens < b.MissTokens {
			return 1
		}
		return 0
	})
	return summary
}
