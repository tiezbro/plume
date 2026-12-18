package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plume/internal/core/workspace"
	"plume/internal/core/workspace/approval"
)

func TestMissingTypeScriptServerDegradesSearchAndRefusesRename(t *testing.T) {
	ws := setupTSFixture(t)
	// 空 LookPath 模拟本机未安装 typescript-language-server 与 vtsls。
	mgr := NewManager(Options{
		LookPath: func(string, Language, ServerCandidate, []string) (string, bool) { return "", false },
		EnvFunc:  func() []string { return []string{"PATH="} },
	})
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	// 查询类 references 降级为同语言文件文本搜索，并明确说明可能漏掉别名导入与给出安装指引。
	refRes := mgr.ExecuteTool(context.Background(), ToolRequest{
		Operation: OpReferences,
		Path:      "src/core.ts",
		Symbol:    "parseConfig",
	}, ExecuteOptions{WorkspaceRoot: ws})

	if refRes.IsError {
		t.Fatalf("expected degraded text search instead of error, got: %s", refRes.Output)
	}
	if refRes.Permission != PermissionRead {
		t.Fatalf("expected read permission for references, got %q", refRes.Permission)
	}
	if refRes.Details.Confidence != "text" || !refRes.Details.Degraded || refRes.Details.DegradeReason != "server_missing" {
		t.Fatalf("unexpected fallback details: %+v", refRes.Details)
	}
	if !strings.Contains(refRes.Output, "文本搜索找到") || !strings.Contains(refRes.Output, "别名导入") || !strings.Contains(refRes.Output, "typescript-language-server") {
		t.Fatalf("fallback output missing required warning or install hint:\n%s", refRes.Output)
	}

	// 缺失语言服务器时，rename 必须坚决拒绝（无论 apply 是 false 还是 true）。
	for _, apply := range []bool{false, true} {
		renRes := mgr.ExecuteTool(context.Background(), ToolRequest{
			Operation: OpRename,
			Path:      "src/core.ts",
			Symbol:    "parseConfig",
			NewName:   "parseSettings",
			Apply:     apply,
		}, ExecuteOptions{WorkspaceRoot: ws})
		if !renRes.IsError {
			t.Fatalf("rename(apply=%v) must fail when server is missing, got: %s", apply, renRes.Output)
		}
		if renRes.Permission != PermissionWrite {
			t.Fatalf("rename must carry write permission class, got %q", renRes.Permission)
		}
		if !strings.Contains(renRes.Output, "拒绝执行 rename") || !strings.Contains(renRes.Output, "typescript-language-server") {
			t.Fatalf("rename refusal output missing reason/hint:\n%s", renRes.Output)
		}
	}

	// 确认源文件分毫未动。
	raw, err := os.ReadFile(filepath.Join(ws, "src", "core.ts"))
	if err != nil || !strings.Contains(string(raw), "parseConfig") {
		t.Fatalf("core.ts should remain untouched, err=%v content=%s", err, raw)
	}
}

