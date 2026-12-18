// panel_preview_leaf.go 实现预览与审核叶子面板的 statewf.LeafPanel 四方法生命周期及面向 frame/files/windows/shell 的导出入口。
package preview

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

var _ statewf.LeafPanel = (*Leaf)(nil)

type previewRestoreBlobV1 struct {
	FilePath   string  `json:"filePath,omitempty"`
	ScrollY    float32 `json:"scrollY,omitempty"`
	ShowSource bool    `json:"showSource,omitempty"`
	Wrap       *bool   `json:"wrap,omitempty"`
}

type reviewRestoreBlobV1 struct {
	Dir        string `json:"dir,omitempty"`
	Title      string `json:"title,omitempty"`
	TurnKey    string `json:"turnKey,omitempty"`
	SingleFile string `json:"singleFile,omitempty"`
}

// Leaf 同时承载 "preview" 与 "review" 两种叶子面板的四方法生命周期，仅在主线程调用。
// 结构体不持有 *state.App，仅持有窄化视图壳与 Host 私有运行态表。
type Leaf struct {
	v *view
}

// NewLeaf 创建绑定到当前应用与预览 Host 的叶子面板生命周期适配器。
func NewLeaf(a *state.App, h *Host) *Leaf {
	return &Leaf{v: newView(a, h)}
}

// Restore 按 PanelTabRef 与 v1 RestoreBlob 重建 preview 或 review 标签运行态。
// 当 preview 缺少 filePath 或目标磁盘文件不存在时返回错误且不创建坏标签。
func (l *Leaf) Restore(ref statewf.PanelTabRef, version int, blob json.RawMessage) error {
	if !ref.Valid() {
		return fmt.Errorf("preview: invalid panel tab ref: id=%d kind=%q", ref.ID, ref.Kind)
	}
	if version != 0 && version != statewf.PanelRestoreVersionV1 {
		return fmt.Errorf("preview: unsupported restore version %d", version)
	}
	switch ref.Kind {
	case string(state.PanelReview):
		return l.restoreReview(ref, blob)
	case string(state.PanelPreview):
		return l.restorePreview(ref, blob)
	default:
		return fmt.Errorf("preview: unsupported panel kind %q", ref.Kind)
	}
}

func (l *Leaf) restoreReview(ref statewf.PanelTabRef, blob json.RawMessage) error {
	var payload reviewRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(blob, &payload); err != nil {
		return fmt.Errorf("preview: decode review restore blob: %w", err)
	}
	owner := ref.Owner.Normalized()
	sid := owner.SessionID
	dir := strings.TrimSpace(payload.Dir)
	if dir == "" {
		if sid != "" {
			dir = strings.TrimSpace(l.v.sessionCWD(sid))
		}
		if dir == "" {
			dir = strings.TrimSpace(l.v.sessionCWD(l.v.currentID()))
		}
	}
	if l.v.host.reviewState(ref.ID) != nil {
		l.Dispose(ref.ID)
	}
	rst := &ReviewTabState{
		Owner:      owner,
		SessionID:  sid,
		CWD:        dir,
		Title:      payload.Title,
		TurnKey:    payload.TurnKey,
		SingleFile: payload.SingleFile,
		OpenFiles:  map[string]bool{},
		DiffStates: map[string]*editor.DiffState{},
	}
	l.v.host.setReviewState(ref.ID, rst)
	l.v.prepareRestoredReview(sid, rst)
	return nil
}

func (l *Leaf) restorePreview(ref statewf.PanelTabRef, blob json.RawMessage) error {
	var payload previewRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(blob, &payload); err != nil {
		return fmt.Errorf("preview: decode preview restore blob: %w", err)
	}
	rawPath := strings.TrimSpace(payload.FilePath)
	if rawPath == "" {
		return errors.New("preview: restore blob missing filePath")
	}
	if _, err := os.Stat(rawPath); err != nil {
		return fmt.Errorf("preview: restore file unavailable %q: %w", rawPath, err)
	}
	wrapVal := true
	if payload.Wrap != nil {
		wrapVal = *payload.Wrap
	}
	if l.v.host.tabState(ref.ID) != nil {
		l.Dispose(ref.ID)
	}
	clean := filepath.Clean(rawPath)
	owner := ref.Owner.Normalized()
	st := &TabState{
		Owner:          owner,
		TreeKey:        previewTreeKey(ref.ID),
		Path:           clean,
		RelPath:        l.v.previewRelPathForOwner(clean, owner),
		Mode:           ModeLoading,
		ShowSource:     payload.ShowSource,
		Wrap:           wrapVal,
		PendingScrollY: payload.ScrollY,
	}
	l.v.host.setTabState(ref.ID, st)
	l.v.loadFilePreviewForTab(ref.ID, st, previewLoadOpts{})
	return nil
}

