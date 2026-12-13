// contracts_v2_slots.go 定义 Plugin v2 新增的 HTML 卡片/查看器槽位（code_block、document_viewer、request_card、
// conversation_card）、原生轻槽位（composer_item、composer_hint、turn_footer、reply_action、rail_meter）
// 以及终端接管槽位（terminal_opener、terminal_runner）的纯值请求结构体与标准 Contributor 接口。
package plugins

import (
	"encoding/json"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
)

// RequestCardReq 描述插件接管人工审批、提问或另开会话询问卡片（request_card）时的纯值上下文。
type RequestCardReq struct {
	PaneID                                                       string
	SessionID, RequestID, CallID, Kind, ToolName, Title, Summary string
	Payload                                                      json.RawMessage
	ExtraCount                                                   func() int
	ExpiresAt                                                    time.Time
	Width, Height                                                float32
	Popout                                                       bool
	WindowID                                                     string
	NewWebView                                                   func(mygo.WebViewOptions) *mygo.WebView
	BuildFallback                                                func()
	HostManagedMotion                                            bool
}

// CodeBlockReq 描述插件接管围栏代码块（code_block）HTML 渲染时的纯值上下文。
type CodeBlockReq struct {
	SessionID, BlockID, Language, Code string
	Width, Height                      float32
	Popout                             bool
	WindowID                           string
	NewWebView                         func(mygo.WebViewOptions) *mygo.WebView
	BuildFallback                      func()
}

// DocumentViewerReq 描述插件接管本地只读文档查看器（document_viewer）时的纯值上下文。
type DocumentViewerReq struct {
	SessionID, ViewerID, FilePath string
	Width, Height                 float32
	Popout                        bool
	WindowID                      string
	NewWebView                    func(mygo.WebViewOptions) *mygo.WebView
	BuildFallback                 func()
}

// ConversationCardReq 描述插件渲染对话流富卡片（conversation_card）时的纯值上下文。
type ConversationCardReq struct {
	SessionID, CardID, PluginID, SlotID string
	Payload                             json.RawMessage
	Width, Height                       float32
	Popout                              bool
	WindowID                            string
	NewWebView                          func(mygo.WebViewOptions) *mygo.WebView
	BuildFallback                       func()
}

// TerminalOpenReq 描述打开新终端面板前交由 terminal_opener 插件接管的纯值请求上下文。
type TerminalOpenReq struct {
	SessionID string
	CWD       string
	Title     string
}

// TerminalRunReq 描述在终端中运行命令前交由 terminal_runner 插件接管的纯值请求上下文。
type TerminalRunReq struct {
	SessionID string
	CWD       string
	Command   string
}

// CodeBlockContributor 允许插件接管指定围栏语言代码块的渲染（未接管或失败时调用 BuildFallback）。
type CodeBlockContributor interface {
	MatchCodeBlock(req CodeBlockReq) bool
	BuildCodeBlock(req CodeBlockReq) bool
}

// DocumentViewerContributor 允许插件接管指定扩展名本地文件的只读文档预览。
type DocumentViewerContributor interface {
	MatchDocumentViewer(req DocumentViewerReq) bool
	BuildDocumentViewer(req DocumentViewerReq) bool
}

// DocumentViewerCleanupContributor 允许文档查看器贡献者在关闭预览页签、切换源码或切走文件时主动卸载 WebView。
type DocumentViewerCleanupContributor interface {
	CleanupDocumentViewer(viewerID string)
}

// RequestCardContributor 允许插件接管普通人工审批、Plan 审批或提问卡片的呈现（提权与 DataDir 写入由调用方硬拦截）。
type RequestCardContributor interface {
	MatchRequestCard(req RequestCardReq) bool
	BuildRequestCard(req RequestCardReq) bool
}

// RequestCardCleanupContributor 允许请求卡片贡献者在审批/提问/计划结算或取消时立即卸载对应 WebView。
type RequestCardCleanupContributor interface {
	CleanupRequestCard(requestID string)
}

// ConversationCardContributor 允许插件向对话流尾部贡献独立富卡片视图。
type ConversationCardContributor interface {
	HasConversationCards(sessionID string) bool
	BuildConversationCards(req ConversationCardReq) bool
}

// ComposerSlotContributor 允许插件向聊天输入框工具栏项（composer_item）与提示区（composer_hint）贡献原生轻 UI。
type ComposerSlotContributor interface {
	HasComposerHint(sessionID string) bool
	BuildComposerItems(sessionID string) bool
	BuildComposerHint(sessionID string) bool
}

