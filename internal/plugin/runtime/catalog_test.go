// catalog_test.go 验证插件目录只读映射、多目录优先级透传与恢复、启停状态回调、类型化生命周期事件分发与主机侧 KV 读写导入。
package pluginruntime

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host"
)

type hookCaptureLauncher struct {
	ch      chan pluginapi.HookEvent
	nextPID atomic.Int32
}

type hookCaptureChild struct {
	pid      int
	stdinR   *io.PipeReader
	stdinW   *io.PipeWriter
	stdoutR  *io.PipeReader
	stdoutW  *io.PipeWriter
	stderrR  *io.PipeReader
	stderrW  *io.PipeWriter
	doneCh   chan struct{}
	stopOnce sync.Once
}

func (c *hookCaptureChild) PID() int              { return c.pid }
func (c *hookCaptureChild) Stdin() io.WriteCloser { return c.stdinW }
func (c *hookCaptureChild) Stdout() io.ReadCloser { return c.stdoutR }
func (c *hookCaptureChild) Stderr() io.ReadCloser { return c.stderrR }
func (c *hookCaptureChild) Wait() error {
	<-c.doneCh
	return nil
}
func (c *hookCaptureChild) Kill() error {
	c.stopOnce.Do(func() {
		_ = c.stdinR.Close()
		_ = c.stdoutW.Close()
		_ = c.stderrW.Close()
	})
	return nil
}

func (l *hookCaptureLauncher) Available() bool { return true }

func (l *hookCaptureLauncher) Launch(_ context.Context, _ pluginhost.VerifiedImage, _ pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	child := &hookCaptureChild{
		pid:     int(200000 + l.nextPID.Add(1)),
		stdinR:  stdinR,
		stdinW:  stdinW,
		stdoutR: stdoutR,
		stdoutW: stdoutW,
		stderrR: stderrR,
		stderrW: stderrW,
		doneCh:  make(chan struct{}),
	}
	go func() {
		defer func() {
			_ = child.stdinR.Close()
			_ = child.stdoutW.Close()
			_ = child.stderrW.Close()
			close(child.doneCh)
		}()
		br := bufio.NewReaderSize(child.stdinR, 64*1024)
		for {
			env, err := pluginapi.ReadFrame(br)
			if err != nil {
				return
			}
			if env.Kind == pluginapi.KindNotify && env.Op == pluginapi.OpHookEvent {
				ev, derr := pluginapi.DecodeHookEvent(env.Body)
				if derr == nil && l.ch != nil {
					select {
					case l.ch <- ev:
					default:
					}
				}
				continue
			}
			if env.Kind != pluginapi.KindRequest {
				continue
			}
			switch env.Op {
			case pluginapi.OpHello:
				req, derr := pluginapi.DecodeHelloRequest(env.Body)
				if derr != nil {
					return
				}
				sel, nerr := pluginapi.Negotiate(req.API, pluginapi.V2_0Range)
				if nerr != nil {
					return
				}
				body, _ := json.Marshal(pluginapi.HelloResponse{
					PluginID:       req.PluginID,
					PluginVersion:  req.PluginVersion,
					ManifestSHA256: req.ManifestSHA256,
					Selected:       sel,
					Nonce:          req.Nonce,
				})
				if werr := pluginapi.WriteFrame(child.stdoutW, pluginapi.Envelope{
					V:    pluginapi.ProtocolVersion,
					Kind: pluginapi.KindResponse,
					ID:   env.ID,
					OK:   pluginapi.BoolPtr(true),
					Body: body,
				}); werr != nil {
					return
				}
			case pluginapi.OpToolCall:
				body, _ := json.Marshal(pluginapi.ToolResult{Output: json.RawMessage(`{}`)})
				if werr := pluginapi.WriteFrame(child.stdoutW, pluginapi.Envelope{
					V:    pluginapi.ProtocolVersion,
					Kind: pluginapi.KindResponse,
					ID:   env.ID,
					OK:   pluginapi.BoolPtr(true),
					Body: body,
				}); werr != nil {
					return
				}
			case pluginapi.OpHookEvent:
				ev, derr := pluginapi.DecodeHookEvent(env.Body)
				if derr == nil && l.ch != nil {
					select {
					case l.ch <- ev:
					default:
					}
				}
				if werr := pluginapi.WriteFrame(child.stdoutW, pluginapi.Envelope{
					V:    pluginapi.ProtocolVersion,
					Kind: pluginapi.KindResponse,
					ID:   env.ID,
					OK:   pluginapi.BoolPtr(true),
					Body: json.RawMessage(`{}`),
				}); werr != nil {
					return
				}
			case pluginapi.OpPing:
				if werr := pluginapi.WriteFrame(child.stdoutW, pluginapi.Envelope{
					V:    pluginapi.ProtocolVersion,
					Kind: pluginapi.KindResponse,
					ID:   env.ID,
					OK:   pluginapi.BoolPtr(true),
					Body: json.RawMessage(`{}`),
				}); werr != nil {
					return
				}
			case pluginapi.OpShutdown:
				_ = pluginapi.WriteFrame(child.stdoutW, pluginapi.Envelope{
					V:    pluginapi.ProtocolVersion,
					Kind: pluginapi.KindResponse,
					ID:   env.ID,
					OK:   pluginapi.BoolPtr(true),
					Body: json.RawMessage(`{}`),
				})
				return
			}
		}
	}()
	return child, nil
}

