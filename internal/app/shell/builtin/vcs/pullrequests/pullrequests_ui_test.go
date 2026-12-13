package pullrequests

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
	"plume/internal/ui/tokens/theme"
)

type mockClient struct {
	mu        sync.Mutex
	verifyErr error
	reviewErr error
	identity  forge.Identity
	prs       []forge.PRSummary
	details   map[int]forge.PRDetail
	submitted []forge.ReviewRequest
}

func (m *mockClient) Platform() forge.Platform { return forge.PlatformGitHub }
func (m *mockClient) Verify(context.Context) (forge.Identity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.verifyErr != nil {
		return forge.Identity{}, m.verifyErr
	}
	return m.identity, nil
}
func (m *mockClient) ListPRs(context.Context, string) ([]forge.PRSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]forge.PRSummary(nil), m.prs...), nil
}
func (m *mockClient) GetDetail(_ context.Context, _ string, num int, _, _ bool) (forge.PRDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d, ok := m.details[num]; ok {
		return d, nil
	}
	return forge.PRDetail{}, errors.New("not found")
}
func (m *mockClient) SubmitReview(_ context.Context, req forge.ReviewRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.submitted = append(m.submitted, req)
	return m.reviewErr
}

func assertCleanPRSignals(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在静态无依赖 Effect StaticEffects=%v", se)
	}
}

