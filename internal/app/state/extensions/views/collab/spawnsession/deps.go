// deps.go 定义 spawnsession 原生视图包由宿主装配端注入的受控交互回调契约 Deps。
package spawnsession

// ModelPickerOptions 描述 spawnsession 原生视图渲染共享模型选择器时的样式、文案、禁用态与弹层互斥选项。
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
	OnSelect           func(string)
}

// ThinkingOption 描述单个模型支持的思考深度档位快照（纯值 DTO，零核心依赖）。
type ThinkingOption struct {
	ID        string
	Label     string
	Detail    string
	IsDefault bool
}

// ModelThinkingInfo 描述指定模型（为空表示当前默认继承模型）的思考能力、可用档位与默认强度快照。
type ModelThinkingInfo struct {
	SupportsThinking bool
	DefaultEffort    string
	DefaultModelName string
	Options          []ThinkingOption
}

// Deps 封装宿主在装配期向 spawnsession 原生视图（BuildOffer / BuildToolCard / BuildComposer）提供的受控能力回调。
// 视图包不持有宿主运行时或全局模型列表，仅通过受控回调渲染绑定到当前卡片实例的模型与思考档位选择器。
type Deps struct {
	// ModelPicker 渲染共享紧凑模型选择器，并在用户选择或重置为默认模型时回调 OnSelect。
	ModelPicker func(ModelPickerOptions)
	// ResolveThinking 根据当前会话与所选模型 ID（为空表示继承默认模型）返回思考能力与可用档位列表。
	ResolveThinking func(sessionID, modelID string) ModelThinkingInfo
}
