package pluginhost

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/trust"
)

type labeledMockLauncher struct {
	label     string
	available bool
	inner     *inProcMockLauncher
	mu        sync.Mutex
	launched  []string
	beforeRun func(ctx context.Context, img VerifiedImage) error
}

func newLabeledMockLauncher(label string, available bool) *labeledMockLauncher {
	l := &labeledMockLauncher{
		label:     label,
		available: available,
	}
	l.inner = &inProcMockLauncher{
		apiRange: pluginapi.V2_3Range,
		onTool: func(_ <-chan struct{}, img VerifiedImage, _ pluginapi.ToolCall) (json.RawMessage, *pluginapi.Error) {
			raw, _ := json.Marshal(map[string]string{
				"launcher": l.label,
				"plugin":   img.PluginID,
			})
			return raw, nil
		},
	}
	return l
}

func (l *labeledMockLauncher) Available() bool { return l.available }

func (l *labeledMockLauncher) Launch(ctx context.Context, img VerifiedImage, policy LaunchPolicy) (Child, error) {
	if !l.available {
		return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, l.label+" launcher unavailable")
	}
	if l.beforeRun != nil {
		if err := l.beforeRun(ctx, img); err != nil {
			return nil, err
		}
	}
	l.mu.Lock()
	l.launched = append(l.launched, img.PluginID)
	l.mu.Unlock()
	return l.inner.Launch(ctx, img, policy)
}

func (l *labeledMockLauncher) count(pluginID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, id := range l.launched {
		if id == pluginID {
			n++
		}
	}
	return n
}

