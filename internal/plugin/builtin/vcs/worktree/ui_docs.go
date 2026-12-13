// ui_docs.go 构建 plume.worktree 的 SlotNativeSettings 原生设置页声明式文档，
// 包含配置表单、托管工作树分页窗口及 64 KiB / 节点数 / 控件数硬上限守卫。
package worktree

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	maxPathDisplayRunes   = 180
	maxBranchDisplayRunes = 80
)

type settingsDocResult struct {
	doc      uischema.Document
	raw      []byte
	page     int
	bindings map[string]string
}

// buildSettingsDocument 构建严格受限于 MaxNodes/MaxControls/MaxDocumentBytes 的设置页文档。
// 面对上千条受管工作树时按固定页窗口渲染并做字节大小回退守卫，保证任意数据规模下 Validate 与 64 KiB 恒过。
func buildSettingsDocument(
	locale string,
	cfg pluginapi.WorktreeConfig,
	resolvedRoot string,
	items []pluginapi.WorktreeManagedItem,
	requestedPage int,
) (settingsDocResult, error) {
	total := len(items)
	totalPages := 1
	if total > 0 {
		totalPages = (total + settingsPageSize - 1) / settingsPageSize
	}
	page := requestedPage
	if page < 0 {
		page = 0
	}
	if page >= totalPages {
		page = totalPages - 1
	}

	start := page * settingsPageSize
	end := min(start+settingsPageSize, total)
	maxWindow := end - start

	// 从满页窗口开始尝试序列化；若极端超长字段导致超过 64 KiB，则递减窗口条目数直至合法。
	for window := maxWindow; window >= 0; window-- {
		sliceEnd := start + window
		doc, bindings := composeSettingsDocument(locale, cfg, resolvedRoot, items, page, totalPages, start, sliceEnd)
		if err := doc.Validate(); err != nil {
			if window == 0 {
				return settingsDocResult{}, err
			}
			continue
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			return settingsDocResult{}, err
		}
		if len(raw) <= uischema.MaxDocumentBytes {
			return settingsDocResult{
				doc:      doc,
				raw:      raw,
				page:     page,
				bindings: bindings,
			}, nil
		}
	}
	return settingsDocResult{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "worktree settings document exceeds 64 KiB limit")
}

