// engines_wire_test.go 验证 Runtime 的 v2.1 协议协商、process.stdio 能力自动挂载与白名单克隆、
// 实例退出与 Runtime.Close 自动收割受控子进程，以及 BindTurnToolContext/UnbindTurnToolContext 与审批/人工提问联调。
package pluginruntime

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/providers"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/plugin/runtime/procstdio"
)

const engineWiringHelperEnv = "PLUME_ENGINE_WIRING_HELPER"

// TestEngineWiringHelperProcess 自复用测试二进制作为跨平台受控子进程，不依赖外部 Shell 或脚本解释器。
func TestEngineWiringHelperProcess(t *testing.T) {
	if os.Getenv(engineWiringHelperEnv) != "hold" {
		return
	}
	if _, err := os.Stdout.Write([]byte("READY\n")); err != nil {
		os.Exit(11)
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		os.Exit(12)
	}
	os.Exit(0)
}

func makeEngineWiringHelperBin(t *testing.T, name string) string {
	t.Helper()
	exe, err := os.Executable()
	e2eMust(t, err, "os.Executable")
	if runtime.GOOS == "windows" {
		dst := filepath.Join(t.TempDir(), name+".exe")
		data, rerr := os.ReadFile(exe)
		e2eMust(t, rerr, "read test binary")
		e2eMust(t, os.WriteFile(dst, data, 0o700), "write helper copy")
		return dst
	}
	dst := filepath.Join(t.TempDir(), name)
	e2eMust(t, os.Symlink(exe, dst), "symlink helper binary")
	return dst
}

type engineWireChild struct {
	pluginID  string
	pid       int
	stdinR    *io.PipeReader
	stdinW    *io.PipeWriter
	stdoutR   *io.PipeReader
	stdoutW   *io.PipeWriter
	stderrR   *io.PipeReader
	stderrW   *io.PipeWriter
	writeMu   sync.Mutex
	doneCh    chan struct{}
	stopOnce  sync.Once
	reqSeq    atomic.Uint64
	pendingMu sync.Mutex
	pending   map[string]chan pluginapi.Envelope
}

func (c *engineWireChild) PID() int              { return c.pid }
func (c *engineWireChild) Stdin() io.WriteCloser { return c.stdinW }
func (c *engineWireChild) Stdout() io.ReadCloser { return c.stdoutR }
func (c *engineWireChild) Stderr() io.ReadCloser { return c.stderrR }
func (c *engineWireChild) Wait() error           { <-c.doneCh; return nil }
func (c *engineWireChild) Kill() error {
	c.stopOnce.Do(func() {
		_ = c.stdinR.Close()  // 模拟进程退出关闭输入端
		_ = c.stdoutW.Close() // 模拟进程退出关闭输出端
		_ = c.stderrW.Close() // 模拟进程退出关闭错误端
	})
	return nil
}

func (c *engineWireChild) writeFrame(env pluginapi.Envelope) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return pluginapi.WriteFrame(c.stdoutW, env)
}

func (c *engineWireChild) callCapability(capName pluginapi.Capability, action, callID, sessionID string, payload any) (pluginapi.Envelope, error) {
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return pluginapi.Envelope{}, err
	}
	rawBody, err := json.Marshal(pluginapi.CapabilityRequest{
		Capability: capName, Action: action, CallID: callID, SessionID: sessionID, Payload: rawPayload,
	})
	if err != nil {
		return pluginapi.Envelope{}, err
	}
	reqID := pluginapi.FormatRequestID('p', c.reqSeq.Add(1))
	respCh := make(chan pluginapi.Envelope, 1)
	c.pendingMu.Lock()
	c.pending[reqID] = respCh
	c.pendingMu.Unlock()
	if err := c.writeFrame(pluginapi.Envelope{
		V: pluginapi.ProtocolVersion, Kind: pluginapi.KindRequest, ID: reqID,
		Op: pluginapi.OpCapabilityRequest, TimeoutMs: 5000, Body: rawBody,
	}); err != nil {
		return pluginapi.Envelope{}, err
	}
	select {
	case resp := <-respCh:
		return resp, nil
	case <-time.After(4 * time.Second):
		return pluginapi.Envelope{}, errors.New("timed out waiting for capability response")
	}
}

