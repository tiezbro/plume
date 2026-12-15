// panel_close_modal.go 承载外部插件面板关闭确认弹窗（含「不再询问」开关与确认删除 RPC 闭环）、
// 标签真实关闭时的 SlotMeta/UnmountUI 清理，以及内置核心独立页/面板的双语标题预编译、快捷键与会话可用性元数据。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	canonicalPanelKindBrowser = "ext:plume.browser:browser-panel"
	canonicalPanelKindPreview = "ext:plume.preview:preview-panel"
)

type closeCheckKey struct {
	tabID int
	kind  string
}

type panelClosePrompt struct {
	pluginID, surfaceID, kind, title, message string
	confirmLabel, dontAskLabel                string
	showDontAsk, isNative                     bool
	tabID                                     int
	confirmClose                              func()
}

func (m *Manager) notifyUnmountedPanelClosed(pluginID, surfaceID string) {
	pluginID = strings.TrimSpace(pluginID)
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.cfg.Runtime == nil || pluginID == "" || surfaceID == "" {
		return
	}
	// 仅在目标插件已有活跃实例时异步通知 panel_closed，绝不冷启动已停用或未加载插件。
	if m.activePluginGeneration(pluginID) == "" {
		return
	}
	baseCtx := m.lifeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, unmountRPCTimeout)
		defer cancel()
		if err := m.cfg.Runtime.UnmountUI(ctx, pluginID, "", pluginapi.UIUnmountBody{
			SurfaceID: surfaceID,
			Reason:    "panel_closed",
		}); err != nil {
			m.reportError(pluginID, err)
		}
	}()
}

func (a *ExternalUIAdapter) cleanupPanelTab(tabID int, kind string) {
	if a == nil || !strings.HasPrefix(kind, externalSlotPrefix) {
		return
	}
	a.clearCloseCheck(closeCheckKey{tabID: tabID, kind: kind})
	if cur := a.closePrompt.Load(); cur != nil && cur.tabID == tabID && cur.kind == kind && a.closePrompt.CompareAndSwap(cur, nil) {
		a.promptNotif.Notify()
	}
	mgr := a.cfg.Manager
	if mgr == nil {
		return
	}
	e, found := a.findSlot(pluginapi.UISlotPanel, kind)
	multi := found && e.Slot.MultiInstance
	tabSID := fmt.Sprintf("%s:%d", kind, tabID)
	canonicalSID := panelSurfaceID(kind, tabID, multi)

	unmountedCanonical := false
	if _, _, _, _, active := mgr.ActiveSurfaceIdentity(canonicalSID); active {
		unmountedCanonical = true
	}
	mgr.UnmountSurface(tabSID, "panel_closed")
	if !multi {
		mgr.UnmountSurface(kind, "panel_closed")
	}
	if seq := mgr.NativeViewMountSeq(tabSID); seq > 0 {
		if mgr.UnmountNativeView(tabSID, seq, "panel_closed") && tabSID == canonicalSID {
			unmountedCanonical = true
		}
	}
	if !multi {
		if seq := mgr.NativeViewMountSeq(kind); seq > 0 {
			if mgr.UnmountNativeView(kind, seq, "panel_closed") && kind == canonicalSID {
				unmountedCanonical = true
			}
		}
	}
	// 仅在真正关闭标签时清理动态标题与未读点，确保普通切标签卸载后后台标签元信息仍保留。
	mgr.ClearSurfaceSlotMeta(tabSID)
	if !multi {
		mgr.ClearSurfaceSlotMeta(kind)
	}
	if found && !unmountedCanonical {
		// 后台标签视图在切走时已释放挂载，此处补发一次 UnmountUI(panel_closed) 通知插件回收会话/资源。
		mgr.notifyUnmountedPanelClosed(e.PluginID, canonicalSID)
	}
}

