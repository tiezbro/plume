// panel_context_test.go 回归验证主线程侧边栏全景上下文采样（open/collapsed/maximized、多面板类型、
// 浏览器多标签与敏感 query 脱敏、会话严格隔离、草稿态首轮采样及独立弹出窗）。
package turnctl

import (
	"strings"
	"testing"

	"plume/internal/app/state"
)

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
	a := &state.App{CurrentID: ""}
	ctrl := New(a, nil)

	panelOpen := true
	panelMax := false
	draftWebTabs := []BrowserPanelTabSnapshot{{
		TabID:  "tab-gh-1",
		Title:  "GitHub Repo",
		URL:    "https://github.com/org/repo?access_token=secret_val&tab=issues",
		Active: true,
	}}
	draftPanelTabs := []WorkspacePanelTabSnapshot{
		{ID: 1, Kind: state.PanelTabKind(canonicalBrowserPanelKind), Active: true},
		{ID: 2, Kind: state.PanelPreview, PreviewPath: "internal/app/panel.go", PreviewMode: "code"},
		{ID: 3, Kind: state.PanelFiles, FilesRoot: "/repo", FilesSelected: "/repo/main.go", FilesQuery: "panel"},
		{ID: 4, Kind: state.PanelTerminal, Title: "zsh", TerminalCWD: "/repo", TerminalState: "running"},
		{ID: 5, Kind: state.PanelGit, GitBranch: "main", GitChanges: 3},
	}

	ctrl.SnapshotWorkspacePanelState = func(sessionID string) WorkspacePanelStateSnapshot {
		if sessionID != "" {
			return WorkspacePanelStateSnapshot{}
		}
		return WorkspacePanelStateSnapshot{
			Open:      panelOpen,
			Maximized: panelMax,
			Tabs:      draftPanelTabs,
		}
	}
	ctrl.SnapshotBrowserPanelContext = func(sessionID string) []BrowserPanelTabSnapshot {
		if sessionID != "" {
			return nil
		}
		return draftWebTabs
	}

	// 1. 欢迎页草稿态（""）打开 GitHub + 预览文件 + 终端 + 文件树 + Git，状态 open。
	snapOpen := ctrl.captureWorkspacePanelContextOnUI(a, "")
	for _, want := range []string{
		"<workspace_panel_state>",
		"Right workspace side panel status: open",
		"[active] browser (1 web tab(s)):",
		"tabId=tab-gh-1",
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
	panelOpen = false
	snapCollapsed := ctrl.captureWorkspacePanelContextOnUI(a, "")
	if !strings.Contains(snapCollapsed, "Right workspace side panel status: collapsed") || !strings.Contains(snapCollapsed, "tab-gh-1") {
		t.Fatalf("收起态应标明 collapsed 且仍列出保留标签：\n%s", snapCollapsed)
	}
	panelOpen = true
	panelMax = true
	snapMax := ctrl.captureWorkspacePanelContextOnUI(a, "")
	if !strings.Contains(snapMax, "Right workspace side panel status: maximized") {
		t.Fatalf("最大化态应标明 maximized：\n%s", snapMax)
	}

	// 3. 会话严格隔离：查询另一会话 sess-other 时绝不混入草稿池的 GitHub 标签。
	if other := ctrl.captureWorkspacePanelContextOnUI(a, "sess-other"); other != "" {
		t.Fatalf("空会话 sess-other 不应串读草稿面板状态，got:\n%s", other)
	}
}
