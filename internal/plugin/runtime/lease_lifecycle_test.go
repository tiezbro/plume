// lease_lifecycle_test.go 验证 PluginLease 静态/动态生命周期分界与逆序撤销、重启换代防旧代际误伤、
// DesiredEnabled/Phase 故障态映射、以及 OriginBuiltin 契约插件经 InMemoryTransport 与 fs.FS 资产的端到端协调。
package pluginruntime

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/core/workspace/resources"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
)

type leaseTestChild struct {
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

func (c *leaseTestChild) PID() int              { return c.pid }
func (c *leaseTestChild) Stdin() io.WriteCloser { return c.stdinW }
func (c *leaseTestChild) Stdout() io.ReadCloser { return c.stdoutR }
func (c *leaseTestChild) Stderr() io.ReadCloser { return c.stderrR }
func (c *leaseTestChild) Wait() error {
	<-c.doneCh
	return nil
}
func (c *leaseTestChild) Kill() error {
	c.stopOnce.Do(func() {
		_ = c.stdinR.Close()
		_ = c.stdoutW.Close()
		_ = c.stderrW.Close()
	})
	return nil
}

func (c *leaseTestChild) writeFrame(env pluginapi.Envelope) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return pluginapi.WriteFrame(c.stdoutW, env)
}

type leasePipeLauncher struct {
	nextPID atomic.Int32
	mu      sync.Mutex
	failErr error
	onCall  func(ch *leaseTestChild, req pluginapi.ToolCall) (pluginapi.ToolResult, error)
}

func (l *leasePipeLauncher) Available() bool { return true }

func (l *leasePipeLauncher) Launch(_ context.Context, img pluginhost.VerifiedImage, _ pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	l.mu.Lock()
	ferr := l.failErr
	onCall := l.onCall
	l.mu.Unlock()
	if ferr != nil {
		return nil, ferr
	}
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	ch := &leaseTestChild{
		pluginID: img.PluginID,
		pid:      int(400000 + l.nextPID.Add(1)),
		stdinR:   stdinR,
		stdinW:   stdinW,
		stdoutR:  stdoutR,
		stdoutW:  stdoutW,
		stderrR:  stderrR,
		stderrW:  stderrW,
		doneCh:   make(chan struct{}),
	}
	go serveLeaseStream(ch.stdinR, ch.writeFrame, func() {
		_ = ch.stdinR.Close()
		_ = ch.stdoutW.Close()
		_ = ch.stderrW.Close()
		close(ch.doneCh)
	}, func(req pluginapi.ToolCall) (pluginapi.ToolResult, error) {
		if onCall != nil {
			return onCall(ch, req)
		}
		return pluginapi.ToolResult{Content: "ok:" + req.Tool, Output: json.RawMessage(`{"ok":true}`)}, nil
	})
	return ch, nil
}

func serveLeaseStream(
	in io.Reader,
	writeFrame func(pluginapi.Envelope) error,
	onExit func(),
	onTool func(pluginapi.ToolCall) (pluginapi.ToolResult, error),
) {
	defer onExit()
	br := bufio.NewReaderSize(in, 64*1024)
	for {
		env, err := pluginapi.ReadFrame(br)
		if err != nil {
			return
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
			if writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}) != nil {
				return
			}
		case pluginapi.OpPing:
			if writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)}) != nil {
				return
			}
		case pluginapi.OpToolCall:
			var call pluginapi.ToolCall
			_ = json.Unmarshal(env.Body, &call)
			res, callErr := onTool(call)
			if callErr != nil {
				errObj := pluginapi.NewError(pluginapi.CodeHandlerError, callErr.Error())
				if writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(false), Error: errObj}) != nil {
					return
				}
				continue
			}
			body, _ := json.Marshal(res)
			if writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}) != nil {
				return
			}
		case pluginapi.OpShutdown:
			_ = writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)})
			return
		}
	}
}