// TurnSlotContributor 允许插件向助手回复页脚（turn_footer）与回复操作条（reply_action）贡献原生轻 UI。
type TurnSlotContributor interface {
	HasTurnFooter(sessionID string) bool
	BuildTurnFooter(sessionID string) bool
	BuildReplyActions(sessionID string) bool
}

// TerminalOpenerContributor 允许插件接管「新建终端」打开动作；返回 handled=false 时回退到内置终端面板。
type TerminalOpenerContributor interface {
	OpenTerminal(req TerminalOpenReq) (handled bool, err error)
}

// TerminalRunnerContributor 允许插件接管「在终端中运行命令」动作；返回 handled=false 时回退到内置 PTY 终端。
type TerminalRunnerContributor interface {
	RunInTerminal(req TerminalRunReq) (handled bool, err error)
}

// RailMeterRing 描述左侧活动栏环形指示器中的单条同心环数据（外环先、内环后，最多 2 环）。
type RailMeterRing struct {
	Label            string  // 窗口名称，如「每周配额」「5 小时配额」
	RemainingPercent float64 // 剩余比例 [0, 100]
	ResetText        string  // 重置说明文案
}

// RailMeterKV 描述环形指示器悬停详情卡内的补充键值信息行。
type RailMeterKV struct {
	Key   string
	Value string
	Mono  bool
}

// RailMeterItem 描述单个插件发布到顶部/侧栏状态槽位的原生环形指标项。
// 当 RenderPopover 非空时，宿主仅绘制通用槽位外壳与标题栏，浮层主体完全交由插件声明式文档渲染。
type RailMeterItem struct {
	ID            string
	PluginID      string
	SlotID        string
	Title         string
	Subtitle      string
	Badge         string
	IconName      string
	Icon          *ui.SVG
	Rings         []RailMeterRing
	Details       []RailMeterKV
	Notice        string
	NoticeTone    string
	Disabled      bool
	Order         int
	OnRefresh     func()
	RenderPopover func()
}

// RailMeterContributor 允许插件向左侧活动栏底部贡献原生环形指标（rail_meter 轻槽位）。
type RailMeterContributor interface {
	RailMeters() []RailMeterItem
}

// PageSidebarReq 描述插件自定义接管左侧主侧边栏主体区时的纯值渲染上下文。
// 宿主始终保留顶部横向胶囊导航栏与底部系统底栏（设置/通知/换肤/配额），
// 中间主体区（原「新对话」、快捷列表与项目/会话滚动区）整体交由声明自定义侧栏的独立页插件绘制。
type PageSidebarReq struct {
	PageID        string
	KeyPrefix     string // 外置常驻侧栏为 ""，窄窗抽屉为 "drawer-"，用于隔离控件状态键
	Width         float32
	StickyBg      s.Color
	VibrantOuter  bool
	ReducedMotion bool
}

// RailPageSidebarContributor 允许独立页插件（内置或外部）为指定 pageID 自定义左侧主侧边栏主体区。
// 切入声明了自定义侧栏的独立页时由宿主自动切换渲染，切回主页/扩展中心或其他页面时自动还原默认会话侧栏。
type RailPageSidebarContributor interface {
	HasRailPageSidebar(pageID string) bool
	BuildRailPageSidebar(m locales.Messages, req PageSidebarReq)
}

// TranscriptRoundRef 描述单轮对话的回合索引、工具调用 ID 列表与时间窗，供状态胶囊按回合精准归属锚定。
type TranscriptRoundRef struct {
	RoundIdx    int
	ToolCallIDs []string
	StartMs     int64
	EndMs       int64 // 0 表示延展至当前或下一回合起点
}

// TranscriptStatusGroup 描述某一对话回合归属的状态胶囊挂载锚点（RoundIdx < 0 表示未分组回落至会话尾区）。
type TranscriptStatusGroup struct {
	RoundIdx int
	GroupKey string
	TaskIDs  []string
}

// TranscriptStatusReq 描述主会话对话流上下文中渲染原生状态胶囊（如子智能体状态卡）时的纯值上下文。
type TranscriptStatusReq struct {
	PaneID      string
	SessionID   string
	CWD         string
	Width       float32
	IsChild     bool
	RoundIdx    int             // 所属对话回合索引（-1 表示未分组会话尾区）
	GroupKey    string          // 稳定回合分组后缀（用于派生独立 islandKey / openSig / scrollState）
	TaskIDs     []string        // 静态任务子集过滤（向后兼容单测或非流式场景）
	ReadTaskIDs func() []string // 响应式任务子集读取函数（流式增量新增同回合子智能体时 0 重建实时同步）
}

