package diffstream

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func assertCacheInvariants(t *testing.T, c *DiffStateCache) {
	t.Helper()
	var (
		count int
		bytes int
		prev  *diffCacheNode
	)
	for cur := c.head; cur != nil; cur = cur.next {
		if cur.prev != prev {
			t.Fatalf("链表前驱指针不一致：key=%q prev=%v want=%v", cur.fileKey, cur.prev, prev)
		}
		if cur.state == nil {
			t.Fatalf("驻留节点 state 为 nil：key=%q", cur.fileKey)
		}
		if mapped, ok := c.entries[cur.fileKey]; !ok || mapped != cur {
			t.Fatalf("map 与链表节点不一致：key=%q ok=%v", cur.fileKey, ok)
		}
		count++
		bytes += cur.bytes
		prev = cur
	}
	if prev != c.tail {
		t.Fatalf("tail 指针不一致：tail=%v last=%v", c.tail, prev)
	}
	if count != len(c.entries) {
		t.Fatalf("链表节点数 %d 与 map 大小 %d 不一致", count, len(c.entries))
	}
	if bytes != c.totalBytes {
		t.Fatalf("链表总字节 %d 与 totalBytes %d 不一致", bytes, c.totalBytes)
	}
}

func TestDiffStateCacheLazy200FilesOnlyBuildsExpanded(t *testing.T) {
	cache := NewDiffStateCache(DiffStateCacheOptions{})
	stats := cache.Stats()
	if stats.MaxEntries != DefaultDiffCacheMaxEntries || stats.MaxBytes != DefaultDiffCacheMaxBytes {
		t.Fatalf("默认预算不正确：got entries=%d bytes=%d", stats.MaxEntries, stats.MaxBytes)
	}

	const totalFiles = 200
	fileKeys := make([]string, totalFiles)
	for i := 0; i < totalFiles; i++ {
		fileKeys[i] = fmt.Sprintf("pr1::pkg/file_%03d.go", i)
	}

	expandedIdx := []int{0, 42, 199}
	loadCalls := 0
	for _, idx := range expandedIdx {
		fk := fileKeys[idx]
		ds, ok := cache.GetOrBuild(fk, "sha-v1", func() (DiffSource, bool) {
			loadCalls++
			return DiffSource{
				FilePath: fmt.Sprintf("pkg/file_%03d.go", idx),
				Patch:    "@@ -1,2 +1,2 @@\n package demo\n-var x = 1\n+var x = 2\n",
			}, true
		})
		if !ok || ds == nil {
			t.Fatalf("展开文件 %q 构建 DiffState 失败", fk)
		}
	}

	stats = cache.Stats()
	if stats.Builds != 3 || stats.Entries != 3 || loadCalls != 3 {
		t.Fatalf("应仅构建并缓存 3 个展开文件：builds=%d entries=%d loadCalls=%d", stats.Builds, stats.Entries, loadCalls)
	}

	expandedSet := map[int]bool{0: true, 42: true, 199: true}
	unexpandedMissing := 0
	for i, fk := range fileKeys {
		has := cache.Has(fk, "sha-v1")
		if expandedSet[i] {
			if !has {
				t.Fatalf("已展开文件 %q 应命中 Has", fk)
			}
		} else {
			if has {
				t.Fatalf("未展开文件 %q 不应提前分配缓存", fk)
			}
			unexpandedMissing++
		}
	}
	if unexpandedMissing != 197 {
		t.Fatalf("未展开文件计数 = %d，期望 197", unexpandedMissing)
	}

	// 二次访问已展开文件须直接命中缓存，不重复调用 load。
	for _, idx := range expandedIdx {
		fk := fileKeys[idx]
		ds, ok := cache.GetOrBuild(fk, "sha-v1", func() (DiffSource, bool) {
			t.Fatalf("命中同版本缓存时不应调用 load：%q", fk)
			return DiffSource{}, false
		})
		if !ok || ds == nil {
			t.Fatalf("二次访问 %q 应直接命中", fk)
		}
	}
	stats = cache.Stats()
	if stats.Builds != 3 || stats.Hits != 3 {
		t.Fatalf("二次访问后统计异常：builds=%d hits=%d", stats.Builds, stats.Hits)
	}
	assertCacheInvariants(t, cache)
}