func TestPRPageReviewIsolationConfirmFailurePreservesDraftAndAgentHandoff(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{DataDir: dir}
	a.Composer.Input = "原有用户草稿"

	mc := &mockClient{
		identity: forge.Identity{Username: "reviewer", DisplayName: "Reviewer"},
	}
	p := New(a, nil)
	p.SetTestOverrides(func(forge.ClientOptions) (forge.Client, error) { return mc, nil }, nil, time.Now)
	if err := p.Activate(nil); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	defer func() { _ = p.Deactivate(context.Background()) }()

	// 1. 验证注册 read_pull_request 且启用态放行
	if len(p.AgentTools()) != 1 || p.AgentTools()[0].Definition().Name != domain.ToolReadPullRequest {
		t.Fatalf("expected read_pull_request tool, got %+v", p.AgentTools())
	}
	if !p.AllowToolForSession("s1", domain.ToolReadPullRequest) {
		t.Fatal("expected read_pull_request allowed while enabled")
	}

	acct, err := p.Service().VerifyAndSaveAccount(context.Background(), domain.AccountDraft{
		Platform: forge.PlatformGitHub, BaseURL: "https://github.com", Token: "pat_123456", Label: "公司 GitHub",
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	pr10 := forge.PRSummary{
		AccountID: acct.ID, AccountLabel: "公司 GitHub", Platform: forge.PlatformGitHub, BaseURL: "https://github.com",
		RepoFullName: "acme/core", Number: 10, Title: "Fix deadlock", Author: "bob",
		HeadBranch: "fix/deadlock", BaseBranch: "main", UpdatedAt: now,
		Groups: []forge.PRGroup{forge.GroupWaitingReview}, Checks: forge.CheckFailure,
	}
	pr11 := forge.PRSummary{
		AccountID: acct.ID, AccountLabel: "公司 GitHub", Platform: forge.PlatformGitHub, BaseURL: "https://github.com",
		RepoFullName: "acme/core", Number: 11, Title: "Add cache", Author: "reviewer",
		HeadBranch: "feat/cache", BaseBranch: "main", UpdatedAt: now.Add(-time.Minute),
		Groups: []forge.PRGroup{forge.GroupAuthored}, Checks: forge.CheckSuccess,
	}
	mc.prs = []forge.PRSummary{pr10, pr11}
	mc.details = map[int]forge.PRDetail{
		10: {
			Summary: pr10, Body: "Fix lock ordering.",
			Checks:   []forge.CheckItem{{Name: "unit-test", Status: "completed", Conclusion: forge.CheckFailure}},
			Comments: []forge.PRComment{{ID: "1", Author: "alice", Body: "Looks close!"}},
			Diff: forge.PRDiff{
				TotalFiles: 1,
				Files:      []forge.DiffFile{{Path: "lock.go", Status: 'M', Added: 2, Removed: 1, Patch: "@@ -1 +1,2 @@\n-old\n+new1\n+new2"}},
			},
		},
		11: {Summary: pr11, Body: "Cache layer."},
	}
	p.Service().RefreshAll(context.Background())

	msg := locales.In("zh-Hans")
	pages := p.RailPages(msg)
	if len(pages) != 1 || pages[0].BadgeCount != 1 {
		t.Fatalf("expected 1 rail page with badge 1, got %+v", pages)
	}

	// 2. 宽窗联合无头渲染（左侧自定义主侧栏 + 右侧主舞台）：验证三分组、摘要（描述+失败检查自动展开）、展开活动与切换代码 Tab 均正确呈现
	pal := theme.Compute(false, s.Hex("#339cff"), 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(248), s.Height(s.Fill), s.Background(pal.WindowBg)).Children(func() {
				p.BuildRailPageSidebar(msg, stateplugins.PageSidebarReq{
					PageID: domain.RailPageID, Width: 248, StickyBg: pal.WindowBg, ReducedMotion: true,
				})
			})
			ui.Box().Style(s.Grow(1), s.Height(s.Fill), s.Background(pal.Shell)).Children(func() {
				p.BuildRailPage(msg, domain.RailPageID, 832, 720)
			})
		})
	}, 1080, 720)
	tester.Frame()

	for _, want := range []string{"等你审查", "由我创建", "Fix deadlock", "Fix lock ordering.", "unit-test"} {
		if !tester.HasText(want) {
			t.Fatalf("wide PR summary page missing %q, texts=%q", want, tester.Texts())
		}
	}
	if err := tester.Click(msg.PrSectionActivity()); err != nil {
		t.Fatalf("click activity disclosure failed: %v", err)
	}
	for range 20 {
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
	}
	if !tester.HasText("Looks close!") {
		t.Fatalf("expanded activity missing comment, texts=%q", tester.Texts())
	}
	if err := tester.Click(msg.PrTabCode()); err != nil {
		t.Fatalf("click code tab failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("lock.go") {
		t.Fatalf("code tab missing diff file, texts=%q", tester.Texts())
	}
	if err := tester.Click(msg.PrSectionSummary()); err != nil {
		t.Fatalf("click summary tab failed: %v", err)
	}
	tester.Frame()

	// 3. 按 PR 隔离草稿 + 请求修改空理由拦截 + 切 PR 防串发 + 失败保留草稿
	p.requestReviewConfirm(msg, pr10, forge.ActionRequestChanges)
	hasConfirmEmpty := p.pendingConfirm != nil
	errEmpty := p.reviewDraft(pr10.Key()).errText
	if hasConfirmEmpty || !strings.Contains(errEmpty, "理由") {
		t.Fatalf("empty request-changes must be rejected inline, confirm=%v err=%q", hasConfirmEmpty, errEmpty)
	}

	p.SetDraftBodyFor(pr10.Key(), "请补充边界单测")
	p.SetDraftBodyFor(pr11.Key(), "PR11 独立草稿")
	if p.DraftBodyFor(pr10.Key()) != "请补充边界单测" || p.DraftBodyFor(pr11.Key()) != "PR11 独立草稿" {
		t.Fatal("drafts must stay isolated per PR")
	}

	// 弹出 PR #10 确认框后，模拟切换到 PR #11，验证确认弹窗和最终提交仍精确绑定 PR #10！
	p.requestReviewConfirm(msg, pr10, forge.ActionRequestChanges)
	p.selectPR(pr11, true)
	tester.Frame()
	if !tester.HasText("公司 GitHub") || !tester.HasText("#10") || !tester.HasText("请补充边界单测") {
		t.Fatalf("confirm dialog must show frozen PR #10 account/repo/number/body, texts=%q", tester.Texts())
	}

	// 模拟提交失败：必须发往 #10 且完整保留 #10 的草稿
	mc.reviewErr = errors.New("HTTP 500 upstream error")
	if err := tester.Click(msg.PrConfirmSubmit()); err != nil {
		t.Fatalf("click confirm failed: %v", err)
	}
	if len(mc.submitted) != 1 || mc.submitted[0].Number != 10 || mc.submitted[0].Body != "请补充边界单测" {
		t.Fatalf("submission must target frozen PR #10 without cross-posting, got %+v", mc.submitted)
	}
	if p.DraftBodyFor(pr10.Key()) != "请补充边界单测" {
		t.Fatalf("failed submission must preserve draft, got %q", p.DraftBodyFor(pr10.Key()))
	}
	assertCleanPRSignals(t, tester)

	// 4. 「让 Agent 审查」保留原有草稿、填入参数、退出 PR 页且不自动发送
	a.OpenPluginRailPage(domain.RailPageID)
	det10 := mc.details[10]
	p.handoffPRToAgent(msg, pr10, &det10, true)
	if a.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("expected leaving PR rail page, got %q", a.MainWindow().ActivePluginRailPage)
	}
	if !strings.Contains(a.Composer.Input, "原有用户草稿") || !strings.Contains(a.Composer.Input, "read_pull_request") || !a.Composer.PendingDraftSet {
		t.Fatalf("expected preserved draft + tool args, got input=%q set=%v", a.Composer.Input, a.Composer.PendingDraftSet)
	}

	// 5. 窄窗抽屉模式点击 PR 选中并自动收起宿主侧栏抽屉
	a.SidebarOpen = true
	drawerTester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(pal.SidebarSurface))
		p.BuildRailPageSidebar(msg, stateplugins.PageSidebarReq{
			PageID: domain.RailPageID, KeyPrefix: "drawer-", Width: 248, StickyBg: pal.SidebarSurface, ReducedMotion: true,
		})
	}, 248, 720)
	drawerTester.Frame()
	if err := drawerTester.Click("Add cache"); err != nil {
		t.Fatalf("drawer click PR row failed: %v", err)
	}
	if p.selectedKey != pr11.Key() || a.SidebarOpen {
		t.Fatalf("clicking PR in narrow drawer must select it and close drawer, selected=%q sidebarOpen=%v", p.selectedKey, a.SidebarOpen)
	}
	assertCleanPRSignals(t, drawerTester)
}

