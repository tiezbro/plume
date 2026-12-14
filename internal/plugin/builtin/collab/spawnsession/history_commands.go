// history_commands.go 实现历史提案与撤回/移交状态按需恢复、持久化当轮自主提案计数、
// 环境区 ForkedFrom 与等待审批状态合并，以及 Cmd+K 关联会话跳转与活跃子会话快捷打开命令。
package spawnsession

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	historyPageLimit = 200
	historyMaxPages  = 25
)

type historyMsgBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Details   json.RawMessage `json:"details,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

type historyMsgItem struct {
	Role      string          `json:"role"`
	Synthetic bool            `json:"synthetic,omitempty"`
	CreatedAt int64           `json:"createdAt,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
}

type historyMessagesPage struct {
	Messages []historyMsgItem `json:"messages"`
	Total    int              `json:"total,omitempty"`
	HasMore  bool             `json:"hasMore,omitempty"`
}

type listedSessionEntry struct {
	ID              string           `json:"id"`
	Title           string           `json:"title,omitempty"`
	Status          string           `json:"status,omitempty"`
	Archived        bool             `json:"archived,omitempty"`
	ForkedFrom      string           `json:"forkedFrom,omitempty"`
	CreatedAt       int64            `json:"createdAt,omitempty"`
	SpawnedFromMeta *spawnedFromWire `json:"spawnedFromMeta,omitempty"`
	SpawnedFrom     *spawnedFromWire `json:"spawnedFrom,omitempty"`
}

