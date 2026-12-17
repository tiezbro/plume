// native_deps.go 承载协作类内置原生视图（V04–V14 及 V13b）的薄 Deps 工厂、共享模型选择器与设置/实时态聚合。
package collab

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	viewsreview "plume/internal/app/state/extensions/views/collab/review"
	viewssessions "plume/internal/app/state/extensions/views/collab/sessions"
	viewssidechat "plume/internal/app/state/extensions/views/collab/sidechat"
	viewsspawn "plume/internal/app/state/extensions/views/collab/spawnsession"
	viewssubagents "plume/internal/app/state/extensions/views/collab/subagents"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	turnengine "plume/internal/plugin/engine"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/overlay"
)

// ModelPickerOptions 将当前可用模型列表投影为共享模型选择器选项切片。
func ModelPickerOptions(models []state.ComposerModel) []modelpicker.Option {
	opts := make([]modelpicker.Option, 0, len(models))
	for _, m := range models {
		if id := strings.TrimSpace(m.Id); id != "" {
			opts = append(opts, modelpicker.Option{
				ID:       id,
				ModelID:  strings.TrimSpace(m.ModelID),
				Name:     strings.TrimSpace(m.Name),
				Provider: strings.TrimSpace(m.Provider),
				Window:   strings.TrimSpace(m.Window),
			})
		}
	}
	return opts
}

type pickerReq struct {
	key, selected                         string
	compact, preferTop                    bool
	width                                 float32
	followDefaultLabel, followDefaultHint func() string
	disabled                              func() bool
	onBeforeOpen                          func()
	onOpenChange                          func(bool)
	openNow                               *ui.Signal[uint64]
	onSelect                              func(string)
}

func (h *Host) newPickerRenderer(v pluginsurface.View) func(pickerReq) {
	states := map[string]*modelpicker.State{}
	ui.OnCleanup(func() {
		for k, st := range states {
			st.Close()
			delete(states, k)
		}
	})
	readOpts := func() []modelpicker.Option {
		if h == nil || h.app == nil {
			return nil
		}
		_ = h.app.Signals.Signal(kit.DomainSettings).Get()
		return ModelPickerOptions(h.app.Models)
	}
	return func(req pickerReq) {
		scopeKey := fmt.Sprintf("%s|%s|%s|%s", v.WindowID, v.PaneID, v.SurfaceID, req.key)
		st := states[scopeKey]
		if st == nil {
			st = &modelpicker.State{}
			states[scopeKey] = st
		}
		sel := strings.TrimSpace(req.selected)
		followLbl := req.followDefaultLabel
		if followLbl == nil {
			followLbl = locales.SettingsSideChatModelFollow
		}
		readSel := func() string { return sel }
		notifyOpen := func(open bool) {
			if req.onOpenChange != nil {
				req.onOpenChange(open)
			}
		}
		closeOthers := func() {
			for k, other := range states {
				if k != scopeKey {
					other.Close()
				}
			}
			if req.onBeforeOpen != nil {
				req.onBeforeOpen()
			}
		}
		if req.openNow != nil {
			first := true
			ui.Watch(req.openNow.Get, func(cur, _ uint64) {
				if first {
					first = false
				} else if cur > 0 && !st.Open {
					closeOthers()
					st.SetOpen(true)
					notifyOpen(true)
				}
			})
		}
		trigSpec := modelpicker.TriggerSpec{
			Key:                scopeKey + "-trigger",
			SelectedID:         readSel,
			Options:            readOpts,
			FollowDefaultLabel: followLbl,
			Width:              cmp.Or(req.width, float32(168)),
			Disabled:           req.disabled,
			OnClick: func() {
				if req.disabled == nil || !req.disabled() {
					if !st.Open {
						closeOthers()
					}
					st.Toggle()
					notifyOpen(st.Open)
				}
			},
		}
		if req.compact {
			turnhost.BuildCompactModelPickerTrigger(st, trigSpec)
		} else {
			modelpicker.BuildTrigger(st, trigSpec)
		}
		place := overlay.PlacementBottom
		if req.preferTop {
			place = overlay.PlacementTop
		}
		modelpicker.BuildPopover(st, modelpicker.Spec{
			Key:                scopeKey + "-popover",
			SelectedID:         readSel,
			Options:            readOpts,
			FollowDefaultLabel: followLbl,
			FollowDefaultHint:  req.followDefaultHint,
			Placement:          place,
			Align:              overlay.AlignEnd,
			OnClose:            func() { notifyOpen(false) },
			OnSelect: func(modelID string) {
				if req.onSelect != nil {
					req.onSelect(strings.TrimSpace(modelID))
				}
				notifyOpen(false)
			},
		})
	}
}