// TranscriptStatusContributor 允许插件向主会话对话流上下文（ItemAgentStatus 独立稳定行）贡献状态胶囊。
type TranscriptStatusContributor interface {
	HasTranscriptStatus(sessionID string, isChild bool) bool
	BuildTranscriptStatus(m locales.Messages, req TranscriptStatusReq)
}

// RoundTranscriptStatusContributor 允许状态胶囊贡献者按对话回合精确分组锚定，彻底避免历史回合胶囊漂移与跨轮混算耗时。
type RoundTranscriptStatusContributor interface {
	TranscriptStatusContributor
	TranscriptStatusGroups(sessionID string, isChild bool, rounds []TranscriptRoundRef) []TranscriptStatusGroup
}

// BuildTranscriptRoundRefs 按统一对话切轮规则构造每轮的工具调用列表与起止时间窗。
func BuildTranscriptRoundRefs(n int, msgAt func(i int) (regularUser bool, startMs int64, callIDs []string)) []TranscriptRoundRef {
	if n <= 0 || msgAt == nil {
		return nil
	}
	regular := make([]bool, n)
	starts := make([]int64, n)
	calls := make([][]string, n)
	for i := 0; i < n; i++ {
		regular[i], starts[i], calls[i] = msgAt(i)
	}
	var refs []TranscriptRoundRef
	for start, roundIdx := 0, 0; start < n; roundIdx++ {
		end := start + 1
		for end < n && !regular[end] {
			end++
		}
		ref := TranscriptRoundRef{RoundIdx: roundIdx}
		for k := start; k < end; k++ {
			if ref.StartMs == 0 && starts[k] > 0 {
				ref.StartMs = starts[k]
			}
			ref.ToolCallIDs = append(ref.ToolCallIDs, calls[k]...)
		}
		refs, start = append(refs, ref), end
	}
	for i := 0; i+1 < len(refs); i++ {
		if refs[i+1].StartMs > 0 {
			refs[i].EndMs = refs[i+1].StartMs
		}
	}
	return refs
}

// SpliceTranscriptStatusRows 泛型将按回合归属的状态胶囊行插入各回合正文/工具之下、运行/思考状态行与操作栏/交付卡/计划卡等尾项之前，返回 rowKey -> TaskIDs 映射。
func SpliceTranscriptStatusRows[T any](
	items []T,
	sessionKey string,
	startRound, endRound int,
	hasLater bool,
	groups []TranscriptStatusGroup,
	roundOf func(T) int,
	isAfterStatus func(T) bool,
	makeRow func(rowKey, groupKey string, roundIdx int) T,
) ([]T, map[string][]string) {
	if len(groups) == 0 {
		return items, nil
	}
	taskMap, out := make(map[string][]string, len(groups)), items
	for _, g := range groups {
		if g.RoundIdx < 0 {
			if hasLater {
				continue
			}
			rowKey := "agent-status-" + sessionKey
			if g.GroupKey != "" {
				rowKey += "-" + g.GroupKey
			}
			taskMap[rowKey] = g.TaskIDs
			insertAt := len(out)
			for insertAt > 0 && isAfterStatus(out[insertAt-1]) {
				insertAt--
			}
			row := makeRow(rowKey, g.GroupKey, -1)
			out = append(append(append(make([]T, 0, len(out)+1), out[:insertAt]...), row), out[insertAt:]...)
			continue
		}
		if g.RoundIdx < startRound || g.RoundIdx >= endRound {
			continue
		}
		rowKey, lastIdx := "agent-status-"+sessionKey+"-"+g.GroupKey, -1
		for i := range out {
			if roundOf(out[i]) == g.RoundIdx {
				lastIdx = i
			}
		}
		if lastIdx < 0 {
			continue
		}
		taskMap[rowKey] = g.TaskIDs
		insertAt := lastIdx + 1
		for insertAt > 0 && roundOf(out[insertAt-1]) == g.RoundIdx && isAfterStatus(out[insertAt-1]) {
			insertAt--
		}
		if insertAt == lastIdx+1 && g.RoundIdx == endRound-1 && !hasLater {
			for insertAt < len(out) && roundOf(out[insertAt]) < 0 && !isAfterStatus(out[insertAt]) {
				insertAt++
			}
		}
		row := makeRow(rowKey, g.GroupKey, g.RoundIdx)
		out = append(append(append(make([]T, 0, len(out)+1), out[:insertAt]...), row), out[insertAt:]...)
	}
	return out, taskMap
}
