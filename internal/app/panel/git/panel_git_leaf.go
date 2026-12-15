// panel_git_leaf.go 实现 Git 叶子面板的 statewf.LeafPanel 四方法生命周期与面向 frame.Controller/shell 的辅助入口。
package git

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
)

var _ statewf.LeafPanel = (*Leaf)(nil)

type gitRestoreBlobV1 struct {
	Dir string `json:"dir,omitempty"`
}

// Leaf 承载 Git 叶子面板的 Restore/Snapshot/SetVisible/Dispose 四方法生命周期，仅在主线程调用。
// 结构体不持有 *state.App，仅持有窄化视图壳与 Host 私有运行态表。
type Leaf struct {
	v *view
}

// NewLeaf 创建绑定到当前应用与 Git Host 的叶子面板生命周期适配器。
func NewLeaf(a *state.App, h *Host) *Leaf {
	return &Leaf{v: newView(a, h)}
}

// Restore 按 PanelTabRef 与 v1 RestoreBlob 重建指定 tabID 的 Git 运行态并按需触发异步刷新。
func (l *Leaf) Restore(ref statewf.PanelTabRef, version int, blob json.RawMessage) error {
	if !ref.Valid() {
		return fmt.Errorf("git: invalid panel tab ref: id=%d kind=%q", ref.ID, ref.Kind)
	}
	if ref.Kind != string(state.PanelGit) {
		return fmt.Errorf("git: unsupported panel kind %q", ref.Kind)
	}
	if version != 0 && version != statewf.PanelRestoreVersionV1 {
		return fmt.Errorf("git: unsupported restore version %d", version)
	}
	var payload gitRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(blob, &payload); err != nil {
		return fmt.Errorf("git: decode restore blob: %w", err)
	}
	owner := ref.Owner.Normalized()
	dir := strings.TrimSpace(payload.Dir)
	if dir == "" {
		dir = strings.TrimSpace(l.v.sessionCWD(owner.SessionID))
		if dir == "" && owner.SessionID == "" {
			dir = strings.TrimSpace(l.v.currentSessionCWD())
		}
	}
	if existing := l.v.host.tabState(ref.ID); existing != nil {
		l.Dispose(ref.ID)
	}
	st := &TabState{
		Owner: owner,
		Cwd:   dir,
	}
	st.EnsureMaps()
	l.v.host.setTabState(ref.ID, st)
	if dir != "" {
		l.v.refreshGitPanel(st)
	}
	return nil
}

// Snapshot 在持久化边界导出指定 tabID 的纯值恢复快照（空目录省略 RestoreBlob）。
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
	if dir := strings.TrimSpace(st.Cwd); dir != "" {
		data, err := json.Marshal(gitRestoreBlobV1{Dir: dir})
		if err == nil {
			snap.RestoreBlob = data
		}
	}
	return snap, true
}

// SetVisible 在标签显隐切换时同步 Visible 状态；隐藏时取消后台静默 fetch 并收起所有瞬态下拉菜单。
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
		l.v.cancelSilentGitFetch(st)
		st.closeTransientMenus()
	}
}

// Dispose 彻底释放指定 tabID 占用的异步取消句柄、DiffState、位图、派生缓存与草稿并从 Host 移除；重复调用严格幂等。
func (l *Leaf) Dispose(tabID int) {
	if l == nil || l.v == nil || l.v.host == nil || tabID <= 0 {
		return
	}
	st := l.v.host.tabState(tabID)
	if st == nil {
		return
	}
	// 先置 disposed、清空可见态/弹窗/菜单并递增全部异步世代号，再取消上下文，确保在途后台回调回到主线程时被彻底拦截。
	st.disposed = true
	st.Visible = false
	st.Loading = false
	st.Busy = false
	st.CommitDialogOpen = false
	st.CommitAction = ""
	st.DiscardConfirm = nil
	st.DeleteBranchConfirm = ""
	st.closeTransientMenus()
	st.Gen++
	st.HistoryGen++
	st.BranchesGen++
	st.CompareGen++
	st.CommitFilesGen++
	if st.SyncCancel != nil {
		st.SyncCancel()
		st.SyncCancel = nil
	}
	st.SyncKind = ""
	if st.SilentFetchCancel != nil {
		st.SilentFetchCancel()
		st.SilentFetchCancel = nil
	}
	st.SilentFetching = false
	st.clearDiffCache()
	st.changesCache = gitChangesCache{}
	delete(l.v.host.tabs, tabID)
	// 先从 Host 移除当前标签，仅当其余存活标签不再引用同一仓库路径时才清理草稿，避免误删同仓库兄弟标签草稿。
	l.v.clearDiffDraftIfUnused(st)
}

