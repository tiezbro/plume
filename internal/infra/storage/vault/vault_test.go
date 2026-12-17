package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestVaultSealUnsealAndPluginIsolation(t *testing.T) {
	dir := t.TempDir()
	v := New(dir)

	// 1. 惰性创建：未写过密文前不生成 vault.key，Unseal 返回 ok=false 且仍不建钥匙。
	if _, ok, err := v.Unseal("v1:AAAA"); err != nil || ok {
		t.Fatalf("无密钥时 Unseal 应返回 (false, nil)，got ok=%v err=%v", ok, err)
	}
	if _, err := os.Stat(v.KeyFile()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("惰性阶段不应生成 vault.key，err=%v", err)
	}

	// 2. 加密后验证二进制载荷严格为 [12B IV | 16B AuthTag | Ciphertext]（与旧版 Node.js 字节级一致）。
	sealed, err := v.Seal("sk-ant-secret-123")
	if err != nil {
		t.Fatalf("Seal 失败：%v", err)
	}
	if !strings.HasPrefix(sealed, ProviderPrefix) {
		t.Fatalf("供应商密文必须带 v1: 前缀，got=%q", sealed)
	}
	keyBytes, err := os.ReadFile(v.KeyFile())
	if err != nil || len(keyBytes) != KeyBytes {
		t.Fatalf("vault.key 应为 32 字节，len=%d err=%v", len(keyBytes), err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(v.KeyFile()); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("vault.key 权限应为 0600，got=%o err=%v", info.Mode().Perm(), err)
		}
	}

	raw, err := base64.StdEncoding.DecodeString(sealed[len(ProviderPrefix):])
	if err != nil || len(raw) != IVBytes+TagBytes+len("sk-ant-secret-123") {
		t.Fatalf("密文长度不符 [12B IV|16B Tag|CT] 契约，len=%d err=%v", len(raw), err)
	}
	// 独立用 Go 标准库按旧版布局手动解密验证字节排列。
	block, _ := aes.NewCipher(keyBytes)
	gcm, _ := cipher.NewGCM(block)
	iv := raw[:12]
	tag := raw[12:28]
	ct := raw[28:]
	plain, err := gcm.Open(nil, iv, append(append([]byte(nil), ct...), tag...), nil)
	if err != nil || string(plain) != "sk-ant-secret-123" {
		t.Fatalf("按 [IV|Tag|CT] 布局独立验签失败：plain=%q err=%v", plain, err)
	}

	// 3. 验证插件密钥 HKDF-SHA256 跨插件隔离。
	pA := v.PluginSecrets("plume.search")
	pB := v.PluginSecrets("plume.mcp")
	if _, ok, err := pA.Unseal("plume-sealed:v1:AAAA"); err != nil || ok {
		t.Fatalf("坏插件密文应返回 (false, nil)，got ok=%v err=%v", ok, err)
	}
	pSealed, err := pA.Seal("tavily-key-999")
	if err != nil || !IsPluginSealed(pSealed) {
		t.Fatalf("插件加密失败：sealed=%q err=%v", pSealed, err)
	}
	if got, ok, err := pA.Unseal(pSealed); err != nil || !ok || got != "tavily-key-999" {
		t.Fatalf("同插件解密失败：got=%q ok=%v err=%v", got, ok, err)
	}
	if _, ok, err := pB.Unseal(pSealed); err != nil || ok {
		t.Fatalf("不同插件命名空间不应解开其他插件密文：ok=%v err=%v", ok, err)
	}
}

