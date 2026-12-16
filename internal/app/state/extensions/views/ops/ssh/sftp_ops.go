// sftp_ops.go 管理 SFTP 抽屉的目录浏览状态、分页列举、上传/下载拾取、按任务 ID 定向取消、安全改名与删除操作。
package ssh

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	maxSFTPPages          = 10
	gestureActionUpload   = "sftp_upload"
	gestureActionDownload = "sftp_download"
)

type pendingSFTPDelete struct {
	connID string
	entry  pluginapi.SSHFileEntry
}

// sftpState 维护单次 BuildPage 挂载内的 SFTP 抽屉 UI 状态（严格主线程零互斥锁）。
type sftpState struct {
	connID        string
	cwd           string
	homeDir       string
	entries       []pluginapi.SSHFileEntry
	selectedPath  string
	renamingPath  string
	renameDraft   string
	renameEl      ui.Element
	creatingDir   bool
	newDirDraft   string
	showHidden    bool
	pendingDelete *pendingSFTPDelete
	busy          bool
	errText       string
	listGen       uint64
	scroll        *ui.ScrollState
	rev           *ui.Signal[uint64]
}

func newSFTPState() *sftpState {
	return &sftpState{
		scroll: ui.NewScrollState(),
		rev:    ui.NewSignal(uint64(0)),
	}
}

func (s *sftpState) bump() {
	bumpRev(s.rev)
}

func (s *sftpState) reset() {
	s.listGen++
	s.connID = ""
	s.cwd = ""
	s.homeDir = ""
	s.entries = nil
	s.selectedPath = ""
	s.renamingPath = ""
	s.renameDraft = ""
	s.creatingDir = false
	s.newDirDraft = ""
	s.pendingDelete = nil
	s.busy = false
	s.errText = ""
	s.bump()
}

func (s *sftpState) clearPendingDeleteIfMismatch(connID string) {
	if s.pendingDelete != nil && s.pendingDelete.connID != connID {
		s.pendingDelete = nil
		s.bump()
	}
}

func (s *sftpState) selectedEntry() (pluginapi.SSHFileEntry, bool) {
	for _, ent := range s.entries {
		if ent.Path == s.selectedPath {
			return ent, true
		}
	}
	return pluginapi.SSHFileEntry{}, false
}

func (ctrl *pageCtrl) openSFTPForActive() {
	if ctrl.disposed {
		return
	}
	ss, ok := ctrl.ws.ActiveConnection()
	if !ok || !ss.Connected {
		ctrl.sftp.reset()
		return
	}
	if ctrl.sftp.connID == ss.ConnectionID && ctrl.sftp.cwd != "" {
		ctrl.loadSFTPDir(ss.ConnectionID, ctrl.sftp.cwd)
		return
	}
	ctrl.sftp.reset()
	ctrl.sftp.connID = ss.ConnectionID
	ctrl.loadSFTPDir(ss.ConnectionID, "")
}

func (ctrl *pageCtrl) goHomeSFTP() {
	if ctrl.sftp.connID == "" {
		ctrl.openSFTPForActive()
		return
	}
	ctrl.loadSFTPDir(ctrl.sftp.connID, ctrl.sftp.homeDir)
}

func (ctrl *pageCtrl) goParentSFTP() {
	if ctrl.sftp.connID == "" || ctrl.sftp.cwd == "" || ctrl.sftp.cwd == "/" {
		return
	}
	ctrl.loadSFTPDir(ctrl.sftp.connID, path.Dir(ctrl.sftp.cwd))
}

func (ctrl *pageCtrl) refreshSFTPDir(dir string) {
	if ctrl.sftp.connID == "" {
		ctrl.openSFTPForActive()
		return
	}
	target := strings.TrimSpace(dir)
	if target == "" {
		target = ctrl.sftp.cwd
	}
	ctrl.loadSFTPDir(ctrl.sftp.connID, target)
}

