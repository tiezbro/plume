// worktree_archive.go 负责宿主受管工作树初始化、能力钩子、探测、异步归档/恢复世代控制与有效目标目录刷新（零互斥锁）。
// 核心入口为 InitWorktree、WorktreeOps、HandleWorktreeArchive、OnWorktreeCWDChanged 与 OnWorktreeSessionDeleted。
package sessionctl

import (
	"cmp"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
	"plume/internal/plugin/runtime/capext"
)

const worktreeProbeRefreshTTL = 10 * time.Second

func reportWorktreeErrWith(onErr func(op, sessionID string, err error), op, id string, err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	if onErr != nil {
		onErr(op, id, err)
		return
	}
	log.Printf("%s %s warning: %v", op, id, err)
}

func (s *Controller) spawnWorktreeOp(timeout time.Duration, fn func(ctx context.Context, rt *state.Runtime)) {
	if s == nil || s.App == nil || s.App.RT == nil {
		return
	}
	rt := s.App.RT
	baseCtx := cmp.Or(rt.LifeCtx, context.Background())
	rt.Spawn(func() {
		ctx, cancel := context.WithTimeout(baseCtx, timeout)
		defer cancel()
		fn(ctx, rt)
	})
}

// InitWorktree 创建并重载单实例 *wt.Coordinator，同时在后台触发启动期孤儿裁剪与自动清理；
// 返回的句柄保存在 s.Worktree 供组合根与 turnctl 共享复用。
func (s *Controller) InitWorktree(dataDir string) *wt.Coordinator {
	coord := wt.NewCoordinator(dataDir)
	if s == nil {
		reportWorktreeErrWith(nil, "worktree coordinator reload", "", coord.ReloadFromStore())
		return coord
	}
	s.Worktree = coord
	onErr := s.OnWorktreeOpError
	reportWorktreeErrWith(onErr, "worktree coordinator reload", "", coord.ReloadFromStore())
	if s.App != nil && s.App.RT != nil && s.App.RT.Data != nil && s.App.RT.Data.Store != nil {
		app := s.App
		store := app.RT.Data.Store
		s.spawnWorktreeOp(20*time.Second, func(ctx context.Context, rt *state.Runtime) {
			changed, err := capext.StartupMaintainWorktrees(ctx, coord, store)
			reportWorktreeErrWith(onErr, "worktree startup maintain", "", err)
			if changed {
				rt.Dispatch(func() {
					app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays, kit.DomainSettings, kit.DomainPlugins)
				})
			}
		})
	}
	return coord
}

// RevealWorktreePath 在系统文件管理器中定位显示指定会话的受管工作树目录或仓库根目录（须在 UI 主线程调用）。
func (s *Controller) RevealWorktreePath(sessionID string, preferRoot bool) error {
	if s == nil || s.App == nil {
		return errors.New("worktree unavailable")
	}
	rec, ok := capext.LookupWorktreeRecord(s.Worktree, strings.TrimSpace(sessionID))
	if !ok {
		return errors.New("managed worktree not found")
	}
	target := cmp.Or(strings.TrimSpace(rec.CWD), strings.TrimSpace(rec.Root))
	if preferRoot {
		target = cmp.Or(strings.TrimSpace(rec.Root), strings.TrimSpace(rec.CWD))
	}
	if target == "" {
		return errors.New("worktree directory unavailable")
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("worktree path is not a directory")
	}
	if s.App.Host.RevealPathFn != nil {
		s.App.Host.RevealPathFn(target)
	} else {
		mygo.Shell.ShowItemInFolder(target)
	}
	return nil
}

// PickWorktreeRootDir 弹出系统目录选择器挑选工作树根目录，阻塞选择在后台执行，结果切回 UI 主线程回调。
func (s *Controller) PickWorktreeRootDir(done func(string, error)) {
	if done == nil {
		return
	}
	if s == nil || s.App == nil || s.App.Host.OpenDirDialog == nil {
		done("", errors.New("directory dialog unavailable"))
		return
	}
	dlg := s.App.Host.OpenDirDialog
	rt := s.App.RT
	open := func() (string, error) {
		paths, err := dlg(mygo.OpenDialogOptions{Title: locales.WtSettingsRootChoose(), Directory: true})
		if len(paths) == 0 {
			return "", err
		}
		return strings.TrimSpace(paths[0]), err
	}
	if rt == nil || !rt.HasDispatch() {
		done(open())
		return
	}
	// 系统目录选择框在后台阻塞，不访问 *state.App，结果切回 UI 主线程回调。
	rt.Spawn(func() {
		picked, err := open()
		rt.Dispatch(func() { done(picked, err) })
	})
}

