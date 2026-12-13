// wire_collab_worktree.go 集中装配宿主受管工作树协调器、持久化定时任务单飞调度器、
// 纯契约插件注册、会话生命周期同步、Diff 评论直连投递与定时任务失败通知聚合（零互斥锁）。
package shell

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	shellbuiltin "plume/internal/app/shell/builtin"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
	scheduledplugin "plume/internal/plugin/builtin/scheduled"
	vcsworktree "plume/internal/plugin/builtin/vcs/worktree"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/tokens/theme"
)

const (
	scheduledRailPageKey            = "ext:" + scheduledplugin.PluginID + ":" + scheduledplugin.RailPageID
	worktreeProbeRefreshTTL         = 10 * time.Second
	worktreeHostNotifyContributorID = "plume.host-scheduled-notifications"
)

var errScheduledBoundEngineMissing = errors.New("scheduled: bound engine/model unavailable; refusing silent fallback")

func logCollabErr(op, id string, err error) {
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("%s %s warning: %v", op, id, err)
	}
}

func (a *app) initCollabWorktreeServices() {
	if a == nil {
		return
	}
	a.worktreeCoord = wt.NewCoordinator(a.DataDir)
	if err := a.worktreeCoord.ReloadFromStore(); err != nil {
		log.Printf("worktree coordinator reload warning: %v", err)
	}
	enabled := a.Prefs.PluginEnabled(capext.ScheduledPluginID, true)
	a.scheduledEnabled.Store(enabled)
	sched, err := capext.NewScheduledTaskScheduler(a.DataDir, &shellScheduledTurnHost{app: a}, capext.ScheduledSchedulerOptions{})
	if err != nil {
		log.Printf("scheduled task scheduler init warning: %v", err)
		return
	}
	a.scheduledSched = sched
	if enabled && a.RT != nil {
		a.scheduledSched.Start(a.RT.LifeCtx)
	}
}

func (a *app) closeCollabWorktreeServices() {
	if a == nil || a.scheduledSched == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	a.scheduledSched.StopContext(ctx)
}

func registerCollabWorktreeContractPlugins(rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	wtManifest, wtRun := vcsworktree.ContractSpec(pluginapi.Identity{ID: vcsworktree.PluginID, Version: vcsworktree.DefaultVersion})
	schedManifest, schedRun, schedFiles := scheduledplugin.ContractSpec(pluginapi.Identity{ID: scheduledplugin.PluginID, Version: scheduledplugin.DefaultVersion})
	return errors.Join(
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: wtManifest, RunStream: wtRun}),
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: schedManifest, RunStream: schedRun, UIFiles: schedFiles}),
	)
}

func (a *app) bindCollabWorktreeCapextDeps(deps *capext.Deps, store *session.Store) {
	if a == nil || deps == nil {
		return
	}
	if a.worktreeCoord != nil {
		deps.WorktreeOps = capext.NewCoordinatorWorktreeOps(a.worktreeCoord, capext.CoordinatorWorktreeHooks{
			Store: store,
			IsSessionRunning: func(ctx context.Context, sid string) bool {
				var running bool
				return sid != "" && a.RT != nil && a.RT.CallUI(ctx, func() { running = a.IsRunning(sid) }) && running
			},
			ActiveSessionIDs: a.activeSessionIDsForWorktree,
			OnChanged: func(_ context.Context, sessionID string) {
				if a.RT == nil {
					return
				}
				sid := strings.TrimSpace(sessionID)
				a.RT.Dispatch(func() {
					if sid != "" {
						if cwd := strings.TrimSpace(a.SessionCWD(sid)); cwd != "" {
							sidebarproj.RefreshGitStatusFor(&a.App, cwd, true)
						}
						if a.CurrentID == sid {
							sidebarproj.OnWorkspaceChanged(&a.App, &a.sidebar.projects)
						}
					}
					a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays, kit.DomainSettings, kit.DomainPlugins)
				})
			},
		})
	}
	if a.scheduledSched != nil {
		deps.ScheduledOps = a.scheduledSched
	}
}

