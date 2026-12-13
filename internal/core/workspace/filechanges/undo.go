// undo.go 实现文件变更链完整性预检、全有或全无原子回滚、失败逆序补偿及 Windows 退避重试。
package filechanges

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"plume/internal/core/workspace"
	"plume/internal/infra/storage/atomicfile"
)

// RevertFile 描述撤回/编辑重发预演中的单个受影响文件状态。
type RevertFile struct {
	Path        string
	DisplayPath string
	Added       int
	Removed     int
	Problem     UndoProblem
	Reason      string
}

// RevertPlan 描述撤回/编辑重发前对截断区间文件变更的预演结论。
type RevertPlan struct {
	Files      []RevertFile
	Unrecorded bool
	Warnings   []string
}

// AllSafe 返回所有涉及文件是否均满足安全自动退回条件（无遗漏警告且无任何受阻文件）。
func (p RevertPlan) AllSafe() bool {
	if p.Unrecorded {
		return false
	}
	for _, f := range p.Files {
		if f.Problem != ProblemNone {
			return false
		}
	}
	return true
}

func undoProblemReason(p UndoProblem) string {
	switch p {
	case ProblemCommand:
		return "由命令执行修改，无法自动退回"
	case ProblemInterleaved:
		return "期间穿插了其他修改，链条不连续"
	case ProblemOutside:
		return "路径位于工作区外、包含符号链接或硬链接"
	case ProblemModified:
		return "磁盘内容在之后已被修改"
	default:
		return ""
	}
}

func checkChainUndoProblem(cwd string, chain []*RecordedChange) UndoProblem {
	if len(chain) == 0 {
		return ProblemModified
	}
	for i, c := range chain {
		if c.Source != SourceTool {
			return ProblemCommand
		}
		if (c.BeforeStat != nil && c.BeforeStat.Nlink > 1) || (c.AfterStat != nil && c.AfterStat.Nlink > 1) {
			return ProblemOutside
		}
		if i > 0 {
			prev := chain[i-1]
			if !equalBytesPtr(recordBeforeBytes(c), recordAfterBytes(prev)) || !sameIdentity(c.BeforeStat, prev.AfterStat) {
				return ProblemInterleaved
			}
		}
	}
	last := chain[len(chain)-1]
	target := last.Path
	// 缺少明确工作区根、路径越界或中间父目录存在符号链接时，一律拒绝自动回滚。
	if strings.TrimSpace(cwd) == "" || !workspace.WithinOrIs(cwd, target) || !verifyNoSymlinkAncestors(cwd, target) {
		return ProblemOutside
	}
	// 校验当前磁盘状态精确等于最后一次写入（防软链与外部修改）。
	expectedAfter := recordAfterBytes(last)
	if expectedAfter == nil {
		if _, err := os.Lstat(target); err == nil {
			return ProblemModified
		}
		return ProblemNone
	}
	info, err := os.Lstat(target)
	if err != nil {
		return ProblemModified
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ProblemOutside
	}
	curID, err := statFileIdentity(target)
	if err != nil || !sameIdentity(curID, last.AfterStat) {
		return ProblemModified
	}
	if curID.Nlink > 1 {
		return ProblemOutside
	}
	raw, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(raw, expectedAfter) {
		return ProblemModified
	}
	return ProblemNone
}

type undoOp struct {
	path        string
	expected    []byte // 撤销前应当看到的当前磁盘内容（nil 表示文件应不存在）
	expectedID  *FileIdentity
	restore     []byte // 撤销后要恢复的目标内容（nil 表示删除新建文件）
	restorePerm os.FileMode
}

// ExecuteUndo 在持有全局 ChangeLock 且无同项目运行中会话的前提下，全有或全无地回滚指定快照 ID 集合。
// 若任意文件写盘失败，自动逆序将已落盘文件补偿恢复为撤销前内容。
func (s *Store) ExecuteUndo(lock *ChangeLock, sessionID, cwd string, ids []string, runningCWDs []string) ([]string, error) {
	paths, _, err := s.ExecuteUndoWithRollback(lock, sessionID, cwd, ids, runningCWDs)
	return paths, err
}

