// Package preview 实现 plume.preview 交互网页预览内置插件的原生视图（V21 BuildCard 与 V22 BuildPanel）。
//
// 本包为视图叶子包，仅依赖 MyGo UI、internal/ui 设计系统、internal/infra/locales、pkg/pluginapi 及纯计算标准库，
// 绝不接触原始页面工厂、WebView 句柄或任意脚本执行入口，仅经 Deps 受控回调与类型化 web_surface.* RPC 交互。
package preview
