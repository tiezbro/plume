// Package sessions 提供 plume.sessions 会话互通纯契约插件实现：
// 本包仅依赖 Go 标准库与 github.com/wJiaaa/plume/pkg/{pluginapi,pluginsdk,uischema}，
// 零仓库内部包依赖，通过 CapSessionPeer、InterceptModelContext、UISlotToolCard（send-message-card 原生回执卡与 card.updated）
// 与 UISlotNativeSettings 在内置内存传输与外部沙箱进程下提供完全等价的跨会话互通能力。
package sessions
