/**
 * 验证 workspace.worktree 与 wakeups.schedule 持久化定时唤醒契约在 TypeScript SDK 的能力白名单、
 * 动作常量、参数早校验、端到端假宿主往返及未授权拒绝行为。
 */

import test from "node:test";
import assert from "node:assert/strict";

import {
  CAPABILITIES,
  CAP_PARENT_ENQUEUE,
  CAP_SESSIONS_SUBSESSION,
  CAP_WAKEUPS_SCHEDULE,
  CAP_WORKTREE,
  CHILD_SESSION_MODES,
  CHILD_SESSION_MODE_READONLY_DETAIL,
  CHILD_SESSION_MODE_SINGLE,
  CHILD_SESSION_MODE_TABS,
  COLLAB_TASK_ORIGINS,
  COLLAB_TASK_ORIGIN_LOCAL,
  COLLAB_TASK_ORIGIN_PROVIDER_NATIVE,
  COLLAB_TASK_ORIGIN_SIDECHAT,
  COLLAB_TASK_ORIGIN_SPAWN,
  COLLAB_TASK_STATES,
  COLLAB_TASK_STATE_DONE,
  COLLAB_TASK_STATE_FAILED,
  COLLAB_TASK_STATE_QUEUED,
  COLLAB_TASK_STATE_RUNNING,
  COLLAB_TASK_STATE_STOPPED,
  PARENT_DELIVER_MODES,
  PARENT_DELIVER_MODE_ENQUEUE,
  PARENT_DELIVER_MODE_SEND,
  PARENT_DELIVER_MODE_STEER,
  PARENT_ENQUEUE_ACTIONS,
  PARENT_ENQUEUE_ACTION_CLEAR,
  PARENT_ENQUEUE_ACTION_ENQUEUE,
  PARENT_ENQUEUE_ACTION_LIST,
  PARENT_ENQUEUE_ACTION_SEND,
  PARENT_ENQUEUE_ACTION_STEER,
  PluginError,
  SCHEDULED_TASK_KINDS,
  SCHEDULED_TASK_STATUSES,
  SUBSESSION_ACTIONS,
  SUBSESSION_ACTION_CANCEL_TASK,
  SUBSESSION_ACTION_GET_TASK,
  SUBSESSION_ACTION_LAUNCH,
  SUBSESSION_ACTION_LIST_TASKS,
  SUBSESSION_ACTION_LIST_TOOLS,
  SUBSESSION_ACTION_REGISTER_TASK,
  SUBSESSION_ACTION_REPORT,
  SUBSESSION_ACTION_START,
  SUBSESSION_ACTION_UPDATE_TASK,
  SUBSESSION_ACTION_WAIT,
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
  createParentQueueClient,
  createSubsessionsClient,
  createWakeupsClient,
  createWorktreeClient,
  definePlugin,
  isCollabTaskStateActive,
  isCollabTaskStateTerminal,
  isValidCapability,
  isValidCollabTaskOrigin,
  isValidCollabTaskState,
  isValidParentDeliverMode,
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
        return {
          data: {
            sessionId: "s1",
            projectPicked: true,
            hasActiveWorktree: true,
            branch: "plume/session-s1",
            running: true,
            archived: false,
          },
        };
      case "list":
        return {
          data: {
            items: [{ sessionId: "s1", projectId: "proj-1", projectName: "Plume App", active: true }],
            config: { rootDir: "", fetchFirst: false, autoClean: false, keepLimit: 15 },
            resolvedRootDir: "/wt",
          },
        };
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
  assert.equal(st.running, true);
  assert.equal(st.archived, false);
  assert.equal(list.items.length, 1);
  assert.equal(list.items[0].projectName, "Plume App");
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
        return {
          data: {
            tasks: [sampleTask],
            unseenFailureCount: 1,
            serverNowUnixMs: 1700000010000,
            sessionStatuses: {
              "sess-1": { exists: true, running: true, waitingApproval: true },
            },
          },
        };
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

test("child_session, sessions.subsession, and parent.enqueue constants and validators", () => {
  assert.equal(CAP_SESSIONS_SUBSESSION, "sessions.subsession");
  assert.equal(CAP_PARENT_ENQUEUE, "parent.enqueue");
  assert.ok(CAPABILITIES.includes(CAP_SESSIONS_SUBSESSION));
  assert.ok(CAPABILITIES.includes(CAP_PARENT_ENQUEUE));
  assert.equal(isValidCapability(CAP_SESSIONS_SUBSESSION), true);
  assert.equal(isValidCapability(CAP_PARENT_ENQUEUE), true);

  assert.deepEqual([...CHILD_SESSION_MODES], [
    CHILD_SESSION_MODE_SINGLE,
    CHILD_SESSION_MODE_TABS,
    CHILD_SESSION_MODE_READONLY_DETAIL,
  ]);
  assert.deepEqual([...SUBSESSION_ACTIONS], [
    SUBSESSION_ACTION_LAUNCH,
    SUBSESSION_ACTION_START,
    SUBSESSION_ACTION_WAIT,
    SUBSESSION_ACTION_REPORT,
    SUBSESSION_ACTION_REGISTER_TASK,
    SUBSESSION_ACTION_UPDATE_TASK,
    SUBSESSION_ACTION_GET_TASK,
    SUBSESSION_ACTION_LIST_TASKS,
    SUBSESSION_ACTION_CANCEL_TASK,
    SUBSESSION_ACTION_LIST_TOOLS,
  ]);
  assert.deepEqual([...SUBSESSION_ACTIONS], [
    "launch",
    "start",
    "wait",
    "report",
    "register_task",
    "update_task",
    "get_task",
    "list_tasks",
    "cancel_task",
    "list_tools",
  ]);
  assert.deepEqual([...COLLAB_TASK_STATES], [
    COLLAB_TASK_STATE_QUEUED,
    COLLAB_TASK_STATE_RUNNING,
    COLLAB_TASK_STATE_DONE,
    COLLAB_TASK_STATE_FAILED,
    COLLAB_TASK_STATE_STOPPED,
  ]);
  assert.equal(isValidCollabTaskState("running"), true);
  assert.equal(isValidCollabTaskState("invalid"), false);
  assert.equal(isCollabTaskStateActive("queued"), true);
  assert.equal(isCollabTaskStateActive("done"), false);
  assert.equal(isCollabTaskStateTerminal("stopped"), true);
  assert.equal(isCollabTaskStateTerminal("running"), false);

  assert.deepEqual([...COLLAB_TASK_ORIGINS], [
    COLLAB_TASK_ORIGIN_LOCAL,
    COLLAB_TASK_ORIGIN_PROVIDER_NATIVE,
    COLLAB_TASK_ORIGIN_SIDECHAT,
    COLLAB_TASK_ORIGIN_SPAWN,
  ]);
  assert.equal(isValidCollabTaskOrigin("provider_native"), true);
  assert.equal(isValidCollabTaskOrigin("custom"), false);

  assert.deepEqual([...PARENT_ENQUEUE_ACTIONS], [
    PARENT_ENQUEUE_ACTION_ENQUEUE,
    PARENT_ENQUEUE_ACTION_SEND,
    PARENT_ENQUEUE_ACTION_STEER,
    PARENT_ENQUEUE_ACTION_CLEAR,
    PARENT_ENQUEUE_ACTION_LIST,
  ]);
  assert.deepEqual([...PARENT_ENQUEUE_ACTIONS], ["enqueue", "send", "steer", "clear", "list"]);
  assert.deepEqual([...PARENT_DELIVER_MODES], [
    PARENT_DELIVER_MODE_ENQUEUE,
    PARENT_DELIVER_MODE_SEND,
    PARENT_DELIVER_MODE_STEER,
  ]);
  assert.equal(isValidParentDeliverMode("steer"), true);
  assert.equal(isValidParentDeliverMode("drop"), false);
});

test("createSubsessionsClient validates required fields and forwards all 10 actions", async () => {
  const calls = [];
  const nativeTask = {
    id: "ns-a1b2c3",
    parentSessionId: "p1",
    origin: "provider_native",
    state: "running",
    provider: "codex",
  };
  const client = createSubsessionsClient(async (capability, action, payload) => {
    calls.push({ capability, action, payload });
    switch (action) {
      case "launch":
        return { data: { ok: true, sessionId: "child-1", parentSessionId: "p1", worktreeBranch: "plume/child-1" } };
      case "start":
        return { data: { ok: true, sessionId: payload.sessionId, turnId: "t-1" } };
      case "wait":
        return { data: { taskId: payload.taskId, state: "done", task: { ...nativeTask, state: "done" } } };
      case "report":
        return { data: { sessionId: payload.sessionId, state: "done", summary: "ok" } };
      case "register_task":
        return { data: { task: payload.task, version: 1 } };
      case "update_task":
        return { data: { task: { ...nativeTask, state: payload.state ?? "done" }, version: 2 } };
      case "get_task":
        return { data: { found: true, task: nativeTask } };
      case "list_tasks":
        return { data: { parentSessionId: "p1", tasks: [nativeTask], version: 2 } };
      case "cancel_task":
        return { data: { ok: true, cancelled: 1, cancelledIds: ["ns-a1b2c3"], version: 3 } };
      case "list_tools":
        return { data: { tools: [{ name: "read_file", source: "builtin", readOnly: true }] } };
      default:
        throw new PluginError("invalid_argument", `unexpected action ${action}`);
    }
  });

  for (const invalidCall of [
    () => client.launch({ forkUpToSeq: -1 }),
    () => client.launch({ startTurn: true, prompt: "  " }),
    () => client.start({ sessionId: "", prompt: "go" }),
    () => client.start({ sessionId: "child-1", prompt: "  " }),
    () => client.wait({}),
    () => client.wait({ taskId: "t1", timeoutMs: -1 }),
    () => client.wait({ taskId: "t1", timeoutMs: Number.NaN }),
    () => client.report({}),
    () => client.registerTask({ task: { id: "", parentSessionId: "p1", state: "queued" } }),
    () => client.registerTask({ task: { id: "t1", parentSessionId: " ", state: "queued" } }),
    () => client.registerTask({ task: { id: "t1", parentSessionId: "p1", state: "bad" } }),
    () => client.registerTask({ task: { id: "t1", parentSessionId: "p1", state: "queued", origin: "bad" } }),
    () => client.updateTask({ taskId: " " }),
    () => client.updateTask({ taskId: "t1", state: "bad" }),
    () => client.getTask({}),
    () => client.listTasks({ state: "bad" }),
    () => client.listTasks({ origin: "bad" }),
    () => client.cancelTask({}),
  ]) {
    await assert.rejects(
      invalidCall,
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
  }
  assert.equal(calls.length, 0);

  const launched = await client.launch({ parentSessionId: "p1", role: "reviewer", readOnly: true, useWorktree: true });
  const started = await client.start({ sessionId: launched.sessionId, isContinue: true });
  const waited = await client.wait({ taskId: "ns-a1b2c3", timeoutMs: 1000 });
  const reported = await client.report({ sessionId: launched.sessionId });
  const registered = await client.registerTask({ task: nativeTask });
  const updated = await client.updateTask({ taskId: "ns-a1b2c3", state: "done", memoryOnly: true });
  const got = await client.getTask({ parentSessionId: "p1", query: "ns-a1b2c3" });
  const listed = await client.listTasks({ parentSessionId: "p1", origin: "provider_native" });
  const cancelled = await client.cancelTask({ parentSessionId: "p1", cancelAll: true, reason: "parent_truncated" });
  const tools = await client.listTools({ sessionId: launched.sessionId, readOnly: true });

  assert.deepEqual(
    calls.map((c) => [c.capability, c.action]),
    SUBSESSION_ACTIONS.map((a) => ["sessions.subsession", a]),
  );
  assert.equal(launched.sessionId, "child-1");
  assert.equal(started.turnId, "t-1");
  assert.equal(waited.state, "done");
  assert.equal(reported.summary, "ok");
  assert.equal(registered.task.childSessionId, undefined);
  assert.equal(updated.version, 2);
  assert.equal(got.found, true);
  assert.equal(listed.tasks.length, 1);
  assert.equal(cancelled.cancelled, 1);
  assert.equal(tools.tools[0].name, "read_file");
});

test("createParentQueueClient validates required fields and forwards all 5 actions", async () => {
  const calls = [];
  const client = createParentQueueClient(async (capability, action, payload) => {
    calls.push({ capability, action, payload });
    switch (action) {
      case "enqueue":
        return { data: { ok: true, parentSessionId: "p1", queueItemId: "q-1", queued: true, pumped: true, queueLen: 1 } };
      case "send":
        return { data: { ok: true, sessionId: "p1", turnId: "turn-9" } };
      case "steer":
        return { data: { ok: true, parentSessionId: "p1" } };
      case "clear":
        return { data: { ok: true, parentSessionId: "p1", cleared: 1, removedIds: ["q-1"], queueLen: 0 } };
      case "list":
        return { data: { parentSessionId: "p1", items: [{ queueItemId: "q-1", text: "go", origin: "child" }], queueLen: 1 } };
      default:
        throw new PluginError("invalid_argument", `unexpected action ${action}`);
    }
  });

  for (const invalidCall of [
    () => client.enqueue({ text: "hello" }),
    () => client.enqueue({ parentSessionId: "p1", text: "   " }),
    () => client.enqueue({ parentSessionId: "p1", text: "hello", deliverMode: "bad" }),
    () => client.send({ sessionId: "p1", text: "" }),
    () => client.steer({ text: "adjust" }),
    () => client.clear({}),
    () => client.list({}),
  ]) {
    await assert.rejects(
      invalidCall,
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
  }
  assert.equal(calls.length, 0);

  const steerInput = { parentSessionId: "p1", text: "优先检查边界" };
  const enq = await client.enqueue({ parentSessionId: "p1", childId: "c1", taskId: "t1", origin: "child", text: "执行修复", pumpIfIdle: true });
  const sent = await client.send({ sessionId: "p1", text: "立即执行" });
  const steered = await client.steer(steerInput);
  const cleared = await client.clear({ parentSessionId: "p1", childId: "c1" });
  const listed = await client.list({ parentSessionId: "p1", origin: "child" });

  assert.deepEqual(
    calls.map((c) => [c.capability, c.action]),
    PARENT_ENQUEUE_ACTIONS.map((a) => ["parent.enqueue", a]),
  );
  assert.equal(calls[2].payload.steer, true);
  assert.equal(steerInput.steer, undefined);
  assert.equal(enq.queued, true);
  assert.equal(enq.pumped, true);
  assert.equal(sent.turnId, "turn-9");
  assert.equal(steered.ok, true);
  assert.equal(cleared.cleared, 1);
  assert.equal(listed.items.length, 1);
});

test("SubsessionsClient and ParentQueueClient end-to-end via createTestHarness and permission checks", async () => {
  const seen = [];
  const plugin = definePlugin({
    id: "com.example.collabsub",
    version: "1.0.0",
    setup(ctx) {
      const subsessions = createSubsessionsClient((cap, action, payload) => ctx.capability(cap, action, payload));
      const parentQueue = createParentQueueClient((cap, action, payload) => ctx.capability(cap, action, payload));

      ctx.tool("probe_sub_and_pq", async () => {
        const tools = await subsessions.listTools({ readOnly: true });
        const enq = await parentQueue.enqueue({
          parentSessionId: "p-e2e",
          childId: "c-e2e",
          origin: "child",
          text: "回报结论",
          pumpIfIdle: true,
        });
        return { output: { tools, enq } };
      });
    },
  });

  const harness = await createTestHarness(plugin, {
    sessionId: "c-e2e",
    capabilities: [CAP_SESSIONS_SUBSESSION, CAP_PARENT_ENQUEUE],
    handlers: {
      capabilities: {
        [CAP_SESSIONS_SUBSESSION]: (req) => {
          seen.push({ cap: req.capability, action: req.action });
          return { data: { tools: [{ name: "read_file", readOnly: true }] } };
        },
        [CAP_PARENT_ENQUEUE]: (req) => {
          seen.push({ cap: req.capability, action: req.action, parentSessionId: req.payload?.parentSessionId });
          return { data: { ok: true, parentSessionId: "p-e2e", queueItemId: "q-e2e", queued: true, queueLen: 1 } };
        },
      },
    },
  });
  try {
    const { result } = await harness.callTool("probe_sub_and_pq", {});
    assert.deepEqual(seen, [
      { cap: "sessions.subsession", action: "list_tools" },
      { cap: "parent.enqueue", action: "enqueue", parentSessionId: "p-e2e" },
    ]);
    assert.equal(result.output.tools.tools.length, 1);
    assert.equal(result.output.enq.queueItemId, "q-e2e");
  } finally {
    await harness.close();
  }

  const deniedHarness = await createTestHarness(plugin);
  try {
    await assert.rejects(
      () => deniedHarness.callTool("probe_sub_and_pq", {}),
      (err) => err instanceof PluginError && err.code === "permission_denied",
    );
  } finally {
    await deniedHarness.close();
  }
});
