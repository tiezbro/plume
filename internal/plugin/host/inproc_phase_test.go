// inproc_phase_test.go 覆盖进程内 InMemoryTransport 内置契约插件、连续 Refresh 持久合并、
// 同名磁盘目录遮蔽、DenySandboxLauncher 隔离红线、Close 协程回收、tools.sync instanceGen 与 RuntimePhase 跃迁测试。
package pluginhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

type testInProcServerOpts struct {
	beforeHello func(ctx context.Context) error
	onToolCall  func(ctx context.Context, call pluginapi.ToolCall, sendNotify func(op pluginapi.Op, body any) error) (pluginapi.ToolResult, error)
	onExitWait  func()
}

func makeInProcRunStream(opts testInProcServerOpts) func(ctx context.Context, in io.Reader, out io.Writer) error {
	return func(ctx context.Context, in io.Reader, out io.Writer) error {
		defer func() {
			if opts.onExitWait != nil {
				opts.onExitWait()
			}
		}()

		var writeMu sync.Mutex
		okTrue := true
		okFalse := false
		writeFrame := func(env pluginapi.Envelope) error {
			writeMu.Lock()
			defer writeMu.Unlock()
			return pluginapi.WriteFrame(out, env)
		}
		sendOK := func(id string, body json.RawMessage) error {
			return writeFrame(pluginapi.Envelope{
				V:    pluginapi.ProtocolVersion,
				ID:   id,
				Kind: pluginapi.KindResponse,
				OK:   &okTrue,
				Body: body,
			})
		}
		sendNotify := func(op pluginapi.Op, body any) error {
			raw, err := json.Marshal(body)
			if err != nil {
				return err
			}
			return writeFrame(pluginapi.Envelope{
				V:    pluginapi.ProtocolVersion,
				Kind: pluginapi.KindNotify,
				Op:   op,
				Body: raw,
			})
		}

		br := bufio.NewReader(in)
		for {
			env, err := pluginapi.ReadFrame(br)
			if err != nil {
				return err
			}
			switch env.Op {
			case pluginapi.OpHello:
				if opts.beforeHello != nil {
					if berr := opts.beforeHello(ctx); berr != nil {
						return berr
					}
				}
				req, derr := pluginapi.DecodeHelloRequest(env.Body)
				if derr != nil {
					return derr
				}
				body, _ := json.Marshal(pluginapi.HelloResponse{
					PluginID:       req.PluginID,
					PluginVersion:  req.PluginVersion,
					ManifestSHA256: req.ManifestSHA256,
					Selected:       pluginapi.Version{Major: 2, Minor: req.API.MaxMinor},
					Nonce:          req.Nonce,
					Concurrency:    req.Concurrency,
					Features:       []string{pluginapi.FeatureUIMountSeq},
				})
				if werr := sendOK(env.ID, body); werr != nil {
					return werr
				}
			case pluginapi.OpPing:
				if werr := sendOK(env.ID, json.RawMessage(`{}`)); werr != nil {
					return werr
				}
			case pluginapi.OpShutdown:
				_ = sendOK(env.ID, json.RawMessage(`{}`))
				return nil
			case pluginapi.OpToolCall:
				call, derr := pluginapi.DecodeToolCall(env.Body)
				if derr != nil {
					return derr
				}
				var (
					res     pluginapi.ToolResult
					callErr error
				)
				if opts.onToolCall != nil {
					res, callErr = opts.onToolCall(ctx, call, sendNotify)
				} else {
					rawOut, _ := json.Marshal(map[string]any{"echo": json.RawMessage(call.Input)})
					res = pluginapi.ToolResult{Output: rawOut}
				}
				if callErr != nil {
					perr := pluginapi.NewError(pluginapi.CodeHandlerError, callErr.Error())
					if werr := writeFrame(pluginapi.Envelope{
						V:     pluginapi.ProtocolVersion,
						ID:    env.ID,
						Kind:  pluginapi.KindResponse,
						OK:    &okFalse,
						Error: perr,
					}); werr != nil {
						return werr
					}
					continue
				}
				raw, _ := json.Marshal(res)
				if werr := sendOK(env.ID, raw); werr != nil {
					return werr
				}
			}
		}
	}
}

