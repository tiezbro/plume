// workspace_state.go 维护按窗口/工作区共享的无锁 SSH 工作区协调状态，
// 在 BuildPage 与 BuildSidebar 之间同步选中主机、活跃连接、读模型快照、传输终态守卫与跨视图弹窗请求。
package ssh

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
)

// sshWorkspaces 仅在 MyGo UI 主线程访问，按字符串工作区键关联同一窗口内的 BuildPage 与 BuildSidebar，
// 引用计数归零时自动摘除，确保零锁且无跨测试/跨窗口残留。
var sshWorkspaces = map[string]*sshWorkspace{}

// sshWorkspace 承载同一窗口/工作区内主舞台与左侧主机树共享的无锁响应式读模型与协作信号。
type sshWorkspace struct {
	key  string
	refs int

	pageMounted    bool
	sidebarMounted bool

	stateGen           uint64
	uiPrefsGen         uint64
	uiPrefsVer         uint64
	initialLoaded      bool
	loadingState       bool
	stateReloadPending bool
	stateReloadView    pluginsurface.View
	stateDoneCbs       []func(error)

	hosts                []pluginapi.SSHHostView
	totalHosts           int
	pinnedHosts          map[string]bool
	collapsedGroups      map[string]bool
	sessions             []pluginapi.SSHConnectionRef
	disconnected         map[string]pluginapi.SSHConnectionRef
	disconnectedExitCode map[string]int
	approvals            []pluginapi.SSHApprovalView
	transfers            []pluginapi.SSHTransferView
	terminalXferSt       map[string]string
	selectedHostID       string
	activeConnID         string
	metricsPaused        bool
	recoveredNotice      string
	recoveredNoticeShown string

	hostForm            hostFormRequest
	pendingTofu         *pluginapi.SSHTrustHostKeyRequest
	importReqPending    bool
	batchReqPending     bool
	exportTplReqPending bool
	connectReq          *connectHostRequest

	hostsRev        *ui.Signal[uint64]
	uiPrefsRev      *ui.Signal[uint64]
	sessionsRev     *ui.Signal[uint64]
	metricsRev      *ui.Signal[uint64]
	approvalsRev    *ui.Signal[uint64]
	transfersRev    *ui.Signal[uint64]
	selectionRev    *ui.Signal[uint64]
	modalRev        *ui.Signal[uint64]
	refreshReqRev   *ui.Signal[uint64]
	importReqRev    *ui.Signal[uint64]
	batchReqRev     *ui.Signal[uint64]
	exportTplReqRev *ui.Signal[uint64]
	connectReqRev   *ui.Signal[uint64]
	errorSig        *ui.Signal[string]
	notifyToast     func(text string, isError bool)
	cache           *pluginsurface.ViewCache
	cacheHydrated   bool
}

const sshWorkspaceCacheKey = "ssh-ws"

type sshWorkspaceSnapshot struct {
	initialLoaded   bool
	hosts           []pluginapi.SSHHostView
	pinnedHosts     []string
	collapsedGroups []string
	totalHosts      int
	sessions        []pluginapi.SSHConnectionRef
	activeConnID    string
	selectedHostID  string
}

func newSSHWorkspace(key string) *sshWorkspace {
	return &sshWorkspace{
		key:                  key,
		pinnedHosts:          map[string]bool{},
		collapsedGroups:      map[string]bool{},
		disconnected:         map[string]pluginapi.SSHConnectionRef{},
		disconnectedExitCode: map[string]int{},
		terminalXferSt:       map[string]string{},
		hostsRev:             ui.NewSignal(uint64(0)),
		uiPrefsRev:           ui.NewSignal(uint64(0)),
		sessionsRev:          ui.NewSignal(uint64(0)),
		metricsRev:           ui.NewSignal(uint64(0)),
		approvalsRev:         ui.NewSignal(uint64(0)),
		transfersRev:         ui.NewSignal(uint64(0)),
		selectionRev:         ui.NewSignal(uint64(0)),
		modalRev:             ui.NewSignal(uint64(0)),
		refreshReqRev:        ui.NewSignal(uint64(0)),
		importReqRev:         ui.NewSignal(uint64(0)),
		batchReqRev:          ui.NewSignal(uint64(0)),
		exportTplReqRev:      ui.NewSignal(uint64(0)),
		connectReqRev:        ui.NewSignal(uint64(0)),
		errorSig:             ui.NewSignal(""),
	}
}

