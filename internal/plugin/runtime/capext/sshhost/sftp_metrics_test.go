// sftp_metrics_test.go 验证本地路径手势授权守卫、SFTP 禁传目录/FIFO/流式有界进度/中途取消/租约撤销与失焦零发包监控（零 time.Sleep）。
package sshhost

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalPathAuthorizationGuardAndSymlinkEscapeBlocked(t *testing.T) {
	svc, err := NewService(ServiceOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	authDir := t.TempDir()
	outsideDir := t.TempDir()
	allowedFile := filepath.Join(authDir, "ok.txt")
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(allowedFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 相对路径、控制字符均必须拒绝。
	if err := svc.AuthorizeLocalFile(PluginID, "relative/path.txt"); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("相对路径授权应拒绝，got=%v", err)
	}
	if err := svc.AuthorizeLocalDir(PluginID, authDir+"\x00bad"); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("含控制字符目录授权应拒绝，got=%v", err)
	}
	if err := svc.AuthorizeLocalFile(PluginID, authDir); !errors.Is(err, ErrFolderUploadBlocked) {
		t.Fatalf("将目录当作文件授权应返回 ErrFolderUploadBlocked，got=%v", err)
	}

	if err := svc.AuthorizeLocalDir(PluginID, authDir); err != nil {
		t.Fatalf("AuthorizeLocalDir 失败: %v", err)
	}

	// 合法文件通过，跨插件越权与目录穿越拒绝。
	if _, err := svc.ValidateAuthorizedFile(PluginID, allowedFile); err != nil {
		t.Fatalf("已授权目录下合法文件应通过，got=%v", err)
	}
	if _, err := svc.ValidateAuthorizedFile("plume.other", allowedFile); !errors.Is(err, ErrPathNotAuthorized) {
		t.Fatalf("跨插件访问必须返回 ErrPathNotAuthorized，got=%v", err)
	}
	if _, err := svc.ValidateAuthorizedFile(PluginID, outsideFile); !errors.Is(err, ErrPathNotAuthorized) {
		t.Fatalf("目录外文件必须返回 ErrPathNotAuthorized，got=%v", err)
	}
	traversal := filepath.Join(authDir, "..", filepath.Base(outsideDir), "secret.txt")
	if _, err := svc.ValidateAuthorizedFile(PluginID, traversal); !errors.Is(err, ErrPathNotAuthorized) {
		t.Fatalf(".. 目录穿越必须返回 ErrPathNotAuthorized，got=%v", err)
	}

	// 符号链接逃逸（授权目录内软链指向目录外文件或目录）必须严格拒绝。
	if runtime.GOOS != "windows" {
		linkFile := filepath.Join(authDir, "escape.txt")
		if err := os.Symlink(outsideFile, linkFile); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.ValidateAuthorizedFile(PluginID, linkFile); !errors.Is(err, ErrPathNotAuthorized) {
			t.Fatalf("文件软链逃逸必须返回 ErrPathNotAuthorized，got=%v", err)
		}
		linkDir := filepath.Join(authDir, "escape-dir")
		if err := os.Symlink(outsideDir, linkDir); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.ValidateAuthorizedFile(PluginID, filepath.Join(linkDir, "secret.txt")); !errors.Is(err, ErrPathNotAuthorized) {
			t.Fatalf("目录软链逃逸读取文件必须返回 ErrPathNotAuthorized，got=%v", err)
		}
		if _, err := svc.ValidateAuthorizedDir(PluginID, linkDir); !errors.Is(err, ErrPathNotAuthorized) {
			t.Fatalf("目录软链逃逸下载目录必须返回 ErrPathNotAuthorized，got=%v", err)
		}
	}
}

