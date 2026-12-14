// panel_terminal_exec_ops.go 提供托管终端执行器的 UI 主线程直跑入口、异步派发、安全 runOnUI、StopTab/RevealTab/CloseByTagImmediate 与退出清理回调。
package terminal

import (
	"context"
	"strings"

	"plume/internal/app/state/kit"
	"plume/internal/core/agent/runtime/bgjobs"
)

type closedTabRef struct {
	sessionID  string
	panelTabID int
}

// RunFromUI 在 UI 主线程直接同步派发命令，绝不经 Update+<-done 阻塞，彻底避免主线程死锁。
func (e *Executor) RunFromUI(ctx context.Context, opts bgjobs.TerminalRunOptions) (bgjobs.TerminalRunResult, error) {
	return e.runInternal(ctx, opts, true, nil)
}

// RunFromUIWithExit 同 RunFromUI，额外绑定退出清理回调（用于脚本退出时自动清理 RunningScripts）。
func (e *Executor) RunFromUIWithExit(ctx context.Context, opts bgjobs.TerminalRunOptions, onExit func(tabID string, exitCode int)) (bgjobs.TerminalRunResult, error) {
	return e.runInternal(ctx, opts, true, onExit)
}

// RunAsync 在后台协程异步执行 Run，完成后通过安全 UI 投递将结果回调给 onDone。
func (e *Executor) RunAsync(ctx context.Context, opts bgjobs.TerminalRunOptions, onDone func(bgjobs.TerminalRunResult, error)) {
	e.RunAsyncWithExit(ctx, opts, nil, onDone)
}

// RunAsyncWithExit 同 RunAsync，支持同时注册退出清理回调 onExit 与启动完成回调 onDone。
func (e *Executor) RunAsyncWithExit(
	ctx context.Context,
	opts bgjobs.TerminalRunOptions,
	onExit func(tabID string, exitCode int),
	onDone func(bgjobs.TerminalRunResult, error),
) {
	runCtx := ctx
	if runCtx == nil {
		if e.rt != nil && e.rt.LifeCtx != nil {
			runCtx = e.rt.LifeCtx
		} else {
			runCtx = context.Background()
		}
	}
	go func() {
		res, err := e.runInternal(runCtx, opts, false, onExit)
		if onDone == nil || e.lifeErr() != nil {
			return
		}
		e.postOnUI(func() {
			onDone(res, err)
		})
	}()
}

// RevealTab 在 UI 主线程直接同步将指定托管终端标签切至前台显示（不走 Update+<-done）。
func (e *Executor) RevealTab(sessionID, tabID string) {
	e.revealInternal(sessionID, tabID, true)
}

// CloseByTagImmediate 在 UI 主线程同步关闭底层 PTY 并当帧立即摘除目标会话下带指定 tag 的全部托管标签。
func (e *Executor) CloseByTagImmediate(sessionID, tag string) {
	e.closeByTagInternal(sessionID, tag, true)
}

// CloseByTagOnUI 等价于 CloseByTagImmediate，供明确处于 UI 主线程的归档/删除路径直接同步摘除标签。
func (e *Executor) CloseByTagOnUI(sessionID, tag string) {
	e.CloseByTagImmediate(sessionID, tag)
}

// StopTab 停止并关闭指定托管终端标签（元数据与 PTY 同步释放，UI 摘除非阻塞投递，主线程或后台线程调用均绝不死锁）。
func (e *Executor) StopTab(sessionID, tabID string) error {
	return e.stopTabInternal(sessionID, tabID, false)
}

// StopTabImmediate 在 UI 主线程同步停止指定托管终端并当帧立即从界面摘除标签。
func (e *Executor) StopTabImmediate(sessionID, tabID string) error {
	return e.stopTabInternal(sessionID, tabID, true)
}

