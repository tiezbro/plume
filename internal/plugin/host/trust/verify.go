// Plume v2 插件清单 Ed25519 签名验证、来源分流双轨信任核验与严格签名解析。
package trust

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// MaxSignatureBytes 是 manifest.sig 的最大字节数（1 KiB）。
	MaxSignatureBytes = pluginapi.MaxSigBytes
	// SignatureDomainPrefix 是 v2 清单 Ed25519 签名域分离前缀（含末尾 NUL 字节）。
	SignatureDomainPrefix = pluginapi.ManifestSignatureDomainV2
	// DevAllowUnsignedEnv 仅在 plumeplugindev 构建标签下生效的开发未签环境变量名。
	DevAllowUnsignedEnv = "PLUME_ALLOW_UNSIGNED_PLUGINS"

	directExecutionUntrustedMsg = "direct execution requires official signature or explicit local trust"

	// minEnginePluginAPIMinor 是宿主启用统一审批契约并移除 procstdio.ProtectedDirs 后，
	// 外部引擎插件所需的最低协议次版本（2.3）。
	minEnginePluginAPIMinor uint16 = 3
)

// SignatureFile 对应磁盘上的 manifest.sig 结构。
type SignatureFile struct {
	Alg   string `json:"alg"`
	KeyID string `json:"keyId"`
	Sig   string `json:"sig"`
}

// TrustedKey 描述宿主独立受信公钥表中的单条发布方密钥与授权边界。
// AllowReservedPlume 与 AllowDirectExecution 仅由编译期内置或构建期注入的官方密钥持有，
// 分别用于授权市场包合法占用保留命名空间 plume.* 与授权可信插件以直跑模式运行。
type TrustedKey struct {
	KeyID                string
	PublicKey            ed25519.PublicKey
	AllowedIDs           []string
	AllowedPrefixes      []string
	Revoked              bool
	AllowReservedPlume   bool
	AllowDirectExecution bool
}

func (k TrustedKey) allowsPluginID(id string) bool {
	for _, exact := range k.AllowedIDs {
		if exact != "" && exact == id {
			return true
		}
	}
	for _, prefix := range k.AllowedPrefixes {
		if prefix == "" {
			continue
		}
		if strings.HasSuffix(prefix, ".") {
			if strings.HasPrefix(id, prefix) {
				return true
			}
			continue
		}
		// 未带尾点的前缀必须按命名空间段精确边界匹配，防止 com.acme 越权匹配 com.acmeevil.plugin。
		if id == prefix || strings.HasPrefix(id, prefix+".") {
			return true
		}
	}
	return false
}

// TrustPolicy 描述宿主验签与本地指纹信任策略。空 Keys 在常规市场分发轨道下一律拒绝。
type TrustPolicy struct {
	Keys             []TrustedKey
	AllowUnsignedDev bool
	LocalTrust       *LocalTrustStore
}

// VerifiedManifest 是通过 v2 清单解析、签名或本地指纹信任校验及资产完整性核验的结果。
type VerifiedManifest struct {
	Manifest                pluginapi.Manifest
	ManifestSHA256          string
	KeyID                   string
	Unsigned                bool
	LocalTrusted            bool
	LocalDevMode            bool
	ReservedPlumeAuthorized bool
	Execution               pluginapi.ExecutionMode
	TrustSource             TrustSource
	DirectAuthorized        bool
	UIAssetsDigest          string
	ArtifactSHA256          string
}

// Verifier 使用标准库 Ed25519、SHA-256 与本地指纹表校验 v2 插件来源与完整性。
type Verifier struct{}

// NewVerifier 创建无状态的 v2 插件验签器。
func NewVerifier() Verifier { return Verifier{} }

// Verify 按 v2 冻结规格校验 rawManifest 与 signature。
// 仅接受 manifestVersion == 2 与 v2 签名域；signature 为 nil 表示签名文件缺失，
// 非 nil（含空字节切片）按存在签名处理，坏签在任何模式下均绝不放行。
// 保留命名空间 plume.* 仅在存在有效 Ed25519 签名且签名密钥持有 AllowReservedPlume 与匹配前缀时放行并置 ReservedPlumeAuthorized=true。
func (v Verifier) Verify(rawManifest []byte, signature []byte, policy TrustPolicy) (VerifiedManifest, error) {
	return v.verifySignedWithReservedPolicy(rawManifest, signature, policy, true)
}

