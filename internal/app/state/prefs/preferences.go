// preferences.go 定义用户偏好持久化结构体、默认值、读写入口与核心偏好访问器。
package prefs

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/egoist/mygo"

	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	storageprefs "plume/internal/infra/storage/prefs"
	"plume/internal/ui/engines/markdown/syntax"
)

// Preferences 是界面上用户选择的持久化偏好，存在数据目录的 preferences.json（全字段单轨存储）。
type Preferences struct {
	// Theme 是 mygo.ThemeSource 的取值：system、light、dark。
	Theme string `json:"theme"`
	// LightAccentColor / DarkAccentColor 及浅/深背景与前景色均为可选 #RRGGBB 自定义色值。
	LightAccentColor string `json:"lightAccentColor,omitempty"`
	DarkAccentColor  string `json:"darkAccentColor,omitempty"`
	LightBackground  string `json:"lightBackground,omitempty"`
	LightForeground  string `json:"lightForeground,omitempty"`
	DarkBackground   string `json:"darkBackground,omitempty"`
	DarkForeground   string `json:"darkForeground,omitempty"`
	// LightUIFont / DarkUIFont / CodeFont 为浅/深模式独立界面字体栈与代码字体栈（空表示跟随系统默认）。
	LightUIFont string `json:"lightUiFont,omitempty"`
	DarkUIFont  string `json:"darkUiFont,omitempty"`
	CodeFont    string `json:"codeFont,omitempty"`
	// LightContrast / DarkContrast 为浅/深模式独立界面层级对比度（0.0–1.0），nil 表示默认 0.6。
	LightContrast *float64 `json:"lightContrast,omitempty"`
	DarkContrast  *float64 `json:"darkContrast,omitempty"`
	// UsePointerCursor 控制悬停按钮与可交互控件时是否使用手型指针光标（缺省 nil 表示关闭，对齐 Electron）。
	UsePointerCursor *bool `json:"usePointerCursor,omitempty"`
	// FontSize 基准正文字号（11–20），0 表示默认 14。
	FontSize int `json:"fontSize,omitempty"`
	// WideChat 为真时对话列放宽到 1120px（标准 864px）。
	WideChat bool `json:"wideChat,omitempty"`
	// TodoPosition 控制待办清单显示位置："corner"（默认，右上角浮卡且窄屏回落输入框上方）或 "transcript"（嵌进消息流末尾）。
	TodoPosition string `json:"todoPosition,omitempty"`
	// DiffMarkers 控制差异标记样式："color"（默认色条）或 "symbols"（+/- 符号）。
	DiffMarkers string `json:"diffMarkers,omitempty"`
	// CodeLightTheme / CodeDarkTheme 分别控制浅色与深色模式的代码高亮主题 id。
	CodeLightTheme string `json:"codeLightTheme,omitempty"`
	CodeDarkTheme  string `json:"codeDarkTheme,omitempty"`
	// CodeFontSize 是代码块字号（10–20），0 表示默认 13。
	CodeFontSize int `json:"codeFontSize,omitempty"`
	// CodeLineHeight 是代码块与编辑器行高倍数（1.0–3.0），0 表示默认 1.6。
	CodeLineHeight float32 `json:"codeLineHeight,omitempty"`
	// CodeLetterSpacing 是代码块与编辑器字符间距（单位 em，范围 -0.05 到 0.20，默认 0）。
	CodeLetterSpacing float32 `json:"codeLetterSpacing,omitempty"`
	// InlineCodeBorder 控制行内代码是否显示细描边（缺省 nil 表示关闭）。
	InlineCodeBorder *bool `json:"inlineCodeBorder,omitempty"`
	// InlineCodeMode 控制行内代码配色来源："app"（默认）、"syntax"、"custom"。
	InlineCodeMode    string `json:"inlineCodeMode,omitempty"`
	InlineCodeLightBg string `json:"inlineCodeLightBg,omitempty"`
	InlineCodeLightFg string `json:"inlineCodeLightFg,omitempty"`
	InlineCodeDarkBg  string `json:"inlineCodeDarkBg,omitempty"`
	InlineCodeDarkFg  string `json:"inlineCodeDarkFg,omitempty"`
	// RunningIndicator 控制侧栏运行状态记号："breathe"（默认）或 "spinner"。
	RunningIndicator string `json:"runningIndicator,omitempty"`
	// ReduceMotion 三态偏好："system"（默认）、"on"、"off"。
	ReduceMotion string `json:"reduceMotion,omitempty"`
	// InteractionMotion 保存全站交互动效来源、内置预设、自定义参数与皮肤插件关联；nil 表示默认「清透」。
	InteractionMotion *InteractionMotionPref `json:"interactionMotion,omitempty"`
	// MarkdownStyle 保存全站阅读排版来源、内置预设、自定义参数与皮肤插件关联；nil 表示默认「通透」。
	MarkdownStyle *MarkdownStylePref `json:"markdownStyle,omitempty"`
	// StreamText 保存流式对话 5 种文字入场效果的独立参数、当前激活效果与等待态样式；nil 表示默认配置。
	StreamText *syntax.StreamTextConfig `json:"streamText,omitempty"`

	// Model 是输入框选着的模型（`magpie/<模型 id>`），空的时候用 Magpie 给 Plume 选的那个。
	Model string `json:"model,omitempty"`
	// ImageModel 是独立的默认生图模型；空值表示自动回退到第一个可用生图模型。
	ImageModel    string   `json:"imageModel,omitempty"`
	StarredModels []string `json:"starredModels,omitempty"`
	// MagpieDefault 是最近一次照着换过的 Magpie 默认模型：Magpie 在 Agent 页换了模型才跟着换，
	// 重启时不会把人后来在 Plume 里选的盖回去（和旧插件 plume.magpie 的 default-model.json 一样）。
	MagpieDefault string `json:"magpieDefault,omitempty"`
	// PreMagpieModel 记录进入 Magpie 前用户原本选用的非 Magpie 默认模型，用于断开或停用 Magpie 时跨重启恢复。
	PreMagpieModel string `json:"preMagpieModel,omitempty"`
	// ThinkingEffort 是默认思考档位（off / low / medium / high）。
	ThinkingEffort string `json:"thinkingEffort,omitempty"`
	// ShowThinking 控制对话里画不画模型的推理，默认不画（对齐旧 Plume conversation/prefs.ts）。
	ShowThinking bool `json:"showThinking,omitempty"`

	// AutoTitle 控制首条长消息是否后台生成智能标题，默认开。
	AutoTitle *bool `json:"autoTitle,omitempty"`
	// TitleModel 指定自动标题生成使用的独立模型（"<providerID>/<modelID>"），空值表示跟随当前会话模型。
	TitleModel string `json:"titleModel,omitempty"`
	// Personalization 保存「设置 › 个性化」中的全局自定义指令与语气风格偏好。
	Personalization *PersonalizationPrefs `json:"personalization,omitempty"`
	// RetryPolicy 存储网络/上游双规则重试策略。
	RetryPolicy *llm.RetryPolicy `json:"retryPolicy,omitempty"`
	// SystemNotifications 控制后台会话跑完或出错时是否发系统通知，默认开。
	SystemNotifications *bool `json:"systemNotifications,omitempty"`
	// KeepAwake 控制有会话在跑时是否阻止系统休眠，默认开。
	KeepAwake *bool `json:"keepAwake,omitempty"`
	// KeepAwakePolicy 控制防休眠策略档位："off"（关闭）、"system"（默认，仅防系统休眠）、"display"（防系统休眠并保持亮屏）。
	KeepAwakePolicy string `json:"keepAwakePolicy,omitempty"`

	// SidebarWidth 是人拖过的侧栏偏好宽度；SidebarTopNav / SidebarShortcuts 分别保存新对话上方胶囊导航与下方快捷列表顺序。
	SidebarWidth     float32   `json:"sidebarWidth,omitempty"`
	SidebarTopNav    *[]string `json:"sidebarTopNav,omitempty"`
	SidebarShortcuts *[]string `json:"sidebarShortcuts,omitempty"`
	// PanelWidth 是人拖过的右侧面板偏好宽度，落盘后下次打开沿用。
	PanelWidth float32 `json:"panelWidth,omitempty"`
	// CollapsedSections 记录侧栏里被折起来的分区键（§pinned、§recent、§projects、proj:<id>），重启后保持。
	CollapsedSections []string `json:"collapsedSections,omitempty"`
	// CollapsedThreads 记录侧栏里被折起来的父会话 ID（只记收起的，展开是缺省），重启后保持。
	CollapsedThreads []string `json:"collapsedThreads,omitempty"`
	// Vibrancy 控制 macOS 主窗口毛玻璃；缺省（nil）为开启，与旧版 appearance.vibrancy !== false 一致。
	Vibrancy *bool `json:"vibrancy,omitempty"`
	// FontSmoothing 控制 macOS 是否启用更细锐的灰度抗锯齿（写应用域 AppleFontSmoothing=0 关闭笔画加粗，重启后生效）；缺省（nil）为开启。
	FontSmoothing *bool `json:"fontSmoothing,omitempty"`

	// PermissionMode 控制工具执行权限档位："ask"（请求批准）、"auto"（帮我批准，默认）、"full"（完全访问）。
	PermissionMode string `json:"permissionMode,omitempty"`
	// AlwaysAllow 保存本机「以后不再问」按提出方命名空间隔离的永久授权表（与 AlwaysAllowStore 双向同步）。
	AlwaysAllow []agent.AlwaysAllowGrant `json:"alwaysAllow,omitempty"`
	// SelectedProjectID 记住新对话欢迎页当前选中的项目，便于连续在项目内开新对话。
	SelectedProjectID string `json:"selectedProjectId,omitempty"`
	// ChatWorkspaceRoot 自定义无项目散聊临时工作区根目录（空表示默认 ~/Plume/Workspaces）。
	ChatWorkspaceRoot string `json:"chatWorkspaceRoot,omitempty"`
	// DiffSplit 控制 Git Diff 面板采用分栏（true）或统一（false，默认）视图。
	DiffSplit bool `json:"diffSplit,omitempty"`
	// DiffWrap 控制 Git Diff 面板是否自动换行（缺省 nil/false 表示不折行，与既有默认一致）。
	DiffWrap *bool `json:"diffWrap,omitempty"`
	// DiffTreeView 控制 Git 改动列表采用紧凑目录树（true）或扁平列表（false，默认）。
	DiffTreeView bool `json:"diffTreeView,omitempty"`
	// ProjectSortMode 控制项目分组内会话默认排序："created"（默认，最近创建）、"updated"（最近更新）、"manual"（手动顺序）。
	ProjectSortMode string `json:"projectSortMode,omitempty"`
	// PanelSessions 按会话持久化可恢复的侧边面板状态（开合、宽度、激活稳定键与单轨标签恢复描述）。
	PanelSessions map[string]SavedPanelState `json:"panelSessions,omitempty"`
	// UpdateCheckHours 控制自动检查更新频率（小时，0 表示仅手动，nil 表示默认 6 小时）。
	UpdateCheckHours *int `json:"updateCheckHours,omitempty"`
	// UpdateChannel 控制应用自动更新订阅渠道（"stable" 稳定版，默认；"beta" 预览版）。
	UpdateChannel string `json:"updateChannel,omitempty"`
	// PreferredEditor 记住外部打开文件时的首选本机编辑器 ID（空表示自动优先 Zed）。
	PreferredEditor string `json:"preferredEditor,omitempty"`
	// CollapseProjectOnArchive 控制归档项目全部聊天后是否自动收起该项目分组。
	CollapseProjectOnArchive bool `json:"collapseProjectOnArchive,omitempty"`
	// EnvironmentCard 记住会话右上角环境卡片的开合、隐藏分区与收起分组。
	EnvironmentCard *envview.Prefs `json:"environmentCard,omitempty"`
	// StartPane 记住右侧面板开始页自定义分区的显隐勾选状态。
	StartPane *StartPanePrefs `json:"startPane,omitempty"`
	// Plugins 保存内置插件的启停状态（历史 settings 载荷在确认迁入插件 KV 前随写盘保留，消费后彻底剥离）。
	Plugins map[string]PluginPref `json:"plugins,omitempty"`
	// legacyPluginSettings 携带尚未确认迁入插件 KV 的历史设置；由 MarshalJSON 在消费前合并回写以防中断丢失。
	legacyPluginSettings map[string]json.RawMessage
	// MarketAutoUpdate 控制是否开启插件市场空闲自动更新（缺省 nil 表示开启）。
	MarketAutoUpdate *bool `json:"marketAutoUpdate,omitempty"`
	// ChatSplitRatio 记住双会话分屏的左右宽度比例（默认 0.5，合法区间 [0.2, 0.8]）。
	ChatSplitRatio float32 `json:"chatSplitRatio,omitempty"`
	// SplitViewEnabled 控制是否启用双会话分屏舞台能力（缺省 nil 表示开启）。
	SplitViewEnabled *bool `json:"splitViewEnabled,omitempty"`
	// NativeUIEnabled 控制是否启用原生界面块（```ui）与 :followup 下一步建议能力（缺省 nil 表示开启）。
	NativeUIEnabled *bool `json:"nativeUIEnabled,omitempty"`
	// Grain 控制全局微噪点磨砂质感（"" 关闭，"grain" 开启），与首页背景图解耦。
	Grain string `json:"grain,omitempty"`
	// ChatBackground 持久化全局首页/对话区背景图及滤镜、铺放、浓度与显示位置。
	ChatBackground *ChatBackgroundPrefs `json:"chatBackground,omitempty"`
	// WorktreeByProject 按项目 ID 记忆新对话是否默认开启 Git Worktree 隔离。
	WorktreeByProject map[string]bool `json:"worktreeByProject,omitempty"`
	// OnboardingCompleted 记录首次使用三步欢迎引导是否已完成或跳过。
	OnboardingCompleted bool `json:"onboardingCompleted,omitempty"`
}

