// workspace_events.go 实现 SSH 共享工作区对 terminal_session.*/宿主实时事件的消费，
// 以及 BuildSidebar 与 BuildPage 之间的跨视图弹窗/导入/导出/批量执行/建连协调请求。
package ssh

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
)

// ApplyEvent 统一消费 terminal_session.* 与宿主推送事件，返回是否需拉取权威快照及需刷新的 SFTP 连接 ID。
func (ws *sshWorkspace) ApplyEvent(topic string, payload json.RawMessage) (needStateRefresh bool, sftpRefreshConnID string) {
	var ev sshPublishEvent
	if !decodeJSON(payload, &ev) {
		t := strings.TrimSpace(topic)
		return t == topicRefresh || t == topicHostApprovals || t == topicHostMetrics || t == topicHostDisconnected, ""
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
		ws.MarkSessionDisconnected(ev.DisconnectedConnectionID, ev.ExitCode)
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
	if ev.PinnedHostIDs != nil || ev.CollapsedGroups != nil {
		ws.ApplyUIPrefsEvent(ev.PinnedHostIDs, ev.CollapsedGroups, ev.UIPrefsVersion)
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

// RequestBatchModal 请求主舞台打开「多机批量命令」二次确认弹窗。
func (ws *sshWorkspace) RequestBatchModal() {
	ws.batchReqPending = true
	bumpRev(ws.batchReqRev)
	bumpRev(ws.modalRev)
}

func (ws *sshWorkspace) ConsumeBatchModalRequest() bool {
	if !ws.batchReqPending {
		return false
	}
	ws.batchReqPending = false
	return true
}

// RequestExportTemplate 请求主舞台触发受控 Excel 主机导入模板导出。
func (ws *sshWorkspace) RequestExportTemplate() {
	ws.exportTplReqPending = true
	bumpRev(ws.exportTplReqRev)
}

func (ws *sshWorkspace) ConsumeExportTemplateRequest() bool {
	if !ws.exportTplReqPending {
		return false
	}
	ws.exportTplReqPending = false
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

// NotifyToast 通过主页面绑定的宿主轻提示回调向用户展示结果或错误反馈。
func (ws *sshWorkspace) NotifyToast(msg string, isError bool) {
	if ws == nil || ws.notifyToast == nil {
		return
	}
	if trimmed := strings.TrimSpace(msg); trimmed != "" {
		ws.notifyToast(trimmed, isError)
	}
}

func (ws *sshWorkspace) setErrorOnly(msg string) {
	if trimmed := strings.TrimSpace(msg); ws.errorSig.Peek() != trimmed {
		ws.errorSig.Set(trimmed)
	}
}

func (ws *sshWorkspace) ReportError(msg string) {
	trimmed := strings.TrimSpace(msg)
	if ws.errorSig.Peek() != trimmed {
		ws.errorSig.Set(trimmed)
	}
	if trimmed != "" {
		ws.NotifyToast(trimmed, true)
	}
}

func (ws *sshWorkspace) IsHostPinned(hostID string) bool {
	_ = ws.uiPrefsRev.Get()
	return ws.pinnedHosts[strings.TrimSpace(hostID)]
}

func (ws *sshWorkspace) IsGroupCollapsed(key string) bool {
	_ = ws.uiPrefsRev.Get()
	return ws.collapsedGroups[key]
}

func (ws *sshWorkspace) SetGroupCollapsedLocal(key string, collapsed bool) {
	k := strings.TrimSpace(key)
	if k == "" {
		return
	}
	if collapsed {
		ws.collapsedGroups[k] = true
	} else {
		delete(ws.collapsedGroups, k)
	}
	ws.saveCacheSnapshot()
	bumpRev(ws.uiPrefsRev)
}

func (ws *sshWorkspace) ApplyUIPrefs(pinned, collapsed []string, version uint64, invalidateReads bool) {
	if version > 0 {
		if version < ws.uiPrefsVer {
			return
		}
		ws.uiPrefsVer = version
	}
	// 收到事件或写操作权威结果时递增读世代，丢弃早先在途的只读 get 响应。
	if invalidateReads {
		ws.uiPrefsGen++
	}
	ws.pinnedHosts = sliceToSet(pinned)
	ws.collapsedGroups = sliceToSet(collapsed)
	ws.saveCacheSnapshot()
	bumpRev(ws.uiPrefsRev)
}

func (ws *sshWorkspace) ApplyUIPrefsEvent(pinned, collapsed *[]string, version uint64) {
	if version > 0 {
		if version < ws.uiPrefsVer {
			return
		}
		ws.uiPrefsVer = version
	}
	ws.uiPrefsGen++
	if pinned != nil {
		ws.pinnedHosts = sliceToSet(*pinned)
	}
	if collapsed != nil {
		ws.collapsedGroups = sliceToSet(*collapsed)
	}
	ws.saveCacheSnapshot()
	bumpRev(ws.uiPrefsRev)
}

func (ws *sshWorkspace) loadUIPrefs(v pluginsurface.View) {
	if ws.refs <= 0 || v.Call == nil {
		return
	}
	ws.uiPrefsGen++
	gen := ws.uiPrefsGen
	callRPC(v, rpcMethodSSHUIPrefs, sshUIPrefsRequest{Op: "get"}, func(raw json.RawMessage, err error) {
		if ws.refs <= 0 || ws.uiPrefsGen != gen || err != nil {
			return
		}
		var resp sshUIPrefsResponse
		if decodeJSON(raw, &resp) {
			ws.ApplyUIPrefs(resp.PinnedHostIDs, resp.CollapsedGroups, resp.Version, false)
		}
	})
}
