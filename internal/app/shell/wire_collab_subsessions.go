// wire_collab_subsessions.go 集中装配轨道一三套纯契约协作插件（plume.spawn-session / plume.side-chat /
// plume.subagents）的种子迁移、11 个协作原生视图静态注册（V04–V14）、无锁角色策略、capext 网关与面板门面（零互斥锁）。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	viewsreview "plume/internal/app/state/extensions/views/collab/review"
	viewssessions "plume/internal/app/state/extensions/views/collab/sessions"
	viewssidechat "plume/internal/app/state/extensions/views/collab/sidechat"
	viewsspawn "plume/internal/app/state/extensions/views/collab/spawnsession"
	viewssubagents "plume/internal/app/state/extensions/views/collab/subagents"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
	collabreview "plume/internal/plugin/builtin/collab/review"
	collabsessions "plume/internal/plugin/builtin/collab/sessions"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabspawnsession "plume/internal/plugin/builtin/collab/spawnsession"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/overlay"
)

const reviewBriefCardSlotID = "review-brief-card"

// registerCollabSubsessionContractPlugins 将三套轨道一纯契约协作插件注册入微内核，并迁移旧版 Prefs 种子。
func registerCollabSubsessionContractPlugins(a *state.App, rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	var spawnSeed *collabspawnsession.Settings
	var sideSeed *collabsidechat.Settings
	if a != nil {
		var sSpawn collabspawnsession.Settings
		if ok, err := a.Prefs.DecodeLegacyPluginSetting(collabspawnsession.PluginID, &sSpawn); err == nil && ok && (sSpawn.Offers != nil || len(sSpawn.Dismissed) > 0) {
			spawnSeed = &sSpawn
		}
		var sSide collabsidechat.Settings
		if ok, err := a.Prefs.DecodeLegacyPluginSetting(collabsidechat.PluginID, &sSide); err == nil && ok &&
			(strings.TrimSpace(sSide.DefaultModelID) != "" || sSide.ConfirmCloseTab != nil) {
			sideSeed = &sSide
		}
		if dir := strings.TrimSpace(a.DataDir); dir != "" {
			base := filepath.Join(dir, "plugins", collabsidechat.PluginID)
			bRaw, _ := os.ReadFile(filepath.Join(base, "bindings.json"))
			mRaw, _ := os.ReadFile(filepath.Join(base, "marks.json"))
			if len(bRaw) > 0 || len(mRaw) > 0 {
				sideSeed = cmp.Or(sideSeed, &collabsidechat.Settings{})
				sideSeed.SeedBindingsJSON, sideSeed.SeedMarksJSON = bRaw, mRaw
			}
		}
	}
	spawnM, spawnRun := collabspawnsession.ContractSpec(pluginapi.Identity{ID: collabspawnsession.PluginID, Version: collabspawnsession.DefaultVersion}, spawnSeed)
	sideM, sideRun := collabsidechat.ContractSpec(pluginapi.Identity{ID: collabsidechat.PluginID, Version: collabsidechat.DefaultVersion}, sideSeed)
	subM, subRun := collabsubagents.ContractSpec(pluginapi.Identity{ID: collabsubagents.PluginID, Version: collabsubagents.DefaultVersion})
	return errors.Join(
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: spawnM, RunStream: spawnRun}),
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: sideM, RunStream: sideRun}),
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: subM, RunStream: subRun}),
	)
}

