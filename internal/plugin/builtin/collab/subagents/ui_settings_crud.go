// ui_settings_crud.go 实现设置页表单动作（ui.action）与管理 RPC（ui.rpc）的角色启用、模型覆写与自定义角色 CRUD。
package subagents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func (s *subagentsService) handleSettingsAction(ctx context.Context, host *pluginsdk.Host, req pluginapi.UIActionRequest) error {
	values := parseActionValues(req.Payload)
	actionID := strings.TrimSpace(req.ActionID)
	roles := s.allRoles(ctx, host, "", "", "")

	switch actionID {
	case ctrlRoleSelect:
		if optID, ok := actionString(values, ctrlRoleSelect); ok {
			if role, found := findRoleByOptionID(roles, optID); found {
				s.loadRoleIntoSettingsView(role)
			}
		}
		return s.publishSettings(ctx, host)

	case ctrlRoleEnabled:
		roleName := s.selectedRoleFromValues(roles, values)
		if enabled, ok := actionBool(values, ctrlRoleEnabled); ok && roleName != "" {
			s.setRoleDisabledState(roleName, !enabled)
			if err := s.persistDisabled(ctx, host); err != nil {
				return err
			}
		}
		return s.publishSettings(ctx, host)

	case ctrlRoleThinking, ctrlSaveChoice:
		roleName := s.selectedRoleFromValues(roles, values)
		if roleName != "" {
			model, _ := actionString(values, ctrlRoleModel)
			thinking, _ := actionString(values, ctrlRoleThinking)
			if thinking == thinkingOptDefault {
				thinking = ""
			}
			s.setRoleChoiceState(roleName, model, thinking)
			if err := s.persistChoices(ctx, host); err != nil {
				return err
			}
			if enabled, ok := actionBool(values, ctrlRoleEnabled); ok {
				s.setRoleDisabledState(roleName, !enabled)
				if err := s.persistDisabled(ctx, host); err != nil {
					return err
				}
			}
			s.setEditorFeedback("Saved role settings for @"+roleName, "")
		}
		return s.publishSettings(ctx, host)

	case ctrlNewCustomRole:
		s.mu.Lock()
		s.settingsState.editorName = ""
		s.settingsState.editorDesc = ""
		s.settingsState.editorPrompt = ""
		s.settingsState.editorTools = "read, glob, grep, ls"
		s.settingsState.editorRO = true
		s.settingsState.editorMessage = ""
		s.settingsState.editorErr = ""
		s.mu.Unlock()
		return s.publishSettings(ctx, host)

	case ctrlSaveCustomRole:
		nameRaw, _ := actionString(values, ctrlEditorName)
		descRaw, _ := actionString(values, ctrlEditorDesc)
		toolsRaw, _ := actionString(values, ctrlEditorTools)
		promptRaw, _ := actionString(values, ctrlEditorPrompt)
		readOnly, _ := actionBool(values, ctrlEditorReadOnly)

		allTools, toolList := parseToolsInput(toolsRaw, readOnly)
		rec, err := s.saveCustomRole(ctx, host, CustomRoleRecord{
			Name:        nameRaw,
			Description: descRaw,
			AllTools:    allTools,
			Tools:       toolList,
			ReadOnly:    readOnly,
			Prompt:      promptRaw,
		})
		if err != nil {
			s.setEditorFeedback("", err.Error())
			return s.publishSettings(ctx, host)
		}
		s.mu.Lock()
		s.settingsState.selectedRole = rec.Name
		s.settingsState.editorName = rec.Name
		s.settingsState.editorDesc = rec.Description
		s.settingsState.editorPrompt = rec.Prompt
		s.settingsState.editorRO = rec.ReadOnly
		s.settingsState.editorTools = formatToolsInput(rec.AllTools, rec.Tools)
		s.settingsState.editorMessage = "Saved custom role @" + rec.Name
		s.settingsState.editorErr = ""
		s.mu.Unlock()
		return s.publishSettings(ctx, host)

	case ctrlDelCustomRole:
		nameRaw, _ := actionString(values, ctrlEditorName)
		if strings.TrimSpace(nameRaw) == "" {
			nameRaw = s.selectedRoleFromValues(roles, values)
		}
		if err := s.deleteCustomRole(ctx, host, nameRaw); err != nil {
			s.setEditorFeedback("", err.Error())
			return s.publishSettings(ctx, host)
		}
		s.mu.Lock()
		s.settingsState.selectedRole = "explore"
		s.settingsState.editorName = ""
		s.settingsState.editorDesc = ""
		s.settingsState.editorPrompt = ""
		s.settingsState.editorTools = ""
		s.settingsState.editorRO = true
		s.settingsState.editorMessage = "Deleted custom role @" + normalizeRoleName(nameRaw)
		s.settingsState.editorErr = ""
		s.mu.Unlock()
		return s.publishSettings(ctx, host)
	}
	return nil
}

