// retired_generation_routing_test.go 覆盖清单切片深拷贝、热重载 ep.retired 跨代际路由、代际回调与停用/吊销/篡改/卸载强杀回归测试。
package pluginhost

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/capgate"
)

func TestCatalogDeepCopyEngineNativeToolsAndSearchHints(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")

	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "demo.deepcopy"), pluginapi.Manifest{
		ID:          "demo.deepcopy",
		Version:     "1.0.0",
		API:         pluginapi.V2_3Range,
		DisplayName: "DeepCopy Engine",
		Engines: []pluginapi.EngineDecl{{
			ID:          "eng-1",
			DisplayName: "Engine 1",
			NativeTools: []string{"fs", "shell", "search"},
		}},
		Capabilities: []pluginapi.CapabilityGrant{{
			Name:     pluginapi.CapProcessStdio,
			Binaries: []string{"demo-cli"},
			SearchHints: []pluginapi.BinarySearchHint{
				{Root: pluginapi.SearchHintRootHome, Subpath: ".local/bin", Glob: "demo-*", OS: "darwin"},
				{Root: pluginapi.SearchHintRootOpt, Subpath: "homebrew/bin"},
			},
		}},
	}, "k1", priv)

	type capSnap struct {
		callerGen uint64
		ctxGen    uint64
		subpath   string
		binary    string
	}
	capCalls := make(chan capSnap, 4)
	capRouter := capRouterFunc(func(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
		ctxGen, _ := capgate.InstanceGenFromContext(ctx)
		snap := capSnap{callerGen: req.Caller.InstanceGen, ctxGen: ctxGen}
		if len(req.Caller.Capabilities) > 0 {
			if len(req.Caller.Capabilities[0].SearchHints) > 0 {
				snap.subpath = req.Caller.Capabilities[0].SearchHints[0].Subpath
				req.Caller.Capabilities[0].SearchHints[0].Subpath = "MUTATED_IN_CAP"
			}
			if len(req.Caller.Capabilities[0].Binaries) > 0 {
				snap.binary = req.Caller.Capabilities[0].Binaries[0]
				req.Caller.Capabilities[0].Binaries[0] = "MUTATED_BIN"
			}
		}
		capCalls <- snap
		return json.RawMessage(`{"found":false}`), nil
	})

	launcher := newCapTriggerLauncher()
	host := New(Config{
		DataDir:          dataDir,
		TrustPolicy:      TrustPolicy{Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"demo."}}}},
		Launcher:         launcher,
		CapabilityRouter: capRouter,
	})
	defer func() { _ = host.Close(context.Background()) }()

	// 1. 篡改 Refresh 返回快照中的 EngineDecl.NativeTools 与 CapabilityGrant.SearchHints，宿主内部目录必须完全不受污染。
	refCat, err := host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	refCat.Plugins[0].Engines[0].NativeTools[0] = "MUTATED_REFRESH_TOOL"
	refCat.Plugins[0].Capabilities[0].SearchHints[0].Subpath = "MUTATED_REFRESH_HINT"
	refCat.Plugins[0].Capabilities[0].SearchHints[0].Root = pluginapi.SearchHintRootPath

	list1 := host.List()
	assertPristineDeepCopyCatalog(t, list1)

	// 2. 再次篡改 List 返回快照，验证后续 List 快照仍保持原始值。
	list1.Plugins[0].Engines[0].NativeTools[1] = "MUTATED_LIST_TOOL"
	list1.Plugins[0].Capabilities[0].SearchHints[1].Subpath = "MUTATED_LIST_HINT"
	assertPristineDeepCopyCatalog(t, host.List())

	// 3. 两次能力调用验证 CallerIdentity.InstanceGen 与 ctx.InstanceGen 匹配宿主代际，且上次篡改不影响下一次调用。
	for i := 0; i < 2; i++ {
		if _, err := host.ListEngineModels(context.Background(), "demo.deepcopy", pluginapi.EngineModelsRequest{EngineID: "eng-1"}); err != nil {
			t.Fatalf("ListEngineModels #%d failed: %v", i+1, err)
		}
		wantGen, ok := host.InstanceGen("demo.deepcopy")
		if !ok || wantGen == 0 {
			t.Fatalf("expected non-zero InstanceGen after start, got (%d, %v)", wantGen, ok)
		}
		snap := <-capCalls
		if snap.callerGen != wantGen || snap.ctxGen != wantGen {
			t.Fatalf("call #%d InstanceGen mismatch: caller=%d ctx=%d want=%d", i+1, snap.callerGen, snap.ctxGen, wantGen)
		}
		if snap.subpath != ".local/bin" {
			t.Fatalf("call #%d SearchHints polluted across capability calls: got %q", i+1, snap.subpath)
		}
		if snap.binary != "demo-cli" {
			t.Fatalf("call #%d Binaries polluted across capability calls: got %q", i+1, snap.binary)
		}
	}
}