func TestPluginLeaseIdleExitPreservesStaticAndRevokesDynamicInReverseOrder(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")

	dataDir := t.TempDir()
	pluginID := "vendor.lease"
	writeCustomSignedPlugin(t, filepath.Join(dataDir, "plugins", pluginID), pluginapi.Manifest{
		ID:      pluginID,
		Version: "1.0.0",
		Tools: []pluginapi.ToolDef{{
			Name:        "static_ping",
			Description: "static ping tool",
			ReadOnly:    true,
			TimeoutMs:   5000,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
		Provides:  []pluginapi.ServiceDecl{{Name: "vendor.lease-svc", Version: "1.0.0"}},
		Resources: []pluginapi.ResourceSchemeDecl{{Scheme: "leasedoc", Description: "Lease docs", ReadOnly: true}},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapUIPublish},
			{Name: pluginapi.CapResourcesRegister},
			{Name: pluginapi.CapNetFetch, Domains: []string{"example.com"}},
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:  pluginapi.UISlotSkin,
				ID:    "lease-skin",
				Title: "Lease Skin",
				Skin:  json.RawMessage(`{"id":"lease-skin","name":"Lease Skin","light":{"accent":"#2563EB"}}`),
			},
			{
				Kind:     pluginapi.UISlotToolLine,
				ID:       "lease-tool-line",
				ToolLine: json.RawMessage(`{"tool":"static_ping","verb":"Lease Ping"}`),
			},
		},
	}, priv)

	launcher := &leasePipeLauncher{
		onCall: func(ch *leaseTestChild, call pluginapi.ToolCall) (pluginapi.ToolResult, error) {
			if call.Tool == "static_ping" {
				// 1. 推送动态 tools.sync（新增 dynamic_extra，保留 static_ping）。
				syncBody, _ := json.Marshal(pluginapi.ToolsSyncBody{
					Tools: []pluginapi.ToolDef{
						{Name: "static_ping", Description: "static ping tool", ReadOnly: true, TimeoutMs: 5000, InputSchema: json.RawMessage(`{"type":"object"}`)},
						{Name: "dynamic_extra", Description: "dynamic extra tool", ReadOnly: true, TimeoutMs: 5000, InputSchema: json.RawMessage(`{"type":"object"}`)},
					},
				})
				_ = ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpToolsSync, Body: syncBody})

				// 2. 推送实例级动态 UI 表面快照。
				docRaw, _ := json.Marshal(uischema.Document{
					SchemaVersion: uischema.SchemaVersion,
					Slot:          uischema.SlotComposerAbove,
					ID:            "live-card",
					Title:         "Live Card",
					Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "running"}},
				})
				uiBody, _ := json.Marshal(pluginapi.UIPublishBody{
					SurfaceID: "live-card",
					Revision:  1,
					Document:  docRaw,
				})
				_ = ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIPublish, Body: uiBody})
			}
			return pluginapi.ToolResult{Content: "pong", Output: json.RawMessage(`{"ok":true}`)}, nil
		},
	}

	rt := NewWithConfig(pluginhost.Config{
		DataDir:           dataDir,
		Launcher:          launcher,
		IdleTimeout:       120 * time.Millisecond,
		HeartbeatInterval: 2 * time.Second,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, func(fn func()) { fn() })
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	agentReg := agent.NewRegistry()
	agentReg.RegisterTool(mcpWireStubTool{name: "memory_search", readOnly: true})
	rt.BindAgent(agentReg)
	rt.BindMCPBridgeAgent(agent.NewKernel(&session.Store{}, agentReg))

	resRouter := resources.NewRouter()
	rt.BindExtendedCapabilities(capext.Deps{Resources: resRouter})

	var (
		skinsMu     sync.Mutex
		syncedSkins = map[string][]uischema.SkinManifest{}
	)
	rt.AttachSkinManifests(func(owner string, skins []uischema.SkinManifest) {
		skinsMu.Lock()
		if len(skins) == 0 {
			delete(syncedSkins, owner)
		} else {
			syncedSkins[owner] = skins
		}
		skinsMu.Unlock()
	})
	surfaceState := pluginsurface.NewState(nil)
	rt.AttachToolLineRules(surfaceState.SetToolLineRules)

	stoppedCh := make(chan uint64, 4)
	rt.SetOnInstanceStoppedCallback(func(id string, gen uint64) {
		if id == pluginID {
			stoppedCh <- gen
		}
	})

	ctx := context.Background()
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync")

	// 冷启动前对未运行插件调 RegisterInstanceCleanup(pid, 0, ...) 必须拒绝且不泄漏。
	if rt.RegisterInstanceCleanup(pluginID, 0, "before-start", func() {}) {
		t.Fatal("RegisterInstanceCleanup with gen=0 must return false when no instance is active")
	}

	// 唤醒实例并触发 tools.sync 与 ui.publish。
	_, err = rt.Host().Call(ctx, pluginID+"/static_ping", json.RawMessage(`{}`))
	e2eMust(t, err, "wake plugin")
	gen1 := rt.InstanceGen(pluginID)
	if gen1 == 0 {
		t.Fatal("expected non-zero active InstanceGen after wake")
	}

	e2eWaitUntil(t, 2*time.Second, "dynamic tool and UI snapshot visible", func() bool {
		_, hasDyn := agentReg.LookupFor("s1", pluginID+"/dynamic_extra", rt.ToolFilter())
		_, hasDoc := rt.Host().UIBatch().LookupCurrent(pluginID, "live-card")
		return hasDyn && hasDoc
	})

	// 注册实例级动态 MCP（InstanceGen=gen1）与目录级静态 MCP（InstanceGen=0），并绑定 MCP 会话桥。
	callerGen1 := capgate.CallerIdentity{
		PluginID:     pluginID,
		InstanceGen:  gen1,
		Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapNetFetch, Domains: []string{"example.com"}}},
	}
	_, err = rt.svcRouter.Route(ctx, callerGen1, []string{"plume.mcp"}, pluginapi.ServiceCallRequest{
		Service: "plume.mcp",
		Method:  "register",
		Payload: json.RawMessage(`{"name":"ephemeral","config":{"transport":"http","url":"https://example.com/ephemeral"}}`),
	})
	e2eMust(t, err, "register instance dynamic mcp")

	ep1, ok, err := rt.BindTurnMCPBridge("sess-lease", "turn-1", pluginID, gen1, true, false, false, nil, &agent.ToolContext{SessionID: "sess-lease"})
	if err != nil || !ok {
		t.Fatalf("BindTurnMCPBridge failed: ok=%v err=%v", ok, err)
	}
	if len(listBridgeToolsHTTP(t, ep1.URL, ep1.Headers["Authorization"])) == 0 {
		t.Fatal("expected active mcp bridge tools before idle exit")
	}

	// 依次登记两条运行态清理闭包（快捷键 -> 贴图），验证停止时严格按逆序执行。
	var (
		orderMu    sync.Mutex
		cleanupSeq []string
	)
	record := func(tag string) {
		orderMu.Lock()
		cleanupSeq = append(cleanupSeq, tag)
		orderMu.Unlock()
	}
	if !rt.RegisterInstanceCleanup(pluginID, 0, "screenhost.hotkeys", func() { record("screenhost.hotkeys") }) {
		t.Fatal("expected gen=0 cleanup registration to resolve active gen1")
	}
	if !rt.RegisterInstanceCleanup(pluginID, gen1, "screenhost.stickers", func() { record("screenhost.stickers") }) {
		t.Fatal("expected explicit gen1 cleanup registration to succeed")
	}

	// 等待按需空闲退出触发 InstanceStopped(pluginID, gen1)。
	select {
	case stoppedGen := <-stoppedCh:
		if stoppedGen != gen1 {
			t.Fatalf("stopped gen = %d, want %d", stoppedGen, gen1)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for idle exit InstanceStopped callback")
	}

	// 1. 静态目录级声明必须完整保留（皮肤、工具行、服务发现、资源 scheme、静态 Manifest 工具）。
	skinsMu.Lock()
	skinCount := len(syncedSkins[pluginID])
	skinsMu.Unlock()
	if skinCount != 1 {
		t.Fatalf("static skin must survive idle exit, got count=%d", skinCount)
	}
	if _, ok := surfaceState.EvalToolLineFor("static_ping", "en", nil, nil); !ok {
		t.Fatal("static tool_line rule must survive idle exit")
	}
	if owner := rt.ServiceRegistry().Snapshot()["vendor.lease-svc"]; owner != pluginID {
		t.Fatalf("static service discovery must survive idle exit, got owner=%q", owner)
	}
	if !resRouter.CanResolve("leasedoc://guide") {
		t.Fatal("static manifest resource scheme must survive idle exit")
	}
	if _, ok := agentReg.LookupFor("s1", pluginID+"/static_ping", rt.ToolFilter()); !ok {
		t.Fatal("static manifest tool static_ping must be restored after idle exit")
	}

	// 2. 运行实例级动态资源必须全部清空，且清理闭包严格按登记逆序执行且幂等。
	if _, ok := agentReg.LookupFor("s1", pluginID+"/dynamic_extra", rt.ToolFilter()); ok {
		t.Fatal("dynamic tools.sync tool dynamic_extra must be revoked on idle exit")
	}
	if srvs := rt.DynamicMCPServers(); len(srvs) != 0 {
		t.Fatalf("instance-scoped dynamic MCP must be revoked on idle exit, got %+v", srvs)
	}
	req, _ := http.NewRequest(http.MethodPost, ep1.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", ep1.Headers["Authorization"])
	resp, err := http.DefaultClient.Do(req)
	e2eMust(t, err, "probe closed mcp bridge")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("closed instance mcp bridge route must return 404, got %d", resp.StatusCode)
	}
	if _, hasDoc := rt.Host().UIBatch().LookupCurrent(pluginID, "live-card"); hasDoc {
		t.Fatal("dynamic UIBatch surface snapshot must be invalidated on idle exit")
	}
	orderMu.Lock()
	gotOrder := slices.Clone(cleanupSeq)
	orderMu.Unlock()
	if !slices.Equal(gotOrder, []string{"screenhost.stickers", "screenhost.hotkeys"}) {
		t.Fatalf("expected reverse cleanup order [screenhost.stickers screenhost.hotkeys], got %v", gotOrder)
	}

	// 3. 已撤销代际严禁继续挂载新清理项，重复停止回调必须幂等。
	if rt.RegisterInstanceCleanup(pluginID, gen1, "late-after-stop", func() { record("late") }) {
		t.Fatal("RegisterInstanceCleanup on already revoked gen1 must return false")
	}
	rt.handleInstanceStopped(pluginID, gen1)
	orderMu.Lock()
	afterDup := slices.Clone(cleanupSeq)
	orderMu.Unlock()
	if !slices.Equal(afterDup, gotOrder) {
		t.Fatalf("duplicate handleInstanceStopped must be idempotent, got %v", afterDup)
	}
}

func TestPluginLeaseRestartIncrementingGenStaleStopNeverHarmsNewInstance(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")

	dataDir := t.TempDir()
	pluginID := "vendor.restart"
	writeCustomSignedPlugin(t, filepath.Join(dataDir, "plugins", pluginID), pluginapi.Manifest{
		ID:      pluginID,
		Version: "1.0.0",
		Tools: []pluginapi.ToolDef{{
			Name:        "ping",
			Description: "static ping",
			ReadOnly:    true,
			TimeoutMs:   5000,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapUIPublish},
			{Name: pluginapi.CapNetFetch, Domains: []string{"example.com"}},
		},
	}, priv)

	launcher := &leasePipeLauncher{}
	rt := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: launcher,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, func(fn func()) { fn() })
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	agentReg := agent.NewRegistry()
	agentReg.RegisterTool(mcpWireStubTool{name: "memory_search", readOnly: true})
	rt.BindAgent(agentReg)
	rt.BindMCPBridgeAgent(agent.NewKernel(&session.Store{}, agentReg))

	ctx := context.Background()
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync")

	// 启动第 1 代实例并取得 gen1。
	_, err = rt.Host().Call(ctx, pluginID+"/ping", json.RawMessage(`{}`))
	e2eMust(t, err, "start gen1")
	gen1 := rt.InstanceGen(pluginID)

	// 重启同产物得到递增的 gen2 > gen1。
	e2eMust(t, rt.Host().RestartPlugin(ctx, pluginID), "restart plugin")
	_, err = rt.Host().Call(ctx, pluginID+"/ping", json.RawMessage(`{}`))
	e2eMust(t, err, "start gen2")
	gen2 := rt.InstanceGen(pluginID)
	if gen2 <= gen1 {
		t.Fatalf("expected strictly increasing InstanceGen on restart: gen1=%d gen2=%d", gen1, gen2)
	}

	// 为活跃 gen2 写入动态工具、同名动态 MCP、MCP 会话桥、动态 UI 快照与租约清理闭包。
	rt.handleToolsSync(pluginID, gen2, []pluginapi.ToolDef{
		{Name: "ping", Description: "static ping", ReadOnly: true, TimeoutMs: 5000, InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "dyn_v2", Description: "v2 dynamic tool", ReadOnly: true, TimeoutMs: 5000, InputSchema: json.RawMessage(`{"type":"object"}`)},
	})
	callerGen2 := capgate.CallerIdentity{
		PluginID:     pluginID,
		InstanceGen:  gen2,
		Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapNetFetch, Domains: []string{"example.com"}}},
	}
	_, err = rt.svcRouter.Route(ctx, callerGen2, []string{"plume.mcp"}, pluginapi.ServiceCallRequest{
		Service: "plume.mcp",
		Method:  "register",
		Payload: json.RawMessage(`{"name":"shared","config":{"transport":"http","url":"https://example.com/v2"}}`),
	})
	e2eMust(t, err, "register gen2 mcp")

	ep2, ok, err := rt.BindTurnMCPBridge("sess-restart", "turn-2", pluginID, gen2, true, false, false, nil, &agent.ToolContext{SessionID: "sess-restart"})
	if err != nil || !ok {
		t.Fatalf("BindTurnMCPBridge gen2 failed: ok=%v err=%v", ok, err)
	}
	if !rt.Host().UIBatch().Publish(pluginID, "Restart", fmt.Sprintf("inst:%s:%d", pluginID, gen2), 1, uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerAbove,
		ID:            "status-doc",
		Title:         "Gen2",
		Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "v2"}},
	}, 128) {
		t.Fatal("expected gen2 UIBatch publish to succeed")
	}
	var gen2Cleaned atomic.Bool
	if !rt.RegisterInstanceCleanup(pluginID, gen2, "gen2-guard", func() { gen2Cleaned.Store(true) }) {
		t.Fatal("expected gen2 cleanup registration to succeed")
	}

	// 模拟一个比 gen2 更旧、尚未撤销的旧代际（genStale = gen2 + 1 之前的未撤销代际，或直接在 gen2 活跃时收到旧代际迟到停止与迟到 tools.sync）。
	staleGen := gen1
	if staleGen == gen2 {
		staleGen = gen2 - 1
	}
	// 同时再构造一个从未撤销过的旧代际（若 gen1 与 gen2 间有间隔则取中间值，否则模拟另一延迟旧代际）
	// 重点：对 gen1 发起迟到 tools.sync 与迟到 handleInstanceStopped，绝不能伤害 gen2 的任何动态资源！
	rt.handleToolsSync(pluginID, staleGen, []pluginapi.ToolDef{{Name: "stale_v1", Description: "stale", ReadOnly: true}})
	rt.handleInstanceStopped(pluginID, staleGen)

	if _, ok := agentReg.LookupFor("s1", pluginID+"/dyn_v2", rt.ToolFilter()); !ok {
		t.Fatal("stale stop must not remove gen2 dynamic tool dyn_v2")
	}
	if _, ok := agentReg.LookupFor("s1", pluginID+"/stale_v1", rt.ToolFilter()); ok {
		t.Fatal("stale tools.sync must not overwrite gen2 dynamic tools")
	}
	srvs := rt.DynamicMCPServers()
	if len(srvs) != 1 || srvs[0].URL != "https://example.com/v2" {
		t.Fatalf("stale stop must not remove gen2 dynamic MCP, got %+v", srvs)
	}
	if tools := listBridgeToolsHTTP(t, ep2.URL, ep2.Headers["Authorization"]); len(tools) == 0 {
		t.Fatal("stale stop must not revoke gen2 MCP bridge session route")
	}
	if _, ok := rt.Host().UIBatch().LookupCurrent(pluginID, "status-doc"); !ok {
		t.Fatal("stale stop must not invalidate gen2 UIBatch snapshot")
	}
	if gen2Cleaned.Load() {
		t.Fatal("stale stop must not execute gen2 cleanup closures")
	}
}

