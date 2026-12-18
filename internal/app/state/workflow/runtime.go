// Package workflow 承载 Phase 4（文件交付卡、审核面板、连文件撤回、待办清单、ask_user 问答与计划模式）的全部 UI 共享状态模型。
package workflow

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/workflow"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
)

// TodoSubstepState 表示单条子活动留痕的实时执行状态。
type TodoSubstepState uint8

const (
	TodoSubstepDone    TodoSubstepState = iota // 已完成
	TodoSubstepRunning                         // 进行中
	TodoSubstepFailed                          // 执行失败
)

// TodoSubstepMeta 记录由消息流推导或工具显式提供的单条子活动留痕。
type TodoSubstepMeta struct {
	ID          string           // 稳定标识（工具调用 ID 或位置键），供 UI 零重建更新与平滑滑入
	Kind        string           // "read" | "create" | "edit" | "search" | "run" | "test" | "agent" | "web" | "other"
	Target      string           // 工具操作目标（文件名、搜索词、命令摘要或 @agent · desc），配合 Kind 动态本地化
	FilePath    string           // 可选原始文件路径（供右侧计划详情点击直接预览文件）
	Literal     string           // 显式文本（非空时原样展示）
	State       TodoSubstepState // running / done / failed
	DurationSec int              // 可选耗时（秒）
}

// TodoStepMeta 保存单条待办项从会话消息流自动推导出的增强元数据。
type TodoStepMeta struct {
	DurationSec  int
	AddedByAgent bool
	Note         string
	Error        string
	Summary      string   // 从该步骤执行区间提取的 AI 交付摘要
	Files        []string // 从该步骤执行区间提取的新建/修改文件去重路径
	Substeps     []TodoSubstepMeta
}

// TodoTimelineSnap 汇总会话待办清单及其从消息流自动推导的时间线元数据（带签名缓存避免热路径重复扫描）。
type TodoTimelineSnap struct {
	Signature    string
	Items        []workflow.TodoItem
	StepMeta     map[string]TodoStepMeta
	PlanTitle    string
	FullGoal     string // 未截断的完整计划总目标（供右侧详情面板完整展示）
	ModelID      string
	ModelName    string
	TotalDoneSec int
}

// TodoCacheEntry 缓存会话待办清单与时间线元数据的提取结果，避免每帧重复 json.Unmarshal 与全量扫描。
type TodoCacheEntry struct {
	Signature string
	Items     []workflow.TodoItem
	Timeline  TodoTimelineSnap
}

// ApprovedPlansCacheEntry 缓存会话已批准计划列表的提取结果，避免每帧重复解析。
type ApprovedPlansCacheEntry struct {
	Signature string
	Items     []ApprovedPlanEntry
}

// ChoicePickState 记录选择卡点击后的瞬时已选过渡态，对齐 Electron ChoiceCard 的 picking + SETTLE_MS(1000ms) 逻辑。
type ChoicePickState struct {
	Label     string
	Send      string
	StartedAt int64 // 点击时的 UI 时钟（UnixMilli）
	SeenRun   bool  // 是否观察到会话进入运行态（对应 Electron ran.current）
	SettleAt  int64 // 停跑且无队列时起算 1000ms 结算窗的起点（UnixMilli）
}

// Runtime 挂载在 AgentRuntimeState 上，供各垂直业务原子包经主线程显式 Host 回调协同读写。
type Runtime struct {
	FileChanges        *filechanges.Manager
	Delivery           *DeliveryCache
	Plans              *UnifiedPlanManager // 统一计划全生命周期运行态（Draft/Reviewing/Running/Paused/Done + 双向选中）
	RevertModal        *RevertWithFilesState
	UndoConfirm        *DeliveryUndoConfirm
	TodoOpen           map[string]bool                    // sessionID -> 待办浮卡展开态（默认 true）
	TodoCache          map[string]TodoCacheEntry          // sessionID -> 消息签名与待办清单缓存
	ApprovedPlansCache map[string]ApprovedPlansCacheEntry // sessionID -> 消息签名与已批计划缓存
	PlanDraftMode      bool                               // 未建会话草稿的计划模式开关
	PlanModeBySess     map[string]bool                    // sessionID -> 计划模式开关内存缓存
	PlanModeRev        map[string]uint64                  // sessionID -> 计划模式主线程修改代数（防异步加载旧快照覆写）
	PlanReviews        map[string]*PlanReviewState        // requestID -> 等批计划评论与修订草稿
	ChoiceDismissed    map[string]string                  // sessionID -> 已关闭隐藏的选择卡集合（逗号分隔稳定键）
	ChoicePicking      map[string]ChoicePickState         // cardKey -> 点击后的即时已选过渡态与 1000ms 结算计时
	ChoiceError        map[string]string                  // cardKey -> 发送失败恢复提示
	WorkspaceDirty     *workspace.WorkspaceDirtyTracker   // 规范化 CWD 维度的撤回/切分支脏路径追踪器（主线程无锁）

	transcriptPlanAlive map[string]*ui.Signal[bool] // view.UiKey() -> 对话流嵌入计划卡是否处于挂载/完成停留/退场中
	planPanelDraftCount map[string]int              // sessionID -> 右侧计划面板当前可见 Draft 操作栏引用计数
	planPanelDraftSig   map[string]*ui.Signal[bool] // sessionID -> 右侧计划面板是否正在展示同会话 Draft 操作栏
}

