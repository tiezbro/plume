package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	builtinssh "plume/internal/app/shell/builtin/ops/ssh"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	domainssh "plume/internal/plugin/builtin/ops/ssh"
	domainpr "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/host/capgate"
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

func TestPullRequestsCustomSidebarFullShellE2E(t *testing.T) {
	h := newSplitE2EHarness(t)
	pluginRT := attachContractPluginsForCollabE2E(t, h)
	h.app.setGateway(testGateway)
	h.app.SidebarOpen = true

	prPageID := "ext:" + domainpr.PluginID + ":" + domainpr.RailPageID
	h.app.Prefs.SetSidebarTopNav([]string{"home", "extensions", prPageID})
	h.notifyAll()
	h.tester.Resize(1280, 760)
	h.tester.SetLocale("zh-Hans")

	tNow := time.Now().UTC().Format(time.RFC3339)
	tPrev := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)

	// 经宿主 CapNetFetch 注入受控 Mock GitHub API，不访问真实外网。
	pluginRT.CapRouter().RegisterExtra(pluginapi.CapNetFetch, func(
		_ context.Context, capReq capgate.Request,
	) (json.RawMessage, error) {
		var req struct {
			Method  string            `json:"method"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(capReq.Payload, &req); err != nil {
			return nil, err
		}
		reply := func(status int, body string) (json.RawMessage, error) {
			return json.Marshal(map[string]any{
				"status":  status,
				"headers": map[string]string{"Content-Type": "application/json"},
				"body":    body,
			})
		}
		parsed, err := url.Parse(req.URL)
		if err != nil {
			return reply(400, `{"message":"bad url"}`)
		}
		switch {
		case parsed.Path == "/user":
			return reply(200, `{"login":"reviewer","name":"Reviewer"}`)
		case parsed.Path == "/search/issues":
			q := parsed.Query().Get("q")
			switch {
			case strings.Contains(q, "review-requested:@me"):
				return reply(200, `{"items":[{"number":101,"title":"Fix sidebar alignment","state":"open","html_url":"https://github.com/acme/core/pull/101","repository_url":"https://api.github.com/repos/acme/core","updated_at":"`+tNow+`","user":{"login":"alice"}}]}`)
			case strings.Contains(q, "author:@me") && !strings.Contains(q, "-author:@me"):
				return reply(200, `{"items":[{"number":102,"title":"Add PR sidebar","state":"open","html_url":"https://github.com/acme/ui/pull/102","repository_url":"https://api.github.com/repos/acme/ui","updated_at":"`+tPrev+`","user":{"login":"reviewer"}}]}`)
			default:
				return reply(200, `{"items":[]}`)
			}
		case parsed.Path == "/repos/acme/core/pulls/101":
			if strings.Contains(req.Headers["Accept"], ".diff") {
				return reply(200, "diff --git a/sidebar.go b/sidebar.go\n--- a/sidebar.go\n+++ b/sidebar.go\n@@ -1,1 +1,1 @@\n-old\n+new\n")
			}
			return reply(200, `{"number":101,"title":"Fix sidebar alignment","body":"Alignment fix details.","state":"open","html_url":"https://github.com/acme/core/pull/101","updated_at":"`+tNow+`","additions":1,"deletions":1,"changed_files":1,"user":{"login":"alice"},"head":{"ref":"fix/sidebar","sha":"sha101"},"base":{"ref":"main"}}`)
		case parsed.Path == "/repos/acme/ui/pulls/102":
			if strings.Contains(req.Headers["Accept"], ".diff") {
				return reply(200, "diff --git a/pr_bar.go b/pr_bar.go\n--- a/pr_bar.go\n+++ b/pr_bar.go\n@@ -1,1 +1,1 @@\n-before\n+after\n")
			}
			return reply(200, `{"number":102,"title":"Add PR sidebar","body":"PR sidebar details.","state":"open","html_url":"https://github.com/acme/ui/pull/102","updated_at":"`+tPrev+`","additions":1,"deletions":1,"changed_files":1,"user":{"login":"reviewer"},"head":{"ref":"feat/pr-sidebar","sha":"sha102"},"base":{"ref":"main"}}`)
		case strings.HasSuffix(parsed.Path, "/check-runs"):
			return reply(200, `{"check_runs":[{"name":"ci","status":"completed","conclusion":"success"}]}`)
		case strings.HasSuffix(parsed.Path, "/comments"), strings.HasSuffix(parsed.Path, "/files"):
			return reply(200, `[]`)
		default:
			return reply(404, `{"message":"not found"}`)
		}
	})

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
	if _, okNewChat := h.tester.Find(m.MenuNewChat()); !okNewChat {
		t.Fatalf("默认主页应渲染「新对话」胶囊，texts=%v", h.tester.Texts())
	}

	// 1. 点击顶部横向导航胶囊「拉取请求」切入纯契约 diff_workspace 独立页（未配置账号态）。
	if err := h.tester.Click(m.PrPageTitle()); err != nil {
		t.Fatalf("点击顶部导航「拉取请求」失败: %v", err)
	}
	h.applyUntil("切入拉取请求独立页并呈现空态提示", func() bool {
		h.tester.Frame()
		return h.app.MainWindow().ActivePluginRailPage == prPageID &&
			h.tester.HasText("尚未连接代码托管账号")
	})
	if !h.tester.HasText(m.SettingsTitle()) {
		t.Fatalf("切入拉取请求页应保留底部「设置」栏，texts=%v", h.tester.Texts())
	}

	// 2. 通过纯契约设置表单保存 Mock 托管账号，点击工作台刷新按钮拉取 PR 列表并切换两条 PR 详情。
	var (
		prGen string
		prRev uint64
	)
	h.applyUntil("plume.pull-requests 发布 native_settings 表面", func() bool {
		surfs := h.app.PluginSurfaces.NativeSettingsFor(domainpr.PluginID)
		if len(surfs) > 0 && surfs[0].Generation != "" && surfs[0].Revision > 0 {
			prGen = surfs[0].Generation
			prRev = surfs[0].Revision
			return true
		}
		return false
	})
	if err := pluginRT.OnAction(domainpr.PluginID, prGen, uischema.ActionEvent{
		Slot:       uischema.SlotNativeSettings,
		DocumentID: "settings",
		Revision:   prRev,
		ActionID:   "save_account",
		Values: map[string]json.RawMessage{
			"form_platform": json.RawMessage(`"github"`),
			"form_base_url": json.RawMessage(`"https://github.com"`),
			"form_label":    json.RawMessage(`"公司 GitHub"`),
			"form_token":    json.RawMessage(`"ghp_e2eMockToken1234567890"`),
		},
	}); err != nil {
		t.Fatalf("派发保存 mock 托管账号动作失败: %v", err)
	}
	h.applyUntil("保存纯契约托管账号完成", func() bool {
		for _, surf := range h.app.PluginSurfaces.NativeSettingsFor(domainpr.PluginID) {
			raw, _ := json.Marshal(surf)
			if bytes.Contains(raw, []byte("账号已验真并加密保存。")) {
				return true
			}
		}
		return false
	})

	if err := h.tester.Click("Refresh"); err != nil {
		t.Fatalf("点击差异工作台刷新按钮失败: %v", err)
	}
	h.applyUntil("加载 PR 列表项", func() bool {
		h.tester.Frame()
		return h.tester.HasText("Fix sidebar alignment") && h.tester.HasText("Add PR sidebar")
	})

	// 点击第一条 PR，主舞台加载其详情正文。
	if err := h.tester.Click("Fix sidebar alignment"); err != nil {
		t.Fatalf("点击第一条 PR 失败: %v", err)
	}
	h.applyUntil("加载第一条 PR 详情", func() bool {
		h.tester.Frame()
		return h.tester.HasText("Alignment fix details.")
	})

	// 点击第二条 PR，主舞台切换到对应详情。
	if err := h.tester.Click("Add PR sidebar"); err != nil {
		t.Fatalf("点击第二条 PR 失败: %v", err)
	}
	h.applyUntil("加载第二条 PR 详情", func() bool {
		h.tester.Frame()
		return h.tester.HasText("PR sidebar details.")
	})

	// 3. 点击顶部「主页」返回默认会话侧栏与主聊天区。
	if err := h.tester.Click("主页"); err != nil {
		t.Fatalf("点击「主页」返回失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" || !h.tester.HasText(m.MenuNewChat()) || !h.tester.HasText("日常聊天记录") {
		t.Fatalf("切回主页后应完整恢复默认会话侧栏，page=%q texts=%v", h.app.MainWindow().ActivePluginRailPage, h.tester.Texts())
	}
}