func (ws *sshWorkspace) hydrateCache(cache *pluginsurface.ViewCache) {
	if ws == nil || cache == nil {
		return
	}
	ws.cache = cache
	if ws.cacheHydrated || ws.initialLoaded || cache.Load == nil {
		return
	}
	ws.cacheHydrated = true
	raw, ok := cache.Load(sshWorkspaceCacheKey)
	if !ok {
		return
	}
	snap, ok := raw.(sshWorkspaceSnapshot)
	if !ok || !snap.initialLoaded {
		return
	}
	ws.initialLoaded = true
	ws.hosts = slices.Clone(snap.hosts)
	ws.pinnedHosts = sliceToSet(snap.pinnedHosts)
	ws.collapsedGroups = sliceToSet(snap.collapsedGroups)
	ws.totalHosts = snap.totalHosts
	ws.sessions = slices.Clone(snap.sessions)
	ws.activeConnID = snap.activeConnID
	ws.selectedHostID = snap.selectedHostID
}

func (ws *sshWorkspace) saveCacheSnapshot() {
	if ws == nil || ws.cache == nil || ws.cache.Save == nil || !ws.initialLoaded {
		return
	}
	ws.cache.Save(sshWorkspaceCacheKey, sshWorkspaceSnapshot{
		initialLoaded:   true,
		hosts:           slices.Clone(ws.hosts),
		pinnedHosts:     setToSlice(ws.pinnedHosts),
		collapsedGroups: setToSlice(ws.collapsedGroups),
		totalHosts:      ws.totalHosts,
		sessions:        slices.Clone(ws.sessions),
		activeConnID:    ws.activeConnID,
		selectedHostID:  ws.selectedHostID,
	})
}

// acquireWorkspace 获取当前窗口/工作区对应的共享状态实例并返回幂等释放函数（须在 ui.OnCleanup 中调用）。
func acquireWorkspace(v pluginsurface.View) (*sshWorkspace, func()) {
	key := workspaceKey(v)
	ws := sshWorkspaces[key]
	if ws == nil {
		ws = newSSHWorkspace(key)
		sshWorkspaces[key] = ws
	}
	ws.hydrateCache(v.Cache)
	ws.refs++
	released := false
	return ws, func() {
		if released {
			return
		}
		released = true
		ws.refs--
		if ws.refs <= 0 {
			ws.saveCacheSnapshot()
			ws.stateGen++
			ws.uiPrefsGen++
			ws.loadingState = false
			ws.stateReloadPending = false
			ws.stateReloadView = pluginsurface.View{}
			ws.stateDoneCbs = nil
			ws.hostForm = hostFormRequest{}
			ws.pendingTofu = nil
			ws.importReqPending = false
			ws.batchReqPending = false
			ws.exportTplReqPending = false
			ws.connectReq = nil
			if sshWorkspaces[key] == ws {
				delete(sshWorkspaces, key)
			}
		}
	}
}

func (ws *sshWorkspace) HostsSnapshot() []pluginapi.SSHHostView {
	_ = ws.hostsRev.Get()
	return ws.hosts
}

func (ws *sshWorkspace) SessionsSnapshot() []pluginapi.SSHConnectionRef {
	_ = ws.sessionsRev.Get()
	return ws.sessions
}

func (ws *sshWorkspace) ApprovalsSnapshot() []pluginapi.SSHApprovalView {
	_ = ws.approvalsRev.Get()
	return ws.approvals
}

