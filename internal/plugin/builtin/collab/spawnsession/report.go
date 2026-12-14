// report.go 实现 turn.finished 回合完成后的 400 字摘要提取、PeerSessions 回传与自动归档闭环。
package spawnsession

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func (s *spawnService) handleTurnFinished(ctx context.Context, host *pluginsdk.Host, ev pluginapi.HookEvent) error {
	sid := strings.TrimSpace(ev.SessionID)
	if sid == "" {
		return nil
	}

	s.mu.Lock()
	delete(s.turnProposals, sid)
	delete(s.activeTurnID, sid)
	delete(s.turnCauses, sid)
	readOrigin := s.peerReadOrigin[sid]
	delete(s.peerReadOrigin, sid)
	wantArchive := s.pendingArchive[sid]
	delete(s.pendingArchive, sid)
	link, hasLink := s.links[sid]
	s.mu.Unlock()

	if !hasLink && host != nil {
		if recovered, ok := s.recoverSpawnLink(ctx, host, sid); ok {
			link = recovered
			hasLink = true
			s.mu.Lock()
			s.links[sid] = link
			s.mu.Unlock()
		}
	}

	if hasLink && link.AutoArchive {
		wantArchive = true
	}

	var reportErr error
	reportSent := false
	if hasLink && link.ReportBack && ev.Outcome != pluginapi.OutcomeCancelled {
		destID := firstNonEmpty(link.CallIn, link.OriginSessionID)
		if destID != "" && destID != sid && host != nil {
			summary := s.extractTurnReportSummary(ctx, host, sid, ev)
			if !readOrigin {
				readOrigin = extractPeerReadOriginFromPayload(ev.Payload)
			}
			sent, err := s.dispatchReportBack(ctx, host, sid, ev.Outcome, summary, readOrigin)
			if err != nil {
				reportErr = err
			} else {
				reportSent = sent
			}
		}
	}

	nextStatus := "done"
	switch ev.Outcome {
	case pluginapi.OutcomeFailed:
		nextStatus = "failed"
	case pluginapi.OutcomeCancelled:
		nextStatus = "stopped"
	}

	archived := false
	if wantArchive && ev.Outcome == pluginapi.OutcomeCompleted && host != nil {
		if err := s.archiveSession(ctx, host, sid); err == nil {
			archived = true
			nextStatus = "archived"
		}
	}

	if hasLink {
		s.mu.Lock()
		cur := s.links[sid]
		cur.Status = nextStatus
		cur.WaitingApproval = false
		if reportSent {
			cur.LastReportAt = s.now().UnixMilli()
		}
		s.links[sid] = cur
		originID := cur.OriginSessionID
		s.mu.Unlock()

		_ = s.persistState(ctx, host)
		if originID != "" {
			s.refreshSessionSurfaces(ctx, host, originID)
		}
		if !archived {
			s.refreshSessionSurfaces(ctx, host, sid)
		}
		s.refreshLinkMountedCards(ctx, host, sid)
	}
	return reportErr
}

func (s *spawnService) dispatchReportBack(
	ctx context.Context,
	host *pluginsdk.Host,
	sid string,
	outcome pluginapi.HookOutcome,
	summary string,
	peerReadOrigin bool,
) (bool, error) {
	rawReq, err := json.Marshal(map[string]any{
		"sessionId":      sid,
		"outcome":        string(outcome),
		"summary":        summary,
		"peerReadOrigin": peerReadOrigin,
	})
	if err != nil {
		return false, err
	}
	res, err := host.Capability(ctx, pluginapi.CapSessionsSubsession, "report_back", "", sid, rawReq)
	if err != nil {
		var perr *pluginapi.Error
		if errors.As(err, &perr) && perr.Code == pluginapi.CodeUnsupported {
			return false, err
		}
		return false, err
	}
	var out struct {
		OK       bool `json:"ok"`
		Reported bool `json:"reported"`
	}
	if len(bytes.TrimSpace(res.Data)) > 0 {
		if uErr := json.Unmarshal(res.Data, &out); uErr == nil {
			return out.Reported, nil
		}
	}
	return true, nil
}

