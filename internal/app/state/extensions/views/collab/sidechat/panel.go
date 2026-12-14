// panel.go 实现侧边聊天顶层单标签原生面板正文 V09（BuildPanel）：
// 对齐 c9e681b7 单行顶层多标签体验，绝不在面板内绘制次级标签栏或冗余大页头；
// 每个实例按 v.TabID/v.SurfaceID 一对一绑定单个子会话，负责 child_session.state 同步、
// 独立子会话草稿与滚动锚点、父子校验 BuildChild 主体与窗格级快捷键。
package sidechat

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type childSessionLocal struct {
	draft  *ui.Signal[string]
	scroll *ui.ScrollState
	quotes *ui.Signal[[]string]
}

type pendingCloseDialog struct {
	Open      bool
	TabID     string
	SessionID string
	Title     string
	Detail    string
}

type panelController struct {
	view            pluginsurface.View
	deps            Deps
	viewKey         string
	r               ui.Reader[theme.Palette]
	mounted         bool
	eventSeq        uint64
	tabKey          string
	boundTabID      string
	initDoneSig     *ui.Signal[bool]
	stateSig        *ui.Signal[pluginapi.ChildSessionViewState]
	boundChildSig   *ui.Signal[string]
	pendingCloseSig *ui.Signal[pendingCloseDialog]
	errTextSig      *ui.Signal[string]
	busyActionSig   *ui.Signal[string]
	perChild        map[string]*childSessionLocal
	seenQuoteIDs    map[string]bool
	lastOverlayOpen bool
}

// BuildEmptyState 绘制对齐 c9e681b7 PanelPlaceholder 的居中侧边聊天空态，供宿主 ChildPane EmptySlot 复用。
func BuildEmptyState(key string) {
	feedback.EmptyState(feedback.EmptySpec{
		Key:       key,
		Icon:      icons.MessagesSquare,
		IconSize:  30,
		Title:     textPanelTitle,
		Subtitle:  textEmptySubtitle,
		SubSize:   theme.FontLabel,
		Gap:       theme.Space8,
		PadBottom: 24,
	})
}

func extractInitialTabKey(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var env struct {
		TabKey string `json:"tabKey,omitempty"`
		Key    string `json:"key,omitempty"`
	}
	if !decodeJSON(raw, &env) {
		return ""
	}
	return firstNonEmpty(env.TabKey, env.Key)
}

// BuildPanel 渲染单个顶层侧边聊天面板标签的正文视图（V09）。
// 实例按 v.TabID/v.SurfaceID 一对一绑定单个侧聊子会话，仅绘制居中空态或经 deps.BuildChild 托管的
// 子对话流（含 aboveComposer 插槽承载的轻量化 TaskStrip）、错误横幅与关闭确认弹窗，
// 不绘制内嵌次级标签栏、大页头或底栏模型选择器。
func BuildPanel(v pluginsurface.View, deps Deps) {
	initState, initMeta, initDraft, initPendingQuotes, ok := decodePanelPayload(v.InitialContext)
	if ok && !matchesPanelInstance(v, initMeta) {
		initState = pluginapi.ChildSessionViewState{}
		initDraft = panelInjectedDraft{}
		initPendingQuotes = nil
	}
	initChildID, initBindingTabID := resolvePanelSingleBinding(v, initState, "")
	initPending := extractCloseConfirmBanner(initState, initBindingTabID, initChildID)

	ctrl := &panelController{
		view:        v,
		deps:        deps,
		viewKey:     scopedViewKey("sidechat-panel", v),
		r:           theme.Reader(),
		mounted:     true,
		tabKey:      extractInitialTabKey(v.InitialContext),
		boundTabID:  initBindingTabID,
		initDoneSig: ui.NewSignal(initChildID != "" || v.Call == nil),
		stateSig: ui.NewSignalFunc(initState, func(a, b pluginapi.ChildSessionViewState) bool {
			return reflect.DeepEqual(a, b)
		}),
		boundChildSig:   ui.NewSignal(initChildID),
		pendingCloseSig: ui.NewSignal(initPending),
		errTextSig:      ui.NewSignal(""),
		busyActionSig:   ui.NewSignal(""),
		perChild:        make(map[string]*childSessionLocal),
		seenQuoteIDs:    make(map[string]bool),
	}
	if initChildID != "" {
		ctrl.childLocal(initChildID)
	}
	hasInitQuote := initDraft.Quote != "" || len(initPendingQuotes) > 0
	if initDraft.Draft != "" || initDraft.Text != "" || (initDraft.Quote != "" && deps.AddChildQuote == nil) {
		targetSID := firstNonEmpty(initDraft.SessionID, initDraft.SideID, initChildID)
		ctrl.applyInjectedDraft(targetSID, initDraft)
	}
	if len(initPendingQuotes) > 0 && deps.AddChildQuote == nil {
		ctrl.applyPendingQuotes(initChildID, initPendingQuotes)
	}

	unsub := func() {}
	if v.Subscribe != nil {
		unsub = v.Subscribe(ctrl.handleEvent)
	}
	ui.OnCleanup(func() {
		ctrl.mounted = false
		ctrl.syncOverlayState(false)
		unsub()
	})

	// 因为构建期内直接写信号（含宿主 AddChildQuote）会触发 OwnedWrites，所以挂载后经 uiCtx.Post 异步投递并拉取权威状态。
	if uiCtx := ui.Current(); uiCtx != nil {
		uiCtx.Post(func() {
			if !ctrl.mounted {
				return
			}
			if hasInitQuote && deps.AddChildQuote != nil {
				if initDraft.Quote != "" {
					targetSID := firstNonEmpty(initDraft.SessionID, initDraft.SideID, initChildID)
					ctrl.applyStructuredQuote(targetSID, initDraft.QuoteID, initDraft.Quote, firstNonEmpty(initDraft.FromLabel, initDraft.From))
				}
				ctrl.applyPendingQuotes(initChildID, initPendingQuotes)
			}
			ctrl.fetchInitialState()
		})
	}

	ctrl.buildRoot()
}

