package appearancehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/appearance"
	"plume/internal/core/appearance/background"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

func sampleValidAPISkin(id, base, accent string) pluginapi.AppearanceResolvedSkin {
	if base == "dark" {
		return pluginapi.AppearanceResolvedSkin{
			ID:   id,
			Name: "Dark " + id,
			Base: "dark",
			Colors: map[string]string{
				"root":       "#111318",
				"shell":      "#171A21",
				"sidebar":    "#13161C",
				"card":       "#1E222B",
				"ink":        "#F3F5F8",
				"ink-muted":  "#A0A8B8",
				"ink-faint":  "#7E8799",
				"accent":     accent,
				"accent-dim": "#2D5BB8",
				"line":       "#2A303C",
			},
		}
	}
	return pluginapi.AppearanceResolvedSkin{
		ID:   id,
		Name: "Light " + id,
		Base: "light",
		Colors: map[string]string{
			"root":       "#FFFFFF",
			"shell":      "#F7F8FA",
			"sidebar":    "#F2F4F7",
			"card":       "#FFFFFF",
			"ink":        "#1A1D24",
			"ink-muted":  "#4F5666",
			"ink-faint":  "#61697A",
			"accent":     accent,
			"accent-dim": "#1D4ED8",
			"line":       "#D9DEE8",
		},
	}
}

