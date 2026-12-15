// keyring.go 定义 Plume 正式发行版构建期注入的 Ed25519 插件签名公钥表、
// 已知公开测试公钥禁入红线，以及内置/注入吊销表（按 KeyID 与公钥字节双重索引）的硬剔除与受控合并逻辑。
package trust

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// KeyringEntry 是持久化或构建期注入 JSON keyring 中的单条 Ed25519 公钥记录。
// 支持 publicKeyHex（64 字符十六进制）与 publicKey（标准 Base64）两种 32 字节 Ed25519 公钥编码；
// AllowReservedPlume 与 AllowDirectExecution 仅在编译期内置或构建期注入条目中生效，外部 JSON 解析恒强制清除为 false。
type KeyringEntry struct {
	KeyID                string   `json:"keyId"`
	PublicKeyBase64      string   `json:"publicKey,omitempty"`
	PublicKeyHex         string   `json:"publicKeyHex,omitempty"`
	AllowedIDs           []string `json:"allowedIds,omitempty"`
	AllowedPrefixes      []string `json:"allowedPrefixes,omitempty"`
	Revoked              bool     `json:"revoked,omitempty"`
	AllowReservedPlume   bool     `json:"allowReservedPlume,omitempty"`
	AllowDirectExecution bool     `json:"allowDirectExecution,omitempty"`
}

// KeyringFile 表示只读 keyring JSON 清单文件结构。
type KeyringFile struct {
	Version int            `json:"version"`
	Keys    []KeyringEntry `json:"keys"`
}

// releaseKeysJSON 由正式发版 CI 通过
// -ldflags "-X plume/internal/plugin/host/trust.releaseKeysJSON=..." 注入额外或轮换的 Ed25519 公钥 JSON
// （也可用于发版期应急吊销内置公钥）；坏 JSON 一律 fail-closed 返回空表。
var releaseKeysJSON string

// releaseKeyringEntries 内置 Plume 官方插件市场（wJiaaa/plume-plugins）的正式 Ed25519 验签公钥，
// 使本地开发构建与正式发行版开箱即可校验官方市场签名包（严禁写入任何测试向量公钥或私钥）。
var releaseKeyringEntries = []KeyringEntry{
	{
		KeyID:                "plume-official-v2",
		PublicKeyBase64:      "vfH9uw2as+YQH7GmZJGXyV7x8k3/iFO+0sJBfsdJS1w=",
		AllowedPrefixes:      []string{"com.plumeai", "plume"},
		AllowReservedPlume:   true,
		AllowDirectExecution: true,
	},
}

// builtinRevokedKeyIDs 与 builtinRevokedPubKeys 为编译进二进制的不可复活内置吊销黑名单。
var (
	builtinRevokedKeyIDs  = map[string]struct{}{}
	builtinRevokedPubKeys = [][]byte{}
)

// knownForbiddenTestPubKeys 封禁私钥公开的著名测试向量公钥（RFC 8032 §7.1 测试向量、
// 全零种子派生公钥与全零公钥），严禁进入任何生产信任表、构建期注入或外部合并配置。
var knownForbiddenTestPubKeys = [][]byte{
	// RFC 8032 §7.1 Test Vector 1 (private seed 9d61b19d... publicly known)
	{
		0xd7, 0x5a, 0x98, 0x01, 0x82, 0xb1, 0x0a, 0xb7,
		0xd5, 0x4b, 0xfe, 0xd3, 0xc9, 0x64, 0x07, 0x3a,
		0x0e, 0xe1, 0x72, 0xf3, 0xda, 0xa6, 0x23, 0x25,
		0xaf, 0x02, 0x1a, 0x68, 0xf7, 0x07, 0x51, 0x1a,
	},
	// RFC 8032 §7.1 Test Vector 2 (private seed 4ccd089b... publicly known)
	{
		0x3d, 0x40, 0x17, 0xc3, 0xe8, 0x43, 0x89, 0x5a,
		0x92, 0xb7, 0x0a, 0xa7, 0x4d, 0x1b, 0x7e, 0xbc,
		0x9c, 0x98, 0x2c, 0xcf, 0x2e, 0xc4, 0x96, 0x8c,
		0xc0, 0xcd, 0x55, 0xf1, 0x2a, 0xf4, 0x66, 0x0c,
	},
	// RFC 8032 §7.1 Test Vector 3 (private seed c5aa8df4... publicly known)
	{
		0xfc, 0x51, 0xcd, 0x8e, 0x62, 0x18, 0xa1, 0xa3,
		0x8d, 0xa4, 0x7e, 0xd0, 0x02, 0x30, 0xf0, 0x58,
		0x08, 0x16, 0xed, 0x13, 0xba, 0x33, 0x03, 0xac,
		0x5d, 0xeb, 0x91, 0x15, 0x48, 0x90, 0x80, 0x25,
	},
	// All-zero 32-byte seed derived public key (3b6a27bc... publicly known)
	{
		0x3b, 0x6a, 0x27, 0xbc, 0xce, 0xb6, 0xa4, 0x2d,
		0x62, 0xa3, 0xa8, 0xd0, 0x2a, 0x6f, 0x0d, 0x73,
		0x65, 0x32, 0x15, 0x77, 0x1d, 0xe2, 0x43, 0xa6,
		0x3a, 0xc0, 0x48, 0xa1, 0x8b, 0x59, 0xda, 0x29,
	},
	// All-zero 32-byte invalid/degenerate public key
	make([]byte, ed25519.PublicKeySize),
}

