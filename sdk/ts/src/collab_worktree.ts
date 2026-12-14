/**
 * Plume 插件体系协作轨道公共 TypeScript 契约类型、动作常量与类型化客户端工厂：
 * 覆盖受管工作树（workspace.worktree）、持久化定时唤醒（wakeups.schedule）、
 * child_session 子会话视图状态、父子任务调度（sessions.subsession）与父会话派单队列（parent.enqueue）。
 * 与 Go 契约包 `pkg/pluginapi/{collab_worktree,collab_subsessions}.go` 及
 * `pkg/pluginsdk/{clients_collab_worktree,clients_collab_subsessions}.go` 严格 1:1 对齐。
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
  running?: boolean;
  archived?: boolean;
  createdAt?: number;
  updatedAt?: number;
}

export interface WorktreeManagedItem {
  sessionId: string;
  projectId?: string;
  projectName?: string;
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

export interface ScheduledTaskSessionStatus {
  exists: boolean;
  running?: boolean;
  waitingApproval?: boolean;
}

export interface ScheduledTaskListResponse {
  tasks: ScheduledTask[];
  unseenFailureCount: number;
  serverNowUnixMs: number;
  sessionStatuses?: Record<string, ScheduledTaskSessionStatus>;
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

/** 父子会话与协作任务调度能力名（镜像 pkg/pluginapi.CapSessionsSubsession）。 */
export const CAP_SESSIONS_SUBSESSION = "sessions.subsession" as const;

/** 父会话安全派单与排队管理能力名（镜像 pkg/pluginapi.CapParentEnqueue）。 */
export const CAP_PARENT_ENQUEUE = "parent.enqueue" as const;

/** child_session 子会话视图支持的 3 种展示形态枚举。 */
export const CHILD_SESSION_MODE_SINGLE = "single" as const;
export const CHILD_SESSION_MODE_TABS = "tabs" as const;
export const CHILD_SESSION_MODE_READONLY_DETAIL = "readonly_detail" as const;

export const CHILD_SESSION_MODES = [
  CHILD_SESSION_MODE_SINGLE,
  CHILD_SESSION_MODE_TABS,
  CHILD_SESSION_MODE_READONLY_DETAIL,
] as const;

export type ChildSessionMode = (typeof CHILD_SESSION_MODES)[number];

/** sessions.subsession 能力路由支持的全部 10 个动作常量。 */
export const SUBSESSION_ACTION_LAUNCH = "launch" as const;
export const SUBSESSION_ACTION_START = "start" as const;
export const SUBSESSION_ACTION_WAIT = "wait" as const;
export const SUBSESSION_ACTION_REPORT = "report" as const;
export const SUBSESSION_ACTION_REGISTER_TASK = "register_task" as const;
export const SUBSESSION_ACTION_UPDATE_TASK = "update_task" as const;
export const SUBSESSION_ACTION_GET_TASK = "get_task" as const;
export const SUBSESSION_ACTION_LIST_TASKS = "list_tasks" as const;
export const SUBSESSION_ACTION_CANCEL_TASK = "cancel_task" as const;
export const SUBSESSION_ACTION_LIST_TOOLS = "list_tools" as const;

export const SUBSESSION_ACTIONS = [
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
] as const;

export type SubsessionAction = (typeof SUBSESSION_ACTIONS)[number];

/** 协作任务生命周期的 5 个合法状态枚举常量。 */
export const COLLAB_TASK_STATE_QUEUED = "queued" as const;
export const COLLAB_TASK_STATE_RUNNING = "running" as const;
export const COLLAB_TASK_STATE_DONE = "done" as const;
export const COLLAB_TASK_STATE_FAILED = "failed" as const;
export const COLLAB_TASK_STATE_STOPPED = "stopped" as const;

export const COLLAB_TASK_STATES = [
  COLLAB_TASK_STATE_QUEUED,
  COLLAB_TASK_STATE_RUNNING,
  COLLAB_TASK_STATE_DONE,
  COLLAB_TASK_STATE_FAILED,
  COLLAB_TASK_STATE_STOPPED,
] as const;