type noopAvailableLauncher struct{}

func (noopAvailableLauncher) Available() bool { return true }
func (noopAvailableLauncher) Launch(_ context.Context, _ pluginhost.VerifiedImage, _ pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, "not launched in catalog test")
}

func writeSignedExternalManifest(t *testing.T, pluginsDir, id, displayName string, priv ed25519.PrivateKey) {
	t.Helper()
	writeSignedExternalPluginAt(t, filepath.Join(pluginsDir, id), id, "1.2.3", displayName, nil, priv)
}

func writeSignedExternalPluginAt(t *testing.T, dir, id, version, displayName string, events []pluginapi.EventHook, priv ed25519.PrivateKey) {
	t.Helper()
	target := pluginhost.CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	binBytes := []byte("stub-binary-" + id + "-" + version)
	sum := sha256.Sum256(binBytes)
	fullArt := filepath.Join(dir, filepath.FromSlash(artPath))
	if err := os.MkdirAll(filepath.Dir(fullArt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullArt, binBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	if events == nil {
		events = []pluginapi.EventHook{}
	}
	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id,
		Version:         version,
		DisplayName:     displayName,
		API:             pluginapi.V2_0Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		Artifacts: map[string]pluginapi.Artifact{
			target: {
				Path:   artPath,
				SHA256: hex.EncodeToString(sum[:]),
			},
		},
		Tools: []pluginapi.ToolDef{{
			Name:        "ping",
			Title:       "Ping",
			Description: "ping tool",
			TimeoutMs:   5000,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
		Events:       events,
		Interceptors: []pluginapi.InterceptorDecl{},
		Capabilities: []pluginapi.CapabilityGrant{},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if priv != nil {
		sig, err := pluginhost.SignManifest(raw, "k1", priv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.sig"), sig, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCatalogSnapshotMapsStatusAndReasonCodes(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	writeSignedExternalManifest(t, pluginsDir, "vendor.signed", "Signed Ext", priv)
	writeSignedExternalManifest(t, pluginsDir, "vendor.unsigned", "Unsigned Ext", nil)

	// 1. 生产默认 DenyProcessLauncher：签名合法但无可用启动器 -> unavailable + isolation_unavailable；未签 -> unavailable + untrusted。
	prodRT := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: pluginhost.DenyProcessLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer prodRT.Close(context.Background())

	if _, err := prodRT.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	snap := prodRT.CatalogSnapshot()
	if len(snap) != 2 {
		t.Fatalf("expected 2 external entries, got %+v", snap)
	}
	byID := map[string]PluginEntry{}
	for _, e := range snap {
		byID[e.ID] = e
	}
	signed := byID["vendor.signed"]
	if signed.Name != "Signed Ext" || signed.Version != "1.2.3" || signed.Origin != string(pluginhost.OriginMarket) ||
		signed.Dir != filepath.Join(pluginsDir, "vendor.signed") || len(signed.Shadows) != 0 ||
		signed.Status != "unavailable" || !strings.Contains(signed.Reason, string(pluginapi.CodeIsolationUnavailable)) {
		t.Fatalf("unexpected signed entry under deny launcher: %+v", signed)
	}
	unsigned := byID["vendor.unsigned"]
	if unsigned.Origin != string(pluginhost.OriginMarket) || unsigned.Status != "unavailable" || !strings.Contains(unsigned.Reason, string(pluginapi.CodeUntrusted)) {
		t.Fatalf("unexpected unsigned entry: %+v", unsigned)
	}

	// 2. 隔离启动器可用时：合法外部插件映射为 enabled 且保留 ToolCount。
	availRT := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: noopAvailableLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer availRT.Close(context.Background())
	if _, err := availRT.Host().Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	availSnap := availRT.CatalogSnapshot()
	foundEnabled := false
	for _, e := range availSnap {
		if e.ID == "vendor.signed" {
			foundEnabled = true
			if e.Status != "enabled" || e.Reason != "" || e.ToolCount != 1 || e.Origin != string(pluginhost.OriginMarket) {
				t.Fatalf("expected enabled external entry with 1 tool, got %+v", e)
			}
		}
	}
	if !foundEnabled {
		t.Fatalf("missing vendor.signed in snapshot: %+v", availSnap)
	}
}

func TestPublishLifecycleValidationDefaultsCancelAndObservation(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	writeSignedExternalPluginAt(
		t,
		filepath.Join(pluginsDir, "vendor.hook-sink"),
		"vendor.hook-sink",
		"1.0.0",
		"Hook Sink",
		[]pluginapi.EventHook{pluginapi.EventSessionOpened, pluginapi.EventTurnFinished},
		priv,
	)

	launcher := &hookCaptureLauncher{ch: make(chan pluginapi.HookEvent, 8)}
	rt := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: launcher,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer rt.Close(context.Background())

	obsCh := make(chan pluginapi.SessionEventBody, 8)
	if err := rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "plume.lifecycle-obs",
			Version:         "1.0.0",
			DisplayName:     "Lifecycle Observer",
			API:             pluginapi.V2_0Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup},
			Observe:         pluginapi.StewardObserveAll,
		},
		RunStream: makeInProcObsStream(obsCh, nil),
	}); err != nil {
		t.Fatalf("register observer failed: %v", err)
	}

	if err := rt.RefreshAndSync(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	// 等待常驻观察插件进入 PhaseReady（使用有界 Ticker 轮询，禁用 time.Sleep）。
	waitObsReady := func() {
		t.Helper()
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		timeout := time.NewTimer(3 * time.Second)
		defer timeout.Stop()
		for {
			if next, _ := rt.DiffReadyObservers(nil); next["plume.lifecycle-obs"] > 0 {
				return
			}
			select {
			case <-ticker.C:
			case <-timeout.C:
				t.Fatal("timed out waiting for plume.lifecycle-obs to become ready")
			}
		}
	}
	waitObsReady()

	// 先通过一次工具调用将外部插件拉起至 Ready 状态（PublishLifecycle 绝不冷启动未运行的外部子进程）。
	if _, err := rt.Host().Call(context.Background(), "vendor.hook-sink/ping", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("wake external hook sink failed: %v", err)
	}

	// 取消的 ctx、不支持的事件名、空 SessionID 与非法组合载荷均应被静默忽略，既不发 Hook 也不发观察流。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	rt.PublishLifecycle(canceledCtx, pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, SessionID: "ignored"})
	rt.PublishLifecycle(context.Background(), pluginapi.HookEvent{Name: pluginapi.EventHook("pane.focus_changed"), SessionID: "ignored"})
	rt.PublishLifecycle(context.Background(), pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, SessionID: "   "})
	rt.PublishLifecycle(context.Background(), pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, SessionID: "sess-bad", TurnID: "disallowed"})
	rt.PublishLifecycle(context.Background(), pluginapi.HookEvent{Name: pluginapi.EventTurnFinished, SessionID: "sess-bad", Outcome: pluginapi.HookOutcome("bogus")})

	// 1. 显式 EventID 的 session.opened。
	rt.PublishLifecycle(context.Background(), pluginapi.HookEvent{
		Name:      pluginapi.EventSessionOpened,
		EventID:   "ev-open-1",
		SessionID: "sess-1",
	})
	// 2. 缺失 EventID / TurnID / Outcome 的 turn.finished 自动补齐默认值。
	rt.PublishLifecycle(context.Background(), pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		SessionID: "sess-1",
	})
	// 3. 显式 TurnID 与 OutcomeCancelled 的 turn.finished 保留显式值。
	rt.PublishLifecycle(context.Background(), pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		SessionID: "sess-1",
		TurnID:    "turn-42",
		Outcome:   pluginapi.OutcomeCancelled,
	})

	waitHook := func() pluginapi.HookEvent {
		t.Helper()
		select {
		case ev := <-launcher.ch:
			return ev
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for forwarded hook event")
			return pluginapi.HookEvent{}
		}
	}
	waitObs := func() pluginapi.SessionEventBody {
		t.Helper()
		select {
		case ev := <-obsCh:
			return ev
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for lifecycle observation event")
			return pluginapi.SessionEventBody{}
		}
	}

	ev1 := waitHook()
	if ev1.Name != pluginapi.EventSessionOpened || ev1.SessionID != "sess-1" || ev1.EventID != "ev-open-1" {
		t.Fatalf("unexpected first hook event: %+v", ev1)
	}
	obs1 := waitObs()
	var obs1Map map[string]string
	if obs1.Event != string(pluginapi.EventSessionOpened) || obs1.SessionID != "sess-1" || json.Unmarshal(obs1.Payload, &obs1Map) != nil {
		t.Fatalf("unexpected first observation event: %+v", obs1)
	}
	if obs1Map["sessionId"] != "sess-1" || obs1Map["eventId"] != "ev-open-1" || obs1Map["turnId"] != "" || obs1Map["outcome"] != "" {
		t.Fatalf("unexpected first observation payload: %+v", obs1Map)
	}

	ev2 := waitHook()
	if ev2.Name != pluginapi.EventTurnFinished || ev2.SessionID != "sess-1" ||
		!strings.HasPrefix(ev2.EventID, "rt-") || ev2.TurnID != "turn-"+ev2.EventID || ev2.Outcome != pluginapi.OutcomeCompleted {
		t.Fatalf("unexpected defaulted turn.finished hook event: %+v", ev2)
	}
	obs2 := waitObs()
	var obs2Map map[string]string
	if obs2.Event != string(pluginapi.EventTurnFinished) || obs2.SessionID != "sess-1" || json.Unmarshal(obs2.Payload, &obs2Map) != nil {
		t.Fatalf("unexpected second observation event: %+v", obs2)
	}
	if obs2Map["sessionId"] != "sess-1" || obs2Map["eventId"] != ev2.EventID || obs2Map["turnId"] != ev2.TurnID || obs2Map["outcome"] != string(pluginapi.OutcomeCompleted) {
		t.Fatalf("unexpected second observation payload: %+v", obs2Map)
	}

	ev3 := waitHook()
	if ev3.Name != pluginapi.EventTurnFinished || ev3.SessionID != "sess-1" || ev3.TurnID != "turn-42" || ev3.Outcome != pluginapi.OutcomeCancelled {
		t.Fatalf("unexpected explicit turn.finished hook event: %+v", ev3)
	}
	obs3 := waitObs()
	var obs3Map map[string]string
	if obs3.Event != string(pluginapi.EventTurnFinished) || obs3.SessionID != "sess-1" || json.Unmarshal(obs3.Payload, &obs3Map) != nil {
		t.Fatalf("unexpected third observation event: %+v", obs3)
	}
	if obs3Map["turnId"] != "turn-42" || obs3Map["outcome"] != string(pluginapi.OutcomeCancelled) || obs3Map["eventId"] != ev3.EventID {
		t.Fatalf("unexpected third observation payload: %+v", obs3Map)
	}
}