func (ctrl *pageCtrl) loadSFTPDir(connID, remoteDir string) {
	cid := strings.TrimSpace(connID)
	if cid == "" || ctrl.disposed || ctrl.v.Call == nil {
		return
	}
	ctrl.sftp.connID = cid
	ctrl.sftp.listGen++
	gen := ctrl.sftp.listGen
	ctrl.sftp.busy = true
	ctrl.sftp.errText = ""
	ctrl.sftp.renamingPath = ""
	ctrl.sftp.clearPendingDeleteIfMismatch(cid)
	ctrl.sftp.bump()

	var acc pluginapi.SSHFileListResponse
	var fetchPage func(offset, pageIdx int)
	fetchPage = func(offset, pageIdx int) {
		req := pluginapi.SSHFileListRequest{
			ConnectionID: cid,
			Path:         remoteDir,
			Offset:       offset,
			Limit:        pluginapi.MaxViewListLimit,
		}
		callRPC(ctrl.v, pluginapi.TerminalSessionRPCSFTPList, req, func(raw json.RawMessage, err error) {
			if ctrl.disposed || ctrl.sftp.listGen != gen || ctrl.sftp.connID != cid {
				return
			}
			if err != nil {
				ctrl.sftp.busy = false
				ctrl.sftp.errText = err.Error()
				ctrl.sftp.bump()
				return
			}
			var page pluginapi.SSHFileListResponse
			if !decodeJSON(raw, &page) {
				ctrl.sftp.busy = false
				ctrl.sftp.bump()
				return
			}
			if offset == 0 {
				acc = page
			} else {
				acc.Items = append(acc.Items, page.Items...)
			}
			nextOffset := offset + len(page.Items)
			if len(page.Items) > 0 && page.HasMore && pageIdx+1 < maxSFTPPages {
				fetchPage(nextOffset, pageIdx+1)
				return
			}
			ctrl.sftp.busy = false
			ctrl.sftp.cwd = firstNonEmpty(acc.Path, remoteDir, "/")
			if acc.HomeDir != "" {
				ctrl.sftp.homeDir = acc.HomeDir
			}
			ctrl.sftp.entries = acc.Items
			ctrl.sftp.errText = ""
			ctrl.sftp.bump()
		})
	}
	fetchPage(0, 0)
}

func (ctrl *pageCtrl) issueGesture(actionID, targetID string) string {
	if ctrl.v.Gesture == nil {
		return ""
	}
	tok, err := ctrl.v.Gesture(actionID, targetID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(tok)
}

func (ctrl *pageCtrl) pickAndUploadSFTP() {
	cid := ctrl.sftp.connID
	if cid == "" {
		if ss, ok := ctrl.ws.ActiveConnection(); ok && ss.Connected {
			cid = ss.ConnectionID
		}
	}
	if cid == "" || ctrl.disposed || ctrl.deps.PickLocalPaths == nil {
		return
	}
	remoteDir := firstNonEmpty(ctrl.sftp.cwd, "/")
	opts := LocalPathPickOptions{
		Multiple: true,
		Title:    peekMessages(ctrl.ctx).SshSftpUpload(),
	}
	ctrl.deps.PickLocalPaths(opts, func(paths []string, err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.sftp.errText = err.Error()
			ctrl.sftp.bump()
		}
		for _, lp := range paths {
			if trimmed := strings.TrimSpace(lp); trimmed != "" {
				token := ctrl.issueGesture(gestureActionUpload, cid)
				ctrl.startUploadPath(cid, trimmed, remoteDir, token)
			}
		}
	})
}

func (ctrl *pageCtrl) uploadDroppedPaths(paths []string) {
	cid := ctrl.sftp.connID
	if cid == "" || ctrl.disposed || len(paths) == 0 {
		return
	}
	if ctrl.deps.AuthorizeDroppedFiles != nil {
		authorized, err := ctrl.deps.AuthorizeDroppedFiles(paths)
		if err != nil {
			ctrl.sftp.errText = err.Error()
			ctrl.sftp.bump()
		}
		paths = authorized
	}
	remoteDir := firstNonEmpty(ctrl.sftp.cwd, "/")
	for _, lp := range paths {
		if trimmed := strings.TrimSpace(lp); trimmed != "" {
			token := ctrl.issueGesture(gestureActionUpload, cid)
			ctrl.startUploadPath(cid, trimmed, remoteDir, token)
		}
	}
}

