// deps.go 定义 subagents 原生视图包共享的宿主回调契约 Deps 与通用 JSON 编解码辅助。
package subagents

import "encoding/json"

// Deps 封装宿主在装配期向 subagents 原生视图注入的受控交互回调。
// 所有回调均绑定当前挂载视图与已校验父会话，视图包不直接持有宿主运行时或全局状态。
type Deps struct {
	// ModelPicker 渲染绑定到当前视图与控件键的模型选择器。
	ModelPicker func(key, selected string, choose func(string))
	// BuildChild 渲染经父子归属校验后的本地子会话对话流。
	BuildChild func(childSessionID string)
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
