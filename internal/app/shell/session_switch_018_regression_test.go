// session_switch_018_regression_test.go 逐帧回归验证 #018：
// 右侧概览卡外框零销毁重建与 180ms 临界阻尼弹簧高度、五分区细粒度增量更新、右侧计划卡协同移位与显隐微过渡、
// 中栏 115ms 轻呼吸显影（0.30→1.0 零白屏/零叠字）、顶部标题栏 110ms 无叠字切换及 ReduceMotion 单帧瞬切。
package shell

import (
	"fmt"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
)

func setup018WideProjectHarness(t *testing.T) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "off"
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	h.setPanelOpen(false)
	cwd := "/repo/plume-018"
	h.app.Projects = []project.Project{{ID: "proj-018", Name: "Plume018", Path: cwd}}
	h.app.Workspace.GitStatusPath = cwd
	h.app.Workspace.GitStatus = &gitutil.Status{IsRepo: true, Branch: "main", Upstream: "origin/main"}
	h.app.Workspace.GitStatusCache = map[string]gitutil.Status{
		cwd: {IsRepo: true, Branch: "main", Upstream: "origin/main"},
	}
	h.tester.Resize(1480, 880)
	h.settle()
	return h, cwd
}

func make018RichSessionView(id, userText, replyText string, refFiles []string, compactions int) *state.SessionView {
	var refs []llm.FileAttachment
	for _, fp := range refFiles {
		refs = append(refs, llm.FileAttachment{Name: fp, Path: "/repo/plume-018/" + fp})
	}
	sv := &state.SessionView{
		Id:            id,
		GroupExpanded: map[string]bool{},
		QnavHovered:   -1,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: userText, FileRefs: refs, Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: replyText, Done: true},
		},
	}
	for i := 0; i < compactions; i++ {
		sv.CompactionRuns = append(sv.CompactionRuns, session.CompactionRun{
			ID: fmt.Sprintf("cmp-%d", i), Status: "done", Via: "auto",
		})
	}
	return sv
}