// EnsureInit 幂等初始化内部全部 map 与缓存。
func (r *Runtime) EnsureInit() {
	if r.Delivery == nil {
		r.Delivery = NewDeliveryCache()
	}
	if r.Plans == nil {
		r.Plans = NewUnifiedPlanManager()
	}
	if r.TodoOpen == nil {
		r.TodoOpen = map[string]bool{}
	}
	if r.TodoCache == nil {
		r.TodoCache = map[string]TodoCacheEntry{}
	}
	if r.ApprovedPlansCache == nil {
		r.ApprovedPlansCache = map[string]ApprovedPlansCacheEntry{}
	}
	if r.PlanModeBySess == nil {
		r.PlanModeBySess = map[string]bool{}
	}
	if r.PlanModeRev == nil {
		r.PlanModeRev = map[string]uint64{}
	}
	if r.PlanReviews == nil {
		r.PlanReviews = map[string]*PlanReviewState{}
	}
	if r.ChoiceDismissed == nil {
		r.ChoiceDismissed = map[string]string{}
	}
	if r.ChoicePicking == nil {
		r.ChoicePicking = map[string]ChoicePickState{}
	}
	if r.ChoiceError == nil {
		r.ChoiceError = map[string]string{}
	}
	if r.WorkspaceDirty == nil {
		r.WorkspaceDirty = workspace.NewWorkspaceDirtyTracker()
	}
	if r.transcriptPlanAlive == nil {
		r.transcriptPlanAlive = map[string]*ui.Signal[bool]{}
	}
	if r.planPanelDraftCount == nil {
		r.planPanelDraftCount = map[string]int{}
	}
	if r.planPanelDraftSig == nil {
		r.planPanelDraftSig = map[string]*ui.Signal[bool]{}
	}
}

// IsTranscriptPlanAlive 响应式报告指定会话嵌入对话流的计划卡是否仍处于挂载、完成停留或退场动画中。
func (r *Runtime) IsTranscriptPlanAlive(key string) bool {
	key = strings.TrimSpace(key)
	if r == nil || key == "" {
		return false
	}
	if r.transcriptPlanAlive == nil {
		r.transcriptPlanAlive = map[string]*ui.Signal[bool]{}
	}
	sig, ok := r.transcriptPlanAlive[key]
	if !ok {
		sig = ui.NewSignal(false)
		r.transcriptPlanAlive[key] = sig
	}
	return sig.Get()
}

// SetTranscriptPlanAlive 更新指定会话嵌入对话流计划卡的存活态，供对话流列表延迟卸载直至完成退场结束。
func (r *Runtime) SetTranscriptPlanAlive(key string, alive bool) {
	key = strings.TrimSpace(key)
	if r == nil || key == "" {
		return
	}
	if r.transcriptPlanAlive == nil {
		r.transcriptPlanAlive = map[string]*ui.Signal[bool]{}
	}
	sig, ok := r.transcriptPlanAlive[key]
	if !ok {
		if !alive {
			return
		}
		r.transcriptPlanAlive[key] = ui.NewSignal(true)
		return
	}
	if sig.Peek() != alive {
		sig.Set(alive)
	}
}

// IsPlanPanelDraftOpen 响应式报告右侧计划面板是否正在展示指定会话的 Draft 操作栏（用于收起左侧重复按钮）。
func (r *Runtime) IsPlanPanelDraftOpen(sid string) bool {
	sid = strings.TrimSpace(sid)
	if r == nil || sid == "" {
		return false
	}
	if r.planPanelDraftSig == nil {
		r.planPanelDraftSig = map[string]*ui.Signal[bool]{}
	}
	sig, ok := r.planPanelDraftSig[sid]
	if !ok {
		sig = ui.NewSignal(r.planPanelDraftCount[sid] > 0)
		r.planPanelDraftSig[sid] = sig
	}
	return sig.Get()
}