type engineWireLauncher struct {
	nextPID       atomic.Int32
	mu            sync.Mutex
	selectedAPI   map[string]pluginapi.Version
	children      map[string]*engineWireChild
	stdioEventsCh chan pluginapi.ProcessStdioEvent
	cancelCh      chan pluginapi.EngineTurnCancelBody
	turnHandler   func(ch *engineWireChild, req pluginapi.EngineTurnRequest) (pluginapi.EngineTurnResult, error)
}

func newEngineWireLauncher() *engineWireLauncher {
	return &engineWireLauncher{
		selectedAPI:   make(map[string]pluginapi.Version),
		children:      make(map[string]*engineWireChild),
		stdioEventsCh: make(chan pluginapi.ProcessStdioEvent, 32),
		cancelCh:      make(chan pluginapi.EngineTurnCancelBody, 8),
	}
}

func (l *engineWireLauncher) Available() bool { return true }

func (l *engineWireLauncher) Launch(_ context.Context, img pluginhost.VerifiedImage, _ pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	ch := &engineWireChild{
		pluginID: img.PluginID, pid: int(400000 + l.nextPID.Add(1)),
		stdinR: stdinR, stdinW: stdinW, stdoutR: stdoutR, stdoutW: stdoutW,
		stderrR: stderrR, stderrW: stderrW, doneCh: make(chan struct{}),
		pending: make(map[string]chan pluginapi.Envelope),
	}
	l.mu.Lock()
	l.children[img.PluginID] = ch
	l.mu.Unlock()
	go l.serveChild(ch)
	return ch, nil
}

func (l *engineWireLauncher) child(pluginID string) *engineWireChild {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.children[pluginID]
}

