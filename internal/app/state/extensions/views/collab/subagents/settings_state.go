// settings_state.go 定义子智能体角色设置页的纯值 DTO、编辑态信号、草稿留存、项目去重与工具安全辅助。
package subagents

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/mascot"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	settingsRPCListRoles   = "subagents.list_roles"
	settingsRPCSaveRole    = "subagents.save_role"
	settingsRPCDeleteRole  = "subagents.delete_role"
	settingsRPCSetChoice   = "subagents.set_choice"
	settingsRPCSetDisabled = "subagents.set_disabled"

	settingsSourceBuiltin   = "builtin"
	settingsSourceUser      = "user"
	settingsSourceWorkspace = "workspace"
)

// settingsRoleSpec 与后端 B/collab/subagents/roles.go 的 RoleSpec JSON 字段一一对齐。
type settingsRoleSpec struct {
	Name            string          `json:"name"`
	Label           string          `json:"label"`
	LabelZH         string          `json:"labelZh,omitempty"`
	Description     string          `json:"description"`
	DescriptionZH   string          `json:"descriptionZh,omitempty"`
	Color           string          `json:"color"`
	Avatar          string          `json:"avatar,omitempty"`
	Tag             string          `json:"tag"`
	AllTools        bool            `json:"allTools,omitempty"`
	Tools           []string        `json:"tools,omitempty"`
	DisallowedTools []string        `json:"disallowedTools,omitempty"`
	ReadOnly        bool            `json:"readOnly,omitempty"`
	Model           string          `json:"model,omitempty"`
	Thinking        string          `json:"thinking,omitempty"`
	CheckpointTurns int             `json:"checkpointTurns,omitempty"`
	OutputSchema    json.RawMessage `json:"outputSchema,omitempty"`
	YieldMode       string          `json:"yieldMode,omitempty"`
	Prompt          string          `json:"prompt"`
	Source          string          `json:"source"`
	SourcePath      string          `json:"sourcePath,omitempty"`
	Customized      bool            `json:"customized,omitempty"`
}

func (r settingsRoleSpec) clone() settingsRoleSpec {
	cp := r
	cp.Tools = slices.Clone(r.Tools)
	cp.DisallowedTools = slices.Clone(r.DisallowedTools)
	if len(r.OutputSchema) > 0 {
		cp.OutputSchema = append(json.RawMessage(nil), r.OutputSchema...)
	}
	return cp
}

func (r settingsRoleSpec) hasOutputSchema() bool {
	return len(strings.TrimSpace(string(r.OutputSchema))) > 0
}

func (r settingsRoleSpec) isCustomized() bool {
	return r.Customized || (r.Source != settingsSourceBuiltin && settingsIsBuiltinRoleName(r.Name))
}

func (r settingsRoleSpec) isEffectiveReadOnly() bool {
	return r.ReadOnly || settingsIsBuiltinReadOnlyRole(r.Name)
}

// settingsCustomRolePayload 与后端 CustomRoleRecord JSON 字段严格对齐，用于 subagents.save_role。
type settingsCustomRolePayload struct {
	Name            string          `json:"name"`
	Label           string          `json:"label,omitempty"`
	Description     string          `json:"description,omitempty"`
	Color           string          `json:"color,omitempty"`
	Avatar          string          `json:"avatar,omitempty"`
	Tag             string          `json:"tag,omitempty"`
	AllTools        bool            `json:"allTools,omitempty"`
	Tools           []string        `json:"tools,omitempty"`
	DisallowedTools []string        `json:"disallowedTools,omitempty"`
	ReadOnly        bool            `json:"readOnly,omitempty"`
	Model           string          `json:"model,omitempty"`
	Thinking        string          `json:"thinking,omitempty"`
	CheckpointTurns int             `json:"checkpointTurns,omitempty"`
	OutputSchema    json.RawMessage `json:"outputSchema,omitempty"`
	YieldMode       string          `json:"yieldMode,omitempty"`
	Prompt          string          `json:"prompt"`
	Scope           string          `json:"scope,omitempty"`
	CWD             string          `json:"cwd,omitempty"`
}