// registerCollabNativeViews 在 pluginui.Manager 上静态注册全部 12 个协作插件原生视图入口（V04–V14 + 子智能体投递行）。
func (a *app) registerCollabNativeViews(mgr *pluginui.Manager) error {
	if a == nil || mgr == nil {
		return pluginui.ErrManagerClosed
	}
	reg := func(pid string, slot pluginapi.UISlotKind, slotID string, fn pluginui.NativeViewRenderer) error {
		return mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: pid, Slot: slot, SlotID: slotID}, fn)
	}
	spawnView := func(build func(pluginsurface.View, viewsspawn.Deps)) pluginui.NativeViewRenderer {
		return func(v pluginsurface.View) {
			build(v, viewsspawn.Deps{ModelPicker: a.spawnModelPicker(v), ResolveThinking: a.resolveSpawnThinking})
		}
	}
	ensureView := func(sid string) { a.ensureCollabSessionViewOnUI(sid) }
	sideView := func(build func(pluginsurface.View, viewssidechat.Deps)) pluginui.NativeViewRenderer {
		return func(v pluginsurface.View) {
			buildChild, addQuote := turnhost.CollabSideChatChildPair(&a.App, &a.chat.transcript, v, ensureView)
			build(v, viewssidechat.Deps{
				ModelPicker:   a.sideChatModelPicker(v),
				BuildChild:    buildChild,
				AddChildQuote: addQuote,
			})
		}
	}
	subView := func(build func(pluginsurface.View, viewssubagents.Deps)) pluginui.NativeViewRenderer {
		return func(v pluginsurface.View) {
			build(v, viewssubagents.Deps{
				ModelPicker:          a.subagentsModelPicker(v),
				BuildChild:           turnhost.CollabSubagentChildBuilder(&a.App, &a.chat.transcript, v, ensureView),
				EngineMeta:           a.collabEngineMeta,
				DraftInParent:        a.collabDraftInParent(v),
				BoundTaskID:          a.panels.subagentTabs.BoundTaskID,
				OnSelectedTask:       a.setSelectedSubagentTaskID,
				SettingsCatalog:      a.subagentSettingsCatalog,
				ChildLiveMeta:        a.subagentChildLiveMeta,
				OnChildOverlayChange: func(open bool) { mgr.SetSurfaceOverlayOpen(v.SurfaceID, open) },
			})
		}
	}
	return errors.Join(
		reg(collabreview.PluginID, pluginapi.UISlotToolCard, reviewBriefCardSlotID, func(v pluginsurface.View) {
			viewsreview.BuildBrief(v, viewsreview.Deps{Preview: a.collabPreviewFile(v)})
		}),
		reg(collabsessions.PluginID, pluginapi.UISlotToolCard, collabsessions.SendMessageCardSlotID, func(v pluginsurface.View) {
			viewssessions.BuildReceipt(v, viewssessions.Deps{OpenSession: a.collabOpenSession})
		}),
		reg(collabspawnsession.PluginID, pluginapi.UISlotRequestCard, collabspawnsession.OfferRequestSlotID, spawnView(viewsspawn.BuildOffer)),
		reg(collabspawnsession.PluginID, pluginapi.UISlotToolCard, collabspawnsession.SpawnToolCardSlotID, spawnView(viewsspawn.BuildToolCard)),
		reg(collabspawnsession.PluginID, pluginapi.UISlotComposerAbove, collabspawnsession.ComposerAboveSlotID, spawnView(viewsspawn.BuildComposer)),
		reg(collabsidechat.PluginID, pluginapi.UISlotPanel, collabsidechat.PanelSlotID, sideView(viewssidechat.BuildPanel)),
		reg(collabsidechat.PluginID, pluginapi.UISlotToolCard, collabsidechat.DispatchCardSlotID, sideView(viewssidechat.BuildDispatch)),
		reg(collabsidechat.PluginID, pluginapi.UISlotNativeSettings, collabsidechat.SettingsSlotID, sideView(viewssidechat.BuildSettings)),
		reg(collabsubagents.PluginID, pluginapi.UISlotPanel, collabsubagents.PanelSlotID, subView(viewssubagents.BuildPanel)),
		reg(collabsubagents.PluginID, pluginapi.UISlotToolCard, collabsubagents.ToolCardSlotID, subView(viewssubagents.BuildTask)),
		reg(collabsubagents.PluginID, pluginapi.UISlotAgentDelivery, collabsubagents.DeliverySlotID, subView(viewssubagents.BuildDelivery)),
		reg(collabsubagents.PluginID, pluginapi.UISlotNativeSettings, collabsubagents.SettingsSlotID, subView(viewssubagents.BuildSettings)),
	)
}