// ExecuteUndoWithRollback 执行全有或全无文件回滚，并返回可在数据库截断失败时逆序复原磁盘的 rollback 回调。
func (s *Store) ExecuteUndoWithRollback(lock *ChangeLock, sessionID, cwd string, ids []string, runningCWDs []string) ([]string, func() error, error) {
	noop := func() error { return nil }
	if strings.TrimSpace(cwd) == "" {
		return nil, noop, errors.New(undoProblemReason(ProblemOutside))
	}
	if lock != nil {
		release, err := lock.BeginUndoFor(cwd)
		if err != nil {
			return nil, noop, err
		}
		defer release()
	}
	if HasOverlappingRunningSession(cwd, runningCWDs) {
		return nil, noop, ErrUndoRunning
	}

	uniq := dedupStrings(ids)
	if len(uniq) == 0 {
		return nil, noop, nil
	}
	byPath := map[string][]*RecordedChange{}
	var order []string
	for _, id := range uniq {
		rec, err := s.Load(sessionID, id)
		if err != nil {
			return nil, noop, ErrMissingSnapshot
		}
		if _, ok := byPath[rec.Path]; !ok {
			order = append(order, rec.Path)
		}
		byPath[rec.Path] = append(byPath[rec.Path], rec)
	}

	var ops []undoOp
	for _, p := range order {
		chain := byPath[p]
		first, last := chain[0], chain[len(chain)-1]
		beforeBytes := recordBeforeBytes(first)
		afterBytes := recordAfterBytes(last)
		if equalBytesPtr(beforeBytes, afterBytes) {
			continue
		}
		if prob := checkChainUndoProblem(cwd, chain); prob != ProblemNone {
			return nil, noop, fmt.Errorf("%s：%s", workspace.DisplayPath(cwd, p), undoProblemReason(prob))
		}
		perm := os.FileMode(0o644)
		if first.BeforeStat != nil && first.BeforeStat.Mode != 0 {
			perm = os.FileMode(first.BeforeStat.Mode)
		} else if last.AfterStat != nil && last.AfterStat.Mode != 0 {
			perm = os.FileMode(last.AfterStat.Mode)
		}
		ops = append(ops, undoOp{
			path:        p,
			expected:    afterBytes,
			expectedID:  last.AfterStat,
			restore:     beforeBytes,
			restorePerm: perm,
		})
	}
	if len(ops) == 0 {
		return nil, noop, nil
	}

	var applied []undoOp
	var restoredPaths []string
	compensate := func(done []undoOp) error {
		var compErrs []error
		for i := len(done) - 1; i >= 0; i-- {
			a := done[i]
			comp := undoOp{
				path:        a.path,
				expected:    a.restore,
				restore:     a.expected,
				restorePerm: a.restorePerm,
			}
			if cerr := applySingleUndoOp(cwd, comp); cerr != nil {
				compErrs = append(compErrs, fmt.Errorf("%s: %w", a.path, cerr))
			}
		}
		return errors.Join(compErrs...)
	}
	for _, op := range ops {
		if err := applySingleUndoOp(cwd, op); err != nil {
			if compErr := compensate(applied); compErr != nil {
				return nil, noop, fmt.Errorf("退回文件失败且部分恢复失败：%v（原因：%w）", compErr, err)
			}
			return nil, noop, err
		}
		applied = append(applied, op)
		restoredPaths = append(restoredPaths, op.path)
	}
	doneCopy := append([]undoOp(nil), applied...)
	rollback := func() error {
		if lock != nil {
			rel, lerr := lock.BeginUndoFor(cwd)
			if lerr != nil {
				return fmt.Errorf("无法获取撤销补偿锁：%w", lerr)
			}
			defer rel()
		}
		return compensate(doneCopy)
	}
	return restoredPaths, rollback, nil
}

