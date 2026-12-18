// wire_desktop_chat.go 在壳层装配 chat 垂直业务域的局部 Host 结构体与运行态增量通知。
package shell

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	chatfilelink "plume/internal/app/chat/filelink"
	chatmd "plume/internal/app/chat/markdown"
	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chatrun "plume/internal/app/chat/running"
	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	deskbridge "plume/internal/app/desktop/bridge"
	deskmedia "plume/internal/app/desktop/media"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskwin "plume/internal/app/desktop/windows"
	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	panelterminal "plume/internal/app/panel/terminal"
	setdialog "plume/internal/app/settings/dialog"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"plume/internal/app/shell/pluginops/actions"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
)

func (a *app) wireChatHosts() {
	s := &a.App
	notifyPopout := bind0H(s, &a.desktop.windows, deskwin.NotifyPopoutWindowsWithHost)
	openFilePreview := bind1H(s, &a.panels.preview, panelpreview.OpenFilePreview)
	openFilePreviewAtLine := bind2H(s, &a.panels.preview, panelpreview.OpenFilePreviewAtLine)
	mediaThumb := bind2R2(s, deskmedia.MediaThumbBitmapState)
	hasModalBackdrop := bind0HR(s, &a.desktop.bridge, deskbridge.HasModalBackdropOpen)
	resolvePlanApproval := bind2H(s, &a.turnHost, turnhost.ResolvePlanApproval)
	openPlanPanel := func(sid, reqID, title, filePath, md string) {
		turnhost.OpenPlanPanel(s, a.panelCtrl, &a.panels.plan, sid, reqID, title, filePath, md)
	}
	paneSID := func(cp *state.ChatPane) string {
		if cp != nil && cp.SessionID != "" {
			return cp.SessionID
		}
		return s.ActiveSessionID()
	}

	a.chat.filelink = chatfilelink.Host{
		IsPluginEnabled: a.actions.IsPluginEnabled, NotifyPopoutWindows: notifyPopout,
		OpenFilePreviewAtLine: openFilePreviewAtLine, OpenURL: a.actions.OpenURL,
		PreviewRelPath: bind1R(s, panelpreview.PreviewRelPath),
	}
	s.ProjectModelOverrideFor = func(cwd string) state.ProjectModelOverride {
		cfg := sidebarproj.EffectiveProjectConfigFor(s, cwd).Effective
		return state.ProjectModelOverride{
			DefaultModel: cfg.DefaultModel, Thinking: cfg.Thinking,
			FavoriteModels: cfg.FavoriteModels, HasFavoriteModels: cfg.HasFavoriteModels,
		}
	}
	a.chat.modelmenu = chatmodelmenu.Host{
		SaveSelection: a.sessions.SaveSelection, Resend: a.turns.ExecuteModelResend,
		OpenProviderSettings: bind0H(s, &a.settings.dialog, setdialog.OpenProviderSettings),
	}
	a.chat.markdown = chatmd.Host{
		FileLink: &a.chat.filelink, IsPluginEnabled: a.actions.IsPluginEnabled,
		MatchCodeBlock:            func(req stateplugins.CodeBlockReq) bool { return a.extUI != nil && a.extUI.MatchCodeBlock(req) },
		BuildCodeBlock:            func(req stateplugins.CodeBlockReq) bool { return a.extUI != nil && a.extUI.BuildCodeBlock(req) },
		DismissChoiceCard:         bind2(s, turnhost.DismissChoiceCard),
		OpenFilePreviewAtLine:     openFilePreviewAtLine,
		OnPluginCodeBlockRendered: a.actions.RecordVisiblePluginCodeBlock,
		OpenMarkdownImageLightbox: func(sid, paneID, cwd string, msgID int, clickedDest, clickedAlt string) {
			deskmedia.OpenMarkdownImageLightbox(s, sid, paneID, cwd, msgID, clickedDest, clickedAlt)
		},
		OpenDocumentMarkdownImageLightbox: bind4(s, deskoverlays.OpenDocumentMarkdownImageLightbox),
		OpenSingleMarkdownImageLightbox:   bind3(s, deskoverlays.OpenSingleMarkdownImageLightbox),
		OpenURL:                           a.actions.OpenURL, RecordNativeUIDiagnostic: s.RecordNativeUIDiagnostic,
		RunCommandInTerminal: bind1H(s, &a.panels.terminal, panelterminal.RunCommandInTerminal),
		SaveNativeUIState:    bind3(s, turnhost.SaveNativeUIState),
		SendChoiceCardMessage: func(sid, cardKey, text string) {
			turnhost.SendChoiceCardMessageFor(s, &a.turnHost, cmp.Or(sid, s.ActiveSessionID()), cardKey, text)
		},
		SendNativeUIMessage: func(sid, key, disp, model string) bool {
			return turnhost.SendNativeUIMessage(s, &a.turnHost, sid, key, disp, model)
		},
	}
	a.chat.cards = chattranscript.CardsHost{
		BuildMarkdown:  bind3H(s, &a.chat.markdown, chatmd.BuildDocumentMarkdown),
		CarryOnSession: a.turns.CarryOnSession, ContinueCurrent: a.turns.ContinueCurrent,
		ContinueSession: a.turns.ContinueSession, MediaThumbBitmapState: mediaThumb,
		MediaInlineThumbBitmapState: func(p, d, mt string, maxSide int) (ui.ImageSource, bool) {
			return deskmedia.MediaInlineThumbBitmapState(s, p, d, mt, maxSide)
		},
		OpenFilePreview: openFilePreview, OpenPlanPanel: openPlanPanel,
		OpenReviewPanel: func(sid, cwd, turnKey, title, singleFile string, sum filechanges.Summary) {
			panelpreview.OpenReviewPanel(s, &a.panels.preview, sid, cwd, turnKey, title, singleFile, sum)
		},
		SyncDeliveryReviewSummary: func(sid, turnKey string, sum filechanges.Summary, undoing bool) {
			turnhost.SyncDeliveryReviewSummary(s, &a.panels.preview, sid, turnKey, sum, undoing)
		},
		OpenSession: a.sessions.OpenSession, PlumeEditorTheme: bind2R(s, chatmd.PlumeEditorTheme),
		RequestDeliveryUndo: func(sid, cwd, turnKey, singlePath string, changeIDs []string) {
			turnhost.RequestDeliveryUndo(s, sid, cwd, turnKey, singlePath, changeIDs)
		},
		ResolvePlanApproval: resolvePlanApproval, RetryTurnFromTodo: s.RequestRetryConfirmation,
		StopCurrent: a.turns.StopCurrent, StopSession: a.turns.StopSession,
		MatchToolCard:    func(req stateplugins.ToolCardReq) bool { return a.extUI.MatchToolCard(req) },
		BuildToolCard:    func(m locales.Messages, req stateplugins.ToolCardReq) { a.extUI.BuildToolCard(m, req) },
		MatchDeliveryRow: func(req stateplugins.DeliveryRowReq) bool { return a.extUI.MatchDeliveryRow(req) },
		BuildDeliveryRow: func(m locales.Messages, req stateplugins.DeliveryRowReq) { a.extUI.BuildDeliveryRow(m, req) },
	}
	a.chat.tools = chattools.Host{
		Markdown: &a.chat.markdown, BuildThinkingBlock: bind3H(s, &a.chat.transcript, chattranscript.BuildThinkingBlock),
		EffectivePermission: a.turns.EffectivePermissionFor, HasAnyOverlayOpen: a.hasAnyOverlayOpen,
		HasModalBackdropOpen: hasModalBackdrop, OpenBrowserPanel: a.web.OpenBrowserPanel,
		OpenFilePreview: openFilePreview, OpenPlanPanel: openPlanPanel, OpenSession: a.sessions.OpenSession,
		OpenTasksPanel:          bind1H(s, &a.panels.frame, panelframe.OpenTasksPanel),
		OpenURL:                 a.actions.OpenURL,
		PanelFocusWithin:        bind0HR(s, &a.panels.frame, panelframe.PanelFocusWithin),
		RefreshProjectConfigFor: bind1H(s, &a.sidebar.projects, sidebarproj.RefreshProjectConfigFor),
		ResolveAskUser:          bind2H(s, &a.turnHost, turnhost.ResolveAskUser),
		ResolvePlanApproval:     resolvePlanApproval, SessionTitleByID: a.sessions.SessionTitleByID,
		MatchRequestCard:   func(req stateplugins.RequestCardReq) bool { return a.extUI.MatchRequestCard(req) },
		BuildRequestCard:   func(req stateplugins.RequestCardReq) bool { return a.extUI.BuildRequestCard(req) },
		CleanupRequestCard: func(id string) { a.extUI.CleanupRequestCard(id) },
	}
	a.chat.running = chatrun.Host{
		ModelMenu:          &a.chat.modelmenu,
		BuildComposer:      bind1H(s, &a.chat.composer, chatcomposer.BuildComposer),
		HasWelcomeLine:     func() bool { return a.extUI.HasWelcomeLine() },
		CurrentWelcomeLine: func(locale string) (string, bool) { return a.extUI.CurrentWelcomeLine(locale) },
		RefreshWelcomeLine: func(ctx context.Context, locale string) { a.extUI.RefreshWelcomeLine(ctx, locale) },
	}
	a.chat.composer = a.buildComposerHost(notifyPopout, openFilePreview, mediaThumb, paneSID)
	a.chat.transcript = chattranscript.Host{
		FocusPane: a.sessions.FocusPane, Composer: &a.chat.composer, Markdown: &a.chat.markdown,
		Running: &a.chat.running, Tools: &a.chat.tools, Cards: &a.chat.cards,
		AddQuote: a.sessions.AddQuote, BuildBackdropLayer: bind1H(s, &a.appearanceHost, appearancehost.BuildBackdropLayer),
		SyncSessionWindowDraft: bind1(s, deskwin.SyncSessionWindowDraftByID),
		HasModalBackdropOpen:   hasModalBackdrop, HasAnyOverlayOpen: a.hasAnyOverlayOpen,
		AttachFilePaths:      a.sessions.AttachFilePathsFor,
		BuildEnvironmentCard: bind2H(s, &a.desktop.overlays, deskoverlays.BuildEnvironmentCard),
		OpenSession:          a.sessions.OpenSession, ContinueSession: a.turns.ContinueSession, ContinueCurrent: a.turns.ContinueCurrent,
		RetryLastTurnFor: func(sid string) { sessionops.RetryLastTurnFor(s, sid, a.turns.TruncateAndRunTurn) },
		RequestRevertMessage: func(cp *state.ChatPane, msg *state.ChatMessage, isLastUser bool) {
			turnhost.RequestRevertWithFilesFor(s, paneSID(cp), msg, isLastUser, func(sid string, m *state.ChatMessage, last bool) {
				sessionops.RequestRevertMessageSimpleFor(s, sid, m, last, func() { sessionops.ConfirmRevertMessage(s) })
			})
		},
		BeginInlineEdit: func(cp *state.ChatPane, msg *state.ChatMessage) { sessionops.BeginInlineEditFor(s, paneSID(cp), msg) },
		ForkAtMessage: func(cp *state.ChatPane, msg *state.ChatMessage) {
			sessionops.ForkAtMessageFor(s, paneSID(cp), msg, a.sessions.OpenSession, a.sessions.ReloadSessions)
		},
		OpenHookRunsModal: bind1(s, turnhost.OpenHookRunsModal), OpenMemoryPreview: bind2(s, turnhost.OpenMemoryFilePreview),
		MediaThumbBitmapState: mediaThumb,
		SubmitInlineEdit: func(cp *state.ChatPane, msg *state.ChatMessage) {
			sessionops.SubmitInlineEditFor(s, paneSID(cp), msg, func(app *state.App, sid string, m *state.ChatMessage, edited string, fb sessionops.TruncateAndRunFn) {
				turnhost.RequestEditResendWithFilesFor(app, &a.turnHost, sid, m, edited, fb)
			}, a.turns.TruncateAndRunTurn)
		},
		CancelInlineEdit:   sessionops.CancelInlineEdit,
		StopSessionSteward: bind1H(s, &a.sidebar.sessions, sidebarsess.StopSessionSteward),
		StopSteward:        a.steward.Stop,
		SyncVisiblePluginCards: func(paneID, sessionID string, visible chattranscript.VisiblePluginCards) {
			a.actions.SyncVisiblePluginCards(paneID, sessionID, actions.VisibleCards{
				CallIDs:             visible.CallIDs,
				DeliverySeqs:        visible.DeliverySeqs,
				ConversationCardIDs: visible.ConversationCardIDs,
			})
		},
		TaskProjection:  a.collab.TaskProjection(),
		SelectedTaskID:  a.collab.SelectedSubagentTaskID,
		OnOpenTask:      a.collab.OpenSubagentTask,
		OnStopTask:      a.collab.StopSubagentTask,
		PluginSlotsHost: a.chatTranscriptPluginSlots(),
	}
	a.sessions.ChatComposer, a.turns.ChatComposer, a.turns.TurnHost = &a.chat.composer, &a.chat.composer, &a.turnHost
}

