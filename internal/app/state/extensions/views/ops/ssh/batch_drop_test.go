// batch_drop_test.go 覆盖 SFTP 拖拽/多选上传授权、.xlsx 导入筛选与勾选行号、两段确认批量执行、模板导出、断连退出码横幅与审批自动展开。
package ssh

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
)

func TestSFTPDropAuthorizesFilesAndMultiPickUploadsAll(t *testing.T) {
	h := newFakeSSHPageHarness("win-drop-multi")
	var authInput []string
	var uploadPaths []string
	var pickOpts LocalPathPickOptions

	h.authorizeDropFn = func(paths []string) ([]string, error) {
		authInput = append(authInput, paths...)
		return paths, nil
	}
	h.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Sessions: []pluginapi.SSHConnectionRef{
					{ConnectionID: "conn-up", HostID: "h-1", HostName: "web-01", User: "ops", Addr: "10.0.0.1:22", Connected: true},
				},
				ActiveConnectionID: "conn-up",
			}), nil
		case pluginapi.TerminalSessionRPCSFTPList:
			return marshalJSON(pluginapi.SSHFileListResponse{ConnectionID: "conn-up", Path: "/srv", HomeDir: "/srv"}), nil
		case pluginapi.TerminalSessionRPCSFTPUpload:
			var req pluginapi.SSHUploadRequest
			_ = json.Unmarshal(args, &req)
			uploadPaths = append(uploadPaths, req.LocalPath)
			return marshalJSON(pluginapi.SSHTransferView{
				TransferID: "tx-" + req.LocalPath, ConnectionID: "conn-up",
				Direction: "upload", LocalPath: req.LocalPath, RemotePath: "/srv/file", State: transferStateRunning,
			}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}

	ws, release := acquireWorkspace(h.view())
	defer release()
	ctrl := newPageCtrl(h.view(), h.deps(), nil, ws)
	ctrl.loadState()
	ctrl.openSFTPForActive()

	// 1. 拖拽上传必须经 AuthorizeDroppedFiles 授权后再逐项发起上传。
	ctrl.uploadDroppedPaths([]string{"/tmp/one.log", "/tmp/two.log"})
	if !slices.Equal(authInput, []string{"/tmp/one.log", "/tmp/two.log"}) {
		t.Fatalf("AuthorizeDroppedFiles input mismatch: %v", authInput)
	}
	if !slices.Equal(uploadPaths, []string{"/tmp/one.log", "/tmp/two.log"}) {
		t.Fatalf("dropped uploads mismatch: %v", uploadPaths)
	}

	// 2. 点击上传按钮应开启 Multiple=true 并批量发起多文件上传。
	uploadPaths = nil
	h.pickQueue = append(h.pickQueue, func(opts LocalPathPickOptions, done func([]string, error)) {
		pickOpts = opts
		done([]string{"/tmp/m1.bin", "/tmp/m2.bin"}, nil)
	})
	ctrl.pickAndUploadSFTP()
	if !pickOpts.Multiple || pickOpts.Directory {
		t.Fatalf("SFTP upload picker must enable Multiple=true, Directory=false: %+v", pickOpts)
	}
	if !slices.Equal(uploadPaths, []string{"/tmp/m1.bin", "/tmp/m2.bin"}) {
		t.Fatalf("multi-file pick uploads mismatch: %v", uploadPaths)
	}
}