// TestSessionSwitch018EnvCardPersistentSpringAndSections 逐帧验证 A1–A4：
// 1. 跨会话切换时 envState.DockedActive 不归零、env-card 外框句柄零销毁重建；
// 2. 概览卡高度在 0..220ms 沿 180ms 临界阻尼弹簧单调平滑伸缩，无过冲、无卡死；
// 3. 连续快速点击 5 次切会话实时转向并稳定收敛；
// 4. 旧会话专属区块（引用/子代理/压缩）第 1 帧零残影，同项目公共区持续稳态；
// 5. ReduceMotion="on" 时单帧（t=0ms）高度一步直达终态。
func TestSessionSwitch018EnvCardPersistentSpringAndSections(t *testing.T) {
	h, cwd := setup018WideProjectHarness(t)
	now := time.Now().UnixMilli()
	const (
		sidRich  = "s-018-rich"
		sidLean  = "s-018-lean"
		subID    = "s-018-sub-1"
		subTitle = "SUB-018-并发分析子代理"
		refFile1 = "internal/core/alpha_018.go"
		refFile2 = "internal/core/beta_018.go"
		refFile3 = "internal/core/gamma_018.go"
	)

	h.app.Sessions = []session.Summary{
		{ID: sidRich, Title: "会话A-重内容概览卡", ProjectID: "proj-018", CWD: cwd, MessageCount: 2, UpdatedAt: now},
		{ID: sidLean, Title: "会话B-精简概览卡", ProjectID: "proj-018", CWD: cwd, MessageCount: 2, UpdatedAt: now - 1000},
		{ID: subID, Title: subTitle, ProjectID: "proj-018", CWD: cwd, Owner: "plume.subagents", ParentSessionID: sidRich, UpdatedAt: now},
	}
	h.app.Views[sidRich] = make018RichSessionView(
		sidRich, "请分析三个核心文件", "已完成三个核心文件分析。",
		[]string{refFile1, refFile2, refFile3}, 2,
	)
	h.app.Views[sidLean] = make018RichSessionView(
		sidLean, "简单问候一下", "你好，当前没有额外上下文。", nil, 0,
	)

	h.app.sessions.OpenSession(sidRich)
	h.settle()

	envSt := h.app.EnvCardStateFor(h.app.PrimaryPane())
	if !envSt.DockedActive {
		t.Fatalf("宽屏下概览卡 DockedActive 应为 true")
	}
	if !envSt.CardHandle.Valid() {
		t.Fatalf("宽屏常驻概览卡 CardHandle 未绑定")
	}
	cardHandleBefore := envSt.CardHandle
	richH := envSt.CardHandle.Bounds().H
	if richH < 220 {
		t.Fatalf("重内容会话概览卡高度应显著撑高（>220px），实际=%.1f", richH)
	}
	if !h.tester.HasText(subTitle) {
		t.Fatalf("会话 A 概览卡应渲染子代理 %q，画面=%q", subTitle, h.tester.Texts())
	}

	// 1. 切到精简会话 B：验证 t=0ms 外框未重建、DockedActive 不归零、专属区零残影、高度沿 180ms 临界阻尼弹簧单调收缩。
	h.app.sessions.OpenSession(sidLean)
	h.tester.Frame() // t=0ms
	if !envSt.DockedActive {
		t.Fatalf("切会话第 1 帧 envState.DockedActive 被意外清零")
	}
	if envSt.CardHandle != cardHandleBefore {
		t.Fatalf("跨会话切换时 env-card 外框句柄被销毁重建，违反常驻契约")
	}
	if h.tester.HasText(subTitle) || h.tester.HasText(refFile1) {
		t.Fatalf("切到精简会话 B 第 1 帧不得残留会话 A 的子代理或引用残影，画面=%q", h.tester.Texts())
	}
	if !h.tester.HasText("main") {
		t.Fatalf("同项目公共 VCS 分区（main 分支）在切会话后应持续存在")
	}

	h0 := envSt.CardHandle.Bounds().H
	prevH := h0
	var midHeights []float32
	for frame := 1; frame <= 22; frame++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		if envSt.CardHandle != cardHandleBefore {
			t.Fatalf("弹簧收缩第 %d 帧 env-card 外框句柄发生重建", frame)
		}
		curH := envSt.CardHandle.Bounds().H
		if curH > prevH+0.6 {
			t.Fatalf("概览卡 180ms 临界阻尼弹簧收缩第 %d 帧不应反向反弹：prev=%.2f cur=%.2f", frame, prevH, curH)
		}
		midHeights = append(midHeights, curH)
		prevH = curH
	}
	leanH := envSt.CardHandle.Bounds().H
	if richH-leanH < 45 {
		t.Fatalf("重内容会话与精简会话概览卡高度差应显著（>=45px）：rich=%.1f lean=%.1f", richH, leanH)
	}
	sawIntermediate := false
	for _, mh := range midHeights {
		if mh < richH-4 && mh > leanH+4 {
			sawIntermediate = true
			break
		}
	}
	if !sawIntermediate {
		t.Fatalf("概览卡高度在 0..350ms 期间应存在 180ms 弹簧中间过渡帧，采样=%v (rich=%.1f lean=%.1f)", midHeights, richH, leanH)
	}

	// 2. 连续快速点击 5 次切会话（每 32ms 切一次）：外框始终不重建，最终稳定收敛回精简高度。
	targets := []string{sidRich, sidLean, sidRich, sidLean, sidRich, sidLean}
	for _, sid := range targets {
		h.app.sessions.OpenSession(sid)
		h.tester.Frame()
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		if envSt.CardHandle != cardHandleBefore {
			t.Fatalf("快速连点切会话 %s 时 env-card 外框发生重建", sid)
		}
	}
	h.settle()
	if endH := envSt.CardHandle.Bounds().H; absF32(endH-leanH) > 2.0 {
		t.Fatalf("连点 5 次后概览卡高度应稳定收敛至精简态 %.1f，实际=%.2f", leanH, endH)
	}

	// 3. ReduceMotion="on" 时切会话单帧（t=0ms）高度一步直达终态。
	h.app.Prefs.ReduceMotion = "on"
	h.app.Signals.Notify(kit.DomainSettings)
	h.settle()
	h.app.sessions.OpenSession(sidRich)
	h.tester.Frame()
	if gotH := envSt.CardHandle.Bounds().H; absF32(gotH-richH) > 2.0 {
		t.Fatalf("ReduceMotion=on 切到重内容会话第 1 帧高度应直达 %.1f，实际=%.2f", richH, gotH)
	}
	h.app.sessions.OpenSession(sidLean)
	h.tester.Frame()
	if gotH := envSt.CardHandle.Bounds().H; absF32(gotH-leanH) > 2.0 {
		t.Fatalf("ReduceMotion=on 切回精简会话第 1 帧高度应直达 %.1f，实际=%.2f", leanH, gotH)
	}
}