// IsKnownInsecureTestKey 报告给定 32 字节 Ed25519 公钥是否属于禁止进入生产环境的公开测试密钥。
func IsKnownInsecureTestKey(pub []byte) bool {
	if len(pub) != ed25519.PublicKeySize {
		return false
	}
	for _, bad := range knownForbiddenTestPubKeys {
		if bytes.Equal(pub, bad) {
			return true
		}
	}
	return false
}

// ReleaseKeys 解析构建期注入的 releaseKeysJSON 与内置条目，返回经过硬过滤的活跃正式 Ed25519 公钥副本：
// 坏 JSON 或非法条目严格 fail-closed 返回 nil；任何命中已知测试公钥或吊销列表的条目在加载期硬剔除。
func ReleaseKeys() []TrustedKey {
	active, _, _ := loadReleaseKeysAndRevocations()
	return active
}

// ReleasePolicy 返回 Plume 正式发行版默认验签策略：
// 使用经硬拦截过滤后的构建期注入官方公钥表（未注入或坏 JSON 时返回空表 fail-closed），AllowUnsignedDev 恒为 false。
func ReleasePolicy() TrustPolicy {
	return TrustPolicy{
		Keys:             ReleaseKeys(),
		AllowUnsignedDev: false,
	}
}

// ParseKeyringJSON 严格解析外部只读 keyring JSON，校验 32 字节 Ed25519 公钥并拒绝公开测试密钥。
func ParseKeyringJSON(raw []byte) ([]TrustedKey, error) {
	var file KeyringFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("parse keyring json: %w", err)
	}
	if file.Version != 1 {
		return nil, fmt.Errorf("unsupported keyring version %d", file.Version)
	}
	return decodeKeyringEntries(file.Keys)
}

