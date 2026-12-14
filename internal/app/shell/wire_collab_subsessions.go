// wire_collab_subsessions.go 集中装配轨道一三套纯契约协作插件（plume.spawn-session / plume.side-chat /
// plume.subagents）的种子迁移、child_session 原生视图、无锁角色策略、capext 网关与面板门面（零互斥锁）。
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
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	corescripts "plume/internal/core/workspace/project/scripts"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabspawnsession "plume/internal/plugin/builtin/collab/spawnsession"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	turnengine "plume/internal/plugin/engine"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

const collabRolePolicyHookName = "plume.collab.role-policy"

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

// registerCollabChildSessionViews 向 pluginui.Manager 注册通用 child_session 宿主原生视图渲染器。
func (a *app) registerCollabChildSessionViews() {
	if a == nil || a.pluginUIMgr == nil {
		return
	}
	pluginui.RegisterChildSessionNativeViews(a.pluginUIMgr, pluginui.ChildSessionNativeDeps{
		App: &a.App, TranscriptHost: &a.chat.transcript,
		ResolveEngineMeta: func(provider string) (pluginui.ChildSessionEngineMeta, bool) {
			rt := a.pluginRT.Load()
			if rt == nil {
				return pluginui.ChildSessionEngineMeta{}, false
			}
			meta, ok := turnengine.LookupEngineDisplayMeta(rt.AgentRegistry(), provider)
			return pluginui.ChildSessionEngineMeta{DisplayName: meta.DisplayName, Icon: meta.Icon}, ok
		},
	})
}

// collabRolePolicyStore 以纯 string 键 sync.Map 维护子会话角色工具边界与附加系统提示词（零互斥锁、无 UI 指针键）。
type collabRolePolicyStore struct {
	policies sync.Map // sessionID(string) -> capext.RoleToolPolicy
}

func (s *collabRolePolicyStore) Apply(policy capext.RoleToolPolicy) {
	if sid := strings.TrimSpace(policy.SessionID); s != nil && sid != "" {
		policy.SessionID = sid
		s.policies.Store(sid, policy)
	}
}

func (s *collabRolePolicyStore) Clear(sessionID string) {
	if sid := strings.TrimSpace(sessionID); s != nil && sid != "" {
		s.policies.Delete(sid)
	}
}

func (s *collabRolePolicyStore) Lookup(sessionID string) (capext.RoleToolPolicy, bool) {
	if sid := strings.TrimSpace(sessionID); s != nil && sid != "" {
		if raw, ok := s.policies.Load(sid); ok {
			pol, valid := raw.(capext.RoleToolPolicy)
			return pol, valid
		}
	}
	return capext.RoleToolPolicy{}, false
}

func (s *collabRolePolicyStore) WrapToolFilter(base agent.SessionToolFilter) agent.SessionToolFilter {
	return func(sessionID string, t agent.Tool) bool {
		if base != nil && !base(sessionID, t) {
			return false
		}
		pol, ok := s.Lookup(sessionID)
		if t == nil || !ok {
			return true
		}
		name := strings.ToLower(strings.TrimSpace(t.Definition().Name))
		shortName := name[strings.LastIndex(name, "/")+1:]
		if matchesPolicyToolList(pol.ToolDenylist, name, shortName) {
			return false
		}
		if len(pol.ToolAllowlist) > 0 && !matchesPolicyToolList(pol.ToolAllowlist, name, shortName) {
			return false
		}
		return !pol.ReadOnly || t.ReadOnly() || shortName == collabsubagents.ToolYield || shortName == "todo_write"
	}
}

func matchesPolicyToolList(list []string, fullName, shortName string) bool {
	for _, item := range list {
		if n := strings.ToLower(strings.TrimSpace(item)); n != "" && (n == fullName || n == shortName) {
			return true
		}
	}
	return false
}

type rolePolicyPromptHook struct{ store *collabRolePolicyStore }

func (h rolePolicyPromptHook) StaticPromptSections(ctx agent.PromptHookContext) []prompt.Section {
	pol, ok := h.store.Lookup(ctx.SessionID)
	if !ok || strings.TrimSpace(pol.SystemPromptAppend) == "" {
		return nil
	}
	return []prompt.Section{{
		ID: "collab:role-policy:" + cmp.Or(strings.TrimSpace(pol.Role), "subagent"), Category: "role", Text: strings.TrimSpace(pol.SystemPromptAppend),
	}}
}

