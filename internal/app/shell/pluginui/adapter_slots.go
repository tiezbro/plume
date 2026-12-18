// adapter_slots.go 实现 ExternalUIAdapter 面向各业务域窄 Host 槽位契约的预编译索引查询与渲染：
// 覆盖面板元数据、关闭守卫、外链打开、删除风险说明、开始页目标导航、工具卡片、划选/排队与 Cmd+K 动作，
// 并将静态槽位点击统一路由至 ui.rpc "slot.invoke"。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
)

const (
	panelCloseGuardTimeout = 300 * time.Millisecond
	linkOpenerRPCTimeout   = 500 * time.Millisecond
	deleteNoteRPCTimeout   = 300 * time.Millisecond
)

// PanelTabMeta 返回外部插件通过 setTitle/setUnread 设置的面板动态标题与未读红点。
func (a *ExternalUIAdapter) PanelTabMeta(tabID int, kind string, _ locales.Messages) (stateplugins.PanelTabMeta, bool) {
	if a == nil || a.cfg.Manager == nil || !strings.HasPrefix(kind, externalSlotPrefix) {
		return stateplugins.PanelTabMeta{}, false
	}
	meta, ok := a.cfg.Manager.PanelMeta(tabID, kind)
	if !ok || (!meta.HasTitle && !meta.HasUnread) {
		return stateplugins.PanelTabMeta{}, false
	}
	return stateplugins.PanelTabMeta{Title: meta.Title, Unread: meta.Unread}, true
}

// InterceptClosePanelTab 向运行中的外部插件面板（同时覆盖 HTML、宿主原生实例及已切后台的活跃内置面板）
// 触发 ui.rpc "panel.beforeClose"，按其返回决定拦截或放行关闭。
func (a *ExternalUIAdapter) InterceptClosePanelTab(tabID int, kind string, confirmClose func()) bool {
	if a == nil || a.cfg.Manager == nil || !a.cfg.Manager.HasRuntime() || !strings.HasPrefix(kind, externalSlotPrefix) {
		return false
	}
	e, ok := a.findSlot(pluginapi.UISlotPanel, kind)
	if !ok {
		return false
	}
	sid := panelSurfaceID(kind, tabID, e.Slot.MultiInstance)
	instPluginID, _, _, _, active := a.cfg.Manager.ActiveSurfaceIdentity(sid)
	useActiveSurface := active && instPluginID == e.PluginID
	useStaticBuiltin := !active && strings.TrimSpace(e.Origin) == "builtin" && a.cfg.Manager.activePluginGeneration(e.PluginID) != ""
	if !useActiveSurface && !useStaticBuiltin {
		return false
	}
	// 运行态将 panel.beforeClose 卸载到后台协程，避免插件内部回查宿主能力（如 sessions.read/get -> LiveStatuses）与 UI 线程互等死锁。
	if a.cfg.RunAsyncUI != nil {
		key := closeCheckKey{tabID: tabID, kind: kind}
		tok, acquired := a.beginCloseCheck(key)
		if !acquired {
			return true
		}
		if a.cfg.RunAsyncUI(func() func() {
			prompt, prevent := a.runPanelBeforeCloseCheck(e, tabID, kind, sid, useActiveSurface)
			return func() {
				if !a.finishCloseCheck(key, tok) {
					return
				}
				if prevent && prompt != nil {
					prompt.confirmClose = confirmClose
					a.activatePanelClosePrompt(prompt)
					return
				}
				if confirmClose != nil {
					confirmClose()
				}
			}
		}) {
			return true
		}
		a.finishCloseCheck(key, tok)
	}
	prompt, prevent := a.runPanelBeforeCloseCheck(e, tabID, kind, sid, useActiveSurface)
	if !prevent || prompt == nil {
		return false
	}
	prompt.confirmClose = confirmClose
	a.activatePanelClosePrompt(prompt)
	return true
}

// BuildPanelTabOverlay 挂载外部插件面板关闭守卫的响应式原生确认对话框，遵循主题四红线与暗幕防误关契约。
func (a *ExternalUIAdapter) BuildPanelTabOverlay(m locales.Messages) {
	if a == nil {
		return
	}
	ver := ui.NewSignal(a.promptNotif.Version())
	ui.OnCleanup(a.promptNotif.Watch(ui.Current(), func() { ver.Set(a.promptNotif.Version()) }))
	ui.DynamicOn(func() *panelClosePrompt {
		_ = ver.Get()
		return a.closePrompt.Load()
	}, func(prompt *panelClosePrompt) {
		if prompt != nil {
			a.renderPanelCloseOverlayModal(m, prompt)
		}
	})
}

