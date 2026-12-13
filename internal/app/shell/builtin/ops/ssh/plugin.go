// Package ssh 实现 plume.ssh SSH/SFTP 三栏运维台与独立 AI 运维助手的 L3 原生 MyGo 1.0 UI。
// 严禁反向导入 plume/internal/app/shell，亦严禁调用 terminal.UseTheme 或在界面/模型中回显密码。
//
// plugin.go 定义 Plugin 主体、Manifest/Activate/Deactivate、RailPage/Notification/Settings/Agent/SessionEvent 契约接线。
package ssh

import (
	"context"
	"plume/internal/ui/tokens/theme"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"

	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/ui/tokens/icons"
)

// Host 声明 plume.ssh 与桌面壳层的最小显式回调契约。
type Host struct {
	ChildChat                     *chattranscript.Host
	HasAnyWindowFocused           func() bool
	SendMessageToViewWithDelivery func(
		v *state.SessionView, allowCreate bool, raw string,
		atts []state.PendingAttachment, qs []state.DraftQuote,
		deliver commands.Delivery, later bool,
	)
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

const (
	sshPluginPriority = 45
	sshRailOrder      = 40
	sshChildPaneID    = "ssh-ops-assistant"
)

var (
	_ stateplugins.BuiltinPlugin              = (*Plugin)(nil)
	_ stateplugins.Prioritized                = (*Plugin)(nil)
	_ stateplugins.RailPageContributor        = (*Plugin)(nil)
	_ stateplugins.RailPageSidebarContributor = (*Plugin)(nil)
	_ stateplugins.RailPageOverlayContributor = (*Plugin)(nil)
	_ stateplugins.NotificationContributor    = (*Plugin)(nil)
	_ stateplugins.SettingsContributor        = (*Plugin)(nil)
	_ stateplugins.AgentContributor           = (*Plugin)(nil)
	_ stateplugins.SessionEventSubscriber     = (*Plugin)(nil)
)

type sshLifecycle struct {
	host      stateplugins.HostContext
	pool      *domain.Pool
	gate      *domain.ApprovalGate
	poller    *domain.MetricsPoller
	runCtx    context.Context
	runCancel context.CancelFunc
}

// Plugin 是 plume.ssh SSH/SFTP 三栏运维台与 AI 运维助手的 L3 原生宿主适配器。
type Plugin struct {
	app       *state.App
	shellHost *Host

	life          atomic.Pointer[sshLifecycle]
	store         atomic.Pointer[domain.Store]
	assistantID   atomic.Pointer[string] // 本插件独立运维助手会话 ID，仅对该会话放行 ssh_sessions / ssh_run
	enabled       atomic.Bool
	onSSHPage     atomic.Bool
	windowFocused atomic.Bool

	// 运维台与自定义左侧栏交互态（仅主线程访问）
	tabs            []*sshTab
	activeTabID     string
	rightOpen       bool
	sftpOpen        bool
	hostSearch      string
	hostSearchEl    ui.Element
	collapsedGroups map[string]bool
	hostsScroll     *ui.ScrollState
	drawerScroll    *ui.ScrollState
	sftpScroll      *ui.ScrollState
	childPane       *chattranscript.ChildPane

	// MyGo 1.0 细粒度响应式信号（仅主线程读写）
	ui sshUISignals

	// 审批卡编辑草稿（按 approvalID 保存操作员改写的命令）
	approvalDrafts map[string]string
	sftpState      sftpUIState

	// 模态弹窗状态
	hostModal   *hostFormModal
	tofuModal   *tofuConfirmModal
	importModal *importPreviewModal
	importGen   uint64
	batchModal  *batchExecModal
}

// New 构造绑定应用共享状态内核与最小显式宿主回调的 SSH 运维台内置插件实例。
func New(a *state.App, h *Host) *Plugin {
	sh := h.orEmpty()
	p := &Plugin{
		app:            a,
		shellHost:      sh,
		rightOpen:      true,
		childPane:      chattranscript.NewChildPane(sh.ChildChat),
		approvalDrafts: map[string]string{},
	}
	p.windowFocused.Store(true)
	return p
}

// Manifest 声明 plume.ssh 的保留 ID、双语展示文案、服务器图标与可热停用能力。
func (p *Plugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             domain.PluginID,
		Version:        "1.0.0",
		Name:           func(m locales.Messages) string { return m.SshPluginName() },
		Desc:           func(m locales.Messages) string { return m.SshPluginDesc() },
		Category:       stateplugins.CategoryWorkspace,
		Icon:           icons.Server,
		DefaultEnabled: true,
		CanDisable:     true,
		Capabilities:   []string{"rail.page", "notifications", "agent.tools", "ssh.sftp"},
	}
}