// RefreshTab 按工作区目录变化或强制刷新请求同步指定 Git 标签页的仓库状态。
func RefreshTab(a *state.App, h *Host, tabID int, cwd string, force bool) {
	st := h.tabState(tabID)
	cwd = strings.TrimSpace(cwd)
	if st == nil || cwd == "" {
		return
	}
	v := newView(a, h)
	if st.Cwd != cwd {
		v.switchGitPanelCWD(st, cwd)
		return
	}
	if force {
		v.refreshGitPanel(st)
	}
}

// TabTooltip 返回指定 Git 标签页在面板顶栏的悬停提示文本。
func TabTooltip(h *Host, tabID int) string {
	if st := h.tabState(tabID); st != nil && st.Cwd != "" {
		return kit.ShortenHomePath(st.Cwd)
	}
	return "Git"
}

// TabHasDialog 报告指定 Git 标签页当前是否展示任意模态确认或提交弹窗。
func TabHasDialog(h *Host, tabID int) bool {
	return h.tabState(tabID).hasDialog()
}

// HasMainGitDialog 报告主窗口指定 Git 标签列表或环境卡片独立提交弹窗是否存在打开的模态框。
func HasMainGitDialog(h *Host, mainTabIDs []int) bool {
	if HasEnvCommitDialog(h) {
		return true
	}
	for _, id := range mainTabIDs {
		if TabHasDialog(h, id) {
			return true
		}
	}
	return false
}

// HasEnvCommitDialog 报告环境卡片独立提交弹窗当前是否处于打开状态。
func HasEnvCommitDialog(h *Host) bool {
	return h != nil && h.envCommit != nil && h.envCommit.CommitDialogOpen
}

// ConsumesEscape 报告指定 Git 标签页内是否有优先处理 Escape 的聚焦文本输入控件。
func ConsumesEscape(h *Host, tabID int) bool {
	st := h.tabState(tabID)
	if st == nil {
		return false
	}
	return isElementFocused(st.CommitInput) ||
		isElementFocused(st.CommitNewBranchInput) ||
		isElementFocused(st.NewBranchInput)
}

// UpdateTabOwner 在草稿过户或跨窗 Detach/Dock 移交时原地更新指定 Git 标签页的归属键。
func UpdateTabOwner(h *Host, tabID int, owner statewf.PanelOwnerKey) {
	if st := h.tabState(tabID); st != nil {
		st.Owner = owner.Normalized()
	}
}

// EnvCommitState 返回 Host 持有的环境卡片独立提交弹窗运行态（供联动同步与测试核查）。
func EnvCommitState(h *Host) *TabState {
	if h == nil {
		return nil
	}
	return h.envCommit
}

// InspectContext 返回指定 Git 标签页的只读上下文摘要（非仓库标记、分支名与变更文件数）。
func InspectContext(h *Host, tabID int) (notRepo bool, branch string, changes int, ok bool) {
	st := h.tabState(tabID)
	if st == nil {
		return false, "", 0, false
	}
	return !st.Status.IsRepo, st.Status.Branch, len(st.Status.Changes), true
}

func isElementFocused(el ui.Element) bool {
	if !el.Valid() {
		return false
	}
	return ui.Untrack(el.Focused)
}
