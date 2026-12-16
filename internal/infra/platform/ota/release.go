// release.go 提供离线发版产物定型、历史基线拉取、多版本滚动差分生成与签名清单输出能力。
package ota

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"plume/internal/infra/storage/atomicfile"
	"plume/internal/infra/storage/jsonstore"
)

// PreviousBaseline 描述参与滚动差分生成的一个历史正式版基线源（可为已解包目录、单二进制或 .tar.zst 归档）。
type PreviousBaseline struct {
	Version string
	Path    string
}

// ReleaseBuildOptions 配置单平台定型产物生成 OTA 全量包、多版本差分补丁与签名清单的全部参数。
type ReleaseBuildOptions struct {
	Version       string
	Channel       Channel
	Platform      string
	Arch          string
	ReleaseNotes  string
	KeyID         string
	SourcePath    string
	OutputDir     string
	BaseURL       string
	PrivateKey    ed25519.PrivateKey
	Previous      []PreviousBaseline
	PublishedAt   time.Time
	MaxDeltaRatio float64
}

// ReleaseBuildOutput 汇总发版工具产出的所有文件路径与各补丁压缩率统计。
type ReleaseBuildOutput struct {
	ManifestPath    string
	FullArchivePath string
	PatchPaths      []string
	Manifest        UpdateManifest
	CanonicalSize   int64
	FullArchiveSize int64
}