export type CollabTaskState = (typeof COLLAB_TASK_STATES)[number];
const COLLAB_TASK_STATE_SET: ReadonlySet<string> = new Set<string>(COLLAB_TASK_STATES);

export function isValidCollabTaskState(v: string): v is CollabTaskState {
  return COLLAB_TASK_STATE_SET.has(v);
}

export function isCollabTaskStateActive(v: CollabTaskState): boolean {
  return v === COLLAB_TASK_STATE_QUEUED || v === COLLAB_TASK_STATE_RUNNING;
}

export function isCollabTaskStateTerminal(v: CollabTaskState): boolean {
  return v === COLLAB_TASK_STATE_DONE || v === COLLAB_TASK_STATE_FAILED || v === COLLAB_TASK_STATE_STOPPED;
}

/** 协作任务来源分类的 4 个合法枚举常量。 */
export const COLLAB_TASK_ORIGIN_LOCAL = "local" as const;
export const COLLAB_TASK_ORIGIN_PROVIDER_NATIVE = "provider_native" as const;
export const COLLAB_TASK_ORIGIN_SIDECHAT = "sidechat" as const;
export const COLLAB_TASK_ORIGIN_SPAWN = "spawn" as const;

export const COLLAB_TASK_ORIGINS = [
  COLLAB_TASK_ORIGIN_LOCAL,
  COLLAB_TASK_ORIGIN_PROVIDER_NATIVE,
  COLLAB_TASK_ORIGIN_SIDECHAT,
  COLLAB_TASK_ORIGIN_SPAWN,
] as const;

export type CollabTaskOrigin = (typeof COLLAB_TASK_ORIGINS)[number];
const COLLAB_TASK_ORIGIN_SET: ReadonlySet<string> = new Set<string>(COLLAB_TASK_ORIGINS);

export function isValidCollabTaskOrigin(v: string): v is CollabTaskOrigin {
  return COLLAB_TASK_ORIGIN_SET.has(v);
}

/** parent.enqueue 能力路由支持的全部 5 个动作常量。 */
export const PARENT_ENQUEUE_ACTION_ENQUEUE = "enqueue" as const;
export const PARENT_ENQUEUE_ACTION_SEND = "send" as const;
export const PARENT_ENQUEUE_ACTION_STEER = "steer" as const;
export const PARENT_ENQUEUE_ACTION_CLEAR = "clear" as const;
export const PARENT_ENQUEUE_ACTION_LIST = "list" as const;

export const PARENT_ENQUEUE_ACTIONS = [
  PARENT_ENQUEUE_ACTION_ENQUEUE,
  PARENT_ENQUEUE_ACTION_SEND,
  PARENT_ENQUEUE_ACTION_STEER,
  PARENT_ENQUEUE_ACTION_CLEAR,
  PARENT_ENQUEUE_ACTION_LIST,
] as const;

export type ParentEnqueueAction = (typeof PARENT_ENQUEUE_ACTIONS)[number];

/** 父会话投递请求的显式投递模式枚举。 */
export const PARENT_DELIVER_MODE_ENQUEUE = "enqueue" as const;
export const PARENT_DELIVER_MODE_SEND = "send" as const;
export const PARENT_DELIVER_MODE_STEER = "steer" as const;

export const PARENT_DELIVER_MODES = [
  PARENT_DELIVER_MODE_ENQUEUE,
  PARENT_DELIVER_MODE_SEND,
  PARENT_DELIVER_MODE_STEER,
] as const;

export type ParentDeliverMode = (typeof PARENT_DELIVER_MODES)[number];
const PARENT_DELIVER_MODE_SET: ReadonlySet<string> = new Set<string>(PARENT_DELIVER_MODES);

export function isValidParentDeliverMode(v: string): v is ParentDeliverMode {
  return PARENT_DELIVER_MODE_SET.has(v);
}

/** child_session 宿主原生视图顶部或标签旁的通用状态徽章（零 PluginID 硬编码）。 */
export interface ChildSessionBadge {
  id?: string;
  label: string;
  tone?: string;
  icon?: string;
  tooltip?: string;
}

