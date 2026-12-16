// service.go 实现特权 SSH 宿主引擎 Service 总装、手势授权本地路径守卫、受控 Excel 导入导出与按租约一键回收。
package sshhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"plume/internal/infra/redact"
)

// ServiceOptions 配置特权 SSH 宿主服务的数据目录、轮询/节流周期与回调钩子。
type ServiceOptions struct {
	DataDir                  string
	Store                    *Store
	MetricsInterval          time.Duration
	TransferProgressInterval time.Duration
	DialTimeout              time.Duration
	OnApprovalChange         func()
	OnMetricsUpdate          func(connectionID string, snap MetricsSnapshot)
	OnTransferUpdate         TransferProgressCallback
	OnTerminalUnbind         func(connectionID string, lease Lease)
	OnSessionDisconnect      func(connectionID string, lease Lease, exitCode int)
	Clock                    func() time.Time
}

// Service 聚合加密主机库、TOFU 连接池、强制命令审批门禁、SFTP 受控传输与失焦暂停指标监控，
// 并按插件 Lease 实现连接、审批、终端绑定与在途传输的全生命周期隔离与一键撤销。
type Service struct {
	mu            sync.RWMutex
	closed        bool
	revokedLeases map[Lease]struct{}

	store *Store
	pool  *Pool
	gate  *ApprovalGate

	metrics      *MetricsPoller
	metricsMu    sync.Mutex
	metricsLease Lease

	authMu    sync.RWMutex
	authFiles map[string]map[string]struct{}
	authDirs  map[string]map[string]struct{}

	transferMu          sync.RWMutex
	transfers           map[string]*transferTask
	transferOrder       []string
	progressInterval    time.Duration
	onTransferUpdate    TransferProgressCallback
	onTerminalUnbind    func(connectionID string, lease Lease)
	onSessionDisconnect func(connectionID string, lease Lease, exitCode int)
	clock               func() time.Time
}

// NewService 创建并初始化特权 SSH 宿主引擎；若未传入 Store 则按 DataDir 打开加密主机库。
func NewService(opts ServiceOptions) (*Service, error) {
	st := opts.Store
	if st == nil {
		var err error
		st, err = openStoreWithClock(opts.DataDir, opts.Clock)
		if err != nil {
			return nil, err
		}
	}
	pool := NewPool(st)
	if opts.DialTimeout > 0 {
		pool.SetDialTimeout(opts.DialTimeout)
	}
	gate := NewApprovalGate(opts.OnApprovalChange)
	if opts.Clock != nil {
		gate.clock = opts.Clock
	}
	progressInterval := opts.TransferProgressInterval
	if progressInterval <= 0 {
		progressInterval = DefaultTransferProgressInterval
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}

	svc := &Service{
		revokedLeases:       map[Lease]struct{}{},
		store:               st,
		pool:                pool,
		gate:                gate,
		authFiles:           map[string]map[string]struct{}{},
		authDirs:            map[string]map[string]struct{}{},
		transfers:           map[string]*transferTask{},
		progressInterval:    progressInterval,
		onTransferUpdate:    opts.OnTransferUpdate,
		onTerminalUnbind:    opts.OnTerminalUnbind,
		onSessionDisconnect: opts.OnSessionDisconnect,
		clock:               clock,
	}
	svc.metrics = NewMetricsPoller(opts.MetricsInterval, func(connID string, snap MetricsSnapshot) {
		if ls, ok := svc.pool.Get(connID); ok {
			ls.SetMetrics(snap)
		}
		if opts.OnMetricsUpdate != nil {
			opts.OnMetricsUpdate(connID, snap)
		}
	})
	return svc, nil
}

// Store 返回底层加密主机库实例（调用方仅应使用其脱敏公开方法）。
func (s *Service) Store() *Store { return s.store }

// Pool 返回底层租约感知连接池。
func (s *Service) Pool() *Pool { return s.pool }

// Gate 返回底层强制命令审批状态机。
func (s *Service) Gate() *ApprovalGate { return s.gate }

// IsLeaseRevoked 报告服务已关闭或指定插件租约已被撤销。
func (s *Service) IsLeaseRevoked(lease Lease) bool {
	norm := lease.Normalized()
	if !norm.Valid() {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return true
	}
	_, revoked := s.revokedLeases[norm]
	return revoked
}

