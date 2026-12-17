// host.go 定义 SSH 宿主控制器 Host、构造依赖 Deps、服务单例生命周期（EnsureService/Close）、
// 租约定向实时事件投递、目录授权、租约撤销与待审批命令摘要投影。
package ssh

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/commands"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext/sshhost"
)

const (
	// AssistantPaneID 是 SSH 独立页右侧运维助手子窗格的稳定标识。
	AssistantPaneID = "ssh-ops-assistant"
	// RailBadgeTarget 是左侧活动栏 SSH 独立页槽位及待审批角标的统一目标标识。
	RailBadgeTarget = "ext:" + opsssh.PluginID + ":" + opsssh.RailPageID

	maxApprovalCommandPreviewRunes = 48
)

// ErrServiceUnavailable 表示特权 SSH 宿主服务尚未初始化或当前不可用。
var ErrServiceUnavailable = errors.New("ssh host service unavailable")

// AssistantPaneOptions 描述 SSH 独立页右侧运维助手子窗格的渲染参数。
type AssistantPaneOptions struct {
	PaneID            string
	SessionID         string
	Popout            bool
	Placeholder       string
	HeaderSlot        func()
	EmptySlot         func()
	AboveComposerSlot func()
	ClaimApprovals    bool
}

// AssistantPane 抽象单次 SSH 页面挂载独占的运维助手子窗格句柄（仅在主线程调用）。
type AssistantPane struct {
	Build         func(opts AssistantPaneOptions)
	Pane          func(paneID string) *pane.ChatPane
	FocusComposer func(paneID string)
	ReleaseAll    func()
}

// PendingApprovalItem 描述可供通知中心渲染的单条 SSH 待人工确认命令摘要（零明文凭据、零 sshhost 类型泄漏）。
type PendingApprovalItem struct {
	ID              string
	ApprovalID      string
	SessionID       string
	HostID          string
	HostName        string
	ProposedCommand string
	Title           string
	PageID          string
}

// Deps 汇集构造 SSH 宿主所需的最小运行时、管理器与跨业务域回调依赖。
type Deps struct {
	// App 为主线程共享应用状态，仅允许在主线程访问；脱离完整主壳的后台单测可留空。
	App *state.App
	// RT 为后台并发运行时；留空时自动回退至 App.RT。
	RT *state.Runtime
	// DataDir 为默认数据目录；留空时自动回退至 App.DataDir 或 RT.Data.DataDir。
	DataDir string
	// Manager 负责受管终端实例与 PTY 读泵的跨页面所有权；可在构造后经 BindManager 绑定。
	Manager *pluginui.Manager
	// PluginRuntime 返回当前活跃插件微内核运行时（用于读取实例代际与插件设置 KV）。
	PluginRuntime func() *pluginruntime.Runtime
	// NewAssistantPane 为单次 SSH 页面挂载构造专属运维助手子窗格句柄（主线程调用）。
	NewAssistantPane func() AssistantPane
	// SendToAssistantView 向运维助手会话视图投递消息；返回 false 时由宿主回落写入窗格草稿（主线程调用）。
	SendToAssistantView func(view *state.SessionView, text string, deliver commands.Delivery) bool
}

// Host 独占持有特权 SSH 宿主服务句柄、页面终端挂载代际协作与资源关闭生命周期（全程零互斥锁）。
// 服务级方法（Service/EnsureService/Lease/AuthorizeLocalDir/RevokePluginBefore/PendingApprovals/Close）支持并发安全调用；
// NativeDeps 与 BuildTerminal 须在 UI 主线程调用。
type Host struct {
	app                 *state.App
	rt                  *state.Runtime
	dataDir             string
	pluginRT            func() *pluginruntime.Runtime
	newAssistantPane    func() AssistantPane
	sendToAssistantView func(view *state.SessionView, text string, deliver commands.Delivery) bool

	mgr     atomic.Pointer[pluginui.Manager]
	svc     atomic.Pointer[sshhost.Service]
	closed  atomic.Bool
	hostCtx context.Context
	cancel  context.CancelFunc

	// mountedPlugins 以零互斥锁方式记录经本宿主挂载过终端的插件 ID，供 Close 时逐一停止残留 PTY 读泵。
	mountedPlugins sync.Map

	// attachTerminalFn 为包内可替换终端附着入口，生产默认直连 sshhost.Service.AttachTerminal。
	attachTerminalFn func(ctx context.Context, svc *sshhost.Service, lease sshhost.Lease, connectionID string) (*terminalAttach, error)
}

// New 构造新的 SSH 宿主控制器，并绑定派生自运行时的宿主级取消上下文。
func New(deps Deps) *Host {
	rt := deps.RT
	if rt == nil && deps.App != nil {
		rt = deps.App.RT
	}
	parentCtx := context.Background()
	if rt != nil && rt.LifeCtx != nil {
		parentCtx = rt.LifeCtx
	}
	hostCtx, cancel := context.WithCancel(parentCtx)
	h := &Host{
		app:                 deps.App,
		rt:                  rt,
		dataDir:             strings.TrimSpace(deps.DataDir),
		pluginRT:            deps.PluginRuntime,
		newAssistantPane:    deps.NewAssistantPane,
		sendToAssistantView: deps.SendToAssistantView,
		hostCtx:             hostCtx,
		cancel:              cancel,
		attachTerminalFn:    defaultAttachTerminal,
	}
	if deps.Manager != nil {
		h.mgr.Store(deps.Manager)
	}
	return h
}

