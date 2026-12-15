// thinking.go 统一每模型思考档位、就近解析与三种协议的预算映射。
package llm

import (
	"encoding/json"
	"strings"
)

// ThinkingOption 是模型可选的一档思考配置，与 Electron 的 thinkingOptions 结构兼容。
type ThinkingOption struct {
	ID           ThinkingEffort `json:"id"`
	Label        string         `json:"label,omitempty"`
	Detail       string         `json:"detail,omitempty"`
	IsDefault    bool           `json:"isDefault,omitempty"`
	BudgetTokens int            `json:"budgetTokens,omitempty"`
}

// 标准档位从浅到深；自定义档位可以附加在模型配置中。
var StandardThinkingLevels = []ThinkingEffort{
	ThinkingOff, ThinkingMinimal, ThinkingLow, ThinkingMedium,
	ThinkingHigh, ThinkingXHigh, ThinkingMax, ThinkingUltra,
}

// DefaultThinkingOptions 是未配置 thinkingOptions 的兼容默认组。
func DefaultThinkingOptions() []ThinkingOption {
	return []ThinkingOption{
		{ID: ThinkingOff},
		{ID: ThinkingLow},
		{ID: ThinkingMedium, IsDefault: true},
		{ID: ThinkingHigh},
	}
}

// DecodeThinkingOptions 读取 Electron 的对象数组，也兼容早期可能导出的字符串数组。
func DecodeThinkingOptions(raw json.RawMessage) []ThinkingOption {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var options []ThinkingOption
	if json.Unmarshal(raw, &options) == nil {
		return cleanThinkingOptions(options)
	}
	var ids []string
	if json.Unmarshal(raw, &ids) != nil {
		return nil
	}
	options = make([]ThinkingOption, 0, len(ids))
	for _, id := range ids {
		options = append(options, ThinkingOption{ID: ThinkingEffort(strings.TrimSpace(id))})
	}
	return cleanThinkingOptions(options)
}

// EncodeThinkingOptions 以 Electron 兼容的对象数组编码档位。
func EncodeThinkingOptions(options []ThinkingOption) json.RawMessage {
	if len(options) == 0 {
		return nil
	}
	raw, err := json.Marshal(options)
	if err != nil {
		return nil
	}
	return raw
}

func cleanThinkingOptions(options []ThinkingOption) []ThinkingOption {
	out := make([]ThinkingOption, 0, len(options))
	seen := map[ThinkingEffort]bool{}
	for _, option := range options {
		option.ID = ThinkingEffort(strings.TrimSpace(string(option.ID)))
		if option.ID == "" || seen[option.ID] {
			continue
		}
		if option.BudgetTokens < 0 {
			option.BudgetTokens = 0
		}
		seen[option.ID] = true
		out = append(out, option)
	}
	return out
}

// ModelThinkingOptions 返回模型实际可选的档位；缺省配置使用四档兼容默认组。
func ModelThinkingOptions(supports bool, raw json.RawMessage) []ThinkingOption {
	if !supports {
		return nil
	}
	if options := DecodeThinkingOptions(raw); len(options) > 0 {
		return options
	}
	return DefaultThinkingOptions()
}

// ThinkingOptionsWithLevels 将标准档位勾选结果写回配置，并保留未展示的自定义档位。
func ThinkingOptionsWithLevels(current []ThinkingOption, selected []ThinkingEffort) []ThinkingOption {
	if len(current) == 0 {
		current = DefaultThinkingOptions()
	}
	custom := make([]ThinkingOption, 0)
	for _, option := range current {
		if !isStandardThinkingLevel(option.ID) {
			custom = append(custom, option)
		}
	}
	selectedSet := make(map[ThinkingEffort]bool, len(selected))
	for _, level := range selected {
		selectedSet[level] = true
	}
	out := make([]ThinkingOption, 0, len(selected)+len(custom))
	for _, level := range StandardThinkingLevels {
		if selectedSet[level] {
			option := ThinkingOption{ID: level}
			for _, old := range current {
				if old.ID == level {
					option = old
					break
				}
			}
			out = append(out, option)
		}
	}
	if len(out)+len(custom) == 0 {
		return current
	}
	out = append(out, custom...)
	defaultID := ThinkingMedium
	for _, option := range current {
		if option.IsDefault {
			defaultID = option.ID
			break
		}
	}
	defaultID = nearestDefaultThinkingID(defaultID, out)
	for i := range out {
		out[i].IsDefault = out[i].ID == defaultID
	}
	if !hasDefaultThinkingOption(out) {
		out[0].IsDefault = true
	}
	return out
}

