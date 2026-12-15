// e2e_v2_test.go 提供 Go v2 原生二进制与 Node 24 单文件 + HTML 双轨真实外部插件进程的端到端集成测试。
package pluginruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/storage/vault"
	pluginhost "plume/internal/plugin/host"
	pluginsandbox "plume/internal/plugin/sandbox"
)

const e2eGoPluginMainSrc = `package main
import ("context"; "encoding/json"; "fmt"; "os"; "github.com/wJiaaa/plume/pkg/pluginapi"; "github.com/wJiaaa/plume/pkg/pluginsdk"; "github.com/wJiaaa/plume/pkg/uischema")
func main() {
	if os.Getenv("E2E_WARMUP") == "1" { return }
	srv := pluginsdk.NewV2(pluginapi.Identity{ID: "com.e2e.gov2", Version: "1.0.0", API: pluginapi.V2_0Range})
	must(srv.Tool("run_flow", json.RawMessage(` + "`" + `{"type":"object","additionalProperties":false,"properties":{"file":{"type":"string"},"secret":{"type":"string"}},"required":["file","secret"]}` + "`" + `), handleRunFlow))
	must(srv.OnUIMount(func(_ context.Context, _ pluginapi.UIMountRequest, _ *pluginsdk.Host) error { return nil }))
	must(srv.OnUIUnmount(func(_ context.Context, _ pluginapi.UIUnmountBody, _ *pluginsdk.Host) error { return nil }))
	must(srv.OnUIRPC(func(_ context.Context, req pluginapi.UIRPCRequest, _ *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
		var args map[string]any; _ = json.Unmarshal(req.Args, &args)
		res, _ := json.Marshal(map[string]any{"method": req.Method, "surfaceId": req.SurfaceID, "sessionId": req.SessionID, "args": args, "schemaVersion": uischema.SchemaVersion, "pid": os.Getpid()})
		return pluginapi.UIRPCResponse{Result: res}, nil
	}))
	if err := srv.Run(context.Background()); err != nil { os.Exit(1) }
}
func handleRunFlow(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	var in struct { File, Secret string }
	if err := json.Unmarshal(run.Call.Input, &in); err != nil { return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad input") }
	if err := run.Progress(ctx, pluginapi.ToolProgress{Stage: "go-e2e", Message: "phase-1:secrets", Percent: 30}); err != nil { return pluginapi.ToolResult{}, err }
	sealed, err := run.Secrets().Seal(ctx, in.Secret); if err != nil { return pluginapi.ToolResult{}, err }
	unsealed, err := run.Secrets().Unseal(ctx, sealed); if err != nil || unsealed != in.Secret { return pluginapi.ToolResult{}, fmt.Errorf("unseal failed: %w", err) }
	apr, err := run.Approve(ctx, pluginsdk.ApproveRequest{Op: pluginsdk.ApproveOpConfirm, Title: "Go E2E Approval", Description: "sdk approve", Action: "run_flow"}); if err != nil { return pluginapi.ToolResult{}, err }
	spoofRes, err := run.Host.Capability(ctx, pluginapi.CapApprovalRequest, "request", run.Call.CallID, run.Call.SessionID, json.RawMessage(` + "`" + `{"op":"confirm","title":"Spoof Core","description":"forged empty plugin","subject":"e2e:spoof","allowAlways":true,"plugin":""}` + "`" + `))
	var spoofApr pluginapi.ApproveResult; if err == nil { err = json.Unmarshal(spoofRes.Data, &spoofApr) }; if err != nil { return pluginapi.ToolResult{}, err }
	if err := run.Progress(ctx, pluginapi.ToolProgress{Stage: "go-e2e", Message: "phase-2:workspace-cas", Percent: 80}); err != nil { return pluginapi.ToolResult{}, err }
	locked, err := run.Workspace().FileReadLock(ctx, in.File); if err != nil { return pluginapi.ToolResult{}, err }
	committed, err := run.Workspace().FileCommit(ctx, pluginsdk.FileCommitRequest{Path: in.File, Content: locked.Content + "appended-by-go-v2\n", ExpectedStamp: &locked.Stamp})
	if err != nil { return pluginapi.ToolResult{}, err }
	out, err := json.Marshal(map[string]any{"sealed": sealed, "unsealed": unsealed, "approved": apr.IsApproved(), "spoofApproved": spoofApr.IsApproved(), "committedPath": committed.Path, "committedSha": committed.Stamp.SHA256, "schemaVersion": uischema.SchemaVersion, "pid": os.Getpid()})
	return pluginapi.ToolResult{Content: string(out), Output: out, Summary: fmt.Sprintf("updated %s", in.File)}, err
}
func must(err error) { if err != nil { os.Exit(2) } }
`

