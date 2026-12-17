// panel_context_test.go 回归验证主线程侧边栏全景上下文采样（open/collapsed/maximized、多面板类型、
// 浏览器多标签与敏感 query 脱敏、会话严格隔离、草稿态首轮采样及独立弹出窗）。
package turnctl

import (
	"strings"
	"testing"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/core/session"
)

func TestSanitizePanelURLMasksCredentialsSensitiveQueryAndLocalScheme(t *testing.T) {
	got := sanitizePanelURL("https://alice:topsecret@api.example.com/callback?token=abc123&code=xyz&page=2&api_key=k9#access_token=fragsecret&section=2")
	for _, leak := range []string{"topsecret", "abc123", "xyz", "k9", "fragsecret"} {
		if strings.Contains(got, leak) {
			t.Fatalf("敏感凭据、query 或 fragment 参数未脱敏（残留 %q）：%s", leak, got)
		}
	}
	for _, want := range []string{"page=2", "token=[REDACTED]", "access_token=[REDACTED]", "section=2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("正常参数应保留且敏感参数应替换为 [REDACTED]（缺少 %q）：%s", want, got)
		}
	}
	if anchor := sanitizePanelURL("https://docs.example.com/guide#overview"); anchor != "https://docs.example.com/guide#overview" {
		t.Fatalf("普通 fragment 锚点应保留原文，got=%q", anchor)
	}
	if local := sanitizePanelURL("plume-local://deadbeef1234/index.html"); local != "[local-html]" {
		t.Fatalf("plume-local 随机令牌协议严禁暴露给模型，got=%q", local)
	}
	if fileURL := sanitizePanelURL("file:///private/demo/secret-dir/report.html"); fileURL != "local:report.html" || strings.Contains(fileURL, "secret-dir") {
		t.Fatalf("file:// 本地私有路径须收敛为文件名且不得泄漏目录，got=%q", fileURL)
	}
	if emptyFile := sanitizePanelURL("file:///"); emptyFile != "[local-file]" {
		t.Fatalf("无文件名的 file:// 地址应返回 [local-file]，got=%q", emptyFile)
	}
}

