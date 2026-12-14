// entry.go 定义 filelink 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package filelink

import (
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
)

// Host 定义文件签解析、预览打开与多窗口刷新所需的最小跨大域回调契约。
type Host struct {
	IsPluginEnabled       func(pluginID string) bool
	NotifyPopoutWindows   func()
	OpenFilePreviewAtLine func(filePath string, line int)
	OpenURL               func(rawURL, sessionID string, forceExternal bool) error
	PreviewRelPath        func(clean string) string
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                     *state.Runtime
	signals                *kit.UISignals
	prefs                  *state.Preferences
	composer               *state.ComposerUIState
	hostBridge             *state.HostBridgeState
	host                   *Host
	dataDir                string
	hasOpenExternalURL     func() bool
	activeSessionID        func() string
	sessionView            func(string) *state.SessionView
	findSession            func(string) (session.Summary, bool)
	projectForSession      func(string) *project.Project
	findProjectByPath      func(string) (*project.Project, int)
	currentProject         func() *project.Project
	currentWindow          func() *state.WindowScope
	windowPopout           func() *state.SessionPopoutWindow
	windowPopoutPaneID     func() string
	isPopoutPaneID         func(string) bool
	openLocalPath          func(string)
	pushToast              func(ui.Toast)
	workspaceCacheEntryFor func(string) *state.WorkspaceCacheEntry
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	if a == nil {
		return &view{host: host}
	}
	return &view{
		rt:                 a.RT,
		signals:            &a.Signals,
		prefs:              &a.Prefs,
		composer:           &a.Composer,
		hostBridge:         &a.Host,
		host:               host,
		dataDir:            a.DataDir,
		hasOpenExternalURL: func() bool { return a.OpenExternalURL != nil },
		activeSessionID:    a.ActiveSessionID,
		sessionView: func(sessionID string) *state.SessionView {
			if sessionID == "" {
				return a.Draft
			}
			return a.Views[sessionID]
		},
		findSession:            a.FindSession,
		projectForSession:      a.ProjectForSession,
		findProjectByPath:      a.FindProjectByPath,
		currentProject:         a.CurrentProject,
		currentWindow:          a.CurrentWindow,
		windowPopout:           a.WindowPopout,
		windowPopoutPaneID:     a.WindowPopoutPaneID,
		isPopoutPaneID:         a.IsPopoutPaneID,
		openLocalPath:          a.OpenLocalPath,
		pushToast:              a.PushToast,
		workspaceCacheEntryFor: a.WorkspaceCacheEntryFor,
	}
}

// BuildFileCandidatesPopover 渲染当前窗口同名模糊文件签的候选路径浮层（委托至 BuildFileCandidatesPopoverFor）。
func BuildFileCandidatesPopover(a *state.App, h *Host) {
	BuildFileCandidatesPopoverFor(a, h, a.CurrentWindow())
}

// BuildFileCandidatesPopoverFor 为指定窗口作用域渲染同名模糊文件签的候选路径浮层。
func BuildFileCandidatesPopoverFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildFileCandidatesPopoverFor(win)
}

// BuildFileRefPreviewTooltip 按激活窗格会话构建文件签悬停提示。
func BuildFileRefPreviewTooltip(a *state.App, dest, cwd string) func(tip ui.Element) {
	return newView(a, nil).buildFileRefPreviewTooltip(dest, cwd)
}

// BuildFileRefPreviewTooltipFor 按显式 (cwd, sessionID) 构建文件签悬停提示。
func BuildFileRefPreviewTooltipFor(a *state.App, dest, cwd, sessionID string) func(tip ui.Element) {
	return newView(a, nil).buildFileRefPreviewTooltipFor(dest, cwd, sessionID)
}

// BuildMarkdownLinkContextMenu 按激活窗格会话构建文件签或外链右键菜单。
func BuildMarkdownLinkContextMenu(a *state.App, h *Host, m *ui.Menu, dest, cwd string) {
	newView(a, h).buildMarkdownLinkContextMenu(m, dest, cwd)
}

// BuildMarkdownLinkContextMenuFor 按显式 (cwd, sessionID) 构建文件签或外链右键菜单。
func BuildMarkdownLinkContextMenuFor(a *state.App, h *Host, m *ui.Menu, dest, cwd, sessionID string) {
	newView(a, h).buildMarkdownLinkContextMenuFor(m, dest, cwd, sessionID)
}

// FilterSafeCandidatePaths 过滤同名候选中越界、敏感或数据目录内的路径。
func FilterSafeCandidatePaths(a *state.App, cands []string) []string {
	return newView(a, nil).filterSafeCandidatePaths(cands)
}

