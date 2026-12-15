// procstdio_test.go 覆盖白名单解析、超长单行原始分块流、NO_PROXY 硬化、三档沙箱、stderr 脱敏、所有权隔离与进程树收割测试。
package procstdio

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/workspace/sandbox"
	"plume/internal/plugin/host/capgate"
)

const testHelperEnvKey = "PLUME_PROCSTDIO_HELPER"

// TestProcStdioHelperProcess 作为自复用的跨平台测试子进程入口，避免依赖外部 Shell 或脚本解释器。
func TestProcStdioHelperProcess(t *testing.T) {
	mode := os.Getenv(testHelperEnvKey)
	if mode == "" {
		return
	}
	mustWrite := func(w io.Writer, data []byte) {
		if _, err := w.Write(data); err != nil {
			os.Exit(11)
		}
	}
	switch mode {
	case "echo-raw":
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			os.Exit(1)
		}
	case "print-env":
		payload, err := json.Marshal(os.Environ())
		if err != nil {
			os.Exit(12)
		}
		mustWrite(os.Stdout, payload)
	case "stderr-secrets":
		mustWrite(os.Stderr, []byte(strings.Join([]string{
			"Authorization: Bearer super_secret_bearer_token_99",
			"jwt=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMTIzIn0.signatureSecretValue987654",
			"key=sk-proj-secretValue1234567890abcdef",
			"api=AIzaSyDummySecretValue1234567890abcdef12",
			"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAsecret\n-----END RSA PRIVATE KEY-----",
		}, "\n")+"\n"))
	case "write-file":
		if err := os.WriteFile(os.Getenv("TARGET_FILE"), []byte("ok"), 0o600); err != nil {
			mustWrite(os.Stderr, []byte(err.Error()+"\n"))
			os.Exit(2)
		}
		mustWrite(os.Stdout, []byte("WROTE_OK"))
	case "verify-seeded-dir":
		var dir string
		for i := 0; i+1 < len(os.Args); i++ {
			if os.Args[i] == "--gemini-dir" {
				dir = os.Args[i+1]
				break
			}
		}
		if dir == "" || dir == TempDirArgPlaceholder {
			mustWrite(os.Stderr, []byte("missing or unexpanded --gemini-dir\n"))
			os.Exit(21)
		}
		if _, err := os.ReadFile(filepath.Join(dir, "antigravity-cli", "settings.json")); err != nil {
			mustWrite(os.Stderr, []byte("read seeded file: "+err.Error()+"\n"))
			os.Exit(22)
		}
		if err := os.WriteFile(filepath.Join(dir, "probe-write.tmp"), []byte("ok"), 0o600); err != nil {
			mustWrite(os.Stderr, []byte("write inside tempDir: "+err.Error()+"\n"))
			os.Exit(23)
		}
		mustWrite(os.Stdout, []byte("SEEDED_OK:"+dir))
	case "spawn-grandchild":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(3)
		}
		gc := exec.Command(exe, "-test.run=^TestProcStdioHelperProcess$")
		gc.Env = append(os.Environ(), testHelperEnvKey+"=sleep-grandchild")
		if err := gc.Start(); err != nil {
			os.Exit(4)
		}
		mustWrite(os.Stdout, []byte(fmt.Sprintf("GRANDCHILD_PID=%d\n", gc.Process.Pid)))
		select {}
	case "sleep-grandchild":
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, syscall.SIGTERM)
		select {}
	case "hold":
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			os.Exit(5)
		}
	default:
		os.Exit(9)
	}
	os.Exit(0)
}

type eventCollector struct {
	mu      sync.Mutex
	byProc  map[string][]pluginapi.ProcessStdioEvent
	exitCh  map[string]chan pluginapi.ProcessStdioEvent
	chunkCh chan pluginapi.ProcessStdioEvent
}

func newEventCollector() *eventCollector {
	return &eventCollector{
		byProc:  make(map[string][]pluginapi.ProcessStdioEvent),
		exitCh:  make(map[string]chan pluginapi.ProcessStdioEvent),
		chunkCh: make(chan pluginapi.ProcessStdioEvent, 256),
	}
}

func (c *eventCollector) exitChan(procID string) chan pluginapi.ProcessStdioEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch := c.exitCh[procID]; ch != nil {
		return ch
	}
	ch := make(chan pluginapi.ProcessStdioEvent, 1)
	c.exitCh[procID] = ch
	return ch
}