func nearestDefaultThinkingID(preferred ThinkingEffort, options []ThinkingOption) ThinkingEffort {
	for _, option := range options {
		if option.ID == preferred {
			return preferred
		}
	}
	index := standardThinkingIndex(preferred)
	if index >= 0 {
		for distance := 1; distance < len(StandardThinkingLevels); distance++ {
			for _, candidate := range []int{index + distance, index - distance} {
				if candidate < 0 || candidate >= len(StandardThinkingLevels) || (preferred != ThinkingOff && StandardThinkingLevels[candidate] == ThinkingOff) {
					continue
				}
				for _, option := range options {
					if option.ID == StandardThinkingLevels[candidate] {
						return option.ID
					}
				}
			}
		}
	}
	return ""
}

func hasDefaultThinkingOption(options []ThinkingOption) bool {
	for _, option := range options {
		if option.IsDefault {
			return true
		}
	}
	return false
}

func isStandardThinkingLevel(level ThinkingEffort) bool {
	for _, standard := range StandardThinkingLevels {
		if level == standard {
			return true
		}
	}
	return false
}

// ResolveThinkingOption 把全局/旧配置档位落到该模型存在的最近档位。
// 匹配 ThinkingOff（"off"）时优先精确或等价匹配 "off" / "none" / "disabled"，
// 找不到关闭等价档位时直接返回 ThinkingOff，严禁向右就近升级为 "low" 或更高档位。
func ResolveThinkingOption(level ThinkingEffort, options []ThinkingOption) ThinkingOption {
	if len(options) == 0 {
		return ThinkingOption{ID: ThinkingOff}
	}
	for _, option := range options {
		if option.ID == level {
			return option
		}
	}
	if isOffThinkingAlias(level) {
		if offOpt, ok := matchOffThinkingOption(options); ok {
			return offOpt
		}
		return ThinkingOption{ID: ThinkingOff}
	}
	index := standardThinkingIndex(level)
	if index >= 0 {
		for distance := 1; distance < len(StandardThinkingLevels); distance++ {
			for _, candidate := range []int{index + distance, index - distance} {
				if candidate < 0 || candidate >= len(StandardThinkingLevels) || (level != ThinkingOff && StandardThinkingLevels[candidate] == ThinkingOff) {
					continue
				}
				for _, option := range options {
					if option.ID == StandardThinkingLevels[candidate] {
						return option
					}
				}
			}
		}
	}
	for _, option := range options {
		if option.IsDefault {
			return option
		}
	}
	return options[0]
}

func isOffThinkingAlias(level ThinkingEffort) bool {
	switch strings.ToLower(strings.TrimSpace(string(level))) {
	case string(ThinkingOff), "none", "disabled":
		return true
	default:
		return false
	}
}

func matchOffThinkingOption(options []ThinkingOption) (ThinkingOption, bool) {
	for _, alias := range []string{string(ThinkingOff), "none", "disabled"} {
		for _, option := range options {
			if strings.ToLower(strings.TrimSpace(string(option.ID))) == alias {
				return option, true
			}
		}
	}
	return ThinkingOption{}, false
}

// EffectiveThinking 返回本次请求实际使用的档位；不支持思考的模型返回空串，绝不盲发 "off"。
func EffectiveThinking(level ThinkingEffort, supports bool, options []ThinkingOption) ThinkingEffort {
	if !supports {
		return ""
	}
	// 直接调用协议客户端时可能只有旧的 Thinking 字段，没有模型档位表。
	if len(options) == 0 {
		if level == "" {
			return ThinkingOff
		}
		return level
	}
	return ResolveThinkingOption(level, options).ID
}