func (e *Executor) revealInternal(sessionID, tabID string, onUI bool) {
	e.mu.Lock()
	mt := e.tabs[tabID]
	if mt == nil || mt.closed {
		e.mu.Unlock()
		return
	}
	panelTabID := mt.panelTabID
	sid := sessionID
	if sid == "" {
		sid = mt.sessionID
	}
	e.mu.Unlock()
	if !e.boundUI {
		return
	}
	apply := func() {
		targetSID := strings.TrimSpace(sid)
		if targetSID == "" && e.currentID != nil {
			targetSID = e.currentID()
		}
		if e.host.RevealTab != nil && panelTabID > 0 {
			e.host.RevealTab(targetSID, panelTabID)
		}
		if e.host.OnPersistNeeded != nil && panelTabID > 0 {
			e.host.OnPersistNeeded(panelTabID)
		}
		if e.signals != nil {
			e.signals.Notify(kit.DomainPanel)
		}
	}
	if onUI {
		apply()
		return
	}
	e.postOnUI(apply)
}

func (e *Executor) closeByTagInternal(sessionID, tag string, onUI bool) {
	cleanTag := strings.TrimSpace(tag)
	if cleanTag == "" {
		return
	}
	var matched []*managedTermTab
	var exits []exitDispatch
	e.mu.Lock()
	for id, mt := range e.tabs {
		if mt.tag != cleanTag {
			continue
		}
		if sessionID != "" && mt.sessionID != sessionID {
			continue
		}
		mt.closed = true
		delete(e.tabs, id)
		if mt.panelTabID != 0 {
			delete(e.byPanelID, mt.panelTabID)
		}
		closeWatchSignal(mt)
		if d, ok := e.takeTabExitLocked(mt, -1); ok {
			exits = append(exits, d)
		}
		matched = append(matched, mt)
	}
	e.mu.Unlock()
	if len(matched) == 0 {
		return
	}

	closedRefs := make([]closedTabRef, 0, len(matched))
	for _, mt := range matched {
		if mt.panelTabID != 0 {
			sid := mt.sessionID
			if sid == "" {
				sid = sessionID
			}
			closedRefs = append(closedRefs, closedTabRef{sessionID: sid, panelTabID: mt.panelTabID})
		}
		if mt.term != nil {
			// 强制关闭归档/删除标签的底层 PTY，清理阶段忽略已关闭句柄错误。
			_ = mt.term.Close()
		}
	}
	for _, ex := range exits {
		e.dispatchExitCallback(ex.sessionID, ex.tabID, ex.exitCode, ex.onExit, onUI)
	}
	if !e.boundUI {
		return
	}
	apply := func() {
		e.detachClosedTabsOnUI(closedRefs)
	}
	if onUI {
		apply()
		return
	}
	e.postOnUI(apply)
}

func (e *Executor) stopTabInternal(sessionID, tabID string, onUI bool) error {
	cleanID := strings.TrimSpace(tabID)
	if cleanID == "" {
		return ErrTabNotFound
	}
	e.mu.Lock()
	mt := e.tabs[cleanID]
	if mt == nil || (sessionID != "" && mt.sessionID != sessionID) {
		e.mu.Unlock()
		return ErrTabNotFound
	}
	mt.closed = true
	delete(e.tabs, cleanID)
	if mt.panelTabID != 0 {
		delete(e.byPanelID, mt.panelTabID)
	}
	closeWatchSignal(mt)
	exitItem, hasExit := e.takeTabExitLocked(mt, -1)
	panelID := mt.panelTabID
	targetSession := mt.sessionID
	term := mt.term
	e.mu.Unlock()

	var closeErr error
	if term != nil {
		closeErr = term.Close()
	}
	if hasExit {
		e.dispatchExitCallback(exitItem.sessionID, exitItem.tabID, exitItem.exitCode, exitItem.onExit, onUI)
	}
	if e.boundUI && panelID != 0 {
		closedRefs := []closedTabRef{{sessionID: targetSession, panelTabID: panelID}}
		apply := func() {
			e.detachClosedTabsOnUI(closedRefs)
		}
		if onUI {
			apply()
		} else {
			e.postOnUI(apply)
		}
	}
	return closeErr
}

