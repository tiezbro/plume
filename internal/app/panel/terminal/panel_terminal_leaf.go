// panel_terminal_leaf.go 定义终端面板按 tabID 自治的私有运行态表、statewf.LeafPanel 四方法生命周期及目录内复用/新建终端入口。
package terminal

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
)

// TerminalFactory 创建终端实例，默认使用 terminal.New，测试可替换为自定义 shell 或故障替身。
type TerminalFactory func(opts terminal.Options) (*terminal.Terminal, error)

// TabState 持有单个终端面板标签的完整私有运行态（主线程独占，零互斥锁）。
type TabState struct {
	ID                 int
	Owner              statewf.PanelOwnerKey
	Number             int
	Gen                int
	Dir                string
	DirIsFallbackHome  bool
	Term               *terminal.Terminal
	Title              string
	CustomTitle        string
	Exited             bool
	ExitCode           int
	InitErr            string
	SearchOpen         bool
	SearchFocusPending bool
	SearchQuery        string
	SearchHandle       ui.Element
	SearchStatus       terminal.SearchStatus
	TermDarkMix        float32
	TermDarkMixSet     bool
	TermThemeBg        s.Color
	TermThemeFg        s.Color
	TermFontFamily     string
	TermFontSize       float32
	Handle             ui.Element
	Visible            bool
}

type terminalRestoreBlobV1 struct {
	Dir         string `json:"dir,omitempty"`
	CustomTitle string `json:"customTitle,omitempty"`
}

var _ statewf.LeafPanel = (*Leaf)(nil)

// Leaf 实现终端面板的 statewf.LeafPanel 四方法生命周期契约（主线程独占，不持有 *state.App）。
type Leaf struct {
	v *view
	h *Host
}

// NewLeaf 创建终端叶子面板生命周期控制器；所有运行态由 h 私有表托管，结构体本身不持有 *state.App。
func NewLeaf(a *state.App, h *Host) *Leaf {
	host := h.orEmpty()
	return &Leaf{
		v: newView(a, host),
		h: host,
	}
}

// Restore 校验身份引用与恢复版本，解码 v1 RestoreBlob 并在私有运行态表中建立或重建终端 PTY。
func (l *Leaf) Restore(ref statewf.PanelTabRef, version int, blob json.RawMessage) error {
	if !ref.Valid() {
		return fmt.Errorf("terminal: invalid panel tab ref (id=%d kind=%q)", ref.ID, ref.Kind)
	}
	if version != 0 && version != statewf.PanelRestoreVersionV1 {
		return fmt.Errorf("terminal: unsupported restore version %d", version)
	}
	var payload terminalRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(blob, &payload); err != nil {
		return fmt.Errorf("terminal: decode restore blob: %w", err)
	}

	st := l.h.ensureTab(ref)
	if st.Term != nil {
		// 因为同一 tabID 重复 Restore 必须保持幂等且不泄漏旧 PTY，所以重启前先停止旧终端。
		l.v.stopTerminal(st)
	}
	st.Owner = ref.Owner.Normalized()
	st.Dir = strings.TrimSpace(payload.Dir)
	st.DirIsFallbackHome = false
	st.CustomTitle = strings.TrimSpace(payload.CustomTitle)
	st.SearchOpen = false
	st.SearchFocusPending = false
	st.SearchQuery = ""
	st.SearchStatus = terminal.SearchStatus{}
	st.Visible = true
	l.v.startTerminal(st)
	return nil
}

// Snapshot 在持久化边界导出指定终端标签的纯值 v1 快照；未找到该标签时返回 false。
func (l *Leaf) Snapshot(tabID int) (statewf.PanelLeafSnapshot, bool) {
	st := l.h.tab(tabID)
	if st == nil {
		return statewf.PanelLeafSnapshot{}, false
	}
	dir := strings.TrimSpace(st.Dir)
	if st.DirIsFallbackHome {
		dir = ""
	}
	customTitle := strings.TrimSpace(st.CustomTitle)
	snap := statewf.PanelLeafSnapshot{
		Title:          customTitle,
		RestoreVersion: statewf.PanelRestoreVersionV1,
	}
	if dir != "" || customTitle != "" {
		raw, err := json.Marshal(terminalRestoreBlobV1{
			Dir:         dir,
			CustomTitle: customTitle,
		})
		if err == nil {
			snap.RestoreBlob = raw
		}
	}
	return snap, true
}

// SetVisible 更新终端标签的显隐态；隐藏时仅清理查找聚焦等瞬态，保持活 PTY 零中断运行。
func (l *Leaf) SetVisible(tabID int, visible bool) {
	st := l.h.tab(tabID)
	if st == nil {
		return
	}
	st.Visible = visible
	if !visible {
		st.SearchFocusPending = false
	}
}

// Dispose 彻底停止并释放指定终端标签的 PTY 进程、移除私有运行态表项并清理关联托管元数据（幂等）。
func (l *Leaf) Dispose(tabID int) {
	if tabID <= 0 {
		return
	}
	if st := l.h.tab(tabID); st != nil {
		l.v.stopTerminal(st)
		st.SearchOpen = false
		st.SearchFocusPending = false
		st.Visible = false
		delete(l.h.tabs, tabID)
	}
	l.h.notifyDisposed(tabID)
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

func (h *Host) allocNumber() int {
	h.nextNum++
	return h.nextNum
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
		Kind: "terminal",
		Owner: statewf.PanelOwnerKey{
			WindowID:  state.MainWindowID,
			SessionID: strings.TrimSpace(sessionID),
		},
	}
}