func (c *eventCollector) onEvent(_ string, ev pluginapi.ProcessStdioEvent) {
	c.mu.Lock()
	c.byProc[ev.ProcID] = append(c.byProc[ev.ProcID], ev)
	c.mu.Unlock()
	select {
	case c.chunkCh <- ev:
	default:
	}
	if ev.Kind == "exit" {
		select {
		case c.exitChan(ev.ProcID) <- ev:
		default:
		}
	}
}

func (c *eventCollector) waitExit(t *testing.T, procID string, timeout time.Duration) pluginapi.ProcessStdioEvent {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case ev := <-c.exitChan(procID):
		return ev
	case <-timer.C:
		t.Fatalf("timed out waiting for exit event of %s", procID)
		return pluginapi.ProcessStdioEvent{}
	}
}

func (c *eventCollector) collectText(t *testing.T, procID, kind string) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, ev := range c.procEvents(procID) {
		if ev.Kind != kind {
			continue
		}
		if kind == "stdout" {
			b, err := base64.StdEncoding.DecodeString(ev.DataBase64)
			if err != nil {
				t.Fatalf("decode stdout base64: %v", err)
			}
			buf.Write(b)
		} else {
			buf.WriteString(ev.Text)
		}
	}
	return buf.Bytes()
}

func (c *eventCollector) procEvents(procID string) []pluginapi.ProcessStdioEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]pluginapi.ProcessStdioEvent(nil), c.byProc[procID]...)
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	if cond() {
		return
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", desc)
		case <-ticker.C:
			if cond() {
				return
			}
		}
	}
}

func setupHelperBinary(t *testing.T, binName string) (string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, binName)
	if runtime.GOOS == "windows" {
		dst += ".exe"
		raw, rerr := os.ReadFile(exe)
		if rerr != nil || os.WriteFile(dst, raw, 0o755) != nil {
			t.Fatalf("copy helper executable failed: %v", rerr)
		}
		return dir, dst
	}
	if err := os.Symlink(exe, dst); err != nil {
		t.Fatalf("symlink helper binary: %v", err)
	}
	return dir, dst
}

func helperSpawnReq(helperPath, mode string) SpawnRequest {
	return SpawnRequest{
		Binary:       "demo-cli",
		OverridePath: helperPath,
		Args:         []string{"-test.run=^TestProcStdioHelperProcess$"},
		Env:          map[string]string{testHelperEnvKey: mode},
		SandboxMode:  SandboxModeWorkspaceWrite,
	}
}

func helperHostSpawnReq(helperPath, mode string) SpawnRequest {
	req := helperSpawnReq(helperPath, mode)
	req.SandboxMode = SandboxModeNone
	return req
}

func capCall(t *testing.T, mgr *Manager, caller capgate.CallerIdentity, action string, payload any) (json.RawMessage, error) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return mgr.HandleCapability(context.Background(), capgate.Request{
		Caller: caller, Capability: pluginapi.CapProcessStdio, Action: action, Payload: raw,
	})
}

func assertErrCode(t *testing.T, err error, want pluginapi.Code) *pluginapi.Error {
	t.Helper()
	var pe *pluginapi.Error
	if err == nil || !errors.As(err, &pe) || pe.Code != want {
		t.Fatalf("expected *pluginapi.Error(%q), got %T: %v", want, err, err)
	}
	return pe
}