func collectActiveSessionIDsFromStore(ctx context.Context, store *session.Store) (map[string]bool, bool) {
	if store == nil {
		return nil, false
	}
	list, err := store.List(ctx)
	if err != nil {
		logCollabErr("worktree active sessions list", "", err)
		return nil, false
	}
	out := make(map[string]bool, len(list))
	for _, sum := range list {
		if !sum.Archived && sum.ID != "" {
			out[sum.ID] = true
		}
	}
	return out, true
}

func (a *app) activeSessionIDsForWorktree(ctx context.Context) map[string]bool {
	if a == nil || a.RT == nil {
		return map[string]bool{}
	}
	if a.RT.Data != nil {
		if out, ok := collectActiveSessionIDsFromStore(ctx, a.RT.Data.Store); ok {
			return out
		}
	}
	out := map[string]bool{}
	if !a.RT.CallUI(ctx, func() {
		for _, sum := range a.Sessions {
			if !sum.Archived && sum.ID != "" {
				out[sum.ID] = true
			}
		}
	}) {
		return out
	}
	return out
}

func (a *app) attachCollabWorktreeRuntime(pluginRT *pluginruntime.Runtime) func() {
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return func() {}
	}
	reg := a.RT.Ext.Plugins
	a.syncScheduledSchedulerState(pluginRT)
	unsub := reg.Subscribe(func(ev stateplugins.SessionEvent) { a.handleCollabWorktreeSessionEvent(pluginRT, ev) })
	unregNotify := reg.RegisterExternalContributor(stateplugins.ExternalContributor{
		ID: worktreeHostNotifyContributorID, Priority: 10, Enabled: a.scheduledEnabled.Load, Contributor: &shellScheduledNotifier{app: a},
	})
	return func() {
		unsub()
		unregNotify()
	}
}

func (a *app) onCollabWorktreePluginDisabled(pluginID string) {
	if a == nil {
		return
	}
	switch strings.TrimSpace(pluginID) {
	case vcsworktree.PluginID:
		a.worktreeChipMounted.Clear()
	case capext.ScheduledPluginID:
		a.applyScheduledEnabledState(false)
	}
}

func (a *app) syncScheduledSchedulerState(pluginRT *pluginruntime.Runtime) {
	if a == nil {
		return
	}
	enabled := a.scheduledEnabled.Load()
	if entry, ok := pluginCatalogEntry(pluginRT, capext.ScheduledPluginID); ok {
		enabled = entry.Status == "enabled"
	}
	a.applyScheduledEnabledState(enabled)
}

func (a *app) applyScheduledEnabledState(enabled bool) {
	a.scheduledEnabled.Store(enabled)
	if a.scheduledSched == nil {
		return
	}
	if enabled {
		if a.RT != nil {
			a.scheduledSched.Start(a.RT.LifeCtx)
			a.RT.Dispatch(func() { a.Signals.Notify(kit.DomainPlugins, kit.DomainSidebar, kit.DomainOverlays) })
		}
		return
	}
	a.scheduledSched.Stop()
	if a.RT != nil {
		a.RT.Dispatch(func() {
			if a.MainWindow().ActivePluginRailPage == scheduledRailPageKey {
				a.LeavePluginRailPage()
			}
			a.Signals.Notify(kit.DomainPlugins, kit.DomainSidebar, kit.DomainOverlays)
		})
	}
}