// SpawnModelPicker 构造供 V06–V08 spawnsession 原生视图使用的共享模型选择器回调。
func (h *Host) SpawnModelPicker(v pluginsurface.View) func(viewsspawn.ModelPickerOptions) {
	render := h.newPickerRenderer(v)
	return func(o viewsspawn.ModelPickerOptions) {
		render(pickerReq{
			key:                o.Key,
			selected:           o.Selected,
			compact:            o.Compact,
			width:              o.Width,
			preferTop:          o.PreferTop,
			followDefaultLabel: o.FollowDefaultLabel,
			followDefaultHint:  o.FollowDefaultHint,
			disabled:           o.Disabled,
			onBeforeOpen:       o.OnBeforeOpen,
			onSelect:           o.OnSelect,
		})
	}
}

// SideChatModelPicker 构造供 V09–V11 sidechat 原生视图使用的共享模型选择器回调。
func (h *Host) SideChatModelPicker(v pluginsurface.View) func(viewssidechat.ModelPickerOptions) {
	render := h.newPickerRenderer(v)
	return func(o viewssidechat.ModelPickerOptions) {
		render(pickerReq{
			key:                o.Key,
			selected:           o.Selected,
			compact:            o.Compact,
			width:              o.Width,
			preferTop:          o.PreferTop,
			followDefaultLabel: o.FollowDefaultLabel,
			followDefaultHint:  o.FollowDefaultHint,
			disabled:           o.Disabled,
			onBeforeOpen:       o.OnBeforeOpen,
			openNow:            o.OpenNow,
			onSelect:           o.OnSelect,
		})
	}
}

// SubagentsModelPicker 构造供 V12–V14 subagents 原生视图使用的共享模型选择器回调。
func (h *Host) SubagentsModelPicker(v pluginsurface.View) func(viewssubagents.ModelPickerOptions) {
	render := h.newPickerRenderer(v)
	return func(o viewssubagents.ModelPickerOptions) {
		render(pickerReq{
			key:                o.Key,
			selected:           o.Selected,
			compact:            o.Compact,
			width:              o.Width,
			preferTop:          o.PreferTop,
			followDefaultLabel: o.FollowDefaultLabel,
			followDefaultHint:  o.FollowDefaultHint,
			disabled:           o.Disabled,
			onBeforeOpen:       o.OnBeforeOpen,
			onOpenChange:       o.OnOpenChange,
			onSelect:           o.OnSelect,
		})
	}
}

// ResolveSpawnThinking 须在 UI 主线程调用：为 spawnsession 视图解析指定模型或顶层默认模型的思考能力与档位。
func (h *Host) ResolveSpawnThinking(sessionID, modelID string) viewsspawn.ModelThinkingInfo {
	if h == nil || h.app == nil {
		return viewsspawn.ModelThinkingInfo{SupportsThinking: true}
	}
	m, ok := h.ResolveTopLevelSpawnModel(sessionID, modelID)
	defEff := string(h.app.Prefs.ResolvedThinkingEffort())
	if cwd := strings.TrimSpace(h.app.SessionCWD(sessionID)); cwd != "" && h.app.ProjectModelOverrideFor != nil {
		defEff = cmp.Or(strings.TrimSpace(h.app.ProjectModelOverrideFor(cwd).Thinking), defEff)
	}
	if !ok {
		return viewsspawn.ModelThinkingInfo{SupportsThinking: true, DefaultEffort: defEff}
	}
	info := viewsspawn.ModelThinkingInfo{
		SupportsThinking: m.SupportsThinking,
		DefaultEffort:    defEff,
		DefaultModelName: cmp.Or(strings.TrimSpace(m.Name), strings.TrimSpace(m.ModelID), strings.TrimSpace(m.Id)),
	}
	if m.SupportsThinking {
		lang := ""
		if c := currentUIContext(); c != nil {
			lang = ui.Untrack(c.Locale)
		}
		msg := locales.In(lang)
		for _, opt := range kit.ThinkingOptionsForModel(true, m.ThinkingOptions) {
			isDef := slices.ContainsFunc(m.ThinkingOptions, func(x llm.ThinkingOption) bool {
				return x.ID == opt.Value && x.IsDefault
			})
			info.Options = append(info.Options, viewsspawn.ThinkingOption{
				ID:        string(opt.Value),
				Label:     opt.Label(msg),
				Detail:    opt.Detail(msg),
				IsDefault: isDef,
			})
		}
	}
	return info
}

