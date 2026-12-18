// Package scheduled 实现宿主侧持久化定时唤醒任务的唯一调度规则、原子存储 Store 与单飞调度器 Scheduler。
// 本包零 GUI 依赖、零反向依赖 capext 根包，仅依赖标准库、pkg/pluginapi 与 L0 jsonstore，
// 供 capext 能力路由与 shell/pluginops/collab 定时宿主统一消费。
package scheduled
