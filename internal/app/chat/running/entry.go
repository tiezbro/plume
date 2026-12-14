// entry.go 定义 running 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package running

import (
	"context"

	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
)

// Host 定义欢迎页、思考档位菜单与运行指示行所需的最小跨大域回调契约。
type Host struct {
	ModelMenu          *chatmodelmenu.Host
	BuildComposer      func(centered bool)
	HasWelcomeLine     func() bool
	CurrentWelcomeLine func(locale string) (string, bool)
	RefreshWelcomeLine func(ctx context.Context, locale string)
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                          *state.Runtime
	signals                     *kit.UISignals
	prefs                       *state.Preferences
	composer                    *state.ComposerUIState
	chatSplit                   *state.ChatSplitState
	chatPaneHandle              *ui.Element
	hostBridge                  *state.HostBridgeState
	host                        *Host
	currentID                   func() string
	hasModels                   func() bool
	reduceMotion                func() bool
	activePane                  func() *state.ChatPane
	activeSessionID             func() string
	mainWindow                  func() *state.WindowScope
	windowForPane               func(*state.ChatPane) *state.WindowScope
	sessionCWD                  func(string) string
	resolveMessageModel         func(*state.ChatPane, *state.SessionView, ...*state.ChatMessage) (string, string)
	currentComposerModel        func() state.ComposerModel
	activeHumanRequestWaiting   func(string) (statewf.HumanRequestKind, string)
	modelForPane                func(*state.ChatPane) (state.ComposerModel, bool)
	thinkingEffortForPane       func(*state.ChatPane) llm.ThinkingEffort
	chooseThinkingEffortForPane func(*state.ChatPane, llm.ThinkingEffort)
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	if a == nil {
		return &view{host: host}
	}
	return &view{
		rt:                   a.RT,
		signals:              &a.Signals,
		prefs:                &a.Prefs,
		composer:             &a.Composer,
		chatSplit:            &a.ChatSplit,
		chatPaneHandle:       &a.ChatPaneHandle,
		hostBridge:           &a.Host,
		host:                 host,
		currentID:            func() string { return a.CurrentID },
		hasModels:            func() bool { return len(a.Models) > 0 },
		reduceMotion:         a.ReduceMotion,
		activePane:           a.ActivePane,
		activeSessionID:      a.ActiveSessionID,
		mainWindow:           a.MainWindow,
		windowForPane:        a.WindowForPane,
		sessionCWD:           a.SessionCWD,
		resolveMessageModel:  a.ResolveMessageModel,
		currentComposerModel: func() state.ComposerModel { return a.CurrentComposerModel(a.ModelIdx) },
		activeHumanRequestWaiting: func(sid string) (statewf.HumanRequestKind, string) {
			return chattools.ActiveHumanRequestWaitingForSession(a, sid)
		},
		modelForPane: func(cp *state.ChatPane) (state.ComposerModel, bool) {
			return chatmodelmenu.ModelForPane(a, host.ModelMenu, cp)
		},
		thinkingEffortForPane: func(cp *state.ChatPane) llm.ThinkingEffort {
			return chatmodelmenu.ThinkingEffortForPane(a, host.ModelMenu, cp)
		},
		chooseThinkingEffortForPane: func(cp *state.ChatPane, effort llm.ThinkingEffort) {
			chatmodelmenu.ChooseThinkingEffortForPane(a, host.ModelMenu, cp, effort)
		},
	}
}

func BuildRunningIndicator(a *state.App, sv *state.SessionView, turnMsgs []*state.ChatMessage, m *state.ChatMessage) {
	newView(a, nil).buildRunningIndicatorFor(sv, a.ActivePane(), turnMsgs, m)
}

// BuildRunningIndicatorFor 为指定 ChatPane 与会话视图渲染运行状态指示行。
func BuildRunningIndicatorFor(a *state.App, sv *state.SessionView, cp *state.ChatPane, turnMsgs []*state.ChatMessage, m *state.ChatMessage) {
	newView(a, nil).buildRunningIndicatorFor(sv, cp, turnMsgs, m)
}

