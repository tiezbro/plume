// engine.go 编排在线 OTA 检查、增量差分优先下载合成、失败零感无缝回退全量包续传与安装状态机。
package ota

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// UpdateMode 标识本次更新实际采用的传输策略。
type UpdateMode string

const (
	// ModeDelta 表示命中历史基线的二进制差分增量更新。
	ModeDelta UpdateMode = "delta"
	// ModeFull 表示全量归档包更新（无匹配基线或增量失败自动回退）。
	ModeFull UpdateMode = "full"
)

// Stage 标识 OTA 状态机的当前生命周期阶段，供上层桌面 UI 展示精准文案与微动效。
type Stage string

const (
	StageIdle              Stage = "idle"
	StageChecking          Stage = "checking"
	StagePreparingBaseline Stage = "preparing_baseline"
	StageDownloadingPatch  Stage = "downloading_patch"
	StageVerifyingPatch    Stage = "verifying_patch"
	StageApplyingPatch     Stage = "applying_patch"
	StageFallbackFull      Stage = "fallback_full"
	StageDownloadingFull   Stage = "downloading_full"
	StageVerifyingFull     Stage = "verifying_full"
	StageReady             Stage = "ready"
	StageInstalling        Stage = "installing"
)

// ProgressEvent 汇报一次状态跃迁或字节下载进度快照。
type ProgressEvent struct {
	Stage          Stage
	Mode           UpdateMode
	Downloaded     int64
	Total          int64
	BytesPerSec    float64
	SavedBytes     int64
	SavedPercent   float64
	Resumed        bool
	FallbackReason string
}

// CheckResult 汇总一次远端更新检查与本地基线比对的结果，包含增量 vs 全量体积对比。
type CheckResult struct {
	Available      bool
	CurrentVersion string
	TargetVersion  string
	Channel        Channel
	ReleaseNotes   string
	PublishedAt    time.Time
	Manifest       UpdateManifest
	MatchedPatch   *DeltaPatchEntry
	BaselineSHA256 string
	FullSize       int64
	DeltaSize      int64
	SavedBytes     int64
	SavedPercent   float64
}

// PreparedUpdate 表示已完成下载、差分合成（或全量校验）与 Ed25519 双层验签的就绪安装句柄。
type PreparedUpdate struct {
	Version          string
	Mode             UpdateMode
	PackagePath      string
	PackageFormat    ArchiveFormat
	PackageSHA256    string
	PackageSignature string
	TargetSHA256     string
	FallbackUsed     bool
	FallbackReason   string
	DownloadedBytes  int64
	Resumed          bool
}

// EngineConfig 配置 L0 OTA 引擎的当前版本、安装路径、清单端点、验签公钥与工作目录。
type EngineConfig struct {
	CurrentVersion string
	CurrentAppPath string
	ManifestURL    string
	PublicKey      ed25519.PublicKey
	Channel        Channel
	Platform       string
	Arch           string
	WorkDir        string
	AllowDowngrade bool
	HTTPClient     *http.Client
	Installer      Installer
}

// Engine 封装跨平台在线增量更新完整状态机：检查清单 → 优先差分增量合成 → 异常自动回退全量续传 → 原子安装。
type Engine struct {
	cfg          EngineConfig
	client       *http.Client
	customClient bool
	installer    Installer
}

// NewEngine 校验配置不变量并构造 OTA 引擎实例。
func NewEngine(cfg EngineConfig) (*Engine, error) {
	if _, err := ParseSemVer(cfg.CurrentVersion); err != nil {
		return nil, fmt.Errorf("ota: invalid current version %q: %w", cfg.CurrentVersion, err)
	}
	if err := validateDownloadURL(cfg.ManifestURL); err != nil {
		return nil, err
	}
	if IsKnownInsecureTestKey(cfg.PublicKey) {
		return nil, ErrInsecurePublicKey
	}
	if strings.TrimSpace(cfg.WorkDir) == "" {
		return nil, errors.New("ota: work dir is required")
	}
	if cfg.Platform == "" {
		cfg.Platform = runtime.GOOS
	}
	if cfg.Arch == "" {
		cfg.Arch = runtime.GOARCH
	}
	cfg.Channel = NormalizeChannel(string(cfg.Channel))
	inst := cfg.Installer
	if inst == nil {
		inst = NewPlatformInstaller()
	}
	return &Engine{
		cfg:          cfg,
		client:       wrapSecureHTTPClient(cfg.HTTPClient),
		customClient: cfg.HTTPClient != nil,
		installer:    inst,
	}, nil
}

