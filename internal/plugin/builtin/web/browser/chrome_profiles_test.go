//go:build darwin

// chrome_profiles_test.go 验证现代 Chrome Network/Cookies 与旧路径兼容、
// Local State 多配置文件读取、展示名映射、路径穿越防护以及 WAL 变更指纹感知。
package browser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChromeProfileDiscoveryModernAndLegacyPaths(t *testing.T) {
	root := t.TempDir()

	// Default 同时存在现代与旧版路径，应优先命中现代 Network/Cookies。
	defaultModern := filepath.Join(root, "Default", "Network", "Cookies")
	defaultLegacy := filepath.Join(root, "Default", "Cookies")
	// Profile 1 仅存在现代 Network/Cookies（且是 Local State 中 last_used 活跃配置）。
	profile1Modern := filepath.Join(root, "Profile 1", "Network", "Cookies")
	// Profile 2 仅存在旧版 Cookies 路径。
	profile2Legacy := filepath.Join(root, "Profile 2", "Cookies")
	// 访客与无关目录必须被过滤，绝不作为可同步用户配置返回。
	guestCookies := filepath.Join(root, "Guest Profile", "Network", "Cookies")
	crashpadDir := filepath.Join(root, "Crashpad")

	for _, f := range []string{defaultModern, defaultLegacy, profile1Modern, profile2Legacy, guestCookies} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(crashpadDir, 0o700); err != nil {
		t.Fatal(err)
	}

	localState := `{
		"profile": {
			"last_used": "Profile 1",
			"last_active_profiles": ["Profile 1", "Default"],
			"info_cache": {
				"Default": {"name": "Personal"},
				"Profile 1": {"name": "Work", "shortcut_name": "WorkShort"},
				"Profile 2": {"gaia_name": "Research"},
				"Profile 3": {"name": "Temp", "is_ephemeral": true},
				"Guest Profile": {"name": "Guest"}
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(root, "Local State"), []byte(localState), 0o600); err != nil {
		t.Fatal(err)
	}

	profiles, activeDir, err := discoverChromeProfilesInDir(root)
	if err != nil {
		t.Fatalf("discoverChromeProfilesInDir failed: %v", err)
	}
	if activeDir != "Profile 1" {
		t.Fatalf("expected active profile Profile 1, got %q", activeDir)
	}
	if len(profiles) != 3 {
		t.Fatalf("expected 3 non-ephemeral user profiles, got %+v", profiles)
	}
	if profiles[0].Dir != "Profile 1" || !profiles[0].Active || profiles[0].DisplayName != "Work" || profiles[0].CookiesPath != profile1Modern {
		t.Fatalf("unexpected primary profile: %+v", profiles[0])
	}

	// 1. 自动模式（空字符串）优先解析 Local State 当前活跃配置与现代路径。
	gotProf, gotPath, err := resolveChromeCookieSourceInDir(root, "")
	if err != nil || gotProf != "Profile 1" || gotPath != profile1Modern {
		t.Fatalf("auto resolve mismatch: prof=%q path=%q err=%v", gotProf, gotPath, err)
	}

	// 2. 指定 Default 时优先现代 Network/Cookies，不误读旧 Cookies。
	gotProf, gotPath, err = resolveChromeCookieSourceInDir(root, "Default")
	if err != nil || gotProf != "Default" || gotPath != defaultModern {
		t.Fatalf("default modern resolve mismatch: prof=%q path=%q err=%v", gotProf, gotPath, err)
	}

	// 3. 指定仅存在旧路径的 Profile 2 时自动回退到 <Profile>/Cookies。
	gotProf, gotPath, err = resolveChromeCookieSourceInDir(root, "Profile 2")
	if err != nil || gotProf != "Profile 2" || gotPath != profile2Legacy {
		t.Fatalf("legacy fallback mismatch: prof=%q path=%q err=%v", gotProf, gotPath, err)
	}

	// 4. 支持按 Local State 展示名定位配置目录。
	gotProf, gotPath, err = resolveChromeCookieSourceInDir(root, "Work")
	if err != nil || gotProf != "Profile 1" || gotPath != profile1Modern {
		t.Fatalf("display name resolve mismatch: prof=%q path=%q err=%v", gotProf, gotPath, err)
	}

	// 5. 路径穿越与访客目录必须被拒绝。
	for _, bad := range []string{"../etc", "Default/Network", `a\b`, "Guest Profile", "System Profile"} {
		if isSafeChromeProfileDir(bad) {
			t.Fatalf("unsafe profile dir %q must be rejected", bad)
		}
	}
	if _, _, err := resolveChromeCookieSourceInDir(root, "../secret"); err == nil {
		t.Fatal("path traversal profile must return error")
	}
}

func TestChromeProfileFallbackLegacyDefaultSettingAndWALFingerprint(t *testing.T) {
	root := t.TempDir()
	profile1 := filepath.Join(root, "Profile 1", "Network", "Cookies")
	if err := os.MkdirAll(filepath.Dir(profile1), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile1, []byte("db-v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	localState := `{"profile":{"last_used":"Profile 1","info_cache":{"Profile 1":{"name":"Work"}}}}`
	if err := os.WriteFile(filepath.Join(root, "Local State"), []byte(localState), 0o600); err != nil {
		t.Fatal(err)
	}

	// 旧版 browser.json 曾默认写入 "Default"：若 Default 无 Cookies，自动回退到 Local State 活跃配置。
	gotProf, gotPath, err := resolveChromeCookieSourceInDir(root, "Default")
	if err != nil || gotProf != "Profile 1" || gotPath != profile1 {
		t.Fatalf("legacy Default fallback mismatch: prof=%q path=%q err=%v", gotProf, gotPath, err)
	}

	// 显式指定不存在的 Profile 99 绝不串读其他配置。
	if _, _, err := resolveChromeCookieSourceInDir(root, "Profile 99"); !os.IsNotExist(err) {
		t.Fatalf("expected os.ErrNotExist for missing explicit profile, got %v", err)
	}

	// 仅更新 SQLite -wal 文件（不触碰主库）时，修改时间与指纹必须立即变化。
	baseTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(profile1, baseTime, baseTime); err != nil {
		t.Fatal(err)
	}
	fpBefore := chromeSourceFingerprint("Profile 1", profile1)
	mtBefore := chromeSourceModTime(profile1)

	walPath := profile1 + "-wal"
	if err := os.WriteFile(walPath, []byte("wal-frame-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	walTime := baseTime.Add(5 * time.Second)
	if err := os.Chtimes(walPath, walTime, walTime); err != nil {
		t.Fatal(err)
	}

	fpAfter := chromeSourceFingerprint("Profile 1", profile1)
	mtAfter := chromeSourceModTime(profile1)
	if fpAfter == fpBefore {
		t.Fatalf("WAL update must change fingerprint: %q", fpAfter)
	}
	if !mtAfter.After(mtBefore) {
		t.Fatalf("WAL update must advance modTime: before=%v after=%v", mtBefore, mtAfter)
	}

	// Settings 默认 ChromeProfile 为空（自动识别）并清洗非法路径穿越值。
	if def := DefaultSettings(); def.ChromeProfile != "" {
		t.Fatalf("expected empty default ChromeProfile for auto-detect, got %q", def.ChromeProfile)
	}
	norm := (Settings{ChromeProfile: "../evil"}).Normalize()
	if norm.ChromeProfile != "" {
		t.Fatalf("expected unsafe ChromeProfile cleared by Normalize, got %q", norm.ChromeProfile)
	}
	keep := (Settings{ChromeProfile: "  Profile 1  "}).Normalize()
	if keep.ChromeProfile != "Profile 1" || !strings.HasPrefix(fpAfter, "Profile 1\x00") {
		t.Fatalf("expected valid ChromeProfile trimmed and preserved, got %q", keep.ChromeProfile)
	}
}