type collabPickerReq struct {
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

func (a *app) newCollabPickerRenderer(v pluginsurface.View) func(collabPickerReq) {
	states := map[string]*modelpicker.State{}
	ui.OnCleanup(func() {
		for k, st := range states {
			st.Close()
			delete(states, k)
		}
	})
	readOpts := func() []modelpicker.Option {
		_ = a.Signals.Signal(kit.DomainSettings).Get()
		return collabModelPickerOptions(a.Models)
	}
	return func(req collabPickerReq) {
		scopeKey := fmt.Sprintf("%s|%s|%s|%s", v.WindowID, v.PaneID, v.SurfaceID, req.key)
		st := states[scopeKey]
		if st == nil {
			st = &modelpicker.State{}
			states[scopeKey] = st
		}
		sel, followLbl := strings.TrimSpace(req.selected), req.followDefaultLabel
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
			Key: scopeKey + "-trigger", SelectedID: readSel, Options: readOpts,
			FollowDefaultLabel: followLbl, Width: cmp.Or(req.width, float32(168)), Disabled: req.disabled,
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
			Key: scopeKey + "-popover", SelectedID: readSel, Options: readOpts,
			FollowDefaultLabel: followLbl, FollowDefaultHint: req.followDefaultHint,
			Placement: place, Align: overlay.AlignEnd, OnClose: func() { notifyOpen(false) },
			OnSelect: func(modelID string) {
				if req.onSelect != nil {
					req.onSelect(strings.TrimSpace(modelID))
				}
				notifyOpen(false)
			},
		})
	}
}
func (a *app) spawnModelPicker(v pluginsurface.View) func(viewsspawn.ModelPickerOptions) {
	render := a.newCollabPickerRenderer(v)
	return func(o viewsspawn.ModelPickerOptions) {
		render(collabPickerReq{
			key: o.Key, selected: o.Selected, compact: o.Compact, width: o.Width, preferTop: o.PreferTop,
			followDefaultLabel: o.FollowDefaultLabel, followDefaultHint: o.FollowDefaultHint,
			disabled: o.Disabled, onBeforeOpen: o.OnBeforeOpen, onSelect: o.OnSelect,
		})
	}
}
func (a *app) sideChatModelPicker(v pluginsurface.View) func(viewssidechat.ModelPickerOptions) {
	render := a.newCollabPickerRenderer(v)
	return func(o viewssidechat.ModelPickerOptions) {
		render(collabPickerReq{
			key: o.Key, selected: o.Selected, compact: o.Compact, width: o.Width, preferTop: o.PreferTop,
			followDefaultLabel: o.FollowDefaultLabel, followDefaultHint: o.FollowDefaultHint,
			disabled: o.Disabled, onBeforeOpen: o.OnBeforeOpen, openNow: o.OpenNow, onSelect: o.OnSelect,
		})
	}
}
func (a *app) subagentsModelPicker(v pluginsurface.View) func(viewssubagents.ModelPickerOptions) {
	render := a.newCollabPickerRenderer(v)
	return func(o viewssubagents.ModelPickerOptions) {
		render(collabPickerReq{
			key: o.Key, selected: o.Selected, compact: o.Compact, width: o.Width, preferTop: o.PreferTop,
			followDefaultLabel: o.FollowDefaultLabel, followDefaultHint: o.FollowDefaultHint,
			disabled: o.Disabled, onBeforeOpen: o.OnBeforeOpen, onOpenChange: o.OnOpenChange, onSelect: o.OnSelect,
		})
	}
}

