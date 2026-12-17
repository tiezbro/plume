// role_policy.go 实现协作子会话的无锁角色工具策略表 RolePolicyStore、提示词 Hook、专属 Owner 隔离与工具过滤器合成。
package collab

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"

	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/session"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/plugin/runtime/capext"
)

// RolePolicyHookName 是角色策略提示词与只读态 Hook 在 agent.Registry 中的唯一命名与命名空间标识。
const RolePolicyHookName = "plume.collab.role-policy"

// RolePolicyStore 以纯 string 键 sync.Map 维护子会话角色工具边界与附加系统提示词（零互斥锁、无 UI 指针键）。
type RolePolicyStore struct {
	policies sync.Map // sessionID(string) -> capext.RoleToolPolicy
}

// NewRolePolicyStore 构造空的无锁角色策略表。
func NewRolePolicyStore() *RolePolicyStore {
	return &RolePolicyStore{}
}

// Apply 登记或覆盖指定子会话的角色工具策略，同时满足 capext.CollabSubsessionConfig.ApplyRolePolicy 签名。
func (s *RolePolicyStore) Apply(_ context.Context, policy capext.RoleToolPolicy) error {
	if sid := strings.TrimSpace(policy.SessionID); s != nil && sid != "" {
		policy.SessionID = sid
		s.policies.Store(sid, policy)
	}
	return nil
}

// Clear 移除指定子会话的角色工具策略，同时满足 capext.CollabSubsessionConfig.ClearRolePolicy 签名。
func (s *RolePolicyStore) Clear(_ context.Context, sessionID string) error {
	if sid := strings.TrimSpace(sessionID); s != nil && sid != "" {
		s.policies.Delete(sid)
	}
	return nil
}

// ClearAll 清空当前策略表中的全部会话策略，供运行时解绑与宿主退出调用。
func (s *RolePolicyStore) ClearAll() {
	if s == nil {
		return
	}
	s.policies.Clear()
}

// Has 报告指定子会话当前是否已登记角色工具策略。
func (s *RolePolicyStore) Has(sessionID string) bool {
	_, ok := s.Lookup(sessionID)
	return ok
}

// Lookup 查询指定子会话当前生效的角色工具策略。
func (s *RolePolicyStore) Lookup(sessionID string) (capext.RoleToolPolicy, bool) {
	if sid := strings.TrimSpace(sessionID); s != nil && sid != "" {
		if raw, ok := s.policies.Load(sid); ok {
			pol, valid := raw.(capext.RoleToolPolicy)
			return pol, valid
		}
	}
	return capext.RoleToolPolicy{}, false
}

// WrapToolFilter 在基础过滤器之上叠加专属 Owner 隔离、角色黑白名单（拒绝优先、完整名/短名匹配）与只读策略例外。
func (s *RolePolicyStore) WrapToolFilter(base agent.SessionToolFilter, store *session.Store) agent.SessionToolFilter {
	return func(sessionID string, t agent.Tool) bool {
		if base != nil && !base(sessionID, t) {
			return false
		}
		if t != nil && !collabOwnerScopedToolAllowed(store, sessionID, t) {
			return false
		}
		if t == nil {
			return true
		}
		pol, ok := s.Lookup(sessionID)
		if !ok {
			// 受限会话在宿主重启或 ClearAll 后策略缺失时必须 fail-closed，拒绝暴露全部工具。
			return !isRestrictedSession(store, sessionID)
		}
		name := strings.ToLower(strings.TrimSpace(t.Definition().Name))
		shortName := name[strings.LastIndex(name, "/")+1:]
		if matchesPolicyToolList(pol.ToolDenylist, name, shortName) {
			return false
		}
		if (pol.StrictAllowlist || len(pol.ToolAllowlist) > 0) && !matchesPolicyToolList(pol.ToolAllowlist, name, shortName) {
			return false
		}
		return !pol.ReadOnly || t.ReadOnly() || shortName == collabsubagents.ToolYield || shortName == "todo_write"
	}
}

func matchesPolicyToolList(list []string, fullName, shortName string) bool {
	return slices.ContainsFunc(list, func(item string) bool {
		n := strings.ToLower(strings.TrimSpace(item))
		return n != "" && (n == fullName || n == shortName)
	})
}

type rolePolicyPromptHook struct {
	store *RolePolicyStore
}

