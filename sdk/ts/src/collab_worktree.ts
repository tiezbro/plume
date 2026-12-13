/**
 * Plume 插件体系受管工作树能力（workspace.worktree）与持久化定时唤醒能力（wakeups.schedule）的
 * TypeScript 契约类型、动作常量与类型化客户端工厂。
 * 与 Go 契约包 `pkg/pluginapi/collab_worktree.go` 和 `pkg/pluginsdk/clients_collab_worktree.go` 严格 1:1 对齐。
 */

import { PluginError } from "./protocol.ts";
import type { CapabilityCaller } from "./peer.ts";

/** 受管工作树能力名（与只读 workspace.git 正交）。 */
export const CAP_WORKTREE = "workspace.worktree" as const;

/** 持久化定时唤醒能力名。 */
export const CAP_WAKEUPS_SCHEDULE = "wakeups.schedule" as const;

/** workspace.worktree 能力路由支持的全部 9 个动作常量。 */
export const WORKTREE_ACTION_STATUS = "status" as const;
export const WORKTREE_ACTION_LIST = "list" as const;
export const WORKTREE_ACTION_GET_CONFIG = "get_config" as const;
export const WORKTREE_ACTION_SAVE_CONFIG = "save_config" as const;
export const WORKTREE_ACTION_SET_PROJECT_PICK = "set_project_pick" as const;
export const WORKTREE_ACTION_SYNC = "sync" as const;
export const WORKTREE_ACTION_MERGE = "merge" as const;
export const WORKTREE_ACTION_REMOVE = "remove" as const;
export const WORKTREE_ACTION_CLEAN = "clean" as const;

export const WORKTREE_ACTIONS = [
  WORKTREE_ACTION_STATUS,
  WORKTREE_ACTION_LIST,
  WORKTREE_ACTION_GET_CONFIG,
  WORKTREE_ACTION_SAVE_CONFIG,
  WORKTREE_ACTION_SET_PROJECT_PICK,
  WORKTREE_ACTION_SYNC,
  WORKTREE_ACTION_MERGE,
  WORKTREE_ACTION_REMOVE,
  WORKTREE_ACTION_CLEAN,
] as const;

export type WorktreeAction = (typeof WORKTREE_ACTIONS)[number];

/** wakeups.schedule/list 查询持久化定时任务列表时固定携带的作用域标识。 */
export const WAKEUP_SCOPE_TASKS = "tasks" as const;

/** wakeups.schedule 持久化定时回合管理支持的全部 5 个动作常量。 */
export const WAKEUP_ACTION_LIST = "list" as const;
export const WAKEUP_ACTION_SAVE = "save" as const;
export const WAKEUP_ACTION_REMOVE = "remove" as const;
export const WAKEUP_ACTION_RUN_NOW = "run_now" as const;
export const WAKEUP_ACTION_CHECK_DUE = "check_due" as const;

export const WAKEUP_ACTIONS = [
  WAKEUP_ACTION_LIST,
  WAKEUP_ACTION_SAVE,
  WAKEUP_ACTION_REMOVE,
  WAKEUP_ACTION_RUN_NOW,
  WAKEUP_ACTION_CHECK_DUE,
] as const;

export type WakeupAction = (typeof WAKEUP_ACTIONS)[number];

/** 持久化定时任务调度周期类型枚举。 */
export const SCHEDULED_TASK_KINDS = ["daily", "interval"] as const;
export type ScheduledTaskKind = (typeof SCHEDULED_TASK_KINDS)[number];

/** 持久化定时任务最近一次运行状态枚举。 */
export const SCHEDULED_TASK_STATUSES = ["idle", "running", "done", "failed"] as const;
export type ScheduledTaskStatus = (typeof SCHEDULED_TASK_STATUSES)[number];

/** 受管工作树持久化全局配置（与 worktree.json 1:1 对齐）。 */
export interface WorktreeConfig {
  rootDir: string;
  fetchFirst: boolean;
  autoClean: boolean;
  keepLimit: number;
}

export interface WorktreeStatusRequest {
  sessionId?: string;
  projectId?: string;
  refresh?: boolean;
}

