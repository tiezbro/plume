// Package engine 承载零特权、零 GUI 的无头外部执行引擎编排器，提供统一 TurnEngine 路由、
// 4 动作 SessionSyncBarrier、流式回合聚合与步数预算守卫；仅依赖 pkg/pluginapi、core 与 plugin/{harness,runtime}。
package engine
