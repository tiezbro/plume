// page_test.go 覆盖 BuildPage（V15）核心交互与防回归断言：
// 摘要/失败检查自动展开/活动评论/代码 Tab、按 PR 隔离草稿、冻结快照提交防切 PR 串发、
// 失败保留草稿、提交飞行期禁用输入并保留并发新草稿、Agent 交接、外链 Scheme 安全拦截及明暗窄屏渲染一致性。
package pullrequests

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestPageReviewIsolationConfirmFailurePreservesDraftAndAgentHandoff(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts, rpc.items, rpc.details = prPageTestSampleItems(now)

	var appliedResults []pluginapi.DiffWorkspaceActionResponse
	deps := Deps{
		ApplyResult: func(resp pluginapi.DiffWorkspaceActionResponse) error {
			appliedResults = append(appliedResults, resp)
			return nil
		},
	}

	msg := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	winID := "win-page-review-handoff"
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(248), s.NoShrink(true), s.Height(s.Fill), s.Background(pal.WindowBg)).Children(func() {
				BuildSidebar(rpc.view(winID, "pull-requests-sidebar", "pr-side", map[string]any{"reducedMotion": true}, nil))
			})
			ui.Box().Style(s.Grow(1), s.Height(s.Fill), s.Background(pal.Shell)).Children(func() {
				BuildPage(rpc.view(winID, "pull-requests", "pr-page", map[string]any{"reducedMotion": true}, nil), deps)
			})
		})
	}, 1080, 720)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 4)

	// 1. 验证三分组、摘要描述与失败检查自动展开。
	for _, want := range []string{"等你审查", "由我创建", "Fix deadlock", "Fix lock ordering.", "unit-test"} {
		if !tt.HasText(want) {
			t.Fatalf("宽屏 PR 摘要缺少 %q，texts=%q", want, tt.Texts())
		}
	}

	// 展开活动区查看评论，再切代码 Tab 查看变更文件，再切回摘要。
	if err := tt.Click(msg.PrSectionActivity()); err != nil {
		t.Fatalf("点击活动折叠区失败: %v", err)
	}
	prPageTestStepFrames(tt, 6)
	if !tt.HasText("Looks close!") {
		t.Fatalf("展开活动区后应显示评论，texts=%q", tt.Texts())
	}
	if err := tt.Click(msg.PrTabCode()); err != nil {
		t.Fatalf("切换代码 Tab 失败: %v", err)
	}
	prPageTestStepFrames(tt, 3)
	if !tt.HasText("lock.go") {
		t.Fatalf("代码 Tab 应显示变更文件 lock.go，texts=%q", tt.Texts())
	}
	if err := tt.Click(msg.PrSectionSummary()); err != nil {
		t.Fatalf("切回摘要 Tab 失败: %v", err)
	}
	prPageTestStepFrames(tt, 3)

	// 2. 空「请求修改」必须内联拦截且不弹确认框。
	ws := prWorkspaces[winID]
	pr10 := rpc.items[0]
	pr11 := rpc.items[1]
	ws.requestReviewConfirm(pr10, prReviewRequestChanges)
	prPageTestStepFrames(tt, 2)
	if ws.hasOverlay() || !strings.Contains(ws.reviewDraft(pr10.ID).errText, "理由") {
		t.Fatalf("空请求修改应内联报错不弹确认框: overlay=%v err=%q", ws.hasOverlay(), ws.reviewDraft(pr10.ID).errText)
	}

	// 3. 按 PR 隔离草稿；打开 PR #10 确认框后切 PR #11，确认提交仍精确锁定 PR #10，失败完整保留草稿。
	ws.setDraftBodyFor(pr10.ID, "请补充边界单测")
	ws.setDraftBodyFor(pr11.ID, "PR11 独立草稿")
	if ws.draftBodyFor(pr10.ID) != "请补充边界单测" || ws.draftBodyFor(pr11.ID) != "PR11 独立草稿" {
		t.Fatal("不同 PR 的评审草稿必须严格隔离")
	}

	ws.requestReviewConfirm(pr10, prReviewRequestChanges)
	ws.selectPR(pr11.ID, true, rpc.call, func() bool { return false })
	prPageTestStepFrames(tt, 3)
	if !ws.hasOverlay() {
		t.Fatal("确认弹窗打开时 hasOverlay 应为 true")
	}
	if !tt.HasText("公司 GitHub") || !tt.HasText("#10") || !tt.HasText("请补充边界单测") {
		t.Fatalf("确认弹窗应展示冻结的 PR #10 信息，texts=%q", tt.Texts())
	}

	rpc.actionErr = errors.New("HTTP 500 upstream error")
	if err := tt.Click(msg.PrConfirmSubmit()); err != nil {
		t.Fatalf("点击确认提交按钮失败: %v", err)
	}
	prPageTestStepFrames(tt, 3)

	foundReviewSubmit := false
	for _, act := range rpc.actionCalls {
		if act.ActionID == string(prReviewRequestChanges) {
			foundReviewSubmit = true
			if act.ItemID != pr10.ID || act.Body != "请补充边界单测" {
				t.Fatalf("确认提交必须精确发往冻结目标 PR #10，实际=%+v", act)
			}
		}
	}
	if !foundReviewSubmit {
		t.Fatalf("未观测到 request_changes RPC 调用，got=%+v", rpc.actionCalls)
	}
	if ws.draftBodyFor(pr10.ID) != "请补充边界单测" {
		t.Fatalf("提交失败必须保留原草稿，got=%q", ws.draftBodyFor(pr10.ID))
	}
	if ws.hasOverlay() {
		t.Fatal("确认提交后弹窗应关闭")
	}

	// 4. 点击「让 Agent 审查」与「询问 Agent」走 diff_workspace.action 并经 deps.ApplyResult 回传草稿。
	beforeResults := len(appliedResults)
	if err := tt.Click(msg.PrReviewWithAgent()); err != nil {
		t.Fatalf("点击「让 Agent 审查」按钮失败: %v", err)
	}
	prPageTestStepFrames(tt, 2)
	if len(appliedResults) <= beforeResults || !strings.Contains(appliedResults[len(appliedResults)-1].DraftText, "read_pull_request") {
		t.Fatalf("Agent 审查交接应通过 deps.ApplyResult 回填提示草稿，got=%+v", appliedResults)
	}
	if ws.draftBodyFor(pr10.ID) != "请补充边界单测" {
		t.Fatalf("Agent 交接不得清空 PR 评审草稿，got=%q", ws.draftBodyFor(pr10.ID))
	}
	prPageTestAssertCleanSignals(t, tt)
}

