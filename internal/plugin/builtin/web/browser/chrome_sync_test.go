// chrome_sync_test.go 验证 Chrome Cookie 单向含删同步、保留仅 Plume 站点登录 Cookie、
// 跳过分区 Cookie、FDA 权限错误上报、关闭开关清除以及 Cookie 明文严禁泄漏到日志/错误文本。
package browser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func (s *ChromeSyncer) waitWorkerDoneForTest(t *testing.T, timeout time.Duration) {
	t.Helper()
	s.mu.Lock()
	done := s.doneCh
	s.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("后台同步轮询协程未在预期时间内停止")
	}
}

type timedTestReader struct {
	fakeCookieReader
	stamp atomic.Int64
	reads atomic.Int32
}

func (r *timedTestReader) ModifiedAt(string) time.Time {
	return time.Unix(r.stamp.Load(), 0)
}

func (r *timedTestReader) ReadCookies(ctx context.Context, profile string) ([]SyncCookie, error) {
	r.reads.Add(1)
	return r.fakeCookieReader.ReadCookies(ctx, profile)
}

func TestChromePollingTracksChangesAndStopsAfterLaterDenial(t *testing.T) {
	r := &timedTestReader{}
	s := NewChromeSyncer(r, newFakeCookieSink())
	s.status.Supported = true
	s.SetInterval(5 * time.Millisecond)
	defer s.Stop()
	older := s.RequestConfiguration(true, "Default")
	if err := s.Configure(t.Context(), false, "Default"); err != nil {
		t.Fatal(err)
	}
	if err := older(t.Context()); !errors.Is(err, context.Canceled) || r.reads.Load() != 0 {
		t.Fatal("关闭后过期的启用请求不应访问来源")
	}
	if err := s.Configure(t.Context(), true, "Default"); err != nil {
		t.Fatal(err)
	}
	if err := s.syncOnce(t.Context(), false); err != nil || r.reads.Load() != 1 {
		t.Fatalf("未变化的来源不应反复读取：%v", err)
	}
	r.stamp.Add(1)
	if err := s.syncOnce(t.Context(), false); err != nil || r.reads.Load() != 2 {
		t.Fatalf("来源更新后应只处理一次：%v", err)
	}
	r.mu.Lock()
	r.err = ErrKeychainUnavailable
	r.mu.Unlock()
	r.stamp.Add(1)
	s.waitWorkerDoneForTest(t, 2*time.Second)
	if !s.Status().Paused || s.Status().LastErrMessage == "" {
		t.Fatal("授权失效后应显示暂停状态")
	}
}

func TestChromeAccessFailureStopsPolling(t *testing.T) {
	for _, denied := range []error{ErrKeychainUnavailable, ErrFDARequired} {
		reader := &fakeCookieReader{err: denied}
		s := NewChromeSyncer(reader, newFakeCookieSink())
		path := filepath.Join(t.TempDir(), "cleanup.json")
		if err := s.LoadCleanupIndex(path); err != nil {
			t.Fatal(err)
		}
		s.status.Supported = true
		defer s.Stop()
		if err := s.Configure(t.Context(), true, "Default"); !errors.Is(err, denied) {
			t.Fatalf("首次拒绝应保留错误分类，got=%v", err)
		}
		s.waitWorkerDoneForTest(t, time.Second)
		restarted := NewChromeSyncer(reader, newFakeCookieSink())
		if err := restarted.LoadCleanupIndex(path); err != nil || !restarted.Status().Paused {
			t.Fatalf("重启后应保留授权暂停状态：%v", err)
		}
		reader.mu.Lock()
		reader.err = nil
		reader.mu.Unlock()
		if err := s.Configure(t.Context(), true, "Default"); err != nil || s.Status().LastErrMessage != "" {
			t.Fatalf("主动重试后状态未恢复：%v", err)
		}
	}
}

func TestChromeDisableAfterRestartKeepsLocalEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cleanup.json")
	source := SyncCookie{Domain: "remote.example.com", Name: "fixture", Path: "/", Value: "synthetic-test-only"}
	local := SyncCookie{Domain: "local.example.com", Name: "fixture", Path: "/"}
	reader := &fakeCookieReader{cookies: []SyncCookie{source}}
	sink := newFakeCookieSink()
	if err := sink.SetCookie(local); err != nil {
		t.Fatal(err)
	}
	first := NewChromeSyncer(reader, sink)
	if err := first.LoadCleanupIndex(path); err != nil {
		t.Fatal(err)
	}
	if err := first.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	first.Stop()
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), source.Value) || !sink.Has(source) {
		t.Fatalf("清理索引必须仅包含定位信息，err=%v", err)
	}
	next := NewChromeSyncer(&fakeCookieReader{err: ErrKeychainUnavailable}, sink)
	if err := next.LoadCleanupIndex(path); err != nil {
		t.Fatal(err)
	}
	if err := next.Configure(t.Context(), false, "Default"); err != nil || sink.Has(source) || !sink.Has(local) {
		t.Fatalf("重启后关闭应精确清理以前的导入项，err=%v", err)
	}
}

