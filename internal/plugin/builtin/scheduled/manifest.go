// manifest.go 提供定时任务纯契约插件的发行身份参数化 v2 清单构建入口。
package scheduled

import (
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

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

// BuildManifest 基于发行身份构建完整的 v2 插件清单（原生独立页由宿主按静态键绑定，不声明 HTML Entry 或 UIAssets）。
func BuildManifest(id pluginapi.Identity) (pluginapi.Manifest, error) {
	norm := normalizeIdentity(id)
	m := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              norm.ID,
		Version:         norm.Version,
		DisplayName:     "定时任务",
		Description:     "定时自动发起新会话执行提示词，支持每日固定时刻与间隔分钟调度、启动补跑一次、失败提醒与独立管理页。",
		API:             norm.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation: pluginapi.ActivationSpec{
			Mode: pluginapi.ActivationOnStartup,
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
	return m, nil
}
