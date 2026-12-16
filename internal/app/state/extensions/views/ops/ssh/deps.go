// deps.go 冻结 ops/ssh 原生视图包与宿主装配层的受控回调契约 Deps、协议事件/动作常量及通用编解码辅助。
package ssh

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
)

// LocalPathPickOptions 描述宿主原生文件或目录选择器的模式、多选与扩展名过滤选项。
type LocalPathPickOptions struct {
	Directory  bool
	Multiple   bool
	FilterName string
	Extensions []string
	Title      string
}

// BatchTargetSnapshot 冻结单台目标主机在多机批量二次确认弹窗时的脱敏身份、指纹与命令快照。
type BatchTargetSnapshot struct {
	HostID      string `json:"hostId"`
	Name        string `json:"name"`
	User        string `json:"user"`
	Addr        string `json:"addr"`
	Fingerprint string `json:"fingerprint"`
	Command     string `json:"command"`
}

// BatchSnapshot 描述一次多机批量命令执行前冻结的不可变目标集合与命令快照。
type BatchSnapshot struct {
	ID        string                `json:"id"`
	Command   string                `json:"command"`
	Targets   []BatchTargetSnapshot `json:"targets"`
	CreatedAt int64                 `json:"createdAt"`
}

// BatchResult 描述单台目标主机的批量命令执行结果（仅用于弹窗展示，绝不写入 AI 对话历史）。
type BatchResult struct {
	HostID     string `json:"hostId"`
	Name       string `json:"name"`
	Addr       string `json:"addr"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exitCode"`
	Output     string `json:"output"`
	Err        string `json:"err,omitempty"`
	DurationMS int64  `json:"durationMs"`
}

// Deps 封装宿主向 SSH 主页（BuildPage）注入的受控终端绘制、右侧 AI 运维助手、本地路径拾取与剪贴板回调。
// 所有回调均绑定当前挂载视图与已验证连接租约，视图包不直接持有底层 PTY、核心会话存储或文件系统句柄。
type Deps struct {
	// BuildTerminal 按已验证的 connectionID 在当前容器内渲染受管原生终端视图。
	BuildTerminal func(connectionID string)
	// BuildAssistant 在右侧 AI 运维助手栏内渲染独立隐藏子会话窗格（Owner="plume.ssh"，绝不进主侧栏），
	// 并通过 aboveComposerSlot 在输入框正上方挂载强制人工审批卡。
	BuildAssistant func(headerSlot, emptySlot, aboveComposerSlot func())
	// CaptureTerminalTail 采集指定活跃连接终端末 maxLines 行文本，并在宿主侧完成主机密钥与通用凭据脱敏。
	CaptureTerminalTail func(connectionID string, maxLines int) string
	// SendAssistantPrompt 确保独立 SSH 运维助手会话就绪，并将组装好的排障提示投递至右侧助手（成功返回 true）。
	SendAssistantPrompt func(text string) bool
	// PickLocalPaths 唤起宿主受控文件或目录选择器并在用户确认后逐项手势授权并异步回调（取消时返回空切片与 nil）。
	PickLocalPaths func(opts LocalPathPickOptions, done func([]string, error))
	// AuthorizeDroppedFiles 对真实 OS 拖入 SFTP 抽屉的本地文件路径逐项校验并登记宿主手势授权。
	AuthorizeDroppedFiles func(paths []string) ([]string, error)
	// ExportTemplate 将标准主机导入 Excel 模板文件原子写入已授权的本地目标目录，完成后异步回调导出路径或错误。
	ExportTemplate func(absDir string, done func(string, error))
	// PrepareBatch 冻结多机批量命令二次确认快照（零密码，含目标主机最新指纹）。
	PrepareBatch func(hostIDs []string, command string) (BatchSnapshot, error)
	// ExecuteBatch 依据二次确认快照在宿主侧并行执行多机命令并异步回传脱敏结果（绝不写入 AI 历史）。
	ExecuteBatch func(snap BatchSnapshot, done func([]BatchResult, error))
	// NotifyToast 弹出宿主全局轻量提示 Toast（用于损坏主机库恢复提示与模板导出反馈）。
	NotifyToast func(text string, isError bool)
	// CopyText 将文本写入系统剪贴板。
	CopyText func(string) error
}