func (Verifier) verifySignedWithReservedPolicy(rawManifest []byte, signature []byte, policy TrustPolicy, allowReservedPlume bool) (VerifiedManifest, error) {
	var (
		manifest        pluginapi.Manifest
		isReservedPlume bool
		err             error
	)
	if allowReservedPlume {
		manifest, isReservedPlume, err = parseV2ManifestAllowReservedPlume(rawManifest)
	} else {
		manifest, err = parseV2Manifest(rawManifest)
	}
	if err != nil {
		return VerifiedManifest{}, err
	}
	manifestSHA := sha256HexBytes(rawManifest)
	execMode := manifest.EffectiveExecution()

	if signature == nil {
		if isReservedPlume {
			// 因为保留命名空间 plume.* 绝不允许未签名（含 plumeplugindev 开发未签）放行，所以直接返回 CodeInvalidManifest。
			return VerifiedManifest{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, "external plugin must not claim reserved plume.* namespace")
		}
		if execMode == pluginapi.ExecutionDirect {
			// 因为直跑模式绝不允许靠未签名开发开关或市场未签名放行，也不静默降级为沙箱，所以直接拒绝。
			return VerifiedManifest{}, pluginapi.NewError(pluginapi.CodeUntrusted, directExecutionUntrustedMsg)
		}
		if isDevUnsignedAllowed(policy) {
			if err := checkEnginePluginMinAPI(manifest); err != nil {
				return VerifiedManifest{}, err
			}
			return VerifiedManifest{
				Manifest:       manifest,
				ManifestSHA256: manifestSHA,
				Unsigned:       true,
				Execution:      execMode,
				TrustSource:    TrustSourceSandboxDefault,
			}, nil
		}
		return VerifiedManifest{}, pluginapi.NewError(pluginapi.CodeUntrusted, "missing manifest.sig")
	}

	matched, err := verifyManifestSignature(rawManifest, signature, manifest.ID, policy)
	if err != nil {
		return VerifiedManifest{}, err
	}
	reservedAuthorized := false
	if isReservedPlume {
		// 因为必须先经 Ed25519 验签确保第三方密钥的坏签仍返 CodeUntrusted，所以仅在验签通过后再核验 AllowReservedPlume。
		if !matched.AllowReservedPlume {
			return VerifiedManifest{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, "external plugin must not claim reserved plume.* namespace")
		}
		reservedAuthorized = true
	}
	trustSource := TrustSourceSandboxDefault
	directAuthorized := false
	if execMode == pluginapi.ExecutionDirect {
		// 因为带签名直跑仅向持有 AllowDirectExecution 的官方根密钥开放，且绝不静默降级为沙箱运行，所以缺权直接拒绝。
		if !matched.AllowDirectExecution {
			return VerifiedManifest{}, pluginapi.NewError(pluginapi.CodeUntrusted, directExecutionUntrustedMsg)
		}
		trustSource = TrustSourceOfficialKey
		directAuthorized = true
	}
	if err := checkEnginePluginMinAPI(manifest); err != nil {
		return VerifiedManifest{}, err
	}
	return VerifiedManifest{
		Manifest:                manifest,
		ManifestSHA256:          manifestSHA,
		KeyID:                   matched.KeyID,
		Unsigned:                false,
		ReservedPlumeAuthorized: reservedAuthorized,
		Execution:               execMode,
		TrustSource:             trustSource,
		DirectAuthorized:        directAuthorized,
	}, nil
}

// VerifyForOrigin 按插件来源分流执行 v2 清单解析、当前平台目标产物与 UI 资产核验及双轨信任校验。
// OriginMarket 强制 Ed25519 签名（沙箱模式仅开发标签+环境变量允许缺失签名，直跑模式强制官方 AllowDirectExecution 签名，坏签永不放行）；
// OriginLocal 与 OriginEnvPath 带签名走 Keyring（坏签永不放行；直跑模式须官方 AllowDirectExecution）；
// 无签名沙箱模式保持 OriginLocal 免审批与 OriginEnvPath 核验 policy.LocalTrust；
// 无签名直跑模式（含 OriginLocal 与 OriginEnvPath）强制命中 policy.LocalTrust 且 AllowDirect && !DevMode，否则挂起待用户审阅。
func (v Verifier) VerifyForOrigin(origin PluginOrigin, dirPath string, rawManifest, signature []byte, policy TrustPolicy) (VerifiedManifest, error) {
	return v.verifyForOriginWithTarget(origin, dirPath, rawManifest, signature, policy, CurrentPlatform())
}

