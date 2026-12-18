// session_cost.go 提供会话悬停卡的按模型费用估算（含长上下文分档）与数字/时间格式化辅助函数。
package sessions

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/llm/catalog"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
)

type selectedPricingRates struct {
	input      float64
	output     float64
	cacheRead  float64
	cacheWrite float64
}

func selectPricingRates(usage session.Usage, pricing *llm.ModelPricing) selectedPricingRates {
	contextTokens := float64(usage.Input + usage.CacheRead + usage.CacheWrite)
	var chosen *llm.PricingTier
	for i := range pricing.Tiers {
		t := &pricing.Tiers[i]
		if contextTokens > t.AboveTokens {
			if chosen == nil || t.AboveTokens > chosen.AboveTokens {
				chosen = t
			}
		}
	}
	input := pricing.Input
	output := pricing.Output
	cacheReadPtr := pricing.CacheRead
	cacheWritePtr := pricing.CacheWrite
	if chosen != nil {
		input = chosen.Input
		output = chosen.Output
		if chosen.CacheRead != nil {
			cacheReadPtr = chosen.CacheRead
		}
		if chosen.CacheWrite != nil {
			cacheWritePtr = chosen.CacheWrite
		}
	}
	cacheRead := input
	if cacheReadPtr != nil {
		cacheRead = *cacheReadPtr
	}
	cacheWrite := input
	if cacheWritePtr != nil {
		cacheWrite = *cacheWritePtr
	}
	return selectedPricingRates{
		input:      input,
		output:     output,
		cacheRead:  cacheRead,
		cacheWrite: cacheWrite,
	}
}

func computeUsageCost(usage session.Usage, pricing *llm.ModelPricing) float64 {
	if pricing == nil {
		return 0
	}
	rates := selectPricingRates(usage, pricing)
	perMillion := func(tokens int, rate float64) float64 {
		return (float64(tokens) * rate) / 1_000_000.0
	}
	return perMillion(usage.Input, rates.input) +
		perMillion(usage.Output, rates.output) +
		perMillion(usage.CacheRead, rates.cacheRead) +
		perMillion(usage.CacheWrite, rates.cacheWrite)
}

func (a *view) resolveComposerModelPricing(model state.ComposerModel) *llm.ModelPricing {
	var provs []llm.ProviderConfig
	if a.host != nil && a.host.AllDisplayProviders != nil {
		provs = a.host.AllDisplayProviders()
	}
	return resolveModelPricing(model.Id, provs)
}

func resolveModelPricing(modelKey string, providers []llm.ProviderConfig) *llm.ModelPricing {
	key := strings.TrimSpace(modelKey)
	if key == "" {
		return nil
	}
	var providerID, modelID string
	if idx := strings.Index(key, "/"); idx >= 0 {
		providerID = key[:idx]
		modelID = key[idx+1:]
	} else {
		modelID = key
	}
	// ChatGPT 订阅套餐固定零费用计价，即使后续退出登录移除该供应商也不回落到按量目录价。
	if providerID == "chatgpt" {
		return llm.ZeroPricing()
	}

	var matchedBaseURL string
	for _, p := range providers {
		if providerID != "" && p.ID != providerID {
			continue
		}
		for _, m := range p.Models {
			if m.ModelID == modelID || p.ID+"/"+m.ModelID == key {
				if m.Pricing != nil {
					return m.Pricing
				}
				if matchedBaseURL == "" {
					matchedBaseURL = p.BaseURL
				}
			}
		}
	}
	// 第二轮不限 providerID，兼容历史消息只写了裸 modelID 或更换了 providerID 的场景。
	for _, p := range providers {
		for _, m := range p.Models {
			if m.ModelID == modelID || m.ModelID == key {
				if m.Pricing != nil {
					return m.Pricing
				}
				if matchedBaseURL == "" {
					matchedBaseURL = p.BaseURL
				}
			}
		}
	}
	if entry, ok := catalog.CatalogModelFor(matchedBaseURL, modelID); ok {
		return catalog.CatalogPricing(entry.Model)
	}
	return nil
}

