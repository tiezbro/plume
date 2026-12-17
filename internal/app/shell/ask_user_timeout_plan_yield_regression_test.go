// ask_user_timeout_plan_yield_regression_test.go 回归验证：
//  1. ask_user 默认 5 分钟超时且自动按推荐项继续（submit_plan 保持 30 分钟）；
//  2. 展开态统一计划卡（BuildDockedComposerPlanLive）在弹出 ask_user/审批浮卡时同步让位，
//     无论 1024×652 还是 900×460 矮窗，ask_user 标题/倒计时/选项/确认按钮均严格位于可视区内且提交后恢复计划卡；
//  3. 停留在插件市场等非对话页时，后台会话的 ask_user 会在页面底部弹出「前往回答」跳转条并一键直达处理。
package shell

import (
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
)

func TestAskUserFiveMinuteTimeoutAndRecommendedFallback(t *testing.T) {
	if turnhost.AskUserTimeout != 5*time.Minute {
		t.Fatalf("ask_user 默认超时应为 5 分钟，实际=%v", turnhost.AskUserTimeout)
	}
	if turnhost.HumanRequestTimeout != 30*time.Minute {
		t.Fatalf("submit_plan 默认超时应保持 30 分钟，实际=%v", turnhost.HumanRequestTimeout)
	}

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}
	h.app.Views[sess.ID] = &state.SessionView{Id: sess.ID, Cancel: func() {}}
	h.app.CurrentID = sess.ID
	h.app.Signals.Notify()
	h.settle()

	in := workflow.AskUserInput{
		Question: "默认按哪种样式修复？",
		Options: []workflow.AskOption{
			{Label: "方案 A：消息输入框上下内边距对称", Recommended: true},
			{Label: "方案 B：仅调按钮文字基线"},
		},
		SelectionMode: "single",
	}
	payload, _ := json.Marshal(in)
	requester := turnhost.BuildHumanRequester(&h.app.App, &h.app.turnHost, sess.ID)

	// 1. 验证默认超时下 ask_user 挂载的 ExpiresAt 约为 5 分钟（而非 30 分钟）。
	ctx1, cancel1 := context.WithCancel(context.Background())
	done1 := make(chan struct{})
	before := time.Now()
	go func() {
		_, _ = requester(ctx1, workflow.HumanRequest{
			ID: "ask-5m-check", CallID: "call-5m", SessionID: sess.ID,
			Kind: workflow.HumanKindQuestion, Title: in.Question, Payload: payload,
		})
		close(done1)
	}()
	h.applyUntil("ask_user 入队", func() bool { return len(h.app.AgentRuntime.Approvals) == 1 })
	expDelta := h.app.AgentRuntime.Approvals[0].ExpiresAt.Sub(before)
	if expDelta < 4*time.Minute+50*time.Second || expDelta > 5*time.Minute+10*time.Second {
		t.Fatalf("ask_user 倒计时应约为 5 分钟，实际=%v", expDelta)
	}
	cancel1()
	<-done1
	h.applyUntil("ask_user 取消后清理", func() bool { return len(h.app.AgentRuntime.Approvals) == 0 })

	// 2. 验证短超时自动触发 Expired=true、清理浮卡，并由 CheckAskReply 自动采用推荐项。
	origTimeout := turnhost.AskUserTimeout
	t.Cleanup(func() { turnhost.AskUserTimeout = origTimeout })
	turnhost.AskUserTimeout = 50 * time.Millisecond

	respCh := make(chan workflow.HumanResponse, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, rerr := requester(context.Background(), workflow.HumanRequest{
			ID: "ask-expire-1", CallID: "call-exp-1", SessionID: sess.ID,
			Kind: workflow.HumanKindQuestion, Title: in.Question, Payload: payload,
		})
		errCh <- rerr
		respCh <- resp
	}()
	h.applyUntil("超时 ask_user 自动退队", func() bool {
		select {
		case rerr := <-errCh:
			if rerr != nil {
				t.Errorf("ask_user 超时不应返回错误: %v", rerr)
			}
			return true
		default:
			return false
		}
	})
	resp := <-respCh
	if !resp.Expired {
		t.Fatalf("ask_user 超时应返回 Expired=true，实际=%+v", resp)
	}
	h.applyUntil("超时后 Overlays.Approvals 清空", func() bool { return len(h.app.AgentRuntime.Approvals) == 0 })

	sum, text, status, cerr := workflow.CheckAskReply(in, workflow.AskUserReply{Expired: true})
	if cerr != nil || status != "unanswered" || !strings.Contains(sum, "方案 A") || !strings.Contains(text, "方案 A") {
		t.Fatalf("超时应按推荐项继续：sum=%q text=%q status=%q err=%v", sum, text, status, cerr)
	}
}