// VerifyForOrigin 是使用默认无状态 Verifier 的包级来源分流校验入口。
func VerifyForOrigin(origin PluginOrigin, dirPath string, rawManifest, signature []byte, policy TrustPolicy) (VerifiedManifest, error) {
	return NewVerifier().VerifyForOrigin(origin, dirPath, rawManifest, signature, policy)
}

func (v Verifier) verifyForOriginWithTarget(origin PluginOrigin, dirPath string, rawManifest, signature []byte, policy TrustPolicy, target string) (VerifiedManifest, error) {
	switch origin {
	case OriginMarket, "":
		verified, err := v.Verify(rawManifest, signature, policy)
		if err != nil {
			return VerifiedManifest{}, err
		}
		return verifyDiskAssetsInto(dirPath, verified, target)

	case OriginLocal, OriginEnvPath:
		if signature != nil {
			// 本地/开发插件一旦提供 manifest.sig，必须通过严格 Ed25519 验签，绝不因坏签回退至免签放行；
			// 同时 OriginLocal/OriginEnvPath 严禁占用保留命名空间 plume.*（不启用市场保留域解析回退）。
			verified, err := v.verifySignedWithReservedPolicy(rawManifest, signature, policy, false)
			if err != nil {
				return VerifiedManifest{}, err
			}
			return verifyDiskAssetsInto(dirPath, verified, target)
		}

		manifest, err := parseV2Manifest(rawManifest)
		if err != nil {
			return VerifiedManifest{}, err
		}
		if err := checkEnginePluginMinAPI(manifest); err != nil {
			return VerifiedManifest{}, err
		}
		execMode := manifest.EffectiveExecution()
		partial := VerifiedManifest{
			Manifest:       manifest,
			ManifestSHA256: sha256HexBytes(rawManifest),
			Unsigned:       true,
			Execution:      execMode,
		}
		if execMode == pluginapi.ExecutionSandbox {
			partial.TrustSource = TrustSourceSandboxDefault
		}
		partial, err = verifyDiskAssetsInto(dirPath, partial, target)
		if err != nil {
			return VerifiedManifest{}, err
		}
		if origin == OriginLocal && execMode == pluginapi.ExecutionSandbox {
			// <DataDir>/local-plugins 目录下的无签名沙箱本地插件通过完整性核验后直接信任并允许热更新。
			partial.LocalTrusted = true
			partial.LocalDevMode = true
			return partial, nil
		}
		if policy.LocalTrust == nil {
			return partial, pluginapi.NewError(pluginapi.CodeUntrusted, LocalTrustReasonRequired)
		}
		rec, err := policy.LocalTrust.Verify(manifest.ID, dirPath, partial.ManifestSHA256, partial.ArtifactSHA256, partial.UIAssetsDigest)
		if err != nil {
			return partial, err
		}
		if execMode == pluginapi.ExecutionDirect {
			// 因为无签名本地直跑必须具备显式 AllowDirect 且非 DevMode 的完整指纹授权，所以仅有沙箱授权记录时须挂起待用户审阅。
			if !rec.AllowDirect || rec.DevMode {
				return partial, pluginapi.NewError(pluginapi.CodeUntrusted, LocalTrustReasonRequired)
			}
			partial.LocalTrusted = true
			partial.LocalDevMode = false
			partial.TrustSource = TrustSourceLocalFingerprint
			partial.DirectAuthorized = true
			return partial, nil
		}
		partial.LocalTrusted = true
		partial.LocalDevMode = rec.DevMode
		partial.TrustSource = TrustSourceSandboxDefault
		return partial, nil

	default:
		return VerifiedManifest{}, pluginapi.NewError(pluginapi.CodeUntrusted, fmt.Sprintf("unsupported plugin origin %q", origin))
	}
}

