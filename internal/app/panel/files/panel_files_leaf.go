// panel_files_leaf.go 定义文件树面板私有运行态模型、Host 自治表与 statewf.LeafPanel 四方法生命周期实现。
package files

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
)

// FileTreeNode 表示文件树中的单个目录或文件节点（主线程独占）。
type FileTreeNode struct {
	Name     string
	Path     string
	IsDir    bool
	Open     bool
	Loaded   bool
	Loading  bool
	LoadErr  string
	Children []*FileTreeNode
}

// FileSearchHit 表示文件树搜索命中的单条文件路径与相对展示路径。
type FileSearchHit struct {
	Rel  string
	Path string
}

// FileClipboard 保存文件树内的复制/剪切路径列表与剪贴模式。
type FileClipboard struct {
	Paths []string
	Cut   bool
}

// TabState 持有单个文件树面板标签或预览下拉树的完整私有运行态（主线程独占，零互斥锁）。
type TabState struct {
	ID                int
	Owner             statewf.PanelOwnerKey
	Visible           bool
	WatchPaused       bool
	RootPath          string
	ExtraRoots        []string
	Roots             []*FileTreeNode
	SelectedPath      string
	SelectedPaths     map[string]bool
	AnchorPath        string
	PendingFocusPath  string
	FocusHandle       ui.Element
	Query             string
	PrevQuery         string
	SearchScope       string
	SearchHits        []FileSearchHit
	Searching         bool
	SearchGen         int
	SearchCancel      context.CancelFunc
	SearchTimer       *time.Timer
	SearchInputHandle ui.Element
	TreeGen           int
	TreeScrollTo      func(int)
	SearchScrollTo    func(int)
	TreeScroll        *ui.ScrollState
	SearchScroll      *ui.ScrollState

	CreatingFile  bool
	CreatingDir   bool
	CreateBaseDir string
	NewFileDraft  string
	NewFileInput  ui.Element

	RenamingPath       string
	RenameDraft        string
	RenameInput        ui.Element
	RenameFocusPending bool

	Clipboard       FileClipboard
	DragActivePath  string
	DragDeltaX      float32
	DragDeltaY      float32
	DragRowRects    map[string]ui.Rect
	DragSourcePaths []string
	DragHoverDir    string
	DragHoverSince  time.Time
	DragHoverCancel func()
	WatchCancel     context.CancelFunc
	WatchGen        int

	watchCtx  context.Context
	searchCtx context.Context
}

// StopWatchers 递增监听世代号并取消当前标签的文件系统监听及在途搜索任务。
func (st *TabState) StopWatchers() {
	if st == nil {
		return
	}
	st.WatchGen++
	if st.WatchCancel != nil {
		st.WatchCancel()
		st.WatchCancel = nil
	}
	st.watchCtx = nil
	st.StopSearch()
}

// StopSearch 递增搜索世代号、停止防抖定时器并取消在途目录遍历协程，使迟到的主线程回调被自动丢弃。
func (st *TabState) StopSearch() {
	if st == nil {
		return
	}
	st.SearchGen++
	if st.SearchTimer != nil {
		st.SearchTimer.Stop()
		st.SearchTimer = nil
	}
	if st.SearchCancel != nil {
		st.SearchCancel()
		st.SearchCancel = nil
	}
	st.searchCtx = nil
	st.Searching = false
}