func TestCatalogSnapshotDesiredEnabledAndFaultedPhaseOnStartFailure(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")

	dataDir := t.TempDir()
	pluginID := "vendor.flaky"
	writeCustomSignedPlugin(t, filepath.Join(dataDir, "plugins", pluginID), pluginapi.Manifest{
		ID:      pluginID,
		Version: "1.0.0",
	}, priv)

	launcher := &leasePipeLauncher{failErr: errors.New("sandbox launch failed")}
	rt := NewWithConfig(pluginhost.Config{
		DataDir:          dataDir,
		Launcher:         launcher,
		CircuitThreshold: 1,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	var catalogNotifs atomic.Int32
	rt.SetOnCatalogChangedCallback(func() { catalogNotifs.Add(1) })

	ctx := context.Background()
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync")

	lookup := func() ExternalPluginEntry {
		t.Helper()
		for _, e := range rt.CatalogSnapshot() {
			if e.ID == pluginID {
				return e
			}
		}
		t.Fatalf("missing %s in CatalogSnapshot", pluginID)
		return ExternalPluginEntry{}
	}

	initial := lookup()
	if !initial.DesiredEnabled || initial.Phase != string(pluginhost.PhaseStopped) {
		t.Fatalf("expected DesiredEnabled=true Phase=stopped before launch, got %+v", initial)
	}

	vBefore := rt.CatalogVersion()
	notifsBefore := catalogNotifs.Load()
	if _, callErr := rt.Host().Call(ctx, pluginID+"/ping", json.RawMessage(`{}`)); callErr == nil {
		t.Fatal("expected start failure from failing launcher")
	}

	faulted := lookup()
	if !faulted.DesiredEnabled || faulted.Phase != string(pluginhost.PhaseFaulted) {
		t.Fatalf("expected DesiredEnabled=true and Phase=faulted after start failure, got %+v", faulted)
	}
	if rt.CatalogVersion() <= vBefore || catalogNotifs.Load() <= notifsBefore {
		t.Fatalf("expected phase transition to bump CatalogVersion and trigger onCatalogChanged: v %d->%d notifs %d->%d",
			vBefore, rt.CatalogVersion(), notifsBefore, catalogNotifs.Load())
	}

	// 用户显式停用后 DesiredEnabled=false 且 Phase=stopped。
	e2eMust(t, rt.SetPluginEnabled(ctx, pluginID, false), "disable flaky plugin")
	disabled := lookup()
	if disabled.DesiredEnabled || disabled.Phase != string(pluginhost.PhaseStopped) {
		t.Fatalf("expected DesiredEnabled=false Phase=stopped after user disable, got %+v", disabled)
	}
}

func TestBuiltinContractPluginInMemoryTransportEndToEndAndRefreshSurvival(t *testing.T) {
	dataDir := t.TempDir()
	pluginID := "plume.contract-e2e"

	indexHTML := []byte("<html><body>builtin-contract</body></html>")
	appJS := []byte("console.log('builtin-contract');")
	uiFS := fstest.MapFS{
		"ui/index.html": {Data: indexHTML},
		"ui/app.js":     {Data: appJS},
		"ui/secret.txt": {Data: []byte("not-whitelisted")},
		"ui/subdir":     {Mode: fs.ModeDir | 0o555},
	}

	// 即便宿主注入 DenySandboxLauncher，内置契约插件经 InMemoryTransport 仍可完整运行。
	rt := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: pluginhost.DenySandboxLauncher{},
	}, func(fn func()) { fn() })
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	agentReg := agent.NewRegistry()
	rt.BindAgent(agentReg)
	resRouter := resources.NewRouter()
	rt.BindExtendedCapabilities(capext.Deps{Resources: resRouter})

	spec := BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              pluginID,
			Version:         "1.0.0",
			DisplayName:     "Builtin Contract E2E",
			API:             pluginapi.V2_0Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Tools: []pluginapi.ToolDef{{
				Name:        "echo",
				Description: "Echo builtin contract tool",
				ReadOnly:    true,
				TimeoutMs:   5000,
				InputSchema: json.RawMessage(`{"type":"object","properties":{"msg":{"type":"string"}}}`),
			}},
			Interceptors: []pluginapi.InterceptorDecl{{
				Hook:  pluginapi.InterceptPromptSubmit,
				Phase: pluginapi.PhaseBefore,
				Order: 10,
			}},
			Provides:  []pluginapi.ServiceDecl{{Name: "plume.contract.svc", Version: "1.0.0"}},
			Resources: []pluginapi.ResourceSchemeDecl{{Scheme: "contractdoc", Description: "Contract docs", ReadOnly: true}},
			Capabilities: []pluginapi.CapabilityGrant{
				{Name: pluginapi.CapResourcesRegister},
			},
			UIAssets: []pluginapi.AssetDigest{
				{Path: "ui/index.html", SHA256: e2eSHA256Hex(indexHTML), Size: int64(len(indexHTML))},
				{Path: "ui/app.js", SHA256: e2eSHA256Hex(appJS), Size: int64(len(appJS))},
			},
			UISlots: []pluginapi.UISlotDecl{{
				Kind:  pluginapi.UISlotSettings,
				ID:    "contract-settings",
				Title: "Contract Settings",
				Entry: "ui/index.html",
			}},
		},
		RunStream: func(ctx context.Context, in io.Reader, out io.Writer) error {
			var writeMu sync.Mutex
			writeFrame := func(env pluginapi.Envelope) error {
				writeMu.Lock()
				defer writeMu.Unlock()
				return pluginapi.WriteFrame(out, env)
			}
			br := bufio.NewReaderSize(in, 64*1024)
			for {
				if ctx.Err() != nil {
					return nil
				}
				env, err := pluginapi.ReadFrame(br)
				if err != nil {
					return nil
				}
				if env.Kind != pluginapi.KindRequest {
					continue
				}
				switch env.Op {
				case pluginapi.OpHello:
					req, derr := pluginapi.DecodeHelloRequest(env.Body)
					if derr != nil {
						return derr
					}
					sel, nerr := pluginapi.Negotiate(req.API, pluginapi.V2_0Range)
					if nerr != nil {
						return nerr
					}
					body, _ := json.Marshal(pluginapi.HelloResponse{
						PluginID: req.PluginID, PluginVersion: req.PluginVersion,
						ManifestSHA256: req.ManifestSHA256, Selected: sel, Nonce: req.Nonce,
					})
					if werr := writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}); werr != nil {
						return werr
					}
				case pluginapi.OpPing:
					if werr := writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)}); werr != nil {
						return werr
					}
				case pluginapi.OpToolCall:
					var call pluginapi.ToolCall
					_ = json.Unmarshal(env.Body, &call)
					var args struct {
						Msg string `json:"msg"`
					}
					_ = json.Unmarshal(call.Input, &args)
					body, _ := json.Marshal(pluginapi.ToolResult{
						Content: "inmem:" + args.Msg,
						Output:  json.RawMessage(fmt.Sprintf(`{"echo":%q}`, args.Msg)),
					})
					if werr := writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}); werr != nil {
						return werr
					}
				case pluginapi.OpHookIntercept:
					body, _ := json.Marshal(pluginapi.HookInterceptResponse{
						Action: "allow",
						Patch:  json.RawMessage(`{"appendContext":"from-builtin-contract"}`),
					})
					if werr := writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}); werr != nil {
						return werr
					}
				case pluginapi.OpResourceList:
					body, _ := json.Marshal(pluginapi.ResourceListResponse{
						Resources: []pluginapi.ResourceEntry{{URI: "contractdoc://readme", Name: "Readme"}},
					})
					if werr := writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}); werr != nil {
						return werr
					}
				case pluginapi.OpResourceRead:
					var req pluginapi.ResourceReadRequest
					_ = json.Unmarshal(env.Body, &req)
					body, _ := json.Marshal(pluginapi.ResourceReadResponse{
						URI: req.URI, MimeType: "text/plain", Text: "builtin-doc:" + req.URI,
					})
					if werr := writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body}); werr != nil {
						return werr
					}
				case pluginapi.OpShutdown:
					_ = writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)})
					return nil
				}
			}
		},
		UIFiles: uiFS,
	}

	e2eMust(t, rt.RegisterBuiltinContractPlugin(spec), "RegisterBuiltinContractPlugin")

	// 在磁盘放置伪造同名 local-plugins/plume.contract-e2e，连续两次 RefreshAndSync 仍须保留内置契约插件。
	spoofManifest := filepath.Join(dataDir, "local-plugins", pluginID, "manifest.json")
	e2eWriteFile(t, spoofManifest, []byte(`{"manifestVersion":2,"id":"plume.contract-e2e"}`), 0o600)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		e2eMust(t, rt.RefreshAndSync(ctx), fmt.Sprintf("RefreshAndSync #%d", i+1))
	}

	var found *ExternalPluginEntry
	for _, e := range rt.CatalogSnapshot() {
		if e.ID == pluginID {
			cp := e
			found = &cp
		}
	}
	if found == nil || found.Origin != string(pluginhost.OriginBuiltin) || !found.DesiredEnabled || found.Status != "enabled" {
		t.Fatalf("builtin contract plugin lost or corrupted after RefreshAndSync: %+v", found)
	}

	// 1. 工具经 agentBridge + InMemoryTransport 端到端跑通。
	tool, ok := agentReg.LookupFor("s1", pluginID+"/echo", rt.ToolFilter())
	if !ok {
		t.Fatal("builtin contract tool missing from agent.Registry")
	}
	out := tool.Execute(ctx, &agent.ToolContext{SessionID: "s1"}, json.RawMessage(`{"msg":"hello"}`))
	if out.IsError || out.Content != "inmem:hello" {
		t.Fatalf("unexpected builtin contract tool output: %+v", out)
	}

	// 2. 洋葱拦截钩子经 HookAdapter + InMemoryTransport 端到端跑通。
	hooks := agentReg.Hooks()
	if len(hooks) == 0 || hooks[0].BeforePromptSubmit == nil {
		t.Fatalf("expected builtin contract interceptor hook registered, got %+v", hooks)
	}
	pRes, err := hooks[0].BeforePromptSubmit(ctx, agent.PromptSubmitInput{SessionID: "s1", Text: "hi"})
	e2eMust(t, err, "BeforePromptSubmit")
	if pRes.AppendContext != "from-builtin-contract" {
		t.Fatalf("unexpected interceptor patch: %+v", pRes)
	}

	// 3. 跨插件命名服务图与资源协调完整放通。
	if owner := rt.ServiceRegistry().Snapshot()["plume.contract.svc"]; owner != pluginID {
		t.Fatalf("expected plume.contract.svc owned by %s, got %q", pluginID, owner)
	}
	doc, err := resRouter.Resolve(ctx, "contractdoc://hello", resources.Scope{})
	e2eMust(t, err, "resolve contractdoc://hello")
	if doc.Content != "builtin-doc:contractdoc://hello" {
		t.Fatalf("unexpected contractdoc content: %+v", doc)
	}

	// 4. OpenUIAsset 经 fs.FS 读取白名单资产、支持带/不带 ui/ 前缀，并拒绝穿越、目录与非白名单路径。
	for _, reqPath := range []string{"ui/index.html", "index.html", "/ui/app.js"} {
		rc, sz, isBuiltin, oerr := rt.OpenUIAsset(pluginID, reqPath)
		if !isBuiltin || oerr != nil || rc == nil || sz <= 0 {
			t.Fatalf("OpenUIAsset(%q) failed: ok=%v sz=%d err=%v", reqPath, isBuiltin, sz, oerr)
		}
		raw, rerr := io.ReadAll(rc)
		_ = rc.Close()
		e2eMust(t, rerr, "read asset "+reqPath)
		if int64(len(raw)) != sz {
			t.Fatalf("asset %q size mismatch: len=%d sz=%d", reqPath, len(raw), sz)
		}
	}
	if _, _, isBuiltin, oerr := rt.OpenUIAsset(pluginID, "../escape.html"); !isBuiltin || !errors.Is(oerr, fs.ErrPermission) {
		t.Fatalf("traversal must be rejected with ErrPermission, got ok=%v err=%v", isBuiltin, oerr)
	}
	if _, _, isBuiltin, oerr := rt.OpenUIAsset(pluginID, "ui/secret.txt"); !isBuiltin || !errors.Is(oerr, fs.ErrNotExist) {
		t.Fatalf("unlisted asset must return ErrNotExist, got ok=%v err=%v", isBuiltin, oerr)
	}
	if _, _, isBuiltin, oerr := rt.OpenUIAsset(pluginID, "ui/subdir"); !isBuiltin || !errors.Is(oerr, fs.ErrNotExist) {
		t.Fatalf("unlisted directory must return ErrNotExist, got ok=%v err=%v", isBuiltin, oerr)
	}
	if rc, _, isBuiltin, oerr := rt.OpenUIAsset("vendor.nonbuiltin", "ui/index.html"); isBuiltin || rc != nil || oerr != nil {
		t.Fatalf("non-builtin plugin must return ok=false, got ok=%v err=%v", isBuiltin, oerr)
	}
	_ = os.RemoveAll(filepath.Join(dataDir, "local-plugins"))

	// 5. 注册期预校验与运行期 OpenUIAsset 双层纵深防御：
	// 注册期即拒绝超过 32 MiB 上限的 UI 资产；运行期对无白名单 fs.FS 支持去/补 ui/ 前缀并拦截超大文件与目录。
	if err := rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "plume.contract-oversize-reg",
			Version:         "1.0.0",
			DisplayName:     "Oversize Reg Guard",
			API:             pluginapi.V2_0Range,
			Runtime:         pluginapi.RuntimeNativeBin,
		},
		RunStream: func(context.Context, io.Reader, io.Writer) error { return nil },
		UIFiles:   oversizeTestFS{exposeInWalk: true},
	}); err == nil {
		t.Fatal("expected RegisterBuiltinContractPlugin to reject oversize builtin UI asset")
	}
	oversizeSpec := BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "plume.contract-oversize",
			Version:         "1.0.0",
			DisplayName:     "Oversize Guard",
			API:             pluginapi.V2_0Range,
			Runtime:         pluginapi.RuntimeNativeBin,
		},
		RunStream: func(context.Context, io.Reader, io.Writer) error { return nil },
		UIFiles:   oversizeTestFS{},
	}
	e2eMust(t, rt.RegisterBuiltinContractPlugin(oversizeSpec), "RegisterBuiltinContractPlugin oversize")
	_, sz, isBuiltin, oerr := rt.OpenUIAsset("plume.contract-oversize", "ui/huge.bin")
	var perr *pluginapi.Error
	if !isBuiltin || sz <= pluginapi.MaxUIAssetsTotalBytes || !errors.As(oerr, &perr) || perr.Code != pluginapi.CodeQuotaExceeded {
		t.Fatalf("oversize asset must fail with CodeQuotaExceeded, got ok=%v sz=%d err=%v", isBuiltin, sz, oerr)
	}
	if _, _, isBuiltin, oerr := rt.OpenUIAsset("plume.contract-oversize", "ui/dir"); !isBuiltin || !errors.Is(oerr, fs.ErrPermission) {
		t.Fatalf("directory asset must fail with ErrPermission, got ok=%v err=%v", isBuiltin, oerr)
	}
}

