// wire_desktop_chat.go 在壳层装配 chat 垂直业务域的局部 Host 结构体，分担主装配文件规模。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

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
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/plugin/runtime/extproviders"
)

func (a *app) wireChatHosts() {
	s := &a.App
	notifyPopout := func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) }
	openFilePreview := func(path string) { panelpreview.OpenFilePreview(s, &a.panels.preview, path) }
	openFilePreviewAtLine := func(filePath string, line int) {
		panelpreview.OpenFilePreviewAtLine(s, &a.panels.preview, filePath, line)
	}
	mediaThumb := bind2R2(s, deskmedia.MediaThumbBitmapState)
	hasModalBackdrop := func() bool { return deskbridge.HasModalBackdropOpen(s, &a.desktop.bridge) }
	continueCurrent := a.turns.ContinueCurrent
	continueSession := a.turns.ContinueSession
	reqEditResend := func(app *state.App, sid string, msg *state.ChatMessage, edited string, fb sessionops.TruncateAndRunFn) {
		turnhost.RequestEditResendWithFilesFor(app, &a.turnHost, sid, msg, edited, fb)
	}
	simpleRevertFor := func(sid string, msg *state.ChatMessage, isLastUser bool) {
		sessionops.RequestRevertMessageSimpleFor(s, sid, msg, isLastUser, func() { sessionops.ConfirmRevertMessage(s) })
	}
	paneSID := func(cp *state.ChatPane) string {
		if cp != nil && cp.SessionID != "" {
			return cp.SessionID
		}
		return s.ActiveSessionID()
	}
	reqRevertFor := func(sid string, msg *state.ChatMessage, isLastUser bool) {
		turnhost.RequestRevertWithFilesFor(s, sid, msg, isLastUser, simpleRevertFor)
	}

	a.chat.filelink = chatfilelink.Host{
		IsPluginEnabled:       a.isPluginEnabled,
		NotifyPopoutWindows:   notifyPopout,
		OpenFilePreviewAtLine: openFilePreviewAtLine,
		OpenURL:               a.openURL,
		PreviewRelPath:        bind1R(s, panelpreview.PreviewRelPath),
	}
	s.ProjectModelOverrideFor = func(cwd string) state.ProjectModelOverride {
		cfg := sidebarproj.EffectiveProjectConfigFor(s, cwd).Effective
		return state.ProjectModelOverride{
			DefaultModel: cfg.DefaultModel, Thinking: cfg.Thinking,
			FavoriteModels: cfg.FavoriteModels, HasFavoriteModels: cfg.HasFavoriteModels,
		}
	}
	a.chat.modelmenu = chatmodelmenu.Host{
		SaveSelection:        a.sessions.SaveSelection,
		Resend:               a.turns.ExecuteModelResend,
		OpenProviderSettings: func() { setdialog.OpenProviderSettings(s, &a.settings.dialog) },
	}
	a.chat.markdown = chatmd.Host{
		FileLink:                  &a.chat.filelink,
		IsPluginEnabled:           a.isPluginEnabled,
		MatchCodeBlock:            func(req stateplugins.CodeBlockReq) bool { return a.extUI != nil && a.extUI.MatchCodeBlock(req) },
		BuildCodeBlock:            func(req stateplugins.CodeBlockReq) bool { return a.extUI != nil && a.extUI.BuildCodeBlock(req) },
		DismissChoiceCard:         func(sid, cardKey string) { turnhost.DismissChoiceCard(s, sid, cardKey) },
		OpenFilePreviewAtLine:     openFilePreviewAtLine,
		OnPluginCodeBlockRendered: a.recordVisiblePluginCodeBlock,
		OpenMarkdownImageLightbox: func(sid, paneID, cwd string, msgID int, clickedDest, clickedAlt string) {
			deskmedia.OpenMarkdownImageLightbox(s, sid, paneID, cwd, msgID, clickedDest, clickedAlt)
		},
		OpenDocumentMarkdownImageLightbox: func(root, docText, clickedDest, clickedAlt string) {
			deskoverlays.OpenDocumentMarkdownImageLightbox(s, root, docText, clickedDest, clickedAlt)
		},
		OpenSingleMarkdownImageLightbox: bind3(s, deskoverlays.OpenSingleMarkdownImageLightbox),
		OpenURL:                         a.openURL,
		RecordNativeUIDiagnostic: func(sid, blockKey, message string) {
			s.RecordNativeUIDiagnostic(sid, blockKey, message)
		},
		RunCommandInTerminal: func(raw string) { panelterminal.RunCommandInTerminal(s, &a.panels.terminal, raw) },
		SaveNativeUIState:    bind3(s, turnhost.SaveNativeUIState),
		SendChoiceCardMessage: func(sid, cardKey, text string) {
			if sid == "" {
				sid = s.ActiveSessionID()
			}
			turnhost.SendChoiceCardMessageFor(s, &a.turnHost, sid, cardKey, text)
		},
		SendNativeUIMessage: func(sid, key, disp, model string) bool {
			return turnhost.SendNativeUIMessage(s, &a.turnHost, sid, key, disp, model)
		},
	}
	a.chat.cards = chattranscript.CardsHost{
		BuildMarkdown: func(key, text, docDir string) {
			chatmd.BuildDocumentMarkdown(s, &a.chat.markdown, key, text, docDir)
		},
		CarryOnSession:        a.turns.CarryOnSession,
		ContinueCurrent:       continueCurrent,
		ContinueSession:       continueSession,
		MediaThumbBitmapState: mediaThumb,
		MediaInlineThumbBitmapState: func(p, d, mt string, maxSide int) (ui.ImageSource, bool) {
			return deskmedia.MediaInlineThumbBitmapState(s, p, d, mt, maxSide)
		},
		OpenFilePreview: openFilePreview,
		OpenPlanPanel:   a.openPlanPanel,
		OpenReviewPanel: func(sid, cwd, turnKey, title, singleFile string, sum filechanges.Summary) {
			panelpreview.OpenReviewPanel(s, &a.panels.preview, sid, cwd, turnKey, title, singleFile, sum)
		},
		SyncDeliveryReviewSummary: a.syncDeliveryReviewSummary,
		OpenSession:               a.sessions.OpenSession,
		PlumeEditorTheme:          bind2R(s, chatmd.PlumeEditorTheme),
		RequestDeliveryUndo: func(sid, cwd, turnKey, singlePath string, changeIDs []string) {
			turnhost.RequestDeliveryUndo(s, sid, cwd, turnKey, singlePath, changeIDs)
		},
		ResolvePlanApproval: func(id string, reply statewf.PlanReply) {
			turnhost.ResolvePlanApproval(s, &a.turnHost, id, reply)
		},
		RetryTurnFromTodo: s.RequestRetryConfirmation,
		StopCurrent:       a.turns.StopCurrent,
		StopSession:       a.turns.StopSession,
		MatchToolCard:     a.matchToolCard,
		BuildToolCard:     a.buildToolCard,
		MatchDeliveryRow:  a.matchDeliveryRow,
		BuildDeliveryRow:  a.buildDeliveryRow,
	}
	a.chat.tools = chattools.Host{
		Markdown: &a.chat.markdown,
		BuildThinkingBlock: func(sv *state.SessionView, m *state.ChatMessage, live bool) {
			chattranscript.BuildThinkingBlock(s, &a.chat.transcript, sv, m, live)
		},
		EffectivePermission:     a.turns.EffectivePermissionFor,
		HasAnyOverlayOpen:       a.hasAnyOverlayOpen,
		HasModalBackdropOpen:    hasModalBackdrop,
		OpenBrowserPanel:        a.openBrowserPanel,
		OpenFilePreview:         openFilePreview,
		OpenPlanPanel:           a.openPlanPanel,
		OpenSession:             a.sessions.OpenSession,
		OpenTasksPanel:          func(id string) { panelframe.OpenTasksPanel(s, &a.panels.frame, id) },
		PanelFocusWithin:        func() bool { return panelframe.PanelFocusWithin(s, &a.panels.frame) },
		RefreshProjectConfigFor: func(cwd string) { sidebarproj.RefreshProjectConfigFor(s, &a.sidebar.projects, cwd) },
		ResolveAskUser:          func(id string, reply statewf.AskUserReply) { turnhost.ResolveAskUser(s, &a.turnHost, id, reply) },
		ResolvePlanApproval:     func(id string, reply statewf.PlanReply) { turnhost.ResolvePlanApproval(s, &a.turnHost, id, reply) },
		SessionTitleByID:        a.sessions.SessionTitleByID,
		MatchRequestCard:        a.matchRequestCard,
		BuildRequestCard:        a.buildRequestCard,
		CleanupRequestCard:      a.cleanupRequestCard,
	}
	a.chat.running = chatrun.Host{
		ModelMenu: &a.chat.modelmenu,
		BuildComposer: func(centered bool) {
			chatcomposer.BuildComposer(s, &a.chat.composer, centered)
		},
		HasWelcomeLine:     a.hasWelcomeLine,
		CurrentWelcomeLine: a.currentWelcomeLine,
		RefreshWelcomeLine: a.refreshWelcomeLine,
	}
	a.chat.composer = a.buildComposerHost(notifyPopout, openFilePreview, mediaThumb, paneSID)
	a.chat.transcript = chattranscript.Host{
		FocusPane:              a.sessions.FocusPane,
		Composer:               &a.chat.composer,
		Markdown:               &a.chat.markdown,
		Running:                &a.chat.running,
		Tools:                  &a.chat.tools,
		Cards:                  &a.chat.cards,
		AddQuote:               a.sessions.AddQuote,
		BuildBackdropLayer:     a.renderBackdropLayer,
		SyncSessionWindowDraft: bind1(s, deskwin.SyncSessionWindowDraftByID),
		HasModalBackdropOpen:   hasModalBackdrop,
		HasAnyOverlayOpen:      a.hasAnyOverlayOpen,
		AttachFilePaths:        a.sessions.AttachFilePathsFor,
		BuildEnvironmentCard: func(sv *state.SessionView, width float32) {
			deskoverlays.BuildEnvironmentCard(s, &a.desktop.overlays, sv, width)
		},
		OpenSession:     a.sessions.OpenSession,
		ContinueSession: continueSession,
		ContinueCurrent: continueCurrent,
		RetryLastTurnFor: func(sid string) {
			sessionops.RetryLastTurnFor(s, sid, a.turns.TruncateAndRunTurn)
		},
		RequestRevertMessage: func(cp *state.ChatPane, msg *state.ChatMessage, isLastUser bool) {
			reqRevertFor(paneSID(cp), msg, isLastUser)
		},
		BeginInlineEdit: func(cp *state.ChatPane, msg *state.ChatMessage) {
			sessionops.BeginInlineEditFor(s, paneSID(cp), msg)
		},
		ForkAtMessage: func(cp *state.ChatPane, msg *state.ChatMessage) {
			sessionops.ForkAtMessageFor(s, paneSID(cp), msg, a.sessions.OpenSession)
		},
		OpenHookRunsModal:     bind1(s, turnhost.OpenHookRunsModal),
		OpenMemoryPreview:     func(path, title string) { turnhost.OpenMemoryFilePreview(s, path, title) },
		MediaThumbBitmapState: mediaThumb,
		SubmitInlineEdit: func(cp *state.ChatPane, msg *state.ChatMessage) {
			sessionops.SubmitInlineEditFor(s, paneSID(cp), msg, reqEditResend, a.turns.TruncateAndRunTurn)
		},
		CancelInlineEdit:   sessionops.CancelInlineEdit,
		StopSessionSteward: func(sid string) { sidebarsess.StopSessionSteward(s, &a.sidebar.sessions, sid) },
		StopSteward: func() {
			if a.stopStewardFn != nil {
				a.stopStewardFn()
			}
		},
		SyncVisiblePluginCards: a.syncVisiblePluginCards,
		TaskProjection:         a.newCollabTaskProjection(),
		SelectedTaskID:         func(string) string { return "" },
		OnOpenTask:             a.openSubagentTask,
		OnStopTask:             a.stopSubagentTask,
		PluginSlotsHost:        a.chatTranscriptPluginSlots(),
	}
	a.sessions.ChatComposer = &a.chat.composer
	a.turns.ChatComposer = &a.chat.composer
	a.turns.TurnHost = &a.turnHost
}

