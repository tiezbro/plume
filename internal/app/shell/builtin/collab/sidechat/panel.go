// panel.go 实现 plume.side-chat 的顶层多标签 PanelTabContributor（对齐 Electron：无内嵌次级标签栏、居中 PanelEmpty 空态、顶栏动态标题/未读点与关闭确认）。
package sidechat

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/builtin/childchat"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	sidechatdomain "plume/internal/plugin/builtin/collab/sidechat"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type closeTabConfirmState struct {
	PanelTabID   int
	BindingTabID string
	ParentID     string
	SideID       string
	Title        string
	DontAsk      bool
	ConfirmClose func()
}

func sideChatPaneID(panelTabID int) string {
	return fmt.Sprintf("sidechat-panel-%d", panelTabID)
}

// PanelSpecs 向右侧工具面板目录声明可多开的侧边聊天面板类型（kind="side-chat"，快捷键 ⌥⌘S，仅在已有会话时可用）。
func (p *Plugin) PanelSpecs(m locales.Messages) []stateplugins.PluginPanelSpec {
	if !p.enabled.Load() {
		return nil
	}
	tr := msgFromLocale(m)
	return []stateplugins.PluginPanelSpec{{
		Kind:         sidechatdomain.PanelKind,
		Title:        tr.PanelTitle(),
		Description:  tr.PanelDesc(),
		Icon:         icons.MessagesSquare,
		ShortcutHint: sideChatShortcutLabel(),
		TailKey:      ui.KeyS,
		Multiple:     true,
		Order:        30,
		Available:    func(ctx stateplugins.PanelAvailabilityContext) bool { return ctx.Session },
	}}
}

// PanelTabMeta 为右侧面板顶层标签栏返回单个侧边聊天标签的动态标题与未读圆点状态（对齐 Electron setTitle/setUnread）。
func (p *Plugin) PanelTabMeta(tabID int, kind string, _ locales.Messages) (stateplugins.PanelTabMeta, bool) {
	if !p.enabled.Load() || kind != sidechatdomain.PanelKind {
		return stateplugins.PanelTabMeta{}, false
	}
	sideID := p.sideIDForPanelTab(tabID)
	if sideID == "" {
		return stateplugins.PanelTabMeta{}, false
	}
	meta := stateplugins.PanelTabMeta{
		Unread: p.IsUnread(sideID),
	}
	if sum, ok := p.lookupSessionUI(sideID); ok {
		meta.Title = strings.TrimSpace(sum.Title)
	}
	return meta, true
}

// InterceptClosePanelTab 在关闭顶层 side-chat 面板标签时按 Electron 规则处理：空会话或已勾选「不再询问」直接删除；已有消息则弹出确认框。
func (p *Plugin) InterceptClosePanelTab(tabID int, kind string, confirmClose func()) bool {
	if !p.enabled.Load() || kind != sidechatdomain.PanelKind {
		return false
	}
	bindingTabID, parentID, sideID := p.bindingInfoForPanelTab(tabID)
	if bindingTabID == "" && sideID == "" {
		return false
	}
	needConfirm := p.prefs.confirmCloseEnabled()

	if !needConfirm || !p.sideSessionHasMessages(sideID) {
		p.closeBoundSideTab(tabID, bindingTabID, sideID)
		return false
	}

	title := ""
	if sideID != "" {
		if sum, ok := p.lookupSessionUI(sideID); ok {
			title = strings.TrimSpace(sum.Title)
		}
	}
	p.closeConfirm = &closeTabConfirmState{
		PanelTabID:   tabID,
		BindingTabID: bindingTabID,
		ParentID:     parentID,
		SideID:       sideID,
		Title:        title,
		ConfirmClose: confirmClose,
	}
	p.notifyDomains(kit.DomainOverlays, kit.DomainPanel)
	return true
}

// BuildPanelTabOverlay 在全局浮层阶段绘制挂起的侧边聊天关闭确认框（即使关闭的是后台标签也能正常呈现）。
func (p *Plugin) BuildPanelTabOverlay(m locales.Messages) {
	if !p.enabled.Load() {
		return
	}
	revSig := p.mountUISignal()
	ui.DynamicOn(func() *closeTabConfirmState {
		_ = revSig.Get()
		if p.app != nil {
			_ = p.app.Signals.Watch(kit.DomainOverlays)
		}
		if !p.enabled.Load() {
			return nil
		}
		return p.closeConfirm
	}, func(st *closeTabConfirmState) {
		if st == nil {
			return
		}
		p.buildCloseConfirmDialog(m, st)
	})
}

// CleanupPanelTab 在右侧面板移除 side-chat 顶层标签页时释放审批认领、映射关系与临时弹窗。
func (p *Plugin) CleanupPanelTab(tabID int, kind string) {
	if kind != sidechatdomain.PanelKind {
		return
	}
	p.childPane.Release(sideChatPaneID(tabID))
	delete(p.panelTabBindings, tabID)
	if p.closeConfirm != nil && p.closeConfirm.PanelTabID == tabID {
		p.closeConfirm = nil
		p.notifyDomains(kit.DomainOverlays)
	}
}

