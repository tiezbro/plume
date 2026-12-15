// filechanges.go 为外部执行引擎提供回合级文件变更锁、Git 脏区观测以及非 Git 下的工具与 v2.2 file_will_write/file_changed 前像快照。
package engine

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
)

const engineObsFinishLimit = 10 * time.Second

type pendingFileWrite struct {
	snap    filechanges.PreWriteSnapshot
	state   pluginapi.EngineFilePreImageState
	unknown bool
}

type toolPathKey struct {
	toolCallID string
	canonPath  string
}

// FileObserver 管理单轮外部引擎执行的并发锁占位、Git 脏区对比、非 Git 工具采样与 v2.2 标准文件事件快照。
type FileObserver struct {
	fcMgr                   *filechanges.Manager
	sessionID, cwd, dataDir string
	gitObserved, finished   bool
	releasePrompt           func()
	cmdObs                  *filechanges.CommandObserver
	nonGitRefs              []*llm.FileChangeRef
	lastAfterStatByPath     map[string]*filechanges.FileIdentity
	pendingPreSnaps         map[string][]filechanges.PreWriteSnapshot
	pendingFileWrites       map[string]pendingFileWrite
	recordedToolPaths       map[toolPathKey]struct{}
	pendingPreCount         int
	pendingPreBytes         int64
}

// BeginFileObservation 在外部引擎回合写盘前按最终确定 CWD 获取并发提示锁并启动工作区变更观测。
func BeginFileObservation(ctx context.Context, fcMgr *filechanges.Manager, req agent.TurnRequest, effReadOnly bool, dataDir string) (*FileObserver, error) {
	cwd := strings.TrimSpace(req.Scope.CWD)
	if fcMgr == nil || effReadOnly || cwd == "" {
		return nil, nil
	}
	releasePrompt, err := fcMgr.Lock.BeginPromptFor(cwd)
	if err != nil {
		return nil, err
	}
	cmdObs, err := fcMgr.BeginCommandObservation(ctx, req.SessionID, cwd, dataDir)
	if err != nil {
		releasePrompt()
		return nil, err
	}
	return &FileObserver{
		fcMgr: fcMgr, sessionID: req.SessionID, cwd: cwd, dataDir: dataDir,
		gitObserved: cmdObs != nil && cmdObs.IsActive(), releasePrompt: releasePrompt, cmdObs: cmdObs,
		lastAfterStatByPath: map[string]*filechanges.FileIdentity{},
		pendingFileWrites:   map[string]pendingFileWrite{},
	}, nil
}

// IsGitObserved 报告当前文件观测器是否启用了 Git 脏区对比。
func (o *FileObserver) IsGitObserved() bool { return o != nil && o.gitObserved }

// Close 释放本轮持有的变更观测锁与提示锁；若正常收尾未执行则以已取消上下文安全释放 CommandObserver。
func (o *FileObserver) Close() {
	if o == nil {
		return
	}
	if o.cmdObs != nil {
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		o.cmdObs.Finish(canceledCtx)
		o.cmdObs = nil
	}
	if o.releasePrompt != nil {
		o.releasePrompt()
		o.releasePrompt = nil
	}
	o.clearPendingState()
}

func (o *FileObserver) clearPendingState() {
	o.pendingPreSnaps = nil
	o.pendingFileWrites = nil
	o.recordedToolPaths = nil
	o.pendingPreCount = 0
	o.pendingPreBytes = 0
}

func (o *FileObserver) claimToolPath(toolCallID, statKey string) bool {
	cid := strings.TrimSpace(toolCallID)
	if cid == "" || statKey == "" {
		return true
	}
	if o.recordedToolPaths == nil {
		o.recordedToolPaths = map[toolPathKey]struct{}{}
	}
	k := toolPathKey{toolCallID: cid, canonPath: statKey}
	if _, dup := o.recordedToolPaths[k]; dup {
		return false
	}
	o.recordedToolPaths[k] = struct{}{}
	return true
}

func (o *FileObserver) hasClaimedToolPath(toolCallID, statKey string) bool {
	cid := strings.TrimSpace(toolCallID)
	if cid == "" || statKey == "" || o.recordedToolPaths == nil {
		return false
	}
	_, ok := o.recordedToolPaths[toolPathKey{toolCallID: cid, canonPath: statKey}]
	return ok
}

func isObservedWriteToolName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "edit", "write", "edit_file", "write_file", "create_file", "multi_edit", "patch", "apply_patch":
		return true
	default:
		return false
	}
}

