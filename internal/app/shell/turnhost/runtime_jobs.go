// runtime_jobs.go 集中初始化与管理后台任务、唤醒调度、诊断库、项目脚本与托管终端执行器。
package turnhost

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	panelterminal "plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/bgjobs"
	corediag "plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/core/agent/runtime/wakeups"
	toolsruntime "plume/internal/core/agent/tools/runtime"
	"plume/internal/core/session"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
)

// InitJobsRuntime 初始化并注入后台任务、唤醒调度、诊断库与托管终端运行时，并挂接会话删除/截断自动清理钩子。
func InitJobsRuntime(s *state.App, reg *agent.Registry, termHost *panelterminal.Host, deliver func(sessionID, payload string)) {
	if s == nil {
		return
	}
	notifyUI := func(sessionID string) {
		if s.RT.HasDispatch() {
			s.RT.Dispatch(func() {
				s.SyncKeepAwake()
				if sid := strings.TrimSpace(sessionID); sid != "" {
					title := locales.TrayNewSessionFallback()
					if sum, ok := s.FindSession(sid); ok && strings.TrimSpace(sum.Title) != "" {
						title = strings.TrimSpace(sum.Title)
					}
					s.TryFlushPendingDoneNotify(sid, title, locales.AppNotifyReplyDone())
				}
				notifyDomains(s, kit.DomainChat, kit.DomainSidebar)
			})
		}
	}
	bgMgr := bgjobs.NewManager(s.RT.Data.ScratchMgr, func(sessionID, jobID, payload string) {
		if s.RT.Agent != nil {
			s.RT.Agent.RecordBackgroundDelivery(sessionID, jobID, "background job delivery", payload)
		}
		if deliver != nil {
			deliver(sessionID, payload)
		}
		notifyUI(sessionID)
	}, notifyUI)

	wakeMgr := wakeups.NewManager(func(ev wakeups.FireEvent) {
		if s.RT.Agent != nil {
			summary := strings.TrimSpace(ev.Entry.Reason)
			if summary == "" {
				summary = "scheduled wakeup"
			}
			s.RT.Agent.RecordBackgroundDelivery(ev.Entry.SessionID, ev.Entry.ID, summary, ev.Payload)
		}
		if deliver != nil {
			deliver(ev.Entry.SessionID, ev.Payload)
		}
		notifyUI(ev.Entry.SessionID)
	}, notifyUI)

	var (
		diagStore   *corediag.Store
		scriptStore *corescripts.Store
	)
	if strings.TrimSpace(s.DataDir) != "" {
		if ds, err := corediag.Open(filepath.Join(s.DataDir, "diagnostics.db")); err != nil {
			log.Printf("plume: open diagnostics.db failed: %v", err)
		} else {
			diagStore = ds
		}
		scriptStore = corescripts.NewStore(s.DataDir)
	}
	termExec := panelterminal.NewTerminalExecutor(s, termHost)
	termExec.SetOnTabExit(func(sessionID, tabID string, _ int) {
		clearRunningScriptForTab(s, sessionID, tabID)
	})

	s.RT.Ext.BgJobs = bgMgr
	s.RT.Ext.Wakeups = wakeMgr
	s.RT.Data.Diagnostics = diagStore
	s.RT.Ext.Scripts = scriptStore
	s.RT.Ext.TermExec = termExec
	s.RT.Ext.WorktreeInit = &corescripts.DefaultWorktreeInitRunner{Store: scriptStore, Executor: termExec}
	s.AgentRuntime.SetupBar.OnOpenTerminal = func(sessionID, tabID string) { RevealProjectScript(s, sessionID, tabID) }
	if s.AgentRuntime.RunningScripts == nil {
		s.AgentRuntime.RunningScripts = map[string]*envview.RunningScriptInfo{}
	}

	if reg != nil {
		toolsruntime.Register(reg, toolsruntime.Deps{BgJobs: bgMgr, Wakeups: wakeMgr})
	}
	if s.RT.Agent != nil {
		s.RT.Agent.SetBgJobs(bgMgr)
		s.RT.Agent.SetWakeups(wakeMgr)
		if diagStore != nil {
			s.RT.Agent.SetDiagnostics(diagStore)
		}
	}

	if store := s.RT.Data.Store; store != nil {
		s.RT.OnClose(store.OnDeleted(func(sessionID string) {
			bgMgr.TerminateSession(sessionID)
			wakeMgr.CancelSession(sessionID)
			if s.RT != nil && s.RT.Data != nil && s.RT.Data.NativeUIDiags != nil {
				s.RT.Data.NativeUIDiags.Clear(sessionID)
			}
			if err := store.ClearNativeUIStates(context.Background(), sessionID); err != nil {
				log.Printf("plume: clear native ui states for session %q failed: %v", sessionID, err)
			}
			if diagStore != nil {
				if err := diagStore.DeleteSession(sessionID); err != nil {
					log.Printf("plume: delete diagnostics for session %q failed: %v", sessionID, err)
				}
			}
			termExec.CloseByTag(sessionID, corescripts.StopOnArchiveTag)
		}))
		s.RT.OnClose(store.OnTruncated(func(sessionID string, removedToolCallIDs []string) {
			if len(removedToolCallIDs) > 0 {
				idSet := make(map[string]bool, len(removedToolCallIDs))
				for _, id := range removedToolCallIDs {
					if id != "" {
						idSet[id] = true
					}
				}
				bgMgr.CancelCalls(sessionID, idSet)
				wakeMgr.CancelCalls(sessionID, idSet)
			}
			if diagStore != nil {
				var cutoffMs int64
				if msgs, err := store.Messages(context.Background(), sessionID); err == nil && len(msgs) > 0 {
					last := msgs[len(msgs)-1]
					if last.FinishedAt > 0 {
						cutoffMs = last.FinishedAt + 1
					} else if last.Timestamp > 0 {
						cutoffMs = last.Timestamp + 1
					}
				}
				if err := diagStore.TruncateAfter(sessionID, cutoffMs); err != nil {
					log.Printf("plume: truncate diagnostics for session %q failed: %v", sessionID, err)
				}
			}
		}))
	}
}