// Connect 在核验租约有效且未撤销后建立严格 TOFU SSH 连接。
func (s *Service) Connect(ctx context.Context, lease Lease, hostID string, opts ConnectOptions) (*LiveSession, error) {
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return nil, err
	}
	ls, err := s.pool.Connect(ctx, normLease, hostID, opts)
	if err != nil {
		return nil, err
	}
	// 因为建连握手耗时期间租约可能被并发撤销，所以建连后必须复核并立即回收已撤销租约的连接。
	if s.IsLeaseRevoked(normLease) {
		_ = s.pool.Disconnect(ls.ID)
		return nil, ErrLeaseRevoked
	}
	ls.SetOnRemoteExit(func(exitCode int) {
		s.handleRemoteSessionDisconnect(ls.ID, normLease, exitCode)
	})
	return ls, nil
}

// MarkSessionDisconnected 将指定连接标记为远端断连，清理该连接指标、传输与挂起审批并触发断连事件回调。
func (s *Service) MarkSessionDisconnected(connectionID string, exitCode int) {
	if s == nil {
		return
	}
	ls, ok := s.pool.Get(connectionID)
	if !ok || ls == nil {
		return
	}
	ls.MarkDisconnected(exitCode)
}

func (s *Service) handleRemoteSessionDisconnect(connectionID string, lease Lease, exitCode int) {
	if s == nil || s.IsLeaseRevoked(lease) {
		return
	}
	// 若连接已被主动 Disconnect 或租约回收摘表，则不再重复派发远端异常断连事件。
	if _, exists := s.pool.Get(connectionID); !exists {
		return
	}
	s.gate.DenyForConnection(connectionID, "target SSH session disconnected")
	s.cancelTransfersMatching(func(snap TransferSnapshot) bool {
		return snap.ConnectionID == connectionID
	})
	s.metrics.ForgetSession(connectionID)
	if s.metrics.CurrentTargetID() == connectionID {
		s.metrics.SetTarget(nil)
	}
	if s.onSessionDisconnect != nil {
		s.onSessionDisconnect(connectionID, lease, exitCode)
	}
}

// Disconnect 断开指定连接，并同步拒绝该连接滞留审批、取消在途 SFTP 传输、清理指标监控与解绑终端。
func (s *Service) Disconnect(lease Lease, connectionID string) error {
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return err
	}
	ls, err := s.pool.GetForLease(normLease, connectionID)
	if err != nil {
		return err
	}
	cid := ls.ID
	s.gate.DenyForConnection(cid, "ssh connection disconnected")
	s.cancelTransfersMatching(func(snap TransferSnapshot) bool {
		return snap.ConnectionID == cid
	})
	s.metrics.ForgetSession(cid)
	return s.pool.Disconnect(cid)
}

// GetSession 查询归属指定租约的活跃连接脱敏快照。
func (s *Service) GetSession(lease Lease, connectionID string) (SessionSnapshot, error) {
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return SessionSnapshot{}, err
	}
	ls, err := s.pool.GetForLease(normLease, connectionID)
	if err != nil {
		return SessionSnapshot{}, err
	}
	return ls.Snapshot(), nil
}

// ListSessions 列出归属指定租约的全部活跃连接脱敏快照。
func (s *Service) ListSessions(lease Lease) ([]SessionSnapshot, error) {
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return nil, err
	}
	return s.pool.ListSnapshotsForLease(normLease), nil
}

// AuthorizeLocalFile 登记用户通过原生文件选择器为指定插件手势授权的单个本地绝对文件路径。
// 拒绝相对路径、控制字符、目录与直接符号链接，并经 filepath.EvalSymlinks 归一真实路径防逃逸。
func (s *Service) AuthorizeLocalFile(pluginID, absPath string) error {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return ErrInvalidLease
	}
	clean, err := validateRawAbsPath(absPath)
	if err != nil {
		return err
	}
	linfo, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: symlink not allowed as authorized file", ErrUnsafePath)
	}
	if linfo.IsDir() {
		return ErrFolderUploadBlocked
	}
	realPath, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return err
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return ErrFolderUploadBlocked
	}
	canonical := filepath.Clean(realPath)

	s.authMu.Lock()
	if s.authFiles[pid] == nil {
		s.authFiles[pid] = map[string]struct{}{}
	}
	s.authFiles[pid][authPathKey(canonical)] = struct{}{}
	s.authMu.Unlock()
	return nil
}

