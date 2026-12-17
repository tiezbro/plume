// session_lifecycle.go 承接会话归档/删除唯一收尾链、生命周期事件分派、独立面板目录同步与工作区变更通知。
// 核心入口为 OnSessionArchivedOrDeleted、PublishSessionLifecycle、PublishSidebarSessionLifecycle 与 SyncPopoutPanelsForCWD。
package sessionctl

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	pluginruntime "plume/internal/plugin/runtime"
)

// SyncPopoutPanelsForCWD 同步工作目录与 cleanScope 重叠的非当前会话独立面板弹出窗（文件、Git 与预览）。
// 须在 UI 主线程调用。
func (s *Controller) SyncPopoutPanelsForCWD(cleanScope string) {
	if s == nil || s.App == nil || cleanScope == "" {
		return
	}
	app := s.App
	overlaps := func(dir string) bool {
		if dir == "" {
			return false
		}
		aDir := filepath.Clean(cleanScope)
		bDir := filepath.Clean(dir)
		if aDir == bDir {
			return true
		}
		sep := string(filepath.Separator)
		if r, err := filepath.Rel(aDir, bDir); err == nil && r != ".." && !strings.HasPrefix(r, ".."+sep) {
			return true
		}
		if r, err := filepath.Rel(bDir, aDir); err == nil && r != ".." && !strings.HasPrefix(r, ".."+sep) {
			return true
		}
		return false
	}
	for _, ref := range deskwin.PopoutTabRefs(s.DeskWin) {
		if ref.Owner.SessionID == app.CurrentID {
			continue
		}
		switch state.PanelTabKind(ref.Kind) {
		case state.PanelFiles:
			if s.PanelFiles == nil {
				continue
			}
			if cwd := app.SessionCWD(ref.Owner.SessionID); overlaps(cwd) {
				var extra []string
				if proj := app.ProjectForSession(ref.Owner.SessionID); proj != nil {
					extra = proj.ExtraFolders()
				}
				panelfiles.RebindTab(app, s.PanelFiles, ref.ID, cwd, extra, true)
			}
		case state.PanelGit:
			if s.PanelGit == nil {
				continue
			}
			if cwd := app.SessionCWD(ref.Owner.SessionID); overlaps(cwd) {
				panelgit.RefreshTab(app, s.PanelGit, ref.ID, cwd, true)
			}
		case state.PanelPreview:
			if s.PanelPreview == nil {
				continue
			}
			panelpreview.RefreshTabIfChanged(app, s.PanelPreview, ref.ID)
		}
	}
}

// NotifyWorkspaceMutated 通知轮次同步屏障指定工作目录下的文件集合已发生变更。
func (s *Controller) NotifyWorkspaceMutated(cwd string, paths ...string) {
	if s == nil || s.OnWorkspaceMutated == nil || strings.TrimSpace(cwd) == "" {
		return
	}
	s.OnWorkspaceMutated(cwd, paths...)
}

// NotifyBranchWorkspaceMutated 通知轮次同步屏障目标工作目录的 Git 分支引用（.git/HEAD）已切换。
func (s *Controller) NotifyBranchWorkspaceMutated(cwd string) {
	s.NotifyWorkspaceMutated(cwd, ".git/HEAD")
}

// OnSessionArchivedOrDeleted 在 UI 主线程按固定业务顺序完成单个会话归档或删除收尾：
// 1) 删除：清理脚本与待答 Elicitation、遗忘同步屏障会话、解除子代理页签绑定；
// 2) 首次归档（!wasArchived）：保留活动轮次自然收尾，同步收束归档期脚本终端与后台任务；
// 3) 统一关闭关联独立窗口并同步分屏舞台；
// 4) 仅发布一次对应的归档或删除生命周期事件并驱动工作树清理。
func (s *Controller) OnSessionArchivedOrDeleted(sid string, deleted, wasArchived bool) {
	if s == nil || s.App == nil {
		return
	}
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return
	}
	if deleted {
		if s.OnSessionDeletedUI != nil {
			s.OnSessionDeletedUI(sid)
		}
		if s.ForgetTurnSyncSession != nil {
			s.ForgetTurnSyncSession(sid)
		}
		if s.ClearSubagentTabs != nil {
			s.ClearSubagentTabs(sid)
		}
	} else if !wasArchived {
		if s.OnSessionArchivedRuntime != nil {
			s.OnSessionArchivedRuntime(sid)
		}
	}
	deskwin.OnSessionArchivedOrDeleted(s.App, s.DeskWin, sid, deleted, wasArchived)
	if deleted {
		if s.OnStageSessionDeleted != nil {
			s.OnStageSessionDeleted(sid)
		}
	} else if !wasArchived {
		if s.OnStageSessionArchived != nil {
			s.OnStageSessionArchived(sid, true)
		}
	}
	s.PublishSessionArchiveOrDelete(sid, deleted, wasArchived)
}

