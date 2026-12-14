// entry.go 定义 modelmenu 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package modelmenu

import (
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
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
	signals                     *kit.UISignals
	prefs                       *state.Preferences
	composer                    *state.ComposerUIState
	sessionWindows              func() map[string]*state.SessionPopoutWindow
	host                        *Host
	models                      func() []state.ComposerModel
	modelCatalogGen             func() uint64
	setModelIdx                 func(int)
	currentComposerModel        func() state.ComposerModel
	isModelStarred              func(string) bool
	savePreferences             func()
	reduceMotion                func() bool
	activePane                  func() *state.ChatPane
	isActivePane                func(*state.ChatPane) bool
	activeSessionID             func() string
	sessionView                 func(string) *state.SessionView
	findSession                 func(string) (session.Summary, bool)
	sessionCWD                  func(string) string
	applySessionModelChange     func(string, session.ModelChange)
	explicitSessionModelID      func(string) string
	modelIndexByID              func(string) int
	modelIndexForSession        func(string) int
	thinkingEffortForSession    func(string) llm.ThinkingEffort
	setLastChosenThinkingEffort func(string)
	projectModelOverrideFor     func(string) (state.ProjectModelOverride, bool)
	mainWindow                  func() *state.WindowScope
	windowForPane               func(*state.ChatPane) *state.WindowScope
	paneScopeFor                func(*state.ChatPane) *state.PaneScope
	activePaneScope             func() *state.PaneScope
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	if a == nil {
		return &view{host: host}
	}
	return &view{
		signals:              &a.Signals,
		prefs:                &a.Prefs,
		composer:             &a.Composer,
		sessionWindows:       func() map[string]*state.SessionPopoutWindow { return a.SessionWindows },
		host:                 host,
		models:               func() []state.ComposerModel { return a.Models },
		modelCatalogGen:      func() uint64 { return a.ModelCatalogGen },
		setModelIdx:          func(index int) { a.ModelIdx = index },
		currentComposerModel: func() state.ComposerModel { return a.CurrentComposerModel(a.ModelIdx) },
		isModelStarred:       a.IsModelStarred,
		savePreferences:      a.SavePreferences,
		reduceMotion:         a.ReduceMotion,
		activePane:           a.ActivePane,
		isActivePane:         a.IsActivePane,
		activeSessionID:      a.ActiveSessionID,
		sessionView: func(sessionID string) *state.SessionView {
			if sessionID == "" {
				return a.Draft
			}
			return a.Views[sessionID]
		},
		findSession: a.FindSession,
		sessionCWD:  a.SessionCWD,
		applySessionModelChange: func(id string, change session.ModelChange) {
			for i := range a.Sessions {
				if a.Sessions[i].ID == id {
					change.Apply(&a.Sessions[i])
					break
				}
			}
		},
		explicitSessionModelID:      a.ExplicitSessionModelIDFor,
		modelIndexByID:              a.ModelIndexByID,
		modelIndexForSession:        a.ModelIndexForSession,
		thinkingEffortForSession:    a.ThinkingEffortForSession,
		setLastChosenThinkingEffort: func(v string) { a.LastChosenThinkingEffort = v },
		projectModelOverrideFor: func(cwd string) (state.ProjectModelOverride, bool) {
			if a.ProjectModelOverrideFor == nil {
				return state.ProjectModelOverride{}, false
			}
			return a.ProjectModelOverrideFor(cwd), true
		},
		mainWindow:      a.MainWindow,
		windowForPane:   a.WindowForPane,
		paneScopeFor:    a.PaneScopeFor,
		activePaneScope: a.ActivePaneScope,
	}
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

func BuildModelTrigger(a *state.App, h *Host, compact bool) {
	newView(a, h).buildModelTriggerFor(compact, a.ActivePane())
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

func ComposerModelTriggerLabel(a *state.App, h *Host) (state.ComposerModel, string) {
	return newView(a, h).composerModelTriggerLabel()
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
