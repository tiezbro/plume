// Package browser 实现 plume.browser 内置浏览器纯契约插件。
// 本包严格兼容 Go 1.22，零内部包与零第三方依赖，仅使用 Go 标准库与
// github.com/wJiaaa/plume/pkg/{pluginapi,pluginsdk,uischema}；全部 WebView 标签页管理、
// 自动化交互、截屏、外链路由与脱敏配置持久化均经 CapBrowser（web.browser）受控能力委托宿主执行。
package browser