// BuildRunningIndicatorLive 为流式追加回合消息挂载 Retained 响应式运行状态指示行，保持思考球、短语保持与读数缓走连续。
func BuildRunningIndicatorLive(a *state.App, sv *state.SessionView, readTurnMsgs func() []*state.ChatMessage, readMsg func() *state.ChatMessage) {
	newView(a, nil).buildRunningIndicatorReactive(sv, a.ActivePane(), readTurnMsgs, readMsg, nil)
}

// BuildRunningIndicatorForLive 为指定 ChatPane 挂载 Retained 响应式运行状态指示行。
func BuildRunningIndicatorForLive(a *state.App, sv *state.SessionView, cp *state.ChatPane, readTurnMsgs func() []*state.ChatMessage, readMsg func() *state.ChatMessage) {
	newView(a, nil).buildRunningIndicatorReactive(sv, cp, readTurnMsgs, readMsg, nil)
}

// BuildRunningIndicatorForLiveWithHandoff 在常规响应式运行指示行之上额外采集等待态快照，
// 供紧随其后顶替同一位置的首段流式正文做无空帧交叉淡出。
func BuildRunningIndicatorForLiveWithHandoff(
	a *state.App,
	sv *state.SessionView,
	cp *state.ChatPane,
	readTurnMsgs func() []*state.ChatMessage,
	readMsg func() *state.ChatMessage,
	handoff *HandoffState,
) {
	newView(a, nil).buildRunningIndicatorReactive(sv, cp, readTurnMsgs, readMsg, handoff)
}

// BuildThinkingMenu 在主窗口当前激活窗格挂载推理强度菜单（委托至 BuildThinkingMenuFor）。
func BuildThinkingMenu(a *state.App, h *Host) {
	BuildThinkingMenuFor(a, h, a.MainWindow(), a.ActivePaneScope())
}

// BuildThinkingMenuFor 为指定窗口与持久窗格作用域挂载独立推理强度菜单，确保分屏与副窗互不串扰。
func BuildThinkingMenuFor(a *state.App, h *Host, win *state.WindowScope, ps *state.PaneScope) {
	newView(a, h).buildThinkingMenuFor(win, ps)
}

func BuildThinkingTrigger(a *state.App, h *Host, iconOnly bool) {
	newView(a, h).buildThinkingTriggerFor(iconOnly, a.ActivePane())
}

// BuildThinkingTriggerFor 为指定 ChatPane 渲染推理强度触发按钮。
func BuildThinkingTriggerFor(a *state.App, h *Host, iconOnly bool, cp *state.ChatPane) {
	newView(a, h).buildThinkingTriggerFor(iconOnly, cp)
}

func BuildWelcome(a *state.App, h *Host) {
	newView(a, h).buildWelcomeFor(a.ActivePane(), nil)
}

// BuildWelcomeFor 为指定 ChatPane 渲染空会话欢迎页；buildComposer 非空时用于渲染该窗格的居中输入框。
func BuildWelcomeFor(a *state.App, h *Host, cp *state.ChatPane, buildComposer func()) {
	newView(a, h).buildWelcomeFor(cp, buildComposer)
}

func paneScopedKey(cp *state.ChatPane, name string) string {
	if cp != nil {
		return cp.ScopedKey(name)
	}
	return name
}

// paneSessionMotionScope 返回触发器槽位的会话隔离键：切会话或切空白页项目时跳过翻落动效，同会话手动调整时保留。
func (a *view) paneSessionMotionScope(cp *state.ChatPane) string {
	var sid string
	if cp != nil {
		sid = cp.SessionID
	} else if a != nil && a.activeSessionID != nil {
		sid = a.activeSessionID()
	}
	if sid != "" {
		return sid
	}
	if a != nil && a.prefs != nil {
		return "blank:" + a.prefs.SelectedProjectID
	}
	return "blank:"
}
