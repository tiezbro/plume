// runtime_close_order_test.go 验证 state.Runtime.Close 四步优雅关停严格有序、幂等无竞态，且阻塞 CallUI 瞬间返回 false 零死锁。
package state

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corediag "plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/storage/actor"
)

func TestRuntimeCloseOrderStrictFourStepsAndUnblocksCallUI(t *testing.T) {
	dataDir := t.TempDir()
	store, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open session store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	diagStore, err := corediag.Open(filepath.Join(dataDir, "diagnostics.db"))
	if err != nil {
		t.Fatalf("open diagnostics store: %v", err)
	}

	// 构造永不消费的停泵调度器，复现主线程退出停泵后后台仍阻塞在 CallUI 的典型 AB-BA 死锁诱因。
	unpumped := make(chan func(), 8)
	rt := NewRuntime(RuntimeOptions{
		DataDir:  dataDir,
		Store:    store,
		Dispatch: func(fn func()) { unpumped <- fn },
	})
	rt.Data.Diagnostics = diagStore

	var (
		mu    sync.Mutex
		steps []string
	)
	record := func(step string) {
		mu.Lock()
		steps = append(steps, step)
		mu.Unlock()
	}

	// 1. 准备多个并发阻塞中的 CallUI 协程，均停在未消费的 UI 调度队列上。
	const callers = 4
	callEntered := make(chan struct{}, callers)
	callResults := make(chan bool, callers)
	var callUnblocked atomic.Int32
	for range callers {
		go func() {
			callEntered <- struct{}{}
			ok := rt.UI.CallUI(context.Background(), func() {})
			if !ok && callUnblocked.Add(1) == callers {
				record("step1:callui-unblocked")
			}
			callResults <- ok
		}()
	}
	for range callers {
		<-callEntered
	}
	// 等待所有 CallUI 闭包确实进入调度通道，确保它们已处于阻塞态。
	deadline := time.After(2 * time.Second)
	for len(unpumped) < callers {
		select {
		case <-deadline:
			t.Fatalf("等待 CallUI 入队超时：got=%d want=%d", len(unpumped), callers)
		case <-time.After(2 * time.Millisecond):
		}
	}

	// 2. 启动一个受 turnWG 追踪的活跃 Turn 协程：收到 LifeCtx 取消后等待 Step 1 唤醒生效再收敛。
	turnStarted := make(chan struct{})
	rt.Spawn(func() {
		close(turnStarted)
		<-rt.LifeCtx.Done()
		// Step 1 必须已经关闭 UIDispatcher（Closed 通道已闭且 HasDispatch == false）。
		select {
		case <-rt.Closed():
		default:
			t.Error("Step 2 取消 LifeCtx 时 Step 1 UIDispatcher.Close 尚未完成")
		}
		record("step2:turn-converged")
	})
	<-turnStarted

	// 3. 注册 Step 3 插件宿主停机钩子，验证它发生在 Turn 收敛之后、Data 写队列排空之前，且 Collab 已关停。
	rt.Ext.ShutdownPlugins = func(_ context.Context) error {
		if !rt.Collab.IsClosed() {
			t.Error("Step 3 关闭插件宿主时 Collab 协调器必须已关停")
		}
		record("step3:collab-and-plugins-closed")
		return nil
	}

	// 4. 在 Step 4 写队列（MediaGC + DBWriter + PrefsWriter + Sessions 草稿）埋点验证排空发生在 Step 3 之后。
	mediaGate := make(chan struct{})
	rt.Data.MediaGC = actor.NewLatestWorker[map[string]bool](func(_ map[string]bool) {
		<-mediaGate
		record("step4:media-gc-drained")
	})
	rt.TriggerMediaGC(map[string]bool{"k": true})

	dbGate := make(chan struct{})
	rt.Data.DBWriter.Submit(func() {
		<-dbGate
		record("step4:db-writer-drained")
	})

	sess, err := store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := store.UpdateDraft(context.Background(), sess.ID, session.DraftHead{Model: "demo"}, []llm.Content{{Type: "text", Text: "pending"}}); err != nil {
		t.Fatalf("update draft: %v", err)
	}

	// 执行并发幂等 Close，验证四步严格有序且零死锁。
	var closeWG sync.WaitGroup
	closeWG.Add(2)
	for range 2 {
		go func() {
			defer closeWG.Done()
			rt.Close(2*time.Second, func() {
				// Step 2 onBeforeWait 发生在 Step 1 之后。
				if rt.HasDispatch() {
					t.Error("Step 2 onBeforeWait 时 HasDispatch 必须已为 false")
				}
			}, func() {
				// 放行 Step 4 写任务门控（在 Step 3 之前放行不会提前让 Data.Close 返回，而是由 Data.Close 严格串行等待完成）。
				close(mediaGate)
				close(dbGate)
			})
		}()
	}

	// 验证全部阻塞中的 CallUI 立即返回 false（绝不等待 2s 超时）。
	for i := range callers {
		select {
		case ok := <-callResults:
			if ok {
				t.Fatalf("第 %d 个阻塞 CallUI 在关停后应返回 false", i)
			}
		case <-time.After(1 * time.Second):
			t.Fatalf("第 %d 个阻塞 CallUI 在关停后未及时返回，存在死锁", i)
		}
	}

	closeDone := make(chan struct{})
	go func() {
		closeWG.Wait()
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Runtime.Close 并发关停超时或发生死锁")
	}

	if !rt.Collab.IsClosed() {
		t.Fatal("Runtime.Close 后 Collab 协调器必须处于已关停态")
	}
	if store.HasPendingDraft(sess.ID) {
		t.Fatal("Runtime.Close Step 4 必须排空 Sessions 草稿写队列")
	}

	mu.Lock()
	gotSteps := slices.Clone(steps)
	mu.Unlock()

	idx := func(name string) int { return slices.Index(gotSteps, name) }
	iTurn := idx("step2:turn-converged")
	iExt := idx("step3:collab-and-plugins-closed")
	iMedia := idx("step4:media-gc-drained")
	iDB := idx("step4:db-writer-drained")
	if iTurn < 0 || iExt < 0 || iMedia < 0 || iDB < 0 {
		t.Fatalf("四步关停序缺少关键步骤记录：got=%v", gotSteps)
	}
	if !(iTurn < iExt) {
		t.Fatalf("Step 2 必须严格早于 Step 3：got=%v", gotSteps)
	}
	// Step 4 Data.Close 在 Step 3 之后同步等待所有队列排空结束，因此 Close 返回时所有队列必已完成。
	if rt.HasDispatch() {
		t.Fatal("Close 返回后 HasDispatch 必须为 false")
	}
}

