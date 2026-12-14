// contract_portability_test.go 通过仓库外独立 Go 模块零源码改写编译与真实 OS 沙箱子进程，
// 验证 ops/sessioncards 与 ops/usage 在内置 InMemoryTransport 和外部 SandboxLauncher 双传输下的完全行为等价，
// 以及外置空入口大页与废弃 host_native/nativeView 清单的严格拒载。
package pluginruntime

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/core/session"
	"plume/internal/plugin/builtin/ops/sessioncards"
	"plume/internal/plugin/builtin/ops/usage"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/runtime/capext"
	pluginsandbox "plume/internal/plugin/sandbox"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	portableSessionCardsID    = "official.session-status-cards"
	portableUsageID           = "official.usage"
	portableUsageNoEntryID    = "official.usage-noentry"
	portableUsageHostNativeID = "official.usage-hostnative"
	portableUsageNativeViewID = "official.usage-nativeview"
	portableKeyID             = "portability-k1"
)

func portabilityRepoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	// internal/plugin/runtime/contract_portability_test.go 上溯三级即为仓库根目录。
	root := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "pkg", "go.mod")); err != nil {
		t.Fatalf("resolved repo root %q missing pkg/go.mod: %v", root, err)
	}
	return root
}

func assertOutsideRepoRoot(t *testing.T, repoRoot, dir string) {
	t.Helper()
	rel, err := filepath.Rel(e2eEvalDir(repoRoot), e2eEvalDir(dir))
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("portable standalone module dir %q must live outside repo root %q", dir, repoRoot)
	}
}

func copyProductionPackageTree(t *testing.T, srcDir, dstDir string) int {
	t.Helper()
	copiedGoFiles := 0
	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dstDir, 0o700)
		}
		targetPath := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(targetPath, 0o700)
		}
		if strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(targetPath, raw, 0o600); err != nil {
			return err
		}
		if strings.HasSuffix(d.Name(), ".go") {
			copiedGoFiles++
		}
		return nil
	})
	e2eMust(t, err, "copy production package "+srcDir)
	if copiedGoFiles == 0 {
		t.Fatalf("no production .go files copied from %q", srcDir)
	}
	return copiedGoFiles
}

func buildOutOfRepoPortablePlugin(
	t *testing.T,
	repoRoot, modulePath, subPkgName, srcPkgRel, mainSrc string,
) ([]byte, string) {
	t.Helper()
	modDir := e2eEvalDir(t.TempDir())
	assertOutsideRepoRoot(t, repoRoot, modDir)

	srcDir := filepath.Join(repoRoot, filepath.FromSlash(srcPkgRel))
	dstPkgDir := filepath.Join(modDir, subPkgName)
	copyProductionPackageTree(t, srcDir, dstPkgDir)

	pkgDir := filepath.Join(repoRoot, "pkg")
	goMod := fmt.Sprintf(
		"module %s\n\ngo 1.22.0\n\nrequire github.com/wJiaaa/plume/pkg v0.0.0\n\nreplace github.com/wJiaaa/plume/pkg => %s\n",
		modulePath,
		filepath.ToSlash(pkgDir),
	)
	e2eWriteFile(t, filepath.Join(modDir, "go.mod"), []byte(goMod), 0o600)
	e2eWriteFile(t, filepath.Join(modDir, "cmd", "plugin", "main.go"), []byte(mainSrc), 0o600)

	outBin := filepath.Join(modDir, "portable-"+subPkgName+e2eExeExt())
	cmd := exec.Command("go", "build", "-ldflags=-s -w", "-o", outBin, "./cmd/plugin")
	cmd.Dir = modDir
	cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0", "GOMAXPROCS=2")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("out-of-repo go build failed for %s: %v\n%s", modulePath, err, string(out))
	}

	binBytes, err := os.ReadFile(outBin)
	e2eMust(t, err, "read portable binary "+modulePath)
	return binBytes, e2eSHA256Hex(binBytes)
}

func preparePortableExternalPlugin(
	t *testing.T,
	pluginsDir string,
	manifest pluginapi.Manifest,
	binBytes []byte,
	binSHA string,
	uiFS fs.FS,
	priv ed25519.PrivateKey,
) (string, pluginapi.Manifest) {
	t.Helper()
	target := pluginhost.CurrentPlatform()
	artPath := "bin/" + target + "/plugin" + e2eExeExt()
	pluginDir := filepath.Join(pluginsDir, manifest.ID)
	e2eWriteFile(t, filepath.Join(pluginDir, filepath.FromSlash(artPath)), binBytes, 0o700)

	if uiFS != nil {
		err := fs.WalkDir(uiFS, "ui", func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			raw, err := fs.ReadFile(uiFS, p)
			if err != nil {
				return err
			}
			e2eWriteFile(t, filepath.Join(pluginDir, filepath.FromSlash(p)), raw, 0o600)
			return nil
		})
		e2eMust(t, err, "copy ui assets for "+manifest.ID)
	}

	manifest.Artifacts = map[string]pluginapi.Artifact{
		target: {
			Path:   artPath,
			SHA256: binSHA,
			Size:   int64(len(binBytes)),
		},
	}
	return pluginDir, manifest
}

func finalizeSignedManifestFiles(t *testing.T, pluginDir string, manifest pluginapi.Manifest, priv ed25519.PrivateKey) {
	t.Helper()
	rawManifest, err := json.Marshal(manifest)
	e2eMust(t, err, "marshal manifest "+manifest.ID)
	e2eWriteFile(t, filepath.Join(pluginDir, "manifest.json"), rawManifest, 0o600)

	sigRaw, err := pluginhost.SignManifest(rawManifest, portableKeyID, priv)
	e2eMust(t, err, "sign manifest "+manifest.ID)
	e2eWriteFile(t, filepath.Join(pluginDir, "manifest.sig"), sigRaw, 0o600)
}

func installSignedExternalPlugin(
	t *testing.T,
	pluginsDir string,
	manifest pluginapi.Manifest,
	binBytes []byte,
	binSHA string,
	uiFS fs.FS,
	priv ed25519.PrivateKey,
) string {
	t.Helper()
	pluginDir, ready := preparePortableExternalPlugin(t, pluginsDir, manifest, binBytes, binSHA, uiFS, priv)
	e2eMust(t, ready.Validate(), "manifest.Validate "+ready.ID)
	finalizeSignedManifestFiles(t, pluginDir, ready, priv)
	return pluginDir
}

func installForgedBuiltinNamespacePlugin(
	t *testing.T,
	pluginsDir string,
	manifest pluginapi.Manifest,
	binBytes []byte,
	binSHA string,
	uiFS fs.FS,
	priv ed25519.PrivateKey,
) string {
	t.Helper()
	pluginDir, forged := preparePortableExternalPlugin(t, pluginsDir, manifest, binBytes, binSHA, uiFS, priv)
	var perr *pluginapi.Error
	if err := forged.Validate(); !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidManifest {
		t.Fatalf("forged %q must fail manifest.Validate with CodeInvalidManifest, got %v", forged.ID, err)
	}
	finalizeSignedManifestFiles(t, pluginDir, forged, priv)
	return pluginDir
}

