/**
 * 验证 workspace.worktree 与 wakeups.schedule 持久化定时唤醒契约在 TypeScript SDK 的能力白名单、
 * 动作常量、参数早校验、端到端假宿主往返及未授权拒绝行为。
 */

import test from "node:test";
import assert from "node:assert/strict";

import {
  CAPABILITIES,
  CAP_WAKEUPS_SCHEDULE,
  CAP_WORKTREE,
  PluginError,
  SCHEDULED_TASK_KINDS,
  SCHEDULED_TASK_STATUSES,
  WAKEUP_ACTIONS,
  WAKEUP_ACTION_CHECK_DUE,
  WAKEUP_ACTION_LIST,
  WAKEUP_ACTION_REMOVE,
  WAKEUP_ACTION_RUN_NOW,
  WAKEUP_ACTION_SAVE,
  WAKEUP_SCOPE_TASKS,
  WORKTREE_ACTIONS,
  WORKTREE_ACTION_CLEAN,
  WORKTREE_ACTION_GET_CONFIG,
  WORKTREE_ACTION_LIST,
  WORKTREE_ACTION_MERGE,
  WORKTREE_ACTION_REMOVE,
  WORKTREE_ACTION_SAVE_CONFIG,
  WORKTREE_ACTION_SET_PROJECT_PICK,
  WORKTREE_ACTION_STATUS,
  WORKTREE_ACTION_SYNC,
  createWakeupsClient,
  createWorktreeClient,
  definePlugin,
  isValidCapability,
} from "../src/index.ts";
import { createTestHarness } from "../src/testing.ts";

test("workspace.worktree capability registration and action constants", () => {
  assert.equal(CAP_WORKTREE, "workspace.worktree");
  assert.equal(CAP_WAKEUPS_SCHEDULE, "wakeups.schedule");
  assert.ok(CAPABILITIES.includes("workspace.worktree"));
  assert.ok(CAPABILITIES.includes("workspace.git"));
  assert.ok(CAPABILITIES.includes("wakeups.schedule"));
  assert.equal(isValidCapability("workspace.worktree"), true);
  assert.equal(isValidCapability("workspace.git"), true);
  assert.equal(isValidCapability("wakeups.schedule"), true);

  assert.deepEqual([...WORKTREE_ACTIONS], [
    WORKTREE_ACTION_STATUS,
    WORKTREE_ACTION_LIST,
    WORKTREE_ACTION_GET_CONFIG,
    WORKTREE_ACTION_SAVE_CONFIG,
    WORKTREE_ACTION_SET_PROJECT_PICK,
    WORKTREE_ACTION_SYNC,
    WORKTREE_ACTION_MERGE,
    WORKTREE_ACTION_REMOVE,
    WORKTREE_ACTION_CLEAN,
  ]);
  assert.deepEqual([...WORKTREE_ACTIONS], [
    "status",
    "list",
    "get_config",
    "save_config",
    "set_project_pick",
    "sync",
    "merge",
    "remove",
    "clean",
  ]);

  assert.equal(WAKEUP_SCOPE_TASKS, "tasks");
  assert.deepEqual([...WAKEUP_ACTIONS], [
    WAKEUP_ACTION_LIST,
    WAKEUP_ACTION_SAVE,
    WAKEUP_ACTION_REMOVE,
    WAKEUP_ACTION_RUN_NOW,
    WAKEUP_ACTION_CHECK_DUE,
  ]);
  assert.deepEqual([...WAKEUP_ACTIONS], ["list", "save", "remove", "run_now", "check_due"]);
  assert.deepEqual([...SCHEDULED_TASK_KINDS], ["daily", "interval"]);
  assert.deepEqual([...SCHEDULED_TASK_STATUSES], ["idle", "running", "done", "failed"]);
});

