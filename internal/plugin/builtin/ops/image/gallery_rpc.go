// gallery_rpc.go 实现 media_gallery.list（高效分页、多词搜索、会话过滤与 EmptyLibrary 区分）、
// media_gallery.detail（连通谱系家族、有向边与声明式动作）以及画廊条目 DTO 映射辅助。
package image

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	// galleryListByteBudget 预留安全余量，确保单页 JSON 编码恒低于 256 KiB MaxPayloadBytes。
	galleryListByteBudget = 200 * 1024
	maxLineageRefsPerItem = 64
	maxGalleryEdges       = pluginapi.MaxViewListLimit * 2
)

func (s *imageService) mediaGalleryHandlers() pluginsdk.MediaGalleryRPCHandlers {
	return pluginsdk.MediaGalleryRPCHandlers{
		List:   s.handleGalleryList,
		Detail: s.handleGalleryDetail,
		Action: s.handleGalleryAction,
	}
}

func (s *imageService) handleGalleryList(
	ctx context.Context,
	req pluginapi.MediaGalleryListRequest,
	host *pluginsdk.Host,
) (pluginapi.MediaGalleryListResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.MediaGalleryListResponse{}, err
	}

	locale := s.currentLocale(host)
	txt := textsForLocale(locale)

	records := s.store.ListTopLevelRecords()
	idx := IndexRecords(records)
	emptyLibrary := len(idx.Drawn) == 0

	source, err := selectEntriesByKind(idx, req.Kind)
	if err != nil {
		return pluginapi.MediaGalleryListResponse{}, err
	}

	offset, limit, err := resolveGalleryPage(req.Offset, req.Limit, req.Cursor)
	if err != nil {
		return pluginapi.MediaGalleryListResponse{}, err
	}

	sessionFilter := strings.TrimSpace(req.SessionID)
	query := strings.TrimSpace(req.Query)
	matched := make([]GalleryEntry, 0, len(source))
	for _, entry := range source {
		if sessionFilter != "" && strings.TrimSpace(entry.Record.SessionID) != sessionFilter {
			continue
		}
		if query != "" && !MatchesQuery(entry, entry.Record.SessionTitle, query) {
			continue
		}
		if RecordMediaRef(entry.Record) == "" {
			continue
		}
		matched = append(matched, entry)
	}

	total := len(matched)
	if offset >= total {
		return pluginapi.MediaGalleryListResponse{
			Items:        []pluginapi.MediaGalleryItem{},
			Total:        total,
			Offset:       offset,
			Limit:        limit,
			HasMore:      false,
			EmptyLibrary: emptyLibrary,
		}, nil
	}

	childrenByMedia := buildChildrenByMedia(idx.Nodes)
	end := min(offset+limit, total)
	items := make([]pluginapi.MediaGalleryItem, 0, end-offset)
	usedBytes := 512

	for i := offset; i < end; i++ {
		entry := matched[i]
		mediaKey := normalizeMediaName(entry.Record.MediaPath)
		item := buildGalleryItem(entry, mediaKey, idx, childrenByMedia, txt)
		encoded, mErr := json.Marshal(item)
		if mErr != nil {
			continue
		}
		// 单页响应接近 256 KiB 线协议硬上限时提前收口并由下一页游标续读。
		if len(items) > 0 && usedBytes+len(encoded)+1 > galleryListByteBudget {
			break
		}
		items = append(items, item)
		usedBytes += len(encoded) + 1
	}

	hasMore := offset+len(items) < total
	nextCursor := ""
	if hasMore {
		nextCursor = strconv.Itoa(offset + len(items))
	}
	return pluginapi.MediaGalleryListResponse{
		Items:        items,
		Total:        total,
		Offset:       offset,
		Limit:        limit,
		HasMore:      hasMore,
		NextCursor:   nextCursor,
		EmptyLibrary: emptyLibrary,
	}, nil
}

