// views_device_ssh_validate.go 实现 ops.ssh 与 terminal_session 全部脱敏 DTO 的远端路径安全校验与边界 Validate 方法。
package pluginapi

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/internal/manifestcheck"
)

// IsSafeSSHRemotePath 校验远端 POSIX/SFTP 路径安全（非空、≤ 1024 字节，拒绝反斜杠、控制字符与 ".." 路径段）。
func IsSafeSSHRemotePath(p string) bool { return isSafeSSHPath(p, 1024, false) }

func isSafeSSHPath(p string, maxBytes int, allowSlash bool) bool {
	if len(p) == 0 || (!allowSlash && strings.ContainsRune(p, '\\')) || !validViewChars(p, maxBytes, false) {
		return false
	}
	return !strings.Contains("/"+strings.ReplaceAll(p, "\\", "/")+"/", "/../")
}
func isRef(s string) bool              { return manifestcheck.IsValidOpaqueRef(s) }
func isDisp(s string, max int) bool    { return manifestcheck.IsValidDisplayText(s, 1, max) }
func isOptDisp(s string, max int) bool { return s == "" || isDisp(s, max) }
func isSSHAddr(s string) bool          { return isDisp(s, 256) && !strings.ContainsAny(s, " \t") }
func isOptAddr(s string) bool          { return s == "" || isSSHAddr(s) }
func isOptRem(p string) bool           { return p == "" || IsSafeSSHRemotePath(p) }
func isOptLoc(p string) bool           { return p == "" || isSafeSSHPath(p, 4096, true) }
func isSafeNonNeg(n int64) bool        { return n >= 0 && n <= MaxSafeInt }
func isSafeUint(n uint64) bool         { return n <= uint64(MaxSafeInt) }
func isFinitePos(f float64) bool       { return !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 }
func isSSHPage(off, lim int) bool      { return ValidateViewPage(off, lim) == nil }
func isSSHCmd(s string) bool           { return strings.TrimSpace(s) != "" && isOptText(s, 65536) }
func isSSHOut(s string) bool {
	return len(s) <= MaxViewTextBytes && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}
func sshOK(ok bool, msg string) error        { return noSSHV.ok(ok, msg).err }
func sshID(id string) error                  { return sshOK(isRef(id), "invalid identifier") }
func sshOptID(a, b string) error             { return sshOK(isOptID(a) && isOptID(b), "invalid identifier") }
func sshList[T viewValidatable](s []T) error { return checkSSHSlice(noSSHV, s, MaxViewListLimit).err }

type sshV struct{ err error }

var noSSHV sshV

func (v sshV) ok(cond bool, msg string) sshV {
	if v.err == nil && !cond {
		v.err = NewError(CodeInvalidArgument, msg)
	}
	return v
}
func (v sshV) sub(cond bool, item viewValidatable) sshV {
	if v.err == nil && cond {
		v.err = item.Validate()
	}
	return v
}
func (v sshV) strs(vals []string, maxN, maxR int, msg string) sshV {
	v = v.ok(len(vals) <= maxN, msg)
	for _, s := range vals {
		v = v.ok(isDisp(s, maxR), msg)
	}
	return v
}
func (v sshV) posInts(vals []int, maxN int, msg string) sshV {
	v = v.ok(len(vals) <= maxN, msg)
	for _, n := range vals {
		v = v.ok(n >= 1 && int64(n) <= MaxSafeInt, msg)
	}
	return v
}
func checkSSHSlice[T viewValidatable](v sshV, items []T, max int) sshV {
	v = v.ok(len(items) <= max, "items exceeds max length")
	for _, item := range items {
		v = v.sub(true, item)
	}
	return v
}
func isSSHAuthType(s string) bool {
	return s == "" || s == "auto" || s == "password" || s == "key" || s == "agent"
}
func sshHost(idReq bool, id, name, grp, addr, user, pwd, notes, fp string, port, minP int, lastConn int64, tags []string) error {
	return noSSHV.ok((!idReq && isOptID(id)) || (idReq && isRef(id)), "invalid host id").
		ok(isDisp(name, 256) && isSSHAddr(addr) && port >= minP && port <= 65535 && isDisp(user, 128), "invalid host").
		ok(isOptDisp(grp, 256) && isOptDisp(fp, 256) && isSafeNonNeg(lastConn) && isOptText(notes, MaxViewTextBytes), "invalid host meta").
		ok(pwd == "" || validViewChars(pwd, 4096, false), "invalid host password").strs(tags, 32, 64, "invalid host tags").err
}
func sshAuthMeta(authType, keyPath, passphrase, proxyJump string) error {
	return noSSHV.ok(isSSHAuthType(authType), "invalid authType").
		ok(isOptLoc(keyPath) && isOptDisp(proxyJump, 256), "invalid auth route").
		ok(passphrase == "" || validViewChars(passphrase, 4096, false), "invalid passphrase").err
}
func sshXfer(connID, tok, remote, local string) error {
	return sshOK(isRef(connID) && isOptID(tok) && IsSafeSSHRemotePath(remote) && isSafeSSHPath(local, 4096, true), "unsafe transfer")
}

