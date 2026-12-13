// Package sidechat 实现 plume.side-chat 侧边聊天纯 v2 契约内置插件。
//
// 本包仅依赖 Go 1.22 标准库与独立契约子模块 github.com/wJiaaa/plume/pkg/{pluginapi,pluginsdk,uischema}，
// 零 plume/internal/ 与第三方依赖，可在宿主内经 InMemoryTransport 装配，也可复制至仓库外独立模块零改动编译运行。
// 覆盖侧聊专属工具（read_main_chat / control_main / dispatch_task / send_to_session）、
// child_session 多标签原生面板、划选提问与排队转侧聊入口、/side 命令、开始页摘要与 KV 持久化设置。
package sidechat
