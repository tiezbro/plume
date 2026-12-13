// register.go 负责内置插件注册表初始化、持久化启停态加载、Agent 工具/钩子同步、运行期热切换与退出清理。
package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/builtin/childchat"
	collabreview "plume/internal/app/shell/builtin/collab/review"
	collabsessions "plume/internal/app/shell/builtin/collab/sessions"
	collabsidechat "plume/internal/app/shell/builtin/collab/sidechat"
	collabspawnsession "plume/internal/app/shell/builtin/collab/spawnsession"
	collabsubagents "plume/internal/app/shell/builtin/collab/subagents"
	opsimage "plume/internal/app/shell/builtin/ops/image"
	opsssh "plume/internal/app/shell/builtin/ops/ssh"
	"plume/internal/app/shell/builtin/scheduled"
	vcspr "plume/internal/app/shell/builtin/vcs/pullrequests"
	vcsworktree "plume/internal/app/shell/builtin/vcs/worktree"
	webbrowser "plume/internal/app/shell/builtin/web/browser"
	webpreview "plume/internal/app/shell/builtin/web/preview"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	corescripts "plume/internal/core/workspace/project/scripts"
	opsessioncards "plume/internal/plugin/builtin/ops/sessioncards"
	opsusage "plume/internal/plugin/builtin/ops/usage"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/tokens/theme"
)

// SessionOps 封装内置插件访问会话导航、子会话窗格与会话元数据的显式回调（10 字段）。
type SessionOps struct {
	ChildChat             *childchat.Host
	ContinueSession       func(sessionID string)
	NewChatInProject      func(projectID string)
	OpenSession           func(sessionID string)
	OpenSessionWindow     func(sessionID string)
	ReplaceSessionSummary func(sum session.Summary)
	SessionTitleByID      func(id string) string
	SetSessionActivity    func(sessionID string, activity state.SessionActivity)
	SetSessionArchived    func(sessionID string, archived bool)
	ShowSession           func(id string)
}

// TurnOps 封装内置插件驱动对话输入、排队与模型轮次的显式回调（11 字段）。
type TurnOps struct {
	ApplyComposerDraft            func(sessionID, text string, appendMode bool, attachPaths []string)
	AttachFilePaths               func(paths []string)
	HasPendingApprovalForSession  func(sessionID string) bool
	ModelForSession               func(sessionID string) (state.ComposerModel, bool)
	PumpIdleQueueHead             func(v *state.SessionView) (string, bool)
	RemoveQueueItem               func(v *state.SessionView, itemID string)
	SendMessageToViewWithDelivery func(
		v *state.SessionView, allowCreate bool, raw string,
		atts []state.PendingAttachment, qs []state.DraftQuote,
		deliver commands.Delivery, later bool,
	)
	SendQueueItemNow func(v *state.SessionView, itemID string)
	StartTurn        func(v *state.SessionView, text string, images []llm.Content, isContinue bool, model state.ComposerModel, fileRefs ...llm.FileAttachment)
	StopSession      func(sessionID string)
	SubmitComposer   func(raw string, later bool, setText func(string))
}

// WorkspaceOps 封装内置插件联动工作区、面板持久化与工作树脚本的显式回调（10 字段）。
type WorkspaceOps struct {
	OnWorkspaceChanged                 func()
	OpenFilePreview                    func(path string)
	RefreshGitStatusFor                func(cwd string, force bool)
	RestoreSessionPanelState           func(sessionID string)
	RevealPath                         func(path string)
	RunWorktreeInit                    func(ctx context.Context, req corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error)
	SyncCurrentSessionPanelPersistence func()
	SyncOpenPanelsWorkspace            func(force bool)
	SyncSessionModelAndEffortOnSwitch  func()
	TogglePanelKindShortcut            func(kind state.PanelTabKind)
}

