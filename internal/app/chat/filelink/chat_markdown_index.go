// chat_markdown_index.go 在后台建立有界工作区路径索引，并为 Markdown 文件签解析唯一或重复候选。
package filelink

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"plume/internal/app/state"
)

const (
	workspaceIndexFileLimit      = 50_000
	workspaceLocateLimit         = 8
	workspaceIndexTTL            = 30 * time.Second
	workspaceIndexDirtyDebounce  = 100 * time.Millisecond
	workspaceIndexRescanCooldown = 1500 * time.Millisecond
	workspaceIndexRootLimit      = 16
	workspaceQueryCacheLimit     = 2048
)

var workspaceIndexSkipDirs = map[string]bool{
	"node_modules": true, ".git": true, "dist": true, "build": true, "out": true,
	".next": true, ".nuxt": true, "target": true, "__pycache__": true,
	".venv": true, "venv": true, ".turbo": true, ".cache": true,
	"Pods": true, ".gradle": true, ".expo": true,
}

type WorkspacePathSnapshot struct {
	ByBase   map[string][]state.WorkspacePathMatch
	SafeDirs map[string]struct{}
	Blocked  map[string]struct{}
	Complete bool
}

type WorkspaceIndexEntry struct {
	Snapshot           *WorkspacePathSnapshot
	At                 time.Time
	Indexing           bool
	Dirty              bool
	OnRefresh          func()
	Waiters            map[*ui.Context]struct{}
	lastInvalidateDone time.Time
	pendingTimer       *time.Timer
}

type workspaceQueryEntry struct {
	matches  []state.WorkspacePathMatch
	at       time.Time
	ready    bool
	indexing bool
	dirty    bool
	waiters  map[*ui.Context]struct{}
}

type revSigEntry struct {
	sig  *ui.Signal[uint64]
	refs int
}

type WorkspaceIndexStore struct {
	Revision       atomic.Uint64
	ScanCount      atomic.Uint64
	DebounceDelay  time.Duration
	RescanCooldown time.Duration
	Mu             sync.Mutex
	Roots          map[string]*WorkspaceIndexEntry
	Queries        map[string]*workspaceQueryEntry
	extProbes      map[string]*extProbeEntry
	ScanSlots      chan struct{}
	revSigs        map[*ui.Context]*revSigEntry
}

const WorkspaceScanConcurrency = 4

var (
	MarkdownWorkspaceIndexes  WorkspaceIndexStore
	workspaceLocateLimitError = errors.New("workspace locate limit reached")
)

// Invalidate 将已缓存的工作区根索引、外部探测与单路径查询标记为过期并在后台防抖节流刷新，
// 期间保留旧快照与命中，避免并发多智能体写盘反复触发全盘 WalkDir 与渲染帧闪烁。
func (s *WorkspaceIndexStore) Invalidate(onRefresh func()) {
	now := time.Now()
	cooldown := s.rescanCooldown()
	s.Mu.Lock()
	for root, entry := range s.Roots {
		entry.At = time.Time{}
		if onRefresh != nil {
			entry.OnRefresh = onRefresh
		}
		if entry.Indexing {
			entry.Dirty = true
			continue
		}
		if !entry.lastInvalidateDone.IsZero() && cooldown > 0 {
			if rem := cooldown - now.Sub(entry.lastInvalidateDone); rem > 0 {
				if entry.pendingTimer == nil {
					r, e := root, entry
					entry.pendingTimer = time.AfterFunc(rem, func() {
						s.Mu.Lock()
						e.pendingTimer = nil
						if !e.Indexing && s.Roots[r] == e {
							s.startRootIndexLocked(r, e, true)
						}
						s.Mu.Unlock()
					})
				}
				continue
			}
		}
		if entry.pendingTimer != nil {
			entry.pendingTimer.Stop()
			entry.pendingTimer = nil
		}
		s.startRootIndexLocked(root, entry, true)
	}
	for _, q := range s.Queries {
		q.at = time.Time{}
		if q.indexing {
			q.dirty = true
		}
	}
	s.invalidateExtProbesLocked()
	if len(s.Roots) == 0 && len(s.Queries) > 0 {
		s.Revision.Add(1)
	}
	s.Mu.Unlock()
}

func (s *WorkspaceIndexStore) dirtyDebounce() time.Duration {
	if s.DebounceDelay > 0 {
		return s.DebounceDelay
	}
	return workspaceIndexDirtyDebounce
}

func (s *WorkspaceIndexStore) rescanCooldown() time.Duration {
	if s.RescanCooldown > 0 {
		return s.RescanCooldown
	}
	return workspaceIndexRescanCooldown
}

func (a *view) invalidateFileExistCache() {
	a.app.Composer.FileExistCache = nil
	a.app.Composer.FileExistCWD = ""
	a.app.Composer.ExtFileExistCache = nil
	a.app.Composer.FileRefCache.Reset()
	a.invalidateWorkspaceIndexes()
}

func (a *view) invalidateFileExistCacheForCWD(cwd string) {
	if cwd == "" {
		a.invalidateFileExistCache()
		return
	}
	if a.app.Composer.FileExistCWD == cwd {
		a.app.Composer.FileExistCache = nil
		a.app.Composer.FileExistCWD = ""
	}
	a.app.Composer.FileRefCache.ResetForCWD(cwd)
	a.invalidateWorkspaceIndexes()
}

func (a *view) invalidateWorkspaceIndexes() {
	var onRefresh func()
	if update := a.app.RT.DispatchFn(); update != nil {
		notify := a.host.NotifyPopoutWindows
		onRefresh = func() {
			update(func() {
				if notify != nil {
					notify()
				}
			})
		}
	}
	MarkdownWorkspaceIndexes.Invalidate(onRefresh)
}

