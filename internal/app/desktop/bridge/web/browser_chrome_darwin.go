//go:build darwin

// browser_chrome_darwin.go 在 macOS 下以零 cgo、零互斥锁方式实现 Chrome Cookies 临时副本解析
// （统一经 internal/infra/storage/sqlitedb 打开与只读查询）与 Keychain AES-128-CBC 解密。
package web

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/pbkdf2"

	"plume/internal/infra/storage/sqlitedb"
)

const (
	chromeEpochOffsetSeconds = 11644473600  // 1601-01-01 到 1970-01-01 的秒数差
	maxCookieExpiryUnixSec   = 253402300799 // 9999-12-31T23:59:59Z，避免超长过期时间触碰 mygo 年份上限
	chromeSalt               = "saltysalt"
	chromePBKDF2Iterations   = 1003
	chromeKeyLen             = 16
)

func isChromeSyncSupported() bool { return true }

func defaultChromeCookieReader() ChromeCookieReader {
	return &darwinChromeReader{}
}

// ListChromeProfiles 返回当前 macOS 用户 Chrome 数据目录下发现的脱敏配置文件列表。
func ListChromeProfiles() ([]ChromeProfileInfo, error) {
	root, err := defaultChromeDataDir()
	if err != nil {
		return nil, err
	}
	if root == "" {
		return []ChromeProfileInfo{}, nil
	}
	profiles, _, err := discoverChromeProfilesInDir(root)
	return profiles, err
}

type darwinChromeReader struct {
	dataDir    string
	keyLoader  func(context.Context) ([]byte, error)
	keySemOnce sync.Once
	keySem     chan struct{}
	cachedKey  atomic.Pointer[[]byte]
}

func (r *darwinChromeReader) ensureKeySem() chan struct{} {
	r.keySemOnce.Do(func() {
		r.keySem = make(chan struct{}, 1)
	})
	return r.keySem
}

func defaultChromeDataDir() (string, error) {
	// 因为测试与后台 E2E 严禁触碰宿主机真实 Chrome 用户目录，
	// 所以显式设置 PLUME_CHROME_USER_DATA_DIR 时仅以该目录为唯一候选根，绝不回退 os.UserHomeDir()。
	if raw, ok := os.LookupEnv(EnvChromeUserDataDir); ok {
		dir := strings.TrimSpace(raw)
		if dir == "" || strings.EqualFold(dir, "none") {
			return "", nil
		}
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("browser: home directory unavailable")
	}
	return filepath.Join(home, "Library", "Application Support", "Google", "Chrome"), nil
}

func resolveChromeCookieSourceInDir(root, requestedProfile string) (string, string, error) {
	req := strings.TrimSpace(requestedProfile)
	if req == "" {
		_, activeDir, err := discoverChromeProfilesInDir(root)
		if err != nil {
			return "", "", err
		}
		cPath, pErr := resolveProfileCookiesPath(root, activeDir)
		return activeDir, cPath, pErr
	}
	if strings.ContainsAny(req, "/\\\x00") || strings.Contains(req, "..") {
		return "", "", errors.New("browser: invalid chrome profile")
	}
	if isSafeChromeProfileDir(req) {
		cPath, err := resolveProfileCookiesPath(root, req)
		if err == nil {
			return req, cPath, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return req, "", err
		}
	}
	profiles, activeDir, err := discoverChromeProfilesInDir(root)
	if err != nil {
		return "", "", err
	}
	for _, prof := range profiles {
		if strings.EqualFold(prof.DisplayName, req) && prof.CookiesPath != "" {
			return prof.Dir, prof.CookiesPath, nil
		}
	}
	if req == "Default" && activeDir != "" && activeDir != "Default" {
		cPath, pErr := resolveProfileCookiesPath(root, activeDir)
		if pErr == nil {
			return activeDir, cPath, nil
		}
		if !errors.Is(pErr, os.ErrNotExist) {
			return activeDir, "", pErr
		}
	}
	return req, "", os.ErrNotExist
}

func chromeSourceModTime(cookiesPath string) time.Time {
	if strings.TrimSpace(cookiesPath) == "" {
		return time.Time{}
	}
	var latest time.Time
	for _, suf := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(cookiesPath + suf)
		if err == nil && !info.IsDir() && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	}
	return latest
}

func chromeSourceFingerprint(resolvedProfile, cookiesPath string) string {
	if strings.TrimSpace(cookiesPath) == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(resolvedProfile)
	b.WriteByte('\x00')
	b.WriteString(cookiesPath)
	for _, suf := range []string{"", "-wal", "-shm"} {
		b.WriteByte('|')
		info, err := os.Stat(cookiesPath + suf)
		if err != nil || info.IsDir() {
			b.WriteString("-")
			continue
		}
		fmt.Fprintf(&b, "%d:%d", info.Size(), info.ModTime().UnixNano())
	}
	return b.String()
}

