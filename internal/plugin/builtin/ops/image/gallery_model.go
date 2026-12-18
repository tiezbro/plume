// gallery_model.go 实现画廊领域索引（IndexRecords）、用户原话附件标记清理（CleanAskText）、
// 多词搜索匹配（MatchesQuery）、输入图定位（DrawingFor）及改图结果匹配（EditedFrom）。
package image

import (
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

var (
	reMultiSpace   = regexp.MustCompile(`[ \t]{2,}`)
	reMultiNewline = regexp.MustCompile(`\n{3,}`)
)

// GalleryEntry 表示画廊索引中的单条图片（drawn 生成图或 given 参考输入图）。
type GalleryEntry struct {
	Kind   string
	Record Record
}

// IsDrawn 返回当前条目是否为 image_generate 生成图。
func (e GalleryEntry) IsDrawn() bool { return e.Kind == RecordKindDrawn }

// IsGiven 返回当前条目是否为非生成参考输入图（附件、截图或标注副本）。
func (e GalleryEntry) IsGiven() bool { return e.Kind == RecordKindGiven }

// GalleryIndex 聚合画廊网格、媒体检索、谱系节点与家族规模缓存。
type GalleryIndex struct {
	// Drawn 仅包含生成图，按创建时间倒序、同批按 BatchIndex 倒序排列。
	Drawn []GalleryEntry
	// ByMedia 按规范媒体键索引所有生成图与参考输入图（同媒体键 drawn 覆盖 given）。
	ByMedia map[string]GalleryEntry
	// Nodes 按规范媒体键索引谱系节点，供 FamilyOf 与 OrderLineageFamily 使用。
	Nodes map[string]FamilyNode
	// FamilySizes 缓存每个媒体所属连通谱系家族的节点数。
	FamilySizes map[string]int
}

func isDrawnKind(kind string) bool {
	return kind == "" || kind == RecordKindDrawn
}

func cloneRecord(r Record) Record {
	out := r
	if len(r.SourceRefs) > 0 {
		out.SourceRefs = append([]string(nil), r.SourceRefs...)
	}
	if len(r.SourceMedia) > 0 {
		out.SourceMedia = append([]string(nil), r.SourceMedia...)
	}
	return out
}

// normalizeMediaName 归一化媒体键：合法 media:// 引用保留完整会话命名空间防同名碰撞；
// 其余旧格式路径提取安全文件名以兼容旧索引。
func normalizeMediaName(rawPath string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, mediaRefPrefix) {
		if !pluginapi.IsSafeMediaRef(trimmed) {
			return ""
		}
		return trimmed
	}
	clean := strings.ReplaceAll(trimmed, `\`, "/")
	base := path.Base(clean)
	if base == "" || base == "." || base == "/" || base == ".." {
		return ""
	}
	return base
}

func resolveRecordParents(rec Record, kind string, idToMedia map[string]string) []string {
	self := normalizeMediaName(rec.MediaPath)
	if kind == RecordKindGiven {
		from := normalizeMediaName(rec.FromMedia)
		if from == "" || from == self {
			return nil
		}
		return []string{from}
	}
	seen := make(map[string]bool, len(rec.SourceMedia)+1)
	var out []string
	add := func(raw string) {
		name := normalizeMediaName(raw)
		if name == "" || name == self || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, src := range rec.SourceMedia {
		add(src)
	}
	// 向后兼容旧索引中仅记录 ParentImageID 的衍生关系。
	if pid := strings.TrimSpace(rec.ParentImageID); pid != "" {
		if parentMedia, ok := idToMedia[pid]; ok {
			add(parentMedia)
		}
	}
	return out
}

func matchExistingMediaKey(candidate string, byMedia map[string]GalleryEntry) (string, bool) {
	if _, ok := byMedia[candidate]; ok {
		return candidate, true
	}
	// 兼容旧索引文件名（foo.png）与新 media://<sid>/foo.png 混用时的谱系连接。
	if strings.HasPrefix(candidate, mediaRefPrefix) {
		base := MediaFilename(candidate)
		if base != "" {
			if _, ok := byMedia[base]; ok {
				return base, true
			}
		}
	}
	return "", false
}

// IndexRecords 将原始记录整理为画廊索引：先索引 given 再索引 drawn（同媒体 drawn 胜出），
// 兼容 SourceMedia 与旧 ParentImageID 谱系关系，并按连通分量一次性预计算 FamilySizes。
func IndexRecords(records []Record) GalleryIndex {
	idToMedia := make(map[string]string, len(records))
	for _, rec := range records {
		if id := strings.TrimSpace(rec.ID); id != "" {
			if media := normalizeMediaName(rec.MediaPath); media != "" {
				idToMedia[id] = media
			}
		}
	}

	byMedia := make(map[string]GalleryEntry, len(records))
	for _, rec := range records {
		if rec.Kind != RecordKindGiven {
			continue
		}
		media := normalizeMediaName(rec.MediaPath)
		if media == "" {
			continue
		}
		cp := cloneRecord(rec)
		cp.Kind = RecordKindGiven
		cp.MediaPath = media
		byMedia[media] = GalleryEntry{Kind: RecordKindGiven, Record: cp}
	}
	for _, rec := range records {
		if !isDrawnKind(rec.Kind) {
			continue
		}
		media := normalizeMediaName(rec.MediaPath)
		if media == "" {
			continue
		}
		cp := cloneRecord(rec)
		cp.Kind = RecordKindDrawn
		cp.MediaPath = media
		byMedia[media] = GalleryEntry{Kind: RecordKindDrawn, Record: cp}
	}

	nodes := make(map[string]FamilyNode, len(byMedia))
	drawn := make([]GalleryEntry, 0, len(byMedia))
	for media, entry := range byMedia {
		rawParents := resolveRecordParents(entry.Record, entry.Kind, idToMedia)
		var parents []string
		seenParent := make(map[string]bool, len(rawParents))
		for _, p := range rawParents {
			resolved, ok := matchExistingMediaKey(p, byMedia)
			if !ok || resolved == media || seenParent[resolved] {
				continue
			}
			seenParent[resolved] = true
			parents = append(parents, resolved)
		}
		idx := -1
		if entry.IsDrawn() {
			idx = entry.Record.BatchIndex
			drawn = append(drawn, entry)
		}
		nodes[media] = FamilyNode{
			ID:      media,
			At:      entry.Record.CreatedAt,
			Index:   idx,
			Parents: parents,
		}
	}

	sort.Slice(drawn, func(i, j int) bool {
		a, b := drawn[i].Record, drawn[j].Record
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		if a.BatchIndex != b.BatchIndex {
			return a.BatchIndex > b.BatchIndex
		}
		return a.MediaPath < b.MediaPath
	})

	familySizes := computeFamilySizes(nodes)
	return GalleryIndex{
		Drawn:       drawn,
		ByMedia:     byMedia,
		Nodes:       nodes,
		FamilySizes: familySizes,
	}
}

func computeFamilySizes(nodes map[string]FamilyNode) map[string]int {
	adj := make(map[string][]string, len(nodes))
	for id, node := range nodes {
		for _, p := range node.Parents {
			if _, ok := nodes[p]; !ok {
				continue
			}
			adj[id] = append(adj[id], p)
			adj[p] = append(adj[p], id)
		}
	}
	sizes := make(map[string]int, len(nodes))
	for id := range nodes {
		if _, done := sizes[id]; done {
			continue
		}
		var comp []string
		visited := map[string]bool{id: true}
		stack := []string{id}
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			comp = append(comp, cur)
			for _, next := range adj[cur] {
				if !visited[next] {
					visited[next] = true
					stack = append(stack, next)
				}
			}
		}
		for _, member := range comp {
			sizes[member] = len(comp)
		}
	}
	return sizes
}

// CleanAskText 从用户原话中按附件出现次数剥离已匹配的 【name】 标记，未匹配方括号原样保留，
// 随后折叠连续空格/制表符与 3 个以上连续换行并裁剪首尾空白。
func CleanAskText(text string, attachmentNames []string) string {
	const openMark = "【"
	const closeMark = "】"
	if len(attachmentNames) > 0 && strings.Contains(text, openMark) {
		taken := make([]bool, len(attachmentNames))
		var out strings.Builder
		out.Grow(len(text))
		at := 0
		for at < len(text) {
			relOpen := strings.Index(text[at:], openMark)
			if relOpen == -1 {
				break
			}
			open := at + relOpen
			contentStart := open + len(openMark)
			relClose := strings.Index(text[contentStart:], closeMark)
			if relClose == -1 {
				break
			}
			closePos := contentStart + relClose
			name := text[contentStart:closePos]
			matchIdx := -1
			for i, candidate := range attachmentNames {
				if candidate != "" && candidate == name && !taken[i] {
					matchIdx = i
					break
				}
			}
			if matchIdx == -1 {
				out.WriteString(text[at:contentStart])
				at = contentStart
				continue
			}
			taken[matchIdx] = true
			out.WriteString(text[at:open])
			at = closePos + len(closeMark)
		}
		out.WriteString(text[at:])
		text = reMultiSpace.ReplaceAllString(out.String(), " ")
		text = reMultiNewline.ReplaceAllString(text, "\n\n")
	}
	return strings.TrimSpace(text)
}

// MatchesQuery 按空白切分多词做大小写不敏感 AND 匹配，比对范围包括用户原话、生成提示词、模型名与会话标题。
func MatchesQuery(entry GalleryEntry, sessionTitle, query string) bool {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return true
	}
	title := sessionTitle
	if title == "" {
		title = entry.Record.SessionTitle
	}
	prompt := ""
	if entry.IsDrawn() {
		prompt = entry.Record.Prompt
	}
	haystack := strings.ToLower(entry.Record.AskText + "\n" + prompt + "\n" + title)
	for _, word := range strings.Fields(needle) {
		if !strings.Contains(haystack, word) {
			return false
		}
	}
	return true
}

// DrawingFor 返回「在对话中查看」应跳转的目标生成图：drawn 返回自身，given 返回最早使用该图生成的作品。
func DrawingFor(entry GalleryEntry, idx GalleryIndex) (GalleryEntry, bool) {
	if entry.IsDrawn() {
		return entry, true
	}
	target := normalizeMediaName(entry.Record.MediaPath)
	if target == "" {
		return GalleryEntry{}, false
	}
	var best GalleryEntry
	found := false
	for _, d := range idx.Drawn {
		if !drawnUsesMedia(d, idx, target) {
			continue
		}
		if !found || compareEarliestDrawn(d.Record, best.Record) < 0 {
			best = d
			found = true
		}
	}
	return best, found
}

func drawnUsesMedia(d GalleryEntry, idx GalleryIndex, target string) bool {
	for _, src := range d.Record.SourceMedia {
		if mediaKeysEquivalent(normalizeMediaName(src), target) {
			return true
		}
	}
	if node, ok := idx.Nodes[d.Record.MediaPath]; ok {
		for _, p := range node.Parents {
			if mediaKeysEquivalent(p, target) {
				return true
			}
		}
	}
	return false
}

func mediaKeysEquivalent(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if strings.HasPrefix(a, mediaRefPrefix) != strings.HasPrefix(b, mediaRefPrefix) {
		return MediaFilename(a) != "" && MediaFilename(a) == MediaFilename(b)
	}
	return false
}

// EditedFrom 查找在 since 及之后、由 fromMedia 本身或其标注副本（given.FromMedia == fromMedia）
// 衍生出的最早一张生成图记录。
func EditedFrom(records []Record, fromMedia string, since time.Time) (Record, bool) {
	target := normalizeMediaName(fromMedia)
	if target == "" {
		return Record{}, false
	}
	idToMedia := make(map[string]string, len(records))
	copies := make(map[string]bool)
	for _, rec := range records {
		media := normalizeMediaName(rec.MediaPath)
		if id := strings.TrimSpace(rec.ID); id != "" && media != "" {
			idToMedia[id] = media
		}
		if rec.Kind == RecordKindGiven && mediaKeysEquivalent(normalizeMediaName(rec.FromMedia), target) && media != "" {
			copies[media] = true
		}
	}

	var best Record
	found := false
	for _, rec := range records {
		if !isDrawnKind(rec.Kind) || rec.CreatedAt.Before(since) {
			continue
		}
		sources := resolveRecordParents(rec, RecordKindDrawn, idToMedia)
		matched := false
		for _, src := range sources {
			if mediaKeysEquivalent(src, target) || copies[src] {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if !found || compareEarliestDrawn(rec, best) < 0 {
			best = rec
			found = true
		}
	}
	if !found {
		return Record{}, false
	}
	return cloneRecord(best), true
}

func compareEarliestDrawn(a, b Record) int {
	if a.CreatedAt.Before(b.CreatedAt) {
		return -1
	}
	if a.CreatedAt.After(b.CreatedAt) {
		return 1
	}
	if a.BatchIndex != b.BatchIndex {
		if a.BatchIndex < b.BatchIndex {
			return -1
		}
		return 1
	}
	return strings.Compare(a.MediaPath, b.MediaPath)
}