// Validate 校验主机监控快照的有限浮点值、非负字节计数与错误文案边界。
func (m SSHMetricsSnapshot) Validate() error {
	okR := isFinitePos(m.CPUPercent) && isFinitePos(m.NetRxBps) && isFinitePos(m.NetTxBps) && isSafeNonNeg(m.UpdatedAt) && isOptDisp(m.Err, 256)
	return sshOK(okR && isSafeUint(m.MemUsedBytes) && isSafeUint(m.MemTotalBytes) && isSafeUint(m.DiskUsedBytes) && isSafeUint(m.DiskTotalBytes), "bad metrics")
}

// Validate 校验脱敏主机视图的标识、端口、地址、认证元数据、标签与时间戳边界。
func (h SSHHostView) Validate() error {
	if err := sshHost(true, h.ID, h.Name, h.Group, h.Address, h.User, "", h.Notes, h.Fingerprint, h.Port, 1, h.LastConnectedAt, h.Tags); err != nil {
		return err
	}
	return sshAuthMeta(h.AuthType, h.KeyPath, "", h.ProxyJump)
}

// Validate 校验主机写入请求的核心字段与可选认证凭据字符边界。
func (r SSHHostSaveRequest) Validate() error {
	if err := sshHost(false, r.ID, r.Name, r.Group, r.Address, r.User, r.Password, r.Notes, "", r.Port, 0, 0, r.Tags); err != nil {
		return err
	}
	return sshAuthMeta(r.AuthType, r.KeyPath, r.Passphrase, r.ProxyJump)
}

// Validate 校验主机列表分页与过滤请求参数。
func (r SSHHostListRequest) Validate() error {
	return validateListReq(r.Offset, r.Limit, "", "", r.Group, r.Query)
}

// Validate 校验主机列表分页响应、损坏库恢复提示及全部脱敏主机条目边界。
func (r SSHHostListResponse) Validate() error {
	v := noSSHV.ok(r.Total >= 0 && isSSHPage(r.Offset, r.Limit) && isOptDisp(r.RecoveredNotice, 256), "invalid page").
		strs(r.Groups, 200, 256, "invalid groups")
	return checkSSHSlice(v, r.Items, 200).err
}

// Validate 校验主机删除请求的 hostId 合法性。
func (r SSHHostRemoveRequest) Validate() error { return sshID(r.HostID) }

// Validate 校验主机收藏切换请求的 hostId 合法性。
func (r SSHHostFavoriteRequest) Validate() error { return sshID(r.HostID) }

// Validate 校验单条主机导入写入行的主机字段与可选认证元数据字符边界。
func (r SSHHostImportRow) Validate() error {
	if err := sshHost(false, "", r.Name, r.Group, r.Address, r.User, r.Password, r.Notes, "", r.Port, 0, 0, r.Tags); err != nil {
		return err
	}
	return sshAuthMeta(r.AuthType, r.KeyPath, "", r.ProxyJump)
}

// Validate 校验单条主机导入脱敏回执行的行号、端口与文案边界。
func (r SSHHostImportResultRow) Validate() error {
	return noSSHV.ok(r.RowNum >= 0 && r.Port >= 0 && r.Port <= 65535 && isOptDisp(r.User, 128) && isOptDisp(r.Name, 256) && isOptDisp(r.Address, 256), "bad row").
		ok(isOptDisp(r.Group, 256) && isOptDisp(r.Reason, 256) && isOptText(r.Notes, MaxViewTextBytes), "invalid text").strs(r.Tags, 32, 64, "invalid tags").err
}

// Validate 校验批量导入请求的本地路径、手势令牌、已选行号列表与结构化行集合边界。
func (r SSHHostImportRequest) Validate() error {
	v := noSSHV.ok((r.FilePath != "" || len(r.Rows) > 0) && isOptLoc(r.FilePath) && isOptID(r.GestureToken), "invalid import").
		posInts(r.SelectedRowNums, 1000, "invalid selectedRowNums")
	return checkSSHSlice(v, r.Rows, 1000).err
}

