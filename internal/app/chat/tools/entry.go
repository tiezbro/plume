// entry.go 定义 tools 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package tools

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	chatmd "plume/internal/app/chat/markdown"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// Host 定义工具调用分组、审批卡、计划审批与权限切换所需的最小跨大域回调契约。
type Host struct {
	Markdown *chatmd.Host

	BuildThinkingBlock      func(view *state.SessionView, m *state.ChatMessage, live bool)
	EffectivePermission     func(cwd string) (mode agent.PermissionMode, tightened bool, warnings []string)
	HasAnyOverlayOpen       func() bool
	HasModalBackdropOpen    func() bool
	OpenBrowserPanel        func(sessionID string)
	OpenFilePreview         func(filePath string)
	OpenPlanPanel           func(sessionID, reqID, title, filePath, md string)
	OpenSession             func(sessionID string)
	OpenTasksPanel          func(locateJobID string)
	PanelFocusWithin        func() bool
	RefreshProjectConfigFor func(cwd string)
	ResolveAskUser          func(id string, reply statewf.AskUserReply)
	ResolvePlanApproval     func(id string, reply statewf.PlanReply)
	SessionTitleByID        func(id string) string
	MatchRequestCard        func(stateplugins.RequestCardReq) bool
	BuildRequestCard        func(stateplugins.RequestCardReq) bool
	CleanupRequestCard      func(requestID string)

	askDrafts map[string]*askCardDraft
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                       *state.Runtime
	signals                  *kit.UISignals
	prefs                    *state.Preferences
	composer                 *state.ComposerUIState
	chatSplit                *state.ChatSplitState
	chatPaneHandle           *ui.Element
	agentRuntime             *state.AgentRuntimeState
	hostBridge               *state.HostBridgeState
	host                     *Host
	dataDir                  string
	currentID                func() string
	models                   func() []state.ComposerModel
	activeModel              func() (state.ComposerModel, bool)
	openExternalURLFn        func() func(string) error
	resolvedCodeFont         func() string
	reduceMotion             func() bool
	chatMaxWidth             func() float32
	savePreferences          func()
	pushToast                func(ui.Toast)
	notifyApprovalDesktop    func(sessionID, callID, title, body string)
	activePane               func() *state.ChatPane
	isActivePane             func(*state.ChatPane) bool
	ensurePanes              func()
	clearCollapsedApprovalID func(string)
	syncHumanWaitMetrics     func(string, time.Time)
	activeSessionID          func() string
	sessionCWD               func(string) string
	findSession              func(string) (session.Summary, bool)
	projectForSession        func(string) *project.Project
	isSessionStewardActive   func(string) bool
	holdTranscript           func(*state.ChatPane, *state.SessionView, time.Time, float32)
	mainWindow               func() *state.WindowScope
	currentWindow            func() *state.WindowScope
	windowForPane            func(*state.ChatPane) *state.WindowScope
	paneScopeFor             func(*state.ChatPane) *state.PaneScope
	resolveWebViewTarget     func(*state.ChatPane) (bool, string, func(mygo.WebViewOptions) *mygo.WebView)
	plumeEditorTheme         func(theme.Palette, s.Color) *editor.Theme
	replyMarkdownTheme       func(theme.Palette) *markdown.Theme
	buildDocumentMarkdown    func(key, text, docDir string)
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	if a == nil {
		return &view{host: host}
	}
	return &view{
		rt:                       a.RT,
		signals:                  &a.Signals,
		prefs:                    &a.Prefs,
		composer:                 &a.Composer,
		chatSplit:                &a.ChatSplit,
		chatPaneHandle:           &a.ChatPaneHandle,
		agentRuntime:             &a.AgentRuntime,
		hostBridge:               &a.Host,
		host:                     host,
		dataDir:                  a.DataDir,
		currentID:                func() string { return a.CurrentID },
		models:                   func() []state.ComposerModel { return a.Models },
		activeModel:              a.ActiveModel,
		openExternalURLFn:        func() func(string) error { return a.OpenExternalURL },
		resolvedCodeFont:         a.ResolvedCodeFont,
		reduceMotion:             a.ReduceMotion,
		chatMaxWidth:             a.ChatMaxWidth,
		savePreferences:          a.SavePreferences,
		pushToast:                a.PushToast,
		notifyApprovalDesktop:    a.NotifyApprovalDesktop,
		activePane:               a.ActivePane,
		isActivePane:             a.IsActivePane,
		ensurePanes:              func() { _ = a.EnsurePanes() },
		clearCollapsedApprovalID: a.ClearCollapsedApprovalID,
		syncHumanWaitMetrics:     a.SyncHumanWaitMetrics,
		activeSessionID:          a.ActiveSessionID,
		sessionCWD:               a.SessionCWD,
		findSession:              a.FindSession,
		projectForSession:        a.ProjectForSession,
		isSessionStewardActive:   a.IsSessionStewardActive,
		holdTranscript:           a.HoldTranscriptFor,
		mainWindow:               a.MainWindow,
		currentWindow:            a.CurrentWindow,
		windowForPane:            a.WindowForPane,
		paneScopeFor:             a.PaneScopeFor,
		resolveWebViewTarget: func(cp *state.ChatPane) (bool, string, func(mygo.WebViewOptions) *mygo.WebView) {
			return state.ResolveSessionWebViewTarget(a, cp)
		},
		plumeEditorTheme: func(p theme.Palette, bg s.Color) *editor.Theme {
			return chatmd.PlumeEditorTheme(a, p, bg)
		},
		replyMarkdownTheme: func(p theme.Palette) *markdown.Theme {
			return chatmd.ReplyMarkdownTheme(a, p)
		},
		buildDocumentMarkdown: func(key, text, docDir string) {
			chatmd.BuildDocumentMarkdown(a, host.Markdown, key, text, docDir)
		},
	}
}

