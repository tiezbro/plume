// memory_store.go 实现用户全局记忆与项目双源记忆（learned.md + MEMORY.md）的并发安全纯文件持久化、
// 3 开关配置读写、最后进提示词时间记录与带二次确认保护的删改能力。
package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"plume/internal/infra/redact"
)

const (
	rootDirName      = "memory"
	settingsFileName = "settings.json"
	userJSONName     = "user.json"
	userMDName       = "USER_MEMORY.md"
	projectsDirName  = "projects"
	learnedFileName  = "learned.md"
	summaryFileName  = "MEMORY.md"
	projectMetaName  = "meta.json"
)

// Store 统一管理用户记忆、项目双源记忆（工作树自动归属主仓）、开关配置与会话级冻结快照。
type Store struct {
	mu           sync.Mutex
	rootDir      string
	clock        Clock
	frozen       map[string]SessionSnapshot
	projectEpoch map[string]uint64
	homeDir      string
	writeFile    func(path string, data []byte, perm os.FileMode) error
}

func (s *Store) writeAtomic(path string, data []byte, perm os.FileMode) error {
	if s.writeFile != nil {
		return s.writeFile(path, data, perm)
	}
	return atomicWriteFile(path, data, perm)
}

// NewStore 在 dataDir/memory 下创建记忆存储实例；clock 为空时默认使用 time.Now。
func NewStore(dataDir string, clock Clock) *Store {
	if clock == nil {
		clock = time.Now
	}
	home, _ := os.UserHomeDir() // 读取家目录仅用于可选路径脱敏，失败时退化为空串。
	return &Store{
		rootDir:      filepath.Join(filepath.Clean(dataDir), rootDirName),
		clock:        clock,
		frozen:       make(map[string]SessionSnapshot),
		projectEpoch: make(map[string]uint64),
		homeDir:      home,
	}
}

func (s *Store) projectEpochLocked(canonicalProject string) uint64 {
	return s.projectEpoch[ProjectStorageKey(canonicalProject)]
}

func (s *Store) bumpProjectEpochLocked(canonicalProject string) {
	if s.projectEpoch == nil {
		s.projectEpoch = make(map[string]uint64)
	}
	key := ProjectStorageKey(canonicalProject)
	s.projectEpoch[key]++
}

// RootDir 返回记忆存储根目录（`<dataDir>/memory`）。
func (s *Store) RootDir() string { return s.rootDir }

// UserMemoryFilePath 返回渲染后的用户记忆只读 Markdown 文件路径（供上下文用量「记忆文件」点击打开）。
func (s *Store) UserMemoryFilePath() string {
	return filepath.Join(s.rootDir, userMDName)
}

// ProjectDir 返回指定工作目录归属主仓后对应的项目记忆目录。
func (s *Store) ProjectDir(projectCWD string) (canonical string, dir string, err error) {
	canonical = ResolveCanonicalProject(projectCWD)
	if canonical == "" {
		return "", "", ErrProjectRequired
	}
	return canonical, filepath.Join(s.rootDir, projectsDirName, ProjectStorageKey(canonical)), nil
}

// Settings 读取 3 个独立开关与整理模型设置；文件不存在时返回默认值（自动总结默认关）。
func (s *Store) Settings() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readSettingsLocked()
}

// SaveSettings 原子保存 3 开关配置，并使既有会话快照在下一次请求重新读取。
func (s *Store) SaveSettings(cfg Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.MarshalIndent(cfg, "", "\t")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if err := atomicWriteFile(filepath.Join(s.rootDir, settingsFileName), raw, 0o600); err != nil {
		return err
	}
	clear(s.frozen)
	return nil
}

// ListUserEntries 返回全部用户全局记忆条目。
func (s *Store) ListUserEntries() ([]UserEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.readUserEntriesLocked()
	if err != nil {
		return nil, err
	}
	out := make([]UserEntry, len(entries))
	copy(out, entries)
	return out, nil
}