func newRealSandboxLauncher(t *testing.T) *e2eTrackedLauncher {
	t.Helper()
	var extraEnv []string
	if tz := strings.TrimSpace(os.Getenv("TZ")); tz != "" {
		extraEnv = append(extraEnv, "TZ="+tz)
	}
	base := pluginsandbox.NewLauncher(pluginsandbox.Options{ExtraEnv: extraEnv})
	if !base.Available() {
		if runtime.GOOS == "darwin" {
			t.Fatal("macOS Seatbelt SandboxLauncher must be available")
		}
		t.Skipf("OS SandboxLauncher unavailable on %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return &e2eTrackedLauncher{base: base}
}

func assertCatalogPhaseReady(t *testing.T, rt *Runtime, pluginID string, wantOrigin pluginhost.PluginOrigin) {
	t.Helper()
	e2eWaitUntil(t, 8*time.Second, pluginID+" reaches PhaseReady", func() bool {
		for _, e := range rt.CatalogSnapshot() {
			if e.ID == pluginID {
				return e.Origin == string(wantOrigin) &&
					e.Status == "enabled" &&
					e.Phase == string(pluginhost.PhaseReady)
			}
		}
		return false
	})
}

func assertForgedBuiltinNamespaceRejected(t *testing.T, rt *Runtime, spoofID string) {
	t.Helper()
	entry, ok := e2eFindEntry(rt, spoofID)
	if !ok {
		t.Fatalf("expected forged external %q to be discovered as rejected entry", spoofID)
	}
	if entry.Status != pluginhost.StatusDisabled || entry.DisabledCode != pluginapi.CodeInvalidManifest {
		t.Fatalf("forged external %q must be rejected with CodeInvalidManifest, got %+v", spoofID, entry)
	}
	if !strings.Contains(entry.DisabledReason, "reserved plume.* namespace") {
		t.Fatalf("expected reserved namespace reason for %q, got %q", spoofID, entry.DisabledReason)
	}
	if pid, running := rt.Host().RunningPID(spoofID); running || pid != 0 {
		t.Fatalf("forged external %q must never start a process, pid=%d", spoofID, pid)
	}
}

type sessionCardsFlowResult struct {
	approval  pluginsurface.SessionRowDecoration
	completed pluginsurface.SessionRowDecoration
}

func runSessionCardsPortabilityFlow(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	pluginID string,
	wantOrigin pluginhost.PluginOrigin,
	surfaceMu *sync.Mutex,
	surfaceState *pluginsurface.State,
) sessionCardsFlowResult {
	t.Helper()

	assertCatalogPhaseReady(t, rt, pluginID, wantOrigin)
	if wantOrigin == pluginhost.OriginBuiltin {
		if pid, running := rt.Host().RunningPID(pluginID); !running || pid != 0 {
			t.Fatalf("builtin %q must run in-process via InMemoryTransport with pid=0, got running=%v pid=%d", pluginID, running, pid)
		}
		if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
			t.Fatalf("builtin %q must have 0 external OS RunningProcs, got %+v", pluginID, stats)
		}
	} else {
		pid, running := rt.Host().RunningPID(pluginID)
		if !running || pid <= 0 {
			t.Fatalf("external %q must run in real sandbox subprocess with PID > 0, got running=%v pid=%d", pluginID, running, pid)
		}
	}

	// 等待插件完成 OnStarted 并发布初始 native_settings，确保 readyCh 已关闭。
	e2eWaitUntil(t, 5*time.Second, pluginID+" initial native_settings published", func() bool {
		surfaceMu.Lock()
		defer surfaceMu.Unlock()
		return len(surfaceState.NativeSettingsFor(pluginID)) > 0
	})

	const sid = "sess-portability-cards"
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	tWait := t0.Add(time.Minute + 43*time.Second)
	tWaitRepeat := tWait.Add(50 * time.Second)
	tResume := tWait.Add(60 * time.Second)
	tDone := t0.Add(2*time.Minute + 27*time.Second)
	tOpen := tDone.Add(5 * time.Second)

	readDec := func() (pluginsurface.SessionRowDecoration, bool) {
		surfaceMu.Lock()
		defer surfaceMu.Unlock()
		return surfaceState.SessionRowDecoration(sid)
	}

	// 1. 投递 turn.started，并经同步 MountUI 屏障确保该事件在后续 session.status 前落定。
	rt.PublishObservationPayload("turn.started", sid, SessionLifecyclePayload{
		TimestampMs: t0.UnixMilli(),
	})
	_, _, err := rt.MountUI(ctx, pluginID, pluginapi.UIMountRequest{
		Kind:      pluginapi.UISlotNativeSettings,
		SurfaceID: "settings",
		SlotID:    "settings",
	})
	e2eMust(t, err, pluginID+" mount sync after turn.started")

	// 2. 投递 session.status(waitingCount=1)：核验琥珀色 ToneWarning + 冻结耗时胶囊 01:43 + circle-help 尾部图标。
	rt.PublishObservationPayload("session.status", sid, SessionStatusSnapshot{
		Running:      true,
		WaitingCount: 1,
		StartedAtMs:  t0.UnixMilli(),
		ObservedAtMs: tWait.UnixMilli(),
	})
	var approvalDec pluginsurface.SessionRowDecoration
	e2eWaitUntil(t, 5*time.Second, pluginID+" waiting approval decoration", func() bool {
		dec, ok := readDec()
		if !ok || !dec.Active || dec.Tone != pluginsurface.ToneWarning || dec.PillText != "01:43" {
			return false
		}
		approvalDec = dec
		return true
	})
	if approvalDec.Owner != pluginID ||
		!approvalDec.HasPill ||
		approvalDec.PillIcon != "" ||
		!approvalDec.PillMono ||
		approvalDec.PillTooltip == "" ||
		approvalDec.TrailingIcon != "circle-help" ||
		approvalDec.TrailingTooltip == "" ||
		!approvalDec.HideLeadingStatus ||
		!approvalDec.HideUpdatedAt {
		t.Fatalf("%s unexpected approval SessionRowDecoration: %+v", pluginID, approvalDec)
	}

	// 再次推送推进 50 秒的 waitingCount=1 状态，核验耗时胶囊仍冻结在 01:43。
	rt.PublishObservationPayload("session.status", sid, SessionStatusSnapshot{
		Running:      true,
		WaitingCount: 1,
		StartedAtMs:  t0.UnixMilli(),
		ObservedAtMs: tWaitRepeat.UnixMilli(),
	})
	_, _, err = rt.MountUI(ctx, pluginID, pluginapi.UIMountRequest{
		Kind:      pluginapi.UISlotNativeSettings,
		SurfaceID: "settings",
		SlotID:    "settings",
	})
	e2eMust(t, err, pluginID+" mount sync after frozen repeat")
	if frozenDec, ok := readDec(); !ok || frozenDec != approvalDec {
		t.Fatalf("%s frozen approval decoration changed: ok=%v got=%+v want=%+v", pluginID, ok, frozenDec, approvalDec)
	}

	// 3. 投递 session.status(waitingCount=0) 解除待审批并确认旧琥珀框清除，随后投递 turn.finished(completed)。
	rt.PublishObservationPayload("session.status", sid, SessionStatusSnapshot{
		Running:      true,
		WaitingCount: 0,
		StartedAtMs:  t0.UnixMilli(),
		ObservedAtMs: tResume.UnixMilli(),
	})
	e2eWaitUntil(t, 5*time.Second, pluginID+" clear approval decoration on resume", func() bool {
		_, ok := readDec()
		return !ok
	})

	rt.PublishObservationPayload("turn.finished", sid, SessionLifecyclePayload{
		Outcome:     string(pluginapi.OutcomeCompleted),
		Text:        string(pluginapi.OutcomeCompleted),
		TimestampMs: tDone.UnixMilli(),
	})
	var completedDec pluginsurface.SessionRowDecoration
	e2eWaitUntil(t, 5*time.Second, pluginID+" completed green decoration", func() bool {
		dec, ok := readDec()
		if !ok || !dec.Active || dec.Tone != pluginsurface.ToneSuccess || dec.PillText != "02:27" {
			return false
		}
		completedDec = dec
		return true
	})
	if completedDec.Owner != pluginID ||
		!completedDec.HasPill ||
		completedDec.PillIcon != "check" ||
		!completedDec.PillMono ||
		completedDec.PillTooltip == "" ||
		completedDec.TrailingIcon != "" ||
		completedDec.TrailingTooltip != "" ||
		!completedDec.HideLeadingStatus ||
		!completedDec.HideUpdatedAt {
		t.Fatalf("%s unexpected completed SessionRowDecoration: %+v", pluginID, completedDec)
	}

	// 4. 投递 session.opened，核验完成态绿色装饰立即清除。
	rt.PublishObservationPayload("session.opened", sid, SessionLifecyclePayload{
		TimestampMs: tOpen.UnixMilli(),
	})
	e2eWaitUntil(t, 5*time.Second, pluginID+" clear decoration on session.opened", func() bool {
		_, ok := readDec()
		return !ok
	})

	return sessionCardsFlowResult{
		approval:  approvalDec,
		completed: completedDec,
	}
}

func TestContractPortabilitySessionCards(t *testing.T) {
	t.Setenv(pluginapi.EnvPluginLocale, "")
	ctx := context.Background()
	repoRoot := portabilityRepoRoot(t)

	// 1. 在仓库外独立 Go 模块零改写编译 ops/sessioncards 为外部二进制（仅依赖 github.com/wJiaaa/plume/pkg）。
	sessionCardsMainSrc := `package main

import (
	"context"
	"os"

	"example.com/portable-sessioncards/sessioncards"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func main() {
	srv, _ := sessioncards.NewServer(pluginapi.Identity{
		ID:      "official.session-status-cards",
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	}, nil)
	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`
	binBytes, binSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-sessioncards",
		"sessioncards",
		"internal/plugin/builtin/ops/sessioncards",
		sessionCardsMainSrc,
	)

	// 2. 运行内置 InMemoryTransport 路径（注入 DenySandboxLauncher 证明零外部子进程）。
	var builtinSurfMu sync.Mutex
	builtinSurf := pluginsurface.NewState(nil)
	builtinRT := NewWithConfig(pluginhost.Config{
		DataDir:  e2eEvalDir(t.TempDir()),
		Launcher: pluginhost.DenySandboxLauncher{},
	}, func(fn func()) {
		builtinSurfMu.Lock()
		defer builtinSurfMu.Unlock()
		fn()
	})
	t.Cleanup(func() { _ = builtinRT.Close(context.Background()) })
	builtinRT.Attach(builtinSurf.SetSurfaces)

	builtinManifest, builtinRunStream := sessioncards.ContractSpec(pluginapi.Identity{
		ID:      sessioncards.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	}, nil)
	e2eMust(t, builtinRT.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest:  builtinManifest,
		RunStream: builtinRunStream,
	}), "register builtin sessioncards")
	e2eMust(t, builtinRT.RefreshAndSync(ctx), "builtin sessioncards RefreshAndSync")

	builtinRes := runSessionCardsPortabilityFlow(
		t, ctx, builtinRT, sessioncards.PluginID, pluginhost.OriginBuiltin, &builtinSurfMu, builtinSurf,
	)

	// 3. 运行外部发现 + 真实 OS SandboxLauncher 路径，同时验证伪造 plume.* 命名空间仍被拦截。
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "generate ed25519 key")

	extDataDir := e2eEvalDir(t.TempDir())
	extPluginsDir := filepath.Join(extDataDir, "plugins")
	extStagingDir := filepath.Join(extDataDir, ".plugin-staging")

	_, extManifest := sessioncards.NewServer(pluginapi.Identity{
		ID:      portableSessionCardsID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	}, nil)
	installSignedExternalPlugin(t, extPluginsDir, extManifest, binBytes, binSHA, nil, priv)

	// 故意以合法 Ed25519 签名安装伪造 plume.session-status-cards，验证外部发现保留命名空间红线不退让。
	_, spoofManifest := sessioncards.NewServer(pluginapi.Identity{
		ID:      sessioncards.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	}, nil)
	installForgedBuiltinNamespacePlugin(t, extPluginsDir, spoofManifest, binBytes, binSHA, nil, priv)

	sandboxLauncher := newRealSandboxLauncher(t)
	var extSurfMu sync.Mutex
	extSurf := pluginsurface.NewState(nil)
	extRT := NewWithConfig(pluginhost.Config{
		DataDir:    extDataDir,
		StagingDir: extStagingDir,
		PluginRoots: []pluginhost.PluginRoot{
			{Origin: pluginhost.OriginMarket, Dir: extPluginsDir},
		},
		Launcher: sandboxLauncher,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{
				KeyID:           portableKeyID,
				PublicKey:       pub,
				AllowedPrefixes: []string{"official.", "plume."},
			}},
		},
	}, func(fn func()) {
		extSurfMu.Lock()
		defer extSurfMu.Unlock()
		fn()
	})
	t.Cleanup(func() {
		_ = extRT.Close(context.Background())
		sandboxLauncher.assertZeroResidual(t)
	})
	extRT.Attach(extSurf.SetSurfaces)
	e2eMust(t, extRT.RefreshAndSync(ctx), "external sessioncards RefreshAndSync")
	assertForgedBuiltinNamespaceRejected(t, extRT, sessioncards.PluginID)

	extRes := runSessionCardsPortabilityFlow(
		t, ctx, extRT, portableSessionCardsID, pluginhost.OriginMarket, &extSurfMu, extSurf,
	)

	// 4. 逐字段比对内置与外部双传输产出的 SessionRowDecoration（仅 Owner 按发行身份不同）。
	builtinApproval := builtinRes.approval
	extApproval := extRes.approval
	builtinApproval.Owner = ""
	extApproval.Owner = ""
	if builtinApproval != extApproval {
		t.Fatalf("approval SessionRowDecoration mismatch across transports:\nbuiltin = %+v\nexternal= %+v", builtinRes.approval, extRes.approval)
	}

	builtinCompleted := builtinRes.completed
	extCompleted := extRes.completed
	builtinCompleted.Owner = ""
	extCompleted.Owner = ""
	if builtinCompleted != extCompleted {
		t.Fatalf("completed SessionRowDecoration mismatch across transports:\nbuiltin = %+v\nexternal= %+v", builtinRes.completed, extRes.completed)
	}
}

