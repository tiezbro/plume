package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWorkspaceDirtyTrackerNilAndZeroValueSafe(t *testing.T) {
	var nilTracker *WorkspaceDirtyTracker
	nilTracker.MarkDirty("/tmp/ws", "a.go")
	if nilTracker.HasDirty("/tmp/ws") || nilTracker.PeekDirty("/tmp/ws") != nil ||
		nilTracker.ConsumeIfAccepted("/tmp/ws", []string{"a.go"}) || nilTracker.Len() != 0 {
		t.Fatal("nil WorkspaceDirtyTracker 所有操作应安全无副作用")
	}
	nilTracker.Clear("/tmp/ws")
	nilTracker.ClearAll()

	// 零值结构体无需显式构造即可使用。
	var zero WorkspaceDirtyTracker
	dir := t.TempDir()
	zero.MarkDirty(dir, "main.go")
	if !zero.HasDirty(dir) || zero.Len() != 1 {
		t.Fatalf("零值追踪器应可正常记脏: has=%v len=%d", zero.HasDirty(dir), zero.Len())
	}
	if got := zero.PeekDirty(dir); !slices.Equal(got, []string{"main.go"}) {
		t.Fatalf("PeekDirty=%v, want [main.go]", got)
	}
}

func TestWorkspaceDirtyTrackerCanonicalCWDNormalization(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "repo")
	if err := os.MkdirAll(filepath.Join(realDir, "sub"), 0o755); err != nil {
		t.Fatalf("创建临时工作区失败: %v", err)
	}
	linkDir := filepath.Join(base, "repo-link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("当前环境不支持创建软链: %v", err)
	}

	tracker := NewWorkspaceDirtyTracker()
	// 通过原始路径 + 尾部斜杠记脏。
	tracker.MarkDirty(realDir+string(filepath.Separator), "a.go")
	// 通过软链 + 冗余段再记脏，应归并到同一规范化 CWD。
	tracker.MarkDirty(linkDir+string(filepath.Separator)+"sub"+string(filepath.Separator)+"..", "b.go", "a.go")

	if tracker.Len() != 1 {
		t.Fatalf("同一真实目录的不同路径写法应归并为 1 个 CWD 槽位，got=%d", tracker.Len())
	}
	want := []string{"a.go", "b.go"}
	for _, alias := range []string{realDir, realDir + "/", linkDir, linkDir + "/", filepath.Join(linkDir, "sub", "..")} {
		if !tracker.HasDirty(alias) {
			t.Fatalf("路径变体 %q 应命中同一脏表", alias)
		}
		if got := tracker.PeekDirty(alias); !slices.Equal(got, want) {
			t.Fatalf("路径变体 %q PeekDirty=%v, want %v", alias, got, want)
		}
	}

	// 通过软链消费快照后，原始路径也应同步消标。
	if !tracker.ConsumeIfAccepted(linkDir+"/", want) {
		t.Fatal("经软链消标应成功返回 true")
	}
	if tracker.HasDirty(realDir) || tracker.Len() != 0 {
		t.Fatalf("消标后原始路径不应残留脏标记: has=%v len=%d", tracker.HasDirty(realDir), tracker.Len())
	}
}

