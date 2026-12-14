// store.go 实现基于插件 KV（"image-gallery/index.json"）的线程安全画廊谱系索引持久化与查询，
// 支持一次性旧索引纯数据种子迁移与超大索引透明分片（严守 256 KiB 线协议载荷上限，零直接磁盘 IO）。
package image

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

// Record 描述画廊索引中的单张图片（生成图或参考输入图）及其衍生谱系元数据。
type Record struct {
	ID              string    `json:"id"`
	Kind            string    `json:"kind,omitempty"` // 空串按 "drawn" 兼容旧索引
	SessionID       string    `json:"sessionId"`
	ParentSessionID string    `json:"parentSessionId,omitempty"` // 非空表示子会话生图，画廊主页默认过滤
	SessionTitle    string    `json:"sessionTitle,omitempty"`
	ProjectName     string    `json:"projectName,omitempty"`
	ToolCallID      string    `json:"toolCallId,omitempty"`
	MessageSeq      int       `json:"messageSeq,omitempty"`
	Prompt          string    `json:"prompt"`
	RevisedPrompt   string    `json:"revisedPrompt,omitempty"`
	Model           string    `json:"model"`
	ModelName       string    `json:"modelName,omitempty"`
	AskText         string    `json:"askText,omitempty"`
	Protocol        string    `json:"protocol,omitempty"`
	AspectRatio     string    `json:"aspectRatio,omitempty"`
	Quality         string    `json:"quality,omitempty"`
	Background      string    `json:"background,omitempty"`
	DurationMs      int64     `json:"durationMs,omitempty"`
	BatchIndex      int       `json:"batchIndex,omitempty"`
	BatchCount      int       `json:"batchCount,omitempty"`
	MediaPath       string    `json:"mediaPath"` // media://<sid>/<file> 或兼容旧索引的相对文件名
	MediaType       string    `json:"mediaType"`
	Width           int       `json:"width,omitempty"`
	Height          int       `json:"height,omitempty"`
	ParentImageID   string    `json:"parentImageId,omitempty"` // 改图来源谱系父 ID
	SourceRefs      []string  `json:"sourceRefs,omitempty"`    // 输入来源引用（如 #1 或文件路径）
	SourceMedia     []string  `json:"sourceMedia,omitempty"`   // 来源媒体引用（media:// 或旧文件名）
	FromMedia       string    `json:"fromMedia,omitempty"`     // given 标注副本对应的原图媒体引用
	CreatedAt       time.Time `json:"createdAt"`
}

// IsGiven 返回该记录是否为非生成参考输入图。
func (r Record) IsGiven() bool { return r.Kind == RecordKindGiven }

// IsDrawn 返回该记录是否为生成图（空 Kind 兼容旧索引视为生成图）。
func (r Record) IsDrawn() bool { return isDrawnKind(r.Kind) }

// DayGroup 按本地日期（YYYY-MM-DD）汇总当天的非子会话生成图（时间倒序）。
type DayGroup struct {
	Day     string
	Records []Record
}

// Store 维护插件 KV 键 "image-gallery/index.json" 的线程安全内存索引与持久化同步。
// 锁序固定为 persistMu（串行化 KV 写盘）-> mu（短持保护内存切片），严禁持 mu 发起 RPC。
type Store struct {
	legacySeed []Record

	persistMu      sync.Mutex
	persistedChunk int

	mu         sync.RWMutex
	panelWidth float32
	records    []Record
}

// NewStore 构造画廊谱系索引实例；可选传入纯数据 legacySeed 作为首次空 KV 启动迁移种子。
func NewStore(legacySeed ...Record) *Store {
	seed := cloneRecords(legacySeed)
	return &Store{
		legacySeed: seed,
		records:    cloneRecords(seed),
	}
}

