// lifecycle.go 实现 Worktree 引擎核心生命周期：创建、子目录映射、归档收回、原处自动检出与删除清理。
package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"plume/internal/core/workspace/gitutil"
)

// CreateOptions 描述为对话创建隔离 Worktree 所需的参数。
type CreateOptions struct {
	SessionID          string
	ProjectID          string
	SourceCWD          string
	BaseBranch         string
	FetchFirstOverride *bool
	FetchTimeout       time.Duration
}

// DetachResult 描述归档收回工作树目录的执行结果。
type DetachResult struct {
	Skipped       bool
	SkippedDirty  bool
	Detached      bool
	BranchDeleted bool
	Record        SessionRecord
}

// RestoreResult 描述取消归档或下轮发消息前检查并恢复工作树目录的结果。
type RestoreResult struct {
	Found    bool
	Restored bool
	FellBack bool
	CWD      string
	Record   SessionRecord
	Err      error
}

// Engine 封装 Worktree 全生命周期与合并/同步/清理领域逻辑（纯领域层，零 GUI 依赖）。
type Engine struct {
	store              *Store
	dataDir            string
	homeDir            string
	gitVersionOverride string
}

// NewEngine 构造基于 dataDir 的 Worktree 领域引擎。
func NewEngine(dataDir string) *Engine {
	home, _ := os.UserHomeDir()
	return &Engine{
		store:   NewStore(dataDir),
		dataDir: filepath.Clean(strings.TrimSpace(dataDir)),
		homeDir: home,
	}
}

// Store 返回底层持久化配置与会话记录存储。
func (e *Engine) Store() *Store { return e.store }

// Config 读取当前规范化配置。
func (e *Engine) Config() (Config, error) { return e.store.LoadConfig() }

// SaveConfig 保存规范化配置。
func (e *Engine) SaveConfig(cfg Config) error { return e.store.SaveConfig(cfg) }

// ResolvedRootDir 返回当前配置解析后的绝对工作树根目录。
func (e *Engine) ResolvedRootDir(cfg Config) string {
	return ResolveRootDir(cfg.RootDir, e.dataDir, e.homeDir)
}