func TestWorkspaceDirtyTrackerDedupeOrderAndBounds(t *testing.T) {
	dir := t.TempDir()
	tracker := NewWorkspaceDirtyTrackerWithLimit(3)

	// 空白/无效输入不应创建脏条目。
	tracker.MarkDirty("", "a.go")
	tracker.MarkDirty("   ", "a.go")
	tracker.MarkDirty(dir, "", "   ", ".")
	if tracker.HasDirty(dir) || tracker.Len() != 0 {
		t.Fatalf("空路径或无效文件不应产生脏记录: has=%v len=%d", tracker.HasDirty(dir), tracker.Len())
	}

	// 去重保序（含 ./ 与双斜杠清洗）。
	tracker.MarkDirty(dir, "./src/a.go", "src//b.go", "src/a.go", "  src/b.go  ")
	want := []string{filepath.Join("src", "a.go"), filepath.Join("src", "b.go")}
	got := tracker.PeekDirty(dir)
	if !slices.Equal(got, want) {
		t.Fatalf("去重保序结果不符: got=%v want=%v", got, want)
	}

	// 修改 PeekDirty 返回切片不应污染内部状态。
	got[0] = "tampered.go"
	if after := tracker.PeekDirty(dir); !slices.Equal(after, want) {
		t.Fatalf("PeekDirty 返回值应为副本，内部状态被污染: %v", after)
	}

	// 超出上限 3 时淘汰最旧条目，保留最新 3 条并保持顺序。
	tracker.MarkDirty(dir, "c.go", "d.go", "e.go")
	wantBounded := []string{"c.go", "d.go", "e.go"}
	if bounded := tracker.PeekDirty(dir); !slices.Equal(bounded, wantBounded) {
		t.Fatalf("超限淘汰结果不符: got=%v want=%v", bounded, wantBounded)
	}
}

func TestWorkspaceDirtyTrackerConsumePreservesConcurrentAdditions(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	tracker := NewWorkspaceDirtyTracker()

	tracker.MarkDirty(dirA, "a.go", "b.go")
	tracker.MarkDirty(dirB, "other.go")

	// 1. 回合启动前拍照读取待同步脏路径，PeekDirty 绝不提前消标。
	snapshot := tracker.PeekDirty(dirA)
	if !slices.Equal(snapshot, []string{"a.go", "b.go"}) {
		t.Fatalf("启动前快照不符: %v", snapshot)
	}

	// 2. 模拟外部引擎回合启动失败（不调用 ConsumeIfAccepted）：脏路径必须保持待同步。
	if !tracker.HasDirty(dirA) || !slices.Equal(tracker.PeekDirty(dirA), []string{"a.go", "b.go"}) {
		t.Fatal("未受理消标前脏路径必须完整保留")
	}

	// 3. 模拟在回合启动期间同一工作区发生新的撤回/分支切换，新增 c.go 与 d.go。
	tracker.MarkDirty(dirA, "c.go", "d.go")

	// 4. 外部引擎回合最终成功启动受理，仅按启动前 snapshot 消标：
	//    必须精准移除 a.go、b.go，完整保留中途新增的 c.go、d.go，且不影响 dirB。
	if !tracker.ConsumeIfAccepted(dirA, snapshot) {
		t.Fatal("有效快照消标应返回 true")
	}
	if got := tracker.PeekDirty(dirA); !slices.Equal(got, []string{"c.go", "d.go"}) {
		t.Fatalf("中途新增脏路径不应被误清: got=%v want=[c.go d.go]", got)
	}
	if !slices.Equal(tracker.PeekDirty(dirB), []string{"other.go"}) {
		t.Fatalf("其他工作区脏路径不应受影响: %v", tracker.PeekDirty(dirB))
	}

	// 5. 重复用同一旧快照消标应返回 false 且不误伤剩余路径。
	if tracker.ConsumeIfAccepted(dirA, snapshot) {
		t.Fatal("重复消费旧快照不应返回 true")
	}
	if got := tracker.PeekDirty(dirA); !slices.Equal(got, []string{"c.go", "d.go"}) {
		t.Fatalf("重复消标后剩余路径不应变化: %v", got)
	}

	// 6. 下一轮成功受理剩余快照后彻底清空 dirA。
	nextSnap := tracker.PeekDirty(dirA)
	if !tracker.ConsumeIfAccepted(dirA, nextSnap) {
		t.Fatal("二轮消标应返回 true")
	}
	if tracker.HasDirty(dirA) || tracker.PeekDirty(dirA) != nil {
		t.Fatal("全部消标后 dirA 应无残留")
	}
	if tracker.Len() != 1 {
		t.Fatalf("仅剩 dirB 有脏路径，Len=%d", tracker.Len())
	}

	// Clear 与 ClearAll。
	tracker.MarkDirty(dirA, "x.go")
	tracker.Clear(dirA)
	if tracker.HasDirty(dirA) || !tracker.HasDirty(dirB) {
		t.Fatal("Clear 应仅清理目标 CWD")
	}
	tracker.ClearAll()
	if tracker.Len() != 0 || tracker.HasDirty(dirB) {
		t.Fatal("ClearAll 应清空全部 CWD")
	}
}