export interface WorktreeStatusResponse {
  sessionId?: string;
  projectId?: string;
  projectPicked?: boolean;
  hasActiveWorktree?: boolean;
  branch?: string;
  base?: string;
  root?: string;
  cwd?: string;
  repoRoot?: string;
  subDir?: string;
  detached?: boolean;
  error?: string;
  exists?: boolean;
  dirty?: boolean;
  uncommitted?: string[];
  unmergedCount?: number;
  behindCount?: number;
  conflicted?: boolean;
  conflictFiles?: string[];
  currentBranch?: string;
  branchExists?: boolean;
  baseExists?: boolean;
  createdAt?: number;
  updatedAt?: number;
}

export interface WorktreeManagedItem {
  sessionId: string;
  projectId?: string;
  hasActiveWorktree?: boolean;
  branch?: string;
  base?: string;
  root?: string;
  cwd?: string;
  repoRoot?: string;
  subDir?: string;
  detached?: boolean;
  error?: string;
  exists?: boolean;
  dirty?: boolean;
  uncommitted?: string[];
  unmergedCount?: number;
  behindCount?: number;
  conflicted?: boolean;
  conflictFiles?: string[];
  currentBranch?: string;
  branchExists?: boolean;
  baseExists?: boolean;
  createdAt?: number;
  updatedAt?: number;
  active?: boolean;
}

export interface WorktreeListRequest {
  refresh?: boolean;
}

export interface WorktreeListResponse {
  items: WorktreeManagedItem[];
  config: WorktreeConfig;
  resolvedRootDir?: string;
}

export interface WorktreeGetConfigRequest {}

export interface WorktreeSaveConfigRequest {
  config: WorktreeConfig;
}

export interface WorktreeConfigResponse {
  config: WorktreeConfig;
  resolvedRootDir?: string;
}

export interface WorktreeSetProjectPickRequest {
  projectId: string;
  enabled: boolean;
}

export interface WorktreeSetProjectPickResponse {
  projectId: string;
  enabled: boolean;
}

export interface WorktreeSyncRequest {
  sessionId: string;
  abort?: boolean;
}

export interface WorktreeSyncResponse {
  alreadyUpToDate?: boolean;
  commits?: number;
  uncommittedCount?: number;
  conflicted?: boolean;
  conflictFiles?: string[];
  baseBranch?: string;
  aborted?: boolean;
}

export interface WorktreeMergeRequest {
  sessionId: string;
}

export interface WorktreeMergeResponse {
  alreadyUpToDate?: boolean;
  commits?: number;
  uncommittedCount?: number;
  conflictFiles?: string[];
  elsewherePath?: string;
  mergedCommit?: string;
  method?: string;
  baseBranch?: string;
  sourceBranch?: string;
}

export interface WorktreeRemoveRequest {
  sessionId: string;
  force?: boolean;
  clearErrorOnly?: boolean;
}

export interface WorktreeRemoveResponse {
  ok: boolean;
  sessionId: string;
  branch?: string;
}

export interface WorktreeCleanRequest {
  ignoreAutoCleanFlag?: boolean;
}

export interface WorktreeCleanResponse {
  cleanedSessionIds?: string[];
  skippedDirty?: number;
  skippedActive?: number;
}

/** 持久化定时唤醒任务配置与最近运行快照（与 plugins/plume.scheduled/tasks.json 1:1 无损兼容）。 */
export interface ScheduledTask {
  id: string;
  name: string;
  prompt: string;
  projectId?: string;
  cwd?: string;
  agentId?: string;
  enabled: boolean;
  kind: ScheduledTaskKind;
  dailyTime?: string;
  intervalMinutes?: number;
  lastRunAt?: number;
  lastSessionId?: string;
  lastStatus?: ScheduledTaskStatus;
  lastError?: string;
  unseenFailure?: boolean;
  createdAt: number;
  updatedAt: number;
  nextRunAt?: number;
}

export interface ScheduledTaskListRequest {
  scope?: typeof WAKEUP_SCOPE_TASKS;
}

export interface ScheduledTaskListResponse {
  tasks: ScheduledTask[];
  unseenFailureCount: number;
  serverNowUnixMs: number;
}

export interface ScheduledTaskSaveRequest {
  task?: Partial<ScheduledTask>;
  markSeen?: boolean;
  markAllSeen?: boolean;
  toggleEnabled?: boolean;
}

export interface ScheduledTaskSaveResponse {
  task: ScheduledTask;
  markedCount?: number;
}

