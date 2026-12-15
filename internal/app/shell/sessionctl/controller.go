// Package sessionctl 管理会话导航、历史栈、双分屏焦点切换、草稿与引用存取、以及异步导出与附件接入。
// controller.go 定义会话控制器入口，显式持有主线程状态指针，不依赖顶层壳层或窗口生命周期。
package sessionctl

import (
	chatcomposer "plume/internal/app/chat/composer"
	deskwin "plume/internal/app/desktop/windows"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/infra/locales"
)

// Controller 封装主线程会话导航、草稿、引用与导出/附件编排。
type Controller struct {
	App                         *state.App
	IsPanelOpen                 func() bool
	PersistPanelScope           func(sessionID string)
	ActivatePanelScope          func(sessionID string)
	PreserveSplitPanelOpenState func(prevOpen, enteredSplit bool)
	SyncOpenPanels              func(force bool)
	SyncStageGeometry           func()
	OnSessionLoaded             func(sessionID string)
	OnSplitPaneFocusChanged     func(sessionID string)
	OnSplitSessionOpened        func(sessionID string)
	PublishSessionLifecycle     func(kind, sessionID, paneID string)
	SidebarProj                 *sidebarproj.Host
	SidebarSess                 *sidebarsess.Host
	DeskWin                     *deskwin.Host
	ChatComposer                *chatcomposer.Host
	selectionWrites             map[selectionKey]*selectionWrites
	selectionRevision           uint64
	reloadGeneration            uint64

	lastTitleSID  map[string]string
	lastTitleSeen map[string]bool
}

// New 构造会话控制器。
func New(app *state.App) *Controller {
	return &Controller{App: app}
}

// SessionTitleByID 返回指定会话的展示标题，缺省回落到本地化新会话占位文案。
func (s *Controller) SessionTitleByID(id string) string {
	for _, item := range s.App.Sessions {
		if item.ID == id && item.Title != "" {
			return item.Title
		}
	}
	return locales.TrayNewSessionFallback()
}

// SessionTitleOrFallback 使用指定语言包返回会话标题或占位文案。
func (s *Controller) SessionTitleOrFallback(sessionID string, m locales.Messages) string {
	if t := s.SessionTitleByID(sessionID); t != "" {
		return t
	}
	return m.TrayNewSessionFallback()
}

// CurrentTitle 返回当前主会话的标题。
func (s *Controller) CurrentTitle(m locales.Messages) string {
	return s.SessionTitleOrFallback(s.App.CurrentID, m)
}

// HasActiveChatTitle 说明顶行是否应显示对话标题或项目面包屑：无项目空白欢迎页不显示。
func (s *Controller) HasActiveChatTitle() bool {
	return s.App.CurrentID != "" ||
		(s.App.Draft != nil && len(s.App.Draft.Messages) > 0) ||
		s.App.CurrentProject() != nil
}