func writeMockNativePlugin(
	t *testing.T,
	parentDir, id, version string,
	activation pluginapi.ActivationMode,
	binBody []byte,
	keyID string,
	priv ed25519.PrivateKey,
) (pluginDir, manifestSHA, artifactSHA string) {
	t.Helper()
	pluginDir = filepath.Join(parentDir, id)
	target := CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	fullArt := filepath.Join(pluginDir, filepath.FromSlash(artPath))
	if err := os.MkdirAll(filepath.Dir(fullArt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullArt, binBody, 0o700); err != nil {
		t.Fatal(err)
	}
	artSum := sha256.Sum256(binBody)
	artifactSHA = hex.EncodeToString(artSum[:])

	m := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id,
		Version:         version,
		DisplayName:     "Mock " + id,
		API:             pluginapi.V2_3Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Artifacts: map[string]pluginapi.Artifact{
			target: {Path: artPath, SHA256: artifactSHA, Size: int64(len(binBody))},
		},
		Tools: []pluginapi.ToolDef{{
			Name:        "ping",
			Description: "Ping mock plugin",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
	}
	if activation != "" {
		m.Activation = pluginapi.ActivationSpec{Mode: activation, Reason: "test resident"}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	manSum := sha256.Sum256(raw)
	manifestSHA = hex.EncodeToString(manSum[:])

	sigPath := filepath.Join(pluginDir, "manifest.sig")
	if priv != nil {
		sig, serr := SignManifest(raw, keyID, priv)
		if serr != nil {
			t.Fatal(serr)
		}
		if err := os.WriteFile(sigPath, sig, 0o600); err != nil {
			t.Fatal(err)
		}
	} else {
		_ = os.Remove(sigPath)
	}
	return pluginDir, manifestSHA, artifactSHA
}

func findCatalogEntry(cat Catalog, id string) (PluginEntry, bool) {
	for _, p := range cat.Plugins {
		if p.ID == id {
			return p, true
		}
	}
	return PluginEntry{}, false
}

func TestSingleProcessLauncherSelectionAndAvailability(t *testing.T) {
	officialPub, officialPriv := generateTestKeypair(t)

	for _, available := range []bool{false, true} {
		name := "unavailable"
		if available {
			name = "available"
		}
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			marketDir := filepath.Join(dataDir, "plugins")
			writeMockNativePlugin(t, marketDir, "com.plumeai.demo", "1.0.0", pluginapi.ActivationOnStartup, []byte("demo-bin"), "k-official", officialPriv)

			var cfgLauncher ProcessLauncher
			mockLauncher := newLabeledMockLauncher("process", available)
			if available {
				cfgLauncher = mockLauncher
			} else {
				cfgLauncher = DenyProcessLauncher{}
			}

			host := New(Config{
				DataDir:  dataDir,
				Launcher: cfgLauncher,
				TrustPolicy: TrustPolicy{
					Keys: []TrustedKey{{
						KeyID:           "k-official",
						PublicKey:       officialPub,
						AllowedPrefixes: []string{"com.plumeai"},
					}},
				},
			})
			t.Cleanup(func() { _ = host.Close(context.Background()) })

			// 内置候选永远不经过外部 ProcessLauncher。
			if l, err := host.selectLauncherFor(&trust.DiscoveredPlugin{ID: "plume.builtin", Origin: OriginBuiltin}); l != nil || err != nil {
				t.Fatalf("expected (nil, nil) for builtin candidate, got (%v, %v)", l, err)
			}

			cat, err := host.Refresh(context.Background())
			if err != nil {
				t.Fatalf("Refresh failed: %v", err)
			}
			entry, ok := findCatalogEntry(cat, "com.plumeai.demo")
			if !ok {
				t.Fatal("missing com.plumeai.demo in catalog")
			}

			if available {
				if entry.Status != StatusEnabled {
					t.Fatalf("expected plugin enabled, got %+v", entry)
				}
				waitUntil(t, 2*time.Second, func() bool {
					_, alive := host.RunningPID("com.plumeai.demo")
					return alive
				}, "resident plugin auto-started")
				res, callErr := host.Call(context.Background(), "com.plumeai.demo/ping", nil)
				if callErr != nil {
					t.Fatalf("Call failed: %v", callErr)
				}
				if !strings.Contains(string(res.Output), `"launcher":"process"`) {
					t.Fatalf("unexpected launcher output: %s", string(res.Output))
				}
				if err := host.RestartPlugin(context.Background(), "com.plumeai.demo"); err != nil {
					t.Fatalf("RestartPlugin failed: %v", err)
				}
				if mockLauncher.count("com.plumeai.demo") < 2 {
					t.Fatalf("expected RestartPlugin to relaunch process, launches=%d", mockLauncher.count("com.plumeai.demo"))
				}
			} else {
				if entry.Status != StatusDisabled || entry.DisabledCode != pluginapi.CodeIsolationUnavailable || entry.Phase != PhaseFaulted {
					t.Fatalf("expected plugin disabled/faulted with isolation_unavailable, got %+v", entry)
				}
				_, callErr := host.Call(context.Background(), "com.plumeai.demo/ping", nil)
				var perr *pluginapi.Error
				if !errors.As(callErr, &perr) || perr.Code != pluginapi.CodeIsolationUnavailable {
					t.Fatalf("expected CodeIsolationUnavailable, got %v", callErr)
				}
			}
		})
	}
}

func TestSignedPluginKeyRevocationCancelsActiveAndInFlightStart(t *testing.T) {
	officialPub, officialPriv := generateTestKeypair(t)

	t.Run("active_instance_stopped_on_key_revocation", func(t *testing.T) {
		dataDir := t.TempDir()
		marketDir := filepath.Join(dataDir, "plugins")
		writeMockNativePlugin(t, marketDir, "com.plumeai.revoked", "1.0.0", "", []byte("bin-v1"), "k-official", officialPriv)

		host := New(Config{
			DataDir:  dataDir,
			Launcher: newLabeledMockLauncher("process", true),
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{{
					KeyID:           "k-official",
					PublicKey:       officialPub,
					AllowedPrefixes: []string{"com.plumeai"},
				}},
			},
		})
		t.Cleanup(func() { _ = host.Close(context.Background()) })

		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := host.Call(context.Background(), "com.plumeai.revoked/ping", nil); err != nil {
			t.Fatalf("initial Call failed: %v", err)
		}
		if _, alive := host.RunningPID("com.plumeai.revoked"); !alive {
			t.Fatal("expected live running instance")
		}

		host.cfg.TrustPolicy.Keys[0].Revoked = true
		cat, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		entry, ok := findCatalogEntry(cat, "com.plumeai.revoked")
		if !ok || entry.Status != StatusDisabled || entry.DisabledCode != pluginapi.CodeUntrusted {
			t.Fatalf("expected disabled/untrusted after key revocation, got %+v", entry)
		}
		if _, alive := host.RunningPID("com.plumeai.revoked"); alive || host.Stats().RunningProcs != 0 {
			t.Fatalf("expected process terminated immediately, running=%d", host.Stats().RunningProcs)
		}
		host.mu.RLock()
		ep := host.externals["com.plumeai.revoked"]
		host.mu.RUnlock()
		ep.mu.Lock()
		stagedNil := ep.stagedImage == nil
		ep.mu.Unlock()
		if !stagedNil {
			t.Fatal("expected stagedImage cleared after key revocation")
		}
	})

	t.Run("in_flight_start_cancelled_on_key_revocation", func(t *testing.T) {
		dataDir := t.TempDir()
		marketDir := filepath.Join(dataDir, "plugins")
		writeMockNativePlugin(t, marketDir, "com.plumeai.inflight", "1.0.0", "", []byte("inflight-bin"), "k-official", officialPriv)

		enteredLaunch := make(chan struct{})
		var enteredOnce sync.Once
		launcher := newLabeledMockLauncher("process", true)
		launcher.beforeRun = func(ctx context.Context, _ VerifiedImage) error {
			enteredOnce.Do(func() { close(enteredLaunch) })
			<-ctx.Done()
			return ctx.Err()
		}

		host := New(Config{
			DataDir:  dataDir,
			Launcher: launcher,
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{{
					KeyID:           "k-official",
					PublicKey:       officialPub,
					AllowedPrefixes: []string{"com.plumeai"},
				}},
			},
		})
		t.Cleanup(func() { _ = host.Close(context.Background()) })

		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		callErrCh := make(chan error, 1)
		go func() {
			_, err := host.Call(context.Background(), "com.plumeai.inflight/ping", nil)
			callErrCh <- err
		}()
		select {
		case <-enteredLaunch:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for in-flight launch")
		}

		host.cfg.TrustPolicy.Keys[0].Revoked = true
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-callErrCh:
			if err == nil {
				t.Fatal("expected in-flight call to fail after key revoked")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("in-flight start was not cancelled promptly on revocation")
		}
		if host.Stats().RunningProcs != 0 {
			t.Fatalf("expected 0 running procs after cancelling in-flight start, got %d", host.Stats().RunningProcs)
		}
	})
}
