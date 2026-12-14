// terminal_approval_test.go 验证 TOFU 拒连/信任/篡改阻断、AttachTerminal 直连解绑与 RunCommand 强制审批四重二次核验（零 time.Sleep）。
package sshhost

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestTOFUAttachTerminalResizeAndLeaseRevokeUnbind(t *testing.T) {
	srv := startTestSSHServer(t, "s3cr3t")
	unbindCh := make(chan string, 4)
	svc, err := NewService(ServiceOptions{
		DataDir: t.TempDir(),
		OnTerminalUnbind: func(connID string, _ Lease) {
			unbindCh <- connID
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	pub, err := svc.Store().Upsert(HostInput{
		Name: "node-1", Address: srv.host, Port: srv.port, User: "ops", Password: "s3cr3t",
	})
	if err != nil {
		t.Fatal(err)
	}
	lease1 := Lease{PluginID: PluginID, InstanceGen: 1}
	otherLease := Lease{PluginID: "plume.other", InstanceGen: 1}
	ctx := context.Background()

	// 1. 首次未知指纹必须拒连并返回 HostKeyUnknownError。
	_, err = svc.Connect(ctx, lease1, pub.ID, ConnectOptions{})
	var unk *HostKeyUnknownError
	if !errors.As(err, &unk) || unk.Fingerprint != srv.fp {
		t.Fatalf("首次未知主机应返回 HostKeyUnknownError(%s)，got=%v", srv.fp, err)
	}

	// 2. 核对指纹信任后建连成功。
	ls, err := svc.Connect(ctx, lease1, pub.ID, ConnectOptions{
		Cols: 80, Rows: 24,
		AcceptUnknown: func(_, _, fp string) bool { return fp == srv.fp },
	})
	if err != nil {
		t.Fatalf("信任指纹后建连失败: %v", err)
	}

	// 3. 跨租约 AttachTerminal 必须拒绝。
	if _, err := svc.AttachTerminal(ctx, otherLease, ls.ID); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("跨租约 AttachTerminal 应返回 ErrLeaseMismatch，got=%v", err)
	}

	// 4. 合法 AttachTerminal 验证 PTY 回显与 WindowChange 尺寸同步。
	att, err := svc.AttachTerminal(ctx, lease1, ls.ID)
	if err != nil {
		t.Fatalf("AttachTerminal 失败: %v", err)
	}
	localDetachCh := make(chan struct{}, 1)
	att.OnDetach(func() { localDetachCh <- struct{}{} })

	if _, err := att.PTY.Write([]byte("hello-pty")); err != nil {
		t.Fatalf("PTY Write 失败: %v", err)
	}
	buf := make([]byte, 64)
	n, err := att.PTY.Read(buf)
	if err != nil || string(buf[:n]) != "echo:hello-pty" {
		t.Fatalf("PTY 回显异常: n=%d out=%q err=%v", n, string(buf[:n]), err)
	}
	if err := att.PTY.Resize(132, 42); err != nil {
		t.Fatalf("PTY Resize 失败: %v", err)
	}
	select {
	case sz := <-srv.resized:
		if sz != [2]int{132, 42} {
			t.Fatalf("WindowChange 期望 [132 42]，got=%v", sz)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 WindowChange 超时")
	}

	// 4b. 手动 Detach 仅解绑视图而不关闭底层 SSH 连接。
	attManual, err := svc.AttachTerminal(ctx, lease1, ls.ID)
	if err != nil {
		t.Fatalf("二次 AttachTerminal 失败: %v", err)
	}
	attManual.Detach()
	select {
	case <-attManual.Done:
	case <-time.After(2 * time.Second):
		t.Fatal("手动 Detach 后 Done 应立即关闭")
	}
	if !ls.Snapshot().Connected {
		t.Fatal("手动 Detach 不应断开底层 SSH 会话")
	}

	// 5. RevokeLease 立即关闭 PTY、Done 通道并触发解绑回调，且后续 AttachTerminal 拒绝。
	svc.RevokeLease(lease1)
	select {
	case <-att.Done:
	case <-time.After(2 * time.Second):
		t.Fatal("RevokeLease 后 TerminalAttachment.Done 未立即关闭")
	}
	select {
	case <-localDetachCh:
	case <-time.After(2 * time.Second):
		t.Fatal("RevokeLease 后 OnDetach 回调未触发")
	}
	select {
	case gotID := <-unbindCh:
		if gotID != ls.ID {
			t.Fatalf("OnTerminalUnbind ID 期望 %s，got=%s", ls.ID, gotID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RevokeLease 后全局 OnTerminalUnbind 未触发")
	}
	if _, err := att.PTY.Write([]byte("after-revoke")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("租约撤销后 PTY 应已关闭并返回 io.ErrClosedPipe，got=%v", err)
	}
	if _, err := svc.AttachTerminal(ctx, lease1, ls.ID); !errors.Is(err, ErrLeaseRevoked) {
		t.Fatalf("已撤销租约再次 AttachTerminal 应返回 ErrLeaseRevoked，got=%v", err)
	}

	// 6. 服务端轮换公钥后，新世代租约重连必须返回 HostKeyMismatchError。
	srv.rotateHostKey(t)
	lease2 := Lease{PluginID: PluginID, InstanceGen: 2}
	_, err = svc.Connect(ctx, lease2, pub.ID, ConnectOptions{})
	var mis *HostKeyMismatchError
	if !errors.As(err, &mis) {
		t.Fatalf("指纹篡改后建连必须返回 HostKeyMismatchError，got=%v", err)
	}
}

func TestRunCommandApprovalEditVerificationDriftAndLeaseRevoke(t *testing.T) {
	srv := startTestSSHServer(t, "top-secret-host-pw")
	approvalEvent := make(chan struct{}, 32)
	svc, err := NewService(ServiceOptions{
		DataDir: t.TempDir(),
		OnApprovalChange: func() {
			select {
			case approvalEvent <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	pub, err := svc.Store().Upsert(HostInput{
		Name: "app-1", Address: srv.host, Port: srv.port, User: "ops", Password: "top-secret-host-pw",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Store().TrustHostKeyIfAbsent(pub.Endpoint(), "ssh-ed25519", srv.fp); err != nil {
		t.Fatal(err)
	}
	lease := Lease{PluginID: PluginID, InstanceGen: 1}
	ctx := context.Background()
	ls, err := svc.Connect(ctx, lease, pub.ID, ConnectOptions{SkipPTY: true})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 强制审批 + 操作员编辑命令 + 13 字段锁定 + 远端实际执行严格等于 FinalCommand + 输出双层脱敏。
	srv.setExecHandler(func(cmd string, _ <-chan struct{}) (string, int) {
		if strings.Contains(cmd, "huge") {
			return strings.Repeat("Z", 128), 0
		}
		return "ok:" + cmd + " leaked=top-secret-host-pw Bearer eyJhbGciOiJIUzI1NiJ9.payload12345.sig1234567890", 0
	})

	type runOut struct {
		res RunCommandResult
		err error
	}
	resCh := make(chan runOut, 1)
	go func() {
		r, e := svc.RunCommand(ctx, RunCommandRequest{
			Lease:        lease,
			CallID:       "call-01",
			SessionID:    "ops-chat-1",
			ConnectionID: ls.ID,
			Command:      "rm -rf /tmp/danger",
		})
		resCh <- runOut{res: r, err: e}
	}()

	var pending []ApprovalRequest
	waitUntil(t, 2*time.Second, "审批单入队", func() bool {
		pending = svc.Gate().Pending()
		return len(pending) == 1
	})
	req := pending[0]
	if req.ApprovalID == "" || req.CallID != "call-01" || !req.Lease.Matches(lease) ||
		req.SessionID != "ops-chat-1" || req.ConnectionID != ls.ID || req.HostID != pub.ID ||
		req.HostName != "app-1" || req.User != "ops" || req.Addr != pub.Endpoint() ||
		req.Fingerprint != srv.fp || req.ProposedCommand != "rm -rf /tmp/danger" || req.CreatedAt == 0 {
		t.Fatalf("ApprovalRequest 锁定字段不完整: %+v", req)
	}
	if !svc.ResolveApproval(req.ApprovalID, ApprovalDecision{Approved: true, EditedCommand: "ls -la /tmp"}) {
		t.Fatal("ResolveApproval 应返回 true")
	}

	got := <-resCh
	if got.err != nil || got.res.Status != "ok" {
		t.Fatalf("编辑命令批准执行失败: res=%+v err=%v", got.res, got.err)
	}
	if got.res.ExecutedCommand != "ls -la /tmp" || got.res.Approval.FinalCommand != "ls -la /tmp" {
		t.Fatalf("最终执行命令未锁定编辑值: %+v", got.res)
	}
	select {
	case ranCmd := <-srv.execCmds:
		if ranCmd != "ls -la /tmp" {
			t.Fatalf("远端实际执行命令期望 ls -la /tmp，got=%q", ranCmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未捕获远端 exec 命令")
	}
	if strings.Contains(got.res.Output, "top-secret-host-pw") || strings.Contains(got.res.Output, "eyJhbGciOiJIUzI1NiJ9") {
		t.Fatalf("命令输出双层脱敏失败: %q", got.res.Output)
	}
	if !strings.Contains(got.res.Output, "[REDACTED]") || !strings.Contains(got.res.Output, "[secret]") {
		t.Fatalf("期望同时命中主机密码与通用密钥脱敏占位符: %q", got.res.Output)
	}
	rec, ok := svc.ApprovalRecord(req.ApprovalID)
	if !ok || rec.Status != ApprovalApproved || rec.FinalCommand != "ls -la /tmp" || rec.CallID != "call-01" {
		t.Fatalf("ApprovalRecord 锁定异常: ok=%v rec=%+v", ok, rec)
	}

	// 2. 输出超限标记 Unknown(output_limit)。
	go func() {
		r, e := svc.RunCommand(ctx, RunCommandRequest{
			Lease: lease, ConnectionID: ls.ID, Command: "cat huge", MaxBytes: 32,
		})
		resCh <- runOut{res: r, err: e}
	}()
	waitUntil(t, 2*time.Second, "huge 审批入队", func() bool {
		pending = svc.Gate().Pending()
		return len(pending) == 1
	})
	svc.ResolveApproval(pending[0].ApprovalID, ApprovalDecision{Approved: true})
	hugeOut := <-resCh
	<-srv.execCmds
	if hugeOut.err != nil || !hugeOut.res.Unknown || hugeOut.res.UnknownWhy != "output_limit" || hugeOut.res.Status != "unknown" {
		t.Fatalf("输出超限应标为 unknown/output_limit: %+v err=%v", hugeOut.res, hugeOut.err)
	}

	// 3. 审批期间发生身份/指纹漂移 -> 批准后发前二次核验必须中止且绝不向远端发包。
	go func() {
		r, e := svc.RunCommand(ctx, RunCommandRequest{
			Lease: lease, ConnectionID: ls.ID, Command: "whoami",
		})
		resCh <- runOut{res: r, err: e}
	}()
	waitUntil(t, 2*time.Second, "drift 审批入队", func() bool {
		pending = svc.Gate().Pending()
		return len(pending) == 1
	})
	if err := svc.Store().TrustHostKey(pub.Endpoint(), "ssh-ed25519", "SHA256:tampered-fp"); err != nil {
		t.Fatal(err)
	}
	svc.ResolveApproval(pending[0].ApprovalID, ApprovalDecision{Approved: true})
	driftOut := <-resCh
	if !errors.Is(driftOut.err, ErrIdentityChanged) || driftOut.res.Status != "denied" {
		t.Fatalf("指纹漂移后必须中止并返回 ErrIdentityChanged，got res=%+v err=%v", driftOut.res, driftOut.err)
	}
	select {
	case leakedCmd := <-srv.execCmds:
		t.Fatalf("身份漂移被拦截后绝不得向远端执行命令: %q", leakedCmd)
	default:
	}
	if err := svc.Store().TrustHostKey(pub.Endpoint(), "ssh-ed25519", srv.fp); err != nil {
		t.Fatal(err)
	}

	// 3b. Disconnect 立即拒绝并唤醒指向该连接的滞留审批单。
	lsDisc, err := svc.Connect(ctx, lease, pub.ID, ConnectOptions{SkipPTY: true})
	if err != nil {
		t.Fatal(err)
	}
	discCh := make(chan runOut, 1)
	go func() {
		r, e := svc.RunCommand(ctx, RunCommandRequest{
			Lease: lease, ConnectionID: lsDisc.ID, Command: "id",
		})
		discCh <- runOut{res: r, err: e}
	}()
	waitUntil(t, 2*time.Second, "disconnect 审批入队", func() bool {
		pending = svc.Gate().Pending()
		return len(pending) == 1
	})
	if err := svc.Disconnect(lease, lsDisc.ID); err != nil {
		t.Fatalf("Disconnect 失败: %v", err)
	}
	discOut := <-discCh
	if !errors.Is(discOut.err, ErrApprovalDenied) || discOut.res.Status != "denied" {
		t.Fatalf("Disconnect 应拒绝并唤醒审批单: res=%+v err=%v", discOut.res, discOut.err)
	}

	// 3c. 远端命令执行期上下文取消（通道门控，零 sleep）-> 标记 unknown/timeout。
	execStarted := make(chan struct{})
	srv.setExecHandler(func(_ string, abort <-chan struct{}) (string, int) {
		close(execStarted)
		<-abort
		return "partial", 0
	})
	cancelCtx, cancelExec := context.WithCancel(ctx)
	go func() {
		r, e := svc.RunCommand(cancelCtx, RunCommandRequest{
			Lease: lease, ConnectionID: ls.ID, Command: "tail -f /var/log/syslog",
		})
		resCh <- runOut{res: r, err: e}
	}()
	waitUntil(t, 2*time.Second, "cancel-exec 审批入队", func() bool {
		pending = svc.Gate().Pending()
		return len(pending) == 1
	})
	svc.ResolveApproval(pending[0].ApprovalID, ApprovalDecision{Approved: true})
	select {
	case <-execStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("等待远端慢命令启动超时")
	}
	cancelExec()
	cancelOut := <-resCh
	<-srv.execCmds
	if cancelOut.err != nil || !cancelOut.res.Unknown || cancelOut.res.UnknownWhy != "timeout" {
		t.Fatalf("命令执行期取消应标记 unknown/timeout: res=%+v err=%v", cancelOut.res, cancelOut.err)
	}

	// 4. 审批挂起期间触发 RevokeLease -> 立即拒绝并唤醒滞留审批单。
	go func() {
		r, e := svc.RunCommand(ctx, RunCommandRequest{
			Lease: lease, ConnectionID: ls.ID, Command: "uptime",
		})
		resCh <- runOut{res: r, err: e}
	}()
	waitUntil(t, 2*time.Second, "revoke 审批入队", func() bool {
		pending = svc.Gate().Pending()
		return len(pending) == 1
	})
	svc.RevokeLease(lease)
	revokeOut := <-resCh
	if !errors.Is(revokeOut.err, ErrLeaseRevoked) || !errors.Is(revokeOut.err, ErrApprovalDenied) {
		t.Fatalf("RevokeLease 应立即拒绝并唤醒审批单: res=%+v err=%v", revokeOut.res, revokeOut.err)
	}
	if svc.Gate().PendingCount() != 0 {
		t.Fatalf("RevokeLease 后审批队列应清空，got=%d", svc.Gate().PendingCount())
	}
}

func TestRunCommandApprovalTOCTOURemoteDropAndCrossLeaseResolve(t *testing.T) {
	srv := startTestSSHServer(t, "pw")
	svc, err := NewService(ServiceOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	pub, err := svc.Store().Upsert(HostInput{
		Name: "toctou-node", Address: srv.host, Port: srv.port, User: "ops", Password: "pw",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Store().TrustHostKeyIfAbsent(pub.Endpoint(), "ssh-ed25519", srv.fp); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	lease1 := Lease{PluginID: PluginID, InstanceGen: 1}
	lease2 := Lease{PluginID: PluginID, InstanceGen: 2}
	otherPlugin := Lease{PluginID: "plume.other", InstanceGen: 1}

	ls, err := svc.Connect(ctx, lease1, pub.ID, ConnectOptions{SkipPTY: true})
	if err != nil {
		t.Fatal(err)
	}

	type runOut struct {
		res RunCommandResult
		err error
	}

	// 1. ResolveApprovalForLease 跨插件与跨世代拒绝，不破坏原审批单，归属租约可正常批准执行。
	resCh := make(chan runOut, 1)
	go func() {
		r, e := svc.RunCommand(ctx, RunCommandRequest{
			Lease: lease1, ConnectionID: ls.ID, Command: "uname -s",
		})
		resCh <- runOut{res: r, err: e}
	}()
	var pending []ApprovalRequest
	waitUntil(t, 2*time.Second, "跨租约审批单入队", func() bool {
		pending = svc.Gate().Pending()
		return len(pending) == 1
	})
	aprID := pending[0].ApprovalID

	if ok, rerr := svc.ResolveApprovalForLease(otherPlugin, aprID, ApprovalDecision{Approved: true}); ok || !errors.Is(rerr, ErrLeaseMismatch) {
		t.Fatalf("跨插件 ResolveApprovalForLease 必须返回 ErrLeaseMismatch，got ok=%v err=%v", ok, rerr)
	}
	if ok, rerr := svc.ResolveApprovalForLease(lease2, aprID, ApprovalDecision{Approved: true}); ok || !errors.Is(rerr, ErrLeaseMismatch) {
		t.Fatalf("跨世代 ResolveApprovalForLease 必须返回 ErrLeaseMismatch，got ok=%v err=%v", ok, rerr)
	}
	if svc.Gate().PendingCount() != 1 {
		t.Fatalf("越权裁决失败后待批单必须保持完好，got=%d", svc.Gate().PendingCount())
	}
	if ok, rerr := svc.ResolveApprovalForLease(lease1, aprID, ApprovalDecision{Approved: true}); !ok || rerr != nil {
		t.Fatalf("归属租约 ResolveApprovalForLease 应成功，got ok=%v err=%v", ok, rerr)
	}
	got := <-resCh
	if got.err != nil || got.res.Status != "ok" {
		t.Fatalf("归属租约批准后执行失败: res=%+v err=%v", got.res, got.err)
	}

	// 2. 等待审批期间远端掉线（TCP 断开触发 ls.Close）-> 立即移除待批单并唤醒返回 ErrApprovalDenied。
	go func() {
		r, e := svc.RunCommand(ctx, RunCommandRequest{
			Lease: lease1, ConnectionID: ls.ID, Command: "hostname",
		})
		resCh <- runOut{res: r, err: e}
	}()
	waitUntil(t, 2*time.Second, "远端掉线审批单入队", func() bool {
		pending = svc.Gate().Pending()
		return len(pending) == 1
	})
	srv.dropActiveConns()
	select {
	case dropOut := <-resCh:
		if !errors.Is(dropOut.err, ErrApprovalDenied) || dropOut.res.Status != "denied" {
			t.Fatalf("远端掉线应立即拒绝并唤醒审批单，got res=%+v err=%v", dropOut.res, dropOut.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("远端掉线后 RunCommand 审批未及时唤醒")
	}
	if svc.Gate().PendingCount() != 0 {
		t.Fatalf("远端掉线后审批队列应为空，got=%d", svc.Gate().PendingCount())
	}

	// 3. TOCTOU 窗口闭环：在 requireLiveSession 之后、requestCommandApproval 入队前发生 Disconnect/RevokeLease，
	// 均必须立即移除待批单并返回拒绝，绝不永久挂起。
	lsDisc, err := svc.Connect(ctx, lease1, pub.ID, ConnectOptions{SkipPTY: true})
	if err != nil {
		t.Fatal(err)
	}
	snapDisc := lsDisc.Snapshot()
	if err := svc.Disconnect(lease1, lsDisc.ID); err != nil {
		t.Fatal(err)
	}
	decDisc, _, errDisc := svc.requestCommandApproval(ctx, lease1, lsDisc, snapDisc, ApprovalRequest{
		Lease: lease1, ConnectionID: snapDisc.ConnectionID, HostID: snapDisc.HostID,
		HostName: snapDisc.Name, User: snapDisc.User, Addr: snapDisc.Addr,
		Fingerprint: snapDisc.Fingerprint, ProposedCommand: "ls",
	})
	if errDisc != nil || decDisc.Approved || svc.Gate().PendingCount() != 0 {
		t.Fatalf("Disconnect 窗口复核应立即拒绝且零残留: dec=%+v err=%v pending=%d", decDisc, errDisc, svc.Gate().PendingCount())
	}

	lsRev, err := svc.Connect(ctx, lease1, pub.ID, ConnectOptions{SkipPTY: true})
	if err != nil {
		t.Fatal(err)
	}
	snapRev := lsRev.Snapshot()
	svc.RevokeLease(lease1)
	decRev, _, errRev := svc.requestCommandApproval(ctx, lease1, lsRev, snapRev, ApprovalRequest{
		Lease: lease1, ConnectionID: snapRev.ConnectionID, HostID: snapRev.HostID,
		HostName: snapRev.Name, User: snapRev.User, Addr: snapRev.Addr,
		Fingerprint: snapRev.Fingerprint, ProposedCommand: "ls",
	})
	if errRev != nil || decRev.Approved || !svc.IsLeaseRevoked(lease1) || svc.Gate().PendingCount() != 0 {
		t.Fatalf("RevokeLease 窗口复核应立即拒绝且零残留: dec=%+v err=%v pending=%d", decRev, errRev, svc.Gate().PendingCount())
	}
	if ok, rerr := svc.ResolveApprovalForLease(lease1, "any-id", ApprovalDecision{Approved: true}); ok || !errors.Is(rerr, ErrLeaseRevoked) {
		t.Fatalf("已撤销租约调用 ResolveApprovalForLease 应返回 ErrLeaseRevoked，got ok=%v err=%v", ok, rerr)
	}
}

func TestKeyboardInteractiveHardeningAndIPv6Endpoint(t *testing.T) {
	if got := JoinEndpoint("::1", 22); got != "[::1]:22" {
		t.Fatalf("IPv6 JoinEndpoint 异常: %q", got)
	}
	if got := JoinEndpoint("[::1]", 2222); got != "[::1]:2222" {
		t.Fatalf("带括号 IPv6 JoinEndpoint 异常: %q", got)
	}

	// 验证 KeyboardInteractive 拒绝回显提问并防止泄露密码。
	var leaked atomic.Bool
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	fp := ssh.FingerprintSHA256(signer.PublicKey())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(raw net.Conn) {
				defer func() { _ = raw.Close() }()
				scfg := &ssh.ServerConfig{
					KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
						ans, cerr := client("ops", "", []string{"Token:"}, []bool{true})
						if cerr == nil && len(ans) > 0 && ans[0] == "kbd-pw" {
							leaked.Store(true)
						}
						return nil, errors.New("rejected")
					},
				}
				scfg.AddHostKey(signer)
				_, _, _, _ = ssh.NewServerConn(raw, scfg)
			}(c)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pub, err := st.Upsert(HostInput{Name: "kbd", Address: host, Port: port, User: "ops", Password: "kbd-pw"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TrustHostKeyIfAbsent(pub.Endpoint(), "ssh-ed25519", fp); err != nil {
		t.Fatal(err)
	}
	pool := NewPool(st)
	defer pool.CloseAll()

	_, cerr := pool.Connect(context.Background(), Lease{PluginID: PluginID, InstanceGen: 1}, pub.ID, ConnectOptions{
		SkipPTY:     true,
		DialTimeout: 2 * time.Second,
	})
	if cerr == nil || leaked.Load() {
		t.Fatalf("回显键盘交互挑战必须被拒绝且零密码泄露: err=%v leaked=%v", cerr, leaked.Load())
	}
}