const (
	maxStatePages = 10

	topicConnected        = "terminal_session.connected"
	topicDisconnected     = "terminal_session.disconnected"
	topicHostSaved        = "terminal_session.host_saved"
	topicHostRemoved      = "terminal_session.host_removed"
	topicHostKeyUnknown   = "terminal_session.host_key_unknown"
	topicHostKeyTrusted   = "terminal_session.host_key_trusted"
	topicHostsImported    = "terminal_session.hosts_imported"
	topicApprovalResolved = "terminal_session.approval_resolved"
	topicTransferUpdated  = "terminal_session.transfer_updated"
	topicTransferCanceled = "terminal_session.transfer_cancelled"
	topicSFTPChanged      = "terminal_session.sftp_changed"
	topicVisibility       = "terminal_session.visibility"
	topicFocusSession     = "terminal_session.focus_session"
	topicRefresh          = "terminal_session.refresh"
	topicUIPrefsUpdated   = "ssh.ui_prefs_updated"
	topicHostApprovals    = "approvals"
	topicHostMetrics      = "metrics"
	topicHostTransfer     = "transfer"
	topicHostDisconnected = "disconnected"

	rpcMethodSSHUIPrefs = "ssh.ui_prefs"

	actionSelectSession = "select_session"
	actionFocusSession  = "focus_session"
	actionAskAI         = "ask_ai"
	actionRefresh       = "refresh"
	actionSetSearch     = "set_search"
	actionFilterGroup   = "filter_group"

	transferStatePending   = "pending"
	transferStateRunning   = "running"
	transferStateCompleted = "completed"
	transferStateCancelled = "cancelled"
	transferStateFailed    = "failed"
)

// sshPublishEvent 解码 terminal_session.* 与宿主推送事件载荷。
type sshPublishEvent struct {
	HostKeyUnknown           *pluginapi.SSHTrustHostKeyRequest `json:"hostKeyUnknown,omitempty"`
	ClearTofu                bool                              `json:"clearTofu,omitempty"`
	Host                     *pluginapi.SSHHostView            `json:"host,omitempty"`
	RemovedHostID            string                            `json:"removedHostId,omitempty"`
	Session                  *pluginapi.SSHConnectionRef       `json:"session,omitempty"`
	ActiveConnectionID       string                            `json:"activeConnectionId,omitempty"`
	DisconnectedConnectionID string                            `json:"disconnectedConnectionId,omitempty"`
	ExitCode                 *int                              `json:"exitCode,omitempty"`
	ConnectionID             string                            `json:"connectionId,omitempty"`
	ApprovalID               string                            `json:"approvalId,omitempty"`
	TransferID               string                            `json:"transferId,omitempty"`
	Transfer                 *pluginapi.SSHTransferView        `json:"transfer,omitempty"`
	Hosts                    *[]pluginapi.SSHHostView          `json:"hosts,omitempty"`
	Sessions                 *[]pluginapi.SSHConnectionRef     `json:"sessions,omitempty"`
	Approvals                *[]pluginapi.SSHApprovalView      `json:"approvals,omitempty"`
	Transfers                *[]pluginapi.SSHTransferView      `json:"transfers,omitempty"`
	Metrics                  *pluginapi.SSHMetricsSnapshot     `json:"metrics,omitempty"`
	MetricsPaused            *bool                             `json:"metricsPaused,omitempty"`
	SFTPRefresh              bool                              `json:"sftpRefresh,omitempty"`
	Refresh                  bool                              `json:"refresh,omitempty"`
	UIPrefsVersion           uint64                            `json:"version,omitempty"`
	PinnedHostIDs            *[]string                         `json:"pinnedHostIds,omitempty"`
	CollapsedGroups          *[]string                         `json:"collapsedGroups,omitempty"`
}

type sshUIPrefsRequest struct {
	Op        string `json:"op"`
	HostID    string `json:"hostId,omitempty"`
	Pinned    *bool  `json:"pinned,omitempty"`
	GroupKey  string `json:"groupKey,omitempty"`
	Collapsed *bool  `json:"collapsed,omitempty"`
}