func TestPageReviewSubmittingDisablesInputAndPreservesConcurrentEdit(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts, rpc.items, rpc.details = prPageTestSampleItems(now)
	rpc.reviewDelay = true

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	winID := "win-page-submitting"
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPage(rpc.view(winID, "pull-requests", "pr-page", map[string]any{"reducedMotion": true}, nil), Deps{})
	}, 760, 680)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 4)

	ws := prWorkspaces[winID]
	pr10 := rpc.items[0]

	// 场景 A：提交飞行期禁用输入框，期间草稿被新改写，成功回调必须保留新内容！
	ws.setDraftBodyFor(pr10.ID, "初始提交正文")
	ws.requestReviewConfirm(pr10, prReviewComment)
	sub := *ws.pendingConfirm
	ws.executeReviewSubmission(sub, now, rpc.call, func() bool { return false })
	prPageTestStepFrames(tt, 2)

	foundDisabled := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && info.Disabled {
			foundDisabled = true
			break
		}
	}
	if !foundDisabled {
		t.Fatalf("提交飞行期应禁用评审文本域，access=%+v", tt.AccessAll())
	}

	ws.setDraftBodyFor(pr10.ID, "提交飞行期间新敲的补充意见")
	okRaw, _ := json.Marshal(pluginapi.DiffWorkspaceActionResponse{OK: true, RefreshDetail: true})
	rpc.pendingDone(okRaw, nil)
	prPageTestStepFrames(tt, 2)

	if got := ws.draftBodyFor(pr10.ID); got != "提交飞行期间新敲的补充意见" {
		t.Fatalf("提交飞行期改写的新草稿不得被成功回调清空，got=%q", got)
	}

	// 场景 B：提交期间草稿未改写，成功回调应正常清空草稿。
	ws.setDraftBodyFor(pr10.ID, "保持原样提交")
	ws.requestReviewConfirm(pr10, prReviewComment)
	sub2 := *ws.pendingConfirm
	ws.executeReviewSubmission(sub2, now, rpc.call, func() bool { return false })
	rpc.pendingDone(okRaw, nil)
	prPageTestStepFrames(tt, 2)

	if got := ws.draftBodyFor(pr10.ID); got != "" {
		t.Fatalf("未改写草稿时提交成功应清空，got=%q", got)
	}
	prPageTestAssertCleanSignals(t, tt)
}