// ArchiveWorktreeSession 从工作树面板入口触发目标会话归档（复用侧栏 SetSessionArchived 唯一入口，须在 UI 主线程调用）。
func (s *Controller) ArchiveWorktreeSession(sessionID string) error {
	if s == nil || s.App == nil {
		return errors.New("target session not found")
	}
	sid := strings.TrimSpace(sessionID)
	sum, ok := s.App.FindSession(sid)
	if sid == "" || !ok {
		return errors.New("target session not found")
	}
	if !sum.Archived {
		sidebarsess.SetSessionArchived(s.App, s.SidebarSess, sid, true)
	}
	return nil
}

// WorktreeOps 基于单实例 *wt.Coordinator 构造 capext.WorktreeOps 适配器，保留 fail-closed 运行态核验与变更回流。
func (s *Controller) WorktreeOps(store *session.Store) capext.WorktreeOps {
	if s == nil || s.Worktree == nil {
		return nil
	}
	app := s.App
	var rt *state.Runtime
	if app != nil {
		rt = app.RT
	}
	coord := s.Worktree
	onErr := s.OnWorktreeOpError
	return capext.NewCoordinatorWorktreeOps(coord, capext.CoordinatorWorktreeHooks{
		Store: store,
		ActiveSessionIDs: func(ctx context.Context) map[string]bool {
			return activeSessionIDsForWorktree(ctx, app, rt, coord, store, onErr)
		},
		IsSessionRunning: func(ctx context.Context, sid string) bool {
			// 因为 UI 查询失败时无法证实空闲，所以 fail-closed 返回 true 拦截危险工作树操作。
			var running bool
			return sid != "" && (app == nil || rt == nil || !rt.CallUI(ctx, func() { running = app.IsRunning(sid) }) || running)
		},
		IsSessionArchived: func(ctx context.Context, sid string) bool {
			var archived bool
			return sid != "" && app != nil && rt != nil && rt.CallUI(ctx, func() {
				if sum, ok := app.FindSession(sid); ok {
					archived = sum.Archived
				}
			}) && archived
		},
		ProjectNames: func(ctx context.Context) map[string]string {
			out := map[string]string{}
			if app != nil && rt != nil {
				// 仅在 UI 线程可用时采集项目展示名；失败或取消时保留空映射退回原始 ID。
				_ = rt.CallUI(ctx, func() {
					for _, p := range app.Projects {
						if p.ID != "" {
							out[p.ID] = p.Name
						}
					}
				})
			}
			return out
		},
		OnChanged: func(_ context.Context, sessionID string) {
			if app != nil && rt != nil {
				rt.Dispatch(func() {
					if sid := strings.TrimSpace(sessionID); sid != "" {
						s.OnWorktreeCWDChanged(sid, "", app.SessionCWD(sid))
					}
					app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays, kit.DomainSettings, kit.DomainPlugins)
				})
			}
		},
	})
}

func activeSessionIDsForWorktree(
	ctx context.Context,
	app *state.App,
	rt *state.Runtime,
	coord *wt.Coordinator,
	store *session.Store,
	onErr func(op, sessionID string, err error),
) map[string]bool {
	if app == nil || rt == nil {
		return map[string]bool{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	storeFailed := false
	if store != nil {
		if _, out, err := capext.CollectWorktreeSessionSets(ctx, store); err == nil {
			return out
		} else {
			storeFailed = true
			reportWorktreeErrWith(onErr, "worktree active sessions query", "", err)
		}
	}
	out := map[string]bool{}
	if rt.CallUI(ctx, func() {
		for _, sum := range app.Sessions {
			if !sum.Archived && sum.ID != "" {
				out[sum.ID] = true
			}
		}
	}) {
		return out
	}
	if storeFailed && coord != nil {
		// 因为库查询与 UI 回读双双失败时无法证实工作树已闲置，所以 fail-closed 标记已知记录为活跃以阻断误清理。
		for _, item := range coord.CachedManaged() {
			if item.SessionID != "" {
				out[item.SessionID] = true
			}
		}
		if eng := coord.Engine(); eng != nil && eng.Store() != nil {
			if all, err := eng.Store().LoadSessions(); err == nil {
				for sid, rec := range all {
					if sid != "" && rec.HasActiveWorktree() {
						out[sid] = true
					}
				}
			}
		}
	}
	return out
}

// ProbeWorktreeAsync 后台异步探测并刷新目标会话工作树状态快照，完成后在主线程通知界面刷新。
func (s *Controller) ProbeWorktreeAsync(op, sid string) {
	if s == nil || s.App == nil || s.App.RT == nil || s.Worktree == nil {
		return
	}
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return
	}
	app := s.App
	coord := s.Worktree
	onErr := s.OnWorktreeOpError
	s.spawnWorktreeOp(5*time.Second, func(ctx context.Context, rt *state.Runtime) {
		_, _, err := coord.ProbeAndCache(ctx, sid)
		reportWorktreeErrWith(onErr, op, sid, err)
		rt.Dispatch(func() {
			app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
		})
	})
}

// OnWorktreeTurnFinished 在单轮对话结束时对具备活跃工作树的会话触发一次异步状态探测。
func (s *Controller) OnWorktreeTurnFinished(sid string) {
	if s == nil || s.App == nil || s.App.RT == nil {
		return
	}
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return
	}
	if s.Worktree != nil && s.Worktree.HasActiveWorktree(sid) {
		s.ProbeWorktreeAsync("worktree turn probe", sid)
	}
}

