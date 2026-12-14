// wire_desktop_chat.go 在壳层装配 chat 垂直业务域的局部 Host 结构体与协作视图受控回调，分担主装配文件规模。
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
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	turnengine "plume/internal/plugin/engine"
	"plume/internal/ui/engines/pluginsurface"
)

func (a *app) wireChatHosts() {
	s := &a.App
	notifyPopout := bind0H(s, &a.desktop.windows, deskwin.NotifyPopoutWindowsWithHost)
	openFilePreview := bind1H(s, &a.panels.preview, panelpreview.OpenFilePreview)
	openFilePreviewAtLine := bind2H(s, &a.panels.preview, panelpreview.OpenFilePreviewAtLine)
	mediaThumb := bind2R2(s, deskmedia.MediaThumbBitmapState)
	hasModalBackdrop := bind0HR(s, &a.desktop.bridge, deskbridge.HasModalBackdropOpen)
	resolvePlanApproval := bind2H(s, &a.turnHost, turnhost.ResolvePlanApproval)
	paneSID := func(cp *state.ChatPane) string {
		if cp != nil && cp.SessionID != "" {
			return cp.SessionID
		}
		return s.ActiveSessionID()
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
		OpenProviderSettings: bind0H(s, &a.settings.dialog, setdialog.OpenProviderSettings),
	}
	a.chat.markdown = chatmd.Host{
		FileLink:                  &a.chat.filelink,
		IsPluginEnabled:           a.isPluginEnabled,
		MatchCodeBlock:            func(req stateplugins.CodeBlockReq) bool { return a.extUI != nil && a.extUI.MatchCodeBlock(req) },
		BuildCodeBlock:            func(req stateplugins.CodeBlockReq) bool { return a.extUI != nil && a.extUI.BuildCodeBlock(req) },
		DismissChoiceCard:         bind2(s, turnhost.DismissChoiceCard),
		OpenFilePreviewAtLine:     openFilePreviewAtLine,
		OnPluginCodeBlockRendered: a.recordVisiblePluginCodeBlock,
		OpenMarkdownImageLightbox: func(sid, paneID, cwd string, msgID int, clickedDest, clickedAlt string) {
			deskmedia.OpenMarkdownImageLightbox(s, sid, paneID, cwd, msgID, clickedDest, clickedAlt)
		},
		OpenDocumentMarkdownImageLightbox: bind4(s, deskoverlays.OpenDocumentMarkdownImageLightbox),
		OpenSingleMarkdownImageLightbox:   bind3(s, deskoverlays.OpenSingleMarkdownImageLightbox),
		OpenURL:                           a.openURL,
		RecordNativeUIDiagnostic:          s.RecordNativeUIDiagnostic,
		RunCommandInTerminal:              bind1H(s, &a.panels.terminal, panelterminal.RunCommandInTerminal),
		SaveNativeUIState:                 bind3(s, turnhost.SaveNativeUIState),
		SendChoiceCardMessage: func(sid, cardKey, text string) {
			turnhost.SendChoiceCardMessageFor(s, &a.turnHost, cmp.Or(sid, s.ActiveSessionID()), cardKey, text)
		},
		SendNativeUIMessage: func(sid, key, disp, model string) bool {
			return turnhost.SendNativeUIMessage(s, &a.turnHost, sid, key, disp, model)
		},
	}
	a.chat.cards = chattranscript.CardsHost{
		BuildMarkdown:         bind3H(s, &a.chat.markdown, chatmd.BuildDocumentMarkdown),
		CarryOnSession:        a.turns.CarryOnSession,
		ContinueCurrent:       a.turns.ContinueCurrent,
		ContinueSession:       a.turns.ContinueSession,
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
		ResolvePlanApproval: resolvePlanApproval,
		RetryTurnFromTodo:   s.RequestRetryConfirmation,
		StopCurrent:         a.turns.StopCurrent,
		StopSession:         a.turns.StopSession,
		MatchToolCard:       a.matchToolCard,
		BuildToolCard:       a.buildToolCard,
		MatchDeliveryRow:    a.matchDeliveryRow,
		BuildDeliveryRow:    a.buildDeliveryRow,
	}
	a.chat.tools = chattools.Host{
		Markdown:                &a.chat.markdown,
		BuildThinkingBlock:      bind3H(s, &a.chat.transcript, chattranscript.BuildThinkingBlock),
		EffectivePermission:     a.turns.EffectivePermissionFor,
		HasAnyOverlayOpen:       a.hasAnyOverlayOpen,
		HasModalBackdropOpen:    hasModalBackdrop,
		OpenBrowserPanel:        a.openBrowserPanel,
		OpenFilePreview:         openFilePreview,
		OpenPlanPanel:           a.openPlanPanel,
		OpenSession:             a.sessions.OpenSession,
		OpenTasksPanel:          bind1H(s, &a.panels.frame, panelframe.OpenTasksPanel),
		PanelFocusWithin:        bind0HR(s, &a.panels.frame, panelframe.PanelFocusWithin),
		RefreshProjectConfigFor: bind1H(s, &a.sidebar.projects, sidebarproj.RefreshProjectConfigFor),
		ResolveAskUser:          bind2H(s, &a.turnHost, turnhost.ResolveAskUser),
		ResolvePlanApproval:     resolvePlanApproval,
		SessionTitleByID:        a.sessions.SessionTitleByID,
		MatchRequestCard:        a.matchRequestCard,
		BuildRequestCard:        a.buildRequestCard,
		CleanupRequestCard:      a.cleanupRequestCard,
	}
	a.chat.running = chatrun.Host{
		ModelMenu:          &a.chat.modelmenu,
		BuildComposer:      bind1H(s, &a.chat.composer, chatcomposer.BuildComposer),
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
		BuildEnvironmentCard:   bind2H(s, &a.desktop.overlays, deskoverlays.BuildEnvironmentCard),
		OpenSession:            a.sessions.OpenSession,
		ContinueSession:        a.turns.ContinueSession,
		ContinueCurrent:        a.turns.ContinueCurrent,
		RetryLastTurnFor: func(sid string) {
			sessionops.RetryLastTurnFor(s, sid, a.turns.TruncateAndRunTurn)
		},
		RequestRevertMessage: func(cp *state.ChatPane, msg *state.ChatMessage, isLastUser bool) {
			turnhost.RequestRevertWithFilesFor(s, paneSID(cp), msg, isLastUser, func(sid string, m *state.ChatMessage, last bool) {
				sessionops.RequestRevertMessageSimpleFor(s, sid, m, last, func() { sessionops.ConfirmRevertMessage(s) })
			})
		},
		BeginInlineEdit: func(cp *state.ChatPane, msg *state.ChatMessage) {
			sessionops.BeginInlineEditFor(s, paneSID(cp), msg)
		},
		ForkAtMessage: func(cp *state.ChatPane, msg *state.ChatMessage) {
			sessionops.ForkAtMessageFor(s, paneSID(cp), msg, a.sessions.OpenSession)
		},
		OpenHookRunsModal:     bind1(s, turnhost.OpenHookRunsModal),
		OpenMemoryPreview:     bind2(s, turnhost.OpenMemoryFilePreview),
		MediaThumbBitmapState: mediaThumb,
		SubmitInlineEdit: func(cp *state.ChatPane, msg *state.ChatMessage) {
			sessionops.SubmitInlineEditFor(s, paneSID(cp), msg, func(app *state.App, sid string, m *state.ChatMessage, edited string, fb sessionops.TruncateAndRunFn) {
				turnhost.RequestEditResendWithFilesFor(app, &a.turnHost, sid, m, edited, fb)
			}, a.turns.TruncateAndRunTurn)
		},
		CancelInlineEdit:   sessionops.CancelInlineEdit,
		StopSessionSteward: bind1H(s, &a.sidebar.sessions, sidebarsess.StopSessionSteward),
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
			RemoveQuote:              a.sessions.RemoveQuote,
			MediaThumbBitmapState:    mediaThumb,
			OpenFilePreview:          openFilePreview,
			CopyImageToClipboard:     a.copyMediaImageToClipboard,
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
			SubmitComposer:                a.turns.SubmitComposer,
			SubmitPopoutComposer:          bind4H(s, &a.desktop.windows, deskwin.SubmitPopoutComposer),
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

func collabModelPickerOptions(models []state.ComposerModel) []modelpicker.Option {
	opts := make([]modelpicker.Option, 0, len(models))
	for _, m := range models {
		if id := strings.TrimSpace(m.Id); id != "" {
			opts = append(opts, modelpicker.Option{
				ID: id, ModelID: strings.TrimSpace(m.ModelID), Name: strings.TrimSpace(m.Name),
				Provider: strings.TrimSpace(m.Provider), Window: strings.TrimSpace(m.Window),
			})
		}
	}
	return opts
}

func (a *app) collabPreviewFile(v pluginsurface.View) func(sessionID, relPath string) error {
	return func(sessionID, relPath string) error {
		resolved, err := a.resolveHostFilePreviewPath(cmp.Or(strings.TrimSpace(sessionID), strings.TrimSpace(v.SessionID)), relPath)
		if err != nil {
			return err
		}
		panelpreview.OpenFilePreview(&a.App, &a.panels.preview, resolved)
		return nil
	}
}

func (a *app) collabOpenSession(targetSessionID string, split bool) error {
	sid := strings.TrimSpace(targetSessionID)
	if sid == "" {
		return errors.New("target sessionId is required")
	}
	if _, ok := a.FindSession(sid); !ok {
		return fmt.Errorf("session %q not found", sid)
	}
	if split {
		if !a.stage.OpenSplit(sid) {
			return errors.New("failed to open split session")
		}
		return nil
	}
	a.sessions.OpenSession(sid)
	return nil
}

func (a *app) collabEngineMeta(provider string) (string, string, bool) {
	if rt := a.pluginRT.Load(); rt != nil {
		meta, ok := turnengine.LookupEngineDisplayMeta(rt.AgentRegistry(), provider)
		return meta.DisplayName, meta.Icon, ok
	}
	return "", "", false
}

func (a *app) collabDraftInParent(v pluginsurface.View) func(parentSessionID, text, toast string) {
	return func(parentSessionID, text, toast string) {
		pid := cmp.Or(strings.TrimSpace(parentSessionID), strings.TrimSpace(v.OwnerSessionID), strings.TrimSpace(v.SessionID), strings.TrimSpace(a.ActiveSessionID()))
		if pid == "" || strings.TrimSpace(text) == "" {
			return
		}
		a.sessions.ApplyComposerDraft(pid, text, false, nil)
		if msg := strings.TrimSpace(toast); msg != "" {
			a.PushToast(ui.Toast{Title: msg, Type: "info"})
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
// 仅允许唤起当前执行插件自身归属的面板，禁止借由外部命令越权打开核心面板或其他插件面板。
func (a *app) applyExternalCommandData(pluginID string, raw json.RawMessage) {
	pid := strings.TrimSpace(pluginID)
	if a == nil || pid == "" || len(raw) == 0 {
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
	if a.handleSideChatOpenPanelAction(pid, slotID, payload, map[string]any{}) {
		return
	}
	if a.handleCollabSubsessionOpenPanelAction(pid, slotID, payload, map[string]any{}) {
		return
	}
	// 严格限定仅可打开归属当前插件的 ext:<pluginID>:<slotID> 面板，拒绝冒充核心面板或跨插件路径。
	if strings.ContainsAny(slotID, ": \t\r\n") {
		return
	}
	extKind := "ext:" + pid + ":" + slotID
	if a.extUI != nil && a.extUI.HasPanelKind(extKind) {
		panelframe.LaunchPanelKind(&a.App, &a.panels.frame, state.PanelTabKind(extKind))
	}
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
	if a == nil || !a.isPluginEnabled(collabsubagents.PluginID) {
		return
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), strings.TrimSpace(a.ActiveSessionID()))
	tid := strings.TrimSpace(taskID)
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

// openSideChatSession 经多实例顶层面板键打开或聚焦目标侧边聊天标签。
func (a *app) openSideChatSession(parentID, sideID string) {
	if a == nil || !a.isPluginEnabled(collabsidechat.PluginID) {
		return
	}
	pid := cmp.Or(strings.TrimSpace(parentID), strings.TrimSpace(a.ActiveSessionID()))
	a.handleSideChatOpenPanelAction(collabsidechat.PluginID, collabsidechat.PanelSlotID, map[string]any{
		"parentSessionId": pid,
		"sideSessionId":   strings.TrimSpace(sideID),
	}, map[string]any{})
}

// onCollabSubsessionPluginDisabled 在三套轨道一协作插件停用时清理可能残留的宿主原生面板标签。
func (a *app) onCollabSubsessionPluginDisabled(pluginID string) {
	if a == nil || a.RT == nil {
		return
	}
	kind := state.PanelTabKind(map[string]string{
		collabsubagents.PluginID: prefs.CanonicalPanelKindSubagents,
		collabsidechat.PluginID:  prefs.CanonicalPanelKindSideChat,
	}[strings.TrimSpace(pluginID)])
	if kind == "" {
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