func TestVaultCorruptedKeyBackupAndUnreadableKeyNeverOverwritten(t *testing.T) {
	dir := t.TempDir()
	v := New(dir)
	fixedNow := time.UnixMilli(1700000000123)
	v.nowFn = func() time.Time { return fixedNow }

	// 1. 损坏长度（非 32B）的旧密钥：只读不覆盖，写入时自动改名 .bad-<ts> 备份并建新钥匙。
	if err := os.WriteFile(v.KeyFile(), []byte("corrupt-short-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := v.Unseal("v1:AAAA"); !errors.Is(err, ErrKeyInvalid) || ok {
		t.Fatalf("只读遇坏钥匙应报 ErrKeyInvalid 且不覆盖，got ok=%v err=%v", ok, err)
	}
	if _, err := v.Seal("fresh-secret"); err != nil {
		t.Fatalf("写入时应备份坏钥匙并生成新密钥，err=%v", err)
	}
	backupPath := v.KeyFile() + ".bad-1700000000123"
	backupRaw, err := os.ReadFile(backupPath)
	if err != nil || string(backupRaw) != "corrupt-short-key" {
		t.Fatalf("坏钥匙必须保留在 %s，got=%q err=%v", backupPath, backupRaw, err)
	}

	// 2. 密钥权限不可读（非 ENOENT）：必须报错且绝不生成新密钥覆盖旧盘。
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		origKey, err := os.ReadFile(v.KeyFile())
		if err != nil {
			t.Fatal(err)
		}
		v.ResetCache()
		if err := os.Chmod(v.KeyFile(), 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(v.KeyFile(), 0o600) })

		if _, err := v.Seal("should-fail"); !errors.Is(err, ErrKeyUnreadable) {
			t.Fatalf("权限不可读时必须返回 ErrKeyUnreadable，got=%v", err)
		}
		if err := os.Chmod(v.KeyFile(), 0o600); err != nil {
			t.Fatal(err)
		}
		afterKey, err := os.ReadFile(v.KeyFile())
		if err != nil || !bytes.Equal(origKey, afterKey) {
			t.Fatal("密钥不可读错误后原 vault.key 必须完好无损")
		}
	}
}

func TestVaultStoreNoopSkipPlaintextRejectAndUnreadableTracker(t *testing.T) {
	dir := t.TempDir()
	v := New(dir)

	// 1. 写入两个供应商 key，验证落盘权限 0600 与密文不回显明文。
	if err := v.PutSecrets(map[string]string{
		ProviderSecretID("anthropic"): "sk-ant-1",
		ProviderSecretID("openai"):    "sk-oai-2",
	}, nil); err != nil {
		t.Fatalf("PutSecrets 失败：%v", err)
	}
	rawJSON1, err := os.ReadFile(v.CredentialsFile())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON1), "sk-ant-1") || strings.Contains(string(rawJSON1), "sk-oai-2") {
		t.Fatal("credentials.json 绝不可含明文 API Key")
	}

	// 2. 写入相同明文时不重新加密也不重写文件（字节完全不变）。
	if err := v.PutSecrets(map[string]string{
		ProviderSecretID("anthropic"): "sk-ant-1",
		ProviderSecretID("openai"):    "sk-oai-2",
	}, nil); err != nil {
		t.Fatal(err)
	}
	rawJSON2, err := os.ReadFile(v.CredentialsFile())
	if err != nil || !bytes.Equal(rawJSON1, rawJSON2) {
		t.Fatal("明文未变化时不应重加密或改写 credentials.json")
	}

	// 3. 手工塞入非 v1: 明文条目：Secrets() 必须拒收忽略。
	var doc credentialsFile
	_ = json.Unmarshal(rawJSON2, &doc)
	doc.Secrets["provider:plain"] = "sk-plaintext-leak"
	tampered, _ := json.MarshalIndent(doc, "", "  ")
	_ = os.WriteFile(v.CredentialsFile(), tampered, 0o600)
	gotSecrets, err := v.Secrets()
	if err != nil {
		t.Fatal(err)
	}
	if _, leaked := gotSecrets["provider:plain"]; leaked {
		t.Fatal("credentials.json 中非 v1: 明文条目绝不可被 Secrets() 接受")
	}
	if gotSecrets[ProviderSecretID("anthropic")] != "sk-ant-1" {
		t.Fatalf("有效密文应正常解封，got=%+v", gotSecrets)
	}

	// 4. ProviderKeyTracker：模拟 vault.key 暂不可读后保存设置，不得误删磁盘上原加密密钥。
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		tracker := NewProviderKeyTracker(v)
		v.ResetCache()
		_ = os.Chmod(v.KeyFile(), 0o000)
		_, err := tracker.Hydrate([]string{"anthropic", "openai"})
		if !errors.Is(err, ErrKeyUnreadable) {
			t.Fatalf("Hydrate 在钥匙不可读时应返回 ErrKeyUnreadable，got=%v", err)
		}
		// 恢复钥匙可读后，模拟用户仅更新 openai 但 anthropic 仍为空串保存：anthropic 应因在 unreadable 中被保留！
		_ = os.Chmod(v.KeyFile(), 0o600)
		if err := tracker.Save(map[string]string{
			"anthropic": "",
			"openai":    "sk-oai-updated",
		}); err != nil {
			t.Fatalf("Tracker.Save 失败：%v", err)
		}
		finalSecrets, err := v.Secrets()
		if err != nil {
			t.Fatal(err)
		}
		if finalSecrets[ProviderSecretID("anthropic")] != "sk-ant-1" {
			t.Fatalf("暂不可读的 anthropic 密文必须保留不被误删，got=%+v", finalSecrets)
		}
		if finalSecrets[ProviderSecretID("openai")] != "sk-oai-updated" {
			t.Fatalf("已填写新值的 openai 应更新成功，got=%+v", finalSecrets)
		}
	}
}