func (a *app) handleCollabWorktreeSessionEvent(pluginRT *pluginruntime.Runtime, ev stateplugins.SessionEvent) {
	if a == nil || a.RT == nil {
		return
	}
	sid := strings.TrimSpace(ev.SessionID)
	if sid == "" {
		return
	}
	switch ev.Kind {
	case stateplugins.EventTurnStarted:
		a.scheduledRunning.Store(sid, true)
	case stateplugins.EventTurnFinished:
		a.scheduledRunning.Delete(sid)
		if coord := a.worktreeCoord; coord != nil && coord.HasActiveWorktree(sid) {
			a.spawnWorktreeOp(5*time.Second, func(ctx context.Context, rt *state.Runtime) {
				if _, _, err := coord.ProbeAndCache(ctx, sid); err != nil {
					logCollabErr("worktree turn probe", sid, err)
				}
				rt.Dispatch(func() { a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays) })
				if entry, ok := pluginCatalogEntry(pluginRT, vcsworktree.PluginID); ok && entry.Phase == "ready" {
					logCollabErr("worktree chip refresh", sid, mountWorktreeChip(ctx, pluginRT, sid))
				}
			})
		}
		a.handleScheduledTurnFinished(pluginRT, ev)
	case stateplugins.EventSessionOpened:
		if coord := a.worktreeCoord; coord != nil {
			if coord.HasActiveWorktree(sid) && coord.NeedsProbeRefresh(sid, worktreeProbeRefreshTTL) {
				a.spawnWorktreeOp(5*time.Second, func(ctx context.Context, rt *state.Runtime) {
					if _, _, err := coord.ProbeAndCache(ctx, sid); err != nil {
						logCollabErr("worktree open probe", sid, err)
					}
					rt.Dispatch(func() { a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays) })
				})
			}
			if _, hasSnap := coord.SnapshotOf(sid); hasSnap {
				a.ensureWorktreeComposerChipMounted(sid)
			}
		}
		a.handleScheduledSessionOpened(pluginRT, sid)
	case stateplugins.EventSessionArchived:
		a.handleWorktreeSessionArchived(ev)
	case stateplugins.EventSessionDeleted:
		a.worktreeChipMounted.Delete(sid)
		if coord := a.worktreeCoord; coord != nil {
			a.spawnWorktreeOp(15*time.Second, func(ctx context.Context, rt *state.Runtime) {
				logCollabErr("worktree delete cleanup", sid, coord.RemoveOnDelete(ctx, sid))
				rt.Dispatch(func() { a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays) })
			})
		}
		if a.scheduledSched != nil {
			if count, err := a.scheduledSched.OnSessionDeleted(sid); err != nil {
				logCollabErr("scheduled session deleted", sid, err)
			} else if count > 0 {
				a.notifyAndSyncScheduled(pluginRT)
			}
		}
	}
}

func (a *app) spawnWorktreeOp(timeout time.Duration, fn func(ctx context.Context, rt *state.Runtime)) {
	if a == nil || a.RT == nil {
		return
	}
	rt := a.RT
	lifeCtx := cmp.Or(rt.LifeCtx, context.Background())
	rt.Spawn(func() {
		ctx, cancel := context.WithTimeout(lifeCtx, timeout)
		defer cancel()
		fn(ctx, rt)
	})
}

func (a *app) handleWorktreeSessionArchived(ev stateplugins.SessionEvent) {
	coord := a.worktreeCoord
	if coord == nil || a.RT == nil {
		return
	}
	store, sid := a.RT.Data.Store, strings.TrimSpace(ev.SessionID)
	if ev.Archived {
		a.spawnWorktreeOp(15*time.Second, func(ctx context.Context, rt *state.Runtime) {
			if _, err := coord.DetachOnArchive(ctx, sid); err != nil {
				logCollabErr("worktree archive detach", sid, err)
			}
			if activeIDs, ok := collectActiveSessionIDsFromStore(ctx, store); ok {
				if _, err := coord.AutoClean(ctx, activeIDs, false); err != nil {
					logCollabErr("worktree auto clean", sid, err)
				}
			}
			rt.Dispatch(func() { a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays) })
		})
		return
	}
	projID, fallbackCWD := strings.TrimSpace(ev.ProjectID), strings.TrimSpace(ev.CWD)
	projRoot := ""
	if proj, _ := a.FindProject(projID); proj != nil {
		projRoot = proj.Path
	}
	runInitFn := a.turns.RunWorktreeInit
	a.spawnWorktreeOp(20*time.Second, func(ctx context.Context, rt *state.Runtime) {
		var runInit wt.WorktreeInitFunc
		if runInitFn != nil {
			runInit = func(initCtx context.Context, wtPath, root string) error {
				_, err := runInitFn(initCtx, corescripts.WorktreeInitRequest{SessionID: sid, ProjectID: projID, ProjectRoot: root, WorktreePath: wtPath})
				return err
			}
		}
		res, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
			SessionID: sid, ProjectID: projID, ProjectRoot: projRoot, FallbackCWD: fallbackCWD, IsNewSession: false, RunInit: runInit,
		})
		if err != nil {
			log.Printf("worktree unarchive restore %s warning: %v", sid, err)
		}
		if (res.Restored || res.FellBack) && strings.TrimSpace(res.CWD) != "" {
			targetProj, newCWD := cmp.Or(projID, strings.TrimSpace(res.Record.Project)), strings.TrimSpace(res.CWD)
			updated, hasUpdated := sessionops.PersistTurnWorkspaceCWD(context.WithoutCancel(ctx), store, sid, targetProj, newCWD)
			rt.Dispatch(func() {
				if hasUpdated {
					sidebarsess.ReplaceSessionSummary(&a.App, updated)
				}
				a.onWorktreeCWDChanged(sid, targetProj, newCWD)
				a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
			})
			return
		}
		rt.Dispatch(func() { a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays) })
	})
}