func (r *darwinChromeReader) resolveSource(profile string) (string, string, error) {
	root := strings.TrimSpace(r.dataDir)
	if root == "" {
		var err error
		root, err = defaultChromeDataDir()
		if err != nil {
			return "", "", err
		}
		if root == "" {
			return "", "", os.ErrNotExist
		}
	}
	return resolveChromeCookieSourceInDir(root, profile)
}

func (r *darwinChromeReader) ResolvedProfile(profile string) string {
	resolved, _, err := r.resolveSource(profile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return resolved
}

func (r *darwinChromeReader) CheckAccess(profile string) error {
	_, p, err := r.resolveSource(profile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, cand := range []string{p, p + "-wal"} {
		f, openErr := os.Open(cand)
		if openErr != nil {
			if errors.Is(openErr, os.ErrPermission) {
				return ErrFDARequired
			}
			if errors.Is(openErr, os.ErrNotExist) {
				continue
			}
			return openErr
		}
		// 只读权限探测句柄关闭错误不影响探测结果。
		_ = f.Close()
	}
	return nil
}

func (r *darwinChromeReader) ModifiedAt(profile string) time.Time {
	_, path, err := r.resolveSource(profile)
	if err != nil {
		return time.Time{}
	}
	return chromeSourceModTime(path)
}

func (r *darwinChromeReader) SourceFingerprint(profile string) string {
	resolved, path, err := r.resolveSource(profile)
	if err != nil {
		return ""
	}
	return chromeSourceFingerprint(resolved, path)
}

func (r *darwinChromeReader) ReadCookies(ctx context.Context, profile string) ([]SyncCookie, error) {
	_, srcPath, err := r.resolveSource(profile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	tmpDir, err := os.MkdirTemp("", "plume-chrome-cookies-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		// 临时副本清理失败不影响已完成的只读内存快照。
		_ = os.RemoveAll(tmpDir)
	}()

	dstDB := filepath.Join(tmpDir, "Cookies")
	if err := copyFileReadOnly(srcPath, dstDB); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, ErrFDARequired
		}
		return nil, err
	}
	for _, suf := range []string{"-wal", "-shm"} {
		if cpErr := copyFileReadOnly(srcPath+suf, dstDB+suf); cpErr != nil {
			if errors.Is(cpErr, os.ErrNotExist) {
				continue
			}
			if errors.Is(cpErr, os.ErrPermission) {
				return nil, ErrFDARequired
			}
			return nil, cpErr
		}
	}

	eng, err := sqlitedb.Open(ctx, sqlitedb.Config{
		Path:                        dstDB,
		WALCheckpointThresholdBytes: -1,
		JournalSizeLimitBytes:       -1,
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		// 临时只读副本在退出时即被 RemoveAll，关闭错误可安全忽略。
		_ = eng.Close()
	}()

	rows, hasPartCol, err := queryChromeCookieRows(ctx, eng)
	if err != nil {
		return nil, err
	}

	var key []byte
	var keyErr error
	if rowsNeedDecryption(rows) {
		key, keyErr = r.deriveKey(ctx)
		if keyErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, ErrKeychainUnavailable
		}
	}
	return parseChromeCookieRows(rows, hasPartCol, key, keyErr, time.Now())
}

// queryChromeCookieRows 经 sqlitedb 只读句柄查询，兼容 Chrome v92+（含 v124+/v24）及更早旧表结构。
func queryChromeCookieRows(ctx context.Context, eng *sqlitedb.Engine) ([][]any, bool, error) {
	rows, err := eng.QueryRowsRO(ctx,
		`SELECT host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite,
		        COALESCE(top_frame_site_key, '')
		 FROM cookies`)
	if err == nil {
		return rows.Values, true, nil
	}
	rows, err = eng.QueryRowsRO(ctx,
		`SELECT host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite
		 FROM cookies`)
	if err != nil {
		return nil, false, err
	}
	return rows.Values, false, nil
}

func rowsNeedDecryption(rows [][]any) bool {
	for _, row := range rows {
		if len(row) >= 9 && sqlStr(row[3]) == "" && len(sqlBytes(row[4])) > 0 {
			return true
		}
	}
	return false
}

func parseChromeCookieRows(rows [][]any, hasPartitionCol bool, key []byte, keyErr error, now time.Time) ([]SyncCookie, error) {
	var out []SyncCookie
	for _, row := range rows {
		if len(row) < 9 {
			continue
		}
		host, name, path := sqlStr(row[0]), sqlStr(row[1]), sqlStr(row[2])
		val, encVal := sqlStr(row[3]), sqlBytes(row[4])
		// 因为 Chromium DB v23+ 会将所有未分区 Cookie 的 has_cross_site_ancestor 固定写为 1，
		// 所以是否分区仅由 top_frame_site_key 非空决定（与 CookiePartitionKey::FromStorage 一致）。
		partitioned := hasPartitionCol && len(row) >= 10 && strings.TrimSpace(sqlStr(row[9])) != ""
		if val == "" && len(encVal) > 0 {
			if keyErr != nil || len(key) != chromeKeyLen {
				return nil, ErrKeychainUnavailable
			}
			dec, ok := decryptChromeCookieValue(key, host, encVal)
			if !ok {
				continue
			}
			val = dec
		}
		exp := chromeExpiresToTime(sqlInt64(row[5]))
		if !exp.IsZero() && exp.Before(now) {
			continue
		}
		secure := sqlInt64(row[6]) != 0
		out = append(out, SyncCookie{
			Name: name, Value: val, Domain: host, Path: path, Expires: exp,
			Secure: secure, HTTPOnly: sqlInt64(row[7]) != 0,
			SameSite: chromeSameSite(sqlInt64(row[8]), secure), Partitioned: partitioned,
		})
	}
	return out, nil
}

func sqlStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return ""
	}
}