func TestWorkspaceDirtyTrackerDefaultLimitEnforced(t *testing.T) {
	dir := t.TempDir()
	tracker := NewWorkspaceDirtyTracker()
	for i := 0; i < MaxDirtyPathsPerCWD+20; i++ {
		tracker.MarkDirty(dir, fmt.Sprintf("f-%03d.go", i))
	}
	got := tracker.PeekDirty(dir)
	if len(got) != MaxDirtyPathsPerCWD {
		t.Fatalf("默认上限应截断至 %d，got=%d", MaxDirtyPathsPerCWD, len(got))
	}
	if got[0] != "f-020.go" || got[len(got)-1] != fmt.Sprintf("f-%03d.go", MaxDirtyPathsPerCWD+19) {
		t.Fatalf("应保留最新写入的窗口: first=%q last=%q", got[0], got[len(got)-1])
	}
}

func TestWorkspaceDirtyTrackerPerSessionVersionedAckAndSamePathRemutation(t *testing.T) {
	dir := t.TempDir()
	tracker := NewWorkspaceDirtyTracker()

	// 同 CWD 分屏下 Pane A 与 Pane B 应各自独立收到一次脏路径通知。
	tracker.MarkDirty(dir, "a.go", "b.go")
	snapA := tracker.PeekDirtyForSession(dir, "pane-a")
	snapB := tracker.PeekDirtyForSession(dir, "pane-b")
	if snapA.Version == 0 || !slices.Equal(snapA.Paths, []string{"a.go", "b.go"}) {
		t.Fatalf("pane-a snapshot mismatch: %+v", snapA)
	}
	if snapB.Version != snapA.Version || !slices.Equal(snapB.Paths, []string{"a.go", "b.go"}) {
		t.Fatalf("pane-b snapshot mismatch: %+v", snapB)
	}

	// Pane A 受理消费后，Pane A 不再重复收到，但 Pane B 仍完整保留未确认的脏路径。
	if !tracker.ConsumeIfAcceptedForSession(dir, "pane-a", snapA) {
		t.Fatal("pane-a consume should succeed")
	}
	if tracker.HasDirtyForSession(dir, "pane-a") {
		t.Fatal("pane-a should be clean after ack")
	}
	if gotB := tracker.PeekDirtyForSession(dir, "pane-b"); !slices.Equal(gotB.Paths, []string{"a.go", "b.go"}) {
		t.Fatalf("pane-b must still see dirty paths after pane-a consumed, got %+v", gotB)
	}

	// 在 Pane B 尚未消费期间，同一路径 a.go 再次发生撤回变更 -> 必须推进版本号，不被 Pane B 的旧快照误消。
	tracker.MarkDirty(dir, "a.go")
	if !tracker.ConsumeIfAcceptedForSession(dir, "pane-b", snapB) {
		t.Fatal("pane-b consume old version should advance watermark")
	}
	remB := tracker.PeekDirtyForSession(dir, "pane-b")
	if remB.Version <= snapB.Version || !slices.Equal(remB.Paths, []string{"a.go"}) {
		t.Fatalf("same-path re-mutation must survive old snapshot ack: got %+v (old ver=%d)", remB, snapB.Version)
	}
	remA := tracker.PeekDirtyForSession(dir, "pane-a")
	if !slices.Equal(remA.Paths, []string{"a.go"}) {
		t.Fatalf("pane-a must also see re-mutated a.go, got %+v", remA)
	}
	tracker.ForgetSession("pane-a")
}