func assertPristineDeepCopyCatalog(t *testing.T, cat Catalog) {
	t.Helper()
	if len(cat.Plugins) != 1 {
		t.Fatalf("expected 1 plugin, got %d", len(cat.Plugins))
	}
	p := cat.Plugins[0]
	wantTools := []string{"fs", "shell", "search"}
	if len(p.Engines) != 1 || len(p.Engines[0].NativeTools) != len(wantTools) {
		t.Fatalf("unexpected Engines: %+v", p.Engines)
	}
	for i, w := range wantTools {
		if p.Engines[0].NativeTools[i] != w {
			t.Fatalf("NativeTools[%d] = %q, want %q", i, p.Engines[0].NativeTools[i], w)
		}
	}
	if len(p.Capabilities) != 1 || len(p.Capabilities[0].SearchHints) != 2 {
		t.Fatalf("unexpected Capabilities: %+v", p.Capabilities)
	}
	h0 := p.Capabilities[0].SearchHints[0]
	h1 := p.Capabilities[0].SearchHints[1]
	if h0.Root != pluginapi.SearchHintRootHome || h0.Subpath != ".local/bin" || h0.Glob != "demo-*" || h0.OS != "darwin" {
		t.Fatalf("SearchHints[0] mutated: %+v", h0)
	}
	if h1.Root != pluginapi.SearchHintRootOpt || h1.Subpath != "homebrew/bin" {
		t.Fatalf("SearchHints[1] mutated: %+v", h1)
	}
}

type capRouterFunc func(ctx context.Context, req capgate.Request) (json.RawMessage, error)

func (f capRouterFunc) Invoke(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	return f(ctx, req)
}

// capTriggerLauncher 在处理 engine.models 时反向发起一次 process.stdio/resolve 能力调用，用于验证宿主传递的 CallerIdentity 与 ctx。
type capTriggerLauncher struct {
	nextPID int
}