func TestPublishLifecycleBoundedNonBlockingAndSyncFallback(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	writeSignedExternalPluginAt(
		t,
		filepath.Join(pluginsDir, "vendor.hook-sink"),
		"vendor.hook-sink",
		"1.0.0",
		"Hook Sink",
		[]pluginapi.EventHook{pluginapi.EventSessionOpened},
		priv,
	)

	// 1. 有界通道已满时非阻塞丢弃，且取消 baseCtx 后彻底停止投递。
	rt := NewWithConfig(pluginhost.Config{DataDir: dataDir, Launcher: noopAvailableLauncher{}}, nil)
	defer rt.Close(context.Background())
	rt.hookOnce.Do(func() {
		rt.hookCh = make(chan pluginapi.HookEvent, 1)
	})
	rt.PublishLifecycle(context.Background(), pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, EventID: "ev-1", SessionID: "s1"})
	rt.PublishLifecycle(context.Background(), pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, EventID: "ev-2", SessionID: "s1"})
	if len(rt.hookCh) != 1 {
		t.Fatalf("expected bounded hook queue len=1, got %d", len(rt.hookCh))
	}
	gotQueued := <-rt.hookCh
	if gotQueued.EventID != "ev-1" {
		t.Fatalf("expected first event retained in bounded queue, got %+v", gotQueued)
	}
	rt.baseCancel()
	rt.PublishLifecycle(context.Background(), pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, EventID: "ev-after-cancel", SessionID: "s1"})
	if len(rt.hookCh) != 0 {
		t.Fatalf("expected no enqueue after baseCtx cancel, got len=%d", len(rt.hookCh))
	}

	// 2. baseCtx == nil 时同步投递 Host.Emit。
	launcher := &hookCaptureLauncher{ch: make(chan pluginapi.HookEvent, 4)}
	syncRT := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: launcher,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer syncRT.Close(context.Background())
	if _, err := syncRT.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	if _, err := syncRT.Host().Call(context.Background(), "vendor.hook-sink/ping", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("wake sink failed: %v", err)
	}
	syncRT.baseCancel()
	syncRT.baseCtx = nil
	syncRT.PublishLifecycle(context.Background(), pluginapi.HookEvent{
		Name:      pluginapi.EventSessionOpened,
		EventID:   "ev-sync-1",
		SessionID: "sess-sync",
	})
	select {
	case ev := <-launcher.ch:
		if ev.EventID != "ev-sync-1" || ev.SessionID != "sess-sync" {
			t.Fatalf("unexpected sync hook event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sync PublishLifecycle delivery")
	}
}