func (a *app) onWorktreeCWDChanged(sessionID, _ string, newCWD string) {
	if a == nil {
		return
	}
	sid, cwd := strings.TrimSpace(sessionID), strings.TrimSpace(newCWD)
	if cwd != "" {
		sidebarproj.RefreshGitStatusFor(&a.App, cwd, true)
	}
	if sid == "" {
		return
	}
	if a.CurrentID == sid {
		sidebarproj.OnWorkspaceChanged(&a.App, &a.sidebar.projects)
	}
	a.worktreeChipMounted.Delete(sid)
	a.ensureWorktreeComposerChipMounted(sid)
}

func (a *app) ensureWorktreeComposerChipMounted(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || a.RT == nil || a.worktreeCoord == nil || sid == "" {
		return
	}
	if _, hasSnap := a.worktreeCoord.SnapshotOf(sid); !hasSnap {
		return
	}
	pluginRT := a.pluginRT.Load()
	entry, ok := pluginCatalogEntry(pluginRT, vcsworktree.PluginID)
	if !ok || entry.Status != "enabled" {
		return
	}
	gen := max(uint64(1), pluginRT.InstanceGen(vcsworktree.PluginID))
	mounted := &a.worktreeChipMounted
	if prev, seen := mounted.Load(sid); seen && prev.(uint64) == gen {
		return
	}
	mounted.Store(sid, gen)
	a.spawnWorktreeOp(5*time.Second, func(ctx context.Context, _ *state.Runtime) {
		if err := mountWorktreeChip(ctx, pluginRT, sid); err != nil {
			mounted.CompareAndDelete(sid, gen)
			logCollabErr("worktree chip mount", sid, err)
		}
	})
}

func mountWorktreeChip(ctx context.Context, pluginRT *pluginruntime.Runtime, sid string) error {
	if pluginRT == nil || sid == "" {
		return nil
	}
	_, err := pluginRT.MountUI(ctx, vcsworktree.PluginID, pluginapi.UIMountRequest{
		SurfaceID: "session:" + sid + ":" + vcsworktree.ComposerChipSlotID,
		SlotID:    vcsworktree.ComposerChipSlotID,
		Kind:      pluginapi.UISlotComposerChip,
		SessionID: sid,
	})
	return err
}

func (a *app) handleScheduledTurnFinished(pluginRT *pluginruntime.Runtime, ev stateplugins.SessionEvent) {
	if a.scheduledSched == nil {
		return
	}
	out := strings.ToLower(strings.TrimSpace(ev.Outcome))
	failed := out == "failed" || out == "error"
	errMsg := ""
	if failed {
		errMsg = a.extractScheduledTurnError(ev)
	}
	if _, matched, err := a.scheduledSched.OnTurnFinished(ev.SessionID, failed, errMsg); err != nil {
		logCollabErr("scheduled turn finished", ev.SessionID, err)
	} else if matched {
		a.notifyAndSyncScheduled(pluginRT)
	}
}

func (a *app) handleScheduledSessionOpened(pluginRT *pluginruntime.Runtime, sid string) {
	if a.scheduledSched == nil {
		return
	}
	marked := false
	for _, task := range a.scheduledSched.UnseenFailures() {
		if strings.TrimSpace(task.LastSessionID) != sid {
			continue
		}
		if _, err := a.scheduledSched.SaveTask(pluginapi.ScheduledTaskSaveRequest{Task: pluginapi.ScheduledTask{ID: task.ID}, MarkSeen: true}); err != nil {
			logCollabErr("scheduled open mark seen", task.ID, err)
		} else {
			marked = true
		}
	}
	if marked {
		a.notifyAndSyncScheduled(pluginRT)
	}
}