// PreviewFileFunc 构造供 V04 review 简报卡片使用的受控文件预览回调。
func (h *Host) PreviewFileFunc(v pluginsurface.View) func(sessionID, relPath string) error {
	return func(sessionID, relPath string) error {
		if h == nil || h.deps.ResolveFilePreviewPath == nil || h.deps.OpenFilePreview == nil {
			return errors.New("file preview unavailable")
		}
		resolved, err := h.deps.ResolveFilePreviewPath(cmp.Or(strings.TrimSpace(sessionID), strings.TrimSpace(v.SessionID)), relPath)
		if err == nil {
			h.deps.OpenFilePreview(resolved)
		}
		return err
	}
}

// OpenSession 须在 UI 主线程调用：校验目标会话存在后原地切焦或在分屏窗格打开。
func (h *Host) OpenSession(targetSessionID string, split bool) error {
	sid := strings.TrimSpace(targetSessionID)
	if sid == "" {
		return errors.New("target sessionId is required")
	}
	if h == nil || h.app == nil {
		return errors.New("host unavailable")
	}
	if _, ok := h.app.FindSession(sid); !ok {
		return fmt.Errorf("session %q not found", sid)
	}
	if !split {
		if h.sessions == nil {
			return errors.New("session controller unavailable")
		}
		h.sessions.OpenSession(sid)
		return nil
	}
	if h.deps.OpenSplitSession == nil || !h.deps.OpenSplitSession(sid) {
		return errors.New("failed to open split session")
	}
	return nil
}

// EngineMeta 查询指定外部引擎提供方的展示名称与图标名。
func (h *Host) EngineMeta(provider string) (string, string, bool) {
	if rt := h.pluginRuntime(); rt != nil {
		meta, ok := turnengine.LookupEngineDisplayMeta(rt.AgentRegistry(), provider)
		return meta.DisplayName, meta.Icon, ok
	}
	return "", "", false
}

// DraftInParentFunc 构造将续跑或重派文本写入父会话草稿框并弹出提示的受控回调。
func (h *Host) DraftInParentFunc(v pluginsurface.View) func(parentSessionID, text, toast string) {
	return func(parentSessionID, text, toast string) {
		if h == nil || h.app == nil || h.sessions == nil {
			return
		}
		pid := cmp.Or(
			strings.TrimSpace(parentSessionID),
			strings.TrimSpace(v.OwnerSessionID),
			strings.TrimSpace(v.SessionID),
			strings.TrimSpace(h.app.ActiveSessionID()),
		)
		if pid == "" || strings.TrimSpace(text) == "" {
			return
		}
		h.sessions.ApplyComposerDraft(pid, text, false, nil)
		if msg := strings.TrimSpace(toast); msg != "" {
			h.app.PushToast(ui.Toast{Title: msg, Type: "info"})
		}
	}
}

// SubagentSettingsCatalog 须在 UI 主线程调用：聚合项目列表、模型与思考档位目录、默认偏好及注册工具清单供 V14 设置页消费。
func (h *Host) SubagentSettingsCatalog() viewssubagents.SettingsCatalog {
	if h == nil || h.app == nil {
		return viewssubagents.SettingsCatalog{}
	}
	activeSID := strings.TrimSpace(h.app.ActiveSessionID())
	cat := viewssubagents.SettingsCatalog{
		ActiveSessionID: activeSID,
		ActiveCWD:       strings.TrimSpace(h.app.SessionCWD(activeSID)),
		DefaultModel:    strings.TrimSpace(h.app.Prefs.Model),
		DefaultThinking: string(h.app.Prefs.ResolvedThinkingEffort()),
	}
	if m, ok := h.app.ActiveModel(); cat.DefaultModel == "" && ok {
		cat.DefaultModel = strings.TrimSpace(m.Id)
	}
	for _, pr := range h.app.Projects {
		if p := strings.TrimSpace(pr.Path); p != "" {
			cat.Projects = append(cat.Projects, viewssubagents.SettingsProjectOption{
				ID:   pr.ID,
				Name: cmp.Or(strings.TrimSpace(pr.Name), filepath.Base(p)),
				Path: p,
			})
		}
	}
	for _, m := range h.app.Models {
		opt := viewssubagents.SettingsModelOption{
			ID:               strings.TrimSpace(m.Id),
			ModelID:          strings.TrimSpace(m.ModelID),
			Name:             strings.TrimSpace(m.Name),
			Provider:         strings.TrimSpace(m.Provider),
			ProviderID:       strings.TrimSpace(m.ProviderID),
			SupportsThinking: m.SupportsThinking,
		}
		for _, lv := range m.ThinkingOptions {
			opt.ThinkingOptions = append(opt.ThinkingOptions, viewssubagents.SettingsThinkingOption{
				ID:        string(lv.ID),
				Label:     lv.Label,
				IsDefault: lv.IsDefault,
			})
		}
		cat.Models = append(cat.Models, opt)
	}
	if h.rt != nil && h.rt.Agent != nil && h.rt.Agent.Registry() != nil {
		reg := h.rt.Agent.Registry()
		for _, meta := range reg.ToolMetas() {
			opt := viewssubagents.SettingsToolOption{Name: meta.Name, Kind: string(meta.Kind)}
			if t, ok := reg.Lookup(meta.Name); ok && t != nil {
				opt.Description = t.Definition().Description
				opt.ReadOnly = t.ReadOnly()
			}
			cat.Tools = append(cat.Tools, opt)
		}
	}
	return cat
}