// LoadOrMigrate 从插件 KV 读取画廊索引；仅当 KV 尚无记录且配置了 legacySeed 时执行一次性迁移写盘。
func (s *Store) LoadOrMigrate(ctx context.Context, host *pluginsdk.Host) error {
	if s == nil {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	if host == nil {
		return nil
	}
	raw, found, err := host.Store().Get(ctx, StoreKVKey)
	if err == nil && found && len(bytes.TrimSpace(raw)) > 0 {
		loaded, chunks, decErr := decodeKVIndex(ctx, host, raw)
		if decErr != nil {
			return decErr
		}
		s.mu.Lock()
		s.panelWidth = loaded.PanelWidth
		s.records = cloneRecords(loaded.Records)
		s.mu.Unlock()
		s.persistedChunk = chunks
		return nil
	}

	if len(s.legacySeed) > 0 {
		normalized := normalizeSeedRecords(s.legacySeed)
		s.mu.Lock()
		s.records = normalized
		panelW := s.panelWidth
		s.mu.Unlock()
		if err == nil && !found {
			// 仅在 KV 确认不存在历史键时执行一次性迁移，避免误覆盖用户已持久化的新数据。
			return s.saveSnapshotLocked(ctx, host, panelW, normalized)
		}
		return err
	}

	s.mu.Lock()
	s.panelWidth = 0
	s.records = nil
	s.mu.Unlock()
	s.persistedChunk = 0
	return err
}

// Save 将当前内存索引快照持久化至插件 KV。
func (s *Store) Save(ctx context.Context, host *pluginsdk.Host) error {
	if s == nil || host == nil {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	panelW, snap := s.snapshot()
	return s.saveSnapshotLocked(ctx, host, panelW, snap)
}

// PanelWidth 返回画廊详情抽屉宽度（未设置时返回 0）。
func (s *Store) PanelWidth() float32 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.panelWidth
}

// SetPanelWidth 更新画廊详情抽屉宽度并可选同步至插件 KV（host 为 nil 时仅更新内存）。
// 因为必须保证内存与持久化一致，所以仅在 KV 写盘成功后才提交内存 panelWidth；写盘失败时返回错误并保持原值不变。
func (s *Store) SetPanelWidth(ctx context.Context, host *pluginsdk.Host, w float32) error {
	if s == nil {
		return nil
	}
	if math.IsNaN(float64(w)) || math.IsInf(float64(w), 0) {
		return errors.New("invalid panel width")
	}
	nextW := max(float32(0), w)

	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	if host != nil {
		s.mu.RLock()
		snap := cloneRecords(s.records)
		s.mu.RUnlock()

		if err := s.saveSnapshotLocked(ctx, host, nextW, snap); err != nil {
			return err
		}
	}

	s.mu.Lock()
	s.panelWidth = nextW
	s.mu.Unlock()
	return nil
}

// EnsureGiven 按 MediaPath 幂等写入参考输入图记录到内存并返回最终记录与是否发生变更：
// 若已有同 MediaPath 的 drawn 记录则忽略；若已有 given 记录仅补全空的 FromMedia/AskText。
func (s *Store) EnsureGiven(rec Record) (Record, bool) {
	media := normalizeMediaName(rec.MediaPath)
	if s == nil || media == "" {
		return Record{}, false
	}
	from := normalizeMediaName(rec.FromMedia)
	if mediaKeysEquivalent(from, media) {
		from = ""
	}
	ask := strings.TrimSpace(rec.AskText)

	s.mu.Lock()
	defer s.mu.Unlock()
	givenIdx := -1
	for i, existing := range s.records {
		if !mediaKeysEquivalent(normalizeMediaName(existing.MediaPath), media) {
			continue
		}
		if isDrawnKind(existing.Kind) {
			return cloneRecord(existing), false
		}
		if givenIdx == -1 {
			givenIdx = i
		}
	}
	if givenIdx >= 0 {
		dst := &s.records[givenIdx]
		changed := false
		if dst.FromMedia == "" && from != "" {
			dst.FromMedia = from
			changed = true
		}
		if dst.AskText == "" && ask != "" {
			dst.AskText = ask
			changed = true
		}
		if dst.Width == 0 && rec.Width > 0 {
			dst.Width = rec.Width
			changed = true
		}
		if dst.Height == 0 && rec.Height > 0 {
			dst.Height = rec.Height
			changed = true
		}
		if dst.MediaType == "" && strings.TrimSpace(rec.MediaType) != "" {
			dst.MediaType = strings.TrimSpace(rec.MediaType)
			changed = true
		}
		return cloneRecord(*dst), changed
	}
	cp := cloneRecord(rec)
	cp.Kind = RecordKindGiven
	cp.MediaPath = media
	cp.FromMedia = from
	cp.AskText = ask
	if strings.TrimSpace(cp.ID) == "" {
		cp.ID = newImageRecordID()
	}
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now()
	}
	s.records = append(s.records, cp)
	return cloneRecord(cp), true
}