type portabilityModelOps struct {
	records   []session.SpendRecord
	pageSize  int
	scanCalls atomic.Int32
}

func (m *portabilityModelOps) Complete(_ context.Context, _ capext.ModelCompleteRequest) (capext.ModelCompleteResponse, error) {
	return capext.ModelCompleteResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "complete unused in portability test")
}

func (m *portabilityModelOps) GenerateImage(_ context.Context, _ capext.ModelImageRequest) (capext.ModelImageResponse, error) {
	return capext.ModelImageResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "image unused in portability test")
}

func (m *portabilityModelOps) ScanUsage(_ context.Context, req capext.UsageScanRequest) (json.RawMessage, error) {
	m.scanCalls.Add(1)
	pageReq := req
	if m.pageSize > 0 && (pageReq.Limit == 0 || pageReq.Limit > m.pageSize) {
		pageReq.Limit = m.pageSize
	}
	return capext.BuildUsageScanResponse(m.records, pageReq)
}

type portabilityExportDesktopOps struct {
	mu          sync.Mutex
	allowedDirs map[string]struct{}
	calls       int
	lastPlugin  string
	lastPath    string
}

func newPortabilityExportDesktopOps(authorizedDirs ...string) *portabilityExportDesktopOps {
	allowed := make(map[string]struct{}, len(authorizedDirs))
	for _, dir := range authorizedDirs {
		if trimmed := strings.TrimSpace(dir); trimmed != "" {
			allowed[e2eEvalDir(trimmed)] = struct{}{}
		}
	}
	return &portabilityExportDesktopOps{allowedDirs: allowed}
}

