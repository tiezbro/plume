// command.go 实现非只读 bash 命令执行前后工作区变更观测（复用 gitutil 强隔离只读 Git，严格遵守 200 文件 / 2MiB / 16MiB / 二进制 / 密钥降级上限）。
package filechanges

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"plume/internal/core/llm"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/gitutil"
)

// MaxObservedFiles 等常量限定单次外部命令观测可追踪的文件数、单文件体积与总字节数上限。
const (
	MaxObservedFiles      = 200
	MaxObservedFileBytes  = 2 * 1024 * 1024  // 2 MiB
	MaxObservedTotalBytes = 16 * 1024 * 1024 // 16 MiB
)

type snapshotEntry struct {
	content *string
	raw     []byte // 图片采样时的原始字节；nil 表示不存在
	isImage bool
	skipped string // 非空表示因超限/二进制/密钥跳过采样
	warn    string // 仅在命令前后确认该路径确有改动时再上报，避免无关脏 .env/大文件污染整轮交付卡
	stat    *FileIdentity
}

// CommandObserver 持有一次非只读命令启动前的隔离工作区快照与 ChangeLock 占位释放器。
type CommandObserver struct {
	store     *Store
	sessionID string
	cwd       string
	repoRoot  string
	headSHA   string // 启动前固定的 HEAD 提交哈希，空串表示尚未有首次提交
	dataDir   string
	release   func()
	before    map[string]snapshotEntry
	warnings  []string
	active    bool
}

// BeginCommandObservation 在非只读 bash 命令运行前占位并拍下当前 Git 脏区快照（非 Git 仓库安全跳过不阻塞）。
func (m *Manager) BeginCommandObservation(ctx context.Context, sessionID, cwd, dataDir string) (*CommandObserver, error) {
	if m == nil || strings.TrimSpace(cwd) == "" {
		return nil, nil
	}
	release, err := m.Lock.BeginMutation()
	if err != nil {
		return nil, err
	}
	obs := &CommandObserver{
		store:     m.Store,
		sessionID: sessionID,
		cwd:       workspace.Canonical(cwd),
		dataDir:   dataDir,
		release:   release,
		before:    map[string]snapshotEntry{},
	}
	repoRoot, ok := gitRepoTopLevel(ctx, obs.cwd)
	if !ok {
		return obs, nil
	}
	obs.repoRoot = repoRoot
	obs.headSHA = gitRepoHeadSHA(ctx, obs.repoRoot)
	obs.active = true
	paths, ok := listDirtyGitPaths(ctx, obs.repoRoot, obs.cwd, obs.headSHA)
	if !ok {
		obs.active = false
		return obs, nil
	}
	if len(paths) > MaxObservedFiles {
		obs.warnings = append(obs.warnings, fmt.Sprintf("命令执行前已有超过 %d 个未提交改动文件，本次命令变更未完整记录", MaxObservedFiles))
		obs.active = false
		return obs, nil
	}
	var total int64
	for _, rel := range paths {
		abs := filepath.Join(obs.repoRoot, filepath.FromSlash(rel))
		entry, bytesRead, warn := sampleFileForObservation(obs.repoRoot, abs, dataDir)
		entry.warn = warn
		total += bytesRead
		if total > MaxObservedTotalBytes {
			obs.warnings = append(obs.warnings, "命令执行前改动内容总量超过 16 MiB，本次命令变更未完整记录")
			obs.active = false
			return obs, nil
		}
		obs.before[rel] = entry
	}
	return obs, nil
}

// IsActive 返回本次命令观测是否处于有效 Git 脏区采样状态（非 Git 目录或超限降级时返回 false）。
func (o *CommandObserver) IsActive() bool {
	return o != nil && o.active
}