func TestDefaultPluginRootsPriorityDirectEnvAndRestore(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	directEnvDir := filepath.Join(base, "dev-direct-workspace")
	envParentDir := filepath.Join(base, "env-parent")
	localDir := filepath.Join(dataDir, "local-plugins")
	marketDir := filepath.Join(dataDir, "plugins")

	t.Setenv(EnvPluginPaths, directEnvDir+string(os.PathListSeparator)+envParentDir)

	roots := DefaultPluginRoots(dataDir)
	wantRoots := []pluginhost.PluginRoot{
		{Origin: pluginhost.OriginEnvPath, Dir: directEnvDir},
		{Origin: pluginhost.OriginEnvPath, Dir: envParentDir},
		{Origin: pluginhost.OriginLocal, Dir: localDir},
		{Origin: pluginhost.OriginMarket, Dir: marketDir},
	}
	if !slices.Equal(roots, wantRoots) {
		t.Fatalf("DefaultPluginRoots mismatch:\ngot =%#v\nwant=%#v", roots, wantRoots)
	}

	writeSignedExternalPluginAt(t, directEnvDir, "vendor.direct", "3.0.0", "Direct Env", nil, priv)
	writeSignedExternalPluginAt(t, filepath.Join(marketDir, "vendor.direct"), "vendor.direct", "1.0.0", "Direct Market", nil, priv)

	writeSignedExternalPluginAt(t, filepath.Join(envParentDir, "vendor.shared"), "vendor.shared", "3.0.0", "Shared Env", nil, priv)
	writeSignedExternalPluginAt(t, filepath.Join(localDir, "vendor.shared"), "vendor.shared", "2.0.0", "Shared Local", nil, priv)
	writeSignedExternalPluginAt(t, filepath.Join(marketDir, "vendor.shared"), "vendor.shared", "1.0.0", "Shared Market", nil, priv)

	rt := NewWithConfig(pluginhost.Config{
		DataDir:     dataDir,
		PluginRoots: DefaultPluginRoots(dataDir),
		Launcher:    noopAvailableLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer rt.Close(context.Background())

	if _, err := rt.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}

	lookup := func(id string) PluginEntry {
		t.Helper()
		for _, e := range rt.CatalogSnapshot() {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("missing plugin %q in CatalogSnapshot: %+v", id, rt.CatalogSnapshot())
		return PluginEntry{}
	}

	direct := lookup("vendor.direct")
	if direct.Origin != "env" || direct.Version != "3.0.0" || direct.Dir != directEnvDir ||
		!slices.Equal(direct.Shadows, []string{"market:" + filepath.Join(marketDir, "vendor.direct")}) {
		t.Fatalf("unexpected direct env entry: %+v", direct)
	}

	shared := lookup("vendor.shared")
	wantSharedShadows := []string{
		"local:" + filepath.Join(localDir, "vendor.shared"),
		"market:" + filepath.Join(marketDir, "vendor.shared"),
	}
	if shared.Origin != "env" || shared.Version != "3.0.0" || shared.Dir != filepath.Join(envParentDir, "vendor.shared") ||
		!slices.Equal(shared.Shadows, wantSharedShadows) {
		t.Fatalf("unexpected shared env entry: %+v", shared)
	}

	// 删除 env 与 local 副本后，自动恢复 market 版本并透传最新 Origin/Dir/Shadows。
	if err := os.RemoveAll(filepath.Join(envParentDir, "vendor.shared")); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Host().Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	sharedLocal := lookup("vendor.shared")
	if sharedLocal.Origin != "local" || sharedLocal.Version != "2.0.0" ||
		!slices.Equal(sharedLocal.Shadows, []string{"market:" + filepath.Join(marketDir, "vendor.shared")}) {
		t.Fatalf("expected fallback to local after removing env, got %+v", sharedLocal)
	}

	if err := os.RemoveAll(filepath.Join(localDir, "vendor.shared")); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Host().Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	sharedMarket := lookup("vendor.shared")
	if sharedMarket.Origin != "market" || sharedMarket.Version != "1.0.0" ||
		sharedMarket.Dir != filepath.Join(marketDir, "vendor.shared") || len(sharedMarket.Shadows) != 0 {
		t.Fatalf("expected fallback to market after removing local, got %+v", sharedMarket)
	}

	// 核对生产入口 New(dataDir, nil) 同步消费 PLUME_PLUGIN_PATHS + local-plugins + plugins，
	// 且在正式发行公钥表下对测试密钥保持 fail-closed（unavailable）。
	prodRT := New(dataDir, nil)
	defer prodRT.Close(context.Background())
	if _, err := prodRT.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("prod New refresh failed: %v", err)
	}
	foundDirectInProd := false
	foundMarketInProd := false
	for _, e := range prodRT.CatalogSnapshot() {
		if e.Origin == "env" && e.Dir == directEnvDir && e.Status == "unavailable" {
			foundDirectInProd = true
		}
		if e.ID == "vendor.shared" && e.Origin == "market" && e.Status == "unavailable" {
			foundMarketInProd = true
		}
	}
	if !foundDirectInProd || !foundMarketInProd {
		t.Fatalf("New(dataDir) must discover both PLUME_PLUGIN_PATHS and market dirs under fail-closed policy, got %+v", prodRT.CatalogSnapshot())
	}
}

func TestCatalogSnapshotExposesServiceConflicts(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	writeWithService := func(id, displayName string) {
		dir := filepath.Join(pluginsDir, id)
		writeSignedExternalPluginAt(t, dir, id, "1.0.0", displayName, nil, priv)
		raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		var m pluginapi.Manifest
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		m.Provides = []pluginapi.ServiceDecl{{Name: "vendor.shared-svc", Version: "1.0.0"}}
		updated, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), updated, 0o600); err != nil {
			t.Fatal(err)
		}
		sig, err := pluginhost.SignManifest(updated, "k1", priv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.sig"), sig, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeWithService("vendor.alpha", "Alpha")
	writeWithService("vendor.beta", "Beta")

	rt := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: noopAvailableLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer rt.Close(context.Background())

	if err := rt.RefreshAndSync(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	findEntry := func(id string) PluginEntry {
		t.Helper()
		for _, e := range rt.CatalogSnapshot() {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("missing entry %q", id)
		return PluginEntry{}
	}

	alpha := findEntry("vendor.alpha")
	if len(alpha.ServiceConflicts) != 1 || !alpha.ServiceConflicts[0].IsWinner ||
		alpha.ServiceConflicts[0].Service != "vendor.shared-svc" ||
		!slices.Equal(alpha.ServiceConflicts[0].Others, []string{"vendor.beta"}) {
		t.Fatalf("unexpected alpha ServiceConflicts: %+v", alpha.ServiceConflicts)
	}
	beta := findEntry("vendor.beta")
	if len(beta.ServiceConflicts) != 1 || beta.ServiceConflicts[0].IsWinner ||
		beta.ServiceConflicts[0].WinnerPluginID != "vendor.alpha" ||
		!slices.Equal(beta.ServiceConflicts[0].Others, []string{"vendor.alpha"}) {
		t.Fatalf("unexpected beta ServiceConflicts: %+v", beta.ServiceConflicts)
	}

	// 停用冲突方 beta 后，CatalogSnapshot 中双方冲突均应清空。
	if err := rt.SetPluginEnabled(context.Background(), "vendor.beta", false); err != nil {
		t.Fatalf("disable vendor.beta failed: %v", err)
	}
	if got := findEntry("vendor.alpha").ServiceConflicts; len(got) != 0 {
		t.Fatalf("expected alpha conflicts cleared after disabling beta, got %+v", got)
	}
	if got := findEntry("vendor.beta").ServiceConflicts; len(got) != 0 {
		t.Fatalf("expected beta conflicts cleared after disabling beta, got %+v", got)
	}
}

func TestIsPluginEnabledAndStateChangedCallback(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	writeSignedExternalManifest(t, pluginsDir, "vendor.toggle", "Toggle Plugin", priv)

	rt := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: noopAvailableLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer rt.Close(context.Background())

	if err := rt.RefreshAndSync(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	if !rt.IsPluginEnabled("vendor.toggle") {
		t.Fatal("expected vendor.toggle enabled after RefreshAndSync")
	}
	if rt.IsPluginEnabled("") || rt.IsPluginEnabled("vendor.missing") {
		t.Fatal("unknown or empty pluginID must not be reported enabled")
	}

	type stateEvent struct {
		pluginID   string
		enabled    bool
		seenActive bool
	}
	var events []stateEvent
	rt.SetOnPluginStateChangedCallback(func(pluginID string, enabled bool) {
		// 回调在锁外且子系统同步完成后触发，重入 IsPluginEnabled 不得死锁且应反映最新激活态。
		events = append(events, stateEvent{
			pluginID:   pluginID,
			enabled:    enabled,
			seenActive: rt.IsPluginEnabled(pluginID),
		})
	})

	if err := rt.SetPluginEnabled(context.Background(), "vendor.toggle", false); err != nil {
		t.Fatalf("SetPluginEnabled(false): %v", err)
	}
	if rt.IsPluginEnabled("vendor.toggle") {
		t.Fatal("expected vendor.toggle disabled")
	}
	if err := rt.SetPluginEnabled(context.Background(), "vendor.toggle", true); err != nil {
		t.Fatalf("SetPluginEnabled(true): %v", err)
	}
	if !rt.IsPluginEnabled("vendor.toggle") {
		t.Fatal("expected vendor.toggle re-enabled")
	}
	if err := rt.SetPluginEnabled(context.Background(), "vendor.nonexistent", false); err == nil {
		t.Fatal("expected error when toggling unknown plugin")
	}

	want := []stateEvent{
		{pluginID: "vendor.toggle", enabled: false, seenActive: false},
		{pluginID: "vendor.toggle", enabled: true, seenActive: true},
	}
	if !slices.Equal(events, want) {
		t.Fatalf("state changed callback events mismatch:\ngot =%+v\nwant=%+v", events, want)
	}
}

func compactJSONForTest(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatalf("compact json %q: %v", string(raw), err)
	}
	return buf.String()
}

func TestRuntimeStoreKVAndImportLegacyPluginSettings(t *testing.T) {
	rt := New(t.TempDir(), nil)
	defer rt.Close(context.Background())

	// 1. 缺失键返回 found=false；写入后可精确读回。
	if raw, found, err := rt.ReadPluginStoreKey("plume.notes", "settings"); err != nil || found || raw != nil {
		t.Fatalf("expected missing key, got raw=%s found=%v err=%v", raw, found, err)
	}
	if err := rt.WritePluginStoreKey("plume.notes", "settings", json.RawMessage(`{"existing":true}`)); err != nil {
		t.Fatalf("WritePluginStoreKey: %v", err)
	}
	raw, found, err := rt.ReadPluginStoreKey("plume.notes", "settings")
	if err != nil || !found || compactJSONForTest(t, raw) != `{"existing":true}` {
		t.Fatalf("unexpected ReadPluginStoreKey: raw=%s found=%v err=%v", raw, found, err)
	}

	// 2. ImportLegacyPluginSettings 首次仅导入合法且尚未存在 settings 键的插件，绝不覆盖已有设置，忽略非法 ID 与非法 JSON。
	imported, err := rt.ImportLegacyPluginSettings(map[string]json.RawMessage{
		"plume.alpha":  json.RawMessage(`{"mode":"compact"}`),
		"plume.beta":   json.RawMessage(`{"limit":5}`),
		"plume.notes":  json.RawMessage(`{"existing":false}`),
		"../escape":    json.RawMessage(`{"evil":true}`),
		"bad/id":       json.RawMessage(`{"evil":true}`),
		"":             json.RawMessage(`{"evil":true}`),
		"plume.empty":  json.RawMessage(`   `),
		"plume.broken": json.RawMessage(`{invalid`),
	})
	if err != nil || imported != 2 {
		t.Fatalf("first ImportLegacyPluginSettings got imported=%d err=%v, want 2, nil", imported, err)
	}

	for pid, want := range map[string]string{
		"plume.alpha": `{"mode":"compact"}`,
		"plume.beta":  `{"limit":5}`,
		"plume.notes": `{"existing":true}`,
	} {
		got, ok, rerr := rt.ReadPluginStoreKey(pid, "settings")
		if rerr != nil || !ok || compactJSONForTest(t, got) != want {
			t.Fatalf("plugin %s settings mismatch: got=%s ok=%v err=%v want=%s", pid, got, ok, rerr, want)
		}
	}
	if _, ok, rerr := rt.ReadPluginStoreKey("plume.empty", "settings"); rerr != nil || ok {
		t.Fatalf("empty legacy payload must be ignored, got ok=%v err=%v", ok, rerr)
	}

	// 3. 二次重复导入严格幂等，绝不覆盖已有 KV。
	importedAgain, err := rt.ImportLegacyPluginSettings(map[string]json.RawMessage{
		"plume.alpha": json.RawMessage(`{"mode":"overwritten"}`),
		"plume.beta":  json.RawMessage(`{"limit":99}`),
	})
	if err != nil || importedAgain != 0 {
		t.Fatalf("second ImportLegacyPluginSettings got imported=%d err=%v, want 0, nil", importedAgain, err)
	}
	gotAlpha, ok, err := rt.ReadPluginStoreKey("plume.alpha", "settings")
	if err != nil || !ok || compactJSONForTest(t, gotAlpha) != `{"mode":"compact"}` {
		t.Fatalf("second import overwrote existing settings: got=%s ok=%v err=%v", gotAlpha, ok, err)
	}

	// 4. 部分插件写入失败时，已成功项与用户后续编辑不受整批重试影响，清故障重试可恢复失败项。
	faultDir := t.TempDir()
	faultRT := New(faultDir, nil)
	defer faultRT.Close(context.Background())

	if err := faultRT.WritePluginStoreKey("plume.existing", "settings", json.RawMessage(`{"v":"newer"}`)); err != nil {
		t.Fatalf("seed plume.existing: %v", err)
	}
	blockedStore := filepath.Join(faultDir, "plugin-data", "plume.flaky", "store.json")
	if err := os.MkdirAll(blockedStore, 0o700); err != nil {
		t.Fatalf("inject flaky store dir: %v", err)
	}
	batch := map[string]json.RawMessage{
		"plume.existing": json.RawMessage(`{"v":"legacy-existing"}`),
		"plume.ok":       json.RawMessage(`{"v":"legacy-ok"}`),
		"plume.flaky":    json.RawMessage(`{"v":"legacy-flaky"}`),
	}
	firstImported, firstErr := faultRT.ImportLegacyPluginSettings(batch)
	if firstErr == nil || firstImported != 1 {
		t.Fatalf("partial failure import got imported=%d err=%v, want 1 and non-nil error", firstImported, firstErr)
	}
	// 用户在重试前手动修改已导入的 plume.ok 设置。
	if err := faultRT.WritePluginStoreKey("plume.ok", "settings", json.RawMessage(`{"v":"user-edited"}`)); err != nil {
		t.Fatalf("edit plume.ok settings: %v", err)
	}
	if err := os.RemoveAll(blockedStore); err != nil {
		t.Fatalf("clear flaky store fault: %v", err)
	}
	retryImported, retryErr := faultRT.ImportLegacyPluginSettings(batch)
	if retryErr != nil || retryImported != 1 {
		t.Fatalf("retry import after clearing fault got imported=%d err=%v, want 1, nil", retryImported, retryErr)
	}
	for pid, want := range map[string]string{
		"plume.existing": `{"v":"newer"}`,
		"plume.ok":       `{"v":"user-edited"}`,
		"plume.flaky":    `{"v":"legacy-flaky"}`,
	} {
		got, found, rerr := faultRT.ReadPluginStoreKey(pid, "settings")
		if rerr != nil || !found || compactJSONForTest(t, got) != want {
			t.Fatalf("after retry plugin %s settings mismatch: got=%s found=%v err=%v want=%s", pid, got, found, rerr, want)
		}
	}
}