func (ctrl *pageCtrl) startUploadPath(connID, localPath, remoteDir, gestureToken string) {
	if ctrl.disposed || ctrl.v.Call == nil {
		return
	}
	req := pluginapi.SSHUploadRequest{
		ConnectionID: connID,
		LocalPath:    localPath,
		RemoteDir:    firstNonEmpty(remoteDir, "/"),
		GestureToken: gestureToken,
	}
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCSFTPUpload, req, func(raw json.RawMessage, err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.sftp.errText = err.Error()
			ctrl.sftp.bump()
			return
		}
		var xfer pluginapi.SSHTransferView
		if decodeJSON(raw, &xfer) && xfer.TransferID != "" {
			ctrl.ws.UpsertTransfer(xfer)
			if xfer.State == transferStateCompleted && ctrl.sftp.connID == connID {
				ctrl.refreshSFTPDir(ctrl.sftp.cwd)
			}
		}
	})
}

func (ctrl *pageCtrl) downloadSFTPEntry(ent pluginapi.SSHFileEntry) {
	cid := ctrl.sftp.connID
	if cid == "" || ent.IsDir || ctrl.disposed || ctrl.deps.PickLocalPaths == nil {
		return
	}
	opts := LocalPathPickOptions{
		Directory: true,
		Title:     peekMessages(ctrl.ctx).SshSftpDownload(),
	}
	ctrl.deps.PickLocalPaths(opts, func(paths []string, err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.sftp.errText = err.Error()
			ctrl.sftp.bump()
			return
		}
		if len(paths) == 0 {
			return
		}
		trimmed := strings.TrimSpace(paths[0])
		if trimmed == "" || ctrl.v.Call == nil {
			return
		}
		// 目录选择完毕后再签发手势令牌，避免用户挑选目录耗时较长造成令牌过期。
		token := ctrl.issueGesture(gestureActionDownload, ent.Path)
		req := pluginapi.SSHDownloadRequest{
			ConnectionID: cid,
			RemotePath:   ent.Path,
			LocalDir:     trimmed,
			GestureToken: token,
		}
		callRPC(ctrl.v, pluginapi.TerminalSessionRPCSFTPDownload, req, func(raw json.RawMessage, err error) {
			if ctrl.disposed {
				return
			}
			if err != nil {
				ctrl.sftp.errText = err.Error()
				ctrl.sftp.bump()
				return
			}
			var xfer pluginapi.SSHTransferView
			if decodeJSON(raw, &xfer) && xfer.TransferID != "" {
				ctrl.ws.UpsertTransfer(xfer)
			}
		})
	})
}

// cancelSFTPTransfer 立即锁定目标传输 ID 为 cancelled 终态再通知后端取消，
// 确保网络返回前或返回后迟到的 running 进度事件绝不覆盖终态。
func (ctrl *pageCtrl) cancelSFTPTransfer(transferID string) {
	tid := strings.TrimSpace(transferID)
	if tid == "" || ctrl.disposed {
		return
	}
	ctrl.ws.MarkTransferCancelled(tid)
	if ctrl.v.Call == nil {
		return
	}
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCSFTPCancel, pluginapi.SSHCancelTransferRequest{
		TransferID: tid,
	}, func(_ json.RawMessage, err error) {
		if ctrl.disposed || err == nil {
			return
		}
		ctrl.sftp.errText = err.Error()
		ctrl.sftp.bump()
	})
}

func (ctrl *pageCtrl) toggleSFTPHidden() {
	ctrl.sftp.showHidden = !ctrl.sftp.showHidden
	ctrl.sftp.bump()
}

func (ctrl *pageCtrl) beginSFTPMkdir() {
	if ctrl.sftp.connID == "" {
		return
	}
	ctrl.sftp.creatingDir = true
	ctrl.sftp.newDirDraft = ""
	ctrl.sftp.errText = ""
	ctrl.sftp.bump()
}

func (ctrl *pageCtrl) cancelSFTPMkdir() {
	ctrl.sftp.creatingDir = false
	ctrl.sftp.newDirDraft = ""
	ctrl.sftp.bump()
}