// HasLinkOpener 报告当前是否存在已启用且声明了 link_opener 槽位的插件（无锁读预编译目录快照）。
func (a *ExternalUIAdapter) HasLinkOpener() bool {
	return a != nil && a.cfg.Manager != nil && a.cfg.Manager.HasRuntime() && len(a.slotsByKind(pluginapi.UISlotLinkOpener, "")) > 0
}

// OpenLink 将非强制外链路由至声明了 link_opener 槽位的外部插件（forceExternal 为真时始终让渡系统浏览器以防循环）。
func (a *ExternalUIAdapter) OpenLink(rawURL, sessionID string, forceExternal bool) (bool, error) {
	if forceExternal || a == nil || a.cfg.Manager == nil || !a.cfg.Manager.HasRuntime() {
		return false, nil
	}
	entries := a.slotsByKind(pluginapi.UISlotLinkOpener, "")
	args, err := marshalRaw(map[string]any{"url": rawURL, "sessionId": sessionID, "forceExternal": false})
	if len(entries) == 0 || err != nil {
		return false, nil
	}
	for _, e := range entries {
		ctx, cancel := context.WithTimeout(context.Background(), linkOpenerRPCTimeout)
		resp, rpcErr := a.cfg.Manager.InvokeUIRPCSync(ctx, e.PluginID, "", 0, pluginapi.UIRPCRequest{
			SurfaceID: e.Slot.ID, Method: "link.open", SessionID: sessionID, Args: args,
		})
		cancel()
		var res struct {
			Handled bool   `json:"handled"`
			Error   string `json:"error"`
		}
		if rpcErr == nil && len(bytes.TrimSpace(resp.Result)) > 0 && json.Unmarshal(resp.Result, &res) == nil && res.Handled {
			if msg := strings.TrimSpace(res.Error); msg != "" {
				return true, errors.New(msg)
			}
			return true, nil
		}
	}
	return false, nil
}

func isExcludedPlugin(pluginID string, excludePluginIDs []string) bool {
	for _, ex := range excludePluginIDs {
		if ex != "" && pluginID == ex {
			return true
		}
	}
	return false
}

// NativeSessionDeleteNoteOnUI 仅在 UI 主线程读取原生 delete_note 轻槽位不可变快照，严禁在后台协程调用。
func (a *ExternalUIAdapter) NativeSessionDeleteNoteOnUI(excludePluginIDs ...string) (stateplugins.SessionDeleteNote, bool) {
	if a == nil {
		return stateplugins.SessionDeleteNote{}, false
	}
	for _, surf := range a.nativeSurfacesBySlot(uischema.SlotDeleteNote, "") {
		if isExcludedPlugin(surf.Owner, excludePluginIDs) {
			continue
		}
		title, detail := firstNonEmptyStr(surf.Document.Title, surf.OwnerName, surf.Owner), firstNonEmptyStr(surf.Document.Subtitle, firstNodeSummaryText(surf.Document.Nodes))
		if title != "" || detail != "" {
			return stateplugins.SessionDeleteNote{PluginID: surf.Owner, Title: title, Detail: detail}, true
		}
	}
	return stateplugins.SessionDeleteNote{}, false
}