// SavedPanelTab 是落盘到 preferences.json 的单个可恢复面板标签描述（零运行期活句柄，单轨 RestoreBlob 格式）。
type SavedPanelTab struct {
	Key            string          `json:"key,omitempty"`
	Kind           string          `json:"kind"`
	Owner          string          `json:"owner,omitempty"`
	Title          string          `json:"title,omitempty"`
	RestoreVersion int             `json:"restoreVersion,omitempty"`
	RestoreBlob    json.RawMessage `json:"restoreBlob,omitempty"`
}

// SavedPanelState 是单个会话持久化的面板布局与标签恢复状态（单轨 ActiveKey 格式）。
type SavedPanelState struct {
	Open      bool            `json:"open"`
	Width     float32         `json:"width,omitempty"`
	ActiveKey string          `json:"activeKey,omitempty"`
	Tabs      []SavedPanelTab `json:"tabs,omitempty"`
}

func IntPtr(v int) *int { return &v }

func BoolPtr(v bool) *bool { return &v }

func (p Preferences) VibrancyEnabled() bool {
	return p.Vibrancy == nil || *p.Vibrancy
}

func (p Preferences) FontSmoothingEnabled() bool {
	return p.FontSmoothing == nil || *p.FontSmoothing
}

// DefaultContrast 是未单独设置对比度时的默认界面层级对比度。
const DefaultContrast = 0.6

