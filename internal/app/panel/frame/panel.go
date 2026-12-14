// panel.go 定义右侧面板标签目录、标签展示元信息查询、面板宽度计算、边缘拖拽调宽器与焦点判定。
package frame

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/files"
	"plume/internal/app/panel/git"
	"plume/internal/app/panel/plan"
	"plume/internal/app/panel/preview"
	"plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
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

// TabLabelFor 使用给定语言包返回指定面板标签引用的顶栏显示标题。
func (c *Controller) TabLabelFor(ref statewf.PanelTabRef, m locales.Messages) string {
	switch state.PanelTabKind(ref.Kind) {
	case state.PanelStart:
		return m.PanelStartTab()
	case state.PanelFiles:
		return m.MenuProjectFiles()
	case state.PanelPreview, state.PanelReview:
		var ph *preview.Host
		if c != nil && c.host != nil {
			ph = c.host.Preview
		}
		return preview.TabLabel(ph, ref, m)
	case state.PanelGit:
		return "Git"
	case state.PanelPlan:
		var plh *plan.Host
		if c != nil && c.host != nil {
			plh = c.host.Plan
		}
		return plan.TabLabel(plh, ref.ID, m)
	case state.PanelTasks:
		return m.PanelTasksTitle()
	case state.PanelTrace:
		return m.PanelTraceTitle()
	case state.PanelTerminal, "":
		var th *terminal.Host
		if c != nil && c.host != nil {
			th = c.host.Terminal
		}
		return terminal.TabDisplayLabel(th, ref.ID, m)
	default:
		return c.pluginTabLabelFor(ref, m)
	}
}

// TabIconFor 返回指定面板标签引用的 Lucide 矢量图标。
func (c *Controller) TabIconFor(ref statewf.PanelTabRef) *ui.SVG {
	switch state.PanelTabKind(ref.Kind) {
	case state.PanelStart:
		return icons.Compass
	case state.PanelFiles:
		return icons.Folder
	case state.PanelPreview, state.PanelReview:
		var ph *preview.Host
		if c != nil && c.host != nil {
			ph = c.host.Preview
		}
		return preview.TabIcon(ph, ref)
	case state.PanelGit:
		return icons.GitBranch
	case state.PanelPlan:
		return icons.FileText
	case state.PanelTasks:
		return icons.ListTodo
	case state.PanelTrace:
		return icons.History
	case state.PanelTerminal, "":
		return icons.SquareTerminal
	default:
		return c.pluginTabIcon(ref)
	}
}

// TabTooltipFor 使用给定语言包返回指定面板标签引用的悬停提示文本。
func (c *Controller) TabTooltipFor(ref statewf.PanelTabRef, m locales.Messages) string {
	switch state.PanelTabKind(ref.Kind) {
	case state.PanelStart:
		return ""
	case state.PanelFiles:
		var fh *files.Host
		if c != nil && c.host != nil {
			fh = c.host.Files
		}
		return files.TabTooltip(fh, ref.ID, m)
	case state.PanelPreview, state.PanelReview:
		var ph *preview.Host
		if c != nil && c.host != nil {
			ph = c.host.Preview
		}
		return preview.TabTooltip(ph, ref, m)
	case state.PanelGit:
		var gh *git.Host
		if c != nil && c.host != nil {
			gh = c.host.Git
		}
		return git.TabTooltip(gh, ref.ID)
	case state.PanelPlan:
		var plh *plan.Host
		if c != nil && c.host != nil {
			plh = c.host.Plan
		}
		return plan.TabTooltip(plh, ref.ID, m)
	case state.PanelTerminal, "":
		var th *terminal.Host
		if c != nil && c.host != nil {
			th = c.host.Terminal
		}
		return terminal.TabTooltip(th, ref.ID)
	default:
		return c.pluginTabTooltipFor(ref, m)
	}
}

