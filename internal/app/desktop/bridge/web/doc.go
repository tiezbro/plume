// Package web 收归桌面原生 WebView 协议路由守卫、沙箱预览宿主、持久化内置浏览器宿主、
// macOS Chrome Cookie 单向同步与后台 WebView 搜索渲染池，向桌面壳层与插件运行时提供统一的零互斥锁宿主服务。
//
// 安全与架构边界：
//   - 预览页（plume-preview://）与内置浏览器页（plume-browser / plume-local://）物理隔离会话分区，
//     前者强制使用 mygo.NewEphemeralSession() + Untrusted:true + DevToolsDisabled，
//     后者强制使用 mygo.NewSession("plume-browser") + Untrusted:true + PreloadAllFrames:true，
//     且二者均与 pluginui 隔离 HTML 插件会话严格分离；
//   - 所有自定义协议请求按 CallerPage 强校验 (CallerPage == boundPage, Lease 有效, MountSeq 最新, SessionID 与 ResourceID 匹配)；
//   - 生产代码严禁使用 sync.Mutex / sync.RWMutex / sync.Cond 或持有 *state.App，
//     统一经原子状态快照、有界信号量、internal/infra/storage/{jsonstore,sqlitedb} 与显式 ServiceOptions 回调完成并发与持久化。
package web