func (a *ExternalUIAdapter) renderPanelCloseOverlayModal(m locales.Messages, prompt *panelClosePrompt) {
	r := theme.Reader()
	dismiss := func() {
		if a.closePrompt.CompareAndSwap(prompt, nil) {
			a.promptNotif.Notify()
		}
	}
	dontAskSig := ui.NewSignal(false)
	title := firstNonEmptyStr(prompt.title, m.BrowserCloseTab())
	detail := firstNonEmptyStr(prompt.message, m.PromptPresetDiscardTitle())
	confirmLabel := firstNonEmptyStr(prompt.confirmLabel, m.BrowserCloseTab())
	dontAskLabel := firstNonEmptyStr(prompt.dontAskLabel, m.ApprovalAllowAlwaysTooltip())

	var bodyFn func()
	if prompt.showDontAsk {
		bodyFn = func() {
			toggleDontAsk := func(next bool) { dontAskSig.Set(next) }
			ui.Row().Key("ext-panel-close-dontask-row").Style(
				s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Padding(theme.Space4, 0, 0, 0),
			).Children(func() {
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        "ext-panel-close-dontask-lbl",
					Label:      func() string { return dontAskLabel },
					Tone:       primitive.ToneBare,
					Align:      s.Center,
					ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
					OnClick:    func() { toggleDontAsk(!dontAskSig.Peek()) },
					Children: func(_ primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill)).Children(func() {
							ui.Text(dontAskLabel).Style(
								s.FontSize(theme.FontSmall),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
							)
						})
					},
				})
				form.Switch("ext-panel-close-dontask-sw", dontAskLabel, dontAskSig, toggleDontAsk)
			})
		}
	}

	kit.ConfirmDialog(kit.ConfirmDialogSpec{
		BackdropKey:  "ext-panel-close-backdrop",
		DialogKey:    "ext-panel-close-dialog",
		Label:        title,
		Icon:         icons.Trash2,
		Width:        380,
		MinWidth:     280,
		Title:        title,
		Detail:       detail,
		Body:         bodyFn,
		CancelKey:    "ext-panel-close-cancel",
		CancelLabel:  func() string { return m.CommonCancel() },
		ConfirmKey:   "ext-panel-close-confirm",
		ConfirmLabel: confirmLabel,
		ConfirmTone:  kit.DialogToneDanger,
		OnCancel:     dismiss,
		OnConfirm: func() {
			dontAsk := dontAskSig.Peek()
			dismiss()
			if a.cfg.RunAsyncUI != nil {
				key := closeCheckKey{tabID: prompt.tabID, kind: prompt.kind}
				tok, acquired := a.beginCloseCheck(key)
				if !acquired {
					return
				}
				if a.cfg.RunAsyncUI(func() func() {
					a.confirmPanelCloseRPC(prompt, dontAsk)
					return func() {
						if !a.finishCloseCheck(key, tok) {
							return
						}
						if prompt.confirmClose != nil {
							prompt.confirmClose()
						}
					}
				}) {
					return
				}
				a.finishCloseCheck(key, tok)
			}
			a.confirmPanelCloseRPC(prompt, dontAsk)
			if prompt.confirmClose != nil {
				prompt.confirmClose()
			}
		},
	})
}

func (a *ExternalUIAdapter) confirmPanelCloseRPC(prompt *panelClosePrompt, dontAsk bool) {
	if a == nil || a.cfg.Manager == nil || prompt == nil {
		return
	}
	if !prompt.isNative {
		a.cfg.Manager.DispatchHTMLEvent(prompt.pluginID, prompt.surfaceID, "closeConfirmed", map[string]any{
			"tabId":        prompt.tabID,
			"surfaceId":    prompt.surfaceID,
			"dontAskAgain": dontAsk,
		})
	}
	if !a.cfg.Manager.HasRuntime() {
		return
	}
	args, err := marshalRaw(map[string]any{
		"tabId":        prompt.tabID,
		"kind":         prompt.kind,
		"surfaceId":    prompt.surfaceID,
		"phase":        "confirm",
		"confirmed":    true,
		"delete":       true,
		"dontAskAgain": dontAsk,
	})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), panelCloseGuardTimeout)
	defer cancel()
	var instGen string
	var mountSeq uint64
	if instPluginID, _, _, _, active := a.cfg.Manager.ActiveSurfaceIdentity(prompt.surfaceID); active && instPluginID == prompt.pluginID {
		if gen, seq, _, wErr := a.cfg.Manager.WaitSurfaceIdentity(ctx, prompt.pluginID, prompt.surfaceID); wErr == nil {
			instGen, mountSeq = gen, seq
		}
	}
	_, _ = a.cfg.Manager.InvokeUIRPCSync(ctx, prompt.pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
		SurfaceID: prompt.surfaceID,
		Method:    "panel.beforeClose",
		Args:      args,
	})
}