// panelWidthFor 给出当前窗口和侧栏宽度下面板实际显示的宽度与拖拽上下限；严格按会话独立记忆，
// 未拖过宽度时按不随侧栏开合变化的窗口基准宽取单屏 40% / 双分屏 30%（上限 420px），仅在触碰当前可用空间上限时钳制。
func (c *Controller) panelWidthFor(windowWidth, sidebarWidth float32) (width, minWidth, maxWidth float32) {
	splitActive := c.isSplitStageActive()
	sid := c.activeScope.SessionID
	if windowWidth <= 0 {
		preferred := c.sessionPanelPreferredWidth(sid, 0, splitActive)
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
	preferred := c.sessionPanelPreferredWidth(sid, windowWidth, splitActive)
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

func (c *Controller) finishPanelDrag() {
	c.resizer.Finish(func() {
		c.PersistScope(c.activeScope.SessionID)
	})
}

// buildPanelResizer 在对话区与右侧面板交界处放一条无可见外观的拖拽热区：
// 拖拽过程仅更新内存宽度（零磁盘 I/O 与零 Snapshot），松手或双击重置才由 Controller 单点 PersistScope 落盘一次。
func (c *Controller) buildPanelResizer(
	winW, sidebarW, panelW, minPanelW, maxPanelW, panelProgress, maxProgress, topInset float32,
	widthSig *ui.Signal[float32],
	activeSig *ui.Signal[bool],
) ui.Element {
	liveWinW := func() float32 { return winW }
	if uiCtx := currentUIContext(); uiCtx != nil {
		winSizeSig := uiCtx.Size()
		liveWinW = func() float32 {
			if w := winSizeSig.Get().Width; w > 0 {
				return w
			}
			return winW
		}
	}
	liveSideW := func(ww float32) float32 {
		if !c.sidebarOpen() || (ww > 0 && ww < kit.CompactWindowWidth) {
			return 0
		}
		mw := kit.SidebarMaxWidth
		if ww > 0 {
			mw = max(kit.SidebarMinWidth, min(kit.SidebarMaxWidth, ww-kit.ContentMinWidth-kit.CardInset))
		}
		return min(max(state.NormalizeSidebarWidth(c.prefs.SidebarWidth), kit.SidebarMinWidth), mw)
	}
	if widthSig == nil {
		widthSig = ui.NewSignal(panelW)
	}
	resetting := false
	defW := kit.PanelDefaultWidth
	if c.activeScope.SessionID != "" {
		splitActive := c.isSplitStageActive()
		defW = min(maxPanelW, max(minPanelW, defaultSessionPanelWidth(winW, splitActive)))
	}
	onCommit := func() {
		c.PersistScope(c.activeScope.SessionID)
		c.signals.Notify(kit.DomainLayout, kit.DomainPanel)
	}
	onReset := func() {
		resetting = true
		sid := c.activeScope.SessionID
		c.ensureLayout(sid).Width = 0
		if sid == "" {
			c.prefs.PanelWidth = kit.PanelDefaultWidth
		}
		c.PersistScope(sid)
		c.signals.Notify(kit.DomainLayout)
	}
	return kit.BuildEdgeResizer(&c.resizer, kit.EdgeResizerSpec{
		Key:          "panel-resizer",
		Label:        locales.PanelResizeLabel(),
		Enabled:      c.IsPanelOpen() && !c.header.Maximized && panelProgress >= 0.99 && maxProgress <= 0.01 && panelW >= 1 && maxPanelW > minPanelW,
		TopInset:     topInset,
		CurWidth:     panelW,
		MinWidth:     minPanelW,
		MaxWidth:     maxPanelW,
		DefaultWidth: defW,
		Width:        widthSig,
		Active:       activeSig,
		InvertDelta:  true,
		DynamicBounds: func() (float32, float32, float32, float32) {
			_ = c.signals.Watch(kit.DomainLayout)
			ww := liveWinW()
			pw, minW, maxW := c.panelWidthFor(ww, liveSideW(ww))
			dw := kit.PanelDefaultWidth
			if c.activeScope.SessionID != "" {
				splitActive := c.isSplitStageActive()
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
			sid := c.activeScope.SessionID
			c.ensureLayout(sid).Width = next
			if sid == "" {
				c.prefs.PanelWidth = next
			}
		},
		OnReset:  onReset,
		OnCommit: onCommit,
	})
}

// PanelFocusWithin 报告当前键盘焦点是否位于右侧面板容器或当前激活终端视图内。
func (c *Controller) PanelFocusWithin() bool {
	if c == nil {
		return false
	}
	if isElementFocusWithin(c.panelHandle) {
		return true
	}
	if act, ok := c.ActiveTab(); ok && act.Kind == string(state.PanelTerminal) && c.host != nil {
		if h := terminal.TabHandle(c.host.Terminal, act.ID); h != nil && isElementFocused(*h) {
			return true
		}
	}
	return false
}

func (c *Controller) findReusableTab(
	layout *scopeLayout,
	kindStr, explicitKey string,
	multiple bool,
) (statewf.PanelTabRef, bool) {
	if layout == nil {
		return statewf.PanelTabRef{}, false
	}
	if explicitKey != "" {
		for _, ref := range layout.Tabs {
			if ref.Key == explicitKey {
				return ref, true
			}
		}
	}
	if !multiple {
		return findRefByKind(layout.Tabs, kindStr)
	}
	return statewf.PanelTabRef{}, false
}

func (c *Controller) allocateUniqueTabKey(
	layout *scopeLayout,
	kindStr, explicitKey string,
	blob json.RawMessage,
) string {
	used := map[string]struct{}{}
	if layout != nil {
		for _, ref := range layout.Tabs {
			if ref.Key != "" {
				used[ref.Key] = struct{}{}
			}
		}
		for _, def := range layout.DeferredTabs {
			if def.Key != "" {
				used[def.Key] = struct{}{}
			}
		}
	}
	for _, dt := range c.detached {
		if dt != nil && dt.Ref.Key != "" {
			used[dt.Ref.Key] = struct{}{}
		}
	}
	return allocateKeyWithUsed(kindStr, explicitKey, blob, used)
}

func allocateKeyWithUsed(kindStr, explicitKey string, blob json.RawMessage, used map[string]struct{}) string {
	if explicitKey != "" {
		if _, exists := used[explicitKey]; !exists {
			return explicitKey
		}
	}
	switch kindStr {
	case string(state.PanelTerminal):
		for n := 1; ; n++ {
			cand := fmt.Sprintf("terminal:%d", n)
			if _, exists := used[cand]; !exists {
				return cand
			}
		}
	case string(state.PanelPreview):
		if fp := extractPreviewBlobPath(blob); fp != "" {
			base := "preview:" + fp
			if _, exists := used[base]; !exists {
				return base
			}
			for n := 2; ; n++ {
				cand := fmt.Sprintf("%s#%d", base, n)
				if _, exists := used[cand]; !exists {
					return cand
				}
			}
		}
		for n := 1; ; n++ {
			cand := fmt.Sprintf("preview:%d", n)
			if _, exists := used[cand]; !exists {
				return cand
			}
		}
	default:
		base := kindStr
		if base == "" {
			base = "tab"
		}
		if _, exists := used[base]; !exists {
			return base
		}
		for n := 2; ; n++ {
			cand := fmt.Sprintf("%s:%d", base, n)
			if _, exists := used[cand]; !exists {
				return cand
			}
		}
	}
}

func extractPreviewBlobPath(blob json.RawMessage) string {
	if len(blob) == 0 {
		return ""
	}
	var payload struct {
		FilePath string `json:"filePath"`
	}
	if err := stateprefs.DecodePanelRestoreBlob(blob, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.FilePath)
}

func findRefByKind(tabs []statewf.PanelTabRef, kindStr string) (statewf.PanelTabRef, bool) {
	for _, ref := range tabs {
		if ref.Kind == kindStr {
			return ref, true
		}
	}
	return statewf.PanelTabRef{}, false
}

func matchesActiveKey(ref statewf.PanelTabRef, explicitKey, kindStr, wantActiveKey string) bool {
	if wantActiveKey == "" {
		return false
	}
	return ref.Key == wantActiveKey || (explicitKey != "" && explicitKey == wantActiveKey) || kindStr == wantActiveKey
}

func isDeprecatedLegacyPanelKind(kind string) bool {
	return strings.TrimSpace(kind) == "skin-studio"
}

func isMultiInstanceBuiltinKind(kind state.PanelTabKind) bool {
	return kind == state.PanelTerminal || kind == state.PanelPreview
}

// RebindTabKey 将指定停靠或弹出标签的稳定 Key 原地更新为 newKey（若不与同作用域已有标签冲突），
// 供空侧聊标签首次绑定 sideSessionId 后复用既有 ref.ID 而不再克隆重复标签。
func (c *Controller) RebindTabKey(tabID int, newKey string) bool {
	trimmed := strings.TrimSpace(newKey)
	if c == nil || tabID <= 0 || trimmed == "" {
		return false
	}
	if sid, layout, idx := c.findDockedTab(tabID); layout != nil && idx >= 0 {
		for i, ref := range layout.Tabs {
			if i != idx && ref.Key == trimmed {
				return false
			}
		}
		if layout.Tabs[idx].Key == trimmed {
			return true
		}
		layout.Tabs[idx].Key = trimmed
		c.PersistScope(sid)
		return true
	}
	if dt := c.detached[tabID]; dt != nil {
		for id, other := range c.detached {
			if id != tabID && other != nil && other.Ref.Key == trimmed {
				return false
			}
		}
		dt.Ref.Key = trimmed
		return true
	}
	return false
}

func (c *Controller) findReusableDetachedTab(sid, kindStr, explicitKey string, multiple bool) *detachedTab {
	if c == nil || len(c.detached) == 0 || !c.isContractPluginKind(state.PanelTabKind(kindStr)) {
		return nil
	}
	globalSingleton := kindStr == "browser" || kindStr == "ext:plume.browser:browser-panel"
	if explicitKey != "" {
		for _, id := range c.sortedDetachedIDs() {
			dt := c.detached[id]
			if dt != nil && dt.Ref.Key == explicitKey && (globalSingleton || dt.OriginOwner.SessionID == sid) {
				return dt
			}
		}
	}
	if !multiple {
		for _, id := range c.sortedDetachedIDs() {
			dt := c.detached[id]
			if dt != nil && dt.Ref.Kind == kindStr && (globalSingleton || dt.OriginOwner.SessionID == sid) {
				return dt
			}
		}
	}
	return nil
}

func inferPanelOwner(kind string) string {
	if strings.HasPrefix(kind, externalPluginPanelPrefix) {
		rest := strings.TrimPrefix(kind, externalPluginPanelPrefix)
		pluginID, _, _ := strings.Cut(rest, ":")
		return strings.TrimSpace(pluginID)
	}
	if isBuiltinPanelKind(state.PanelTabKind(kind)) || kind == string(panelSkinStudioKind) {
		return stateprefs.BuiltinPanelOwner
	}
	return ""
}
