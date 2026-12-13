// chrome_sync.go 实现 macOS Chrome 登录态 Cookie 单向同步调度器与差量同步引擎：
// 默认关闭、15s 轮询、单向含删、保留仅 Plume 站点登录 Cookie、跳过分区 Cookie、关闭时清除已同步项，
// 严禁任何 Cookie 值进入日志、错误消息或模型上下文。
package browser

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"plume/internal/infra/storage/jsonstore"
)

const (
	// ChromeSyncInterval 是 Chrome Cookie 单向轮询同步周期（15 秒）。
	ChromeSyncInterval = 15 * time.Second
)

// ChromeCookieReader 由平台实现或单测 Fake 提供，用于读取 Chrome 当前 Cookie 快照。
type ChromeCookieReader interface {
	CheckAccess(profile string) error
	ReadCookies(ctx context.Context, profile string) ([]SyncCookie, error)
}

// SessionCookieSink 由 L3 MyGo `plume-browser` Session 或单测 Fake 实现，用于写入/删除目标 Cookie。
type SessionCookieSink interface {
	SetCookie(c SyncCookie) error
	DeleteCookie(c SyncCookie) error
}

// ChromeProfileInfo 描述从 Chrome Local State 或配置目录解析出的单个配置文件脱敏元数据。
type ChromeProfileInfo struct {
	Dir         string // 配置目录名，例如 "Default"、"Profile 1"
	DisplayName string // 展示名称（优先 Local State 中的名称，缺失时回退 Dir）
	Active      bool   // 是否为 Local State 记录的当前最近使用配置（profile.last_used）
	CookiesPath string // 解析到的 Cookies 数据库路径（优先 Network/Cookies，缺失时回退 Cookies）
}

// ChromeSyncStatus 描述当前 Chrome Cookie 同步的脱敏运行状态（不含任何 Cookie 值）。
type ChromeSyncStatus struct {
	Supported      bool
	Enabled        bool
	NeedsFDA       bool
	SyncedCount    int
	SkippedPart    int
	LastSyncAt     time.Time
	LastErrMessage string
	Paused         bool
	ActiveProfile  string
}

// cleanupIndex 仅保留关闭时删除导入项所需的身份与拒权状态，不持久化登录值。
type cleanupIndex struct {
	Keys   []string `json:"keys,omitempty"`
	Paused bool     `json:"paused,omitempty"`
}

// ChromeSyncer 管理 15s 轮询单向同步（含删除）、保留 Plume 自建 Cookie 以及关闭清除。
type ChromeSyncer struct {
	request     atomic.Uint64
	opMu        sync.Mutex // 串行化 Configure 与 Stop，杜绝并发竞态与协程复活泄漏
	cycleMu     sync.Mutex // 一轮更新、关闭清理和重启恢复不得交错
	index       *jsonstore.Store[cleanupIndex]
	stamp       time.Time
	fingerprint string
	mu          sync.Mutex
	reader      ChromeCookieReader
	sink        SessionCookieSink
	interval    time.Duration
	profile     string
	enabled     bool
	synced      map[string]SyncCookie // 仅记录已成功同步写入的 Cookie，绝不删除 Plume 独有 Cookie
	status      ChromeSyncStatus
	cancel      context.CancelFunc
	doneCh      chan struct{}
	onStatus    func(ChromeSyncStatus)
}

// LoadCleanupIndex 在插件启动前恢复清理范围，关闭操作无需重新取得源端授权。
func (s *ChromeSyncer) LoadCleanupIndex(path string) error {
	if path == "" {
		return nil
	}
	s.cycleMu.Lock()
	defer s.cycleMu.Unlock()
	store := jsonstore.New(jsonstore.Options[cleanupIndex]{Path: path})
	index, err := store.Load()
	if err != nil {
		return err
	}
	entries := make(map[string]SyncCookie, len(index.Keys))
	for _, key := range index.Keys {
		parts := strings.Split(key, "\x00")
		if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
			return errors.New("browser: invalid cleanup index")
		}
		entries[key] = SyncCookie{Domain: parts[0], Path: parts[1], Name: parts[2]}
	}
	s.index = store
	s.mu.Lock()
	s.synced = entries
	s.status.Paused = index.Paused
	s.status.SyncedCount = len(entries)
	s.mu.Unlock()
	return nil
}

func (s *ChromeSyncer) saveIndex(entries map[string]SyncCookie, paused bool) error {
	if s.index == nil {
		return nil
	}
	index := cleanupIndex{Paused: paused}
	for key := range entries {
		index.Keys = append(index.Keys, key)
	}
	slices.Sort(index.Keys)
	return s.index.Save(index)
}