func (l *engineWireLauncher) serveChild(ch *engineWireChild) {
	defer func() {
		_ = ch.Kill() // 循环退出时确保全部管道关闭
		close(ch.doneCh)
	}()
	br := bufio.NewReaderSize(ch.stdinR, 64*1024)
	for {
		env, err := pluginapi.ReadFrame(br)
		if err != nil {
			return
		}
		switch env.Kind {
		case pluginapi.KindResponse:
			ch.pendingMu.Lock()
			waiter := ch.pending[env.ID]
			delete(ch.pending, env.ID)
			ch.pendingMu.Unlock()
			if waiter != nil {
				waiter <- env
			}
		case pluginapi.KindNotify:
			l.handleNotify(env)
		case pluginapi.KindRequest:
			if env.Op == pluginapi.OpShutdown {
				_ = ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{}`)}) // 关闭应答忽略断管
				return
			}
			go l.handleRequest(ch, env)
		}
	}
}

func (l *engineWireLauncher) handleNotify(env pluginapi.Envelope) {
	switch env.Op {
	case pluginapi.OpProcessStdioEvent:
		if ev, err := pluginapi.DecodeProcessStdioEvent(env.Body); err == nil {
			select {
			case l.stdioEventsCh <- ev:
			default:
			}
		}
	case pluginapi.OpEngineTurnCancel:
		if body, err := pluginapi.DecodeEngineTurnCancelBody(env.Body); err == nil {
			select {
			case l.cancelCh <- body:
			default:
			}
		}
	}
}

func (l *engineWireLauncher) handleRequest(ch *engineWireChild, env pluginapi.Envelope) {
	replyOK := func(body any) {
		if raw, err := json.Marshal(body); err == nil {
			_ = ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: raw}) // 测试替身断管忽略写错
		}
	}
	switch env.Op {
	case pluginapi.OpHello:
		req, err := pluginapi.DecodeHelloRequest(env.Body)
		if err != nil {
			return
		}
		sel, err := pluginapi.Negotiate(req.API, pluginapi.V2_3Range)
		if err != nil {
			return
		}
		l.mu.Lock()
		l.selectedAPI[ch.pluginID] = sel
		l.mu.Unlock()
		replyOK(pluginapi.HelloResponse{
			PluginID: req.PluginID, PluginVersion: req.PluginVersion,
			ManifestSHA256: req.ManifestSHA256, Selected: sel, Nonce: req.Nonce,
		})
	case pluginapi.OpPing:
		replyOK(map[string]any{})
	case pluginapi.OpEngineModels:
		replyOK(pluginapi.EngineModelsResponse{
			Models: []pluginapi.EngineModel{{EngineID: "coder", ModelID: "coder-1", Name: "Coder 1", SupportsTools: true}},
		})
	case pluginapi.OpEngineTurnStart:
		req, err := pluginapi.DecodeEngineTurnRequest(env.Body)
		if err != nil {
			return
		}
		l.mu.Lock()
		fn := l.turnHandler
		l.mu.Unlock()
		if fn == nil {
			replyOK(pluginapi.EngineTurnResult{StopReason: "done"})
			return
		}
		res, err := fn(ch, req)
		if err != nil {
			_ = ch.writeFrame(pluginapi.Envelope{
				V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID,
				OK: pluginapi.BoolPtr(false), Error: pluginapi.NewError(pluginapi.CodeHandlerError, err.Error()),
			}) // 测试替身断管忽略写错
			return
		}
		replyOK(res)
	case pluginapi.OpEngineTurnSteer:
		if req, err := pluginapi.DecodeEngineTurnSteerRequest(env.Body); err == nil {
			replyOK(pluginapi.EngineTurnSteerResponse{Accepted: true, Message: "steered:" + req.Text})
		}
	}
}

func setupEngineWireRuntime(t *testing.T, pluginID, helperBinName string) (*Runtime, *engineWireLauncher, *providers.Registry) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "keygen")
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "plugins", pluginID)
	target := pluginhost.CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	binBytes := []byte("engine-wire-stub-" + pluginID)
	sum := sha256.Sum256(binBytes)
	fullArt := filepath.Join(dir, filepath.FromSlash(artPath))
	e2eMust(t, os.MkdirAll(filepath.Dir(fullArt), 0o700), "mkdir artifact")
	e2eMust(t, os.WriteFile(fullArt, binBytes, 0o700), "write artifact")

	m := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion, ID: pluginID, Version: "1.0.0",
		DisplayName: pluginID, API: pluginapi.V2_3Range, Runtime: pluginapi.RuntimeNativeBin,
		Artifacts: map[string]pluginapi.Artifact{target: {Path: artPath, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(binBytes))}},
		Engines:   []pluginapi.EngineDecl{{ID: "coder", DisplayName: "Coder Engine"}},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapProcessStdio, Binaries: []string{helperBinName}},
			{Name: pluginapi.CapApprovalRequest}, {Name: pluginapi.CapHumanRequest},
		},
	}
	e2eMust(t, m.Validate(), "validate v2.1 manifest")
	raw, err := json.Marshal(m)
	e2eMust(t, err, "marshal manifest")
	e2eMust(t, os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600), "write manifest.json")
	sig, err := pluginhost.SignManifest(raw, "k1", priv)
	e2eMust(t, err, "sign manifest")
	e2eMust(t, os.WriteFile(filepath.Join(dir, "manifest.sig"), sig, 0o600), "write manifest.sig")

	launcher := newEngineWireLauncher()
	rt := NewWithConfig(pluginhost.Config{
		DataDir: dataDir, Launcher: launcher,
		TrustPolicy: pluginhost.TrustPolicy{Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}}},
	}, nil)
	t.Cleanup(func() { _ = rt.Close(context.Background()) }) // 测试收尾释放运行时资源

	reg := providers.NewRegistry(nil)
	rt.BindProviderRegistry(reg)
	e2eMust(t, rt.RefreshAndSync(context.Background()), "RefreshAndSync")
	return rt, launcher, reg
}

func TestEngineWiringProcStdioRoutingAndInstanceCloseCleanup(t *testing.T) {
	const pluginID, helperName = "vendor.engine-proc", "mock-engine-cli"
	helperPath := makeEngineWiringHelperBin(t, helperName)
	rt, launcher, reg := setupEngineWireRuntime(t, pluginID, helperName)

	// 1. 验证外部引擎注册至一等公民 AgentRegistry 且不再向 providers.Registry 注入假供应商。
	provID := extproviders.AgentID(pluginID, "coder")
	if gotPID, gotEID, ok := rt.ResolveEngineProvider(provID); !ok || gotPID != pluginID || gotEID != "coder" {
		t.Fatalf("ResolveEngineProvider(%q) = (%q, %q, %v)", provID, gotPID, gotEID, ok)
	}
	if len(reg.Providers()) != 0 {
		t.Fatalf("AgentRegistry must not inject fake engine providers into providers.Registry, got %+v", reg.Providers())
	}
	info, ok := rt.AgentRegistry().FindAgent(provID)
	if !ok || info.PluginID != pluginID || info.EngineID != "coder" {
		t.Fatalf("expected agent %q in AgentRegistry, got ok=%v info=%+v", provID, ok, info)
	}
	if models := rt.AgentRegistry().ModelsForAgent(provID); len(models) != 1 || models[0].Model.ModelID != "coder-1" {
		t.Fatalf("expected engine model fetched via AgentRegistry, got %+v", models)
	}
	launcher.mu.Lock()
	sel := launcher.selectedAPI[pluginID]
	launcher.mu.Unlock()
	if sel.Major != 2 || sel.Minor != 3 {
		t.Fatalf("expected negotiated protocol 2.3, got %s", sel.String())
	}

	// 2. 验证 InvokeCapability 克隆 Binaries 白名单（白名单内放行，白名单外拒绝）。
	ctx := context.Background()
	resolveOK, err := json.Marshal(procstdio.ResolveRequest{Binary: helperName, OverridePath: helperPath})
	e2eMust(t, err, "marshal resolve req")
	rawRes, err := rt.InvokeCapability(ctx, pluginID, pluginapi.CapProcessStdio, "resolve", "", resolveOK)
	e2eMust(t, err, "process.stdio resolve allowed binary")
	var res procstdio.ResolveResult
	e2eMust(t, json.Unmarshal(rawRes, &res), "unmarshal resolve result")
	if !res.Found || res.Path != helperPath {
		t.Fatalf("unexpected resolve result: %+v", res)
	}

	resolveDeny, err := json.Marshal(procstdio.ResolveRequest{Binary: "unlisted-cli"})
	e2eMust(t, err, "marshal denied resolve req")
	_, err = rt.InvokeCapability(ctx, pluginID, pluginapi.CapProcessStdio, "resolve", "", resolveDeny)
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("expected CodePermissionDenied for unlisted binary, got %v", err)
	}

	// 3. 插件进程经 capability.request spawn 受控子进程，并通过 process.stdio_event 收到 stdout。
	ch := launcher.child(pluginID)
	if ch == nil {
		t.Fatal("expected running plugin child after engine.models cold start")
	}
	spawnEnv, err := ch.callCapability(pluginapi.CapProcessStdio, "spawn", "", "", procstdio.SpawnRequest{
		Binary: helperName, OverridePath: helperPath,
		Args: []string{"-test.run=^TestEngineWiringHelperProcess$"},
		Env:  map[string]string{engineWiringHelperEnv: "hold"}, SandboxMode: procstdio.SandboxModeWorkspaceWrite,
	})
	e2eMust(t, err, "plugin capability process.stdio/spawn")
	if spawnEnv.Error != nil && spawnEnv.Error.Code == pluginapi.CodeIsolationUnavailable {
		t.Skipf("OS isolation backend unavailable in current environment: %s", spawnEnv.Error.Message)
	}
	if spawnEnv.OK == nil || !*spawnEnv.OK || rt.ProcStdio().ActiveCount(pluginID) != 1 {
		t.Fatalf("unexpected spawn result ok=%v err=%+v active=%d", spawnEnv.OK, spawnEnv.Error, rt.ProcStdio().ActiveCount(pluginID))
	}

	var gotStdout string
	deadline := time.After(3 * time.Second)
	for !strings.Contains(gotStdout, "READY") {
		select {
		case ev := <-launcher.stdioEventsCh:
			if ev.Kind == "stdout" {
				b, derr := base64.StdEncoding.DecodeString(ev.DataBase64)
				e2eMust(t, derr, "decode stdout base64")
				gotStdout += string(b)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for process.stdio_event READY, got=%q", gotStdout)
		}
	}

	// 4. 模拟插件进程退出，验证 Host.OnInstanceStopped 自动调用 procMgr.CloseInstance 回收子进程。
	e2eMust(t, ch.Kill(), "kill plugin instance")
	e2eWaitUntil(t, 3*time.Second, "procstdio subprocess reaped on instance close", func() bool {
		return rt.ProcStdio().ActiveCount(pluginID) == 0
	})
}

func TestEngineWiringTurnExecutionSteerCancelAndToolContextCapabilities(t *testing.T) {
	const pluginID, helperName = "vendor.engine-turn", "mock-engine-cli"
	rt, launcher, _ := setupEngineWireRuntime(t, pluginID, helperName)
	turnStarted, releaseTurn, capErrCh := make(chan struct{}), make(chan struct{}), make(chan error, 1)

	launcher.mu.Lock()
	launcher.turnHandler = func(ch *engineWireChild, req pluginapi.EngineTurnRequest) (pluginapi.EngineTurnResult, error) {
		evBody, err := json.Marshal(pluginapi.EngineTurnEvent{TurnID: req.TurnID, SessionID: req.SessionID, Kind: "thinking", Text: "plan..."})
		if err != nil {
			return pluginapi.EngineTurnResult{}, err
		}
		if err := ch.writeFrame(pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpEngineTurnEvent, Body: evBody}); err != nil {
			return pluginapi.EngineTurnResult{}, err
		}
		appResp, err := ch.callCapability(pluginapi.CapApprovalRequest, "request", req.TurnID, req.SessionID, map[string]any{
			"op": "confirm", "title": "Approve Deploy", "description": "Run deployment step", "plugin": "plume.core",
		})
		if err != nil || appResp.OK == nil || !*appResp.OK {
			capErrCh <- errors.New("approval.request failed")
			return pluginapi.EngineTurnResult{}, errors.New("approval.request failed")
		}
		humanResp, err := ch.callCapability(pluginapi.CapHumanRequest, "ask", req.TurnID, req.SessionID, map[string]any{"question": "Proceed with migration?"})
		if err != nil || humanResp.OK == nil || !*humanResp.OK {
			capErrCh <- errors.New("human.request failed")
			return pluginapi.EngineTurnResult{}, errors.New("human.request failed")
		}
		var capRes pluginapi.CapabilityResult
		if err := json.Unmarshal(humanResp.Body, &capRes); err != nil || !strings.Contains(string(capRes.Data), `"yes-proceed"`) {
			return pluginapi.EngineTurnResult{}, errors.New("unexpected human answer")
		}
		close(turnStarted)
		<-releaseTurn
		return pluginapi.EngineTurnResult{
			StopReason: "done", Text: "final answer", Thinking: "plan...",
			InputTokens: 100, OutputTokens: 50, CacheReadTokens: 20, CacheWriteTokens: 5,
		}, nil
	}
	launcher.mu.Unlock()

	var approvedPlugin, askedQuestion string
	tc := &agent.ToolContext{
		SessionID: "sess-turn-1", TurnID: "turn-wire-1", CallID: "turn-wire-1",
		HumanRequester: func(_ context.Context, req workflow.HumanRequest) (workflow.HumanResponse, error) {
			askedQuestion = req.Title
			return workflow.HumanResponse{Payload: json.RawMessage(`{"answer":"yes-proceed"}`)}, nil
		},
	}
	tc.SetApprover(func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		approvedPlugin = req.Plugin
		return agent.DecisionAllowOnce, nil
	})
	rt.BindTurnToolContext("turn-wire-1", pluginID, "coder", 0, tc)

	var (
		evMu   sync.Mutex
		events []pluginapi.EngineTurnEvent
	)
	type turnOutcome struct {
		out pluginapi.EngineTurnResult
		err error
	}
	doneCh := make(chan turnOutcome, 1)
	go func() {
		out, err := rt.RunEngineTurn(context.Background(), pluginID, pluginapi.EngineTurnRequest{
			TurnID: "turn-wire-1", SessionID: "sess-turn-1", EngineID: "coder", ModelID: "coder-1", Text: "ship feature",
			Attachments: []pluginapi.MediaRef{{URI: "media://att-1", MimeType: "image/png", Alt: "screen.png"}},
		}, func(ev pluginapi.EngineTurnEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		})
		doneCh <- turnOutcome{out: out, err: err}
	}()

	select {
	case err := <-capErrCh:
		t.Fatalf("capability inside turn failed: %v", err)
	case <-turnStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for turn capabilities")
	}

	accepted, msg, err := rt.SteerEngineTurn(context.Background(), pluginID, pluginapi.EngineTurnSteerRequest{
		TurnID: "turn-wire-1", SessionID: "sess-turn-1", EngineID: "coder", Text: "add docs",
	})
	e2eMust(t, err, "SteerEngineTurn")
	if !accepted || msg != "steered:add docs" {
		t.Fatalf("unexpected SteerEngineTurn result: accepted=%v msg=%q", accepted, msg)
	}
	e2eMust(t, rt.CancelEngineTurn(pluginID, "turn-wire-1", "sess-turn-1", "user_abort"), "CancelEngineTurn")
	select {
	case cancelBody := <-launcher.cancelCh:
		if cancelBody.TurnID != "turn-wire-1" || cancelBody.Reason != "user_abort" {
			t.Fatalf("unexpected engine.turn_cancel body: %+v", cancelBody)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for engine.turn_cancel notify")
	}

	close(releaseTurn)
	outcome := <-doneCh
	e2eMust(t, outcome.err, "RunEngineTurn")
	if outcome.out.StopReason != "done" || outcome.out.Text != "final answer" ||
		outcome.out.InputTokens != 100 || outcome.out.OutputTokens != 50 ||
		outcome.out.CacheReadTokens != 20 || outcome.out.CacheWriteTokens != 5 {
		t.Fatalf("unexpected EngineTurnResult: %+v", outcome.out)
	}
	wantNS := agent.FormatPluginGrantNamespace(pluginID, "coder")
	if approvedPlugin != wantNS || askedQuestion != "Proceed with migration?" {
		t.Fatalf("unexpected tool context dispatch: approvedPlugin=%q (want %q) askedQuestion=%q", approvedPlugin, wantNS, askedQuestion)
	}
	evMu.Lock()
	gotEvents := append([]pluginapi.EngineTurnEvent(nil), events...)
	evMu.Unlock()
	if len(gotEvents) != 1 || gotEvents[0].Kind != "thinking" || gotEvents[0].Text != "plan..." {
		t.Fatalf("unexpected streamed EngineTurnEvents: %+v", gotEvents)
	}

	// UnbindTurnToolContext 后，旧 turnID 发起 approval.request / human.request 必须拒绝。
	rt.UnbindTurnToolContext("turn-wire-1")
	ch := launcher.child(pluginID)
	afterApp, err := ch.callCapability(pluginapi.CapApprovalRequest, "request", "turn-wire-1", "sess-turn-1", map[string]any{"op": "confirm", "title": "After Unbind"})
	e2eMust(t, err, "call approval after unbind")
	if afterApp.OK != nil && *afterApp.OK {
		t.Fatal("approval.request must fail after UnbindTurnToolContext")
	}
	afterHuman, err := ch.callCapability(pluginapi.CapHumanRequest, "ask", "turn-wire-1", "sess-turn-1", map[string]any{"question": "After Unbind?"})
	e2eMust(t, err, "call human after unbind")
	if afterHuman.OK != nil && *afterHuman.OK {
		t.Fatal("human.request must fail after UnbindTurnToolContext")
	}
}

func TestEngineWiringDisableAndRuntimeCloseReapProcStdio(t *testing.T) {
	const pluginID, helperName = "vendor.engine-close", "mock-engine-cli"
	helperPath := makeEngineWiringHelperBin(t, helperName)
	rt, _, reg := setupEngineWireRuntime(t, pluginID, helperName)

	changedCh := make(chan string, 8)
	rt.SetProvidersChangedCallback(func(id string) { changedCh <- id })

	ctx := context.Background()
	spawnPayload, err := json.Marshal(procstdio.SpawnRequest{
		Binary: helperName, OverridePath: helperPath,
		Args: []string{"-test.run=^TestEngineWiringHelperProcess$"},
		Env:  map[string]string{engineWiringHelperEnv: "hold"}, SandboxMode: procstdio.SandboxModeWorkspaceWrite,
	})
	e2eMust(t, err, "marshal spawn")

	// 1. 停用插件时同步注销引擎、触发 providersChanged 回调并回收该插件受控子进程。
	_, err = rt.InvokeCapability(ctx, pluginID, pluginapi.CapProcessStdio, "spawn", "", spawnPayload)
	var isoErr *pluginapi.Error
	if errors.As(err, &isoErr) && isoErr.Code == pluginapi.CodeIsolationUnavailable {
		t.Skipf("OS isolation backend unavailable in current environment: %s", isoErr.Message)
	}
	e2eMust(t, err, "spawn before disable")
	e2eMust(t, rt.SetPluginEnabled(ctx, pluginID, false), "disable engine plugin")
	provID := extproviders.AgentID(pluginID, "coder")
	_, stillRegistered := rt.AgentRegistry().FindAgent(provID)
	if rt.ProcStdio().ActiveCount(pluginID) != 0 || stillRegistered || len(reg.Providers()) != 0 {
		t.Fatalf("expected cleanup on disable: active=%d registered=%v providers=%+v", rt.ProcStdio().ActiveCount(pluginID), stillRegistered, reg.Providers())
	}
	select {
	case id := <-changedCh:
		if id != pluginID {
			t.Fatalf("expected providersChanged for %q, got %q", pluginID, id)
		}
	case <-time.After(time.Second):
		t.Fatal("expected SetProvidersChangedCallback fired on engine disable")
	}

	// 2. 重启插件后再次 spawn，调用 Runtime.Close 验证 procMgr.CloseAll() 零残留并拒绝后续 spawn。
	e2eMust(t, rt.SetPluginEnabled(ctx, pluginID, true), "re-enable engine plugin")
	_, err = rt.InvokeCapability(ctx, pluginID, pluginapi.CapProcessStdio, "spawn", "", spawnPayload)
	e2eMust(t, err, "spawn before close")
	if rt.ProcStdio().ActiveCount("") != 1 {
		t.Fatalf("expected 1 global active child before Close, got %d", rt.ProcStdio().ActiveCount(""))
	}
	e2eMust(t, rt.Close(ctx), "Runtime.Close")
	if rt.ProcStdio().ActiveCount("") != 0 {
		t.Fatalf("expected 0 global active children after Runtime.Close, got %d", rt.ProcStdio().ActiveCount(""))
	}
	if _, err := rt.ProcStdio().Spawn(ctx, pluginID, procstdio.SpawnRequest{
		Binary: helperName, OverridePath: helperPath, SandboxMode: procstdio.SandboxModeNone,
	}); err == nil {
		t.Fatal("expected procstdio.Manager closed after Runtime.Close")
	}
}

func TestEngineWiringCapExtAgentsInjectionAndPerPluginSessionStoreClear(t *testing.T) {
	const pluginID, otherPluginID, helperName = "vendor.engine-capext", "vendor.other-plug", "mock-engine-cli"
	rt, _, _ := setupEngineWireRuntime(t, pluginID, helperName)

	// 1. BindExtendedCapabilities 未显式填 deps.Agents 时自动注入 rt.AgentRegistry()，使 engine.list 立即生效。
	rt.BindExtendedCapabilities(capext.Deps{})
	var listed []capext.EngineListItem
	for _, a := range rt.AgentRegistry().ListAgents() {
		listed = append(listed, capext.EngineListItem{ID: a.ID, PluginID: a.PluginID})
	}
	if len(listed) != 2 || listed[0].ID != extproviders.DefaultHarnessID || listed[1].PluginID != pluginID {
		t.Fatalf("expected builtin + external agent in AgentRegistry, got %+v", listed)
	}
	raw, err := rt.CapRouter().Invoke(context.Background(), capgate.Request{
		Caller:     capgate.CallerIdentity{PluginID: pluginID, Capabilities: []pluginapi.CapabilityGrant{{Name: capext.CapEngineList}}},
		Capability: capext.CapEngineList,
		Action:     "list",
	})
	e2eMust(t, err, "capext engine.list")
	var listResp struct {
		Agents []capext.EngineListItem `json:"agents"`
	}
	e2eMust(t, json.Unmarshal(raw, &listResp), "unmarshal engine.list")
	if len(listResp.Agents) != 2 || listResp.Agents[0].ID != extproviders.DefaultHarnessID || listResp.Agents[1].PluginID != pluginID {
		t.Fatalf("unexpected engine.list result: %+v", listResp.Agents)
	}

	// 2. ClearPluginSessionStoreForPlugin 仅删除目标插件的 session-store 文件并仅通知该插件，不误删同会话其他插件数据。
	_ = rt.AgentRegistry().ModelsForAgent(extproviders.AgentID(pluginID, "coder"))
	sid := "sess-scoped-clear-1"
	p1File := filepath.Join(rt.dataDir, "plugin-data", pluginID, "session-store", sid+".json")
	p2File := filepath.Join(rt.dataDir, "plugin-data", otherPluginID, "session-store", sid+".json")
	e2eMust(t, os.MkdirAll(filepath.Dir(p1File), 0o700), "mkdir p1")
	e2eMust(t, os.MkdirAll(filepath.Dir(p2File), 0o700), "mkdir p2")
	e2eMust(t, os.WriteFile(p1File, []byte(`{"remote":"r1"}`), 0o600), "write p1")
	e2eMust(t, os.WriteFile(p2File, []byte(`{"remote":"r2"}`), 0o600), "write p2")

	var synced []string
	var syncMu sync.Mutex
	rt.mu.Lock()
	rt.stateSyncFn = func(_ context.Context, pid string, body pluginapi.StateSyncBody) error {
		syncMu.Lock()
		synced = append(synced, pid+":"+body.Scope+":"+body.SessionID)
		syncMu.Unlock()
		return nil
	}
	rt.mu.Unlock()

	e2eMust(t, rt.ClearPluginSessionStoreForPlugin(context.Background(), pluginID, sid), "ClearPluginSessionStoreForPlugin")
	if _, err := os.Stat(p1File); !os.IsNotExist(err) {
		t.Fatalf("target plugin session store file must be removed, err=%v", err)
	}
	if _, err := os.Stat(p2File); err != nil {
		t.Fatalf("other plugin session store file must remain intact, err=%v", err)
	}
	e2eWaitUntil(t, 2*time.Second, "state.sync fired only for target plugin", func() bool {
		syncMu.Lock()
		defer syncMu.Unlock()
		return len(synced) == 1 && synced[0] == pluginID+":sessionStore:"+sid
	})
}