// AllRoots 返回清洗并去重后的工作区主根目录与额外项目目录列表。
func (st *TabState) AllRoots() []string {
	if st == nil {
		return nil
	}
	var out []string
	if st.RootPath != "" {
		out = append(out, filepath.Clean(st.RootPath))
	}
	for _, r := range st.ExtraRoots {
		c := filepath.Clean(r)
		if c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

type filesRestoreBlobV1 struct {
	Dir string `json:"dir,omitempty"`
}

var _ statewf.LeafPanel = (*Leaf)(nil)

// Leaf 实现文件树面板的 statewf.LeafPanel 四方法生命周期契约（主线程独占，不持有 *state.App）。
type Leaf struct {
	v *view
	h *Host
}

// NewLeaf 创建文件树叶子面板生命周期控制器；所有运行态由 h 私有表托管，结构体本身不持有 *state.App。
func NewLeaf(a *state.App, h *Host) *Leaf {
	host := h.orEmpty()
	return &Leaf{
		v: newView(a, host),
		h: host,
	}
}

// Restore 校验身份引用与恢复版本，解码 v1 RestoreBlob，建立私有运行态并绑定目录树与文件系统监听。
func (l *Leaf) Restore(ref statewf.PanelTabRef, version int, blob json.RawMessage) error {
	if !ref.Valid() {
		return fmt.Errorf("files: invalid panel tab ref (id=%d kind=%q)", ref.ID, ref.Kind)
	}
	if version != 0 && version != statewf.PanelRestoreVersionV1 {
		return fmt.Errorf("files: unsupported restore version %d", version)
	}
	var payload filesRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(blob, &payload); err != nil {
		return fmt.Errorf("files: decode restore blob: %w", err)
	}

	owner := ref.Owner.Normalized()
	sid := owner.SessionID
	if sid == "" {
		sid = l.v.currentID()
	}
	dir := strings.TrimSpace(payload.Dir)
	if dir == "" {
		if sid != "" {
			dir = l.v.sessionCWD(sid)
		} else {
			dir = l.v.currentSessionCWD()
		}
	}
	var extra []string
	if proj := l.v.projectForSession(sid); proj != nil {
		extra = proj.ExtraFolders()
	}

	st, _ := l.h.ensureTab(ref)
	st.Owner = owner
	st.Visible = true
	st.WatchPaused = false
	l.v.rebindFilesPanel(st, dir, extra, true)
	// 若同目录幂等重恢复前监听已暂停，此处补齐恢复监听。
	if st.WatchCancel == nil && len(st.AllRoots()) > 0 {
		l.v.startFilesWatchers(st)
	}
	return nil
}

// Snapshot 在持久化边界导出指定文件树标签的纯值 v1 快照；未找到该标签时返回 false。
func (l *Leaf) Snapshot(tabID int) (statewf.PanelLeafSnapshot, bool) {
	st := l.h.tab(tabID)
	if st == nil {
		return statewf.PanelLeafSnapshot{}, false
	}
	snap := statewf.PanelLeafSnapshot{
		RestoreVersion: statewf.PanelRestoreVersionV1,
	}
	if dir := strings.TrimSpace(st.RootPath); dir != "" {
		raw, err := json.Marshal(filesRestoreBlobV1{Dir: dir})
		if err == nil {
			snap.RestoreBlob = raw
		}
	}
	return snap, true
}

// SetVisible 更新文件树标签的显隐态；隐藏时清理拖拽态并暂停搜索与文件监听，重新显示时按需恢复监听。
func (l *Leaf) SetVisible(tabID int, visible bool) {
	st := l.h.tab(tabID)
	if st == nil {
		return
	}
	st.Visible = visible
	if !visible {
		ResetFilesDragState(st)
		st.StopWatchers()
		st.WatchPaused = true
		return
	}
	if st.WatchPaused {
		st.WatchPaused = false
		if len(st.AllRoots()) > 0 {
			l.v.startFilesWatchers(st)
		}
	}
}

// Dispose 彻底清理指定文件树标签的拖拽定时器、搜索与文件监听并移除私有运行态表项（幂等）。
func (l *Leaf) Dispose(tabID int) {
	if tabID <= 0 {
		return
	}
	st := l.h.tab(tabID)
	if st == nil {
		return
	}
	// 因为后台目录读取可能在销毁后才投递回主线程，所以递增 TreeGen 使在途 loadFileTreeDir 回调失效。
	st.TreeGen++
	ResetFilesDragState(st)
	st.StopWatchers()
	st.Visible = false
	st.WatchPaused = false
	delete(l.h.tabs, tabID)
}

func (h *Host) ensureTabs() {
	if h.tabs == nil {
		h.tabs = map[int]*TabState{}
	}
}

func (h *Host) tab(tabID int) *TabState {
	if h == nil || tabID <= 0 || h.tabs == nil {
		return nil
	}
	return h.tabs[tabID]
}

func (h *Host) ensureTab(ref statewf.PanelTabRef) (*TabState, bool) {
	h.ensureTabs()
	if ref.ID > h.nextLocalTabID {
		h.nextLocalTabID = ref.ID
	}
	if st := h.tabs[ref.ID]; st != nil {
		st.ID = ref.ID
		return st, false
	}
	st := &TabState{
		ID:      ref.ID,
		Owner:   ref.Owner.Normalized(),
		Visible: true,
	}
	h.tabs[ref.ID] = st
	return st, true
}

func (h *Host) allocLocalTabRef(sessionID string) statewf.PanelTabRef {
	h.ensureTabs()
	for {
		h.nextLocalTabID++
		if _, exists := h.tabs[h.nextLocalTabID]; !exists {
			break
		}
	}
	return statewf.PanelTabRef{
		ID:   h.nextLocalTabID,
		Kind: "files",
		Owner: statewf.PanelOwnerKey{
			WindowID:  state.MainWindowID,
			SessionID: strings.TrimSpace(sessionID),
		},
	}
}

func (h *Host) findLocalTabForSession(sessionID string) *TabState {
	if h == nil || len(h.tabs) == 0 {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	ids := make([]int, 0, len(h.tabs))
	for id := range h.tabs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		st := h.tabs[id]
		if st == nil {
			continue
		}
		if sid == "" || strings.TrimSpace(st.Owner.SessionID) == sid || strings.TrimSpace(st.Owner.SessionID) == "" {
			return st
		}
	}
	return nil
}

func (h *Host) ensurePreviewTree(treeKey string) *TabState {
	key := strings.TrimSpace(treeKey)
	if h == nil || key == "" {
		return nil
	}
	if h.previewTrees == nil {
		h.previewTrees = map[string]*TabState{}
	}
	if st := h.previewTrees[key]; st != nil {
		return st
	}
	st := &TabState{}
	h.previewTrees[key] = st
	return st
}

func (h *Host) previewTree(treeKey string) *TabState {
	key := strings.TrimSpace(treeKey)
	if h == nil || key == "" || h.previewTrees == nil {
		return nil
	}
	return h.previewTrees[key]
}

func (h *Host) resetPreviewTree(treeKey string) {
	st := h.previewTree(treeKey)
	if st == nil {
		return
	}
	st.TreeGen++
	st.StopSearch()
	st.Query = ""
	st.PrevQuery = ""
	st.SearchScope = ""
	st.SearchHits = nil
	st.Searching = false
	if st.SearchScroll != nil {
		st.SearchScroll.ScrollTo(0, 0)
	}
}

func (h *Host) disposePreviewTree(treeKey string) {
	key := strings.TrimSpace(treeKey)
	if h == nil || key == "" || h.previewTrees == nil {
		return
	}
	if st := h.previewTrees[key]; st != nil {
		st.TreeGen++
		ResetFilesDragState(st)
		st.StopWatchers()
		delete(h.previewTrees, key)
	}
}

func windowScopeID(win *state.WindowScope) string {
	if win == nil || strings.TrimSpace(win.WindowID) == "" {
		return state.MainWindowID
	}
	return win.WindowID
}

func (h *Host) registerConfirmTarget(st *TabState) int {
	if h == nil || st == nil {
		return 0
	}
	if st.ID > 0 && h.tabs != nil && h.tabs[st.ID] == st {
		return st.ID
	}
	if h.adHocConfirmTabs == nil {
		h.adHocConfirmTabs = map[int]*TabState{}
	}
	h.nextAdHocTabID--
	id := h.nextAdHocTabID
	h.adHocConfirmTabs[id] = st
	return id
}

func (h *Host) releaseConfirmTarget(id int) *TabState {
	if h == nil || id == 0 {
		return nil
	}
	if id > 0 {
		return h.tab(id)
	}
	if h.adHocConfirmTabs == nil {
		return nil
	}
	st := h.adHocConfirmTabs[id]
	delete(h.adHocConfirmTabs, id)
	return st
}

func (h *Host) setConfirmDeleteTab(winID string, st *TabState) {
	if h == nil {
		return
	}
	h.clearConfirmDeleteTab(winID)
	if h.confirmDeleteTabs == nil {
		h.confirmDeleteTabs = map[string]int{}
	}
	if id := h.registerConfirmTarget(st); id != 0 {
		h.confirmDeleteTabs[winID] = id
	}
}

func (h *Host) takeConfirmDeleteTab(winID string) *TabState {
	if h == nil || h.confirmDeleteTabs == nil {
		return nil
	}
	id := h.confirmDeleteTabs[winID]
	delete(h.confirmDeleteTabs, winID)
	return h.releaseConfirmTarget(id)
}

func (h *Host) clearConfirmDeleteTab(winID string) {
	if h == nil || h.confirmDeleteTabs == nil {
		return
	}
	if id, ok := h.confirmDeleteTabs[winID]; ok {
		delete(h.confirmDeleteTabs, winID)
		if id < 0 && h.adHocConfirmTabs != nil {
			delete(h.adHocConfirmTabs, id)
		}
	}
}

func (h *Host) setConfirmConflictTab(winID string, st *TabState) {
	if h == nil {
		return
	}
	h.clearConfirmConflictTab(winID)
	if h.confirmConflictTabs == nil {
		h.confirmConflictTabs = map[string]int{}
	}
	if id := h.registerConfirmTarget(st); id != 0 {
		h.confirmConflictTabs[winID] = id
	}
}

func (h *Host) takeConfirmConflictTab(winID string) *TabState {
	if h == nil || h.confirmConflictTabs == nil {
		return nil
	}
	id := h.confirmConflictTabs[winID]
	delete(h.confirmConflictTabs, winID)
	return h.releaseConfirmTarget(id)
}

func (h *Host) clearConfirmConflictTab(winID string) {
	if h == nil || h.confirmConflictTabs == nil {
		return
	}
	if id, ok := h.confirmConflictTabs[winID]; ok {
		delete(h.confirmConflictTabs, winID)
		if id < 0 && h.adHocConfirmTabs != nil {
			delete(h.adHocConfirmTabs, id)
		}
	}
}

func isElementFocused(el ui.Element) bool {
	if !el.Valid() {
		return false
	}
	return ui.Untrack(el.Focused)
}

func isElementFocusWithin(el ui.Element) bool {
	if !el.Valid() {
		return false
	}
	return ui.Untrack(el.FocusWithin)
}

func tabTooltipForState(st *TabState, m locales.Messages) string {
	if st != nil && strings.TrimSpace(st.RootPath) != "" {
		return kit.ShortenHomePath(st.RootPath)
	}
	return m.MenuProjectFiles()
}

func (a *view) ownerSessionID(st *TabState) string {
	if st != nil {
		if sid := strings.TrimSpace(st.Owner.SessionID); sid != "" {
			return sid
		}
	}
	return a.currentID()
}

func (a *view) closePanelAddMenu() {
	if a.host.ClosePanelAddMenu != nil {
		a.host.ClosePanelAddMenu()
	}
}

func (a *view) notifyPopoutWindows() {
	if a.host.NotifyPopoutWindows != nil {
		a.host.NotifyPopoutWindows()
	}
}

func (a *view) notifyPersist(tabID int) {
	if a.host.OnPersistNeeded != nil && tabID > 0 {
		a.host.OnPersistNeeded(tabID)
	}
}

func (a *view) notifyPanel() {
	if a.signals != nil {
		a.signals.Notify(kit.DomainPanel)
	}
}
