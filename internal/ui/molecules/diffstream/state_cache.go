// state_cache.go 实现零业务依赖的按需惰性 DiffState 有界 LRU 缓存与 unified diff 解析构建器，
// 核心入口为 NewDiffStateCache、DiffStateCache.GetOrBuild、ParseUnifiedPatch 与 BuildEditorDiffState。
package diffstream

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	// DefaultDiffCacheMaxEntries 是 DiffStateCache 默认最大缓存文件条目数。
	DefaultDiffCacheMaxEntries = 24
	// DefaultDiffCacheMaxBytes 是 DiffStateCache 默认最大文本字节预算（8 MiB）。
	DefaultDiffCacheMaxBytes = 8 * 1024 * 1024
	// DefaultDiffFitContentMaxLines 是 BuildEditorDiffState 启用 FitContent 的默认增删总行数阈值。
	DefaultDiffFitContentMaxLines = 800
)

// DiffStateCacheOptions 配置 DiffStateCache 的条目数、字节预算与 LRU 淘汰回调。
type DiffStateCacheOptions struct {
	// MaxEntries 为最大驻留条目数；<= 0 时回退为 DefaultDiffCacheMaxEntries。
	MaxEntries int
	// MaxBytes 为最大驻留文本总字节预算（按各条目 oldText + newText 字节数计）；
	// <= 0 时回退为 DefaultDiffCacheMaxBytes。
	MaxBytes int
	// OnEvict 在条目因超出 MaxEntries 或 MaxBytes 被 LRU 淘汰后触发；
	// 仅在被动容量/字节淘汰时调用，主动调用 Invalidate、InvalidatePrefix 或 Clear 不触发。
	OnEvict func(fileKey string)
}

// DiffSource 描述单次惰性构建 editor.DiffState 所需的源文本或 unified patch。
type DiffSource struct {
	// FilePath 用于按扩展名推断语法高亮语言；为空时回退使用缓存键 fileKey。
	FilePath string
	// Patch 为单文件 unified diff 文本；仅当 OldText 与 NewText 均为空时经 ParseUnifiedPatch 解析。
	Patch string
	// OldText 为改动前文本；与 NewText 任一非空时直接使用双边文本而跳过 Patch 解析。
	OldText string
	// NewText 为改动后文本；与 OldText 任一非空时直接使用双边文本而跳过 Patch 解析。
	NewText string
}

// DiffStateCacheStats 汇总 DiffStateCache 当前驻留规模、配置上限与累计观测计数。
type DiffStateCacheStats struct {
	Entries    int
	Bytes      int
	MaxEntries int
	MaxBytes   int
	Builds     int
	Hits       int
	Evictions  int
}

type diffCacheNode struct {
	fileKey string
	version string
	bytes   int
	state   *editor.DiffState
	prev    *diffCacheNode
	next    *diffCacheNode
}

// DiffStateCache 为多文件 Diff 流提供 O(1) 按需惰性构建与双预算（条目数 + 字节数）LRU 缓存。
//
// 线程所有权：本类型完全归 UI 主线程独占所有，内部零互斥锁，严禁跨 goroutine 并发访问；
// 若源文本或补丁在后台协程读取，须先派发回 UI 主线程后再调用本缓存方法。
//
// 预算边界不变量：
//   - 正常情况下驻留条目数不超过 MaxEntries，驻留总字节不超过 MaxBytes；
//   - 当单条活跃文件自身字节数超过 MaxBytes 时，缓存会先从 LRU 尾淘汰其余全部条目，
//     并保留该唯一活跃条目（此时 Entries == 1 且 Bytes > MaxBytes），直至后续新条目将其挤出或主动失效。
type DiffStateCache struct {
	maxEntries int
	maxBytes   int
	onEvict    func(fileKey string)

	entries    map[string]*diffCacheNode
	head       *diffCacheNode // MRU 端（最近访问/构建）
	tail       *diffCacheNode // LRU 端（最先淘汰）
	totalBytes int

	builds    int
	hits      int
	evictions int
}

// NewDiffStateCache 创建按条目数与文本字节双预算裁剪的 DiffStateCache。
// 未设置或非正数的 MaxEntries / MaxBytes 自动采用默认常量。
func NewDiffStateCache(opts DiffStateCacheOptions) *DiffStateCache {
	maxEntries := opts.MaxEntries
	if maxEntries <= 0 {
		maxEntries = DefaultDiffCacheMaxEntries
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultDiffCacheMaxBytes
	}
	return &DiffStateCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		onEvict:    opts.OnEvict,
		entries:    make(map[string]*diffCacheNode),
	}
}