export interface ScheduledTaskRemoveRequest {
  taskId: string;
}

export interface ScheduledTaskRemoveResponse {
  ok: boolean;
  taskId: string;
}

export interface ScheduledTaskRunNowRequest {
  taskId: string;
}

export interface ScheduledTaskRunNowResponse {
  task: ScheduledTask;
  sessionId?: string;
}

export interface ScheduledTaskCheckDueRequest {}

export interface ScheduledTaskCheckDueResponse {
  triggered: number;
  tasks: ScheduledTask[];
  unseenFailureCount: number;
}

/** 封装受管 Git 工作树操作能力（workspace.worktree）的类型化客户端接口。 */
export interface WorktreeClient {
  status(req?: WorktreeStatusRequest): Promise<WorktreeStatusResponse>;
  list(req?: WorktreeListRequest): Promise<WorktreeListResponse>;
  getConfig(req?: WorktreeGetConfigRequest): Promise<WorktreeConfigResponse>;
  saveConfig(req: WorktreeSaveConfigRequest): Promise<WorktreeConfigResponse>;
  setProjectPick(req: WorktreeSetProjectPickRequest): Promise<WorktreeSetProjectPickResponse>;
  sync(req: WorktreeSyncRequest): Promise<WorktreeSyncResponse>;
  merge(req: WorktreeMergeRequest): Promise<WorktreeMergeResponse>;
  remove(req: WorktreeRemoveRequest): Promise<WorktreeRemoveResponse>;
  clean(req?: WorktreeCleanRequest): Promise<WorktreeCleanResponse>;
}

/** 封装宿主持久化定时唤醒能力（wakeups.schedule）的类型化客户端接口。 */
export interface WakeupsClient {
  listTasks(req?: ScheduledTaskListRequest): Promise<ScheduledTaskListResponse>;
  saveTask(req: ScheduledTaskSaveRequest): Promise<ScheduledTaskSaveResponse>;
  removeTask(req: ScheduledTaskRemoveRequest): Promise<ScheduledTaskRemoveResponse>;
  runNow(req: ScheduledTaskRunNowRequest): Promise<ScheduledTaskRunNowResponse>;
  checkDue(req?: ScheduledTaskCheckDueRequest): Promise<ScheduledTaskCheckDueResponse>;
}

function isNonEmptyText(v: unknown): v is string {
  return typeof v === "string" && v.trim() !== "";
}