func BuildApprovalBanner(a *state.App, h *Host) {
	newView(a, h).buildApprovalBannerFor(a.ActivePane())
}

// BuildApprovalBannerFor 为指定 ChatPane 渲染会话隔离的审批/问答横幅与非可见会话提示条。
func BuildApprovalBannerFor(a *state.App, h *Host, cp *state.ChatPane) {
	newView(a, h).buildApprovalBannerFor(cp)
}

// BuildNonChatApprovalBanner 在主页、插件市场、拉取请求、定时任务等非对话页面底部渲染全局待审批/待回答跳转条。
func BuildNonChatApprovalBanner(a *state.App, h *Host) {
	newView(a, h).buildNonChatApprovalBanner()
}
func BuildPlanApprovalCard(a *state.App, h *Host, pa *state.PendingApproval, extraCount int) {
	BuildPlanApprovalCardFor(a, h, a.ActivePane(), pa, extraCount)
}

// BuildPlanApprovalCardFor 在指定 ChatPane 的消息流末尾渲染带焦点门控与分屏宽度自适应的计划审批卡。
func BuildPlanApprovalCardFor(a *state.App, h *Host, cp *state.ChatPane, pa *state.PendingApproval, extraCount int) {
	v, readExtra := newView(a, h), func() int { return extraCount }
	if v.tryBuildPluginRequestCard(cp, pa, "", readExtra, false) {
		return
	}
	v.buildPlanApprovalCardFor(cp, pa, readExtra, true)
}
func PendingPlanApprovalForSession(a *state.App, sessionID string) (*state.PendingApproval, int) {
	return newView(a, nil).pendingPlanApprovalForSession(sessionID)
}

// BuildFullAccessConfirmDialog 在主窗口挂载「开启完全访问」确认弹窗（委托至 BuildFullAccessConfirmDialogFor）。
func BuildFullAccessConfirmDialog(a *state.App, h *Host) {
	BuildFullAccessConfirmDialogFor(a, h, a.MainWindow())
}

