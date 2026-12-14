// wire_collab_worktree.go 集中装配宿主受管工作树协调器、持久化定时任务单飞调度器、
// 纯契约插件注册、V01–V03 原生视图绑定、会话生命周期同步与定时任务失败通知聚合（零互斥锁）。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	viewscheduled "plume/internal/app/state/extensions/views/scheduled"
	viewworktree "plume/internal/app/state/extensions/views/vcs/worktree"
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
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

const (
	scheduledRailPageKey    = "ext:" + scheduledplugin.PluginID + ":" + scheduledplugin.RailPageID
	worktreeProbeRefreshTTL = 10 * time.Second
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
	logCollabErr("worktree coordinator reload", "", a.worktreeCoord.ReloadFromStore())
	enabled := a.Prefs.PluginEnabled(capext.ScheduledPluginID, true)
	a.scheduledEnabled.Store(enabled)
	sched, err := capext.NewScheduledTaskScheduler(a.DataDir, &shellScheduledTurnHost{app: a}, capext.ScheduledSchedulerOptions{})
	if err != nil {
		logCollabErr("scheduled task scheduler init", "", err)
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
	schedManifest, schedRun := scheduledplugin.ContractSpec(pluginapi.Identity{ID: scheduledplugin.PluginID, Version: scheduledplugin.DefaultVersion})
	return errors.Join(
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: wtManifest, RunStream: wtRun}),
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: schedManifest, RunStream: schedRun}),
	)
}

func (a *app) registerWorktreeScheduledNativeViews(mgr *pluginui.Manager) error {
	if a == nil || mgr == nil {
		return pluginui.ErrManagerClosed
	}
	deps := viewworktree.Deps{
		Reveal: a.revealWorktreeSession, ApplyDiffComments: a.applyWorktreeDiffComments,
		PickRootDir: a.pickWorktreeRootDir, ArchiveSession: a.archiveWorktreeSession,
	}
	chipKey := pluginui.NativeViewKey{PluginID: vcsworktree.PluginID, Slot: pluginapi.UISlotComposerChip, SlotID: vcsworktree.ComposerChipSlotID}
	setKey := pluginui.NativeViewKey{PluginID: vcsworktree.PluginID, Slot: pluginapi.UISlotNativeSettings, SlotID: vcsworktree.SettingsSlotID}
	pageKey := pluginui.NativeViewKey{PluginID: scheduledplugin.PluginID, Slot: pluginapi.UISlotPage, SlotID: scheduledplugin.RailPageID}
	return errors.Join(
		mgr.RegisterNativeView(chipKey, func(v pluginsurface.View) { viewworktree.BuildChip(v, deps) }),
		mgr.RegisterNativeView(setKey, func(v pluginsurface.View) { viewworktree.BuildSettings(v, deps) }),
		mgr.RegisterNativeView(pageKey, viewscheduled.BuildPage),
	)
}

func (a *app) revealWorktreeSession(sessionID string) error {
	if a == nil {
		return errors.New("worktree unavailable")
	}
	rec, ok := lookupWorktreeRecord(a.worktreeCoord, strings.TrimSpace(sessionID))
	if !ok {
		return errors.New("managed worktree not found")
	}
	target := cmp.Or(strings.TrimSpace(rec.CWD), strings.TrimSpace(rec.Root))
	if target == "" {
		return errors.New("worktree directory unavailable")
	}
	if info, err := os.Stat(target); err != nil {
		return err
	} else if !info.IsDir() {
		return errors.New("worktree path is not a directory")
	}
	if a.Host.RevealPathFn != nil {
		a.Host.RevealPathFn(target)
		return nil
	}
	mygo.Shell.ShowItemInFolder(target)
	return nil
}

func (a *app) applyWorktreeDiffComments(sessionID, text string) error {
	sid, body := strings.TrimSpace(sessionID), strings.TrimSpace(text)
	if sid == "" || body == "" {
		return errors.New("sessionId and prompt are required")
	}
	if _, ok := a.FindSession(sid); !ok && a.Views[sid] == nil {
		return errors.New("target session not found")
	}
	a.sendDiffCommentsToSession(sid, body, false)
	return nil
}