func TestAllNineOperationsAndRenamePreviewVsApply(t *testing.T) {
	ws := setupTSFixture(t)
	// 给 src/core.ts 写入 UTF-8 BOM + CRLF，验证 rename apply=true 完好保真编码与换行。
	corePath := filepath.Join(ws, "src", "core.ts")
	bomCRLF := append([]byte{0xEF, 0xBB, 0xBF}, []byte("export function parseConfig(text: string): object {\r\n\treturn JSON.parse(text);\r\n}\r\n")...)
	if err := os.WriteFile(corePath, bomCRLF, 0o644); err != nil {
		t.Fatalf("write bom crlf core.ts: %v", err)
	}

	mgr := NewManager(Options{
		StartupTimeout:  5 * time.Second,
		RequestTimeout:  5 * time.Second,
		ShutdownTimeout: 500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws),
		},
	})
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	opts := ExecuteOptions{WorkspaceRoot: ws}
	ctx := context.Background()

	// 1. definition (含别名 JSON 解析测试)
	req, err := ParseToolRequest(json.RawMessage(`{"op":"definition","filePath":"src/aliased.ts","symbol":"parseConfig"}`))
	if err != nil {
		t.Fatalf("ParseToolRequest: %v", err)
	}
	defRes := mgr.ExecuteTool(ctx, req, opts)
	if defRes.IsError || !strings.Contains(defRes.Output, "core.ts:1:17") || defRes.Details.Confidence != "exact" {
		t.Fatalf("definition unexpected: %+v", defRes)
	}

	// 2. references
	refRes := mgr.ExecuteTool(ctx, ToolRequest{Operation: OpReferences, Path: "src/core.ts", Symbol: "parseConfig"}, opts)
	if refRes.IsError || !strings.Contains(refRes.Output, "aliased.ts:4") || refRes.Details.Count != 3 {
		t.Fatalf("references unexpected: %+v", refRes)
	}

	// 3. hover
	hovRes := mgr.ExecuteTool(ctx, ToolRequest{Operation: OpHover, Path: "src/core.ts", Symbol: "parseConfig"}, opts)
	if hovRes.IsError || !strings.Contains(hovRes.Output, "function parseConfig") {
		t.Fatalf("hover unexpected: %+v", hovRes)
	}

	// 4. documentSymbol
	docRes := mgr.ExecuteTool(ctx, ToolRequest{Operation: OpDocumentSymbol, Path: "src/core.ts"}, opts)
	if docRes.IsError || !strings.Contains(docRes.Output, "[function] parseConfig") {
		t.Fatalf("documentSymbol unexpected: %+v", docRes)
	}

	// 5. workspaceSymbol
	wsRes := mgr.ExecuteTool(ctx, ToolRequest{Operation: OpWorkspaceSymbol, Query: "parseConfig"}, opts)
	if wsRes.IsError || !strings.Contains(wsRes.Output, "parseConfig (core)") {
		t.Fatalf("workspaceSymbol unexpected: %+v", wsRes)
	}

	// 6. implementation
	implRes := mgr.ExecuteTool(ctx, ToolRequest{Operation: OpImplementation, Path: "src/core.ts", Line: 1, Character: 17}, opts)
	if implRes.IsError || !strings.Contains(implRes.Output, "core.ts:1:1") {
		t.Fatalf("implementation unexpected: %+v", implRes)
	}

	// 7. callHierarchy
	chRes := mgr.ExecuteTool(ctx, ToolRequest{Operation: OpCallHierarchy, Path: "src/core.ts", Symbol: "parseConfig", Direction: "both"}, opts)
	if chRes.IsError || !strings.Contains(chRes.Output, "load") || !strings.Contains(chRes.Output, "JSON.parse") {
		t.Fatalf("callHierarchy unexpected: %+v", chRes)
	}

	// 8. diagnostics
	diagRes := mgr.ExecuteTool(ctx, ToolRequest{Operation: OpDiagnostics, Path: "src/core.ts"}, opts)
	if diagRes.IsError || !strings.Contains(diagRes.Output, "无诊断问题") {
		t.Fatalf("diagnostics unexpected: %+v", diagRes)
	}

	// 9a. rename 默认只读预览（不改写磁盘）
	prevReq, err := ParseToolRequest(json.RawMessage(`{"operation":"rename","path":"src/core.ts","symbol":"parseConfig","newName":"parseSettings"}`))
	if err != nil {
		t.Fatalf("ParseToolRequest rename: %v", err)
	}
	prevRes := mgr.ExecuteTool(ctx, prevReq, opts)
	if prevRes.IsError || prevRes.Permission != PermissionWrite || !strings.Contains(prevRes.Output, "重命名预览") || prevRes.Details.Count != 2 {
		t.Fatalf("rename preview unexpected: %+v", prevRes)
	}
	rawAfterPrev, _ := os.ReadFile(corePath)
	if !strings.Contains(string(rawAfterPrev), "parseConfig") {
		t.Fatalf("preview mode must not modify disk file")
	}

	// 9b. rename apply=true 原子写盘并保真 BOM + CRLF
	prevReq.Apply = true
	applyRes := mgr.ExecuteTool(ctx, prevReq, opts)
	if applyRes.IsError || len(applyRes.Details.ModifiedFiles) != 2 {
		t.Fatalf("rename apply unexpected: %+v", applyRes)
	}
	updatedCore, err := os.ReadFile(corePath)
	if err != nil {
		t.Fatalf("read updated core.ts: %v", err)
	}
	if !bytes.HasPrefix(updatedCore, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("rename apply lost UTF-8 BOM")
	}
	if !bytes.Contains(updatedCore, []byte("\r\n")) || !strings.Contains(string(updatedCore), "function parseSettings(") {
		t.Fatalf("rename apply lost CRLF or failed replacement: %q", string(updatedCore))
	}
	updatedAlias, _ := os.ReadFile(filepath.Join(ws, "src", "aliased.ts"))
	if !strings.Contains(string(updatedAlias), "import { parseSettings as pc }") {
		t.Fatalf("aliased.ts was not renamed properly: %s", updatedAlias)
	}
}

