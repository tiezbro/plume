// builtin_test.go 验证内置插件总装初始化、热启停双向同步 Agent 注册表与偏好持久化、外部目录合并及 Hook 异步转发与竞态安全。
package builtin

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

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	prefstore "plume/internal/infra/storage/prefs"
	pluginhost "plume/internal/plugin/host"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/tokens/theme"
)

type stubTool struct {
	name string
}

func (t stubTool) Definition() llm.ToolDefinition { return llm.ToolDefinition{Name: t.name} }
func (t stubTool) ReadOnly() bool                 { return true }
func (t stubTool) Execute(_ context.Context, _ *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{Content: t.name}
}

type testBuiltinPlugin struct {
	manifest      stateplugins.BuiltinManifest
	priority      int
	tools         []agent.Tool
	hooks         []agent.Hook
	blockedSessID string
	onActivate    func(ctx stateplugins.HostContext)
	onDeactivate  func(id string)

	mu        sync.Mutex
	events    []stateplugins.SessionEvent
	activates atomic.Int32
}

func (p *testBuiltinPlugin) Manifest() stateplugins.BuiltinManifest { return p.manifest }
func (p *testBuiltinPlugin) Priority() int                          { return p.priority }

func (p *testBuiltinPlugin) Activate(ctx stateplugins.HostContext) error {
	p.activates.Add(1)
	if p.onActivate != nil {
		p.onActivate(ctx)
	}
	return nil
}

func (p *testBuiltinPlugin) Deactivate(_ context.Context) error {
	if p.onDeactivate != nil {
		p.onDeactivate(p.manifest.ID)
	}
	return nil
}

func (p *testBuiltinPlugin) AgentTools() []agent.Tool { return p.tools }
func (p *testBuiltinPlugin) AgentHooks() []agent.Hook { return p.hooks }
func (p *testBuiltinPlugin) AllowToolForSession(sessionID, _ string) bool {
	return p.blockedSessID == "" || sessionID != p.blockedSessID
}

func (p *testBuiltinPlugin) OnSessionEvent(ev stateplugins.SessionEvent) {
	p.mu.Lock()
	p.events = append(p.events, ev)
	p.mu.Unlock()
}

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
		pid:     int(300000 + l.nextPID.Add(1)),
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

func newTestApp(t *testing.T) (*state.App, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := session.Open(context.Background(), filepath.Join(dir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	reg := agent.NewRegistry()
	ag := agent.NewKernel(store, reg)
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dir, Store: store})
	rt.Agent = ag
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	return &state.App{
		RT:      rt,
		DataDir: dir,
	}, dir
}