// PruneStartupOrphansAsync 在启动期后台异步清理已删除会话遗留的文件变更记录与诊断库记录（仅依赖并发安全 *state.Runtime）。
func PruneStartupOrphansAsync(rt *state.Runtime) {
	if rt == nil || rt.Data == nil || rt.Data.Store == nil {
		return
	}
	store := rt.Data.Store
	fcStore := rt.Data.FileChanges.Store
	lifeCtx := rt.LifeCtx
	rt.Spawn(func() {
		if lifeCtx != nil && lifeCtx.Err() != nil {
			return
		}
		list, err := store.List(context.Background())
		if err != nil {
			return
		}
		alive := make([]string, 0, len(list))
		for _, s := range list {
			if s.ID != "" {
				alive = append(alive, s.ID)
			}
		}
		if fcStore != nil {
			_ = fcStore.Prune(alive)
		}
		PruneOrphanDiagnostics(rt, alive)
	})
}

// PruneStartupPresetsAsync 在启动期后台异步按存活会话集裁剪提示词预设存储。
func PruneStartupPresetsAsync(rt *state.Runtime, sessions []session.Summary) {
	if rt == nil || rt.Data == nil || rt.Data.PromptPresets == nil {
		return
	}
	alive := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		alive[s.ID] = true
	}
	presets := rt.Data.PromptPresets
	rt.Spawn(func() {
		presets.KeepOnly(alive)
	})
}

