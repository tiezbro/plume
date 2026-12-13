// ui_documents.go 纯函数构建 native_settings、composer_above 与 environment_section 的 uischema.Document，
// 并提供 SurfaceID 编解码与 ui.action 字段读取辅助函数。
package spawnsession

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type linkedComposerView struct {
	Locale            string
	SelfLink          SpawnLink
	IsSpawned         bool
	Children          []SpawnLink
	WorktreeStatus    pluginapi.WorktreeStatusResponse
	HasWorktreeStatus bool
}

func buildSettingsDocument(locale string, offersEnabled bool, dismissedCount, activeLinks int) uischema.Document {
	txt := textsForLocale(locale)
	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            SettingsSlotID,
		Title:         txt.pluginName,
		Subtitle:      sanitizeSingleLine(txt.pluginDesc, uischema.MaxTooltipRunes),
		Icon:          "git-fork",
		Priority:      pluginPriority,
		Nodes: []uischema.Node{
			{
				Kind:           uischema.NodeToggle,
				ID:             ctrlOffersEnabled,
				Label:          txt.settingsOffersLabel,
				Value:          offersEnabled,
				Tooltip:        sanitizeSingleLine(txt.settingsOffersDesc, uischema.MaxTooltipRunes),
				SubmitOnChange: true,
			},
			{
				Kind:  uischema.NodeText,
				Text:  txt.settingsOffersDesc,
				Muted: true,
			},
			{Kind: uischema.NodeDivider},
			{
				Kind:  uischema.NodeRow,
				Gap:   8,
				Align: "center",
				Wrap:  true,
				Children: []uischema.Node{
					{
						Kind: uischema.NodeBadge,
						Text: txt.formatDismissedCount(dismissedCount),
						Tone: uischema.ToneNeutral,
					},
					{
						Kind: uischema.NodeBadge,
						Text: fmt.Sprintf("%s %d", txt.settingsActiveLinks, activeLinks),
						Tone: uischema.ToneInfo,
					},
					{
						Kind:     uischema.NodeButton,
						ID:       actionClearDismiss,
						Label:    txt.settingsClearBtn,
						Style:    uischema.StyleGhost,
						Disabled: dismissedCount == 0,
					},
				},
			},
		},
	}
}

func buildOfferComposerDocument(locale string, offer PendingOffer) uischema.Document {
	txt := textsForLocale(locale)
	effortVal := strings.ToLower(strings.TrimSpace(offer.ThinkingEffort))
	switch effortVal {
	case "off", "low", "medium", "high":
	default:
		effortVal = "default"
	}

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerAbove,
		ID:            ComposerAboveSlotID,
		Title:         txt.offerHeadline,
		Subtitle:      sanitizeSingleLine(offer.Title, uischema.MaxTooltipRunes),
		Badge:         txt.offerPendingBadge,
		Icon:          "git-fork",
		Priority:      pluginPriority,
		Nodes: []uischema.Node{
			{
				Kind: uischema.NodeStack,
				Gap:  8,
				Children: []uischema.Node{
					{
						Kind: uischema.NodeText,
						Text: sanitizeSingleLine(firstNonEmpty(offer.Title, txt.offerHeadline), uischema.MaxTextRunes),
					},
					{
						Kind:  uischema.NodeRow,
						Gap:   8,
						Align: "center",
						Wrap:  true,
						Children: []uischema.Node{
							{
								Kind:    uischema.NodeToggle,
								ID:      ctrlOfferWorktree,
								Label:   txt.labelWorktree,
								Value:   offer.UseWorktree,
								Tooltip: txt.labelWorktreeTip,
							},
							{
								Kind:        uischema.NodeInput,
								ID:          ctrlOfferModel,
								Label:       txt.labelModel,
								Value:       strings.TrimSpace(offer.Model),
								Placeholder: txt.labelModelHint,
							},
							{
								Kind:  uischema.NodeSelect,
								ID:    ctrlOfferEffort,
								Label: txt.labelThinking,
								Value: effortVal,
								Options: []uischema.Option{
									{ID: "default", Label: txt.effortDefault},
									{ID: "off", Label: txt.effortOff},
									{ID: "low", Label: txt.effortLow},
									{ID: "medium", Label: txt.effortMedium},
									{ID: "high", Label: txt.effortHigh},
								},
							},
						},
					},
					{
						Kind:  uischema.NodeRow,
						Gap:   8,
						Align: "center",
						Wrap:  true,
						Children: []uischema.Node{
							{
								Kind:  uischema.NodeButton,
								ID:    actionOfferAccept,
								Label: txt.btnOfferOpenNew,
								Icon:  "square-pen",
								Style: uischema.StylePrimary,
							},
							{
								Kind:  uischema.NodeButton,
								ID:    actionOfferDecline,
								Label: txt.btnOfferStayHere,
								Style: uischema.StyleSecondary,
							},
							{
								Kind:  uischema.NodeButton,
								ID:    actionOfferNeverAsk,
								Label: txt.btnOfferNeverAsk,
								Style: uischema.StyleGhost,
							},
						},
					},
				},
			},
		},
	}
}

