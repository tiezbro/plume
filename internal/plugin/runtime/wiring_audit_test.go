// wiring_audit_test.go 验证定向会话观察无 O(N²) 放大、MentionHub 仅注册声明 mentions 槽位插件、
// 默认 ResourceBridge + 清单资源自动同步、服务拓扑逆序重启/冲突/自启、capgate 统一门禁与双向 state.sync 接线。
package pluginruntime

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

	"plume/internal/core/workspace/resources"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capext"
)

type auditPipeChild struct {
	pluginID string
	pid      int
	stdinR   *io.PipeReader
	stdinW   *io.PipeWriter
	stdoutR  *io.PipeReader
	stdoutW  *io.PipeWriter
	stderrR  *io.PipeReader
	stderrW  *io.PipeWriter
	writeMu  sync.Mutex
	doneCh   chan struct{}
	stopOnce sync.Once
}

func (c *auditPipeChild) PID() int              { return c.pid }
func (c *auditPipeChild) Stdin() io.WriteCloser { return c.stdinW }
func (c *auditPipeChild) Stdout() io.ReadCloser { return c.stdoutR }
func (c *auditPipeChild) Stderr() io.ReadCloser { return c.stderrR }
func (c *auditPipeChild) Wait() error {
	<-c.doneCh
	return nil
}
func (c *auditPipeChild) Kill() error {
	c.stopOnce.Do(func() {
		_ = c.stdinR.Close()
		_ = c.stdoutW.Close()
		_ = c.stderrW.Close()
	})
	return nil
}
func (c *auditPipeChild) writeFrame(env pluginapi.Envelope) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return pluginapi.WriteFrame(c.stdoutW, env)
}

type auditSessionRecord struct {
	PluginID string
	Body     pluginapi.SessionEventBody
}

type auditPipeLauncher struct {
	nextPID       atomic.Int32
	mu            sync.Mutex
	launches      []string
	shutdownOrder []string
	mentionCalls  []string
	sessionEvents []auditSessionRecord
	sessionCh     chan auditSessionRecord
	children      map[string]*auditPipeChild
}

func newAuditPipeLauncher() *auditPipeLauncher {
	return &auditPipeLauncher{
		sessionCh: make(chan auditSessionRecord, 32),
		children:  make(map[string]*auditPipeChild),
	}
}

func (l *auditPipeLauncher) Available() bool { return true }

func (l *auditPipeLauncher) Launch(_ context.Context, img pluginhost.VerifiedImage, _ pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	ch := &auditPipeChild{
		pluginID: img.PluginID,
		pid:      int(300000 + l.nextPID.Add(1)),
		stdinR:   stdinR,
		stdinW:   stdinW,
		stdoutR:  stdoutR,
		stdoutW:  stdoutW,
		stderrR:  stderrR,
		stderrW:  stderrW,
		doneCh:   make(chan struct{}),
	}
	l.mu.Lock()
	l.launches = append(l.launches, img.PluginID)
	l.children[img.PluginID] = ch
	l.mu.Unlock()

	go l.serveChild(ch)
	return ch, nil
}

func (l *auditPipeLauncher) serveChild(ch *auditPipeChild) {
	defer func() {
		_ = ch.stdinR.Close()
		_ = ch.stdoutW.Close()
		_ = ch.stderrW.Close()
		close(ch.doneCh)
	}()
	br := bufio.NewReaderSize(ch.stdinR, 64*1024)
	for {
		env, err := pluginapi.ReadFrame(br)
		if err != nil {
			return
		}
		if env.Kind == pluginapi.KindNotify && env.Op == pluginapi.OpSessionEvent {
			var body pluginapi.SessionEventBody
			if json.Unmarshal(env.Body, &body) == nil {
				rec := auditSessionRecord{PluginID: ch.pluginID, Body: body}
				l.mu.Lock()
				l.sessionEvents = append(l.sessionEvents, rec)
				l.mu.Unlock()
				select {
				case l.sessionCh <- rec:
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
				PluginID: req.PluginID, PluginVersion: req.PluginVersion,
				ManifestSHA256: req.ManifestSHA256, Selected: sel, Nonce: req.Nonce,
			})
			if ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}) != nil {
				return
			}
		case pluginapi.OpPing:
			if ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)}) != nil {
				return
			}
		case pluginapi.OpToolCall:
			body, _ := json.Marshal(pluginapi.ToolResult{Output: json.RawMessage(`{}`)})
			if ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}) != nil {
				return
			}
		case pluginapi.OpMentionQuery:
			l.mu.Lock()
			l.mentionCalls = append(l.mentionCalls, ch.pluginID)
			l.mu.Unlock()
			body, _ := json.Marshal(pluginapi.MentionQueryResponse{
				Items: []pluginapi.MentionCandidate{{ID: "m1", Label: ch.pluginID + ":item"}},
			})
			if ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}) != nil {
				return
			}
		case pluginapi.OpResourceList:
			body, _ := json.Marshal(pluginapi.ResourceListResponse{
				Resources: []pluginapi.ResourceEntry{{URI: "docs://guide", Name: "Guide", Description: "Plugin docs guide"}},
			})
			if ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}) != nil {
				return
			}
		case pluginapi.OpResourceRead:
			var req pluginapi.ResourceReadRequest
			_ = json.Unmarshal(env.Body, &req)
			body, _ := json.Marshal(pluginapi.ResourceReadResponse{
				URI: req.URI, MimeType: "text/markdown", Text: "# " + ch.pluginID + ":" + req.URI,
			})
			if ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}) != nil {
				return
			}
		case pluginapi.OpShutdown:
			l.mu.Lock()
			l.shutdownOrder = append(l.shutdownOrder, ch.pluginID)
			l.mu.Unlock()
			_ = ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)})
			return
		}
	}
}

