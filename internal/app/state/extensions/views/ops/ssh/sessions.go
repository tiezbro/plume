// sessions.go 管理 SSH 主舞台的挂载实例控制器、分页状态同步、建连/TOFU/断连恢复、审批决策、可见性与事件消费。
package ssh

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
)

const (
	defaultCols    = 100
	defaultRows    = 30
	askAIMaxLines  = 200
	rejectByOpText = "rejected by operator"
)

type termVisKey struct {
	visible bool
	focused bool
	connID  string
}

type initialPageContext struct {
	ConnectionID string `json:"connectionId,omitempty"`
	HostID       string `json:"hostId,omitempty"`
}

// pageCtrl 维护单次 BuildPage 挂载的 UI 主线程交互状态与 RPC 防陈旧世代号（零互斥锁）。
type pageCtrl struct {
	v    pluginsurface.View
	deps Deps
	ctx  *ui.Context
	ws   *sshWorkspace

	disposed bool

	initConnID string
	initHostID string

	hasLastVis bool
	lastVis    termVisKey

	connectErrSig        *ui.Signal[string]
	connectErrHostID     string
	connectErrKeyChanged bool
	infoNoticeSig        *ui.Signal[string]

	approvalDrafts map[string]*ui.Signal[string]
	approvalBusy   map[string]bool
	seenApprovals  map[string]bool
	approvalRev    *ui.Signal[uint64]
	tofuBusySig    *ui.Signal[bool]

	sftpOpenSig      *ui.Signal[bool]
	assistantOpenSig *ui.Signal[bool]
	sftp             *sftpState

	importGen   uint64
	importModal *importModalState
	importRev   *ui.Signal[uint64]

	batchGen   uint64
	batchModal *batchModalState
	batchRev   *ui.Signal[uint64]
}

func newPageCtrl(v pluginsurface.View, deps Deps, c *ui.Context, ws *sshWorkspace) *pageCtrl {
	var ic initialPageContext
	decodeJSON(v.InitialContext, &ic)

	ctrl := &pageCtrl{
		v:                v,
		deps:             deps,
		ctx:              c,
		ws:               ws,
		initConnID:       strings.TrimSpace(ic.ConnectionID),
		initHostID:       strings.TrimSpace(ic.HostID),
		connectErrSig:    ui.NewSignal(""),
		infoNoticeSig:    ui.NewSignal(""),
		approvalDrafts:   map[string]*ui.Signal[string]{},
		approvalBusy:     map[string]bool{},
		seenApprovals:    map[string]bool{},
		approvalRev:      ui.NewSignal(uint64(0)),
		tofuBusySig:      ui.NewSignal(false),
		sftpOpenSig:      ui.NewSignal(false),
		assistantOpenSig: ui.NewSignal(deps.BuildAssistant != nil),
		sftp:             newSFTPState(),
		importRev:        ui.NewSignal(uint64(0)),
		batchRev:         ui.NewSignal(uint64(0)),
	}
	if ctrl.initConnID != "" {
		ws.SetActiveConnection(ctrl.initConnID)
	}
	return ctrl
}

// dispose 在页面卸载时清理局部弹窗、编辑草稿、世代号并暂停远端指标轮询；
// 因为离开 SSH 页须保持底层终端连接不断线，所以绝不在此处断开活跃会话。
func (ctrl *pageCtrl) dispose() {
	if ctrl.disposed {
		return
	}
	ctrl.disposed = true
	ctrl.importGen++
	ctrl.importModal = nil
	ctrl.batchGen++
	ctrl.batchModal = nil
	ctrl.sftp.reset()
	clear(ctrl.approvalDrafts)
	clear(ctrl.approvalBusy)
	clear(ctrl.seenApprovals)
	ctrl.ws.SetPendingTofu(nil)
	ctrl.ws.pageMounted = false

	// 卸载后尽力通知后端暂停远端指标探针，避免后台继续无意义轮询。
	if ctrl.v.Call != nil {
		callRPC(ctrl.v, pluginapi.TerminalSessionRPCVisibility, pluginapi.TerminalSessionVisibilityRequest{
			Visible:      false,
			Focused:      false,
			ConnectionID: ctrl.ws.activeConnID,
		}, nil)
	}
}

func (ctrl *pageCtrl) setConnectError(hostID, msg string) {
	trimmed := strings.TrimSpace(msg)
	ctrl.connectErrHostID = strings.TrimSpace(hostID)
	ctrl.connectErrKeyChanged = isHostKeyMismatchError(trimmed)
	if ctrl.connectErrSig.Peek() != trimmed {
		ctrl.connectErrSig.Set(trimmed)
	}
	ctrl.ws.setErrorOnly(trimmed)
}