func (a *ExternalUIAdapter) beginCloseCheck(key closeCheckKey) (uint64, bool) {
	if a.pendingCloseCheck == nil {
		a.pendingCloseCheck = make(map[closeCheckKey]uint64)
	}
	if _, exists := a.pendingCloseCheck[key]; exists {
		return 0, false
	}
	a.closeCheckSeq++
	tok := a.closeCheckSeq
	a.pendingCloseCheck[key] = tok
	return tok, true
}

func (a *ExternalUIAdapter) finishCloseCheck(key closeCheckKey, tok uint64) bool {
	if cur, exists := a.pendingCloseCheck[key]; !exists || cur != tok {
		return false
	}
	delete(a.pendingCloseCheck, key)
	return true
}

func (a *ExternalUIAdapter) clearCloseCheck(key closeCheckKey) {
	delete(a.pendingCloseCheck, key)
}

func (a *ExternalUIAdapter) runPanelBeforeCloseCheck(e ExternalSlotEntry, tabID int, kind, sid string, useActiveSurface bool) (*panelClosePrompt, bool) {
	var instGen string
	var mountSeq uint64
	isNative := strings.TrimSpace(e.Origin) == "builtin"
	ctx, cancel := context.WithTimeout(context.Background(), panelCloseGuardTimeout)
	defer cancel()
	if useActiveSurface {
		var waitErr error
		instGen, mountSeq, isNative, waitErr = a.cfg.Manager.WaitSurfaceIdentity(ctx, e.PluginID, sid)
		if waitErr != nil {
			return nil, false
		}
	}
	args, err := marshalRaw(map[string]any{"tabId": tabID, "kind": kind, "surfaceId": sid, "phase": "check"})
	if err != nil {
		return nil, false
	}
	resp, rpcErr := a.cfg.Manager.InvokeUIRPCSync(ctx, e.PluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
		SurfaceID: sid, Method: "panel.beforeClose", Args: args,
	})
	if rpcErr != nil {
		return nil, false
	}
	var res struct {
		PreventClose     bool   `json:"preventClose"`
		Cancel           bool   `json:"cancel"`
		Allow            *bool  `json:"allow"`
		Title            string `json:"title"`
		Message          string `json:"message"`
		Reason           string `json:"reason"`
		ConfirmLabel     string `json:"confirmLabel"`
		DontAskLabel     string `json:"dontAskLabel"`
		ShowDontAskAgain *bool  `json:"showDontAskAgain"`
	}
	if len(bytes.TrimSpace(resp.Result)) == 0 || json.Unmarshal(resp.Result, &res) != nil {
		return nil, false
	}
	if !res.PreventClose && !res.Cancel && (res.Allow == nil || *res.Allow) {
		return nil, false
	}
	showDontAsk := res.ShowDontAskAgain == nil || *res.ShowDontAskAgain
	return &panelClosePrompt{
		pluginID: e.PluginID, surfaceID: sid, tabID: tabID, kind: kind,
		title:        firstNonEmptyStr(res.Title, e.Slot.Title, e.DisplayName, e.PluginID),
		message:      firstNonEmptyStr(res.Message, res.Reason),
		confirmLabel: strings.TrimSpace(res.ConfirmLabel),
		dontAskLabel: strings.TrimSpace(res.DontAskLabel),
		showDontAsk:  showDontAsk,
		isNative:     isNative,
	}, true
}

func (a *ExternalUIAdapter) activatePanelClosePrompt(prompt *panelClosePrompt) {
	a.closePrompt.Store(prompt)
	a.promptNotif.Notify()
	if !prompt.isNative {
		a.cfg.Manager.DispatchHTMLEvent(prompt.pluginID, prompt.surfaceID, "beforeClose", map[string]any{"tabId": prompt.tabID, "surfaceId": prompt.surfaceID})
	}
}

