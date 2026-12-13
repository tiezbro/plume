// ask_user.go 定义非审批人工请求契约（HumanRequester：ask_user 默认 5 分钟、submit_plan 30 分钟）与 ask_user 输入/答复后端二次校验。
package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// DefaultAskUserTimeout 是 ask_user 问答卡片的默认等待超时时长（5 分钟；超时自动按推荐/默认项继续）。
const DefaultAskUserTimeout = 5 * time.Minute

// HumanRequestKind 区分非审批人工请求通道中的问答与计划审批两类请求。
type HumanRequestKind string

// HumanKindQuestion 与 HumanKindPlan 区分人工确认卡片是自由问答还是计划审批。
const (
	HumanKindQuestion HumanRequestKind = "question"
	HumanKindPlan     HumanRequestKind = "plan"
)

// AskOption 描述 ask_user 的单个候选项。
type AskOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// AskUserInput 是 ask_user 工具的规范化输入载荷。
type AskUserInput struct {
	Question           string      `json:"question"`
	Options            []AskOption `json:"options"`
	SelectionMode      string      `json:"selectionMode"` // "single" | "multi"
	AllowCustomInput   bool        `json:"allowCustomInput"`
	AllowSkip          bool        `json:"allowSkip"`
	DefaultOptionIndex *int        `json:"defaultOptionIndex,omitempty"`
	ChildTitle         string      `json:"childTitle,omitempty"`
}

// AskUserReply 表示用户在 ask_user 卡片上提交的结果。
type AskUserReply struct {
	Answer   any  `json:"answer,omitempty"` // string 或 []string
	Skipped  bool `json:"skipped,omitempty"`
	Declined bool `json:"declined,omitempty"`
	Expired  bool `json:"expired,omitempty"`
}

// HumanRequest 表示工具经 30 分钟非审批通道发往宿主的交互请求。
type HumanRequest struct {
	ID        string
	CallID    string
	SessionID string
	Kind      HumanRequestKind
	Title     string
	Payload   json.RawMessage
}

// HumanResponse 返回用户在非审批交互卡片上的序列化答复或取消/超时状态。
type HumanResponse struct {
	AnsweredBy string
	Payload    json.RawMessage
	Declined   bool
	Expired    bool
}

// HumanRequester 由宿主实现：挂入 30 分钟独立队列并绕过权限模式/alwaysAllow/tool.approve 钩子。
type HumanRequester func(ctx context.Context, req HumanRequest) (HumanResponse, error)

// ValidateAskUserInput 校验并规范化 ask_user 工具入参。
func ValidateAskUserInput(in AskUserInput) (AskUserInput, error) {
	in.Question = strings.TrimSpace(in.Question)
	if in.Question == "" {
		return in, fmt.Errorf("ask_user: question is required")
	}
	if len(in.Options) < 2 || len(in.Options) > 8 {
		return in, fmt.Errorf("ask_user: options must contain between 2 and 8 items (got %d)", len(in.Options))
	}
	seen := make(map[string]bool, len(in.Options))
	opts := make([]AskOption, 0, len(in.Options))
	for i, opt := range in.Options {
		lbl := strings.TrimSpace(opt.Label)
		if lbl == "" {
			return in, fmt.Errorf("ask_user: option[%d] label cannot be empty", i)
		}
		if seen[lbl] {
			return in, fmt.Errorf("ask_user: duplicate option label %q", lbl)
		}
		seen[lbl] = true
		opts = append(opts, AskOption{
			Label:       lbl,
			Description: strings.TrimSpace(opt.Description),
			Recommended: opt.Recommended,
		})
	}
	in.Options = opts

	mode := strings.ToLower(strings.TrimSpace(in.SelectionMode))
	if mode == "" {
		mode = "single"
	}
	if mode != "single" && mode != "multi" {
		return in, fmt.Errorf("ask_user: selectionMode must be 'single' or 'multi' (got %q)", in.SelectionMode)
	}
	in.SelectionMode = mode

	if in.DefaultOptionIndex != nil {
		idx := *in.DefaultOptionIndex
		if idx < 0 || idx >= len(in.Options) {
			return in, fmt.Errorf("ask_user: defaultOptionIndex %d out of range [0, %d)", idx, len(in.Options))
		}
	}
	return in, nil
}

