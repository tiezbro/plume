// main.go 实现 otagen 命令行工具入口，支持 keygen、pubkey、package、release 与 verify 五个发版子命令。
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"plume/internal/infra/platform/ota"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "otagen: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("missing subcommand (expected: keygen | pubkey | package | release | verify)")
	}
	switch args[0] {
	case "keygen":
		return runKeygen(args[1:], stdout)
	case "pubkey":
		return runPubkey(args[1:], stdout)
	case "package":
		return runPackage(args[1:], stdout)
	case "release":
		return runRelease(args[1:], stdout)
	case "verify":
		return runVerify(args[1:], stdout)
	case "-h", "--help", "help":
		printUsage(stdout)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Plume OTA 发版工具 (otagen)")
	fmt.Fprintln(w, "用法:")
	fmt.Fprintln(w, "  otagen keygen  [-out-priv path] [-out-pub path]")
	fmt.Fprintln(w, "  otagen pubkey  [-priv-file path]            (默认读取 PLUME_UPDATER_PRIVATE_KEY / MYGO_UPDATER_PRIVATE_KEY)")
	fmt.Fprintln(w, "  otagen package -src path -out archive.tar.zst")
	fmt.Fprintln(w, "  otagen release -version v0.1.1 -os darwin -arch arm64 -src Plume.app -out-dir dist \\")
	fmt.Fprintln(w, "                 [-base-url https://...] [-channel stable] [-notes-file CHANGELOG.md] \\")
	fmt.Fprintln(w, "                 [-prev 0.1.0=/path/to/old.tar.zst ...] [-github-repo wJiaaa/plume -prev-count 3]")
	fmt.Fprintln(w, "  otagen verify  -manifest update.json -pub <base64> [-old baseline] [-patch file.patch] [-out-dir dir]")
}