func applyBuiltinPanelSpecMetadata(_ ExternalSlotEntry, spec *stateplugins.PluginPanelSpec) {
	if spec == nil {
		return
	}
	needSession := func(ctx stateplugins.PanelAvailabilityContext) bool { return ctx.Session }
	switch spec.Kind {
	case stateprefs.CanonicalPanelKindSideChat:
		if runtime.GOOS == "darwin" {
			spec.ShortcutHint = "⌥⌘S"
		} else {
			spec.ShortcutHint = "Ctrl+Alt+S"
		}
		spec.TailKey = ui.KeyS
		spec.Available = needSession
	case stateprefs.CanonicalPanelKindSubagents:
		if runtime.GOOS == "darwin" {
			spec.ShortcutHint = "⌥⌘U"
		} else {
			spec.ShortcutHint = "Ctrl+Alt+U"
		}
		spec.TailKey = ui.KeyU
		spec.Available = needSession
	case canonicalPanelKindBrowser:
		if runtime.GOOS == "darwin" {
			spec.ShortcutHint = "⌘⇧B"
		} else {
			spec.ShortcutHint = "Ctrl+Shift+B"
		}
		spec.TailKey = ui.KeyB
	case canonicalPanelKindPreview:
		spec.Available = needSession
	}
}

func isEnglishMessages(m locales.Messages) bool {
	return strings.HasPrefix(m.MenuAboutApp(), "About")
}

func (c *slotCatalogCache) railPagesFor(m locales.Messages) []stateplugins.RailPageSpec {
	if c == nil || len(c.railPages) == 0 {
		return nil
	}
	if isEnglishMessages(m) && len(c.railPagesEN) > 0 {
		return c.railPagesEN
	}
	return c.railPages
}

func (c *slotCatalogCache) panelSpecsFor(m locales.Messages) []stateplugins.PluginPanelSpec {
	if c == nil || len(c.panelSpecs) == 0 {
		return nil
	}
	if isEnglishMessages(m) && len(c.panelSpecsEN) > 0 {
		return c.panelSpecsEN
	}
	return c.panelSpecs
}

func compileRailPageSpecs(list []ExternalSlotEntry) (zhPages, enPages []stateplugins.RailPageSpec, pageSet map[string]struct{}) {
	zhM := locales.In("zh-Hans")
	enM := locales.In("en")
	zhPages = make([]stateplugins.RailPageSpec, 0, len(list))
	enPages = make([]stateplugins.RailPageSpec, 0, len(list))
	pageSet = make(map[string]struct{}, len(list))
	anyENOverride := false
	for _, e := range list {
		id := externalSlotKey(e.PluginID, e.Slot.ID)
		baseTitle := firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID)
		zhTitle, zhTip := baseTitle, baseTitle
		enTitle, enTip := baseTitle, baseTitle
		if strings.TrimSpace(e.Origin) == "builtin" {
			zhTitle, zhTip = builtinRailPageCopy(id, baseTitle, zhM, false)
			enTitle, enTip = builtinRailPageCopy(id, baseTitle, enM, true)
		}
		if enTitle != zhTitle || enTip != zhTip {
			anyENOverride = true
		}
		ic := resolveSlotIcon(e.Slot.Icon)
		zhPages = append(zhPages, stateplugins.RailPageSpec{
			ID:             id,
			Title:          zhTitle,
			Tooltip:        zhTip,
			Icon:           ic,
			BadgeCount:     e.BadgeCount,
			Order:          e.Slot.Order,
			NavPlacement:   stateplugins.RailNavPlacement(e.Slot.NavPlacement),
			DefaultNavSlot: stateplugins.RailNavSlot(e.Slot.DefaultNavSlot),
		})
		enPages = append(enPages, stateplugins.RailPageSpec{
			ID:             id,
			Title:          enTitle,
			Tooltip:        enTip,
			Icon:           ic,
			BadgeCount:     e.BadgeCount,
			Order:          e.Slot.Order,
			NavPlacement:   stateplugins.RailNavPlacement(e.Slot.NavPlacement),
			DefaultNavSlot: stateplugins.RailNavSlot(e.Slot.DefaultNavSlot),
		})
		pageSet[id] = struct{}{}
	}
	zhPages = slices.Clip(zhPages)
	if !anyENOverride {
		return zhPages, zhPages, pageSet
	}
	return zhPages, slices.Clip(enPages), pageSet
}

