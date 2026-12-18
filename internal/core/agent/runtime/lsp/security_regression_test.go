package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"plume/internal/core/workspace"
	"plume/internal/core/workspace/approval"
)

func TestApplyWorkspaceEditHardBoundaryAtomicityAndDocChanges(t *testing.T) {
	ws := t.TempDir()
	outsideDir := t.TempDir()
	dataDir := filepath.Join(ws, ".plume-data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	okFile := filepath.Join(ws, "a.ts")
	secondFile := filepath.Join(ws, "b.ts")
	outsideFile := filepath.Join(outsideDir, "victim.ts")
	dataFile := filepath.Join(dataDir, "settings.json")
	for p, body := range map[string]string{
		okFile:      "export const oldName = 1;\n",
		secondFile:  "export const oldName = 2;\n",
		outsideFile: "export const oldName = 3;\n",
		dataFile:    `{"oldName": true}` + "\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 权限档位为 full 且 Authorizer 放行时，工作区外与 <dataDir> 目标依然必须被硬边界拒绝，且零落盘。
	fullAuth := &ScopeAuthorizer{
		Scope:      workspace.Scope{CWD: ws, DataDir: dataDir},
		Permission: approval.PermissionFull,
		Ask:        func(context.Context, ApprovalPrompt) (bool, error) { return true, nil },
	}

	// 1. 越界目标（auth == nil 与 fullAuth 都必须拒绝，且合法文件 a.ts 不被改动）。
	outsideEdit := &WorkspaceEdit{
		Changes: map[string][]TextEdit{
			FileURI(okFile):      {{Range: Range{Start: Position{0, 13}, End: Position{0, 20}}, NewText: "newName"}},
			FileURI(outsideFile): {{Range: Range{Start: Position{0, 13}, End: Position{0, 20}}, NewText: "newName"}},
		},
	}
	for _, auth := range []Authorizer{nil, fullAuth} {
		if _, _, err := ApplyWorkspaceEdit(context.Background(), ws, outsideEdit, auth); err == nil {
			t.Fatalf("expected outside workspace edit to be rejected (auth=%v)", auth != nil)
		}
	}
	if raw, _ := os.ReadFile(okFile); !strings.Contains(string(raw), "oldName") {
		t.Fatalf("a.ts must remain unmodified when batch has outside file: %s", raw)
	}
	if raw, _ := os.ReadFile(outsideFile); !strings.Contains(string(raw), "oldName") {
		t.Fatalf("outside file must remain unmodified: %s", raw)
	}

	// 2. 拒绝写入 <dataDir>（即便 <dataDir> 物理上落在工作区子目录内且处于 full 档位）。
	dataDirEdit := &WorkspaceEdit{
		Changes: map[string][]TextEdit{
			FileURI(dataFile): {{Range: Range{Start: Position{0, 2}, End: Position{0, 9}}, NewText: "hacked"}},
		},
	}
	if _, _, err := ApplyWorkspaceEdit(context.Background(), ws, dataDirEdit, fullAuth); err == nil {
		t.Fatal("expected edit targeting dataDir to be rejected even in PermissionFull")
	}

	// 3. 拒绝软链目标与软链逃逸（Unix）。
	if runtime.GOOS != "windows" {
		symEscape := filepath.Join(ws, "escape.ts")
		if err := os.Symlink(outsideFile, symEscape); err != nil {
			t.Fatal(err)
		}
		symEdit := &WorkspaceEdit{
			Changes: map[string][]TextEdit{
				FileURI(symEscape): {{Range: Range{Start: Position{0, 13}, End: Position{0, 20}}, NewText: "hacked"}},
			},
		}
		if _, _, err := ApplyWorkspaceEdit(context.Background(), ws, symEdit, nil); err == nil {
			t.Fatal("expected symlink escape edit to be rejected")
		}
		// 指向工作区内普通文件的软链同样禁止覆写（writeFileAtomic + validateWorkspaceEditTarget）。
		symInside := filepath.Join(ws, "link_a.ts")
		if err := os.Symlink(okFile, symInside); err != nil {
			t.Fatal(err)
		}
		if err := writeFileAtomic(symInside, []byte("hacked")); err == nil {
			t.Fatal("writeFileAtomic must reject symlink destination")
		}
	}

	// 4. 内存预检原子性：a.ts 合法，b.ts 含重叠编辑 -> 整体失败且 a.ts 零落盘。
	overlapEdit := &WorkspaceEdit{
		Changes: map[string][]TextEdit{
			FileURI(okFile): {{Range: Range{Start: Position{0, 13}, End: Position{0, 20}}, NewText: "newName"}},
			FileURI(secondFile): {
				{Range: Range{Start: Position{0, 10}, End: Position{0, 18}}, NewText: "X"},
				{Range: Range{Start: Position{0, 15}, End: Position{0, 20}}, NewText: "Y"},
			},
		},
	}
	if _, _, err := ApplyWorkspaceEdit(context.Background(), ws, overlapEdit, nil); err == nil {
		t.Fatal("expected overlapping edit error")
	}
	if raw, _ := os.ReadFile(okFile); !strings.Contains(string(raw), "oldName") {
		t.Fatalf("a.ts must not be written when b.ts failed pre-validation: %s", raw)
	}

	// 5. DocumentChanges 包含 create/rename/delete 文件级操作必须显式报错，绝不静默忽略。
	for _, kind := range []string{"create", "rename", "delete"} {
		docOpEdit := &WorkspaceEdit{
			DocumentChanges: []json.RawMessage{
				json.RawMessage(`{"kind":"` + kind + `","uri":"` + FileURI(okFile) + `"}`),
			},
		}
		if _, _, err := ApplyWorkspaceEdit(context.Background(), ws, docOpEdit, nil); err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("expected explicit error for DocumentChanges kind=%q, got %v", kind, err)
		}
	}
}

func TestPreviewAndLocationsReadGuardSizeLimitAndRedaction(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	secretVal := "sk-ant-api03-verysecretvalue1234567890abcd"

	normalFile := filepath.Join(ws, "app.ts")
	envFile := filepath.Join(ws, ".env")
	bigFile := filepath.Join(ws, "huge.ts")
	outFile := filepath.Join(outside, "leak.ts")

	if err := os.WriteFile(normalFile, []byte("const token = \""+secretVal+"\";\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte("API_KEY=ENV_SECRET_SHOULD_NOT_SHOW\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outFile, []byte("OUTSIDE_SECRET_SHOULD_NOT_SHOW\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// > 1MiB 文件
	bigContent := "const BIG_MARKER = 1;\n" + strings.Repeat("// pad\n", 180_000)
	if err := os.WriteFile(bigFile, []byte(bigContent), 0o644); err != nil {
		t.Fatal(err)
	}

	locs := []Location{
		{URI: FileURI(normalFile), Range: Range{Start: Position{0, 0}, End: Position{0, 5}}},
		{URI: FileURI(envFile), Range: Range{Start: Position{0, 0}, End: Position{0, 5}}},
		{URI: FileURI(bigFile), Range: Range{Start: Position{0, 0}, End: Position{0, 5}}},
		{URI: FileURI(outFile), Range: Range{Start: Position{0, 0}, End: Position{0, 5}}},
	}
	formatted := formatLocations(ws, "references", locs, nil)
	if strings.Contains(formatted, secretVal) || !strings.Contains(formatted, "[secret]") {
		t.Fatalf("expected secret in normal file to be redacted, got:\n%s", formatted)
	}
	for _, forbidden := range []string{"ENV_SECRET_SHOULD_NOT_SHOW", "OUTSIDE_SECRET_SHOULD_NOT_SHOW", "BIG_MARKER"} {
		if strings.Contains(formatted, forbidden) {
			t.Fatalf("formatLocations leaked forbidden content %q:\n%s", forbidden, formatted)
		}
	}

	previewEdit := &WorkspaceEdit{
		Changes: map[string][]TextEdit{
			FileURI(normalFile): {{Range: Range{Start: Position{0, 15}, End: Position{0, 15 + len(secretVal)}}, NewText: "replaced"}},
			FileURI(envFile):    {{Range: Range{Start: Position{0, 0}, End: Position{0, 34}}, NewText: "x"}},
			FileURI(outFile):    {{Range: Range{Start: Position{0, 0}, End: Position{0, 30}}, NewText: "x"}},
		},
	}
	preview, _, _, err := FormatWorkspaceEditPreview(ws, previewEdit, nil)
	if err != nil {
		t.Fatalf("FormatWorkspaceEditPreview: %v", err)
	}
	if strings.Contains(preview, secretVal) || !strings.Contains(preview, "[secret]") {
		t.Fatalf("preview must redact secret value:\n%s", preview)
	}
	for _, forbidden := range []string{"ENV_SECRET_SHOULD_NOT_SHOW", "OUTSIDE_SECRET_SHOULD_NOT_SHOW"} {
		if strings.Contains(preview, forbidden) {
			t.Fatalf("preview leaked %q:\n%s", forbidden, preview)
		}
	}
}

func TestReadOnlyModeBlocksProjectLocalBinaryExecution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test requires unix")
	}
	ws := setupTSFixture(t)
	marker := filepath.Join(ws, "ran-local-bin.txt")
	localBinDir := filepath.Join(ws, "node_modules", ".bin")
	if err := os.MkdirAll(localBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho executed > " + marker + "\nexit 1\n"
	if err := os.WriteFile(filepath.Join(localBinDir, "typescript-language-server"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// 即便 Manager 开启了 AllowProjectBinaries=true，计划只读模式下也绝不能执行仓库本地二进制！
	mgr := NewManager(Options{
		AllowProjectBinaries: true,
		EnvFunc:              func() []string { return []string{"PATH="} },
		StartupTimeout:       200 * time.Millisecond,
	})
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	roAuth := &ScopeAuthorizer{
		Scope:             workspace.Scope{CWD: ws},
		Permission:        approval.PermissionAuto,
		EffectiveReadOnly: true,
	}
	res := mgr.ExecuteTool(context.Background(), ToolRequest{
		Operation: OpReferences,
		Path:      "src/core.ts",
		Symbol:    "parseConfig",
	}, ExecuteOptions{WorkspaceRoot: ws, Authorizer: roAuth})
	if res.Details.DegradeReason != "server_missing" {
		t.Fatalf("expected server_missing in readonly mode without PATH server, got %+v", res.Details)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("project-local binary must NOT execute in readonly mode")
	}
}

func TestSweepIdleEvictsStuckInitializingClient(t *testing.T) {
	ws := setupTSFixture(t)
	gate := newTCPGate(t)
	clk := newFakeClock(time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC))
	stoppedCh := make(chan string, 4)

	mgr := NewManager(Options{
		Clock:             clk.Now,
		StartupTimeout:    40 * time.Millisecond,
		InitHardTimeout:   150 * time.Millisecond,
		IdleTimeout:       10 * time.Minute,
		IdleCheckInterval: time.Hour,
		ShutdownTimeout:   100 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws, "MOCK_LSP_INIT_GATE="+gate.Addr()),
		},
		OnServerStopped: func(_ string, _ Language, reason string) {
			stoppedCh <- reason
		},
	})
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	cli, err := mgr.Acquire(context.Background(), ws, LangTypeScript)
	if !errors.Is(err, ErrServerStarting) || cli == nil {
		t.Fatalf("expected ErrServerStarting, got cli=%v err=%v", cli, err)
	}
	pid := cli.PID()
	select {
	case <-gate.arrived:
	case <-time.After(3 * time.Second):
		t.Fatal("mock server never reached init gate")
	}

	// 等待初始化硬超时生效（通过 readyCh 确定性同步，零 time.Sleep）。
	select {
	case <-cli.readyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("initializeLoop did not honor InitHardTimeout")
	}
	if !cli.InitFailed() {
		t.Fatal("expected InitFailed() == true after InitHardTimeout")
	}

	if evicted := mgr.SweepIdle(); evicted != 1 {
		t.Fatalf("expected SweepIdle to evict 1 stuck client, got %d", evicted)
	}
	if len(mgr.ActiveServers()) != 0 {
		t.Fatalf("expected 0 active servers after stuck eviction")
	}
	select {
	case reason := <-stoppedCh:
		if reason != "init_timeout" {
			t.Fatalf("expected init_timeout stop reason, got %q", reason)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing OnServerStopped callback for stuck client")
	}
	if err := assertProcessGone(pid); err != nil {
		t.Fatalf("stuck child pid=%d should be terminated, got err=%v", pid, err)
	}
}

func TestPostWriteDiagnosticsNoStaleErrorsOnTimeoutAndSkipLargeFile(t *testing.T) {
	ws := setupTSFixture(t)
	corePath := filepath.Join(ws, "src", "core.ts")

	mgr := NewManager(Options{
		StartupTimeout:   5 * time.Second,
		PostWriteTimeout: 80 * time.Millisecond,
		ShutdownTimeout:  500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws),
		},
	})
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	cli, err := mgr.Acquire(context.Background(), ws, LangTypeScript)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	// 先写入触发旧 Error，使缓存里存在陈旧错误。
	if err := os.WriteFile(corePath, []byte("// TRIGGER_MANY_ERRORS\nexport const x = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first, err := mgr.CollectPostWriteDiagnostics(context.Background(), ws, corePath)
	if err != nil || len(first.Errors) == 0 {
		t.Fatalf("expected initial errors cached, got res=%+v err=%v", first, err)
	}

	// 模拟超时场景（使用已取消/0ms ctx 使 WaitDiagnostics 返回 updated=false），绝不能喂回刚才缓存的旧 Error！
	// 直接用另一个静默服务器并先手动注入缓存诊断，验证 !updated 时清空 Errors/Formatted。
	silentMgr := NewManager(Options{
		StartupTimeout:   5 * time.Second,
		PostWriteTimeout: 60 * time.Millisecond,
		ShutdownTimeout:  500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws, "MOCK_LSP_SILENT_DIAG=1"),
		},
	})
	defer func() { _ = silentMgr.CloseAll(context.Background()) }()
	scli, err := silentMgr.Acquire(context.Background(), ws, LangTypeScript)
	if err != nil {
		t.Fatalf("Acquire silent: %v", err)
	}
	// 注入一条旧缓存 Error。
	scli.handleNotify("textDocument/publishDiagnostics", mustJSON(t, PublishDiagnosticsParams{
		URI: FileURI(workspace.Canonical(corePath)),
		Diagnostics: []Diagnostic{{
			Range:    Range{Start: Position{0, 0}, End: Position{0, 5}},
			Severity: SeverityError,
			Message:  "STALE_OLD_ERROR",
		}},
	}))
	res, err := silentMgr.CollectPostWriteDiagnostics(context.Background(), ws, corePath)
	if err != nil {
		t.Fatalf("CollectPostWriteDiagnostics: %v", err)
	}
	if !res.TimedOut || res.Formatted != "" || len(res.Errors) != 0 || res.TotalErrors != 0 {
		t.Fatalf("timed-out post-write diagnostics must NOT return stale errors, got %+v", res)
	}

	// 超过 1MiB 的大文件直接跳过写后诊断。
	bigPath := filepath.Join(ws, "src", "huge.ts")
	if err := os.WriteFile(bigPath, []byte("// TRIGGER_MANY_ERRORS\n"+strings.Repeat("a", 1024*1024+16)), 0o644); err != nil {
		t.Fatal(err)
	}
	bigRes, err := mgr.CollectPostWriteDiagnostics(context.Background(), ws, bigPath)
	if err != nil || bigRes.Formatted != "" || len(bigRes.Errors) != 0 {
		t.Fatalf("file > 1MiB should skip post-write diagnostics, got res=%+v err=%v", bigRes, err)
	}
	_ = cli
}

func TestResolveSymbolPositionCRLFAlignmentAndRenameSingleApproval(t *testing.T) {
	// 1. CRLF 多行偏移必须精准对齐。
	crlf := "const a = 1;\r\nconst b = 2;\r\nexport function targetSym() {}\r\n"
	lf := strings.ReplaceAll(crlf, "\r\n", "\n")
	posCRLF, ok1 := ResolveSymbolPosition(crlf, "targetSym")
	posLF, ok2 := ResolveSymbolPosition(lf, "targetSym")
	if !ok1 || !ok2 || posCRLF != posLF || posCRLF.Line != 2 || posCRLF.Character != 16 {
		t.Fatalf("CRLF position mismatch: crlf=%+v lf=%+v", posCRLF, posLF)
	}

	// 2. 缺服时 rename 绝不弹出写审批；有服 apply=true 时每个待改文件（含主文件）恰好审批一次。
	ws := setupTSFixture(t)
	var mu sync.Mutex
	var missingAsks []string
	missingMgr := NewManager(Options{
		LookPath: func(string, Language, ServerCandidate, []string) (string, bool) { return "", false },
		EnvFunc:  func() []string { return []string{"PATH="} },
	})
	defer func() { _ = missingMgr.CloseAll(context.Background()) }()
	missingAuth := &ScopeAuthorizer{
		Scope:      workspace.Scope{CWD: ws},
		Permission: approval.PermissionAsk,
		Ask: func(_ context.Context, p ApprovalPrompt) (bool, error) {
			mu.Lock()
			missingAsks = append(missingAsks, p.Path)
			mu.Unlock()
			return true, nil
		},
	}
	missRes := missingMgr.ExecuteTool(context.Background(), ToolRequest{
		Operation: OpRename, Path: "src/core.ts", Symbol: "parseConfig", NewName: "x", Apply: true,
	}, ExecuteOptions{WorkspaceRoot: ws, Authorizer: missingAuth})
	if !missRes.IsError || len(missingAsks) != 0 {
		t.Fatalf("missing server rename must fail before asking approval: err=%v asks=%v", missRes.IsError, missingAsks)
	}

	// 有服 apply=true：主文件 core.ts 和 aliased.ts 各自恰好触发 1 次写审批，不双重审批 core.ts。
	readyMgr := NewManager(Options{
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws),
		},
	})
	defer func() { _ = readyMgr.CloseAll(context.Background()) }()
	writeCounts := map[string]int{}
	askAuth := &ScopeAuthorizer{
		Scope:      workspace.Scope{CWD: ws},
		Permission: approval.PermissionAsk,
		Ask: func(_ context.Context, p ApprovalPrompt) (bool, error) {
			if p.Write {
				mu.Lock()
				writeCounts[filepath.Base(p.Path)]++
				mu.Unlock()
			}
			return true, nil
		},
	}
	okRes := readyMgr.ExecuteTool(context.Background(), ToolRequest{
		Operation: OpRename, Path: "src/core.ts", Symbol: "parseConfig", NewName: "parseSettings", Apply: true,
	}, ExecuteOptions{WorkspaceRoot: ws, Authorizer: askAuth})
	if okRes.IsError {
		t.Fatalf("rename apply failed: %s", okRes.Output)
	}
	if writeCounts["core.ts"] != 1 || writeCounts["aliased.ts"] != 1 {
		t.Fatalf("expected exactly 1 write approval per file (no double prompt on main file), got %v", writeCounts)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
