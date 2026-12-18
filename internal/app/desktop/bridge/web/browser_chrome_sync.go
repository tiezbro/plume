// browser_chrome_sync.go 实现零互斥锁 macOS Chrome 登录态 Cookie 单向同步调度器与差量同步引擎：
// 默认关闭、15s 轮询、单向含删、保留仅 Plume 站点 Cookie、跳过分区 Cookie、关闭时清除已同步项，
// 严禁任何 Cookie 值进入日志、错误消息或模型上下文。
package web

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"plume/internal/infra/storage/jsonstore"
)

// ChromeSyncInterval 是 Chrome Cookie 单向轮询同步周期（15 秒）。
const ChromeSyncInterval = 15 * time.Second

var (
	// ErrChromeSyncUnsupported 表示当前平台不支持 Chrome Cookie 同步（仅 macOS 支持）。
	ErrChromeSyncUnsupported = errors.New("browser: Chrome cookie sync is only supported on macOS")
	// ErrFDARequired 表示 macOS 尚未授予 Plume 完全磁盘访问权限（Full Disk Access）。
	ErrFDARequired = errors.New("browser: macOS Full Disk Access permission required to read Chrome cookies")
	// ErrKeychainUnavailable 表示 macOS Keychain 不可用或用户拒绝授权，无法解密加密 Cookie。
	ErrKeychainUnavailable = errors.New("browser: macOS Keychain unavailable to decrypt Chrome cookies")
)

// SyncCookie 是领域层与底层 WebView Session 交换的纯值 Cookie 结构（Value 严禁打印或落日志）。
type SyncCookie struct {
	Name        string
	Value       string
	Domain      string
	Path        string
	Expires     time.Time
	Secure      bool
	HTTPOnly    bool
	SameSite    string // "none" | "lax" | "strict" | ""
	Partitioned bool   // 来自 Chrome 分区 Cookie，同步引擎必须跳过
}

// Key 返回按 Domain + Path + Name 构成的唯一标识（绝不包含 Value）。
func (c SyncCookie) Key() string {
	path := strings.TrimSpace(c.Path)
	if path == "" {
		path = "/"
	}
	return strings.ToLower(strings.TrimSpace(c.Domain)) + "\x00" + path + "\x00" + c.Name
}

// String 实现 fmt.Stringer，严格遮蔽 Value 防止意外泄漏到日志或报错。
func (c SyncCookie) String() string {
	return fmt.Sprintf("SyncCookie{domain=%q, path=%q, name=%q, value=<redacted>}", c.Domain, c.Path, c.Name)
}

// ChromeCookieReader 由平台实现或单测 Fake 提供，用于读取 Chrome 当前 Cookie 快照。
type ChromeCookieReader interface {
	CheckAccess(profile string) error
	ReadCookies(ctx context.Context, profile string) ([]SyncCookie, error)
}

// SessionCookieSink 由 plume-browser 独立分区或单测 Fake 实现，用于写入/删除目标 Cookie。
type SessionCookieSink interface {
	SetCookie(c SyncCookie) error
	DeleteCookie(c SyncCookie) error
}