// settingsChoice 与后端 AgentChoice JSON 字段严格对齐，用于 subagents.set_choice。
type settingsChoice struct {
	Agent    string `json:"agent"`
	Model    string `json:"model,omitempty"`
	Thinking string `json:"thinking,omitempty"`
}

type settingsModelOption struct {
	ID               string                `json:"id"`
	ModelID          string                `json:"modelId,omitempty"`
	Name             string                `json:"name,omitempty"`
	Provider         string                `json:"provider,omitempty"`
	AgentID          string                `json:"agentId,omitempty"`
	Window           string                `json:"window,omitempty"`
	SupportsThinking bool                  `json:"supportsThinking,omitempty"`
	ThinkingOptions  []settingsThinkingOpt `json:"thinkingOptions,omitempty"`
}

type settingsThinkingOpt struct {
	ID        string `json:"id"`
	Label     string `json:"label,omitempty"`
	Detail    string `json:"detail,omitempty"`
	IsDefault bool   `json:"isDefault,omitempty"`
}

type settingsProjectChoice struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	Path string `json:"path"`
}

type settingsToolOpt struct {
	Name  string `json:"name"`
	Kind  string `json:"kind,omitempty"`
	Risky bool   `json:"risky,omitempty"`
}

type settingsInitialContext struct {
	Projects        []settingsProjectChoice `json:"projects,omitempty"`
	WorkspacePath   string                  `json:"workspacePath,omitempty"`
	WorkspaceName   string                  `json:"workspaceName,omitempty"`
	Models          []settingsModelOption   `json:"models,omitempty"`
	DefaultModel    string                  `json:"defaultModel,omitempty"`
	DefaultThinking string                  `json:"defaultThinking,omitempty"`
	Tools           []settingsToolOpt       `json:"tools,omitempty"`
}

type settingsListRolesResp struct {
	Roles           []settingsRoleSpec        `json:"roles"`
	Disabled        map[string]bool           `json:"disabled"`
	Choices         map[string]settingsChoice `json:"choices"`
	Projects        []settingsProjectChoice   `json:"projects,omitempty"`
	Models          []settingsModelOption     `json:"models,omitempty"`
	DefaultModel    string                    `json:"defaultModel,omitempty"`
	DefaultThinking string                    `json:"defaultThinking,omitempty"`
	Tools           []settingsToolOpt         `json:"tools,omitempty"`
}

type settingsRoleDraft struct {
	Name        string
	Description string
	Prompt      string
	Avatar      string
	AllTools    bool
	ReadOnly    bool
	Tools       []string
}

func settingsCloneDraft(d settingsRoleDraft) settingsRoleDraft {
	d.Tools = slices.Clone(d.Tools)
	return d
}

type settingsStashedDraft struct {
	draft settingsRoleDraft
	scope string
}

type settingsEditorState struct {
	role             *settingsRoleSpec
	copy             bool
	leaving          bool
	advancedOpen     bool
	avatarPickerOpen bool
	scopeOpen        bool
	focusName        bool
	project          string
	projectName      string
	draftKey         string
	errText          string
	initialDraft     settingsRoleDraft
	draft            settingsRoleDraft
	initialScope     string
	scope            string
	avatarBtn        ui.Element
	scopeBtn         ui.Element
	nameHandle       ui.Element
	descHandle       ui.Element
	scroll           *ui.ScrollState
	owners           map[string]string
	taken            []display.Avatar

	rev                 *ui.Signal[uint64]
	nameSig             *ui.Signal[string]
	descSig             *ui.Signal[string]
	promptSig           *ui.Signal[string]
	avatarSig           *ui.Signal[string]
	errSig              *ui.Signal[string]
	scopeSig            *ui.Signal[string]
	toolsSegSig         *ui.Signal[int]
	leavingSig          *ui.Signal[bool]
	advancedOpenSig     *ui.Signal[bool]
	avatarPickerOpenSig *ui.Signal[bool]
	scopeOpenSig        *ui.Signal[bool]
	savingSig           *ui.Signal[bool]
	previewStateSig     *ui.Signal[mascot.State]
}

func (ed *settingsEditorState) ensureScroll() *ui.ScrollState {
	if ed.scroll == nil {
		ed.scroll = ui.NewScrollState()
	}
	return ed.scroll
}

