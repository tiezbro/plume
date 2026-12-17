// subsessions.go 承载协作子会话网关、父队列协调、模型严格解析、邀约审批、运行时订阅与侧聊 KV 设置读写。
package collab

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabspawnsession "plume/internal/plugin/builtin/collab/spawnsession"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

// BindCapextDeps 将唯一 RolePolicyStore、子会话原子网关、父队列事务与定时调度器接入 capext.Deps。
func (h *Host) BindCapextDeps(deps *capext.Deps, store *session.Store) {
	if h == nil || deps == nil {
		return
	}
	if h.scheduled != nil {
		h.scheduled.BindCapextDeps(deps)
	}
	cfg := capext.CollabSubsessionConfig{
		Store:           store,
		WorktreeCoord:   h.deps.WorktreeCoord,
		SessionOps:      deps.SessionOps,
		ApplyRolePolicy: h.roles.Apply,
		ClearRolePolicy: h.roles.Clear,
		HasRolePolicy:   h.roles.Has,
		StartTurn:       h.StartSubsessionTurn,
		StopSession:     h.StopSessionSync,
		OnOfferPending:  h.OnSpawnOfferPending,
		OnOfferResolved: h.OnSpawnOfferResolved,
	}
	if h.rt != nil && h.rt.Collab != nil {
		c := h.rt.Collab
		cfg.TaskLedger = c.Tasks()
		cfg.SpawnedReports = c.SpawnedReports()
		cfg.CollabHub = c.Hub()
		cfg.CauseTracker = c.Causes()
		cfg.LetterLedger = c.Ledger()
		deps.TaskLedger = cfg.TaskLedger
		deps.SpawnedReports = cfg.SpawnedReports
	}
	rt := h.rt
	dispatchSessions := func(fn func()) {
		if rt != nil {
			rt.Dispatch(func() {
				fn()
				if h.app != nil {
					h.app.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainPanel, kit.DomainOverlays)
				}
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
	if h.turns != nil && h.turns.RunWorktreeInit != nil {
		runInit := h.turns.RunWorktreeInit
		cfg.RunWorktreeInit = func(ctx context.Context, sessionID, projectID, projectRoot, worktreePath string) error {
			_, err := runInit(ctx, corescripts.WorktreeInitRequest{
				SessionID:    sessionID,
				ProjectID:    projectID,
				ProjectRoot:  projectRoot,
				WorktreePath: worktreePath,
			})
			return err
		}
	}
	cfg.OnSessionCreated = func(ctx context.Context, sum session.Summary) {
		register := func() {
			h.onSubsessionCreatedUI(sum)
			if h.app != nil {
				h.app.Signals.Notify(kit.DomainSidebar, kit.DomainChat, kit.DomainPanel, kit.DomainOverlays)
			}
		}
		if h.callUISync(ctx, register) != nil {
			dispatchSessions(register)
		}
	}
	cfg.OnSessionDeleted = func(_ context.Context, sessionID string) {
		if sid := strings.TrimSpace(sessionID); sid != "" {
			dispatchSessions(func() { h.onSubsessionDeletedUI(sid) })
		}
	}
	cfg.OnSessionReconcile = func(_ context.Context, sessionID string, deleteErr error) {
		h.reconcileSubsessionDeleteFailure(sessionID, deleteErr)
	}
	deps.CollabSubsessionOps = capext.NewDefaultCollabSubsessionCoordinator(cfg)
	deps.ParentQueueOps = h.NewParentQueueOps(store, deps.SessionOps)
}

// NewParentQueueOps 构造父队列协调器，直接对接 turnctl.Controller 的立即派发与两阶段转交入口。
func (h *Host) NewParentQueueOps(store *session.Store, sessOps capext.SessionOps) capext.ParentQueueOps {
	var ledger *delivery.TaskLedger
	if h != nil && h.rt != nil && h.rt.Collab != nil {
		ledger = h.rt.Collab.Tasks()
	}
	notifyQueue := func() {
		if h != nil && h.turns != nil {
			h.turns.NotifyQueueChanged()
		}
	}
	var sendNowFn func(context.Context, string, string) error
	var transferFn func(context.Context, string, string, string) error
	if h != nil && h.turns != nil {
		sendNowFn = h.turns.SendCollabQueueItemNow
		transferFn = h.turns.TransferCollabQueueItem
	}
	return capext.NewDefaultParentQueueOps(capext.ParentQueueConfig{
		Store:             store,
		TaskLedger:        ledger,
		SessionOps:        sessOps,
		StopSession:       h.StopSessionSync,
		SendQueueItemNow:  sendNowFn,
		TransferQueueItem: transferFn,
		SyncQueueAppend: func(ctx context.Context, parentID string, item session.QueueItem) error {
			return h.callUISync(ctx, func() {
				if h.app == nil {
					return
				}
				v := h.app.Views[parentID]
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
			return h.callUISync(ctx, func() {
				if h.app == nil {
					return
				}
				if v := h.app.Views[parentID]; v != nil {
					before := len(v.Queue)
					v.Queue = slices.DeleteFunc(v.Queue, func(cur session.QueueItem) bool {
						return slices.Contains(removedIDs, cur.ID)
					})
					if len(v.Queue) != before {
						v.QueueOpGen++
						notifyQueue()
					}
				}
			})
		},
		IsParentIdle: func(ctx context.Context, parentID string) bool {
			var idle bool
			return h.callUISync(ctx, func() {
				if h.app == nil {
					idle = true
					return
				}
				v := h.app.Views[parentID]
				idle = v == nil || (v.Cancel == nil && !v.Loading && !v.Truncating && !v.Compacting)
			}) == nil && idle
		},
		PumpIdleQueueHead: func(ctx context.Context, parentID string) (string, bool) {
			itemID, pumped := "", false
			if h != nil && h.turns != nil {
				// 推泵失败仅视为本轮未启动，交由上层保持排队状态。
				_ = h.callUISync(ctx, func() {
					if h.app != nil {
						if v := h.app.Views[parentID]; v != nil {
							itemID, pumped = h.turns.PumpIdleQueueHead(v)
						}
					}
				})
			}
			return itemID, pumped
		},
		SendSession: func(ctx context.Context, parentID, text string) (string, error) {
			return h.SendParentSync(ctx, parentID, text, commands.DeliveryFollowUp)
		},
		SteerSession: func(ctx context.Context, parentID, text string) error {
			_, err := h.SendParentSync(ctx, parentID, text, commands.DeliverySteer)
			return err
		},
	})
}

// StopSessionSync 经受控 UI 同步停止目标会话当前运行中的轮次。
func (h *Host) StopSessionSync(ctx context.Context, sessionID string) error {
	if h != nil && h.turns != nil {
		return h.callUISync(ctx, func() { h.turns.StopSession(sessionID) })
	}
	return nil
}

// SendParentSync 经受控 UI 同步调用 turnctl.Controller.SendToSession 向父会话投递消息。
func (h *Host) SendParentSync(ctx context.Context, parentID, text string, deliver commands.Delivery) (string, error) {
	if h == nil || h.turns == nil {
		return "", errors.New("turn controller unavailable")
	}
	var (
		turnID  string
		sendErr error
	)
	if err := h.callUISync(ctx, func() {
		turnID, sendErr = h.turns.SendToSession(parentID, text, deliver)
	}); err != nil {
		return "", err
	}
	return turnID, sendErr
}

// StartSubsessionTurn 解析子会话归属与模型并在 UI 主线程启动首轮或续跑对话。
func (h *Host) StartSubsessionTurn(ctx context.Context, req capext.SubsessionTurnRequest) (string, error) {
	sid := strings.TrimSpace(req.SessionID)
	if h == nil || h.rt == nil || sid == "" {
		return "", errors.New("collab subsession start requires active host and sessionId")
	}
	if h.deps.StartTurn == nil {
		return "", errors.New("collab: turn starter unavailable")
	}
	parentID := strings.TrimSpace(req.ParentSessionID)
	parentHarness := ""
	isTopLevelSpawn := false
	if h.rt.Data != nil && h.rt.Data.Store != nil {
		store := h.rt.Data.Store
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
	var (
		turnID string
		runErr error
	)
	if err := h.callUISync(ctx, func() {
		if h.app == nil {
			runErr = errors.New("collab: host app unavailable")
			return
		}
		mdl, err := h.ResolveTurnModelOnUI(req.Model, sid, parentID, parentHarness, isTopLevelSpawn)
		if err != nil {
			runErr = err
			return
		}
		view, created := h.app.EnsureSessionView(sid)
		if view == nil {
			runErr = fmt.Errorf("collab: session view unavailable for %q", sid)
			return
		}
		isContinue := req.IsContinue && strings.TrimSpace(req.Prompt) == ""
		if !h.deps.StartTurn(view, req.Prompt, nil, isContinue, mdl) {
			if created {
				h.app.DiscardNewSessionView(sid, view)
			}
			runErr = errors.New("collab: failed to start subsession turn")
			return
		}
		if h.turns != nil {
			turnID = h.turns.ActiveTurnID(sid)
		}
		turnID = cmp.Or(turnID, fmt.Sprintf("turn-%s-%d", sid, time.Now().UnixNano()))
	}); err != nil || runErr != nil {
		return "", cmp.Or(err, runErr)
	}
	return turnID, nil
}

// FindModelByIDOrModelID 须在 UI 主线程调用：按完整模型 ID 或 ModelID 查找可用模型。
func (h *Host) FindModelByIDOrModelID(id string) (state.ComposerModel, bool) {
	if h == nil || h.app == nil {
		return state.ComposerModel{}, false
	}
	if id = strings.TrimSpace(id); id != "" {
		if idx := h.app.ModelIndexByID(id); idx >= 0 {
			return h.app.Models[idx], true
		}
		if idx := slices.IndexFunc(h.app.Models, func(m state.ComposerModel) bool { return m.ModelID == id }); idx >= 0 {
			return h.app.Models[idx], true
		}
	}
	return state.ComposerModel{}, false
}

// ResolveTopLevelSpawnModel 须在 UI 主线程调用：按显式指定 → 会话自身 → 项目覆写 → 全局默认 → 活动模型链解析顶层派生模型。
func (h *Host) ResolveTopLevelSpawnModel(sessionID, pinnedID string) (state.ComposerModel, bool) {
	if h == nil || h.app == nil {
		return state.ComposerModel{}, false
	}
	if strings.TrimSpace(pinnedID) != "" {
		return h.FindModelByIDOrModelID(pinnedID)
	}
	own := ""
	cwd := strings.TrimSpace(h.app.SessionCWD(sessionID))
	proj := ""
	if sum, ok := h.app.FindSession(sessionID); ok {
		own = strings.TrimSpace(sum.Model)
		cwd = cmp.Or(strings.TrimSpace(sum.CWD), cwd)
	}
	if cwd != "" && h.app.ProjectModelOverrideFor != nil {
		proj = strings.TrimSpace(h.app.ProjectModelOverrideFor(cwd).DefaultModel)
	}
	for _, cand := range []string{own, proj, strings.TrimSpace(h.app.Prefs.Model)} {
		if idx := h.app.ModelIndexByID(cand); cand != "" && idx >= 0 {
			return h.app.Models[idx], true
		}
	}
	return h.app.ActiveModel()
}

// ResolveTurnModelOnUI 须在 UI 主线程调用：严格解析协作会话模型；显式绑定或父外部引擎缺失时拒绝静默回退。
func (h *Host) ResolveTurnModelOnUI(
	pinnedID, sessionID, parentID, parentHarness string,
	isTopLevelSpawn bool,
) (state.ComposerModel, error) {
	if h == nil || h.app == nil {
		return state.ComposerModel{}, errors.New("collab: no model configured to run subsession")
	}
	if id := strings.TrimSpace(pinnedID); id != "" {
		if m, ok := h.FindModelByIDOrModelID(id); ok {
			return m, nil
		}
		return state.ComposerModel{}, fmt.Errorf("collab: bound model/engine %q is unavailable; refusing silent fallback", id)
	}
	if sum, ok := h.app.FindSession(sessionID); ok && !sum.IsChild() && !sum.IsSubsession() && sum.SessionKind() == session.SessionKindTop {
		isTopLevelSpawn = true
	}
	if isTopLevelSpawn {
		if m, ok := h.ResolveTopLevelSpawnModel(sessionID, ""); ok {
			return m, nil
		}
		return state.ComposerModel{}, errors.New("collab: no model configured to run subsession")
	}
	wantHarness := strings.TrimSpace(parentHarness)
	parentModel := ""
	if parent, ok := h.app.FindSession(parentID); parentID != "" && ok {
		wantHarness = cmp.Or(wantHarness, strings.TrimSpace(parent.HarnessID))
		parentModel = strings.TrimSpace(parent.Model)
	}
	if wantHarness != "" {
		idx := slices.IndexFunc(h.app.Models, func(m state.ComposerModel) bool {
			return parentModel != "" && ModelHarnessID(m) == wantHarness && (m.Id == parentModel || m.ModelID == parentModel)
		})
		if idx < 0 {
			idx = slices.IndexFunc(h.app.Models, func(m state.ComposerModel) bool { return ModelHarnessID(m) == wantHarness })
		}
		if idx >= 0 {
			return h.app.Models[idx], nil
		}
		return state.ComposerModel{}, fmt.Errorf("collab: parent external engine %q is unavailable; refusing silent fallback", wantHarness)
	}
	for _, cand := range []string{sessionID, parentID} {
		if m, ok := h.app.ModelForSession(cand); cand != "" && ok {
			return m, nil
		}
	}
	if m, ok := h.app.ActiveModel(); ok {
		return m, nil
	}
	return state.ComposerModel{}, errors.New("collab: no model configured to run subsession")
}

// OnSpawnOfferPending 将 spawnsession 发起的另开会话 Offer 推入统一审批队列并触发桌面提醒。
func (h *Host) OnSpawnOfferPending(ctx context.Context, req capext.SubsessionOfferPendingRequest) error {
	return h.callUISync(ctx, func() {
		if h.app == nil {
			return
		}
		var expiresAt time.Time
		if req.ExpiresAtUnixMs > 0 {
			expiresAt = time.UnixMilli(req.ExpiresAtUnixMs)
		}
		offerID, sid := req.OfferID, req.SessionID
		pa := &state.PendingApproval{
			Kind:        statewf.RequestKindOffer,
			WaitingText: req.WaitingText,
			ExpiresAt:   expiresAt,
			Req: agent.ApprovalRequest{
				ID:        offerID,
				CallID:    req.ToolCallID,
				SessionID: sid,
				ToolName:  collabspawnsession.ToolSpawnSession,
				Title:     req.Title,
				Summary:   req.Title,
			},
			OnDismiss: func() {
				h.InvokeUIRPCAsync(
					collabspawnsession.PluginID,
					collabspawnsession.OfferRequestSlotID,
					sid,
					"offer.dismiss",
					map[string]any{"offerId": offerID},
				)
			},
		}
		h.app.AgentRuntime.Approvals = slices.DeleteFunc(h.app.AgentRuntime.Approvals, func(cur *state.PendingApproval) bool {
			return cur != nil && cur.Req.ID == offerID
		})
		h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, pa)
		h.app.NotifyApprovalDesktop(sid, offerID, locales.NotifyDesktopApprovalTitle(), cmp.Or(req.Title, req.WaitingText))
		h.app.Signals.Notify(kit.DomainChat, kit.DomainSidebar, kit.DomainOverlays)
	})
}

// OnSpawnOfferResolved 在 Offer 结案、超时或撤回时将其从审批队列移除并清理折叠态。
func (h *Host) OnSpawnOfferResolved(ctx context.Context, req capext.SubsessionOfferResolvedRequest) error {
	oid := strings.TrimSpace(req.OfferID)
	if oid == "" {
		return nil
	}
	return h.callUISync(ctx, func() {
		if h.app == nil {
			return
		}
		h.app.AgentRuntime.Approvals = slices.DeleteFunc(h.app.AgentRuntime.Approvals, func(pa *state.PendingApproval) bool {
			if pa != nil && pa.Req.ID == oid {
				h.app.ClearCollapsedApprovalID(oid)
				return true
			}
			return false
		})
		h.app.Signals.Notify(kit.DomainChat, kit.DomainSidebar, kit.DomainOverlays)
	})
}

// AttachRuntime 挂载角色策略过滤与 Hook、截断/删除级联订阅、活跃子智能体自动展板与定时调度器状态同步。
// 重复调用前会先执行上一次返回的反注册闭包，解除订阅时清空策略、恢复先前工具过滤器并卸载 Hook。
func (h *Host) AttachRuntime(pluginRT *pluginruntime.Runtime, store *session.Store) func() {
	if h == nil || h.rt == nil {
		return func() {}
	}
	// 先解绑旧运行时挂载，避免重复装配导致多层工具过滤包装或重复存储订阅。
	if prev := h.detachRuntime.Swap(nil); prev != nil && *prev != nil {
		(*prev)()
	}

	rt := h.rt
	if store == nil && rt.Data != nil {
		store = rt.Data.Store
	}
	unregSched := func() {}
	if h.scheduled != nil {
		unregSched = h.scheduled.AttachRuntime(pluginRT)
	}

	var prevFilter agent.SessionToolFilter
	hookRegistered := false
	if rt.Agent != nil {
		prevFilter = rt.Agent.SessionToolFilter()
		// 先组合已有过滤器和插件目录，再一次安装角色策略，解绑时恢复原过滤器。
		base := prevFilter
		if pluginRT != nil {
			base = rt.Agent.EffectiveToolFilter(pluginRT.ToolFilter())
		}
		rt.Agent.SetSessionToolFilter(h.roles.WrapToolFilter(base, store))
		if reg := rt.Agent.Registry(); reg != nil {
			// 使用具名插件命名空间注册，确保解除运行时绑定时可通过 RemovePluginHook 彻底卸载。
			reg.RegisterPluginHook(RolePolicyHookName, h.roles.AgentHookWithStore(store))
			hookRegistered = true
		}
	}

	parentQ := h.NewParentQueueOps(store, nil)
	runCascade := func(op, sid string, fn func(context.Context) error, domains ...kit.UIDomain) {
		// 因为 store 回调可能在主线程或后台触发，所以将含 CallUI 的级联停跑与清队交由受管后台任务执行，避免主线程自锁。
		h.spawnOp(10*time.Second, func(ctx context.Context, r *state.Runtime) {
			logCollabErr(op, sid, fn(ctx))
			r.Dispatch(func() {
				if h.app != nil {
					h.app.Signals.Notify(domains...)
				}
			})
		})
	}

	unsubTrunc, unsubDel := func() {}, func() {}
	if store != nil {
		unsubTrunc = store.OnTruncated(func(sessionID string, removedToolCallIDs []string) {
			sid := strings.TrimSpace(sessionID)
			if sid == "" {
				return
			}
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
				h.InvokeRunningPluginUIRPC(ctx, collabsidechat.PluginID, collabsidechat.PanelSlotID, parentID, collabsidechat.RPCSessionTruncated, map[string]any{
					"sessionId":          sid,
					"parentSessionId":    parentID,
					"childSessionId":     childID,
					"isSideChat":         isSide,
					"removedToolCallIds": copiedIDs,
				})
				return err
			}, kit.DomainChat, kit.DomainComposer, kit.DomainPanel)
		})
		unsubDel = store.OnDeleted(func(sessionID string) {
			sid := strings.TrimSpace(sessionID)
			if sid == "" {
				return
			}
			_ = h.roles.Clear(context.Background(), sid) // 内存 map 删除无外部错误
			if rt.Collab != nil && rt.Collab.SpawnedReports() != nil {
				rt.Collab.SpawnedReports().ForgetSession(sid)
			}
			runCascade("collab delete cascade", sid, func(ctx context.Context) error {
				_, err := parentQ.CascadeParentDeleted(ctx, sid)
				return err
			}, kit.DomainChat, kit.DomainComposer, kit.DomainPanel, kit.DomainSidebar)
		})
	}

	unsubTasks := func() {}
	if h.deps.Panels.AttachSubagentAutoReveal != nil {
		unsubTasks = h.deps.Panels.AttachSubagentAutoReveal(
			func() bool { return h.isPluginEnabled(collabsubagents.PluginID) },
			h.OpenSubagentTask,
		)
	}

	var cleaned atomic.Bool
	var detachFn func()
	detachFn = func() {
		if !cleaned.CompareAndSwap(false, true) {
			return
		}
		h.detachRuntime.CompareAndSwap(&detachFn, nil)
		unsubTasks()
		unsubTrunc()
		unsubDel()
		unregSched()
		h.roles.ClearAll()
		if rt.Agent != nil {
			// 无论 prevFilter 是否为 nil 都原样恢复，避免卸载后残留角色策略包装层。
			rt.Agent.SetSessionToolFilter(prevFilter)
			if hookRegistered {
				if reg := rt.Agent.Registry(); reg != nil {
					reg.RemovePluginHook(RolePolicyHookName, RolePolicyHookName)
				}
			}
		}
	}
	h.detachRuntime.Store(&detachFn)
	return detachFn
}

func readSideChatSettingsFromStore(rt *pluginruntime.Runtime) (collabsidechat.Settings, bool) {
	var cfg collabsidechat.Settings
	if rt != nil {
		if raw, ok, err := rt.ReadPluginStoreKey(collabsidechat.PluginID, "settings"); err == nil && ok {
			_ = json.Unmarshal(raw, &cfg) // 空或损坏 JSON 保持零值，仍视为 KV 已有 settings 键
			return cfg, true
		}
	}
	return cfg, false
}

// SideChatDefaultModel 返回侧边聊天插件默认模型与启用状态。
// 运行期仅直读插件当前 KV Store，绝不回读历史 Prefs（K016 / G017）。
func (h *Host) SideChatDefaultModel() (string, bool) {
	if h == nil {
		return "", false
	}
	rt := h.pluginRuntime()
	if rt == nil {
		return "", false
	}
	cfg, _ := readSideChatSettingsFromStore(rt)
	return strings.TrimSpace(cfg.DefaultModelID), h.isPluginEnabled(collabsidechat.PluginID)
}

// SetSideChatDefaultModel 更新并持久化侧边聊天默认模型至插件 KV，同时按最新世代异步通知活跃插件实例刷新。
func (h *Host) SetSideChatDefaultModel(modelID string) error {
	if h == nil {
		return nil
	}
	rt := h.pluginRuntime()
	if rt == nil {
		return errors.New("plugin runtime unavailable")
	}
	cfg, _ := readSideChatSettingsFromStore(rt)
	cfg.DefaultModelID = strings.TrimSpace(modelID)
	raw, err := json.Marshal(cfg)
	if err == nil {
		err = rt.WritePluginStoreKey(collabsidechat.PluginID, "settings", raw)
	}
	if err == nil && h.isPluginEnabled(collabsidechat.PluginID) {
		h.scheduleSideChatDefaultModelSync(cfg.DefaultModelID)
	}
	return err
}