// OverlayOps 封装内置插件访问窗口焦点、图片标注与媒体缩略图的显式回调（7 字段）。
type OverlayOps struct {
	CopyImageToClipboard     func(path string) error
	HasAnyWindowFocused      func() bool
	HasAnnotateOpen          func() bool
	MainWindow               func() *mygo.Window
	MediaBitmapState         func(path string) (*ui.Bitmap, bool)
	MediaThumbBitmapState    func(path string, maxSide int) (*ui.Bitmap, bool)
	OpenAnnotateWithCallback func(srcPath, sessionID string, onAttach func(rawPNG []byte))
}

// ExtensionOps 封装内置插件访问供应商清单、外链与编辑器主题的显式回调（4 字段）。
type ExtensionOps struct {
	CallPluginService           func(context.Context, string, string, string, string, json.RawMessage) (json.RawMessage, error)
	ClearPluginServiceResources func(string)
	AllDisplayProviders         func() []llm.ProviderConfig
	OpenExternal                func(rawURL, sessionID string, forceExternal bool) error
	OpenURL                     func(rawURL, sessionID string, forceExternal bool) error
	PlumeEditorTheme            func(pal theme.Palette, bg s.Color) *editor.Theme
}

// Host 组合全部内置插件与 HostContext 所需的五个正交子契约。
type Host struct {
	SessionOps
	TurnOps
	WorkspaceOps
	OverlayOps
	ExtensionOps
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

// defaultBuiltinPlugins 返回随桌面端启动自动注册的进程内原生内置插件清单：
// 涵盖协作/定时任务、工作树/拉取请求与浏览器/交互网页/SSH/统计/生图画廊分组。
func defaultBuiltinPlugins(a *state.App, h *Host) []stateplugins.BuiltinPlugin {
	sh := h.orEmpty()
	// 仅在宿主实际提供回调时按 sh 指针动态转发：既保留 nil 语义使可选回退（如 SubmitComposer）生效，
	// 又支持测试在 Init 后覆写 builtinHost 字段。
	var sendWithDelivery func(v *state.SessionView, allowCreate bool, raw string, atts []state.PendingAttachment, qs []state.DraftQuote, deliver commands.Delivery, later bool)
	if sh.SendMessageToViewWithDelivery != nil {
		sendWithDelivery = func(v *state.SessionView, allowCreate bool, raw string, atts []state.PendingAttachment, qs []state.DraftQuote, deliver commands.Delivery, later bool) {
			if sh.SendMessageToViewWithDelivery != nil {
				sh.SendMessageToViewWithDelivery(v, allowCreate, raw, atts, qs, deliver, later)
			}
		}
	}
	var startTurn func(v *state.SessionView, text string, images []llm.Content, isContinue bool, model state.ComposerModel, fileRefs ...llm.FileAttachment)
	if sh.StartTurn != nil {
		startTurn = func(v *state.SessionView, text string, images []llm.Content, isContinue bool, model state.ComposerModel, fileRefs ...llm.FileAttachment) {
			if sh.StartTurn != nil {
				sh.StartTurn(v, text, images, isContinue, model, fileRefs...)
			}
		}
	}
	return []stateplugins.BuiltinPlugin{
		collabsubagents.New(a, &collabsubagents.Host{
			ChildChat:                          sh.ChildChat,
			HasPendingApprovalForSession:       sh.HasPendingApprovalForSession,
			ModelForSession:                    sh.ModelForSession,
			StartTurn:                          startTurn,
			StopSession:                        sh.StopSession,
			SyncCurrentSessionPanelPersistence: sh.SyncCurrentSessionPanelPersistence,
			TogglePanelKindShortcut:            sh.TogglePanelKindShortcut,
		}),
		collabsidechat.New(a, &collabsidechat.Host{
			ChildChat:                          sh.ChildChat,
			ContinueSession:                    sh.ContinueSession,
			OpenSession:                        sh.OpenSession,
			PumpIdleQueueHead:                  sh.PumpIdleQueueHead,
			RemoveQueueItem:                    sh.RemoveQueueItem,
			SendMessageToViewWithDelivery:      sendWithDelivery,
			SendQueueItemNow:                   sh.SendQueueItemNow,
			StopSession:                        sh.StopSession,
			SyncCurrentSessionPanelPersistence: sh.SyncCurrentSessionPanelPersistence,
		}),
		collabspawnsession.New(a, &collabspawnsession.Host{
			ModelForSession:    sh.ModelForSession,
			OpenSession:        sh.OpenSession,
			RunWorktreeInit:    sh.RunWorktreeInit,
			SetSessionArchived: sh.SetSessionArchived,
			StartTurn:          startTurn,
		}),
		collabsessions.New(a, &collabsessions.Host{
			OpenSession: sh.OpenSession,
		}),
		collabreview.New(a, &collabreview.Host{
			OpenFilePreview:               sh.OpenFilePreview,
			SendMessageToViewWithDelivery: sendWithDelivery,
			SubmitComposer:                sh.SubmitComposer,
		}),
		scheduled.New(a, &scheduled.Host{
			HasPendingApprovalForSession: sh.HasPendingApprovalForSession,
			OpenSession:                  sh.OpenSession,
			StartTurn:                    startTurn,
		}),
		vcsworktree.New(a, &vcsworktree.Host{
			ApplyComposerDraft:    sh.ApplyComposerDraft,
			OnWorkspaceChanged:    sh.OnWorkspaceChanged,
			OpenSession:           sh.OpenSession,
			RefreshGitStatusFor:   sh.RefreshGitStatusFor,
			ReplaceSessionSummary: sh.ReplaceSessionSummary,
			RunWorktreeInit:       sh.RunWorktreeInit,
			SetSessionArchived:    sh.SetSessionArchived,
			SubmitComposer:        sh.SubmitComposer,
		}),
		vcspr.New(a, &vcspr.Host{
			NewChatInProject: sh.NewChatInProject,
			OpenURL:          sh.OpenURL,
			PlumeEditorTheme: sh.PlumeEditorTheme,
		}),
		opsssh.New(a, &opsssh.Host{
			ChildChat:                     sh.ChildChat,
			HasAnyWindowFocused:           sh.HasAnyWindowFocused,
			SendMessageToViewWithDelivery: sendWithDelivery,
		}),
		webbrowser.New(a, &webbrowser.Host{
			MainWindow:                         sh.MainWindow,
			OpenExternal:                       sh.OpenExternal,
			StopSession:                        sh.StopSession,
			SyncCurrentSessionPanelPersistence: sh.SyncCurrentSessionPanelPersistence,
		}),
		webpreview.New(a, &webpreview.Host{
			HasAnyWindowFocused:                sh.HasAnyWindowFocused,
			SendMessageToViewWithDelivery:      sendWithDelivery,
			SyncCurrentSessionPanelPersistence: sh.SyncCurrentSessionPanelPersistence,
		}),
		opsimage.New(a, &opsimage.Host{
			AllDisplayProviders:           sh.AllDisplayProviders,
			ApplyComposerDraft:            sh.ApplyComposerDraft,
			AttachFilePaths:               sh.AttachFilePaths,
			CopyImageToClipboard:          sh.CopyImageToClipboard,
			HasAnnotateOpen:               sh.HasAnnotateOpen,
			MediaBitmapState:              sh.MediaBitmapState,
			MediaThumbBitmapState:         sh.MediaThumbBitmapState,
			OpenAnnotateWithCallback:      sh.OpenAnnotateWithCallback,
			OpenFilePreview:               sh.OpenFilePreview,
			OpenSession:                   sh.OpenSession,
			RevealPath:                    sh.RevealPath,
			SendMessageToViewWithDelivery: sendWithDelivery,
			StopSession:                   sh.StopSession,
		}),
	}
}

// RegisterProtocols 在主窗口创建前注册所有内置插件所需的自定义 WebView 协议（如 plume-local / plume-preview）。
func RegisterProtocols() {
	webbrowser.RegisterProtocol()
	webpreview.RegisterProtocol()
}

// RegisterBuiltinContractPlugins 将全部纯契约内置插件经 InMemoryTransport 注册进插件微内核。
// 首次激活 plume.session-status-cards 时读取旧 Prefs 配置作为一次性种子迁入插件 KV。
func RegisterBuiltinContractPlugins(a *state.App, rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	var errs []error
	var legacySeed *opsessioncards.Settings
	if a != nil {
		var saved opsessioncards.Settings
		if err := a.Prefs.LoadPluginSettings(opsessioncards.PluginID, &saved); err == nil &&
			(saved.ShowTimer != nil || saved.ClearDoneOnView != nil) {
			legacySeed = &saved
		}
	}
	cardsManifest, cardsRun := opsessioncards.ContractSpec(
		pluginapi.Identity{ID: opsessioncards.PluginID, Version: "1.0.0"},
		legacySeed,
	)
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  cardsManifest,
		RunStream: cardsRun,
	}); err != nil {
		errs = append(errs, err)
	}
	usageManifest, usageRun, usageFiles := opsusage.ContractSpec(
		pluginapi.Identity{ID: opsusage.PluginID, Version: "1.0.0"},
	)
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  usageManifest,
		RunStream: usageRun,
		UIFiles:   usageFiles,
	}); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Init 初始化应用内置插件注册表、注册纯契约内置插件并激活全部已启用的内置插件。