func writeSignedExternalManifest(t *testing.T, pluginsDir, id, displayName string, priv ed25519.PrivateKey) {
	t.Helper()
	target := pluginhost.CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	dir := filepath.Join(pluginsDir, id)
	fullArt := filepath.Join(dir, filepath.FromSlash(artPath))
	if err := os.MkdirAll(filepath.Dir(fullArt), 0o700); err != nil {
		t.Fatal(err)
	}
	binBytes := []byte("stub-" + id)
	sum := sha256.Sum256(binBytes)
	if err := os.WriteFile(fullArt, binBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{
  "manifestVersion": 2,
  "id": "` + id + `",
  "version": "1.0.0",
  "displayName": "` + displayName + `",
  "api": {"major": 2, "minMinor": 0, "maxMinor": 0},
  "runtime": "native-bin",
  "activation": {"mode": "onDemand"},
  "artifacts": {
    "` + target + `": {
      "path": "` + artPath + `",
      "sha256": "` + hex.EncodeToString(sum[:]) + `"
    }
  },
  "tools": [
    {
      "name": "ext_ping",
      "title": "Ping",
      "description": "ping",
      "timeoutMs": 5000,
      "inputSchema": {"type": "object", "properties": {}, "required": [], "additionalProperties": false}
    }
  ],
  "events": ["session.opened", "session.closed", "turn.finished"],
  "interceptors": [],
  "capabilities": []
}`)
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

func TestInitHotToggleSyncsAgentPrefsAndShutdownOrder(t *testing.T) {
	a, dir := newTestApp(t)
	// 预先在偏好里停用 plume.second，验证 Init 加载偏好后不激活它且其工具在 agent.Registry 不可见。
	a.Prefs.SetPluginEnabled("plume.second", false)

	var openedSessions []string
	bh := &Host{
		SessionOps: SessionOps{
			OpenSession: func(id string) { openedSessions = append(openedSessions, id) },
		},
	}

	var deactOrder []string
	var deactMu sync.Mutex
	recordDeact := func(id string) {
		deactMu.Lock()
		deactOrder = append(deactOrder, id)
		deactMu.Unlock()
	}

	var firstCtx stateplugins.HostContext
	pFirst := &testBuiltinPlugin{
		manifest: stateplugins.BuiltinManifest{
			ID:             "plume.first",
			Version:        "1.0.0",
			Name:           func(locales.Messages) string { return "First" },
			Category:       stateplugins.CategoryWorkspace,
			DefaultEnabled: true,
			CanDisable:     true,
		},
		priority:      1,
		tools:         []agent.Tool{stubTool{name: "first_tool"}},
		hooks:         []agent.Hook{{Name: "first_hook"}},
		blockedSessID: "child-blocked",
		onActivate: func(ctx stateplugins.HostContext) {
			firstCtx = ctx
			ctx.RegisterAgentHook(agent.Hook{Name: "first_hook"}) // 具名钩子去重
		},
		onDeactivate: recordDeact,
	}
	pSecond := &testBuiltinPlugin{
		manifest: stateplugins.BuiltinManifest{
			ID:             "plume.second",
			Version:        "1.0.0",
			Name:           func(locales.Messages) string { return "Second" },
			Category:       stateplugins.CategoryWorkflow,
			DefaultEnabled: true,
			CanDisable:     true,
		},
		priority:     2,
		tools:        []agent.Tool{stubTool{name: "second_tool"}},
		onDeactivate: recordDeact,
	}

	if err := InitWithPlugins(a, nil, bh, pSecond, pFirst); err != nil {
		t.Fatalf("InitWithPlugins failed: %v", err)
	}

	reg := a.RT.Ext.Plugins
	agentReg := a.RT.Agent.Registry()
	if !reg.IsEnabled("plume.first") || reg.IsEnabled("plume.second") {
		t.Fatalf("unexpected initial states: first=%v second=%v", reg.IsEnabled("plume.first"), reg.IsEnabled("plume.second"))
	}
	if !agentReg.IsPluginEnabled("plume.first") || agentReg.IsPluginEnabled("plume.second") {
		t.Fatalf("agent.Registry initial states mismatch: first=%v second=%v",
			agentReg.IsPluginEnabled("plume.first"), agentReg.IsPluginEnabled("plume.second"))
	}
	if _, ok := agentReg.LookupFor("top-1", "first_tool", reg.SessionToolFilter()); !ok {
		t.Fatal("expected first_tool visible for top-1")
	}
	if _, ok := agentReg.LookupFor("child-blocked", "first_tool", reg.SessionToolFilter()); ok {
		t.Fatal("expected first_tool filtered out for child-blocked")
	}
	if _, ok := agentReg.LookupFor("top-1", "second_tool", reg.SessionToolFilter()); ok {
		t.Fatal("expected disabled second_tool hidden initially")
	}

	// 验证 HostContext 能力：DataDir、Prefs Save/Load、Toast、OpenSession、Subscribe。
	hc, ok := firstCtx.(*HostContext)
	if !ok || hc.DataDir() != dir || hc.Store() != a.RT.Data.Store || hc.AgentRegistry() != agentReg {
		t.Fatalf("HostContext metadata mismatch: hc=%+v", hc)
	}
	type cfg struct {
		Ratio float64 `json:"ratio"`
	}
	if err := hc.Prefs().Save(cfg{Ratio: 0.65}); err != nil {
		t.Fatalf("Prefs.Save failed: %v", err)
	}
	var loaded cfg
	if err := hc.Prefs().Load(&loaded); err != nil || loaded.Ratio != 0.65 {
		t.Fatalf("Prefs.Load mismatch: loaded=%+v err=%v", loaded, err)
	}
	hc.NotifyToast("hello plugin", false)
	if len(a.PendingToasts) != 1 || a.PendingToasts[0].Title != "hello plugin" {
		t.Fatalf("expected toast queued, got %+v", a.PendingToasts)
	}
	hc.OpenSession("sess-open-1", stateplugins.OpenSessionOptions{})
	if !slices.Equal(openedSessions, []string{"sess-open-1"}) {
		t.Fatalf("expected OpenSession dispatched, got %v", openedSessions)
	}

	// 热停用 plume.first 并热启用 plume.second，校验 agent.Registry 与 Prefs 同步落盘。
	if err := SetPluginEnabled(a, bh, "plume.first", false); err != nil {
		t.Fatalf("disable first failed: %v", err)
	}
	if agentReg.IsPluginEnabled("plume.first") || a.Prefs.PluginEnabled("plume.first", true) {
		t.Fatal("disabling first must update agent.Registry and Prefs")
	}
	if err := a.AgentRuntime.PluginToggleFn("plume.second", true); err != nil {
		t.Fatalf("enable second via PluginToggleFn failed: %v", err)
	}
	if !agentReg.IsPluginEnabled("plume.second") || !a.Prefs.PluginEnabled("plume.second", false) {
		t.Fatal("enabling second must update agent.Registry and Prefs")
	}
	if _, ok := agentReg.LookupFor("top-1", "second_tool", reg.SessionToolFilter()); !ok {
		t.Fatal("second_tool should become visible immediately after hot enable")
	}
	if err := SetPluginEnabled(a, bh, "plume.first", true); err != nil {
		t.Fatalf("re-enable first failed: %v", err)
	}

	// 验证落盘到 preferences.json。
	a.RT.Data.PrefsWriter.Close()
	rawPrefs, err := os.ReadFile(prefstore.Path(dir))
	if err != nil {
		t.Fatalf("read persisted preferences failed: %v", err)
	}
	if !strings.Contains(string(rawPrefs), `"plume.second"`) || !strings.Contains(string(rawPrefs), `"ratio": 0.65`) {
		t.Fatalf("persisted preferences missing expected plugin fields: %s", string(rawPrefs))
	}

	// 验证 Shutdown 按注册逆序停用（plume.second 在 plume.first 之前）。
	deactOrder = nil
	if err := Shutdown(context.Background(), a); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if !slices.Equal(deactOrder, []string{"plume.second", "plume.first"}) {
		t.Fatalf("expected reverse shutdown order [plume.second plume.first], got %v", deactOrder)
	}
}

func TestAttachExternalRuntimeMergesCatalogAndForwardsHooks(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a, dir := newTestApp(t)
	writeSignedExternalManifest(t, filepath.Join(dir, "plugins"), "vendor.signed", "Signed Ext", priv)

	rt := pluginruntime.NewWithConfig(pluginhost.Config{
		DataDir:  dir,
		Launcher: pluginhost.DenySandboxLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer rt.Close(context.Background())

	if _, err := rt.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("external refresh failed: %v", err)
	}

	pBuiltin := &testBuiltinPlugin{
		manifest: stateplugins.BuiltinManifest{
			ID:             "plume.builtin-demo",
			Version:        "1.0.0",
			Name:           func(locales.Messages) string { return "Builtin Demo" },
			Category:       stateplugins.CategoryWorkspace,
			DefaultEnabled: true,
			CanDisable:     true,
		},
	}
	if err := InitWithPlugins(a, rt, nil, pBuiltin); err != nil {
		t.Fatalf("InitWithPlugins failed: %v", err)
	}
	defer Shutdown(context.Background(), a)

	// 1. 验证 Catalog 合并内置与外部条目，且外部条目带 unavailable + isolation_unavailable。
	cat := a.RT.Ext.Plugins.Catalog(locales.In("zh-Hans"))
	if len(cat) != 2 {
		t.Fatalf("expected 2 merged catalog entries (1 builtin + 1 external), got %+v", cat)
	}
	if cat[0].Source != stateplugins.SourceBuiltin || cat[0].ID != "plume.builtin-demo" {
		t.Fatalf("unexpected builtin entry: %+v", cat[0])
	}
	if cat[1].Source != stateplugins.SourceExternal || cat[1].ID != "vendor.signed" ||
		cat[1].Status != stateplugins.StatusUnavailable || !strings.Contains(cat[1].Reason, "isolation_unavailable") {
		t.Fatalf("unexpected external entry: %+v", cat[1])
	}

	// 2. 接入受控隔离启动器并唤醒外部插件至 Ready，验证 PublishEvent 将 session.opened / session.closed / turn.finished 转发至外部进程。
	launcher := &hookCaptureLauncher{ch: make(chan pluginapi.HookEvent, 8)}
	hookRT := pluginruntime.NewWithConfig(pluginhost.Config{
		DataDir:  dir,
		Launcher: launcher,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer hookRT.Close(context.Background())
	if _, err := hookRT.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("hook runtime refresh failed: %v", err)
	}
	if _, err := hookRT.Host().Call(context.Background(), "vendor.signed/ext_ping", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("wake external hook plugin failed: %v", err)
	}
	AttachExternalRuntime(a.RT.Ext.Plugins, hookRT)

	PublishEvent(a, stateplugins.SessionEvent{Kind: stateplugins.EventPaneFocusChanged, SessionID: "s-ignore"})
	PublishEvent(a, stateplugins.SessionEvent{
		Kind:      stateplugins.EventSessionOpened,
		SessionID: "s-1",
		Metadata:  map[string]string{"eventId": "ev-1"},
	})
	PublishEvent(a, stateplugins.SessionEvent{
		Kind:      stateplugins.EventSessionClosed,
		SessionID: "s-1",
		Metadata:  map[string]string{"eventId": "ev-2"},
	})
	PublishEvent(a, stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: "s-1",
		TurnID:    "t-9",
		Outcome:   "cancelled",
		Metadata:  map[string]string{"eventId": "ev-3"},
	})

	waitHook := func() pluginapi.HookEvent {
		t.Helper()
		select {
		case ev := <-launcher.ch:
			return ev
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for forwarded external hook")
			return pluginapi.HookEvent{}
		}
	}

	ev1 := waitHook()
	ev2 := waitHook()
	ev3 := waitHook()
	if ev1.Name != pluginapi.EventSessionOpened || ev1.SessionID != "s-1" || ev1.EventID != "ev-1" {
		t.Fatalf("unexpected opened hook: %+v", ev1)
	}
	if ev2.Name != pluginapi.EventSessionClosed || ev2.SessionID != "s-1" || ev2.EventID != "ev-2" {
		t.Fatalf("unexpected closed hook: %+v", ev2)
	}
	if ev3.Name != pluginapi.EventTurnFinished || ev3.SessionID != "s-1" || ev3.TurnID != "t-9" || ev3.Outcome != pluginapi.OutcomeCancelled {
		t.Fatalf("unexpected turn finished hook: %+v", ev3)
	}
}

func TestBuiltinConcurrentRaceSafety(t *testing.T) {
	a, _ := newTestApp(t)
	rt := pluginruntime.New(t.TempDir(), nil)
	defer rt.Close(context.Background())

	p := &testBuiltinPlugin{
		manifest: stateplugins.BuiltinManifest{
			ID:             "plume.race-target",
			Version:        "1.0.0",
			Name:           func(locales.Messages) string { return "Race Target" },
			DefaultEnabled: true,
			CanDisable:     true,
		},
		tools: []agent.Tool{stubTool{name: "race_tool"}},
	}
	if err := InitWithPlugins(a, rt, nil, p); err != nil {
		t.Fatal(err)
	}
	defer Shutdown(context.Background(), a)

	hc := NewHostContext(a, nil, a.RT.Ext.Plugins, p.manifest.ID)
	// 主线程串行改写插件启停与偏好，同时后台多协程并发读取 Catalog / 订阅 / 广播事件，验证零锁无竞态。
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				_ = a.RT.Ext.Plugins.Catalog(locales.Messages{})
				unsub := hc.Subscribe(func(stateplugins.SessionEvent) {})
				PublishTurnStarted(a.RT, "sess-race", "", "")
				unsub()
			}
		}()
	}
	for i := 0; i < 30; i++ {
		_ = SetPluginEnabled(a, nil, p.manifest.ID, i%2 == 0)
		_ = hc.Prefs().Save(map[string]int{"n": i})
		var dst map[string]int
		_ = hc.Prefs().Load(&dst)
	}
	wg.Wait()
}

func TestInitRegistersDefaultBuiltinPluginsWithoutSplitView(t *testing.T) {
	a, _ := newTestApp(t)
	if err := Init(a, nil, nil); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer Shutdown(context.Background(), a)

	reg := a.RT.Ext.Plugins
	if reg == nil {
		t.Fatal("expected plugin registry initialized")
	}
	if _, exists := reg.Plugin("plume.split-view"); exists {
		t.Fatal("plume.split-view has been promoted to built-in desktop/stage and must not register as a plugin")
	}
	if _, exists := reg.Plugin("plume.native-ui"); exists {
		t.Fatal("plume.native-ui has been promoted to built-in core/agent and must not register as a plugin")
	}
	if _, exists := reg.Plugin("plume.usage"); exists {
		t.Fatal("plume.usage has been migrated to a pure contract plugin and must not register as a legacy BuiltinPlugin")
	}
	if _, exists := reg.Plugin("plume.session-status-cards"); exists {
		t.Fatal("plume.session-status-cards has been migrated to a pure contract plugin and must not register as a legacy BuiltinPlugin")
	}

	// 验证默认注册的全部 12 个旧式 Go 内置插件均已激活就绪（plume.usage 与 plume.session-status-cards 已迁入纯契约插件运行时）。
	wantIDs := []string{
		"plume.subagents",
		"plume.side-chat",
		"plume.spawn-session",
		"plume.sessions",
		"plume.review",
		"plume.scheduled",
		"plume.worktree",
		"plume.pull-requests",
		"plume.ssh",
		"plume.browser",
		"plume.preview",
		"plume.image",
	}
	noSettingsIDs := map[string]bool{
		"plume.preview": true,
		"plume.image":   true,
	}
	// 挂载到「设置 › 常规」行为分组而非插件独立设置页的内置插件。
	generalSettingsIDs := map[string]bool{
		"plume.spawn-session": true,
	}
	if got := len(reg.Catalog(locales.In("zh-Hans"))); got != len(wantIDs) {
		t.Fatalf("expected %d default builtin plugins in catalog, got %d", len(wantIDs), got)
	}
	for _, id := range wantIDs {
		if !reg.IsEnabled(id) {
			t.Fatalf("expected default builtin plugin %q enabled after Init", id)
		}
		switch {
		case generalSettingsIDs[id]:
			if reg.SettingsContributorFor(id) != nil {
				t.Fatalf("expected general-settings builtin plugin %q not to implement SettingsContributor", id)
			}
			p, ok := reg.Plugin(id)
			if !ok {
				t.Fatalf("expected default builtin plugin %q registered", id)
			}
			if _, ok := p.(stateplugins.GeneralSettingsContributor); !ok {
				t.Fatalf("expected default builtin plugin %q to implement GeneralSettingsContributor", id)
			}
		case !noSettingsIDs[id]:
			if reg.SettingsContributorFor(id) == nil {
				t.Fatalf("expected default builtin plugin %q to implement SettingsContributor", id)
			}
		}
	}
	if got := len(reg.GeneralSettingsContributors()); got < len(generalSettingsIDs) {
		t.Fatalf("expected at least %d GeneralSettingsContributors, got %d", len(generalSettingsIDs), got)
	}
	// plume.browser 不可卸载，但支持用户热停用并热恢复（CanDisable: true）。
	if err := SetPluginEnabled(a, nil, "plume.browser", false); err != nil {
		t.Fatalf("disable plume.browser failed: %v", err)
	}
	if reg.IsEnabled("plume.browser") {
		t.Fatal("expected plume.browser disabled")
	}
	if err := SetPluginEnabled(a, nil, "plume.browser", true); err != nil {
		t.Fatalf("re-enable plume.browser failed: %v", err)
	}
	if !reg.IsEnabled("plume.browser") {
		t.Fatal("expected plume.browser re-enabled")
	}
	// plume.preview 可热停用并重新启用。
	if err := SetPluginEnabled(a, nil, "plume.preview", false); err != nil {
		t.Fatalf("disable plume.preview failed: %v", err)
	}
	if reg.IsEnabled("plume.preview") {
		t.Fatal("expected plume.preview disabled")
	}
	if err := SetPluginEnabled(a, nil, "plume.preview", true); err != nil {
		t.Fatalf("re-enable plume.preview failed: %v", err)
	}
	if _, ok := reg.Plugin("plume.worktree"); !ok || !reg.IsEnabled("plume.worktree") {
		t.Fatal("expected plume.worktree registered and enabled after Init")
	}
	if _, _, _, ok := SessionWorktreeMark(a, "nonexistent"); ok {
		t.Fatal("expected SessionWorktreeMark false for nonexistent session")
	}
	if cwd, err := PrepareSessionWorktreeBeforeSend(a, t.Context(), "", "", ""); err != nil || cwd != "" {
		t.Fatalf("expected empty PrepareSessionWorktreeBeforeSend no-op, got cwd=%q err=%v", cwd, err)
	}
	if len(reg.RailPageContributors()) != 4 {
		t.Fatalf("expected 4 RailPageContributors (plume.scheduled + plume.pull-requests + plume.ssh + plume.image), got %d", len(reg.RailPageContributors()))
	}
	if reg.ActiveWelcomeLineContributor() != nil {
		t.Fatal("expected nil ActiveWelcomeLineContributor when no external welcome_line plugin is enabled")
	}
}

func TestDefaultBuiltinPluginsPreserveNilHostCallbacks(t *testing.T) {
	a, _ := newTestApp(t)
	a.CurrentID = "top-1"
	a.Sessions = []session.Summary{{ID: "top-1", CWD: a.DataDir}}
	a.Views = map[string]*state.SessionView{"top-1": {Id: "top-1"}}

	var submitted []string
	bh := &Host{
		TurnOps: TurnOps{
			SubmitComposer: func(raw string, _ bool, _ func(string)) {
				submitted = append(submitted, raw)
			},
		},
	}
	if err := Init(a, nil, bh); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = Shutdown(context.Background(), a) })

	if !a.RT.Ext.Plugins.ExecuteSlashCommand("top-1", "review", "") {
		t.Fatal("expected /review slash command consumed")
	}
	if len(submitted) != 1 || !strings.Contains(submitted[0], "review") {
		t.Fatalf("SendMessageToViewWithDelivery 为 nil 时，/review 应回退调用 SubmitComposer，got=%v", submitted)
	}
}

type facadeSlotStub struct {
	openFn func(rawURL, sessionID string, forceExternal bool) (bool, error)
	noteFn func(sessionID string) (stateplugins.SessionDeleteNote, bool)
	chipFn func(p theme.Palette, sessionID string)
}

func (s *facadeSlotStub) OpenLink(rawURL, sessionID string, forceExternal bool) (bool, error) {
	if s.openFn != nil {
		return s.openFn(rawURL, sessionID, forceExternal)
	}
	return false, nil
}

func (s *facadeSlotStub) SessionDeleteNote(sessionID string) (stateplugins.SessionDeleteNote, bool) {
	if s.noteFn != nil {
		return s.noteFn(sessionID)
	}
	return stateplugins.SessionDeleteNote{}, false
}

func (s *facadeSlotStub) BuildComposerChips(sessionID string) {
	if s.chipFn != nil {
		s.chipFn(theme.Peek(), sessionID)
	}
}

type facadeSlotBuiltinPlugin struct {
	testBuiltinPlugin
	facadeSlotStub
}

func TestOpenURLDynamicSlotRoutingAndBrowserFallback(t *testing.T) {
	a, _ := newTestApp(t)
	var browserExternal []string
	var fallbackCalls []string
	bh := &Host{
		ExtensionOps: ExtensionOps{
			OpenExternal: func(rawURL, _ string, _ bool) error {
				browserExternal = append(browserExternal, rawURL)
				return nil
			},
		},
	}
	if err := Init(a, nil, bh); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = Shutdown(context.Background(), a) })

	if len(a.RT.Ext.Plugins.LinkOpeners()) == 0 {
		t.Fatal("expected plume.browser registered in LinkOpeners slot")
	}
	if len(a.RT.Ext.Plugins.DeleteNoteContributors()) == 0 || len(a.RT.Ext.Plugins.ComposerChipContributors()) == 0 {
		t.Fatal("expected plume.worktree registered in DeleteNoteContributors and ComposerChipContributors slots")
	}

	var extEnabled atomic.Bool
	extEnabled.Store(true)
	var extOpened []string
	unreg := a.RT.Ext.Plugins.RegisterExternalContributor(stateplugins.ExternalContributor{
		ID:       "vendor.custom-opener",
		Priority: 10,
		Enabled:  extEnabled.Load,
		Contributor: &facadeSlotStub{
			openFn: func(rawURL, _ string, _ bool) (bool, error) {
				if strings.Contains(rawURL, "custom.local") {
					extOpened = append(extOpened, rawURL)
					return true, nil
				}
				return false, nil
			},
		},
	})
	defer unreg()

	fallback := func(rawURL, _ string, _ bool) error {
		fallbackCalls = append(fallbackCalls, rawURL)
		return nil
	}

	// 1. 高优先级外部 LinkOpenerContributor 抢先接管匹配链接，不触发 plume.browser 或 fallback。
	if err := OpenURL(a, "https://custom.local/a", "s1", true, fallback); err != nil {
		t.Fatalf("OpenURL intercepted failed: %v", err)
	}
	if !slices.Equal(extOpened, []string{"https://custom.local/a"}) || len(browserExternal) != 0 || len(fallbackCalls) != 0 {
		t.Fatalf("unexpected routing on intercepted url: ext=%v browser=%v fallback=%v", extOpened, browserExternal, fallbackCalls)
	}

	// 2. 高优先级外部贡献者返回 handled=false 时，回落至内置 plume.browser。
	if err := OpenURL(a, "https://example.com/pass", "s1", true, fallback); err != nil {
		t.Fatalf("OpenURL pass-through failed: %v", err)
	}
	if !slices.Equal(browserExternal, []string{"https://example.com/pass"}) || len(fallbackCalls) != 0 {
		t.Fatalf("expected fallback to plume.browser, got browser=%v fallback=%v", browserExternal, fallbackCalls)
	}

	// 3. 高优先级外部贡献者停用后，同类链接自动回落至 plume.browser。
	extEnabled.Store(false)
	if err := OpenURL(a, "https://custom.local/b", "s1", true, fallback); err != nil {
		t.Fatalf("OpenURL after external disable failed: %v", err)
	}
	if !slices.Equal(browserExternal, []string{"https://example.com/pass", "https://custom.local/b"}) || len(extOpened) != 1 {
		t.Fatalf("expected disabled external opener to fall back to plume.browser: ext=%v browser=%v", extOpened, browserExternal)
	}

	// 4. 验证自定义内置 LinkOpenerContributor 热停用与无活跃贡献者时回落至宿主 fallback。
	a2, _ := newTestApp(t)
	var trace []string
	pHigh := &facadeSlotBuiltinPlugin{
		testBuiltinPlugin: testBuiltinPlugin{
			manifest: stateplugins.BuiltinManifest{ID: "plume.opener-high", DefaultEnabled: true, CanDisable: true},
			priority: 10,
		},
		facadeSlotStub: facadeSlotStub{
			openFn: func(rawURL, _ string, _ bool) (bool, error) {
				trace = append(trace, "high:"+rawURL)
				return true, nil
			},
		},
	}
	pLow := &facadeSlotBuiltinPlugin{
		testBuiltinPlugin: testBuiltinPlugin{
			manifest: stateplugins.BuiltinManifest{ID: "plume.opener-low", DefaultEnabled: true, CanDisable: true},
			priority: 40,
		},
		facadeSlotStub: facadeSlotStub{
			openFn: func(rawURL, _ string, _ bool) (bool, error) {
				trace = append(trace, "low:"+rawURL)
				return true, nil
			},
		},
	}
	if err := InitWithPlugins(a2, nil, nil, pLow, pHigh); err != nil {
		t.Fatalf("InitWithPlugins failed: %v", err)
	}
	t.Cleanup(func() { _ = Shutdown(context.Background(), a2) })

	hostFallback := func(rawURL, _ string, _ bool) error {
		trace = append(trace, "fallback:"+rawURL)
		return nil
	}
	_ = OpenURL(a2, "https://a.test", "s1", false, hostFallback)
	if err := SetPluginEnabled(a2, nil, "plume.opener-high", false); err != nil {
		t.Fatal(err)
	}
	_ = OpenURL(a2, "https://b.test", "s1", false, hostFallback)
	if err := SetPluginEnabled(a2, nil, "plume.opener-low", false); err != nil {
		t.Fatal(err)
	}
	_ = OpenURL(a2, "https://c.test", "s1", false, hostFallback)

	wantTrace := []string{"high:https://a.test", "low:https://b.test", "fallback:https://c.test"}
	if !slices.Equal(trace, wantTrace) {
		t.Fatalf("hot-disable OpenURL trace = %v, want %v", trace, wantTrace)
	}
}

func TestCollectSessionDeleteNotesAggregatesMultipleContributors(t *testing.T) {
	a, _ := newTestApp(t)
	pBuiltin := &facadeSlotBuiltinPlugin{
		testBuiltinPlugin: testBuiltinPlugin{
			manifest: stateplugins.BuiltinManifest{ID: "plume.note-wt", DefaultEnabled: true, CanDisable: true},
			priority: 25,
		},
		facadeSlotStub: facadeSlotStub{
			noteFn: func(sessionID string) (stateplugins.SessionDeleteNote, bool) {
				if sessionID != "sess-del-1" {
					return stateplugins.SessionDeleteNote{}, false
				}
				return stateplugins.SessionDeleteNote{
					PluginID:    "plume.note-wt",
					Title:       "Worktree dirty",
					Detail:      "1 uncommitted file",
					Branch:      "feat/slot",
					Uncommitted: []string{"a.go"},
					Unmerged:    2,
				}, true
			},
		},
	}
	if err := InitWithPlugins(a, nil, nil, pBuiltin); err != nil {
		t.Fatalf("InitWithPlugins failed: %v", err)
	}
	t.Cleanup(func() { _ = Shutdown(context.Background(), a) })

	a.RT.Ext.Plugins.SetExternalContributors(
		stateplugins.ExternalContributor{
			ID:       "ext.disabled",
			Priority: 5,
			Enabled:  func() bool { return false },
			Contributor: &facadeSlotStub{
				noteFn: func(string) (stateplugins.SessionDeleteNote, bool) {
					return stateplugins.SessionDeleteNote{PluginID: "ext.disabled", Title: "ignored"}, true
				},
			},
		},
		stateplugins.ExternalContributor{
			ID:       "ext.high",
			Priority: 10,
			Contributor: &facadeSlotStub{
				noteFn: func(string) (stateplugins.SessionDeleteNote, bool) {
					return stateplugins.SessionDeleteNote{
						PluginID: "ext.high",
						Title:    "External lock",
						Detail:   "sync pending",
					}, true
				},
			},
		},
		stateplugins.ExternalContributor{
			ID:       "ext.empty",
			Priority: 15,
			Contributor: &facadeSlotStub{
				noteFn: func(string) (stateplugins.SessionDeleteNote, bool) {
					return stateplugins.SessionDeleteNote{}, false
				},
			},
		},
		stateplugins.ExternalContributor{
			ID:       "ext.vcs",
			Priority: 30,
			Contributor: &facadeSlotStub{
				noteFn: func(string) (stateplugins.SessionDeleteNote, bool) {
					return stateplugins.SessionDeleteNote{
						PluginID:    "ext.vcs",
						Title:       "Ext VCS",
						Branch:      "feat/ext",
						Uncommitted: []string{"b.go"},
						Unmerged:    1,
					}, true
				},
			},
		},
	)

	notes := CollectSessionDeleteNotes(a, "sess-del-1")
	gotIDs := make([]string, len(notes))
	for i, n := range notes {
		gotIDs[i] = n.PluginID
	}
	wantIDs := []string{"ext.high", "plume.note-wt", "ext.vcs"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("CollectSessionDeleteNotes IDs = %v, want %v", gotIDs, wantIDs)
	}

	files, unmerged, branch, ok := WorktreeDeleteWarning(a, "sess-del-1")
	if !ok || branch != "feat/slot" || unmerged != 3 || !slices.Equal(files, []string{"a.go", "b.go"}) {
		t.Fatalf("WorktreeDeleteWarning compat mismatch: ok=%v branch=%q unmerged=%d files=%v", ok, branch, unmerged, files)
	}

	// 仅剩非分支型外部提示时，WorktreeDeleteWarning 仍返回兼容告警。
	if err := SetPluginEnabled(a, nil, "plume.note-wt", false); err != nil {
		t.Fatal(err)
	}
	a.RT.Ext.Plugins.SetExternalContributors(stateplugins.ExternalContributor{
		ID:       "ext.high",
		Priority: 10,
		Contributor: &facadeSlotStub{
			noteFn: func(string) (stateplugins.SessionDeleteNote, bool) {
				return stateplugins.SessionDeleteNote{PluginID: "ext.high", Title: "External lock", Detail: "sync pending"}, true
			},
		},
	})
	files, unmerged, branch, ok = WorktreeDeleteWarning(a, "sess-del-1")
	if !ok || branch != "External lock" || unmerged != 0 || !slices.Equal(files, []string{"sync pending"}) {
		t.Fatalf("non-branch external note compat mismatch: ok=%v branch=%q unmerged=%d files=%v", ok, branch, unmerged, files)
	}

	a.RT.Ext.Plugins.SetExternalContributors()
	if _, _, _, ok := WorktreeDeleteWarning(a, "sess-del-1"); ok {
		t.Fatal("expected WorktreeDeleteWarning false when no contributors remain")
	}
}

func TestBuildComposerChipsRendersAllActiveContributors(t *testing.T) {
	a, _ := newTestApp(t)
	var rendered []string

	pBuiltin := &facadeSlotBuiltinPlugin{
		testBuiltinPlugin: testBuiltinPlugin{
			manifest: stateplugins.BuiltinManifest{ID: "plume.chip-main", DefaultEnabled: true, CanDisable: true},
			priority: 25,
		},
		facadeSlotStub: facadeSlotStub{
			chipFn: func(_ theme.Palette, sid string) {
				rendered = append(rendered, "plume.chip-main:"+sid)
			},
		},
	}
	if err := InitWithPlugins(a, nil, nil, pBuiltin); err != nil {
		t.Fatalf("InitWithPlugins failed: %v", err)
	}
	t.Cleanup(func() { _ = Shutdown(context.Background(), a) })

	a.RT.Ext.Plugins.SetExternalContributors(
		stateplugins.ExternalContributor{
			ID:       "ext.chip-off",
			Priority: 5,
			Enabled:  func() bool { return false },
			Contributor: &facadeSlotStub{
				chipFn: func(_ theme.Palette, sid string) {
					rendered = append(rendered, "ext.chip-off:"+sid)
				},
			},
		},
		stateplugins.ExternalContributor{
			ID:       "ext.chip-first",
			Priority: 10,
			Contributor: &facadeSlotStub{
				chipFn: func(_ theme.Palette, sid string) {
					rendered = append(rendered, "ext.chip-first:"+sid)
				},
			},
		},
		stateplugins.ExternalContributor{
			ID:       "ext.chip-last",
			Priority: 40,
			Contributor: &facadeSlotStub{
				chipFn: func(_ theme.Palette, sid string) {
					rendered = append(rendered, "ext.chip-last:"+sid)
				},
			},
		},
	)

	BuildComposerChips(a, "sess-42")
	want := []string{"ext.chip-first:sess-42", "plume.chip-main:sess-42", "ext.chip-last:sess-42"}
	if !slices.Equal(rendered, want) {
		t.Fatalf("BuildComposerChips rendered = %v, want %v", rendered, want)
	}

	rendered = nil
	BuildWorktreeComposerBar(a, "sess-99")
	wantCompat := []string{"ext.chip-first:sess-99", "plume.chip-main:sess-99", "ext.chip-last:sess-99"}
	if !slices.Equal(rendered, wantCompat) {
		t.Fatalf("BuildWorktreeComposerBar rendered = %v, want %v", rendered, wantCompat)
	}

	if err := SetPluginEnabled(a, nil, "plume.chip-main", false); err != nil {
		t.Fatal(err)
	}
	rendered = nil
	BuildComposerChips(a, "sess-7")
	wantAfterDisable := []string{"ext.chip-first:sess-7", "ext.chip-last:sess-7"}
	if !slices.Equal(rendered, wantAfterDisable) {
		t.Fatalf("BuildComposerChips after disable = %v, want %v", rendered, wantAfterDisable)
	}
}

func TestExternalPluginToggleSkipsResourceClearAndPreservesAgentRegistry(t *testing.T) {
	a, _ := newTestApp(t)
	var cleared []string
	h := &Host{
		ExtensionOps: ExtensionOps{
			ClearPluginServiceResources: func(pluginID string) {
				cleared = append(cleared, pluginID)
			},
		},
	}
	pSide := &testBuiltinPlugin{
		manifest: stateplugins.BuiltinManifest{
			ID:             "plume.side-toggle",
			Version:        "1.0.0",
			Name:           func(locales.Messages) string { return "Side Toggle" },
			Category:       stateplugins.CategoryWorkspace,
			DefaultEnabled: true,
			CanDisable:     true,
		},
		tools: []agent.Tool{stubTool{name: "side_toggle_tool"}},
	}
	if err := InitWithPlugins(a, nil, h, pSide); err != nil {
		t.Fatalf("InitWithPlugins failed: %v", err)
	}
	t.Cleanup(func() { _ = Shutdown(context.Background(), a) })

	reg := a.RT.Ext.Plugins
	agentReg := a.RT.Agent.Registry()

	// 外部插件启用前，模拟 pluginruntime 在 agent.Registry 维护的真实就绪态为 false。
	agentReg.SetPluginEnabled("ext.demo", false)

	var toggled []string
	reentered := false
	reg.SetExternalToggle(func(id string, enabled bool) error {
		// externalToggle 执行期间不得持有 opMu：可安全重入只读查询与同表其他操作。
		_ = reg.IsEnabled(id)
		_ = reg.Catalog(locales.Messages{})
		if !reentered {
			reentered = true
			if err := reg.SetEnabled("plume.side-toggle", false, nil); err != nil {
				return err
			}
		}
		state := "off"
		if enabled {
			state = "on"
		}
		toggled = append(toggled, id+":"+state)
		return nil
	})

	if err := SetPluginEnabled(a, h, "ext.demo", true); err != nil {
		t.Fatalf("enable external plugin failed: %v", err)
	}
	if slices.Contains(cleared, "ext.demo") {
		t.Fatalf("enabling external plugin must not call ClearPluginServiceResources, got %v", cleared)
	}
	if !reentered || reg.IsEnabled("plume.side-toggle") {
		t.Fatal("expected reentrant toggle inside externalToggle to succeed without deadlock")
	}
	if agentReg.IsPluginEnabled("ext.demo") {
		t.Fatal("attachStateSync must not overwrite external plugin enabled state in agent.Registry")
	}
	if !a.Prefs.PluginEnabled("ext.demo", false) {
		t.Fatal("attachStateSync must persist external plugin enabled state to a.Prefs")
	}

	// 模拟 pluginruntime 确认外部插件就绪后置为 true，随后经 SetPluginEnabled 停用外部插件：
	// attachStateSync 同样不得覆写 agent.Registry，也不得代清外部资源，但需更新 a.Prefs。
	agentReg.SetPluginEnabled("ext.demo", true)
	if err := SetPluginEnabled(a, h, "ext.demo", false); err != nil {
		t.Fatalf("disable external plugin failed: %v", err)
	}
	if slices.Contains(cleared, "ext.demo") {
		t.Fatalf("disabling external plugin must not call ClearPluginServiceResources, got %v", cleared)
	}
	if !agentReg.IsPluginEnabled("ext.demo") {
		t.Fatal("attachStateSync must not overwrite external plugin disabled state in agent.Registry")
	}
	if a.Prefs.PluginEnabled("ext.demo", true) {
		t.Fatal("attachStateSync must persist external plugin disabled state to a.Prefs")
	}
	if !slices.Equal(toggled, []string{"ext.demo:on", "ext.demo:off"}) {
		t.Fatalf("externalToggle trace = %v, want [ext.demo:on ext.demo:off]", toggled)
	}

	// 确认内置插件停用仍走宿主服务资源回收与 agent.Registry 同步。
	if err := SetPluginEnabled(a, h, "plume.side-toggle", true); err != nil {
		t.Fatalf("re-enable builtin plugin failed: %v", err)
	}
	if err := SetPluginEnabled(a, h, "plume.side-toggle", false); err != nil {
		t.Fatalf("disable builtin plugin failed: %v", err)
	}
	if !slices.Contains(cleared, "plume.side-toggle") {
		t.Fatalf("disabling builtin plugin must still call ClearPluginServiceResources, got %v", cleared)
	}
	if agentReg.IsPluginEnabled("plume.side-toggle") {
		t.Fatal("disabling builtin plugin must sync agent.Registry")
	}
}

// TestLegacyBuiltinPluginCountCeiling 冻结旧式 Go BuiltinPlugin 数量上限（只减不增），并验证纯契约内置插件经 pluginruntime 统一注册与热启停。
func TestLegacyBuiltinPluginCountCeiling(t *testing.T) {
	const maxLegacyBuiltinPlugins = 12
	a, _ := newTestApp(t)
	legacy := defaultBuiltinPlugins(a, nil)
	if len(legacy) > maxLegacyBuiltinPlugins {
		t.Fatalf("legacy BuiltinPlugin count regressed: got %d > ceiling %d", len(legacy), maxLegacyBuiltinPlugins)
	}
	for _, p := range legacy {
		id := p.Manifest().ID
		if id == "plume.usage" || id == "plume.session-status-cards" {
			t.Fatalf("migrated pure contract plugin %q must not reappear in defaultBuiltinPlugins", id)
		}
	}

	rt := pluginruntime.NewWithOptions(t.TempDir(), func(fn func()) {
		if fn != nil {
			fn()
		}
	}, func(id string) bool {
		return a.Prefs.PluginEnabled(id, true)
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
	})

	if err := Init(a, rt, nil); err != nil {
		t.Fatalf("Init with pluginruntime failed: %v", err)
	}
	defer Shutdown(context.Background(), a)

	cat := a.RT.Ext.Plugins.Catalog(locales.In("zh-Hans"))
	byID := make(map[string]stateplugins.PluginOverview, len(cat))
	for _, item := range cat {
		byID[item.ID] = item
	}
	for _, id := range []string{"plume.session-status-cards", "plume.usage"} {
		item, ok := byID[id]
		if !ok {
			t.Fatalf("pure contract builtin plugin %q missing from Catalog", id)
		}
		if item.Source != stateplugins.SourceBuiltin || item.Origin != "builtin" || item.Status != stateplugins.StatusEnabled {
			t.Fatalf("unexpected pure contract builtin catalog entry for %s: %+v", id, item)
		}
		if err := SetPluginEnabled(a, nil, id, false); err != nil {
			t.Fatalf("disable pure contract plugin %s failed: %v", id, err)
		}
		if a.Prefs.PluginEnabled(id, true) {
			t.Fatalf("disabling %s should persist false to prefs", id)
		}
		if err := SetPluginEnabled(a, nil, id, true); err != nil {
			t.Fatalf("re-enable pure contract plugin %s failed: %v", id, err)
		}
		if !a.Prefs.PluginEnabled(id, false) {
			t.Fatalf("re-enabling %s should persist true to prefs", id)
		}
	}
}
