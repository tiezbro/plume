// facades.go 提供面向壳层显式 Host 接线的内置插件运行期门面函数，按启用状态动态路由，彻底零 Bus、零陈旧指针。
package builtin

import (
	"context"
	"strings"

	collabsidechat "plume/internal/app/shell/builtin/collab/sidechat"
	opsnativeui "plume/internal/app/shell/builtin/ops/nativeui"
	vcsworktree "plume/internal/app/shell/builtin/vcs/worktree"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
)

func enabledPlugin[T any](a *state.App, id string) (T, bool) {
	var zero T
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil || !a.RT.Ext.Plugins.IsEnabled(id) {
		return zero, false
	}
	p, ok := a.RT.Ext.Plugins.Plugin(id)
	if !ok {
		return zero, false
	}
	typed, ok := p.(T)
	return typed, ok
}

// OpenURL 按优先级遍历标准 LinkOpenerContributor 槽位路由外链或本地 .html；
// 首个返回 handled=true 的贡献者接管（含高优先级外部插件与内置浏览器），均未接管时回落至宿主外部链接打开器。
func OpenURL(
	a *state.App,
	rawURL, sessionID string,
	forceExternal bool,
	fallback func(rawURL, sessionID string, forceExternal bool) error,
) error {
	if a != nil && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		for _, opener := range a.RT.Ext.Plugins.LinkOpeners() {
			if opener == nil {
				continue
			}
			if handled, err := opener.OpenLink(rawURL, sessionID, forceExternal); handled {
				return err
			}
		}
	}
	if fallback != nil {
		return fallback(rawURL, sessionID, forceExternal)
	}
	return nil
}

// RecordNativeUIDiagnostic 向已启用的原生界面块插件记录单条诊断。
func RecordNativeUIDiagnostic(a *state.App, sessionID, blockKey, message string) {
	if np, ok := enabledPlugin[*opsnativeui.Plugin](a, "plume.native-ui"); ok {
		np.RecordDiagnostic(sessionID, blockKey, message)
	}
}

// SessionWorktreeMark 返回指定会话的纯内存 Worktree 分支、收回与冲突标记。
func SessionWorktreeMark(a *state.App, sessionID string) (branch string, detached bool, conflict bool, ok bool) {
	if wp, ok := enabledPlugin[*vcsworktree.Plugin](a, vcsworktree.PluginID); ok {
		return wp.SessionWorktreeMark(sessionID)
	}
	return "", false, false, false
}

// CollectSessionDeleteNotes 遍历所有已启用的 DeleteNoteContributor，聚合删除指定会话前的结构化风险提示。
func CollectSessionDeleteNotes(a *state.App, sessionID string) []stateplugins.SessionDeleteNote {
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return nil
	}
	var notes []stateplugins.SessionDeleteNote
	for _, contrib := range a.RT.Ext.Plugins.DeleteNoteContributors() {
		if contrib == nil {
			continue
		}
		if note, ok := contrib.SessionDeleteNote(sessionID); ok {
			notes = append(notes, note)
		}
	}
	return notes
}

// WorktreeDeleteWarning 探测指定会话删除前的未提交改动与未合并提交数（保持既有签名兼容，底层经标准 DeleteNoteContributor 槽位动态聚合）。
func WorktreeDeleteWarning(a *state.App, sessionID string) (uncommitted []string, unmerged int, branch string, ok bool) {
	notes := CollectSessionDeleteNotes(a, sessionID)
	if len(notes) == 0 {
		return nil, 0, "", false
	}
	for _, note := range notes {
		if len(note.Uncommitted) > 0 || note.Unmerged > 0 || strings.TrimSpace(note.Branch) != "" {
			if branch == "" {
				branch = note.Branch
			}
			uncommitted = append(uncommitted, note.Uncommitted...)
			unmerged += note.Unmerged
			ok = true
		}
	}
	if ok {
		return uncommitted, unmerged, branch, true
	}
	first := notes[0]
	label := strings.TrimSpace(first.Branch)
	if label == "" {
		label = strings.TrimSpace(first.Title)
	}
	if label == "" {
		label = strings.TrimSpace(first.PluginID)
	}
	var items []string
	if detail := strings.TrimSpace(first.Detail); detail != "" {
		items = []string{detail}
	}
	return items, 0, label, true
}

