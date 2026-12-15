// deps.go 定义 subagents 原生视图包共享的宿主回调契约 Deps、目录/实时态纯值 DTO 与通用 JSON 编解码辅助。
package subagents

import "encoding/json"

// ModelPickerOptions 描述子智能体原生视图渲染共享模型选择器时的样式、文案、禁用态与弹层互斥选项。
type ModelPickerOptions struct {
	Key                string
	Selected           string
	Compact            bool
	Width              float32
	FollowDefaultLabel func() string
	FollowDefaultHint  func() string
	Disabled           func() bool
	PreferTop          bool
	OnBeforeOpen       func()
	OnOpenChange       func(bool)
	OnSelect           func(string)
}

// SettingsThinkingOption 描述单个模型思考深度选项的宿主快照。
type SettingsThinkingOption struct {
	ID        string
	Label     string
	IsDefault bool
}

// SettingsModelOption 描述单个可用模型及思考能力的宿主快照。
type SettingsModelOption struct {
	ID               string
	ModelID          string
	Name             string
	Provider         string
	ProviderID       string
	SupportsThinking bool
	ThinkingOptions  []SettingsThinkingOption
}

// SettingsProjectOption 描述宿主工作区项目条目。
type SettingsProjectOption struct {
	ID   string
	Name string
	Path string
}

// SettingsToolOption 描述宿主实时注册工具元信息。
type SettingsToolOption struct {
	Name        string
	Kind        string
	Description string
	ReadOnly    bool
}

// SettingsCatalog 汇总子智能体设置页所需的实时宿主目录快照（纯值 DTO，零核心依赖）。
type SettingsCatalog struct {
	ActiveSessionID string
	ActiveCWD       string
	Projects        []SettingsProjectOption
	Models          []SettingsModelOption
	DefaultModel    string
	DefaultThinking string
	Tools           []SettingsToolOption
}

// ChildLiveMeta 描述子智能体本地子会话的实时运行态元数据（审批、重连、写入与当前工具活动）。
type ChildLiveMeta struct {
	WaitingApproval bool
	Reconnecting    bool
	Writing         bool
	CurrentActivity string
}

// ChildPaneConfig 描述子智能体面板委托宿主 ChildPane 渲染本地子会话流时的行为与插槽钩子，
// 1:1 对齐 c9e681b7 的任务简报、结构化回报/续跑页脚、重复终末回复过滤、只读模型提示与动态占位文案。
type ChildPaneConfig struct {
	ComposerDisabled   bool
	ReadOnlyModelBadge bool
	ModelBadgeTip      string
	Placeholder        string
	EmptySlot          func()
	RenderFirstUserMsg func(msgText string, msgID int, maxW float32) bool
	RenderTurnFooter   func(maxW float32)
	FilterReplyText    func(msgID int, isLastReply bool, text string) string
}

// Deps 封装宿主在装配期向 subagents 原生视图注入的受控交互回调。
// 所有回调均绑定当前挂载视图与已校验父会话，视图包不直接持有宿主运行时或全局状态。
type Deps struct {
	// ModelPicker 渲染绑定到当前视图与选项契约的宿主共享模型选择器。
	ModelPicker func(ModelPickerOptions)
	// BuildChild 渲染经父子归属校验后的本地子会话对话流，并接入子智能体专属 ChildPaneConfig 钩子。
	BuildChild func(childSessionID string, cfg ChildPaneConfig)
	// EngineMeta 查询指定提供方/引擎的展示名称与图标名。
	EngineMeta func(provider string) (displayName, icon string, ok bool)
	// DraftInParent 将续跑/重派提示词填入父会话输入框草稿（不自动发送）并触发轻提示。
	DraftInParent func(parentSessionID, text, toast string)
	// OnSelectedTask 在面板解析或切换选中子任务时通知宿主高亮主对话状态胶囊。
	OnSelectedTask func(parentSessionID, taskID string)
	// BoundTaskID 查询当前顶层多标签面板 tabID 唯一绑定的子任务 ID（空串表示尚未指定）。
	BoundTaskID func(tabID int) string
	// SettingsCatalog 读取设置页所需的实时项目、模型、默认思考与工具目录快照。
	SettingsCatalog func() SettingsCatalog
	// ChildLiveMeta 查询指定本地子会话的实时审批、重连、写入与当前工具活动元数据。
	ChildLiveMeta func(childSessionID string) ChildLiveMeta
	// OnChildOverlayChange 在设置页子弹窗/菜单打开或关闭状态变化时通知宿主协调 Escape 路由。
	OnChildOverlayChange func(open bool)
}

func decodeJSON(raw json.RawMessage, out any) bool {
	if len(raw) == 0 || out == nil {
		return false
	}
	return json.Unmarshal(raw, out) == nil
}

func marshalJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