// BuildReleaseArtifacts 基于最终定型后的应用目录/单二进制或 .tar.zst 归档，生成：
//  1. 确定性全量分发包 plume-<version>-<os>-<arch>.tar.zst 及其 SHA-256 + Ed25519 双层签名；
//  2. 针对每个历史基线的二进制差分补丁 plume-<from>-to-<to>-<os>-<arch>.patch 及其签名；
//  3. 经过整体 Ed25519 签名的 update-<os>-<arch>.json 清单文件。
func BuildReleaseArtifacts(opts ReleaseBuildOptions) (*ReleaseBuildOutput, error) {
	if _, err := ParseSemVer(opts.Version); err != nil {
		return nil, fmt.Errorf("ota/release: invalid version %q: %w", opts.Version, err)
	}
	if strings.TrimSpace(opts.Platform) == "" || strings.TrimSpace(opts.Arch) == "" {
		return nil, errors.New("ota/release: platform and arch are required")
	}
	if strings.TrimSpace(opts.SourcePath) == "" || strings.TrimSpace(opts.OutputDir) == "" {
		return nil, errors.New("ota/release: source path and output dir are required")
	}
	if len(opts.PrivateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("ota/release: valid ed25519 private key is required")
	}
	pub := opts.PrivateKey.Public().(ed25519.PublicKey)
	if IsKnownInsecureTestKey(pub) {
		return nil, ErrInsecurePublicKey
	}
	if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
		return nil, fmt.Errorf("ota/release: create output dir: %w", err)
	}

	workDir, err := os.MkdirTemp("", "plume-ota-release-*")
	if err != nil {
		return nil, fmt.Errorf("ota/release: create temp work dir: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(workDir)
	}()

	cleanVer := strings.TrimPrefix(strings.TrimSpace(opts.Version), "v")
	fullName := FullArchiveFileName(cleanVer, opts.Platform, opts.Arch)
	fullPath := filepath.Join(opts.OutputDir, fullName)
	targetTarPath := filepath.Join(workDir, "target-canonical.tar")

	canonicalRes, fullRes, err := prepareTargetArchive(opts.SourcePath, fullPath, targetTarPath)
	if err != nil {
		return nil, err
	}

	fullSig, err := SignDigest(opts.PrivateKey, fullRes.SHA256)
	if err != nil {
		return nil, fmt.Errorf("ota/release: sign full archive: %w", err)
	}
	canonicalSig, err := SignDigest(opts.PrivateKey, canonicalRes.SHA256)
	if err != nil {
		return nil, fmt.Errorf("ota/release: sign canonical target: %w", err)
	}

	pubAt := opts.PublishedAt.UTC()
	if pubAt.IsZero() {
		pubAt = time.Now().UTC()
	}
	baseURL := strings.TrimSuffix(strings.TrimSpace(opts.BaseURL), "/")

	manifest := UpdateManifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       cleanVer,
		Channel:       NormalizeChannel(string(opts.Channel)),
		Platform:      opts.Platform,
		Arch:          opts.Arch,
		PublishedAt:   pubAt.Format(time.RFC3339),
		ReleaseNotes:  opts.ReleaseNotes,
		KeyID:         strings.TrimSpace(opts.KeyID),
		Full: FullAsset{
			URL:           joinArtifactURL(baseURL, fullName),
			Size:          fullRes.Size,
			SHA256:        fullRes.SHA256,
			Signature:     fullSig,
			Format:        FormatTarZstd,
			CanonicalSize: canonicalRes.Size,
			CanonicalHash: canonicalRes.SHA256,
			CanonicalSig:  canonicalSig,
		},
	}

	maxRatio := opts.MaxDeltaRatio
	if maxRatio <= 0 || maxRatio > 1 {
		maxRatio = 0.98
	}

	var patchPaths []string
	seenFrom := make(map[string]struct{}, len(opts.Previous))
	for i, prev := range opts.Previous {
		fromVer := strings.TrimPrefix(strings.TrimSpace(prev.Version), "v")
		if fromVer == "" || strings.TrimSpace(prev.Path) == "" {
			continue
		}
		cmp, cerr := CompareSemVer(fromVer, cleanVer)
		if cerr != nil || cmp >= 0 {
			continue
		}
		if _, dup := seenFrom[fromVer]; dup {
			continue
		}
		seenFrom[fromVer] = struct{}{}

		prevTarPath := filepath.Join(workDir, fmt.Sprintf("prev-%d.tar", i))
		prevRes, perr := prepareBaselineTar(prev.Path, prevTarPath)
		if perr != nil {
			return nil, fmt.Errorf("ota/release: prepare previous baseline %s: %w", fromVer, perr)
		}

		patchName := PatchFileName(fromVer, cleanVer, opts.Platform, opts.Arch)
		patchPath := filepath.Join(opts.OutputDir, patchName)
		meta, derr := CreatePatchFile(prevTarPath, targetTarPath, patchPath)
		_ = os.Remove(prevTarPath)
		if derr != nil {
			return nil, fmt.Errorf("ota/release: create patch %s -> %s: %w", fromVer, cleanVer, derr)
		}
		if float64(meta.PatchSize) >= float64(fullRes.Size)*maxRatio {
			_ = os.Remove(patchPath)
			continue
		}

		patchSig, serr := SignDigest(opts.PrivateKey, meta.PatchSHA256)
		if serr != nil {
			return nil, fmt.Errorf("ota/release: sign patch %s: %w", patchName, serr)
		}
		manifest.Patches = append(manifest.Patches, DeltaPatchEntry{
			FromVersion:  fromVer,
			FromSHA256:   prevRes.SHA256,
			PatchURL:     joinArtifactURL(baseURL, patchName),
			PatchSize:    meta.PatchSize,
			PatchSHA256:  meta.PatchSHA256,
			TargetSHA256: canonicalRes.SHA256,
			Signature:    patchSig,
			TargetSig:    canonicalSig,
		})
		patchPaths = append(patchPaths, patchPath)
	}

	if err := SignManifest(&manifest, opts.PrivateKey); err != nil {
		return nil, fmt.Errorf("ota/release: sign manifest: %w", err)
	}
	manifestPath := filepath.Join(opts.OutputDir, ManifestFileName(opts.Platform, opts.Arch))
	if err := writePublicJSON(manifestPath, manifest); err != nil {
		return nil, fmt.Errorf("ota/release: write manifest: %w", err)
	}

	return &ReleaseBuildOutput{
		ManifestPath:    manifestPath,
		FullArchivePath: fullPath,
		PatchPaths:      patchPaths,
		Manifest:        manifest,
		CanonicalSize:   canonicalRes.Size,
		FullArchiveSize: fullRes.Size,
	}, nil
}

// FullArchiveFileName 返回指定版本、平台与架构的标准确定性全量分发包名。
func FullArchiveFileName(version, goos, goarch string) string {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	return fmt.Sprintf("plume-%s-%s-%s.tar.zst", v, goos, goarch)
}