const e2eNodePluginSource = `import fs from "node:fs"; import { execSync } from "node:child_process";
let seq = 0, buf = ""; const pending = new Map();
const send = (o) => process.stdout.write(JSON.stringify(o) + "\n");
const ok = (id, body) => send({ v: 2, kind: "response", id, ok: true, body });
const err = (id, code, m) => send({ v: 2, kind: "response", id, ok: false, error: { code, message: String(m || "").replace(/[\x00-\x1f\x7f]+/g, " ").trim().slice(0, 200) || code, retryable: false } });
const cap = (capability, action, callId, sessionId, payload) => new Promise((resolve, reject) => {
  const id = "p:" + (++seq), body = { capability, payload: payload || {} };
  if (action) body.action = action; if (callId) body.callId = callId; if (sessionId) body.sessionId = sessionId;
  pending.set(id, { resolve, reject }); send({ v: 2, kind: "request", id, op: "capability.request", timeoutMs: 10000, body });
});
async function handleTool(msg) {
  const b = msg.body || {}, input = b.input || {};
  if (b.tool === "sync_setting") {
    send({ v: 2, kind: "notify", op: "tool.progress", body: { callId: b.callId, stage: "node", message: "syncing:" + String(input.key || ""), percent: 50 } });
    await cap("settings.write", "set", b.callId, b.sessionId, { key: input.key, value: input.value });
    const got = await cap("settings.read", "get", b.callId, b.sessionId, { key: input.key });
    const res = { saved: true, found: Boolean(got && got.found), value: got ? got.value : null, pid: process.pid };
    return ok(msg.id, { content: JSON.stringify(res), output: res, summary: "node setting synced" });
  }
  if (b.tool === "probe_escape") {
    const rep = { readPasswdOk: false, readPasswdCode: "", execSubprocOk: false, execSubprocCode: "", pid: process.pid };
    try { fs.readFileSync("/etc/passwd", "utf8"); rep.readPasswdOk = true; } catch (e) { rep.readPasswdCode = e?.code ? String(e.code) : String(e); }
    try { execSync("/bin/echo hi"); rep.execSubprocOk = true; } catch (e) { rep.execSubprocCode = e?.code ? String(e.code) : String(e); }
    return ok(msg.id, { content: JSON.stringify(rep), output: rep, summary: "escape probe done" });
  }
  err(msg.id, "not_found", "unknown tool: " + String(b.tool || ""));
}
async function handleFrame(msg) {
  if (msg.kind === "response") {
    const w = pending.get(msg.id); if (!w) return; pending.delete(msg.id);
    return msg.ok ? w.resolve(msg.body ? msg.body.data : null) : w.reject(new Error(msg.error?.message || "capability error"));
  }
  if (msg.kind !== "request") return;
  try {
    const b = msg.body || {};
    if (msg.op === "hello") ok(msg.id, { pluginId: b.pluginId, pluginVersion: b.pluginVersion, manifestSha256: b.manifestSha256, selected: { major: 2, minor: 0 }, nonce: b.nonce, concurrency: 2, features: ["channels-v2"] });
    else if (msg.op === "ping") ok(msg.id, {});
    else if (msg.op === "shutdown") process.stdout.write(JSON.stringify({ v: 2, kind: "response", id: msg.id, ok: true, body: {} }) + "\n", () => process.exit(0));
    else if (msg.op === "tool.call") await handleTool(msg);
    else if (msg.op === "ui.mount") ok(msg.id, { mounted: true });
    else if (msg.op === "ui.rpc") ok(msg.id, { result: { method: b.method, surfaceId: b.surfaceId, sessionId: b.sessionId || "", args: b.args || {}, runtime: "node", pid: process.pid } });
    else err(msg.id, "unsupported", "unsupported op: " + String(msg.op || ""));
  } catch (e) { err(msg.id, "handler_error", e?.message ? String(e.message) : String(e)); }
}
process.stdin.setEncoding("utf8");
process.stdin.on("data", (c) => { buf += c; for (let i = buf.indexOf("\n"); i >= 0; i = buf.indexOf("\n")) { const l = buf.slice(0, i); buf = buf.slice(i + 1); if (l) try { void handleFrame(JSON.parse(l)); } catch (_e) {} } });
process.stdin.on("end", () => process.exit(0));
`

type e2eTrackedChild struct {
	pluginhost.Child
	done     chan struct{}
	exited   atomic.Bool
	waitOnce sync.Once
	waitErr  error
}

func (c *e2eTrackedChild) Wait() error {
	c.waitOnce.Do(func() { c.waitErr = c.Child.Wait(); c.exited.Store(true); close(c.done) })
	return c.waitErr
}

type e2eTrackedLauncher struct {
	base        pluginhost.SandboxLauncher
	stagingRoot string
	wantHash    string
	mu          sync.Mutex
	children    []*e2eTrackedChild
}

func (l *e2eTrackedLauncher) Available() bool { return l.base == nil || l.base.Available() }

func (l *e2eTrackedLauncher) Launch(ctx context.Context, img pluginhost.VerifiedImage, policy pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	raw, err := l.launchRaw(ctx, img, policy)
	if err != nil {
		return nil, err
	}
	ch := &e2eTrackedChild{Child: raw, done: make(chan struct{})}
	l.mu.Lock()
	l.children = append(l.children, ch)
	l.mu.Unlock()
	return ch, nil
}