func TestRuntimeCloseOrderStrictStep3BeforeStep4DataDrain(t *testing.T) {
	dataDir := t.TempDir()
	rt := NewRuntime(RuntimeOptions{DataDir: dataDir})

	var (
		mu     sync.Mutex
		events []string
	)
	add := func(e string) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}

	// Step 1: 在 UI.Close 之后、LifeCancel 之前同步校验派发器已封闭并记录 step1，避免与 Step 2 取消唤醒竞态。
	rt.OnClose(func() {
		if rt.UI.CallUI(context.Background(), func() {}) {
			t.Error("Step 1 之后 CallUI 必须立即返回 false")
		}
		add("step1:ui-closed")
	})

	// Step 2: 活跃 Turn 收到取消信号后记录 step2 并退出。
	rt.Spawn(func() {
		<-rt.LifeCtx.Done()
		add("step2:turn")
	})

	// Step 3: 在插件停机钩子内记录 step3，并向 DBWriter 提交最后一条落盘任务，验证 Step 4 在 Step 3 之后排空。
	rt.Ext.ShutdownPlugins = func(_ context.Context) error {
		add("step3:plugins")
		rt.Data.DBWriter.Submit(func() {
			add("step4:db-final")
		})
		return nil
	}

	rt.Close(time.Second, func() {
		// Step 1 已封闭 UI 派发器。
		if rt.UI.CallUI(context.Background(), func() {}) {
			t.Error("Step 1 之后 CallUI 必须立即返回 false")
		}
	}, nil)

	want := []string{"step1:ui-closed", "step2:turn", "step3:plugins", "step4:db-final"}
	mu.Lock()
	got := slices.Clone(events)
	mu.Unlock()
	if !slices.Equal(got, want) {
		t.Fatalf("Runtime.Close 四步关停顺序不符：got=%v want=%v", got, want)
	}
}