func TestResolveValidationOverrideSSHAndWSL(t *testing.T) {
	binDir, helperPath := setupHelperBinary(t, "demo-cli")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SSH_CONNECTION", "10.0.0.1 44444 10.0.0.2 22")
	t.Setenv("SSH_CLIENT", "")
	t.Setenv("SSH_TTY", "")

	// 通过 PATH 解析保留 shim 软链路径，SSH 仅返回变量名不返回值。
	res, err := Resolve(ResolveRequest{Binary: "demo-cli"})
	if err != nil || !res.Found || res.Path != helperPath || !strings.Contains(res.Fingerprint, ":") {
		t.Fatalf("Resolve via PATH unexpected: res=%+v err=%v", res, err)
	}
	if res.SSHEnvVar != "SSH_CONNECTION" || strings.Contains(res.SSHEnvVar, "10.0.0.1") || res.Platform != runtime.GOOS+"-"+runtime.GOARCH {
		t.Fatalf("unexpected diagnostics: %+v", res)
	}

	// 合法 overridePath 精确匹配并保留软链，且必须走快速路径跳过 baseEnvMap 登录 Shell 探测；不匹配、相对路径与禁用 Shell 均拒绝。
	prevLoadBaseEnv := loadBaseEnv
	loadBaseEnv = func() map[string]string {
		t.Fatal("baseEnvMap must not be called when overridePath is provided")
		return nil
	}
	overRes, err := Resolve(ResolveRequest{Binary: "demo-cli", OverridePath: helperPath})
	loadBaseEnv = prevLoadBaseEnv
	if err != nil || !overRes.Found || overRes.Path != helperPath || overRes.SSHEnvVar != "SSH_CONNECTION" {
		t.Fatalf("Resolve overridePath failed: res=%+v err=%v", overRes, err)
	}
	// Manager.Resolve 与 capability resolve 正常返回可执行文件元数据，且绝不向插件透出 ProtectedDirs 或宿主 DataDir。
	dataDir := t.TempDir()
	mgr := New(Config{DataDir: dataDir})
	mgrRes, err := mgr.Resolve(ResolveRequest{Binary: "demo-cli", OverridePath: helperPath})
	if err != nil || !mgrRes.Found || mgrRes.Path != helperPath {
		t.Fatalf("Manager.Resolve unexpected: res=%+v err=%v", mgrRes, err)
	}
	caller := capgate.CallerIdentity{
		PluginID:     "com.example.resolver",
		Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapProcessStdio, Binaries: []string{"demo-cli"}}},
	}
	rawCapRes, capErr := capCall(t, mgr, caller, "resolve", ResolveRequest{Binary: "demo-cli", OverridePath: helperPath})
	var capRes ResolveResult
	if capErr != nil || json.Unmarshal(rawCapRes, &capRes) != nil || !capRes.Found || capRes.Path != helperPath {
		t.Fatalf("capability resolve unexpected: raw=%s err=%v", rawCapRes, capErr)
	}
	if strings.Contains(string(rawCapRes), "protectedDirs") || strings.Contains(string(rawCapRes), dataDir) {
		t.Fatalf("capability resolve must not leak protectedDirs or DataDir: raw=%s", rawCapRes)
	}
	_, otherPath := setupHelperBinary(t, "other-tool")
	_, err = Resolve(ResolveRequest{Binary: "demo-cli", OverridePath: otherPath})
	assertErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = Resolve(ResolveRequest{Binary: "demo-cli", OverridePath: "relative/demo-cli"})
	assertErrCode(t, err, pluginapi.CodeInvalidArgument)
	for _, banned := range []string{"sh", "bash", "zsh", "cmd.exe", "powershell", "../evil"} {
		_, berr := Resolve(ResolveRequest{Binary: banned})
		assertErrCode(t, berr, pluginapi.CodeInvalidArgument)
	}

	// Windows 基名后缀匹配与 WSL /mnt/<drive> 过滤纯逻辑校验。
	if !matchOverrideBaseName("demo-cli", "Demo-CLI.EXE", "windows") || matchOverrideBaseName("demo-cli", "demo-cli.ps1", "windows") {
		t.Fatal("unexpected Windows override basename matching result")
	}
	for _, d := range collectSearchDirs("demo-cli", "linux", true, map[string]string{
		"PATH": "/usr/local/bin:/mnt/c/Windows/System32:/mnt/d/tools:/opt/tools/bin",
	}) {
		if strings.HasPrefix(d, "/mnt/") {
			t.Fatalf("WSL path filter leaked Windows mount dir: %q", d)
		}
	}
}

