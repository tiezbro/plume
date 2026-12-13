// budget_watcher.go 监控外部引擎回合的步数软上限，并在带超时的独立 goroutine 中异步调用 SteerTurn，严禁阻塞 stdio 事件读取循环。
package engine

import (
	"cmp"
	"context"
	"sync/atomic"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	defaultBudgetSteerTimeout = 5 * time.Second
	defaultBudgetSteerPrompt  = "You are approaching the step budget limit for this turn. Wrap up remaining work and summarize your final response concisely."
)

const (
	budgetStateIdle int32 = iota
	budgetStateTriggered
	budgetStateClosed
)

// BudgetWatcherConfig 配置单轮步数软上限守卫的阈值、异步超时与插话回调。
type BudgetWatcherConfig struct {
	ParentCtx    context.Context
	SoftLimit    int
	SteerTimeout time.Duration
	Prompt       string
	SteerFn      func(ctx context.Context, prompt string) error
}

// BudgetWatcher 在外部引擎事件流中无阻塞追踪步数，达到软上限后仅触发一次带超时的异步 SteerTurn。
type BudgetWatcher struct {
	ctx       context.Context
	cancel    context.CancelFunc
	softLimit int
	timeout   time.Duration
	prompt    string
	steerFn   func(ctx context.Context, prompt string) error
	steps     atomic.Int64
	state     atomic.Int32
	closed    atomic.Bool
	done      chan struct{}
}

// NewBudgetWatcher 构造步数软上限守卫；当 SoftLimit <= 0 或 SteerFn == nil 时返回 nil（安全空操作）。
func NewBudgetWatcher(cfg BudgetWatcherConfig) *BudgetWatcher {
	if cfg.SoftLimit <= 0 || cfg.SteerFn == nil {
		return nil
	}
	parent := cmp.Or(cfg.ParentCtx, context.Background())
	ctx, cancel := context.WithCancel(parent)
	timeout := cfg.SteerTimeout
	if timeout <= 0 {
		timeout = defaultBudgetSteerTimeout
	}
	return &BudgetWatcher{
		ctx:       ctx,
		cancel:    cancel,
		softLimit: cfg.SoftLimit,
		timeout:   timeout,
		prompt:    cmp.Or(cfg.Prompt, defaultBudgetSteerPrompt),
		steerFn:   cfg.SteerFn,
		done:      make(chan struct{}),
	}
}

// ObserveEvent 在流式事件循环中以 O(1) 非阻塞方式统计步数边界（step_start / tool_start），越过软上限立即异步派发 SteerTurn。
func (w *BudgetWatcher) ObserveEvent(ev pluginapi.EngineTurnEvent) {
	if w == nil {
		return
	}
	if ev.Kind != "step_start" && ev.Kind != "tool_start" {
		return
	}
	w.ObserveStep()
}

// ObserveStep 累加一步并在首次达到软上限时于独立带超时 goroutine 中发起异步 SteerTurn，绝不阻塞调用方。
func (w *BudgetWatcher) ObserveStep() {
	if w == nil || w.closed.Load() {
		return
	}
	if int(w.steps.Add(1)) < w.softLimit {
		return
	}
	if !w.state.CompareAndSwap(budgetStateIdle, budgetStateTriggered) {
		return
	}

	go func() {
		defer close(w.done)
		steerCtx, cancel := context.WithTimeout(w.ctx, w.timeout)
		defer cancel()
		// 预算提示插话属尽力软引导；拒绝或超时不影响主回合继续收尾。
		_ = w.steerFn(steerCtx, w.prompt)
	}()
}

// Triggered 报告本轮是否已触发过软上限异步插话。
func (w *BudgetWatcher) Triggered() bool {
	return w != nil && w.state.Load() == budgetStateTriggered
}

// Steps 返回目前已观测到的步数计数。
func (w *BudgetWatcher) Steps() int {
	if w == nil {
		return 0
	}
	return int(w.steps.Load())
}

// Close 取消未完成的异步插话上下文，阻止回合结束后再触发新插话。
func (w *BudgetWatcher) Close() {
	if w == nil {
		return
	}
	if w.state.CompareAndSwap(budgetStateIdle, budgetStateClosed) {
		close(w.done)
	}
	w.closed.Store(true)
	w.cancel()
}

// Wait 等待已派发的异步 SteerTurn 协程退出（用于测试确定性收敛）。
func (w *BudgetWatcher) Wait() {
	if w == nil || w.state.Load() != budgetStateTriggered {
		return
	}
	<-w.done
}
