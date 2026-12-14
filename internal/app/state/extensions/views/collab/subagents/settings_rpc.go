// settings_rpc.go 负责子智能体角色设置页全部 v.Call RPC 读写（list_roles/save_role/delete_role/set_choice/set_disabled）与列表快照聚合。
package subagents

import (
	"encoding/json"
	"slices"
	"strings"

	"plume/internal/ui/atoms/display"
)

func (st *settingsState) fetchRoles(showLoading bool) {
	if !st.alive || st.view.Call == nil {
		return
	}
	st.syncHostCatalog()
	st.listGen++
	gen := st.listGen
	if showLoading && len(st.roles) == 0 {
		st.loading = true
		st.bumpData()
	}
	args := json.RawMessage(`{}`)
	if st.scopeMode == settingsSourceWorkspace {
		if cwd := st.effectiveWorkspaceCWD(); cwd != "" {
			st.projectPath = cwd
			args = marshalJSON(map[string]string{"cwd": cwd})
		}
	}
	st.view.Call(settingsRPCListRoles, args, func(raw json.RawMessage, err error) {
		// 因为可能存在并发刷新或视图卸载，所以按存活标志与单调世代号过滤过期响应。
		if !st.alive || gen != st.listGen {
			return
		}
		st.loading = false
		if err != nil {
			st.errText = settingsRPCErrorText(err, settingsTextFor(settingsReadLocales(st.ctx)()).errLoadFailed)
			st.bumpData()
			return
		}
		var resp settingsListRolesResp
		if !decodeJSON(raw, &resp) {
			st.errText = settingsTextFor(settingsReadLocales(st.ctx)()).errLoadFailed
			st.bumpData()
			return
		}
		st.applyListResp(resp)
		st.errText = ""
		st.bumpData()
	})
}

func (st *settingsState) applyListResp(resp settingsListRolesResp) {
	roles := make([]settingsRoleSpec, 0, len(resp.Roles))
	for _, r := range resp.Roles {
		if strings.TrimSpace(r.Name) != "" {
			roles = append(roles, r.clone())
		}
	}
	st.roles = roles

	disabled := make(map[string]bool, len(resp.Disabled))
	for k, v := range resp.Disabled {
		if v {
			disabled[k] = true
		}
	}
	st.disabled = disabled

	choices := make(map[string]settingsChoice, len(resp.Choices))
	for k, v := range resp.Choices {
		choices[k] = v
	}
	st.choices = choices

	if len(resp.Projects) > 0 {
		st.projects = settingsDeduplicateProjects(resp.Projects)
	}
	if len(resp.Models) > 0 {
		st.models = resp.Models
	}
	if dm := strings.TrimSpace(resp.DefaultModel); dm != "" {
		st.defaultModel = dm
	}
	if dt := strings.TrimSpace(resp.DefaultThinking); dt != "" {
		st.defaultThinking = dt
	}
	if len(resp.Tools) > 0 {
		st.tools = resp.Tools
	}
	// RPC 返回后重新合并宿主实时目录，确保完整思考档位与当前工作区目录不被稀疏 RPC 元数据覆盖。
	st.syncHostCatalog()
}

func (st *settingsState) handleEvent(_ string, payload json.RawMessage) {
	if !st.alive {
		return
	}
	var resp settingsListRolesResp
	if len(payload) > 0 && decodeJSON(payload, &resp) && len(resp.Roles) > 0 {
		st.applyListResp(resp)
		st.errText = ""
		st.bumpData()
		return
	}
	st.fetchRoles(false)
}

func (st *settingsState) setDisabled(name string, disabled bool) {
	if !st.alive || st.view.Call == nil || strings.TrimSpace(name) == "" {
		return
	}
	args := marshalJSON(map[string]any{"agent": name, "disabled": disabled})
	st.view.Call(settingsRPCSetDisabled, args, func(_ json.RawMessage, err error) {
		if !st.alive {
			return
		}
		if err != nil {
			st.errText = settingsRPCErrorText(err, settingsTextFor(settingsReadLocales(st.ctx)()).errSaveFailed)
			st.bumpData()
			return
		}
		if disabled {
			st.disabled[name] = true
		} else {
			delete(st.disabled, name)
		}
		st.errText = ""
		st.bumpData()
		st.fetchRoles(false)
	})
}

