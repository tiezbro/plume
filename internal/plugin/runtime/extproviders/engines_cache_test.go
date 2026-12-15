// engines_cache_test.go 实证单飞登录 PATH 缓存、纯本地 os.Stat cliBinaryStatDigest 指纹、
// _engine-catalog-cache.json 磁盘命中零子进程、空列表/报错绝不写正缓存及 Force:true 强刷暴露错误。
package extproviders

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func writeFakeExecutable(t *testing.T, dir, name string, content []byte) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	full := filepath.Join(dir, name)
	if err := os.WriteFile(full, content, 0o755); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}

func TestAgentRegistryDiskCacheHitSpawnsZeroPluginRPCsAndInvalidatesOnFingerprintChange(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	binDir := filepath.Join(homeDir, ".agent-tools", "bin")
	binName := "demo-cli"
	if runtime.GOOS == "windows" {
		binName = "demo-cli.exe"
	}
	binPath := writeFakeExecutable(t, binDir, binName, []byte("#!/bin/sh\necho v1\n"))

	const pid = "com.example.cached"
	decl := []pluginapi.EngineDecl{{ID: "runner", DisplayName: "Demo Runner"}}
	meta := EnginePluginMetaFromCapabilities("1.0.0", "sha-manifest-v1", []pluginapi.CapabilityGrant{{
		Name:     pluginapi.CapProcessStdio,
		Binaries: []string{"demo-cli"},
		SearchHints: []pluginapi.BinarySearchHint{
			{Root: pluginapi.SearchHintRootHome, Subpath: ".agent-tools/bin"},
		},
	}})
	agentID := AgentID(pid, "runner")

	// 1. 首次冷启动未命中磁盘缓存：调用 1 次 ListEngineModels 并原子落盘。
	inv1 := newFakeEngineInvoker()
	inv1.models[pid] = []pluginapi.EngineModel{{EngineID: "runner", ModelID: "demo-1", Name: "Demo 1", ContextWindow: 128000}}
	inv1.commands[pid] = []pluginapi.EngineSlashCommand{{EngineID: "runner", Name: "inspect", Description: "Inspect repo"}}

	ar1 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv1, DataDir: dataDir})
	ar1.envOverride = map[string]string{"HOME": homeDir, "PATH": ""}
	if _, err := ar1.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	models1 := ar1.ModelsForAgent(agentID)
	if len(models1) != 1 || models1[0].Model.ModelID != "demo-1" || inv1.callCount(pid) != 1 {
		t.Fatalf("cold start mismatch: models=%+v calls=%d", models1, inv1.callCount(pid))
	}
	cacheFile := EngineCatalogCachePath(dataDir)
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("expected disk cache created at %s: %v", cacheFile, err)
	}

	// 2. 新建 AgentRegistry 模拟重启，同指纹命中磁盘缓存：拉起插件子进程 / ListEngineModels 次数必须严格为 0！
	inv2 := newFakeEngineInvoker()
	inv2.listErr[pid] = errors.New("must not be invoked on disk cache hit")
	ar2 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv2, DataDir: dataDir})
	ar2.envOverride = map[string]string{"HOME": homeDir, "PATH": ""}
	if _, err := ar2.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	models2 := ar2.ModelsForAgent(agentID)
	if inv2.callCount(pid) != 0 {
		t.Fatalf("disk cache hit must spawn 0 plugin RPCs, got %d", inv2.callCount(pid))
	}
	if len(models2) != 1 || models2[0].Model.ModelID != "demo-1" {
		t.Fatalf("unexpected cached models: %+v", models2)
	}
	if info, ok := ar2.FindAgent(agentID); !ok || !info.FromCache || info.Status != AgentStatusReady || info.ModelCount != 1 {
		t.Fatalf("expected FromCache=true Ready agent info, got ok=%v info=%+v", ok, info)
	}
	if cmds := ar2.SlashCommands(agentID, ""); len(cmds) != 1 || cmds[0].Name != "inspect" {
		t.Fatalf("expected cached slash commands restored without RPC, got %+v", cmds)
	}

	// 3. 修改本地 CLI 二进制大小/mtime -> cliBinaryStatDigest 变化 -> 自动失效并触发 1 次重探测。
	future := time.Now().Add(5 * time.Second)
	writeFakeExecutable(t, binDir, binName, []byte("#!/bin/sh\necho v2-upgraded-binary\n"))
	if err := os.Chtimes(binPath, future, future); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	inv3 := newFakeEngineInvoker()
	inv3.models[pid] = []pluginapi.EngineModel{{EngineID: "runner", ModelID: "demo-2", Name: "Demo 2"}}
	ar3 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv3, DataDir: dataDir})
	ar3.envOverride = map[string]string{"HOME": homeDir, "PATH": ""}
	if _, err := ar3.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	models3 := ar3.ModelsForAgent(agentID)
	if inv3.callCount(pid) != 1 || len(models3) != 1 || models3[0].Model.ModelID != "demo-2" {
		t.Fatalf("binary stat change must invalidate cache: calls=%d models=%+v", inv3.callCount(pid), models3)
	}

	// 4. 修改 manifestSHA256 -> 缓存失效并触发重探测。
	metaV2 := meta
	metaV2.ManifestSHA256 = "sha-manifest-v2"
	inv4 := newFakeEngineInvoker()
	inv4.models[pid] = []pluginapi.EngineModel{{EngineID: "runner", ModelID: "demo-3", Name: "Demo 3"}}
	ar4 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv4, DataDir: dataDir})
	ar4.envOverride = map[string]string{"HOME": homeDir, "PATH": ""}
	if _, err := ar4.SyncPlugin(pid, metaV2, decl); err != nil {
		t.Fatal(err)
	}
	models4 := ar4.ModelsForAgent(agentID)
	if inv4.callCount(pid) != 1 || len(models4) != 1 || models4[0].Model.ModelID != "demo-3" {
		t.Fatalf("manifest SHA change must invalidate cache: calls=%d models=%+v", inv4.callCount(pid), models4)
	}
}

