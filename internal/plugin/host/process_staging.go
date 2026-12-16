// 外部插件产物与 UIAssets 私有不可变 staging、子进程启动器契约与生命周期常量定义。
package pluginhost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/infra/storage/atomicfile"
	"plume/internal/plugin/host/transport"
	"plume/internal/plugin/host/trust"
)

const (
	// defaultMaxRunningProcesses 限制外部插件常驻并发进程上限（内置纯契约插件不占此配额）。
	defaultMaxRunningProcesses       = 16
	defaultHookQueueCapacity         = 32
	defaultSessionEventQueueCapacity = 64
	defaultHeartbeatInterval         = 5 * time.Second
	defaultHeartbeatTimeout          = 1 * time.Second
	defaultIdleTimeout               = 60 * time.Second
	defaultShutdownGrace             = 1 * time.Second
	defaultCancelGrace               = 250 * time.Millisecond
	defaultCircuitWindow             = 30 * time.Second
	defaultCircuitOpenDuration       = 30 * time.Second
	defaultCircuitThreshold          = 3
	defaultCloseBudget               = 2 * time.Second
	defaultAutoStartTimeout          = 30 * time.Second

	defaultHookTimeoutMs             = 500
	defaultInterceptTimeoutMs        = 2000
	defaultPromptSubTimeoutMs        = 500
	defaultMentionTimeoutMs          = 200
	defaultProviderTimeoutMs         = 2000
	defaultProviderRemoveTimeoutMs   = 25000
	defaultProviderTokenTimeoutMs    = 30000
	defaultCommandTimeoutMs          = pluginapi.DefaultToolTimeoutMs
	defaultResourceTimeoutMs         = 5000
	defaultServiceTimeoutMs          = 5000
	defaultUIMountTimeoutMs          = 5000
	defaultUIRPCTimeoutMs            = 30000
	defaultUIActionTimeoutMs         = 5000
	defaultEngineModelsTimeoutMs     = 30000
	defaultEngineSteerTimeoutMs      = 5000
	defaultHookChannelConcurrency    = 4
	defaultUIEventChannelConcurrency = 8
)

// RuntimeState 表示单个外部插件实例的生命周期状态机节点。
type RuntimeState string

// State 是 RuntimeState 的别名，便于按 v2 状态机术语引用。
type State = RuntimeState

const (
	StateDiscovered     RuntimeState = "Discovered"
	StateStarting       RuntimeState = "Starting"
	StateReady          RuntimeState = "Ready"
	StateStopping       RuntimeState = "Stopping"
	StateQuarantined    RuntimeState = "Quarantined"
	StateOpenCircuit    RuntimeState = "OpenCircuit"
	StateDisabledByUser RuntimeState = "disabled_by_user"
	StateWaitingDeps    RuntimeState = "waiting_deps"
)

// VerifiedImage 描述已完成签名或本地信任与逐字节 SHA-256 校验，并复制至宿主不可变私有 staging 的插件映像。
type VerifiedImage struct {
	PluginID       string
	Version        string
	Runtime        pluginapi.RuntimeKind
	ManifestSHA256 string
	BinarySHA256   string
	Generation     string
	StagedPath     string
	StagedUIDir    string
	UIAssets       []pluginapi.AssetDigest
	UIAssetsDigest string
	Size           int64
}

// LaunchPolicy 描述拉起外部插件独立子进程所需的目录、运行时路径与界面语言。
type LaunchPolicy struct {
	PluginID       string
	Generation     string
	Runtime        pluginapi.RuntimeKind
	TempDir        string
	PluginDataDir  string
	NodeBinaryPath string
	Locale         string
}

// Child 复用 transport.Child，抽象启动器返回的外部进程及其 stdio 管道与进程树回收接口。
type Child = transport.Child

// ProcessLauncher 是宿主启动任何外部插件后端子进程的唯一入口。
type ProcessLauncher interface {
	Available() bool
	Launch(ctx context.Context, image VerifiedImage, policy LaunchPolicy) (Child, error)
}

// DenyProcessLauncher 是未配置可用外部启动器时的默认拒绝型启动器：一律在启动前拒绝，零 PID。
type DenyProcessLauncher struct{}

// Available 恒返回 false。
func (DenyProcessLauncher) Available() bool { return false }

