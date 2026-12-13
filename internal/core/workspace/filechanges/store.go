// store.go 实现私有文件变更快照落盘（<dataDir>/changes/<sha256(sid)>/<uuid>.json）、聚合统计、会话删除清理与启动孤儿清扫。
package filechanges

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"plume/internal/core/workspace"
)

var (
	errNonRegularFile = errors.New("non-regular file or symlink")
	uuidV4Re          = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
)

// ChangeSource 区分直接文件工具写入（可安全自动撤）与命令副作用观测（仅展示不可自动撤）。
type ChangeSource string

// SourceTool 与 SourceCommand 区分文件变更记录来源于内建文件工具还是 Shell 命令观测。
const (
	SourceTool    ChangeSource = "tool"
	SourceCommand ChangeSource = "command"
)

// UndoProblem 标识单文件无法安全自动撤销的具体原因。
type UndoProblem string

// ProblemNone 等常量枚举无法安全自动撤销单文件变更的具体阻断原因。
const (
	ProblemNone        UndoProblem = ""
	ProblemCommand     UndoProblem = "command"
	ProblemInterleaved UndoProblem = "interleaved"
	ProblemOutside     UndoProblem = "outside"
	ProblemModified    UndoProblem = "modified"
)

// FileIdentity 记录文件落盘前后的磁盘身份印记（防外部改动或 inode 替换）。
type FileIdentity struct {
	Dev     uint64 `json:"dev,omitempty"`
	Ino     uint64 `json:"ino,omitempty"`
	Size    int64  `json:"size"`
	MtimeNs int64  `json:"mtimeNs"`
	Mode    uint32 `json:"mode"`
	Nlink   uint64 `json:"nlink,omitempty"`
}

func sameIdentity(a, b *FileIdentity) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.Size != b.Size || a.MtimeNs != b.MtimeNs {
		return false
	}
	if a.Dev != 0 && b.Dev != 0 && (a.Dev != b.Dev || a.Ino != b.Ino) {
		return false
	}
	return true
}

// RecordedChange 是单次文件变更的私有快照结构。
type RecordedChange struct {
	ID          string        `json:"id"`
	Path        string        `json:"path"`
	Before      *string       `json:"before"`
	After       *string       `json:"after"`
	IsImage     bool          `json:"isImage,omitempty"`
	BeforeBytes []byte        `json:"beforeBytes,omitempty"`
	AfterBytes  []byte        `json:"afterBytes,omitempty"`
	Source      ChangeSource  `json:"source"`
	Timestamp   int64         `json:"timestamp"`
	BeforeStat  *FileIdentity `json:"beforeStat,omitempty"`
	AfterStat   *FileIdentity `json:"afterStat,omitempty"`
}

// ChangedFile 是按路径聚合后的净变化视图（供文件交付卡与 DiffStream 审核面板渲染）。
type ChangedFile struct {
	Path        string
	DisplayPath string
	Before      *string
	After       *string
	IsImage     bool
	BeforeBytes []byte
	AfterBytes  []byte
	Added       int
	Removed     int
	CanUndo     bool
	UndoProblem UndoProblem
	UndoReason  string
	ChangeIDs   []string
	IsNew       bool
	IsDeleted   bool
}

// Summary 是一轮或指定集合聚合后的文件交付摘要。
type Summary struct {
	Files        []ChangedFile
	TotalAdded   int
	TotalRemoved int
	Warnings     []string
	Unrecorded   bool
}

// Store 管理 <dataDir>/changes/ 私有快照目录的并发安全读写与生命周期回收。
type Store struct {
	dataDir string
	mu      sync.Mutex
	deleted map[string]bool
}

// NewStore 创建文件变更快照存储。
func NewStore(dataDir string) *Store {
	return &Store{
		dataDir: strings.TrimSpace(dataDir),
		deleted: map[string]bool{},
	}
}

func sessionHashDir(dataDir, sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return filepath.Join(dataDir, "changes", hex.EncodeToString(sum[:]))
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// IsPreviewableImagePath 判定路径是否属于交付审核支持图片对比的常见位图格式（SVG 仍按 UTF-8 文本处理）。
func IsPreviewableImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico":
		return true
	default:
		return false
	}
}