func TestDiffStateCacheMaxEntriesLRUAndOnEvict(t *testing.T) {
	var evicted []string
	var cache *DiffStateCache
	cache = NewDiffStateCache(DiffStateCacheOptions{
		MaxEntries: 3,
		MaxBytes:   DefaultDiffCacheMaxBytes,
		OnEvict: func(fileKey string) {
			// 验证触发回调时该 key 已先移出 map，不会读到半淘汰状态。
			if cache.Has(fileKey, "v1") {
				t.Errorf("OnEvict(%q) 触发时缓存中仍存在该条目", fileKey)
			}
			evicted = append(evicted, fileKey)
		},
	})

	put := func(key string) {
		ds, ok := cache.GetOrBuild(key, "v1", func() (DiffSource, bool) {
			return DiffSource{FilePath: key, OldText: "old-" + key + "\n", NewText: "new-" + key + "\n"}, true
		})
		if !ok || ds == nil {
			t.Fatalf("构建 %q 失败", key)
		}
	}

	put("a.go")
	put("b.go")
	put("c.go")

	// Has 不应改变 LRU 顺序（此时顺序 MRU->LRU 为 c, b, a）。
	if !cache.Has("a.go", "v1") {
		t.Fatal("Has(a.go) 应为 true")
	}
	if cache.tail.fileKey != "a.go" {
		t.Fatalf("Has 不应改变 LRU 尾部：tail=%q want a.go", cache.tail.fileKey)
	}

	// Get 命中 a.go 将其提升至 MRU，此时 LRU 尾变为 b.go。
	nodeB := cache.entries["b.go"]
	if ds, ok := cache.Get("a.go", "v1"); !ok || ds == nil {
		t.Fatal("Get(a.go, v1) 应命中")
	}
	if ds, ok := cache.Get("a.go", "v2"); ok || ds != nil {
		t.Fatal("版本不匹配时 Get 应返回 nil, false")
	}
	if cache.head.fileKey != "a.go" || cache.tail.fileKey != "b.go" {
		t.Fatalf("Get 后链表顺序错误：head=%q tail=%q", cache.head.fileKey, cache.tail.fileKey)
	}

	// 插入 d.go 超过 MaxEntries=3，应淘汰 LRU 尾 b.go 且断开 nodeB 全部指针。
	put("d.go")
	if !slices.Equal(evicted, []string{"b.go"}) {
		t.Fatalf("淘汰回调序列错误：got=%v want=[b.go]", evicted)
	}
	if nodeB.prev != nil || nodeB.next != nil || nodeB.state != nil {
		t.Fatalf("淘汰节点未彻底置 nil：prev=%v next=%v state=%v", nodeB.prev, nodeB.next, nodeB.state)
	}
	if cache.Has("b.go", "v1") {
		t.Fatal("b.go 淘汰后不应继续驻留")
	}
	if !cache.Has("a.go", "v1") || !cache.Has("c.go", "v1") || !cache.Has("d.go", "v1") {
		t.Fatal("重访保活的 a.go 与较新的 c.go/d.go 应继续驻留")
	}

	// 通过 GetOrBuild 再次访问 c.go 提升至 MRU（此时顺序 c, d, a），插入 e.go 淘汰 a.go。
	if _, ok := cache.GetOrBuild("c.go", "v1", func() (DiffSource, bool) {
		t.Fatal("命中 c.go 时不应调用 load")
		return DiffSource{}, false
	}); !ok {
		t.Fatal("GetOrBuild 命中 c.go 失败")
	}
	put("e.go")
	if !slices.Equal(evicted, []string{"b.go", "a.go"}) {
		t.Fatalf("二次淘汰序列错误：got=%v want=[b.go a.go]", evicted)
	}

	stats := cache.Stats()
	if stats.Entries != 3 || stats.Builds != 5 || stats.Hits != 2 || stats.Evictions != 2 {
		t.Fatalf("统计计数异常：%+v", stats)
	}
	assertCacheInvariants(t, cache)
}