func (ws *sshWorkspace) TransfersSnapshot(connID string) []pluginapi.SSHTransferView {
	_ = ws.transfersRev.Get()
	cid := strings.TrimSpace(connID)
	if cid == "" {
		return ws.transfers
	}
	out := make([]pluginapi.SSHTransferView, 0, len(ws.transfers))
	for _, x := range ws.transfers {
		if x.ConnectionID == cid {
			out = append(out, x)
		}
	}
	return out
}

func (ws *sshWorkspace) SelectedHostID() string {
	_ = ws.selectionRev.Get()
	return ws.selectedHostID
}

func (ws *sshWorkspace) ActiveConnectionID() string {
	_ = ws.sessionsRev.Get()
	return ws.activeConnID
}

func (ws *sshWorkspace) MetricsPaused() bool {
	_ = ws.metricsRev.Get()
	return ws.metricsPaused
}

func (ws *sshWorkspace) FindHost(hostID string) (pluginapi.SSHHostView, bool) {
	if i := slices.IndexFunc(ws.hosts, func(h pluginapi.SSHHostView) bool { return h.ID == hostID }); i >= 0 {
		return ws.hosts[i], true
	}
	return pluginapi.SSHHostView{}, false
}

func (ws *sshWorkspace) FindSession(connID string) (pluginapi.SSHConnectionRef, bool) {
	if i := slices.IndexFunc(ws.sessions, func(ss pluginapi.SSHConnectionRef) bool { return ss.ConnectionID == connID }); i >= 0 {
		return ws.sessions[i], true
	}
	return pluginapi.SSHConnectionRef{}, false
}

func (ws *sshWorkspace) ActiveConnection() (pluginapi.SSHConnectionRef, bool) {
	if ss, ok := ws.FindSession(ws.activeConnID); ws.activeConnID != "" && ok {
		return ss, true
	}
	if len(ws.sessions) > 0 {
		return ws.sessions[0], true
	}
	return pluginapi.SSHConnectionRef{}, false
}

func (ws *sshWorkspace) FindConnectedSessionForHost(hostID string) (pluginapi.SSHConnectionRef, bool) {
	if hostID == "" {
		return pluginapi.SSHConnectionRef{}, false
	}
	if cur, ok := ws.FindSession(ws.activeConnID); ok && cur.HostID == hostID && cur.Connected {
		return cur, true
	}
	if i := slices.IndexFunc(ws.sessions, func(ss pluginapi.SSHConnectionRef) bool { return ss.HostID == hostID && ss.Connected }); i >= 0 {
		return ws.sessions[i], true
	}
	return pluginapi.SSHConnectionRef{}, false
}

func (ws *sshWorkspace) IsHostConnected(hostID string) bool {
	_, ok := ws.FindConnectedSessionForHost(hostID)
	return ok
}

func (ws *sshWorkspace) IsHostActive(hostID string) bool {
	cur, ok := ws.FindSession(ws.activeConnID)
	return ok && cur.Connected && cur.HostID == hostID
}

func (ws *sshWorkspace) ConnectedCountForHosts(hosts []pluginapi.SSHHostView) int {
	n := 0
	for _, h := range hosts {
		if ws.IsHostConnected(h.ID) {
			n++
		}
	}
	return n
}

func (ws *sshWorkspace) SetSelectedHostID(hostID string) {
	if hid := strings.TrimSpace(hostID); ws.selectedHostID != hid {
		ws.selectedHostID = hid
		bumpRev(ws.selectionRev)
	}
}

func (ws *sshWorkspace) SetActiveConnection(connID string) {
	cid := strings.TrimSpace(connID)
	changed := ws.activeConnID != cid
	ws.activeConnID = cid
	if ss, ok := ws.FindSession(cid); ok && ss.HostID != "" && ws.selectedHostID != ss.HostID {
		ws.selectedHostID = ss.HostID
		bumpRev(ws.selectionRev)
	}
	if changed {
		bumpRev(ws.sessionsRev)
		bumpRev(ws.metricsRev)
	}
}

