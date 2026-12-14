// entry.go 定义 preview 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package preview

import (
	"errors"
	"fmt"
	"path/filepath"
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
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// Host 定义文件预览与交付审核面板所需的最小跨大域回调契约。
type Host struct {
	BuildDocumentViewer              func(req stateplugins.DocumentViewerReq) bool
	BuildPreviewFileTree             func(keyPrefix string, st *state.FilesPanelState, openPath string, onPick func(path string))
	CleanupDocumentViewer            func(viewerID string)
	ConfigureDocumentMarkdownOptions func(opts *markdown.Options, p theme.Palette, docDir, docText string)
	MatchDocumentViewer              func(req stateplugins.DocumentViewerReq) bool
	OpenFilesPanel                   func()
	OpenURL                          func(rawURL, sessionID string, forceExternal bool) error
	PlumeEditorTheme                 func(p theme.Palette, bg s.Color) *editor.Theme
	PreparePreviewFileTree           func(st *state.FilesPanelState, cwd string, extra []string, openPath string)
	ReplyMarkdownTheme               func(p theme.Palette) *markdown.Theme
	RequestDeliveryUndo              func(sessionID, cwd, turnKey, singlePath string, changeIDs []string)
	WindowSyncer                     state.PanelWindowSyncer

	docStates map[int]*docPreviewRuntimeState
}

// DisposeTabDocState 释放指定文件预览标签页在 Host 中缓存的只读文档解析结果与表格交互状态。
func DisposeTabDocState(h *Host, tabID int) {
	if h == nil || h.docStates == nil {
		return
	}
	delete(h.docStates, tabID)
}

func (h *Host) docStateFor(tabID int) *docPreviewRuntimeState {
	if h == nil || tabID <= 0 || h.docStates == nil {
		return nil
	}
	return h.docStates[tabID]
}

func (h *Host) setDocState(tabID int, rt *docPreviewRuntimeState) {
	if h == nil || tabID <= 0 {
		return
	}
	if rt == nil {
		DisposeTabDocState(h, tabID)
		return
	}
	if h.docStates == nil {
		h.docStates = map[int]*docPreviewRuntimeState{}
	}
	h.docStates[tabID] = rt
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                   *state.Runtime
	signals              *kit.UISignals
	prefs                *state.Preferences
	panels               *state.PanelHostState
	agentRuntime         *state.AgentRuntimeState
	hostBridge           *state.HostBridgeState
	sidebarResizer       *kit.EdgeResizerState
	host                 *Host
	currentID            func() string
	currentWindow        func() *state.WindowScope
	closePanelAddMenu    func()
	dropActiveStartTab   func()
	ensureSessionPanel   func(string) *state.SessionPanelState
	findPanelTabByKind   func(state.PanelTabKind) *state.PanelTab
	findSession          func(string) (session.Summary, bool)
	insertPanelTab       func(*state.PanelTab)
	openLocalPath        func(string)
	projectForSession    func(string) *project.Project
	pushToast            func(ui.Toast)
	reduceMotion         func() bool
	resolvedCodeFont     func() string
	savePreferences      func()
	sessionCWD           func(string) string
	resolveWebViewTarget func(tab *state.PanelTab, fallback func(mygo.WebViewOptions) (*mygo.WebView, error)) (bool, string, string, func(mygo.WebViewOptions) *mygo.WebView)
}

func newView(a *state.App, h *Host) *view {
	if a == nil {
		return &view{host: h.orEmpty()}
	}
	return &view{
		rt:                 a.RT,
		signals:            &a.Signals,
		prefs:              &a.Prefs,
		panels:             &a.Panels,
		agentRuntime:       &a.AgentRuntime,
		hostBridge:         &a.Host,
		sidebarResizer:     &a.SidebarResizer,
		host:               h.orEmpty(),
		currentID:          func() string { return a.CurrentID },
		currentWindow:      a.CurrentWindow,
		closePanelAddMenu:  a.ClosePanelAddMenu,
		dropActiveStartTab: a.DropActiveStartTab,
		ensureSessionPanel: a.EnsureSessionPanel,
		findPanelTabByKind: a.FindPanelTabByKind,
		findSession:        a.FindSession,
		insertPanelTab:     a.InsertPanelTab,
		openLocalPath:      a.OpenLocalPath,
		projectForSession:  a.ProjectForSession,
		pushToast:          a.PushToast,
		reduceMotion:       a.ReduceMotion,
		resolvedCodeFont:   a.ResolvedCodeFont,
		savePreferences:    a.SavePreferences,
		sessionCWD:         a.SessionCWD,
		resolveWebViewTarget: func(tab *state.PanelTab, fallback func(mygo.WebViewOptions) (*mygo.WebView, error)) (bool, string, string, func(mygo.WebViewOptions) *mygo.WebView) {
			return state.ResolvePanelWebViewTarget(a, tab, fallback)
		},
	}
}

// BuildPreviewPane 渲染文件预览标签页。
func BuildPreviewPane(a *state.App, h *Host, tab *state.PanelTab) {
	newView(a, h).buildPreviewPane(tab)
}

// BuildReviewPane 渲染隐藏交付审核标签页。
func BuildReviewPane(a *state.App, h *Host, tab *state.PanelTab) {
	newView(a, h).buildReviewPane(tab)
}

// OpenReviewPanel 打开或复用隐藏的交付审核标签页。
func OpenReviewPanel(a *state.App, h *Host, sessionID, cwd, turnKey, title, singleFile string, sum filechanges.Summary) {
	newView(a, h).openReviewPanel(sessionID, cwd, turnKey, title, singleFile, sum)
}

// PrepareRestoredReviewPanel 从当前会话交付缓存或持久化消息快照回填重启恢复的审核变更面板摘要与默认展开项。
func PrepareRestoredReviewPanel(a *state.App, sessionID string, st *statewf.ReviewPanelState) {
	if a == nil || st == nil {
		return
	}
	a.AgentRuntime.Workflow.EnsureInit()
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
	if st.TurnKey != "" && a.AgentRuntime.Workflow.Delivery != nil {
		if de, ok := a.AgentRuntime.Workflow.Delivery.Entries[st.TurnKey]; ok && de != nil && len(de.Summary.Files) > 0 {
			applySummary(de.Summary, de.Undoing)
			return
		}
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = strings.TrimSpace(st.SessionID)
	}
	if sid == "" || a.AgentRuntime.Workflow.FileChanges == nil {
		return
	}
	inputs := a.CaptureRestoredReviewInputs(sid, st.CWD, st.TurnKey)
	if a.RT == nil || !a.RT.HasDispatch() {
		applySummary(state.BuildRestoredReviewSummary(inputs), false)
		return
	}
	rt := a.RT
	rt.Spawn(func() {
		collected := state.BuildRestoredReviewSummary(inputs)
		if len(collected.Files) == 0 {
			return
		}
		rt.Dispatch(func() {
			if len(st.Summary.Files) > 0 {
				return
			}
			applySummary(collected, false)
			a.Signals.Notify(kit.DomainPanel)
		})
	})
}

// FocusPreviewPanel 聚焦最近打开的文件预览标签页（无预览标签时打开文件树面板）。
func FocusPreviewPanel(a *state.App, h *Host) {
	newView(a, h).focusPreviewPanel()
}

// LoadFilePreview 触发指定预览状态的异步文件加载。
func LoadFilePreview(a *state.App, h *Host, st *state.PreviewPanelState) {
	newView(a, h).loadFilePreview(st)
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

// RefreshPreviewIfChanged 检测磁盘改动并在变化时无闪烁热刷新预览内容。
func RefreshPreviewIfChanged(a *state.App, h *Host, st *state.PreviewPanelState) {
	newView(a, h).refreshPreviewIfChanged(st)
}

func (a *view) hasPluginDocumentViewer(st *state.PreviewPanelState) bool {
	if a == nil || a.host.MatchDocumentViewer == nil || st == nil || strings.TrimSpace(st.Path) == "" {
		return false
	}
	return a.host.MatchDocumentViewer(stateplugins.DocumentViewerReq{FilePath: st.Path})
}

func (a *view) cleanupPluginDocumentViewer(tab *state.PanelTab, st *state.PreviewPanelState) {
	if st != nil {
		st.PluginDocViewerMounted = false
	}
	if a != nil && a.host.CleanupDocumentViewer != nil && tab != nil {
		a.host.CleanupDocumentViewer(fmt.Sprintf("tab-%d", tab.Id))
	}
}

func (a *view) tryBuildPluginDocumentViewer(tab *state.PanelTab, st *state.PreviewPanelState) bool {
	if a == nil || a.host.MatchDocumentViewer == nil || a.host.BuildDocumentViewer == nil ||
		tab == nil || st == nil || st.ShowSource || strings.TrimSpace(st.Path) == "" {
		return false
	}
	popout, windowID, sid, newWV := a.resolveWebViewTarget(tab, st.NewWebView)
	req := stateplugins.DocumentViewerReq{
		SessionID:     sid,
		ViewerID:      fmt.Sprintf("tab-%d", tab.Id),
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
	ui.Column().Key(fmt.Sprintf("prev-plugin-doc-%d", tab.Id)).Style(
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

func (a *view) workspaceForTab(tab *state.PanelTab) (cwd string, extra []string, roots []string) {
	sid := a.currentID()
	if tab != nil {
		for _, pw := range a.panels.PanelWindows {
			if pw != nil && pw.Tab == tab {
				sid = pw.OwnerSessionID
				break
			}
		}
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

func (a *view) currentWorkspaceRoots() []string {
	_, _, roots := a.workspaceForTab(nil)
	return roots
}

func (a *view) previewExternalOpenTooltip(m locales.Messages, mode state.PreviewMode) string {
	if previewShouldUseCodeEditor(mode) {
		if ed, ok := kit.PreferredEditorCachedFor(a.prefs.PreferredEditor); ok {
			return m.MdContextOpenInEditor(ed.Name)
		}
	}
	return m.PreviewOpenDefault()
}

func (a *view) openPreviewExternally(st *state.PreviewPanelState) {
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

func (a *view) buildPreviewOpenRevealActions(keyPrefix string, filePath string, useExternalHelper bool, st *state.PreviewPanelState) {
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

func previewFallbackPresentation(m locales.Messages, st *state.PreviewPanelState) (*ui.SVG, string) {
	sizeStr := kit.FormatByteSize(st.SizeBytes)
	switch st.FallbackReason {
	case state.PreviewFallbackImageTooLarge:
		meta := sizeStr
		if st.ImgW > 0 && st.ImgH > 0 {
			meta = fmt.Sprintf("%d × %d · %s", st.ImgW, st.ImgH, sizeStr)
		}
		return icons.Image, m.PreviewImageTooLargeSubtitle(meta)
	case state.PreviewFallbackImageDecodeFailed:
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

func (a *view) renderPreviewMarkdown(tab *state.PanelTab, st *state.PreviewPanelState) {
	pal := theme.Reader()
	if a.host.ReplyMarkdownTheme != nil {
		st.Md.Theme = func() *markdown.Theme { return a.host.ReplyMarkdownTheme(pal.Get()) }
	}
	st.Md.WrapCode = previewMarkdownWrapCode(len(st.Text))
	st.Md.ShareSelection = true
	st.Md.Reveal = nil
	if a.host.ConfigureDocumentMarkdownOptions != nil {
		a.host.ConfigureDocumentMarkdownOptions(&st.Md, pal.Peek(), filepath.Dir(st.Path), st.Text)
	}
	scrollSt := kit.EnsureScroll(&st.ScrollState)
	prep := st.MdPrepared
	if (prep == nil || prep.Source() != st.Text) && len(st.Text) >= previewMdChunkMinBytes {
		prep = preparePreviewMarkdown(st.Text)
		st.MdPrepared = prep
	}
	if prep != nil && prep.ChunkCount() > 1 {
		indices := make([]int, prep.ChunkCount())
		for i := range indices {
			indices[i] = i
		}
		wrap := ui.Box().Key(fmt.Sprintf("prev-md-list-wrap-%d-%d", tab.Id, st.ContentGen)).
			Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).
			Selectable()
		wrap.Children(func() {
			anchor := layout.NewResizeScrollAnchor()
			var listEl *ui.ListElement[int, int]
			listEl = ui.List(indices, func(i int) int { return i }, func(i int, row ui.ListRow) {
				anchor.TrackRow(row.Index, row.Element())
				topPad, botPad := float32(12), float32(0)
				if i > 0 {
					var mdTheme *markdown.Theme
					if st.Md.Theme != nil {
						mdTheme = ui.Untrack(st.Md.Theme)
					}
					topPad = prep.ChunkTopGap(i, mdTheme)
				}
				if i == prep.ChunkCount()-1 {
					botPad = 12
				}
				ui.Box().Key(fmt.Sprintf("prev-md-chunk-wrap-%d-%d", tab.Id, i)).Style(
					s.Width(s.Fill), s.MinWidth(0), s.Padding(topPad, 12, botPad, 12),
				).Children(func() {
					markdown.ViewChunk(prep, i, &st.Md).Key(fmt.Sprintf("prev-md-chunk-%d-%d-%d", tab.Id, st.ContentGen, i))
				})
			}).RowStyle(s.Of(s.Radius(0), s.Padding(0), s.Width(s.Fill))).Overscan(previewMarkdownOverscan(len(st.Text))).OnWidth(anchor.OnWidth)
			listEl.HoldRow(func() (int, float32, bool) {
				return anchor.Resolve(listEl.Bounds, listEl.Visible, func() float32 { return ui.Untrack(scrollSt.Y) }, nil)
			})
			ui.Watch(scrollSt.Scrolling, func(scrolling, _ bool) {
				if scrolling {
					anchor.ClearLock()
				}
			})
			listEl.Key(fmt.Sprintf("prev-md-list-%d-%d", tab.Id, st.ContentGen)).
				TrackScroll(scrollSt).Scrollbars(false).
				Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill))
			layout.AttachNativeListPhysics(fmt.Sprintf("prev-md-scroll-%d-%d", tab.Id, st.ContentGen), wrap, listEl.Element, scrollSt, layout.NativeScrollOptions{
				TopInset: 6, BottomInset: func() float32 { return 6 },
				OnScrollEvent: func(_ ui.ScrollEvent) { anchor.ClearLock() },
			})
		})
		return
	}
	layout.NativeScroll(fmt.Sprintf("prev-md-scroll-%d", tab.Id), scrollSt, layout.NativeScrollOptions{
		TopInset: 6, BottomInset: func() float32 { return 6 },
	}, func() {
		ui.Box().Key(fmt.Sprintf("prev-md-wrap-%d", tab.Id)).Style(
			s.Width(s.Fill), s.MinWidth(0), s.Padding(12, 12),
		).Children(func() {
			markdown.View(st.Text, &st.Md).Key(fmt.Sprintf("prev-md-view-%d-%d", tab.Id, st.ContentGen))
		})
	})
}
