// service_transfer.go 实现按租约登记与有界频率节流的后台 SFTP 流式上传/下载任务生命周期管理。
package sshhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const maxRetainedTransfers = 512

type transferTask struct {
	mu           sync.Mutex
	snap         TransferSnapshot
	cancel       context.CancelFunc
	sftpClient   *SFTPClient
	canceledFlag bool
	done         chan struct{}
}

func (t *transferTask) snapshot() TransferSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snap
}

func (t *transferTask) update(fn func(*TransferSnapshot)) TransferSnapshot {
	t.mu.Lock()
	fn(&t.snap)
	cp := t.snap
	t.mu.Unlock()
	return cp
}

func (t *transferTask) finalize(fn func(sp *TransferSnapshot, canceled bool)) TransferSnapshot {
	t.mu.Lock()
	fn(&t.snap, t.canceledFlag)
	cp := t.snap
	t.mu.Unlock()
	return cp
}

func (t *transferTask) attachSFTP(cli *SFTPClient) bool {
	t.mu.Lock()
	if t.canceledFlag {
		t.mu.Unlock()
		_ = cli.Close()
		return false
	}
	t.sftpClient = cli
	t.mu.Unlock()
	return true
}

func (t *transferTask) detachSFTP() *SFTPClient {
	t.mu.Lock()
	cli := t.sftpClient
	t.sftpClient = nil
	t.mu.Unlock()
	return cli
}

func (t *transferTask) abort() {
	t.mu.Lock()
	t.canceledFlag = true
	cancel := t.cancel
	cli := t.sftpClient
	t.sftpClient = nil
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cli != nil {
		// 中止传输时主动关闭底层 SFTP 会话，确保阻塞中的读写立即返回。
		_ = cli.Close()
	}
}

type progressThrottle struct {
	interval time.Duration
	clock    func() time.Time
	lastEmit time.Time
	emitted  bool
}

func (p *progressThrottle) allow() bool {
	now := p.clock()
	if !p.emitted || p.interval <= 0 || now.Sub(p.lastEmit) >= p.interval {
		p.lastEmit = now
		p.emitted = true
		return true
	}
	return false
}

// StartUpload 校验租约与本地文件手势授权后，在后台启动 SFTP 流式上传任务并返回初始快照。
// 未授权路径严格返回 ErrPathNotAuthorized，目录与非常规文件分别返回 ErrFolderUploadBlocked / ErrNonRegularUploadBlocked。
func (s *Service) StartUpload(
	ctx context.Context,
	lease Lease,
	connectionID string,
	localPath string,
	remoteDir string,
	onProgress TransferProgressCallback,
) (TransferSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return TransferSnapshot{}, err
	}
	realLocal, err := s.ValidateAuthorizedFile(normLease.PluginID, localPath)
	if err != nil {
		return TransferSnapshot{}, err
	}
	info, err := os.Stat(realLocal)
	if err != nil {
		return TransferSnapshot{}, err
	}
	if info.IsDir() {
		return TransferSnapshot{}, ErrFolderUploadBlocked
	}
	if !info.Mode().IsRegular() {
		return TransferSnapshot{}, ErrNonRegularUploadBlocked
	}
	baseName := filepath.Base(realLocal)
	if !IsSafeEntryName(baseName) {
		return TransferSnapshot{}, fmt.Errorf("%w: %q", ErrUnsafePath, baseName)
	}
	if err := ValidateRemotePath(remoteDir); err != nil {
		return TransferSnapshot{}, err
	}
	ls, err := s.requireLiveSession(normLease, connectionID)
	if err != nil {
		return TransferSnapshot{}, err
	}

	taskCtx, cancel := context.WithCancel(ctx)
	remoteTarget := path.Join(cleanRemotePath(remoteDir), baseName)
	task := &transferTask{
		snap: TransferSnapshot{
			TransferID:    "xfer-" + randomShortHex(),
			ConnectionID:  ls.ID,
			Lease:         normLease,
			Direction:     TransferUpload,
			RemotePath:    remoteTarget,
			LocalPath:     realLocal,
			BytesDone:     0,
			TotalBytes:    info.Size(),
			State:         TransferPending,
			UpdatedAtUnix: s.now().Unix(),
		},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	if err := s.registerTransfer(task); err != nil {
		cancel()
		return TransferSnapshot{}, err
	}

	initSnap := task.snapshot()
	go s.runUploadTransfer(taskCtx, task, ls, realLocal, remoteDir, onProgress)
	return initSnap, nil
}

