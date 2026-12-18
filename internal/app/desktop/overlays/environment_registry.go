// environment_registry.go 承载注册制「环境卡片」引擎的 ProviderContext 装配与开关/卡片/浮层委托渲染。
package overlays

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	envreg "plume/internal/app/desktop/overlays/environment"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/runtime/wakeups"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

func (a *view) ensureEnvRegistry() *envreg.Registry {
	if a.host.envRegistry == nil {
		a.host.envRegistry = envreg.NewDefaultRegistry()
	}
	return a.host.envRegistry
}

func (a *view) environmentProviderCtx(
	loc string,
	m locales.Messages,
	host envview.Host,
	envState *envview.State,
	envRt *envview.RuntimeState,
	includeDetails bool,
) envreg.ProviderContext {
	win := a.app.CurrentWindow()
	if envState == nil {
		envState = &win.EnvCard
	}
	if envRt == nil {
		envRt = &win.EnvRuntime
	}
	sid := host.SessionID
	proj := a.app.ProjectForSession(sid)
	projectID := ""
	if proj != nil {
		projectID = proj.ID
	}
	var (
		jobs    []bgjobs.JobSnapshot
		wakes   []wakeups.Entry
		scList  []corescripts.ProjectScript
		primary *corescripts.ProjectScript
		runInfo *envview.RunningScriptInfo
	)
	if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.BgJobs != nil && sid != "" {
		jobs = a.app.RT.Ext.BgJobs.List(sid)
	}
	if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.Wakeups != nil && sid != "" {
		wakes = a.app.RT.Ext.Wakeups.List(sid)
	}
	if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.Scripts != nil {
		scList, _ = a.app.RT.Ext.Scripts.EffectiveForProject(projectID)
		if p, ok := a.app.RT.Ext.Scripts.PrimaryForProject(projectID); ok {
			cp := p
			primary = &cp
		}
	}
	var importable []corescripts.ProjectScript
	if includeDetails {
		projectRoot := host.CWD
		if proj != nil && strings.TrimSpace(proj.Path) != "" {
			projectRoot = proj.Path
		}
		importable = a.loadCachedImportableScripts(projectRoot, scList)
	}
	if a.app.AgentRuntime.RunningScripts != nil && sid != "" {
		runInfo = a.app.AgentRuntime.RunningScripts[sid]
	}
	compCount := 0
	if sid != "" {
		if sv := a.app.Views[sid]; sv != nil {
			compCount = len(sv.CompactionRuns)
		}
	} else if sv := a.app.CurrentView(); sv != nil {
		compCount = len(sv.CompactionRuns)
	}
	openExt := func(rawURL string) error {
		err := mygo.Shell.OpenExternal(rawURL)
		if err != nil {
			a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		}
		return err
	}
	openRouted := func(rawURL, targetSession string) error {
		openURL := a.host.orEmpty().OpenURL
		if openURL == nil {
			return openExt(rawURL)
		}
		if err := openURL(rawURL, targetSession, win.ShiftHeld); err != nil {
			a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			return err
		}
		return nil
	}
	ctx := envreg.ProviderContext{
		Messages: m,
		EnvState: envState, Runtime: envRt, Host: host, ProjectID: projectID,
		Scripts: scList, PrimaryScript: primary, ImportableScripts: importable, RunningScript: runInfo,
		Jobs:    envreg.JobsContext{Items: jobs, Endpoints: a.app.AgentRuntime.JobsPanel.Endpoints},
		Wakeups: wakes, CompactionCount: compCount,
		Opener: envreg.URLOpenerFunc{Open: openRouted, OpenExternalFn: openExt},
	}
	if !includeDetails {
		return ctx
	}
	a.populateEnvironmentOverviewCtx(&ctx, loc, m, sid, host)
	if len(jobs) > 0 && a.host.TriggerEndpointDiscovery != nil {
		a.host.TriggerEndpointDiscovery(sid)
	}
	fromPopout := a.app.WindowPopout() != nil
	ctx.OnRunScript = func(sc corescripts.ProjectScript) {
		if a.host.RunProjectScript != nil {
			a.host.RunProjectScript(sid, projectID, host.CWD, sc.ID)
		}
	}
	ctx.OnStopScript = func(info envview.RunningScriptInfo) {
		if a.host.StopProjectScript != nil {
			a.host.StopProjectScript(sid, info.JobID)
		}
	}
	ctx.OnEditScript = func(sc corescripts.ProjectScript) {
		if a.host.OpenScriptEditor != nil {
			a.host.OpenScriptEditor(projectID, sc.ID)
			a.focusMainWindowIf(fromPopout)
			return
		}
		if a.host.OpenScriptsSettings != nil {
			a.host.OpenScriptsSettings(projectID)
			a.focusMainWindowIf(fromPopout)
		}
	}
	ctx.OnAddScript = func() {
		if a.host.OpenScriptsSettings != nil {
			a.host.OpenScriptsSettings(projectID)
			a.focusMainWindowIf(fromPopout)
		}
	}
	ctx.OnImportScript = func(cand corescripts.ProjectScript) {
		if (a.app.RT == nil || a.app.RT.Ext == nil || a.app.RT.Ext.Scripts == nil) || strings.TrimSpace(projectID) == "" {
			return
		}
		cur, _ := a.app.RT.Ext.Scripts.EffectiveForProject(projectID)
		filtered := corescripts.FilterImportableScripts(cur, []corescripts.ProjectScript{cand})
		if len(filtered) > 0 {
			if err := a.app.RT.Ext.Scripts.SetForProject(projectID, append(cur, filtered...), ""); err != nil {
				a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
		}
	}
	ctx.Jobs.OnOpen = func(targetSID, jobID string) {
		if runInfo != nil && runInfo.JobID != "" && runInfo.JobID == jobID {
			if a.host.RevealProjectScript != nil {
				a.host.RevealProjectScript(targetSID, jobID)
				return
			}
		}
		if a.host.OpenTasksPanel != nil {
			a.host.OpenTasksPanel(jobID)
			a.focusMainWindowIf(fromPopout)
		}
	}
	ctx.Jobs.OnStop = func(_, jobID string) {
		if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.BgJobs != nil {
			if err := a.app.RT.Ext.BgJobs.Kill(jobID, false); err != nil {
				a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
		}
	}
	ctx.OnCancelWakeup = func(targetSID, wakeID string) {
		if a.app.RT != nil && a.app.RT.Ext != nil && a.app.RT.Ext.Wakeups != nil {
			if _, ok := a.app.RT.Ext.Wakeups.Delete(targetSID, wakeID); !ok {
				msg := "Failed to cancel scheduled wakeup: task not found or already finished"
				lowLoc := strings.TrimSpace(strings.ToLower(loc))
				if lowLoc == "" || strings.HasPrefix(lowLoc, "zh") {
					msg = "取消定时唤醒失败：任务不存在或已结束"
				}
				a.app.PushToast(ui.Toast{Title: msg, Type: "error"})
			}
		}
	}
	ctx.OnOpenTrace = func(targetSID string) {
		if a.host.OpenTracePanel != nil {
			a.host.OpenTracePanel(targetSID)
			a.focusMainWindowIf(fromPopout)
		}
	}
	return ctx
}

func (a *view) populateEnvironmentOverviewCtx(ctx *envreg.ProviderContext, loc string, m locales.Messages, sid string, host envview.Host) {
	if ctx == nil {
		return
	}
	fromPopout := a.app.WindowPopout() != nil
	if a.host.OpenGitPanel != nil || a.host.OpenFilesPanel != nil || a.host.LaunchPanelKind != nil {
		ctx.QuickPanelsEnabled = true
	}
	if host.GitStatus != nil && host.GitStatus.IsRepo {
		ctx.ReviewBadgeCount = len(host.GitStatus.Changes)
	}
	ctx.OnOpenReview = func() {
		if a.host.OpenGitPanel != nil {
			a.host.OpenGitPanel()
		} else if a.host.LaunchPanelKind != nil {
			a.host.LaunchPanelKind(state.PanelGit)
		}
		a.focusMainWindowIf(fromPopout)
	}
	ctx.OnOpenFiles = func() {
		if a.host.OpenFilesPanel != nil {
			a.host.OpenFilesPanel()
		} else if a.host.LaunchPanelKind != nil {
			a.host.LaunchPanelKind(state.PanelFiles)
		}
		a.focusMainWindowIf(fromPopout)
	}
	ctx.OnOpenTerminal = func() {
		if a.host.LaunchPanelKind != nil {
			a.host.LaunchPanelKind(state.PanelTerminal)
		} else if a.host.TogglePanelKindShortcut != nil {
			a.host.TogglePanelKindShortcut(state.PanelTerminal)
		}
		a.focusMainWindowIf(fromPopout)
	}
	if a.host.OpenPluginMarket != nil {
		ctx.OnOpenPluginMarket = func() {
			a.host.OpenPluginMarket()
			a.focusMainWindowIf(fromPopout)
		}
	}

	var plugSnap state.StartPanePluginSnapshot
	if a.host.CollectStartPanePlugins != nil {
		plugSnap = a.host.CollectStartPanePlugins(sid, host.CWD, m)
	}
	ctx.PluginEntries = a.buildOverviewPluginEntries(loc, m, plugSnap, fromPopout)
	ctx.Subagents = a.collectOverviewSubagents(sid, plugSnap)
	ctx.SideQuestions = a.collectOverviewSideQuestions(sid)
	var sv *state.SessionView
	if sid != "" {
		sv = a.app.Views[sid]
	}
	ctx.Skills = collectOverviewSkillsUsed(sv, host.CWD)

	if a.host.OpenSubagentTask != nil {
		ctx.OnOpenSubagent = func(targetSID, taskID string) {
			a.host.OpenSubagentTask(targetSID, taskID)
			a.focusMainWindowIf(fromPopout)
		}
	}
	if a.host.LaunchPanelKind != nil {
		ctx.OnOpenAllSubagents = func() {
			a.host.LaunchPanelKind(state.PanelTabKind("subagents"))
			a.focusMainWindowIf(fromPopout)
		}
	}
	if a.host.OpenSideChatSession != nil {
		ctx.OnOpenSideQuestion = func(parentID, sideID string) {
			a.host.OpenSideChatSession(parentID, sideID)
			a.focusMainWindowIf(fromPopout)
		}
	}
	if a.host.OpenFilePreview != nil {
		ctx.OnOpenSkillFile = func(fp string) {
			a.host.OpenFilePreview(fp)
			a.focusMainWindowIf(fromPopout)
		}
	}
}

func (a *view) buildOverviewPluginEntries(loc string, m locales.Messages, plugSnap state.StartPanePluginSnapshot, fromPopout bool) []envreg.PluginMenuEntry {
	var out []envreg.PluginMenuEntry
	lowLoc := strings.TrimSpace(strings.ToLower(loc))
	zh := lowLoc == "" || strings.HasPrefix(lowLoc, "zh")
	if a.host.LaunchPanelKind != nil {
		addBuiltIn := func(kind state.PanelTabKind, zhTitle, enTitle string, ic *ui.SVG) {
			title := enTitle
			if zh {
				title = zhTitle
			}
			k := kind
			out = append(out, envreg.PluginMenuEntry{
				Key:   string(k),
				Title: title,
				Icon:  ic,
				Group: "panel",
				OnClick: func() {
					a.host.LaunchPanelKind(k)
					a.focusMainWindowIf(fromPopout)
				},
			})
		}
		if a.host.PluginPanelSpecs != nil {
			for _, pt := range a.host.PluginPanelSpecs(m) {
				if pt.Kind == "" {
					continue
				}
				k := state.PanelTabKind(pt.Kind)
				ic := pt.Icon
				if ic == nil {
					ic = icons.Puzzle
				}
				title := strings.TrimSpace(pt.Title)
				if title == "" {
					title = string(k)
				}
				out = append(out, envreg.PluginMenuEntry{
					Key:   string(k),
					Title: title,
					Icon:  ic,
					Group: "panel",
					OnClick: func() {
						a.host.LaunchPanelKind(k)
						a.focusMainWindowIf(fromPopout)
					},
				})
			}
		}
		addBuiltIn(state.PanelTasks, "后台任务", "Background Tasks", icons.Activity)
		addBuiltIn(state.PanelTrace, "执行轨迹", "Execution Trace", icons.History)
	}
	if a.host.OpenRailPage != nil {
		for _, raw := range plugSnap.RailPages {
			pg := raw
			out = append(out, envreg.PluginMenuEntry{
				Key:   "page-" + pg.ID,
				Title: pg.Title,
				Icon:  pg.Icon,
				Group: "page",
				OnClick: func() {
					a.host.OpenRailPage(pg.ID)
					a.focusMainWindowIf(fromPopout)
				},
			})
		}
	}
	return out
}

func (a *view) collectOverviewSubagents(sid string, plugSnap state.StartPanePluginSnapshot) []envreg.SubagentItem {
	seen := map[string]struct{}{}
	var out []envreg.SubagentItem
	for _, raw := range plugSnap.Subagents {
		seen[raw.SessionID] = struct{}{}
		out = append(out, envreg.SubagentItem{
			TaskID:    raw.TaskID,
			SessionID: raw.SessionID,
			Title:     raw.Title,
			Agent:     raw.Agent,
			Elapsed:   raw.Elapsed,
			Running:   raw.Running,
			Failed:    raw.Status == "failed" || raw.Status == "error",
		})
	}
	if sid != "" {
		for _, s := range a.app.Sessions {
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
			sv := a.app.Views[s.ID]
			running := sv != nil && sv.Loading
			out = append(out, envreg.SubagentItem{
				SessionID: s.ID,
				Title:     title,
				Running:   running,
			})
		}
	}
	return out
}

func (a *view) collectOverviewSideQuestions(sid string) []envreg.SideQuestionItem {
	if sid == "" {
		return nil
	}
	var out []envreg.SideQuestionItem
	for _, s := range a.app.Sessions {
		if s.Archived || s.ParentID() != sid || strings.TrimSpace(s.Owner) != "plume.side-chat" {
			continue
		}
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = s.ID
		}
		sv := a.app.Views[s.ID]
		running := sv != nil && sv.Loading
		out = append(out, envreg.SideQuestionItem{
			SessionID: s.ID,
			Title:     title,
			Running:   running,
		})
	}
	return out
}

func (a *view) pluginEnvironmentSections(m locales.Messages, host envview.Host, projectID string) []envview.SectionSnapshot {
	if a == nil || a.host.EnvironmentSections == nil {
		return nil
	}
	isChild := false
	if s, ok := a.app.FindSession(host.SessionID); ok {
		isChild = isHiddenSubsessionSummary(s)
	}
	raw := a.host.EnvironmentSections(stateplugins.EnvironmentSectionReq{
		SessionID: host.SessionID,
		CWD:       host.CWD,
		ProjectID: projectID,
		IsChild:   isChild,
	}, m)
	if len(raw) == 0 {
		return nil
	}
	out := make([]envview.SectionSnapshot, 0, len(raw))
	for _, sec := range raw {
		if sec.ID == "" {
			continue
		}
		if sec.Place == "" {
			sec.Place = envview.PlaceBackground
		}
		out = append(out, sec)
	}
	return out
}

func mergeEnvironmentSections(base, extra []envview.SectionSnapshot) []envview.SectionSnapshot {
	if len(extra) == 0 {
		return base
	}
	merged := make([]envview.SectionSnapshot, len(base), len(base)+len(extra))
	copy(merged, base)
	for _, sec := range extra {
		replaced := false
		for i := range merged {
			if merged[i].ID == sec.ID {
				merged[i] = sec
				replaced = true
				break
			}
		}
		if !replaced {
			merged = append(merged, sec)
		}
	}
	return envview.SortSections(merged)
}

func (a *view) buildEnvironmentToggle() {
	mainWin := a.app.MainWindow()
	a.buildEnvironmentToggleWithState(a.app.CurrentID, "", true, &mainWin.EnvCard, &mainWin.EnvRuntime)
}

func (a *view) buildEnvironmentToggleFor(sessionID, keyPrefix string, focused bool) {
	mainWin := a.app.MainWindow()
	a.buildEnvironmentToggleWithState(sessionID, keyPrefix, focused, &mainWin.EnvCard, &mainWin.EnvRuntime)
}

func (a *view) buildEnvironmentToggleForPane(cp *state.ChatPane) {
	if cp != nil && cp.SessionID != "" {
		a.buildEnvironmentToggleWithState(cp.SessionID, cp.ID+"-", true, a.app.EnvCardStateFor(cp), a.app.EnvRuntimeStateFor(cp))
	}
}

func (a *view) buildEnvironmentToggleWithState(sessionID, keyPrefix string, focused bool, envState *envview.State, envRt *envview.RuntimeState) {
	if sessionID == "" {
		return
	}
	mainWin := a.app.MainWindow()
	if envState == nil {
		envState = &mainWin.EnvCard
	}
	if envRt == nil {
		envRt = &mainWin.EnvRuntime
	}
	loc := ui.Untrack(ui.Current().Locale)
	m := locales.In(loc)
	sv := a.app.Views[sessionID]
	host := a.environmentHostFor(m, sessionID, sv, envState, envRt, false)
	ctx := a.environmentProviderCtx(loc, m, host, envState, envRt, false)
	reg := a.ensureEnvRegistry()
	extra := a.pluginEnvironmentSections(m, host, ctx.ProjectID)
	if len(extra) == 0 && keyPrefix == "" && focused && envState == &mainWin.EnvCard {
		reg.BuildToggle(ctx)
		return
	}
	ordered := reg.Providers()
	snaps := make([]envview.SectionSnapshot, 0, len(ordered)+len(extra))
	for _, prov := range ordered {
		snaps = append(snaps, envview.SectionSnapshot{
			ID:        prov.ID(),
			Place:     prov.Place(),
			Order:     prov.Order(),
			Label:     prov.Title(ctx),
			Attention: strings.TrimSpace(prov.Attention(ctx)),
		})
	}
	envview.BuildToggleScoped(m, envState, host, mergeEnvironmentSections(snaps, extra), keyPrefix, focused)
}

func (a *view) buildEnvironmentCard(sv *state.SessionView, width float32) {
	curWin := a.app.CurrentWindow()
	renderPane := curWin.RenderPane
	c := ui.Current()
	win := a.app.WindowForPane(renderPane)
	envState := &win.EnvCard
	envRt := &win.EnvRuntime
	dockSlot, hasPaneHost := envState.DockedActive, renderPane != nil
	if _, changed := envState.SyncStageWidthQuiet(width); changed {
		c.Post(envState.Touch)
	}
	if dockSlot {
		a.buildDockedEnvironmentCardLive(c, renderPane, envState, envRt)
		return
	}
	sid := a.app.CurrentID
	if renderPane != nil && renderPane.SessionID != "" {
		sid = renderPane.SessionID
	} else if sv != nil && sv.Id != "" {
		sid = sv.Id
	}
	if sid == "" || sv == nil {
		return
	}

	ui.DynamicOn(func() uint64 {
		return a.watchEnvCardSig(c, win, sid, sv, envState, envRt, dockSlot, hasPaneHost)
	}, func(sig uint64) {
		if sig == 0 {
			if !dockSlot && !envState.DockedActive {
				envState.ResetForSession(sid, a.app.SessionCWD(sid))
				envState.LastCardHeight = 0
				envState.OverlayVisible = false
				envRt.CloseMenus()
			}
			return
		}
		loc := ui.Untrack(c.Locale)
		m := locales.In(loc)
		host := a.environmentHostFor(m, sid, sv, envState, envRt, true)
		host.Mode = envview.ResolveCardMode(envState.LastStageWidth)
		ctx := a.environmentProviderCtx(loc, m, host, envState, envRt, true)
		reg := a.ensureEnvRegistry()
		sections := mergeEnvironmentSections(reg.BuildSections(ctx), a.pluginEnvironmentSections(m, host, ctx.ProjectID))
		envview.BuildCard(m, envState, host, width, sections)
	})
}

func (a *view) buildEnvironmentOverlays(win *state.WindowScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	if a.app.CurrentID == "" {
		win.EnvCard.CloseMenus()
		win.EnvRuntime.CloseMenus()
		return
	}
	a.buildEnvironmentOverlaysFor(a.app.ActivePane())
}

func (a *view) buildEnvironmentOverlaysFor(cp *state.ChatPane) {
	sid := a.app.CurrentID
	if cp != nil && cp.SessionID != "" {
		sid = cp.SessionID
	}
	envState := a.app.EnvCardStateFor(cp)
	envRt := a.app.EnvRuntimeStateFor(cp)
	if sid == "" || envState == nil {
		return
	}
	build := func() {
		loc := ui.Untrack(ui.Current().Locale)
		m := locales.In(loc)
		host := a.environmentHostFor(m, sid, a.app.Views[sid], envState, envRt, true)
		ctx := a.environmentProviderCtx(loc, m, host, envState, envRt, true)
		reg := a.ensureEnvRegistry()
		sections := mergeEnvironmentSections(reg.BuildSections(ctx), a.pluginEnvironmentSections(m, host, ctx.ProjectID))
		reg.BuildOverlays(ctx, sections)
	}
	if envState.OpenInMenu {
		ui.DynamicOn(a.app.Signals.Signal(kit.DomainEditors).Get, func(uint64) { build() })
		return
	}
	build()
}