func (a *app) buildComposerHost(
	notifyPopout func(),
	openFilePreview func(string),
	mediaThumb func(string, int) (*ui.Bitmap, bool),
	paneSID func(*state.ChatPane) string,
) chatcomposer.Host {
	s := &a.App
	return chatcomposer.Host{
		ChromeHost: chatcomposer.ChromeHost{
			ModelMenu:                 &a.chat.modelmenu,
			Running:                   &a.chat.running,
			Tools:                     &a.chat.tools,
			Cards:                     &a.chat.cards,
			BuildSetupStatusBar:       bind0(s, setdialog.BuildSetupStatusBar),
			BuildComposerExtWidgets:   func() { turnhost.BuildComposerExtWidgets(s, &a.turnHost) },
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
			RemoveQuote:              a.sessions.RemoveQuote,
			MediaThumbBitmapState:    mediaThumb,
			OpenFilePreview:          openFilePreview,
			CopyImageToClipboard:     a.copyMediaImageToClipboard,
			CurrentScopeRoots: func() []string {
				scope := sidebarproj.CurrentScope(s)
				var roots []string
				if scope.CWD != "" {
					roots = append(roots, scope.CWD)
				}
				for _, extra := range scope.ExtraRoots {
					if extra != "" && !slices.Contains(roots, extra) {
						roots = append(roots, extra)
					}
				}
				return roots
			},
			EngineSlashCommands: a.engineSlashCommands,
		},
		SessionSyncHost: chatcomposer.SessionSyncHost{
			FocusPane:                a.sessions.FocusPane,
			NotifyPopoutWindows:      notifyPopout,
			ShowSession:              a.sessions.ShowSession,
			OpenSession:              a.sessions.OpenSession,
			DisposeSessionView:       a.sessions.DisposeSessionView,
			SyncSessionWindowDraft:   bind1(s, deskwin.SyncSessionWindowDraftByID),
			PushDraftToSessionWindow: bind2(s, deskwin.PushDraftToSessionWindow),
			TogglePlanMode:           func(cp *state.ChatPane) { turnhost.TogglePlanModeFor(s, paneSID(cp)) },
			HandleGlobalKey:          a.handleRichInputConflictShortcut,
		},
		TurnQueueHost: chatcomposer.TurnQueueHost{
			SubmitComposer: a.turns.SubmitComposer,
			SubmitPopoutComposer: func(sid, raw string, later bool, setText func(string)) {
				deskwin.SubmitPopoutComposer(s, &a.desktop.windows, sid, raw, later, setText)
			},
			SendMessageToViewWithDelivery: a.turns.SendMessageToViewWithDelivery,
			StopCurrent:                   a.turns.StopCurrent,
			StopSession:                   a.turns.StopSession,
			MoveQueueItem:                 a.turns.MoveQueueItem,
			PromoteQueueItemToSteer:       a.turns.PromoteQueueItemToSteer,
			SendQueueItemNow:              a.turns.SendQueueItemNow,
			RemoveQueueItem:               a.turns.RemoveQueueItem,
			EditQueueItem:                 a.turns.EditQueueItem,
		},
		PluginSlotsHost: a.chatComposerPluginSlots(),
	}
}

