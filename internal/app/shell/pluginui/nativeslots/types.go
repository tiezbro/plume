// types.go 定义声明式侧栏底槽与原生模态窗宿主编排器（Controller）的零锁数据结构、静态目录条目与窄回调契约。
package nativeslots

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

const (
	// MaxFooterItems 限定侧栏底栏右侧最多同时展示的插件图标按钮数量，防止挤占设置按钮空间。
	MaxFooterItems = 4
	// FooterHoverOpenDelay 是底栏图标悬停后弹出快捷预览浮层的防抖延迟（与旧换肤工坊一致为 120ms）。
	FooterHoverOpenDelay = 120 * time.Millisecond
	// FooterHoverCloseDelay 是指针在触发按钮与浮层卡片间移动时的跨隙保活宽限（200ms）。
	FooterHoverCloseDelay = 200 * time.Millisecond
	// FooterUnmountGraceDelay 是浮层关闭后延后通知 UnmountUI 的空闲缓冲，避免高频重悬停反复启停。
	FooterUnmountGraceDelay = 2 * time.Second
	// ModalSkeletonTimeout 是模态窗首次打开后等待插件首帧文档的超时阈值，超时后展示重试与关闭反馈。
	ModalSkeletonTimeout = 5 * time.Second
)

// FooterSlotItem 描述已启用插件清单静态声明的 sidebar_footer_item 槽位元信息（启动零进程渲染）。
type FooterSlotItem struct {
	PluginID    string
	DisplayName string
	Generation  string
	SlotID      string
	Title       string
	Icon        string
	ModalSlotID string
	Order       int
}

// SurfaceID 返回该侧栏底槽对应的规范表面标识。
func (f FooterSlotItem) SurfaceID() string {
	return SurfaceKey(f.PluginID, f.SlotID)
}

// ModalSlotItem 描述已启用插件清单静态声明的 modal 槽位元信息。
type ModalSlotItem struct {
	PluginID    string
	DisplayName string
	Generation  string
	SlotID      string
	Title       string
	Icon        string
	Order       int
}

// SurfaceID 返回该模态窗槽位对应的规范表面标识。
func (m ModalSlotItem) SurfaceID() string {
	return SurfaceKey(m.PluginID, m.SlotID)
}

// SurfaceKey 返回声明式外部槽位统一的表面标识键（ext:<pluginID>:<slotID>）。
func SurfaceKey(pluginID, slotID string) string {
	return "ext:" + strings.TrimSpace(pluginID) + ":" + strings.TrimSpace(slotID)
}

// Host 封装 nativeslots 依赖的最小宿主窄回调集合（主 UI 线程独占，零互斥锁、零循环导入）。
type Host struct {
	Surfaces               *pluginsurface.State
	CatalogVersion         func() uint64
	FooterSlots            func() []FooterSlotItem
	ModalSlots             func() []ModalSlotItem
	MountSlot              func(pluginID, generation, slotID, surfaceID string, kind pluginapi.UISlotKind)
	UnmountSlot            func(pluginID, surfaceID, reason string)
	IsGenerationAlive      func(pluginID, generation string) bool
	IsPopoverBlocked       func() bool
	WatchOverlayVersion    func() uint64
	CloseTransientPopovers func()
	PrepareOpenModal       func()
	ReduceMotion           func() bool
	OnStateChanged         func()
}

type footerMountRec struct {
	pluginID   string
	generation string
	slotID     string
	surfaceID  string
	unmountCnl func()
}

type activeModalState struct {
	PluginID    string
	DisplayName string
	Generation  string
	SlotID      string
	SurfaceID   string
	Title       string
	Icon        string
	TimedOut    bool
}

// Controller 仅在主 UI 线程读写，零互斥锁地协调底栏插件悬停浮层与两层原生模态窗的完整生命周期。
type Controller struct {
	host Host
	rev  *ui.Signal[uint64]

	// 侧栏底槽与 120ms 悬停浮层状态
	anchors              map[string]ui.Element
	lastAnchorRect       map[string]ui.Rect
	hoveredKey           string
	hoveredItem          FooterSlotItem
	cardHovered          bool
	popoverOpenKey       string
	popoverOpenItem      FooterSlotItem
	waitingDocKey        string
	waitingDocItem       FooterSlotItem
	popoverSuppressedKey string
	mountedFooters       map[string]*footerMountRec
	openCancel           func()
	closeCancel          func()
	popoverCtx           *ui.Context

	// 原生模态窗与嵌入式子弹窗状态
	activeModal           *activeModalState
	modalTrack            theme.DialogMotionTrack
	subDialogTrack        theme.DialogMotionTrack
	suppressBackdropPress bool
	dismissedSubDialogKey string
	skeletonCancel        func()
}