func TestPageOpenURLSchemeSecurity(t *testing.T) {
	var opened []string
	var errMsgs []string
	ws := acquirePRWorkspace("win-url-sec-test", "")
	t.Cleanup(func() { releasePRWorkspace(ws) })
	ws.applyResult = func(resp pluginapi.DiffWorkspaceActionResponse) error {
		if resp.OpenURL != "" {
			opened = append(opened, resp.OpenURL)
		}
		if !resp.OK && resp.Message != "" {
			errMsgs = append(errMsgs, resp.Message)
		}
		return nil
	}

	blocked := []string{
		"file:///etc/passwd",
		"smb://attacker/share/payload.exe",
		`\\attacker\share\evil.bat`,
		"//attacker/share/evil",
		"javascript:alert(1)",
		"https:no-host",
		"http://",
		"https://example.com/\r\nbad",
	}
	for _, raw := range blocked {
		beforeErr := len(errMsgs)
		ws.openURL(raw)
		if len(opened) != 0 {
			t.Fatalf("危险外链 %q 必须被拦截，但被打开了: %v", raw, opened)
		}
		if len(errMsgs) <= beforeErr {
			t.Fatalf("拦截危险外链 %q 应回传错误提示", raw)
		}
	}

	ws.openURL("https://github.com/acme/core/pull/10")
	ws.openURL("http://gitlab.internal/acme/core/-/merge_requests/3")
	if len(opened) != 2 || opened[0] != "https://github.com/acme/core/pull/10" ||
		opened[1] != "http://gitlab.internal/acme/core/-/merge_requests/3" {
		t.Fatalf("合法 http/https 外链应放行，实际=%v", opened)
	}
}

