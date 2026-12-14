// collect.go 聚合全部 11 类会话动态分区快照（协作/运行类：PR、子代理、侧边聊天、后台任务、计划与定时）。
package startpane

import (
	"fmt"
	"path/filepath"
	"strings"

	"plume/internal/app/state"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/runtime/wakeups"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
)

// CollectCallbacks 定义由 panel/frame 注入的全部只读定位与打开回调（零跨垂直域反向依赖）。
type CollectCallbacks struct {
	LaunchKind           func(kind state.PanelTabKind)
	OpenTasksPanel       func(locateJobID string)
	OpenGitPanel         func()
	OpenFilePreview      func(path string)
	OpenPlanPanel        func(sid, reqID, title, filePath, md string)
	OpenImagesLightbox   func(imgs []llm.Content, index int)
	OpenURL              func(rawURL, sid string, forceExternal bool) error
	OpenBrowserOmnibox   func(sid, cwd, raw string)
	OpenPullRequest      func(prKey string)
	OpenSubagentTask     func(sid, taskID string)
	OpenSideChatSession  func(parentID, sideID string)
	OpenPreviewArtifact  func(sid, snapID string)
	OpenPluginSlot       func(pluginID, slotID string)
	OpenSession          func(sessionID string)
	TriggerStartPaneItem func(entry pluginsurface.StartPaneEntry) error
	PluginStartItems     []pluginsurface.StartPaneEntry
	CanOpenGitPanel      bool
}

// CollectAllSections 汇总当前会话全部 11 类动态分区快照，严格按 SectionCatalog 确定性顺序产出。
func CollectAllSections(
	a *state.App,
	sp *state.StartPaneState,
	cache *HarvestCache,
	sid, cwd string,
	plug state.StartPanePluginSnapshot,
	cb CollectCallbacks,
) []SectionSnapshot {
	if a == nil {
		a = &state.App{}
	}
	scratchRoot := sessionScratchRoot(a, sid)
	h := harvestSessionCached(sp, cache, a.Views[sid], sid, cwd, scratchRoot)
	var jobs []bgjobs.JobSnapshot
	var scheduled []wakeups.Entry
	if sid != "" && a.RT != nil && a.RT.Ext != nil {
		if a.RT.Ext.BgJobs != nil {
			jobs = a.RT.Ext.BgJobs.List(sid)
		}
		if a.RT.Ext.Wakeups != nil {
			scheduled = a.RT.Ext.Wakeups.List(sid)
		}
	}
	loading := func(id string) bool { return a.Views[id] != nil && a.Views[id].Loading }
	sections := []SectionSnapshot{
		BuildPRSection(plug.PullRequests, cb.OpenPullRequest, func() {
			if cb.OpenPullRequest != nil {
				cb.OpenPullRequest("")
			}
		}),
		collectSubagentsSection(a.Sessions, loading, sid, plug.Subagents, cb),
		collectSideQuestionsSection(a.Sessions, loading, sid, cb),
		collectBgTasksSection(jobs, a.AgentRuntime.JobsPanel.Endpoints, cb),
		collectGoalsSection(scheduled, sid, h.plans, cb),
		collectDocumentsSection(h.docPaths, cwd, scratchRoot, cb),
		collectArtifactsSection(cwd, scratchRoot, plug, h.artifactPaths, cb),
		collectLinksSection(func() bool {
			win := a.CurrentWindow()
			return win != nil && win.ShiftHeld
		}, sid, cwd, plug.BrowserLinks, h.links, cb),
		collectModifiedFilesSection(a.AgentRuntime.Workflow.Delivery, &a.Workspace, sid, cwd, scratchRoot, h.modifiedPaths, cb),
		collectUploadsSection(cwd, scratchRoot, h.uploadImages, h.uploadFiles, cb),
		collectSkillsUsedSection(a.Composer.Ac.Skills, h.skillNames, cb),
	}
	return mergePluginStartPaneItems(a, sections, sid, cwd, scratchRoot, cb)
}