// ProbeSessionDeleteNoteRPC 线程安全地向声明了 delete_note 槽位的外部插件发起 RPC 探测，不访问任何主线程 UI 状态。
func (a *ExternalUIAdapter) ProbeSessionDeleteNoteRPC(sessionID string, excludePluginIDs ...string) (stateplugins.SessionDeleteNote, bool) {
	if a == nil || a.cfg.Manager == nil || !a.cfg.Manager.HasRuntime() {
		return stateplugins.SessionDeleteNote{}, false
	}
	entries := a.slotsByKind(pluginapi.UISlotDeleteNote, "")
	if len(entries) == 0 {
		return stateplugins.SessionDeleteNote{}, false
	}
	var args json.RawMessage
	for _, e := range entries {
		if isExcludedPlugin(e.PluginID, excludePluginIDs) {
			continue
		}
		if args == nil {
			var err error
			args, err = marshalRaw(map[string]any{"sessionId": sessionID})
			if err != nil {
				return stateplugins.SessionDeleteNote{}, false
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), deleteNoteRPCTimeout)
		resp, rpcErr := a.cfg.Manager.InvokeUIRPCSync(ctx, e.PluginID, "", 0, pluginapi.UIRPCRequest{
			SurfaceID: e.Slot.ID, Method: "session.deleteNote", SessionID: sessionID, Args: args,
		})
		cancel()
		var res struct {
			Show        bool     `json:"show"`
			Title       string   `json:"title"`
			Detail      string   `json:"detail"`
			Branch      string   `json:"branch"`
			Uncommitted []string `json:"uncommitted"`
			Unmerged    int      `json:"unmerged"`
		}
		if rpcErr == nil && len(bytes.TrimSpace(resp.Result)) > 0 && json.Unmarshal(resp.Result, &res) == nil &&
			(res.Show || res.Title != "" || res.Detail != "" || len(res.Uncommitted) > 0 || res.Unmerged > 0) {
			return stateplugins.SessionDeleteNote{
				PluginID: e.PluginID, Title: firstNonEmptyStr(res.Title, e.Slot.Title, e.DisplayName, e.PluginID),
				Detail: res.Detail, Branch: res.Branch, Uncommitted: res.Uncommitted, Unmerged: res.Unmerged,
			}, true
		}
	}
	return stateplugins.SessionDeleteNote{}, false
}

// StartPaneTarget 描述开始页或快捷入口待解析与跳转的纯值目标。
type StartPaneTarget struct {
	PluginID  string
	SlotID    string
	PageID    string
	PanelKind string
	SessionID string
	Path      string
	URL       string
	ActionID  string
}

// StartPaneNavigator 封装开始页统一跳转的窄宿主回调，避免业务域横向依赖。
type StartPaneNavigator struct {
	OpenRailPage    func(pageID string)
	OpenPanelKind   func(kind string)
	OpenSession     func(sessionID string)
	OpenFilePreview func(path string)
	OpenURL         func(rawURL string)
	TriggerAction   func(pluginID, slotID, actionID string)
}

// ResolveStartPaneTarget 经预编译 page/panel 索引将 (PluginID, SlotID) 解析并补全规范 PageID 或 PanelKind，
// 同时兼容已是 ext:<pluginID>:<slotID> 格式的目标字段。
func (a *ExternalUIAdapter) ResolveStartPaneTarget(target StartPaneTarget) StartPaneTarget {
	out := StartPaneTarget{
		PluginID:  strings.TrimSpace(target.PluginID),
		SlotID:    strings.TrimSpace(target.SlotID),
		PageID:    strings.TrimSpace(target.PageID),
		PanelKind: strings.TrimSpace(target.PanelKind),
		SessionID: strings.TrimSpace(target.SessionID),
		Path:      strings.TrimSpace(target.Path),
		URL:       strings.TrimSpace(target.URL),
		ActionID:  strings.TrimSpace(target.ActionID),
	}
	snap := a.catalogSnapshot()
	if snap == nil {
		return out
	}

	if out.PageID != "" {
		cand := out.PageID
		if !strings.HasPrefix(cand, externalSlotPrefix) && out.PluginID != "" {
			cand = externalSlotKey(out.PluginID, cand)
		}
		if e, ok := snap.byKey[pluginapi.UISlotPage][cand]; ok {
			out.PageID = cand
			if out.PluginID == "" {
				out.PluginID = e.PluginID
			}
			if out.SlotID == "" {
				out.SlotID = e.Slot.ID
			}
		}
	}

	if out.PanelKind != "" {
		cand := out.PanelKind
		if !strings.HasPrefix(cand, externalSlotPrefix) && out.PluginID != "" {
			cand = externalSlotKey(out.PluginID, cand)
		}
		if e, ok := snap.byKey[pluginapi.UISlotPanel][cand]; ok {
			out.PanelKind = cand
			if out.PluginID == "" {
				out.PluginID = e.PluginID
			}
			if out.SlotID == "" {
				out.SlotID = e.Slot.ID
			}
		}
	}

	if out.PageID == "" && out.PanelKind == "" && out.SlotID != "" {
		cand := ""
		if strings.HasPrefix(out.SlotID, externalSlotPrefix) {
			cand = out.SlotID
		} else if out.PluginID != "" {
			cand = externalSlotKey(out.PluginID, out.SlotID)
		}
		if cand != "" {
			if e, ok := snap.byKey[pluginapi.UISlotPage][cand]; ok {
				out.PageID = cand
				out.PluginID = e.PluginID
				out.SlotID = e.Slot.ID
			} else if e, ok := snap.byKey[pluginapi.UISlotPanel][cand]; ok {
				out.PanelKind = cand
				out.PluginID = e.PluginID
				out.SlotID = e.Slot.ID
			}
		}
	}
	return out
}