func TestPageVisualRenderParityAndSignedOutEmptyStates(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts = []prWSAccountView{
		{ID: "acct-gl", Platform: "gitlab", Label: "公司 GitLab", Username: "reviewer", Enabled: true, HasToken: true},
	}
	pr1 := pluginapi.DiffWorkspaceItem{
		ID: "acct-gl::lock/lokra#3993", Title: "feat(commerce): 提供修改商城会员积分接口",
		Repo: "lock/lokra", Number: 3993, State: "open", Author: "alice",
		BranchHead: "feat/points", BranchBase: "dev",
		UpdatedAtUnix: now.Add(-25 * time.Minute).Unix(),
		Added:         2114, Removed: 69, ChangedFiles: 2,
		URL: "https://gitlab.example.com/lock/lokra/-/merge_requests/3993",
		Meta: map[string]string{
			"accountId":     "acct-gl",
			"accountLabel":  "公司 GitLab",
			"platform":      "gitlab",
			"groups":        "waiting_review",
			"checks":        "failure",
			"labels":        "commerce,api",
			"reviewers":     "alice:APPROVED,reviewer:REQUESTED",
			"createdAtUnix": "1765700000",
			"commits":       `[{"sha":"b3201ea","headline":"feat(commerce): init","author":"alice","createdAtUnix":1765701000}]`,
		},
	}
	rpc.items = []pluginapi.DiffWorkspaceItem{pr1}
	rpc.details = map[string]pluginapi.DiffWorkspaceDetailResponse{
		pr1.ID: {
			Item: pr1,
			Body: "- [任务链接](https://flows.example.com/tasks/97659)\n- 补充了 `commerce_init` 建表 SQL",
			Checks: []pluginapi.DiffWorkspaceCheck{
				{Name: "Pipeline · failed", Status: "failed", Conclusion: "failure", URL: "https://gitlab.example.com/p/1"},
				{Name: "lint-sql", Status: "success", Conclusion: "success", URL: "https://gitlab.example.com/p/2"},
			},
			Comments: []pluginapi.DiffWorkspaceComment{
				{ID: "1", Author: "alice", Body: "请确认 `secret_cipher` 字段长度。", CreatedAtUnix: now.Add(-15 * time.Minute).Unix()},
			},
			Files: []pluginapi.DiffWorkspaceFile{
				{Path: "sql/commerce_init.sql", Status: "modified", Added: 5, Removed: 0, Version: "v1"},
				{Path: "internal/points/service.go", Status: "added", Added: 42, Removed: 0, Version: "v1"},
			},
			TotalFiles: 2,
		},
	}

	msg := locales.In("zh-Hans")
	palLight := theme.Compute(false, theme.AccentBlue, 0.5)
	palLight.Reduced = true
	palDark := theme.Compute(true, theme.AccentBlue, 0.5)
	palDark.Reduced = true
	palSig := ui.NewSignal(palLight)
	showSideSig := ui.NewSignal(true)
	widthSig := ui.NewSignal(float32(952))

	winID := "win-page-visual-parity"
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(showSideSig.Get, func() {
				ui.Column().Style(s.Width(248), s.NoShrink(true), s.Height(s.Fill)).Children(func() {
					BuildSidebar(rpc.view(winID, "pull-requests-sidebar", "pr-side", map[string]any{"reducedMotion": true}, nil))
				})
			})
			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				BuildPage(rpc.view(winID, "pull-requests", "pr-page", map[string]any{"reducedMotion": true}, widthSig), Deps{})
			})
		})
	}, 1200, 780)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 6)

	// 1. 浅色宽屏摘要：Markdown 链接已渲染（无裸 URL 语法）、失败检查自动展开、检查汇总正确。
	if tt.HasText("](https://flows.example.com/tasks/97659)") {
		t.Fatalf("PR 描述 Markdown 不得裸露原始链接语法，texts=%q", tt.Texts())
	}
	if !tt.HasText("1 项失败 · 共 2 项") || !tt.HasText("Pipeline · failed") {
		t.Fatalf("摘要页缺少检查汇总或自动展开的失败检查项，texts=%q", tt.Texts())
	}

	// 2. 深色热切与展开活动区验证提交哈希与评论正文。
	palSig.Set(palDark)
	prPageTestStepFrames(tt, 3)
	if err := tt.Click(msg.PrSectionActivity()); err != nil {
		t.Fatalf("点击活动区失败: %v", err)
	}
	prPageTestStepFrames(tt, 6)
	if !tt.HasText("b3201ea") || !tt.HasText("secret_cipher") {
		t.Fatalf("活动区应展示提交哈希与单条默认展开的评论正文，texts=%q", tt.Texts())
	}

	// 3. 代码 Tab 文件列表。
	if err := tt.Click(msg.PrTabCode()); err != nil {
		t.Fatalf("切代码 Tab 失败: %v", err)
	}
	prPageTestStepFrames(tt, 4)
	if !tt.HasText("commerce_init.sql") || !tt.HasText("service.go") {
		t.Fatalf("代码 Tab 应渲染文件变更列表，texts=%q", tt.Texts())
	}

	// 4. 窄屏 520px 纯主舞台模式（无常驻侧栏、零重复搜索框）。
	prWorkspaces[winID].detailTab = "summary"
	prWorkspaces[winID].bump()
	showSideSig.Set(false)
	widthSig.Set(520)
	tt.Resize(520, 760)
	prPageTestStepFrames(tt, 4)
	if !tt.HasText("feat(commerce): 提供修改商城会员积分接口") || tt.HasText(msg.PrSearchPlaceholder()) {
		t.Fatalf("窄屏主舞台应全宽展示详情且绝不自绘二级列表栏，texts=%q", tt.Texts())
	}
	prPageTestAssertCleanSignals(t, tt)

	// 5. 未连接账号空态：显示引导并支持点击触发 pr.open_settings。
	emptyRPC := newPRPageTestRPC()
	winSignedOut := "win-page-signed-out"
	emptyTT := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPage(emptyRPC.view(winSignedOut, "pull-requests", "pr-page", map[string]any{"reducedMotion": true}, nil), Deps{})
	}, 720, 560)
	t.Cleanup(emptyTT.Close)
	emptyTT.SetLocale("zh-Hans")
	prPageTestStepFrames(emptyTT, 4)

	if !emptyTT.HasText(msg.PrEmptyNoAccountsTitle()) {
		t.Fatalf("无账号态应展示未连接托管账号引导，texts=%q", emptyTT.Texts())
	}
	if err := emptyTT.Click(msg.PrEmptyAddAccount()); err != nil {
		t.Fatalf("点击添加账号按钮失败: %v", err)
	}
	if emptyRPC.openSettingsCt != 1 {
		t.Fatalf("期望触发 1 次 pr.open_settings，got=%d", emptyRPC.openSettingsCt)
	}
	if len(emptyRPC.openSettingsToks) != 1 || emptyRPC.openSettingsToks[0] != "tok-openPanel" {
		t.Fatalf("pr.open_settings 必须携带 v.Gesture(openPanel, settings) 令牌，got=%v", emptyRPC.openSettingsToks)
	}
	if len(emptyRPC.gestureCalls) != 1 || emptyRPC.gestureCalls[0] != "openPanel:settings" {
		t.Fatalf("pr.open_settings 手势必须精确绑定 openPanel:settings，got=%v", emptyRPC.gestureCalls)
	}
	// 打开设置报错不得静默吞掉，应就地可见提示。
	emptyRPC.openSettingsErr = errors.New("settings action blocked")
	if err := emptyTT.Click(msg.PrEmptyAddAccount()); err != nil {
		t.Fatalf("再次点击添加账号按钮失败: %v", err)
	}
	prPageTestStepFrames(emptyTT, 2)
	if !emptyTT.HasText("settings action blocked") {
		t.Fatalf("pr.open_settings 失败应展示内联报错而非静默吞错，texts=%q", emptyTT.Texts())
	}
	prPageTestAssertCleanSignals(t, emptyTT)
}