func (s *imageService) handleGalleryDetail(
	ctx context.Context,
	req pluginapi.MediaGalleryDetailRequest,
	host *pluginsdk.Host,
) (pluginapi.MediaGalleryDetailResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.MediaGalleryDetailResponse{}, err
	}

	locale := s.currentLocale(host)
	txt := textsForLocale(locale)

	records := s.store.ListTopLevelRecords()
	idx := IndexRecords(records)
	mediaKey, entry, ok := findGalleryEntry(idx, req.ItemID)
	if !ok {
		return pluginapi.MediaGalleryDetailResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "gallery item not found")
	}

	childrenByMedia := buildChildrenByMedia(idx.Nodes)
	targetItem := buildGalleryItem(entry, mediaKey, idx, childrenByMedia, txt)

	famNodes := FamilyOf(mediaKey, idx.Nodes)
	tree := BuildLineageTree(famNodes, mediaKey)
	orderedNodes := clampFamilyWindow(tree.Order, mediaKey, pluginapi.MaxViewListLimit)

	includedIDs := make(map[string]string, len(orderedNodes))
	familyItems := make([]pluginapi.MediaGalleryItem, 0, len(orderedNodes))
	for _, n := range orderedNodes {
		famEntry, exists := idx.ByMedia[n.ID]
		if !exists || RecordMediaRef(famEntry.Record) == "" {
			continue
		}
		famItem := buildGalleryItem(famEntry, n.ID, idx, childrenByMedia, txt)
		includedIDs[n.ID] = famItem.ID
		familyItems = append(familyItems, famItem)
	}

	edges := buildLineageEdges(orderedNodes, includedIDs, idx)
	actions := buildGalleryActions(txt, resolveOpenSessionID(entry, idx) != "")
	return pluginapi.MediaGalleryDetailResponse{
		Item:    targetItem,
		Family:  familyItems,
		Edges:   edges,
		Actions: actions,
	}, nil
}

type imageDetailMetaResponse struct {
	ProjectName   string `json:"projectName"`
	RevisedPrompt string `json:"revisedPrompt"`
	Quality       string `json:"quality"`
	DurationMs    int64  `json:"durationMs"`
	BatchIndex    int    `json:"batchIndex"`
	BatchCount    int    `json:"batchCount"`
	ToolCallID    string `json:"toolCallId,omitempty"`
	MediaRef      string `json:"mediaRef,omitempty"`
}

// handleDetailMeta 处理私有只读 RPC image.detail_meta，回传公共 MediaGalleryItem 未承载的
// 项目名、润色提示词、质量、耗时与同批序号元数据，不污染公共契约字段。
func (s *imageService) handleDetailMeta(ctx context.Context, rawArgs json.RawMessage) (pluginapi.UIRPCResponse, error) {
	if err := ctx.Err(); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	id, err := decodeDetailMetaIDArg(rawArgs)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}

	records := s.store.ListTopLevelRecords()
	idx := IndexRecords(records)
	_, entry, ok := findGalleryEntry(idx, id)
	if !ok {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "gallery item not found")
	}

	meta := buildDetailMetaResponse(entry, idx, records)
	encoded, err := json.Marshal(meta)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode detail meta failed")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func decodeDetailMetaIDArg(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "image.detail_meta requires JSON object with id")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var in struct {
		ID string `json:"id"`
	}
	if err := dec.Decode(&in); err != nil {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid image.detail_meta args")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid trailing data in image.detail_meta args")
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "image.detail_meta requires non-empty id")
	}
	return id, nil
}