// StartDownload 校验租约与本地目标目录手势授权后，在后台启动 SFTP 流式下载任务并返回初始快照。
// 未授权本地目录严格返回 ErrPathNotAuthorized。
func (s *Service) StartDownload(
	ctx context.Context,
	lease Lease,
	connectionID string,
	remotePath string,
	localDir string,
	onProgress TransferProgressCallback,
) (TransferSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return TransferSnapshot{}, err
	}
	realDir, err := s.ValidateAuthorizedDir(normLease.PluginID, localDir)
	if err != nil {
		return TransferSnapshot{}, err
	}
	if err := ValidateRemotePath(remotePath); err != nil {
		return TransferSnapshot{}, err
	}
	rawBase := path.Base(strings.TrimRight(strings.TrimSpace(remotePath), "/"))
	if !IsSafeEntryName(rawBase) {
		return TransferSnapshot{}, fmt.Errorf("%w: %q", ErrUnsafePath, remotePath)
	}
	ls, err := s.requireLiveSession(normLease, connectionID)
	if err != nil {
		return TransferSnapshot{}, err
	}

	taskCtx, cancel := context.WithCancel(ctx)
	task := &transferTask{
		snap: TransferSnapshot{
			TransferID:    "xfer-" + randomShortHex(),
			ConnectionID:  ls.ID,
			Lease:         normLease,
			Direction:     TransferDownload,
			RemotePath:    cleanRemotePath(remotePath),
			LocalPath:     realDir,
			BytesDone:     0,
			TotalBytes:    0,
			State:         TransferPending,
			UpdatedAtUnix: s.now().Unix(),
		},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	if err := s.registerTransfer(task); err != nil {
		cancel()
		return TransferSnapshot{}, err
	}

	initSnap := task.snapshot()
	go s.runDownloadTransfer(taskCtx, task, ls, remotePath, realDir, onProgress)
	return initSnap, nil
}

func (s *Service) runUploadTransfer(
	ctx context.Context,
	task *transferTask,
	ls *LiveSession,
	localPath string,
	remoteDir string,
	onProgress TransferProgressCallback,
) {
	defer close(task.done)
	defer func() {
		if cli := task.detachSFTP(); cli != nil {
			_ = cli.Close()
		}
	}()

	throttle := progressThrottle{interval: s.progressInterval, clock: s.now}
	sftpCli, err := ls.OpenSFTP(ctx)
	if err != nil {
		s.finishTransfer(task, "", "", 0, 0, err, ctx, onProgress)
		return
	}
	if !task.attachSFTP(sftpCli) {
		s.finishTransfer(task, "", "", 0, 0, context.Canceled, ctx, onProgress)
		return
	}

	runningSnap := task.update(func(sp *TransferSnapshot) {
		sp.State = TransferRunning
		sp.UpdatedAtUnix = s.now().Unix()
	})
	if throttle.allow() {
		s.emitTransfer(runningSnap, onProgress)
	}

	var lastWritten, lastTotal int64
	uploadedPath, err := sftpCli.UploadFile(ctx, localPath, remoteDir, func(written, total int64) {
		lastWritten = written
		lastTotal = total
		cur := task.update(func(sp *TransferSnapshot) {
			sp.State = TransferRunning
			sp.BytesDone = written
			sp.TotalBytes = total
			sp.UpdatedAtUnix = s.now().Unix()
		})
		if throttle.allow() {
			s.emitTransfer(cur, onProgress)
		}
	})
	if err == nil && lastTotal > 0 {
		lastWritten = lastTotal
	}
	s.finishTransfer(task, uploadedPath, "", lastWritten, lastTotal, err, ctx, onProgress)
}