// BuildFullAccessConfirmDialogFor 为指定窗口作用域挂载「开启完全访问」确认弹窗。
func BuildFullAccessConfirmDialogFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildFullAccessConfirmDialogFor(win)
}

// BuildPermissionMenu 在主窗口当前激活窗格挂载权限模式下拉菜单（委托至 BuildPermissionMenuFor）。
func BuildPermissionMenu(a *state.App, h *Host) {
	BuildPermissionMenuFor(a, h, a.MainWindow(), a.ActivePaneScope())
}

// BuildPermissionMenuFor 为指定窗口与持久窗格作用域挂载独立权限模式下拉菜单，确保分屏与副窗互不串扰。
func BuildPermissionMenuFor(a *state.App, h *Host, win *state.WindowScope, ps *state.PaneScope) {
	newView(a, h).buildPermissionMenuFor(win, ps)
}
func BuildPermissionTrigger(a *state.App, h *Host, iconOnly bool) {
	newView(a, h).buildPermissionTriggerFor(iconOnly, a.ActivePane())
}

// BuildPermissionTriggerFor 为指定 ChatPane 渲染按会话工作区生效的权限模式切换触发器。
func BuildPermissionTriggerFor(a *state.App, h *Host, iconOnly bool, cp *state.ChatPane) {
	newView(a, h).buildPermissionTriggerFor(iconOnly, cp)
}
func BuildToolGroup(a *state.App, h *Host, sv *state.SessionView, groupKey string, members []state.ToolGroupMember, tailLive bool) {
	BuildToolGroupFor(a, h, sv, a.ActivePane(), groupKey, members, tailLive)
}

// BuildToolGroupFor 为指定 ChatPane 与会话视图渲染工具调用聚合分组。
func BuildToolGroupFor(a *state.App, h *Host, sv *state.SessionView, cp *state.ChatPane, groupKey string, members []state.ToolGroupMember, tailLive bool) {
	if len(members) > 0 {
		newView(a, h).buildToolGroupReactive(
			sv, cp, groupKey,
			func() []state.ToolGroupMember { return members },
			func() bool { return tailLive },
		)
	}
}

// BuildToolGroupLive 为流式追加成员的工具组挂载 Retained 响应式分组视图，保持入场、换句与行露出动画连续。
func BuildToolGroupLive(a *state.App, h *Host, sv *state.SessionView, groupKey string, readMembers func() []state.ToolGroupMember, readTailLive func() bool) {
	newView(a, h).buildToolGroupReactive(sv, a.ActivePane(), groupKey, readMembers, readTailLive)
}

// BuildToolGroupForLive 为指定 ChatPane 挂载 Retained 响应式工具聚合分组视图。
func BuildToolGroupForLive(
	a *state.App,
	h *Host,
	sv *state.SessionView,
	cp *state.ChatPane,
	groupKey string,
	readMembers func() []state.ToolGroupMember,
	readTailLive func() bool,
) {
	newView(a, h).buildToolGroupReactive(sv, cp, groupKey, readMembers, readTailLive)
}
func CancelApproval(a *state.App, id string) { newView(a, nil).cancelApproval(id) }

// CancelApprovalWithHost 取消指定审批并通过 Host 回调清理对应插件请求卡片。
func CancelApprovalWithHost(a *state.App, h *Host, id string) {
	newView(a, h).cancelApproval(id)
}
func EnqueueApproval(a *state.App, req agent.ApprovalRequest, respCh chan agent.ApprovalDecision, expiresAt time.Time) {
	newView(a, nil).enqueueApproval(req, respCh, expiresAt)
}
func HasPendingApprovalForCall(a *state.App, callID string) bool {
	return newView(a, nil).hasPendingApprovalForCall(callID)
}
func HasPendingApprovalForCurrent(a *state.App) bool {
	return newView(a, nil).hasPendingApprovalForCurrent()
}
func HasPendingApprovalForSession(a *state.App, sessionID string) bool {
	return newView(a, nil).hasPendingApprovalForSession(sessionID)
}
func RequestPermissionModeChange(a *state.App, h *Host, mode agent.PermissionMode) {
	newView(a, h).requestPermissionModeChange(mode)
}
func ResolveApproval(a *state.App, id string, dec agent.ApprovalDecision) {
	newView(a, nil).resolveApproval(id, dec)
}