func TestPermissionAlignmentAndPlanReadOnly(t *testing.T) {
	ws := setupTSFixture(t)
	mgr := NewManager(Options{
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws),
		},
	})
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	// 1. 计划模式（EffectiveReadOnly=true）放行只读查询，但坚决拦截 rename。
	planAuth := &ScopeAuthorizer{
		Scope:             workspace.Scope{CWD: ws},
		Permission:        approval.PermissionAuto,
		EffectiveReadOnly: true,
	}
	readRes := mgr.ExecuteTool(context.Background(), ToolRequest{
		Operation: OpHover, Path: "src/core.ts", Symbol: "parseConfig",
	}, ExecuteOptions{WorkspaceRoot: ws, Authorizer: planAuth})
	if readRes.IsError {
		t.Fatalf("plan read-only should allow hover, got: %s", readRes.Output)
	}
	renameRes := mgr.ExecuteTool(context.Background(), ToolRequest{
		Operation: OpRename, Path: "src/core.ts", Symbol: "parseConfig", NewName: "x",
	}, ExecuteOptions{WorkspaceRoot: ws, Authorizer: planAuth})
	if !renameRes.IsError {
		t.Fatalf("plan read-only must deny rename")
	}

	// 2. rename apply=true 涉及多文件时，若第二个文件写审批被拒，所有文件均不得改动。
	var asked []string
	partialDenyAuth := &ScopeAuthorizer{
		Scope:      workspace.Scope{CWD: ws},
		Permission: approval.PermissionAsk,
		Ask: func(_ context.Context, p ApprovalPrompt) (bool, error) {
			asked = append(asked, filepath.Base(p.Path))
			// 允许 core.ts，拒绝 aliased.ts。
			return filepath.Base(p.Path) == "core.ts", nil
		},
	}
	deniedApply := mgr.ExecuteTool(context.Background(), ToolRequest{
		Operation: OpRename, Path: "src/core.ts", Symbol: "parseConfig", NewName: "parseSettings", Apply: true,
	}, ExecuteOptions{WorkspaceRoot: ws, Authorizer: partialDenyAuth})
	if !deniedApply.IsError {
		t.Fatalf("expected failure when one target file write is denied")
	}
	rawCore, _ := os.ReadFile(filepath.Join(ws, "src", "core.ts"))
	if !strings.Contains(string(rawCore), "parseConfig") {
		t.Fatalf("core.ts must not be partially modified when aliased.ts write was denied")
	}
}

