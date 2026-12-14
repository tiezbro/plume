// commands_actions.go 实现侧边聊天命令列表（/side、/btw 及命令面板开关/新建标签命令）与选中引用/排队移交快捷入口动作。
package sidechat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func (s *sideChatService) hasActiveSessionLocked() bool {
	if strings.TrimSpace(s.activeParentID) != "" {
		return true
	}
	for _, p := range s.mountedPanels {
		if strings.TrimSpace(p.ParentSessionID) != "" {
			return true
		}
	}
	return false
}

func (s *sideChatService) handleCommandList(_ context.Context, host *pluginsdk.Host) ([]pluginapi.CommandDecl, error) {
	txt := textsForLocale(s.currentLocale(host))
	out := []pluginapi.CommandDecl{
		{
			Name:        SlashCommandSide,
			Prefix:      "/",
			Title:       txt.panelTitle,
			Description: txt.slashSideDesc,
			Usage:       "/side [question]",
		},
		{
			Name:        SlashCommandBtw,
			Prefix:      "/",
			Title:       txt.panelTitle,
			Description: txt.slashSideDesc,
			Usage:       "/btw [question]",
		},
	}
	s.mu.Lock()
	hasActive := s.hasActiveSessionLocked()
	s.mu.Unlock()
	if hasActive {
		out = append(out,
			pluginapi.CommandDecl{
				Name:        CommandToggleSideChat,
				Prefix:      "/",
				Title:       txt.cmdToggleTitle,
				Description: txt.cmdToggleDesc,
			},
			pluginapi.CommandDecl{
				Name:        CommandNewSideChatTab,
				Prefix:      "/",
				Title:       txt.cmdNewTabTitle,
				Description: txt.cmdNewTabDesc,
			},
		)
	}
	return out, nil
}

func (s *sideChatService) handleToggleCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	h := s.resolveHost(host)
	parentID := s.resolveTopParentID(ctx, h, req.SessionID)
	if parentID == "" {
		return pluginapi.CommandExecResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "side-chat command requires an active session")
	}

	if s.hasMountedPanelForParent(parentID) {
		if h != nil {
			_ = h.HostAction(ctx, uischema.HostAction{
				Kind:    uischema.HostActionClosePanel,
				Target:  PanelSlotID,
				Payload: map[string]any{"parentSessionId": parentID, "toggle": true},
			})
		}
		data, _ := json.Marshal(map[string]any{
			"action":          "collapse",
			"parentSessionId": parentID,
		})
		return pluginapi.CommandExecResponse{Handled: true, Data: data}, nil
	}

	tab, err := s.activateOrCreateTab(ctx, h, activateTabOpts{
		parentID:     parentID,
		allowReuse:   true,
		preferActive: true,
	})
	if err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	s.bindTabToMountedPanel("", tab, false)
	_ = s.publishPanelsForParent(ctx, h, parentID)
	_ = s.publishStartPaneForParent(ctx, h, parentID)

	data, _ := json.Marshal(map[string]any{
		"parentSessionId": parentID,
		"tabId":           tab.TabID,
		"sideSessionId":   tab.SideID,
		"sessionId":       tab.SideID,
		"panelSlotId":     PanelSlotID,
	})
	return pluginapi.CommandExecResponse{Handled: true, Data: data}, nil
}

func (s *sideChatService) handleNewTabCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	h := s.resolveHost(host)
	parentID := s.resolveTopParentID(ctx, h, req.SessionID)
	if parentID == "" {
		return pluginapi.CommandExecResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "side-chat command requires an active session")
	}
	tab, err := s.activateOrCreateTab(ctx, h, activateTabOpts{
		parentID:   parentID,
		allowReuse: false,
	})
	if err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	s.bindTabToMountedPanel("", tab, false)
	_ = s.publishPanelsForParent(ctx, h, parentID)
	_ = s.publishStartPaneForParent(ctx, h, parentID)

	data, _ := json.Marshal(map[string]any{
		"parentSessionId": parentID,
		"tabId":           tab.TabID,
		"sideSessionId":   tab.SideID,
		"sessionId":       tab.SideID,
		"panelSlotId":     PanelSlotID,
		"focusComposer":   true,
	})
	return pluginapi.CommandExecResponse{Handled: true, Data: data}, nil
}

