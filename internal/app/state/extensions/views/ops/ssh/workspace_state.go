// workspace_state.go 维护按窗口/工作区共享的无锁 SSH 工作区协调状态，
// 在 BuildPage 与 BuildSidebar 之间同步选中主机、活跃连接、读模型快照、传输终态守卫与跨视图弹窗请求。
package ssh

import (
	"encoding/json"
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
	loadingState       bool
	stateReloadPending bool
	stateReloadView    pluginsurface.View
	stateDoneCbs       []func(error)

	hosts           []pluginapi.SSHHostView
	groups          []string
	totalHosts      int
	sessions        []pluginapi.SSHConnectionRef
	disconnected    map[string]pluginapi.SSHConnectionRef
	approvals       []pluginapi.SSHApprovalView
	transfers       []pluginapi.SSHTransferView
	terminalXferSt  map[string]string
	selectedHostID  string
	activeConnID    string
	metricsPaused   bool
	recoveredNotice string

	hostForm         hostFormRequest
	pendingTofu      *pluginapi.SSHTrustHostKeyRequest
	importReqPending bool
	connectReq       *connectHostRequest

	hostsRev      *ui.Signal[uint64]
	sessionsRev   *ui.Signal[uint64]
	metricsRev    *ui.Signal[uint64]
	approvalsRev  *ui.Signal[uint64]
	transfersRev  *ui.Signal[uint64]
	selectionRev  *ui.Signal[uint64]
	modalRev      *ui.Signal[uint64]
	refreshReqRev *ui.Signal[uint64]
	importReqRev  *ui.Signal[uint64]
	connectReqRev *ui.Signal[uint64]
	errorSig      *ui.Signal[string]
}

func newSSHWorkspace(key string) *sshWorkspace {
	return &sshWorkspace{
		key:            key,
		disconnected:   map[string]pluginapi.SSHConnectionRef{},
		terminalXferSt: map[string]string{},
		hostsRev:       ui.NewSignal(uint64(0)),
		sessionsRev:    ui.NewSignal(uint64(0)),
		metricsRev:     ui.NewSignal(uint64(0)),
		approvalsRev:   ui.NewSignal(uint64(0)),
		transfersRev:   ui.NewSignal(uint64(0)),
		selectionRev:   ui.NewSignal(uint64(0)),
		modalRev:       ui.NewSignal(uint64(0)),
		refreshReqRev:  ui.NewSignal(uint64(0)),
		importReqRev:   ui.NewSignal(uint64(0)),
		connectReqRev:  ui.NewSignal(uint64(0)),
		errorSig:       ui.NewSignal(""),
	}
}

