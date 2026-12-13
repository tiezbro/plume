// facades.go 提供面向壳层显式 Host 接线的内置插件运行期门面函数，按启用状态动态路由，彻底零 Bus、零陈旧指针。
package builtin

import (
	"strings"

	collabsidechat "plume/internal/app/shell/builtin/collab/sidechat"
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