// NewChromeSyncer 构造 Chrome Cookie 单向同步调度器。
func NewChromeSyncer(reader ChromeCookieReader, sink SessionCookieSink) *ChromeSyncer {
	if reader == nil {
		reader = defaultChromeCookieReader()
	}
	return &ChromeSyncer{
		reader:   reader,
		sink:     sink,
		interval: ChromeSyncInterval,
		profile:  "",
		synced:   map[string]SyncCookie{},
		status: ChromeSyncStatus{
			Supported: isChromeSyncSupported(),
		},
	}
}

// SetOnStatus 注册脱敏状态变更回调。
func (s *ChromeSyncer) SetOnStatus(fn func(ChromeSyncStatus)) {
	s.mu.Lock()
	s.onStatus = fn
	s.mu.Unlock()
}

// SetInterval 允许测试注入短轮询周期。
func (s *ChromeSyncer) SetInterval(d time.Duration) {
	if d <= 0 {
		return
	}
	s.mu.Lock()
	s.interval = d
	s.mu.Unlock()
}

// Status 返回当前脱敏状态快照。
func (s *ChromeSyncer) Status() ChromeSyncStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Configure 按开关启停后台 15s 轮询；从开切到关时立即清除所有曾由 Chrome 同步写入的 Cookie。
func (s *ChromeSyncer) Configure(parent context.Context, enabled bool, profile string) error {
	return s.RequestConfiguration(enabled, profile)(parent)
}

// RequestConfiguration 在发起设置变更时取序号，随后由后台执行。过期的开关请求不得覆盖新配置。
func (s *ChromeSyncer) RequestConfiguration(enabled bool, profile string) func(context.Context) error {
	request := s.request.Add(1)
	return func(parent context.Context) error {
		return s.configure(parent, enabled, profile, request)
	}
}

func (s *ChromeSyncer) configure(parent context.Context, enabled bool, profile string, request uint64) error {
	if parent == nil {
		parent = context.Background()
	}
	prof := strings.TrimSpace(profile)

	s.opMu.Lock()
	if s.request.Load() != request {
		s.opMu.Unlock()
		return context.Canceled
	}
	s.stopLocked()

	if !enabled {
		clearErr := s.ClearSynced()
		s.mu.Lock()
		s.enabled = false
		s.profile = prof
		s.status.Enabled = false
		s.status.NeedsFDA = false
		s.status.Paused = false
		s.status.ActiveProfile = ""
		s.status.SyncedCount = len(s.synced)
		if clearErr != nil {
			s.status.LastErrMessage = redactSyncError(clearErr)
		} else {
			s.status.LastErrMessage = ""
		}
		st := s.status
		cb := s.onStatus
		s.mu.Unlock()
		s.opMu.Unlock()
		if cb != nil {
			cb(st)
		}
		return clearErr
	}

	s.mu.Lock()
	supported := s.status.Supported
	interval := s.interval
	s.mu.Unlock()
	if !supported {
		s.opMu.Unlock()
		return ErrChromeSyncUnsupported
	}
	if err := parent.Err(); err != nil {
		s.opMu.Unlock()
		return err
	}

	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	firstErrCh := make(chan error, 1)

	s.mu.Lock()
	s.enabled = true
	s.profile = prof
	s.status.Enabled = true
	s.cancel = cancel
	s.doneCh = done
	s.mu.Unlock()
	s.opMu.Unlock()

	// 先启动单一 worker 协程并在其内完成首轮 SyncOnce 与 15s 轮询，保证 defer close(done) 必达且零死锁。
	go func() {
		defer close(done)
		first := s.syncOnce(ctx, true)
		firstErrCh <- first
		if ctx.Err() != nil || first != nil {
			return
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.syncOnce(ctx, false); err != nil {
					return
				}
			}
		}
	}()

	return <-firstErrCh
}

// Stop 停止后台轮询协程并等待其退出；支持与 Configure 并发调用而不发生死锁。
func (s *ChromeSyncer) Stop() {
	s.request.Add(1)
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()

	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.stopLocked()
}

