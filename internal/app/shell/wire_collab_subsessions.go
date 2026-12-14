// wire_collab_subsessions.go 集中装配轨道一三套纯契约协作插件（plume.spawn-session / plume.side-chat /
// plume.subagents）的种子迁移、11 个协作原生视图静态注册（V04–V14）、无锁角色策略、capext 网关与面板门面（零互斥锁）。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	viewsreview "plume/internal/app/state/extensions/views/collab/review"
	viewssessions "plume/internal/app/state/extensions/views/collab/sessions"
	viewssidechat "plume/internal/app/state/extensions/views/collab/sidechat"
	viewsspawn "plume/internal/app/state/extensions/views/collab/spawnsession"
	viewssubagents "plume/internal/app/state/extensions/views/collab/subagents"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/commands"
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
		if ok, err := a.Prefs.DecodeLegacyPluginSetting(collabspawnsession.PluginID, &sSpawn); err == nil && ok &&
			(sSpawn.Offers != nil || len(sSpawn.Dismissed) > 0) {
			spawnSeed = &sSpawn
		}
		var sSide collabsidechat.Settings
		if ok, err := a.Prefs.DecodeLegacyPluginSetting(collabsidechat.PluginID, &sSide); err == nil && ok &&
			(strings.TrimSpace(sSide.DefaultModelID) != "" || sSide.ConfirmCloseTab != nil) {
			sideSeed = &sSide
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

// registerCollabNativeViews 在 pluginui.Manager 上静态注册全部 11 个协作插件原生视图入口（V04–V14）。
func (a *app) registerCollabNativeViews(mgr *pluginui.Manager) error {
	if a == nil || mgr == nil {
		return pluginui.ErrManagerClosed
	}
	reg := func(pid string, slot pluginapi.UISlotKind, slotID string, fn pluginui.NativeViewRenderer) error {
		return mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: pid, Slot: slot, SlotID: slotID}, fn)
	}
	spawnView := func(build func(pluginsurface.View, viewsspawn.Deps)) pluginui.NativeViewRenderer {
		return func(v pluginsurface.View) {
			build(v, viewsspawn.Deps{ModelPicker: a.collabModelPicker(v)})
		}
	}
	sideView := func(build func(pluginsurface.View, viewssidechat.Deps)) pluginui.NativeViewRenderer {
		return func(v pluginsurface.View) {
			build(v, viewssidechat.Deps{
				ModelPicker: a.collabModelPicker(v),
				BuildChild:  a.collabSideChatChildBuilder(v),
			})
		}
	}
	subView := func(build func(pluginsurface.View, viewssubagents.Deps)) pluginui.NativeViewRenderer {
		return func(v pluginsurface.View) {
			build(v, viewssubagents.Deps{
				ModelPicker:   a.collabModelPicker(v),
				BuildChild:    a.collabSubagentChildBuilder(v),
				EngineMeta:    a.collabEngineMeta,
				DraftInParent: a.collabDraftInParent(v),
			})
		}
	}
	return errors.Join(
		// V04 / V05: review & sessions
		reg(collabreview.PluginID, pluginapi.UISlotToolCard, reviewBriefCardSlotID, func(v pluginsurface.View) {
			viewsreview.BuildBrief(v, viewsreview.Deps{Preview: a.collabPreviewFile(v)})
		}),
		reg(collabsessions.PluginID, pluginapi.UISlotToolCard, collabsessions.SendMessageCardSlotID, func(v pluginsurface.View) {
			viewssessions.BuildReceipt(v, viewssessions.Deps{OpenSession: a.collabOpenSession})
		}),
		// V06–V08: spawn-session
		reg(collabspawnsession.PluginID, pluginapi.UISlotRequestCard, collabspawnsession.OfferRequestSlotID, spawnView(viewsspawn.BuildOffer)),
		reg(collabspawnsession.PluginID, pluginapi.UISlotToolCard, collabspawnsession.SpawnToolCardSlotID, spawnView(viewsspawn.BuildToolCard)),
		reg(collabspawnsession.PluginID, pluginapi.UISlotComposerAbove, collabspawnsession.ComposerAboveSlotID, spawnView(viewsspawn.BuildComposer)),
		// V09–V11: side-chat
		reg(collabsidechat.PluginID, pluginapi.UISlotPanel, collabsidechat.PanelSlotID, sideView(viewssidechat.BuildPanel)),
		reg(collabsidechat.PluginID, pluginapi.UISlotToolCard, collabsidechat.DispatchCardSlotID, sideView(viewssidechat.BuildDispatch)),
		reg(collabsidechat.PluginID, pluginapi.UISlotNativeSettings, collabsidechat.SettingsSlotID, sideView(viewssidechat.BuildSettings)),
		// V12–V14: subagents
		reg(collabsubagents.PluginID, pluginapi.UISlotPanel, collabsubagents.PanelSlotID, subView(viewssubagents.BuildPanel)),
		reg(collabsubagents.PluginID, pluginapi.UISlotToolCard, collabsubagents.ToolCardSlotID, subView(viewssubagents.BuildTask)),
		reg(collabsubagents.PluginID, pluginapi.UISlotNativeSettings, collabsubagents.SettingsSlotID, subView(viewssubagents.BuildSettings)),
	)
}

