//go:build darwin

package web

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plume/internal/infra/storage/sqlitedb"
)

func encryptTestChromeCookie(t *testing.T, key []byte, hostKey, plain string, withV130Prefix bool) []byte {
	t.Helper()
	var payload []byte
	if withV130Prefix {
		sum := sha256.Sum256([]byte(hostKey))
		payload = append(payload, sum[:]...)
	}
	payload = append(payload, []byte(plain)...)
	pad := aes.BlockSize - (len(payload) % aes.BlockSize)
	payload = append(payload, bytes.Repeat([]byte{byte(pad)}, pad)...)

	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	iv := bytes.Repeat([]byte{' '}, aes.BlockSize)
	ct := make([]byte, len(payload))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, payload)
	return append([]byte("v10"), ct...)
}

func TestDarwinChromeReaderViaSQLiteDB(t *testing.T) {
	chromeRoot := t.TempDir()
	netDir := filepath.Join(chromeRoot, "Default", "Network")
	if err := os.MkdirAll(netDir, 0o700); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	cookiesDBPath := filepath.Join(netDir, "Cookies")

	ctx := context.Background()
	eng, err := sqlitedb.Open(ctx, sqlitedb.Config{
		Path: cookiesDBPath,
		Schema: sqlitedb.SchemaSpec{
			BaselineDDL: []string{
				`CREATE TABLE cookies (
					host_key TEXT NOT NULL,
					name TEXT NOT NULL,
					path TEXT NOT NULL,
					value TEXT NOT NULL,
					encrypted_value BLOB NOT NULL,
					expires_utc INTEGER NOT NULL,
					is_secure INTEGER NOT NULL,
					is_httponly INTEGER NOT NULL,
					samesite INTEGER NOT NULL,
					top_frame_site_key TEXT NOT NULL DEFAULT '',
					has_cross_site_ancestor INTEGER NOT NULL DEFAULT 0
				)`,
			},
		},
	})
	if err != nil {
		t.Fatalf("sqlitedb.Open failed: %v", err)
	}

	aesKey := []byte("0123456789abcdef")
	futureMicros := (time.Now().Add(24*time.Hour).Unix() + chromeEpochOffsetSeconds) * 1_000_000
	encLegacy := encryptTestChromeCookie(t, aesKey, ".example.com", "legacy-secret-1", false)
	encV130 := encryptTestChromeCookie(t, aesKey, ".v130.example.com", "v130-secret-2", true)

	err = eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		// Chromium DB v23+ 对所有未分区 Cookie 固定写入 top_frame_site_key="" 且 has_cross_site_ancestor=1。
		rows := []struct {
			host, name, path, val string
			enc                   []byte
			exp                   int64
			secure                int64
			sameSite              int64
			partKey               string
			crossSiteAncestor     int64
		}{
			{".example.com", "sid", "/", "", encLegacy, futureMicros, 1, 1, "", 1},
			{".v130.example.com", "auth", "/app", "", encV130, futureMicros, 1, 0, "", 1},
			{".legacy-http.example.com", "prefs", "/", "theme=dark", nil, 9_000_000_000_000_000_000, 0, 0, "", 1},
			{".part.example.com", "chip", "/", "part-val", nil, futureMicros, 1, 1, "https://embed.example.com", 0},
		}
		for _, r := range rows {
			if _, e := rw.Execute(ctx,
				`INSERT INTO cookies (host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite, top_frame_site_key, has_cross_site_ancestor)
				 VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)`,
				r.host, r.name, r.path, r.val, r.enc, r.exp, r.secure, r.sameSite, r.partKey, r.crossSiteAncestor,
			); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("insert test cookies failed: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("close test cookies db failed: %v", err)
	}

	reader := &darwinChromeReader{
		dataDir:   chromeRoot,
		keyLoader: func(context.Context) ([]byte, error) { return aesKey, nil },
	}
	if err := reader.CheckAccess("Default"); err != nil {
		t.Fatalf("CheckAccess failed: %v", err)
	}
	cookies, err := reader.ReadCookies(ctx, "Default")
	if err != nil {
		t.Fatalf("ReadCookies failed: %v", err)
	}
	if len(cookies) != 4 {
		t.Fatalf("got %d cookies, want 4", len(cookies))
	}
	byName := map[string]SyncCookie{}
	for _, c := range cookies {
		byName[c.Name] = c
		if strings.Contains(c.String(), c.Value) && c.Value != "" {
			t.Fatalf("SyncCookie.String leaked value for %s", c.Name)
		}
	}
	if byName["sid"].Value != "legacy-secret-1" || byName["sid"].Partitioned {
		t.Fatalf("unexpected legacy cookie (has_cross_site_ancestor=1 with empty top_frame_site_key must be unpartitioned): %+v", byName["sid"])
	}
	if byName["auth"].Value != "v130-secret-2" || byName["auth"].Partitioned || byName["auth"].SameSite != "none" {
		t.Fatalf("unexpected v130 cookie: %+v", byName["auth"])
	}
	if byName["prefs"].Partitioned || byName["prefs"].SameSite == "none" || byName["prefs"].Expires.Year() > 9999 {
		t.Fatalf("non-secure SameSite=None / far-future expiry cookie must be normalized safely: %+v", byName["prefs"])
	}
	if !byName["chip"].Partitioned {
		t.Fatalf("expected partitioned cookie flagged: %+v", byName["chip"])
	}
}

func writeFakeChromeProfileRoot(t *testing.T, root, profileName string) {
	t.Helper()
	netDir := filepath.Join(root, "Default", "Network")
	if err := os.MkdirAll(netDir, 0o700); err != nil {
		t.Fatalf("mkdir %s failed: %v", netDir, err)
	}
	if err := os.WriteFile(filepath.Join(netDir, "Cookies"), []byte("placeholder"), 0o600); err != nil {
		t.Fatalf("write Cookies failed: %v", err)
	}
	localState := `{"profile":{"last_used":"Default","info_cache":{"Default":{"name":"` + profileName + `"}}}}`
	if err := os.WriteFile(filepath.Join(root, "Local State"), []byte(localState), 0o600); err != nil {
		t.Fatalf("write Local State failed: %v", err)
	}
}

func TestChromeUserDataDirEnvIsolation(t *testing.T) {
	// 构造带模拟宿主机 Chrome 数据的假 HOME，验证设置 PLUME_CHROME_USER_DATA_DIR 时绝不回退读取宿主机目录。
	fakeHome := t.TempDir()
	hostChromeRoot := filepath.Join(fakeHome, "Library", "Application Support", "Google", "Chrome")
	writeFakeChromeProfileRoot(t, hostChromeRoot, "HostRealProfile")
	t.Setenv("HOME", fakeHome)

	t.Run("empty temp dir isolates from host chrome", func(t *testing.T) {
		t.Setenv(EnvChromeUserDataDir, t.TempDir())
		profiles, err := ListChromeProfiles()
		if err != nil {
			t.Fatalf("ListChromeProfiles failed: %v", err)
		}
		if len(profiles) != 0 {
			t.Fatalf("expected 0 profiles in isolated empty temp dir, got %+v", profiles)
		}
		reader := &darwinChromeReader{}
		if err := reader.CheckAccess(""); err != nil {
			t.Fatalf("CheckAccess failed: %v", err)
		}
		if fp := reader.SourceFingerprint(""); fp != "" {
			t.Fatalf("expected empty SourceFingerprint in isolated empty dir, got %q", fp)
		}
		cookies, err := reader.ReadCookies(context.Background(), "")
		if err != nil || len(cookies) != 0 {
			t.Fatalf("expected empty cookies in isolated empty dir, got cookies=%v err=%v", cookies, err)
		}
	})

	for _, sentinel := range []string{"none", "NONE", ""} {
		t.Run("sentinel_"+sentinel, func(t *testing.T) {
			t.Setenv(EnvChromeUserDataDir, sentinel)
			profiles, err := ListChromeProfiles()
			if err != nil {
				t.Fatalf("ListChromeProfiles(%q) failed: %v", sentinel, err)
			}
			if len(profiles) != 0 {
				t.Fatalf("expected 0 profiles for sentinel %q, got %+v", sentinel, profiles)
			}
			reader := &darwinChromeReader{}
			if fp := reader.SourceFingerprint(""); fp != "" {
				t.Fatalf("expected empty SourceFingerprint for sentinel %q, got %q", sentinel, fp)
			}
			cookies, err := reader.ReadCookies(context.Background(), "")
			if err != nil || len(cookies) != 0 {
				t.Fatalf("expected empty cookies for sentinel %q, got cookies=%v err=%v", sentinel, cookies, err)
			}
		})
	}

	t.Run("explicit custom dir overrides host chrome", func(t *testing.T) {
		isolatedRoot := t.TempDir()
		writeFakeChromeProfileRoot(t, isolatedRoot, "IsolatedTestProfile")
		t.Setenv(EnvChromeUserDataDir, isolatedRoot)

		profiles, err := ListChromeProfiles()
		if err != nil {
			t.Fatalf("ListChromeProfiles failed: %v", err)
		}
		if len(profiles) != 1 || profiles[0].DisplayName != "IsolatedTestProfile" {
			t.Fatalf("expected only IsolatedTestProfile, got %+v", profiles)
		}
	})

	t.Run("unset falls back to home dir", func(t *testing.T) {
		t.Setenv(EnvChromeUserDataDir, "")
		if err := os.Unsetenv(EnvChromeUserDataDir); err != nil {
			t.Fatalf("unsetenv failed: %v", err)
		}
		profiles, err := ListChromeProfiles()
		if err != nil {
			t.Fatalf("ListChromeProfiles failed: %v", err)
		}
		if len(profiles) != 1 || profiles[0].DisplayName != "HostRealProfile" {
			t.Fatalf("expected HostRealProfile from fake HOME fallback, got %+v", profiles)
		}
	})
}