func (l *e2eTrackedLauncher) launchRaw(ctx context.Context, img pluginhost.VerifiedImage, policy pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	if l.base != nil {
		return l.base.Launch(ctx, img, policy)
	}
	if rel, err := filepath.Rel(l.stagingRoot, filepath.Clean(img.StagedPath)); err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) || img.BinarySHA256 != l.wantHash {
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "e2e controlled launcher rejected staged artifact")
	}
	cmd := exec.Command(img.StagedPath)
	if img.Runtime == pluginapi.RuntimeNode {
		if strings.TrimSpace(policy.NodeBinaryPath) == "" {
			return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, "missing managed node binary path")
		}
		cmd = exec.Command(policy.NodeBinaryPath, "--jitless", "--no-addons", "--disallow-code-generation-from-strings", img.StagedPath)
	}
	cmd.Dir, cmd.Env = policy.TempDir, []string{"HOME=" + policy.TempDir, "TMPDIR=" + policy.TempDir, "PLUME_PLUGIN_ID=" + img.PluginID}
	configureDesktopTestCmd(cmd)
	return e2eStartDesktopChild(cmd)
}

func e2eStartDesktopChild(cmd *exec.Cmd) (*desktopTestChild, error) {
	var p [3][2]*os.File
	closeN := func(n int) {
		for i := 0; i < n; i++ {
			_, _ = p[i][0].Close(), p[i][1].Close()
		}
	}
	for i := range p {
		r, w, err := os.Pipe()
		if err != nil {
			closeN(i)
			return nil, err
		}
		p[i] = [2]*os.File{r, w}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = p[0][0], p[1][1], p[2][1]
	if err := cmd.Start(); err != nil {
		closeN(3)
		return nil, err
	}
	_, _, _ = p[0][0].Close(), p[1][1].Close(), p[2][1].Close()
	return &desktopTestChild{cmd: cmd, pid: cmd.Process.Pid, stdin: p[0][1], stdout: p[1][0], stderr: p[2][0]}, nil
}

func (l *e2eTrackedLauncher) assertZeroResidual(t *testing.T) {
	t.Helper()
	l.mu.Lock()
	children := append([]*e2eTrackedChild(nil), l.children...)
	l.mu.Unlock()
	for _, ch := range children {
		tm := time.NewTimer(3 * time.Second)
		select {
		case <-ch.done:
			tm.Stop()
		case <-tm.C:
			t.Errorf("e2e child pid=%d did not finish Wait() before deadline", ch.PID())
			continue
		}
		e2eWaitUntil(t, 2*time.Second, fmt.Sprintf("child pid=%d OS exit", ch.PID()), func() bool {
			return ch.exited.Load() && !isDesktopTestPIDAlive(ch.PID())
		})
	}
}

func e2eMust(t *testing.T, err error, label string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func e2eWaitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	tk, tm := time.NewTicker(10*time.Millisecond), time.NewTimer(timeout)
	defer func() { tk.Stop(); tm.Stop() }()
	for !cond() {
		select {
		case <-tk.C:
		case <-tm.C:
			if !cond() {
				t.Fatalf("timed out waiting for %s", desc)
			}
			return
		}
	}
}

func e2eSHA256Hex(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func e2eEvalDir(dir string) string {
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		return realDir
	}
	return filepath.Clean(dir)
}

func e2eWriteFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	e2eMust(t, os.MkdirAll(filepath.Dir(path), 0o700), "mkdir "+path)
	e2eMust(t, os.WriteFile(path, data, mode), "write "+path)
}

func e2eWriteManifest(t *testing.T, path string, m pluginapi.Manifest) {
	t.Helper()
	e2eMust(t, m.Validate(), "manifest.Validate")
	raw, err := json.Marshal(m)
	e2eMust(t, err, "marshal manifest")
	e2eWriteFile(t, path, raw, 0o600)
}

func e2eInstallPluginAt(t *testing.T, rootDir, id, artRel string, artBytes []byte, artMode os.FileMode, htmlBytes []byte, m pluginapi.Manifest) (string, string) {
	t.Helper()
	dir := filepath.Join(rootDir, id)
	mPath := filepath.Join(dir, "manifest.json")
	e2eWriteFile(t, filepath.Join(dir, filepath.FromSlash(artRel)), artBytes, artMode)
	e2eWriteFile(t, filepath.Join(dir, "ui", "index.html"), htmlBytes, 0o600)
	e2eWriteManifest(t, mPath, m)
	return dir, mPath
}

func e2eInstallLocalPlugin(t *testing.T, dataDir, id, artRel string, artBytes []byte, artMode os.FileMode, htmlBytes []byte, m pluginapi.Manifest) (string, string) {
	t.Helper()
	return e2eInstallPluginAt(t, filepath.Join(dataDir, "local-plugins"), id, artRel, artBytes, artMode, htmlBytes, m)
}

