// page_test.go 覆盖 V19 SSH 主舞台的零重复侧栏、多连接终端与指标隔离、审批卡改写、TOFU 与失败恢复、导入弹窗及双主题双语零重建。
package ssh

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type recordedRPC struct {
	method string
	args   json.RawMessage
}

type fakeSSHPageHarness struct {
	windowID string
	shownSig *ui.Signal[bool]

	calls      []recordedRPC
	rpcHandler func(method string, args json.RawMessage) (json.RawMessage, error)
	sub        func(topic string, payload json.RawMessage)

	termMounts      map[string]int
	copied          []string
	toasts          []string
	pickQueue       []func(opts LocalPathPickOptions, done func([]string, error))
	authorizeDropFn func(paths []string) ([]string, error)
	exportTplFn     func(absDir string, done func(string, error))
	prepareBatchFn  func(hostIDs []string, command string) (BatchSnapshot, error)
	executeBatchFn  func(snap BatchSnapshot, done func([]BatchResult, error))
	gestures        []string
}

func newFakeSSHPageHarness(windowID string) *fakeSSHPageHarness {
	return &fakeSSHPageHarness{
		windowID:   windowID,
		shownSig:   ui.NewSignal(true),
		termMounts: map[string]int{},
	}
}

func (h *fakeSSHPageHarness) view() pluginsurface.View {
	return pluginsurface.View{
		PluginID:  "plume.ssh",
		SlotID:    "ssh",
		SurfaceID: "page-ssh-" + h.windowID,
		WindowID:  h.windowID,
		Shown:     h.shownSig,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			h.calls = append(h.calls, recordedRPC{method: method, args: append(json.RawMessage(nil), args...)})
			var resp json.RawMessage
			var err error
			if h.rpcHandler != nil {
				resp, err = h.rpcHandler(method, args)
			}
			if done != nil {
				done(resp, err)
			}
		},
		Subscribe: func(receive func(topic string, payload json.RawMessage)) func() {
			h.sub = receive
			return func() { h.sub = nil }
		},
		Gesture: func(actionID, targetID string) (string, error) {
			tok := "gtok-" + actionID + "-" + targetID
			h.gestures = append(h.gestures, tok)
			return tok, nil
		},
	}
}

func (h *fakeSSHPageHarness) deps() Deps {
	return Deps{
		BuildTerminal: func(connectionID string) {
			h.termMounts[connectionID]++
			ui.Box().Key("fake-term-"+connectionID).Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Text("TERM:" + connectionID).Style(s.FontSize(theme.FontCaption))
			})
		},
		PickLocalPaths: func(opts LocalPathPickOptions, done func([]string, error)) {
			if len(h.pickQueue) == 0 {
				if done != nil {
					done(nil, nil)
				}
				return
			}
			fn := h.pickQueue[0]
			h.pickQueue = h.pickQueue[1:]
			fn(opts, done)
		},
		AuthorizeDroppedFiles: func(paths []string) ([]string, error) {
			if h.authorizeDropFn != nil {
				return h.authorizeDropFn(paths)
			}
			return paths, nil
		},
		ExportTemplate: func(absDir string, done func(string, error)) {
			if h.exportTplFn != nil {
				h.exportTplFn(absDir, done)
			}
		},
		PrepareBatch: func(hostIDs []string, command string) (BatchSnapshot, error) {
			if h.prepareBatchFn != nil {
				return h.prepareBatchFn(hostIDs, command)
			}
			return BatchSnapshot{}, errors.New("prepareBatch unset")
		},
		ExecuteBatch: func(snap BatchSnapshot, done func([]BatchResult, error)) {
			if h.executeBatchFn != nil {
				h.executeBatchFn(snap, done)
			}
		},
		NotifyToast: func(text string, _ bool) {
			h.toasts = append(h.toasts, text)
		},
		CopyText: func(text string) error {
			h.copied = append(h.copied, text)
			return nil
		},
	}
}

func (h *fakeSSHPageHarness) emit(topic string, payload any) {
	if h.sub == nil {
		return
	}
	h.sub(topic, marshalJSON(payload))
}

