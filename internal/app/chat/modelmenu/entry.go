// entry.go 定义 modelmenu 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package modelmenu

import (
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

// Host 定义模型选择菜单与切换重发所需的最小跨大域回调契约。
type Host struct {
	SaveSelection        func(sessionID string, change session.ModelChange) bool
	Resend               func(view *state.SessionView, req *state.PendingModelResend)
	OpenProviderSettings func()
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

func ActiveThinkingEffort(a *state.App, h *Host) llm.ThinkingEffort {
	return a.ThinkingEffortForSession(a.CurrentID)
}

// BuildModelMenu 在主窗口当前激活窗格挂载模型选择菜单（兼容单窗/测试入口，委托至 BuildModelMenuFor）。
func BuildModelMenu(a *state.App, h *Host) {
	BuildModelMenuFor(a, h, a.MainWindow(), a.ActivePaneScope())
}

// BuildModelMenuFor 为指定窗口与持久窗格作用域挂载独立模型选择菜单，确保分屏与副窗互不串扰。
func BuildModelMenuFor(a *state.App, h *Host, win *state.WindowScope, ps *state.PaneScope) {
	newView(a, h).buildModelMenuFor(win, ps)
}

// BuildModelSwitchConfirmDialog 在主窗口挂载模型切换确认重发弹窗（委托至 BuildModelSwitchConfirmDialogFor）。
func BuildModelSwitchConfirmDialog(a *state.App, h *Host) {
	BuildModelSwitchConfirmDialogFor(a, h, a.MainWindow())
}

// BuildModelSwitchConfirmDialogFor 为指定窗口作用域挂载模型切换确认重发弹窗。
func BuildModelSwitchConfirmDialogFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildModelSwitchConfirmDialogFor(win)
}

// BuildModelTriggerFor 为指定 ChatPane 渲染模型切换触发按钮并绑定对应窗格锚点句柄。
func BuildModelTriggerFor(a *state.App, h *Host, compact bool, cp *state.ChatPane) {
	newView(a, h).buildModelTriggerFor(compact, cp)
}

// BuildReadOnlyModelBadgeFor 为子会话插话输入框渲染只读模型与思考档位徽章（不可切换，悬停提示原因）。
func BuildReadOnlyModelBadgeFor(a *state.App, h *Host, cp *state.ChatPane, tip string) {
	newView(a, h).buildReadOnlyModelBadgeFor(cp, tip)
}

func ChooseModel(a *state.App, h *Host, index int) {
	newView(a, h).chooseModel(index)
}

// ChooseModelForPane 为指定 ChatPane 绑定的会话切换模型，仅在命中激活窗格时同步全局 ModelIdx。
func ChooseModelForPane(a *state.App, h *Host, cp *state.ChatPane, index int) {
	newView(a, h).chooseModelForPane(cp, index)
}

func ChooseThinkingEffortForCurrent(a *state.App, h *Host, nextEffort llm.ThinkingEffort) {
	newView(a, h).chooseThinkingEffortForCurrent(nextEffort)
}

// ChooseThinkingEffortForPane 为指定 ChatPane 绑定的会话切换思考档位。
func ChooseThinkingEffortForPane(a *state.App, h *Host, cp *state.ChatPane, nextEffort llm.ThinkingEffort) {
	newView(a, h).chooseThinkingEffortForPane(cp, nextEffort)
}

// ComposerModelTriggerLabelFor 返回指定 ChatPane 生效模型及其展示名称。
func ComposerModelTriggerLabelFor(a *state.App, h *Host, cp *state.ChatPane) (state.ComposerModel, string) {
	return newView(a, h).composerModelTriggerLabelFor(cp)
}

func ConfirmModelSwitchAndResend(a *state.App, h *Host) {
	newView(a, h).confirmModelSwitchAndResendFor(a.MainWindow())
}

func EnsureModelMenuCache(a *state.App) *state.ModelMenuCache {
	return newView(a, nil).ensureModelMenuCache()
}

// ModelForPane 返回指定 ChatPane 当前生效的模型。
func ModelForPane(a *state.App, h *Host, cp *state.ChatPane) (state.ComposerModel, bool) {
	return newView(a, h).modelForPane(cp)
}

// ThinkingEffortForPane 返回指定 ChatPane 当前生效的思考档位。
func ThinkingEffortForPane(a *state.App, h *Host, cp *state.ChatPane) llm.ThinkingEffort {
	return newView(a, h).thinkingEffortForPane(cp)
}

func ToggleModelStar(a *state.App, id string) {
	newView(a, nil).toggleModelStar(id)
}