// resolveSpawnThinking 为 spawnsession 原生视图解析指定模型或顶层默认继承模型的思考能力与可用档位。
func (a *app) resolveSpawnThinking(sessionID, modelID string) viewsspawn.ModelThinkingInfo {
	m, ok := a.resolveTopLevelSpawnModel(sessionID, modelID)
	defEff := string(a.Prefs.ResolvedThinkingEffort())
	if cwd := strings.TrimSpace(a.SessionCWD(sessionID)); cwd != "" && a.ProjectModelOverrideFor != nil {
		defEff = cmp.Or(strings.TrimSpace(a.ProjectModelOverrideFor(cwd).Thinking), defEff)
	}
	if !ok {
		return viewsspawn.ModelThinkingInfo{SupportsThinking: true, DefaultEffort: defEff}
	}
	info := viewsspawn.ModelThinkingInfo{
		SupportsThinking: m.SupportsThinking, DefaultEffort: defEff,
		DefaultModelName: cmp.Or(strings.TrimSpace(m.Name), strings.TrimSpace(m.ModelID), strings.TrimSpace(m.Id)),
	}
	if m.SupportsThinking {
		lang := ""
		if c := ui.Current(); c != nil {
			lang = ui.Untrack(c.Locale)
		}
		msg := locales.In(lang)
		for _, opt := range kit.ThinkingOptionsForModel(true, m.ThinkingOptions) {
			isDef := slices.ContainsFunc(m.ThinkingOptions, func(x llm.ThinkingOption) bool { return x.ID == opt.Value && x.IsDefault })
			info.Options = append(info.Options, viewsspawn.ThinkingOption{
				ID: string(opt.Value), Label: opt.Label(msg), Detail: opt.Detail(msg), IsDefault: isDef,
			})
		}
	}
	return info
}

