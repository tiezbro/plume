// coordinator.go 实现并发安全的宿主 TurnWorkspace 工作树协调服务 Coordinator、项目级纯内存勾选表
// 以及工作树全生命周期操作封装，核心入口为 PrepareTurnWorkspace。
package worktree

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	errCoordinatorUninitialized = errors.New("worktree coordinator is not initialized")
	// ErrWorktreeFallbackForbidden 表示策略要求严格隔离工作树，禁止在缺失或恢复失败时回退主仓库。
	ErrWorktreeFallbackForbidden = errors.New("worktree fallback to primary repository is forbidden")
)

// WorktreeInitFunc 定义工作树创建或重新检出后执行的初始化回调（如项目 setup 脚本）。
type WorktreeInitFunc func(ctx context.Context, worktreePath, projectRoot string) error

// TurnWorkspaceRequest 描述单轮对话发送前准备工作树工作目录所需的输入参数。
type TurnWorkspaceRequest struct {
	SessionID        string
	ProjectID        string
	ProjectRoot      string
	FallbackCWD      string
	IsNewSession     bool
	WorktreeSelected *bool
	RequireWorktree  bool
	RunInit          WorktreeInitFunc
}

// TurnWorkspaceResult 描述单轮对话准备工作树工作目录的执行结果与最新状态快照。
type TurnWorkspaceResult struct {
	CWD       string
	Created   bool
	Restored  bool
	FellBack  bool
	Record    SessionRecord
	Probe     ProbeStatus
	HasRecord bool
}

// WorktreeRiskSnapshot 描述单个会话工作树的只读内存快照与删除风险评估结果。
type WorktreeRiskSnapshot struct {
	SessionID     string
	Record        SessionRecord
	Probe         ProbeStatus
	ProbedAt      time.Time
	Branch        string
	Detached      bool
	Conflicted    bool
	Dirty         bool
	Uncommitted   []string
	UnmergedCount int
	BehindCount   int
	HasRisk       bool
}

// Coordinator 协调单轮对话的工作树生命周期、项目级新对话纯内存勾选态与零阻塞只读风险快照。
// 所有只读查询均通过不可变快照原子指针完成，确保 UI 热路径与缩放场景零 Git/磁盘 I/O 与零锁竞争。
type Coordinator struct {
	engine *Engine
	clock  func() time.Time

	// stateMu 仅串行化内存快照与勾选表的写时复制，绝不在持锁期间执行任何 Git 或磁盘 I/O。
	stateMu sync.Mutex
	snaps   atomic.Pointer[map[string]WorktreeRiskSnapshot]
	picks   atomic.Pointer[map[string]bool]
	managed atomic.Pointer[[]ManagedWorktree]
}

// NewCoordinator 使用指定数据目录构造宿主工作树协调服务（默认使用系统时钟）。
func NewCoordinator(dataDir string) *Coordinator {
	return NewCoordinatorWithEngine(NewEngine(dataDir), nil)
}

// NewCoordinatorWithEngine 使用自定义领域引擎与时钟函数构造协调服务（便于单测注入虚拟时钟）。
func NewCoordinatorWithEngine(eng *Engine, clock func() time.Time) *Coordinator {
	if clock == nil {
		clock = time.Now
	}
	c := &Coordinator{
		engine: eng,
		clock:  clock,
	}
	emptySnaps := map[string]WorktreeRiskSnapshot{}
	c.snaps.Store(&emptySnaps)
	emptyPicks := map[string]bool{}
	c.picks.Store(&emptyPicks)
	emptyManaged := []ManagedWorktree{}
	c.managed.Store(&emptyManaged)
	return c
}

// PrepareTurnWorkspace 为包级便捷入口，委托协调器按新会话或续聊场景准备本轮工作目录。
func PrepareTurnWorkspace(ctx context.Context, c *Coordinator, req TurnWorkspaceRequest) (TurnWorkspaceResult, error) {
	if c == nil {
		return TurnWorkspaceResult{CWD: req.FallbackCWD}, nil
	}
	return c.PrepareTurnWorkspace(ctx, req)
}

