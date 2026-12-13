// schema.go 提供纯标准库检查点步数上限、yield 校验重试守卫、JSON Schema 子集校验与 agent:// 点路径查询。
package subagents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	// DefaultCheckpointTurns 是单个子智能体分段的默认步数上限。
	DefaultCheckpointTurns = 60
	// HardCheckpointTurnsCap 是角色可配置的单段步数硬顶限。
	HardCheckpointTurnsCap = 200
	// SalvageSteps 是检查点进入讨交接阶段时保留的最后步数。
	SalvageSteps = 2
	// YieldMaxRetries 是结构化 yield 校验失败时的最大重试次数。
	YieldMaxRetries = 3
)

// YieldMode 表示角色声明 output Schema 时 yield 校验耗尽重试后的收尾策略。
type YieldMode string

const (
	// YieldPermissive 在重试耗尽后仍接受最后一次载荷并附带告警，避免丢失有效分析成果。
	YieldPermissive YieldMode = "permissive"
	// YieldStrict 在重试耗尽后硬拒收不合规载荷，要求严格对齐 Schema。
	YieldStrict YieldMode = "strict"
)

// ClampTurnSteps 将角色配置的检查点步数钳制到 [1, HardCheckpointTurnsCap]，未设置时回落到 DefaultCheckpointTurns。
func ClampTurnSteps(n int) int {
	if n <= 0 {
		return DefaultCheckpointTurns
	}
	if n > HardCheckpointTurnsCap {
		return HardCheckpointTurnsCap
	}
	return n
}

// HandoffSchemaJSON 是检查点进入讨交接阶段时内置的阶段性交接结构化 Schema。
var HandoffSchemaJSON = json.RawMessage(`{
  "type": "object",
  "required": ["summary", "status"],
  "properties": {
    "summary": {"type": "string", "minLength": 1},
    "status": {"type": "string", "enum": ["completed", "partial", "blocked"]},
    "completed": {"type": "array", "items": {"type": "string"}},
    "remaining": {"type": "array", "items": {"type": "string"}},
    "blockers": {"type": "array", "items": {"type": "string"}},
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["severity", "title"],
        "properties": {
          "severity": {"type": "string", "enum": ["critical", "high", "medium", "low", "info"]},
          "title": {"type": "string", "minLength": 1},
          "detail": {"type": "string"},
          "location": {"type": "string"}
        }
      }
    }
  }
}`)

// YieldVerdict 描述单次 yield 校验的裁决结果（接受、附告警接受、重试或硬拒收）。
type YieldVerdict struct {
	Accepted  bool
	Warnings  []string
	Errors    []string
	RetryNum  int
	Exhausted bool
}

// EvaluateYield 按角色 Schema、收尾策略与当前重试次数评判单次 yield 载荷，返回裁决与下一重试计数。
func EvaluateYield(schemaRaw, payloadRaw json.RawMessage, mode YieldMode, retries int) (YieldVerdict, int) {
	errs := ValidateJSONSchema(schemaRaw, payloadRaw)
	if len(errs) == 0 {
		return YieldVerdict{Accepted: true}, retries
	}
	next := retries + 1
	if next < YieldMaxRetries {
		return YieldVerdict{
			Accepted: false,
			Errors:   errs,
			RetryNum: next,
		}, next
	}
	if mode == YieldStrict {
		return YieldVerdict{
			Accepted:  false,
			Errors:    errs,
			RetryNum:  next,
			Exhausted: true,
		}, next
	}
	return YieldVerdict{
		Accepted:  true,
		Warnings:  errs,
		RetryNum:  next,
		Exhausted: true,
	}, next
}

// ValidateJSONSchema 按常用 JSON Schema 子集校验 payloadRaw，返回可读字段级错误列表（空切片表示通过）。
func ValidateJSONSchema(schemaRaw, payloadRaw json.RawMessage) []string {
	trimmedPayload := strings.TrimSpace(string(payloadRaw))
	if trimmedPayload == "" {
		return []string{"$: yield payload is empty"}
	}
	var payload any
	dec := json.NewDecoder(bytes.NewReader(payloadRaw))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		return []string{fmt.Sprintf("$: invalid JSON payload: %v", err)}
	}
	if payload == nil {
		return []string{"$: yield payload cannot be null"}
	}
	if obj, ok := payload.(map[string]any); ok && len(obj) == 0 {
		return []string{"$: yield payload object cannot be empty"}
	}
	if len(strings.TrimSpace(string(schemaRaw))) == 0 {
		return nil
	}
	var schema map[string]any
	if err := json.Unmarshal(schemaRaw, &schema); err != nil {
		return []string{fmt.Sprintf("schema: invalid JSON Schema: %v", err)}
	}
	var errs []string
	validateSchemaNode("$", schema, payload, &errs)
	return errs
}

