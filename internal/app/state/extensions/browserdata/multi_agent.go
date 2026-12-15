// multi_agent.go 定义多 Agent 并发浏览器协作的纯值模型、颜色哈希、排序聚合函数与 Fit-to-Panel 视口计算（零互斥锁）。
package browserdata

import (
	"hash/fnv"
	"slices"
	"strings"
	"time"
)

const (
	// LockPhaseActing 表示 Agent 正在网页上执行点击、输入、滚动等实时交互动作。
	LockPhaseActing = "acting"
	// LockPhaseThinking 表示浏览器仍处于锁定保护态，Agent 正在阅读页面并推理下一步动作。
	LockPhaseThinking = "thinking"
	// LockPhaseQueued 表示当前 Agent 正在等待另一 Agent 完成同一标签页上的原子交互步骤。
	LockPhaseQueued = "queued"

	// ViewportZoomMin 为有效缩放倍率下限。
	ViewportZoomMin = 0.25
	// ViewportZoomMax 为有效缩放倍率上限。
	ViewportZoomMax = 3.0
	// ViewportZoomEps 为视口缩放防抖阈值。
	ViewportZoomEps = 0.005
)

// AgentActor 标识执行浏览器操作的一个具体 Agent（主会话、子智能体或显式命名的协作体）。
type AgentActor struct {
	ID         string `json:"id"`
	Label      string `json:"label,omitempty"`
	ColorIndex int    `json:"colorIndex"`
}

// AgentLease 描述单个 Agent 在某个标签页上的实时活动租约。
type AgentLease struct {
	AgentID     string    `json:"agentId"`
	AgentLabel  string    `json:"agentLabel,omitempty"`
	ColorIndex  int       `json:"colorIndex"`
	Phase       string    `json:"phase"`
	ActionLabel string    `json:"actionLabel,omitempty"`
	StepIndex   int       `json:"stepIndex,omitempty"`
	StepTotal   int       `json:"stepTotal,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
}

// ActiveAgentEntry 汇总工作区内某个活跃 Agent 正在操作或排队的标签页信息（供 UI 顶栏与协作提示展示）。
type ActiveAgentEntry struct {
	AgentID     string
	AgentLabel  string
	ColorIndex  int
	TabID       string
	TabTitle    string
	TabURL      string
	Phase       string
	ActionLabel string
	StepIndex   int
	StepTotal   int
	UpdatedAt   time.Time
}

// AgentLockState 描述单个标签页或工作区的 Agent 操作锁定状态（支持多 Agent 同页协作与排队状态同步）。
type AgentLockState struct {
	Locked      bool      `json:"locked"`
	Phase       string    `json:"phase,omitempty"`
	TabID       string    `json:"tabId,omitempty"`
	AgentID     string    `json:"agentId,omitempty"`
	AgentLabel  string    `json:"agentLabel,omitempty"`
	ColorIndex  int       `json:"colorIndex,omitempty"`
	ActionLabel string    `json:"actionLabel,omitempty"`
	StepIndex   int       `json:"stepIndex,omitempty"`
	StepTotal   int       `json:"stepTotal,omitempty"`
	ActiveCount int       `json:"activeCount,omitempty"`
	QueuedCount int       `json:"queuedCount,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
}

// SessionPoolResolver 将调用方 sessionID 映射到共享浏览器标签池 ID 与可读 Agent 身份（如子智能体归属父会话共享池）。
type SessionPoolResolver func(sessionID string) (poolSessionID string, actor AgentActor)

