// manager.go 暴露文件变更管理器统一入口：协调 ChangeLock、write/edit 快照记录、命令观测、交付汇总与撤回预演/执行。
package filechanges

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"plume/internal/core/llm"
	"plume/internal/core/workspace"
)

// Manager 组合全局唯一的 ChangeLock 与私有快照 Store，挂在 Agent 上供全部会话与工具共享。
type Manager struct {
	Lock  *ChangeLock
	Store *Store
}

// NewManager 初始化文件变更管理器。
func NewManager(dataDir string) *Manager {
	return &Manager{
		Lock:  NewChangeLock(),
		Store: NewStore(dataDir),
	}
}

// CaptureBeforeToolWrite 在 write/edit 落盘前采样文件旧内容与磁盘身份（同时占位 ChangeLock）。
// 若文件超过 2MiB、为二进制或命中密钥文件，不阻断写入但返回降级 warning。
func (m *Manager) CaptureBeforeToolWrite(absPath, dataDir string) (release func(), before *string, beforeStat *FileIdentity, warn string, err error) {
	if m == nil {
		return func() {}, nil, nil, "", nil
	}
	release, err = m.Lock.BeginMutation()
	if err != nil {
		return nil, nil, nil, "", err
	}
	cleanPath := filepath.Clean(absPath)
	// 必须在 Canonical（会解引用软链）之前先执行 os.Lstat，否则目标软链会被解析为真实文件导致绕过检测。
	preInfo, preErr := os.Lstat(cleanPath)
	if preErr == nil {
		if preInfo.Mode()&os.ModeSymlink != 0 || !preInfo.Mode().IsRegular() {
			return release, nil, nil, "目标为符号链接或非普通文件，未保存快照", nil
		}
	} else if !os.IsNotExist(preErr) {
		return release, nil, nil, "读取原文件状态失败，未保存快照", nil
	}
	canon := workspace.Canonical(cleanPath)
	if workspace.IsSecretPath(cleanPath) || workspace.IsSecretPath(canon) ||
		(dataDir != "" && (workspace.IsDataDirPath(dataDir, cleanPath) || workspace.IsDataDirPath(dataDir, canon))) {
		return release, nil, nil, "涉及敏感凭据文件，未保存可自动撤销快照", nil
	}
	if preErr != nil && os.IsNotExist(preErr) {
		return release, nil, nil, "", nil
	}
	info, serr := os.Lstat(canon)
	if serr != nil {
		if os.IsNotExist(serr) {
			return release, nil, nil, "", nil
		}
		return release, nil, nil, "读取原文件状态失败，未保存快照", nil
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return release, nil, nil, "目标为符号链接或非普通文件，未保存快照", nil
	}
	if info.Size() > MaxObservedFileBytes {
		return release, nil, nil, "原文件超过 2 MiB，未保存快照", nil
	}
	id, _ := statFileIdentity(canon)
	if id != nil && id.Nlink > 1 {
		return release, nil, nil, "目标包含硬链接，未保存可自动撤销快照", nil
	}
	raw, rerr := os.ReadFile(canon)
	if rerr != nil {
		return release, nil, nil, "读取原文件内容失败，未保存快照", nil
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return release, nil, nil, "原文件为二进制内容，未保存快照", nil
	}
	s := string(raw)
	return release, &s, id, "", nil
}

// RecordAfterToolWrite 在 write/edit 成功写盘后采样新身份并落盘私有快照，返回挂载到 tool_result.changes 的轻量引用。
func (m *Manager) RecordAfterToolWrite(sessionID, cwd, absPath string, before *string, beforeStat *FileIdentity, afterContent string, preWarn string) *llm.FileChangeRef {
	if m == nil || m.Store == nil {
		return nil
	}
	if preWarn != "" {
		return &llm.FileChangeRef{Warning: preWarn}
	}
	if int64(len(afterContent)) > MaxObservedFileBytes {
		return &llm.FileChangeRef{Warning: "写入内容超过 2 MiB，未保存快照"}
	}
	if strings.IndexByte(afterContent, 0) >= 0 || !utf8.ValidString(afterContent) {
		return &llm.FileChangeRef{Warning: "写入内容为二进制或非 UTF-8 文本，未保存快照"}
	}
	canon := workspace.Canonical(absPath)
	afterStat, err := statFileIdentity(canon)
	if err != nil {
		return &llm.FileChangeRef{Warning: "写后状态核验失败，未保存快照"}
	}
	id, err := m.Store.Record(sessionID, canon, before, strPtr(afterContent), SourceTool, beforeStat, afterStat)
	if err != nil {
		return &llm.FileChangeRef{Warning: "保存文件快照失败：" + err.Error()}
	}
	if id == "" {
		return nil
	}
	return &llm.FileChangeRef{
		IDs:   []string{id},
		Paths: []string{filepath.ToSlash(workspace.DisplayPath(cwd, canon))},
	}
}