func Init(a *state.App, rt *pluginruntime.Runtime, h *Host) error {
	regErr := RegisterBuiltinContractPlugins(a, rt)
	initErr := InitWithPlugins(a, rt, h, defaultBuiltinPlugins(a, h)...)
	return errors.Join(regErr, initErr)
}

// InitWithPlugins 使用显式内置插件列表完成完整装配（供生产启动与自动化测试共用）。
func InitWithPlugins(a *state.App, rt *pluginruntime.Runtime, h *Host, list ...stateplugins.BuiltinPlugin) error {
	if a == nil {
		return nil
	}
	sh := h.orEmpty()
	reg := stateplugins.NewRegistry()
	a.RT.Ext.Plugins = reg

	var persistReady atomic.Bool

	AttachExternalRuntime(reg, rt)
	if rt != nil && a.RT != nil && a.RT.Agent != nil && a.RT.Agent.Registry() != nil {
		rt.BindAgent(a.RT.Agent.Registry())
	}
	attachStateSync(a, reg, &persistReady)
	a.AgentRuntime.PluginToggleFn = func(pluginID string, enabled bool) error {
		return SetPluginEnabled(a, sh, pluginID, enabled)
	}

	var errs []error
	registered := make([]stateplugins.BuiltinPlugin, 0, len(list))
	for _, p := range list {
		if err := reg.Register(p); err != nil {
			errs = append(errs, err)
			continue
		}
		registered = append(registered, p)
	}

	reg.ConfigureEnabled(func(id string, defaultEnabled bool) bool {
		return a.Prefs.PluginEnabled(id, defaultEnabled)
	})

	// 先同步各插件初始启用开关与会话工具过滤器，再 ActivateAll，使各插件打开持久化存储与运行时后再注册工具/钩子，
	// 避免 agent.Registry 绑定到 Activate 之前的临时内存实例。
	prepareAgentPluginStates(a, reg, rt, registered)

	if actErr := reg.ActivateAll(func(pluginID string) stateplugins.HostContext {
		return NewHostContext(a, sh, reg, pluginID)
	}); actErr != nil {
		errs = append(errs, actErr)
	}

	syncAgentContributions(a, reg, rt, registered)

	// 启动阶段完成激活后再开启偏好自动持久化，避免每次冷启动无改动覆盖 preferences.json。
	persistReady.Store(true)
	return errors.Join(errs...)
}