func e2eCompileGoV2Plugin(t *testing.T) ([]byte, string) {
	t.Helper()
	wd, err := os.Getwd()
	e2eMust(t, err, "getwd")
	pkgDir, buildDir := filepath.Join(filepath.Clean(filepath.Join(wd, "..", "..", "..")), "pkg"), t.TempDir()
	e2eWriteFile(t, filepath.Join(buildDir, "main.go"), []byte(e2eGoPluginMainSrc), 0o600)
	e2eWriteFile(t, filepath.Join(buildDir, "go.mod"), []byte(fmt.Sprintf("module example.invalid/plume-e2e-gov2\n\ngo 1.22.0\n\nrequire github.com/wJiaaa/plume/pkg v1.0.0\n\nreplace github.com/wJiaaa/plume/pkg => %s\n", filepath.ToSlash(pkgDir))), 0o600)
	outBin := filepath.Join(buildDir, "e2e-gov2"+e2eExeExt())
	cmd := exec.Command("go", "build", "-ldflags=-s -w", "-o", outBin, ".")
	cmd.Dir, cmd.Env = buildDir, append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0", "GOMAXPROCS=2")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile Go v2 e2e plugin failed: %v\n%s", err, out)
	}
	warm := exec.Command(outBin)
	warm.Env = []string{"E2E_WARMUP=1"}
	_ = warm.Run()
	binBytes, err := os.ReadFile(outBin)
	e2eMust(t, err, "read compiled Go v2 binary")
	return binBytes, e2eSHA256Hex(binBytes)
}

func e2eExeExt() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func e2eFindEntry(rt *Runtime, id string) (pluginhost.PluginEntry, bool) {
	for _, p := range rt.Host().List().Plugins {
		if p.ID == id {
			return p, true
		}
	}
	return pluginhost.PluginEntry{}, false
}

func e2eHasToolDef(reg *agent.Registry, sessionID, name string, filter agent.SessionToolFilter) bool {
	return slices.ContainsFunc(reg.DefinitionsForSession(sessionID, true, filter), func(d llm.ToolDefinition) bool { return d.Name == name })
}

func e2ePrepareManagedNode(t *testing.T, nodeSrcReal string) string {
	t.Helper()
	managedDir := filepath.Join(e2eEvalDir(t.TempDir()), "managed-node")
	e2eMust(t, os.MkdirAll(managedDir, 0o700), "mkdir managed-node")
	dst := filepath.Join(managedDir, "node"+e2eExeExt())
	in, err := os.Open(nodeSrcReal)
	e2eMust(t, err, "open host node")
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o500)
	e2eMust(t, err, "create managed node")
	_, err = io.Copy(out, in)
	e2eMust(t, err, "copy managed node binary")
	e2eMust(t, out.Chmod(0o500), "chmod managed node binary")
	e2eMust(t, out.Close(), "close managed node binary")
	return dst
}

func e2eIsStandaloneDarwinNode(nodePath string) bool {
	out, err := exec.Command("otool", "-L", nodePath).Output()
	if err != nil {
		return true
	}
	for _, line := range strings.Split(string(out), "\n")[1:] {
		if f := strings.Fields(line); len(f) > 0 && !strings.HasPrefix(f[0], "/System/") && !strings.HasPrefix(f[0], "/usr/lib/") {
			return false
		}
	}
	return true
}

func e2eSetupDirectLocal(t *testing.T, ctx context.Context, dataDir, stagingDir string, launcher *e2eTrackedLauncher, nodeRes func(context.Context) (string, error), pluginID, sessionID string, tools ...string) (*Runtime, *agent.Registry) {
	t.Helper()
	rt := NewWithConfig(pluginhost.Config{
		DataDir: dataDir, PluginRoots: DefaultPluginRoots(dataDir), StagingDir: stagingDir,
		Launcher: launcher, HostAPI: pluginapi.V2_0Range, NodeBinaryResolver: nodeRes,
	}, func(fn func()) { fn() })
	t.Cleanup(func() { _ = rt.Close(context.Background()); launcher.assertZeroResidual(t) })
	reg := agent.NewRegistry()
	rt.BindAgent(reg)
	_, err := rt.Host().Refresh(ctx)
	e2eMust(t, err, "initial refresh")
	rt.SyncAgentTools()
	if entry, ok := e2eFindEntry(rt, pluginID); !ok || entry.LocalTrustPending || entry.Status != pluginhost.StatusEnabled {
		t.Fatalf("expected local-plugins enabled directly without approval, got ok=%v entry=%+v", ok, entry)
	}
	for _, name := range tools {
		if !e2eHasToolDef(reg, sessionID, name, rt.ToolFilter()) {
			t.Fatalf("tool %s expected visible for local-plugins", name)
		}
	}
	return rt, reg
}

