//go:build darwin

// chrome_sync_darwin.go 在 macOS 下以零 cgo 方式实现 Chrome Cookies SQLite 只读拷贝解析与 Keychain AES-128-CBC 解密。
// Cookie 明文与 Keychain 口令仅驻留内存并在同步后立即丢弃，严禁写入日志或错误信息。
package browser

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
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"golang.org/x/crypto/pbkdf2"
)

const (
	chromeEpochOffsetSeconds = 11644473600 // 1601-01-01 到 1970-01-01 的秒数差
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
	profiles, _, err := discoverChromeProfilesInDir(root)
	return profiles, err
}

type darwinChromeReader struct {
	dataDir   string
	keyLoader func(context.Context) ([]byte, error)
	keyMu     sync.Mutex
	keyReady  bool
	aesKey    []byte
}

func defaultChromeDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("browser: home directory unavailable")
	}
	return filepath.Join(home, "Library", "Application Support", "Google", "Chrome"), nil
}

// resolveChromeCookieSourceInDir 解析配置目录与 Cookies 路径：
// 空值自动识别 Local State 当前配置；非空优先直查目录，其次按展示名映射；
// 若旧配置保存了 "Default" 且磁盘无 Default 库，自动回退至 Local State 有效活跃配置。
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

// chromeSourceModTime 综合主库与 WAL/SHM 的最新修改时间，避免 WAL 未 checkpoint 时误判文件未变。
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

// chromeSourceFingerprint 结合生效配置目录、路径以及主库/WAL/SHM 大小与修改时间生成去重指纹。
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

// ModifiedAt 综合 Cookies 主文件与 WAL/SHM 的最新修改时间，避免文件未变时反复请求授权。
func (r *darwinChromeReader) ModifiedAt(profile string) time.Time {
	_, path, err := r.resolveSource(profile)
	if err != nil {
		return time.Time{}
	}
	return chromeSourceModTime(path)
}

// SourceFingerprint 结合解析到的配置目录、现代/旧版路径及主库/WAL/SHM 元数据生成去重指纹。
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

	db, err := sqlite.Open(ctx, dstDB, sqlite.OpenOptions{})
	if err != nil {
		return nil, err
	}
	defer func() {
		// 临时只读副本在退出时即被 RemoveAll，关闭错误可安全忽略。
		_ = db.Close()
	}()

	rows, partCols, err := queryChromeCookieRows(ctx, db)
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
			// 用户取消或拒绝钥匙串授权时立即中止本轮，绝不把空结果误认为应清理的成功快照。
			return nil, ErrKeychainUnavailable
		}
	}
	return parseChromeCookieRows(rows, partCols, key, keyErr, time.Now())
}

// queryChromeCookieRows 兼容 Chrome v124+（双分区列）、v114–v123（仅 top_frame_site_key）及更旧表结构。
func queryChromeCookieRows(ctx context.Context, db *sqlite.DB) ([][]any, int, error) {
	rows, err := db.Query(ctx,
		`SELECT host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite,
		        COALESCE(top_frame_site_key, ''), COALESCE(has_cross_site_ancestor, 0)
		 FROM cookies`)
	if err == nil {
		return rows.Values, 2, nil
	}
	rows, err = db.Query(ctx,
		`SELECT host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite,
		        COALESCE(top_frame_site_key, '')
		 FROM cookies`)
	if err == nil {
		return rows.Values, 1, nil
	}
	rows, err = db.Query(ctx,
		`SELECT host_key, name, path, value, encrypted_value, expires_utc, is_secure, is_httponly, samesite
		 FROM cookies`)
	if err != nil {
		return nil, 0, err
	}
	return rows.Values, 0, nil
}

func rowsNeedDecryption(rows [][]any) bool {
	for _, row := range rows {
		if len(row) >= 9 && sqlStr(row[3]) == "" && len(sqlBytes(row[4])) > 0 {
			return true
		}
	}
	return false
}

func parseChromeCookieRows(rows [][]any, partitionCols int, key []byte, keyErr error, now time.Time) ([]SyncCookie, error) {
	var out []SyncCookie
	for _, row := range rows {
		if len(row) < 9 {
			continue
		}
		host, name, path := sqlStr(row[0]), sqlStr(row[1]), sqlStr(row[2])
		val, encVal := sqlStr(row[3]), sqlBytes(row[4])
		partitioned := (partitionCols >= 1 && len(row) >= 10 && strings.TrimSpace(sqlStr(row[9])) != "") ||
			(partitionCols >= 2 && len(row) >= 11 && sqlInt64(row[10]) != 0)
		if val == "" && len(encVal) > 0 {
			// Keychain 解密失败时绝不写入空值 Cookie 覆写已有登录态，立即返回脱敏错误。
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
		out = append(out, SyncCookie{
			Name: name, Value: val, Domain: host, Path: path, Expires: exp,
			Secure: sqlInt64(row[6]) != 0, HTTPOnly: sqlInt64(row[7]) != 0,
			SameSite: chromeSameSite(sqlInt64(row[8])), Partitioned: partitioned,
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
	r.keyMu.Lock()
	if r.keyReady && len(r.aesKey) == chromeKeyLen {
		cp := append([]byte(nil), r.aesKey...)
		r.keyMu.Unlock()
		return cp, nil
	}
	r.keyMu.Unlock()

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
	r.keyMu.Lock()
	r.aesKey = append([]byte(nil), derived...)
	r.keyReady = true
	cp := append([]byte(nil), derived...)
	r.keyMu.Unlock()
	return cp, nil
}

func readChromeKeychainKey(ctx context.Context) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "security", "find-generic-password", "-w", "-s", "Chrome Safe Storage", "-a", "Chrome")
	rawSecret, err := cmd.Output()
	if err != nil {
		return nil, ErrKeychainUnavailable
	}
	defer func() {
		// 清空原始口令缓冲，防止敏感口令残留在堆内存中。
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

// decryptChromeCookieValue 解密 macOS Chrome v10 AES-128-CBC 加密 Cookie，兼容 Chrome v130+ 32 字节域 SHA-256 前缀。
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
	// Chrome v130+ (DB version >= 24) 在明文前附带 SHA-256(host_key) 32 字节域绑定哈希。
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
	return time.Unix(unixSec, 0).UTC()
}

func chromeSameSite(v int64) string {
	switch v {
	case 0:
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
