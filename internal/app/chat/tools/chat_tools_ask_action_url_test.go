package tools

import (
	"errors"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/ui/tokens/theme"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked signal reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites detected: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("StaticEffects detected: %v", got)
	}
}

func TestAskUserCardActionURLValidRendersAndOpensExternalURL(t *testing.T) {
	const targetURL = "https://accounts.google.com/signin/continue?plt=tok123&continue=https%3A%2F%2Fdevelopers.google.com%2Fgemini-code-assist%2Fauth%2Fauth_success_gemini"
	type openCall struct {
		raw           string
		sessionID     string
		forceExternal bool
	}
	var opened []openCall

	a := &state.App{
		CurrentID: "s-ask-1",
		AgentRuntime: state.AgentRuntimeState{
			Approvals: []*state.PendingApproval{
				{
					Kind: statewf.RequestKindQuestion,
					Req: agent.ApprovalRequest{
						ID:        "ask-url-1",
						SessionID: "s-ask-1",
						Title:     "需要完成账号验证",
					},
					AskPayload: &statewf.AskUserPayload{
						Question:      "请先在浏览器完成账号验证，再点击继续。",
						ActionURL:     targetURL,
						ActionLabel:   "前往验证",
						SelectionMode: "single",
						Options: []statewf.AskUserOption{
							{Label: "已完成验证", Recommended: true},
						},
					},
					ExpiresAt: time.Now().Add(10 * time.Minute),
				},
			},
		},
	}
	h := &Host{
		OpenURL: func(raw, sessionID string, forceExternal bool) error {
			opened = append(opened, openCall{raw: raw, sessionID: sessionID, forceExternal: forceExternal})
			return nil
		},
	}
	v := newView(a, h)
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s-ask-1"

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			v.buildApprovalBannerFor(cp)
		})
	}, 760, 480)
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, "accounts.google.com") {
		t.Fatalf("合法 https:// ActionURL 应展示可信域名 accounts.google.com，画面=%q", tt.Texts())
	}
	if !strings.Contains(joined, "前往验证") {
		t.Fatalf("应展示自定义 ActionLabel「前往验证」，画面=%q", tt.Texts())
	}

	if err := tt.Click("前往验证"); err != nil {
		t.Fatalf("点击操作链接按钮失败：%v", err)
	}
	if len(opened) != 1 || opened[0].raw != targetURL || opened[0].sessionID != "s-ask-1" || !opened[0].forceExternal {
		t.Fatalf("Host.OpenURL 调用不匹配，got=%+v want={raw:%q sessionID:%q forceExternal:true}", opened, targetURL, "s-ask-1")
	}
	if len(a.PendingToasts) != 0 {
		t.Fatalf("成功打开链接不应触发错误 Toast，got=%+v", a.PendingToasts)
	}

	// 验证 Host.OpenURL 返回错误时通过 PushToast 反馈，不静默吞错。
	h.OpenURL = func(string, string, bool) error {
		return errors.New("browser unavailable")
	}
	tt.Frame()
	if err := tt.Click("前往验证"); err != nil {
		t.Fatalf("二次点击操作链接按钮失败：%v", err)
	}
	if len(a.PendingToasts) != 1 || !strings.Contains(a.PendingToasts[0].Title, "browser unavailable") {
		t.Fatalf("Host.OpenURL 失败时应推送包含错误信息的 Toast，got=%+v", a.PendingToasts)
	}
	assertCleanReactive(t, tt)
}

func TestAskUserCardActionURLFallbackLabel(t *testing.T) {
	const targetURL = "https://example.com/verify"
	var opened, openedSID string
	var openedForceExternal bool

	a := &state.App{
		CurrentID: "s-ask-fallback",
		AgentRuntime: state.AgentRuntimeState{
			Approvals: []*state.PendingApproval{
				{
					Kind: statewf.RequestKindQuestion,
					Req: agent.ApprovalRequest{
						ID:        "ask-url-fallback",
						SessionID: "s-ask-fallback",
						Title:     "打开验证链接",
					},
					AskPayload: &statewf.AskUserPayload{
						Question:  "请打开下方链接。",
						ActionURL: targetURL,
					},
					ExpiresAt: time.Now().Add(10 * time.Minute),
				},
			},
		},
	}
	v := newView(a, &Host{
		OpenURL: func(raw, sessionID string, forceExternal bool) error {
			opened, openedSID, openedForceExternal = raw, sessionID, forceExternal
			return nil
		},
	})
	p := kit.PlumePalette(true, s.Hex("#3b82f6"), 0)
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s-ask-fallback"

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			v.buildApprovalBannerFor(cp)
		})
	}, 760, 480)
	tt.SetDark(true)
	tt.Frame()

	if err := tt.Click("打开链接"); err != nil {
		t.Fatalf("ActionLabel 为空时应使用兜底文案「打开链接」，点击失败：%v", err)
	}
	if opened != targetURL || openedSID != "s-ask-fallback" || !openedForceExternal {
		t.Fatalf("Host.OpenURL = (%q, %q, %v), want (%q, %q, true)", opened, openedSID, openedForceExternal, targetURL, "s-ask-fallback")
	}
	assertCleanReactive(t, tt)
}