func (ctrl *pageCtrl) clearConnectError() {
	ctrl.connectErrHostID = ""
	ctrl.connectErrKeyChanged = false
	if ctrl.connectErrSig.Peek() != "" {
		ctrl.connectErrSig.Set("")
	}
	ctrl.ws.ReportError("")
}

func (ctrl *pageCtrl) setInfoNotice(msg string) {
	trimmed := strings.TrimSpace(msg)
	if ctrl.infoNoticeSig.Peek() != trimmed {
		ctrl.infoNoticeSig.Set(trimmed)
	}
}

func (ctrl *pageCtrl) notifyToast(msg string, isError bool) {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" || ctrl.disposed {
		return
	}
	if ctrl.deps.NotifyToast != nil {
		ctrl.deps.NotifyToast(trimmed, isError)
		return
	}
	if isError {
		ctrl.setConnectError("", trimmed)
		return
	}
	ctrl.setInfoNotice(trimmed)
}

// loadState 经共享工作区翻页拉取权威 terminal_session.state 快照，并同步审批草稿与初始目标。
func (ctrl *pageCtrl) loadState() {
	if ctrl.disposed || ctrl.v.Call == nil {
		return
	}
	ctrl.ws.loadAllState(ctrl.v, func(err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.setConnectError("", err.Error())
			return
		}
		ctrl.syncApprovalDrafts()
		if notice := ctrl.ws.ConsumeRecoveredNotice(); notice != "" {
			ctrl.notifyToast(notice, true)
		}
		ctrl.applyInitialTargets()
		if ctrl.sftpOpenSig.Peek() && ctrl.ws.activeConnID != "" && ctrl.sftp.connID != ctrl.ws.activeConnID {
			ctrl.openSFTPForActive()
		}
	})
}

func (ctrl *pageCtrl) applyInitialTargets() {
	if cid := ctrl.initConnID; cid != "" {
		ctrl.initConnID = ""
		if _, ok := ctrl.ws.FindSession(cid); ok {
			ctrl.ws.SetActiveConnection(cid)
			return
		}
	}
	if hid := ctrl.initHostID; hid != "" {
		ctrl.initHostID = ""
		ctrl.selectOrConnectHost(hid, false)
	}
}

func (ctrl *pageCtrl) selectOrConnectHost(hostID string, forceNew bool) {
	hid := strings.TrimSpace(hostID)
	if hid == "" || ctrl.disposed {
		return
	}
	if !forceNew {
		if cid, focused := ctrl.ws.SelectHostOrFocusConnection(hid); focused {
			ctrl.selectSession(cid)
			return
		}
	}
	ctrl.connectHost(hid)
}

func (ctrl *pageCtrl) connectHost(hostID string) {
	hid := strings.TrimSpace(hostID)
	if hid == "" || ctrl.disposed || ctrl.v.Call == nil {
		return
	}
	ctrl.ws.SetSelectedHostID(hid)
	ctrl.clearConnectError()

	req := pluginapi.SSHConnectRequest{
		HostID: hid,
		Cols:   defaultCols,
		Rows:   defaultRows,
	}
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCConnect, req, func(raw json.RawMessage, err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.setConnectError(hid, err.Error())
			return
		}
		var resp pluginapi.SSHConnectResponse
		if !decodeJSON(raw, &resp) {
			return
		}
		if resp.HostKeyUnknown {
			ctrl.ws.SetPendingTofu(&pluginapi.SSHTrustHostKeyRequest{
				HostID:      hid,
				Addr:        resp.Addr,
				KeyType:     resp.KeyType,
				Fingerprint: resp.Fingerprint,
			})
			return
		}
		ctrl.ws.SetPendingTofu(nil)
		ctrl.clearConnectError()
		if resp.Session.ConnectionID != "" {
			ctrl.ws.UpsertSession(resp.Session)
			ctrl.ws.SetActiveConnection(resp.Session.ConnectionID)
			if ctrl.sftpOpenSig.Peek() {
				ctrl.openSFTPForActive()
			}
		}
	})
}

func (ctrl *pageCtrl) trustAndConnect(req pluginapi.SSHTrustHostKeyRequest) {
	if ctrl.disposed || ctrl.v.Call == nil || ctrl.tofuBusySig.Peek() {
		return
	}
	ctrl.tofuBusySig.Set(true)
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCTrustHostKey, req, func(_ json.RawMessage, err error) {
		if ctrl.disposed {
			return
		}
		ctrl.tofuBusySig.Set(false)
		ctrl.ws.SetPendingTofu(nil)
		if err != nil {
			ctrl.setConnectError(req.HostID, err.Error())
			return
		}
		ctrl.clearConnectError()
		if req.HostID != "" {
			ctrl.connectHost(req.HostID)
		}
	})
}