func combineSessionToolFilter(a *state.App, reg *stateplugins.Registry, rt *pluginruntime.Runtime) agent.SessionToolFilter {
	nativeUIFilter := agent.NativeUISessionToolFilter(
		func() bool { return a == nil || a.RT == nil || a.RT.Config().NativeUIEnabled() },
		func(sessionID string) bool { return a == nil || a.IsTopLevelSession(sessionID) },
	)
	builtinFilter := reg.SessionToolFilter()
	var extFilter agent.SessionToolFilter
	if rt != nil {
		extFilter = rt.ToolFilter()
	}
	return func(sessionID string, t agent.Tool) bool {
		if !nativeUIFilter(sessionID, t) {
			return false
		}
		if builtinFilter != nil && !builtinFilter(sessionID, t) {
			return false
		}
		if extFilter != nil && !extFilter(sessionID, t) {
			return false
		}
		return true
	}
}

func prepareAgentPluginStates(a *state.App, reg *stateplugins.Registry, rt *pluginruntime.Runtime, list []stateplugins.BuiltinPlugin) {
	if a == nil || a.RT == nil || a.RT.Agent == nil || a.RT.Agent.Registry() == nil {
		return
	}
	agentReg := a.RT.Agent.Registry()
	for _, p := range list {
		if p == nil {
			continue
		}
		id := p.Manifest().ID
		agentReg.SetPluginEnabled(id, reg.IsEnabled(id))
	}
	a.RT.Agent.SetSessionToolFilter(combineSessionToolFilter(a, reg, rt))
}