func TestSFTPStreamingTransfersThrottleCancelAndLeaseRevoke(t *testing.T) {
	srv := startTestSSHServer(t, "pw")
	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}

	svc, err := NewService(ServiceOptions{
		DataDir:                  t.TempDir(),
		TransferProgressInterval: 50 * time.Millisecond,
		Clock:                    nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	pub, err := svc.Store().Upsert(HostInput{
		Name: "sftp-1", Address: srv.host, Port: srv.port, User: "ops", Password: "pw",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Store().TrustHostKeyIfAbsent(pub.Endpoint(), "ssh-ed25519", srv.fp); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	lease1 := Lease{PluginID: PluginID, InstanceGen: 1}
	ls, err := svc.Connect(ctx, lease1, pub.ID, ConnectOptions{SkipPTY: true})
	if err != nil {
		t.Fatal(err)
	}

	// 1. SFTP 基础操作：HomeDir / ListDir / Rename / 仅删空目录拒绝非空目录。
	home, err := svc.SFTPHomeDir(ctx, lease1, ls.ID)
	if err != nil || home != "/" {
		t.Fatalf("SFTPHomeDir 期望 /，got=%q err=%v", home, err)
	}
	_ = os.MkdirAll(filepath.Join(srv.sftpRoot, "nonempty"), 0o755)
	_ = os.WriteFile(filepath.Join(srv.sftpRoot, "nonempty", "a.txt"), []byte("x"), 0o600)
	_ = os.MkdirAll(filepath.Join(srv.sftpRoot, "emptydir"), 0o755)
	if err := svc.SFTPDelete(ctx, lease1, ls.ID, "/nonempty", true); !errors.Is(err, ErrNotEmptyDir) {
		t.Fatalf("非空目录应返回 ErrNotEmptyDir，got=%v", err)
	}
	if err := svc.SFTPDelete(ctx, lease1, ls.ID, "/emptydir", true); err != nil {
		t.Fatalf("空目录删除失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srv.sftpRoot, "v1..2.tar.gz"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	ents, err := svc.SFTPListDir(ctx, lease1, ls.ID, "/")
	if err != nil || len(ents) < 2 {
		t.Fatalf("SFTPListDir 异常: ents=%+v err=%v", ents, err)
	}
	if err := svc.SFTPRename(ctx, lease1, ls.ID, "/v1..2.tar.gz", "/v1..3.tar.gz"); err != nil {
		t.Fatalf("SFTPRename 失败: %v", err)
	}
	if err := svc.SFTPDelete(ctx, lease1, ls.ID, "/v1..3.tar.gz", false); err != nil {
		t.Fatalf("SFTPDelete 文件失败: %v", err)
	}
	for _, bad := range []string{"", ".", "..", "../escape", `a\b`, "bad\x00name"} {
		if IsSafeEntryName(bad) {
			t.Fatalf("IsSafeEntryName(%q) 应返回 false", bad)
		}
	}
	if !IsSafeEntryName("v1..2.tar.gz") {
		t.Fatal("IsSafeEntryName 不应误杀合法双点文件名")
	}

	// 2. 未授权本地路径严格返回 ErrPathNotAuthorized；目录与 FIFO 禁传。
	upDir := t.TempDir()
	dlDir := t.TempDir()
	bigPayload := bytes.Repeat([]byte("0123456789abcdef"), 16*1024) // 256 KiB = 8 chunks
	bigFile := filepath.Join(upDir, "payload.bin")
	if err := os.WriteFile(bigFile, bigPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StartUpload(ctx, lease1, ls.ID, bigFile, "/", nil); !errors.Is(err, ErrPathNotAuthorized) {
		t.Fatalf("未授权上传应返回 ErrPathNotAuthorized，got=%v", err)
	}
	if _, err := svc.StartDownload(ctx, lease1, ls.ID, "/payload.bin", dlDir, nil); !errors.Is(err, ErrPathNotAuthorized) {
		t.Fatalf("未授权下载目录应返回 ErrPathNotAuthorized，got=%v", err)
	}

	if err := svc.AuthorizeLocalDir(lease1.PluginID, upDir); err != nil {
		t.Fatal(err)
	}
	if err := svc.AuthorizeLocalDir(lease1.PluginID, dlDir); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StartUpload(ctx, lease1, ls.ID, upDir, "/", nil); !errors.Is(err, ErrFolderUploadBlocked) {
		t.Fatalf("上传目录必须返回 ErrFolderUploadBlocked，got=%v", err)
	}
	if runtime.GOOS != "windows" {
		fifoPath := filepath.Join(upDir, "named.pipe")
		if merr := mkfifoForTest(fifoPath, 0o600); merr == nil {
			if _, err := svc.StartUpload(ctx, lease1, ls.ID, fifoPath, "/", nil); !errors.Is(err, ErrNonRegularUploadBlocked) {
				t.Fatalf("上传 FIFO 必须返回 ErrNonRegularUploadBlocked，got=%v", err)
			}
		}
	}

	// 3. 流式上传有界频率节流（固定虚拟时钟下 8 个 chunk 仅发出 1 次运行中进度 + 1 次立即终态）。
	var upEventsMu sync.Mutex
	var upEvents []TransferSnapshot
	upInit, err := svc.StartUpload(ctx, lease1, ls.ID, bigFile, "/", func(sp TransferSnapshot) {
		upEventsMu.Lock()
		upEvents = append(upEvents, sp)
		upEventsMu.Unlock()
	})
	if err != nil {
		t.Fatalf("StartUpload 失败: %v", err)
	}
	upFinal, err := svc.WaitTransfer(ctx, upInit.TransferID)
	if err != nil || upFinal.State != TransferCompleted || upFinal.BytesDone != int64(len(bigPayload)) {
		t.Fatalf("上传终态异常: snap=%+v err=%v", upFinal, err)
	}
	upEventsMu.Lock()
	eventCnt := len(upEvents)
	lastEvent := upEvents[eventCnt-1]
	upEventsMu.Unlock()
	if eventCnt > 2 || lastEvent.State != TransferCompleted {
		t.Fatalf("50ms 节流下 8 块上传应合并为 <=2 次回调且末条为终态，got count=%d last=%+v", eventCnt, lastEvent)
	}

	// 4. 下载双次并发验证 O_EXCL 原子防重名 + ListTransfers / GetTransfer。
	d1, err := svc.StartDownload(ctx, lease1, ls.ID, "/payload.bin", dlDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := svc.StartDownload(ctx, lease1, ls.ID, "/payload.bin", dlDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	df1, err := svc.WaitTransfer(ctx, d1.TransferID)
	if err != nil || df1.State != TransferCompleted {
		t.Fatalf("下载 1 失败: %+v err=%v", df1, err)
	}
	df2, err := svc.WaitTransfer(ctx, d2.TransferID)
	if err != nil || df2.State != TransferCompleted {
		t.Fatalf("下载 2 失败: %+v err=%v", df2, err)
	}
	if df1.LocalPath == df2.LocalPath {
		t.Fatalf("并发重名下载绝不得覆盖同一路径: %s", df1.LocalPath)
	}
	if gotSnap, ok := svc.GetTransfer(lease1, d1.TransferID); !ok || gotSnap.TotalBytes != int64(len(bigPayload)) {
		t.Fatalf("GetTransfer 异常: ok=%v snap=%+v", ok, gotSnap)
	}
	if list := svc.ListTransfers(lease1, ls.ID); len(list) != 3 {
		t.Fatalf("ListTransfers 期望 3 条，got=%d", len(list))
	}

	// 5. 中途 CancelTransfer（通过 chunk 1 通道门控，零 time.Sleep）。
	firstWriteSeen := make(chan struct{})
	releaseWrite := make(chan struct{})
	var writeOnce sync.Once
	srv.setSFTPHooks(func(offset int64, _ int) {
		if offset > 0 {
			writeOnce.Do(func() { close(firstWriteSeen) })
			<-releaseWrite
		}
	}, nil)

	cancelInit, err := svc.StartUpload(ctx, lease1, ls.ID, bigFile, "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstWriteSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("等待上传进入第 2 块超时")
	}
	if err := svc.CancelTransfer(lease1, cancelInit.TransferID); err != nil {
		t.Fatalf("CancelTransfer 失败: %v", err)
	}
	close(releaseWrite)
	cancelFinal, err := svc.WaitTransfer(ctx, cancelInit.TransferID)
	if err != nil || cancelFinal.State != TransferCanceled || string(cancelFinal.State) != "cancelled" {
		t.Fatalf("中途取消应进入 TransferCanceled(\"cancelled\")，got=%+v err=%v", cancelFinal, err)
	}

	// 6. 在途下载时 RevokeLease -> 立即取消传输并关闭会话。
	firstReadSeen := make(chan struct{})
	releaseRead := make(chan struct{})
	var readOnce sync.Once
	srv.setSFTPHooks(nil, func(offset int64, _ int) {
		if offset > 0 {
			readOnce.Do(func() { close(firstReadSeen) })
			<-releaseRead
		}
	})
	revInit, err := svc.StartDownload(ctx, lease1, ls.ID, "/payload.bin", dlDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstReadSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("等待下载进入第 2 块超时")
	}
	svc.RevokeLease(lease1)
	close(releaseRead)
	revFinal, err := svc.WaitTransfer(ctx, revInit.TransferID)
	if err != nil || revFinal.State != TransferCanceled || string(revFinal.State) != "cancelled" {
		t.Fatalf("RevokeLease 必须取消在途下载并置为 \"cancelled\"，got=%+v err=%v", revFinal, err)
	}
	if ls.Snapshot().Connected {
		t.Fatal("RevokeLease 后连接必须关闭")
	}

	// 7. SFTP reqID 失配必须立刻返回 ErrSFTPReqIDMismatch。
	assertSFTPReqIDMismatch(t, ctx)
}

func assertSFTPReqIDMismatch(t *testing.T, ctx context.Context) {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	go func() {
		defer func() { _ = s2cW.Close(); _ = c2sR.Close() }()
		readPkt := func() ([]byte, error) {
			var hdr [4]byte
			if _, err := io.ReadFull(c2sR, hdr[:]); err != nil {
				return nil, err
			}
			buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
			_, err := io.ReadFull(c2sR, buf)
			return buf, err
		}
		writePkt := func(pkt []byte) {
			var hdr [4]byte
			binary.BigEndian.PutUint32(hdr[:], uint32(len(pkt)))
			_, _ = s2cW.Write(hdr[:])
			_, _ = s2cW.Write(pkt)
		}
		if _, err := readPkt(); err != nil {
			return
		}
		var ver [5]byte
		ver[0] = fxpVersion
		binary.BigEndian.PutUint32(ver[1:5], 3)
		writePkt(ver[:])

		pkt, err := readPkt()
		if err != nil || len(pkt) < 5 {
			return
		}
		reqID := binary.BigEndian.Uint32(pkt[1:5])
		var badResp []byte
		badResp = append(badResp, fxpStatus)
		badResp = binary.BigEndian.AppendUint32(badResp, reqID+42)
		badResp = binary.BigEndian.AppendUint32(badResp, fxOK)
		badResp = appendStr(badResp, "ok")
		badResp = appendStr(badResp, "en")
		writePkt(badResp)
	}()

	cli, err := NewSFTPFromPipes(ctx, s2cR, c2sW, func() error {
		_ = c2sW.Close()
		_ = s2cR.Close()
		return nil
	})
	if err != nil {
		t.Fatalf("SFTP 管道握手失败: %v", err)
	}
	if _, err := cli.HomeDir(ctx); !errors.Is(err, ErrSFTPReqIDMismatch) {
		t.Fatalf("reqID 不匹配应返回 ErrSFTPReqIDMismatch，got=%v", err)
	}
}

type probeMetricsExecutor struct {
	id       string
	calls    *atomic.Int32
	sampled  chan struct{}
	cpuTotal uint64
}

func (p *probeMetricsExecutor) SessionID() string { return p.id }

func (p *probeMetricsExecutor) Sample(_ context.Context, _ string) (string, error) {
	n := p.calls.Add(1)
	select {
	case p.sampled <- struct{}{}:
	default:
	}
	if n == 1 {
		return "__CPU__\ncpu 100 0 50 850 0\n__MEM__\nMemTotal: 1000 kB\nMemAvailable: 400 kB\n__DISK__\n/dev/sda 1000 300 700 30% /\n__NET__\neth0: 1024 0 0 0 0 0 0 0 2048 0 0 0 0 0 0 0\n", nil
	}
	return "__CPU__\ncpu 200 0 100 900 0\n__MEM__\nMemTotal: 1000 kB\nMemAvailable: 300 kB\n__DISK__\n/dev/sda 1000 350 650 35% /\n__NET__\neth0: 2048 0 0 0 0 0 0 0 4096 0 0 0 0 0 0 0\n", nil
}

func TestMetricsPollerPauseZeroPacketsAndResume(t *testing.T) {
	updateCh := make(chan MetricsSnapshot, 8)
	svc, err := NewService(ServiceOptions{
		DataDir:         t.TempDir(),
		MetricsInterval: 5 * time.Millisecond,
		OnMetricsUpdate: func(_ string, snap MetricsSnapshot) {
			select {
			case updateCh <- snap:
			default:
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	lease := Lease{PluginID: PluginID, InstanceGen: 1}
	var calls atomic.Int32
	sampled := make(chan struct{}, 16)
	exec := &probeMetricsExecutor{id: "conn-metrics-1", calls: &calls, sampled: sampled}

	if err := svc.SetMetricsExecutor(lease, exec); err != nil {
		t.Fatal(err)
	}

	// 1. 初始暂停态：零发包。
	if !svc.MetricsPaused() {
		t.Fatal("初始应为暂停态")
	}
	if svc.PollMetricsOnce(context.Background()) || calls.Load() != 0 {
		t.Fatalf("暂停态下不应发包，calls=%d", calls.Load())
	}

	// 2. 启动后台周期轮询并保持暂停态，验证实时探针与暂停门控均零发包。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.StartMetrics(ctx)

	var focused atomic.Bool
	focused.Store(false)
	svc.SetMetricsActiveProbe(func() bool { return focused.Load() })
	if err := svc.SetMetricsActive(lease, true, exec.id); err != nil {
		t.Fatal(err)
	}
	if !svc.MetricsPaused() {
		t.Fatal("实时探针返回 false 时 MetricsPaused 必须为 true")
	}
	if svc.PollMetricsOnce(ctx) || calls.Load() != 0 {
		t.Fatalf("探针为 false 时严禁发包，calls=%d", calls.Load())
	}

	// 3. 恢复焦点 -> 后台周期轮询自动触发并产出指标快照。
	focused.Store(true)
	if svc.MetricsPaused() {
		t.Fatal("恢复焦点后 MetricsPaused 应为 false")
	}
	select {
	case <-sampled:
	case <-time.After(2 * time.Second):
		t.Fatal("恢复活跃态后等待后台采样超时")
	}
	select {
	case snap := <-updateCh:
		if snap.MemTotalBytes != 1000*1024 || snap.DiskUsedBytes != 300*1024 {
			t.Fatalf("监控解析快照异常: %+v", snap)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待指标更新回调超时")
	}

	// 3b. 跨租约与跨世代调用 SetMetricsActive(otherLease, ..., "") 必须返回 ErrLeaseMismatch 且不影响当前监控状态。
	otherPlugin := Lease{PluginID: "plume.other", InstanceGen: 1}
	otherGen := Lease{PluginID: PluginID, InstanceGen: 2}
	if err := svc.SetMetricsActive(otherPlugin, false, ""); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("跨插件空 connectionID 暂停监控应返回 ErrLeaseMismatch，got=%v", err)
	}
	if err := svc.SetMetricsActive(otherGen, false, ""); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("跨世代空 connectionID 暂停监控应返回 ErrLeaseMismatch，got=%v", err)
	}
	if svc.MetricsPaused() {
		t.Fatal("跨租约越权调用不得改变当前活跃监控状态")
	}

	// 4. 隐藏/失焦暂停并停表后，再次轮询严格零新增发包。
	if err := svc.SetMetricsActive(lease, false, ""); err != nil {
		t.Fatal(err)
	}
	svc.StopMetrics()
	afterPause := calls.Load()
	if !svc.MetricsPaused() {
		t.Fatal("SetMetricsActive(false) 后 MetricsPaused 必须为 true")
	}
	if svc.PollMetricsOnce(ctx) || calls.Load() != afterPause {
		t.Fatalf("暂停后严禁新增发包: before=%d after=%d", afterPause, calls.Load())
	}

	// 5. RevokePlugin 清理租约与授权路径。
	authDir := t.TempDir()
	if err := svc.AuthorizeLocalDir(lease.PluginID, authDir); err != nil {
		t.Fatal(err)
	}
	svc.RevokePlugin(lease.PluginID)
	if _, err := svc.ValidateAuthorizedDir(lease.PluginID, authDir); !errors.Is(err, ErrPathNotAuthorized) {
		t.Fatalf("RevokePlugin 后授权目录必须清空，got=%v", err)
	}
	// 重复 RevokePlugin 必须幂等，且不得永久毒化 InstanceGen == 0，重新启用后新代际可继续使用。
	svc.RevokePlugin(lease.PluginID)
	if !svc.IsLeaseRevoked(lease) {
		t.Fatal("RevokePlugin 后已撤销的 gen1 历史代际应保持不可复活")
	}
	if svc.IsLeaseRevoked(Lease{PluginID: lease.PluginID, InstanceGen: 0}) {
		t.Fatal("RevokePlugin 不得永久封禁 InstanceGen == 0 以免阻塞停用后重启用")
	}
	lease2 := Lease{PluginID: lease.PluginID, InstanceGen: lease.InstanceGen + 1}
	if svc.IsLeaseRevoked(lease2) {
		t.Fatal("RevokePlugin 后重新启用获得的新代际 gen2 不得被误判撤销")
	}
	if err := svc.AuthorizeLocalDir(lease2.PluginID, authDir); err != nil {
		t.Fatalf("重新启用后应允许重新授权目录: %v", err)
	}
	if _, err := svc.ValidateAuthorizedDir(lease2.PluginID, authDir); err != nil {
		t.Fatalf("重新启用后授权目录应生效: %v", err)
	}
}

func TestSSHMetricsLeaseClearAtomicity(t *testing.T) {
	svc, err := NewService(ServiceOptions{
		DataDir:         t.TempDir(),
		MetricsInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	var calls atomic.Int32
	sampled := make(chan struct{}, 8)
	for i := uint64(1); i <= 40; i++ {
		genOld := Lease{PluginID: PluginID, InstanceGen: i * 2}
		genNew := Lease{PluginID: PluginID, InstanceGen: i*2 + 1}
		execOld := &probeMetricsExecutor{id: "conn-old", calls: &calls, sampled: sampled}
		execNew := &probeMetricsExecutor{id: "conn-new", calls: &calls, sampled: sampled}
		if err := svc.SetMetricsExecutor(genOld, execOld); err != nil {
			t.Fatalf("bind old: %v", err)
		}
		if err := svc.SetMetricsActive(genOld, true, execOld.id); err != nil {
			t.Fatalf("activate old: %v", err)
		}
		start := make(chan struct{})
		var (
			wg      sync.WaitGroup
			bindErr error
			actErr  error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			svc.RevokeLease(genOld)
		}()
		go func() {
			defer wg.Done()
			<-start
			bindErr = svc.SetMetricsExecutor(genNew, execNew)
			if bindErr == nil {
				actErr = svc.SetMetricsActive(genNew, true, execNew.id)
			}
		}()
		close(start)
		wg.Wait()
		if bindErr != nil || actErr != nil {
			t.Fatalf("iter %d concurrent genNew metrics bind/activate must succeed: bindErr=%v actErr=%v", i, bindErr, actErr)
		}
		// 严禁重绑掩盖结果：直接断言并发竞争完成后 genNew 仍为当前活跃监控目标且未暂停。
		if svc.MetricsPaused() || svc.metrics.CurrentTargetID() != execNew.id {
			t.Fatalf("iter %d concurrent genOld RevokeLease wiped genNew metrics: paused=%v target=%q",
				i, svc.MetricsPaused(), svc.metrics.CurrentTargetID())
		}
		// 再次调用迟到的旧代际清理，仍严禁清空 genNew 的活跃目标或暂停 genNew。
		svc.clearMetricsForLease(genOld)
		if svc.MetricsPaused() || svc.metrics.CurrentTargetID() != execNew.id {
			t.Fatalf("iter %d stale genOld clear must not wipe genNew metrics: paused=%v target=%q",
				i, svc.MetricsPaused(), svc.metrics.CurrentTargetID())
		}
	}
}
