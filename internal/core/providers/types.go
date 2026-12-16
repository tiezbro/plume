// types.go 定义托管模型供应商标识常量、chatgpt-plan 安全端点约束与供应商配置哨兵错误。
package providers

import "errors"

const (
	// ChatGPTProviderID 是 ChatGPT 订阅通道保留供应商 ID（供外部插件使用，防止自有供应商冲突）。
	ChatGPTProviderID = "chatgpt"
	// ChatGPTBaseURL 是 chatgpt-plan 通道唯一允许的上游 Responses 端点，防止 OAuth 令牌泄漏。
	ChatGPTBaseURL = "https://api.openai.com/v1"

	// MagpieSourceID / MagpieProviderID 是本地 Magpie 网关托管源与供应商标识。
	MagpieSourceID   = "magpie"
	MagpieProviderID = "magpie"
)

var (
	// ErrSourceNotFound 表示请求的托管源未注册。
	ErrSourceNotFound = errors.New("provider source not found")
	// ErrReadOnlyConnection 表示试图修改只读连接通道（如 chatgpt-plan）的 URL、API 或路由字段。
	ErrReadOnlyConnection = errors.New("provider connection settings are read-only")
	// ErrInvalidChatGPTPlan 表示托管源声明 chatgpt-plan 但违反端点、协议或暂停回调安全约束。
	ErrInvalidChatGPTPlan = errors.New("invalid chatgpt-plan provider configuration")
)
