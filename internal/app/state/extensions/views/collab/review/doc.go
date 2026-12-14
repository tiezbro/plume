// Package review 实现 plume.review 代码审阅插件的原生对话流工具卡片视图（V04：BuildBrief）。
//
// 本包为视图叶子包，仅依赖 MyGo UI、internal/ui 组件与主题体系、pkg/pluginapi 及纯计算标准库，
// 严禁直接导入业务域、状态内核、插件运行时、pkg/pluginsdk、pkg/uischema 或任何 IO/锁原语。
package review