func (l *auditPipeLauncher) emitInboundStateSync(pluginID string, body pluginapi.StateSyncBody) error {
	l.mu.Lock()
	ch := l.children[pluginID]
	l.mu.Unlock()
	if ch == nil {
		return errors.New("plugin child not running")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return ch.writeFrame(pluginapi.Envelope{
		V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpStateSync, Body: raw,
	})
}

func (l *auditPipeLauncher) launchCount(pluginID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, id := range l.launches {
		if id == pluginID {
			n++
		}
	}
	return n
}

func (l *auditPipeLauncher) launchesSnapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.launches)
}

func (l *auditPipeLauncher) shutdownsSnapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.shutdownOrder)
}

func (l *auditPipeLauncher) resetTracking() {
	l.mu.Lock()
	l.launches = nil
	l.shutdownOrder = nil
	l.mu.Unlock()
}

func writeCustomSignedPlugin(t *testing.T, dir string, m pluginapi.Manifest, priv ed25519.PrivateKey) {
	t.Helper()
	target := pluginhost.CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	binBytes := []byte("audit-stub-" + m.ID + "-" + m.Version)
	sum := sha256.Sum256(binBytes)
	fullArt := filepath.Join(dir, filepath.FromSlash(artPath))
	if err := os.MkdirAll(filepath.Dir(fullArt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullArt, binBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	m.ManifestVersion = pluginapi.ManifestVersion
	m.API = pluginapi.V2_0Range
	m.Runtime = pluginapi.RuntimeNativeBin
	m.Artifacts = map[string]pluginapi.Artifact{
		target: {Path: artPath, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(binBytes))},
	}
	if m.DisplayName == "" {
		m.DisplayName = m.ID
	}
	if len(m.Tools) == 0 {
		m.Tools = []pluginapi.ToolDef{{
			Name: "ping", Description: "ping tool", TimeoutMs: 5000, InputSchema: json.RawMessage(`{"type":"object"}`),
		}}
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest invalid for %s: %v", m.ID, err)
	}
	raw, err := json.Marshal(m)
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

func TestObservationHubDirectedEmitNoQuadraticAmplification(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	for _, id := range []string{"vendor.obs-a", "vendor.obs-b"} {
		writeCustomSignedPlugin(t, filepath.Join(pluginsDir, id), pluginapi.Manifest{
			ID: id, Version: "1.0.0", Observe: pluginapi.StewardObserveAll,
			Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionObserveAll}},
		}, priv)
	}
	launcher := newAuditPipeLauncher()
	rt := NewWithConfig(pluginhost.Config{
		DataDir: dataDir, Launcher: launcher,
		TrustPolicy: pluginhost.TrustPolicy{Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}}},
	}, nil)
	defer rt.Close(context.Background())

	e2eMust(t, rt.RefreshAndSync(context.Background()), "RefreshAndSync")
	// 拉起两个观察插件（不冷启动未运行进程）。
	for _, id := range []string{"vendor.obs-a", "vendor.obs-b"} {
		_, err := rt.Host().Call(context.Background(), id+"/ping", json.RawMessage(`{}`))
		e2eMust(t, err, "wake "+id)
	}

	rt.PublishObservationEvent("turn.finished", "sess-obs-1", "done", false)
	counts := map[string]int{}
	for i := 0; i < 2; i++ {
		select {
		case rec := <-launcher.sessionCh:
			counts[rec.PluginID]++
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for directed session events, got=%v", counts)
		}
	}
	// 短暂确认无额外 O(N²) 重复投递进入通道（若退化为广播，此时已有 4 条同步写入缓冲通道）。
	select {
	case extra := <-launcher.sessionCh:
		t.Fatalf("unexpected duplicate session.event amplification: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}
	if counts["vendor.obs-a"] != 1 || counts["vendor.obs-b"] != 1 {
		t.Fatalf("expected exactly 1 event per subscriber, got %v", counts)
	}
}

func TestMentionHubOnlyRegistersPluginsWithMentionsSlot(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	writeCustomSignedPlugin(t, filepath.Join(pluginsDir, "vendor.with-mention"), pluginapi.Manifest{
		ID: "vendor.with-mention", Version: "1.0.0",
		UISlots: []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotMentions, ID: "mentions", Title: "Mentions"}},
	}, priv)
	writeCustomSignedPlugin(t, filepath.Join(pluginsDir, "vendor.no-mention"), pluginapi.Manifest{
		ID: "vendor.no-mention", Version: "1.0.0",
	}, priv)

	launcher := newAuditPipeLauncher()
	rt := NewWithConfig(pluginhost.Config{
		DataDir: dataDir, Launcher: launcher,
		TrustPolicy: pluginhost.TrustPolicy{Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}}},
	}, nil)
	defer rt.Close(context.Background())

	e2eMust(t, rt.RefreshAndSync(context.Background()), "RefreshAndSync")
	got := rt.MentionHub().Query(context.Background(), "item", "sess-1", "", 10)
	if len(got) != 1 || got[0].PluginID != "vendor.with-mention" {
		t.Fatalf("expected mention query only from vendor.with-mention, got %+v", got)
	}
	if launcher.launchCount("vendor.no-mention") != 0 {
		t.Fatalf("plugin without mentions slot must never be cold-started by @ query, launches=%d", launcher.launchCount("vendor.no-mention"))
	}
}