func (d *portabilityExportDesktopOps) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func (d *portabilityExportDesktopOps) ExportFileBytes(_ context.Context, pluginID, dir, filename string, data []byte) (capext.ExportFileResult, error) {
	realDir := e2eEvalDir(strings.TrimSpace(dir))
	d.mu.Lock()
	_, allowed := d.allowedDirs[realDir]
	d.mu.Unlock()
	if !allowed {
		return capext.ExportFileResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "export directory is not authorized")
	}
	cleanName := filepath.Base(strings.TrimSpace(filename))
	if cleanName == "" || cleanName == "." || cleanName == ".." {
		return capext.ExportFileResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid export filename")
	}
	dst := filepath.Join(realDir, cleanName)
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return capext.ExportFileResult{}, err
	}
	d.mu.Lock()
	d.calls++
	d.lastPlugin = pluginID
	d.lastPath = dst
	d.mu.Unlock()
	return capext.ExportFileResult{Path: dst, Size: int64(len(data))}, nil
}

func (d *portabilityExportDesktopOps) RegisterShortcut(context.Context, string, string, string, uint64) (capext.ShortcutStatus, error) {
	return capext.ShortcutStatus{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) UnregisterShortcut(context.Context, string, string, uint64) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) ReleaseShortcut(string, string, uint64) {}
func (d *portabilityExportDesktopOps) ShortcutStatus(context.Context, string, string) (capext.ShortcutStatus, error) {
	return capext.ShortcutStatus{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) ScreenPermissionCheck(context.Context) (capext.ScreenPermission, error) {
	return capext.ScreenPermission{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) ScreenPermissionGuide(context.Context) (capext.ScreenPermission, error) {
	return capext.ScreenPermission{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) CaptureInteractive(context.Context, string, capext.CaptureInteractiveRequest) (capext.CaptureInteractiveResult, error) {
	return capext.CaptureInteractiveResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) ShowOverlayToast(context.Context, capext.OverlayToastRequest) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) OpenPin(context.Context, string, capext.ScreenPinOpenRequest) (string, error) {
	return "", pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) ClosePin(context.Context, string, string) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) CloseAllPins(context.Context, string) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) WriteClipboardText(context.Context, string) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) WriteClipboardImage(context.Context, string) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (d *portabilityExportDesktopOps) ExportMediaFile(context.Context, string, string, string, string) (capext.ExportFileResult, error) {
	return capext.ExportFileResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}