// BindManager 在插件 UI 管理器就绪后原子绑定管理器句柄；宿主已关闭时忽略。
func (h *Host) BindManager(mgr *pluginui.Manager) {
	if h == nil || h.closed.Load() {
		return
	}
	h.mgr.Store(mgr)
}

// Service 无锁返回当前已初始化的特权 SSH 宿主服务；未初始化或宿主已关闭时返回 nil。
func (h *Host) Service() *sshhost.Service {
	if h == nil || h.closed.Load() {
		return nil
	}
	return h.svc.Load()
}

// EnsureService 幂等初始化主壳特权 SSH 宿主服务，并接通按租约定向投递的实时事件、角标与断连中继回收。
// 使用 atomic.Pointer.CompareAndSwap 发布单例，零互斥锁；宿主关闭后拒绝新建并直接返回 nil。
func (h *Host) EnsureService(dataDir string) *sshhost.Service {
	if h == nil || h.closed.Load() {
		return nil
	}
	if existing := h.svc.Load(); existing != nil {
		return existing
	}
	dir := cmp.Or(strings.TrimSpace(dataDir), h.resolveDataDir())
	mgrPtr := &h.mgr
	pluginRTFn := h.pluginRT
	closedFlag := &h.closed
	svc, err := sshhost.NewServiceWithHostEvents(dir, sshhost.HostEventSink{
		DefaultPluginID: opsssh.PluginID,
		Emit: func(lease sshhost.Lease, event string, payload any) {
			if closedFlag.Load() {
				return
			}
			dispatchHostEvent(mgrPtr.Load(), pluginRTFn, lease, event, payload)
		},
		OnBadgeChange: func(pending int) {
			if closedFlag.Load() {
				return
			}
			if mgr := mgrPtr.Load(); mgr != nil {
				mgr.SetSlotBadge(opsssh.PluginID, RailBadgeTarget, pending)
			}
		},
		OnReleaseRelay: func(pluginID, connectionID string) {
			if mgr := mgrPtr.Load(); mgr != nil {
				mgr.ReleaseTerminalRelay(pluginID, connectionID)
			}
		},
	})
	if err != nil {
		log.Printf("sshhost init warning: %v", err)
		return nil
	}
	if !h.svc.CompareAndSwap(nil, svc) {
		svc.Close()
		if h.closed.Load() {
			return nil
		}
		return h.svc.Load()
	}
	// 因为构造期间可能并发发生 Close，所以发布后必须复核关闭位并立即回收，防止关闭后泄漏运行中的服务。
	if h.closed.Load() {
		if swapped := h.svc.Swap(nil); swapped != nil {
			swapped.Close()
		}
		return nil
	}
	svc.StartMetrics(h.lifeCtx())
	return svc
}

// Lease 构造指定插件在当前运行时实例代际下的 SSH 租约。
func (h *Host) Lease(pluginID string) sshhost.Lease {
	lease := sshhost.Lease{PluginID: strings.TrimSpace(pluginID)}
	if h != nil && h.pluginRT != nil {
		if rt := h.pluginRT(); rt != nil {
			lease.InstanceGen = rt.InstanceGen(lease.PluginID)
		}
	}
	return lease
}

// AuthorizeLocalDir 为指定插件登记经用户手势选择的本地目录授权。
// 宿主已关闭返回 sshhost.ErrServiceClosed，服务尚未初始化返回 ErrServiceUnavailable。
func (h *Host) AuthorizeLocalDir(pluginID, dir string) error {
	svc, err := h.requireService()
	if err != nil {
		return err
	}
	return svc.AuthorizeLocalDir(pluginID, dir)
}

// RevokePluginBefore 按截断实例代际撤销插件的旧 SSH 租约资源；当 disabled 为 true 时同步清空授权路径并停止该插件全部终端读泵。
func (h *Host) RevokePluginBefore(pluginID string, cutoffGen uint64, disabled bool) {
	if h == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	if svc := h.svc.Load(); svc != nil {
		svc.RevokePluginBefore(pid, cutoffGen, disabled)
	}
	if disabled {
		if mgr := h.manager(); mgr != nil {
			mgr.ReleasePluginTerminalRelays(pid)
		}
		h.mountedPlugins.Delete(pid)
	}
}

