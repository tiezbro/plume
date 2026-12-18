package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestAlwaysAllowStorePersistRevokeAndPermissions(t *testing.T) {
	dir := t.TempDir()
	s := NewAlwaysAllowStore(dir)

	g1 := AlwaysAllowGrant{Subject: "read:/tmp/docs"}
	g2 := AlwaysAllowGrant{Subject: "bash:git"}
	if err := s.Grant(g1); err != nil {
		t.Fatalf("Grant g1 失败：%v", err)
	}
	if err := s.Grant(g1); err != nil {
		t.Fatalf("重复 Grant 应去重且成功：%v", err)
	}
	if err := s.Grant(g2); err != nil {
		t.Fatalf("Grant g2 失败：%v", err)
	}
	if err := s.Grant(AlwaysAllowGrant{Subject: "   "}); err != nil {
		t.Fatalf("空白 subject 应安全忽略：%v", err)
	}

	if got := s.List(); len(got) != 2 {
		t.Fatalf("去重后应有 2 条授权，实际=%+v", got)
	}
	info, err := os.Stat(filepath.Join(dir, alwaysAllowFileName))
	if err != nil {
		t.Fatalf("落盘文件缺失：%v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("权限应为 0600，实际=%04o", info.Mode().Perm())
	}

	// 模拟重启重新加载。
	reloaded := NewAlwaysAllowStore(dir)
	if !reloaded.Has(g1) || !reloaded.Has(g2) {
		t.Fatalf("重启后应保留授权：%v", reloaded.List())
	}

	if err := reloaded.Revoke(g1); err != nil {
		t.Fatalf("Revoke 失败：%v", err)
	}
	if reloaded.Has(g1) || !reloaded.Has(g2) {
		t.Fatalf("单条撤销状态异常：%v", reloaded.List())
	}
	if err := reloaded.Clear(); err != nil {
		t.Fatalf("Clear 失败：%v", err)
	}
	if len(reloaded.List()) != 0 {
		t.Fatalf("清空后列表应为空：%v", reloaded.List())
	}

	// 验证不会绕过 PrefsWriter 覆写 preferences.json，且撤销后不会从旧 preferences.json 复活。
	legacyDir := t.TempDir()
	prefsBody := `{"theme":"dark","alwaysAllow":[{"subject":"read:/legacy"}]}`
	if err := os.WriteFile(filepath.Join(legacyDir, prefsFileName), []byte(prefsBody), 0o600); err != nil {
		t.Fatal(err)
	}
	migrated := NewAlwaysAllowStore(legacyDir)
	if !migrated.Has(AlwaysAllowGrant{Subject: "read:/legacy"}) {
		t.Fatal("首次未建 always_allow.json 时应兼容迁移旧 preferences.json 授权")
	}
	if err := migrated.Revoke(AlwaysAllowGrant{Subject: "read:/legacy"}); err != nil {
		t.Fatal(err)
	}
	afterRevoke := NewAlwaysAllowStore(legacyDir)
	if afterRevoke.Has(AlwaysAllowGrant{Subject: "read:/legacy"}) {
		t.Fatal("撤销后重新加载不得从旧 preferences.json 复活已撤销授权")
	}
	rawPrefs, err := os.ReadFile(filepath.Join(legacyDir, prefsFileName))
	if err != nil || string(rawPrefs) != prefsBody {
		t.Fatalf("AlwaysAllowStore 不得直接覆写 preferences.json：got=%q err=%v", string(rawPrefs), err)
	}
}

func TestAlwaysAllowRespectsMustAskHumanAndConcurrentRace(t *testing.T) {
	dir := t.TempDir()
	s := NewAlwaysAllowStore(dir)
	if err := s.Grant(AlwaysAllowGrant{Subject: "read:/secret"}); err != nil {
		t.Fatal(err)
	}

	asked := 0
	tc := &ToolContext{
		alwaysStore: s,
		approver: func(context.Context, ApprovalRequest) (ApprovalDecision, error) {
			asked++
			return DecisionDeny, nil
		},
	}

	// AllowAlways=false（如 MustAskHuman 敏感路径）即使名单里有同 subject 也绝不能自动放行。
	ok, err := tc.Approve(context.Background(), ApprovalRequest{
		Subject:     "read:/secret",
		AllowAlways: false,
	})
	if err != nil || ok || asked != 1 {
		t.Fatalf("AllowAlways=false 不应命中永久授权：ok=%v err=%v asked=%d", ok, err, asked)
	}

	// AllowAlways=true 命中永久授权应直接放行，不触发 approver。
	ok, err = tc.Approve(context.Background(), ApprovalRequest{
		Subject:     "read:/secret",
		AllowAlways: true,
	})
	if err != nil || !ok || asked != 1 {
		t.Fatalf("AllowAlways=true 应命中永久授权直接放行：ok=%v err=%v asked=%d", ok, err, asked)
	}

	// 并发读写竞态检验。
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			g := AlwaysAllowGrant{Subject: "bash:cmd"}
			_ = s.Grant(g)
			_ = s.Has(g)
			_ = s.List()
			if id%2 == 0 {
				_ = s.Revoke(g)
			}
		}(i)
	}
	wg.Wait()
}