// Snapshot 在持久化边界导出 preview 或 review 标签的纯值恢复描述。
// MCP 内存只读文档（Path 为空）不可持久化，返回 false。
func (l *Leaf) Snapshot(tabID int) (statewf.PanelLeafSnapshot, bool) {
	if l == nil || l.v == nil || l.v.host == nil {
		return statewf.PanelLeafSnapshot{}, false
	}
	if st := l.v.host.tabState(tabID); st != nil {
		if strings.TrimSpace(st.Path) == "" {
			return statewf.PanelLeafSnapshot{}, false
		}
		scrollY := st.PendingScrollY
		if st.ScrollState != nil {
			if y := ui.Untrack(st.ScrollState.Y); y > 0 || scrollY == 0 {
				scrollY = y
			}
		}
		if st.Ed != nil && (st.Mode == ModeCode || (st.Mode == ModeMarkdown && st.ShowSource)) {
			scrollY = float32(st.Ed.ScrollY())
		}
		data, err := json.Marshal(previewRestoreBlobV1{
			FilePath:   st.Path,
			ScrollY:    scrollY,
			ShowSource: st.ShowSource,
			Wrap:       state.BoolPtr(st.Wrap),
		})
		if err != nil {
			return statewf.PanelLeafSnapshot{}, false
		}
		return statewf.PanelLeafSnapshot{
			RestoreVersion: statewf.PanelRestoreVersionV1,
			RestoreBlob:    data,
		}, true
	}
	if rst := l.v.host.reviewState(tabID); rst != nil {
		data, err := json.Marshal(reviewRestoreBlobV1{
			Dir:        rst.CWD,
			Title:      rst.Title,
			TurnKey:    rst.TurnKey,
			SingleFile: rst.SingleFile,
		})
		if err != nil {
			return statewf.PanelLeafSnapshot{}, false
		}
		return statewf.PanelLeafSnapshot{
			Title:          rst.Title,
			RestoreVersion: statewf.PanelRestoreVersionV1,
			RestoreBlob:    data,
		}, true
	}
	return statewf.PanelLeafSnapshot{}, false
}

// SetVisible 同步标签显隐状态；隐藏预览标签时暂停音视频、清零图片拖拽/滑行并收起快捷文件树。
func (l *Leaf) SetVisible(tabID int, visible bool) {
	if l == nil || l.v == nil || l.v.host == nil {
		return
	}
	if st := l.v.host.tabState(tabID); st != nil {
		st.Visible = visible
		if !visible {
			if st.VideoPlayer != nil {
				st.VideoPlayer.Pause()
			}
			if st.AudioPlayer != nil {
				st.AudioPlayer.Pause()
			}
			st.ImgView.Dragging = false
			st.ImgView.Gliding = false
			st.TreePopoverOpen = false
			if st.TreeKey != "" && l.v.host.ResetPreviewFileTree != nil {
				l.v.host.ResetPreviewFileTree(st.TreeKey)
			}
		}
		return
	}
	if rst := l.v.host.reviewState(tabID); rst != nil {
		rst.Visible = visible
	}
}

// Dispose 彻底释放指定 preview 或 review 标签占用的后台加载、媒体/WebView、文档缓存、文件树与 DiffState；重复调用严格幂等。
func (l *Leaf) Dispose(tabID int) {
	if l == nil || l.v == nil || l.v.host == nil || tabID <= 0 {
		return
	}
	if st := l.v.host.tabState(tabID); st != nil {
		treeKey := st.TreeKey
		st.StopLoad()
		st.CleanupMedia()
		st.Ed = nil
		if treeKey != "" && l.v.host.DisposePreviewFileTree != nil {
			l.v.host.DisposePreviewFileTree(treeKey)
		}
		if l.v.host.CleanupDocumentViewer != nil {
			l.v.host.CleanupDocumentViewer(fmt.Sprintf("tab-%d", tabID))
		}
		delete(l.v.host.tabs, tabID)
		return
	}
	if rst := l.v.host.reviewState(tabID); rst != nil {
		rst.disposed = true
		rst.Visible = false
		rst.DiffStates = nil
		rst.ImageDiffs = nil
		delete(l.v.host.reviews, tabID)
	}
}

// RefreshTabIfChanged 检测指定预览标签的磁盘改动并在变化时无闪烁热刷新内容。
func RefreshTabIfChanged(a *state.App, h *Host, tabID int) {
	st := h.tabState(tabID)
	if st == nil {
		return
	}
	newView(a, h).refreshPreviewIfChangedAt(tabID, st, 0)
}

