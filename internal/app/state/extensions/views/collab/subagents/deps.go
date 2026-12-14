// deps.go 定义 subagents 原生视图包共享的宿主回调契约 Deps 与通用 JSON 编解码辅助。
package subagents

import "encoding/json"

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
	// ModelPicker 渲染绑定到当前视图与控件键的模型选择器。
	ModelPicker func(key, selected string, choose func(string))
	// BuildChild 渲染经父子归属校验后的本地子会话对话流，并接入子智能体专属 ChildPaneConfig 钩子。
	BuildChild func(childSessionID string, cfg ChildPaneConfig)
	// EngineMeta 查询指定提供方/引擎的展示名称与图标名。
	EngineMeta func(provider string) (displayName, icon string, ok bool)
	// DraftInParent 将续跑/重派提示词填入父会话输入框草稿（不自动发送）并触发轻提示。
	DraftInParent func(parentSessionID, text, toast string)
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
