// gallery_lineage.go 实现画廊详情页衍生谱系单列拓扑树算法与 MyGo 左侧槽道矢量圆角折线绘制：
// 1:1 复刻 c9e681b7：64px 行高、44px 缩略图、9px 槽距、5px 拐角半径、祖先路径强调色线与活动项外框。
package image

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	lineageRowH    float32 = 64
	lineageThumb   float32 = 44
	lineageThumbPx         = 128
	lineageTop     float32 = (lineageRowH - lineageThumb) / 2
	lineageClear   float32 = 4
	lineageRadius  float32 = 5
	lineageLane    float32 = 9
	lineageFirst   float32 = 11
	lineageInset   float32 = 6
)

type lineageNode struct {
	Item         pluginapi.MediaGalleryItem
	Parents      []string
	IsAnnotation bool
}

type lineageLink struct {
	From   int
	To     int
	Lane   int
	OnPath bool
}

type lineageTree struct {
	Order []lineageNode
	Links []lineageLink
	Lanes int
}

// buildLineageTree 按深度优先拓扑顺序排布单个家族（多父合流等待全部父节点出现以保证所有连线向下），
// 标记当前节点的祖先路径并贪心分配互不重叠的左侧槽道。
func buildLineageTree(
	family []pluginapi.MediaGalleryItem,
	edges []pluginapi.MediaGalleryLineageEdge,
	currentID string,
) lineageTree {
	if len(family) == 0 {
		return lineageTree{}
	}
	members := make(map[string]pluginapi.MediaGalleryItem, len(family))
	for _, item := range family {
		if id := strings.TrimSpace(item.ID); id != "" {
			members[id] = item
		}
	}

	rawParents := make(map[string][]string, len(members))
	annotationChild := make(map[string]bool)
	addParent := func(childID, parentID string) {
		if childID == "" || parentID == "" || childID == parentID {
			return
		}
		if _, ok := members[childID]; !ok {
			return
		}
		if _, ok := members[parentID]; !ok {
			return
		}
		for _, existing := range rawParents[childID] {
			if existing == parentID {
				return
			}
		}
		rawParents[childID] = append(rawParents[childID], parentID)
	}
	for _, edge := range edges {
		pID := strings.TrimSpace(edge.ParentID)
		cID := strings.TrimSpace(edge.ChildID)
		addParent(cID, pID)
		if strings.EqualFold(strings.TrimSpace(edge.Relation), "annotation") {
			annotationChild[cID] = true
		}
	}
	for _, item := range family {
		for _, pID := range item.ParentIDs {
			addParent(strings.TrimSpace(item.ID), strings.TrimSpace(pID))
		}
	}

	nodes := make(map[string]lineageNode, len(members))
	children := make(map[string][]lineageNode, len(members))
	sortedFamily := make([]lineageNode, 0, len(members))
	for id, item := range members {
		parents := rawParents[id]
		node := lineageNode{
			Item:         item,
			Parents:      parents,
			IsAnnotation: annotationChild[id] || (isGivenItem(item) && len(parents) > 0),
		}
		nodes[id] = node
		sortedFamily = append(sortedFamily, node)
	}
	for _, node := range nodes {
		for _, pID := range node.Parents {
			children[pID] = append(children[pID], node)
		}
	}
	for pID := range children {
		list := children[pID]
		sort.Slice(list, func(i, j int) bool {
			return compareItemEarliest(list[i].Item, list[j].Item) < 0
		})
		children[pID] = list
	}
	sort.Slice(sortedFamily, func(i, j int) bool {
		return compareItemEarliest(sortedFamily[i].Item, sortedFamily[j].Item) < 0
	})

	order := make([]lineageNode, 0, len(sortedFamily))
	seen := make(map[string]bool, len(sortedFamily))
	visit := func(start lineageNode) {
		stack := []lineageNode{start}
		for len(stack) > 0 {
			node := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[node.Item.ID] {
				continue
			}
			seen[node.Item.ID] = true
			order = append(order, node)
			var ready []lineageNode
			for _, child := range children[node.Item.ID] {
				if seen[child.Item.ID] {
					continue
				}
				allReady := true
				for _, pID := range child.Parents {
					if !seen[pID] {
						allReady = false
						break
					}
				}
				if allReady {
					ready = append(ready, child)
				}
			}
			for i := len(ready) - 1; i >= 0; i-- {
				stack = append(stack, ready[i])
			}
		}
	}
	for _, node := range sortedFamily {
		if len(node.Parents) == 0 {
			visit(node)
		}
	}
	// 兜底处理异常环，确保所有家族节点都不会丢失。
	for _, node := range sortedFamily {
		visit(node)
	}

	rowIdx := make(map[string]int, len(order))
	for i, node := range order {
		rowIdx[node.Item.ID] = i
	}
	onPath := make(map[string]bool)
	climb := []string{currentID}
	for len(climb) > 0 {
		id := climb[len(climb)-1]
		climb = climb[:len(climb)-1]
		if onPath[id] {
			continue
		}
		node, ok := nodes[id]
		if !ok {
			continue
		}
		onPath[id] = true
		climb = append(climb, node.Parents...)
	}

	links := make([]lineageLink, 0)
	for _, node := range order {
		for _, pID := range node.Parents {
			from, to := rowIdx[pID], rowIdx[node.Item.ID]
			if from > to {
				from, to = to, from
			}
			links = append(links, lineageLink{
				From:   from,
				To:     to,
				Lane:   -1,
				OnPath: onPath[pID] && onPath[node.Item.ID],
			})
		}
	}

	type span struct{ from, to int }
	var taken [][]span
	bentIdx := make([]int, 0, len(links))
	for i, link := range links {
		if link.To != link.From+1 {
			bentIdx = append(bentIdx, i)
		}
	}
	sort.Slice(bentIdx, func(i, j int) bool {
		a, b := links[bentIdx[i]], links[bentIdx[j]]
		if a.From != b.From {
			return a.From < b.From
		}
		return a.To < b.To
	})
	for _, idx := range bentIdx {
		link := links[idx]
		lane := -1
		for l, spans := range taken {
			free := true
			for _, sp := range spans {
				if !(sp.to < link.From || sp.from > link.To) {
					free = false
					break
				}
			}
			if free {
				lane = l
				break
			}
		}
		if lane == -1 {
			lane = len(taken)
			taken = append(taken, nil)
		}
		taken[lane] = append(taken[lane], span{from: link.From, to: link.To})
		links[idx].Lane = lane
	}

	return lineageTree{
		Order: order,
		Links: links,
		Lanes: len(taken),
	}
}

