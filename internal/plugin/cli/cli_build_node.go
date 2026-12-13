// cli_build_node.go 实现 plume-plugin build 命令分发、Node 轨道单文件校验/esbuild 打包与 ui/ 静态资产扫描回写。
package plugincli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/trust"
)

type buildMetaFile struct {
	SDKVersion string `json:"sdkVersion"`
	Runtime    string `json:"runtime"`
	Target     string `json:"target"`
	Artifact   string `json:"artifact"`
	SHA256     string `json:"sha256,omitempty"`
	BuiltAt    string `json:"builtAt"`
}

func marshalBuildMeta(meta buildMetaFile) ([]byte, error) {
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func cmdBuild(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	goos := fs.String("os", runtime.GOOS, "target GOOS (native-bin only)")
	goarch := fs.String("arch", runtime.GOARCH, "target GOARCH (native-bin only)")
	sdkVer := fs.String("sdk-version", DefaultSDKVersion, "recorded SDK version in dist/build.json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}

	targetOS := strings.TrimSpace(*goos)
	targetArch := strings.TrimSpace(*goarch)
	target := targetOS + "-" + targetArch
	if !isAllowedBuildTarget(target) {
		return fmt.Errorf("不支持的目标平台 %q（仅允许 darwin/linux/windows × amd64/arm64）", target)
	}
	sdkVersion := strings.TrimSpace(*sdkVer)
	if sdkVersion == "" {
		sdkVersion = DefaultSDKVersion
	}

	m, _, err := readManifestFromDir(absDir)
	if err != nil {
		return err
	}
	switch m.Runtime {
	case pluginapi.RuntimeNode:
		return buildNodePlugin(absDir, m, sdkVersion, stdout, stderr)
	case pluginapi.RuntimeNativeBin:
		return buildNativeBinPlugin(absDir, m, targetOS, targetArch, sdkVersion, stdout, stderr)
	default:
		return fmt.Errorf("不支持的插件运行轨道 %q", m.Runtime)
	}
}

func buildNodePlugin(absDir string, m pluginapi.Manifest, sdkVersion string, stdout, stderr io.Writer) error {
	artPath := "dist/index.mjs"
	if existing, ok := m.Artifacts["any"]; ok &&
		pluginapi.IsSafeRelativePath(existing.Path) &&
		strings.HasPrefix(existing.Path, "dist/") &&
		strings.HasSuffix(existing.Path, ".mjs") {
		artPath = existing.Path
	}
	if err := tryBundleNodeTS(absDir, artPath); err != nil {
		return err
	}
	if err := verifyNodeDistClean(absDir); err != nil {
		return err
	}
	if err := trust.CheckArtifactPathNoSymlink(absDir, artPath); err != nil {
		return fmt.Errorf("Node 产物 %s 校验失败（请确认已生成单文件 ESM 产物）：%w", artPath, err)
	}
	fullArt := filepath.Join(absDir, filepath.FromSlash(artPath))
	sha, size, err := fileSHA256AndSize(fullArt)
	if err != nil {
		return fmt.Errorf("读取 Node 产物 %s 失败：%w", artPath, err)
	}
	if size < 1 || size > pluginapi.MaxNodeBundleBytes {
		return fmt.Errorf("Node 产物 %s 大小越界：%d 字节（允许 1..%d）", artPath, size, pluginapi.MaxNodeBundleBytes)
	}
	rawBundle, err := os.ReadFile(fullArt)
	if err != nil {
		return err
	}
	if err := validateNodeBundleContent(rawBundle); err != nil {
		return err
	}

	uiAssets, err := scanUIAssets(absDir)
	if err != nil {
		return err
	}
	m.Artifacts = map[string]pluginapi.Artifact{
		"any": {Path: artPath, SHA256: sha, Size: size},
	}
	m.UIAssets = uiAssets
	if err := writeUpdatedManifestAndBuildMeta(absDir, m, buildMetaFile{
		SDKVersion: sdkVersion,
		Runtime:    string(pluginapi.RuntimeNode),
		Target:     "any",
		Artifact:   artPath,
		SHA256:     sha,
		BuiltAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "已构建 node -> %s (sha256=%s, uiAssets=%d)\n", artPath, sha[:16], len(uiAssets))
	return nil
}

func writeUpdatedManifestAndBuildMeta(absDir string, m pluginapi.Manifest, meta buildMetaFile) error {
	if err := m.Validate(); err != nil {
		return fmt.Errorf("更新后的 manifest.json 未通过规范校验：%w", err)
	}
	updatedManifest, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	updatedManifest = append(updatedManifest, '\n')
	if err := writeFileAtomic(filepath.Join(absDir, "manifest.json"), updatedManifest, 0o600); err != nil {
		return err
	}
	metaRaw, err := marshalBuildMeta(meta)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(absDir, "dist", "build.json"), metaRaw, 0o600)
}

func tryBundleNodeTS(absDir, artPath string) error {
	entryPath := filepath.Join(absDir, "src", "index.ts")
	info, err := os.Lstat(entryPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("src/index.ts 必须是普通非符号链接文件")
	}

	outPath := filepath.Join(absDir, filepath.FromSlash(artPath))
	// 编译结果先留在内存，语法错误或依赖缺失时必须保留上一份产物与清单，并向调用者返回失败。
	result := api.Build(api.BuildOptions{
		AbsWorkingDir: absDir,
		EntryPoints:   []string{"src/index.ts"},
		Bundle:        true,
		Format:        api.FormatESModule,
		Platform:      api.PlatformNode,
		Engines:       []api.Engine{{Name: api.EngineNode, Version: "22"}},
		Outfile:       outPath,
		Write:         false,
		LogLevel:      api.LogLevelSilent,
	})
	if len(result.Errors) > 0 {
		messages := api.FormatMessages(result.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage, Color: false})
		return fmt.Errorf("esbuild 打包 src/index.ts 失败：%s", strings.Join(messages, "\n"))
	}
	if len(result.OutputFiles) != 1 {
		return errors.New("esbuild 必须生成单文件 ESM 产物")
	}
	if err := validateNodeBundleContent(result.OutputFiles[0].Contents); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(outPath, result.OutputFiles[0].Contents, 0o600)
}

func verifyNodeDistClean(absDir string) error {
	distDir := filepath.Join(absDir, "dist")
	info, err := os.Lstat(distDir)
	if err != nil {
		if os.IsNotExist(err) {
			return errors.New("缺少 dist/ 目录与单文件 ESM 产物")
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("dist 必须是普通非符号链接目录")
	}
	return filepath.WalkDir(distDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || path == distDir {
			return walkErr
		}
		rel, err := filepath.Rel(absDir, path)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("dist 目录禁止包含符号链接：%s", slash)
		}
		if d.IsDir() && d.Name() == "node_modules" {
			return fmt.Errorf("dist 目录禁止引入散落 node_modules：%s", slash)
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".node") {
			return fmt.Errorf("dist 目录禁止包含原生 .node 扩展：%s", slash)
		}
		return nil
	})
}

