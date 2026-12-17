// commands.go 实现无锁非阻塞的外部插件命令（/ 与 $）、CmdK、引擎斜杠命令与 @ 提及缓存桥接器 Commands。
package actions

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/ui/tokens/icons"
)

const (
	extCommandCacheTTL     = 2 * time.Second
	extCommandFetchTimeout = 2 * time.Second
	extCommandExecTimeout  = 15 * time.Second
	extMentionCacheTTL     = 2 * time.Second
	extMentionDebounce     = 60 * time.Millisecond
	extMentionQueryTimeout = 500 * time.Millisecond
)

type extCmdSnapshot struct {
	at      time.Time
	epoch   uint64
	entries []extproviders.CommandEntry
}

type extMentionSnapshot struct {
	key   string
	epoch uint64
	seq   uint64
	at    time.Time
	items []stateplugins.MentionItem
}

type extMentionReq struct {
	key   string
	epoch uint64
	at    time.Time
}

// Commands 无锁管理外部插件斜杠命令、美元命令、CmdK 项与 @ 提及查询缓存。
// 目录失效时递增代际号并通过 CAS 拒收过期异步回填；外部插件请求 autoSubmit 时降级仅写入原目标草稿。
type Commands struct {
	host          *Host
	cmdCache      atomic.Pointer[extCmdSnapshot]
	cmdEpoch      atomic.Uint64
	cmdFetchEpoch atomic.Uint64
	mentionCache  atomic.Pointer[extMentionSnapshot]
	mentionIssued atomic.Pointer[extMentionReq]
	mentionEpoch  atomic.Uint64
	mentionSeq    atomic.Uint64
	mentionVer    atomic.Uint64
	closed        atomic.Bool

	// mentionDebounce 默认为 60ms，仅由包内单测覆写以消除时间抖动。
	mentionDebounce time.Duration
}

func newCommands(host *Host) *Commands {
	c := &Commands{
		host:            host,
		mentionDebounce: extMentionDebounce,
	}
	// 初值设为 1，使 cmdFetchEpoch==0 明确代表“尚无进行中的拉取”。
	c.cmdEpoch.Store(1)
	c.mentionEpoch.Store(1)
	return c
}

func (c *Commands) close() {
	if c == nil {
		return
	}
	c.closed.Store(true)
	c.Invalidate()
}

// Invalidate 在插件目录变更时递增命令与提及代际号并清空过期缓存，
// 确保此前在途的旧异步拉取返回时自动丢弃，不覆写新版本缓存。可安全在任意线程调用。
func (c *Commands) Invalidate() {
	if c == nil {
		return
	}
	newCmdEpoch := c.cmdEpoch.Add(1)
	for {
		cur := c.cmdCache.Load()
		if cur == nil || cur.epoch >= newCmdEpoch {
			break
		}
		if c.cmdCache.CompareAndSwap(cur, nil) {
			break
		}
	}
	newMentionEpoch := c.mentionEpoch.Add(1)
	// 同时递增 mentionSeq，使尚未进入查询或刚完成查询的旧提及协程在落盘前立刻判过期。
	c.mentionSeq.Add(1)
	for {
		cur := c.mentionCache.Load()
		if cur == nil || cur.epoch >= newMentionEpoch {
			break
		}
		if c.mentionCache.CompareAndSwap(cur, nil) {
			break
		}
	}
	for {
		cur := c.mentionIssued.Load()
		if cur == nil || cur.epoch >= newMentionEpoch {
			break
		}
		if c.mentionIssued.CompareAndSwap(cur, nil) {
			break
		}
	}
	c.mentionVer.Add(1)
}

// HasCommandProviders 报告当前插件运行时是否具备外部命令提供者中心。
func (c *Commands) HasCommandProviders() bool {
	if c == nil || c.host == nil || c.closed.Load() {
		return false
	}
	rt := c.host.pluginRT()
	return rt != nil && rt.CommandHub() != nil
}