func (st *galleryState) buildGalleryLineageSection(
	item pluginapi.MediaGalleryItem,
	detail *pluginapi.MediaGalleryDetailResponse,
) {
	c := ui.Current()
	r := theme.Reader()
	family := []pluginapi.MediaGalleryItem{item}
	var edges []pluginapi.MediaGalleryLineageEdge
	if detail != nil && len(detail.Family) > 0 {
		family = detail.Family
		edges = detail.Edges
	}
	tree := buildLineageTree(family, edges, item.ID)

	ui.Column().Key("gallery-lineage-sec").Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Key("gallery-lineage-head").Style(
			s.Align(s.Baseline), s.Gap(8), s.Margin(0, 0, 8, 0),
		).Children(func() {
			ui.Text(func() string { return liveMessages(c).GalleryDetailLineage() }).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
			steps := len(tree.Order)
			ui.Text(func() string { return liveMessages(c).GalleryStepsCount(steps) }).Style(
				s.FontSize(theme.FontCaption), s.FontFeatures("tnum"),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		})
		st.buildGalleryLineage(item.ID, tree)
	})
}

func (st *galleryState) buildGalleryLineage(currentID string, tree lineageTree) {
	if len(tree.Order) == 0 {
		return
	}
	r := theme.Reader()
	column := lineageInset
	if tree.Lanes > 0 {
		column = lineageFirst + 3 + float32(tree.Lanes-1)*lineageLane
	}

	ui.Box().Key("gallery-lineage-list").Style(
		s.Width(s.Fill), s.Height(float32(len(tree.Order))*lineageRowH),
	).Children(func() {
		ui.Column().Key("gallery-lineage-rows").Style(s.Width(s.Fill)).Children(func() {
			for _, node := range tree.Order {
				st.buildGalleryLineageRow(node, node.Item.ID == currentID, column)
			}
		})

		if len(tree.Links) > 0 {
			links := append([]lineageLink(nil), tree.Links...)
			linksBox := ui.Box().Key("gallery-lineage-links").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
			).IgnoreInput(true)
			theme.RepaintOn(linksBox, r)
			linksBox.Draw(func(painter *ui.Painter, rect ui.Rect) {
				cur := r.Peek()
				drawLineageLinks(painter, rect, column, cur.Ink, cur.Accent, links)
			})
		}
	})
}