type fakeCookieReader struct {
	mu      sync.Mutex
	err     error
	cookies []SyncCookie
}

func (r *fakeCookieReader) CheckAccess(string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *fakeCookieReader) ReadCookies(_ context.Context, _ string) ([]SyncCookie, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	return append([]SyncCookie(nil), r.cookies...), nil
}

type fakeCookieSink struct {
	mu      sync.Mutex
	cookies map[string]SyncCookie
}

func newFakeCookieSink() *fakeCookieSink {
	return &fakeCookieSink{cookies: map[string]SyncCookie{}}
}

func (s *fakeCookieSink) SetCookie(c SyncCookie) error {
	s.mu.Lock()
	s.cookies[c.Key()] = c
	s.mu.Unlock()
	return nil
}

func (s *fakeCookieSink) DeleteCookie(c SyncCookie) error {
	s.mu.Lock()
	delete(s.cookies, c.Key())
	s.mu.Unlock()
	return nil
}

func (s *fakeCookieSink) Has(c SyncCookie) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.cookies[c.Key()]
	return ok
}

func TestChromeSyncOneWayDeletePreservePlumeSkipPartitionedAndClearOnDisable(t *testing.T) {
	secretValue := "super-secret-session-token-999"
	plumeOnly := SyncCookie{Domain: "plume-only.example.com", Path: "/", Name: "sid", Value: "plume-local-login"}
	chromeNormal := SyncCookie{Domain: "github.com", Path: "/", Name: "user_session", Value: secretValue, Secure: true, HTTPOnly: true}
	chromeRemoved := SyncCookie{Domain: "docs.example.com", Path: "/", Name: "auth", Value: "old-val"}
	chromePartitioned := SyncCookie{Domain: "embed.example.com", Path: "/", Name: "part", Value: "p-val", Partitioned: true}

	// 1. Cookie.String() 绝不暴露明文 Value。
	if strings.Contains(chromeNormal.String(), secretValue) {
		t.Fatalf("SyncCookie.String must redact value, got %q", chromeNormal.String())
	}

	sink := newFakeCookieSink()
	_ = sink.SetCookie(plumeOnly)

	reader := &fakeCookieReader{cookies: []SyncCookie{chromeNormal, chromeRemoved, chromePartitioned}}
	syncer := NewChromeSyncer(reader, sink)
	syncer.status.Supported = true // 全平台无头测试同步核心逻辑

	// 2. 首次同步：写入未分区 Chrome Cookie，跳过分区 Cookie，保留 Plume 独有 Cookie。
	if err := syncer.SyncOnce(context.Background()); err != nil {
		t.Fatalf("first SyncOnce failed: %v", err)
	}
	if !sink.Has(chromeNormal) || !sink.Has(chromeRemoved) {
		t.Fatal("expected non-partitioned Chrome cookies synced")
	}
	if sink.Has(chromePartitioned) {
		t.Fatal("partitioned cookie must be skipped")
	}
	if !sink.Has(plumeOnly) {
		t.Fatal("Plume-only cookie must be preserved")
	}
	st := syncer.Status()
	if st.SyncedCount != 2 || st.SkippedPart != 1 {
		t.Fatalf("unexpected sync status: %+v", st)
	}

	// 3. 单向含删：Chrome 侧删掉 chromeRemoved 后，同步从 Plume 移除它，但保留 plumeOnly。
	reader.mu.Lock()
	reader.cookies = []SyncCookie{chromeNormal}
	reader.mu.Unlock()
	if err := syncer.SyncOnce(context.Background()); err != nil {
		t.Fatalf("second SyncOnce failed: %v", err)
	}
	if sink.Has(chromeRemoved) {
		t.Fatal("deleted Chrome cookie should be deleted from Plume")
	}
	if !sink.Has(chromeNormal) || !sink.Has(plumeOnly) {
		t.Fatal("active Chrome cookie and Plume-only cookie must remain")
	}

	// 4. 关闭同步开关时清除全部 Chrome 同步项，同时保留仅 Plume 站点登录 Cookie。
	if err := syncer.Configure(context.Background(), false, "Default"); err != nil {
		t.Fatalf("disable sync failed: %v", err)
	}
	if sink.Has(chromeNormal) {
		t.Fatal("disabling sync must clear synced Chrome cookies")
	}
	if !sink.Has(plumeOnly) {
		t.Fatal("disabling sync must NOT delete Plume-only cookies")
	}

	// 5. FDA 权限不足时标记 NeedsFDA 且错误文案不含任何 Cookie 明文。
	reader.mu.Lock()
	reader.err = ErrFDARequired
	reader.mu.Unlock()
	err := syncer.SyncOnce(context.Background())
	if err == nil || !syncer.Status().NeedsFDA {
		t.Fatalf("expected NeedsFDA=true on ErrFDARequired, err=%v st=%+v", err, syncer.Status())
	}
	if strings.Contains(syncer.Status().LastErrMessage, secretValue) {
		t.Fatal("status error must never leak cookie value")
	}
}

type blockingCookieReader struct {
	entered chan struct{}
}