func (s *Service) runDownloadTransfer(
	ctx context.Context,
	task *transferTask,
	ls *LiveSession,
	remotePath string,
	localDir string,
	onProgress TransferProgressCallback,
) {
	defer close(task.done)
	defer func() {
		if cli := task.detachSFTP(); cli != nil {
			_ = cli.Close()
		}
	}()

	throttle := progressThrottle{interval: s.progressInterval, clock: s.now}
	sftpCli, err := ls.OpenSFTP(ctx)
	if err != nil {
		s.finishTransfer(task, "", "", 0, 0, err, ctx, onProgress)
		return
	}
	if !task.attachSFTP(sftpCli) {
		s.finishTransfer(task, "", "", 0, 0, context.Canceled, ctx, onProgress)
		return
	}

	totalBytes, statErr := sftpCli.StatSize(ctx, remotePath)
	if statErr != nil {
		// 部分精简 SFTP 服务端可能不支持 STAT，按未知总大小继续流式下载。
		totalBytes = 0
	}

	runningSnap := task.update(func(sp *TransferSnapshot) {
		sp.State = TransferRunning
		sp.TotalBytes = totalBytes
		sp.UpdatedAtUnix = s.now().Unix()
	})
	if throttle.allow() {
		s.emitTransfer(runningSnap, onProgress)
	}

	var lastRead int64
	savedPath, err := sftpCli.DownloadFile(ctx, remotePath, localDir, func(read int64) {
		lastRead = read
		cur := task.update(func(sp *TransferSnapshot) {
			sp.State = TransferRunning
			sp.BytesDone = read
			if sp.TotalBytes < read {
				sp.TotalBytes = read
			}
			sp.UpdatedAtUnix = s.now().Unix()
		})
		if throttle.allow() {
			s.emitTransfer(cur, onProgress)
		}
	})
	if err == nil && totalBytes == 0 {
		totalBytes = lastRead
	}
	s.finishTransfer(task, "", savedPath, lastRead, totalBytes, err, ctx, onProgress)
}

func (s *Service) finishTransfer(
	task *transferTask,
	remotePath string,
	localPath string,
	bytesDone int64,
	totalBytes int64,
	err error,
	ctx context.Context,
	onProgress TransferProgressCallback,
) {
	finalSnap := task.finalize(func(sp *TransferSnapshot, canceled bool) {
		if remotePath != "" {
			sp.RemotePath = remotePath
		}
		if localPath != "" {
			sp.LocalPath = localPath
		}
		if bytesDone > sp.BytesDone {
			sp.BytesDone = bytesDone
		}
		if totalBytes > sp.TotalBytes {
			sp.TotalBytes = totalBytes
		}
		sp.UpdatedAtUnix = s.now().Unix()
		switch {
		case err == nil && !canceled:
			sp.State = TransferCompleted
			if sp.TotalBytes == 0 {
				sp.TotalBytes = sp.BytesDone
			}
		case canceled || errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
			sp.State = TransferCanceled
			if err != nil {
				sp.Error = s.redactText(err.Error())
			} else {
				sp.Error = context.Canceled.Error()
			}
		default:
			sp.State = TransferFailed
			sp.Error = s.redactText(err.Error())
		}
	})
	// 终态不受节流间隔限制，必须立即发布以保证调用方准确收到最终状态。
	s.emitTransfer(finalSnap, onProgress)
}

func (s *Service) emitTransfer(snap TransferSnapshot, onProgress TransferProgressCallback) {
	if onProgress != nil {
		onProgress(snap)
	}
	if s.onTransferUpdate != nil {
		s.onTransferUpdate(snap)
	}
}

func (s *Service) registerTransfer(task *transferTask) error {
	s.transferMu.Lock()
	defer s.transferMu.Unlock()
	if s.IsLeaseRevoked(task.snap.Lease) {
		return ErrLeaseRevoked
	}
	s.transfers[task.snap.TransferID] = task
	s.transferOrder = append(s.transferOrder, task.snap.TransferID)
	s.pruneTransfersLocked()
	return nil
}