func (h *Host) ensureTab(ref statewf.PanelTabRef) *TabState {
	h.ensureTabs()
	if st := h.tabs[ref.ID]; st != nil {
		if ref.ID > h.nextLocalTabID {
			h.nextLocalTabID = ref.ID
		}
		if st.Number <= 0 {
			st.Number = h.allocNumber()
		}
		return st
	}
	if ref.ID > h.nextLocalTabID {
		h.nextLocalTabID = ref.ID
	}
	st := &TabState{
		ID:      ref.ID,
		Owner:   ref.Owner.Normalized(),
		Number:  h.allocNumber(),
		Visible: true,
	}
	h.tabs[ref.ID] = st
	return st
}

func (h *Host) registerDisposeHook(fn func(tabID int)) {
	if h == nil || fn == nil {
		return
	}
	h.disposeHooks = append(h.disposeHooks, fn)
}

func (h *Host) notifyDisposed(tabID int) {
	if h == nil || tabID <= 0 {
		return
	}
	for _, fn := range h.disposeHooks {
		if fn != nil {
			fn(tabID)
		}
	}
}

// sessionTabIDs 返回目标会话的终端标签 ID 列表；优先经宿主回调查询，未配置时按私有表归属会话排序回退。
func (h *Host) sessionTabIDs(sessionID, currentSessionID string) []int {
	if h == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if h.SessionTerminalTabIDs != nil {
		return h.SessionTerminalTabIDs(sid)
	}
	cur := strings.TrimSpace(currentSessionID)
	ids := make([]int, 0, len(h.tabs))
	for id, st := range h.tabs {
		if st == nil {
			continue
		}
		ownerSID := strings.TrimSpace(st.Owner.SessionID)
		if sid == "" || ownerSID == sid || (ownerSID == "" && sid == cur) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func isLiveTab(st *TabState) bool {
	return st != nil && !st.Exited && st.Term != nil
}

func isElementFocused(el ui.Element) bool {
	if !el.Valid() {
		return false
	}
	return ui.Untrack(el.Focused)
}

func isPopoutOwner(owner statewf.PanelOwnerKey) bool {
	winID := strings.TrimSpace(owner.WindowID)
	return winID != "" && winID != state.MainWindowID
}

var sendTerminalCD = func(st *TabState, cmdline string) bool {
	if st == nil || st.Term == nil || cmdline == "" {
		return false
	}
	st.Term.Send([]byte(cmdline + "\r"))
	return true
}

func formatShellCDCommand(dir, shellKind string) string {
	clean := filepath.Clean(dir)
	switch normalizeShellKind(shellKind) {
	case ShellKindPowerShell:
		return "Set-Location -LiteralPath '" + strings.ReplaceAll(clean, "'", "''") + "'"
	case ShellKindCmd:
		return fmt.Sprintf(`cd /d "%s"`, strings.ReplaceAll(clean, `"`, `\"`))
	default:
		return "cd -- '" + strings.ReplaceAll(clean, "'", `'\''`) + "'"
	}
}

func (a *view) findReusableLiveTab(sessionID string) *TabState {
	if a.host.ActiveTerminalTabID != nil {
		if active := a.host.tab(a.host.ActiveTerminalTabID()); isLiveTab(active) {
			return active
		}
	}
	for _, id := range a.host.sessionTabIDs(sessionID, a.currentID()) {
		if st := a.host.tab(id); isLiveTab(st) {
			return st
		}
	}
	return nil
}

func (a *view) openInDir(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	cleanDir := filepath.Clean(dir)
	a.closePanelAddMenu()
	sid := a.currentID()
	if existing := a.findReusableLiveTab(sid); existing != nil {
		if a.host.RevealTab != nil {
			a.host.RevealTab(sid, existing.ID)
		}
		existing.Dir = cleanDir
		existing.DirIsFallbackHome = false
		cdCmd := formatShellCDCommand(cleanDir, detectShellKindForState(existing))
		sendTerminalCD(existing, cdCmd)
		a.notifyPersist(existing.ID)
		a.notifyPanel()
		a.focusElementDeferred(&existing.Handle)
		return
	}

	var (
		ref statewf.PanelTabRef
		ok  bool
	)
	if a.host.EnsureTerminalTab != nil {
		ref, ok = a.host.EnsureTerminalTab(sid, cleanDir, true)
		if !ok || !ref.Valid() {
			a.notifyPanel()
			return
		}
	} else {
		ref = a.host.allocLocalTabRef(sid)
	}

	st := a.host.tab(ref.ID)
	if st == nil || (st.Term == nil && st.InitErr == "") {
		a.startTab(ref, cleanDir)
		st = a.host.tab(ref.ID)
	}
	a.notifyPersist(ref.ID)
	a.notifyPanel()
	if st != nil && st.Term != nil {
		a.focusElementDeferred(&st.Handle)
	}
}

func (a *view) startTab(ref statewf.PanelTabRef, dir string) {
	if !ref.Valid() {
		return
	}
	st := a.host.ensureTab(ref)
	if st.Term != nil {
		a.stopTerminal(st)
	}
	if owner := ref.Owner.Normalized(); owner != (statewf.PanelOwnerKey{}) {
		st.Owner = owner
	}
	if trimmed := strings.TrimSpace(dir); trimmed != "" {
		st.Dir = trimmed
		st.DirIsFallbackHome = false
	}
	a.startTerminal(st)
}

func tabDisplayLabelForState(st *TabState, m locales.Messages) string {
	if st == nil {
		return m.PanelTerminalTabTitle(1)
	}
	base := strings.TrimSpace(st.CustomTitle)
	if base == "" {
		num := st.Number
		if num <= 0 {
			num = 1
		}
		base = m.PanelTerminalTabTitle(num)
	}
	if st.Exited {
		return base
	}
	if proc := extractTerminalProcessNameForDir(st.Title, st.Dir); proc != "" {
		return base + " · " + proc
	}
	return base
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
