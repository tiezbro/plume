// coordinator_snapshot_test.go 验证 Coordinator 的删除风险二次核验、虚拟时钟快照过期、
// 生命周期包装方法快照同步以及纯内存只读快照/勾选表并发竞态安全（零 time.Sleep）。
package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCoordinator_InspectDeleteRisk_SnapshotsTTLAndLifecycleWrappers(t *testing.T) {
	ctx := context.Background()
	repo, _ := initRepoWithSubdir(t)
	clk := newFakeClock(time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC))
	coord := newTestCoordinator(t, clk)

	created, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:        "risk12345678",
		ProjectID:        "p1",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: boolPtr(true),
	})
	if err != nil {
		t.Fatalf("建树失败：%v", err)
	}

	// 1. 虚拟时钟校验 NeedsProbeRefresh TTL。
	if coord.NeedsProbeRefresh("risk12345678", 10*time.Second) {
		t.Fatal("刚探测完不应需要刷新")
	}
	clk.Advance(9 * time.Second)
	if coord.NeedsProbeRefresh("risk12345678", 10*time.Second) {
		t.Fatal("未满 TTL 不应需要刷新")
	}
	clk.Advance(1 * time.Second)
	if !coord.NeedsProbeRefresh("risk12345678", 10*time.Second) {
		t.Fatal("到达 TTL 后应标记需要刷新")
	}

	// 2. 干净树：InspectDeleteRisk 返回 HasRisk=false。
	cleanSnap, hasRisk := coord.InspectDeleteRisk(ctx, "risk12345678")
	if hasRisk || cleanSnap.HasRisk || cleanSnap.Branch != created.Record.Branch {
		t.Fatalf("干净工作树不应有删除风险：hasRisk=%v snap=%+v", hasRisk, cleanSnap)
	}

	// 3. 写入未提交文件：InspectDeleteRisk 二次核验必须报 HasRisk=true，且返回独立切片副本。
	dirtyPath := filepath.Join(created.Record.Root, "unsaved.txt")
	if err := os.WriteFile(dirtyPath, []byte("wip\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirtySnap, hasRisk := coord.InspectDeleteRisk(ctx, "risk12345678")
	if !hasRisk || !dirtySnap.HasRisk || !dirtySnap.Dirty || len(dirtySnap.Uncommitted) != 1 {
		t.Fatalf("脏工作树应检出未提交文件风险：hasRisk=%v snap=%+v", hasRisk, dirtySnap)
	}
	dirtySnap.Uncommitted[0] = "mutated-by-caller"
	cachedSnap, ok := coord.SnapshotOf("risk12345678")
	if !ok || len(cachedSnap.Uncommitted) != 1 || cachedSnap.Uncommitted[0] == "mutated-by-caller" {
		t.Fatalf("SnapshotOf 应返回独立切片副本避免缓存被调用方污染：snap=%+v", cachedSnap)
	}
	if err := coord.RemoveSafe(ctx, "risk12345678"); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("脏工作树 RemoveSafe 应拒绝并返回 ErrWorktreeDirty，got=%v", err)
	}

	// 4. 提交改动并制造基分支冲突：验证未合并提交风险、SyncFromBase 冲突态与 AbortSync 解除冲突。
	runTestGit(t, created.Record.Root, "add", "unsaved.txt")
	runTestGit(t, created.Record.Root, "commit", "-m", "feat: unsaved")
	unmergedSnap, hasRisk := coord.InspectDeleteRisk(ctx, "risk12345678")
	if !hasRisk || unmergedSnap.UnmergedCount != 1 {
		t.Fatalf("存在未合并提交应报删除风险：hasRisk=%v snap=%+v", hasRisk, unmergedSnap)
	}

	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("main-change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", "README.md")
	runTestGit(t, repo, "commit", "-m", "main edit")

	if err := os.WriteFile(filepath.Join(created.Record.Root, "README.md"), []byte("wt-change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, created.Record.Root, "add", "README.md")
	runTestGit(t, created.Record.Root, "commit", "-m", "wt edit")

	sres, err := coord.SyncFromBase(ctx, "risk12345678", false)
	if err != nil || !sres.Conflicted {
		t.Fatalf("SyncFromBase 应进入冲突态：res=%+v err=%v", sres, err)
	}
	_, _, conflict, ok := coord.SessionMark("risk12345678")
	if !ok || !conflict {
		t.Fatalf("同步冲突后 SessionMark 应实时反映冲突态：ok=%v conflict=%v", ok, conflict)
	}
	conflictSnap, hasRisk := coord.InspectDeleteRisk(ctx, "risk12345678")
	if !hasRisk || !conflictSnap.Conflicted {
		t.Fatalf("冲突态工作树应报删除风险：hasRisk=%v snap=%+v", hasRisk, conflictSnap)
	}
	if err := coord.AbortSync(ctx, "risk12345678"); err != nil {
		t.Fatalf("AbortSync 失败：%v", err)
	}
	_, _, conflictAfter, _ := coord.SessionMark("risk12345678")
	if conflictAfter {
		t.Fatal("AbortSync 后内存快照冲突态应已解除")
	}

	// 5. RefreshManaged / CachedManaged / RemoveOnDelete 联动。
	managed, err := coord.RefreshManaged(ctx, map[string]bool{"risk12345678": true})
	if err != nil || len(managed) != 1 || !managed[0].Active {
		t.Fatalf("RefreshManaged 异常：list=%+v err=%v", managed, err)
	}
	cachedManaged := coord.CachedManaged()
	if len(cachedManaged) != 1 || cachedManaged[0].SessionID != "risk12345678" {
		t.Fatalf("CachedManaged 应返回已缓存受管工作树：list=%+v", cachedManaged)
	}
	if err := coord.RemoveOnDelete(ctx, "risk12345678"); err != nil {
		t.Fatalf("RemoveOnDelete 失败：%v", err)
	}
	if coord.HasActiveWorktree("risk12345678") || len(coord.CachedManaged()) != 0 {
		t.Fatal("RemoveOnDelete 后内存快照与受管缓存均应移除")
	}

	// 6. 新建干净工作树验证 MergeToBase、AutoClean 与 PruneOrphans 同步维护快照。
	cleanCreated, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:        "clean9999",
		ProjectID:        "p1",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cleanCreated.Record.Root, "merge_ok.txt"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, cleanCreated.Record.Root, "add", "merge_ok.txt")
	runTestGit(t, cleanCreated.Record.Root, "commit", "-m", "feat: merge ok")
	mres, err := coord.MergeToBase(ctx, "clean9999", false)
	if err != nil || mres.Commits != 1 {
		t.Fatalf("MergeToBase 应成功合并：res=%+v err=%v", mres, err)
	}
	afterMerge, ok := coord.SnapshotOf("clean9999")
	if !ok || afterMerge.UnmergedCount != 0 {
		t.Fatalf("MergeToBase 后快照未合并数应清零：ok=%v snap=%+v", ok, afterMerge)
	}

	cres, err := coord.AutoClean(ctx, map[string]bool{}, true)
	if err != nil || len(cres.CleanedSessionIDs) != 1 {
		t.Fatalf("手动 AutoClean 应回收闲置干净工作树：res=%+v err=%v", cres, err)
	}
	_, detachedCleaned, _, okCleaned := coord.SessionMark("clean9999")
	if !okCleaned || !detachedCleaned {
		t.Fatalf("AutoClean 后快照应标记 Detached=true：ok=%v detached=%v", okCleaned, detachedCleaned)
	}
	pruned, err := coord.PruneOrphans(ctx, map[string]bool{})
	if err != nil || pruned != 1 {
		t.Fatalf("PruneOrphans 应清理孤儿记录：pruned=%d err=%v", pruned, err)
	}
	if _, exists := coord.SnapshotOf("clean9999"); exists {
		t.Fatal("PruneOrphans 后内存孤儿快照应同步移除")
	}

	// 7. 独立新 Coordinator 经 ReloadFromStore 加载磁盘记录与 ProbeAndCache。
	rec2, err := coord.PrepareTurnWorkspace(ctx, TurnWorkspaceRequest{
		SessionID:        "reload01",
		ProjectID:        "p1",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	freshCoord := NewCoordinatorWithEngine(coord.Engine(), clk.Now)
	if freshCoord.HasActiveWorktree("reload01") {
		t.Fatal("未 ReloadFromStore 前新协调器内存快照应为空")
	}
	if err := freshCoord.ReloadFromStore(); err != nil {
		t.Fatalf("ReloadFromStore 失败：%v", err)
	}
	if !freshCoord.HasActiveWorktree("reload01") || !freshCoord.NeedsProbeRefresh("reload01", 10*time.Second) {
		t.Fatal("ReloadFromStore 后应存在活跃记录且尚未探测需要刷新")
	}
	probed, found, err := freshCoord.ProbeAndCache(ctx, "reload01")
	if err != nil || !found || probed.Record.Root != rec2.Record.Root || !probed.Probe.Exists {
		t.Fatalf("ProbeAndCache 失败：found=%v snap=%+v err=%v", found, probed, err)
	}
	if freshCoord.NeedsProbeRefresh("reload01", 10*time.Second) {
		t.Fatal("ProbeAndCache 后 TTL 内不应立即需要刷新")
	}
}

func TestCoordinator_ConcurrentSnapshotAndPickRaceSafety(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 6, 1, 16, 0, 0, 0, time.UTC))
	coord := newTestCoordinator(t, clk)

	rec := SessionRecord{
		Project: "p-race",
		Root:    filepath.Join(t.TempDir(), "wt-race"),
		CWD:     filepath.Join(t.TempDir(), "wt-race"),
		Branch:  "plume/session-race0001",
		Base:    "main",
	}
	coord.SetRecordSnapshot("s-race", rec, &ProbeStatus{
		Exists:      true,
		Dirty:       true,
		Uncommitted: []string{"a.go", "b.go"},
	})

	// 1. 验证并发 ConsumePickForProject 仅能成功消费一次。
	coord.SetPickForProject("p-once", true)
	var consumed atomic.Int32
	startConsume := make(chan struct{})
	var consumeWG sync.WaitGroup
	for i := 0; i < 16; i++ {
		consumeWG.Add(1)
		go func() {
			defer consumeWG.Done()
			<-startConsume
			if coord.ConsumePickForProject("p-once") {
				consumed.Add(1)
			}
		}()
	}
	close(startConsume)
	consumeWG.Wait()
	if got := consumed.Load(); got != 1 {
		t.Fatalf("并发 ConsumePickForProject 必须恰好消费 1 次，实际=%d", got)
	}

	// 2. 验证纯内存只读快照、写入、移除与勾选表并发混合压测在 -race 下零竞争。
	start := make(chan struct{})
	var wg sync.WaitGroup

	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			for i := 0; i < 60; i++ {
				clk.Advance(time.Second)
				coord.SetRecordSnapshot("s-race", rec, &ProbeStatus{
					Exists:        true,
					Dirty:         i%2 == 0,
					Uncommitted:   []string{"file.go"},
					UnmergedCount: i % 3,
					Conflicted:    i%5 == 0,
				})
				coord.SetPickForProject("p-race", i%2 == 0)
				if i%15 == 0 && worker == 0 {
					coord.ClearPicks()
				}
				if i%20 == 0 && worker == 1 {
					coord.RemoveSnapshot("s-temp")
					coord.SetRecordSnapshot("s-temp", rec, nil)
				}
			}
		}(w)
	}

	for r := 0; r < 6; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < 120; i++ {
				_, _, _, _ = coord.SessionMark("s-race")
				_ = coord.HasActiveWorktree("s-race")
				_ = coord.NeedsProbeRefresh("s-race", 5*time.Second)
				_ = coord.PickForProject("p-race")
				_ = coord.CachedManaged()
				if snap, ok := coord.SnapshotOf("s-race"); ok && len(snap.Uncommitted) > 0 {
					// 故意篡改返回切片验证副本隔离，不产生数据竞争。
					snap.Uncommitted[0] = "caller-edit"
				}
			}
		}()
	}

	close(start)
	wg.Wait()
}