// bindCollabSubsessionCapextDeps 将 TaskLedger、SpawnedReports、子会话原子网关与父队列事务接入 capext.Deps。
func (a *app) bindCollabSubsessionCapextDeps(deps *capext.Deps, store *session.Store, roleStore *collabRolePolicyStore) {
	if a == nil || deps == nil {
		return
	}
	cfg := capext.CollabSubsessionConfig{
		Store: store, WorktreeCoord: a.worktreeCoord, SessionOps: deps.SessionOps,
		ApplyRolePolicy: roleStore.ApplyErr, ClearRolePolicy: roleStore.ClearErr,
		StartTurn: a.startCollabSubsessionTurn, StopSession: a.stopCollabSessionSync,
		OnOfferPending: a.onSpawnOfferPending, OnOfferResolved: a.onSpawnOfferResolved,
	}
	if a.RT != nil && a.RT.Collab != nil {
		c := a.RT.Collab
		cfg.TaskLedger, cfg.SpawnedReports = c.Tasks(), c.SpawnedReports()
		cfg.CollabHub, cfg.CauseTracker, cfg.LetterLedger = c.Hub(), c.Causes(), c.Ledger()
		deps.TaskLedger, deps.SpawnedReports = cfg.TaskLedger, cfg.SpawnedReports
	}
	dispatchSessions := func(fn func()) {
		if a.RT != nil {
			a.RT.Dispatch(func() {
				fn()
				a.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainPanel, kit.DomainOverlays)
			})
		}
	}
	if listToolsFn := deps.ListTools; listToolsFn != nil {
		cfg.ListTools = func(ctx context.Context, sessionID string) ([]pluginapi.SubsessionToolInfo, error) {
			metas, err := listToolsFn(ctx, sessionID)
			if err != nil {
				return nil, err
			}
			return capext.ToolMetasToSubsessionTools(metas), nil
		}
	}
	if a.turns != nil && a.turns.RunWorktreeInit != nil {
		cfg.RunWorktreeInit = func(ctx context.Context, sessionID, projectID, projectRoot, worktreePath string) error {
			_, err := a.turns.RunWorktreeInit(ctx, corescripts.WorktreeInitRequest{
				SessionID: sessionID, ProjectID: projectID, ProjectRoot: projectRoot, WorktreePath: worktreePath,
			})
			return err
		}
	}
	cfg.OnSessionCreated = func(_ context.Context, sum session.Summary) {
		dispatchSessions(func() {
			if idx := slices.IndexFunc(a.Sessions, func(s session.Summary) bool { return s.ID == sum.ID }); idx >= 0 {
				a.Sessions[idx] = sum
			} else {
				a.Sessions = append([]session.Summary{sum}, a.Sessions...)
			}
			a.ensureCollabSessionViewOnUI(sum.ID)
		})
	}
	cfg.OnSessionDeleted = func(_ context.Context, sessionID string) {
		if sid := strings.TrimSpace(sessionID); sid != "" {
			dispatchSessions(func() {
				a.Sessions = slices.DeleteFunc(a.Sessions, func(s session.Summary) bool { return s.ID == sid })
				delete(a.Views, sid)
			})
		}
	}
	deps.CollabSubsessionOps = capext.NewDefaultCollabSubsessionCoordinator(cfg)
	deps.ParentQueueOps = a.newCollabParentQueueOps(store, deps.SessionOps)
}
func (a *app) newCollabParentQueueOps(store *session.Store, sessOps capext.SessionOps) capext.ParentQueueOps {
	var ledger *delivery.TaskLedger
	if a != nil && a.RT != nil && a.RT.Collab != nil {
		ledger = a.RT.Collab.Tasks()
	}
	notifyQueue := func() {
		if a.turns != nil {
			a.turns.NotifyQueueChanged()
		}
	}
	return capext.NewDefaultParentQueueOps(capext.ParentQueueConfig{
		Store: store, TaskLedger: ledger, SessionOps: sessOps, StopSession: a.stopCollabSessionSync,
		SendQueueItemNow: a.sendCollabQueueItemNow, TransferQueueItem: a.transferCollabQueueItem,
		SyncQueueAppend: func(ctx context.Context, parentID string, item session.QueueItem) error {
			return a.callUISync(ctx, func() {
				if v := a.Views[parentID]; v != nil && !slices.ContainsFunc(v.Queue, func(cur session.QueueItem) bool { return cur.ID == item.ID }) {
					if item.Steered {
						v.Queue = delivery.InsertSteeredInSlice(v.Queue, item)
					} else {
						v.Queue = append(v.Queue, item)
					}
					v.QueueOpGen++
					notifyQueue()
				}
			})
		},
		SyncQueueRemove: func(ctx context.Context, parentID string, removedIDs []string) error {
			if len(removedIDs) == 0 {
				return nil
			}
			return a.callUISync(ctx, func() {
				if v := a.Views[parentID]; v != nil {
					before := len(v.Queue)
					v.Queue = slices.DeleteFunc(v.Queue, func(cur session.QueueItem) bool { return slices.Contains(removedIDs, cur.ID) })
					if len(v.Queue) != before {
						v.QueueOpGen++
						notifyQueue()
					}
				}
			})
		},
		IsParentIdle: func(ctx context.Context, parentID string) bool {
			var idle bool
			return a.callUISync(ctx, func() {
				v := a.Views[parentID]
				idle = v == nil || (v.Cancel == nil && !v.Loading && !v.Truncating && !v.Compacting)
			}) == nil && idle
		},
		PumpIdleQueueHead: func(ctx context.Context, parentID string) (string, bool) {
			itemID, pumped := "", false
			if a != nil && a.turns != nil {
				_ = a.callUISync(ctx, func() {
					if v := a.Views[parentID]; v != nil {
						itemID, pumped = a.turns.PumpIdleQueueHead(v)
					}
				})
			}
			return itemID, pumped
		},
		SendSession: func(ctx context.Context, parentID, text string) (string, error) {
			return a.sendCollabParentSync(ctx, parentID, text, commands.DeliveryFollowUp)
		},
		SteerSession: func(ctx context.Context, parentID, text string) error {
			_, err := a.sendCollabParentSync(ctx, parentID, text, commands.DeliverySteer)
			return err
		},
	})
}
func (a *app) startCollabSubsessionTurn(ctx context.Context, req capext.SubsessionTurnRequest) (string, error) {
	sid := strings.TrimSpace(req.SessionID)
	if a == nil || a.RT == nil || sid == "" {
		return "", errors.New("collab subsession start requires active host and sessionId")
	}
	parentID, parentHarness, isTopLevelSpawn := strings.TrimSpace(req.ParentSessionID), "", false
	if store := a.RT.Data.Store; store != nil {
		if childSum, err := store.Get(ctx, sid); err == nil {
			isTopLevelSpawn = !childSum.IsChild() && !childSum.IsSubsession() && childSum.SessionKind() == session.SessionKindTop
			parentID = cmp.Or(parentID, strings.TrimSpace(childSum.ParentID()))
		}
		if parentID != "" && !isTopLevelSpawn {
			if parentSum, err := store.Get(ctx, parentID); err == nil {
				parentHarness = strings.TrimSpace(parentSum.HarnessID)
			}
		}
	}
	turnID, runErr := "", error(nil)
	if err := a.callUISync(ctx, func() {
		if mdl, err := a.resolveCollabTurnModelOnUI(req.Model, sid, parentID, parentHarness, isTopLevelSpawn); err != nil {
			runErr = err
		} else {
			a.startTurn(a.ensureCollabSessionViewOnUI(sid), req.Prompt, nil, req.IsContinue && strings.TrimSpace(req.Prompt) == "", mdl)
			turnID = fmt.Sprintf("turn-%s-%d", sid, time.Now().UnixNano())
		}
	}); err != nil || runErr != nil {
		return "", cmp.Or(err, runErr)
	}
	return turnID, nil
}

