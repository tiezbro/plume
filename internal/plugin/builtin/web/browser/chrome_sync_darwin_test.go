//go:build darwin

// chrome_sync_darwin_test.go 验证 macOS Chrome Cookie 同步的端到端行为：
// 现代 Network/Cookies 与旧 Cookies 路径兼容、Local State 多配置文件切换、WAL 增量感知、
// Chrome v10 / v130+ AES-128-CBC 解密、分区 Cookie 跳过、Keychain 拒权立即停轮询及 FDA 权限错误上报。
package browser

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
)

func TestChromeSyncDarwinKeychainErrorNeverWritesEmptyCookie(t *testing.T) {
	futureChromeMicros := (time.Now().Add(time.Hour).Unix() + chromeEpochOffsetSeconds) * 1_000_000
	rows := [][]any{
		{
			"github.com",
			"user_session",
			"/",
			"",                        // plain value 为空
			[]byte("v10encryptedbuf"), // 存在加密 Cookie
			futureChromeMicros,
			int64(1),
			int64(1),
			int64(1),
			"",
			int64(0),
		},
	}

	cookies, err := parseChromeCookieRows(rows, 2, nil, errors.New("keychain denied: raw-secret-xyz"), time.Now())
	if !errors.Is(err, ErrKeychainUnavailable) {
		t.Fatalf("expected ErrKeychainUnavailable when keyErr != nil on encrypted cookie, got cookies=%+v err=%v", cookies, err)
	}
	if len(cookies) != 0 {
		t.Fatalf("must NOT emit empty-value cookies on keychain error, got %+v", cookies)
	}
	if msg := redactSyncError(err); strings.Contains(msg, "raw-secret-xyz") {
		t.Fatalf("redacted error must never expose raw keychain details, got %q", msg)
	}
}

type testChromeCookieRow struct {
	host       string
	name       string
	path       string
	plain      string
	enc        []byte
	expiresUTC int64
	secure     int64
	httpOnly   int64
	sameSite   int64
	topFrame   string
	crossSite  int64
}

func encryptTestChromeV10(t *testing.T, key []byte, hostKey, plaintext string, withV130Prefix bool) []byte {
	t.Helper()
	payload := []byte(plaintext)
	if withV130Prefix {
		sum := sha256.Sum256([]byte(hostKey))
		payload = append(sum[:], payload...)
	}
	pad := aes.BlockSize - (len(payload) % aes.BlockSize)
	padded := append(payload, bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	iv := bytes.Repeat([]byte{' '}, aes.BlockSize)
	ct := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, padded)
	return append([]byte("v10"), ct...)
}

func writeTestChromeSQLiteDB(t *testing.T, dbPath string, schemaCols int, rows []testChromeCookieRow) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.OpenOptions{})
	if err != nil {
		t.Fatalf("open test sqlite db: %v", err)
	}
	defer func() {
		// 测试夹具数据库关闭失败不影响后续断言。
		_ = db.Close()
	}()

	createSQL := `CREATE TABLE cookies (
		host_key TEXT NOT NULL,
		name TEXT NOT NULL,
		path TEXT NOT NULL,
		value TEXT NOT NULL,
		encrypted_value BLOB NOT NULL,
		expires_utc INTEGER NOT NULL,
		is_secure INTEGER NOT NULL,
		is_httponly INTEGER NOT NULL,
		samesite INTEGER NOT NULL`
	if schemaCols >= 1 {
		createSQL += `, top_frame_site_key TEXT NOT NULL DEFAULT ''`
	}
	if schemaCols >= 2 {
		createSQL += `, has_cross_site_ancestor INTEGER NOT NULL DEFAULT 0`
	}
	createSQL += `)`
	if _, err := db.Execute(t.Context(), createSQL); err != nil {
		t.Fatalf("create cookies table: %v", err)
	}

	for _, r := range rows {
		var insSQL string
		var args []any
		switch schemaCols {
		case 2:
			insSQL = `INSERT INTO cookies (host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite, top_frame_site_key, has_cross_site_ancestor) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
			args = []any{r.host, r.name, r.path, r.plain, r.enc, r.expiresUTC, r.secure, r.httpOnly, r.sameSite, r.topFrame, r.crossSite}
		case 1:
			insSQL = `INSERT INTO cookies (host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite, top_frame_site_key) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
			args = []any{r.host, r.name, r.path, r.plain, r.enc, r.expiresUTC, r.secure, r.httpOnly, r.sameSite, r.topFrame}
		default:
			insSQL = `INSERT INTO cookies (host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`
			args = []any{r.host, r.name, r.path, r.plain, r.enc, r.expiresUTC, r.secure, r.httpOnly, r.sameSite}
		}
		if _, err := db.Execute(t.Context(), insSQL, args...); err != nil {
			t.Fatalf("insert test cookie: %v", err)
		}
	}
}

