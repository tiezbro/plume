// ui_settings.go 实现 native_settings 原生声明式设置页文档构建与发布。
package subagents

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	ctrlRoleSelect   = "role_select"
	ctrlRoleEnabled  = "role_enabled"
	ctrlRoleModel    = "role_model"
	ctrlRoleThinking = "role_thinking"
	ctrlSaveChoice   = "save_choice"

	ctrlEditorName     = "editor_name"
	ctrlEditorDesc     = "editor_desc"
	ctrlEditorReadOnly = "editor_readonly"
	ctrlEditorTools    = "editor_tools"
	ctrlEditorPrompt   = "editor_prompt"
	ctrlSaveCustomRole = "save_custom_role"
	ctrlNewCustomRole  = "new_custom_role"
	ctrlDelCustomRole  = "delete_custom_role"

	thinkingOptDefault = "default"
)

func (s *subagentsService) publishSettings(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	roles := s.allRoles(ctx, host, "", "", "")

	s.mu.Lock()
	locale := s.locale
	if locale == "" {
		locale = host.Locale()
	}
	disabledSnap := make(map[string]bool, len(s.disabled))
	for k, v := range s.disabled {
		if v {
			disabledSnap[k] = true
		}
	}
	choicesSnap := make(map[string]AgentChoice, len(s.choices))
	for k, v := range s.choices {
		choicesSnap[k] = v
	}
	customSnap := make(map[string]CustomRoleRecord, len(s.customRoles))
	for k, v := range s.customRoles {
		customSnap[k] = v
	}
	view := s.settingsState
	if view.selectedRole == "" && len(roles) > 0 {
		view.selectedRole = roles[0].Name
		s.settingsState.selectedRole = view.selectedRole
	}
	s.mu.Unlock()

	doc := buildSettingsDocument(locale, roles, disabledSnap, choicesSnap, customSnap, view)
	if err := doc.Validate(); err != nil {
		return err
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(rawDoc) > uischema.MaxDocumentBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "settings document exceeds 64 KiB limit")
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	rev := s.nextRev(SettingsSlotID)
	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Revision:  rev,
		Document:  rawDoc,
	})
}