func validateNodeBundleContent(raw []byte) error {
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, "import") && !strings.Contains(line, "require") {
			continue
		}
		if strings.Contains(line, "node_modules/") {
			return errors.New("dist/index.mjs 禁止引入散落 node_modules 路径，请打包为单文件 ESM")
		}
		if strings.Contains(line, `.node"`) || strings.Contains(line, `.node'`) {
			return errors.New("dist/index.mjs 禁止加载 C++ 原生 .node 扩展")
		}
	}
	return nil
}

func scanUIAssets(absDir string) ([]pluginapi.AssetDigest, error) {
	uiRoot := filepath.Join(absDir, "ui")
	info, err := os.Lstat(uiRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, errors.New("ui 必须是普通非符号链接目录")
	}

	var assets []pluginapi.AssetDigest
	var totalBytes int64
	err = filepath.WalkDir(uiRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || path == uiRoot {
			return walkErr
		}
		relFromUI, err := filepath.Rel(uiRoot, path)
		if err != nil {
			return err
		}
		slash := "ui/" + filepath.ToSlash(relFromUI)
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("ui 目录禁止包含符号链接：%s", slash)
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == ".DS_Store" {
			return nil
		}
		if !d.Type().IsRegular() || !pluginapi.IsSafeRelativePath(slash) {
			return fmt.Errorf("ui 目录存在非法资源：%s", slash)
		}
		sha, size, err := fileSHA256AndSize(path)
		if err != nil {
			return err
		}
		totalBytes += size
		if totalBytes > pluginapi.MaxUIAssetsTotalBytes {
			return errors.New("ui 静态资源总大小超过 32 MiB 上限")
		}
		assets = append(assets, pluginapi.AssetDigest{Path: slash, SHA256: sha, Size: size})
		if len(assets) > pluginapi.MaxUIAssetsPerManifest {
			return fmt.Errorf("ui 静态资源文件数超过 %d 上限", pluginapi.MaxUIAssetsPerManifest)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Path < assets[j].Path })
	return assets, nil
}