// Record 将单次文本变更以 O_CREATE|O_EXCL 0600 私有写入快照目录；前后内容完全一致时不落盘返回空 ID。
func (s *Store) Record(sessionID, absPath string, before, after *string, source ChangeSource, beforeStat, afterStat *FileIdentity) (string, error) {
	if s == nil || s.dataDir == "" || strings.TrimSpace(sessionID) == "" {
		return "", nil
	}
	if equalStrPtr(before, after) {
		return "", nil
	}
	return s.persistRecord(sessionID, RecordedChange{
		Path:       workspace.Canonical(absPath),
		Before:     before,
		After:      after,
		Source:     source,
		Timestamp:  time.Now().UnixMilli(),
		BeforeStat: beforeStat,
		AfterStat:  afterStat,
	})
}

// RecordImage 将单次图片变更前后原始字节以 0600 私有快照落盘；nil 表示该侧文件不存在。
func (s *Store) RecordImage(sessionID, absPath string, before, after []byte, source ChangeSource, beforeStat, afterStat *FileIdentity) (string, error) {
	if s == nil || s.dataDir == "" || strings.TrimSpace(sessionID) == "" {
		return "", nil
	}
	if equalBytesPtr(before, after) {
		return "", nil
	}
	var beforeCopy, afterCopy []byte
	if before != nil {
		beforeCopy = append([]byte(nil), before...)
	}
	if after != nil {
		afterCopy = append([]byte(nil), after...)
	}
	return s.persistRecord(sessionID, RecordedChange{
		Path:        workspace.Canonical(absPath),
		IsImage:     true,
		BeforeBytes: beforeCopy,
		AfterBytes:  afterCopy,
		Source:      source,
		Timestamp:   time.Now().UnixMilli(),
		BeforeStat:  beforeStat,
		AfterStat:   afterStat,
	})
}

func (s *Store) persistRecord(sessionID string, rec RecordedChange) (string, error) {
	id := newUUIDv4()
	rec.ID = id
	body, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	// 在持锁下完成 deleted 检查、建目录与写盘，彻底消除与 Forget 的删后复活竞态。
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleted[sessionID] {
		return "", nil
	}
	dir := sessionHashDir(s.dataDir, sessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, id+".json")
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(body); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dst)
		return "", err
	}
	return id, nil
}

// Load 读取指定会话下的单条快照，严格校验 UUIDv4 格式防路径穿越。
func (s *Store) Load(sessionID, id string) (*RecordedChange, error) {
	if s == nil || s.dataDir == "" || !uuidV4Re.MatchString(id) {
		return nil, ErrMissingSnapshot
	}
	raw, err := os.ReadFile(filepath.Join(sessionHashDir(s.dataDir, sessionID), id+".json"))
	if err != nil {
		return nil, err
	}
	var rec RecordedChange
	if err := json.Unmarshal(raw, &rec); err != nil || rec.ID != id || rec.Path == "" {
		return nil, ErrMissingSnapshot
	}
	return &rec, nil
}

// Forget 在删除会话时移除其私有快照目录并封禁迟到的后台命令回调写盘。
func (s *Store) Forget(sessionID string) error {
	if s == nil || s.dataDir == "" || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted[sessionID] = true
	return os.RemoveAll(sessionHashDir(s.dataDir, sessionID))
}

// Prune 在启动时清理已不在存活会话集合中的孤儿快照目录（对 <60s 的新建目录留宽限期防并发误删）。
func (s *Store) Prune(liveSessionIDs []string) error {
	return s.pruneWithGrace(liveSessionIDs, 60*time.Second)
}

func (s *Store) pruneWithGrace(liveSessionIDs []string, grace time.Duration) error {
	if s == nil || s.dataDir == "" {
		return nil
	}
	root := filepath.Join(s.dataDir, "changes")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	alive := make(map[string]bool, len(liveSessionIDs))
	for _, sid := range liveSessionIDs {
		sum := sha256.Sum256([]byte(sid))
		alive[hex.EncodeToString(sum[:])] = true
	}
	cutoff := time.Now().Add(-grace)
	for _, ent := range entries {
		if alive[ent.Name()] {
			continue
		}
		if grace > 0 {
			if info, ierr := ent.Info(); ierr == nil && info.ModTime().After(cutoff) {
				continue
			}
		}
		_ = os.RemoveAll(filepath.Join(root, ent.Name()))
	}
	return nil
}