/** child_session 宿主原生视图头部、空态或横幅中的通用动作按钮。 */
export interface ChildSessionAction {
  id: string;
  label: string;
  icon?: string;
  tone?: string;
  tooltip?: string;
  disabled?: boolean;
  active?: boolean;
  confirm?: string;
}

/** child_session 视图顶部或输入框上方的状态条、提示条或派单进度条。 */
export interface ChildSessionBanner {
  id?: string;
  tone?: string;
  icon?: string;
  title?: string;
  text: string;
  dismissId?: string;
  actions?: ChildSessionAction[];
}

/** 多标签 child_session 原生视图中的单个标签项与状态摘要。 */
export interface ChildSessionTabItem {
  id: string;
  sessionId?: string;
  taskId?: string;
  title: string;
  subtitle?: string;
  icon?: string;
  state?: CollabTaskState;
  tone?: string;
  unread?: boolean;
  waitingApproval?: boolean;
  closable?: boolean;
  badges?: ChildSessionBadge[];
}

/** 描述 child_session 子会话视图的通用状态载荷。 */
export interface ChildSessionViewState {
  mode?: ChildSessionMode | string;
  paneId?: string;
  parentSessionId?: string;
  sessionId?: string;
  taskId?: string;
  title?: string;
  subtitle?: string;
  icon?: string;
  state?: CollabTaskState;
  origin?: CollabTaskOrigin;
  provider?: string;
  mascotState?: string;
  readOnly?: boolean;
  steerMode?: boolean;
  composerDisabled?: boolean;
  readOnlyModelBadge?: boolean;
  modelBadgeTip?: string;
  popout?: boolean;
  placeholder?: string;
  claimApprovals?: boolean;
  claimOwner?: string;
  tabs?: ChildSessionTabItem[];
  activeTabId?: string;
  allowAddTab?: boolean;
  addTabActionId?: string;
  selectTabActionId?: string;
  closeTabActionId?: string;
  badges?: ChildSessionBadge[];
  headerActions?: ChildSessionAction[];
  topBanners?: ChildSessionBanner[];
  aboveComposerBanners?: ChildSessionBanner[];
  prompt?: string;
  currentActivity?: string;
  activityLog?: string[];
  resultText?: string;
  errorText?: string;
  yielded?: unknown;
  yieldWarnings?: string[];
  emptyTitle?: string;
  emptyDescription?: string;
  emptyActions?: ChildSessionAction[];
  updatedAtUnixMs?: number;
}

/** 任务中心账本中的单条协作任务快照（覆盖本地子会话与 childSessionId 为空的 provider_native 任务）。 */
export interface CollabTaskSnapshot {
  id: string;
  parentSessionId: string;
  childSessionId?: string;
  toolCallId?: string;
  owner?: string;
  origin?: CollabTaskOrigin;
  agent?: string;
  description?: string;
  prompt?: string;
  cwd?: string;
  model?: string;
  thinking?: string;
  pinModel?: boolean;
  state: CollabTaskState;
  stopReason?: string;
  error?: string;
  resultText?: string;
  yielded?: unknown;
  yieldWarnings?: string[];
  resumable?: boolean;
  reported?: boolean;
  resumedCount?: number;
  provider?: string;
  nativeId?: string;
  nativeTurnId?: string;
  currentActivity?: string;
  toolCallCount?: number;
  activityLog?: string[];
  createdAt?: number;
  startedAt?: number;
  updatedAt?: number;
  finishedAt?: number;
}

export interface SubsessionLaunchRequest {
  parentSessionId?: string;
  projectId?: string;
  cwd?: string;
  owner?: string;
  kind?: string;
  title?: string;
  name?: string;
  prompt?: string;
  startTurn?: boolean;
  model?: string;
  thinkingEffort?: string;
  pinModel?: boolean;
  forkFromSessionId?: string;
  forkUpToSeq?: number;
  useWorktree?: boolean;
  worktreeBranch?: string;
  worktreeBase?: string;
  runWorktreeInit?: boolean;
  reportBack?: boolean;
  autoArchive?: boolean;
  originLabel?: string;
  callIn?: string;
  role?: string;
  readOnly?: boolean;
  toolAllowlist?: string[];
  toolDenylist?: string[];
  systemPromptAppend?: string;
  taskId?: string;
  toolCallId?: string;
  description?: string;
  steward?: string;
}

