// inspect_poller.go 承载浏览器元素检视轮询表（纯 string 键 sync.Map）、单调 CAS 替换与身份校验，
// 保证旧检查任务迟到退出或旧代际事件绝不误删已替换安装的新任务（A017）。
package web

import (
	"cmp"
	"context"
	"encoding/json"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	pluginruntime "plume/internal/plugin/runtime"
)

type webInspectPollerEntry struct {
	pluginID    string
	instanceGen uint64
	surfaceID   string
	mountSeq    uint64
	tabID       string
	cancel      context.CancelFunc
	done        chan struct{}
}

// WebInspectPollerMeta 描述单会话浏览器元素检视轮询的身份代际、挂载序号与取消函数，供单调 CAS 替换校验。
type WebInspectPollerMeta struct {
	PluginID    string
	InstanceGen uint64
	SurfaceID   string
	MountSeq    uint64
	Cancel      func()
}

func webInspectEntryMeta(raw any) (WebInspectPollerMeta, bool) {
	e, ok := raw.(*webInspectPollerEntry)
	if !ok || e == nil {
		return WebInspectPollerMeta{}, false
	}
	return WebInspectPollerMeta{
		PluginID:    e.pluginID,
		InstanceGen: e.instanceGen,
		SurfaceID:   e.surfaceID,
		MountSeq:    e.mountSeq,
		Cancel:      e.cancel,
	}, true
}

func abortWebInspectEntry(entry *webInspectPollerEntry) bool {
	if entry == nil {
		return false
	}
	if entry.cancel != nil {
		entry.cancel()
	}
	if entry.done != nil {
		close(entry.done)
	}
	return false
}

// InspectPollerSnapshot 返回指定会话当前活跃检视轮询的只读元信息与退出信号通道。
func (h *Host) InspectPollerSnapshot(sid string) (WebInspectPollerMeta, <-chan struct{}, bool) {
	if h == nil {
		return WebInspectPollerMeta{}, nil, false
	}
	raw, ok := h.inspectCancels.Load(sid)
	if !ok {
		return WebInspectPollerMeta{}, nil, false
	}
	e, ok := raw.(*webInspectPollerEntry)
	if !ok || e == nil {
		return WebInspectPollerMeta{}, nil, false
	}
	meta, _ := webInspectEntryMeta(e)
	return meta, e.done, true
}

// CancelInspectPoller 摘除并取消指定会话的活跃元素检视轮询。
func (h *Host) CancelInspectPoller(sid string) {
	if h == nil {
		return
	}
	if prev, loaded := h.inspectCancels.LoadAndDelete(sid); loaded {
		if cur, ok := webInspectEntryMeta(prev); ok && cur.Cancel != nil {
			cur.Cancel()
		}
	}
}

// CancelInspectPollersMatching 原子摘除并取消所有满足条件的检视轮询。
func (h *Host) CancelInspectPollersMatching(match func(WebInspectPollerMeta) bool) {
	if h == nil {
		return
	}
	CancelWebInspectPollersMatching(&h.inspectCancels, match, webInspectEntryMeta)
}

// CancelInspectPollerIfMatching 仅当当前轮询归属同一插件且代际/序号不晚于来源事件时执行取消（A017）。
func (h *Host) CancelInspectPollerIfMatching(sid, pluginID string, instanceGen, mountSeq uint64) {
	if h == nil {
		return
	}
	CancelWebInspectPollerIfMatching(&h.inspectCancels, sid, pluginID, instanceGen, mountSeq, webInspectEntryMeta)
}

// CancelInspectPollersByPluginBefore 取消指定插件在 maxInstanceGen（含）之前的全部检视轮询。
func (h *Host) CancelInspectPollersByPluginBefore(pluginID string, maxInstanceGen uint64) {
	if pid := strings.TrimSpace(pluginID); pid != "" {
		h.CancelInspectPollersMatching(func(e WebInspectPollerMeta) bool {
			return e.PluginID == pid && e.InstanceGen <= maxInstanceGen
		})
	}
}

