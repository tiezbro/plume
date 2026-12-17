// Package pluginsdk 提供 Plume 插件体系 v2 的纯标准库 Go 服务端 SDK，
// 实现四通道有界并发调度、双向精准取消与类型化宿主能力客户端。
//
// server.go 定义处理器签名、Server 构造/并发配置与协议运行入口（Serve/RunStream/Run）。
package pluginsdk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// ToolHandler 处理来自宿主的单次 v2 工具调用。
type ToolHandler func(context.Context, ToolRun) (pluginapi.ToolResult, error)

// HookHandler 处理来自宿主的异步只读生命周期事件（hook.event）。
type HookHandler func(context.Context, pluginapi.HookEvent) error

// InterceptHandler 处理同步分阶段洋葱拦截请求（hook.intercept）。
type InterceptHandler func(context.Context, pluginapi.HookInterceptRequest, *Host) (pluginapi.HookInterceptResponse, error)

// CommandHandler 处理 / 或 $ 动态命令执行请求（command.exec）。
type CommandHandler func(context.Context, pluginapi.CommandExecRequest, *Host) (pluginapi.CommandExecResponse, error)

// CommandListHandler 返回插件当前暴露的动态命令列表（command.list）。
type CommandListHandler func(context.Context, *Host) ([]pluginapi.CommandDecl, error)

// MentionHandler 处理输入框 @ 提及候选查询（mention.query）。
type MentionHandler func(context.Context, pluginapi.MentionQueryRequest, *Host) (pluginapi.MentionQueryResponse, error)

// ProviderHandlers 汇总模型供应商源的双向同步、终局失败通知与运行期按需取令牌处理函数。
type ProviderHandlers struct {
	List   func(context.Context, *Host) ([]pluginapi.ProviderInfo, error)
	Save   func(context.Context, pluginapi.ProviderSaveRequest, *Host) error
	Remove func(context.Context, pluginapi.ProviderRemoveRequest, *Host) error
	Failed func(context.Context, pluginapi.ProviderFailedRequest, *Host) error
	Token  func(context.Context, pluginapi.ProviderTokenRequest, *Host) (pluginapi.ProviderTokenResponse, error)
}

// ResourceHandlers 汇总单个自定义 scheme:// 只读资源的列举与读取处理函数。
type ResourceHandlers struct {
	List func(context.Context, pluginapi.ResourceListRequest, *Host) ([]pluginapi.ResourceEntry, error)
	Read func(context.Context, pluginapi.ResourceReadRequest, *Host) (pluginapi.ResourceReadResponse, error)
}

// ServiceHandler 处理跨插件命名服务调用（service.call）。
type ServiceHandler func(context.Context, pluginapi.ServiceCallRequest, *Host) (pluginapi.ServiceCallResponse, error)

// SessionEventHandler 处理宿主推送的会话观察事件（session.event）。
type SessionEventHandler func(context.Context, pluginapi.SessionEventBody) error

// StateSyncHandler 处理宿主推送的 settings/store/sessionStore 状态同步通知（state.sync）。
type StateSyncHandler func(context.Context, pluginapi.StateSyncBody) error

// LocaleChangeHandler 处理宿主界面语言切换通知（state.sync scope="locale"）。
type LocaleChangeHandler func(context.Context, string, *Host) error

// UIMountHandler 处理视图或原生轻槽位挂载通知/请求（ui.mount）。
type UIMountHandler func(context.Context, pluginapi.UIMountRequest, *Host) error

// UIUnmountHandler 处理视图销毁通知/请求（ui.unmount）。
type UIUnmountHandler func(context.Context, pluginapi.UIUnmountBody, *Host) error

// UIRPCHandler 处理 HTML 前端经 Bridge 转发的后端调用（ui.rpc）。
type UIRPCHandler func(context.Context, pluginapi.UIRPCRequest, *Host) (pluginapi.UIRPCResponse, error)

// UIActionHandler 处理原生轻槽位交互、菜单项点击或关闭守卫回调（ui.action）。
type UIActionHandler func(context.Context, pluginapi.UIActionRequest, *Host) error

type interceptKey struct {
	hook  pluginapi.InterceptorHook
	phase pluginapi.InterceptorPhase
}