func TestSpawnStreamLargeSingleLinePayloadAndExitOrdering(t *testing.T) {
	if !isolationBackendAvailable() {
		t.Skip("当前环境无可用的 procstdio OS 隔离后端")
	}
	_, helperPath := setupHelperBinary(t, "demo-cli")
	col := newEventCollector()
	mgr := New(Config{DataDir: t.TempDir(), OnEvent: col.onEvent})
	defer mgr.CloseAll()

	caller := capgate.CallerIdentity{PluginID: "com.example.streamer", Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapProcessStdio, Binaries: []string{"demo-cli"}}}}
	spawnRaw, err := capCall(t, mgr, caller, "spawn", helperSpawnReq(helperPath, "echo-raw"))
	var spawned SpawnResult
	if err != nil || json.Unmarshal(spawnRaw, &spawned) != nil {
		t.Fatalf("spawn failed: raw=%s err=%v", spawnRaw, err)
	}

	// ~307 KiB 无换行单行载荷分块写入 stdin，验证宿主零行拆分、零单行上限与 exit 严保末位。
	payload := bytes.Repeat([]byte(`{"k":"0123456789abcdef"}`), 12800)
	if len(payload) <= 250*1024 || bytes.ContainsAny(payload, "\r\n") {
		t.Fatalf("unexpected test payload len=%d", len(payload))
	}
	_, overErr := mgr.Write(context.Background(), caller.PluginID, spawned.ProcID, base64.StdEncoding.EncodeToString(make([]byte, pluginapi.MaxStdioChunkBytes+1)))
	assertErrCode(t, overErr, pluginapi.CodeInvalidArgument)

	for off := 0; off < len(payload); off += 150 * 1024 {
		end := min(off+150*1024, len(payload))
		wRaw, werr := capCall(t, mgr, caller, "write", map[string]string{"procId": spawned.ProcID, "dataBase64": base64.StdEncoding.EncodeToString(payload[off:end])})
		var wr WriteResult
		if werr != nil || json.Unmarshal(wRaw, &wr) != nil || wr.BytesWritten != end-off {
			t.Fatalf("write failed: wr=%+v err=%v", wr, werr)
		}
	}
	if _, err := capCall(t, mgr, caller, "close_stdin", map[string]string{"procId": spawned.ProcID}); err != nil {
		t.Fatalf("close_stdin failed: %v", err)
	}
	if exitEv := col.waitExit(t, spawned.ProcID, 10*time.Second); exitEv.ExitCode != 0 {
		t.Fatalf("expected exitCode 0, got %+v", exitEv)
	}
	events := col.procEvents(spawned.ProcID)
	if len(events) < 3 || events[len(events)-1].Kind != "exit" {
		t.Fatalf("unexpected event sequence len=%d last=%+v", len(events), events[len(events)-1])
	}
	var reassembled bytes.Buffer
	stdoutChunks := 0
	for i, ev := range events {
		rawEv, merr := json.Marshal(ev)
		if merr != nil {
			t.Fatalf("marshal event %d: %v", i, merr)
		}
		if _, decErr := pluginapi.DecodeProcessStdioEvent(rawEv); decErr != nil {
			t.Fatalf("event %d violates wire schema: %v", i, decErr)
		}
		if ev.Kind == "stdout" {
			chunk, derr := base64.StdEncoding.DecodeString(ev.DataBase64)
			if derr != nil || len(chunk) > pluginapi.MaxStdioChunkBytes {
				t.Fatalf("invalid stdout chunk len=%d err=%v", len(chunk), derr)
			}
			reassembled.Write(chunk)
			stdoutChunks++
		}
	}
	if stdoutChunks < 2 || !bytes.Equal(reassembled.Bytes(), payload) {
		t.Fatalf("reassembled stdout mismatch: chunks=%d got=%d want=%d", stdoutChunks, reassembled.Len(), len(payload))
	}
}

