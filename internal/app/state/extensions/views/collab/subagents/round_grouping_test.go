// round_grouping_test.go 验证子智能体轮次归属与独立耗时、多轮自动展开防复弹、
// 外部引擎元数据回退、同角色多实例头像稳定性、工具卡片匹配以及结构化汇报排序与复制文本。
package subagents

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/mascot"
	"plume/internal/ui/tokens/icons"
)

func TestRoundGroupingAnchoringAndIndependentElapsed(t *testing.T) {
	rounds := []RoundWindow{
		{RoundIdx: 0, StartMs: 1000, EndMs: 5000, ToolCallIDs: []string{"tc-r0-a"}},
		{RoundIdx: 1, StartMs: 6000, EndMs: 0, ToolCallIDs: []string{"tc-r1-a"}},
	}
	tasks := []pluginapi.CollabTaskSnapshot{
		{
			ID: "sa-r0-a", ToolCallID: "tc-r0-a", Agent: "explore", Description: "早期任务",
			State: pluginapi.CollabTaskStateDone, CreatedAt: 1200, StartedAt: 1200, FinishedAt: 16200,
		},
		{
			// 无 ToolCallID 但创建时间在第一轮窗口内，不得被漂移到第二轮。
			ID: "sa-r0-time", Agent: "review", Description: "按时间锚定首轮",
			State: pluginapi.CollabTaskStateDone, CreatedAt: 2500, StartedAt: 2500, FinishedAt: 17500,
		},
		{
			ID: "sa-r1-a", ToolCallID: "tc-r1-a", Agent: "general", Description: "第二轮长任务",
			State: pluginapi.CollabTaskStateDone, CreatedAt: 6500, StartedAt: 6500, FinishedAt: 6500 + 271000,
		},
		{
			// 无 ToolCallID 且时间未落入前轮的活跃任务，兜底归入末轮。
			ID: "sa-r1-live", Agent: "verify", Description: "第二轮兜底活跃任务",
			State: pluginapi.CollabTaskStateRunning, CreatedAt: 0, StartedAt: 0,
		},
	}

	groups := GroupTasksByRound(tasks, rounds)
	if len(groups) != 2 {
		t.Fatalf("expected 2 round groups, got %d: %+v", len(groups), groups)
	}
	if groups[0].RoundIdx != 0 || len(groups[0].TaskIDs) != 2 {
		t.Fatalf("round 0 mismatch: %+v", groups[0])
	}
	if groups[1].RoundIdx != 1 || len(groups[1].TaskIDs) != 2 {
		t.Fatalf("round 1 mismatch: %+v", groups[1])
	}

	// 空轮次作用域必须返回 nil，绝不可退化为返回整会话全部任务。
	if got := FilterTasksByIDs(tasks, nil, true); got != nil {
		t.Fatalf("empty round-scoped filter must return nil, got %d tasks", len(got))
	}
	if got := FilterTasksByIDs(tasks, nil, false); len(got) != len(tasks) {
		t.Fatalf("unscoped filter must return all %d tasks, got %d", len(tasks), len(got))
	}

	// 两轮耗时统计各自独立，不受另一轮起止时间污染。
	r0Tasks := FilterTasksByIDs(tasks, groups[0].TaskIDs, true)
	r1Tasks := FilterTasksByIDs(tasks, []string{"sa-r1-a"}, true)
	now := time.UnixMilli(300000)
	elapsed0, prog0 := ComputeGroupStats(r0Tasks, now)
	elapsed1, prog1 := ComputeGroupStats(r1Tasks, now)
	if elapsed0 != "16s" {
		t.Fatalf("round 0 elapsed expected 16s (1200..17500), got %q", elapsed0)
	}
	if elapsed1 != "4m 31s" {
		t.Fatalf("round 1 elapsed expected 4m 31s, got %q", elapsed1)
	}
	if prog0 != 1 || prog1 != 1 {
		t.Fatalf("expected completed round progress=1, got prog0=%v prog1=%v", prog0, prog1)
	}
}