func TestVaultConcurrentFirstKeyPublishRaceSafe(t *testing.T) {
	dir := t.TempDir()
	// 多个独立 Vault 实例模拟多进程/多线程并发首次建钥，必须收敛到同一把 32B 密钥且全部互解成功。
	const workers = 12
	var wg sync.WaitGroup
	sealedOut := make([]string, workers)
	errs := make([]error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			v := New(dir)
			sealedOut[idx], errs[idx] = v.Seal("concurrent-secret")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("并发建钥 worker %d 失败：%v", i, err)
		}
	}
	verifier := New(dir)
	for i, s := range sealedOut {
		plain, ok, err := verifier.Unseal(s)
		if err != nil || !ok || plain != "concurrent-secret" {
			t.Fatalf("并发 worker %d 加密的密文无法被统一主密钥解开：plain=%q ok=%v err=%v", i, plain, ok, err)
		}
	}
}

func TestPutSecretsRecoversCorruptedKeyFile(t *testing.T) {
	dir := t.TempDir()
	v := New(dir)
	if err := v.PutSecrets(map[string]string{ProviderSecretID("anthropic"): "sk-old"}, nil); err != nil {
		t.Fatalf("初次写入失败：%v", err)
	}
	// 损坏 vault.key 为非 32 字节。
	if err := os.WriteFile(v.KeyFile(), []byte("corrupted"), 0o600); err != nil {
		t.Fatalf("破坏 vault.key 失败：%v", err)
	}
	v.ResetCache()

	// 用户重填同一个供应商 key 时，PutSecrets 不应被前置 Unseal 阻断，必须触发 .bad-<ms> 备份并重建加密。
	if err := v.PutSecrets(map[string]string{ProviderSecretID("anthropic"): "sk-new"}, nil); err != nil {
		t.Fatalf("坏钥场景重填密文失败：%v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取目录失败：%v", err)
	}
	foundBackup := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "vault.key.bad-") {
			foundBackup = true
			break
		}
	}
	if !foundBackup {
		t.Fatalf("坏钥匙未备份为 vault.key.bad-*")
	}
	got, err := v.Secrets()
	if err != nil || got[ProviderSecretID("anthropic")] != "sk-new" {
		t.Fatalf("重建钥匙后密文读取不符：got=%+v err=%v", got, err)
	}
}