// PatchFileName 返回版本间差分补丁的标准文件名。
func PatchFileName(fromVer, toVer, goos, goarch string) string {
	fv := strings.TrimPrefix(strings.TrimSpace(fromVer), "v")
	tv := strings.TrimPrefix(strings.TrimSpace(toVer), "v")
	return fmt.Sprintf("plume-%s-to-%s-%s-%s.patch", fv, tv, goos, goarch)
}

// GitHubBaselineOptions 控制从 GitHub Releases 自动拉取历史差分基线的筛选与网络参数。
type GitHubBaselineOptions struct {
	Repo              string
	CurrentVersion    string
	GOOS              string
	GOARCH            string
	Limit             int
	CacheDir          string
	Token             string
	APIBaseURL        string
	HTTPClient        *http.Client
	IncludePrerelease bool
}

// FetchGitHubPreviousBaselines 从指定 GitHub 仓库拉取最近 limit 个已发布正式版中对应平台/架构的 .tar.zst 基线包，
// 写入 cacheDir 并返回可供 BuildReleaseArtifacts 消费的 PreviousBaseline 列表。
func FetchGitHubPreviousBaselines(
	ctx context.Context,
	repo string,
	currentVersion string,
	goos string,
	goarch string,
	limit int,
	cacheDir string,
	token string,
	apiBaseURL string,
	httpClient *http.Client,
) ([]PreviousBaseline, error) {
	return FetchGitHubPreviousBaselinesWithOptions(ctx, GitHubBaselineOptions{
		Repo:           repo,
		CurrentVersion: currentVersion,
		GOOS:           goos,
		GOARCH:         goarch,
		Limit:          limit,
		CacheDir:       cacheDir,
		Token:          token,
		APIBaseURL:     apiBaseURL,
		HTTPClient:     httpClient,
	})
}

// FetchGitHubPreviousBaselinesWithOptions 按 opts 从 GitHub Releases 拉取历史基线包；
// 当 IncludePrerelease 为 true 时同时纳入已发布的预发布版本（如 Preview / beta），仍跳过 Draft 与非 SemVer 滚动标签。
func FetchGitHubPreviousBaselinesWithOptions(ctx context.Context, opts GitHubBaselineOptions) ([]PreviousBaseline, error) {
	if opts.Limit <= 0 || strings.TrimSpace(opts.Repo) == "" {
		return nil, nil
	}
	apiBaseURL := opts.APIBaseURL
	if apiBaseURL == "" {
		apiBaseURL = "https://api.github.com"
	}
	apiURL := fmt.Sprintf("%s/repos/%s/releases?per_page=30", strings.TrimSuffix(apiBaseURL, "/"), strings.TrimSpace(opts.Repo))
	if err := validateDownloadURL(apiURL); err != nil {
		return nil, err
	}
	client := wrapSecureHTTPClient(opts.HTTPClient)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("ota/release: build github releases request: %w", err)
	}
	req.Header.Set("User-Agent", otaUserAgent)
	req.Header.Set("Accept", "application/vnd.github+json")
	if strings.TrimSpace(opts.Token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(opts.Token))
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ota/release: query github releases: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ota/release: github releases returned HTTP %d", resp.StatusCode)
	}

	type ghAsset struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	}
	type ghRelease struct {
		TagName    string    `json:"tag_name"`
		Draft      bool      `json:"draft"`
		Prerelease bool      `json:"prerelease"`
		Assets     []ghAsset `json:"assets"`
	}

	var releases []ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&releases); err != nil {
		return nil, fmt.Errorf("ota/release: decode github releases json: %w", err)
	}

	type candidate struct {
		version string
		asset   ghAsset
	}
	var cands []candidate
	for _, rel := range releases {
		if rel.Draft || (rel.Prerelease && !opts.IncludePrerelease) {
			continue
		}
		ver := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
		cmp, cerr := CompareSemVer(ver, opts.CurrentVersion)
		if cerr != nil || cmp >= 0 {
			continue
		}
		wantName := FullArchiveFileName(ver, opts.GOOS, opts.GOARCH)
		for _, a := range rel.Assets {
			if a.Name == wantName && a.BrowserDownloadURL != "" {
				cands = append(cands, candidate{version: ver, asset: a})
				break
			}
		}
	}

	// 按版本号降序排列，优先选择最近的 opts.Limit 个历史版本。
	sort.Slice(cands, func(i, j int) bool {
		cmp, err := CompareSemVer(cands[i].version, cands[j].version)
		if err != nil {
			return cands[i].version > cands[j].version
		}
		return cmp > 0
	})
	if len(cands) > opts.Limit {
		cands = cands[:opts.Limit]
	}

	if err := os.MkdirAll(opts.CacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("ota/release: create baseline cache dir: %w", err)
	}

	out := make([]PreviousBaseline, 0, len(cands))
	for _, c := range cands {
		dst := filepath.Join(opts.CacheDir, c.asset.Name)
		if _, err := DownloadWithResume(ctx, c.asset.BrowserDownloadURL, dst, DownloadOptions{
			HTTPClient: client,
		}); err != nil {
			return nil, fmt.Errorf("ota/release: download previous archive %s: %w", c.asset.Name, err)
		}
		out = append(out, PreviousBaseline{
			Version: c.version,
			Path:    dst,
		})
	}
	return out, nil
}

