// commands_mentions.go 实现外部插件的 / 与 $ 动态命令汇总执行（CommandHub）与 200ms 硬超时并发 @ 提及聚合（MentionHub）。
package extproviders

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// MentionHardTimeout 是输入框 @ 提及补全的硬超时上限，防止慢插件阻塞交互体验。
	MentionHardTimeout        = 200 * time.Millisecond
	defaultCommandListTimeout = 500 * time.Millisecond
	defaultMentionLimit       = 50
)

// CommandMentionInvoker 是外部插件动态命令与 @ 提及查询的解耦执行后端（与 pluginhost.Host 签名精确对齐）。
type CommandMentionInvoker interface {
	ListCommands(ctx context.Context, pluginID string) (pluginapi.CommandListResponse, error)
	ExecCommand(ctx context.Context, pluginID string, req pluginapi.CommandExecRequest) (pluginapi.CommandExecResponse, error)
	QueryMention(ctx context.Context, pluginID string, req pluginapi.MentionQueryRequest) (pluginapi.MentionQueryResponse, error)
}

// CommandEntry 描述合并清单静态声明与动态拉取后的单条外部插件 / 或 $ 命令。
type CommandEntry struct {
	PluginID, Name, Prefix, Title, Description, Usage string
	Dynamic                                           bool
}

// FullName 返回带前缀的完整命令名（如 "/review" 或 "$deploy"）。
func (e CommandEntry) FullName() string { return e.Prefix + e.Name }

type pluginCommands struct {
	static, dynamic []pluginapi.CommandDecl
	synced          bool
}

// CommandHub 聚合外部插件的静态清单命令与动态 command.list 命令，并按确定性规则路由执行。
// 同插件内动态声明覆盖静态声明；跨插件同名冲突按 PluginID 字典序升序决胜，注销后自动回落。
type CommandHub struct {
	invoker     CommandMentionInvoker
	mu          sync.RWMutex
	listTimeout time.Duration
	plugins     map[string]*pluginCommands
}

// NewCommandHub 创建外部插件动态命令中心；invoker 为 nil 时仅提供静态清单查询。
func NewCommandHub(invoker CommandMentionInvoker) *CommandHub {
	return &CommandHub{invoker: invoker, listTimeout: defaultCommandListTimeout, plugins: make(map[string]*pluginCommands)}
}

// SetListTimeout 覆盖 ListAll 拉取单个插件动态命令列表的超时上限。
func (h *CommandHub) SetListTimeout(d time.Duration) {
	if h != nil && d > 0 {
		h.mu.Lock()
		h.listTimeout = d
		h.mu.Unlock()
	}
}

// SyncPluginCommands 同步指定插件的清单静态命令声明，并重置其动态命令缓存。
func (h *CommandHub) SyncPluginCommands(pluginID string, decls []pluginapi.CommandDecl) {
	if pid := strings.TrimSpace(pluginID); h != nil && pid != "" {
		h.mu.Lock()
		h.plugins[pid] = &pluginCommands{static: normalizeCommandDecls(decls)}
		h.mu.Unlock()
	}
}

// RemovePlugin 注销指定插件的全部静态与动态命令。
func (h *CommandHub) RemovePlugin(pluginID string) {
	if pid := strings.TrimSpace(pluginID); h != nil && pid != "" {
		h.mu.Lock()
		delete(h.plugins, pid)
		h.mu.Unlock()
	}
}