func extractPeerReadOriginFromPayload(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var p struct {
		PeerReadOrigin bool `json:"peerReadOrigin,omitempty"`
	}
	return json.Unmarshal(trimmed, &p) == nil && p.PeerReadOrigin
}

func (s *spawnService) recoverSpawnLink(ctx context.Context, host *pluginsdk.Host, sid string) (SpawnLink, bool) {
	if meta, err := s.fetchSessionMeta(ctx, host, sid); err == nil && meta.OriginID != "" && meta.ReportBack {
		return SpawnLink{
			ChildSessionID:  sid,
			OriginSessionID: meta.OriginID,
			CallIn:          meta.CallIn,
			Name:            firstNonEmpty(meta.SpawnName, DeriveSpawnName("", meta.Title)),
			Title:           firstNonEmpty(meta.Title, sid),
			ReportBack:      meta.ReportBack,
			AutoArchive:     meta.AutoArchive,
			CreatedAt:       meta.CreatedAt,
			Status:          "running",
		}, true
	}
	if resp, err := scopedRun(host, sid).PeerSessions().List(ctx, pluginapi.PeerListRequest{Linked: true}); err == nil {
		self := resp.Self
		if strings.TrimSpace(self.OriginID) != "" && self.ReportBack {
			return SpawnLink{
				ChildSessionID:  sid,
				OriginSessionID: strings.TrimSpace(self.OriginID),
				CallIn:          strings.TrimSpace(self.CallIn),
				Name:            strings.TrimSpace(self.Name),
				Title:           firstNonEmpty(self.Title, self.Name, sid),
				ReportBack:      self.ReportBack,
				WorktreeBranch:  strings.TrimSpace(self.WorktreeBranch),
				Status:          "running",
			}, true
		}
	}
	return SpawnLink{}, false
}

func (s *spawnService) extractTurnReportSummary(ctx context.Context, host *pluginsdk.Host, sid string, ev pluginapi.HookEvent) string {
	if text := extractSummaryFromEventPayload(ev.Payload); text != "" {
		return ExcerptRunes(text, ReportMaxRunes)
	}
	if host != nil {
		if rep, err := scopedRun(host, sid).Subsessions().Report(ctx, pluginapi.SubsessionReportRequest{SessionID: sid}); err == nil {
			if text := firstNonEmpty(rep.Summary, rep.ResultText, extractTextFromRawReport(rep.Report)); text != "" {
				return ExcerptRunes(text, ReportMaxRunes)
			}
		}
		// 优先使用 PeerSessions().Read(Start:"tail") 直接读取末尾消息，避免长会话回退分页额外往返。
		if readResp, err := scopedRun(host, sid).PeerSessions().Read(ctx, pluginapi.PeerReadRequest{
			To:       sid,
			Start:    "tail",
			Limit:    5,
			MaxChars: 2000,
		}); err == nil {
			for i := len(readResp.Messages) - 1; i >= 0; i-- {
				if strings.EqualFold(strings.TrimSpace(readResp.Messages[i].Role), "assistant") {
					if t := strings.TrimSpace(readResp.Messages[i].Text); t != "" {
						return ExcerptRunes(t, ReportMaxRunes)
					}
				}
			}
		}
		if text := s.readLastAssistantMessage(ctx, host, sid); text != "" {
			return ExcerptRunes(text, ReportMaxRunes)
		}
	}
	return ""
}

func extractSummaryFromEventPayload(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var p struct {
		Summary            string `json:"summary,omitempty"`
		Reply              string `json:"reply,omitempty"`
		LastAssistantReply string `json:"lastAssistantReply,omitempty"`
		ResultText         string `json:"resultText,omitempty"`
		Text               string `json:"text,omitempty"`
	}
	if json.Unmarshal(trimmed, &p) != nil {
		return ""
	}
	return firstNonEmpty(p.Summary, p.LastAssistantReply, p.Reply, p.ResultText, p.Text)
}

func extractTextFromRawReport(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var asStr string
	if json.Unmarshal(trimmed, &asStr) == nil && strings.TrimSpace(asStr) != "" {
		return strings.TrimSpace(asStr)
	}
	var obj struct {
		Summary    string `json:"summary,omitempty"`
		ResultText string `json:"resultText,omitempty"`
		Text       string `json:"text,omitempty"`
	}
	if json.Unmarshal(trimmed, &obj) == nil {
		return firstNonEmpty(obj.Summary, obj.ResultText, obj.Text)
	}
	return ""
}