// SelectHostOrFocusConnection 同步侧栏与主舞台的选中主机；若该主机已有活跃连接则直接聚焦并返回该连接 ID。
func (ws *sshWorkspace) SelectHostOrFocusConnection(hostID string) (string, bool) {
	hid := strings.TrimSpace(hostID)
	ws.SetSelectedHostID(hid)
	if ss, ok := ws.FindConnectedSessionForHost(hid); ok {
		ws.SetActiveConnection(ss.ConnectionID)
		return ss.ConnectionID, true
	}
	return "", false
}

// loadAllState 在工作区层面统一按世代号翻页拉取全部保存主机与权威状态，供 BuildPage 与 BuildSidebar 复用，
// 防止侧栏单页 200 条覆盖主舞台翻页汇聚的全量主机；可选 onDone 在本轮拉取结束后回调。
func (ws *sshWorkspace) loadAllState(v pluginsurface.View, onDone ...func(error)) {
	if ws.refs <= 0 || v.Call == nil {
		return
	}
	cbs := collectDoneCbs(onDone)
	if ws.loadingState {
		ws.stateReloadPending = true
		ws.stateReloadView = v
		ws.stateDoneCbs = append(ws.stateDoneCbs, cbs...)
		return
	}
	ws.loadingState = true
	ws.stateReloadPending = false
	ws.stateGen++
	gen := ws.stateGen
	isStale := func() bool { return ws.refs <= 0 || ws.stateGen != gen }

	fetchAllTerminalStatePages(v, ws.activeConnID, isStale, func(acc pluginapi.TerminalSessionStateResponse, ok bool, err error) {
		if isStale() {
			return
		}
		ws.loadingState = false
		ws.initialLoaded = true
		if err != nil {
			ws.ReportError(err.Error())
			bumpRev(ws.hostsRev)
			bumpRev(ws.sessionsRev)
		} else if ok {
			ws.ApplyState(acc)
		} else {
			ws.saveCacheSnapshot()
			bumpRev(ws.hostsRev)
			bumpRev(ws.sessionsRev)
		}
		for _, cb := range cbs {
			cb(err)
		}
		if ws.stateReloadPending && ws.refs > 0 {
			nextV := ws.stateReloadView
			nextCbs := ws.stateDoneCbs
			ws.stateReloadPending = false
			ws.stateReloadView = pluginsurface.View{}
			ws.stateDoneCbs = nil
			ws.loadAllState(nextV, nextCbs...)
		}
	})
}

// ApplyState 合并权威 terminal_session.state 响应，保留已采集指标、未关闭断连恢复态与传输终态守卫。
func (ws *sshWorkspace) ApplyState(resp pluginapi.TerminalSessionStateResponse) {
	ws.initialLoaded = true
	ws.hosts = slices.Clone(resp.Hosts)
	ws.totalHosts = max(resp.TotalHosts, len(resp.Hosts))
	ws.recoveredNotice = strings.TrimSpace(resp.RecoveredNotice)
	ws.metricsPaused = resp.MetricsPaused
	ws.sessions = mergeSessionsWithDisconnected(ws.sessions, resp.Sessions, ws.disconnected)

	nextActive := strings.TrimSpace(resp.ActiveConnectionID)
	if _, ok := ws.FindSession(nextActive); nextActive == "" || !ok {
		if _, okOld := ws.FindSession(ws.activeConnID); ws.activeConnID != "" && okOld {
			nextActive = ws.activeConnID
		} else if len(ws.sessions) > 0 {
			nextActive = ws.sessions[0].ConnectionID
		} else {
			nextActive = ""
		}
	}
	ws.activeConnID = nextActive
	if ss, ok := ws.FindSession(nextActive); ok && ss.HostID != "" && ws.selectedHostID == "" {
		ws.selectedHostID = ss.HostID
		bumpRev(ws.selectionRev)
	}

	ws.approvals = slices.Clone(resp.Approvals)
	ws.transfers = mergeTransferList(ws.transfers, resp.Transfers, ws.terminalXferSt)
	ws.saveCacheSnapshot()

	bumpRev(ws.hostsRev)
	bumpRev(ws.sessionsRev)
	bumpRev(ws.metricsRev)
	bumpRev(ws.approvalsRev)
	bumpRev(ws.transfersRev)
}

