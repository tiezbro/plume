// lifecycle.go 处理会话生命周期事件（打开/关闭/归档/删除/回合结束）及原生槽位文档发布、清空与 Toast 通知管线。
package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func (s *worktreeService) handleHookEvent(ctx context.Context, ev pluginapi.HookEvent) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	return s.handleLifecycleEvent(ctx, string(ev.Name), ev.SessionID, ev.Payload)
}

func (s *worktreeService) handleSessionEvent(ctx context.Context, ev pluginapi.SessionEventBody) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	return s.handleLifecycleEvent(ctx, ev.Event, ev.SessionID, ev.Payload)
}

func (s *worktreeService) handleLifecycleEvent(ctx context.Context, eventName, sessionID string, payload json.RawMessage) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	h := s.resolveHost(nil)

	switch eventName {
	case string(pluginapi.EventSessionOpened):
		s.mu.Lock()
		s.activeSessionID = sid
		noteMounted := s.deleteNoteMounted[sid]
		s.mu.Unlock()
		return s.refreshAndPublishSession(ctx, h, sid, sessionRefreshOpts{refresh: true, publishDeleteNote: noteMounted})

	case string(pluginapi.EventTurnFinished):
		s.mu.Lock()
		noteMounted := s.deleteNoteMounted[sid]
		s.mu.Unlock()
		return s.refreshAndPublishSession(ctx, h, sid, sessionRefreshOpts{refresh: true, publishDeleteNote: noteMounted})

	case string(pluginapi.EventSessionArchived):
		return s.handleArchivedEvent(ctx, h, sid, payload)

	case string(pluginapi.EventSessionClosed):
		return s.handleClosedEvent(ctx, h, sid)

	case string(pluginapi.EventSessionDeleted):
		return s.handleDeletedEvent(ctx, h, sid)

	default:
		return nil
	}
}

func (s *worktreeService) handleArchivedEvent(ctx context.Context, h *pluginsdk.Host, sid string, payload json.RawMessage) error {
	archived := true
	var p struct {
		Archived *bool `json:"archived,omitempty"`
	}
	if len(bytes.TrimSpace(payload)) > 0 {
		// 载荷不可解析时保守按归档处理，避免残留过期状态。
		_ = json.Unmarshal(payload, &p)
	}
	if p.Archived != nil {
		archived = *p.Archived
	}
	s.mu.Lock()
	noteMounted := s.deleteNoteMounted[sid]
	s.mu.Unlock()
	if err := s.refreshAndPublishSession(ctx, h, sid, sessionRefreshOpts{
		refresh:           true,
		publishDeleteNote: noteMounted && !archived,
	}); err != nil {
		return err
	}
	if archived && noteMounted {
		_ = s.clearSessionDeleteNote(ctx, h, sid)
	}
	if h != nil {
		if listResp, err := h.Worktree().List(ctx, pluginapi.WorktreeListRequest{Refresh: false}); err == nil {
			s.applyListSnapshot(listResp, false)
			_ = s.publishSettings(ctx, h)
		}
	}
	return nil
}

func (s *worktreeService) handleClosedEvent(ctx context.Context, h *pluginsdk.Host, sid string) error {
	s.mu.Lock()
	wasChip := s.publishedChips[sid]
	wasNote := s.deleteNoteMounted[sid]
	delete(s.publishedChips, sid)
	delete(s.deleteNoteMounted, sid)
	delete(s.statuses, sid)
	if s.activeSessionID == sid {
		s.activeSessionID = ""
	}
	s.mu.Unlock()
	if wasChip {
		_ = s.clearSessionChip(ctx, h, sid)
	}
	if wasNote {
		_ = s.clearSessionDeleteNote(ctx, h, sid)
	}
	return nil
}