func verifyDiskAssetsInto(dirPath string, verified VerifiedManifest, target string) (VerifiedManifest, error) {
	_, artifactSHA, err := verifyArtifactFileForTarget(dirPath, verified.Manifest, target)
	if err != nil {
		return VerifiedManifest{}, err
	}
	uiDigest, err := VerifyUIAssets(dirPath, verified.Manifest.UIAssets)
	if err != nil {
		return VerifiedManifest{}, err
	}
	verified.ArtifactSHA256 = artifactSHA
	verified.UIAssetsDigest = uiDigest
	return verified, nil
}

func parseV2Manifest(rawManifest []byte) (pluginapi.Manifest, error) {
	manifest, err := pluginapi.ParseManifest(rawManifest)
	if err != nil {
		return pluginapi.Manifest{}, err
	}
	if manifest.ManifestVersion != pluginapi.ManifestVersion {
		return pluginapi.Manifest{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, "manifestVersion must be 2")
	}
	return manifest, nil
}

func checkEnginePluginMinAPI(m pluginapi.Manifest) error {
	if len(m.Engines) > 0 && m.API.MaxMinor < minEnginePluginAPIMinor {
		// 因为旧 < 2.3 外部引擎插件依赖已移除的 procstdio.ProtectedDirs 与旧审批契约，
		// 绝不可静默跑在新审批宿主上，所以显式返回 CodeIncompatible 要求升级插件。
		return pluginapi.NewError(
			pluginapi.CodeIncompatible,
			fmt.Sprintf("external engine plugin %q requires API >= 2.%d for unified approval contract (manifest maxMinor=%d)", m.ID, minEnginePluginAPIMinor, m.API.MaxMinor),
		)
	}
	return nil
}

func parseV2ManifestAllowReservedPlume(rawManifest []byte) (pluginapi.Manifest, bool, error) {
	manifest, err := pluginapi.ParseManifest(rawManifest)
	if err == nil {
		if manifest.ManifestVersion != pluginapi.ManifestVersion {
			return pluginapi.Manifest{}, false, pluginapi.NewError(pluginapi.CodeInvalidManifest, "manifestVersion must be 2")
		}
		return manifest, false, nil
	}
	if !isReservedPlumeNamespaceErr(err) {
		return pluginapi.Manifest{}, false, err
	}
	// 因为 pluginapi.ParseManifest 在进入 Header 保留命名空间拦截前已完成 strictjson 解析与全部结构解码，
	// 所以仅在保留命名空间拒绝分支下提取顶层 JSON、临时改写 id 为非保留占位域复用全部 v2.2 校验，再恢复原 ID。
	rewritten, origID, rerr := rewriteReservedPlumeManifestID(rawManifest)
	if rerr != nil {
		return pluginapi.Manifest{}, false, err
	}
	manifest, verr := pluginapi.ParseManifest(rewritten)
	if verr != nil {
		return pluginapi.Manifest{}, false, verr
	}
	if manifest.ManifestVersion != pluginapi.ManifestVersion {
		return pluginapi.Manifest{}, false, pluginapi.NewError(pluginapi.CodeInvalidManifest, "manifestVersion must be 2")
	}
	manifest.ID = origID
	return manifest, true, nil
}

func isReservedPlumeNamespaceErr(err error) bool {
	var perr *pluginapi.Error
	return errors.As(err, &perr) &&
		perr.Code == pluginapi.CodeInvalidManifest &&
		strings.Contains(perr.Message, "reserved plume.* namespace")
}

func rewriteReservedPlumeManifestID(rawManifest []byte) ([]byte, string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(rawManifest, &top); err != nil {
		return nil, "", err
	}
	rawID, ok := top["id"]
	if !ok {
		return nil, "", errors.New("manifest missing id")
	}
	var origID string
	if err := json.Unmarshal(rawID, &origID); err != nil {
		return nil, "", err
	}
	if !pluginapi.IsBuiltinNamespace(origID) || !strings.HasPrefix(origID, "plume.") {
		return nil, "", errors.New("manifest id is not in reserved plume.* namespace")
	}
	aliasID := "b." + strings.TrimPrefix(origID, "plume.")
	encodedAlias, err := json.Marshal(aliasID)
	if err != nil {
		return nil, "", err
	}
	top["id"] = encodedAlias
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(top); err != nil {
		return nil, "", err
	}
	return bytes.TrimSpace(buf.Bytes()), origID, nil
}