// HasMentionProviders 报告当前插件运行时是否具备外部 @ 提及提供者中心。
func (c *Commands) HasMentionProviders() bool {
	if c == nil || c.host == nil || c.closed.Load() {
		return false
	}
	rt := c.host.pluginRT()
	return rt != nil && rt.MentionHub() != nil
}

// MentionRevision 返回当前 @ 提及缓存单调版本号，供输入框补全响应式感知异步回填与目录失效。
func (c *Commands) MentionRevision() uint64 {
	if c == nil {
		return 0
	}
	return c.mentionVer.Load()
}

// HasSlashCommand 检查当前缓存的外部命令列表中是否存在指定斜杠命令。
func (c *Commands) HasSlashCommand(name string) bool {
	return c.HasCommand("/", name)
}

// HasDollarCommand 检查当前缓存的外部命令列表中是否存在指定美元命令。
func (c *Commands) HasDollarCommand(name string) bool {
	return c.HasCommand("$", name)
}

// HasCommand 按前缀与命令名（或带前缀全名）检查外部命令是否存在。
func (c *Commands) HasCommand(prefix, name string) bool {
	raw := strings.TrimSpace(name)
	clean := strings.TrimLeft(raw, "/$")
	if clean == "" {
		return false
	}
	for _, e := range c.listCommands() {
		if strings.EqualFold(e.FullName(), raw) || (e.Prefix == prefix && strings.EqualFold(e.Name, clean)) {
			return true
		}
	}
	return false
}

func (c *Commands) listCommands() []extproviders.CommandEntry {
	if c == nil || c.host == nil || c.closed.Load() {
		return nil
	}
	pluginRT := c.host.pluginRT()
	if pluginRT == nil || pluginRT.CommandHub() == nil {
		return nil
	}
	epoch := c.cmdEpoch.Load()
	snap := c.cmdCache.Load()
	if snap != nil && snap.epoch == epoch && time.Since(snap.at) < extCommandCacheTTL {
		return snap.entries
	}
	rt := c.host.rt
	if rt != nil {
		prev := c.cmdFetchEpoch.Load()
		if prev != epoch && c.cmdFetchEpoch.CompareAndSwap(prev, epoch) {
			hub := pluginRT.CommandHub()
			workCtx := c.host.workCtx()
			app := c.host.deps.App
			rt.Spawn(func() {
				defer c.cmdFetchEpoch.CompareAndSwap(epoch, 0)
				if c.closed.Load() || workCtx.Err() != nil {
					return
				}
				ctx, cancel := context.WithTimeout(workCtx, extCommandFetchTimeout)
				defer cancel()
				list := hub.ListAll(ctx)
				// 因为目录失效或宿主关闭后旧拉取结果已过期，所以回填前必须核对 epoch 仍未变化。
				if c.closed.Load() || ctx.Err() != nil || c.cmdEpoch.Load() != epoch {
					return
				}
				nextSnap := &extCmdSnapshot{at: time.Now(), epoch: epoch, entries: list}
				stored := false
				for {
					if c.closed.Load() || c.cmdEpoch.Load() != epoch {
						return
					}
					cur := c.cmdCache.Load()
					if cur != nil && cur.epoch > epoch {
						return
					}
					if c.cmdCache.CompareAndSwap(cur, nextSnap) {
						stored = true
						break
					}
				}
				if stored && app != nil && !c.closed.Load() {
					rt.Dispatch(func() {
						if c.closed.Load() {
							return
						}
						app.Signals.Notify(kit.DomainComposer, kit.DomainPlugins)
					})
				}
			})
		}
	}
	if snap != nil && snap.epoch == epoch {
		return snap.entries
	}
	return nil
}

func (c *Commands) filterCommands(prefix string) (out []commands.Entry) {
	for _, e := range c.listCommands() {
		if e.Prefix == prefix {
			out = append(out, commands.Entry{
				Name:         e.Name,
				Description:  cmp.Or(e.Description, e.Title),
				ArgumentHint: e.Usage,
				Source:       e.PluginID,
			})
		}
	}
	return out
}