// PanelConsumesEscape 在关标签确认框打开或子会话输入框聚焦时优先消费 Escape。
func (p *Plugin) PanelConsumesEscape(tabID int, kind string) bool {
	if kind != sidechatdomain.PanelKind {
		return false
	}
	if p.closeConfirm != nil {
		return true
	}
	if cp := p.childPane.Lookup(sideChatPaneID(tabID)); cp != nil && cp.Composer.InputHandle != (ui.Element{}) && ui.Untrack(cp.Composer.InputHandle.Focused) {
		return true
	}
	return false
}

// BuildPanelBody 渲染单个顶层侧边聊天面板标签的正文：直接承载居中 PanelEmpty 空态、消息流、轻量化 TaskStrip 与子会话输入框（无嵌套次级标签栏）。
func (p *Plugin) BuildPanelBody(m locales.Messages, req stateplugins.PanelBodyReq) {
	if !p.enabled.Load() || p.app == nil {
		return
	}
	r := theme.Reader()
	_ = p.mountUISignal()
	tr := msgFor(m)
	paneID := sideChatPaneID(req.TabID)
	parentID := p.resolveTopParentID(req.SessionID)
	if parentID == "" {
		p.childPane.Release(paneID)
		return
	}

	_, sideID := p.ensureBindingForPanelTab(req.TabID, parentID)
	if req.Shown && sideID != "" {
		delete(p.unreadSideIDs, sideID)
	}

	claimVisible := req.Shown || req.Popout
	root := ui.Column().Key(fmt.Sprintf("sidechat-body-%d", req.TabID)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })), s.Overflow(s.Clip),
	)
	root.Children(func() {
		if sideID == "" {
			p.childPane.Release(paneID)
			return
		}
		p.ensureSessionView(sideID)
		p.childPane.Build(p.app, childchat.Options{
			PaneID:         paneID,
			SessionID:      sideID,
			Width:          req.PanelW,
			Popout:         req.Popout,
			Placeholder:    tr.ComposerPlaceholder(),
			ClaimApprovals: claimVisible,
			EmptySlot: func() {
				buildSideChatEmptyState(m)
			},
			AboveComposerSlot: func() {
				p.buildTaskStrip(m, parentID, sideID)
			},
		})
	})
}

// buildSideChatEmptyState 复用 kit.PanelPlaceholder 绘制对齐 Electron PanelEmpty 的居中空态。
func buildSideChatEmptyState(m locales.Messages) {
	tr := msgFor(m)
	kit.PanelPlaceholder(kit.PlaceholderSpec{
		Key:       "sidechat-empty-state",
		Icon:      icons.MessagesSquare,
		IconSize:  30,
		Title:     func() string { return tr.PanelTitle() },
		Subtitle:  func() string { return tr.EmptySubtitle() },
		SubSize:   theme.FontLabel,
		Gap:       theme.Space8,
		PadBottom: 24,
	})
}

func (p *Plugin) buildCloseConfirmDialog(m locales.Messages, st *closeTabConfirmState) {
	if st == nil {
		return
	}
	r := theme.Reader()
	readTr := readSideMessages(currentUIContext(), m)
	tr := ui.Untrack(readTr)
	dontAskSig := ui.NewSignal(st.DontAsk)
	overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
		DialogKey:    "sidechat-close-confirm",
		Title:        tr.CloseConfirmTitle(),
		Detail:       tr.CloseConfirmDetail(),
		Icon:         icons.Trash2,
		Width:        380,
		CancelKey:    "sidechat-close-cancel",
		CancelLabel:  func() string { return tr.Cancel() },
		ConfirmKey:   "sidechat-close-ok",
		ConfirmLabel: tr.CloseAndDelete(),
		ConfirmTone:  overlay.DialogToneDanger,
		Body: func() {
			toggleDontAsk := func(next bool) {
				dontAskSig.Set(next)
				if p.closeConfirm == st {
					st.DontAsk = next
				}
			}
			ui.Row().Key("sidechat-close-dontask-row").Style(
				s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Padding(theme.Space4, 0, 0, 0),
			).Children(func() {
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        "sidechat-close-dontask-lbl",
					Label:      func() string { return readTr().CloseConfirmDontAsk() },
					Tone:       primitive.ToneBare,
					Align:      s.Center,
					ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
					OnClick:    func() { toggleDontAsk(!dontAskSig.Peek()) },
					Children: func(_ primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill)).Children(func() {
							ui.Text(func() string { return readTr().CloseConfirmDontAsk() }).Style(
								s.FontSize(theme.FontSmall),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
							)
						})
					},
				})
				sw := form.Switch("sidechat-close-dontask-sw", tr.CloseConfirmDontAsk()+" switch", dontAskSig, toggleDontAsk)
				sw.Label(func() string { return readTr().CloseConfirmDontAsk() + " switch" })
			})
		},
		OnCancel: func() {
			p.closeConfirm = nil
			p.notifyDomains(kit.DomainOverlays)
		},
		OnConfirm: func() {
			cur := p.closeConfirm
			p.closeConfirm = nil
			if cur != nil && cur.DontAsk {
				f := false
				p.prefs.ConfirmCloseTab = &f
				p.savePrefs()
			}
			if cur != nil {
				p.closeBoundSideTab(cur.PanelTabID, cur.BindingTabID, cur.SideID)
				if cur.ConfirmClose != nil {
					cur.ConfirmClose()
				}
			}
			p.notifyDomains(kit.DomainOverlays, kit.DomainPanel, kit.DomainLayout)
		},
	})
}