func (h rolePolicyPromptHook) StaticPromptSections(ctx agent.PromptHookContext) []prompt.Section {
	pol, ok := h.store.Lookup(ctx.SessionID)
	if !ok || strings.TrimSpace(pol.SystemPromptAppend) == "" {
		return nil
	}
	return []prompt.Section{{
		ID:       "collab:role-policy:" + cmp.Or(strings.TrimSpace(pol.Role), "subagent"),
		Category: "role",
		Text:     strings.TrimSpace(pol.SystemPromptAppend),
	}}
}

func (rolePolicyPromptHook) DynamicPromptSections(agent.PromptHookContext) []prompt.Section {
	return nil
}

// AgentHook 返回挂入 agent.Registry 的角色提示词与只读会话判定 Hook。
func (s *RolePolicyStore) AgentHook() agent.Hook {
	return s.AgentHookWithStore(nil)
}

// AgentHookWithStore 返回带会话库校验的角色提示词与只读会话判定 Hook；受限会话策略缺失时默认按只读 fail-closed。
func (s *RolePolicyStore) AgentHookWithStore(store *session.Store) agent.Hook {
	return agent.Hook{
		Name:       RolePolicyHookName,
		Order:      15,
		PromptHook: rolePolicyPromptHook{store: s},
		SessionReadOnly: func(sessionID string) bool {
			pol, ok := s.Lookup(sessionID)
			if !ok {
				return isRestrictedSession(store, sessionID)
			}
			return pol.ReadOnly
		},
	}
}

func isRestrictedSession(store *session.Store, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if store == nil || sid == "" {
		return false
	}
	sum, err := store.Get(context.Background(), sid)
	return err == nil && sum.Restricted
}

// collabOwnerScopedToolAllowed 对专属隐藏会话归属工具执行双向 fail-closed 隔离：
// 1) plume.side-chat 与 plume.ssh 插件工具仅允许在已证实匹配 Owner 的会话内暴露，Owner 缺失或查库失败默认拒绝；
// 2) plume.ssh 远端运维会话屏蔽本机 bash/powershell，避免助手绕过 SSH 插件访问本机 Shell。
func collabOwnerScopedToolAllowed(store *session.Store, sessionID string, t agent.Tool) bool {
	if t == nil {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(t.Definition().Name))
	shortName := name[strings.LastIndex(name, "/")+1:]
	pluginID := ""
	if mt, ok := t.(interface{ Meta() prompt.ToolMeta }); ok {
		pluginID = strings.ToLower(strings.TrimSpace(mt.Meta().Plugin))
	}
	wantOwner := ""
	switch {
	case pluginID == collabsidechat.PluginID || strings.HasPrefix(name, collabsidechat.PluginID+"/"),
		pluginID == "" && slices.Contains([]string{
			collabsidechat.ToolReadMainChat,
			collabsidechat.ToolControlMain,
			collabsidechat.ToolDispatchTask,
			collabsidechat.ToolSendToSession,
		}, shortName):
		wantOwner = collabsidechat.PluginID
	case pluginID == "plume.ssh" || strings.HasPrefix(name, "plume.ssh/"),
		pluginID == "" && slices.Contains([]string{"ssh_sessions", "ssh_connect", "ssh_run"}, shortName):
		wantOwner = "plume.ssh"
	}
	sid := strings.TrimSpace(sessionID)
	if wantOwner != "" {
		// 因为归属无法证实时必须遵守 fail-closed，所以空存储、空会话 ID 或查库失败均拒绝暴露专属工具。
		if store == nil || sid == "" {
			return false
		}
		sum, err := store.Get(context.Background(), sid)
		return err == nil && strings.EqualFold(strings.TrimSpace(sum.Owner), wantOwner)
	}
	if store != nil && sid != "" && pluginID == "" && (shortName == "bash" || shortName == "powershell") {
		if sum, err := store.Get(context.Background(), sid); err == nil && strings.EqualFold(strings.TrimSpace(sum.Owner), "plume.ssh") {
			return false
		}
	}
	return true
}

// ModelHarnessID 返回外部引擎模型的归属引擎标识；原生直连模型返回空串。
func ModelHarnessID(m state.ComposerModel) string {
	if !m.EngineMeta().IsExternalEngine() {
		return ""
	}
	return cmp.Or(strings.TrimSpace(m.AgentID), strings.TrimSpace(m.PluginID), strings.TrimSpace(m.ProviderID))
}
