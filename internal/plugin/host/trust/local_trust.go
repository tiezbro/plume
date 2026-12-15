// 本地上传与开发插件的 SHA-256 指纹信任表（<DataDir>/trusted-local.json），
// 提供并发安全查询与基于 atomicfile.WritePrivate 的 0600 原子落盘。
package trust

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/infra/storage/atomicfile"
)

const (
	// LocalTrustReasonRequired 表示本地/开发插件尚未获得用户显式权限审阅授权。
	LocalTrustReasonRequired = "local_approval_required"
	// LocalTrustReasonDigestChanged 表示非开发模式下本地插件清单、产物或 UI 资产摘要已发生变更。
	LocalTrustReasonDigestChanged = "local_digest_changed"

	localTrustFileVersion  = 1
	maxLocalTrustFileBytes = 4 * 1024 * 1024
)

// LocalTrustRecord 记录单个本地或开发插件经用户审阅确认后的目录与摘要指纹。
type LocalTrustRecord struct {
	PluginID       string   `json:"pluginId"`
	OriginDir      string   `json:"originDir"`
	ManifestSHA256 string   `json:"manifestSha256"`
	ArtifactSHA256 string   `json:"artifactSha256"`
	UIAssetsDigest string   `json:"uiAssetsDigest,omitempty"`
	DevMode        bool     `json:"devMode,omitempty"`
	AllowDirect    bool     `json:"allowDirect,omitempty"`
	GrantedCaps    []string `json:"grantedCaps,omitempty"`
	ApprovedAt     string   `json:"approvedAt"`
}

type localTrustFile struct {
	Version int                `json:"version"`
	Records []LocalTrustRecord `json:"records"`
}

// LocalTrustStore 管理持久化在磁盘上的本地插件指纹信任表（并发安全）。
type LocalTrustStore struct {
	mu      sync.RWMutex
	path    string
	records map[string]LocalTrustRecord
}

// OpenLocalTrustStore 打开指定路径的本地指纹信任表；文件不存在时初始化为空表而不报错。
func OpenLocalTrustStore(path string) (*LocalTrustStore, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "local trust store path is empty")
	}
	cleanPath := filepath.Clean(trimmed)
	store := &LocalTrustStore{
		path:    cleanPath,
		records: make(map[string]LocalTrustRecord),
	}

	info, err := os.Lstat(cleanPath)
	if err != nil {
		if os.IsNotExist(err) {
			return store, nil
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "local trust store must be a regular file, not a symlink")
	}
	if info.Size() > maxLocalTrustFileBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, "local trust store exceeds size limit")
	}

	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxLocalTrustFileBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, "local trust store changed or exceeds size limit")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxLocalTrustFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxLocalTrustFileBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, "local trust store exceeds size limit")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("parse local trust store: file is empty")
	}

	var file localTrustFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("parse local trust store: %w", err)
	}
	if file.Version != localTrustFileVersion {
		return nil, fmt.Errorf("unsupported local trust store version %d", file.Version)
	}
	for _, rec := range file.Records {
		id := strings.TrimSpace(rec.PluginID)
		if id == "" {
			return nil, fmt.Errorf("local trust record missing pluginId")
		}
		if _, dup := store.records[id]; dup {
			return nil, fmt.Errorf("duplicate local trust record for plugin %q", id)
		}
		cp := cloneLocalTrustRecord(rec)
		cp.PluginID = id
		cp.OriginDir = normalizeLocalDir(cp.OriginDir)
		store.records[id] = cp
	}
	return store, nil
}

// Verify 核验本地插件是否在信任表中且目录与指纹摘要匹配。
// 未记录返回 local_approval_required；命中非法的 AllowDirect && DevMode 组合直接按不可信拒绝；
// 非 DevMode 或 AllowDirect 模式下任一摘要变更返回 local_digest_changed；
// 来源目录与已批目录不一致返回 local_approval_required（即便 DevMode 亦禁止跨目录冒用）。
func (s *LocalTrustStore) Verify(pluginID, originDir, manifestSHA, artifactSHA, uiDigest string) (LocalTrustRecord, error) {
	if s == nil {
		return LocalTrustRecord{}, pluginapi.NewError(pluginapi.CodeUntrusted, LocalTrustReasonRequired)
	}
	s.mu.RLock()
	rec, ok := s.records[pluginID]
	s.mu.RUnlock()
	if !ok {
		return LocalTrustRecord{}, pluginapi.NewError(pluginapi.CodeUntrusted, LocalTrustReasonRequired)
	}
	if rec.AllowDirect && rec.DevMode {
		// 因为本地直跑插件永远必须校验完整四元组指纹，严禁叠加 DevMode 跳过摘要校验，所以直接拒绝。
		return LocalTrustRecord{}, pluginapi.NewError(pluginapi.CodeUntrusted, "direct execution cannot be combined with dev mode")
	}
	normRecDir := normalizeLocalDir(rec.OriginDir)
	normOriginDir := normalizeLocalDir(originDir)
	if normRecDir == "" || normRecDir != normOriginDir {
		return LocalTrustRecord{}, pluginapi.NewError(pluginapi.CodeUntrusted, LocalTrustReasonRequired)
	}
	if rec.AllowDirect || !rec.DevMode {
		if rec.ManifestSHA256 == "" || rec.ArtifactSHA256 == "" ||
			rec.ManifestSHA256 != manifestSHA || rec.ArtifactSHA256 != artifactSHA || rec.UIAssetsDigest != uiDigest {
			return LocalTrustRecord{}, pluginapi.NewError(pluginapi.CodeUntrusted, LocalTrustReasonDigestChanged)
		}
	}
	return cloneLocalTrustRecord(rec), nil
}

