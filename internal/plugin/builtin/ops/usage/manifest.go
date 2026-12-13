// manifest.go 嵌入隔离统计页静态资源并提供发行身份参数化的 v2 清单构造与 SHA-256 资产清单计算。
package usage

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

//go:embed ui/*
var embeddedUI embed.FS

// UIFiles 返回嵌入的只读隔离统计页文件系统（根下含 ui/index.html、ui/styles.css、ui/app.js）。
func UIFiles() fs.FS {
	return embeddedUI
}

// normalizeIdentity 对缺省的发行身份字段补齐默认内置 ID、版本与 v2.2 协议范围。
func normalizeIdentity(id pluginapi.Identity) pluginapi.Identity {
	if strings.TrimSpace(id.ID) == "" {
		id.ID = PluginID
	}
	if strings.TrimSpace(id.Version) == "" {
		id.Version = DefaultVersion
	}
	if id.API == (pluginapi.VersionRange{}) {
		id.API = pluginapi.V2_2Range
	}
	return id
}

// BuildManifest 基于发行身份与嵌入静态资源自动构建完整的 v2 插件清单与只读 fs.FS。
// UISlotSettings 不设置 SettingsNavGroup，确保仅由固定设置路由 SecUsage 挂载，不在侧栏重复出现。
func BuildManifest(id pluginapi.Identity) (pluginapi.Manifest, fs.FS, error) {
	norm := normalizeIdentity(id)
	assets, err := computeEmbeddedUIAssets(embeddedUI)
	if err != nil {
		return pluginapi.Manifest{}, nil, err
	}
	m := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              norm.ID,
		Version:         norm.Version,
		DisplayName:     "使用统计",
		Description:     "按区间、供应商与模型多维分析 Token、费用、缓存命中率、吐字速度、耗时构成与 53 周热力图。",
		API:             norm.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		UIAssets:        assets,
		Activation: pluginapi.ActivationSpec{
			Mode: pluginapi.ActivationOnDemand,
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapUsageScan},
			{Name: pluginapi.CapSessionsRead},
			{Name: pluginapi.CapFilesExport},
			{Name: pluginapi.CapUIHostAction},
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:  pluginapi.UISlotSettings,
				ID:    SettingsSlotID,
				Title: "使用统计",
				Entry: SettingsSlotEntry,
				Icon:  "bar-chart",
			},
		},
	}
	return m, embeddedUI, nil
}

func computeEmbeddedUIAssets(fsys fs.FS) ([]pluginapi.AssetDigest, error) {
	var assets []pluginapi.AssetDigest
	err := fs.WalkDir(fsys, "ui", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		f, err := fsys.Open(p)
		if err != nil {
			return fmt.Errorf("open ui asset %q: %w", p, err)
		}
		defer func() {
			// 只读嵌入资源句柄关闭失败不影响已计算的完整性摘要。
			_ = f.Close()
		}()
		h := sha256.New()
		n, err := io.Copy(h, f)
		if err != nil {
			return fmt.Errorf("hash ui asset %q: %w", p, err)
		}
		assets = append(assets, pluginapi.AssetDigest{
			Path:   p,
			SHA256: hex.EncodeToString(h.Sum(nil)),
			Size:   n,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Path < assets[j].Path })
	return assets, nil
}