func (a *app) approveLocalTrust(ctx context.Context, pluginID string, devMode bool) error {
	if rt := a.pluginRT.Load(); rt != nil {
		return rt.ApproveLocalTrust(ctx, pluginID, devMode)
	}
	return errors.New("plugin runtime unavailable")
}

func (a *app) revokeLocalTrust(ctx context.Context, pluginID string) error {
	if rt := a.pluginRT.Load(); rt != nil {
		return rt.RevokeLocalTrust(ctx, pluginID)
	}
	return errors.New("plugin runtime unavailable")
}

func (a *app) refreshPlugins(ctx context.Context) error {
	if rt := a.pluginRT.Load(); rt != nil {
		return rt.RefreshAndSync(ctx)
	}
	return nil
}

func (a *app) onPluginUninstalled(pluginID string) {
	if a == nil || a.pluginUIMgr == nil || pluginID == "" {
		return
	}
	if a.RT != nil && a.RT.HasDispatch() {
		a.RT.Dispatch(func() { a.pluginUIMgr.UnmountPlugin(pluginID) })
		return
	}
	a.pluginUIMgr.UnmountPlugin(pluginID)
}

func (a *app) onAssistantDelta(sessionID, delta string) {
	if rt := a.pluginRT.Load(); rt != nil && sessionID != "" && delta != "" {
		rt.PublishObservationEvent("assistant.delta", sessionID, delta, true)
	}
}