// CancelInspectPollersByInstance 仅取消匹配精确 (pluginID, instanceGen) 的检视轮询。
func (h *Host) CancelInspectPollersByInstance(pluginID string, instanceGen uint64) {
	if pid := strings.TrimSpace(pluginID); pid != "" && instanceGen > 0 {
		h.CancelInspectPollersMatching(func(e WebInspectPollerMeta) bool {
			return e.PluginID == pid && e.InstanceGen == instanceGen
		})
	}
}

// CancelInspectPollersBySurface 取消指定表面标识列表上的全部检视轮询。
func (h *Host) CancelInspectPollersBySurface(surfaceIDs ...string) {
	h.CancelInspectPollersMatching(func(e WebInspectPollerMeta) bool {
		return slices.Contains(surfaceIDs, e.SurfaceID)
	})
}

// CancelAllInspectPollers 取消当前宿主内所有活跃的检视轮询。
func (h *Host) CancelAllInspectPollers() {
	h.CancelInspectPollersMatching(func(WebInspectPollerMeta) bool { return true })
}

// StopBrowserInspectForAgent 在 Agent 接管浏览器操作前停止当前会话的元素检视并退出检视态。
func (h *Host) StopBrowserInspectForAgent(mgr *deskweb.BrowserManager, sid string) {
	if h == nil {
		return
	}
	h.CancelInspectPoller(sid)
	if mgr == nil {
		return
	}
	if ctrlHandle, _ := mgr.ResolveControlHandle(sid, ""); ctrlHandle != nil {
		if im, ok := ctrlHandle.(interface{ SetInspectMode(bool) }); ok && im != nil {
			h.runWebControlUI(func() { im.SetInspectMode(false) })
		}
	}
}

func (h *Host) bindWebInspectPoller(sid string, entry *webInspectPollerEntry) bool {
	rt := h.pluginRT()
	reg := func() bool {
		return rt == nil || (entry.instanceGen > 0 &&
			rt.RegisterInstanceCleanup(entry.pluginID, entry.instanceGen, "web.inspect:"+sid, func() {
				h.CancelInspectPollersByInstance(entry.pluginID, entry.instanceGen)
			}))
	}
	if !reg() {
		return abortWebInspectEntry(entry)
	}
	if !CompareAndInstallWebInspectPoller(&h.inspectCancels, sid, entry, webInspectEntryMeta) {
		return abortWebInspectEntry(entry)
	}
	if !reg() {
		h.inspectCancels.CompareAndDelete(sid, entry)
		return abortWebInspectEntry(entry)
	}
	return true
}