// EnsureGivenAndSave 串行执行 EnsureGiven 并在发生变更时原子写入插件 KV。
func (s *Store) EnsureGivenAndSave(ctx context.Context, host *pluginsdk.Host, rec Record) (Record, bool, error) {
	if s == nil {
		return Record{}, false, nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	saved, changed := s.EnsureGiven(rec)
	if !changed || host == nil {
		return saved, changed, nil
	}
	panelW, snap := s.snapshot()
	if err := s.saveSnapshotLocked(ctx, host, panelW, snap); err != nil {
		return saved, changed, err
	}
	return saved, true, nil
}

// Add 追加一条或多条记录到内存索引并返回规范化后的副本。
func (s *Store) Add(recs ...Record) []Record {
	if s == nil || len(recs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	added := make([]Record, 0, len(recs))
	for _, r := range recs {
		cp := normalizeRecordForAdd(r)
		s.records = append(s.records, cp)
		added = append(added, cloneRecord(cp))
	}
	return added
}

// AddAndSave 串行追加一条或多条记录并同步写入插件 KV。
func (s *Store) AddAndSave(ctx context.Context, host *pluginsdk.Host, recs ...Record) ([]Record, error) {
	if s == nil || len(recs) == 0 {
		return nil, nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	added := s.Add(recs...)
	if host == nil {
		return added, nil
	}
	panelW, snap := s.snapshot()
	if err := s.saveSnapshotLocked(ctx, host, panelW, snap); err != nil {
		return added, err
	}
	return added, nil
}

// Get 按 ID 查找单条记录。
func (s *Store) Get(id string) (Record, bool) {
	if s == nil || strings.TrimSpace(id) == "" {
		return Record{}, false
	}
	target := strings.TrimSpace(id)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.records {
		if r.ID == target {
			return cloneRecord(r), true
		}
	}
	return Record{}, false
}

// FindByMediaPath 按媒体引用或文件名查找最近一次生成记录（用于 #N 关联衍生谱系）。
func (s *Store) FindByMediaPath(sessionID, mediaPath string) (Record, bool) {
	if s == nil || strings.TrimSpace(mediaPath) == "" {
		return Record{}, false
	}
	target := normalizeMediaName(mediaPath)
	if target == "" {
		return Record{}, false
	}
	sid := strings.TrimSpace(sessionID)

	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := len(s.records) - 1; i >= 0; i-- {
		r := s.records[i]
		if !isDrawnKind(r.Kind) || (sid != "" && r.SessionID != sid) {
			continue
		}
		if normalizeMediaName(r.MediaPath) == target {
			return cloneRecord(r), true
		}
	}
	// 次优兜底：兼容一侧带 media://、另一侧为旧文件名的混用场景。
	targetBase := MediaFilename(target)
	if targetBase == "" {
		return Record{}, false
	}
	for i := len(s.records) - 1; i >= 0; i-- {
		r := s.records[i]
		if !isDrawnKind(r.Kind) || (sid != "" && r.SessionID != sid) {
			continue
		}
		if MediaFilename(r.MediaPath) == targetBase {
			return cloneRecord(r), true
		}
	}
	return Record{}, false
}

// SessionRecords 按时间升序返回指定会话内由 image_generate 生成的全部图片记录。
func (s *Store) SessionRecords(sessionID string) []Record {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Record
	for _, r := range s.records {
		if r.SessionID == sid && isDrawnKind(r.Kind) {
			out = append(out, cloneRecord(r))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].BatchIndex < out[j].BatchIndex
	})
	return out
}

// ListTopLevelRecords 返回全部非子会话记录（包含 drawn 与 given）的副本，供 IndexRecords 构建画廊视图。
func (s *Store) ListTopLevelRecords() []Record {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Record, 0, len(s.records))
	for _, r := range s.records {
		if strings.TrimSpace(r.ParentSessionID) == "" {
			out = append(out, cloneRecord(r))
		}
	}
	return out
}

// ListTopLevelByDay 汇总全部非子会话（ParentSessionID == ""）生图记录，按查询词过滤并按天倒序分组。
func (s *Store) ListTopLevelByDay(query string) []DayGroup {
	if s == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	s.mu.RLock()
	filtered := make([]Record, 0, len(s.records))
	for _, r := range s.records {
		if strings.TrimSpace(r.ParentSessionID) != "" || !isDrawnKind(r.Kind) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(r.Prompt+" "+r.Model+" "+r.SessionTitle), q) {
			continue
		}
		filtered = append(filtered, cloneRecord(r))
	}
	s.mu.RUnlock()
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].CreatedAt.After(filtered[j].CreatedAt) })

	var groups []DayGroup
	byDay := map[string]int{}
	for _, r := range filtered {
		day := r.CreatedAt.Local().Format("2006-01-02")
		idx, ok := byDay[day]
		if !ok {
			idx = len(groups)
			byDay[day] = idx
			groups = append(groups, DayGroup{Day: day})
		}
		groups[idx].Records = append(groups[idx].Records, r)
	}
	return groups
}