// Priority 返回插件贡献派发优先级。
func (p *Plugin) Priority() int { return sshPluginPriority }

// Activate 激活 SSH 运维台插件：打开加密主机库、初始化连接池、强制审批门禁与失焦暂停监控轮询器。
func (p *Plugin) Activate(ctx stateplugins.HostContext) error {
	dataDir := p.resolveDataDir(ctx)
	st, err := domain.OpenStore(dataDir)
	if err != nil {
		return err
	}
	baseCtx := context.Background()
	if ctx != nil && ctx.Context() != nil {
		baseCtx = ctx.Context()
	} else if p.app != nil && p.app.RT != nil && p.app.RT.LifeCtx != nil {
		baseCtx = p.app.RT.LifeCtx
	}
	runCtx, cancel := context.WithCancel(baseCtx)
	pool := domain.NewPool(st)
	gate := domain.NewApprovalGate(func() { p.requestRepaint() })
	poller := domain.NewMetricsPoller(domain.MetricsInterval, func(sessionID string, snap domain.MetricsSnapshot) {
		p.onMetricsUpdate(sessionID, snap)
	})
	poller.SetActiveProbe(func() bool {
		// 后台监控协程仅允许读取原子焦点快照，严禁跨线程调用宿主 HasAnyWindowFocused 迭代窗口 map。
		return p.enabled.Load() && p.onSSHPage.Load() && p.windowFocused.Load()
	})

	p.store.Store(st)
	old := p.life.Swap(&sshLifecycle{
		host: ctx, pool: pool, gate: gate, poller: poller, runCtx: runCtx, runCancel: cancel,
	})
	if old != nil {
		if old.gate != nil {
			old.gate.DenyAll("ssh plugin reactivated")
		}
		if old.poller != nil {
			old.poller.Stop()
		}
		if old.runCancel != nil {
			old.runCancel()
		}
		if old.pool != nil {
			old.pool.CloseAll()
		}
	}

	p.enabled.Store(true)
	p.windowFocused.Store(true)
	p.syncMetricsActive()
	poller.Start(runCtx)
	if st.RecoveredFrom() != "" && ctx != nil {
		ctx.NotifyToast(locales.SshHostsVaultRecovered(), true)
	}
	if ctx != nil {
		ctx.RequestRepaint()
	}
	return nil
}

// Deactivate 停用 SSH 运维台插件：拒绝滞留审批、停止监控、关闭所有 SSH/SFTP 连接并完整清空全部界面与弹窗态。
func (p *Plugin) Deactivate(_ context.Context) error {
	p.enabled.Store(false)
	p.ui.mounted.Store(false)
	p.onSSHPage.Store(false)
	p.windowFocused.Store(false)

	old := p.life.Swap(nil)
	var (
		pool *domain.Pool
		host stateplugins.HostContext
	)
	if old != nil {
		pool = old.pool
		host = old.host
		if old.gate != nil {
			old.gate.DenyAll("ssh plugin deactivated")
		}
		if old.poller != nil {
			old.poller.SetActive(false)
			old.poller.Stop()
		}
		if old.runCancel != nil {
			old.runCancel()
		}
	}
	p.closeAllTabs()
	p.sftpOpen = false
	p.hostSearch, p.collapsedGroups = "", nil
	p.hostModal = nil
	p.tofuModal = nil
	p.importGen++
	p.importModal = nil
	p.batchModal = nil
	p.approvalDrafts = map[string]string{}
	p.ui.reset()
	if pool != nil {
		pool.CloseAll()
	}
	if p.childPane != nil {
		p.childPane.ReleaseAll()
	}
	if host != nil {
		host.RequestRepaint()
	}
	return nil
}

// Store 返回当前已打开的加密主机库（供单测与内部组件访问）。
func (p *Plugin) Store() *domain.Store { return p.store.Load() }

// Pool 返回当前活跃的 SSH 连接池。
func (p *Plugin) Pool() *domain.Pool {
	if st := p.life.Load(); st != nil {
		return st.pool
	}
	return nil
}

// Gate 返回 ssh_run 强制审批门禁。
func (p *Plugin) Gate() *domain.ApprovalGate {
	if st := p.life.Load(); st != nil {
		return st.gate
	}
	return nil
}

