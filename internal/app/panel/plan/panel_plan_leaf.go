// panel_plan_leaf.go 维护计划面板按 tabID 自治的私有运行态表与 statewf.LeafPanel 四方法生命周期，
// 核心入口为 TabState、Leaf、NewLeaf、TabLabel、TabTooltip、ConsumesEscape 与 UpdateTabOwner。
package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
)

// TabState 保存单个右侧「计划面板」标签页的私有运行态（主线程独占，零锁）。
type TabState struct {
	Owner              statewf.PanelOwnerKey
	Visible            bool
	LoadGen            int
	SessionID          string
	RequestID          string // 非空时正预览等审批的计划（启用划线留评论）
	Title              string
	FilePath           string
	Markdown           string
	Loading            bool
	ShowSource         bool
	SelectedIndex      int
	Plans              []statewf.ApprovedPlanEntry
	PickerOpen         bool
	PickerBtnHandle    ui.Element
	CommentInputHandle ui.Element
	Scroll             *ui.ScrollState
}

// ScrollState 返回计划面板的非空滚动状态（首次访问时惰性创建）。
func (s *TabState) ScrollState() *ui.ScrollState {
	if s == nil {
		return ui.NewScrollState()
	}
	return kit.EnsureScroll(&s.Scroll)
}

// ResetScroll 将计划面板滚动位置安全复位至顶部（未初始化时先创建滚动状态）。
func (s *TabState) ResetScroll() {
	if s == nil {
		return
	}
	s.ScrollState().ScrollTo(0, 0)
}

type planRestoreBlobV1 struct {
	Title      string `json:"title,omitempty"`
	FilePath   string `json:"filePath,omitempty"`
	RequestID  string `json:"requestId,omitempty"`
	ShowSource bool   `json:"showSource,omitempty"`
}

func (h *Host) ensureTabs() map[int]*TabState {
	if h.tabs == nil {
		h.tabs = make(map[int]*TabState)
	}
	return h.tabs
}

func (h *Host) tabState(tabID int) *TabState {
	if h == nil || tabID <= 0 || h.tabs == nil {
		return nil
	}
	return h.tabs[tabID]
}

func (h *Host) setTabState(tabID int, st *TabState) {
	if h == nil || tabID <= 0 || st == nil {
		return
	}
	h.ensureTabs()[tabID] = st
}

func (h *Host) ensureTabState(ref statewf.PanelTabRef) *TabState {
	if h == nil || ref.ID <= 0 {
		return nil
	}
	owner := ref.Owner.Normalized()
	if st := h.tabState(ref.ID); st != nil {
		if st.Owner == (statewf.PanelOwnerKey{}) && owner != (statewf.PanelOwnerKey{}) {
			st.Owner = owner
		}
		if strings.TrimSpace(st.SessionID) == "" && owner.SessionID != "" {
			st.SessionID = owner.SessionID
		}
		return st
	}
	st := &TabState{
		Owner:     owner,
		Visible:   true,
		SessionID: owner.SessionID,
	}
	h.setTabState(ref.ID, st)
	return st
}

func (h *Host) ensureLocalPlanTabRef(sessionID string) statewf.PanelTabRef {
	sid := strings.TrimSpace(sessionID)
	if h == nil {
		return statewf.PanelTabRef{
			ID:    1,
			Kind:  "plan",
			Owner: statewf.PanelOwnerKey{SessionID: sid},
		}
	}
	// 无宿主路由时按升序 tabID 确定性复用同会话已有本地计划标签，避免 Go map 遍历顺序抖动。
	if len(h.tabs) > 0 {
		ids := make([]int, 0, len(h.tabs))
		for id := range h.tabs {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			if tabSessionID(h.tabs[id]) == sid {
				return statewf.PanelTabRef{
					ID:    id,
					Kind:  "plan",
					Owner: h.tabs[id].Owner,
				}
			}
		}
	}
	for {
		h.nextLocalTabID++
		if _, exists := h.tabs[h.nextLocalTabID]; !exists {
			break
		}
	}
	return statewf.PanelTabRef{
		ID:    h.nextLocalTabID,
		Kind:  "plan",
		Owner: statewf.PanelOwnerKey{SessionID: sid},
	}
}

func tabSessionID(st *TabState) string {
	if st == nil {
		return ""
	}
	if sid := strings.TrimSpace(st.SessionID); sid != "" {
		return sid
	}
	return strings.TrimSpace(st.Owner.SessionID)
}

func isElementFocused(el ui.Element) bool {
	if !el.Valid() {
		return false
	}
	return ui.Untrack(el.Focused)
}

// Leaf 实现计划面板的 statewf.LeafPanel 四方法生命周期契约，仅在主线程调用且不持有 *state.App。
type Leaf struct {
	v *view
}

var _ statewf.LeafPanel = (*Leaf)(nil)

// NewLeaf 创建绑定到窄视图壳与宿主运行态表的计划面板叶子生命周期控制器。
func NewLeaf(a *state.App, h *Host) *Leaf {
	return &Leaf{v: newView(a, h)}
}