// ChromeProfileInfo 描述从 Chrome Local State 或配置目录解析出的单个配置文件脱敏元数据。
type ChromeProfileInfo struct {
	Dir         string
	DisplayName string
	Active      bool
	CookiesPath string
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

// cleanupIndex 仅保留关闭时删除导入项所需的身份与暂停态，绝不持久化登录值。
type cleanupIndex struct {
	Keys   []string `json:"keys,omitempty"`
	Paused bool     `json:"paused,omitempty"`
}

type chromeSyncState struct {
	index       *jsonstore.Store[cleanupIndex]
	stamp       time.Time
	fingerprint string
	interval    time.Duration
	profile     string
	enabled     bool
	reqSeq      uint64
	desiredOn   bool
	synced      map[string]SyncCookie
	status      ChromeSyncStatus
	cancel      context.CancelFunc
	doneCh      chan struct{}
	onStatus    func(ChromeSyncStatus)
}

func (s *chromeSyncState) clone() *chromeSyncState {
	out := *s
	out.synced = maps.Clone(s.synced)
	if out.synced == nil {
		out.synced = map[string]SyncCookie{}
	}
	return &out
}

// ChromeSyncer 管理无互斥锁的 15s 轮询单向同步（含删除）、保留 Plume 自建 Cookie 以及关闭清除。
type ChromeSyncer struct {
	opSem    chan struct{} // 串行化 Configure 与 Stop，防止并发竞态与协程复活
	cycleSem chan struct{} // 串行化单轮同步、关闭清理与索引恢复
	reader   ChromeCookieReader
	sink     SessionCookieSink
	st       atomic.Pointer[chromeSyncState]
}

// NewChromeSyncer 构造 Chrome Cookie 单向同步调度器。
func NewChromeSyncer(reader ChromeCookieReader, sink SessionCookieSink) *ChromeSyncer {
	if reader == nil {
		reader = defaultChromeCookieReader()
	}
	s := &ChromeSyncer{
		opSem:    make(chan struct{}, 1),
		cycleSem: make(chan struct{}, 1),
		reader:   reader,
		sink:     sink,
	}
	s.st.Store(&chromeSyncState{
		interval: ChromeSyncInterval,
		synced:   map[string]SyncCookie{},
		status:   ChromeSyncStatus{Supported: isChromeSyncSupported()},
	})
	return s
}

func (s *ChromeSyncer) loadState() *chromeSyncState {
	if cur := s.st.Load(); cur != nil {
		return cur
	}
	return &chromeSyncState{interval: ChromeSyncInterval, synced: map[string]SyncCookie{}}
}

func (s *ChromeSyncer) mutate(fn func(next *chromeSyncState)) *chromeSyncState {
	for {
		cur := s.st.Load()
		next := cur.clone()
		fn(next)
		if s.st.CompareAndSwap(cur, next) {
			return next
		}
	}
}

// LoadCleanupIndex 在启动前恢复清理范围，确保关闭同步无需重新取得源端授权。
func (s *ChromeSyncer) LoadCleanupIndex(path string) error {
	if s == nil || strings.TrimSpace(path) == "" {
		return nil
	}
	s.cycleSem <- struct{}{}
	defer func() { <-s.cycleSem }()

	store := jsonstore.New(jsonstore.Options[cleanupIndex]{Path: path})
	index, err := store.Load()
	if err != nil {
		s.markCleanupIndexError(err)
		return err
	}
	entries := make(map[string]SyncCookie, len(index.Keys))
	for _, key := range index.Keys {
		parts := strings.Split(key, "\x00")
		if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
			parseErr := errors.New("browser: invalid cleanup index")
			s.markCleanupIndexError(parseErr)
			return parseErr
		}
		entries[key] = SyncCookie{Domain: parts[0], Path: parts[1], Name: parts[2]}
	}
	s.mutate(func(next *chromeSyncState) {
		next.index = store
		next.synced = entries
		next.status.Paused = index.Paused
		next.status.SyncedCount = len(entries)
	})
	return nil
}

func (s *ChromeSyncer) saveIndex(entries map[string]SyncCookie, paused bool) error {
	idxStore := s.loadState().index
	if idxStore == nil {
		return nil
	}
	index := cleanupIndex{Paused: paused}
	for key := range entries {
		index.Keys = append(index.Keys, key)
	}
	slices.Sort(index.Keys)
	return idxStore.Save(index)
}

// SetOnStatus 注册脱敏状态变更回调。
func (s *ChromeSyncer) SetOnStatus(fn func(ChromeSyncStatus)) {
	if s == nil {
		return
	}
	s.mutate(func(next *chromeSyncState) { next.onStatus = fn })
}

// SetInterval 允许测试注入短轮询周期。
func (s *ChromeSyncer) SetInterval(d time.Duration) {
	if s == nil || d <= 0 {
		return
	}
	s.mutate(func(next *chromeSyncState) { next.interval = d })
}

// Status 返回当前脱敏状态快照。
func (s *ChromeSyncer) Status() ChromeSyncStatus {
	if s == nil {
		return ChromeSyncStatus{}
	}
	return s.loadState().status
}

// IsPolling 报告后台 15s Chrome Cookie 轮询协程当前是否处于运行状态。
func (s *ChromeSyncer) IsPolling() bool {
	if s == nil {
		return false
	}
	cur := s.loadState()
	if !cur.enabled || cur.doneCh == nil {
		return false
	}
	select {
	case <-cur.doneCh:
		return false
	default:
		return true
	}
}

func notifySyncStatus(st *chromeSyncState) {
	if st != nil && st.onStatus != nil {
		st.onStatus(st.status)
	}
}

func (s *ChromeSyncer) markCleanupIndexError(err error) {
	after := s.mutate(func(next *chromeSyncState) {
		next.status.Paused = true
		next.status.LastErrMessage = redactSyncError(err)
	})
	notifySyncStatus(after)
}

// RetryOrSync 在已启用 Chrome 同步且处于暂停态或轮询已停止时重建 15s 周期轮询，否则仅执行单次同步。
func (s *ChromeSyncer) RetryOrSync(ctx, lifeCtx context.Context, enabled bool, profile string) error {
	if s == nil {
		return nil
	}
	st := s.Status()
	if enabled && (st.Paused || !s.IsPolling()) {
		return s.RequestConfiguration(true, profile)(lifeCtx)
	}
	return s.SyncOnce(ctx)
}