// NavigateStartPaneTarget 先经预编译槽位索引解析目标，再按既定优先级依次分发至可用导航回调；有路由命中返回 true。
func (a *ExternalUIAdapter) NavigateStartPaneTarget(target StartPaneTarget, nav StartPaneNavigator) bool {
	resolved := a.ResolveStartPaneTarget(target)
	switch {
	case resolved.PageID != "" && nav.OpenRailPage != nil:
		nav.OpenRailPage(resolved.PageID)
		return true
	case resolved.PanelKind != "" && nav.OpenPanelKind != nil:
		nav.OpenPanelKind(resolved.PanelKind)
		return true
	case resolved.SessionID != "" && nav.OpenSession != nil:
		nav.OpenSession(resolved.SessionID)
		return true
	case resolved.Path != "" && nav.OpenFilePreview != nil:
		nav.OpenFilePreview(resolved.Path)
		return true
	case resolved.URL != "" && nav.OpenURL != nil:
		nav.OpenURL(resolved.URL)
		return true
	case resolved.ActionID != "" && nav.TriggerAction != nil:
		nav.TriggerAction(resolved.PluginID, resolved.SlotID, resolved.ActionID)
		return true
	default:
		return false
	}
}

// HasToolCard 以 O(1) 预编译索引报告是否有外部插件声明接管目标工具调用卡片。
func (a *ExternalUIAdapter) HasToolCard(toolName string) bool {
	_, ok := a.matchToolCard(toolName)
	return ok
}

// MatchToolCard 报告是否有外部插件声明接管目标工具调用卡片。
func (a *ExternalUIAdapter) MatchToolCard(req stateplugins.ToolCardReq) bool {
	return a.HasToolCard(req.ToolName)
}

// BuildToolCard 渲染插件自定义工具调用卡片：内置可信槽位命中注册键时渲染原生 Go 视图，外置插件挂载隔离 HTML。
func (a *ExternalUIAdapter) BuildToolCard(_ locales.Messages, req stateplugins.ToolCardReq) {
	e, ok := a.matchToolCard(req.ToolName)
	if !ok {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return
	}
	sid := fmt.Sprintf("%s:%s", externalSlotKey(e.PluginID, e.Slot.ID), firstNonEmptyStr(req.CallID, req.SessionID, "card"))
	initCtx := buildToolCardContext(req)
	winID := a.resolveWindowID(req.WindowID, req.Popout)
	nvCtx := a.nativeViewCtxFromEntry(e, sid, req.SessionID, req.PaneID, initCtx, req.Width, 0)
	nvCtx.Shown = true
	nvCtx.Popout = req.Popout
	nvCtx.WindowID = winID
	if a.mountNativeView(e, nvCtx) {
		return
	}
	if strings.TrimSpace(e.Origin) == "builtin" {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return
	}
	a.mountExtraHTML(e, sid, uischema.SlotToolCard, req.SessionID, "", req.Popout, winID, req.NewWebView,
		initCtx, req.Width, 0, defaultCardHeight, req.BuildFallback)
}

// HasDeliveryRow 以 O(1) 预编译快照标志报告是否有外部插件声明接管后台投递行。
func (a *ExternalUIAdapter) HasDeliveryRow() bool {
	snap := a.catalogSnapshot()
	return snap != nil && snap.hasDeliveryRow
}

// MatchDeliveryRow 报告是否有外部插件声明接管后台投递行。
func (a *ExternalUIAdapter) MatchDeliveryRow(_ stateplugins.DeliveryRowReq) bool {
	return a.HasDeliveryRow()
}