func TestAgentRegistrySharedProcstdioResolverTracksNvmUpgrade(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX nvm layout test")
	}
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	nvmOld := filepath.Join(homeDir, ".nvm", "versions", "node", "v20.9.0", "bin")
	nvmNew := filepath.Join(homeDir, ".nvm", "versions", "node", "v20.12.0", "bin")
	writeFakeExecutable(t, nvmOld, "nvm-demo-cli", []byte("#!/bin/sh\necho v1\n"))

	const pid = "com.example.nvm"
	agentID := AgentID(pid, "runner")
	decl := []pluginapi.EngineDecl{{ID: "runner", DisplayName: "NVM Runner"}}
	meta := EnginePluginMeta{Version: "1.0.0", ManifestSHA256: "sha-nvm-v1", Binaries: []string{"nvm-demo-cli"}}

	// 1. 首次冷启动解析到 nvm v20.9.0 并写入磁盘缓存。
	inv1 := newFakeEngineInvoker()
	inv1.models[pid] = []pluginapi.EngineModel{{EngineID: "runner", ModelID: "m-v1", Name: "M v1"}}
	ar1 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv1, DataDir: dataDir})
	ar1.goosOverride = "linux"
	ar1.envOverride = map[string]string{"HOME": homeDir, "PATH": ""}
	if _, err := ar1.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	if got := ar1.ModelsForAgent(agentID); len(got) != 1 || got[0].Model.ModelID != "m-v1" {
		t.Fatalf("cold start mismatch: %+v", got)
	}

	// 2. 安装更高版本 nvm v20.12.0 的同名 CLI：共享 procstdio 解析器应优先命中新版路径并触发缓存失效重探。
	writeFakeExecutable(t, nvmNew, "nvm-demo-cli", []byte("#!/bin/sh\necho v2-new-nvm\n"))
	inv2 := newFakeEngineInvoker()
	inv2.models[pid] = []pluginapi.EngineModel{{EngineID: "runner", ModelID: "m-v2", Name: "M v2"}}
	ar2 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv2, DataDir: dataDir})
	ar2.goosOverride = "linux"
	ar2.envOverride = map[string]string{"HOME": homeDir, "PATH": ""}
	if _, err := ar2.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	if got := ar2.ModelsForAgent(agentID); inv2.callCount(pid) != 1 || len(got) != 1 || got[0].Model.ModelID != "m-v2" {
		t.Fatalf("nvm version upgrade must invalidate disk cache via shared procstdio resolver: calls=%d got=%+v", inv2.callCount(pid), got)
	}
}

