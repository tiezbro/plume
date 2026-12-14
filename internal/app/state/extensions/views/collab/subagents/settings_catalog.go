// settings_catalog.go 负责合并宿主实时设置目录（项目/模型/思考档位/工具），并解析模型有效性与思考等级回退。
package subagents

import (
	"slices"
	"strings"

	"plume/internal/infra/locales"
)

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

// syncHostCatalog 从宿主实时回调同步最新工作区路径、项目列表、完整模型目录（含思考档位）与工具清单。
// 宿主实时目录字段非空时优先于 InitialContext 与 RPC 回退数据，避免模型/项目列表陈旧或缺失思考档位。
func (st *settingsState) syncHostCatalog() {
	if st == nil || st.deps.SettingsCatalog == nil {
		return
	}
	cat := st.deps.SettingsCatalog()
	if cwd := strings.TrimSpace(cat.ActiveCWD); cwd != "" {
		st.activeCWD = cwd
	}

	rawProjects := make([]settingsProjectChoice, 0, len(cat.Projects)+1)
	seenActive := false
	for _, pr := range cat.Projects {
		p := strings.TrimSpace(pr.Path)
		if p == "" {
			continue
		}
		if st.activeCWD != "" && p == st.activeCWD {
			seenActive = true
		}
		rawProjects = append(rawProjects, settingsProjectChoice{
			ID:   strings.TrimSpace(pr.ID),
			Name: strings.TrimSpace(pr.Name),
			Path: p,
		})
	}
	if st.activeCWD != "" && !seenActive {
		rawProjects = append(rawProjects, settingsProjectChoice{
			Name: settingsPathBaseName(st.activeCWD),
			Path: st.activeCWD,
		})
	}
	if len(rawProjects) > 0 {
		st.projects = settingsDeduplicateProjects(rawProjects)
	}

	if len(cat.Models) > 0 {
		models := make([]settingsModelOption, 0, len(cat.Models))
		for _, m := range cat.Models {
			id := strings.TrimSpace(m.ID)
			mid := strings.TrimSpace(m.ModelID)
			if id == "" && mid == "" {
				continue
			}
			if id == "" {
				id = mid
			}
			tOpts := make([]settingsThinkingOpt, 0, len(m.ThinkingOptions))
			for _, lv := range m.ThinkingOptions {
				lvID := strings.TrimSpace(lv.ID)
				if lvID == "" {
					continue
				}
				tOpts = append(tOpts, settingsThinkingOpt{
					ID:        lvID,
					Label:     strings.TrimSpace(lv.Label),
					IsDefault: lv.IsDefault,
				})
			}
			models = append(models, settingsModelOption{
				ID:               id,
				ModelID:          mid,
				Name:             strings.TrimSpace(m.Name),
				Provider:         strings.TrimSpace(m.Provider),
				AgentID:          strings.TrimSpace(m.ProviderID),
				SupportsThinking: m.SupportsThinking || len(tOpts) > 0,
				ThinkingOptions:  tOpts,
			})
		}
		if len(models) > 0 {
			st.models = models
		}
	}

	if dm := strings.TrimSpace(cat.DefaultModel); dm != "" {
		st.defaultModel = dm
	}
	if dt := strings.TrimSpace(cat.DefaultThinking); dt != "" {
		st.defaultThinking = dt
	}

	if len(cat.Tools) > 0 {
		tools := make([]settingsToolOpt, 0, len(cat.Tools))
		for _, t := range cat.Tools {
			name := strings.TrimSpace(t.Name)
			if name == "" {
				continue
			}
			kind := strings.ToLower(strings.TrimSpace(t.Kind))
			isKnownSafeKind := kind == "view" || kind == "find" || kind == "search" || kind == "list" || kind == "job"
			risky := !t.ReadOnly && !isKnownSafeKind &&
				(kind != "" || settingsIsRiskyTool(settingsToolOpt{Name: name, Kind: kind}))
			tools = append(tools, settingsToolOpt{
				Name:  name,
				Kind:  strings.TrimSpace(t.Kind),
				Risky: risky,
			})
		}
		if len(tools) > 0 {
			st.tools = tools
		}
	}
}

func (st *settingsState) effectiveWorkspaceCWD() string {
	if p := strings.TrimSpace(st.projectPath); p != "" {
		return p
	}
	if cwd := strings.TrimSpace(st.activeCWD); cwd != "" {
		return cwd
	}
	if len(st.projects) > 0 {
		return strings.TrimSpace(st.projects[0].Path)
	}
	return ""
}

func settingsPathBaseName(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), `/\`)
	if trimmed == "" {
		return strings.TrimSpace(raw)
	}
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 && idx+1 < len(trimmed) {
		return trimmed[idx+1:]
	}
	return trimmed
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
		if !slices.Contains(namesByPath[p], name) {
			namesByPath[p] = append(namesByPath[p], name)
		}
	}
	out := make([]settingsProjectChoice, 0, len(order))
	for _, p := range order {
		out = append(out, settingsProjectChoice{Path: p, Name: strings.Join(namesByPath[p], " / ")})
	}
	return out
}
