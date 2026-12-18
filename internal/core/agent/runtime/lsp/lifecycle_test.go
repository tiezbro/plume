package lsp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestServerDiscoveryPriorityAndWindowsPathExt(t *testing.T) {
	ws := t.TempDir()
	pathDir := t.TempDir()

	mkExec := func(dir, name string) string {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		full := filepath.Join(dir, name)
		if err := os.WriteFile(full, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write exec %s: %v", full, err)
		}
		return full
	}

	// TS/JS：PATH 同时存在 vtsls 与 typescript-language-server，应优先 typescript-language-server；
	// 默认禁用项目本地 node_modules/.bin（防未信任仓库自动执行），显式 allowProjectBinaries=true 时才优先本地。
	mkExec(pathDir, "vtsls")
	globalTS := mkExec(pathDir, "typescript-language-server")
	localTS := mkExec(filepath.Join(ws, "node_modules", ".bin"), "typescript-language-server")

	// Python：basedpyright-langserver > pyright-langserver > pylsp。
	mkExec(pathDir, "pylsp")
	mkExec(pathDir, "pyright-langserver")
	basedPy := mkExec(pathDir, "basedpyright-langserver")

	// Go / Rust / C++。
	goplsBin := mkExec(pathDir, "gopls")
	raBin := mkExec(pathDir, "rust-analyzer")
	clangdBin := mkExec(pathDir, "clangd")

	envFn := func() []string { return []string{"PATH=" + pathDir} }

	// 默认安全策略：忽略仓库内 node_modules/.bin，仅使用系统 PATH。
	spec, err := ResolveServerSpec(ws, LangTypeScript, nil, envFn, nil)
	if err != nil {
		t.Fatalf("resolve ts: %v", err)
	}
	if spec.Name != "typescript-language-server" || spec.Command != globalTS || len(spec.Args) != 1 || spec.Args[0] != "--stdio" {
		t.Fatalf("default ResolveServerSpec must ignore node_modules/.bin, got: %+v (want %s)", spec, globalTS)
	}

	// 显式允许项目本地二进制时，node_modules/.bin 优先于全局 PATH。
	localSpec, err := ResolveServerSpecWithOptions(ws, LangTypeScript, nil, envFn, nil, true)
	if err != nil || localSpec.Command != localTS {
		t.Fatalf("explicit allowProjectBinaries should prefer localTS=%s, got spec=%+v err=%v", localTS, localSpec, err)
	}

	// 移除 typescript-language-server 后应平滑回落到 vtsls --stdio。
	_ = os.Remove(localTS)
	_ = os.Remove(globalTS)
	spec, err = ResolveServerSpec(ws, LangTypeScript, nil, envFn, nil)
	if err != nil || spec.Name != "vtsls" || len(spec.Args) != 1 || spec.Args[0] != "--stdio" {
		t.Fatalf("expected vtsls fallback, got spec=%+v err=%v", spec, err)
	}

	pySpec, err := ResolveServerSpec(ws, LangPython, nil, envFn, nil)
	if err != nil || pySpec.Name != "basedpyright-langserver" || pySpec.Command != basedPy {
		t.Fatalf("expected basedpyright-langserver priority, got %+v err=%v", pySpec, err)
	}
	_ = os.Remove(basedPy)
	pySpec, err = ResolveServerSpec(ws, LangPython, nil, envFn, nil)
	if err != nil || pySpec.Name != "pyright-langserver" {
		t.Fatalf("expected pyright-langserver fallback, got %+v err=%v", pySpec, err)
	}
	_ = os.Remove(filepath.Join(pathDir, "pyright-langserver"))
	pySpec, err = ResolveServerSpec(ws, LangPython, nil, envFn, nil)
	if err != nil || pySpec.Name != "pylsp" {
		t.Fatalf("expected pylsp fallback, got %+v err=%v", pySpec, err)
	}

	goSpec, err := ResolveServerSpec(ws, LangGo, nil, envFn, nil)
	if err != nil || goSpec.Command != goplsBin || len(goSpec.Args) != 1 || goSpec.Args[0] != "serve" {
		t.Fatalf("unexpected gopls spec: %+v err=%v", goSpec, err)
	}
	rsSpec, err := ResolveServerSpec(ws, LangRust, nil, envFn, nil)
	if err != nil || rsSpec.Command != raBin {
		t.Fatalf("unexpected rust-analyzer spec: %+v err=%v", rsSpec, err)
	}
	cppSpec, err := ResolveServerSpec(ws, LangCPP, nil, envFn, nil)
	if err != nil || cppSpec.Command != clangdBin {
		t.Fatalf("unexpected clangd spec: %+v err=%v", cppSpec, err)
	}

	// 验证 Windows PATHEXT 查找规则（跨平台纯逻辑测试）。
	winDir := t.TempDir()
	cmdFile := filepath.Join(winDir, "typescript-language-server.cmd")
	if err := os.WriteFile(cmdFile, []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatalf("write cmd: %v", err)
	}
	found, ok := lookupExecutableInDirs("typescript-language-server", []string{winDir}, "windows", ".EXE;.CMD;.BAT")
	if !ok || !strings.EqualFold(found, cmdFile) {
		t.Fatalf("expected windows .cmd lookup hit, got ok=%v found=%q", ok, found)
	}
}