func (o *FileObserver) hasPendingPreSnap(toolCallID, statKey string) bool {
	if o == nil || len(o.pendingPreSnaps) == 0 || statKey == "" {
		return false
	}
	cid := strings.TrimSpace(toolCallID)
	if cid != "" {
		for _, s := range o.pendingPreSnaps[cid] {
			if cmp.Or(workspace.Canonical(s.CanonPath), s.CanonPath) == statKey && s.Warning == "" {
				return true
			}
		}
		return false
	}
	for _, list := range o.pendingPreSnaps {
		for _, s := range list {
			if cmp.Or(workspace.Canonical(s.CanonPath), s.CanonPath) == statKey && s.Warning == "" {
				return true
			}
		}
	}
	return false
}

func (o *FileObserver) takePendingPreSnap(toolCallID, statKey string) (filechanges.PreWriteSnapshot, bool) {
	if o == nil || len(o.pendingPreSnaps) == 0 || statKey == "" {
		return filechanges.PreWriteSnapshot{}, false
	}
	popFrom := func(cid string) (filechanges.PreWriteSnapshot, bool) {
		list := o.pendingPreSnaps[cid]
		for i, s := range list {
			if cmp.Or(workspace.Canonical(s.CanonPath), s.CanonPath) == statKey {
				rest := append(list[:i], list[i+1:]...)
				if len(rest) == 0 {
					delete(o.pendingPreSnaps, cid)
				} else {
					o.pendingPreSnaps[cid] = rest
				}
				return s, true
			}
		}
		return filechanges.PreWriteSnapshot{}, false
	}
	if cid := strings.TrimSpace(toolCallID); cid != "" {
		return popFrom(cid)
	}
	for cid := range o.pendingPreSnaps {
		if s, ok := popFrom(cid); ok {
			return s, true
		}
	}
	return filechanges.PreWriteSnapshot{}, false
}

func popPreSnapByKey(snaps *[]filechanges.PreWriteSnapshot, statKey string) (filechanges.PreWriteSnapshot, bool) {
	if snaps == nil || statKey == "" {
		return filechanges.PreWriteSnapshot{}, false
	}
	list := *snaps
	for i, s := range list {
		if cmp.Or(workspace.Canonical(s.CanonPath), s.CanonPath) == statKey {
			*snaps = append(list[:i], list[i+1:]...)
			return s, true
		}
	}
	return filechanges.PreWriteSnapshot{}, false
}

// RecordToolStartIfNeeded 在非 Git 目录下为 edit/write 类工具提前采样写前磁盘状态。
func (o *FileObserver) RecordToolStartIfNeeded(call llm.Content) {
	if o == nil || o.gitObserved || o.fcMgr == nil || call.ID == "" || !isObservedWriteToolName(call.Name) {
		return
	}
	paths := filechanges.ExtractObservedToolPaths(call.Input)
	if len(paths) == 0 {
		return
	}
	if o.pendingPreSnaps == nil {
		o.pendingPreSnaps = map[string][]filechanges.PreWriteSnapshot{}
	}
	existing := o.pendingPreSnaps[call.ID]
	seen := make(map[string]bool, len(existing))
	for _, s := range existing {
		seen[s.CanonPath] = true
	}
	for _, rawPath := range paths {
		if o.pendingPreCount >= filechanges.MaxObservedFiles {
			break
		}
		snap := filechanges.CaptureObservedPreWrite(o.cwd, o.dataDir, rawPath)
		if snap.CanonPath == "" || seen[snap.CanonPath] {
			continue
		}
		if snap.Before != nil && o.pendingPreBytes+int64(len(*snap.Before)) > filechanges.MaxObservedTotalBytes {
			snap.Before = nil
			snap.Warning = "本回合写前快照总大小超过上限，未保存快照"
		}
		seen[snap.CanonPath] = true
		existing = append(existing, snap)
		o.pendingPreCount++
		if snap.Before != nil {
			o.pendingPreBytes += int64(len(*snap.Before))
		}
	}
	if len(existing) > 0 {
		o.pendingPreSnaps[call.ID] = existing
	}
}