func (s *Service) pruneTransfersLocked() {
	for len(s.transferOrder) > maxRetainedTransfers {
		evicted := false
		for i, id := range s.transferOrder {
			t := s.transfers[id]
			if t != nil && !t.snapshot().State.IsTerminal() {
				continue
			}
			delete(s.transfers, id)
			s.transferOrder = append(s.transferOrder[:i], s.transferOrder[i+1:]...)
			evicted = true
			break
		}
		if !evicted {
			break
		}
	}
}

// CancelTransfer 取消归属指定租约的在途 SFTP 传输任务并立即关闭其 SFTP 会话。
func (s *Service) CancelTransfer(lease Lease, transferID string) error {
	if !lease.Valid() {
		return ErrInvalidLease
	}
	s.transferMu.RLock()
	task := s.transfers[strings.TrimSpace(transferID)]
	s.transferMu.RUnlock()
	if task == nil {
		return ErrTransferNotFound
	}
	if !task.snapshot().Lease.Matches(lease) {
		return ErrLeaseMismatch
	}
	task.abort()
	return nil
}

// ListTransfers 按创建顺序列出归属指定租约（及可选 connectionID）的 SFTP 传输快照。
func (s *Service) ListTransfers(lease Lease, connectionID string) []TransferSnapshot {
	if !lease.Valid() {
		return nil
	}
	cid := strings.TrimSpace(connectionID)
	s.transferMu.RLock()
	order := slices.Clone(s.transferOrder)
	tasks := make([]*transferTask, 0, len(order))
	for _, id := range order {
		if t := s.transfers[id]; t != nil {
			tasks = append(tasks, t)
		}
	}
	s.transferMu.RUnlock()

	var out []TransferSnapshot
	for _, t := range tasks {
		snap := t.snapshot()
		if !snap.Lease.Matches(lease) {
			continue
		}
		if cid != "" && snap.ConnectionID != cid {
			continue
		}
		out = append(out, snap)
	}
	return out
}

// GetTransfer 查询归属指定租约的单条 SFTP 传输快照。
func (s *Service) GetTransfer(lease Lease, transferID string) (TransferSnapshot, bool) {
	if !lease.Valid() {
		return TransferSnapshot{}, false
	}
	s.transferMu.RLock()
	task := s.transfers[strings.TrimSpace(transferID)]
	s.transferMu.RUnlock()
	if task == nil {
		return TransferSnapshot{}, false
	}
	snap := task.snapshot()
	if !snap.Lease.Matches(lease) {
		return TransferSnapshot{}, false
	}
	return snap, true
}

// WaitTransfer 阻塞等待指定传输任务进入终态或 ctx 取消，返回当前快照。
func (s *Service) WaitTransfer(ctx context.Context, transferID string) (TransferSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.transferMu.RLock()
	task := s.transfers[strings.TrimSpace(transferID)]
	s.transferMu.RUnlock()
	if task == nil {
		return TransferSnapshot{}, ErrTransferNotFound
	}
	select {
	case <-task.done:
		return task.snapshot(), nil
	case <-ctx.Done():
		return task.snapshot(), ctx.Err()
	}
}

func (s *Service) cancelTransfersMatching(match func(TransferSnapshot) bool) int {
	s.transferMu.RLock()
	var targets []*transferTask
	for _, t := range s.transfers {
		if t == nil {
			continue
		}
		snap := t.snapshot()
		if !snap.State.IsTerminal() && match(snap) {
			targets = append(targets, t)
		}
	}
	s.transferMu.RUnlock()
	for _, t := range targets {
		t.abort()
	}
	return len(targets)
}

func (s *Service) transferLeasesForPlugin(pluginID string) []Lease {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return nil
	}
	s.transferMu.RLock()
	defer s.transferMu.RUnlock()
	seen := map[Lease]struct{}{}
	var out []Lease
	for _, t := range s.transfers {
		if t == nil {
			continue
		}
		nl := t.snapshot().Lease.Normalized()
		if nl.PluginID != pid {
			continue
		}
		if _, dup := seen[nl]; dup {
			continue
		}
		seen[nl] = struct{}{}
		out = append(out, nl)
	}
	return out
}