// Launch 在执行任何外部指令前返回 isolation_unavailable。
func (DenyProcessLauncher) Launch(_ context.Context, _ VerifiedImage, _ LaunchPolicy) (Child, error) {
	return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, "plugin process launcher is unavailable")
}

// verifyStagedImage 校验私有 staging 中的不可变后端产物与前端 UIAssets 是否仍完好且与预期 SHA-256 一致。
func verifyStagedImage(img VerifiedImage) bool {
	if img.StagedPath == "" || img.BinarySHA256 == "" {
		return false
	}
	maxSize := int64(pluginapi.MaxBinaryBytes)
	if img.Runtime == pluginapi.RuntimeNode {
		maxSize = int64(pluginapi.MaxNodeBundleBytes)
	}
	info, err := os.Lstat(img.StagedPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	sum, _, err := hashRegularFile(img.StagedPath, maxSize)
	if err != nil || sum != img.BinarySHA256 {
		return false
	}
	if len(img.UIAssets) > 0 {
		if img.StagedUIDir == "" {
			return false
		}
		digest, uerr := trust.VerifyUIAssets(filepath.Dir(img.StagedUIDir), img.UIAssets)
		if uerr != nil || (img.UIAssetsDigest != "" && digest != img.UIAssetsDigest) {
			return false
		}
	}
	return true
}

// prepareStagedImage 将双轨后端产物（native-bin 或 node）及可选 manifest.UIAssets
// 逐字节复制到仅宿主可写的私有 staging 目录，边复制边复核 SHA-256 与总字节上限后设为只读并原子发布。
func prepareStagedImage(stagingRoot string, cand *trust.DiscoveredPlugin) (VerifiedImage, error) {
	if stagingRoot == "" {
		return VerifiedImage{}, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, "staging root not configured")
	}
	if cand == nil || !pluginapi.ValidRuntimeKind(cand.Manifest.Runtime) {
		return VerifiedImage{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, "invalid plugin candidate or unsupported runtime")
	}
	genDir := filepath.Join(stagingRoot, cand.ID, sanitizePathToken(cand.Generation))
	if err := os.MkdirAll(genDir, 0o700); err != nil {
		return VerifiedImage{}, fmt.Errorf("create staging dir: %w", err)
	}

	finalPath, size, gotSHA, err := stageBackendArtifact(genDir, cand.Manifest.Runtime, cand)
	if err != nil {
		return VerifiedImage{}, err
	}
	stagedUIDir, uiAssets, uiDigest, err := stageUIAssets(genDir, cand)
	if err != nil {
		return VerifiedImage{}, err
	}
	return VerifiedImage{
		PluginID:       cand.ID,
		Version:        cand.Manifest.Version,
		Runtime:        cand.Manifest.Runtime,
		ManifestSHA256: cand.ManifestSHA256,
		BinarySHA256:   gotSHA,
		Generation:     cand.Generation,
		StagedPath:     finalPath,
		StagedUIDir:    stagedUIDir,
		UIAssets:       uiAssets,
		UIAssetsDigest: uiDigest,
		Size:           size,
	}, nil
}

func stageBackendArtifact(genDir string, runtimeKind pluginapi.RuntimeKind, cand *trust.DiscoveredPlugin) (string, int64, string, error) {
	art := cand.Artifact
	if art.Path == "" && runtimeKind == pluginapi.RuntimeNode {
		art = cand.Manifest.Artifacts["any"]
	}
	if art.Path == "" || art.SHA256 == "" {
		return "", 0, "", pluginapi.NewError(pluginapi.CodeInvalidManifest, "plugin artifact path or sha256 missing")
	}

	stagedName := stagedNativeBinaryName(cand.ID, art.Path)
	maxSize := int64(pluginapi.MaxBinaryBytes)
	stagedMode := os.FileMode(0o500)
	if runtimeKind == pluginapi.RuntimeNode {
		stagedName = "index.mjs"
		maxSize = int64(pluginapi.MaxNodeBundleBytes)
		stagedMode = 0o400
	}

	finalPath := filepath.Join(genDir, stagedName)
	if size, ok := tryReuseStagedFile(finalPath, art.SHA256, art.Size, maxSize, false); ok {
		return finalPath, size, art.SHA256, nil
	}
	if err := checkRegularNoSymlink(cand.DirPath, art.Path, maxSize, false); err != nil {
		return "", 0, "", err
	}
	written, err := copyFileVerified(filepath.Join(cand.DirPath, filepath.FromSlash(art.Path)), finalPath, art.SHA256, art.Size, maxSize, stagedMode, false)
	if err != nil {
		return "", 0, "", err
	}
	if runtimeKind == pluginapi.RuntimeNativeBin {
		cleanupLegacyStagedBinaries(genDir, stagedName)
	}
	return finalPath, written, art.SHA256, nil
}