func (s *sideChatService) handleSlashCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	h := s.resolveHost(host)
	parentID := s.resolveTopParentID(ctx, h, req.SessionID)
	if parentID == "" {
		return pluginapi.CommandExecResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "side-chat command requires an active session")
	}

	question := strings.TrimSpace(req.Args)
	var (
		tab tabBinding
		err error
	)
	if question == "" {
		tab, err = s.activateOrCreateTab(ctx, h, activateTabOpts{
			parentID:     parentID,
			allowReuse:   true,
			preferActive: true,
		})
	} else {
		// 若当前父会话已有尚无消息的空白侧聊标签（如刚展开侧聊面板自动建好的空会话），直接复用并发送问题，避免遗留孤立空标签。
		var reusedEmpty tabBinding
		s.mu.Lock()
		if cand, ok := s.bindings.activeTab(parentID); ok && cand.SideID != "" {
			reusedEmpty = cand
		}
		s.mu.Unlock()
		if reusedEmpty.SideID != "" && !s.sideSessionHasMessages(ctx, h, reusedEmpty.SideID) {
			if _, startErr := h.Subsessions().Start(ctx, pluginapi.SubsessionStartRequest{
				SessionID: reusedEmpty.SideID,
				Prompt:    question,
			}); startErr != nil {
				return pluginapi.CommandExecResponse{}, startErr
			}
			tab = reusedEmpty
		} else {
			tab, err = s.activateOrCreateTab(ctx, h, activateTabOpts{
				parentID:      parentID,
				allowReuse:    false,
				initialPrompt: question,
			})
		}
	}
	if err != nil {
		return pluginapi.CommandExecResponse{}, err
	}

	s.bindTabToMountedPanel("", tab, false)
	_ = s.publishPanelsForParent(ctx, h, parentID)
	_ = s.publishStartPaneForParent(ctx, h, parentID)

	data, _ := json.Marshal(map[string]any{
		"parentSessionId": parentID,
		"tabId":           tab.TabID,
		"sideSessionId":   tab.SideID,
		"sessionId":       tab.SideID,
		"panelSlotId":     PanelSlotID,
	})
	txt := textsForLocale(s.currentLocale(h))
	output := fmt.Sprintf("%s (%s)", txt.panelTitle, tab.SideID)
	if question != "" {
		output = fmt.Sprintf("%s: %s", txt.panelTitle, truncateRunes(question, 80))
	}
	return pluginapi.CommandExecResponse{
		Handled: true,
		Output:  output,
		Data:    data,
	}, nil
}

func (s *sideChatService) hasMountedPanelForParent(parentID string) bool {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.mountedPanels {
		if p.ParentSessionID == pid {
			return true
		}
	}
	return false
}

func normalizeQuoteFromLabel(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "user") {
		return "user"
	}
	return "assistant"
}

func clipQuoteRunes(raw string) string {
	r := []rune(raw)
	if len(r) <= maxQuoteRunes {
		return raw
	}
	return string(r[:maxQuoteRunes]) + "…"
}

func (s *sideChatService) execQuoteAction(ctx context.Context, inv uiInvocation, host *pluginsdk.Host) (any, error) {
	rawText, _, err := readStringValue(inv.values, "text", "selectedText", "quote")
	if err != nil {
		return nil, err
	}
	quote := strings.TrimSpace(rawText)
	if quote == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "quote action requires non-empty selected text")
	}
	quote = clipQuoteRunes(quote)
	rawFrom, _, _ := readStringValue(inv.values, "fromLabel", "from", "role")
	fromLabel := normalizeQuoteFromLabel(rawFrom)
	autoSend, _, _ := readBoolValue(inv.values, "autoSend")

	parentID := s.resolveTopParentID(ctx, host, inv.sessionID)
	if parentID == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "quote action requires an active parent session")
	}

	// 对齐 c9e681b7 AskSelectionInSideChat：面板已展开时复用当前活跃标签，未展开时新开独立标签。
	panelOpen := s.hasMountedPanelForParent(parentID)
	tab, err := s.activateOrCreateTab(ctx, host, activateTabOpts{
		parentID:     parentID,
		allowReuse:   panelOpen,
		preferActive: true,
	})
	if err != nil {
		return nil, err
	}

	pq := pendingQuote{
		QuoteID:   newRandomID("scq"),
		SessionID: tab.SideID,
		Quote:     quote,
		FromLabel: fromLabel,
	}
	if autoSend {
		if _, err := sendToSession(ctx, host, tab.SideID, quote); err != nil {
			return nil, err
		}
		s.bindTabToMountedPanel("", tab, false)
	} else {
		s.bindTabToMountedPanel("", tab, false)
		delivered := s.deliverStructuredQuote(ctx, host, tab.SideID, pq)
		if !delivered {
			s.mu.Lock()
			s.pendingQuotes[tab.SideID] = append(s.pendingQuotes[tab.SideID], pq)
			s.mu.Unlock()
		}
	}

	_ = s.publishPanelsForParent(ctx, host, parentID)
	_ = s.publishStartPaneForParent(ctx, host, parentID)
	if inv.gestureToken != "" && host != nil {
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind:   uischema.HostActionOpenPanel,
			Target: PanelSlotID,
			Payload: map[string]any{
				"parentSessionId": parentID,
				"sideSessionId":   tab.SideID,
				"sessionId":       tab.SideID,
				"tabId":           tab.TabID,
			},
			GestureToken: inv.gestureToken,
		})
	}
	return map[string]any{
		"ok":              true,
		"parentSessionId": parentID,
		"tabId":           tab.TabID,
		"sessionId":       tab.SideID,
		"quoteId":         pq.QuoteID,
		"quote":           quote,
		"fromLabel":       fromLabel,
		"panelSlotId":     PanelSlotID,
	}, nil
}