// MergeKeyring 将额外受信公钥与内置基线安全合并：
// 1. 内置已存在的 KeyID 绝不允许外部修改其 PublicKey、扩大授权范围或授予 AllowReservedPlume/AllowDirectExecution（仅允许追加吊销 Revoked=true）；
// 2. 内置与构建期注入的已吊销 KeyID 不可被外部复活；
// 3. 任何已被吊销的 32 字节公钥内容均进入公钥级黑名单，禁止换用新 KeyID 复活；
// 4. 拒绝已知公开测试向量公钥，并强制清除所有 extra 条目的 AllowReservedPlume=false 与 AllowDirectExecution=false。
func MergeKeyring(base, extra []TrustedKey) []TrustedKey {
	_, revokedIDs, revokedPubs := loadReleaseKeysAndRevocations()
	byID := make(map[string]TrustedKey, len(base)+len(extra))
	order := make([]string, 0, len(base)+len(extra))

	for _, k := range base {
		if IsKnownInsecureTestKey(k.PublicKey) {
			continue
		}
		cp := cloneTrustedKey(k)
		if _, idRev := revokedIDs[cp.KeyID]; idRev {
			cp.Revoked = true
		}
		if len(cp.PublicKey) == ed25519.PublicKeySize {
			if _, pubRev := revokedPubs[string(cp.PublicKey)]; pubRev {
				cp.Revoked = true
			}
		}
		if cp.Revoked {
			revokedIDs[cp.KeyID] = struct{}{}
			if len(cp.PublicKey) == ed25519.PublicKeySize {
				revokedPubs[string(cp.PublicKey)] = struct{}{}
			}
		}
		if _, exists := byID[cp.KeyID]; !exists {
			order = append(order, cp.KeyID)
		}
		byID[cp.KeyID] = cp
	}
	for _, k := range extra {
		if len(k.PublicKey) != ed25519.PublicKeySize || IsKnownInsecureTestKey(k.PublicKey) {
			continue
		}
		cp := cloneTrustedKey(k)
		// 因为只有编译期内置或构建期注入的官方根密钥才可签发保留命名空间 plume.* 与授权直跑执行，
		// 所以所有外部 extra 密钥一律剥离这两项权限。
		cp.AllowReservedPlume = false
		cp.AllowDirectExecution = false
		if _, idRev := revokedIDs[cp.KeyID]; idRev {
			// 已吊销 KeyID 禁止通过外部配置复活。
			continue
		}
		if _, pubRev := revokedPubs[string(cp.PublicKey)]; pubRev {
			// 同公钥换 KeyID 企图绕过吊销表：一律拦截。
			continue
		}
		if existing, exists := byID[cp.KeyID]; exists {
			// 对内置已存在的 KeyID，绝不允许外部替换公钥或扩大授权范围；仅允许单向收紧为 Revoked=true。
			if !existing.Revoked && cp.Revoked {
				existing.Revoked = true
				byID[cp.KeyID] = existing
				revokedIDs[cp.KeyID] = struct{}{}
				revokedPubs[string(existing.PublicKey)] = struct{}{}
			}
			continue
		}
		order = append(order, cp.KeyID)
		byID[cp.KeyID] = cp
	}
	out := make([]TrustedKey, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func loadReleaseKeysAndRevocations() (active []TrustedKey, revokedIDs map[string]struct{}, revokedPubs map[string]struct{}) {
	revokedIDs = make(map[string]struct{}, len(builtinRevokedKeyIDs))
	for id := range builtinRevokedKeyIDs {
		revokedIDs[id] = struct{}{}
	}
	revokedPubs = make(map[string]struct{}, len(builtinRevokedPubKeys))
	for _, pub := range builtinRevokedPubKeys {
		if len(pub) == ed25519.PublicKeySize {
			revokedPubs[string(pub)] = struct{}{}
		}
	}

	injected, err := parseRawReleaseEntries(releaseKeysJSON)
	if err != nil {
		// 注入 JSON 损坏时严格 fail-closed，绝不部分放行。
		return nil, revokedIDs, revokedPubs
	}
	combined := make([]KeyringEntry, 0, len(releaseKeyringEntries)+len(injected))
	combined = append(combined, releaseKeyringEntries...)
	combined = append(combined, injected...)
	if len(combined) == 0 {
		return nil, revokedIDs, revokedPubs
	}

	// 第一轮：校验全部条目格式完整性并汇总所有吊销 KeyID 与公钥字节，防同批次换名复活。
	decoded := make([]TrustedKey, 0, len(combined))
	for _, e := range combined {
		id := strings.TrimSpace(e.KeyID)
		if id == "" {
			return nil, revokedIDs, revokedPubs
		}
		pub, perr := decodeEntryPublicKey(e)
		if perr != nil {
			return nil, revokedIDs, revokedPubs
		}
		if e.Revoked || isBuiltinRevoked(id, pub) {
			revokedIDs[id] = struct{}{}
			revokedPubs[string(pub)] = struct{}{}
		}
		decoded = append(decoded, TrustedKey{
			KeyID:                id,
			PublicKey:            pub,
			AllowedIDs:           append([]string(nil), e.AllowedIDs...),
			AllowedPrefixes:      append([]string(nil), e.AllowedPrefixes...),
			Revoked:              e.Revoked,
			AllowReservedPlume:   e.AllowReservedPlume,
			AllowDirectExecution: e.AllowDirectExecution,
		})
	}

	// 第二轮：硬剔除已知公开测试向量公钥与所有已吊销密钥，仅放行合法活跃公钥。
	seen := make(map[string]struct{}, len(decoded))
	out := make([]TrustedKey, 0, len(decoded))
	for _, k := range decoded {
		if IsKnownInsecureTestKey(k.PublicKey) {
			continue
		}
		if _, idRev := revokedIDs[k.KeyID]; idRev {
			continue
		}
		if _, pubRev := revokedPubs[string(k.PublicKey)]; pubRev {
			continue
		}
		if _, dup := seen[k.KeyID]; dup {
			continue
		}
		seen[k.KeyID] = struct{}{}
		out = append(out, cloneTrustedKey(k))
	}
	if len(out) == 0 {
		return nil, revokedIDs, revokedPubs
	}
	return out, revokedIDs, revokedPubs
}

func isBuiltinRevoked(keyID string, pub []byte) bool {
	if _, ok := builtinRevokedKeyIDs[keyID]; ok {
		return true
	}
	if len(pub) == ed25519.PublicKeySize {
		for _, rev := range builtinRevokedPubKeys {
			if bytes.Equal(pub, rev) {
				return true
			}
		}
	}
	return false
}

func parseRawReleaseEntries(raw string) ([]KeyringEntry, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	switch trimmed[0] {
	case '[':
		var entries []KeyringEntry
		if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
			return nil, fmt.Errorf("parse release keys array: %w", err)
		}
		return entries, nil
	case '{':
		var file KeyringFile
		if err := json.Unmarshal([]byte(trimmed), &file); err != nil {
			return nil, fmt.Errorf("parse release keyring file: %w", err)
		}
		if file.Version != 1 {
			return nil, fmt.Errorf("unsupported release keyring version %d", file.Version)
		}
		return file.Keys, nil
	default:
		return nil, fmt.Errorf("release keys JSON must be an array or keyring object")
	}
}

func decodeEntryPublicKey(e KeyringEntry) (ed25519.PublicKey, error) {
	b64 := strings.TrimSpace(e.PublicKeyBase64)
	hexStr := strings.TrimSpace(e.PublicKeyHex)
	if b64 == "" && hexStr == "" {
		return nil, fmt.Errorf("missing Ed25519 public key")
	}
	var fromB64, fromHex []byte
	if b64 != "" {
		dec, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(dec) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("invalid base64 Ed25519 public key")
		}
		fromB64 = dec
	}
	if hexStr != "" {
		dec, err := hex.DecodeString(hexStr)
		if err != nil || len(dec) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("invalid hex Ed25519 public key")
		}
		fromHex = dec
	}
	if fromB64 != nil && fromHex != nil && !bytes.Equal(fromB64, fromHex) {
		return nil, fmt.Errorf("mismatched publicKey and publicKeyHex")
	}
	if fromHex != nil {
		return ed25519.PublicKey(fromHex), nil
	}
	return ed25519.PublicKey(fromB64), nil
}