func (s *ChromeSyncer) stopLocked() {
	s.mu.Lock()
	cancel := s.cancel
	done := s.doneCh
	s.cancel = nil
	s.doneCh = nil
	s.enabled = false
	s.status.Enabled = false
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// SyncOnce 执行单次单向差量同步（新增/更新 + 删除已从 Chrome 消失的曾同步 Cookie；跳过分区 Cookie）。
func (s *ChromeSyncer) SyncOnce(ctx context.Context) error {
	return s.syncOnce(ctx, true)
}

func (s *ChromeSyncer) syncOnce(ctx context.Context, manual bool) error {
	s.cycleMu.Lock()
	defer s.cycleMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	reader := s.reader
	sink := s.sink
	prof := s.profile
	prev := make(map[string]SyncCookie, len(s.synced))
	for k, v := range s.synced {
		prev[k] = v
	}
	s.mu.Unlock()

	if reader == nil || sink == nil {
		return nil
	}
	var stamp time.Time
	var fingerprint string
	if source, ok := reader.(interface{ SourceFingerprint(string) string }); ok {
		fingerprint = source.SourceFingerprint(prof)
		if !manual && fingerprint != "" && fingerprint == s.fingerprint {
			return nil
		}
	} else if source, ok := reader.(interface{ ModifiedAt(string) time.Time }); ok {
		stamp = source.ModifiedAt(prof)
		if !manual && !stamp.IsZero() && stamp.Equal(s.stamp) {
			return nil
		}
	}
	if err := reader.CheckAccess(prof); err != nil {
		return s.recordSyncError(err)
	}
	rawCookies, err := reader.ReadCookies(ctx, prof)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return s.recordSyncError(err)
	}

	next := make(map[string]SyncCookie, len(rawCookies))
	skippedPart := 0
	for _, c := range rawCookies {
		if c.Partitioned {
			skippedPart++
			continue
		}
		if strings.TrimSpace(c.Domain) == "" || strings.TrimSpace(c.Name) == "" {
			continue
		}
		key := c.Key()
		next[key] = c
	}

	var firstErr error
	updated := make(map[string]SyncCookie, len(prev))
	for k, v := range prev {
		updated[k] = v
	}
	// 1. 同步新增或变更的 Cookie：仅在 SetCookie 成功时写入 s.synced，避免失败项被误记为已同步。
	for key, c := range next {
		if err := ctx.Err(); err != nil {
			s.persistCanceledProgress(updated)
			return err
		}
		old, existed := prev[key]
		if existed && sameCookiePayload(old, c) {
			continue
		}
		if err := sink.SetCookie(c); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		updated[key] = c
	}
	// 2. 删除曾经同步过、但在 Chrome 中已移除的 Cookie：仅在 DeleteCookie 成功时从 s.synced 移除。
	for key, old := range prev {
		if err := ctx.Err(); err != nil {
			s.persistCanceledProgress(updated)
			return err
		}
		if _, stillPresent := next[key]; stillPresent {
			continue
		}
		if err := sink.DeleteCookie(old); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		delete(updated, key)
	}

	if err := s.saveIndex(updated, firstErr != nil); err != nil {
		firstErr = errors.Join(firstErr, err)
	}
	if firstErr == nil {
		s.stamp = stamp
		s.fingerprint = fingerprint
	}
	activeProf := prof
	if resolver, ok := reader.(interface{ ResolvedProfile(string) string }); ok {
		if resolved := strings.TrimSpace(resolver.ResolvedProfile(prof)); resolved != "" {
			activeProf = resolved
		}
	}
	s.mu.Lock()
	s.synced = updated
	s.status.Paused = firstErr != nil
	s.status.NeedsFDA = false
	s.status.ActiveProfile = activeProf
	s.status.SyncedCount = len(updated)
	s.status.SkippedPart = skippedPart
	s.status.LastSyncAt = time.Now()
	if firstErr != nil {
		s.status.LastErrMessage = redactSyncError(firstErr)
	} else {
		s.status.LastErrMessage = ""
	}
	st := s.status
	cb := s.onStatus
	s.mu.Unlock()
	if cb != nil {
		cb(st)
	}
	return firstErr
}

// ClearSynced 删除所有曾由 Chrome 同步过来的 Cookie，同时保留仅在 Plume 中建立的站点 Cookie；
// 删除失败的项保留在 s.synced 以便下次清理重试。
func (s *ChromeSyncer) ClearSynced() error {
	s.cycleMu.Lock()
	defer s.cycleMu.Unlock()
	s.stamp = time.Time{}
	s.fingerprint = ""
	s.mu.Lock()
	sink := s.sink
	prev := make(map[string]SyncCookie, len(s.synced))
	for k, v := range s.synced {
		prev[k] = v
	}
	s.mu.Unlock()
	if sink == nil && len(prev) > 0 {
		return errors.New("browser: session unavailable for cleanup")
	}
	var firstErr error
	remaining := make(map[string]SyncCookie)
	for k, c := range prev {
		if err := sink.DeleteCookie(c); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			remaining[k] = c
		}
	}
	if err := s.saveIndex(remaining, false); err != nil {
		firstErr = errors.Join(firstErr, err)
	}
	s.mu.Lock()
	s.synced = remaining
	s.status.SyncedCount = len(remaining)
	s.mu.Unlock()
	return firstErr
}

