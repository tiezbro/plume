// peer_sessions_read.go 提供同伴会话互通的纯内存谱系可见性计算、双向 BFS、目标解析、防双份判定及分页只读格式化辅助。
package capext

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func peerIsTopLevelVisible(s session.Summary) bool {
	if strings.TrimSpace(s.ID) == "" {
		return false
	}
	if s.Archived || s.IsChild() || s.IsSubsession() {
		return false
	}
	return s.SessionKind() == session.SessionKindTop
}

func peerSpawnName(s session.Summary) string {
	if s.SpawnedFromMeta == nil {
		return ""
	}
	return strings.TrimSpace(s.SpawnedFromMeta.Name)
}

func peerSessionLabel(s session.Summary) string {
	if name := peerSpawnName(s); name != "" {
		return name
	}
	if title := strings.TrimSpace(s.Title); title != "" {
		return title
	}
	return strings.TrimSpace(s.ID)
}

func peerSessionAddress(s session.Summary) string {
	label := peerSessionLabel(s)
	id := strings.TrimSpace(s.ID)
	if id == "" {
		return label
	}
	if label == "" || label == id {
		return fmt.Sprintf("[%s]", id)
	}
	return fmt.Sprintf("%s [%s]", label, id)
}

func buildPeerSelfContext(self session.Summary, all []session.Summary, live PeerLiveInfo) pluginapi.PeerSelfContext {
	out := pluginapi.PeerSelfContext{
		SessionID:      self.ID,
		Address:        peerSessionAddress(self),
		Name:           peerSpawnName(self),
		Title:          strings.TrimSpace(self.Title),
		WorktreeBranch: strings.TrimSpace(live.WorktreeBranch),
	}
	if self.SpawnedFromMeta != nil {
		out.ReportBack = self.SpawnedFromMeta.ReportBack
		out.CallIn = strings.TrimSpace(self.SpawnedFromMeta.CallIn)
	}
	if originID := self.SpawnOriginID(); originID != "" && originID != self.ID {
		for _, s := range all {
			if s.ID == originID && peerIsTopLevelVisible(s) {
				out.OriginID = s.ID
				out.OriginAddress = peerSessionAddress(s)
				out.OriginTitle = strings.TrimSpace(s.Title)
				break
			}
		}
	}
	return out
}