func (ed *settingsEditorState) bump() {
	if ed != nil && ed.rev != nil {
		ed.rev.Update(func(v uint64) uint64 { return v + 1 })
	}
}

func (ed *settingsEditorState) setErr(text string) {
	ed.errText = text
	ed.errSig.Set(text)
}

func (ed *settingsEditorState) setLeaving(on bool) {
	ed.leaving = on
	ed.leavingSig.Set(on)
}

func (ed *settingsEditorState) clearErrAndLeaving() {
	ed.setErr("")
	ed.setLeaving(false)
}

func (ed *settingsEditorState) setAvatar(av string) {
	ed.draft.Avatar = av
	ed.avatarSig.Set(av)
}

func (ed *settingsEditorState) setScope(sc string) {
	ed.scope = sc
	ed.scopeSig.Set(sc)
}

func (ed *settingsEditorState) setAvatarPickerOpen(on bool) {
	ed.avatarPickerOpen = on
	ed.avatarPickerOpenSig.Set(on)
}

func (ed *settingsEditorState) setScopeOpen(on bool) {
	ed.scopeOpen = on
	ed.scopeOpenSig.Set(on)
}

func (ed *settingsEditorState) setAdvancedOpen(on bool) {
	ed.advancedOpen = on
	ed.advancedOpenSig.Set(on)
}

func (ed *settingsEditorState) isDirty() bool {
	if ed == nil {
		return false
	}
	a := ed.draft
	b := ed.initialDraft
	return ed.scope != ed.initialScope ||
		a.Name != b.Name ||
		a.Description != b.Description ||
		a.Prompt != b.Prompt ||
		a.AllTools != b.AllTools ||
		a.ReadOnly != b.ReadOnly ||
		a.Avatar != b.Avatar ||
		!slices.Equal(a.Tools, b.Tools)
}

type settingsState struct {
	view pluginsurface.View
	deps Deps
	ctx  *ui.Context

	alive   bool
	unsub   func()
	listGen uint64
	loading bool

	roles           []settingsRoleSpec
	disabled        map[string]bool
	choices         map[string]settingsChoice
	projects        []settingsProjectChoice
	models          []settingsModelOption
	defaultModel    string
	defaultThinking string
	tools           []settingsToolOpt

	scopeMode           string
	projectPath         string
	activeCWD           string
	query               string
	notice              string
	errText             string
	highlightName       string
	modelMenuAgent      string
	thinkingMenuAgent   string
	scopeMenuOpen       bool
	hostModelPickerOpen bool
	lastChildOverlay    bool
	deleteFromEditor    bool

	revSig        *ui.Signal[uint64]
	overlaySig    *ui.Signal[uint64]
	querySig      *ui.Signal[string]
	activeMenuSig *ui.Signal[string]

	scopeBtn        ui.Element
	searchHandle    ui.Element
	modelAnchors    map[string]*ui.Element
	thinkingAnchors map[string]*ui.Element
	editor          *settingsEditorState
	deleteTarget    *settingsRoleSpec
	drafts          map[string]settingsStashedDraft
}

func newSettingsState(v pluginsurface.View, deps Deps, c *ui.Context) *settingsState {
	st := &settingsState{
		view:            v,
		deps:            deps,
		ctx:             c,
		alive:           true,
		disabled:        map[string]bool{},
		choices:         map[string]settingsChoice{},
		tools:           slices.Clone(settingsDefaultTools),
		scopeMode:       settingsSourceUser,
		revSig:          ui.NewSignal[uint64](0),
		overlaySig:      ui.NewSignal[uint64](0),
		querySig:        ui.NewSignal(""),
		activeMenuSig:   ui.NewSignal(""),
		modelAnchors:    map[string]*ui.Element{},
		thinkingAnchors: map[string]*ui.Element{},
		drafts:          map[string]settingsStashedDraft{},
	}
	var initCtx settingsInitialContext
	if decodeJSON(v.InitialContext, &initCtx) {
		if len(initCtx.Projects) > 0 {
			st.projects = settingsDeduplicateProjects(initCtx.Projects)
		} else if wp := strings.TrimSpace(initCtx.WorkspacePath); wp != "" {
			name := settingsChooseStr(strings.TrimSpace(initCtx.WorkspaceName) != "", strings.TrimSpace(initCtx.WorkspaceName), wp)
			st.projects = []settingsProjectChoice{{Name: name, Path: wp}}
		}
		if len(initCtx.Models) > 0 {
			st.models = initCtx.Models
		}
		if dm := strings.TrimSpace(initCtx.DefaultModel); dm != "" {
			st.defaultModel = dm
		}
		if dt := strings.TrimSpace(initCtx.DefaultThinking); dt != "" {
			st.defaultThinking = dt
		}
		if len(initCtx.Tools) > 0 {
			st.tools = initCtx.Tools
		}
	}
	st.syncHostCatalog()
	return st
}