func verifyManifestSignature(rawManifest, signature []byte, pluginID string, policy TrustPolicy) (TrustedKey, error) {
	sigFile, sigBytes, err := decodeAndCheckSignature(signature)
	if err != nil {
		return TrustedKey{}, err
	}
	if len(policy.Keys) == 0 {
		return TrustedKey{}, pluginapi.NewError(pluginapi.CodeUntrusted, "trusted keyring is empty")
	}
	var matched *TrustedKey
	for i := range policy.Keys {
		if policy.Keys[i].KeyID == sigFile.KeyID {
			matched = &policy.Keys[i]
			break
		}
	}
	if matched == nil {
		return TrustedKey{}, pluginapi.NewError(pluginapi.CodeUntrusted, "unknown signing keyId")
	}
	if matched.Revoked {
		return TrustedKey{}, pluginapi.NewError(pluginapi.CodeUntrusted, "signing key is revoked")
	}
	if len(matched.PublicKey) != ed25519.PublicKeySize || IsKnownInsecureTestKey(matched.PublicKey) {
		return TrustedKey{}, pluginapi.NewError(pluginapi.CodeUntrusted, "invalid trusted public key")
	}
	if !matched.allowsPluginID(pluginID) {
		return TrustedKey{}, pluginapi.NewError(pluginapi.CodeUntrusted, "signing key is not authorized for plugin id")
	}

	msg := make([]byte, len(SignatureDomainPrefix)+len(rawManifest))
	copy(msg, SignatureDomainPrefix)
	copy(msg[len(SignatureDomainPrefix):], rawManifest)
	if !ed25519.Verify(matched.PublicKey, msg, sigBytes) {
		return TrustedKey{}, pluginapi.NewError(pluginapi.CodeUntrusted, "Ed25519 signature verification failed")
	}
	return *matched, nil
}

