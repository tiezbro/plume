// adapter_slots.go 实现 ExternalUIAdapter 面向桌面壳层的交互 Contributor 扩展槽：
// PanelTabMetaProvider、PanelTabCloseGuard、LinkOpenerContributor、DeleteNoteContributor、
// ChatCard/Selection/Queue/Cmd+K，并将静态槽位点击统一路由至 ui.rpc "slot.invoke"。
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
	"plume/internal/app/state/kit"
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

// InterceptClosePanelTab 向运行中的外部插件面板触发 ui.rpc "panel.beforeClose"，按其返回决定拦截或放行关闭。
func (a *ExternalUIAdapter) InterceptClosePanelTab(tabID int, kind string, confirmClose func()) bool {
	if a == nil || a.cfg.Manager == nil || !a.cfg.Manager.HasRuntime() || !strings.HasPrefix(kind, externalSlotPrefix) {
		return false
	}
	e, ok := a.findSlot(pluginapi.UISlotPanel, kind)
	if !ok {
		return false
	}
	sid := panelSurfaceID(kind, tabID, e.Slot.MultiInstance)
	if _, active := a.cfg.Manager.Instance(sid); !active {
		return false
	}
	args, err := marshalRaw(map[string]any{"tabId": tabID, "kind": kind, "surfaceId": sid})
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), panelCloseGuardTimeout)
	defer cancel()
	resp, rpcErr := a.cfg.Manager.InvokeUIRPCSync(ctx, e.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: sid, Method: "panel.beforeClose", Args: args,
	})
	if rpcErr != nil {
		return false
	}
	var res struct {
		PreventClose bool   `json:"preventClose"`
		Cancel       bool   `json:"cancel"`
		Allow        *bool  `json:"allow"`
		Message      string `json:"message"`
		Reason       string `json:"reason"`
	}
	if len(bytes.TrimSpace(resp.Result)) == 0 || json.Unmarshal(resp.Result, &res) != nil {
		return false
	}
	if !res.PreventClose && !res.Cancel && (res.Allow == nil || *res.Allow) {
		return false
	}
	a.closePrompt.Store(&panelClosePrompt{
		pluginID: e.PluginID, surfaceID: sid, tabID: tabID, kind: kind,
		title:        firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID),
		message:      firstNonEmptyStr(res.Message, res.Reason, "该插件面板存在未保存更改，确认关闭吗？"),
		confirmClose: confirmClose,
	})
	a.promptNotif.Notify()
	a.cfg.Manager.DispatchHTMLEvent(e.PluginID, sid, "beforeClose", map[string]any{"tabId": tabID, "surfaceId": sid})
	return true
}

// BuildPanelTabOverlay 挂载外部插件面板关闭守卫的响应式原生确认对话框，遵循主题四红线与暗幕防误关契约。
func (a *ExternalUIAdapter) BuildPanelTabOverlay(_ locales.Messages) {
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
			a.renderPanelCloseOverlay(prompt)
		}
	})
}

