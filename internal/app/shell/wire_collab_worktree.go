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

const scheduledRailPageKey = "ext:" + scheduledplugin.PluginID + ":" + scheduledplugin.RailPageID
const worktreeProbeRefreshTTL = 10 * time.Second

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
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
		coord, store := a.worktreeCoord, a.RT.Data.Store
		a.spawnWorktreeOp(20*time.Second, func(ctx context.Context, rt *state.Runtime) {
			changed, err := capext.StartupMaintainWorktrees(ctx, coord, store)
			logCollabErr("worktree startup maintain", "", err)
			if changed {
				rt.Dispatch(func() {
					a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays, kit.DomainSettings, kit.DomainPlugins)
				})
			}
		})
	}
	enabled := a.Prefs.PluginEnabled(capext.ScheduledPluginID, true)
	a.scheduledEnabled.Store(enabled)
	schedOpts := capext.ScheduledSchedulerOptions{CaptureNewTaskEnv: a.captureScheduledNewTaskEnv, InspectTaskSessions: a.inspectScheduledTaskSessions}
	sched, err := capext.NewScheduledTaskScheduler(a.DataDir, &shellScheduledTurnHost{app: a}, schedOpts)
	if err != nil {
		logCollabErr("scheduled task scheduler init", "", err)
		return
	}
	a.scheduledSched = sched
	if enabled && a.RT != nil {
		a.scheduledSched.Start(a.RT.LifeCtx)
	}
}

func (a *app) captureScheduledNewTaskEnv() (projectID, cwd, agentID string) {
	if a == nil || a.RT == nil {
		return "", "", ""
	}
	ctx, cancel := context.WithTimeout(cmp.Or(a.RT.LifeCtx, context.Background()), 2*time.Second)
	defer cancel()
	_ = a.RT.CallUI(ctx, func() {
		sid := a.ActiveSessionID()
		if proj := a.ProjectForSession(sid); proj != nil {
			projectID, cwd = proj.ID, proj.Path
		} else if sid != "" {
			cwd = strings.TrimSpace(a.SessionCWD(sid))
		}
		if active, ok := a.ActiveModel(); ok {
			agentID = scheduledModelHarnessID(active)
		}
	})
	return projectID, cwd, agentID
}

func (a *app) closeCollabWorktreeServices() {
	if a != nil && a.scheduledSched != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		a.scheduledSched.StopContext(ctx)
	}
}

func registerCollabWorktreeContractPlugins(rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	wtM, wtRun := vcsworktree.ContractSpec(pluginapi.Identity{ID: vcsworktree.PluginID, Version: vcsworktree.DefaultVersion})
	scM, scRun := scheduledplugin.ContractSpec(pluginapi.Identity{ID: scheduledplugin.PluginID, Version: scheduledplugin.DefaultVersion})
	return errors.Join(
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: wtM, RunStream: wtRun}),
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: scM, RunStream: scRun}),
	)
}

func (a *app) registerWorktreeScheduledNativeViews(mgr *pluginui.Manager) error {
	if a == nil || mgr == nil {
		return pluginui.ErrManagerClosed
	}
	deps := viewworktree.Deps{
		Reveal:            func(sid string) error { return a.revealWorktreePath(sid, false) },
		RevealRoot:        func(sid string) error { return a.revealWorktreePath(sid, true) },
		NotifyError:       a.pushErrorToast,
		UIFontSize:        func() float32 { return cmp.Or(a.SettingsSignals().FontSize.Get(), a.Prefs.FontSizeValue()) },
		ApplyDiffComments: a.applyWorktreeDiffComments, PickRootDir: a.pickWorktreeRootDir, ArchiveSession: a.archiveWorktreeSession,
	}
	wtChip := pluginui.NativeViewKey{PluginID: vcsworktree.PluginID, Slot: pluginapi.UISlotComposerChip, SlotID: vcsworktree.ComposerChipSlotID}
	wtSet := pluginui.NativeViewKey{PluginID: vcsworktree.PluginID, Slot: pluginapi.UISlotNativeSettings, SlotID: vcsworktree.SettingsSlotID}
	scPage := pluginui.NativeViewKey{PluginID: scheduledplugin.PluginID, Slot: pluginapi.UISlotPage, SlotID: scheduledplugin.RailPageID}
	buildChip := func(v pluginsurface.View) { viewworktree.BuildChip(v, deps) }
	buildSet := func(v pluginsurface.View) { viewworktree.BuildSettings(v, deps) }
	return errors.Join(mgr.RegisterNativeView(wtChip, buildChip), mgr.RegisterNativeView(wtSet, buildSet), mgr.RegisterNativeView(scPage, viewscheduled.BuildPage))
}