// cleanupManagedByPanelID 在 Leaf.Dispose(tabID) 时回收对应托管终端元数据与退出监听（幂等，仅主线程调用）。
func (e *Executor) cleanupManagedByPanelID(tabID int) {
	if e == nil || tabID <= 0 {
		return
	}
	e.mu.Lock()
	mt := e.byPanelID[tabID]
	if mt == nil {
		e.mu.Unlock()
		return
	}
	mt.closed = true
	delete(e.byPanelID, tabID)
	delete(e.tabs, mt.tabID)
	closeWatchSignal(mt)
	exitItem, hasExit := e.takeTabExitLocked(mt, -1)
	e.mu.Unlock()
	if hasExit {
		e.dispatchExitCallback(exitItem.sessionID, exitItem.tabID, exitItem.exitCode, exitItem.onExit, true)
	}
}

type exitDispatch struct {
	sessionID string
	tabID     string
	exitCode  int
	onExit    func(tabID string, exitCode int)
}

func (e *Executor) armTabExitCallback(mt *managedTermTab, onExit func(tabID string, exitCode int)) {
	e.mu.Lock()
	mt.exitGen++
	mt.onExit = onExit
	needWatch := (onExit != nil || e.onTabExit != nil) && !mt.nativeExitHooked && mt.term != nil && !mt.watchingDone && !mt.closed
	var stopCh chan struct{}
	if needWatch {
		mt.watchingDone = true
		if mt.stopWatch == nil {
			mt.stopWatch = make(chan struct{})
		}
		stopCh = mt.stopWatch
	}
	e.mu.Unlock()
	if needWatch {
		go e.watchTabDone(mt, stopCh)
	}
}

func (e *Executor) watchTabDone(mt *managedTermTab, stopCh <-chan struct{}) {
	doneCh := mt.term.Done()
	lifeDone := e.lifeDone()
	select {
	case <-doneCh:
		e.handleNaturalTabExit(mt.tabID, -1, false)
	case <-stopCh:
	case <-lifeDone:
	}
}

func (e *Executor) handleNaturalTabExit(tabID string, code int, onUI bool) {
	e.mu.Lock()
	mt := e.tabs[tabID]
	if mt == nil {
		e.mu.Unlock()
		return
	}
	mt.closed = true
	delete(e.tabs, tabID)
	if mt.panelTabID != 0 {
		delete(e.byPanelID, mt.panelTabID)
	}
	closeWatchSignal(mt)
	exitItem, hasExit := e.takeTabExitLocked(mt, code)
	e.mu.Unlock()
	if hasExit {
		e.dispatchExitCallback(exitItem.sessionID, exitItem.tabID, exitItem.exitCode, exitItem.onExit, onUI)
	}
}

func (e *Executor) takeTabExitLocked(mt *managedTermTab, code int) (exitDispatch, bool) {
	if mt.exitGen == 0 || mt.exitFiredGen == mt.exitGen {
		return exitDispatch{}, false
	}
	mt.exitFiredGen = mt.exitGen
	cb := mt.onExit
	mt.onExit = nil
	if cb == nil && e.onTabExit == nil {
		return exitDispatch{}, false
	}
	return exitDispatch{
		sessionID: mt.sessionID,
		tabID:     mt.tabID,
		exitCode:  code,
		onExit:    cb,
	}, true
}

func (e *Executor) dispatchExitCallback(sessionID, tabID string, exitCode int, onExit func(tabID string, exitCode int), onUI bool) {
	e.mu.Lock()
	globalExit := e.onTabExit
	e.mu.Unlock()
	if onExit == nil && globalExit == nil {
		return
	}
	fire := func() {
		if onExit != nil {
			onExit(tabID, exitCode)
		}
		if globalExit != nil {
			globalExit(sessionID, tabID, exitCode)
		}
	}
	if onUI {
		fire()
		return
	}
	e.postOnUI(fire)
}

func closeWatchSignal(mt *managedTermTab) {
	if mt.stopWatch == nil {
		return
	}
	select {
	case <-mt.stopWatch:
	default:
		close(mt.stopWatch)
	}
}
