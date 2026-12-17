// secret_backend.go 实现基于外部凭据存储（如 mygo.Secrets 系统钥匙串）的主密钥托管后端与进程级默认注册表。
package vault

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const secretAccountPrefix = "vault-master-key:"

var (
	defaultStoreMu  sync.Mutex
	defaultStore    SecretStore
	defaultBackends map[string]*secretStoreBackend
)

// AccountKey 返回指定数据目录在外部凭据存储中的确定性隔离键名（不含本机明文路径）。
func AccountKey(dataDir string) string {
	clean := filepath.Clean(strings.TrimSpace(dataDir))
	sum := sha256.Sum256([]byte(clean))
	return secretAccountPrefix + hex.EncodeToString(sum[:8])
}

// SetDefaultSecretStore 注册进程级默认外部凭据存储（传 nil 恢复为纯文件后端，供测试隔离使用）。
// 所有未显式传 WithKeyBackend 的 vault.New(dataDir) 均按 dataDir 共享同一个单飞后端实例。
func SetDefaultSecretStore(store SecretStore) {
	defaultStoreMu.Lock()
	defer defaultStoreMu.Unlock()
	defaultStore = store
	defaultBackends = nil
}

func defaultBackendFor(dataDir string) KeyBackend {
	clean := strings.TrimSpace(dataDir)
	if clean == "" {
		return nil
	}
	clean = filepath.Clean(clean)
	defaultStoreMu.Lock()
	defer defaultStoreMu.Unlock()
	if defaultStore == nil {
		return nil
	}
	if defaultBackends == nil {
		defaultBackends = map[string]*secretStoreBackend{}
	}
	if b, ok := defaultBackends[clean]; ok {
		return b
	}
	b := newSecretStoreBackend(defaultStore, clean)
	defaultBackends[clean] = b
	return b
}

// NewSecretStoreBackend 构造绑定指定数据目录的外部凭据存储主密钥后端。
// 当外部存储返回 errors.ErrUnsupported（如无 Secret Service 的极简 Linux）时自动回退至 0600 本地密钥文件；
// 遇权限拒绝、钥匙串锁定或 I/O 故障时直接返回 ErrKeyUnreadable，绝不静默降级或覆盖旧密钥。
func NewSecretStoreBackend(store SecretStore, dataDir string) KeyBackend {
	return newSecretStoreBackend(store, dataDir)
}

type secretStoreBackend struct {
	mu      sync.Mutex
	store   SecretStore
	account string
	dir     string
	keyFile string
	nowFn   func() time.Time
}

func newSecretStoreBackend(store SecretStore, dataDir string) *secretStoreBackend {
	clean := filepath.Clean(strings.TrimSpace(dataDir))
	return &secretStoreBackend{
		store:   store,
		account: AccountKey(clean),
		dir:     clean,
		keyFile: filepath.Join(clean, "vault.key"),
		nowFn:   time.Now,
	}
}

func (b *secretStoreBackend) LoadKey(create bool) ([]byte, error) {
	if b == nil || b.store == nil {
		return nil, fmt.Errorf("%w: secret store not configured", ErrKeyUnreadable)
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	raw, err := b.store.Get(b.account)
	switch {
	case err == nil:
		decoded, derr := decodeSecretKey(raw)
		if derr == nil {
			return decoded, nil
		}
		if !create {
			return nil, fmt.Errorf("%w: secret store entry invalid", ErrKeyInvalid)
		}
		return b.createAndStoreLocked()
	case errors.Is(err, ErrSecretNotFound):
		if !create {
			return nil, nil
		}
		return b.createAndStoreLocked()
	case errors.Is(err, errors.ErrUnsupported):
		// 无系统凭据存储环境（如无 libsecret 的 Linux）受控回退至 0600 本地密钥文件。
		return loadFileKey(b.dir, b.keyFile, create, b.nowFn)
	default:
		return nil, fmt.Errorf("%w: %v", ErrKeyUnreadable, err)
	}
}

func (b *secretStoreBackend) createAndStoreLocked() ([]byte, error) {
	fresh := make([]byte, KeyBytes)
	if _, err := rand.Read(fresh); err != nil {
		return nil, fmt.Errorf("vault: generate master key: %w", err)
	}
	encoded := []byte(hex.EncodeToString(fresh))
	if err := b.store.Set(b.account, encoded); err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			return loadFileKey(b.dir, b.keyFile, true, b.nowFn)
		}
		return nil, fmt.Errorf("%w: store master key: %v", ErrKeyUnreadable, err)
	}
	return fresh, nil
}

func decodeSecretKey(raw []byte) ([]byte, error) {
	trimmed := strings.TrimSpace(string(raw))
	decoded, err := hex.DecodeString(trimmed)
	if err != nil || len(decoded) != KeyBytes {
		return nil, ErrKeyInvalid
	}
	return decoded, nil
}
