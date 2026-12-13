// prompt.go 构建 InterceptModelContext 系统提示词补丁：静态 ORIGIN_SECTION 与零动态运行态、缓存安全的 ROSTER_SECTION。
package sessions

import (
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// PromptSection 是面向宿主 agentbridge InterceptModelContext Patch 的纯标准库系统提示段镜像。
// JSON 字段名与宿主 prompt.Section（id/category/text）严格对齐。
type PromptSection struct {
	ID       string `json:"id"`
	Category string `json:"category,omitempty"`
	Text     string `json:"text"`
}

// ModelContextPatch 对应宿主 agentbridge/hook_adapter.go 消费的 model.context 拦截补丁载荷。
// 通过先移除旧 sessions:origin / sessions:roster 再追加新段保证跨轮幂等且不重复叠加。
type ModelContextPatch struct {
	RemoveSections []string        `json:"removeSections,omitempty"`
	AddSections    []PromptSection `json:"addSections,omitempty"`
}

// BuildOriginSection 为存在可见来源会话的顶层派生会话构造静态 ORIGIN_SECTION（先读后问与 reportBack 收尾答复指引）。
func BuildOriginSection(self pluginapi.PeerSelfContext) (PromptSection, bool) {
	selfID := strings.TrimSpace(self.SessionID)
	originID := strings.TrimSpace(self.OriginID)
	if selfID == "" || originID == "" || originID == selfID {
		return PromptSection{}, false
	}

	originAddr := strings.TrimSpace(self.OriginAddress)
	if originAddr == "" {
		originAddr = formatAddress(strings.TrimSpace(self.OriginTitle), originID)
	}

	var b strings.Builder
	b.WriteString("## Origin session\n")
	fmt.Fprintf(&b, "This session was spawned from %s.\n", originAddr)
	b.WriteString("- Before asking the origin session a question, use `read_session` first to check existing context, then send a concise question with `send_message` only if still needed.\n")
	if self.ReportBack {
		b.WriteString("- Automatic report-back is enabled: put your conclusions, answers, or blockers directly in your final reply so they are delivered back automatically; do not duplicate your answer with `send_message` when replying to the origin session.")
	}
	return PromptSection{
		ID:       OriginSectionID,
		Category: "collaboration",
		Text:     strings.TrimSpace(b.String()),
	}, true
}

// BuildRosterSection 为同源连通组构造静态名册 ROSTER_SECTION（Linked sessions）。
// 刻意仅读取稳定标识字段（Name / Title / Address / ID），严禁写入 status、statusLabel、waitingReason、
// currentTodo 或 updatedAtUnix 等任何动态运行态，以保障大模型 KV Prompt Cache 前缀稳定。
func BuildRosterSection(self pluginapi.PeerSelfContext, peers []pluginapi.PeerSessionInfo) (PromptSection, bool) {
	selfID := strings.TrimSpace(self.SessionID)
	if selfID == "" || len(peers) == 0 {
		return PromptSection{}, false
	}

	seen := map[string]struct{}{selfID: {}}
	lines := make([]string, 0, len(peers))
	for _, member := range peers {
		id := strings.TrimSpace(member.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		name := strings.TrimSpace(member.Name)
		title := strings.TrimSpace(member.Title)
		switch {
		case name != "" && title != "" && !strings.EqualFold(name, title):
			lines = append(lines, fmt.Sprintf("- %s — %s [%s]", name, title, id))
		default:
			addr := strings.TrimSpace(member.Address)
			if addr == "" {
				addr = formatAddress(firstNonEmpty(name, title, id), id)
			}
			lines = append(lines, fmt.Sprintf("- %s", addr))
		}
	}
	if len(lines) == 0 {
		return PromptSection{}, false
	}

	var b strings.Builder
	b.WriteString("## Linked sessions\n")
	b.WriteString("Use `list_sessions` to check live status or `read_session` / `send_message` to collaborate with linked sessions:\n")
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return PromptSection{
		ID:       RosterSectionID,
		Category: "collaboration",
		Text:     strings.TrimSpace(b.String()),
	}, true
}

func buildModelContextPatch(resp pluginapi.PeerListResponse, existing []PromptSection) (ModelContextPatch, bool) {
	var add []PromptSection
	if sec, ok := BuildOriginSection(resp.Self); ok {
		add = append(add, sec)
	}
	if sec, ok := BuildRosterSection(resp.Self, resp.Items); ok {
		add = append(add, sec)
	}

	hasManaged := false
	for _, sec := range existing {
		if sec.ID == OriginSectionID || sec.ID == RosterSectionID {
			hasManaged = true
			break
		}
	}

	if len(add) == 0 {
		if !hasManaged {
			return ModelContextPatch{}, false
		}
		return ModelContextPatch{
			RemoveSections: []string{OriginSectionID, RosterSectionID},
		}, true
	}

	return ModelContextPatch{
		RemoveSections: []string{OriginSectionID, RosterSectionID},
		AddSections:    add,
	}, true
}