func (h *fakeSSHPageHarness) countCalls(method string) int {
	n := 0
	for _, c := range h.calls {
		if c.method == method {
			n++
		}
	}
	return n
}

func (h *fakeSSHPageHarness) lastCall(method string) (recordedRPC, bool) {
	for i := len(h.calls) - 1; i >= 0; i-- {
		if h.calls[i].method == method {
			return h.calls[i], true
		}
	}
	return recordedRPC{}, false
}

func assertCleanPageSignals(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在构建体或反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在静态无依赖 Effect StaticEffects=%v", se)
	}
}

func mountPageTester(width, height float32, build func()) (*ui.Tester, func()) {
	alive := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(alive, build)
	}, width, height)
	return tt, func() {
		alive.Set(false)
		tt.Frame()
	}
}

func TestPageNoDuplicateHostSidebarAndEmptyState(t *testing.T) {
	h := newFakeSSHPageHarness("win-empty")
	h.rpcHandler = func(method string, _ json.RawMessage) (json.RawMessage, error) {
		if method == pluginapi.TerminalSessionRPCState {
			return marshalJSON(pluginapi.TerminalSessionStateResponse{}), nil
		}
		return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
	}

	m := locales.In("zh-Hans")
	tt, unmount := mountPageTester(1032, 760, func() {
		BuildPage(h.view(), h.deps())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if !tt.HasText(m.SshRailTitle()) || !tt.HasText(m.SshTermEmpty()) {
		t.Fatalf("空态主舞台应展示引导标题与文案，got=%v", tt.Texts())
	}
	for _, forbidden := range []string{m.SshHostsAdd(), m.SshHostsBatch(), m.SshHostsEmpty()} {
		if tt.HasText(forbidden) {
			t.Fatalf("BuildPage 严禁自绘二级主机侧栏，却出现 %q，texts=%v", forbidden, tt.Texts())
		}
	}
	assertCleanPageSignals(t, tt)
}

func TestSSHTerminalMultiSessionTabsMetricsIsolationAndReconnect(t *testing.T) {
	h := newFakeSSHPageHarness("win-multi")
	stateResp := pluginapi.TerminalSessionStateResponse{
		Hosts: []pluginapi.SSHHostView{
			{ID: "h-1", Name: "prod-api-01", Address: "10.20.0.5", Port: 22, User: "ops"},
			{ID: "h-2", Name: "prod-db-01", Address: "10.20.0.6", Port: 22, User: "dba"},
		},
		TotalHosts: 2,
		Sessions: []pluginapi.SSHConnectionRef{
			{
				ConnectionID: "conn-1", HostID: "h-1", HostName: "prod-api-01",
				User: "ops", Addr: "10.20.0.5:22", Connected: true,
				Metrics: &pluginapi.SSHMetricsSnapshot{CPUPercent: 12.5, MemUsedBytes: 1 << 30, MemTotalBytes: 4 << 30},
			},
			{
				ConnectionID: "conn-2", HostID: "h-2", HostName: "prod-db-01",
				User: "dba", Addr: "10.20.0.6:22", Connected: true,
				Metrics: &pluginapi.SSHMetricsSnapshot{CPUPercent: 5.0, MemUsedBytes: 512 << 20, MemTotalBytes: 8 << 30},
			},
		},
		ActiveConnectionID: "conn-1",
	}
	var reconnectedHostID string
	h.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(stateResp), nil
		case pluginapi.TerminalSessionRPCConnect:
			var req pluginapi.SSHConnectRequest
			_ = json.Unmarshal(args, &req)
			reconnectedHostID = req.HostID
			return marshalJSON(pluginapi.SSHConnectResponse{
				Session: pluginapi.SSHConnectionRef{
					ConnectionID: "conn-2-new", HostID: req.HostID, HostName: "prod-db-01",
					User: "dba", Addr: "10.20.0.6:22", Connected: true,
				},
			}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}

	tt, unmount := mountPageTester(1100, 720, func() {
		BuildPage(h.view(), h.deps())
	})
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if !tt.HasText("TERM:conn-1") || !tt.HasText("CPU 12.5%") {
		t.Fatalf("应挂载活跃终端 conn-1 并展示其指标，texts=%v", tt.Texts())
	}
	if h.termMounts["conn-1"] != 1 {
		t.Fatalf("conn-1 终端应只挂载 1 次，got=%d", h.termMounts["conn-1"])
	}

	// 向非活跃连接 conn-2 推送指标：绝不得串投到当前显示的 conn-1 指标条。
	h.emit(topicHostMetrics, map[string]any{
		"connectionId": "conn-2",
		"metrics": pluginapi.SSHMetricsSnapshot{
			CPUPercent: 88.8, MemUsedBytes: 6 << 30, MemTotalBytes: 8 << 30,
		},
	})
	tt.Frame()
	if tt.HasText("CPU 88.8%") || !tt.HasText("CPU 12.5%") {
		t.Fatalf("conn-2 指标串投污染了 conn-1 监控条，texts=%v", tt.Texts())
	}

	// 向当前连接 conn-1 推送高频指标更新：指标原地刷新且绝不重建 terminal 挂载。
	h.emit(topicHostMetrics, map[string]any{
		"connectionId": "conn-1",
		"metrics": pluginapi.SSHMetricsSnapshot{
			CPUPercent: 42.5, MemUsedBytes: 2 << 30, MemTotalBytes: 8 << 30,
		},
	})
	tt.Frame()
	if !tt.HasText("CPU 42.5%") || !tt.HasText("MEM 2.0G/8.0G") {
		t.Fatalf("conn-1 监控条未实时更新，texts=%v", tt.Texts())
	}
	if h.termMounts["conn-1"] != 1 {
		t.Fatalf("监控心跳不得重建终端，mounts=%d", h.termMounts["conn-1"])
	}

	// 切换到 conn-2 标签：展示 conn-2 的独立 88.8% 指标并同步共享工作区选中主机。
	if err := tt.Click("prod-db-01"); err != nil {
		t.Fatalf("点击切换 conn-2 标签失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("TERM:conn-2") || !tt.HasText("CPU 88.8%") {
		t.Fatalf("切换至 conn-2 后应显示 conn-2 终端与专属指标，texts=%v", tt.Texts())
	}
	ws := sshWorkspaces["win:win-multi"]
	if ws == nil || ws.selectedHostID != "h-2" || ws.activeConnID != "conn-2" {
		t.Fatalf("切换标签后工作区选中态未同步: ws=%+v", ws)
	}

	// 推送含退出码的断连事件 -> 显示带退出码的断连横幅与重连按钮 -> 点击重连发起 terminal_session.connect。
	h.emit(topicHostDisconnected, map[string]any{"disconnectedConnectionId": "conn-2", "exitCode": 42})
	tt.Frame()
	m := locales.In("zh-Hans")
	if !tt.HasText(m.SshHostReconnect()) || !tt.HasText("(code 42)") {
		t.Fatalf("断连后应展示带退出码的断连横幅与重连恢复按钮，texts=%v", tt.Texts())
	}
	if err := tt.Click(m.SshHostReconnect()); err != nil {
		t.Fatalf("点击重连按钮失败: %v", err)
	}
	tt.Frame()
	if reconnectedHostID != "h-2" || !tt.HasText("TERM:conn-2-new") {
		t.Fatalf("点击重连后应重建 h-2 连接，reconnectedHostID=%q texts=%v", reconnectedHostID, tt.Texts())
	}

	// 隐藏页面触发 visibility{visible:false} 并验证指标暂停文案；卸载页绝不断开活跃连接。
	h.shownSig.Set(false)
	tt.Frame()
	h.emit(topicVisibility, map[string]any{"metricsPaused": true})
	tt.Frame()
	if !tt.HasText(m.SshMetricsPaused()) {
		t.Fatalf("暂停指标后应显示失焦暂停文案，texts=%v", tt.Texts())
	}
	discBeforeUnmount := h.countCalls(pluginapi.TerminalSessionRPCDisconnect)
	assertCleanPageSignals(t, tt)
	unmount()
	if h.countCalls(pluginapi.TerminalSessionRPCDisconnect) != discBeforeUnmount {
		t.Fatalf("离页卸载不得断开活跃终端会话: before=%d after=%d", discBeforeUnmount, h.countCalls(pluginapi.TerminalSessionRPCDisconnect))
	}
	if sshWorkspaces["win:win-multi"] != nil {
		t.Fatal("工作区全部卸载后应清理共享表防止泄漏")
	}
}

func TestSSHApprovalEditApproveRejectTofuAndConnectFailureRecovery(t *testing.T) {
	h := newFakeSSHPageHarness("win-apr")
	var resolvedReqs []pluginapi.SSHApprovalResolveRequest
	var trustedReqs []pluginapi.SSHTrustHostKeyRequest
	connectAttempt := 0

	h.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Sessions: []pluginapi.SSHConnectionRef{
					{ConnectionID: "conn-apr", HostID: "h-1", HostName: "prod-api-01", User: "ops", Addr: "10.20.0.5:22", Connected: true},
				},
				Approvals: []pluginapi.SSHApprovalView{
					{
						ApprovalID: "apr-1", ConnectionID: "conn-apr", HostID: "h-1",
						HostName: "prod-api-01", User: "ops", Addr: "10.20.0.5:22",
						Fingerprint: "SHA256:testfp123456", Command: "systemctl restart nginx",
					},
					{
						ApprovalID: "apr-2", ConnectionID: "conn-apr", HostID: "h-1",
						HostName: "prod-api-01", User: "ops", Addr: "10.20.0.5:22",
						Fingerprint: "SHA256:testfp123456", Command: "rm -rf /tmp/old",
					},
				},
				ActiveConnectionID: "conn-apr",
			}), nil
		case pluginapi.TerminalSessionRPCResolveApproval:
			var req pluginapi.SSHApprovalResolveRequest
			_ = json.Unmarshal(args, &req)
			resolvedReqs = append(resolvedReqs, req)
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		case pluginapi.TerminalSessionRPCConnect:
			var req pluginapi.SSHConnectRequest
			_ = json.Unmarshal(args, &req)
			connectAttempt++
			switch connectAttempt {
			case 1:
				return marshalJSON(pluginapi.SSHConnectResponse{
					HostKeyUnknown: true,
					Addr:           "10.20.0.9:22",
					KeyType:        "ssh-ed25519",
					Fingerprint:    "SHA256:newtofu999",
				}), nil
			case 2:
				return nil, errors.New("host key fingerprint mismatch for 10.20.0.9:22")
			default:
				return marshalJSON(pluginapi.SSHConnectResponse{
					Session: pluginapi.SSHConnectionRef{
						ConnectionID: "conn-recovered", HostID: req.HostID, HostName: "edge-09",
						User: "ops", Addr: "10.20.0.9:22", Connected: true,
					},
				}), nil
			}
		case pluginapi.TerminalSessionRPCTrustHostKey:
			var req pluginapi.SSHTrustHostKeyRequest
			_ = json.Unmarshal(args, &req)
			trustedReqs = append(trustedReqs, req)
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}

	m := locales.In("zh-Hans")
	tt, unmount := mountPageTester(1100, 760, func() {
		BuildPage(h.view(), h.deps())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if !tt.HasText(m.SshApprovalTitle()) || !tt.HasText("SHA256:testfp123456") {
		t.Fatalf("应渲染强制审批卡与主机指纹，texts=%v", tt.Texts())
	}

	// 1. 拒绝第二张或第一张审批单前先改写第一张命令再批准。
	if err := tt.Click(m.SshApprovalCommandLabel()); err != nil {
		t.Fatalf("聚焦审批命令输入框失败: %v", err)
	}
	tt.Type(" && true")
	tt.Frame()
	if err := tt.Click(m.SshApprovalApprove()); err != nil {
		t.Fatalf("点击批准执行失败: %v", err)
	}
	tt.Frame()
	if len(resolvedReqs) != 1 || !resolvedReqs[0].Approved || !strings.Contains(resolvedReqs[0].EditedCommand, "&& true") {
		t.Fatalf("批准回执应携带编辑后命令，got=%+v", resolvedReqs)
	}

	// 2. 拒绝剩余审批单 apr-2。
	if err := tt.Click(m.SshApprovalReject()); err != nil {
		t.Fatalf("点击拒绝审批失败: %v", err)
	}
	tt.Frame()
	if len(resolvedReqs) != 2 || resolvedReqs[1].Approved || resolvedReqs[1].ApprovalID != "apr-2" {
		t.Fatalf("拒绝审批请求不符，got=%+v", resolvedReqs)
	}
	if tt.HasText(m.SshApprovalTitle()) {
		t.Fatalf("审批清空后不应再展示审批堆叠区，texts=%v", tt.Texts())
	}

	// 3. 侧栏通过工作区请求连接新主机 -> 首次触发 TOFU 弹窗 -> 点击信任 -> 第二次模拟指纹不匹配失败 -> 点击重试成功恢复。
	ws := sshWorkspaces["win:win-apr"]
	ws.RequestConnectHost("h-new", true)
	tt.Frame()
	if !tt.HasText(m.SshTofuTitle()) || !tt.HasText("SHA256:newtofu999") {
		t.Fatalf("首次未知指纹应弹出 TOFU 确认弹窗，texts=%v", tt.Texts())
	}
	if err := tt.Click(m.CommonCopy()); err != nil {
		t.Fatalf("点击 TOFU 复制指纹按钮失败: %v", err)
	}
	if len(h.copied) == 0 || h.copied[0] != "SHA256:newtofu999" {
		t.Fatalf("复制指纹应写入剪贴板，copied=%v", h.copied)
	}
	if err := tt.Click(m.SshTofuTrust()); err != nil {
		t.Fatalf("点击 TOFU 信任并连接失败: %v", err)
	}
	tt.Frame()
	if len(trustedReqs) != 1 || trustedReqs[0].Fingerprint != "SHA256:newtofu999" {
		t.Fatalf("TOFU 信任请求不符，got=%+v", trustedReqs)
	}
	// 第二次连接返回指纹变更错误 -> 必须展示明确错误横幅与重试入口。
	if !tt.HasText("host key fingerprint mismatch") || !tt.HasText(m.CommonRetry()) {
		t.Fatalf("指纹变更连接失败应展示明确错误与重试按钮，texts=%v", tt.Texts())
	}
	if err := tt.Click(m.CommonRetry()); err != nil {
		t.Fatalf("点击连接失败重试按钮失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("TERM:conn-recovered") || tt.HasText("host key fingerprint mismatch") {
		t.Fatalf("点击重试后应恢复新终端并清错，texts=%v", tt.Texts())
	}
	assertCleanPageSignals(t, tt)
}

func TestSSHImportDialogExcelFormulaGuardAndAntiResurrection(t *testing.T) {
	h := newFakeSSHPageHarness("win-imp")
	var pendingPickDone func([]string, error)
	var pickedOpts []LocalPathPickOptions
	h.pickQueue = append(h.pickQueue,
		func(opts LocalPathPickOptions, done func([]string, error)) {
			pickedOpts = append(pickedOpts, opts)
			pendingPickDone = done
		},
		func(opts LocalPathPickOptions, done func([]string, error)) {
			pickedOpts = append(pickedOpts, opts)
			done([]string{"/tmp/hosts.xlsx"}, nil)
		},
	)

	var importCalls []pluginapi.SSHHostImportRequest
	h.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				RecoveredNotice: "检测到旧主机库密钥失效，已挪旁备份并重开空库。",
			}), nil
		case pluginapi.TerminalSessionRPCImportHosts:
			var req pluginapi.SSHHostImportRequest
			_ = json.Unmarshal(args, &req)
			importCalls = append(importCalls, req)
			if req.Commit {
				return marshalJSON(pluginapi.SSHHostImportResponse{Imported: len(req.SelectedRowNums), ValidCount: 2}), nil
			}
			return marshalJSON(pluginapi.SSHHostImportResponse{
				ValidCount:     2,
				FormulaCount:   1,
				DuplicateCount: 1,
				Rows: []pluginapi.SSHHostImportResultRow{
					{RowNum: 2, Name: "prod-web", Address: "10.0.0.10", Port: 2222, User: "ops", Selectable: true, Selected: true},
					{RowNum: 3, Name: "prod-api", Address: "10.0.0.13", Port: 22, User: "ops", Selectable: true, Selected: true},
					{RowNum: 4, Name: "=CMD()", Address: "10.0.0.11", Port: 22, User: "ops", HasFormula: true, Selectable: false, Reason: "formula risk detected"},
					{RowNum: 5, Name: "dup-box", Address: "10.0.0.12", Port: 22, User: "ops", Duplicate: true, Selectable: false, Reason: "duplicate endpoint"},
				},
			}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}

	m := locales.In("zh-Hans")
	tt, unmount := mountPageTester(1100, 760, func() {
		BuildPage(h.view(), h.deps())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 验证 RecoveredNotice 仅弹一次 Toast。
	if len(h.toasts) != 1 || !strings.Contains(h.toasts[0], "旧主机库密钥失效") {
		t.Fatalf("加载含 RecoveredNotice 的状态后应弹一次 Toast，got=%v", h.toasts)
	}

	// 1. 触发导入弹窗 -> 在文件选择器尚未返回前关闭弹窗 -> 迟到回调绝不可复活弹窗或发起预览 RPC。
	ws := sshWorkspaces["win:win-imp"]
	ws.RequestImportModal()
	tt.Frame()
	if !tt.HasText(m.SshImportTitle()) || pendingPickDone == nil {
		t.Fatalf("应打开导入弹窗并触发本地文件拾取，texts=%v", tt.Texts())
	}
	if len(pickedOpts) != 1 || len(pickedOpts[0].Extensions) != 1 || pickedOpts[0].Extensions[0] != "xlsx" {
		t.Fatalf("导入文件选择必须设置 .xlsx 过滤，got=%+v", pickedOpts)
	}
	if tt.HasText("SSH Config") {
		t.Fatalf("导入弹窗不得出现老版不存在的 SSH Config 粘贴区，texts=%v", tt.Texts())
	}
	if err := tt.Click(m.CommonCancel()); err != nil {
		t.Fatalf("点击取消关闭导入弹窗失败: %v", err)
	}
	tt.Frame()
	pendingPickDone([]string{"/tmp/late-hosts.xlsx"}, nil)
	tt.Frame()
	if tt.HasText(m.SshImportTitle()) || len(importCalls) != 0 {
		t.Fatalf("关闭弹窗后迟到文件回调绝不可复活弹窗或发 RPC: calls=%d texts=%v", len(importCalls), tt.Texts())
	}

	// 2. 重新打开导入弹窗 -> 勾选/取消勾选合法行（公式行仍禁用）-> 提交时透传 SelectedRowNums=[3]。
	ws.RequestImportModal()
	tt.Frame()
	if len(importCalls) != 1 || importCalls[0].Commit || importCalls[0].FilePath != "/tmp/hosts.xlsx" || len(importCalls[0].Rows) != 0 {
		t.Fatalf("Excel 预览请求不符: %+v", importCalls)
	}
	if !tt.HasText(m.SshImportFormulaWarn()) || !tt.HasText("formula risk detected") {
		t.Fatalf("含公式行时应渲染公式警告与禁用原因，texts=%v", tt.Texts())
	}
	// 点击取消勾选第一条合法行 prod-web，再点公式行（保持禁用不可选），计数从 2 变为 1。
	if err := tt.Click("prod-web"); err != nil {
		t.Fatalf("点击切换 prod-web 复选框失败: %v", err)
	}
	_ = tt.Click("=CMD()")
	tt.Frame()
	confirmLabel := m.SshImportConfirm() + " (1)"
	if !tt.HasText(confirmLabel) {
		t.Fatalf("取消勾选 prod-web 后确认按钮计数应更新为 %q，texts=%v", confirmLabel, tt.Texts())
	}
	if err := tt.Click(confirmLabel); err != nil {
		t.Fatalf("点击确认导入按钮失败: %v", err)
	}
	tt.Frame()
	if len(importCalls) != 2 || !importCalls[1].Commit || importCalls[1].FilePath != "/tmp/hosts.xlsx" ||
		!strings.HasPrefix(importCalls[1].GestureToken, "gtok-") ||
		len(importCalls[1].SelectedRowNums) != 1 || importCalls[1].SelectedRowNums[0] != 3 {
		t.Fatalf("提交导入应携带 FilePath、手势令牌与精确 SelectedRowNums=[3]: %+v", importCalls)
	}
	if tt.HasText(m.SshImportTitle()) {
		t.Fatalf("导入提交成功后应关闭弹窗，texts=%v", tt.Texts())
	}
	assertCleanPageSignals(t, tt)
}

func TestSSHThemeAndLocaleZeroRebuild(t *testing.T) {
	h := newFakeSSHPageHarness("win-theme")
	h.rpcHandler = func(method string, _ json.RawMessage) (json.RawMessage, error) {
		if method == pluginapi.TerminalSessionRPCState {
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Sessions: []pluginapi.SSHConnectionRef{
					{
						ConnectionID: "conn-hot", HostID: "h-hot", HostName: "prod-hot",
						User: "ops", Addr: "10.0.0.9:22", Connected: true,
					},
				},
				ActiveConnectionID: "conn-hot",
			}), nil
		}
		return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
	}

	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(false)
	mounts := 0

	tt, unmount := mountPageTester(1100, 720, func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.5,
				Reduced:  reducedSig.Get(),
			}
		})
		theme.Bind(res)
		mounts++
		BuildPage(h.view(), h.deps())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if mounts != 1 || h.termMounts["conn-hot"] != 1 {
		t.Fatalf("初始挂载次数异常: mounts=%d termMounts=%d", mounts, h.termMounts["conn-hot"])
	}

	darkSig.Set(true)
	tt.Advance(60 * time.Millisecond)
	tt.Advance(240 * time.Millisecond)
	reducedSig.Set(true)
	tt.Frame()

	tt.SetLocale("en")
	tt.Frame()

	if mounts != 1 || h.termMounts["conn-hot"] != 1 {
		t.Fatalf("明暗/减动效/语言热切绝不得重建主舞台或终端: mounts=%d termMounts=%d", mounts, h.termMounts["conn-hot"])
	}
	if !tt.HasText(locales.In("en").SshTermAskAI()) || !tt.HasText(locales.In("en").SshTermSFTP()) {
		t.Fatalf("切英文后顶栏按钮文案未实时更新，texts=%v", tt.Texts())
	}
	assertCleanPageSignals(t, tt)
}

