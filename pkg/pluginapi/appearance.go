// appearance.go 定义 Plume v2.5 宿主运行期外观读写能力（appearance.read / appearance.write）的强类型载荷契约。
package pluginapi

// AppearanceActionGetState 等常量定义 appearance.read 与 appearance.write 能力支持的受控动作名。
const (
	AppearanceActionGetState         = "get_state"
	AppearanceActionListStaticSkins  = "list_static_skins"
	AppearanceActionApplyOverride    = "apply_override"
	AppearanceActionClearOverride    = "clear_override"
	AppearanceActionSelectStaticSkin = "select_static_skin"
	AppearanceActionSetBackdrop      = "set_backdrop"
	AppearanceActionSetGrain         = "set_grain"
	AppearanceActionSetSystemTheme   = "set_system_theme"
)

// AppearanceMotionSpec 描述皮肤附带的受控交互动效建议（与 uischema.SkinMotionSpec 同构）。
type AppearanceMotionSpec struct {
	Preset        string `json:"preset"`
	SpeedPercent  *int   `json:"speedPercent,omitempty"`
	SurfaceRhythm string `json:"surfaceRhythm,omitempty"`
}

// AppearanceMarkdownSpec 描述皮肤附带的受控阅读排版建议（与 uischema.SkinMarkdownSpec 同构）。
type AppearanceMarkdownSpec struct {
	Preset        string `json:"preset"`
	InlineStyle   string `json:"inlineStyle,omitempty"`
	InlineTintPct *int   `json:"inlineTintPct,omitempty"`
	CodeStyle     string `json:"codeStyle,omitempty"`
	LineHeightPct *int   `json:"lineHeightPct,omitempty"`
}

// AppearanceBackdropConfig 描述全局背景图或皮肤附带背景图配置。
// 写入时可传插件暂存静态资源路径 AssetPath（位于 uiAssets 白名单）或宿主颁发的不透明 ImageRef；
// 宿主返回的快照中仅包含不透明 ImageRef，绝不暴露宿主机绝对文件路径。
type AppearanceBackdropConfig struct {
	AssetPath string  `json:"assetPath,omitempty"`
	ImageRef  string  `json:"imageRef,omitempty"`
	Fit       string  `json:"fit,omitempty"`
	Opacity   float64 `json:"opacity,omitempty"`
	Filter    string  `json:"filter,omitempty"`
	OnNewChat *bool   `json:"onNewChat,omitempty"`
	InChat    *bool   `json:"inChat,omitempty"`
}

// AppearanceResolvedSkin 描述经由 appearance.write 提交或由 appearance.read 返回的已解析全通道皮肤快照。
type AppearanceResolvedSkin struct {
	ID             string                    `json:"id"`
	Name           string                    `json:"name"`
	Base           string                    `json:"base"`
	Colors         map[string]string         `json:"colors"`
	RadiusBtn      *float32                  `json:"radiusBtn,omitempty"`
	RadiusCard     *float32                  `json:"radiusCard,omitempty"`
	CodeSize       *float32                  `json:"codeSize,omitempty"`
	CodeLineHeight *float32                  `json:"codeLineHeight,omitempty"`
	CodeTrackingEm *float32                  `json:"codeTrackingEm,omitempty"`
	BackdropFrom   string                    `json:"backdropFrom,omitempty"`
	BackdropTo     string                    `json:"backdropTo,omitempty"`
	Background     *AppearanceBackdropConfig `json:"background,omitempty"`
	Motion         *AppearanceMotionSpec     `json:"motion,omitempty"`
	Markdown       *AppearanceMarkdownSpec   `json:"markdown,omitempty"`
}

