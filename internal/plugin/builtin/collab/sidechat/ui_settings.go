// ui_settings.go 构建并发布侧聊插件的 native_settings 声明式原生设置表单文档。
package sidechat

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func (s *sideChatService) publishSettings(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	locale := s.currentLocale(host)
	s.mu.Lock()
	cur := s.settings
	models := slices.Clone(s.modelOptions)
	s.mu.Unlock()

	doc, optMap := buildSettingsDocument(locale, cur, models)
	if err := doc.Validate(); err != nil {
		return err
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(rawDoc) > uischema.MaxDocumentBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "sidechat settings document exceeds 64 KiB limit")
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.modelOptionMap = optMap
	s.revs[SettingsSlotID]++
	rev := s.revs[SettingsSlotID]
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Revision:  rev,
		Document:  rawDoc,
	})
}

func buildSettingsDocument(locale string, cur Settings, models []modelOption) (uischema.Document, map[string]string) {
	txt := textsForLocale(locale)
	optMap := map[string]string{modelOptionFollowMainID: ""}
	var modelControl uischema.Node

	if len(models) > 0 {
		limit := min(len(models), maxSelectModels)
		options := make([]uischema.Option, 0, limit+2)
		options = append(options, uischema.Option{
			ID:    modelOptionFollowMainID,
			Label: txt.settingsDefaultModelFollow,
		})
		selectedOptID := modelOptionFollowMainID
		for i := 0; i < limit; i++ {
			optID := fmt.Sprintf("model_%d", i)
			optMap[optID] = models[i].ID
			options = append(options, uischema.Option{
				ID:    optID,
				Label: truncateRunes(models[i].Label, 80),
			})
			if cur.DefaultModelID != "" && cur.DefaultModelID == models[i].ID {
				selectedOptID = optID
			}
		}
		if cur.DefaultModelID != "" && selectedOptID == modelOptionFollowMainID {
			const customID = "model_custom"
			optMap[customID] = cur.DefaultModelID
			options = append(options, uischema.Option{
				ID:    customID,
				Label: truncateRunes(cur.DefaultModelID, 80),
			})
			selectedOptID = customID
		}
		modelControl = uischema.Node{
			Kind:           uischema.NodeSelect,
			ID:             ctrlDefaultModel,
			Label:          txt.settingsDefaultModelLabel,
			Tooltip:        txt.settingsDefaultModelHint,
			Value:          selectedOptID,
			Options:        options,
			SubmitOnChange: true,
		}
	} else {
		modelControl = uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlDefaultModel,
			Label:       txt.settingsDefaultModelLabel,
			Placeholder: txt.settingsDefaultModelFollow,
			Tooltip:     txt.settingsDefaultModelHint,
			Value:       cur.DefaultModelID,
		}
	}

	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            SettingsSlotID,
		Title:         txt.pluginName,
		Subtitle:      txt.pluginDesc,
		Icon:          "messages-square",
		Priority:      pluginPriority,
		Nodes: []uischema.Node{
			modelControl,
			{
				Kind:           uischema.NodeToggle,
				ID:             ctrlConfirmCloseTab,
				Label:          txt.settingsConfirmCloseLabel,
				Tooltip:        txt.settingsConfirmCloseHint,
				Value:          cur.ConfirmCloseEnabled(),
				SubmitOnChange: true,
			},
			{
				Kind: uischema.NodeRow,
				Gap:  8,
				Children: []uischema.Node{
					{
						Kind:  uischema.NodeButton,
						ID:    actionSaveSettings,
						Label: txt.settingsSaveLabel,
						Style: uischema.StylePrimary,
					},
				},
			},
			{
				Kind:  uischema.NodeDivider,
				Label: txt.settingsShortcutsDivider,
			},
			{
				Kind:  uischema.NodeRow,
				Gap:   6,
				Align: "center",
				Wrap:  true,
				Children: []uischema.Node{
					{Kind: uischema.NodeBadge, Text: txt.settingsShortcutSideBadge, Tone: uischema.ToneNeutral},
					{Kind: uischema.NodeBadge, Text: txt.settingsShortcutBtwBadge, Tone: uischema.ToneNeutral},
					{Kind: uischema.NodeBadge, Text: txt.settingsShortcutQuoteBadge, Tone: uischema.ToneNeutral},
					{Kind: uischema.NodeBadge, Text: txt.settingsShortcutQueueBadge, Tone: uischema.ToneNeutral},
				},
			},
		},
	}
	return doc, optMap
}