type oversizeTestFS struct {
	exposeInWalk bool
}

func (f oversizeTestFS) Open(name string) (fs.File, error) {
	switch name {
	case ".":
		var entries []fs.DirEntry
		if f.exposeInWalk {
			entries = []fs.DirEntry{fs.FileInfoToDirEntry(fakeFSFileInfo{name: "huge.bin", size: pluginapi.MaxUIAssetsTotalBytes + 1})}
		}
		return &fakeDirFile{name: ".", entries: entries}, nil
	case "huge.bin", "ui/huge.bin":
		return &fakeFSFile{name: "huge.bin", size: pluginapi.MaxUIAssetsTotalBytes + 1}, nil
	case "ui/dir":
		return &fakeFSFile{name: "dir", mode: fs.ModeDir | 0o555}, nil
	default:
		return nil, fs.ErrNotExist
	}
}

type fakeDirFile struct {
	name    string
	entries []fs.DirEntry
	offset  int
}

func (d *fakeDirFile) Stat() (fs.FileInfo, error) {
	return fakeFSFileInfo{name: d.name, mode: fs.ModeDir | 0o555}, nil
}
func (d *fakeDirFile) Read([]byte) (int, error) { return 0, io.EOF }
func (d *fakeDirFile) Close() error             { return nil }
func (d *fakeDirFile) ReadDir(n int) ([]fs.DirEntry, error) {
	if d.offset >= len(d.entries) {
		if n <= 0 {
			return nil, nil
		}
		return nil, io.EOF
	}
	if n <= 0 || d.offset+n >= len(d.entries) {
		out := d.entries[d.offset:]
		d.offset = len(d.entries)
		return out, nil
	}
	out := d.entries[d.offset : d.offset+n]
	d.offset += n
	return out, nil
}