func composeSettingsDocument(
	locale string,
	cfg pluginapi.WorktreeConfig,
	resolvedRoot string,
	items []pluginapi.WorktreeManagedItem,
	page, totalPages, start, end int,
) (uischema.Document, map[string]string) {
	txt := textsForLocale(locale)
	keepLimit := cfg.KeepLimit
	if keepLimit <= 0 {
		keepLimit = defaultKeepLimit
	}

	nodes := make([]uischema.Node, 0, 24)
	nodes = append(nodes, uischema.Node{
		Kind:        uischema.NodeInput,
		ID:          ctrlRootDir,
		Label:       txt.rootDirLabel,
		Placeholder: txt.rootDirPlaceholder,
		Tooltip:     txt.rootDirTooltip,
		Value:       sanitizeText(cfg.RootDir, maxPathDisplayRunes),
	})
	if rr := sanitizeText(resolvedRoot, maxPathDisplayRunes); rr != "" {
		nodes = append(nodes, uischema.Node{
			Kind:  uischema.NodeKV,
			Key:   txt.resolvedRootKey,
			Value: rr,
			Mono:  true,
		})
	}
	nodes = append(nodes,
		uischema.Node{
			Kind:           uischema.NodeToggle,
			ID:             ctrlFetchFirst,
			Label:          txt.fetchFirstLabel,
			Tooltip:        txt.fetchFirstTooltip,
			Value:          cfg.FetchFirst,
			SubmitOnChange: true,
		},
		uischema.Node{
			Kind:           uischema.NodeToggle,
			ID:             ctrlAutoClean,
			Label:          txt.autoCleanLabel,
			Tooltip:        txt.autoCleanTooltip,
			Value:          cfg.AutoClean,
			SubmitOnChange: true,
		},
		uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlKeepLimit,
			Label:       txt.keepLimitLabel,
			Placeholder: "15",
			Tooltip:     txt.keepLimitTooltip,
			Value:       strconv.Itoa(keepLimit),
		},
		uischema.Node{
			Kind: uischema.NodeRow,
			Gap:  8,
			Wrap: true,
			Children: []uischema.Node{
				{
					Kind:  uischema.NodeButton,
					ID:    actionSaveConfig,
					Label: txt.btnSaveConfig,
					Style: uischema.StylePrimary,
				},
				{
					Kind:  uischema.NodeButton,
					ID:    actionCleanNow,
					Label: txt.btnCleanNow,
					Style: uischema.StyleSecondary,
				},
				{
					Kind:  uischema.NodeButton,
					ID:    actionRefreshList,
					Label: txt.btnRefreshList,
					Style: uischema.StyleGhost,
					Icon:  "refresh-cw",
				},
			},
		},
		uischema.Node{
			Kind:  uischema.NodeDivider,
			Label: txt.managedListTitle,
		},
	)

	activeCnt, dirtyCnt, conflictCnt := countManagedStats(items)
	summaryTone := uischema.ToneNeutral
	if conflictCnt > 0 {
		summaryTone = uischema.ToneDanger
	} else if dirtyCnt > 0 {
		summaryTone = uischema.ToneWarning
	}
	summaryChildren := []uischema.Node{
		{
			Kind: uischema.NodeBadge,
			Text: sanitizeLabel(txt.summaryBadge(len(items), activeCnt, dirtyCnt, conflictCnt), txt.managedListTitle),
			Tone: summaryTone,
		},
	}
	if totalPages > 1 {
		summaryChildren = append(summaryChildren, uischema.Node{
			Kind: uischema.NodeBadge,
			Text: sanitizeLabel(txt.pageBadge(page, totalPages), "1/1"),
			Tone: uischema.ToneInfo,
		})
	}
	nodes = append(nodes, uischema.Node{
		Kind:     uischema.NodeRow,
		Gap:      8,
		Align:    "center",
		Wrap:     true,
		Children: summaryChildren,
	})

	bindings := make(map[string]string, (end-start)*3)
	if len(items) == 0 {
		nodes = append(nodes, uischema.Node{
			Kind:  uischema.NodeText,
			Text:  txt.managedListEmpty,
			Muted: true,
		})
	} else {
		for idx, it := range items[start:end] {
			nodes = append(nodes, buildManagedItemNode(txt, idx, it, bindings))
		}
	}

	if totalPages > 1 {
		rangeText := fmt.Sprintf("%d-%d / %d", start+1, end, len(items))
		if end <= start {
			rangeText = fmt.Sprintf("0 / %d", len(items))
		}
		nodes = append(nodes, uischema.Node{
			Kind:  uischema.NodeRow,
			Gap:   8,
			Align: "center",
			Children: []uischema.Node{
				{
					Kind:     uischema.NodeButton,
					ID:       actionPagePrev,
					Label:    txt.btnPrevPage,
					Style:    uischema.StyleGhost,
					Disabled: page <= 0,
				},
				{
					Kind:  uischema.NodeText,
					Text:  rangeText,
					Muted: true,
					Mono:  true,
				},
				{
					Kind:     uischema.NodeButton,
					ID:       actionPageNext,
					Label:    txt.btnNextPage,
					Style:    uischema.StyleGhost,
					Disabled: page >= totalPages-1,
				},
			},
		})
	}

	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            SettingsSlotID,
		Title:         txt.pluginName,
		Subtitle:      txt.settingsSubtitle,
		Priority:      pluginPriority,
		Badge:         strconv.Itoa(len(items)),
		Icon:          "git",
		Nodes:         nodes,
	}
	return doc, bindings
}

func countManagedStats(items []pluginapi.WorktreeManagedItem) (active, dirty, conflicted int) {
	for i := range items {
		it := items[i]
		if it.Active {
			active++
		}
		detached := it.Detached || !it.Exists
		if !detached && it.Conflicted {
			conflicted++
			continue
		}
		if !detached && (it.Dirty || len(it.Uncommitted) > 0) {
			dirty++
		}
	}
	return active, dirty, conflicted
}

