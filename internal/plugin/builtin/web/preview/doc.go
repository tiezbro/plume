// Package preview 实现 plume.preview 交互网页预览纯契约插件。
// 本包严格兼容 Go 1.22，零仓库内部包与零第三方依赖，仅使用 Go 标准库与
// github.com/wJiaaa/plume/pkg/{pluginapi,pluginsdk,uischema}；所有沙箱 WebView、
// 离屏预检、快照持久化、实时调参推送与整页截图均经 CapWebPreview（web.preview）委托宿主执行。
package preview
