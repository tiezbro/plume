// engines_catalog_cache.go 实现 <DataDir>/plugin-data/_engine-catalog-cache.json 原子磁盘缓存。
// 以 (pluginID, version, manifestSHA256, cliBinaryStatDigest) 作为失效指纹，严禁将空模型列表或报错写入正缓存。
package extproviders

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/infra/storage/atomicfile"
)

const (
	engineCatalogCacheSchemaVersion = 1
	engineCatalogCacheDirName       = "plugin-data"
	engineCatalogCacheFileName      = "_engine-catalog-cache.json"
	engineCatalogCacheMaxBytes      = 4 * 1024 * 1024

	// engineCatalogNoBinaryDigest 标识未声明 process.stdio 二进制指纹的直跑引擎插件。
	engineCatalogNoBinaryDigest = "none"
	// defaultNoBinaryCacheTTL 限制无二进制指纹插件磁盘缓存的最长有效时长，防止宿主机 CLI 变更后永久陈旧。
	defaultNoBinaryCacheTTL = 5 * time.Minute
)

type engineCatalogFingerprint struct {
	PluginID            string
	Version             string
	ManifestSHA256      string
	CLIBinaryStatDigest string
}

type engineCatalogDiskFile struct {
	SchemaVersion int                                `json:"schemaVersion"`
	Entries       map[string]engineCatalogCacheEntry `json:"entries"`
}

type engineCatalogCacheEntry struct {
	PluginID            string                                    `json:"pluginId"`
	Version             string                                    `json:"version"`
	ManifestSHA256      string                                    `json:"manifestSha256"`
	CLIBinaryStatDigest string                                    `json:"cliBinaryStatDigest"`
	UpdatedAtUnix       int64                                     `json:"updatedAtUnix"`
	ModelsByEngine      map[string][]pluginapi.EngineModel        `json:"modelsByEngine"`
	CommandsByEngine    map[string][]pluginapi.EngineSlashCommand `json:"commandsByEngine,omitempty"`
}

func (e engineCatalogCacheEntry) matchesFingerprint(fp engineCatalogFingerprint) bool {
	return e.PluginID == fp.PluginID &&
		e.Version == fp.Version &&
		e.ManifestSHA256 == fp.ManifestSHA256 &&
		e.CLIBinaryStatDigest == fp.CLIBinaryStatDigest
}

func (e engineCatalogCacheEntry) totalModelCount() int {
	total := 0
	for _, list := range e.ModelsByEngine {
		for _, m := range list {
			if strings.TrimSpace(m.ModelID) != "" {
				total++
			}
		}
	}
	return total
}

type catalogDiskStore struct {
	mu            sync.Mutex
	dataDir       string
	nowFn         func() time.Time
	noBinTTL      time.Duration
	rev           atomic.Uint64
	cachedPath    string
	cachedModUnix int64
	cachedSize    int64
	cachedValid   bool
	cachedDoc     engineCatalogDiskFile
}

func (s *catalogDiskStore) revision() uint64 {
	if s == nil {
		return 0
	}
	return s.rev.Load()
}

func newCatalogDiskStore(dataDir string) *catalogDiskStore {
	return &catalogDiskStore{
		dataDir:  strings.TrimSpace(dataDir),
		nowFn:    time.Now,
		noBinTTL: defaultNoBinaryCacheTTL,
	}
}

func (s *catalogDiskStore) nowLocked() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func (s *catalogDiskStore) isNoBinaryEntryExpiredLocked(entry engineCatalogCacheEntry) bool {
	if entry.UpdatedAtUnix <= 0 {
		return true
	}
	ttl := s.noBinTTL
	if ttl <= 0 {
		ttl = defaultNoBinaryCacheTTL
	}
	now := s.nowLocked()
	updatedAt := time.Unix(entry.UpdatedAtUnix, 0)
	// 因为无二进制指纹的直跑插件无法靠本地 stat 感知宿主机 CLI 变更，
	// 所以命中时间窗超限或时钟回拨时一律按过期处理，交由单飞探测刷新目录。
	if now.Before(updatedAt) {
		return true
	}
	return now.Sub(updatedAt) >= ttl
}