func (a *app) pickWorktreeRootDir(done func(string, error)) {
	if done == nil {
		return
	}
	dlg, rt := a.Host.OpenDirDialog, a.RT
	if dlg == nil {
		done("", errors.New("directory dialog unavailable"))
		return
	}
	opts := mygo.OpenDialogOptions{Title: locales.WtSettingsRootChoose(), Directory: true}
	open := func() (string, error) {
		paths, err := dlg(opts)
		if len(paths) == 0 {
			return "", err
		}
		return strings.TrimSpace(paths[0]), err
	}
	if rt == nil || !rt.HasDispatch() {
		done(open())
		return
	}
	// 系统目录选择框在后台阻塞，不访问 *state.App，结果切回 UI 线程回调。
	rt.Spawn(func() {
		picked, err := open()
		rt.Dispatch(func() { done(picked, err) })
	})
}

func (a *app) archiveWorktreeSession(sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	sum, ok := a.FindSession(sid)
	if sid == "" || !ok {
		return errors.New("target session not found")
	}
	if !sum.Archived {
		sidebarsess.SetSessionArchived(&a.App, &a.sidebar.sessions, sid, true)
	}
	return nil
}

func lookupWorktreeRecord(coord *wt.Coordinator, sid string) (wt.SessionRecord, bool) {
	if coord == nil || sid == "" {
		return wt.SessionRecord{}, false
	}
	if snap, ok := coord.SnapshotOf(sid); ok {
		return snap.Record, true
	}
	if eng := coord.Engine(); eng != nil {
		if rec, ok, err := eng.Store().GetSession(sid); err == nil && ok {
			return rec, true
		}
	}
	return wt.SessionRecord{}, false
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
				a.RT.Dispatch(func() {
					if sid := strings.TrimSpace(sessionID); sid != "" {
						a.onWorktreeCWDChanged(sid, "", a.SessionCWD(sid))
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

func activeSessionSet(list []session.Summary) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, sum := range list {
		if !sum.Archived && sum.ID != "" {
			out[sum.ID] = true
		}
	}
	return out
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
	return activeSessionSet(list), true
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
	_ = a.RT.CallUI(ctx, func() { out = activeSessionSet(a.Sessions) })
	return out
}

func (a *app) attachCollabWorktreeRuntime(pluginRT *pluginruntime.Runtime) func() {
	if a != nil && a.RT != nil {
		a.syncScheduledSchedulerState(pluginRT)
	}
	return func() {}
}

func (a *app) onCollabWorktreePluginDisabled(pluginID string) {
	if a != nil && strings.TrimSpace(pluginID) == capext.ScheduledPluginID {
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
	if enabled && a.RT != nil {
		a.scheduledSched.Start(a.RT.LifeCtx)
	} else if !enabled {
		a.scheduledSched.Stop()
	}
	if a.RT != nil {
		a.RT.Dispatch(func() {
			if !enabled && a.MainWindow().ActivePluginRailPage == scheduledRailPageKey {
				a.LeavePluginRailPage()
			}
			a.Signals.Notify(kit.DomainPlugins, kit.DomainSidebar, kit.DomainOverlays)
		})
	}
}

func (a *app) probeWorktreeAsync(op, sid string) {
	coord := a.worktreeCoord
	a.spawnWorktreeOp(5*time.Second, func(ctx context.Context, rt *state.Runtime) {
		_, _, err := coord.ProbeAndCache(ctx, sid)
		logCollabErr(op, sid, err)
		rt.Dispatch(func() { a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays) })
	})
}

func (a *app) onCollabWorktreeTurnFinished(pluginRT *pluginruntime.Runtime, sid, outcome string) {
	if a == nil || a.RT == nil || sid == "" {
		return
	}
	a.scheduledRunning.Delete(sid)
	if a.worktreeCoord != nil && a.worktreeCoord.HasActiveWorktree(sid) {
		a.probeWorktreeAsync("worktree turn probe", sid)
	}
	if a.scheduledSched == nil {
		return
	}
	out := strings.ToLower(strings.TrimSpace(outcome))
	failed, errMsg := out == "failed" || out == "error", ""
	if failed {
		errMsg = cmp.Or(strings.TrimSpace(outcome), "failed")
		if a.Views != nil && a.Views[sid] != nil {
			for _, m := range slices.Backward(a.Views[sid].Messages) {
				if m != nil && strings.TrimSpace(m.Failed) != "" {
					errMsg = strings.TrimSpace(m.Failed)
					break
				}
			}
		}
	}
	if _, matched, err := a.scheduledSched.OnTurnFinished(sid, failed, errMsg); err != nil {
		logCollabErr("scheduled turn finished", sid, err)
	} else if matched {
		a.notifyAndSyncScheduled(pluginRT)
	}
}

func (a *app) onCollabWorktreeSessionOpened(pluginRT *pluginruntime.Runtime, sid string) {
	if a == nil || a.RT == nil || sid == "" {
		return
	}
	if coord := a.worktreeCoord; coord != nil && coord.HasActiveWorktree(sid) && coord.NeedsProbeRefresh(sid, worktreeProbeRefreshTTL) {
		a.probeWorktreeAsync("worktree open probe", sid)
	}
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

func (a *app) onCollabWorktreeSessionDeleted(pluginRT *pluginruntime.Runtime, sid string) {
	if a == nil || a.RT == nil || sid == "" {
		return
	}
	if coord := a.worktreeCoord; coord != nil {
		a.spawnWorktreeOp(15*time.Second, func(ctx context.Context, rt *state.Runtime) {
			if _, ok := lookupWorktreeRecord(coord, sid); !ok {
				return
			}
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

func (a *app) handleWorktreeSessionArchived(sid, projectID, cwd string, archived bool) {
	coord := a.worktreeCoord
	if coord == nil || a.RT == nil || sid == "" {
		return
	}
	store := a.RT.Data.Store
	if archived {
		a.spawnWorktreeOp(15*time.Second, func(ctx context.Context, rt *state.Runtime) {
			_, err := coord.DetachOnArchive(ctx, sid)
			logCollabErr("worktree archive detach", sid, err)
			if activeIDs, ok := collectActiveSessionIDsFromStore(ctx, store); ok {
				_, err = coord.AutoClean(ctx, activeIDs, false)
				logCollabErr("worktree auto clean", sid, err)
			}
			rt.Dispatch(func() { a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays) })
		})
		return
	}
	projID, fallbackCWD := strings.TrimSpace(projectID), strings.TrimSpace(cwd)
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
		logCollabErr("worktree unarchive restore", sid, err)
		var updated session.Summary
		var hasUpdated bool
		var targetProj, newCWD string
		if (res.Restored || res.FellBack) && strings.TrimSpace(res.CWD) != "" {
			targetProj = cmp.Or(projID, strings.TrimSpace(res.Record.Project))
			newCWD = strings.TrimSpace(res.CWD)
			updated, hasUpdated = sessionops.PersistTurnWorkspaceCWD(context.WithoutCancel(ctx), store, sid, targetProj, newCWD)
		}
		rt.Dispatch(func() {
			if hasUpdated {
				sidebarsess.ReplaceSessionSummary(&a.App, updated)
			}
			if newCWD != "" {
				a.onWorktreeCWDChanged(sid, targetProj, newCWD)
			}
			a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
		})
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
	if sid != "" && a.CurrentID == sid {
		sidebarproj.OnWorkspaceChanged(&a.App, &a.sidebar.projects)
	}
}

func (a *app) notifyAndSyncScheduled(pluginRT *pluginruntime.Runtime) {
	a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
	if entry, ok := pluginCatalogEntry(pluginRT, capext.ScheduledPluginID); ok && entry.Phase == "ready" {
		a.spawnWorktreeOp(5*time.Second, func(ctx context.Context, _ *state.Runtime) {
			// 通过静态 slot.invoke(refresh) 同步声明式提醒与角标，不再借重复 MountUI 刷新（D38）。
			_, err := pluginRT.InvokeUIRPC(ctx, capext.ScheduledPluginID, "", 0, pluginapi.UIRPCRequest{
				SurfaceID: scheduledplugin.AlertSlotID, Method: "slot.invoke",
				Args: json.RawMessage(`{"slotId":"alert","slotKind":"composer_above","actionId":"refresh"}`),
			})
			logCollabErr("scheduled alert sync", capext.ScheduledPluginID, err)
		})
	}
	if a.pluginUIMgr != nil {
		for _, surf := range a.pluginUIMgr.ActiveNativeSurfaces(scheduledplugin.PluginID) {
			if surf.Slot == pluginapi.UISlotPage && surf.SlotID == scheduledplugin.RailPageID {
				a.pluginUIMgr.DispatchHostNativeViewEvent(surf.SurfaceID, surf.SlotID, "scheduled.changed", json.RawMessage(`{}`))
			}
		}
	}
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
	var projectID, cwd string
	var model state.ComposerModel
	var modelErr error
	var hasLastSum, hasTurnFn bool
	if lastSID := strings.TrimSpace(task.LastSessionID); lastSID != "" {
		if got, err := store.Get(ctx, lastSID); err == nil {
			lastSum, hasLastSum = got, true
		}
	}
	if !a.RT.CallUI(ctx, func() {
		projectID, cwd = resolveScheduledTaskWorkspace(&a.App, task.ProjectID, task.CWD)
		if !hasLastSum && strings.TrimSpace(task.LastSessionID) != "" {
			lastSum, hasLastSum = a.FindSession(task.LastSessionID)
		}
		model, modelErr = resolveScheduledModelForTask(&a.App, task, lastSum, hasLastSum)
		hasTurnFn = a.startTurnFn != nil || a.turns != nil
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
	rollback := func() {
		logCollabErr("scheduled rollback delete", sum.ID, store.Delete(context.WithoutCancel(ctx), sum.ID))
		if a.scheduledSched != nil {
			_, err := a.scheduledSched.OnSessionDeleted(sum.ID)
			logCollabErr("scheduled rollback clear ref", sum.ID, err)
		}
	}
	if a.scheduledSched != nil {
		if _, recErr := a.scheduledSched.RecordRunStarted(task.ID, sum.ID, harnessID); recErr != nil {
			rollback()
			return "", "", fmt.Errorf("record scheduled run start: %w", recErr)
		}
	}
	var startErr error
	if !a.RT.CallUI(ctx, func() {
		if startErr = ctx.Err(); startErr != nil {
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
		a.startTurn(view, task.Prompt, nil, false, model)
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

func (a *app) scheduledNotificationItems(m locales.Messages) []stateplugins.NotificationItem {
	if a == nil || a.scheduledSched == nil || !a.scheduledEnabled.Load() {
		return nil
	}
	unseen := a.scheduledSched.UnseenFailures()
	if len(unseen) == 0 {
		return nil
	}
	items := make([]stateplugins.NotificationItem, 0, len(unseen))
	for _, task := range unseen {
		items = append(items, stateplugins.NotificationItem{
			ID: "scheduled-fail-" + task.ID, SessionID: task.LastSessionID, Title: task.Name, Status: m.NotifyStatusFailed(),
			Color: theme.Peek().Danger, Unread: true, Priority: 1,
			OnClick: func() {
				_, err := a.scheduledSched.SaveTask(pluginapi.ScheduledTaskSaveRequest{Task: pluginapi.ScheduledTask{ID: task.ID}, MarkSeen: true})
				logCollabErr("scheduled notify mark seen", task.ID, err)
				a.MainWindow().NotifyOpen = false
				if targetSID := strings.TrimSpace(task.LastSessionID); targetSID != "" {
					a.sessions.OpenSession(targetSID)
				} else {
					a.CloseSettings()
					a.MainWindow().CmdK.Open = false
					a.MainWindow().CloseTransientPopovers()
					a.openRailPage(scheduledRailPageKey)
				}
				a.notifyAndSyncScheduled(a.pluginRT.Load())
			},
		})
	}
	return items
}

func pluginCatalogEntry(pluginRT *pluginruntime.Runtime, pluginID string) (pluginruntime.PluginEntry, bool) {
	if pluginRT == nil || pluginID == "" {
		return pluginruntime.PluginEntry{}, false
	}
	for _, e := range pluginRT.CatalogSnapshot() {
		if e.ID == pluginID {
			return e, true
		}
	}
	return pluginruntime.PluginEntry{}, false
}
