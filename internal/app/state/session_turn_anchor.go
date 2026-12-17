// session_turn_anchor.go 定义发送消息后活跃回合单行最小高锚定状态、视口级触发原语与流式回复播尾交接门控状态。
package state

import (
	"strings"
	"time"
)

// TranscriptTurnAnchor 保存发送人类消息后当前回合的最小高锚定态（仅在主线程读写）。
// 通过把最新回合包成单一 MinHeight=targetSpace 列表行，使流式未满屏期间高度恒定零抖动、
// 超出目标净高后直接由列表原生 FollowEnd 平滑跟底，无需额外留白行或每帧反推补丁。
type TranscriptTurnAnchor struct {
	// MsgID 为当前锚定的用户消息 ID（<=0 表示未激活）。
	MsgID int
	// MinHeight 为当前锚定回合容器的最小高度（DIP），未冻结时等于目标净高，用户上滚冻结后随滚离裁切归零。
	MinHeight float32
	// PendingScroll 标记发送瞬间待消费的一次推顶定位/滑行请求。
	PendingScroll bool
	// FromHistoryWindow 标记发送时视口位于历史分窗，需直接切回最新并定位而非跨窗长滑。
	FromHistoryWindow bool
	// Gliding 标记发送后的视口平滑上推滑行正在进行中。
	Gliding bool
	// GlideEndAt 为本次平滑上推滑行的预计截止时间。
	GlideEndAt time.Time
	// Frozen 标记用户手动上滚接管后冻结锚定，仅随上滚裁掉视口外多余高度。
	Frozen bool
}

// ClearTurnAnchor 清空当前视口的回合最小高锚定态。
func (vp *TranscriptViewport) ClearTurnAnchor() {
	if vp == nil {
		return
	}
	vp.TurnAnchor = TranscriptTurnAnchor{}
}

// AnchorSentMessage 在发送人类消息或运行中插话后激活本回合最小高锚定：
// 若当前位于历史分窗则切回最新窗口，清空瞬态跳转与旧 Slack，等待转录快照触发平滑上推与气泡落位弹出。
func (vp *TranscriptViewport) AnchorSentMessage(msgID int) {
	if vp == nil {
		return
	}
	if msgID <= 0 {
		vp.ResetToLatest()
		return
	}
	wasHistoryWindow := vp.Window.End > 0
	if wasHistoryWindow {
		vp.Window.End = 0
		vp.Window.Size = 0
	}
	vp.PendingJumpMsgID, vp.PendingAnchorKey, vp.PendingScrollToEnd = 0, "", false
	vp.Returning, vp.UnreadWhileAway, vp.Slack = false, 0, 0
	vp.HoldUntil, vp.SlackHoldUntil = time.Time{}, time.Time{}
	vp.TurnAnchor = TranscriptTurnAnchor{
		MsgID:             msgID,
		PendingScroll:     true,
		FromHistoryWindow: wasHistoryWindow,
	}
}

// AnchorSentMessage 在主视口激活指定用户消息的回合最小高锚定。
func (v *SessionView) AnchorSentMessage(msgID int) {
	if v == nil {
		return
	}
	v.TranscriptViewport.AnchorSentMessage(msgID)
}

// AnchorTranscriptToSentMessageForSession 同时为主视口与同会话独立窗口激活发送消息的回合最小高锚定。
func (a *App) AnchorTranscriptToSentMessageForSession(view *SessionView, msgID int) {
	if view == nil {
		return
	}
	view.TranscriptViewport.AnchorSentMessage(msgID)
	if a != nil && view.Id != "" && a.SessionWindows != nil {
		if sw := a.SessionWindows[view.Id]; sw != nil {
			sw.Viewport.AnchorSentMessage(msgID)
		}
	}
}

// ReplyRevealGate 追踪一条助手回复在前台可见流式视图中的播完状态与一次性交接等待者。
// 所有字段仅在 UI 主线程读写，避免 L1 引擎与 L3 渲染层之间引入互斥锁或跨层耦合。
type ReplyRevealGate struct {
	LiveMounts int
	Settled    bool
	FastTail   bool
	waiters    []func()
}