// PrepareSessionWorktreeBeforeSend 在首轮发送前按项目设置创建会话隔离 Worktree。
func PrepareSessionWorktreeBeforeSend(a *state.App, ctx context.Context, sessionID, projectID, cwd string) (string, error) {
	if wp, ok := enabledPlugin[*vcsworktree.Plugin](a, vcsworktree.PluginID); ok {
		return wp.PrepareSessionWorktreeBeforeSend(ctx, sessionID, projectID, cwd)
	}
	return "", nil
}

// RestoreSessionWorktreeIfNeeded 在已有会话续聊或取消归档前检查并恢复缺失的 Worktree 目录。
func RestoreSessionWorktreeIfNeeded(a *state.App, ctx context.Context, sessionID string) (string, error) {
	if wp, ok := enabledPlugin[*vcsworktree.Plugin](a, vcsworktree.PluginID); ok {
		return wp.RestoreSessionWorktreeIfNeeded(ctx, sessionID)
	}
	return "", nil
}

// BuildComposerChips 按确定性顺序渲染所有已启用 ComposerChipContributor 在输入框工具区贡献的状态小签。
func BuildComposerChips(a *state.App, sessionID string) {
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return
	}
	for _, contrib := range a.RT.Ext.Plugins.ComposerChipContributors() {
		if contrib == nil {
			continue
		}
		contrib.BuildComposerChips(sessionID)
	}
}

// BuildWorktreeComposerBar 在工作区栏渲染输入框扩展状态签（保持既有签名兼容，底层路由至标准 ComposerChipContributor 槽位）。
func BuildWorktreeComposerBar(a *state.App, sessionID string) {
	BuildComposerChips(a, sessionID)
}

// SessionHasWorktree 报告指定会话是否存在活跃工作树记录（不含建树失败记录），供工作区栏互斥隐藏分支签。
func SessionHasWorktree(a *state.App, sessionID string) bool {
	if wp, ok := enabledPlugin[*vcsworktree.Plugin](a, vcsworktree.PluginID); ok {
		return wp.HasActiveWorktree(sessionID)
	}
	return false
}

// WorktreePickForProject 返回指定项目当前新对话是否勾选了工作树（纯内存态，不落盘）。
func WorktreePickForProject(a *state.App, projectID string) bool {
	if wp, ok := enabledPlugin[*vcsworktree.Plugin](a, vcsworktree.PluginID); ok {
		return wp.WorktreePickForProject(projectID)
	}
	return false
}

// SetWorktreePickForProject 设置指定项目当前新对话的工作树勾选态（首条消息发送后自动复位）。
func SetWorktreePickForProject(a *state.App, projectID string, on bool) {
	if wp, ok := enabledPlugin[*vcsworktree.Plugin](a, vcsworktree.PluginID); ok {
		wp.SetWorktreePickForProject(projectID, on)
	}
}

// SendDiffCommentsToAgent 将 Git 面板聚合的 Diff 评论发送给目标会话 Agent。
func SendDiffCommentsToAgent(a *state.App, sessionID, prompt string, fromPopout bool) {
	if wp, ok := enabledPlugin[*vcsworktree.Plugin](a, vcsworktree.PluginID); ok {
		wp.SendDiffCommentsToAgent(sessionID, prompt, fromPopout)
	}
}

// SideChatDefaultModel 返回侧边聊天插件当前的默认模型 ID（空串表示跟随主会话）及插件启用状态。
func SideChatDefaultModel(a *state.App) (string, bool) {
	if a == nil {
		return "", false
	}
	if sp, ok := enabledPlugin[*collabsidechat.Plugin](a, "plume.side-chat"); ok {
		return sp.DefaultModelID(), true
	}
	var cfg collabsidechat.PluginPrefs
	_ = a.Prefs.LoadPluginSettings("plume.side-chat", &cfg)
	return strings.TrimSpace(cfg.DefaultModelID), false
}

// SetSideChatDefaultModel 更新并持久化侧边聊天默认模型；插件已启用时同步刷新其内存偏好。
func SetSideChatDefaultModel(a *state.App, modelID string) error {
	if a == nil {
		return nil
	}
	trimmed := strings.TrimSpace(modelID)
	if sp, ok := enabledPlugin[*collabsidechat.Plugin](a, "plume.side-chat"); ok {
		return sp.SetDefaultModelID(trimmed)
	}
	var cfg collabsidechat.PluginPrefs
	_ = a.Prefs.LoadPluginSettings("plume.side-chat", &cfg)
	cfg.DefaultModelID = trimmed
	if err := a.Prefs.SavePluginSettings("plume.side-chat", cfg); err != nil {
		return err
	}
	a.SavePreferences()
	return nil
}
