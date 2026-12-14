// panel.go 定义右侧面板类型常量、纯字段确认弹窗状态、换肤工坊宿主状态与交付审核恢复纯函数。
package state

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/skinstudio"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/ui/tokens/theme"
)

// 透明转导出 state/workflow 开始页状态与跨插件纯数据摘要类型，保持单包 ≤ 20 生产文件红线。
type (
	StartPaneState          = statewf.StartPaneState
	StartPanePRItem         = statewf.StartPanePRItem
	StartPaneSubagentItem   = statewf.StartPaneSubagentItem
	StartPanePreviewItem    = statewf.StartPanePreviewItem
	StartPaneImageItem      = statewf.StartPaneImageItem
	StartPaneLinkItem       = statewf.StartPaneLinkItem
	StartPaneRailPageItem   = statewf.StartPaneRailPageItem
	StartPanePluginSnapshot = statewf.StartPanePluginSnapshot
)

// PanelTabKind 标识右侧多标签面板的类型（含内建类型与外部插件 ext:<plugin>:<slot> 类型）。
type PanelTabKind string

const (
	PanelStart    PanelTabKind = "start"
	PanelTerminal PanelTabKind = "terminal"
	PanelFiles    PanelTabKind = "files"
	PanelPreview  PanelTabKind = "preview"
	PanelGit      PanelTabKind = "git"
	PanelReview   PanelTabKind = "review"
	PanelPlan     PanelTabKind = "plan"
	PanelTasks    PanelTabKind = "tasks"
	PanelTrace    PanelTabKind = "trace"
)

// DeliveryTurnPrefix 提取交付轮次键中跨重启稳定的「delivery-t<N>-」前缀，规避内存消息自增 ID 重启后漂移。
func DeliveryTurnPrefix(turnKey string) string {
	idx := strings.Index(turnKey, "delivery-t")
	if idx < 0 {
		return ""
	}
	rest := turnKey[idx+len("delivery-t"):]
	dash := strings.IndexByte(rest, '-')
	if dash <= 0 {
		return ""
	}
	return "delivery-t" + rest[:dash+1]
}

// RestoredReviewInputs 封装在 UI 主线程采集好的审核面板补算输入，供后台协程安全执行而不触碰 App 主线程字段。
type RestoredReviewInputs struct {
	SessionID string
	CWD       string
	TurnKey   string
	mgr       *filechanges.Manager
	store     *session.Store
	uiRefs    []*llm.FileChangeRef
}

// CaptureRestoredReviewInputs 在 UI 主线程捕获离线审核面板补算所需的不可变句柄与当前视图变更引用。
func (a *App) CaptureRestoredReviewInputs(sessionID, cwd, turnKey string) RestoredReviewInputs {
	if a == nil || sessionID == "" {
		return RestoredReviewInputs{}
	}
	in := RestoredReviewInputs{
		SessionID: sessionID,
		CWD:       cwd,
		TurnKey:   turnKey,
		mgr:       a.AgentRuntime.Workflow.FileChanges,
	}
	if a.RT != nil && a.RT.Data != nil {
		in.store = a.RT.Data.Store
	}
	if v := a.Views[sessionID]; v != nil && len(v.Messages) > 0 {
		in.uiRefs = collectRefsFromChatMessages(v.Messages, parseDeliveryTurnNum(turnKey))
	}
	return in
}

// BuildRestoredReviewSummary 在重启恢复审核变更面板且视口交付卡未水合时，利用已捕获引用或持久化消息库补算目标轮次文件摘要。
func BuildRestoredReviewSummary(in RestoredReviewInputs) filechanges.Summary {
	if in.SessionID == "" || in.mgr == nil {
		return filechanges.Summary{}
	}
	if len(in.uiRefs) > 0 {
		return in.mgr.CollectTurnSummary(in.SessionID, in.CWD, in.uiRefs)
	}
	if in.store != nil {
		if stored, err := in.store.Messages(context.Background(), in.SessionID); err == nil && len(stored) > 0 {
			if refs := collectRefsFromLLMMessages(stored, parseDeliveryTurnNum(in.TurnKey)); len(refs) > 0 {
				return in.mgr.CollectTurnSummary(in.SessionID, in.CWD, refs)
			}
		}
	}
	return filechanges.Summary{}
}