func (ws *sshWorkspace) ApplyHostSaved(host pluginapi.SSHHostView) {
	if strings.TrimSpace(host.ID) == "" {
		return
	}
	if i := slices.IndexFunc(ws.hosts, func(cur pluginapi.SSHHostView) bool { return cur.ID == host.ID }); i >= 0 {
		ws.hosts[i] = host
	} else {
		ws.hosts = append(ws.hosts, host)
		ws.totalHosts = max(ws.totalHosts, len(ws.hosts))
	}
	bumpRev(ws.hostsRev)
}

func (ws *sshWorkspace) ApplyHostRemoved(hostID string) {
	hid := strings.TrimSpace(hostID)
	if hid == "" {
		return
	}
	prevLen := len(ws.hosts)
	ws.hosts = slices.DeleteFunc(ws.hosts, func(cur pluginapi.SSHHostView) bool { return cur.ID == hid })
	if len(ws.hosts) != prevLen {
		ws.totalHosts = max(0, ws.totalHosts-1)
		bumpRev(ws.hostsRev)
	}
	if ws.pinnedHosts[hid] {
		delete(ws.pinnedHosts, hid)
		ws.saveCacheSnapshot()
		bumpRev(ws.uiPrefsRev)
	}
	if ws.selectedHostID == hid {
		ws.selectedHostID = ""
		bumpRev(ws.selectionRev)
	}
}

func (ws *sshWorkspace) UpsertSession(ref pluginapi.SSHConnectionRef) {
	cid := strings.TrimSpace(ref.ConnectionID)
	if cid == "" {
		return
	}
	if ref.Connected {
		delete(ws.disconnected, cid)
		delete(ws.disconnectedExitCode, cid)
	} else {
		ws.disconnected[cid] = ref
	}
	if i := slices.IndexFunc(ws.sessions, func(cur pluginapi.SSHConnectionRef) bool { return cur.ConnectionID == cid }); i >= 0 {
		if ref.Metrics == nil && ws.sessions[i].Metrics != nil {
			cp := *ws.sessions[i].Metrics
			ref.Metrics = &cp
		}
		ws.sessions[i] = ref
	} else {
		ws.sessions = append(ws.sessions, ref)
	}
	bumpRev(ws.sessionsRev)
	bumpRev(ws.metricsRev)
}

func (ws *sshWorkspace) MarkSessionDisconnected(connID string, exitCode *int) {
	cid := strings.TrimSpace(connID)
	if cid == "" {
		return
	}
	if exitCode != nil {
		ws.disconnectedExitCode[cid] = *exitCode
	}
	if i := slices.IndexFunc(ws.sessions, func(cur pluginapi.SSHConnectionRef) bool { return cur.ConnectionID == cid }); i >= 0 {
		ws.sessions[i].Connected = false
		ws.disconnected[cid] = ws.sessions[i]
		ws.approvals = slices.DeleteFunc(ws.approvals, func(a pluginapi.SSHApprovalView) bool { return a.ConnectionID == cid })
		bumpRev(ws.sessionsRev)
		bumpRev(ws.metricsRev)
		bumpRev(ws.approvalsRev)
	}
}

func (ws *sshWorkspace) DisconnectedExitCode(connID string) (int, bool) {
	code, ok := ws.disconnectedExitCode[strings.TrimSpace(connID)]
	return code, ok
}