// OnWorktreeSessionOpened 在打开会话时按 worktreeProbeRefreshTTL 节流刷新活跃工作树探测缓存。
func (s *Controller) OnWorktreeSessionOpened(sid string) {
	if s == nil || s.App == nil || s.App.RT == nil {
		return
	}
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return
	}
	if coord := s.Worktree; coord != nil && coord.HasActiveWorktree(sid) && coord.NeedsProbeRefresh(sid, worktreeProbeRefreshTTL) {
		s.ProbeWorktreeAsync("worktree open probe", sid)
	}
}

// OnWorktreeSessionDeleted 在会话删除时取消同会话在途归档/恢复后台操作、推进世代号并串行清理对应受管工作树。
// 须在 UI 主线程调用。
func (s *Controller) OnWorktreeSessionDeleted(sid string) {
	if s == nil || s.App == nil || s.App.RT == nil {
		return
	}
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return
	}
	s.cancelWorktreeArchiveOp(sid)
	coord := s.Worktree
	if coord == nil {
		return
	}
	hasPending := s.worktreeSessionTail != nil && s.worktreeSessionTail[sid] != nil
	_, hasRecord := capext.LookupWorktreeRecord(coord, sid)
	if !hasPending && !hasRecord {
		return
	}
	app := s.App
	rt := app.RT
	onErr := s.OnWorktreeOpError
	prevDone, done := s.enqueueWorktreeSessionTurn(sid)
	baseCtx := cmp.Or(rt.LifeCtx, context.Background())
	rt.Spawn(func() {
		ctx, cancel := context.WithTimeout(baseCtx, 15*time.Second)
		defer func() {
			cancel()
			close(done)
		}()
		if prevDone != nil {
			// 等待前序已取消的归档/恢复操作退出后再清理目录与索引，防止迟到操作复活工作树。
			select {
			case <-prevDone:
			case <-ctx.Done():
				return
			}
		}
		if _, ok := capext.LookupWorktreeRecord(coord, sid); ok {
			reportWorktreeErrWith(onErr, "worktree delete cleanup", sid, coord.RemoveOnDelete(ctx, sid))
			rt.Dispatch(func() {
				if s.worktreeSessionTail[sid] == done {
					delete(s.worktreeSessionTail, sid)
				}
				app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
			})
			return
		}
		rt.Dispatch(func() {
			if s.worktreeSessionTail[sid] == done {
				delete(s.worktreeSessionTail, sid)
			}
		})
	})
}

func (s *Controller) nextWorktreeArchiveOp(sid string, timeout time.Duration) (uint64, context.Context, context.CancelFunc) {
	if s.worktreeArchiveGen == nil {
		s.worktreeArchiveGen = map[string]uint64{}
	}
	if s.worktreeArchiveCancel == nil {
		s.worktreeArchiveCancel = map[string]context.CancelFunc{}
	}
	if prevCancel := s.worktreeArchiveCancel[sid]; prevCancel != nil {
		prevCancel()
		delete(s.worktreeArchiveCancel, sid)
	}
	s.worktreeArchiveGen[sid]++
	gen := s.worktreeArchiveGen[sid]
	baseCtx := context.Background()
	if s.App != nil && s.App.RT != nil && s.App.RT.LifeCtx != nil {
		baseCtx = s.App.RT.LifeCtx
	}
	opCtx, cancel := context.WithTimeout(baseCtx, timeout)
	s.worktreeArchiveCancel[sid] = cancel
	return gen, opCtx, cancel
}

