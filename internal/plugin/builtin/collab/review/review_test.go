// review_test.go 覆盖 /review 参数解析、三档编排提示与动态 delegate 发现/降级、review_brief 落盘、同血缘读取、路径越界防护与并发竞态校验。
package review

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/scratch"
)

func TestParseCommandTargetsFlagsAndErrors(t *testing.T) {
	t.Run("empty defaults to local and configured effort", func(t *testing.T) {
		req, err := ParseCommand("   ", EffortHigh)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.TargetKind != TargetLocal || req.Target != "" || req.Effort != EffortHigh || req.EffortExplicit || req.PostComment {
			t.Fatalf("unexpected req: %+v", req)
		}
		reqDef, err := ParseCommand("", "")
		if err != nil || reqDef.Effort != EffortMedium {
			t.Fatalf("expected fallback medium effort, got %+v err=%v", reqDef, err)
		}
	})

	t.Run("pr refs and comment flag", func(t *testing.T) {
		for _, tc := range []struct {
			raw        string
			target     string
			wantEffort Effort
		}{
			{"123 --comment", "123", EffortHigh},
			{"1234567 --comment", "1234567", EffortHigh},
			{"42 --effort=low --comment", "42", EffortLow},
			{"#128 --comment --effort high", "#128", EffortHigh},
			{"PR #42 --effort=low --comment", "PR #42", EffortLow},
			{"https://github.com/org/repo/pull/99 --comment", "https://github.com/org/repo/pull/99", EffortHigh},
		} {
			req, err := ParseCommand(tc.raw, EffortMedium)
			if err != nil {
				t.Fatalf("ParseCommand(%q) failed: %v", tc.raw, err)
			}
			if req.TargetKind != TargetPR || req.Target != tc.target || !req.PostComment || req.Effort != tc.wantEffort {
				t.Fatalf("ParseCommand(%q) => %+v wantEffort=%s", tc.raw, req, tc.wantEffort)
			}
		}
	})

	t.Run("git ref and branch range", func(t *testing.T) {
		req, err := ParseCommand("origin/main...HEAD --effort medium", EffortLow)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.TargetKind != TargetRef || req.Target != "origin/main...HEAD" || req.Effort != EffortMedium || !req.EffortExplicit {
			t.Fatalf("unexpected ref req: %+v", req)
		}

		br, err := ParseCommand("feat/auth-refactor", EffortMedium)
		if err != nil {
			t.Fatalf("unexpected branch error: %v", err)
		}
		if br.TargetKind != TargetRef || br.Target != "feat/auth-refactor" {
			t.Fatalf("expected branch feat/auth-refactor to classify as TargetRef, got %+v", br)
		}
	})

	t.Run("explicit file list", func(t *testing.T) {
		req, err := ParseCommand("internal/a.go internal/b.go --effort low", EffortMedium)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.TargetKind != TargetFiles || !slices.Equal(req.Files, []string{"internal/a.go", "internal/b.go"}) || req.Effort != EffortLow {
			t.Fatalf("unexpected files req: %+v", req)
		}
	})

	t.Run("multi-word target and double-dash literal", func(t *testing.T) {
		req, err := ParseCommand("auth middleware retry flow --effort high --comment", EffortLow)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.TargetKind != TargetCustom || req.Target != "auth middleware retry flow" || req.Effort != EffortHigh || !req.PostComment {
			t.Fatalf("unexpected multi-word req: %+v", req)
		}

		lit, err := ParseCommand(`--effort low -- "custom --flag target"`, EffortMedium)
		if err != nil {
			t.Fatalf("unexpected literal error: %v", err)
		}
		if lit.Target != "custom --flag target" || lit.Effort != EffortLow {
			t.Fatalf("unexpected literal req: %+v", lit)
		}
	})

	t.Run("error cases", func(t *testing.T) {
		for _, bad := range []struct {
			raw     string
			wantErr error
		}{
			{"--effort ultra", ErrInvalidEffort},
			{"--effort=extreme", ErrInvalidEffort},
			{"--effort", ErrInvalidEffort},
			{"--unknown-opt", ErrInvalidFlag},
			{"--comment=maybe", ErrInvalidFlag},
			{`"unclosed quote`, ErrUnclosedQuote},
		} {
			_, err := ParseCommand(bad.raw, EffortMedium)
			if !errors.Is(err, bad.wantErr) {
				t.Fatalf("ParseCommand(%q): err=%v want %v", bad.raw, err, bad.wantErr)
			}
		}
	})
}