func TestEmptyModelsAndErrorsNeverWritePositiveDiskCache(t *testing.T) {
	dataDir := t.TempDir()
	const emptyPID = "com.example.empty"
	const errPID = "com.example.fail"

	inv := newFakeEngineInvoker()
	inv.models[emptyPID] = nil // 返回空模型列表
	inv.listErr[errPID] = errors.New("cli not authenticated")

	ar := NewAgentRegistry(AgentRegistryConfig{Invoker: inv, DataDir: dataDir})
	meta := EnginePluginMeta{Version: "1.0.0", ManifestSHA256: "sha-1"}
	_, _ = ar.SyncPlugin(emptyPID, meta, []pluginapi.EngineDecl{{ID: "e1", DisplayName: "Empty"}})
	_, _ = ar.SyncPlugin(errPID, meta, []pluginapi.EngineDecl{{ID: "e2", DisplayName: "Fail"}})

	if got := ar.AllEngineModels(); len(got) != 0 {
		t.Fatalf("expected 0 models, got %+v", got)
	}
	cachePath := EngineCatalogCachePath(dataDir)
	if _, err := os.Stat(cachePath); !errors.Is(err, os.ErrNotExist) {
		raw, _ := os.ReadFile(cachePath)
		t.Fatalf("empty/error results must never write positive disk cache, found file: %s", string(raw))
	}

	// 验证下次查询依然可穿透重探，而不会被负缓存锁死。
	inv.mu.Lock()
	inv.models[emptyPID] = []pluginapi.EngineModel{{EngineID: "e1", ModelID: "now-available", Name: "Now Available"}}
	inv.mu.Unlock()
	recovered := ar.ModelsForAgent(AgentID(emptyPID, "e1"))
	if len(recovered) != 1 || recovered[0].Model.ModelID != "now-available" {
		t.Fatalf("expected recovery after initial empty response, got %+v", recovered)
	}
}

func TestCorruptDiskCacheDiscardedAndRebuiltAtomically(t *testing.T) {
	dataDir := t.TempDir()
	cachePath := EngineCatalogCachePath(dataDir)
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte("{corrupt-json!!!"), 0o600); err != nil {
		t.Fatal(err)
	}

	const pid = "com.example.rebuild"
	inv := newFakeEngineInvoker()
	inv.models[pid] = []pluginapi.EngineModel{{EngineID: "eng", ModelID: "m1", Name: "M1"}}
	ar := NewAgentRegistry(AgentRegistryConfig{Invoker: inv, DataDir: dataDir})
	meta := EnginePluginMeta{Version: "1.0.0", ManifestSHA256: "sha-1"}
	_, _ = ar.SyncPlugin(pid, meta, []pluginapi.EngineDecl{{ID: "eng", DisplayName: "Rebuild"}})

	models := ar.ModelsForAgent(AgentID(pid, "eng"))
	if len(models) != 1 || models[0].Model.ModelID != "m1" || inv.callCount(pid) != 1 {
		t.Fatalf("expected fallback RPC and rebuild after corrupt cache: models=%+v calls=%d", models, inv.callCount(pid))
	}

	// 重建后新的 AgentRegistry 应能无报错命中磁盘缓存且 0 次 RPC。
	inv2 := newFakeEngineInvoker()
	ar2 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv2, DataDir: dataDir})
	_, _ = ar2.SyncPlugin(pid, meta, []pluginapi.EngineDecl{{ID: "eng", DisplayName: "Rebuild"}})
	models2 := ar2.ModelsForAgent(AgentID(pid, "eng"))
	if inv2.callCount(pid) != 0 || len(models2) != 1 || models2[0].Model.ModelID != "m1" {
		t.Fatalf("rebuilt disk cache must serve hit with 0 RPCs: calls=%d models=%+v", inv2.callCount(pid), models2)
	}
}