func (a *app) onActiveSessionChanged(sessionID string) {
	if a.pluginUIMgr != nil {
		a.pluginUIMgr.NotifySessionChanged(sessionID)
	}
}

func (a *app) recordVisiblePluginCodeBlock(paneID, blockID string) {
	if a == nil || blockID == "" {
		return
	}
	paneKey := paneID
	if paneKey == "" {
		paneKey = "primary"
	}
	if a.frameVisibleCodeBlocks == nil {
		a.frameVisibleCodeBlocks = map[string]map[string]struct{}{}
	}
	set := a.frameVisibleCodeBlocks[paneKey]
	if set == nil {
		set = map[string]struct{}{}
		a.frameVisibleCodeBlocks[paneKey] = set
	}
	set[blockID] = struct{}{}
}

// syncVisiblePluginCards 根据本帧对话流虚拟列表实际渲染的调用、投递、对话富卡与代码块集合同步卡片 WebView 视口可见态，驱动离屏回收。
func (a *app) syncVisiblePluginCards(paneID, sessionID string, visible chattranscript.VisiblePluginCards) {
	if a.pluginUIMgr == nil {
		return
	}
	paneKey := paneID
	if paneKey == "" {
		paneKey = "primary"
	}
	var codeBlocks map[string]struct{}
	if a.frameVisibleCodeBlocks != nil {
		codeBlocks = a.frameVisibleCodeBlocks[paneKey]
		delete(a.frameVisibleCodeBlocks, paneKey)
	}
	hasAny := len(visible.CallIDs) > 0 || len(visible.DeliverySeqs) > 0 || len(visible.ConversationCardIDs) > 0 || len(codeBlocks) > 0
	cur := map[string]struct{}{}
	if rt := a.pluginRT.Load(); rt != nil && hasAny {
		for _, e := range rt.CatalogSnapshot() {
			if e.Status != "enabled" {
				continue
			}
			pluginui.CollectVisibleCardSurfaceIDs(e.ID, e.UISlots, sessionID, visible.CallIDs, visible.DeliverySeqs, visible.ConversationCardIDs, codeBlocks, cur)
		}
	}
	for sid := range cur {
		a.pluginUIMgr.MarkCardVisible(sid, true)
	}
	if a.visiblePluginCards == nil {
		if len(cur) == 0 {
			return
		}
		a.visiblePluginCards = map[string]map[string]struct{}{}
	}
	prev := a.visiblePluginCards[paneKey]
	if len(cur) == 0 {
		delete(a.visiblePluginCards, paneKey)
	} else {
		a.visiblePluginCards[paneKey] = cur
	}
	for oldID := range prev {
		if _, still := cur[oldID]; still {
			continue
		}
		visibleElsewhere := false
		for otherPane, set := range a.visiblePluginCards {
			if otherPane != paneKey {
				if _, ok := set[oldID]; ok {
					visibleElsewhere = true
					break
				}
			}
		}
		if !visibleElsewhere {
			a.pluginUIMgr.MarkCardVisible(oldID, false)
		}
	}
}