func parseDeliveryTurnNum(turnKey string) int {
	if pref := DeliveryTurnPrefix(turnKey); pref != "" {
		numStr := strings.TrimSuffix(strings.TrimPrefix(pref, "delivery-t"), "-")
		if n, err := strconv.Atoi(numStr); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func collectRefsFromChatMessages(msgs []*ChatMessage, wantTurn int) []*llm.FileChangeRef {
	turn := 0
	var matched, latest []*llm.FileChangeRef
	var cur []*llm.FileChangeRef
	flush := func() {
		if len(cur) == 0 {
			return
		}
		if wantTurn > 0 && turn == wantTurn {
			matched = append([]*llm.FileChangeRef(nil), cur...)
		}
		latest = append([]*llm.FileChangeRef(nil), cur...)
		cur = nil
	}
	for _, m := range msgs {
		if m == nil {
			continue
		}
		if m.Mine && m.Delivery == nil && m.Peer == nil {
			flush()
			turn++
			continue
		}
		if m.FileChanges != nil && (len(m.FileChanges.IDs) > 0 || m.FileChanges.Warning != "") {
			cur = append(cur, m.FileChanges)
		}
		for _, tc := range m.ToolCalls {
			if tc != nil && tc.Changes != nil && (len(tc.Changes.IDs) > 0 || tc.Changes.Warning != "") {
				cur = append(cur, tc.Changes)
			}
		}
	}
	flush()
	if len(matched) > 0 {
		return matched
	}
	return latest
}

func collectRefsFromLLMMessages(msgs []llm.Message, wantTurn int) []*llm.FileChangeRef {
	turn := 0
	var matched, latest []*llm.FileChangeRef
	var cur []*llm.FileChangeRef
	flush := func() {
		if len(cur) == 0 {
			return
		}
		if wantTurn > 0 && turn == wantTurn {
			matched = append([]*llm.FileChangeRef(nil), cur...)
		}
		latest = append([]*llm.FileChangeRef(nil), cur...)
		cur = nil
	}
	for i := range msgs {
		m := &msgs[i]
		if m.Role == llm.RoleUser && !m.IsToolResultOnly() && !m.Synthetic && !m.MidTurn && !m.Steered {
			flush()
			turn++
			continue
		}
		if m.FileChanges != nil && (len(m.FileChanges.IDs) > 0 || m.FileChanges.Warning != "") {
			cur = append(cur, m.FileChanges)
		}
		for j := range m.Content {
			if c := m.Content[j].Changes; c != nil && (len(c.IDs) > 0 || c.Warning != "") {
				cur = append(cur, c)
			}
		}
	}
	flush()
	if len(matched) > 0 {
		return matched
	}
	return latest
}

// FileDeleteConfirmState 保存文件永久删除二次确认弹窗的纯值路径集合。
type FileDeleteConfirmState struct {
	Paths []string
}

// FileConflictConfirmState 保存文件移动/复制同名冲突替换确认弹窗的纯值目标信息。
type FileConflictConfirmState struct {
	Srcs   []string
	DstDir string
	Cut    bool
	Name   string
}

// TerminalCloseConfirmState 保存运行中终端关闭二次确认弹窗的纯身份目标。
type TerminalCloseConfirmState struct {
	TabID int
	Title string
}

// TerminalRenameState 保存终端标签重命名弹窗的草稿与焦点状态。
type TerminalRenameState struct {
	TabID        int
	Draft        string
	InputHandle  ui.Element
	FocusPending bool
}

// SkinStudioState 保存换肤工坊主题存储、覆写缓存、弹窗及左侧栏快捷悬停浮层状态（主线程独占）。
type SkinStudioState struct {
	Store     *skinstudio.Store
	View      skinstudio.View
	LoadErr   error
	ActionErr error

	OverrideKey string
	OverrideRev int
	OverrideVal *theme.SkinOverride

	DialogOpen            bool
	SuppressBackdropPress bool
	RailBtnHandle         ui.Element
	RailHovered           bool
	RailHoverSig          *ui.Signal[bool]
	QuickPopoverOpen      bool
	QuickSuppressed       bool
	QuickHoverSince       time.Time
	QuickLeaveSince       time.Time
	QuickScroll           *ui.ScrollState
	Scroll                *ui.ScrollState
	SaveDialogOpen        bool
	SaveName              string
	SaveInputHandle       ui.Element
	SaveFocusPending      bool
	ImportDialogOpen      bool
	ImportSource          string
	ImportInputHandle     ui.Element
	ImportFocusPend       bool
	RemoveConfirm         *skinstudio.StudioSkin
}

// DismissQuickPopover 立即关闭左侧栏换肤工坊悬停快捷浮层并清零悬停计时。
func (s *SkinStudioState) DismissQuickPopover() {
	s.QuickPopoverOpen, s.QuickHoverSince, s.QuickLeaveSince = false, time.Time{}, time.Time{}
}

// OpenImageLightboxFor 在指定窗格所属窗口的 WindowScope 中打开全屏图片灯箱并关闭该窗口内的临时弹层。
func (a *App) OpenImageLightboxFor(paneID string, images []LightboxImage, index int) {
	if a == nil {
		return
	}
	a.WindowForPaneID(paneID).OpenImageLightbox(paneID, images, index)
}
