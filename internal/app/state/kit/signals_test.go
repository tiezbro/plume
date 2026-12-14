// signals_test.go 验证 UISignals.Batch 的嵌套可重入、去重保序、全量混合通知与 panic 安全复位。
package kit

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestUISignalsBatchOrderDedupNestingAndPanicReset(t *testing.T) {
	var sigs UISignals
	var seen []UIDomain

	tt := ui.NewTester(func() {
		for _, dom := range []UIDomain{DomainChat, DomainComposer, DomainPanel, DomainLayout} {
			d := dom
			first := true
			ui.Watch(func() uint64 { return sigs.Watch(d) }, func(_, _ uint64) {
				if first {
					first = false
					return
				}
				seen = append(seen, d)
			})
		}
	}, 320, 200)
	defer tt.Close()
	tt.Frame()

	// 1. 嵌套 Batch 合并去重且按首次入队顺序刷出，内层退出时不提前刷出。
	sigs.Batch(func() {
		sigs.Notify(DomainChat, DomainComposer)
		sigs.Batch(func() {
			sigs.Notify(DomainPanel, DomainChat)
			if len(seen) != 0 {
				t.Fatalf("内层 Batch 尚未结束不应提前刷出，seen=%v", seen)
			}
		})
		if len(seen) != 0 {
			t.Fatalf("外层 Batch 尚未结束不应提前刷出，seen=%v", seen)
		}
		sigs.Notify(DomainLayout, DomainPanel)
	})
	wantOrder := []UIDomain{DomainChat, DomainComposer, DomainPanel, DomainLayout}
	if !slices.Equal(seen, wantOrder) {
		t.Fatalf("Batch 应去重并按首次入队顺序刷出：want=%v got=%v", wantOrder, seen)
	}

	// 2. 先具名通知未惰性分配域，再无参全量通知：具名域按序被惰性创建并递增，已订阅域亦仅刷一次。
	seen = nil
	sigs.Batch(func() {
		sigs.Notify(DomainEditors, DomainPanel)
		sigs.Notify()
	})
	if sigs.sigs[DomainEditors] == nil || sigs.sigs[DomainEditors].Peek() != 1 {
		t.Fatalf("先具名 Notify(DomainEditors) 后无参 Notify() 应惰性分配并递增该域，got=%v", sigs.sigs[DomainEditors])
	}
	if len(seen) != 4 || seen[0] != DomainPanel {
		t.Fatalf("混合具名与全量 Notify 应保序且每域仅刷一次：seen=%v", seen)
	}

	// 3. Batch 内 panic 时 defer 仍安全复位 batchDepth，后续 Notify 正常生效。
	seen = nil
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("预期捕获 Batch 内测试 panic")
			}
		}()
		sigs.Batch(func() {
			sigs.Notify(DomainChat)
			panic("boom")
		})
	}()
	if !slices.Equal(seen, []UIDomain{DomainChat}) {
		t.Fatalf("panic 退出 Batch 后已入队通知仍应经 defer 刷出：seen=%v", seen)
	}
	seen = nil
	sigs.Notify(DomainComposer)
	if !slices.Equal(seen, []UIDomain{DomainComposer}) {
		t.Fatalf("panic 复位后后续 Notify 应立即生效，seen=%v", seen)
	}
}
