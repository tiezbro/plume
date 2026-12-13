// Package scheduled 实现 plume.scheduled 定时任务纯契约插件，仅依赖 Go 标准库与
// github.com/wJiaaa/plume/pkg/{pluginapi,pluginsdk,uischema}，零内部包依赖。
// 包内提供面向 pluginapi.ScheduledTask 的纯时间表达解析与校验、embed.FS 独立管理页资源、
// 原生轻槽位提醒与设置文档构建，以及经 CapWakeupsSchedule 与宿主网关通信的 v2 服务端。
package scheduled
