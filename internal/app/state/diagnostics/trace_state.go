// trace_state.go 定义右侧「调用轨迹」面板的共享状态、按会话时间线缓存、14 来源/5 状态/关键词/框选时间范围筛选与 360–720px 分栏宽状态机。
package diagnostics

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	corediag "plume/internal/core/agent/runtime/diagnostics"
)

// AllStatuses 按筛选菜单展示顺序枚举全部 5 种轨迹条目状态。
var AllStatuses = []corediag.Status{
	corediag.StatusRunning,
	corediag.StatusError,
	corediag.StatusDone,
	corediag.StatusCancelled,
	corediag.StatusInterrupted,
}

// TimeRange 表示时间线框选筛选的闭区间（Unix 毫秒时间戳）。
type TimeRange struct {
	From int64
	To   int64
}

// ContainsEntry 判断一条轨迹条目是否与该时间筛选区间存在时间重叠。
func (r TimeRange) ContainsEntry(e corediag.Entry) bool {
	start := e.StartedAt
	if start <= 0 {
		start = e.TS
	}
	end := e.FinishedAt
	if end <= 0 {
		if e.DurationMs > 0 && start > 0 {
			end = start + e.DurationMs
		} else {
			end = start
		}
	}
	return end >= r.From && start <= r.To
}

// SessionTraceCache 缓存单个会话的归一化轨迹条目与版本戳。
type SessionTraceCache struct {
	Version string
	Entries []corediag.Entry
	Loading bool
	Error   string
}

// TraceDetailTab 表示详情抽屉的三个视图标签。
type TraceDetailTab int

const (
	TraceTabContent TraceDetailTab = iota
	TraceTabInfo
	TraceTabRaw
)

// TraceExportState 记录调用轨迹导出菜单与最近一次 JSON/Markdown 导出反馈。
type TraceExportState struct {
	MenuOpen       bool
	MenuAnchor     ui.Element
	LastFormat     string // "json" | "md"
	LastCount      int
	LastBytes      int
	LastError      string
	LastExportedAt time.Time
}

// TraceRow 是按轮折叠后平铺给列表渲染的单行模型：Entry==nil 代表轮次分组头。
type TraceRow struct {
	Turn  int
	Entry *corediag.Entry
}

// TraceTotals 汇总当前会话轨迹的工具调用次数、Token 消耗与估算费用。
type TraceTotals struct {
	Tools  int
	Tokens int
	Cost   float64
}

// TracePanelState 维护右侧「调用轨迹」面板的全部筛选、框选、折叠、选中与分栏拖拽状态。
type TracePanelState struct {
	ActiveSessionID string
	Cache           map[string]*SessionTraceCache

	Query           string
	FocusField      string // 经 ui.FocusBind 支持搜索框按 Esc 真正失焦
	SearchHandle    ui.Element
	SelectedSources map[corediag.Source]bool
	SelectedStatus  corediag.Status
	TimeRange       *TimeRange
	CollapsedTurns  map[int]bool

	TimelineDragging bool
	TimelineStartMs  int64
	TimelineStartX   float32
	TimelineAnchorX  float32

	SelectedEntryID string
	TargetEntryID   string
	FollowLatest    bool
	followInit      bool

	DetailWidth       float32
	DetailTab         TraceDetailTab
	DetailResizing    bool
	DetailDragStartW  float32
	DetailDragAccumX  float32
	DetailResizeFocus ui.Element

	LoadedRequestID   string
	LoadedRequestJSON string
	LoadedRequestErr  string

	FilterMenuOpen   bool
	FilterMenuAnchor ui.Element
	Export           TraceExportState

	ListScroll   *ui.ScrollState
	DetailScroll *ui.ScrollState
}

// EnsureInit 惰性初始化内部集合、默认详情宽（380px）与跟随最新开关。
func (s *TracePanelState) EnsureInit() {
	if s == nil {
		return
	}
	if s.Cache == nil {
		s.Cache = map[string]*SessionTraceCache{}
	}
	if s.SelectedSources == nil {
		s.SelectedSources = map[corediag.Source]bool{}
	}
	if s.CollapsedTurns == nil {
		s.CollapsedTurns = map[int]bool{}
	}
	if s.DetailWidth <= 0 {
		s.DetailWidth = DetailDefaultWidth
	} else {
		s.DetailWidth = ClampDetailWidth(s.DetailWidth)
	}
	if !s.followInit {
		s.FollowLatest = true
		s.followInit = true
	}
	ensureScroll(&s.ListScroll)
	ensureScroll(&s.DetailScroll)
}

