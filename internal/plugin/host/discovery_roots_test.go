package pluginhost

import (
	"bufio"
	"context"
	"crypto/ed25519"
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
)

// inProcMockLauncher 是仅用于单测的进程内管道模拟启动器：
// 实现真实 pluginapi v2 LF-JSON 并发线协议（hello / tool.call / hook.event / ui.rpc / ping / shutdown），
// 配合真实磁盘多目录发现与 Ed25519 验签/staging 校验，用于快速确定性验证四通道并发、慢钩子、Steward 与热重载。
type inProcMockLauncher struct {
	apiRange        pluginapi.VersionRange
	toolConcurrency int
	onTool          func(stopCh <-chan struct{}, img VerifiedImage, call pluginapi.ToolCall) (json.RawMessage, *pluginapi.Error)
	onHook          func(stopCh <-chan struct{}, img VerifiedImage, ev pluginapi.HookEvent)
	onSessionEvent  func(stopCh <-chan struct{}, img VerifiedImage, ev pluginapi.SessionEventBody)
	onUIRPC         func(stopCh <-chan struct{}, img VerifiedImage, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, *pluginapi.Error)
	nextPID         atomic.Int32
}

type inProcMockChild struct {
	pid      int
	stdinR   *io.PipeReader
	stdinW   *io.PipeWriter
	stdoutR  *io.PipeReader
	stdoutW  *io.PipeWriter
	stderrR  *io.PipeReader
	stderrW  *io.PipeWriter
	stopCh   chan struct{}
	doneCh   chan struct{}
	stopOnce sync.Once
}

func (c *inProcMockChild) PID() int              { return c.pid }
func (c *inProcMockChild) Stdin() io.WriteCloser { return c.stdinW }
func (c *inProcMockChild) Stdout() io.ReadCloser { return c.stdoutR }
func (c *inProcMockChild) Stderr() io.ReadCloser { return c.stderrR }
func (c *inProcMockChild) Wait() error {
	<-c.doneCh
	return nil
}
func (c *inProcMockChild) Kill() error {
	c.stopOnce.Do(func() {
		close(c.stopCh)
		_ = c.stdinR.Close()
		_ = c.stdoutW.Close()
		_ = c.stderrW.Close()
	})
	return nil
}

func (l *inProcMockLauncher) Available() bool { return true }