// Get 仅执行命中查询：当 fileKey 存在且版本与 version 一致时将其提升至 MRU、累加 Hits 并返回；
// 未命中或版本不一致时返回 nil, false，不改变 LRU 顺序。
func (c *DiffStateCache) Get(fileKey, version string) (*editor.DiffState, bool) {
	if c == nil {
		return nil, false
	}
	node, ok := c.entries[fileKey]
	if !ok || node.version != version {
		return nil, false
	}
	c.moveToFront(node)
	c.hits++
	return node.state, true
}

// Has 判断缓存中是否存在指定 fileKey 且版本匹配的条目，不修改 LRU 顺序与命中计数。
func (c *DiffStateCache) Has(fileKey, version string) bool {
	if c == nil {
		return false
	}
	node, ok := c.entries[fileKey]
	return ok && node.version == version
}

// GetOrBuild 按需获取或惰性构建指定文件与版本的 editor.DiffState。
//
// 命中同版本时不调用 load，直接提升至 MRU 并累加 Hits；未命中或版本变更时调用 load，
// 若仅提供 Patch 则经 ParseUnifiedPatch 提取双边文本，再由 BuildEditorDiffState 构造并写入缓存。
// 写入后按 MaxEntries 与 MaxBytes 双预算从 LRU 尾淘汰（单条超字节预算且为唯一条目时保留当前活跃条目），
// 淘汰节点先断开 prev/next/state 引用并移出 map 以杜绝内存滞留，再触发 OnEvict。
func (c *DiffStateCache) GetOrBuild(
	fileKey, version string,
	load func() (DiffSource, bool),
) (*editor.DiffState, bool) {
	if c == nil {
		return nil, false
	}
	if state, ok := c.Get(fileKey, version); ok {
		return state, true
	}

	if load == nil {
		c.removeKeyIfPresent(fileKey)
		return nil, false
	}

	src, ok := load()
	if !ok {
		// 因为版本已失效或加载放弃，所以清理同 key 残留的旧版本节点避免长期占内存。
		c.removeKeyIfPresent(fileKey)
		return nil, false
	}

	oldText, newText := src.OldText, src.NewText
	if oldText == "" && newText == "" && src.Patch != "" {
		oldText, newText = ParseUnifiedPatch(src.Patch)
	}

	filePath := src.FilePath
	if filePath == "" {
		filePath = fileKey
	}
	state := BuildEditorDiffState(filePath, oldText, newText)
	if state == nil {
		c.removeKeyIfPresent(fileKey)
		return nil, false
	}

	// 在 load 返回后重新定位并清理旧节点，防止 load 内部触发清理导致使用悬空指针。
	c.removeKeyIfPresent(fileKey)

	entryBytes := len(oldText) + len(newText)
	node := &diffCacheNode{
		fileKey: fileKey,
		version: version,
		bytes:   entryBytes,
		state:   state,
	}
	c.pushFront(node)
	c.entries[fileKey] = node
	c.totalBytes += entryBytes
	c.builds++

	c.evictOverflow()
	return state, true
}

// Invalidate 主动失效指定 fileKey 对应的缓存条目并释放其 DiffState 引用，返回是否命中删除。
// 主动失效不计入 Evictions，也不触发 OnEvict。
func (c *DiffStateCache) Invalidate(fileKey string) bool {
	if c == nil {
		return false
	}
	node, ok := c.entries[fileKey]
	if !ok {
		return false
	}
	c.removeNode(node)
	return true
}

// InvalidatePrefix 主动失效所有键以 prefix 开头的缓存条目并返回删除数量。
// 当 prefix 为空时不执行删除并返回 0（整库清空请显式调用 Clear）；不计入 Evictions，也不触发 OnEvict。
func (c *DiffStateCache) InvalidatePrefix(prefix string) int {
	if c == nil || prefix == "" {
		return 0
	}
	removed := 0
	for cur := c.head; cur != nil; {
		next := cur.next
		if strings.HasPrefix(cur.fileKey, prefix) {
			c.removeNode(cur)
			removed++
		}
		cur = next
	}
	return removed
}

// Clear 清空全部缓存条目并将驻留计数 Entries 与 Bytes 归零，断开全部节点与 DiffState 引用；
// 保留累计观测计数 Builds、Hits 与 Evictions，且不触发 OnEvict。
func (c *DiffStateCache) Clear() {
	if c == nil {
		return
	}
	for cur := c.head; cur != nil; {
		next := cur.next
		cur.prev = nil
		cur.next = nil
		cur.state = nil
		cur = next
	}
	clear(c.entries)
	c.head = nil
	c.tail = nil
	c.totalBytes = 0
}