// ContrastValueFor 返回指定明暗模式下的界面层级对比度（0.0–1.0），未设置时回落默认 0.6。
func (p Preferences) ContrastValueFor(dark bool) float64 {
	if dark && p.DarkContrast != nil {
		return min(max(*p.DarkContrast, 0.0), 1.0)
	}
	if !dark && p.LightContrast != nil {
		return min(max(*p.LightContrast, 0.0), 1.0)
	}
	return DefaultContrast
}

// UsePointerCursorEnabled 返回是否启用手型指针光标偏好（缺省关闭）。
func (p Preferences) UsePointerCursorEnabled() bool {
	return p.UsePointerCursor != nil && *p.UsePointerCursor
}

func (p Preferences) RunningIndicatorStyle() string {
	if p.RunningIndicator == "spinner" {
		return "spinner"
	}
	return "breathe"
}

func (p Preferences) ReduceMotionMode() string {
	switch p.ReduceMotion {
	case "on", "off":
		return p.ReduceMotion
	default:
		return "system"
	}
}

func (p Preferences) ResolvedThinkingEffort() llm.ThinkingEffort {
	return llm.NormalizeThinkingEffort(llm.ThinkingEffort(p.ThinkingEffort))
}

func (p Preferences) AutoTitleEnabled() bool {
	return p.AutoTitle == nil || *p.AutoTitle
}