export interface SubsessionLaunchResponse {
  ok?: boolean;
  sessionId: string;
  parentSessionId?: string;
  taskId?: string;
  title?: string;
  name?: string;
  cwd?: string;
  model?: string;
  worktreePath?: string;
  worktreeBranch?: string;
  worktreeBase?: string;
  turnId?: string;
  task?: CollabTaskSnapshot;
}

export interface SubsessionStartRequest {
  sessionId: string;
  prompt?: string;
  model?: string;
  thinkingEffort?: string;
  isContinue?: boolean;
  taskId?: string;
}

export interface SubsessionStartResponse {
  ok: boolean;
  sessionId: string;
  turnId?: string;
  result?: unknown;
}

export interface SubsessionWaitRequest {
  sessionId?: string;
  taskId?: string;
  timeoutMs?: number;
}

export interface SubsessionWaitResponse {
  sessionId?: string;
  taskId?: string;
  state?: CollabTaskState;
  timedOut?: boolean;
  result?: unknown;
  task?: CollabTaskSnapshot;
}

export interface SubsessionReportRequest {
  sessionId?: string;
  taskId?: string;
}

export interface SubsessionReportResponse {
  sessionId?: string;
  taskId?: string;
  state?: CollabTaskState;
  summary?: string;
  resultText?: string;
  report?: unknown;
  task?: CollabTaskSnapshot;
}

export interface SubsessionRegisterTaskRequest {
  task: CollabTaskSnapshot;
}

export interface SubsessionRegisterTaskResponse {
  task: CollabTaskSnapshot;
  version?: number;
}

export interface SubsessionUpdateTaskRequest {
  taskId: string;
  parentSessionId?: string;
  childSessionId?: string;
  state?: CollabTaskState;
  stopReason?: string;
  error?: string;
  resultText?: string;
  yielded?: unknown;
  yieldWarnings?: string[];
  resumable?: boolean;
  reported?: boolean;
  resumedCount?: number;
  currentActivity?: string;
  toolCallCount?: number;
  appendActivity?: string[];
  activityLog?: string[];
  memoryOnly?: boolean;
}

export interface SubsessionUpdateTaskResponse {
  task: CollabTaskSnapshot;
  version?: number;
}

export interface SubsessionGetTaskRequest {
  taskId?: string;
  parentSessionId?: string;
  childSessionId?: string;
  toolCallId?: string;
  query?: string;
}

export interface SubsessionGetTaskResponse {
  found: boolean;
  task?: CollabTaskSnapshot;
}

export interface SubsessionListTasksRequest {
  parentSessionId?: string;
  owner?: string;
  origin?: CollabTaskOrigin;
  state?: CollabTaskState;
  activeOnly?: boolean;
  includeAll?: boolean;
}

export interface SubsessionListTasksResponse {
  parentSessionId?: string;
  tasks: CollabTaskSnapshot[];
  version?: number;
}

export interface SubsessionCancelTaskRequest {
  taskId?: string;
  parentSessionId?: string;
  childSessionId?: string;
  reason?: string;
  stopSession?: boolean;
  cancelAll?: boolean;
}

export interface SubsessionCancelTaskResponse {
  ok: boolean;
  cancelled: number;
  task?: CollabTaskSnapshot;
  cancelledIds?: string[];
  version?: number;
}

export interface SubsessionToolInfo {
  name: string;
  description?: string;
  source?: string;
  pluginId?: string;
  readOnly?: boolean;
  mutating?: boolean;
  category?: string;
}

export interface SubsessionListToolsRequest {
  sessionId?: string;
  readOnly?: boolean;
  allowlist?: string[];
  denylist?: string[];
  includeMcp?: boolean;
}

export interface SubsessionListToolsResponse {
  tools: SubsessionToolInfo[];
}

export interface ParentEnqueueRequest {
  parentSessionId?: string;
  sessionId?: string;
  childId?: string;
  taskId?: string;
  origin?: string;
  title?: string;
  text: string;
  displayText?: string;
  steer?: boolean;
  deliverMode?: ParentDeliverMode | string;
  pumpIfIdle?: boolean;
}

