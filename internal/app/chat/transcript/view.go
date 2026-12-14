// view.go 定义 transcript 包收窄后的内部视图上下文与入口解包构造，避免结构体直接持有 *state.App。
package transcript

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	chatmd "plume/internal/app/chat/markdown"
	chatrun "plume/internal/app/chat/running"
	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type view struct {
	rt             *state.Runtime
	signals        *kit.UISignals
	prefs          *state.Preferences
	composer       *state.ComposerUIState
	agentRuntime   *state.AgentRuntimeState
	hostBridge     *state.HostBridgeState
	chatSplit      *state.ChatSplitState
	chatPaneHandle *ui.Element
	errorText      *string
	host           *Host

	pluginSurfaces           func() *pluginsurface.State
	sessions                 func() []session.Summary
	currentID                func() string
	sessionCWD               func(string) string
	currentSessionCWD        func() string
	reduceMotion             func() bool
	chatMaxWidth             func() float32
	nativeUIEnabled          func() bool
	activePane               func() *pane.ChatPane
	visiblePanes             func() []*pane.ChatPane
	paneAtPoint              func(x, y float32) *pane.ChatPane
	ensurePanes              func() *pane.Manager
	viewForPane              func(*pane.ChatPane) *state.SessionView
	currentView              func() *state.SessionView
	currentWindow            func() *state.WindowScope
	windowForPane            func(*pane.ChatPane) *state.WindowScope
	hasPopoutModalOpen       func(string) bool
	envCardStateFor          func(*pane.ChatPane) *envview.State
	transcriptViewportFor    func(*pane.ChatPane, *state.SessionView) *state.TranscriptViewport
	findSession              func(string) (session.Summary, bool)
	resolveMessageModel      func(*pane.ChatPane, *state.SessionView, ...*state.ChatMessage) (string, string)
	holdTranscriptFor        func(*pane.ChatPane, *state.SessionView, time.Time, float32)
	requestRetryConfirmation func(paneID, sessionID string)
	openSettings             func(state.SettingsSectionID)
	openImageLightboxFor     func(paneID string, images []state.LightboxImage, index int)
	resolveWebViewTarget     func(*pane.ChatPane) (bool, string, func(mygo.WebViewOptions) *mygo.WebView)

	buildComposerFor                   func(cp *pane.ChatPane)
	buildComposerCenteredFor           func(centered bool, cp *pane.ChatPane)
	buildWelcomeFor                    func(cp *pane.ChatPane, buildCenter func())
	hasRightDockedPlan                 func(sv *state.SessionView, sid string) bool
	buildDockedTodoCardForPane         func(cp *pane.ChatPane, readSV func() *state.SessionView, readPaneH func() float32, envOpen func() bool)
	buildApprovalBannerFor             func(toolsHost *chattools.Host, cp *pane.ChatPane)
	approvalBannerSuppressesInlineCard func(cp *pane.ChatPane) bool
	hasVisiblePlanCard                 func(sv *state.SessionView, sid string) bool
	hasBlockingBackgroundWork          func(sid string) bool
	shouldEmbedPlanInTranscript        func(sv *state.SessionView, sid string) bool
	buildRunningIndicator              func(
		sv *state.SessionView,
		cp *pane.ChatPane,
		readTurnMsgs func() []*state.ChatMessage,
		readLast func() *state.ChatMessage,
		handoff *chatrun.HandoffState,
	)
	buildDeliveryRow                     func(m locales.Messages, spec cards.DeliveryRowSpec)
	buildDeliveryCard                    func(sv *state.SessionView, key string, turnMsgs []*state.ChatMessage)
	buildTranscriptTodoCard              func(sv *state.SessionView)
	buildToolGroupForLive                func(sv *state.SessionView, cp *pane.ChatPane, groupKey string, readMembers func() []state.ToolGroupMember, readTailLive func() bool)
	buildToolGroupFor                    func(sv *state.SessionView, cp *pane.ChatPane, groupKey string, members []state.ToolGroupMember, tailLive bool)
	buildToolMediaStripForGroup          func(sv *state.SessionView, cp *pane.ChatPane, sid, groupKey string, members []state.ToolGroupMember)
	buildToolMediaStripForGroupExcluding func(sv *state.SessionView, cp *pane.ChatPane, sid, groupKey string, members, exclude []state.ToolGroupMember)
	tryBuildPluginToolCard               func(m locales.Messages, req stateplugins.ToolCardReq)
	buildRetryRowForLive                 func(scopedKey func(string) string, reduced bool, m *state.ChatMessage, onHold func(time.Time, float32))
	markdownOptionsForPane               func(cp *pane.ChatPane, pal theme.Palette, cwd string, msgID int, kind chatmd.OptionKind) *markdown.Options
	transcriptItemsWindowed              func(sv *state.SessionView, vp *state.TranscriptViewport, running, showThinking, isChild bool) ([]state.TranscriptItem, int, int, int, []int)
	buildSentAttachmentContextMenu       func(att kit.SentAttachment, onPreview func(), menu *ui.Menu)
	openSentAttachmentTargetFor          func(sid string, att kit.SentAttachment, onPreview func())
}

