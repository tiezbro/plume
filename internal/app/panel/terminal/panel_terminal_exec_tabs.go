// panel_terminal_exec_tabs.go 负责托管终端标签的空闲复用、后台创建、无确认摘除、命令派发与环境变量合并。
package terminal

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"strings"

	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/runtime/bgjobs"
)

func (e *Executor) detachClosedTabsOnUI(closed []closedTabRef) {
	for _, item := range closed {
		if st := e.host.tab(item.panelTabID); st != nil {
			st.Gen++
			if st.Term != nil {
				// 底层 PTY 已在释放阶段关闭，此处兜底清理并忽略重复关闭错误。
				_ = st.Term.Close()
				st.Term = nil
			}
			delete(e.host.tabs, item.panelTabID)
		}
		if e.host.CloseTab != nil && item.panelTabID > 0 {
			e.host.CloseTab(item.sessionID, item.panelTabID)
		}
	}
	if e.host.NotifyPopoutWindows != nil {
		e.host.NotifyPopoutWindows()
	}
	if e.signals != nil {
		e.signals.Notify(kit.DomainPanel)
	}
}

func (e *Executor) findIdleTab(ctx context.Context, sessionID string, onUI bool) (*managedTermTab, error) {
	if e.boundUI {
		var found *managedTermTab
		err := e.execUI(ctx, onUI, func() {
			curSID := ""
			if e.currentID != nil {
				curSID = e.currentID()
			}
			sid := strings.TrimSpace(sessionID)
			if sid == "" {
				sid = curSID
			}
			ids := e.host.sessionTabIDs(sid, curSID)
			e.mu.Lock()
			defer e.mu.Unlock()
			for _, id := range ids {
				st := e.host.tab(id)
				if st == nil || st.Exited {
					continue
				}
				if mt := e.byPanelID[id]; mt != nil {
					if !mt.closed && mt.tag == "" && !mt.busyWaiting && mt.term != nil && isTermIdle(mt.term, st.Title, st.Dir) {
						found = mt
						return
					}
					continue
				}
				if st.Term == nil || !isTermIdle(st.Term, st.Title, st.Dir) {
					continue
				}
				tabID := fmt.Sprintf("term-%d", id)
				mt := &managedTermTab{
					tabID:      tabID,
					panelTabID: id,
					sessionID:  sessionID,
					cwd:        st.Dir,
					title:      st.CustomTitle,
					dialect:    e.detectDialect(),
					term:       st.Term,
					stopWatch:  make(chan struct{}),
				}
				e.tabs[tabID] = mt
				e.byPanelID[id] = mt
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
	if !e.boundUI {
		return nil
	}
	return e.execUI(ctx, onUI, func() {
		if st := e.host.tab(mt.panelTabID); st != nil && opts.Title != "" {
			st.CustomTitle = opts.Title
		}
		if opts.Reveal && e.host.RevealTab != nil && mt.panelTabID > 0 {
			sid := strings.TrimSpace(opts.SessionID)
			if sid == "" && e.currentID != nil {
				sid = e.currentID()
			}
			e.host.RevealTab(sid, mt.panelTabID)
		}
		if e.host.OnPersistNeeded != nil && mt.panelTabID > 0 {
			e.host.OnPersistNeeded(mt.panelTabID)
		}
		if e.signals != nil {
			e.signals.Notify(kit.DomainPanel)
		}
	})
}

func (e *Executor) openManagedTab(ctx context.Context, opts bgjobs.TerminalRunOptions, dialect bgjobs.TerminalShellDialect, onUI bool) (*managedTermTab, error) {
	if !e.boundUI {
		if e.createTerm == nil {
			return nil, fmt.Errorf("terminal factory unavailable")
		}
		termInst, err := e.createTerm(opts.CWD, opts.Env)
		if err != nil {
			return nil, err
		}
		id := fmt.Sprintf("term-%d", e.seq.Add(1))
		mt := &managedTermTab{
			tabID:     id,
			sessionID: opts.SessionID,
			tag:       strings.TrimSpace(opts.Tag),
			cwd:       opts.CWD,
			title:     opts.Title,
			dialect:   dialect,
			term:      termInst,
			stopWatch: make(chan struct{}),
		}
		e.mu.Lock()
		e.tabs[id] = mt
		e.mu.Unlock()
		return mt, nil
	}

	var (
		ptID             int
		ptDir            string
		ptTitle          string
		termInst         ptyTerm
		nativeExitHooked bool
		openErr          error
	)
	err := e.execUI(ctx, onUI, func() {
		sid := strings.TrimSpace(opts.SessionID)
		if sid == "" && e.currentID != nil {
			sid = e.currentID()
		}
		if e.createTerm != nil {
			termInst, openErr = e.createTerm(opts.CWD, opts.Env)
			if openErr != nil {
				return
			}
		}

		var ref statewf.PanelTabRef
		if e.host.EnsureTerminalTab != nil {
			var ok bool
			ref, ok = e.host.EnsureTerminalTab(sid, opts.CWD, opts.Reveal)
			if !ok || !ref.Valid() {
				if termInst != nil {
					// 因为分配标签失败需要回滚已预建的终端句柄，此处主动释放并忽略重复关闭错误。
					_ = termInst.Close()
					termInst = nil
				}
				openErr = fmt.Errorf("ensure terminal tab failed")
				return
			}
		} else {
			ref = e.host.allocLocalTabRef(sid)
		}

		st := e.host.ensureTab(ref)
		if st.Term != nil {
			// 因为宿主可能在 EnsureTerminalTab 中提前拉起了默认终端，先释放并忽略已关闭句柄错误，再以目标环境变量与退出钩子重启。
			st.Gen++
			_ = st.Term.Close()
			st.Term = nil
		}
		if owner := ref.Owner.Normalized(); owner != (statewf.PanelOwnerKey{}) {
			st.Owner = owner
		}
		if strings.TrimSpace(st.Owner.SessionID) == "" && sid != "" {
			st.Owner = st.Owner.WithSession(sid)
		}
		st.Dir = opts.CWD
		st.DirIsFallbackHome = false
		st.CustomTitle = strings.TrimSpace(opts.Title)

		ptID = st.ID
		ptDir = st.Dir
		ptTitle = st.CustomTitle
		tabID := fmt.Sprintf("term-%d", ptID)

		if e.createTerm == nil {
			e.startTermTab(st, opts.Env, func(code int) {
				e.handleNaturalTabExit(tabID, code, true)
			})
			if st.InitErr != "" || st.Term == nil {
				openErr = fmt.Errorf("start terminal failed: %s", st.InitErr)
				delete(e.host.tabs, ptID)
				if e.host.CloseTab != nil {
					e.host.CloseTab(sid, ptID)
				}
				ptID = 0
				return
			}
			termInst = st.Term
			nativeExitHooked = true
		}

		if e.host.OnPersistNeeded != nil {
			e.host.OnPersistNeeded(ptID)
		}
		if e.signals != nil {
			e.signals.Notify(kit.DomainPanel)
		}
	})
	if err != nil {
		return nil, err
	}
	if openErr != nil {
		return nil, openErr
	}
	if ptID == 0 {
		return nil, context.Canceled
	}

	id := fmt.Sprintf("term-%d", ptID)
	mt := &managedTermTab{
		tabID:            id,
		panelTabID:       ptID,
		sessionID:        opts.SessionID,
		tag:              strings.TrimSpace(opts.Tag),
		cwd:              ptDir,
		title:            ptTitle,
		dialect:          dialect,
		term:             termInst,
		nativeExitHooked: nativeExitHooked,
		stopWatch:        make(chan struct{}),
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