func (s *sideChatService) execQueueAction(ctx context.Context, inv uiInvocation, host *pluginsdk.Host) (any, error) {
	parentID := s.resolveTopParentID(ctx, host, inv.sessionID)
	if parentID == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "queue action requires an active parent session")
	}
	itemID, _, _ := readStringValue(inv.values, "itemId", "queueItemId", "id")
	text, _, _ := readStringValue(inv.values, "text", "displayText")
	itemID = strings.TrimSpace(itemID)
	text = strings.TrimSpace(text)

	if text == "" && itemID != "" && host != nil {
		if listResp, err := host.ParentQueue().List(ctx, pluginapi.ParentEnqueueListRequest{
			ParentSessionID: parentID,
			SessionID:       parentID,
		}); err == nil {
			for _, it := range listResp.Items {
				if it.QueueItemID == itemID {
					text = firstNonEmpty(it.DisplayText, it.Text)
					break
				}
			}
		}
	}
	if text == "" && itemID == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "queue action requires queue itemId or non-empty text")
	}

	// 对齐旧版语义：排队条转侧聊优先复用最早打开的侧聊标签，无标签时新建。
	tab, err := s.activateOrCreateTab(ctx, host, activateTabOpts{
		parentID:     parentID,
		allowReuse:   true,
		preferActive: false,
	})
	if err != nil {
		return nil, err
	}

	removed := 0
	if itemID != "" && host != nil {
		// 经合法 DeliverMode="send" + Origin="transfer_to_child" 委托宿主原子取出含图片/文件引用的完整队列项，
		// 仅确认目标侧聊受理后再删除源队列项；纯附件空文本时用 itemID 占位通过 SDK 非空校验。
		_, transferErr := host.ParentQueue().Send(ctx, pluginapi.ParentEnqueueRequest{
			ParentSessionID: parentID,
			SessionID:       parentID,
			ChildID:         tab.SideID,
			TaskID:          itemID,
			Origin:          parentOriginTransferToChild,
			Text:            firstNonEmpty(text, itemID),
			DisplayText:     text,
			DeliverMode:     pluginapi.ParentDeliverModeSend,
		})
		switch {
		case transferErr == nil:
			removed = 1
		case pluginErrorCode(transferErr) == pluginapi.CodeUnsupported && text != "":
			// 纯后端无 UI 宿主测试回退：先发送至目标侧聊，成功后再清理源队列项。
			if _, sErr := sendToSession(ctx, host, tab.SideID, text); sErr != nil {
				return nil, sErr
			}
			clearResp, cErr := host.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
				ParentSessionID: parentID,
				SessionID:       parentID,
				QueueItemID:     itemID,
			})
			if cErr != nil {
				return nil, cErr
			}
			removed = clearResp.Cleared
		default:
			return nil, transferErr
		}
	} else {
		if _, err := sendToSession(ctx, host, tab.SideID, text); err != nil {
			return nil, err
		}
	}

	s.bindTabToMountedPanel("", tab, false)
	_ = s.publishPanelsForParent(ctx, host, parentID)
	_ = s.publishStartPaneForParent(ctx, host, parentID)
	if inv.gestureToken != "" && host != nil {
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind:   uischema.HostActionOpenPanel,
			Target: PanelSlotID,
			Payload: map[string]any{
				"parentSessionId": parentID,
				"sideSessionId":   tab.SideID,
				"sessionId":       tab.SideID,
				"tabId":           tab.TabID,
			},
			GestureToken: inv.gestureToken,
		})
	}
	return map[string]any{
		"ok":              true,
		"parentSessionId": parentID,
		"tabId":           tab.TabID,
		"sessionId":       tab.SideID,
		"removedItemId":   itemID,
		"cleared":         removed,
	}, nil
}