func newCapTriggerLauncher() *capTriggerLauncher { return &capTriggerLauncher{nextPID: 300000} }
func (l *capTriggerLauncher) Available() bool    { return true }
func (l *capTriggerLauncher) Launch(_ context.Context, img VerifiedImage, _ LaunchPolicy) (Child, error) {
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	l.nextPID++
	child := &inProcMockChild{
		pid:    l.nextPID,
		stdinR: stdinR, stdinW: stdinW, stdoutR: stdoutR, stdoutW: stdoutW, stderrR: stderrR, stderrW: stderrW,
		stopCh: make(chan struct{}), doneCh: make(chan struct{}),
	}
	go func() {
		var writeMu sync.Mutex
		var capCh = make(chan pluginapi.Envelope, 4)
		writeEnv := func(env pluginapi.Envelope) error {
			writeMu.Lock()
			defer writeMu.Unlock()
			return pluginapi.WriteFrame(child.stdoutW, env)
		}
		defer func() {
			_ = child.stdinR.Close()
			_ = child.stdoutW.Close()
			_ = child.stderrW.Close()
			close(child.doneCh)
		}()
		br := bufio.NewReaderSize(child.stdinR, 64*1024)
		seq := 0
		for {
			env, err := pluginapi.ReadFrame(br)
			if err != nil {
				return
			}
			if env.Kind == pluginapi.KindResponse {
				capCh <- env
				continue
			}
			if env.Kind != pluginapi.KindRequest {
				continue
			}
			switch env.Op {
			case pluginapi.OpHello:
				req, _ := pluginapi.DecodeHelloRequest(env.Body)
				sel, _ := pluginapi.Negotiate(req.API, pluginapi.V2_3Range)
				raw, _ := json.Marshal(pluginapi.HelloResponse{
					PluginID: req.PluginID, PluginVersion: req.PluginVersion, ManifestSHA256: req.ManifestSHA256,
					Selected: sel, Nonce: req.Nonce, Concurrency: req.Concurrency,
				})
				_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: raw})
			case pluginapi.OpPing:
				_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)})
			case pluginapi.OpShutdown:
				_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)})
				return
			case pluginapi.OpEngineModels:
				seq++
				go func(reqID string, n int) {
					capBody, _ := json.Marshal(pluginapi.CapabilityRequest{
						Capability: pluginapi.CapProcessStdio,
						Action:     "resolve",
						Payload:    json.RawMessage(`{"binary":"demo-cli"}`),
					})
					_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindRequest, ID: fmt.Sprintf("p:%d", n), Op: pluginapi.OpCapabilityRequest, TimeoutMs: 5000, Body: capBody})
					select {
					case <-capCh:
					case <-child.stopCh:
						return
					}
					raw, _ := json.Marshal(pluginapi.EngineModelsResponse{Models: []pluginapi.EngineModel{{EngineID: "eng-1", ModelID: "m1", Name: "M1"}}})
					_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: reqID, OK: pluginapi.BoolPtr(true), Body: raw})
				}(env.ID, seq)
			}
		}
	}()
	return child, nil
}