func collectSubagentsSection(sessions []session.Summary, loading func(string) bool, sid string, tasks []state.StartPaneSubagentItem, cb CollectCallbacks) SectionSnapshot {
	seen := map[string]struct{}{}
	var items []SectionItem
	running := false
	for _, raw := range tasks {
		t := raw
		seen[t.SessionID] = struct{}{}
		if t.Running {
			running = true
		}
		tone := ToneNeutral
		if t.Running {
			tone = ToneAccent
		} else if t.Status == "failed" || t.Status == "error" {
			tone = ToneDanger
		}
		sub := ""
		if t.Agent != "" && !strings.Contains(t.Title, t.Agent) {
			sub = "@" + t.Agent
		}
		tid := t.TaskID
		items = append(items, SectionItem{
			Key:        "sub-" + tid,
			Title:      t.Title,
			Subtitle:   sub,
			Trailing:   t.Elapsed,
			Tooltip:    t.Title,
			SearchText: t.Title + " " + t.Agent,
			Icon:       icons.Bot,
			Tone:       tone,
			Running:    t.Running,
			OnClick: func() {
				if cb.OpenSubagentTask != nil && tid != "" {
					cb.OpenSubagentTask(sid, tid)
					return
				}
				if cb.LaunchKind != nil {
					cb.LaunchKind(state.PanelTabKind("subagents"))
				}
			},
		})
	}
	if sid != "" {
		for _, s := range sessions {
			if s.Archived || s.ParentID() != sid || strings.TrimSpace(s.Owner) != "plume.subagents" {
				continue
			}
			if _, dup := seen[s.ID]; dup {
				continue
			}
			seen[s.ID] = struct{}{}
			title := strings.TrimSpace(s.Title)
			if title == "" {
				title = s.ID
			}
			isRun := loading(s.ID)
			if isRun {
				running = true
			}
			items = append(items, SectionItem{
				Key:        "sub-sess-" + s.ID,
				Title:      title,
				SearchText: title,
				Icon:       icons.Bot,
				Running:    isRun,
				OnClick: func() {
					if cb.LaunchKind != nil {
						cb.LaunchKind(state.PanelTabKind("subagents"))
					}
				},
			})
		}
	}
	return SectionSnapshot{
		ID:         SectionSubagents,
		Items:      items,
		TotalCount: len(items),
		Running:    running,
		OnViewAll: func() {
			if cb.LaunchKind != nil {
				cb.LaunchKind(state.PanelTabKind("subagents"))
			}
		},
	}
}

func collectSideQuestionsSection(sessions []session.Summary, loading func(string) bool, sid string, cb CollectCallbacks) SectionSnapshot {
	if sid == "" {
		return SectionSnapshot{ID: SectionSideQuestions}
	}
	var items []SectionItem
	running := false
	for _, raw := range sessions {
		s := raw
		if s.Archived || s.ParentID() != sid || strings.TrimSpace(s.Owner) != "plume.side-chat" {
			continue
		}
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = s.ID
		}
		isRun := loading(s.ID)
		if isRun {
			running = true
		}
		childID := s.ID
		items = append(items, SectionItem{
			Key:        "side-" + childID,
			Title:      title,
			SearchText: title,
			Icon:       icons.MessagesSquare,
			Running:    isRun,
			OnClick: func() {
				if cb.OpenSideChatSession != nil {
					cb.OpenSideChatSession(sid, childID)
					return
				}
				if cb.LaunchKind != nil {
					cb.LaunchKind(state.PanelTabKind("side-chat"))
				}
			},
		})
	}
	return SectionSnapshot{
		ID:         SectionSideQuestions,
		Items:      items,
		TotalCount: len(items),
		Running:    running,
		OnViewAll: func() {
			if cb.LaunchKind != nil {
				cb.LaunchKind(state.PanelTabKind("side-chat"))
			}
		},
	}
}