// SlashCommands 返回当前缓存的全部外部插件斜杠（/）命令条目。
func (c *Commands) SlashCommands(_ locales.Messages) []commands.Entry {
	return c.filterCommands("/")
}

// DollarCommands 返回当前缓存的全部外部插件美元（$）命令条目。
func (c *Commands) DollarCommands(_ locales.Messages) []commands.Entry {
	return c.filterCommands("$")
}

// EngineSlashCommands 查询指定外部引擎在目标工作目录下声明的斜杠命令列表。
func (c *Commands) EngineSlashCommands(agentID, cwd string) []commands.Entry {
	if c == nil || c.host == nil || c.closed.Load() {
		return nil
	}
	if rt := c.host.pluginRT(); rt != nil {
		return MapEngineSlashCommands(rt.EngineSlashCommandsForCWD(agentID, cwd))
	}
	return nil
}

// MapEngineSlashCommands 将插件协议层引擎斜杠命令 DTO 转换为核心命令补全条目切片。
func MapEngineSlashCommands(raw []pluginapi.EngineSlashCommand) []commands.Entry {
	if len(raw) == 0 {
		return nil
	}
	out := make([]commands.Entry, len(raw))
	for i, item := range raw {
		out[i] = commands.Entry{
			Name:         item.Name,
			Description:  item.Description,
			ArgumentHint: item.ArgumentHint,
		}
	}
	return out
}

// CmdKEntries 将当前缓存的外部命令投影为 Cmd+K 命令面板条目（须在 UI 主线程调用）。
func (c *Commands) CmdKEntries(sessionID string, _ locales.Messages) (out []stateplugins.PluginCmdKEntry) {
	if c == nil || c.host == nil || c.closed.Load() {
		return nil
	}
	names := map[string]string{}
	if pluginRT := c.host.pluginRT(); pluginRT != nil {
		for _, cat := range pluginRT.CatalogSnapshot() {
			names[cat.ID] = cmp.Or(strings.TrimSpace(cat.Name), cat.ID)
		}
	}
	for _, e := range c.listCommands() {
		item := e
		out = append(out, buildExternalCmdKEntry(item, names[item.PluginID], func() {
			c.executeExternalCommand(sessionID, item, "")
		}))
	}
	return out
}

// ExecuteSlashCommand 匹配并异步执行指定外部插件斜杠（/）命令（须在 UI 主线程调用）。
func (c *Commands) ExecuteSlashCommand(sessionID, name, args string) bool {
	return c.matchAndExecute(sessionID, "/", name, args)
}

// ExecuteDollarCommand 匹配并异步执行指定外部插件美元（$）命令（须在 UI 主线程调用）。
func (c *Commands) ExecuteDollarCommand(sessionID, name, args string) bool {
	return c.matchAndExecute(sessionID, "$", name, args)
}

func (c *Commands) matchAndExecute(sessionID, prefix, name, args string) bool {
	raw := strings.TrimSpace(name)
	clean := strings.TrimLeft(raw, "/$")
	if clean == "" {
		return false
	}
	for _, e := range c.listCommands() {
		if strings.EqualFold(e.FullName(), raw) || (e.Prefix == prefix && strings.EqualFold(e.Name, clean)) {
			return c.executeExternalCommand(sessionID, e, args)
		}
	}
	return false
}