func effectiveCardsHost(host *Host) *cards.Host {
	host = host.orEmpty()
	p := host.PluginSlotsHost
	hasPluginCards := p.MatchToolCard != nil || p.BuildToolCard != nil || p.MatchDeliveryRow != nil || p.BuildDeliveryRow != nil
	if !hasPluginCards {
		return host.Cards
	}
	var merged cards.Host
	if host.Cards != nil {
		merged = *host.Cards
	}
	if merged.MatchToolCard == nil {
		merged.MatchToolCard = p.MatchToolCard
	}
	if merged.BuildToolCard == nil {
		merged.BuildToolCard = p.BuildToolCard
	}
	if merged.MatchDeliveryRow == nil {
		merged.MatchDeliveryRow = p.MatchDeliveryRow
	}
	if merged.BuildDeliveryRow == nil {
		merged.BuildDeliveryRow = p.BuildDeliveryRow
	}
	return &merged
}

func (a *view) matchToolCard(req stateplugins.ToolCardReq) bool {
	if a == nil {
		return false
	}
	if ch := effectiveCardsHost(a.host); ch != nil && ch.MatchToolCard != nil {
		return ch.MatchToolCard(req)
	}
	return false
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	if a == nil {
		return &view{host: host}
	}
	cardsHost := effectiveCardsHost(host)
	return &view{
		rt:             a.RT,
		signals:        &a.Signals,
		prefs:          &a.Prefs,
		composer:       &a.Composer,
		agentRuntime:   &a.AgentRuntime,
		hostBridge:     &a.Host,
		chatSplit:      &a.ChatSplit,
		chatPaneHandle: &a.ChatPaneHandle,
		errorText:      &a.ErrorText,
		host:           host,

		pluginSurfaces:           func() *pluginsurface.State { return a.PluginSurfaces },
		sessions:                 func() []session.Summary { return a.Sessions },
		currentID:                func() string { return a.CurrentID },
		sessionCWD:               a.SessionCWD,
		currentSessionCWD:        a.CurrentSessionCWD,
		reduceMotion:             a.ReduceMotion,
		chatMaxWidth:             a.ChatMaxWidth,
		nativeUIEnabled:          a.NativeUIEnabled,
		activePane:               a.ActivePane,
		visiblePanes:             a.VisiblePanes,
		paneAtPoint:              a.PaneAtPoint,
		ensurePanes:              a.EnsurePanes,
		viewForPane:              a.ViewForPane,
		currentView:              a.CurrentView,
		currentWindow:            a.CurrentWindow,
		windowForPane:            a.WindowForPane,
		hasPopoutModalOpen:       a.HasPopoutModalOpen,
		envCardStateFor:          a.EnvCardStateFor,
		transcriptViewportFor:    a.TranscriptViewportFor,
		findSession:              a.FindSession,
		resolveMessageModel:      a.ResolveMessageModel,
		holdTranscriptFor:        a.HoldTranscriptFor,
		requestRetryConfirmation: a.RequestRetryConfirmation,
		openSettings:             a.OpenSettings,
		openImageLightboxFor:     a.OpenImageLightboxFor,
		resolveWebViewTarget: func(cp *pane.ChatPane) (bool, string, func(mygo.WebViewOptions) *mygo.WebView) {
			return state.ResolveSessionWebViewTarget(a, cp)
		},

		buildComposerFor: func(cp *pane.ChatPane) {
			composer.BuildComposerFor(a, host.Composer, cp)
		},
		buildComposerCenteredFor: func(centered bool, cp *pane.ChatPane) {
			composer.BuildComposerCenteredFor(a, host.Composer, centered, cp)
		},
		buildWelcomeFor: func(cp *pane.ChatPane, buildCenter func()) {
			chatrun.BuildWelcomeFor(a, host.Running, cp, buildCenter)
		},
		hasRightDockedPlan: func(sv *state.SessionView, sid string) bool {
			return cards.HasRightDockedPlan(a, sv, sid)
		},
		buildDockedTodoCardForPane: func(cp *pane.ChatPane, readSV func() *state.SessionView, readPaneH func() float32, envOpen func() bool) {
			cards.BuildDockedTodoCardForPane(a, host.Cards, cp, readSV, readPaneH, envOpen)
		},
		buildApprovalBannerFor: func(toolsHost *chattools.Host, cp *pane.ChatPane) {
			chattools.BuildApprovalBannerFor(a, toolsHost, cp)
		},
		approvalBannerSuppressesInlineCard: func(cp *pane.ChatPane) bool {
			return chattools.ApprovalBannerSuppressesInlineCard(a, cp)
		},
		hasVisiblePlanCard: func(sv *state.SessionView, sid string) bool {
			return cards.HasVisiblePlanCard(a, sv, sid)
		},
		hasBlockingBackgroundWork: func(sid string) bool {
			return cards.HasBlockingBackgroundWork(a, sid)
		},
		shouldEmbedPlanInTranscript: func(sv *state.SessionView, sid string) bool {
			return cards.ShouldEmbedPlanInTranscript(a, sv, sid)
		},
		buildRunningIndicator: func(
			sv *state.SessionView,
			cp *pane.ChatPane,
			readTurnMsgs func() []*state.ChatMessage,
			readLast func() *state.ChatMessage,
			handoff *chatrun.HandoffState,
		) {
			chatrun.BuildRunningIndicatorForLiveWithHandoff(a, sv, cp, readTurnMsgs, readLast, handoff)
		},
		buildDeliveryRow: func(m locales.Messages, spec cards.DeliveryRowSpec) {
			cards.BuildDeliveryRow(a, cardsHost, m, spec)
		},
		buildDeliveryCard: func(sv *state.SessionView, key string, turnMsgs []*state.ChatMessage) {
			cards.BuildDeliveryCard(a, host.Cards, sv, key, turnMsgs)
		},
		buildTranscriptTodoCard: func(sv *state.SessionView) {
			cards.BuildTranscriptTodoCard(a, host.Cards, sv)
		},
		buildToolGroupForLive: func(sv *state.SessionView, cp *pane.ChatPane, groupKey string, readMembers func() []state.ToolGroupMember, readTailLive func() bool) {
			chattools.BuildToolGroupForLive(a, host.Tools, sv, cp, groupKey, readMembers, readTailLive)
		},
		buildToolGroupFor: func(sv *state.SessionView, cp *pane.ChatPane, groupKey string, members []state.ToolGroupMember, tailLive bool) {
			chattools.BuildToolGroupFor(a, host.Tools, sv, cp, groupKey, members, tailLive)
		},
		buildToolMediaStripForGroup: func(sv *state.SessionView, cp *pane.ChatPane, sid, groupKey string, members []state.ToolGroupMember) {
			cards.BuildToolMediaStripForGroup(a, host.Cards, sv, cp, sid, groupKey, members)
		},
		buildToolMediaStripForGroupExcluding: func(sv *state.SessionView, cp *pane.ChatPane, sid, groupKey string, members, exclude []state.ToolGroupMember) {
			cards.BuildToolMediaStripForGroupExcluding(a, host.Cards, sv, cp, sid, groupKey, members, exclude)
		},
		tryBuildPluginToolCard: func(m locales.Messages, req stateplugins.ToolCardReq) {
			cards.TryBuildPluginToolCard(cardsHost, m, req)
		},
		buildRetryRowForLive: func(scopedKey func(string) string, reduced bool, m *state.ChatMessage, onHold func(time.Time, float32)) {
			cards.BuildRetryRowForLive(a, scopedKey, reduced, m, onHold)
		},
		markdownOptionsForPane: func(cp *pane.ChatPane, pal theme.Palette, cwd string, msgID int, kind chatmd.OptionKind) *markdown.Options {
			return chatmd.OptionsForPane(a, host.Markdown, cp, pal, cwd, msgID, kind)
		},
		transcriptItemsWindowed: func(sv *state.SessionView, vp *state.TranscriptViewport, running, showThinking, isChild bool) ([]state.TranscriptItem, int, int, int, []int) {
			return sessionTranscriptItemsWindowedForApp(a, sv, vp, running, showThinking, isChild)
		},
		buildSentAttachmentContextMenu: func(att kit.SentAttachment, onPreview func(), menu *ui.Menu) {
			composer.BuildSentAttachmentContextMenu(a, host.Composer, att, onPreview, menu)
		},
		openSentAttachmentTargetFor: func(sid string, att kit.SentAttachment, onPreview func()) {
			composer.OpenSentAttachmentTargetFor(a, host.Composer, sid, att, onPreview)
		},
	}
}