func TestPageDetailMetaAccountsChangedAndMountOwnership(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts = []prWSAccountView{
		{ID: "gh-1", Platform: "github", Label: "Work GH", Username: "me", Enabled: true, HasToken: true},
	}
	prID := "gh-1::acme/core#42"
	rpc.items = []pluginapi.DiffWorkspaceItem{
		{
			ID:            prID,
			Title:         "Support private detail meta",
			Repo:          "acme/core",
			Number:        42,
			State:         "OPEN",
			Author:        "alice",
			BranchHead:    "feat/meta",
			BranchBase:    "main",
			UpdatedAtUnix: now.Add(-10 * time.Minute).Unix(),
			Meta: map[string]string{
				"platform":    "github",
				"accountId":   "gh-1",
				"groups":      "waiting_review",
				"reviewState": "APPROVED",
			},
		},
	}
	rpc.details[prID] = pluginapi.DiffWorkspaceDetailResponse{
		Item: rpc.items[0],
		Body: "Detail body",
		Comments: []pluginapi.DiffWorkspaceComment{
			{ID: "cm-1", Author: "bob", Body: "LGTM", CreatedAtUnix: now.Add(-5 * time.Minute).Unix()},
		},
	}
	rpc.detailMetas["gh-1::acme/core"] = prWSDetailMetaResp{
		AccountLabel:  "Work GH",
		Labels:        []string{"backend", "urgent"},
		Reviewers:     []prWSReviewerMeta{{Login: "bob", State: "APPROVED"}},
		Mergeable:     "CONFLICTING",
		CreatedAtUnix: now.Add(-2 * time.Hour).Unix(),
		HeadSHA:       "abcdef1234567890",
		CommentCount:  3,
		Commits: []prWSDetailMetaCommit{
			{
				SHA:           "9876543210fedcba",
				Message:       "feat: wire detail meta\n\nextended body",
				Author:        "alice",
				CreatedAtUnix: now.Add(-1 * time.Hour).Unix(),
			},
		},
		CommentReviewStates: map[string]string{"cm-1": "APPROVED"},
	}

	msg := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	winID := "win-page-meta-and-mount"
	showFirst := ui.NewSignal(true)
	showSecond := ui.NewSignal(false)
	var appliedFromSecond int
	deps1 := Deps{ApplyResult: func(pluginapi.DiffWorkspaceActionResponse) error { return nil }}
	deps2 := Deps{ApplyResult: func(pluginapi.DiffWorkspaceActionResponse) error {
		appliedFromSecond++
		return nil
	}}

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(248), s.NoShrink(true), s.Height(s.Fill)).Children(func() {
				BuildSidebar(rpc.view(
					winID, "pull-requests-sidebar", "pr-side",
					map[string]any{"reducedMotion": true, "query": ""},
					nil,
				))
			})
			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				ui.Show(showFirst.Get, func() {
					ui.Box().Key("host-slot-1").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						BuildPage(rpc.view(winID, "pull-requests", "pr-page-1", map[string]any{"reducedMotion": true}, nil), deps1)
					})
				})
				ui.Show(showSecond.Get, func() {
					ui.Box().Key("host-slot-2").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						BuildPage(rpc.view(winID, "pull-requests", "pr-page-2", map[string]any{"reducedMotion": true}, nil), deps2)
					})
				})
			})
		})
	}, 1100, 760)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 6)

	// 1. MF-04：校验 pr.detail_meta 请求参数与摘要/活动区渲染。
	if len(rpc.detailMetaReqs) == 0 {
		t.Fatal("期望自动请求 pr.detail_meta")
	}
	req := rpc.detailMetaReqs[0]
	if req.AccountID != "gh-1" || req.Owner != "acme" || req.Repo != "core" || req.Number != 42 {
		t.Fatalf("pr.detail_meta 请求参数不匹配: %+v", req)
	}
	if !tt.HasText("backend") || !tt.HasText("urgent") || !tt.HasText("bob") || !tt.HasText(msg.PrStateConflicted()) {
		t.Fatalf("摘要页应渲染 pr.detail_meta 的标签/审查者/冲突态，texts=%q", tt.Texts())
	}
	if err := tt.Click(msg.PrSectionActivity()); err != nil {
		t.Fatalf("展开活动区失败: %v", err)
	}
	prPageTestStepFrames(tt, 5)
	if !tt.HasText("9876543") || !tt.HasText("feat: wire detail meta") ||
		!tt.HasText(msg.PrActivityOpened("alice")) || !tt.HasText(msg.PrVerdictApproved()) {
		t.Fatalf("活动区应展示开启首事件、短 SHA 提交与评论审阅结论，texts=%q", tt.Texts())
	}

	// 2. MF-07：收到 pr.accounts.changed 时即使刚拉过列表（<45s）也必须强制刷新。
	prevAccounts := rpc.accountsCalls
	prevRefresh := rpc.listRefreshCalls
	rpc.emit(prEventAccountsChanged, map[string]any{"reason": "saved"})
	prPageTestStepFrames(tt, 3)
	if rpc.accountsCalls <= prevAccounts || rpc.listRefreshCalls <= prevRefresh {
		t.Fatalf("收到 pr.accounts.changed 必须绕过 45s 窗口立即刷新，acct=%d->%d refresh=%d->%d",
			prevAccounts, rpc.accountsCalls, prevRefresh, rpc.listRefreshCalls)
	}

	// 3. MF-06：同窗重挂第二个 BuildPage 后卸载旧页，旧清理不得清空新页的 pageCall/applyResult。
	showSecond.Set(true)
	prPageTestStepFrames(tt, 2)
	showFirst.Set(false)
	prPageTestStepFrames(tt, 2)
	ws := prWorkspaces[winID]
	if ws == nil || ws.pageCall == nil || ws.applyResult == nil {
		t.Fatal("旧 BuildPage 卸载时不得清空已被新挂载接管的 pageCall/applyResult")
	}
	ws.applyActionResponse(pluginapi.DiffWorkspaceActionResponse{OK: true})
	if appliedFromSecond != 1 {
		t.Fatalf("期望保留新挂载页的 ApplyResult 回调，got=%d", appliedFromSecond)
	}
	prPageTestAssertCleanSignals(t, tt)
}

