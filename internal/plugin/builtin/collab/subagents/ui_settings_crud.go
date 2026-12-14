// ui_settings_crud.go 实现子智能体设置管理 RPC（list_roles / save_role / delete_role / set_choice / set_disabled），
// 覆盖用户级 KV 持久化、项目级 .plume/agents/*.md 读写删路由以及已挂载设置页的 settings.updated 刷新通知。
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

type saveRoleRequest struct {
	CustomRoleRecord
	Scope string `json:"scope,omitempty"`
	CWD   string `json:"cwd,omitempty"`
}

func (s *subagentsService) handleSettingsRPC(ctx context.Context, host *pluginsdk.Host, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	switch strings.TrimSpace(req.Method) {
	case RPCListRoles:
		return s.handleListRolesRPC(ctx, host, req)
	case RPCSaveRole:
		return s.handleSaveRoleRPC(ctx, host, req)
	case RPCDeleteRole:
		return s.handleDeleteRoleRPC(ctx, host, req)
	case RPCSetChoice:
		return s.handleSetChoiceRPC(ctx, host, req)
	case RPCSetDisabled:
		return s.handleSetDisabledRPC(ctx, host, req)
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "unknown settings rpc method")
	}
}

func (s *subagentsService) handleListRolesRPC(ctx context.Context, host *pluginsdk.Host, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	var in struct {
		CWD string `json:"cwd,omitempty"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &in); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid list_roles args")
		}
	}

	explicitCWD := strings.TrimSpace(in.CWD)
	var roles []RoleSpec
	if explicitCWD != "" {
		// 设置页显式指定项目目录时须先通过宿主已授权项目/会话目录校验，再在 os.OpenRoot 边界内直接读取。
		diskRoles, err := s.loadAuthorizedWorkspaceRoles(ctx, host, req.SessionID, explicitCWD)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		s.mu.Lock()
		customSnap := make(map[string]CustomRoleRecord, len(s.customRoles))
		for k, v := range s.customRoles {
			customSnap[k] = v
		}
		s.mu.Unlock()
		roles = mergeRoles(customSnap, diskRoles)
	} else {
		roles = s.allRoles(ctx, host, "", req.SessionID, s.lookupSessionCWD(req.SessionID))
	}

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
}

func (s *subagentsService) handleSaveRoleRPC(ctx context.Context, host *pluginsdk.Host, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	var in saveRoleRequest
	if err := json.Unmarshal(req.Args, &in); err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid save_role args")
	}

	switch strings.ToLower(strings.TrimSpace(in.Scope)) {
	case "", string(RoleSourceUser):
		rec, err := s.saveCustomRole(ctx, host, in.CustomRoleRecord)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		s.notifySettingsUpdated(ctx, host)
		raw, _ := json.Marshal(map[string]any{"ok": true, "role": rec.toRoleSpec()})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case string(RoleSourceWorkspace):
		saved, err := s.saveWorkspaceRole(ctx, host, req.SessionID, in)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		s.notifySettingsUpdated(ctx, host)
		raw, _ := json.Marshal(map[string]any{"ok": true, "role": saved})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid role scope %q", in.Scope))
	}
}

func (s *subagentsService) handleDeleteRoleRPC(ctx context.Context, host *pluginsdk.Host, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	var in struct {
		Name  string `json:"name"`
		Scope string `json:"scope,omitempty"`
		CWD   string `json:"cwd,omitempty"`
	}
	if err := json.Unmarshal(req.Args, &in); err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid delete_role args")
	}

	switch strings.ToLower(strings.TrimSpace(in.Scope)) {
	case "", string(RoleSourceUser):
		if err := s.deleteCustomRole(ctx, host, in.Name); err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		s.notifySettingsUpdated(ctx, host)
		raw, _ := json.Marshal(map[string]any{"ok": true, "deleted": normalizeRoleName(in.Name)})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case string(RoleSourceWorkspace):
		deletedName, err := s.deleteWorkspaceRole(ctx, host, req.SessionID, in.Name, in.CWD)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		s.notifySettingsUpdated(ctx, host)
		raw, _ := json.Marshal(map[string]any{"ok": true, "deleted": deletedName, "scope": RoleSourceWorkspace})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid role scope %q", in.Scope))
	}
}

func (s *subagentsService) handleSetChoiceRPC(ctx context.Context, host *pluginsdk.Host, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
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
	s.notifySettingsUpdated(ctx, host)
	raw, _ := json.Marshal(map[string]any{"ok": true, "agent": name})
	return pluginapi.UIRPCResponse{Result: raw}, nil
}

func (s *subagentsService) handleSetDisabledRPC(ctx context.Context, host *pluginsdk.Host, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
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
	s.notifySettingsUpdated(ctx, host)
	raw, _ := json.Marshal(map[string]any{"ok": true, "agent": name, "disabled": in.Disabled})
	return pluginapi.UIRPCResponse{Result: raw}, nil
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

func (s *subagentsService) notifySettingsUpdated(ctx context.Context, host *pluginsdk.Host) {
	if host == nil {
		return
	}
	s.mu.Lock()
	surfaces := make([]mountedSettingsSurface, 0, len(s.mountedSettings))
	for _, surf := range s.mountedSettings {
		surfaces = append(surfaces, surf)
	}
	s.mu.Unlock()

	for _, surf := range surfaces {
		s.publishMu.Lock()
		rev := s.nextRev(surf.SurfaceID)
		_ = host.PublishUI(ctx, pluginapi.UIPublishBody{
			SurfaceID: surf.SurfaceID,
			SlotID:    firstNonEmpty(surf.SlotID, SettingsSlotID),
			MountSeq:  surf.MountSeq,
			Revision:  rev,
			Event:     settingsUpdatedEvt,
			Payload:   json.RawMessage(`{}`),
		})
		s.publishMu.Unlock()
	}
}