func TestDiffStateCacheMaxBytesAndOversizedSingleEntry(t *testing.T) {
	var evicted []string
	cache := NewDiffStateCache(DiffStateCacheOptions{
		MaxEntries: 10,
		MaxBytes:   100,
		OnEvict: func(fileKey string) {
			evicted = append(evicted, fileKey)
		},
	})

	putSized := func(key string, eachSideBytes int) {
		oldText := strings.Repeat("a", eachSideBytes)
		newText := strings.Repeat("b", eachSideBytes)
		ds, ok := cache.GetOrBuild(key, "v1", func() (DiffSource, bool) {
			return DiffSource{FilePath: key, OldText: oldText, NewText: newText}, true
		})
		if !ok || ds == nil {
			t.Fatalf("构建 %q 失败", key)
		}
	}

	// 每条占 40 字节：f1(40) + f2(40) = 80 <= 100。
	putSized("f1.txt", 20)
	putSized("f2.txt", 20)
	if st := cache.Stats(); st.Entries != 2 || st.Bytes != 80 {
		t.Fatalf("写入 f1/f2 后状态错误：%+v", st)
	}

	// 写入 f3(40) 后总计 120 > 100，应淘汰 LRU 尾 f1，总字节回落为 80。
	putSized("f3.txt", 20)
	if !slices.Equal(evicted, []string{"f1.txt"}) {
		t.Fatalf("按字节预算应淘汰 f1.txt：got=%v", evicted)
	}
	if st := cache.Stats(); st.Entries != 2 || st.Bytes != 80 {
		t.Fatalf("淘汰 f1 后字节统计异常：%+v", st)
	}

	// 写入单条超大条目 huge.txt（160 字节 > MaxBytes=100）：
	// 必须先淘汰其余全部条目（f2, f3），但保留当前唯一活跃条目 huge.txt。
	putSized("huge.txt", 80)
	if !slices.Equal(evicted, []string{"f1.txt", "f2.txt", "f3.txt"}) {
		t.Fatalf("单条超大文件应淘汰全部旧条目：got=%v", evicted)
	}
	if !cache.Has("huge.txt", "v1") {
		t.Fatal("单条超大活跃条目作为唯一条目时必须保留")
	}
	if st := cache.Stats(); st.Entries != 1 || st.Bytes != 160 || st.Evictions != 3 {
		t.Fatalf("单条超大保留不变量异常：%+v", st)
	}

	// 再写入正常大小文件 small.txt（40 字节）：总计 200 > 100 且 Entries==2 > 1，
	// 应淘汰处于 LRU 尾的 huge.txt，缓存字节自然回落到 40 <= 100。
	putSized("small.txt", 20)
	if !slices.Equal(evicted, []string{"f1.txt", "f2.txt", "f3.txt", "huge.txt"}) {
		t.Fatalf("后续插入正常条目应淘汰超大尾部条目：got=%v", evicted)
	}
	if cache.Has("huge.txt", "v1") || !cache.Has("small.txt", "v1") {
		t.Fatal("huge.txt 应已淘汰且 small.txt 保持驻留")
	}
	if st := cache.Stats(); st.Entries != 1 || st.Bytes != 40 || st.Evictions != 4 {
		t.Fatalf("回落预算后统计异常：%+v", st)
	}
	assertCacheInvariants(t, cache)
}