// collabModelPicker 按 (windowID, paneID, surfaceID, key) 严格隔离 modelpicker.State（纯 string 键、零锁、卸载即清）。
func (a *app) collabModelPicker(v pluginsurface.View) func(key, selected string, choose func(string)) {
	states := map[string]*modelpicker.State{}
	ui.OnCleanup(func() {
		for k, st := range states {
			st.Close()
			delete(states, k)
		}
	})
	return func(key, selected string, choose func(string)) {
		scopeKey := fmt.Sprintf("%s|%s|%s|%s", v.WindowID, v.PaneID, v.SurfaceID, key)
		st := states[scopeKey]
		if st == nil {
			st = &modelpicker.State{}
			states[scopeKey] = st
		}
		sel := strings.TrimSpace(selected)
		readSel := func() string { return sel }
		readOpts := func() []modelpicker.Option {
			_ = a.Signals.Signal(kit.DomainSettings).Get()
			return collabModelPickerOptions(a.Models)
		}
		modelpicker.BuildTrigger(st, modelpicker.TriggerSpec{
			Key:                scopeKey + "-trigger",
			SelectedID:         readSel,
			Options:            readOpts,
			FollowDefaultLabel: locales.SettingsSideChatModelFollow,
			Width:              168,
		})
		modelpicker.BuildPopover(st, modelpicker.Spec{
			Key:                scopeKey + "-popover",
			SelectedID:         readSel,
			Options:            readOpts,
			FollowDefaultLabel: locales.SettingsSideChatModelFollow,
			OnSelect: func(modelID string) {
				if choose != nil {
					choose(strings.TrimSpace(modelID))
				}
			},
		})
	}
}

func (a *app) callUISync(ctx context.Context, fn func()) error {
	if a == nil || a.RT == nil {
		return errors.New("host runtime unavailable")
	}
	if !a.RT.CallUI(ctx, fn) {
		return uiDispatchErr(ctx)
	}
	return nil
}

func (a *app) stopCollabSessionSync(ctx context.Context, sessionID string) error {
	if a == nil || a.turns == nil {
		return nil
	}
	return a.callUISync(ctx, func() { a.turns.StopSession(sessionID) })
}

func (a *app) sendCollabParentSync(ctx context.Context, parentID, text string, deliver commands.Delivery) (string, error) {
	var turnID string
	var sendErr error
	if err := a.callUISync(ctx, func() { turnID, sendErr = a.sendToSessionOnUI(parentID, text, deliver) }); err != nil {
		return "", err
	}
	return turnID, sendErr
}

