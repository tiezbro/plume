// wire_panel.go 在壳层装配右侧面板垂直业务域（files/preview/git/plan/terminal/frame）的局部 Host 结构体与计划面板回调。
package shell

import (
	"github.com/egoist/mygo/plugins/terminal"

	chatmd "plume/internal/app/chat/markdown"
	deskbridge "plume/internal/app/desktop/bridge"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	panelgit "plume/internal/app/panel/git"
	panelplan "plume/internal/app/panel/plan"
	panelpreview "plume/internal/app/panel/preview"
	panelterminal "plume/internal/app/panel/terminal"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/turnhost"
	sidebarproj "plume/internal/app/sidebar/projects"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

func (a *app) wirePanelHosts() {
	s := &a.App
	s.Host.HasActiveTerminals = func() bool { return panelterminal.HasAnyLiveTerminal(&a.panels.terminal) }
	notifyPopout := func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) }
	editorTheme, replyMdTheme := bind2R(s, chatmd.PlumeEditorTheme), bind1R(s, chatmd.PreviewMarkdownTheme)
	docMdTheme := bind1R(s, chatmd.DocumentMarkdownTheme)
	openPreview := func(path string) { panelpreview.OpenFilePreview(s, &a.panels.preview, path) }
	openPreviewLine := func(path string, line int) { panelpreview.OpenFilePreviewAtLine(s, &a.panels.preview, path, line) }
	docMdOpts := bind4H(s, &a.chat.markdown, chatmd.ConfigureDocumentMarkdownOptions)

	a.panels.files = panelfiles.Host{
		CurrentScope:         bind0R(s, sidebarproj.CurrentScope),
		PromoteChatWorkspace: func(sid, dir string) { sidebarproj.PromoteChatWorkspace(s, &a.sidebar.projects, sid, dir) },
		RefreshGitStatusFor:  bind2(s, sidebarproj.RefreshGitStatusFor),
		NotifyPopoutWindows:  notifyPopout,
	}
	a.panels.preview = panelpreview.Host{
		ConfigureDocumentMarkdownOptions: docMdOpts,
		OpenURL:                          a.actions.OpenURL,
		PlumeEditorTheme:                 editorTheme,
		ReplyMarkdownTheme:               replyMdTheme,
		RequestDeliveryUndo:              func(sid, cwd, tk, sp string, ids []string) { turnhost.RequestDeliveryUndo(s, sid, cwd, tk, sp, ids) },
		NotifyPopoutWindows:              notifyPopout,
		MatchDocumentViewer: func(req stateplugins.DocumentViewerReq) bool {
			return a.extUI != nil && a.extUI.MatchDocumentViewer(req)
		},
		BuildDocumentViewer: func(req stateplugins.DocumentViewerReq) bool {
			return a.extUI != nil && a.extUI.BuildDocumentViewer(req)
		},
		CleanupDocumentViewer: func(viewerID string) {
			if a.extUI != nil {
				a.extUI.CleanupDocumentViewer(viewerID)
			}
		},
	}
	a.panels.git = panelgit.Host{
		AppendComposerPrompt:        a.sessions.AppendComposerPrompt,
		CreateAndSwitchGitBranch:    func(cwd, target string) { sidebarproj.CreateAndSwitchGitBranch(s, &a.sidebar.projects, cwd, target) },
		CreateTurnModel:             bind1R(s, setproviders.CreateTurnModel),
		LoadBranchesFor:             func(cwd string) { sidebarproj.LoadBranchesFor(s, &a.sidebar.projects, cwd) },
		PlumeEditorTheme:            editorTheme,
		RefreshGitStatusFor:         bind2(s, sidebarproj.RefreshGitStatusFor),
		ResolveComposerModelPricing: bind1HR(s, &a.settings.providers, setproviders.ResolveComposerModelPricing),
		RunOneshotText:              a.turns.RunOneshotText,
		SendDiffCommentsToAgent: func(sessionID, prompt string, fromPopout bool) {
			if fromPopout && s.Host.FocusMainWindow != nil {
				s.Host.FocusMainWindow()
			}
			_ = a.turns.SendDiffCommentsToSession(sessionID, prompt)
		},
		SwitchGitBranch:     func(cwd, target string) { sidebarproj.SwitchGitBranch(s, &a.sidebar.projects, cwd, target) },
		NotifyPopoutWindows: notifyPopout,
	}
	a.panels.plan = panelplan.Host{
		ConfigureDocumentMarkdownOptions: docMdOpts,
		DocumentMarkdownTheme:            docMdTheme,
		PlumeEditorTheme:                 editorTheme,
		ReplyMarkdownTheme:               replyMdTheme,
		NotifyPopoutWindows:              notifyPopout,
	}
	a.wirePlanPanelCallbacks(&a.panels.plan, openPreview)
	a.panels.terminal = panelterminal.Host{
		NewTerminal:           terminal.New,
		FocusPreviewPanel:     func() { panelpreview.FocusPreviewPanel(s, &a.panels.preview) },
		HasBlockingNavModal:   bind2HR(s, &a.desktop.bridge, deskbridge.HasBlockingNavModal),
		OpenFilePreviewAtLine: openPreviewLine,
		OpenURL:               a.actions.OpenURL,
		ToggleSidebarClean:    bind0(s, deskbridge.ToggleSidebarClean),
		NotifyPopoutWindows:   notifyPopout,
		RunInTerminal: func(req stateplugins.TerminalRunReq, onFallback func(), onError func(error)) bool {
			if a.extUI == nil {
				return false
			}
			return a.extUI.RunInTerminal(req, onFallback, onError)
		},
	}
	a.panels.frame = panelframe.Host{
		Files: &a.panels.files, Git: &a.panels.git, Plan: &a.panels.plan, Preview: &a.panels.preview, Terminal: &a.panels.terminal,
		PluginSlotsHost: a.panelFramePluginSlots(),
		ClosePopoutWindowByTabID: func(tabID int, disposeTab bool) {
			deskwin.ClosePanelWindowByTabID(s, &a.desktop.windows, tabID, disposeTab)
		},
		FocusPopoutWindowByTabID: func(tabID int) bool { return deskwin.FocusPanelWindowByTabID(&a.desktop.windows, tabID) },
		PopoutPanelTab:           func(id int) { deskwin.PopoutPanelTab(s, &a.desktop.windows, id) },
		OnPopoutSessionAdopted:   func(oldSID, newSID string) { deskwin.UpdatePopoutSessionOwner(&a.desktop.windows, oldSID, newSID) },
		SyncStageGeometry:        a.syncStageGeometryForCurrentSession,
		OnPanelTabMountSeq:       a.onPanelTabMountSeq,
		SessionTitleByID:         a.sessions.SessionTitleByID, StopSession: a.turns.StopSession,
		OpenURL: a.actions.OpenURL, OpenFilePreview: openPreview,
		OpenPlanPanel: func(sid, reqID, title, filePath, md string) {
			turnhost.OpenPlanPanel(s, a.panelCtrl, &a.panels.plan, sid, reqID, title, filePath, md)
		},
		OpenImagesLightbox: func(imgs []llm.Content, idx int) { deskoverlays.OpenContentImagesLightbox(s, imgs, idx) },
		OpenPluginMarket: func() {
			s.OpenPluginMarket()
			s.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
		},
		OpenRailPage:            a.actions.OpenRailPage,
		CollectStartPanePlugins: a.actions.CollectStartPanePlugins,
		OpenPullRequest:         a.actions.OpenDevicePullRequestSlot,
		OpenSubagentTask:        a.collab.OpenSubagentTask,
		OpenSideChatSession:     a.collab.OpenSideChatSession,
		OpenSession:             a.sessions.OpenSession,
		OpenPluginSlot:          a.actions.OpenPluginSlot,
		HasModalBackdropOpen:    func() bool { return deskbridge.HasModalBackdropOpen(s, &a.desktop.bridge) },
		AttachFilePaths:         a.sessions.AttachFilePathsFor,
	}
	a.panelCtrl = panelframe.NewController(s, &a.panels.frame)
}

func (a *app) wirePlanPanelCallbacks(h *panelplan.Host, openPreview func(string)) {
	s, carryOn := &a.App, func(sid, p string) {
		if a.turns != nil {
			a.turns.CarryOnSession(sid, p)
		}
	}
	h.OnOpenFile = func(path string) { openPreview(panelplan.ResolveFilePath(s, h, path)) }
	h.OnRetryStep = func(id string) {
		turnhost.TriggerPlanStepAction(s, panelplan.ResolveSessionID(s, h), id, false, carryOn)
	}
	h.OnSkipStep = func(id string) {
		turnhost.TriggerPlanStepAction(s, panelplan.ResolveSessionID(s, h), id, true, carryOn)
	}
	h.OnKeepPlanning = func() { turnhost.TriggerPlanDecision(s, &a.turnHost, panelplan.ResolveSessionID(s, h), false) }
	h.OnApprovePlan = func() { turnhost.TriggerPlanDecision(s, &a.turnHost, panelplan.ResolveSessionID(s, h), true) }
	h.OnOpenTask = a.collab.OpenSubagentTask
	h.OnOpenSubagent = func(id string) { a.collab.OpenSubagentTask(panelplan.ResolveSessionID(s, h), id) }
}