func TestImportDialogXLSXFilterAndSelectedRowNums(t *testing.T) {
	h := newFakeSSHPageHarness("win-import-select")
	var gotPickOpts LocalPathPickOptions
	var gotImportReq pluginapi.SSHHostImportRequest

	h.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{}), nil
		case pluginapi.TerminalSessionRPCImportHosts:
			var req pluginapi.SSHHostImportRequest
			_ = json.Unmarshal(args, &req)
			if !req.Commit {
				return marshalJSON(pluginapi.SSHHostImportResponse{
					ValidCount: 2,
					Rows: []pluginapi.SSHHostImportResultRow{
						{RowNum: 2, Name: "host-a", Address: "10.0.0.1", Port: 22, User: "ops", Selectable: true, Selected: true},
						{RowNum: 3, Name: "host-b", Address: "10.0.0.2", Port: 22, User: "ops", Selectable: true, Selected: true},
					},
				}), nil
			}
			gotImportReq = req
			return marshalJSON(pluginapi.SSHHostImportResponse{Imported: 1, Skipped: 1}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}
	h.pickQueue = append(h.pickQueue, func(opts LocalPathPickOptions, done func([]string, error)) {
		gotPickOpts = opts
		done([]string{"/tmp/hosts.xlsx"}, nil)
	})

	ws, release := acquireWorkspace(h.view())
	defer release()
	ctrl := newPageCtrl(h.view(), h.deps(), nil, ws)
	ctrl.openImportModal()
	if !slices.Equal(gotPickOpts.Extensions, []string{"xlsx"}) {
		t.Fatalf("import picker must filter .xlsx, got %+v", gotPickOpts.Extensions)
	}
	if ctrl.importModal == nil || len(ctrl.importModal.Preview.Rows) != 2 {
		t.Fatalf("expected 2 preview rows, got %+v", ctrl.importModal)
	}
	// 取消第 2 行勾选后提交，应仅透传 SelectedRowNums=[3]。
	ctrl.importModal.Preview.Rows[0].Selected = false
	ctrl.commitImportModal(ctrl.importModal.Gen)
	if !slices.Equal(gotImportReq.SelectedRowNums, []int{3}) {
		t.Fatalf("SelectedRowNums mismatch: got %v, want [3]", gotImportReq.SelectedRowNums)
	}
}

func TestTwoStageBatchModalAndExportTemplate(t *testing.T) {
	h := newFakeSSHPageHarness("win-batch-tpl")
	var exportedDir string
	var preparedIDs []string
	var preparedCmd string
	var executedSnap BatchSnapshot

	h.rpcHandler = func(method string, _ json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Hosts: []pluginapi.SSHHostView{
					{ID: "h-1", Name: "api-1", Address: "10.0.0.10", Port: 22, User: "ops"},
				},
				Sessions: []pluginapi.SSHConnectionRef{
					{ConnectionID: "c-1", HostID: "h-1", HostName: "api-1", User: "ops", Addr: "10.0.0.10:22", Connected: true},
				},
				ActiveConnectionID: "c-1",
			}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}
	h.exportTplFn = func(absDir string, done func(string, error)) {
		exportedDir = absDir
		done(absDir+"/ssh-hosts-template.xlsx", nil)
	}
	h.prepareBatchFn = func(hostIDs []string, command string) (BatchSnapshot, error) {
		preparedIDs = append([]string(nil), hostIDs...)
		preparedCmd = command
		return BatchSnapshot{
			ID:      "batch-1",
			Command: command,
			Targets: []BatchTargetSnapshot{
				{HostID: "h-1", Name: "api-1", User: "ops", Addr: "10.0.0.10:22", Fingerprint: "SHA256:abc", Command: command},
			},
		}, nil
	}
	h.executeBatchFn = func(snap BatchSnapshot, done func([]BatchResult, error)) {
		executedSnap = snap
		done([]BatchResult{{HostID: "h-1", Name: "api-1", Addr: "10.0.0.10:22", Status: "ok", Output: "Linux"}}, nil)
	}

	tester, unmount := mountPageTester(1280, 760, func() {
		BuildPage(h.view(), h.deps())
	})
	defer unmount()
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 触发导出模板并断言目录选择 + ExportTemplate + Toast 闭环。
	h.pickQueue = append(h.pickQueue, func(opts LocalPathPickOptions, done func([]string, error)) {
		if !opts.Directory {
			t.Fatalf("export template must open directory picker")
		}
		done([]string{"/tmp/export-dir"}, nil)
	})
	ws, releaseWS := acquireWorkspace(h.view())
	defer releaseWS()
	ws.RequestExportTemplate()
	tester.Frame()
	if exportedDir != "/tmp/export-dir" || len(h.toasts) == 0 || !strings.Contains(h.toasts[0], "ssh-hosts-template.xlsx") {
		t.Fatalf("export template flow failed: dir=%q toasts=%v", exportedDir, h.toasts)
	}

	// 2. 触发批量弹窗两段确认：准备快照 -> 展示冻结目标与指纹 -> 确认执行 -> 渲染结果。
	m := locales.In("zh-Hans")
	ws.RequestBatchModal()
	tester.Frame()
	if err := tester.Click(m.SshBatchCommandLabel()); err != nil {
		t.Fatalf("focus batch command field failed: %v", err)
	}
	tester.Type("uname -s")
	tester.Frame()
	if err := tester.Click(m.SshBatchPreview()); err != nil {
		t.Fatalf("click batch preview failed: %v", err)
	}
	tester.Frame()
	if !slices.Equal(preparedIDs, []string{"h-1"}) || preparedCmd != "uname -s" {
		t.Fatalf("PrepareBatch args mismatch: ids=%v cmd=%q", preparedIDs, preparedCmd)
	}
	if !tester.HasText("SHA256:abc") {
		t.Fatalf("batch snapshot modal must show target fingerprint, texts=%v", tester.Texts())
	}
	if err := tester.Click(m.SshBatchConfirm()); err != nil {
		t.Fatalf("click batch confirm failed: %v", err)
	}
	tester.Frame()
	if executedSnap.ID != "batch-1" || !tester.HasText("[ok]  Linux") {
		t.Fatalf("batch execute results missing: snap=%+v texts=%v", executedSnap, tester.Texts())
	}
	assertCleanPageSignals(t, tester)
}