func TestSettingsVerifyBeforeSaveZeroEchoAndEnvironmentSection(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{DataDir: dir}
	mc := &mockClient{
		verifyErr: errors.New("401 unauthorized"),
		identity:  forge.Identity{Username: "me", DisplayName: "Me"},
	}
	p := New(a, nil)
	p.SetTestOverrides(func(forge.ClientOptions) (forge.Client, error) { return mc, nil }, nil, time.Now)
	if err := p.Activate(nil); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Deactivate(context.Background()) }()

	msg := locales.In("zh-Hans")
	pal := theme.Compute(false, s.Hex("#339cff"), 0.5)

	// 1. 设置页添加账号：验证失败不得保存
	p.openAccountEditor(nil)
	p.accountEditor.token = "ghp_secret_never_echo_999"
	p.accountEditor.label = "测试号"

	p.submitAccountEditor(msg, p.accountEditor)
	if len(p.Service().Store().List()) != 0 {
		t.Fatal("settings editor must not save account when verification fails")
	}

	// 2. 验证成功后保存，且页面与再次编辑均零回显明文 PAT
	mc.mu.Lock()
	mc.verifyErr = nil
	mc.mu.Unlock()
	p.submitAccountEditor(msg, p.accountEditor)
	list := p.Service().Store().List()
	if len(list) != 1 {
		t.Fatalf("expected 1 saved account, got %d", len(list))
	}
	setTester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(pal.Shell))
		p.BuildSettingsBody(msg)
		p.BuildSettingsOverlays(msg)
	}, 720, 560)
	setTester.Frame()
	if setTester.HasText("ghp_secret_never_echo_999") {
		t.Fatal("settings UI must never echo plaintext PAT")
	}
	if !setTester.HasText(msg.PrSettingsTokenSaved()) {
		t.Fatalf("settings UI should show encrypted token badge, texts=%q", setTester.Texts())
	}
	assertCleanPRSignals(t, setTester)

	// 3. 环境卡片：创建真实临时 git 仓库设好 origin 和分支，验证命中「由我创建」PR 并点击直达选中
	repoDir := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-b", "feat/env-check")
	runGit("remote", "add", "origin", "https://github.com/acme/demo.git")

	mc.mu.Lock()
	mc.prs = []forge.PRSummary{{
		AccountID: list[0].ID, AccountLabel: "测试号", Platform: forge.PlatformGitHub, BaseURL: "https://github.com",
		RepoFullName: "acme/demo", Number: 77, Title: "Env match PR", Author: "me",
		HeadBranch: "feat/env-check", BaseBranch: "main",
		Groups: []forge.PRGroup{forge.GroupAuthored}, Checks: forge.CheckSuccess,
	}}
	mc.mu.Unlock()
	p.Service().RefreshAll(context.Background())

	secs := p.EnvironmentSections(stateplugins.EnvironmentSectionReq{CWD: repoDir}, msg)
	if len(secs) != 1 || !secs[0].HasContent {
		headInfo, headOK := domain.ReadRepoHeadInfo(context.Background(), repoDir)
		t.Fatalf("expected 1 matching environment PR section, got %+v (headOK=%v, headInfo=%+v, items=%d)",
			secs, headOK, headInfo, len(p.Service().Snapshot().Items))
	}
	envTester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(pal.Shell))
		secs[0].Render()
	}, 360, 80)
	envTester.Frame()
	if !envTester.HasText("#77 Env match PR") || !envTester.HasText(msg.PrEnvCheckSuccess()) {
		t.Fatalf("env section missing PR title or check status, texts=%q", envTester.Texts())
	}
	if err := envTester.Click("#77 Env match PR"); err != nil {
		t.Fatalf("click env PR row failed: %v", err)
	}
	if a.MainWindow().ActivePluginRailPage != domain.RailPageID {
		t.Fatalf("clicking env PR row must jump to PR rail page, got %q", a.MainWindow().ActivePluginRailPage)
	}
	selKey := p.selectedKey
	if selKey != mc.prs[0].Key() {
		t.Fatalf("clicking env PR row must select %q, got %q", mc.prs[0].Key(), selKey)
	}
	assertCleanPRSignals(t, envTester)
}