type fakeFSFile struct {
	name string
	size int64
	mode fs.FileMode
}

func (f *fakeFSFile) Stat() (fs.FileInfo, error) { return fakeFSFileInfo(*f), nil }
func (f *fakeFSFile) Read([]byte) (int, error)   { return 0, io.EOF }
func (f *fakeFSFile) Close() error               { return nil }

type fakeFSFileInfo fakeFSFile

func (i fakeFSFileInfo) Name() string       { return i.name }
func (i fakeFSFileInfo) Size() int64        { return i.size }
func (i fakeFSFileInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeFSFileInfo) ModTime() time.Time { return time.Time{} }
func (i fakeFSFileInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fakeFSFileInfo) Sys() any           { return nil }

func TestToolsSyncConcurrentSameGenStopAndCrossGenHandover(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")

	dataDir := t.TempDir()
	pluginID := "vendor.toolsrace"
	staticTool := pluginapi.ToolDef{
		Name:        "static_ping",
		Description: "static ping",
		ReadOnly:    true,
		TimeoutMs:   5000,
		InputSchema: json.RawMessage(`{"type":"object"}`),
	}
	writeCustomSignedPlugin(t, filepath.Join(dataDir, "plugins", pluginID), pluginapi.Manifest{
		ID:      pluginID,
		Version: "1.0.0",
		Tools:   []pluginapi.ToolDef{staticTool},
	}, priv)

	rt := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: &leasePipeLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, func(fn func()) { fn() })
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	agentReg := agent.NewRegistry()
	rt.BindAgent(agentReg)
	e2eMust(t, rt.RefreshAndSync(context.Background()), "RefreshAndSync")

	// 1. 同代并发 tools.sync 与 handleInstanceStopped / SyncAgentTools 竞态：停止后绝不残留动态工具且静态工具完整恢复。
	for round := range 40 {
		gen := uint64(10 + round)
		dynTools := []pluginapi.ToolDef{
			staticTool,
			{Name: "dyn_ephemeral", Description: "ephemeral", ReadOnly: true, TimeoutMs: 5000, InputSchema: json.RawMessage(`{"type":"object"}`)},
		}
		var wg sync.WaitGroup
		wg.Add(4)
		go func() {
			defer wg.Done()
			for range 6 {
				rt.handleToolsSync(pluginID, gen, dynTools)
			}
		}()
		go func() {
			defer wg.Done()
			for range 6 {
				rt.handleToolsSync(pluginID, gen, dynTools)
			}
		}()
		go func() {
			defer wg.Done()
			rt.handleInstanceStopped(pluginID, gen)
		}()
		go func() {
			defer wg.Done()
			rt.SyncAgentTools()
		}()
		wg.Wait()

		if !rt.isLeaseRevoked(pluginID, gen) {
			t.Fatalf("round %d: expected gen %d lease revoked", round, gen)
		}
		if _, leaked := agentReg.LookupFor("s1", pluginID+"/dyn_ephemeral", rt.ToolFilter()); leaked {
			t.Fatalf("round %d: dynamic tool dyn_ephemeral leaked after same-gen stop race", round)
		}
		if _, ok := agentReg.LookupFor("s1", pluginID+"/static_ping", rt.ToolFilter()); !ok {
			t.Fatalf("round %d: static tool static_ping missing after same-gen stop race", round)
		}
	}

	// 2. 跨代换代竞态：gen2 接管后，gen1 并发迟到 tools.sync 与 gen1 停止及 SyncAgentTools 均不得覆盖或清除 gen2 动态工具。
	for round := range 40 {
		gen1 := uint64(1000 + round*2)
		gen2 := gen1 + 1
		dynV1 := []pluginapi.ToolDef{
			staticTool,
			{Name: "dyn_v1", Description: "v1", ReadOnly: true, TimeoutMs: 5000, InputSchema: json.RawMessage(`{"type":"object"}`)},
		}
		dynV1Late := []pluginapi.ToolDef{
			staticTool,
			{Name: "dyn_v1_late", Description: "v1 late", ReadOnly: true, TimeoutMs: 5000, InputSchema: json.RawMessage(`{"type":"object"}`)},
		}
		dynV2 := []pluginapi.ToolDef{
			staticTool,
			{Name: "dyn_v2", Description: "v2", ReadOnly: true, TimeoutMs: 5000, InputSchema: json.RawMessage(`{"type":"object"}`)},
		}

		rt.handleToolsSync(pluginID, gen1, dynV1)
		rt.handleToolsSync(pluginID, gen2, dynV2)

		var wg sync.WaitGroup
		wg.Add(4)
		go func() {
			defer wg.Done()
			for range 6 {
				rt.handleToolsSync(pluginID, gen1, dynV1Late)
			}
		}()
		go func() {
			defer wg.Done()
			rt.handleInstanceStopped(pluginID, gen1)
		}()
		go func() {
			defer wg.Done()
			rt.SyncAgentTools()
		}()
		go func() {
			defer wg.Done()
			for range 4 {
				rt.handleToolsSync(pluginID, gen2, dynV2)
			}
		}()
		wg.Wait()

		if _, ok := agentReg.LookupFor("s1", pluginID+"/dyn_v2", rt.ToolFilter()); !ok {
			t.Fatalf("round %d: gen2 dynamic tool dyn_v2 overwritten or removed during cross-gen race", round)
		}
		if _, leaked := agentReg.LookupFor("s1", pluginID+"/dyn_v1", rt.ToolFilter()); leaked {
			t.Fatalf("round %d: stale gen1 tool dyn_v1 leaked into gen2", round)
		}
		if _, leaked := agentReg.LookupFor("s1", pluginID+"/dyn_v1_late", rt.ToolFilter()); leaked {
			t.Fatalf("round %d: late gen1 tool dyn_v1_late overwrote gen2", round)
		}

		// 最后停止 gen2，验证动态工具彻底清空且恢复静态工具。
		rt.handleInstanceStopped(pluginID, gen2)
		if _, leaked := agentReg.LookupFor("s1", pluginID+"/dyn_v2", rt.ToolFilter()); leaked {
			t.Fatalf("round %d: gen2 dynamic tool dyn_v2 leaked after gen2 stop", round)
		}
		if _, ok := agentReg.LookupFor("s1", pluginID+"/static_ping", rt.ToolFilter()); !ok {
			t.Fatalf("round %d: static_ping missing after gen2 stop", round)
		}
	}
}

// leaseTestMainLoop 模拟单线程 UI 主循环，用于验证租约在 UI 主线程同步撤销时绝不因阻塞等待主循环而死锁。
type leaseTestMainLoop struct {
	mu     sync.Mutex
	queue  []func()
	notify chan struct{}
	stop   chan struct{}
	done   chan struct{}
}

func newLeaseTestMainLoop() *leaseTestMainLoop {
	l := &leaseTestMainLoop{
		notify: make(chan struct{}, 1),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	go l.pump()
	return l
}

func (l *leaseTestMainLoop) pump() {
	defer close(l.done)
	for {
		for {
			l.mu.Lock()
			if len(l.queue) == 0 {
				l.mu.Unlock()
				break
			}
			fn := l.queue[0]
			l.queue = l.queue[1:]
			l.mu.Unlock()
			if fn != nil {
				fn()
			}
		}
		select {
		case <-l.notify:
		case <-l.stop:
			return
		}
	}
}

func (l *leaseTestMainLoop) post(fn func()) {
	l.mu.Lock()
	l.queue = append(l.queue, fn)
	l.mu.Unlock()
	select {
	case l.notify <- struct{}{}:
	default:
	}
}

// runOnMain 始终投递到主循环并同步等待完成，与 screenhost.Service.runOnMain 一致：
// 若在主循环回调内部调用则必然自锁，用于强拦截租约撤销误调阻塞 UnregisterShortcut 的回归。
func (l *leaseTestMainLoop) runOnMain(ctx context.Context, fn func()) error {
	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan struct{}, 1)
	l.post(func() {
		defer func() { done <- struct{}{} }()
		fn()
	})
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *leaseTestMainLoop) flush() {
	done := make(chan struct{})
	l.post(func() { close(done) })
	<-done
}