// resolveCollabTurnModelOnUI 在 UI 主线程严格解析协作会话模型：显式绑定或父外部引擎缺失时拒绝静默回退；
// 未显式选模型的顶层 spawn 会话不继承普通父会话覆盖，按自身/项目/全局默认链解析。
func (a *app) resolveCollabTurnModelOnUI(pinnedID, sessionID, parentID, parentHarness string, isTopLevelSpawn bool) (state.ComposerModel, error) {
	if id := strings.TrimSpace(pinnedID); id != "" {
		if m, ok := a.findModelByIDOrModelID(id); ok {
			return m, nil
		}
		return state.ComposerModel{}, fmt.Errorf("collab: bound model/engine %q is unavailable; refusing silent fallback", id)
	}
	if sum, ok := a.FindSession(sessionID); ok && !sum.IsChild() && !sum.IsSubsession() && sum.SessionKind() == session.SessionKindTop {
		isTopLevelSpawn = true
	}
	if isTopLevelSpawn {
		if m, ok := a.resolveTopLevelSpawnModel(sessionID, ""); ok {
			return m, nil
		}
		return state.ComposerModel{}, errors.New("collab: no model configured to run subsession")
	}
	wantHarness, parentModel := strings.TrimSpace(parentHarness), ""
	if parent, ok := a.FindSession(parentID); parentID != "" && ok {
		wantHarness, parentModel = cmp.Or(wantHarness, strings.TrimSpace(parent.HarnessID)), strings.TrimSpace(parent.Model)
	}
	if wantHarness != "" {
		idx := slices.IndexFunc(a.Models, func(m state.ComposerModel) bool {
			return parentModel != "" && collabModelHarnessID(m) == wantHarness && (m.Id == parentModel || m.ModelID == parentModel)
		})
		if idx < 0 {
			idx = slices.IndexFunc(a.Models, func(m state.ComposerModel) bool { return collabModelHarnessID(m) == wantHarness })
		}
		if idx >= 0 {
			return a.Models[idx], nil
		}
		return state.ComposerModel{}, fmt.Errorf("collab: parent external engine %q is unavailable; refusing silent fallback", wantHarness)
	}
	for _, cand := range []string{sessionID, parentID} {
		if m, ok := a.ModelForSession(cand); cand != "" && ok {
			return m, nil
		}
	}
	if m, ok := a.ActiveModel(); ok {
		return m, nil
	}
	return state.ComposerModel{}, errors.New("collab: no model configured to run subsession")
}