const maxStagedShortNameLen = 48

// stagedNativeBinaryName 从插件 ID 的末段生成稳定的 staging 可执行文件名（如 plume-plugin-antigravity），
// 既便于在系统进程监视器中区分不同外部插件，也通过固定前缀规避系统命令撞名与 Windows 保留设备名。
func stagedNativeBinaryName(pluginID, artifactPath string) string {
	short := strings.TrimSpace(pluginID)
	if idx := strings.LastIndexByte(short, '.'); idx >= 0 {
		short = short[idx+1:]
	}

	var b strings.Builder
	prevDash := false
	for i := 0; i < len(short); i++ {
		c := short[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if isAlphaNum {
			b.WriteByte(c)
			prevDash = false
			continue
		}
		if b.Len() > 0 && !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}

	slug := strings.Trim(b.String(), "-")
	if len(slug) > maxStagedShortNameLen {
		slug = strings.TrimRight(slug[:maxStagedShortNameLen], "-")
	}

	name := "plume-plugin"
	if slug != "" {
		name = "plume-plugin-" + slug
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(artifactPath)), ".exe") {
		name += ".exe"
	}
	return name
}

// cleanupLegacyStagedBinaries 在新命名二进制发布成功后清理同代际目录内升级遗留的旧 plugin / plugin.exe 副本。
func cleanupLegacyStagedBinaries(genDir, activeName string) {
	for _, legacy := range []string{"plugin", "plugin.exe"} {
		if legacy == activeName {
			continue
		}
		legacyPath := filepath.Join(genDir, legacy)
		info, err := os.Lstat(legacyPath)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		// 因为 staging 二进制原为 0500 只读且 Windows 下旧进程可能仍短暂占用句柄，所以降权后尽力清理、失败不影响已发布的新产物。
		_ = os.Chmod(legacyPath, 0o600)
		_ = os.Remove(legacyPath)
	}
}

func stageUIAssets(genDir string, cand *trust.DiscoveredPlugin) (string, []pluginapi.AssetDigest, string, error) {
	assets := cand.Manifest.UIAssets
	if len(assets) == 0 {
		return "", nil, "", nil
	}
	if len(assets) > pluginapi.MaxUIAssetsPerManifest {
		return "", nil, "", pluginapi.NewError(pluginapi.CodeInvalidManifest, "uiAssets exceeds manifest limit")
	}

	uiDir := filepath.Join(genDir, "ui")
	if err := os.MkdirAll(uiDir, 0o700); err != nil {
		return "", nil, "", fmt.Errorf("create staged ui dir: %w", err)
	}

	seen := make(map[string]struct{}, len(assets))
	var totalBytes int64
	for _, a := range assets {
		if !pluginapi.IsSafeRelativePath(a.Path) || !strings.HasPrefix(a.Path, "ui/") || len(a.Path) <= len("ui/") {
			return "", nil, "", pluginapi.NewError(pluginapi.CodeUntrusted, fmt.Sprintf("uiAsset path %q escapes ui/", a.Path))
		}
		if _, dup := seen[a.Path]; dup {
			return "", nil, "", pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("duplicate uiAsset %q", a.Path))
		}
		seen[a.Path] = struct{}{}

		dstPath := filepath.Join(uiDir, filepath.FromSlash(strings.TrimPrefix(a.Path, "ui/")))
		remaining := int64(pluginapi.MaxUIAssetsTotalBytes) - totalBytes
		if remaining < 0 {
			return "", nil, "", pluginapi.NewError(pluginapi.CodeInvalidManifest, "staged uiAssets exceed 32 MiB limit")
		}
		if size, ok := tryReuseStagedFile(dstPath, a.SHA256, a.Size, remaining, true); ok {
			totalBytes += size
			continue
		}
		if err := checkRegularNoSymlink(cand.DirPath, a.Path, remaining, true); err != nil {
			return "", nil, "", err
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
			return "", nil, "", fmt.Errorf("create ui asset parent dir: %w", err)
		}
		written, err := copyFileVerified(filepath.Join(cand.DirPath, filepath.FromSlash(a.Path)), dstPath, a.SHA256, a.Size, remaining, 0o400, true)
		if err != nil {
			return "", nil, "", err
		}
		totalBytes += written
		if totalBytes > int64(pluginapi.MaxUIAssetsTotalBytes) {
			return "", nil, "", pluginapi.NewError(pluginapi.CodeInvalidManifest, "staged uiAssets exceed 32 MiB limit")
		}
	}

	digest, err := trust.VerifyUIAssets(genDir, assets)
	if err != nil {
		return "", nil, "", err
	}
	return uiDir, cloneAssetDigests(assets), digest, nil
}