func TestSlowStartupFirstQueryDegradesThenBecomesReady(t *testing.T) {
	ws := setupTSFixture(t)
	gate := newTCPGate(t)

	mgr := NewManager(Options{
		StartupTimeout:  60 * time.Millisecond,
		RequestTimeout:  5 * time.Second,
		ShutdownTimeout: 500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws, "MOCK_LSP_INIT_GATE="+gate.Addr()),
		},
	})
	defer func() {
		if err := mgr.CloseAll(context.Background()); err != nil {
			t.Fatalf("CloseAll: %v", err)
		}
	}()

	// 首问 references：initialize 被门控卡住超过 StartupTimeout，应快速降级到文本搜索而不杀死后台进程。
	first := mgr.ExecuteTool(context.Background(), ToolRequest{
		Operation: OpReferences,
		Path:      "src/core.ts",
		Symbol:    "parseConfig",
	}, ExecuteOptions{WorkspaceRoot: ws})

	if first.IsError {
		t.Fatalf("slow startup first references should degrade gracefully, got error: %s", first.Output)
	}
	if first.Details.Confidence != "text" || !first.Details.Degraded || first.Details.DegradeReason != "server_starting" {
		t.Fatalf("unexpected degraded details: %+v", first.Details)
	}
	if !strings.Contains(first.Output, "后台冷启动") || !strings.Contains(first.Output, "别名导入") {
		t.Fatalf("expected slow-startup notice in output:\n%s", first.Output)
	}

	// 冷启动期间执行 rename 必须坚决拒绝。
	refusedRename := mgr.ExecuteTool(context.Background(), ToolRequest{
		Operation: OpRename,
		Path:      "src/core.ts",
		Symbol:    "parseConfig",
		NewName:   "parseSettings",
	}, ExecuteOptions{WorkspaceRoot: ws})
	if !refusedRename.IsError || refusedRename.Permission != PermissionWrite {
		t.Fatalf("rename during slow startup must be rejected, got: %+v", refusedRename)
	}

	// 确保子进程已到达 initialize 门控，随后放行后台初始化。
	select {
	case <-gate.arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("mock server did not reach initialize gate")
	}
	serversBefore := mgr.ActiveServers()
	if len(serversBefore) != 1 {
		t.Fatalf("expected 1 starting server in pool, got %d", len(serversBefore))
	}
	firstPID := serversBefore[0].PID
	gate.Release()

	// 复查：使用受锁 setter 调整等待时间再次查询，应复用同一个子进程并拿到精确语义结果（含别名调用 aliased.ts:4）。
	mgr.setStartupTimeout(5 * time.Second)

	second := mgr.ExecuteTool(context.Background(), ToolRequest{
		Operation: OpReferences,
		Path:      "src/core.ts",
		Symbol:    "parseConfig",
	}, ExecuteOptions{WorkspaceRoot: ws})

	if second.IsError {
		t.Fatalf("second references failed: %s", second.Output)
	}
	if second.Details.Confidence != "exact" || second.Details.Degraded {
		t.Fatalf("expected exact confidence after warmup, got %+v", second.Details)
	}
	if !strings.Contains(second.Output, "aliased.ts:4") {
		t.Fatalf("expected aliased call site in exact LSP references:\n%s", second.Output)
	}
	serversAfter := mgr.ActiveServers()
	if len(serversAfter) != 1 || serversAfter[0].PID != firstPID || !serversAfter[0].Ready {
		t.Fatalf("expected same server PID=%d to become ready, got %+v", firstPID, serversAfter)
	}
}

func TestIdleTenMinuteEvictionWithFakeClock(t *testing.T) {
	ws := setupTSFixture(t)
	clk := newFakeClock(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	stoppedCh := make(chan string, 4)

	mgr := NewManager(Options{
		Clock:             clk.Now,
		IdleTimeout:       DefaultIdleTimeout, // 10 分钟
		IdleCheckInterval: 1 * time.Hour,      // 禁用随机墙钟干扰，测试确定性驱动
		StartupTimeout:    5 * time.Second,
		ShutdownTimeout:   500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws),
		},
		OnServerStopped: func(_ string, _ Language, reason string) {
			stoppedCh <- reason
		},
	})
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	if _, err := mgr.Acquire(context.Background(), ws, LangTypeScript); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if len(mgr.ActiveServers()) != 1 {
		t.Fatalf("expected 1 active server")
	}

	// 9 分钟未达 10 分钟阈值，不应回收。
	clk.Advance(9 * time.Minute)
	if evicted := mgr.SweepIdle(); evicted != 0 {
		t.Fatalf("expected 0 evicted at 9m, got %d", evicted)
	}
	if len(mgr.ActiveServers()) != 1 {
		t.Fatalf("server should still be alive at 9m")
	}

	// 再推进 2 分钟（总计 11 分钟 ≥ 10 分钟），立即回收。
	clk.Advance(2 * time.Minute)
	if evicted := mgr.SweepIdle(); evicted != 1 {
		t.Fatalf("expected 1 evicted at 11m, got %d", evicted)
	}
	if len(mgr.ActiveServers()) != 0 {
		t.Fatalf("expected 0 active servers after idle eviction")
	}
	select {
	case reason := <-stoppedCh:
		if reason != "idle_timeout" {
			t.Fatalf("expected idle_timeout reason, got %q", reason)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing OnServerStopped callback")
	}
}