func syncAgentContributions(a *state.App, reg *stateplugins.Registry, rt *pluginruntime.Runtime, list []stateplugins.BuiltinPlugin) {
	if a == nil || a.RT == nil || a.RT.Agent == nil || a.RT.Agent.Registry() == nil {
		return
	}
	for _, p := range list {
		syncPluginAgentContribution(a, reg, p)
	}
	if rt != nil {
		rt.SyncAgentTools()
	}
	a.RT.Agent.SetSessionToolFilter(combineSessionToolFilter(a, reg, rt))
}

func syncPluginAgentContribution(a *state.App, reg *stateplugins.Registry, p stateplugins.BuiltinPlugin) {
	if a == nil || a.RT == nil || a.RT.Agent == nil || a.RT.Agent.Registry() == nil || p == nil {
		return
	}
	agentReg := a.RT.Agent.Registry()
	id := p.Manifest().ID
	if ac, ok := p.(stateplugins.AgentContributor); ok {
		for _, tool := range ac.AgentTools() {
			agentReg.RegisterPluginTool(id, tool)
		}
		for _, hook := range ac.AgentHooks() {
			agentReg.RegisterPluginHook(id, hook)
		}
	}
	agentReg.SetPluginEnabled(id, reg.IsEnabled(id))
}

// SetPluginEnabled 在运行期热启用或热停用指定内置或外部插件（主线程调用）。
// 仅内置插件由本入口补齐宿主服务资源回收与 Agent 贡献同步；外部插件的动态 MCP 与运行资源清理唯一归口 pluginruntime.Runtime。
func SetPluginEnabled(a *state.App, h *Host, pluginID string, enabled bool) error {
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return stateplugins.ErrPluginNotFound
	}
	sh := h.orEmpty()
	reg := a.RT.Ext.Plugins
	p, isBuiltin := reg.Plugin(pluginID)
	err := reg.SetEnabled(pluginID, enabled, func(id string) stateplugins.HostContext {
		return NewHostContext(a, sh, reg, id)
	})
	// 因为 reg.IsEnabled 仅查询内置插件表，外部插件必须由 pluginruntime.Runtime 独占清理责任；
	// 此处仅对内置插件回收宿主服务资源（含 Deactivate 报错后注册表已撤销启用态的场景）。
	if isBuiltin && !reg.IsEnabled(pluginID) && sh.ClearPluginServiceResources != nil {
		sh.ClearPluginServiceResources(pluginID)
	}
	if err != nil {
		return err
	}
	if enabled && isBuiltin {
		syncPluginAgentContribution(a, reg, p)
	}
	return nil
}

// Shutdown 在应用退出时按注册逆序停用全部已激活内置插件，并解绑外部事件桥接与同步状态。
func Shutdown(ctx context.Context, a *state.App) error {
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return nil
	}
	reg := a.RT.Ext.Plugins
	reg.SetExternalEventHook(nil)
	reg.SetExternalToggle(nil)
	BindNativeSubagentMetaResolver(nil)
	return reg.ShutdownAll(ctx)
}