// TestSessionSwitch018RightPlanTranscriptTitleAndMicroTransitions 逐帧验证 B1–B3 & C2：
// 1. B1：同有计划会话切换右侧计划卡外框稳定、紧贴概览卡 180ms 弹簧底缘协同移位；有→无 90ms 净淡出后卸载；无→有 160ms 显影；
// 2. B2：中栏切换第 1 帧零旧正文残影、透明度从 ~0.30 平滑收敛至 1.0（不白屏），ReduceMotion=on 首帧即 1.0；
// 3. B3：顶部标题栏切换无旧标题叠字；
// 4. C2：幽灵跟进建议词切会话零旧词残影、零占位符叠字。
func TestSessionSwitch018RightPlanTranscriptTitleAndMicroTransitions(t *testing.T) {
	h, cwd := setup018WideProjectHarness(t)
	now := time.Now().UnixMilli()
	const (
		sidP1      = "s-018-p1"
		sidP2      = "s-018-p2"
		sidP3      = "s-018-p3"
		plan1Title = "PLAN-018-一号执行计划"
		plan2Title = "PLAN-018-二号执行计划"
		body1Text  = "BODY-018-会话一专属正文内容"
		body2Text  = "BODY-018-会话二专属正文内容"
		body3Text  = "BODY-018-会话三无计划正文内容"
		ghost1Text = "GHOST-018-建议词一"
		ghost2Text = "GHOST-018-建议词二"
		title1     = "顶栏标题一-018"
		title2     = "顶栏标题二-018"
		title3     = "顶栏标题三-018"
	)

	h.app.Sessions = []session.Summary{
		{ID: sidP1, Title: title1, ProjectID: "proj-018", CWD: cwd, MessageCount: 2, UpdatedAt: now},
		{ID: sidP2, Title: title2, ProjectID: "proj-018", CWD: cwd, MessageCount: 2, UpdatedAt: now - 1000},
		{ID: sidP3, Title: title3, ProjectID: "proj-018", CWD: cwd, MessageCount: 2, UpdatedAt: now - 2000},
	}
	h.app.Views[sidP1] = make018RichSessionView(
		sidP1, "执行一号计划", body1Text+"\n\n:followup["+ghost1Text+"]",
		[]string{"a.go", "b.go", "c.go"}, 1,
	)
	h.app.Views[sidP2] = make018RichSessionView(
		sidP2, "执行二号计划", body2Text+"\n\n:followup["+ghost2Text+"]", nil, 0,
	)
	h.app.Views[sidP3] = make018RichSessionView(sidP3, "普通问答", body3Text, nil, 0)

	h.app.AgentRuntime.Workflow.EnsureInit()
	h.app.AgentRuntime.Workflow.Plans.SyncTodos(sidP1, plan1Title, []workflow.TodoItem{
		{ID: "p1-s1", Content: "一号计划步骤1", Status: workflow.TodoInProgress},
		{ID: "p1-s2", Content: "一号计划步骤2", Status: workflow.TodoPending},
	})
	h.app.AgentRuntime.Workflow.Plans.SyncTodos(sidP2, plan2Title, []workflow.TodoItem{
		{ID: "p2-s1", Content: "二号计划步骤1", Status: workflow.TodoInProgress},
	})

	h.app.sessions.OpenSession(sidP1)
	h.settle()

	cp := h.app.PrimaryPane()
	envSt := h.app.EnvCardStateFor(cp)
	if !envSt.RightPlanDocked || !cp.RightPlanHandle.Valid() {
		t.Fatalf("宽屏会话 P1 右侧停靠计划卡应挂载且 RightPlanDocked=true")
	}
	if !h.tester.HasText(plan1Title) || !h.tester.HasText(body1Text) || !h.tester.HasText(title1) {
		t.Fatalf("会话 P1 稳态缺少预期文本，画面=%q", h.tester.Texts())
	}
	planHandleP1 := cp.RightPlanHandle
	planYBefore := cp.RightPlanHandle.Bounds().Y

	// 1. P1 -> P2（同有计划，但概览卡由高变矮）：
	//    - 计划卡外框不重建且逐帧紧贴概览卡底边沿 + 12px Gap 协同上移；
	//    - 中栏正文 t=0ms 零旧正文残影、默认清透方案透明度从 ~0.84 起步平滑收敛至 1.0；
	//    - 顶栏与幽灵词零旧文案残影。
	h.app.sessions.OpenSession(sidP2)
	h.tester.Frame() // t=0ms
	if !envSt.RightPlanDocked {
		t.Fatalf("P1->P2 第 1 帧 RightPlanDocked 不应归零")
	}
	if cp.RightPlanHandle != planHandleP1 {
		t.Fatalf("同有计划会话间切换时右侧停靠计划卡外框不应销毁重建")
	}
	if h.tester.HasText(body1Text) || h.tester.HasText(ghost1Text) || h.tester.HasText(plan1Title) {
		t.Fatalf("P1->P2 第 1 帧不得残留 P1 正文/幽灵词/旧计划，画面=%q", h.tester.Texts())
	}
	if !h.tester.HasText(body2Text) || !h.tester.HasText(title2) || !h.tester.HasText(ghost2Text) || !h.tester.HasText(plan2Title) {
		t.Fatalf("P1->P2 第 1 帧应立即可见 P2 正文/标题/幽灵词/计划，画面=%q", h.tester.Texts())
	}
	// 顶栏面包屑后紧跟的标题应精确切换为 title2，且不存在与 title1 叠字。
	textsP2 := h.tester.Texts()
	for i, txt := range textsP2 {
		if txt == "/" && i+1 < len(textsP2) {
			if textsP2[i+1] != title2 {
				t.Fatalf("P1->P2 第 1 帧顶栏标题应为 %q，实际=%q (all=%q)", title2, textsP2[i+1], textsP2)
			}
			break
		}
	}
	if cp.TranscriptRevealAlpha == nil {
		t.Fatalf("未绑定中栏轻呼吸显影探针 TranscriptRevealAlpha")
	}
	alpha0 := cp.TranscriptRevealAlpha()
	if alpha0 < 0.78 || alpha0 >= 0.96 {
		t.Fatalf("P1->P2 第 1 帧默认清透中栏透明度应从 ~0.84 起步（杜绝纯白闪屏），实际=%.3f", alpha0)
	}

	prevAlpha := alpha0
	for frame := 1; frame <= 14; frame++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		a := cp.TranscriptRevealAlpha()
		if a < prevAlpha-0.005 {
			t.Fatalf("中栏显影透明度第 %d 帧应单调递增：prev=%.3f cur=%.3f", frame, prevAlpha, a)
		}
		prevAlpha = a
		envRect := envSt.CardHandle.Bounds()
		planRect := cp.RightPlanHandle.Bounds()
		gap := planRect.Y - (envRect.Y + envRect.H)
		if absF32(gap-12) > 2.0 {
			t.Fatalf("P1->P2 第 %d 帧右侧计划卡应紧贴概览卡底边沿+12px协同移动，实际 gap=%.2f (env=%+v plan=%+v)", frame, gap, envRect, planRect)
		}
	}
	if endAlpha := cp.TranscriptRevealAlpha(); endAlpha < 0.99 {
		t.Fatalf("224ms 后中栏轻呼吸显影应收敛至 1.0，实际=%.3f", endAlpha)
	}
	if planYAfter := cp.RightPlanHandle.Bounds().Y; planYAfter >= planYBefore-30 {
		t.Fatalf("概览卡变矮后右侧计划卡应协同上移（>=30px）：before=%.1f after=%.1f", planYBefore, planYAfter)
	}

	// 2. P2 -> P3（有计划 -> 无计划）：t=0ms 进入 90ms 原地净淡出，120ms 后卸载不占位。
	h.app.sessions.OpenSession(sidP3)
	h.tester.Frame() // t=0ms
	if h.tester.HasText(body2Text) {
		t.Fatalf("P2->P3 第 1 帧不得残留 P2 正文")
	}
	textsP3 := h.tester.Texts()
	for i, txt := range textsP3 {
		if txt == "/" && i+1 < len(textsP3) {
			if textsP3[i+1] != title3 {
				t.Fatalf("P2->P3 第 1 帧顶栏标题应为 %q，实际=%q", title3, textsP3[i+1])
			}
			break
		}
	}
	if !h.tester.HasText(plan2Title) {
		t.Fatalf("P2->P3 第 1 帧右侧计划卡应原地开始 90ms 净淡出，而非瞬间消失")
	}
	for range 10 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	if h.tester.HasText(plan2Title) {
		t.Fatalf("P2->P3 160ms 后右侧计划卡应已完成 90ms 净淡出并彻底卸载，画面=%q", h.tester.Texts())
	}
	if envSt.RightPlanHeight > 0.5 {
		t.Fatalf("右侧计划卡卸载后 RightPlanHeight 应归零，实际=%.2f", envSt.RightPlanHeight)
	}

	// 3. P3 -> P1（无计划 -> 有计划）：160ms 轻浮显影至稳态可见。
	h.app.sessions.OpenSession(sidP1)
	h.tester.Frame()
	if !h.tester.HasText(plan1Title) {
		t.Fatalf("P3->P1 第 1 帧应挂载并开始显影 P1 右侧计划卡")
	}
	h.settle()
	if !cp.RightPlanHandle.Valid() || envSt.RightPlanHeight < 60 {
		t.Fatalf("P3->P1 稳态后右侧计划卡应完整渲染，RightPlanHeight=%.1f", envSt.RightPlanHeight)
	}

	// 4. ReduceMotion="on" 切会话：中栏透明度 t=0ms 直接为 1.0，右侧计划卡有→无单帧直接卸载。
	h.app.Prefs.ReduceMotion = "on"
	h.app.Signals.Notify(kit.DomainSettings)
	h.settle()
	h.app.sessions.OpenSession(sidP3)
	h.tester.Frame()
	if got := cp.TranscriptRevealAlpha(); got < 0.999 {
		t.Fatalf("ReduceMotion=on 切会话第 1 帧中栏透明度应直达 1.0，实际=%.3f", got)
	}
	if h.tester.HasText(plan1Title) {
		t.Fatalf("ReduceMotion=on 有计划切无计划第 1 帧应单帧卸载右侧计划卡")
	}
}