// New 构造零锁声明式原生轻槽位编排器。
func New(host Host) *Controller {
	return &Controller{
		host:           host,
		rev:            ui.NewSignal(uint64(0)),
		anchors:        map[string]ui.Element{},
		lastAnchorRect: map[string]ui.Rect{},
		mountedFooters: map[string]*footerMountRec{},
	}
}

func (c *Controller) bump() {
	if c == nil {
		return
	}
	if c.rev != nil {
		c.rev.Set(c.rev.Peek() + 1)
	}
	if c.host.OnStateChanged != nil {
		c.host.OnStateChanged()
	}
}

// HasModalOpen 报告当前是否有声明式插件原生模态窗处于打开态（驱动暗幕压暗、WebView 遮挡与拖放拦截）。
func (c *Controller) HasModalOpen() bool {
	return c != nil && c.activeModal != nil
}

// HasPopoverOpen 报告当前是否有声明式侧栏底槽悬停浮层处于打开态。
func (c *Controller) HasPopoverOpen() bool {
	return c != nil && c.popoverOpenKey != ""
}

// IsSurfaceAlive 核验指定表面是否仍处于本编排器活跃打开态且插件代际存活（供异步选图回流防错代校验）。
func (c *Controller) IsSurfaceAlive(owner, generation, surfaceID string) bool {
	if c == nil || owner == "" || surfaceID == "" {
		return false
	}
	if c.host.IsGenerationAlive != nil && !c.host.IsGenerationAlive(owner, generation) {
		return false
	}
	if m := c.activeModal; m != nil && m.PluginID == owner && m.SurfaceID == surfaceID {
		return generation == "" || m.Generation == "" || m.Generation == generation
	}
	if c.popoverOpenKey != "" && c.popoverOpenKey == surfaceID && c.popoverOpenItem.PluginID == owner {
		return generation == "" || c.popoverOpenItem.Generation == "" || c.popoverOpenItem.Generation == generation
	}
	return false
}

// OpenModal 按声明式目录核验并打开目标插件的原生模态窗，立即释放冲突瞬态弹层并异步唤醒插件。
func (c *Controller) OpenModal(pluginID, slotID string) bool {
	if c == nil {
		return false
	}
	item, ok := c.findModalSlot(pluginID, slotID)
	if !ok {
		return false
	}
	c.DismissPopover()
	if c.host.PrepareOpenModal != nil {
		c.host.PrepareOpenModal()
	}
	surfID := item.SurfaceID()
	if c.activeModal != nil {
		if c.activeModal.PluginID == item.PluginID && c.activeModal.SurfaceID == surfID {
			c.activeModal.TimedOut = false
			c.mountModalSlot(c.activeModal)
			c.bump()
			return true
		}
		c.closeActiveModalInternal("replaced")
	}
	c.stopSkeletonTimer()
	c.dismissedSubDialogKey = ""
	c.suppressBackdropPress = false
	c.activeModal = &activeModalState{
		PluginID:    item.PluginID,
		DisplayName: item.DisplayName,
		Generation:  item.Generation,
		SlotID:      item.SlotID,
		SurfaceID:   surfID,
		Title:       firstNonEmpty(item.Title, item.DisplayName, item.PluginID),
		Icon:        item.Icon,
	}
	c.mountModalSlot(c.activeModal)
	c.bump()
	return true
}

// CloseModal 立即释放匹配的原生模态窗 UI，走独立取消通道异步通知插件并清理全部本地草稿与底层挂载。
func (c *Controller) CloseModal(pluginID, slotID string) {
	if c == nil || c.activeModal == nil {
		return
	}
	m := c.activeModal
	pid := strings.TrimSpace(pluginID)
	sid := strings.TrimSpace(slotID)
	if pid != "" && m.PluginID != pid {
		return
	}
	if sid != "" && m.SlotID != sid && m.SurfaceID != sid {
		return
	}
	c.closeActiveModalInternal("modal_closed")
	c.bump()
}