// BuildDeliveryRow 渲染插件自定义后台投递卡片：内置可信槽位命中注册键时渲染原生 Go 视图，外置插件挂载隔离 HTML。
func (a *ExternalUIAdapter) BuildDeliveryRow(_ locales.Messages, req stateplugins.DeliveryRowReq) {
	if entries := a.slotsByKind(pluginapi.UISlotAgentDelivery, ""); len(entries) > 0 {
		e := entries[0]
		sid := fmt.Sprintf("%s:%s:%d", externalSlotKey(e.PluginID, e.Slot.ID), req.SessionID, req.MessageSeq)
		initCtx := buildDeliveryRowContext(req)
		winID := a.resolveWindowID("", false)
		nvCtx := a.nativeViewCtxFromEntry(e, sid, req.SessionID, req.PaneID, initCtx, req.Width, 0)
		nvCtx.Shown = true
		nvCtx.WindowID = winID
		if a.mountNativeView(e, nvCtx) {
			return
		}
		if strings.TrimSpace(e.Origin) == "builtin" {
			return
		}
		a.mountExtraHTML(e, sid, uischema.SlotAgentDelivery, req.SessionID, "", false, winID, nil,
			initCtx, req.Width, 0, defaultCardHeight, nil)
	}
}

// SelectionActions 返回外部插件声明的划选悬浮动作按钮，点击经 ui.rpc "slot.invoke" 路由；子窗格阻断透传防止泄露。
func (a *ExternalUIAdapter) SelectionActions(req stateplugins.SelectionActionReq, _ locales.Messages) (out []stateplugins.SelectionActionItem) {
	if req.IsChild {
		return nil
	}
	snap := a.catalogSnapshot()
	if snap == nil || snap.selectionSlotCount == 0 {
		return nil
	}
	for _, e := range snap.byKind[pluginapi.UISlotQuoteAction] {
		entry, t := e, firstNonEmptyStr(e.Slot.Title, e.Slot.ID)
		payload := map[string]any{"text": req.SelectedText}
		if from := strings.TrimSpace(req.FromLabel); from != "" {
			payload["fromLabel"] = from
		}
		out = append(out, stateplugins.SelectionActionItem{
			Key: externalSlotKey(entry.PluginID, entry.Slot.ID), Label: t, Tooltip: t, Icon: resolveSlotIcon(entry.Slot.Icon),
			OnClick: func() {
				a.fireAction(entry, "quote", req.SessionID, payload)
			},
		})
	}
	return out
}

// QueueActions 返回外部插件声明的排队条扩展动作，点击经 ui.rpc "slot.invoke" 路由；子窗格阻断透传防止泄露。
func (a *ExternalUIAdapter) QueueActions(req stateplugins.QueueActionReq, _ locales.Messages) (out []stateplugins.QueueActionItem) {
	if req.IsChild {
		return nil
	}
	snap := a.catalogSnapshot()
	if snap == nil || snap.queueSlotCount == 0 {
		return nil
	}
	for _, e := range snap.byKind[pluginapi.UISlotQueueAction] {
		entry := e
		out = append(out, stateplugins.QueueActionItem{
			Key: externalSlotKey(entry.PluginID, entry.Slot.ID), Label: firstNonEmptyStr(entry.Slot.Title, entry.Slot.ID), Icon: resolveSlotIcon(entry.Slot.Icon),
			OnClick: func() {
				a.fireAction(entry, "queue", req.SessionID, map[string]any{"itemId": req.ItemID, "text": req.ItemText})
			},
		})
	}
	return out
}