func (ctrl *pageCtrl) commitSFTPMkdir() {
	name := strings.TrimSpace(ctrl.sftp.newDirDraft)
	cid := ctrl.sftp.connID
	if cid == "" || ctrl.disposed || ctrl.v.Call == nil {
		return
	}
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		ctrl.cancelSFTPMkdir()
		return
	}
	target := path.Join(firstNonEmpty(ctrl.sftp.cwd, "/"), name)
	ctrl.sftp.creatingDir = false
	ctrl.sftp.newDirDraft = ""
	ctrl.sftp.errText = ""
	ctrl.sftp.bump()
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
		ActionID:     actionSFTPMkdir,
		ConnectionID: cid,
		Text:         target,
	}, func(_ json.RawMessage, err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.sftp.errText = err.Error()
			ctrl.sftp.bump()
			return
		}
		ctrl.refreshSFTPDir(ctrl.sftp.cwd)
	})
}

func (ctrl *pageCtrl) beginSFTPRename(ent pluginapi.SSHFileEntry) {
	ctrl.sftp.renamingPath = ent.Path
	ctrl.sftp.renameDraft = ent.Name
	ctrl.sftp.errText = ""
	ctrl.sftp.bump()
}

func (ctrl *pageCtrl) cancelSFTPRename() {
	if ctrl.sftp.renamingPath == "" {
		return
	}
	ctrl.sftp.renamingPath = ""
	ctrl.sftp.renameDraft = ""
	ctrl.sftp.bump()
}

func (ctrl *pageCtrl) commitSFTPRename(ent pluginapi.SSHFileEntry) {
	cid := ctrl.sftp.connID
	cwd := ctrl.sftp.cwd
	newName := strings.TrimSpace(ctrl.sftp.renameDraft)
	ctrl.sftp.renamingPath = ""
	if cid == "" || newName == "" || newName == ent.Name {
		ctrl.sftp.bump()
		return
	}
	if !isSafeEntryName(newName) {
		ctrl.sftp.errText = peekMessages(ctrl.ctx).FilesRenameFailedToast(newName)
		ctrl.sftp.bump()
		return
	}
	newPath := path.Join(path.Dir(ent.Path), newName)
	if !pluginapi.IsSafeSSHRemotePath(newPath) {
		ctrl.sftp.errText = peekMessages(ctrl.ctx).FilesRenameFailedToast(newName)
		ctrl.sftp.bump()
		return
	}
	ctrl.sftp.errText = ""
	ctrl.sftp.bump()

	if ctrl.v.Call == nil {
		return
	}
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCSFTPRename, pluginapi.SSHRenameRequest{
		ConnectionID: cid,
		OldPath:      ent.Path,
		NewPath:      newPath,
	}, func(_ json.RawMessage, err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.sftp.errText = err.Error()
			ctrl.sftp.bump()
			return
		}
		if ctrl.sftp.connID == cid {
			ctrl.refreshSFTPDir(cwd)
		}
	})
}

func (ctrl *pageCtrl) requestDeleteSFTPEntry(ent pluginapi.SSHFileEntry) {
	if ctrl.sftp.connID == "" {
		return
	}
	ctrl.sftp.pendingDelete = &pendingSFTPDelete{
		connID: ctrl.sftp.connID,
		entry:  ent,
	}
	ctrl.sftp.bump()
}

func (ctrl *pageCtrl) confirmDeleteSFTPEntry(target pendingSFTPDelete) {
	ctrl.sftp.pendingDelete = nil
	ctrl.sftp.bump()
	// 防止弹窗期间切换连接导致跨主机误删同名远端路径。
	if ctrl.disposed || ctrl.v.Call == nil || target.connID == "" || ctrl.sftp.connID != target.connID {
		return
	}
	cwd := ctrl.sftp.cwd
	callRPC(ctrl.v, pluginapi.TerminalSessionRPCSFTPDelete, pluginapi.SSHDeleteRequest{
		ConnectionID: target.connID,
		RemotePath:   target.entry.Path,
		IsDir:        target.entry.IsDir,
	}, func(_ json.RawMessage, err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.sftp.errText = err.Error()
			ctrl.sftp.bump()
			return
		}
		if ctrl.sftp.connID == target.connID {
			ctrl.refreshSFTPDir(cwd)
		}
	})
}