// Server 是 Plume v2 原生插件协议服务端，维护四通道有界并发池与全部业务处理器注册表。
type Server struct {
	identity pluginapi.Identity

	mu                  sync.RWMutex
	serving             bool
	toolConcurrency     int
	syncHookConcurrency int
	uiEventConcurrency  int
	features            []string

	tools            map[string]ToolHandler
	toolSchemas      map[string]json.RawMessage
	toolAliases      map[string]string
	hooks            map[pluginapi.EventHook]HookHandler
	interceptors     map[interceptKey]InterceptHandler
	commands         map[string]CommandHandler
	onCommandList    CommandListHandler
	manifestCommands []pluginapi.CommandDecl
	onMention        MentionHandler
	providers        *ProviderHandlers
	resources        map[string]ResourceHandlers
	services         map[string]ServiceHandler
	engines          map[string]EngineHandler
	onSessionEvent   SessionEventHandler
	onStateSync      StateSyncHandler
	onLocaleChanged  LocaleChangeHandler
	onStarted        StartedHandler
	onShortcut       ShortcutHandler
	onUIMount        UIMountHandler
	onUIUnmount      UIUnmountHandler
	onUIRPC          UIRPCHandler
	onUIAction       UIActionHandler

	locale        atomic.Value
	droppedEvents atomic.Uint64
}

// New 构造绑定编译期插件身份与 v2 协议版本范围的 Server。
// 当 identity.API 为零值时保持向后兼容补齐为 pluginapi.V2_2Range；需声明 v2.3+ / v2.5 新特性时显式设置 identity.API。
func New(identity pluginapi.Identity) *Server {
	if identity.API == (pluginapi.VersionRange{}) {
		identity.API = pluginapi.V2_2Range
	}
	srv := &Server{
		identity:            identity,
		toolConcurrency:     pluginapi.DefaultToolConcurrency,
		syncHookConcurrency: defaultSyncHookConcurrency,
		uiEventConcurrency:  defaultUIEventConcurrency,
		features:            []string{"channels-v2", pluginapi.FeatureUIMountSeq},
		tools:               make(map[string]ToolHandler),
		toolSchemas:         make(map[string]json.RawMessage),
		toolAliases:         make(map[string]string),
		hooks:               make(map[pluginapi.EventHook]HookHandler),
		interceptors:        make(map[interceptKey]InterceptHandler),
		commands:            make(map[string]CommandHandler),
		resources:           make(map[string]ResourceHandlers),
		services:            make(map[string]ServiceHandler),
		engines:             make(map[string]EngineHandler),
	}
	srv.locale.Store(pluginapi.NormalizeLocale(os.Getenv(pluginapi.EnvPluginLocale)))
	return srv
}

// NewV2 是 New 的显式 v2 语义别名，便于按 v2 文档示例构造服务端。
func NewV2(identity pluginapi.Identity) *Server {
	return New(identity)
}

// Identity 返回服务端固化的插件身份与协议版本范围。
func (s *Server) Identity() pluginapi.Identity {
	return s.identity
}

// ToolConcurrency 返回当前配置的工具通道并发上限（1..8）。
func (s *Server) ToolConcurrency() int {
	s.mu.RLock()
	n := s.toolConcurrency
	s.mu.RUnlock()
	return n
}

// WithToolConcurrency 配置工具通道（tool.call、command.exec）并发上限，允许范围 1..8。
func (s *Server) WithToolConcurrency(n int) error {
	if n < pluginapi.MinToolConcurrency || n > pluginapi.MaxToolConcurrency {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("tool concurrency must be in %d..%d", pluginapi.MinToolConcurrency, pluginapi.MaxToolConcurrency))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.serving {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "cannot change tool concurrency while server is running")
	}
	s.toolConcurrency = n
	return nil
}

// WithSyncHookConcurrency 配置同步钩子通道并发上限（默认 4，范围 1..16）。
func (s *Server) WithSyncHookConcurrency(n int) error {
	if n < 1 || n > 16 {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "sync hook concurrency must be in 1..16")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.serving {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "cannot change sync hook concurrency while server is running")
	}
	s.syncHookConcurrency = n
	return nil
}