// ListAll 合并全部已注册插件的静态声明与动态 ListCommands 结果；单插件失败或超时自动隔离降级。
func (h *CommandHub) ListAll(ctx context.Context) []CommandEntry {
	if h == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	h.mu.RLock()
	timeout := h.listTimeout
	pluginIDs := slices.Sorted(maps.Keys(h.plugins))
	statics := make([][]pluginapi.CommandDecl, len(pluginIDs))
	for i, pid := range pluginIDs {
		statics[i] = slices.Clone(h.plugins[pid].static)
	}
	h.mu.RUnlock()
	if len(pluginIDs) == 0 {
		return nil
	}

	dynamicByPlugin := h.fetchDynamicCommands(ctx, pluginIDs, timeout)
	if len(dynamicByPlugin) > 0 {
		h.mu.Lock()
		for pid, decls := range dynamicByPlugin {
			if pc := h.plugins[pid]; pc != nil {
				pc.dynamic, pc.synced = decls, true
			}
		}
		h.mu.Unlock()
	}

	// 按 PluginID 升序先写入本插件动态命令再写入静态命令（不覆写已占用键），
	// 一步完成“同插件动态覆盖静态”与“跨插件按 PluginID 字典序决胜”。
	resolved := make(map[string]CommandEntry)
	add := func(pid string, decls []pluginapi.CommandDecl, dyn bool) {
		for _, d := range decls {
			e := CommandEntry{PluginID: pid, Name: d.Name, Prefix: d.EffectivePrefix(), Title: d.Title, Description: d.Description, Usage: d.Usage, Dynamic: dyn}
			if _, taken := resolved[e.FullName()]; !taken {
				resolved[e.FullName()] = e
			}
		}
	}
	for i, pid := range pluginIDs {
		add(pid, dynamicByPlugin[pid], true)
		add(pid, statics[i], false)
	}
	out := slices.Collect(maps.Values(resolved))
	slices.SortFunc(out, func(a, b CommandEntry) int {
		// ASCII '/' (47) > '$' (36)，反向比较使 "/" 稳定排在 "$" 之前。
		return cmp.Or(cmp.Compare(b.Prefix, a.Prefix), cmp.Compare(a.Name, b.Name), cmp.Compare(a.PluginID, b.PluginID))
	})
	return out
}