func TestPROpenURLSchemeSecurity(t *testing.T) {
	var opened []string
	a := &state.App{DataDir: t.TempDir(), CurrentID: "s1"}
	p := New(a, &Host{
		OpenURL: func(rawURL, _ string, _ bool) error {
			opened = append(opened, rawURL)
			return nil
		},
	})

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
		beforeToasts := len(a.PendingToasts)
		p.openURL(raw)
		if len(opened) != 0 {
			t.Fatalf("危险外链 %q 必须被拦截，但被打开了：%v", raw, opened)
		}
		if len(a.PendingToasts) <= beforeToasts {
			t.Fatalf("拦截危险外链 %q 应弹出错误提示 Toast", raw)
		}
	}

	p.openURL("https://github.com/acme/core/pull/10")
	p.openURL("http://gitlab.internal/acme/core/-/merge_requests/3")
	if len(opened) != 2 || opened[0] != "https://github.com/acme/core/pull/10" || opened[1] != "http://gitlab.internal/acme/core/-/merge_requests/3" {
		t.Fatalf("合法 http/https 外链应被放行，实际=%v", opened)
	}
}

func TestPRRefreshVisibilityAtomicZeroRaceAndOverlayContributor(t *testing.T) {
	a := &state.App{DataDir: t.TempDir()}
	p := New(a, nil)
	p.SetTestOverrides(func(forge.ClientOptions) (forge.Client, error) {
		return &mockClient{identity: forge.Identity{Username: "me"}}, nil
	}, nil, time.Now)
	if err := p.Activate(nil); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Deactivate(context.Background()) }()

	// 1. 验证 RailPageOverlayContributor 契约与 Esc 保护判定
	var ov stateplugins.RailPageOverlayContributor = p
	if ov.HasRailPageOverlay() {
		t.Fatal("初始无浮层时 HasRailPageOverlay 应为 false")
	}
	p.pendingConfirm = &domain.ReviewSubmission{Number: 1}
	if !ov.HasRailPageOverlay() {
		t.Fatal("提交确认弹窗打开时 HasRailPageOverlay 应为 true")
	}
	p.pendingConfirm = nil
	if ov.HasRailPageOverlay() {
		t.Fatal("关闭全部页内浮层后 HasRailPageOverlay 应恢复为 false")
	}

	// 2. 验证后台并发读取 isPRPageVisible 与主线程反复切换页面/设置弹窗零 Data Race
	msg := locales.In("zh-Hans")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			_ = p.isPRPageVisible()
		}
	}()
	for i := range 200 {
		if i%2 == 0 {
			a.MainWindow().ActivePluginRailPage = domain.RailPageID
			a.Settings.SettingsOpen = false
		} else {
			a.Settings.SettingsOpen = true
		}
		_ = p.RailPages(msg)
	}
	<-done

	a.MainWindow().ActivePluginRailPage = domain.RailPageID
	a.Settings.SettingsOpen = false
	_ = p.RailPages(msg)
	if !p.isPRPageVisible() {
		t.Fatal("PR 页激活且设置关闭时 isPRPageVisible 应为 true")
	}
	p.openHostingSettings()
	if p.isPRPageVisible() {
		t.Fatal("打开托管设置弹窗后 isPRPageVisible 应立即变为 false")
	}
}