// Create 从当前分支创建 `plume/session-<sessionID[:8]>` 工作树，执行子目录相对路径映射并持久化。
// 建树失败时会把失败原话记录到 sessions.json（供前端常驻琥珀提醒）并返回错误。
func (e *Engine) Create(ctx context.Context, opts CreateOptions) (SessionRecord, error) {
	sid := strings.TrimSpace(opts.SessionID)
	srcCWD := strings.TrimSpace(opts.SourceCWD)
	if sid == "" {
		return SessionRecord{}, errors.New("session ID is required")
	}
	if srcCWD == "" {
		return SessionRecord{}, errors.New("source working directory is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	now := time.Now().Unix()
	recordFail := func(repoRoot, subDir, branch, base string, cause error) (SessionRecord, error) {
		rec := SessionRecord{
			Project:   opts.ProjectID,
			CWD:       srcCWD,
			Branch:    branch,
			Base:      base,
			Error:     strings.TrimSpace(cause.Error()),
			RepoRoot:  repoRoot,
			SubDir:    subDir,
			CreatedAt: now,
			UpdatedAt: now,
		}
		_ = e.store.PutSession(sid, rec) // 尽最大努力持久化建树失败原话供 UI 展示
		return rec, cause
	}

	repoRoot, subDir, err := ComputeRepoAndSubDir(ctx, srcCWD)
	if err != nil {
		return recordFail("", "", "", "", err)
	}

	// 验证仓库已有至少一次提交，并解析基分支（优先使用当前分支）。
	if _, err := runGit(ctx, repoRoot, "rev-parse", "--verify", "HEAD"); err != nil {
		return recordFail(repoRoot, subDir, "", "", fmt.Errorf("repository has no commits yet: %w", err))
	}
	base := strings.TrimSpace(opts.BaseBranch)
	if base == "" {
		if brOut, berr := runGit(ctx, srcCWD, "symbolic-ref", "--short", "-q", "HEAD"); berr == nil {
			base = firstNonEmptyLine(brOut)
		}
	}
	startRef := "HEAD"
	if base != "" {
		if !branchExists(ctx, repoRoot, base) {
			return recordFail(repoRoot, subDir, "", base, fmt.Errorf("base branch %q does not exist", base))
		}
		startRef = "refs/heads/" + base
	} else {
		headOut, herr := runGit(ctx, srcCWD, "rev-parse", "--short", "HEAD")
		if herr == nil {
			base = firstNonEmptyLine(headOut)
		}
	}

	cfg, err := e.store.LoadConfig()
	if err != nil {
		cfg = DefaultConfig()
	}
	fetchFirst := cfg.FetchFirst
	if opts.FetchFirstOverride != nil {
		fetchFirst = *opts.FetchFirstOverride
	}
	branch := pickAvailableBranch(ctx, repoRoot, SessionBranchName(sid))

	if fetchFirst {
		if err := runGitFetch(ctx, repoRoot, opts.FetchTimeout); err != nil {
			return recordFail(repoRoot, subDir, branch, base, err)
		}
	}

	wtBaseDir := e.ResolvedRootDir(cfg)
	if err := e.validateWorktreeTarget(wtBaseDir, repoRoot); err != nil {
		return recordFail(repoRoot, subDir, branch, base, err)
	}
	if err := os.MkdirAll(wtBaseDir, 0o755); err != nil {
		return recordFail(repoRoot, subDir, branch, base, err)
	}
	wtRoot := pickAvailableWorktreePath(wtBaseDir, WorktreeDirName(repoRoot, sid))
	if err := e.validateWorktreeTarget(wtRoot, repoRoot); err != nil {
		return recordFail(repoRoot, subDir, branch, base, err)
	}

	if _, err := runGit(ctx, repoRoot, "worktree", "add", "-b", branch, "--", wtRoot, startRef); err != nil {
		return recordFail(repoRoot, subDir, branch, base, err)
	}
	wtRoot = canonicalPath(wtRoot)
	mappedCWD := MapSubDir(wtRoot, subDir)
	gitutil.InvalidateCommonDirCache(repoRoot, wtRoot, mappedCWD)

	rec := SessionRecord{
		Project:   opts.ProjectID,
		Root:      wtRoot,
		CWD:       mappedCWD,
		Branch:    branch,
		Base:      base,
		RepoRoot:  repoRoot,
		SubDir:    subDir,
		Detached:  false,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := e.store.PutSession(sid, rec); err != nil {
		// 因为 worktree 与分支已创建但映射未能落盘，必须先尽力回滚孤儿目录与分支，
		// 避免磁盘与仓库残留无人管理的半成品，再返回带失败原因的非活跃记录。
		e.rollbackCreatedWorktree(ctx, repoRoot, wtRoot, mappedCWD, branch)
		failedRec := SessionRecord{
			Project:   opts.ProjectID,
			CWD:       srcCWD,
			Branch:    branch,
			Base:      base,
			Error:     strings.TrimSpace(err.Error()),
			RepoRoot:  repoRoot,
			SubDir:    subDir,
			CreatedAt: now,
			UpdatedAt: now,
		}
		return failedRec, err
	}
	return rec, nil
}

// rollbackCreatedWorktree 在新建工作树后持久化失败时尽力清理刚创建的目录与分支。
func (e *Engine) rollbackCreatedWorktree(ctx context.Context, repoRoot, wtRoot, mappedCWD, branch string) {
	// 因为原 ctx 可能已临近超时或被取消，所以回滚清理必须剥离取消信号并施加独立有界超时。
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	if wtRoot != "" && dirExists(repoRoot) && !isProtectedTargetPath(wtRoot, repoRoot, e.effectiveHomeDir()) {
		if _, rerr := runGit(cleanupCtx, repoRoot, "worktree", "remove", "--force", "--", wtRoot); rerr != nil {
			// 仅在确认目录严格属于受管 worktree 时才兜底删除，防止误伤受保护路径。
			if e.isManagedWorktreeDir(wtRoot, repoRoot) {
				_ = os.RemoveAll(wtRoot) // 失败回滚兜底清理，主错误由外层 PutSession 透传
			}
		}
		_, _ = runGit(cleanupCtx, repoRoot, "worktree", "prune") // 清理已移除工作树的管理元数据
	}
	if IsManagedBranch(branch) && dirExists(repoRoot) && branchExists(cleanupCtx, repoRoot, branch) {
		_, _ = runGit(cleanupCtx, repoRoot, "branch", "-D", "--", branch) // 回收本次新建的孤儿分支
	}
	gitutil.InvalidateCommonDirCache(repoRoot, wtRoot, mappedCWD)
}

// DetachOnArchive 在会话归档时收回干净的工作树目录；脏工作树跳过不收。
// 若 `plume/session-` 分支已完全并入基分支，则一并安全删除该分支并清理记录。
func (e *Engine) DetachOnArchive(ctx context.Context, sessionID string) (DetachResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rec, ok, err := e.store.GetSession(sessionID)
	if err != nil || !ok || !rec.HasActiveWorktree() {
		return DetachResult{Skipped: true, Record: rec}, err
	}

	st := ProbeSession(ctx, rec)
	if st.Exists && (st.Dirty || st.Conflicted) {
		return DetachResult{Skipped: true, SkippedDirty: true, Record: rec}, nil
	}

	repoAnchor := rec.RepoRoot
	if repoAnchor == "" || !dirExists(repoAnchor) {
		repoAnchor = rec.Root
	}
	if st.Exists {
		if _, err := runGit(ctx, repoAnchor, "worktree", "remove", "--", rec.Root); err != nil {
			return DetachResult{Record: rec}, err
		}
		_, _ = runGit(ctx, repoAnchor, "worktree", "prune") // 清理已移除工作树管理元数据
		gitutil.InvalidateCommonDirCache(repoAnchor, rec.Root, rec.CWD)
	}

	rec.Detached = true
	rec.UpdatedAt = time.Now().Unix()

	branchDeleted := false
	if IsManagedBranch(rec.Branch) && rec.Base != "" && dirExists(repoAnchor) &&
		branchExists(ctx, repoAnchor, rec.Branch) && branchExists(ctx, repoAnchor, rec.Base) &&
		isBranchMergedInto(ctx, repoAnchor, rec.Branch, rec.Base) {
		if _, err := runGit(ctx, repoAnchor, "branch", "-d", "--", rec.Branch); err == nil {
			branchDeleted = true
		}
	}

	if branchDeleted {
		_ = e.store.DeleteSession(sessionID) // 目录已收回且分支已并入删除，移除会话工作树映射
		return DetachResult{Detached: true, BranchDeleted: true, Record: rec}, nil
	}
	if err := e.store.PutSession(sessionID, rec); err != nil {
		return DetachResult{Detached: true, Record: rec}, err
	}
	return DetachResult{Detached: true, Record: rec}, nil
}

// EnsureCheckedOut 在取消归档或下一轮发送前确保工作树目录就绪：缺目录时自动在原处重新检出，失败则回落项目目录。
func (e *Engine) EnsureCheckedOut(ctx context.Context, sessionID, fallbackCWD string) (RestoreResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rec, ok, err := e.store.GetSession(sessionID)
	if err != nil || !ok {
		return RestoreResult{Found: false}, err
	}
	if !rec.HasActiveWorktree() {
		return RestoreResult{Found: true, CWD: rec.CWD, Record: rec}, nil
	}

	st := ProbeSession(ctx, rec)
	if st.Exists {
		if rec.Detached {
			rec.Detached = false
			rec.UpdatedAt = time.Now().Unix()
			_ = e.store.PutSession(sessionID, rec)
		}
		cwd := MapSubDir(rec.Root, rec.SubDir)
		return RestoreResult{Found: true, CWD: cwd, Record: rec}, nil
	}

	fallback := strings.TrimSpace(fallbackCWD)
	if fallback == "" && rec.RepoRoot != "" {
		fallback = MapSubDir(rec.RepoRoot, rec.SubDir)
	}
	failFallback := func(cause error) (RestoreResult, error) {
		rec.Detached = true
		if fallback != "" {
			rec.CWD = fallback
		}
		rec.UpdatedAt = time.Now().Unix()
		_ = e.store.PutSession(sessionID, rec)
		return RestoreResult{
			Found:    true,
			FellBack: true,
			CWD:      fallback,
			Record:   rec,
			Err:      cause,
		}, nil
	}

	repoAnchor := rec.RepoRoot
	if repoAnchor == "" || !dirExists(repoAnchor) {
		return failFallback(errors.New("main repository directory not found"))
	}
	if !branchExists(ctx, repoAnchor, rec.Branch) {
		return failFallback(fmt.Errorf("worktree branch %q no longer exists", rec.Branch))
	}
	if err := e.validateWorktreeTarget(rec.Root, repoAnchor); err != nil {
		return failFallback(err)
	}
	if err := os.MkdirAll(filepath.Dir(rec.Root), 0o755); err != nil {
		return failFallback(err)
	}
	_, _ = runGit(ctx, repoAnchor, "worktree", "prune") // 先清理过期的工作树指针以允许在原处重新检出
	if _, err := runGit(ctx, repoAnchor, "worktree", "add", "--", rec.Root, rec.Branch); err != nil {
		return failFallback(err)
	}

	rec.Root = canonicalPath(rec.Root)
	rec.CWD = MapSubDir(rec.Root, rec.SubDir)
	rec.Detached = false
	rec.UpdatedAt = time.Now().Unix()
	gitutil.InvalidateCommonDirCache(repoAnchor, rec.Root, rec.CWD)
	if err := e.store.PutSession(sessionID, rec); err != nil {
		return RestoreResult{Found: true, Restored: true, CWD: rec.CWD, Record: rec}, err
	}
	return RestoreResult{Found: true, Restored: true, CWD: rec.CWD, Record: rec}, nil
}

// RemoveOnDelete 在删除对话时强制删除关联工作树目录与 `plume/session-` 分支，并清理 sessions.json 记录。
func (e *Engine) RemoveOnDelete(ctx context.Context, sessionID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	rec, ok, err := e.store.GetSession(sessionID)
	if err != nil || !ok {
		return err
	}
	repoAnchor := rec.RepoRoot
	if rec.Root != "" {
		if dirExists(repoAnchor) && !isProtectedTargetPath(rec.Root, repoAnchor, e.effectiveHomeDir()) {
			if _, rerr := runGit(ctx, repoAnchor, "worktree", "remove", "--force", "--", rec.Root); rerr != nil {
				// 仅在严格通过受管 worktree 校验（位于受管目录内、含 .git 文件、非主仓/$HOME/根目录）时才允许兜底删除。
				if e.isManagedWorktreeDir(rec.Root, rec.RepoRoot) {
					_ = os.RemoveAll(rec.Root)
				}
				_, _ = runGit(ctx, repoAnchor, "worktree", "prune")
			}
		} else if !dirExists(repoAnchor) && e.isManagedWorktreeDir(rec.Root, rec.RepoRoot) {
			_ = os.RemoveAll(rec.Root)
		}
	}
	if IsManagedBranch(rec.Branch) && dirExists(repoAnchor) && branchExists(ctx, repoAnchor, rec.Branch) {
		_, _ = runGit(ctx, repoAnchor, "branch", "-D", "--", rec.Branch)
	}
	gitutil.InvalidateCommonDirCache(repoAnchor, rec.Root, rec.CWD)
	return e.store.DeleteSession(sessionID)
}

// ClearError 清除建树失败的持久化错误记录（用户确认或不再需要提醒时调用）。
func (e *Engine) ClearError(sessionID string) error {
	rec, ok, err := e.store.GetSession(sessionID)
	if err != nil || !ok || rec.Error == "" {
		return err
	}
	if rec.Root == "" {
		return e.store.DeleteSession(sessionID)
	}
	rec.Error = ""
	rec.UpdatedAt = time.Now().Unix()
	return e.store.PutSession(sessionID, rec)
}

func pickAvailableBranch(ctx context.Context, repoRoot, preferred string) string {
	if !branchExists(ctx, repoRoot, preferred) {
		return preferred
	}
	for i := 2; i <= 99; i++ {
		cand := fmt.Sprintf("%s-%d", preferred, i)
		if !branchExists(ctx, repoRoot, cand) {
			return cand
		}
	}
	return fmt.Sprintf("%s-%d", preferred, time.Now().Unix())
}

func pickAvailableWorktreePath(baseDir, preferredName string) string {
	cand := filepath.Join(baseDir, preferredName)
	if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
		return cand
	}
	for i := 2; i <= 99; i++ {
		next := filepath.Join(baseDir, fmt.Sprintf("%s-%d", preferredName, i))
		if _, err := os.Stat(next); errors.Is(err, os.ErrNotExist) {
			return next
		}
	}
	return filepath.Join(baseDir, fmt.Sprintf("%s-%d", preferredName, time.Now().UnixNano()))
}