func (a *app) notifyAndSyncScheduled(pluginRT *pluginruntime.Runtime) {
	a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
	if entry, ok := pluginCatalogEntry(pluginRT, capext.ScheduledPluginID); ok && entry.Phase == "ready" {
		a.spawnWorktreeOp(5*time.Second, func(ctx context.Context, _ *state.Runtime) {
			if _, err := pluginRT.MountUI(ctx, capext.ScheduledPluginID, pluginapi.UIMountRequest{
				SurfaceID: scheduledplugin.AlertSlotID,
				SlotID:    scheduledplugin.AlertSlotID,
				Kind:      pluginapi.UISlotComposerAbove,
			}); err != nil {
				logCollabErr("scheduled alert sync", capext.ScheduledPluginID, err)
			}
		})
	}
}

func (a *app) extractScheduledTurnError(ev stateplugins.SessionEvent) string {
	if msg := strings.TrimSpace(ev.Metadata["error"]); msg != "" {
		return msg
	}
	if a != nil && a.Views != nil && a.Views[ev.SessionID] != nil {
		for _, m := range slices.Backward(a.Views[ev.SessionID].Messages) {
			if m != nil && strings.TrimSpace(m.Failed) != "" {
				return strings.TrimSpace(m.Failed)
			}
		}
	}
	return cmp.Or(strings.TrimSpace(ev.Outcome), "failed")
}

type shellScheduledTurnHost struct{ app *app }

var _ capext.ScheduledTurnHost = (*shellScheduledTurnHost)(nil)

func (h *shellScheduledTurnHost) IsSessionBusy(ctx context.Context, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if h == nil || h.app == nil || h.app.RT == nil || sid == "" {
		return false
	}
	if _, tracked := h.app.scheduledRunning.Load(sid); tracked {
		return true
	}
	var busy bool
	return h.app.RT.CallUI(ctx, func() { busy = h.app.isScheduledSessionBusyOnUI(sid) }) && busy
}

func (h *shellScheduledTurnHost) LaunchScheduledTask(ctx context.Context, task pluginapi.ScheduledTask) (string, string, error) {
	if h == nil || h.app == nil || h.app.RT == nil || h.app.RT.Data == nil || h.app.RT.Data.Store == nil {
		return "", "", capext.ErrScheduledHostUnavailable
	}
	a, store, ctx := h.app, h.app.RT.Data.Store, cmp.Or(ctx, context.Background())
	var lastSum session.Summary
	var hasLastSum bool
	if lastSID := strings.TrimSpace(task.LastSessionID); lastSID != "" {
		if got, err := store.Get(ctx, lastSID); err == nil {
			lastSum, hasLastSum = got, true
		}
	}
	var projectID, cwd string
	var model state.ComposerModel
	var modelErr error
	var hasTurnFn bool
	if !a.RT.CallUI(ctx, func() {
		projectID, cwd = resolveScheduledTaskWorkspace(&a.App, task.ProjectID, task.CWD)
		if !hasLastSum && strings.TrimSpace(task.LastSessionID) != "" {
			lastSum, hasLastSum = a.FindSession(task.LastSessionID)
		}
		model, modelErr = resolveScheduledModelForTask(&a.App, task, lastSum, hasLastSum)
		hasTurnFn = a.builtinHost.StartTurn != nil || a.turns != nil
	}) {
		return "", "", cmp.Or(ctx.Err(), capext.ErrScheduledHostUnavailable)
	}
	if modelErr != nil && (hasTurnFn || errors.Is(modelErr, errScheduledBoundEngineMissing)) {
		return "", "", modelErr
	}
	harnessID := scheduledModelHarnessID(model)
	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: projectID, CWD: cwd, Title: task.Name, TitleEdited: true, Model: model.Id, HarnessID: harnessID,
	})
	if err != nil {
		return "", "", fmt.Errorf("create scheduled session: %w", err)
	}
	if a.RT.Collab != nil && a.RT.Collab.Causes() != nil {
		a.RT.Collab.Causes().SetCause(sum.ID, delivery.TurnCause{By: delivery.CauseRuntime, SourceID: task.ID, PluginID: capext.ScheduledPluginID})
	}
	if a.scheduledSched != nil {
		if _, recErr := a.scheduledSched.RecordRunStarted(task.ID, sum.ID, harnessID); recErr != nil {
			logCollabErr("scheduled rollback delete", sum.ID, store.Delete(context.WithoutCancel(ctx), sum.ID))
			return "", "", fmt.Errorf("record scheduled run start: %w", recErr)
		}
	}
	rollback := func() {
		logCollabErr("scheduled rollback delete", sum.ID, store.Delete(context.WithoutCancel(ctx), sum.ID))
		if a.scheduledSched != nil {
			if _, err := a.scheduledSched.OnSessionDeleted(sum.ID); err != nil {
				logCollabErr("scheduled rollback clear ref", sum.ID, err)
			}
		}
	}
	var startErr error
	if !a.RT.CallUI(ctx, func() {
		if ctx.Err() != nil {
			startErr = ctx.Err()
			return
		}
		if a.Views == nil {
			a.Views = map[string]*state.SessionView{}
		}
		view := a.Views[sum.ID]
		if view == nil {
			view = &state.SessionView{Id: sum.ID, GroupExpanded: map[string]bool{}, QnavHovered: -1}
			a.Views[sum.ID] = view
		}
		if idx := slices.IndexFunc(a.Sessions, func(s session.Summary) bool { return s.ID == sum.ID }); idx >= 0 {
			a.Sessions[idx] = sum
		} else {
			a.Sessions = append([]session.Summary{sum}, a.Sessions...)
		}
		startFn := a.builtinHost.StartTurn
		if startFn == nil && a.turns != nil {
			startFn = a.turns.StartTurn
		}
		if startFn != nil {
			startFn(view, task.Prompt, nil, false, model)
		}
	}) || startErr != nil {
		rollback()
		return "", "", cmp.Or(startErr, ctx.Err(), capext.ErrScheduledHostUnavailable)
	}
	return sum.ID, harnessID, nil
}