func (c *Commands) executeExternalCommand(sessionID string, entry extproviders.CommandEntry, args string) bool {
	fullName := entry.FullName()
	if c == nil || c.host == nil || c.closed.Load() || fullName == "" {
		return false
	}
	rt := c.host.rt
	pluginRT := c.host.pluginRT()
	if rt == nil || c.host.deps.App == nil || pluginRT == nil || pluginRT.CommandHub() == nil {
		return false
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), c.host.activeSessionIDOnUI())
	app := c.host.deps.App
	target := app.DraftTarget(sid)
	_, known := app.FindSession(sid)
	known = known || app.Views[sid] != nil
	// 首次按需激活也会刷新目录，执行结果只与所属插件的启停和实例代际绑定。
	epoch := pluginRT.PluginStateEpoch(entry.PluginID)
	generation := pluginRT.InstanceGen(entry.PluginID)
	cwd := c.host.sessionCWDOnUI(sid)
	hub := pluginRT.CommandHub()
	workCtx := c.host.workCtx()
	rt.Spawn(func() {
		if c.closed.Load() || workCtx.Err() != nil {
			return
		}
		cmdCtx, cancel := context.WithTimeout(workCtx, extCommandExecTimeout)
		execPluginID, resp, found, err := hub.ExecuteWithPlugin(cmdCtx, fullName, args, sid, cwd)
		cancel()
		if c.closed.Load() || !found || execPluginID != entry.PluginID {
			return
		}
		if generation == 0 {
			generation = pluginRT.InstanceGen(execPluginID)
		}
		rt.Dispatch(func() {
			if c.closed.Load() || c.host.pluginRT() != pluginRT || pluginRT.IsClosed() {
				return
			}
			if pluginRT.PluginStateEpoch(execPluginID) != epoch || pluginRT.InstanceGen(execPluginID) != generation {
				return
			}
			if sid != "" && known {
				if _, exists := app.FindSession(sid); !exists && app.Views[sid] == nil {
					return
				}
			}
			c.applyCommandExecResultOnUI(fullName, target, execPluginID, resp, err)
		})
	})
	return true
}

func (c *Commands) applyCommandExecResultOnUI(
	fullName string, target state.DraftTarget, execPluginID string,
	resp pluginapi.CommandExecResponse,
	err error,
) {
	if err != nil {
		c.host.pushToastOnUI(ui.Toast{Title: fmt.Sprintf("%s: %v", fullName, err), Type: "error"})
		return
	}
	var cmdMeta struct {
		AutoSubmit bool   `json:"autoSubmit"`
		ToastType  string `json:"toastType"`
	}
	if len(resp.Data) > 0 {
		// 非结构化命令载荷允许忽略可选元信息字段，只取识别出的 autoSubmit/toastType。
		_ = json.Unmarshal(resp.Data, &cmdMeta)
	}
	if p := strings.TrimSpace(resp.Prompt); p != "" {
		// 仅内置来源（Origin=="builtin"）允许 autoSubmit 直发；外部来源一律降级写入原目标草稿（A014）。
		sid := target.SessionID
		app := c.host.deps.App
		// 空 ID 只在原项目的空白页仍处于活动态时可直发，避免迟到结果覆盖新会话。
		sameTarget := sid != "" || (app.ActiveSessionID() == "" && app.CurrentID == "" && app.DraftTarget("") == target)
		if cmdMeta.AutoSubmit && sameTarget && c.isBuiltinPlugin(execPluginID) {
			if c.host.deps.SendToSession == nil {
				c.host.pushToastOnUI(ui.Toast{Title: fmt.Sprintf("%s: turn controller unavailable", fullName), Type: "error"})
				return
			}
			if _, sendErr := c.host.deps.SendToSession(sid, p, commands.DeliveryDefault); sendErr != nil {
				c.host.pushToastOnUI(ui.Toast{Title: fmt.Sprintf("%s: %v", fullName, sendErr), Type: "error"})
				return
			}
		} else if c.host.deps.ApplyComposerDraft != nil {
			c.host.deps.ApplyComposerDraft(target, p, true, nil)
		}
	}
	c.ApplyExternalCommandData(execPluginID, resp.Data)
	c.ApplyExternalCommandOpenPage(execPluginID, resp.Data)
	if out := strings.TrimSpace(resp.Output); out != "" {
		c.host.pushToastOnUI(ui.Toast{Title: out, Type: normalizeCommandToastType(cmdMeta.ToastType)})
	}
}