// RecordAfterImageWrite 在图片文件落盘后采样当前磁盘身份并持久化 SourceTool 图片快照。
func (m *Manager) RecordAfterImageWrite(sessionID, cwd, absPath string, before []byte, beforeStat *FileIdentity, after []byte) *llm.FileChangeRef {
	if m == nil || m.Store == nil {
		return nil
	}
	if int64(len(after)) > MaxObservedFileBytes {
		return &llm.FileChangeRef{Warning: "写入图片超过 2 MiB，未保存快照"}
	}
	canon := workspace.Canonical(absPath)
	afterStat, err := statFileIdentity(canon)
	if err != nil {
		return &llm.FileChangeRef{Warning: "写后状态核验失败，未保存快照"}
	}
	id, err := m.Store.RecordImage(sessionID, canon, before, after, SourceTool, beforeStat, afterStat)
	if err != nil {
		return &llm.FileChangeRef{Warning: "保存文件快照失败：" + err.Error()}
	}
	if id == "" {
		return nil
	}
	return &llm.FileChangeRef{
		IDs:   []string{id},
		Paths: []string{filepath.ToSlash(workspace.DisplayPath(cwd, canon))},
	}
}

// CollectTurnSummary 从一组消息中收集全部 tool_result.changes 并聚合为轮末「文件交付卡」摘要。
func (m *Manager) CollectTurnSummary(sessionID, cwd string, refs []*llm.FileChangeRef) Summary {
	if m == nil || m.Store == nil || len(refs) == 0 {
		return Summary{}
	}
	var ids, warns []string
	for _, r := range refs {
		if r == nil {
			continue
		}
		ids = append(ids, r.IDs...)
		if w := strings.TrimSpace(r.Warning); w != "" {
			warns = append(warns, w)
		}
	}
	return m.Store.Collect(sessionID, cwd, ids, warns)
}

// ComputeRevertPlan 预演截断区间内所有文件变更的撤回可行性（供双按钮确认框渲染文件清单与受阻原因）。
func (m *Manager) ComputeRevertPlan(sessionID, cwd string, refs []*llm.FileChangeRef) RevertPlan {
	sum := m.CollectTurnSummary(sessionID, cwd, refs)
	plan := RevertPlan{
		Unrecorded: sum.Unrecorded,
		Warnings:   sum.Warnings,
	}
	for _, f := range sum.Files {
		plan.Files = append(plan.Files, RevertFile{
			Path:        f.Path,
			DisplayPath: f.DisplayPath,
			Added:       f.Added,
			Removed:     f.Removed,
			Problem:     f.UndoProblem,
			Reason:      f.UndoReason,
		})
	}
	return plan
}

// UndoFiles 原子退回指定快照 ID 集合（含全有或全无补偿与同项目运行会话拒撤校验）。
func (m *Manager) UndoFiles(sessionID, cwd string, ids []string, runningCWDs []string) ([]string, error) {
	if m == nil || m.Store == nil {
		return nil, nil
	}
	return m.Store.ExecuteUndo(m.Lock, sessionID, cwd, ids, runningCWDs)
}

// UndoFilesWithRollback 原子退回指定快照并返回补偿回滚函数，供连文件撤回在数据库截断失败时完整逆序还原磁盘文件。
func (m *Manager) UndoFilesWithRollback(sessionID, cwd string, ids []string, runningCWDs []string) ([]string, func() error, error) {
	if m == nil || m.Store == nil {
		return nil, func() error { return nil }, nil
	}
	return m.Store.ExecuteUndoWithRollback(m.Lock, sessionID, cwd, ids, runningCWDs)
}

// UndoFilesWithCommit 在单次独占撤销锁保护下执行「磁盘回滚 -> commit -> 失败同锁补偿」，消除截断期间无锁竞态。
func (m *Manager) UndoFilesWithCommit(sessionID, cwd string, ids []string, runningCWDs []string, commit func() error) ([]string, error) {
	if m == nil || m.Store == nil {
		if commit != nil {
			return nil, commit()
		}
		return nil, nil
	}
	return m.Store.ExecuteUndoWithCommit(m.Lock, sessionID, cwd, ids, runningCWDs, commit)
}
