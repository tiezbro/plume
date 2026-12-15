// engines_binary_digest.go 复用 procstdio 共享路径解析（含单飞登录 PATH、nvm/fnm/mise/volta/bun/cargo 与 SearchHints）计算 cliBinaryStatDigest（零子进程）。
package extproviders

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/runtime/procstdio"
)

// computeCLIBinaryStatDigest 对声明的 binaries + SearchHints 经 procstdio.ResolveBinaryInEnv 计算 (resolvedPath, fingerprint) 摘要。
// 全程不拉起任何 CLI 子进程，确保缓存指纹与 procstdio 运行期解析路径严格一致。
func computeCLIBinaryStatDigest(binaries []string, hints []pluginapi.BinarySearchHint, goos string, env map[string]string) string {
	cleanBins := normalizeDigestBinaries(binaries)
	if len(cleanBins) == 0 {
		return engineCatalogNoBinaryDigest
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	if env == nil {
		env = procstdio.DefaultSearchEnv()
	}

	h := sha256.New()
	for _, bin := range cleanBins {
		res, err := procstdio.ResolveBinaryInEnv(bin, goos, env, hints)
		if err == nil && res.Found {
			fmt.Fprintf(h, "%s\x00%s\x00%s\n", bin, res.Path, res.Fingerprint)
		} else {
			fmt.Fprintf(h, "%s\x00missing\x000:0\n", bin)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func normalizeDigestBinaries(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, b := range raw {
		clean := strings.TrimSpace(b)
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, clean)
	}
	slices.Sort(out)
	return out
}