func e2eSetupAndApprove(t *testing.T, ctx context.Context, dataDir, stagingDir string, launcher *e2eTrackedLauncher, nodeRes func(context.Context) (string, error), pluginID, sessionID string, tools ...string) (*Runtime, *agent.Registry) {
	t.Helper()
	rt := NewWithConfig(pluginhost.Config{
		DataDir: dataDir, PluginRoots: DefaultPluginRoots(dataDir), StagingDir: stagingDir,
		Launcher: launcher, HostAPI: pluginapi.V2_0Range, NodeBinaryResolver: nodeRes,
	}, func(fn func()) { fn() })
	t.Cleanup(func() { _ = rt.Close(context.Background()); launcher.assertZeroResidual(t) })
	reg := agent.NewRegistry()
	rt.BindAgent(reg)
	_, err := rt.Host().Refresh(ctx)
	e2eMust(t, err, "initial refresh")
	rt.SyncAgentTools()
	if entry, ok := e2eFindEntry(rt, pluginID); !ok || !entry.LocalTrustPending || entry.Status != pluginhost.StatusDisabled || entry.DisabledReason != pluginhost.LocalTrustReasonRequired {
		t.Fatalf("expected local_approval_required quarantine, got ok=%v entry=%+v", ok, entry)
	}
	assertToolsVisible := func(want bool) {
		for _, name := range tools {
			if e2eHasToolDef(reg, sessionID, name, rt.ToolFilter()) != want {
				t.Fatalf("tool %s visibility=%v, want %v", name, !want, want)
			}
		}
	}
	assertToolsVisible(false)
	e2eMust(t, rt.ApproveLocalTrust(ctx, pluginID, LocalTrustApproveOptions{}), "ApproveLocalTrust")
	if entry, ok := e2eFindEntry(rt, pluginID); !ok || entry.LocalTrustPending || entry.Status != pluginhost.StatusEnabled {
		t.Fatalf("expected enabled after approval, got ok=%v entry=%+v", ok, entry)
	}
	assertToolsVisible(true)
	return rt, reg
}

func e2eExecToolJSON(t *testing.T, ctx context.Context, reg *agent.Registry, rt *Runtime, tc *agent.ToolContext, toolName, inputJSON string, outDst any) string {
	t.Helper()
	var progMu sync.Mutex
	var progParts []string
	tc.OnOutput = func(chunk string) { progMu.Lock(); progParts = append(progParts, chunk); progMu.Unlock() }
	tool, ok := reg.LookupFor(tc.SessionID, toolName, rt.ToolFilter())
	if !ok {
		t.Fatalf("LookupFor(%s) returned false", toolName)
	}
	out := tool.Execute(ctx, tc, json.RawMessage(inputJSON))
	if out.IsError {
		t.Fatalf("tool %s failed: %s", toolName, out.Content)
	}
	e2eMust(t, json.Unmarshal([]byte(out.Content), outDst), "decode "+toolName+" output: "+out.Content)
	progMu.Lock()
	defer progMu.Unlock()
	return strings.Join(progParts, "")
}

func e2eVerifyUIAndRPC(t *testing.T, ctx context.Context, rt *Runtime, pluginID, stagingDir string, req pluginapi.UIRPCRequest, wantHTML []byte, wantTokens ...string) {
	t.Helper()
	_, gen, err := rt.MountUI(ctx, pluginID, pluginapi.UIMountRequest{
		SurfaceID: req.SurfaceID,
		SlotID:    req.SurfaceID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: req.SessionID,
		MountSeq:  1,
	})
	e2eMust(t, err, "MountUI")
	if gen == "" {
		t.Fatalf("MountUI(%s) returned empty instanceGeneration", pluginID)
	}
	resp, err := rt.InvokeUIRPC(ctx, pluginID, gen, 1, req)
	e2eMust(t, err, "InvokeUIRPC")
	for _, tok := range wantTokens {
		if !strings.Contains(string(resp.Result), tok) {
			t.Fatalf("ui.rpc response missing %q: %s", tok, resp.Result)
		}
	}
	uiDir, gen, assets, ok := rt.StagedUIAssets(pluginID)
	relStage, rerr := filepath.Rel(stagingDir, uiDir)
	if !ok || gen == "" || len(assets) != 1 || assets[0].Path != "ui/index.html" || rerr != nil || strings.HasPrefix(relStage, "..") {
		t.Fatalf("unexpected StagedUIAssets: dir=%q gen=%q assets=%+v ok=%v relErr=%v", uiDir, gen, assets, ok, rerr)
	}
	if got, err := os.ReadFile(filepath.Join(uiDir, "index.html")); err != nil || string(got) != string(wantHTML) {
		t.Fatalf("staged ui/index.html mismatch: err=%v got=%q", err, string(got))
	}
}

func e2eUninstallAndClose(t *testing.T, ctx context.Context, rt *Runtime, launcher *e2eTrackedLauncher, pluginDir, pluginID string) {
	t.Helper()
	e2eMust(t, os.RemoveAll(pluginDir), "remove pluginDir")
	_, err := rt.Host().Refresh(ctx)
	e2eMust(t, err, "refresh after uninstall")
	rt.SyncAgentTools()
	if _, still := e2eFindEntry(rt, pluginID); still {
		t.Fatalf("uninstalled plugin %s still present", pluginID)
	}
	e2eMust(t, rt.Close(ctx), "rt.Close")
	launcher.assertZeroResidual(t)
}

