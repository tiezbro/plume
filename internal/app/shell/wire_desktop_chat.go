// wire_desktop_chat.go 在壳层装配 chat 垂直业务域的局部 Host 结构体与协作视图受控回调，分担主装配文件规模。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	viewssubagents "plume/internal/app/state/extensions/views/collab/subagents"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/commands"
	"plume/internal/core/session"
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
		IsPluginEnabled: a.isPluginEnabled, NotifyPopoutWindows: notifyPopout,
		OpenFilePreviewAtLine: openFilePreviewAtLine, OpenURL: a.openURL,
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
		FileLink: &a.chat.filelink, IsPluginEnabled: a.isPluginEnabled,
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
		OpenURL:                           a.openURL, RecordNativeUIDiagnostic: s.RecordNativeUIDiagnostic,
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
		OpenFilePreview: openFilePreview, OpenPlanPanel: a.openPlanPanel,
		OpenReviewPanel: func(sid, cwd, turnKey, title, singleFile string, sum filechanges.Summary) {
			panelpreview.OpenReviewPanel(s, &a.panels.preview, sid, cwd, turnKey, title, singleFile, sum)
		},
		SyncDeliveryReviewSummary: a.syncDeliveryReviewSummary, OpenSession: a.sessions.OpenSession,
		PlumeEditorTheme: bind2R(s, chatmd.PlumeEditorTheme),
		RequestDeliveryUndo: func(sid, cwd, turnKey, singlePath string, changeIDs []string) {
			turnhost.RequestDeliveryUndo(s, sid, cwd, turnKey, singlePath, changeIDs)
		},
		ResolvePlanApproval: resolvePlanApproval, RetryTurnFromTodo: s.RequestRetryConfirmation,
		StopCurrent: a.turns.StopCurrent, StopSession: a.turns.StopSession,
		MatchToolCard: a.matchToolCard, BuildToolCard: a.buildToolCard,
		MatchDeliveryRow: a.matchDeliveryRow, BuildDeliveryRow: a.buildDeliveryRow,
	}
	a.chat.tools = chattools.Host{
		Markdown: &a.chat.markdown, BuildThinkingBlock: bind3H(s, &a.chat.transcript, chattranscript.BuildThinkingBlock),
		EffectivePermission: a.turns.EffectivePermissionFor, HasAnyOverlayOpen: a.hasAnyOverlayOpen,
		HasModalBackdropOpen: hasModalBackdrop, OpenBrowserPanel: a.openBrowserPanel,
		OpenFilePreview: openFilePreview, OpenPlanPanel: a.openPlanPanel, OpenSession: a.sessions.OpenSession,
		OpenTasksPanel:          bind1H(s, &a.panels.frame, panelframe.OpenTasksPanel),
		PanelFocusWithin:        bind0HR(s, &a.panels.frame, panelframe.PanelFocusWithin),
		RefreshProjectConfigFor: bind1H(s, &a.sidebar.projects, sidebarproj.RefreshProjectConfigFor),
		ResolveAskUser:          bind2H(s, &a.turnHost, turnhost.ResolveAskUser),
		ResolvePlanApproval:     resolvePlanApproval, SessionTitleByID: a.sessions.SessionTitleByID,
		MatchRequestCard: a.matchRequestCard, BuildRequestCard: a.buildRequestCard, CleanupRequestCard: a.cleanupRequestCard,
	}
	a.chat.running = chatrun.Host{
		ModelMenu: &a.chat.modelmenu, BuildComposer: bind1H(s, &a.chat.composer, chatcomposer.BuildComposer),
		HasWelcomeLine: a.hasWelcomeLine, CurrentWelcomeLine: a.currentWelcomeLine, RefreshWelcomeLine: a.refreshWelcomeLine,
	}
	a.chat.composer = a.buildComposerHost(notifyPopout, openFilePreview, mediaThumb, paneSID)
	a.chat.transcript = chattranscript.Host{
		FocusPane: a.sessions.FocusPane, Composer: &a.chat.composer, Markdown: &a.chat.markdown,
		Running: &a.chat.running, Tools: &a.chat.tools, Cards: &a.chat.cards,
		AddQuote: a.sessions.AddQuote, BuildBackdropLayer: a.renderBackdropLayer,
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
			sessionops.ForkAtMessageFor(s, paneSID(cp), msg, a.sessions.OpenSession)
		},
		OpenHookRunsModal: bind1(s, turnhost.OpenHookRunsModal), OpenMemoryPreview: bind2(s, turnhost.OpenMemoryFilePreview),
		MediaThumbBitmapState: mediaThumb,
		SubmitInlineEdit: func(cp *state.ChatPane, msg *state.ChatMessage) {
			sessionops.SubmitInlineEditFor(s, paneSID(cp), msg, func(app *state.App, sid string, m *state.ChatMessage, edited string, fb sessionops.TruncateAndRunFn) {
				turnhost.RequestEditResendWithFilesFor(app, &a.turnHost, sid, m, edited, fb)
			}, a.turns.TruncateAndRunTurn)
		},
		CancelInlineEdit: sessionops.CancelInlineEdit, StopSessionSteward: bind1H(s, &a.sidebar.sessions, sidebarsess.StopSessionSteward),
		StopSteward: func() {
			if a.stopStewardFn != nil {
				a.stopStewardFn()
			}
		},
		SyncVisiblePluginCards: a.syncVisiblePluginCards, TaskProjection: a.newCollabTaskProjection(),
		SelectedTaskID: a.selectedSubagentTaskID, OnOpenTask: a.openSubagentTask, OnStopTask: a.stopSubagentTask,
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
			OpenFilePreview: openFilePreview, CopyImageToClipboard: a.copyMediaImageToClipboard,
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
			FocusPane: a.sessions.FocusPane, NotifyPopoutWindows: notifyPopout,
			ShowSession: a.sessions.ShowSession, OpenSession: a.sessions.OpenSession,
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
			StopCurrent:                   a.turns.StopCurrent, StopSession: a.turns.StopSession,
			MoveQueueItem: a.turns.MoveQueueItem, PromoteQueueItemToSteer: a.turns.PromoteQueueItemToSteer,
			SendQueueItemNow: a.turns.SendQueueItemNow, RemoveQueueItem: a.turns.RemoveQueueItem, EditQueueItem: a.turns.EditQueueItem,
		},
		PluginSlotsHost: a.chatComposerPluginSlots(),
	}
}