// ConsumeRecoveredNotice 一次性消费尚未弹出提示的损坏主机库恢复通知文案，避免重复弹 Toast。
func (ws *sshWorkspace) ConsumeRecoveredNotice() string {
	notice := strings.TrimSpace(ws.recoveredNotice)
	if notice == "" || notice == ws.recoveredNoticeShown {
		return ""
	}
	ws.recoveredNoticeShown = notice
	return notice
}

func (ws *sshWorkspace) RemoveSession(connID string) {
	cid := strings.TrimSpace(connID)
	if cid == "" {
		return
	}
	delete(ws.disconnected, cid)
	delete(ws.disconnectedExitCode, cid)
	idx := slices.IndexFunc(ws.sessions, func(cur pluginapi.SSHConnectionRef) bool { return cur.ConnectionID == cid })
	if idx >= 0 {
		ws.sessions = slices.Delete(ws.sessions, idx, idx+1)
	}
	if ws.activeConnID == cid {
		ws.activeConnID = ""
		if len(ws.sessions) > 0 {
			next := ws.sessions[max(0, min(idx, len(ws.sessions)-1))]
			ws.activeConnID = next.ConnectionID
			if next.HostID != "" {
				ws.selectedHostID = next.HostID
				bumpRev(ws.selectionRev)
			}
		}
	}
	ws.approvals = slices.DeleteFunc(ws.approvals, func(a pluginapi.SSHApprovalView) bool { return a.ConnectionID == cid })
	bumpRev(ws.sessionsRev)
	bumpRev(ws.metricsRev)
	bumpRev(ws.approvalsRev)
}

// ApplyMetrics 仅按精确 connectionID 合并单条连接的监控快照，严禁跨连接串投。
func (ws *sshWorkspace) ApplyMetrics(connID string, snap *pluginapi.SSHMetricsSnapshot) {
	cid := strings.TrimSpace(connID)
	if cid == "" || snap == nil {
		return
	}
	if i := slices.IndexFunc(ws.sessions, func(cur pluginapi.SSHConnectionRef) bool { return cur.ConnectionID == cid }); i >= 0 {
		cp := *snap
		ws.sessions[i].Metrics = &cp
		bumpRev(ws.metricsRev)
	}
}

func (ws *sshWorkspace) SetMetricsPaused(paused bool) {
	if ws.metricsPaused != paused {
		ws.metricsPaused = paused
		bumpRev(ws.metricsRev)
	}
}

func (ws *sshWorkspace) SetApprovals(list []pluginapi.SSHApprovalView) {
	ws.approvals = slices.Clone(list)
	bumpRev(ws.approvalsRev)
}

func (ws *sshWorkspace) RemoveApproval(approvalID string) {
	aid := strings.TrimSpace(approvalID)
	prevLen := len(ws.approvals)
	ws.approvals = slices.DeleteFunc(ws.approvals, func(cur pluginapi.SSHApprovalView) bool { return cur.ApprovalID == aid })
	if len(ws.approvals) != prevLen {
		bumpRev(ws.approvalsRev)
	}
}

// UpsertTransfer 按任务 ID 定向更新单条传输进度，严格守卫已取消/已完成/已失败终态不被迟到进度覆写。
func (ws *sshWorkspace) UpsertTransfer(x pluginapi.SSHTransferView) bool {
	next, changed := upsertTransferList(ws.transfers, x, ws.terminalXferSt)
	if !changed {
		return false
	}
	ws.transfers = next
	bumpRev(ws.transfersRev)
	return true
}

// MarkTransferCancelled 立即锁定指定传输 ID 为 cancelled 终态，阻断后续迟到进度覆盖。
func (ws *sshWorkspace) MarkTransferCancelled(transferID string) {
	id := strings.TrimSpace(transferID)
	if id == "" {
		return
	}
	ws.terminalXferSt[id] = transferStateCancelled
	if i := slices.IndexFunc(ws.transfers, func(cur pluginapi.SSHTransferView) bool { return cur.TransferID == id }); i >= 0 {
		ws.transfers[i].State = transferStateCancelled
	}
	bumpRev(ws.transfersRev)
}
