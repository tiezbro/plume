// panel_terminal_exec_tabs.go 负责托管终端标签的空闲复用、后台创建、无确认摘除、命令派发与环境变量合并。
package terminal

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"strings"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/runtime/bgjobs"
)

func (e *Executor) detachClosedTabsLocked(sessionID string, panelIDs map[int]bool) {
	a := e.app
	for _, mtTab := range a.Panels.PanelTabs {
		if mtTab != nil && panelIDs[mtTab.Id] {
			mtTab.Gen++
			mtTab.Term = nil
		}
	}
	a.Panels.PanelTabs, a.Panels.ActivePanelTabID = filterPanelTabs(a.Panels.PanelTabs, a.Panels.ActivePanelTabID, panelIDs)
	if len(a.Panels.PanelTabs) == 0 {
		a.Panels.PanelOpen = false
		a.Panels.PanelHeader.Maximized = false
	}
	for sid, sp := range a.Panels.SessionPanels {
		if sp == nil || (sessionID != "" && sid != sessionID) {
			continue
		}
		for _, t := range sp.Tabs {
			if t != nil && panelIDs[t.Id] {
				t.Gen++
				t.Term = nil
			}
		}
		sp.Tabs, sp.ActiveTabID = filterPanelTabs(sp.Tabs, sp.ActiveTabID, panelIDs)
		if len(sp.Tabs) == 0 {
			sp.Open = false
		}
	}
	keptWins := a.Panels.PanelWindows[:0]
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil && pw.Tab != nil && panelIDs[pw.Tab.Id] {
			if pw.Win != nil {
				pw.Win.Close()
			}
			continue
		}
		keptWins = append(keptWins, pw)
	}
	a.Panels.PanelWindows = keptWins
	if e.host.WindowSyncer != nil {
		e.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
		e.host.WindowSyncer.NotifyPopoutWindows()
	}
	a.Signals.Notify(kit.DomainPanel)
}

func filterPanelTabs(tabs []*state.PanelTab, activeID int, remove map[int]bool) ([]*state.PanelTab, int) {
	if len(tabs) == 0 {
		return tabs, activeID
	}
	kept := make([]*state.PanelTab, 0, len(tabs))
	for _, t := range tabs {
		if t != nil && remove[t.Id] {
			continue
		}
		kept = append(kept, t)
	}
	if len(kept) == 0 {
		return kept, 0
	}
	if remove[activeID] {
		return kept, kept[0].Id
	}
	return kept, activeID
}