func peerLinkedGroup(self session.Summary, all []session.Summary) []session.Summary {
	if !peerIsTopLevelVisible(self) {
		return nil
	}
	byID := make(map[string]session.Summary, len(all)+1)
	for _, s := range all {
		if peerIsTopLevelVisible(s) {
			byID[s.ID] = s
		}
	}
	byID[self.ID] = self

	adj := make(map[string][]string, len(byID))
	for id, s := range byID {
		origin := s.SpawnOriginID()
		if origin == "" || origin == id {
			continue
		}
		if _, ok := byID[origin]; !ok {
			continue
		}
		adj[id] = append(adj[id], origin)
		adj[origin] = append(adj[origin], id)
	}

	visited := map[string]bool{self.ID: true}
	queue := []string{self.ID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range adj[cur] {
			if !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}

	group := make([]session.Summary, 0, len(visited))
	for id := range visited {
		group = append(group, byID[id])
	}
	slices.SortStableFunc(group, func(a, b session.Summary) int {
		return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return group
}

func peerVisiblePeers(
	ctx context.Context,
	self session.Summary,
	all []session.Summary,
	linkedSet map[string]bool,
	commonDirFn func(ctx context.Context, cwd string) (string, error),
) []session.Summary {
	if !peerIsTopLevelVisible(self) {
		return nil
	}
	selfProject := strings.TrimSpace(self.ProjectID)
	dirCache := map[string]string{}
	resolveCommon := func(rawCWD string) string {
		cwd := strings.TrimSpace(rawCWD)
		if cwd == "" || commonDirFn == nil {
			return ""
		}
		key := filepath.Clean(cwd)
		if cached, ok := dirCache[key]; ok {
			return cached
		}
		common, err := commonDirFn(ctx, cwd)
		if err != nil {
			dirCache[key] = ""
			return ""
		}
		norm := ""
		if trimmed := strings.TrimSpace(common); trimmed != "" {
			norm = filepath.Clean(trimmed)
		}
		dirCache[key] = norm
		return norm
	}

	// 因为同项目会话已可直接 O(1) 命中，所以延迟到真正需要比较 Git CommonDir 时再解析 self.CWD，
	// 避免同项目千条会话分页触发无谓 git subprocess。
	selfCommonLoaded := false
	selfCommon := ""
	ensureSelfCommon := func() string {
		if !selfCommonLoaded {
			selfCommonLoaded = true
			selfCommon = resolveCommon(self.CWD)
		}
		return selfCommon
	}

	seen := make(map[string]bool, len(all))
	out := make([]session.Summary, 0, len(all))
	for _, cand := range all {
		if cand.ID == self.ID || seen[cand.ID] || !peerIsTopLevelVisible(cand) {
			continue
		}
		seen[cand.ID] = true

		visible := linkedSet[cand.ID]
		if !visible && selfProject != "" && strings.TrimSpace(cand.ProjectID) == selfProject {
			visible = true
		}
		if !visible && strings.TrimSpace(self.CWD) != "" && strings.TrimSpace(cand.CWD) != "" {
			if sc := ensureSelfCommon(); sc != "" {
				if pc := resolveCommon(cand.CWD); pc != "" && peerSameCommonDir(sc, pc) {
					visible = true
				}
			}
		}
		if visible {
			out = append(out, cand)
		}
	}

	slices.SortStableFunc(out, func(a, b session.Summary) int {
		al, bl := linkedSet[a.ID], linkedSet[b.ID]
		if al != bl {
			if al {
				return -1
			}
			return 1
		}
		if al {
			return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID))
		}
		return cmp.Or(cmp.Compare(b.UpdatedAt, a.UpdatedAt), cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func peerResolveTarget(to string, visible []session.Summary) (session.Summary, error) {
	query := strings.TrimSpace(to)
	if query == "" {
		return session.Summary{}, errPeerEmptyTarget
	}
	bracketID := extractPeerBracketRef(query)
	for _, s := range visible {
		if s.ID == query || (bracketID != "" && s.ID == bracketID) {
			return s, nil
		}
	}
	matchUnique := func(match func(session.Summary) bool) (session.Summary, bool, error) {
		var hits []session.Summary
		for _, s := range visible {
			if match(s) {
				hits = append(hits, s)
			}
		}
		if len(hits) == 1 {
			return hits[0], true, nil
		}
		if len(hits) > 1 {
			labels := make([]string, 0, len(hits))
			for _, c := range hits {
				labels = append(labels, peerSessionAddress(c))
			}
			return session.Summary{}, true, fmt.Errorf("%w: %q matched %d sessions (%s); specify exact session id", errPeerAmbiguousTarget, query, len(hits), strings.Join(labels, ", "))
		}
		return session.Summary{}, false, nil
	}
	if hit, done, err := matchUnique(func(s session.Summary) bool {
		name := peerSpawnName(s)
		return name != "" && strings.EqualFold(name, query)
	}); done {
		return hit, err
	}
	if hit, done, err := matchUnique(func(s session.Summary) bool {
		title := strings.TrimSpace(s.Title)
		return title != "" && strings.EqualFold(title, query)
	}); done {
		return hit, err
	}
	lowerQ := strings.ToLower(query)
	if hit, done, err := matchUnique(func(s session.Summary) bool {
		title := strings.ToLower(strings.TrimSpace(s.Title))
		name := strings.ToLower(peerSpawnName(s))
		return (title != "" && strings.HasPrefix(title, lowerQ)) || (name != "" && strings.HasPrefix(name, lowerQ))
	}); done {
		return hit, err
	}
	if len(query) >= 4 {
		if hit, done, err := matchUnique(func(s session.Summary) bool {
			return strings.HasPrefix(s.ID, query)
		}); done {
			return hit, err
		}
	}
	return session.Summary{}, fmt.Errorf("%w: %q (visible peers: %d)", errPeerTargetNotFound, query, len(visible))
}

func peerShouldBlockReportBackReply(self session.Summary, targetID string, cause delivery.TurnCause) bool {
	if self.SpawnedFromMeta == nil || !self.SpawnedFromMeta.ReportBack || strings.TrimSpace(self.SpawnedFromMeta.CallIn) != "" {
		return false
	}
	origin := self.SpawnOriginID()
	if origin == "" || origin != strings.TrimSpace(targetID) || cause.By != delivery.CausePeer {
		return false
	}
	src := strings.TrimSpace(cause.SourceID)
	return src == "" || src == origin
}

func peerMarkLettersReplied(ledger *delivery.LetterLedger, replierID, targetID, replyRef string) int {
	replierID, targetID = strings.TrimSpace(replierID), strings.TrimSpace(targetID)
	if ledger == nil || replierID == "" || targetID == "" || replierID == targetID {
		return 0
	}
	count := 0
	for _, rec := range ledger.ListForSession(replierID) {
		if rec.Letter.FromSessionID != targetID || rec.Letter.ToSessionID != replierID || rec.Fate.IsTerminal() {
			continue
		}
		if _, ok := ledger.MarkReplied(rec.Letter.ID, replyRef); ok {
			count++
		}
	}
	return count
}

func peerStatusAndLabel(info PeerLiveInfo) (string, string) {
	if info.WaitingApproval {
		return "waiting", "等人"
	}
	if info.Running {
		return "working", "干活"
	}
	return "idle", "闲着"
}

func peerCurrentTodoFromRecords(records []session.Record) string {
	msgs := make([]llm.Message, 0, len(records))
	for _, r := range records {
		msgs = append(msgs, r.Message)
	}
	items := workflow.LatestTodoList(msgs)
	if len(items) == 0 {
		return ""
	}
	done := 0
	var active string
	for _, it := range items {
		if it.Status == workflow.TodoCompleted {
			done++
		}
		if active == "" && it.Status == workflow.TodoInProgress {
			active = strings.TrimSpace(it.Content)
		}
	}
	if active != "" {
		return fmt.Sprintf("%s (%d/%d)", active, done, len(items))
	}
	if done == len(items) {
		return fmt.Sprintf("all done (%d/%d)", done, len(items))
	}
	for _, it := range items {
		if it.Status == workflow.TodoPending {
			return fmt.Sprintf("%s (%d/%d)", strings.TrimSpace(it.Content), done, len(items))
		}
	}
	return ""
}

func peerReadSessionRecords(target session.Summary, records []session.Record, req pluginapi.PeerReadRequest) pluginapi.PeerReadResponse {
	start := "head"
	switch strings.ToLower(strings.TrimSpace(req.Start)) {
	case "tail", "end", "latest":
		start = "tail"
	}
	offset := max(0, req.Offset)
	limit := req.Limit
	maxChars := req.MaxChars
	if maxChars <= 0 {
		maxChars = peerDefaultReadChars
	}
	if maxChars > peerMaxReadChars {
		maxChars = peerMaxReadChars
	}
	query := strings.TrimSpace(req.Query)
	terms := peerSplitQueryTerms(query)

	readable := make([]pluginapi.PeerReadMessage, 0, len(records))
	for _, rec := range records {
		if ent, ok := formatPeerRecordForRead(rec); ok {
			readable = append(readable, ent)
		}
	}
	matched := readable
	if len(terms) > 0 {
		matched = make([]pluginapi.PeerReadMessage, 0, len(readable))
		for _, ent := range readable {
			if peerTextMatchesAllTerms(ent.Text, terms) {
				matched = append(matched, ent)
			}
		}
	}

	selected := []pluginapi.PeerReadMessage{}
	charsUsed := 0
	if offset < len(matched) {
		if start == "tail" {
			for i := len(matched) - offset - 1; i >= 0; i-- {
				if limit > 0 && len(selected) >= limit {
					break
				}
				ent, used, ok := fitPeerMessageBudget(matched[i], charsUsed, maxChars, len(selected) == 0)
				if !ok {
					break
				}
				selected = append(selected, ent)
				charsUsed += used
			}
			slices.Reverse(selected)
		} else {
			for i := offset; i < len(matched); i++ {
				if limit > 0 && len(selected) >= limit {
					break
				}
				ent, used, ok := fitPeerMessageBudget(matched[i], charsUsed, maxChars, len(selected) == 0)
				if !ok {
					break
				}
				selected = append(selected, ent)
				charsUsed += used
			}
		}
	}

	resp := pluginapi.PeerReadResponse{
		SessionID:     target.ID,
		Address:       peerSessionAddress(target),
		Label:         peerSessionLabel(target),
		Title:         strings.TrimSpace(target.Title),
		Start:         start,
		Offset:        offset,
		Returned:      len(selected),
		TotalMatched:  len(matched),
		TotalMessages: len(readable),
		Messages:      selected,
	}
	if offset+len(selected) < len(matched) {
		resp.HasMore = true
		resp.NextOffset = offset + len(selected)
	}
	resp.Formatted = formatPeerReadResponse(resp, charsUsed, maxChars, query)
	return resp
}

func formatPeerRecordForRead(rec session.Record) (pluginapi.PeerReadMessage, bool) {
	msg := rec.Message
	if msg.Synthetic && rec.Peer == nil && rec.Delivery == nil {
		return pluginapi.PeerReadMessage{}, false
	}
	role := cmp.Or(strings.TrimSpace(msg.Role), llm.RoleAssistant)
	var parts []string
	if rec.Peer != nil {
		if from := cmp.Or(strings.TrimSpace(rec.Peer.FromLabel), strings.TrimSpace(rec.Peer.FromSessionID)); from != "" {
			role = "peer:" + from
		} else {
			role = "peer"
		}
	} else if rec.Delivery != nil {
		role = "delivery"
		if sum := strings.TrimSpace(rec.Delivery.Summary); sum != "" {
			parts = append(parts, fmt.Sprintf("[delivery: %s]", sum))
		}
	}
	if msg.Role == llm.RoleUser && strings.TrimSpace(msg.DisplayText) != "" {
		parts = append(parts, strings.TrimSpace(msg.DisplayText))
	} else {
		for _, c := range msg.Content {
			switch c.Type {
			case "text":
				if t := strings.TrimSpace(c.Text); t != "" {
					parts = append(parts, t)
				}
			case "image":
				if lbl := cmp.Or(strings.TrimSpace(c.Label), strings.TrimSpace(c.Name)); lbl != "" {
					parts = append(parts, fmt.Sprintf("[image: %s]", lbl))
				} else {
					parts = append(parts, "[image]")
				}
			case "tool_use":
				if c.Name != "" {
					if len(c.Input) > 0 {
						parts = append(parts, fmt.Sprintf("[tool:%s] %s", c.Name, truncatePeerRunes(string(c.Input), peerToolInputMaxRunes)))
					} else {
						parts = append(parts, fmt.Sprintf("[tool:%s]", c.Name))
					}
				}
			case "tool_result":
				if body := cmp.Or(strings.TrimSpace(c.Result), strings.TrimSpace(c.Summary)); body != "" {
					parts = append(parts, fmt.Sprintf("[result:%s] %s", cmp.Or(c.Name, "tool"), body))
				}
			}
		}
	}
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	if text == "" {
		return pluginapi.PeerReadMessage{}, false
	}
	ts := msg.Timestamp
	if ts > 1_000_000_000_000 {
		ts = ts / 1000
	}
	return pluginapi.PeerReadMessage{Seq: rec.Seq, Role: role, Text: text, CreatedAtUnix: ts}, true
}

func formatPeerReadResponse(resp pluginapi.PeerReadResponse, charsUsed, maxChars int, query string) string {
	var b strings.Builder
	label := cmp.Or(strings.TrimSpace(resp.Title), resp.SessionID)
	fmt.Fprintf(&b, "Session: %s [%s]\n", label, resp.SessionID)
	fmt.Fprintf(&b, "Page: start=%s offset=%d returned=%d/%d chars=%d/%d",
		resp.Start, resp.Offset, resp.Returned, resp.TotalMatched, charsUsed, maxChars)
	if query != "" {
		fmt.Fprintf(&b, " query=%q", query)
	}
	if resp.HasMore {
		fmt.Fprintf(&b, " hasMore=true nextOffset=%d\n", resp.NextOffset)
	} else {
		b.WriteString(" hasMore=false\n")
	}
	if len(resp.Messages) == 0 {
		if query != "" {
			b.WriteString("\n(no matching messages)")
		} else {
			b.WriteString("\n(no messages in this page)")
		}
		return b.String()
	}
	for _, ent := range resp.Messages {
		fmt.Fprintf(&b, "\n--- #%d [%s]", ent.Seq, ent.Role)
		if ent.Truncated {
			b.WriteString(" (truncated)")
		}
		b.WriteString(" ---\n")
		b.WriteString(ent.Text)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func fitPeerMessageBudget(ent pluginapi.PeerReadMessage, used, budget int, isFirst bool) (pluginapi.PeerReadMessage, int, bool) {
	n := utf8.RuneCountInString(ent.Text)
	if used+n <= budget {
		return ent, n, true
	}
	if !isFirst {
		return pluginapi.PeerReadMessage{}, 0, false
	}
	ent.Text = truncatePeerRunes(ent.Text, budget)
	ent.Truncated = true
	return ent, utf8.RuneCountInString(ent.Text), true
}

func peerMatchesFilter(s session.Summary, terms []string) bool {
	haystack := strings.ToLower(peerSessionAddress(s) + " " + s.Title + " " + peerSpawnName(s) + " " + s.ID)
	for _, term := range terms {
		if !strings.Contains(haystack, term) {
			return false
		}
	}
	return true
}

func peerSplitQueryTerms(q string) []string {
	if q == "" {
		return nil
	}
	return strings.Fields(strings.ToLower(q))
}

func peerTextMatchesAllTerms(text string, terms []string) bool {
	lower := strings.ToLower(text)
	for _, term := range terms {
		if !strings.Contains(lower, term) {
			return false
		}
	}
	return true
}

func extractPeerBracketRef(raw string) string {
	if !strings.HasSuffix(raw, "]") {
		return ""
	}
	idx := strings.LastIndexByte(raw, '[')
	if idx < 0 || idx+1 >= len(raw)-1 {
		return ""
	}
	return strings.TrimSpace(raw[idx+1 : len(raw)-1])
}

func peerSameCommonDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func firstPeerLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

func truncatePeerRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}