// ResolveApprovalWithHost 结算指定审批决策并通过 Host 回调清理对应插件请求卡片。
func ResolveApprovalWithHost(a *state.App, h *Host, id string, dec agent.ApprovalDecision) {
	newView(a, h).resolveApproval(id, dec)
}

// ToolLineExpandField 描述外部插件 ToolLineRule 求值返回的单个展开详情键值字段。
type ToolLineExpandField struct {
	Label string
	Value string
	Kind  string
}

type cachedToolJSONEntry struct {
	raw string
	val map[string]any
}

var toolJSONMapCache atomic.Pointer[[]cachedToolJSONEntry]

func decodeToolJSONMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	key := string(raw)
	if len(key) <= 32*1024 {
		if snap := toolJSONMapCache.Load(); snap != nil {
			for _, e := range *snap {
				if e.raw == key {
					return e.val
				}
			}
		}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	if len(key) <= 32*1024 {
		var prev []cachedToolJSONEntry
		if snap := toolJSONMapCache.Load(); snap != nil {
			prev = *snap
		}
		keep := min(len(prev), 63)
		next := make([]cachedToolJSONEntry, 1+keep)
		next[0] = cachedToolJSONEntry{raw: key, val: m}
		copy(next[1:], prev[:keep])
		toolJSONMapCache.Store(&next)
	}
	return m
}

func toolLangFromMessages(m locales.Messages) string {
	if strings.Contains(m.MenuAboutApp(), "关于") {
		return "zh-Hans"
	}
	return "en"
}

// EvalToolExpandFields 对外部插件注册的 ToolLineRule 求值并返回展开详情字段（零 IPC）。
func EvalToolExpandFields(m locales.Messages, tc *state.ToolCallEntry) []ToolLineExpandField {
	if tc == nil {
		return nil
	}
	if evalPtr := toolLineEval.Load(); evalPtr != nil && *evalPtr != nil {
		args := tc.EnsureParsedArgs()
		if _, _, _, fields, ok := (*evalPtr)(tc.Name, toolLangFromMessages(m), decodeToolJSONMap(args.Effective), decodeToolJSONMap(tc.Details)); ok && len(fields) > 0 {
			return fields
		}
	}
	return nil
}

type detailKVRow struct {
	label string
	value string
	kind  string
}

func (a *view) renderToolMetaKVCard(itemKey string, rows []detailKVRow) {
	pal := theme.Reader()
	ui.Column().Key(itemKey+"-meta").Style(
		s.Width(s.Fill), s.Padding(7, 10), s.Gap(4), s.BorderWidth(1),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		faintCol, inkCol := palFaint(pal), palInk(pal)
		for _, r := range rows {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
				ui.Text(r.label).Style(s.FontSize(12), s.TextColor(faintCol), s.Width(68), s.NoShrink(true))
				attrs := []s.Attr{s.FontSize(12), s.LineHeight(1.45), s.TextColor(inkCol), s.Grow(1), s.MinWidth(0)}
				if r.kind == "code" || r.kind == "path" {
					attrs = append(attrs, s.Font(a.resolvedCodeFont()))
				}
				ui.Text(r.value).Style(attrs...).Selectable()
			})
		}
	})
}