func (c *panelController) fetchInitialState() {
	if c.view.Call == nil {
		return
	}
	reqSeq := c.eventSeq
	payload := map[string]any{
		"surfaceId":       strings.TrimSpace(c.view.SurfaceID),
		"sessionId":       strings.TrimSpace(c.view.SessionID),
		"parentSessionId": c.resolveParentSessionID(),
	}
	if c.view.TabID > 0 {
		payload["tabId"] = c.view.TabID
	}
	if c.tabKey != "" {
		payload["tabKey"] = c.tabKey
	}
	c.view.Call(rpcChildSessionState, marshalJSON(payload), func(res json.RawMessage, err error) {
		// 因为请求发出期间可能已收到更新的推送事件，所以通过 eventSeq 防止旧 RPC 覆盖新状态。
		if !c.mounted || c.eventSeq != reqSeq {
			return
		}
		c.initDoneSig.Set(true)
		if err != nil {
			if isPanelStateEmpty(c.stateSig.Peek(), c.boundChildID()) && !isUnsupportedMethodError(err) {
				c.errTextSig.Set(err.Error())
			}
			return
		}
		st, meta, injected, pendingQuotes, ok := decodePanelPayload(res)
		if !ok || !matchesPanelInstance(c.view, meta) {
			return
		}
		c.applyStateSnapshot(st, injected, pendingQuotes)
	})
}

func (c *panelController) handleEvent(topic string, payload json.RawMessage) {
	if !c.mounted {
		return
	}
	normTopic := strings.TrimSpace(topic)
	switch normTopic {
	case topicChildSessionState, topicChildSessionUpdated:
		st, meta, injected, pendingQuotes, ok := decodePanelPayload(payload)
		if !ok || !matchesPanelInstance(c.view, meta) {
			return
		}
		c.eventSeq++
		c.applyStateSnapshot(st, injected, pendingQuotes)
	case topicSideChatQuote, topicSideChatQueue:
		var inj panelInjectedDraft
		if !decodeJSON(payload, &inj) {
			return
		}
		if sid := strings.TrimSpace(inj.SurfaceID); sid != "" && strings.TrimSpace(c.view.SurfaceID) != "" && sid != strings.TrimSpace(c.view.SurfaceID) {
			return
		}
		boundID := c.boundChildID()
		targetSID := firstNonEmpty(inj.SessionID, inj.SideID, boundID)
		if boundID != "" && targetSID != "" && targetSID != boundID {
			return
		}
		c.applyInjectedDraft(targetSID, inj)
	}
}

func (c *panelController) applyStateSnapshot(
	st pluginapi.ChildSessionViewState,
	injected panelInjectedDraft,
	pendingQuotes []panelPendingQuote,
) {
	c.initDoneSig.Set(true)
	c.errTextSig.Set("")
	childID, bindingTabID := resolvePanelSingleBinding(c.view, st, c.boundTabID)
	c.boundTabID = bindingTabID
	if childID != "" {
		c.childLocal(childID)
	}

	c.stateSig.Set(st)
	c.boundChildSig.Set(childID)
	c.setPendingClose(extractCloseConfirmBanner(st, bindingTabID, childID))
	if injected.Quote != "" || injected.Draft != "" || injected.Text != "" {
		targetSID := firstNonEmpty(injected.SessionID, injected.SideID, childID)
		if childID == "" || targetSID == childID {
			c.applyInjectedDraft(targetSID, injected)
		}
	}
	if len(pendingQuotes) > 0 {
		c.applyPendingQuotes(childID, pendingQuotes)
	}
}