/** 基于受控能力调用函数构造 WorktreeClient 实例。 */
export function createWorktreeClient(callCapability: CapabilityCaller): WorktreeClient {
  return {
    status: async (req: WorktreeStatusRequest = {}): Promise<WorktreeStatusResponse> => {
      const res = await callCapability(
        CAP_WORKTREE,
        WORKTREE_ACTION_STATUS,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as WorktreeStatusResponse;
    },
    list: async (req: WorktreeListRequest = {}): Promise<WorktreeListResponse> => {
      const res = await callCapability(
        CAP_WORKTREE,
        WORKTREE_ACTION_LIST,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as WorktreeListResponse;
    },
    getConfig: async (req: WorktreeGetConfigRequest = {}): Promise<WorktreeConfigResponse> => {
      const res = await callCapability(
        CAP_WORKTREE,
        WORKTREE_ACTION_GET_CONFIG,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as WorktreeConfigResponse;
    },
    saveConfig: async (req: WorktreeSaveConfigRequest): Promise<WorktreeConfigResponse> => {
      if (!req || typeof req.config !== "object" || req.config === null) {
        throw new PluginError("invalid_argument", "workspace.worktree save_config requires config");
      }
      const res = await callCapability(
        CAP_WORKTREE,
        WORKTREE_ACTION_SAVE_CONFIG,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as WorktreeConfigResponse;
    },
    setProjectPick: async (
      req: WorktreeSetProjectPickRequest,
    ): Promise<WorktreeSetProjectPickResponse> => {
      if (!req || !isNonEmptyText(req.projectId)) {
        throw new PluginError(
          "invalid_argument",
          "workspace.worktree set_project_pick requires non-empty projectId",
        );
      }
      const res = await callCapability(
        CAP_WORKTREE,
        WORKTREE_ACTION_SET_PROJECT_PICK,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as WorktreeSetProjectPickResponse;
    },
    sync: async (req: WorktreeSyncRequest): Promise<WorktreeSyncResponse> => {
      if (!req || !isNonEmptyText(req.sessionId)) {
        throw new PluginError("invalid_argument", "workspace.worktree sync requires non-empty sessionId");
      }
      const res = await callCapability(
        CAP_WORKTREE,
        WORKTREE_ACTION_SYNC,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as WorktreeSyncResponse;
    },
    merge: async (req: WorktreeMergeRequest): Promise<WorktreeMergeResponse> => {
      if (!req || !isNonEmptyText(req.sessionId)) {
        throw new PluginError("invalid_argument", "workspace.worktree merge requires non-empty sessionId");
      }
      const res = await callCapability(
        CAP_WORKTREE,
        WORKTREE_ACTION_MERGE,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as WorktreeMergeResponse;
    },
    remove: async (req: WorktreeRemoveRequest): Promise<WorktreeRemoveResponse> => {
      if (!req || !isNonEmptyText(req.sessionId)) {
        throw new PluginError("invalid_argument", "workspace.worktree remove requires non-empty sessionId");
      }
      const res = await callCapability(
        CAP_WORKTREE,
        WORKTREE_ACTION_REMOVE,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as WorktreeRemoveResponse;
    },
    clean: async (req: WorktreeCleanRequest = {}): Promise<WorktreeCleanResponse> => {
      const res = await callCapability(
        CAP_WORKTREE,
        WORKTREE_ACTION_CLEAN,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as WorktreeCleanResponse;
    },
  };
}

/** 基于受控能力调用函数构造 WakeupsClient 实例。 */
export function createWakeupsClient(callCapability: CapabilityCaller): WakeupsClient {
  return {
    listTasks: async (req: ScheduledTaskListRequest = {}): Promise<ScheduledTaskListResponse> => {
      const payload = { ...req, scope: WAKEUP_SCOPE_TASKS };
      const res = await callCapability(
        CAP_WAKEUPS_SCHEDULE,
        WAKEUP_ACTION_LIST,
        payload as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as ScheduledTaskListResponse;
    },
    saveTask: async (req: ScheduledTaskSaveRequest): Promise<ScheduledTaskSaveResponse> => {
      if (!req || typeof req !== "object") {
        throw new PluginError("invalid_argument", "wakeups.schedule save requires request object");
      }
      if (!req.markAllSeen) {
        if (req.markSeen || req.toggleEnabled !== undefined) {
          if (!isNonEmptyText(req.task?.id)) {
            throw new PluginError("invalid_argument", "wakeups.schedule save requires non-empty task.id");
          }
        } else if (!isNonEmptyText(req.task?.name) || !isNonEmptyText(req.task?.prompt)) {
          throw new PluginError(
            "invalid_argument",
            "wakeups.schedule save requires non-empty task.name and task.prompt",
          );
        }
      }
      const res = await callCapability(
        CAP_WAKEUPS_SCHEDULE,
        WAKEUP_ACTION_SAVE,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as ScheduledTaskSaveResponse;
    },
    removeTask: async (req: ScheduledTaskRemoveRequest): Promise<ScheduledTaskRemoveResponse> => {
      if (!req || !isNonEmptyText(req.taskId)) {
        throw new PluginError("invalid_argument", "wakeups.schedule remove requires non-empty taskId");
      }
      const res = await callCapability(
        CAP_WAKEUPS_SCHEDULE,
        WAKEUP_ACTION_REMOVE,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as ScheduledTaskRemoveResponse;
    },
    runNow: async (req: ScheduledTaskRunNowRequest): Promise<ScheduledTaskRunNowResponse> => {
      if (!req || !isNonEmptyText(req.taskId)) {
        throw new PluginError("invalid_argument", "wakeups.schedule run_now requires non-empty taskId");
      }
      const res = await callCapability(
        CAP_WAKEUPS_SCHEDULE,
        WAKEUP_ACTION_RUN_NOW,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as ScheduledTaskRunNowResponse;
    },
    checkDue: async (req: ScheduledTaskCheckDueRequest = {}): Promise<ScheduledTaskCheckDueResponse> => {
      const res = await callCapability(
        CAP_WAKEUPS_SCHEDULE,
        WAKEUP_ACTION_CHECK_DUE,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as ScheduledTaskCheckDueResponse;
    },
  };
}
