// ui_batch.go 实现纯 Go 插件 UI 文档按帧（最高 60Hz）合批投递、每插件数量与总字节预算控制及不可变快照发布。
package uibatch

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	// MaxDocsPerPlugin 是每个插件最多保留的并发可见 UI 文档数。
	MaxDocsPerPlugin = 8
	// MaxTotalPendingUIBytes 是所有待投递与缓存 UI 文档的字节总量上限（1 MiB）。
	MaxTotalPendingUIBytes = 1024 * 1024
	// DefaultUIFrameInterval 是最高 60Hz 的最小派送节拍（16⅔ ms）。
	DefaultUIFrameInterval = time.Second / 60
)

// PublishedDocument 是按帧合批后投递给原生 UI 层的不可变文档快照。
type PublishedDocument struct {
	PluginID    string
	DisplayName string
	Generation  string
	SurfaceID   string
	SlotID      string
	SessionID   string
	Revision    uint64
	Document    uischema.Document
}

// UIBatchStats 汇报合批器累计投递、丢弃与当前容量占用。
type UIBatchStats struct {
	Deliveries   uint64
	Dropped      uint64
	ActiveDocs   int
	PendingBytes int
}

// UIBatchConfig 配置纯 Go 按帧合批器。
type UIBatchConfig struct {
	Deliver     func(fn func())
	OnSnapshot  func(docs []PublishedDocument)
	Clock       Clock
	MinInterval time.Duration
}

type docKey struct {
	pluginID   string
	generation string
	surfaceID  string
	sessionID  string
	docID      string
}

type storedDoc struct {
	pub  PublishedDocument
	size int
}

type clearedDoc struct {
	revision uint64
	size     int
}

// UIBatch 在后台以最高 60Hz 节拍和每窗口单 pending ticket 合并多路 ui.publish 推送，
// 空闲时不维持任何常驻 timer，进程退出/换代或窗口关闭时立即废弃旧快照。
type UIBatch struct {
	deliver     func(fn func())
	onSnapshot  func(docs []PublishedDocument)
	clock       Clock
	minInterval time.Duration

	mu             sync.Mutex
	closed         bool
	docs           map[docKey]storedDoc
	clearedDocs    map[docKey]clearedDoc
	perPluginCount map[string]int
	revokedGen     map[string]map[string]struct{} // pluginID -> invalidated generations
	totalBytes     int
	dirty          bool
	ticketPending  bool
	lastDelivery   time.Time
	scheduledTimer Stoppable
	deliveries     uint64
	dropped        uint64
}

// NewUIBatch 构造按帧 UI 合批器。
func NewUIBatch(cfg UIBatchConfig) *UIBatch {
	clk := cfg.Clock
	if clk == nil {
		clk = RealClock{}
	}
	interval := cfg.MinInterval
	if interval <= 0 {
		interval = DefaultUIFrameInterval
	}
	deliver := cfg.Deliver
	if deliver == nil {
		deliver = func(fn func()) { fn() }
	}
	return &UIBatch{
		deliver:        deliver,
		onSnapshot:     cfg.OnSnapshot,
		clock:          clk,
		minInterval:    interval,
		docs:           make(map[docKey]storedDoc),
		clearedDocs:    make(map[docKey]clearedDoc),
		perPluginCount: make(map[string]int),
		revokedGen:     make(map[string]map[string]struct{}),
	}
}

// Publish 合并或插入一条全局作用域的经验证 UI 文档。
// 遵循 (pluginID, generation, surfaceID, sessionID, docID) 严格递增 revision、每插件 <=8 文档、总字节 <=1 MiB 约束；
// 满载时优先允许更新已有同键，新键超限直接丢弃计数且绝不阻塞。
func (b *UIBatch) Publish(pluginID, displayName, generation string, revision uint64, doc uischema.Document, rawBytes int) bool {
	return b.PublishForSession(pluginID, displayName, generation, doc.ID, "", "", revision, doc, rawBytes)
}

// InvalidatePlugin 立即作废指定插件（或特定代际）的快照与清空水位记录，阻止旧代迟到包复活界面并回收配额预算。
func (b *UIBatch) InvalidatePlugin(pluginID, generation string) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	if generation != "" {
		if b.revokedGen[pluginID] == nil {
			b.revokedGen[pluginID] = make(map[string]struct{})
		}
		if len(b.revokedGen[pluginID]) >= 64 {
			clear(b.revokedGen[pluginID])
		}
		b.revokedGen[pluginID][generation] = struct{}{}
	}
	removed := false
	for k, v := range b.docs {
		if k.pluginID == pluginID && (generation == "" || k.generation == generation) {
			delete(b.docs, k)
			b.totalBytes -= v.size
			b.perPluginCount[pluginID]--
			if b.perPluginCount[pluginID] <= 0 {
				delete(b.perPluginCount, pluginID)
			}
			removed = true
		}
	}
	for k, c := range b.clearedDocs {
		if k.pluginID == pluginID && (generation == "" || k.generation == generation) {
			delete(b.clearedDocs, k)
			b.totalBytes -= c.size
			b.perPluginCount[pluginID]--
			if b.perPluginCount[pluginID] <= 0 {
				delete(b.perPluginCount, pluginID)
			}
		}
	}
	if b.totalBytes < 0 {
		b.totalBytes = 0
	}
	var dispatchNow bool
	if removed {
		b.dirty = true
		dispatchNow = b.scheduleLocked()
	}
	b.mu.Unlock()

	if dispatchNow {
		b.deliver(b.flush)
	}
}