func TestDynamicDelegateDiscoveryAndThreeTierPrompts(t *testing.T) {
	metas := []prompt.ToolMeta{
		{Name: "read", Kind: prompt.ToolKindView, Builtin: true},
		{Name: "custom_orchestrator", Kind: prompt.ToolKind("delegate"), Plugin: "plume.custom", Builtin: true},
		{Name: "custom_orchestrator", Kind: prompt.ToolKind("delegate"), Plugin: "plume.custom", Builtin: true},
		{Name: "secondary_runner", Kind: prompt.ToolKind("Delegate"), Plugin: "plume.other", Builtin: true},
		{Name: "", Kind: prompt.ToolKind("delegate")},
	}
	found := FindDelegateTools(metas)
	if !slices.Equal(found, []string{"custom_orchestrator", "secondary_runner"}) {
		t.Fatalf("FindDelegateTools mismatch: got %v", found)
	}
	primary, ok := PrimaryDelegateTool(metas)
	if !ok || primary != "custom_orchestrator" {
		t.Fatalf("PrimaryDelegateTool mismatch: primary=%q ok=%v", primary, ok)
	}

	// 验证不硬编码 "task" 工具名，且三档力度各具差异化编排指令。
	reqLow, _ := ParseCommand("main..HEAD --effort low", EffortMedium)
	pLow := BuildReviewPrompt(PromptOptions{Request: reqLow, Tools: metas, ScratchDir: "/tmp/s1"})
	if !strings.Contains(pLow, "`custom_orchestrator`") || strings.Contains(pLow, "`task`") {
		t.Fatalf("low prompt must dynamically use custom_orchestrator without hardcoding task:\n%s", pLow)
	}
	if !strings.Contains(pLow, "Dispatch 1 `review` subagent") || !strings.Contains(pLow, "`review_brief`") {
		t.Fatalf("low prompt missing expected fast-pass guidance:\n%s", pLow)
	}

	reqMed, _ := ParseCommand("--effort medium", EffortMedium)
	pMed := BuildReviewPrompt(PromptOptions{Request: reqMed, Tools: metas})
	for _, want := range []string{"Dispatch 3 parallel specialized `review` subagents", "consolidated `review` rebuttal", "CONFIRMED", "PLAUSIBLE", "Preserve the subagents' original findings verbatim", "修", "不修", "问人"} {
		if !strings.Contains(pMed, want) {
			t.Fatalf("medium prompt missing %q:\n%s", want, pMed)
		}
	}

	reqHigh, _ := ParseCommand("77 --comment", EffortMedium)
	if reqHigh.TargetKind != TargetPR || reqHigh.Effort != EffortHigh {
		t.Fatalf("pure numeric PR review without explicit --effort must classify as TargetPR and default to high, got %+v", reqHigh)
	}
	pHigh := BuildReviewPrompt(PromptOptions{Request: reqHigh, Tools: metas})
	for _, want := range []string{"Dispatch 4 parallel specialized `review` subagents", "independent `review` subagent", "adversarially challenge", "rebut", "CONFIRMED", "PLAUSIBLE", "Preserve the subagents' original findings verbatim", "Comment mode: enabled", "`77`", "修", "不修", "问人"} {
		if !strings.Contains(pHigh, want) {
			t.Fatalf("high PR prompt missing %q:\n%s", want, pHigh)
		}
	}
	if strings.Contains(pHigh, "`review_brief`") {
		t.Fatalf("PR review prompt must NOT ask to call review_brief:\n%s", pHigh)
	}

	// 无 delegate 工具时不再单会话自己审，返回明确引导去「设置 › 智能体」开启子智能体的阻断计划。
	noDelegate := []prompt.ToolMeta{
		{Name: "read", Kind: prompt.ToolKindView, Builtin: true},
		{Name: BriefToolName, Plugin: PluginID, Builtin: true},
	}
	if _, ok := PrimaryDelegateTool(noDelegate); ok {
		t.Fatal("expected no delegate tool found")
	}
	for _, eff := range []Effort{EffortLow, EffortMedium, EffortHigh} {
		req := ReviewRequest{TargetKind: TargetLocal, Effort: eff}
		plan := PlanReview(PromptOptions{Request: req, Tools: noDelegate})
		if !plan.Blocked || plan.Reason != BlockReasonNoDelegate || !strings.Contains(plan.Notice, "设置 › 智能体") {
			t.Fatalf("missing delegate for %s must block with Settings › Agents notice, got %+v", eff, plan)
		}
	}

	// 子智能体会话敲 /review 拒绝审自身改动；侧边聊天敲 /review 改审主对话改动、low 力度且只报告不修。
	subPlan := PlanReview(PromptOptions{Request: ReviewRequest{TargetKind: TargetLocal, Effort: EffortHigh}, Tools: metas, SessionRole: SessionRoleSubagent})
	if !subPlan.Blocked || subPlan.Reason != BlockReasonSubagentSession || !strings.Contains(subPlan.Notice, "主对话") {
		t.Fatalf("subagent session must block /review, got %+v", subPlan)
	}
	sidePlan := PlanReview(PromptOptions{Request: ReviewRequest{TargetKind: TargetLocal, Effort: EffortHigh}, Tools: noDelegate, SessionRole: SessionRoleSideChat})
	if sidePlan.Blocked || !strings.Contains(sidePlan.Prompt, "side-chat") || !strings.Contains(sidePlan.Prompt, "`low`") || !strings.Contains(sidePlan.Prompt, "report only") || strings.Contains(sidePlan.Prompt, "`review_brief`") {
		t.Fatalf("side-chat /review must generate low-effort read-only main review prompt, got %+v", sidePlan)
	}
}

