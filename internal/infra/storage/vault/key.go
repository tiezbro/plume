// key.go 负责 vault.key 主密钥的惰性加载、并发单飞、坏钥匙 .bad-<ts> 备份与 0600 跨进程硬链接原子发布。
package vault

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"plume/internal/infra/storage/atomicfile"
)

// Vault 管理单个 Plume 数据目录下的主密钥、插件派生密钥缓存与 credentials.json 串行持久化。
type Vault struct {
	dir      string
	keyFile  string
	credFile string
	backend  KeyBackend

	keyMu      sync.Mutex
	keyEpoch   uint64
	cachedKey  []byte
	pluginKeys map[string][]byte

	storeMu sync.Mutex
	nowFn   func() time.Time
}

// Option 配置 Vault 可选行为（如外部密钥后端或测试时钟）。
type Option func(*Vault)

// WithKeyBackend 注入自定义主密钥后端（如系统钥匙串托管）。
func WithKeyBackend(b KeyBackend) Option {
	return func(v *Vault) { v.backend = b }
}

// New 创建绑定到 dataDir 的加密密钥库实例；未显式传入 WithKeyBackend 时自动使用已注册的默认外部凭据后端，主密钥按需惰性创建。
func New(dataDir string, opts ...Option) *Vault {
	v := &Vault{
		dir:        dataDir,
		keyFile:    filepath.Join(dataDir, "vault.key"),
		credFile:   filepath.Join(dataDir, "credentials.json"),
		pluginKeys: map[string][]byte{},
		nowFn:      time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(v)
		}
	}
	if v.backend == nil {
		v.backend = defaultBackendFor(dataDir)
	}
	return v
}

// KeyFile 返回主密钥文件路径。
func (v *Vault) KeyFile() string { return v.keyFile }

// CredentialsFile 返回加密凭据文件路径。
func (v *Vault) CredentialsFile() string { return v.credFile }

// ResetCache 清空进程内主密钥与插件派生密钥缓存（用于测试或轮换后重载）。
func (v *Vault) ResetCache() {
	v.keyMu.Lock()
	v.keyEpoch++
	clear(v.cachedKey)
	v.cachedKey = nil
	for k, dk := range v.pluginKeys {
		clear(dk)
		delete(v.pluginKeys, k)
	}
	v.keyMu.Unlock()
}

// loadKey 获取 32 字节主密钥；create=false 时若密钥尚不存在则返回 (nil, nil) 且不写磁盘。
func (v *Vault) loadKey(create bool) ([]byte, error) {
	key, _, err := v.loadKeyWithEpoch(create)
	return key, err
}

func (v *Vault) loadKeyWithEpoch(create bool) ([]byte, uint64, error) {
	v.keyMu.Lock()
	defer v.keyMu.Unlock()

	if len(v.cachedKey) == KeyBytes {
		return append([]byte(nil), v.cachedKey...), v.keyEpoch, nil
	}
	if v.backend != nil {
		k, err := v.backend.LoadKey(create)
		if err != nil {
			return nil, 0, err
		}
		if k == nil {
			return nil, v.keyEpoch, nil
		}
		if len(k) != KeyBytes {
			return nil, 0, fmt.Errorf("%w: got %d bytes", ErrKeyInvalid, len(k))
		}
		v.cachedKey = append([]byte(nil), k...)
		return append([]byte(nil), v.cachedKey...), v.keyEpoch, nil
	}

	loaded, err := loadFileKey(v.dir, v.keyFile, create, v.nowFn)
	if err != nil || loaded == nil {
		return nil, v.keyEpoch, err
	}
	v.cachedKey = loaded
	return append([]byte(nil), v.cachedKey...), v.keyEpoch, nil
}