// Stats 返回当前缓存驻留条目数、占用字节、配置上限及累计 Builds/Hits/Evictions 快照。
func (c *DiffStateCache) Stats() DiffStateCacheStats {
	if c == nil {
		return DiffStateCacheStats{}
	}
	return DiffStateCacheStats{
		Entries:    len(c.entries),
		Bytes:      c.totalBytes,
		MaxEntries: c.maxEntries,
		MaxBytes:   c.maxBytes,
		Builds:     c.builds,
		Hits:       c.hits,
		Evictions:  c.evictions,
	}
}

func (c *DiffStateCache) removeKeyIfPresent(fileKey string) {
	if node, ok := c.entries[fileKey]; ok {
		c.removeNode(node)
	}
}

func (c *DiffStateCache) pushFront(n *diffCacheNode) {
	n.prev = nil
	n.next = c.head
	if c.head != nil {
		c.head.prev = n
	} else {
		c.tail = n
	}
	c.head = n
}

func (c *DiffStateCache) moveToFront(n *diffCacheNode) {
	if n == nil || c.head == n {
		return
	}
	if n.prev != nil {
		n.prev.next = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		c.tail = n.prev
	}
	n.prev = nil
	n.next = c.head
	if c.head != nil {
		c.head.prev = n
	}
	c.head = n
	if c.tail == nil {
		c.tail = n
	}
}

func (c *DiffStateCache) removeNode(n *diffCacheNode) {
	if n == nil {
		return
	}
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		c.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		c.tail = n.prev
	}
	c.totalBytes -= n.bytes
	if c.totalBytes < 0 {
		c.totalBytes = 0
	}
	delete(c.entries, n.fileKey)
	// 显式清空节点指针与 editor.DiffState 引用，避免被外部间接持有时滞留整条链表与双缓冲内存。
	n.prev = nil
	n.next = nil
	n.state = nil
}

func (c *DiffStateCache) evictOverflow() {
	var evictedKeys []string
	// 因为单条超大文件仍需能在当前面板正常渲染，所以当仅剩唯一活跃条目时停止按字节预算驱逐。
	for c.tail != nil && (len(c.entries) > c.maxEntries || (c.totalBytes > c.maxBytes && len(c.entries) > 1)) {
		victim := c.tail
		key := victim.fileKey
		c.removeNode(victim)
		c.evictions++
		if c.onEvict != nil {
			evictedKeys = append(evictedKeys, key)
		}
	}
	// 先完成全部内部链表与 map 收敛，再按 LRU 淘汰顺序触发外部回调，防止重入读取到半淘汰态。
	for _, key := range evictedKeys {
		c.onEvict(key)
	}
}

// ParseUnifiedPatch 解析单文件多 hunk unified diff，将其还原为供 editor.DiffState 展示的旧/新双边文本。
//
// 主路径委托 MyGo 原生 editor.ParsePatch 处理标准 git diff / unified diff（含文件头过滤、二进制判定、
// 空格裁剪空上下文行与 `\ No newline` 语义）；当外部源传入截断补丁或 hunk 行数与头声明不一致时，
// 自动回退到宽松行扫描，确保界面不丢块。仅在多处 hunk 之间保留 `@@` 分隔行，避免单 hunk 首行出现多余元信息。
func ParseUnifiedPatch(patch string) (oldText, newText string) {
	if strings.TrimSpace(patch) == "" {
		return "", ""
	}
	norm := strings.ReplaceAll(patch, "\r\n", "\n")

	if files, err := editor.ParsePatch(norm); err == nil {
		var acc unifiedPatchAccumulator
		hunkCnt := 0
		for _, f := range files {
			if f.Binary {
				continue
			}
			for _, h := range f.Hunks {
				hunkCnt++
				acc.lastSide = patchSideNone
				// 仅在多处 hunk 之间插入 @@ 分隔行，避免单 hunk 首行出现非源码行，同时防止跨段变更粘连。
				if hunkCnt > 1 {
					acc.addBoth(formatPatchHunkHeader(h))
					acc.lastSide = patchSideNone
				}
				for _, line := range h.Lines {
					acc.applyHunkLine(line)
				}
			}
		}
		return acc.finish()
	}

	return parseUnifiedPatchLoose(norm)
}

func formatPatchHunkHeader(h editor.PatchHunk) string {
	oldRange := formatHunkRange(h.OldStart, h.OldLines)
	newRange := formatHunkRange(h.NewStart, h.NewLines)
	if h.Section != "" {
		return fmt.Sprintf("@@ -%s +%s @@ %s", oldRange, newRange, h.Section)
	}
	return fmt.Sprintf("@@ -%s +%s @@", oldRange, newRange)
}