// Engine 返回底层纯领域 Worktree 引擎。
func (c *Coordinator) Engine() *Engine {
	if c == nil {
		return nil
	}
	return c.engine
}

// Config 读取并规范化当前工作树持久化配置。
func (c *Coordinator) Config() (Config, error) {
	if c == nil || c.engine == nil {
		return DefaultConfig(), nil
	}
	return c.engine.Config()
}

// SaveConfig 规范化并原子保存工作树持久化配置。
func (c *Coordinator) SaveConfig(cfg Config) error {
	if c == nil || c.engine == nil {
		return errCoordinatorUninitialized
	}
	return c.engine.SaveConfig(cfg)
}

// ResolvedRootDir 返回给定配置解析后的绝对工作树根目录路径。
func (c *Coordinator) ResolvedRootDir(cfg Config) string {
	if c == nil || c.engine == nil {
		return ResolveRootDir(cfg.RootDir, "", "")
	}
	return c.engine.ResolvedRootDir(cfg)
}

// PrepareTurnWorkspace 协调本轮对话的工作目录：
// 新会话按勾选态与 Git 仓库检测决定是否创建隔离工作树，建树失败绝不静默回落主仓；
// 已有会话在工作树目录缺失时自动原处检出，必要时安全回落项目目录。
func (c *Coordinator) PrepareTurnWorkspace(ctx context.Context, req TurnWorkspaceRequest) (TurnWorkspaceResult, error) {
	if c == nil || c.engine == nil {
		return TurnWorkspaceResult{CWD: req.FallbackCWD}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.IsNewSession {
		return c.prepareNewSessionWorkspace(ctx, req)
	}
	return c.prepareExistingSessionWorkspace(ctx, req)
}

func (c *Coordinator) prepareNewSessionWorkspace(ctx context.Context, req TurnWorkspaceRequest) (TurnWorkspaceResult, error) {
	sid := strings.TrimSpace(req.SessionID)
	pid := strings.TrimSpace(req.ProjectID)
	projRoot := strings.TrimSpace(req.ProjectRoot)
	srcCWD := strings.TrimSpace(req.FallbackCWD)
	if srcCWD == "" {
		srcCWD = projRoot
	}
	if sid == "" || srcCWD == "" {
		return TurnWorkspaceResult{CWD: req.FallbackCWD}, nil
	}

	selected := false
	if req.WorktreeSelected != nil {
		selected = *req.WorktreeSelected
		c.SetPickForProject(pid, false)
	} else {
		selected = c.ConsumePickForProject(pid)
	}
	if !selected {
		return TurnWorkspaceResult{CWD: req.FallbackCWD}, nil
	}

	// 因为 ctx 取消会使 git rev-parse 报错，必须先区分取消与非 Git 仓库，避免误把取消静默回落原目录。
	if _, _, err := ComputeRepoAndSubDir(ctx, srcCWD); err != nil {
		if isContextCanceled(err, ctx) {
			return TurnWorkspaceResult{}, context.Canceled
		}
		return TurnWorkspaceResult{CWD: req.FallbackCWD}, nil
	}

	rec, err := c.engine.Create(ctx, CreateOptions{
		SessionID: sid,
		ProjectID: pid,
		SourceCWD: srcCWD,
	})
	if err != nil {
		if isContextCanceled(err, ctx) {
			// 用户主动中止建树时清理可能落盘的失败记录与内存快照，不残留告警。
			_ = c.engine.Store().DeleteSession(sid) // 清理取消阶段落盘的失败记录
			c.RemoveSnapshot(sid)
			return TurnWorkspaceResult{}, context.Canceled
		}
		if strings.TrimSpace(rec.Error) == "" {
			rec.Error = strings.TrimSpace(err.Error())
		}
		c.SetRecordSnapshot(sid, rec, nil)
		// 建树失败绝不静默回落主仓，由调用方阻断发送并向用户展示明确失败原因。
		return TurnWorkspaceResult{Record: rec, HasRecord: true}, err
	}

	st := ProbeSession(ctx, rec)
	c.SetRecordSnapshot(sid, rec, &st)
	res := TurnWorkspaceResult{
		CWD:       rec.CWD,
		Created:   true,
		Record:    rec,
		Probe:     cloneProbeStatus(st),
		HasRecord: true,
	}
	if req.RunInit != nil {
		initRoot := projRoot
		if initRoot == "" {
			initRoot = rec.RepoRoot
		}
		if initErr := req.RunInit(ctx, rec.CWD, initRoot); initErr != nil {
			return res, initErr
		}
	}
	return res, nil
}

func (c *Coordinator) prepareExistingSessionWorkspace(ctx context.Context, req TurnWorkspaceRequest) (TurnWorkspaceResult, error) {
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		return TurnWorkspaceResult{CWD: req.FallbackCWD}, nil
	}

	rec, ok, err := c.engine.Store().GetSession(sid)
	if err != nil {
		return TurnWorkspaceResult{CWD: req.FallbackCWD}, err
	}
	if !ok || !rec.HasActiveWorktree() {
		if req.RequireWorktree {
			return TurnWorkspaceResult{FellBack: true}, ErrWorktreeFallbackForbidden
		}
		return TurnWorkspaceResult{CWD: req.FallbackCWD}, nil
	}

	projRoot := strings.TrimSpace(req.ProjectRoot)
	fallbackCWD := strings.TrimSpace(req.FallbackCWD)
	if projRoot != "" {
		if rec.SubDir != "" {
			fallbackCWD = MapSubDir(projRoot, rec.SubDir)
		} else {
			fallbackCWD = projRoot
		}
	}

	res, err := c.engine.EnsureCheckedOut(ctx, sid, fallbackCWD)
	if req.RequireWorktree && (!res.Found || res.FellBack) {
		if err != nil {
			return TurnWorkspaceResult{FellBack: res.FellBack, Record: res.Record, HasRecord: res.Found}, err
		}
		return TurnWorkspaceResult{FellBack: true, Record: res.Record, HasRecord: res.Found}, ErrWorktreeFallbackForbidden
	}
	if err != nil {
		if res.Found && (res.Restored || res.FellBack) {
			st := ProbeSession(ctx, res.Record)
			c.SetRecordSnapshot(sid, res.Record, &st)
			return TurnWorkspaceResult{
				CWD:       res.CWD,
				Restored:  res.Restored,
				FellBack:  res.FellBack,
				Record:    res.Record,
				Probe:     cloneProbeStatus(st),
				HasRecord: true,
			}, err
		}
		return TurnWorkspaceResult{
			CWD:       res.CWD,
			Restored:  res.Restored,
			FellBack:  res.FellBack,
			Record:    res.Record,
			HasRecord: res.Found,
		}, err
	}
	if !res.Found {
		return TurnWorkspaceResult{CWD: req.FallbackCWD}, nil
	}

	out := TurnWorkspaceResult{
		CWD:       res.CWD,
		Restored:  res.Restored,
		FellBack:  res.FellBack,
		Record:    res.Record,
		HasRecord: true,
	}
	if out.CWD == "" {
		out.CWD = req.FallbackCWD
	}

	if res.Restored || res.FellBack {
		st := ProbeSession(ctx, res.Record)
		c.SetRecordSnapshot(sid, res.Record, &st)
		out.Probe = cloneProbeStatus(st)
		if res.Restored && req.RunInit != nil {
			initRoot := projRoot
			if initRoot == "" {
				initRoot = res.Record.RepoRoot
			}
			initCWD := res.Record.CWD
			if strings.TrimSpace(initCWD) == "" {
				initCWD = out.CWD
			}
			if initErr := req.RunInit(ctx, initCWD, initRoot); initErr != nil {
				return out, initErr
			}
		}
		return out, nil
	}

	c.SetRecordSnapshot(sid, res.Record, nil)
	if snap, exists := c.SnapshotOf(sid); exists {
		out.Probe = snap.Probe
	}
	return out, nil
}

