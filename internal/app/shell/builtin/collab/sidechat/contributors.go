// contributors.go 实现 CommandContributor（⌥⌘S / Cmd+K / /btw）、SlashCommandExecutor、SelectionActionContributor、QueueActionContributor 与 SettingsContributor。
package sidechat

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	sidechatdomain "plume/internal/plugin/builtin/collab/sidechat"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// --- CommandContributor & SlashCommandExecutor ---

// CmdKEntries 向 Cmd+K 命令面板注册侧边聊天开关与新开标签命令（无主会话时不列出）。
func (p *Plugin) CmdKEntries(sessionID string, m locales.Messages) []stateplugins.PluginCmdKEntry {
	if !p.enabled.Load() || p.resolveTopParentID(sessionID) == "" {
		return nil
	}
	tr := msgFromLocale(m)
	return []stateplugins.PluginCmdKEntry{
		{
			ID:       "sidechat-toggle",
			Group:    m.CmdKGroupAction(),
			Title:    tr.CmdToggleTitle(),
			Subtitle: sideChatShortcutLabel(),
			Keywords: []string{"side", "side chat", "btw", "侧边", "侧边聊天", "旁路"},
			Icon:     icons.MessagesSquare,
			Run: func() {
				p.ToggleSideChatPanel(sessionID)
			},
		},
		{
			ID:       "sidechat-new-tab",
			Group:    m.CmdKGroupAction(),
			Title:    tr.CmdNewTabTitle(),
			Keywords: []string{"side", "side chat", "new tab", "侧边聊天", "新建标签"},
			Icon:     icons.Plus,
			Run: func() {
				tab, _, err := p.openNewSidePanelTab(sessionID, tr)
				if err != nil {
					p.notifyErrorToast(err.Error())
					return
				}
				if tab != nil {
					p.childPane.FocusComposer(sideChatPaneID(tab.Id))
				}
			},
		},
	}
}

// SlashCommands 注册 /btw [问题] 斜杠命令。
func (p *Plugin) SlashCommands(m locales.Messages) []commands.Entry {
	if !p.enabled.Load() {
		return nil
	}
	tr := msgFromLocale(m)
	return []commands.Entry{{
		Name:         "btw",
		Description:  tr.SlashBtwDesc(),
		ArgumentHint: tr.SlashBtwArgHint(),
		Source:       sidechatdomain.PluginID,
	}}
}

// HandleGlobalShortcut 挂载声明式 ⌥⌘S 全局快捷键开关侧边聊天面板（新对话无会话且未开已有标签时不响应）。
func (p *Plugin) HandleGlobalShortcut(activeSessionID string) bool {
	if !p.enabled.Load() || currentUIContext() == nil {
		return false
	}
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyS, func() {
		if !p.enabled.Load() {
			return
		}
		sid := strings.TrimSpace(activeSessionID)
		if p.app != nil {
			if cur := strings.TrimSpace(p.app.ActiveSessionID()); cur != "" {
				sid = cur
			}
		}
		kind := state.PanelTabKind(sidechatdomain.PanelKind)
		if p.resolveTopParentID(sid) == "" && (p.app == nil || p.app.FindPanelTabByKind(kind) == nil) {
			return
		}
		p.ToggleSideChatPanel(sid)
	})
	return false
}

// ExecuteSlashCommand 拦截并执行 /btw [问题]：不打断主会话；带问题时另开顶层侧边聊天标签立即发问，不带参数时打开/聚焦面板。
func (p *Plugin) ExecuteSlashCommand(sessionID, name, args string) bool {
	if !p.enabled.Load() || !strings.EqualFold(strings.TrimSpace(name), "btw") {
		return false
	}
	pid := p.resolveTopParentID(sessionID)
	if pid == "" {
		return false
	}
	tr := msgFromLocale(locales.Messages{})
	question := strings.TrimSpace(args)
	if question == "" {
		if _, _, err := p.activateSidePanelTab(pid, true, true, tr); err != nil {
			p.notifyErrorToast(err.Error())
		}
		return true
	}
	_, sideID, err := p.openNewSidePanelTab(pid, tr)
	if err != nil {
		p.notifyErrorToast(err.Error())
		return true
	}
	if sideID == "" {
		return true
	}
	p.sendToSessionView(sideID, question, nil, nil)
	return true
}

// --- SelectionActionContributor ---