// attachCollabSubsessionsRuntime 挂载角色策略过滤、父截断/删除级联清理与活跃子智能体 0→1 自动展板监听，返回幂等反注册闭包。
func (a *app) attachCollabSubsessionsRuntime(_ *pluginruntime.Runtime, store *session.Store, roleStore *collabRolePolicyStore) func() {
	if a == nil || a.RT == nil {
		return func() {}
	}
	rt := a.RT
	if store == nil && rt.Data != nil {
		store = rt.Data.Store
	}
	var prevFilter agent.SessionToolFilter
	if rt.Agent != nil {
		prevFilter = rt.Agent.SessionToolFilter()
		rt.Agent.SetSessionToolFilter(roleStore.WrapToolFilter(prevFilter, store))
		if reg := rt.Agent.Registry(); reg != nil {
			reg.RegisterHook(roleStore.AgentHook())
		}
	}
	parentQ := a.newCollabParentQueueOps(store, &capextHost{app: a, rt: rt, store: store, dataDir: a.DataDir})
	runCascade := func(op, sid string, fn func(context.Context) error, domains ...kit.UIDomain) {
		// 因为 store 回调可能在主线程或后台触发，所以将含 CallUI 的级联停跑与清队交由受管后台任务执行，避免主线程自锁。
		a.spawnWorktreeOp(10*time.Second, func(ctx context.Context, r *state.Runtime) {
			logCollabErr(op, sid, fn(ctx))
			r.Dispatch(func() { a.Signals.Notify(domains...) })
		})
	}
	unsubTrunc, unsubDel := func() {}, func() {}
	if store != nil {
		unsubTrunc = store.OnTruncated(func(sessionID string, removedToolCallIDs []string) {
			if sid := strings.TrimSpace(sessionID); sid != "" {
				copiedIDs := slices.Clone(removedToolCallIDs)
				runCascade("collab truncate cascade", sid, func(ctx context.Context) error {
					sum, sErr := store.Get(ctx, sid)
					isSide := sErr == nil && sum.IsChild() && strings.EqualFold(strings.TrimSpace(sum.Owner), collabsidechat.PluginID)
					var err error
					parentID, childID := sid, ""
					if isSide {
						parentID, childID = strings.TrimSpace(sum.ParentSessionID), sid
						_, err = parentQ.CascadeSideChatTruncated(ctx, parentID, childID, copiedIDs)
					} else {
						_, err = parentQ.CascadeParentTruncated(ctx, sid)
					}
					a.invokeRunningPluginUIRPC(ctx, collabsidechat.PluginID, collabsidechat.PanelSlotID, parentID, collabsidechat.RPCSessionTruncated, map[string]any{
						"sessionId": sid, "parentSessionId": parentID, "childSessionId": childID,
						"isSideChat": isSide, "removedToolCallIds": copiedIDs,
					})
					return err
				}, kit.DomainChat, kit.DomainComposer, kit.DomainPanel)
			}
		})
		unsubDel = store.OnDeleted(func(sessionID string) {
			if sid := strings.TrimSpace(sessionID); sid != "" {
				roleStore.Clear(sid)
				if rt.Collab != nil && rt.Collab.SpawnedReports() != nil {
					rt.Collab.SpawnedReports().ForgetSession(sid)
				}
				runCascade("collab delete cascade", sid, func(ctx context.Context) error {
					_, err := parentQ.CascadeParentDeleted(ctx, sid)
					return err
				}, kit.DomainChat, kit.DomainComposer, kit.DomainPanel, kit.DomainSidebar)
			}
		})
	}
	unsubTasks := turnhost.AttachSubagentAutoRevealListener(
		&a.App, rt, a.panelCtrl, a.panels.subagentTabs,
		func() bool { return a.isPluginEnabled(collabsubagents.PluginID) },
		a.openSubagentTask,
	)
	var cleaned atomic.Bool
	return func() {
		if cleaned.CompareAndSwap(false, true) {
			unsubTasks()
			unsubTrunc()
			unsubDel()
			roleStore.policies.Clear()
			if rt.Agent != nil && prevFilter != nil {
				rt.Agent.SetSessionToolFilter(prevFilter)
			}
		}
	}
}
func readSideChatSettingsFromStore(rt *pluginruntime.Runtime) collabsidechat.Settings {
	var cfg collabsidechat.Settings
	if rt != nil {
		if raw, ok, err := rt.ReadPluginStoreKey(collabsidechat.PluginID, "settings"); err == nil && ok && len(raw) > 0 {
			_ = json.Unmarshal(raw, &cfg)
		}
	}
	return cfg
}