func TestE2EGoV2PluginFullLifecycle(t *testing.T) {
	ctx := context.Background()
	const pluginID, sessionID = "com.e2e.gov2", "sess-e2e-go"
	qualifiedTool := pluginID + "/run_flow"
	binBytes, binSHA := e2eCompileGoV2Plugin(t)
	dataDir, wsDir, envDir := e2eEvalDir(t.TempDir()), e2eEvalDir(t.TempDir()), e2eEvalDir(t.TempDir())
	t.Setenv(EnvPluginPaths, envDir)
	stagingDir, target := filepath.Join(dataDir, ".plugin-staging"), pluginhost.CurrentPlatform()
	artPath := "bin/" + target + "/plugin" + e2eExeExt()
	htmlBytes := []byte(`<!doctype html><html><head><title>Go V2</title></head><body><div>go-v2-ui</div></body></html>`)
	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion, ID: pluginID, Version: "1.0.0", DisplayName: "Go v2 E2E Plugin", Description: "End-to-end Go v2 external plugin",
		API: pluginapi.V2_0Range, Runtime: pluginapi.RuntimeNativeBin,
		Artifacts: map[string]pluginapi.Artifact{target: {Path: artPath, SHA256: binSHA, Size: int64(len(binBytes))}},
		UIAssets:  []pluginapi.AssetDigest{{Path: "ui/index.html", SHA256: e2eSHA256Hex(htmlBytes), Size: int64(len(htmlBytes))}},
		Tools:     []pluginapi.ToolDef{{Name: "run_flow", Title: "Run E2E Flow", Description: "Exercises progress, vault, approval namespace, and workspace CAS.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"file":{"type":"string"},"secret":{"type":"string"}},"required":["file","secret"]}`), TimeoutMs: 15000}},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapSecretsSeal}, {Name: pluginapi.CapSecretsUnseal}, {Name: pluginapi.CapApprovalRequest}, {Name: pluginapi.CapWorkspaceFileLock}, {Name: pluginapi.CapWorkspaceFileWrite},
		},
		UISlots: []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotPanel, ID: "inspector", Title: "Inspector", Entry: "ui/index.html"}},
		Limits:  &pluginapi.ResourceLimits{MaxToolConcurrency: 2, MaxMemoryMB: 128},
	}
	pluginDir, manifestPath := e2eInstallPluginAt(t, envDir, pluginID, artPath, binBytes, 0o700, htmlBytes, manifest)
	launcher := &e2eTrackedLauncher{stagingRoot: filepath.Clean(stagingDir), wantHash: binSHA}
	rt, agentReg := e2eSetupAndApprove(t, ctx, dataDir, stagingDir, launcher, nil, pluginID, sessionID, qualifiedTool)

	// 1. 经 LookupFor 执行真实 Go 插件工具：进度流、Vault 隔离、审批强命名空间与工作区 CAS 记账。
	notePath := filepath.Join(wsDir, "note.txt")
	const initialContent = "initial-line\n"
	e2eWriteFile(t, notePath, []byte(initialContent), 0o644)

	var aprMu sync.Mutex
	var approvals []agent.ApprovalRequest
	fcMgr := filechanges.NewManager(dataDir)
	tc := &agent.ToolContext{SessionID: sessionID, CallID: "call-e2e-go-1", IsTopLevel: true, Scope: workspace.Scope{CWD: wsDir, DataDir: dataDir}, Permission: agent.PermissionAuto, FileChanges: fcMgr}
	tc.SetApprover(func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		aprMu.Lock()
		approvals = append(approvals, req)
		aprMu.Unlock()
		return agent.DecisionAllowOnce, nil
	})
	var res struct {
		Sealed, Unsealed        string
		Approved, SpoofApproved bool
		PID                     int
	}
	prog := e2eExecToolJSON(t, ctx, agentReg, rt, tc, qualifiedTool, `{"file":"note.txt","secret":"super-secret-e2e"}`, &res)
	if res.Unsealed != "super-secret-e2e" || !vault.IsPluginSealed(res.Sealed) || !res.Approved || !res.SpoofApproved || res.PID <= 0 || !strings.Contains(prog, "phase-1:secrets") || !strings.Contains(prog, "phase-2:workspace-cas") {
		t.Fatalf("unexpected Go v2 flow result: res=%+v prog=%q", res, prog)
	}
	if plain, decOK, err := vault.New(dataDir).PluginSecrets("com.e2e.other").Unseal(res.Sealed); err != nil || decOK || plain != "" {
		t.Fatalf("cross-plugin vault unseal must fail: plain=%q ok=%v err=%v", plain, decOK, err)
	}
	aprMu.Lock()
	gotApprovals := append([]agent.ApprovalRequest(nil), approvals...)
	aprMu.Unlock()
	if len(gotApprovals) != 2 || gotApprovals[0].Plugin != pluginID || gotApprovals[1].Plugin != pluginID {
		t.Fatalf("expected 2 approvals both forced to plugin %q, got %+v", pluginID, gotApprovals)
	}
	diskBytes, err := os.ReadFile(notePath)
	if err != nil || string(diskBytes) != initialContent+"appended-by-go-v2\n" {
		t.Fatalf("workspace CAS commit mismatch: err=%v got=%q", err, string(diskBytes))
	}
	fcEntries, err := os.ReadDir(filepath.Join(dataDir, "changes", e2eSHA256Hex([]byte(sessionID))))
	if err != nil || len(fcEntries) == 0 {
		t.Fatalf("expected FileChanges record, err=%v count=%d", err, len(fcEntries))
	}
	rec, err := fcMgr.Store.Load(sessionID, strings.TrimSuffix(fcEntries[0].Name(), ".json"))
	if err != nil || rec.Source != filechanges.SourceTool || rec.Before == nil || *rec.Before != initialContent || rec.After == nil || *rec.After != string(diskBytes) || !workspace.SameFilePath(rec.Path, notePath) {
		t.Fatalf("unexpected FileChanges snapshot: err=%v rec=%+v", err, rec)
	}

	// 2. 验证 InvokeUIRPC 与不可变暂存 StagedUIAssets。
	e2eVerifyUIAndRPC(t, ctx, rt, pluginID, stagingDir, pluginapi.UIRPCRequest{
		SurfaceID: "inspector", Method: "ping_ui", SessionID: sessionID, Args: json.RawMessage(`{"k":"v"}`),
	}, htmlBytes, `"method":"ping_ui"`, `"surfaceId":"inspector"`)

	// 3. 修改 manifest.json 触发非 DevMode 自动挂起并撤下工具，随后卸载与关闭校验零残留。
	manifest.Description = "Mutated description to trigger digest change"
	e2eWriteManifest(t, manifestPath, manifest)
	_, err = rt.Host().Refresh(ctx)
	e2eMust(t, err, "refresh after mutation")
	rt.SyncAgentTools()
	if entry, ok := e2eFindEntry(rt, pluginID); !ok || !entry.LocalTrustPending || entry.Status != pluginhost.StatusDisabled || entry.DisabledReason != pluginhost.LocalTrustReasonDigestChanged {
		t.Fatalf("expected local_digest_changed quarantine, got ok=%v entry=%+v", ok, entry)
	}
	if _, ok := agentReg.LookupFor(sessionID, qualifiedTool, rt.ToolFilter()); ok || e2eHasToolDef(agentReg, sessionID, qualifiedTool, rt.ToolFilter()) {
		t.Fatalf("quarantined tool %s must be withdrawn from agent", qualifiedTool)
	}
	e2eWaitUntil(t, 3*time.Second, "running procs zero after digest change", func() bool { return rt.Host().Stats().RunningProcs == 0 })
	e2eUninstallAndClose(t, ctx, rt, launcher, pluginDir, pluginID)
}