// QuickProbe 表示页面稳定等待期间的极轻量无回流 DOM 探针结果。
type QuickProbe struct {
	ReadyState string `json:"readyState"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	BodyKids   int    `json:"bodyKids"`
	TextLen    int    `json:"textLen"`
}

// LockPushSig 是用于标签页锁态增量去重的可比较签名。
type LockPushSig struct {
	Valid       bool
	Locked      bool
	Phase       string
	AgentID     string
	AgentLabel  string
	ColorIndex  int
	ActionLabel string
	StepIndex   int
	StepTotal   int
	ActiveCount int
	QueuedCount int
}

// MakeLockPushSig 从 AgentLockState 构造可比较的推送去重签名。
func MakeLockPushSig(st AgentLockState) LockPushSig {
	return LockPushSig{
		Valid:       true,
		Locked:      st.Locked,
		Phase:       st.Phase,
		AgentID:     st.AgentID,
		AgentLabel:  st.AgentLabel,
		ColorIndex:  st.ColorIndex,
		ActionLabel: st.ActionLabel,
		StepIndex:   st.StepIndex,
		StepTotal:   st.StepTotal,
		ActiveCount: st.ActiveCount,
		QueuedCount: st.QueuedCount,
	}
}

// AgentColorIndex 为任意 Agent ID 计算确定性的柔和色槽索引（0..5）。
func AgentColorIndex(agentID string) int {
	id := strings.TrimSpace(agentID)
	if id == "" {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return int(h.Sum32() % 6)
}

// LeasePhaseRank 返回锁态阶段的展示优先级（acting < thinking < queued < 其他）。
func LeasePhaseRank(phase string) int {
	switch phase {
	case LockPhaseActing:
		return 0
	case LockPhaseThinking:
		return 1
	case LockPhaseQueued:
		return 2
	default:
		return 3
	}
}

// SnapshotTabLeases 将租约表深拷贝并按优先级、最近更新时间、AgentID 稳定排序。
func SnapshotTabLeases(leases map[string]*AgentLease) []AgentLease {
	if len(leases) == 0 {
		return nil
	}
	out := make([]AgentLease, 0, len(leases))
	for _, ls := range leases {
		if ls != nil {
			out = append(out, *ls)
		}
	}
	slices.SortFunc(out, func(a, b AgentLease) int {
		if ra, rb := LeasePhaseRank(a.Phase), LeasePhaseRank(b.Phase); ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		if b.UpdatedAt.After(a.UpdatedAt) {
			return 1
		}
		return strings.Compare(a.AgentID, b.AgentID)
	})
	return out
}

// SortActiveAgentEntries 按阶段优先级、最近更新时间与 AgentID 排序活跃 Agent 列表。
func SortActiveAgentEntries(out []ActiveAgentEntry) {
	slices.SortFunc(out, func(a, b ActiveAgentEntry) int {
		if ra, rb := LeasePhaseRank(a.Phase), LeasePhaseRank(b.Phase); ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		if b.UpdatedAt.After(a.UpdatedAt) {
			return 1
		}
		return strings.Compare(a.AgentID, b.AgentID)
	})
}

// ComputeTabLockFromLeases 根据单个标签页上的活跃租约表汇总聚合 AgentLockState。
func ComputeTabLockFromLeases(tabID string, leases map[string]*AgentLease, reason string) AgentLockState {
	if len(leases) == 0 {
		return AgentLockState{
			Locked:    false,
			Reason:    strings.TrimSpace(reason),
			UpdatedAt: time.Now(),
		}
	}
	sorted := SnapshotTabLeases(leases)
	primary := sorted[0]
	queued := 0
	for _, ls := range sorted {
		if ls.Phase == LockPhaseQueued {
			queued++
		}
	}
	return AgentLockState{
		Locked:      true,
		Phase:       primary.Phase,
		TabID:       tabID,
		AgentID:     primary.AgentID,
		AgentLabel:  primary.AgentLabel,
		ColorIndex:  primary.ColorIndex,
		ActionLabel: primary.ActionLabel,
		StepIndex:   primary.StepIndex,
		StepTotal:   primary.StepTotal,
		ActiveCount: len(sorted),
		QueuedCount: queued,
		UpdatedAt:   primary.UpdatedAt,
	}
}

// OtherAgentOwnsTab 判断给定租约表中是否已有其他 Agent 持有该标签页。
func OtherAgentOwnsTab(leases map[string]*AgentLease, agentID string) bool {
	if len(leases) == 0 {
		return false
	}
	for id := range leases {
		if id != agentID {
			return true
		}
	}
	return false
}

// ViewportFitLayout 描述固定视口在给定面板尺寸下的 Fit-to-Panel 渲染几何与有效缩放倍率。
type ViewportFitLayout struct {
	WidthFill     bool
	RenderW       float32
	BoundedH      float32
	FitScale      float64
	EffectiveZoom float64
	ShowFrame     bool
}

// ClampViewportZoom 将视口缩放倍率收敛到 [0.25, 3.0] 安全区间。
func ClampViewportZoom(z float64) float64 {
	if z <= 0 {
		return 1.0
	}
	if z < ViewportZoomMin {
		return ViewportZoomMin
	}
	if z > ViewportZoomMax {
		return ViewportZoomMax
	}
	return z
}

// ComputeViewportFit 按目标视口宽高、预设与面板可用宽高计算 Fit-to-Panel 布局与有效缩放倍率。
func ComputeViewportFit(preset string, targetW, targetH int, zoom float64, availW, availH float32) ViewportFitLayout {
	if strings.EqualFold(strings.TrimSpace(preset), "responsive") || targetW <= 0 {
		return ViewportFitLayout{
			WidthFill:     true,
			FitScale:      1.0,
			EffectiveZoom: ClampViewportZoom(zoom),
		}
	}
	tw, th := float32(targetW), float32(targetH)
	if availW > 0 && tw > availW {
		fitScale := float64(availW) / float64(tw)
		return ViewportFitLayout{
			WidthFill:     true,
			FitScale:      fitScale,
			EffectiveZoom: ClampViewportZoom(fitScale * ClampViewportZoom(zoom)),
		}
	}
	var boundedH float32
	if th > 0 && availH > 0 && th < availH {
		boundedH = th
	}
	return ViewportFitLayout{
		WidthFill:     false,
		RenderW:       tw,
		BoundedH:      boundedH,
		FitScale:      1.0,
		EffectiveZoom: ClampViewportZoom(zoom),
		ShowFrame:     availW > tw+2,
	}
}