func TestRefreshAgentBypassesCacheWithForceTrueAndExposesRealErrors(t *testing.T) {
	dataDir := t.TempDir()
	const pid = "com.example.force"
	agentID := AgentID(pid, "codex")
	meta := EnginePluginMeta{Version: "1.0.0", ManifestSHA256: "sha-1"}
	decls := []pluginapi.EngineDecl{{ID: "codex", DisplayName: "Codex"}}

	inv := newFakeEngineInvoker()
	inv.models[pid] = []pluginapi.EngineModel{{EngineID: "codex", ModelID: "gpt-v1", Name: "GPT v1"}}
	ar := NewAgentRegistry(AgentRegistryConfig{Invoker: inv, DataDir: dataDir})
	_, _ = ar.SyncPlugin(pid, meta, decls)

	// 先预热缓存。
	if got := ar.ModelsForAgent(agentID); len(got) != 1 || got[0].Model.ModelID != "gpt-v1" {
		t.Fatalf("warmup failed: %+v", got)
	}

	// 更新远端模型并调用 RefreshAgent：必须跳过内存/磁盘缓存并发送 Force:true + EngineID + CWD。
	inv.mu.Lock()
	inv.models[pid] = []pluginapi.EngineModel{{EngineID: "codex", ModelID: "gpt-v2", Name: "GPT v2"}}
	inv.commands[pid] = []pluginapi.EngineSlashCommand{{EngineID: "codex", Name: "proj-cmd", Description: "Local cmd"}}
	inv.mu.Unlock()

	refreshed, err := ar.RefreshAgent(context.Background(), agentID, "/ws/my-proj")
	if err != nil {
		t.Fatalf("RefreshAgent failed: %v", err)
	}
	if len(refreshed) != 1 || refreshed[0].Model.ModelID != "gpt-v2" {
		t.Fatalf("expected gpt-v2 after Force refresh, got %+v", refreshed)
	}
	reqs := inv.listReqs(pid)
	last := reqs[len(reqs)-1]
	if !last.Force || last.EngineID != "codex" || last.CWD != filepath.Clean("/ws/my-proj") {
		t.Fatalf("RefreshAgent must send Force:true + EngineID + CWD, got %+v", last)
	}
	// 新实例读取磁盘缓存应拿到刷新后的 gpt-v2（0 RPC）。
	invCheck := newFakeEngineInvoker()
	arCheck := NewAgentRegistry(AgentRegistryConfig{Invoker: invCheck, DataDir: dataDir})
	_, _ = arCheck.SyncPlugin(pid, meta, decls)
	if got := arCheck.ModelsForAgent(agentID); invCheck.callCount(pid) != 0 || len(got) != 1 || got[0].Model.ModelID != "gpt-v2" {
		t.Fatalf("disk cache should reflect refreshed gpt-v2 with 0 RPCs: calls=%d got=%+v", invCheck.callCount(pid), got)
	}

	// 当插件在 Force:true 强刷时报错，必须直接暴露真实错误给调用方，绝不吞错！
	wantErr := pluginapi.NewError(pluginapi.CodeProcessExited, "codex login expired")
	inv.mu.Lock()
	inv.listErr[pid] = wantErr
	inv.mu.Unlock()

	_, err = ar.RefreshAgent(context.Background(), agentID, "")
	if !errors.Is(err, wantErr) {
		t.Fatalf("RefreshAgent must expose real error without swallowing, got %v", err)
	}
	if info, ok := ar.FindAgent(agentID); !ok || info.Status != AgentStatusError || info.LastError != wantErr.Error() {
		t.Fatalf("expected AgentStatusError recorded after failed RefreshAgent, got ok=%v info=%+v", ok, info)
	}

	// 内置代理与不存在代理边界行为。
	if m, err := ar.RefreshAgent(context.Background(), DefaultHarnessID, ""); err != nil || len(m) != 0 {
		t.Fatalf("RefreshAgent(DefaultHarnessID) = (%+v, %v), want (nil, nil)", m, err)
	}
	if _, err := ar.RefreshAgent(context.Background(), "eng-missing-agent", ""); err == nil {
		t.Fatal("RefreshAgent(missing) must return error")
	}
}