func isSubagentCapsuleRecord(rec delivery.TaskRecord) bool {
	return rec.Origin == "" || rec.Origin == delivery.TaskOriginLocal || rec.Origin == delivery.TaskOriginProviderNative
}

// ledgerTaskProjectionAdapter 将宿主 TaskLedger 以零写入、窄只读契约投影给对话流 120fps 任务状态胶囊。
type ledgerTaskProjectionAdapter struct{ rt *state.Runtime }

var _ chattranscript.TaskProjectionProvider = (*ledgerTaskProjectionAdapter)(nil)

func (a *app) newCollabTaskProjection() chattranscript.TaskProjectionProvider {
	if a == nil {
		return nil
	}
	return &ledgerTaskProjectionAdapter{rt: a.RT}
}

func (p *ledgerTaskProjectionAdapter) ledger() *delivery.TaskLedger {
	if p == nil || p.rt == nil || p.rt.Collab == nil {
		return nil
	}
	return p.rt.Collab.Tasks()
}

func (p *ledgerTaskProjectionAdapter) Version(parentID string) uint64 {
	return p.ledger().ParentVersion(parentID)
}

func (p *ledgerTaskProjectionAdapter) ListTasks(parentID string) []chattranscript.TaskCapsuleItem {
	records := p.ledger().ListForParent(parentID)
	if len(records) == 0 {
		return nil
	}
	out := make([]chattranscript.TaskCapsuleItem, 0, len(records))
	for _, rec := range records {
		if !isSubagentCapsuleRecord(rec) {
			continue
		}
		origin := ""
		if rec.IsProviderNative() {
			origin = chattranscript.TaskCapsuleOriginProviderNative
		}
		out = append(out, chattranscript.TaskCapsuleItem{
			ID: rec.ID, ParentID: rec.ParentSessionID, ChildSessionID: rec.ChildSessionID,
			ToolCallID: rec.ToolCallID, Origin: origin, Provider: rec.Provider,
			Agent: rec.Agent, Description: rec.Description, State: chattranscript.TaskCapsuleState(rec.State),
			Error: rec.Error, CurrentActivity: rec.CurrentActivity, ToolCallCount: rec.ToolCallCount,
			CanStop:   !rec.IsProviderNative() && rec.State.IsActive(),
			CreatedAt: rec.CreatedAt, StartedAt: rec.StartedAt, UpdatedAt: rec.UpdatedAt, FinishedAt: rec.FinishedAt,
		})
	}
	return out
}