// bindCollabSubsessionCapextDeps 将 TaskLedger、SpawnedReports、子会话原子网关与父队列事务接入 capext.Deps。
func (a *app) bindCollabSubsessionCapextDeps(deps *capext.Deps, store *session.Store, roleStore *collabRolePolicyStore) {
	if a == nil || deps == nil {
		return
	}
	var ledger *delivery.TaskLedger
	var reports *delivery.SpawnedReportTracker
	if a.RT != nil && a.RT.Collab != nil {
		ledger, reports = a.RT.Collab.Tasks(), a.RT.Collab.SpawnedReports()
		deps.TaskLedger, deps.SpawnedReports = ledger, reports
	}
	dispatchSessions := func(fn func()) {
		if a.RT == nil {
			return
		}
		a.RT.Dispatch(func() {
			fn()
			a.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainPanel, kit.DomainOverlays)
		})
	}
	listToolsFn := deps.ListTools
	deps.CollabSubsessionOps = capext.NewDefaultCollabSubsessionCoordinator(capext.CollabSubsessionConfig{
		Store: store, TaskLedger: ledger, SpawnedReports: reports, WorktreeCoord: a.worktreeCoord, SessionOps: deps.SessionOps,
		ListTools: func(ctx context.Context, sessionID string) ([]pluginapi.SubsessionToolInfo, error) {
			if listToolsFn == nil {
				return nil, nil
			}
			metas, err := listToolsFn(ctx, sessionID)
			if err != nil {
				return nil, err
			}
			return capext.ToolMetasToSubsessionTools(metas), nil
		},
		RunWorktreeInit: func(ctx context.Context, sessionID, projectID, projectRoot, worktreePath string) error {
			if a.turns == nil || a.turns.RunWorktreeInit == nil {
				return nil
			}
			_, err := a.turns.RunWorktreeInit(ctx, corescripts.WorktreeInitRequest{
				SessionID: sessionID, ProjectID: projectID, ProjectRoot: projectRoot, WorktreePath: worktreePath,
			})
			return err
		},
		ApplyRolePolicy: func(_ context.Context, policy capext.RoleToolPolicy) error {
			roleStore.Apply(policy)
			return nil
		},
		ClearRolePolicy: func(_ context.Context, sessionID string) error {
			roleStore.Clear(sessionID)
			return nil
		},
		StartTurn:   a.startCollabSubsessionTurn,
		StopSession: a.stopCollabSessionSync,
		OnSessionCreated: func(_ context.Context, sum session.Summary) {
			dispatchSessions(func() {
				if idx := slices.IndexFunc(a.Sessions, func(s session.Summary) bool { return s.ID == sum.ID }); idx >= 0 {
					a.Sessions[idx] = sum
				} else {
					a.Sessions = append([]session.Summary{sum}, a.Sessions...)
				}
				a.ensureCollabSessionViewOnUI(sum.ID)
			})
		},
		OnSessionDeleted: func(_ context.Context, sessionID string) {
			if sid := strings.TrimSpace(sessionID); sid != "" {
				dispatchSessions(func() {
					a.Sessions = slices.DeleteFunc(a.Sessions, func(s session.Summary) bool { return s.ID == sid })
					delete(a.Views, sid)
				})
			}
		},
	})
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
		SyncQueueAppend: func(ctx context.Context, parentID string, item session.QueueItem) error {
			return a.callUISync(ctx, func() {
				v := a.Views[parentID]
				if v == nil || slices.ContainsFunc(v.Queue, func(cur session.QueueItem) bool { return cur.ID == item.ID }) {
					return
				}
				if item.Steered {
					v.Queue = delivery.InsertSteeredInSlice(v.Queue, item)
				} else {
					v.Queue = append(v.Queue, item)
				}
				v.QueueOpGen++
				notifyQueue()
			})
		},
		SyncQueueRemove: func(ctx context.Context, parentID string, removedIDs []string) error {
			if len(removedIDs) == 0 {
				return nil
			}
			return a.callUISync(ctx, func() {
				v := a.Views[parentID]
				if v == nil {
					return
				}
				before := len(v.Queue)
				v.Queue = slices.DeleteFunc(v.Queue, func(cur session.QueueItem) bool { return slices.Contains(removedIDs, cur.ID) })
				if len(v.Queue) != before {
					v.QueueOpGen++
					notifyQueue()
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
			if a == nil || a.turns == nil {
				return "", false
			}
			var itemID string
			var pumped bool
			_ = a.callUISync(ctx, func() {
				if v := a.Views[parentID]; v != nil {
					itemID, pumped = a.turns.PumpIdleQueueHead(v)
				}
			})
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

func (a *app) ensureCollabSessionViewOnUI(sid string) *state.SessionView {
	if a.Views == nil {
		a.Views = map[string]*state.SessionView{}
	}
	v := a.Views[sid]
	if v == nil {
		v = &state.SessionView{Id: sid, GroupExpanded: map[string]bool{}, QnavHovered: -1}
		a.Views[sid] = v
	}
	return v
}

func (a *app) startCollabSubsessionTurn(ctx context.Context, req capext.SubsessionTurnRequest) (string, error) {
	sid := strings.TrimSpace(req.SessionID)
	if a == nil || a.RT == nil || sid == "" {
		return "", errors.New("collab subsession start requires active host and sessionId")
	}
	parentID := strings.TrimSpace(req.ParentSessionID)
	parentHarness := ""
	if store := a.RT.Data.Store; store != nil {
		if parentID == "" {
			if childSum, err := store.Get(ctx, sid); err == nil {
				parentID = strings.TrimSpace(childSum.ParentID())
			}
		}
		if parentID != "" {
			if parentSum, err := store.Get(ctx, parentID); err == nil {
				parentHarness = strings.TrimSpace(parentSum.HarnessID)
			}
		}
	}
	var turnID string
	var runErr error
	if err := a.callUISync(ctx, func() {
		mdl, err := a.resolveCollabTurnModelOnUI(req.Model, sid, parentID, parentHarness)
		if err != nil {
			runErr = err
			return
		}
		a.startTurn(a.ensureCollabSessionViewOnUI(sid), req.Prompt, nil, req.IsContinue && strings.TrimSpace(req.Prompt) == "", mdl)
		turnID = fmt.Sprintf("turn-%s-%d", sid, time.Now().UnixNano())
	}); err != nil {
		return "", err
	}
	return turnID, runErr
}

func collabModelHarnessID(m state.ComposerModel) string {
	if !m.EngineMeta().IsExternalEngine() {
		return ""
	}
	return cmp.Or(strings.TrimSpace(m.AgentID), strings.TrimSpace(m.PluginID), strings.TrimSpace(m.ProviderID))
}

// resolveCollabTurnModelOnUI 在 UI 主线程严格解析子会话模型：显式绑定或父外部引擎缺失时拒绝静默回退到其他模型。
func (a *app) resolveCollabTurnModelOnUI(pinnedID, sessionID, parentID, parentHarness string) (state.ComposerModel, error) {
	if id := strings.TrimSpace(pinnedID); id != "" {
		if idx := a.ModelIndexByID(id); idx >= 0 {
			return a.Models[idx], nil
		}
		if idx := slices.IndexFunc(a.Models, func(m state.ComposerModel) bool { return m.ModelID == id }); idx >= 0 {
			return a.Models[idx], nil
		}
		return state.ComposerModel{}, fmt.Errorf("collab: bound model/engine %q is unavailable; refusing silent fallback", id)
	}
	wantHarness := strings.TrimSpace(parentHarness)
	parentModel := ""
	if parent, ok := a.FindSession(parentID); parentID != "" && ok {
		wantHarness = cmp.Or(wantHarness, strings.TrimSpace(parent.HarnessID))
		parentModel = strings.TrimSpace(parent.Model)
	}
	if wantHarness != "" {
		if idx := slices.IndexFunc(a.Models, func(m state.ComposerModel) bool {
			return parentModel != "" && collabModelHarnessID(m) == wantHarness && (m.Id == parentModel || m.ModelID == parentModel)
		}); idx >= 0 {
			return a.Models[idx], nil
		}
		if idx := slices.IndexFunc(a.Models, func(m state.ComposerModel) bool { return collabModelHarnessID(m) == wantHarness }); idx >= 0 {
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
		rt.Agent.SetSessionToolFilter(roleStore.WrapToolFilter(prevFilter))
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
		unsubTrunc = store.OnTruncated(func(sessionID string, _ []string) {
			if sid := strings.TrimSpace(sessionID); sid != "" {
				runCascade("collab truncate cascade", sid, func(ctx context.Context) error {
					_, err := parentQ.CascadeParentTruncated(ctx, sid)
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
	unsubTasks := a.attachSubagentAutoRevealListener(rt)
	var cleaned atomic.Bool
	return func() {
		if !cleaned.CompareAndSwap(false, true) {
			return
		}
		unsubTasks()
		unsubTrunc()
		unsubDel()
		roleStore.policies.Clear()
		if rt.Agent != nil && prevFilter != nil {
			rt.Agent.SetSessionToolFilter(prevFilter)
		}
	}
}

func (a *app) attachSubagentAutoRevealListener(rt *state.Runtime) func() {
	if a == nil || rt == nil || rt.Collab == nil || rt.Collab.Tasks() == nil {
		return func() {}
	}
	ledger := rt.Collab.Tasks()
	var prevActive sync.Map // parentID(string) -> int
	return ledger.Subscribe(func(parentID string) {
		pid := strings.TrimSpace(parentID)
		if pid == "" {
			return
		}
		active := 0
		for _, rec := range ledger.ListForParent(pid) {
			if isSubagentCapsuleRecord(rec) && rec.State.IsActive() {
				active++
			}
		}
		prevVal, _ := prevActive.Swap(pid, active)
		if prevCount, _ := prevVal.(int); prevCount != 0 || active == 0 {
			return
		}
		rt.Dispatch(func() {
			kind := state.PanelTabKind(prefs.CanonicalPanelKindSubagents)
			if a.ActiveSessionID() == pid && a.isPluginEnabled(collabsubagents.PluginID) && !(a.panelCtrl.IsPanelOpen() && len(a.panelCtrl.MainTabIDsByKind(kind)) > 0) {
				panelframe.LaunchPanelKind(&a.App, &a.panels.frame, kind)
			}
		})
	})
}

func (a *app) handleCollabPanelShortcuts(_ string) bool {
	if a == nil {
		return false
	}
	if a.isPluginEnabled(collabsubagents.PluginID) {
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyU, func() {
			panelframe.TogglePanelKindShortcut(&a.App, &a.panels.frame, state.PanelTabKind(prefs.CanonicalPanelKindSubagents))
		})
	}
	if a.isPluginEnabled(collabsidechat.PluginID) {
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyS, func() {
			kind := state.PanelTabKind(prefs.CanonicalPanelKindSideChat)
			if strings.TrimSpace(a.ActiveSessionID()) != "" || len(a.panelCtrl.MainTabIDsByKind(kind)) > 0 {
				panelframe.TogglePanelKindShortcut(&a.App, &a.panels.frame, kind)
			}
		})
	}
	return false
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
	if a == nil {
		return "", false
	}
	cfg := readSideChatSettingsFromStore(a.pluginRT.Load())
	if strings.TrimSpace(cfg.DefaultModelID) == "" {
		_, _ = a.Prefs.DecodeLegacyPluginSetting(collabsidechat.PluginID, &cfg)
	}
	return strings.TrimSpace(cfg.DefaultModelID), a.isPluginEnabled(collabsidechat.PluginID)
}

// setSideChatDefaultModel 更新并持久化侧边聊天默认模型至插件 KV，同时异步通知活跃插件实例刷新。
func (a *app) setSideChatDefaultModel(modelID string) error {
	if a == nil {
		return nil
	}
	rt := a.pluginRT.Load()
	if rt == nil {
		return errors.New("plugin runtime unavailable")
	}
	trimmed := strings.TrimSpace(modelID)
	cfg := readSideChatSettingsFromStore(rt)
	cfg.DefaultModelID = trimmed
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := rt.WritePluginStoreKey(collabsidechat.PluginID, "settings", raw); err != nil {
		return err
	}
	if a.isPluginEnabled(collabsidechat.PluginID) {
		a.invokeCollabUIRPCAsync(collabsidechat.PluginID, collabsidechat.SettingsSlotID, "", "sidechat.set_default_model", map[string]any{"defaultModelId": trimmed})
	}
	return nil
}