func buildLinkedComposerDocument(view linkedComposerView) (uischema.Document, map[string]string) {
	txt := textsForLocale(view.Locale)
	if !view.IsSpawned && len(view.Children) == 0 {
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            ComposerAboveSlotID,
			Title:         txt.composerAboveTitle,
			Icon:          "git-fork",
			Priority:      pluginPriority,
			Disabled:      true,
		}, nil
	}

	bindings := make(map[string]string)
	rowNodes := make([]uischema.Node, 0, 8)
	badgeText := ""

	if view.IsSpawned && strings.TrimSpace(view.SelfLink.OriginSessionID) != "" {
		originTarget := firstNonEmpty(view.SelfLink.CallIn, view.SelfLink.OriginSessionID)
		bindings[actionOpenOrigin] = originTarget
		rowNodes = append(rowNodes,
			uischema.Node{
				Kind: uischema.NodeBadge,
				Text: txt.labelOrigin,
				Tone: uischema.ToneInfo,
			},
			uischema.Node{
				Kind:            uischema.NodeButton,
				ID:              actionOpenOrigin,
				Label:           txt.btnBackOrigin,
				Icon:            "arrow-up-left",
				Style:           uischema.StyleGhost,
				RequiresGesture: true,
			},
		)
	}

	if wtBadge, wtTone := formatWorktreeBadge(txt, view); wtBadge != "" {
		badgeText = wtBadge
		rowNodes = append(rowNodes, uischema.Node{
			Kind: uischema.NodeBadge,
			Text: sanitizeSingleLine(wtBadge, uischema.MaxLabelRunes),
			Tone: wtTone,
			Icon: "git",
		})
	}

	if len(view.Children) > 0 {
		summary := txt.formatLinkedSummary(len(view.Children))
		if badgeText == "" {
			badgeText = summary
		}
		rowNodes = append(rowNodes, uischema.Node{
			Kind: uischema.NodeBadge,
			Text: summary,
			Tone: uischema.ToneNeutral,
		})
		limit := min(len(view.Children), 4)
		for i := 0; i < limit; i++ {
			ch := view.Children[i]
			actID := fmt.Sprintf("%s%d", actionOpenPrefix, i)
			bindings[actID] = ch.ChildSessionID
			btnLabel := sanitizeSingleLine(fmt.Sprintf("%s · %s", firstNonEmpty(ch.Title, ch.Name, ch.ChildSessionID), txt.linkStatusLabel(ch.Status)), 48)
			rowNodes = append(rowNodes, uischema.Node{
				Kind:            uischema.NodeButton,
				ID:              actID,
				Label:           btnLabel,
				Icon:            "arrow-up-right",
				Style:           uischema.StyleSecondary,
				RequiresGesture: true,
			})
		}
	}

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerAbove,
		ID:            ComposerAboveSlotID,
		Title:         txt.composerAboveTitle,
		Badge:         sanitizeSingleLine(badgeText, uischema.MaxLabelRunes),
		Icon:          "git-fork",
		Priority:      pluginPriority,
		Nodes: []uischema.Node{
			{
				Kind:     uischema.NodeRow,
				Gap:      6,
				Align:    "center",
				Wrap:     true,
				Children: rowNodes,
			},
		},
	}, bindings
}

func formatWorktreeBadge(txt spawnTexts, view linkedComposerView) (string, uischema.Tone) {
	branch := strings.TrimSpace(view.SelfLink.WorktreeBranch)
	st := view.WorktreeStatus
	if view.HasWorktreeStatus && st.HasActiveWorktree {
		branch = firstNonEmpty(st.Branch, st.CurrentBranch, branch)
		switch {
		case st.Detached || !st.Exists:
			return firstNonEmpty(branch, txt.wtDetached) + " · " + txt.wtDetached, uischema.ToneWarning
		case st.Conflicted:
			return firstNonEmpty(branch, txt.labelWorktreeBr) + " · " + txt.wtConflicted, uischema.ToneDanger
		case st.Dirty || len(st.Uncommitted) > 0:
			return firstNonEmpty(branch, txt.labelWorktreeBr) + " · " + txt.wtDirty, uischema.ToneWarning
		default:
			return firstNonEmpty(branch, txt.wtClean), uischema.ToneSuccess
		}
	}
	if branch != "" {
		return branch, uischema.ToneInfo
	}
	return "", uischema.ToneNeutral
}