// CmdKEntries 返回外部插件静态声明的可执行槽位 Cmd+K 入口，点击统一经 ui.rpc "slot.invoke" 路由而非伪造 Revision。
func (a *ExternalUIAdapter) CmdKEntries(sessionID string, _ locales.Messages) (out []stateplugins.PluginCmdKEntry) {
	kinds := []pluginapi.UISlotKind{pluginapi.UISlotComposerItem, pluginapi.UISlotSessionToolbar}
	if strings.TrimSpace(sessionID) != "" {
		kinds = append(kinds, pluginapi.UISlotSessionMenuItem)
	}
	for _, kind := range kinds {
		for _, e := range a.slotsByKind(kind, "") {
			entry, title := e, firstNonEmptyStr(e.Slot.Title, e.Slot.ID)
			out = append(out, stateplugins.PluginCmdKEntry{
				ID: "ext-slot:" + entry.PluginID + ":" + entry.Slot.ID, Group: firstNonEmptyStr(entry.DisplayName, entry.PluginID),
				Title: title, Subtitle: entry.PluginID, Keywords: []string{entry.Slot.ID, title, entry.PluginID, string(entry.Slot.Kind)},
				Icon: resolveSlotIcon(entry.Slot.Icon),
				Run:  func() { a.fireAction(entry, "cmdk", sessionID, nil) },
			})
		}
	}
	if a.cfg.OpenModalFn != nil {
		for _, e := range a.slotsByKind(pluginapi.UISlotModal, "") {
			entry, title := e, firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.Slot.ID)
			out = append(out, stateplugins.PluginCmdKEntry{
				ID: "ext-modal:" + entry.PluginID + ":" + entry.Slot.ID, Group: firstNonEmptyStr(entry.DisplayName, entry.PluginID),
				Title: title, Subtitle: entry.PluginID, Keywords: []string{entry.Slot.ID, title, entry.DisplayName, entry.PluginID, "modal"},
				Icon: resolveSlotIcon(entry.Slot.Icon),
				Run:  func() { a.cfg.OpenModalFn(entry.PluginID, entry.Slot.ID) },
			})
		}
	}
	return out
}

func (a *ExternalUIAdapter) fireAction(e ExternalSlotEntry, actionID, sessionID string, payload map[string]any) {
	if a == nil || a.cfg.Manager == nil || !a.cfg.Manager.HasRuntime() {
		return
	}
	// 发出静态槽位动作前按当前已启用目录重新核对来源、插件、槽位与动作白名单，禁止借空身份或陈旧闭包绕过检查。
	cur, ok := a.findSlot(e.Slot.Kind, externalSlotKey(e.PluginID, e.Slot.ID))
	if !ok || cur.PluginID != e.PluginID || cur.Origin != e.Origin || cur.Slot.ID != e.Slot.ID || cur.Slot.Kind != e.Slot.Kind {
		return
	}
	if !isAllowedStaticSlotAction(cur.Slot.Kind, actionID) {
		return
	}
	a.cfg.Manager.InvokeStaticSlot(cur.PluginID, cur.DisplayName, cur.Slot.ID, cur.Slot.Kind, actionID, sessionID, payload)
}

func isAllowedStaticSlotAction(kind pluginapi.UISlotKind, actionID string) bool {
	aid := strings.TrimSpace(actionID)
	switch kind {
	case pluginapi.UISlotQuoteAction:
		return aid == "quote"
	case pluginapi.UISlotQueueAction:
		return aid == "queue"
	case pluginapi.UISlotSessionMenuItem:
		return aid == "click" || aid == "cmdk"
	case pluginapi.UISlotComposerItem, pluginapi.UISlotSessionToolbar:
		return aid == "cmdk" || aid == "click"
	default:
		return false
	}
}

func buildToolCardContext(req stateplugins.ToolCardReq) json.RawMessage {
	obj := map[string]any{
		"paneId": req.PaneID, "sessionId": req.SessionID, "callId": req.CallID, "toolName": req.ToolName,
		"status": req.Status, "summary": req.Summary, "result": req.Result, "partial": req.Partial,
		"liveOutput": req.LiveOutput, "pending": req.Pending, "done": req.Done, "isError": req.IsError, "durationMs": req.DurationMs,
	}
	if !req.StartedAt.IsZero() {
		obj["startedAt"] = req.StartedAt.UnixMilli()
	}
	if in := bytes.TrimSpace(req.Input); len(in) > 0 && json.Valid(in) {
		obj["input"] = json.RawMessage(in)
	}
	if det := bytes.TrimSpace(req.Details); len(det) > 0 && json.Valid(det) {
		obj["details"] = json.RawMessage(det)
	}
	raw, _ := json.Marshal(obj)
	return raw
}

