// manifest.go 定义 plume.worktree 的发行身份常量、动作与 RPC 常量及 v2 清单构造入口。
package worktree

import (
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// PluginID 为内置 Git 工作树纯契约插件的默认保留标识符。
	PluginID = "plume.worktree"
	// DefaultVersion 为未显式传入版本时的默认三段语义化版本号。
	DefaultVersion = "1.0.0"
	// SettingsSlotID 为 native_settings 设置页槽位与文档 ID（由宿主 SecWorktree 挂载）。
	SettingsSlotID = "settings"
	// ComposerChipSlotID 为输入框工作树状态与快捷动作芯片槽位 ID。
	ComposerChipSlotID = "worktree_chip"
	// DeleteNoteSlotID 为删除会话前的脏树/未合并风险提示槽位 ID。
	DeleteNoteSlotID = "delete_note"
	// EventWorktreeChanged 为面向已挂载原生工作树视图的增量重查通知事件主题。
	EventWorktreeChanged = "worktree.changed"
)

const (
	pluginPriority       = 25
	defaultKeepLimit     = 15
	minKeepLimit         = 1
	maxKeepLimit         = 100
	settingsPageSize     = 8
	maxOpaqueSurfaceLen  = 128
	maxStartupChipEmit   = 8
	maxNamedFilesDisplay = 4

	// 表单控件与动作标识常量，全部满足 uischema ^[a-z][a-z0-9_-]{0,63}$ 约束。
	ctrlRootDir          = "root_dir"
	ctrlFetchFirst       = "fetch_first"
	ctrlAutoClean        = "auto_clean"
	ctrlKeepLimit        = "keep_limit"
	actionSaveConfig     = "save_config"
	actionCleanNow       = "clean_now"
	actionRefreshList    = "refresh_list"
	actionPagePrev       = "page_prev"
	actionPageNext       = "page_next"
	actionMerge          = "merge"
	actionSync           = "sync"
	actionAbortSync      = "abort_sync"
	actionRemove         = "remove"
	actionClearError     = "clear_error"
	actionOpenSettings   = "open_settings"
	actionSetProjectPick = "set_project_pick"

	itemActionMergePrefix      = "item_merge_"
	itemActionSyncPrefix       = "item_sync_"
	itemActionAbortSyncPrefix  = "item_abort_sync_"
	itemActionRemovePrefix     = "item_remove_"
	itemActionClearErrorPrefix = "item_clear_error_"

	// UI RPC 方法名常量。
	rpcMethodDeleteNote     = "session.deleteNote"
	rpcMethodSlotInvoke     = "slot.invoke"
	rpcMethodStatus         = "worktree.status"
	rpcMethodList           = "worktree.list"
	rpcMethodMerge          = "worktree.merge"
	rpcMethodSync           = "worktree.sync"
	rpcMethodAbortSync      = "worktree.abort_sync"
	rpcMethodClean          = "worktree.clean"
	rpcMethodRemove         = "worktree.remove"
	rpcMethodClearError     = "worktree.clear_error"
	rpcMethodGetConfig      = "worktree.get_config"
	rpcMethodSaveConfig     = "worktree.save_config"
	rpcMethodSetProjectPick = "worktree.set_project_pick"
)

func normalizeIdentity(id pluginapi.Identity) pluginapi.Identity {
	id.ID = strings.TrimSpace(id.ID)
	if id.ID == "" {
		id.ID = PluginID
	}
	id.Version = strings.TrimSpace(id.Version)
	if id.Version == "" {
		id.Version = DefaultVersion
	}
	if id.API == (pluginapi.VersionRange{}) {
		id.API = pluginapi.V2_2Range
	}
	return id
}

func buildManifest(id pluginapi.Identity) pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id.ID,
		Version:         id.Version,
		DisplayName:     "工作树",
		Description:     "为会话管理隔离的 Git 工作树，提供分支状态芯片、同步合并、脏树删除提示与闲置目录清理。",
		API:             id.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation: pluginapi.ActivationSpec{
			Mode:   pluginapi.ActivationOnDemand,
			Reason: "Activate when worktree settings, composer chips, session events, or delete notes are invoked",
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapWorktree,
				Reason: "Read worktree config and status, and execute sync, merge, remove, clean, and project pick actions",
			},
			{
				Name:   pluginapi.CapSessionsRead,
				Reason: "Inspect session metadata when updating worktree chips and delete risk notes",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish native settings, per-session composer chips, and delete note documents",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Display toast feedback for worktree operations and open settings on user gesture",
			},
		},
		Events: []pluginapi.EventHook{
			pluginapi.EventSessionOpened,
			pluginapi.EventSessionClosed,
			pluginapi.EventSessionArchived,
			pluginapi.EventSessionDeleted,
			pluginapi.EventSessionStopped,
			pluginapi.EventTurnFinished,
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				// 不声明 SettingsNavGroup，由宿主 SecWorktree 路由直接挂载，避免侧栏重复导航项。
				Kind:  pluginapi.UISlotNativeSettings,
				ID:    SettingsSlotID,
				Title: "工作树",
				Icon:  "git",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotComposerChip,
				ID:    ComposerChipSlotID,
				Title: "工作树",
				Icon:  "git",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotDeleteNote,
				ID:    DeleteNoteSlotID,
				Title: "工作树删除提示",
				Icon:  "git",
				Order: pluginPriority,
			},
		},
	}
}
