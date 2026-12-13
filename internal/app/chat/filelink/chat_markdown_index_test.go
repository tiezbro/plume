package filelink

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
)

func pauseScans(t *testing.T, index *WorkspaceIndexStore) func() {
	t.Helper()
	for range WorkspaceScanConcurrency {
		index.AcquireScanSlot()
	}
	held := true
	release := func() {
		if !held {
			return
		}
		held = false
		for range WorkspaceScanConcurrency {
			index.ReleaseScanSlot()
		}
	}
	t.Cleanup(release)
	return release
}

func TestLocatePathKeepsStaleMatchOnTTLExpiry(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "abs_target.go")
	if err := os.WriteFile(file, []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var index WorkspaceIndexStore
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(2 * time.Second)
	for {
		matches, ready := index.Locate("", file, nil)
		if ready && len(matches) == 1 {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatal("等待绝对路径初始索引就绪超时")
		}
	}

	resumeScans := pauseScans(t, &index)

	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	index.Mu.Lock()
	for _, entry := range index.Queries {
		entry.at = time.Now().Add(-workspaceIndexTTL - time.Second)
	}
	index.Mu.Unlock()

	matches, ready := index.Locate("", file, nil)
	if !ready || len(matches) != 1 {
		t.Fatalf("TTL 过期重扫期间应保留旧命中，got ready=%v matches=%v", ready, matches)
	}

	resumeScans()
	deadline = time.After(2 * time.Second)
	for {
		matches, ready = index.Locate("", file, nil)
		if ready && len(matches) == 0 {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatalf("后台重扫完成后应清除已删除文件命中，got ready=%v matches=%v", ready, matches)
		}
	}
}

func TestInvalidateMidScanTriggersFollowupRescan(t *testing.T) {
	dir := t.TempDir()
	initial := filepath.Join(dir, "initial.go")
	if err := os.WriteFile(initial, []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var index WorkspaceIndexStore
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(2 * time.Second)
	for {
		matches, ready := index.Locate(dir, "initial.go", nil)
		if ready && len(matches) == 1 {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatal("等待初始工作区索引就绪超时")
		}
	}

	resumeScans := pauseScans(t, &index)

	index.Invalidate(nil)

	var refreshCalls atomic.Int32
	var round1SawAdded atomic.Bool
	errCh := make(chan error, 1)
	followupDone := make(chan struct{})
	added := filepath.Join(dir, "added.go")
	index.Invalidate(func() {
		switch refreshCalls.Add(1) {
		case 1:
			if matches, ready := index.Locate(dir, "added.go", nil); ready && len(matches) > 0 {
				round1SawAdded.Store(true)
			}
			if err := os.WriteFile(added, []byte("package demo\n"), 0o644); err != nil {
				select {
				case errCh <- err:
				default:
				}
			}
		case 2:
			close(followupDone)
		}
	})

	resumeScans()
	select {
	case err := <-errCh:
		t.Fatal(err)
	case <-followupDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("扫描中并发 Invalidate 未触发自动补扫，refreshCalls=%d", refreshCalls.Load())
	}

	if round1SawAdded.Load() {
		t.Fatal("首轮扫描不应提前看到 added.go")
	}
	matches, ready := index.Locate(dir, "added.go", nil)
	if !ready || len(matches) != 1 || matches[0].RelPath != "added.go" {
		t.Fatalf("补扫完成后应命中新增文件 added.go，got ready=%v matches=%v", ready, matches)
	}
	if got := refreshCalls.Load(); got != 2 {
		t.Fatalf("期望首轮扫描与自动补扫各回调一次，got=%d", got)
	}
}

func TestRevisionForEvictsColdOnlyAndKeepsActiveSignal(t *testing.T) {
	var index WorkspaceIndexStore
	var activeCtx *ui.Context
	var activeRev uint64

	tt := ui.NewTester(func() {
		activeCtx = ui.Current()
		ui.Text(func() string {
			activeRev = index.RevisionFor(activeCtx)
			return fmt.Sprintf("rev=%d", activeRev)
		})
	}, 240, 80)
	tt.Frame()

	// 模拟 70 个瞬时窗口上下文已卸载（refs 归零），不应误杀活跃窗口的 revSig。
	index.Mu.Lock()
	for range 70 {
		coldCtx := &ui.Context{}
		index.revSigs[coldCtx] = &revSigEntry{sig: ui.NewSignal(uint64(0)), refs: 0}
	}
	index.Mu.Unlock()

	// 触发一次新窗口加入以激活冷条目清理。
	other := ui.NewTester(func() {
		otherCtx := ui.Current()
		ui.Text(func() string { return fmt.Sprintf("r=%d", index.RevisionFor(otherCtx)) })
	}, 120, 40)
	other.Frame()
	other.Close()

	index.Mu.Lock()
	_, activeKept := index.revSigs[activeCtx]
	mapLen := len(index.revSigs)
	index.Mu.Unlock()
	if !activeKept {
		t.Fatal("冷条目淘汰误杀了仍在活跃监听的窗口 revSig")
	}
	if mapLen > 10 {
		t.Fatalf("冷条目应已被淘汰回收，got mapLen=%d", mapLen)
	}

	nextRev := index.Revision.Add(1)
	index.notifyWorkspaceWaiters(nil, nextRev)
	tt.Frame()
	if activeRev != nextRev {
		t.Fatalf("活跃窗口应在通知后刷新修订号，got=%d want=%d", activeRev, nextRev)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("StaticEffects: %v", got)
	}
}

func TestInvalidateBurstCoalescedByDebounceAndCooldown(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	index := WorkspaceIndexStore{
		DebounceDelay:  40 * time.Millisecond,
		RescanCooldown: 400 * time.Millisecond,
	}
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(2 * time.Second)
	for {
		if _, ready := index.Locate(dir, "a.go", nil); ready {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatal("等待初始工作区索引超时")
		}
	}
	initialScans := index.ScanCount.Load()

	// 模拟 8 个并发子智能体短时间内疯狂触发 40 次 Invalidate，必须被合并为极少数全盘扫描。
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				index.Invalidate(nil)
			}
		}()
	}
	wg.Wait()

	// 等待防抖补扫与冷却合并窗口结束后核查总扫描次数。
	waitEnd := time.After(600 * time.Millisecond)
	<-waitEnd
	deltaScans := index.ScanCount.Load() - initialScans
	t.Logf("8并发×5次(共40次)高频 Invalidate 合并后全盘扫描次数=%d", deltaScans)
	if deltaScans == 0 || deltaScans > 4 {
		t.Fatalf("40次并发 Invalidate 应被防抖冷却合并至 1..4 次扫描，实际=%d", deltaScans)
	}
}

