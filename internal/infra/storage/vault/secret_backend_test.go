// secret_backend_test.go 验证 SecretStore 主密钥托管后端的惰性建钥、零落盘、并发单飞、错误防护与 ErrUnsupported 回退。
package vault

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
)

type memSecretStore struct {
	mu          sync.Mutex
	items       map[string][]byte
	getErr      error
	setErr      error
	setCalls    int
	failGetOnce error
}

func newMemSecretStore() *memSecretStore {
	return &memSecretStore{items: map[string][]byte{}}
}

func (m *memSecretStore) Get(key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failGetOnce != nil {
		err := m.failGetOnce
		m.failGetOnce = nil
		return nil, err
	}
	if m.getErr != nil {
		return nil, m.getErr
	}
	v, ok := m.items[key]
	if !ok {
		return nil, ErrSecretNotFound
	}
	return append([]byte(nil), v...), nil
}

func (m *memSecretStore) Set(key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setCalls++
	if m.setErr != nil {
		return m.setErr
	}
	m.items[key] = append([]byte(nil), value...)
	return nil
}

func TestSecretStoreBackendLazyNoKeyFileAndSharedSingleFlight(t *testing.T) {
	store := newMemSecretStore()
	SetDefaultSecretStore(store)
	t.Cleanup(func() { SetDefaultSecretStore(nil) })

	dir := t.TempDir()
	v1 := New(dir)

	// 1. 惰性读取：钥匙串尚无主密钥时 Unseal 返回 (false, nil)，不写入钥匙串也不落盘 vault.key。
	if _, ok, err := v1.Unseal("v1:AAAA"); err != nil || ok {
		t.Fatalf("无主密钥时 Unseal 应返回 (false, nil)，got ok=%v err=%v", ok, err)
	}
	if store.setCalls != 0 {
		t.Fatalf("惰性读取不应写入 SecretStore，setCalls=%d", store.setCalls)
	}

	// 2. 多实例并发首次 Seal：共享同一单飞后端，仅向 SecretStore 写一次主密钥且零 vault.key 落盘。
	const workers = 12
	var wg sync.WaitGroup
	sealed := make([]string, workers)
	errs := make([]error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			v := New(dir)
			sealed[idx], errs[idx] = v.Seal("secret-from-keychain")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("并发 worker %d 加密失败：%v", i, err)
		}
	}
	if store.setCalls != 1 {
		t.Fatalf("同进程并发首次建钥应严格单飞只写 1 次 SecretStore，实际 setCalls=%d", store.setCalls)
	}
	if _, err := os.Stat(v1.KeyFile()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("SecretStore 托管时不应落盘 vault.key，err=%v", err)
	}

	// 3. 新建独立 Vault 实例（模拟重启后重新加载）应能解开全部并发密文及插件派生密文。
	v2 := New(dir)
	for i, s := range sealed {
		plain, ok, err := v2.Unseal(s)
		if err != nil || !ok || plain != "secret-from-keychain" {
			t.Fatalf("重启实例解封 worker %d 密文失败：plain=%q ok=%v err=%v", i, plain, ok, err)
		}
	}
	pSealed, err := v1.PluginSecrets("plume.ssh").Seal("ssh-passphrase")
	if err != nil {
		t.Fatalf("插件加密失败：%v", err)
	}
	if plain, ok, err := v2.PluginSecrets("plume.ssh").Unseal(pSealed); err != nil || !ok || plain != "ssh-passphrase" {
		t.Fatalf("重启实例解封插件密文失败：plain=%q ok=%v err=%v", plain, ok, err)
	}

	// 4. 校验账号键不含明文本机目录路径且不同目录隔离。
	acct := AccountKey(dir)
	if strings.Contains(acct, dir) {
		t.Fatalf("AccountKey 不应暴露明文本机路径：%q", acct)
	}
	if acct == AccountKey(t.TempDir()) {
		t.Fatal("不同数据目录应映射到不同的 AccountKey")
	}
}

func TestSecretStoreBackendErrorsAndUnsupportedFallback(t *testing.T) {
	t.Run("钥匙串真实错误报 ErrKeyUnreadable 且绝不回退写盘", func(t *testing.T) {
		store := newMemSecretStore()
		store.getErr = errors.New("keychain locked")
		dir := t.TempDir()
		v := New(dir, WithKeyBackend(NewSecretStoreBackend(store, dir)))

		if _, err := v.Seal("must-fail"); !errors.Is(err, ErrKeyUnreadable) {
			t.Fatalf("钥匙串锁定时应返回 ErrKeyUnreadable，got=%v", err)
		}
		if _, err := os.Stat(v.KeyFile()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("钥匙串报错绝不可静默回退写入 vault.key，err=%v", err)
		}
	})

	t.Run("钥匙串条目损坏时只读报 ErrKeyInvalid 写入自动重建", func(t *testing.T) {
		store := newMemSecretStore()
		dir := t.TempDir()
		store.items[AccountKey(dir)] = []byte("not-valid-hex")
		v := New(dir, WithKeyBackend(NewSecretStoreBackend(store, dir)))

		if _, ok, err := v.Unseal("v1:AAAA"); !errors.Is(err, ErrKeyInvalid) || ok {
			t.Fatalf("只读遇坏条目应返回 ErrKeyInvalid，got ok=%v err=%v", ok, err)
		}
		sealed, err := v.Seal("recovered")
		if err != nil {
			t.Fatalf("写入时应重建有效主密钥，err=%v", err)
		}
		v.ResetCache()
		if plain, ok, err := v.Unseal(sealed); err != nil || !ok || plain != "recovered" {
			t.Fatalf("重建后应能正常解封：plain=%q ok=%v err=%v", plain, ok, err)
		}
	})

	t.Run("无系统凭据库 ErrUnsupported 受控回退至本地文件", func(t *testing.T) {
		store := newMemSecretStore()
		store.getErr = errors.ErrUnsupported
		dir := t.TempDir()
		v := New(dir, WithKeyBackend(NewSecretStoreBackend(store, dir)))

		sealed, err := v.Seal("linux-headless")
		if err != nil {
			t.Fatalf("ErrUnsupported 应平滑回退本地文件，err=%v", err)
		}
		if _, err := os.Stat(v.KeyFile()); err != nil {
			t.Fatalf("ErrUnsupported 回退后应落盘 vault.key，err=%v", err)
		}
		v.ResetCache()
		if plain, ok, err := v.Unseal(sealed); err != nil || !ok || plain != "linux-headless" {
			t.Fatalf("回退文件后应能正常解封：plain=%q ok=%v err=%v", plain, ok, err)
		}
	})
}
