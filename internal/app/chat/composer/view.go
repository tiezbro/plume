// view.go 定义 composer 包收窄后的内部视图上下文与入口解包构造，避免结构体直接持有 *state.App。
package composer

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/modelmenu"
	chatrun "plume/internal/app/chat/running"
	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

type view struct {
	getRT            func() *state.Runtime
	signals          *kit.UISignals
	prefs            *state.Preferences
	composer         *state.ComposerUIState
	agentRuntime     *state.AgentRuntimeState
	hostBridge       *state.HostBridgeState
	sessionWindows   func() map[string]*state.SessionPopoutWindow
	chatSplit        *state.ChatSplitState
	gateway          *magpie.Gateway
	discardDraftView func(func(*state.SessionView)) bool
	host             *Host

	dataDir                  func() string
	currentID                func() string
	sessions                 func() []session.Summary
	sessionView              func(string) *state.SessionView
	sessionCWD               func(string) string
	currentSessionCWD        func() string
	reduceMotion             func() bool
	chatMaxWidth             func() float32
	resolvedCodeFont         func() string
	nativeUIEnabled          func() bool
	activePane               func() *pane.ChatPane
	visiblePanes             func() []*pane.ChatPane
	isActivePane             func(*pane.ChatPane) bool
	viewForPane              func(*pane.ChatPane) *state.SessionView
	currentView              func() *state.SessionView
	mainWindow               func() *state.WindowScope
	currentWindow            func() *state.WindowScope
	windowForPane            func(*pane.ChatPane) *state.WindowScope
	paneScopeFor             func(*pane.ChatPane) *state.PaneScope
	envCardStateFor          func(*pane.ChatPane) *envview.State
	activeModel              func() (state.ComposerModel, bool)
	modelForSession          func(string) (state.ComposerModel, bool)
	canSubmitToSession       func(string) bool
	findSession              func(string) (session.Summary, bool)
	projectForSession        func(string) *project.Project
	selectDraftProject       func(string)
	savePreferences          func()
	resetDraftModelSelection func()
	syncKeepAwake            func()
	savePaneDraft            func(*pane.ChatPane)
	pushToast                func(ui.Toast)
	openLocalPath            func(string)
	openSettings             func(state.SettingsSectionID)
	openImageLightboxFor     func(paneID string, images []state.LightboxImage, index int)

	// 子包视图装配桥接回调（在入口 newView 处绑定 a，避免结构体持有 *state.App）
	modelForPane                       func(*pane.ChatPane) (state.ComposerModel, bool)
	composerModelTriggerLabelFor       func(*pane.ChatPane) (state.ComposerModel, string)
	thinkingEffortForPane              func(*pane.ChatPane) llm.ThinkingEffort
	buildReadOnlyModelBadgeFor         func(*pane.ChatPane, string)
	buildModelTriggerFor               func(bool, *pane.ChatPane)
	buildThinkingTriggerFor            func(bool, *pane.ChatPane)
	buildPermissionTriggerFor          func(bool, *pane.ChatPane)
	buildApprovalBannerFor             func(*pane.ChatPane)
	approvalBannerSuppressesInlineCard func(*pane.ChatPane) bool
	hasHandedOffStripForSession        func(string) bool
	buildHandedOffStripForSession      func(locales.Messages, string, string)
	hasDockedComposerPlan              func(*state.SessionView, string) bool
	buildDockedComposerPlanLive        func(*state.SessionView, func() bool)
	hasOpenSessionTodos                func(*state.SessionView) bool
	buildInlineTodoCardLive            func(*state.SessionView, func() float32, func() bool)
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	if a == nil {
		return &view{host: host}
	}
	return &view{
		getRT:            func() *state.Runtime { return a.RT },
		signals:          &a.Signals,
		prefs:            &a.Prefs,
		composer:         &a.Composer,
		agentRuntime:     &a.AgentRuntime,
		hostBridge:       &a.Host,
		sessionWindows:   func() map[string]*state.SessionPopoutWindow { return a.SessionWindows },
		chatSplit:        &a.ChatSplit,
		gateway:          &a.Gateway,
		discardDraftView: a.DiscardDraftView,
		host:             host,

		dataDir:                  func() string { return a.DataDir },
		currentID:                func() string { return a.CurrentID },
		sessions:                 func() []session.Summary { return a.Sessions },
		sessionView:              func(id string) *state.SessionView { return a.Views[id] },
		sessionCWD:               a.SessionCWD,
		currentSessionCWD:        a.CurrentSessionCWD,
		reduceMotion:             a.ReduceMotion,
		chatMaxWidth:             a.ChatMaxWidth,
		resolvedCodeFont:         a.ResolvedCodeFont,
		nativeUIEnabled:          a.NativeUIEnabled,
		activePane:               a.ActivePane,
		visiblePanes:             a.VisiblePanes,
		isActivePane:             a.IsActivePane,
		viewForPane:              a.ViewForPane,
		currentView:              a.CurrentView,
		mainWindow:               a.MainWindow,
		currentWindow:            a.CurrentWindow,
		windowForPane:            a.WindowForPane,
		paneScopeFor:             a.PaneScopeFor,
		envCardStateFor:          a.EnvCardStateFor,
		activeModel:              a.ActiveModel,
		modelForSession:          a.ModelForSession,
		canSubmitToSession:       a.CanSubmitToSession,
		findSession:              a.FindSession,
		projectForSession:        a.ProjectForSession,
		selectDraftProject:       a.SelectDraftProject,
		savePreferences:          a.SavePreferences,
		resetDraftModelSelection: a.ResetDraftModelSelection,
		syncKeepAwake:            a.SyncKeepAwake,
		savePaneDraft:            a.SavePaneDraft,
		pushToast:                a.PushToast,
		openLocalPath:            a.OpenLocalPath,
		openSettings:             a.OpenSettings,
		openImageLightboxFor:     a.OpenImageLightboxFor,

		modelForPane: func(cp *pane.ChatPane) (state.ComposerModel, bool) {
			return modelmenu.ModelForPane(a, host.ModelMenu, cp)
		},
		composerModelTriggerLabelFor: func(cp *pane.ChatPane) (state.ComposerModel, string) {
			return modelmenu.ComposerModelTriggerLabelFor(a, host.ModelMenu, cp)
		},
		thinkingEffortForPane: func(cp *pane.ChatPane) llm.ThinkingEffort {
			return modelmenu.ThinkingEffortForPane(a, host.ModelMenu, cp)
		},
		buildReadOnlyModelBadgeFor: func(cp *pane.ChatPane, tip string) {
			modelmenu.BuildReadOnlyModelBadgeFor(a, host.ModelMenu, cp, tip)
		},
		buildModelTriggerFor: func(compact bool, cp *pane.ChatPane) {
			modelmenu.BuildModelTriggerFor(a, host.ModelMenu, compact, cp)
		},
		buildThinkingTriggerFor: func(iconOnly bool, cp *pane.ChatPane) {
			chatrun.BuildThinkingTriggerFor(a, host.Running, iconOnly, cp)
		},
		buildPermissionTriggerFor: func(iconOnly bool, cp *pane.ChatPane) {
			chattools.BuildPermissionTriggerFor(a, host.Tools, iconOnly, cp)
		},
		buildApprovalBannerFor: func(cp *pane.ChatPane) {
			chattools.BuildApprovalBannerFor(a, host.Tools, cp)
		},
		approvalBannerSuppressesInlineCard: func(cp *pane.ChatPane) bool {
			return chattools.ApprovalBannerSuppressesInlineCard(a, cp)
		},
		hasHandedOffStripForSession: func(sid string) bool {
			return cards.HasHandedOffStripForSession(a, sid)
		},
		buildHandedOffStripForSession: func(m locales.Messages, paneID, sid string) {
			cards.BuildHandedOffStripForSession(a, host.Cards, m, paneID, sid)
		},
		hasDockedComposerPlan: func(sv *state.SessionView, sid string) bool {
			return cards.HasDockedComposerPlan(a, sv, sid)
		},
		buildDockedComposerPlanLive: func(sv *state.SessionView, suppressedFn func() bool) {
			cards.BuildDockedComposerPlanLive(a, host.Cards, sv, suppressedFn)
		},
		hasOpenSessionTodos: func(sv *state.SessionView) bool {
			return cards.HasOpenSessionTodos(a, sv)
		},
		buildInlineTodoCardLive: func(sv *state.SessionView, colWFn func() float32, suppressedFn func() bool) {
			cards.BuildInlineTodoCardLive(a, host.Cards, sv, colWFn, suppressedFn)
		},
	}
}

func (a *view) runtime() *state.Runtime {
	if a == nil || a.getRT == nil {
		return nil
	}
	return a.getRT()
}

func (a *view) watchDomains(ds ...kit.UIDomain) {
	if a == nil || a.signals == nil {
		return
	}
	for _, d := range ds {
		_ = a.signals.Watch(d)
	}
}

func (a *view) reducedReader(r ui.Reader[theme.Palette]) func() bool {
	pr := theme.ReducedOf(r)
	return func() bool { return (a != nil && a.reduceMotion != nil && a.reduceMotion()) || pr() }
}