export interface ParentEnqueueResponse {
  ok: boolean;
  parentSessionId?: string;
  sessionId?: string;
  turnId?: string;
  queueItemId?: string;
  queued?: boolean;
  pumped?: boolean;
  queueLen?: number;
}

export interface ParentEnqueueClearRequest {
  parentSessionId?: string;
  sessionId?: string;
  childId?: string;
  taskId?: string;
  queueItemId?: string;
  origin?: string;
}

export interface ParentEnqueueClearResponse {
  ok: boolean;
  parentSessionId?: string;
  sessionId?: string;
  cleared: number;
  removedIds?: string[];
  queueLen?: number;
}

export interface ParentEnqueueItem {
  queueItemId: string;
  text: string;
  title?: string;
  displayText?: string;
  origin?: string;
  childId?: string;
  taskId?: string;
  fromPlugin?: string;
  steered?: boolean;
  createdAt?: number;
}

export interface ParentEnqueueListRequest {
  parentSessionId?: string;
  sessionId?: string;
  childId?: string;
  origin?: string;
}

export interface ParentEnqueueListResponse {
  parentSessionId?: string;
  sessionId?: string;
  items: ParentEnqueueItem[];
  queueLen: number;
}

/** 封装父子会话与协作任务调度能力（sessions.subsession）的类型化客户端接口。 */
export interface SubsessionsClient {
  launch(req?: SubsessionLaunchRequest): Promise<SubsessionLaunchResponse>;
  start(req: SubsessionStartRequest): Promise<SubsessionStartResponse>;
  wait(req: SubsessionWaitRequest): Promise<SubsessionWaitResponse>;
  report(req: SubsessionReportRequest): Promise<SubsessionReportResponse>;
  registerTask(req: SubsessionRegisterTaskRequest): Promise<SubsessionRegisterTaskResponse>;
  updateTask(req: SubsessionUpdateTaskRequest): Promise<SubsessionUpdateTaskResponse>;
  getTask(req: SubsessionGetTaskRequest): Promise<SubsessionGetTaskResponse>;
  listTasks(req?: SubsessionListTasksRequest): Promise<SubsessionListTasksResponse>;
  cancelTask(req: SubsessionCancelTaskRequest): Promise<SubsessionCancelTaskResponse>;
  listTools(req?: SubsessionListToolsRequest): Promise<SubsessionListToolsResponse>;
}

/** 封装父会话安全派单与排队管理能力（parent.enqueue）的类型化客户端接口。 */
export interface ParentQueueClient {
  enqueue(req: ParentEnqueueRequest): Promise<ParentEnqueueResponse>;
  send(req: ParentEnqueueRequest): Promise<ParentEnqueueResponse>;
  steer(req: ParentEnqueueRequest): Promise<ParentEnqueueResponse>;
  clear(req: ParentEnqueueClearRequest): Promise<ParentEnqueueClearResponse>;
  list(req: ParentEnqueueListRequest): Promise<ParentEnqueueListResponse>;
}