// ExecuteUndoWithCommit 在单次独占 ChangeLock 保护期内原子完成「文件回滚 -> commit 数据库截断 -> 失败则同锁逆序补偿」，彻底消除无锁窗口。
func (s *Store) ExecuteUndoWithCommit(lock *ChangeLock, sessionID, cwd string, ids []string, runningCWDs []string, commit func() error) ([]string, error) {
	if strings.TrimSpace(cwd) == "" {
		return nil, errors.New(undoProblemReason(ProblemOutside))
	}
	if lock != nil {
		release, err := lock.BeginUndoFor(cwd)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	if HasOverlappingRunningSession(cwd, runningCWDs) {
		return nil, ErrUndoRunning
	}
	restored, rollback, err := s.ExecuteUndoWithRollback(nil, sessionID, cwd, ids, runningCWDs)
	if err != nil {
		return nil, err
	}
	if commit != nil {
		if cerr := commit(); cerr != nil {
			if rerr := rollback(); rerr != nil {
				return nil, fmt.Errorf("%w（且磁盘补偿恢复失败：%v）", cerr, rerr)
			}
			return nil, cerr
		}
	}
	return restored, nil
}

// verifyNoSymlinkAncestors 检查 cwd 内 target 及其全部中间祖先目录均不含符号链接（防中途软链替换逃逸写盘）。
func verifyNoSymlinkAncestors(cwd, target string) bool {
	root := workspace.Canonical(cwd)
	if root == "" {
		return false
	}
	cleanTarget := filepath.Clean(target)
	rel, err := filepath.Rel(root, cleanTarget)
	if err != nil {
		// target 可能尚未规范化祖先，先尝试用非规范化 cwd 求相对路径，再拼到 root 下逐段检查。
		rel, err = filepath.Rel(filepath.Clean(cwd), cleanTarget)
		if err != nil {
			return false
		}
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	if rel == "." {
		return true
	}
	cur := root
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, lerr := os.Lstat(cur)
		if lerr != nil {
			if os.IsNotExist(lerr) {
				break
			}
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

func applySingleUndoOp(cwd string, op undoOp) error {
	if strings.TrimSpace(cwd) == "" || !workspace.WithinOrIs(cwd, op.path) || !verifyNoSymlinkAncestors(cwd, op.path) {
		return errors.New(undoProblemReason(ProblemOutside))
	}
	// 写前再次同步核验内容、存在性与非软链（含撤销删除时防覆写外部新建文件）。
	if op.expected == nil {
		if _, err := os.Lstat(op.path); err == nil {
			return errors.New(undoProblemReason(ProblemModified))
		} else if !errors.Is(err, os.ErrNotExist) {
			return errors.New(undoProblemReason(ProblemModified))
		}
	} else {
		info, err := os.Lstat(op.path)
		if err != nil {
			return errors.New(undoProblemReason(ProblemModified))
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New(undoProblemReason(ProblemOutside))
		}
		curID, serr := statFileIdentity(op.path)
		if serr != nil || (op.expectedID != nil && !sameIdentity(curID, op.expectedID)) {
			return errors.New(undoProblemReason(ProblemModified))
		}
		if curID.Nlink > 1 {
			return errors.New(undoProblemReason(ProblemOutside))
		}
		raw, err := os.ReadFile(op.path)
		if err != nil || !bytes.Equal(raw, op.expected) {
			return errors.New(undoProblemReason(ProblemModified))
		}
	}

	if op.restore == nil {
		// 撤销新建文件：直接删除（Windows 遇文件句柄瞬时占用时短退避重试）。
		return removeFileIfPresent(op.path)
	}

	// 同目录 O_CREATE|O_EXCL 按原文件权限写临时文件，再经 atomicfile.RenameWithRetry 原子替换。
	dir := filepath.Dir(op.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if op.restorePerm == 0o600 {
		return atomicfile.WritePrivate(op.path, op.restore)
	}
	tmpPath := filepath.Join(dir, ".plume-undo-"+newUUIDv4())
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, op.restorePerm)
	if err != nil {
		return err
	}
	if _, err := f.Write(op.restore); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := atomicfile.RenameWithRetry(tmpPath, op.path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func removeFileIfPresent(path string) error {
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 8
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		lastErr = err
		low := strings.ToLower(err.Error())
		if !strings.Contains(low, "being used") && !strings.Contains(low, "access is denied") && !strings.Contains(low, "sharing violation") {
			return err
		}
		if i+1 < attempts {
			time.Sleep(20 * time.Millisecond)
		}
	}
	return lastErr
}