func buildUsagePortabilityDataset(t *testing.T, ctx context.Context) (*session.Store, []session.SpendRecord) {
	t.Helper()
	store, err := session.Open(ctx, filepath.Join(e2eEvalDir(t.TempDir()), "sessions.db"))
	e2eMust(t, err, "open portability session store")
	t.Cleanup(func() { _ = store.Close() })

	sActive, err := store.Create(ctx)
	e2eMust(t, err, "create active session")
	sArchived, err := store.Create(ctx)
	e2eMust(t, err, "create archived session")
	_, err = store.SetArchived(ctx, sArchived.ID, true)
	e2eMust(t, err, "archive session")
	sHistorical, err := store.Create(ctx)
	e2eMust(t, err, "create historical session")
	_, err = store.SetArchived(ctx, sHistorical.ID, true)
	e2eMust(t, err, "archive historical session")

	iPtr := func(v int) *int { return &v }
	i64Ptr := func(v int64) *int64 { return &v }
	f64Ptr := func(v float64) *float64 { return &v }
	causePtr := func(c session.CacheMissCause) *session.CacheMissCause { return &c }

	now := time.Now().In(time.Local)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	tsToday := todayStart.Add(9*time.Hour + 15*time.Minute + 30*time.Second + 456*time.Millisecond).UnixMilli()
	tsYesterday := todayStart.AddDate(0, 0, -1).Add(14*time.Hour + 22*time.Minute + 10*time.Second + 789*time.Millisecond).UnixMilli()
	tsThreeDaysAgo := todayStart.AddDate(0, 0, -3).Add(11*time.Hour + 5*time.Minute + 42*time.Second + 123*time.Millisecond).UnixMilli()
	tsHistorical := todayStart.AddDate(0, 0, -40).Add(8*time.Hour + 30*time.Minute + 654*time.Millisecond).UnixMilli()

	records := []session.SpendRecord{
		{
			ID: 101, SessionID: sActive.ID, Timestamp: tsToday,
			Provider: "anthropic", Model: "claude-4-sonnet",
			Input: 1200, Output: 600, CacheRead: 4200, CacheWrite: 300,
			Cost: 0.145, Priced: true,
			DurationMS: i64Ptr(3600), FirstTokenMS: i64Ptr(420), StreamMS: i64Ptr(2400), ThinkingMS: i64Ptr(780),
			Turns: iPtr(3), Tools: iPtr(4), ToolErrors: iPtr(1), ToolMS: i64Ptr(950),
			Parts: session.SpendParts{
				System:         f64Ptr(520),
				Instructions:   f64Ptr(310),
				Skills:         f64Ptr(205),
				ToolDefs:       f64Ptr(415),
				User:           f64Ptr(1050),
				Injected:       f64Ptr(240),
				Assistant:      f64Ptr(1300),
				ToolResults:    f64Ptr(1460),
				OutputThinking: f64Ptr(180),
				OutputReply:    f64Ptr(420),
			},
			MissTokens: iPtr(2400), MissCost: f64Ptr(0.062), MissCause: causePtr(session.MissCauseTools),
		},
		{
			// priced=false 触发 HasUnpriced；stream_ms=50 < MinStreamMS 不计入速度；miss=800 < 1024 过滤；含公式注入字符。
			ID: 102, SessionID: sArchived.ID, Timestamp: tsToday + 1800*1000 + 321,
			Provider: "+openai-lab", Model: "=CMD|' /C calc'!A0",
			Input: 350, Output: 120, CacheRead: 0, CacheWrite: 50,
			Cost: 0, Priced: false,
			DurationMS: i64Ptr(550), FirstTokenMS: i64Ptr(180), StreamMS: i64Ptr(50),
			Turns:      iPtr(1),
			MissTokens: iPtr(800), MissCost: f64Ptr(0.01), MissCause: causePtr(session.MissCausePrompt),
		},
		{
			// 昨日记录含第 2 条 >= 1024 缓存未命中与 -/@/\t 公式防护字符样本。
			ID: 103, SessionID: "@SUM(A1:A2)", Timestamp: tsYesterday,
			Provider: "-vendor-west", Model: "\tgpt-5-mini",
			Input: 900, Output: 400, CacheRead: 1800, CacheWrite: 100,
			Cost: 0.088, Priced: true,
			DurationMS: i64Ptr(2200), FirstTokenMS: i64Ptr(300), StreamMS: i64Ptr(1600), ThinkingMS: i64Ptr(400),
			Turns: iPtr(2), Tools: iPtr(2), ToolErrors: iPtr(0), ToolMS: i64Ptr(450),
			Parts: session.SpendParts{
				System:      f64Ptr(200),
				User:        f64Ptr(400),
				Assistant:   f64Ptr(500),
				OutputReply: f64Ptr(400),
			},
			MissTokens: iPtr(1500), MissCost: f64Ptr(0.031), MissCause: causePtr(session.MissCauseCompaction),
		},
		{
			ID: 104, SessionID: sActive.ID, Timestamp: tsThreeDaysAgo,
			Provider: "anthropic", Model: "claude-4-opus",
			Input: 800, Output: 300, CacheRead: 1000, CacheWrite: 0,
			Cost: 0.21, Priced: true,
			DurationMS: i64Ptr(1900), FirstTokenMS: i64Ptr(260), StreamMS: i64Ptr(1200), ThinkingMS: i64Ptr(340),
			Turns: iPtr(4), Tools: iPtr(1), ToolErrors: iPtr(0), ToolMS: i64Ptr(200),
		},
		{
			// 40 天前历史记录：落于 7d 筛选窗外，但必须完整出现在 53 周热力图里，并使多页游标拉满 3 页。
			ID: 105, SessionID: sHistorical.ID, Timestamp: tsHistorical,
			Provider: "anthropic", Model: "claude-4-sonnet",
			Input: 5000, Output: 1100, CacheRead: 0, CacheWrite: 0,
			Cost: 0.52, Priced: true,
		},
	}
	return store, records
}

type usagePortabilityFlowResult struct {
	queryRaw         json.RawMessage
	filteredQueryRaw json.RawMessage
	report           usage.Report
	csvBytes         []byte
	notifyActions    []uischema.HostAction
	exportedPath     string
}

type usageQueryRPCWire struct {
	Locale    string       `json:"locale"`
	Providers []string     `json:"providers"`
	Report    usage.Report `json:"report"`
}