// StartInspectPoller 启动单会话元素检视轮询协程：绑定真实实例代际与挂载序号，
// 捕获元素后经 InvokeUIRPCSync 回写插件，退出时严格按指针比对 CompareAndDelete 避免误删新任务（A017）。
func (h *Host) StartInspectPoller(
	pluginID string,
	instanceGen uint64,
	surfaceID string,
	mountSeq uint64,
	sid, tabID string,
) {
	uiMgr := h.pluginUIMgrRef()
	if h == nil || h.deps.RT == nil || uiMgr == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	targetSurf := h.PanelSurfaceID(pid, cmp.Or(strings.TrimSpace(surfaceID), webbrowser.PanelSlotID))
	_, activeGen, activeSeq, _, hadActive := uiMgr.ActiveSurfaceIdentity(targetSurf)
	if mountSeq > 0 && (!hadActive || (activeSeq > 0 && activeSeq != mountSeq)) {
		return
	}
	initGen := activeGen
	initSeq := cmp.Or(mountSeq, activeSeq)
	if instanceGen == 0 {
		if rt := h.pluginRT(); rt != nil {
			instanceGen = rt.InstanceGen(pid)
		}
	}
	ctx, cancel := context.WithCancel(cmp.Or(h.deps.RT.LifeCtx, context.Background()))
	entry := &webInspectPollerEntry{
		pluginID:    pid,
		instanceGen: instanceGen,
		surfaceID:   targetSurf,
		mountSeq:    initSeq,
		tabID:       strings.TrimSpace(tabID),
		cancel:      cancel,
		done:        make(chan struct{}),
	}
	if !h.bindWebInspectPoller(sid, entry) {
		return
	}
	// 后台轮询闭包仅捕获线程安全的原子指针、sync.Map、uiMgr 与插件运行时句柄，严禁触碰主线程 UI 状态。
	svcPtr := &h.svc
	cancels := &h.inspectCancels
	pluginRTFn := h.deps.PluginRuntime
	lease := deskweb.Lease{PluginID: pid, InstanceGen: instanceGen}.Normalize()
	pollOnce := func() bool {
		svc := svcPtr.Load()
		_, curGen, curSeq, _, active := uiMgr.ActiveSurfaceIdentity(targetSurf)
		if !pluginHasEnabledCapability(pluginRTFn, pluginID, pluginapi.CapBrowser) ||
			!IsInspectPollerIdentityValid(svc, lease, targetSurf, initGen, initSeq, hadActive, curGen, curSeq, active) {
			return true
		}
		mgr := svc.BrowserManager()
		if mgr == nil || len(mgr.ListTabs(sid)) == 0 {
			return true
		}
		if tid := strings.TrimSpace(tabID); tid != "" {
			if _, exists := mgr.TabInfoByID(sid, tid); !exists {
				return true
			}
		}
		ctrlHandle, resolvedTab := mgr.ResolveControlHandle(sid, tabID)
		if ctrlHandle == nil {
			return false
		}
		ip, ok := ctrlHandle.(interface {
			PopInspectCapture(context.Context) (*deskweb.InspectCapture, bool)
		})
		if !ok || ip == nil {
			return true
		}
		popCtx, popCancel := context.WithTimeout(ctx, WebReadOnlyTimeout)
		capData, got := ip.PopInspectCapture(popCtx)
		popCancel()
		if !got || capData == nil || strings.TrimSpace(capData.Selector) == "" {
			return false
		}
		params := BuildInspectCaptureParams(capData, resolvedTab)
		rpcCtx, rpcCancel := context.WithTimeout(ctx, WebPanelRPCTimeout)
		defer rpcCancel()
		instGen, liveSeq, _, idErr := uiMgr.WaitSurfaceIdentity(rpcCtx, pluginID, targetSurf)
		if idErr != nil {
			return true
		}
		if (initGen != "" && instGen != initGen) || (initSeq > 0 && liveSeq != initSeq) {
			return true
		}
		if curSeq := svc.CurrentSurfaceMountSeq(lease, targetSurf); curSeq > 0 && curSeq != liveSeq {
			return true
		}
		args, err := json.Marshal(pluginapi.WebSurfaceActionRequest{
			ActionID:   "inspect_capture",
			ResourceID: resolvedTab,
			MountSeq:   liveSeq,
			Params:     params,
		})
		if err != nil {
			return true
		}
		if _, rpcErr := uiMgr.InvokeUIRPCSync(rpcCtx, pluginID, instGen, liveSeq, pluginapi.UIRPCRequest{
			SurfaceID: targetSurf,
			Method:    pluginapi.WebSurfaceRPCAction,
			SessionID: sid,
			Args:      args,
		}); rpcErr != nil {
			log.Printf("web inspect capture writeback %s error: %v", targetSurf, rpcErr)
		}
		return true
	}
	h.deps.RT.Spawn(func() {
		defer func() {
			cancel()
			// 因为新检查任务可能已替换当前槽位，所以必须以指针精确比对 CompareAndDelete，防止旧任务迟到退出误删新项（A017）。
			cancels.CompareAndDelete(sid, entry)
			close(entry.done)
		}()
		if pollOnce() {
			return
		}
		ticker := time.NewTicker(60 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if pollOnce() {
					return
				}
			}
		}
	})
}

func pluginHasEnabledCapability(getRT func() *pluginruntime.Runtime, pluginID string, cap pluginapi.Capability) bool {
	if getRT == nil {
		return false
	}
	pid := strings.TrimSpace(pluginID)
	want := strings.TrimSpace(string(cap))
	if pid == "" || want == "" {
		return false
	}
	e, ok := pluginCatalogEntry(getRT(), pid)
	return ok && e.Status == "enabled" && slices.Contains(e.Capabilities, want)
}

