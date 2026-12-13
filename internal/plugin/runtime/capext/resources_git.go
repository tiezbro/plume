// resources_git.go 实现自定义只读 scheme:// 资源动态注册/注销及会话变更追踪与撤销能力处理器。
// 由 model_media_ext.go 中的 registerModelMediaExtHandlers 统一装配至 capimpl.Router，并与 workspace_git.go 协同。
package capext

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"
	"weak"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/workspace/resources"
	"plume/internal/plugin/host/capgate"
)

const extMaxSchemeDescRunes = 256

// extRouterSlotBook 仅保存挂在 *resources.Router 上的可复用槽位表（不反向持有 router 强引用），
// 使二次 BindExtendedCapabilities 重建 capext 处理器时可继承既有协议归属并支持热禁用注销。
type extRouterSlotBook struct {
	mu    sync.Mutex
	slots map[string]*extPluginSchemeSlot
}

var (
	extRouterBooksMu sync.Mutex
	extRouterBooks   = map[weak.Pointer[resources.Router]]*extRouterSlotBook{}
)

func acquireExtRouterSlotBook(router *resources.Router) *extRouterSlotBook {
	if router == nil {
		return &extRouterSlotBook{slots: make(map[string]*extPluginSchemeSlot)}
	}
	key := weak.Make(router)
	extRouterBooksMu.Lock()
	defer extRouterBooksMu.Unlock()
	if existing := extRouterBooks[key]; existing != nil {
		return existing
	}
	book := &extRouterSlotBook{slots: make(map[string]*extPluginSchemeSlot)}
	extRouterBooks[key] = book
	runtime.AddCleanup(router, func(k weak.Pointer[resources.Router]) {
		extRouterBooksMu.Lock()
		delete(extRouterBooks, k)
		extRouterBooksMu.Unlock()
	}, key)
	return book
}

func (g *extGateway) registerResourceGitHandlers() {
	reg := &extResourceRegistry{
		router: g.deps.Resources,
		bridge: g.deps.ResourceBridge,
		book:   acquireExtRouterSlotBook(g.deps.Resources),
	}
	registerAudited(g.r, g.deps, pluginapi.CapResourcesRegister, reg.handle)
	registerAudited(g.r, g.deps, pluginapi.CapWorkspaceGit, g.handleWorkspaceGit)
	registerAudited(g.r, g.deps, pluginapi.CapChangesInclude, g.handleChanges)
	registerAudited(g.r, g.deps, pluginapi.CapChangesManage, g.handleChanges)
}

// extPluginSchemeSlot 以只读包装槽挂载到 *resources.Router，支持按插件归属停用与重注册。
type extPluginSchemeSlot struct {
	mu                               sync.RWMutex
	scheme, ownerPlugin, description string
	active                           bool
	bridge                           ResourceBridge
}

func (s *extPluginSchemeSlot) snapshot() (owner, desc string, bridge ResourceBridge, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ownerPlugin, s.description, s.bridge, s.active && s.bridge != nil
}

func (s *extPluginSchemeSlot) asHandler() resources.Handler {
	return resources.ReadOnly(&resources.FuncHandler{
		SchemeName: s.scheme,
		Desc:       s.description,
		ListFn: func(ctx context.Context, _ resources.Scope) ([]resources.Entry, error) {
			owner, _, bridge, ok := s.snapshot()
			if !ok {
				return nil, fmt.Errorf("%w: %s", resources.ErrUnknownScheme, s.scheme)
			}
			raw, err := bridge.ListResources(ctx, owner, s.scheme, "")
			if err != nil {
				return nil, err
			}
			return extDecodeResourceEntries(raw)
		},
		ResolveFn: func(ctx context.Context, parsed resources.ParsedURL, _ resources.Scope) (resources.Resource, error) {
			owner, desc, bridge, ok := s.snapshot()
			if !ok {
				return resources.Resource{}, fmt.Errorf("%w: %s", resources.ErrUnknownScheme, s.scheme)
			}
			uri := parsed.Scheme + "://" + parsed.Path
			mt, content, err := bridge.ReadResource(ctx, owner, uri)
			if err != nil {
				return resources.Resource{}, err
			}
			return resources.Resource{
				URL: uri, Content: string(content), ContentType: pickFirst(mt, "text/plain"),
				Label: desc, Origin: resources.OriginPlugin(owner),
			}, nil
		},
	})
}

type extResourceRegistry struct {
	router *resources.Router
	bridge ResourceBridge
	book   *extRouterSlotBook
}

func (reg *extResourceRegistry) handle(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	var in struct{ Action, Scheme, Description string }
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	pluginID := strings.TrimSpace(req.Caller.PluginID)
	if pluginID == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "missing caller pluginId")
	}
	scheme, err := extValidateCustomScheme(pluginID, in.Scheme)
	if err != nil {
		return nil, err
	}
	action := strings.ToLower(pickFirst(req.Action, in.Action))
	if action == "" {
		action = "register"
	}
	if reg.router == nil || (action == "register" && reg.bridge == nil) {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "resource router or bridge is not configured")
	}
	switch action {
	case "register":
		desc := strings.TrimSpace(in.Description)
		if utf8.RuneCountInString(desc) > extMaxSchemeDescRunes {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "resource scheme description exceeds limit")
		}
		return marshalResult(ctx, map[string]any{"registered": true, "scheme": scheme, "readOnly": true}, "{}", reg.register(pluginID, scheme, desc))
	case "unregister":
		return marshalResult(ctx, map[string]any{"unregistered": true, "scheme": scheme}, "{}", reg.unregister(pluginID, scheme))
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown resources.register action %q", action))
	}
}

