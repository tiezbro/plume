// ui_documents.go 纯函数构建 native_settings、general_settings 与 environment_section 的 uischema.Document、
// composer.updated 业务事件载荷，并提供 SurfaceID 编解码与 ui.action 字段读取辅助函数。
package spawnsession

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type composerStatePayload struct {
	SessionID string                            `json:"sessionId,omitempty"`
	Offer     *offerCardPayload                 `json:"offer,omitempty"`
	Link      *SpawnLink                        `json:"link,omitempty"`
	Children  []SpawnLink                       `json:"children,omitempty"`
	Worktree  *pluginapi.WorktreeStatusResponse `json:"worktree,omitempty"`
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

func buildGeneralSettingsDocument(locale string, offersEnabled bool) uischema.Document {
	txt := textsForLocale(locale)
	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotGeneralSettings,
		ID:            GeneralSettingsSlotID,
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
		},
	}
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
	for i, ch := range children {
		actID := fmt.Sprintf("%s%d", actionOpenPrefix, i)
		bindings[actID] = ch.ChildSessionID
		title := sanitizeSingleLine(firstNonEmpty(ch.Title, ch.Name, ch.ChildSessionID), 64)
		effectiveStatus := ch.Status
		if ch.WaitingApproval {
			effectiveStatus = "waiting"
		}
		statusText := txt.linkStatusLabel(effectiveStatus)

		childrenNodes := []uischema.Node{
			{Kind: uischema.NodeText, Text: title},
			{Kind: uischema.NodeBadge, Text: statusText, Tone: linkStatusTone(effectiveStatus)},
		}
		if ch.WaitingApproval {
			childrenNodes = append(childrenNodes, uischema.Node{
				Kind: uischema.NodeBadge,
				Text: txt.waitingApprovalBadge,
				Tone: uischema.ToneWarning,
				Icon: "alert-circle",
			})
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