/** 基于受控能力调用函数构造 SubsessionsClient 实例。 */
export function createSubsessionsClient(callCapability: CapabilityCaller): SubsessionsClient {
  return {
    launch: async (req: SubsessionLaunchRequest = {}): Promise<SubsessionLaunchResponse> => {
      if (req.forkUpToSeq !== undefined && (!Number.isInteger(req.forkUpToSeq) || req.forkUpToSeq < 0)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession launch requires non-negative forkUpToSeq",
        );
      }
      if (req.startTurn && !isNonEmptyText(req.prompt)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession launch with startTurn requires non-empty prompt",
        );
      }
      const res = await callCapability(
        CAP_SESSIONS_SUBSESSION,
        SUBSESSION_ACTION_LAUNCH,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as SubsessionLaunchResponse;
    },
    start: async (req: SubsessionStartRequest): Promise<SubsessionStartResponse> => {
      if (!req || !isNonEmptyText(req.sessionId)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession start requires non-empty sessionId",
        );
      }
      if (!req.isContinue && !isNonEmptyText(req.prompt)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession start requires non-empty prompt",
        );
      }
      const res = await callCapability(
        CAP_SESSIONS_SUBSESSION,
        SUBSESSION_ACTION_START,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as SubsessionStartResponse;
    },
    wait: async (req: SubsessionWaitRequest): Promise<SubsessionWaitResponse> => {
      if (!req || (!isNonEmptyText(req.sessionId) && !isNonEmptyText(req.taskId))) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession wait requires non-empty sessionId or taskId",
        );
      }
      if (
        req.timeoutMs !== undefined &&
        (typeof req.timeoutMs !== "number" || !Number.isFinite(req.timeoutMs) || req.timeoutMs < 0)
      ) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession wait requires non-negative timeoutMs",
        );
      }
      const res = await callCapability(
        CAP_SESSIONS_SUBSESSION,
        SUBSESSION_ACTION_WAIT,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as SubsessionWaitResponse;
    },
    report: async (req: SubsessionReportRequest): Promise<SubsessionReportResponse> => {
      if (!req || (!isNonEmptyText(req.sessionId) && !isNonEmptyText(req.taskId))) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession report requires non-empty sessionId or taskId",
        );
      }
      const res = await callCapability(
        CAP_SESSIONS_SUBSESSION,
        SUBSESSION_ACTION_REPORT,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as SubsessionReportResponse;
    },
    registerTask: async (
      req: SubsessionRegisterTaskRequest,
    ): Promise<SubsessionRegisterTaskResponse> => {
      if (!req || !req.task || !isNonEmptyText(req.task.id)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession register_task requires non-empty task.id",
        );
      }
      if (!isNonEmptyText(req.task.parentSessionId)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession register_task requires non-empty task.parentSessionId",
        );
      }
      if (req.task.state !== undefined && (req.task.state as string) !== "" && !isValidCollabTaskState(req.task.state)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession register_task has invalid task.state",
        );
      }
      if (req.task.origin !== undefined && (req.task.origin as string) !== "" && !isValidCollabTaskOrigin(req.task.origin)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession register_task has invalid task.origin",
        );
      }
      const res = await callCapability(
        CAP_SESSIONS_SUBSESSION,
        SUBSESSION_ACTION_REGISTER_TASK,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as SubsessionRegisterTaskResponse;
    },
    updateTask: async (
      req: SubsessionUpdateTaskRequest,
    ): Promise<SubsessionUpdateTaskResponse> => {
      if (!req || !isNonEmptyText(req.taskId)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession update_task requires non-empty taskId",
        );
      }
      if (req.state !== undefined && (req.state as string) !== "" && !isValidCollabTaskState(req.state)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession update_task has invalid state",
        );
      }
      const res = await callCapability(
        CAP_SESSIONS_SUBSESSION,
        SUBSESSION_ACTION_UPDATE_TASK,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as SubsessionUpdateTaskResponse;
    },
    getTask: async (req: SubsessionGetTaskRequest): Promise<SubsessionGetTaskResponse> => {
      const hasKey = Boolean(
        req &&
          (isNonEmptyText(req.taskId) ||
            isNonEmptyText(req.childSessionId) ||
            isNonEmptyText(req.toolCallId) ||
            isNonEmptyText(req.query)),
      );
      if (!hasKey) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession get_task requires taskId, childSessionId, toolCallId, or query",
        );
      }
      const res = await callCapability(
        CAP_SESSIONS_SUBSESSION,
        SUBSESSION_ACTION_GET_TASK,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as SubsessionGetTaskResponse;
    },
    listTasks: async (
      req: SubsessionListTasksRequest = {},
    ): Promise<SubsessionListTasksResponse> => {
      if (req.state !== undefined && (req.state as string) !== "" && !isValidCollabTaskState(req.state)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession list_tasks has invalid state",
        );
      }
      if (req.origin !== undefined && (req.origin as string) !== "" && !isValidCollabTaskOrigin(req.origin)) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession list_tasks has invalid origin",
        );
      }
      const res = await callCapability(
        CAP_SESSIONS_SUBSESSION,
        SUBSESSION_ACTION_LIST_TASKS,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as SubsessionListTasksResponse;
    },
    cancelTask: async (
      req: SubsessionCancelTaskRequest,
    ): Promise<SubsessionCancelTaskResponse> => {
      if (!req || (!req.cancelAll && !isNonEmptyText(req.taskId) && !isNonEmptyText(req.childSessionId))) {
        throw new PluginError(
          "invalid_argument",
          "sessions.subsession cancel_task requires taskId, childSessionId, or cancelAll",
        );
      }
      const res = await callCapability(
        CAP_SESSIONS_SUBSESSION,
        SUBSESSION_ACTION_CANCEL_TASK,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as SubsessionCancelTaskResponse;
    },
    listTools: async (
      req: SubsessionListToolsRequest = {},
    ): Promise<SubsessionListToolsResponse> => {
      const res = await callCapability(
        CAP_SESSIONS_SUBSESSION,
        SUBSESSION_ACTION_LIST_TOOLS,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as SubsessionListToolsResponse;
    },
  };
}