// recoverSessionHistory 从 sessions.read/messages、sessions.read/list 与 sessions.read/get 懒恢复
// 该会话的历史 spawn_session 提案、dismiss_task 撤回记录及 ToolCallID -> 派生会话映射。
func (s *spawnService) recoverSessionHistory(ctx context.Context, host *pluginsdk.Host, sid string) {
	sid = strings.TrimSpace(sid)
	if host == nil || sid == "" {
		return
	}
	curMeta, metaErr := s.fetchSessionMeta(ctx, host, sid)
	isForkedSession := metaErr == nil && (curMeta.ForkedFrom != "" || curMeta.OriginID != "")

	listed := s.fetchListedSessions(ctx, host, sid)
	byToolCall := make(map[string]listedSessionEntry)
	for _, item := range listed {
		sf := item.SpawnedFromMeta
		if sf == nil {
			sf = item.SpawnedFrom
		}
		if sf != nil && strings.TrimSpace(sf.ToolCallID) != "" {
			byToolCall[strings.TrimSpace(sf.ToolCallID)] = item
		}
	}

	msgs := s.fetchAllHistoryMessages(ctx, host, sid)
	if len(msgs) == 0 && len(byToolCall) == 0 {
		return
	}

	recoveredProps := make(map[string]Proposal)
	withdrawn := make(map[string]bool)
	resultByCall := make(map[string]SpawnToolDetails)

	for _, msg := range msgs {
		blocks := decodeHistoryBlocks(msg.Content)
		for _, blk := range blocks {
			switch blk.Type {
			case "tool_use":
				toolName := normalizeHistoryToolName(blk.Name)
				switch toolName {
				case ToolSpawnSession:
					var in spawnSessionInput
					if len(blk.Input) > 0 && json.Unmarshal(blk.Input, &in) == nil {
						pid := firstNonEmpty(blk.ID, in.ProposalID)
						if pid == "" {
							continue
						}
						originSID := sid
						status := ProposalPending
						if isForkedSession && curMeta.CreatedAt > 0 && msg.CreatedAt > 0 && msg.CreatedAt < curMeta.CreatedAt {
							originSID = firstNonEmpty(curMeta.ForkedFrom, curMeta.OriginID)
							status = ProposalInherited
						}
						recoveredProps[pid] = Proposal{
							ID:              pid,
							ToolCallID:      strings.TrimSpace(blk.ID),
							OriginSessionID: originSID,
							Initiation:      in.Initiation,
							Title:           strings.TrimSpace(in.Title),
							Prompt:          strings.TrimSpace(in.Prompt),
							Background:      strings.TrimSpace(in.Background),
							Summary:         strings.TrimSpace(in.Summary),
							Context:         in.Context,
							Name:            DeriveSpawnName(in.Name, in.Title),
							UseWorktree:     in.UseWorktree,
							CreatedAt:       msg.CreatedAt,
							Status:          status,
						}
					}
				case ToolDismissTask:
					var in struct {
						ProposalID string `json:"proposal_id"`
					}
					if len(blk.Input) > 0 && json.Unmarshal(blk.Input, &in) == nil {
						if pid := strings.TrimSpace(in.ProposalID); pid != "" {
							withdrawn[pid] = true
						}
					}
				}
			case "tool_result":
				if blk.ToolUseID == "" || len(bytes.TrimSpace(blk.Details)) == 0 {
					continue
				}
				var det SpawnToolDetails
				if json.Unmarshal(blk.Details, &det) == nil {
					resultByCall[blk.ToolUseID] = det
				}
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for callID, child := range byToolCall {
		if _, exists := s.startedByProposal[callID]; !exists {
			s.startedByProposal[callID] = child.ID
		}
		if _, exists := s.links[child.ID]; !exists {
			sf := child.SpawnedFromMeta
			if sf == nil {
				sf = child.SpawnedFrom
			}
			origin := sid
			callIn := ""
			name := ""
			reportBack := false
			autoArchive := false
			if sf != nil {
				origin = firstNonEmpty(sf.SessionID, sid)
				callIn = strings.TrimSpace(sf.CallIn)
				name = strings.TrimSpace(sf.Name)
				reportBack = sf.ReportBack
				autoArchive = sf.AutoArchive
			}
			status := strings.TrimSpace(child.Status)
			if child.Archived {
				status = "archived"
			} else if status == "" {
				status = "started"
			}
			s.links[child.ID] = SpawnLink{
				ChildSessionID:  child.ID,
				OriginSessionID: origin,
				CallIn:          callIn,
				ProposalID:      callID,
				ToolCallID:      callID,
				Name:            name,
				Title:           firstNonEmpty(child.Title, name, child.ID),
				ReportBack:      reportBack,
				AutoArchive:     autoArchive,
				CreatedAt:       child.CreatedAt,
				Status:          status,
			}
		}
	}
	for wid := range withdrawn {
		s.withdrawnIDs[wid] = true
	}
	for _, prop := range recoveredProps {
		if det, ok := resultByCall[prop.ToolCallID]; ok {
			if det.OriginSessionID != "" {
				prop.OriginSessionID = strings.TrimSpace(det.OriginSessionID)
			}
			if det.StartedSessionID != "" {
				prop.StartedSessionID = strings.TrimSpace(det.StartedSessionID)
			}
			if det.CreatedAt > 0 {
				prop.CreatedAt = det.CreatedAt
			}
			if det.ProposalID != "" {
				prop.ID = strings.TrimSpace(det.ProposalID)
			}
			if prop.OriginSessionID != "" && prop.OriginSessionID != sid {
				prop.Status = ProposalInherited
			} else if det.Status != "" {
				prop.Status = ProposalStatus(det.Status)
			}
		}
		if child, ok := byToolCall[prop.ToolCallID]; ok {
			if prop.StartedSessionID == "" {
				prop.StartedSessionID = child.ID
			}
			if prop.Status != ProposalInherited {
				prop.Status = ProposalStarted
			}
		}
		if withdrawn[prop.ID] || withdrawn[prop.ToolCallID] {
			if prop.Status != ProposalInherited && prop.Status != ProposalStarted {
				prop.Status = ProposalWithdrawn
			}
		}
		if _, exists := s.proposals[prop.ID]; !exists {
			s.proposals[prop.ID] = prop
		}
		if prop.ToolCallID != "" {
			if _, exists := s.proposals[prop.ToolCallID]; !exists {
				s.proposals[prop.ToolCallID] = prop
			}
		}
		if prop.StartedSessionID != "" {
			if _, exists := s.startedByProposal[prop.ID]; !exists {
				s.startedByProposal[prop.ID] = prop.StartedSessionID
			}
			if prop.ToolCallID != "" {
				if _, exists := s.startedByProposal[prop.ToolCallID]; !exists {
					s.startedByProposal[prop.ToolCallID] = prop.StartedSessionID
				}
			}
		}
	}
}

// countCurrentTurnOwnInitiatives 统计当前回合（最近一条非合成用户消息之后）已落盘的 own_initiative 提案次数，
// 防止插件重启后绕过单轮 3 次上限；排除当前正在执行的 currentCallID 避免双计。
func (s *spawnService) countCurrentTurnOwnInitiatives(ctx context.Context, host *pluginsdk.Host, sid, currentCallID string) int {
	if host == nil || strings.TrimSpace(sid) == "" {
		return 0
	}
	msgs := s.fetchAllHistoryMessages(ctx, host, sid)
	if len(msgs) == 0 {
		return 0
	}
	startIdx := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(msgs[i].Role), "user") && !msgs[i].Synthetic {
			startIdx = i + 1
			break
		}
	}
	seen := make(map[string]struct{})
	curCID := strings.TrimSpace(currentCallID)
	count := 0
	for i := startIdx; i < len(msgs); i++ {
		if !strings.EqualFold(strings.TrimSpace(msgs[i].Role), "assistant") {
			continue
		}
		for _, blk := range decodeHistoryBlocks(msgs[i].Content) {
			if blk.Type != "tool_use" || normalizeHistoryToolName(blk.Name) != ToolSpawnSession {
				continue
			}
			cid := strings.TrimSpace(blk.ID)
			if curCID != "" && cid == curCID {
				continue
			}
			if cid != "" {
				if _, dup := seen[cid]; dup {
					continue
				}
				seen[cid] = struct{}{}
			}
			var in spawnSessionInput
			if len(blk.Input) > 0 && json.Unmarshal(blk.Input, &in) == nil && in.Initiation == InitiationOwnInitiative {
				count++
			}
		}
	}
	return count
}

func (s *spawnService) fetchAllHistoryMessages(ctx context.Context, host *pluginsdk.Host, sid string) []historyMsgItem {
	if host == nil || sid == "" {
		return nil
	}
	var all []historyMsgItem
	offset := 0
	for page := 0; page < historyMaxPages; page++ {
		rawReq, err := json.Marshal(map[string]any{
			"sessionId": sid,
			"limit":     historyPageLimit,
			"offset":    offset,
		})
		if err != nil {
			break
		}
		res, err := host.Capability(ctx, pluginapi.CapSessionsRead, "messages", "", sid, rawReq)
		if err != nil {
			break
		}
		var out historyMessagesPage
		if json.Unmarshal(res.Data, &out) != nil || len(out.Messages) == 0 {
			break
		}
		all = append(all, out.Messages...)
		if !out.HasMore {
			break
		}
		offset += len(out.Messages)
	}
	return all
}

func (s *spawnService) fetchListedSessions(ctx context.Context, host *pluginsdk.Host, sid string) []listedSessionEntry {
	if host == nil {
		return nil
	}
	rawReq, err := json.Marshal(map[string]any{
		"includeArchived": true,
		"limit":           500,
	})
	if err != nil {
		return nil
	}
	res, err := host.Capability(ctx, pluginapi.CapSessionsRead, "list", "", sid, rawReq)
	if err != nil {
		return nil
	}
	var env struct {
		Sessions []listedSessionEntry `json:"sessions"`
	}
	if json.Unmarshal(res.Data, &env) != nil {
		return nil
	}
	return env.Sessions
}

func decodeHistoryBlocks(raw json.RawMessage) []historyMsgBlock {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil
	}
	var blocks []historyMsgBlock
	if json.Unmarshal(trimmed, &blocks) != nil {
		return nil
	}
	return blocks
}