func TestNoBinaryDigestDirectEngineCacheTTLExpirationAndProviderChanged(t *testing.T) {
	dataDir := t.TempDir()
	const pid = "com.plumeai.direct-acp"
	agentID := AgentID(pid, "antigravity")
	decl := []pluginapi.EngineDecl{{ID: "antigravity", DisplayName: "Antigravity"}}
	// 无 process.stdio 声明的直跑引擎插件，其 cliBinaryStatDigest 为 "none"。
	meta := EnginePluginMetaFromCapabilities("0.3.0", "sha-direct-v1", nil)

	curTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return curTime }

	// 1. 首次冷启拉取 v1 并写入磁盘缓存。
	inv1 := newFakeEngineInvoker()
	inv1.models[pid] = []pluginapi.EngineModel{{EngineID: "antigravity", ModelID: "direct-v1", Name: "Direct v1"}}
	ar1 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv1, DataDir: dataDir})
	ar1.diskStore.nowFn = nowFn
	if _, err := ar1.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	if got := ar1.ModelsForAgent(agentID); inv1.callCount(pid) != 1 || len(got) != 1 || got[0].Model.ModelID != "direct-v1" {
		t.Fatalf("cold start mismatch: calls=%d got=%+v", inv1.callCount(pid), got)
	}

	// 2. TTL 内（4m59s）新实例命中磁盘缓存，零插件 RPC。
	curTime = curTime.Add(defaultNoBinaryCacheTTL - time.Second)
	inv2 := newFakeEngineInvoker()
	inv2.listErr[pid] = errors.New("must not invoke within TTL")
	ar2 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv2, DataDir: dataDir})
	ar2.diskStore.nowFn = nowFn
	if _, err := ar2.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	if got := ar2.ModelsForAgent(agentID); inv2.callCount(pid) != 0 || len(got) != 1 || got[0].Model.ModelID != "direct-v1" {
		t.Fatalf("within-TTL cache hit expected 0 RPCs: calls=%d got=%+v", inv2.callCount(pid), got)
	}

	// 3. 超过 TTL（5m）新实例缓存自动失效并重新探测，拿到新模型 direct-v2 并刷新时间戳。
	curTime = curTime.Add(time.Second)
	inv3 := newFakeEngineInvoker()
	inv3.models[pid] = []pluginapi.EngineModel{{EngineID: "antigravity", ModelID: "direct-v2", Name: "Direct v2"}}
	ar3 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv3, DataDir: dataDir})
	ar3.diskStore.nowFn = nowFn
	if _, err := ar3.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	if got := ar3.ModelsForAgent(agentID); inv3.callCount(pid) != 1 || len(got) != 1 || got[0].Model.ModelID != "direct-v2" {
		t.Fatalf("expired no-binary cache must re-probe: calls=%d got=%+v", inv3.callCount(pid), got)
	}

	// 4. TTL 内收到 OnProviderChanged 立即清盘，下一次查询触发重探测。
	inv3.mu.Lock()
	inv3.models[pid] = []pluginapi.EngineModel{{EngineID: "antigravity", ModelID: "direct-v3", Name: "Direct v3"}}
	inv3.mu.Unlock()
	ar3.OnProviderChanged(pid)
	if got := ar3.ModelsForAgent(agentID); inv3.callCount(pid) != 2 || len(got) != 1 || got[0].Model.ModelID != "direct-v3" {
		t.Fatalf("OnProviderChanged must invalidate immediately within TTL: calls=%d got=%+v", inv3.callCount(pid), got)
	}

	// 5. 时钟回拨（now < UpdatedAtUnix）保守判定为过期并触发重探测。
	curTime = curTime.Add(-time.Minute)
	inv4 := newFakeEngineInvoker()
	inv4.models[pid] = []pluginapi.EngineModel{{EngineID: "antigravity", ModelID: "direct-v4", Name: "Direct v4"}}
	ar4 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv4, DataDir: dataDir})
	ar4.diskStore.nowFn = nowFn
	if _, err := ar4.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	if got := ar4.ModelsForAgent(agentID); inv4.callCount(pid) != 1 || len(got) != 1 || got[0].Model.ModelID != "direct-v4" {
		t.Fatalf("clock rollback must miss no-binary cache: calls=%d got=%+v", inv4.callCount(pid), got)
	}
}

func TestBinaryDigestCacheNotExpiredByNoBinaryTTL(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	binDir := filepath.Join(homeDir, "bin")
	binName := "tracked-cli"
	if runtime.GOOS == "windows" {
		binName = "tracked-cli.exe"
	}
	writeFakeExecutable(t, binDir, binName, []byte("#!/bin/sh\necho v1\n"))

	const pid = "com.example.tracked"
	agentID := AgentID(pid, "runner")
	decl := []pluginapi.EngineDecl{{ID: "runner", DisplayName: "Tracked"}}
	meta := EnginePluginMeta{Version: "1.0.0", ManifestSHA256: "sha-t1", Binaries: []string{"tracked-cli"}}

	curTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return curTime }

	inv1 := newFakeEngineInvoker()
	inv1.models[pid] = []pluginapi.EngineModel{{EngineID: "runner", ModelID: "m1", Name: "M1"}}
	ar1 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv1, DataDir: dataDir})
	ar1.envOverride = map[string]string{"HOME": homeDir, "PATH": binDir}
	ar1.diskStore.nowFn = nowFn
	if _, err := ar1.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	if got := ar1.ModelsForAgent(agentID); inv1.callCount(pid) != 1 || len(got) != 1 {
		t.Fatalf("cold start mismatch: calls=%d got=%+v", inv1.callCount(pid), got)
	}

	// 携带真实 cliBinaryStatDigest 的缓存不受 5 分钟无指纹 TTL 影响，1 小时后仍命中 0 RPC。
	curTime = curTime.Add(time.Hour)
	inv2 := newFakeEngineInvoker()
	inv2.listErr[pid] = errors.New("must not invoke when binary digest unchanged")
	ar2 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv2, DataDir: dataDir})
	ar2.envOverride = map[string]string{"HOME": homeDir, "PATH": binDir}
	ar2.diskStore.nowFn = nowFn
	if _, err := ar2.SyncPlugin(pid, meta, decl); err != nil {
		t.Fatal(err)
	}
	if got := ar2.ModelsForAgent(agentID); inv2.callCount(pid) != 0 || len(got) != 1 || got[0].Model.ModelID != "m1" {
		t.Fatalf("binary-fingerprinted cache must remain valid beyond no-binary TTL: calls=%d got=%+v", inv2.callCount(pid), got)
	}
}