func (p *ledgerTaskProjectionAdapter) Subscribe(fn func(parentID string)) func() {
	if l := p.ledger(); l != nil {
		return l.Subscribe(fn)
	}
	return func() {}
}

func (a *app) invokeCollabUIRPCAsync(pluginID, surfaceID, sessionID, method string, args map[string]any) {
	pluginRT := a.pluginRT.Load()
	if pluginRT == nil {
		return
	}
	argsRaw, _ := json.Marshal(args)
	a.spawnWorktreeOp(5*time.Second, func(ctx context.Context, _ *state.Runtime) {
		_, err := pluginRT.InvokeUIRPC(ctx, pluginID, "", 0, pluginapi.UIRPCRequest{
			SurfaceID: surfaceID, SessionID: sessionID, Method: method, Args: argsRaw,
		})
		logCollabErr(method, sessionID, err)
	})
}

// applyExternalCommandData 在外部纯契约斜杠命令返回 panelSlotId 载荷时自动唤起对应右侧插件面板（如 /btw、/side）。
func (a *app) applyExternalCommandData(entries []extproviders.CommandEntry, fullName string, raw json.RawMessage) {
	if a == nil || len(raw) == 0 {
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	slotID, _ := payload["panelSlotId"].(string)
	if slotID = strings.TrimSpace(slotID); slotID == "" {
		return
	}
	pluginID, clean := "", strings.TrimLeft(strings.TrimSpace(fullName), "/$")
	for _, e := range entries {
		if strings.EqualFold(e.FullName(), strings.TrimSpace(fullName)) || strings.EqualFold(e.Name, clean) {
			pluginID = e.PluginID
			break
		}
	}
	if pluginID == "" {
		return
	}
	if a.handleCollabSubsessionOpenPanelAction(pluginID, slotID, payload, map[string]any{}) {
		return
	}
	panelframe.LaunchPanelKind(&a.App, &a.panels.frame, a.resolveHostPanelKind(pluginID, slotID))
}

func (a *app) handleCollabSubsessionOpenPanelAction(pluginID, panelTarget string, payload, res map[string]any) bool {
	if !strings.EqualFold(strings.TrimSpace(pluginID), collabsubagents.PluginID) ||
		(panelTarget != collabsubagents.PanelSlotID && panelTarget != prefs.CanonicalPanelKindSubagents) {
		return false
	}
	tid, _ := payload["taskId"].(string)
	if tid = cmp.Or(strings.TrimSpace(tid), strings.TrimSpace(fmt.Sprint(payload["id"]))); tid == "" || tid == "<nil>" {
		return false
	}
	pid, _ := payload["parentSessionId"].(string)
	if pid == "" {
		pid, _ = payload["sessionId"].(string)
	}
	a.openSubagentTask(pid, tid)
	res["panel"], res["taskId"] = prefs.CanonicalPanelKindSubagents, tid
	return true
}

// openSubagentTask 打开/聚焦右侧子智能体纯契约面板并异步经 UI RPC 定位选中指定任务（兼容 TaskID/SessionID/ToolCallID/Role）。
func (a *app) openSubagentTask(sessionID, taskID string) {
	if a == nil || !a.isCollabPluginEnabled(collabsubagents.PluginID) {
		return
	}
	sid, tid := cmp.Or(strings.TrimSpace(sessionID), strings.TrimSpace(a.ActiveSessionID())), strings.TrimSpace(taskID)
	panelframe.LaunchPanelKind(&a.App, &a.panels.frame, state.PanelTabKind(prefs.CanonicalPanelKindSubagents))
	if tid != "" {
		a.invokeCollabUIRPCAsync(collabsubagents.PluginID, prefs.CanonicalPanelKindSubagents, sid, collabsubagents.RPCSelectTask, map[string]any{
			"parentSessionId": sid, "taskId": tid, "sessionId": tid, "childSessionId": tid,
			"toolCallId": tid, "role": tid, "openPanel": false,
		})
	}
}

// stopSubagentTask 经纯契约插件 UI RPC 取消指定子任务；插件运行时不可用时直接收敛宿主任务账本并停跑子会话。
func (a *app) stopSubagentTask(sessionID, taskID string) {
	tid := strings.TrimSpace(taskID)
	if a == nil || tid == "" {
		return
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), strings.TrimSpace(a.ActiveSessionID()))
	if a.pluginRT.Load() != nil {
		a.invokeCollabUIRPCAsync(collabsubagents.PluginID, prefs.CanonicalPanelKindSubagents, sid, collabsubagents.RPCStopTask, map[string]any{
			"parentSessionId": sid, "taskId": tid,
		})
		return
	}
	if a.RT != nil && a.RT.Collab != nil && a.RT.Collab.Tasks() != nil {
		if rec, cancelled := a.RT.Collab.Tasks().Cancel(tid, delivery.TaskStopAborted); cancelled && rec.ChildSessionID != "" && a.turns != nil {
			a.turns.StopSession(rec.ChildSessionID)
		}
	}
}