// CompareAndInstallWebInspectPoller 在 sync.Map 中以单调 CAS 安装新元素检视轮询：
// 若当前槽位已登记同插件更高实例代际或同代更高 MountSeq 的活跃轮询，则拒绝旧请求覆写。
func CompareAndInstallWebInspectPoller(
	m *sync.Map,
	sid string,
	entry any,
	meta func(any) (WebInspectPollerMeta, bool),
) bool {
	cand, ok := meta(entry)
	if m == nil || !ok {
		return false
	}
	for {
		existing, loaded := m.LoadOrStore(sid, entry)
		if !loaded {
			return true
		}
		cur, okCur := meta(existing)
		if okCur && cur.PluginID == cand.PluginID &&
			(cur.InstanceGen > cand.InstanceGen ||
				(cur.InstanceGen == cand.InstanceGen && cur.MountSeq > cand.MountSeq)) {
			return false
		}
		if m.CompareAndSwap(sid, existing, entry) {
			if okCur && cur.Cancel != nil {
				cur.Cancel()
			}
			return true
		}
	}
}

// CancelWebInspectPollerIfMatching 仅当当前登记的轮询归属同一插件且其代际/序号不晚于取消事件来源时才执行取消，
// 防止旧代际或旧挂载序号的 inspect_changed(false) 误杀新代际活跃检视轮询（A017）。
func CancelWebInspectPollerIfMatching(
	m *sync.Map,
	sid, pluginID string,
	instanceGen, mountSeq uint64,
	meta func(any) (WebInspectPollerMeta, bool),
) {
	pid := strings.TrimSpace(pluginID)
	if m == nil || sid == "" || pid == "" {
		return
	}
	existing, ok := m.Load(sid)
	if !ok {
		return
	}
	cur, okCur := meta(existing)
	if !okCur || cur.PluginID != pid {
		return
	}
	if instanceGen > 0 && cur.InstanceGen > instanceGen {
		return
	}
	if instanceGen > 0 && cur.InstanceGen == instanceGen && mountSeq > 0 && cur.MountSeq > mountSeq {
		return
	}
	if m.CompareAndDelete(sid, existing) && cur.Cancel != nil {
		cur.Cancel()
	}
}

// CancelWebInspectPollersMatching 原子摘除并取消 sync.Map 中满足 match 条件的所有元素检视轮询。
func CancelWebInspectPollersMatching(
	m *sync.Map,
	match func(WebInspectPollerMeta) bool,
	meta func(any) (WebInspectPollerMeta, bool),
) {
	if m == nil || match == nil {
		return
	}
	m.Range(func(k, v any) bool {
		if cur, ok := meta(v); ok && match(cur) {
			if m.CompareAndDelete(k, v) && cur.Cancel != nil {
				cur.Cancel()
			}
		}
		return true
	})
}

// IsInspectPollerIdentityValid 在 PopInspectCapture 前前置核对租约与表面挂载代际/序号，
// 避免孤儿检视协程在无采集数据时无限空转。
func IsInspectPollerIdentityValid(
	svc *deskweb.Service,
	lease deskweb.Lease,
	targetSurf, initGen string,
	initSeq uint64,
	hadActiveAtStart bool,
	curGen string,
	curSeq uint64,
	active bool,
) bool {
	if svc == nil || svc.IsLeaseRevoked(lease) {
		return false
	}
	if hadActiveAtStart && !active {
		return false
	}
	if active {
		if (initGen != "" && curGen != "" && curGen != initGen) || (initSeq > 0 && curSeq != initSeq) {
			return false
		}
	}
	if hostSeq := svc.CurrentSurfaceMountSeq(lease, targetSurf); initSeq > 0 && hostSeq > 0 && hostSeq != initSeq {
		return false
	}
	return true
}

// BuildInspectCaptureParams 将受控浏览器元素检视结果序列化为插件回写参数字典。
func BuildInspectCaptureParams(capData *deskweb.InspectCapture, tabID string) map[string]string {
	params := map[string]string{
		"tabId":     tabID,
		"url":       capData.URL,
		"title":     capData.Title,
		"selector":  capData.Selector,
		"tag":       capData.Tag,
		"text":      capData.Text,
		"outerHtml": capData.OuterHTML,
	}
	if len(capData.Styles) > 0 {
		if rawStyles, err := json.Marshal(capData.Styles); err == nil {
			params["styles"] = string(rawStyles)
		}
	}
	return params
}