// ResolveAskUserDefaultOption 返回 ask_user 在跳过或超时时的优先回退选项：
// 优先采用显式指定的 DefaultOptionIndex，其次采用首个标记 Recommended 的选项。
func ResolveAskUserDefaultOption(in AskUserInput) (AskOption, bool) {
	if in.DefaultOptionIndex != nil {
		idx := *in.DefaultOptionIndex
		if idx >= 0 && idx < len(in.Options) {
			return in.Options[idx], true
		}
	}
	for _, opt := range in.Options {
		if opt.Recommended {
			return opt, true
		}
	}
	return AskOption{}, false
}

// CheckAskReply 对前端传回的 ask_user 答复做后端二次校验，返回摘要、回传给模型的正文、工具状态与错误。
// 取消（Declined）返回 status="denied"（「已取消」），超时（Expired）返回 status="unanswered"（优先按推荐/默认项继续），两者均不标 IsError。
func CheckAskReply(in AskUserInput, reply AskUserReply) (summary, resultText, status string, err error) {
	if reply.Expired {
		if def, ok := ResolveAskUserDefaultOption(in); ok {
			return "超时未作答（按推荐：" + def.Label + "）",
				fmt.Sprintf("The user did not answer within 5 minutes (expired). Proceed with the recommended default option: %q. If this option requires a manual user action you cannot perform yourself (such as logging into a website), do not assume it was completed—pick a safe fallback you can execute or pause and explain what is needed.", def.Label),
				"unanswered", nil
		}
		return "没人回答", "The user did not answer within 5 minutes (expired). Proceed with a sensible, safe default or pause and explain what is needed.", "unanswered", nil
	}
	if reply.Declined {
		return "已取消", "The user dismissed the question without answering.", "denied", nil
	}
	if reply.Skipped {
		if !in.AllowSkip {
			return "", "", "", fmt.Errorf("ask_user reply rejected: skipping is not allowed for this question")
		}
		if in.DefaultOptionIndex != nil && *in.DefaultOptionIndex >= 0 && *in.DefaultOptionIndex < len(in.Options) {
			def := in.Options[*in.DefaultOptionIndex].Label
			return "已跳过（默认：" + def + "）", fmt.Sprintf("User skipped and accepted the default option: %s", def), "", nil
		}
		return "已跳过", "User skipped this question.", "", nil
	}

	optSet := make(map[string]bool, len(in.Options))
	for _, opt := range in.Options {
		optSet[opt.Label] = true
	}

	if in.SelectionMode == "multi" {
		vals, ok := extractStringSlice(reply.Answer)
		if !ok || len(vals) == 0 {
			return "", "", "", fmt.Errorf("ask_user reply rejected: multi-select answer must be a non-empty string list")
		}
		seen := make(map[string]bool, len(vals))
		var clean []string
		for _, raw := range vals {
			v := strings.TrimSpace(raw)
			if v == "" || seen[v] {
				continue
			}
			if !optSet[v] && !in.AllowCustomInput {
				return "", "", "", fmt.Errorf("ask_user reply rejected: %q is not a valid option and custom input is disabled", v)
			}
			seen[v] = true
			clean = append(clean, v)
		}
		if len(clean) == 0 {
			return "", "", "", fmt.Errorf("ask_user reply rejected: no valid selections provided")
		}
		joined := strings.Join(clean, ", ")
		return "已选择：" + joined, fmt.Sprintf("User selected: %s", joined), "", nil
	}

	val, ok := reply.Answer.(string)
	if !ok {
		return "", "", "", fmt.Errorf("ask_user reply rejected: single-select answer must be a string")
	}
	val = strings.TrimSpace(val)
	if val == "" {
		return "", "", "", fmt.Errorf("ask_user reply rejected: answer cannot be empty")
	}
	if !optSet[val] && !in.AllowCustomInput {
		return "", "", "", fmt.Errorf("ask_user reply rejected: %q is not a valid option and custom input is disabled", val)
	}
	return "已选择：" + val, fmt.Sprintf("User selected: %s", val), "", nil
}

func extractStringSlice(v any) ([]string, bool) {
	switch x := v.(type) {
	case []string:
		return x, true
	case []any:
		out := make([]string, 0, len(x))
		for _, elem := range x {
			s, ok := elem.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	default:
		return nil, false
	}
}