// Close 废弃全部待投递状态与未触发 timer，之后所有回调与迟到推送均为 no-op。
func (b *UIBatch) Close() {
	b.mu.Lock()
	b.closed = true
	if b.scheduledTimer != nil {
		b.scheduledTimer.Stop()
		b.scheduledTimer = nil
	}
	b.docs = make(map[docKey]storedDoc)
	b.clearedDocs = make(map[docKey]clearedDoc)
	b.perPluginCount = make(map[string]int)
	b.revokedGen = make(map[string]map[string]struct{})
	b.totalBytes = 0
	b.dirty = false
	b.ticketPending = false
	b.mu.Unlock()
}

// Lookup 按 (pluginID, generation, surfaceID, sessionID, docID) 五元精确键返回指定文档快照副本，
// 供宿主在 UI 点击回传时严格核对来源表面、会话与运行实例代际，阻止跨表面/跨会话/旧代串投。
func (b *UIBatch) Lookup(pluginID, generation, surfaceID, sessionID, docID string) (PublishedDocument, bool) {
	if pluginID == "" || generation == "" || docID == "" {
		return PublishedDocument{}, false
	}
	k := docKey{
		pluginID:   pluginID,
		generation: generation,
		surfaceID:  strings.TrimSpace(surfaceID),
		sessionID:  strings.TrimSpace(sessionID),
		docID:      docID,
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return PublishedDocument{}, false
	}
	v, ok := b.docs[k]
	if !ok {
		return PublishedDocument{}, false
	}
	out := v.pub
	out.Document = out.Document.Clone()
	return out, true
}

// Snapshot 返回当前所有已验证文档的不可变有序副本。
func (b *UIBatch) Snapshot() []PublishedDocument {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buildSnapshotLocked()
}

// Stats 返回合批器当前计数快照。
func (b *UIBatch) Stats() UIBatchStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return UIBatchStats{
		Deliveries:   b.deliveries,
		Dropped:      b.dropped,
		ActiveDocs:   len(b.docs),
		PendingBytes: b.totalBytes,
	}
}

func (b *UIBatch) recordDrop() {
	b.mu.Lock()
	b.dropped++
	b.mu.Unlock()
}

// scheduleLocked 要求调用方已持锁。返回值 true 表示调用方解锁后需立即调用 b.deliver(b.flush)。
func (b *UIBatch) scheduleLocked() bool {
	if b.closed || !b.dirty || b.ticketPending {
		return false
	}
	now := b.clock.Now()
	elapsed := now.Sub(b.lastDelivery)
	// 若系统时钟回拨（elapsed < 0），立刻派发而不算出超大 wait 造成合批器假死。
	if b.lastDelivery.IsZero() || elapsed < 0 || elapsed >= b.minInterval {
		b.ticketPending = true
		return true
	}
	wait := b.minInterval - elapsed
	b.ticketPending = true
	b.scheduledTimer = b.clock.AfterFunc(wait, func() {
		b.mu.Lock()
		b.scheduledTimer = nil
		if b.closed {
			b.ticketPending = false
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
		b.deliver(b.flush)
	})
	return false
}

// flush 在主线程（Window.Update 回调）运行：取本批快照、交付 UI，再释放 ticket 并按脏位决定是否安排下一拍。
func (b *UIBatch) flush() {
	b.mu.Lock()
	if b.closed {
		b.ticketPending = false
		b.mu.Unlock()
		return
	}
	snapshot := b.buildSnapshotLocked()
	b.dirty = false
	b.lastDelivery = b.clock.Now()
	b.deliveries++
	onSnap := b.onSnapshot
	b.mu.Unlock()

	// 先由 UI 消费本批快照，期间 ticketPending 仍保持 true（慢/隐藏窗口绝不积压多个回调）。
	if onSnap != nil {
		onSnap(snapshot)
	}

	b.mu.Lock()
	b.ticketPending = false
	dispatchNext := false
	if !b.closed && b.dirty {
		dispatchNext = b.scheduleLocked()
	}
	b.mu.Unlock()

	if dispatchNext {
		b.deliver(b.flush)
	}
}

func (b *UIBatch) buildSnapshotLocked() []PublishedDocument {
	if len(b.docs) == 0 {
		return nil
	}
	out := make([]PublishedDocument, 0, len(b.docs))
	for _, v := range b.docs {
		pub := v.pub
		pub.Document = pub.Document.Clone()
		out = append(out, pub)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PluginID != out[j].PluginID {
			return out[i].PluginID < out[j].PluginID
		}
		if out[i].SessionID != out[j].SessionID {
			return out[i].SessionID < out[j].SessionID
		}
		if out[i].SurfaceID != out[j].SurfaceID {
			return out[i].SurfaceID < out[j].SurfaceID
		}
		if out[i].Document.ID != out[j].Document.ID {
			return out[i].Document.ID < out[j].Document.ID
		}
		if out[i].Generation != out[j].Generation {
			return out[i].Generation < out[j].Generation
		}
		return out[i].Revision < out[j].Revision
	})
	return out
}