test("createWorktreeClient validates required IDs and forwards all 9 actions", async () => {
  const calls = [];
  const client = createWorktreeClient(async (capability, action, payload) => {
    calls.push({ capability, action, payload });
    switch (action) {
      case "status":
        return { data: { sessionId: "s1", projectPicked: true, hasActiveWorktree: true, branch: "plume/session-s1" } };
      case "list":
        return { data: { items: [{ sessionId: "s1", active: true }], config: { rootDir: "", fetchFirst: false, autoClean: false, keepLimit: 15 }, resolvedRootDir: "/wt" } };
      case "get_config":
        return { data: { config: { rootDir: "", fetchFirst: false, autoClean: false, keepLimit: 15 }, resolvedRootDir: "/wt" } };
      case "save_config":
        return { data: { config: payload.config, resolvedRootDir: "/wt-custom" } };
      case "set_project_pick":
        return { data: { projectId: payload.projectId, enabled: payload.enabled } };
      case "sync":
        return { data: { commits: 1, baseBranch: "main", aborted: Boolean(payload.abort) } };
      case "merge":
        return { data: { commits: 2, mergedCommit: "abc999", method: "merge-tree" } };
      case "remove":
        return { data: { ok: true, sessionId: payload.sessionId, branch: "plume/session-s1" } };
      case "clean":
        return { data: { cleanedSessionIds: ["s0"], skippedDirty: 1, skippedActive: 2 } };
      default:
        throw new PluginError("invalid_argument", `unexpected action ${action}`);
    }
  });

  // 必填参数早校验不得调用底层 capability。
  for (const invalidCall of [
    () => client.saveConfig({}),
    () => client.setProjectPick({ projectId: "  ", enabled: true }),
    () => client.sync({ sessionId: "" }),
    () => client.merge({ sessionId: " " }),
    () => client.remove({ sessionId: "" }),
  ]) {
    await assert.rejects(
      invalidCall,
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
  }
  assert.equal(calls.length, 0);

  const st = await client.status({ sessionId: "s1", refresh: true });
  const list = await client.list({ refresh: true });
  const cfg = await client.getConfig();
  const savedCfg = await client.saveConfig({
    config: { rootDir: "~/wt", fetchFirst: true, autoClean: true, keepLimit: 10 },
  });
  const pick = await client.setProjectPick({ projectId: "proj-1", enabled: false });
  const synced = await client.sync({ sessionId: "s1", abort: true });
  const merged = await client.merge({ sessionId: "s1" });
  const removed = await client.remove({ sessionId: "s1", force: true });
  const cleaned = await client.clean({ ignoreAutoCleanFlag: true });

  assert.deepEqual(
    calls.map((c) => [c.capability, c.action]),
    WORKTREE_ACTIONS.map((a) => ["workspace.worktree", a]),
  );
  assert.equal(st.branch, "plume/session-s1");
  assert.equal(list.items.length, 1);
  assert.equal(cfg.config.keepLimit, 15);
  assert.equal(savedCfg.config.keepLimit, 10);
  assert.deepEqual(pick, { projectId: "proj-1", enabled: false });
  assert.equal(synced.aborted, true);
  assert.equal(merged.mergedCommit, "abc999");
  assert.equal(removed.ok, true);
  assert.deepEqual(cleaned.cleanedSessionIds, ["s0"]);
});

test("createWakeupsClient validates required fields, forces scope=tasks, and forwards all 5 actions", async () => {
  const calls = [];
  const sampleTask = {
    id: "t-1",
    name: "Daily Review",
    prompt: "check logs",
    enabled: true,
    kind: "daily",
    dailyTime: "09:00",
    createdAt: 1700000000000,
    updatedAt: 1700000000000,
    nextRunAt: 1700086400000,
  };
  const client = createWakeupsClient(async (capability, action, payload) => {
    calls.push({ capability, action, payload });
    switch (action) {
      case "list":
        return { data: { tasks: [sampleTask], unseenFailureCount: 1, serverNowUnixMs: 1700000010000 } };
      case "save":
        if (payload.markAllSeen) {
          return { data: { task: sampleTask, markedCount: 3 } };
        }
        return { data: { task: { ...sampleTask, enabled: payload.toggleEnabled ?? true } } };
      case "remove":
        return { data: { ok: true, taskId: payload.taskId } };
      case "run_now":
        return { data: { task: sampleTask, sessionId: "sess-run" } };
      case "check_due":
        return { data: { triggered: 1, tasks: [sampleTask], unseenFailureCount: 0 } };
      default:
        throw new PluginError("invalid_argument", `unexpected action ${action}`);
    }
  });

  for (const invalidCall of [
    () => client.saveTask({}),
    () => client.saveTask({ task: { name: "   ", prompt: "ok" } }),
    () => client.saveTask({ task: { name: "ok", prompt: "  " } }),
    () => client.saveTask({ markSeen: true, task: { id: " " } }),
    () => client.saveTask({ toggleEnabled: false }),
    () => client.removeTask({ taskId: "  " }),
    () => client.runNow({ taskId: "" }),
  ]) {
    await assert.rejects(
      invalidCall,
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
  }
  assert.equal(calls.length, 0);

  const listed = await client.listTasks();
  const saved = await client.saveTask({
    task: { name: "Daily Review", prompt: "check logs", enabled: true, kind: "daily", dailyTime: "09:00" },
  });
  const markedAll = await client.saveTask({ markAllSeen: true });
  const toggled = await client.saveTask({ task: { id: "t-1" }, toggleEnabled: false });
  const ran = await client.runNow({ taskId: "t-1" });
  const due = await client.checkDue();
  const removed = await client.removeTask({ taskId: "t-1" });

  assert.equal(calls[0].capability, "wakeups.schedule");
  assert.equal(calls[0].action, "list");
  assert.equal(calls[0].payload.scope, "tasks");
  assert.equal(listed.tasks.length, 1);
  assert.equal(saved.task.id, "t-1");
  assert.equal(markedAll.markedCount, 3);
  assert.equal(toggled.task.enabled, false);
  assert.equal(ran.sessionId, "sess-run");
  assert.equal(due.triggered, 1);
  assert.deepEqual(removed, { ok: true, taskId: "t-1" });
});

test("WorktreeClient and WakeupsClient end-to-end via createTestHarness and permission checks", async () => {
  const seen = [];
  const plugin = definePlugin({
    id: "com.example.collabwt",
    version: "1.0.0",
    setup(ctx) {
      const worktree = createWorktreeClient((cap, action, payload) => ctx.capability(cap, action, payload));
      const wakeups = createWakeupsClient((cap, action, payload) => ctx.capability(cap, action, payload));

      ctx.tool("probe_both", async () => {
        const cfg = await worktree.getConfig();
        const tasks = await wakeups.listTasks();
        return { output: { cfg, tasks } };
      });
    },
  });

  const harness = await createTestHarness(plugin, {
    sessionId: "sess-e2e",
    capabilities: ["workspace.worktree", "wakeups.schedule"],
    handlers: {
      capabilities: {
        "workspace.worktree": (req) => {
          seen.push({ cap: req.capability, action: req.action, sessionId: req.sessionId });
          return {
            data: {
              config: { rootDir: "", fetchFirst: false, autoClean: false, keepLimit: 15 },
              resolvedRootDir: "/wt",
            },
          };
        },
        "wakeups.schedule": (req) => {
          seen.push({ cap: req.capability, action: req.action, scope: req.payload?.scope });
          return { data: { tasks: [], unseenFailureCount: 0, serverNowUnixMs: 1700000000000 } };
        },
      },
    },
  });
  try {
    const { result } = await harness.callTool("probe_both", {});
    assert.deepEqual(seen, [
      { cap: "workspace.worktree", action: "get_config", sessionId: "sess-e2e" },
      { cap: "wakeups.schedule", action: "list", scope: "tasks" },
    ]);
    assert.equal(result.output.cfg.config.keepLimit, 15);
    assert.deepEqual(result.output.tasks.tasks, []);
  } finally {
    await harness.close();
  }

  // 未授权 workspace.worktree 时必须以 permission_denied 拒绝。
  const deniedHarness = await createTestHarness(plugin);
  try {
    await assert.rejects(
      () => deniedHarness.callTool("probe_both", {}),
      (err) => err instanceof PluginError && err.code === "permission_denied",
    );
  } finally {
    await deniedHarness.close();
  }
});