// OnPluginDisabled 在插件停用或异常退出时立即撤下归属它的模态窗与底槽浮层，防止残留暗幕或假死阻塞界面。
func (c *Controller) OnPluginDisabled(pluginID string) {
	if c == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	changed := false
	if c.activeModal != nil && c.activeModal.PluginID == pid {
		c.closeActiveModalInternal("plugin_disabled")
		changed = true
	}
	if c.popoverOpenKey != "" && c.popoverOpenItem.PluginID == pid {
		c.closePopoverNow(false)
		changed = true
	}
	if c.hoveredKey != "" && c.hoveredItem.PluginID == pid {
		c.stopOpenTimer()
		c.hoveredKey = ""
		c.waitingDocKey = ""
		changed = true
	}
	for k, rec := range c.mountedFooters {
		if rec.pluginID == pid {
			if rec.unmountCnl != nil {
				rec.unmountCnl()
			}
			delete(c.mountedFooters, k)
		}
	}
	if changed {
		c.bump()
	}
}

// ReconcileCatalog 对账当前活跃底槽浮层与模态窗是否仍属于已启用且代际存活的插件，失配时立即安全关闭。
func (c *Controller) ReconcileCatalog() {
	if c == nil {
		return
	}
	changed := false
	if m := c.activeModal; m != nil {
		cur, ok := c.findModalSlot(m.PluginID, m.SlotID)
		alive := ok && (c.host.IsGenerationAlive == nil || c.host.IsGenerationAlive(m.PluginID, m.Generation))
		if !alive {
			c.closeActiveModalInternal("catalog_reconciled")
			changed = true
		} else if cur.Generation != "" && cur.Generation != m.Generation {
			m.Generation = cur.Generation
			c.mountModalSlot(m)
			changed = true
		}
	}
	if c.popoverOpenKey != "" {
		cur, ok := c.findFooterSlot(c.popoverOpenItem.PluginID, c.popoverOpenItem.SlotID)
		alive := ok && (c.host.IsGenerationAlive == nil || c.host.IsGenerationAlive(c.popoverOpenItem.PluginID, c.popoverOpenItem.Generation))
		if !alive || (cur.Generation != "" && cur.Generation != c.popoverOpenItem.Generation) {
			c.closePopoverNow(false)
			changed = true
		}
	}
	if changed {
		c.bump()
	}
}

func (c *Controller) findModalSlot(pluginID, slotID string) (ModalSlotItem, bool) {
	if c == nil || c.host.ModalSlots == nil {
		return ModalSlotItem{}, false
	}
	pid := strings.TrimSpace(pluginID)
	sid := strings.TrimSpace(slotID)
	if pid == "" {
		return ModalSlotItem{}, false
	}
	for _, it := range c.host.ModalSlots() {
		if it.PluginID != pid {
			continue
		}
		if sid == "" || it.SlotID == sid || it.SurfaceID() == sid {
			return it, true
		}
	}
	return ModalSlotItem{}, false
}

func (c *Controller) findFooterSlot(pluginID, slotID string) (FooterSlotItem, bool) {
	if c == nil || c.host.FooterSlots == nil {
		return FooterSlotItem{}, false
	}
	pid := strings.TrimSpace(pluginID)
	sid := strings.TrimSpace(slotID)
	for _, it := range c.host.FooterSlots() {
		if it.PluginID == pid && (sid == "" || it.SlotID == sid || it.SurfaceID() == sid) {
			return it, true
		}
	}
	return FooterSlotItem{}, false
}

func (c *Controller) isGenerationAlive(pluginID, generation string) bool {
	if c == nil || c.host.IsGenerationAlive == nil {
		return true
	}
	return c.host.IsGenerationAlive(pluginID, generation)
}

func (c *Controller) isPopoverBlocked() bool {
	if c == nil {
		return true
	}
	if c.activeModal != nil {
		return true
	}
	return c.host.IsPopoverBlocked != nil && c.host.IsPopoverBlocked()
}

func (c *Controller) stopSkeletonTimer() {
	if c != nil && c.skeletonCancel != nil {
		c.skeletonCancel()
		c.skeletonCancel = nil
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
