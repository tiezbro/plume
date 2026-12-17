// Package actions 承载主壳插件动作宿主（actions.Host）与无锁外部命令/提及缓存（actions.Commands），
// 统一负责 HostAction 校验与路由、视图发布分发、外链与页面导航、目录与元数据投影、
// 通知聚合、对话流可见插件卡片视口同步，以及 PR/图像/用量原生视图依赖工厂与受控媒体操作。
//
// 依赖边界：同域仅依赖 pluginui、turnhost 与 turnhost/sessionops，严禁导入五大业务域
// （除精确白名单 desktop/media、desktop/bridge/web）或反向引用根包 shell；跨业务域操作经 Deps 窄回调注入。
// 并发所有权：全包零互斥锁；命令与提及缓存由 atomic 世代号与 CAS 保护，可见卡片表由 UI 主线程独占。
package actions