// Check 拉取远端更新清单、校验 Ed25519 签名与 SemVer 升级合法性（防降级），
// 并结合本地安装目录确定性基线指纹判断是否命中增量补丁。
func (e *Engine) Check(ctx context.Context) (*CheckResult, error) {
	manifest, err := e.fetchVerifiedManifest(ctx)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(manifest.Platform, e.cfg.Platform) || !strings.EqualFold(manifest.Arch, e.cfg.Arch) {
		return nil, fmt.Errorf(
			"%w: manifest target %s/%s mismatches local %s/%s",
			ErrInvalidManifest,
			manifest.Platform,
			manifest.Arch,
			e.cfg.Platform,
			e.cfg.Arch,
		)
	}
	if e.cfg.Channel == ChannelStable && NormalizeChannel(string(manifest.Channel)) == ChannelBeta {
		return &CheckResult{
			Available:      false,
			CurrentVersion: e.cfg.CurrentVersion,
			TargetVersion:  manifest.Version,
			Channel:        manifest.Channel,
			Manifest:       *manifest,
		}, nil
	}

	hasUpdate, err := CheckUpgradeVersion(e.cfg.CurrentVersion, manifest.Version, e.cfg.AllowDowngrade)
	if err != nil {
		return nil, err
	}
	res := &CheckResult{
		Available:      hasUpdate,
		CurrentVersion: e.cfg.CurrentVersion,
		TargetVersion:  manifest.Version,
		Channel:        manifest.Channel,
		ReleaseNotes:   manifest.ReleaseNotes,
		PublishedAt:    manifest.PublishedTime(),
		Manifest:       *manifest,
		FullSize:       manifest.Full.Size,
	}
	if !hasUpdate {
		return res, nil
	}

	if strings.TrimSpace(e.cfg.CurrentAppPath) != "" {
		if baseRes, herr := ComputeBaselineHash(e.cfg.CurrentAppPath); herr == nil {
			res.BaselineSHA256 = baseRes.SHA256
			if patch := manifest.MatchPatch(e.cfg.CurrentVersion, baseRes.SHA256); patch != nil && patch.PatchSize < manifest.Full.Size {
				cp := *patch
				res.MatchedPatch = &cp
				res.DeltaSize = patch.PatchSize
				res.SavedBytes = manifest.Full.Size - patch.PatchSize
				if manifest.Full.Size > 0 {
					res.SavedPercent = float64(res.SavedBytes) * 100.0 / float64(manifest.Full.Size)
				}
			}
		}
	}
	return res, nil
}