// RevealPumpState 记录会话在上一条回复播尾期间暂缓自动出队的代次与兜底定时器取消句柄。
type RevealPumpState struct {
	Pending     bool
	Gen         uint64
	CancelTimer func()
}

// AcquireLiveRevealMount 在前台流式回复组件挂载时登记活跃引用计数。
func (m *ChatMessage) AcquireLiveRevealMount() {
	if m == nil {
		return
	}
	m.RevealGate.LiveMounts++
}

// ReleaseLiveRevealMount 在前台流式回复组件卸载时递减计数；当全部挂载退出时立即唤醒等待交接的回调。
func (m *ChatMessage) ReleaseLiveRevealMount(post func(func())) {
	if m == nil {
		return
	}
	if m.RevealGate.LiveMounts > 0 {
		m.RevealGate.LiveMounts--
	}
	if m.RevealGate.LiveMounts == 0 {
		m.notifyRevealWaiters(post)
	}
}

// SetLiveRevealSettled 更新前台显影完成态；转为已完成时通过 post 异步释放所有交接等待者，避免同步触发 OwnedWrites。
func (m *ChatMessage) SetLiveRevealSettled(settled bool, post func(func())) {
	if m == nil {
		return
	}
	m.RevealGate.Settled = settled
	if settled {
		m.notifyRevealWaiters(post)
	}
}

// NeedsRevealHandoff 报告该回复是否正在前台活跃流式视图中播尾且尚未呈现完毕，需要暂缓下一条消息出队。
func (m *ChatMessage) NeedsRevealHandoff(reduced bool) bool {
	if m == nil || reduced || m.RevealGate.LiveMounts <= 0 {
		return false
	}
	if strings.TrimSpace(m.Text) == "" {
		return false
	}
	return !m.RevealGate.Settled || m.Pace != nil || m.RevealedPrefix < len(m.Text)
}

// ArmFastTailReveal 标记本条回复进入快收尾交接模式并同步开启现有 StreamPace 的快收尾窗口。
func (m *ChatMessage) ArmFastTailReveal() {
	if m == nil {
		return
	}
	m.RevealGate.FastTail = true
	if m.Pace != nil {
		m.Pace.EnableFastTail()
	}
}

// AddRevealWaiter 登记一个主线程一次性播完回调；若消息当前已无前台挂载或已显影完毕则立即触发。
func (m *ChatMessage) AddRevealWaiter(fn func()) {
	if m == nil || fn == nil {
		return
	}
	if m.RevealGate.LiveMounts <= 0 || (m.RevealGate.Settled && m.Pace == nil && m.RevealedPrefix >= len(m.Text)) {
		fn()
		return
	}
	m.RevealGate.waiters = append(m.RevealGate.waiters, fn)
}

// FlushReveal 立即把残留的流式播放进度刷到全文末尾并释放等待者，防止强制切轮时出现双回复并发打字。
func (m *ChatMessage) FlushReveal() {
	if m == nil {
		return
	}
	m.Pace = nil
	if len(m.Text) > m.RevealedPrefix {
		m.RevealedPrefix = len(m.Text)
	}
	m.RevealGate.Settled = true
	m.notifyRevealWaiters(nil)
}

func (m *ChatMessage) notifyRevealWaiters(post func(func())) {
	if m == nil || len(m.RevealGate.waiters) == 0 {
		return
	}
	waiters := m.RevealGate.waiters
	m.RevealGate.waiters = nil
	run := func() {
		for _, fn := range waiters {
			if fn != nil {
				fn()
			}
		}
	}
	// 因为此通知常由 ui.Watch 或 ui.OnCleanup 触发，所以优先经 c.Post 投递到下一主线程循环，避免同步触发 OwnedWrites。
	if post != nil {
		post(run)
		return
	}
	run()
}