func (st *settingsState) cleanup() {
	st.alive = false
	st.hostModelPickerOpen = false
	st.syncChildOverlay()
	if st.unsub != nil {
		st.unsub()
		st.unsub = nil
	}
}

func (st *settingsState) hasChildOverlay() bool {
	return st.editor != nil ||
		st.deleteTarget != nil ||
		st.scopeMenuOpen ||
		st.modelMenuAgent != "" ||
		st.thinkingMenuAgent != "" ||
		st.hostModelPickerOpen
}

func (st *settingsState) syncChildOverlay() {
	open := st.alive && st.hasChildOverlay()
	if open == st.lastChildOverlay {
		return
	}
	st.lastChildOverlay = open
	if st.deps.OnChildOverlayChange != nil {
		st.deps.OnChildOverlayChange(open)
	}
}

func (st *settingsState) bumpData() {
	if st.alive && st.revSig != nil {
		st.revSig.Update(func(v uint64) uint64 { return v + 1 })
	}
}

func (st *settingsState) bumpOverlay() {
	st.syncChildOverlay()
	if st.alive && st.overlaySig != nil {
		st.overlaySig.Update(func(v uint64) uint64 { return v + 1 })
	}
}

func (st *settingsState) syncMenus() {
	val := ""
	switch {
	case st.scopeMenuOpen:
		val = "scope"
	case st.modelMenuAgent != "":
		val = "model:" + st.modelMenuAgent
	case st.thinkingMenuAgent != "":
		val = "think:" + st.thinkingMenuAgent
	}
	if st.activeMenuSig.Peek() != val {
		st.activeMenuSig.Set(val)
	}
}

func (st *settingsState) closeAllMenus() {
	st.scopeMenuOpen = false
	st.modelMenuAgent = ""
	st.thinkingMenuAgent = ""
	st.syncMenus()
}

func (st *settingsState) closeTransientOverlays() {
	st.stashEditorDraft()
	st.editor = nil
	st.hostModelPickerOpen = false
	st.closeAllMenus()
	st.clearDeleteTarget()
	st.bumpOverlay()
}

func (st *settingsState) clearDeleteTarget() {
	st.deleteTarget = nil
	st.deleteFromEditor = false
}

func (st *settingsState) anchorFor(m map[string]*ui.Element, name string) *ui.Element {
	el := m[name]
	if el == nil {
		el = &ui.Element{}
		m[name] = el
	}
	return el
}

func (st *settingsState) modelAnchor(name string) *ui.Element {
	return st.anchorFor(st.modelAnchors, name)
}

func (st *settingsState) thinkingAnchor(name string) *ui.Element {
	return st.anchorFor(st.thinkingAnchors, name)
}

func (st *settingsState) stashEditorDraft() {
	if ed := st.editor; ed != nil {
		if ed.isDirty() {
			st.drafts[ed.draftKey] = settingsStashedDraft{
				draft: settingsCloneDraft(ed.draft),
				scope: ed.scope,
			}
		} else {
			delete(st.drafts, ed.draftKey)
		}
	}
}

func (st *settingsState) clearEditorDraft(key string) {
	delete(st.drafts, key)
}

func (st *settingsState) activeProject() *settingsProjectChoice {
	if st.scopeMode != settingsSourceWorkspace {
		return nil
	}
	target := strings.TrimSpace(st.projectPath)
	if target == "" {
		target = strings.TrimSpace(st.activeCWD)
	}
	if target == "" {
		return nil
	}
	for i := range st.projects {
		if st.projects[i].Path == target {
			return &st.projects[i]
		}
	}
	return &settingsProjectChoice{Name: settingsPathBaseName(target), Path: target}
}