func buildManagedItemNode(
	txt worktreeTexts,
	slotIdx int,
	it pluginapi.WorktreeManagedItem,
	bindings map[string]string,
) uischema.Node {
	branch := sanitizeSingleLine(firstNonEmpty(it.Branch, it.SessionID), maxBranchDisplayRunes)
	base := sanitizeSingleLine(it.Base, 40)
	headerTitle := branch
	if base != "" {
		headerTitle = branch + " <- " + base
	}
	if it.Active {
		headerTitle = headerTitle + " [" + txt.statusActive + "]"
	}

	statusLabel, statusTone := managedItemStatus(txt, it)
	metaParts := make([]string, 0, 4)
	if p := sanitizeSingleLine(firstNonEmpty(it.Root, it.CWD), maxPathDisplayRunes); p != "" {
		metaParts = append(metaParts, p)
	}
	if it.UnmergedCount > 0 {
		metaParts = append(metaParts, txt.unmergedLabel(it.UnmergedCount))
	}
	if it.BehindCount > 0 {
		metaParts = append(metaParts, txt.behindLabel(it.BehindCount))
	}
	if errMsg := sanitizeSingleLine(it.Error, 120); errMsg != "" {
		metaParts = append(metaParts, errMsg)
	}
	metaLine := strings.Join(metaParts, " · ")
	if metaLine == "" {
		metaLine = sanitizeSingleLine(it.SessionID, maxBranchDisplayRunes)
	}

	suffix := strconv.Itoa(slotIdx)
	actions := make([]uischema.Node, 0, 3)
	if strings.TrimSpace(it.Error) != "" && !it.HasActiveWorktree {
		clearID := itemActionClearErrorPrefix + suffix
		bindings[clearID] = it.SessionID
		actions = append(actions, uischema.Node{
			Kind:  uischema.NodeButton,
			ID:    clearID,
			Label: txt.btnClearError,
			Style: uischema.StyleSecondary,
		})
	} else {
		detached := it.Detached || !it.Exists
		conflicted := !detached && it.Conflicted
		noBase := strings.TrimSpace(it.Base) == ""
		hasUncommitted := !detached && (it.Dirty || len(it.Uncommitted) > 0)

		mergeID := itemActionMergePrefix + suffix
		bindings[mergeID] = it.SessionID
		actions = append(actions, uischema.Node{
			Kind:     uischema.NodeButton,
			ID:       mergeID,
			Label:    txt.btnMerge,
			Style:    uischema.StyleSecondary,
			Disabled: conflicted || noBase || hasUncommitted,
		})

		if conflicted {
			abortID := itemActionAbortSyncPrefix + suffix
			bindings[abortID] = it.SessionID
			actions = append(actions, uischema.Node{
				Kind:  uischema.NodeButton,
				ID:    abortID,
				Label: txt.btnAbortSync,
				Style: uischema.StyleDanger,
			})
		} else {
			syncID := itemActionSyncPrefix + suffix
			bindings[syncID] = it.SessionID
			actions = append(actions, uischema.Node{
				Kind:     uischema.NodeButton,
				ID:       syncID,
				Label:    txt.btnSync,
				Style:    uischema.StyleGhost,
				Disabled: detached || noBase || hasUncommitted,
			})
		}
	}

	removeID := itemActionRemovePrefix + suffix
	bindings[removeID] = it.SessionID
	actions = append(actions, uischema.Node{
		Kind:  uischema.NodeButton,
		ID:    removeID,
		Label: txt.btnRemove,
		Style: uischema.StyleDanger,
	})

	return uischema.Node{
		Kind: uischema.NodeStack,
		Gap:  4,
		Children: []uischema.Node{
			{
				Kind:  uischema.NodeRow,
				Gap:   6,
				Align: "center",
				Wrap:  true,
				Children: []uischema.Node{
					{
						Kind: uischema.NodeText,
						Text: sanitizeText(headerTitle, 160),
						Mono: true,
					},
					{
						Kind: uischema.NodeBadge,
						Text: sanitizeLabel(statusLabel, txt.statusClean),
						Tone: statusTone,
					},
				},
			},
			{
				Kind:  uischema.NodeText,
				Text:  sanitizeText(metaLine, 240),
				Muted: true,
				Mono:  true,
			},
			{
				Kind:     uischema.NodeRow,
				Gap:      6,
				Wrap:     true,
				Children: actions,
			},
		},
	}
}

func managedItemStatus(txt worktreeTexts, it pluginapi.WorktreeManagedItem) (string, uischema.Tone) {
	switch {
	case strings.TrimSpace(it.Error) != "" && !it.HasActiveWorktree:
		return txt.statusFailed, uischema.ToneDanger
	case it.Detached || !it.Exists:
		return txt.statusDetached, uischema.ToneNeutral
	case it.Conflicted:
		return txt.statusConflicted, uischema.ToneDanger
	case it.Dirty || len(it.Uncommitted) > 0:
		return txt.dirtyBadge(max(len(it.Uncommitted), 1)), uischema.ToneWarning
	default:
		return txt.statusClean, uischema.ToneSuccess
	}
}