// ResetPopoutState 在预览标签跨窗弹出或收回停靠时销毁旧窗口 WebView 句柄并重置瞬态交互状态与工厂。
func ResetPopoutState(h *Host, tabID int, newWebView func(mygo.WebViewOptions) (*mygo.WebView, error)) {
	st := h.tabState(tabID)
	if st == nil {
		return
	}
	st.TreePopoverOpen = false
	if st.TreeKey != "" && h.ResetPreviewFileTree != nil {
		h.ResetPreviewFileTree(st.TreeKey)
	}
	st.ImgView.Dragging = false
	st.ImgView.Gliding = false
	st.ImgView.LastViewW = 0
	st.ImgView.LastViewH = 0
	if st.VideoPlayer != nil {
		st.VideoPlayer.Pause()
	}
	if st.PdfWebView != nil && !st.PdfWebView.IsDestroyed() {
		st.PdfWebView.Destroy()
	}
	st.PdfWebView = nil
	st.PdfWebViewFailed = false
	if st.DocWebView != nil && !st.DocWebView.IsDestroyed() {
		st.DocWebView.Destroy()
	}
	st.DocWebView = nil
	st.DocWebViewFailed = false
	st.NewWebView = newWebView
}

// TabLabel 返回指定预览或审核标签的顶栏显示标题。
func TabLabel(h *Host, ref statewf.PanelTabRef, m locales.Messages) string {
	if ref.Kind == string(state.PanelReview) {
		if rst := h.reviewState(ref.ID); rst != nil && strings.TrimSpace(rst.Title) != "" {
			return rst.Title
		}
		return m.DeliveryReviewTab()
	}
	if st := h.tabState(ref.ID); st != nil {
		if st.Path != "" {
			return filepath.Base(st.Path)
		}
		if strings.TrimSpace(st.DocMemoryName) != "" {
			return st.DocMemoryName
		}
		if strings.TrimSpace(st.RelPath) != "" {
			return filepath.Base(st.RelPath)
		}
	}
	return m.PanelPreviewTab()
}

// TabIcon 返回指定预览或审核标签的矢量图标。
func TabIcon(h *Host, ref statewf.PanelTabRef) *ui.SVG {
	if ref.Kind == string(state.PanelReview) {
		return icons.FileCode
	}
	if st := h.tabState(ref.ID); st != nil {
		name := ""
		switch {
		case st.Path != "":
			name = filepath.Base(st.Path)
		case strings.TrimSpace(st.DocMemoryName) != "":
			name = st.DocMemoryName
		case strings.TrimSpace(st.RelPath) != "":
			name = filepath.Base(st.RelPath)
		}
		if name != "" {
			return icons.FileLookFor(name, false, false).Icon
		}
	}
	return icons.File
}

// TabTooltip 返回指定预览或审核标签的悬停提示文本。
func TabTooltip(h *Host, ref statewf.PanelTabRef, m locales.Messages) string {
	if ref.Kind == string(state.PanelReview) {
		if rst := h.reviewState(ref.ID); rst != nil && strings.TrimSpace(rst.Title) != "" {
			return rst.Title
		}
		return m.DeliveryReviewTab()
	}
	if st := h.tabState(ref.ID); st != nil {
		if st.Path != "" {
			return kit.ShortenHomePath(st.Path)
		}
		if strings.TrimSpace(st.DocMemoryName) != "" {
			return st.DocMemoryName
		}
	}
	return ""
}

// CloseTreePopovers 关闭当前 Host 内所有已打开的预览顶栏快捷文件树弹层并重置对应文件树检索状态。
func CloseTreePopovers(h *Host) {
	if h == nil || len(h.tabs) == 0 {
		return
	}
	for _, st := range h.tabs {
		if st == nil {
			continue
		}
		st.TreePopoverOpen = false
		if st.TreeKey != "" && h.ResetPreviewFileTree != nil {
			h.ResetPreviewFileTree(st.TreeKey)
		}
	}
}

// HasOpenTreePopover 报告指定预览标签当前是否打开了顶栏快捷文件树浮层。
func HasOpenTreePopover(h *Host, tabID int) bool {
	st := h.tabState(tabID)
	return st != nil && st.TreePopoverOpen
}

// ResetImageInteraction 清零指定预览标签的图片拖拽与滑行瞬态状态。
func ResetImageInteraction(h *Host, tabID int) {
	if st := h.tabState(tabID); st != nil {
		st.ImgView.Dragging = false
		st.ImgView.Gliding = false
	}
}

// UpdateTabOwner 在草稿过户或跨窗 Detach/Dock 移交时原地更新指定预览或审核标签的归属键。
func UpdateTabOwner(h *Host, tabID int, owner statewf.PanelOwnerKey) {
	norm := owner.Normalized()
	if st := h.tabState(tabID); st != nil {
		st.Owner = norm
		if st.Doc != nil && norm.SessionID != "" {
			st.Doc.SessionID = norm.SessionID
		}
	}
	if rst := h.reviewState(tabID); rst != nil {
		rst.Owner = norm
		if norm.SessionID != "" {
			rst.SessionID = norm.SessionID
		}
	}
}