func (p *Plugin) metricsPoller() *domain.MetricsPoller {
	if st := p.life.Load(); st != nil {
		return st.poller
	}
	return nil
}

// --- RailPageContributor ---

// RailPages 向左侧活动栏注册「SSH 主机」独立页，并以待批 ssh_run 数量作为红点角标计数。
func (p *Plugin) RailPages(m locales.Messages) []stateplugins.RailPageSpec {
	if !p.enabled.Load() {
		return nil
	}
	p.syncMetricsActive()
	badge := 0
	if g := p.Gate(); g != nil {
		badge = g.PendingCount()
	}
	return []stateplugins.RailPageSpec{{
		ID:         domain.RailPageID,
		Title:      m.SshRailTitle(),
		Tooltip:    m.SshRailTooltip(),
		Icon:       icons.Server,
		BadgeCount: badge,
		Order:      sshRailOrder,
	}}
}

// HasRailPageOverlay 报告 SSH 独立页内是否打开模态弹窗，阻止宿主 Escape 绕过页内弹窗直接离开 SSH 页。
func (p *Plugin) HasRailPageOverlay() bool { return p.HasAnyModal() }

// --- NotificationContributor ---

// NotificationItems 在用户离开 SSH 页且存在待批 ssh_run 命令时向通知菜单贡献未读高优先级条目。
func (p *Plugin) NotificationItems(m locales.Messages) []stateplugins.NotificationItem {
	if !p.enabled.Load() {
		return nil
	}
	g := p.Gate()
	if g == nil {
		return nil
	}
	pending := g.Pending()
	if len(pending) == 0 {
		return nil
	}
	onSSHPage := p.app != nil && p.app.MainWindow().ActivePluginRailPage == domain.RailPageID
	items := make([]stateplugins.NotificationItem, 0, len(pending))
	for _, req := range pending {
		r := req
		items = append(items, stateplugins.NotificationItem{
			ID:        "ssh-apr-" + r.ID,
			SessionID: r.SessionID,
			Title:     r.HostName + ": " + clipRunes(r.Command, 48),
			Status:    m.SshNotifyPendingStatus(),
			Color:     theme.Peek().Danger,
			Unread:    !onSSHPage,
			Priority:  1,
			OnClick: func() {
				if p.app != nil {
					p.app.OpenPluginRailPage(domain.RailPageID)
					p.app.MainWindow().NotifyOpen = false
					p.app.Signals.Notify(kit.DomainOverlays, kit.DomainPlugins, kit.DomainSidebar, kit.DomainSettings)
				}
				p.setRightOpen(true)
				p.requestRepaint()
			},
		})
	}
	return items
}

// --- AgentContributor ---

// AgentTools 注册 ssh_sessions 与 ssh_run 两个运维工具。
func (p *Plugin) AgentTools() []agent.Tool {
	st := p.store.Load()
	life := p.life.Load()
	if st == nil || life == nil || life.pool == nil || life.gate == nil {
		return nil
	}
	return []agent.Tool{
		domain.NewSessionsTool(st, life.pool),
		domain.NewRunTool(st, life.pool, life.gate),
	}
}

// AgentHooks 注册仅针对 SSH 运维助手会话生效的系统提示词钩子。
func (p *Plugin) AgentHooks() []agent.Hook {
	return []agent.Hook{{Name: "ssh-ops-assistant", PromptHook: sshPromptHook{p: p}}}
}

// AllowToolForSession 严格限制仅本插件独立运维助手会话允许使用 ssh_sessions 与 ssh_run，主对话与其他子会话一律禁止。
func (p *Plugin) AllowToolForSession(sessionID string, toolName string) bool {
	if toolName != domain.ToolNameSessions && toolName != domain.ToolNameRun {
		return true
	}
	if !p.enabled.Load() {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	return p.isAssistantSession(sid)
}

// --- SessionEventSubscriber ---

// OnSessionEvent 订阅焦点与会话事件：离开 SSH 页时立即暂停 5s 资源监控轮询，删除助手会话时重置绑定。
func (p *Plugin) OnSessionEvent(ev stateplugins.SessionEvent) {
	if !p.enabled.Load() {
		return
	}
	switch ev.Kind {
	case stateplugins.EventPaneFocusChanged:
		p.dispatchUI(func() {
			if p.syncMetricsActive() {
				p.notifyMetrics()
			}
		})
	case stateplugins.EventSessionDeleted:
		if p.isAssistantSession(ev.SessionID) {
			p.clearAssistantIDIf(ev.SessionID)
		}
	}
}