func (p Preferences) ResolvedRetryPolicy() llm.RetryPolicy {
	if p.RetryPolicy != nil {
		return llm.NormalizeRetryPolicy(*p.RetryPolicy)
	}
	return llm.DefaultRetryPolicy()
}

func (p Preferences) NotificationsEnabled() bool {
	return p.SystemNotifications == nil || *p.SystemNotifications
}

// 防休眠策略档位常量。
const (
	KeepAwakePolicyOff     = "off"
	KeepAwakePolicySystem  = "system"
	KeepAwakePolicyDisplay = "display"
)

// ResolvedKeepAwakePolicy 返回归一化后的防休眠策略档位，向后兼容旧版 KeepAwake 布尔偏好。
func (p Preferences) ResolvedKeepAwakePolicy() string {
	switch strings.ToLower(strings.TrimSpace(p.KeepAwakePolicy)) {
	case KeepAwakePolicyOff:
		return KeepAwakePolicyOff
	case KeepAwakePolicyDisplay:
		return KeepAwakePolicyDisplay
	case KeepAwakePolicySystem:
		return KeepAwakePolicySystem
	default:
		if p.KeepAwake != nil && !*p.KeepAwake {
			return KeepAwakePolicyOff
		}
		return KeepAwakePolicySystem
	}
}