func standardThinkingIndex(level ThinkingEffort) int {
	for i, candidate := range StandardThinkingLevels {
		if candidate == level {
			return i
		}
	}
	return -1
}

// ThinkingBudget 返回标准 Anthropic budget 写法的合理预算；模型自定义预算优先由调用方读取。
func ThinkingBudget(level ThinkingEffort) int {
	switch level {
	case ThinkingMinimal:
		return 1024
	case ThinkingLow:
		return 4096
	case ThinkingMedium:
		return 12288
	case ThinkingHigh:
		return 24576
	case ThinkingXHigh:
		return 32768
	case ThinkingMax:
		return 65536
	case ThinkingUltra:
		return 131072
	default:
		return 0
	}
}

// StepDownThinkingEffort 将当前思考强度下调一档（如 high -> medium -> low -> minimal），
// 用于纯思考阶段触及输出上限时临时收束思考深度、避免原档位连续撞墙；若已是最低开启档或已关闭则原样返回。
func StepDownThinkingEffort(cur ThinkingEffort, options []ThinkingOption) ThinkingEffort {
	if cur == "" || cur == ThinkingOff {
		return cur
	}
	order := []ThinkingEffort{
		ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh,
		ThinkingXHigh, ThinkingMax, ThinkingUltra,
	}
	curIdx := -1
	for i, lvl := range order {
		if lvl == cur {
			curIdx = i
			break
		}
	}
	if curIdx <= 0 {
		return cur
	}
	if len(options) == 0 {
		return order[curIdx-1]
	}
	supported := make(map[ThinkingEffort]bool, len(options))
	for _, opt := range options {
		if opt.ID != "" && opt.ID != ThinkingOff {
			supported[opt.ID] = true
		}
	}
	for i := curIdx - 1; i >= 0; i-- {
		if supported[order[i]] {
			return order[i]
		}
	}
	return cur
}

// MapAnthropicEffort 将通用 ThinkingEffort 档位映射为 Anthropic Messages API 的 effort 字符串。
func MapAnthropicEffort(level ThinkingEffort) string {
	switch level {
	case ThinkingMinimal:
		return "low"
	case ThinkingLow:
		return "low"
	case ThinkingMedium:
		return "medium"
	case ThinkingHigh:
		return "high"
	case ThinkingXHigh:
		return "xhigh"
	case ThinkingMax, ThinkingUltra:
		return "max"
	default:
		return ""
	}
}

func thinkingModelName(modelID string) string {
	lower := strings.ToLower(modelID)
	if index := strings.LastIndex(lower, "/"); index >= 0 {
		return lower[index+1:]
	}
	return lower
}

// ThinkingAlwaysOn 报告指定模型是否强制开启思考模式且不允许彻底关闭。
func ThinkingAlwaysOn(modelID string) bool {
	name := thinkingModelName(modelID)
	return strings.Contains(name, "glm-5.3") || strings.Contains(name, "kimi-k3") || name == "k3"
}

// ThinkingEffortOnly 报告指定模型是否仅接受 effort 档位参数而不支持显式 budget_tokens。
func ThinkingEffortOnly(modelID string) bool {
	name := thinkingModelName(modelID)
	return strings.Contains(name, "kimi-k3") || name == "k3"
}

// ChatRefusesThinkingNone 报告指定模型在 Chat Completions 接口下是否拒绝 reasoning_effort="none"。
func ChatRefusesThinkingNone(modelID string) bool {
	name := thinkingModelName(modelID)
	return strings.Contains(name, "gemini") || strings.Contains(name, "gemma")
}

// ResponsesRefusesThinkingNone 报告指定模型在 Responses 接口下是否拒绝 reasoning.effort="none"。
func ResponsesRefusesThinkingNone(modelID string) bool {
	name := thinkingModelName(modelID)
	return ChatRefusesThinkingNone(name) || strings.HasPrefix(name, "o1") || strings.HasPrefix(name, "o3") || strings.HasPrefix(name, "o4") || strings.HasPrefix(name, "gpt-5")
}
