package pluginruntime

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/core/appearance"
	"plume/internal/core/appearance/background"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/capext/appearancehost"
	"plume/internal/ui/engines/pluginsurface"
)

const minimalV25AppearancePluginSrc = `package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func main() {
	srv := pluginsdk.New(pluginapi.Identity{
		ID:      "com.example.v25appearance",
		Version: "1.0.0",
		API:     pluginapi.VersionRange{Major: 2, MinMinor: 5, MaxMinor: 5},
	})

	_ = srv.Tool("probe", json.RawMessage(` + "`" + `{"type":"object","properties":{"op":{"type":"string"},"gesture":{"type":"string"},"assetPath":{"type":"string"},"targetLen":{"type":"integer"},"slot":{"type":"string"},"surfaceId":{"type":"string"},"slotId":{"type":"string"},"rev":{"type":"integer"}}}` + "`" + `), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var args struct {
			Op        string ` + "`json:\"op\"`" + `
			Gesture   string ` + "`json:\"gesture\"`" + `
			AssetPath string ` + "`json:\"assetPath\"`" + `
			TargetLen int    ` + "`json:\"targetLen\"`" + `
			Slot      string ` + "`json:\"slot\"`" + `
			SurfaceID string ` + "`json:\"surfaceId\"`" + `
			SlotID    string ` + "`json:\"slotId\"`" + `
			Rev       uint64 ` + "`json:\"rev\"`" + `
		}
		if err := json.Unmarshal(run.Call.Input, &args); err != nil {
			return pluginapi.ToolResult{}, err
		}
		switch args.Op {
		case "apply":
			st, err := run.Host.Appearance().ApplyOverride(ctx, pluginapi.AppearanceOverrideRequest{
				Skin: pluginapi.AppearanceResolvedSkin{
					ID:   "ext-e2e-dark",
					Name: "E2E Dark",
					Base: "dark",
					Colors: map[string]string{
						"root":       "#111318",
						"shell":      "#171A21",
						"sidebar":    "#13161C",
						"card":       "#1E222B",
						"ink":        "#F3F5F8",
						"ink-muted":  "#A0A8B8",
						"ink-faint":  "#7E8799",
						"accent":     "#4C8DFF",
						"accent-dim": "#2D5BB8",
						"line":       "#2A303C",
					},
				},
			})
			if err != nil {
				return pluginapi.ToolResult{}, err
			}
			raw, _ := json.Marshal(st)
			return pluginapi.ToolResult{Content: string(raw)}, nil
		case "set_theme":
			st, err := run.Host.Appearance().SetSystemTheme(ctx, pluginapi.AppearanceSystemThemeRequest{
				ThemeSource:  "light",
				SurfaceID:    "skin-modal",
				GestureToken: args.Gesture,
			})
			if err != nil {
				return pluginapi.ToolResult{}, err
			}
			raw, _ := json.Marshal(st)
			return pluginapi.ToolResult{Content: string(raw)}, nil
		case "set_backdrop":
			st, err := run.Host.Appearance().SetBackdrop(ctx, pluginapi.AppearanceBackdropRequest{
				Backdrop: &pluginapi.AppearanceBackdropConfig{
					AssetPath: args.AssetPath,
					Opacity:   0.24,
					Filter:    "none",
				},
			})
			if err != nil {
				return pluginapi.ToolResult{}, err
			}
			raw, _ := json.Marshal(st)
			return pluginapi.ToolResult{Content: string(raw)}, nil
		case "publish_size":
			slot := uischema.SlotKind(args.Slot)
			doc := uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          slot,
				ID:            "doc-size",
				Title:         "S",
			}
			for {
				raw, _ := json.Marshal(doc)
				rem := args.TargetLen - len(raw)
				if rem <= 0 {
					break
				}
				if rem < 40 {
					doc.Nodes[len(doc.Nodes)-1].Text += strings.Repeat("a", rem)
					break
				}
				chunk := 1800
				if rem-30 < chunk {
					chunk = rem - 30
				}
				doc.Nodes = append(doc.Nodes, uischema.Node{Kind: uischema.NodeText, Text: strings.Repeat("x", chunk)})
			}
			if err := run.Host.PublishDocumentForSurface(ctx, args.SurfaceID, args.SlotID, args.Rev, doc); err != nil {
				return pluginapi.ToolResult{}, err
			}
			return pluginapi.ToolResult{Content: "published"}, nil
		case "clear_modal":
			doc := uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotModal,
				ID:            "doc-size",
				Title:         "S",
				Disabled:      true,
			}
			if err := run.Host.PublishDocumentForSurface(ctx, args.SurfaceID, args.SlotID, args.Rev, doc); err != nil {
				return pluginapi.ToolResult{}, err
			}
			return pluginapi.ToolResult{Content: "cleared"}, nil
		default:
			st, err := run.Host.Appearance().State(ctx)
			if err != nil {
				return pluginapi.ToolResult{}, err
			}
			raw, _ := json.Marshal(st)
			return pluginapi.ToolResult{Content: string(raw)}, nil
		}
	})

	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`