func (s *Controller) cancelWorktreeArchiveOp(sid string) {
	if s == nil || sid == "" {
		return
	}
	if s.worktreeArchiveCancel != nil {
		if prevCancel := s.worktreeArchiveCancel[sid]; prevCancel != nil {
			prevCancel()
			delete(s.worktreeArchiveCancel, sid)
		}
	}
	if s.worktreeArchiveGen == nil {
		s.worktreeArchiveGen = map[string]uint64{}
	}
	s.worktreeArchiveGen[sid]++
}

func (s *Controller) finishWorktreeArchiveOp(sid string, gen uint64, done chan struct{}) {
	if s.worktreeArchiveGen[sid] == gen && s.worktreeArchiveCancel != nil {
		delete(s.worktreeArchiveCancel, sid)
	}
	if s.worktreeSessionTail != nil && s.worktreeSessionTail[sid] == done {
		delete(s.worktreeSessionTail, sid)
	}
}

func (s *Controller) enqueueWorktreeSessionTurn(sid string) (<-chan struct{}, chan struct{}) {
	if s.worktreeSessionTail == nil {
		s.worktreeSessionTail = map[string]chan struct{}{}
	}
	prevDone := s.worktreeSessionTail[sid]
	done := make(chan struct{})
	s.worktreeSessionTail[sid] = done
	return prevDone, done
}