func TestDiffStateCacheVersionChangeRebuildsWithoutLeak(t *testing.T) {
	evictCount := 0
	cache := NewDiffStateCache(DiffStateCacheOptions{
		MaxEntries: 4,
		MaxBytes:   1024,
		OnEvict: func(string) {
			evictCount++
		},
	})

	ds1, ok := cache.GetOrBuild("main.go", "v1", func() (DiffSource, bool) {
		return DiffSource{FilePath: "main.go", OldText: strings.Repeat("1", 50), NewText: strings.Repeat("2", 50)}, true
	})
	if !ok || ds1 == nil {
		t.Fatal("构建 v1 失败")
	}
	oldNode := cache.entries["main.go"]
	if st := cache.Stats(); st.Entries != 1 || st.Bytes != 100 || st.Builds != 1 {
		t.Fatalf("v1 状态异常：%+v", st)
	}

	// 同 fileKey 切换 version=v2 应失效重建、释放旧节点引用且无字节累加泄漏。
	ds2, ok := cache.GetOrBuild("main.go", "v2", func() (DiffSource, bool) {
		return DiffSource{FilePath: "main.go", OldText: "short", NewText: "newer"}, true
	})
	if !ok || ds2 == nil || ds2 == ds1 {
		t.Fatal("切换版本应构建新的 DiffState 实例")
	}
	if oldNode.prev != nil || oldNode.next != nil || oldNode.state != nil {
		t.Fatal("被新版本替换的旧节点未置 nil 释放引用")
	}
	if cache.Has("main.go", "v1") || !cache.Has("main.go", "v2") {
		t.Fatal("切换版本后应仅匹配 v2")
	}
	if st := cache.Stats(); st.Entries != 1 || st.Bytes != 10 || st.Builds != 2 || evictCount != 0 {
		t.Fatalf("切换版本后存在条目/字节泄漏或误触发淘汰：stats=%+v evictCount=%d", st, evictCount)
	}

	// 若新版本加载失败（load 返回 false）或无可展示内容，应清理旧版本节点防止脏残留。
	if ds3, ok := cache.GetOrBuild("main.go", "v3", func() (DiffSource, bool) {
		return DiffSource{}, false
	}); ok || ds3 != nil {
		t.Fatal("load 返回 false 时应返回 nil, false")
	}
	if st := cache.Stats(); st.Entries != 0 || st.Bytes != 0 {
		t.Fatalf("版本加载失败后应清理旧条目并归零字节：%+v", st)
	}
	assertCacheInvariants(t, cache)
}

func TestDiffStateCacheInvalidatePrefixAndClear(t *testing.T) {
	evictCount := 0
	cache := NewDiffStateCache(DiffStateCacheOptions{
		MaxEntries: 10,
		MaxBytes:   4096,
		OnEvict: func(string) {
			evictCount++
		},
	})

	for _, key := range []string{"pr1::a.go", "pr1::b.go", "pr2::c.go", "pr2::d.go"} {
		if _, ok := cache.GetOrBuild(key, "v1", func() (DiffSource, bool) {
			return DiffSource{FilePath: key, OldText: "old\n", NewText: "new\n"}, true
		}); !ok {
			t.Fatalf("写入 %q 失败", key)
		}
	}

	if cache.Invalidate("not-exist") {
		t.Fatal("Invalidate 不存在的 key 应返回 false")
	}
	nodeA := cache.entries["pr1::a.go"]
	if !cache.Invalidate("pr1::a.go") {
		t.Fatal("Invalidate(pr1::a.go) 应返回 true")
	}
	if nodeA.prev != nil || nodeA.next != nil || nodeA.state != nil {
		t.Fatal("Invalidate 后节点引用应全部置 nil")
	}
	if st := cache.Stats(); st.Entries != 3 || st.Bytes != 24 {
		t.Fatalf("Invalidate 后统计异常：%+v", st)
	}

	// 空前缀保护：不误清空整库。
	if removed := cache.InvalidatePrefix(""); removed != 0 {
		t.Fatalf("InvalidatePrefix 空前缀应返回 0，实际 %d", removed)
	}
	if removed := cache.InvalidatePrefix("pr1::"); removed != 1 {
		t.Fatalf("InvalidatePrefix(pr1::) 删除数 = %d，期望 1", removed)
	}
	if cache.Has("pr1::b.go", "v1") || !cache.Has("pr2::c.go", "v1") || !cache.Has("pr2::d.go", "v1") {
		t.Fatal("InvalidatePrefix(pr1::) 应仅删除 pr1:: 条目")
	}
	if st := cache.Stats(); st.Entries != 2 || st.Bytes != 16 {
		t.Fatalf("InvalidatePrefix 后统计异常：%+v", st)
	}

	nodeC := cache.entries["pr2::c.go"]
	cache.Clear()
	if nodeC.prev != nil || nodeC.next != nil || nodeC.state != nil {
		t.Fatal("Clear 后节点引用应全部置 nil")
	}
	st := cache.Stats()
	if st.Entries != 0 || st.Bytes != 0 || cache.head != nil || cache.tail != nil {
		t.Fatalf("Clear 后应彻底归零：stats=%+v head=%v tail=%v", st, cache.head, cache.tail)
	}
	if evictCount != 0 || st.Evictions != 0 {
		t.Fatalf("主动 Invalidate/Clear 不应触发 OnEvict 或计入 Evictions：cb=%d stats=%d", evictCount, st.Evictions)
	}
	assertCacheInvariants(t, cache)
}