func (h *shellScheduledTurnHost) OnTasksChanged() {
	if h != nil && h.app != nil && h.app.RT != nil {
		a := h.app
		a.RT.Dispatch(func() { a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar) })
	}
}

type shellScheduledNotifier struct{ app *app }

var _ stateplugins.NotificationContributor = (*shellScheduledNotifier)(nil)

func (n *shellScheduledNotifier) NotificationItems(m locales.Messages) []stateplugins.NotificationItem {
	if n == nil || n.app == nil || n.app.scheduledSched == nil || !n.app.scheduledEnabled.Load() {
		return nil
	}
	unseen := n.app.scheduledSched.UnseenFailures()
	if len(unseen) == 0 {
		return nil
	}
	a, statusText := n.app, m.NotifyStatusFailed()
	items := make([]stateplugins.NotificationItem, 0, len(unseen))
	for _, item := range unseen {
		task := item
		items = append(items, stateplugins.NotificationItem{
			ID: "scheduled-fail-" + task.ID, SessionID: task.LastSessionID, Title: task.Name, Status: statusText,
			Color: theme.Peek().Danger, Unread: true, Priority: 1,
			OnClick: func() {
				if _, err := a.scheduledSched.SaveTask(pluginapi.ScheduledTaskSaveRequest{Task: pluginapi.ScheduledTask{ID: task.ID}, MarkSeen: true}); err != nil {
					logCollabErr("scheduled notify mark seen", task.ID, err)
				}
				a.MainWindow().NotifyOpen = false
				if targetSID := strings.TrimSpace(task.LastSessionID); targetSID != "" {
					a.sessions.OpenSession(targetSID)
				} else {
					a.CloseSettings()
					a.MainWindow().CmdK.Open = false
					a.MainWindow().CloseTransientPopovers()
					shellbuiltin.OpenRailPage(&a.App, scheduledRailPageKey)
				}
				a.notifyAndSyncScheduled(a.pluginRT.Load())
			},
		})
	}
	return items
}

func pluginCatalogEntry(pluginRT *pluginruntime.Runtime, pluginID string) (pluginruntime.ExternalPluginEntry, bool) {
	if pluginRT == nil || pluginID == "" {
		return pluginruntime.ExternalPluginEntry{}, false
	}
	for _, e := range pluginRT.CatalogSnapshot() {
		if e.ID == pluginID {
			return e, true
		}
	}
	return pluginruntime.ExternalPluginEntry{}, false
}