func TestSSHWorkspaceSelectionSyncBetweenViews(t *testing.T) {
	wsA, relA := acquireWorkspace(pluginsurface.View{WindowID: "win-sync-1"})
	wsB, relB := acquireWorkspace(pluginsurface.View{WindowID: "win-sync-1"})
	wsOther, relOther := acquireWorkspace(pluginsurface.View{WindowID: "win-sync-2"})
	defer relOther()

	if wsA != wsB {
		t.Fatal("同 WindowID 的侧栏与主舞台必须共享同一工作区实例")
	}
	if wsA == wsOther {
		t.Fatal("不同 WindowID 必须隔离独立工作区实例")
	}

	wsA.ApplyState(pluginapi.TerminalSessionStateResponse{
		Hosts: []pluginapi.SSHHostView{
			{ID: "h-1", Name: "alpha", Address: "10.0.0.1", Port: 22, User: "ops"},
			{ID: "h-2", Name: "beta", Address: "10.0.0.2", Port: 22, User: "ops"},
		},
		Sessions: []pluginapi.SSHConnectionRef{
			{ConnectionID: "c-1", HostID: "h-1", HostName: "alpha", User: "ops", Addr: "10.0.0.1:22", Connected: true},
			{ConnectionID: "c-2", HostID: "h-2", HostName: "beta", User: "ops", Addr: "10.0.0.2:22", Connected: true},
		},
		ActiveConnectionID: "c-1",
	})

	cid, focused := wsB.SelectHostOrFocusConnection("h-2")
	if !focused || cid != "c-2" || wsA.activeConnID != "c-2" || wsA.selectedHostID != "h-2" {
		t.Fatalf("侧栏选中已连主机应同步主舞台活跃连接: cid=%q focused=%v active=%q sel=%q", cid, focused, wsA.activeConnID, wsA.selectedHostID)
	}

	relA()
	if sshWorkspaces["win:win-sync-1"] == nil {
		t.Fatal("仅一方卸载时共享工作区必须继续存活")
	}
	relB()
	if sshWorkspaces["win:win-sync-1"] != nil {
		t.Fatal("双方全部卸载后必须回收工作区条目")
	}
}

