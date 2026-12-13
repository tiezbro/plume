// panel.go 定义右侧面板标签目录、元数据模型、宽度计算与边缘拖拽控制。
// 右侧边面板（对齐旧 Plume 的 PanelArea.tsx）：
// 统一多类型标签页外壳，支持开始页（start）、终端（terminal）、项目文件（files）、文件预览（preview）、Git（git）及诊断/插件动态面板。
package frame

import (
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/files"
	"plume/internal/app/panel/git"
	"plume/internal/app/panel/preview"
	"plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

// panelCatalogEntry 描述会在开始页与「+」添加面板菜单中列出的面板入口。
type panelCatalogEntry struct {
	kind         state.PanelTabKind
	title        string
	description  string
	icon         *ui.SVG
	shortcutHint string
	tailKey      ui.Key
	multiple     bool
	available    func(stateplugins.PanelAvailabilityContext) bool
}

func (e panelCatalogEntry) isAvailable(ctx stateplugins.PanelAvailabilityContext) bool {
	return e.available == nil || e.available(ctx)
}

// listedPanelCatalog 返回开始页与「+」菜单中列出的面板定义，顺序与文案对齐旧 Plume。
func listedPanelCatalog(m locales.Messages) []panelCatalogEntry {
	mac := runtime.GOOS == "darwin"
	gitHint := "Ctrl+Shift+R"
	filesHint := "Ctrl+P"
	termHint := "Ctrl+`"
	tasksHint := "Ctrl+J"
	traceHint := "Ctrl+L"
	if mac {
		gitHint = "⌘⇧R"
		filesHint = "⌘P"
		termHint = "⌃`"
		tasksHint = "⌘J"
		traceHint = "⌘L"
	}
	return []panelCatalogEntry{
		{
			kind:         state.PanelGit,
			title:        "Git",
			description:  m.PanelGitDesc(),
			icon:         icons.GitBranch,
			shortcutHint: gitHint,
			tailKey:      ui.KeyR,
			multiple:     false,
			available:    func(ctx stateplugins.PanelAvailabilityContext) bool { return strings.TrimSpace(ctx.CWD) != "" },
		},
		{
			kind:         state.PanelFiles,
			title:        m.MenuProjectFiles(),
			description:  m.PanelFilesDesc(),
			icon:         icons.Folder,
			shortcutHint: filesHint,
			tailKey:      ui.KeyP,
			multiple:     false,
			available: func(ctx stateplugins.PanelAvailabilityContext) bool {
				return ctx.Session && strings.TrimSpace(ctx.CWD) != ""
			},
		},
		{
			kind:         state.PanelTerminal,
			title:        m.PanelTerminalTitle(),
			description:  m.PanelTerminalDesc(),
			icon:         icons.SquareTerminal,
			shortcutHint: termHint,
			tailKey:      ui.KeyBackquote,
			multiple:     true,
		},
		{
			kind:         state.PanelTasks,
			title:        m.PanelTasksTitle(),
			description:  m.PanelTasksDesc(),
			icon:         icons.ListTodo,
			shortcutHint: tasksHint,
			tailKey:      ui.KeyJ,
			multiple:     false,
			available:    func(ctx stateplugins.PanelAvailabilityContext) bool { return ctx.Session },
		},
		{
			kind:         state.PanelTrace,
			title:        m.PanelTraceTitle(),
			description:  m.PanelTraceDesc(),
			icon:         icons.History,
			shortcutHint: traceHint,
			tailKey:      ui.KeyL,
			multiple:     false,
			available:    func(ctx stateplugins.PanelAvailabilityContext) bool { return ctx.Session },
		},
	}
}

// PanelTabLabel 使用当前全局语言返回指定面板标签的显示标题。
func PanelTabLabel(tab *state.PanelTab) string {
	return PanelTabLabelFor(tab, locales.In(i18n.Locale()))
}

// PanelTabLabelFor 使用给定语言包返回指定面板标签的显示标题。
func PanelTabLabelFor(tab *state.PanelTab, m locales.Messages) string {
	switch tab.Kind {
	case state.PanelStart:
		return m.PanelStartTab()
	case state.PanelFiles:
		return m.MenuProjectFiles()
	case state.PanelPreview:
		if tab.Preview != nil && tab.Preview.Path != "" {
			return filepath.Base(tab.Preview.Path)
		}
		return m.PanelPreviewTab()
	case state.PanelGit:
		return "Git"
	case state.PanelReview:
		if tab.Review != nil && strings.TrimSpace(tab.Review.Title) != "" {
			return tab.Review.Title
		}
		return m.DeliveryReviewTab()
	case state.PanelPlan:
		if tab.Plan != nil && strings.TrimSpace(tab.Plan.Title) != "" {
			return tab.Plan.Title
		}
		return m.PlanPanelTab()
	case state.PanelTasks:
		return m.PanelTasksTitle()
	case state.PanelTrace:
		return m.PanelTraceTitle()
	case state.PanelTerminal, "":
		return terminal.TerminalTabDisplayLabel(tab, m)
	default:
		if title := strings.TrimSpace(tab.Title); title != "" {
			return title
		}
		return string(tab.Kind)
	}
}

// PanelTabIcon 返回指定面板标签的 Lucide 矢量图标。
func PanelTabIcon(tab *state.PanelTab) *ui.SVG {
	switch tab.Kind {
	case state.PanelStart:
		return icons.Compass
	case state.PanelFiles:
		return icons.Folder
	case state.PanelPreview:
		if tab.Preview != nil && tab.Preview.Path != "" {
			return icons.FileLookFor(filepath.Base(tab.Preview.Path), false, false).Icon
		}
		return icons.File
	case state.PanelGit:
		return icons.GitBranch
	case state.PanelReview:
		return icons.FileCode
	case state.PanelPlan:
		return icons.FileText
	case state.PanelTasks:
		return icons.ListTodo
	case state.PanelTrace:
		return icons.History
	case state.PanelTerminal, "":
		return icons.SquareTerminal
	default:
		if tab.Icon != nil {
			return tab.Icon
		}
		return icons.Puzzle
	}
}

func panelTabTooltip(tab *state.PanelTab, m locales.Messages) string {
	switch tab.Kind {
	case state.PanelStart:
		return ""
	case state.PanelFiles:
		if tab.Files != nil {
			return kit.ShortenHomePath(tab.Files.RootPath)
		}
		return m.MenuProjectFiles()
	case state.PanelPreview:
		if tab.Preview != nil {
			return kit.ShortenHomePath(tab.Preview.Path)
		}
		return ""
	case state.PanelGit:
		if tab.Git != nil && tab.Git.Cwd != "" {
			return kit.ShortenHomePath(tab.Git.Cwd)
		}
		return "Git"
	case state.PanelReview:
		if tab.Review != nil && strings.TrimSpace(tab.Review.Title) != "" {
			return tab.Review.Title
		}
		return m.DeliveryReviewTab()
	case state.PanelPlan:
		if tab.Plan != nil && strings.TrimSpace(tab.Plan.FilePath) != "" {
			return kit.ShortenHomePath(tab.Plan.FilePath)
		}
		if tab.Plan != nil && strings.TrimSpace(tab.Plan.Title) != "" {
			return tab.Plan.Title
		}
		return m.PlanPanelTab()
	default:
		return strings.TrimSpace(tab.Title)
	}
}

// panelWidthFor 给出当前窗口和侧栏宽度下面板实际显示的宽度与拖拽上下限；严格按会话独立记忆，
// 未拖过宽度时按不随侧栏开合变化的窗口基准宽取单屏 40% / 双分屏 30%（上限 420px），仅在触碰当前可用空间上限时钳制。
func (a *view) panelWidthFor(windowWidth, sidebarWidth float32) (width, minWidth, maxWidth float32) {
	splitActive := a.IsSplitStageActive()
	if windowWidth <= 0 {
		preferred := a.sessionPanelPreferredWidth(a.CurrentID, 0, splitActive)
		return preferred, kit.PanelMinWidth, preferred
	}
	leftInset := float32(0)
	if sidebarWidth <= 0 {
		leftInset = kit.CardInset
	}
	available := max(float32(0), windowWidth-sidebarWidth-leftInset-kit.CardInset)
	if available <= 0 {
		return 0, 0, 0
	}
	preferred := a.sessionPanelPreferredWidth(a.CurrentID, windowWidth, splitActive)
	contentMin, panelMin := kit.ContentMinWidth, kit.PanelMinWidth
	if splitActive {
		splitMin := splitPaneMinWidth*2 + 2
		if available >= splitMin+splitPanelMinWidth {
			contentMin, panelMin = splitMin, splitPanelMinWidth
		}
	}
	if available >= contentMin+panelMin {
		maxWidth = available - contentMin
		minWidth = panelMin
		return min(max(preferred, minWidth), maxWidth), minWidth, maxWidth
	}
	maxWidth = min(kit.PanelMinWidth, available*0.5)
	minWidth = maxWidth
	return min(preferred, maxWidth), minWidth, maxWidth
}

func (a *view) finishPanelDrag() {
	a.Panels.PanelResizer.Finish(a.host.SyncCurrentSessionPanelPersistence)
}

// buildPanelResizer 在对话区与右侧面板交界处放一条无可见外观的拖拽热区：悬停切左右调宽光标，
// 有会话时按当前会话独立改宽、双击回 40% 动态默认；空白页兼容沿用 Prefs.PanelWidth。
func (a *view) buildPanelResizer(
	winW, sidebarW, panelW, minPanelW, maxPanelW, panelProgress, maxProgress, topInset float32,
	widthSig *ui.Signal[float32],
	activeSig *ui.Signal[bool],
) ui.Element {
	c := currentUIContext()
	liveWinW := func() float32 {
		if c != nil {
			if w := c.Size().Get().Width; w > 0 {
				return w
			}
		}
		return winW
	}
	liveSideW := func(ww float32) float32 {
		if !a.SidebarOpen || (ww > 0 && ww < kit.CompactWindowWidth) {
			return 0
		}
		mw := kit.SidebarMaxWidth
		if ww > 0 {
			mw = max(kit.SidebarMinWidth, min(kit.SidebarMaxWidth, ww-kit.ContentMinWidth-kit.CardInset))
		}
		return min(max(state.NormalizeSidebarWidth(a.Prefs.SidebarWidth), kit.SidebarMinWidth), mw)
	}
	if widthSig == nil {
		widthSig = ui.NewSignal(panelW)
	}
	resetting := false
	defW := kit.PanelDefaultWidth
	if a.CurrentID != "" {
		splitActive := a.IsSplitStageActive()
		defW = min(maxPanelW, max(minPanelW, defaultSessionPanelWidth(winW, splitActive)))
	}
	onCommit := func() {
		if a.CurrentID != "" {
			a.syncPanelPersistence()
		} else {
			a.SavePreferences()
		}
		a.Signals.Notify(kit.DomainLayout, kit.DomainPanel)
	}
	onReset := func() {
		resetting = true
		if a.CurrentID != "" {
			a.ensureSessionPanelWidthSlot(a.CurrentID).Width = 0
			a.syncPanelPersistence()
		} else {
			a.Prefs.PanelWidth = kit.PanelDefaultWidth
			a.SavePreferences()
		}
		a.Signals.Notify(kit.DomainLayout)
	}
	return kit.BuildEdgeResizer(&a.Panels.PanelResizer, kit.EdgeResizerSpec{
		Key: "panel-resizer", Label: locales.PanelResizeLabel(),
		Enabled:  a.Panels.PanelOpen && !a.Panels.PanelHeader.Maximized && panelProgress >= 0.99 && maxProgress <= 0.01 && panelW >= 1 && maxPanelW > minPanelW,
		TopInset: topInset, CurWidth: panelW, MinWidth: minPanelW, MaxWidth: maxPanelW, DefaultWidth: defW,
		Width: widthSig, Active: activeSig, InvertDelta: true,
		DynamicBounds: func() (float32, float32, float32, float32) {
			_ = a.Signals.Watch(kit.DomainLayout)
			ww := liveWinW()
			pw, minW, maxW := a.panelWidthFor(ww, liveSideW(ww))
			dw := kit.PanelDefaultWidth
			if a.CurrentID != "" {
				splitActive := a.IsSplitStageActive()
				dw = min(maxW, max(minW, defaultSessionPanelWidth(ww, splitActive)))
			}
			return pw, minW, maxW, dw
		},
		LeftX: func(w float32) float32 { return liveWinW() - kit.CardInset - w - 4 },
		OnChange: func(next float32) {
			if resetting {
				resetting = false
				return
			}
			if a.CurrentID != "" {
				a.ensureSessionPanelWidthSlot(a.CurrentID).Width = next
			} else {
				a.Prefs.PanelWidth = next
			}
		},
		OnReset: onReset, OnCommit: onCommit,
	})
}

func (a *view) panelFocusWithin() bool {
	if isElementFocusWithin(a.Panels.PanelHandle) {
		return true
	}
	if tab := a.ActivePanelTab(); tab != nil && isElementFocused(tab.Handle) {
		return true
	}
	return false
}

func (a *view) closeAllTerminals() {
	for _, tab := range a.Panels.PanelTabs {
		a.cleanupPanelTab(tab)
	}
}

// syncOpenPanelsWorkspace 在项目或工作目录变化、或工具修改工作区后刷新已打开的文件树与 Git 标签。
func (a *view) syncOpenPanelsWorkspace(force bool) {
	cwd := a.CurrentSessionCWD()
	var extra []string
	if proj := a.CurrentProject(); proj != nil {
		extra = proj.ExtraFolders()
	}
	syncTab := func(tab *state.PanelTab) {
		if tab == nil {
			return
		}
		switch tab.Kind {
		case state.PanelFiles:
			if tab.Files != nil && cwd != "" {
				files.RebindFilesPanel(a.App, a.host.Files, tab.Files, cwd, extra, force)
			}
		case state.PanelGit:
			if tab.Git != nil && cwd != "" {
				if force || tab.Git.Cwd != cwd {
					tab.Git.Cwd = cwd
					git.RefreshGitPanel(a.App, a.host.Git, tab.Git)
				}
			}
		case state.PanelPreview:
			if tab.Preview != nil {
				preview.RefreshPreviewIfChanged(a.App, a.host.Preview, tab.Preview)
			}
		}
	}
	for _, tab := range a.Panels.PanelTabs {
		syncTab(tab)
	}
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil && pw.OwnerSessionID == a.CurrentID {
			syncTab(pw.Tab)
		}
	}
}