func runUsagePortabilityFlow(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	pluginID string,
	wantOrigin pluginhost.PluginOrigin,
	modelOps *portabilityModelOps,
	exportOps *portabilityExportDesktopOps,
	authorizedDir, unauthorizedDir string,
	notifyMu *sync.Mutex,
	notifyLog *[]uischema.HostAction,
) usagePortabilityFlowResult {
	t.Helper()

	// 0. 显式挂载 UISlotSettings，获取权威 (instanceGen, mountSeq) 后发起全部 UI RPC（I04/I16）。
	surfaceID := "ext:" + pluginID + ":" + usage.SettingsSlotID
	const mountSeq uint64 = 1
	_, instGen, err := rt.MountUI(ctx, pluginID, pluginapi.UIMountRequest{
		Kind:      pluginapi.UISlotSettings,
		SurfaceID: surfaceID,
		SlotID:    usage.SettingsSlotID,
		MountSeq:  mountSeq,
	})
	e2eMust(t, err, pluginID+" MountUI(usage settings)")

	// 1. 调用 usage.query（7d 全量，跨 3 页 CapUsageScan + CapSessionsRead）。
	queryArgs, err := json.Marshal(map[string]any{
		"filter": map[string]any{
			"range":   "7d",
			"metric":  "tokens",
			"groupBy": "model",
		},
	})
	e2eMust(t, err, "marshal usage.query args")
	queryResp, err := rt.InvokeUIRPC(ctx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    "usage.query",
		Args:      queryArgs,
	})
	e2eMust(t, err, pluginID+" InvokeUIRPC(usage.query)")

	if wantOrigin == pluginhost.OriginBuiltin {
		if pid, running := rt.Host().RunningPID(pluginID); !running || pid != 0 {
			t.Fatalf("builtin %q must run in-process via InMemoryTransport with pid=0, got running=%v pid=%d", pluginID, running, pid)
		}
		if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
			t.Fatalf("builtin %q must not spawn external OS subprocess, stats=%+v", pluginID, stats)
		}
	} else {
		pid, running := rt.Host().RunningPID(pluginID)
		if !running || pid <= 0 {
			t.Fatalf("external %q must execute inside real sandbox subprocess, running=%v pid=%d", pluginID, running, pid)
		}
	}
	if calls := modelOps.scanCalls.Load(); calls < 3 {
		t.Fatalf("%s expected multi-page CapUsageScan (>=3 pages), got %d", pluginID, calls)
	}

	var decoded usageQueryRPCWire
	e2eMust(t, json.Unmarshal(queryResp.Result, &decoded), pluginID+" decode usage.query response")
	rep := decoded.Report
	if !rep.RangeValid || rep.FilteredCount != 4 || !rep.KPI.HasUnpriced || rep.KPI.UnpricedCount != 1 {
		t.Fatalf("%s unexpected KPI summary: count=%d kpi=%+v", pluginID, rep.FilteredCount, rep.KPI)
	}
	if rep.KPI.TotalTokens != 5120 || rep.KPI.SpeedSamples != 3 || !rep.KPI.CacheHitValid {
		t.Fatalf("%s unexpected KPI metrics: %+v", pluginID, rep.KPI)
	}
	if len(rep.TokenParts.Slices) != 10 || rep.TokenParts.TotalParts <= 0 {
		t.Fatalf("%s unexpected TokenParts: %+v", pluginID, rep.TokenParts)
	}
	if len(rep.Timing.Slices) != 4 || rep.Timing.SessionCount < 3 || rep.Timing.ArchivedSessions < 1 {
		t.Fatalf("%s unexpected Timing breakdown: %+v", pluginID, rep.Timing)
	}
	if rep.CacheMiss.Threshold != usage.CacheMissThreshold || rep.CacheMiss.MissCount != 2 || rep.CacheMiss.TotalMissTokens != 3900 {
		t.Fatalf("%s unexpected CacheMiss summary: %+v", pluginID, rep.CacheMiss)
	}
	if rep.Heatmap.Weeks != usage.HeatmapWeeks || len(rep.Heatmap.Cells) != usage.HeatmapWeeks*7 || rep.Heatmap.ActiveDays != 4 {
		t.Fatalf("%s unexpected Heatmap summary: weeks=%d cells=%d activeDays=%d", pluginID, rep.Heatmap.Weeks, len(rep.Heatmap.Cells), rep.Heatmap.ActiveDays)
	}

	// 2. 追加一次按供应商与成本维度的过滤查询，核验筛选与分组语义同样跨传输一致。
	filteredArgs, err := json.Marshal(map[string]any{
		"filter": map[string]any{
			"range":    "7d",
			"provider": "anthropic",
			"metric":   "cost",
			"groupBy":  "model_provider",
		},
	})
	e2eMust(t, err, "marshal filtered usage.query args")
	filteredResp, err := rt.InvokeUIRPC(ctx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    "usage.query",
		Args:      filteredArgs,
	})
	e2eMust(t, err, pluginID+" InvokeUIRPC(filtered usage.query)")

	// 3. 验证 usage.exportCsv：空目录、用户取消、未授权目录均零写盘；授权目录经 CapFilesExport 落盘并触发 HostActionNotify。
	assertEmptyDir := func(dir, label string) {
		t.Helper()
		entries, rerr := os.ReadDir(dir)
		e2eMust(t, rerr, "readdir "+label)
		if len(entries) != 0 {
			t.Fatalf("%s expected zero files in %s, got %d", pluginID, label, len(entries))
		}
	}

	emptyDirArgs, _ := json.Marshal(map[string]any{"dir": "   "})
	if _, err := rt.InvokeUIRPC(ctx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    "usage.exportCsv",
		Args:      emptyDirArgs,
	}); err == nil {
		t.Fatalf("%s empty export dir must fail", pluginID)
	} else {
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
			t.Fatalf("%s empty dir expected CodeInvalidArgument, got %v", pluginID, err)
		}
	}

	cancelArgs, _ := json.Marshal(map[string]any{"dir": authorizedDir, "cancelled": true})
	if _, err := rt.InvokeUIRPC(ctx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    "usage.exportCsv",
		Args:      cancelArgs,
	}); err == nil {
		t.Fatalf("%s cancelled export must fail", pluginID)
	} else {
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeCancelled {
			t.Fatalf("%s cancelled export expected CodeCancelled, got %v", pluginID, err)
		}
	}

	unauthArgs, _ := json.Marshal(map[string]any{
		"dir":      unauthorizedDir,
		"filename": "blocked.csv",
		"filter":   map[string]any{"range": "7d"},
	})
	if _, err := rt.InvokeUIRPC(ctx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    "usage.exportCsv",
		Args:      unauthArgs,
	}); err == nil {
		t.Fatalf("%s unauthorized export dir must fail", pluginID)
	} else {
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("%s unauthorized dir expected CodePermissionDenied, got %v", pluginID, err)
		}
	}
	if exportOps.callCount() != 0 {
		t.Fatalf("%s empty/cancelled/unauthorized exports must write 0 files, got %d", pluginID, exportOps.callCount())
	}
	assertEmptyDir(authorizedDir, "authorizedDir before export")
	assertEmptyDir(unauthorizedDir, "unauthorizedDir")

	const fixedFilename = "portability-usage.csv"
	okExportArgs, _ := json.Marshal(map[string]any{
		"dir":      authorizedDir,
		"filename": fixedFilename,
		"filter":   map[string]any{"range": "7d"},
	})
	exportResp, err := rt.InvokeUIRPC(ctx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    "usage.exportCsv",
		Args:      okExportArgs,
	})
	e2eMust(t, err, pluginID+" authorized usage.exportCsv")
	if exportOps.callCount() != 1 {
		t.Fatalf("%s expected exactly 1 CapFilesExport save, got %d", pluginID, exportOps.callCount())
	}

	var exportMeta struct {
		Path     string `json:"path"`
		Filename string `json:"filename"`
		Rows     int    `json:"rows"`
		Size     int64  `json:"size"`
	}
	e2eMust(t, json.Unmarshal(exportResp.Result, &exportMeta), pluginID+" decode usage.exportCsv response")
	wantPath := filepath.Join(e2eEvalDir(authorizedDir), fixedFilename)
	if exportMeta.Path != wantPath || exportMeta.Filename != fixedFilename || exportMeta.Rows != 4 {
		t.Fatalf("%s unexpected export response: %+v (wantPath=%q)", pluginID, exportMeta, wantPath)
	}
	csvBytes, err := os.ReadFile(wantPath)
	e2eMust(t, err, pluginID+" read exported csv from disk")
	if int64(len(csvBytes)) != exportMeta.Size || !bytes.HasPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("%s exported csv size/BOM invalid: len=%d meta.Size=%d", pluginID, len(csvBytes), exportMeta.Size)
	}
	csvStr := string(csvBytes)
	for _, needle := range []string{"'=CMD|' /C calc'!A0", "'+openai-lab", "'@SUM(A1:A2)", "'-vendor-west", "'\tgpt-5-mini", "\r\n"} {
		if !strings.Contains(csvStr, needle) {
			t.Fatalf("%s exported csv missing sanitized/RFC4180 marker %q:\n%s", pluginID, needle, csvStr)
		}
	}

	notifyMu.Lock()
	notifs := append([]uischema.HostAction(nil), (*notifyLog)...)
	notifyMu.Unlock()
	if len(notifs) != 2 || notifs[0].Kind != uischema.HostActionNotify || notifs[1].Kind != uischema.HostActionNotify {
		t.Fatalf("%s expected 2 HostActionNotify (error then success) after csv exports, got %+v", pluginID, notifs)
	}
	if gotType, _ := notifs[0].Payload["type"].(string); gotType != "error" {
		t.Fatalf("%s expected first notify type=error for unauthorized export, got %+v", pluginID, notifs[0].Payload)
	}
	if gotBody, _ := notifs[0].Payload["body"].(string); strings.TrimSpace(gotBody) == "" {
		t.Fatalf("%s expected non-empty error notify body, got %+v", pluginID, notifs[0].Payload)
	}
	if gotType, _ := notifs[1].Payload["type"].(string); gotType != "success" {
		t.Fatalf("%s expected second notify type=success, got %+v", pluginID, notifs[1].Payload)
	}
	if gotBody, _ := notifs[1].Payload["body"].(string); gotBody != wantPath {
		t.Fatalf("%s expected second notify body=%q, got %q", pluginID, wantPath, gotBody)
	}

	return usagePortabilityFlowResult{
		queryRaw:         queryResp.Result,
		filteredQueryRaw: filteredResp.Result,
		report:           rep,
		csvBytes:         csvBytes,
		notifyActions:    notifs,
		exportedPath:     wantPath,
	}
}