// ExecuteWithPlugin 按名（支持 "/name"、"$name" 或裸名 "name"）匹配外部插件命令并转发执行，
// 返回实际执行命令的插件 ID、执行响应、是否命中注册命令与错误。
func (h *CommandHub) ExecuteWithPlugin(ctx context.Context, name, args, sessionID, cwd string) (pluginID string, resp pluginapi.CommandExecResponse, found bool, err error) {
	prefix, cmdName := parseCommandName(name)
	if h == nil || cmdName == "" {
		return "", pluginapi.CommandExecResponse{}, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	target, matched, needsSync := h.lookupCommandTarget(prefix, cmdName)
	if !matched && needsSync && h.invoker != nil {
		_ = h.ListAll(ctx) // 首次直接调用未命中静态声明时兜底同步一次动态命令
		target, matched, _ = h.lookupCommandTarget(prefix, cmdName)
	}
	if !matched {
		return "", pluginapi.CommandExecResponse{}, false, nil
	}
	if h.invoker == nil {
		return target.PluginID, pluginapi.CommandExecResponse{}, true, pluginapi.NewError(pluginapi.CodeProcessExited, "command invoker unavailable")
	}
	resp, err = h.invoker.ExecCommand(ctx, target.PluginID, pluginapi.CommandExecRequest{
		Command: target.Name, Prefix: target.Prefix, Args: args, SessionID: strings.TrimSpace(sessionID), CWD: strings.TrimSpace(cwd),
	})
	return target.PluginID, resp, true, err
}

// Execute 按名（支持 "/name"、"$name" 或裸名 "name"）匹配外部插件命令并转发执行。
// 第二个返回值表示是否存在已注册外部插件声明该命令。
func (h *CommandHub) Execute(ctx context.Context, name, args, sessionID, cwd string) (pluginapi.CommandExecResponse, bool, error) {
	_, resp, found, err := h.ExecuteWithPlugin(ctx, name, args, sessionID, cwd)
	return resp, found, err
}

func (h *CommandHub) fetchDynamicCommands(ctx context.Context, pluginIDs []string, timeout time.Duration) map[string][]pluginapi.CommandDecl {
	if h.invoker == nil || len(pluginIDs) == 0 || ctx.Err() != nil {
		return nil
	}
	type cmdReply struct {
		pid   string
		decls []pluginapi.CommandDecl
		ok    bool
	}
	batchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ch := make(chan cmdReply, len(pluginIDs))
	for _, pid := range pluginIDs {
		go func(id string) {
			if resp, err := h.invoker.ListCommands(batchCtx, id); err == nil {
				ch <- cmdReply{pid: id, decls: normalizeCommandDecls(resp.Commands), ok: true}
			} else {
				ch <- cmdReply{pid: id}
			}
		}(pid)
	}
	results := make(map[string][]pluginapi.CommandDecl, len(pluginIDs))
	for range pluginIDs {
		select {
		case r := <-ch:
			if r.ok {
				results[r.pid] = r.decls
			}
		case <-batchCtx.Done():
			return results
		}
	}
	return results
}

func (h *CommandHub) lookupCommandTarget(prefix, cmdName string) (CommandEntry, bool, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	pluginIDs := slices.Sorted(maps.Keys(h.plugins))
	if len(pluginIDs) == 0 {
		return CommandEntry{}, false, false
	}
	prefixes := []string{prefix}
	if prefix == "" {
		prefixes = []string{"/", "$"}
	}
	needsSync := false
	for _, wantPrefix := range prefixes {
		for _, pid := range pluginIDs {
			pc := h.plugins[pid]
			needsSync = needsSync || !pc.synced
			for _, d := range pc.dynamic {
				if d.EffectivePrefix() == wantPrefix && d.Name == cmdName {
					return CommandEntry{PluginID: pid, Name: d.Name, Prefix: d.EffectivePrefix(), Title: d.Title, Description: d.Description, Usage: d.Usage, Dynamic: true}, true, needsSync
				}
			}
			for _, d := range pc.static {
				if d.EffectivePrefix() == wantPrefix && d.Name == cmdName {
					return CommandEntry{PluginID: pid, Name: d.Name, Prefix: d.EffectivePrefix(), Title: d.Title, Description: d.Description, Usage: d.Usage}, true, needsSync
				}
			}
		}
	}
	return CommandEntry{}, false, needsSync
}

func normalizeCommandDecls(decls []pluginapi.CommandDecl) []pluginapi.CommandDecl {
	out, idxByKey := make([]pluginapi.CommandDecl, 0, len(decls)), make(map[string]int, len(decls))
	for _, d := range decls {
		prefix, name := parseCommandName(d.Name)
		prefix = cmp.Or(strings.TrimSpace(d.Prefix), prefix, "/")
		if name == "" || (prefix != "/" && prefix != "$") {
			continue
		}
		clean := pluginapi.CommandDecl{Name: name, Prefix: prefix, Title: strings.TrimSpace(d.Title), Description: strings.TrimSpace(d.Description), Usage: strings.TrimSpace(d.Usage)}
		if idx, exists := idxByKey[prefix+name]; exists {
			out[idx] = clean
			continue
		}
		idxByKey[prefix+name] = len(out)
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseCommandName(raw string) (prefix, name string) {
	s := strings.TrimSpace(raw)
	if len(s) > 0 && (s[0] == '/' || s[0] == '$') {
		return s[:1], strings.TrimSpace(s[1:])
	}
	return "", s
}

// MentionResult 表示来自外部插件的单条 @ 提及候选项。
type MentionResult struct {
	PluginID, ID, Label, Description, InsertText, Kind string
}

// MentionHub 并发聚合全部已启用外部插件的 @ 提及候选，并严格施加 200ms 硬超时保护输入框流畅性。
type MentionHub struct {
	invoker CommandMentionInvoker
	mu      sync.RWMutex
	plugins map[string]struct{}
}

// NewMentionHub 创建外部插件 @ 提及查询中心。
func NewMentionHub(invoker CommandMentionInvoker) *MentionHub {
	return &MentionHub{invoker: invoker, plugins: make(map[string]struct{})}
}

// RegisterPlugin 将声明了 mentions 能力的外部插件加入并发候选查询列表。
func (h *MentionHub) RegisterPlugin(pluginID string) {
	if pid := strings.TrimSpace(pluginID); h != nil && pid != "" {
		h.mu.Lock()
		h.plugins[pid] = struct{}{}
		h.mu.Unlock()
	}
}

// UnregisterPlugin 移除外部插件的 @ 提及候选查询注册。
func (h *MentionHub) UnregisterPlugin(pluginID string) {
	if pid := strings.TrimSpace(pluginID); h != nil && pid != "" {
		h.mu.Lock()
		delete(h.plugins, pid)
		h.mu.Unlock()
	}
}

// Query 并发向所有已启用插件发起 mention.query，严格施加 200ms 硬超时（超时立即取消并丢弃慢插件），
// 将成功返回的候选按匹配相关性与确定性规则合并排序并截断至 limit。
func (h *MentionHub) Query(ctx context.Context, query, sessionID, cwd string, limit int) []MentionResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if h == nil || h.invoker == nil || ctx.Err() != nil {
		return nil
	}
	if limit <= 0 {
		limit = defaultMentionLimit
	}
	h.mu.RLock()
	pluginIDs := slices.Sorted(maps.Keys(h.plugins))
	h.mu.RUnlock()
	if len(pluginIDs) == 0 {
		return nil
	}

	queryCtx, cancel := context.WithTimeout(ctx, MentionHardTimeout)
	defer cancel()
	req := pluginapi.MentionQueryRequest{Query: strings.TrimSpace(query), SessionID: strings.TrimSpace(sessionID), CWD: strings.TrimSpace(cwd), Limit: limit}
	type mentionReply struct {
		pluginID string
		items    []pluginapi.MentionCandidate
		err      error
	}
	ch := make(chan mentionReply, len(pluginIDs))
	for _, pid := range pluginIDs {
		go func(pluginID string) {
			resp, err := h.invoker.QueryMention(queryCtx, pluginID, req)
			ch <- mentionReply{pluginID: pluginID, items: resp.Items, err: err}
		}(pid)
	}

	var merged []MentionResult
	seen := make(map[string]struct{})
collect:
	for range pluginIDs {
		select {
		case reply := <-ch:
			if reply.err != nil {
				continue
			}
			for _, item := range reply.items {
				id, label := strings.TrimSpace(item.ID), strings.TrimSpace(item.Label)
				if label = cmp.Or(label, id); label == "" {
					continue
				}
				key := reply.pluginID + "\x00" + cmp.Or(id, "label:"+label)
				if _, dup := seen[key]; !dup {
					seen[key] = struct{}{}
					merged = append(merged, MentionResult{
						PluginID: reply.pluginID, ID: id, Label: label,
						Description: strings.TrimSpace(item.Description), InsertText: strings.TrimSpace(item.InsertText), Kind: strings.TrimSpace(item.Kind),
					})
				}
			}
		case <-queryCtx.Done():
			break collect
		}
	}
	return sortAndTruncateMentions(merged, req.Query, limit)
}

func sortAndTruncateMentions(items []MentionResult, query string, limit int) []MentionResult {
	if len(items) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	rank := func(it MentionResult) int {
		if q == "" {
			return 0
		}
		l, id := strings.ToLower(it.Label), strings.ToLower(it.ID)
		switch {
		case l == q || id == q:
			return 0
		case strings.HasPrefix(l, q) || strings.HasPrefix(id, q):
			return 1
		case strings.Contains(l, q) || strings.Contains(id, q) || strings.Contains(strings.ToLower(it.Description), q):
			return 2
		default:
			return 3
		}
	}
	slices.SortFunc(items, func(a, b MentionResult) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)), cmp.Compare(a.PluginID, b.PluginID), cmp.Compare(a.ID, b.ID))
	})
	if len(items) > limit {
		return items[:limit]
	}
	return items
}
