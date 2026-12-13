// Package subagents 实现 plume.subagents 纯 v2 契约内置插件（零 plume/internal 依赖、零第三方依赖）：
// 承载 8 种内置子智能体角色与只读权限收紧策略、.plume/agents/*.md 工作区加载与自定义角色 KV 管理、
// task/stop_subagent/yield 工具与单父最多 4 并发 FIFO 排队、model.context/tool.execute 同步拦截器、
// @角色提及与 agent:// 只读资源、以及 child_session 面板、开始页任务项、摘要卡片与原生设置页投影。
package subagents
