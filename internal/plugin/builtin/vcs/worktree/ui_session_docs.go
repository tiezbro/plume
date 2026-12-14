// ui_session_docs.go 提供会话删除前的脏树/未合并风险判定、SlotDeleteNote 声明式提示横幅构建
// 及 session.deleteNote UI RPC 响应模型。
package worktree

import (
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type deleteNoteRPCResult struct {
	Show        bool     `json:"show"`
	Title       string   `json:"title,omitempty"`
	Detail      string   `json:"detail,omitempty"`
	Branch      string   `json:"branch,omitempty"`
	Uncommitted []string `json:"uncommitted,omitempty"`
	Unmerged    int      `json:"unmerged,omitempty"`
}

func hasDeleteRisk(st pluginapi.WorktreeStatusResponse) bool {
	if len(st.Uncommitted) > 0 || st.UnmergedCount > 0 || st.Conflicted {
		return true
	}
	return st.HasActiveWorktree && st.Dirty
}

func buildDeleteNoteRPCResult(locale string, st pluginapi.WorktreeStatusResponse) deleteNoteRPCResult {
	if !hasDeleteRisk(st) {
		return deleteNoteRPCResult{Show: false}
	}
	txt := textsForLocale(locale)
	branch := firstNonEmpty(st.Branch, st.CurrentBranch)
	uncommitted := append([]string(nil), st.Uncommitted...)
	return deleteNoteRPCResult{
		Show:        true,
		Title:       txt.deleteWarnTitle(branch),
		Detail:      txt.deleteWarnDetail(branch, uncommitted, st.UnmergedCount, st.Conflicted),
		Branch:      branch,
		Uncommitted: uncommitted,
		Unmerged:    st.UnmergedCount,
	}
}

func buildDeleteNoteDocument(locale string, st pluginapi.WorktreeStatusResponse) uischema.Document {
	res := buildDeleteNoteRPCResult(locale, st)
	if !res.Show {
		return buildClearedDeleteNoteDocument(locale)
	}
	txt := textsForLocale(locale)
	badge := txt.statusConflicted
	if !st.Conflicted {
		if len(res.Uncommitted) > 0 {
			badge = txt.dirtyBadge(len(res.Uncommitted))
		} else if res.Unmerged > 0 {
			badge = txt.unmergedLabel(res.Unmerged)
		} else {
			badge = txt.chipErrorBadge
		}
	}
	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotDeleteNote,
		ID:            DeleteNoteSlotID,
		Title:         sanitizeLabel(res.Title, txt.deleteNoteTitle),
		Subtitle:      sanitizeTooltip(res.Detail),
		Priority:      pluginPriority,
		Badge:         sanitizeLabel(badge, txt.chipErrorBadge),
		Icon:          "git",
		Nodes: []uischema.Node{
			{
				Kind: uischema.NodeText,
				Text: sanitizeText(res.Detail, 512),
				Tone: uischema.ToneDanger,
			},
		},
	}
}

func buildClearedDeleteNoteDocument(locale string) uischema.Document {
	txt := textsForLocale(locale)
	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotDeleteNote,
		ID:            DeleteNoteSlotID,
		Title:         txt.deleteNoteClean,
		Priority:      pluginPriority,
		Icon:          "git",
		Disabled:      true,
	}
}