func sqlBytes(v any) []byte {
	switch x := v.(type) {
	case []byte:
		return x
	case string:
		return []byte(x)
	default:
		return nil
	}
}

func sqlInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case float64:
		return int64(x)
	default:
		return 0
	}
}

func (r *darwinChromeReader) deriveKey(ctx context.Context) ([]byte, error) {
	if ptr := r.cachedKey.Load(); ptr != nil && len(*ptr) == chromeKeyLen {
		return append([]byte(nil), (*ptr)...), nil
	}
	sem := r.ensureKeySem()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if ptr := r.cachedKey.Load(); ptr != nil && len(*ptr) == chromeKeyLen {
		return append([]byte(nil), (*ptr)...), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	loader := r.keyLoader
	if loader == nil {
		loader = readChromeKeychainKey
	}
	derived, err := loader(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrKeychainUnavailable
	}
	if len(derived) != chromeKeyLen {
		return nil, ErrKeychainUnavailable
	}
	stored := append([]byte(nil), derived...)
	r.cachedKey.Store(&stored)
	return append([]byte(nil), derived...), nil
}

func readChromeKeychainKey(ctx context.Context) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "security", "find-generic-password", "-w", "-s", "Chrome Safe Storage", "-a", "Chrome")
	rawSecret, err := cmd.Output()
	if err != nil {
		return nil, ErrKeychainUnavailable
	}
	defer func() {
		for i := range rawSecret {
			rawSecret[i] = 0
		}
	}()
	pass := bytes.TrimSpace(rawSecret)
	if len(pass) == 0 {
		return nil, ErrKeychainUnavailable
	}
	return pbkdf2.Key(pass, []byte(chromeSalt), chromePBKDF2Iterations, chromeKeyLen, sha1.New), nil
}

// decryptChromeCookieValue 解密 macOS Chrome v10 AES-128-CBC Cookie，兼容 v130+ 32 字节域 SHA-256 前缀。
func decryptChromeCookieValue(key []byte, hostKey string, encrypted []byte) (string, bool) {
	if len(encrypted) <= 3 || string(encrypted[:3]) != "v10" {
		return "", false
	}
	ct := encrypted[3:]
	if len(ct) == 0 || len(ct)%aes.BlockSize != 0 {
		return "", false
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", false
	}
	iv := bytes.Repeat([]byte{' '}, aes.BlockSize)
	plain := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ct)
	unpadded, ok := stripPKCS7Padding(plain, aes.BlockSize)
	if !ok {
		return "", false
	}
	if len(unpadded) >= sha256.Size {
		sum := sha256.Sum256([]byte(hostKey))
		if bytes.Equal(unpadded[:sha256.Size], sum[:]) {
			unpadded = unpadded[sha256.Size:]
		}
	}
	return string(unpadded), true
}

func stripPKCS7Padding(data []byte, blockSize int) ([]byte, bool) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, false
	}
	pad := int(data[len(data)-1])
	if pad <= 0 || pad > blockSize || pad > len(data) {
		return nil, false
	}
	for i := len(data) - pad; i < len(data); i++ {
		if int(data[i]) != pad {
			return nil, false
		}
	}
	return data[:len(data)-pad], true
}

func chromeExpiresToTime(micros int64) time.Time {
	if micros <= 0 {
		return time.Time{}
	}
	unixSec := micros/1_000_000 - chromeEpochOffsetSeconds
	if unixSec <= 0 {
		return time.Time{}
	}
	if unixSec > maxCookieExpiryUnixSec {
		unixSec = maxCookieExpiryUnixSec
	}
	return time.Unix(unixSec, 0).UTC()
}

func chromeSameSite(v int64, secure bool) string {
	switch v {
	case 0:
		// 因为 WebKit 与 mygo 拒绝未开启 Secure 的 SameSite=None，所以非安全遗留项回落为默认 Lax。
		if !secure {
			return ""
		}
		return "none"
	case 1:
		return "lax"
	case 2:
		return "strict"
	default:
		return ""
	}
}

func copyFileReadOnly(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		// 只读源文件句柄在拷贝完成后关闭，关闭错误不影响已读数据。
		_ = in.Close()
	}()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