func TestEnvHardeningNoProxyStripAndDangerousKeys(t *testing.T) {
	_, helperPath := setupHelperBinary(t, "demo-cli")
	t.Setenv("NO_PROXY", "corp.internal,127.0.0.1")
	t.Setenv("no_proxy", "legacy.local,LOCALHOST")
	t.Setenv("STRIP_DEMO_ONE", "v1")
	t.Setenv("STRIP_DEMO_TWO", "v2")
	t.Setenv("KEEP_DEMO_KEY", "alive")

	col := newEventCollector()
	mgr := New(Config{DataDir: t.TempDir(), OnEvent: col.onEvent})
	defer mgr.CloseAll()

	for _, badKey := range []string{"LD_PRELOAD", "ld_library_path", "DYLD_INSERT_LIBRARIES", "NODE_OPTIONS", "PYTHONPATH", "BASH_ENV", "PATH", "HOME", "SHELL"} {
		_, err := mgr.Spawn(context.Background(), "com.example.env", SpawnRequest{
			Binary: "demo-cli", OverridePath: helperPath, Env: map[string]string{badKey: "/tmp/evil"}, SandboxMode: SandboxModeNone,
		})
		assertErrCode(t, err, pluginapi.CodeInvalidArgument)
	}

	req := helperHostSpawnReq(helperPath, "print-env")
	req.Env["CUSTOM_FLAG"], req.StripEnv, req.TempDir, req.TempDirEnvKey = "yes", []string{"STRIP_DEMO_*"}, true, "DEMO_PRIVATE_TMP"
	res, err := mgr.Spawn(context.Background(), "com.example.env", req)
	if err != nil || res.TempDir == "" {
		t.Fatalf("spawn print-env failed: res=%+v err=%v", res, err)
	}
	col.waitExit(t, res.ProcID, 10*time.Second)

	var rawEnv []string
	if err := json.Unmarshal(col.collectText(t, res.ProcID, "stdout"), &rawEnv); err != nil {
		t.Fatalf("parse child env json failed: %v", err)
	}
	envKV := make(map[string]string, len(rawEnv))
	for _, entry := range rawEnv {
		if k, v, ok := strings.Cut(entry, "="); ok {
			if k == "no_proxy" {
				t.Fatal("lowercase no_proxy must be completely deleted from child env")
			}
			envKV[k] = v
		}
	}
	noProxyLower := "," + strings.ToLower(strings.ReplaceAll(envKV["NO_PROXY"], " ", "")) + ","
	for _, required := range []string{"corp.internal", "legacy.local", "127.0.0.1", "localhost", "::1"} {
		if !strings.Contains(noProxyLower, ","+required+",") {
			t.Fatalf("NO_PROXY=%q missing required entry %q", envKV["NO_PROXY"], required)
		}
	}
	if _, ok := envKV["STRIP_DEMO_ONE"]; ok {
		t.Fatal("STRIP_DEMO_ONE was not stripped")
	}
	if _, ok := envKV["STRIP_DEMO_TWO"]; ok {
		t.Fatal("STRIP_DEMO_TWO was not stripped")
	}
	if envKV["KEEP_DEMO_KEY"] != "alive" || envKV["CUSTOM_FLAG"] != "yes" || envKV["DEMO_PRIVATE_TMP"] != res.TempDir {
		t.Fatalf("unexpected child env: keep=%q custom=%q tmp=%q", envKV["KEEP_DEMO_KEY"], envKV["CUSTOM_FLAG"], envKV["DEMO_PRIVATE_TMP"])
	}
	if _, statErr := os.Stat(res.TempDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected tempDir %q removed after exit, statErr=%v", res.TempDir, statErr)
	}
}

func TestSandboxModesAndAllowWriteDirsGuard(t *testing.T) {
	_, helperPath := setupHelperBinary(t, "demo-cli")
	dataDir, wsDir := t.TempDir(), t.TempDir()
	home, _ := os.UserHomeDir()

	badDenied := []string{dataDir, filepath.Join(dataDir, "plugins"), filepath.Dir(dataDir)}
	if home != "" {
		badDenied = append(badDenied, home, filepath.Join(home, ".ssh"), filepath.Join(home, ".zshrc"))
	}
	for _, dir := range badDenied {
		_, err := validateAllowWriteDirs([]string{dir}, dataDir)
		assertErrCode(t, err, pluginapi.CodePermissionDenied)
	}
	_, relErr := validateAllowWriteDirs([]string{"relative/path"}, dataDir)
	assertErrCode(t, relErr, pluginapi.CodeInvalidArgument)
	if runtime.GOOS != "darwin" {
		return
	}
	if _, ok := sandbox.ProbeSeatbelt(); !ok {
		t.Skip("sandbox-exec unavailable in current environment")
	}

	col := newEventCollector()
	mgr := New(Config{DataDir: dataDir, OnEvent: col.onEvent})
	defer mgr.CloseAll()
	runWrite := func(mode, target string) int {
		req := helperSpawnReq(helperPath, "write-file")
		req.CWD, req.SandboxMode, req.Env["TARGET_FILE"] = wsDir, mode, target
		res, err := mgr.Spawn(context.Background(), "com.example.sb", req)
		if err != nil {
			t.Fatalf("spawn (%s) failed: %v", mode, err)
		}
		return col.waitExit(t, res.ProcID, 10*time.Second).ExitCode
	}
	if code := runWrite(SandboxModeWorkspaceWrite, filepath.Join(wsDir, "ws-ok.txt")); code != 0 {
		t.Fatalf("workspace-write must allow workspace write, exitCode=%d", code)
	}
	if code := runWrite(SandboxModeWorkspaceWrite, filepath.Join(dataDir, "blocked.txt")); code == 0 {
		t.Fatal("workspace-write must deny DataDir write")
	}
	if code := runWrite(SandboxModeReadOnly, filepath.Join(wsDir, "ro-blocked.txt")); code == 0 {
		t.Fatal("read-only must deny workspace write")
	}
	if code := runWrite(SandboxModeNone, filepath.Join(dataDir, "none-ok.txt")); code != 0 {
		t.Fatalf("sandboxMode=none must not wrap Seatbelt, exitCode=%d", code)
	}
}