func TestPageStaleShownWindowFocusPeriodicMultiPageErrorsDrawerAndHandoff(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts, rpc.items, rpc.details = prPageTestSampleItems(now)
	// 追加第 3 条 PR 并将分页大小设为 2，验证跨页连续拉齐（仅首页带 Refresh=true）。
	pr12 := pluginapi.DiffWorkspaceItem{
		ID: "acct-1::acme/api#12", Title: "Page2 Item", Repo: "acme/api", Number: 12, State: "open",
		Author: "carol", BranchHead: "feat/p2", BranchBase: "main",
		UpdatedAtUnix: now.Add(-2 * time.Minute).Unix(), URL: "https://github.com/acme/api/pull/12",
		Meta: map[string]string{"accountId": "acct-1", "accountLabel": "公司 GitHub", "platform": "github", "groups": "waiting_review"},
	}
	rpc.items = append(rpc.items, pr12)
	rpc.listPageSize = 2
	rpc.accountErrors = map[string]string{"acct-1": "rate limit exceeded"}
	rpc.handoffCtx = &prWSHandoffContextResp{
		ItemID:        rpc.items[0].ID,
		AccountID:     "acct-1",
		Platform:      "github",
		BaseURL:       "https://github.com",
		RepoFullName:  "acme/core",
		Number:        10,
		Title:         "Fix deadlock",
		WorkspaceSlug: "github-acme-core-pr-10-abcd1234",
		Markdown:      "# Pull Request #10: Fix deadlock\n",
	}

	msg := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)
	shownSig := ui.NewSignal(true)
	focusedSig := ui.NewSignal(true)
	mountedSig := ui.NewSignal(true)

	var drawerClosed int
	var handoffs []HandoffRequest
	winID := "win-page-refresh-multipage"

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Show(mountedSig.Get, func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(248), s.NoShrink(true), s.Height(s.Fill)).Children(func() {
					vSide := rpc.view(winID, "pull-requests-sidebar", "pr-side", map[string]any{"reducedMotion": true, "drawer": true}, nil)
					vSide.Shown = shownSig
					BuildSidebarWithDeps(vSide, SidebarDeps{
						CloseDrawer: func() { drawerClosed++ },
					})
				})
				ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
					vPage := rpc.view(winID, "pull-requests", "pr-page", map[string]any{"reducedMotion": true}, nil)
					vPage.Shown = shownSig
					BuildPage(vPage, Deps{
						WindowFocused: focusedSig.Get,
						HandoffToAgent: func(req HandoffRequest) {
							handoffs = append(handoffs, req)
						},
					})
				})
			})
		})
	}, 1100, 740)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 4)

	// 1. 多页连续拉齐（3 条分 2 页）且后续页不再带 Refresh=true，并透传 AccountErrors 展示单账号错误。
	if !tt.HasText("Page2 Item") {
		t.Fatalf("跨页连续拉取后应展示第 2 页 PR，texts=%q", tt.Texts())
	}
	if len(rpc.listReqs) < 2 || rpc.listReqs[1].Refresh {
		t.Fatalf("多页续拉后续页不得重复携带 Refresh=true，reqs=%+v", rpc.listReqs)
	}
	if !tt.HasText("rate limit exceeded") {
		t.Fatalf("侧栏应展示透传的 AccountErrors 单账号错误横幅，texts=%q", tt.Texts())
	}

	// 2. 抽屉态点选 PR 须回调 CloseDrawer 收起宿主抽屉。
	if err := tt.Click("Page2 Item"); err != nil {
		t.Fatalf("点击第 2 页 PR 失败: %v", err)
	}
	prPageTestStepFrames(tt, 2)
	if drawerClosed != 1 {
		t.Fatalf("抽屉态点选 PR 应调用 CloseDrawer 1 次，got=%d", drawerClosed)
	}

	// 3. v.Shown false->true 且超过 45s 时应触发 Refresh=true；主窗失焦回焦超 45s 同样触发 Refresh=true。
	rpc.accountErrors = nil
	ws := prWorkspaces[winID]
	ws.lastFetchedAt = time.Now().Add(-prStaleRefreshWindow - time.Second)
	beforeRefresh := rpc.listRefreshCalls
	shownSig.Set(false)
	prPageTestStepFrames(tt, 1)
	shownSig.Set(true)
	prPageTestStepFrames(tt, 3)
	if rpc.listRefreshCalls <= beforeRefresh {
		t.Fatalf("v.Shown 切回且已过期应触发 Refresh=true，before=%d after=%d", beforeRefresh, rpc.listRefreshCalls)
	}

	ws.lastFetchedAt = time.Now().Add(-prStaleRefreshWindow - time.Second)
	beforeFocus := rpc.listRefreshCalls
	focusedSig.Set(false)
	prPageTestStepFrames(tt, 1)
	focusedSig.Set(true)
	prPageTestStepFrames(tt, 3)
	if rpc.listRefreshCalls <= beforeFocus {
		t.Fatalf("WindowFocused 回焦且已过期应触发 Refresh=true，before=%d after=%d", beforeFocus, rpc.listRefreshCalls)
	}
	ws.lastFetchedAt = time.Now().Add(-prStaleRefreshWindow - time.Second)
	beforeHostFocus := rpc.listRefreshCalls
	rpc.emit("host.window_focused", nil)
	prPageTestStepFrames(tt, 2)
	if rpc.listRefreshCalls <= beforeHostFocus {
		t.Fatalf("host.window_focused 宿主事件回焦且已过期应触发 Refresh=true，before=%d after=%d", beforeHostFocus, rpc.listRefreshCalls)
	}

	// 4. 45s 周期定时器自动刷新与断网失败自动重试，卸载后定时器彻底停止。
	rpc.listErr = errors.New("network offline")
	ws.lastFetchedAt = time.Now().Add(-prStaleRefreshWindow - time.Second)
	tt.Advance(prStaleRefreshWindow + time.Second)
	tt.Frame()
	if !ws.lastNetworkErr {
		t.Fatal("网络拉取失败应标记 lastNetworkErr=true 以便自动重试")
	}
	rpc.listErr = nil
	beforeRetry := rpc.listRefreshCalls
	tt.Advance(prStaleRefreshWindow + time.Second)
	tt.Frame()
	if rpc.listRefreshCalls <= beforeRetry || ws.lastNetworkErr {
		t.Fatalf("45s 周期应自动重试并恢复网络错误状态，before=%d after=%d err=%v", beforeRetry, rpc.listRefreshCalls, ws.lastNetworkErr)
	}

	// 5. 「让 Agent 审查」走 pr.handoff_context 并通过 Deps.HandoffToAgent 传递完整仓库与 PR.md 载荷。
	ws.selectPR(rpc.items[0].ID, false, rpc.call, func() bool { return false })
	prPageTestStepFrames(tt, 2)
	if err := tt.Click(msg.PrReviewWithAgent()); err != nil {
		t.Fatalf("点击「让 Agent 审查」失败: %v", err)
	}
	prPageTestStepFrames(tt, 2)
	if len(handoffs) != 1 || handoffs[0].BaseURL != "https://github.com" || handoffs[0].RepoFullName != "acme/core" ||
		handoffs[0].WorkspaceSlug != "github-acme-core-pr-10-abcd1234" || !strings.Contains(handoffs[0].Markdown, "Pull Request #10") {
		t.Fatalf("unexpected HandoffToAgent payload: %+v", handoffs)
	}

	// 卸载页面与侧栏后，推进多个 45s 周期不得再触发任何刷新。
	mountedSig.Set(false)
	prPageTestStepFrames(tt, 2)
	callsAfterUnmount := rpc.listCalls
	tt.Advance(2 * prStaleRefreshWindow)
	tt.Frame()
	if rpc.listCalls != callsAfterUnmount {
		t.Fatalf("卸载后 45s 周期定时器应取消，before=%d after=%d", callsAfterUnmount, rpc.listCalls)
	}
	prPageTestAssertCleanSignals(t, tt)
}