func TestParseUnifiedPatchBoundaries(t *testing.T) {
	t.Run("multi-hunk with git headers and CRLF", func(t *testing.T) {
		patch := strings.Join([]string{
			"diff --git a/app/main.go b/app/main.go",
			"index 1111111..2222222 100644",
			"--- a/app/main.go",
			"+++ b/app/main.go",
			"@@ -1,3 +1,3 @@",
			" package app",
			"-const v = 1",
			"+const v = 2",
			" func init() {}",
			"@@ -20,3 +20,3 @@ func run()",
			" func run() {",
			"-    oldCall()",
			"+    newCall()",
			" }",
			"",
		}, "\r\n")

		oldText, newText := ParseUnifiedPatch(patch)
		wantOld := "package app\nconst v = 1\nfunc init() {}\n@@ -20,3 +20,3 @@ func run()\nfunc run() {\n    oldCall()\n}\n"
		wantNew := "package app\nconst v = 2\nfunc init() {}\n@@ -20,3 +20,3 @@ func run()\nfunc run() {\n    newCall()\n}\n"
		if oldText != wantOld {
			t.Fatalf("oldText 不匹配：\ngot:  %q\nwant: %q", oldText, wantOld)
		}
		if newText != wantNew {
			t.Fatalf("newText 不匹配：\ngot:  %q\nwant: %q", newText, wantNew)
		}
		if strings.Contains(oldText, "\r") || strings.Contains(newText, "\r") {
			t.Fatal("输出不应残留 CR 字符")
		}
	})

	t.Run("no newline at end of file semantics", func(t *testing.T) {
		patchOldNoNL := "@@ -1 +1 @@\n-alpha\n\\ No newline at end of file\n+alpha\n"
		oldText, newText := ParseUnifiedPatch(patchOldNoNL)
		if oldText != "alpha" || newText != "alpha\n" {
			t.Fatalf("仅旧侧无尾换行解析错误：old=%q new=%q", oldText, newText)
		}

		patchBothNoNL := "@@ -1,2 +1,2 @@\n-old\n+new\n tail\n\\ No newline at end of file\n"
		oldText, newText = ParseUnifiedPatch(patchBothNoNL)
		if oldText != "old\ntail" || newText != "new\ntail" {
			t.Fatalf("双侧无尾换行解析错误：old=%q new=%q", oldText, newText)
		}
	})

	t.Run("hunk body lines starting with triple dashes or pluses", func(t *testing.T) {
		patch := "--- a/doc.md\n+++ b/doc.md\n@@ -1,2 +1,2 @@\n----\n--- sql comment\n+++counter\n keep\n"
		oldText, newText := ParseUnifiedPatch(patch)
		if oldText != "---\n-- sql comment\nkeep\n" {
			t.Fatalf("hunk 内 --- 删除行被误吞：got=%q", oldText)
		}
		if newText != "++counter\nkeep\n" {
			t.Fatalf("hunk 内 +++ 新增行被误吞：got=%q", newText)
		}

		validPatch := "--- a/doc.md\n+++ b/doc.md\n@@ -1,3 +1,2 @@\n----\n--- sql comment\n+++counter\n keep\n"
		oldValid, newValid := ParseUnifiedPatch(validPatch)
		if oldValid != oldText || newValid != newText {
			t.Fatalf("标准计数补丁与宽松兜底结果应一致：old=%q new=%q", oldValid, newValid)
		}
	})

	t.Run("added deleted binary and empty patches", func(t *testing.T) {
		oldAdd, newAdd := ParseUnifiedPatch("diff --git a/new.txt b/new.txt\nnew file mode 100644\n--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1,2 @@\n+hello\n+world\n")
		if oldAdd != "" || newAdd != "hello\nworld\n" {
			t.Fatalf("纯新增解析错误：old=%q new=%q", oldAdd, newAdd)
		}

		oldDel, newDel := ParseUnifiedPatch("diff --git a/old.txt b/old.txt\ndeleted file mode 100644\n--- a/old.txt\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-gone\n-bye\n")
		if oldDel != "gone\nbye\n" || newDel != "" {
			t.Fatalf("纯删除解析错误：old=%q new=%q", oldDel, newDel)
		}

		oldBin, newBin := ParseUnifiedPatch("diff --git a/img.png b/img.png\nindex 1..2 100644\nBinary files a/img.png and b/img.png differ\n")
		if oldBin != "" || newBin != "" {
			t.Fatalf("二进制补丁应返回空文本：old=%q new=%q", oldBin, newBin)
		}

		oldEmpty, newEmpty := ParseUnifiedPatch("   \r\n\t ")
		if oldEmpty != "" || newEmpty != "" {
			t.Fatalf("空白补丁应返回空文本：old=%q new=%q", oldEmpty, newEmpty)
		}
	})
}