func (a *view) watchDomains(domains ...kit.UIDomain) {
	if a == nil || a.signals == nil {
		return
	}
	for _, d := range domains {
		_ = a.signals.Watch(d)
	}
}

func (a *view) paneCWD(cp *pane.ChatPane, sv *state.SessionView) string {
	if sid := paneSessionID(cp, sv); sid != "" {
		return a.sessionCWD(sid)
	}
	return a.currentSessionCWD()
}

func (a *view) reducedReader(r ui.Reader[theme.Palette]) func() bool {
	pr := theme.ReducedOf(r)
	return func() bool { return (a != nil && a.reduceMotion != nil && a.reduceMotion()) || pr() }
}

func (a *view) getErrorText() string {
	if a == nil || a.errorText == nil {
		return ""
	}
	return *a.errorText
}

func (a *view) clearErrorText() {
	if a != nil && a.errorText != nil {
		*a.errorText = ""
	}
}

func (a *view) setChatPaneHandle(el ui.Element) {
	if a != nil && a.chatPaneHandle != nil {
		*a.chatPaneHandle = el
	}
}

func (a *view) getPluginSurfaces() *pluginsurface.State {
	if a == nil || a.pluginSurfaces == nil {
		return nil
	}
	return a.pluginSurfaces()
}

func (a *view) addQuoteForPane(cp *pane.ChatPane, rawText, from string) {
	if cp == nil {
		cp = a.activePane()
	}
	if cp == nil || (cp.IsPrimary() && !a.composer.Panes.IsSplit()) {
		if a.host.AddQuote != nil {
			a.host.AddQuote(rawText, from)
			return
		}
		if cp == nil {
			return
		}
	}
	text := strings.TrimSpace(rawText)
	if text == "" {
		return
	}
	comp := cp.EnsureComposer()
	comp.NextQuoteID++
	comp.Quotes = append(comp.Quotes, state.DraftQuote{Id: fmt.Sprintf("%s-q-%d", cp.ID, comp.NextQuoteID), Text: text, From: from, PendingInsert: true})
	if comp.InputHandle.Valid() {
		comp.InputHandle.Focus()
	}
	a.signals.Notify(kit.DomainComposer)
	if cp.IsPopout() && cp.SessionID != "" && a.host.SyncSessionWindowDraft != nil {
		a.host.SyncSessionWindowDraft(cp.SessionID)
	}
}