func makeValidPNGBytes(t testing.TB) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: 60, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAppearanceGatewayPermissionsGesturesAndAssets(t *testing.T) {
	dataDir := t.TempDir()
	svc := appearance.NewService(dataDir, nil)
	pngBytes := makeValidPNGBytes(t)

	// 模拟单次消费手势登记表（校验插件 ID、代际、单次消费）。
	usedTokens := map[string]bool{}
	validTokens := map[string]struct{ pluginID, gen string }{
		"gt:theme-1":   {pluginID: "com.plumeai.skin-studio", gen: "gen-1"},
		"gt:takeover":  {pluginID: "com.other.skin", gen: "gen-2"},
		"gt:clear-2":   {pluginID: "com.other.skin", gen: "gen-2"},
		"gt:expired-1": {pluginID: "com.plumeai.skin-studio", gen: "gen-old"},
	}

	var curTheme = "system"
	var curGrain = ""
	var curBG *background.GlobalConfig

	deps := &Deps{
		Service: svc,
		DataDir: dataDir,
		ReadHostState: func() HostPrefsSnapshot {
			return HostPrefsSnapshot{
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
		VerifyGesture: func(pluginID, generation, _, _, _, token string) bool {
			if usedTokens[token] {
				return false
			}
			rec, ok := validTokens[token]
			if !ok || rec.pluginID != pluginID || rec.gen != generation {
				return false
			}
			usedTokens[token] = true
			return true
		},
		ReadStagedAsset: func(pluginID, assetPath string) ([]byte, error) {
			if assetPath == "ui/wall.png" {
				return pngBytes, nil
			}
			if assetPath == "ui/corrupt.png" {
				return []byte("not-a-real-png"), nil
			}
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "asset rejected")
		},
	}

	router := capimpl.New(capimpl.Config{})
	Register(router, deps)
	gate := capgate.NewGate(router, capgate.QuotaConfig{})

	callerA := capgate.CallerIdentity{
		PluginID:   "com.plumeai.skin-studio",
		Generation: "gen-1",
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapAppearanceRead},
			{Name: pluginapi.CapAppearanceWrite},
		},
	}
	callerB := capgate.CallerIdentity{
		PluginID:   "com.other.skin",
		Generation: "gen-2",
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapAppearanceRead},
			{Name: pluginapi.CapAppearanceWrite},
		},
	}
	callerReadOnly := capgate.CallerIdentity{
		PluginID:   "com.readonly.viewer",
		Generation: "gen-3",
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapAppearanceRead},
		},
	}

	invoke := func(caller capgate.CallerIdentity, cap pluginapi.Capability, action string, body any) (pluginapi.AppearanceStateResponse, error) {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		res, err := gate.Invoke(context.Background(), capgate.Request{
			Caller:     caller,
			Capability: cap,
			Action:     action,
			Payload:    raw,
		})
		if err != nil {
			return pluginapi.AppearanceStateResponse{}, err
		}
		var out pluginapi.AppearanceStateResponse
		if err := json.Unmarshal(res, &out); err != nil {
			t.Fatal(err)
		}
		return out, nil
	}

	// 1) 未授权写入被 capgate 拒载。
	if _, err := invoke(callerReadOnly, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionApplyOverride, pluginapi.AppearanceOverrideRequest{
		Skin: sampleValidAPISkin("s1", "dark", "#4C8DFF"),
	}); err == nil {
		t.Fatal("read-only plugin must not call appearance.write")
	}

	// 2) 插件 A 应用运行期覆写成功。
	st, err := invoke(callerA, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionApplyOverride, pluginapi.AppearanceOverrideRequest{
		Skin: sampleValidAPISkin("studio-1", "dark", "#4C8DFF"),
	})
	if err != nil || st.Source != "runtime" || st.OwnerPluginID != callerA.PluginID || st.ActiveSkin == nil {
		t.Fatalf("callerA apply_override failed: st=%+v err=%v", st, err)
	}

	// 3) 插件 B 无手势尝试抢占插件 A 覆写被拒载；携带一次性合法手势成功。
	if _, err := invoke(callerB, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionApplyOverride, pluginapi.AppearanceOverrideRequest{
		Skin: sampleValidAPISkin("other-1", "light", "#2563EB"),
	}); err == nil {
		t.Fatal("cross-owner takeover without gesture must be rejected")
	}
	if _, err := invoke(callerB, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionApplyOverride, pluginapi.AppearanceOverrideRequest{
		Skin:         sampleValidAPISkin("other-1", "light", "#2563EB"),
		GestureToken: "gt:theme-1", // 属于 callerA，跨插件盗用必须拒载
	}); err == nil {
		t.Fatal("cross-plugin stolen gesture must be rejected")
	}
	st, err = invoke(callerB, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionApplyOverride, pluginapi.AppearanceOverrideRequest{
		Skin:         sampleValidAPISkin("other-1", "light", "#2563EB"),
		GestureToken: "gt:takeover",
	})
	if err != nil || st.OwnerPluginID != callerB.PluginID {
		t.Fatalf("callerB authorized takeover failed: st=%+v err=%v", st, err)
	}
	// 重放已消费手势必须拒载。
	if _, err := invoke(callerB, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSetSystemTheme, pluginapi.AppearanceSystemThemeRequest{
		ThemeSource:  "dark",
		GestureToken: "gt:takeover",
	}); err == nil {
		t.Fatal("replayed gesture token must be rejected")
	}

	// 4) 过期代际手势必须拒载；合法手势切换系统主题同时清除覆写。
	if _, err := invoke(callerA, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSetSystemTheme, pluginapi.AppearanceSystemThemeRequest{
		ThemeSource:  "dark",
		GestureToken: "gt:expired-1",
	}); err == nil {
		t.Fatal("expired generation gesture token must be rejected")
	}
	st, err = invoke(callerA, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSetSystemTheme, pluginapi.AppearanceSystemThemeRequest{
		ThemeSource:  "dark",
		GestureToken: "gt:theme-1",
	})
	if err != nil || st.ThemeSource != "dark" || st.Source != "none" {
		t.Fatalf("set_system_theme failed: st=%+v err=%v", st, err)
	}

	// 5) 壁纸导入：非法路径与畸形图片被拒载，合法 uiAssets PNG 安全导入并仅暴露不透明 ImageRef。
	for _, badPath := range []string{"../etc/passwd", "ui/corrupt.png", "ui/missing.png"} {
		_, err := invoke(callerA, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSetBackdrop, pluginapi.AppearanceBackdropRequest{
			Backdrop: &pluginapi.AppearanceBackdropConfig{AssetPath: badPath, Opacity: 0.24, Filter: "none"},
		})
		if err == nil {
			t.Fatalf("bad assetPath %q must be rejected", badPath)
		}
	}
	st, err = invoke(callerA, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSetBackdrop, pluginapi.AppearanceBackdropRequest{
		Backdrop: &pluginapi.AppearanceBackdropConfig{AssetPath: "ui/wall.png", Opacity: 0.24, Filter: "dither"},
	})
	if err != nil || st.GlobalBackdrop == nil || !background.IsValidFileName(st.GlobalBackdrop.ImageRef) {
		t.Fatalf("valid backdrop import failed: st=%+v err=%v", st, err)
	}
	if filepath.IsAbs(st.GlobalBackdrop.ImageRef) {
		t.Fatalf("imageRef must never expose absolute host path: %q", st.GlobalBackdrop.ImageRef)
	}
	// 确认物理文件确实落盘在 <DataDir>/backgrounds 下。
	if _, statErr := os.Stat(filepath.Join(background.Dir(dataDir), st.GlobalBackdrop.ImageRef)); statErr != nil {
		t.Fatalf("imported backdrop file missing on disk: %v", statErr)
	}

	// 6) 磨砂枚举校验。
	if _, err := invoke(callerA, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSetGrain, pluginapi.AppearanceGrainRequest{Grain: "extreme"}); err == nil {
		t.Fatal("invalid grain must fail")
	}
	st, err = invoke(callerA, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSetGrain, pluginapi.AppearanceGrainRequest{Grain: "medium"})
	if err != nil || st.Grain != "medium" {
		t.Fatalf("set_grain failed: st=%+v err=%v", st, err)
	}

	// 7) 校验非法对比度皮肤返回 CodeInvalidArgument。
	badSkin := sampleValidAPISkin("low-contrast", "dark", "#4C8DFF")
	badSkin.Colors["ink"] = "#171A21"
	_, err = invoke(callerA, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionApplyOverride, pluginapi.AppearanceOverrideRequest{Skin: badSkin})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
		t.Fatalf("low contrast skin should return CodeInvalidArgument, got %v", err)
	}
}