func (rolePolicyPromptHook) DynamicPromptSections(agent.PromptHookContext) []prompt.Section {
	return nil
}

func (s *collabRolePolicyStore) AgentHook() agent.Hook {
	return agent.Hook{
		Name:       collabRolePolicyHookName,
		Order:      15,
		PromptHook: rolePolicyPromptHook{store: s},
		SessionReadOnly: func(sessionID string) bool {
			pol, ok := s.Lookup(sessionID)
			return ok && pol.ReadOnly
		},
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
			if a.RT != nil {
				a.RT.Dispatch(func() {
					if idx := slices.IndexFunc(a.Sessions, func(s session.Summary) bool { return s.ID == sum.ID }); idx >= 0 {
						a.Sessions[idx] = sum
					} else {
						a.Sessions = append([]session.Summary{sum}, a.Sessions...)
					}
					a.ensureCollabSessionViewOnUI(sum.ID)
					a.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainPanel, kit.DomainOverlays)
				})
			}
		},
		OnSessionDeleted: func(_ context.Context, sessionID string) {
			if sid := strings.TrimSpace(sessionID); a.RT != nil && sid != "" {
				a.RT.Dispatch(func() {
					a.Sessions = slices.DeleteFunc(a.Sessions, func(s session.Summary) bool { return s.ID == sid })
					delete(a.Views, sid)
					a.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainPanel, kit.DomainOverlays)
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
			rmSet := make(map[string]bool, len(removedIDs))
			for _, id := range removedIDs {
				rmSet[id] = true
			}
			return a.callUISync(ctx, func() {
				v := a.Views[parentID]
				if v == nil {
					return
				}
				before := len(v.Queue)
				v.Queue = slices.DeleteFunc(v.Queue, func(cur session.QueueItem) bool { return rmSet[cur.ID] })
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
			var itemID string
			var pumped bool
			if a != nil && a.turns != nil && a.callUISync(ctx, func() {
				if v := a.Views[parentID]; v != nil {
					itemID, pumped = a.turns.PumpIdleQueueHead(v)
				}
			}) == nil {
				return itemID, pumped
			}
			return "", false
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
	parentID, parentHarness := strings.TrimSpace(req.ParentSessionID), ""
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
		view := a.ensureCollabSessionViewOnUI(sid)
		a.startTurn(view, req.Prompt, nil, req.IsContinue && strings.TrimSpace(req.Prompt) == "", mdl)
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
		for _, m := range a.Models {
			if m.ModelID == id {
				return m, nil
			}
		}
		return state.ComposerModel{}, fmt.Errorf("collab: bound model/engine %q is unavailable; refusing silent fallback", id)
	}
	wantHarness, parentModel := strings.TrimSpace(parentHarness), ""
	if parent, ok := a.FindSession(parentID); parentID != "" && ok {
		wantHarness, parentModel = cmp.Or(wantHarness, strings.TrimSpace(parent.HarnessID)), strings.TrimSpace(parent.Model)
	}
	if wantHarness != "" {
		for _, m := range a.Models {
			if parentModel != "" && collabModelHarnessID(m) == wantHarness && (m.Id == parentModel || m.ModelID == parentModel) {
				return m, nil
			}
		}
		for _, m := range a.Models {
			if collabModelHarnessID(m) == wantHarness {
				return m, nil
			}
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

// attachCollabSubsessionsRuntime 在 wirePluginRuntimeV2 中挂载角色策略过滤、父截断/删除级联清理、
// 活跃子智能体 0→1 自动展板监听以及 ⌥⌘U / ⌥⌘S 全局快捷键贡献者，返回幂等反注册闭包。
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
	unsubTrunc, unsubDel := func() {}, func() {}
	if store != nil {
		unsubTrunc = store.OnTruncated(func(sessionID string, _ []string) {
			if sid := strings.TrimSpace(sessionID); sid != "" {
				// 因为 store.OnTruncated 可能在主线程或后台触发，所以将含 CallUI 的级联停跑与清队交由受管后台任务执行，避免主线程自锁。
				a.spawnWorktreeOp(10*time.Second, func(ctx context.Context, r *state.Runtime) {
					_, err := parentQ.CascadeParentTruncated(ctx, sid)
					logCollabErr("collab truncate cascade", sid, err)
					r.Dispatch(func() { a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainPanel) })
				})
			}
		})
		unsubDel = store.OnDeleted(func(sessionID string) {
			if sid := strings.TrimSpace(sessionID); sid != "" {
				roleStore.Clear(sid)
				if rt.Collab != nil && rt.Collab.SpawnedReports() != nil {
					rt.Collab.SpawnedReports().ForgetSession(sid)
				}
				a.spawnWorktreeOp(10*time.Second, func(ctx context.Context, r *state.Runtime) {
					_, err := parentQ.CascadeParentDeleted(ctx, sid)
					logCollabErr("collab delete cascade", sid, err)
					r.Dispatch(func() { a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainPanel, kit.DomainSidebar) })
				})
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
			if a.ActiveSessionID() == pid && a.isCollabPluginEnabled(collabsubagents.PluginID) && !(a.panelCtrl.IsPanelOpen() && len(a.panelCtrl.MainTabIDsByKind(kind)) > 0) {
				panelframe.LaunchPanelKind(&a.App, &a.panels.frame, kind)
			}
		})
	})
}

func (a *app) handleCollabPanelShortcuts(_ string) bool {
	if a == nil {
		return false
	}
	if a.isCollabPluginEnabled(collabsubagents.PluginID) {
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyU, func() {
			panelframe.TogglePanelKindShortcut(&a.App, &a.panels.frame, state.PanelTabKind(prefs.CanonicalPanelKindSubagents))
		})
	}
	if a.isCollabPluginEnabled(collabsidechat.PluginID) {
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyS, func() {
			kind := state.PanelTabKind(prefs.CanonicalPanelKindSideChat)
			if strings.TrimSpace(a.ActiveSessionID()) != "" || len(a.panelCtrl.MainTabIDsByKind(kind)) > 0 {
				panelframe.TogglePanelKindShortcut(&a.App, &a.panels.frame, kind)
			}
		})
	}
	return false
}

func (a *app) isCollabPluginEnabled(pluginID string) bool {
	return a.isPluginEnabled(pluginID)
}

// sideChatDefaultModel 返回侧边聊天插件默认模型与启用状态（直读插件 KV，零阻塞主线程）。
func (a *app) sideChatDefaultModel() (string, bool) {
	if a == nil {
		return "", false
	}
	var cfg collabsidechat.Settings
	if rt := a.pluginRT.Load(); rt != nil {
		if raw, ok, err := rt.ReadPluginStoreKey(collabsidechat.PluginID, "settings"); err == nil && ok && len(raw) > 0 {
			_ = json.Unmarshal(raw, &cfg)
		}
	}
	if strings.TrimSpace(cfg.DefaultModelID) == "" {
		_, _ = a.Prefs.DecodeLegacyPluginSetting(collabsidechat.PluginID, &cfg)
	}
	return strings.TrimSpace(cfg.DefaultModelID), a.isCollabPluginEnabled(collabsidechat.PluginID)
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
	var cfg collabsidechat.Settings
	if raw, ok, err := rt.ReadPluginStoreKey(collabsidechat.PluginID, "settings"); err == nil && ok && len(raw) > 0 {
		_ = json.Unmarshal(raw, &cfg)
	}
	cfg.DefaultModelID = trimmed
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := rt.WritePluginStoreKey(collabsidechat.PluginID, "settings", raw); err != nil {
		return err
	}
	if a.isCollabPluginEnabled(collabsidechat.PluginID) {
		a.invokeCollabUIRPCAsync(collabsidechat.PluginID, collabsidechat.SettingsSlotID, "", "sidechat.set_default_model", map[string]any{
			"defaultModelId": trimmed,
		})
	}
	return nil
}

func isPluginStateSyncTopic(topic string) bool {
	switch strings.ToLower(strings.TrimSpace(topic)) {
	case "store", "settings", "session_store", "shortcut":
		return true
	default:
		return false
	}
}

func pluginHasHTMLSlots(rt *pluginruntime.Runtime, pluginID string) bool {
	if rt == nil {
		return false
	}
	for _, e := range rt.CatalogSnapshot() {
		if e.ID != pluginID {
			continue
		}
		for _, sl := range e.UISlots {
			if sl.Presentation == pluginapi.PresentationHTML || strings.TrimSpace(sl.Entry) != "" {
				return true
			}
		}
		return false
	}
	return false
}
