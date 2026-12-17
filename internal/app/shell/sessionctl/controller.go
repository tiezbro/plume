// Package sessionctl 管理会话导航、历史栈、双分屏焦点切换、草稿与引用存取、
// 归档与删除统一收尾、受管工作树异步编排以及异步导出与附件接入。
// controller.go 定义会话控制器入口，显式持有主线程状态指针与跨包窄回调，不反向依赖壳层根包或其他控制器。
package sessionctl

import (
	"context"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatcomposer "plume/internal/app/chat/composer"
	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	wt "plume/internal/core/workspace/gitutil/worktree"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
)

// Controller 封装主线程会话导航、草稿、归档/删除收尾、工作树异步协调与导出/附件编排。
// 所有可变字段均由 UI 主线程独占访问，零互斥锁。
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

	// 跨包与外部域协同窄回调（由组合根单向注入，禁止经组合根绕回 sessionctl）。
	OnWorkspaceMutated       func(cwd string, paths ...string)
	OnSessionDeletedUI       func(sessionID string)
	ForgetTurnSyncSession    func(sessionID string)
	ClearSubagentTabs        func(sessionID string)
	OnSessionArchivedRuntime func(sessionID string)
	OnStageSessionDeleted    func(sessionID string)
	OnStageSessionArchived   func(sessionID string, archived bool)
	PublishLifecycleHook     func(ev pluginapi.HookEvent)
	PublishObservation       func(topic, sessionID string, payload any)
	OnSessionOpenedNotify    func(sessionID string)
	OnSessionDeletedNotify   func(sessionID string)

	// 受管工作树单实例协调器与可选初始化/错误上报回调。
	Worktree          *wt.Coordinator
	RunWorktreeInit   func(ctx context.Context, req corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error)
	OnWorktreeOpError func(op, sessionID string, err error)

	SidebarProj  *sidebarproj.Host
	SidebarSess  *sidebarsess.Host
	DeskWin      *deskwin.Host
	ChatComposer *chatcomposer.Host
	PanelFiles   *panelfiles.Host
	PanelGit     *panelgit.Host
	PanelPreview *panelpreview.Host

	selectionWrites   map[selectionKey]*selectionWrites
	selectionRevision uint64
	reloadGeneration  uint64
	deletedSessionIDs map[string]bool

	lastTitleSID  map[string]string
	lastTitleSeen map[string]bool

	// 主线程独占的按会话工作树归档/恢复世代号、在途取消句柄与串行化尾通道（零锁防竞态）。
	worktreeArchiveGen    map[string]uint64
	worktreeArchiveCancel map[string]context.CancelFunc
	worktreeSessionTail   map[string]chan struct{}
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
