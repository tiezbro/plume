// catalog_test.go 验证外部插件目录只读映射、多目录优先级透传与恢复、原因码语义与有界异步 Hook 转发行为。
package pluginruntime

import (
	"bufio"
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

	// 1. 生产默认 DenySandboxLauncher：签名合法但无隔离后端 -> unavailable + isolation_unavailable；未签 -> unavailable + untrusted。
	prodRT := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: pluginhost.DenySandboxLauncher{},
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
	byID := map[string]ExternalPluginEntry{}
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

func TestEmitHookForwardsAsyncAndRespectsContext(t *testing.T) {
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

	if _, err := rt.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	// 先通过一次工具调用将外部插件拉起至 Ready 状态（Emit 绝不冷启动未运行的外部子进程）。
	if _, err := rt.Host().Call(context.Background(), "vendor.hook-sink/ping", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("wake external hook sink failed: %v", err)
	}

	// 取消的 ctx 与不支持的事件名均应安全忽略。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	rt.EmitHook(canceledCtx, "session.opened", map[string]any{"sessionId": "ignored"})
	rt.EmitHook(context.Background(), "pane.focus_changed", map[string]any{"sessionId": "ignored"})

	rt.EmitHook(context.Background(), "session.opened", map[string]any{
		"sessionId": "sess-1",
		"eventId":   "ev-open-1",
	})
	rt.EmitHook(context.Background(), "turn.finished", map[string]any{
		"sessionId": "sess-1",
		"turnId":    "turn-42",
		"outcome":   "canceled",
	})

	waitEvent := func() pluginapi.HookEvent {
		t.Helper()
		select {
		case ev := <-launcher.ch:
			return ev
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for forwarded hook event")
			return pluginapi.HookEvent{}
		}
	}

	ev1 := waitEvent()
	if ev1.Name != pluginapi.EventSessionOpened || ev1.SessionID != "sess-1" || ev1.EventID != "ev-open-1" {
		t.Fatalf("unexpected first hook event: %+v", ev1)
	}
	ev2 := waitEvent()
	if ev2.Name != pluginapi.EventTurnFinished || ev2.SessionID != "sess-1" || ev2.TurnID != "turn-42" || ev2.Outcome != pluginapi.OutcomeCancelled {
		t.Fatalf("unexpected second hook event: %+v", ev2)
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

	lookup := func(id string) ExternalPluginEntry {
		t.Helper()
		for _, e := range rt.CatalogSnapshot() {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("missing plugin %q in CatalogSnapshot: %+v", id, rt.CatalogSnapshot())
		return ExternalPluginEntry{}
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
	findEntry := func(id string) ExternalPluginEntry {
		t.Helper()
		for _, e := range rt.CatalogSnapshot() {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("missing entry %q", id)
		return ExternalPluginEntry{}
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