func TestStderrSecretRedaction(t *testing.T) {
	_, helperPath := setupHelperBinary(t, "demo-cli")
	col := newEventCollector()
	mgr := New(Config{DataDir: t.TempDir(), OnEvent: col.onEvent})
	defer mgr.CloseAll()

	res, err := mgr.Spawn(context.Background(), "com.example.redact", helperHostSpawnReq(helperPath, "stderr-secrets"))
	if err != nil {
		t.Fatalf("spawn stderr-secrets failed: %v", err)
	}
	col.waitExit(t, res.ProcID, 10*time.Second)
	got := string(col.collectText(t, res.ProcID, "stderr"))
	if !strings.Contains(got, "[secret]") {
		t.Fatalf("expected [secret] in stderr, got %q", got)
	}
	for _, leak := range []string{
		"super_secret_bearer_token_99", "signatureSecretValue987654",
		"sk-proj-secretValue1234567890abcdef", "AIzaSyDummySecretValue1234567890abcdef12", "MIIEowIBAAKCAQEAsecret",
	} {
		if strings.Contains(got, leak) {
			t.Fatalf("stderr leaked raw secret %q", leak)
		}
	}
}

func TestOwnershipIsolationGrantAndQuotas(t *testing.T) {
	if !isolationBackendAvailable() {
		t.Skip("当前环境无可用的 procstdio OS 隔离后端")
	}
	_, helperPath := setupHelperBinary(t, "demo-cli")
	mgr := New(Config{DataDir: t.TempDir(), MaxPerPlugin: 2, MaxGlobal: 3})
	defer mgr.CloseAll()

	callerA := capgate.CallerIdentity{PluginID: "com.example.alpha", Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapProcessStdio, Binaries: []string{"demo-cli"}}}}
	callerB := capgate.CallerIdentity{PluginID: "com.example.beta", Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapProcessStdio, Binaries: []string{"demo-cli"}}}}
	callerDenied := capgate.CallerIdentity{PluginID: "com.example.gamma", Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapProcessStdio, Binaries: []string{"other-cli"}}}}
	_, grantErr := capCall(t, mgr, callerDenied, "spawn", helperSpawnReq(helperPath, "hold"))
	assertErrCode(t, grantErr, pluginapi.CodePermissionDenied)
	// 空 Capabilities 必须 fail-closed 拒绝，绝不允许绕过授权放行 resolve/spawn。
	callerEmpty := capgate.CallerIdentity{PluginID: "com.example.empty"}
	_, emptyResolveErr := capCall(t, mgr, callerEmpty, "resolve", ResolveRequest{Binary: "demo-cli", OverridePath: helperPath})
	assertErrCode(t, emptyResolveErr, pluginapi.CodePermissionDenied)
	_, emptySpawnErr := capCall(t, mgr, callerEmpty, "spawn", helperSpawnReq(helperPath, "hold"))
	assertErrCode(t, emptySpawnErr, pluginapi.CodePermissionDenied)

	spawnHold := func(caller capgate.CallerIdentity) (SpawnResult, error) {
		raw, err := capCall(t, mgr, caller, "spawn", helperSpawnReq(helperPath, "hold"))
		var out SpawnResult
		if err == nil {
			err = json.Unmarshal(raw, &out)
		}
		return out, err
	}
	pA1, err := spawnHold(callerA)
	if err != nil {
		t.Fatalf("spawn pA1: %v", err)
	}
	_, missErr := capCall(t, mgr, callerB, "kill", map[string]any{"procId": "proc-nonexistent", "force": true})
	missPE := assertErrCode(t, missErr, pluginapi.CodePermissionDenied)
	for _, tc := range []struct {
		action  string
		payload any
	}{
		{"write", map[string]string{"procId": pA1.ProcID, "dataBase64": base64.StdEncoding.EncodeToString([]byte("hi"))}},
		{"close_stdin", map[string]string{"procId": pA1.ProcID}},
		{"kill", map[string]any{"procId": pA1.ProcID, "force": true}},
	} {
		_, xerr := capCall(t, mgr, callerB, tc.action, tc.payload)
		if pe := assertErrCode(t, xerr, pluginapi.CodePermissionDenied); pe.Message != missPE.Message {
			t.Fatalf("ownership error leaked existence: got %q want %q", pe.Message, missPE.Message)
		}
	}
	if _, err := spawnHold(callerA); err != nil {
		t.Fatalf("spawn pA2: %v", err)
	}
	_, perErr := spawnHold(callerA)
	assertErrCode(t, perErr, pluginapi.CodeBusy)
	if _, err := spawnHold(callerB); err != nil {
		t.Fatalf("spawn pB1: %v", err)
	}
	_, globErr := spawnHold(callerB)
	assertErrCode(t, globErr, pluginapi.CodeBusy)
	mgr.ClosePlugin(callerA.PluginID)
	if mgr.ActiveCount(callerA.PluginID) != 0 || mgr.ActiveCount(callerB.PluginID) != 1 {
		t.Fatalf("unexpected active counts: A=%d B=%d", mgr.ActiveCount(callerA.PluginID), mgr.ActiveCount(callerB.PluginID))
	}
	mgr.CloseAll()
	if mgr.ActiveCount("") != 0 {
		t.Fatalf("expected 0 global active procs after CloseAll, got %d", mgr.ActiveCount(""))
	}
}