func (s *catalogDiskStore) SetDataDir(dataDir string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.dataDir = strings.TrimSpace(dataDir)
	s.cachedValid = false
	s.cachedDoc = engineCatalogDiskFile{}
	s.rev.Add(1)
	s.mu.Unlock()
}

func (s *catalogDiskStore) cachePathLocked() string {
	if s == nil || s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, engineCatalogCacheDirName, engineCatalogCacheFileName)
}

// EngineCatalogCachePath 返回指定数据目录下外部引擎模型目录磁盘缓存文件的绝对路径。
func EngineCatalogCachePath(dataDir string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, engineCatalogCacheDirName, engineCatalogCacheFileName)
}

// Load 读取并校对指定插件的磁盘缓存；文件损坏、版本不匹配、指纹失效或模型为空均安全丢弃返回未命中。
func (s *catalogDiskStore) Load(fp engineCatalogFingerprint) (engineCatalogCacheEntry, bool) {
	if s == nil || strings.TrimSpace(fp.PluginID) == "" {
		return engineCatalogCacheEntry{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.cachePathLocked()
	if path == "" {
		return engineCatalogCacheEntry{}, false
	}
	doc, ok := s.readFileLocked(path)
	if !ok {
		return engineCatalogCacheEntry{}, false
	}
	entry, exists := doc.Entries[fp.PluginID]
	if !exists || !entry.matchesFingerprint(fp) || entry.totalModelCount() == 0 {
		return engineCatalogCacheEntry{}, false
	}
	if fp.CLIBinaryStatDigest == engineCatalogNoBinaryDigest && s.isNoBinaryEntryExpiredLocked(entry) {
		return engineCatalogCacheEntry{}, false
	}
	return cloneCatalogCacheEntry(entry), true
}

// Save 原子写入插件的非空正缓存条目；若模型总数为 0 则严格拒写正缓存并清理旧条目。
func (s *catalogDiskStore) Save(
	fp engineCatalogFingerprint,
	modelsByEngine map[string][]pluginapi.EngineModel,
	commandsByEngine map[string][]pluginapi.EngineSlashCommand,
) error {
	if s == nil || strings.TrimSpace(fp.PluginID) == "" {
		return nil
	}
	cleanModels := cloneModelsMap(modelsByEngine)
	cleanCmds := cloneCommandsMap(commandsByEngine)
	entry := engineCatalogCacheEntry{
		PluginID:            fp.PluginID,
		Version:             fp.Version,
		ManifestSHA256:      fp.ManifestSHA256,
		CLIBinaryStatDigest: fp.CLIBinaryStatDigest,
		ModelsByEngine:      cleanModels,
		CommandsByEngine:    cleanCmds,
	}
	// 硬约束：空模型列表严禁写入正缓存。
	if entry.totalModelCount() == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	entry.UpdatedAtUnix = s.nowLocked().Unix()
	path := s.cachePathLocked()
	if path == "" {
		return nil
	}
	doc, _ := s.readFileLocked(path)
	nextEntries := maps.Clone(doc.Entries)
	if nextEntries == nil {
		nextEntries = make(map[string]engineCatalogCacheEntry)
	}
	nextEntries[fp.PluginID] = entry
	nextDoc := engineCatalogDiskFile{
		SchemaVersion: engineCatalogCacheSchemaVersion,
		Entries:       nextEntries,
	}
	s.cachedValid = false
	err := s.writeFileAtomicLocked(path, nextDoc)
	if err == nil {
		s.rev.Add(1)
	}
	return err
}

// DeletePlugin 从磁盘缓存中移除指定插件条目（在插件注销、收到变更通知或强刷返回空目录时调用）。
func (s *catalogDiskStore) DeletePlugin(pluginID string) {
	pid := strings.TrimSpace(pluginID)
	if s == nil || pid == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.cachePathLocked()
	if path == "" {
		return
	}
	doc, ok := s.readFileLocked(path)
	if !ok || doc.Entries == nil {
		return
	}
	if _, exists := doc.Entries[pid]; !exists {
		return
	}
	nextEntries := maps.Clone(doc.Entries)
	delete(nextEntries, pid)
	s.cachedValid = false
	_ = s.writeFileAtomicLocked(path, engineCatalogDiskFile{
		SchemaVersion: doc.SchemaVersion,
		Entries:       nextEntries,
	}) // 缓存删除失败不阻断内存态失效，后续写入会覆盖重建
	s.rev.Add(1)
}

// DeleteAll 清空磁盘缓存文件（在全量刷新时调用）。
func (s *catalogDiskStore) DeleteAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.cachePathLocked()
	if path == "" {
		return
	}
	s.cachedValid = false
	s.cachedDoc = engineCatalogDiskFile{}
	_ = os.Remove(path) // 缺失或已清理均视为成功
	s.rev.Add(1)
}

func (s *catalogDiskStore) readFileLocked(path string) (engineCatalogDiskFile, bool) {
	info, err := os.Stat(path)
	if err != nil {
		s.cachedValid = false
		s.cachedDoc = engineCatalogDiskFile{}
		return engineCatalogDiskFile{}, false
	}
	if info.IsDir() || info.Size() <= 0 || info.Size() > engineCatalogCacheMaxBytes {
		s.cachedValid = false
		s.cachedDoc = engineCatalogDiskFile{}
		_ = os.Remove(path) // 损坏或超限缓存安全丢弃以便重建
		return engineCatalogDiskFile{}, false
	}
	modUnix := info.ModTime().UnixNano()
	size := info.Size()
	// 文件路径、mtime 与字节长度未变时直接复用内存解析结果，避免每次查询都重新 ReadFile + json.Unmarshal。
	if s.cachedValid && s.cachedPath == path && s.cachedModUnix == modUnix && s.cachedSize == size {
		return s.cachedDoc, true
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		s.cachedValid = false
		s.cachedDoc = engineCatalogDiskFile{}
		return engineCatalogDiskFile{}, false
	}
	var doc engineCatalogDiskFile
	if err := json.Unmarshal(raw, &doc); err != nil || doc.SchemaVersion != engineCatalogCacheSchemaVersion || doc.Entries == nil {
		s.cachedValid = false
		s.cachedDoc = engineCatalogDiskFile{}
		_ = os.Remove(path) // 读损坏安全丢弃重建
		return engineCatalogDiskFile{}, false
	}
	s.cachedPath = path
	s.cachedModUnix = modUnix
	s.cachedSize = size
	s.cachedDoc = doc
	s.cachedValid = true
	return doc, true
}

func (s *catalogDiskStore) writeFileAtomicLocked(path string, doc engineCatalogDiskFile) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return atomicfile.WritePrivate(path, raw)
}

func cloneCatalogCacheEntry(in engineCatalogCacheEntry) engineCatalogCacheEntry {
	out := in
	out.ModelsByEngine = cloneModelsMap(in.ModelsByEngine)
	out.CommandsByEngine = cloneCommandsMap(in.CommandsByEngine)
	return out
}

func cloneModelsMap(in map[string][]pluginapi.EngineModel) map[string][]pluginapi.EngineModel {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]pluginapi.EngineModel, len(in))
	for eid, list := range in {
		if len(list) == 0 {
			continue
		}
		cp := make([]pluginapi.EngineModel, len(list))
		for i, m := range list {
			m.ThinkingOptions = slices.Clone(m.ThinkingOptions)
			cp[i] = m
		}
		out[eid] = cp
	}
	return out
}

func cloneCommandsMap(in map[string][]pluginapi.EngineSlashCommand) map[string][]pluginapi.EngineSlashCommand {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]pluginapi.EngineSlashCommand, len(in))
	for eid, list := range in {
		if len(list) == 0 {
			continue
		}
		out[eid] = slices.Clone(list)
	}
	return out
}