// ApplyExternalCommandData 在外部纯契约命令返回 panelSlotId 载荷时唤起归属该插件的右侧面板（须在 UI 主线程调用）。
func (c *Commands) ApplyExternalCommandData(pluginID string, raw json.RawMessage) {
	pid := strings.TrimSpace(pluginID)
	var payload map[string]any
	if c == nil || c.host == nil || pid == "" || len(raw) == 0 || json.Unmarshal(raw, &payload) != nil {
		return
	}
	slotID, _ := payload["panelSlotId"].(string)
	slotID = strings.TrimSpace(slotID)
	if slotID == "" {
		return
	}
	if c.host.deps.HandleSubagentPanelToggle != nil && c.host.deps.HandleSubagentPanelToggle(pid, slotID, payload) {
		return
	}
	if c.host.deps.HandleSideChatOpenPanel != nil && c.host.deps.HandleSideChatOpenPanel(pid, slotID, payload, map[string]any{}) {
		return
	}
	if c.host.deps.HandleCollabSubsessionOpenPanel != nil && c.host.deps.HandleCollabSubsessionOpenPanel(pid, slotID, payload, map[string]any{}) {
		return
	}
	if strings.ContainsAny(slotID, ": \t\r\n") {
		return
	}
	if extUI := c.host.extUI(); extUI != nil {
		extKind := "ext:" + pid + ":" + slotID
		if extUI.HasPanelKind(extKind) && c.host.deps.LaunchPanelKind != nil {
			c.host.deps.LaunchPanelKind(state.PanelTabKind(extKind))
		}
	}
}