func prepareTargetArchive(srcPath, fullZstOutPath, targetTarOutPath string) (canonical, compressed NormalizeResult, err error) {
	if strings.HasSuffix(strings.ToLower(srcPath), ".tar.zst") {
		if filepath.Clean(srcPath) != filepath.Clean(fullZstOutPath) {
			if err := copyRegularFile(srcPath, fullZstOutPath, 0o644); err != nil {
				return NormalizeResult{}, NormalizeResult{}, fmt.Errorf("ota/release: copy target tar.zst: %w", err)
			}
		}
		sha, sz, err := FileSHA256(fullZstOutPath)
		if err != nil {
			return NormalizeResult{}, NormalizeResult{}, err
		}
		compressed = NormalizeResult{SHA256: sha, Size: sz}
		canonical, err = DecompressTarZstdToFile(fullZstOutPath, targetTarOutPath)
		return canonical, compressed, err
	}

	canonical, compressed, err = WriteDeterministicTarZstdFile(srcPath, fullZstOutPath)
	if err != nil {
		return NormalizeResult{}, NormalizeResult{}, err
	}
	tarRes, err := DecompressTarZstdToFile(fullZstOutPath, targetTarOutPath)
	if err != nil {
		return NormalizeResult{}, NormalizeResult{}, err
	}
	if tarRes.SHA256 != canonical.SHA256 {
		return NormalizeResult{}, NormalizeResult{}, fmt.Errorf("%w: roundtrip canonical tar mismatch", ErrDigestMismatch)
	}
	return canonical, compressed, nil
}

func prepareBaselineTar(srcPath, dstTarPath string) (NormalizeResult, error) {
	low := strings.ToLower(srcPath)
	switch {
	case strings.HasSuffix(low, ".tar.zst"):
		return DecompressTarZstdToFile(srcPath, dstTarPath)
	case strings.HasSuffix(low, ".tar"):
		if err := copyRegularFile(srcPath, dstTarPath, 0o600); err != nil {
			return NormalizeResult{}, err
		}
		sha, sz, err := FileSHA256(dstTarPath)
		if err != nil {
			return NormalizeResult{}, err
		}
		return NormalizeResult{SHA256: sha, Size: sz}, nil
	default:
		return NormalizeToTarFile(srcPath, dstTarPath)
	}
}

func joinArtifactURL(baseURL, fileName string) string {
	escaped := url.PathEscape(fileName)
	if baseURL == "" {
		return escaped
	}
	return baseURL + "/" + escaped
}

func writePublicJSON(path string, v any) error {
	store := jsonstore.New(jsonstore.Options[any]{
		Path:   path,
		Indent: true,
	})
	if err := store.Save(v); err != nil {
		return err
	}
	return os.Chmod(path, 0o644)
}

// WritePrivateKeyFile 将 Base64 私钥通过 atomicfile 以 0600 权限安全原子写入目标路径。
func WritePrivateKeyFile(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.WritePrivate(path, content)
}