func TestRoundMultiRoundAutoOpenRespectsManualClose(t *testing.T) {
	tr := NewAutoOpenTracker()
	sid := "sess-multi-round"

	runningR1 := []pluginapi.CollabTaskSnapshot{
		{ID: "sa-1", State: pluginapi.CollabTaskStateRunning},
	}
	doneR1 := []pluginapi.CollabTaskSnapshot{
		{ID: "sa-1", State: pluginapi.CollabTaskStateDone},
	}
	runningR2 := []pluginapi.CollabTaskSnapshot{
		{ID: "sa-1", State: pluginapi.CollabTaskStateDone},
		{ID: "sa-2", State: pluginapi.CollabTaskStateRunning},
	}

	// 1. 切换进入已有活跃任务的会话仅登记基线，绝不误自动弹出面板。
	tr.ObserveBaseline(sid, runningR1)
	if opened, _ := tr.Evaluate(sid, runningR1); opened {
		t.Fatalf("baseline active session must not auto-open")
	}

	// 2. 任务归零后迎来新一轮 0 -> >0，自动弹出一次。
	if opened, _ := tr.Evaluate(sid, doneR1); opened {
		t.Fatalf("all-done state must not auto-open")
	}
	if opened, taskID := tr.Evaluate(sid, runningR2); !opened || taskID != "sa-2" {
		t.Fatalf("expected 0->1 wave to auto-open sa-2, got opened=%v taskID=%q", opened, taskID)
	}

	// 3. 用户手动关闭面板后，本轮运行期间绝不反复弹出；用仅含已完成旧轮的局部切片刷新也不得误清 manualClosed。
	tr.MarkManualClosed(sid)
	if !tr.IsManualClosed(sid) {
		t.Fatalf("expected manualClosed flag set")
	}
	if opened, _ := tr.Evaluate(sid, runningR2); opened {
		t.Fatalf("must not reopen while active wave continues after manual close")
	}
	tr.ObserveBaseline(sid, doneR1)
	if !tr.IsManualClosed(sid) {
		t.Fatalf("historical completed baseline must not reset manualClosed when active wave exists")
	}

	// 4. 整会话确实全部收尾（0 活跃）后重置 manualClosed，再起下一轮新波次才重新自动弹出。
	allDone := []pluginapi.CollabTaskSnapshot{
		{ID: "sa-1", State: pluginapi.CollabTaskStateDone},
		{ID: "sa-2", State: pluginapi.CollabTaskStateDone},
	}
	if opened, _ := tr.Evaluate(sid, allDone); opened {
		t.Fatalf("all-done transition must not auto-open")
	}
	if tr.IsManualClosed(sid) {
		t.Fatalf("expected manualClosed cleared after entire session reaches 0 active")
	}
	wave3 := append(allDone, pluginapi.CollabTaskSnapshot{ID: "sa-3", State: pluginapi.CollabTaskStateRunning})
	if opened, taskID := tr.Evaluate(sid, wave3); !opened || taskID != "sa-3" {
		t.Fatalf("expected new wave after full idle to auto-open sa-3, got opened=%v taskID=%q", opened, taskID)
	}
}