// PendingApprovals 返回当前等待人工确认的 SSH 远端命令摘要列表，供通知中心组装通知项而无需直接依赖 sshhost。
func (h *Host) PendingApprovals() []PendingApprovalItem {
	svc := h.Service()
	if svc == nil || svc.Gate() == nil {
		return nil
	}
	pending := svc.Gate().Pending()
	if len(pending) == 0 {
		return nil
	}
	items := make([]PendingApprovalItem, 0, len(pending))
	for _, req := range pending {
		cmd := strings.TrimSpace(req.ProposedCommand)
		if runes := []rune(cmd); len(runes) > maxApprovalCommandPreviewRunes {
			cmd = string(runes[:maxApprovalCommandPreviewRunes-1]) + "…"
		}
		hostLabel := cmp.Or(strings.TrimSpace(req.HostName), strings.TrimSpace(req.HostID))
		items = append(items, PendingApprovalItem{
			ID:              "ssh-apr-" + req.ApprovalID,
			ApprovalID:      req.ApprovalID,
			SessionID:       req.SessionID,
			HostID:          req.HostID,
			HostName:        req.HostName,
			ProposedCommand: req.ProposedCommand,
			Title:           hostLabel + ": " + cmd,
			PageID:          RailBadgeTarget,
		})
	}
	return items
}

// Close 幂等关闭 SSH 宿主：取消全部在途异步任务、关闭底层 sshhost.Service 并停止 Manager 中归属的终端读泵与常驻终端。
// 关闭后宿主将拒绝一切新建服务、挂载、授权、选择与批处理任务。
func (h *Host) Close() {
	if h == nil || !h.closed.CompareAndSwap(false, true) {
		return
	}
	if h.cancel != nil {
		h.cancel()
	}
	if svc := h.svc.Swap(nil); svc != nil {
		svc.Close()
	}
	if mgr := h.manager(); mgr != nil {
		mgr.ReleasePluginTerminalRelays(opsssh.PluginID)
		h.mountedPlugins.Range(func(key, _ any) bool {
			if pid, ok := key.(string); ok && pid != "" && pid != opsssh.PluginID {
				mgr.ReleasePluginTerminalRelays(pid)
			}
			h.mountedPlugins.Delete(key)
			return true
		})
	} else {
		h.mountedPlugins.Range(func(key, _ any) bool {
			h.mountedPlugins.Delete(key)
			return true
		})
	}
}

func (h *Host) manager() *pluginui.Manager {
	if h == nil {
		return nil
	}
	return h.mgr.Load()
}

func (h *Host) lifeCtx() context.Context {
	if h != nil && h.hostCtx != nil {
		return h.hostCtx
	}
	if h != nil && h.rt != nil && h.rt.LifeCtx != nil {
		return h.rt.LifeCtx
	}
	return context.Background()
}

func (h *Host) requireService() (*sshhost.Service, error) {
	if h == nil {
		return nil, ErrServiceUnavailable
	}
	if h.closed.Load() {
		return nil, sshhost.ErrServiceClosed
	}
	svc := h.svc.Load()
	if svc == nil {
		return nil, ErrServiceUnavailable
	}
	return svc, nil
}

func (h *Host) resolveDataDir() string {
	if h == nil {
		return ""
	}
	if h.dataDir != "" {
		return h.dataDir
	}
	if h.app != nil && strings.TrimSpace(h.app.DataDir) != "" {
		return strings.TrimSpace(h.app.DataDir)
	}
	if h.rt != nil && h.rt.Data != nil {
		return strings.TrimSpace(h.rt.Data.DataDir)
	}
	return ""
}

// dispatchHostEvent 将 SSH 宿主实时事件定向投递到匹配当前租约与实例代际的活跃原生页表面；
// 未挂载或实例已换代时直接丢弃，严禁广播或离线缓存待执行指令。
func dispatchHostEvent(
	mgr *pluginui.Manager,
	pluginRTFn func() *pluginruntime.Runtime,
	lease sshhost.Lease,
	event string,
	payload any,
) {
	norm := lease.Normalized()
	pid := norm.PluginID
	if mgr == nil || pid == "" {
		return
	}
	if norm.InstanceGen > 0 && pluginRTFn != nil {
		if rt := pluginRTFn(); rt != nil && rt.InstanceGen(pid) != norm.InstanceGen {
			return
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	wantGenTag := norm.InstanceTag()
	for _, surf := range mgr.ActiveNativeSurfaces(pid) {
		if surf.Slot != pluginapi.UISlotPage {
			continue
		}
		if wantGenTag != "" && surf.InstanceGeneration != "" && surf.InstanceGeneration != wantGenTag {
			continue
		}
		mgr.DispatchHostNativeViewEvent(surf.SurfaceID, surf.SlotID, event, raw)
	}
}

func spawn(appRT *state.Runtime, fn func()) {
	if appRT != nil {
		appRT.Spawn(fn)
		return
	}
	go fn()
}

// postToUI 将回调安全投递至 UI 主线程并返回是否成功投递；仅当 fallbackDirect 为 true 且处于无头测试模式时内联执行。
func postToUI(c *ui.Context, rt *state.Runtime, fallbackDirect bool, fn func()) bool {
	if fn == nil {
		return false
	}
	if c != nil {
		c.Post(fn)
		return true
	}
	if rt != nil && rt.HasDispatch() {
		rt.Dispatch(fn)
		return true
	}
	if fallbackDirect {
		fn()
		return true
	}
	return false
}