// Validate 校验批量导入脱敏响应的计数与结果行集合边界。
func (r SSHHostImportResponse) Validate() error {
	v := noSSHV.ok(r.ValidCount >= 0 && r.FormulaCount >= 0 && r.ErrorCount >= 0 && r.DuplicateCount >= 0 && r.Imported >= 0 && r.Skipped >= 0, "invalid counts")
	return checkSSHSlice(v, r.Rows, 1000).err
}

// Validate 校验 TOFU 信任主机公钥指纹请求的地址、算法与指纹字段。
func (r SSHTrustHostKeyRequest) Validate() error {
	return sshOK(isOptID(r.HostID) && isSSHAddr(r.Addr) && isDisp(r.KeyType, 64) && isDisp(r.Fingerprint, 256), "invalid host key")
}

// Validate 校验活跃 SSH 连接引用的标识、主机元数据与可选指标快照边界。
func (c SSHConnectionRef) Validate() error {
	return noSSHV.ok(isRef(c.ConnectionID) && isRef(c.HostID) && isSafeNonNeg(c.ConnectedAt) && isDisp(c.HostName, 256), "invalid connection").
		ok(isDisp(c.User, 128) && isSSHAddr(c.Addr) && isOptDisp(c.Group, 256) && isOptDisp(c.Fingerprint, 256), "invalid target").sub(c.Metrics != nil, c.Metrics).err
}

// Validate 校验建连请求的主机 ID 与可选终端行列尺寸范围。
func (r SSHConnectRequest) Validate() error {
	return sshOK(isRef(r.HostID) && r.Cols >= 0 && r.Cols <= 1000 && r.Rows >= 0 && r.Rows <= 500, "invalid connect")
}

// Validate 校验建连响应（已知主机校验活跃会话，TOFU 未知公钥或指纹变更校验地址、算法与指纹）。
func (r SSHConnectResponse) Validate() error {
	if r.HostKeyUnknown || r.HostKeyMismatch {
		return noSSHV.ok(isSSHAddr(r.Addr) && isDisp(r.KeyType, 64) && isDisp(r.Fingerprint, 256) && isOptDisp(r.ExpectedFingerprint, 256), "invalid host key").
			sub(r.Session.ConnectionID != "", r.Session).err
	}
	return sshV{r.Session.Validate()}.ok(
		isOptAddr(r.Addr) && isOptDisp(r.KeyType, 64) && isOptDisp(r.Fingerprint, 256) && isOptDisp(r.ExpectedFingerprint, 256),
		"invalid connect",
	).err
}

// Validate 校验断开连接请求的 connectionId 合法性。
func (r SSHDisconnectRequest) Validate() error { return sshID(r.ConnectionID) }

// Validate 校验活跃会话列表响应的全部会话引用边界。
func (r SSHSessionListResponse) Validate() error { return sshList(r.Sessions) }

// Validate 校验远端命令执行请求的连接 ID、非空命令与超时范围。
func (r SSHRunRequest) Validate() error {
	return sshOK(isRef(r.ConnectionID) && isOptID(r.CallID) && r.TimeoutSec >= 0 && r.TimeoutSec <= 1800 && isSSHCmd(r.Command), "invalid run")
}

// Validate 校验远端命令执行响应的标识、输出字节上限与耗时边界。
func (r SSHRunResponse) Validate() error {
	return noSSHV.ok(isRef(r.ConnectionID) && isOptAddr(r.Addr) && isOptDisp(r.HostName, 256) && isOptDisp(r.User, 128), "invalid run target").
		ok(isOptDisp(r.UnknownWhy, 64) && isOptDisp(r.DenyReason, 256) && isOptText(r.ProposedCommand, MaxViewTextBytes), "invalid run meta").
		ok(isOptText(r.ExecutedCommand, MaxViewTextBytes) && isSSHOut(r.Output) && isSafeNonNeg(r.DurationMs), "invalid run output").err
}

// Validate 校验待审批命令单脱敏视图的全部身份与命令字段边界。
func (a SSHApprovalView) Validate() error {
	return noSSHV.ok(isRef(a.ApprovalID) && isRef(a.ConnectionID) && isRef(a.HostID) && isOptID(a.CallID) && isOptID(a.SessionID), "invalid approval id").
		ok(isDisp(a.HostName, 256) && isDisp(a.User, 128) && isSSHAddr(a.Addr) && isOptDisp(a.Fingerprint, 256), "invalid approval host").
		ok(isSafeNonNeg(a.CreatedAt) && isSSHCmd(a.Command), "invalid approval command").err
}