func (s *subagentsService) handleSettingsRPC(ctx context.Context, host *pluginsdk.Host, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	switch strings.TrimSpace(req.Method) {
	case RPCListRoles:
		roles := s.allRoles(ctx, host, "", req.SessionID, s.lookupSessionCWD(req.SessionID))
		s.mu.Lock()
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
		s.mu.Unlock()
		raw, _ := json.Marshal(map[string]any{
			"roles":    roles,
			"disabled": disabledSnap,
			"choices":  choicesSnap,
		})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case RPCSaveRole:
		var in CustomRoleRecord
		if err := json.Unmarshal(req.Args, &in); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid save_role args")
		}
		rec, err := s.saveCustomRole(ctx, host, in)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		_ = s.publishSettings(ctx, host)
		raw, _ := json.Marshal(map[string]any{"ok": true, "role": rec.toRoleSpec()})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case RPCDeleteRole:
		var in struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(req.Args, &in); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid delete_role args")
		}
		if err := s.deleteCustomRole(ctx, host, in.Name); err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		_ = s.publishSettings(ctx, host)
		raw, _ := json.Marshal(map[string]any{"ok": true, "deleted": normalizeRoleName(in.Name)})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case RPCSetChoice:
		var in AgentChoice
		if err := json.Unmarshal(req.Args, &in); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid set_choice args")
		}
		name := normalizeRoleName(in.Agent)
		if name == "" {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "agent is required")
		}
		s.setRoleChoiceState(name, in.Model, in.Thinking)
		if err := s.persistChoices(ctx, host); err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		_ = s.publishSettings(ctx, host)
		raw, _ := json.Marshal(map[string]any{"ok": true, "agent": name})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case RPCSetDisabled:
		var in struct {
			Agent    string `json:"agent"`
			Disabled bool   `json:"disabled"`
		}
		if err := json.Unmarshal(req.Args, &in); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid set_disabled args")
		}
		name := normalizeRoleName(in.Agent)
		if name == "" {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "agent is required")
		}
		s.setRoleDisabledState(name, in.Disabled)
		if err := s.persistDisabled(ctx, host); err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		_ = s.publishSettings(ctx, host)
		raw, _ := json.Marshal(map[string]any{"ok": true, "agent": name, "disabled": in.Disabled})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "unknown settings rpc method")
	}
}

func (s *subagentsService) saveCustomRole(ctx context.Context, host *pluginsdk.Host, in CustomRoleRecord) (CustomRoleRecord, error) {
	name := normalizeRoleName(in.Name)
	if name == "" {
		return CustomRoleRecord{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "role name is required")
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		return CustomRoleRecord{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "role prompt is required")
	}
	rec := in
	rec.Name = name
	rec.Label = firstNonEmpty(in.Label, name)
	rec.Description = strings.TrimSpace(in.Description)
	rec.Model = strings.TrimSpace(in.Model)
	rec.Thinking = normalizeThinking(in.Thinking)
	rec.Prompt = prompt
	rec.UpdatedAt = s.nowMs()
	if isBuiltinReadOnlyRole(name) || rec.ReadOnly {
		rec.ReadOnly = true
		rec.AllTools = false
		rec.Tools = sanitizeReadOnlyToolList(rec.Tools)
	}

	s.mu.Lock()
	s.customRoles[name] = rec
	s.mu.Unlock()
	if err := s.persistCustomRoles(ctx, host); err != nil {
		return CustomRoleRecord{}, err
	}
	return rec, nil
}

