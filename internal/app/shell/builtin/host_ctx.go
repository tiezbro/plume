// Package builtin 负责进程内原生内置插件的宿主能力门面、外部微内核事件/目录桥接与生命周期装配。
// 本包严禁反向导入 plume/internal/app/shell，亦严禁直引 plume/internal/plugin/host 或 pkg/pluginsdk。
// host_ctx.go 实现面向内置插件的 HostContext 宿主能力门面与隔离偏好存储。
package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/session"
)

var _ stateplugins.HostContext = (*HostContext)(nil)

// HostContext 为单个内置插件提供最小宿主能力门面，内部封装 *state.App 而不向 state/plugins 泄漏。
type HostContext struct {
	app       *state.App
	shellHost *Host
	reg       *stateplugins.Registry
	pluginID  string
	ctx       context.Context
}

// NewHostContext 构造绑定指定应用实例、壳层宿主回调、注册表与插件 ID 的宿主上下文。
func NewHostContext(a *state.App, h *Host, reg *stateplugins.Registry, pluginID string) *HostContext {
	var base context.Context
	if a != nil && a.RT != nil {
		base = a.RT.LifeCtx
	}
	if base == nil {
		base = context.Background()
	}
	return &HostContext{
		app:       a,
		shellHost: h.orEmpty(),
		reg:       reg,
		pluginID:  pluginID,
		ctx:       base,
	}
}

func (h *HostContext) registry() *stateplugins.Registry {
	if h == nil {
		return nil
	}
	if h.reg != nil {
		return h.reg
	}
	if h.app != nil {
		return h.app.RT.Ext.Plugins
	}
	return nil
}

// Context 返回绑定宿主生命周期的上下文，应用退出时自动取消。
func (h *HostContext) Context() context.Context {
	if h != nil && h.ctx != nil {
		return h.ctx
	}
	return context.Background()
}

// PluginID 返回当前宿主上下文所属内置插件的唯一标识。
func (h *HostContext) PluginID() string {
	if h == nil {
		return ""
	}
	return h.pluginID
}

// DataDir 返回 Plume 应用数据根目录路径。
func (h *HostContext) DataDir() string {
	if h == nil || h.app == nil {
		return ""
	}
	return h.app.DataDir
}

// Store 返回会话持久化 SQLite 存储句柄（只读/测试空态下可能为 nil）。
func (h *HostContext) Store() *session.Store {
	if h == nil || h.app == nil || h.app.RT == nil {
		return nil
	}
	return h.app.RT.Data.Store
}

// AgentRegistry 返回核心 Agent 工具与钩子注册表（未初始化时为 nil）。
func (h *HostContext) AgentRegistry() *agent.Registry {
	if h == nil || h.app == nil || h.app.RT == nil || h.app.RT.Agent == nil {
		return nil
	}
	return h.app.RT.Agent.Registry()
}

// Prefs 返回绑定当前插件 ID 的隔离偏好读写句柄（主线程调用，零锁），保存后自动触发异步持久化落盘。
func (h *HostContext) Prefs() stateplugins.PluginPrefStore {
	if h == nil {
		return &pluginPrefStore{}
	}
	return &pluginPrefStore{
		app:      h.app,
		pluginID: h.pluginID,
	}
}

// IsPluginEnabled 查询指定内置插件当前是否处于启用状态。
func (h *HostContext) IsPluginEnabled(id string) bool {
	return h.registry().IsEnabled(id)
}

// Dispatch 将回调安全投递至 UI 主线程执行；仅在未关停的无头单测中同步内联执行。
func (h *HostContext) Dispatch(fn func()) {
	if fn == nil {
		return
	}
	if h != nil && h.app != nil {
		h.app.RT.PostUI(fn)
		return
	}
	fn()
}

// OpenSession 请求宿主按指定目标载体打开目标会话。
func (h *HostContext) OpenSession(sessionID string, opts stateplugins.OpenSessionOptions) {
	if h == nil || h.app == nil {
		return
	}
	sh := h.shellHost
	if sh == nil {
		return
	}
	h.Dispatch(func() {
		if opts.Target == stateplugins.OpenTargetWindow && sh.OpenSessionWindow != nil {
			sh.OpenSessionWindow(sessionID)
			return
		}
		if sh.OpenSession != nil {
			sh.OpenSession(sessionID)
		}
	})
}

// EmitEvent 向全量已启用插件订阅者及外部桥接通道广播只读会话事件。
func (h *HostContext) EmitEvent(ev stateplugins.SessionEvent) {
	h.registry().PublishEvent(ev)
}

// PublishEvent 是 EmitEvent 的语义化别名，方便宿主与内置插件统一发布生命周期事件。
func (h *HostContext) PublishEvent(ev stateplugins.SessionEvent) {
	h.EmitEvent(ev)
}

// Subscribe 注册只读会话事件监听器并返回幂等退订函数。
func (h *HostContext) Subscribe(fn func(stateplugins.SessionEvent)) func() {
	return h.registry().Subscribe(fn)
}

// NotifyToast 在主窗口或当前聚焦子窗口弹出轻量通知提示。
func (h *HostContext) NotifyToast(text string, isError bool) {
	if h == nil || h.app == nil || strings.TrimSpace(text) == "" {
		return
	}
	a := h.app
	toastType := ""
	if isError {
		toastType = "error"
	}
	h.Dispatch(func() {
		a.PushToast(ui.Toast{Title: text, Type: toastType})
	})
}

// RequestRepaint 请求主窗口安排一次轻量重绘。
func (h *HostContext) RequestRepaint() {
	if h == nil || h.app == nil {
		return
	}
	h.app.RT.Dispatch(func() {
		h.app.Signals.Notify(kit.DomainPlugins)
	})
}

// RegisterAgentTool 以当前插件命名空间向核心 Agent 注册表动态注册工具。
func (h *HostContext) RegisterAgentTool(t agent.Tool) {
	if t == nil {
		return
	}
	if reg := h.AgentRegistry(); reg != nil {
		reg.RegisterPluginTool(h.pluginID, t)
	}
}

// RegisterAgentHook 以当前插件命名空间向核心 Agent 注册表动态注册循环钩子（具名钩子由 agent.Registry 原地去重覆盖）。
func (h *HostContext) RegisterAgentHook(hook agent.Hook) {
	reg := h.AgentRegistry()
	if reg == nil {
		return
	}
	reg.RegisterPluginHook(h.pluginID, hook)
}

type pluginPrefStore struct {
	app      *state.App
	pluginID string
}

func (s *pluginPrefStore) Load(dst any) error {
	if s == nil || s.app == nil {
		return errors.New("builtin: app unavailable")
	}
	return s.app.Prefs.LoadPluginSettings(s.pluginID, dst)
}

func (s *pluginPrefStore) Save(src any) error {
	if s == nil || s.app == nil {
		return errors.New("builtin: app unavailable")
	}
	if err := s.app.Prefs.SavePluginSettings(s.pluginID, src); err != nil {
		return err
	}
	s.app.SavePreferences()
	return nil
}

// CallService 以本激活上下文的固定内置插件身份调用宿主服务，停用后立即拒绝。
func (h *HostContext) CallService(ctx context.Context, service, method, sessionID string, payload json.RawMessage) (json.RawMessage, error) {
	reg := h.registry()
	if reg == nil || !reg.IsEnabled(h.pluginID) {
		return nil, errors.New("builtin plugin is disabled")
	}
	if h.shellHost.CallPluginService == nil {
		return nil, errors.New("host service is unavailable")
	}
	return h.shellHost.CallPluginService(ctx, h.pluginID, service, method, sessionID, payload)
}