// RecordFileWillWrite 处理 v2.2 file_will_write 事件：在非 Git 目录下预先采样目标文件写前状态。
func (o *FileObserver) RecordFileWillWrite(ev pluginapi.EngineTurnEvent) {
	if o == nil || o.gitObserved || o.fcMgr == nil || strings.TrimSpace(ev.DiffPath) == "" {
		return
	}
	if o.pendingFileWrites == nil {
		o.pendingFileWrites = map[string]pendingFileWrite{}
	}
	canon := workspace.ExpandAndAbs(o.cwd, strings.TrimSpace(ev.DiffPath))
	if canon == "" {
		return
	}
	key := cmp.Or(workspace.Canonical(canon), canon)
	if ev.PreImageState == pluginapi.EngineFilePreImageUnknown {
		// 若此前已通过 tool_start 或更早的 file_will_write 采样到有效写前磁盘快照，绝不用 unknown 覆盖破坏。
		if existing, exists := o.pendingFileWrites[key]; exists && !existing.unknown {
			return
		}
		if o.hasPendingPreSnap(ev.ToolCallID, key) {
			return
		}
		o.pendingFileWrites[key] = pendingFileWrite{state: ev.PreImageState, unknown: true}
		return
	}
	if existing, exists := o.pendingFileWrites[key]; (exists && !existing.unknown) || o.pendingPreCount >= filechanges.MaxObservedFiles {
		return
	}
	snap := filechanges.CaptureObservedPreWrite(o.cwd, o.dataDir, strings.TrimSpace(ev.DiffPath))
	switch ev.PreImageState {
	case pluginapi.EngineFilePreImageMissing:
		snap.Before, snap.BeforeStat, snap.Existed = nil, nil, false
	case pluginapi.EngineFilePreImageEmpty:
		empty := ""
		snap.Before = &empty
		snap.Existed = true
	}
	if snap.Before != nil && o.pendingPreBytes+int64(len(*snap.Before)) > filechanges.MaxObservedTotalBytes {
		snap.Before = nil
		snap.Warning = "本回合写前快照总大小超过上限，未保存快照"
	}
	o.pendingPreCount++
	if snap.Before != nil {
		o.pendingPreBytes += int64(len(*snap.Before))
	}
	o.pendingFileWrites[key] = pendingFileWrite{snap: snap, state: ev.PreImageState}
}

// RecordFileChanged 处理 v2.2 file_changed 事件，严格区分 missing/empty/present/deleted/unknown 五态；
// 非 Git 下遇到 unknown 前像的黑盒写入绝不伪造快照，而是诚实标注不支持自动快照撤回。
func (o *FileObserver) RecordFileChanged(ev pluginapi.EngineTurnEvent) {
	if o == nil || o.gitObserved || o.fcMgr == nil || o.fcMgr.Store == nil {
		return
	}
	rawPath := strings.TrimSpace(ev.DiffPath)
	if rawPath == "" {
		return
	}
	if o.lastAfterStatByPath == nil {
		o.lastAfterStatByPath = map[string]*filechanges.FileIdentity{}
	}
	canon := workspace.ExpandAndAbs(o.cwd, rawPath)
	statKey := cmp.Or(workspace.Canonical(canon), canon)
	if !o.claimToolPath(ev.ToolCallID, statKey) {
		return
	}
	pending, hasPending := o.pendingFileWrites[statKey]
	if hasPending {
		delete(o.pendingFileWrites, statKey)
	}
	if !hasPending || pending.unknown {
		if pre, ok := o.takePendingPreSnap(ev.ToolCallID, statKey); ok {
			pending = pendingFileWrite{snap: pre, state: pluginapi.EngineFilePreImagePresent}
			hasPending = true
		}
	}
	if ref := o.recordEventChange(rawPath, canon, statKey, ev.DiffOld, ev.DiffNew, ev.PreImageState, pending, hasPending); ref != nil {
		o.nonGitRefs = append(o.nonGitRefs, ref)
	}
}