// acquireWorkspace 获取当前窗口/工作区对应的共享状态实例并返回幂等释放函数（须在 ui.OnCleanup 中调用）。
func acquireWorkspace(v pluginsurface.View) (*sshWorkspace, func()) {
	key := workspaceKey(v)
	ws := sshWorkspaces[key]
	if ws == nil {
		ws = newSSHWorkspace(key)
		sshWorkspaces[key] = ws
	}
	ws.refs++
	released := false
	return ws, func() {
		if released {
			return
		}
		released = true
		ws.refs--
		if ws.refs <= 0 {
			ws.stateGen++
			ws.loadingState = false
			ws.stateReloadPending = false
			ws.stateReloadView = pluginsurface.View{}
			ws.stateDoneCbs = nil
			ws.hostForm = hostFormRequest{}
			ws.pendingTofu = nil
			ws.importReqPending = false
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
		if err != nil {
			ws.ReportError(err.Error())
		} else if ok {
			ws.ApplyState(acc)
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
	ws.hosts = slices.Clone(resp.Hosts)
	ws.groups = slices.Clone(resp.Groups)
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

func (ws *sshWorkspace) MarkSessionDisconnected(connID string) {
	cid := strings.TrimSpace(connID)
	if i := slices.IndexFunc(ws.sessions, func(cur pluginapi.SSHConnectionRef) bool { return cur.ConnectionID == cid }); i >= 0 {
		ws.sessions[i].Connected = false
		ws.disconnected[cid] = ws.sessions[i]
		bumpRev(ws.sessionsRev)
		bumpRev(ws.metricsRev)
	}
}

func (ws *sshWorkspace) RemoveSession(connID string) {
	cid := strings.TrimSpace(connID)
	if cid == "" {
		return
	}
	delete(ws.disconnected, cid)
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

// ApplyEvent 统一消费 terminal_session.* 与宿主推送事件，返回是否需拉取权威快照及需刷新的 SFTP 连接 ID。
func (ws *sshWorkspace) ApplyEvent(topic string, payload json.RawMessage) (needStateRefresh bool, sftpRefreshConnID string) {
	var ev sshPublishEvent
	if !decodeJSON(payload, &ev) {
		t := strings.TrimSpace(topic)
		return t == topicRefresh || t == topicHostApprovals || t == topicHostMetrics, ""
	}
	if ev.HostKeyUnknown != nil {
		ws.SetPendingTofu(ev.HostKeyUnknown)
	} else if ev.ClearTofu {
		ws.SetPendingTofu(nil)
	}
	if ev.Hosts != nil {
		ws.hosts = slices.Clone(*ev.Hosts)
		ws.totalHosts = max(ws.totalHosts, len(ws.hosts))
		bumpRev(ws.hostsRev)
	}
	if ev.Host != nil {
		ws.ApplyHostSaved(*ev.Host)
	}
	if ev.RemovedHostID != "" {
		ws.ApplyHostRemoved(ev.RemovedHostID)
	}
	if ev.Sessions != nil {
		ws.sessions = mergeSessionsWithDisconnected(ws.sessions, *ev.Sessions, ws.disconnected)
		bumpRev(ws.sessionsRev)
		bumpRev(ws.metricsRev)
	}
	if ev.Session != nil {
		ws.UpsertSession(*ev.Session)
	}
	if ev.DisconnectedConnectionID != "" {
		ws.MarkSessionDisconnected(ev.DisconnectedConnectionID)
	}
	if ev.ActiveConnectionID != "" {
		ws.SetActiveConnection(ev.ActiveConnectionID)
	}
	if ev.Approvals != nil {
		ws.SetApprovals(*ev.Approvals)
	} else if ev.ApprovalID != "" && strings.TrimSpace(topic) == topicApprovalResolved {
		ws.RemoveApproval(ev.ApprovalID)
	}
	if ev.Transfers != nil {
		ws.transfers = mergeTransferList(ws.transfers, *ev.Transfers, ws.terminalXferSt)
		bumpRev(ws.transfersRev)
	} else if ev.Transfer != nil {
		ws.UpsertTransfer(*ev.Transfer)
	}
	if ev.TransferID != "" && strings.TrimSpace(topic) == topicTransferCanceled {
		ws.MarkTransferCancelled(ev.TransferID)
	}
	if ev.Metrics != nil && strings.TrimSpace(ev.ConnectionID) != "" {
		ws.ApplyMetrics(ev.ConnectionID, ev.Metrics)
	}
	if ev.MetricsPaused != nil {
		ws.SetMetricsPaused(*ev.MetricsPaused)
	}
	if ev.SFTPRefresh {
		sftpRefreshConnID = firstNonEmpty(ev.ConnectionID, ws.activeConnID)
	}
	return ev.Refresh, sftpRefreshConnID
}

// OpenNewHostForm 请求打开「新建主机」模态表单，group 作为默认分组预填提示。
func (ws *sshWorkspace) OpenNewHostForm(group string) {
	ws.hostForm = hostFormRequest{Open: true, GroupHint: strings.TrimSpace(group)}
	bumpRev(ws.modalRev)
}

// OpenEditHostForm 请求打开「编辑主机」模态表单（输入为脱敏 SSHHostView，绝不含明文密码/私钥）。
func (ws *sshWorkspace) OpenEditHostForm(host pluginapi.SSHHostView) {
	ws.hostForm = hostFormRequest{Open: true, EditingID: host.ID, Initial: host}
	bumpRev(ws.modalRev)
}

// CloseHostForm 关闭主机新建/编辑模态表单并清空草稿请求。
func (ws *sshWorkspace) CloseHostForm() {
	if !ws.hostForm.Open && ws.hostForm.EditingID == "" {
		return
	}
	ws.hostForm = hostFormRequest{}
	bumpRev(ws.modalRev)
}

func (ws *sshWorkspace) HostForm() hostFormRequest {
	_ = ws.modalRev.Get()
	return ws.hostForm
}

func (ws *sshWorkspace) SetPendingTofu(req *pluginapi.SSHTrustHostKeyRequest) {
	if req == nil {
		if ws.pendingTofu != nil {
			ws.pendingTofu = nil
			bumpRev(ws.modalRev)
		}
		return
	}
	cp := *req
	ws.pendingTofu = &cp
	bumpRev(ws.modalRev)
}

func (ws *sshWorkspace) PendingTofu() *pluginapi.SSHTrustHostKeyRequest {
	_ = ws.modalRev.Get()
	return ws.pendingTofu
}

// RequestImportModal 请求主舞台打开「批量导入主机」弹窗。
func (ws *sshWorkspace) RequestImportModal() {
	ws.importReqPending = true
	bumpRev(ws.importReqRev)
	bumpRev(ws.modalRev)
}

func (ws *sshWorkspace) ConsumeImportModalRequest() bool {
	if !ws.importReqPending {
		return false
	}
	ws.importReqPending = false
	return true
}

// RequestConnectHost 请求主舞台连接指定主机（forceNew=false 时优先聚焦已连会话）。
func (ws *sshWorkspace) RequestConnectHost(hostID string, forceNew bool) {
	hid := strings.TrimSpace(hostID)
	if hid == "" {
		return
	}
	ws.SetSelectedHostID(hid)
	if !forceNew {
		if _, focused := ws.SelectHostOrFocusConnection(hid); focused {
			return
		}
	}
	ws.connectReq = &connectHostRequest{HostID: hid, ForceNew: forceNew}
	bumpRev(ws.connectReqRev)
}

func (ws *sshWorkspace) ConsumeConnectRequest() (hostID string, forceNew bool, ok bool) {
	if ws.connectReq == nil {
		return "", false, false
	}
	req := *ws.connectReq
	ws.connectReq = nil
	return req.HostID, req.ForceNew, true
}

// RequestRefresh 通知同工作区内已挂载视图重新拉取权威 terminal_session.state 快照。
func (ws *sshWorkspace) RequestRefresh() {
	bumpRev(ws.refreshReqRev)
}

func (ws *sshWorkspace) ReportError(msg string) {
	if trimmed := strings.TrimSpace(msg); ws.errorSig.Peek() != trimmed {
		ws.errorSig.Set(trimmed)
	}
}
