// ui_session_docs.go 构建单会话作用域的 SlotComposerChip 工作树状态芯片文档、
// SlotDeleteNote 脏树删除提示横幅文档及 session.deleteNote UI RPC 响应模型。
package worktree

import (
	"fmt"
	"strings"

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

type chipDisplayState struct {
	branch     string
	detached   bool
	conflicted bool
}

// buildComposerChipDocument 将单会话工作树状态投影为 SlotComposerChip 文档；
// 当会话既无活跃工作树也无建树错误时返回 Disabled=true 且空 Nodes 的显式清空文档。
func buildComposerChipDocument(locale string, st pluginapi.WorktreeStatusResponse) uischema.Document {
	txt := textsForLocale(locale)
	if errMsg := strings.TrimSpace(st.Error); errMsg != "" && !st.HasActiveWorktree {
		tip := sanitizeTooltip(errMsg)
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerChip,
			ID:            ComposerChipSlotID,
			Title:         txt.chipCreateFailed,
			Priority:      pluginPriority,
			Badge:         txt.chipErrorBadge,
			Icon:          "git",
			Tooltip:       tip,
			Nodes: []uischema.Node{
				{
					Kind:    uischema.NodeBadge,
					Text:    txt.chipErrorBadge,
					Tone:    uischema.ToneDanger,
					Tooltip: tip,
				},
				{
					Kind:  uischema.NodeButton,
					ID:    actionClearError,
					Label: txt.btnClearError,
					Style: uischema.StyleGhost,
				},
				{
					Kind:            uischema.NodeButton,
					ID:              actionOpenSettings,
					Label:           txt.btnOpenSettings,
					Style:           uischema.StyleGhost,
					RequiresGesture: true,
				},
			},
		}
	}

	if !st.HasActiveWorktree {
		return buildClearedComposerChipDocument(locale)
	}

	branch := sanitizeLabel(firstNonEmpty(st.Branch, st.CurrentBranch), txt.pluginName)
	detached := st.Detached || !st.Exists
	conflicted := !detached && st.Conflicted
	noBase := strings.TrimSpace(st.Base) == ""
	hasUncommitted := !detached && (st.Dirty || len(st.Uncommitted) > 0)

	view := chipDisplayState{branch: branch, detached: detached, conflicted: conflicted}
	badge := composerChipBadge(txt, st, view)
	tooltip := composerChipTooltip(txt, st, view)

	nodes := make([]uischema.Node, 0, 5)
	if detached {
		nodes = append(nodes, uischema.Node{
			Kind: uischema.NodeBadge,
			Text: txt.statusDetached,
			Tone: uischema.ToneNeutral,
		})
	} else if conflicted {
		nodes = append(nodes, uischema.Node{
			Kind:    uischema.NodeBadge,
			Text:    txt.statusConflicted,
			Tone:    uischema.ToneWarning,
			Tooltip: sanitizeTooltip(formatNamedFiles(st.ConflictFiles, txt.english)),
		})
	}

	nodes = append(nodes, uischema.Node{
		Kind:     uischema.NodeButton,
		ID:       actionMerge,
		Label:    txt.btnMerge,
		Style:    uischema.StyleSecondary,
		Disabled: conflicted || noBase || hasUncommitted,
	})
	if conflicted {
		nodes = append(nodes, uischema.Node{
			Kind:  uischema.NodeButton,
			ID:    actionAbortSync,
			Label: txt.btnAbortSync,
			Style: uischema.StyleDanger,
		})
	} else {
		nodes = append(nodes, uischema.Node{
			Kind:     uischema.NodeButton,
			ID:       actionSync,
			Label:    txt.btnSync,
			Style:    uischema.StyleGhost,
			Disabled: detached || noBase || hasUncommitted,
		})
	}
	nodes = append(nodes, uischema.Node{
		Kind:            uischema.NodeButton,
		ID:              actionOpenSettings,
		Label:           txt.btnOpenSettings,
		Style:           uischema.StyleGhost,
		RequiresGesture: true,
	})

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerChip,
		ID:            ComposerChipSlotID,
		Title:         branch,
		Priority:      pluginPriority,
		Badge:         badge,
		Icon:          "git",
		Tooltip:       tooltip,
		Nodes:         nodes,
	}
}

func buildClearedComposerChipDocument(locale string) uischema.Document {
	txt := textsForLocale(locale)
	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerChip,
		ID:            ComposerChipSlotID,
		Title:         txt.pluginName,
		Priority:      pluginPriority,
		Icon:          "git",
		Disabled:      true,
	}
}

func composerChipBadge(txt worktreeTexts, st pluginapi.WorktreeStatusResponse, view chipDisplayState) string {
	switch {
	case view.detached:
		return txt.statusDetached
	case view.conflicted:
		return txt.statusConflicted
	case st.UnmergedCount > 0 && st.BehindCount > 0:
		return fmt.Sprintf("↑%d ↓%d", st.UnmergedCount, st.BehindCount)
	case st.UnmergedCount > 0:
		return fmt.Sprintf("↑%d", st.UnmergedCount)
	case st.BehindCount > 0:
		return fmt.Sprintf("↓%d", st.BehindCount)
	case st.Dirty || len(st.Uncommitted) > 0:
		return txt.dirtyBadge(max(len(st.Uncommitted), 1))
	default:
		return ""
	}
}

func composerChipTooltip(txt worktreeTexts, st pluginapi.WorktreeStatusResponse, view chipDisplayState) string {
	parts := []string{view.branch}
	if base := strings.TrimSpace(st.Base); base != "" {
		parts = append(parts, "<- "+base)
	}
	if view.detached {
		parts = append(parts, txt.statusDetached)
	}
	if view.conflicted {
		parts = append(parts, txt.statusConflicted)
	}
	if st.UnmergedCount > 0 {
		parts = append(parts, txt.unmergedLabel(st.UnmergedCount))
	}
	if st.BehindCount > 0 {
		parts = append(parts, txt.behindLabel(st.BehindCount))
	}
	if !view.detached && !view.conflicted && len(st.Uncommitted) > 0 {
		parts = append(parts, txt.dirtyBadge(len(st.Uncommitted)))
	}
	return sanitizeTooltip(strings.Join(parts, " · "))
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
