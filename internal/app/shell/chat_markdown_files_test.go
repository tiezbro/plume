package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"sync/atomic"
	"testing"
	"time"

	chatfilelink "plume/internal/app/chat/filelink"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/core/llm"
)

func encodeTestFileLinkDest(absPath string, line int) string {
	if resolved, err := filepath.EvalSymlinks(absPath); err == nil {
		absPath = resolved
	}
	dest := "file://" + filepath.ToSlash(absPath)
	if line > 0 {
		dest += fmt.Sprintf("#L%d", line)
	}
	return dest
}

func TestWorkspaceIndexFindsDuplicateBasenames(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{"one/result.md", "two/result.md"} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var index chatfilelink.WorkspaceIndexStore
	matches, ready := index.Locate(root, "result.md", nil)
	if ready || matches != nil {
		t.Fatal("首轮查询应等待后台索引")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		matches, ready = index.Locate(root, "result.md", nil)
		if ready {
			break
		}
	}
	if !ready || len(matches) != 2 {
		t.Fatalf("重复文件索引结果=%v ready=%v", matches, ready)
	}
	if matches[0].RelPath != "one/result.md" || matches[1].RelPath != "two/result.md" {
		t.Fatalf("候选顺序=%v", matches)
	}
}

func TestResolveAbsoluteFileURLReusesWorkspaceIndex(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "demo.go")
	root, _ = filepath.Abs(root)
	chatfilelink.MarkdownWorkspaceIndexes.Mu.Lock()
	oldRoots := chatfilelink.MarkdownWorkspaceIndexes.Roots
	oldQueries := chatfilelink.MarkdownWorkspaceIndexes.Queries
	chatfilelink.MarkdownWorkspaceIndexes.Roots = map[string]*chatfilelink.WorkspaceIndexEntry{
		filepath.Clean(root): {
			Snapshot: &chatfilelink.WorkspacePathSnapshot{
				ByBase: map[string][]state.WorkspacePathMatch{
					"demo.go": {{AbsPath: path, RelPath: "demo.go", Kind: state.WorkspacePathFile}},
				},
				SafeDirs: map[string]struct{}{"": {}},
				Blocked:  map[string]struct{}{},
				Complete: true,
			},
			At: time.Now(),
		},
	}
	chatfilelink.MarkdownWorkspaceIndexes.Queries = nil
	chatfilelink.MarkdownWorkspaceIndexes.Mu.Unlock()
	defer func() {
		chatfilelink.MarkdownWorkspaceIndexes.Mu.Lock()
		chatfilelink.MarkdownWorkspaceIndexes.Roots = oldRoots
		chatfilelink.MarkdownWorkspaceIndexes.Queries = oldQueries
		chatfilelink.MarkdownWorkspaceIndexes.Mu.Unlock()
	}()

	ref := chatfilelink.ResolveWorkspaceFileRef(&state.App{}, root, encodeTestFileLinkDest(path, 3), nil)
	if !ref.Ok || ref.AbsPath != path || ref.RelPath != "demo.go" || ref.Line != 3 {
		t.Fatalf("绝对 file URL 未复用工作区索引：%+v", ref)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("测试路径应不存在以证明解析未同步 Lstat：%v", err)
	}
}

func TestWorkspaceIndexReusesAbsoluteRootAlias(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "demo.go")
	if err := os.WriteFile(file, []byte("package demo"), 0o644); err != nil {
		t.Fatal(err)
	}
	aliasParent := t.TempDir()
	aliasRoot := filepath.Join(aliasParent, "workspace")
	if err := os.Symlink(root, aliasRoot); err != nil {
		t.Skipf("创建工作区别名失败：%v", err)
	}
	snapshot, err := chatfilelink.BuildWorkspacePathIndex(root)
	if err != nil {
		t.Fatal(err)
	}
	root, _ = filepath.Abs(root)
	index := chatfilelink.WorkspaceIndexStore{Roots: map[string]*chatfilelink.WorkspaceIndexEntry{
		filepath.Clean(root): {Snapshot: snapshot, At: time.Now()},
	}}
	matches, _, ready := index.LocateWritten(root, filepath.Join(aliasRoot, "demo.go"), nil)
	deadline := time.Now().Add(time.Second)
	for !ready && time.Now().Before(deadline) {
		matches, _, ready = index.LocateWritten(root, filepath.Join(aliasRoot, "demo.go"), nil)
	}
	if !ready || len(matches) != 1 || matches[0].RelPath != "demo.go" {
		t.Fatalf("绝对工作区别名未复用索引：ready=%v matches=%v", ready, matches)
	}
}