// AddUserEntry 添加一条用户全局记忆（自动经 redact.Text 脱敏并防重），保存后使会话下一次请求生效。
func (s *Store) AddUserEntry(content string) (UserEntry, error) {
	cleaned := strings.TrimSpace(redact.Text(content))
	if cleaned == "" {
		return UserEntry{}, ErrEmptyEntry
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.readUserEntriesLocked()
	if err != nil {
		return UserEntry{}, err
	}
	normNew := normalizeMemoryKey(cleaned)
	for _, e := range entries {
		if normalizeMemoryKey(e.Content) == normNew {
			return e, nil
		}
	}
	now := s.clock().UnixMilli()
	entry := UserEntry{
		ID:        newEntryID(),
		Content:   cleaned,
		CreatedAt: now,
		UpdatedAt: now,
	}
	entries = append(entries, entry)
	if err := s.writeUserEntriesLocked(entries); err != nil {
		return UserEntry{}, err
	}
	clear(s.frozen)
	return entry, nil
}

// DeleteUserEntry 删除指定 ID 的用户记忆条目（需显式 confirmed=true），删后下一次请求生效。
func (s *Store) DeleteUserEntry(id string, confirmed bool) error {
	if !confirmed {
		return ErrConfirmationRequired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.readUserEntriesLocked()
	if err != nil {
		return err
	}
	next := make([]UserEntry, 0, len(entries))
	removed := false
	for _, e := range entries {
		if e.ID == id {
			removed = true
			continue
		}
		next = append(next, e)
	}
	if !removed {
		return fmt.Errorf("%w: user entry %s", ErrEntryNotFound, id)
	}
	if err := s.writeUserEntriesLocked(next); err != nil {
		return err
	}
	clear(s.frozen)
	return nil
}

// ClearUserEntries 单次加锁原子清空全部用户全局记忆（需显式 confirmed=true），
// 先校验现存 user.json（损坏时报错不覆盖），写盘次数与条目数无关，清后下一次请求生效。
func (s *Store) ClearUserEntries(confirmed bool) error {
	if !confirmed {
		return ErrConfirmationRequired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.readUserEntriesLocked()
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		clear(s.frozen)
		return nil
	}
	// 先原子写空 user.json（权威事实源）并在成功后立即清冻结快照，
	// 避免后续 USER_MEMORY.md 写入失败时内存会话快照仍残留旧用户记忆。
	if err := s.writeAtomic(filepath.Join(s.rootDir, userJSONName), []byte("[]\n"), 0o600); err != nil {
		return err
	}
	clear(s.frozen)
	return s.writeAtomic(s.UserMemoryFilePath(), []byte{}, 0o600)
}

// LoadProjectMemory 加载指定工作区（自动归属主仓）下的双源项目记忆与元数据。
func (s *Store) LoadProjectMemory(projectCWD string) (ProjectMemory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadProjectMemoryLocked(projectCWD)
}

// PreviewProjectDelete 返回项目记忆删除前的数量统计，供 UI 二次确认弹窗展示。
func (s *Store) PreviewProjectDelete(projectCWD string) (DeletePreview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	users, err := s.readUserEntriesLocked()
	if err != nil {
		return DeletePreview{}, err
	}
	pm, err := s.loadProjectMemoryLocked(projectCWD)
	if err != nil {
		return DeletePreview{}, err
	}
	return DeletePreview{
		CanonicalProject: pm.CanonicalPath,
		UserCount:        len(users),
		LearnedCount:     len(pm.LearnedEntries),
		HasSummary:       strings.TrimSpace(pm.SummaryRaw) != "",
	}, nil
}

// DeleteLearnedEntry 按索引删除项目 `learned.md` 中的单条教训（需 confirmed=true），删后下一次请求生效。
func (s *Store) DeleteLearnedEntry(projectCWD string, index int, confirmed bool) error {
	if !confirmed {
		return ErrConfirmationRequired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pm, err := s.loadProjectMemoryLocked(projectCWD)
	if err != nil {
		return err
	}
	if index < 0 || index >= len(pm.LearnedEntries) {
		return fmt.Errorf("%w: learned index %d", ErrEntryNotFound, index)
	}
	next := make([]string, 0, len(pm.LearnedEntries)-1)
	for i, item := range pm.LearnedEntries {
		if i != index {
			next = append(next, item.Content)
		}
	}
	if err := writeLearnedEntriesFile(pm.LearnedPath, next); err != nil {
		return err
	}
	s.invalidateProjectFrozenLocked(pm.CanonicalPath)
	return nil
}

// ClearLearnedEntries 单次加锁原子清空指定项目的全部 `learned.md` 教训（保留 `MEMORY.md`，需 confirmed=true），
// 成功后推进项目记忆世代号并失效该项目冻结快照，避免在途自动总结写回陈旧状态。
func (s *Store) ClearLearnedEntries(projectCWD string, confirmed bool) error {
	if !confirmed {
		return ErrConfirmationRequired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pm, err := s.loadProjectMemoryLocked(projectCWD)
	if err != nil {
		return err
	}
	if err := writeLearnedEntriesFile(pm.LearnedPath, nil); err != nil {
		return err
	}
	s.bumpProjectEpochLocked(pm.CanonicalPath)
	s.invalidateProjectFrozenLocked(pm.CanonicalPath)
	return nil
}

// DiscardProjectSummary 丢弃后台自动总结生成的 `MEMORY.md`（保留 `learned.md`，需 confirmed=true）。
func (s *Store) DiscardProjectSummary(projectCWD string, confirmed bool) error {
	if !confirmed {
		return ErrConfirmationRequired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pm, err := s.loadProjectMemoryLocked(projectCWD)
	if err != nil {
		return err
	}
	if err := os.Remove(pm.SummaryPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.bumpProjectEpochLocked(pm.CanonicalPath)
	s.invalidateProjectFrozenLocked(pm.CanonicalPath)
	return nil
}

// ClearProjectMemory 清空指定主仓项目的全部记忆（`learned.md`、`MEMORY.md` 及元数据，需 confirmed=true）。
func (s *Store) ClearProjectMemory(projectCWD string, confirmed bool) error {
	if !confirmed {
		return ErrConfirmationRequired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	canonical, dir, err := s.ProjectDir(projectCWD)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.bumpProjectEpochLocked(canonical)
	s.invalidateProjectFrozenLocked(canonical)
	return nil
}

// ListProjects 列出所有已持久化项目记忆的主仓路径（按字典序）。
func (s *Store) ListProjects() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pdir := filepath.Join(s.rootDir, projectsDirName)
	entries, err := os.ReadDir(pdir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		meta, err := readProjectMetaFile(filepath.Join(pdir, e.Name(), projectMetaName))
		if err != nil || strings.TrimSpace(meta.CanonicalPath) == "" {
			continue
		}
		out = append(out, meta.CanonicalPath)
	}
	sort.Strings(out)
	return out, nil
}

func (s *Store) loadProjectMemoryLocked(projectCWD string) (ProjectMemory, error) {
	canonical, dir, err := s.ProjectDir(projectCWD)
	if err != nil {
		return ProjectMemory{}, err
	}
	learnedPath := filepath.Join(dir, learnedFileName)
	summaryPath := filepath.Join(dir, summaryFileName)
	metaPath := filepath.Join(dir, projectMetaName)

	learnedRaw, err := readOptionalText(learnedPath)
	if err != nil {
		return ProjectMemory{}, err
	}
	summaryRaw, err := readOptionalText(summaryPath)
	if err != nil {
		return ProjectMemory{}, err
	}
	meta, err := readProjectMetaFile(metaPath)
	if err != nil {
		return ProjectMemory{}, err
	}
	if meta.CanonicalPath == "" {
		meta.CanonicalPath = canonical
	}

	rawEntries := parseLearnedMarkdown(learnedRaw)
	entries := make([]LearnedEntry, len(rawEntries))
	for i, text := range rawEntries {
		var ts int64
		if meta.LearnedEntryPrompted != nil {
			ts = meta.LearnedEntryPrompted[normalizeMemoryKey(text)]
		}
		if ts == 0 {
			ts = meta.LearnedLastPromptedAt
		}
		entries[i] = LearnedEntry{
			Index:          i,
			Content:        text,
			LastPromptedAt: ts,
		}
	}

	return ProjectMemory{
		CanonicalPath:         canonical,
		StorageDir:            dir,
		LearnedPath:           learnedPath,
		SummaryPath:           summaryPath,
		LearnedRaw:            strings.TrimSpace(learnedRaw),
		LearnedEntries:        entries,
		SummaryRaw:            strings.TrimSpace(summaryRaw),
		LearnedLastPromptedAt: meta.LearnedLastPromptedAt,
		SummaryLastPromptedAt: meta.SummaryLastPromptedAt,
		LastSummarizedDay:     meta.LastSummarizedDay,
		LastSummarizedAt:      meta.LastSummarizedAt,
	}, nil
}
