package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock {
	return &fakeClock{now: t}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func makeFakeRepoWithWorktree(t *testing.T) (mainRepo, worktreeDir, submoduleDir string) {
	t.Helper()
	root := t.TempDir()
	mainRepo = filepath.Join(root, "main-repo")
	worktreeDir = filepath.Join(root, "wt-feature")
	submoduleDir = filepath.Join(mainRepo, "deps", "sub")

	mainGit := filepath.Join(mainRepo, ".git")
	wtGitMeta := filepath.Join(mainGit, "worktrees", "wt-feature")
	subGitMeta := filepath.Join(mainGit, "modules", "deps", "sub")

	for _, dir := range []string{mainGit, wtGitMeta, subGitMeta, worktreeDir, submoduleDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(wtGitMeta, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitMeta, "gitdir"), []byte(filepath.Join(worktreeDir, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeDir, ".git"), []byte("gitdir: "+wtGitMeta+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(submoduleDir, ".git"), []byte("gitdir: "+subGitMeta+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return mainRepo, worktreeDir, submoduleDir
}

func TestWorktreeResolvesToMainRepoButSubmoduleStaysDistinct(t *testing.T) {
	mainRepo, worktreeDir, submoduleDir := makeFakeRepoWithWorktree(t)

	gotMain := ResolveCanonicalProject(mainRepo)
	gotWT := ResolveCanonicalProject(worktreeDir)
	gotWTSub := ResolveCanonicalProject(filepath.Join(worktreeDir, "pkg", "api"))
	gotSub := ResolveCanonicalProject(submoduleDir)

	if gotMain == "" || gotWT != gotMain || gotWTSub != gotMain {
		t.Fatalf("worktree must map to main repo: main=%q wt=%q wtSub=%q", gotMain, gotWT, gotWTSub)
	}
	if gotSub == gotMain {
		t.Fatalf("submodule must not collapse into parent repo: sub=%q main=%q", gotSub, gotMain)
	}
}

func TestThreeSwitchesFreezeSnapshotAndLastPromptedAt(t *testing.T) {
	mainRepo, worktreeDir, _ := makeFakeRepoWithWorktree(t)
	clk := newFakeClock(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	store := NewStore(t.TempDir(), clk.Now)

	// 默认设置：用户开、项目开、自动总结默认关。
	cfg, err := store.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.UserEnabled || !cfg.ProjectEnabled || cfg.AutoSummarizeEnabled {
		t.Fatalf("unexpected default settings: %+v", cfg)
	}

	// 添加用户记忆与工作树中的 learn 教训（应归属主仓）。
	u1, err := store.AddUserEntry("始终使用中文回复并保持简洁")
	if err != nil {
		t.Fatal(err)
	}
	lr, err := store.Learn(LearnInput{
		ProjectCWD: worktreeDir,
		Entry:      "所有 Go 命令必须显式设置 GOWORK=off",
	})
	if err != nil || !lr.Changed || lr.CanonicalProject != ResolveCanonicalProject(mainRepo) {
		t.Fatalf("Learn in worktree failed: res=%+v err=%v", lr, err)
	}

	// 首轮加载并冻结快照，记录最后进提示词时间。
	snap1, err := store.SnapshotForSession("sess-1", mainRepo)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap1.UserEntries) != 1 || !strings.Contains(snap1.LearnedRaw, "GOWORK=off") {
		t.Fatalf("unexpected initial snapshot: %+v", snap1)
	}
	if snap1.UserEntries[0].LastPromptedAt != clk.Now().UnixMilli() {
		t.Fatalf("expected LastPromptedAt=%d, got %d", clk.Now().UnixMilli(), snap1.UserEntries[0].LastPromptedAt)
	}
	sec := FormatPromptSection(snap1)
	if !strings.Contains(sec.Text, "<memory>") || len(sec.Files) != 2 {
		t.Fatalf("unexpected prompt section: %+v", sec)
	}

	// 会话中途 learn 新条目不立即打破冻结快照。
	clk.Advance(2 * time.Minute)
	if _, err := store.Learn(LearnInput{ProjectCWD: mainRepo, Entry: "单文件禁止超过 400 行"}); err != nil {
		t.Fatal(err)
	}
	snapFrozen, err := store.SnapshotForSession("sess-1", mainRepo)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snapFrozen.LearnedRaw, "400 行") {
		t.Fatalf("session snapshot must stay frozen during active session")
	}

	// 压缩/撤回触发 InvalidateSession 后重新读取最新记忆并刷新最后进提示词时间。
	store.InvalidateSession("sess-1")
	snapReloaded, err := store.SnapshotForSession("sess-1", mainRepo)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snapReloaded.LearnedRaw, "400 行") {
		t.Fatalf("expected reloaded snapshot after InvalidateSession: %+v", snapReloaded)
	}
	pm, err := store.LoadProjectMemory(mainRepo)
	if err != nil || pm.LearnedLastPromptedAt != clk.Now().UnixMilli() {
		t.Fatalf("expected updated LearnedLastPromptedAt=%d, got %+v err=%v", clk.Now().UnixMilli(), pm, err)
	}

	// 关闭项目记忆后：隐藏 learn 工具、拒绝 Learn 调用、不再读取项目记忆。
	cfg.ProjectEnabled = false
	if err := store.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	expose, err := store.ShouldExposeLearnTool(mainRepo)
	if err != nil || expose {
		t.Fatalf("learn tool must be hidden when project memory is disabled: expose=%v err=%v", expose, err)
	}
	if _, err := store.Learn(LearnInput{ProjectCWD: mainRepo, Entry: "should fail"}); !errors.Is(err, ErrProjectMemoryDisabled) {
		t.Fatalf("expected ErrProjectMemoryDisabled, got %v", err)
	}
	snapDisabledProj, err := store.SnapshotForSession("sess-1", mainRepo)
	if err != nil || snapDisabledProj.LearnedRaw != "" || len(snapDisabledProj.UserEntries) != 1 {
		t.Fatalf("expected only user memory when project disabled, got %+v err=%v", snapDisabledProj, err)
	}

	// 删除确认保护。
	if err := store.DeleteUserEntry(u1.ID, false); !errors.Is(err, ErrConfirmationRequired) {
		t.Fatalf("expected ErrConfirmationRequired without confirmation, got %v", err)
	}
	if err := store.DeleteUserEntry(u1.ID, true); err != nil {
		t.Fatalf("DeleteUserEntry confirmed failed: %v", err)
	}
	if err := store.ClearProjectMemory(mainRepo, false); !errors.Is(err, ErrConfirmationRequired) {
		t.Fatalf("expected ErrConfirmationRequired on clear project, got %v", err)
	}
	if err := store.ClearProjectMemory(mainRepo, true); err != nil {
		t.Fatalf("ClearProjectMemory confirmed failed: %v", err)
	}
}

func TestLearnToolDedupUpdateRedactionAndBudget(t *testing.T) {
	mainRepo, worktreeDir, _ := makeFakeRepoWithWorktree(t)
	store := NewStore(t.TempDir(), newFakeClock(time.Now()).Now)

	// 密钥与绝对路径自动脱敏。
	secret := "sk-proj-abcdefghijklmnopqrstuvwx123456"
	rawEntry := "在 " + filepath.Join(worktreeDir, "scripts", "ci.sh") + " 调试时禁止输出令牌 " + secret
	res1, err := store.Learn(LearnInput{ProjectCWD: worktreeDir, Entry: rawEntry})
	if err != nil || !res1.Changed {
		t.Fatalf("first Learn failed: res=%+v err=%v", res1, err)
	}
	if strings.Contains(res1.Entry, secret) || !strings.Contains(res1.Entry, "[secret]") {
		t.Fatalf("secret not redacted in learned entry: %q", res1.Entry)
	}
	if strings.Contains(res1.Entry, worktreeDir) || !strings.Contains(res1.Entry, "./scripts") {
		t.Fatalf("local worktree path not redacted: %q", res1.Entry)
	}
	if !strings.HasPrefix(res1.Summary, "学习 ") {
		t.Fatalf("expected learn transcript summary prefix, got %q", res1.Summary)
	}

	// 重复写入（忽略大小写与列表前缀）不产生变更且不返回变更摘要。
	resDup, err := store.Learn(LearnInput{ProjectCWD: mainRepo, Entry: "  - " + strings.ToUpper(res1.Entry)})
	if err != nil {
		t.Fatalf("duplicate Learn returned error: %v", err)
	}
	if resDup.Changed || resDup.Summary != "" {
		t.Fatalf("duplicate entry should report Changed=false and empty summary, got %+v", resDup)
	}

	// Replace 原地更新旧条目。
	resUpd, err := store.Learn(LearnInput{
		ProjectCWD: mainRepo,
		Replace:    "禁止输出令牌",
		Entry:      "CI 调试日志必须经过 redact.Text 脱敏后再落盘",
	})
	if err != nil || !resUpd.Changed || !resUpd.Updated {
		t.Fatalf("Replace Learn failed: res=%+v err=%v", resUpd, err)
	}

	// 超出单条最大长度限制报错。
	if _, err := store.Learn(LearnInput{ProjectCWD: mainRepo, Entry: strings.Repeat("长", MaxLearnEntryRunes+1)}); !errors.Is(err, ErrEntryTooLong) {
		t.Fatalf("expected ErrEntryTooLong, got %v", err)
	}

	// 单条删除 learned.md 需要确认。
	if err := store.DeleteLearnedEntry(mainRepo, 0, false); !errors.Is(err, ErrConfirmationRequired) {
		t.Fatalf("expected ErrConfirmationRequired, got %v", err)
	}
	if err := store.DeleteLearnedEntry(mainRepo, 0, true); err != nil {
		t.Fatalf("DeleteLearnedEntry confirmed failed: %v", err)
	}
}

func TestClearUserEntriesBatchAtomicAndCorruptionGuard(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC))
	store := NewStore(t.TempDir(), clk.Now)

	// 1. 未确认拒绝清空；原本为空时直接返回且不落盘新建 user.json。
	if err := store.ClearUserEntries(false); !errors.Is(err, ErrConfirmationRequired) {
		t.Fatalf("expected ErrConfirmationRequired, got %v", err)
	}
	if err := store.ClearUserEntries(true); err != nil {
		t.Fatalf("ClearUserEntries on empty store failed: %v", err)
	}
	userJSONPath := filepath.Join(store.RootDir(), userJSONName)
	if _, err := os.Stat(userJSONPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty ClearUserEntries should not create user.json, stat err=%v", err)
	}

	// 2. 准备 100 条用户记忆并冻结会话快照，验证单次原子清空。
	now := clk.Now().UnixMilli()
	seed := make([]UserEntry, 100)
	for i := range seed {
		seed[i] = UserEntry{
			ID:        fmt.Sprintf("mem-%03d", i),
			Content:   fmt.Sprintf("用户偏好条目 #%d", i),
			CreatedAt: now,
			UpdatedAt: now,
		}
	}
	store.mu.Lock()
	if err := store.writeUserEntriesLocked(seed); err != nil {
		store.mu.Unlock()
		t.Fatalf("seed 100 user entries failed: %v", err)
	}
	store.mu.Unlock()

	snapBefore, err := store.SnapshotForSession("sess-user-clear", "")
	if err != nil || len(snapBefore.UserEntries) != 100 {
		t.Fatalf("expected 100 frozen user entries, got len=%d err=%v", len(snapBefore.UserEntries), err)
	}

	var writeCount int
	store.writeFile = func(path string, data []byte, perm os.FileMode) error {
		writeCount++
		return atomicWriteFile(path, data, perm)
	}
	if err := store.ClearUserEntries(true); err != nil {
		t.Fatalf("ClearUserEntries(true) failed: %v", err)
	}
	if writeCount != 2 {
		t.Fatalf("expected O(1) atomic writes (user.json + USER_MEMORY.md = 2) for 100 entries, got %d", writeCount)
	}
	store.writeFile = nil
	entriesAfter, err := store.ListUserEntries()
	if err != nil || len(entriesAfter) != 0 {
		t.Fatalf("expected 0 user entries after clear, got len=%d err=%v", len(entriesAfter), err)
	}
	mdRaw, err := os.ReadFile(store.UserMemoryFilePath())
	if err != nil || len(mdRaw) != 0 {
		t.Fatalf("expected empty USER_MEMORY.md after clear, got %q err=%v", string(mdRaw), err)
	}
	snapAfter, err := store.SnapshotForSession("sess-user-clear", "")
	if err != nil || len(snapAfter.UserEntries) != 0 {
		t.Fatalf("expected cleared frozen snapshot, got len=%d err=%v", len(snapAfter.UserEntries), err)
	}

	// 3. user.json 损坏时必须报错且保留原文件不被覆盖。
	const corrupt = "{corrupt json"
	if err := os.WriteFile(userJSONPath, []byte(corrupt), 0o600); err != nil {
		t.Fatalf("write corrupt user.json: %v", err)
	}
	if err := store.ClearUserEntries(true); err == nil {
		t.Fatal("expected error when clearing corrupted user.json")
	}
	gotCorrupt, err := os.ReadFile(userJSONPath)
	if err != nil || string(gotCorrupt) != corrupt {
		t.Fatalf("corrupted user.json must not be overwritten: got=%q err=%v", string(gotCorrupt), err)
	}
}

func TestClearLearnedEntriesBatchAtomicAndEpochBump(t *testing.T) {
	mainRepo, worktreeDir, _ := makeFakeRepoWithWorktree(t)
	clk := newFakeClock(time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC))
	store := NewStore(t.TempDir(), clk.Now)

	canonical, projDir, err := store.ProjectDir(worktreeDir)
	if err != nil {
		t.Fatalf("ProjectDir failed: %v", err)
	}
	learnedSeed := make([]string, 50)
	for i := range learnedSeed {
		learnedSeed[i] = fmt.Sprintf("项目教训条目 #%d：遵循统一规范", i)
	}
	if err := writeLearnedEntriesFile(filepath.Join(projDir, learnedFileName), learnedSeed); err != nil {
		t.Fatalf("seed learned entries failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projDir, summaryFileName), []byte("## Summary\n\n- keep me\n"), 0o600); err != nil {
		t.Fatalf("seed MEMORY.md failed: %v", err)
	}

	snapBefore, err := store.SnapshotForSession("sess-learned-clear", worktreeDir)
	if err != nil || snapBefore.LearnedRaw == "" {
		t.Fatalf("expected non-empty frozen learned snapshot, got %+v err=%v", snapBefore, err)
	}

	if err := store.ClearLearnedEntries(worktreeDir, false); !errors.Is(err, ErrConfirmationRequired) {
		t.Fatalf("expected ErrConfirmationRequired, got %v", err)
	}

	store.mu.Lock()
	epochBefore := store.projectEpochLocked(canonical)
	store.mu.Unlock()

	if err := store.ClearLearnedEntries(worktreeDir, true); err != nil {
		t.Fatalf("ClearLearnedEntries(true) failed: %v", err)
	}

	store.mu.Lock()
	epochAfter := store.projectEpochLocked(canonical)
	store.mu.Unlock()
	if epochAfter != epochBefore+1 {
		t.Fatalf("expected projectEpoch bumped once (%d -> %d), got %d", epochBefore, epochBefore+1, epochAfter)
	}

	pmAfter, err := store.LoadProjectMemory(mainRepo)
	if err != nil || len(pmAfter.LearnedEntries) != 0 || pmAfter.LearnedRaw != "" {
		t.Fatalf("expected empty learned.md after clear, got entries=%d raw=%q err=%v", len(pmAfter.LearnedEntries), pmAfter.LearnedRaw, err)
	}
	if !strings.Contains(pmAfter.SummaryRaw, "keep me") {
		t.Fatalf("ClearLearnedEntries must preserve MEMORY.md, got %q", pmAfter.SummaryRaw)
	}
	snapAfter, err := store.SnapshotForSession("sess-learned-clear", mainRepo)
	if err != nil || snapAfter.LearnedRaw != "" {
		t.Fatalf("expected project frozen snapshot invalidated, got %+v err=%v", snapAfter, err)
	}
}