// Configure 按开关启停后台 15s 轮询；从开切到关时立即清除所有曾由 Chrome 同步写入的 Cookie。
func (s *ChromeSyncer) Configure(parent context.Context, enabled bool, profile string) error {
	return s.RequestConfiguration(enabled, profile)(parent)
}

// DesiredRunning 报告最近一次原子签发的启停意向是否为运行态，防止在途 RequestStop 期间误判 IsPolling 跳过重启。
func (s *ChromeSyncer) DesiredRunning() bool {
	return s != nil && s.loadState().desiredOn
}

// RequestConfiguration 原子签发配置变更序号并返回后台执行闭包，过期请求不得覆盖新配置。
func (s *ChromeSyncer) RequestConfiguration(enabled bool, profile string) func(context.Context) error {
	var req uint64
	s.mutate(func(next *chromeSyncState) {
		next.reqSeq++
		req = next.reqSeq
		next.desiredOn = enabled
	})
	return func(parent context.Context) error {
		return s.configure(parent, enabled, profile, req)
	}
}

// RequestStop 在单次原子状态变更中同时递增序号、置空运行意向并捕获当前在途 cancel，
// 彻底杜绝旧停止请求唤醒后误取消由更新 RequestConfiguration 启动的新轮询上下文。
func (s *ChromeSyncer) RequestStop() func() {
	if s == nil {
		return nil
	}
	var (
		req        uint64
		wasDesired bool
		wasPolling bool
		cancel     context.CancelFunc
	)
	s.mutate(func(next *chromeSyncState) {
		wasDesired = next.desiredOn
		wasPolling = next.cancel != nil
		next.desiredOn = false
		next.reqSeq++
		req = next.reqSeq
		cancel = next.cancel
	})
	if cancel != nil {
		cancel()
	}
	if !wasDesired && !wasPolling {
		return nil
	}
	return func() {
		s.opSem <- struct{}{}
		defer func() { <-s.opSem }()
		if s.loadState().reqSeq != req {
			return
		}
		s.stopLocked()
	}
}

func (s *ChromeSyncer) configure(parent context.Context, enabled bool, profile string, req uint64) error {
	if parent == nil {
		parent = context.Background()
	}
	prof := strings.TrimSpace(profile)

	s.opSem <- struct{}{}
	if s.loadState().reqSeq != req {
		<-s.opSem
		return context.Canceled
	}
	s.stopLocked()

	if !enabled {
		clearErr := s.ClearSynced()
		after := s.mutate(func(next *chromeSyncState) {
			next.enabled = false
			next.profile = prof
			next.status.Enabled = false
			next.status.NeedsFDA = false
			next.status.Paused = false
			next.status.ActiveProfile = ""
			next.status.SyncedCount = len(next.synced)
			if clearErr != nil {
				next.status.LastErrMessage = redactSyncError(clearErr)
			} else {
				next.status.LastErrMessage = ""
			}
		})
		<-s.opSem
		notifySyncStatus(after)
		return clearErr
	}

	cur := s.loadState()
	if !cur.status.Supported {
		<-s.opSem
		return ErrChromeSyncUnsupported
	}
	if err := parent.Err(); err != nil {
		<-s.opSem
		return err
	}

	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	firstErrCh := make(chan error, 1)
	interval := cur.interval

	var aborted bool
	s.mutate(func(next *chromeSyncState) {
		aborted = next.reqSeq != req || !next.desiredOn
		if aborted {
			return
		}
		next.enabled = true
		next.profile = prof
		next.status.Enabled = true
		next.cancel = cancel
		next.doneCh = done
	})
	<-s.opSem
	if aborted {
		cancel()
		return context.Canceled
	}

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
	if s == nil {
		return
	}
	var cancel context.CancelFunc
	s.mutate(func(next *chromeSyncState) {
		next.desiredOn = false
		next.reqSeq++
		cancel = next.cancel
	})
	if cancel != nil {
		cancel()
	}
	s.opSem <- struct{}{}
	defer func() { <-s.opSem }()
	s.stopLocked()
}