func (l *inProcMockLauncher) Launch(_ context.Context, img VerifiedImage, _ LaunchPolicy) (Child, error) {
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	pid := int(100000 + l.nextPID.Add(1))
	child := &inProcMockChild{
		pid:     pid,
		stdinR:  stdinR,
		stdinW:  stdinW,
		stdoutR: stdoutR,
		stdoutW: stdoutW,
		stderrR: stderrR,
		stderrW: stderrW,
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	peerAPI := l.apiRange
	if peerAPI.Major == 0 {
		peerAPI = pluginapi.V2_0Range
	}
	go func() {
		var (
			writeMu sync.Mutex
			wg      sync.WaitGroup
		)
		writeEnv := func(env pluginapi.Envelope) error {
			writeMu.Lock()
			defer writeMu.Unlock()
			return pluginapi.WriteFrame(child.stdoutW, env)
		}
		defer func() {
			wg.Wait()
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
			if env.Kind == pluginapi.KindNotify {
				switch env.Op {
				case pluginapi.OpHookEvent:
					ev, derr := pluginapi.DecodeHookEvent(env.Body)
					if derr == nil && l.onHook != nil {
						wg.Add(1)
						go func(e pluginapi.HookEvent) {
							defer wg.Done()
							l.onHook(child.stopCh, img, e)
						}(ev)
					}
				case pluginapi.OpSessionEvent:
					ev, derr := pluginapi.DecodeSessionEventBody(env.Body)
					if derr == nil && l.onSessionEvent != nil {
						wg.Add(1)
						go func(e pluginapi.SessionEventBody) {
							defer wg.Done()
							l.onSessionEvent(child.stopCh, img, e)
						}(ev)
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
				sel, nerr := pluginapi.Negotiate(req.API, peerAPI)
				if nerr != nil {
					return
				}
				conc := l.toolConcurrency
				if conc <= 0 {
					conc = req.Concurrency
				}
				if conc <= 0 {
					conc = pluginapi.DefaultToolConcurrency
				}
				body, _ := json.Marshal(pluginapi.HelloResponse{
					PluginID:       req.PluginID,
					PluginVersion:  req.PluginVersion,
					ManifestSHA256: req.ManifestSHA256,
					Selected:       sel,
					Nonce:          req.Nonce,
					Concurrency:    conc,
				})
				if werr := writeEnv(pluginapi.Envelope{
					V:    pluginapi.ProtocolVersion,
					Kind: pluginapi.KindResponse,
					ID:   env.ID,
					OK:   pluginapi.BoolPtr(true),
					Body: body,
				}); werr != nil {
					return
				}
			case pluginapi.OpToolCall:
				tc, derr := pluginapi.DecodeToolCall(env.Body)
				if derr != nil {
					return
				}
				reqID := env.ID
				wg.Add(1)
				go func() {
					defer wg.Done()
					var (
						out  json.RawMessage
						perr *pluginapi.Error
					)
					if l.onTool != nil {
						out, perr = l.onTool(child.stopCh, img, tc)
					}
					if perr != nil {
						_ = writeEnv(pluginapi.Envelope{
							V:     pluginapi.ProtocolVersion,
							Kind:  pluginapi.KindResponse,
							ID:    reqID,
							OK:    pluginapi.BoolPtr(false),
							Error: perr,
						})
						return
					}
					if len(out) == 0 {
						out = json.RawMessage(`{}`)
					}
					body, _ := json.Marshal(pluginapi.ToolResult{Output: out})
					_ = writeEnv(pluginapi.Envelope{
						V:    pluginapi.ProtocolVersion,
						Kind: pluginapi.KindResponse,
						ID:   reqID,
						OK:   pluginapi.BoolPtr(true),
						Body: body,
					})
				}()
			case pluginapi.OpUIMount:
				_ = writeEnv(pluginapi.Envelope{
					V:    pluginapi.ProtocolVersion,
					Kind: pluginapi.KindResponse,
					ID:   env.ID,
					OK:   pluginapi.BoolPtr(true),
					Body: json.RawMessage(`{}`),
				})
			case pluginapi.OpUIRPC:
				var req pluginapi.UIRPCRequest
				if uerr := json.Unmarshal(env.Body, &req); uerr != nil {
					return
				}
				reqID := env.ID
				wg.Add(1)
				go func() {
					defer wg.Done()
					var (
						resp pluginapi.UIRPCResponse
						perr *pluginapi.Error
					)
					if l.onUIRPC != nil {
						resp, perr = l.onUIRPC(child.stopCh, img, req)
					} else {
						resp.Result, _ = json.Marshal(map[string]any{"method": req.Method, "pid": pid})
					}
					if perr != nil {
						_ = writeEnv(pluginapi.Envelope{
							V:     pluginapi.ProtocolVersion,
							Kind:  pluginapi.KindResponse,
							ID:    reqID,
							OK:    pluginapi.BoolPtr(false),
							Error: perr,
						})
						return
					}
					if len(resp.Result) == 0 {
						resp.Result = json.RawMessage(`{}`)
					}
					body, _ := json.Marshal(resp)
					_ = writeEnv(pluginapi.Envelope{
						V:    pluginapi.ProtocolVersion,
						Kind: pluginapi.KindResponse,
						ID:   reqID,
						OK:   pluginapi.BoolPtr(true),
						Body: body,
					})
				}()
			case pluginapi.OpHookEvent:
				ev, derr := pluginapi.DecodeHookEvent(env.Body)
				if derr != nil {
					return
				}
				reqID := env.ID
				wg.Add(1)
				go func() {
					defer wg.Done()
					if l.onHook != nil {
						l.onHook(child.stopCh, img, ev)
					}
					_ = writeEnv(pluginapi.Envelope{
						V:    pluginapi.ProtocolVersion,
						Kind: pluginapi.KindResponse,
						ID:   reqID,
						OK:   pluginapi.BoolPtr(true),
						Body: json.RawMessage(`{}`),
					})
				}()
			case pluginapi.OpPing:
				if werr := writeEnv(pluginapi.Envelope{
					V:    pluginapi.ProtocolVersion,
					Kind: pluginapi.KindResponse,
					ID:   env.ID,
					OK:   pluginapi.BoolPtr(true),
					Body: json.RawMessage(`{}`),
				}); werr != nil {
					return
				}
			case pluginapi.OpShutdown:
				_ = writeEnv(pluginapi.Envelope{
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

// installSignedManifestPlugin 在 pluginDir 下写入带真实二进制 SHA-256 摘要与可选 Ed25519 v2 签名的外部插件清单。
func installSignedManifestPlugin(t *testing.T, pluginDir string, manifest pluginapi.Manifest, keyID string, priv ed25519.PrivateKey) string {
	t.Helper()
	target := CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	binBytes := []byte("mock-plugin:" + manifest.ID + ":" + manifest.Version)
	sum := sha256.Sum256(binBytes)
	fullArt := filepath.Join(pluginDir, filepath.FromSlash(artPath))
	if err := os.MkdirAll(filepath.Dir(fullArt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullArt, binBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	if manifest.ManifestVersion == 0 {
		manifest.ManifestVersion = pluginapi.ManifestVersion
	}
	if manifest.API.Major == 0 {
		manifest.API = pluginapi.V2_0Range
	}
	if manifest.Runtime == "" {
		manifest.Runtime = pluginapi.RuntimeNativeBin
	}
	manifest.Artifacts = map[string]pluginapi.Artifact{
		target: {
			Path:   artPath,
			SHA256: hex.EncodeToString(sum[:]),
		},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if priv != nil {
		if keyID == "" {
			keyID = "test-key-1"
		}
		sig, err := SignManifest(raw, keyID, priv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pluginDir, "manifest.sig"), sig, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return pluginDir
}

func versionedEchoManifest(id, version, displayName string) pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id,
		Version:         version,
		DisplayName:     displayName,
		API:             pluginapi.V2_0Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Tools: []pluginapi.ToolDef{{
			Name:        "echo",
			Title:       "Echo",
			Description: "Return running plugin version",
			InputSchema: json.RawMessage(`{"type":"object","additionalProperties":true,"properties":{}}`),
		}},
	}
}

func TestHostMultiRootPriorityOverrideAndRestoreHotReload(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	envDir := filepath.Join(dataDir, "env-plugins")
	localDir := filepath.Join(dataDir, "local-plugins")
	marketDir := filepath.Join(dataDir, "plugins")

	installSignedManifestPlugin(t, filepath.Join(envDir, "vendor.layered"), versionedEchoManifest("vendor.layered", "3.0.0", "Layered Env"), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(localDir, "vendor.layered"), versionedEchoManifest("vendor.layered", "2.0.0", "Layered Local"), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(marketDir, "vendor.layered"), versionedEchoManifest("vendor.layered", "1.0.0", "Layered Market"), "k1", priv)

	launcher := &inProcMockLauncher{
		apiRange: pluginapi.V2_0Range,
		onTool: func(_ <-chan struct{}, img VerifiedImage, _ pluginapi.ToolCall) (json.RawMessage, *pluginapi.Error) {
			out, _ := json.Marshal(map[string]string{"version": img.Version})
			return out, nil
		},
	}

	host := New(Config{
		DataDir: dataDir,
		PluginRoots: []PluginRoot{
			{Origin: OriginEnvPath, Dir: envDir},
			{Origin: OriginLocal, Dir: localDir},
			{Origin: OriginMarket, Dir: marketDir},
		},
		Launcher: launcher,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{
				KeyID:           "k1",
				PublicKey:       pub,
				AllowedPrefixes: []string{"vendor."},
			}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	callVersion := func() (string, int) {
		t.Helper()
		res, err := host.Call(context.Background(), "vendor.layered/echo", json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("Call vendor.layered/echo failed: %v", err)
		}
		var out struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal echo output failed: %v", err)
		}
		pid, ok := host.RunningPID("vendor.layered")
		if !ok || pid <= 0 {
			t.Fatalf("expected running pid after Call, got pid=%d ok=%v", pid, ok)
		}
		return out.Version, pid
	}

	// 1. 最高优先级 env (3.0.0) 生效，并记录遮蔽 local 与 market。
	cat, err := host.Refresh(context.Background())
	if err != nil || len(cat.Plugins) != 1 {
		t.Fatalf("Refresh failed: len=%d err=%v", len(cat.Plugins), err)
	}
	p := cat.Plugins[0]
	wantEnvShadows := []string{
		"local:" + filepath.Join(localDir, "vendor.layered"),
		"market:" + filepath.Join(marketDir, "vendor.layered"),
	}
	if p.Origin != OriginEnvPath || p.Version != "3.0.0" || p.Dir != filepath.Join(envDir, "vendor.layered") || !slices.Equal(p.Shadows, wantEnvShadows) {
		t.Fatalf("env priority entry mismatch: %+v", p)
	}
	verEnv, pidEnv := callVersion()
	if verEnv != "3.0.0" {
		t.Fatalf("expected running env version 3.0.0, got %q", verEnv)
	}

	// 2. 删除 env 目录后 Refresh：自动恢复 local (2.0.0) 并触发旧实例热回收。
	if err := os.RemoveAll(filepath.Join(envDir, "vendor.layered")); err != nil {
		t.Fatal(err)
	}
	cat, err = host.Refresh(context.Background())
	if err != nil || len(cat.Plugins) != 1 {
		t.Fatalf("Refresh after env delete failed: len=%d err=%v", len(cat.Plugins), err)
	}
	p = cat.Plugins[0]
	wantLocalShadows := []string{"market:" + filepath.Join(marketDir, "vendor.layered")}
	if p.Origin != OriginLocal || p.Version != "2.0.0" || p.Dir != filepath.Join(localDir, "vendor.layered") || !slices.Equal(p.Shadows, wantLocalShadows) {
		t.Fatalf("local restored entry mismatch: %+v", p)
	}
	waitUntil(t, 2*time.Second, func() bool {
		_, alive := host.RunningPID("vendor.layered")
		return !alive
	}, "env instance retired after fallback to local")

	verLocal, pidLocal := callVersion()
	if verLocal != "2.0.0" || pidLocal == pidEnv {
		t.Fatalf("expected hot-reloaded local version 2.0.0 with new pid, got ver=%q pid=%d (prev=%d)", verLocal, pidLocal, pidEnv)
	}

	// 3. 删除 local 目录后 Refresh：自动恢复 market (1.0.0) 并清空 Shadows、触发热重载。
	if err := os.RemoveAll(filepath.Join(localDir, "vendor.layered")); err != nil {
		t.Fatal(err)
	}
	cat, err = host.Refresh(context.Background())
	if err != nil || len(cat.Plugins) != 1 {
		t.Fatalf("Refresh after local delete failed: len=%d err=%v", len(cat.Plugins), err)
	}
	p = cat.Plugins[0]
	if p.Origin != OriginMarket || p.Version != "1.0.0" || p.Dir != filepath.Join(marketDir, "vendor.layered") || len(p.Shadows) != 0 {
		t.Fatalf("market restored entry mismatch: %+v", p)
	}
	waitUntil(t, 2*time.Second, func() bool {
		_, alive := host.RunningPID("vendor.layered")
		return !alive
	}, "local instance retired after fallback to market")

	verMarket, pidMarket := callVersion()
	if verMarket != "1.0.0" || pidMarket == pidLocal {
		t.Fatalf("expected hot-reloaded market version 1.0.0 with new pid, got ver=%q pid=%d (prev=%d)", verMarket, pidMarket, pidLocal)
	}
}

func TestHostDefaultRootsFromDataDirAndLegacyPluginsDir(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	localDir := filepath.Join(dataDir, "local-plugins")
	marketDir := filepath.Join(dataDir, "plugins")

	// 同代版本放进 local 与 market：仅配置 DataDir 时默认构建 [local-plugins, plugins]。
	installSignedManifestPlugin(t, filepath.Join(localDir, "vendor.same"), versionedEchoManifest("vendor.same", "1.0.0", "Same"), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(marketDir, "vendor.same"), versionedEchoManifest("vendor.same", "1.0.0", "Same"), "k1", priv)

	policy := TrustPolicy{
		Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
	}
	host := New(Config{
		DataDir:     dataDir,
		Launcher:    &inProcMockLauncher{apiRange: pluginapi.V2_0Range},
		TrustPolicy: policy,
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	cat, err := host.Refresh(context.Background())
	if err != nil || len(cat.Plugins) != 1 {
		t.Fatalf("default DataDir roots refresh failed: len=%d err=%v", len(cat.Plugins), err)
	}
	if cat.Plugins[0].Origin != OriginLocal || len(cat.Plugins[0].Shadows) != 1 {
		t.Fatalf("expected local origin shadowing market, got %+v", cat.Plugins[0])
	}

	// 即便两份副本代际完全相同，删除 local 后 Refresh 仍须同步更新 Origin、Dir 与 Shadows。
	if err := os.RemoveAll(filepath.Join(localDir, "vendor.same")); err != nil {
		t.Fatal(err)
	}
	cat, err = host.Refresh(context.Background())
	if err != nil || len(cat.Plugins) != 1 {
		t.Fatalf("refresh after same-gen local removal failed: len=%d err=%v", len(cat.Plugins), err)
	}
	if cat.Plugins[0].Origin != OriginMarket || cat.Plugins[0].Dir != filepath.Join(marketDir, "vendor.same") || len(cat.Plugins[0].Shadows) != 0 {
		t.Fatalf("expected metadata updated to market with empty shadows, got %+v", cat.Plugins[0])
	}

	// 兼容显式单目录 PluginsDir：不应扫描 DataDir 下的其他目录。
	customDir := t.TempDir()
	installSignedManifestPlugin(t, filepath.Join(customDir, "vendor.custom"), versionedEchoManifest("vendor.custom", "1.0.0", "Custom"), "k1", priv)
	singleHost := New(Config{
		DataDir:     dataDir,
		PluginsDir:  customDir,
		Launcher:    &inProcMockLauncher{apiRange: pluginapi.V2_0Range},
		TrustPolicy: policy,
	})
	t.Cleanup(func() { _ = singleHost.Close(context.Background()) })

	singleCat, err := singleHost.Refresh(context.Background())
	if err != nil || len(singleCat.Plugins) != 1 || singleCat.Plugins[0].ID != "vendor.custom" {
		t.Fatalf("explicit PluginsDir should scan only customDir, got %+v err=%v", singleCat.Plugins, err)
	}
}
