// compact.go 负责手动 /compact（及 @compact）命令校验与后台异步压缩执行，及时更新转录压缩行与上下文多色估算。
package turnhost

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// IsCompactCommandInput 判断输入是否为 `/compact` 或 `@compact` 压缩命令。
func IsCompactCommandInput(trimmed string) bool {
	if inv, ok := commands.ParseInvocation(trimmed); ok && inv.Trigger == '/' && inv.Name == "compact" {
		return true
	}
	_, ok := ParseAtCompactCommand(trimmed)
	return ok
}

// ParseAtCompactCommand 解析 `@compact [说明]` 快捷别名（与主窗/独立窗按钮校验共享唯一事实源）。
func ParseAtCompactCommand(trimmed string) (string, bool) {
	return commands.ParseAtCompactCommand(trimmed)
}

// CompactExecRequest 描述单次会话上下文压缩（手动或空闲）传给统一执行器的入参。
type CompactExecRequest struct {
	SessionID    string
	WindowTokens int
	Manual       bool
	IdleOnly     bool
	Note         string
	LastReqAt    time.Time
	AfterSeq     int
	RunID        string
}

// CompactFn 执行一次会话上下文压缩（由上层经统一 TurnEngine.CompactSession 装配，对内置与外部引擎零区分）。
type CompactFn func(ctx context.Context, req CompactExecRequest) (compacted bool, run session.CompactionRun, est *session.ContextEstimate, err error)

// ManualCompactDeps 汇集手动压缩所需的宿主视图、统一压缩执行器、Toast 路由与异步刷新回调。
type ManualCompactDeps struct {
	App            *state.App
	View           *state.SessionView
	Agent          *agent.Kernel
	RunCompact     CompactFn
	WindowTokens   int
	Note           string
	HasAttachments bool
	ClearDraft     func()
	PushToast      func(ui.Toast)
	Update         func(func())
}

// IdleCompactDeps 汇集会话回归空闲后触发热缓存 L1 自动分叉压缩所需的依赖。
type IdleCompactDeps struct {
	App          *state.App
	View         *state.SessionView
	Agent        *agent.Kernel
	RunCompact   CompactFn
	WindowTokens int
	UsedTokens   int
	Pricing      *llm.ModelPricing
	Update       func(func())
}

func emitCompactToast(d ManualCompactDeps, t ui.Toast) {
	if d.PushToast != nil {
		d.PushToast(t)
		return
	}
	if d.App != nil {
		d.App.PushToast(t)
	}
}

func latestReplySeqAndFinishedAt(msgs []*state.ChatMessage) (int, time.Time) {
	afterSeq := -1
	var lastReqAt time.Time
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if afterSeq < 0 {
			afterSeq = msg.Seq
		}
		if !msg.Mine && !msg.FinishedAt.IsZero() {
			lastReqAt = msg.FinishedAt
			break
		}
	}
	return afterSeq, lastReqAt
}

// ExecuteCompactForSession 按目标 sessionID 解析会话视图、模型与专属草稿附件上下文，经统一 CompactFn 启动手动压缩。
func ExecuteCompactForSession(
	a *state.App,
	h *Host,
	sessionID string,
	note string,
	buildCompact func(sid string, mdl state.ComposerModel) CompactFn,
	clearDraft func(),
	pushToast func(ui.Toast),
) {
	if a == nil {
		return
	}
	view := sessionops.ResolveSessionView(a, sessionID)
	var runCompact CompactFn
	windowTokens := 128_000
	if view != nil && view.Id != "" {
		mdl, ok := a.ModelForSession(view.Id)
		if ok && mdl.ContextTokens > 0 {
			windowTokens = mdl.ContextTokens
		}
		if buildCompact != nil {
			runCompact = buildCompact(view.Id, mdl)
		}
	}
	RunManualCompaction(ManualCompactDeps{
		App:          a,
		View:         view,
		Agent:        a.RT.Agent,
		RunCompact:   runCompact,
		WindowTokens: windowTokens,
		Note:         note,
		ClearDraft:   clearDraft,
		PushToast:    pushToast,
		Update:       a.RT.DispatchFn(),
	})
}

