package updater

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/app/state"
)

type fakeRelease struct {
	version string
	notes   string

	startedCh chan struct{}
	finishCh  chan struct{}
	attempts  atomic.Int32
}

func (f *fakeRelease) Version() string { return f.version }
func (f *fakeRelease) Notes() string   { return f.notes }
func (f *fakeRelease) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	attempt := f.attempts.Add(1)
	progress(50, 100)
	if attempt == 1 {
		select {
		case f.startedCh <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	}
	progress(100, 100)
	select {
	case f.finishCh <- struct{}{}:
	default:
	}
	return nil
}

func TestPauseAndResumePendingUpdatePreservesProgressWithoutError(t *testing.T) {
	var mu sync.Mutex
	app := &state.App{
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				mu.Lock()
				defer mu.Unlock()
				fn()
			},
		}),
	}
	t.Cleanup(func() { app.RT.Close(time.Second, nil, nil) })
	rel := &fakeRelease{
		version:   "1.2.0",
		notes:     "## 中文\n- 修复问题\n\n## English\n- Fixed issues",
		startedCh: make(chan struct{}, 1),
		finishCh:  make(chan struct{}, 1),
	}
	app.HostRuntime.Upd = state.UpdateState{
		Status:  state.UpdateAvailable,
		Version: rel.version,
		Notes:   rel.notes,
		Release: rel,
	}

	InstallPendingUpdate(app)
	select {
	case <-rel.startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待首次下载启动超时")
	}

	// 暂停下载：应保留 50/100 进度并切换至 UpdatePaused，且不记录错误。
	mu.Lock()
	PausePendingUpdate(app)
	mu.Unlock()

	pauseDeadline := time.After(2 * time.Second)
	pauseTicker := time.NewTicker(10 * time.Millisecond)
	defer pauseTicker.Stop()
	for {
		mu.Lock()
		st, errTxt, dl, tot := app.HostRuntime.Upd.Status, app.HostRuntime.Upd.ErrText, app.HostRuntime.Upd.Downloaded, app.HostRuntime.Upd.Total
		hasInd := HasUpdateIndicator(app)
		cancelCleared := app.HostRuntime.Upd.Cancel == nil
		mu.Unlock()
		if st == state.UpdatePaused && cancelCleared {
			if errTxt != "" || dl != 50 || tot != 100 || !hasInd {
				t.Fatalf("暂停态不符合预期：status=%v err=%q progress=%d/%d indicator=%v", st, errTxt, dl, tot, hasInd)
			}
			break
		}
		select {
		case <-pauseDeadline:
			t.Fatalf("等待暂停结算超时：status=%v cancelCleared=%v", st, cancelCleared)
		case <-pauseTicker.C:
		}
	}

	// 继续下载：应顺利完成并到达 UpdateReady。
	mu.Lock()
	ResumePendingUpdate(app)
	mu.Unlock()
	select {
	case <-rel.finishCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待继续下载完成超时")
	}

	readyDeadline := time.After(2 * time.Second)
	readyTicker := time.NewTicker(10 * time.Millisecond)
	defer readyTicker.Stop()
	for {
		mu.Lock()
		st, dl, tot := app.HostRuntime.Upd.Status, app.HostRuntime.Upd.Downloaded, app.HostRuntime.Upd.Total
		mu.Unlock()
		if st == state.UpdateReady && dl == 100 && tot == 100 {
			break
		}
		select {
		case <-readyDeadline:
			t.Fatalf("等待 UpdateReady 超时：status=%v progress=%d/%d", st, dl, tot)
		case <-readyTicker.C:
		}
	}
}

func TestSelectLocalizedNotes(t *testing.T) {
	bilingual := "## 中文\n- 支持 OS 沙箱\n- 支持真实图标\n\n## English\n- Added OS sandbox\n- Added real icons\n"
	zh := SelectLocalizedNotes(bilingual, "zh-Hans")
	if !strings.Contains(zh, "支持 OS 沙箱") || strings.Contains(zh, "Added OS sandbox") {
		t.Fatalf("中文界面应仅截选中文更新日志：%q", zh)
	}
	en := SelectLocalizedNotes(bilingual, "en")
	if !strings.Contains(en, "Added OS sandbox") || strings.Contains(en, "支持 OS 沙箱") {
		t.Fatalf("英文界面应仅截选英文更新日志：%q", en)
	}
	plain := "- Single language release note"
	if got := SelectLocalizedNotes(plain, "zh-Hans"); got != plain {
		t.Fatalf("无多语分段时应原样回退全文：%q", got)
	}
	// 代码块内的 # en / # 中文 注释绝不可触发语种截断。
	withFence := "引言说明\n```sh\n# en\necho hi\n```\n## 中文\n- 正常内容"
	if got := SelectLocalizedNotes(withFence, "zh-Hans"); got != withFence {
		t.Fatalf("代码块内注释不应触发截选：%q", got)
	}
}