func BenchmarkGatewayApplyOverrideMemory(b *testing.B) {
	svc := appearance.NewService("", nil)
	router := capimpl.New(capimpl.Config{})
	Register(router, &Deps{Service: svc})
	payload, err := json.Marshal(pluginapi.AppearanceOverrideRequest{
		Skin: sampleValidAPISkin("bench-mem", "dark", "#4C8DFF"),
	})
	if err != nil {
		b.Fatal(err)
	}
	req := capgate.Request{
		Caller:     capgate.CallerIdentity{PluginID: "com.plumeai.skin-studio", Generation: "g1"},
		Capability: pluginapi.CapAppearanceWrite,
		Action:     pluginapi.AppearanceActionApplyOverride,
		Payload:    payload,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := router.Invoke(context.Background(), req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGatewayApplyOverrideDisk(b *testing.B) {
	dir := b.TempDir()
	svc := appearance.NewService(dir, nil)
	router := capimpl.New(capimpl.Config{})
	Register(router, &Deps{Service: svc, DataDir: dir})
	payload, err := json.Marshal(pluginapi.AppearanceOverrideRequest{
		Skin: sampleValidAPISkin("bench-disk", "dark", "#4C8DFF"),
	})
	if err != nil {
		b.Fatal(err)
	}
	req := capgate.Request{
		Caller:     capgate.CallerIdentity{PluginID: "com.plumeai.skin-studio", Generation: "g1"},
		Capability: pluginapi.CapAppearanceWrite,
		Action:     pluginapi.AppearanceActionApplyOverride,
		Payload:    payload,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := router.Invoke(context.Background(), req); err != nil {
			b.Fatal(err)
		}
	}
}