func (st *galleryState) buildGalleryLineageRow(node lineageNode, active bool, column float32) {
	c := ui.Current()
	r := theme.Reader()
	targetID := node.Item.ID
	thumbRef := firstNonEmpty(node.Item.ThumbRef, node.Item.MediaRef)
	wordsFn := func() string { return lineageStepWords(liveMessages(c), node) }
	meta := st.detailMetaFor(targetID)
	metaFn := func() string { return lineageStepMeta(liveMessages(c), node, meta) }

	ui.Box().Key("glin-row-"+targetID).Style(
		s.Width(s.Fill), s.Height(lineageRowH), s.Padding(0, 0, 0, column-lineageInset),
	).Children(func() {
		action.RowSurface(primitive.ClickableBoxSpec{
			Key:     "glin-step-" + targetID,
			Label:   wordsFn,
			Tooltip: wordsFn,
			Tone:    primitive.ToneBare,
			Radius:  primitive.RadiusBtn,
			Padding: s.Padding(0, 12, 0, lineageInset),
			ExtraStyle: []s.Attr{
				s.Height(s.Fill),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					if active {
						return s.Background(cur.CardHover)
					}
					return s.Of(
						s.Background(s.Transparent),
						s.Hover(s.Background(cur.CardHover.Alpha(0.60))),
					)
				}),
				theme.HoverOf(r),
			},
			OnClick: func() {
				st.openDetailSettled(targetID)
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
					thumb := ui.Box().Key("glin-thumb-"+targetID).Style(
						s.Width(lineageThumb), s.Height(lineageThumb), s.NoShrink(true),
					)
					if active {
						theme.RepaintOn(thumb, r)
						// 在 44×44 缩略图外侧隔 2px 画 1.5px 强调色外框，不偏移列几何坐标。
						thumb.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
							cur := r.Peek()
							out := ui.Rect{X: rect.X - 2.75, Y: rect.Y - 2.75, W: rect.W + 5.5, H: rect.H + 5.5}
							painter.Border(out, cur.Accent, 1.5, cur.RBtn+2.75)
						})
					}
					thumb.Children(func() {
						ui.Box().Style(
							s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
							s.Overflow(s.Clip),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card))
							}),
						).Children(func() {
							ui.DynamicOn(func() *ui.Bitmap {
								return st.thumbBitmap(thumbRef, lineageThumbPx)
							}, func(bmp *ui.Bitmap) {
								if bmp != nil {
									ui.Image(bmp).Fit(ui.Cover).Style(
										s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
									)
									return
								}
								ui.Box().Style(
									s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
									s.Align(s.Center), s.Justify(s.Center),
								).Children(func() {
									ui.Icon(icons.Images).Style(
										s.Width(16), s.Height(16),
										s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
									)
								})
							})
						})
					})

					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(wordsFn).Style(
							s.FontSize(theme.FontControl), s.SingleLine(true),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
								if isGivenItem(node.Item) {
									return cur.InkMuted
								}
								return cur.Ink
							})),
						)
						ui.Text(metaFn).Style(
							s.FontSize(theme.FontCaption), s.SingleLine(true),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
						)
					})
				})
			},
		})
	})
}

func lineageStepWords(m locales.Messages, node lineageNode) string {
	if isGivenItem(node.Item) {
		if node.IsAnnotation {
			return m.GalleryMarkedStep()
		}
		return m.GalleryGivenStep()
	}
	if words := itemDisplayWords(node.Item); words != "" {
		return words
	}
	return m.GalleryNoWords()
}

func lineageStepMeta(m locales.Messages, node lineageNode, meta galleryDetailMeta) string {
	var parts []string
	if isDrawnItem(node.Item) {
		if len(node.Parents) > 0 || len(node.Item.ParentIDs) > 0 {
			parts = append(parts, m.GalleryStepEdited())
		} else {
			parts = append(parts, m.GalleryStepDrawn())
		}
	}
	if ts := itemCreatedTime(node.Item); !ts.IsZero() {
		parts = append(parts, ts.In(time.Local).Format("15:04"))
	}
	if isDrawnItem(node.Item) && meta.BatchCount > 1 {
		idx := max(0, meta.BatchIndex)
		parts = append(parts, fmt.Sprintf("%d/%d", idx+1, meta.BatchCount))
	}
	return strings.Join(parts, " · ")
}