function validateParentTargetTS(
  req: { parentSessionId?: string; sessionId?: string } | null | undefined,
  action: string,
): void {
  if (!req || (!isNonEmptyText(req.parentSessionId) && !isNonEmptyText(req.sessionId))) {
    throw new PluginError(
      "invalid_argument",
      `parent.enqueue ${action} requires non-empty parentSessionId or sessionId`,
    );
  }
}

function validateParentEnqueueBodyTS(req: ParentEnqueueRequest, action: string): void {
  validateParentTargetTS(req, action);
  if (!isNonEmptyText(req.text)) {
    throw new PluginError("invalid_argument", `parent.enqueue ${action} requires non-empty text`);
  }
  if (req.deliverMode !== undefined && req.deliverMode !== "" && !isValidParentDeliverMode(req.deliverMode)) {
    throw new PluginError("invalid_argument", `parent.enqueue ${action} has invalid deliverMode`);
  }
}

/** 基于受控能力调用函数构造 ParentQueueClient 实例。 */
export function createParentQueueClient(callCapability: CapabilityCaller): ParentQueueClient {
  return {
    enqueue: async (req: ParentEnqueueRequest): Promise<ParentEnqueueResponse> => {
      validateParentEnqueueBodyTS(req, PARENT_ENQUEUE_ACTION_ENQUEUE);
      const res = await callCapability(
        CAP_PARENT_ENQUEUE,
        PARENT_ENQUEUE_ACTION_ENQUEUE,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as ParentEnqueueResponse;
    },
    send: async (req: ParentEnqueueRequest): Promise<ParentEnqueueResponse> => {
      validateParentEnqueueBodyTS(req, PARENT_ENQUEUE_ACTION_SEND);
      const res = await callCapability(
        CAP_PARENT_ENQUEUE,
        PARENT_ENQUEUE_ACTION_SEND,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as ParentEnqueueResponse;
    },
    steer: async (req: ParentEnqueueRequest): Promise<ParentEnqueueResponse> => {
      validateParentEnqueueBodyTS(req, PARENT_ENQUEUE_ACTION_STEER);
      const payload = { ...req, steer: true };
      const res = await callCapability(
        CAP_PARENT_ENQUEUE,
        PARENT_ENQUEUE_ACTION_STEER,
        payload as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as ParentEnqueueResponse;
    },
    clear: async (req: ParentEnqueueClearRequest): Promise<ParentEnqueueClearResponse> => {
      validateParentTargetTS(req, PARENT_ENQUEUE_ACTION_CLEAR);
      const res = await callCapability(
        CAP_PARENT_ENQUEUE,
        PARENT_ENQUEUE_ACTION_CLEAR,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as ParentEnqueueClearResponse;
    },
    list: async (req: ParentEnqueueListRequest): Promise<ParentEnqueueListResponse> => {
      validateParentTargetTS(req, PARENT_ENQUEUE_ACTION_LIST);
      const res = await callCapability(
        CAP_PARENT_ENQUEUE,
        PARENT_ENQUEUE_ACTION_LIST,
        req as unknown as Record<string, unknown>,
      );
      return (res.data ?? {}) as ParentEnqueueListResponse;
    },
  };
}