// ApplyExternalCommandOpenPage 处理插件命令响应中显式声明的 pageId（action=open_page），
// 仅放行命令实际执行插件自身已注册的活动栏独立页，杜绝跨插件跳转越权（须在 UI 主线程调用）。
func (c *Commands) ApplyExternalCommandOpenPage(pluginID string, raw json.RawMessage) {
	pid := strings.TrimSpace(pluginID)
	if c == nil || c.host == nil || pid == "" || len(raw) == 0 {
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	action, _ := payload["action"].(string)
	if !strings.EqualFold(strings.TrimSpace(action), "open_page") {
		return
	}
	pageID, _ := payload["pageId"].(string)
	pageID = strings.TrimSpace(pageID)
	if pageID == "" {
		return
	}
	if c.host.OpenHostRailPageIfRegistered(pid, pageID) {
		c.host.dismissOverlaysAfterRailPageOpen()
	}
}

// MentionItems 无阻塞返回匹配当前查询的外部插件 @ 提及候选，并防抖发起后台查询。
// 目录失效或新查询到来时自动丢弃旧提及结果，保证缓存始终保持最新版本。
func (c *Commands) MentionItems(req stateplugins.MentionQuery, _ locales.Messages) []stateplugins.MentionItem {
	if c == nil || c.host == nil || c.closed.Load() {
		return nil
	}
	pluginRT := c.host.pluginRT()
	if pluginRT == nil || pluginRT.MentionHub() == nil {
		return nil
	}
	epoch := c.mentionEpoch.Load()
	key := req.Query + "\x00" + req.SessionID + "\x00" + req.CWD
	snap := c.mentionCache.Load()
	if snap != nil && snap.epoch == epoch && snap.key == key && time.Since(snap.at) < extMentionCacheTTL {
		return snap.items
	}
	rt := c.host.rt
	issued := c.mentionIssued.Load()
	needFetch := rt != nil && (issued == nil || issued.epoch != epoch || issued.key != key || time.Since(issued.at) >= extMentionCacheTTL)
	if needFetch {
		c.mentionIssued.Store(&extMentionReq{key: key, epoch: epoch, at: time.Now()})
		seq := c.mentionSeq.Add(1)
		hub := pluginRT.MentionHub()
		workCtx := c.host.workCtx()
		app := c.host.deps.App
		debounce := cmp.Or(c.mentionDebounce, extMentionDebounce)
		q := req.Query
		sid := req.SessionID
		cwd := req.CWD
		rt.Spawn(func() {
			timer := time.NewTimer(debounce)
			defer timer.Stop()
			select {
			case <-workCtx.Done():
				return
			case <-timer.C:
			}
			if c.closed.Load() || c.mentionEpoch.Load() != epoch || c.mentionSeq.Load() != seq {
				return
			}
			ctx, cancel := context.WithTimeout(workCtx, extMentionQueryTimeout)
			defer cancel()
			raw := hub.Query(ctx, q, sid, cwd, 25)
			// 目录失效会递增 mentionEpoch 与 mentionSeq，此处严格校验避免旧提及回填覆盖新状态（A013）。
			if c.closed.Load() || ctx.Err() != nil || c.mentionEpoch.Load() != epoch || c.mentionSeq.Load() != seq {
				return
			}
			items := make([]stateplugins.MentionItem, 0, len(raw))
			for _, r := range raw {
				items = append(items, stateplugins.MentionItem{
					ID:         "ext:" + r.PluginID + ":" + cmp.Or(r.ID, r.Label),
					InsertText: cmp.Or(r.InsertText, "@"+r.Label),
					Title:      r.Label,
					Subtitle:   cmp.Or(r.Description, r.PluginID),
					Category:   cmp.Or(r.Kind, r.PluginID),
					Icon:       icons.Puzzle,
					Priority:   100,
				})
			}
			nextSnap := &extMentionSnapshot{key: key, epoch: epoch, seq: seq, at: time.Now(), items: items}
			stored := false
			for {
				if c.closed.Load() || c.mentionEpoch.Load() != epoch || c.mentionSeq.Load() != seq {
					return
				}
				cur := c.mentionCache.Load()
				if cur != nil && (cur.epoch > epoch || (cur.epoch == epoch && cur.seq > seq)) {
					return
				}
				if c.mentionCache.CompareAndSwap(cur, nextSnap) {
					stored = true
					break
				}
			}
			if stored {
				c.mentionVer.Add(1)
				if app != nil && !c.closed.Load() {
					rt.Dispatch(func() {
						if c.closed.Load() {
							return
						}
						app.Signals.Notify(kit.DomainComposer)
					})
				}
			}
		})
	}
	if snap != nil && snap.epoch == epoch && snap.key == key {
		return snap.items
	}
	return nil
}

func (c *Commands) isBuiltinPlugin(pluginID string) bool {
	if c == nil || c.host == nil || strings.TrimSpace(pluginID) == "" {
		return false
	}
	e, ok := pluginCatalogEntry(c.host.pluginRT(), strings.TrimSpace(pluginID))
	return ok && strings.TrimSpace(e.Origin) == "builtin"
}

func buildExternalCmdKEntry(item extproviders.CommandEntry, pluginName string, run func()) stateplugins.PluginCmdKEntry {
	group := cmp.Or(strings.TrimSpace(pluginName), item.PluginID)
	ic := icons.Terminal
	if meta, ok := builtinPluginMeta[item.PluginID]; ok && meta.icon != nil {
		ic = meta.icon
	}
	seen := map[string]struct{}{}
	kws := make([]string, 0, 7)
	for _, raw := range []string{item.Name, item.FullName(), item.Title, item.Description, item.Usage, group, item.PluginID} {
		if v := strings.TrimSpace(raw); v != "" {
			if _, dup := seen[v]; !dup {
				seen[v] = struct{}{}
				kws = append(kws, v)
			}
		}
	}
	return stateplugins.PluginCmdKEntry{
		ID:       "ext-cmd:" + item.PluginID + ":" + item.FullName(),
		Group:    group,
		Title:    cmp.Or(item.Title, item.FullName()),
		Subtitle: cmp.Or(item.Description, item.Usage, group),
		Keywords: kws,
		Icon:     ic,
		Run:      run,
	}
}

func normalizeCommandToastType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "error", "warning", "success":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "info"
	}
}