func (p Preferences) KeepAwakeEnabled() bool {
	return p.ResolvedKeepAwakePolicy() != KeepAwakePolicyOff
}

// KeepAwakeDisplayEnabled 返回当前防休眠策略是否要求同时阻止屏幕息屏。
func (p Preferences) KeepAwakeDisplayEnabled() bool {
	return p.ResolvedKeepAwakePolicy() == KeepAwakePolicyDisplay
}

func (p Preferences) ResolvedPermissionMode() agent.PermissionMode {
	return agent.NormalizePermissionMode(agent.PermissionMode(p.PermissionMode))
}

func (p Preferences) DiffWrapEnabled() bool {
	return p.DiffWrap != nil && *p.DiffWrap
}

func (p Preferences) ResolvedProjectSortMode() string {
	switch p.ProjectSortMode {
	case "updated", "manual":
		return p.ProjectSortMode
	default:
		return "created"
	}
}

// MarketAutoUpdateEnabled 返回是否开启插件市场空闲自动更新（缺省开启）。
func (p Preferences) MarketAutoUpdateEnabled() bool {
	return p.MarketAutoUpdate == nil || *p.MarketAutoUpdate
}

func (p Preferences) ResolvedUpdateCheckHours() int {
	if p.UpdateCheckHours == nil {
		return 6
	}
	v := *p.UpdateCheckHours
	if v < 0 {
		return 0
	}
	return v
}

const (
	// UpdateChannelStable 为正式稳定版更新渠道。
	UpdateChannelStable = "stable"
	// UpdateChannelBeta 为预览测试版更新渠道。
	UpdateChannelBeta = "beta"
)

// ResolvedUpdateChannel 返回归一化后的更新发布渠道（缺省或非法值回退为 stable）。
func (p Preferences) ResolvedUpdateChannel() string {
	switch strings.ToLower(strings.TrimSpace(p.UpdateChannel)) {
	case UpdateChannelBeta, "prerelease", "preview":
		return UpdateChannelBeta
	default:
		return UpdateChannelStable
	}
}

// PersonalizationPrefs 保存全局自定义指令与交流语气风格偏好。
type PersonalizationPrefs struct {
	CustomInstructions string `json:"customInstructions,omitempty"`
	Tone               string `json:"tone,omitempty"`
}

