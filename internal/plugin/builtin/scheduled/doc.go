// Package scheduled 实现 plume.scheduled 定时任务纯契约插件，仅依赖 Go 标准库与
// github.com/wJiaaa/plume/pkg/{pluginapi,pluginsdk,uischema}，零内部包依赖。
// 定时计划校验、下次执行时间计算与到期补跑统一由宿主常驻调度器裁决，
// 本包负责命令与原生轻槽位文档构建、未看失败同步及经 CapWakeupsSchedule 与宿主通信的 v2 服务端。
package scheduled