func drawLineageLinks(painter *ui.Painter, r ui.Rect, column float32, ink, accent s.Color, links []lineageLink) {
	var quiet, onPath ui.Path
	quiet.Cap(ui.RoundCap).Join(ui.RoundJoin)
	onPath.Cap(ui.RoundCap).Join(ui.RoundJoin)
	hasQuiet, hasOnPath := false, false

	centre := r.X + column + lineageThumb/2
	edge := r.X + column - lineageClear

	for _, link := range links {
		dst := &quiet
		if link.OnPath {
			dst = &onPath
			hasOnPath = true
		} else {
			hasQuiet = true
		}
		if link.Lane < 0 {
			y0 := r.Y + float32(link.From)*lineageRowH + lineageTop + lineageThumb + lineageClear
			y1 := r.Y + float32(link.To)*lineageRowH + lineageTop - lineageClear
			dst.MoveTo(centre, y0).LineTo(centre, y1)
			continue
		}
		x := r.X + column - lineageFirst - float32(link.Lane)*lineageLane
		top := r.Y + float32(link.From)*lineageRowH + lineageRowH/2
		bot := r.Y + float32(link.To)*lineageRowH + lineageRowH/2
		dst.MoveTo(edge, top).
			LineTo(x+lineageRadius, top).
			QuadTo(x, top, x, top+lineageRadius).
			LineTo(x, bot-lineageRadius).
			QuadTo(x, bot, x+lineageRadius, bot).
			LineTo(edge, bot)
	}

	if hasQuiet {
		painter.StrokePath(&quiet, 1.5, ink.Alpha(0.24))
	}
	if hasOnPath {
		painter.StrokePath(&onPath, 1.5, accent.Alpha(0.80))
	}
}

func drawingItemFor(item pluginapi.MediaGalleryItem, detail *pluginapi.MediaGalleryDetailResponse) (pluginapi.MediaGalleryItem, bool) {
	if isDrawnItem(item) {
		if strings.TrimSpace(item.SessionID) != "" {
			return item, true
		}
		return item, false
	}
	if detail == nil {
		if strings.TrimSpace(item.SessionID) != "" {
			return item, true
		}
		return pluginapi.MediaGalleryItem{}, false
	}
	byID := make(map[string]pluginapi.MediaGalleryItem, len(detail.Family))
	for _, member := range detail.Family {
		byID[member.ID] = member
	}
	var best pluginapi.MediaGalleryItem
	found := false
	consider := func(cand pluginapi.MediaGalleryItem) {
		if !isDrawnItem(cand) || strings.TrimSpace(cand.SessionID) == "" {
			return
		}
		if !found || compareItemEarliest(cand, best) < 0 {
			best = cand
			found = true
		}
	}
	for _, edge := range detail.Edges {
		if edge.ParentID == item.ID {
			if child, ok := byID[edge.ChildID]; ok {
				consider(child)
			}
		}
	}
	for _, childID := range item.ChildIDs {
		if child, ok := byID[childID]; ok {
			consider(child)
		}
	}
	if found {
		return best, true
	}
	if strings.TrimSpace(item.SessionID) != "" {
		return item, true
	}
	return pluginapi.MediaGalleryItem{}, false
}

type detailMetaRequest struct {
	ID string `json:"id"`
}

type galleryDetailMeta struct {
	ProjectName   string `json:"projectName"`
	RevisedPrompt string `json:"revisedPrompt"`
	Quality       string `json:"quality"`
	DurationMs    int64  `json:"durationMs"`
	BatchIndex    int    `json:"batchIndex"`
	BatchCount    int    `json:"batchCount"`
	ToolCallID    string `json:"toolCallId,omitempty"`
	MediaRef      string `json:"mediaRef,omitempty"`
}

func (st *galleryState) detailMetaFor(itemID string) galleryDetailMeta {
	if st == nil || st.detailMeta == nil {
		return galleryDetailMeta{}
	}
	return st.detailMeta[strings.TrimSpace(itemID)]
}

func (st *galleryState) loadDetailMeta(itemID string, gen uint64) {
	cleanID := strings.TrimSpace(itemID)
	if cleanID == "" || st.view.Call == nil {
		return
	}
	st.callRPC(rpcImageDetailMeta, detailMetaRequest{ID: cleanID}, func(raw json.RawMessage, err error) {
		if gen != st.detailGen || err != nil {
			return
		}
		var meta galleryDetailMeta
		if !decodeJSON(raw, &meta) {
			return
		}
		if st.detailMeta == nil {
			st.detailMeta = make(map[string]galleryDetailMeta)
		}
		st.detailMeta[cleanID] = meta
		bumpRev(st.detailRevSig)
	})
}

func (st *galleryState) loadFamilyMeta(family []pluginapi.MediaGalleryItem, skipID string, gen uint64) {
	for _, member := range family {
		id := strings.TrimSpace(member.ID)
		if id == "" || id == skipID || !isDrawnItem(member) {
			continue
		}
		st.loadDetailMeta(id, gen)
	}
}