func runKeygen(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	outPriv := fs.String("out-priv", "", "将 Ed25519 私钥 Base64 写入指定路径（权限 0600）")
	outPub := fs.String("out-pub", "", "将 Ed25519 公钥 Base64 写入指定路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, _, pubB64, privB64, err := ota.GenerateKeyPair()
	if err != nil {
		return err
	}
	if *outPriv != "" {
		if err := ota.WritePrivateKeyFile(*outPriv, []byte(privB64+"\n")); err != nil {
			return fmt.Errorf("write private key file: %w", err)
		}
	}
	if *outPub != "" {
		if err := ota.WritePrivateKeyFile(*outPub, []byte(pubB64+"\n")); err != nil {
			return fmt.Errorf("write public key file: %w", err)
		}
		if err := os.Chmod(*outPub, 0o644); err != nil {
			return fmt.Errorf("chmod public key file: %w", err)
		}
	}
	if *outPriv == "" && *outPub == "" {
		fmt.Fprintf(stdout, "PUBLIC_KEY=%s\nPRIVATE_KEY=%s\n", pubB64, privB64)
		return nil
	}
	fmt.Fprintf(stdout, "PUBLIC_KEY=%s\n", pubB64)
	return nil
}

func runPubkey(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("pubkey", flag.ContinueOnError)
	privFile := fs.String("priv-file", "", "Ed25519 私钥 Base64 文件路径（留空则读取环境变量）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	priv, err := loadPrivateKey(*privFile)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	fmt.Fprintln(stdout, base64.StdEncoding.EncodeToString(pub))
	return nil
}

func runPackage(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("package", flag.ContinueOnError)
	srcPath := fs.String("src", "", "待打包的最终定型应用目录或单文件二进制")
	outPath := fs.String("out", "", "输出 .tar.zst 归档路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*srcPath) == "" || strings.TrimSpace(*outPath) == "" {
		return errors.New("package requires -src and -out")
	}
	canonical, compressed, err := ota.WriteDeterministicTarZstdFile(*srcPath, *outPath)
	if err != nil {
		return err
	}
	summary := map[string]any{
		"archive":          *outPath,
		"archive_size":     compressed.Size,
		"archive_sha256":   compressed.SHA256,
		"canonical_size":   canonical.Size,
		"canonical_sha256": canonical.SHA256,
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(summary)
}

type prevFlags []ota.PreviousBaseline

func (p *prevFlags) String() string { return "" }

func (p *prevFlags) Set(val string) error {
	ver, path, ok := strings.Cut(strings.TrimSpace(val), "=")
	if !ok || strings.TrimSpace(ver) == "" || strings.TrimSpace(path) == "" {
		return fmt.Errorf("invalid -prev %q (expected <version>=<path>)", val)
	}
	*p = append(*p, ota.PreviousBaseline{
		Version: strings.TrimSpace(ver),
		Path:    strings.TrimSpace(path),
	})
	return nil
}

func runRelease(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("release", flag.ContinueOnError)
	version := fs.String("version", "", "目标版本号（例如 0.1.1 或 v0.1.1）")
	goos := fs.String("os", "", "目标操作系统（darwin / windows / linux）")
	goarch := fs.String("arch", "", "目标架构（arm64 / amd64）")
	channel := fs.String("channel", "stable", "发布通道（stable / beta）")
	srcPath := fs.String("src", "", "最终定型产物路径（.app 目录、Windows 目录、单二进制或 .tar.zst）")
	outDir := fs.String("out-dir", "", "输出目录（写入 .tar.zst、.patch 与 update-*.json）")
	baseURL := fs.String("base-url", "", "产物公开下载基础 URL（不含尾斜杠）")
	notes := fs.String("notes", "", "更新说明 Markdown 文本")
	notesFile := fs.String("notes-file", "", "更新说明 Markdown 文件路径")
	keyID := fs.String("key-id", "plume-ota-v1", "清单记录的签名公钥标识")
	privFile := fs.String("priv-file", "", "Ed25519 私钥 Base64 文件路径（留空读取环境变量）")
	ghRepo := fs.String("github-repo", "", "可选：GitHub 仓库（owner/name），自动拉取最近历史版本作为差分基线")
	prevCount := fs.Int("prev-count", 3, "从 GitHub Releases 自动拉取的历史版本基线数量")
	includePrerelease := fs.Bool("include-prerelease", false, "拉取 GitHub 历史差分基线时同时纳入预发布版本（Preview / beta）")
	ghAPI := fs.String("github-api", "", "可选：覆盖 GitHub API 基础 URL（单测或镜像用）")

	var prevs prevFlags
	fs.Var(&prevs, "prev", "本地历史基线，格式 <version>=<path>，可重复传入")

	if err := fs.Parse(args); err != nil {
		return err
	}

	priv, err := loadPrivateKey(*privFile)
	if err != nil {
		return err
	}

	releaseNotes := *notes
	if releaseNotes == "" && strings.TrimSpace(*notesFile) != "" {
		raw, rerr := os.ReadFile(*notesFile)
		if rerr != nil {
			return fmt.Errorf("read notes file: %w", rerr)
		}
		releaseNotes = strings.TrimSpace(string(raw))
	}

	baselines := append([]ota.PreviousBaseline(nil), prevs...)
	if strings.TrimSpace(*ghRepo) != "" && *prevCount > 0 {
		cacheDir, cerr := os.MkdirTemp("", "plume-ota-gh-bases-*")
		if cerr != nil {
			return fmt.Errorf("create baseline cache dir: %w", cerr)
		}
		defer func() {
			_ = os.RemoveAll(cacheDir)
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		ghToken := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
		if ghToken == "" {
			ghToken = strings.TrimSpace(os.Getenv("GH_TOKEN"))
		}
		fetched, ferr := ota.FetchGitHubPreviousBaselinesWithOptions(ctx, ota.GitHubBaselineOptions{
			Repo:              *ghRepo,
			CurrentVersion:    *version,
			GOOS:              *goos,
			GOARCH:            *goarch,
			Limit:             *prevCount,
			CacheDir:          cacheDir,
			Token:             ghToken,
			APIBaseURL:        *ghAPI,
			IncludePrerelease: *includePrerelease,
		})
		cancel()
		if ferr != nil {
			// 拉取历史基线失败时打印告警并继续产出全量包与签名清单，不阻断发版。
			fmt.Fprintf(os.Stderr, "otagen: warn: fetch github previous baselines failed (%v), continuing without remote deltas\n", ferr)
		} else {
			baselines = append(baselines, fetched...)
		}
	}

	res, err := ota.BuildReleaseArtifacts(ota.ReleaseBuildOptions{
		Version:      *version,
		Channel:      ota.NormalizeChannel(*channel),
		Platform:     *goos,
		Arch:         *goarch,
		ReleaseNotes: releaseNotes,
		KeyID:        *keyID,
		SourcePath:   *srcPath,
		OutputDir:    *outDir,
		BaseURL:      *baseURL,
		PrivateKey:   priv,
		Previous:     baselines,
	})
	if err != nil {
		return err
	}

	type patchReport struct {
		FromVersion  string  `json:"from_version"`
		PatchSize    int64   `json:"patch_size"`
		SavedBytes   int64   `json:"saved_bytes"`
		SavedPercent float64 `json:"saved_percent"`
	}
	patches := make([]patchReport, 0, len(res.Manifest.Patches))
	for _, p := range res.Manifest.Patches {
		saved := res.FullArchiveSize - p.PatchSize
		pct := 0.0
		if res.FullArchiveSize > 0 {
			pct = float64(saved) * 100.0 / float64(res.FullArchiveSize)
		}
		patches = append(patches, patchReport{
			FromVersion:  p.FromVersion,
			PatchSize:    p.PatchSize,
			SavedBytes:   saved,
			SavedPercent: pct,
		})
	}
	report := map[string]any{
		"manifest":          res.ManifestPath,
		"full_archive":      res.FullArchivePath,
		"full_archive_size": res.FullArchiveSize,
		"canonical_size":    res.CanonicalSize,
		"patches":           patches,
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

func runVerify(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	manifestPath := fs.String("manifest", "", "待校验的 update-*.json 清单路径")
	pubB64 := fs.String("pub", "", "Ed25519 公钥 Base64")
	oldPath := fs.String("old", "", "可选：旧版本基线路径（目录、二进制或 .tar.zst），用于端到端增量还原验证")
	patchPath := fs.String("patch", "", "可选：待验证还原的 .patch 文件路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pub, err := ota.ParsePublicKey(*pubB64)
	if err != nil {
		return err
	}
	f, err := os.Open(*manifestPath)
	if err != nil {
		return fmt.Errorf("open manifest: %w", err)
	}
	defer f.Close()
	manifest, err := ota.ParseAndVerifyManifest(f, pub)
	if err != nil {
		return err
	}

	result := map[string]any{
		"manifest_verified": true,
		"version":           manifest.Version,
		"platform":          manifest.Platform,
		"arch":              manifest.Arch,
		"patch_count":       len(manifest.Patches),
	}

	if *oldPath != "" && *patchPath != "" {
		workDir, werr := os.MkdirTemp("", "plume-ota-verify-*")
		if werr != nil {
			return werr
		}
		defer func() {
			_ = os.RemoveAll(workDir)
		}()

		oldTar := filepath.Join(workDir, "old.tar")
		var oldRes ota.NormalizeResult
		if strings.HasSuffix(strings.ToLower(*oldPath), ".tar.zst") {
			oldRes, err = ota.DecompressTarZstdToFile(*oldPath, oldTar)
		} else {
			oldRes, err = ota.NormalizeToTarFile(*oldPath, oldTar)
		}
		if err != nil {
			return fmt.Errorf("prepare old baseline: %w", err)
		}

		var matched *ota.DeltaPatchEntry
		for i := range manifest.Patches {
			if manifest.Patches[i].FromSHA256 == oldRes.SHA256 {
				matched = &manifest.Patches[i]
				break
			}
		}
		if matched == nil {
			return fmt.Errorf("no manifest patch entry matches baseline sha256 %s", oldRes.SHA256)
		}

		synthTar := filepath.Join(workDir, "synthesized.tar")
		targetSig := matched.TargetSig
		if targetSig == "" {
			targetSig = manifest.Full.CanonicalSig
		}
		applied, aerr := ota.ApplyPatchFile(context.Background(), ota.ApplyPatchFileOptions{
			OldPath:        oldTar,
			PatchPath:      *patchPath,
			TargetPath:     synthTar,
			ExpectedOldSHA: matched.FromSHA256,
			PatchSHA256:    matched.PatchSHA256,
			PatchSignature: matched.Signature,
			TargetSHA256:   matched.TargetSHA256,
			TargetSig:      targetSig,
			PublicKey:      pub,
		})
		if aerr != nil {
			return fmt.Errorf("delta verify failed: %w", aerr)
		}
		result["delta_verified"] = true
		result["from_version"] = matched.FromVersion
		result["synthesized_size"] = applied.Size
		result["synthesized_sha256"] = applied.SHA256
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}

func loadPrivateKey(privFile string) (ed25519.PrivateKey, error) {
	if strings.TrimSpace(privFile) != "" {
		raw, err := os.ReadFile(privFile)
		if err != nil {
			return nil, fmt.Errorf("read private key file: %w", err)
		}
		return ota.ParsePrivateKey(string(raw))
	}
	for _, envKey := range []string{"PLUME_UPDATER_PRIVATE_KEY", "MYGO_UPDATER_PRIVATE_KEY"} {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			return ota.ParsePrivateKey(v)
		}
	}
	return nil, errors.New("missing private key (set PLUME_UPDATER_PRIVATE_KEY or pass -priv-file)")
}
