// Package web 实现 Plume 主壳层的浏览器与交互网页预览宿主（capext.WebHost），
// 统一管理 deskweb.Service 生命周期、浏览器面板标签控制与内联顶栏投影、
// 元素检视轮询身份隔离、欢迎页草稿会话过继、发轮上下文快照以及原生视图受控依赖。
//
// 依赖边界：同域仅依赖 pluginui、turnhost、turnhost/sessionops；
// 严禁导入 app/chat、app/panel、app/settings、app/sidebar 及除 app/desktop/bridge/web 外的桌面子包，
// 严禁引入 sync.Mutex / sync.RWMutex / sync.Cond。
package web