func buildSettingsDocument(
	locale string,
	roles []RoleSpec,
	disabled map[string]bool,
	choices map[string]AgentChoice,
	customRoles map[string]CustomRoleRecord,
	view settingsViewState,
) uischema.Document {
	txt := textsForLocale(locale)
	en := strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en")

	if len(roles) == 0 {
		roles = BuiltinRoles()
	}
	if len(roles) > uischema.MaxOptions {
		roles = roles[:uischema.MaxOptions]
	}

	options := make([]uischema.Option, 0, len(roles))
	selected := roles[0]
	selectedOptID := roleOptionID(roles[0].Name)
	for _, r := range roles {
		optID := roleOptionID(r.Name)
		label := r.Label
		if !en {
			label = firstNonEmpty(r.LabelZH, r.Label, r.Name)
		}
		optLabel := fmt.Sprintf("@%s · %s [%s]", r.Name, label, txt.sourceLabel(r.Source))
		if disabled[r.Name] {
			optLabel += " (off)"
		}
		options = append(options, uischema.Option{
			ID:    optID,
			Label: truncateRunes(sanitizeSingleLine(optLabel), uischema.MaxLabelRunes),
		})
		if r.Name == view.selectedRole {
			selected = r
			selectedOptID = optID
		}
	}

	choice := choices[selected.Name]
	thinkingVal := thinkingOptDefault
	if norm := normalizeThinking(choice.Thinking); norm != "" {
		thinkingVal = norm
	}

	selectedDesc := selected.Description
	if !en {
		selectedDesc = firstNonEmpty(selected.DescriptionZH, selected.Description)
	}
	if strings.TrimSpace(selectedDesc) == "" {
		selectedDesc = "@" + selected.Name
	}

	roleBadges := []uischema.Node{
		{Kind: uischema.NodeBadge, Text: txt.sourceLabel(selected.Source), Tone: uischema.ToneNeutral},
	}
	if isReadOnlyRole(selected) {
		roleBadges = append(roleBadges, uischema.Node{Kind: uischema.NodeBadge, Text: txt.readOnlyBadge, Tone: uischema.ToneInfo})
	}
	if disabled[selected.Name] {
		roleBadges = append(roleBadges, uischema.Node{Kind: uischema.NodeBadge, Text: "off", Tone: uischema.ToneWarning})
	}

	canDeleteCustom := false
	if _, exists := customRoles[normalizeRoleName(view.editorName)]; exists && view.editorName != "" {
		canDeleteCustom = true
	} else if _, exists := customRoles[selected.Name]; exists && view.editorName == "" {
		canDeleteCustom = true
	}

	nodes := []uischema.Node{
		{Kind: uischema.NodeDivider, Label: txt.settingsRoleSection},
		{
			Kind:           uischema.NodeSelect,
			ID:             ctrlRoleSelect,
			Label:          txt.settingsSelectRole,
			Value:          selectedOptID,
			Options:        options,
			SubmitOnChange: true,
		},
		{
			Kind:     uischema.NodeRow,
			Gap:      6,
			Align:    "center",
			Wrap:     true,
			Children: roleBadges,
		},
		{
			Kind:  uischema.NodeText,
			Text:  truncateRunes(selectedDesc, uischema.MaxTextRunes),
			Muted: true,
		},
		{
			Kind:           uischema.NodeToggle,
			ID:             ctrlRoleEnabled,
			Label:          txt.settingsRoleEnabled,
			Value:          !disabled[selected.Name],
			SubmitOnChange: true,
		},
		{
			Kind:        uischema.NodeInput,
			ID:          ctrlRoleModel,
			Label:       txt.settingsModelLabel,
			Placeholder: txt.settingsModelHolder,
			Value:       choice.Model,
		},
		{
			Kind:           uischema.NodeSelect,
			ID:             ctrlRoleThinking,
			Label:          txt.settingsThinkingLabel,
			Value:          thinkingVal,
			SubmitOnChange: true,
			Options: []uischema.Option{
				{ID: thinkingOptDefault, Label: txt.settingsThinkingDef},
				{ID: "low", Label: "low"},
				{ID: "medium", Label: "medium"},
				{ID: "high", Label: "high"},
				{ID: "xhigh", Label: "xhigh"},
			},
		},
		{
			Kind:  uischema.NodeButton,
			ID:    ctrlSaveChoice,
			Label: txt.settingsSaveChoice,
			Style: uischema.StylePrimary,
		},
		{Kind: uischema.NodeDivider, Label: txt.settingsEditorSection},
	}

	if strings.TrimSpace(view.editorErr) != "" {
		nodes = append(nodes, uischema.Node{
			Kind: uischema.NodeCallout,
			Tone: uischema.ToneDanger,
			Text: truncateRunes(view.editorErr, uischema.MaxTextRunes),
		})
	} else if strings.TrimSpace(view.editorMessage) != "" {
		nodes = append(nodes, uischema.Node{
			Kind: uischema.NodeCallout,
			Tone: uischema.ToneSuccess,
			Text: truncateRunes(view.editorMessage, uischema.MaxTextRunes),
		})
	}

	nodes = append(nodes,
		uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlEditorName,
			Label:       txt.settingsRoleName,
			Placeholder: txt.settingsRoleNamePH,
			Value:       view.editorName,
		},
		uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlEditorDesc,
			Label:       txt.settingsRoleDesc,
			Placeholder: txt.settingsRoleDescPH,
			Value:       view.editorDesc,
		},
		uischema.Node{
			Kind:  uischema.NodeToggle,
			ID:    ctrlEditorReadOnly,
			Label: txt.settingsRoleReadOnly,
			Value: view.editorRO,
		},
		uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlEditorTools,
			Label:       txt.settingsRoleTools,
			Placeholder: txt.settingsRoleToolsPH,
			Value:       view.editorTools,
		},
		uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlEditorPrompt,
			Label:       txt.settingsRolePrompt,
			Placeholder: txt.settingsRolePromptPH,
			Value:       view.editorPrompt,
			Multiline:   true,
		},
		uischema.Node{
			Kind:  uischema.NodeRow,
			Gap:   8,
			Align: "center",
			Wrap:  true,
			Children: []uischema.Node{
				{
					Kind:  uischema.NodeButton,
					ID:    ctrlSaveCustomRole,
					Label: txt.settingsSaveRole,
					Style: uischema.StylePrimary,
				},
				{
					Kind:  uischema.NodeButton,
					ID:    ctrlNewCustomRole,
					Label: txt.settingsNewRole,
					Style: uischema.StyleSecondary,
				},
				{
					Kind:     uischema.NodeButton,
					ID:       ctrlDelCustomRole,
					Label:    txt.settingsDeleteRole,
					Style:    uischema.StyleDanger,
					Disabled: !canDeleteCustom,
				},
			},
		},
	)

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            SettingsSlotID,
		Title:         txt.pluginName,
		Subtitle:      txt.pluginDesc,
		Icon:          "bot",
		Priority:      pluginPriority,
		Nodes:         nodes,
	}
}