func (s *subagentsService) deleteCustomRole(ctx context.Context, host *pluginsdk.Host, rawName string) error {
	name := normalizeRoleName(rawName)
	if name == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "role name is required")
	}
	s.mu.Lock()
	if _, exists := s.customRoles[name]; !exists {
		s.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("custom role %q does not exist", name))
	}
	delete(s.customRoles, name)
	s.mu.Unlock()
	return s.persistCustomRoles(ctx, host)
}

func (s *subagentsService) setRoleChoiceState(roleName, model, thinking string) {
	norm := normalizeRoleName(roleName)
	if norm == "" {
		return
	}
	model = strings.TrimSpace(model)
	thinking = normalizeThinking(thinking)
	s.mu.Lock()
	defer s.mu.Unlock()
	if model == "" && thinking == "" {
		delete(s.choices, norm)
		return
	}
	s.choices[norm] = AgentChoice{Agent: norm, Model: model, Thinking: thinking}
}

func (s *subagentsService) setRoleDisabledState(roleName string, off bool) {
	norm := normalizeRoleName(roleName)
	if norm == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if off {
		s.disabled[norm] = true
	} else {
		delete(s.disabled, norm)
	}
}

func (s *subagentsService) loadRoleIntoSettingsView(r RoleSpec) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settingsState.selectedRole = r.Name
	s.settingsState.editorMessage = ""
	s.settingsState.editorErr = ""
	if rec, ok := s.customRoles[r.Name]; ok {
		s.settingsState.editorName = rec.Name
		s.settingsState.editorDesc = rec.Description
		s.settingsState.editorPrompt = rec.Prompt
		s.settingsState.editorRO = rec.ReadOnly
		s.settingsState.editorTools = formatToolsInput(rec.AllTools, rec.Tools)
	}
}

func (s *subagentsService) setEditorFeedback(okMsg, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settingsState.editorMessage = okMsg
	s.settingsState.editorErr = errMsg
}

func (s *subagentsService) selectedRoleFromValues(roles []RoleSpec, values map[string]json.RawMessage) string {
	if optID, ok := actionString(values, ctrlRoleSelect); ok {
		if r, found := findRoleByOptionID(roles, optID); found {
			s.mu.Lock()
			s.settingsState.selectedRole = r.Name
			s.mu.Unlock()
			return r.Name
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settingsState.selectedRole
}

func roleOptionID(name string) string {
	return "role_" + sanitizeUIID(name)
}

func findRoleByOptionID(roles []RoleSpec, optID string) (RoleSpec, bool) {
	for _, r := range roles {
		if roleOptionID(r.Name) == optID || r.Name == optID {
			return r, true
		}
	}
	return RoleSpec{}, false
}

func parseActionValues(payload json.RawMessage) map[string]json.RawMessage {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var env struct {
		Values map[string]json.RawMessage `json:"values"`
	}
	if json.Unmarshal(trimmed, &env) == nil && len(env.Values) > 0 {
		return env.Values
	}
	var flat map[string]json.RawMessage
	if json.Unmarshal(trimmed, &flat) == nil {
		return flat
	}
	return nil
}

func actionString(values map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := values[key]
	if !ok {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	return "", false
}

func actionBool(values map[string]json.RawMessage, key string) (bool, bool) {
	raw, ok := values[key]
	if !ok {
		return false, false
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b, true
	}
	return false, false
}

func parseToolsInput(raw string, readOnly bool) (bool, []string) {
	trimmed := strings.TrimSpace(raw)
	if !readOnly && (trimmed == "" || trimmed == "*") {
		return true, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := normalizeToolName(p); t != "" {
			out = append(out, t)
		}
	}
	if readOnly {
		return false, sanitizeReadOnlyToolList(out)
	}
	if len(out) == 0 {
		return true, nil
	}
	return false, out
}

func formatToolsInput(allTools bool, tools []string) string {
	if allTools {
		return "*"
	}
	return strings.Join(tools, ", ")
}
