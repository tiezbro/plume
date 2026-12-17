// Package ssh 承载 Plume 主壳的 SSH 特权宿主生命周期、原生终端受管挂载代际控制、
// 主题与字号热同步、右侧 AI 运维助手窗格编排、本地路径手势选择授权以及待审批通知摘要投影。
//
// 依赖边界：同域仅依赖 internal/app/shell/pluginui 复用常驻终端与 PTY 读泵所有权；
// 跨域严禁依赖五大垂直业务域、其他内置插件或 state/extensions/plugins，跨线程共享状态全程零互斥锁。
package ssh