func (c *panelController) setPendingClose(dlg pendingCloseDialog) {
	c.pendingCloseSig.Set(dlg)
	c.syncOverlayState(dlg.Open)
}

func (c *panelController) syncOverlayState(open bool) {
	if open == c.lastOverlayOpen {
		return
	}
	c.lastOverlayOpen = open
	notifyHostOverlayState(c.view, open)
}

func (c *panelController) boundChildID() string {
	return strings.TrimSpace(c.boundChildSig.Peek())
}

func (c *panelController) childLocal(childSessionID string) *childSessionLocal {
	sid := strings.TrimSpace(childSessionID)
	if sid == "" {
		return nil
	}
	if st, ok := c.perChild[sid]; ok && st != nil {
		return st
	}
	st := &childSessionLocal{
		draft:  ui.NewSignal(""),
		scroll: ui.NewScrollState(),
		quotes: ui.NewSignalFunc([]string(nil), slices.Equal),
	}
	c.perChild[sid] = st
	return st
}

func (c *panelController) applyPendingQuotes(boundChildID string, quotes []panelPendingQuote) {
	for _, pq := range quotes {
		targetSID := firstNonEmpty(pq.SessionID, boundChildID)
		if boundChildID != "" && targetSID != "" && targetSID != boundChildID {
			continue
		}
		c.applyStructuredQuote(targetSID, pq.QuoteID, pq.Quote, pq.FromLabel)
	}
}

func (c *panelController) applyStructuredQuote(childSessionID, quoteID, quote, fromLabel string) {
	q := strings.TrimSpace(quote)
	sid := strings.TrimSpace(childSessionID)
	if q == "" || sid == "" {
		return
	}
	qid := strings.TrimSpace(quoteID)
	if qid != "" {
		if c.seenQuoteIDs[qid] {
			return
		}
		c.seenQuoteIDs[qid] = true
	}
	from := normalizeQuoteFromLabel(fromLabel)
	if c.deps.AddChildQuote != nil && c.deps.AddChildQuote(sid, q, from) {
		return
	}
	cs := c.childLocal(sid)
	if cs == nil {
		return
	}
	cur := slices.Clone(cs.quotes.Peek())
	if !slices.Contains(cur, q) {
		cur = append(cur, q)
		cs.quotes.Set(cur)
	}
}

func (c *panelController) applyInjectedDraft(childSessionID string, inj panelInjectedDraft) {
	if q := strings.TrimSpace(inj.Quote); q != "" {
		c.applyStructuredQuote(childSessionID, inj.QuoteID, q, firstNonEmpty(inj.FromLabel, inj.From))
	}
	cs := c.childLocal(childSessionID)
	if cs == nil {
		return
	}
	draftText := firstNonEmpty(inj.Draft, inj.Text)
	if draftText != "" {
		prev := strings.TrimSpace(cs.draft.Peek())
		if prev == "" {
			cs.draft.Set(draftText)
		} else if !strings.Contains(prev, draftText) {
			cs.draft.Set(prev + "\n" + draftText)
		}
	}
}

func (c *panelController) resolveParentSessionID() string {
	st := c.stateSig.Peek()
	return firstNonEmpty(st.ParentSessionID, c.view.OwnerSessionID, c.view.SessionID)
}

func (c *panelController) buildRoot() {
	// 顶层多标签栏完全由宿主 panel/frame 渲染；本视图直接承载正文（含 AboveComposerSlot 任务条）与关闭确认。
	// 始终保持 Width(Fill)/Grow(1)/MinHeight(0) 自然贴合宿主面板容器，严禁用固定像素宽高覆写，避免面板展开/收起动画帧滞后。
	ui.Column().Key(c.viewKey).Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip),
		s.Background(theme.ColorOf(c.r, palShell)),
	).Children(func() {
		c.buildScopedShortcuts()
		c.buildErrorBanner()
		c.buildTopNoticeBanners()
		c.buildMainBody()
		c.buildCloseConfirmOverlay()
	})
}

// buildScopedShortcuts 仅在当前窗格/窗口的面板处于可见态（v.Shown）时挂载快捷键，
// 隐藏态与非活跃窗格不窃取按键，会话切换时动态读取实时 parentSessionID 且不重建视图。
func (c *panelController) buildScopedShortcuts() {
	ui.Show(func() bool { return readShown(c.view) }, func() {
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyN, func() {
			if c.resolveParentSessionID() != "" {
				c.addTab()
			}
		})
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyW, func() {
			c.requestCloseBoundTab()
		})
	})
}

