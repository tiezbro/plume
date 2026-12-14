// facades.go 提供面向壳层显式 Host 接线的内置插件运行期门面函数，按启用状态动态路由，彻底零 Bus、零陈旧指针。
package builtin

import (
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
)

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