func TestResolveAbsoluteLocalFileRefAsyncZeroMainThreadStat(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "outside_note.md")
	if err := os.WriteFile(target, []byte("# note\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 暂停全局扫描槽位，验证带 Dispatch 的运行态调用 ResolveAbsoluteLocalFileRef 绝不在主线程阻塞或同步 lstat。
	resume := pauseScans(t, &MarkdownWorkspaceIndexes)
	dispatched := make(chan struct{}, 4)
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: filepath.Join(dir, ".plume-data")})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	rt.BindDispatch(func(fn func()) {
		if fn != nil {
			fn()
		}
		select {
		case dispatched <- struct{}{}:
		default:
		}
	})
	app := &state.App{RT: rt}

	ref0 := ResolveAbsoluteLocalFileRef(app, target, 12, 0)
	if ref0.Ok {
		t.Fatalf("后台扫描槽位暂停时主线程不应同步 stat 命中外部路径，got=%+v", ref0)
	}
	// 纯词法不安全路径必须零 syscall 立即拦截（即便是暂停槽位态也不开后台任务）。
	if bad := ResolveAbsoluteLocalFileRef(app, "/dev/null", 0, 0); bad.Ok {
		t.Fatalf("设备路径必须拦截，got=%+v", bad)
	}

	resume()
	select {
	case <-dispatched:
	case <-time.After(2 * time.Second):
		t.Fatal("后台外部路径探测完成后应触发 Dispatch 刷新通知")
	}

	ref1 := ResolveAbsoluteLocalFileRef(app, target, 12, 0)
	if !ref1.Ok || !ref1.External || ref1.AbsPath != target || ref1.Line != 12 {
		t.Fatalf("后台探测完成后再次渲染应秒命中缓存，got=%+v", ref1)
	}
	// 已签发的 LocalLinkScheme 令牌在渲染热路径解析不得同步触发真盘 lstat（即便目标文件已删，词法复核仍走纯内存）。
	tok := EncodeLocalFileLinkDest(ref1)
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	v := newView(app, nil)
	got, ready := v.resolveWorkspaceFileRefUncachedFor(dir, "", tok, nil)
	if !ready || !got.Ok || got.AbsPath != target {
		t.Fatalf("LocalLinkScheme 渲染热路径应纯内存词法复核零 lstat，got=%+v ready=%v", got, ready)
	}
}
