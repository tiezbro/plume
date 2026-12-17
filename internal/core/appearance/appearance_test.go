// appearance_test.go 覆盖宿主外观底座的统一 WCAG 合成校验、第三方静态皮肤转换等价性、
// 冷启动三态目录对账、损坏文件保护、同 ID 换色修订号刷新与缓存性能基线。
package appearance

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wJiaaa/plume/pkg/uischema"
)

func sampleValidResolvedSkin(id, name, base, accent string) ResolvedSkin {
	if base == "dark" {
		return ResolvedSkin{
			ID:   id,
			Name: name,
			Base: "dark",
			Colors: map[string]string{
				"root":       "#0E0E10",
				"shell":      "#0A0A0C",
				"sidebar":    "#141417",
				"card":       "#141417",
				"card-hover": "#E2E2E614",
				"elevated":   "#E2E2E624",
				"ink":        "#E2E2E6",
				"ink-muted":  "#9E9EA6",
				"ink-faint":  "#7A7A82",
				"accent":     accent,
				"accent-dim": "#15203C",
				"line":       "#222226",
			},
		}
	}
	return ResolvedSkin{
		ID:   id,
		Name: name,
		Base: "light",
		Colors: map[string]string{
			"root":       "#F7F7F8",
			"shell":      "#FFFFFF",
			"sidebar":    "#F0F0F2",
			"card":       "#FAFAFA",
			"card-hover": "#27272A0F",
			"elevated":   "#27272A1C",
			"ink":        "#27272A",
			"ink-muted":  "#5F5F68",
			"ink-faint":  "#71717B",
			"accent":     accent,
			"accent-dim": "#E0E6F7",
			"line":       "#E4E4E7",
		},
	}
}

func TestValidateResolvedSkinWCAGAndAlphaComposite(t *testing.T) {
	okSkin := sampleValidResolvedSkin("custom-light", "Light", "light", "#1B4ED8")
	validated, err := ValidateResolvedSkin(okSkin)
	if err != nil {
		t.Fatalf("expected valid light skin, got %v", err)
	}
	if validated.Colors["shell"] != "#FFFFFF" || validated.Colors["card-hover"] != "#27272A0F" {
		t.Fatalf("unexpected normalized colors: %+v", validated.Colors)
	}

	// 核心不透明通道传入半透明色必须拒绝。
	transparentCore := sampleValidResolvedSkin("bad-alpha", "BadAlpha", "light", "#1B4ED8")
	transparentCore.Colors["ink"] = "#27272A80"
	if _, err := ValidateResolvedSkin(transparentCore); ErrorCodeOf(err) != ErrInvalidColors {
		t.Fatalf("expected ErrInvalidColors for translucent ink, got %v", err)
	}

	// 半透明 card-hover 合成到 card 后导致文字对比度不足必须拒绝（模拟深黑不透明悬停盖在浅底黑字上）。
	lowContrastHover := sampleValidResolvedSkin("bad-hover", "BadHover", "light", "#1B4ED8")
	lowContrastHover.Colors["card-hover"] = "#101010E0"
	if _, err := ValidateResolvedSkin(lowContrastHover); ErrorCodeOf(err) != ErrLowContrast {
		t.Fatalf("expected ErrLowContrast for dark translucent card-hover, got %v", err)
	}

	// 非法圆角必须拒绝。
	badR := float32(99)
	badRadiusSkin := sampleValidResolvedSkin("bad-r", "BadR", "light", "#1B4ED8")
	badRadiusSkin.RadiusBtn = &badR
	if _, err := ValidateResolvedSkin(badRadiusSkin); ErrorCodeOf(err) != ErrInvalidRadius {
		t.Fatalf("expected ErrInvalidRadius, got %v", err)
	}
}

func TestConvertPluginSkinManifestEquivalence(t *testing.T) {
	// 1. 仅给 accent：默认浅色底色补齐且保留 ext:<pluginID>:<skinID>:light ID 语义。
	smAccentOnly, err := uischema.DecodeSkinManifest([]byte(`{
		"id": "paper",
		"name": "Paper",
		"light": {"accent": "#2563EB"},
		"motion": {"preset": "focus", "speedPercent": 115, "surfaceRhythm": "quick"}
	}`))
	if err != nil {
		t.Fatalf("decode accent-only manifest: %v", err)
	}
	items, err := ConvertPluginSkinManifest("vendor.paper", smAccentOnly)
	if err != nil || len(items) != 1 {
		t.Fatalf("convert accent-only failed: len=%d err=%v", len(items), err)
	}
	if items[0].ID != "ext:vendor.paper:paper:light" || items[0].Skin.Colors["accent"] != "#2563EB" {
		t.Fatalf("unexpected static skin: %+v", items[0])
	}
	if items[0].Skin.Motion == nil || items[0].Skin.Motion.SpeedPercent != 115 {
		t.Fatalf("expected motion suggestion preserved, got %+v", items[0].Skin.Motion)
	}

	// 2. 仅 dark 变体 + 显式 bgHover：不被默认半透明交互 token 覆盖。
	smDarkHover, err := uischema.DecodeSkinManifest([]byte(`{
		"id": "obsidian",
		"name": "Obsidian",
		"dark": {"bgHover": "#222530", "accent": "#4B7CF5"}
	}`))
	if err != nil {
		t.Fatalf("decode dark manifest: %v", err)
	}
	darkItems, err := ConvertPluginSkinManifest("vendor.obs", smDarkHover)
	if err != nil || len(darkItems) != 1 {
		t.Fatalf("convert dark manifest failed: len=%d err=%v", len(darkItems), err)
	}
	if darkItems[0].ID != "ext:vendor.obs:obsidian:dark" || darkItems[0].Skin.Colors["card-hover"] != "#222530" {
		t.Fatalf("explicit bgHover must not be shadowed: got %q", darkItems[0].Skin.Colors["card-hover"])
	}
}