func (s *worktreeService) handleDeletedEvent(ctx context.Context, h *pluginsdk.Host, sid string) error {
	s.mu.Lock()
	wasNote := s.deleteNoteMounted[sid]
	delete(s.publishedChips, sid)
	delete(s.deleteNoteMounted, sid)
	delete(s.statuses, sid)
	if s.activeSessionID == sid {
		s.activeSessionID = ""
	}
	s.items = removeManagedItemBySession(s.items, sid)
	s.mu.Unlock()

	// 会话删除时无论本地是否缓存过芯片都显式发送 Disabled=true 清空，保证宿主 uibatch 零残留。
	if err := s.clearSessionChip(ctx, h, sid); err != nil {
		return err
	}
	if wasNote {
		_ = s.clearSessionDeleteNote(ctx, h, sid)
	}
	if h != nil {
		if listResp, err := h.Worktree().List(ctx, pluginapi.WorktreeListRequest{Refresh: false}); err == nil {
			s.applyListSnapshot(listResp, false)
		}
	}
	return s.publishSettings(ctx, h)
}

func removeManagedItemBySession(items []pluginapi.WorktreeManagedItem, sid string) []pluginapi.WorktreeManagedItem {
	if len(items) == 0 {
		return items
	}
	out := make([]pluginapi.WorktreeManagedItem, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.SessionID) != sid {
			out = append(out, it)
		}
	}
	return out
}

func (s *worktreeService) resolveTargetSession(explicit string) string {
	if sid := strings.TrimSpace(explicit); sid != "" {
		return sid
	}
	s.mu.Lock()
	sid := s.activeSessionID
	s.mu.Unlock()
	return strings.TrimSpace(sid)
}

type sessionRefreshOpts struct {
	refresh           bool
	publishDeleteNote bool
}

func (s *worktreeService) refreshAndPublishSession(
	ctx context.Context,
	host *pluginsdk.Host,
	sid string,
	opts sessionRefreshOpts,
) error {
	if host == nil || strings.TrimSpace(sid) == "" {
		return nil
	}
	st, err := host.Worktree().Status(ctx, pluginapi.WorktreeStatusRequest{
		SessionID: sid,
		Refresh:   opts.refresh,
	})
	if err != nil {
		var perr *pluginapi.Error
		if errors.As(err, &perr) && perr.Code == pluginapi.CodeNotFound {
			s.mu.Lock()
			delete(s.statuses, sid)
			delete(s.publishedChips, sid)
			s.mu.Unlock()
			if clearErr := s.clearSessionChip(ctx, host, sid); clearErr != nil {
				return clearErr
			}
			if opts.publishDeleteNote {
				return s.clearSessionDeleteNote(ctx, host, sid)
			}
			return nil
		}
		return err
	}
	if strings.TrimSpace(st.SessionID) == "" {
		st.SessionID = sid
	}

	s.mu.Lock()
	s.statuses[sid] = st
	if strings.TrimSpace(st.ProjectID) != "" {
		s.projectPicks[st.ProjectID] = st.ProjectPicked
	}
	s.mu.Unlock()

	if err := s.publishSessionChipFromCache(ctx, host, sid); err != nil {
		return err
	}
	if opts.publishDeleteNote {
		return s.publishSessionDeleteNoteFromCache(ctx, host, sid)
	}
	return nil
}

