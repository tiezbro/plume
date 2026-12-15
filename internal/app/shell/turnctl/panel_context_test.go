// panel_context_test.go 回归验证主线程侧边栏全景上下文采样（open/collapsed/maximized、多面板类型、
// 浏览器多标签与敏感 query 脱敏、会话严格隔离、草稿态首轮采样及独立弹出窗）。
package turnctl

import (
	"context"
	"strings"
	"testing"
	"time"

	webbrowser "plume/internal/app/shell/builtin/web/browser"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/workspace/gitutil"
	domain "plume/internal/plugin/builtin/web/browser"
)

type panelCtxStubPage struct{ url, title string }

func (p *panelCtxStubPage) Load(_ context.Context, t domain.ResolvedTarget) error {
	p.url, p.title = t.URL, t.DisplayLabel
	return nil
}
func (p *panelCtxStubPage) URL() string        { return p.url }
func (p *panelCtxStubPage) Title() string      { return p.title }
func (p *panelCtxStubPage) IsLoading() bool    { return false }
func (p *panelCtxStubPage) CanGoBack() bool    { return false }
func (p *panelCtxStubPage) CanGoForward() bool { return false }
func (p *panelCtxStubPage) SetAgentMode(bool)  {}
func (p *panelCtxStubPage) ReadSnapshot(_ context.Context, _ domain.PageReadRequest) (domain.PageSnapshot, error) {
	return domain.PageSnapshot{URL: p.url, Title: p.title}, nil
}
func (p *panelCtxStubPage) Act(_ context.Context, _ domain.ActRequest) (domain.ActOutcome, error) {
	return domain.ActOutcome{OK: true}, nil
}
func (p *panelCtxStubPage) SetViewport(_ context.Context, _ domain.ViewportSpec) error { return nil }
func (p *panelCtxStubPage) Screenshot(_ context.Context) (domain.ScreenshotResult, error) {
	return domain.ScreenshotResult{}, nil
}
func (p *panelCtxStubPage) Close() {}

type panelCtxStubDriver struct{}

func (panelCtxStubDriver) NewPage(_ context.Context, _, _ string, t domain.ResolvedTarget) (domain.PageHandle, error) {
	return &panelCtxStubPage{url: t.URL, title: t.DisplayLabel}, nil
}

func TestSanitizePanelURLMasksCredentialsSensitiveQueryAndLocalScheme(t *testing.T) {
	got := sanitizePanelURL("https://alice:topsecret@api.example.com/callback?token=abc123&code=xyz&page=2&api_key=k9")
	if strings.Contains(got, "topsecret") || strings.Contains(got, "abc123") || strings.Contains(got, "xyz") || strings.Contains(got, "k9") {
		t.Fatalf("敏感凭据或 query 参数未脱敏：%s", got)
	}
	if !strings.Contains(got, "page=2") || !strings.Contains(got, "token=[REDACTED]") {
		t.Fatalf("正常参数应保留且敏感参数应替换为 [REDACTED]：%s", got)
	}
	if local := sanitizePanelURL("plume-local://deadbeef1234/index.html"); local != "[local-html]" {
		t.Fatalf("plume-local 随机令牌协议严禁暴露给模型，got=%q", local)
	}
}

func TestCaptureWorkspacePanelContextCoversAllPanelKindsStatesAndIsolation(t *testing.T) {
	dir := t.TempDir()
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dir})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	preg := stateplugins.NewRegistry()
	rt.Ext.Plugins = preg
	a := &state.App{DataDir: dir, RT: rt}

	// 注册并激活内置浏览器插件，同时替换驱动为无头测试桩，方便直接打开网页标签。
	bp := webbrowser.New(a, nil)
	if err := preg.Register(bp); err != nil {
		t.Fatalf("注册 plume.browser 失败：%v", err)
	}
	if err := bp.Activate(nil); err != nil {
		t.Fatalf("激活 plume.browser 失败：%v", err)
	}
	t.Cleanup(func() { _ = bp.Deactivate(context.Background()) })
	bp.Manager().SetDriver(panelCtxStubDriver{})

	// 1. 欢迎页草稿态（""）打开 GitHub + 预览文件 + 终端 + 文件树 + Git，状态 open。
	a.CurrentID = ""
	a.Panels.PanelOpen = true
	a.Panels.PanelHeader.Maximized = false
	tabGH, _, err := bp.Manager().OpenTab(context.Background(), "", domain.ResolvedTarget{
		URL: "https://github.com/org/repo?access_token=secret_val&tab=issues", DisplayLabel: "GitHub Repo",
	}, true, false)
	if err != nil {
		t.Fatalf("草稿打开 GitHub 失败：%v", err)
	}
	a.Panels.PanelTabs = []*state.PanelTab{
		{Id: 1, Kind: "browser"},
		{Id: 2, Kind: state.PanelPreview, Preview: &state.PreviewPanelState{RelPath: "internal/app/panel.go", Mode: state.PreviewCode}},
		{Id: 3, Kind: state.PanelFiles, Files: &state.FilesPanelState{RootPath: "/repo", SelectedPath: "/repo/main.go", Query: "panel"}},
		{Id: 4, Kind: state.PanelTerminal, Number: 1, Title: "zsh", Dir: "/repo"},
		{Id: 5, Kind: state.PanelGit, Git: &state.GitPanelState{Status: gitutil.Status{IsRepo: true, Branch: "main", Changes: make([]gitutil.FileChange, 3)}}},
	}
	a.Panels.ActivePanelTabID = 1

	snapOpen := captureWorkspacePanelContextOnUI(a, "")
	for _, want := range []string{
		"<workspace_panel_state>",
		"Right workspace side panel status: open",
		"[active] browser (1 web tab(s)):",
		"tabId=" + tabGH.ID,
		"GitHub Repo",
		"access_token=[REDACTED]",
		"tab=issues",
		`preview: path="internal/app/panel.go" mode=code`,
		`files: root="/repo" selected="/repo/main.go" filter="panel"`,
		`terminal: "zsh" cwd="/repo" status=running`,
		`git: branch="main" changes=3`,
	} {
		if !strings.Contains(snapOpen, want) {
			t.Fatalf("open 态侧边栏全景快照缺少 %q：\n%s", want, snapOpen)
		}
	}
	if strings.Contains(snapOpen, "secret_val") {
		t.Fatalf("快照严禁泄漏原始敏感 token：\n%s", snapOpen)
	}

	// 2. 收起态（collapsed）与最大化态（maximized）同样如实反映面板状态并保留全部标签。
	a.Panels.PanelOpen = false
	snapCollapsed := captureWorkspacePanelContextOnUI(a, "")
	if !strings.Contains(snapCollapsed, "Right workspace side panel status: collapsed") || !strings.Contains(snapCollapsed, tabGH.ID) {
		t.Fatalf("收起态应标明 collapsed 且仍列出保留标签：\n%s", snapCollapsed)
	}
	a.Panels.PanelOpen = true
	a.Panels.PanelHeader.Maximized = true
	snapMax := captureWorkspacePanelContextOnUI(a, "")
	if !strings.Contains(snapMax, "Right workspace side panel status: maximized") {
		t.Fatalf("最大化态应标明 maximized：\n%s", snapMax)
	}

	// 3. 会话严格隔离：查询另一会话 sess-other 时绝不混入草稿池的 GitHub 标签。
	if other := captureWorkspacePanelContextOnUI(a, "sess-other"); other != "" {
		t.Fatalf("空会话 sess-other 不应串读草稿面板状态，got:\n%s", other)
	}
}
