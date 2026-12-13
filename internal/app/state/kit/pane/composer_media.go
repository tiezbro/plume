// composer_media.go 定义输入框媒体位图 LRU 缓存、Markdown 图片异步缓存与模型菜单目录视图模型。
package pane

import (
	"container/list"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

// MediaBitmapEntry 保存 LRU 媒体位图缓存中的单个键值条目及其估算 RGBA 像素字节占用。
type MediaBitmapEntry struct {
	Key   string
	Bmp   *ui.Bitmap
	Bytes int64
}

// MediaBitmapCache 以张数 + 像素字节双重预算 LRU 缓存已解码的会话图片，并记录异步加载/生成中与失败项。
type MediaBitmapCache struct {
	Order       *list.List
	Entries     map[string]*list.Element
	TotalBytes  int64
	Loading     map[string]bool
	Generating  map[string]bool
	Failed      map[string]bool
	Version     *ui.Signal[uint64]
	KeyVersions map[string]*ui.Signal[uint64]
}

// Init 惰性初始化位图缓存内部容器。
func (c *MediaBitmapCache) Init() {
	if c.Order == nil {
		c.Order = list.New()
	}
	if c.Entries == nil {
		c.Entries = map[string]*list.Element{}
	}
	if c.Loading == nil {
		c.Loading = map[string]bool{}
	}
	if c.Generating == nil {
		c.Generating = map[string]bool{}
	}
	if c.Failed == nil {
		c.Failed = map[string]bool{}
	}
	if c.KeyVersions == nil {
		c.KeyVersions = map[string]*ui.Signal[uint64]{}
	}
}

// EnsureVersion 惰性返回媒体位图局部变更版本号信号，供缩略图格局部响应而不轰炸全局 DomainOverlays。
func (c *MediaBitmapCache) EnsureVersion() *ui.Signal[uint64] {
	if c.Version == nil {
		c.Version = ui.NewSignal[uint64](0)
	}
	return c.Version
}

// EnsureKeyVersion 返回单张图片专属的细粒度就绪版本号信号，消除多图场景的全局广播重建风暴。
func (c *MediaBitmapCache) EnsureKeyVersion(key string) *ui.Signal[uint64] {
	c.Init()
	sig := c.KeyVersions[key]
	if sig == nil {
		sig = ui.NewSignal[uint64](0)
		c.KeyVersions[key] = sig
	}
	return sig
}

// BumpKey 仅唤醒订阅指定单图键的槽位，不触发同屏其他已就绪图片的重算或重建。
func (c *MediaBitmapCache) BumpKey(key string) {
	if c.KeyVersions == nil || key == "" {
		return
	}
	if sig := c.KeyVersions[key]; sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

// Bump 在主线程递增媒体位图版本号信号，驱动等待中的局部缩略图格就地刷新。
func (c *MediaBitmapCache) Bump() {
	if c.Version != nil {
		c.Version.Set(c.Version.Peek() + 1)
	}
}

func estimateBitmapBytes(bmp *ui.Bitmap) int64 {
	if bmp == nil {
		return 0
	}
	w, h := bmp.Size()
	if w <= 0 || h <= 0 {
		return 64 * 1024
	}
	return int64(w) * int64(h) * 4
}

// Get 查找已缓存位图并刷新其在 LRU 链表中的热度顺序。
func (c *MediaBitmapCache) Get(key string) (*ui.Bitmap, bool) {
	if c.Entries == nil {
		return nil, false
	}
	el, ok := c.Entries[key]
	if !ok {
		return nil, false
	}
	c.Order.MoveToFront(el)
	return el.Value.(*MediaBitmapEntry).Bmp, true
}

// Put 写入或更新已解码位图，并在超出张数或默认 192 MiB 像素预算时按 LRU 淘汰最久未用条目。
func (c *MediaBitmapCache) Put(key string, bmp *ui.Bitmap, limit int) {
	c.PutWithBudget(key, bmp, limit, 192<<20)
}

// PutWithBudget 按张数上限与总 RGBA 字节预算写入并淘汰最久未用位图。
func (c *MediaBitmapCache) PutWithBudget(key string, bmp *ui.Bitmap, maxCount int, maxBytes int64) {
	c.Init()
	delete(c.Loading, key)
	delete(c.Failed, key)
	sizeBytes := estimateBitmapBytes(bmp)
	if el, ok := c.Entries[key]; ok {
		ent := el.Value.(*MediaBitmapEntry)
		c.TotalBytes -= ent.Bytes
		ent.Bmp, ent.Bytes = bmp, sizeBytes
		c.TotalBytes += sizeBytes
		c.Order.MoveToFront(el)
	} else {
		el := c.Order.PushFront(&MediaBitmapEntry{Key: key, Bmp: bmp, Bytes: sizeBytes})
		c.Entries[key] = el
		c.TotalBytes += sizeBytes
	}
	for c.Order.Len() > 1 && ((maxCount > 0 && c.Order.Len() > maxCount) || (maxBytes > 0 && c.TotalBytes > maxBytes)) {
		tail := c.Order.Back()
		if tail == nil {
			break
		}
		ent := tail.Value.(*MediaBitmapEntry)
		c.Order.Remove(tail)
		delete(c.Entries, ent.Key)
		delete(c.KeyVersions, ent.Key)
		c.TotalBytes -= ent.Bytes
	}
	if c.TotalBytes < 0 {
		c.TotalBytes = 0
	}
}

// Len 返回当前已缓存位图数量。
func (c *MediaBitmapCache) Len() int {
	return len(c.Entries)
}

// MarkdownImageEntry 记录单张 Markdown 内嵌图片的异步加载结果与状态。
type MarkdownImageEntry struct {
	Source  ui.ImageSource
	Loading bool
	Failed  bool
}

// MarkdownImageCache 按工作区路径键缓存 Markdown 图片源，避免跨工作区同名图片串用。
type MarkdownImageCache struct {
	Entries map[string]*MarkdownImageEntry
}

// ComposerModel 是输入框模型菜单里的一个可用模型，来自用户配置的供应商或 Magpie 网关。
type ComposerModel struct {
	// Id 是 `<providerID>/<modelID>`（Magpie 为 `magpie/<modelID>`）。
	Id               string
	ProviderID       string
	ModelID          string
	Name             string
	Provider         string
	Window           string // 上下文窗口，旧 Plume formatWindow 的写法
	ContextTokens    int
	Api              llm.APIFormat
	BaseURL          string
	ApiKey           string
	MaxOutputTokens  int
	SupportsThinking bool
	ThinkingOptions  []llm.ThinkingOption
	SupportsImages   bool
	SupportsTools    bool
	Route            string
	ManagedBy        string

	// 以下字段由插件引擎目录显式填充，驱动微内核能力判定与 UI 呈现（宿主直连模型保持零值）。
	AgentID         string
	PluginID        string
	EngineModelMode pluginapi.EngineModelMode
	EngineCaps      pluginapi.EngineCapabilities
	EngineIcon      string
	NativeTools     []string
}

// EngineMeta 返回用于插件协议层纯值引擎能力与绑定判定的只读元数据视图。
func (m ComposerModel) EngineMeta() pluginapi.EngineModelMeta {
	return pluginapi.EngineModelMeta{
		ID:           m.Id,
		ProviderID:   m.ProviderID,
		ModelID:      m.ModelID,
		API:          string(m.Api),
		BaseURL:      m.BaseURL,
		AgentID:      m.AgentID,
		PluginID:     m.PluginID,
		ModelMode:    m.EngineModelMode,
		Capabilities: m.EngineCaps,
		NativeTools:  m.NativeTools,
	}
}

// ModelSearchEntry 保存菜单目录版本内的搜索词与品牌，模型配置本身只提供输入。
type ModelSearchEntry struct {
	Brand       kit.ModelBrand
	LowerName   string
	NormName    string
	NormModelID string
}

// ModelRailPick 对应 Plume ModelRail 的筛选值："all" | "favourites" | modelBrand。
type ModelRailPick string

const (
	RailPickAll        ModelRailPick = "all"
	RailPickFavourites ModelRailPick = "favourites"
)

// ModelGroup 表示模型菜单中按供应商归类的模型下标分组。
type ModelGroup struct {
	Provider     string
	NormProvider string
	Models       []int
}

// ModelMenuCache 缓存只随模型列表变化的派生结果，避免每帧重复跑 11 条品牌正则和重建分组/冲突 map。
type ModelMenuCache struct {
	Search  []ModelSearchEntry
	Valid   bool
	Gen     uint64
	Ptr     *ComposerModel
	Count   int
	FirstID string
	LastID  string

	Groups   []ModelGroup
	Clashes  map[string]bool
	Houses   []kit.ModelBrand
	ByHouse  map[kit.ModelBrand][]ModelGroup
	IndexMap map[string]int
}