func normalizeHistoryToolName(raw string) string {
	name := strings.TrimSpace(raw)
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.TrimSpace(name)
}

// collectEnvironmentChildren 汇总当前会话的关联会话（内存 SpawnLink + sessions.read/list 中的 ForkedFrom/SpawnedFrom），
// 并结合同伴实时列表补齐等待审批标记。
func (s *spawnService) collectEnvironmentChildren(ctx context.Context, host *pluginsdk.Host, sid string) []SpawnLink {
	byID := make(map[string]SpawnLink)
	s.mu.Lock()
	for _, item := range s.links {
		if item.OriginSessionID == sid && item.ChildSessionID != "" && item.ChildSessionID != sid {
			byID[item.ChildSessionID] = item
		}
	}
	s.mu.Unlock()

	for _, entry := range s.fetchListedSessions(ctx, host, sid) {
		cid := strings.TrimSpace(entry.ID)
		if cid == "" || cid == sid {
			continue
		}
		sf := entry.SpawnedFromMeta
		if sf == nil {
			sf = entry.SpawnedFrom
		}
		fromSpawn := sf != nil && strings.TrimSpace(sf.SessionID) == sid
		fromFork := strings.TrimSpace(entry.ForkedFrom) == sid
		if !fromSpawn && !fromFork {
			continue
		}
		cur, exists := byID[cid]
		if !exists {
			cur = SpawnLink{
				ChildSessionID:  cid,
				OriginSessionID: sid,
				Title:           firstNonEmpty(entry.Title, cid),
				CreatedAt:       entry.CreatedAt,
				Status:          strings.TrimSpace(entry.Status),
			}
			if sf != nil {
				cur.Name = strings.TrimSpace(sf.Name)
				cur.CallIn = strings.TrimSpace(sf.CallIn)
				cur.ToolCallID = strings.TrimSpace(sf.ToolCallID)
				cur.ReportBack = sf.ReportBack
				cur.AutoArchive = sf.AutoArchive
			}
		} else {
			cur.Title = firstNonEmpty(entry.Title, cur.Title)
			if cur.CreatedAt == 0 {
				cur.CreatedAt = entry.CreatedAt
			}
		}
		if entry.Archived {
			cur.Status = "archived"
		} else if cur.Status == "" {
			cur.Status = "started"
		}
		byID[cid] = cur
	}

	// 若宿主支持同伴会话查询，补充实时运行态与等待审批标识。
	if host != nil && len(byID) > 0 {
		if peerResp, err := scopedRun(host, sid).PeerSessions().List(ctx, pluginapi.PeerListRequest{Linked: true, Limit: 200}); err == nil {
			for _, item := range peerResp.Items {
				cid := strings.TrimSpace(item.ID)
				if cur, ok := byID[cid]; ok {
					if strings.EqualFold(strings.TrimSpace(item.Status), "waiting") || strings.TrimSpace(item.WaitingReason) != "" {
						cur.WaitingApproval = true
						cur.Status = "waiting"
					} else if st := strings.TrimSpace(item.Status); st != "" && cur.Status != "archived" {
						cur.Status = st
					}
					byID[cid] = cur
				}
			}
		}
	}

	out := make([]SpawnLink, 0, len(byID))
	for _, ch := range byID {
		out = append(out, ch)
	}
	slices.SortFunc(out, compareSpawnLinks)
	return out
}

