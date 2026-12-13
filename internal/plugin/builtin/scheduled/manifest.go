// manifest.go 嵌入定时任务独立页静态资源并提供发行身份参数化的 v2 清单构建与 SHA-256 资产校验计算。
package scheduled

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

// UIFiles 返回嵌入的只读定时任务管理页静态文件系统（根下含 ui/index.html、ui/styles.css、ui/app.js）。
func UIFiles() fs.FS {
	return embeddedUI
}

// normalizeIdentity 对缺省的发行身份字段补齐默认内置 ID、版本与 v2.2 协议范围。
// 非空字段原样保留，确保外部非保留发行身份可零源码改动独立运行。
func normalizeIdentity(id pluginapi.Identity) pluginapi.Identity {
	id.ID = strings.TrimSpace(id.ID)
	if id.ID == "" {
		id.ID = PluginID
	}
	id.Version = strings.TrimSpace(id.Version)
	if id.Version == "" {
		id.Version = DefaultVersion
	}
	if id.API == (pluginapi.VersionRange{}) {
		id.API = pluginapi.V2_2Range
	}
	return id
}

// BuildManifest 基于发行身份与嵌入静态资源自动构建完整的 v2 插件清单与只读 fs.FS。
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
		DisplayName:     "定时任务",
		Description:     "定时自动发起新会话执行提示词，支持每日固定时刻与间隔分钟调度、启动补跑一次、失败提醒与独立管理页。",
		API:             norm.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		UIAssets:        assets,
		Activation: pluginapi.ActivationSpec{
			Mode: pluginapi.ActivationOnDemand,
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapWakeupsSchedule,
				Reason: "Manage persistent scheduled tasks, trigger immediate runs, and check due catch-up tasks",
			},
			{
				Name:   pluginapi.CapSessionsRead,
				Reason: "Check recent run session existence and status for scheduled tasks",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish composer-above failure alert banner and native settings overview",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Update scheduled page failure badge, open scheduled page or sessions, and show notifications",
			},
		},
		Events: []pluginapi.EventHook{
			pluginapi.EventTurnFinished,
			pluginapi.EventSessionDeleted,
			pluginapi.EventSessionOpened,
		},
		Commands: buildCommandDecls(pluginapi.LocaleZhHans, nil),
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:  pluginapi.UISlotPage,
				ID:    RailPageID,
				Title: "定时任务",
				Entry: PageSlotEntry,
				Icon:  "clock",
				Order: pageOrder,
			},
			{
				Kind:  pluginapi.UISlotNativeSettings,
				ID:    SettingsSlotID,
				Title: "定时任务",
				Icon:  "clock",
				Order: pageOrder,
			},
			{
				Kind:  pluginapi.UISlotComposerAbove,
				ID:    AlertSlotID,
				Title: "定时任务状态",
				Icon:  "clock",
				Order: pageOrder,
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