// RecordToolResultIfNeeded 在非 Git 目录下捕获 tool_done 携带的 DiffPath/PreImageState 或 tool_start 写前采样。
func (o *FileObserver) RecordToolResultIfNeeded(tr llm.Content, preState pluginapi.EngineFilePreImageState) {
	if o == nil || o.gitObserved {
		return
	}
	var preSnaps []filechanges.PreWriteSnapshot
	if o.pendingPreSnaps != nil && tr.ToolUseID != "" {
		preSnaps = o.pendingPreSnaps[tr.ToolUseID]
		delete(o.pendingPreSnaps, tr.ToolUseID)
	}
	if tr.IsError {
		return
	}
	if o.lastAfterStatByPath == nil {
		o.lastAfterStatByPath = map[string]*filechanges.FileIdentity{}
	}
	var explicitCanon string
	callID := strings.TrimSpace(tr.ToolUseID)
	if rawPath := strings.TrimSpace(tr.DiffPath); rawPath != "" && (preState != "" || tr.DiffOld != "" || tr.DiffNew != "") {
		explicitCanon = workspace.ExpandAndAbs(o.cwd, rawPath)
		statKey := cmp.Or(workspace.Canonical(explicitCanon), explicitCanon)
		if o.claimToolPath(callID, statKey) {
			pending, hasPending := o.pendingFileWrites[statKey]
			if hasPending {
				delete(o.pendingFileWrites, statKey)
			}
			if !hasPending || pending.unknown {
				if pre, ok := popPreSnapByKey(&preSnaps, statKey); ok {
					pending = pendingFileWrite{snap: pre, state: pluginapi.EngineFilePreImagePresent}
					hasPending = true
				}
			}
			if ref := o.recordEventChange(rawPath, explicitCanon, statKey, tr.DiffOld, tr.DiffNew, preState, pending, hasPending); ref != nil {
				o.nonGitRefs = append(o.nonGitRefs, ref)
			}
		}
	}
	for _, pre := range preSnaps {
		preKey := cmp.Or(workspace.Canonical(pre.CanonPath), pre.CanonPath)
		if (explicitCanon != "" && pre.CanonPath == explicitCanon) || o.hasClaimedToolPath(callID, preKey) {
			continue
		}
		o.claimToolPath(callID, preKey)
		if ref := filechanges.CommitObservedToolWrite(o.fcMgr, o.sessionID, o.cwd, o.dataDir, pre, o.lastAfterStatByPath); ref != nil {
			o.nonGitRefs = append(o.nonGitRefs, ref)
		}
	}
}

func (o *FileObserver) recordEventChange(
	rawPath, canon, statKey, diffOld, diffNew string,
	state pluginapi.EngineFilePreImageState,
	pending pendingFileWrite, hasPending bool,
) *llm.FileChangeRef {
	disp := filepath.ToSlash(workspace.DisplayPath(o.cwd, canon))
	if state == pluginapi.EngineFilePreImageUnknown {
		if !hasPending || pending.unknown || pending.snap.Warning != "" {
			return &llm.FileChangeRef{Warning: fmt.Sprintf("%s 写前状态未知（非 Git 黑盒写入），不支持自动快照撤回", disp)}
		}
		return filechanges.CommitObservedToolWrite(o.fcMgr, o.sessionID, o.cwd, o.dataDir, pending.snap, o.lastAfterStatByPath)
	}
	if hasPending && !pending.unknown && state == "" {
		return filechanges.CommitObservedToolWrite(o.fcMgr, o.sessionID, o.cwd, o.dataDir, pending.snap, o.lastAfterStatByPath)
	}
	if warn := validateEngineSnapshotPath(o.cwd, o.dataDir, rawPath, canon); warn != "" {
		return &llm.FileChangeRef{Warning: warn}
	}
	beforeStat := o.lastAfterStatByPath[statKey]
	if hasPending && !pending.unknown && pending.snap.BeforeStat != nil {
		beforeStat = pending.snap.BeforeStat
	}

	hasValidPendingSnap := hasPending && !pending.unknown && pending.snap.Warning == "" && pending.snap.CanonPath != ""
	switch state {
	case pluginapi.EngineFilePreImageMissing:
		if hasValidPendingSnap {
			after, warn := readVerifiedDiskContent(canon, "", false)
			if warn != "" {
				return &llm.FileChangeRef{Warning: warn}
			}
			return o.commitNonGitWrite(canon, statKey, nil, nil, after)
		}
		after, warn := readVerifiedAfter(canon, diffNew)
		if warn != "" {
			return &llm.FileChangeRef{Warning: warn}
		}
		return o.commitNonGitWrite(canon, statKey, nil, nil, after)
	case pluginapi.EngineFilePreImageEmpty:
		if hasValidPendingSnap {
			after, warn := readVerifiedDiskContent(canon, "", false)
			if warn != "" {
				return &llm.FileChangeRef{Warning: warn}
			}
			empty := ""
			return o.commitNonGitWrite(canon, statKey, &empty, beforeStat, after)
		}
		after, warn := readVerifiedAfter(canon, diffNew)
		if warn != "" {
			return &llm.FileChangeRef{Warning: warn}
		}
		empty := ""
		return o.commitNonGitWrite(canon, statKey, &empty, beforeStat, after)
	case pluginapi.EngineFilePreImageDeleted:
		return o.recordDeletedOrEmptiedChange(canon, statKey, disp, diffOld, diffNew, beforeStat, pending, hasPending)
	case pluginapi.EngineFilePreImagePresent:
		// 已有宿主写前磁盘快照（≤ 2 MiB）时优先直接与当前磁盘核验提交，
		// 避免 256 KiB Diff 截断或局部片段 Diff 反杀本可精确还原的有效快照。
		if hasPending && !pending.unknown {
			return filechanges.CommitObservedToolWrite(o.fcMgr, o.sessionID, o.cwd, o.dataDir, pending.snap, o.lastAfterStatByPath)
		}
		if diffOld == "" {
			return &llm.FileChangeRef{Warning: fmt.Sprintf("%s 缺少写前内容，不支持自动快照撤回", disp)}
		}
		if warn := validateDiffText(diffOld); warn != "" {
			return &llm.FileChangeRef{Warning: warn}
		}
		after, warn := readVerifiedAfter(canon, diffNew)
		if warn != "" {
			return &llm.FileChangeRef{Warning: warn}
		}
		oldCopy := diffOld
		return o.commitNonGitWrite(canon, statKey, &oldCopy, beforeStat, after)
	default:
		if hasValidPendingSnap {
			return filechanges.CommitObservedToolWrite(o.fcMgr, o.sessionID, o.cwd, o.dataDir, pending.snap, o.lastAfterStatByPath)
		}
		return RecordNonGitEngineDiffWithStats(o.fcMgr, o.sessionID, o.cwd, o.dataDir, rawPath, diffOld, diffNew, o.lastAfterStatByPath)
	}
}