func TestBuildEditorDiffStateOptionsFitContentAndUntracked(t *testing.T) {
	if ds := BuildEditorDiffState("empty.go", "", ""); ds != nil {
		t.Fatal("双边空文本应返回 nil")
	}

	small := BuildEditorDiffState("dir/sample.go", "package sample\nvar a = 1\n", "package sample\nvar a = 2\n")
	if small == nil {
		t.Fatal("有效 Go 文本应构建非空 DiffState")
	}
	if small.Inline != editor.DiffInlineWordAlt {
		t.Fatalf("Inline = %v, want DiffInlineWordAlt", small.Inline)
	}
	if small.Indicators != editor.DiffBars {
		t.Fatalf("Indicators = %v, want DiffBars", small.Indicators)
	}
	if small.ContextLines != 3 {
		t.Fatalf("ContextLines = %d, want 3", small.ContextLines)
	}
	if !small.FitContent {
		t.Fatal("<= 800 行变更应启用 FitContent")
	}

	// 超过 800 行变更时 FitContent 应为 false。
	var bigNew strings.Builder
	for i := 0; i < DefaultDiffFitContentMaxLines+5; i++ {
		fmt.Fprintf(&bigNew, "line %d\n", i)
	}
	large := BuildEditorDiffState("big.txt", "", bigNew.String())
	if large == nil {
		t.Fatal("大文本应构建非空 DiffState")
	}
	if large.FitContent {
		t.Fatal("> 800 行变更应关闭 FitContent")
	}

	// 在 MyGo 视图渲染上下文中惰性调用 GetOrBuild，验证零 Untracked/OwnedWrites/StaticEffects。
	cache := NewDiffStateCache(DiffStateCacheOptions{})
	var built *editor.DiffState
	tester := ui.NewTester(func() {
		ui.Box().Children(func() {
			ds, ok := cache.GetOrBuild("ui::main.go", "v1", func() (DiffSource, bool) {
				return DiffSource{
					FilePath: "main.go",
					Patch:    "@@ -1 +1 @@\n-old\n+new\n",
				}, true
			})
			if ok {
				built = ds
			}
		})
	}, 320, 200)
	tester.Frame()
	if built == nil {
		t.Fatal("视图构建期内惰性构建 DiffState 失败")
	}
	assertNoReactiveIssues(t, tester)
}