// SelectionActions 在主转录划选悬浮条追加「在侧边聊天中提问」，复用当前可见标签或新开标签并带引文。
func (p *Plugin) SelectionActions(req stateplugins.SelectionActionReq, m locales.Messages) []stateplugins.SelectionActionItem {
	if !p.enabled.Load() || req.IsChild || strings.TrimSpace(req.SelectedText) == "" {
		return nil
	}
	tr := msgFromLocale(m)
	return []stateplugins.SelectionActionItem{{
		Key:     "ask-side-chat",
		Label:   tr.SelectionAskLabel(),
		Tooltip: tr.SelectionAskLabel(),
		Icon:    icons.MessagesSquare,
		OnClick: func() {
			p.AskSelectionInSideChat(req.SessionID, req.SelectedText, req.FromLabel)
		},
	}}
}

// AskSelectionInSideChat 将主转录划选文字作为引用签填入侧边聊天（复用当前可见标签，否则新开标签）并聚焦输入。
func (p *Plugin) AskSelectionInSideChat(sessionID, selectedText, fromLabel string) {
	pid := p.resolveTopParentID(sessionID)
	quoteText := strings.TrimSpace(selectedText)
	if !p.enabled.Load() || pid == "" || quoteText == "" {
		return
	}
	if r := []rune(quoteText); len(r) > 600 {
		quoteText = string(r[:600]) + "…"
	}
	if fromLabel != "user" {
		fromLabel = "assistant"
	}

	reuse := p.isSideChatPanelShowing()
	tr := msgFor(locales.Messages{})
	tab, sideID, err := p.activateSidePanelTab(pid, true, reuse, tr)
	if err != nil || sideID == "" || tab == nil {
		return
	}
	paneID := sideChatPaneID(tab.Id)
	cp := p.childPane.Pane(paneID)
	if cp != nil {
		cp.SessionID = sideID
		cp.Composer.NextQuoteID++
		cp.Composer.Quotes = append(cp.Composer.Quotes, state.DraftQuote{
			Id:            fmt.Sprintf("scq-%d", cp.Composer.NextQuoteID),
			Text:          quoteText,
			From:          fromLabel,
			PendingInsert: true,
		})
		if cp.Composer.InputHandle != (ui.Element{}) {
			cp.Composer.InputHandle.Focus()
		}
		p.notifyDomains(kit.DomainPanel, kit.DomainComposer)
	}
}

// --- QueueActionContributor ---

// QueueActions 在主会话排队消息条操作栏注入「在侧边聊天中打开」，转移消息与附件到最早标签。
func (p *Plugin) QueueActions(req stateplugins.QueueActionReq, m locales.Messages) []stateplugins.QueueActionItem {
	if !p.enabled.Load() || req.IsChild || strings.TrimSpace(req.ItemID) == "" {
		return nil
	}
	tr := msgFromLocale(m)
	return []stateplugins.QueueActionItem{{
		Key:   "open-in-side-chat",
		Label: tr.QueueOpenLabel(),
		Icon:  icons.MessagesSquare,
		OnClick: func() {
			p.TransferQueueItemToSideChat(req.SessionID, req.ItemID)
		},
	}}
}

// TransferQueueItemToSideChat 将主会话排队条的消息正文及全部附件转移到最早打开的侧边聊天标签（无则新建）。
func (p *Plugin) TransferQueueItemToSideChat(parentSessionID, itemID string) bool {
	if !p.enabled.Load() || p.app == nil {
		return false
	}
	pid := p.resolveTopParentID(parentSessionID)
	if pid == "" || strings.TrimSpace(itemID) == "" {
		return false
	}

	var picked *session.QueueItem
	var srcView *state.SessionView
	fromStoreOnly := false
	if v := p.app.Views[pid]; v != nil {
		for _, it := range v.Queue {
			if it.ID == itemID {
				cp := it
				picked = &cp
				srcView = v
				break
			}
		}
	}
	if picked == nil && p.app.RT.Data.Store != nil {
		if items, err := p.app.RT.Data.Store.ListQueue(context.Background(), pid); err == nil {
			for _, it := range items {
				if it.ID == itemID {
					cp := it
					picked = &cp
					fromStoreOnly = true
					break
				}
			}
		}
	}
	if picked == nil {
		return false
	}

	tr := msgFor(locales.Messages{})
	tab, targetSideID, err := p.activateSidePanelTab(pid, false, true, tr)
	if err != nil || targetSideID == "" {
		if err != nil {
			p.notifyErrorToast(err.Error())
		}
		return false
	}

	atts := queueItemToPendingAttachments(*picked)
	text := strings.TrimSpace(picked.DisplayText)
	if text == "" {
		text = picked.Text
	}
	if !p.sendToSessionView(targetSideID, text, atts, nil) {
		return false
	}
	// 仅在目标侧聊确认受理后再移除源队列项，防止目标侧聊拒发（如外部引擎已卸载）时永久丢消息。
	if srcView != nil {
		if p.shellHost.RemoveQueueItem != nil {
			p.shellHost.RemoveQueueItem(srcView, itemID)
		} else {
			for i, it := range srcView.Queue {
				if it.ID == itemID {
					srcView.Queue = append(srcView.Queue[:i], srcView.Queue[i+1:]...)
					srcView.QueueOpGen++
					break
				}
			}
		}
	} else if fromStoreOnly && p.app.RT.Data.Store != nil {
		_ = p.app.RT.Data.Store.RemoveQueueItem(context.Background(), pid, itemID)
	}
	if tab != nil {
		p.childPane.FocusComposer(sideChatPaneID(tab.Id))
	}
	p.notifyDomains(kit.DomainPanel, kit.DomainChat)
	return true
}

