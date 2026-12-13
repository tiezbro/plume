// read_state.go 持久化管理拉取请求列表的状态化已读签名，使未读小点跨刷新与重启保持稳定，点开查看后消除。
package pullrequests

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"plume/internal/infra/storage/atomicfile"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
)

const readStateFileName = "pull-requests-read-state.json"

type readStateFile struct {
	Version int               `json:"version"`
	ReadSig map[string]string `json:"readSig"`
}

// ReadState 并发安全地维护各 PR 的最后已读版本签名并原子落盘。
type ReadState struct {
	mu      sync.RWMutex
	path    string
	readSig map[string]string
}

// PRReadSignature 生成用于判定 PR 是否出现新改动的稳定已读版本签名。
func PRReadSignature(pr forge.PRSummary) string {
	var b strings.Builder
	b.WriteString(strconv.FormatInt(pr.UpdatedAt.UTC().UnixNano(), 10))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(pr.HeadSHA))
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(pr.CommentCount))
	return b.String()
}

// NewReadState 加载持久化的 PR 已读状态；磁盘文件损坏时安全回落空映射不阻断插件启动。
func NewReadState(dataDir string) *ReadState {
	dir := strings.TrimSpace(dataDir)
	var p string
	if dir != "" {
		p = filepath.Join(filepath.Clean(dir), readStateFileName)
	}
	rs := &ReadState{
		path:    p,
		readSig: map[string]string{},
	}
	if p == "" {
		return rs
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return rs
	}
	var doc readStateFile
	if err := json.Unmarshal(raw, &doc); err == nil && len(doc.ReadSig) > 0 {
		for k, v := range doc.ReadSig {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				rs.readSig[k] = v
			}
		}
	}
	return rs
}

// IsUnread 报告指定 PR 当前是否存在尚未查看的更新（未读过或签名相对上次已读发生变化）。
func (r *ReadState) IsUnread(pr forge.PRSummary) bool {
	if r == nil {
		return false
	}
	key := strings.TrimSpace(pr.Key())
	if key == "" {
		return false
	}
	r.mu.RLock()
	seen := r.readSig[key]
	r.mu.RUnlock()
	return seen != PRReadSignature(pr)
}

// MarkRead 将指定 PR 的当前版本签名标记为已读并原子落盘。
func (r *ReadState) MarkRead(pr forge.PRSummary) error {
	if r == nil {
		return nil
	}
	key := strings.TrimSpace(pr.Key())
	if key == "" {
		return nil
	}
	sig := PRReadSignature(pr)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readSig[key] == sig {
		return nil
	}
	r.readSig[key] = sig
	return r.persistLocked()
}

// Prune 移除已不在当前全量快照中的历史 PR 已读键，避免状态文件持续膨胀。
func (r *ReadState) Prune(activeKeys map[string]bool) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := false
	for k := range r.readSig {
		if !activeKeys[k] {
			delete(r.readSig, k)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return r.persistLocked()
}

func (r *ReadState) persistLocked() error {
	if r.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return err
	}
	cp := make(map[string]string, len(r.readSig))
	for k, v := range r.readSig {
		cp[k] = v
	}
	payload, err := json.MarshalIndent(readStateFile{Version: 1, ReadSig: cp}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal pr read state: %w", err)
	}
	payload = append(payload, '\n')
	if err := atomicfile.WritePrivate(r.path, payload); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