// HandleWorktreeArchive 统一处理会话归档收回与取消归档恢复（须在 UI 主线程调用）：
// 按会话维护主线程世代号、取消句柄与串行通道链；归档分支查活跃会话集失败时必须中止 AutoClean 并报错；
// 取消归档分支复用 sessionops.PrepareTurnWorkspace，回主线程校验目标仍存在、未重新归档且世代号匹配后再应用摘要与目录刷新。
func (s *Controller) HandleWorktreeArchive(sid, projectID, cwd string, archived bool) {
	if s == nil || s.App == nil || s.App.RT == nil {
		return
	}
	sid = strings.TrimSpace(sid)
	coord := s.Worktree
	if coord == nil || sid == "" {
		return
	}
	app := s.App
	rt := app.RT
	var store *session.Store
	if rt.Data != nil {
		store = rt.Data.Store
	}
	onErr := s.OnWorktreeOpError

	baseCtx := cmp.Or(rt.LifeCtx, context.Background())

	if archived {
		gen, opCtx, cancel := s.nextWorktreeArchiveOp(sid, 15*time.Second)
		prevDone, done := s.enqueueWorktreeSessionTurn(sid)
		rt.Spawn(func() {
			defer func() {
				cancel()
				close(done)
			}()
			if prevDone != nil {
				// 仅在应用退出时放弃等待前序操作，确保同会话「归档→恢复→删除」严格按串行顺序收尾。
				select {
				case <-prevDone:
				case <-baseCtx.Done():
					return
				}
			}
			if opCtx.Err() != nil {
				return
			}
			_, detachErr := coord.DetachOnArchive(opCtx, sid)
			reportWorktreeErrWith(onErr, "worktree archive detach", sid, detachErr)
			if opCtx.Err() != nil {
				return
			}
			// 活跃会话集合查询失败时直接中止 AutoClean 并上报错误，严禁用空集代替失败（A006）。
			_, cleanErr := sessionops.AutoCleanArchivedWorktrees(opCtx, coord, store)
			reportWorktreeErrWith(onErr, "worktree auto clean", sid, cleanErr)
			rt.Dispatch(func() {
				s.finishWorktreeArchiveOp(sid, gen, done)
				if s.worktreeArchiveGen[sid] != gen {
					return
				}
				app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
			})
		})
		return
	}

	projID := strings.TrimSpace(projectID)
	expectedProjID := projID
	if expectedProjID == "" {
		if sum, ok := app.FindSession(sid); ok {
			expectedProjID = strings.TrimSpace(sum.ProjectID)
		}
	}
	fallbackCWD := strings.TrimSpace(cwd)
	projRoot := ""
	if proj, _ := app.FindProject(projID); proj != nil {
		projRoot = proj.Path
	}
	runInitFn := s.RunWorktreeInit
	gen, opCtx, cancel := s.nextWorktreeArchiveOp(sid, 20*time.Second)
	prevDone, done := s.enqueueWorktreeSessionTurn(sid)
	rt.Spawn(func() {
		defer func() {
			cancel()
			close(done)
		}()
		if prevDone != nil {
			// 等待同会话前序操作彻底退出后再检查本轮取消态，保持 FIFO 串行不乱序。
			select {
			case <-prevDone:
			case <-baseCtx.Done():
				return
			}
		}
		if opCtx.Err() != nil {
			return
		}
		var runInit wt.WorktreeInitFunc
		if runInitFn != nil {
			runInit = func(initCtx context.Context, wtPath, root string) error {
				_, err := runInitFn(initCtx, corescripts.WorktreeInitRequest{
					SessionID:    sid,
					ProjectID:    projID,
					ProjectRoot:  root,
					WorktreePath: wtPath,
				})
				return err
			}
		}
		req := wt.TurnWorkspaceRequest{
			SessionID:   sid,
			ProjectID:   projID,
			ProjectRoot: projRoot,
			FallbackCWD: fallbackCWD,
			RunInit:     runInit,
		}
		res, updated, err := sessionops.PrepareTurnWorkspace(opCtx, coord, store, req)
		reportWorktreeErrWith(onErr, "worktree unarchive restore", sid, err)
		targetProj := cmp.Or(projID, strings.TrimSpace(res.Record.Project))
		if updated != nil && strings.TrimSpace(updated.ProjectID) != "" {
			targetProj = strings.TrimSpace(updated.ProjectID)
		}
		newCWD := ""
		if updated != nil || (err == nil && (res.Created || res.Restored || res.FellBack)) {
			newCWD = strings.TrimSpace(res.CWD)
		}
		rt.Dispatch(func() {
			s.finishWorktreeArchiveOp(sid, gen, done)
			// 迟到结果必须核对世代号、目标仍存在、未重新归档且项目归属未切换，防止覆盖更新后的归属（A004）。
			if s.worktreeArchiveGen[sid] != gen {
				return
			}
			curSum, exists := app.FindSession(sid)
			if !exists || curSum.Archived || strings.TrimSpace(curSum.ProjectID) != expectedProjID || (curSum.CWD != fallbackCWD && curSum.CWD != newCWD) {
				return
			}
			if updated != nil {
				persistedProj, persistedCWD := strings.TrimSpace(updated.ProjectID), strings.TrimSpace(updated.CWD)
				app.PatchSessionSummary(sid, func(row *session.Summary) {
					if persistedProj != "" {
						row.ProjectID = persistedProj
					}
					if persistedCWD != "" {
						row.CWD = persistedCWD
					}
				})
			}
			if newCWD != "" {
				s.OnWorktreeCWDChanged(sid, targetProj, newCWD)
			}
			app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
		})
	})
}

func (s *Controller) isValidWorktreeTarget(sid string) bool {
	if s == nil || s.App == nil || sid == "" {
		return false
	}
	if view := s.App.Views[sid]; view != nil && view.Disposed {
		return false
	}
	if sum, ok := s.App.FindSession(sid); ok {
		return !sum.Archived
	}
	return s.App.Views[sid] != nil
}

// OnWorktreeCWDChanged 在工作树目录变化时向仍存在的有效目标刷新真实目录与仓库根 Git 状态，
// 仅当目标会话正是当前活动会话（s.App.CurrentID）时触发侧栏当前工作区切换（须在 UI 主线程调用）。
func (s *Controller) OnWorktreeCWDChanged(sessionID, _ string, newCWD string) {
	if s == nil || s.App == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if !s.isValidWorktreeTarget(sid) {
		return
	}
	cwd := strings.TrimSpace(newCWD)
	if s.App.RT != nil {
		if cwd != "" {
			sidebarproj.RefreshGitStatusFor(s.App, cwd, true)
		}
		if rec, ok := capext.LookupWorktreeRecord(s.Worktree, sid); ok {
			if repoRoot := strings.TrimSpace(rec.RepoRoot); repoRoot != "" && repoRoot != cwd {
				sidebarproj.RefreshGitStatusFor(s.App, repoRoot, true)
			}
		}
	}
	if s.App.CurrentID == sid {
		sidebarproj.OnWorkspaceChanged(s.App, s.SidebarProj)
	}
}