func TestChromeSyncDarwinModernPathMultiProfileAndV130Decryption(t *testing.T) {
	chromeRoot := t.TempDir()
	testKey := []byte("0123456789abcdef")
	futureMicros := (time.Now().Add(2*time.Hour).Unix() + chromeEpochOffsetSeconds) * 1_000_000
	expiredMicros := (time.Now().Add(-2*time.Hour).Unix() + chromeEpochOffsetSeconds) * 1_000_000

	// Profile 1 使用现代 Network/Cookies + Chrome v130+ 双分区列与域绑定密文。
	profile1DB := filepath.Join(chromeRoot, "Profile 1", "Network", "Cookies")
	writeTestChromeSQLiteDB(t, profile1DB, 2, []testChromeCookieRow{
		{
			host: ".work.example.com", name: "sid", path: "/",
			enc:        encryptTestChromeV10(t, testKey, ".work.example.com", "synthetic-v130-token", true),
			expiresUTC: futureMicros, secure: 1, httpOnly: 1, sameSite: 1,
		},
		{
			host: "expired.example.com", name: "old", path: "/",
			enc:        encryptTestChromeV10(t, testKey, "expired.example.com", "expired-val", true),
			expiresUTC: expiredMicros,
		},
		{
			host: "embed.example.com", name: "part", path: "/",
			enc:        encryptTestChromeV10(t, testKey, "embed.example.com", "part-val", true),
			expiresUTC: futureMicros, topFrame: "https://parent.example.com", crossSite: 1,
		},
	})

	// Default 使用旧路径 Cookies + Chrome v114 单分区列与无域前缀 v10 密文。
	defaultDB := filepath.Join(chromeRoot, "Default", "Cookies")
	writeTestChromeSQLiteDB(t, defaultDB, 1, []testChromeCookieRow{
		{
			host: "personal.example.com", name: "session", path: "/",
			enc:        encryptTestChromeV10(t, testKey, "personal.example.com", "synthetic-legacy-token", false),
			expiresUTC: futureMicros, secure: 1, httpOnly: 1, sameSite: 2,
		},
		{
			host: "embed-old.example.com", name: "part_v114", path: "/",
			enc:        encryptTestChromeV10(t, testKey, "embed-old.example.com", "skip-me", false),
			expiresUTC: futureMicros, topFrame: "https://site.example.com",
		},
	})

	localStatePath := filepath.Join(chromeRoot, "Local State")
	writeLocalState := func(lastUsed string) {
		body := `{"profile":{"last_used":"` + lastUsed + `","info_cache":{"Default":{"name":"Personal"},"Profile 1":{"name":"Work"}}}}`
		if err := os.WriteFile(localStatePath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeLocalState("Profile 1")

	var keyCalls atomic.Int32
	reader := &darwinChromeReader{
		dataDir: chromeRoot,
		keyLoader: func(context.Context) ([]byte, error) {
			keyCalls.Add(1)
			return append([]byte(nil), testKey...), nil
		},
	}
	sink := newFakeCookieSink()
	localOnly := SyncCookie{Domain: "plume-only.example.com", Path: "/", Name: "local", Value: "keep"}
	if err := sink.SetCookie(localOnly); err != nil {
		t.Fatal(err)
	}

	syncer := NewChromeSyncer(reader, sink)
	defer syncer.Stop()

	// 1. 自动识别 Local State 中的 Profile 1，正确解密现代 Network/Cookies 并跳过分区与过期项。
	if err := syncer.Configure(t.Context(), true, ""); err != nil {
		t.Fatalf("Configure auto profile failed: %v", err)
	}
	st := syncer.Status()
	if st.ActiveProfile != "Profile 1" || st.SyncedCount != 1 || st.SkippedPart != 1 {
		t.Fatalf("unexpected status after Profile 1 sync: %+v", st)
	}
	workCookie := SyncCookie{Domain: ".work.example.com", Path: "/", Name: "sid"}
	if got, ok := sink.cookies[workCookie.Key()]; !ok || got.Value != "synthetic-v130-token" {
		t.Fatalf("expected decrypted v130 cookie in sink, got ok=%v cookie=%+v", ok, got)
	}
	if keyCalls.Load() != 1 {
		t.Fatalf("expected keychain loaded once and cached, got %d", keyCalls.Load())
	}

	// 2. 文件与 Local State 均未变化时，轮询 syncOnce(false) 直接按指纹跳过。
	beforeFp := reader.SourceFingerprint("")
	if err := syncer.syncOnce(t.Context(), false); err != nil {
		t.Fatalf("unchanged syncOnce failed: %v", err)
	}
	if reader.SourceFingerprint("") != beforeFp {
		t.Fatal("fingerprint should stay stable when files are unchanged")
	}

	// 2.5 SQLite WAL 写入未 checkpoint（仅变更 Cookies-wal）时，指纹变化并同步新登录态。
	walDB, err := sqlite.Open(t.Context(), profile1DB, sqlite.OpenOptions{})
	if err != nil {
		t.Fatalf("open profile1 db for WAL test: %v", err)
	}
	defer func() {
		// 测试 WAL 句柄退出关闭即可。
		_ = walDB.Close()
	}()
	if _, err := walDB.Query(t.Context(), "PRAGMA journal_mode = WAL"); err != nil {
		t.Fatalf("enable WAL mode: %v", err)
	}
	if _, err := walDB.Query(t.Context(), "PRAGMA wal_autocheckpoint = 0"); err != nil {
		t.Fatalf("disable autocheckpoint: %v", err)
	}
	walEnc := encryptTestChromeV10(t, testKey, "wal.example.com", "synthetic-wal-token", true)
	if _, err := walDB.Execute(t.Context(),
		`INSERT INTO cookies (host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite, top_frame_site_key, has_cross_site_ancestor) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"wal.example.com", "wal_sid", "/", "", walEnc, futureMicros, int64(1), int64(1), int64(1), "", int64(0),
	); err != nil {
		t.Fatalf("insert WAL cookie: %v", err)
	}
	if err := syncer.syncOnce(t.Context(), false); err != nil {
		t.Fatalf("WAL syncOnce failed: %v", err)
	}
	walCookie := SyncCookie{Domain: "wal.example.com", Path: "/", Name: "wal_sid"}
	if got, ok := sink.cookies[walCookie.Key()]; !ok || got.Value != "synthetic-wal-token" {
		t.Fatalf("expected WAL-only cookie synced without checkpoint, got ok=%v cookie=%+v", ok, got)
	}

	// 3. Chrome 切换当前活跃配置到 Default 后，指纹自动变化并单向切到旧路径 Default/Cookies（保留 Plume 独有 Cookie）。
	writeLocalState("Default")
	if err := syncer.syncOnce(t.Context(), false); err != nil {
		t.Fatalf("profile switch syncOnce failed: %v", err)
	}
	personalCookie := SyncCookie{Domain: "personal.example.com", Path: "/", Name: "session"}
	if sink.Has(workCookie) {
		t.Fatal("previous profile cookie should be removed after profile switch")
	}
	if got, ok := sink.cookies[personalCookie.Key()]; !ok || got.Value != "synthetic-legacy-token" {
		t.Fatalf("expected Default legacy cookie synced, got ok=%v cookie=%+v", ok, got)
	}
	if !sink.Has(localOnly) {
		t.Fatal("Plume-only cookie must survive Chrome profile switches")
	}
	if st2 := syncer.Status(); st2.ActiveProfile != "Default" || st2.SyncedCount != 1 || st2.SkippedPart != 1 {
		t.Fatalf("unexpected status after Default switch: %+v", st2)
	}
}

func TestChromeSyncDarwinKeychainDenialStopsPollingAndRetries(t *testing.T) {
	chromeRoot := t.TempDir()
	testKey := []byte("fedcba9876543210")
	futureMicros := (time.Now().Add(time.Hour).Unix() + chromeEpochOffsetSeconds) * 1_000_000
	dbPath := filepath.Join(chromeRoot, "Default", "Network", "Cookies")
	writeTestChromeSQLiteDB(t, dbPath, 2, []testChromeCookieRow{
		{
			host: "github.com", name: "user_session", path: "/",
			enc:        encryptTestChromeV10(t, testKey, "github.com", "synthetic-secret", true),
			expiresUTC: futureMicros, secure: 1, httpOnly: 1, sameSite: 1,
		},
	})

	var deny atomic.Bool
	deny.Store(true)
	var keyCalls atomic.Int32
	reader := &darwinChromeReader{
		dataDir: chromeRoot,
		keyLoader: func(context.Context) ([]byte, error) {
			keyCalls.Add(1)
			if deny.Load() {
				return nil, ErrKeychainUnavailable
			}
			return append([]byte(nil), testKey...), nil
		},
	}
	sink := newFakeCookieSink()
	syncer := NewChromeSyncer(reader, sink)
	syncer.SetInterval(5 * time.Millisecond)
	defer syncer.Stop()

	if err := syncer.Configure(t.Context(), true, ""); !errors.Is(err, ErrKeychainUnavailable) {
		t.Fatalf("expected ErrKeychainUnavailable on denied keychain, got %v", err)
	}
	syncer.waitWorkerDoneForTest(t, time.Second)
	if keyCalls.Load() != 1 {
		t.Fatalf("denied keychain must stop polling immediately after 1 attempt, got %d", keyCalls.Load())
	}
	if st := syncer.Status(); !st.Paused || st.LastErrMessage == "" {
		t.Fatalf("expected paused error status after denial, got %+v", st)
	}

	// 允许授权后手动重试必须恢复同步并清空错误。
	deny.Store(false)
	if err := syncer.Configure(t.Context(), true, ""); err != nil {
		t.Fatalf("manual retry after granting keychain failed: %v", err)
	}
	if st := syncer.Status(); st.Paused || st.LastErrMessage != "" || st.SyncedCount != 1 {
		t.Fatalf("expected healthy status after retry, got %+v", st)
	}
}

func TestChromeSyncDarwinFDAPermissionError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores chmod 000 permission checks")
	}
	chromeRoot := t.TempDir()
	dbPath := filepath.Join(chromeRoot, "Default", "Network", "Cookies")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath, []byte("locked"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// 恢复写权限以便 TempDir 清理。
		_ = os.Chmod(dbPath, 0o600)
	})

	reader := &darwinChromeReader{dataDir: chromeRoot}
	if err := reader.CheckAccess(""); !errors.Is(err, ErrFDARequired) {
		t.Fatalf("expected ErrFDARequired from CheckAccess, got %v", err)
	}
	if _, err := reader.ReadCookies(t.Context(), ""); !errors.Is(err, ErrFDARequired) {
		t.Fatalf("expected ErrFDARequired from ReadCookies, got %v", err)
	}
}