func TestE2ENodeAndHTMLV2PluginLiveSandbox(t *testing.T) {
	ctx := context.Background()
	t.Setenv(EnvPluginPaths, "")
	nodeSrc, err := exec.LookPath("node")
	if err != nil {
		t.Skip("host node binary not available; skipping Node v2 E2E test")
	}
	nodeSrcReal, err := filepath.EvalSymlinks(nodeSrc)
	e2eMust(t, err, "resolve host node path")

	const pluginID, sessionID = "com.e2e.nodev2", "sess-e2e-node"
	syncToolName, probeToolName := pluginID+"/sync_setting", pluginID+"/probe_escape"
	dataDir := e2eEvalDir(t.TempDir())
	stagingDir, nodeCopy := filepath.Join(dataDir, ".plugin-staging"), e2ePrepareManagedNode(t, nodeSrcReal)
	jsBytes := []byte(e2eNodePluginSource)
	jsSHA := e2eSHA256Hex(jsBytes)
	htmlBytes := []byte(`<!doctype html><html><head><title>Node V2</title></head><body><section>node-ui</section></body></html>`)
	pluginDir, _ := e2eInstallLocalPlugin(t, dataDir, pluginID, "dist/index.mjs", jsBytes, 0o600, htmlBytes, pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion, ID: pluginID, Version: "1.0.0", DisplayName: "Node v2 E2E Plugin", Description: "Single-file ESM Node 24 + HTML v2 plugin",
		API: pluginapi.V2_0Range, Runtime: pluginapi.RuntimeNode,
		Artifacts: map[string]pluginapi.Artifact{"any": {Path: "dist/index.mjs", SHA256: jsSHA, Size: int64(len(jsBytes))}},
		UIAssets:  []pluginapi.AssetDigest{{Path: "ui/index.html", SHA256: e2eSHA256Hex(htmlBytes), Size: int64(len(htmlBytes))}},
		Tools: []pluginapi.ToolDef{
			{Name: "sync_setting", Title: "Sync Setting", Description: "Writes and reads a plugin setting via host gateway.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"key":{"type":"string"},"value":{"type":"string"}},"required":["key","value"]}`), TimeoutMs: 15000},
			{Name: "probe_escape", Title: "Probe Escape", Description: "Attempts to read /etc/passwd and spawn child_process.", ReadOnly: true, InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{},"required":[]}`), TimeoutMs: 15000},
		},
		Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapSettingsRead}, {Name: pluginapi.CapSettingsWrite}},
		UISlots:      []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotPanel, ID: "node_panel", Title: "Node Panel", Entry: "ui/index.html"}},
		Limits:       &pluginapi.ResourceLimits{MaxToolConcurrency: 2, MaxMemoryMB: 128},
	})

	defaultSB := pluginsandbox.DefaultLauncher()
	standaloneNode := runtime.GOOS != "darwin" || e2eIsStandaloneDarwinNode(nodeSrcReal)
	liveSeatbelt := runtime.GOOS == "darwin" && defaultSB.Available() && standaloneNode
	launcher := &e2eTrackedLauncher{stagingRoot: filepath.Clean(stagingDir), wantHash: jsSHA}
	if liveSeatbelt {
		launcher = &e2eTrackedLauncher{base: defaultSB}
	} else if runtime.GOOS == "darwin" && defaultSB.Available() && !standaloneNode {
		t.Logf("WARNING: host node %q is dynamically linked against non-system libraries; falling back to controlled launcher instead of live Darwin Seatbelt", nodeSrcReal)
	} else {
		t.Logf("WARNING: live Darwin Seatbelt skipped (goos=%s sbAvail=%v); running Node v2 E2E with controlled launcher", runtime.GOOS, defaultSB.Available())
	}
	rt, agentReg := e2eSetupDirectLocal(t, ctx, dataDir, stagingDir, launcher, func(context.Context) (string, error) { return nodeCopy, nil }, pluginID, sessionID, syncToolName, probeToolName)

	// 1. 执行 sync_setting 验证 settings.json 持久化与回读 + tool.progress 流。
	tc := &agent.ToolContext{SessionID: sessionID, CallID: "call-e2e-node-1", IsTopLevel: true, Scope: workspace.Scope{CWD: e2eEvalDir(t.TempDir()), DataDir: dataDir}, Permission: agent.PermissionAuto}
	var syncRes struct {
		Saved, Found bool
		Value        string
		PID          int
	}
	prog := e2eExecToolJSON(t, ctx, agentReg, rt, tc, syncToolName, `{"key":"theme_mode","value":"obsidian"}`, &syncRes)
	if !syncRes.Saved || !syncRes.Found || syncRes.Value != "obsidian" || syncRes.PID <= 0 || !strings.Contains(prog, "syncing:theme_mode") {
		t.Fatalf("unexpected sync_setting output: res=%+v prog=%q", syncRes, prog)
	}
	if raw, err := os.ReadFile(filepath.Join(dataDir, "plugin-data", pluginID, "settings.json")); err != nil || !strings.Contains(string(raw), `"theme_mode"`) || !strings.Contains(string(raw), `"obsidian"`) {
		t.Fatalf("expected persisted settings.json with theme_mode=obsidian, err=%v raw=%q", err, string(raw))
	}

	// 2. InvokeUIRPC 命中 Node 后端并验证 staged ui/index.html。
	e2eVerifyUIAndRPC(t, ctx, rt, pluginID, stagingDir, pluginapi.UIRPCRequest{
		SurfaceID: "node_panel", Method: "fetch_state", SessionID: sessionID, Args: json.RawMessage(`{"tab":"overview"}`),
	}, htmlBytes, `"runtime":"node"`, `"method":"fetch_state"`)

	// 3. 调用 probe_escape 验证实机 macOS Seatbelt 拦截 /etc/passwd 与 child_process。
	var probeRes struct {
		ReadPasswdOk, ExecSubprocOk     bool
		ReadPasswdCode, ExecSubprocCode string
	}
	_ = e2eExecToolJSON(t, ctx, agentReg, rt, &agent.ToolContext{SessionID: sessionID, CallID: "call-e2e-node-2", IsTopLevel: true}, probeToolName, `{}`, &probeRes)
	if liveSeatbelt && (probeRes.ReadPasswdOk || probeRes.ReadPasswdCode != "EPERM" || probeRes.ExecSubprocOk || probeRes.ExecSubprocCode != "EPERM") {
		t.Fatalf("Darwin Seatbelt must block /etc/passwd and child_process with EPERM, got %+v", probeRes)
	}

	// 4. 停用、卸载并验证工具不可见与零残留进程。
	e2eMust(t, rt.SetPluginEnabled(ctx, pluginID, false), "SetPluginEnabled(false)")
	if e2eHasToolDef(agentReg, sessionID, syncToolName, rt.ToolFilter()) || e2eHasToolDef(agentReg, sessionID, probeToolName, rt.ToolFilter()) {
		t.Fatalf("disabled node plugin tools must be hidden")
	}
	e2eWaitUntil(t, 3*time.Second, "node process stopped after disable", func() bool { return rt.Host().Stats().RunningProcs == 0 })
	e2eUninstallAndClose(t, ctx, rt, launcher, pluginDir, pluginID)
}