func (s *ChromeSyncer) stopLocked() {
	var cancel context.CancelFunc
	var done chan struct{}
	s.mutate(func(next *chromeSyncState) {
		cancel = next.cancel
		done = next.doneCh
		next.cancel = nil
		next.doneCh = nil
		next.enabled = false
		next.status.Enabled = false
	})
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
	s.cycleSem <- struct{}{}
	defer func() { <-s.cycleSem }()

	if err := ctx.Err(); err != nil {
		return err
	}
	cur := s.loadState()
	reader, sink, prof := s.reader, s.sink, cur.profile
	prev := maps.Clone(cur.synced)
	if prev == nil {
		prev = map[string]SyncCookie{}
	}
	if reader == nil || sink == nil {
		return nil
	}

	var stamp time.Time
	var fingerprint string
	if source, ok := reader.(interface{ SourceFingerprint(string) string }); ok {
		fingerprint = source.SourceFingerprint(prof)
		if !manual && fingerprint != "" && fingerprint == cur.fingerprint {
			return nil
		}
	} else if source, ok := reader.(interface{ ModifiedAt(string) time.Time }); ok {
		stamp = source.ModifiedAt(prof)
		if !manual && !stamp.IsZero() && stamp.Equal(cur.stamp) {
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

	nextCookies := make(map[string]SyncCookie, len(rawCookies))
	skippedPart := 0
	for _, c := range rawCookies {
		if c.Partitioned {
			skippedPart++
			continue
		}
		if strings.TrimSpace(c.Domain) == "" || strings.TrimSpace(c.Name) == "" {
			continue
		}
		nextCookies[c.Key()] = c
	}

	var firstErr error
	updated := maps.Clone(prev)
	for key, c := range nextCookies {
		if err := ctx.Err(); err != nil {
			return s.persistCanceledProgress(err, updated)
		}
		if old, existed := prev[key]; existed && sameCookiePayload(old, c) {
			continue
		}
		if err := sink.SetCookie(c); err != nil {
			// 单条遗留或格式不兼容的 Chrome Cookie 仅跳过，避免拖垮整条 15s 轮询链路。
			if errors.Is(err, errSkipInvalidCookie) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		updated[key] = c
	}
	for key, old := range prev {
		if err := ctx.Err(); err != nil {
			return s.persistCanceledProgress(err, updated)
		}
		if _, stillPresent := nextCookies[key]; stillPresent {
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
	activeProf := prof
	if resolver, ok := reader.(interface{ ResolvedProfile(string) string }); ok {
		if resolved := strings.TrimSpace(resolver.ResolvedProfile(prof)); resolved != "" {
			activeProf = resolved
		}
	}
	after := s.mutate(func(next *chromeSyncState) {
		next.synced = updated
		if firstErr == nil {
			next.stamp = stamp
			next.fingerprint = fingerprint
		}
		next.status.Paused = firstErr != nil
		next.status.NeedsFDA = false
		next.status.ActiveProfile = activeProf
		next.status.SyncedCount = len(updated)
		next.status.SkippedPart = skippedPart
		next.status.LastSyncAt = time.Now()
		if firstErr != nil {
			next.status.LastErrMessage = redactSyncError(firstErr)
		} else {
			next.status.LastErrMessage = ""
		}
	})
	notifySyncStatus(after)
	return firstErr
}

// ClearSynced 删除所有曾由 Chrome 同步过来的 Cookie，同时保留仅在 Plume 中建立的站点 Cookie。
func (s *ChromeSyncer) ClearSynced() error {
	s.cycleSem <- struct{}{}
	defer func() { <-s.cycleSem }()

	cur := s.loadState()
	prev := maps.Clone(cur.synced)
	if s.sink == nil && len(prev) > 0 {
		return errors.New("browser: session unavailable for cleanup")
	}
	var firstErr error
	remaining := make(map[string]SyncCookie)
	for k, c := range prev {
		if err := s.sink.DeleteCookie(c); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			remaining[k] = c
		}
	}
	if err := s.saveIndex(remaining, false); err != nil {
		firstErr = errors.Join(firstErr, err)
	}
	s.mutate(func(next *chromeSyncState) {
		next.stamp = time.Time{}
		next.fingerprint = ""
		next.synced = remaining
		next.status.SyncedCount = len(remaining)
	})
	return firstErr
}

func (s *ChromeSyncer) persistCanceledProgress(ctxErr error, updated map[string]SyncCookie) error {
	after := s.mutate(func(next *chromeSyncState) {
		next.synced = maps.Clone(updated)
		next.status.SyncedCount = len(updated)
	})
	if err := s.saveIndex(updated, after.status.Paused); err != nil {
		s.markCleanupIndexError(err)
		return errors.Join(ctxErr, err)
	}
	return ctxErr
}

func (s *ChromeSyncer) recordSyncError(err error) error {
	snapshot := maps.Clone(s.loadState().synced)
	indexErr := s.saveIndex(snapshot, true)
	after := s.mutate(func(next *chromeSyncState) {
		next.status.Paused = true
		next.status.NeedsFDA = errors.Is(err, ErrFDARequired)
		next.status.LastErrMessage = redactSyncError(err)
	})
	notifySyncStatus(after)
	return errors.Join(err, indexErr)
}