func TestFormatPluginGrantNamespaceAndEngineIsolation(t *testing.T) {
	cases := []struct {
		pluginID string
		engineID string
		want     string
	}{
		{pluginID: "", engineID: "", want: ""},
		{pluginID: "   ", engineID: "antigravity", want: ""},
		{pluginID: "/", engineID: "antigravity", want: ""},
		{pluginID: "com.plumeai.codex", engineID: "", want: "com.plumeai.codex"},
		{pluginID: "com.plumeai.codex", engineID: "   ", want: "com.plumeai.codex"},
		{pluginID: "com.plumeai.acp", engineID: "/", want: "com.plumeai.acp"},
		{pluginID: "com.plumeai.acp", engineID: "antigravity", want: "com.plumeai.acp/antigravity"},
		{pluginID: "com.plumeai.acp", engineID: "gemini", want: "com.plumeai.acp/gemini"},
		{pluginID: " com.plumeai.acp/ ", engineID: " /cursor/ ", want: "com.plumeai.acp/cursor"},
	}
	for _, tc := range cases {
		if got := FormatPluginGrantNamespace(tc.pluginID, tc.engineID); got != tc.want {
			t.Errorf("FormatPluginGrantNamespace(%q, %q) = %q, want %q", tc.pluginID, tc.engineID, got, tc.want)
		}
	}

	dir := t.TempDir()
	store := NewAlwaysAllowStore(dir)
	nsAntigravity := FormatPluginGrantNamespace("com.plumeai.acp", "antigravity")
	nsGemini := FormatPluginGrantNamespace("com.plumeai.acp", "gemini")
	nsBare := FormatPluginGrantNamespace("com.plumeai.acp", "")

	asked := 0
	tc := &ToolContext{
		SessionID:   "sess-multi-engine",
		alwaysStore: store,
		approver: func(context.Context, ApprovalRequest) (ApprovalDecision, error) {
			asked++
			return DecisionAlwaysAllow, nil
		},
	}

	// 1. 仅批准 com.plumeai.acp/antigravity 的永久授权，再次请求同引擎应命中缓存。
	dec, err := tc.ApproveDecision(context.Background(), ApprovalRequest{
		ToolName:    "acp.permission",
		Subject:     "bash:git status",
		Plugin:      nsAntigravity,
		AllowAlways: true,
	})
	if err != nil || dec != DecisionAlwaysAllow || asked != 1 {
		t.Fatalf("antigravity first grant got (%q, %v) asked=%d", dec, err, asked)
	}
	dec, err = tc.ApproveDecision(context.Background(), ApprovalRequest{
		ToolName:    "acp.permission",
		Subject:     "bash:git status",
		Plugin:      nsAntigravity,
		AllowAlways: true,
	})
	if err != nil || dec != DecisionAlwaysAllow || asked != 1 {
		t.Fatalf("antigravity cached grant should not re-prompt: (%q, %v) asked=%d", dec, err, asked)
	}

	// 2. 同插件另一引擎（gemini）、裸插件名、核心命名空间均绝不能借用 antigravity 永久授权。
	for _, otherNS := range []string{nsGemini, nsBare, ""} {
		prevAsked := asked
		if store.Has(AlwaysAllowGrant{Subject: "bash:git status", Plugin: otherNS}) {
			t.Fatalf("namespace %q must not inherit grant from %q", otherNS, nsAntigravity)
		}
		gotDec, gotErr := tc.ApproveDecision(context.Background(), ApprovalRequest{
			ToolName:    "acp.permission",
			Subject:     "bash:git status",
			Plugin:      otherNS,
			AllowAlways: true,
		})
		if gotErr != nil || gotDec != DecisionAlwaysAllow || asked != prevAsked+1 {
			t.Fatalf("namespace %q must trigger independent human prompt: (%q, %v) asked=%d->%d", otherNS, gotDec, gotErr, prevAsked, asked)
		}
	}

	// 3. 核验 0600 落盘、重启加载以及按单引擎精准撤销不影响同插件其他引擎。
	info, err := os.Stat(filepath.Join(dir, alwaysAllowFileName))
	if err != nil {
		t.Fatalf("always_allow.json 缺失：%v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("权限应为 0600，实际=%04o", info.Mode().Perm())
	}
	if err := store.Revoke(AlwaysAllowGrant{Subject: "bash:git status", Plugin: nsAntigravity}); err != nil {
		t.Fatalf("Revoke antigravity 失败：%v", err)
	}
	reloaded := NewAlwaysAllowStore(dir)
	if reloaded.Has(AlwaysAllowGrant{Subject: "bash:git status", Plugin: nsAntigravity}) {
		t.Fatal("撤销后 antigravity 授权不应残留")
	}
	if !reloaded.Has(AlwaysAllowGrant{Subject: "bash:git status", Plugin: nsGemini}) {
		t.Fatal("撤销 antigravity 不得误删同插件 gemini 授权")
	}

	// 4. 内存回退模式同样按 pluginID/engineID 严格隔离。
	memAsked := 0
	var memMu sync.Mutex
	memTC := &ToolContext{
		SessionID:   "sess-mem-multi-engine",
		alwaysMu:    &memMu,
		alwaysAllow: map[string]bool{},
		approver: func(context.Context, ApprovalRequest) (ApprovalDecision, error) {
			memAsked++
			return DecisionAlwaysAllow, nil
		},
	}
	if _, err := memTC.ApproveDecision(context.Background(), ApprovalRequest{
		Subject: "read:/tmp/repo", Plugin: nsAntigravity, AllowAlways: true,
	}); err != nil || memAsked != 1 {
		t.Fatalf("mem antigravity grant err=%v asked=%d", err, memAsked)
	}
	if _, err := memTC.ApproveDecision(context.Background(), ApprovalRequest{
		Subject: "read:/tmp/repo", Plugin: nsGemini, AllowAlways: true,
	}); err != nil || memAsked != 2 {
		t.Fatalf("mem gemini must not borrow antigravity grant: err=%v asked=%d", err, memAsked)
	}
}

func TestAlwaysAllowStoreCorruptBackupAndWriteFailureDoesNotMutateMemory(t *testing.T) {
	// 1. 损坏 always_allow.json 应隔离备份为 .corrupt-*.bak 并记录 LoadErr。
	corruptDir := t.TempDir()
	target := filepath.Join(corruptDir, alwaysAllowFileName)
	if err := os.WriteFile(target, []byte("{corrupt json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewAlwaysAllowStore(corruptDir)
	if s.LoadErr() == nil {
		t.Fatal("expected non-nil LoadErr for corrupt always_allow.json")
	}
	matches, err := filepath.Glob(filepath.Join(corruptDir, alwaysAllowFileName+".corrupt-*.bak"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected 1 corrupt backup file, got %v err=%v", matches, err)
	}

	// 2. 写盘失败时不得污染内存态，也不得触发 onChange。
	failDir := t.TempDir()
	failStore := NewAlwaysAllowStore(failDir)
	changed := 0
	failStore.SetOnChange(func() { changed++ })
	if err := os.Mkdir(filepath.Join(failDir, alwaysAllowFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := failStore.Grant(AlwaysAllowGrant{Subject: "bash:rm"}); err == nil {
		t.Fatal("expected Grant write failure when target path is a directory")
	}
	if failStore.Has(AlwaysAllowGrant{Subject: "bash:rm"}) || changed != 0 {
		t.Fatalf("failed Grant must not mutate memory or fire onChange: has=%v changed=%d", failStore.Has(AlwaysAllowGrant{Subject: "bash:rm"}), changed)
	}
}
