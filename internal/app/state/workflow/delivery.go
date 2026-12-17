// delivery.go 定义文件交付卡缓存、右侧 DiffStream 审核面板状态、单文件/整轮撤销确认框与连文件撤回/编辑重发弹窗状态。
package workflow

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/core/llm"
	"plume/internal/core/workspace/filechanges"
)

// ReviewImageDiff 缓存交付审核与悬停预览中单个图片变更的解码位图与尺寸信息。
type ReviewImageDiff struct {
	OldBmp       *ui.Bitmap
	OldW, OldH   int
	OldSizeBytes int64
	NewBmp       *ui.Bitmap
	NewW, NewH   int
	NewSizeBytes int64
}

// DeliveryEntry 保存单个回合末尾「文件交付卡」的折叠态、异步采集签名、悬停预览计时与撤销锁。
type DeliveryEntry struct {
	TurnKey            string
	SessionID          string
	CWD                string
	Signature          string
	PendingSig         string
	Summary            filechanges.Summary
	Expanded           bool // 顶栏整卡是否展开显示文件列表（默认 false，收起为单行摘要栏）
	ShowAll            bool // 文件数超过阈值时，展开态内是否已二次展开全部剩余文件
	Undoing            bool
	HoverPath          string
	HoverSince         time.Time
	PreviewPath        string
	LeaveSince         time.Time
	PreviewFocus       bool
	DismissedFocusPath string
	PreviewDiff        *editor.DiffState
	PreviewImages      map[string]*ReviewImageDiff
	RowHandles         map[string]*ui.Element
}

// DeliveryCache 按 sessionID:turnSeq 缓存文件交付卡状态。
type DeliveryCache struct {
	Entries  map[string]*DeliveryEntry
	Revision int
}

// NewDeliveryCache 创建交付卡缓存。
func NewDeliveryCache() *DeliveryCache {
	return &DeliveryCache{Entries: map[string]*DeliveryEntry{}}
}

// Entry 返回或创建指定回合键的交付卡状态条目。
func (c *DeliveryCache) Entry(key string) *DeliveryEntry {
	if c.Entries == nil {
		c.Entries = map[string]*DeliveryEntry{}
	}
	e, ok := c.Entries[key]
	if !ok {
		e = &DeliveryEntry{TurnKey: key, RowHandles: map[string]*ui.Element{}}
		c.Entries[key] = e
	}
	return e
}

// CleanupSession 清除指定会话的交付卡缓存，防止会话关闭/删除后长期堆积。
func (c *DeliveryCache) CleanupSession(sessionID, uiKey string) {
	if c == nil || len(c.Entries) == 0 {
		return
	}
	for k, e := range c.Entries {
		if (sessionID != "" && e.SessionID == sessionID) || (uiKey != "" && strings.HasPrefix(k, uiKey+":")) {
			delete(c.Entries, k)
		}
	}
}

// Bump 推进缓存版本号，促使所有交付卡重新核查磁盘撤销资格。
func (c *DeliveryCache) Bump() {
	if c != nil {
		c.Revision++
	}
}

// DeliveryUndoConfirm 描述点击交付卡单文件或整轮「撤销」后的确认弹窗状态。
type DeliveryUndoConfirm struct {
	SessionID string
	WindowID  string // 归属窗口 ID（空串兼容旧夹具按 TargetPaneID 归属）
	CWD       string
	TurnKey   string
	Title     string
	Detail    string
	ChangeIDs []string
	Single    string // 非空表示仅撤销单文件
}

// ReviewPanelState 保存隐藏审核面板（基于 DiffStream）的展示与展开状态。
type ReviewPanelState struct {
	SessionID  string
	CWD        string
	Title      string
	SingleFile string // 非空时仅展示该单个文件
	TurnKey    string
	Summary    filechanges.Summary
	OpenFiles  map[string]bool
	DiffStates map[string]*editor.DiffState
	ImageDiffs map[string]*ReviewImageDiff
	Scroll     *ui.ScrollState
	Undoing    bool
}

func ensureScroll(dst **ui.ScrollState) *ui.ScrollState {
	if *dst == nil {
		*dst = ui.NewScrollState()
	}
	return *dst
}

func resetScroll(dst **ui.ScrollState) {
	ensureScroll(dst).ScrollTo(0, 0)
}

// ScrollState 返回审核面板的非空滚动状态（首次访问时惰性创建）。
func (s *ReviewPanelState) ScrollState() *ui.ScrollState {
	if s == nil {
		return ui.NewScrollState()
	}
	return ensureScroll(&s.Scroll)
}

// ResetScroll 将审核面板滚动位置安全复位至顶部（未初始化时先创建滚动状态）。
func (s *ReviewPanelState) ResetScroll() {
	if s == nil {
		return
	}
	resetScroll(&s.Scroll)
}

// RevertWithFilesState 保存撤回消息或编辑重发时的文件预演结果与双按钮确认弹窗状态。
type RevertWithFilesState struct {
	SessionID      string
	WindowID       string // 归属窗口 ID（空串兼容旧夹具按 TargetPaneID 归属）
	CWD            string
	Seq            int
	Preview        string
	RestoreText    string
	IsEditResend   bool
	EditedText     string
	EditedImages   []llm.Content
	EditedFileRefs []llm.FileAttachment
	Plan           filechanges.RevertPlan
	ChangeIDs      []string
	Checking       bool
	Submitting     bool
}
