// Package collab 承载主壳层协作子会话、角色工具策略、任务投影、协作面板路由与持久化定时任务宿主。
//
// 依赖边界：
//   - 同域仅单向依赖 internal/app/shell/sessionctl、internal/app/shell/turnctl 与 internal/app/shell/turnhost；
//   - 严禁依赖 shell 根包、pluginui、其他 pluginops/* 叶子或五大垂直业务域（仅精确白名单允许 app/chat/transcript）；
//   - 所有右侧面板、文件预览、活动栏页与分屏动作通过 Deps 注入窄回调完成；
//   - 并发安全状态统一采用 atomic 与纯 string 键 sync.Map，严禁引入 sync.Mutex 或 sync.RWMutex。
package collab