// HandleMarkdownLinkClick 按激活窗格会话处理文件签、同名候选签或外链点击。
func HandleMarkdownLinkClick(a *state.App, h *Host, dest, cwd string) {
	newView(a, h).handleMarkdownLinkClick(dest, cwd)
}

// HandleMarkdownLinkClickFor 按显式 (cwd, sessionID) 处理文件签、同名候选签或外链点击。
func HandleMarkdownLinkClickFor(a *state.App, h *Host, dest, cwd, sessionID string) {
	newView(a, h).handleMarkdownLinkClickFor(dest, cwd, sessionID)
}

// InvalidateFileExistCache 全量失效文件存在性与文件签解析缓存并触发后台索引刷新。
func InvalidateFileExistCache(a *state.App, h *Host) {
	newView(a, h).invalidateFileExistCache()
}

// InvalidateFileExistCacheForCWD 仅失效指定工作目录对应的缓存槽位并触发后台索引刷新。
func InvalidateFileExistCacheForCWD(a *state.App, h *Host, cwd string) {
	newView(a, h).invalidateFileExistCacheForCWD(cwd)
}

// IsMessageQuietForFuzzyFileRef 判断激活会话指定消息是否已超过 300ms 流式停等窗。
func IsMessageQuietForFuzzyFileRef(a *state.App, msgID int, now time.Time) bool {
	return newView(a, nil).isMessageQuietForFuzzyFileRef(msgID, now)
}

// IsMessageQuietForFuzzyFileRefFor 判断指定 sessionID 的消息是否已超过 300ms 流式停等窗。
func IsMessageQuietForFuzzyFileRefFor(a *state.App, sessionID string, msgID int, now time.Time) bool {
	return newView(a, nil).isMessageQuietForFuzzyFileRefFor(sessionID, msgID, now)
}

// ParseWorkspaceFileRef 按激活窗格会话同步解析可达路径（允许 git ls-files 模糊查找）。
func ParseWorkspaceFileRef(a *state.App, h *Host, cwd, raw string) state.WorkspaceFileRef {
	return newView(a, h).parseWorkspaceFileRef(cwd, raw)
}

// ParseWorkspaceFileRefFor 按激活窗格会话同步解析可达路径，可控制是否启用模糊查找。
func ParseWorkspaceFileRefFor(a *state.App, h *Host, cwd, raw string, allowFuzzy bool) state.WorkspaceFileRef {
	return newView(a, h).parseWorkspaceFileRefFor(cwd, raw, allowFuzzy)
}

// ParseWorkspaceFileRefForSession 按显式 (cwd, sessionID) 同步解析可达路径，避免跨分屏串用项目扩展目录。
func ParseWorkspaceFileRefForSession(a *state.App, h *Host, cwd, sessionID, raw string, allowFuzzy bool) state.WorkspaceFileRef {
	return newView(a, h).parseWorkspaceFileRefForSession(cwd, sessionID, raw, allowFuzzy)
}

// ResolveAbsoluteLocalFileRef 将回复中提及的本机绝对路径识别为只读文件签。
func ResolveAbsoluteLocalFileRef(a *state.App, rawPath string, line, endLine int) state.WorkspaceFileRef {
	return newView(a, nil).resolveAbsoluteLocalFileRef(rawPath, line, endLine)
}

// ResolveWorkspaceFileRef 按激活窗格会话走多槽缓存与后台索引解析文件签。
func ResolveWorkspaceFileRef(a *state.App, cwd, raw string, ctx *ui.Context) state.WorkspaceFileRef {
	return newView(a, nil).resolveWorkspaceFileRef(cwd, raw, ctx)
}

// ResolveWorkspaceFileRefFor 按显式 (cwd, sessionID) 走多槽缓存与后台索引解析文件签。
func ResolveWorkspaceFileRefFor(a *state.App, cwd, sessionID, raw string, ctx *ui.Context) state.WorkspaceFileRef {
	return newView(a, nil).resolveWorkspaceFileRefFor(cwd, sessionID, raw, ctx)
}

// WorkspaceResolveRevision 返回激活窗格会话对应的文件解析修订号。
func WorkspaceResolveRevision(a *state.App) uint64 {
	return newView(a, nil).workspaceResolveRevision()
}

// WorkspaceResolveRevisionFor 返回指定 sessionID 对应的文件解析修订号。
func WorkspaceResolveRevisionFor(a *state.App, sessionID string) uint64 {
	return newView(a, nil).workspaceResolveRevisionFor(sessionID)
}

// WorkspaceResolveRevisionForCtx 在指定窗口上下文内返回响应式文件解析修订号，后台索引完成时自动唤醒订阅方。
func WorkspaceResolveRevisionForCtx(a *state.App, sessionID string, ctx *ui.Context) uint64 {
	return newView(a, nil).workspaceResolveRevisionForCtx(sessionID, ctx)
}