func decodeAndCheckSignature(raw []byte) (SignatureFile, []byte, error) {
	if len(raw) == 0 || len(raw) > MaxSignatureBytes {
		return SignatureFile{}, nil, pluginapi.NewError(pluginapi.CodeUntrusted, "manifest.sig size invalid")
	}
	sf, err := parseStrictSignatureFile(raw)
	if err != nil {
		return SignatureFile{}, nil, pluginapi.NewError(pluginapi.CodeUntrusted, err.Error())
	}
	if sf.Alg != "Ed25519" {
		return SignatureFile{}, nil, pluginapi.NewError(pluginapi.CodeUntrusted, "unsupported signature algorithm")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(sf.Sig)
	if err != nil || len(sigBytes) != ed25519.SignatureSize || base64.StdEncoding.EncodeToString(sigBytes) != sf.Sig {
		return SignatureFile{}, nil, pluginapi.NewError(pluginapi.CodeUntrusted, "invalid Ed25519 signature encoding")
	}
	return sf, sigBytes, nil
}

// SignManifest 用指定 Ed25519 私钥按 v2 签名域为精确原始清单字节生成合规的 manifest.sig JSON。
func SignManifest(rawManifest []byte, keyID string, priv ed25519.PrivateKey) ([]byte, error) {
	if keyID == "" || len(priv) != ed25519.PrivateKeySize {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid keyID or private key")
	}
	msg := make([]byte, len(SignatureDomainPrefix)+len(rawManifest))
	copy(msg, SignatureDomainPrefix)
	copy(msg[len(SignatureDomainPrefix):], rawManifest)
	sig := ed25519.Sign(priv, msg)
	return json.Marshal(SignatureFile{
		Alg:   "Ed25519",
		KeyID: keyID,
		Sig:   base64.StdEncoding.EncodeToString(sig),
	})
}

func isDevUnsignedAllowed(policy TrustPolicy) bool {
	return devUnsignedBuildEnabled && policy.AllowUnsignedDev && os.Getenv(DevAllowUnsignedEnv) == "1"
}

// IsPolicyTrustingManifest 检查已暂存的旧沙箱映像签名身份在当前策略下是否仍然受信且未被撤销。
// 对保留命名空间 plume.* 强制要求非未签且匹配密钥仍持有 AllowReservedPlume。
func IsPolicyTrustingManifest(policy TrustPolicy, keyID, pluginID string, unsigned bool) bool {
	return isPolicyTrustingManifest(policy, keyID, pluginID, unsigned, pluginapi.ExecutionSandbox)
}

// IsPolicyTrustingDirectManifest 检查已暂存的直跑映像签名身份在当前策略下是否仍然受信、未被吊销，
// 且匹配密钥仍持有 AllowDirectExecution（直跑映像绝不接受未签名放行；保留命名空间 plume.* 同时校验 AllowReservedPlume）。
func IsPolicyTrustingDirectManifest(policy TrustPolicy, keyID, pluginID string, unsigned bool) bool {
	return isPolicyTrustingManifest(policy, keyID, pluginID, unsigned, pluginapi.ExecutionDirect)
}

func isPolicyTrustingManifest(policy TrustPolicy, keyID, pluginID string, unsigned bool, execution pluginapi.ExecutionMode) bool {
	if execution == "" {
		execution = pluginapi.ExecutionSandbox
	}
	if !pluginapi.ValidExecutionMode(execution) {
		return false
	}
	requireDirect := execution == pluginapi.ExecutionDirect
	isReserved := pluginapi.IsBuiltinNamespace(pluginID)
	if unsigned {
		if isReserved || requireDirect {
			return false
		}
		return isDevUnsignedAllowed(policy)
	}
	if keyID == "" {
		return false
	}
	for i := range policy.Keys {
		k := &policy.Keys[i]
		if k.KeyID == keyID {
			if isReserved && !k.AllowReservedPlume {
				return false
			}
			if requireDirect && !k.AllowDirectExecution {
				return false
			}
			return !k.Revoked && len(k.PublicKey) == ed25519.PublicKeySize &&
				!IsKnownInsecureTestKey(k.PublicKey) && k.allowsPluginID(pluginID)
		}
	}
	return false
}

// VerifySignatureSyntax 严格校验 manifest.sig 的长度上限、JSON 严格字段与规范 64 字节 Ed25519 Base64 编码。
func VerifySignatureSyntax(raw []byte) (SignatureFile, error) {
	sf, _, err := decodeAndCheckSignature(raw)
	return sf, err
}

func sha256HexBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// IsLocalTrustPendingErr 报告 err 是否表示本地插件格式与资产完整但尚待用户审阅或摘要变更需重新审批。
func IsLocalTrustPendingErr(err error) bool {
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeUntrusted {
		return false
	}
	return perr.Message == LocalTrustReasonRequired || perr.Message == LocalTrustReasonDigestChanged
}

func parseStrictSignatureFile(raw []byte) (SignatureFile, error) {
	if !utf8.Valid(raw) {
		return SignatureFile{}, fmt.Errorf("signature file is not valid UTF-8")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	tok, err := dec.Token()
	if err != nil {
		return SignatureFile{}, fmt.Errorf("invalid signature JSON")
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return SignatureFile{}, fmt.Errorf("signature JSON must be an object")
	}
	seen := map[string]bool{}
	var sf SignatureFile
	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return SignatureFile{}, fmt.Errorf("invalid signature JSON key")
		}
		key, ok := ktok.(string)
		if !ok {
			return SignatureFile{}, fmt.Errorf("signature JSON key must be string")
		}
		if seen[key] {
			return SignatureFile{}, fmt.Errorf("duplicate signature field %q", key)
		}
		seen[key] = true
		vtok, err := dec.Token()
		if err != nil {
			return SignatureFile{}, fmt.Errorf("invalid signature field value")
		}
		val, ok := vtok.(string)
		if !ok || val == "" {
			return SignatureFile{}, fmt.Errorf("signature field %q must be non-empty string", key)
		}
		switch key {
		case "alg":
			sf.Alg = val
		case "keyId":
			if len(val) > 128 {
				return SignatureFile{}, fmt.Errorf("signature keyId too long")
			}
			sf.KeyID = val
		case "sig":
			sf.Sig = val
		default:
			return SignatureFile{}, fmt.Errorf("unknown signature field %q", key)
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return SignatureFile{}, fmt.Errorf("unterminated signature JSON")
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return SignatureFile{}, fmt.Errorf("expected closing brace in signature JSON")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return SignatureFile{}, fmt.Errorf("trailing data in signature JSON")
	}
	if !seen["alg"] || !seen["keyId"] || !seen["sig"] {
		return SignatureFile{}, fmt.Errorf("missing required signature fields")
	}
	return sf, nil
}