func decodeKeyringEntries(entries []KeyringEntry) ([]TrustedKey, error) {
	out := make([]TrustedKey, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		id := strings.TrimSpace(e.KeyID)
		if id == "" {
			return nil, fmt.Errorf("keyring entry missing keyId")
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("duplicate keyring keyId %q", id)
		}
		seen[id] = struct{}{}
		pub, err := decodeEntryPublicKey(e)
		if err != nil {
			return nil, fmt.Errorf("keyring keyId %q has invalid Ed25519 public key: %w", id, err)
		}
		if IsKnownInsecureTestKey(pub) {
			return nil, fmt.Errorf("keyring keyId %q uses a known insecure public test vector key", id)
		}
		out = append(out, TrustedKey{
			KeyID:           id,
			PublicKey:       pub,
			AllowedIDs:      append([]string(nil), e.AllowedIDs...),
			AllowedPrefixes: append([]string(nil), e.AllowedPrefixes...),
			Revoked:         e.Revoked,
			// 外部只读 keyring 文件严禁授予官方保留命名空间 plume.* 签发权或直跑执行授权。
			AllowReservedPlume:   false,
			AllowDirectExecution: false,
		})
	}
	return out, nil
}

func cloneTrustedKey(k TrustedKey) TrustedKey {
	return TrustedKey{
		KeyID:                k.KeyID,
		PublicKey:            append(ed25519.PublicKey(nil), k.PublicKey...),
		AllowedIDs:           append([]string(nil), k.AllowedIDs...),
		AllowedPrefixes:      append([]string(nil), k.AllowedPrefixes...),
		Revoked:              k.Revoked,
		AllowReservedPlume:   k.AllowReservedPlume,
		AllowDirectExecution: k.AllowDirectExecution,
	}
}
