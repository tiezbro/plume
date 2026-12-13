// Package stage 承接 Plume 桌面主舞台的内建双会话分屏布局、顶行双标题栏、9px 拖拽与键盘分割线及分屏动作控制。
//
// 本包属于 L3 desktop 子域（Tier B），直接复用 internal/app/state/kit/pane 中的纯分屏状态机与几何计算，
// 并仅向下依赖 internal/app/desktop/windows 维护双屏可见性与会话面板态；严禁反向导入 shell 或其他业务大域。
package stage