// openSideChatSession 打开/聚焦侧边聊天纯契约面板并异步经 UI RPC 选中目标侧边子会话标签。
func (a *app) openSideChatSession(parentID, sideID string) {
	if a == nil || !a.isCollabPluginEnabled(collabsidechat.PluginID) {
		return
	}
	pid := cmp.Or(strings.TrimSpace(parentID), strings.TrimSpace(a.ActiveSessionID()))
	panelframe.LaunchPanelKind(&a.App, &a.panels.frame, state.PanelTabKind(prefs.CanonicalPanelKindSideChat))
	a.invokeCollabUIRPCAsync(collabsidechat.PluginID, prefs.CanonicalPanelKindSideChat, pid, "sidechat.open_session", map[string]any{
		"parentSessionId": pid, "sideSessionId": strings.TrimSpace(sideID),
	})
}

// onCollabSubsessionPluginDisabled 在三套轨道一协作插件停用时清理可能残留的宿主原生面板标签。
func (a *app) onCollabSubsessionPluginDisabled(pluginID string) {
	if a == nil || a.RT == nil {
		return
	}
	var kind state.PanelTabKind
	switch strings.TrimSpace(pluginID) {
	case collabsubagents.PluginID:
		kind = state.PanelTabKind(prefs.CanonicalPanelKindSubagents)
	case collabsidechat.PluginID:
		kind = state.PanelTabKind(prefs.CanonicalPanelKindSideChat)
	default:
		return
	}
	a.RT.Dispatch(func() {
		for _, id := range a.panelCtrl.MainTabIDsByKind(kind) {
			panelframe.ForceClosePanelTab(&a.App, &a.panels.frame, id)
		}
		for _, ref := range deskwin.PopoutTabRefs(&a.desktop.windows) {
			if ref.Kind == string(kind) {
				a.panelCtrl.Close(ref.ID, true)
			}
		}
		a.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainPlugins)
	})
}
