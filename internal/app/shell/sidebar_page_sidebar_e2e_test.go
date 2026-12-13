package shell

import (
	"context"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	builtinssh "plume/internal/app/shell/builtin/ops/ssh"
	builtinpr "plume/internal/app/shell/builtin/vcs/pullrequests"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	domainssh "plume/internal/plugin/builtin/ops/ssh"
	domainpr "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
)

func dumpSSHSidebarShot(t *testing.T, h *harness, name string) {
	t.Helper()
	dir := os.Getenv("PLUME_DUMP_SSH_SIDEBAR_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("创建截图文件失败: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, h.tester.Image()); err != nil {
		t.Fatalf("编码截图失败: %v", err)
	}
}

func TestSSHCustomSidebarFullShellE2EAndVisual(t *testing.T) {
	h := newSplitE2EHarness(t)
	h.app.setGateway(testGateway)
	h.app.SidebarOpen = true
	h.app.Prefs.SetSidebarTopNav([]string{"home", "extensions", "ssh"})
	h.app.Signals.Notify()
	h.tester.Resize(1280, 760)
	h.tester.SetLocale("zh-Hans")

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "运维巡检记录", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查一下生产集群状态"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已准备好进入 SSH 运维台查看各节点。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载测试会话", func() bool {
		v := h.app.Views[s1.ID]
		return v != nil && !v.Loading
	})
	h.settle()

	m := locales.In("zh-Hans")
	newChatRect, okNewChat := h.tester.Find(m.MenuNewChat())
	if !okNewChat {
		t.Fatalf("默认主页应渲染「新对话」胶囊，texts=%v", h.tester.Texts())
	}

	// 1. 点击顶部横向导航胶囊「SSH 主机」切入 SSH 独立页。
	if err := h.tester.Click(m.SshRailTitle()); err != nil {
		t.Fatalf("点击顶部导航「SSH 主机」失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != domainssh.RailPageID {
		t.Fatalf("期望激活 SSH 主机独立页，实际=%q", h.app.MainWindow().ActivePluginRailPage)
	}
	if h.tester.HasText(m.MenuNewChat()) || h.tester.HasText("运维巡检记录") {
		t.Fatalf("切入 SSH 主机页后默认会话侧栏内容应已被替换，texts=%v", h.tester.Texts())
	}
	newHostRect, okNewHost := h.tester.Find(m.SshHostsAdd())
	if !okNewHost {
		t.Fatalf("SSH 自定义左侧栏应展示「新建主机」胶囊，texts=%v", h.tester.Texts())
	}
	if math.Abs(float64(newHostRect.Y-newChatRect.Y)) > 1.5 {
		t.Fatalf("「新建主机」应与默认侧栏「新对话」垂直像素对齐：newChatY=%.2f newHostY=%.2f", newChatRect.Y, newHostRect.Y)
	}
	if !h.tester.HasText(m.SettingsTitle()) || !h.tester.HasText(m.SshAssistantTitle()) {
		t.Fatalf("切入 SSH 主机页应保留底部「设置」栏并展示右侧 AI 运维助手，texts=%v", h.tester.Texts())
	}
	dumpSSHSidebarShot(t, h, "01_ssh_light_empty")

	// 2. 向内置 plume.ssh 插件加密主机库写入多环境主机，验证置顶/分组/未分组渲染。
	rawPlug, ok := h.app.RT.Ext.Plugins.Plugin(domainssh.PluginID)
	if !ok {
		t.Fatal("未找到已注册的 plume.ssh 内置插件")
	}
	sshPlug, ok := rawPlug.(*builtinssh.Plugin)
	if !ok {
		t.Fatalf("plume.ssh 插件类型不符: %T", rawPlug)
	}
	seeds := []domainssh.HostInput{
		{Name: "prod-gateway-01", Group: "生产集群", Address: "10.20.0.10", Port: 22, User: "ops", Password: "secret-gw-password", Tags: []string{"nginx", "edge"}, Favorite: true},
		{Name: "prod-api-01", Group: "生产集群", Address: "10.20.0.21", Port: 22, User: "ops", Password: "secret-api-password", Tags: []string{"go"}},
		{Name: "prod-db-01", Group: "生产集群", Address: "10.20.0.35", Port: 22, User: "dba", Password: "secret-db-password", Tags: []string{"pg"}},
		{Name: "staging-worker", Group: "预发环境", Address: "10.30.1.8", Port: 2222, User: "deploy", Password: "secret-stg-password"},
		{Name: "sandbox-lab", Address: "192.168.50.9", Port: 22, User: "dev", Password: "secret-dev-password"},
	}
	for _, in := range seeds {
		if _, err := sshPlug.Store().Upsert(in); err != nil {
			t.Fatalf("写入测试主机 %s 失败: %v", in.Name, err)
		}
	}
	h.app.Signals.Notify()
	h.settle()
	for _, want := range []string{m.SidebarSectionPinned(), "prod-gateway-01", "生产集群", "prod-api-01", "预发环境", "未分组", "sandbox-lab"} {
		if !h.tester.HasText(want) {
			t.Fatalf("SSH 自定义左侧栏缺少预期分组或主机 %q，texts=%v", want, h.tester.Texts())
		}
	}
	dumpSSHSidebarShot(t, h, "02_ssh_light_hosts_grouped")

	// 3. 悬停主机行，验证右侧平滑浮出连接/收藏/编辑三颗图标按钮并打开编辑弹窗且绝不回显密码。
	rowRect, okRow := h.tester.Find("prod-api-01")
	if !okRow {
		t.Fatal("未找到 prod-api-01 主机行")
	}
	h.tester.MoveTo(ui.Point{X: rowRect.X + 40, Y: rowRect.Y + rowRect.H/2})
	h.tester.Advance(240 * time.Millisecond)
	h.settle()
	if _, okEdit := h.tester.Find(m.SshHostEditTitle()); !okEdit {
		t.Fatalf("悬停主机行后应浮出编辑图标按钮，texts=%v", h.tester.Texts())
	}
	dumpSSHSidebarShot(t, h, "03_ssh_light_host_hover")

	if err := h.tester.Click(m.SshHostEditTitle()); err != nil {
		t.Fatalf("点击悬停编辑主机按钮失败: %v", err)
	}
	h.settle()
	if !h.tester.HasText(m.SshHostEditTitle()) || h.tester.HasText("secret-api-password") {
		t.Fatalf("编辑弹窗应打开且严禁回显明文密码，texts=%v", h.tester.Texts())
	}
	if err := h.tester.Click(m.CommonCancel()); err != nil {
		t.Fatalf("关闭编辑主机弹窗失败: %v", err)
	}
	h.settle()

	// 4. 分组折叠与展开验证。
	if err := h.tester.Click("预发环境"); err != nil {
		t.Fatalf("点击「预发环境」分组折叠失败: %v", err)
	}
	h.settle()
	if h.tester.HasText("staging-worker") {
		t.Fatal("折叠「预发环境」分组后不应显示其下主机")
	}
	if err := h.tester.Click("预发环境"); err != nil {
		t.Fatalf("再次点击「预发环境」分组展开失败: %v", err)
	}
	h.settle()
	if !h.tester.HasText("staging-worker") {
		t.Fatal("展开「预发环境」分组后应恢复显示 staging-worker")
	}

	// 5. 深色主题真实渲染核验。
	h.app.Prefs.Theme = "dark"
	h.app.Signals.Notify()
	h.tester.Advance(600 * time.Millisecond)
	h.settle()
	dumpSSHSidebarShot(t, h, "04_ssh_dark_hosts")
	h.app.Prefs.Theme = "light"
	h.app.Signals.Notify()
	h.settle()

	// 6. 点击顶部「主页」胶囊返回对话，完整恢复默认会话侧栏。
	if err := h.tester.Click("主页"); err != nil {
		t.Fatalf("点击「主页」返回默认侧栏失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" || !h.tester.HasText(m.MenuNewChat()) || !h.tester.HasText("运维巡检记录") {
		t.Fatalf("切回主页后应完整恢复默认会话侧栏，page=%q texts=%v", h.app.MainWindow().ActivePluginRailPage, h.tester.Texts())
	}
}

type e2eMockForgeClient struct {
	prs     []forge.PRSummary
	details map[int]forge.PRDetail
}

func (c *e2eMockForgeClient) Platform() forge.Platform { return forge.PlatformGitHub }
func (c *e2eMockForgeClient) Verify(context.Context) (forge.Identity, error) {
	return forge.Identity{Username: "reviewer", DisplayName: "Reviewer"}, nil
}
func (c *e2eMockForgeClient) ListPRs(context.Context, string) ([]forge.PRSummary, error) {
	return append([]forge.PRSummary(nil), c.prs...), nil
}
func (c *e2eMockForgeClient) GetDetail(_ context.Context, _ string, num int, _, _ bool) (forge.PRDetail, error) {
	return c.details[num], nil
}
func (c *e2eMockForgeClient) SubmitReview(context.Context, forge.ReviewRequest) error { return nil }

func TestPullRequestsCustomSidebarFullShellE2E(t *testing.T) {
	h := newSplitE2EHarness(t)
	h.app.setGateway(testGateway)
	h.app.SidebarOpen = true
	h.app.Prefs.SetSidebarTopNav([]string{"home", "extensions", domainpr.RailPageID})
	h.notifyAll()
	h.tester.Resize(1280, 760)
	h.tester.SetLocale("zh-Hans")

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "日常聊天记录", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "你好"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载测试会话", func() bool {
		v := h.app.Views[s1.ID]
		return v != nil && !v.Loading
	})
	h.settle()

	m := locales.In("zh-Hans")
	newChatRect, okNewChat := h.tester.Find(m.MenuNewChat())
	if !okNewChat {
		t.Fatalf("默认主页应渲染「新对话」胶囊，texts=%v", h.tester.Texts())
	}

	// 1. 点击顶部横向导航胶囊「拉取请求」切入独立页（未配置账号态）。
	if err := h.tester.Click(m.PrPageTitle()); err != nil {
		t.Fatalf("点击顶部导航「拉取请求」失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != domainpr.RailPageID {
		t.Fatalf("期望激活拉取请求独立页，实际=%q", h.app.MainWindow().ActivePluginRailPage)
	}
	if h.tester.HasText(m.MenuNewChat()) || h.tester.HasText("日常聊天记录") {
		t.Fatalf("切入拉取请求页后默认会话侧栏内容应已被替换，texts=%v", h.tester.Texts())
	}
	addAcctRect, okAddAcct := h.tester.Find(m.PrEmptyAddAccount())
	if !okAddAcct {
		t.Fatalf("未登录态 PR 自定义侧栏应展示「添加托管账号」胶囊，texts=%v", h.tester.Texts())
	}
	if math.Abs(float64(addAcctRect.Y-newChatRect.Y)) > 1.5 {
		t.Fatalf("PR 侧栏首行主胶囊应与默认侧栏「新对话」垂直像素对齐：newChatY=%.2f prTopY=%.2f", newChatRect.Y, addAcctRect.Y)
	}
	if !h.tester.HasText(m.SettingsTitle()) {
		t.Fatalf("切入拉取请求页应保留底部「设置」栏，texts=%v", h.tester.Texts())
	}

	// 2. 向内置 plume.pull-requests 注入 mock 账号与 PR，验证已登录侧栏刷新胶囊齐平、分组列表与选中切换。
	rawPlug, ok := h.app.RT.Ext.Plugins.Plugin(domainpr.PluginID)
	if !ok {
		t.Fatal("未找到已注册的 plume.pull-requests 内置插件")
	}
	prPlug, ok := rawPlug.(*builtinpr.Plugin)
	if !ok {
		t.Fatalf("plume.pull-requests 插件类型不符: %T", rawPlug)
	}
	mc := &e2eMockForgeClient{}
	prPlug.SetTestOverrides(func(forge.ClientOptions) (forge.Client, error) { return mc, nil }, nil, time.Now)
	if err := prPlug.Activate(nil); err != nil {
		t.Fatalf("重新激活 pullrequests 失败: %v", err)
	}
	acct, err := prPlug.Service().VerifyAndSaveAccount(context.Background(), domainpr.AccountDraft{
		Platform: forge.PlatformGitHub, BaseURL: "https://github.com", Token: "pat_e2e_ok", Label: "公司 GitHub",
	})
	if err != nil {
		t.Fatalf("保存 mock 托管账号失败: %v", err)
	}
	tNow := time.Now().UTC()
	pr1 := forge.PRSummary{
		AccountID: acct.ID, AccountLabel: "公司 GitHub", Platform: forge.PlatformGitHub, BaseURL: "https://github.com",
		RepoFullName: "acme/core", Number: 101, Title: "Fix sidebar alignment", Author: "alice",
		HeadBranch: "fix/sidebar", BaseBranch: "main", WebURL: "https://github.com/acme/core/pull/101",
		UpdatedAt: tNow, Groups: []forge.PRGroup{forge.GroupWaitingReview}, Checks: forge.CheckSuccess,
	}
	pr2 := forge.PRSummary{
		AccountID: acct.ID, AccountLabel: "公司 GitHub", Platform: forge.PlatformGitHub, BaseURL: "https://github.com",
		RepoFullName: "acme/ui", Number: 102, Title: "Add PR sidebar", Author: "reviewer",
		HeadBranch: "feat/pr-sidebar", BaseBranch: "main", WebURL: "https://github.com/acme/ui/pull/102",
		UpdatedAt: tNow.Add(-time.Minute), Groups: []forge.PRGroup{forge.GroupAuthored}, Checks: forge.CheckPending,
	}
	mc.prs = []forge.PRSummary{pr1, pr2}
	mc.details = map[int]forge.PRDetail{
		101: {Summary: pr1, Body: "Alignment fix details."},
		102: {Summary: pr2, Body: "PR sidebar details."},
	}
	prPlug.Service().RefreshAll(context.Background())
	h.notifyAll()
	h.settle()
	h.applyUntil("加载首个 PR 详情", func() bool {
		h.tester.Frame()
		return h.tester.HasText("Alignment fix details.")
	})

	refreshRect, okRef := h.tester.Find(m.PrRefresh())
	if !okRef {
		t.Fatalf("已登录态 PR 自定义侧栏应展示顶部刷新胶囊，texts=%v", h.tester.Texts())
	}
	if math.Abs(float64(refreshRect.Y-newChatRect.Y)) > 1.5 {
		t.Fatalf("已登录态 PR 顶部刷新胶囊应与「新对话」垂直像素对齐：newChatY=%.2f refreshY=%.2f", newChatRect.Y, refreshRect.Y)
	}
	for _, want := range []string{m.PrGroupWaitingReview(), m.PrGroupAuthored(), "Fix sidebar alignment", "Add PR sidebar", "Alignment fix details."} {
		if !h.tester.HasText(want) {
			t.Fatalf("PR 联合页面缺少预期文本 %q，texts=%v", want, h.tester.Texts())
		}
	}

	// 折叠/展开「等你审查」分组
	if err := h.tester.Click(m.PrGroupWaitingReview()); err != nil {
		t.Fatalf("点击「等你审查」分组折叠失败: %v", err)
	}
	h.settle()
	if err := h.tester.Click(m.PrGroupWaitingReview()); err != nil {
		t.Fatalf("再次点击「等你审查」分组展开失败: %v", err)
	}
	h.settle()

	// 点击第二条 PR，主舞台切换到对应详情。
	if err := h.tester.Click("Add PR sidebar"); err != nil {
		t.Fatalf("点击第二条 PR 失败: %v", err)
	}
	h.applyUntil("加载第二条 PR 详情", func() bool {
		h.tester.Frame()
		return h.tester.HasText("PR sidebar details.")
	})

	// 3. 点击顶部「主页」返回默认会话侧栏。
	if err := h.tester.Click("主页"); err != nil {
		t.Fatalf("点击「主页」返回失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" || !h.tester.HasText(m.MenuNewChat()) || !h.tester.HasText("日常聊天记录") {
		t.Fatalf("切回主页后应完整恢复默认会话侧栏，page=%q texts=%v", h.app.MainWindow().ActivePluginRailPage, h.tester.Texts())
	}
}
