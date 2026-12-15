// toolline.go 实现面向对话工具行的零 IPC ToolLineRule 摘要求值器与规则索引维护。
package pluginsurface

import (
	"maps"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/uischema"
)

// EvaluatedToolField 表示工具行展开区中单个已求值的零 IPC 展示字段。
type EvaluatedToolField struct {
	Label string
	Value string
	Kind  uischema.ToolLineFieldKind
}

// EvaluatedToolLine 表示单条工具调用经 ToolLineRule 零 IPC 求值后的摘要与展开字段结果。
type EvaluatedToolLine struct {
	Verb         string
	Target       string
	Path         string
	Detail       string
	ExpandFields []EvaluatedToolField
}

// EvalToolLine 基于 ToolLineRule、当前界面语言与工具入参/结果详情执行纯内存零 IPC 求值。
// 缺失、空值或非法的路径表达式会被安全忽略，避免热路径分配压力。
func EvalToolLine(rule uischema.ToolLineRule, lang string, args, details map[string]any) EvaluatedToolLine {
	out := EvaluatedToolLine{
		Verb: rule.ResolveVerb(lang),
	}
	if rule.TargetExpr != "" {
		if v, ok := uischema.ResolveExpr(rule.TargetExpr, args, details); ok {
			out.Target = v
		}
	}
	if rule.PathExpr != "" {
		if v, ok := uischema.ResolveExpr(rule.PathExpr, args, details); ok {
			out.Path = v
		}
	}
	if rule.DetailExpr != "" {
		if v, ok := uischema.ResolveExpr(rule.DetailExpr, args, details); ok {
			out.Detail = v
		}
	}
	if len(rule.ExpandFields) == 0 {
		return out
	}
	for _, f := range rule.ExpandFields {
		v, ok := uischema.ResolveExpr(f.Expr, args, details)
		if !ok {
			continue
		}
		if out.ExpandFields == nil {
			out.ExpandFields = make([]EvaluatedToolField, 0, len(rule.ExpandFields))
		}
		out.ExpandFields = append(out.ExpandFields, EvaluatedToolField{
			Label: f.Label,
			Value: v,
			Kind:  f.EffectiveKind(),
		})
	}
	return out
}

// EvalToolLineFor 按工具名（支持主工具名与已声明别名）查找已注册规则并执行纯内存零 IPC 求值。
// 未命中任何规则时返回零值与 false。
func (st *State) EvalToolLineFor(toolName, lang string, args, details map[string]any) (EvaluatedToolLine, bool) {
	if st == nil || toolName == "" || len(st.toolRuleIndex) == 0 {
		return EvaluatedToolLine{}, false
	}
	rule, ok := st.toolRuleIndex[toolName]
	if !ok {
		return EvaluatedToolLine{}, false
	}
	return EvalToolLine(rule, lang, args, details), true
}

func cloneToolLineRule(r uischema.ToolLineRule) uischema.ToolLineRule {
	out := r
	if len(r.Aliases) > 0 {
		out.Aliases = slices.Clone(r.Aliases)
	}
	if len(r.VerbByLang) > 0 {
		out.VerbByLang = maps.Clone(r.VerbByLang)
	}
	if len(r.ExpandFields) > 0 {
		out.ExpandFields = slices.Clone(r.ExpandFields)
	}
	return out
}

func moveOwnerToTail(owners []string, owner string) []string {
	owners = removeOwner(owners, owner)
	return append(owners, owner)
}

func removeOwner(owners []string, owner string) []string {
	for i, cur := range owners {
		if cur == owner {
			return slices.Delete(owners, i, i+1)
		}
	}
	return owners
}

func (st *State) rebuildToolRuleIndex() {
	if len(st.toolRuleOwners) == 0 {
		st.toolRuleIndex = nil
		return
	}
	idx := make(map[string]uischema.ToolLineRule)
	for _, owner := range st.toolRuleOwners {
		for _, rule := range st.toolRulesByOwner[owner] {
			idx[rule.Tool] = rule
			if owner != "" && !strings.Contains(rule.Tool, "/") {
				idx[owner+"/"+rule.Tool] = rule
			}
			for _, alias := range rule.Aliases {
				idx[alias] = rule
				if owner != "" && !strings.Contains(alias, "/") {
					idx[owner+"/"+alias] = rule
				}
			}
		}
	}
	if len(idx) == 0 {
		st.toolRuleIndex = nil
		return
	}
	st.toolRuleIndex = idx
}