// Prepare 执行更新包下载、校验与合成：
//   - 若命中匹配补丁，优先断点续传下载 .patch、验签并基于本地基线流式合成目标规范包，随后校验 TargetSHA256 + Ed25519 签名；
//   - 若无匹配补丁或增量链路任一环节发生非取消故障，自动清理残片并无缝回退至全量包断点续传；
//   - 若 ctx 被主动取消（暂停或应用退出），立即保留 .part/.meta 并原样返回 context.Canceled。
func (e *Engine) Prepare(ctx context.Context, check *CheckResult, onProgress func(ProgressEvent)) (*PreparedUpdate, error) {
	if check == nil || !check.Available {
		return nil, errors.New("ota: no available update to prepare")
	}
	if err := VerifyManifest(&check.Manifest, e.cfg.PublicKey); err != nil {
		return nil, err
	}
	verDir := e.versionWorkDir(check.TargetVersion)
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		return nil, fmt.Errorf("ota: create version work dir: %w", err)
	}

	emit := func(ev ProgressEvent) {
		if onProgress != nil {
			onProgress(ev)
		}
	}

	var fallbackReason string
	if check.MatchedPatch != nil && strings.TrimSpace(e.cfg.CurrentAppPath) != "" {
		prepared, err := e.tryPrepareDelta(ctx, check, verDir, emit)
		if err == nil {
			emit(ProgressEvent{
				Stage:        StageReady,
				Mode:         ModeDelta,
				Downloaded:   prepared.DownloadedBytes,
				Total:        prepared.DownloadedBytes,
				SavedBytes:   check.SavedBytes,
				SavedPercent: check.SavedPercent,
				Resumed:      prepared.Resumed,
			})
			return prepared, nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		// 增量路径发生非取消错误：彻底清理增量残片并零感无缝回退全量包续传。
		fallbackReason = err.Error()
		e.cleanupDeltaArtifacts(verDir)
		emit(ProgressEvent{
			Stage:          StageFallbackFull,
			Mode:           ModeFull,
			Total:          check.FullSize,
			FallbackReason: fallbackReason,
		})
	}

	prepared, err := e.prepareFull(ctx, check, verDir, fallbackReason, emit)
	if err != nil {
		return nil, err
	}
	emit(ProgressEvent{
		Stage:          StageReady,
		Mode:           ModeFull,
		Downloaded:     prepared.DownloadedBytes,
		Total:          prepared.DownloadedBytes,
		Resumed:        prepared.Resumed,
		FallbackReason: fallbackReason,
	})
	return prepared, nil
}

// Install 在安装前对落盘更新包执行二次 SHA-256 + Ed25519 强复验（防御后台预下载后的 TOCTOU 篡改或磁盘损坏），
// 复验通过后再委托平台原子安装器替换 CurrentAppPath，并在 relaunch=true 时拉起新进程。
func (e *Engine) Install(ctx context.Context, prepared *PreparedUpdate, relaunch bool) error {
	if prepared == nil || strings.TrimSpace(prepared.PackagePath) == "" {
		return errors.New("ota: nil prepared update")
	}
	if strings.TrimSpace(e.cfg.CurrentAppPath) == "" {
		return errors.New("ota: current app path is required for install")
	}
	if strings.TrimSpace(prepared.PackageSHA256) == "" || strings.TrimSpace(prepared.PackageSignature) == "" {
		return fmt.Errorf("%w: missing prepared package digest or signature", ErrInvalidSignature)
	}
	if _, err := VerifyFileIntegrity(prepared.PackagePath, prepared.PackageSHA256, prepared.PackageSignature, e.cfg.PublicKey); err != nil {
		return fmt.Errorf("ota: pre-install integrity re-verification failed: %w", err)
	}
	return e.installer.Install(ctx, InstallRequest{
		TargetPath:    e.cfg.CurrentAppPath,
		PackagePath:   prepared.PackagePath,
		PackageFormat: prepared.PackageFormat,
		WorkDir:       filepath.Join(e.cfg.WorkDir, "staging"),
		Relaunch:      relaunch,
	})
}

// ResetDownloadState 清除工作目录下暂存的下载分片、断点元数据与中间合成文件。
func (e *Engine) ResetDownloadState(version string) error {
	targetDir := e.cfg.WorkDir
	if strings.TrimSpace(version) != "" {
		targetDir = e.versionWorkDir(version)
	}
	if err := os.RemoveAll(targetDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("ota: reset download state: %w", err)
	}
	return nil
}