// RepathTabs 在文件树重命名或移动路径后同步更新所有受影响预览标签的路径与相对展示路径。
func RepathTabs(a *state.App, h *Host, oldPath, newPath string) {
	if h == nil || len(h.tabs) == 0 {
		return
	}
	cleanOld := filepath.Clean(strings.TrimSpace(oldPath))
	cleanNew := filepath.Clean(strings.TrimSpace(newPath))
	if cleanOld == "" || cleanOld == "." || cleanNew == "" || cleanNew == "." {
		return
	}
	v := newView(a, h)
	for _, tabID := range h.sortedTabIDs() {
		st := h.tabs[tabID]
		if st == nil || st.Path == "" {
			continue
		}
		cur := filepath.Clean(st.Path)
		if cur == cleanOld {
			st.Path = cleanNew
			st.RelPath = v.previewRelPathForOwner(cleanNew, st.Owner)
			v.notifyPersistNeeded(tabID)
		} else if rel, err := filepath.Rel(cleanOld, cur); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			next := filepath.Join(cleanNew, rel)
			st.Path = next
			st.RelPath = v.previewRelPathForOwner(next, st.Owner)
			v.notifyPersistNeeded(tabID)
		}
	}
}

// TabIDsUnderPaths 返回所有路径命中 removed 集合（精确匹配或其子孙路径）的预览标签 ID（升序）。
func TabIDsUnderPaths(h *Host, removed []string) []int {
	if h == nil || len(h.tabs) == 0 || len(removed) == 0 {
		return nil
	}
	cleaned := make([]string, 0, len(removed))
	for _, r := range removed {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			cleaned = append(cleaned, filepath.Clean(trimmed))
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	isRemoved := func(p string) bool {
		cleanP := filepath.Clean(p)
		for _, cleanR := range cleaned {
			if cleanP == cleanR {
				return true
			}
			if rel, err := filepath.Rel(cleanR, cleanP); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return true
			}
		}
		return false
	}
	var ids []int
	for tabID, st := range h.tabs {
		if st != nil && st.Path != "" && isRemoved(st.Path) {
			ids = append(ids, tabID)
		}
	}
	slices.Sort(ids)
	return ids
}

// SetDeliveryReviewUndoing 同步更新匹配会话与回合的审核面板撤销锁状态。
func SetDeliveryReviewUndoing(h *Host, sessionID, turnKey string, undoing bool) {
	if h == nil || len(h.reviews) == 0 {
		return
	}
	for _, rst := range h.reviews {
		if rst == nil {
			continue
		}
		if sessionID != "" && rst.SessionID != sessionID {
			continue
		}
		if turnKey != "" && rst.TurnKey != turnKey {
			continue
		}
		rst.Undoing = undoing
	}
}

// SyncDeliveryReviewSummary 将异步水合或撤销刷新后的交付摘要同步回匹配的审核面板标签。
func SyncDeliveryReviewSummary(h *Host, sessionID, turnKey string, sum filechanges.Summary, undoing bool) {
	if h == nil || len(h.reviews) == 0 {
		return
	}
	livePrefix := state.DeliveryTurnPrefix(turnKey)
	for _, id := range h.sortedReviewIDs() {
		rst := h.reviews[id]
		if rst == nil {
			continue
		}
		matched := turnKey != "" && rst.TurnKey == turnKey
		if !matched && sessionID != "" && rst.SessionID == sessionID {
			if turnKey == "" {
				matched = true
			} else if len(rst.Summary.Files) == 0 {
				savedPrefix := state.DeliveryTurnPrefix(rst.TurnKey)
				matched = rst.TurnKey == "" || (livePrefix != "" && savedPrefix == livePrefix)
			}
		}
		if !matched {
			continue
		}
		wasEmpty := len(rst.Summary.Files) == 0
		next := sum
		if !wasEmpty {
			if len(next.Warnings) == 0 && len(rst.Summary.Warnings) > 0 {
				next.Warnings = rst.Summary.Warnings
			}
			if !next.Unrecorded && rst.Summary.Unrecorded {
				next.Unrecorded = true
			}
		}
		if turnKey != "" {
			rst.TurnKey = turnKey
		}
		rst.Summary = next
		rst.Undoing = undoing
		rst.DiffStates = map[string]*editor.DiffState{}
		rst.ImageDiffs = nil
		if rst.OpenFiles == nil {
			rst.OpenFiles = map[string]bool{}
		}
		if wasEmpty {
			for _, f := range next.Files {
				if rst.SingleFile == "" || f.Path == rst.SingleFile || f.DisplayPath == rst.SingleFile {
					rst.OpenFiles[f.Path] = true
				}
			}
		}
	}
}