func buildEnvironmentSectionDocument(locale string, children []SpawnLink) (uischema.Document, map[string]string) {
	txt := textsForLocale(locale)
	if len(children) == 0 {
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotEnvSection,
			ID:            EnvSectionSlotID,
			Title:         txt.envSectionTitle,
			Position:      uischema.EnvPositionAfterTools,
			Priority:      envSectionOrder,
			Icon:          "git-fork",
			Disabled:      true,
		}, nil
	}

	bindings := make(map[string]string, len(children))
	rows := make([]uischema.Node, 0, len(children))
	limit := min(len(children), 16)
	for i := 0; i < limit; i++ {
		ch := children[i]
		actID := fmt.Sprintf("%s%d", actionOpenPrefix, i)
		bindings[actID] = ch.ChildSessionID
		title := sanitizeSingleLine(firstNonEmpty(ch.Title, ch.Name, ch.ChildSessionID), 64)
		statusText := txt.linkStatusLabel(ch.Status)

		childrenNodes := []uischema.Node{
			{Kind: uischema.NodeText, Text: title},
			{Kind: uischema.NodeBadge, Text: statusText, Tone: linkStatusTone(ch.Status)},
		}
		if br := strings.TrimSpace(ch.WorktreeBranch); br != "" {
			childrenNodes = append(childrenNodes, uischema.Node{
				Kind: uischema.NodeBadge,
				Text: sanitizeSingleLine(br, 32),
				Tone: uischema.ToneNeutral,
				Icon: "git",
			})
		}
		childrenNodes = append(childrenNodes, uischema.Node{
			Kind:            uischema.NodeButton,
			ID:              actID,
			Label:           txt.btnOpenSession,
			Icon:            "arrow-up-right",
			Style:           uischema.StyleGhost,
			RequiresGesture: true,
		})
		rows = append(rows, uischema.Node{
			Kind:     uischema.NodeRow,
			Gap:      6,
			Align:    "center",
			Wrap:     true,
			Children: childrenNodes,
		})
	}

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotEnvSection,
		ID:            EnvSectionSlotID,
		Title:         txt.envSectionTitle,
		Badge:         fmt.Sprintf("%d", len(children)),
		Position:      uischema.EnvPositionAfterTools,
		Priority:      envSectionOrder,
		Icon:          "git-fork",
		Nodes: []uischema.Node{
			{
				Kind:     uischema.NodeStack,
				Gap:      6,
				Children: rows,
			},
		},
	}, bindings
}

func sessionScopedSurfaceID(sid, slotID string) string {
	scoped := "session:" + strings.TrimSpace(sid) + ":" + slotID
	if len(scoped) <= maxOpaqueSurfaceLen && !strings.ContainsAny(scoped, " \t\r\n") {
		return scoped
	}
	return slotID
}

func parseSessionSurface(surfaceID, slotID string) (string, bool) {
	const prefix = "session:"
	suffix := ":" + slotID
	if !strings.HasPrefix(surfaceID, prefix) || !strings.HasSuffix(surfaceID, suffix) {
		return "", false
	}
	sid := surfaceID[len(prefix) : len(surfaceID)-len(suffix)]
	if sid == "" || strings.ContainsAny(sid, " \t\r\n:") {
		return "", false
	}
	return sid, true
}

func compareSpawnLinks(a, b SpawnLink) int {
	if a.CreatedAt != b.CreatedAt {
		if a.CreatedAt < b.CreatedAt {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ChildSessionID, b.ChildSessionID)
}

func linkStatusTone(status string) uischema.Tone {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "working", "active":
		return uischema.ToneInfo
	case "waiting", "waiting_approval":
		return uischema.ToneWarning
	case "done", "completed":
		return uischema.ToneSuccess
	case "failed", "error":
		return uischema.ToneDanger
	default:
		return uischema.ToneNeutral
	}
}

func readActionBool(values map[string]json.RawMessage, key string) (bool, bool) {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return false, false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false, false
	}
	return b, true
}

func readActionString(values map[string]json.RawMessage, key string) string {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}
