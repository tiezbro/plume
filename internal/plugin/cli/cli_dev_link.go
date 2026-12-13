// cli_dev_link.go 实现 plume-plugin 的 dev（构建+校验+原子安装+DevMode 信任登记+可选监听热重载）与 link 子命令。
package plugincli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"plume/internal/infra/platform"
	"plume/internal/plugin/host/trust"
)

func cmdLink(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("link", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDir := fs.String("data-dir", platform.DefaultDataDir(), "Plume data directory")
	binPath := fs.String("bin", "", "explicit path to plume-plugin executable")
	if err := fs.Parse(args); err != nil {
		return err
	}
	shimPath, err := platform.EnsureCLILink(*dataDir, *binPath)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "已生成命令入口：%s\n", shimPath)
	if fs.NArg() > 0 {
		if absPlugin, err := filepath.Abs(fs.Arg(0)); err == nil {
			fmt.Fprintf(stdout, "开发加载方式：export PLUME_PLUGIN_PATHS=%q\n", absPlugin)
		}
	}
	return nil
}

func cmdDev(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("dev", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDir := fs.String("data-dir", platform.DefaultDataDir(), "Plume data directory")
	once := fs.Bool("once", false, "build, check, install and register DevMode trust once then exit")
	interval := fs.Duration("interval", time.Second, "polling interval for file changes when watching")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *interval <= 0 {
		return errors.New("--interval 必须大于 0")
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}

	destDir, err := devSyncOnce(absDir, *dataDir, stdout, stderr)
	if err != nil {
		return err
	}
	if *once {
		return nil
	}

	fmt.Fprintf(stdout, "开发监听已启动（每 %s 轮询 %s 变更，热更新目标：%s，Ctrl+C 退出）\n", *interval, absDir, destDir)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	lastFP, err := computeDevWatchFingerprint(absDir)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			curFP, fpErr := computeDevWatchFingerprint(absDir)
			if fpErr != nil {
				fmt.Fprintf(stderr, "dev 监听扫描失败：%v\n", fpErr)
				continue
			}
			if curFP == lastFP {
				continue
			}
			if _, syncErr := devSyncOnce(absDir, *dataDir, stdout, stderr); syncErr != nil {
				fmt.Fprintf(stderr, "dev 热重载失败：%v\n", syncErr)
			}
			// 重建后刷新快照指纹，避免自身更新 manifest.json 触发循环重建。
			if refreshed, rerr := computeDevWatchFingerprint(absDir); rerr == nil {
				lastFP = refreshed
			} else {
				lastFP = curFP
			}
		}
	}
}

func devSyncOnce(absDir, dataDir string, stdout, stderr io.Writer) (string, error) {
	if err := cmdBuild([]string{absDir}, stdout, stderr); err != nil {
		return "", err
	}
	sum, err := checkPluginDir(absDir, false)
	if err != nil {
		return "", err
	}
	destDir, _, err := installPluginDir(absDir, dataDir)
	if err != nil {
		return "", err
	}

	cleanDataDir := strings.TrimSpace(dataDir)
	if cleanDataDir == "" {
		cleanDataDir = platform.DefaultDataDir()
	}
	trustPath := filepath.Join(filepath.Clean(cleanDataDir), "trusted-local.json")
	store, err := trust.OpenLocalTrustStore(trustPath)
	if err != nil {
		return "", fmt.Errorf("打开本机信任表 %s 失败：%w", trustPath, err)
	}
	grantedCaps := make([]string, 0, len(sum.Manifest.Capabilities))
	for _, cg := range sum.Manifest.Capabilities {
		grantedCaps = append(grantedCaps, string(cg.Name))
	}
	sort.Strings(grantedCaps)

	rec := trust.LocalTrustRecord{
		PluginID:       sum.Manifest.ID,
		OriginDir:      destDir,
		ManifestSHA256: sum.ManifestSHA256,
		ArtifactSHA256: sum.ArtifactSHA256,
		UIAssetsDigest: sum.UIAssetsDigest,
		DevMode:        true,
		GrantedCaps:    grantedCaps,
	}
	if err := store.Approve(rec); err != nil {
		return "", fmt.Errorf("写入本机开发信任记录失败：%w", err)
	}
	fmt.Fprintf(stdout, "DEV 已安装 %s@%s 至 %s 并登记 DevMode 信任（%s）\n",
		sum.Manifest.ID, sum.Manifest.Version, destDir, trustPath)
	return destDir, nil
}

func computeDevWatchFingerprint(rootDir string) (string, error) {
	var lines []string
	err := filepath.WalkDir(rootDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == rootDir {
			return nil
		}
		rel, err := filepath.Rel(rootDir, path)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		top := strings.SplitN(slash, "/", 2)[0]
		if d.IsDir() {
			if top == ".git" || top == "release" || top == "node_modules" || top == "bin" || strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if slash == "dist/build.json" || d.Name() == ".DS_Store" || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		lines = append(lines, slash+"|"+strconv.FormatInt(info.Size(), 10)+"|"+strconv.FormatInt(info.ModTime().UnixNano(), 10))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, line := range lines {
		_, _ = h.Write([]byte(line))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