// IsAppIdleOnUI 在有界超时内切回主线程检测当前是否无运行中会话，供后台市场自动更新空闲门控使用。
func IsAppIdleOnUI(parentCtx context.Context, a *state.App) bool {
	if a == nil || a.RT == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(parentCtx, 2*time.Second)
	defer cancel()
	idle := true
	if !a.RT.CallUI(ctx, func() {
		for _, v := range a.Views {
			if v != nil && v.Cancel != nil {
				idle = false
				break
			}
		}
	}) {
		return false
	}
	return idle
}

// PruneOrphanDiagnostics 在应用启动期异步清理 diagnostics.db 中孤儿会话的残留记录（只接并发安全的 *state.Runtime）。
func PruneOrphanDiagnostics(rt *state.Runtime, alive []string) {
	if rt == nil || rt.Data == nil || rt.Data.Diagnostics == nil {
		return
	}
	keep := make(map[string]bool, len(alive))
	for _, id := range alive {
		if id != "" {
			keep[id] = true
		}
	}
	if err := rt.Data.Diagnostics.KeepOnly(keep); err != nil {
		log.Printf("plume: prune orphan diagnostics failed: %v", err)
	}
}

// CloseJobsRuntime 在应用退出时幂等释放后台任务进程、唤醒协程与诊断库句柄。
func CloseJobsRuntime(s *state.App) {
	if s == nil {
		return
	}
	if s.RT.Ext.BgJobs != nil {
		s.RT.Ext.BgJobs.CloseAll()
	}
	if s.RT.Ext.Wakeups != nil {
		s.RT.Ext.Wakeups.Close()
	}
	if s.RT.Data.Diagnostics != nil {
		if err := s.RT.Data.Diagnostics.Close(); err != nil {
			log.Printf("plume: close diagnostics.db failed: %v", err)
		}
	}
}

// StopSessionRuntime 在用户点击停止或归档会话时取消未触发唤醒与监视任务，返回被取消唤醒数。
func StopSessionRuntime(s *state.App, sessionID string) int {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return 0
	}
	s.RT.OnSessionStopped(sessionID)
	if s.RT.Ext.BgJobs != nil {
		s.RT.Ext.BgJobs.StopSession(sessionID)
	}
	if s.RT.Ext.Wakeups != nil {
		return s.RT.Ext.Wakeups.CancelSession(sessionID)
	}
	return 0
}

// OnSessionArchivedRuntime 在会话归档时于 UI 主线程同步完成 cwd 快照、关闭带 StopOnArchive 标记的脚本终端、
// 停止后台任务、取消唤醒调度与待答 Elicitation，并将可能阻塞的 SessionEnd(archived) 钩子、MCP/LSP 会话释放派发至后台异步执行。
func OnSessionArchivedRuntime(s *state.App, sessionID string) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	cwd := s.SessionCWD(sessionID)
	if s.RT.Ext.TermExec != nil {
		if imm, ok := s.RT.Ext.TermExec.(interface{ CloseByTagImmediate(sessionID, tag string) }); ok {
			imm.CloseByTagImmediate(sessionID, corescripts.StopOnArchiveTag)
		} else {
			s.RT.Ext.TermExec.CloseByTag(sessionID, corescripts.StopOnArchiveTag)
		}
	}
	if s.RT.Ext.BgJobs != nil {
		s.RT.Ext.BgJobs.StopSession(sessionID)
	}
	if s.RT.Ext.Wakeups != nil {
		s.RT.Ext.Wakeups.CancelSession(sessionID)
	}
	cancelSessionElicitation(s, sessionID)
	clearRunningScriptForTab(s, sessionID, "")
	onSessionArchivedExtensions(s, sessionID, cwd)
}

// OnSessionDeletedUI 在会话删除时于 UI 主线程同步清理项目脚本运行态与待答 MCP Elicitation，
// 避免由 Store.OnDeleted 后台回调无条件投递多余 Update 干扰会话删除完成回调。
func OnSessionDeletedUI(s *state.App, sessionID string) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	clearRunningScriptForTab(s, sessionID, "")
	cancelSessionElicitation(s, sessionID)
}