func buildDetailMetaResponse(entry GalleryEntry, idx GalleryIndex, allRecords []Record) imageDetailMetaResponse {
	rec := entry.Record
	batchIndex, batchCount := resolveRecordBatchPosition(entry, allRecords)
	callID := strings.TrimSpace(rec.ToolCallID)
	mediaRef := RecordMediaRef(rec)
	if callID == "" && !entry.IsDrawn() {
		if drawn, ok := DrawingFor(entry, idx); ok {
			callID = strings.TrimSpace(drawn.Record.ToolCallID)
			if mediaRef == "" {
				mediaRef = RecordMediaRef(drawn.Record)
			}
		}
	}
	return imageDetailMetaResponse{
		ProjectName:   sanitizeSingleLine(rec.ProjectName, pluginapi.MaxViewShortTextRunes),
		RevisedPrompt: sanitizeMultiLine(rec.RevisedPrompt, pluginapi.MaxViewTextBytes),
		Quality:       sanitizeSingleLine(rec.Quality, pluginapi.MaxViewShortTextRunes),
		DurationMs:    max(int64(0), rec.DurationMs),
		BatchIndex:    batchIndex,
		BatchCount:    batchCount,
		ToolCallID:    sanitizeOpaqueRef(callID),
		MediaRef:      mediaRef,
	}
}

func resolveRecordBatchPosition(entry GalleryEntry, allRecords []Record) (int, int) {
	if !entry.IsDrawn() {
		return 0, 0
	}
	rec := entry.Record
	batchIndex := max(0, rec.BatchIndex)
	batchCount := max(0, rec.BatchCount)

	// 兼容旧索引未持久化 batchCount 的多图记录：按同会话 + 同 toolCallId 推导同批数量与序号。
	callID := strings.TrimSpace(rec.ToolCallID)
	if batchCount <= 1 && callID != "" {
		var siblings []Record
		for _, cand := range allRecords {
			if cand.IsDrawn() && strings.TrimSpace(cand.ToolCallID) == callID && strings.TrimSpace(cand.SessionID) == strings.TrimSpace(rec.SessionID) {
				siblings = append(siblings, cand)
			}
		}
		if len(siblings) > 1 {
			batchCount = len(siblings)
			allZeroIndex := true
			for _, sib := range siblings {
				if sib.BatchIndex > 0 {
					allZeroIndex = false
					break
				}
			}
			if allZeroIndex {
				sort.SliceStable(siblings, func(i, j int) bool {
					if !siblings[i].CreatedAt.Equal(siblings[j].CreatedAt) {
						return siblings[i].CreatedAt.Before(siblings[j].CreatedAt)
					}
					return siblings[i].MediaPath < siblings[j].MediaPath
				})
				targetKey := normalizeMediaName(rec.MediaPath)
				for i, sib := range siblings {
					if sib.ID == rec.ID || (targetKey != "" && normalizeMediaName(sib.MediaPath) == targetKey) {
						batchIndex = i
						break
					}
				}
			}
		}
	}
	if batchCount > 0 && batchIndex >= batchCount {
		batchCount = batchIndex + 1
	}
	return batchIndex, batchCount
}

func selectEntriesByKind(idx GalleryIndex, rawKind string) ([]GalleryEntry, error) {
	switch strings.ToLower(strings.TrimSpace(rawKind)) {
	case "", RecordKindDrawn:
		return idx.Drawn, nil
	case RecordKindGiven:
		out := make([]GalleryEntry, 0, len(idx.ByMedia))
		for _, e := range idx.ByMedia {
			if e.IsGiven() {
				out = append(out, e)
			}
		}
		sortEntriesNewestFirst(out)
		return out, nil
	case "all":
		out := make([]GalleryEntry, 0, len(idx.ByMedia))
		for _, e := range idx.ByMedia {
			out = append(out, e)
		}
		sortEntriesNewestFirst(out)
		return out, nil
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported gallery kind %q", rawKind))
	}
}

func sortEntriesNewestFirst(entries []GalleryEntry) {
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i].Record, entries[j].Record
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		if a.BatchIndex != b.BatchIndex {
			return a.BatchIndex > b.BatchIndex
		}
		return a.MediaPath < b.MediaPath
	})
}