func formatHunkRange(start, count int) string {
	if count == 1 {
		return strconv.Itoa(start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}

// parseUnifiedPatchLoose 在 editor.ParsePatch 因截断或 hunk 计数偏差报错时提供宽松兜底，
// 仅消费已进入 `@@` hunk 的变更与上下文行，避免把文件头或二进制声明误当正文。
func parseUnifiedPatchLoose(norm string) (oldText, newText string) {
	lines := strings.Split(strings.TrimSuffix(norm, "\n"), "\n")
	var acc unifiedPatchAccumulator
	inHunk := false
	hunkCnt := 0

	for i, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			inHunk = false
			acc.lastSide = patchSideNone
			continue
		}
		if strings.HasPrefix(line, "@@") {
			inHunk = true
			hunkCnt++
			acc.lastSide = patchSideNone
			if hunkCnt > 1 {
				acc.addBoth(line)
				acc.lastSide = patchSideNone
			}
			continue
		}
		if !inHunk {
			continue
		}
		if line == "" {
			if i < len(lines)-1 && !strings.HasPrefix(lines[i+1], "diff --git ") {
				acc.addBoth("")
			}
			continue
		}
		acc.applyHunkLine(line)
	}

	return acc.finish()
}

const (
	patchSideNone uint8 = iota
	patchSideOld
	patchSideNew
	patchSideBoth
)

type unifiedPatchAccumulator struct {
	oldLines []string
	newLines []string
	lastSide uint8
	oldNoNL  bool
	newNoNL  bool
}

func (a *unifiedPatchAccumulator) applyHunkLine(line string) {
	if strings.HasPrefix(line, `\ No newline`) {
		a.markNoTrailingNewline()
		return
	}
	if line == "" {
		a.addBoth("")
		return
	}
	switch line[0] {
	case '+':
		a.addNew(line[1:])
	case '-':
		a.addOld(line[1:])
	case ' ':
		a.addBoth(line[1:])
	default:
		a.addBoth(line)
	}
}

func (a *unifiedPatchAccumulator) addOld(line string) {
	a.oldLines = append(a.oldLines, line)
	a.oldNoNL = false
	a.lastSide = patchSideOld
}

func (a *unifiedPatchAccumulator) addNew(line string) {
	a.newLines = append(a.newLines, line)
	a.newNoNL = false
	a.lastSide = patchSideNew
}

func (a *unifiedPatchAccumulator) addBoth(line string) {
	a.oldLines = append(a.oldLines, line)
	a.newLines = append(a.newLines, line)
	a.oldNoNL = false
	a.newNoNL = false
	a.lastSide = patchSideBoth
}

func (a *unifiedPatchAccumulator) markNoTrailingNewline() {
	switch a.lastSide {
	case patchSideOld:
		a.oldNoNL = true
	case patchSideNew:
		a.newNoNL = true
	case patchSideBoth:
		a.oldNoNL = true
		a.newNoNL = true
	}
}

func (a *unifiedPatchAccumulator) finish() (oldText, newText string) {
	if len(a.oldLines) > 0 {
		oldText = strings.Join(a.oldLines, "\n")
		if !a.oldNoNL {
			oldText += "\n"
		}
	}
	if len(a.newLines) > 0 {
		newText = strings.Join(a.newLines, "\n")
		if !a.newNoNL {
			newText += "\n"
		}
	}
	return oldText, newText
}

// BuildEditorDiffState 根据文件路径与旧/新双边文本构造标准 editor.DiffState。
// 双边均为空时返回 nil；FitContent 经 ui.Untrack 按 DefaultDiffFitContentMaxLines（800 行）计算，
// 避免在响应式渲染体内惰性构建时意外订阅 DiffState 内部信号。
func BuildEditorDiffState(filePath, oldText, newText string) *editor.DiffState {
	if oldText == "" && newText == "" {
		return nil
	}
	oldBuf := editor.NewBuffer(oldText)
	newBuf := editor.NewBuffer(newText)
	if filePath != "" {
		if lang := editor.LanguageFor(filepath.Base(filePath)); lang != nil {
			oldBuf.SetLanguage(lang)
			newBuf.SetLanguage(lang)
		}
	}
	ds := &editor.DiffState{
		Old:          oldBuf,
		New:          newBuf,
		Inline:       editor.DiffInlineWordAlt,
		Indicators:   editor.DiffBars,
		ContextLines: 3,
	}
	// 因为 GetOrBuild 可能在视图渲染闭包内惰性调用，所以用 ui.Untrack 隔离 ds.Stats() 的内部信号读取。
	ds.FitContent = ui.Untrack(func() bool {
		added, deleted := ds.Stats()
		return added+deleted <= DefaultDiffFitContentMaxLines
	})
	return ds
}
