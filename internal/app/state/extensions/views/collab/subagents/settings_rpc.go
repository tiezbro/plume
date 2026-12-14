// settings_rpc.go 负责子智能体角色设置页全部 v.Call RPC 读写（list_roles/save_role/delete_role/set_choice/set_disabled）
// 以及模型、外部引擎元数据与思考档位的解析判定。
package subagents

import (
	"encoding/json"
	"slices"
	"strings"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
)

func (st *settingsState) fetchRoles(showLoading bool) {
	if !st.alive || st.view.Call == nil {
		return
	}
	st.listGen++
	gen := st.listGen
	if showLoading && len(st.roles) == 0 {
		st.loading = true
		st.bumpData()
	}
	args := json.RawMessage(`{}`)
	if st.scopeMode == settingsSourceWorkspace && st.projectPath != "" {
		args = marshalJSON(map[string]string{"cwd": st.projectPath})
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

type settingsModelThinking struct {
	definedModel          *settingsModelOption
	inheritedModel        *settingsModelOption
	selectedModel         *settingsModelOption
	effectiveModel        *settingsModelOption
	definedModelID        string
	engineDisplayName     string
	engineIcon            string
	invalidModel          bool
	invalidThinking       bool
	thinkingLevels        []settingsThinkingOpt
	fallbackThinkingLabel string
}

func settingsDefaultThinkingOpts() []settingsThinkingOpt {
	return []settingsThinkingOpt{
		{ID: "off"}, {ID: "low"}, {ID: "medium", IsDefault: true}, {ID: "high"}, {ID: "xhigh"},
	}
}

func settingsBackendThinkingOpts() []settingsThinkingOpt {
	return []settingsThinkingOpt{
		{ID: "low"}, {ID: "medium", IsDefault: true}, {ID: "high"}, {ID: "xhigh"},
	}
}

func settingsProviderOfModel(modelID string, opt *settingsModelOption) string {
	if opt != nil {
		if p := strings.TrimSpace(opt.AgentID); p != "" {
			return p
		}
		if p := strings.TrimSpace(opt.Provider); p != "" {
			return p
		}
	}
	if prefix, _, ok := strings.Cut(strings.TrimSpace(modelID), "/"); ok {
		return strings.TrimSpace(prefix)
	}
	return ""
}

func settingsResolveModelThinking(
	st *settingsState,
	def settingsRoleSpec,
	ch settingsChoice,
	m locales.Messages,
	sm settingsTextSet,
) settingsModelThinking {
	findModel := func(id string) *settingsModelOption {
		target := strings.TrimSpace(id)
		if target == "" {
			return nil
		}
		for i := range st.models {
			if st.models[i].ID == target || st.models[i].ModelID == target {
				cp := st.models[i]
				return &cp
			}
		}
		return nil
	}

	hasCatalog := len(st.models) > 0
	res := settingsModelThinking{
		definedModel:   findModel(def.Model),
		selectedModel:  findModel(ch.Model),
		inheritedModel: findModel(def.Model),
		definedModelID: strings.TrimSpace(def.Model),
	}
	if res.inheritedModel == nil && res.definedModelID == "" && hasCatalog {
		if res.inheritedModel = findModel(st.defaultModel); res.inheritedModel == nil {
			cp := st.models[0]
			res.inheritedModel = &cp
		}
	}

	pinnedID := ""
	if strings.TrimSpace(ch.Model) != "" {
		pinnedID = strings.TrimSpace(ch.Model)
		if hasCatalog {
			res.effectiveModel = res.selectedModel
			res.invalidModel = res.selectedModel == nil
		}
	} else if res.definedModelID != "" {
		pinnedID = res.definedModelID
		if hasCatalog {
			res.effectiveModel = res.definedModel
			res.invalidModel = res.definedModel == nil
		}
	} else {
		res.effectiveModel = res.inheritedModel
	}

	provider := settingsProviderOfModel(pinnedID, res.effectiveModel)
	if provider != "" && st.deps.EngineMeta != nil {
		if disp, icon, ok := st.deps.EngineMeta(provider); ok {
			res.engineDisplayName = disp
			res.engineIcon = icon
		} else if !hasCatalog && strings.Contains(pinnedID, "/") {
			// 无完整模型目录时，固定到 provider/model 且宿主 EngineMeta 未注册该引擎，直接判为失效避免静默替换。
			res.invalidModel = true
		}
	}

	if hasCatalog {
		if res.effectiveModel != nil && res.effectiveModel.SupportsThinking {
			if len(res.effectiveModel.ThinkingOptions) > 0 {
				res.thinkingLevels = res.effectiveModel.ThinkingOptions
			} else {
				res.thinkingLevels = settingsDefaultThinkingOpts()
			}
		}
	} else if !res.invalidModel {
		res.thinkingLevels = settingsBackendThinkingOpts()
	}

	if ch.Thinking != "" && len(res.thinkingLevels) > 0 {
		res.invalidThinking = !slices.ContainsFunc(res.thinkingLevels, func(lv settingsThinkingOpt) bool {
			return lv.ID == ch.Thinking
		})
	}

	res.fallbackThinkingLabel = sm.thinkingOff
	if len(res.thinkingLevels) > 0 {
		pref := strings.ToLower(strings.TrimSpace(st.defaultThinking))
		matched := res.thinkingLevels[0]
		if idx := slices.IndexFunc(res.thinkingLevels, func(lv settingsThinkingOpt) bool {
			return pref != "" && lv.ID == pref
		}); idx >= 0 {
			matched = res.thinkingLevels[idx]
		} else if idx := slices.IndexFunc(res.thinkingLevels, func(lv settingsThinkingOpt) bool {
			return lv.IsDefault
		}); idx >= 0 {
			matched = res.thinkingLevels[idx]
		}
		res.fallbackThinkingLabel = settingsThinkingOptionLabel(matched, m, sm)
	}
	return res
}

var settingsBuiltinRoleNames = map[string]bool{
	"general": true, "explore": true, "review": true, "verify": true,
	"plan": true, "plan-review": true, "simple": true, "reason": true,
}

var settingsBuiltinReadOnlyNames = map[string]bool{
	"explore": true, "review": true, "plan": true, "plan-review": true,
}

var settingsDefaultTools = []settingsToolOpt{
	{Name: "read", Kind: "view"},
	{Name: "ls", Kind: "list"},
	{Name: "glob", Kind: "find"},
	{Name: "grep", Kind: "search"},
	{Name: "write", Kind: "create", Risky: true},
	{Name: "edit", Kind: "modify", Risky: true},
	{Name: "bash", Kind: "command", Risky: true},
	{Name: "bash_output", Kind: "job"},
}

func settingsIsBuiltinRoleName(name string) bool {
	return settingsBuiltinRoleNames[settingsNormalizeRoleName(name)]
}

func settingsIsBuiltinReadOnlyRole(name string) bool {
	return settingsBuiltinReadOnlyNames[settingsNormalizeRoleName(name)]
}

func settingsNormalizeRoleName(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-_")
}

func settingsIsValidRoleName(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	return settingsNormalizeRoleName(trimmed) == strings.ToLower(trimmed)
}

func settingsIsRiskyTool(t settingsToolOpt) bool {
	if t.Risky {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(t.Kind)) {
	case "command", "create", "modify":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(t.Name)) {
	case "write", "write_file", "edit", "edit_file", "multi_edit", "apply_patch",
		"delete", "delete_file", "bash", "bash_output", "run_command", "exec", "shell":
		return true
	}
	return false
}

func settingsStarterTools(tools []settingsToolOpt) []string {
	var out []string
	for _, kind := range []string{"view", "find", "search", "list"} {
		for _, t := range tools {
			if t.Kind == kind && t.Name != "" && !settingsIsRiskyTool(t) {
				out = append(out, t.Name)
			}
		}
	}
	if len(out) == 0 {
		return []string{"read", "glob", "grep", "ls"}
	}
	return out
}

func settingsFilterReadOnlyTools(tools []string, catalog []settingsToolOpt) []string {
	risky := make(map[string]bool, len(catalog))
	for _, t := range catalog {
		if settingsIsRiskyTool(t) {
			risky[strings.ToLower(strings.TrimSpace(t.Name))] = true
		}
	}
	var out []string
	for _, name := range tools {
		low := strings.ToLower(strings.TrimSpace(name))
		if low == "" || risky[low] || settingsIsRiskyTool(settingsToolOpt{Name: low}) {
			continue
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return settingsStarterTools(catalog)
	}
	return out
}

// settingsDeduplicateProjects 合并指向同一磁盘目录的多个项目名称，以 " / " 串联并保留出现顺序。
func settingsDeduplicateProjects(raw []settingsProjectChoice) []settingsProjectChoice {
	if len(raw) == 0 {
		return nil
	}
	var order []string
	namesByPath := map[string][]string{}
	for _, pr := range raw {
		p := strings.TrimSpace(pr.Path)
		if p == "" {
			continue
		}
		if _, exists := namesByPath[p]; !exists {
			order = append(order, p)
		}
		name := strings.TrimSpace(pr.Name)
		if name == "" {
			name = p
		}
		namesByPath[p] = append(namesByPath[p], name)
	}
	out := make([]settingsProjectChoice, 0, len(order))
	for _, p := range order {
		out = append(out, settingsProjectChoice{Path: p, Name: strings.Join(namesByPath[p], " / ")})
	}
	return out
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