// Approve 写入或更新单条本地插件信任记录并原子持久化至磁盘。
// 严禁 AllowDirect 与 DevMode 叠加；AllowDirect 记录必须提供完整 OriginDir、ManifestSHA256 与 ArtifactSHA256。
func (s *LocalTrustStore) Approve(rec LocalTrustRecord) error {
	if s == nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "local trust store is nil")
	}
	id := strings.TrimSpace(rec.PluginID)
	if id == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "local trust record pluginId is required")
	}
	if rec.AllowDirect && rec.DevMode {
		// 因为本地直跑必须绑定不可变完整指纹，严禁叠加 DevMode 跳过摘要校验，所以在写入源头即拒绝。
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "direct execution cannot be combined with dev mode")
	}
	cp := cloneLocalTrustRecord(rec)
	cp.PluginID = id
	cp.OriginDir = normalizeLocalDir(cp.OriginDir)
	if cp.AllowDirect && (cp.OriginDir == "" || strings.TrimSpace(cp.ManifestSHA256) == "" || strings.TrimSpace(cp.ArtifactSHA256) == "") {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "direct execution local trust requires originDir, manifestSha256, and artifactSha256")
	}
	if strings.TrimSpace(cp.ApprovedAt) == "" {
		cp.ApprovedAt = time.Now().UTC().Format(time.RFC3339)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]LocalTrustRecord, len(s.records)+1)
	for k, v := range s.records {
		next[k] = v
	}
	next[id] = cp
	if err := s.persistLocked(next); err != nil {
		return err
	}
	s.records = next
	return nil
}

// Revoke 撤销指定插件的本地信任记录并原子落盘；记录不存在时幂等返回 nil。
func (s *LocalTrustStore) Revoke(pluginID string) error {
	if s == nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "local trust store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.records[pluginID]; !exists {
		return nil
	}
	next := make(map[string]LocalTrustRecord, len(s.records)-1)
	for k, v := range s.records {
		if k != pluginID {
			next[k] = v
		}
	}
	if err := s.persistLocked(next); err != nil {
		return err
	}
	s.records = next
	return nil
}

// List 按 PluginID 升序返回全部本地信任记录的不可变深拷贝切片。
func (s *LocalTrustStore) List() []LocalTrustRecord {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return sortedLocalTrustRecords(s.records)
}

// Lookup 查询指定插件的本地信任记录副本。
func (s *LocalTrustStore) Lookup(pluginID string) (LocalTrustRecord, bool) {
	if s == nil {
		return LocalTrustRecord{}, false
	}
	s.mu.RLock()
	rec, ok := s.records[pluginID]
	s.mu.RUnlock()
	if !ok {
		return LocalTrustRecord{}, false
	}
	return cloneLocalTrustRecord(rec), true
}

func (s *LocalTrustStore) persistLocked(records map[string]LocalTrustRecord) error {
	payload := localTrustFile{
		Version: localTrustFileVersion,
		Records: sortedLocalTrustRecords(records),
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal local trust store: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic0600(s.path, data)
}

func writeFileAtomic0600(path string, data []byte) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return pluginapi.NewError(pluginapi.CodeUntrusted, "refusing to overwrite symlink or non-regular trust file")
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := atomicfile.WritePrivate(path, data); err != nil {
		return err
	}

	// 尽力刷新父目录元数据；Windows 等不支持目录 fsync 的系统忽略此错误。
	if df, derr := os.Open(dir); derr == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	return nil
}

func sortedLocalTrustRecords(records map[string]LocalTrustRecord) []LocalTrustRecord {
	if len(records) == 0 {
		return []LocalTrustRecord{}
	}
	ids := make([]string, 0, len(records))
	for id := range records {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]LocalTrustRecord, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneLocalTrustRecord(records[id]))
	}
	return out
}

func cloneLocalTrustRecord(rec LocalTrustRecord) LocalTrustRecord {
	cp := rec
	if len(rec.GrantedCaps) > 0 {
		cp.GrantedCaps = append([]string(nil), rec.GrantedCaps...)
	} else {
		cp.GrantedCaps = nil
	}
	return cp
}

func normalizeLocalDir(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}