func TestMultiEnginePartialInstallHydratesFromDiskWithoutCacheBusting(t *testing.T) {
	dataDir := t.TempDir()
	const pid = "com.plumeai.acp"
	meta := EnginePluginMetaFromCapabilities("0.3.0", "sha-acp-6slots", nil)
	decls := []pluginapi.EngineDecl{
		{ID: "antigravity", DisplayName: "Antigravity"},
		{ID: "gemini", DisplayName: "Gemini"},
		{ID: "opencode", DisplayName: "OpenCode"},
		{ID: "kiro", DisplayName: "Kiro"},
		{ID: "qwen", DisplayName: "Qwen"},
		{ID: "custom", DisplayName: "Custom"},
	}
	agyID := AgentID(pid, "antigravity")
	geminiID := AgentID(pid, "gemini")
	kiroID := AgentID(pid, "kiro")

	// 1. 冷启动：6 个 own_models 槽位仅装了 2 个 CLI（其余 4 个返回 0 模型）。
	inv1 := newFakeEngineInvoker()
	inv1.models[pid] = []pluginapi.EngineModel{
		{EngineID: "antigravity", ModelID: "agy-pro", Name: "Antigravity Pro"},
		{EngineID: "antigravity", ModelID: "agy-fast", Name: "Antigravity Fast"},
		{EngineID: "gemini", ModelID: "gemini-2.5", Name: "Gemini 2.5"},
	}
	inv1.commands[pid] = []pluginapi.EngineSlashCommand{
		{EngineID: "antigravity", Name: "plan", Description: "Enter plan"},
	}
	ar1 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv1, DataDir: dataDir})
	if _, err := ar1.SyncPlugin(pid, meta, decls); err != nil {
		t.Fatal(err)
	}

	got1 := ar1.AllEngineModels()
	if len(got1) != 3 || inv1.callCount(pid) != 1 {
		t.Fatalf("cold start expected 3 models and 1 RPC, got len=%d calls=%d", len(got1), inv1.callCount(pid))
	}
	// 连续调用 AllEngineModels 与查询未安装空槽位 kiro 均不得再次击穿缓存触发 RPC。
	if gotAgain := ar1.AllEngineModels(); len(gotAgain) != 3 || inv1.callCount(pid) != 1 {
		t.Fatalf("second AllEngineModels busted memory cache: len=%d calls=%d", len(gotAgain), inv1.callCount(pid))
	}
	if kiroModels := ar1.ModelsForAgent(kiroID); len(kiroModels) != 0 || inv1.callCount(pid) != 1 {
		t.Fatalf("querying empty slot kiro busted memory cache: models=%+v calls=%d", kiroModels, inv1.callCount(pid))
	}

	// 2. 重启新实例先调 AllEngineModels：命中磁盘缓存且严格 0 次 RPC。
	inv2 := newFakeEngineInvoker()
	inv2.listErr[pid] = errors.New("must not invoke RPC when partial multi-engine disk cache hits")
	ar2 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv2, DataDir: dataDir})
	if _, err := ar2.SyncPlugin(pid, meta, decls); err != nil {
		t.Fatal(err)
	}
	got2 := ar2.AllEngineModels()
	if inv2.callCount(pid) != 0 || len(got2) != 3 {
		t.Fatalf("disk hydration expected 0 RPCs and 3 models, got calls=%d len=%d", inv2.callCount(pid), len(got2))
	}
	if got2Again := ar2.AllEngineModels(); inv2.callCount(pid) != 0 || len(got2Again) != 3 {
		t.Fatalf("repeated AllEngineModels after disk hydration must spawn 0 RPCs, got calls=%d", inv2.callCount(pid))
	}
	if info, ok := ar2.FindAgent(agyID); !ok || info.Status != AgentStatusReady || !info.FromCache || info.ModelCount != 2 {
		t.Fatalf("installed slot antigravity info mismatch: ok=%v info=%+v", ok, info)
	}
	if info, ok := ar2.FindAgent(geminiID); !ok || info.Status != AgentStatusReady || !info.FromCache || info.ModelCount != 1 {
		t.Fatalf("installed slot gemini info mismatch: ok=%v info=%+v", ok, info)
	}
	if info, ok := ar2.FindAgent(kiroID); !ok || info.Status != AgentStatusIdle || info.FromCache || info.ModelCount != 0 {
		t.Fatalf("uninstalled slot kiro info mismatch: ok=%v info=%+v", ok, info)
	}
	if cmds := ar2.SlashCommands(agyID, ""); len(cmds) != 1 || cmds[0].Name != "plan" {
		t.Fatalf("expected cached slash commands restored for antigravity, got %+v", cmds)
	}

	// 3. 重启新实例直接先查询空槽位 kiro：同样整插件水合成功且严格 0 次 RPC。
	inv3 := newFakeEngineInvoker()
	inv3.listErr[pid] = errors.New("must not invoke RPC when querying empty slot after disk hit")
	ar3 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv3, DataDir: dataDir})
	if _, err := ar3.SyncPlugin(pid, meta, decls); err != nil {
		t.Fatal(err)
	}
	if gotKiro := ar3.ModelsForAgent(kiroID); inv3.callCount(pid) != 0 || len(gotKiro) != 0 {
		t.Fatalf("empty slot ModelsForAgent must hydrate from disk with 0 RPCs: calls=%d got=%+v", inv3.callCount(pid), gotKiro)
	}
	if gotAll := ar3.AllEngineModels(); inv3.callCount(pid) != 0 || len(gotAll) != 3 {
		t.Fatalf("AllEngineModels after empty-slot hydration expected 0 RPCs and 3 models, got calls=%d len=%d", inv3.callCount(pid), len(gotAll))
	}

	// 4. 用户后续安装 kiro 并主动单槽 RefreshAgent(Force:true)：跳过缓存拉取并合并写盘，不丢失已有槽位。
	inv1.mu.Lock()
	inv1.listFn = func(_ context.Context, _ string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
		if req.Force && req.EngineID == "kiro" {
			return pluginapi.EngineModelsResponse{
				Models: []pluginapi.EngineModel{{EngineID: "kiro", ModelID: "kiro-v3", Name: "Kiro v3"}},
			}, nil
		}
		return pluginapi.EngineModelsResponse{}, errors.New("unexpected non-force or wrong engine call")
	}
	inv1.mu.Unlock()
	refreshedKiro, err := ar1.RefreshAgent(context.Background(), kiroID, "")
	if err != nil || len(refreshedKiro) != 1 || refreshedKiro[0].Model.ModelID != "kiro-v3" {
		t.Fatalf("RefreshAgent(kiro) failed: models=%+v err=%v", refreshedKiro, err)
	}

	inv4 := newFakeEngineInvoker()
	inv4.listErr[pid] = errors.New("must not invoke RPC after merged disk save")
	ar4 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv4, DataDir: dataDir})
	if _, err := ar4.SyncPlugin(pid, meta, decls); err != nil {
		t.Fatal(err)
	}
	if got4 := ar4.AllEngineModels(); inv4.callCount(pid) != 0 || len(got4) != 4 {
		t.Fatalf("merged 3-of-6 disk cache expected 0 RPCs and 4 models, got calls=%d len=%d", inv4.callCount(pid), len(got4))
	}

	// 5. 若 RefreshAgent 把仅存的正缓存槽位也刷新为空，应清盘且恢复可穿透重探（反回归：整插件全空不锁负缓存）。
	invEmpty := newFakeEngineInvoker()
	invEmpty.models["com.plumeai.two"] = []pluginapi.EngineModel{{EngineID: "a", ModelID: "m1", Name: "M1"}}
	arEmpty := NewAgentRegistry(AgentRegistryConfig{Invoker: invEmpty, DataDir: dataDir})
	twoDecls := []pluginapi.EngineDecl{{ID: "a", DisplayName: "A"}, {ID: "b", DisplayName: "B"}}
	if _, err := arEmpty.SyncPlugin("com.plumeai.two", meta, twoDecls); err != nil {
		t.Fatal(err)
	}
	if got := arEmpty.AllEngineModels(); len(got) != 1 || invEmpty.callCount("com.plumeai.two") != 1 {
		t.Fatalf("two-slot warmup failed: len=%d calls=%d", len(got), invEmpty.callCount("com.plumeai.two"))
	}
	invEmpty.mu.Lock()
	invEmpty.models["com.plumeai.two"] = nil
	invEmpty.mu.Unlock()
	if _, err := arEmpty.RefreshAgent(context.Background(), AgentID("com.plumeai.two", "a"), ""); err != nil {
		t.Fatalf("RefreshAgent empty failed: %v", err)
	}
	invEmpty.mu.Lock()
	invEmpty.models["com.plumeai.two"] = []pluginapi.EngineModel{{EngineID: "b", ModelID: "m2", Name: "M2"}}
	invEmpty.mu.Unlock()
	if recovered := arEmpty.AllEngineModels(); len(recovered) != 1 || recovered[0].Model.ModelID != "m2" {
		t.Fatalf("expected re-probe recovery after all slots became empty, got %+v", recovered)
	}
}