func TestHotReloadRoutesSteerCancelAndStdioToRetiredInstance(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	pluginDir := filepath.Join(pluginsDir, "demo.reload")

	writeVersion := func(ver string) {
		installSignedManifestPlugin(t, pluginDir, pluginapi.Manifest{
			ID: "demo.reload", Version: ver, API: pluginapi.V2_3Range, DisplayName: "Reload Engine " + ver,
			Engines: []pluginapi.EngineDecl{{ID: "eng", DisplayName: "Eng", NativeTools: []string{"fs"}}},
		}, "k1", priv)
	}
	writeVersion("1.0.0")

	type routedRecord struct {
		version string
		id      string
	}
	turnStarted := make(chan routedRecord, 4)
	turnRelease := map[string]chan struct{}{
		"1.0.0": make(chan struct{}),
		"1.0.1": make(chan struct{}),
	}
	steerSeen := make(chan routedRecord, 8)
	cancelSeen := make(chan routedRecord, 8)
	stdioSeen := make(chan routedRecord, 8)

	launcher := newV21MockLauncher()
	launcher.peerAPIByPlugin["demo.reload"] = pluginapi.V2_3Range
	launcher.onEngineTurn = func(stopCh <-chan struct{}, img VerifiedImage, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, *pluginapi.Error) {
		turnStarted <- routedRecord{version: img.Version, id: req.TurnID}
		select {
		case <-turnRelease[img.Version]:
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok:" + img.Version}, nil
		case <-stopCh:
			return pluginapi.EngineTurnResult{StopReason: "aborted"}, nil
		}
	}
	launcher.onEngineSteer = func(img VerifiedImage, req pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, *pluginapi.Error) {
		steerSeen <- routedRecord{version: img.Version, id: req.TurnID}
		return pluginapi.EngineTurnSteerResponse{Accepted: true, Message: img.Version + ":" + req.Text}, nil
	}
	launcher.onEngineCancel = func(img VerifiedImage, body pluginapi.EngineTurnCancelBody) {
		cancelSeen <- routedRecord{version: img.Version, id: body.TurnID}
	}
	launcher.onProcessStdioEv = func(img VerifiedImage, ev pluginapi.ProcessStdioEvent) {
		stdioSeen <- routedRecord{version: img.Version, id: ev.ProcID}
	}

	type stoppedRec struct {
		pluginID string
		gen      uint64
	}
	stoppedCh := make(chan stoppedRec, 8)
	host := New(Config{
		DataDir:           dataDir,
		TrustPolicy:       TrustPolicy{Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"demo."}}}},
		Launcher:          launcher,
		HeartbeatInterval: 5 * time.Second, // 故意拉长心跳周期，验证 retired 排空立即回收不依赖心跳轮询
		OnInstanceStopped: func(pluginID string, gen uint64) {
			stoppedCh <- stoppedRec{pluginID: pluginID, gen: gen}
		},
	})
	defer func() { _ = host.Close(context.Background()) }()

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh v1 failed: %v", err)
	}

	// 1. 启动 v1.0.0 长回合 t1。
	t1Done := make(chan error, 1)
	go func() {
		_, err := host.StartEngineTurn(context.Background(), "demo.reload", pluginapi.EngineTurnRequest{
			TurnID: "t1", SessionID: "s1", EngineID: "eng", Text: "long-v1",
		}, nil)
		t1Done <- err
	}()
	if rec := <-turnStarted; rec.version != "1.0.0" || rec.id != "t1" {
		t.Fatalf("unexpected v1 start: %+v", rec)
	}
	gen1, ok := host.InstanceGen("demo.reload")
	if !ok || gen1 == 0 {
		t.Fatalf("expected gen1 > 0, got (%d, %v)", gen1, ok)
	}

	// 2. 热重载至 v1.0.1：v1.0.0 因 t1 在途退入 ep.retired，v1.0.1 作为新代启动并并发运行 t2。
	writeVersion("1.0.1")
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh v2 failed: %v", err)
	}
	t2Done := make(chan error, 1)
	go func() {
		_, err := host.StartEngineTurn(context.Background(), "demo.reload", pluginapi.EngineTurnRequest{
			TurnID: "t2", SessionID: "s2", EngineID: "eng", Text: "long-v2",
		}, nil)
		t2Done <- err
	}()
	if rec := <-turnStarted; rec.version != "1.0.1" || rec.id != "t2" {
		t.Fatalf("unexpected v2 start: %+v", rec)
	}
	gen2, ok := host.InstanceGen("demo.reload")
	if !ok || gen2 <= gen1 {
		t.Fatalf("expected monotonic gen2 > gen1 (%d), got (%d, %v)", gen1, gen2, ok)
	}

	// 3. 并发向旧代 t1 与新代 t2 发送 SteerEngineTurn，必须零错投。
	var wg sync.WaitGroup
	wg.Add(2)
	var steer1, steer2 pluginapi.EngineTurnSteerResponse
	var err1, err2 error
	go func() {
		defer wg.Done()
		steer1, err1 = host.SteerEngineTurn(context.Background(), "demo.reload", pluginapi.EngineTurnSteerRequest{
			TurnID: "t1", SessionID: "s1", EngineID: "eng", Text: "steer-v1",
		})
	}()
	go func() {
		defer wg.Done()
		steer2, err2 = host.SteerEngineTurn(context.Background(), "demo.reload", pluginapi.EngineTurnSteerRequest{
			TurnID: "t2", SessionID: "s2", EngineID: "eng", Text: "steer-v2",
		})
	}()
	wg.Wait()
	if err1 != nil || steer1.Message != "1.0.0:steer-v1" {
		t.Fatalf("t1 steer misrouted: resp=%+v err=%v", steer1, err1)
	}
	if err2 != nil || steer2.Message != "1.0.1:steer-v2" {
		t.Fatalf("t2 steer misrouted: resp=%+v err=%v", steer2, err2)
	}
	for i := 0; i < 2; i++ {
		rec := <-steerSeen
		if (rec.id == "t1" && rec.version != "1.0.0") || (rec.id == "t2" && rec.version != "1.0.1") {
			t.Fatalf("steer landed on wrong generation: %+v", rec)
		}
	}

	// 4. SendProcessStdioEventToGeneration 同时精准投递至 retired (gen1) 与 active (gen2)。
	if err := host.SendProcessStdioEventToGeneration("demo.reload", gen1, pluginapi.ProcessStdioEvent{ProcID: "p-v1", Kind: "stdout"}); err != nil {
		t.Fatalf("SendProcessStdioEventToGeneration(gen1) failed: %v", err)
	}
	if err := host.SendProcessStdioEventToGeneration("demo.reload", gen2, pluginapi.ProcessStdioEvent{ProcID: "p-v2", Kind: "stdout"}); err != nil {
		t.Fatalf("SendProcessStdioEventToGeneration(gen2) failed: %v", err)
	}
	for i := 0; i < 2; i++ {
		rec := <-stdioSeen
		if (rec.id == "p-v1" && rec.version != "1.0.0") || (rec.id == "p-v2" && rec.version != "1.0.1") {
			t.Fatalf("stdio event landed on wrong generation: %+v", rec)
		}
	}

	// 5. CancelEngineTurn(t1) 必须精准路由至 ep.retired 中的 v1.0.0，绝不误触 v1.0.1。
	if err := host.CancelEngineTurn("demo.reload", pluginapi.EngineTurnCancelBody{TurnID: "t1", SessionID: "s1", Reason: "stop-v1"}); err != nil {
		t.Fatalf("CancelEngineTurn(t1) failed: %v", err)
	}
	select {
	case rec := <-cancelSeen:
		if rec.version != "1.0.0" || rec.id != "t1" {
			t.Fatalf("cancel landed on wrong generation: %+v", rec)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cancel on retired v1.0.0")
	}

	// 6. 释放 v1.0.0 的 t1：retired 实例应立即排空回收并触发 OnInstanceStopped(gen1)，而 v1.0.1 (gen2) 继续存活。
	close(turnRelease["1.0.0"])
	if err := <-t1Done; err != nil {
		t.Fatalf("t1 failed: %v", err)
	}
	select {
	case s := <-stoppedCh:
		if s.pluginID != "demo.reload" || s.gen != gen1 {
			t.Fatalf("unexpected OnInstanceStopped after drain: %+v want gen=%d", s, gen1)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("retired v1.0.0 was not recycled promptly after turn finished")
	}

	// 验证 v1.0.1 仍存活且能继续完成 t2，结束后 turnInst 归零。
	close(turnRelease["1.0.1"])
	if err := <-t2Done; err != nil {
		t.Fatalf("t2 failed: %v", err)
	}
	host.mu.RLock()
	ep := host.externals["demo.reload"]
	host.mu.RUnlock()
	ep.mu.Lock()
	remTurns := len(ep.turnInst)
	remRetired := len(ep.retired)
	ep.mu.Unlock()
	if remTurns != 0 || remRetired != 0 {
		t.Fatalf("expected turnInst=0 and retired=0 after drain, got turns=%d retired=%d", remTurns, remRetired)
	}
}

func TestForceKillRetiredAndActiveOnDisableRevokeTamperUninstall(t *testing.T) {
	cases := []struct {
		name      string
		localMode bool
		trigger   func(t *testing.T, host *Host, pluginDir string, priv ed25519.PrivateKey)
	}{
		{
			name: "disable",
			trigger: func(t *testing.T, host *Host, _ string, _ ed25519.PrivateKey) {
				if err := host.SetUserEnabled(context.Background(), "demo.kill", false); err != nil {
					t.Fatalf("SetUserEnabled(false) failed: %v", err)
				}
			},
		},
		{
			name: "revoke",
			trigger: func(t *testing.T, host *Host, _ string, _ ed25519.PrivateKey) {
				host.cfg.TrustPolicy.Keys[0].Revoked = true
				if _, err := host.Refresh(context.Background()); err != nil {
					t.Fatalf("Refresh after revoke failed: %v", err)
				}
			},
		},
		{
			name: "tamper_signature",
			trigger: func(t *testing.T, host *Host, pluginDir string, _ ed25519.PrivateKey) {
				sigPath := filepath.Join(pluginDir, "manifest.sig")
				raw, err := os.ReadFile(sigPath)
				if err != nil {
					t.Fatalf("read manifest.sig: %v", err)
				}
				var sf SignatureFile
				if err := json.Unmarshal(raw, &sf); err != nil {
					t.Fatalf("unmarshal manifest.sig: %v", err)
				}
				if sf.Sig[0] == 'A' {
					sf.Sig = "B" + sf.Sig[1:]
				} else {
					sf.Sig = "A" + sf.Sig[1:]
				}
				mut, _ := json.Marshal(sf)
				if err := os.WriteFile(sigPath, mut, 0o600); err != nil {
					t.Fatalf("write tampered manifest.sig: %v", err)
				}
				if _, err := host.Refresh(context.Background()); err != nil {
					t.Fatalf("Refresh after signature tamper failed: %v", err)
				}
			},
		},
		{
			name: "uninstall",
			trigger: func(t *testing.T, host *Host, pluginDir string, _ ed25519.PrivateKey) {
				if err := os.RemoveAll(pluginDir); err != nil {
					t.Fatalf("remove plugin dir: %v", err)
				}
				if _, err := host.Refresh(context.Background()); err != nil {
					t.Fatalf("Refresh after uninstall failed: %v", err)
				}
			},
		},
		{
			name:      "local_tamper",
			localMode: true,
			trigger: func(t *testing.T, host *Host, pluginDir string, _ ed25519.PrivateKey) {
				// 写入坏 manifest.sig 触发本地插件验签失败（即使 devMode 也绝不放行坏签）。
				if err := os.WriteFile(filepath.Join(pluginDir, "manifest.sig"), []byte(`{"alg":"Ed25519","keyId":"k1","sig":"invalid"}`), 0o600); err != nil {
					t.Fatalf("write bad manifest.sig: %v", err)
				}
				if _, err := host.Refresh(context.Background()); err != nil {
					t.Fatalf("Refresh after local bad sig failed: %v", err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pub, priv := generateTestKeypair(t)
			dataDir := t.TempDir()
			rootDir := filepath.Join(dataDir, "plugins")
			if tc.localMode {
				rootDir = filepath.Join(dataDir, "local-plugins")
			}
			pluginDir := filepath.Join(rootDir, "demo.kill")

			installVer := func(ver string) {
				var useKey string
				var usePriv ed25519.PrivateKey
				if !tc.localMode {
					useKey, usePriv = "k1", priv
				}
				installSignedManifestPlugin(t, pluginDir, pluginapi.Manifest{
					ID: "demo.kill", Version: ver, API: pluginapi.V2_3Range, DisplayName: "Kill " + ver,
					Engines: []pluginapi.EngineDecl{{ID: "eng", DisplayName: "Eng"}},
				}, useKey, usePriv)
			}
			installVer("1.0.0")

			turnStarted := make(chan string, 4)
			launcher := newV21MockLauncher()
			launcher.peerAPIByPlugin["demo.kill"] = pluginapi.V2_3Range
			launcher.onEngineTurn = func(stopCh <-chan struct{}, _ VerifiedImage, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, *pluginapi.Error) {
				turnStarted <- req.TurnID
				<-stopCh
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeProcessExited, "killed")
			}

			var stoppedMu sync.Mutex
			stoppedGens := make(map[uint64]int)
			stoppedCh := make(chan uint64, 8)
			host := New(Config{
				DataDir:       dataDir,
				Launcher:      launcher,
				ShutdownGrace: 10 * time.Second, // 若误走优雅等待将超过 2s 断言立即失败，确保真实强杀
				TrustPolicy:   TrustPolicy{Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"demo."}}}},
				OnInstanceStopped: func(pluginID string, gen uint64) {
					if pluginID != "demo.kill" {
						return
					}
					stoppedMu.Lock()
					stoppedGens[gen]++
					stoppedMu.Unlock()
					stoppedCh <- gen
				},
			})
			defer func() { _ = host.Close(context.Background()) }()

			if _, err := host.Refresh(context.Background()); err != nil {
				t.Fatalf("Refresh v1 failed: %v", err)
			}
			if tc.localMode {
				if err := host.ApproveLocalTrust(context.Background(), "demo.kill", LocalTrustApproveOptions{DevMode: true}); err != nil {
					t.Fatalf("ApproveLocalTrust v1 failed: %v", err)
				}
			}

			// 启动 v1.0.0 长回合 t1。
			t1Err := make(chan error, 1)
			go func() {
				_, err := host.StartEngineTurn(context.Background(), "demo.kill", pluginapi.EngineTurnRequest{
					TurnID: "t1", SessionID: "s1", EngineID: "eng", Text: "v1",
				}, nil)
				t1Err <- err
			}()
			if got := <-turnStarted; got != "t1" {
				t.Fatalf("expected t1 started, got %q", got)
			}
			gen1, ok := host.InstanceGen("demo.kill")
			if !ok {
				t.Fatal("expected gen1 active")
			}

			// 升级至 v1.0.1（v1.0.0 退居 ep.retired），并在 v1.0.1 上启动长回合 t2。
			installVer("1.0.1")
			if _, err := host.Refresh(context.Background()); err != nil {
				t.Fatalf("Refresh v2 failed: %v", err)
			}

			t2Err := make(chan error, 1)
			go func() {
				_, err := host.StartEngineTurn(context.Background(), "demo.kill", pluginapi.EngineTurnRequest{
					TurnID: "t2", SessionID: "s2", EngineID: "eng", Text: "v2",
				}, nil)
				t2Err <- err
			}()
			if got := <-turnStarted; got != "t2" {
				t.Fatalf("expected t2 started, got %q", got)
			}
			gen2, ok := host.InstanceGen("demo.kill")
			if !ok || gen2 <= gen1 {
				t.Fatalf("expected gen2 > gen1 (%d), got (%d, %v)", gen1, gen2, ok)
			}
			tc.trigger(t, host, pluginDir, priv)

			// 断言：activeInst (gen2) 与 ep.retired (gen1) 均被立即强杀（远快于 10s ShutdownGrace），两个回合均报错返回。
			for _, ch := range []chan error{t1Err, t2Err} {
				select {
				case err := <-ch:
					if err == nil {
						t.Fatal("expected active/retired turn to fail after force-kill")
					}
				case <-time.After(2 * time.Second):
					t.Fatal("turn was not force-killed promptly (waited too long)")
				}
			}
			for i := 0; i < 2; i++ {
				select {
				case <-stoppedCh:
				case <-time.After(2 * time.Second):
					t.Fatalf("timed out waiting for OnInstanceStopped #%d", i+1)
				}
			}

			stoppedMu.Lock()
			c1, c2 := stoppedGens[gen1], stoppedGens[gen2]
			stoppedMu.Unlock()
			if c1 != 1 || c2 != 1 {
				t.Fatalf("expected OnInstanceStopped once each for gen1=%d (got %d) and gen2=%d (got %d)", gen1, c1, gen2, c2)
			}
			if got := host.Stats().RunningProcs; got != 0 {
				t.Fatalf("expected 0 running procs after force-kill, got %d", got)
			}
			host.mu.RLock()
			ep := host.externals["demo.kill"]
			host.mu.RUnlock()
			if ep != nil {
				ep.mu.Lock()
				remActive := ep.activeInst != nil
				remRetired := len(ep.retired)
				remTurns := len(ep.turnInst)
				ep.mu.Unlock()
				if remActive || remRetired != 0 || remTurns != 0 {
					t.Fatalf("residual state after force-kill: active=%v retired=%d turns=%d", remActive, remRetired, remTurns)
				}
			}
			// 确认旧回合 Steer 均被拒绝。
			_, steerErr := host.SteerEngineTurn(context.Background(), "demo.kill", pluginapi.EngineTurnSteerRequest{
				TurnID: "t1", SessionID: "s1", EngineID: "eng", Text: "after-kill",
			})
			var perr *pluginapi.Error
			if steerErr == nil || !errors.As(steerErr, &perr) {
				t.Fatalf("expected steer after force-kill to fail with *pluginapi.Error, got %v", steerErr)
			}
		})
	}
}