func TestCaptureWorkspacePanelContextCoversAllPanelKindsStatesAndIsolation(t *testing.T) {
	a := &state.App{CurrentID: ""}
	ctrl := New(a, nil)

	panelOpen := true
	panelMax := false
	draftWebTabs := []turnhost.BrowserPanelTabSnapshot{
		{
			TabID:  "tab-docs-1",
			Title:  "Alpha Docs",
			URL:    "https://docs.example.com/alpha?page=1",
			Active: false,
		},
		{
			TabID:  "tab-gh-2",
			Title:  "Example Repo",
			URL:    "https://repo.example.com/org/app?access_token=secret_val&tab=issues",
			Active: true,
		},
	}
	draftPanelTabs := []turnhost.WorkspacePanelTabSnapshot{
		{ID: 1, Kind: state.PanelTabKind(canonicalBrowserPanelKind), Active: true},
		{ID: 2, Kind: state.PanelPreview, PreviewPath: "internal/app/panel.go", PreviewMode: "code"},
		{ID: 3, Kind: state.PanelFiles, FilesRoot: "/repo", FilesSelected: "/repo/main.go", FilesQuery: "panel"},
		{ID: 4, Kind: state.PanelTerminal, Title: "zsh", TerminalCWD: "/repo", TerminalState: "running"},
		{ID: 5, Kind: state.PanelGit, GitBranch: "main", GitChanges: 3},
	}
	var draftPopouts []turnhost.WorkspacePanelTabSnapshot

	ctrl.SnapshotWorkspacePanelState = func(sessionID string) turnhost.WorkspacePanelStateSnapshot {
		if sessionID != "" {
			return turnhost.WorkspacePanelStateSnapshot{}
		}
		return turnhost.WorkspacePanelStateSnapshot{
			Open:       panelOpen,
			Maximized:  panelMax,
			Tabs:       draftPanelTabs,
			PopoutTabs: draftPopouts,
		}
	}
	ctrl.SnapshotBrowserPanelContext = func(sessionID string) []turnhost.BrowserPanelTabSnapshot {
		if sessionID != "" {
			return nil
		}
		return draftWebTabs
	}

	// 1. 欢迎页草稿态（""）打开两张网页（选中第二张）+ 预览文件 + 终端 + 文件树 + Git，状态 open。
	snapOpen := ctrl.captureWorkspacePanelContextOnUI(a, "")
	for _, want := range []string{
		"<workspace_panel_state>",
		"Right workspace side panel status: open",
		"[active] browser (2 web tab(s)):",
		`tabId=tab-docs-1 "Alpha Docs" https://docs.example.com/alpha?page=1`,
		`tabId=tab-gh-2 [active] "Example Repo"`,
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

	// 2. 切换活动网页标签到第一张后，仅第一张标 [active]，第二张不再标 [active]。
	draftWebTabs[0].Active = true
	draftWebTabs[1].Active = false
	snapSwitched := ctrl.captureWorkspacePanelContextOnUI(a, "")
	if !strings.Contains(snapSwitched, `tabId=tab-docs-1 [active] "Alpha Docs"`) ||
		strings.Contains(snapSwitched, `tabId=tab-gh-2 [active]`) {
		t.Fatalf("切换活动页后 [active] 标记未同步更新：\n%s", snapSwitched)
	}

	// 3. 关闭所有网页标签后不沿用旧页，浏览器标签显示空态。
	draftWebTabs = nil
	snapEmptyBrowser := ctrl.captureWorkspacePanelContextOnUI(a, "")
	if !strings.Contains(snapEmptyBrowser, "[active] browser (no web tabs open)") ||
		strings.Contains(snapEmptyBrowser, "tab-docs-1") || strings.Contains(snapEmptyBrowser, "tab-gh-2") {
		t.Fatalf("关闭全部网页后空态不得沿用旧页：\n%s", snapEmptyBrowser)
	}

	// 4. 收起态（collapsed）、最大化态（maximized）与独立弹出面板窗（popout）如实反映。
	draftWebTabs = []turnhost.BrowserPanelTabSnapshot{{
		TabID: "tab-pop-1", Title: "Popout Page", URL: "https://pop.example.com/view", Active: true,
	}}
	panelOpen = false
	snapCollapsed := ctrl.captureWorkspacePanelContextOnUI(a, "")
	if !strings.Contains(snapCollapsed, "Right workspace side panel status: collapsed") || !strings.Contains(snapCollapsed, "tab-pop-1") {
		t.Fatalf("收起态应标明 collapsed 且仍列出保留标签：\n%s", snapCollapsed)
	}
	panelOpen = true
	panelMax = true
	draftPanelTabs = nil
	draftPopouts = []turnhost.WorkspacePanelTabSnapshot{{ID: 9, Kind: state.PanelTabKind(canonicalBrowserPanelKind)}}
	snapMax := ctrl.captureWorkspacePanelContextOnUI(a, "")
	if !strings.Contains(snapMax, "Right workspace side panel status: maximized") ||
		!strings.Contains(snapMax, "[popout] browser (1 web tab(s)):") ||
		!strings.Contains(snapMax, "tab-pop-1") {
		t.Fatalf("最大化与弹出面板窗应标明 maximized 与 [popout]：\n%s", snapMax)
	}

	// 5. 会话严格隔离：查询另一会话 sess-other 时绝不混入草稿池状态。
	if other := ctrl.captureWorkspacePanelContextOnUI(a, "sess-other"); other != "" {
		t.Fatalf("空会话 sess-other 不应串读草稿面板状态，got:\n%s", other)
	}
}

func TestAdoptDraftMigratesPanelEvenWhenSwitchedAway(t *testing.T) {
	ctrl, a, _ := newTestTurnController(t)
	draftView := &state.SessionView{Id: ""}
	a.Draft = draftView
	a.Views["sess-other"] = &state.SessionView{Id: "sess-other"}
	a.CurrentID = "sess-other"
	a.ActivePane().SessionID = "sess-other"

	adoptedSID := ""
	ctrl.AdoptDraftPanel = func(newSessionID string) {
		adoptedSID = newSessionID
	}

	ok := ctrl.AdoptDraft(draftView, session.Summary{ID: "sess-promoted", Title: "新会话"})
	if !ok {
		t.Fatal("AdoptDraft 应成功接纳未弃置草稿视图")
	}
	if adoptedSID != "sess-promoted" {
		t.Fatalf("草稿建库期间主窗已切走时，仍须调用 AdoptDraftPanel 过继草稿面板与浏览器池，got=%q", adoptedSID)
	}
	if a.CurrentID != "sess-other" || a.ActivePane().SessionID != "sess-other" {
		t.Fatalf("后台草稿过继不得抢夺已切走的主窗焦点，cur=%q pane=%q", a.CurrentID, a.ActivePane().SessionID)
	}
}