func (st *settingsState) setChoice(name, model, thinking string) {
	if !st.alive || st.view.Call == nil || strings.TrimSpace(name) == "" {
		return
	}
	choice := settingsChoice{
		Agent:    name,
		Model:    strings.TrimSpace(model),
		Thinking: strings.TrimSpace(thinking),
	}
	st.view.Call(settingsRPCSetChoice, marshalJSON(choice), func(_ json.RawMessage, err error) {
		if !st.alive {
			return
		}
		if err != nil {
			st.errText = settingsRPCErrorText(err, settingsTextFor(settingsReadLocales(st.ctx)()).errSaveFailed)
			st.bumpData()
			return
		}
		if choice.Model == "" && choice.Thinking == "" {
			delete(st.choices, name)
		} else {
			st.choices[name] = choice
		}
		st.errText = ""
		st.bumpData()
		st.fetchRoles(false)
	})
}

func (st *settingsState) saveRole(ed *settingsEditorState, sm settingsTextSet) {
	if !st.alive || ed == nil || ed.savingSig.Peek() {
		return
	}
	rawName := strings.TrimSpace(ed.draft.Name)
	if rawName == "" {
		ed.setErr(sm.errNameRequired)
		return
	}
	if !settingsIsValidRoleName(rawName) {
		ed.setErr(sm.errBadName)
		return
	}
	promptText := strings.TrimSpace(ed.draft.Prompt)
	if promptText == "" {
		ed.setErr(sm.errPromptReq)
		return
	}
	if st.view.Call == nil {
		return
	}

	readOnly := settingsIsBuiltinReadOnlyRole(rawName)
	allTools := ed.draft.AllTools && !readOnly
	tools := slices.Clone(ed.draft.Tools)
	if readOnly {
		tools = settingsFilterReadOnlyTools(tools, st.availableTools())
	}

	scope := strings.TrimSpace(ed.scope)
	if scope == "" {
		scope = settingsSourceUser
	}
	saveCWD := ""
	if scope == settingsSourceWorkspace {
		saveCWD = strings.TrimSpace(ed.project)
	}

	payload := settingsCustomRolePayload{
		Name:        settingsNormalizeRoleName(rawName),
		Description: strings.TrimSpace(ed.draft.Description),
		Avatar:      strings.TrimSpace(ed.draft.Avatar),
		AllTools:    allTools,
		Tools:       tools,
		ReadOnly:    readOnly,
		Prompt:      promptText,
		Scope:       scope,
		CWD:         saveCWD,
	}
	if ed.role != nil && !ed.copy {
		payload.Label = ed.role.Label
		payload.Color = ed.role.Color
		payload.Tag = ed.role.Tag
		payload.Model = ed.role.Model
		payload.Thinking = ed.role.Thinking
		payload.DisallowedTools = slices.Clone(ed.role.DisallowedTools)
		payload.CheckpointTurns = ed.role.CheckpointTurns
		payload.OutputSchema = ed.role.OutputSchema
		payload.YieldMode = ed.role.YieldMode
	}

	ed.setErr("")
	ed.savingSig.Set(true)
	st.view.Call(settingsRPCSaveRole, marshalJSON(payload), func(raw json.RawMessage, err error) {
		if !st.alive {
			return
		}
		ed.savingSig.Set(false)
		if err != nil {
			ed.setErr(settingsRPCErrorText(err, sm.errSaveFailed))
			return
		}
		savedName := payload.Name
		var resp struct {
			OK   bool             `json:"ok"`
			Role settingsRoleSpec `json:"role"`
		}
		if decodeJSON(raw, &resp) && strings.TrimSpace(resp.Role.Name) != "" {
			savedName = resp.Role.Name
		}
		st.clearEditorDraft(ed.draftKey)
		st.highlightName = savedName
		st.notice = sm.savedForNext
		st.errText = ""
		st.editor = nil
		st.bumpOverlay()
		st.bumpData()
		st.fetchRoles(false)
	})
}

