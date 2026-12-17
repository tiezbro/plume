// crypto.go 实现 AES-256-GCM 加解密与 HKDF-SHA256 插件子密钥派生。
package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
)

var pluginSealedPattern = regexp.MustCompile(`^plume-sealed:v1:[A-Za-z0-9+/]+={0,2}$`)

// Seal 使用主密钥加密供应商凭据，返回 v1:<base64(IV[12] || AuthTag[16] || Ciphertext)>。
func (v *Vault) Seal(plaintext string) (string, error) {
	key, err := v.loadKey(true)
	if err != nil {
		return "", err
	}
	raw, err := sealBytes(key, []byte(plaintext))
	if err != nil {
		return "", err
	}
	return ProviderPrefix + base64.StdEncoding.EncodeToString(raw), nil
}

// Unseal 解密供应商凭据（仅接受 v1: 前缀，绝不兼容明文）。
// 返回值：(明文, 是否成功解封, 致命钥匙读错)。
// 约定：前缀不符、Base64 损坏或认证标签不匹配返回 ("", false, nil)；钥匙文件本身不可读返回 ("", false, err)。
func (v *Vault) Unseal(sealed string) (string, bool, error) {
	if !strings.HasPrefix(sealed, ProviderPrefix) {
		return "", false, nil
	}
	key, err := v.loadKey(false)
	if err != nil {
		return "", false, err
	}
	if key == nil {
		return "", false, nil
	}
	plain, ok := unsealEncoded(key, sealed[len(ProviderPrefix):])
	return plain, ok, nil
}

// PluginVault 为单个插件提供 HKDF 隔离命名空间的密钥加解密能力。
type PluginVault struct {
	vault  *Vault
	plugin string
}

// PluginSecrets 返回绑定到指定插件名的隔离密钥命名空间。
func (v *Vault) PluginSecrets(plugin string) *PluginVault {
	return &PluginVault{vault: v, plugin: plugin}
}

// IsPluginSealed 判断字符串是否为合法的插件密文格式（plume-sealed:v1:<base64>）。
func IsPluginSealed(s string) bool {
	return pluginSealedPattern.MatchString(s)
}

// Seal 使用插件专属 HKDF-SHA256 派生子密钥加密值。
func (p *PluginVault) Seal(plaintext string) (string, error) {
	subKey, err := p.vault.derivePluginKey(p.plugin, true)
	if err != nil {
		return "", err
	}
	raw, err := sealBytes(subKey, []byte(plaintext))
	if err != nil {
		return "", err
	}
	return PluginPrefix + base64.StdEncoding.EncodeToString(raw), nil
}

// Unseal 使用插件专属 HKDF 派生子密钥解密值；无主密钥时返回 ("", false, nil) 且不触发建钥。
func (p *PluginVault) Unseal(sealed string) (string, bool, error) {
	if !IsPluginSealed(sealed) {
		return "", false, nil
	}
	subKey, err := p.vault.derivePluginKey(p.plugin, false)
	if err != nil {
		return "", false, err
	}
	if subKey == nil {
		return "", false, nil
	}
	plain, ok := unsealEncoded(subKey, sealed[len(PluginPrefix):])
	return plain, ok, nil
}

// derivePluginKey 按旧版精确 HKDF 参数派生 32 字节插件子密钥并缓存：
// HKDF-SHA256(ikm=masterKey, salt="", info="plume plugin secrets\x00"+plugin, len=32)。
func (v *Vault) derivePluginKey(plugin string, create bool) ([]byte, error) {
	v.keyMu.Lock()
	if cached, ok := v.pluginKeys[plugin]; ok && len(cached) == KeyBytes {
		out := append([]byte(nil), cached...)
		v.keyMu.Unlock()
		return out, nil
	}
	v.keyMu.Unlock()

	master, epoch, err := v.loadKeyWithEpoch(create)
	if err != nil || master == nil {
		return nil, err
	}
	derived, err := DerivePluginKey(master, plugin)
	if err != nil {
		return nil, err
	}
	v.keyMu.Lock()
	if v.keyEpoch == epoch && bytes.Equal(v.cachedKey, master) {
		v.pluginKeys[plugin] = append([]byte(nil), derived...)
	}
	v.keyMu.Unlock()
	return derived, nil
}

// DerivePluginKey 使用主密钥按标准 HKDF-SHA256 派生指定插件的 32 字节子密钥。
func DerivePluginKey(masterKey []byte, plugin string) ([]byte, error) {
	if len(masterKey) != KeyBytes {
		return nil, fmt.Errorf("%w: got %d bytes", ErrKeyInvalid, len(masterKey))
	}
	return hkdf.Key(sha256.New, masterKey, nil, pluginHKDFInfoPrefix+plugin, KeyBytes)
}

// sealBytes 按 [IV[12] | AuthTag[16] | Ciphertext] 布局执行 AES-256-GCM 加密（无 AAD）。
func sealBytes(key, plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, IVBytes)
	if _, err := rand.Read(iv); err != nil {
		return nil, err
	}
	// Go cipher.AEAD.Seal 输出 [Ciphertext | Tag[16]]，重排为 [IV[12] | Tag[16] | Ciphertext] 以对齐旧版。
	ctAndTag := gcm.Seal(nil, iv, plaintext, nil)
	ctLen := len(ctAndTag) - TagBytes
	out := make([]byte, IVBytes+TagBytes+ctLen)
	copy(out[:IVBytes], iv)
	copy(out[IVBytes:IVBytes+TagBytes], ctAndTag[ctLen:])
	copy(out[IVBytes+TagBytes:], ctAndTag[:ctLen])
	return out, nil
}

// unsealEncoded 从标准 Base64 还原 [IV[12] | AuthTag[16] | Ciphertext] 并重排供 Go AEAD.Open 验签解密。
func unsealEncoded(key []byte, b64 string) (string, bool) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) < IVBytes+TagBytes {
		return "", false
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", false
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", false
	}
	iv := raw[:IVBytes]
	tag := raw[IVBytes : IVBytes+TagBytes]
	ct := raw[IVBytes+TagBytes:]

	combined := make([]byte, len(ct)+TagBytes)
	copy(combined, ct)
	copy(combined[len(ct):], tag)
	plain, err := gcm.Open(nil, iv, combined, nil)
	if err != nil {
		return "", false
	}
	return string(plain), true
}
