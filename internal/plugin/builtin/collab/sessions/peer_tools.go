// peer_tools.go 实现 plume.sessions 的三个仅顶层会话工具处理器（list_sessions / read_session / send_message），
// 全部经 host.PeerSessions() 调用宿主 CapSessionPeer 能力并返回兼容 Details 与通用 summaryCard。
package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func (s *sessionsService) handleListSessions(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	var args struct {
		Linked bool   `json:"linked"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
		Query  string `json:"query"`
	}
	if raw := bytes.TrimSpace(run.Call.Input); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.ToolResult{
				Content: fmt.Sprintf("invalid arguments: %v", err),
				IsError: true,
			}, nil
		}
	}

	req := pluginapi.PeerListRequest{
		Linked: args.Linked,
		Offset: max(0, args.Offset),
		Limit:  args.Limit,
		Query:  strings.TrimSpace(args.Query),
	}
	resp, err := run.PeerSessions().List(ctx, req)
	if err != nil {
		return pluginapi.ToolResult{Content: err.Error(), IsError: true}, nil
	}

	content, summary, items := formatPeerListOutput(req, resp)
	details, err := json.Marshal(struct {
		Linked  bool            `json:"linked"`
		Query   string          `json:"query,omitempty"`
		Total   int             `json:"total"`
		Offset  int             `json:"offset"`
		Limit   int             `json:"limit,omitempty"`
		HasMore bool            `json:"hasMore"`
		Items   []ListedSession `json:"items"`
	}{
		Linked:  req.Linked,
		Query:   req.Query,
		Total:   max(resp.Total, len(items)),
		Offset:  resp.Offset,
		Limit:   resp.Limit,
		HasMore: resp.HasMore,
		Items:   items,
	})
	if err != nil {
		return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal list_sessions details failed")
	}

	return pluginapi.ToolResult{
		Content: content,
		Summary: summary,
		Details: details,
	}, nil
}

func (s *sessionsService) handleReadSession(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	var args struct {
		To       string `json:"to"`
		Start    string `json:"start"`
		Offset   int    `json:"offset"`
		Limit    int    `json:"limit"`
		MaxChars int    `json:"maxChars"`
		Query    string `json:"query"`
	}
	if err := json.Unmarshal(run.Call.Input, &args); err != nil || strings.TrimSpace(args.To) == "" {
		return pluginapi.ToolResult{
			Content: "read_session requires a non-empty `to` target",
			IsError: true,
		}, nil
	}

	maxChars := args.MaxChars
	if maxChars > MaxReadChars {
		maxChars = MaxReadChars
	}
	req := pluginapi.PeerReadRequest{
		To:       strings.TrimSpace(args.To),
		Start:    strings.TrimSpace(args.Start),
		Offset:   max(0, args.Offset),
		Limit:    args.Limit,
		MaxChars: maxChars,
		Query:    strings.TrimSpace(args.Query),
	}
	resp, err := run.PeerSessions().Read(ctx, req)
	if err != nil {
		return pluginapi.ToolResult{Content: err.Error(), IsError: true}, nil
	}

	content, summary := formatPeerReadOutput(req.To, req.Query, resp)
	details, err := json.Marshal(resp)
	if err != nil {
		return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal read_session details failed")
	}

	return pluginapi.ToolResult{
		Content: content,
		Summary: summary,
		Details: details,
	}, nil
}

func (s *sessionsService) handleSendMessage(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	var args struct {
		To      string `json:"to"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(run.Call.Input, &args); err != nil {
		return pluginapi.ToolResult{
			Content: fmt.Sprintf("invalid arguments: %v", err),
			IsError: true,
		}, nil
	}
	to := strings.TrimSpace(args.To)
	msgTrim := strings.TrimSpace(args.Message)
	if to == "" || msgTrim == "" {
		return pluginapi.ToolResult{
			Content: "send_message requires non-empty `to` and `message`",
			IsError: true,
		}, nil
	}

	locale := s.currentLocale(run.Host)
	resp, err := run.PeerSessions().Send(ctx, pluginapi.PeerSendRequest{
		To:      to,
		Message: args.Message,
	})
	if err != nil {
		failedDet := buildSendDetailsAndCard(locale, sendCardInput{
			FromSession: run.Call.SessionID,
			InputTo:     to,
			Body:        args.Message,
			IsError:     true,
			ErrorText:   err.Error(),
		})
		var rawFailed json.RawMessage
		if encoded, mErr := json.Marshal(failedDet); mErr == nil {
			rawFailed = encoded
		}
		return pluginapi.ToolResult{
			Content: err.Error(),
			Summary: "send_message failed",
			Details: rawFailed,
			IsError: true,
		}, nil
	}

	fromSession := firstNonEmpty(resp.FromSession, run.Call.SessionID)
	toLabel := firstNonEmpty(resp.ToLabel, resp.ToName, resp.ToSession, to)
	preview := firstNonEmpty(resp.Preview, truncateByRunes(firstLine(msgTrim), 120))
	toAddr := firstNonEmpty(resp.ToAddress, formatAddress(toLabel, resp.ToSession))

	s.recordSentLetter(sentLetterRecord{
		LetterID:    resp.LetterID,
		FromSession: fromSession,
		ToSession:   resp.ToSession,
		ToLabel:     toLabel,
		ToName:      resp.ToName,
		Preview:     preview,
		Body:        args.Message,
		Fate:        resp.Fate,
		Reason:      resp.Reason,
	})

	det := buildSendDetailsAndCard(locale, sendCardInput{
		LetterID:    resp.LetterID,
		FromSession: fromSession,
		ToSession:   resp.ToSession,
		ToLabel:     toLabel,
		ToName:      resp.ToName,
		InputTo:     to,
		Preview:     preview,
		Body:        args.Message,
		Fate:        resp.Fate,
		Reason:      resp.Reason,
	})
	rawDetails, err := json.Marshal(det)
	if err != nil {
		return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal send_message details failed")
	}

	content := fmt.Sprintf("Message accepted for %s.\nletterId: %s\nstatus: %s", toAddr, resp.LetterID, det.Fate)
	if det.Reason != "" {
		content += fmt.Sprintf(" (%s)", det.Reason)
	}
	return pluginapi.ToolResult{
		Content: content,
		Summary: fmt.Sprintf("sent to %s (%s)", det.ToLabel, det.Fate),
		Details: rawDetails,
	}, nil
}
