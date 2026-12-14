// deps.go 定义 spawnsession 原生视图包由宿主装配端注入的受控交互回调契约 Deps。
package spawnsession

// Deps 封装宿主在装配期向 spawnsession 原生视图（BuildOffer / BuildToolCard / BuildComposer）提供的受控能力回调。
// 视图包不持有宿主运行时或全局模型列表，仅通过该回调渲染绑定到当前卡片实例的模型选择器。
type Deps struct {
	// ModelPicker 渲染绑定到指定控件键与当前已选模型 ID 的模型选择器，并在用户选择后回调 choose。
	ModelPicker func(key, selected string, choose func(string))
}