func (e *Executor) findIdleTab(ctx context.Context, sessionID string, onUI bool) (*managedTermTab, error) {
	if e.app != nil {
		var found *managedTermTab
		err := e.execUI(ctx, onUI, func() {
			var candidates []*state.PanelTab
			if sessionID == "" || sessionID == e.app.CurrentID {
				candidates = e.app.Panels.PanelTabs
			} else if sp := e.app.Panels.SessionPanels[sessionID]; sp != nil {
				candidates = sp.Tabs
			}
			e.mu.Lock()
			defer e.mu.Unlock()
			for _, pt := range candidates {
				if pt == nil || pt.Kind != state.PanelTerminal || pt.Exited {
					continue
				}
				if mt := e.byPanelID[pt.Id]; mt != nil {
					if !mt.closed && mt.tag == "" && !mt.busyWaiting && mt.term != nil && isTermIdle(mt.term, pt.Title, pt.Dir) {
						found = mt
						return
					}
					continue
				}
				if pt.Term == nil || !isTermIdle(pt.Term, pt.Title, pt.Dir) {
					continue
				}
				id := fmt.Sprintf("term-%d", pt.Id)
				mt := &managedTermTab{
					tabID: id, panelTabID: pt.Id, sessionID: sessionID,
					cwd: pt.Dir, title: pt.CustomTitle, dialect: e.detectDialect(),
					panelTab: pt, term: pt.Term, stopWatch: make(chan struct{}),
				}
				e.tabs[id] = mt
				e.byPanelID[pt.Id] = mt
				found = mt
				return
			}
		})
		if err != nil {
			return nil, err
		}
		return found, nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	for _, mt := range e.tabs {
		if mt.closed || mt.tag != "" || mt.busyWaiting || mt.term == nil {
			continue
		}
		if sessionID != "" && mt.sessionID != sessionID {
			continue
		}
		if isTermIdle(mt.term, "", mt.cwd) {
			return mt, nil
		}
	}
	return nil, nil
}

func (e *Executor) prepareReusedTab(ctx context.Context, mt *managedTermTab, opts bgjobs.TerminalRunOptions, onUI bool) error {
	e.mu.Lock()
	if opts.Title != "" {
		mt.title = opts.Title
	}
	if opts.CWD != "" {
		mt.cwd = opts.CWD
	}
	e.mu.Unlock()
	if e.app == nil {
		return nil
	}
	return e.execUI(ctx, onUI, func() {
		if mt.panelTab != nil && opts.Title != "" {
			mt.panelTab.CustomTitle = opts.Title
		}
		if opts.Reveal {
			a := e.app
			if opts.SessionID == "" || opts.SessionID == a.CurrentID {
				a.DropActiveStartTab()
				a.Panels.PanelOpen = true
				a.Panels.ActivePanelTabID = mt.panelTabID
			} else if sp := a.Panels.SessionPanels[opts.SessionID]; sp != nil {
				sp.Open = true
				sp.ActiveTabID = mt.panelTabID
			}
		}
		if e.host.WindowSyncer != nil {
			e.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
		}
		e.app.Signals.Notify(kit.DomainPanel)
	})
}

func (e *Executor) openManagedTab(ctx context.Context, opts bgjobs.TerminalRunOptions, dialect bgjobs.TerminalShellDialect, onUI bool) (*managedTermTab, error) {
	if e.app == nil {
		if e.createTerm == nil {
			return nil, fmt.Errorf("terminal factory unavailable")
		}
		termInst, err := e.createTerm(opts.CWD, opts.Env)
		if err != nil {
			return nil, err
		}
		id := fmt.Sprintf("term-%d", e.seq.Add(1))
		mt := &managedTermTab{
			tabID: id, sessionID: opts.SessionID, tag: strings.TrimSpace(opts.Tag),
			cwd: opts.CWD, title: opts.Title, dialect: dialect, term: termInst,
			stopWatch: make(chan struct{}),
		}
		e.mu.Lock()
		e.tabs[id] = mt
		e.mu.Unlock()
		return mt, nil
	}

	var (
		pt               *state.PanelTab
		ptID             int
		ptDir            string
		ptTitle          string
		termInst         ptyTerm
		nativeExitHooked bool
		openErr          error
	)
	err := e.execUI(ctx, onUI, func() {
		a := e.app
		a.Panels.NextPanelTabID++
		a.Panels.NextTerminalNum++
		pt = &state.PanelTab{
			Id:          a.Panels.NextPanelTabID,
			Kind:        state.PanelTerminal,
			Number:      a.Panels.NextTerminalNum,
			Dir:         opts.CWD,
			CustomTitle: strings.TrimSpace(opts.Title),
		}
		ptID = pt.Id
		ptDir = pt.Dir
		ptTitle = pt.CustomTitle
		tabID := fmt.Sprintf("term-%d", ptID)
		if e.createTerm != nil {
			termInst, openErr = e.createTerm(pt.Dir, opts.Env)
			if openErr != nil {
				return
			}
		} else {
			(&view{App: a, host: e.host.orEmpty()}).startTerminalWithEnvAndExit(pt, opts.Env, func(code int) {
				e.handleNaturalTabExit(tabID, code, true)
			})
			if pt.InitErr != "" || pt.Term == nil {
				openErr = fmt.Errorf("start terminal failed: %s", pt.InitErr)
				return
			}
			termInst = pt.Term
			nativeExitHooked = true
		}

		// Background（Reveal=false）：挂到目标会话标签列但不打开已收起的面板、不切走当前活跃标签。
		if opts.SessionID == "" || opts.SessionID == a.CurrentID {
			if opts.Reveal {
				a.Panels.PanelOpen = true
				a.InsertPanelTab(pt)
			} else {
				a.Panels.PanelTabs = append(a.Panels.PanelTabs, pt)
			}
			if e.host.WindowSyncer != nil {
				e.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
			}
			a.Signals.Notify(kit.DomainPanel)
			return
		}
		sp := a.EnsureSessionPanel(opts.SessionID)
		sp.Tabs = append(sp.Tabs, pt)
		if opts.Reveal {
			sp.Open = true
			sp.ActiveTabID = pt.Id
		}
	})
	if err != nil {
		return nil, err
	}
	if openErr != nil {
		return nil, openErr
	}
	if pt == nil {
		return nil, context.Canceled
	}

	id := fmt.Sprintf("term-%d", ptID)
	mt := &managedTermTab{
		tabID: id, panelTabID: ptID, sessionID: opts.SessionID,
		tag: strings.TrimSpace(opts.Tag), cwd: ptDir, title: ptTitle,
		dialect: dialect, panelTab: pt, term: termInst, nativeExitHooked: nativeExitHooked,
		stopWatch: make(chan struct{}),
	}
	e.mu.Lock()
	e.tabs[id] = mt
	e.byPanelID[ptID] = mt
	e.mu.Unlock()
	return mt, nil
}

func isTermIdle(term ptyTerm, panelTitle, dir string) bool {
	if term == nil {
		return false
	}
	select {
	case <-term.Done():
		return false
	default:
	}
	if panelTitle != "" && extractTerminalProcessNameForDir(panelTitle, dir) != "" {
		return false
	}
	if liveTitle := strings.TrimSpace(term.Title()); liveTitle != "" && extractTerminalProcessNameForDir(liveTitle, dir) != "" {
		return false
	}
	return true
}

func sendTerminalCommand(term ptyTerm, cmdline string) {
	if term == nil || strings.TrimSpace(cmdline) == "" {
		return
	}
	if strings.ContainsAny(cmdline, "\r\n") {
		term.Paste(cmdline)
		term.Send([]byte("\r"))
		return
	}
	term.Send([]byte(cmdline + "\r"))
}

func mergeTerminalEnv(base []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return base
	}
	ci := runtime.GOOS == "windows"
	m := make(map[string]string, len(base)+len(extra))
	for _, kv := range base {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			m[kv[:idx]] = kv[idx+1:]
		}
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if ci {
			for existing := range m {
				if existing != k && strings.EqualFold(existing, k) {
					delete(m, existing)
				}
			}
		}
		m[k] = extra[k]
	}
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}