func sessionFreshTokens(stats session.Stats) int {
	return stats.Input + stats.Output + stats.CacheWrite
}

func estimateSessionCost(stats session.Stats, providers []llm.ProviderConfig) (cost float64, priced bool) {
	for modelKey, usage := range stats.ByModel {
		if usage.Input+usage.Output+usage.CacheRead+usage.CacheWrite == 0 {
			continue
		}
		pricing := resolveModelPricing(modelKey, providers)
		if pricing == nil {
			continue
		}
		cost += computeUsageCost(usage, pricing)
		priced = true
	}
	return cost, priced
}

func FormatSessionCost(stats session.Stats, providers []llm.ProviderConfig, m locales.Messages) (text string, priced bool) {
	cost, hasPrice := estimateSessionCost(stats, providers)
	if hasPrice {
		return formatPricedCost(cost), true
	}
	if sessionFreshTokens(stats) > 0 {
		return m.SessionCardUnpriced(), false
	}
	return "–", false
}

func formatPricedCost(cost float64) string {
	if cost <= 0 {
		return "$0.00"
	}
	if cost < 0.005 {
		return "<$0.01"
	}
	return formatUSD(cost)
}

// formatSessionSpendOrEstimate 优先使用逐请求落盘的 spend 账本真实累计费用（避免多轮聚合误触单次长上下文阶梯价），
// 当会话尚无已计价账本记录时回落到按消息用量估算。
func FormatSessionSpendOrEstimate(
	stats session.Stats,
	spend session.SpendSummary,
	hasSpend bool,
	providers []llm.ProviderConfig,
	m locales.Messages,
) (text string, priced bool) {
	if hasSpend && spend.Entries > 0 && spend.UnpricedCount < spend.Entries {
		return formatPricedCost(spend.TotalCost), true
	}
	return FormatSessionCost(stats, providers, m)
}

// resolveSessionCardPositiveCost 仅在存在真实正计费金额（> 0）时返回格式化金额，
// 未定价或零元订阅模型一律返回空字符串，供极简悬停卡按需轻带价格。
func resolveSessionCardPositiveCost(
	stats session.Stats,
	spend session.SpendSummary,
	hasSpend bool,
	providers []llm.ProviderConfig,
) string {
	if hasSpend && spend.Entries > 0 && spend.UnpricedCount < spend.Entries {
		if spend.TotalCost > 0 {
			return formatPricedCost(spend.TotalCost)
		}
		return ""
	}
	cost, priced := estimateSessionCost(stats, providers)
	if priced && cost > 0 {
		return formatPricedCost(cost)
	}
	return ""
}

