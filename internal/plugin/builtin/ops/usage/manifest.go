// manifest.go 提供使用统计纯契约插件的发行身份参数化 v2 清单构造入口。
package usage

import (
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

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

// BuildManifest 基于发行身份构建完整的 v2 插件清单（原生设置视图由宿主按静态键绑定，不声明 HTML Entry 或 UIAssets）。
// UISlotSettings 不设置 SettingsNavGroup，确保仅由固定设置路由 SecUsage 挂载，不在侧栏重复出现。
func BuildManifest(id pluginapi.Identity) (pluginapi.Manifest, error) {
	norm := normalizeIdentity(id)
	m := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              norm.ID,
		Version:         norm.Version,
		DisplayName:     "使用统计",
		Description:     "按区间、供应商与模型多维分析 Token、费用、缓存命中率、吐字速度、耗时构成与 53 周热力图。",
		API:             norm.API,
		Runtime:         pluginapi.RuntimeNativeBin,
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
				Icon:  "bar-chart",
			},
		},
	}
	return m, nil
}