func TestAskUserDockedPlanYieldsAndTopBoundsStayVisible(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h float32
	}{
		{"1024x652", 1024, 652},
		{"900x460_short", 900, 460},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.tester.Resize(tc.w, tc.h)
			setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
			sess, err := h.app.RT.Data.Store.Create(context.Background())
			if err != nil {
				t.Fatalf("create session: %v", err)
			}
			h.app.Sessions = []session.Summary{sess}
			view := &state.SessionView{
				Id:     sess.ID,
				Cancel: func() {},
				Messages: []*state.ChatMessage{
					{Id: 1, Seq: 0, Mine: true, Text: "快速修复样式异常问题", Done: true},
					{Id: 2, Seq: 1, Text: "先确认具体位置再动手修改。", Done: false},
				},
			}
			h.app.Views[sess.ID] = view
			h.app.CurrentID = sess.ID
			h.app.AgentRuntime.Workflow.EnsureInit()
			h.app.AgentRuntime.Workflow.Plans.SyncExecutionPlan(sess.ID, &workflow.UnifiedPlan{
				PlanID: "plan-yield-test",
				Title:  "计划",
				Goal:   "完成输入框居中、思考强度持久化、图片预览缩放与动画四项修复",
				Phase:  workflow.PhaseRunning,
				Steps: []workflow.PlanStep{
					{ID: "s1", Title: "输入框文字垂直居中修复", State: workflow.TodoInProgress},
					{ID: "s2", Title: "思考强度新会话继承上次选择", State: workflow.TodoCompleted},
					{ID: "s3", Title: "图片预览缩放交互", State: workflow.TodoPending},
					{ID: "s4", Title: "图片预览动画自然化", State: workflow.TodoPending},
					{ID: "s5", Title: "浏览器样式需求收口", State: workflow.TodoPending, AddedByAgent: true},
				},
			})
			h.app.AgentRuntime.Workflow.TodoOpen[view.UiKey()] = true
			h.app.Signals.Notify()
			h.settle()

			if !h.tester.HasText("输入框文字垂直居中修复") {
				t.Fatalf("弹出 ask_user 前应展示停靠计划卡片，texts=%q", h.tester.Texts())
			}
			cp := h.app.PrimaryPane()
			dockBefore := cp.EnsureComposerDockH().Peek()
			if dockBefore < 260 {
				t.Fatalf("展开 5 步计划卡时 ComposerDockH 应 >= 260，实际=%.1f", dockBefore)
			}

			// 推入 4 选项（含描述）ask_user 卡片。
			in := workflow.AskUserInput{
				Question: "「文字不在输入框中垂直居中」具体指哪一处？想确认位置避免修错地方。",
				Options: []workflow.AskOption{
					{Label: "消息输入框：占位文字/输入的文字整体偏上或偏下", Description: "大卡片里「输入消息…」那一行文字上下留白不匀", Recommended: true},
					{Label: "底部工具栏按钮文字", Description: "工具栏按钮里的文字与图标不在按钮中垂直居中"},
					{Label: "推理强度弹层里的文字", Description: "弹层中文字的行内垂直位置"},
					{Label: "输入文字后光标/文字贴顶", Description: "输入多行内容或带附件引用 chip 时文字不居中"},
				},
				SelectionMode: "single",
			}
			payload, _ := json.Marshal(in)
			requester := turnhost.BuildHumanRequester(&h.app.App, &h.app.turnHost, sess.ID)
			respCh := make(chan workflow.HumanResponse, 1)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				resp, _ := requester(ctx, workflow.HumanRequest{
					ID: "ask-plan-yield", CallID: "call-yield", SessionID: sess.ID,
					Kind: workflow.HumanKindQuestion, Title: in.Question, Payload: payload,
				})
				respCh <- resp
			}()
			h.applyUntil("ask_user 浮卡挂载", func() bool { return len(h.app.AgentRuntime.Approvals) == 1 })
			for range 25 {
				h.tester.Advance(16 * time.Millisecond)
				h.tester.Frame()
			}

			// 1. 停靠计划卡必须让位隐藏，且 ComposerDockH 回落（不叠罗汉）。
			if h.tester.HasText("输入框文字垂直居中修复") {
				t.Fatalf("ask_user 弹出期间停靠计划卡必须让位隐藏，texts=%q", h.tester.Texts())
			}
			if dockDuring := cp.EnsureComposerDockH().Peek(); dockDuring >= dockBefore-100 {
				t.Fatalf("计划卡让位后 ComposerDockH 应明显下降：before=%.1f during=%.1f", dockBefore, dockDuring)
			}

			// 2. 提问标题、超时默认提示、选项与确认按钮全部可见，且顶边严格在顶栏之下（绝不被顶出窗口）。
			qRect, okQ := h.tester.Find("「文字不在输入框中垂直居中」具体指哪一处？想确认位置避免修错地方。")
			if !okQ {
				t.Fatalf("ask_user 提问标题必须可见，texts=%q", h.tester.Texts())
			}
			if qRect.Y < 40 {
				t.Fatalf("ask_user 提问标题不得被顶出顶栏之外（期望 Y >= 40），实际 rect=%+v", qRect)
			}
			if !h.tester.HasText("超时自动按推荐：消息输入框：占位文字/输入的文字整体偏上或偏下") {
				t.Fatalf("ask_user 底栏应明示超时自动按推荐项继续，texts=%q", h.tester.Texts())
			}
			submitRect, okSub := h.tester.Find("确认选择")
			if !okSub || submitRect.Y+submitRect.H > tc.h-80 {
				t.Fatalf("ask_user 确认按钮应清晰位于输入框上方：ok=%v rect=%+v winH=%.1f", okSub, submitRect, tc.h)
			}

			if outDir := os.Getenv("PLUME_WRITE_ASK_VERIFY_DIR"); outDir != "" {
				_ = os.MkdirAll(outDir, 0o755)
				if img := h.tester.Image(); img != nil {
					if f, ferr := os.Create(filepath.Join(outDir, "fixed_ask_"+tc.name+".png")); ferr == nil {
						_ = png.Encode(f, img)
						_ = f.Close()
					}
				}
			}

			// 3. 交互点击选项 2 并点击「确认选择」，验证回答送达且停靠计划卡平滑恢复。
			if err := h.tester.Click("底部工具栏按钮文字"); err != nil {
				t.Fatalf("点击选项 2 失败: %v", err)
			}
			h.settle()
			if err := h.tester.Click("确认选择"); err != nil {
				t.Fatalf("点击确认选择失败: %v", err)
			}
			h.settle()
			for range 25 {
				h.tester.Advance(16 * time.Millisecond)
				h.tester.Frame()
			}
			select {
			case resp := <-respCh:
				var ar statewf.AskUserReply
				if err := json.Unmarshal(resp.Payload, &ar); err != nil || ar.Answer != "底部工具栏按钮文字" {
					t.Fatalf("提交结果应为底部工具栏按钮文字：err=%v reply=%+v", err, ar)
				}
			case <-time.After(time.Second):
				t.Fatal("点击确认选择后未收到 HumanResponse")
			}
			if !h.tester.HasText("输入框文字垂直居中修复") {
				t.Fatalf("ask_user 关闭后停靠计划卡应自动恢复显示，texts=%q", h.tester.Texts())
			}
			if u := h.tester.Untracked(); len(u) > 0 {
				t.Fatalf("存在 Untracked 读取: %v", u)
			}
			if se := h.tester.StaticEffects(); len(se) > 0 {
				t.Fatalf("存在 StaticEffects: %v", se)
			}
		})
	}
}

