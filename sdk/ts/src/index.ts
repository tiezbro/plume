/**
 * `@plumeai/plugin-sdk` 主入口：导出 Plume 插件体系 v2.1 协议类型、常量、错误类与四通道服务端实现。
 *
 * - 前端隔离 HTML 视图类型：`import type {} from "@plumeai/plugin-sdk/client"`
 * - 纯内存假宿主测试套件：`import { createTestHarness } from "@plumeai/plugin-sdk/testing"`
 */

export * from "./protocol.ts";
export * from "./peer.ts";
export * from "./views_device.ts";
export * from "./views_device_ssh.ts";
export * from "./views_device_web.ts";
export * from "./server.ts";
export * from "./collab_worktree.ts";