func (a *view) ensureSessionCardStats(summary session.Summary) (session.Stats, session.SpendSummary, bool, bool) {
	hc := &a.app.SessionList.HoverCard
	if hc.StatsCache == nil {
		hc.StatsCache = map[string]state.CachedSessionStats{}
	}
	if cached, ok := hc.StatsCache[summary.ID]; ok && cached.Loaded && cached.UpdatedAt == summary.UpdatedAt {
		return cached.Stats, cached.Spend, cached.HasSpend, true
	}
	if a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.Store == nil {
		var st session.Stats
		if v := a.app.Views[summary.ID]; v != nil {
			for _, msg := range v.Messages {
				st.MessageCount++
				if msg.Mine {
					st.Turns++
				} else {
					st.Steps++
				}
			}
			hc.StatsCache[summary.ID] = state.CachedSessionStats{UpdatedAt: summary.UpdatedAt, Stats: st, Loaded: true}
			return st, session.SpendSummary{}, false, true
		}
		return session.Stats{}, session.SpendSummary{}, false, false
	}
	if hc.StatsLoading == nil {
		hc.StatsLoading = map[string]int64{}
	}
	loadStamp := summary.UpdatedAt
	if loadStamp == 0 {
		loadStamp = 1
	}
	if loadingAt, busy := hc.StatsLoading[summary.ID]; busy && loadingAt == loadStamp {
		if cached, ok := hc.StatsCache[summary.ID]; ok && cached.Loaded {
			return cached.Stats, cached.Spend, cached.HasSpend, true
		}
		return session.Stats{}, session.SpendSummary{}, false, false
	}
	hc.CancelLoad()
	ctx, cancel := context.WithCancel(context.Background())
	hc.LoadCancel = cancel
	hc.StatsLoading[summary.ID] = loadStamp

	sid := summary.ID
	updatedAt := summary.UpdatedAt
	store, update := a.app.RT.Data.Store, a.app.RT.Dispatch
	go func() {
		st, err := store.Stats(ctx, sid)
		var spend session.SpendSummary
		hasSpend := false
		if err == nil && ctx.Err() == nil {
			if sp, spErr := store.SessionSpend(ctx, sid); spErr == nil && sp.Entries > 0 {
				spend = sp
				hasSpend = true
			}
		}
		canceled := ctx.Err() != nil
		update(func() {
			if a.app.SessionList.HoverCard.StatsLoading[sid] == loadStamp {
				delete(a.app.SessionList.HoverCard.StatsLoading, sid)
			}
			if canceled || err != nil {
				return
			}
			if a.app.SessionList.HoverCard.StatsCache == nil {
				a.app.SessionList.HoverCard.StatsCache = map[string]state.CachedSessionStats{}
			}
			a.app.SessionList.HoverCard.StatsCache[sid] = state.CachedSessionStats{
				UpdatedAt: updatedAt,
				Stats:     st,
				Spend:     spend,
				HasSpend:  hasSpend,
				Loaded:    true,
			}
			a.app.MainWindow().NotifyHoverCardStats()
			a.app.Signals.Notify(kit.DomainSidebar)
		})
	}()
	if cached, ok := hc.StatsCache[summary.ID]; ok && cached.Loaded {
		return cached.Stats, cached.Spend, cached.HasSpend, true
	}
	return session.Stats{}, session.SpendSummary{}, false, false
}

func formatUSD(amount float64) string {
	rounded := math.Round(amount*100) / 100
	whole := int(rounded)
	cents := int(math.Round((rounded - float64(whole)) * 100))
	if cents >= 100 {
		whole++
		cents -= 100
	}
	return fmt.Sprintf("$%s.%02d", display.FormatGroupedInt(whole), cents)
}

func FormatCardTokens(count int) string {
	switch {
	case count >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(count)/1e9)
	case count >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(count)/1e6)
	case count >= 1_000:
		return fmt.Sprintf("%.1fk", float64(count)/1e3)
	default:
		return fmt.Sprintf("%d", count)
	}
}

func FormatCardCacheRate(reply session.Usage) string {
	sent := reply.Input + reply.CacheRead + reply.CacheWrite
	if sent <= 0 {
		return "–"
	}
	rate := float64(reply.CacheRead) / float64(sent)
	whole := int(math.Round(rate * 100))
	if whole == 100 && rate < 1 {
		return fmt.Sprintf("%.1f%%", math.Floor(rate*1000)/10)
	}
	return fmt.Sprintf("%d%%", whole)
}

func formatCardWhen(at, now time.Time, m locales.Messages) string {
	localAt := at.Local()
	localNow := now.Local()
	days := int(localNow.Sub(localAt).Hours() / 24)
	if days <= 0 && localNow.YearDay() == localAt.YearDay() && localNow.Year() == localAt.Year() {
		return localAt.Format("15:04")
	}
	if days <= 1 && localNow.Sub(localAt) < 48*time.Hour && localNow.AddDate(0, 0, -1).YearDay() == localAt.YearDay() {
		return m.SessionCardYesterday()
	}
	if days < 1 {
		days = 1
	}
	if days < 30 {
		return m.SessionCardDaysAgo(days)
	}
	return fmt.Sprintf("%d/%d", int(localAt.Month()), localAt.Day())
}

func cardFolderName(path string) string {
	clean := strings.TrimRight(strings.TrimSpace(path), `/\`)
	if clean == "" {
		return ""
	}
	base := filepath.Base(clean)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return clean
	}
	return base
}