func tryReuseStagedFile(path, wantSHA string, wantSize, maxBytes int64, allowEmpty bool) (int64, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, false
	}
	if info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		sum, size, herr := hashRegularFile(path, maxBytes)
		if herr == nil && sum == wantSHA && (allowEmpty || size > 0) && (wantSize == 0 || size == wantSize) {
			return size, true
		}
	}
	_ = os.Chmod(path, 0o600)
	_ = os.Remove(path)
	return 0, false
}

func checkRegularNoSymlink(baseDir, relPath string, maxBytes int64, allowEmpty bool) error {
	if !pluginapi.IsSafeRelativePath(relPath) {
		return pluginapi.NewError(pluginapi.CodeUntrusted, "path must be a safe relative slash path")
	}
	parts := strings.Split(relPath, "/")
	cur := baseDir
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return pluginapi.NewError(pluginapi.CodeUntrusted, fmt.Sprintf("staged source path unavailable: %v", err))
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return pluginapi.NewError(pluginapi.CodeUntrusted, "symlink in plugin source path is forbidden")
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return pluginapi.NewError(pluginapi.CodeUntrusted, "intermediate source path is not a directory")
			}
			continue
		}
		if !info.Mode().IsRegular() || (!allowEmpty && info.Size() <= 0) || info.Size() < 0 || info.Size() > maxBytes {
			return pluginapi.NewError(pluginapi.CodeInvalidManifest, "source file invalid or size out of bounds")
		}
	}
	return nil
}

func copyFileVerified(srcPath, dstPath, wantSHA string, wantSize, maxBytes int64, mode os.FileMode, allowEmpty bool) (int64, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, pluginapi.NewError(pluginapi.CodeUntrusted, "failed to open plugin source file")
	}
	defer src.Close()
	srcInfo, err := src.Stat()
	if err != nil || !srcInfo.Mode().IsRegular() || (!allowEmpty && srcInfo.Size() <= 0) || srcInfo.Size() > maxBytes {
		return 0, pluginapi.NewError(pluginapi.CodeUntrusted, "plugin source file invalid or exceeds size limit")
	}

	randBuf := make([]byte, 8)
	_, _ = rand.Read(randBuf)
	tmpPath := filepath.Join(filepath.Dir(dstPath), ".staging-"+hex.EncodeToString(randBuf))
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, fmt.Errorf("create staging temp file: %w", err)
	}

	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(dst, hasher), io.LimitReader(src, maxBytes+1))
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		return 0, fmt.Errorf("stage plugin file: %v %v", copyErr, closeErr)
	}
	if (!allowEmpty && written <= 0) || written > maxBytes {
		_ = os.Remove(tmpPath)
		return 0, pluginapi.NewError(pluginapi.CodeInvalidManifest, "staged file size out of bounds")
	}
	if (wantSize > 0 && written != wantSize) || hex.EncodeToString(hasher.Sum(nil)) != wantSHA {
		_ = os.Remove(tmpPath)
		return 0, pluginapi.NewError(pluginapi.CodeUntrusted, "staged file digest or size mismatch")
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		_ = os.Remove(tmpPath)
		return 0, fmt.Errorf("chmod staged file: %w", err)
	}
	if err := atomicfile.RenameWithRetry(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return 0, fmt.Errorf("publish staged file: %w", err)
	}
	return written, nil
}

func hashRegularFile(path string, maxBytes int64) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", 0, err
	}
	if n > maxBytes {
		return "", 0, fmt.Errorf("file exceeds max bytes")
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func sanitizePathToken(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}