func (a *ExternalUIAdapter) renderPanelCloseOverlay(prompt *panelClosePrompt) {
	dismiss := func() {
		if a.closePrompt.CompareAndSwap(prompt, nil) {
			a.promptNotif.Notify()
		}
	}
	kit.ConfirmDialog(kit.ConfirmDialogSpec{
		BackdropKey:  "ext-panel-close-backdrop",
		DialogKey:    "ext-panel-close-dialog",
		Label:        prompt.title,
		Width:        380,
		MinWidth:     280,
		Title:        prompt.title,
		Detail:       prompt.message,
		CancelKey:    "ext-panel-close-cancel",
		CancelLabel:  func() string { return "取消" },
		ConfirmKey:   "ext-panel-close-confirm",
		ConfirmLabel: "仍然关闭",
		ConfirmTone:  kit.DialogToneDanger,
		OnCancel:     dismiss,
		OnConfirm: func() {
			dismiss()
			if prompt.confirmClose != nil {
				prompt.confirmClose()
			}
		},
	})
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
		resp, rpcErr := a.cfg.Manager.InvokeUIRPCSync(ctx, e.PluginID, pluginapi.UIRPCRequest{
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

// SessionDeleteNote 汇总外部插件通过 delete_note 原生轻槽位或静态声明贡献的会话删除风险提示。
func (a *ExternalUIAdapter) SessionDeleteNote(sessionID string) (stateplugins.SessionDeleteNote, bool) {
	if a == nil {
		return stateplugins.SessionDeleteNote{}, false
	}
	for _, surf := range a.nativeSurfacesBySlot(uischema.SlotDeleteNote, "") {
		title, detail := firstNonEmptyStr(surf.Document.Title, surf.OwnerName, surf.Owner), firstNonEmptyStr(surf.Document.Subtitle, firstNodeSummaryText(surf.Document.Nodes))
		if title != "" || detail != "" {
			return stateplugins.SessionDeleteNote{PluginID: surf.Owner, Title: title, Detail: detail}, true
		}
	}
	entries := a.slotsByKind(pluginapi.UISlotDeleteNote, "")
	args, err := marshalRaw(map[string]any{"sessionId": sessionID})
	if len(entries) == 0 || a.cfg.Manager == nil || !a.cfg.Manager.HasRuntime() || err != nil {
		return stateplugins.SessionDeleteNote{}, false
	}
	for _, e := range entries {
		ctx, cancel := context.WithTimeout(context.Background(), deleteNoteRPCTimeout)
		resp, rpcErr := a.cfg.Manager.InvokeUIRPCSync(ctx, e.PluginID, pluginapi.UIRPCRequest{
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

// MatchToolCard 报告是否有外部插件声明接管目标工具调用卡片。
func (a *ExternalUIAdapter) MatchToolCard(req stateplugins.ToolCardReq) bool {
	_, ok := a.matchToolCard(req.ToolName)
	return ok
}

// BuildToolCard 渲染外部插件自定义工具调用卡片；当槽位声明 host_native 时零 WebView 路由至注册的宿主原生视图，否则挂载隔离 HTML。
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
	if e.Slot.Presentation == pluginapi.PresentationHostNative {
		nvCtx := a.nativeViewCtxFromEntry(e, sid, req.SessionID, req.PaneID, initCtx, req.Width, 0, req.BuildFallback)
		nvCtx.Details = req.Details
		nvCtx.Input = req.Input
		nvCtx.Summary = req.Summary
		nvCtx.Result = req.Result
		nvCtx.Pending = req.Pending
		nvCtx.Done = req.Done
		nvCtx.IsError = req.IsError
		nvCtx.Popout = req.Popout
		nvCtx.WindowID = strings.TrimSpace(req.WindowID)
		nvCtx.NewWebView = req.NewWebView
		a.renderHostNativeView(nvCtx)
		return
	}
	a.mountExtraHTML(e, sid, uischema.SlotToolCard, req.SessionID, "", req.Popout, req.WindowID, req.NewWebView,
		initCtx, req.Width, 0, defaultCardHeight, req.BuildFallback)
}

// MatchDeliveryRow 报告是否有外部插件声明接管后台投递行。
func (a *ExternalUIAdapter) MatchDeliveryRow(_ stateplugins.DeliveryRowReq) bool {
	return len(a.slotsByKind(pluginapi.UISlotAgentDelivery, "")) > 0
}

// BuildDeliveryRow 渲染外部插件自定义后台投递卡片（支持 host_native 零 WebView 或隔离 HTML）。
func (a *ExternalUIAdapter) BuildDeliveryRow(_ locales.Messages, req stateplugins.DeliveryRowReq) {
	if entries := a.slotsByKind(pluginapi.UISlotAgentDelivery, ""); len(entries) > 0 {
		e := entries[0]
		sid := fmt.Sprintf("%s:%s:%d", externalSlotKey(e.PluginID, e.Slot.ID), req.SessionID, req.MessageSeq)
		initCtx := buildDeliveryRowContext(req)
		if e.Slot.Presentation == pluginapi.PresentationHostNative {
			nvCtx := a.nativeViewCtxFromEntry(e, sid, req.SessionID, req.PaneID, initCtx, req.Width, 0, nil)
			nvCtx.Details = req.Details
			nvCtx.Summary = req.Summary
			nvCtx.Result = req.Body
			a.renderHostNativeView(nvCtx)
			return
		}
		a.mountExtraHTML(e, sid, uischema.SlotAgentDelivery, req.SessionID, "", false, "", nil,
			initCtx, req.Width, 0, defaultCardHeight, nil)
	}
}

// SelectionActions 返回外部插件声明的划选悬浮动作按钮，点击经 ui.rpc "slot.invoke" 路由。
func (a *ExternalUIAdapter) SelectionActions(req stateplugins.SelectionActionReq, _ locales.Messages) (out []stateplugins.SelectionActionItem) {
	for _, e := range a.slotsByKind(pluginapi.UISlotQuoteAction, "") {
		entry, t := e, firstNonEmptyStr(e.Slot.Title, e.Slot.ID)
		out = append(out, stateplugins.SelectionActionItem{
			Key: externalSlotKey(entry.PluginID, entry.Slot.ID), Label: t, Tooltip: t, Icon: resolveSlotIcon(entry.Slot.Icon),
			OnClick: func() {
				a.fireAction(entry, "quote", req.SessionID, map[string]any{"text": req.SelectedText})
			},
		})
	}
	return out
}

// QueueActions 返回外部插件声明的排队条扩展动作，点击经 ui.rpc "slot.invoke" 路由。
func (a *ExternalUIAdapter) QueueActions(req stateplugins.QueueActionReq, _ locales.Messages) (out []stateplugins.QueueActionItem) {
	for _, e := range a.slotsByKind(pluginapi.UISlotQueueAction, "") {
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
	return out
}

func (a *ExternalUIAdapter) fireAction(e ExternalSlotEntry, actionID, sessionID string, payload map[string]any) {
	if a == nil {
		return
	}
	if a.cfg.Manager != nil && a.cfg.Manager.HasRuntime() {
		a.cfg.Manager.InvokeStaticSlot(e.PluginID, e.DisplayName, e.Slot.ID, e.Slot.Kind, actionID, sessionID, payload)
		return
	}
	if a.cfg.OnSlotAction != nil {
		a.cfg.OnSlotAction(e.PluginID, e.Slot.ID, actionID, sessionID, payload)
	}
}

func buildToolCardContext(req stateplugins.ToolCardReq) json.RawMessage {
	obj := map[string]any{
		"paneId": req.PaneID, "sessionId": req.SessionID, "callId": req.CallID, "toolName": req.ToolName,
		"status": req.Status, "summary": req.Summary, "result": req.Result, "partial": req.Partial,
		"liveOutput": req.LiveOutput, "pending": req.Pending, "done": req.Done, "isError": req.IsError, "durationMs": req.DurationMs,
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