func (l *leaseTestMainLoop) close() {
	close(l.stop)
	<-l.done
}

type leaseShortcutEntry struct {
	accelerator string
	gen         uint64
}

type leaseDesktopOpsStub struct {
	loop            *leaseTestMainLoop
	mu              sync.Mutex
	shortcuts       map[string]leaseShortcutEntry
	pins            map[string]string
	nextPinID       int
	closedPins      []string
	exportAllowlist map[string]map[string]bool
	exportedDir     []string
	onBeforeReg     func(pluginID, id string, gen uint64)
	unregCalls      atomic.Int32
	releaseCalls    atomic.Int32
}

func newLeaseDesktopOpsStub(loop *leaseTestMainLoop) *leaseDesktopOpsStub {
	return &leaseDesktopOpsStub{
		loop:            loop,
		shortcuts:       make(map[string]leaseShortcutEntry),
		pins:            make(map[string]string),
		exportAllowlist: make(map[string]map[string]bool),
	}
}

func (s *leaseDesktopOpsStub) AllowExportDir(pluginID, dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exportAllowlist[pluginID] == nil {
		s.exportAllowlist[pluginID] = make(map[string]bool)
	}
	s.exportAllowlist[pluginID][filepath.Clean(dir)] = true
}

func (s *leaseDesktopOpsStub) RegisterShortcut(ctx context.Context, pluginID, id, accelerator string, instanceGen uint64) (capext.ShortcutStatus, error) {
	s.mu.Lock()
	hook := s.onBeforeReg
	s.mu.Unlock()
	if hook != nil {
		hook(pluginID, id, instanceGen)
	}
	acc := strings.TrimSpace(accelerator)
	if acc == "" {
		if err := s.UnregisterShortcut(ctx, pluginID, id, instanceGen); err != nil {
			return capext.ShortcutStatus{}, err
		}
		return capext.ShortcutStatus{}, nil
	}
	var (
		status capext.ShortcutStatus
		opErr  error
	)
	run := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		key := pluginID + "\x00" + id
		if cur, ok := s.shortcuts[key]; ok && instanceGen > 0 && cur.gen > instanceGen {
			opErr = pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance stopped")
			return
		}
		s.shortcuts[key] = leaseShortcutEntry{accelerator: acc, gen: instanceGen}
		status = capext.ShortcutStatus{Registered: true, Accelerator: acc}
	}
	if s.loop != nil {
		if err := s.loop.runOnMain(ctx, run); err != nil {
			return capext.ShortcutStatus{}, err
		}
	} else {
		run()
	}
	return status, opErr
}

func (s *leaseDesktopOpsStub) UnregisterShortcut(ctx context.Context, pluginID, id string, instanceGen uint64) error {
	s.unregCalls.Add(1)
	var opErr error
	run := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		key := pluginID + "\x00" + id
		if cur, ok := s.shortcuts[key]; ok && instanceGen > 0 && cur.gen > instanceGen {
			opErr = pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance stopped")
			return
		}
		delete(s.shortcuts, key)
	}
	if s.loop != nil {
		if err := s.loop.runOnMain(ctx, run); err != nil {
			return err
		}
	} else {
		run()
	}
	return opErr
}

func (s *leaseDesktopOpsStub) ReleaseShortcut(pluginID, id string, instanceGen uint64) {
	s.releaseCalls.Add(1)
	run := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		key := pluginID + "\x00" + id
		cur, ok := s.shortcuts[key]
		if !ok || (instanceGen > 0 && cur.gen != instanceGen) {
			return
		}
		delete(s.shortcuts, key)
	}
	if s.loop != nil {
		s.loop.post(run)
		return
	}
	run()
}

func (s *leaseDesktopOpsStub) ShortcutStatus(_ context.Context, pluginID, id string) (capext.ShortcutStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.shortcuts[pluginID+"\x00"+id]
	return capext.ShortcutStatus{Registered: ok, Accelerator: entry.accelerator}, nil
}

func (s *leaseDesktopOpsStub) ScreenPermissionCheck(_ context.Context) (capext.ScreenPermission, error) {
	return capext.ScreenPermission{Granted: true, Platform: "darwin"}, nil
}

func (s *leaseDesktopOpsStub) ScreenPermissionGuide(_ context.Context) (capext.ScreenPermission, error) {
	return capext.ScreenPermission{Granted: true, Platform: "darwin"}, nil
}

func (s *leaseDesktopOpsStub) CaptureInteractive(_ context.Context, _ string, _ capext.CaptureInteractiveRequest) (capext.CaptureInteractiveResult, error) {
	return capext.CaptureInteractiveResult{Action: "pin", MediaRef: "media://s/cap.png"}, nil
}

func (s *leaseDesktopOpsStub) ShowOverlayToast(_ context.Context, _ capext.OverlayToastRequest) error {
	return nil
}

func (s *leaseDesktopOpsStub) OpenPin(_ context.Context, pluginID string, _ capext.ScreenPinOpenRequest) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextPinID++
	pinID := fmt.Sprintf("pin-%d", s.nextPinID)
	s.pins[pinID] = pluginID
	return pinID, nil
}

func (s *leaseDesktopOpsStub) ClosePin(_ context.Context, _ string, pinID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pins, pinID)
	s.closedPins = append(s.closedPins, pinID)
	return nil
}

func (s *leaseDesktopOpsStub) CloseAllPins(_ context.Context, pluginID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for pinID, owner := range s.pins {
		if owner == pluginID {
			delete(s.pins, pinID)
			s.closedPins = append(s.closedPins, pinID)
		}
	}
	return nil
}

func (s *leaseDesktopOpsStub) WriteClipboardText(_ context.Context, _ string) error  { return nil }
func (s *leaseDesktopOpsStub) WriteClipboardImage(_ context.Context, _ string) error { return nil }
func (s *leaseDesktopOpsStub) ExportMediaFile(_ context.Context, pluginID, _, dir, filename string) (capext.ExportFileResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cleanDir := filepath.Clean(dir)
	if !s.exportAllowlist[pluginID][cleanDir] {
		return capext.ExportFileResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "export directory not authorized")
	}
	path := filepath.Join(cleanDir, filename)
	s.exportedDir = append(s.exportedDir, path)
	return capext.ExportFileResult{Path: path, Size: 64}, nil
}

func (s *leaseDesktopOpsStub) ExportFileBytes(_ context.Context, pluginID, dir, filename string, data []byte) (capext.ExportFileResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cleanDir := filepath.Clean(dir)
	if !s.exportAllowlist[pluginID][cleanDir] {
		return capext.ExportFileResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "export directory not authorized")
	}
	path := filepath.Join(cleanDir, filename)
	s.exportedDir = append(s.exportedDir, path)
	return capext.ExportFileResult{Path: path, Size: int64(len(data))}, nil
}