func TestMarkdownFileLinkCaptionSupportsAbsoluteFileURLAndRelativeLabel(t *testing.T) {
	ref := state.WorkspaceFileRef{Written: "/workspace/demo.go", RelPath: "demo.go", Line: 3}
	caption, line := chatfilelink.MarkdownFileLinkCaption(ref, "demo.go")
	if caption != "demo.go" || line != ":3" {
		t.Fatalf("绝对 file URL 的相对代码标题=%q 行号=%q", caption, line)
	}
}

func TestMarkdownFileLinkCaptionKeepsDescriptionsAndLines(t *testing.T) {
	ref := state.WorkspaceFileRef{Written: "docs/result.md", Line: 42, EndLine: 50}
	caption, line := chatfilelink.MarkdownFileLinkCaption(ref, "docs/result.md")
	if caption != "result.md" || line != ":42-50" {
		t.Fatalf("路径标题=%q 行号=%q", caption, line)
	}
	caption, line = chatfilelink.MarkdownFileLinkCaption(ref, "实现说明")
	if caption != "" || line != "" {
		t.Fatalf("说明文字不应被替换：标题=%q 行号=%q", caption, line)
	}
}

func TestWorkspacePathRejectsParentSymlink(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	if err := os.WriteFile(filepath.Join(external, "secret.md"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked")
	if err := os.Symlink(external, link); err != nil {
		t.Skipf("创建符号链接失败：%v", err)
	}
	if !chatfilelink.WorkspacePathHasSymlink(root, "linked/secret.md") {
		t.Fatal("父级符号链接应被拒绝")
	}
	if _, err := os.Stat(filepath.Join(link, "secret.md")); err != nil {
		t.Fatalf("测试符号链接目标不可读：%v", err)
	}
}

func TestWorkspacePathAllowedStaysInsideWorkspace(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "docs", "result.md")
	outside := filepath.Join(filepath.Dir(root), "result.md")
	for path, want := range map[string]bool{
		inside:           true,
		outside:          false,
		"../secret":      false,
		"//server/share": false,
	} {
		if got := chatfilelink.WorkspacePathAllowed(root, path); got != want {
			t.Fatalf("路径 %q 安全性=%v，期望=%v", path, got, want)
		}
	}
}

func TestWorkspaceIndexRejectsSymlinkedParent(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	if err := os.WriteFile(filepath.Join(external, "secret.md"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(root, "linked")); err != nil {
		t.Skipf("创建符号链接失败：%v", err)
	}
	index, err := chatfilelink.BuildWorkspacePathIndex(root)
	if err != nil {
		t.Fatal(err)
	}
	if index.PathSafe("linked/secret.md") {
		t.Fatal("索引安全快照不应允许符号链接父目录")
	}
	if matches := chatfilelink.LocateWorkspaceQuery(root, "linked/secret.md"); len(matches) != 0 {
		t.Fatalf("fallback 扫描穿过符号链接：%v", matches)
	}
}

func TestWorkspaceFallbackScanConcurrencyIsBounded(t *testing.T) {
	var index chatfilelink.WorkspaceIndexStore
	var active atomic.Int32
	var peak atomic.Int32
	release := make(chan struct{})
	entered := make(chan struct{}, chatfilelink.WorkspaceScanConcurrency+2)
	done := make(chan struct{}, chatfilelink.WorkspaceScanConcurrency+2)
	for i := 0; i < chatfilelink.WorkspaceScanConcurrency+2; i++ {
		go func() {
			index.AcquireScanSlot()
			n := active.Add(1)
			for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
			}
			entered <- struct{}{}
			<-release
			active.Add(-1)
			index.ReleaseScanSlot()
			done <- struct{}{}
		}()
	}
	for i := 0; i < chatfilelink.WorkspaceScanConcurrency; i++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("等待扫描占满并发槽超时")
		}
	}
	if got := peak.Load(); got != chatfilelink.WorkspaceScanConcurrency {
		t.Fatalf("并发扫描峰值=%d，期望=%d", got, chatfilelink.WorkspaceScanConcurrency)
	}
	close(release)
	for i := 0; i < chatfilelink.WorkspaceScanConcurrency+2; i++ {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("等待并发扫描退出超时")
		}
	}
}