type sessionMessagesPage struct {
	Messages []struct {
		Role    string          `json:"role"`
		Text    string          `json:"text,omitempty"`
		Content json.RawMessage `json:"content,omitempty"`
	} `json:"messages"`
	Total   int  `json:"total,omitempty"`
	Limit   int  `json:"limit,omitempty"`
	Offset  int  `json:"offset,omitempty"`
	HasMore bool `json:"hasMore,omitempty"`
}

func (s *spawnService) readLastAssistantMessage(ctx context.Context, host *pluginsdk.Host, sid string) string {
	const pageSize = 20
	page, ok := s.fetchSessionMessagesPage(ctx, host, sid, 0, pageSize)
	if !ok {
		return ""
	}
	// sessions.read/messages 默认按时间正序从头部切片，超过一页时须按 total 定位尾部页，防止截到旧回复。
	if page.Total > page.Offset+len(page.Messages) {
		tailOffset := max(page.Total-pageSize, 0)
		if tailPage, tailOK := s.fetchSessionMessagesPage(ctx, host, sid, tailOffset, pageSize); tailOK {
			if text := findLastAssistantInPage(tailPage); text != "" {
				return text
			}
		}
	}
	return findLastAssistantInPage(page)
}

func (s *spawnService) fetchSessionMessagesPage(ctx context.Context, host *pluginsdk.Host, sid string, offset, limit int) (sessionMessagesPage, bool) {
	rawReq, err := json.Marshal(map[string]any{
		"sessionId": sid,
		"limit":     limit,
		"offset":    offset,
	})
	if err != nil {
		return sessionMessagesPage{}, false
	}
	res, err := host.Capability(ctx, pluginapi.CapSessionsRead, "messages", "", sid, rawReq)
	if err != nil {
		return sessionMessagesPage{}, false
	}
	var resp sessionMessagesPage
	if json.Unmarshal(res.Data, &resp) != nil {
		return sessionMessagesPage{}, false
	}
	return resp, true
}

func findLastAssistantInPage(resp sessionMessagesPage) string {
	for i := len(resp.Messages) - 1; i >= 0; i-- {
		m := resp.Messages[i]
		if !strings.EqualFold(strings.TrimSpace(m.Role), "assistant") {
			continue
		}
		if t := strings.TrimSpace(m.Text); t != "" {
			return t
		}
		if t := extractTextFromMessageContent(m.Content); t != "" {
			return t
		}
	}
	return ""
}

func extractTextFromMessageContent(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var plain string
	if json.Unmarshal(trimmed, &plain) == nil {
		return strings.TrimSpace(plain)
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(trimmed, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(strings.TrimSpace(p.Text))
		}
	}
	return strings.TrimSpace(b.String())
}

func (s *spawnService) formatReportMessage(host *pluginsdk.Host, link SpawnLink, outcome pluginapi.HookOutcome, summary string) string {
	txt := textsForLocale(s.currentLocale(host))
	body := ExcerptRunes(summary, ReportMaxRunes)
	if body == "" {
		body = txt.emptyReportPlaceholder
	}
	label := firstNonEmpty(link.Title, link.Name, link.ChildSessionID)
	handle := formatSessionHandle(link.Name, link.ChildSessionID)
	statusTag := "done"
	header := txt.reportHeaderDone
	if outcome == pluginapi.OutcomeFailed {
		statusTag = "failed"
		header = txt.reportHeaderFailed
	}
	return fmt.Sprintf("[spawn-report status=%s session=%s] %s (%s)\n%s", statusTag, handle, label, header, body)
}

func (s *spawnService) archiveSession(ctx context.Context, host *pluginsdk.Host, sid string) error {
	rawReq, err := json.Marshal(map[string]any{
		"sessionId": sid,
		"archived":  true,
	})
	if err != nil {
		return err
	}
	_, err = host.Capability(ctx, pluginapi.CapSessionsWrite, "archive", "", sid, rawReq)
	return err
}