// PublishSessionLifecycle 分派会话打开、关闭与分屏焦点切换生命周期事件（须在 UI 主线程调用）。
func (s *Controller) PublishSessionLifecycle(kind, sessionID, paneID string) {
	if s == nil || s.App == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	switch strings.TrimSpace(kind) {
	case string(pluginapi.EventSessionOpened):
		s.PublishSessionOpened(sid)
	case string(pluginapi.EventSessionClosed):
		s.PublishSessionClosed(sid)
	case "pane.focus_changed":
		s.PublishPaneFocusChanged(sid, paneID, s.App.SessionCWD(sid))
	}
}

// PublishSidebarSessionLifecycle 承接侧栏与设置页发起的会话删除、归档/取消归档及开关事件路由（须在 UI 主线程调用）。
func (s *Controller) PublishSidebarSessionLifecycle(kind, sessionID, _, projectID, cwd string, deleted, archived bool) {
	if s == nil || s.App == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	switch strings.TrimSpace(kind) {
	case string(pluginapi.EventSessionDeleted):
		s.PublishSessionDeleted(sid)
	case string(pluginapi.EventSessionArchived):
		s.PublishSessionArchived(sid, projectID, cwd, archived)
	case string(pluginapi.EventSessionOpened):
		s.PublishSessionOpened(sid)
	case string(pluginapi.EventSessionClosed):
		s.PublishSessionClosed(sid)
	default:
		if deleted {
			s.PublishSessionDeleted(sid)
		}
	}
}

// PublishSessionArchiveOrDelete 将单次归档或删除转换映射为唯一一次事件发布；
// 已处于归档态的非删除调用不重复广播，取消归档由 PublishSidebarSessionLifecycle 单独发送 archived=false 观察载荷。
func (s *Controller) PublishSessionArchiveOrDelete(sessionID string, deleted, wasArchived bool) {
	if s == nil || s.App == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if deleted {
		s.PublishSessionDeleted(sid)
		return
	}
	if !wasArchived {
		projectID := ""
		if sum, ok := s.App.FindSession(sid); ok {
			projectID = sum.ProjectID
		}
		s.PublishSessionArchived(sid, projectID, s.App.SessionCWD(sid), true)
	}
}

// PublishSessionOpened 发布会话打开事件、按 TTL 触发工作树探测并通知外部订阅方（须在 UI 主线程调用）。
func (s *Controller) PublishSessionOpened(sessionID string) {
	if s == nil || s.App == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if s.PublishLifecycleHook != nil {
		s.PublishLifecycleHook(pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, SessionID: sid})
	}
	s.OnWorktreeSessionOpened(sid)
	if s.OnSessionOpenedNotify != nil {
		s.OnSessionOpenedNotify(sid)
	}
}

// PublishSessionClosed 发布会话关闭生命周期事件。
func (s *Controller) PublishSessionClosed(sessionID string) {
	if s == nil || s.App == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if s.PublishLifecycleHook != nil {
		s.PublishLifecycleHook(pluginapi.HookEvent{Name: pluginapi.EventSessionClosed, SessionID: sid})
	}
}

// PublishSessionArchived 处理会话归档与取消归档事件：
// 归档发布一次 session.archived 钩子；取消归档仅发布 archived=false 观察载荷而不触发清理钩子，随后统一交由工作树归档编排器。
func (s *Controller) PublishSessionArchived(sessionID, projectID, cwd string, archived bool) {
	if s == nil || s.App == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if archived {
		if s.PublishLifecycleHook != nil {
			s.PublishLifecycleHook(pluginapi.HookEvent{Name: pluginapi.EventSessionArchived, SessionID: sid})
		}
	} else if s.PublishObservation != nil {
		// 恢复归档不触发 session.archived 清理钩子，仅以 archived=false 通知观察流与工作树恢复器。
		f := false
		s.PublishObservation(string(pluginapi.EventSessionArchived), sid, pluginruntime.SessionLifecyclePayload{
			Archived: &f,
		}.WithTimestamp(time.Now()))
	}
	s.HandleWorktreeArchive(sid, projectID, cwd, archived)
	s.App.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
}

// PublishSessionDeleted 发布会话删除事件、串行取消在途归档并清理工作树，随后通知外部订阅方（须在 UI 主线程调用）。
func (s *Controller) PublishSessionDeleted(sessionID string) {
	if s == nil || s.App == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if s.PublishLifecycleHook != nil {
		s.PublishLifecycleHook(pluginapi.HookEvent{Name: pluginapi.EventSessionDeleted, SessionID: sid})
	}
	s.OnWorktreeSessionDeleted(sid)
	if s.OnSessionDeletedNotify != nil {
		s.OnSessionDeletedNotify(sid)
	}
	s.App.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
}

// PublishPaneFocusChanged 发布双分屏窗格焦点切换观察载荷。
func (s *Controller) PublishPaneFocusChanged(sessionID, paneID, cwd string) {
	if s == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" || s.PublishObservation == nil {
		return
	}
	s.PublishObservation("pane.focus_changed", sid, map[string]any{
		"sessionId": sid,
		"paneId":    strings.TrimSpace(paneID),
		"cwd":       strings.TrimSpace(cwd),
	})
}