// --- Cmd+K 关联会话跳转与活跃子会话快捷打开命令 ---

func buildBaseCommandDecls(locale string) []pluginapi.CommandDecl {
	txt := textsForLocale(locale)
	return []pluginapi.CommandDecl{
		{
			Name:        CmdViewLinked,
			Prefix:      "",
			Title:       txt.cmdViewLinkedTitle,
			Description: txt.cmdViewLinkedDesc,
		},
	}
}

func (s *spawnService) handleCommandList(ctx context.Context, host *pluginsdk.Host) ([]pluginapi.CommandDecl, error) {
	if err := s.waitReady(ctx); err != nil {
		return nil, err
	}
	targetHost := s.resolveHost(host)
	locale := s.currentLocale(targetHost)
	txt := textsForLocale(locale)
	decls := buildBaseCommandDecls(locale)

	s.mu.Lock()
	var active []SpawnLink
	for _, link := range s.links {
		if isActiveLinkStatus(link.Status) || link.WaitingApproval {
			active = append(active, link)
		}
	}
	slices.SortFunc(active, compareLinkPriority)
	clear(s.cmdChildTargets)
	limit := min(len(active), maxDynamicCmdChildren)
	for i := 0; i < limit; i++ {
		ch := active[i]
		slotName := fmt.Sprintf("%s%d", CmdOpenPrefix, i+1)
		s.cmdChildTargets[slotName] = ch.ChildSessionID
		title := sanitizeSingleLine(firstNonEmpty(ch.Title, ch.Name, ch.ChildSessionID), 48)
		st := ch.Status
		if ch.WaitingApproval {
			st = "waiting"
		}
		decls = append(decls, pluginapi.CommandDecl{
			Name:        slotName,
			Prefix:      "",
			Title:       fmt.Sprintf("%s: %s", txt.cmdOpenLinkedTitle, title),
			Description: fmt.Sprintf("%s · %s", txt.linkStatusLabel(st), ch.ChildSessionID),
		})
	}
	s.mu.Unlock()
	return decls, nil
}