// AddPlanPanelDraftOpen 增减指定会话右侧计划面板 Draft 操作栏的挂载引用计数，防止步骤切换或并发卸载误清状态。
func (r *Runtime) AddPlanPanelDraftOpen(sid string, delta int) {
	sid = strings.TrimSpace(sid)
	if r == nil || sid == "" || delta == 0 {
		return
	}
	if r.planPanelDraftCount == nil {
		r.planPanelDraftCount = map[string]int{}
	}
	next := max(0, r.planPanelDraftCount[sid]+delta)
	if next == 0 {
		delete(r.planPanelDraftCount, sid)
	} else {
		r.planPanelDraftCount[sid] = next
	}
	open := next > 0
	if r.planPanelDraftSig == nil {
		if !open {
			return
		}
		r.planPanelDraftSig = map[string]*ui.Signal[bool]{}
	}
	sig, ok := r.planPanelDraftSig[sid]
	if !ok {
		if !open {
			return
		}
		r.planPanelDraftSig[sid] = ui.NewSignal(true)
		return
	}
	if sig.Peek() != open {
		sig.Set(open)
	}
}

// PrimeChoicePickLabel 在 UI 点击选项前预填展示标签（StartedAt 保持 0），待发送校验通过后由 turnhost 激活瞬时已选态。
func (r *Runtime) PrimeChoicePickLabel(cardKey, label string) {
	if r == nil || cardKey == "" {
		return
	}
	r.EnsureInit()
	if cur, exists := r.ChoicePicking[cardKey]; !exists || cur.StartedAt == 0 {
		r.ChoicePicking[cardKey] = ChoicePickState{Label: label}
	}
}

// CleanupSession 清理指定会话在 Workflow Runtime 中的全部缓存与临时状态，防止长期运行内存泄漏。
func (r *Runtime) CleanupSession(sessionID, uiKey string) {
	if r == nil {
		return
	}
	if r.Delivery != nil {
		r.Delivery.CleanupSession(sessionID, uiKey)
	}
	if r.Plans != nil {
		r.Plans.CleanupSession(sessionID, uiKey)
	}
	if uiKey != "" && uiKey != sessionID {
		delete(r.TodoOpen, uiKey)
		delete(r.TodoCache, uiKey)
		delete(r.ApprovedPlansCache, uiKey)
		delete(r.transcriptPlanAlive, uiKey)
	}
	if sessionID != "" {
		delete(r.TodoOpen, sessionID)
		delete(r.TodoCache, sessionID)
		delete(r.ApprovedPlansCache, sessionID)
		delete(r.transcriptPlanAlive, sessionID)
		delete(r.planPanelDraftCount, sessionID)
		delete(r.planPanelDraftSig, sessionID)
		delete(r.PlanModeBySess, sessionID)
		delete(r.PlanModeRev, sessionID)
		delete(r.ChoiceDismissed, sessionID)
		prefix := sessionID + ":"
		for k := range r.ChoicePicking {
			if strings.HasPrefix(k, prefix) {
				delete(r.ChoicePicking, k)
			}
		}
		for k := range r.ChoiceError {
			if strings.HasPrefix(k, prefix) {
				delete(r.ChoiceError, k)
			}
		}
		for reqID, rev := range r.PlanReviews {
			if rev != nil && rev.SessionID == sessionID {
				delete(r.PlanReviews, reqID)
			}
		}
		if r.RevertModal != nil && r.RevertModal.SessionID == sessionID {
			r.RevertModal = nil
		}
		if r.UndoConfirm != nil && r.UndoConfirm.SessionID == sessionID {
			r.UndoConfirm = nil
		}
	}
}

// ClosePopovers 关闭全部进行中的计划审批卡模型下拉菜单。
func (r *Runtime) ClosePopovers() {
	if r == nil {
		return
	}
	for _, rev := range r.PlanReviews {
		if rev != nil {
			rev.ModelMenuOpen = false
		}
	}
}

// HasOpenPopover 报告是否有任意计划审批卡模型下拉菜单正处于展开状态。
func (r *Runtime) HasOpenPopover() bool {
	if r == nil {
		return false
	}
	for _, rev := range r.PlanReviews {
		if rev != nil && rev.ModelMenuOpen {
			return true
		}
	}
	return false
}
