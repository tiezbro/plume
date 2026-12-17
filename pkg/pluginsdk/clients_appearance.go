// clients_appearance.go 提供 Plume v2.5 宿主外观读写能力（appearance.read / appearance.write）的强类型 SDK 客户端。
package pluginsdk

import (
	"context"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// AppearanceClient 封装向宿主发起外观状态读取、运行期色板覆写、静态皮肤切换、全局壁纸/磨砂与系统主题切换的能力调用。
type AppearanceClient struct {
	host *Host
}

// State 读取脱敏后的当前宿主外观快照（系统明暗源、生效皮肤覆写、全局壁纸引用、磨砂强度与第三方静态皮肤摘要）。
func (c *AppearanceClient) State(ctx context.Context) (pluginapi.AppearanceStateResponse, error) {
	var resp pluginapi.AppearanceStateResponse
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapAppearanceRead, pluginapi.AppearanceActionGetState, "", "", nil, &resp)
	return resp, err
}

// ListStaticSkins 读取宿主静态注册表中全部第三方 uiSlots[kind="skin"] 只读皮肤摘要。
func (c *AppearanceClient) ListStaticSkins(ctx context.Context) ([]pluginapi.AppearanceStaticSkinSummary, error) {
	var resp pluginapi.AppearanceListStaticSkinsResponse
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapAppearanceRead, pluginapi.AppearanceActionListStaticSkins, "", "", nil, &resp)
	return resp.StaticSkins, err
}

// ApplyOverride 提交并持久化当前插件的运行期外观覆写，返回提交后的最新宿主外观快照。
func (c *AppearanceClient) ApplyOverride(ctx context.Context, req pluginapi.AppearanceOverrideRequest) (pluginapi.AppearanceStateResponse, error) {
	var resp pluginapi.AppearanceStateResponse
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionApplyOverride, "", "", req, &resp)
	return resp, err
}

// ClearOverride 撤下当前生效的外观覆写并恢复宿主默认主题色，返回最新宿主外观快照。
func (c *AppearanceClient) ClearOverride(ctx context.Context, req pluginapi.AppearanceClearOverrideRequest) (pluginapi.AppearanceStateResponse, error) {
	var resp pluginapi.AppearanceStateResponse
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionClearOverride, "", "", req, &resp)
	return resp, err
}

// SelectStaticSkin 激活宿主静态皮肤注册表中的指定第三方静态皮肤 ID，返回最新宿主外观快照。
func (c *AppearanceClient) SelectStaticSkin(ctx context.Context, req pluginapi.AppearanceSelectStaticSkinRequest) (pluginapi.AppearanceStateResponse, error) {
	var resp pluginapi.AppearanceStateResponse
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSelectStaticSkin, "", "", req, &resp)
	return resp, err
}

// SetBackdrop 设置或清除宿主全局背景图配置（支持已暂存 uiAssets 路径或宿主颁发的 ImageRef），返回最新宿主外观快照。
func (c *AppearanceClient) SetBackdrop(ctx context.Context, req pluginapi.AppearanceBackdropRequest) (pluginapi.AppearanceStateResponse, error) {
	var resp pluginapi.AppearanceStateResponse
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSetBackdrop, "", "", req, &resp)
	return resp, err
}

// SetGrain 设置宿主全局窗口磨砂胶片颗粒强度（""、"subtle"、"medium"、"strong"），返回最新宿主外观快照。
func (c *AppearanceClient) SetGrain(ctx context.Context, req pluginapi.AppearanceGrainRequest) (pluginapi.AppearanceStateResponse, error) {
	var resp pluginapi.AppearanceStateResponse
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSetGrain, "", "", req, &resp)
	return resp, err
}

// SetSystemTheme 切换宿主系统主题源（"system"、"light"、"dark"），须携带有效短期手势令牌，返回最新宿主外观快照。
func (c *AppearanceClient) SetSystemTheme(ctx context.Context, req pluginapi.AppearanceSystemThemeRequest) (pluginapi.AppearanceStateResponse, error) {
	var resp pluginapi.AppearanceStateResponse
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapAppearanceWrite, pluginapi.AppearanceActionSetSystemTheme, "", "", req, &resp)
	return resp, err
}