// Collect 聚合给定快照 ID 列表的净文件变化（去重、仅算首前->末后、改回原样不列），并评估单文件可撤销性。
func (s *Store) Collect(sessionID, cwd string, ids []string, extraWarnings []string) Summary {
	var out Summary
	out.Warnings = append(out.Warnings, dedupStrings(extraWarnings)...)
	if len(extraWarnings) > 0 {
		out.Unrecorded = true
	}
	uniq := dedupStrings(ids)
	if len(uniq) == 0 {
		return out
	}

	byPath := map[string][]*RecordedChange{}
	var order []string
	missing := false
	for _, id := range uniq {
		rec, err := s.Load(sessionID, id)
		if err != nil {
			missing = true
			continue
		}
		if _, exists := byPath[rec.Path]; !exists {
			order = append(order, rec.Path)
		}
		byPath[rec.Path] = append(byPath[rec.Path], rec)
	}
	if missing {
		out.Unrecorded = true
		out.Warnings = append(out.Warnings, ErrMissingSnapshot.Error())
	}

	for _, p := range order {
		chain := byPath[p]
		first, last := chain[0], chain[len(chain)-1]
		isImg := first.IsImage || last.IsImage
		if isImg {
			if equalBytesPtr(recordBeforeBytes(first), recordAfterBytes(last)) {
				continue // 净变化为零，不展示
			}
		} else if equalStrPtr(first.Before, last.After) {
			continue // 净变化为零，不展示
		}
		var added, removed int
		if !isImg {
			added, removed = countLineDiffStats(strPtrVal(first.Before), strPtrVal(last.After))
		}
		prob := checkChainUndoProblem(cwd, chain)
		canUndo := !missing && prob == ProblemNone
		chainIDs := make([]string, len(chain))
		for i, c := range chain {
			chainIDs[i] = c.ID
		}
		beforeBytes := recordBeforeBytes(first)
		afterBytes := recordAfterBytes(last)
		cf := ChangedFile{
			Path:        p,
			DisplayPath: filepath.ToSlash(workspace.DisplayPath(cwd, p)),
			Before:      first.Before,
			After:       last.After,
			IsImage:     isImg,
			BeforeBytes: beforeBytes,
			AfterBytes:  afterBytes,
			Added:       added,
			Removed:     removed,
			CanUndo:     canUndo,
			UndoProblem: prob,
			UndoReason:  undoProblemReason(prob),
			ChangeIDs:   chainIDs,
			IsNew:       first.Before == nil && beforeBytes == nil,
			IsDeleted:   last.After == nil && afterBytes == nil,
		}
		out.Files = append(out.Files, cf)
		out.TotalAdded += added
		out.TotalRemoved += removed
	}
	sort.SliceStable(out.Files, func(i, j int) bool {
		return out.Files[i].DisplayPath < out.Files[j].DisplayPath
	})
	return out
}

func equalStrPtr(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func equalBytesPtr(a, b []byte) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return bytes.Equal(a, b)
}

func recordBeforeBytes(r *RecordedChange) []byte {
	if r == nil {
		return nil
	}
	if r.IsImage {
		return r.BeforeBytes
	}
	if r.Before == nil {
		return nil
	}
	return []byte(*r.Before)
}

func recordAfterBytes(r *RecordedChange) []byte {
	if r == nil {
		return nil
	}
	if r.IsImage {
		return r.AfterBytes
	}
	if r.After == nil {
		return nil
	}
	return []byte(*r.After)
}

func strPtrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func strPtr(s string) *string { return &s }

func dedupStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// countLineDiffStats 通过公共前后缀 + 频次近似计算稳定的新增/删除行数，供交付卡与审核工具栏汇总展示。
func countLineDiffStats(before, after string) (added, removed int) {
	if before == after {
		return 0, 0
	}
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
	}
	a, b := split(before), split(after)
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	a, b = a[p:], b[p:]
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a = a[:len(a)-1]
		b = b[:len(b)-1]
	}
	counts := make(map[string]int, len(a))
	for _, l := range a {
		counts[l]++
	}
	common := 0
	for _, l := range b {
		if counts[l] > 0 {
			counts[l]--
			common++
		}
	}
	return len(b) - common, len(a) - common
}