func TestDisconnectBannerExitCodeRecoveredNoticeAndApprovalAutoExpand(t *testing.T) {
	h := newFakeSSHPageHarness("win-disc-appr")
	var aboveComposerBuilt bool

	h.rpcHandler = func(method string, _ json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				RecoveredNotice: "已从损坏备份恢复 hosts.enc.corrupt",
				Sessions: []pluginapi.SSHConnectionRef{
					{ConnectionID: "conn-d", HostID: "h-d", HostName: "edge-d", User: "root", Addr: "10.0.0.8:22", Connected: true},
				},
				ActiveConnectionID: "conn-d",
			}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}
	deps := h.deps()
	deps.BuildAssistant = func(headerSlot, emptySlot, aboveComposerSlot func()) {
		if headerSlot != nil {
			headerSlot()
		}
		if aboveComposerSlot != nil {
			aboveComposerBuilt = true
			aboveComposerSlot()
		}
		if emptySlot != nil {
			emptySlot()
		}
	}

	tester, unmount := mountPageTester(1280, 760, func() {
		BuildPage(h.view(), deps)
	})
	defer unmount()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	m := locales.In("zh-Hans")

	// 1. RecoveredNotice 应弹出一次 Toast。
	if len(h.toasts) != 1 || !strings.Contains(h.toasts[0], "hosts.enc.corrupt") {
		t.Fatalf("RecoveredNotice toast expected once, got %v", h.toasts)
	}

	// 2. 派发含 exitCode=42 的断连事件，终端区应展示带 (code 42) 的断连横幅与重连按钮。
	exitCode := 42
	h.sub(topicHostDisconnected, marshalJSON(sshPublishEvent{
		DisconnectedConnectionID: "conn-d",
		ExitCode:                 &exitCode,
	}))
	tester.Frame()
	if !tester.HasText("(code 42)") || !tester.HasText(m.SshHostReconnect()) {
		t.Fatalf("disconnect banner must show exit code 42 and reconnect button, texts=%v", tester.Texts())
	}

	// 3. 折叠右侧助手后到达待审命令，应自动展开右侧助手并在 AboveComposerSlot 渲染审批卡。
	if err := tester.Click(m.SshTermAssistant()); err != nil {
		t.Fatalf("collapse assistant failed: %v", err)
	}
	tester.Frame()
	if tester.HasText(m.SshAssistantTitle()) {
		t.Fatalf("assistant pane should be collapsed after clicking toggle, texts=%v", tester.Texts())
	}
	aboveComposerBuilt = false
	h.sub(topicHostApprovals, marshalJSON(sshPublishEvent{
		Approvals: &[]pluginapi.SSHApprovalView{
			{
				ApprovalID: "appr-auto", ConnectionID: "conn-d", HostID: "h-d",
				HostName: "edge-d", User: "root", Addr: "10.0.0.8:22",
				Fingerprint: "SHA256:auto", Command: "systemctl status nginx",
			},
		},
	}))
	tester.Frame()
	if !aboveComposerBuilt || !tester.HasText(m.SshApprovalTitle()) || !tester.HasText("SHA256:auto") {
		t.Fatalf("incoming approval must auto-expand assistant and render in aboveComposerSlot: built=%v texts=%v", aboveComposerBuilt, tester.Texts())
	}
	assertCleanPageSignals(t, tester)
}