func resolveGalleryPage(offset, limit int, cursor string) (int, int, error) {
	if limit <= 0 {
		limit = pluginapi.DefaultViewListLimit
	}
	if limit > pluginapi.MaxViewListLimit {
		limit = pluginapi.MaxViewListLimit
	}
	if offset == 0 && strings.TrimSpace(cursor) != "" {
		parsed, err := strconv.Atoi(strings.TrimSpace(cursor))
		if err != nil || parsed < 0 {
			return 0, 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid media_gallery cursor")
		}
		offset = parsed
	}
	return offset, limit, nil
}

func buildChildrenByMedia(nodes map[string]FamilyNode) map[string][]string {
	children := make(map[string][]string, len(nodes))
	for id, node := range nodes {
		for _, p := range node.Parents {
			if _, ok := nodes[p]; ok {
				children[p] = append(children[p], id)
			}
		}
	}
	for p := range children {
		list := children[p]
		sort.Slice(list, func(i, j int) bool {
			return compareFamilyNode(nodes[list[i]], nodes[list[j]]) < 0
		})
		children[p] = list
	}
	return children
}

func buildGalleryItem(
	entry GalleryEntry,
	mediaKey string,
	idx GalleryIndex,
	childrenByMedia map[string][]string,
	txt imageTexts,
) pluginapi.MediaGalleryItem {
	rec := entry.Record
	mediaRef := RecordMediaRef(rec)
	mimeType := strings.TrimSpace(rec.MediaType)
	if mimeType == "" {
		mimeType = mimeFromMediaRef(mediaRef)
	}
	titleSource := strings.TrimSpace(rec.AskText)
	if titleSource == "" {
		titleSource = strings.TrimSpace(rec.Prompt)
	}
	if titleSource == "" {
		titleSource = MediaFilename(mediaRef)
	}
	modelLabel := strings.TrimSpace(rec.ModelName)
	if modelLabel == "" {
		modelLabel = strings.TrimSpace(rec.Model)
	}

	parentIDs := collectRelatedItemIDs(idx.Nodes[mediaKey].Parents, idx)
	childIDs := collectRelatedItemIDs(childrenByMedia[mediaKey], idx)
	familySize := idx.FamilySizes[mediaKey]
	if familySize <= 0 {
		familySize = 1
	}

	createdUnix := rec.CreatedAt.Unix()
	if createdUnix < 0 {
		createdUnix = 0
	}
	batchIndex := rec.BatchIndex
	if batchIndex < 0 {
		batchIndex = 0
	}

	hasSession := resolveOpenSessionID(entry, idx) != ""
	return pluginapi.MediaGalleryItem{
		ID:            galleryItemID(rec, mediaKey),
		MediaRef:      mediaRef,
		ThumbRef:      mediaRef,
		MIME:          sanitizeSingleLine(mimeType, pluginapi.MaxViewShortTextRunes),
		Width:         max(0, rec.Width),
		Height:        max(0, rec.Height),
		Title:         sanitizeSingleLine(titleSource, pluginapi.MaxViewTitleRunes),
		Prompt:        sanitizeMultiLine(rec.Prompt, pluginapi.MaxViewTextBytes),
		Model:         sanitizeSingleLine(modelLabel, pluginapi.MaxViewShortTextRunes),
		AspectRatio:   sanitizeSingleLine(rec.AspectRatio, pluginapi.MaxViewShortTextRunes),
		SessionID:     sanitizeOpaqueRef(rec.SessionID),
		SessionTitle:  sanitizeSingleLine(rec.SessionTitle, pluginapi.MaxViewShortTextRunes),
		CreatedAtUnix: createdUnix,
		BatchIndex:    batchIndex,
		Kind:          entry.Kind,
		FamilySize:    familySize,
		ParentIDs:     parentIDs,
		ChildIDs:      childIDs,
		Actions:       buildGalleryActions(txt, hasSession),
	}
}