func (o *FileObserver) recordDeletedOrEmptiedChange(
	canon, statKey, disp, diffOld, diffNew string,
	beforeStat *filechanges.FileIdentity,
	pending pendingFileWrite, hasPending bool,
) *llm.FileChangeRef {
	var beforePtr *string
	switch {
	case hasPending && !pending.unknown && pending.snap.Before != nil:
		cp := *pending.snap.Before
		beforePtr = &cp
	case diffOld != "":
		if warn := validateDiffText(diffOld); warn != "" {
			return &llm.FileChangeRef{Warning: warn}
		}
		cp := diffOld
		beforePtr = &cp
	case hasPending && !pending.unknown && pending.state == pluginapi.EngineFilePreImageEmpty:
		empty := ""
		beforePtr = &empty
	default:
		return &llm.FileChangeRef{Warning: fmt.Sprintf("%s 删除/清空前内容未知，不支持自动快照撤回", disp)}
	}
	if _, err := os.Lstat(canon); os.IsNotExist(err) {
		ref := recordDeletedEngineFile(o.fcMgr, o.sessionID, o.cwd, canon, beforePtr, beforeStat)
		if ref != nil && len(ref.IDs) > 0 {
			o.lastAfterStatByPath[statKey] = nil
		}
		return ref
	}
	after, warn := readVerifiedAfter(canon, diffNew)
	if warn != "" {
		return &llm.FileChangeRef{Warning: warn}
	}
	return o.commitNonGitWrite(canon, statKey, beforePtr, beforeStat, after)
}

func (o *FileObserver) commitNonGitWrite(canon, statKey string, before *string, beforeStat *filechanges.FileIdentity, after string) *llm.FileChangeRef {
	ref := o.fcMgr.RecordAfterToolWrite(o.sessionID, o.cwd, canon, before, beforeStat, after, "")
	if ref != nil && len(ref.IDs) == 1 && o.lastAfterStatByPath != nil {
		if rec, err := o.fcMgr.Store.Load(o.sessionID, ref.IDs[0]); err == nil {
			o.lastAfterStatByPath[statKey] = rec.AfterStat
		}
	}
	return ref
}

// Finish 结束工作区观测、将观测到的变更升级为带磁盘身份校验的可撤回快照，并与非 Git 快照合并返回。
func (o *FileObserver) Finish(ctx context.Context) *llm.FileChangeRef {
	if o == nil || o.finished {
		return nil
	}
	o.finished = true
	var refs []*llm.FileChangeRef
	if o.cmdObs != nil {
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), engineObsFinishLimit)
		rawRef := o.cmdObs.Finish(finishCtx)
		cancel()
		o.cmdObs = nil
		if promoted := promoteObservedFileChanges(o.fcMgr, o.sessionID, o.cwd, rawRef); promoted != nil {
			refs = append(refs, promoted)
		}
	}
	o.clearPendingState()
	refs = append(refs, o.nonGitRefs...)
	return mergeFileChangeRefs(refs...)
}
