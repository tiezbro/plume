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
		rows := []struct {
			host, name, path, val string
			enc                   []byte
			exp                   int64
			partKey               string
		}{
			{".example.com", "sid", "/", "", encLegacy, futureMicros, ""},
			{".v130.example.com", "auth", "/app", "", encV130, futureMicros, ""},
			{".part.example.com", "chip", "/", "part-val", nil, futureMicros, "https://embed.example.com"},
		}
		for _, r := range rows {
			if _, e := rw.Execute(ctx,
				`INSERT INTO cookies (host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite, top_frame_site_key, has_cross_site_ancestor)
				 VALUES (?, ?, ?, ?, ?, ?, 1, 1, 1, ?, 0)`,
				r.host, r.name, r.path, r.val, r.enc, r.exp, r.partKey,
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
	if len(cookies) != 3 {
		t.Fatalf("got %d cookies, want 3", len(cookies))
	}
	byName := map[string]SyncCookie{}
	for _, c := range cookies {
		byName[c.Name] = c
		if strings.Contains(c.String(), c.Value) && c.Value != "" {
			t.Fatalf("SyncCookie.String leaked value for %s", c.Name)
		}
	}
	if byName["sid"].Value != "legacy-secret-1" || byName["sid"].Partitioned {
		t.Fatalf("unexpected legacy cookie: %+v", byName["sid"])
	}
	if byName["auth"].Value != "v130-secret-2" || byName["auth"].Partitioned {
		t.Fatalf("unexpected v130 cookie: %+v", byName["auth"])
	}
	if !byName["chip"].Partitioned {
		t.Fatalf("expected partitioned cookie flagged: %+v", byName["chip"])
	}
}