func (a *app) approveLocalTrust(ctx context.Context, pluginID string, opts turnhost.LocalTrustApproveOptions) error {
	if rt := a.pluginRT.Load(); rt != nil {
		return rt.ApproveLocalTrust(ctx, pluginID, opts)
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
		if err == nil {
			panelpreview.OpenFilePreview(&a.App, &a.panels.preview, resolved)
		}
		return err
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
	if !split {
		a.sessions.OpenSession(sid)
		return nil
	}
	if !a.stage.OpenSplit(sid) {
		return errors.New("failed to open split session")
	}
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

// ledgerTaskProjectionAdapter 将宿主 TaskLedger 以零写入、窄只读契约投影给对话流 120fps 任务状态胶囊，
// 并以纯 string 键 sync.Map 跟踪 V12 面板各父会话当前选中任务 ID。
type ledgerTaskProjectionAdapter struct {
	rt            *state.Runtime
	selectedTasks sync.Map // parentSessionID(string) -> taskID(string)
}

var _ chattranscript.TaskProjectionProvider = (*ledgerTaskProjectionAdapter)(nil)

func (a *app) newCollabTaskProjection() chattranscript.TaskProjectionProvider {
	if a == nil {
		return nil
	}
	return &ledgerTaskProjectionAdapter{rt: a.RT}
}
func (a *app) selectedSubagentTaskID(parentID string) string {
	if pid := strings.TrimSpace(parentID); a != nil && pid != "" {
		if proj, ok := a.chat.transcript.TaskProjection.(*ledgerTaskProjectionAdapter); ok && proj != nil {
			raw, _ := proj.selectedTasks.Load(pid)
			tid, _ := raw.(string)
			return tid
		}
	}
	return ""
}
func (a *app) setSelectedSubagentTaskID(parentID, taskID string) {
	if a == nil {
		return
	}
	pid, tid := strings.TrimSpace(parentID), strings.TrimSpace(taskID)
	if a.panels.subagentTabs != nil && pid != "" {
		a.panels.subagentTabs.SetSelectedTask(pid, tid)
	}
	if proj, ok := a.chat.transcript.TaskProjection.(*ledgerTaskProjectionAdapter); pid != "" && ok && proj != nil {
		if prev, _ := proj.selectedTasks.Swap(pid, tid); prev != tid {
			// 因为 openSubagentTask 可在非渲染期回调中触发，所以经 RT.PostUI 切回主线程通知，避免裸调 ui.Current() panic。
			a.RT.PostUI(func() { a.Signals.Notify(kit.DomainChat) })
		}
	}
}

// subagentSettingsCatalog 实时聚合项目列表、模型及思考档位目录、默认偏好与注册表工具清单，供 V14 设置页消费。
func (a *app) subagentSettingsCatalog() viewssubagents.SettingsCatalog {
	if a == nil {
		return viewssubagents.SettingsCatalog{}
	}
	activeSID := strings.TrimSpace(a.ActiveSessionID())
	cat := viewssubagents.SettingsCatalog{
		ActiveSessionID: activeSID, ActiveCWD: strings.TrimSpace(a.SessionCWD(activeSID)),
		DefaultModel: strings.TrimSpace(a.Prefs.Model), DefaultThinking: string(a.Prefs.ResolvedThinkingEffort()),
	}
	if m, ok := a.ActiveModel(); cat.DefaultModel == "" && ok {
		cat.DefaultModel = strings.TrimSpace(m.Id)
	}
	for _, pr := range a.Projects {
		if p := strings.TrimSpace(pr.Path); p != "" {
			cat.Projects = append(cat.Projects, viewssubagents.SettingsProjectOption{ID: pr.ID, Name: cmp.Or(strings.TrimSpace(pr.Name), filepath.Base(p)), Path: p})
		}
	}
	for _, m := range a.Models {
		opt := viewssubagents.SettingsModelOption{
			ID: strings.TrimSpace(m.Id), ModelID: strings.TrimSpace(m.ModelID), Name: strings.TrimSpace(m.Name),
			Provider: strings.TrimSpace(m.Provider), ProviderID: strings.TrimSpace(m.ProviderID), SupportsThinking: m.SupportsThinking,
		}
		for _, lv := range m.ThinkingOptions {
			opt.ThinkingOptions = append(opt.ThinkingOptions, viewssubagents.SettingsThinkingOption{ID: string(lv.ID), Label: lv.Label, IsDefault: lv.IsDefault})
		}
		cat.Models = append(cat.Models, opt)
	}
	if a.RT != nil && a.RT.Agent != nil && a.RT.Agent.Registry() != nil {
		reg := a.RT.Agent.Registry()
		for _, meta := range reg.ToolMetas() {
			opt := viewssubagents.SettingsToolOption{Name: meta.Name, Kind: string(meta.Kind)}
			if t, ok := reg.Lookup(meta.Name); ok && t != nil {
				opt.Description, opt.ReadOnly = t.Definition().Description, t.ReadOnly()
			}
			cat.Tools = append(cat.Tools, opt)
		}
	}
	return cat
}
func (a *app) sendCollabQueueItemNow(ctx context.Context, parentID, itemID string) error {
	if a == nil || a.turns == nil {
		return errors.New("turn controller unavailable")
	}
	var opErr error
	if err := a.callUISync(ctx, func() {
		v := a.Views[parentID]
		has := func() bool {
			return v != nil && slices.ContainsFunc(v.Queue, func(it session.QueueItem) bool { return it.ID == itemID })
		}
		if !has() || v.Loading || v.Truncating || v.Compacting || v.PendingSendNow != nil {
			opErr = errors.New("parent queue item unavailable or session busy")
		} else if _, ok := a.ModelForSession(parentID); !ok {
			opErr = errors.New("no available model for target session")
		} else if a.turns.SendQueueItemNow(v, itemID); has() {
			opErr = errors.New("failed to dispatch queue item immediately")
		}
	}); err != nil {
		return err
	}
	return opErr
}
func findQueueItemCopy(items []session.QueueItem, itemID string) *session.QueueItem {
	if idx := slices.IndexFunc(items, func(it session.QueueItem) bool { return it.ID == itemID }); idx >= 0 {
		cp := items[idx]
		return &cp
	}
	return nil
}
func (a *app) transferCollabQueueItem(ctx context.Context, parentID, childID, itemID string) error {
	if a == nil || a.turns == nil {
		return errors.New("turn controller unavailable")
	}
	var storeItems []session.QueueItem
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
		storeItems, _ = a.RT.Data.Store.ListQueue(ctx, parentID)
	}
	var opErr error
	var fromStore bool
	if err := a.callUISync(ctx, func() {
		srcView, picked := a.Views[parentID], (*session.QueueItem)(nil)
		if srcView != nil {
			picked = findQueueItemCopy(srcView.Queue, itemID)
		}
		if picked == nil {
			picked, fromStore = findQueueItemCopy(storeItems, itemID), true
		}
		if picked == nil {
			opErr = errors.New("queue item not found")
		} else if _, err := a.ResolveSessionModel(childID); err != nil {
			opErr = err
		} else if tv := a.ensureCollabSessionViewOnUI(childID); tv.Loading || tv.Truncating || tv.Compacting {
			opErr = errors.New("side-chat session is busy")
		} else if text, atts := deskmedia.RestoreAttachmentsFromMessage(&a.App, &state.ChatMessage{
			Mine: true, Text: picked.Text, DisplayText: picked.DisplayText, Images: picked.Attachments, FileRefs: picked.FileRefs,
		}); strings.TrimSpace(text) == "" && len(atts) == 0 {
			opErr = errors.New("queue item has no content")
		} else {
			prevMsgs, prevGen := len(tv.Messages), tv.QueueOpGen
			a.turns.SendMessageToViewWithDelivery(tv, false, text, atts, nil, commands.DeliveryDefault, false)
			if tv.Cancel == nil && tv.QueueOpGen == prevGen && len(tv.Messages) == prevMsgs {
				opErr = errors.New("side-chat session rejected forwarded message")
			} else {
				if srcView != nil && !fromStore {
					a.turns.RemoveQueueItem(srcView, itemID)
				}
				a.Signals.Notify(kit.DomainPanel, kit.DomainChat)
			}
		}
	}); err != nil {
		return err
	}
	if opErr == nil && fromStore && a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
		_ = a.RT.Data.Store.RemoveQueueItem(ctx, parentID, itemID)
	}
	return opErr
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
			ID: rec.ID, ParentID: rec.ParentSessionID, ChildSessionID: rec.ChildSessionID, ToolCallID: rec.ToolCallID,
			Origin: origin, Provider: rec.Provider, Agent: rec.Agent, Description: rec.Description,
			State: chattranscript.TaskCapsuleState(rec.State), Error: rec.Error, CurrentActivity: rec.CurrentActivity,
			ToolCallCount: rec.ToolCallCount, CanStop: !rec.IsProviderNative() && rec.State.IsActive(),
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
	if pluginRT := a.pluginRT.Load(); pluginRT != nil {
		argsRaw, _ := json.Marshal(args)
		a.spawnWorktreeOp(5*time.Second, func(ctx context.Context, _ *state.Runtime) {
			_, err := pluginRT.InvokeUIRPC(ctx, pluginID, "", 0, pluginapi.UIRPCRequest{
				SurfaceID: surfaceID, SessionID: sessionID, Method: method, Args: argsRaw,
			})
			logCollabErr(method, sessionID, err)
		})
	}
}