func TestServicePersistenceColdStartReconcileAndSameIDRefresh(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(dir, nil)
	if svc.View().CatalogState != CatalogPending {
		t.Fatalf("initial catalog state must be pending, got %s", svc.View().CatalogState)
	}

	// 1. 同一皮肤 ID 连续更新不同强调色必须递增 Revision 并改变 CacheKey。
	v1, err := svc.SetRuntimeOverride("com.plumeai.skin-studio", sampleValidResolvedSkin("custom-1", "My Skin", "light", "#1B4ED8"))
	if err != nil {
		t.Fatalf("apply first override: %v", err)
	}
	v2, err := svc.SetRuntimeOverride("com.plumeai.skin-studio", sampleValidResolvedSkin("custom-1", "My Skin", "light", "#C9426A"))
	if err != nil {
		t.Fatalf("apply second override: %v", err)
	}
	if v2.Active.Revision <= v1.Active.Revision || v2.Active.CacheKey() == v1.Active.CacheKey() {
		t.Fatalf("same SkinID update must advance revision and cache key: %q vs %q", v1.Active.CacheKey(), v2.Active.CacheKey())
	}

	// 2. 冷启动重启：目录尚未就绪前（CatalogPending）直接恢复持久化覆写；目录失败也不误清。
	restarted := NewService(dir, nil)
	if sk, ok := restarted.View().ActiveSkin(); !ok || sk.Colors["accent"] != "#C9426A" {
		t.Fatalf("cold start must restore persisted override before catalog scan, got ok=%v skin=%+v", ok, sk)
	}
	failedView := restarted.MarkCatalogFailed()
	if failedView.CatalogState != CatalogFailed || !failedView.Active.HasSkin() {
		t.Fatalf("CatalogFailed must preserve persisted override, got %+v", failedView)
	}

	// 3. 目录就绪且属主仍启用（即使 onDemand 进程空闲退出）：必须保留已提交外观。
	kept, err := restarted.ReconcileCatalog(map[string]bool{"com.plumeai.skin-studio": true})
	if err != nil || !kept.Active.HasSkin() {
		t.Fatalf("enabled owner must keep committed override, err=%v active=%+v", err, kept.Active)
	}

	// 4. 属主停用或卸载：自动回退至 SourceNone 并持久化。
	reverted, err := restarted.ReconcileCatalog(map[string]bool{})
	if err != nil || reverted.Active.HasSkin() || reverted.Active.Source != SourceNone {
		t.Fatalf("disabled owner must revert override, err=%v active=%+v", err, reverted.Active)
	}

	// 5. 磁盘损坏文件绝不覆写原文件且返回 LoadErr。
	corruptDir := t.TempDir()
	stateFile := filepath.Join(corruptDir, "appearance", "state.json")
	if err := os.MkdirAll(filepath.Dir(stateFile), 0o700); err != nil {
		t.Fatal(err)
	}
	corruptRaw := []byte("{not-valid-json")
	if err := os.WriteFile(stateFile, corruptRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	damaged := NewService(corruptDir, nil)
	if ErrorCodeOf(damaged.LoadErr()) != ErrInvalidStateFile {
		t.Fatalf("expected ErrInvalidStateFile, got %v", damaged.LoadErr())
	}
	afterRaw, err := os.ReadFile(stateFile)
	if err != nil || string(afterRaw) != string(corruptRaw) {
		t.Fatalf("damaged state.json must never be overwritten")
	}
}

func BenchmarkValidateResolvedSkin(b *testing.B) {
	sk := sampleValidResolvedSkin("bench-1", "Bench", "dark", "#4B7CF5")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ValidateResolvedSkin(sk); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLoadAppearanceState(b *testing.B) {
	dir := b.TempDir()
	svc := NewService(dir, nil)
	if _, err := svc.SetRuntimeOverride("com.plumeai.skin-studio", sampleValidResolvedSkin("bench-load", "Bench", "dark", "#4B7CF5")); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		reloaded := NewService(dir, nil)
		if !reloaded.View().Active.HasSkin() {
			b.Fatal("expected persisted skin")
		}
	}
}