func (st *settingsState) deleteRole(name, scope, cwd string, fromEditor bool, sm settingsTextSet) {
	if !st.alive || st.view.Call == nil || strings.TrimSpace(name) == "" {
		return
	}
	req := struct {
		Name  string `json:"name"`
		Scope string `json:"scope,omitempty"`
		CWD   string `json:"cwd,omitempty"`
	}{
		Name:  name,
		Scope: strings.TrimSpace(scope),
		CWD:   strings.TrimSpace(cwd),
	}
	if req.Scope == "" {
		req.Scope = settingsSourceUser
	}
	if req.Scope != settingsSourceWorkspace {
		req.CWD = ""
	}
	st.view.Call(settingsRPCDeleteRole, marshalJSON(req), func(_ json.RawMessage, err error) {
		if !st.alive {
			return
		}
		if err != nil {
			msg := settingsRPCErrorText(err, sm.errDeleteFailed)
			st.errText = msg
			if fromEditor && st.editor != nil {
				st.editor.setErr(msg)
			}
			st.bumpData()
			return
		}
		st.errText = ""
		st.notice = ""
		if st.highlightName == name {
			st.highlightName = ""
		}
		if fromEditor && st.editor != nil {
			st.clearEditorDraft(st.editor.draftKey)
			st.editor = nil
			st.bumpOverlay()
		}
		st.bumpData()
		st.fetchRoles(false)
	})
}

type settingsListSnap struct {
	scopeMode   string
	activeProj  *settingsProjectChoice
	roles       []settingsRoleSpec
	installed   []settingsRoleSpec
	builtins    []settingsRoleSpec
	byName      map[string]settingsRoleSpec
	avatars     map[string]display.Avatar
	needle      string
	loading     bool
	errText     string
	notice      string
	highlight   string
	totalCount  int
	emptySearch bool
	showInst    bool
	showBts     bool
}

func settingsRoleNames(list []settingsRoleSpec) []string {
	out := make([]string, len(list))
	for i, r := range list {
		out[i] = r.Name
	}
	return out
}

func (st *settingsState) computeListSnap(query string) settingsListSnap {
	st.syncHostCatalog()
	activeProj := st.activeProject()
	if st.scopeMode == settingsSourceWorkspace && activeProj == nil && len(st.projects) > 0 {
		st.projectPath = st.projects[0].Path
		activeProj = &st.projects[0]
	}

	avatars := settingsAvatarMapFromRoles(st.roles)
	needle := strings.ToLower(strings.TrimSpace(query))
	byName := make(map[string]settingsRoleSpec, len(st.roles))

	var installed []settingsRoleSpec
	var builtins []settingsRoleSpec

	for _, rec := range st.roles {
		byName[rec.Name] = rec
		if !settingsMatchesQuery(rec, needle) {
			continue
		}
		switch st.scopeMode {
		case settingsSourceBuiltin:
			if rec.Source == settingsSourceBuiltin || rec.isCustomized() {
				builtins = append(builtins, rec)
			}
		case settingsSourceWorkspace:
			if rec.Source == settingsSourceWorkspace {
				installed = append(installed, rec)
			} else if rec.Source == settingsSourceBuiltin || (rec.Source == settingsSourceUser && rec.isCustomized()) {
				builtins = append(builtins, rec)
			}
		default:
			if rec.Source == settingsSourceUser {
				installed = append(installed, rec)
			} else if rec.Source == settingsSourceBuiltin {
				builtins = append(builtins, rec)
			}
		}
	}

	total := len(installed) + len(builtins)
	emptySearch := needle != "" && total == 0
	showInst := !emptySearch && st.scopeMode != settingsSourceBuiltin && (needle == "" || len(installed) > 0)
	showBts := !emptySearch && len(builtins) > 0

	return settingsListSnap{
		scopeMode: st.scopeMode, activeProj: activeProj, roles: st.roles,
		installed: installed, builtins: builtins, byName: byName, avatars: avatars,
		needle: needle, loading: st.loading, errText: st.errText, notice: st.notice,
		highlight: st.highlightName, totalCount: total, emptySearch: emptySearch,
		showInst: showInst, showBts: showBts,
	}
}