func TestAskUserCardActionURLRejectsUnsafeSchemesAndPayloads(t *testing.T) {
	cases := []struct {
		name      string
		actionURL string
	}{
		{name: "javascript scheme", actionURL: "javascript:alert(1)"},
		{name: "http scheme", actionURL: "http://accounts.google.com/signin/continue"},
		{name: "file scheme", actionURL: "file:///etc/passwd"},
		{name: "embedded userinfo", actionURL: "https://user:pass@accounts.google.com/signin"},
		{name: "empty userinfo at", actionURL: "https://@accounts.google.com/signin"},
		{name: "control char", actionURL: "https://accounts.google.com/a\r\nb"},
		{name: "whitespace", actionURL: "https://accounts.google.com/a b"},
		{name: "missing host", actionURL: "https:///no-host"},
		{name: "overlength", actionURL: "https://accounts.google.com/" + strings.Repeat("a", 2048)},
	}

	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			a := &state.App{
				CurrentID: "s-unsafe",
				AgentRuntime: state.AgentRuntimeState{
					Approvals: []*state.PendingApproval{
						{
							Kind: statewf.RequestKindQuestion,
							Req: agent.ApprovalRequest{
								ID:        "ask-unsafe-" + tc.name,
								SessionID: "s-unsafe",
								Title:     "提问",
							},
							AskPayload: &statewf.AskUserPayload{
								Question:    "请确认下一步",
								ActionURL:   tc.actionURL,
								ActionLabel: "危险按钮",
							},
							ExpiresAt: time.Now().Add(10 * time.Minute),
						},
					},
				},
			}
			v := newView(a, &Host{
				OpenURL: func(string, string, bool) error {
					called = true
					return nil
				},
			})
			cp := a.EnsurePanes().Primary
			cp.SessionID = "s-unsafe"

			tt := ui.NewTester(func() {
				theme.With(p, func() {
					v.buildApprovalBannerFor(cp)
				})
			}, 760, 480)
			tt.Frame()

			joined := strings.Join(tt.Texts(), "\n")
			if strings.Contains(joined, "危险按钮") || strings.Contains(joined, "打开链接") || strings.Contains(joined, "accounts.google.com") {
				t.Fatalf("非法 ActionURL %q 绝不应渲染按钮或域名，画面=%q", tc.actionURL, tt.Texts())
			}
			if err := tt.Click("危险按钮"); err == nil {
				t.Fatalf("非法 ActionURL %q 不应存在可点击按钮", tc.actionURL)
			}
			if called {
				t.Fatalf("非法 ActionURL %q 不应触发 Host.OpenURL", tc.actionURL)
			}
			assertCleanReactive(t, tt)
		})
	}
}

func TestPlanApprovalCardAndPermissionMenuReactiveLifecycle(t *testing.T) {
	var resolvedPlan statewf.PlanReply
	var resolvedPlanID string
	a := &state.App{
		CurrentID: "s-plan-1",
		Models: []state.ComposerModel{
			{Id: "openai/gpt-5", ModelID: "gpt-5", Name: "GPT-5", Provider: "OpenAI"},
		},
	}
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s-plan-1"
	pa := &state.PendingApproval{
		Kind: statewf.RequestKindPlan,
		Req:  agent.ApprovalRequest{ID: "plan-req-1", SessionID: "s-plan-1", Title: "实施方案"},
		PlanPayload: &statewf.PlanPayload{
			Title: "升级 MyGo 1.0",
			Plan:  "# 升级 MyGo 1.0\n\n- 迁移 Retained 视图\n",
		},
		ExpiresAt: time.Now().Add(15 * time.Minute),
	}
	h := &Host{
		ResolvePlanApproval: func(id string, reply statewf.PlanReply) {
			resolvedPlanID, resolvedPlan = id, reply
		},
	}
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
				BuildPlanApprovalCardFor(a, h, cp, pa, 0)
				BuildPermissionTriggerFor(a, h, false, cp)
				BuildPermissionMenu(a, h)
				BuildFullAccessConfirmDialog(a, h)
			})
		})
	}, 800, 620)
	tt.Frame()

	// 点击修订进入修订态、取消修订、点击接受批准计划。
	if err := tt.Click("修改…"); err != nil {
		t.Fatalf("点击计划卡修订按钮失败: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("点击取消修订失败: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("接受"); err != nil {
		t.Fatalf("点击批准计划失败: %v (texts=%q)", err, tt.Texts())
	}
	if resolvedPlanID != "plan-req-1" || !resolvedPlan.Accept {
		t.Fatalf("批准计划回调不匹配: id=%q reply=%+v", resolvedPlanID, resolvedPlan)
	}

	// 打开权限菜单并尝试切换完全访问，验证弹出确认框。
	ps := a.PaneScopeFor(cp)
	ps.PermOpen = true
	a.MainWindow().SetAnchorPane(cp)
	ps.SyncPermSignals()
	tt.Advance(120 * time.Millisecond)
	RequestPermissionModeChange(a, h, agent.PermissionFull)
	tt.Advance(120 * time.Millisecond)
	if !a.MainWindow().Confirms.FullAccess {
		t.Fatal("切换到完全访问模式应打开确认弹窗")
	}
	assertCleanReactive(t, tt)
}
