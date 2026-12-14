// entry.go 定义 preview 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package preview

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// Host 定义文件预览与交付审核面板所需的最小跨大域回调契约，并按 tabID 自治持有私有运行态。
type Host struct {
	BuildDocumentViewer              func(req stateplugins.DocumentViewerReq) bool
	BuildPreviewFileTree             func(keyPrefix, treeKey, openPath string, onPick func(path string))
	CleanupDocumentViewer            func(viewerID string)
	ClosePanelAddMenu                func()
	ConfigureDocumentMarkdownOptions func(opts *markdown.Options, p theme.Palette, docDir, docText string)
	DisposePreviewFileTree           func(treeKey string)
	EnsureMemoryDocTab               func(sessionID, docID string) (ref statewf.PanelTabRef, active bool)
	EnsurePreviewTab                 func(filePath string) (statewf.PanelTabRef, bool)
	EnsureReviewTab                  func() (statewf.PanelTabRef, bool)
	FocusLatestPreviewTab            func() bool
	MatchDocumentViewer              func(req stateplugins.DocumentViewerReq) bool
	NotifyPopoutWindows              func()
	OnPersistNeeded                  func(tabID int)
	OpenFilesPanel                   func()
	OpenURL                          func(rawURL, sessionID string, forceExternal bool) error
	PanelBoundsWidth                 func() float32
	PanelResizing                    func() bool
	PlumeEditorTheme                 func(p theme.Palette, bg s.Color) *editor.Theme
	PreparePreviewFileTree           func(treeKey, cwd string, extra []string, openPath string)
	PreviewFileTreeQuery             func(treeKey string) string
	ReplyMarkdownTheme               func(p theme.Palette) *markdown.Theme
	RequestDeliveryUndo              func(sessionID, cwd, turnKey, singlePath string, changeIDs []string)
	ResetPreviewFileTree             func(treeKey string)
	ResolveWebViewTarget             func(
		tabID int,
		fallback func(mygo.WebViewOptions) (*mygo.WebView, error),
	) (popout bool, windowID string, sessionID string, newWV func(mygo.WebViewOptions) *mygo.WebView)
	SetPreviewFileTreeQuery func(treeKey, query string)

	tabs           map[int]*TabState
	reviews        map[int]*ReviewTabState
	nextLocalTabID int
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

func previewTreeKey(tabID int) string {
	if tabID <= 0 {
		return ""
	}
	return fmt.Sprintf("preview-%d", tabID)
}

func (h *Host) tabState(tabID int) *TabState {
	if h == nil || tabID <= 0 || h.tabs == nil {
		return nil
	}
	return h.tabs[tabID]
}

func (h *Host) setTabState(tabID int, st *TabState) {
	if h == nil || tabID <= 0 {
		return
	}
	if st == nil {
		delete(h.tabs, tabID)
		return
	}
	if h.tabs == nil {
		h.tabs = map[int]*TabState{}
	}
	if st.TreeKey == "" {
		st.TreeKey = previewTreeKey(tabID)
	}
	h.tabs[tabID] = st
}

func (h *Host) ensureTabState(ref statewf.PanelTabRef) *TabState {
	if h == nil || ref.ID <= 0 {
		return nil
	}
	if st := h.tabState(ref.ID); st != nil {
		if norm := ref.Owner.Normalized(); norm != (statewf.PanelOwnerKey{}) {
			st.Owner = norm
		}
		if st.TreeKey == "" {
			st.TreeKey = previewTreeKey(ref.ID)
		}
		return st
	}
	st := &TabState{
		Owner:   ref.Owner.Normalized(),
		TreeKey: previewTreeKey(ref.ID),
		Wrap:    true,
	}
	h.setTabState(ref.ID, st)
	return st
}

func (h *Host) reviewState(tabID int) *ReviewTabState {
	if h == nil || tabID <= 0 || h.reviews == nil {
		return nil
	}
	return h.reviews[tabID]
}

func (h *Host) setReviewState(tabID int, rst *ReviewTabState) {
	if h == nil || tabID <= 0 {
		return
	}
	if rst == nil {
		delete(h.reviews, tabID)
		return
	}
	if h.reviews == nil {
		h.reviews = map[int]*ReviewTabState{}
	}
	h.reviews[tabID] = rst
}

func (h *Host) allocLocalTabID() int {
	h.nextLocalTabID++
	for (h.tabs != nil && h.tabs[h.nextLocalTabID] != nil) || (h.reviews != nil && h.reviews[h.nextLocalTabID] != nil) {
		h.nextLocalTabID++
	}
	return h.nextLocalTabID
}

func (h *Host) sortedTabIDs() []int {
	if h == nil || len(h.tabs) == 0 {
		return nil
	}
	ids := make([]int, 0, len(h.tabs))
	for id := range h.tabs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (h *Host) sortedReviewIDs() []int {
	if h == nil || len(h.reviews) == 0 {
		return nil
	}
	ids := make([]int, 0, len(h.reviews))
	for id := range h.reviews {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (h *Host) tabIDForState(target *TabState) int {
	if h == nil || target == nil {
		return 0
	}
	for _, id := range h.sortedTabIDs() {
		if h.tabs[id] == target {
			return id
		}
	}
	return 0
}

type view struct {
	rt                          *state.Runtime
	signals                     *kit.UISignals
	prefs                       *state.Preferences
	agentRuntime                *state.AgentRuntimeState
	hostBridge                  *state.HostBridgeState
	sidebarResizer              *kit.EdgeResizerState
	host                        *Host
	currentID                   func() string
	currentWindow               func() *state.WindowScope
	windowByID                  func(string) *state.WindowScope
	findSession                 func(string) (session.Summary, bool)
	openLocalPath               func(string)
	projectForSession           func(string) *project.Project
	pushToast                   func(ui.Toast)
	reduceMotion                func() bool
	resolvedCodeFont            func() string
	savePreferences             func()
	sessionCWD                  func(string) string
	captureRestoredReviewInputs func(sessionID, cwd, turnKey string) state.RestoredReviewInputs
}

func newView(a *state.App, h *Host) *view {
	if a == nil {
		return &view{
			signals:                     &kit.UISignals{},
			prefs:                       &state.Preferences{},
			agentRuntime:                &state.AgentRuntimeState{},
			hostBridge:                  &state.HostBridgeState{},
			sidebarResizer:              &kit.EdgeResizerState{},
			host:                        h.orEmpty(),
			currentID:                   func() string { return "" },
			currentWindow:               func() *state.WindowScope { return nil },
			windowByID:                  func(string) *state.WindowScope { return nil },
			findSession:                 func(string) (session.Summary, bool) { return session.Summary{}, false },
			openLocalPath:               func(string) {},
			projectForSession:           func(string) *project.Project { return nil },
			pushToast:                   func(ui.Toast) {},
			reduceMotion:                func() bool { return false },
			resolvedCodeFont:            func() string { return "" },
			savePreferences:             func() {},
			sessionCWD:                  func(string) string { return "" },
			captureRestoredReviewInputs: func(string, string, string) state.RestoredReviewInputs { return state.RestoredReviewInputs{} },
		}
	}
	return &view{
		rt:                          a.RT,
		signals:                     &a.Signals,
		prefs:                       &a.Prefs,
		agentRuntime:                &a.AgentRuntime,
		hostBridge:                  &a.Host,
		sidebarResizer:              &a.SidebarResizer,
		host:                        h.orEmpty(),
		currentID:                   func() string { return a.CurrentID },
		currentWindow:               a.CurrentWindow,
		windowByID:                  a.Window,
		findSession:                 a.FindSession,
		openLocalPath:               a.OpenLocalPath,
		projectForSession:           a.ProjectForSession,
		pushToast:                   a.PushToast,
		reduceMotion:                a.ReduceMotion,
		resolvedCodeFont:            a.ResolvedCodeFont,
		savePreferences:             a.SavePreferences,
		sessionCWD:                  a.SessionCWD,
		captureRestoredReviewInputs: a.CaptureRestoredReviewInputs,
	}
}

func (a *view) closePanelAddMenu() {
	if a != nil && a.host != nil && a.host.ClosePanelAddMenu != nil {
		a.host.ClosePanelAddMenu()
	}
}

func (a *view) notifyPopoutWindows() {
	if a != nil && a.host != nil && a.host.NotifyPopoutWindows != nil {
		a.host.NotifyPopoutWindows()
	}
}

func (a *view) notifyPersistNeeded(tabID int) {
	if a != nil && a.host != nil && a.host.OnPersistNeeded != nil && tabID > 0 {
		a.host.OnPersistNeeded(tabID)
	}
}

func (a *view) isPanelResizing() bool {
	if a != nil && a.host != nil && a.host.PanelResizing != nil {
		return a.host.PanelResizing()
	}
	return false
}

func (a *view) resolveWebViewTarget(
	tabID int,
	st *TabState,
	fallback func(mygo.WebViewOptions) (*mygo.WebView, error),
) (popout bool, windowID, sessionID string, newWV func(mygo.WebViewOptions) *mygo.WebView) {
	if a != nil && a.host != nil && a.host.ResolveWebViewTarget != nil {
		return a.host.ResolveWebViewTarget(tabID, fallback)
	}
	windowID = state.MainWindowID
	if st != nil && st.Owner.WindowID != "" {
		windowID = st.Owner.WindowID
		popout = st.isPopout()
	}
	sessionID = a.ownerSessionForPreviewState(st)
	rawFactory := fallback
	if rawFactory == nil && a != nil && a.hostBridge != nil {
		rawFactory = a.hostBridge.NewWebView
	}
	return popout, windowID, sessionID, state.WrapWebViewFactory(rawFactory)
}

// BuildPreviewPane 渲染文件预览标签页。
func BuildPreviewPane(a *state.App, h *Host, ref statewf.PanelTabRef) {
	newView(a, h).buildPreviewPane(ref)
}

// BuildReviewPane 渲染隐藏交付审核标签页。
func BuildReviewPane(a *state.App, h *Host, ref statewf.PanelTabRef) {
	newView(a, h).buildReviewPane(ref)
}

// OpenReviewPanel 打开或复用隐藏的交付审核标签页。
func OpenReviewPanel(a *state.App, h *Host, sessionID, cwd, turnKey, title, singleFile string, sum filechanges.Summary) {
	newView(a, h).openReviewPanel(sessionID, cwd, turnKey, title, singleFile, sum)
}

// PrepareRestoredReviewPanel 从当前会话交付缓存或持久化消息快照回填重启恢复的审核变更面板摘要与默认展开项。
func PrepareRestoredReviewPanel(a *state.App, sessionID string, st *ReviewTabState) {
	if a == nil || st == nil {
		return
	}
	newView(a, nil).prepareRestoredReview(sessionID, st)
}

func (a *view) prepareRestoredReview(sessionID string, st *ReviewTabState) {
	if a == nil || st == nil || st.disposed {
		return
	}
	a.agentRuntime.Workflow.EnsureInit()
	if st.OpenFiles == nil {
		st.OpenFiles = map[string]bool{}
	}
	if st.DiffStates == nil {
		st.DiffStates = map[string]*editor.DiffState{}
	}
	applySummary := func(sum filechanges.Summary, undoing bool) {
		if len(sum.Files) == 0 {
			return
		}
		st.Undoing = undoing
		st.Summary = sum
		for _, f := range sum.Files {
			if st.SingleFile == "" || f.Path == st.SingleFile || f.DisplayPath == st.SingleFile {
				st.OpenFiles[f.Path] = true
			}
		}
	}
	if st.TurnKey != "" && a.agentRuntime.Workflow.Delivery != nil {
		if de, ok := a.agentRuntime.Workflow.Delivery.Entries[st.TurnKey]; ok && de != nil && len(de.Summary.Files) > 0 {
			applySummary(de.Summary, de.Undoing)
			return
		}
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = strings.TrimSpace(st.SessionID)
	}
	if sid == "" || a.agentRuntime.Workflow.FileChanges == nil {
		return
	}
	inputs := a.captureRestoredReviewInputs(sid, st.CWD, st.TurnKey)
	dispatch := a.rt.DispatchFn()
	if dispatch == nil {
		applySummary(state.BuildRestoredReviewSummary(inputs), false)
		return
	}
	a.rt.Spawn(func() {
		collected := state.BuildRestoredReviewSummary(inputs)
		if len(collected.Files) == 0 {
			return
		}
		dispatch(func() {
			if st.disposed || len(st.Summary.Files) > 0 {
				return
			}
			applySummary(collected, false)
			a.signals.Notify(kit.DomainPanel)
		})
	})
}

// FocusPreviewPanel 聚焦最近打开的文件预览标签页（无预览标签时打开文件树面板）。
func FocusPreviewPanel(a *state.App, h *Host) {
	newView(a, h).focusPreviewPanel()
}

// LoadFilePreview 触发指定 tabID 对应预览标签页的异步文件加载。
func LoadFilePreview(a *state.App, h *Host, tabID int) {
	st := h.tabState(tabID)
	if st == nil {
		return
	}
	newView(a, h).loadFilePreviewForTab(tabID, st, previewLoadOpts{})
}

// OpenFilePreview 打开或复用指定路径的文件预览标签页。
func OpenFilePreview(a *state.App, h *Host, filePath string) {
	newView(a, h).openFilePreview(filePath)
}

// OpenFilePreviewAtLine 打开或复用文件预览标签页并定位到指定行号。
func OpenFilePreviewAtLine(a *state.App, h *Host, filePath string, line int) {
	newView(a, h).openFilePreviewAtLine(filePath, line)
}

// OpenMemoryDocumentPreview 打开或复用来自 MCP 的内存只读文档预览标签页（严禁落盘原路径或允许写入）。
func OpenMemoryDocumentPreview(a *state.App, h *Host, sessionID, docID, name string, data []byte) error {
	if a == nil {
		return errors.New("preview: nil app")
	}
	return newView(a, h).openMemoryDocumentPreview(sessionID, docID, name, data)
}

// PreviewRelPath 计算文件相对于当前工作区的可读相对路径。
func PreviewRelPath(a *state.App, clean string) string {
	return newView(a, nil).previewRelPath(clean)
}

func (a *view) hasPluginDocumentViewer(st *TabState) bool {
	if a == nil || a.host.MatchDocumentViewer == nil || st == nil || strings.TrimSpace(st.Path) == "" {
		return false
	}
	return a.host.MatchDocumentViewer(stateplugins.DocumentViewerReq{FilePath: st.Path})
}

func (a *view) cleanupPluginDocumentViewer(tabID int, st *TabState) {
	if st != nil {
		st.PluginDocViewerMounted = false
	}
	if a != nil && a.host.CleanupDocumentViewer != nil && tabID > 0 {
		a.host.CleanupDocumentViewer(fmt.Sprintf("tab-%d", tabID))
	}
}

func (a *view) tryBuildPluginDocumentViewer(tabID int, st *TabState) bool {
	if a == nil || a.host.MatchDocumentViewer == nil || a.host.BuildDocumentViewer == nil ||
		tabID <= 0 || st == nil || st.ShowSource || strings.TrimSpace(st.Path) == "" {
		return false
	}
	popout, windowID, sid, newWV := a.resolveWebViewTarget(tabID, st, st.NewWebView)
	req := stateplugins.DocumentViewerReq{
		SessionID:     sid,
		ViewerID:      fmt.Sprintf("tab-%d", tabID),
		FilePath:      st.Path,
		Popout:        popout,
		WindowID:      windowID,
		NewWebView:    newWV,
		BuildFallback: func() {},
	}
	if !a.host.MatchDocumentViewer(req) {
		return false
	}
	rendered := false
	ui.Column().Key(fmt.Sprintf("prev-plugin-doc-%d", tabID)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
	).Children(func() {
		rendered = a.host.BuildDocumentViewer(req)
	})
	st.PluginDocViewerMounted = rendered
	return rendered
}

func previewRelToRootLex(root, cleanPath string) (string, bool) {
	cleanRoot := filepath.Clean(strings.TrimSpace(root))
	if cleanRoot == "" || cleanRoot == "." {
		return "", false
	}
	if rel, err := filepath.Rel(cleanRoot, cleanPath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel, true
	}
	return "", false
}

func previewRelToRoot(root, cleanPath, canonPath string) (string, bool) {
	if rel, ok := previewRelToRootLex(root, cleanPath); ok {
		return rel, true
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(root))
	if cleanRoot == "" || cleanRoot == "." || canonPath == "" {
		return "", false
	}
	if canonRoot := workspace.Canonical(cleanRoot); canonRoot != "" {
		if rel, err := filepath.Rel(canonRoot, canonPath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return rel, true
		}
	}
	return "", false
}

func (a *view) workspaceForSession(sid string) (cwd string, extra []string, roots []string) {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		sid = a.currentID()
	}
	cwd = a.sessionCWD(sid)
	if proj := a.projectForSession(sid); proj != nil {
		extra = proj.ExtraFolders()
	}
	if cwd != "" {
		roots = append(roots, cwd)
	}
	roots = append(roots, extra...)
	return cwd, extra, roots
}

func (a *view) workspaceForState(st *TabState) (cwd string, extra []string, roots []string) {
	return a.workspaceForSession(a.ownerSessionForPreviewState(st))
}

func (a *view) currentWorkspaceRoots() []string {
	_, _, roots := a.workspaceForSession("")
	return roots
}

func (a *view) previewRelPathForOwner(clean string, owner statewf.PanelOwnerKey) string {
	_, _, roots := a.workspaceForSession(owner.SessionID)
	return previewRelPathInRoots(clean, roots)
}

func (a *view) previewExternalOpenTooltip(m locales.Messages, mode Mode) string {
	if previewShouldUseCodeEditor(mode) {
		if ed, ok := kit.PreferredEditorCachedFor(a.prefs.PreferredEditor); ok {
			return m.MdContextOpenInEditor(ed.Name)
		}
	}
	return m.PreviewOpenDefault()
}

func (a *view) openPreviewExternally(st *TabState) {
	if st == nil || st.Path == "" {
		return
	}
	if previewShouldUseCodeEditor(st.Mode) {
		if ed, ok := kit.PreferredEditorFor(a.prefs.PreferredEditor); ok {
			if err := kit.OpenPathInEditor(ed, st.Path, 0); err != nil {
				a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
			return
		}
	}
	a.openLocalPath(st.Path)
}

func (a *view) buildPreviewOpenRevealActions(keyPrefix string, filePath string, useExternalHelper bool, st *TabState) {
	ui.Row().Style(s.Gap(8)).Children(func() {
		action.Button(action.ButtonSpec{
			Key:   keyPrefix + "-open",
			Label: locales.PreviewOpenDefault,
			Tone:  action.ToneCard,
			Size:  action.SizeMD,
			OnClick: func() {
				if useExternalHelper && st != nil {
					a.openPreviewExternally(st)
					return
				}
				a.openLocalPath(filePath)
			},
		})
		action.Button(action.ButtonSpec{
			Key:     keyPrefix + "-show",
			Label:   locales.SettingsRevealInFinder,
			Tone:    action.ToneCard,
			Size:    action.SizeMD,
			OnClick: func() { mygo.Shell.ShowItemInFolder(filePath) },
		})
	})
}

func previewFallbackPresentation(m locales.Messages, st *TabState) (*ui.SVG, string) {
	sizeStr := kit.FormatByteSize(st.SizeBytes)
	switch st.FallbackReason {
	case FallbackImageTooLarge:
		meta := sizeStr
		if st.ImgW > 0 && st.ImgH > 0 {
			meta = fmt.Sprintf("%d × %d · %s", st.ImgW, st.ImgH, sizeStr)
		}
		return icons.Image, m.PreviewImageTooLargeSubtitle(meta)
	case FallbackImageDecodeFailed:
		return icons.Image, m.PreviewImageDecodeFailedSubtitle(sizeStr)
	default:
		return icons.File, m.PreviewBinarySubtitle(sizeStr)
	}
}

func (a *view) previewRelPath(clean string) string {
	return previewRelPathInRoots(clean, a.currentWorkspaceRoots())
}

func previewRelPathInRoots(clean string, roots []string) string {
	canonClean := workspace.Canonical(clean)
	for _, root := range roots {
		if r, ok := previewRelToRoot(root, clean, canonClean); ok && r != "." {
			return filepath.ToSlash(r)
		}
	}
	return kit.ShortenHomePath(clean)
}