// applyExternalCommandData 在外部纯契约斜杠命令返回 panelSlotId 载荷时自动唤起对应右侧插件面板（如 /btw、/side）。
func (a *app) applyExternalCommandData(pluginID string, raw json.RawMessage) {
	pid := strings.TrimSpace(pluginID)
	var payload map[string]any
	if a == nil || pid == "" || len(raw) == 0 || json.Unmarshal(raw, &payload) != nil {
		return
	}
	slotID, _ := payload["panelSlotId"].(string)
	if slotID = strings.TrimSpace(slotID); slotID == "" ||
		a.handleSubagentPanelToggle(pid, slotID, payload) ||
		a.handleSideChatOpenPanelAction(pid, slotID, payload, map[string]any{}) ||
		a.handleCollabSubsessionOpenPanelAction(pid, slotID, payload, map[string]any{}) ||
		strings.ContainsAny(slotID, ": \t\r\n") {
		return
	}
	if extKind := "ext:" + pid + ":" + slotID; a.extUI != nil && a.extUI.HasPanelKind(extKind) {
		panelframe.LaunchPanelKind(&a.App, &a.panels.frame, state.PanelTabKind(extKind))
	}
}
func (a *app) handleCollabSubsessionOpenPanelAction(pluginID, panelTarget string, payload, res map[string]any) bool {
	if !strings.EqualFold(strings.TrimSpace(pluginID), collabsubagents.PluginID) ||
		(panelTarget != collabsubagents.PanelSlotID && panelTarget != prefs.CanonicalPanelKindSubagents) {
		return false
	}
	tid, _ := payload["taskId"].(string)
	if tid = cmp.Or(strings.TrimSpace(tid), strings.TrimSpace(fmt.Sprint(payload["id"]))); tid == "<nil>" {
		tid = ""
	}
	pid, _ := payload["parentSessionId"].(string)
	sid, _ := payload["sessionId"].(string)
	a.openSubagentTask(cmp.Or(pid, sid), tid)
	res["panel"] = prefs.CanonicalPanelKindSubagents
	if tid != "" {
		res["taskId"] = tid
	}
	return true
}