// SubagentChildLiveMeta 须在 UI 渲染期调用：实时订阅并投影子智能体本地子会话的审批、重连、写入与活跃工具状态。
func (h *Host) SubagentChildLiveMeta(childSessionID string) viewssubagents.ChildLiveMeta {
	cid := strings.TrimSpace(childSessionID)
	if h == nil || h.app == nil || cid == "" {
		return viewssubagents.ChildLiveMeta{}
	}
	_ = h.app.Signals.Watch(kit.DomainChat)
	_ = h.app.Signals.Watch(kit.DomainOverlays)
	var msgs []*state.ChatMessage
	if v := h.app.Views[cid]; v != nil {
		msgs = v.Messages
	}
	meta := state.DeriveChildSessionLiveMeta(cid, h.app.AgentRuntime.Approvals, msgs)
	return viewssubagents.ChildLiveMeta{
		WaitingApproval: meta.WaitingApproval,
		Reconnecting:    meta.Reconnecting,
		CurrentActivity: meta.CurrentActivity,
		Writing:         meta.Writing,
	}
}

// NewReviewViewDeps 为 V04 plume.review 审阅简报卡片构造宿主依赖。
func (h *Host) NewReviewViewDeps(v pluginsurface.View) viewsreview.Deps {
	return viewsreview.Deps{Preview: h.PreviewFileFunc(v)}
}

// NewSessionsViewDeps 为 V05 plume.sessions 发信回执卡片构造宿主依赖。
func (h *Host) NewSessionsViewDeps() viewssessions.Deps {
	return viewssessions.Deps{OpenSession: h.OpenSession}
}

// NewSpawnSessionViewDeps 为 V06–V08 plume.spawn-session 原生视图构造宿主依赖。
func (h *Host) NewSpawnSessionViewDeps(v pluginsurface.View) viewsspawn.Deps {
	return viewsspawn.Deps{
		ModelPicker:     h.SpawnModelPicker(v),
		ResolveThinking: h.ResolveSpawnThinking,
	}
}

// NewSideChatViewDeps 为 V09–V11 plume.side-chat 原生视图构造宿主依赖。
func (h *Host) NewSideChatViewDeps(v pluginsurface.View) viewssidechat.Deps {
	ensureView := func(sid string) { _ = h.EnsureSessionViewOnUI(sid) }
	buildChild, addQuote := turnhost.CollabSideChatChildPair(h.app, h.transcript, v, ensureView)
	return viewssidechat.Deps{
		ModelPicker:   h.SideChatModelPicker(v),
		BuildChild:    buildChild,
		AddChildQuote: addQuote,
	}
}

// NewSubagentsViewDeps 为 V12–V14 及 V13b plume.subagents 原生视图构造宿主依赖。
func (h *Host) NewSubagentsViewDeps(v pluginsurface.View, onChildOverlayChange func(bool)) viewssubagents.Deps {
	ensureView := func(sid string) { _ = h.EnsureSessionViewOnUI(sid) }
	return viewssubagents.Deps{
		ModelPicker:          h.SubagentsModelPicker(v),
		BuildChild:           turnhost.CollabSubagentChildBuilder(h.app, h.transcript, v, ensureView),
		EngineMeta:           h.EngineMeta,
		DraftInParent:        h.DraftInParentFunc(v),
		BoundTaskID:          func(tabID int) string { return h.subagentTabs.BoundTaskID(tabID) },
		OnSelectedTask:       h.SetSelectedSubagentTaskID,
		SettingsCatalog:      h.SubagentSettingsCatalog,
		ChildLiveMeta:        h.SubagentChildLiveMeta,
		OnChildOverlayChange: onChildOverlayChange,
	}
}

func currentUIContext() (c *ui.Context) {
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	return ui.Current()
}