// AuthorizeLocalDir 登记用户通过原生目录选择器为指定插件手势授权的本地绝对目录路径。
// 拒绝相对路径、控制字符、非目录与直接符号链接，并经 filepath.EvalSymlinks 归一真实目录防逃逸。
func (s *Service) AuthorizeLocalDir(pluginID, absDir string) error {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return ErrInvalidLease
	}
	clean, err := validateRawAbsPath(absDir)
	if err != nil {
		return err
	}
	linfo, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: symlink not allowed as authorized dir", ErrUnsafePath)
	}
	if !linfo.IsDir() {
		return fmt.Errorf("%w: path is not a directory", ErrInvalidArgument)
	}
	realDir, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return err
	}
	info, err := os.Stat(realDir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: path is not a directory", ErrInvalidArgument)
	}
	canonical := filepath.Clean(realDir)

	s.authMu.Lock()
	if s.authDirs[pid] == nil {
		s.authDirs[pid] = map[string]struct{}{}
	}
	s.authDirs[pid][authPathKey(canonical)] = struct{}{}
	s.authMu.Unlock()
	return nil
}

// RevokeAuthorizedPaths 清理指定插件的全部手势授权本地文件与目录记录。
func (s *Service) RevokeAuthorizedPaths(pluginID string) {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	s.authMu.Lock()
	delete(s.authFiles, pid)
	delete(s.authDirs, pid)
	s.authMu.Unlock()
}

// ValidateAuthorizedFile 校验本地文件路径是否已获得指定插件的手势授权，并经 EvalSymlinks 阻断软链与穿越逃逸。
func (s *Service) ValidateAuthorizedFile(pluginID, rawPath string) (string, error) {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return "", ErrPathNotAuthorized
	}
	clean, err := validateRawAbsPath(rawPath)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrPathNotAuthorized, err)
	}
	realPath, evalErr := filepath.EvalSymlinks(clean)
	if evalErr != nil {
		// 目标不存在时仅在归属已授权父目录时返回 os.ErrNotExist，未授权路径统一返回 ErrPathNotAuthorized 避免探测存在性。
		if linfo, lerr := os.Lstat(clean); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: broken symlink escape blocked", ErrPathNotAuthorized)
		}
		if cand, ok := resolveRealOrAncestor(clean); ok && s.isFileAuthorized(pid, cand) {
			return "", evalErr
		}
		return "", ErrPathNotAuthorized
	}
	canonical := filepath.Clean(realPath)
	if !s.isFileAuthorized(pid, canonical) {
		return "", ErrPathNotAuthorized
	}
	return canonical, nil
}

// ValidateAuthorizedDir 校验本地目录路径是否已获得指定插件的手势授权，并经 EvalSymlinks 阻断软链与穿越逃逸。
func (s *Service) ValidateAuthorizedDir(pluginID, rawDir string) (string, error) {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return "", ErrPathNotAuthorized
	}
	clean, err := validateRawAbsPath(rawDir)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrPathNotAuthorized, err)
	}
	realDir, evalErr := filepath.EvalSymlinks(clean)
	if evalErr == nil {
		canonical := filepath.Clean(realDir)
		if !s.isDirAuthorized(pid, canonical) {
			return "", ErrPathNotAuthorized
		}
		info, serr := os.Stat(canonical)
		if serr != nil {
			return "", serr
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%w: target is not a directory", ErrInvalidArgument)
		}
		return canonical, nil
	}
	if linfo, lerr := os.Lstat(clean); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: symlink escape blocked", ErrPathNotAuthorized)
	}
	if hasParentDotDot(rawDir) {
		return "", ErrPathNotAuthorized
	}
	cand, ok := resolveRealOrAncestor(clean)
	if !ok || !s.isDirAuthorized(pid, cand) {
		return "", ErrPathNotAuthorized
	}
	return cand, nil
}