// replaceChangedHostKeyAndReconnect 先探活获取远端最新 HostKey，再显式以 Replace=true 更新 KnownHosts 并重连。
func (ctrl *pageCtrl) replaceChangedHostKeyAndReconnect(hostID string) {
	hid := strings.TrimSpace(hostID)
	if hid == "" || ctrl.disposed || ctrl.v.Call == nil {
		return
	}
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
		ActionID: actionTestHost,
		HostID:   hid,
	}, func(raw json.RawMessage, err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.setConnectError(hid, err.Error())
			return
		}
		var actResp pluginapi.TerminalSessionActionResponse
		var res pluginapi.SSHTestHostResponse
		if !decodeJSON(raw, &actResp) || !decodeJSON([]byte(actResp.DraftText), &res) {
			ctrl.connectHost(hid)
			return
		}
		if (res.HostKeyMismatch || res.HostKeyUnknown) && res.Addr != "" && res.Fingerprint != "" {
			ctrl.trustAndConnect(pluginapi.SSHTrustHostKeyRequest{
				HostID:      hid,
				Addr:        res.Addr,
				KeyType:     res.KeyType,
				Fingerprint: res.Fingerprint,
				Replace:     true,
			})
			return
		}
		ctrl.connectHost(hid)
	})
}

func (ctrl *pageCtrl) selectSession(connID string) {
	cid := strings.TrimSpace(connID)
	if cid == "" || ctrl.disposed {
		return
	}
	ctrl.ws.SetActiveConnection(cid)
	ctrl.sftp.clearPendingDeleteIfMismatch(cid)
	if ctrl.sftpOpenSig.Peek() && ctrl.sftp.connID != cid {
		ctrl.openSFTPForActive()
	}
	if ctrl.v.Call != nil {
		callRPC(ctrl.v, pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
			ActionID:     actionFocusSession,
			ConnectionID: cid,
		}, nil)
	}
}

func (ctrl *pageCtrl) closeSession(connID string) {
	cid := strings.TrimSpace(connID)
	if cid == "" || ctrl.disposed {
		return
	}
	if ctrl.sftp.connID == cid {
		ctrl.sftp.reset()
	}
	ctrl.ws.RemoveSession(cid)
	ctrl.syncApprovalDrafts()
	if ctrl.sftpOpenSig.Peek() {
		if next, ok := ctrl.ws.ActiveConnection(); ok && next.Connected {
			ctrl.openSFTPForActive()
		} else {
			ctrl.sftpOpenSig.Set(false)
		}
	}

	if ctrl.v.Call != nil {
		callRPC(ctrl.v, pluginapi.TerminalSessionRPCDisconnect, pluginapi.SSHDisconnectRequest{
			ConnectionID: cid,
		}, func(_ json.RawMessage, err error) {
			if ctrl.disposed || err == nil {
				return
			}
			ctrl.setConnectError("", err.Error())
		})
	}
}

func (ctrl *pageCtrl) reconnectSession(ss pluginapi.SSHConnectionRef) {
	if ctrl.disposed || strings.TrimSpace(ss.HostID) == "" {
		return
	}
	hid := ss.HostID
	ctrl.closeSession(ss.ConnectionID)
	ctrl.connectHost(hid)
}

func (ctrl *pageCtrl) syncVisibility(visible, focused bool, connID string) {
	if ctrl.disposed || ctrl.v.Call == nil {
		return
	}
	next := termVisKey{visible: visible, focused: focused, connID: strings.TrimSpace(connID)}
	if ctrl.hasLastVis && ctrl.lastVis == next {
		return
	}
	ctrl.hasLastVis = true
	ctrl.lastVis = next
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCVisibility, pluginapi.TerminalSessionVisibilityRequest{
		Visible:      next.visible,
		Focused:      next.focused,
		ConnectionID: next.connID,
	}, nil)
}