func (a *app) buildComposerHost(
	notifyPopout func(), openFilePreview func(string),
	mediaThumb func(string, int) (*ui.Bitmap, bool), paneSID func(*state.ChatPane) string,
) chatcomposer.Host {
	s := &a.App
	return chatcomposer.Host{
		ChromeHost: chatcomposer.ChromeHost{
			ModelMenu: &a.chat.modelmenu, Running: &a.chat.running, Tools: &a.chat.tools, Cards: &a.chat.cards,
			BuildSetupStatusBar:       bind0(s, setdialog.BuildSetupStatusBar),
			BuildComposerExtWidgets:   bind0H(s, &a.turnHost, turnhost.BuildComposerExtWidgets),
			BuildComposerWorkspaceBar: bind0H(s, &a.sidebar.projects, sidebarproj.BuildComposerWorkspaceBar),
			EffectivePermissionLabelFor: func(m locales.Messages, cwd string) string {
				eff, _, _ := a.turns.EffectivePermissionFor(cwd)
				return chattools.PermissionModeLabelFor(m, eff)
			},
			OpenCommandsSettings:   bind0H(s, &a.settings.dialog, setdialog.OpenCommandsSettings),
			SelectSettingsProvider: bind1(s, setproviders.SelectSettingsProvider),
		},
		MediaHost: chatcomposer.MediaHost{
			AddAttachmentsFromDialog: a.sessions.AddAttachmentsFromDialogFor,
			TryPasteClipboardImage:   a.sessions.TryPasteClipboardImageFor,
			RemoveQuote:              a.sessions.RemoveQuote, MediaThumbBitmapState: mediaThumb,
			OpenFilePreview: openFilePreview,
			CopyImageToClipboard: func(relPath string) error {
				c := currentUIContext()
				if c == nil {
					return errors.New("clipboard unavailable")
				}
				return deskmedia.CopyMediaImageToClipboard(s, c.Clipboard(), relPath)
			},
			BuildMessageClipboardData: func(spoken string, images []llm.Content, fileRefs []llm.FileAttachment, rawText string, msgs locales.Messages) (transfer.Data, bool) {
				return deskmedia.BuildMessageClipboardData(s, spoken, images, fileRefs, rawText, msgs)
			},
			CurrentScopeRoots: func() []string {
				scope := sidebarproj.CurrentScope(s)
				roots := make([]string, 0, 1+len(scope.ExtraRoots))
				for _, p := range append([]string{scope.CWD}, scope.ExtraRoots...) {
					if p != "" && !slices.Contains(roots, p) {
						roots = append(roots, p)
					}
				}
				return roots
			},
			EngineSlashCommands: a.actions.Commands().EngineSlashCommands,
		},
		SessionSyncHost: chatcomposer.SessionSyncHost{
			FocusPane: a.sessions.FocusPane, NotifyPopoutWindows: notifyPopout,
			ShowSession: a.sessions.ShowSession, OpenSession: a.sessions.OpenSession,
			DiscardDraft:             a.sessions.DiscardDraft,
			SyncSessionWindowDraft:   bind1(s, deskwin.SyncSessionWindowDraftByID),
			PushDraftToSessionWindow: bind2(s, deskwin.PushDraftToSessionWindow),
			TogglePlanMode:           func(cp *state.ChatPane) { turnhost.TogglePlanModeFor(s, paneSID(cp)) },
			HandleGlobalKey:          a.handleRichInputConflictShortcut,
		},
		TurnQueueHost: chatcomposer.TurnQueueHost{
			SubmitComposer:                a.turns.SubmitComposer,
			SubmitPopoutComposer:          bind4H(s, &a.desktop.windows, deskwin.SubmitPopoutComposer),
			SendMessageToViewWithDelivery: a.turns.SendMessageToViewWithDelivery,
			StopCurrent:                   a.turns.StopCurrent, StopSession: a.turns.StopSession,
			MoveQueueItem: a.turns.MoveQueueItem, PromoteQueueItemToSteer: a.turns.PromoteQueueItemToSteer,
			SendQueueItemNow: a.turns.SendQueueItemNow, RemoveQueueItem: a.turns.RemoveQueueItem, EditQueueItem: a.turns.EditQueueItem,
		},
		PluginSlotsHost: a.chatComposerPluginSlots(),
	}
}

func (a *app) onAssistantDelta(sessionID, delta string) {
	a.publishAssistantDelta(sessionID, delta)
}

func (a *app) onActiveSessionChanged(sessionID string) {
	if a.pluginUIMgr != nil {
		a.pluginUIMgr.NotifySessionChanged(sessionID)
	}
}

func currentUIContext() (c *ui.Context) {
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	return ui.Current()
}