func queueItemToPendingAttachments(item session.QueueItem) []state.PendingAttachment {
	var out []state.PendingAttachment
	for idx, img := range item.Attachments {
		if img.Type != "image" {
			continue
		}
		name := strings.TrimSpace(img.Name)
		if name == "" && img.SourcePath != "" {
			name = filepath.Base(img.SourcePath)
		}
		out = append(out, state.PendingAttachment{
			Id:         fmt.Sprintf("qimg-%d", idx+1),
			Name:       name,
			Label:      img.Label,
			Kind:       kit.AttachmentKindImage,
			IsImage:    true,
			MediaType:  img.MediaType,
			MediaPath:  img.Path,
			SourcePath: img.SourcePath,
		})
	}
	for idx, ref := range item.FileRefs {
		out = append(out, state.PendingAttachment{
			Id:         fmt.Sprintf("qfile-%d", idx+1),
			Name:       ref.Name,
			Label:      ref.Label,
			Kind:       kit.AttachmentKind(ref.Kind),
			MediaType:  ref.MediaType,
			SourcePath: ref.Path,
			Truncated:  ref.Truncated,
			TotalChars: ref.TotalChars,
			Bodiless:   ref.Bodiless,
			ImageOnly:  ref.ImageOnly,
		})
	}
	return out
}

// --- SettingsContributor ---

// BuildSettingsBody 在「设置 › 插件 › 侧边聊天」中渲染关标签确认开关与快捷入口说明。
func (p *Plugin) BuildSettingsBody(m locales.Messages) {
	r := theme.Reader()
	readTr := readSideMessages(currentUIContext(), m)
	confirmSig := ui.NewSignal(p.prefs.confirmCloseEnabled())
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	faintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	ui.Column().Key("sidechat-settings").Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		// 1. 关闭标签前确认开关。
		ui.Row().Key("sidechat-settings-confirm-row").Style(
			s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(func() string { return readTr().SettingsConfirmCloseLabel() }).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol),
				)
				ui.Text(func() string { return readTr().SettingsConfirmCloseHint() }).Style(
					s.FontSize(theme.FontLabel), s.TextColor(faintCol),
				)
			})
			sw := form.Switch("sidechat-settings-confirm-sw", ui.Untrack(readTr).SettingsConfirmCloseLabel(), confirmSig, func(on bool) {
				v := on
				p.prefs.ConfirmCloseTab = &v
				p.savePrefs()
			})
			sw.Label(func() string { return readTr().SettingsConfirmCloseLabel() })
		})

		// 2. 快捷键提示。
		ui.Row().Key("sidechat-settings-shortcuts").Style(
			s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10), s.Wrap(true),
			s.Padding(theme.Space8, 0, 0, 0), s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Text(func() string { return readTr().SettingsShortcutsLabel() }).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.TextColor(mutedCol),
			)
			buildKeycapHint(r, func() string { return readTr().SettingsShortcutPanel() }, sideChatShortcutLabel())
			buildKeycapHint(r, func() string { return readTr().SettingsShortcutBtw() }, "/btw")
		})
	})
}

func buildKeycapHint(r ui.Reader[theme.Palette], labelFn func() string, keys string) {
	ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
		ui.Text(labelFn).Style(s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.SingleLine(true))
		ui.Box().Style(
			s.Height(theme.HeightXS), s.Padding(0, theme.Space6), s.BorderWidth(1),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RXS), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			ui.Text(keys).Style(
				s.Font("monospace"), s.FontSize(theme.FontMicro),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })), s.SingleLine(true),
			)
		})
	})
}
