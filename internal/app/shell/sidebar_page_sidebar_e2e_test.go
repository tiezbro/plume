package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	domainssh "plume/internal/plugin/builtin/ops/ssh"
	domainpr "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capext/sshhost"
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
	t.Setenv(pluginapi.EnvPluginLocale, "zh-Hans")
	h := newSplitE2EHarness(t)
	_ = attachContractPluginsForCollabE2E(t, h)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = true

	sshPageID := "ext:" + domainssh.PluginID + ":" + domainssh.RailPageID
	h.app.Prefs.SetSidebarTopNav([]string{"home", "extensions", sshPageID})
	h.notifyAll()
	h.tester.Resize(1280, 760)
	h.tester.SetLocale("zh-Hans")

	foundSSHBuiltin := false
	for _, item := range h.app.actions.PluginCatalog(locales.In("zh-Hans")) {
		if item.ID == domainssh.PluginID && item.Origin == "builtin" {
			foundSSHBuiltin = true
			break
		}
	}
	if !foundSSHBuiltin {
		t.Fatal("plume.ssh 应以纯契约内置插件（origin=builtin）出现在唯一目录中")
	}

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
	if _, okNewChat := h.tester.Find(m.MenuNewChat()); !okNewChat {
		t.Fatalf("默认主页应渲染「新对话」胶囊，texts=%v", h.tester.Texts())
	}

	// 1. 点击顶部横向导航胶囊「SSH」切入纯契约 terminal_session 独立页与 page_sidebar 主机树。
	if err := h.tester.Click("SSH"); err != nil {
		t.Fatalf("点击顶部导航「SSH」失败: %v", err)
	}
	h.applyUntil("切入纯契约 SSH 独立页并呈现空态", func() bool {
		h.tester.Frame()
		return h.app.MainWindow().ActivePluginRailPage == sshPageID &&
			h.tester.HasText(m.SshHostsEmpty()) &&
			h.tester.HasText(m.SshTermEmpty())
	})
	if h.tester.HasText(m.MenuNewChat()) || h.tester.HasText("运维巡检记录") {
		t.Fatalf("切入 SSH 主机页后默认会话侧栏内容应已被替换，texts=%v", h.tester.Texts())
	}
	if !h.tester.HasText(m.SettingsTitle()) {
		t.Fatalf("切入 SSH 主机页应保留底部「设置」栏，texts=%v", h.tester.Texts())
	}
	dumpSSHSidebarShot(t, h, "01_ssh_light_empty")

	// 2. 经主壳特权 ssh.Service().Store() 写入多环境主机，验证 page_sidebar 分组树与 terminal_session 原生页同步渲染且零密码回显。
	sshSvc := h.app.ssh.Service()
	if sshSvc == nil {
		t.Fatal("主壳应已初始化特权 ssh 服务")
	}
	seeds := []sshhost.HostInput{
		{Name: "prod-gateway-01", Group: "生产集群", Address: "10.20.0.10", Port: 22, User: "ops", Password: "secret-gw-password", Tags: []string{"nginx", "edge"}},
		{Name: "prod-api-01", Group: "生产集群", Address: "10.20.0.21", Port: 22, User: "ops", Password: "secret-api-password", Tags: []string{"go"}},
		{Name: "prod-db-01", Group: "生产集群", Address: "10.20.0.35", Port: 22, User: "dba", Password: "secret-db-password", Tags: []string{"pg"}},
		{Name: "staging-worker", Group: "预发环境", Address: "10.30.1.8", Port: 2222, User: "deploy", Password: "secret-stg-password"},
		{Name: "sandbox-lab", Address: "192.168.50.9", Port: 22, User: "dev", Password: "secret-dev-password"},
	}
	for _, in := range seeds {
		if _, err := sshSvc.Store().Upsert(in); err != nil {
			t.Fatalf("写入测试主机 %s 失败: %v", in.Name, err)
		}
	}
	if err := h.tester.Click("刷新"); err != nil {
		t.Fatalf("点击 SSH 侧栏刷新按钮失败: %v", err)
	}
	h.app.pluginUIMgr.DispatchHostNativeViewEvent(sshPageID, domainssh.RailPageID, "refresh", json.RawMessage(`{"refresh":true}`))

	baseWantTexts := []string{
		"prod-gateway-01",
		"生产集群",
		"prod-api-01",
		"预发环境",
		"staging-worker",
		"未分组",
		"sandbox-lab",
	}
	h.applyUntil("page_sidebar 与 terminal_session 同步渲染主机树", func() bool {
		h.tester.Frame()
		for _, want := range baseWantTexts {
			if !h.tester.HasText(want) {
				return false
			}
		}
		return true
	})
	if err := h.tester.RightClick("prod-gateway-01"); err != nil {
		t.Fatalf("右键 prod-gateway-01 打开上下文菜单失败: %v", err)
	}
	h.tester.Frame()
	if err := h.tester.Click(m.ModelMenuFavoriteTooltip()); err != nil {
		t.Fatalf("点击收藏置顶 prod-gateway-01 失败: %v", err)
	}
	h.applyUntil("经 plume.ssh 私有 KV 置顶 prod-gateway-01 后渲染置顶分组", func() bool {
		h.tester.Frame()
		return h.tester.HasText(m.SidebarSectionPinned())
	})
	rendered := strings.Join(h.tester.Texts(), "\n")
	for _, in := range seeds {
		if strings.Contains(rendered, in.Password) {
			t.Fatalf("渲染画面严禁回显主机明文密码 %q，texts=%v", in.Password, h.tester.Texts())
		}
	}
	pubJSON, err := json.Marshal(sshSvc.Store().ListPublic("", ""))
	if err != nil {
		t.Fatalf("序列化脱敏主机列表失败: %v", err)
	}
	for _, in := range seeds {
		if bytes.Contains(pubJSON, []byte(in.Password)) {
			t.Fatalf("脱敏主机视图严禁包含明文密码 %q", in.Password)
		}
	}
	dumpSSHSidebarShot(t, h, "02_ssh_light_hosts_grouped")

	// 3. page_sidebar 分组折叠与展开验证。
	if err := h.tester.Click("预发环境"); err != nil {
		t.Fatalf("点击「预发环境」分组折叠失败: %v", err)
	}
	h.applyUntil("折叠预发环境分组", func() bool {
		h.tester.Frame()
		return !h.tester.HasText("staging-worker")
	})
	if err := h.tester.Click("预发环境"); err != nil {
		t.Fatalf("再次点击「预发环境」分组展开失败: %v", err)
	}
	h.applyUntil("展开预发环境分组", func() bool {
		h.tester.Frame()
		return h.tester.HasText("staging-worker")
	})

	// 4. 深色主题真实渲染核验。
	h.app.Prefs.Theme = "dark"
	h.notifyAll()
	h.tester.Advance(600 * time.Millisecond)
	h.settle()
	dumpSSHSidebarShot(t, h, "04_ssh_dark_hosts")
	h.app.Prefs.Theme = "light"
	h.notifyAll()
	h.settle()

	// 5. 点击顶部「主页」胶囊返回对话，完整恢复默认会话侧栏。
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
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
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

	// 2. 通过 pr.accounts.save RPC 保存 Mock 托管账号，点击工作台刷新按钮拉取 PR 列表并切换两条 PR 详情。
	saveArgs, err := json.Marshal(map[string]any{
		"platform": "github",
		"baseUrl":  "https://github.com",
		"label":    "公司 GitHub",
		"token":    "ghp_e2eMockToken1234567890",
	})
	if err != nil {
		t.Fatalf("序列化保存托管账号参数失败: %v", err)
	}
	var prGen string
	var prSeq uint64
	h.applyUntil("等待 PR 独立页完成原生挂载并取得代际与序号", func() bool {
		h.tester.Frame()
		pid, gen, seq, _, ok := h.app.pluginUIMgr.ActiveSurfaceIdentity(prPageID)
		if !ok || pid != domainpr.PluginID || gen == "" || seq == 0 {
			return false
		}
		prGen, prSeq = gen, seq
		return true
	})
	saveCtx, saveCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer saveCancel()
	if _, err := pluginRT.InvokeUIRPC(saveCtx, domainpr.PluginID, prGen, prSeq, pluginapi.UIRPCRequest{
		SurfaceID: prPageID,
		Method:    "pr.accounts.save",
		Args:      saveArgs,
	}); err != nil {
		t.Fatalf("调用 pr.accounts.save 保存 mock 托管账号失败: %v", err)
	}
	// 保存托管账号后 pr.accounts.changed 自动驱动 PR 侧栏与列表刷新，等待条目出现。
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