func marshalCanonicalJSON(t *testing.T, v any, label string) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	e2eMust(t, err, "marshal "+label)
	return b
}

func TestContractPortabilityUsage(t *testing.T) {
	t.Setenv(pluginapi.EnvPluginLocale, "")
	ctx := context.Background()
	repoRoot := portabilityRepoRoot(t)

	// 1. 在仓库外独立 Go 模块零改写编译 ops/usage（纯 Go 后端、零 HTML 静态资产）为外部原生二进制。
	usageMainSrc := `package main

import (
	"context"
	"os"

	"example.com/portable-usage/usage"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func main() {
	srv, _ := usage.NewServer(pluginapi.Identity{
		ID:      "official.usage",
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`
	binBytes, binSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-usage",
		"usage",
		"internal/plugin/builtin/ops/usage",
		usageMainSrc,
	)

	// 2. 构造共享账本与会话数据集。
	store, records := buildUsagePortabilityDataset(t, ctx)

	// 3. 运行内置 InMemoryTransport + fs.FS 路径（DenySandboxLauncher 证明零外部子进程）。
	builtinAuthDir := e2eEvalDir(t.TempDir())
	builtinUnauthDir := e2eEvalDir(t.TempDir())
	builtinModelOps := &portabilityModelOps{records: records, pageSize: 2}
	builtinExportOps := newPortabilityExportDesktopOps(builtinAuthDir)
	var builtinNotifyMu sync.Mutex
	var builtinNotifs []uischema.HostAction

	builtinRT := NewWithConfig(pluginhost.Config{
		DataDir:  e2eEvalDir(t.TempDir()),
		Launcher: pluginhost.DenySandboxLauncher{},
	}, func(fn func()) { fn() })
	t.Cleanup(func() { _ = builtinRT.Close(context.Background()) })
	builtinRT.BindExtendedCapabilities(capext.Deps{
		Store:      store,
		ModelOps:   builtinModelOps,
		DesktopOps: builtinExportOps,
	})
	builtinRT.SetHostActionBridge(func(_ context.Context, _ string, act uischema.HostAction) (json.RawMessage, error) {
		builtinNotifyMu.Lock()
		builtinNotifs = append(builtinNotifs, act)
		builtinNotifyMu.Unlock()
		return json.RawMessage(`{"ok":true}`), nil
	})

	builtinManifest, builtinRunStream := usage.ContractSpec(pluginapi.Identity{
		ID:      usage.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, builtinRT.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest:  builtinManifest,
		RunStream: builtinRunStream,
	}), "register builtin usage")
	e2eMust(t, builtinRT.RefreshAndSync(ctx), "builtin usage RefreshAndSync")

	builtinRes := runUsagePortabilityFlow(
		t, ctx, builtinRT, usage.PluginID, pluginhost.OriginBuiltin,
		builtinModelOps, builtinExportOps, builtinAuthDir, builtinUnauthDir,
		&builtinNotifyMu, &builtinNotifs,
	)

	// 4. 运行外部发现 + 真实 OS SandboxLauncher + 合成 HTML 入口路径，同时验证保留命名空间、外置空入口大页与废弃字段拒载（D35/I21）。
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "generate ed25519 key")

	extDataDir := e2eEvalDir(t.TempDir())
	extPluginsDir := filepath.Join(extDataDir, "plugins")
	extStagingDir := filepath.Join(extDataDir, ".plugin-staging")

	extHTML := []byte("<!doctype html><html><body>external usage portability fixture</body></html>\n")
	extUIFS := fstest.MapFS{
		"ui/index.html": &fstest.MapFile{Data: extHTML},
	}
	attachExtUsageHTML := func(m pluginapi.Manifest) pluginapi.Manifest {
		out := m
		out.UISlots = append([]pluginapi.UISlotDecl(nil), m.UISlots...)
		for i := range out.UISlots {
			if out.UISlots[i].Kind == pluginapi.UISlotSettings {
				out.UISlots[i].Entry = "ui/index.html"
				out.UISlots[i].Presentation = pluginapi.PresentationHTML
			}
		}
		out.UIAssets = []pluginapi.AssetDigest{{
			Path:   "ui/index.html",
			SHA256: e2eSHA256Hex(extHTML),
			Size:   int64(len(extHTML)),
		}}
		return out
	}

	extManifest, err := usage.BuildManifest(pluginapi.Identity{
		ID:      portableUsageID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, err, "build external usage manifest")
	installSignedExternalPlugin(t, extPluginsDir, attachExtUsageHTML(extManifest), binBytes, binSHA, extUIFS, priv)

	// 反例 1：外置包保留空入口 UISlotSettings，须被 ParseManifest 以 CodeInvalidManifest 拒载。
	noEntryManifest, err := usage.BuildManifest(pluginapi.Identity{
		ID:      portableUsageNoEntryID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, err, "build no-entry external usage manifest")
	installSignedExternalPlugin(t, extPluginsDir, noEntryManifest, binBytes, binSHA, nil, priv)

	// 反例 2/3：外置清单声明废弃 presentation=host_native 或 nativeView 字段，均须返 CodeInvalidManifest 且零进程。
	targetPlat := pluginhost.CurrentPlatform()
	artRelPath := "bin/" + targetPlat + "/plugin" + e2eExeExt()
	rawHostNative := fmt.Sprintf(
		`{"manifestVersion":2,"id":%q,"version":"1.0.0","displayName":"Legacy Usage HostNative","api":{"major":2,"minMinor":2,"maxMinor":2},"runtime":"native","artifacts":{%q:{"path":%q,"sha256":%q,"size":%d}},"uiSlots":[{"kind":"settings","id":"usage","title":"Usage","entry":"ui/index.html","presentation":"host_native"}]}`,
		portableUsageHostNativeID, targetPlat, artRelPath, binSHA, len(binBytes),
	)
	installSignedRawManifestPlugin(t, extPluginsDir, portableUsageHostNativeID, []byte(rawHostNative), binBytes, portableKeyID, priv)

	rawNativeView := fmt.Sprintf(
		`{"manifestVersion":2,"id":%q,"version":"1.0.0","displayName":"Legacy Usage NativeView","api":{"major":2,"minMinor":2,"maxMinor":2},"runtime":"native","artifacts":{%q:{"path":%q,"sha256":%q,"size":%d}},"uiSlots":[{"kind":"settings","id":"usage","title":"Usage","entry":"ui/index.html","nativeView":"usage"}]}`,
		portableUsageNativeViewID, targetPlat, artRelPath, binSHA, len(binBytes),
	)
	installSignedRawManifestPlugin(t, extPluginsDir, portableUsageNativeViewID, []byte(rawNativeView), binBytes, portableKeyID, priv)

	spoofManifest, err := usage.BuildManifest(pluginapi.Identity{
		ID:      usage.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, err, "build spoof usage manifest")
	installForgedBuiltinNamespacePlugin(t, extPluginsDir, attachExtUsageHTML(spoofManifest), binBytes, binSHA, extUIFS, priv)

	extAuthDir := e2eEvalDir(t.TempDir())
	extUnauthDir := e2eEvalDir(t.TempDir())
	extModelOps := &portabilityModelOps{records: records, pageSize: 2}
	extExportOps := newPortabilityExportDesktopOps(extAuthDir)
	var extNotifyMu sync.Mutex
	var extNotifs []uischema.HostAction

	sandboxLauncher := newRealSandboxLauncher(t)
	extRT := NewWithConfig(pluginhost.Config{
		DataDir:    extDataDir,
		StagingDir: extStagingDir,
		PluginRoots: []pluginhost.PluginRoot{
			{Origin: pluginhost.OriginMarket, Dir: extPluginsDir},
		},
		Launcher: sandboxLauncher,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{
				KeyID:           portableKeyID,
				PublicKey:       pub,
				AllowedPrefixes: []string{"official.", "plume."},
			}},
		},
	}, func(fn func()) { fn() })
	t.Cleanup(func() {
		_ = extRT.Close(context.Background())
		sandboxLauncher.assertZeroResidual(t)
	})
	extRT.BindExtendedCapabilities(capext.Deps{
		Store:      store,
		ModelOps:   extModelOps,
		DesktopOps: extExportOps,
	})
	extRT.SetHostActionBridge(func(_ context.Context, _ string, act uischema.HostAction) (json.RawMessage, error) {
		extNotifyMu.Lock()
		extNotifs = append(extNotifs, act)
		extNotifyMu.Unlock()
		return json.RawMessage(`{"ok":true}`), nil
	})
	e2eMust(t, extRT.RefreshAndSync(ctx), "external usage RefreshAndSync")
	assertForgedBuiltinNamespaceRejected(t, extRT, usage.PluginID)
	assertExternalManifestRejected(t, extRT, portableUsageNoEntryID, "entry")
	assertExternalManifestRejected(t, extRT, portableUsageHostNativeID, "")
	assertExternalManifestRejected(t, extRT, portableUsageNativeViewID, "")

	extRes := runUsagePortabilityFlow(
		t, ctx, extRT, portableUsageID, pluginhost.OriginMarket,
		extModelOps, extExportOps, extAuthDir, extUnauthDir,
		&extNotifyMu, &extNotifs,
	)

	// 5. 逐项核验两条传输返回的 KPI、StackedChart、TokenParts、TimingParts、CacheMiss、Heatmap 与全量响应 JSON 完全等价。
	sections := []struct {
		name string
		a, b any
	}{
		{name: "KPI", a: builtinRes.report.KPI, b: extRes.report.KPI},
		{name: "StackedChart", a: builtinRes.report.Stacked, b: extRes.report.Stacked},
		{name: "TokenParts", a: builtinRes.report.TokenParts, b: extRes.report.TokenParts},
		{name: "TimingParts", a: builtinRes.report.Timing, b: extRes.report.Timing},
		{name: "CacheMiss", a: builtinRes.report.CacheMiss, b: extRes.report.CacheMiss},
		{name: "Heatmap", a: builtinRes.report.Heatmap, b: extRes.report.Heatmap},
	}
	for _, sec := range sections {
		ba := marshalCanonicalJSON(t, sec.a, "builtin "+sec.name)
		bb := marshalCanonicalJSON(t, sec.b, "external "+sec.name)
		if !bytes.Equal(ba, bb) {
			t.Fatalf("usage %s JSON mismatch across transports:\nbuiltin =%s\nexternal=%s", sec.name, ba, bb)
		}
	}
	if !bytes.Equal(builtinRes.queryRaw, extRes.queryRaw) {
		t.Fatalf("full usage.query JSON mismatch across transports:\nbuiltin =%s\nexternal=%s", builtinRes.queryRaw, extRes.queryRaw)
	}
	if !bytes.Equal(builtinRes.filteredQueryRaw, extRes.filteredQueryRaw) {
		t.Fatalf("filtered usage.query JSON mismatch across transports:\nbuiltin =%s\nexternal=%s", builtinRes.filteredQueryRaw, extRes.filteredQueryRaw)
	}
	if math.Abs(builtinRes.report.KPI.TotalCost-extRes.report.KPI.TotalCost) > 1e-12 {
		t.Fatalf("TotalCost mismatch: builtin=%v external=%v", builtinRes.report.KPI.TotalCost, extRes.report.KPI.TotalCost)
	}

	// 6. 核验经 CapFilesExport 落盘的 CSV 字节完全一致，且 HostActionNotify 契约一致。
	if !bytes.Equal(builtinRes.csvBytes, extRes.csvBytes) {
		t.Fatalf("exported CSV bytes mismatch across transports:\nbuiltin =%q\nexternal=%q", string(builtinRes.csvBytes), string(extRes.csvBytes))
	}
	for i := range builtinRes.notifyActions {
		if builtinRes.notifyActions[i].Payload["type"] != extRes.notifyActions[i].Payload["type"] ||
			builtinRes.notifyActions[i].Payload["title"] != extRes.notifyActions[i].Payload["title"] {
			t.Fatalf("HostActionNotify[%d] mismatch: builtin=%v external=%v", i, builtinRes.notifyActions[i].Payload, extRes.notifyActions[i].Payload)
		}
	}

	// 7. 核验内置 plume.usage 零嵌入式 HTML 资产，且外置 official.usage 合成 ui/index.html 正确暂存到 extStagingDir。
	if len(builtinManifest.UIAssets) != 0 {
		t.Fatalf("builtin plume.usage must declare 0 UIAssets, got %+v", builtinManifest.UIAssets)
	}
	if _, _, _, stagedBuiltin := builtinRT.StagedUIAssets(usage.PluginID); stagedBuiltin {
		t.Fatal("builtin plume.usage must not stage HTML UI assets on disk")
	}

	stagedUIDir, stagedGen, stagedAssets, ok := extRT.StagedUIAssets(portableUsageID)
	if !ok || stagedGen == "" || len(stagedAssets) != 1 || stagedAssets[0].Path != "ui/index.html" {
		t.Fatalf("external StagedUIAssets invalid: ok=%v gen=%q dir=%q assets=%+v", ok, stagedGen, stagedUIDir, stagedAssets)
	}
	relStage, relErr := filepath.Rel(extStagingDir, stagedUIDir)
	if relErr != nil || strings.HasPrefix(relStage, "..") {
		t.Fatalf("external StagedUIAssets dir %q must live under stagingDir %q (err=%v)", stagedUIDir, extStagingDir, relErr)
	}
	extAssetBytes, err := os.ReadFile(filepath.Join(stagedUIDir, "index.html"))
	e2eMust(t, err, "read staged external ui/index.html")
	if !bytes.Equal(extAssetBytes, extHTML) || e2eSHA256Hex(extAssetBytes) != stagedAssets[0].SHA256 {
		t.Fatalf("staged external ui/index.html mismatch: got=%q sha=%s want=%q sha=%s",
			string(extAssetBytes), e2eSHA256Hex(extAssetBytes), string(extHTML), stagedAssets[0].SHA256)
	}
}