// sideChatDefaultModel 返回侧边聊天插件默认模型与启用状态（直读插件 KV，零阻塞主线程）。
func (a *app) sideChatDefaultModel() (string, bool) {
	if rt := a.pluginRT.Load(); a != nil && rt != nil {
		cfg := readSideChatSettingsFromStore(rt)
		if strings.TrimSpace(cfg.DefaultModelID) == "" {
			_, _ = a.Prefs.DecodeLegacyPluginSetting(collabsidechat.PluginID, &cfg)
		}
		return strings.TrimSpace(cfg.DefaultModelID), a.isPluginEnabled(collabsidechat.PluginID)
	}
	return "", false
}

// setSideChatDefaultModel 更新并持久化侧边聊天默认模型至插件 KV，同时异步通知活跃插件实例刷新。
func (a *app) setSideChatDefaultModel(modelID string) error {
	if a == nil {
		return nil
	} else if rt := a.pluginRT.Load(); rt == nil {
		return errors.New("plugin runtime unavailable")
	} else {
		cfg := readSideChatSettingsFromStore(rt)
		cfg.DefaultModelID = strings.TrimSpace(modelID)
		raw, err := json.Marshal(cfg)
		if err == nil {
			err = rt.WritePluginStoreKey(collabsidechat.PluginID, "settings", raw)
		}
		if err == nil && a.isPluginEnabled(collabsidechat.PluginID) {
			a.invokeCollabUIRPCAsync(collabsidechat.PluginID, collabsidechat.SettingsSlotID, "", "sidechat.set_default_model", map[string]any{"defaultModelId": cfg.DefaultModelID})
		}
		return err
	}
}
func (a *app) handleSubagentPanelToggle(pluginID, slotID string, payload map[string]any) bool {
	if pluginID != collabsubagents.PluginID || slotID != collabsubagents.PanelSlotID || !parseHostBool(payload, "togglePanel") {
		return false
	}
	if sid, _ := payload["sessionId"].(string); sid == a.ActiveSessionID() && a.isPluginEnabled(pluginID) {
		a.toggleSubagentPanel()
	}
	return true
}
func pluginCatalogEntry(pluginRT *pluginruntime.Runtime, pluginID string) (pluginruntime.PluginEntry, bool) {
	if pluginRT != nil && pluginID != "" {
		snap := pluginRT.CatalogSnapshot()
		if idx := slices.IndexFunc(snap, func(e pluginruntime.PluginEntry) bool { return e.ID == pluginID }); idx >= 0 {
			return snap[idx], true
		}
	}
	return pluginruntime.PluginEntry{}, false
}