// Lineage 返回目标作品的祖先链路（从最远父图到直接父图）与直接衍生子作品列表。
func (s *Store) Lineage(id string) (ancestors []Record, children []Record) {
	if s == nil || strings.TrimSpace(id) == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	byID := make(map[string]Record, len(s.records))
	for _, r := range s.records {
		byID[r.ID] = r
		if r.ParentImageID == id {
			children = append(children, cloneRecord(r))
		}
	}
	seen := map[string]bool{id: true}
	for cur, ok := byID[id]; ok && cur.ParentImageID != "" && !seen[cur.ParentImageID]; {
		seen[cur.ParentImageID] = true
		parent, exists := byID[cur.ParentImageID]
		if !exists {
			break
		}
		ancestors = append(ancestors, cloneRecord(parent))
		cur = parent
	}
	for i, j := 0, len(ancestors)-1; i < j; i, j = i+1, j-1 {
		ancestors[i], ancestors[j] = ancestors[j], ancestors[i]
	}
	sort.SliceStable(children, func(i, j int) bool { return children[i].CreatedAt.After(children[j].CreatedAt) })
	return ancestors, children
}

// DeleteBySession 从内存中移除指定会话关联的画廊索引条目，返回删除条数。
func (s *Store) DeleteBySession(sessionID string) int {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return 0
	}
	sid := strings.TrimSpace(sessionID)
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]Record, 0, len(s.records))
	for _, r := range s.records {
		if r.SessionID != sid {
			kept = append(kept, r)
		}
	}
	removed := len(s.records) - len(kept)
	if removed == 0 {
		return 0
	}
	s.records = kept
	return removed
}

// DeleteBySessionAndSave 串行移除指定会话关联的画廊记录并在有删除时同步插件 KV。
func (s *Store) DeleteBySessionAndSave(ctx context.Context, host *pluginsdk.Host, sessionID string) (int, error) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return 0, nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	removed := s.DeleteBySession(sessionID)
	if removed == 0 || host == nil {
		return removed, nil
	}
	panelW, snap := s.snapshot()
	if err := s.saveSnapshotLocked(ctx, host, panelW, snap); err != nil {
		return removed, err
	}
	return removed, nil
}

func (s *Store) snapshot() (float32, []Record) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.panelWidth, cloneRecords(s.records)
}

func normalizeRecordForAdd(r Record) Record {
	cp := cloneRecord(r)
	if strings.TrimSpace(cp.ID) == "" {
		cp.ID = newImageRecordID()
	}
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now()
	}
	return cp
}

func normalizeSeedRecords(seed []Record) []Record {
	out := make([]Record, 0, len(seed))
	for _, r := range seed {
		out = append(out, normalizeRecordForAdd(r))
	}
	return out
}

func cloneRecords(src []Record) []Record {
	if len(src) == 0 {
		return nil
	}
	out := make([]Record, len(src))
	for i, r := range src {
		out[i] = cloneRecord(r)
	}
	return out
}

func newImageRecordID() string {
	var b [8]byte
	// crypto/rand 读取失败仅在系统熵源异常时发生，Go 1.22 下标准库保证可安全调用。
	_, _ = rand.Read(b[:])
	return "img-" + hex.EncodeToString(b[:])
}

// ParseLegacyGallerySeed 解析旧版 `<DataDir>/image-gallery/index.json` 纯字节，兼容对象包裹与裸数组两种格式。
func ParseLegacyGallerySeed(raw []byte) []Record {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var wrapped struct {
		Records []Record `json:"records"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Records) > 0 {
		return wrapped.Records
	}
	var direct []Record
	if json.Unmarshal(raw, &direct) == nil && len(direct) > 0 {
		return direct
	}
	return nil
}