type blockingReviewClient struct {
	mockClient
	started chan struct{}
	release chan struct{}
}

func (b *blockingReviewClient) SubmitReview(ctx context.Context, req forge.ReviewRequest) error {
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-b.release
	return b.mockClient.SubmitReview(ctx, req)
}

func TestPRReviewSubmittingDisablesInputAndPreservesConcurrentEdit(t *testing.T) {
	uiCh := make(chan func(), 32)
	a := &state.App{
		DataDir: t.TempDir(),
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) { uiCh <- fn },
		}),
	}
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })
	bc := &blockingReviewClient{
		mockClient: mockClient{identity: forge.Identity{Username: "reviewer"}},
		started:    make(chan struct{}, 1),
		release:    make(chan struct{}),
	}
	p := New(a, nil)
	p.SetTestOverrides(func(forge.ClientOptions) (forge.Client, error) { return bc, nil }, nil, time.Now)
	if err := p.Activate(nil); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Deactivate(context.Background()) }()

	acct, err := p.Service().VerifyAndSaveAccount(context.Background(), domain.AccountDraft{
		Platform: forge.PlatformGitHub, BaseURL: "https://github.com", Token: "pat_ok", Label: "GH",
	})
	if err != nil {
		t.Fatal(err)
	}
	pr := forge.PRSummary{
		AccountID: acct.ID, Platform: forge.PlatformGitHub, BaseURL: "https://github.com",
		RepoFullName: "acme/core", Number: 42, Title: "Test",
	}
	prKey := pr.Key()
	msg := locales.In("zh-Hans")
	pal := theme.Compute(false, s.Hex("#339cff"), 0.5)

	// 场景 A：提交飞行期间，输入框处于禁用态，且若草稿内容被改写，成功回调不得清空新内容。
	p.SetDraftBodyFor(prKey, "初始提交正文")
	sub := domain.ReviewSubmission{
		AccountID: acct.ID, RepoFullName: pr.RepoFullName, Number: pr.Number,
		Action: forge.ActionComment, Body: "初始提交正文",
	}
	p.executeReviewSubmission(msg, sub)
	<-bc.started

	// 验证提交态渲染时文本域被禁用
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(pal.Shell))
		p.buildReviewComposerBar(msg, pr)
	}, 640, 200)
	tester.Frame()
	foundDisabledInput := false
	for _, info := range tester.AccessAll() {
		if info.Role == ui.RoleTextField && info.Disabled {
			foundDisabledInput = true
			break
		}
	}
	if !foundDisabledInput {
		t.Fatalf("提交态应禁用评审输入框，access=%+v", tester.AccessAll())
	}
	assertCleanPRSignals(t, tester)

	// 模拟飞行期间草稿已变为新内容
	p.SetDraftBodyFor(prKey, "提交飞行期间新敲的补充意见")
	close(bc.release)

	// 排空 UI 回调等待提交结果落地
	deadline := time.After(3 * time.Second)
	for {
		busy := p.reviewDraft(prKey).submitting
		if !busy {
			break
		}
		select {
		case fn := <-uiCh:
			fn()
		case <-deadline:
			t.Fatal("等待提交回调超时")
		}
	}
	if got := p.DraftBodyFor(prKey); got != "提交飞行期间新敲的补充意见" {
		t.Fatalf("飞行期间改写的新内容不应被成功回调静默清空，实际=%q", got)
	}

	// 场景 B：未改写草稿时，提交成功应正常清空草稿。
	bc2 := &blockingReviewClient{
		mockClient: mockClient{identity: forge.Identity{Username: "reviewer"}},
		started:    make(chan struct{}, 1),
		release:    make(chan struct{}),
	}
	close(bc2.release)
	p.svc.Store(nil)
	p.SetTestOverrides(func(forge.ClientOptions) (forge.Client, error) { return bc2, nil }, nil, nil)
	p.SetDraftBodyFor(prKey, "保持原样提交")
	p.executeReviewSubmission(msg, domain.ReviewSubmission{
		AccountID: acct.ID, RepoFullName: pr.RepoFullName, Number: pr.Number,
		Action: forge.ActionComment, Body: "保持原样提交",
	})
	deadline = time.After(3 * time.Second)
	for {
		busy := p.reviewDraft(prKey).submitting
		if !busy {
			break
		}
		select {
		case fn := <-uiCh:
			fn()
		case <-deadline:
			t.Fatal("等待第二次提交回调超时")
		}
	}
	if got := p.DraftBodyFor(prKey); got != "" {
		t.Fatalf("未改写草稿时提交成功应清空，实际=%q", got)
	}
}

