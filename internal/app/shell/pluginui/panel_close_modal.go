// panel_close_modal.go 承载外部插件面板关闭确认弹窗（含「不再询问」开关与确认删除 RPC 闭环）、
// 标签真实关闭时的 SlotMeta/UnmountUI 清理，以及内置核心面板的快捷键与会话可用性元数据。
package pluginui

import (
	"context"
	"fmt"
	"runtime"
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