// PickForProject 返回指定项目当前新对话是否勾选了工作树（纯内存态，不落盘）。
func (c *Coordinator) PickForProject(projectID string) bool {
	if c == nil {
		return false
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return false
	}
	if cur := c.picks.Load(); cur != nil {
		return (*cur)[pid]
	}
	return false
}

// SetPickForProject 设置指定项目当前新对话的工作树勾选态（纯内存态，不落盘）。
func (c *Coordinator) SetPickForProject(projectID string, enabled bool) {
	if c == nil {
		return
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	cur := c.picks.Load()
	next := make(map[string]bool, mapBoolLen(cur)+1)
	if cur != nil {
		for k, v := range *cur {
			next[k] = v
		}
	}
	if enabled {
		next[pid] = true
	} else {
		delete(next, pid)
	}
	c.picks.Store(&next)
}

// ConsumePickForProject 原子读取并复位指定项目的勾选态，保证单次新会话仅消费一次。
func (c *Coordinator) ConsumePickForProject(projectID string) bool {
	if c == nil {
		return false
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return false
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	cur := c.picks.Load()
	if cur == nil || !(*cur)[pid] {
		return false
	}
	next := make(map[string]bool, len(*cur))
	for k, v := range *cur {
		if k != pid {
			next[k] = v
		}
	}
	c.picks.Store(&next)
	return true
}

// ClearPicks 清空所有项目的纯内存工作树勾选态。
func (c *Coordinator) ClearPicks() {
	if c == nil {
		return
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	empty := map[string]bool{}
	c.picks.Store(&empty)
}

// DetachOnArchive 在会话归档时收回干净工作树目录，并同步更新或移除内存快照。
func (c *Coordinator) DetachOnArchive(ctx context.Context, sessionID string) (DetachResult, error) {
	if c == nil || c.engine == nil {
		return DetachResult{Skipped: true}, errCoordinatorUninitialized
	}
	res, err := c.engine.DetachOnArchive(ctx, sessionID)
	if err != nil {
		return res, err
	}
	if res.BranchDeleted {
		c.RemoveSnapshot(sessionID)
	} else if res.Detached {
		st := ProbeStatus{Exists: false}
		if ctx == nil || ctx.Err() == nil {
			st = ProbeSession(ctx, res.Record)
		}
		c.SetRecordSnapshot(sessionID, res.Record, &st)
	}
	return res, nil
}

// RemoveOnDelete 在删除会话时强制清理工作树目录、受管分支与存储记录，并同步移除内存快照。
func (c *Coordinator) RemoveOnDelete(ctx context.Context, sessionID string) error {
	if c == nil || c.engine == nil {
		return errCoordinatorUninitialized
	}
	if err := c.engine.RemoveOnDelete(ctx, sessionID); err != nil {
		return err
	}
	c.RemoveSnapshot(sessionID)
	return nil
}

// RemoveSafe 在设置页主动删除受管工作树时执行安全删除，成功后同步移除内存快照。
func (c *Coordinator) RemoveSafe(ctx context.Context, sessionID string) error {
	if c == nil || c.engine == nil {
		return errCoordinatorUninitialized
	}
	if err := c.engine.RemoveSafe(ctx, sessionID); err != nil {
		return err
	}
	c.RemoveSnapshot(sessionID)
	return nil
}

// ClearError 清除建树失败记录并同步更新或移除对应内存快照。
func (c *Coordinator) ClearError(sessionID string) error {
	if c == nil || c.engine == nil {
		return errCoordinatorUninitialized
	}
	if err := c.engine.ClearError(sessionID); err != nil {
		return err
	}
	rec, ok, err := c.engine.Store().GetSession(sessionID)
	if err != nil {
		return nil
	}
	if !ok {
		c.RemoveSnapshot(sessionID)
		return nil
	}
	c.SetRecordSnapshot(sessionID, rec, nil)
	return nil
}

// MergeToBase 将会话工作树分支合并回基分支，并在操作后刷新对应内存快照。
func (c *Coordinator) MergeToBase(ctx context.Context, sessionID string, running bool) (MergeResult, error) {
	if c == nil || c.engine == nil {
		return MergeResult{}, errCoordinatorUninitialized
	}
	res, err := c.engine.MergeToBase(ctx, sessionID, running)
	if !errors.Is(err, ErrSessionRunning) {
		c.refreshSnapshotFromStore(ctx, sessionID)
	}
	return res, err
}

// SyncFromBase 从基分支同步最新提交到会话工作树，并在操作后刷新对应内存快照。
func (c *Coordinator) SyncFromBase(ctx context.Context, sessionID string, running bool) (SyncResult, error) {
	if c == nil || c.engine == nil {
		return SyncResult{}, errCoordinatorUninitialized
	}
	res, err := c.engine.SyncFromBase(ctx, sessionID, running)
	if !errors.Is(err, ErrSessionRunning) {
		c.refreshSnapshotFromStore(ctx, sessionID)
	}
	return res, err
}

// AbortSync 放弃会话工作树中保留的同步冲突现场，并在成功后刷新内存快照。
func (c *Coordinator) AbortSync(ctx context.Context, sessionID string) error {
	if c == nil || c.engine == nil {
		return errCoordinatorUninitialized
	}
	if err := c.engine.AbortSync(ctx, sessionID); err != nil {
		return err
	}
	c.refreshSnapshotFromStore(ctx, sessionID)
	return nil
}

// AutoClean 按配置或手动触发回收闲置干净工作树目录，并同步刷新受影响会话的内存快照。
func (c *Coordinator) AutoClean(ctx context.Context, activeSessionIDs map[string]bool, ignoreAutoCleanFlag bool) (CleanResult, error) {
	if c == nil || c.engine == nil {
		return CleanResult{}, errCoordinatorUninitialized
	}
	res, err := c.engine.AutoClean(ctx, activeSessionIDs, ignoreAutoCleanFlag)
	if len(res.CleanedSessionIDs) > 0 {
		_ = c.ReloadFromStore() // 同步磁盘已标记 Detached 的记录；主错误由外层返回
		for _, sid := range res.CleanedSessionIDs {
			if rec, ok, gerr := c.engine.Store().GetSession(sid); gerr == nil && ok {
				st := ProbeStatus{Exists: false}
				if ctx == nil || ctx.Err() == nil {
					st = ProbeSession(ctx, rec)
				}
				c.SetRecordSnapshot(sid, rec, &st)
			}
		}
	}
	return res, err
}

// PruneOrphans 清理已不存在会话对应的孤儿记录，并同步移除内存中的孤儿快照。
func (c *Coordinator) PruneOrphans(ctx context.Context, existingSessionIDs map[string]bool) (int, error) {
	if c == nil || c.engine == nil {
		return 0, errCoordinatorUninitialized
	}
	pruned, err := c.engine.PruneOrphans(ctx, existingSessionIDs)
	if pruned > 0 {
		_ = c.ReloadFromStore() // 移除内存中对应的孤儿快照；主错误由外层返回
	}
	return pruned, err
}

func isContextCanceled(err error, ctx context.Context) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	return ctx != nil && errors.Is(ctx.Err(), context.Canceled)
}

func mapBoolLen(m *map[string]bool) int {
	if m == nil {
		return 0
	}
	return len(*m)
}
