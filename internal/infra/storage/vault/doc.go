// Package vault 实现 Plume 的本地凭据加密存储（AES-256-GCM + HKDF-SHA256）：
//  1. 支持通过 SecretStore（桌面端接入 mygo.Secrets 系统钥匙串）托管 32 字节主密钥，
//     无系统凭据库时回退至 0600 原子硬链接本地文件（vault.key），遇 I/O 权限错误绝不覆写；
//  2. 采用 [12B IV | 16B AuthTag | Ciphertext] AES-256-GCM 密文布局；
//  3. 供应商密钥（v1:）与插件命名空间 HKDF 派生密钥（plume-sealed:v1:）严格隔离。
package vault