func TestDefaultResourceBridgeAndManifestResourcesAutoSync(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	writeCustomSignedPlugin(t, filepath.Join(pluginsDir, "vendor.docs"), pluginapi.Manifest{
		ID: "vendor.docs", Version: "1.0.0",
		Resources:    []pluginapi.ResourceSchemeDecl{{Scheme: "docs", Description: "Plugin docs", ReadOnly: true}},
		Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapResourcesRegister}},
	}, priv)

	launcher := newAuditPipeLauncher()
	rt := NewWithConfig(pluginhost.Config{
		DataDir: dataDir, Launcher: launcher,
		TrustPolicy: pluginhost.TrustPolicy{Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}}},
	}, nil)
	defer rt.Close(context.Background())

	resRouter := resources.NewRouter()
	// ResourceBridge 留 nil，验证 BindExtendedCapabilities 自动装配默认 Host 委托实现。
	rt.BindExtendedCapabilities(capext.Deps{Resources: resRouter})
	e2eMust(t, rt.RefreshAndSync(context.Background()), "RefreshAndSync")

	ctx := context.Background()
	listed, err := resRouter.Resolve(ctx, "docs://", resources.Scope{})
	e2eMust(t, err, "list docs://")
	if !strings.Contains(listed.Content, "docs://guide") {
		t.Fatalf("expected listed docs://guide via default ResourceBridge, got %q", listed.Content)
	}
	readRes, err := resRouter.Resolve(ctx, "docs://guide", resources.Scope{})
	e2eMust(t, err, "read docs://guide")
	if readRes.Content != "# vendor.docs:docs://guide" || readRes.ContentType != "text/markdown" {
		t.Fatalf("unexpected read docs://guide result: %+v", readRes)
	}
	if err := resRouter.Write(ctx, "docs://guide", "forbidden", resources.Scope{}); !errors.Is(err, resources.ErrReadOnly) {
		t.Fatalf("manifest resource must stay read-only, got err=%v", err)
	}

	// 动态 resources.register 同样经默认 ResourceBridge 成功而不返回 CodeUnsupported。
	_, err = rt.InvokeCapability(ctx, "vendor.docs", pluginapi.CapResourcesRegister, "register", "", json.RawMessage(`{"scheme":"wiki","description":"Dynamic wiki"}`))
	e2eMust(t, err, "dynamic resources.register")
	if !resRouter.CanResolve("wiki://home") {
		t.Fatal("expected dynamic wiki:// scheme registered")
	}

	// 停用插件后自动注销清单声明的 docs:// scheme。
	e2eMust(t, rt.SetPluginEnabled(ctx, "vendor.docs", false), "disable vendor.docs")
	if _, err := resRouter.Resolve(ctx, "docs://guide", resources.Scope{}); !errors.Is(err, resources.ErrUnknownScheme) {
		t.Fatalf("expected disabled plugin scheme unregistered with ErrUnknownScheme, got %v", err)
	}
}