func TestRoundEngineMetaFallbackAndTaskAvatars(t *testing.T) {
	deps := Deps{
		EngineMeta: func(provider string) (string, string, bool) {
			if provider == "nova" {
				return "Nova Engine", "sparkles", true
			}
			return "", "", false
		},
	}
	if eng := ResolveEngineDisplay(deps, "nova"); eng.DisplayName != "Nova Engine" || eng.Icon != "sparkles" {
		t.Fatalf("expected EngineMeta hit, got %+v", eng)
	}
	if eng := ResolveEngineDisplay(deps, "demo-runner"); eng.DisplayName != "Demo Runner" {
		t.Fatalf("expected humanized slug fallback Demo Runner, got %+v", eng)
	}
	if eng := ResolveEngineDisplay(deps, "Acme CLI"); eng.DisplayName != "Acme CLI" {
		t.Fatalf("expected mixed-case name preserved, got %+v", eng)
	}
	if IconForName("sparkles") != icons.Sparkles || IconForName("gemini") != icons.Sparkles ||
		IconForName("openai") != icons.Brain || IconForName("terminal") != icons.Terminal {
		t.Fatalf("IconForName mapping mismatch")
	}
	if ProviderIcon(deps, "nova") != icons.Sparkles {
		t.Fatalf("ProviderIcon should honor EngineMeta icon name")
	}
	if got := ComposerPlaceholderForNative(false, deps, "nova"); !strings.Contains(got, "Nova Engine") {
		t.Fatalf("zh native placeholder missing engine name: %q", got)
	}
	if got := ComposerPlaceholderForNative(true, deps, "nova"); !strings.Contains(got, "Nova Engine") {
		t.Fatalf("en native placeholder missing engine name: %q", got)
	}

	// 同角色多路并行：保留同一家族轮廓，错开配色，且首个任务形象稳定不漂移。
	roster := []pluginapi.CollabTaskSnapshot{
		{ID: "sa-1", Agent: "general"},
		{ID: "sa-2", Agent: "general"},
		{ID: "sa-3", Agent: "general"},
	}
	av0Single := TaskAvatarFor(roster[:1], "sa-1", "general", nil)
	av0 := TaskAvatarFor(roster, "sa-1", "general", nil)
	av1 := TaskAvatarFor(roster, "sa-2", "general", nil)
	av2 := TaskAvatarFor(roster, "sa-3", "general", nil)
	if av0 != av0Single {
		t.Fatalf("first task avatar drifted when siblings joined: %+v vs %+v", av0, av0Single)
	}
	if av0.Shape != av1.Shape || av1.Shape != av2.Shape {
		t.Fatalf("same-role siblings must keep family shape: %+v %+v %+v", av0, av1, av2)
	}
	if av0.Color == av1.Color || av1.Color == av2.Color || av0.Color == av2.Color {
		t.Fatalf("same-role siblings should use distinct colors: %+v %+v %+v", av0, av1, av2)
	}

	// 工具匹配与 MCP sa-* 反查。
	for _, accepted := range []string{"task", "plume.subagents/task", "subagent", "mcp__plume__task", "mcp__plume_direct__task", "Agent"} {
		if !MatchesTaskCardTool(accepted) {
			t.Fatalf("expected MatchesTaskCardTool(%q) = true", accepted)
		}
	}
	for _, rejected := range []string{"stop_subagent", "yield", "read_file", ""} {
		if MatchesTaskCardTool(rejected) {
			t.Fatalf("expected MatchesTaskCardTool(%q) = false", rejected)
		}
	}
	if !IsNativeSubagentTool("Agent") || IsNativeSubagentTool("mcp__plume__task") {
		t.Fatalf("IsNativeSubagentTool classification mismatch")
	}
	if id := ExtractTaskIDFromResult("Subagent started (taskId: sa-a1b2c3d4)"); id != "sa-a1b2c3d4" {
		t.Fatalf("ExtractTaskIDFromResult failed: %q", id)
	}
	if st := MascotStateForTask(pluginapi.CollabTaskStateRunning, "", true, "grep"); st != mascot.StateListening {
		t.Fatalf("waiting approval must map to listening, got %v", st)
	}
}

func TestRoundStructuredReportSortAndCopyText(t *testing.T) {
	raw := json.RawMessage(`{
		"passed": true,
		"summary": "全部检查通过",
		"findings": [
			{"severity": "note", "title": "提示项", "file": "a.go", "line": 12},
			{"severity": "high", "title": "高危项", "file": "b.go", "line": 44, "detail": "需要修复"},
			{"severity": "medium", "title": "中危项", "file": "c.go", "line": 8}
		],
		"steps": [
			{"title": "第一步"},
			{"title": "第二步"}
		],
		"risks": [],
		"nested": {"owner": "core"}
	}`)
	sr, ok := ParseStructuredReport(raw)
	if !ok {
		t.Fatalf("expected structured report parsed")
	}
	if len(sr.Flags) != 1 || !sr.Flags[0].IsPassed || !sr.Flags[0].Value {
		t.Fatalf("unexpected flags: %+v", sr.Flags)
	}
	var findings []StructuredRecordItem
	for _, l := range sr.Lists {
		if l.Key == "findings" {
			findings = l.Records
		}
	}
	if len(findings) != 3 {
		t.Fatalf("expected 3 findings, got %d", len(findings))
	}
	if findings[0].Severity != "high" || findings[1].Severity != "medium" || findings[2].Severity != "note" {
		t.Fatalf("findings not sorted by severity: %+v", findings)
	}
	if findings[0].Path != "b.go:44" {
		t.Fatalf("expected file:line path b.go:44, got %q", findings[0].Path)
	}

	copied := BuildReportCopyText(raw, "", "")
	highIdx := strings.Index(copied, "[HIGH]")
	medIdx := strings.Index(copied, "[MEDIUM]")
	noteIdx := strings.Index(copied, "[NOTE]")
	if highIdx < 0 || medIdx < 0 || noteIdx < 0 || !(highIdx < medIdx && medIdx < noteIdx) {
		t.Fatalf("copy text missing severity ordering:\n%s", copied)
	}
	if !strings.Contains(copied, "1. 第一步") || !strings.Contains(copied, "nested:") {
		t.Fatalf("copy text missing ordered list or nested block:\n%s", copied)
	}
}
