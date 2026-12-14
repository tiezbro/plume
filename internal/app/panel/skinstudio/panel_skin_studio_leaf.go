// panel_skin_studio_leaf.go 维护换肤工坊按 tabID 自治的私有运行态表与 statewf.LeafPanel 四方法生命周期，
// 核心入口为 Leaf、NewLeaf 与 UpdateTabOwner。
package skinstudio

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
)

type tabRuntimeState struct {
	ID             int
	Owner          statewf.PanelOwnerKey
	Visible        bool
	SelectedSkinID string
	Scroll         *ui.ScrollState
}

type skinStudioRestoreBlobV1 struct {
	SelectedSkinID string `json:"selectedSkinId,omitempty"`
}

func (h *Host) ensureTabs() map[int]*tabRuntimeState {
	if h.tabs == nil {
		h.tabs = make(map[int]*tabRuntimeState)
	}
	return h.tabs
}

func (h *Host) tabState(tabID int) *tabRuntimeState {
	if h == nil || tabID <= 0 || h.tabs == nil {
		return nil
	}
	return h.tabs[tabID]
}

func (h *Host) setTabState(tabID int, st *tabRuntimeState) {
	if h == nil || tabID <= 0 || st == nil {
		return
	}
	h.ensureTabs()[tabID] = st
}

// Leaf 实现换肤工坊的 statewf.LeafPanel 四方法生命周期契约，仅在主线程调用且不持有 *state.App。
type Leaf struct {
	v *view
}

var _ statewf.LeafPanel = (*Leaf)(nil)

// NewLeaf 创建绑定到窄视图壳与宿主运行态表的换肤工坊叶子生命周期控制器。
func NewLeaf(a *state.App, h *Host) *Leaf {
	return &Leaf{v: newView(a, h)}
}

// Restore 按身份引用与可选 v1 恢复载荷初始化指定标签页的私有运行态；空 blob 或 JSON null 均合法。
func (l *Leaf) Restore(ref statewf.PanelTabRef, version int, blob json.RawMessage) error {
	if l == nil || l.v == nil {
		return errors.New("skinstudio: leaf is nil")
	}
	if !ref.Valid() {
		return fmt.Errorf("skinstudio: invalid panel tab ref: id=%d kind=%q", ref.ID, ref.Kind)
	}
	if version != 0 && version != statewf.PanelRestoreVersionV1 {
		return fmt.Errorf("skinstudio: unsupported restore version %d", version)
	}

	// 先完成可选恢复载荷反序列化，避免非法 JSON 污染既有运行态表。
	var payload skinStudioRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(blob, &payload); err != nil {
		return fmt.Errorf("skinstudio: decode restore blob: %w", err)
	}

	l.v.host.setTabState(ref.ID, &tabRuntimeState{
		ID:             ref.ID,
		Owner:          ref.Owner.Normalized(),
		SelectedSkinID: strings.TrimSpace(payload.SelectedSkinID),
	})
	return nil
}

// Snapshot 导出指定换肤工坊标签页的 v1 纯值恢复快照；仅当 SelectedSkinID 非空时编码 RestoreBlob。
func (l *Leaf) Snapshot(tabID int) (statewf.PanelLeafSnapshot, bool) {
	if l == nil || l.v == nil {
		return statewf.PanelLeafSnapshot{}, false
	}
	st := l.v.host.tabState(tabID)
	if st == nil {
		return statewf.PanelLeafSnapshot{}, false
	}
	snap := statewf.PanelLeafSnapshot{
		RestoreVersion: statewf.PanelRestoreVersionV1,
	}
	if sid := strings.TrimSpace(st.SelectedSkinID); sid != "" {
		if raw, err := json.Marshal(skinStudioRestoreBlobV1{SelectedSkinID: sid}); err == nil {
			snap.RestoreBlob = raw
		}
	}
	return snap, true
}

// SetVisible 更新换肤工坊标签页的显隐标记；隐藏时立即收起左侧栏悬停快捷浮层与计时态。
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
		l.v.host.quickCardHovered = false
		if l.v.skinStudio != nil {
			l.v.skinStudio.DismissQuickPopover()
		}
	}
}

// Dispose 清理指定标签页的滚动与悬停/浮层运行态并从宿主表移除该标签（幂等）。
func (l *Leaf) Dispose(tabID int) {
	if l == nil || l.v == nil {
		return
	}
	st := l.v.host.tabState(tabID)
	if st == nil {
		return
	}
	st.Visible = false
	st.Scroll = nil
	l.v.host.quickCardHovered = false
	if l.v.skinStudio != nil {
		l.v.skinStudio.DismissQuickPopover()
	}
	delete(l.v.host.tabs, tabID)
}

// UpdateTabOwner 更新指定换肤工坊标签页的归属键（用于草稿会话过户与跨窗停靠/弹出移交）。
func UpdateTabOwner(h *Host, tabID int, owner statewf.PanelOwnerKey) {
	st := h.tabState(tabID)
	if st == nil {
		return
	}
	st.Owner = owner.Normalized()
}