func TestProviderKeyTrackerSaveFailureKeepsUnreadableProtection(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("POSIX chmod 0000 仅在非 Windows 且非 root 环境验证")
	}
	dir := t.TempDir()
	v := New(dir)
	if err := v.PutSecrets(map[string]string{
		ProviderSecretID("anthropic"): "sk-ant-old",
		ProviderSecretID("openai"):    "sk-oai-old",
	}, nil); err != nil {
		t.Fatalf("预置密文失败：%v", err)
	}

	// 令 vault.key 暂不可读。
	if err := os.Chmod(v.KeyFile(), 0o000); err != nil {
		t.Fatalf("chmod 失败：%v", err)
	}
	defer func() { _ = os.Chmod(v.KeyFile(), 0o600) }()
	v.ResetCache()

	tracker := NewProviderKeyTracker(v)
	if _, err := tracker.Hydrate([]string{"anthropic", "openai"}); !errors.Is(err, ErrKeyUnreadable) {
		t.Fatalf("Hydrate 应返回 ErrKeyUnreadable，got=%v", err)
	}
	// 此时提交 openai 新值但因钥匙不可读而失败：绝不可提前清除 openai 的 unreadable 保护。
	if err := tracker.Save(map[string]string{"anthropic": "", "openai": "sk-oai-new"}); !errors.Is(err, ErrKeyUnreadable) {
		t.Fatalf("不可读期间 Save 应失败，got=%v", err)
	}

	// 恢复钥匙可读后，再以空串保存（模拟未重新加载的界面保存其他配置），原有两条密文均须完好无损。
	if err := os.Chmod(v.KeyFile(), 0o600); err != nil {
		t.Fatalf("恢复权限失败：%v", err)
	}
	if err := tracker.Save(map[string]string{"anthropic": "", "openai": ""}); err != nil {
		t.Fatalf("恢复后 Save 失败：%v", err)
	}
	got, err := v.Secrets()
	if err != nil || got[ProviderSecretID("openai")] != "sk-oai-old" || got[ProviderSecretID("anthropic")] != "sk-ant-old" {
		t.Fatalf("Save 失败后不应丢失 unreadable 保护导致误删旧密文：got=%+v err=%v", got, err)
	}
}

func TestReadRawSecretsIgnoresNonStringDirtyEntry(t *testing.T) {
	dir := t.TempDir()
	v := New(dir)
	sealed, err := v.Seal("sk-good")
	if err != nil {
		t.Fatalf("Seal 失败：%v", err)
	}
	dirtyJSON := `{"secrets":{"provider:good":"` + sealed + `","provider:bad":12345,"provider:obj":{"a":1}}}`
	if err := os.WriteFile(v.CredentialsFile(), []byte(dirtyJSON), 0o600); err != nil {
		t.Fatalf("写入脏 credentials.json 失败：%v", err)
	}
	got, err := v.Secrets()
	if err != nil || got["provider:good"] != "sk-good" {
		t.Fatalf("单条非 string 脏字段不应清空其余正常密文：got=%+v err=%v", got, err)
	}
}

func TestDerivePluginKeyAndResetCacheRace(t *testing.T) {
	dir := t.TempDir()
	v := New(dir)
	pv := v.PluginSecrets("demo-plugin")

	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if s, err := pv.Seal("tok"); err == nil {
					_, _, _ = pv.Unseal(s)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 10 {
			v.ResetCache()
		}
	}()
	wg.Wait()

	// 换一把全新主密钥并 ResetCache 后，插件派生子钥必须切换到新主密钥，不可命中陈旧缓存。
	newKey := bytes.Repeat([]byte{0x5A}, KeyBytes)
	if err := os.WriteFile(v.KeyFile(), newKey, 0o600); err != nil {
		t.Fatalf("覆盖新主密钥失败：%v", err)
	}
	v.ResetCache()
	sealedNew, err := pv.Seal("after-rotate")
	if err != nil {
		t.Fatalf("轮换后 Seal 失败：%v", err)
	}
	subKey, err := DerivePluginKey(newKey, "demo-plugin")
	if err != nil {
		t.Fatalf("派生新插件子钥失败：%v", err)
	}
	plain, ok := unsealEncoded(subKey, sealedNew[len(PluginPrefix):])
	if !ok || plain != "after-rotate" {
		t.Fatalf("轮换后插件密文未使用新主密钥派生子钥：plain=%q ok=%v", plain, ok)
	}
}
