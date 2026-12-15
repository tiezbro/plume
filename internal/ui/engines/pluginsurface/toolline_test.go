package pluginsurface

import (
	"encoding/json"
	"testing"

	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestEvalToolLineMultiLangAndSafePaths(t *testing.T) {
	rule := uischema.ToolLineRule{
		Tool:    "com.example.jira:issue_get",
		Aliases: []string{"jira_get", "get_issue"},
		Verb:    "Read issue",
		VerbByLang: map[string]string{
			"zh":      "查看工单",
			"zh-Hans": "读取工单",
			"en":      "Read issue",
		},
		TargetExpr: "args.key",
		PathExpr:   "details.file",
		DetailExpr: "details.summary",
		ExpandFields: []uischema.ToolLineField{
			{Label: "状态", Expr: "details.status", Kind: uischema.ToolLineFieldBadge},
			{Label: "评论数", Expr: "details.metrics.count", Kind: uischema.ToolLineFieldCount},
			{Label: "首标签", Expr: "details.tags.0"},
			{Label: "次路径", Expr: "args.files.1.path", Kind: uischema.ToolLineFieldPath},
			{Label: "缺失项", Expr: "details.nonexistent", Kind: uischema.ToolLineFieldCode},
		},
	}

	args := map[string]any{
		"key": "PLM-42",
		"files": []any{
			map[string]any{"path": "a.go"},
			map[string]any{"path": "internal/ui/engines/pluginsurface/toolline.go"},
		},
	}
	details := map[string]any{
		"file":    "docs/plugins/v2.md",
		"summary": "重构轻槽位渲染器",
		"status":  "open",
		"metrics": map[string]any{"count": json.Number("12")},
		"tags":    []string{"v2", "zero-ipc"},
	}

	gotExact := EvalToolLine(rule, "zh-Hans", args, details)
	if gotExact.Verb != "读取工单" {
		t.Fatalf("exact lang verb = %q, want %q", gotExact.Verb, "读取工单")
	}
	if gotExact.Target != "PLM-42" || gotExact.Path != "docs/plugins/v2.md" || gotExact.Detail != "重构轻槽位渲染器" {
		t.Fatalf("unexpected evaluated summary fields: %+v", gotExact)
	}
	if len(gotExact.ExpandFields) != 4 {
		t.Fatalf("expected 4 resolved expand fields, got %+v", gotExact.ExpandFields)
	}
	if gotExact.ExpandFields[0] != (EvaluatedToolField{Label: "状态", Value: "open", Kind: uischema.ToolLineFieldBadge}) {
		t.Fatalf("expand[0] mismatch: %+v", gotExact.ExpandFields[0])
	}
	if gotExact.ExpandFields[1] != (EvaluatedToolField{Label: "评论数", Value: "12", Kind: uischema.ToolLineFieldCount}) {
		t.Fatalf("expand[1] mismatch: %+v", gotExact.ExpandFields[1])
	}
	if gotExact.ExpandFields[2] != (EvaluatedToolField{Label: "首标签", Value: "v2", Kind: uischema.ToolLineFieldText}) {
		t.Fatalf("expand[2] default kind mismatch: %+v", gotExact.ExpandFields[2])
	}
	if gotExact.ExpandFields[3] != (EvaluatedToolField{Label: "次路径", Value: "internal/ui/engines/pluginsurface/toolline.go", Kind: uischema.ToolLineFieldPath}) {
		t.Fatalf("expand[3] mismatch: %+v", gotExact.ExpandFields[3])
	}

	// 主语种前缀回退与默认 Verb 回退。
	if got := EvalToolLine(rule, "zh-TW", args, details); got.Verb != "查看工单" {
		t.Fatalf("prefix lang fallback = %q, want %q", got.Verb, "查看工单")
	}
	if got := EvalToolLine(rule, "ja-JP", args, details); got.Verb != "Read issue" {
		t.Fatalf("default verb fallback = %q, want %q", got.Verb, "Read issue")
	}
	if got := EvalToolLine(rule, "", args, details); got.Verb != "Read issue" {
		t.Fatalf("empty lang fallback = %q, want %q", got.Verb, "Read issue")
	}
}

func TestEvalToolLineUnsafeAndMissingPaths(t *testing.T) {
	rule := uischema.ToolLineRule{
		Tool:       "unsafe_probe",
		Verb:       "Probe",
		TargetExpr: "env.SECRET",
		PathExpr:   "args.__proto__.polluted",
		DetailExpr: "details.constructor.name",
		ExpandFields: []uischema.ToolLineField{
			{Label: "超深度", Expr: "args.a.b.c.d.e.f"},
			{Label: "脚本注入", Expr: "args.path()"},
			{Label: "容器对象", Expr: "details.obj"},
			{Label: "空串", Expr: "args.empty"},
		},
	}

	args := map[string]any{"empty": "", "path": "x"}
	details := map[string]any{"obj": map[string]any{"k": "v"}}

	got := EvalToolLine(rule, "zh", args, details)
	if got.Verb != "Probe" || got.Target != "" || got.Path != "" || got.Detail != "" {
		t.Fatalf("unsafe/missing paths must evaluate to empty strings, got %+v", got)
	}
	if got.ExpandFields != nil {
		t.Fatalf("expected nil ExpandFields when nothing resolves, got %+v", got.ExpandFields)
	}

	// nil maps 同样安全。
	gotNil := EvalToolLine(uischema.ToolLineRule{
		Tool:       "nil_safe",
		Verb:       "Run",
		TargetExpr: "args.cmd",
		PathExpr:   "details.cwd",
	}, "en", nil, nil)
	if gotNil.Verb != "Run" || gotNil.Target != "" || gotNil.Path != "" || gotNil.ExpandFields != nil {
		t.Fatalf("nil map evaluation mismatch: %+v", gotNil)
	}
}

func TestStateToolLineRuleRegistrationAliasOverrideAndRemoval(t *testing.T) {
	var nilState *State
	nilState.SetToolLineRules("a", nil)
	nilState.RemoveToolLineRules("a")
	if _, ok := nilState.LookupToolLineRule("foo"); ok {
		t.Fatal("nil state LookupToolLineRule must return false")
	}
	if _, ok := nilState.EvalToolLineFor("foo", "zh", nil, nil); ok {
		t.Fatal("nil state EvalToolLineFor must return false")
	}

	st := NewState(nil)
	ruleA := uischema.ToolLineRule{
		Tool:       "issue_get",
		Aliases:    []string{"jira_get"},
		Verb:       "Read A",
		VerbByLang: map[string]string{"zh": "插件A查看"},
		TargetExpr: "args.id",
	}
	ruleInvalid := uischema.ToolLineRule{
		Tool:       "bad tool!",
		Verb:       "Bad",
		TargetExpr: "env.SECRET",
	}
	st.SetToolLineRules("plugin.a", []uischema.ToolLineRule{ruleA, ruleInvalid})

	// 非法规则被过滤，合法规则通过主名与别名均能命中。
	if _, ok := st.LookupToolLineRule("bad tool!"); ok {
		t.Fatal("invalid ToolLineRule must not be indexed")
	}
	gotLookup, ok := st.LookupToolLineRule("jira_get")
	if !ok || gotLookup.Verb != "Read A" {
		t.Fatalf("alias lookup failed: got=(%+v, %v)", gotLookup, ok)
	}
	if qEval, qOK := st.EvalToolLineFor("plugin.a/issue_get", "zh-CN", map[string]any{"id": "A-Q"}, nil); !qOK || qEval.Verb != "插件A查看" || qEval.Target != "A-Q" {
		t.Fatalf("qualified owner/tool lookup failed: got=(%+v, %v)", qEval, qOK)
	}
	if qAlias, qOK := st.LookupToolLineRule("plugin.a/jira_get"); !qOK || qAlias.Verb != "Read A" {
		t.Fatalf("qualified owner/alias lookup failed: got=(%+v, %v)", qAlias, qOK)
	}
	// 修改返回副本不得污染内部状态。
	gotLookup.VerbByLang["zh"] = "tampered"
	gotEval, ok := st.EvalToolLineFor("jira_get", "zh-CN", map[string]any{"id": "A-1"}, nil)
	if !ok || gotEval.Verb != "插件A查看" || gotEval.Target != "A-1" {
		t.Fatalf("EvalToolLineFor mismatch after mutating returned copy: got=(%+v, %v)", gotEval, ok)
	}

	// 后注册插件覆盖同名工具。
	ruleB := uischema.ToolLineRule{
		Tool:       "issue_get",
		Aliases:    []string{"jira_get", "ticket_read"},
		Verb:       "Read B",
		VerbByLang: map[string]string{"zh": "插件B查看"},
		TargetExpr: "args.id",
	}
	st.SetToolLineRules("plugin.b", []uischema.ToolLineRule{ruleB})

	gotEvalB, ok := st.EvalToolLineFor("issue_get", "zh", map[string]any{"id": "B-2"}, nil)
	if !ok || gotEvalB.Verb != "插件B查看" || gotEvalB.Target != "B-2" {
		t.Fatalf("expected later plugin.b to override issue_get, got=(%+v, %v)", gotEvalB, ok)
	}
	if _, ok := st.LookupToolLineRule("ticket_read"); !ok {
		t.Fatal("expected plugin.b exclusive alias ticket_read to be indexed")
	}

	// 移除后注册插件后，必须自动恢复 plugin.a 的前序规则，且清除 plugin.b 独占别名。
	st.RemoveToolLineRules("plugin.b")
	if _, ok := st.LookupToolLineRule("ticket_read"); ok {
		t.Fatal("removed plugin.b alias ticket_read must no longer exist")
	}
	gotRestored, ok := st.EvalToolLineFor("issue_get", "zh", map[string]any{"id": "A-3"}, nil)
	if !ok || gotRestored.Verb != "插件A查看" || gotRestored.Target != "A-3" {
		t.Fatalf("expected plugin.a rule to be restored after removing plugin.b, got=(%+v, %v)", gotRestored, ok)
	}

	// 传入空规则列表等价清除该插件规则。
	st.SetToolLineRules("plugin.a", nil)
	if _, ok := st.LookupToolLineRule("issue_get"); ok {
		t.Fatal("setting empty rules must remove owner's rules")
	}
	if _, ok := st.EvalToolLineFor("jira_get", "zh", nil, nil); ok {
		t.Fatal("cleared alias must not evaluate")
	}
}