func validateSchemaNode(path string, schema map[string]any, val any, errs *[]string) {
	if schema == nil {
		return
	}
	if wantType, ok := schema["type"].(string); ok && wantType != "" {
		if !matchesJSONType(wantType, val) {
			*errs = append(*errs, fmt.Sprintf("%s: expected type %s", path, wantType))
			return
		}
	}
	if rawEnum, ok := schema["enum"].([]any); ok && len(rawEnum) > 0 {
		if !matchesEnum(val, rawEnum) {
			*errs = append(*errs, fmt.Sprintf("%s: value %v is not in allowed enum %v", path, val, rawEnum))
		}
	}

	switch v := val.(type) {
	case string:
		if minLen, ok := asFloat(schema["minLength"]); ok && float64(len([]rune(strings.TrimSpace(v)))) < minLen {
			*errs = append(*errs, fmt.Sprintf("%s: string length must be >= %d", path, int(minLen)))
		}
		if maxLen, ok := asFloat(schema["maxLength"]); ok && float64(len([]rune(v))) > maxLen {
			*errs = append(*errs, fmt.Sprintf("%s: string length must be <= %d", path, int(maxLen)))
		}
	case json.Number:
		if num, err := v.Float64(); err == nil {
			validateNumberBounds(path, schema, num, errs)
		}
	case float64:
		validateNumberBounds(path, schema, v, errs)
	case []any:
		if minItems, ok := asFloat(schema["minItems"]); ok && float64(len(v)) < minItems {
			*errs = append(*errs, fmt.Sprintf("%s: array must have at least %d item(s)", path, int(minItems)))
		}
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for i, item := range v {
				validateSchemaNode(fmt.Sprintf("%s[%d]", path, i), itemSchema, item, errs)
			}
		}
	case map[string]any:
		if reqs, ok := schema["required"].([]any); ok {
			for _, r := range reqs {
				field, _ := r.(string)
				if field == "" {
					continue
				}
				if _, exists := v[field]; !exists {
					*errs = append(*errs, fmt.Sprintf("%s.%s: required property missing", path, field))
				}
			}
		}
		props, _ := schema["properties"].(map[string]any)
		for key, propVal := range v {
			if props != nil {
				if sub, ok := props[key].(map[string]any); ok {
					validateSchemaNode(path+"."+key, sub, propVal, errs)
					continue
				}
			}
			if addProp, ok := schema["additionalProperties"].(bool); ok && !addProp {
				*errs = append(*errs, fmt.Sprintf("%s.%s: unexpected property", path, key))
			}
		}
	}
}

func validateNumberBounds(path string, schema map[string]any, num float64, errs *[]string) {
	if minV, ok := asFloat(schema["minimum"]); ok && num < minV {
		*errs = append(*errs, fmt.Sprintf("%s: value %v must be >= %v", path, num, minV))
	}
	if maxV, ok := asFloat(schema["maximum"]); ok && num > maxV {
		*errs = append(*errs, fmt.Sprintf("%s: value %v must be <= %v", path, num, maxV))
	}
}

func matchesJSONType(want string, val any) bool {
	switch want {
	case "null":
		return val == nil
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "object":
		_, ok := val.(map[string]any)
		return ok
	case "array":
		_, ok := val.([]any)
		return ok
	case "number":
		switch val.(type) {
		case float64, json.Number:
			return true
		default:
			return false
		}
	case "integer":
		switch n := val.(type) {
		case json.Number:
			if _, err := n.Int64(); err == nil {
				return true
			}
			f, err := n.Float64()
			return err == nil && math.Trunc(f) == f
		case float64:
			return math.Trunc(n) == n
		default:
			return false
		}
	default:
		return true
	}
}

func matchesEnum(val any, allowed []any) bool {
	vb, err := json.Marshal(val)
	if err != nil {
		return false
	}
	for _, a := range allowed {
		ab, err := json.Marshal(a)
		if err == nil && bytes.Equal(vb, ab) {
			return true
		}
	}
	return false
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// LookupDotPath 按点路径（支持 a.b.c、findings.0.title 与 findings[0].title）在 JSON 中提取字段值。
func LookupDotPath(raw json.RawMessage, dotPath string) (json.RawMessage, bool, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, false, nil
	}
	var root any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return nil, false, err
	}
	cur := root
	for _, tok := range splitDotPath(dotPath) {
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[tok]
			if !ok {
				return nil, false, nil
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(tok)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, false, nil
			}
			cur = node[idx]
		default:
			return nil, false, nil
		}
	}
	encoded, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return encoded, true, nil
}

func splitDotPath(path string) []string {
	normalized := strings.ReplaceAll(strings.TrimSpace(path), "/", ".")
	normalized = strings.ReplaceAll(normalized, "[", ".")
	normalized = strings.ReplaceAll(normalized, "]", "")
	parts := strings.Split(normalized, ".")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