func (a *app) revealWorktreePath(sessionID string, preferRoot bool) error {
	if a == nil {
		return errors.New("worktree unavailable")
	}
	rec, ok := capext.LookupWorktreeRecord(a.worktreeCoord, strings.TrimSpace(sessionID))
	if !ok {
		return errors.New("managed worktree not found")
	}
	target := cmp.Or(strings.TrimSpace(rec.CWD), strings.TrimSpace(rec.Root))
	if preferRoot {
		target = cmp.Or(strings.TrimSpace(rec.Root), strings.TrimSpace(rec.CWD))
	}
	if info, err := os.Stat(target); target == "" {
		return errors.New("worktree directory unavailable")
	} else if err != nil {
		return err
	} else if !info.IsDir() {
		return errors.New("worktree path is not a directory")
	}
	if a.Host.RevealPathFn != nil {
		a.Host.RevealPathFn(target)
	} else {
		mygo.Shell.ShowItemInFolder(target)
	}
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
	open := func() (string, error) {
		paths, err := dlg(mygo.OpenDialogOptions{Title: locales.WtSettingsRootChoose(), Directory: true})
		if len(paths) == 0 {
			return "", err
		}
		return strings.TrimSpace(paths[0]), err
	}
	if rt == nil || !rt.HasDispatch() {
		done(open())
	} else {
		// 系统目录选择框在后台阻塞，不访问 *state.App，结果切回 UI 线程回调。
		rt.Spawn(func() {
			picked, err := open()
			rt.Dispatch(func() { done(picked, err) })
		})
	}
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

func (a *app) bindCollabWorktreeCapextDeps(deps *capext.Deps, store *session.Store) {
	if a == nil || deps == nil {
		return
	}
	if a.worktreeCoord != nil {
		deps.WorktreeOps = capext.NewCoordinatorWorktreeOps(a.worktreeCoord, capext.CoordinatorWorktreeHooks{
			Store: store, ActiveSessionIDs: a.activeSessionIDsForWorktree,
			IsSessionRunning: func(ctx context.Context, sid string) bool {
				// 因为 UI 查询失败时无法证实空闲，所以 fail-closed 返回 true 拦截危险工作树操作。
				var running bool
				return sid != "" && (a.RT == nil || !a.RT.CallUI(ctx, func() { running = a.IsRunning(sid) }) || running)
			},
			IsSessionArchived: func(ctx context.Context, sid string) bool {
				var archived bool
				return sid != "" && a.RT != nil && a.RT.CallUI(ctx, func() {
					if sum, ok := a.FindSession(sid); ok {
						archived = sum.Archived
					}
				}) && archived
			},
			ProjectNames: func(ctx context.Context) map[string]string {
				out := map[string]string{}
				if a.RT != nil {
					_ = a.RT.CallUI(ctx, func() {
						for _, p := range a.Projects {
							if p.ID != "" {
								out[p.ID] = p.Name
							}
						}
					})
				}
				return out
			},
			OnChanged: func(_ context.Context, sessionID string) {
				if a.RT != nil {
					a.RT.Dispatch(func() {
						if sid := strings.TrimSpace(sessionID); sid != "" {
							a.onWorktreeCWDChanged(sid, "", a.SessionCWD(sid))
						}
						a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays, kit.DomainSettings, kit.DomainPlugins)
					})
				}
			},
		})
	}
	if a.scheduledSched != nil {
		deps.ScheduledOps = a.scheduledSched
	}
}

func (a *app) activeSessionIDsForWorktree(ctx context.Context) map[string]bool {
	if a == nil || a.RT == nil {
		return map[string]bool{}
	}
	if a.RT.Data != nil && a.RT.Data.Store != nil {
		if _, out, err := capext.CollectWorktreeSessionSets(ctx, a.RT.Data.Store); err == nil {
			return out
		}
	}
	out := map[string]bool{}
	_ = a.RT.CallUI(ctx, func() {
		for _, sum := range a.Sessions {
			if !sum.Archived && sum.ID != "" {
				out[sum.ID] = true
			}
		}
	})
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
	if a != nil {
		enabled := a.scheduledEnabled.Load()
		if entry, ok := pluginCatalogEntry(pluginRT, capext.ScheduledPluginID); ok {
			enabled = entry.Status == "enabled"
		}
		a.applyScheduledEnabledState(enabled)
	}
}