func (reg *extResourceRegistry) register(pluginID, scheme, desc string) error {
	reg.book.mu.Lock()
	defer reg.book.mu.Unlock()
	if slot := reg.book.slots[scheme]; slot != nil {
		slot.mu.Lock()
		defer slot.mu.Unlock()
		if slot.active && slot.ownerPlugin != pluginID {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("resource scheme %q is owned by another plugin", scheme))
		}
		slot.active = true
		slot.ownerPlugin = pluginID
		slot.description = desc
		slot.bridge = reg.bridge
		return nil
	}
	slot := &extPluginSchemeSlot{scheme: scheme, active: true, ownerPlugin: pluginID, description: desc, bridge: reg.bridge}
	if err := reg.router.RegisterPlugin(slot.asHandler()); err != nil {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, err.Error())
	}
	reg.book.slots[scheme] = slot
	return nil
}

func (reg *extResourceRegistry) unregister(pluginID, scheme string) error {
	reg.book.mu.Lock()
	defer reg.book.mu.Unlock()
	slot := reg.book.slots[scheme]
	if slot == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("resource scheme %q is not registered", scheme))
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if !slot.active {
		return pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("resource scheme %q is not registered", scheme))
	}
	if slot.ownerPlugin != pluginID {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "cannot unregister resource scheme owned by another plugin")
	}
	slot.active, slot.ownerPlugin, slot.description = false, "", ""
	return nil
}

// trustedAgentSchemePluginID 是唯一获准以只读方式注册保留协议 agent:// 的官方内置子智能体插件标识。
const trustedAgentSchemePluginID = "plume.subagents"

func extValidateCustomScheme(pluginID, raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) < 2 || len(s) > 32 || s[0] < 'a' || s[0] > 'z' {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid resource scheme %q", raw))
	}
	for i := 1; i < len(s); i++ {
		if c := s[i]; !isLowerAlnum(c) && c != '-' {
			return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid resource scheme %q", raw))
		}
	}
	switch s {
	case "agent":
		// 仅放行官方内置子智能体插件只读承接 agent://，防止第三方或非官方插件劫持保留协议。
		if strings.TrimSpace(pluginID) == trustedAgentSchemePluginID {
			return s, nil
		}
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("reserved resource scheme %q cannot be claimed", s))
	case "file", "http", "https", "ws", "wss", "data", "blob", "javascript", "about",
		"scratch", "artifact", "session", "plugin", "skill", "mcp", "media", "plume", "plume-plugin-ui":
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("reserved resource scheme %q cannot be claimed", s))
	}
	return s, nil
}

type extResItem struct{ URI, Value, Name, Description string }

func extDecodeResourceEntries(raw json.RawMessage) ([]resources.Entry, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var items []extResItem
	if trimmed[0] == '{' {
		var box struct{ Resources, Entries, Items []extResItem }
		if err := json.Unmarshal(trimmed, &box); err != nil {
			return nil, err
		}
		items = append(append(box.Resources, box.Entries...), box.Items...)
	} else if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, err
	}
	out := make([]resources.Entry, 0, len(items))
	for _, it := range items {
		if val := pickFirst(it.URI, it.Value); val != "" {
			out = append(out, resources.Entry{Value: val, Description: pickFirst(it.Description, it.Name)})
		}
	}
	return out, nil
}

func (g *extGateway) handleChanges(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if g.deps.ChangesOps == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "changes capability is not configured")
	}
	var in struct{ SessionID, Path string }
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "list"
		if req.Capability == pluginapi.CapChangesInclude {
			action = "include"
		}
	}
	if (action == "list" || action == "revert") && req.Capability == pluginapi.CapChangesInclude {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "changes.include only permits include action")
	}
	if action != "list" && action != "include" && action != "revert" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown changes action %q", action))
	}
	sid := g.boundSessionID(req, in.SessionID)
	if !IsSafeID(sid) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "changes capability requires valid sessionId")
	}
	if action == "list" {
		res, err := g.deps.ChangesOps.List(ctx, sid)
		return marshalResult(ctx, res, "[]", err)
	}
	rawPath := strings.TrimSpace(in.Path)
	if rawPath == "" || strings.ContainsRune(rawPath, '\x00') {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("changes.%s requires valid path", action))
	}
	scope, readOnly := g.resolveWorkspaceScope(ctx, req)
	absPath, err := extValidateWorkspaceMutationPath(scope, g.deps.DataDir, readOnly, rawPath)
	if err != nil {
		return nil, err
	}
	if action == "include" {
		return marshalResult(ctx, map[string]any{"included": true, "sessionId": sid, "path": absPath}, "{}", g.deps.ChangesOps.Include(ctx, sid, absPath))
	}
	return marshalResult(ctx, map[string]any{"reverted": true, "sessionId": sid, "path": absPath}, "{}", g.deps.ChangesOps.Revert(ctx, sid, absPath))
}

func (g *extGateway) boundSessionID(req capgate.Request, payloadSessionID string) string {
	if tc, ok := g.r.LookupCall(req.CallID); ok && tc != nil && strings.TrimSpace(tc.SessionID) != "" {
		return strings.TrimSpace(tc.SessionID)
	}
	return pickFirst(req.SessionID, payloadSessionID)
}