// Finish 在命令彻底退出后对比前后快照、写入 SourceCommand 记录并释放全局 ChangeLock。
func (o *CommandObserver) Finish(ctx context.Context) *llm.FileChangeRef {
	if o == nil {
		return nil
	}
	defer func() {
		if o.release != nil {
			o.release()
			o.release = nil
		}
	}()
	if !o.active {
		if len(o.warnings) > 0 {
			return &llm.FileChangeRef{Warning: strings.Join(dedupStrings(o.warnings), "；")}
		}
		return nil
	}

	afterPaths, ok := listDirtyGitPaths(ctx, o.repoRoot, o.cwd, o.headSHA)
	if !ok {
		return nil
	}
	if len(afterPaths) > MaxObservedFiles {
		o.warnings = append(o.warnings, fmt.Sprintf("命令执行后涉及超过 %d 个改动文件，变更未完整记录", MaxObservedFiles))
		return &llm.FileChangeRef{Warning: strings.Join(dedupStrings(o.warnings), "；")}
	}

	allRel := map[string]bool{}
	for k := range o.before {
		allRel[k] = true
	}
	for _, k := range afterPaths {
		allRel[k] = true
	}

	var ref llm.FileChangeRef
	var total int64
	for rel := range allRel {
		abs := filepath.Join(o.repoRoot, filepath.FromSlash(rel))
		beforeEnt, hadBefore := o.before[rel]
		afterEnt, afterBytes, afterWarn := sampleFileForObservation(o.repoRoot, abs, o.dataDir)
		if hadBefore && beforeEnt.skipped != "" {
			// 启动前即已脏的跳过文件（如 .env/大文件/二进制）：仅在磁盘身份发生变化时才报告未完整记录警告。
			if beforeEnt.skipped != afterEnt.skipped || !sameIdentity(beforeEnt.stat, afterEnt.stat) {
				if afterWarn != "" {
					o.warnings = append(o.warnings, afterWarn)
				} else if beforeEnt.warn != "" {
					o.warnings = append(o.warnings, beforeEnt.warn)
				}
			}
			continue
		}
		if !hadBefore {
			// 启动前未修改的文件：从固定命令前 HEAD 提交取原文或图片字节（若当时不存在则视作新建 nil）。
			headEnt, headBytes, headWarn := readGitHeadContent(ctx, o.repoRoot, o.headSHA, rel, abs, o.dataDir)
			if headWarn != "" {
				o.warnings = append(o.warnings, headWarn)
				continue
			}
			beforeEnt = headEnt
			total += headBytes
		}
		if afterWarn != "" {
			o.warnings = append(o.warnings, afterWarn)
			continue
		}
		if afterEnt.skipped != "" {
			continue
		}
		total += afterBytes
		if total > MaxObservedTotalBytes {
			o.warnings = append(o.warnings, "命令变更总量超过 16 MiB，其余改动未完整记录")
			break
		}
		var (
			id  string
			err error
		)
		if beforeEnt.isImage || afterEnt.isImage || IsPreviewableImagePath(abs) {
			beforeRaw := snapshotEntryBytes(beforeEnt)
			afterRaw := snapshotEntryBytes(afterEnt)
			if equalBytesPtr(beforeRaw, afterRaw) {
				continue
			}
			id, err = o.store.RecordImage(o.sessionID, abs, beforeRaw, afterRaw, SourceCommand, beforeEnt.stat, afterEnt.stat)
		} else {
			if equalStrPtr(beforeEnt.content, afterEnt.content) {
				continue
			}
			id, err = o.store.Record(o.sessionID, abs, beforeEnt.content, afterEnt.content, SourceCommand, beforeEnt.stat, afterEnt.stat)
		}
		if err != nil {
			o.warnings = append(o.warnings, "保存命令文件快照失败")
			continue
		}
		if id != "" {
			ref.IDs = append(ref.IDs, id)
			ref.Paths = append(ref.Paths, filepath.ToSlash(workspace.DisplayPath(o.cwd, abs)))
		}
	}
	if len(o.warnings) > 0 {
		ref.Warning = strings.Join(dedupStrings(o.warnings), "；")
	}
	if len(ref.IDs) == 0 && ref.Warning == "" {
		return nil
	}
	return &ref
}

func gitRepoTopLevel(ctx context.Context, dir string) (string, bool) {
	out, err := gitutil.RunSafeReadLimited(ctx, dir, 4096, "rev-parse", "--show-toplevel")
	top := strings.TrimSpace(out)
	if err != nil || top == "" {
		return "", false
	}
	return workspace.Canonical(top), true
}