func (a *app) applyScheduledEnabledState(enabled bool) {
	prev := a.scheduledEnabled.Swap(enabled)
	if a.scheduledSched == nil || (prev == enabled && a.scheduledSched.IsRunning() == enabled) {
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
	a.spawnWorktreeOp(5*time.Second, func(ctx context.Context, rt *state.Runtime) {
		_, _, err := a.worktreeCoord.ProbeAndCache(ctx, sid)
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
	failed, errMsg := out == "failed" || out == "error" || out == "max_turns" || out == "stalled", ""
	if failed {
		errMsg = cmp.Or(strings.TrimSpace(outcome), "failed")
		if view := a.Views[sid]; view != nil {
			for _, m := range slices.Backward(view.Messages) {
				if m != nil && strings.TrimSpace(m.Failed) != "" {
					errMsg = strings.TrimSpace(m.Failed)
					break
				}
			}
		}
	}
	_, matched, err := a.scheduledSched.OnTurnFinished(sid, failed, errMsg)
	logCollabErr("scheduled turn finished", sid, err)
	if matched {
		a.notifyAndSyncScheduled(pluginRT, "")
	}
}

func (a *app) onCollabWorktreeSessionOpened(_ *pluginruntime.Runtime, sid string) {
	if a == nil || a.RT == nil || sid == "" {
		return
	}
	if coord := a.worktreeCoord; coord != nil && coord.HasActiveWorktree(sid) && coord.NeedsProbeRefresh(sid, worktreeProbeRefreshTTL) {
		a.probeWorktreeAsync("worktree open probe", sid)
	}
	if a.scheduledSched != nil {
		marked := false
		for _, task := range a.scheduledSched.UnseenFailures() {
			if strings.TrimSpace(task.LastSessionID) == sid {
				_, err := a.scheduledSched.SaveTask(pluginapi.ScheduledTaskSaveRequest{Task: pluginapi.ScheduledTask{ID: task.ID}, MarkSeen: true})
				logCollabErr("scheduled open mark seen", task.ID, err)
				marked = marked || err == nil
			}
		}
		if marked {
			a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
		}
	}
}

func (a *app) onCollabWorktreeSessionDeleted(pluginRT *pluginruntime.Runtime, sid string) {
	if a == nil || a.RT == nil || sid == "" {
		return
	}
	if coord := a.worktreeCoord; coord != nil {
		a.spawnWorktreeOp(15*time.Second, func(ctx context.Context, rt *state.Runtime) {
			if _, ok := capext.LookupWorktreeRecord(coord, sid); ok {
				logCollabErr("worktree delete cleanup", sid, coord.RemoveOnDelete(ctx, sid))
				rt.Dispatch(func() { a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays) })
			}
		})
	}
	if a.scheduledSched != nil {
		count, err := a.scheduledSched.OnSessionDeleted(sid)
		logCollabErr("scheduled session deleted", sid, err)
		if count > 0 {
			a.notifyAndSyncScheduled(pluginRT, "")
		}
	}
}

func (a *app) spawnWorktreeOp(timeout time.Duration, fn func(ctx context.Context, rt *state.Runtime)) {
	if a != nil && a.RT != nil {
		rt := a.RT
		rt.Spawn(func() {
			ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), timeout)
			defer cancel()
			fn(ctx, rt)
		})
	}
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
			if _, activeIDs, err := capext.CollectWorktreeSessionSets(ctx, store); err == nil {
				_, err = coord.AutoClean(ctx, activeIDs, false)
				logCollabErr("worktree auto clean", sid, err)
			}
			rt.Dispatch(func() { a.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays) })
		})
		return
	}
	projID, fallbackCWD := strings.TrimSpace(projectID), strings.TrimSpace(cwd)
	projRoot, runInitFn := "", a.turns.RunWorktreeInit
	if proj, _ := a.FindProject(projID); proj != nil {
		projRoot = proj.Path
	}
	a.spawnWorktreeOp(20*time.Second, func(ctx context.Context, rt *state.Runtime) {
		var runInit wt.WorktreeInitFunc
		if runInitFn != nil {
			runInit = func(initCtx context.Context, wtPath, root string) error {
				_, err := runInitFn(initCtx, corescripts.WorktreeInitRequest{SessionID: sid, ProjectID: projID, ProjectRoot: root, WorktreePath: wtPath})
				return err
			}
		}
		res, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{SessionID: sid, ProjectID: projID, ProjectRoot: projRoot, FallbackCWD: fallbackCWD, RunInit: runInit})
		logCollabErr("worktree unarchive restore", sid, err)
		updated, hasUpdated, targetProj, newCWD := session.Summary{}, false, "", ""
		if (res.Restored || res.FellBack) && strings.TrimSpace(res.CWD) != "" {
			targetProj, newCWD = cmp.Or(projID, strings.TrimSpace(res.Record.Project)), strings.TrimSpace(res.CWD)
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
	if rec, ok := capext.LookupWorktreeRecord(a.worktreeCoord, sid); ok {
		if repoRoot := strings.TrimSpace(rec.RepoRoot); repoRoot != "" && repoRoot != cwd {
			sidebarproj.RefreshGitStatusFor(&a.App, repoRoot, true)
		}
	}
	if sid != "" && a.CurrentID == sid {
		sidebarproj.OnWorkspaceChanged(&a.App, &a.sidebar.projects)
	}
}

func (a *app) notifyAndSyncScheduled(pluginRT *pluginruntime.Runtime, focusTaskID string) {
	a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
	actionID, payload := "refresh", json.RawMessage(`{}`)
	if fid := strings.TrimSpace(focusTaskID); fid != "" {
		actionID, payload = "focus", json.RawMessage(fmt.Sprintf(`{"focusTaskId":%q}`, fid))
	}
	if entry, ok := pluginCatalogEntry(pluginRT, capext.ScheduledPluginID); ok && entry.Status == "enabled" && (entry.Phase == "ready" || actionID == "focus") {
		args, _ := json.Marshal(map[string]any{"slotId": "alert", "slotKind": "composer_above", "actionId": actionID, "payload": json.RawMessage(payload)})
		a.spawnWorktreeOp(5*time.Second, func(ctx context.Context, _ *state.Runtime) {
			// 通过静态 slot.invoke(refresh/focus) 同步声明式提醒与聚焦目标，不再借重复 MountUI 刷新（D38）。
			_, err := pluginRT.InvokeUIRPC(ctx, capext.ScheduledPluginID, "", 0, pluginapi.UIRPCRequest{SurfaceID: scheduledplugin.AlertSlotID, Method: "slot.invoke", Args: args})
			logCollabErr("scheduled alert sync", capext.ScheduledPluginID, err)
		})
	}
	if a.pluginUIMgr != nil {
		for _, surf := range a.pluginUIMgr.ActiveNativeSurfaces(scheduledplugin.PluginID) {
			if surf.Slot == pluginapi.UISlotPage && surf.SlotID == scheduledplugin.RailPageID {
				a.pluginUIMgr.DispatchHostNativeViewEvent(surf.SurfaceID, surf.SlotID, "scheduled.changed", payload)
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
	var running, waiting bool
	return h.app.RT.CallUI(ctx, func() { running, waiting = h.app.scheduledSessionLiveStateOnUI(sid) }) && (running || waiting)
}

func (h *shellScheduledTurnHost) LaunchScheduledTask(ctx context.Context, task pluginapi.ScheduledTask) (string, string, error) {
	if h == nil || h.app == nil || h.app.RT == nil || h.app.RT.Data == nil || h.app.RT.Data.Store == nil {
		return "", "", capext.ErrScheduledHostUnavailable
	}
	a, store, ctx := h.app, h.app.RT.Data.Store, cmp.Or(ctx, context.Background())
	lastSum, hasLastSum, hasTurnFn := session.Summary{}, false, false
	projectID, cwd, model, modelErr := "", "", state.ComposerModel{}, error(nil)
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
	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: projectID, CWD: cwd, Title: task.Name, TitleEdited: true, Model: model.Id, HarnessID: harnessID})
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
		if a.Views[sum.ID] == nil {
			a.Views[sum.ID] = &state.SessionView{Id: sum.ID, GroupExpanded: map[string]bool{}, QnavHovered: -1}
		}
		if idx := slices.IndexFunc(a.Sessions, func(s session.Summary) bool { return s.ID == sum.ID }); idx >= 0 {
			a.Sessions[idx] = sum
		} else {
			a.Sessions = append([]session.Summary{sum}, a.Sessions...)
		}
		a.startTurn(a.Views[sum.ID], task.Prompt, nil, false, model)
	}) || startErr != nil {
		rollback()
		return "", "", cmp.Or(startErr, ctx.Err(), capext.ErrScheduledHostUnavailable)
	}
	return sum.ID, harnessID, nil
}

func (h *shellScheduledTurnHost) OnTasksChanged() {
	if h != nil && h.app != nil && h.app.RT != nil {
		h.app.RT.Dispatch(func() { h.app.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar) })
	}
}

func (a *app) scheduledNotificationItems(m locales.Messages) []stateplugins.NotificationItem {
	if a == nil || a.scheduledSched == nil || !a.scheduledEnabled.Load() {
		return nil
	}
	unseen := a.scheduledSched.UnseenFailures()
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
					a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
				} else {
					a.CloseSettings()
					a.MainWindow().CmdK.Open = false
					a.MainWindow().CloseTransientPopovers()
					a.openRailPage(scheduledRailPageKey)
					a.notifyAndSyncScheduled(a.pluginRT.Load(), task.ID)
				}
			},
		})
	}
	return items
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