func TestServiceReconcileRestartOrderConflictsAndAutoStart(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")

	provDir := filepath.Join(pluginsDir, "vendor.svc-prov")
	writeCustomSignedPlugin(t, provDir, pluginapi.Manifest{
		ID: "vendor.svc-prov", Version: "1.0.0",
		Provides: []pluginapi.ServiceDecl{{Name: "svc.core", Version: "1.0.0"}},
	}, priv)
	writeCustomSignedPlugin(t, filepath.Join(pluginsDir, "vendor.svc-mid"), pluginapi.Manifest{
		ID: "vendor.svc-mid", Version: "1.0.0",
		Activation: pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup, Reason: "service mid"},
		Inject:     []string{"svc.core"},
		Provides:   []pluginapi.ServiceDecl{{Name: "svc.mid", Version: "1.0.0"}},
	}, priv)
	writeCustomSignedPlugin(t, filepath.Join(pluginsDir, "vendor.svc-outer"), pluginapi.Manifest{
		ID: "vendor.svc-outer", Version: "1.0.0",
		Activation: pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup, Reason: "service outer"},
		Inject:     []string{"svc.mid"},
	}, priv)

	launcher := newAuditPipeLauncher()
	rt := NewWithConfig(pluginhost.Config{
		DataDir:          dataDir,
		Launcher:         launcher,
		InitialEnabledFn: func(id string) bool { return id != "vendor.svc-prov" },
		TrustPolicy:      pluginhost.TrustPolicy{Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}}},
	}, nil)
	defer rt.Close(context.Background())

	var errMu sync.Mutex
	var reportedErrs []string
	rt.SetErrorCallback(func(err error) {
		errMu.Lock()
		reportedErrs = append(reportedErrs, err.Error())
		errMu.Unlock()
	})

	ctx := context.Background()
	e2eMust(t, rt.RefreshAndSync(ctx), "initial RefreshAndSync")
	e2eWaitUntil(t, 2*time.Second, "dependents settled in StateWaitingDeps", func() bool {
		st, _ := rt.Host().State("vendor.svc-mid")
		return st == pluginhost.StateWaitingDeps && rt.Host().Stats().RunningProcs == 0
	})

	// 启用提供方后依赖解除，reconcileServices 触发 StartAutoPlugins 冷启两个 onStartup 消费方。
	e2eMust(t, rt.SetPluginEnabled(ctx, "vendor.svc-prov", true), "enable provider")
	e2eWaitUntil(t, 3*time.Second, "onStartup dependents auto-started", func() bool {
		_, okMid := rt.Host().RunningPID("vendor.svc-mid")
		_, okOuter := rt.Host().RunningPID("vendor.svc-outer")
		return okMid && okOuter
	})
	midPID1, _ := rt.Host().RunningPID("vendor.svc-mid")
	outerPID1, _ := rt.Host().RunningPID("vendor.svc-outer")
	launcher.resetTracking()

	// 升级提供方至 2.0.0 触发 Generation 变更，断言按拓扑逆序（outer 先于 mid）串行重启并获得新 PID。
	writeCustomSignedPlugin(t, provDir, pluginapi.Manifest{
		ID: "vendor.svc-prov", Version: "2.0.0",
		Provides: []pluginapi.ServiceDecl{{Name: "svc.core", Version: "2.0.0"}},
	}, priv)
	e2eMust(t, rt.RefreshAndSync(ctx), "upgrade provider RefreshAndSync")
	e2eWaitUntil(t, 3*time.Second, "dependents restarted in reverse topological order", func() bool {
		pMid, okMid := rt.Host().RunningPID("vendor.svc-mid")
		pOuter, okOuter := rt.Host().RunningPID("vendor.svc-outer")
		shuts := launcher.shutdownsSnapshot()
		return okMid && okOuter && pMid != midPID1 && pOuter != outerPID1 &&
			slices.Contains(shuts, "vendor.svc-outer") && slices.Contains(shuts, "vendor.svc-mid")
	})
	restarted := launcher.launchesSnapshot()
	idxOuter, idxMid := slices.Index(restarted, "vendor.svc-outer"), slices.Index(restarted, "vendor.svc-mid")
	if idxOuter < 0 || idxMid < 0 || idxOuter >= idxMid {
		t.Fatalf("expected vendor.svc-outer restarted before vendor.svc-mid, restartLaunches=%v", restarted)
	}

	// 引入同名服务冲突插件，断言 Host.ServiceConflicts 与 SetErrorCallback 均收到诊断，移除后清除。
	dupDir := filepath.Join(pluginsDir, "vendor.svc-prov-dup")
	writeCustomSignedPlugin(t, dupDir, pluginapi.Manifest{
		ID: "vendor.svc-prov-dup", Version: "1.0.0",
		Provides: []pluginapi.ServiceDecl{{Name: "svc.core", Version: "1.0.0"}},
	}, priv)
	e2eMust(t, rt.RefreshAndSync(ctx), "conflict RefreshAndSync")
	if diag := rt.Host().ServiceConflicts()["svc.core"]; !strings.Contains(diag, "svc.core") {
		t.Fatalf("expected service conflict recorded on Host, got %+v", rt.Host().ServiceConflicts())
	}
	errMu.Lock()
	hasConflictErr := slices.ContainsFunc(reportedErrs, func(s string) bool { return strings.Contains(s, "svc.core") })
	errMu.Unlock()
	if !hasConflictErr {
		t.Fatalf("expected service conflict reported via error callback, got %v", reportedErrs)
	}
	e2eMust(t, os.RemoveAll(dupDir), "remove duplicate provider")
	e2eMust(t, rt.RefreshAndSync(ctx), "clear conflict RefreshAndSync")
	if len(rt.Host().ServiceConflicts()) != 0 {
		t.Fatalf("expected resolved conflict cleared, got %+v", rt.Host().ServiceConflicts())
	}
}