// buildMainBody 将单子会话存在性与任务状态严格分离：
// 仅按 boundChildSig 切换子对话渲染体，任务条更新绝不卸载或重建 deps.BuildChild。
func (c *panelController) buildMainBody() {
	ui.Column().Key(c.viewKey+"-body-host").Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
	).Children(func() {
		ui.DynamicOn(c.boundChildSig.Get, func(childSessionID string) {
			if childSessionID == "" {
				c.buildEmptyBody()
				c.buildTaskStrip()
				return
			}
			cs := c.childLocal(childSessionID)
			if c.deps.BuildChild != nil {
				ui.Column().Key(c.viewKey+"-child-"+sanitizeKey(childSessionID)).Style(
					s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
				).Children(func() {
					c.buildLocalQuoteBar(childSessionID, cs)
					c.deps.BuildChild(childSessionID, c.buildTaskStrip)
				})
				return
			}
			c.buildFallbackChildPane(childSessionID, cs)
		})
	})
}

// buildEmptyBody 对齐 c9e681b7 PanelPlaceholder 绘制居中空态；
// 仅在初始状态同步完成仍未绑定子会话且存在父会话时提供显式恢复入口，防止异常路径落入死空白。
func (c *panelController) buildEmptyBody() {
	titleFn := func() string {
		if t := strings.TrimSpace(c.stateSig.Get().EmptyTitle); t != "" {
			return t
		}
		return textPanelTitle()
	}
	subFn := func() string {
		if d := strings.TrimSpace(c.stateSig.Get().EmptyDescription); d != "" {
			return d
		}
		return textEmptySubtitle()
	}
	ui.Column().Key(c.viewKey+"-empty-wrap").Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(theme.Space12),
	).Children(func() {
		feedback.EmptyState(feedback.EmptySpec{
			Key:       c.viewKey + "-empty",
			Icon:      icons.MessagesSquare,
			IconSize:  30,
			Title:     titleFn,
			Subtitle:  subFn,
			SubSize:   theme.FontLabel,
			Gap:       theme.Space8,
			PadBottom: 8,
		})
		ui.Show(func() bool {
			return c.initDoneSig.Get() && c.view.Call != nil && firstNonEmpty(c.stateSig.Get().ParentSessionID, c.view.OwnerSessionID, c.view.SessionID) != ""
		}, func() {
			action.Button(action.ButtonSpec{
				Key:      c.viewKey + "-empty-start",
				Icon:     icons.Plus,
				Label:    textStartSideChat,
				Tone:     action.ToneSecondary,
				Size:     action.SizeSM,
				Disabled: func() bool { return c.busyActionSig.Get() != "" },
				OnClick:  c.addTab,
			})
		})
	})
}

// resolvePanelSingleBinding 按当前顶层面板的 v.TabID / v.SurfaceID 一对一解析唯一绑定的侧聊子会话。
func resolvePanelSingleBinding(
	v pluginsurface.View,
	st pluginapi.ChildSessionViewState,
	prevBindingTabID string,
) (childSessionID, bindingTabID string) {
	tabIDStr := ""
	if v.TabID > 0 {
		tabIDStr = fmt.Sprintf("%d", v.TabID)
	}
	surfID := strings.TrimSpace(v.SurfaceID)

	if len(st.Tabs) > 0 {
		// 1. 优先精确匹配与当前顶层面板 TabID 或 SurfaceID 对应的标签条目。
		for _, item := range st.Tabs {
			id := strings.TrimSpace(item.ID)
			if id == "" {
				continue
			}
			if (tabIDStr != "" && id == tabIDStr) || (surfID != "" && id == surfID) {
				return strings.TrimSpace(item.SessionID), id
			}
		}
	}

	// 2. 单实例定向快照直接读取 st.SessionID（Stage 3.2 多实例 1:1 绑定主路径）。
	if sid := strings.TrimSpace(st.SessionID); sid != "" {
		tid := strings.TrimSpace(st.ActiveTabID)
		for _, item := range st.Tabs {
			if strings.TrimSpace(item.SessionID) == sid && strings.TrimSpace(item.ID) != "" {
				tid = strings.TrimSpace(item.ID)
				break
			}
		}
		return sid, firstNonEmpty(tid, prevBindingTabID, tabIDStr)
	}

	// 3. 快照未填 SessionID 时按 ActiveTabID 或既有绑定回查，绝不返回空串伪装已绑定。
	for _, wantID := range [2]string{strings.TrimSpace(st.ActiveTabID), strings.TrimSpace(prevBindingTabID)} {
		if wantID == "" {
			continue
		}
		for _, item := range st.Tabs {
			if strings.TrimSpace(item.ID) == wantID {
				return strings.TrimSpace(item.SessionID), wantID
			}
		}
	}
	return "", firstNonEmpty(prevBindingTabID, tabIDStr)
}