func (s *worktreeService) publishSettings(ctx context.Context, host *pluginsdk.Host) error {
	h := s.resolveHost(host)
	if h == nil {
		return nil
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	loc := s.locale
	cfg := s.config
	resolvedRoot := s.resolvedRoot
	items := append([]pluginapi.WorktreeManagedItem(nil), s.items...)
	page := s.settingsPage
	s.mu.Unlock()

	built, err := buildSettingsDocument(loc, cfg, resolvedRoot, items, page)
	if err != nil {
		return err
	}

	s.mu.Lock()
	s.settingsPage = built.page
	s.pageBindings = built.bindings
	s.mu.Unlock()

	return s.publishRawLocked(ctx, h, SettingsSlotID, SettingsSlotID, built.raw)
}

func (s *worktreeService) publishSessionChipFromCache(ctx context.Context, host *pluginsdk.Host, sid string) error {
	h := s.resolveHost(host)
	surfaceID, ok := sessionScopedSurfaceID(sid, ComposerChipSlotID)
	if h == nil || !ok {
		return nil
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	loc := s.locale
	st, exists := s.statuses[sid]
	s.mu.Unlock()

	var doc uischema.Document
	if !exists {
		doc = buildClearedComposerChipDocument(loc)
	} else {
		doc = buildComposerChipDocument(loc, st)
	}

	if err := s.publishDocLocked(ctx, h, surfaceID, ComposerChipSlotID, doc); err != nil {
		return err
	}

	s.mu.Lock()
	if doc.Disabled && len(doc.Nodes) == 0 {
		delete(s.publishedChips, sid)
	} else {
		s.publishedChips[sid] = true
	}
	s.mu.Unlock()
	return nil
}

func (s *worktreeService) clearSessionChip(ctx context.Context, host *pluginsdk.Host, sid string) error {
	h := s.resolveHost(host)
	surfaceID, ok := sessionScopedSurfaceID(sid, ComposerChipSlotID)
	if h == nil || !ok {
		return nil
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	doc := buildClearedComposerChipDocument(s.currentLocale(h))
	return s.publishDocLocked(ctx, h, surfaceID, ComposerChipSlotID, doc)
}

func (s *worktreeService) publishSessionDeleteNoteFromCache(ctx context.Context, host *pluginsdk.Host, sid string) error {
	h := s.resolveHost(host)
	surfaceID, ok := sessionScopedSurfaceID(sid, DeleteNoteSlotID)
	if h == nil || !ok {
		return nil
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	loc := s.locale
	st, exists := s.statuses[sid]
	s.mu.Unlock()

	var doc uischema.Document
	if !exists {
		doc = buildClearedDeleteNoteDocument(loc)
	} else {
		doc = buildDeleteNoteDocument(loc, st)
	}
	return s.publishDocLocked(ctx, h, surfaceID, DeleteNoteSlotID, doc)
}

func (s *worktreeService) clearSessionDeleteNote(ctx context.Context, host *pluginsdk.Host, sid string) error {
	h := s.resolveHost(host)
	surfaceID, ok := sessionScopedSurfaceID(sid, DeleteNoteSlotID)
	if h == nil || !ok {
		return nil
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	doc := buildClearedDeleteNoteDocument(s.currentLocale(h))
	return s.publishDocLocked(ctx, h, surfaceID, DeleteNoteSlotID, doc)
}

func (s *worktreeService) publishDocLocked(
	ctx context.Context,
	host *pluginsdk.Host,
	surfaceID, slotID string,
	doc uischema.Document,
) error {
	if err := doc.Validate(); err != nil {
		return err
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(rawDoc) > uischema.MaxDocumentBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui document exceeds 64 KiB limit")
	}
	return s.publishRawLocked(ctx, host, surfaceID, slotID, rawDoc)
}

func (s *worktreeService) publishRawLocked(
	ctx context.Context,
	host *pluginsdk.Host,
	surfaceID, slotID string,
	rawDoc []byte,
) error {
	if host == nil {
		return nil
	}
	s.revs[surfaceID]++
	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		SlotID:    slotID,
		Revision:  s.revs[surfaceID],
		Document:  rawDoc,
	})
}

func (s *worktreeService) notifyHost(ctx context.Context, host *pluginsdk.Host, level, title, body string) error {
	h := s.resolveHost(host)
	if h == nil {
		return nil
	}
	payload := map[string]any{
		"type":  firstNonEmpty(level, "info"),
		"title": sanitizeText(firstNonEmpty(title, textsForLocale(s.currentLocale(h)).pluginName), 256),
	}
	if cleanBody := sanitizeText(body, 512); cleanBody != "" {
		payload["body"] = cleanBody
	}
	return h.HostAction(ctx, uischema.HostAction{
		Kind:    uischema.HostActionNotify,
		Payload: payload,
	})
}