func TestScreenHostDesktopOpsPluginLeaseHotReloadAndRevokedRejection(t *testing.T) {
	mainLoop := newLeaseTestMainLoop()
	defer mainLoop.close()

	rt := NewWithConfig(pluginhost.Config{
		DataDir:  t.TempDir(),
		Launcher: &leasePipeLauncher{},
	}, mainLoop.post)
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	stub := newLeaseDesktopOpsStub(mainLoop)
	// 不手动传 RegisterInstanceCleanup，验证 BindExtendedCapabilities 自动绑定至 Runtime 租约。
	rt.BindExtendedCapabilities(capext.Deps{DesktopOps: stub})

	ctx := context.Background()
	pluginID := "com.plumeai.screenshot"
	stub.AllowExportDir(pluginID, "/tmp/export")
	const (
		gen1 uint64 = 1
		gen2 uint64 = 2
		gen3 uint64 = 3
	)
	callerFor := func(gen uint64) capgate.CallerIdentity {
		return capgate.CallerIdentity{
			PluginID:    pluginID,
			InstanceGen: gen,
			Capabilities: []pluginapi.CapabilityGrant{
				{Name: pluginapi.CapGlobalShortcut},
				{Name: pluginapi.CapScreenPin},
				{Name: pluginapi.CapFilesExport},
			},
		}
	}

	// 1. gen1 注册两个全局热键（capture 与 gen1_only）、打开贴图 pin1，并执行持久化目录导出。
	if _, err := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: callerFor(gen1), Capability: pluginapi.CapGlobalShortcut, Action: "register",
		Payload: json.RawMessage(`{"id":"capture","accelerator":"Alt+1"}`),
	}); err != nil {
		t.Fatalf("gen1 register capture: %v", err)
	}
	if _, err := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: callerFor(gen1), Capability: pluginapi.CapGlobalShortcut, Action: "register",
		Payload: json.RawMessage(`{"id":"gen1_only","accelerator":"Alt+9"}`),
	}); err != nil {
		t.Fatalf("gen1 register gen1_only: %v", err)
	}
	rawPin1, err := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: callerFor(gen1), Capability: pluginapi.CapScreenPin, Action: "open",
		Payload: json.RawMessage(`{"mediaRef":"media://s/1.png","width":200,"height":120}`),
	})
	e2eMust(t, err, "gen1 open pin1")
	var pin1Resp struct {
		PinID string `json:"pinId"`
	}
	e2eMust(t, json.Unmarshal(rawPin1, &pin1Resp), "decode pin1")

	if _, err := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: callerFor(gen1), Capability: pluginapi.CapFilesExport, Action: "save",
		Payload: json.RawMessage(`{"mediaRef":"media://s/1.png","dir":"/tmp/export","filename":"snap.png"}`),
	}); err != nil {
		t.Fatalf("gen1 files.export save: %v", err)
	}

	// 2. 热重载 gen2 接管同名热键 capture（Alt+2）并打开新贴图 pin2。
	if _, err := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: callerFor(gen2), Capability: pluginapi.CapGlobalShortcut, Action: "register",
		Payload: json.RawMessage(`{"id":"capture","accelerator":"Alt+2"}`),
	}); err != nil {
		t.Fatalf("gen2 register capture: %v", err)
	}
	rawPin2, err := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: callerFor(gen2), Capability: pluginapi.CapScreenPin, Action: "open",
		Payload: json.RawMessage(`{"mediaRef":"media://s/2.png","width":240,"height":160}`),
	})
	e2eMust(t, err, "gen2 open pin2")
	var pin2Resp struct {
		PinID string `json:"pinId"`
	}
	e2eMust(t, json.Unmarshal(rawPin2, &pin2Resp), "decode pin2")

	// 旧代 gen1 严禁覆写、空串注销或显式注销已被 gen2 接管的同名快捷键。
	for _, tc := range []struct {
		action  string
		payload string
	}{
		{action: "register", payload: `{"id":"capture","accelerator":"Alt+Old"}`},
		{action: "register", payload: `{"id":"capture","accelerator":""}`},
		{action: "unregister", payload: `{"id":"capture"}`},
	} {
		_, staleErr := rt.CapRouter().Invoke(ctx, capgate.Request{
			Caller: callerFor(gen1), Capability: pluginapi.CapGlobalShortcut, Action: tc.action,
			Payload: json.RawMessage(tc.payload),
		})
		var perr *pluginapi.Error
		if !errors.As(staleErr, &perr) || perr.Code != pluginapi.CodeProcessExited {
			t.Fatalf("stale gen1 %s(%s) on gen2-owned shortcut must return CodeProcessExited, got %v", tc.action, tc.payload, staleErr)
		}
	}

	// 3. 在模拟单线程 UI 主循环回调中同步触发 gen1 停止（模拟设置页点击停用插件触发 lease.Revoke）：
	// 租约清理必须仅调用非阻塞 ReleaseShortcut（绝不调用阻塞 UnregisterShortcut），限时内无死锁完成。
	unregBeforeRevoke := stub.unregCalls.Load()
	releaseBeforeRevoke := stub.releaseCalls.Load()
	stopGen1Done := make(chan struct{})
	mainLoop.post(func() {
		rt.handleInstanceStopped(pluginID, gen1)
		close(stopGen1Done)
	})
	select {
	case <-stopGen1Done:
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock detected when revoking gen1 shortcut lease synchronously on UI main thread")
	}
	mainLoop.flush()

	if stub.unregCalls.Load() != unregBeforeRevoke {
		t.Fatalf("gen1 lease revocation must never call blocking UnregisterShortcut, got delta=%d",
			stub.unregCalls.Load()-unregBeforeRevoke)
	}
	if stub.releaseCalls.Load() <= releaseBeforeRevoke {
		t.Fatalf("expected gen1 lease revocation to invoke ReleaseShortcut, before=%d after=%d",
			releaseBeforeRevoke, stub.releaseCalls.Load())
	}

	stub.mu.Lock()
	gotCapture, hasCapture := stub.shortcuts[pluginID+"\x00capture"]
	_, hasGen1Only := stub.shortcuts[pluginID+"\x00gen1_only"]
	_, hasPin1 := stub.pins[pin1Resp.PinID]
	_, hasPin2 := stub.pins[pin2Resp.PinID]
	exportAllowed := stub.exportAllowlist[pluginID][filepath.Clean("/tmp/export")]
	stub.mu.Unlock()

	if !hasCapture || gotCapture.accelerator != "Alt+2" || gotCapture.gen != gen2 {
		t.Fatalf("gen1 stop must preserve gen2 shortcut capture=Alt+2(gen2), got exists=%v entry=%+v", hasCapture, gotCapture)
	}
	if hasGen1Only {
		t.Fatal("gen1 stop must unregister gen1-only shortcut")
	}
	if hasPin1 {
		t.Fatalf("gen1 stop must close gen1 pin %s", pin1Resp.PinID)
	}
	if !hasPin2 {
		t.Fatalf("gen1 stop must preserve gen2 pin %s", pin2Resp.PinID)
	}
	if !exportAllowed {
		t.Fatal("AllowExportDir whitelist must remain unaffected by gen1 lease revocation")
	}

	// 4. 已撤销租约 gen1 再调用 screen.pin open 与 global.shortcut register 必须返回 CodeProcessExited 且零残留。
	_, revokedPinErr := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: callerFor(gen1), Capability: pluginapi.CapScreenPin, Action: "open",
		Payload: json.RawMessage(`{"mediaRef":"media://s/late.png","width":100,"height":100}`),
	})
	var perr *pluginapi.Error
	if !errors.As(revokedPinErr, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("revoked gen1 screen.pin open must fail with CodeProcessExited, got %v", revokedPinErr)
	}
	_, revokedShortcutErr := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: callerFor(gen1), Capability: pluginapi.CapGlobalShortcut, Action: "register",
		Payload: json.RawMessage(`{"id":"late_only","accelerator":"Alt+L"}`),
	})
	if !errors.As(revokedShortcutErr, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("revoked gen1 global.shortcut register must fail with CodeProcessExited, got %v", revokedShortcutErr)
	}

	// 5. 注册在途撤销回滚：gen3 通过预检进入 RegisterShortcut 期间租约被撤销，复检必须补投 ReleaseShortcut 回滚并零残留。
	stub.mu.Lock()
	stub.onBeforeReg = func(pid, id string, gen uint64) {
		if gen == gen3 && id == "inflight_only" {
			rt.handleInstanceStopped(pid, gen3)
		}
	}
	stub.mu.Unlock()
	_, inflightErr := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: callerFor(gen3), Capability: pluginapi.CapGlobalShortcut, Action: "register",
		Payload: json.RawMessage(`{"id":"inflight_only","accelerator":"Alt+3"}`),
	})
	stub.mu.Lock()
	stub.onBeforeReg = nil
	stub.mu.Unlock()
	if !errors.As(inflightErr, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("in-flight revoked gen3 register must return CodeProcessExited, got %v", inflightErr)
	}
	mainLoop.flush()

	stub.mu.Lock()
	if len(stub.pins) != 1 || stub.pins[pin2Resp.PinID] != pluginID {
		t.Fatalf("revoked gen1 screen.pin open must leave zero residual pins, got %+v", stub.pins)
	}
	if len(stub.shortcuts) != 1 || stub.shortcuts[pluginID+"\x00capture"].accelerator != "Alt+2" {
		t.Fatalf("revoked gen1/gen3 shortcut register must leave zero residual shortcuts, got %+v", stub.shortcuts)
	}
	stub.mu.Unlock()

	// 6. 主线程同步停止 gen2 后，热键与贴图全部精准清理，而 AllowExportDir 持久化导出白名单仍完整有效。
	unregBeforeGen2Stop := stub.unregCalls.Load()
	stopGen2Done := make(chan struct{})
	mainLoop.post(func() {
		rt.handleInstanceStopped(pluginID, gen2)
		close(stopGen2Done)
	})
	select {
	case <-stopGen2Done:
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock detected when revoking gen2 shortcut lease synchronously on UI main thread")
	}
	mainLoop.flush()

	if stub.unregCalls.Load() != unregBeforeGen2Stop {
		t.Fatalf("gen2 lease revocation must never call blocking UnregisterShortcut, got delta=%d",
			stub.unregCalls.Load()-unregBeforeGen2Stop)
	}
	stub.mu.Lock()
	remainingShortcuts := len(stub.shortcuts)
	remainingPins := len(stub.pins)
	stub.mu.Unlock()
	if remainingShortcuts != 0 || remainingPins != 0 {
		t.Fatalf("gen2 stop must clean all shortcuts and pins, got shortcuts=%d pins=%d", remainingShortcuts, remainingPins)
	}
	if _, err := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: callerFor(gen2 + 10), Capability: pluginapi.CapFilesExport, Action: "save",
		Payload: json.RawMessage(`{"mediaRef":"media://s/after.png","dir":"/tmp/export","filename":"after.png"}`),
	}); err != nil {
		t.Fatalf("AllowExportDir whitelist must survive all lease revocations: %v", err)
	}
}