// RunManualCompaction 校验运行态、加载/截断/并发压缩互斥与附件/引文限制，并经统一 RunCompact 执行手动上下文压缩。
func RunManualCompaction(d ManualCompactDeps) bool {
	if d.App == nil {
		return false
	}
	if d.View == nil || d.View.Id == "" {
		emitCompactToast(d, ui.Toast{Title: locales.CompactNothingToCompact()})
		return false
	}
	if d.RunCompact == nil {
		return false
	}
	if d.View.Disposed || d.View.Loading || d.View.Truncating || d.View.Cancel != nil || d.View.Compacting {
		emitCompactToast(d, ui.Toast{Title: locales.CompactBusyError(), Type: "error"})
		return false
	}
	hasAtt := d.HasAttachments || sessionops.SessionHasDraftAttachments(d.App, d.View.Id)
	if hasAtt {
		emitCompactToast(d, ui.Toast{Title: locales.CompactHasAttachmentError(), Type: "error"})
		return false
	}
	if d.ClearDraft != nil {
		d.ClearDraft()
	}
	windowTokens := d.WindowTokens
	if windowTokens <= 0 {
		windowTokens = 128_000
	}
	sid := d.View.Id
	if d.Agent != nil {
		// 手动压缩先抢占取消任何在途后台空闲压缩，防止竞态冲突弹错。
		d.Agent.DeliveryBus().CancelIdle(sid)
	}
	runID := fmt.Sprintf("cmp-manual-%d", time.Now().UnixNano())
	afterSeq, lastReqAt := latestReplySeqAndFinishedAt(d.View.Messages)
	trimmedNote := strings.TrimSpace(d.Note)
	d.View.Compacting = true
	d.View.CompactionRuns = append(d.View.CompactionRuns, session.CompactionRun{
		ID:       runID,
		At:       time.Now().UnixMilli(),
		AfterSeq: afterSeq,
		Manual:   true,
		Note:     trimmedNote,
		Status:   "running",
	})
	deskwin.NotifyPopoutWindows(d.App)
	notifyDomains(d.App, kit.DomainChat, kit.DomainComposer)
	var parentCtx context.Context
	if d.App.RT != nil {
		parentCtx = d.App.RT.LifeCtx
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	runCompact, rawNote := d.RunCompact, d.Note
	runWork := func() (bool, session.CompactionRun, *session.ContextEstimate, error) {
		return runCompact(parentCtx, CompactExecRequest{
			SessionID:    sid,
			WindowTokens: windowTokens,
			Manual:       true,
			Note:         rawNote,
			LastReqAt:    lastReqAt,
			AfterSeq:     afterSeq,
			RunID:        runID,
		})
	}
	apply := func(compacted bool, run session.CompactionRun, est *session.ContextEstimate, err error) {
		finishManualCompaction(d, sid, runID, compacted, run, est, err)
	}
	if d.Update == nil {
		compacted, run, est, err := runWork()
		apply(compacted, run, est, err)
		return true
	}
	doneTurn := d.App.RT.TrackTurn()
	go func() {
		defer doneTurn()
		compacted, run, est, err := runWork()
		d.Update(func() { apply(compacted, run, est, err) })
	}()
	return true
}

func finishManualCompaction(d ManualCompactDeps, sid, runID string, compacted bool, run session.CompactionRun, est *session.ContextEstimate, err error) {
	d.View.Compacting = false
	if d.View.Disposed || d.App.Views[sid] != d.View {
		return
	}
	filtered := d.View.CompactionRuns[:0]
	for _, r := range d.View.CompactionRuns {
		if r.ID != runID {
			filtered = append(filtered, r)
		}
	}
	d.View.CompactionRuns = filtered
	if err != nil {
		emitCompactToast(d, ui.Toast{Title: locales.CompactFailed(err.Error()), Type: "error"})
	} else if compacted {
		d.View.CompactionRuns = append(d.View.CompactionRuns, run)
		if est != nil {
			cp := *est
			d.View.ContextEstimate = &cp
		}
	} else {
		emitCompactToast(d, ui.Toast{Title: locales.CompactNothingToCompact()})
	}
	deskwin.NotifyPopoutWindows(d.App)
	notifyDomains(d.App, kit.DomainChat, kit.DomainComposer)
}

// ShouldScheduleIdleCompaction 判断指定窗口、定价分档与已用 token 是否达到空闲热缓存预压水位（≥75% 分档有效输入）。
func ShouldScheduleIdleCompaction(windowTokens, usedTokens int, pricing *llm.ModelPricing) bool {
	return agent.ShouldScheduleIdleCompaction(windowTokens, usedTokens, pricing)
}

// ScheduleIdleCompaction 在会话回归空闲且上下文达到热缓存预压水位（≥75% 分档有效输入）时，
// 经 DeliveryBus.OnIdleOrDefer + AcquireIdleJob 启动可抢占的 L1 热缓存后台分叉压缩；遇用户开口即让位，失败静默撤回。
func ScheduleIdleCompaction(d IdleCompactDeps) bool {
	if d.App == nil || d.View == nil || d.View.Id == "" || d.View.Disposed || d.Agent == nil || d.RunCompact == nil {
		return false
	}
	if d.View.Cancel != nil || d.View.Compacting || len(d.View.Queue) > 0 || len(d.View.Messages) <= 6 {
		return false
	}
	windowTokens := d.WindowTokens
	if windowTokens <= 0 {
		windowTokens = 128_000
	}
	if !ShouldScheduleIdleCompaction(windowTokens, d.UsedTokens, d.Pricing) {
		return false
	}
	afterSeq, lastReqAt := latestReplySeqAndFinishedAt(d.View.Messages)
	if lastReqAt.IsZero() {
		return false
	}
	sid := d.View.Id
	parentCtx := d.App.RT.LifeCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	runCompact := d.RunCompact
	startIdle := func() {
		// 再次校验视图未进入运行/压缩/弃置状态，防 OnIdle 滞后回调竞态。
		if d.View.Disposed || d.View.Cancel != nil || d.View.Compacting || d.View.Truncating || len(d.View.Queue) > 0 || d.App.Views[sid] != d.View {
			return
		}
		jobCtx, release, ok := d.Agent.DeliveryBus().AcquireIdleJob(parentCtx, sid)
		if !ok {
			return
		}
		applyResult := func(compacted bool, run session.CompactionRun, est *session.ContextEstimate) {
			// 此处在 UI 主线程异步执行，后台 goroutine 退出时 defer release() 会 cancel jobCtx；
			// 抢占取消已在落库前及投递 Update 前严格拦截，因此此处仅做视图归属校验。
			if !compacted || d.View.Disposed || d.App.Views[sid] != d.View {
				return
			}
			upsertCompactionRun(d.View, run)
			if est != nil {
				cp := *est
				d.View.ContextEstimate = &cp
			}
			deskwin.NotifyPopoutWindows(d.App)
			notifyDomains(d.App, kit.DomainChat, kit.DomainComposer)
		}
		idleReq := CompactExecRequest{
			SessionID:    sid,
			WindowTokens: windowTokens,
			IdleOnly:     true,
			LastReqAt:    lastReqAt,
			AfterSeq:     afterSeq,
		}
		if d.Update == nil {
			defer release()
			compacted, run, est, err := runCompact(jobCtx, idleReq)
			if err == nil {
				applyResult(compacted, run, est)
			}
			return
		}
		doneTurn := d.App.RT.TrackTurn()
		go func() {
			defer doneTurn()
			defer release()
			compacted, run, est, err := runCompact(jobCtx, idleReq)
			if err != nil || !compacted || jobCtx.Err() != nil {
				return
			}
			d.Update(func() { applyResult(compacted, run, est) })
		}()
	}
	// 已空闲时在主线程同步启动；若尚在运行态，则经 OnIdleOrDefer 延后并通过 d.Update 切回主线程，零共享状态零竞态。
	deferred := startIdle
	if d.Update != nil {
		deferred = func() { d.Update(startIdle) }
	}
	d.Agent.DeliveryBus().OnIdleOrDefer(sid, startIdle, deferred)
	return true
}

func notifyDomains(a *state.App, domains ...kit.UIDomain) {
	if a != nil {
		a.Signals.Notify(domains...)
	}
}

const (
	streamFallbackNotifyInterval = 150 * time.Millisecond
	toolDeltaNotifyInterval      = 120 * time.Millisecond
)

// isTurnSessionVisible 在主线程 O(1) 判断会话当前是否挂载于主窗、分屏或独立会话窗。
func isTurnSessionVisible(a *state.App, sid string) bool {
	if a == nil || sid == "" || a.CurrentID == sid {
		return true
	}
	if p := a.Composer.Panes.Primary; p != nil && p.SessionID == sid {
		return true
	}
	if p := a.Composer.Panes.Secondary; p != nil && p.SessionID == sid {
		return true
	}
	return a.Panels.SessionWindows != nil && a.Panels.SessionWindows[sid] != nil
}

func notifyStreamDelta(a *state.App, sid string, cur *state.ChatMessage, force bool, now time.Time, lastNotify *time.Time) {
	should := force
	if !should && cur != nil && cur.Stream == nil && isTurnSessionVisible(a, sid) {
		should = lastNotify.IsZero() || now.Sub(*lastNotify) >= streamFallbackNotifyInterval
	}
	if !should {
		return
	}
	*lastNotify = now
	notifyDomains(a, kit.DomainChat)
	if a != nil && sid != "" && a.Panels.SessionWindows != nil && a.Panels.SessionWindows[sid] != nil {
		deskwin.NotifyPopoutWindows(a)
	}
}

func notifyToolDelta(a *state.App, sid string, force bool, now time.Time, lastNotify *time.Time) {
	if !force && (!isTurnSessionVisible(a, sid) || (!lastNotify.IsZero() && now.Sub(*lastNotify) < toolDeltaNotifyInterval)) {
		return
	}
	*lastNotify = now
	notifyDomains(a, kit.DomainChat)
	if a != nil && sid != "" && a.Panels.SessionWindows != nil && a.Panels.SessionWindows[sid] != nil {
		deskwin.NotifyPopoutWindows(a)
	}
}