func TestHasPendingModelLoadAgentsByPluginAndDiskMissShortCircuit(t *testing.T) {
	dataDir := t.TempDir()
	inv := newFakeEngineInvoker()
	inv.models["com.plumeai.multi"] = []pluginapi.EngineModel{
		{EngineID: "agy", ModelID: "gemini-2.5", Name: "Gemini 2.5"},
	}
	inv.listErr["com.plumeai.broken"] = errors.New("busy: maximum running plugin processes reached")

	ar := NewAgentRegistry(AgentRegistryConfig{Invoker: inv, DataDir: dataDir})
	meta := EnginePluginMeta{Version: "0.3.0", ManifestSHA256: "sha-multi"}
	decls := []pluginapi.EngineDecl{
		{ID: "agy", DisplayName: "AGY"},
		{ID: "gemini", DisplayName: "Gemini"},
		{ID: "kiro", DisplayName: "Kiro"},
	}
	if _, err := ar.SyncPlugin("com.plumeai.multi", meta, decls); err != nil {
		t.Fatal(err)
	}
	if _, err := ar.SyncPlugin("com.plumeai.broken", EnginePluginMeta{Version: "0.2.0", ManifestSHA256: "sha-broken"}, []pluginapi.EngineDecl{
		{ID: "pi", DisplayName: "Pi"},
	}); err != nil {
		t.Fatal(err)
	}

	if !ar.HasPendingModelLoad() {
		t.Fatal("cold start before probing must report HasPendingModelLoad=true")
	}

	// AgentsByPlugin 必须按插件 ID 单次分组返回全部外部引擎，跳过内置默认代理。
	byPlugin := ar.AgentsByPlugin()
	if len(byPlugin["com.plumeai.multi"]) != 3 || len(byPlugin["com.plumeai.broken"]) != 1 {
		t.Fatalf("AgentsByPlugin grouping mismatch: %+v", byPlugin)
	}
	if _, hasBuiltin := byPlugin[DefaultHarnessID]; hasBuiltin {
		t.Fatalf("AgentsByPlugin must exclude builtin default harness")
	}

	// 探测完成后：multi 的 2 个未安装空槽位与 broken 的错误态都不得令 HasPendingModelLoad 常驻 true。
	models := ar.AllEngineModels()
	if len(models) != 1 {
		t.Fatalf("expected 1 model from multi plugin, got %+v", models)
	}
	if ar.HasPendingModelLoad() {
		t.Fatal("HasPendingModelLoad must be false after multi-engine probe and error terminal state")
	}

	// 未命中磁盘缓存的 broken 插件在同代际重复查 SlashCommands 时必须短接探盘，不再反复进入 diskStore.Load。
	brokenAID := AgentID("com.plumeai.broken", "pi")
	_ = ar.SlashCommands(brokenAID, "")
	ar.mu.RLock()
	missGen := ar.plugins["com.plumeai.broken"].diskMissGen
	curGen := ar.plugins["com.plumeai.broken"].gen
	ar.mu.RUnlock()
	if missGen == 0 || missGen != curGen {
		t.Fatalf("expected diskMissGen=%d recorded after disk cache miss, got %d", curGen, missGen)
	}
	// 清空 diskStore 内存缓存后若仍重复读盘会重新置 cachedValid=true；短接后应维持 cachedValid=false。
	ar.diskStore.mu.Lock()
	ar.diskStore.cachedValid = false
	ar.diskStore.mu.Unlock()
	for i := 0; i < 10; i++ {
		_ = ar.SlashCommands(brokenAID, "")
	}
	ar.diskStore.mu.Lock()
	reRead := ar.diskStore.cachedValid
	ar.diskStore.mu.Unlock()
	if reRead {
		t.Fatal("repeated SlashCommands on same-gen disk miss must not re-read disk cache file")
	}
}