func builtinRailPageCopy(id, fallbackTitle string, m locales.Messages, english bool) (title, tooltip string) {
	switch id {
	case stateprefs.SidebarShortcutScheduled:
		t := m.EnvSectionWakeups()
		return t, t
	case stateprefs.SidebarShortcutGallery:
		t := m.GalleryPageTitle()
		return t, t
	case stateprefs.SidebarShortcutPullRequests:
		t := m.PrPageTitle()
		return t, t
	case stateprefs.SidebarShortcutSSH:
		// 英文态统一映射为 locales.SshRailTitle，中文态保留清单原标题（"SSH"）以兼容既有侧栏测试与文案。
		if english || strings.TrimSpace(fallbackTitle) == "" {
			t := m.SshRailTitle()
			return t, t
		}
		return fallbackTitle, fallbackTitle
	default:
		return fallbackTitle, fallbackTitle
	}
}

func compilePanelSpecs(list []ExternalSlotEntry) (zhSpecs, enSpecs []stateplugins.PluginPanelSpec, kindSet map[string]struct{}) {
	zhM := locales.In("zh-Hans")
	enM := locales.In("en")
	zhSpecs = make([]stateplugins.PluginPanelSpec, 0, len(list))
	enSpecs = make([]stateplugins.PluginPanelSpec, 0, len(list))
	kindSet = make(map[string]struct{}, len(list))
	anyENOverride := false
	for _, e := range list {
		kindID := externalSlotKey(e.PluginID, e.Slot.ID)
		baseTitle := firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID)
		baseDesc := e.DisplayName
		zhTitle, zhDesc := baseTitle, baseDesc
		enTitle, enDesc := baseTitle, baseDesc
		if strings.TrimSpace(e.Origin) == "builtin" {
			zhTitle, zhDesc = builtinPanelCopy(kindID, baseTitle, baseDesc, zhM, false)
			enTitle, enDesc = builtinPanelCopy(kindID, baseTitle, baseDesc, enM, true)
		}
		if enTitle != zhTitle || enDesc != zhDesc {
			anyENOverride = true
		}
		ic := resolveSlotIcon(e.Slot.Icon)
		zhSpec := stateplugins.PluginPanelSpec{
			Kind:        kindID,
			Title:       zhTitle,
			Description: zhDesc,
			Icon:        ic,
			Multiple:    e.Slot.MultiInstance,
			Order:       e.Slot.Order,
		}
		applyBuiltinPanelSpecMetadata(e, &zhSpec)
		enSpec := zhSpec
		enSpec.Title = enTitle
		enSpec.Description = enDesc
		zhSpecs = append(zhSpecs, zhSpec)
		enSpecs = append(enSpecs, enSpec)
		kindSet[kindID] = struct{}{}
	}
	zhSpecs = slices.Clip(zhSpecs)
	if !anyENOverride {
		return zhSpecs, zhSpecs, kindSet
	}
	return zhSpecs, slices.Clip(enSpecs), kindSet
}

func builtinPanelCopy(kind, fallbackTitle, fallbackDesc string, m locales.Messages, english bool) (title, desc string) {
	switch kind {
	case stateprefs.CanonicalPanelKindSideChat:
		// locales 词条表未单列侧边聊天短标题且严禁改动翻译表，此处与 sidechat 原生视图保持一致的双语短标题。
		if english {
			return "Side Chat", "Side Chat"
		}
		return "侧边聊天", firstNonEmptyStr(fallbackDesc, "侧边聊天")
	case stateprefs.CanonicalPanelKindSubagents:
		t := m.ContextSegSubagents()
		return t, t
	case canonicalPanelKindPreview:
		return m.PreviewWebPanelTitle(), m.PreviewWebPanelDesc()
	case canonicalPanelKindBrowser:
		return m.BrowserPanelTitle(), m.BrowserPanelDesc()
	default:
		return fallbackTitle, fallbackDesc
	}
}