func TestDeviceSSHHostPickLocalPathCallUIAndRaceSafety(t *testing.T) {
	dataDir := t.TempDir()
	uiCh := make(chan func(), 64)
	uiDone := make(chan struct{})
	var dispatchCount atomic.Int64

	go func() {
		defer close(uiDone)
		for fn := range uiCh {
			fn()
		}
	}()

	a := newApp(dataDir, nil, state.DefaultPreferences(), func(fn func()) {
		dispatchCount.Add(1)
		uiCh <- fn
	})
	t.Cleanup(func() {
		a.close()
		close(uiCh)
		<-uiDone
	})

	const pid = "com.test.ssh-picker"
	pickSync := func(directory bool) (string, error) {
		type pickRes struct {
			path string
			err  error
		}
		ch := make(chan pickRes, 1)
		a.ssh.PickLocalPathAsync(pid, directory, func(p string, err error) {
			ch <- pickRes{path: p, err: err}
		})
		r := <-ch
		return r.path, r.err
	}

	// 0. ssh 服务未初始化时不得惰性写入，直接返回错误并保持 a.ssh.Service() == nil。
	if p, err := pickSync(false); err == nil || p != "" || a.ssh.Service() != nil {
		t.Fatalf("ssh 服务未初始化时 PickLocalFile 不得惰性创建，got path=%q err=%v sshSvc=%v", p, err, a.ssh.Service())
	}

	svc := a.ssh.EnsureService(dataDir)
	if svc == nil {
		t.Fatal("ssh.EnsureService 应返回非 nil 特权 SSH 宿主服务")
	}

	tmpDir := t.TempDir()
	regularFile := filepath.Join(tmpDir, "bundle.tar.gz")
	if err := os.WriteFile(regularFile, []byte("ssh-upload-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkFile := filepath.Join(tmpDir, "escape-link")
	if err := os.Symlink(regularFile, symlinkFile); err != nil {
		t.Fatal(err)
	}

	// probeUIResponsive 验证当前回调未占用单线程 UI 派发协程：若在 RT.CallUI 内阻塞执行，该探针会死锁超时。
	probeUIResponsive := func() error {
		done := make(chan struct{})
		uiCh <- func() { close(done) }
		select {
		case <-done:
			return nil
		case <-time.After(2 * time.Second):
			return errors.New("dialog blocked UI dispatcher goroutine")
		}
	}

	var fileDlgCalls atomic.Int32
	var dirDlgCalls atomic.Int32
	a.Host.OpenFileDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
		if err := probeUIResponsive(); err != nil {
			return nil, err
		}
		if opts.Directory {
			return nil, errors.New("file dialog unexpectedly requested directory mode")
		}
		switch fileDlgCalls.Add(1) {
		case 1:
			return []string{regularFile}, nil
		case 2:
			return []string{symlinkFile}, nil
		default:
			return nil, errors.New("file dialog boom")
		}
	}
	a.Host.OpenDirDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
		if err := probeUIResponsive(); err != nil {
			return nil, err
		}
		if !opts.Directory {
			return nil, errors.New("dir dialog must request directory mode")
		}
		if dirDlgCalls.Add(1) == 1 {
			return []string{tmpDir}, nil
		}
		return nil, errors.New("dir dialog boom")
	}

	// 1. 后台拾取常规文件并完成授权，同时并发读取 atomic sshHost 验证零竞态。
	var wg sync.WaitGroup
	var pickedFile string
	var pickFileErr error
	wg.Add(3)
	go func() {
		defer wg.Done()
		pickedFile, pickFileErr = pickSync(false)
	}()
	go func() {
		defer wg.Done()
		for range 16 {
			if a.ssh.Service() != svc {
				t.Errorf("并发读取 a.ssh.Service() 应始终返回同一单例")
			}
		}
	}()
	var pickedDir string
	var pickDirErr error
	go func() {
		defer wg.Done()
		pickedDir, pickDirErr = pickSync(true)
	}()
	wg.Wait()

	if pickFileErr != nil || pickedFile != regularFile {
		t.Fatalf("PickLocalFile 应成功授权并返回常规文件，got path=%q err=%v", pickedFile, pickFileErr)
	}
	if pickDirErr != nil || pickedDir != tmpDir {
		t.Fatalf("PickLocalDir 应成功授权并返回目录，got path=%q err=%v", pickedDir, pickDirErr)
	}
	if dispatchCount.Load() < 2 {
		t.Fatalf("异步派发模式下 pickSSHLocalPathAsync 须经 RT.Dispatch 回主线程投递结果，dispatchCount=%d", dispatchCount.Load())
	}
	if _, err := svc.ValidateAuthorizedFile(pid, regularFile); err != nil {
		t.Fatalf("已拾取文件应通过 ValidateAuthorizedFile: %v", err)
	}
	if _, err := svc.ValidateAuthorizedDir(pid, tmpDir); err != nil {
		t.Fatalf("已拾取目录应通过 ValidateAuthorizedDir: %v", err)
	}

	// 2. 符号链接授权失败与对话框报错均必须原样返回错误，绝不静默吞错。
	if p, err := pickSync(false); err == nil || p != "" {
		t.Fatalf("选中符号链接必须被 AuthorizeLocalFile 拒绝并返回错误，got path=%q err=%v", p, err)
	}
	if p, err := pickSync(false); err == nil || !strings.Contains(err.Error(), "file dialog boom") || p != "" {
		t.Fatalf("文件选择器错误须原样上抛，got path=%q err=%v", p, err)
	}
	if p, err := pickSync(true); err == nil || !strings.Contains(err.Error(), "dir dialog boom") || p != "" {
		t.Fatalf("目录选择器错误须原样上抛，got path=%q err=%v", p, err)
	}
}