func (e *Engine) tryPrepareDelta(
	ctx context.Context,
	check *CheckResult,
	verDir string,
	emit func(ProgressEvent),
) (*PreparedUpdate, error) {
	patch := check.MatchedPatch
	patchPath := filepath.Join(verDir, "update.patch")
	baselinePath := filepath.Join(verDir, "baseline.tar")
	targetPath := filepath.Join(verDir, "synthesized.tar")

	emit(ProgressEvent{
		Stage:        StageDownloadingPatch,
		Mode:         ModeDelta,
		Total:        patch.PatchSize,
		SavedBytes:   check.SavedBytes,
		SavedPercent: check.SavedPercent,
	})
	dlRes, err := DownloadWithResume(ctx, patch.PatchURL, patchPath, DownloadOptions{
		HTTPClient:     e.client,
		ExpectedSize:   patch.PatchSize,
		ExpectedSHA256: patch.PatchSHA256,
		OnProgress: func(p DownloadProgress) {
			emit(ProgressEvent{
				Stage:        StageDownloadingPatch,
				Mode:         ModeDelta,
				Downloaded:   p.Downloaded,
				Total:        p.Total,
				BytesPerSec:  p.BytesPerSec,
				SavedBytes:   check.SavedBytes,
				SavedPercent: check.SavedPercent,
				Resumed:      p.Resumed,
			})
		},
	})
	if err != nil {
		return nil, err
	}

	emit(ProgressEvent{
		Stage:        StageVerifyingPatch,
		Mode:         ModeDelta,
		Downloaded:   dlRes.Size,
		Total:        dlRes.Size,
		SavedBytes:   check.SavedBytes,
		SavedPercent: check.SavedPercent,
		Resumed:      dlRes.Resumed,
	})
	if _, err := VerifyFileIntegrity(patchPath, patch.PatchSHA256, patch.Signature, e.cfg.PublicKey); err != nil {
		return nil, fmt.Errorf("verify patch signature: %w", err)
	}

	emit(ProgressEvent{
		Stage:        StagePreparingBaseline,
		Mode:         ModeDelta,
		Downloaded:   dlRes.Size,
		Total:        dlRes.Size,
		SavedBytes:   check.SavedBytes,
		SavedPercent: check.SavedPercent,
		Resumed:      dlRes.Resumed,
	})
	baseRes, err := NormalizeToTarFile(e.cfg.CurrentAppPath, baselinePath)
	if err != nil {
		return nil, fmt.Errorf("normalize local baseline: %w", err)
	}
	defer func() {
		_ = os.Remove(baselinePath)
	}()
	if baseRes.SHA256 != strings.ToLower(strings.TrimSpace(patch.FromSHA256)) {
		return nil, fmt.Errorf("%w: local baseline changed before patching", ErrBaselineMismatch)
	}

	targetSig := patch.TargetSig
	if targetSig == "" {
		targetSig = check.Manifest.Full.CanonicalSig
	}
	if targetSig == "" {
		return nil, fmt.Errorf("%w: missing target ed25519 signature for delta verification", ErrInvalidSignature)
	}

	emit(ProgressEvent{
		Stage:        StageApplyingPatch,
		Mode:         ModeDelta,
		Downloaded:   dlRes.Size,
		Total:        dlRes.Size,
		SavedBytes:   check.SavedBytes,
		SavedPercent: check.SavedPercent,
		Resumed:      dlRes.Resumed,
	})
	applyRes, err := ApplyPatchFile(ctx, ApplyPatchFileOptions{
		OldPath:        baselinePath,
		PatchPath:      patchPath,
		TargetPath:     targetPath,
		ExpectedOldSHA: strings.ToLower(strings.TrimSpace(patch.FromSHA256)),
		PatchSHA256:    strings.ToLower(strings.TrimSpace(patch.PatchSHA256)),
		PatchSignature: patch.Signature,
		TargetSHA256:   strings.ToLower(strings.TrimSpace(patch.TargetSHA256)),
		TargetSig:      targetSig,
		PublicKey:      e.cfg.PublicKey,
	})
	if err != nil {
		return nil, err
	}
	_ = os.Remove(patchPath)

	return &PreparedUpdate{
		Version:          check.TargetVersion,
		Mode:             ModeDelta,
		PackagePath:      targetPath,
		PackageFormat:    FormatDeterministicTar,
		PackageSHA256:    applyRes.SHA256,
		PackageSignature: targetSig,
		TargetSHA256:     applyRes.SHA256,
		DownloadedBytes:  dlRes.Size,
		Resumed:          dlRes.Resumed,
	}, nil
}