func TestInvokeCapabilityViaGateCallbacksAndStateSync(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	htmlBytes := []byte("<html><body>settings</body></html>")
	pDir := filepath.Join(pluginsDir, "vendor.gate")
	e2eWriteFile(t, filepath.Join(pDir, "ui", "settings.html"), htmlBytes, 0o600)
	writeCustomSignedPlugin(t, pDir, pluginapi.Manifest{
		ID: "vendor.gate", Version: "1.0.0",
		UIAssets: []pluginapi.AssetDigest{{Path: "ui/settings.html", SHA256: e2eSHA256Hex(htmlBytes), Size: int64(len(htmlBytes))}},
		UISlots:  []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotSettings, ID: "prefs", Title: "Prefs", Entry: "ui/settings.html"}},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapSessionStoreWrite},
			{Name: pluginapi.CapSessionStoreRead},
		},
	}, priv)

	launcher := newAuditPipeLauncher()
	rt := NewWithConfig(pluginhost.Config{
		DataDir:         dataDir,
		Launcher:        launcher,
		CapabilityQuota: capgate.QuotaConfig{MaxRequests: 2, Window: time.Minute},
		TrustPolicy:     pluginhost.TrustPolicy{Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}}},
	}, nil)
	defer rt.Close(context.Background())

	var (
		disabledIDs []string
		changedCnt  atomic.Int32
		htmlEvents  = make(chan struct {
			topic   string
			payload any
		}, 8)
		stateSyncs = make(chan pluginapi.StateSyncBody, 4)
	)
	rt.SetOnPluginDisabledCallback(func(ev PluginDisabledEvent) { disabledIDs = append(disabledIDs, ev.PluginID) })
	rt.SetOnCatalogChangedCallback(func() { changedCnt.Add(1) })
	rt.SetHTMLStateSyncCallback(func(_, topic string, payload any) {
		htmlEvents <- struct {
			topic   string
			payload any
		}{topic: topic, payload: payload}
	})
	rt.mu.Lock()
	rt.stateSyncFn = func(_ context.Context, _ string, body pluginapi.StateSyncBody) error {
		stateSyncs <- body
		return nil
	}
	rt.mu.Unlock()

	ctx := context.Background()
	v0 := rt.CatalogVersion()
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync")
	v1 := rt.CatalogVersion()
	if v1 <= v0 || changedCnt.Load() < 1 {
		t.Fatalf("expected CatalogVersion increment and onCatalogChanged, v0=%d v1=%d changed=%d", v0, v1, changedCnt.Load())
	}

	// 启动插件以接收 state.sync。
	_, err = rt.Host().Call(ctx, "vendor.gate/ping", json.RawMessage(`{}`))
	e2eMust(t, err, "wake vendor.gate")

	// 1. HasSettings 槽位兼容 settings.write（无需清单重复声明 settings.write），且触发 OnStateChanged -> state.sync 与前端事件。
	_, err = rt.InvokeCapability(ctx, "vendor.gate", pluginapi.CapSettingsWrite, "set", "", json.RawMessage(`{"key":"mode","value":"fast"}`))
	e2eMust(t, err, "settings.write via HasSettings")
	select {
	case syncBody := <-stateSyncs:
		if syncBody.Scope != "settings" || !strings.Contains(string(syncBody.Data), `"fast"`) {
			t.Fatalf("unexpected outbound state.sync body: %+v", syncBody)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for outbound state.sync")
	}
	select {
	case ev := <-htmlEvents:
		if ev.topic != "settings" {
			t.Fatalf("expected outbound settings HTML event, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for outbound settings HTML event")
	}

	// 2. session_store 写入自动规范化为 "sessionStore" 并推送。
	_, err = rt.InvokeCapability(ctx, "vendor.gate", pluginapi.CapSessionStoreWrite, "set", "sess-1", json.RawMessage(`{"key":"draft","value":"abc"}`))
	e2eMust(t, err, "session_store.write")
	select {
	case syncBody := <-stateSyncs:
		if syncBody.Scope != "sessionStore" || syncBody.SessionID != "sess-1" {
			t.Fatalf("expected normalized sessionStore scope, got %+v", syncBody)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sessionStore state.sync")
	}
	select {
	case ev := <-htmlEvents:
		if ev.topic != "sessionStore" {
			t.Fatalf("expected outbound sessionStore HTML event, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for outbound sessionStore HTML event")
	}

	// 3. 第 3 次经 capgate.Gate 触发限流 CodeQuotaExceeded；未授权能力拒绝。
	_, err = rt.InvokeCapability(ctx, "vendor.gate", pluginapi.CapSettingsRead, "get", "", json.RawMessage(`{"key":"mode"}`))
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeQuotaExceeded {
		t.Fatalf("expected CodeQuotaExceeded from capgate.Gate on 3rd request, got %v", err)
	}
	_, err = rt.InvokeCapability(ctx, "vendor.gate", pluginapi.CapStoreWrite, "set", "", json.RawMessage(`{"key":"x","value":1}`))
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("expected CodePermissionDenied for ungranted store.write, got %v", err)
	}

	// 4. 插件主动推送入站 state.sync 单向转发至前端回调，绝不回写触发死循环。
	e2eMust(t, launcher.emitInboundStateSync("vendor.gate", pluginapi.StateSyncBody{
		Scope: "store", Revision: 9, Data: json.RawMessage(`{"pushed":true}`),
	}), "emit inbound state.sync")
	select {
	case ev := <-htmlEvents:
		if ev.topic != "store" {
			t.Fatalf("expected inbound state.sync forwarded to topic store, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for inbound state.sync HTML event")
	}
	select {
	case loopBody := <-stateSyncs:
		t.Fatalf("inbound state.sync must not loop back to outbound state.sync: %+v", loopBody)
	case <-time.After(50 * time.Millisecond):
	}

	// 5. 停用插件触发 onPluginDisabled 并递增 CatalogVersion，且拒绝停用插件的 InvokeCapability；同时验证 NewWithOptions 构造签名。
	e2eMust(t, rt.SetPluginEnabled(ctx, "vendor.gate", false), "disable vendor.gate")
	if rt.CatalogVersion() <= v1 || !slices.Equal(disabledIDs, []string{"vendor.gate"}) {
		t.Fatalf("expected disable callback and version bump: v=%d disabled=%v", rt.CatalogVersion(), disabledIDs)
	}
	_, err = rt.InvokeCapability(ctx, "vendor.gate", pluginapi.CapSettingsRead, "get", "", json.RawMessage(`{"key":"mode"}`))
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("disabled plugin InvokeCapability must fail with permission_denied, got %v", err)
	}
	optRT := NewWithOptions(t.TempDir(), nil, func(string) bool { return false })
	defer optRT.Close(ctx)
	if optRT == nil || optRT.Host() == nil {
		t.Fatal("NewWithOptions returned nil runtime or host")
	}
}
