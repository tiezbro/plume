// types.go 定义 Vault 密钥/密文格式常量、不可读/损坏哨兵错误与可选主密钥托管后端接口。
package vault

import "errors"

const (
	// KeyBytes 是主密钥与 HKDF 派生子密钥的固定字节长度（256-bit）。
	KeyBytes = 32
	// IVBytes 是 AES-GCM 随机 nonce 长度（96-bit）。
	IVBytes = 12
	// TagBytes 是 AES-GCM 认证标签长度（128-bit）。
	TagBytes = 16

	// ProviderPrefix 是供应商凭据密文前缀（v1:<base64>）。
	ProviderPrefix = "v1:"
	// PluginPrefix 是插件密钥密文前缀（plume-sealed:v1:<base64>）。
	PluginPrefix = "plume-sealed:v1:"

	// pluginHKDFInfoPrefix 与旧版 Electron 严格一致（ASCII + 0x00 + pluginName）。
	pluginHKDFInfoPrefix = "plume plugin secrets\x00"
)

var (
	// ErrKeyUnreadable 表示主密钥因权限、锁占、钥匙串异常或 I/O 故障无法读取（绝不可新建密钥覆盖）。
	ErrKeyUnreadable = errors.New("vault: key file unreadable")
	// ErrKeyInvalid 表示主密钥已存在但字节长度不等于 KeyBytes。
	ErrKeyInvalid = errors.New("vault: key file invalid length")
	// ErrStoreUnreadable 表示 credentials.json 因非 ENOENT 的 I/O 错误无法读取。
	ErrStoreUnreadable = errors.New("vault: credentials store unreadable")
	// ErrSecretNotFound 表示外部凭据存储（如系统钥匙串）中尚未写入目标主密钥。
	ErrSecretNotFound = errors.New("vault: secret not found")
)

// SecretStore 抽象系统凭据存储（如 mygo.Secrets），保持 L0 vault 零桌面库依赖。
type SecretStore interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
}

// KeyBackend 抽象主密钥托管后端（默认在配置 SecretStore 时走系统钥匙串，否则使用 <dataDir>/vault.key 0600 文件）。
type KeyBackend interface {
	LoadKey(create bool) ([]byte, error)
}