type uiScriptRunner interface {
	RunFromUIWithExit(ctx context.Context, opts bgjobs.TerminalRunOptions, onExit func(tabID string, exitCode int)) (bgjobs.TerminalRunResult, error)
}

func clearRunningScriptForTab(s *state.App, sessionID, tabID string) {
	if s == nil || sessionID == "" || s.AgentRuntime.RunningScripts == nil {
		return
	}
	info := s.AgentRuntime.RunningScripts[sessionID]
	if info == nil {
		return
	}
	if tabID == "" || info.JobID == tabID {
		delete(s.AgentRuntime.RunningScripts, sessionID)
		s.SyncKeepAwake()
		notifyDomains(s, kit.DomainPanel, kit.DomainComposer, kit.DomainOverlays)
	}
}

// RunProjectScript 在当前会话托管终端中运行指定项目脚本（UI 主线程走 RunFromUIWithExit 零死锁，
// 退出时经 onExit 回调自动清理 RunningScripts[sid]），记录上次运行并按配置自动打开预览地址。
func RunProjectScript(s *state.App, sessionID, projectID, cwd, scriptID string) {
	if s == nil || s.RT.Ext.Scripts == nil || s.RT.Ext.TermExec == nil {
		return
	}
	list, _ := s.RT.Ext.Scripts.EffectiveForProject(projectID)
	var target *corescripts.ProjectScript
	for i := range list {
		if list[i].ID == scriptID {
			cp := list[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return
	}
	if prev := s.AgentRuntime.RunningScripts[sessionID]; prev != nil && prev.JobID != "" {
		StopProjectScript(s, sessionID, prev.JobID)
	}
	projectRoot := cwd
	if proj := s.ProjectForSession(sessionID); proj != nil && strings.TrimSpace(proj.Path) != "" {
		projectRoot = proj.Path
	}
	ctx := s.RT.LifeCtx
	if ctx == nil {
		ctx = context.Background()
	}
	opts := bgjobs.TerminalRunOptions{
		SessionID: sessionID,
		CWD:       cwd,
		Command:   target.Command,
		Env:       corescripts.BuildScriptEnv(projectRoot, cwd),
		Title:     target.Name,
		ReuseIdle: !target.StopOnArchive,
		Reveal:    true,
	}
	if target.StopOnArchive {
		opts.Tag = corescripts.StopOnArchiveTag
	}
	onExit := func(tabID string, _ int) {
		postUI(s, func() { clearRunningScriptForTab(s, sessionID, tabID) })
	}
	var res bgjobs.TerminalRunResult
	var err error
	if runner, ok := s.RT.Ext.TermExec.(uiScriptRunner); ok {
		res, err = runner.RunFromUIWithExit(ctx, opts, onExit)
	} else {
		res, err = corescripts.RunScript(ctx, s.RT.Ext.TermExec, sessionID, projectRoot, cwd, *target, true)
	}
	if err != nil {
		s.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	if err := s.RT.Ext.Scripts.RecordLastRun(projectID, target.ID); err != nil {
		log.Printf("plume: record last run script failed: %v", err)
	}
	if s.AgentRuntime.RunningScripts == nil {
		s.AgentRuntime.RunningScripts = map[string]*envview.RunningScriptInfo{}
	}
	s.AgentRuntime.RunningScripts[sessionID] = &envview.RunningScriptInfo{
		ScriptID: target.ID, Name: target.Name, JobID: res.TabID, URL: target.PreviewURL,
	}
	s.SyncKeepAwake()
	notifyDomains(s, kit.DomainPanel, kit.DomainComposer, kit.DomainOverlays)
	if target.AutoOpenPreview && strings.TrimSpace(target.PreviewURL) != "" {
		var openErr error
		if s.Host.OpenURL != nil {
			openErr = s.Host.OpenURL(target.PreviewURL, sessionID, false)
		} else {
			openErr = mygo.Shell.OpenExternal(target.PreviewURL)
		}
		if openErr != nil {
			s.PushToast(ui.Toast{Title: openErr.Error(), Type: "error"})
		}
	}
}

// StopProjectScript 停止指定会话当前运行的项目脚本托管终端进程并清理 RunningScripts 运行态。
func StopProjectScript(s *state.App, sessionID, jobID string) {
	if s == nil || sessionID == "" {
		return
	}
	if jobID != "" && s.RT.Ext.TermExec != nil {
		var err error
		if st, ok := s.RT.Ext.TermExec.(interface {
			StopTabImmediate(sessionID, tabID string) error
		}); ok {
			err = st.StopTabImmediate(sessionID, jobID)
		} else if st, ok := s.RT.Ext.TermExec.(interface {
			StopTab(sessionID, tabID string) error
		}); ok {
			err = st.StopTab(sessionID, jobID)
		}
		if err != nil && !errors.Is(err, panelterminal.ErrTabNotFound) {
			log.Printf("plume: stop project script tab %q failed: %v", jobID, err)
			s.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		}
	}
	clearRunningScriptForTab(s, sessionID, jobID)
	notifyDomains(s, kit.DomainPanel, kit.DomainComposer, kit.DomainOverlays)
}

// RevealProjectScript 在 UI 主线程无死锁切换至指定会话项目脚本所在的托管终端标签。
func RevealProjectScript(s *state.App, sessionID, jobID string) {
	if s == nil || s.RT.Ext.TermExec == nil || strings.TrimSpace(jobID) == "" {
		return
	}
	if r, ok := s.RT.Ext.TermExec.(interface{ RevealTab(sessionID, tabID string) }); ok {
		r.RevealTab(sessionID, jobID)
		return
	}
	s.RT.Ext.TermExec.Reveal(sessionID, jobID)
}

// RunWorktreeInitForSession 为新创建的工作树会话执行初始化脚本，并将同步等待条状态实时同步到 SetupBar。
func RunWorktreeInitForSession(s *state.App, ctx context.Context, req corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error) {
	if s == nil || s.RT.Ext.WorktreeInit == nil {
		return corescripts.WorktreeInitOutcome{}, nil
	}
	if ctx == nil {
		if ctx = s.RT.LifeCtx; ctx == nil {
			ctx = context.Background()
		}
	}
	out, err := s.RT.Ext.WorktreeInit.RunWorktreeInit(ctx, req, func(st corescripts.SetupBarState) {
		postUI(s, func() {
			s.AgentRuntime.SetupBar.ApplyFromCore(st, time.Now())
			notifyDomains(s, kit.DomainChat, kit.DomainComposer)
		})
	})
	if out.NoticeMsg != "" {
		lvl := out.NoticeLvl
		if lvl == "" {
			lvl = "warning"
		}
		postUI(s, func() { s.PushToast(ui.Toast{Title: out.NoticeMsg, Type: lvl}) })
	} else if err != nil && !errors.Is(err, context.Canceled) {
		postUI(s, func() { s.PushToast(ui.Toast{Title: err.Error(), Type: "error"}) })
	}
	return out, err
}

// NotifyStoppedWithWakeups 若停止生成时连带取消了定时唤醒，弹出提示 Toast。
func NotifyStoppedWithWakeups(s *state.App, canceled int) {
	if s == nil || canceled <= 0 {
		return
	}
	s.PushToast(ui.Toast{Title: locales.StopCanceledWakeupsToast(canceled), Type: "info"})
}

// TruncateDiagnosticsAfter 同步截断指定时间点之后的诊断轨迹。
func TruncateDiagnosticsAfter(s *state.App, sessionID string, cutoff time.Time) {
	if s == nil || s.RT.Data.Diagnostics == nil || sessionID == "" || cutoff.IsZero() {
		return
	}
	if err := s.RT.Data.Diagnostics.TruncateAfter(sessionID, cutoff.UnixMilli()); err != nil {
		log.Printf("plume: truncate diagnostics failed: %v", err)
	}
}