func (e *Engine) prepareFull(
	ctx context.Context,
	check *CheckResult,
	verDir string,
	fallbackReason string,
	emit func(ProgressEvent),
) (*PreparedUpdate, error) {
	full := check.Manifest.Full
	format := full.Format
	if format == "" {
		format = FormatTarZstd
	}
	ext := ".tar.zst"
	if format == FormatDeterministicTar {
		ext = ".tar"
	}
	fullPath := filepath.Join(verDir, "full"+ext)

	emit(ProgressEvent{
		Stage:          StageDownloadingFull,
		Mode:           ModeFull,
		Total:          full.Size,
		FallbackReason: fallbackReason,
	})
	dlRes, err := DownloadWithResume(ctx, full.URL, fullPath, DownloadOptions{
		HTTPClient:     e.client,
		ExpectedSize:   full.Size,
		ExpectedSHA256: full.SHA256,
		OnProgress: func(p DownloadProgress) {
			emit(ProgressEvent{
				Stage:          StageDownloadingFull,
				Mode:           ModeFull,
				Downloaded:     p.Downloaded,
				Total:          p.Total,
				BytesPerSec:    p.BytesPerSec,
				Resumed:        p.Resumed,
				FallbackReason: fallbackReason,
			})
		},
	})
	if err != nil {
		return nil, err
	}

	emit(ProgressEvent{
		Stage:          StageVerifyingFull,
		Mode:           ModeFull,
		Downloaded:     dlRes.Size,
		Total:          dlRes.Size,
		Resumed:        dlRes.Resumed,
		FallbackReason: fallbackReason,
	})
	if _, err := VerifyFileIntegrity(fullPath, full.SHA256, full.Signature, e.cfg.PublicKey); err != nil {
		_ = os.Remove(fullPath)
		return nil, fmt.Errorf("ota: verify full package integrity: %w", err)
	}

	targetSHA := strings.ToLower(strings.TrimSpace(full.SHA256))
	if full.CanonicalHash != "" {
		targetSHA = strings.ToLower(strings.TrimSpace(full.CanonicalHash))
	}
	return &PreparedUpdate{
		Version:          check.TargetVersion,
		Mode:             ModeFull,
		PackagePath:      fullPath,
		PackageFormat:    format,
		PackageSHA256:    strings.ToLower(strings.TrimSpace(full.SHA256)),
		PackageSignature: full.Signature,
		TargetSHA256:     targetSHA,
		FallbackUsed:     fallbackReason != "",
		FallbackReason:   fallbackReason,
		DownloadedBytes:  dlRes.Size,
		Resumed:          dlRes.Resumed,
	}, nil
}

func (e *Engine) fetchVerifiedManifest(ctx context.Context) (*UpdateManifest, error) {
	activeClient := e.client
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			if err := sleepWithContext(ctx, manifestRetryDelay); err != nil {
				return nil, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.cfg.ManifestURL, nil)
		if err != nil {
			return nil, fmt.Errorf("ota: create manifest request: %w", err)
		}
		req.Header.Set("User-Agent", otaUserAgent)
		req.Header.Set("Accept", "application/json")

		resp, err := activeClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("ota: fetch manifest: %w", err)
			if attempt == 0 && !e.customClient && isProxyFailureError(err) {
				activeClient = wrapSecureDirectHTTPClient()
				continue
			}
			if attempt == 0 && isTransientNetworkError(ctx, err) {
				continue
			}
			return nil, lastErr
		}
		if resp.StatusCode != http.StatusOK {
			status := resp.StatusCode
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("ota: fetch manifest returned HTTP %d", status)
			if attempt == 0 && status >= 500 && status <= 599 {
				continue
			}
			return nil, lastErr
		}
		manifest, perr := ParseAndVerifyManifest(resp.Body, e.cfg.PublicKey)
		_ = resp.Body.Close()
		return manifest, perr
	}
	return nil, lastErr
}

func (e *Engine) versionWorkDir(version string) string {
	safe := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, strings.TrimSpace(version))
	if safe == "" {
		safe = "unknown"
	}
	return filepath.Join(e.cfg.WorkDir, "v-"+safe)
}

func (e *Engine) cleanupDeltaArtifacts(verDir string) {
	for _, name := range []string{
		"update.patch",
		"update.patch.part",
		"update.patch.meta",
		"baseline.tar",
		"synthesized.tar",
	} {
		_ = os.Remove(filepath.Join(verDir, name))
	}
}