func TestPauseThenImmediateResumeDoesNotClobberActiveDownload(t *testing.T) {
	var mu sync.Mutex
	var updateCalls atomic.Int32
	updateDone := make(chan struct{}, 32)
	app := &state.App{
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				mu.Lock()
				fn()
				mu.Unlock()
				updateCalls.Add(1)
				select {
				case updateDone <- struct{}{}:
				default:
				}
			},
		}),
	}
	t.Cleanup(func() { app.RT.Close(time.Second, nil, nil) })

	g1StartedCh := make(chan struct{}, 1)
	g1ReleaseCh := make(chan struct{})
	g1ExitedCh := make(chan struct{})
	g2StartedCh := make(chan struct{}, 1)
	g2FinishCh := make(chan struct{})
	var attempt atomic.Int32
	rel := &racyRelease{
		onInstall: func(ctx context.Context, progress func(downloaded, total int64)) error {
			n := attempt.Add(1)
			if n == 1 {
				defer close(g1ExitedCh)
				select {
				case g1StartedCh <- struct{}{}:
				default:
				}
				progress(30, 100)
				<-ctx.Done()
				// 模拟旧下载协程晚于 G2 启动才退出返回 context.Canceled。
				<-g1ReleaseCh
				return ctx.Err()
			}
			progress(80, 100)
			select {
			case g2StartedCh <- struct{}{}:
			default:
			}
			<-g2FinishCh
			progress(100, 100)
			return nil
		},
	}
	app.HostRuntime.Upd = state.UpdateState{Status: state.UpdateAvailable, Version: "2.0.0", Release: rel}

	InstallPendingUpdate(app)
	select {
	case <-g1StartedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 G1 启动超时")
	}

	mu.Lock()
	PausePendingUpdate(app)
	ResumePendingUpdate(app)
	mu.Unlock()

	select {
	case <-g2StartedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 G2 启动超时")
	}

	// 现在放行旧协程 G1 返回 context.Canceled；等待其退出并完成状态回调后，G2 必须依然处于 UpdateDownloading 且 Cancel 非 nil。
	beforeG1Finish := updateCalls.Load()
	close(g1ReleaseCh)
	select {
	case <-g1ExitedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 G1 退出超时")
	}
	waitDeadline := time.NewTimer(2 * time.Second)
	defer waitDeadline.Stop()
	for updateCalls.Load() <= beforeG1Finish {
		select {
		case <-updateDone:
		case <-waitDeadline.C:
			t.Fatal("等待 G1 退出后的 Update 回调超时")
		}
	}

	mu.Lock()
	st, hasCancel := app.HostRuntime.Upd.Status, app.HostRuntime.Upd.Cancel != nil
	mu.Unlock()
	if st != state.UpdateDownloading || !hasCancel {
		t.Fatalf("旧下载协程退出不得破坏活跃 G2：status=%v hasCancel=%v", st, hasCancel)
	}

	close(g2FinishCh)
	readyDeadline := time.NewTimer(2 * time.Second)
	defer readyDeadline.Stop()
	for {
		mu.Lock()
		cur := app.HostRuntime.Upd.Status
		mu.Unlock()
		if cur == state.UpdateReady {
			break
		}
		select {
		case <-updateDone:
		case <-readyDeadline.C:
			t.Fatalf("等待 G2 到达 UpdateReady 超时：status=%v", cur)
		}
	}
}

type racyRelease struct {
	onInstall func(ctx context.Context, progress func(downloaded, total int64)) error
}

func (r *racyRelease) Version() string { return "2.0.0" }
func (r *racyRelease) Notes() string   { return "" }
func (r *racyRelease) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	return r.onInstall(ctx, progress)
}