func TestWorkspaceIndexRejectsUnsafeQueries(t *testing.T) {
	var index chatfilelink.WorkspaceIndexStore
	for _, query := range []string{"../secret", "a/../secret", "*.go", `\\server\share\a.go`} {
		matches, ready := index.Locate(t.TempDir(), query, nil)
		if !ready || matches != nil {
			t.Fatalf("查询 %q 应被拒绝：matches=%v ready=%v", query, matches, ready)
		}
	}
}

func TestToolDoneDoesNotFlickerRenderedFileLinks(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{"main.go", "internal/app/shell/run.go", "internal/app/state/app.go"} {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	replyText := "进度小结：入口 `main.go` 与 `internal/app/shell/run.go`，核心状态目录 `internal/app/state`，稍后新增 `internal/app/shell/added.go`。\n\n后续锚点段落"
	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "文件签防闪烁", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "梳理架构"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: replyText}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == s.ID {
			h.app.Sessions[i].CWD = dir
		}
	}
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	waitFrameUntil := func(what string, cond func() bool) {
		t.Helper()
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		deadline := time.After(3 * time.Second)
		for {
			for len(h.updates) > 0 {
				(<-h.updates)()
			}
			h.tester.Frame()
			if cond() {
				return
			}
			select {
			case <-ticker.C:
			case <-deadline:
				t.Fatalf("等待%s超时", what)
			}
		}
	}

	waitFrameUntil("初始文件短链就绪", func() bool {
		return h.tester.HasText("run.go") && !h.tester.HasText("internal/app/shell/run.go")
	})
	if !h.tester.HasText("internal/app/shell/added.go") {
		t.Fatal("新增文件创建前应显示原始路径")
	}
	anchorBefore, ok := h.tester.Find("后续锚点段落")
	if !ok {
		t.Fatal("未找到后续锚点段落")
	}

	addedPath := filepath.Join(dir, "internal", "app", "shell", "added.go")
	if err := os.WriteFile(addedPath, []byte("package shell\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	resumeScans := pauseWorkspaceScans(t, &chatfilelink.MarkdownWorkspaceIndexes)

	view := h.app.CurrentView()
	curReply := view.Messages[len(view.Messages)-1]
	cbs := turnhost.BuildTurnCallbacks(turnhost.CallbackDeps{
		App:               &h.app.App,
		View:              view,
		CurReply:          &curReply,
		ScopeCWD:          dir,
		SessionID:         s.ID,
		Update:            func(fn func()) { fn() },
		UpdateAndNotify:   func(fn func()) { fn() },
		RecordTouchedFile: sessionops.RecordTouchedFile,
	})
	cbs.OnToolDone(
		llm.Content{ID: "call-1", Name: "bash", Input: json.RawMessage(`{"command":"echo ok"}`)},
		llm.Content{ID: "call-1", Result: "ok"},
	)

	h.tester.Frame()
	if h.tester.HasText("internal/app/shell/run.go") {
		t.Fatal("OnToolDone 后首帧文件短链退回为原始路径 internal/app/shell/run.go（触发整窗闪烁）")
	}
	anchorDuring, ok := h.tester.Find("后续锚点段落")
	if !ok {
		t.Fatal("工具完成后未找到后续锚点段落")
	}
	if anchorDuring.Y != anchorBefore.Y {
		t.Fatalf("OnToolDone 后首帧下方内容纵向跳动：beforeY=%v duringY=%v", anchorBefore.Y, anchorDuring.Y)
	}

	resumeScans()
	waitFrameUntil("后台重扫完成后新增文件升格为短链", func() bool {
		return h.tester.HasText("稍后新增 added.go。") && !h.tester.HasText("internal/app/shell/added.go")
	})
}

func pauseWorkspaceScans(t *testing.T, index *chatfilelink.WorkspaceIndexStore) func() {
	t.Helper()
	for range chatfilelink.WorkspaceScanConcurrency {
		index.AcquireScanSlot()
	}
	held := true
	release := func() {
		if !held {
			return
		}
		held = false
		for range chatfilelink.WorkspaceScanConcurrency {
			index.ReleaseScanSlot()
		}
	}
	t.Cleanup(release)
	return release
}