func (st *settingsState) availableTools() []settingsToolOpt {
	if len(st.tools) > 0 {
		return st.tools
	}
	return settingsDefaultTools
}

func (st *settingsState) openEditor(role *settingsRoleSpec, copyMode bool, avatars map[string]display.Avatar) {
	st.closeAllMenus()
	editing := role != nil && !copyMode
	taken := make([]display.Avatar, 0, len(st.roles))
	owners := make(map[string]string, len(st.roles))
	for _, r := range st.roles {
		if editing && r.Name == role.Name {
			continue
		}
		av := settingsAvatarFor(avatars, r.Name)
		taken = append(taken, av)
		owners[display.FormatAvatar(av)] = r.Name
	}

	initFace := display.FreshMascotAvatar(taken)
	if editing {
		initFace = settingsAvatarFor(avatars, role.Name)
	}
	projPath := ""
	projName := ""
	if ap := st.activeProject(); ap != nil {
		projPath = ap.Path
		projName = ap.Name
	} else if st.activeCWD != "" {
		projPath = st.activeCWD
		projName = settingsPathBaseName(st.activeCWD)
		for i := range st.projects {
			if st.projects[i].Path == st.activeCWD {
				projName = st.projects[i].Name
				break
			}
		}
	}
	initScope := settingsSourceUser
	if role != nil && role.Source == settingsSourceWorkspace && !copyMode {
		initScope = settingsSourceWorkspace
	} else if role == nil && st.scopeMode == settingsSourceWorkspace && projPath != "" {
		initScope = settingsSourceWorkspace
	}

	tools := st.availableTools()
	initDraft := settingsRoleDraft{
		Tools:  settingsStarterTools(tools),
		Avatar: display.FormatAvatar(initFace),
	}
	if role != nil {
		name := role.Name
		if copyMode {
			name += "-copy"
		}
		ro := !copyMode && settingsIsBuiltinReadOnlyRole(role.Name)
		initDraft = settingsRoleDraft{
			Name:        name,
			Description: role.Description,
			Prompt:      role.Prompt,
			AllTools:    role.AllTools && !ro,
			ReadOnly:    ro,
			Tools:       slices.Clone(role.Tools),
			Avatar:      display.FormatAvatar(initFace),
		}
	}

	recID := "new"
	var roleCopy *settingsRoleSpec
	if role != nil {
		recID = role.Source + ":" + role.Name
		cp := role.clone()
		roleCopy = &cp
	}
	draftKey := fmt.Sprintf("%s|%s|%v", projPath, recID, copyMode)
	curDraft := settingsCloneDraft(initDraft)
	curScope := initScope
	if stashed, ok := st.drafts[draftKey]; ok {
		curDraft = settingsCloneDraft(stashed.draft)
		curScope = stashed.scope
	}

	segIdx := 1
	if curDraft.AllTools && !curDraft.ReadOnly {
		segIdx = 0
	}
	st.editor = &settingsEditorState{
		role: roleCopy, copy: copyMode, project: projPath, projectName: projName,
		draftKey: draftKey, initialDraft: initDraft, initialScope: initScope,
		draft: curDraft, scope: curScope, focusName: !editing, owners: owners, taken: taken,
		scroll: ui.NewScrollState(), rev: ui.NewSignal[uint64](0),
		nameSig: ui.NewSignal(curDraft.Name), descSig: ui.NewSignal(curDraft.Description),
		promptSig: ui.NewSignal(curDraft.Prompt), avatarSig: ui.NewSignal(curDraft.Avatar),
		scopeSig: ui.NewSignal(curScope), toolsSegSig: ui.NewSignal(segIdx),
		errSig: ui.NewSignal(""), leavingSig: ui.NewSignal(false), savingSig: ui.NewSignal(false),
		previewStateSig: ui.NewSignal(mascot.StateIdle),
		advancedOpenSig: ui.NewSignal(false), avatarPickerOpenSig: ui.NewSignal(false),
		scopeOpenSig: ui.NewSignal(false),
	}
	st.bumpOverlay()
}
