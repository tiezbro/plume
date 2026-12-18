// entry.go 定义 running 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package running

import (
	"context"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	"plume/internal/app/state"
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
	app  *state.App
	host *Host
}

func newView(a *state.App, h *Host) *view {
	return &view{app: a, host: h.orEmpty()}
}

// BuildRunningIndicatorFor 为指定 ChatPane 与会话视图渲染运行状态指示行。
func BuildRunningIndicatorFor(a *state.App, sv *state.SessionView, cp *state.ChatPane, turnMsgs []*state.ChatMessage, m *state.ChatMessage) {
	newView(a, nil).buildRunningIndicatorFor(sv, cp, turnMsgs, m)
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
	} else {
		sid = a.app.ActiveSessionID()
	}
	if sid != "" {
		return sid
	}
	return "blank:" + a.app.Prefs.SelectedProjectID
}
