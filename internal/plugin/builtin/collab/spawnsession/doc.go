// Package spawnsession 实现 Plume 内置插件 plume.spawn-session（开新会话、任务移交、自动回传与完成归档）的纯 v2 契约后端。
//
// 依赖边界：本包仅依赖 Go 1.22 标准库与独立公共契约子模块 github.com/wJiaaa/plume/pkg/{pluginapi,pluginsdk,uischema}，
// 零 plume/internal/* 引用、零第三方依赖、零 cgo，复制到仓库外并注入非保留发行身份即可直接编译为外部原生插件。
// 核心入口为 NewServer 与 ContractSpec。
package spawnsession