// persistCanceledProgress 在同步被中途取消时落盘已写入成功的条目，确保后续关闭能完整清理。
func (s *ChromeSyncer) persistCanceledProgress(updated map[string]SyncCookie) {
	s.mu.Lock()
	paused := s.status.Paused
	s.synced = updated
	s.status.SyncedCount = len(updated)
	s.mu.Unlock()
	// 取消路径不覆盖已有暂停态；若此时落盘失败，由下轮重启或关闭时的同步/清理继续兜底。
	_ = s.saveIndex(updated, paused)
}

func (s *ChromeSyncer) recordSyncError(err error) error {
	s.mu.Lock()
	snapshot := make(map[string]SyncCookie, len(s.synced))
	for k, v := range s.synced {
		snapshot[k] = v
	}
	s.mu.Unlock()
	indexErr := s.saveIndex(snapshot, true)
	s.mu.Lock()
	s.status.Paused = true
	s.status.NeedsFDA = errors.Is(err, ErrFDARequired)
	s.status.LastErrMessage = redactSyncError(err)
	st := s.status
	cb := s.onStatus
	s.mu.Unlock()
	if cb != nil {
		cb(st)
	}
	return errors.Join(err, indexErr)
}

func sameCookiePayload(a, b SyncCookie) bool {
	return a.Value == b.Value &&
		a.Secure == b.Secure &&
		a.HTTPOnly == b.HTTPOnly &&
		a.SameSite == b.SameSite &&
		a.Expires.Unix() == b.Expires.Unix()
}

func redactSyncError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrFDARequired) {
		return ErrFDARequired.Error()
	}
	if errors.Is(err, ErrChromeSyncUnsupported) {
		return ErrChromeSyncUnsupported.Error()
	}
	if errors.Is(err, ErrKeychainUnavailable) {
		return ErrKeychainUnavailable.Error()
	}
	// 仅暴露高层错误分类，绝不拼入任何 Cookie 或密钥值。
	return "Chrome cookie sync failed"
}

var (
	// ErrChromeSyncUnsupported 表示当前平台不支持 Chrome Cookie 同步（仅 macOS 支持）。
	ErrChromeSyncUnsupported = errors.New("browser: Chrome cookie sync is only supported on macOS")
	// ErrFDARequired 表示 macOS 尚未授予 Plume 完全磁盘访问权限（Full Disk Access）。
	ErrFDARequired = errors.New("browser: macOS Full Disk Access permission required to read Chrome cookies")
	// ErrKeychainUnavailable 表示 macOS Keychain 不可用或用户拒绝授权，无法解密加密 Cookie。
	ErrKeychainUnavailable = errors.New("browser: macOS Keychain unavailable to decrypt Chrome cookies")
)

// SyncCookie 是领域层与底层 WebView Session 交换的纯值 Cookie 结构。
// 安全不变量：Value 严禁打印到日志、报错文本或工具输出。
type SyncCookie struct {
	Name        string
	Value       string
	Domain      string
	Path        string
	Expires     time.Time
	Secure      bool
	HTTPOnly    bool
	SameSite    string // "none" | "lax" | "strict" | ""
	Partitioned bool   // 来自 Chrome 分区 Cookie（top_frame_site_key 非空），同步引擎必须跳过
}

// Key 返回按 Domain + Path + Name 构成的唯一标识（绝不包含 Value）。
func (c SyncCookie) Key() string {
	path := strings.TrimSpace(c.Path)
	if path == "" {
		path = "/"
	}
	return strings.ToLower(strings.TrimSpace(c.Domain)) + "\x00" + path + "\x00" + c.Name
}

// String 实现 fmt.Stringer，严格遮蔽 Value 防止意外泄漏到日志。
func (c SyncCookie) String() string {
	return fmt.Sprintf("SyncCookie{domain=%q, path=%q, name=%q, value=<redacted>}", c.Domain, c.Path, c.Name)
}