func (a *app) openSubagentTask(sessionID, taskID string) {
	if a == nil || !a.isPluginEnabled(collabsubagents.PluginID) {
		return
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), strings.TrimSpace(a.ActiveSessionID()))
	ref, tid, ok := turnhost.OpenSubagentTask(&a.App, a.panelCtrl, a.panels.subagentTabs, sid, taskID)
	if !ok || tid == "" {
		return
	}
	a.setSelectedSubagentTaskID(sid, tid)
	a.invokeCollabUIRPCAsync(collabsubagents.PluginID, fmt.Sprintf("%s:%d", prefs.CanonicalPanelKindSubagents, ref.ID), sid, collabsubagents.RPCSelectTask, map[string]any{
		"parentSessionId": sid, "taskId": tid, "sessionId": tid, "childSessionId": tid, "toolCallId": tid, "role": tid, "openPanel": false,
	})
}

// stopSubagentTask 经纯契约插件 UI RPC 取消指定子任务；插件运行时不可用时直接收敛宿主任务账本并停跑子会话。
func (a *app) stopSubagentTask(sessionID, taskID string) {
	if tid := strings.TrimSpace(taskID); a != nil && tid != "" {
		sid := cmp.Or(strings.TrimSpace(sessionID), strings.TrimSpace(a.ActiveSessionID()))
		if a.pluginRT.Load() != nil {
			a.invokeCollabUIRPCAsync(collabsubagents.PluginID, prefs.CanonicalPanelKindSubagents, sid, collabsubagents.RPCStopTask, map[string]any{"parentSessionId": sid, "taskId": tid})
			return
		}
		if a.RT != nil && a.RT.Collab != nil && a.RT.Collab.Tasks() != nil {
			if rec, ok := a.RT.Collab.Tasks().Cancel(tid, delivery.TaskStopAborted); ok && rec.ChildSessionID != "" && a.turns != nil {
				a.turns.StopSession(rec.ChildSessionID)
			}
		}
	}
}

// openSideChatSession 经多实例顶层面板键打开或聚焦目标侧边聊天标签。
func (a *app) openSideChatSession(parentID, sideID string) {
	if a != nil && a.isPluginEnabled(collabsidechat.PluginID) {
		a.handleSideChatOpenPanelAction(collabsidechat.PluginID, collabsidechat.PanelSlotID, map[string]any{
			"parentSessionId": cmp.Or(strings.TrimSpace(parentID), strings.TrimSpace(a.ActiveSessionID())),
			"sideSessionId":   strings.TrimSpace(sideID),
		}, map[string]any{})
	}
}

// onCollabSubsessionPluginDisabled 在三套轨道一协作插件停用时清理可能残留的宿主原生面板标签。
func (a *app) onCollabSubsessionPluginDisabled(pluginID string) {
	kind := state.PanelTabKind(map[string]string{
		collabsubagents.PluginID: prefs.CanonicalPanelKindSubagents,
		collabsidechat.PluginID:  prefs.CanonicalPanelKindSideChat,
	}[strings.TrimSpace(pluginID)])
	if a == nil || a.RT == nil || kind == "" {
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