func (s *WorkspaceIndexStore) Locate(cwd, written string, ctx *ui.Context) ([]state.WorkspacePathMatch, bool) {
	if strings.HasPrefix(written, `\\`) || strings.HasPrefix(written, "//") {
		return nil, true
	}
	if filepath.IsAbs(written) {
		return s.locatePath("\x00"+filepath.Clean(written), ctx, func() []state.WorkspacePathMatch {
			return statWorkspacePath(filepath.Clean(written), "")
		})
	}
	query, ok := cleanWorkspaceQuery(written)
	if !ok || strings.TrimSpace(cwd) == "" {
		return nil, true
	}
	root, err := filepath.Abs(cwd)
	if err != nil {
		return nil, true
	}
	root = filepath.Clean(root)
	now := time.Now()

	s.Mu.Lock()
	if s.Roots == nil {
		s.Roots = map[string]*WorkspaceIndexEntry{}
	}
	entry := s.Roots[root]
	if entry == nil {
		entry = &WorkspaceIndexEntry{}
		s.Roots[root] = entry
		s.pruneRootsLocked(root)
	}
	if entry.Snapshot != nil {
		matches, exact := entry.Snapshot.find(query)
		if entry.At.IsZero() || now.Sub(entry.At) >= workspaceIndexTTL {
			addContextWaiter(&entry.Waiters, ctx)
			if !entry.Indexing && entry.pendingTimer == nil {
				s.startRootIndexLocked(root, entry, false)
			}
		}
		if exact || entry.Snapshot.Complete {
			s.Mu.Unlock()
			return matches, true
		}
		// 截断的总索引不能据部分结果判断唯一性，改为只找当前后缀。
		s.Mu.Unlock()
		return s.locatePath(root+"\x00"+query, ctx, func() []state.WorkspacePathMatch {
			return LocateWorkspaceQuery(root, query)
		})
	}
	addContextWaiter(&entry.Waiters, ctx)
	if !entry.Indexing {
		s.startRootIndexLocked(root, entry, false)
	}
	s.Mu.Unlock()
	return nil, false
}

func (s *WorkspaceIndexStore) startRootIndexLocked(root string, entry *WorkspaceIndexEntry, fromInvalidate bool) {
	if entry.Indexing {
		return
	}
	entry.Indexing = true
	go func() {
		dirtyDebounce := s.dirtyDebounce()
		invRun := fromInvalidate
		for {
			snapshot, err := func() (*WorkspacePathSnapshot, error) {
				s.AcquireScanSlot()
				defer s.ReleaseScanSlot()
				s.ScanCount.Add(1)
				return BuildWorkspacePathIndex(root)
			}()
			if err != nil {
				snapshot.Complete = false
			}
			s.Mu.Lock()
			entry.Snapshot = snapshot
			rev := s.Revision.Add(1)
			waiters := entry.Waiters
			entry.Waiters = nil
			onRefresh := entry.OnRefresh
			rescan := entry.Dirty
			if rescan {
				entry.Dirty = false
				entry.At = time.Time{}
				invRun = true
			} else {
				now := time.Now()
				entry.At = now
				if invRun {
					entry.lastInvalidateDone = now
				}
				entry.OnRefresh = nil
				entry.Indexing = false
			}
			s.Mu.Unlock()
			s.notifyWorkspaceWaiters(waiters, rev)
			if onRefresh != nil {
				onRefresh()
			}
			if !rescan {
				return
			}
			if dirtyDebounce > 0 {
				t := time.NewTimer(dirtyDebounce)
				<-t.C
			}
		}
	}()
}

func (s *WorkspaceIndexStore) locatePath(key string, ctx *ui.Context, find func() []state.WorkspacePathMatch) ([]state.WorkspacePathMatch, bool) {
	now := time.Now()
	s.Mu.Lock()
	if s.Queries == nil {
		s.Queries = map[string]*workspaceQueryEntry{}
	}
	entry := s.Queries[key]
	if entry == nil {
		entry = &workspaceQueryEntry{}
		s.Queries[key] = entry
		s.pruneQueriesLocked(key)
	}
	if entry.ready {
		if entry.at.IsZero() || now.Sub(entry.at) >= workspaceIndexTTL {
			addContextWaiter(&entry.waiters, ctx)
			if !entry.indexing {
				s.startQueryLocked(entry, find)
			}
		}
		matches := append([]state.WorkspacePathMatch(nil), entry.matches...)
		s.Mu.Unlock()
		return matches, true
	}
	addContextWaiter(&entry.waiters, ctx)
	if !entry.indexing {
		s.startQueryLocked(entry, find)
	}
	s.Mu.Unlock()
	return nil, false
}

func (s *WorkspaceIndexStore) startQueryLocked(entry *workspaceQueryEntry, find func() []state.WorkspacePathMatch) {
	if entry.indexing {
		return
	}
	entry.indexing = true
	go func() {
		for {
			matches := func() []state.WorkspacePathMatch {
				s.AcquireScanSlot()
				defer s.ReleaseScanSlot()
				return find()
			}()
			s.Mu.Lock()
			entry.matches = matches
			rev := s.Revision.Add(1)
			entry.ready = true
			waiters := entry.waiters
			entry.waiters = nil
			rescan := entry.dirty
			if rescan {
				entry.dirty = false
				entry.at = time.Time{}
			} else {
				entry.at = time.Now()
				entry.indexing = false
			}
			s.Mu.Unlock()
			s.notifyWorkspaceWaiters(waiters, rev)
			if !rescan {
				return
			}
		}
	}()
}