func TestNonChatPageShowsPendingAskUserBannerAndJumps(t *testing.T) {
	h := newHarness(t)
	h.tester.Resize(1080, 680)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	sess.Title = "快速修复样式异常问题"
	h.app.Sessions = []session.Summary{sess}
	h.app.Views[sess.ID] = &state.SessionView{Id: sess.ID, Cancel: func() {}}
	h.app.CurrentID = sess.ID

	// 切到插件市场（非对话页）。
	h.app.AgentRuntime.SidebarNav.OpenExtensions(&h.app.AgentRuntime.ExtensionsHub, stateext.TabPlugins)
	h.app.Signals.Notify()
	h.settle()

	// 在后台会话挂入 ask_user 请求。
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindQuestion,
		Req: agent.ApprovalRequest{
			ID:        "ask-nonchat-1",
			SessionID: sess.ID,
			Title:     "文字垂直居中指哪一处？",
			ToolName:  "ask_user",
		},
		AskPayload: &statewf.AskUserPayload{
			Question: "文字垂直居中指哪一处？",
			Options: []statewf.AskUserOption{
				{Label: "消息输入框", Recommended: true},
				{Label: "底部工具栏"},
			},
		},
		ExpiresAt: h.now().Add(4*time.Minute + 50*time.Second),
	}}
	h.app.Signals.Notify()
	h.settle()

	if !h.tester.HasText("前往回答") || !h.tester.HasText("文字垂直居中指哪一处？") {
		t.Fatalf("非对话页底部应渲染待回答跳转横幅，texts=%q", h.tester.Texts())
	}
	if err := h.tester.Click("前往回答"); err != nil {
		t.Fatalf("点击非对话页「前往回答」失败: %v", err)
	}
	h.settle()
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}

	if h.app.AgentRuntime.SidebarNav.IsExtensions() {
		t.Fatal("点击「前往回答」后应退出插件市场返回对话页")
	}
	if !h.tester.HasText("消息输入框") || !h.tester.HasText("确认选择") {
		t.Fatalf("跳回对话页后应直接呈现完整 ask_user 选项卡，texts=%q", h.tester.Texts())
	}
	if u := h.tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked 读取: %v", u)
	}
	if se := h.tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects: %v", se)
	}
}