func (s *Service) isFileAuthorized(pluginID, canonical string) bool {
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	if files := s.authFiles[pluginID]; files != nil {
		if _, ok := files[authPathKey(canonical)]; ok {
			return true
		}
	}
	for dir := range s.authDirs[pluginID] {
		if isWithinDir(canonical, dir) {
			return true
		}
	}
	return false
}

func (s *Service) isDirAuthorized(pluginID, canonical string) bool {
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	for dir := range s.authDirs[pluginID] {
		if isWithinDir(canonical, dir) {
			return true
		}
	}
	return false
}

// PreviewXLSXFromFile 校验租约与本地文件手势授权后解析 .xlsx，返回零密码字段的脱敏预览快照。
func (s *Service) PreviewXLSXFromFile(lease Lease, absPath string) (PublicImportPreview, error) {
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return PublicImportPreview{}, err
	}
	realPath, err := s.ValidateAuthorizedFile(normLease.PluginID, absPath)
	if err != nil {
		return PublicImportPreview{}, err
	}
	preview, err := ParseImportXLSX(realPath, s.store)
	if err != nil {
		return PublicImportPreview{}, err
	}
	return preview.Public(), nil
}

// ImportXLSXFromFile 校验租约与本地文件手势授权后解析并落盘 .xlsx；未授权路径严格返回 ErrPathNotAuthorized。
// 当 selectedRowNums 为空时提交全部合法非公式行，否则仅提交指定行号中的合法非公式行。
func (s *Service) ImportXLSXFromFile(lease Lease, absPath string, selectedRowNums []int) (ImportCommitResult, error) {
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return ImportCommitResult{}, err
	}
	realPath, err := s.ValidateAuthorizedFile(normLease.PluginID, absPath)
	if err != nil {
		return ImportCommitResult{}, err
	}
	preview, err := ParseImportXLSX(realPath, s.store)
	if err != nil {
		return ImportCommitResult{}, err
	}
	var rowFilter map[int]bool
	if len(selectedRowNums) > 0 {
		rowFilter = make(map[int]bool, len(selectedRowNums))
		for _, num := range selectedRowNums {
			rowFilter[num] = true
		}
	}
	return CommitImportSelectedRows(s.store, preview, rowFilter)
}

// ImportStructuredRows 校验租约后将结构化主机行批量写入加密主机库（零明文返回）。
func (s *Service) ImportStructuredRows(lease Lease, rows []HostInput) (ImportCommitResult, error) {
	return s.ImportStructuredRowsSelected(lease, rows, nil)
}

// ImportStructuredRowsSelected 校验租约后按可选 1-based 行号集合批量写入结构化主机行（零明文返回）。
func (s *Service) ImportStructuredRowsSelected(lease Lease, rows []HostInput, selectedRowNums []int) (ImportCommitResult, error) {
	if _, err := s.requireActiveLease(lease); err != nil {
		return ImportCommitResult{}, err
	}
	if len(selectedRowNums) == 0 {
		return CommitStructuredImport(s.store, rows)
	}
	wanted := make(map[int]bool, len(selectedRowNums))
	for _, num := range selectedRowNums {
		wanted[num] = true
	}
	filtered := make([]HostInput, 0, len(rows))
	deselected := 0
	for i, row := range rows {
		if wanted[i+1] {
			filtered = append(filtered, row)
		} else {
			deselected++
		}
	}
	res, err := CommitStructuredImport(s.store, filtered)
	res.Skipped += deselected
	return res, err
}

// ExportTemplateToAuthorizedDir 校验租约与目标目录手势授权后原子写出标准 .xlsx 模板文件。
func (s *Service) ExportTemplateToAuthorizedDir(lease Lease, absDir, filename string) (string, error) {
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return "", err
	}
	realDir, err := s.ValidateAuthorizedDir(normLease.PluginID, absDir)
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(filename)
	if name == "" {
		name = "ssh-hosts-template.xlsx"
	}
	if !IsSafeEntryName(name) || !strings.HasSuffix(strings.ToLower(name), ".xlsx") {
		return "", fmt.Errorf("%w: invalid template filename %q", ErrUnsafePath, name)
	}
	target := filepath.Join(realDir, name)
	if info, lerr := os.Lstat(target); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: refusing to overwrite symlink", ErrUnsafePath)
	}
	if err := ExportTemplate(target); err != nil {
		return "", err
	}
	return target, nil
}