func loadFileKey(dir, keyFile string, create bool, nowFn func() time.Time) ([]byte, error) {
	if nowFn == nil {
		nowFn = time.Now
	}
	existing, err := readKeyFile(keyFile)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if len(existing) == KeyBytes {
			return existing, nil
		}
		if !create {
			return nil, fmt.Errorf("%w: got %d bytes", ErrKeyInvalid, len(existing))
		}
		// 仅当读取到损坏长度的密钥文件时，先改名备份再生成新密钥，保留取证副本。
		backup := fmt.Sprintf("%s.bad-%d", keyFile, nowFn().UnixMilli())
		if rerr := atomicfile.RenameWithRetry(keyFile, backup); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: backup corrupted key: %v", ErrKeyUnreadable, rerr)
		}
	}
	if !create {
		return nil, nil
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("%w: mkdir %s: %v", ErrKeyUnreadable, dir, err)
	}
	fresh := make([]byte, KeyBytes)
	if _, err := rand.Read(fresh); err != nil {
		return nil, fmt.Errorf("vault: generate master key: %w", err)
	}
	return publishKeyFile(keyFile, fresh)
}

// readKeyFile 严格区分「不存在 (nil, nil)」与「存在但不可读 (ErrKeyUnreadable)」；
// 遇权限不足/锁占等非 ENOENT 错误必须立刻失败，绝不生成新密钥覆写旧盘。
func readKeyFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %v", ErrKeyUnreadable, err)
	}
	return raw, nil
}

// publishKeyFile 通过「0600 临时文件 + 硬链接原子发布」写入新密钥，彻底杜绝并发启动时的 0 字节竞态；
// 若目标已由并发进程率先发布（ErrExist），回读对方密钥并校验长度；若文件系统不支持硬链接则降级 O_EXCL 独占创建。
func publishKeyFile(keyFile string, fresh []byte) ([]byte, error) {
	var randBuf [4]byte
	_, _ = rand.Read(randBuf[:])
	tmp := fmt.Sprintf("%s.%d.%s.tmp", keyFile, os.Getpid(), hex.EncodeToString(randBuf[:]))

	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("%w: create temp key: %v", ErrKeyUnreadable, err)
	}
	writeOK := false
	defer func() {
		if !writeOK {
			_ = f.Close()
		}
		_ = os.Remove(tmp)
	}()
	if _, err := f.Write(fresh); err != nil {
		return nil, fmt.Errorf("%w: write temp key: %v", ErrKeyUnreadable, err)
	}
	if err := f.Sync(); err != nil {
		return nil, fmt.Errorf("%w: sync temp key: %v", ErrKeyUnreadable, err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("%w: close temp key: %v", ErrKeyUnreadable, err)
	}
	writeOK = true

	if err := os.Link(tmp, keyFile); err == nil {
		return append([]byte(nil), fresh...), nil
	} else if errors.Is(err, os.ErrExist) {
		return readPublishedKey(keyFile)
	}

	// 部分虚拟/网络文件系统不支持硬链接，降级使用 O_CREATE|O_EXCL 独占创建；同样遇 ErrExist 回读已有密钥。
	ef, err := os.OpenFile(keyFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return readPublishedKey(keyFile)
		}
		return nil, fmt.Errorf("%w: publish key fallback: %v", ErrKeyUnreadable, err)
	}
	if _, werr := ef.Write(fresh); werr != nil {
		_ = ef.Close()
		_ = os.Remove(keyFile)
		return nil, fmt.Errorf("%w: write key fallback: %v", ErrKeyUnreadable, werr)
	}
	if serr := ef.Sync(); serr != nil {
		_ = ef.Close()
		_ = os.Remove(keyFile)
		return nil, fmt.Errorf("%w: sync key fallback: %v", ErrKeyUnreadable, serr)
	}
	if cerr := ef.Close(); cerr != nil {
		_ = os.Remove(keyFile)
		return nil, fmt.Errorf("%w: close key fallback: %v", ErrKeyUnreadable, cerr)
	}
	return append([]byte(nil), fresh...), nil
}

func readPublishedKey(keyFile string) ([]byte, error) {
	// Windows 上并发硬链接后对方句柄可能短暂占用，做极短有界退避重读。
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 6
	}
	var lastErr error
	for i := range attempts {
		raw, err := os.ReadFile(keyFile)
		if err == nil {
			if len(raw) != KeyBytes {
				return nil, fmt.Errorf("%w: concurrent key got %d bytes", ErrKeyInvalid, len(raw))
			}
			return raw, nil
		}
		lastErr = err
		if i+1 < attempts {
			time.Sleep(time.Duration(i+1) * 20 * time.Millisecond)
		}
	}
	return nil, fmt.Errorf("%w: read concurrent key: %v", ErrKeyUnreadable, lastErr)
}