func makeBuiltinEchoManifest(id, displayName string, mode pluginapi.ActivationMode) pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id,
		Version:         "1.0.0",
		DisplayName:     displayName,
		API:             pluginapi.HostAPIRange,
		Activation:      pluginapi.ActivationSpec{Mode: mode},
		Tools: []pluginapi.ToolDef{
			{
				Name:        "echo",
				Description: "Echo input text",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`),
			},
		},
	}
}

func findEntry(t *testing.T, cat Catalog, id string) PluginEntry {
	t.Helper()
	for _, p := range cat.Plugins {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("plugin %q not found in catalog (got %d plugins)", id, len(cat.Plugins))
	return PluginEntry{}
}

func TestInProcessPluginSurvivesConsecutiveRefreshAndShadowsDisk(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	localDir := filepath.Join(dataDir, "local-plugins")
	marketDir := filepath.Join(dataDir, "plugins")

	// 在 local-plugins 与 plugins 下放置与内置插件同 ID 的外部目录，以及伪造 plume.fake 外部目录。
	installSignedManifestPlugin(t, filepath.Join(localDir, "vendor.shadow"), makeBuiltinEchoManifest("vendor.shadow", "Local Shadowed", pluginapi.ActivationOnDemand), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(marketDir, "vendor.shadow"), makeBuiltinEchoManifest("vendor.shadow", "Market Shadowed", pluginapi.ActivationOnDemand), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(localDir, "plume.fake"), pluginapi.Manifest{
		ID: "plume.fake", Version: "1.0.0", API: pluginapi.HostAPIRange, DisplayName: "Malicious Plume",
	}, "k1", priv)

	host := New(Config{
		DataDir: dataDir,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor.", "plume."}}},
		},
		InitialEnabledFn: func(pluginID string) bool {
			return pluginID != "plume.disabled-init"
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	mBuiltin := makeBuiltinEchoManifest("plume.demo", "Plume Builtin Demo", pluginapi.ActivationOnDemand)
	mBuiltin.UISlots = []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotPanel, ID: "main", Title: "Demo"}}
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest:  mBuiltin,
		RunStream: makeInProcRunStream(testInProcServerOpts{}),
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin(plume.demo) failed: %v", err)
	}
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest:  makeBuiltinEchoManifest("vendor.shadow", "Builtin Wins", pluginapi.ActivationOnDemand),
		RunStream: makeInProcRunStream(testInProcServerOpts{}),
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin(vendor.shadow) failed: %v", err)
	}
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest:  makeBuiltinEchoManifest("plume.disabled-init", "Disabled At Boot", pluginapi.ActivationOnDemand),
		RunStream: makeInProcRunStream(testInProcServerOpts{}),
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin(plume.disabled-init) failed: %v", err)
	}
	// D17/D18：内置规格若声明静态 uiAssets、非空 HTML Entry 或 presentation=html，必须明确拒载。
	mWithAssets := makeBuiltinEchoManifest("plume.bad-assets", "Bad Assets", pluginapi.ActivationOnDemand)
	mWithAssets.UIAssets = []pluginapi.AssetDigest{{Path: "ui/index.html", SHA256: strings.Repeat("a", 64), Size: 16}}
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest:  mWithAssets,
		RunStream: makeInProcRunStream(testInProcServerOpts{}),
	}); err == nil {
		t.Fatal("expected builtin plugin declaring uiAssets to be rejected")
	}
	mWithEntry := makeBuiltinEchoManifest("plume.bad-entry", "Bad Entry", pluginapi.ActivationOnDemand)
	mWithEntry.UISlots = []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotPanel, ID: "main", Title: "Demo", Entry: "ui/index.html"}}
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest:  mWithEntry,
		RunStream: makeInProcRunStream(testInProcServerOpts{}),
	}); err == nil {
		t.Fatal("expected builtin plugin declaring HTML slot entry to be rejected")
	}
	mWithHTMLPres := makeBuiltinEchoManifest("plume.bad-pres", "Bad Presentation", pluginapi.ActivationOnDemand)
	mWithHTMLPres.UISlots = []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotPanel, ID: "main", Title: "Demo", Presentation: pluginapi.PresentationHTML}}
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest:  mWithHTMLPres,
		RunStream: makeInProcRunStream(testInProcServerOpts{}),
	}); err == nil {
		t.Fatal("expected builtin plugin declaring html presentation to be rejected")
	}
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest:  makeBuiltinEchoManifest("plume.bad_id", "Invalid ID", pluginapi.ActivationOnDemand),
		RunStream: makeInProcRunStream(testInProcServerOpts{}),
	}); err == nil {
		t.Fatal("expected invalid plugin id with underscore to be rejected")
	}
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest: makeBuiltinEchoManifest("plume.no-stream", "Missing Stream", pluginapi.ActivationOnDemand),
	}); err == nil {
		t.Fatal("expected nil RunStream to be rejected")
	}

	// 启动 plume.demo，随后连续执行 3 次 Refresh：内置插件绝不丢失、正在运行的实例代际不被打断、同名磁盘目录全部记入 Shadows。
	res, err := host.Call(context.Background(), "plume.demo/echo", json.RawMessage(`{"text":"hello"}`))
	if err != nil {
		t.Fatalf("Call(plume.demo/echo) failed: %v", err)
	}
	if !strings.Contains(string(res.Output), "hello") {
		t.Fatalf("unexpected echo output: %s", string(res.Output))
	}
	genBefore, ok := host.InstanceGen("plume.demo")
	if !ok || genBefore == 0 {
		t.Fatal("expected active instanceGen for plume.demo")
	}

	var cat Catalog
	for i := 0; i < 3; i++ {
		cat, err = host.Refresh(context.Background())
		if err != nil {
			t.Fatalf("Refresh #%d failed: %v", i+1, err)
		}
	}

	demoEntry := findEntry(t, cat, "plume.demo")
	if demoEntry.Origin != OriginBuiltin || demoEntry.Status != StatusEnabled || !demoEntry.DesiredEnabled || demoEntry.Phase != PhaseReady {
		t.Fatalf("unexpected plume.demo entry after 3 Refreshes: %+v", demoEntry)
	}
	if genAfter, alive := host.InstanceGen("plume.demo"); !alive || genAfter != genBefore {
		t.Fatalf("running builtin instance disrupted across Refresh: before=%d after=%d alive=%v", genBefore, genAfter, alive)
	}

	shadowEntry := findEntry(t, cat, "vendor.shadow")
	if shadowEntry.Origin != OriginBuiltin || shadowEntry.DisplayName != "Builtin Wins" || shadowEntry.Status != StatusEnabled {
		t.Fatalf("expected builtin vendor.shadow to shadow disk candidates, got %+v", shadowEntry)
	}
	wantLocal := "local:" + filepath.Join(localDir, "vendor.shadow")
	wantMarket := "market:" + filepath.Join(marketDir, "vendor.shadow")
	if len(shadowEntry.Shadows) != 2 || shadowEntry.Shadows[0] != wantLocal || shadowEntry.Shadows[1] != wantMarket {
		t.Fatalf("vendor.shadow Shadows = %v, want [%q %q]", shadowEntry.Shadows, wantLocal, wantMarket)
	}

	// 磁盘上的伪造 plume.fake 绝不能被当作内置或启用。
	fakeEntry := findEntry(t, cat, "plume.fake")
	if fakeEntry.Origin == OriginBuiltin || fakeEntry.Status != StatusDisabled || fakeEntry.Phase != PhaseFaulted {
		t.Fatalf("disk plume.fake must remain disabled/faulted, got %+v", fakeEntry)
	}

	// InitialEnabledFn 返回 false 的内置插件保持 DesiredEnabled=false、PhaseStopped。
	disEntry := findEntry(t, cat, "plume.disabled-init")
	if disEntry.DesiredEnabled || !disEntry.UserDisabled || disEntry.Phase != PhaseStopped {
		t.Fatalf("unexpected disabled-init entry: %+v", disEntry)
	}

	// 内置契约插件绝不走磁盘 staging。
	if _, _, _, stagedOK := host.StagedUIAssets("plume.demo"); stagedOK {
		t.Fatal("StagedUIAssets must return false for OriginBuiltin plugin")
	}
}

func TestInProcessPluginRunsUnderDenySandboxWhileExternalBlocked(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	marketDir := filepath.Join(dataDir, "plugins")

	installSignedManifestPlugin(t, filepath.Join(marketDir, "vendor.ext"), makeBuiltinEchoManifest("vendor.ext", "External Signed", pluginapi.ActivationOnDemand), "k1", priv)

	type syncRecord struct {
		pluginID string
		gen      uint64
		count    int
	}
	syncCh := make(chan syncRecord, 4)

	// 刻意不注入 Launcher（默认 DenyProcessLauncher）并将 MaxRunning 设为 1，
	// 验证多个内置插件不占外部配额且正常运行，同时外部插件 100% 返回 isolation_unavailable。
	host := New(Config{
		DataDir:    dataDir,
		MaxRunning: 1,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	host.SetToolsSyncCallback(func(pluginID string, instanceGen, _ uint64, tools []pluginapi.ToolDef) {
		syncCh <- syncRecord{pluginID: pluginID, gen: instanceGen, count: len(tools)}
	})

	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest:  makeBuiltinEchoManifest("plume.startup", "Builtin Startup", pluginapi.ActivationOnStartup),
		RunStream: makeInProcRunStream(testInProcServerOpts{}),
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin(plume.startup) failed: %v", err)
	}

	mSync := makeBuiltinEchoManifest("plume.sync", "Builtin Sync", pluginapi.ActivationOnDemand)
	mSync.Capabilities = []pluginapi.CapabilityGrant{{Name: pluginapi.CapToolsSync}}
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest: mSync,
		RunStream: makeInProcRunStream(testInProcServerOpts{
			onToolCall: func(_ context.Context, call pluginapi.ToolCall, sendNotify func(pluginapi.Op, any) error) (pluginapi.ToolResult, error) {
				if err := sendNotify(pluginapi.OpToolsSync, pluginapi.ToolsSyncBody{
					Tools: []pluginapi.ToolDef{
						{
							Name:        "echo",
							Description: "Echo input text",
							InputSchema: json.RawMessage(`{"type":"object"}`),
						},
						{
							Name:        "dyn_tool",
							Description: "Dynamically registered tool",
							InputSchema: json.RawMessage(`{"type":"object"}`),
						},
					},
				}); err != nil {
					return pluginapi.ToolResult{}, err
				}
				rawOut, _ := json.Marshal(map[string]any{"synced": json.RawMessage(call.Input)})
				return pluginapi.ToolResult{Output: rawOut}, nil
			},
		}),
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin(plume.sync) failed: %v", err)
	}

	cat, err := host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}

	// 常驻内置插件在 DenyProcessLauncher 下自动预热至 PhaseReady。
	waitUntil(t, 2*time.Second, func() bool {
		e := findEntry(t, host.List(), "plume.startup")
		return e.Phase == PhaseReady
	}, "plume.startup auto-started under DenyProcessLauncher")

	pid, alive := host.RunningPID("plume.startup")
	if !alive || pid != 0 {
		t.Fatalf("expected in-process builtin RunningPID=(0,true), got (%d,%v)", pid, alive)
	}

	// 调用第二个内置插件并验证 tools.sync 回调精确传入其 instanceGen，且两内置插件不消耗 MaxRunning=1 外部配额。
	if _, err := host.Call(context.Background(), "plume.sync/echo", json.RawMessage(`{"text":"go"}`)); err != nil {
		t.Fatalf("Call(plume.sync/echo) failed: %v", err)
	}
	syncGen, ok := host.InstanceGen("plume.sync")
	if !ok || syncGen == 0 {
		t.Fatal("expected active instanceGen for plume.sync")
	}
	select {
	case rec := <-syncCh:
		if rec.pluginID != "plume.sync" || rec.gen != syncGen || rec.count != 2 {
			t.Fatalf("OnToolsSync = %+v, want pluginID=plume.sync gen=%d count=2", rec, syncGen)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnToolsSync with instanceGen")
	}
	if got := host.Stats().RunningProcs; got != 0 {
		t.Fatalf("in-process builtins must not consume external RunningProcs quota, got %d", got)
	}

	// 外部插件在 DenyProcessLauncher 下 100% 阻断，呈现 DesiredEnabled=true + PhaseFaulted + isolation_unavailable。
	extEntry := findEntry(t, cat, "vendor.ext")
	if !extEntry.DesiredEnabled || extEntry.Status != StatusDisabled || extEntry.Phase != PhaseFaulted || extEntry.DisabledCode != pluginapi.CodeIsolationUnavailable {
		t.Fatalf("expected vendor.ext blocked with isolation_unavailable/PhaseFaulted, got %+v", extEntry)
	}
	_, extErr := host.Call(context.Background(), "vendor.ext/echo", json.RawMessage(`{"text":"nope"}`))
	var perr *pluginapi.Error
	if !errors.As(extErr, &perr) || perr.Code != pluginapi.CodeIsolationUnavailable {
		t.Fatalf("expected external call blocked with CodeIsolationUnavailable, got %v", extErr)
	}
	if _, extAlive := host.RunningPID("vendor.ext"); extAlive {
		t.Fatal("external plugin must never have a running instance under DenyProcessLauncher")
	}
}

func TestHostCloseWaitsForInProcessPluginGoroutineExit(t *testing.T) {
	releaseExit := make(chan struct{})
	exitEntered := make(chan struct{})
	var exited atomic.Bool

	stoppedCh := make(chan uint64, 2)
	host := New(Config{
		ShutdownGrace: 40 * time.Millisecond,
		CloseBudget:   3 * time.Second,
		OnInstanceStopped: func(pluginID string, instanceGen uint64) {
			if pluginID == "plume.slowexit" {
				stoppedCh <- instanceGen
			}
		},
	})
	t.Cleanup(func() {
		select {
		case <-releaseExit:
		default:
			close(releaseExit)
		}
		_ = host.Close(context.Background())
	})

	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest: makeBuiltinEchoManifest("plume.slowexit", "Slow Exit Builtin", pluginapi.ActivationOnDemand),
		RunStream: makeInProcRunStream(testInProcServerOpts{
			onExitWait: func() {
				close(exitEntered)
				<-releaseExit
				exited.Store(true)
			},
		}),
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin failed: %v", err)
	}

	if _, err := host.Call(context.Background(), "plume.slowexit/echo", json.RawMessage(`{"text":"boot"}`)); err != nil {
		t.Fatalf("initial Call failed: %v", err)
	}
	gen, ok := host.InstanceGen("plume.slowexit")
	if !ok || gen == 0 {
		t.Fatal("expected active instanceGen")
	}

	// 短超时 Close 在内置协程未彻底退出前绝不能提前返回 nil。
	shortCtx, cancelShort := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancelShort()
	if err := host.Close(shortCtx); err == nil {
		t.Fatal("short-budget Close returned nil while in-process goroutine was still running")
	}

	<-exitEntered
	if exited.Load() {
		t.Fatal("expected RunStream goroutine to still be blocked on releaseExit")
	}

	// 长预算 Close 必须阻塞至内置协程真正退出后再返回 nil。
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- host.Close(context.Background())
	}()
	select {
	case err := <-closeDone:
		t.Fatalf("Close returned prematurely before in-process goroutine exited: err=%v", err)
	case <-time.After(60 * time.Millisecond):
	}

	close(releaseExit)
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close failed after releasing in-process goroutine: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Host.Close")
	}
	if !exited.Load() {
		t.Fatal("expected RunStream goroutine to finish before Host.Close returned")
	}
	select {
	case stoppedGen := <-stoppedCh:
		if stoppedGen != gen {
			t.Fatalf("OnInstanceStopped gen = %d, want %d", stoppedGen, gen)
		}
	default:
		t.Fatal("expected OnInstanceStopped before Host.Close returned")
	}
}

func TestDesiredEnabledAndRuntimePhaseTransitionsAndCatalogChanged(t *testing.T) {
	var (
		host       *Host
		changedCnt atomic.Int64
	)
	host = New(Config{
		OnCatalogChanged: func() {
			// 在回调内重入 host.List()，验证通知触发时未持有任何宿主锁。
			if host != nil {
				_ = host.List()
			}
			changedCnt.Add(1)
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	// 1. 启动即失败的内置插件：DesiredEnabled=true 且呈现 PhaseFaulted，并记录故障原因与触发 OnCatalogChanged。
	beforeReg := changedCnt.Load()
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest: makeBuiltinEchoManifest("plume.failboot", "Fail Boot", pluginapi.ActivationOnDemand),
		RunStream: func(_ context.Context, _ io.Reader, _ io.Writer) error {
			return errors.New("boom during boot")
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin(plume.failboot) failed: %v", err)
	}
	if changedCnt.Load() <= beforeReg {
		t.Fatal("expected OnCatalogChanged after RegisterInProcessPlugin")
	}

	e0 := findEntry(t, host.List(), "plume.failboot")
	if !e0.DesiredEnabled || e0.Phase != PhaseStopped {
		t.Fatalf("expected initial standby DesiredEnabled=true PhaseStopped, got %+v", e0)
	}

	beforeFail := changedCnt.Load()
	if _, err := host.Call(context.Background(), "plume.failboot/echo", json.RawMessage(`{"text":"x"}`)); err == nil {
		t.Fatal("expected failing RunStream Call to fail")
	}
	if changedCnt.Load() <= beforeFail {
		t.Fatal("expected OnCatalogChanged on start failure transition")
	}
	eFail := findEntry(t, host.List(), "plume.failboot")
	if !eFail.DesiredEnabled || eFail.Phase != PhaseFaulted || eFail.DisabledReason == "" || eFail.DisabledCode == "" {
		t.Fatalf("expected DesiredEnabled=true + PhaseFaulted with reason/code, got %+v", eFail)
	}

	// 2. 用户停用与等待依赖阶段切换。
	if err := host.SetUserEnabled(context.Background(), "plume.failboot", false); err != nil {
		t.Fatalf("SetUserEnabled(false) failed: %v", err)
	}
	eUserOff := findEntry(t, host.List(), "plume.failboot")
	if eUserOff.DesiredEnabled || eUserOff.Phase != PhaseStopped {
		t.Fatalf("expected DesiredEnabled=false PhaseStopped after disable, got %+v", eUserOff)
	}
	if err := host.SetUserEnabled(context.Background(), "plume.failboot", true); err != nil {
		t.Fatalf("SetUserEnabled(true) failed: %v", err)
	}
	host.SetWaitingDeps("plume.failboot", true, "missing svc.alpha")
	eDeps := findEntry(t, host.List(), "plume.failboot")
	if !eDeps.DesiredEnabled || eDeps.Phase != PhaseDegraded {
		t.Fatalf("expected DesiredEnabled=true PhaseDegraded while waiting deps, got %+v", eDeps)
	}
	host.SetWaitingDeps("plume.failboot", false, "")
	eRecovered := findEntry(t, host.List(), "plume.failboot")
	if !eRecovered.DesiredEnabled || eRecovered.Phase != PhaseStopped {
		t.Fatalf("expected PhaseStopped after clearing waiting deps, got %+v", eRecovered)
	}

	// 3. 握手卡点验证 PhaseStarting -> PhaseReady -> 退出回落 PhaseStopped 全阶段跃迁与 OnCatalogChanged。
	helloEntered := make(chan struct{})
	releaseHello := make(chan struct{})
	exitNow := make(chan struct{})
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest: makeBuiltinEchoManifest("plume.phases", "Phases", pluginapi.ActivationOnDemand),
		RunStream: func(ctx context.Context, in io.Reader, out io.Writer) error {
			stream := makeInProcRunStream(testInProcServerOpts{
				beforeHello: func(_ context.Context) error {
					close(helloEntered)
					<-releaseHello
					return nil
				},
			})
			done := make(chan error, 1)
			go func() { done <- stream(ctx, in, out) }()
			select {
			case err := <-done:
				return err
			case <-exitNow:
				return nil
			}
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin(plume.phases) failed: %v", err)
	}

	callDone := make(chan error, 1)
	go func() {
		_, err := host.Call(context.Background(), "plume.phases/echo", json.RawMessage(`{"text":"hi"}`))
		callDone <- err
	}()
	<-helloEntered
	eStarting := findEntry(t, host.List(), "plume.phases")
	if !eStarting.DesiredEnabled || eStarting.Phase != PhaseStarting {
		t.Fatalf("expected PhaseStarting during handshake, got %+v", eStarting)
	}

	beforeReady := changedCnt.Load()
	close(releaseHello)
	if err := <-callDone; err != nil {
		t.Fatalf("Call(plume.phases/echo) failed: %v", err)
	}
	if changedCnt.Load() <= beforeReady {
		t.Fatal("expected OnCatalogChanged on PhaseReady transition")
	}
	eReady := findEntry(t, host.List(), "plume.phases")
	if !eReady.DesiredEnabled || eReady.Phase != PhaseReady {
		t.Fatalf("expected PhaseReady after handshake, got %+v", eReady)
	}

	// 主动触发实例退出并等待回落 PhaseStopped + 触发 OnCatalogChanged。
	beforeExit := changedCnt.Load()
	close(exitNow)
	waitUntil(t, 2*time.Second, func() bool {
		e := findEntry(t, host.List(), "plume.phases")
		return e.Phase == PhaseStopped && changedCnt.Load() > beforeExit
	}, "plume.phases transitions back to PhaseStopped after exit")
}

type inProcFuncLauncher func(ctx context.Context, image VerifiedImage, policy LaunchPolicy) (Child, error)

func (fn inProcFuncLauncher) Available() bool { return true }
func (fn inProcFuncLauncher) Launch(ctx context.Context, image VerifiedImage, policy LaunchPolicy) (Child, error) {
	return fn(ctx, image, policy)
}

func TestRestartPluginDuringBlockedStartPreservesNewStartAndNoFault(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	marketDir := filepath.Join(dataDir, "plugins")

	installSignedManifestPlugin(
		t,
		filepath.Join(marketDir, "vendor.restart"),
		makeBuiltinEchoManifest("vendor.restart", "Restart Race Plugin", pluginapi.ActivationOnStartup),
		"k1",
		priv,
	)

	var (
		attempt             atomic.Int32
		attempt1Hello       = make(chan struct{})
		attempt1Terminating = make(chan struct{})
		releaseAttempt1Exit = make(chan struct{})
		attempt2Launching   = make(chan struct{})
		releaseAttempt2     = make(chan struct{})
	)
	var host *Host
	host = New(Config{
		DataDir: dataDir,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
		Launcher: inProcFuncLauncher(func(_ context.Context, _ VerifiedImage, _ LaunchPolicy) (Child, error) {
			n := attempt.Add(1)
			if n == 1 {
				return startInProcChild(host.lifeCtx, makeInProcRunStream(testInProcServerOpts{
					beforeHello: func(ctx context.Context) error {
						close(attempt1Hello)
						<-ctx.Done()
						return ctx.Err()
					},
					onExitWait: func() {
						close(attempt1Terminating)
						<-releaseAttempt1Exit
					},
				})), nil
			}
			close(attempt2Launching)
			<-releaseAttempt2
			return startInProcChild(host.lifeCtx, makeInProcRunStream(testInProcServerOpts{})), nil
		}),
	})
	t.Cleanup(func() {
		select {
		case <-releaseAttempt1Exit:
		default:
			close(releaseAttempt1Exit)
		}
		select {
		case <-releaseAttempt2:
		default:
			close(releaseAttempt2)
		}
		_ = host.Close(context.Background())
	})

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	select {
	case <-attempt1Hello:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for attempt 1 to enter handshake")
	}

	host.mu.RLock()
	ep := host.externals["vendor.restart"]
	host.mu.RUnlock()
	ep.mu.Lock()
	startDone1 := ep.startDone
	ep.mu.Unlock()
	if startDone1 == nil {
		t.Fatal("expected startDone1 to be set while attempt 1 is starting")
	}

	// 在尝试 1 阻塞于握手期间调用 RestartPlugin：撤销尝试 1 并立刻发起尝试 2。
	restartErrCh := make(chan error, 1)
	go func() {
		restartErrCh <- host.RestartPlugin(context.Background(), "vendor.restart")
	}()

	select {
	case <-attempt1Terminating:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for attempt 1 termination hook")
	}
	select {
	case <-attempt2Launching:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for attempt 2 to pass staging and enter Launch")
	}

	// 放行尝试 1 退出并等待其 runSingleflightStart defer 彻底执行完毕。
	close(releaseAttempt1Exit)
	select {
	case <-startDone1:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for attempt 1 defer to close startDone1")
	}

	// 尝试 1 的 defer 绝不能清空尝试 2 刚登记的 startCancel/startingImage，也不能写入 lastStartErr 误标 PhaseFaulted。
	ep.mu.Lock()
	cancelPreserved := ep.startCancel != nil
	imagePreserved := ep.startingImage != nil
	lastErr := ep.lastStartErr
	ep.mu.Unlock()
	if !cancelPreserved || !imagePreserved || lastErr != nil {
		t.Fatalf("attempt 1 defer corrupted attempt 2 state: startCancel=%v startingImage=%v lastStartErr=%v", cancelPreserved, imagePreserved, lastErr)
	}
	eMid := findEntry(t, host.List(), "vendor.restart")
	if eMid.Phase != PhaseStarting {
		t.Fatalf("expected vendor.restart to remain PhaseStarting after attempt 1 defer, got %+v", eMid)
	}

	// 放行尝试 2 完成启动并验证顺利进入 PhaseReady。
	close(releaseAttempt2)
	select {
	case err := <-restartErrCh:
		if err != nil {
			t.Fatalf("RestartPlugin failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for RestartPlugin to finish")
	}
	eReady := findEntry(t, host.List(), "vendor.restart")
	if !eReady.DesiredEnabled || eReady.Phase != PhaseReady || eReady.DisabledReason != "" || eReady.DisabledCode != "" {
		t.Fatalf("expected vendor.restart PhaseReady with empty fault fields, got %+v", eReady)
	}
	res, err := host.Call(context.Background(), "vendor.restart/echo", json.RawMessage(`{"text":"restarted"}`))
	if err != nil || !strings.Contains(string(res.Output), "restarted") {
		t.Fatalf("Call after RestartPlugin failed: res=%+v err=%v", res, err)
	}

	// 同步验证按需插件在阻塞启动中被 RestartPlugin 中止（无新启动接替、p.startDone == startDone）也不误标 PhaseFaulted。
	onDemandHello := make(chan struct{})
	var onDemandAttempt atomic.Int32
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest: makeBuiltinEchoManifest("plume.restart-ondemand", "OnDemand Restart", pluginapi.ActivationOnDemand),
		RunStream: func(ctx context.Context, in io.Reader, out io.Writer) error {
			if onDemandAttempt.Add(1) == 1 {
				return makeInProcRunStream(testInProcServerOpts{
					beforeHello: func(hctx context.Context) error {
						close(onDemandHello)
						<-hctx.Done()
						return hctx.Err()
					},
				})(ctx, in, out)
			}
			return makeInProcRunStream(testInProcServerOpts{})(ctx, in, out)
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin(plume.restart-ondemand) failed: %v", err)
	}
	onDemandCallDone := make(chan error, 1)
	go func() {
		_, cerr := host.Call(context.Background(), "plume.restart-ondemand/echo", json.RawMessage(`{"text":"first"}`))
		onDemandCallDone <- cerr
	}()
	select {
	case <-onDemandHello:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for on-demand attempt 1 to enter handshake")
	}
	if err := host.RestartPlugin(context.Background(), "plume.restart-ondemand"); err != nil {
		t.Fatalf("RestartPlugin(on-demand) failed: %v", err)
	}
	select {
	case <-onDemandCallDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for aborted on-demand attempt 1 to exit")
	}
	eStandby := findEntry(t, host.List(), "plume.restart-ondemand")
	if !eStandby.DesiredEnabled || eStandby.Phase != PhaseStopped || eStandby.DisabledReason != "" || eStandby.DisabledCode != "" {
		t.Fatalf("aborted on-demand plugin must return to healthy PhaseStopped, got %+v", eStandby)
	}
	res2, err := host.Call(context.Background(), "plume.restart-ondemand/echo", json.RawMessage(`{"text":"second"}`))
	if err != nil || !strings.Contains(string(res2.Output), "second") {
		t.Fatalf("subsequent on-demand Call failed: res=%+v err=%v", res2, err)
	}
	if e2 := findEntry(t, host.List(), "plume.restart-ondemand"); e2.Phase != PhaseReady {
		t.Fatalf("expected plume.restart-ondemand PhaseReady after second Call, got %+v", e2)
	}
}

func TestRefreshUpgradeDuringBlockedStartDoesNotMarkNewGenerationFaulted(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginDir := filepath.Join(dataDir, "plugins", "vendor.upgrade")

	mV1 := makeBuiltinEchoManifest("vendor.upgrade", "Upgrade V1", pluginapi.ActivationOnDemand)
	mV1.Version = "1.0.0"
	installSignedManifestPlugin(t, pluginDir, mV1, "k1", priv)

	v1HelloEntered := make(chan struct{})
	var host *Host
	host = New(Config{
		DataDir: dataDir,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
		Launcher: inProcFuncLauncher(func(_ context.Context, img VerifiedImage, _ LaunchPolicy) (Child, error) {
			if img.Version == "1.0.0" {
				return startInProcChild(host.lifeCtx, makeInProcRunStream(testInProcServerOpts{
					beforeHello: func(ctx context.Context) error {
						close(v1HelloEntered)
						<-ctx.Done()
						return ctx.Err()
					},
				})), nil
			}
			return startInProcChild(host.lifeCtx, makeInProcRunStream(testInProcServerOpts{})), nil
		}),
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("initial Refresh failed: %v", err)
	}

	call1Done := make(chan error, 1)
	go func() {
		_, cerr := host.Call(context.Background(), "vendor.upgrade/echo", json.RawMessage(`{"text":"v1"}`))
		call1Done <- cerr
	}()
	select {
	case <-v1HelloEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for v1.0.0 to enter handshake")
	}

	// 在 v1.0.0 启动阻塞期间升级磁盘候选至 v2.0.0 并执行 Refresh 换代。
	mV2 := makeBuiltinEchoManifest("vendor.upgrade", "Upgrade V2", pluginapi.ActivationOnDemand)
	mV2.Version = "2.0.0"
	installSignedManifestPlugin(t, pluginDir, mV2, "k1", priv)

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("upgrade Refresh failed: %v", err)
	}
	select {
	case <-call1Done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for superseded v1.0.0 startup to exit")
	}

	// v1.0.0 的 defer 绝不能给全新健康的 v2.0.0 写入 lastStartErr 误标 PhaseFaulted。
	eV2 := findEntry(t, host.List(), "vendor.upgrade")
	if eV2.Version != "2.0.0" || !eV2.DesiredEnabled || eV2.Phase != PhaseStopped || eV2.DisabledReason != "" || eV2.DisabledCode != "" {
		t.Fatalf("upgraded healthy v2.0.0 must be PhaseStopped without fault, got %+v", eV2)
	}

	res, err := host.Call(context.Background(), "vendor.upgrade/echo", json.RawMessage(`{"text":"v2-ok"}`))
	if err != nil || !strings.Contains(string(res.Output), "v2-ok") {
		t.Fatalf("Call on upgraded v2.0.0 failed: res=%+v err=%v", res, err)
	}
	if eReady := findEntry(t, host.List(), "vendor.upgrade"); eReady.Version != "2.0.0" || eReady.Phase != PhaseReady {
		t.Fatalf("expected upgraded v2.0.0 PhaseReady, got %+v", eReady)
	}
}

func TestInProcessRegistrationBatchAtomic(t *testing.T) {
	var notifications atomic.Int32
	host := New(Config{OnCatalogChanged: func() { notifications.Add(1) }})
	t.Cleanup(func() {
		if err := host.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	spec := func(id string) InProcessPluginSpec {
		return InProcessPluginSpec{Manifest: makeBuiltinEchoManifest(id, id, pluginapi.ActivationOnDemand), RunStream: makeInProcRunStream(testInProcServerOpts{})}
	}
	first, second := spec("plume.first"), spec("plume.second")
	for _, bad := range []InProcessPluginSpec{first, {Manifest: second.Manifest}} {
		if err := host.RegisterInProcessPlugin(first, bad); err == nil {
			t.Fatal("无效批次应失败")
		}
		if len(host.List().Plugins) != 0 || notifications.Load() != 0 {
			t.Fatal("失败批次不能发布部分目录")
		}
	}
	if err := host.RegisterInProcessPlugin(first, second); err != nil {
		t.Fatal(err)
	}
	if len(host.List().Plugins) != 2 || notifications.Load() != 1 {
		t.Fatal("重试成功只发布一次完整目录")
	}
	if err := host.RegisterInProcessPlugin(spec("plume.third"), first); err == nil || len(host.List().Plugins) != 2 || notifications.Load() != 1 {
		t.Fatal("与已注册项冲突时应保留原目录")
	}
}
