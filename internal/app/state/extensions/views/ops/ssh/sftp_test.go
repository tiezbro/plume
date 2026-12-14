// sftp_test.go 覆盖 SFTP 抽屉目录浏览、路径穿越改名拦截、删除确认防跨主机误删、
// PickLocalPath 上传/下载以及按任务 ID 定向进度与取消后迟到进度绝不覆盖终态的回归断言。
package ssh

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestSFTPDrawerBrowseRenameTraversalGuardAndDeleteConfirm(t *testing.T) {
	h := newFakeSSHPageHarness("win-sftp-1")
	var renamedReqs []pluginapi.SSHRenameRequest
	var deletedReqs []pluginapi.SSHDeleteRequest

	entries := []pluginapi.SSHFileEntry{
		{Name: "nginx", Path: "/var/log/nginx", IsDir: true},
		{Name: "app.log", Path: "/var/log/app.log", IsDir: false, Size: 2048},
	}

	h.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Sessions: []pluginapi.SSHConnectionRef{
					{ConnectionID: "conn-sftp", HostID: "h-99", HostName: "edge-node", User: "root", Addr: "10.0.0.99:22", Connected: true},
					{ConnectionID: "conn-other", HostID: "h-100", HostName: "other-node", User: "root", Addr: "10.0.0.100:22", Connected: true},
				},
				ActiveConnectionID: "conn-sftp",
			}), nil
		case pluginapi.TerminalSessionRPCSFTPList:
			var req pluginapi.SSHFileListRequest
			_ = json.Unmarshal(args, &req)
			dir := req.Path
			if dir == "" {
				dir = "/var/log"
			}
			return marshalJSON(pluginapi.SSHFileListResponse{
				ConnectionID: req.ConnectionID,
				Path:         dir,
				HomeDir:      "/var/log",
				Items:        entries,
				Total:        len(entries),
			}), nil
		case pluginapi.TerminalSessionRPCSFTPRename:
			var req pluginapi.SSHRenameRequest
			_ = json.Unmarshal(args, &req)
			renamedReqs = append(renamedReqs, req)
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		case pluginapi.TerminalSessionRPCSFTPDelete:
			var req pluginapi.SSHDeleteRequest
			_ = json.Unmarshal(args, &req)
			deletedReqs = append(deletedReqs, req)
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}

	m := locales.In("zh-Hans")
	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(true)
	tt, unmount := mountPageTester(1100, 760, func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reducedSig.Get()}
		})
		theme.Bind(res)
		BuildPage(h.view(), h.deps())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 打开 SFTP 抽屉并验证目录与文件条目渲染。
	if err := tt.Click(m.SshTermSFTP()); err != nil {
		t.Fatalf("点击 SFTP 按钮展开抽屉失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("/var/log") || !tt.HasText("app.log") || !tt.HasText("2.0K") {
		t.Fatalf("SFTP 抽屉未正确渲染路径与文件，texts=%v", tt.Texts())
	}
	if tt.HasText(m.FilesNewFolderLabel()) {
		t.Fatalf("SFTP 工具栏不得包含后端未实现的新建文件夹入口，texts=%v", tt.Texts())
	}

	// 2. 点击选中 app.log，点改名进入原位编辑，按 Esc 取消不触发 RPC。
	if err := tt.Click("app.log"); err != nil {
		t.Fatalf("点击选中 app.log 失败: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyF2)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(renamedReqs) != 0 {
		t.Fatalf("改名按 Esc 取消不得发出 RPC，got=%+v", renamedReqs)
	}

	// 3. 路径穿越安全改名拦截（.. / ../evil / a\b / a/b / 控制字符）严禁发 RPC，合法名放行。
	for _, bad := range []string{"..", "../evil", `a\b`, "a/b", "bad\nname"} {
		if isSafeEntryName(bad) {
			t.Fatalf("isSafeEntryName(%q) 必须返回 false", bad)
		}
	}
	if err := tt.Click("app.log"); err != nil {
		t.Fatalf("重新聚焦 app.log 失败: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyF2)
	tt.Frame()
	tt.Type("/../evil")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(renamedReqs) != 0 || !tt.HasText(m.FilesRenameFailedToast("app.log/../evil")) {
		t.Fatalf("非法改名应被前端拦截并展示本地化错误且零 RPC，reqs=%+v texts=%v", renamedReqs, tt.Texts())
	}

	if err := tt.Click("app.log"); err != nil {
		t.Fatalf("聚焦 app.log 准备合法改名失败: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyF2)
	tt.Frame()
	tt.Type(".bak")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(renamedReqs) != 1 || renamedReqs[0].OldPath != "/var/log/app.log" || renamedReqs[0].NewPath != "/var/log/app.log.bak" {
		t.Fatalf("合法改名应发出准确 sftp_rename RPC，got=%+v", renamedReqs)
	}

	// 4. 删除确认流：点击删除 -> 取消不发 RPC -> 再次点击删除 -> 确认发出 terminal_session.sftp_delete。
	if err := tt.Click(m.SshSftpDelete()); err != nil {
		t.Fatalf("点击删除图标失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("/var/log/nginx") && !tt.HasText("/var/log/app.log") {
		t.Fatalf("删除确认弹窗应展示目标远端路径，texts=%v", tt.Texts())
	}
	if err := tt.Click(m.CommonCancel()); err != nil {
		t.Fatalf("取消删除确认弹窗失败: %v", err)
	}
	tt.Frame()
	if len(deletedReqs) != 0 {
		t.Fatalf("取消删除不得发 RPC，got=%+v", deletedReqs)
	}

	if err := tt.Click(m.SshSftpDelete()); err != nil {
		t.Fatalf("再次点击删除图标失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click("ssh-sftp-delete-confirm"); err != nil {
		// 按钮文案匹配 SshSftpDelete，通过 ConfirmLabel 点击确认。
		if err2 := tt.Click(m.SshSftpDelete()); err2 != nil {
			t.Fatalf("点击确认删除按钮失败: %v / %v", err, err2)
		}
	}
	tt.Frame()
	if len(deletedReqs) != 1 || deletedReqs[0].ConnectionID != "conn-sftp" {
		t.Fatalf("确认删除应发送准确 sftp_delete 请求，got=%+v", deletedReqs)
	}

	// 6. 再次点击 SFTP 开关收起抽屉。
	if err := tt.Click(m.SshTermSFTP()); err != nil {
		t.Fatalf("收起 SFTP 抽屉失败: %v", err)
	}
	tt.Frame()
	if tt.HasText("app.log") {
		t.Fatalf("关闭 SFTP 抽屉后列表应卸载，texts=%v", tt.Texts())
	}
	assertCleanPageSignals(t, tt)
}

func TestSFTPUploadDownloadPickLocalPathAndCancelLateProgressGuard(t *testing.T) {
	h := newFakeSSHPageHarness("win-sftp-xfer")
	var uploadReqs []pluginapi.SSHUploadRequest
	var downloadReqs []pluginapi.SSHDownloadRequest
	var cancelReqs []pluginapi.SSHCancelTransferRequest
	var pickOpts []LocalPathPickOptions
	var dropAuthCalls [][]string

	// 依次模拟：上传取消（空切片）、上传多选两个文件、下载选定目录。
	h.pickQueue = []func(LocalPathPickOptions, func([]string, error)){
		func(opts LocalPathPickOptions, done func([]string, error)) {
			pickOpts = append(pickOpts, opts)
			done(nil, nil)
		},
		func(opts LocalPathPickOptions, done func([]string, error)) {
			pickOpts = append(pickOpts, opts)
			done([]string{"/tmp/deploy.tar.gz", "/tmp/config.yaml"}, nil)
		},
		func(opts LocalPathPickOptions, done func([]string, error)) {
			pickOpts = append(pickOpts, opts)
			done([]string{"/tmp/downloads"}, nil)
		},
	}
	h.authorizeDropFn = func(paths []string) ([]string, error) {
		dropAuthCalls = append(dropAuthCalls, append([]string(nil), paths...))
		return paths, nil
	}

	h.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Sessions: []pluginapi.SSHConnectionRef{
					{ConnectionID: "conn-1", HostID: "h-1", HostName: "prod-1", User: "ops", Addr: "10.0.0.1:22", Connected: true},
					{ConnectionID: "conn-2", HostID: "h-2", HostName: "prod-2", User: "ops", Addr: "10.0.0.2:22", Connected: true},
				},
				ActiveConnectionID: "conn-1",
			}), nil
		case pluginapi.TerminalSessionRPCSFTPList:
			return marshalJSON(pluginapi.SSHFileListResponse{
				ConnectionID: "conn-1",
				Path:         "/srv",
				HomeDir:      "/srv",
				Items: []pluginapi.SSHFileEntry{
					{Name: "release.bin", Path: "/srv/release.bin", IsDir: false, Size: 4096},
				},
				Total: 1,
			}), nil
		case pluginapi.TerminalSessionRPCSFTPUpload:
			var req pluginapi.SSHUploadRequest
			_ = json.Unmarshal(args, &req)
			uploadReqs = append(uploadReqs, req)
			return marshalJSON(pluginapi.SSHTransferView{
				TransferID:   "xf-up-1",
				ConnectionID: req.ConnectionID,
				Direction:    "upload",
				RemotePath:   "/srv/deploy.tar.gz",
				LocalPath:    req.LocalPath,
				BytesDone:    500,
				TotalBytes:   1000,
				State:        transferStateRunning,
			}), nil
		case pluginapi.TerminalSessionRPCSFTPDownload:
			var req pluginapi.SSHDownloadRequest
			_ = json.Unmarshal(args, &req)
			downloadReqs = append(downloadReqs, req)
			return marshalJSON(pluginapi.SSHTransferView{
				TransferID:   "xf-dl-1",
				ConnectionID: req.ConnectionID,
				Direction:    "download",
				RemotePath:   req.RemotePath,
				LocalPath:    req.LocalDir,
				BytesDone:    1024,
				TotalBytes:   4096,
				State:        transferStateRunning,
			}), nil
		case pluginapi.TerminalSessionRPCSFTPCancel:
			var req pluginapi.SSHCancelTransferRequest
			_ = json.Unmarshal(args, &req)
			cancelReqs = append(cancelReqs, req)
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}

	m := locales.In("zh-Hans")
	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(true)
	tt, unmount := mountPageTester(1100, 760, func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reducedSig.Get()}
		})
		theme.Bind(res)
		BuildPage(h.view(), h.deps())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if err := tt.Click(m.SshTermSFTP()); err != nil {
		t.Fatalf("展开 SFTP 抽屉失败: %v", err)
	}
	tt.Frame()

	// 1. 第一次点击上传被用户取消（空路径），绝不发起上传 RPC。
	if err := tt.Click(m.SshSftpUpload()); err != nil {
		t.Fatalf("第一次点击上传失败: %v", err)
	}
	tt.Frame()
	if len(uploadReqs) != 0 {
		t.Fatalf("取消路径拾取不得触发上传 RPC，got=%+v", uploadReqs)
	}

	// 2. 第二次点击上传多选两个本地文件，验证 Multiple=true 与逐个携带手势令牌发起上传。
	if err := tt.Click(m.SshSftpUpload()); err != nil {
		t.Fatalf("第二次点击上传失败: %v", err)
	}
	tt.Frame()
	if len(uploadReqs) != 2 || uploadReqs[0].LocalPath != "/tmp/deploy.tar.gz" || uploadReqs[1].LocalPath != "/tmp/config.yaml" ||
		!strings.HasPrefix(uploadReqs[0].GestureToken, "gtok-") || !strings.HasPrefix(uploadReqs[1].GestureToken, "gtok-") {
		t.Fatalf("多文件上传 RPC 参数或手势令牌不符: %+v", uploadReqs)
	}
	if !tt.HasText("deploy.tar.gz") || !tt.HasText("50%") || !tt.HasText(m.NotifyStatusRunning()) || tt.HasText(transferStateRunning) {
		t.Fatalf("SFTP 传输进度条应显示 xf-up-1 50%% 进度与本地化运行状态，texts=%v", tt.Texts())
	}

	// 3. 另一条连接 conn-2 的传输进度不得污染 conn-1 抽屉。
	h.emit(topicHostTransfer, map[string]any{
		"transfer": pluginapi.SSHTransferView{
			TransferID:   "xf-other-2",
			ConnectionID: "conn-2",
			Direction:    "upload",
			RemotePath:   "/other/secret.bin",
			LocalPath:    "/tmp/secret.bin",
			BytesDone:    900,
			TotalBytes:   1000,
			State:        transferStateRunning,
		},
	})
	tt.Frame()
	if tt.HasText("secret.bin") {
		t.Fatalf("其他连接 conn-2 的传输任务不得出现在 conn-1 SFTP 抽屉中，texts=%v", tt.Texts())
	}

	// 4. 点击取消 xf-up-1 -> 立即锁定 cancelled 终态 -> 随后迟到的 running 进度与旧快照绝不可覆写终态！
	if err := tt.Click(m.CommonCancel()); err != nil {
		t.Fatalf("点击取消传输失败: %v", err)
	}
	tt.Frame()
	if len(cancelReqs) != 1 || cancelReqs[0].TransferID != "xf-up-1" {
		t.Fatalf("取消传输 RPC 不符: %+v", cancelReqs)
	}
	if !tt.HasText(m.ToolStatusCanceled()) || tt.HasText(transferStateCancelled) {
		t.Fatalf("取消后应立即展示本地化已取消终态（不得裸露英文枚举），texts=%v", tt.Texts())
	}

	// 注入迟到 running 事件与过期快照，验证终态不可回退。
	h.emit(topicTransferUpdated, map[string]any{
		"transfer": pluginapi.SSHTransferView{
			TransferID:   "xf-up-1",
			ConnectionID: "conn-1",
			Direction:    "upload",
			RemotePath:   "/srv/deploy.tar.gz",
			LocalPath:    "/tmp/deploy.tar.gz",
			BytesDone:    950,
			TotalBytes:   1000,
			State:        transferStateRunning,
		},
	})
	tt.Frame()
	ws := sshWorkspaces["win:win-sftp-xfer"]
	ws.ApplyState(pluginapi.TerminalSessionStateResponse{
		Sessions: ws.sessions,
		Transfers: []pluginapi.SSHTransferView{{
			TransferID:   "xf-up-1",
			ConnectionID: "conn-1",
			Direction:    "upload",
			RemotePath:   "/srv/deploy.tar.gz",
			LocalPath:    "/tmp/deploy.tar.gz",
			BytesDone:    980,
			TotalBytes:   1000,
			State:        transferStateRunning,
		}},
		ActiveConnectionID: "conn-1",
	})
	tt.Frame()
	if tt.HasText("95%") || tt.HasText("98%") || !tt.HasText(m.ToolStatusCanceled()) || tt.HasText(transferStateCancelled) {
		t.Fatalf("取消后迟到进度或旧快照绝不可覆写已取消终态，texts=%v", tt.Texts())
	}

	// 5. 下载按钮触发目录选择（directory=true）并发起 terminal_session.sftp_download。
	if err := tt.Click(m.SshSftpDownload()); err != nil {
		t.Fatalf("点击下载按钮失败: %v", err)
	}
	tt.Frame()
	if len(pickOpts) != 3 || pickOpts[0].Directory || !pickOpts[0].Multiple || pickOpts[1].Directory || !pickOpts[1].Multiple || !pickOpts[2].Directory {
		t.Fatalf("PickLocalPaths 选项序列不符，got=%+v", pickOpts)
	}
	if len(downloadReqs) != 1 || downloadReqs[0].RemotePath != "/srv/release.bin" || downloadReqs[0].LocalDir != "/tmp/downloads" {
		t.Fatalf("下载请求参数不符: %+v", downloadReqs)
	}
	_ = dropAuthCalls
	assertCleanPageSignals(t, tt)
}