func TestPRAutoSelectDoesNotClearUnreadUntilUserClicks(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{DataDir: dir}
	now := time.Now().UTC()
	pr := forge.PRSummary{
		AccountID: "acct-u", Platform: forge.PlatformGitHub, BaseURL: "https://github.com",
		RepoFullName: "acme/core", Number: 77, Title: "Unread PR",
		UpdatedAt: now, HeadSHA: "sha-77",
	}
	mc := &mockClient{
		identity: forge.Identity{Username: "me"},
		prs:      []forge.PRSummary{pr},
		details:  map[int]forge.PRDetail{77: {Summary: pr, Body: "hello"}},
	}
	p := New(a, nil)
	p.SetTestOverrides(func(forge.ClientOptions) (forge.Client, error) { return mc, nil }, nil, time.Now)
	if err := p.Activate(nil); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Deactivate(context.Background()) }()

	svc := p.Service()
	if !svc.IsUnread(pr) {
		t.Fatal("未点击前 PR 应处于未读态")
	}

	// 首屏自动选中（markRead=false）不应静默消掉未读状态。
	p.selectPR(pr, false)
	if !svc.IsUnread(pr) {
		t.Fatal("首屏自动选中（markRead=false）不应清除 PR 未读状态")
	}

	// 用户显式点击（markRead=true）后标记已读。
	p.selectPR(pr, true)
	if svc.IsUnread(pr) {
		t.Fatal("用户显式点开 PR（markRead=true）后应清除未读状态")
	}
}