// isProtectedRequestCard 复用核心权威判定 agent.IsProtectedApproval，拦截提权审批、显式 MustAskHuman 与写入 Plume DataDir 的高敏审批，严禁交由外部 request_card 插件呈现。
func (a *view) isProtectedRequestCard(pa *state.PendingApproval) bool {
	if pa == nil || pa.Req.IsEscalation || pa.Req.MustAskHuman {
		return true
	}
	if pa.Kind == statewf.RequestKindOffer {
		return false
	}
	var scope workspace.Scope
	if a != nil && a.sessionCWD != nil {
		sid := pa.Req.SessionID
		if sid == "" && a.currentID != nil {
			sid = a.currentID()
		}
		scope.CWD = a.sessionCWD(sid)
		if a.projectForSession != nil {
			if proj := a.projectForSession(sid); proj != nil {
				scope.ExtraRoots = proj.ExtraFolders()
			}
		}
		scope.DataDir = a.dataDir
	}
	isEsc, isDataDir := agent.IsProtectedApproval(scope, pa.Req)
	return isEsc || isDataDir
}

func (a *view) baseRequestCardReq(cp *state.ChatPane, pa *state.PendingApproval) stateplugins.RequestCardReq {
	sid, paneID, kind := pa.Req.SessionID, "", "approval"
	if sid == "" {
		sid = a.paneSessionID(cp)
	}
	if cp != nil {
		paneID = cp.ID
	}
	switch {
	case pa.Kind == statewf.RequestKindOffer:
		kind = string(statewf.RequestKindOffer)
	case pa.Kind == statewf.RequestKindQuestion && pa.AskPayload != nil:
		kind = "ask_user"
	case pa.Kind == statewf.RequestKindPlan && pa.PlanPayload != nil:
		kind = "plan_approval"
	}
	return stateplugins.RequestCardReq{
		PaneID: paneID, SessionID: sid, RequestID: pa.Req.ID, CallID: pa.Req.CallID,
		Kind: kind, ToolName: pa.Req.ToolName, Title: pa.Req.Title, Summary: pa.Req.Summary,
	}
}

func (a *view) hasPluginRequestCardMatch(cp *state.ChatPane, pa *state.PendingApproval) bool {
	if a == nil || a.host.MatchRequestCard == nil || a.isProtectedRequestCard(pa) {
		return false
	}
	_ = a.signals.Watch(kit.DomainPlugins)
	return a.host.MatchRequestCard(a.baseRequestCardReq(cp, pa))
}

func (a *view) tryBuildPluginRequestCard(cp *state.ChatPane, pa *state.PendingApproval, srcLabel string, readExtra func() int, hostManagedMotion bool) bool {
	// 核心审批判定会顺带按应用语言组装风险说明，但结果与语言无关：Untrack 求值，避免构建体内读语言触发整窗重建。
	if a == nil || a.host.MatchRequestCard == nil || a.host.BuildRequestCard == nil || ui.Untrack(func() bool { return a.isProtectedRequestCard(pa) }) {
		return false
	}
	req := a.baseRequestCardReq(cp, pa)
	switch req.Kind {
	case string(statewf.RequestKindOffer):
		req.Payload, _ = json.Marshal(map[string]any{"title": pa.Req.Title})
	case "ask_user":
		req.Payload, _ = json.Marshal(pa.AskPayload)
	case "plan_approval":
		req.Payload, _ = json.Marshal(pa.PlanPayload)
	default:
		obj := map[string]any{
			"reason":      pa.Req.Reason,
			"detail":      pa.Req.Detail,
			"diffPath":    pa.Req.DiffPath,
			"subject":     pa.Req.Subject,
			"allowAlways": pa.Req.AllowAlways && !a.isSessionStewardActive(pa.Req.SessionID),
		}
		if len(pa.Req.ToolInput) > 0 && json.Valid(pa.Req.ToolInput) {
			obj["toolInput"] = pa.Req.ToolInput
		}
		req.Payload, _ = json.Marshal(obj)
	}
	req.ExtraCount = readExtra
	req.ExpiresAt = pa.ExpiresAt
	req.BuildFallback = func() {}
	req.HostManagedMotion = hostManagedMotion
	req.Popout, req.WindowID, req.NewWebView = a.resolveWebViewTarget(cp)
	if !a.host.MatchRequestCard(req) {
		return false
	}
	rendered, wrapAttrs := false, []s.Attr{s.Width(s.Fill)}
	if srcLabel != "" {
		wrapAttrs = append(wrapAttrs, s.Gap(4))
	}
	wrap := ui.Column().Key(paneScopedKey(cp, "plugin-reqcard-"+pa.Req.ID)).Style(wrapAttrs...)
	wrap.Children(func() {
		if srcLabel != "" {
			buildApprovalSourceBadge(paneScopedKey(cp, "approval-src-"+pa.Req.ID), srcLabel)
		}
		rendered = a.host.BuildRequestCard(req)
	})
	if rendered && !hostManagedMotion {
		pal := theme.Reader()
		wrap.Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return theme.MotionAttr(anim.FloatCardTransition(a.reduceMotion() || cur.Reduced))
		}))
	} else if !rendered && srcLabel != "" {
		wrap.Style(s.Height(0), s.Overflow(s.Clip))
	}
	return rendered
}