func TestPostWriteDiagnosticsHookRulesAndLimits(t *testing.T) {
	ws := setupTSFixture(t)
	corePath := filepath.Join(ws, "src", "core.ts")

	mgr := NewManager(Options{
		StartupTimeout:   5 * time.Second,
		PostWriteTimeout: DefaultPostWriteTimeout, // ≤ 2s
		ShutdownTimeout:  500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws),
		},
	})
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	// 1. 服务器尚未启动时：零阻塞直接返回空，绝不触发冷启动！
	idleRes, err := mgr.CollectPostWriteDiagnostics(context.Background(), ws, corePath)
	if err != nil || idleRes.Formatted != "" || len(mgr.ActiveServers()) != 0 {
		t.Fatalf("unstarted server must return empty without spawning: res=%+v err=%v servers=%d", idleRes, err, len(mgr.ActiveServers()))
	}

	// 2. 启动服务器后写入触发 14 条 Error + Warning + Info + Hint 的文件。
	if _, err := mgr.Acquire(context.Background(), ws, LangTypeScript); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := os.WriteFile(corePath, []byte("// TRIGGER_MANY_ERRORS\nexport const x: number = 'bad';\n"), 0o644); err != nil {
		t.Fatalf("write broken file: %v", err)
	}
	res, err := mgr.CollectPostWriteDiagnostics(context.Background(), ws, corePath)
	if err != nil {
		t.Fatalf("CollectPostWriteDiagnostics: %v", err)
	}
	if len(res.Errors) != MaxPostWriteErrors || res.TotalErrors != 14 || res.Truncated != 4 {
		t.Fatalf("expected 10/14 errors (truncated 4), got len=%d total=%d trunc=%d", len(res.Errors), res.TotalErrors, res.Truncated)
	}
	for _, d := range res.Errors {
		if d.Severity != SeverityError {
			t.Fatalf("non-error diagnostic leaked into post-write output: %+v", d)
		}
	}
	if strings.Contains(res.Formatted, "warning") || strings.Contains(res.Formatted, "info note") || strings.Contains(res.Formatted, "hint suggestion") {
		t.Fatalf("Warning/Info/Hint must be filtered out:\n%s", res.Formatted)
	}
	if !strings.Contains(res.Formatted, "另有 4 条未展示") || !strings.Contains(res.Formatted, "src/core.ts:1:3") {
		t.Fatalf("unexpected formatted error output:\n%s", res.Formatted)
	}

	// 3. 文件修复后仅有 Warning 与 Info，写后诊断应为空字符串。
	if err := os.WriteFile(corePath, []byte("// ONLY_WARNINGS\nexport const ok = 1;\n"), 0o644); err != nil {
		t.Fatalf("write warnings-only file: %v", err)
	}
	cleanRes, err := mgr.CollectPostWriteDiagnostics(context.Background(), ws, corePath)
	if err != nil || cleanRes.Formatted != "" || len(cleanRes.Errors) != 0 {
		t.Fatalf("expected empty post-write diagnostics when only warnings exist, got res=%+v err=%v", cleanRes, err)
	}

	// 4. 静默不推诊断的服务器：验证不会死等并按 PostWriteTimeout 安全退出。
	silentMgr := NewManager(Options{
		StartupTimeout:   5 * time.Second,
		PostWriteTimeout: 80 * time.Millisecond,
		ShutdownTimeout:  500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws, "MOCK_LSP_SILENT_DIAG=1"),
		},
	})
	defer func() { _ = silentMgr.CloseAll(context.Background()) }()
	if _, err := silentMgr.Acquire(context.Background(), ws, LangTypeScript); err != nil {
		t.Fatalf("Acquire silent: %v", err)
	}
	start := time.Now()
	timeoutRes, err := silentMgr.CollectPostWriteDiagnostics(context.Background(), ws, corePath)
	if err != nil || !timeoutRes.TimedOut || timeoutRes.Formatted != "" {
		t.Fatalf("expected bounded timeout empty result, got res=%+v err=%v", timeoutRes, err)
	}
	if elapsed := time.Since(start); elapsed > DefaultPostWriteTimeout {
		t.Fatalf("post-write diagnostics exceeded 2s budget: %v", elapsed)
	}
}

