// budget.go 定义上下文窗口预算分档（128k 分界线）、90% 自动压缩阈值与尾部保留窗口边界算法。
package compaction

import "plume/internal/core/llm"

const (
	// LargeWindowBoundary 区分大上下文窗口与小上下文窗口的分档线（128k tokens）。
	LargeWindowBoundary = 128_000
	// IdleCompactThresholdRatio 达到有效预算的 75% 时触发空闲热缓存预压。
	IdleCompactThresholdRatio = 0.75
	// AutoCompactThresholdRatio 达到有效预算的 90% 时触发自动上下文压缩。
	AutoCompactThresholdRatio = 0.90
	// KeepTailRatio 压缩后默认保留尾部最近消息的预算比例（12%）。
	KeepTailRatio = 0.12
	// MinKeepTailMessages 压缩后至少保留的尾部消息条数。
	MinKeepTailMessages = 4
	// MinMessagesToCompact 总消息数不超过 6 条时不触发压缩（压缩收益为负）。
	MinMessagesToCompact = 6
)

// Budget 描述指定模型窗口的输入有效预算、空闲热压缩水位、自动压缩触发线与尾部保留预算。
type Budget struct {
	WindowTokens         int
	ReserveOutput        int
	EffectiveInput       int
	IdleTriggerThreshold int
	TriggerThreshold     int
	KeepTailBudget       int
}

// ComputeBudget 按模型上下文窗口大小（128k 分档）计算安全输入预算与压缩阈值。
func ComputeBudget(windowTokens int) Budget {
	return ComputeBudgetWithTiers(windowTokens, nil)
}

// ComputeBudgetWithTiers 在 ComputeBudget 基础上感知模型阶梯定价分档：
// 当存在不低于 128_000（LargeWindowBoundary）的定价分档线时，取最低分档线来收敛空闲热压缩水位、
// 自动压缩触发线与尾部保留预算，避免长窗口模型在触发压缩前跨入高价阶梯计费区。
func ComputeBudgetWithTiers(windowTokens int, tiers []llm.PricingTier) Budget {
	if windowTokens <= 0 {
		windowTokens = LargeWindowBoundary
	}
	var reserve int
	if windowTokens >= LargeWindowBoundary {
		reserve = min(16_384, windowTokens/8)
	} else {
		reserve = min(8_192, windowTokens/5)
	}
	eff := max(4096, windowTokens-reserve)
	idleTrigger := int(float64(eff) * IdleCompactThresholdRatio)
	trigger := int(float64(eff) * AutoCompactThresholdRatio)
	keep := max(4096, int(float64(eff)*KeepTailRatio))

	if tierCeiling := lowestEligiblePricingTier(tiers); tierCeiling > 0 && tierCeiling < windowTokens {
		tierReserve := min(16_384, tierCeiling/8)
		tierEff := max(4096, tierCeiling-tierReserve)
		if tierIdle := int(float64(tierEff) * IdleCompactThresholdRatio); tierIdle < idleTrigger {
			idleTrigger = tierIdle
		}
		if tierTrigger := int(float64(tierEff) * AutoCompactThresholdRatio); tierTrigger < trigger {
			trigger = tierTrigger
		}
		if tierKeep := max(4096, int(float64(tierEff)*KeepTailRatio)); tierKeep < keep {
			keep = tierKeep
		}
	}
	return Budget{
		WindowTokens:         windowTokens,
		ReserveOutput:        reserve,
		EffectiveInput:       eff,
		IdleTriggerThreshold: idleTrigger,
		TriggerThreshold:     trigger,
		KeepTailBudget:       keep,
	}
}

func lowestEligiblePricingTier(tiers []llm.PricingTier) int {
	best := 0
	for _, t := range tiers {
		if t.AboveTokens < float64(LargeWindowBoundary) {
			continue
		}
		n := int(t.AboveTokens)
		if best == 0 || n < best {
			best = n
		}
	}
	return best
}

// PricingTiers 从可选模型定价中提取阶梯定价分档列表。
func PricingTiers(p *llm.ModelPricing) []llm.PricingTier {
	if p == nil {
		return nil
	}
	return p.Tiers
}

// ShouldIdleCompact 判断当前已用 token 是否达到空闲热缓存预压水位（≥75% 有效输入，受阶梯定价分档收敛）。
func ShouldIdleCompact(usedTokens int, budget Budget) bool {
	if budget.IdleTriggerThreshold <= 0 {
		return false
	}
	return usedTokens >= budget.IdleTriggerThreshold
}

// ShouldAutoCompact 判断当前已用 token 与消息条数是否达到自动压缩条件。
func ShouldAutoCompact(usedTokens int, msgCount int, budget Budget) bool {
	if msgCount <= MinMessagesToCompact || budget.TriggerThreshold <= 0 {
		return false
	}
	return usedTokens >= budget.TriggerThreshold
}

// ChooseSplitIndex 计算压缩切分点 keptFrom（0..len(messages)），默认要求至少越过首条消息（minExclusive=1）。
func ChooseSplitIndex(messages []llm.Message, keepBudget int) int {
	return ChooseSplitIndexAfter(messages, keepBudget, 1)
}

// ChooseSplitIndexAfter 计算严格大于 minExclusive 的压缩切分点 keptFrom（0..len(messages)）：
//   - 从末尾逆向累加直至覆盖 KeepTailBudget 且至少保留 MinKeepTailMessages 条；
//   - 第一优先向前对齐到非纯 tool_result 的 RoleUser 边界（仅当 userSplit > minExclusive 时采信，
//     防止二次压缩或「短首轮 + 长工具循环二轮」卡死在旧压缩头边界）；
//   - 第二优先（单轮长工具循环回退）：向前对齐到安全工具步起点（RoleAssistant 且前一条无未配对 tool_use），
//     同样要求 stepSplit > minExclusive（且至少 >= 2）；
//   - 若无足够可退休的前缀消息或总数 <= 6，返回 0 表示无需压缩。
func ChooseSplitIndexAfter(messages []llm.Message, keepBudget int, minExclusive int) int {
	n := len(messages)
	if n <= MinMessagesToCompact {
		return 0
	}
	if minExclusive < 1 {
		minExclusive = 1
	}
	if keepBudget <= 0 {
		keepBudget = 4096
	}
	keptTokens := 0
	keptCount := 0
	rawSplit := n
	for i := n - 1; i >= 0; i-- {
		keptTokens += EstimateMessageTokens(messages[i])
		keptCount++
		rawSplit = i
		if keptCount >= MinKeepTailMessages && keptTokens >= keepBudget {
			break
		}
	}
	// 第一优先：对齐到非纯 tool_result 的 RoleUser 边界，且必须严格推进越过 minExclusive。
	userSplit := rawSplit
	for userSplit > minExclusive && (messages[userSplit].IsToolResultOnly() || messages[userSplit].Role != llm.RoleUser) {
		userSplit--
	}
	if userSplit > minExclusive && messages[userSplit].Role == llm.RoleUser && !messages[userSplit].IsToolResultOnly() {
		return userSplit
	}
	// 第二优先（单轮长工具循环或二次压缩遇长工具循环回退）：对齐到完整工具步起点（RoleAssistant 且不破坏 tool_use/tool_result 配对）。
	minStep := max(2, minExclusive+1)
	for stepSplit := rawSplit; stepSplit >= minStep; stepSplit-- {
		if messages[stepSplit].Role != llm.RoleAssistant {
			continue
		}
		if len(messages[stepSplit-1].ToolUses()) > 0 {
			continue
		}
		return stepSplit
	}
	return 0
}