// Restore 按身份引用与 v1 恢复载荷重建指定计划标签的私有运行态，收集已批准计划并按需异步加载仍存在的计划文件。
func (l *Leaf) Restore(ref statewf.PanelTabRef, version int, blob json.RawMessage) error {
	if l == nil || l.v == nil {
		return errors.New("plan: leaf is nil")
	}
	if !ref.Valid() {
		return fmt.Errorf("plan: invalid panel tab ref: id=%d kind=%q", ref.ID, ref.Kind)
	}
	if version != 0 && version != statewf.PanelRestoreVersionV1 {
		return fmt.Errorf("plan: unsupported restore version %d", version)
	}

	// 先完成全部载荷反序列化校验，失败时保持原 h.tabs 不变（失败原子性）。
	var payload planRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(blob, &payload); err != nil {
		return fmt.Errorf("plan: decode restore blob: %w", err)
	}

	owner := ref.Owner.Normalized()
	sid := owner.SessionID
	nextGen := 0
	if prev := l.v.host.tabState(ref.ID); prev != nil {
		// 递增旧实例世代号，确保在途异步读盘回调不会回写到重建后的新标签态。
		prev.LoadGen++
		nextGen = prev.LoadGen
	}

	st := &TabState{
		Owner:      owner,
		LoadGen:    nextGen,
		SessionID:  sid,
		RequestID:  payload.RequestID,
		Title:      payload.Title,
		FilePath:   strings.TrimSpace(payload.FilePath),
		ShowSource: payload.ShowSource,
	}
	if l.v.viewFor != nil {
		st.Plans = collectApprovedPlansCached(l.v.agentRuntime, l.v.viewFor(sid))
	}
	l.v.host.setTabState(ref.ID, st)

	if path := st.FilePath; path != "" {
		if _, err := os.Stat(path); err == nil {
			l.v.loadPlanContentIfNeeded(ref.ID, st)
		} else {
			// 重启后原计划文件已不存在时清空失效路径，避免回落加载报错 Toast。
			st.FilePath = ""
		}
	}
	return nil
}

// Snapshot 导出指定计划标签页的 v1 纯值恢复快照；四项恢复字段均为空/false 时省略 RestoreBlob，标签不存在时返回 false。
func (l *Leaf) Snapshot(tabID int) (statewf.PanelLeafSnapshot, bool) {
	if l == nil || l.v == nil {
		return statewf.PanelLeafSnapshot{}, false
	}
	st := l.v.host.tabState(tabID)
	if st == nil {
		return statewf.PanelLeafSnapshot{}, false
	}
	snap := statewf.PanelLeafSnapshot{
		Title:          st.Title,
		RestoreVersion: statewf.PanelRestoreVersionV1,
	}
	if st.Title == "" && st.FilePath == "" && st.RequestID == "" && !st.ShowSource {
		return snap, true
	}
	if raw, err := json.Marshal(planRestoreBlobV1{
		Title:      st.Title,
		FilePath:   st.FilePath,
		RequestID:  st.RequestID,
		ShowSource: st.ShowSource,
	}); err == nil {
		snap.RestoreBlob = raw
	}
	return snap, true
}

// SetVisible 更新计划标签页的显隐标记；隐藏时自动关闭多计划下拉选择弹层。
func (l *Leaf) SetVisible(tabID int, visible bool) {
	if l == nil || l.v == nil {
		return
	}
	st := l.v.host.tabState(tabID)
	if st == nil {
		return
	}
	st.Visible = visible
	if !visible {
		st.PickerOpen = false
	}
}

// Dispose 递增 LoadGen 作废在途异步文件加载回调，清理浮层与滚动状态并从宿主运行态表移除该标签（幂等）。
func (l *Leaf) Dispose(tabID int) {
	if l == nil || l.v == nil {
		return
	}
	st := l.v.host.tabState(tabID)
	if st == nil {
		return
	}
	// 递增 LoadGen 使仍在后台执行的 os.ReadFile 回调在回到主线程时直接丢弃。
	st.LoadGen++
	st.Loading = false
	st.Visible = false
	st.PickerOpen = false
	st.PickerBtnHandle = ui.Element{}
	st.CommentInputHandle = ui.Element{}
	st.Scroll = nil
	delete(l.v.host.tabs, tabID)
}

func liveTabTitle(h *Host, st *TabState) string {
	if st == nil {
		return ""
	}
	if h != nil && h.plans != nil {
		if sid := tabSessionID(st); sid != "" {
			if pst := h.plans.Get(sid); pst != nil && pst.Plan != nil {
				if goal := strings.TrimSpace(pst.Plan.DisplayGoal()); goal != "" {
					return goal
				}
			}
		}
	}
	return strings.TrimSpace(st.Title)
}

// TabLabel 返回指定计划标签页的显示标题；优先读取当前会话活跃计划的 DisplayGoal，未设置时回落本地化默认名称。
func TabLabel(h *Host, tabID int, m locales.Messages) string {
	if title := liveTabTitle(h, h.tabState(tabID)); title != "" {
		return title
	}
	return m.PlanPanelTab()
}

// TabTooltip 返回指定计划标签页的悬停提示（优先展示精简文件路径，其次活跃计划标题或默认名称）。
func TabTooltip(h *Host, tabID int, m locales.Messages) string {
	if st := h.tabState(tabID); st != nil {
		if strings.TrimSpace(st.FilePath) != "" {
			return kit.ShortenHomePath(st.FilePath)
		}
		if title := liveTabTitle(h, st); title != "" {
			return title
		}
	}
	return m.PlanPanelTab()
}

// ConsumesEscape 报告指定计划标签页是否存在优先消费 Escape 的下拉弹层或聚焦评论输入框。
func ConsumesEscape(h *Host, tabID int) bool {
	st := h.tabState(tabID)
	if st == nil {
		return false
	}
	return st.PickerOpen || isElementFocused(st.CommentInputHandle)
}

// UpdateTabOwner 更新指定计划标签页的归属键（用于草稿会话过户与跨窗停靠/弹出移交）。
func UpdateTabOwner(h *Host, tabID int, owner statewf.PanelOwnerKey) {
	st := h.tabState(tabID)
	if st == nil {
		return
	}
	norm := owner.Normalized()
	st.Owner = norm
	if norm.SessionID != "" {
		st.SessionID = norm.SessionID
	}
}