// SwitchSession 切换活动会话：保留各会话已缓存的时间线，仅重置当前面板的选中、框选与浮层态。
func (s *TracePanelState) SwitchSession(sessionID string) {
	if s == nil {
		return
	}
	s.EnsureInit()
	if s.ActiveSessionID == sessionID {
		return
	}
	s.ActiveSessionID = sessionID
	s.SelectedEntryID = ""
	s.TargetEntryID = ""
	s.TimeRange = nil
	s.TimelineDragging = false
	s.FilterMenuOpen = false
	s.Export.MenuOpen = false
	s.LoadedRequestID = ""
	s.LoadedRequestJSON = ""
	s.LoadedRequestErr = ""
	resetScroll(&s.ListScroll)
	resetScroll(&s.DetailScroll)
}

// SessionCache 返回指定会话的时间线缓存槽位（不存在则新建）。
func (s *TracePanelState) SessionCache(sessionID string) *SessionTraceCache {
	if s == nil {
		return &SessionTraceCache{}
	}
	s.EnsureInit()
	c, ok := s.Cache[sessionID]
	if !ok {
		c = &SessionTraceCache{}
		s.Cache[sessionID] = c
	}
	return c
}

// SetSessionEntries 更新指定会话的归一化时间线缓存与版本戳。
func (s *TracePanelState) SetSessionEntries(sessionID, version string, entries []corediag.Entry, errText string) {
	if s == nil || sessionID == "" {
		return
	}
	c := s.SessionCache(sessionID)
	c.Version = version
	c.Entries = append([]corediag.Entry(nil), entries...)
	c.Loading = false
	c.Error = strings.TrimSpace(errText)
}

// ToggleSource 在 14 种来源多选集合中切换指定来源。
func (s *TracePanelState) ToggleSource(src corediag.Source) {
	if s == nil || src == "" {
		return
	}
	s.EnsureInit()
	if s.SelectedSources[src] {
		delete(s.SelectedSources, src)
		return
	}
	s.SelectedSources[src] = true
}

// ClearSources 清空来源多选筛选（回到「全部」）。
func (s *TracePanelState) ClearSources() {
	if s == nil {
		return
	}
	s.SelectedSources = map[corediag.Source]bool{}
}

// SetTimeRange 设置规范化后的时间框选范围（保证 From <= To）。
func (s *TracePanelState) SetTimeRange(from, to int64) {
	if s == nil {
		return
	}
	if from > to {
		from, to = to, from
	}
	s.TimeRange = &TimeRange{From: from, To: to}
}

// ClearTimeRange 清除时间框选筛选。
func (s *TracePanelState) ClearTimeRange() {
	if s == nil {
		return
	}
	s.TimeRange = nil
	s.TimelineDragging = false
}

// ToggleTurnCollapse 切换指定轮次的折叠状态。
func (s *TracePanelState) ToggleTurnCollapse(turn int) {
	if s == nil {
		return
	}
	s.EnsureInit()
	if s.CollapsedTurns[turn] {
		delete(s.CollapsedTurns, turn)
		return
	}
	s.CollapsedTurns[turn] = true
}

// ToggleCollapseAll 若存在已折叠轮次则全部展开，否则将给定条目涉及的全部轮次折叠。
func (s *TracePanelState) ToggleCollapseAll(entries []corediag.Entry) {
	if s == nil {
		return
	}
	s.EnsureInit()
	if len(s.CollapsedTurns) > 0 {
		s.CollapsedTurns = map[int]bool{}
		return
	}
	for _, e := range entries {
		s.CollapsedTurns[e.Turn] = true
	}
}

// SelectEntry 选中指定条目并确保其所属轮次展开，同步清空旧请求体缓存。
func (s *TracePanelState) SelectEntry(e corediag.Entry) {
	if s == nil {
		return
	}
	s.EnsureInit()
	s.SelectedEntryID = e.ID
	s.TargetEntryID = e.ID
	delete(s.CollapsedTurns, e.Turn)
	if e.RequestID == "" || e.RequestID != s.LoadedRequestID {
		s.LoadedRequestID = ""
		s.LoadedRequestJSON = ""
		s.LoadedRequestErr = ""
	}
	resetScroll(&s.DetailScroll)
}

// ClearSelection 关闭详情抽屉并清理选中状态。
func (s *TracePanelState) ClearSelection() {
	if s == nil {
		return
	}
	s.SelectedEntryID = ""
	s.TargetEntryID = ""
	s.DetailResizing = false
}

// SetDetailWidth 设置并钳位详情抽屉宽度到 360–720px，返回实际生效宽度。
func (s *TracePanelState) SetDetailWidth(width float32) float32 {
	if s == nil {
		return DetailDefaultWidth
	}
	s.DetailWidth = ClampDetailWidth(width)
	return s.DetailWidth
}

// StepDetailWidth 按给定增量微调详情抽屉宽度（例如左键 +20px / 右键 -20px），返回钳位后的宽度。
func (s *TracePanelState) StepDetailWidth(delta float32) float32 {
	if s == nil {
		return DetailDefaultWidth
	}
	s.EnsureInit()
	return s.SetDetailWidth(s.DetailWidth + delta)
}