func collectBgTasksSection(jobs []bgjobs.JobSnapshot, endpoints map[string][]bgjobs.ServiceEndpoint, cb CollectCallbacks) SectionSnapshot {
	if len(jobs) == 0 {
		return SectionSnapshot{ID: SectionBackgroundTasks}
	}
	ordered := make([]bgjobs.JobSnapshot, 0, len(jobs))
	var finished []bgjobs.JobSnapshot
	anyRunning := false
	for _, j := range jobs {
		if j.FinishedAt == nil {
			anyRunning = true
			ordered = append(ordered, j)
		} else {
			finished = append(finished, j)
		}
	}
	for i := len(finished) - 1; i >= 0; i-- {
		ordered = append(ordered, finished[i])
	}
	items := make([]SectionItem, 0, len(ordered))
	for _, raw := range ordered {
		job := raw
		title := strings.TrimSpace(job.Description)
		if title == "" {
			title = strings.TrimSpace(job.Command)
		}
		ic := icons.SquareTerminal
		if job.Kind == bgjobs.KindMonitor {
			ic = icons.Activity
		}
		isRun := job.FinishedAt == nil
		trailing := ""
		tone := ToneNeutral
		if isRun {
			tone = ToneAccent
			if eps := endpoints[job.ID]; len(eps) > 0 && eps[0].Port > 0 {
				trailing = fmt.Sprintf(":%d", eps[0].Port)
			} else if len(job.Advertised) > 0 && job.Advertised[0].Port > 0 {
				trailing = fmt.Sprintf(":%d", job.Advertised[0].Port)
			}
		} else if job.ExitCode != nil && *job.ExitCode != 0 {
			tone = ToneDanger
			trailing = fmt.Sprintf("exit %d", *job.ExitCode)
		}
		jobID := job.ID
		items = append(items, SectionItem{
			Key:        "job-" + jobID,
			Title:      title,
			Trailing:   trailing,
			Tooltip:    job.Command,
			SearchText: title + " " + job.Command,
			Icon:       ic,
			Tone:       tone,
			Running:    isRun,
			OnClick: func() {
				if cb.OpenTasksPanel != nil {
					cb.OpenTasksPanel(jobID)
				}
			},
		})
	}
	return SectionSnapshot{
		ID:         SectionBackgroundTasks,
		Items:      items,
		TotalCount: len(items),
		Running:    anyRunning,
		OnViewAll: func() {
			if cb.OpenTasksPanel != nil {
				cb.OpenTasksPanel("")
			}
		},
	}
}

func collectGoalsSection(scheduled []wakeups.Entry, sid string, plans []harvestPlan, cb CollectCallbacks) SectionSnapshot {
	var items []SectionItem
	running := false
	for i, raw := range plans {
		pl := raw
		items = append(items, SectionItem{
			Key:        fmt.Sprintf("plan-%d-%s", i, pl.filePath),
			Title:      pl.title,
			Subtitle:   filepath.Base(pl.filePath),
			Tooltip:    pl.filePath,
			SearchText: pl.title + " " + pl.filePath,
			Icon:       icons.ListChecks,
			OnClick: func() {
				if cb.OpenPlanPanel != nil {
					cb.OpenPlanPanel(sid, "", pl.title, pl.filePath, pl.markdown)
				}
			},
		})
	}
	for _, wakeup := range scheduled {
		if wakeup.Running {
			running = true
		}
		title := strings.TrimSpace(wakeup.Reason)
		if title == "" {
			title = strings.TrimSpace(wakeup.Prompt)
		}
		if title == "" {
			title = wakeup.ID
		}
		trailing := strings.TrimSpace(wakeup.CronExpr)
		if trailing == "" && !wakeup.NextAt.IsZero() {
			trailing = wakeup.NextAt.Format("15:04")
		}
		items = append(items, SectionItem{
			Key:        "wake-" + wakeup.ID,
			Title:      title,
			Trailing:   trailing,
			Tooltip:    wakeup.Prompt,
			SearchText: title + " " + wakeup.Prompt + " " + wakeup.CronExpr,
			Icon:       icons.AlarmClock,
			Running:    wakeup.Running,
			OnClick: func() {
				if cb.OpenTasksPanel != nil {
					cb.OpenTasksPanel("")
				}
			},
		})
	}
	return SectionSnapshot{
		ID:         SectionGoals,
		Items:      items,
		TotalCount: len(items),
		Running:    running,
	}
}