func gitRepoHeadSHA(ctx context.Context, repoRoot string) string {
	out, err := gitutil.RunSafeReadLimited(ctx, repoRoot, 256, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// listDirtyGitPaths 统一在仓库根目录 repoRoot 基于固定命令前 headSHA 执行 diff 与 ls-files，并过滤至 cwd 目录内。
func listDirtyGitPaths(ctx context.Context, repoRoot, cwd, headSHA string) ([]string, bool) {
	seen := map[string]bool{}
	var out []string
	addNullList := func(raw string) {
		for _, item := range strings.Split(raw, "\x00") {
			if item == "" || seen[item] {
				continue
			}
			abs := filepath.Join(repoRoot, filepath.FromSlash(item))
			if cwd != "" && !workspace.WithinOrIs(cwd, abs) {
				continue
			}
			seen[item] = true
			out = append(out, item)
		}
	}
	var tracked string
	var err error
	if headSHA != "" {
		tracked, err = gitutil.RunSafeReadLimited(ctx, repoRoot, 4*1024*1024,
			"diff", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all", headSHA, "--")
	} else {
		// 尚无 HEAD（空仓库初始提交前）回落列出已暂存文件。
		tracked, err = gitutil.RunSafeReadLimited(ctx, repoRoot, 4*1024*1024, "ls-files", "--cached", "-z")
	}
	if err != nil {
		return nil, false
	}
	addNullList(tracked)
	untracked, err := gitutil.RunSafeReadLimited(ctx, repoRoot, 4*1024*1024, "ls-files", "--others", "--exclude-standard", "-z")
	if err == nil {
		addNullList(untracked)
	}
	return out, true
}

func sampleFileForObservation(repoRoot, abs, dataDir string) (snapshotEntry, int64, string) {
	if repoRoot != "" && !verifyNoSymlinkAncestors(repoRoot, abs) {
		return snapshotEntry{skipped: "nonregular"}, 0, "涉及符号链接或非普通文件，未保存快照"
	}
	id, _ := statFileIdentity(abs)
	canon := workspace.Canonical(abs)
	if workspace.IsSecretPath(abs) || workspace.IsSecretPath(canon) ||
		(dataDir != "" && (workspace.IsDataDirPath(dataDir, abs) || workspace.IsDataDirPath(dataDir, canon))) {
		return snapshotEntry{skipped: "secret", stat: id}, 0, "涉及敏感凭据文件，未保存快照"
	}
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return snapshotEntry{content: nil}, 0, ""
		}
		return snapshotEntry{skipped: "err", stat: id}, 0, ""
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return snapshotEntry{skipped: "nonregular", stat: id}, 0, "涉及符号链接或非普通文件，未保存快照"
	}
	if info.Size() > MaxObservedFileBytes {
		return snapshotEntry{skipped: "large", stat: id}, 0, "涉及超过 2 MiB 的大文件，未保存快照"
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return snapshotEntry{skipped: "err", stat: id}, 0, ""
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		if IsPreviewableImagePath(abs) {
			return snapshotEntry{raw: raw, isImage: true, stat: id}, int64(len(raw)), ""
		}
		return snapshotEntry{skipped: "binary", stat: id}, 0, "涉及二进制文件，未保存快照"
	}
	if IsPreviewableImagePath(abs) {
		return snapshotEntry{raw: raw, isImage: true, stat: id}, int64(len(raw)), ""
	}
	s := string(raw)
	return snapshotEntry{content: &s, stat: id}, int64(len(raw)), ""
}

func snapshotEntryBytes(ent snapshotEntry) []byte {
	if ent.isImage {
		return ent.raw
	}
	if ent.content == nil {
		return nil
	}
	return []byte(*ent.content)
}

func readGitHeadContent(ctx context.Context, dir, headSHA, rel, abs, dataDir string) (snapshotEntry, int64, string) {
	if headSHA == "" {
		return snapshotEntry{}, 0, ""
	}
	if workspace.IsSecretPath(abs) || (dataDir != "" && workspace.IsDataDirPath(dataDir, abs)) {
		return snapshotEntry{}, 0, "涉及敏感凭据文件，未保存快照"
	}
	// 先确认该路径在命令前 HEAD 提交中是否存在（--literal-pathspecs 避免文件名含通配符误匹配）。
	treeOut, err := gitutil.RunSafeReadLimited(ctx, dir, 64*1024, "--literal-pathspecs", "ls-tree", "-z", headSHA, "--", rel)
	if err != nil || strings.TrimSpace(treeOut) == "" {
		return snapshotEntry{}, 0, ""
	}
	if IsPreviewableImagePath(abs) {
		raw, err := gitutil.RunSafeReadLimited(ctx, dir, MaxObservedFileBytes+1, "cat-file", "blob", headSHA+":"+rel)
		if err != nil {
			return snapshotEntry{}, 0, "涉及超过 2 MiB 或不可读的历史文件，未保存快照"
		}
		if int64(len(raw)) > MaxObservedFileBytes {
			return snapshotEntry{}, 0, "涉及超过 2 MiB 的大文件，未保存快照"
		}
		b := []byte(raw)
		return snapshotEntry{raw: b, isImage: true}, int64(len(b)), ""
	}
	// 隔离视图已压空全部仓库外部过滤器，--filters 仅应用 Git 内置换行/编码转换，避免 CRLF 误报。
	raw, err := gitutil.RunSafeReadLimited(ctx, dir, MaxObservedFileBytes+1, "cat-file", "--filters", headSHA+":"+rel)
	if err != nil {
		return snapshotEntry{}, 0, "涉及超过 2 MiB 或不可读的历史文件，未保存快照"
	}
	if int64(len(raw)) > MaxObservedFileBytes {
		return snapshotEntry{}, 0, "涉及超过 2 MiB 的大文件，未保存快照"
	}
	if strings.IndexByte(raw, 0) >= 0 || !utf8.ValidString(raw) {
		return snapshotEntry{}, 0, "涉及二进制文件，未保存快照"
	}
	return snapshotEntry{content: &raw}, int64(len(raw)), ""
}