func (ctrl *pageCtrl) syncApprovalDrafts() {
	alive := make(map[string]bool, len(ctrl.ws.approvals))
	hasNew := false
	for _, apr := range ctrl.ws.approvals {
		alive[apr.ApprovalID] = true
		if ctrl.approvalDrafts[apr.ApprovalID] == nil {
			ctrl.approvalDrafts[apr.ApprovalID] = ui.NewSignal(apr.Command)
		}
		if !ctrl.seenApprovals[apr.ApprovalID] {
			ctrl.seenApprovals[apr.ApprovalID] = true
			hasNew = true
		}
	}
	for id := range ctrl.approvalDrafts {
		if !alive[id] {
			delete(ctrl.approvalDrafts, id)
			delete(ctrl.approvalBusy, id)
		}
	}
	for id := range ctrl.seenApprovals {
		if !alive[id] {
			delete(ctrl.seenApprovals, id)
		}
	}
	// 新审批单到来时若右侧 AI 助手处于折叠态，自动展开以免操作员漏看输入框上方的强制审批卡。
	if hasNew && !ctrl.assistantOpenSig.Peek() {
		ctrl.assistantOpenSig.Set(true)
	}
	bumpRev(ctrl.approvalRev)
}

func (ctrl *pageCtrl) resolveApproval(approvalID string, approved bool, editedCmd, rejectReason string) {
	aid := strings.TrimSpace(approvalID)
	if aid == "" || ctrl.disposed || ctrl.v.Call == nil || ctrl.approvalBusy[aid] {
		return
	}
	ctrl.approvalBusy[aid] = true
	bumpRev(ctrl.approvalRev)

	req := pluginapi.SSHApprovalResolveRequest{
		ApprovalID:    aid,
		Approved:      approved,
		EditedCommand: strings.TrimSpace(editedCmd),
		RejectReason:  strings.TrimSpace(rejectReason),
	}
	if !approved && req.RejectReason == "" {
		req.RejectReason = rejectByOpText
	}
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCResolveApproval, req, func(_ json.RawMessage, err error) {
		if ctrl.disposed {
			return
		}
		delete(ctrl.approvalBusy, aid)
		if err != nil {
			ctrl.setConnectError("", err.Error())
			bumpRev(ctrl.approvalRev)
			return
		}
		delete(ctrl.approvalDrafts, aid)
		ctrl.ws.RemoveApproval(aid)
		bumpRev(ctrl.approvalRev)
	})
}

func (ctrl *pageCtrl) askAI() {
	if ctrl.disposed || ctrl.v.Call == nil {
		return
	}
	cid := ctrl.ws.activeConnID
	if cid == "" {
		return
	}
	excerpt := ""
	if ctrl.deps.CaptureTerminalTail != nil {
		excerpt = ctrl.deps.CaptureTerminalTail(cid, askAIMaxLines)
	}
	var params map[string]string
	if ss, ok := ctrl.ws.FindSession(cid); ok {
		params = map[string]string{
			"hostName": ss.HostName,
			"user":     ss.User,
			"addr":     ss.Addr,
		}
	}
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
		ActionID:     actionAskAI,
		ConnectionID: cid,
		Text:         excerpt,
		Params:       params,
	}, func(raw json.RawMessage, err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.setConnectError("", err.Error())
			return
		}
		var resp pluginapi.TerminalSessionActionResponse
		if !decodeJSON(raw, &resp) || strings.TrimSpace(resp.DraftText) == "" {
			return
		}
		if ctrl.deps.BuildAssistant != nil || ctrl.deps.SendAssistantPrompt != nil {
			ctrl.assistantOpenSig.Set(true)
		}
		if ctrl.deps.SendAssistantPrompt != nil && ctrl.deps.SendAssistantPrompt(resp.DraftText) {
			return
		}
		if ctrl.deps.CopyText != nil {
			if cErr := ctrl.deps.CopyText(resp.DraftText); cErr != nil {
				ctrl.setConnectError("", cErr.Error())
				return
			}
			ctrl.setInfoNotice(peekMessages(ctrl.ctx).CommonCopied())
		}
	})
}

func (ctrl *pageCtrl) copyText(text string) {
	if strings.TrimSpace(text) == "" || ctrl.deps.CopyText == nil {
		return
	}
	if err := ctrl.deps.CopyText(text); err != nil {
		ctrl.setConnectError("", err.Error())
		return
	}
	ctrl.setInfoNotice(peekMessages(ctrl.ctx).CommonCopied())
}

func (ctrl *pageCtrl) handleEvent(topic string, payload json.RawMessage) {
	if ctrl.disposed {
		return
	}
	needRefresh, sftpConnID := ctrl.ws.ApplyEvent(topic, payload)
	ctrl.syncApprovalDrafts()
	if sftpConnID != "" && ctrl.sftpOpenSig.Peek() && ctrl.sftp.connID == sftpConnID {
		ctrl.refreshSFTPDir(ctrl.sftp.cwd)
	}
	if needRefresh {
		ctrl.loadState()
	}
}