type sshUIPrefsResponse struct {
	Version         uint64   `json:"version,omitempty"`
	PinnedHostIDs   []string `json:"pinnedHostIds"`
	CollapsedGroups []string `json:"collapsedGroups"`
}

func sliceToSet(vals []string) map[string]bool {
	out := make(map[string]bool, len(vals))
	for _, raw := range vals {
		if k := strings.TrimSpace(raw); k != "" {
			out[k] = true
		}
	}
	return out
}

func setToSlice(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k, ok := range set {
		if ok && strings.TrimSpace(k) != "" {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func decodeJSON(raw json.RawMessage, out any) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || out == nil {
		return false
	}
	return json.Unmarshal(trimmed, out) == nil
}

func marshalJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func callRPC(v pluginsurface.View, method string, req any, done func(json.RawMessage, error)) {
	if v.Call == nil {
		if done != nil {
			done(nil, nil)
		}
		return
	}
	v.Call(method, marshalJSON(req), done)
}

func bumpRev(sig *ui.Signal[uint64]) {
	if sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func formatEndpoint(addr string, port int) string {
	a := strings.TrimSpace(addr)
	if a == "" {
		return ""
	}
	if port <= 0 {
		port = 22
	}
	if strings.Contains(a, ":") && !strings.HasPrefix(a, "[") {
		return fmt.Sprintf("[%s]:%d", a, port)
	}
	return fmt.Sprintf("%s:%d", a, port)
}

func clipRunes(str string, maxLen int) string {
	r := []rune(strings.TrimSpace(str))
	if maxLen <= 0 || len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

func isTerminalTransferState(st string) bool {
	s := strings.TrimSpace(st)
	return s == transferStateCompleted || s == transferStateCancelled || s == transferStateFailed
}

func mergeTransferList(
	existing []pluginapi.SSHTransferView,
	incoming []pluginapi.SSHTransferView,
	terminalSt map[string]string,
) []pluginapi.SSHTransferView {
	existingByID := make(map[string]pluginapi.SSHTransferView, len(existing))
	for _, x := range existing {
		existingByID[x.TransferID] = x
	}
	out := make([]pluginapi.SSHTransferView, 0, len(incoming))
	seen := make(map[string]bool, len(incoming))
	for _, x := range incoming {
		if strings.TrimSpace(x.TransferID) == "" {
			continue
		}
		seen[x.TransferID] = true
		// 终态不可回退：已取消/完成/失败的任务绝不被迟到或旧快照中的 pending/running 进度覆写。
		if termSt, locked := terminalSt[x.TransferID]; locked && !isTerminalTransferState(x.State) {
			if prev, ok := existingByID[x.TransferID]; ok {
				prev.State = termSt
				out = append(out, prev)
				continue
			}
			x.State = termSt
		}
		if isTerminalTransferState(x.State) {
			terminalSt[x.TransferID] = x.State
		}
		out = append(out, x)
	}
	for id, prev := range existingByID {
		if !seen[id] && terminalSt[id] == transferStateCancelled {
			out = append(out, prev)
		}
	}
	return out
}

func upsertTransferList(
	list []pluginapi.SSHTransferView,
	item pluginapi.SSHTransferView,
	terminalSt map[string]string,
) ([]pluginapi.SSHTransferView, bool) {
	id := strings.TrimSpace(item.TransferID)
	if id == "" {
		return list, false
	}
	if _, locked := terminalSt[id]; locked && !isTerminalTransferState(item.State) {
		return list, false
	}
	if isTerminalTransferState(item.State) {
		terminalSt[id] = item.State
	}
	if i := slices.IndexFunc(list, func(cur pluginapi.SSHTransferView) bool { return cur.TransferID == id }); i >= 0 {
		list[i] = item
	} else {
		list = append(list, item)
	}
	return list, true
}

func mergeSessionsWithDisconnected(
	prev []pluginapi.SSHConnectionRef,
	incoming []pluginapi.SSHConnectionRef,
	disconnected map[string]pluginapi.SSHConnectionRef,
) []pluginapi.SSHConnectionRef {
	cachedMetrics := make(map[string]*pluginapi.SSHMetricsSnapshot, len(prev))
	for _, item := range prev {
		if item.Metrics != nil {
			cp := *item.Metrics
			cachedMetrics[item.ConnectionID] = &cp
		}
	}
	out := make([]pluginapi.SSHConnectionRef, 0, len(incoming)+len(disconnected))
	seen := make(map[string]bool, len(incoming))
	for _, ss := range incoming {
		if ss.Metrics == nil {
			ss.Metrics = cachedMetrics[ss.ConnectionID]
		}
		if ss.Connected {
			delete(disconnected, ss.ConnectionID)
		} else {
			disconnected[ss.ConnectionID] = ss
		}
		seen[ss.ConnectionID] = true
		out = append(out, ss)
	}
	for _, prevItem := range prev {
		if !seen[prevItem.ConnectionID] {
			if disc, ok := disconnected[prevItem.ConnectionID]; ok {
				disc.Connected = false
				if disc.Metrics == nil {
					disc.Metrics = cachedMetrics[prevItem.ConnectionID]
				}
				seen[prevItem.ConnectionID] = true
				out = append(out, disc)
			}
		}
	}
	for cid, disc := range disconnected {
		if !seen[cid] {
			disc.Connected = false
			if disc.Metrics == nil {
				disc.Metrics = cachedMetrics[cid]
			}
			out = append(out, disc)
		}
	}
	return out
}

// hostFormRequest 描述工作区内打开新建或编辑主机模态表单的请求状态（绝不携带历史密码或私钥）。
type hostFormRequest struct {
	Open      bool
	EditingID string
	Initial   pluginapi.SSHHostView
	GroupHint string
}

// connectHostRequest 描述侧栏向主舞台发起的连接或聚焦请求。
type connectHostRequest struct {
	HostID   string
	ForceNew bool
}

func workspaceKey(v pluginsurface.View) string {
	if wid := strings.TrimSpace(v.WindowID); wid != "" {
		return "win:" + wid
	}
	if pid := strings.TrimSpace(v.PaneID); pid != "" {
		return "pane:" + pid
	}
	return "default"
}

func collectDoneCbs(cbs []func(error)) []func(error) {
	var out []func(error)
	for _, fn := range cbs {
		if fn != nil {
			out = append(out, fn)
		}
	}
	return out
}

// fetchAllTerminalStatePages 自动翻页拉取全部保存主机及最新会话/审批/传输快照，避免单页 200 条截断。
func fetchAllTerminalStatePages(
	v pluginsurface.View,
	connID string,
	isStale func() bool,
	done func(acc pluginapi.TerminalSessionStateResponse, ok bool, err error),
) {
	if v.Call == nil {
		done(pluginapi.TerminalSessionStateResponse{}, false, nil)
		return
	}
	var acc pluginapi.TerminalSessionStateResponse
	seenHostIDs := map[string]bool{}
	var fetchPage func(offset, pageIdx int)
	fetchPage = func(offset, pageIdx int) {
		req := pluginapi.TerminalSessionStateRequest{
			ConnectionID: connID,
			Offset:       offset,
			Limit:        pluginapi.MaxViewListLimit,
		}
		callRPC(v, pluginapi.TerminalSessionRPCState, req, func(raw json.RawMessage, err error) {
			if isStale != nil && isStale() {
				return
			}
			if err != nil {
				done(pluginapi.TerminalSessionStateResponse{}, false, err)
				return
			}
			var page pluginapi.TerminalSessionStateResponse
			if !decodeJSON(raw, &page) {
				done(pluginapi.TerminalSessionStateResponse{}, false, nil)
				return
			}
			if offset == 0 {
				acc = page
				acc.Hosts = make([]pluginapi.SSHHostView, 0, len(page.Hosts))
			}
			for _, h := range page.Hosts {
				if h.ID != "" && seenHostIDs[h.ID] {
					continue
				}
				if h.ID != "" {
					seenHostIDs[h.ID] = true
				}
				acc.Hosts = append(acc.Hosts, h)
			}
			nextOffset := offset + len(page.Hosts)
			if len(page.Hosts) > 0 && nextOffset < acc.TotalHosts && pageIdx+1 < maxStatePages {
				fetchPage(nextOffset, pageIdx+1)
				return
			}
			done(acc, true, nil)
		})
	}
	fetchPage(0, 0)
}