func buildDeliveryRowContext(req stateplugins.DeliveryRowReq) json.RawMessage {
	obj := map[string]any{
		"paneId": req.PaneID, "sessionId": req.SessionID, "messageSeq": req.MessageSeq, "deliveryKind": req.DeliveryKind,
		"sourceSession": req.SourceSession, "targetSession": req.TargetSession, "toolCallId": req.ToolCallID,
		"status": req.Status, "summary": req.Summary, "body": req.Body,
	}
	if det := bytes.TrimSpace(req.Details); len(det) > 0 && json.Valid(det) {
		obj["details"] = json.RawMessage(det)
	}
	raw, _ := json.Marshal(obj)
	return raw
}

// BuildComposerItems 渲染 composer_item 原生轻槽位。
func (a *ExternalUIAdapter) BuildComposerItems(sessionID string) bool {
	return a.BuildNativeSlotForSession(uischema.SlotComposerItem, sessionID)
}

// BuildSessionToolbar 渲染 session_toolbar 原生轻槽位。
func (a *ExternalUIAdapter) BuildSessionToolbar(sessionID string) bool {
	return a.BuildNativeSlotForSession(uischema.SlotSessionToolbar, sessionID)
}

// BuildTurnFooter 渲染 turn_footer 原生轻槽位。
func (a *ExternalUIAdapter) BuildTurnFooter(_ string) bool {
	return a.BuildNativeSlot(uischema.SlotTurnFooter)
}

// BuildReplyActions 渲染 reply_action 原生轻槽位。
func (a *ExternalUIAdapter) BuildReplyActions(_ string) bool {
	return a.BuildNativeSlot(uischema.SlotReplyAction)
}

// BuildComposerHint 渲染 composer_hint 原生轻槽位。
func (a *ExternalUIAdapter) BuildComposerHint(sessionID string) bool {
	return a.BuildNativeSlotForSession(uischema.SlotComposerHint, sessionID)
}

// HasWelcomeLine 基于预编译槽位快照报告当前是否存在已发布或已声明 welcome_line 槽位的插件。
func (a *ExternalUIAdapter) HasWelcomeLine() bool {
	if a == nil {
		return false
	}
	if a.cfg.Surfaces != nil && a.cfg.Surfaces.HasSlot(uischema.SlotWelcomeLine) {
		return true
	}
	snap := a.catalogSnapshot()
	return snap != nil && snap.hasWelcomeSlot
}

// CurrentWelcomeLine 返回优先级最高的插件 welcome_line 文本，供欢迎页窄 Host 槽位渲染；
// 已声明槽位但尚未首推时返回 ("", false) 以保留占位并触发按需挂载；插件显式推送 Disabled 文档时视为已就绪留空。
func (a *ExternalUIAdapter) CurrentWelcomeLine(_ string) (string, bool) {
	surfaces := a.nativeSurfacesBySlot(uischema.SlotWelcomeLine, "")
	for _, surf := range surfaces {
		if surf.Document.Disabled {
			continue
		}
		if text := firstNonEmptyStr(surf.Document.Title, surf.Document.Subtitle, firstNodeSummaryText(surf.Document.Nodes)); text != "" {
			return text, true
		}
	}
	if len(surfaces) > 0 || len(a.slotsByKind(pluginapi.UISlotWelcomeLine, "")) == 0 {
		return "", true
	}
	return "", false
}

// RefreshWelcomeLine 按 (surfaceID, generation) 去重异步触发声明了 welcome_line 槽位的插件挂载。
func (a *ExternalUIAdapter) RefreshWelcomeLine(_ context.Context, _ string) {
	a.ensureNativeSlotsMounted(a.slotsByKind(pluginapi.UISlotWelcomeLine, ""), pluginapi.UISlotWelcomeLine)
}

// RefreshGeneralSettings 按 (surfaceID, generation) 去重异步触发声明了 general_settings 槽位的插件挂载。
func (a *ExternalUIAdapter) RefreshGeneralSettings() {
	if a == nil {
		return
	}
	a.ensureNativeSlotsMounted(a.slotsByKind(pluginapi.UISlotGeneralSettings, ""), pluginapi.UISlotGeneralSettings)
}

// BuildGeneralSettingsRows 渲染所有已启用插件嵌入「设置 › 常规」行为分组的 general_settings 原生行。
func (a *ExternalUIAdapter) BuildGeneralSettingsRows() bool {
	return a != nil && a.cfg.Surfaces != nil && a.cfg.Surfaces.BuildSlot(uischema.SlotGeneralSettings)
}