func compileMinimalV25Plugin(t *testing.T) (binPath, binSHA string) {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(repoRoot, "pkg")
	srcDir := t.TempDir()
	goMod := fmt.Sprintf("module example.com/v25appearance\n\ngo 1.22.0\n\nrequire github.com/wJiaaa/plume/pkg v0.0.0\n\nreplace github.com/wJiaaa/plume/pkg => %s\n", filepath.ToSlash(pkgDir))
	if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(minimalV25AppearancePluginSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	outName := "plugin"
	if runtime.GOOS == "windows" {
		outName = "plugin.exe"
	}
	binPath = filepath.Join(srcDir, outName)
	cmd := exec.Command("go", "build", "-trimpath=false", "-o", binPath, ".")
	cmd.Dir = srcDir
	cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile minimal v2.5 plugin failed: %v\n%s", err, string(out))
	}
	raw, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return binPath, hex.EncodeToString(sum[:])
}

func TestV25ExternalNativeBinAppearanceEndToEnd(t *testing.T) {
	binPath, binSHA := compileMinimalV25Plugin(t)
	dataDir := t.TempDir()
	pluginRoot := filepath.Join(dataDir, "plugins")
	pluginDir := filepath.Join(pluginRoot, "com.example.v25appearance")
	target := runtime.GOOS + "-" + runtime.GOARCH
	binRel := "bin/" + target + "/plugin"
	if runtime.GOOS == "windows" {
		binRel += ".exe"
	}
	dstBin := filepath.Join(pluginDir, filepath.FromSlash(binRel))
	if err := os.MkdirAll(filepath.Dir(dstBin), 0o700); err != nil {
		t.Fatal(err)
	}
	binRaw, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstBin, binRaw, 0o700); err != nil {
		t.Fatal(err)
	}

	// 准备一张真实 PNG 放进 uiAssets（ui/wall.png）。
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 20, G: 80, B: 200, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := pngBuf.Bytes()
	pngSum := sha256.Sum256(pngBytes)
	pngSHA := hex.EncodeToString(pngSum[:])
	assetDst := filepath.Join(pluginDir, "ui", "wall.png")
	if err := os.MkdirAll(filepath.Dir(assetDst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(assetDst, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	manifest := pluginapi.Manifest{
		ManifestVersion: 2,
		ID:              "com.example.v25appearance",
		Version:         "1.0.0",
		DisplayName:     "V25 Appearance E2E",
		API:             pluginapi.VersionRange{Major: 2, MinMinor: 5, MaxMinor: 5},
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		Artifacts: map[string]pluginapi.Artifact{
			target: {Path: binRel, SHA256: binSHA, Size: int64(len(binRaw))},
		},
		UIAssets: []pluginapi.AssetDigest{
			{Path: "ui/wall.png", SHA256: pngSHA, Size: int64(len(pngBytes))},
		},
		Tools: []pluginapi.ToolDef{
			{
				Name:        "probe",
				Description: "v2.5 e2e probe",
				InputSchema: json.RawMessage(`{"type":"object"}`),
			},
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapAppearanceRead},
			{Name: pluginapi.CapAppearanceWrite},
			{Name: pluginapi.CapUIPublish},
		},
		UISlots: []pluginapi.UISlotDecl{
			{Kind: pluginapi.UISlotSidebarFooter, ID: "footer-slot", Title: "Skin", Icon: "palette", ModalSlotID: "modal-slot"},
			{Kind: pluginapi.UISlotModal, ID: "modal-slot", Title: "Skin Studio"},
		},
	}
	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), manifestRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	sigDoc, err := pluginhost.SignManifest(manifestRaw, "test-key", priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.sig"), sigDoc, 0o600); err != nil {
		t.Fatal(err)
	}

	clk := newDesktopFakeClock(time.Unix(1700000000, 0))
	stagingDir := filepath.Join(dataDir, "plugins-staging")
	launcher := &desktopTestLauncher{
		stagingRoot: filepath.Clean(stagingDir),
		wantHash:    binSHA,
	}

	var surfMu sync.Mutex
	var latestSurfaces []pluginsurface.Surface
	uiState := pluginsurface.NewState(nil)

	rt := NewWithConfig(pluginhost.Config{
		DataDir:     dataDir,
		StagingDir:  stagingDir,
		PluginRoots: []pluginhost.PluginRoot{{Origin: pluginhost.OriginMarket, Dir: pluginRoot}},
		Launcher:    launcher,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{
				KeyID:           "test-key",
				PublicKey:       pub,
				AllowedPrefixes: []string{"com.example."},
			}},
		},
		HostAPI: pluginapi.HostAPIRange,
		Clock:   clk,
	}, func(fn func()) { fn() })
	t.Cleanup(func() {
		_ = rt.Close(context.Background())
		launcher.assertZeroResidual(t)
	})

	rt.Attach(func(surfs []pluginsurface.Surface) {
		uiState.SetSurfaces(surfs)
		surfMu.Lock()
		latestSurfaces = append([]pluginsurface.Surface(nil), surfs...)
		surfMu.Unlock()
	})

	svc := appearance.NewService(dataDir, nil)
	var curTheme = "system"
	var curBG *background.GlobalConfig
	var curGrain string

	// 单次消费手势桩。
	var gestMu sync.Mutex
	validGestures := map[string]bool{"gt:e2e-once": true}
	rt.SetHostActionGestureVerifier(func(pluginID, _, _, _, _, token string) bool {
		gestMu.Lock()
		defer gestMu.Unlock()
		if pluginID != "com.example.v25appearance" || !validGestures[token] {
			return false
		}
		delete(validGestures, token)
		return true
	})

	rt.BindExtendedCapabilities(capext.Deps{
		DataDir: dataDir,
		Appearance: &appearancehost.Deps{
			Service: svc,
			DataDir: dataDir,
			ReadHostState: func() appearancehost.HostPrefsSnapshot {
				return appearancehost.HostPrefsSnapshot{
					ThemeSource:    curTheme,
					ResolvedDark:   curTheme == "dark",
					GlobalBackdrop: curBG,
					Grain:          curGrain,
				}
			},
			SetGlobalBackdrop: func(bg *background.GlobalConfig) error {
				curBG = bg
				return nil
			},
			SetGrain: func(g string) error {
				curGrain = g
				return nil
			},
			SetSystemTheme: func(src string) error {
				_, _ = svc.ClearOverride()
				curTheme = src
				return nil
			},
		},
	})

	if _, err := rt.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("host.Refresh failed: %v", err)
	}

	callProbe := func(args map[string]any) (string, error) {
		raw, _ := json.Marshal(args)
		res, err := rt.Host().Call(context.Background(), "com.example.v25appearance/probe", raw)
		if err != nil {
			return "", err
		}
		return res.Content, nil
	}

	// 1) 真实子进程握手 + appearance.write/apply_override 原子落盘。
	out, err := callProbe(map[string]any{"op": "apply"})
	if err != nil {
		t.Fatalf("probe apply failed: %v", err)
	}
	if !strings.Contains(out, `"ext-e2e-dark"`) {
		t.Fatalf("unexpected apply response: %s", out)
	}
	if !svc.View().Active.HasSkin() || svc.View().Active.OwnerPluginID != "com.example.v25appearance" {
		t.Fatalf("expected committed runtime override, got %+v", svc.View().Active)
	}
	// 验证磁盘 state.json 落盘成功。
	if _, err := os.Stat(filepath.Join(dataDir, "appearance", "state.json")); err != nil {
		t.Fatalf("expected persisted state.json: %v", err)
	}

	// 2) AssetPath 路径穿越被拒，合法 ui/wall.png 安全导入为不透明 ImageRef。
	if _, err := callProbe(map[string]any{"op": "set_backdrop", "assetPath": "../manifest.json"}); err == nil {
		t.Fatal("path traversal assetPath must be rejected")
	}
	out, err = callProbe(map[string]any{"op": "set_backdrop", "assetPath": "ui/wall.png"})
	if err != nil || curBG == nil || !background.IsValidFileName(curBG.File) {
		t.Fatalf("valid staged ui/wall.png backdrop import failed: out=%s curBG=%+v err=%v", out, curBG, err)
	}

	// 3) set_system_theme 无手势拒载、合法手势通过、重放拒载。
	if _, err := callProbe(map[string]any{"op": "set_theme", "gesture": ""}); err == nil {
		t.Fatal("set_system_theme without gesture must fail")
	}
	if _, err := callProbe(map[string]any{"op": "set_theme", "gesture": "gt:e2e-once"}); err != nil {
		t.Fatalf("set_system_theme with valid gesture failed: %v", err)
	}
	if curTheme != "light" {
		t.Fatalf("expected curTheme=light, got %q", curTheme)
	}
	if _, err := callProbe(map[string]any{"op": "set_theme", "gesture": "gt:e2e-once"}); err == nil {
		t.Fatal("replayed gesture must fail")
	}

	// 4) 64 KiB 与 128 KiB 四个边界发布 + SlotID 透传 + 清空墓碑验证。
	if _, err := callProbe(map[string]any{
		"op": "publish_size", "slot": "sidebar_footer_item", "targetLen": uischema.MaxDocumentBytes + 1,
		"surfaceId": "footer-slot", "slotId": "footer-slot", "rev": 1,
	}); err == nil {
		t.Fatal("64 KiB + 1 sidebar_footer_item must fail in SDK/host")
	}
	if _, err := callProbe(map[string]any{
		"op": "publish_size", "slot": "modal", "targetLen": uischema.MaxModalDocumentBytes + 1,
		"surfaceId": "modal-slot", "slotId": "modal-slot", "rev": 1,
	}); err == nil {
		t.Fatal("128 KiB + 1 modal must fail in SDK/host")
	}
	if _, err := callProbe(map[string]any{
		"op": "publish_size", "slot": "modal", "targetLen": uischema.MaxDocumentBytes + 1024,
		"surfaceId": "modal-slot", "slotId": "modal-slot", "rev": 1,
	}); err != nil {
		t.Fatalf("65 KiB modal PublishDocumentForSurface failed: %v", err)
	}

	// 推进时钟驱动 uibatch 刷新，确认 SlotID 透传至 pluginsurface.Surface。
	deadline := time.Now().Add(2 * time.Second)
	foundModal := false
	for time.Now().Before(deadline) {
		clk.Advance(50 * time.Millisecond)
		surfMu.Lock()
		for _, sf := range latestSurfaces {
			if sf.SurfaceID == "modal-slot" && sf.SlotID == "modal-slot" && sf.Document.Slot == uischema.SlotModal {
				foundModal = true
			}
		}
		surfMu.Unlock()
		if foundModal {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !foundModal {
		t.Fatal("expected 65 KiB modal surface with SlotID=modal-slot delivered to pluginsurface")
	}

	// 墓碑清空 modal 文档后，surface 从活跃列表消失。
	if _, err := callProbe(map[string]any{
		"op": "clear_modal", "surfaceId": "modal-slot", "slotId": "modal-slot", "rev": 2,
	}); err != nil {
		t.Fatalf("clear_modal failed: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	cleared := false
	for time.Now().Before(deadline) {
		clk.Advance(50 * time.Millisecond)
		surfMu.Lock()
		stillPresent := false
		for _, sf := range latestSurfaces {
			if sf.SurfaceID == "modal-slot" {
				stillPresent = true
			}
		}
		surfMu.Unlock()
		if !stillPresent {
			cleared = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !cleared {
		t.Fatal("expected modal tombstone to clear modal surface from active list")
	}

	// 5) 重新提交运行期覆写 -> 模拟 60s 空闲回收（进程退出但插件仍启用）保留外观 -> 停用插件后对账撤销外观！
	if _, err := callProbe(map[string]any{"op": "apply"}); err != nil {
		t.Fatalf("re-apply failed: %v", err)
	}
	clk.Advance(70 * time.Second)
	// 等待 onDemand 空闲回收完成并检查目录状态。
	reconcileEnabled := func() {
		entries := rt.Host().List().Plugins
		m := make(map[string]bool, len(entries))
		for _, e := range entries {
			if e.Status == pluginhost.StatusEnabled && !e.UserDisabled {
				m[e.ID] = true
			}
		}
		if _, err := svc.ReconcileCatalog(m); err != nil {
			t.Fatalf("ReconcileCatalog failed: %v", err)
		}
	}
	reconcileEnabled()
	if !svc.View().Active.HasSkin() {
		t.Fatal("idle onDemand process exit must NOT revert committed appearance")
	}

	// 用户停用插件后对账应自动撤回覆写。
	if err := rt.SetPluginEnabled(context.Background(), "com.example.v25appearance", false); err != nil {
		t.Fatalf("SetPluginEnabled(false) failed: %v", err)
	}
	reconcileEnabled()
	if svc.View().Active.HasSkin() {
		t.Fatal("disabling owner plugin must revert committed appearance override")
	}
}

// TestRealSkinStudioNativeBinIntegration 使用环境变量注入的真实编译版 com.plumeai.skin-studio 二进制与清单，
// 在真实 Plume pluginruntime + capext/appearancehost + core/appearance.Service 上全链路验收 PR-5。
func TestRealSkinStudioNativeBinIntegration(t *testing.T) {
	binSrc := strings.TrimSpace(os.Getenv("PLUME_SKIN_STUDIO_BIN"))
	manifestSrc := strings.TrimSpace(os.Getenv("PLUME_SKIN_STUDIO_MANIFEST"))
	if binSrc == "" || manifestSrc == "" {
		t.Skip("set PLUME_SKIN_STUDIO_BIN and PLUME_SKIN_STUDIO_MANIFEST to run real skin-studio native-bin E2E")
	}

	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	plugRoot := filepath.Join(tmp, "plugins")
	plugDir := filepath.Join(plugRoot, "com.plumeai.skin-studio")
	platform := runtime.GOOS + "-" + runtime.GOARCH
	binRel := filepath.ToSlash(filepath.Join("bin", platform, "plugin"))
	binDst := filepath.Join(plugDir, filepath.FromSlash(binRel))
	if err := os.MkdirAll(filepath.Dir(binDst), 0o755); err != nil {
		t.Fatalf("mkdir plugin bin dir: %v", err)
	}
	binBytes, err := os.ReadFile(binSrc)
	if err != nil {
		t.Fatalf("read skin-studio binary: %v", err)
	}
	if err := os.WriteFile(binDst, binBytes, 0o755); err != nil {
		t.Fatalf("write plugin bin: %v", err)
	}
	binSum := sha256.Sum256(binBytes)

	rawManifest, err := os.ReadFile(manifestSrc)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var mObj map[string]any
	if err := json.Unmarshal(rawManifest, &mObj); err != nil {
		t.Fatalf("decode manifest json: %v", err)
	}
	mObj["artifacts"] = map[string]any{
		platform: map[string]any{
			"path":   binRel,
			"sha256": hex.EncodeToString(binSum[:]),
			"size":   len(binBytes),
		},
	}
	patchedManifest, err := json.MarshalIndent(mObj, "", "  ")
	if err != nil {
		t.Fatalf("marshal patched manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "manifest.json"), patchedManifest, 0o600); err != nil {
		t.Fatalf("write patched manifest: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	sigDoc, err := pluginhost.SignManifest(patchedManifest, "skin-studio-e2e-key", priv)
	if err != nil {
		t.Fatalf("SignManifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "manifest.sig"), sigDoc, 0o600); err != nil {
		t.Fatalf("write manifest.sig: %v", err)
	}

	// 预先在 <DataDir>/backgrounds/ 落盘一张合法壁纸文件，模拟宿主异步选图后颁发的不透明 ImageRef。
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 40, G: 80, B: 140, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	savedBGName, err := background.SaveGlobalImage(dataDir, pngBuf.Bytes())
	if err != nil {
		t.Fatalf("SaveGlobalImage: %v", err)
	}

	clk := newDesktopFakeClock(time.Unix(1700000000, 0))
	stagingDir := filepath.Join(dataDir, "plugins-staging")
	launcher := &desktopTestLauncher{
		stagingRoot: filepath.Clean(stagingDir),
		wantHash:    hex.EncodeToString(binSum[:]),
	}
	rt := NewWithConfig(pluginhost.Config{
		DataDir:     dataDir,
		StagingDir:  stagingDir,
		PluginRoots: []pluginhost.PluginRoot{{Origin: pluginhost.OriginMarket, Dir: plugRoot}},
		Launcher:    launcher,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{
				KeyID:           "skin-studio-e2e-key",
				PublicKey:       pub,
				AllowedPrefixes: []string{"com.plumeai."},
			}},
		},
		HostAPI: pluginapi.HostAPIRange,
		Clock:   clk,
	}, func(fn func()) { fn() })
	t.Cleanup(func() {
		_ = rt.Close(context.Background())
		launcher.assertZeroResidual(t)
	})

	svc := appearance.NewService(dataDir, nil)
	curTheme := "system"
	var curBG *background.GlobalConfig
	curGrain := ""
	var (
		surfMu         sync.Mutex
		latestSurfaces []pluginsurface.Surface
	)
	rt.Attach(func(surfaces []pluginsurface.Surface) {
		surfMu.Lock()
		latestSurfaces = append([]pluginsurface.Surface(nil), surfaces...)
		surfMu.Unlock()
	})

	var gestMu sync.Mutex
	validGestures := map[string]bool{
		"gt:ss-apply-1": true,
		"gt:ss-theme-2": true,
		"gt:ss-bg-3":    true,
		"gt:ss-grain-4": true,
		"gt:ss-apply-5": true,
	}
	rt.SetHostActionGestureVerifier(func(pluginID, _, _, _, _, token string) bool {
		gestMu.Lock()
		defer gestMu.Unlock()
		if pluginID != "com.plumeai.skin-studio" || !validGestures[token] {
			return false
		}
		delete(validGestures, token)
		return true
	})

	rt.BindExtendedCapabilities(capext.Deps{
		DataDir: dataDir,
		Appearance: &appearancehost.Deps{
			Service: svc,
			DataDir: dataDir,
			ReadHostState: func() appearancehost.HostPrefsSnapshot {
				return appearancehost.HostPrefsSnapshot{
					ThemeSource:    curTheme,
					ResolvedDark:   curTheme == "dark",
					GlobalBackdrop: curBG,
					Grain:          curGrain,
				}
			},
			SetGlobalBackdrop: func(bg *background.GlobalConfig) error {
				curBG = bg
				return nil
			},
			SetGrain: func(g string) error {
				curGrain = g
				return nil
			},
			SetSystemTheme: func(src string) error {
				_, _ = svc.ClearOverride()
				curTheme = src
				return nil
			},
		},
	})

	if _, err := rt.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("host.Refresh failed: %v", err)
	}

	waitSurface := func(wantSlot uischema.SlotKind, minRev uint64) pluginsurface.Surface {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			clk.Advance(50 * time.Millisecond)
			surfMu.Lock()
			for _, sf := range latestSurfaces {
				if sf.Owner == "com.plumeai.skin-studio" && sf.Document.Slot == wantSlot && sf.Revision >= minRev {
					surfMu.Unlock()
					return sf
				}
			}
			surfMu.Unlock()
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for slot %q rev >= %d", wantSlot, minRev)
		return pluginsurface.Surface{}
	}

	const (
		pid        = "com.plumeai.skin-studio"
		footerSurf = "ext:com.plumeai.skin-studio:footer"
		modalSurf  = "ext:com.plumeai.skin-studio:studio"
	)

	// 1. 挂载侧栏底槽并接收 12 套预设文档。
	if _, _, err := rt.MountUI(context.Background(), pid, pluginapi.UIMountRequest{
		SurfaceID: footerSurf, SlotID: "footer", Kind: pluginapi.UISlotSidebarFooter,
	}); err != nil {
		t.Fatalf("MountUI footer: %v", err)
	}
	fSurf := waitSurface(uischema.SlotSidebarFooter, 1)
	if len(fSurf.Document.Nodes) < 2 || fSurf.Document.Nodes[1].CardGrid == nil || len(fSurf.Document.Nodes[1].CardGrid.Items) != 12 {
		t.Fatalf("expected 12 built-in preset swatches in footer, got %+v", fSurf.Document.Nodes)
	}

	// 2. 在底槽快捷浮层点击应用 Clawd 深色 -> 宿主 appearance.Service 提交并持久化 state.json。
	trigger := func(surf pluginsurface.Surface, ev uischema.ActionEvent) {
		t.Helper()
		if err := rt.OnAction(surf.Owner, surf.Generation, surf.SurfaceID, surf.SessionID, ev); err != nil {
			t.Fatalf("OnAction(%s): %v", ev.ActionID, err)
		}
	}
	trigger(fSurf, uischema.ActionEvent{
		DocumentID: fSurf.Document.ID, Slot: uischema.SlotSidebarFooter, Revision: fSurf.Revision,
		ActionID: "apply_skin__dark-clawd", GestureToken: "gt:ss-apply-1",
		Values: map[string]json.RawMessage{"sys_theme": json.RawMessage(`"system"`)},
	})
	fSurf = waitSurface(uischema.SlotSidebarFooter, fSurf.Revision+1)
	if !svc.View().Active.HasSkin() || svc.View().Active.Skin.ID != "dark-clawd" {
		t.Fatalf("expected dark-clawd active in appearance.Service, got %+v", svc.View().Active)
	}

	// 3. 底槽点击三态系统深色（携带手势） -> 切宿主深色并撤下覆写。
	trigger(fSurf, uischema.ActionEvent{
		DocumentID: fSurf.Document.ID, Slot: uischema.SlotSidebarFooter, Revision: fSurf.Revision,
		ActionID: "sys_theme", GestureToken: "gt:ss-theme-2",
		Values: map[string]json.RawMessage{"sys_theme": json.RawMessage(`"dark"`)},
	})
	fSurf = waitSurface(uischema.SlotSidebarFooter, fSurf.Revision+1)
	if curTheme != "dark" || svc.View().Active.HasSkin() {
		t.Fatalf("expected host theme=dark and skin cleared, got theme=%q active=%+v", curTheme, svc.View().Active)
	}

	// 4. 挂载居中模态窗 -> 壁纸 FileDrop 不透明 ImageRef 导入 + 磨砂开关。
	if _, _, err := rt.MountUI(context.Background(), pid, pluginapi.UIMountRequest{
		SurfaceID: modalSurf, SlotID: "studio", Kind: pluginapi.UISlotModal,
	}); err != nil {
		t.Fatalf("MountUI modal: %v", err)
	}
	mSurf := waitSurface(uischema.SlotModal, 1)
	if mSurf.Document.Modal == nil || mSurf.Document.Modal.BackdropStyle != "translucent" {
		t.Fatalf("expected translucent modal backdrop, got %+v", mSurf.Document.Modal)
	}
	trigger(mSurf, uischema.ActionEvent{
		DocumentID: mSurf.Document.ID, Slot: uischema.SlotModal, Revision: mSurf.Revision,
		ActionID: "backdrop_upload", GestureToken: "gt:ss-bg-3",
		Values: map[string]json.RawMessage{
			uischema.FileDropFieldStatus:   json.RawMessage(`"ok"`),
			uischema.FileDropFieldImageRef: json.RawMessage(fmt.Sprintf("%q", savedBGName)),
			uischema.FileDropFieldFileName: json.RawMessage(`"wall.png"`),
		},
	})
	mSurf = waitSurface(uischema.SlotModal, mSurf.Revision+1)
	if curBG == nil || curBG.File != savedBGName {
		t.Fatalf("expected global backdrop %q applied, got %+v", savedBGName, curBG)
	}
	trigger(mSurf, uischema.ActionEvent{
		DocumentID: mSurf.Document.ID, Slot: uischema.SlotModal, Revision: mSurf.Revision,
		ActionID: "grain_toggle", GestureToken: "gt:ss-grain-4",
		Values: map[string]json.RawMessage{
			"sys_theme": json.RawMessage(`"dark"`), "backdrop_fit": json.RawMessage(`"cover"`),
			"backdrop_strength": json.RawMessage(`"str_24"`), "backdrop_effect": json.RawMessage(`"none"`),
			"backdrop_on_new": json.RawMessage(`true`), "backdrop_in_chat": json.RawMessage(`true`),
			"grain_toggle": json.RawMessage(`true`),
		},
	})
	mSurf = waitSurface(uischema.SlotModal, mSurf.Revision+1)
	if curGrain != "grain" {
		t.Fatalf("expected host grain=\"grain\", got %q", curGrain)
	}

	// 5. AI 工具 skin_studio_theme 创作自定义皮肤并立即应用 + 跨表面刷新。
	mPrevRev := mSurf.Revision
	rawToolArgs, _ := json.Marshal(map[string]any{
		"action": "apply",
		"name":   "E2E Aurora",
		"base":   "dark",
		"colors": map[string]any{
			"bgRoot": "#0D2023", "bgMain": "#091B1E", "bgSidebar": "#142A2E",
			"bgElevated": "#12272A", "bgHover": "#1A3134", "bgActive": "#20393C",
			"textPrimary": "#D9EAE8", "textSecondary": "#93B6B5", "textTertiary": "#739694",
			"accent": "#14A89B", "accentDim": "#0F3A35", "border": "#1C3335",
		},
	})
	toolOut, err := rt.Host().Call(context.Background(), pid+"/skin_studio_theme", rawToolArgs)
	if err != nil || toolOut.IsError {
		t.Fatalf("skin_studio_theme apply failed: out=%+v err=%v", toolOut, err)
	}
	if !svc.View().Active.HasSkin() || svc.View().Active.Skin.Name != "E2E Aurora" {
		t.Fatalf("expected E2E Aurora active after AI tool call, got %+v", svc.View().Active)
	}
	_ = waitSurface(uischema.SlotModal, mPrevRev+1)

	// 6. /skin reset 斜杠命令恢复默认。
	fPrevRev := fSurf.Revision
	cmdOut, err := rt.Host().ExecCommand(context.Background(), pid, pluginapi.CommandExecRequest{
		Command: "skin", Prefix: "/", Args: "reset",
	})
	if err != nil || !cmdOut.Handled {
		t.Fatalf("/skin reset failed: out=%+v err=%v", cmdOut, err)
	}
	if svc.View().Active.HasSkin() {
		t.Fatalf("/skin reset should clear active skin, got %+v", svc.View().Active)
	}

	// 7. 再次应用皮肤 -> 空闲退出保留 -> 停用插件后对账立即回滚。
	fSurf = waitSurface(uischema.SlotSidebarFooter, fPrevRev+1)
	trigger(fSurf, uischema.ActionEvent{
		DocumentID: fSurf.Document.ID, Slot: uischema.SlotSidebarFooter, Revision: fSurf.Revision,
		ActionID: "apply_skin__light-tone-sky", GestureToken: "gt:ss-apply-5",
		Values: map[string]json.RawMessage{"sys_theme": json.RawMessage(`"dark"`)},
	})
	_ = waitSurface(uischema.SlotSidebarFooter, fSurf.Revision+1)
	if !svc.View().Active.HasSkin() || svc.View().Active.Skin.ID != "light-tone-sky" {
		t.Fatalf("expected light-tone-sky active, got %+v", svc.View().Active)
	}
	clk.Advance(70 * time.Second)
	reconcileEnabled := func() {
		entries := rt.Host().List().Plugins
		m := make(map[string]bool, len(entries))
		for _, e := range entries {
			if e.Status == pluginhost.StatusEnabled && !e.UserDisabled {
				m[e.ID] = true
			}
		}
		if _, err := svc.ReconcileCatalog(m); err != nil {
			t.Fatalf("ReconcileCatalog failed: %v", err)
		}
	}
	reconcileEnabled()
	if !svc.View().Active.HasSkin() {
		t.Fatal("idle process exit must keep committed light-tone-sky appearance")
	}
	if err := rt.SetPluginEnabled(context.Background(), pid, false); err != nil {
		t.Fatalf("SetPluginEnabled(false) failed: %v", err)
	}
	reconcileEnabled()
	if svc.View().Active.HasSkin() {
		t.Fatal("disabling com.plumeai.skin-studio must revert committed appearance")
	}
}