// formatSubagentToolLabel 格式化子任务与协作会话工具（stop_subagent / yield / spawn_session / hand_off_to_session / dismiss_task / archive_session）标签。
func formatSubagentToolLabel(m locales.Messages, tc *state.ToolCallEntry, running bool) (ToolCallLabel, bool) {
	if tc == nil {
		return ToolCallLabel{}, false
	}
	raw := tc.EffectiveInput()
	switch canonicalBuiltinToolName(tc.Name) {
	case "spawn_session":
		return ToolCallLabel{Verb: m.ToolVerbSpawnSession(), Subject: strings.TrimSpace(ExtractToolJSONString(raw, "title"))}, true
	case "hand_off_to_session":
		return ToolCallLabel{Verb: m.ToolVerbHandOffSession(), Subject: strings.TrimSpace(ExtractToolJSONString(raw, "title"))}, true
	case "dismiss_task":
		return ToolCallLabel{Verb: m.ToolVerbDismissTask()}, true
	case "archive_session":
		return ToolCallLabel{Verb: m.ToolVerbArchiveSession()}, true
	case "stop_subagent":
		verb := m.ToolVerbStopSubagent()
		if running {
			verb = m.ToolVerbStoppingSubagent()
		}
		subj := strings.TrimSpace(ExtractToolJSONString(tc.Details, "description"))
		if subj == "" {
			if ag := strings.TrimSpace(ExtractToolJSONString(tc.Details, "agent")); ag != "" {
				subj = "@" + ag
			}
		}
		return ToolCallLabel{Verb: verb, Subject: subj}, true
	case "yield":
		verb := m.ToolVerbYield()
		if running {
			verb = m.ToolVerbYielding()
		}
		return ToolCallLabel{Verb: verb}, true
	default:
		return ToolCallLabel{}, false
	}
}

type askCardDraft struct {
	ownerCtx   *ui.Context
	selected   map[int]bool
	customOn   bool
	customText string
}

func (h *Host) askDraft(c *ui.Context, reqID string, ap *statewf.AskUserPayload) *askCardDraft {
	if h.askDrafts == nil {
		h.askDrafts = map[string]*askCardDraft{}
	}
	if d, ok := h.askDrafts[reqID]; ok && d.ownerCtx == c {
		return d
	}
	sel := map[int]bool{}
	if ap.DefaultOptionIndex != nil && *ap.DefaultOptionIndex >= 0 && *ap.DefaultOptionIndex < len(ap.Options) {
		sel[*ap.DefaultOptionIndex] = true
	}
	h.askDrafts[reqID] = &askCardDraft{ownerCtx: c, selected: sel, customOn: len(ap.Options) == 0 && ap.AllowCustomInput}
	return h.askDrafts[reqID]
}