func TestSSHWorkspacePaginatedLoadAndEventPreservesDisconnectedAndMetrics(t *testing.T) {
	h := newFakeSSHPageHarness("win-mf5")
	const total = 205
	allHosts := make([]pluginapi.SSHHostView, total)
	for i := range allHosts {
		allHosts[i] = pluginapi.SSHHostView{
			ID:      fmt.Sprintf("h-%03d", i),
			Name:    fmt.Sprintf("host-%03d", i),
			Address: "10.0.0.1",
			Port:    22,
			User:    "ops",
		}
	}
	var offsets []int
	h.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		if method != pluginapi.TerminalSessionRPCState {
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
		var req pluginapi.TerminalSessionStateRequest
		_ = json.Unmarshal(args, &req)
		offsets = append(offsets, req.Offset)
		end := min(len(allHosts), req.Offset+req.Limit)
		var slice []pluginapi.SSHHostView
		if req.Offset < len(allHosts) {
			slice = allHosts[req.Offset:end]
		}
		return marshalJSON(pluginapi.TerminalSessionStateResponse{
			Hosts:      slice,
			TotalHosts: total,
			Sessions: []pluginapi.SSHConnectionRef{
				{
					ConnectionID: "c-live", HostID: "h-000", HostName: "live-box",
					User: "ops", Addr: "10.0.0.1:22", Connected: true,
					Metrics: &pluginapi.SSHMetricsSnapshot{CPUPercent: 33.3},
				},
				{
					ConnectionID: "c-disc", HostID: "h-001", HostName: "disc-box",
					User: "ops", Addr: "10.0.0.2:22", Connected: true,
					Metrics: &pluginapi.SSHMetricsSnapshot{CPUPercent: 77.7},
				},
			},
			ActiveConnectionID: "c-live",
		}), nil
	}

	ws, release := acquireWorkspace(h.view())
	defer release()

	ws.loadAllState(h.view())
	if len(offsets) != 2 || offsets[0] != 0 || offsets[1] != pluginapi.MaxViewListLimit {
		t.Fatalf("loadAllState 应自动翻页拉齐 >200 台主机，offsets=%v", offsets)
	}
	if len(ws.hosts) != total {
		t.Fatalf("汇聚主机数应为 %d，got=%d", total, len(ws.hosts))
	}

	// 标记 c-disc 断连，随后推送仅含 c-live（且 Metrics 为 nil）的 sessions 广播事件：
	// 必须保留 c-disc 断连标签以及 c-live 已缓存的 33.3% 监控快照。
	code := 137
	ws.MarkSessionDisconnected("c-disc", &code)
	ws.ApplyEvent(topicConnected, marshalJSON(map[string]any{
		"sessions": []pluginapi.SSHConnectionRef{
			{
				ConnectionID: "c-live", HostID: "h-000", HostName: "live-box",
				User: "ops", Addr: "10.0.0.1:22", Connected: true,
			},
		},
	}))

	live, okLive := ws.FindSession("c-live")
	disc, okDisc := ws.FindSession("c-disc")
	if !okLive || live.Metrics == nil || live.Metrics.CPUPercent != 33.3 {
		t.Fatalf("ApplyEvent 推送 sessions(Metrics=nil) 不得抹掉已缓存指标: ok=%v live=%+v", okLive, live)
	}
	if !okDisc || disc.Connected || disc.Metrics == nil || disc.Metrics.CPUPercent != 77.7 {
		t.Fatalf("ApplyEvent 推送 sessions 不得抹掉已保留的断连会话及指标: ok=%v disc=%+v", okDisc, disc)
	}
}