func TestLastSessionDetachStopsWorkspaceServers(t *testing.T) {
	ws1 := setupTSFixture(t)
	ws2 := setupTSFixture(t)
	stoppedCh := make(chan string, 8)

	mgr := NewManager(Options{
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws1),
		},
		OnServerStopped: func(_ string, _ Language, reason string) {
			stoppedCh <- reason
		},
	})
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	mgr.AttachSession("sess-parent", ws1)
	mgr.AttachSession("sess-sub", ws1)
	if got := mgr.SessionCount(ws1); got != 2 {
		t.Fatalf("expected 2 sessions on ws1, got %d", got)
	}
	if _, err := mgr.Acquire(context.Background(), ws1, LangTypeScript); err != nil {
		t.Fatalf("Acquire ws1: %v", err)
	}

	// 结束其中一个会话：仍有 sess-parent 绑定，LSP 必须保持运行。
	mgr.DetachSession("sess-sub")
	if got := mgr.SessionCount(ws1); got != 1 || len(mgr.ActiveServers()) != 1 {
		t.Fatalf("server must stay alive while 1 session remains: sessions=%d servers=%d", got, len(mgr.ActiveServers()))
	}

	// 最后一个会话切换到 ws2：ws1 归零应立即停服。
	mgr.AttachSession("sess-parent", ws2)
	if mgr.SessionCount(ws1) != 0 || mgr.SessionCount(ws2) != 1 {
		t.Fatalf("unexpected session counts after switch: ws1=%d ws2=%d", mgr.SessionCount(ws1), mgr.SessionCount(ws2))
	}
	if len(mgr.ActiveServers()) != 0 {
		t.Fatalf("ws1 server should be stopped after last session left")
	}
	select {
	case reason := <-stoppedCh:
		if reason != "last_session_detached" {
			t.Fatalf("expected last_session_detached, got %q", reason)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected stop callback on last session leave")
	}

	// 在 ws2 再次懒启动后，直接 DetachSession 末会话即停。
	if _, err := mgr.Acquire(context.Background(), ws2, LangTypeScript); err != nil {
		t.Fatalf("Acquire ws2: %v", err)
	}
	mgr.DetachSession("sess-parent")
	if len(mgr.ActiveServers()) != 0 {
		t.Fatalf("ws2 server should be stopped after final DetachSession")
	}
}

func TestShutdownForceKillsUnresponsiveServerGroup(t *testing.T) {
	ws := setupTSFixture(t)
	mgr := NewManager(Options{
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 120 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws, "MOCK_LSP_IGNORE_SHUTDOWN=1"),
		},
	})

	cli, err := mgr.Acquire(context.Background(), ws, LangTypeScript)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	pid := cli.PID()
	if pid <= 0 {
		t.Fatalf("expected valid child PID, got %d", pid)
	}

	start := time.Now()
	if err := mgr.CloseAll(context.Background()); err != nil {
		t.Fatalf("CloseAll failed on hung server: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("force-kill shutdown took too long: %v", elapsed)
	}
	if err := assertProcessGone(pid); err != nil {
		t.Fatalf("expected child process pid=%d to be terminated (ESRCH), got err=%v", pid, err)
	}
}

func TestConcurrentAcquireAndCloseAllRaceFree(t *testing.T) {
	ws := setupTSFixture(t)
	mgr := NewManager(Options{
		StartupTimeout:  5 * time.Second,
		RequestTimeout:  5 * time.Second,
		ShutdownTimeout: 500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws),
		},
	})

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		id := i
		go func() {
			defer wg.Done()
			sid := "s-" + string(rune('a'+id))
			mgr.AttachSession(sid, ws)
			res := mgr.ExecuteTool(context.Background(), ToolRequest{
				Operation: OpReferences,
				Path:      "src/core.ts",
				Symbol:    "parseConfig",
			}, ExecuteOptions{WorkspaceRoot: ws})
			if res.IsError {
				errs <- errors.New(res.Output)
				return
			}
			_, _ = mgr.CollectPostWriteDiagnostics(context.Background(), ws, "src/core.ts")
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent worker error: %v", err)
	}
	if len(mgr.ActiveServers()) != 1 {
		t.Fatalf("expected single pooled server for workspace+language, got %d", len(mgr.ActiveServers()))
	}
	if err := mgr.CloseAll(context.Background()); err != nil {
		t.Fatalf("CloseAll: %v", err)
	}
	// 幂等二次 CloseAll 不报错也不死锁。
	if err := mgr.CloseAll(context.Background()); err != nil {
		t.Fatalf("second CloseAll: %v", err)
	}
}