// ResolvedPersonalization 返回归一化后的全局自定义指令与语气（缺省语气为 friendly）。
func (p Preferences) ResolvedPersonalization() (customInstructions string, tone string) {
	tone = "friendly"
	if p.Personalization == nil {
		return "", tone
	}
	customInstructions = p.Personalization.CustomInstructions
	switch strings.ToLower(strings.TrimSpace(p.Personalization.Tone)) {
	case "friendly", "professional", "concise", "candid", "humorous":
		tone = strings.ToLower(strings.TrimSpace(p.Personalization.Tone))
	}
	return customInstructions, tone
}

const (
	// TodoPositionCorner 为默认待办位置：宽屏右上角悬浮/并排停靠，窄屏自动回落到输入框正上方（对齐旧版 Electron）。
	TodoPositionCorner = "corner"
	// TodoPositionTranscript 将待办清单直接嵌在消息流末尾，跟随正文列宽与滚动。
	TodoPositionTranscript = "transcript"
)

// ResolvedTodoPosition 返回归一化后的待办清单位置偏好（缺省为右上角 corner）。
func (p Preferences) ResolvedTodoPosition() string {
	if strings.EqualFold(strings.TrimSpace(p.TodoPosition), TodoPositionTranscript) {
		return TodoPositionTranscript
	}
	return TodoPositionCorner
}

// TodoInTranscript 报告待办清单是否配置为嵌在消息流末尾。
func (p Preferences) TodoInTranscript() bool {
	return p.ResolvedTodoPosition() == TodoPositionTranscript
}

// EnvironmentCardPrefs 返回归一化后的会话右上角环境卡片偏好配置。
func (p Preferences) EnvironmentCardPrefs() envview.Prefs {
	if p.EnvironmentCard == nil {
		return envview.Prefs{}
	}
	return p.EnvironmentCard.Normalized()
}

func DefaultPreferences() Preferences {
	return Preferences{
		Theme:        string(mygo.ThemeSystem),
		SidebarWidth: kit.SidebarDefaultWidth,
		PanelWidth:   kit.PanelDefaultWidth,
	}
}

func NormalizeSidebarWidth(width float32) float32 {
	if width <= 0 {
		return kit.SidebarDefaultWidth
	}
	return min(max(width, kit.SidebarMinWidth), kit.SidebarMaxWidth)
}

func NormalizePanelWidth(width float32) float32 {
	if width <= 0 {
		return kit.PanelDefaultWidth
	}
	return max(width, kit.PanelMinWidth)
}

func PreferencesPath(dataDir string) string {
	return storageprefs.Path(dataDir)
}

// LoadPreferences 读取偏好文件；不存在时返回默认值；发现可即时归一化的历史字段时原子回写新格式，
// 待迁入插件 KV 的历史 plugins.<id>.settings 会在消费确认前随序列化一并保留，防止启动中断丢配置。
func LoadPreferences(dataDir string) (Preferences, error) {
	prefs := DefaultPreferences()
	raw, err := os.ReadFile(PreferencesPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return prefs, nil
	}
	if err != nil {
		return prefs, err
	}
	if err := json.Unmarshal(raw, &prefs); err != nil {
		return DefaultPreferences(), fmt.Errorf("%s", locales.ErrorPrefsInvalidJSON(PreferencesPath(dataDir), err.Error()))
	}
	_, rewriteDisk, uerr := upgradeRawPreferences(raw, &prefs)
	if uerr != nil {
		return DefaultPreferences(), fmt.Errorf("%s", locales.ErrorPrefsInvalidJSON(PreferencesPath(dataDir), uerr.Error()))
	}
	prefs.SidebarWidth = NormalizeSidebarWidth(prefs.SidebarWidth)
	prefs.PanelWidth = NormalizePanelWidth(prefs.PanelWidth)
	normalizeRawInteractionMotion(raw, &prefs)
	normalizeRawMarkdownStyle(raw, &prefs)
	if rewriteDisk && strings.TrimSpace(dataDir) != "" {
		if body, merr := json.MarshalIndent(prefs, "", "  "); merr == nil {
			if werr := WritePreferences(dataDir, body); werr != nil {
				log.Printf("plume: write upgraded preferences failed: %v", werr)
			}
		}
	}
	return prefs, nil
}

// writePreferences 先写临时文件再换过去，写到一半退出也不会留下半份。
func WritePreferences(dataDir string, body []byte) error {
	return storageprefs.WriteRaw(dataDir, body)
}