// AppearanceStaticSkinSummary 描述宿主静态注册表中来自第三方 uiSlots[kind="skin"] 插件的只读皮肤摘要。
type AppearanceStaticSkinSummary struct {
	ID             string                  `json:"id"`
	PluginID       string                  `json:"pluginId"`
	ManifestSkinID string                  `json:"manifestSkinId"`
	Name           string                  `json:"name"`
	Base           string                  `json:"base"`
	Colors         map[string]string       `json:"colors"`
	BackdropFrom   string                  `json:"backdropFrom,omitempty"`
	BackdropTo     string                  `json:"backdropTo,omitempty"`
	Motion         *AppearanceMotionSpec   `json:"motion,omitempty"`
	Markdown       *AppearanceMarkdownSpec `json:"markdown,omitempty"`
}

// AppearanceStateResponse 是 appearance.read/get_state 返回的脱敏宿主外观只读快照。
type AppearanceStateResponse struct {
	ThemeSource    string                        `json:"themeSource"`
	ResolvedDark   bool                          `json:"resolvedDark"`
	Source         string                        `json:"source"`
	OwnerPluginID  string                        `json:"ownerPluginId,omitempty"`
	Revision       uint64                        `json:"revision"`
	ActiveSkin     *AppearanceResolvedSkin       `json:"activeSkin,omitempty"`
	GlobalBackdrop *AppearanceBackdropConfig     `json:"globalBackdrop,omitempty"`
	Grain          string                        `json:"grain,omitempty"`
	StaticSkins    []AppearanceStaticSkinSummary `json:"staticSkins,omitempty"`
}

// AppearanceListStaticSkinsResponse 是 appearance.read/list_static_skins 返回的宿主静态皮肤列表。
type AppearanceListStaticSkinsResponse struct {
	StaticSkins []AppearanceStaticSkinSummary `json:"staticSkins"`
}

// AppearanceOverrideRequest 是 appearance.write/apply_override 请求载荷。
// 跨属主抢占已有其他插件的运行期外观覆写时，必须携带有效的短期用户点击手势令牌。
type AppearanceOverrideRequest struct {
	Skin         AppearanceResolvedSkin `json:"skin"`
	SurfaceID    string                 `json:"surfaceId,omitempty"`
	GestureToken string                 `json:"gestureToken,omitempty"`
}

// AppearanceClearOverrideRequest 是 appearance.write/clear_override 请求载荷。
type AppearanceClearOverrideRequest struct {
	SurfaceID    string `json:"surfaceId,omitempty"`
	GestureToken string `json:"gestureToken,omitempty"`
}

// AppearanceSelectStaticSkinRequest 是 appearance.write/select_static_skin 请求载荷。
type AppearanceSelectStaticSkinRequest struct {
	SkinID       string `json:"skinId"`
	SurfaceID    string `json:"surfaceId,omitempty"`
	GestureToken string `json:"gestureToken,omitempty"`
}

// AppearanceBackdropRequest 是 appearance.write/set_backdrop 请求载荷。
type AppearanceBackdropRequest struct {
	Backdrop     *AppearanceBackdropConfig `json:"backdrop,omitempty"`
	Clear        bool                      `json:"clear,omitempty"`
	SurfaceID    string                    `json:"surfaceId,omitempty"`
	GestureToken string                    `json:"gestureToken,omitempty"`
}

// AppearanceGrainRequest 是 appearance.write/set_grain 请求载荷（""|"subtle"|"medium"|"strong"）。
type AppearanceGrainRequest struct {
	Grain        string `json:"grain"`
	SurfaceID    string `json:"surfaceId,omitempty"`
	GestureToken string `json:"gestureToken,omitempty"`
}

// AppearanceSystemThemeRequest 是 appearance.write/set_system_theme 请求载荷（"system"|"light"|"dark"）。
// 该操作会修改全局系统主题偏好并撤下冲突皮肤覆写，必须携带有效短期手势令牌。
type AppearanceSystemThemeRequest struct {
	ThemeSource  string `json:"themeSource"`
	SurfaceID    string `json:"surfaceId,omitempty"`
	GestureToken string `json:"gestureToken"`
}