func TestProcessTreeReapAndTempCleanup(t *testing.T) {
	_, helperPath := setupHelperBinary(t, "demo-cli")
	col := newEventCollector()
	mgr := New(Config{DataDir: t.TempDir(), OnEvent: col.onEvent})
	defer mgr.CloseAll()

	req := helperHostSpawnReq(helperPath, "spawn-grandchild")
	req.CWDMode, req.TempDir = CWDModeIsolatedEmpty, true
	res, err := mgr.Spawn(context.Background(), "com.example.tree", req)
	if err != nil {
		t.Fatalf("spawn grandchild failed: %v", err)
	}

	var gcPID int
	var acc strings.Builder
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for gcPID == 0 {
		select {
		case ev := <-col.chunkCh:
			if ev.ProcID != res.ProcID || ev.Kind != "stdout" {
				continue
			}
			b, err := base64.StdEncoding.DecodeString(ev.DataBase64)
			if err != nil {
				t.Fatalf("decode stdout: %v", err)
			}
			acc.Write(b)
			if line, ok := strings.CutPrefix(strings.TrimSpace(acc.String()), "GRANDCHILD_PID="); ok {
				if parsed, perr := strconv.Atoi(strings.Fields(line)[0]); perr == nil && parsed > 0 {
					gcPID = parsed
				}
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for grandchild pid, captured=%q", acc.String())
		}
	}

	for _, dir := range []string{res.ResolvedCwd, res.TempDir} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("dir %q missing while running: %v", dir, err)
		}
	}
	mgr.ClosePlugin("com.example.tree")
	if mgr.ActiveCount("com.example.tree") != 0 {
		t.Fatalf("expected 0 active procs after ClosePlugin, got %d", mgr.ActiveCount("com.example.tree"))
	}
	for _, dir := range []string{res.TempDir, res.ResolvedCwd} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("expected %q removed after ClosePlugin, err=%v", dir, err)
		}
	}
	waitUntil(t, 5*time.Second, "parent and grandchild processes to terminate", func() bool {
		return !isProcessAlive(res.PID) && !isProcessAlive(gcPID)
	})
}