// RevokeLease 按指定插件租约一键撤销并锁外清理全部滞留审批、在途 SFTP 传输、指标监控目标、活跃连接与终端绑定。
func (s *Service) RevokeLease(lease Lease) {
	norm := lease.Normalized()
	if !norm.Valid() {
		return
	}
	s.mu.Lock()
	s.revokedLeases[norm] = struct{}{}
	s.mu.Unlock()

	s.gate.DenyForLease(norm, "plugin lease revoked")
	s.cancelTransfersMatching(func(snap TransferSnapshot) bool {
		return snap.Lease.Matches(norm)
	})
	s.clearMetricsForLease(norm)
	closedIDs := s.pool.DisconnectByLease(norm)
	for _, cid := range closedIDs {
		s.metrics.ForgetSession(cid)
	}
}

// RevokePlugin 按插件 ID 一键撤销该插件全部世代的活跃资源并清理其手势授权路径。
func (s *Service) RevokePlugin(pluginID string) {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	var leases []Lease
	leases = append(leases, Lease{PluginID: pid})
	leases = append(leases, s.pool.LeasesForPlugin(pid)...)
	leases = append(leases, s.gate.LeasesForPlugin(pid)...)
	leases = append(leases, s.transferLeasesForPlugin(pid)...)

	s.mu.Lock()
	for _, l := range leases {
		s.revokedLeases[l.Normalized()] = struct{}{}
	}
	s.mu.Unlock()

	s.RevokeAuthorizedPaths(pid)
	s.gate.DenyForPlugin(pid, "plugin revoked")
	s.cancelTransfersMatching(func(snap TransferSnapshot) bool {
		return snap.Lease.Normalized().PluginID == pid
	})
	s.clearMetricsForPlugin(pid)
	closedIDs := s.pool.DisconnectByPlugin(pid)
	for _, cid := range closedIDs {
		s.metrics.ForgetSession(cid)
	}
}

// Close 关闭整个特权 SSH 宿主服务，安全回收监控协程、滞留审批、在途传输、所有连接与授权路径表。
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()

	s.metrics.Stop()
	s.metrics.SetActive(false)
	s.metrics.SetTarget(nil)
	s.gate.DenyAll("sshhost service closed")
	s.cancelTransfersMatching(func(TransferSnapshot) bool { return true })
	s.pool.CloseAll()

	s.authMu.Lock()
	s.authFiles = map[string]map[string]struct{}{}
	s.authDirs = map[string]map[string]struct{}{}
	s.authMu.Unlock()
}

func (s *Service) requireActiveLease(lease Lease) (Lease, error) {
	norm := lease.Normalized()
	if !norm.Valid() {
		return Lease{}, ErrInvalidLease
	}
	s.mu.RLock()
	closed := s.closed
	_, revoked := s.revokedLeases[norm]
	s.mu.RUnlock()
	if closed {
		return Lease{}, ErrServiceClosed
	}
	if revoked {
		return Lease{}, ErrLeaseRevoked
	}
	return norm, nil
}

func (s *Service) requireLiveSession(lease Lease, connectionID string) (*LiveSession, error) {
	ls, err := s.pool.GetForLease(lease, connectionID)
	if err != nil {
		return nil, err
	}
	if !ls.Snapshot().Connected {
		return nil, ErrSessionNotFound
	}
	return ls, nil
}

func (s *Service) redactText(text string) string {
	if text == "" {
		return ""
	}
	if s.store != nil {
		text = s.store.RedactHostSecrets(text)
	}
	return redact.Text(text)
}

func (s *Service) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// IsErrServiceOrLeaseRevoked 辅助判定错误是否源于服务关闭或租约撤销。
func IsErrServiceOrLeaseRevoked(err error) bool {
	return errors.Is(err, ErrLeaseRevoked) || errors.Is(err, ErrServiceClosed)
}