func (r *blockingCookieReader) CheckAccess(string) error { return nil }
func (r *blockingCookieReader) ReadCookies(ctx context.Context, _ string) ([]SyncCookie, error) {
	select {
	case r.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

type flakyCookieSink struct {
	mu          sync.Mutex
	failSetName string
	failDelName string
	cookies     map[string]SyncCookie
}

func (s *flakyCookieSink) SetCookie(c SyncCookie) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Name == s.failSetName {
		return errors.New("simulated set failure")
	}
	s.cookies[c.Key()] = c
	return nil
}

func (s *flakyCookieSink) DeleteCookie(c SyncCookie) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Name == s.failDelName {
		return errors.New("simulated delete failure")
	}
	delete(s.cookies, c.Key())
	return nil
}

func TestChromeSyncConcurrentConfigureStopNoDeadlockAndPartialFailureTracking(t *testing.T) {
	// 1. 首轮 SyncOnce 阻塞时并发 Stop() 绝不死锁，且快速收敛退出（L2-10）。
	bReader := &blockingCookieReader{entered: make(chan struct{}, 2)}
	syncer := NewChromeSyncer(bReader, newFakeCookieSink())
	syncer.status.Supported = true
	syncer.SetInterval(20 * time.Millisecond)

	cfgDone := make(chan error, 1)
	go func() {
		cfgDone <- syncer.Configure(context.Background(), true, "Default")
	}()
	<-bReader.entered

	stopDone := make(chan struct{})
	go func() {
		syncer.Stop()
		close(stopDone)
	}()

	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() deadlocked while Configure() was blocked in initial SyncOnce")
	}
	select {
	case <-cfgDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Configure() did not unwind after Stop()")
	}

	// 2. 已取消的 parent context 调用 Configure(true) 绝不启动后台协程。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := syncer.Configure(canceledCtx, true, "Default"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on canceled parent, got %v", err)
	}
	if syncer.Status().Enabled {
		t.Fatal("syncer must stay disabled when parent context already canceled")
	}

	// 3. 并发反复 Configure/Stop 在 -race 下无竞态、无死锁。
	fastReader := &fakeCookieReader{cookies: []SyncCookie{{Domain: "a.example.com", Path: "/", Name: "k", Value: "v"}}}
	syncer2 := NewChromeSyncer(fastReader, newFakeCookieSink())
	syncer2.status.Supported = true
	syncer2.SetInterval(10 * time.Millisecond)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		on := i%2 == 0
		go func() {
			defer wg.Done()
			_ = syncer2.Configure(context.Background(), on, "Default")
			syncer2.Stop()
		}()
	}
	wg.Wait()
	syncer2.Stop()

	// 4. 仅对成功写入/删除的 Cookie 更新 s.synced（L2-10 / L4-06）。
	cGood := SyncCookie{Domain: "good.example.com", Path: "/", Name: "ok", Value: "1"}
	cFail := SyncCookie{Domain: "fail.example.com", Path: "/", Name: "bad", Value: "2"}
	flaky := &flakyCookieSink{failSetName: "bad", cookies: map[string]SyncCookie{}}
	r3 := &fakeCookieReader{cookies: []SyncCookie{cGood, cFail}}
	s3 := NewChromeSyncer(r3, flaky)
	s3.status.Supported = true

	if err := s3.SyncOnce(context.Background()); err == nil {
		t.Fatal("expected partial SetCookie failure returned")
	}
	if got := s3.Status().SyncedCount; got != 1 {
		t.Fatalf("failed SetCookie must NOT be recorded in s.synced, expected SyncedCount=1 got %d", got)
	}

	// 恢复 SetCookie 成功，下一轮自动补写 cFail。
	flaky.mu.Lock()
	flaky.failSetName = ""
	flaky.mu.Unlock()
	if err := s3.SyncOnce(context.Background()); err != nil {
		t.Fatalf("retry SyncOnce should succeed: %v", err)
	}
	if got := s3.Status().SyncedCount; got != 2 {
		t.Fatalf("expected SyncedCount=2 after retry, got %d", got)
	}

	// DeleteCookie 失败时应保留在 s.synced 中，待下次恢复成功删除。
	flaky.mu.Lock()
	flaky.failDelName = "bad"
	flaky.mu.Unlock()
	r3.mu.Lock()
	r3.cookies = []SyncCookie{cGood}
	r3.mu.Unlock()
	if err := s3.SyncOnce(context.Background()); err == nil {
		t.Fatal("expected DeleteCookie failure returned")
	}
	if got := s3.Status().SyncedCount; got != 2 {
		t.Fatalf("failed DeleteCookie must remain in s.synced for retry, got SyncedCount=%d", got)
	}
	flaky.mu.Lock()
	flaky.failDelName = ""
	flaky.mu.Unlock()
	if err := s3.SyncOnce(context.Background()); err != nil {
		t.Fatalf("retry delete should succeed: %v", err)
	}
	if got := s3.Status().SyncedCount; got != 1 {
		t.Fatalf("expected SyncedCount=1 after delete retry, got %d", got)
	}
}