func TestBriefToolWritesIntentWithContextAndLineageVisibility(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := session.Open(ctx, filepath.Join(dir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	parent, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	child, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parent.ID,
		Owner:    "plume.subagents",
		Title:    "review-subagent",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 写入用户原话、合成消息（应跳过）与已批准的 submit_plan 结果。
	if err := store.Append(ctx, parent.ID, llm.Message{
		Role:        llm.RoleUser,
		DisplayText: "请重构鉴权中间件并重点检查并发安全",
		Content:     []llm.Content{{Type: "text", Text: "请重构鉴权中间件并重点检查并发安全"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, parent.ID, llm.Message{
		Role:      llm.RoleUser,
		Synthetic: true,
		Content:   []llm.Content{{Type: "text", Text: "<env>synthetic should not appear</env>"}},
	}); err != nil {
		t.Fatal(err)
	}
	planDet, _ := json.Marshal(workflow.PlanDetails{
		Title:  "Auth Middleware Refactor Plan",
		Plan:   "## Goal\nEliminate token refresh race.\n## Verification\nRun go test -race.",
		File:   "/tmp/plans/plan-auth.md",
		Status: "approved",
		Notes:  "Keep backward compatibility with legacy header.",
	})
	if err := store.Append(ctx, parent.ID, llm.Message{
		Role: llm.RoleUser,
		Content: []llm.Content{{
			Type:      "tool_result",
			ToolUseID: "plan-call-1",
			Name:      "submit_plan",
			Result:    "approved",
			Details:   planDet,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	mgr := scratch.NewManager(dir)
	tool := NewBriefTool()

	// 验证工具元数据与顶层会话限制。
	meta := tool.Meta()
	if meta.Name != BriefToolName || meta.Plugin != PluginID || !meta.Builtin || !tool.TopLevelOnly() || tool.ReadOnly() {
		t.Fatalf("unexpected tool meta/flags: meta=%+v topOnly=%v ro=%v", meta, tool.TopLevelOnly(), tool.ReadOnly())
	}
	reg := agent.NewRegistry()
	reg.RegisterPluginTool(PluginID, tool)
	if len(reg.DefinitionsFor(true)) != 1 || len(reg.DefinitionsFor(false)) != 0 {
		t.Fatalf("review_brief must only be exposed to top-level sessions")
	}

	// 非顶层会话直接调用应返回错误。
	childOut := tool.Execute(ctx, &agent.ToolContext{
		SessionID:  child.ID,
		IsTopLevel: false,
		Scratch:    mgr,
		Store:      store,
	}, json.RawMessage(`{"background":"x","implementation":"y"}`))
	if !childOut.IsError {
		t.Fatal("expected error when non-top-level session executes review_brief")
	}

	// 顶层会话正常执行。
	rawIn := json.RawMessage(`{
		"background": "Fix race condition during OAuth token refresh",
		"decisions": "Use singleflight per provider key instead of global mutex",
		"implementation": "Added tokenGroup deduplication and context-aware wait",
		"files": ["internal/auth/refresh.go", "internal/auth/refresh_test.go", "internal/auth/refresh.go"],
		"out_of_scope": "Token persistence schema changes",
		"unverified": "Multi-process lock contention",
		"focus": "Deadlock or goroutine leak on canceled context"
	}`)
	out := tool.Execute(ctx, &agent.ToolContext{
		SessionID:  parent.ID,
		IsTopLevel: true,
		Scratch:    mgr,
		Store:      store,
	}, rawIn)
	if out.IsError {
		t.Fatalf("review_brief execution failed: %s", out.Content)
	}

	var det BriefDetails
	if err := json.Unmarshal(out.Details, &det); err != nil {
		t.Fatalf("unmarshal BriefDetails failed: %v", err)
	}
	if det.FileCount != 2 || det.UserUtterances != 1 || !det.HasApprovedPlan || det.ApprovedPlanTitle != "Auth Middleware Refactor Plan" {
		t.Fatalf("unexpected BriefDetails: %+v", det)
	}
	if !strings.HasSuffix(det.Path, "/review/intent.md") {
		t.Fatalf("unexpected intent path: %q", det.Path)
	}

	rawMD, err := os.ReadFile(filepath.FromSlash(det.Path))
	if err != nil {
		t.Fatalf("read written intent.md failed: %v", err)
	}
	md := string(rawMD)
	for _, want := range []string{
		"# Review Brief",
		"Fix race condition during OAuth token refresh",
		"singleflight per provider key",
		"`internal/auth/refresh.go`",
		"Deadlock or goroutine leak",
		"请重构鉴权中间件并重点检查并发安全",
		"Auth Middleware Refactor Plan",
		"Eliminate token refresh race.",
		"Keep backward compatibility with legacy header.",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("intent.md missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "synthetic should not appear") {
		t.Fatalf("synthetic message must not leak into intent.md:\n%s", md)
	}

	// 验证同血缘 review 子智能体经 scratch.LineageDirs 可直接只读定位该 intent.md。
	lineageDirs, err := scratch.LineageDirs(mgr, []scratch.SessionLink{
		{ID: parent.ID},
		{ID: child.ID, ParentSessionID: parent.ID},
	}, child.ID)
	if err != nil {
		t.Fatalf("LineageDirs failed: %v", err)
	}
	allowed := false
	for _, ld := range lineageDirs {
		if workspace.WithinOrIs(ld, filepath.FromSlash(det.Path)) {
			allowed = true
			break
		}
	}
	if !allowed {
		t.Fatalf("child review subagent lineageDirs %v must cover intent.md %q", lineageDirs, det.Path)
	}
}

func TestResolveSafeBriefPathPreventsEscapesAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	mgr := scratch.NewManager(dir)
	outside := t.TempDir()

	// 1. 相对路径穿越、绝对路径、盘符路径、空路径与 NUL 字符一律拒绝。
	for _, badRel := range []string{
		"",
		"   ",
		"../escape.md",
		"review/../../escape.md",
		"/etc/passwd",
		`\windows\system32\evil.md`,
		"C:/evil.md",
		"review/bad\x00name.md",
	} {
		if got, err := ResolveSafeBriefPath(mgr, "sess-1", "", badRel); err == nil {
			t.Fatalf("expected error for relPath %q, got %q", badRel, got)
		}
	}

	// 2. 非法 sessionID 拒绝。
	if got, err := ResolveSafeBriefPath(mgr, "../evil", "", IntentRelPath); err == nil {
		t.Fatalf("expected error for escaping sessionID, got %q", got)
	}

	// 3. review 子目录为指向 scratch 外部的软链：拒绝。
	sDir, err := mgr.EnsureSessionDir("sess-sym-dir")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(sDir, "review")); err != nil {
		t.Fatalf("create symlink dir failed: %v", err)
	}
	if got, err := ResolveSafeBriefPath(mgr, "sess-sym-dir", "", IntentRelPath); !errors.Is(err, scratch.ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape for symlink review dir, got path=%q err=%v", got, err)
	}

	// 4. review/intent.md 为指向外部文件的软链：拒绝。
	sDir2, err := mgr.EnsureSessionDir("sess-sym-file")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sDir2, "review"), 0o700); err != nil {
		t.Fatal(err)
	}
	extFile := filepath.Join(outside, "target.md")
	if err := os.WriteFile(extFile, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extFile, filepath.Join(sDir2, "review", "intent.md")); err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveSafeBriefPath(mgr, "sess-sym-file", "", IntentRelPath); !errors.Is(err, scratch.ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape for symlink intent.md, got path=%q err=%v", got, err)
	}

	// 5. 软链指向同一 scratch root 下的另一个会话目录：同样拒绝。
	otherDir, err := mgr.EnsureSessionDir("sess-victim")
	if err != nil {
		t.Fatal(err)
	}
	attackerDir, err := mgr.EnsureSessionDir("sess-attacker")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherDir, filepath.Join(attackerDir, "review")); err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveSafeBriefPath(mgr, "sess-attacker", "", IntentRelPath); !errors.Is(err, scratch.ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape for cross-session symlink, got path=%q err=%v", got, err)
	}

	// 6. fallbackScratchDir 为软链时同样拒绝。
	symBase := filepath.Join(dir, "sym-base")
	if err := os.Symlink(outside, symBase); err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveSafeBriefPath(nil, "", symBase, IntentRelPath); !errors.Is(err, scratch.ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape for symlink fallback dir, got path=%q err=%v", got, err)
	}
}

func TestReviewDomainConcurrencyRace(t *testing.T) {
	dir := t.TempDir()
	mgr := scratch.NewManager(dir)
	tool := NewBriefTool()
	metas := []prompt.ToolMeta{{Name: "delegate_worker", Kind: DelegateToolKind, Builtin: true}}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sid := "sess-race-" + string(rune('a'+idx))
			for j := 0; j < 10; j++ {
				req, err := ParseCommand("internal/x.go --effort high --comment", EffortMedium)
				if err != nil {
					t.Errorf("ParseCommand error: %v", err)
					return
				}
				p := BuildReviewPrompt(PromptOptions{Request: req, Tools: metas})
				if !strings.Contains(p, "`delegate_worker`") {
					t.Errorf("prompt missing delegate tool")
					return
				}
				out := tool.Execute(context.Background(), &agent.ToolContext{
					SessionID:  sid,
					IsTopLevel: true,
					Scratch:    mgr,
				}, json.RawMessage(`{"background":"race check","implementation":"concurrent writes","files":["a.go"]}`))
				if out.IsError {
					t.Errorf("BriefTool error: %s", out.Content)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}