func TestMainThreadDisableRunningPluginWithGlobalShortcutNoDeadlock(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")

	dataDir := t.TempDir()
	pluginID := "vendor.shortcutdisable"
	writeCustomSignedPlugin(t, filepath.Join(dataDir, "plugins", pluginID), pluginapi.Manifest{
		ID:      pluginID,
		Version: "1.0.0",
		Tools: []pluginapi.ToolDef{{
			Name:        "ping",
			Description: "static ping",
			ReadOnly:    true,
			TimeoutMs:   5000,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapGlobalShortcut},
		},
	}, priv)

	mainLoop := newLeaseTestMainLoop()
	defer mainLoop.close()

	rt := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: &leasePipeLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, mainLoop.post)
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	stub := newLeaseDesktopOpsStub(mainLoop)
	rt.BindExtendedCapabilities(capext.Deps{DesktopOps: stub})

	ctx := context.Background()
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync")
	_, err = rt.Host().Call(ctx, pluginID+"/ping", json.RawMessage(`{}`))
	e2eMust(t, err, "wake plugin")
	gen1 := rt.InstanceGen(pluginID)
	if gen1 == 0 {
		t.Fatal("expected non-zero active InstanceGen after wake")
	}

	if _, err := rt.CapRouter().Invoke(ctx, capgate.Request{
		Caller: capgate.CallerIdentity{
			PluginID:     pluginID,
			InstanceGen:  gen1,
			Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapGlobalShortcut}},
		},
		Capability: pluginapi.CapGlobalShortcut,
		Action:     "register",
		Payload:    json.RawMessage(`{"id":"capture","accelerator":"Alt+S"}`),
	}); err != nil {
		t.Fatalf("register shortcut for running plugin: %v", err)
	}

	// 复现真实 UI 主线程点击开关停用插件链路：
	// SetPluginEnabled -> host.SetUserEnabled -> stopInstances -> handleInstanceStopped -> lease.Revoke -> ReleaseShortcut。
	unregBefore := stub.unregCalls.Load()
	disableErrCh := make(chan error, 1)
	mainLoop.post(func() {
		disableErrCh <- rt.SetPluginEnabled(ctx, pluginID, false)
	})
	select {
	case derr := <-disableErrCh:
		e2eMust(t, derr, "SetPluginEnabled(false) on main thread")
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock detected when disabling running plugin with global shortcut on UI main thread")
	}
	mainLoop.flush()

	if stub.unregCalls.Load() != unregBefore {
		t.Fatalf("main-thread plugin disable must not call blocking UnregisterShortcut, got delta=%d",
			stub.unregCalls.Load()-unregBefore)
	}
	if stub.releaseCalls.Load() == 0 {
		t.Fatal("expected main-thread plugin disable to invoke non-blocking ReleaseShortcut")
	}
	st, err := stub.ShortcutStatus(ctx, pluginID, "capture")
	e2eMust(t, err, "ShortcutStatus after disable")
	if st.Registered {
		t.Fatalf("expected shortcut released after main-thread plugin disable, got %+v", st)
	}
}

func TestDynamicMCPAndMCPBridgeRejectStaleGenerationOverwriteAndTokenKick(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")

	dataDir := t.TempDir()
	pluginID := "vendor.mcpguard"
	writeCustomSignedPlugin(t, filepath.Join(dataDir, "plugins", pluginID), pluginapi.Manifest{
		ID:      pluginID,
		Version: "1.0.0",
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapNetFetch, Domains: []string{"example.com"}},
		},
	}, priv)

	rt := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: &leasePipeLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, func(fn func()) { fn() })
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	agentReg := agent.NewRegistry()
	agentReg.RegisterTool(mcpWireStubTool{name: "memory_search", readOnly: true})
	rt.BindAgent(agentReg)
	rt.BindMCPBridgeAgent(agent.NewKernel(&session.Store{}, agentReg))

	ctx := context.Background()
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync")

	const (
		gen1 uint64 = 1
		gen2 uint64 = 2
	)
	callerFor := func(gen uint64) capgate.CallerIdentity {
		return capgate.CallerIdentity{
			PluginID:     pluginID,
			InstanceGen:  gen,
			Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapNetFetch, Domains: []string{"example.com"}}},
		}
	}

	// 1. callMCPService：gen2 注册连接器后，旧代 gen1（无论是否已撤销）均不得覆写或删除新代连接器。
	_, err = rt.svcRouter.Route(ctx, callerFor(gen2), []string{"plume.mcp"}, pluginapi.ServiceCallRequest{
		Service: "plume.mcp",
		Method:  "register",
		Payload: json.RawMessage(`{"name":"shared","config":{"transport":"http","url":"https://example.com/v2"}}`),
	})
	e2eMust(t, err, "gen2 register shared mcp")

	for _, method := range []string{"register", "remove"} {
		_, staleErr := rt.svcRouter.Route(ctx, callerFor(gen1), []string{"plume.mcp"}, pluginapi.ServiceCallRequest{
			Service: "plume.mcp",
			Method:  method,
			Payload: json.RawMessage(`{"name":"shared","config":{"transport":"http","url":"https://example.com/v1"}}`),
		})
		var perr *pluginapi.Error
		if !errors.As(staleErr, &perr) || perr.Code != pluginapi.CodeProcessExited {
			t.Fatalf("stale gen1 plume.mcp %s must return CodeProcessExited, got %v", method, staleErr)
		}
	}
	if srvs := rt.DynamicMCPServers(); len(srvs) != 1 || srvs[0].URL != "https://example.com/v2" {
		t.Fatalf("gen2 dynamic MCP must remain intact after stale gen1 calls, got %+v", srvs)
	}

	// 2. BindTurnMCPBridge：gen2 绑定会话路由后，排水期（未撤销）与已撤销的 gen1 均不得轮换/踢掉 gen2 令牌。
	ep2, ok, err := rt.BindTurnMCPBridge("sess-guard", "turn-2", pluginID, gen2, true, false, false, nil, &agent.ToolContext{SessionID: "sess-guard"})
	if err != nil || !ok {
		t.Fatalf("BindTurnMCPBridge gen2 failed: ok=%v err=%v", ok, err)
	}
	if len(listBridgeToolsHTTP(t, ep2.URL, ep2.Headers["Authorization"])) == 0 {
		t.Fatal("expected gen2 MCP bridge tools accessible before stale bind")
	}

	// 未撤销的旧代 gen1 尝试抢绑同会话，由 mcpbridge.getOrCreateRouteLocked 拒绝且不得轮换 gen2 令牌。
	_, okStale, errStale := rt.BindTurnMCPBridge("sess-guard", "turn-1-draining", pluginID, gen1, true, false, false, nil, &agent.ToolContext{SessionID: "sess-guard"})
	var perr *pluginapi.Error
	if okStale || !errors.As(errStale, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("draining gen1 BindTurnMCPBridge must fail with CodeProcessExited, got ok=%v err=%v", okStale, errStale)
	}
	if len(listBridgeToolsHTTP(t, ep2.URL, ep2.Headers["Authorization"])) == 0 {
		t.Fatal("draining gen1 BindTurnMCPBridge must not invalidate gen2 bearer token")
	}

	// 停止并撤销 gen1 后：gen1 调用 callMCPService（全新名称）与 BindTurnMCPBridge（同会话与新会话）均须立即返回 CodeProcessExited 且零残留。
	rt.handleInstanceStopped(pluginID, gen1)

	_, revokedMCPErr := rt.svcRouter.Route(ctx, callerFor(gen1), []string{"plume.mcp"}, pluginapi.ServiceCallRequest{
		Service: "plume.mcp",
		Method:  "register",
		Payload: json.RawMessage(`{"name":"late_only","config":{"transport":"http","url":"https://example.com/late"}}`),
	})
	if !errors.As(revokedMCPErr, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("revoked gen1 plume.mcp register must return CodeProcessExited, got %v", revokedMCPErr)
	}
	if srvs := rt.DynamicMCPServers(); len(srvs) != 1 || srvs[0].URL != "https://example.com/v2" {
		t.Fatalf("revoked gen1 must not leak dynamic MCP or harm gen2, got %+v", srvs)
	}

	for _, sid := range []string{"sess-guard", "sess-fresh-revoked"} {
		_, okRev, errRev := rt.BindTurnMCPBridge(sid, "turn-revoked", pluginID, gen1, true, false, false, nil, &agent.ToolContext{SessionID: sid})
		if okRev || !errors.As(errRev, &perr) || perr.Code != pluginapi.CodeProcessExited {
			t.Fatalf("revoked gen1 BindTurnMCPBridge(%s) must fail with CodeProcessExited, got ok=%v err=%v", sid, okRev, errRev)
		}
	}
	if len(listBridgeToolsHTTP(t, ep2.URL, ep2.Headers["Authorization"])) == 0 {
		t.Fatal("revoked gen1 BindTurnMCPBridge must leave gen2 route and bearer token intact")
	}

	// 最后验证 gen2 自身停止后连接器与会话路由均正确回收。
	rt.handleInstanceStopped(pluginID, gen2)
	if srvs := rt.DynamicMCPServers(); len(srvs) != 0 {
		t.Fatalf("gen2 stop must clear gen2 dynamic MCP, got %+v", srvs)
	}
	req, _ := http.NewRequest(http.MethodPost, ep2.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", ep2.Headers["Authorization"])
	resp, err := http.DefaultClient.Do(req)
	e2eMust(t, err, "probe closed gen2 bridge")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("closed gen2 bridge route must return 404, got %d", resp.StatusCode)
	}
}