// WithUIEventConcurrency 配置界面与事件通道并发上限（默认 8，范围 1..32）。
func (s *Server) WithUIEventConcurrency(n int) error {
	if n < 1 || n > 32 {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui/event concurrency must be in 1..32")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.serving {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "cannot change ui/event concurrency while server is running")
	}
	s.uiEventConcurrency = n
	return nil
}

// WithFeatures 配置握手响应回显的特性标记列表（最多 32 项）。
func (s *Server) WithFeatures(features ...string) error {
	if len(features) > 32 {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "features exceeds 32 items")
	}
	cp := make([]string, len(features))
	for i, f := range features {
		if f == "" || len(f) > 64 {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid feature flag")
		}
		cp[i] = f
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.serving {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "cannot change features while server is running")
	}
	s.features = cp
	return nil
}

// DroppedEvents 返回因界面与事件通道满载而被有界丢弃的异步通知累计次数。
func (s *Server) DroppedEvents() uint64 {
	return s.droppedEvents.Load()
}

// Serve 在给定的双向流 in/out 上运行 Plume v2 协议主循环，直至收到 shutdown、stdin EOF、协议错误或 ctx 取消。
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if in == nil || out == nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "in and out streams are required")
	}
	if err := s.identity.Validate(); err != nil {
		return err
	}

	s.mu.Lock()
	if s.serving {
		s.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeBusy, "server is already serving")
	}
	if err := s.validateRegisteredToolSchemasLocked(); err != nil {
		s.mu.Unlock()
		return err
	}
	s.serving = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.serving = false
		s.mu.Unlock()
	}()

	p := newPeer(ctx, s, out)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		p.runReadLoop(in)
	}()

	select {
	case <-p.sessionCtx.Done():
	case <-readDone:
	}

	// 退出 Serve 前先取消会话并持 p.mu 封口 businessWG 增量入口，再等待全部在途处理器协程收尾，
	// 避免与仍在 runReadLoop 中的并发 Add(1) 产生数据竞争或 WaitGroup 复用 panic。
	p.cancelSession()
	p.mu.Lock()
	p.closing = true
	p.mu.Unlock()
	p.businessWG.Wait()
	p.writer.close()
	<-p.writer.done

	p.mu.Lock()
	termErr := p.termErr
	p.mu.Unlock()
	if termErr != nil {
		return termErr
	}
	select {
	case <-p.shutdownDone:
		return nil
	default:
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

// RunStream 是 Serve 的流式别名，便于内存管道测试与自定义传输层调用。
func (s *Server) RunStream(ctx context.Context, in io.Reader, out io.Writer) error {
	return s.Serve(ctx, in, out)
}

// Run 封装 os.Stdin 与 os.Stdout 调用 Serve。
func (s *Server) Run(ctx context.Context) error {
	return s.Serve(ctx, os.Stdin, os.Stdout)
}

func (s *Server) validateRegisteredToolSchemasLocked() error {
	if len(s.tools) == 0 {
		return nil
	}
	names := make([]string, 0, len(s.tools))
	for name := range s.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		schema, ok := s.toolSchemas[name]
		if !ok || len(schema) == 0 {
			return pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("tool %q is missing a JSON schema; pass it to Tool or bind via WithManifest", name))
		}
		if err := pluginapi.ValidateJSONSchema(schema); err != nil {
			return pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("tool %q has invalid input schema: %v", name, err))
		}
	}
	return nil
}

func (s *Server) copyFeatures() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := append([]string(nil), s.features...)
	if !slices.Contains(cp, pluginapi.FeatureUIMountSeq) && len(cp) < 32 {
		cp = append(cp, pluginapi.FeatureUIMountSeq)
	}
	if len(s.engines) > 0 && !slices.Contains(cp, pluginapi.FeatureEngineExtV1) && len(cp) < 32 {
		cp = append(cp, pluginapi.FeatureEngineExtV1)
	}
	return cp
}

func cloneRaw(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	cp := make(json.RawMessage, len(raw))
	copy(cp, raw)
	return cp
}

func isValidCommandKey(name string) bool {
	if len(name) == 0 {
		return false
	}
	if name[0] == '/' || name[0] == '$' {
		name = name[1:]
	}
	if len(name) == 0 || len(name) > 32 || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		if c := name[i]; !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