func TestEditorBridgeUTF16AndURI(t *testing.T) {
	// 验证含中文与 emoji（UTF-16 代理对占 2 单元）的字节偏移 ↔ Position 往返精度。
	sample := "const label = \"你好🚀world\";\nconst n = 42;\n"
	worldOff := strings.Index(sample, "world")
	pos := OffsetToPosition(sample, worldOff)
	if pos.Line != 0 || pos.Character != 19 {
		t.Fatalf("unexpected UTF-16 position for 'world': %+v", pos)
	}
	if back := PositionToOffset(sample, pos); back != worldOff {
		t.Fatalf("PositionToOffset roundtrip mismatch: got %d want %d", back, worldOff)
	}

	// 验证 Windows 盘符与空格 URI 双向转换。
	winURI := fileURIForOS(`C:\Users\dev\my project\app.ts`, "windows")
	if !strings.HasPrefix(winURI, "file:///C:/Users/dev/my%20project/app.ts") {
		t.Fatalf("unexpected windows file URI: %s", winURI)
	}
	winPath, err := uriToPathForOS(winURI, "windows")
	if err != nil || winPath != `C:\Users\dev\my project\app.ts` {
		t.Fatalf("unexpected windows path roundtrip: path=%q err=%v", winPath, err)
	}

	// 端到端测试编辑器桥接诊断订阅、补全与悬停消费。
	ws := setupTSFixture(t)
	corePath := filepath.Join(ws, "src", "core.ts")
	diagCh := make(chan []Diagnostic, 4)

	mgr := NewManager(Options{
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 500 * time.Millisecond,
		ServerOverrides: map[Language]ServerSpec{
			LangTypeScript: mockServerSpec(t, LangTypeScript, ws),
		},
	})
	defer func() { _ = mgr.CloseAll(context.Background()) }()
	unsub := mgr.SubscribeDiagnostics(func(_ string, _ Language, _ string, diags []Diagnostic) {
		diagCh <- diags
	})
	defer unsub()

	raw, _ := os.ReadFile(corePath)
	content := string(raw)
	comps, err := mgr.EditorComplete(context.Background(), ws, corePath, content, 16, "")
	if err != nil || len(comps) != 2 {
		t.Fatalf("EditorComplete failed: comps=%+v err=%v", comps, err)
	}
	if comps[0].Kind != EditorCompletionFunction || comps[0].InsertSnippet != "parseConfig(${1:text})" || comps[0].Documentation != "解析配置文件 JSON" {
		t.Fatalf("unexpected completion[0]: %+v", comps[0])
	}
	if comps[1].Kind != EditorCompletionConstant || comps[1].Insert != "PORT" {
		t.Fatalf("unexpected completion[1]: %+v", comps[1])
	}

	eh, err := mgr.EditorHover(context.Background(), ws, corePath, content, 18)
	if err != nil || eh == nil || !strings.Contains(eh.Markdown, "function parseConfig") || eh.Start != 16 || eh.End != 27 {
		t.Fatalf("unexpected EditorHover: %+v err=%v", eh, err)
	}

	// 触发一次诊断推送并验证 EditorDiagnostics 字节偏移和严重级别映射。
	badContent := "// TRIGGER_MANY_ERRORS\nexport const a = 1;\n"
	if err := os.WriteFile(corePath, []byte(badContent), 0o644); err != nil {
		t.Fatalf("write core.ts: %v", err)
	}
	if _, err := mgr.CollectPostWriteDiagnostics(context.Background(), ws, corePath); err != nil {
		t.Fatalf("CollectPostWriteDiagnostics: %v", err)
	}
	select {
	case <-diagCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected SubscribeDiagnostics notification")
	}
	edDiags := mgr.EditorDiagnostics(ws, corePath, badContent)
	if len(edDiags) == 0 || edDiags[0].Severity != EditorSeverityError || edDiags[0].Start != 2 || edDiags[0].End != 8 {
		t.Fatalf("unexpected EditorDiagnostics: %+v", edDiags)
	}
}