// Validate 校验待审批命令列表响应边界。
func (r SSHApprovalListResponse) Validate() error { return sshList(r.Approvals) }

// Validate 校验命令审批决策请求的 approvalId、改写命令与拒绝原因边界。
func (r SSHApprovalResolveRequest) Validate() error {
	return sshOK(isRef(r.ApprovalID) && isOptText(r.EditedCommand, MaxViewTextBytes) && isOptDisp(r.RejectReason, 256), "invalid resolve")
}

// Validate 校验单个 SFTP 文件条目的名称、远端路径、尺寸与时间戳边界。
func (e SSHFileEntry) Validate() error {
	return noSSHV.ok(isDisp(e.Name, 256) && !strings.ContainsAny(e.Name, `/\`) && e.Name != "." && e.Name != "..", "invalid entry name").
		ok(IsSafeSSHRemotePath(e.Path) && isSafeUint(e.Size) && isSafeNonNeg(e.ModTimeUnix), "invalid entry stats").err
}

// Validate 校验远端 SFTP 目录列举请求的连接 ID、可选路径与分页范围。
func (r SSHFileListRequest) Validate() error {
	return sshOK(isRef(r.ConnectionID) && isOptRem(r.Path) && isSSHPage(r.Offset, r.Limit), "invalid file list")
}

// Validate 校验远端 SFTP 目录分页响应及全部条目安全边界。
func (r SSHFileListResponse) Validate() error {
	v := noSSHV.ok(isRef(r.ConnectionID) && IsSafeSSHRemotePath(r.Path) && isOptRem(r.HomeDir) && r.Total >= 0 && isSSHPage(r.Offset, r.Limit), "invalid files")
	return checkSSHSlice(v, r.Items, MaxViewListLimit).err
}

// Validate 校验单条后台 SFTP 传输快照的方向/状态枚举、路径与进度计数边界。
func (t SSHTransferView) Validate() error {
	okSt := t.State == "pending" || t.State == "running" || t.State == "completed" || t.State == "cancelled" || t.State == "failed"
	return noSSHV.ok(isRef(t.TransferID) && isRef(t.ConnectionID) && (t.Direction == "upload" || t.Direction == "download") && okSt, "invalid transfer state").
		ok(IsSafeSSHRemotePath(t.RemotePath) && isSafeSSHPath(t.LocalPath, 4096, true) && isOptDisp(t.Error, 256), "unsafe transfer path").
		ok(isSafeNonNeg(t.BytesDone) && isSafeNonNeg(t.TotalBytes) && isSafeNonNeg(t.UpdatedAtUnix), "invalid transfer stats").err
}

// Validate 校验 SFTP 上传请求的连接 ID、本地路径、远端目录与可选手势令牌。
func (r SSHUploadRequest) Validate() error {
	return sshXfer(r.ConnectionID, r.GestureToken, r.RemoteDir, r.LocalPath)
}

// Validate 校验 SFTP 下载请求的连接 ID、远端文件路径、本地目录与可选手势令牌。
func (r SSHDownloadRequest) Validate() error {
	return sshXfer(r.ConnectionID, r.GestureToken, r.RemotePath, r.LocalDir)
}

// Validate 校验 SFTP 传输列表查询请求的可选连接与传输过滤 ID。
func (r SSHTransferListRequest) Validate() error { return sshOptID(r.ConnectionID, r.TransferID) }

// Validate 校验 SFTP 传输列表响应的全部传输快照边界。
func (r SSHTransferListResponse) Validate() error { return sshList(r.Transfers) }

// Validate 校验取消 SFTP 传输请求的 transferId 合法性。
func (r SSHCancelTransferRequest) Validate() error { return sshID(r.TransferID) }

// Validate 校验远端重命名请求的连接 ID 与新旧安全路径。
func (r SSHRenameRequest) Validate() error {
	return sshOK(isRef(r.ConnectionID) && IsSafeSSHRemotePath(r.OldPath) && IsSafeSSHRemotePath(r.NewPath), "invalid rename")
}

// Validate 校验远端删除请求的连接 ID 与安全路径（拒绝删除根目录 "/"）。
func (r SSHDeleteRequest) Validate() error {
	return sshOK(isRef(r.ConnectionID) && IsSafeSSHRemotePath(r.RemotePath) && r.RemotePath != "/", "invalid delete")
}

// Validate 校验远端新建目录请求的连接 ID 与安全路径。
func (r SSHMkdirRequest) Validate() error {
	return sshOK(isRef(r.ConnectionID) && IsSafeSSHRemotePath(r.RemotePath) && r.RemotePath != "/", "invalid mkdir")
}

// Validate 校验本机 ~/.ssh/config 解析出的单条脱敏主机元数据。
func (h SSHLocalConfigHost) Validate() error {
	return noSSHV.ok(isDisp(h.Alias, 256) && isSSHAddr(h.HostName) && h.Port >= 1 && h.Port <= 65535 && isDisp(h.User, 128), "invalid local config host").
		ok(isOptLoc(h.IdentityFile) && isOptDisp(h.ProxyJump, 256), "invalid local config auth").err
}

// Validate 校验本机 ~/.ssh/config 解析响应列表边界。
func (r SSHLocalConfigListResponse) Validate() error {
	return checkSSHSlice(noSSHV, r.Hosts, MaxViewListLimit).err
}

// Validate 校验主机测试连接请求的标识或临时连接参数边界。
func (r SSHTestHostRequest) Validate() error {
	if r.HostID != "" {
		if err := sshID(r.HostID); err != nil {
			return err
		}
	} else if !isSSHAddr(r.Address) || !isDisp(r.User, 128) {
		return NewError(CodeInvalidArgument, "hostId or address+user required")
	}
	if r.Port < 0 || r.Port > 65535 {
		return NewError(CodeInvalidArgument, "invalid port")
	}
	if r.Password != "" && !validViewChars(r.Password, 4096, false) {
		return NewError(CodeInvalidArgument, "invalid password")
	}
	return sshAuthMeta(r.AuthType, r.KeyPath, r.Passphrase, r.ProxyJump)
}

// Validate 校验主机测试连接响应边界。
func (r SSHTestHostResponse) Validate() error {
	return noSSHV.ok(isSafeNonNeg(r.LatencyMs) && isOptDisp(r.Message, 512), "invalid test result").
		ok(isOptAddr(r.Addr) && isOptDisp(r.KeyType, 64) && isOptDisp(r.Fingerprint, 256) && isOptDisp(r.ExpectedFingerprint, 256), "invalid test host key").err
}

// Validate 校验指标轮询启停请求的可选 connectionId。
func (r SSHMetricsActiveRequest) Validate() error { return sshOptID(r.ConnectionID, "") }

// Validate 校验 terminal_session.state 请求的过滤、路径与分页参数。
func (r TerminalSessionStateRequest) Validate() error {
	return sshOK(isOptDisp(r.Group, 256) && isOptDisp(r.Query, 256) && isOptID(r.ConnectionID) && isOptRem(r.SFTPPath) && isSSHPage(r.Offset, r.Limit), "bad state")
}

// Validate 校验 terminal_session.state 汇总响应的全部嵌套脱敏视图边界。
func (r TerminalSessionStateResponse) Validate() error {
	v := noSSHV.ok(r.TotalHosts >= 0 && isOptID(r.ActiveConnectionID) && isOptDisp(r.RecoveredNotice, 256), "invalid state").strs(r.Groups, 200, 256, "bad groups")
	return checkSSHSlice(checkSSHSlice(checkSSHSlice(checkSSHSlice(v, r.Hosts, 200), r.Sessions, 200), r.Approvals, 200), r.Transfers, 200).err
}

// Validate 校验 terminal_session.visibility 通知的可选 connectionId。
func (r TerminalSessionVisibilityRequest) Validate() error { return sshOptID(r.ConnectionID, "") }

// Validate 校验 terminal_session.action 请求的动作标识、可选目标、文本与参数边界。
func (r TerminalSessionActionRequest) Validate() error {
	v := viewCheck{err: sshOK(isRef(r.ActionID) && isOptID(r.ConnectionID) && isOptID(r.HostID) && isOptText(r.Text, MaxViewTextBytes), "invalid action")}
	v.meta(r.Params)
	return v.err
}

// Validate 校验 terminal_session.* 标准动作确认响应的文案、会话引用与草稿文本边界。
func (r TerminalSessionActionResponse) Validate() error {
	return validateActionResp(r.Message, "", r.DraftText, "", r.OpenSessionID, "", "", "", nil)
}