func TestHandleCapabilityEnforcesIsolationAndRejectsSandboxNone(t *testing.T) {
	_, helperPath := setupHelperBinary(t, "demo-cli")
	dataDir := t.TempDir()
	wsDir := t.TempDir()
	col := newEventCollector()
	mgr := New(Config{DataDir: dataDir, OnEvent: col.onEvent})
	t.Cleanup(mgr.CloseAll)

	// 1. 普通外部插件（含 market/local/env/空来源）经 HandleCapability 请求 sandboxMode="none"（含大小写变体）一律拦截且零派生。
	for _, origin := range []string{"market", "local", "env", ""} {
		caller := capgate.CallerIdentity{
			PluginID:     "com.example.sandboxed",
			Origin:       origin,
			Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapProcessStdio, Binaries: []string{"demo-cli"}}},
		}
		for _, mode := range []string{SandboxModeNone, "NONE", " none "} {
			req := helperHostSpawnReq(helperPath, "hold")
			req.SandboxMode = mode
			_, err := capCall(t, mgr, caller, "spawn", req)
			assertErrCode(t, err, pluginapi.CodePermissionDenied)
		}
	}
	if mgr.ActiveCount("") != 0 {
		t.Fatalf("拒绝 sandboxMode=none 后不应残留活跃子进程，got=%d", mgr.ActiveCount(""))
	}

	// 2. 即使宿主直接调 Spawn，只要 RequireIsolation=true 同样拒绝 SandboxModeNone（纵深防御）。
	directDeniedReq := helperHostSpawnReq(helperPath, "hold")
	directDeniedReq.RequireIsolation = true
	_, directErr := mgr.Spawn(context.Background(), "com.example.internal", directDeniedReq)
	assertErrCode(t, directErr, pluginapi.CodePermissionDenied)

	// 3. 当宿主 OS 隔离后端不可用时，外部插件经 HandleCapability 发起 spawn 必须 fail-closed 返回 isolation_unavailable。
	origSeatbelt := probeDarwinSeatbelt
	origBwrap := probeLinuxBwrap
	t.Cleanup(func() {
		probeDarwinSeatbelt = origSeatbelt
		probeLinuxBwrap = origBwrap
	})
	probeDarwinSeatbelt = func() (string, bool) { return "", false }
	probeLinuxBwrap = func() (string, bool) { return "", false }

	marketCaller := capgate.CallerIdentity{
		PluginID:     "com.example.market",
		Origin:       "market",
		Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapProcessStdio, Binaries: []string{"demo-cli"}}},
	}
	for _, mode := range []string{"", SandboxModeWorkspaceWrite, SandboxModeReadOnly} {
		rawPayload, err := json.Marshal(map[string]any{
			"binary":           "demo-cli",
			"overridePath":     helperPath,
			"args":             []string{"-test.run=^TestProcStdioHelperProcess$"},
			"env":              map[string]string{testHelperEnvKey: "hold"},
			"sandboxMode":      mode,
			"requireIsolation": false, // JSON 伪造字段必须被忽略
		})
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		_, capErr := mgr.HandleCapability(context.Background(), capgate.Request{
			Caller:     marketCaller,
			Capability: pluginapi.CapProcessStdio,
			Action:     "spawn",
			Payload:    rawPayload,
		})
		assertErrCode(t, capErr, pluginapi.CodeIsolationUnavailable)
	}
	if mgr.ActiveCount("") != 0 {
		t.Fatalf("隔离后端不可用时必须 fail-closed 零派生，got=%d", mgr.ActiveCount(""))
	}

	// 恢复隔离探测，验证宿主内部直调不受影响，且有隔离后端时 HandleCapability 真正套用 OS 写保护沙箱。
	probeDarwinSeatbelt = origSeatbelt
	probeLinuxBwrap = origBwrap

	hostRes, hostErr := mgr.Spawn(context.Background(), "com.example.host-internal", helperHostSpawnReq(helperPath, "print-env"))
	if hostErr != nil {
		t.Fatalf("宿主内部直调 Spawn 不应受 HandleCapability 策略阻塞：%v", hostErr)
	}
	if ev := col.waitExit(t, hostRes.ProcID, 10*time.Second); ev.ExitCode != 0 {
		t.Fatalf("宿主内部直调子进程退出码异常：%+v", ev)
	}

	if runtime.GOOS == "darwin" && isolationBackendAvailable() {
		targetBlocked := filepath.Join(dataDir, "escaped-via-cap.txt")
		rawPayload, err := json.Marshal(map[string]any{
			"binary":           "demo-cli",
			"overridePath":     helperPath,
			"args":             []string{"-test.run=^TestProcStdioHelperProcess$"},
			"cwd":              wsDir,
			"env":              map[string]string{testHelperEnvKey: "write-file", "TARGET_FILE": targetBlocked},
			"requireIsolation": false,
		})
		if err != nil {
			t.Fatalf("marshal isolated cap payload: %v", err)
		}
		spawnRaw, capErr := mgr.HandleCapability(context.Background(), capgate.Request{
			Caller:     marketCaller,
			Capability: pluginapi.CapProcessStdio,
			Action:     "spawn",
			Payload:    rawPayload,
		})
		if capErr != nil {
			t.Fatalf("具备隔离后端时普通插件默认隔离 spawn 应成功：%v", capErr)
		}
		var spawned SpawnResult
		if err := json.Unmarshal(spawnRaw, &spawned); err != nil {
			t.Fatalf("decode spawn result: %v", err)
		}
		if ev := col.waitExit(t, spawned.ProcID, 10*time.Second); ev.ExitCode == 0 {
			t.Fatal("普通插件经 HandleCapability 拉起的子进程必须受 OS 隔离限制，禁止写入宿主 DataDir")
		}
		if _, statErr := os.Stat(targetBlocked); !os.IsNotExist(statErr) {
			t.Fatalf("DataDir 目标文件不应被写入：%v", statErr)
		}
	}
}