func collectRelatedItemIDs(mediaKeys []string, idx GalleryIndex) []string {
	if len(mediaKeys) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(mediaKeys), maxLineageRefsPerItem))
	seen := make(map[string]bool, len(mediaKeys))
	for _, k := range mediaKeys {
		entry, ok := idx.ByMedia[k]
		if !ok {
			continue
		}
		itemID := galleryItemID(entry.Record, k)
		if itemID == "" || seen[itemID] {
			continue
		}
		seen[itemID] = true
		out = append(out, itemID)
		if len(out) >= maxLineageRefsPerItem {
			break
		}
	}
	return out
}

func buildLineageEdges(
	orderedNodes []FamilyNode,
	includedIDs map[string]string,
	idx GalleryIndex,
) []pluginapi.MediaGalleryLineageEdge {
	var edges []pluginapi.MediaGalleryLineageEdge
	seen := make(map[string]bool)
	for _, node := range orderedNodes {
		childID, ok := includedIDs[node.ID]
		if !ok {
			continue
		}
		childEntry := idx.ByMedia[node.ID]
		for _, parentKey := range idx.Nodes[node.ID].Parents {
			parentID, parentOK := includedIDs[parentKey]
			if !parentOK || parentID == childID {
				continue
			}
			edgeKey := parentID + "->" + childID
			if seen[edgeKey] {
				continue
			}
			seen[edgeKey] = true
			rel := "edit"
			if childEntry.IsGiven() && mediaKeysEquivalent(normalizeMediaName(childEntry.Record.FromMedia), parentKey) {
				rel = "annotation"
			}
			edges = append(edges, pluginapi.MediaGalleryLineageEdge{
				ParentID: parentID,
				ChildID:  childID,
				Relation: rel,
			})
			if len(edges) >= maxGalleryEdges {
				return edges
			}
		}
	}
	return edges
}

func clampFamilyWindow(order []FamilyNode, currentKey string, limit int) []FamilyNode {
	if len(order) <= limit {
		return order
	}
	pos := 0
	for i, n := range order {
		if n.ID == currentKey {
			pos = i
			break
		}
	}
	start := max(0, pos-limit/2)
	end := start + limit
	if end > len(order) {
		end = len(order)
		start = max(0, end-limit)
	}
	return order[start:end]
}

func findGalleryEntry(idx GalleryIndex, itemID string) (string, GalleryEntry, bool) {
	q := strings.TrimSpace(itemID)
	if q == "" {
		return "", GalleryEntry{}, false
	}
	if entry, ok := idx.ByMedia[q]; ok {
		return q, entry, true
	}
	for k, entry := range idx.ByMedia {
		if galleryItemID(entry.Record, k) == q || strings.TrimSpace(entry.Record.ID) == q || RecordMediaRef(entry.Record) == q {
			return k, entry, true
		}
	}
	return "", GalleryEntry{}, false
}

func resolveOpenSessionID(entry GalleryEntry, idx GalleryIndex) string {
	if sid := sanitizeOpaqueRef(entry.Record.SessionID); sid != "" {
		return sid
	}
	if drawn, ok := DrawingFor(entry, idx); ok {
		return sanitizeOpaqueRef(drawn.Record.SessionID)
	}
	return ""
}

func galleryItemID(rec Record, mediaKey string) string {
	if id := sanitizeOpaqueRef(rec.ID); id != "" {
		return id
	}
	if id := sanitizeOpaqueRef(mediaKey); id != "" {
		return id
	}
	sum := sha256.Sum256([]byte(mediaKey + ":" + rec.MediaPath))
	return "img-" + hex.EncodeToString(sum[:8])
}

func sanitizeOpaqueRef(raw string) string {
	s := sanitizeSingleLine(raw, 128)
	if s == "" || len(s) > 128 {
		return ""
	}
	return s
}