func (s *spawnService) handleViewLinkedCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	targetHost := s.resolveHost(host)
	txt := textsForLocale(s.currentLocale(targetHost))
	sid := strings.TrimSpace(req.SessionID)

	target, found := s.pickPriorityLinkedTarget(ctx, targetHost, sid)
	if !found {
		return pluginapi.CommandExecResponse{
			Handled: true,
			Output:  txt.cmdNoLinkedMsg,
		}, nil
	}
	rawData, _ := json.Marshal(map[string]any{
		"action":    "open_session",
		"sessionId": target.ChildSessionID,
		"title":     firstNonEmpty(target.Title, target.Name, target.ChildSessionID),
	})
	return pluginapi.CommandExecResponse{
		Handled: true,
		Data:    rawData,
	}, nil
}

func (s *spawnService) handleOpenLinkedCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	targetHost := s.resolveHost(host)
	txt := textsForLocale(s.currentLocale(targetHost))

	targetID := strings.TrimSpace(req.Args)
	if targetID == "" {
		s.mu.Lock()
		targetID = s.cmdChildTargets[strings.TrimSpace(req.Command)]
		s.mu.Unlock()
	}
	if targetID == "" {
		return pluginapi.CommandExecResponse{
			Handled: true,
			Output:  txt.cmdNoLinkedMsg,
		}, nil
	}
	rawData, _ := json.Marshal(map[string]any{
		"action":    "open_session",
		"sessionId": targetID,
	})
	return pluginapi.CommandExecResponse{
		Handled: true,
		Data:    rawData,
	}, nil
}

func (s *spawnService) pickPriorityLinkedTarget(ctx context.Context, host *pluginsdk.Host, sid string) (SpawnLink, bool) {
	if sid != "" {
		children := s.collectEnvironmentChildren(ctx, host, sid)
		if len(children) > 0 {
			slices.SortFunc(children, compareLinkPriority)
			return children[0], true
		}
		s.mu.Lock()
		selfLink, hasSelf := s.links[sid]
		s.mu.Unlock()
		if hasSelf {
			if origin := firstNonEmpty(selfLink.CallIn, selfLink.OriginSessionID); origin != "" && origin != sid {
				return SpawnLink{ChildSessionID: origin, Title: origin}, true
			}
		}
	}
	s.mu.Lock()
	var all []SpawnLink
	for _, link := range s.links {
		if link.ChildSessionID != "" && link.ChildSessionID != sid && link.Status != "archived" {
			all = append(all, link)
		}
	}
	s.mu.Unlock()
	if len(all) == 0 {
		return SpawnLink{}, false
	}
	slices.SortFunc(all, compareLinkPriority)
	return all[0], true
}

func isActiveLinkStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "working", "active", "waiting", "waiting_approval":
		return true
	default:
		return false
	}
}

func linkPriorityRank(link SpawnLink) int {
	if link.WaitingApproval {
		return 0
	}
	switch strings.ToLower(strings.TrimSpace(link.Status)) {
	case "waiting", "waiting_approval":
		return 0
	case "running", "working", "active":
		return 1
	case "archived":
		return 3
	default:
		return 2
	}
}

func compareLinkPriority(a, b SpawnLink) int {
	ra, rb := linkPriorityRank(a), linkPriorityRank(b)
	if ra != rb {
		return ra - rb
	}
	if a.CreatedAt != b.CreatedAt {
		if a.CreatedAt > b.CreatedAt {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ChildSessionID, b.ChildSessionID)
}
