/**
 * Plume 插件体系 v2 Node/TypeScript 服务端 SDK（零第三方运行时依赖）。
 *
 * - 严格单行 LF-JSON stdio 帧读写（强制 1 MiB 帧上限、递增 `p:<seq>` ID、严禁向 stdout 写日志）；
 * - 四通道有界并发分发（控制优先、工具 1–8、同步钩子 4、UI/事件 8）；
 * - 双向精准 `cancel`（经 `AbortController` 传给 handler `signal`）与未分类异常统一脱敏为 `handler_error`；
 * - 完整提供 `PluginContext` 与 `ToolRunContext` 全部宿主能力客户端。
 */

import { AsyncLocalStorage } from "node:async_hooks";
import process from "node:process";
import type { Readable, Writable } from "node:stream";

import {
  createPeerSessionsClient,
  publishStartPaneItem as publishStartPaneItemHelper,
} from "./peer.ts";
import type { PeerSessionsClient, StartPaneItem } from "./peer.ts";
import {
  DEFAULT_HUMAN_REQUEST_TIMEOUT_MS,
  DEFAULT_SYNC_HOOK_CONCURRENCY,
  DEFAULT_TOOL_CONCURRENCY,
  DEFAULT_UI_EVENT_CONCURRENCY,
  FEATURE_UI_MOUNT_SEQ,
  MAX_ENGINES_PER_MANIFEST,
  MAX_ENGINE_SLASH_COMMANDS,
  MAX_FRAME_BYTES,
  MAX_PAYLOAD_BYTES,
  MAX_STDIO_CHUNK_BYTES,
  MAX_TIMEOUT_MS,
  MAX_TOOL_CONCURRENCY,
  MIN_TIMEOUT_MS,
  MIN_TOOL_CONCURRENCY,
  PROTOCOL_VERSION,
  PluginError,
  V2_0_RANGE,
  V2_1_RANGE,
  createWireError,
  decodeFrame,
  encodeFrame,
  formatRequestId,
  isLowerHex32,
  isLowerHex64,
  isPlainObject,
  isValidCapability,
  isValidDisplayText,
  isValidEngineSlashCommandName,
  isValidEngineStopReason,
  isValidEngineTurnAction,
  isValidEngineTurnEventKind,
  isValidEventHook,
  isValidInterceptorHook,
  isValidLocalName,
  isValidMountSeq,
  isValidPluginId,
  isValidSemver,
  isValidTagName,
  isValidUISlotKind,
  negotiateVersion,
  parseRequestId,
  sanitizeDisplayText,
  validateAskHumanAction,
  validateEngineTurnEventDiff,
  validateHostAction,
} from "./protocol.ts";
import type {
  ApproveRequest,
  ApproveResult,
  AskHumanRequest,
  AskHumanResult,
  CancelBody,
  Capability,
  CapabilityRequest,
  CapabilityResult,
  CommandDecl,
  CommandExecRequest,
  CommandExecResponse,
  EngineMCPServer,
  EngineModel,
  EngineModelsRequest,
  EngineModelsResponse,
  EngineSlashCommand,
  EngineTurnCancelBody,
  EngineTurnEvent,
  EngineTurnRequest,
  EngineTurnResult,
  EngineTurnSteerRequest,
  EngineTurnSteerResponse,
  Envelope,
  EventHook,
  ExecRequest,
  ExecResult,
  FetchRequest,
  FetchResponse,
  FetchResult,
  FileCommitRequest,
  FileCommitResult,
  FileReadResult,
  GitRequest,
  GitResult,
  HelloRequest,
  HelloResponse,
  HookEvent,
  HookInterceptRequest,
  HookInterceptResponse,
  HostAction,
  Identity,
  ImageGenRequest,
  ImageGenResult,
  InterceptorHook,
  InterceptorPhase,
  JSONSchema,
  MediaObject,
  MediaRef,
  MediaSaveRequest,
  MentionQueryRequest,
  MentionQueryResponse,
  ModelCompleteRequest,
  ModelCompleteResult,
  NotifyOp,
  Op,
  ProcessStdioCloseStdinRequest,
  ProcessStdioCloseStdinResponse,
  ProcessStdioEvent,
  ProcessStdioKillRequest,
  ProcessStdioKillResponse,
  ProcessStdioResolveRequest,
  ProcessStdioResolveResponse,
  ProcessStdioSpawnRequest,
  ProcessStdioSpawnResponse,
  ProcessStdioWriteRequest,
  ProcessStdioWriteResponse,
  ProviderFailedRequest,
  ProviderInfo,
  ProviderRemoveRequest,
  ProviderSaveRequest,
  RequestEnvelope,
  ResourceEntry,
  ResourceListRequest,
  ResourceReadRequest,
  ResourceReadResponse,
  ResponseEnvelope,
  ServiceCallRequest,
  ServiceCallResponse,
  SessionEventBody,
  SessionSendRequest,
  SessionSendResult,
  SessionSummary,
  SpawnSubsessionRequest,
  StateSyncBody,
  ToolCall,
  ToolDefV2,
  ToolProgress,
  ToolResult,
  UIActionRequest,
  UIHostActionRequest,
  UIMountRequest,
  UIPublishBody,
  UIRPCRequest,
  UIRPCResponse,
  UIUnmountBody,
  UsageScanRequest,
  UsageScanResult,
  Version,
  VersionRange,
  WireError,
} from "./protocol.ts";

const MAX_WRITER_FRAMES = 128;
const MAX_WRITER_BYTES = 4 * 1024 * 1024;
const RESERVED_CONTROL_FRAMES = 32;
const RESERVED_CONTROL_BYTES = 1024 * 1024;
const MAX_NORMAL_WRITER_FRAMES = MAX_WRITER_FRAMES - RESERVED_CONTROL_FRAMES;
const MAX_NORMAL_WRITER_BYTES = MAX_WRITER_BYTES - RESERVED_CONTROL_BYTES;
const MAX_OUTBOUND_INFLIGHT = 64;
const TOMBSTONE_CAPACITY = 128;
const DEFAULT_CAPABILITY_BUDGET_MS = 10_000;
const DEFAULT_HUMAN_REQUEST_BUDGET_MS = DEFAULT_HUMAN_REQUEST_TIMEOUT_MS;
const MAX_CONTROL_HANDLERS = 32;

type ChannelKind = "control" | "tool" | "syncHook" | "uiEvent";

interface CallScope {
  requestId?: string;
  callId?: string;
  sessionId?: string;
  surfaceId?: string;
  slotId?: string;
  mountSeq?: number;
  signal?: AbortSignal;
  deadlineMs?: number;
}

export interface KeyValueEntry<T = unknown> {
  found: boolean;
  value?: T;
}

export interface SettingsClient {
  get<T = unknown>(key: string): Promise<T | undefined>;
  getEntry<T = unknown>(key: string): Promise<KeyValueEntry<T>>;
  set(key: string, value: unknown): Promise<void>;
}

export interface StoreClient {
  get<T = unknown>(key: string): Promise<T | undefined>;
  getEntry<T = unknown>(key: string): Promise<KeyValueEntry<T>>;
  set(key: string, value: unknown): Promise<void>;
  delete(key: string): Promise<boolean>;
}

export interface SessionStoreClient {
  get<T = unknown>(key: string, sessionId?: string): Promise<T | undefined>;
  getEntry<T = unknown>(key: string, sessionId?: string): Promise<KeyValueEntry<T>>;
  set(key: string, value: unknown, sessionId?: string): Promise<void>;
  delete(key: string, sessionId?: string): Promise<boolean>;
  forSession(sessionId: string): SessionStoreClient;
}

export interface SecretsClient {
  seal(plaintext: string): Promise<string>;
  unseal(sealed: string): Promise<string>;
}

export interface WorkspaceClient {
  read(path: string): Promise<FileReadResult>;
  fileReadLock(path: string): Promise<FileReadResult>;
  fileCommit(req: FileCommitRequest): Promise<FileCommitResult>;
  scratchWrite(name: string, content: string): Promise<string>;
  artifactSpill(name: string, content: string, mimeType?: string): Promise<string>;
  git(req: GitRequest): Promise<GitResult>;
}

export interface SessionsClient {
  list(): Promise<SessionSummary[]>;
  get(sessionId: string): Promise<SessionSummary>;
  send(req: SessionSendRequest): Promise<SessionSendResult>;
  spawnSubsession(req: SpawnSubsessionRequest): Promise<string>;
}

export interface ModelClient {
  complete(req: ModelCompleteRequest): Promise<ModelCompleteResult>;
  generateImage(req: ImageGenRequest): Promise<ImageGenResult>;
  scanUsage(req?: UsageScanRequest): Promise<UsageScanResult>;
}

export interface MediaClient {
  save(req: MediaSaveRequest): Promise<MediaObject>;
  read(uri: string): Promise<MediaObject>;
}

export interface ProcessStdioCallOptions {
  signal?: AbortSignal;
  timeoutMs?: number;
}

export type ProcessStdioEventHandler = (event: ProcessStdioEvent) => void | Promise<void>;

export interface ProcessStdioClient {
  resolve(
    req: ProcessStdioResolveRequest,
    opts?: ProcessStdioCallOptions,
  ): Promise<ProcessStdioResolveResponse>;
  spawn(
    req: ProcessStdioSpawnRequest,
    opts?: ProcessStdioCallOptions,
  ): Promise<ProcessStdioSpawnResponse>;
  write(
    procId: string,
    data: string | Uint8Array,
    opts?: ProcessStdioCallOptions,
  ): Promise<ProcessStdioWriteResponse>;
  write(
    req: ProcessStdioWriteRequest,
    opts?: ProcessStdioCallOptions,
  ): Promise<ProcessStdioWriteResponse>;
  closeStdin(
    procIdOrReq: string | ProcessStdioCloseStdinRequest,
    opts?: ProcessStdioCallOptions,
  ): Promise<ProcessStdioCloseStdinResponse>;
  kill(
    procIdOrReq: string | ProcessStdioKillRequest,
    forceOrOpts?: boolean | ProcessStdioCallOptions,
    opts?: ProcessStdioCallOptions,
  ): Promise<ProcessStdioKillResponse>;
  onEvent(procId: string, fn: ProcessStdioEventHandler): () => void;
  onAnyEvent(fn: ProcessStdioEventHandler): () => void;
}

export type EngineTurnEmitInput = Omit<EngineTurnEvent, "turnId" | "sessionId"> & {
  turnId?: string;
  sessionId?: string;
};

export interface EngineTurnRun {
  readonly turnId: string;
  readonly sessionId: string;
  readonly signal: AbortSignal;
  emit(event: EngineTurnEmitInput): Promise<void>;
  approve(
    req: ApproveRequest,
    opts?: { timeoutMs?: number; signal?: AbortSignal },
  ): Promise<ApproveResult>;
  askHuman(
    req: AskHumanRequest,
    opts?: { timeoutMs?: number; signal?: AbortSignal },
  ): Promise<AskHumanResult>;
  readonly processStdio: ProcessStdioClient;
  readonly sessionStore: SessionStoreClient;
  readonly settings: SettingsClient;
  readonly store: StoreClient;
  readonly secrets: SecretsClient;
  readonly media: MediaClient;
}

export interface EngineHandler {
  listModels(
    req: EngineModelsRequest,
    signal: AbortSignal,
  ): EngineModel[] | EngineModelsResponse | Promise<EngineModel[] | EngineModelsResponse>;
  runTurn(req: EngineTurnRequest, run: EngineTurnRun): EngineTurnResult | Promise<EngineTurnResult>;
  steerTurn?(
    req: EngineTurnSteerRequest,
    signal: AbortSignal,
  ): EngineTurnSteerResponse | Promise<EngineTurnSteerResponse>;
  cancelTurn?(body: EngineTurnCancelBody): void | Promise<void>;
}

export interface ToolRunContext {
  readonly call: ToolCall;
  readonly callId: string;
  readonly tool: string;
  readonly sessionId: string;
  readonly cwd: string;
  readonly readOnly: boolean;
  readonly permissionMode: string;
  readonly shell: string;
  readonly signal: AbortSignal;
  progress(msgOrProgress: string | (Omit<ToolProgress, "callId"> & { callId?: string })): Promise<void>;
  readonly secrets: SecretsClient;
  readonly settings: SettingsClient;
  readonly store: StoreClient;
  readonly sessionStore: SessionStoreClient;
  readonly workspace: WorkspaceClient;
  exec(req: ExecRequest): Promise<ExecResult>;
  approve(req: ApproveRequest): Promise<ApproveResult>;
  askHuman(
    req: AskHumanRequest,
    opts?: { timeoutMs?: number; signal?: AbortSignal },
  ): Promise<AskHumanResult>;
  fetch(req: FetchRequest): Promise<FetchResponse>;
  readonly sessions: SessionsClient;
  readonly peerSessions: PeerSessionsClient;
  readonly model: ModelClient;
  readonly media: MediaClient;
  service(service: string, method: string, payload?: unknown): Promise<ServiceCallResponse>;
}

export type ToolHandler<TInput = Record<string, unknown>> = (
  input: TInput,
  run: ToolRunContext,
) => ToolResult | Promise<ToolResult>;

export interface ToolRegistration<TInput = Record<string, unknown>> {
  description?: string;
  aliases?: string[];
  inputSchema?: JSONSchema;
  run: ToolHandler<TInput>;
}

export type HookHandler = (event: HookEvent) => void | Promise<void>;

export type InterceptHandler = (
  req: HookInterceptRequest,
  signal: AbortSignal,
) => HookInterceptResponse | Promise<HookInterceptResponse>;

export type CommandHandler = (
  req: CommandExecRequest,
  signal: AbortSignal,
) => CommandExecResponse | Promise<CommandExecResponse>;

export type CommandListHandler = (signal: AbortSignal) => CommandDecl[] | Promise<CommandDecl[]>;

export type MentionHandler = (
  req: MentionQueryRequest,
  signal: AbortSignal,
) => MentionQueryResponse | Promise<MentionQueryResponse>;

export interface ProviderHandlers {
  list?: (signal: AbortSignal) => ProviderInfo[] | Promise<ProviderInfo[]>;
  save?: (req: ProviderSaveRequest, signal: AbortSignal) => void | Promise<void>;
  remove?: (req: ProviderRemoveRequest, signal: AbortSignal) => void | Promise<void>;
  failed?: (req: ProviderFailedRequest, signal: AbortSignal) => void | Promise<void>;
}

export interface ResourceHandlers {
  list?: (req: ResourceListRequest, signal: AbortSignal) => ResourceEntry[] | Promise<ResourceEntry[]>;
  read?: (req: ResourceReadRequest, signal: AbortSignal) => ResourceReadResponse | Promise<ResourceReadResponse>;
}

export type ServiceHandler = (
  req: ServiceCallRequest,
  signal: AbortSignal,
) => ServiceCallResponse | unknown | Promise<ServiceCallResponse | unknown>;

export type SessionEventHandler = (event: SessionEventBody) => void | Promise<void>;
export type StateSyncHandler = (body: StateSyncBody) => void | Promise<void>;
export type UIMountHandler = (req: UIMountRequest, signal: AbortSignal) => void | Promise<void>;
export type UIUnmountHandler = (body: UIUnmountBody, signal: AbortSignal) => void | Promise<void>;
export type UIRPCHandler = (req: UIRPCRequest, signal: AbortSignal) => unknown | Promise<unknown>;
export type UIRPCMethodHandler<TArgs = unknown, TResult = unknown> = (
  args: TArgs,
  req: UIRPCRequest,
  signal: AbortSignal,
) => TResult | Promise<TResult>;
export type UIActionHandler = (req: UIActionRequest, signal: AbortSignal) => void | Promise<void>;

export interface PluginContext {
  tool<TInput = Record<string, unknown>>(
    name: string,
    handlerOrDef: ToolHandler<TInput> | ToolRegistration<TInput>,
  ): void;
  engine(engineId: string, handler: EngineHandler): void;
  onHook(event: EventHook, handler: HookHandler): void;
  onIntercept(hook: InterceptorHook, phase: InterceptorPhase, handler: InterceptHandler): void;
  onCommand(name: string, handler: CommandHandler): void;
  onCommandList(handler: CommandListHandler): void;
  onMention(handler: MentionHandler): void;
  onProvider(handlers: ProviderHandlers): void;
  onResource(scheme: string, handlers: ResourceHandlers): void;
  onService(serviceName: string, handler: ServiceHandler): void;
  onSessionEvent(handler: SessionEventHandler): void;
  onStateSync(handler: StateSyncHandler): void;
  onUIMount(handler: UIMountHandler): void;
  onUIUnmount(handler: UIUnmountHandler): void;
  onUIRPC(handler: UIRPCHandler): void;
  onUIRPC<TArgs = unknown, TResult = unknown>(
    method: string,
    handler: UIRPCMethodHandler<TArgs, TResult>,
  ): void;
  onUIAction(handler: UIActionHandler): void;

  readonly settings: SettingsClient;
  readonly store: StoreClient;
  readonly sessionStore: SessionStoreClient;
  readonly secrets: SecretsClient;
  readonly workspace: WorkspaceClient;
  readonly sessions: SessionsClient;
  readonly peerSessions: PeerSessionsClient;
  readonly model: ModelClient;
  readonly media: MediaClient;
  readonly processStdio: ProcessStdioClient;

  askHuman(
    req: AskHumanRequest,
    opts?: { callId?: string; sessionId?: string; timeoutMs?: number; signal?: AbortSignal },
  ): Promise<AskHumanResult>;
  publishUI(body: UIPublishBody): Promise<void>;
  publishStartPaneItem(revision: number, item: StartPaneItem): Promise<void>;
  hostAction(action: HostAction): Promise<void>;
  syncTools(tools: ToolDefV2[]): Promise<void>;
  notifyProviderChanged(reason?: string): Promise<void>;
  emitStateSync(body: StateSyncBody): Promise<void>;
  callService(service: string, method: string, payload?: unknown, sessionId?: string): Promise<ServiceCallResponse>;
  capability(
    capability: Capability,
    action: string,
    payload?: Record<string, unknown>,
    opts?: { callId?: string; sessionId?: string; signal?: AbortSignal; timeoutMs?: number },
  ): Promise<CapabilityResult>;
  /** 将诊断日志安全输出至 stderr，绝不污染 stdout 协议流。 */
  log(...args: unknown[]): void;
}

export interface PluginConcurrencyOptions {
  tool?: number;
  syncHook?: number;
  uiEvent?: number;
}

export interface PluginDefinition {
  id: string;
  version: string;
  api?: VersionRange;
  concurrency?: PluginConcurrencyOptions;
  features?: string[];
  setup(ctx: PluginContext): void | Promise<void>;
}

export interface ServeOptions {
  signal?: AbortSignal;
}

class TombstoneRing {
  private readonly order: string[] = new Array<string>(TOMBSTONE_CAPACITY).fill("");
  private readonly set: Set<string> = new Set<string>();
  private next = 0;

  add(id: string): void {
    if (this.set.has(id)) return;
    const evicted = this.order[this.next];
    if (evicted) {
      this.set.delete(evicted);
    }
    this.order[this.next] = id;
    this.set.add(id);
    this.next = (this.next + 1) % TOMBSTONE_CAPACITY;
  }

  has(id: string): boolean {
    return this.set.has(id);
  }
}

interface QueuedFrame {
  data: Buffer;
  control: boolean;
  resolveFlush?: () => void;
}

class BoundedFrameWriter {
  private readonly out: Writable;
  private readonly onWriteError: (err: Error) => void;
  private readonly queue: QueuedFrame[] = [];
  private totalBytes = 0;
  private normalFrames = 0;
  private normalBytes = 0;
  private flushing = false;
  private closed = false;
  private writeErr: Error | null = null;
  private readonly doneResolvers: Array<() => void> = [];

  constructor(out: Writable, onWriteError: (err: Error) => void) {
    this.out = out;
    this.onWriteError = onWriteError;
  }

  enqueue(env: Envelope, control: boolean, waitFlush = false): Promise<void> {
    const data = encodeFrame(env);
    if (this.closed) {
      return Promise.reject(
        this.writeErr ?? new PluginError("process_exited", "transport closed"),
      );
    }
    if (this.queue.length + 1 > MAX_WRITER_FRAMES || this.totalBytes + data.byteLength > MAX_WRITER_BYTES) {
      return Promise.reject(new PluginError("busy", "outbound frame queue is full"));
    }
    if (!control) {
      if (
        this.normalFrames + 1 > MAX_NORMAL_WRITER_FRAMES ||
        this.normalBytes + data.byteLength > MAX_NORMAL_WRITER_BYTES
      ) {
        return Promise.reject(new PluginError("busy", "outbound business frame queue is full"));
      }
      this.normalFrames++;
      this.normalBytes += data.byteLength;
    }

    let flushPromise: Promise<void> = Promise.resolve();
    let resolveFlush: (() => void) | undefined;
    if (waitFlush) {
      flushPromise = new Promise<void>((resolve) => {
        resolveFlush = resolve;
      });
    }
    this.queue.push({ data, control, resolveFlush });
    this.totalBytes += data.byteLength;
    this.pump();
    return flushPromise;
  }

  close(): Promise<void> {
    this.closed = true;
    if (!this.flushing && this.queue.length === 0) {
      return Promise.resolve();
    }
    return new Promise<void>((resolve) => {
      this.doneResolvers.push(resolve);
    });
  }

  private pump(): void {
    if (this.flushing) return;
    const item = this.queue.shift();
    if (!item) {
      if (this.closed) {
        this.notifyDone();
      }
      return;
    }
    this.totalBytes -= item.data.byteLength;
    if (!item.control) {
      this.normalFrames--;
      this.normalBytes -= item.data.byteLength;
    }
    this.flushing = true;
    this.out.write(item.data, (err) => {
      this.flushing = false;
      if (item.resolveFlush) {
        item.resolveFlush();
      }
      if (err) {
        this.writeErr = err;
        this.closed = true;
        while (this.queue.length > 0) {
          const dropped = this.queue.shift();
          if (dropped?.resolveFlush) dropped.resolveFlush();
        }
        this.totalBytes = 0;
        this.normalFrames = 0;
        this.normalBytes = 0;
        this.notifyDone();
        this.onWriteError(err);
        return;
      }
      this.pump();
    });
  }

  private notifyDone(): void {
    while (this.doneResolvers.length > 0) {
      const fn = this.doneResolvers.shift();
      if (fn) fn();
    }
  }
}

interface PendingOutbound {
  resolve: (body: Record<string, unknown>) => void;
  reject: (err: PluginError) => void;
  timer: ReturnType<typeof setTimeout>;
  cleanupAbort?: () => void;
}

interface UISurfaceSeqState {
  activeSeq: number;
  unmountedSeq: number;
}

class PeerSession {
  private readonly server: PluginServer;
  private readonly writer: BoundedFrameWriter;
  private readonly sessionAbort = new AbortController();
  private readonly limits: Record<ChannelKind, number>;
  private readonly inFlight: Record<ChannelKind, number> = {
    control: 0,
    tool: 0,
    syncHook: 0,
    uiEvent: 0,
  };
  private readonly activeInbound = new Map<string, AbortController>();
  private readonly activeTurns = new Map<
    string,
    { engineId: string; sessionId: string; controller: AbortController }
  >();
  private readonly pendingOutbound = new Map<string, PendingOutbound>();
  private readonly uiMountState = new Map<string, UISurfaceSeqState>();
  private readonly uiSurfaceChains = new Map<string, Promise<void>>();
  private readonly tombstones = new TombstoneRing();
  private readonly activeTasks = new Set<Promise<void>>();

  private handshaked = false;
  private draining = false;
  private lastHostSeq = 0;
  private nextPluginSeq = 0;
  private termErr: Error | null = null;
  private readonly finishedPromise: Promise<void>;
  private resolveFinished!: () => void;
  private finished = false;

  constructor(server: PluginServer, out: Writable, parentSignal?: AbortSignal) {
    this.server = server;
    this.limits = {
      control: MAX_CONTROL_HANDLERS,
      tool: server.toolConcurrency,
      syncHook: server.syncHookConcurrency,
      uiEvent: server.uiEventConcurrency,
    };
    this.finishedPromise = new Promise<void>((resolve) => {
      this.resolveFinished = resolve;
    });
    this.writer = new BoundedFrameWriter(out, (err) => {
      this.failSession(err);
    });
    if (parentSignal) {
      if (parentSignal.aborted) {
        this.finishGracefully();
      } else {
        parentSignal.addEventListener("abort", () => this.finishGracefully(), { once: true });
      }
    }
  }

  get sessionSignal(): AbortSignal {
    return this.sessionAbort.signal;
  }

  registerActiveTurn(turnId: string, engineId: string, sessionId: string, controller: AbortController): void {
    if (this.activeTurns.has(turnId)) {
      throw new PluginError("invalid_argument", `engine turn ${turnId} is already active`);
    }
    this.activeTurns.set(turnId, { engineId, sessionId, controller });
  }

  unregisterActiveTurn(turnId: string): void {
    this.activeTurns.delete(turnId);
  }

  getActiveTurnEngineId(turnId: string): string | undefined {
    return this.activeTurns.get(turnId)?.engineId;
  }

  /** 校验并推进 surfaceId 当前活跃挂载序号，始终受单调递增的 unmountedSeq 高水位约束。 */
  acceptUIMount(surfaceId: string, mountSeq?: number): boolean {
    if (mountSeq === undefined) {
      return true;
    }
    const state = this.uiMountState.get(surfaceId) ?? { activeSeq: 0, unmountedSeq: 0 };
    if (mountSeq < state.activeSeq || mountSeq <= state.unmountedSeq) {
      return false;
    }
    state.activeSeq = mountSeq;
    this.uiMountState.set(surfaceId, state);
    return true;
  }

  /** 校验并清理 surfaceId 活跃挂载序号，同时单调推进且永不清零 unmountedSeq 高水位。 */
  acceptUIUnmount(surfaceId: string, mountSeq?: number): boolean {
    const state = this.uiMountState.get(surfaceId) ?? { activeSeq: 0, unmountedSeq: 0 };
    if (mountSeq === undefined) {
      // 无序号兼容卸载须先按当前活跃序号抬高高水位，再清零 activeSeq，避免迟到旧序号穿透围栏。
      if (state.activeSeq > state.unmountedSeq) {
        state.unmountedSeq = state.activeSeq;
      }
      state.activeSeq = 0;
      if (state.unmountedSeq > 0) {
        this.uiMountState.set(surfaceId, state);
      }
      return true;
    }
    const stale = mountSeq < state.activeSeq || mountSeq <= state.unmountedSeq;
    if (mountSeq > state.unmountedSeq) {
      state.unmountedSeq = mountSeq;
    }
    if (stale) {
      this.uiMountState.set(surfaceId, state);
      return false;
    }
    state.activeSeq = 0;
    this.uiMountState.set(surfaceId, state);
    return true;
  }

  /** 返回指定 surfaceId 当前活跃挂载序号；未挂载时返回 undefined。 */
  activeUIMountSeq(surfaceId: string): number | undefined {
    if (!surfaceId) {
      return undefined;
    }
    const seq = this.uiMountState.get(surfaceId)?.activeSeq ?? 0;
    return seq > 0 ? seq : undefined;
  }

  /** 当 ui.mount 回调抛错时回滚当前活跃序号并抬高高水位，避免后续事件误填失效 mountSeq。 */
  rollbackUIMount(surfaceId: string, mountSeq?: number): void {
    if (!surfaceId || mountSeq === undefined) {
      return;
    }
    const state = this.uiMountState.get(surfaceId);
    if (!state || state.activeSeq !== mountSeq) {
      return;
    }
    state.activeSeq = 0;
    if (mountSeq > state.unmountedSeq) {
      state.unmountedSeq = mountSeq;
    }
    this.uiMountState.set(surfaceId, state);
  }

  /**
   * 按 surfaceId 维护同步挂接的 FIFO Promise 串行链：
   * 在任何 await 前同步更新队尾，确保同 surfaceId 的 ui.mount / ui.unmount 严格按到达顺序执行，
   * 同时保持跨 surfaceId 并行；链尾完成后清理 Map 条目防止内存泄漏。
   */
  serializeUISurface<T>(surfaceId: string, fn: () => Promise<T>, signal?: AbortSignal): Promise<T> {
    const prev = this.uiSurfaceChains.get(surfaceId);
    let settled = false;
    let onAbort: (() => void) | undefined;
    const run = async (): Promise<T> => {
      if (onAbort && signal) {
        signal.removeEventListener("abort", onAbort);
      }
      if (settled || signal?.aborted) {
        throw signal ? abortReasonToPluginError(signal) : new PluginError("cancelled", "request cancelled");
      }
      return await fn();
    };
    // 统一经 Promise 链延后启动 fn，确保 uiSurfaceChains.set 先于任何回调执行完成挂接。
    const turn = prev ? prev.then(run, run) : Promise.resolve().then(run);
    const tail = turn.then(
      () => undefined,
      () => undefined,
    );
    this.uiSurfaceChains.set(surfaceId, tail);
    void tail.finally(() => {
      if (this.uiSurfaceChains.get(surfaceId) === tail) {
        this.uiSurfaceChains.delete(surfaceId);
      }
    });
    if (!prev || !signal) {
      return turn;
    }
    return new Promise<T>((resolve, reject) => {
      onAbort = () => {
        if (settled) return;
        settled = true;
        reject(abortReasonToPluginError(signal));
      };
      if (signal.aborted) {
        onAbort();
        return;
      }
      signal.addEventListener("abort", onAbort, { once: true });
      turn.then(
        (val) => {
          if (settled) return;
          settled = true;
          signal.removeEventListener("abort", onAbort!);
          resolve(val);
        },
        (err) => {
          if (settled) return;
          settled = true;
          signal.removeEventListener("abort", onAbort!);
          reject(err);
        },
      );
    });
  }

  async run(input: Readable): Promise<void> {
    let buffered: Buffer = Buffer.alloc(0);

    const onData = (chunk: Buffer | string) => {
      if (this.finished) return;
      const incoming = typeof chunk === "string" ? Buffer.from(chunk, "utf8") : chunk;
      buffered = buffered.byteLength === 0 ? incoming : Buffer.concat([buffered, incoming]);

      while (!this.finished) {
        const nlIdx = buffered.indexOf(0x0a);
        if (nlIdx < 0) {
          if (buffered.byteLength > MAX_FRAME_BYTES) {
            this.failSession(new PluginError("protocol_error", "frame exceeds 1 MiB limit"));
          }
          return;
        }
        const line = buffered.subarray(0, nlIdx);
        buffered = buffered.subarray(nlIdx + 1);
        if (line.byteLength === 0) {
          this.failSession(new PluginError("protocol_error", "empty frame line"));
          return;
        }
        if (line.byteLength > MAX_FRAME_BYTES) {
          this.failSession(new PluginError("protocol_error", "frame exceeds 1 MiB limit"));
          return;
        }
        let env: Envelope;
        try {
          env = decodeFrame(line);
        } catch (err) {
          this.failSession(err instanceof Error ? err : new PluginError("protocol_error", "invalid frame"));
          return;
        }
        this.handleFrame(env);
      }
    };

    const onEnd = () => {
      if (this.finished) return;
      if (buffered.byteLength > 0) {
        this.failSession(new PluginError("protocol_error", "unexpected EOF before LF frame terminator"));
        return;
      }
      this.finishGracefully();
    };

    const onError = (err: Error) => {
      if (!this.finished) {
        this.failSession(err);
      }
    };

    input.on("data", onData);
    input.on("end", onEnd);
    input.on("close", onEnd);
    input.on("error", onError);

    try {
      await this.finishedPromise;
    } finally {
      input.off("data", onData);
      input.off("end", onEnd);
      input.off("close", onEnd);
      input.off("error", onError);
    }

    if (this.activeTasks.size > 0) {
      await Promise.allSettled([...this.activeTasks]);
    }
    await this.writer.close();

    if (this.termErr) {
      throw this.termErr;
    }
  }

  sendRequest(
    op: Op,
    body: Record<string, unknown>,
    opts?: { signal?: AbortSignal; timeoutMs?: number },
  ): Promise<Record<string, unknown>> {
    if (!this.handshaked || this.draining) {
      return Promise.reject(new PluginError("process_exited", "plugin session is not ready"));
    }
    if (this.pendingOutbound.size >= MAX_OUTBOUND_INFLIGHT) {
      return Promise.reject(new PluginError("busy", "too many in-flight outbound requests"));
    }

    const scope = this.server.currentScope();
    const signal = opts?.signal ?? scope?.signal;
    if (signal?.aborted) {
      return Promise.reject(abortReasonToPluginError(signal));
    }

    let timeoutMs = opts?.timeoutMs ?? DEFAULT_CAPABILITY_BUDGET_MS;
    if (scope?.deadlineMs !== undefined) {
      const rem = scope.deadlineMs - Date.now();
      if (rem <= 0) {
        return Promise.reject(new PluginError("deadline_exceeded", "request deadline already exceeded"));
      }
      timeoutMs = Math.min(timeoutMs, rem);
    }
    timeoutMs = Math.max(MIN_TIMEOUT_MS, Math.min(MAX_TIMEOUT_MS, Math.trunc(timeoutMs)));

    this.nextPluginSeq++;
    const reqId = formatRequestId("p", this.nextPluginSeq);

    return new Promise<Record<string, unknown>>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.cancelOutbound(reqId);
        reject(new PluginError("deadline_exceeded", "outbound request timed out"));
      }, timeoutMs);

      let cleanupAbort: (() => void) | undefined;
      if (signal) {
        const onAbort = () => {
          this.cancelOutbound(reqId);
          reject(abortReasonToPluginError(signal));
        };
        signal.addEventListener("abort", onAbort, { once: true });
        cleanupAbort = () => signal.removeEventListener("abort", onAbort);
      }

      this.pendingOutbound.set(reqId, { resolve, reject, timer, cleanupAbort });

      const env: RequestEnvelope = {
        v: PROTOCOL_VERSION,
        kind: "request",
        id: reqId,
        op,
        timeoutMs,
        body,
      };
      this.writer.enqueue(env, false).catch((err) => {
        const pending = this.pendingOutbound.get(reqId);
        if (pending) {
          this.pendingOutbound.delete(reqId);
          clearTimeout(pending.timer);
          pending.cleanupAbort?.();
          this.tombstones.add(reqId);
        }
        reject(err instanceof PluginError ? err : new PluginError("busy", "failed to enqueue outbound request"));
      });
    });
  }

  sendNotify(op: NotifyOp, body: Record<string, unknown>, control = false): Promise<void> {
    if (!this.handshaked || this.draining) {
      return Promise.reject(new PluginError("process_exited", "plugin session is not ready"));
    }
    return this.writer.enqueue(
      {
        v: PROTOCOL_VERSION,
        kind: "notify",
        op,
        body,
      },
      control,
    );
  }

  private cancelOutbound(reqId: string): void {
    const pending = this.pendingOutbound.get(reqId);
    if (!pending) return;
    this.pendingOutbound.delete(reqId);
    clearTimeout(pending.timer);
    pending.cleanupAbort?.();
    this.tombstones.add(reqId);

    const cancelBody: CancelBody = { requestId: reqId };
    this.writer
      .enqueue(
        {
          v: PROTOCOL_VERSION,
          kind: "notify",
          op: "cancel",
          body: cancelBody as unknown as Record<string, unknown>,
        },
        true,
      )
      .catch(() => {});
  }

  private handleFrame(env: Envelope): void {
    switch (env.kind) {
      case "request":
        this.handleInboundRequest(env);
        break;
      case "response":
        this.handleInboundResponse(env);
        break;
      case "notify":
        this.handleInboundNotify(env);
        break;
    }
  }

  private handleInboundRequest(env: RequestEnvelope): void {
    const parsed = parseRequestId(env.id);
    if (!parsed || parsed.prefix !== "h") {
      this.failSession(new PluginError("protocol_error", "host request id must have h: prefix"));
      return;
    }
    if (parsed.seq <= this.lastHostSeq) {
      this.failSession(new PluginError("protocol_error", "host request id must strictly increase"));
      return;
    }
    this.lastHostSeq = parsed.seq;

    if (!this.handshaked) {
      if (env.op !== "hello") {
        void this.sendError(env.id, createWireError("protocol_error", "hello must be the first request"), true);
        this.failSession(new PluginError("protocol_error", "received non-hello request before handshake"));
        return;
      }
      this.handleHello(env);
      return;
    }

    if (env.op === "hello") {
      void this.sendError(env.id, createWireError("protocol_error", "duplicate hello request"), true);
      this.failSession(new PluginError("protocol_error", "duplicate hello request"));
      return;
    }

    if (env.op === "ping") {
      if (Object.keys(env.body).length !== 0) {
        void this.sendError(env.id, createWireError("protocol_error", "ping body must be {}"), true);
        this.failSession(new PluginError("protocol_error", "invalid ping body"));
        return;
      }
      void this.sendOk(env.id, {}, true);
      return;
    }

    if (env.op === "shutdown") {
      if (Object.keys(env.body).length !== 0) {
        void this.sendError(env.id, createWireError("protocol_error", "shutdown body must be {}"), true);
        this.failSession(new PluginError("protocol_error", "invalid shutdown body"));
        return;
      }
      this.draining = true;
      void this.sendOk(env.id, {}, true, true).finally(() => {
        this.finishGracefully();
      });
      return;
    }

    if (this.draining) {
      void this.sendError(env.id, createWireError("process_exited", "plugin is shutting down"), true);
      return;
    }

    const ch = requestChannel(env.op);
    if (!ch) {
      void this.sendError(env.id, createWireError("unsupported", "unsupported operation"), true);
      return;
    }
    if (this.inFlight[ch] >= this.limits[ch]) {
      this.sendResponseError(env.id, createWireError("busy", busyMessage(ch)));
      return;
    }

    this.inFlight[ch]++;
    const controller = new AbortController();
    const deadlineMs = Date.now() + env.timeoutMs;
    const timer = setTimeout(() => {
      controller.abort(new PluginError("deadline_exceeded", "request deadline exceeded"));
    }, env.timeoutMs);
    this.activeInbound.set(env.id, controller);

    const task = this.dispatchRequest(env, ch, controller, timer, deadlineMs);
    this.activeTasks.add(task);
    void task.finally(() => {
      this.activeTasks.delete(task);
    });
  }

  private handleHello(env: RequestEnvelope): void {
    const raw = env.body;
    const pluginId = typeof raw.pluginId === "string" ? raw.pluginId : "";
    const pluginVersion = typeof raw.pluginVersion === "string" ? raw.pluginVersion : "";
    const manifestSha256 = typeof raw.manifestSha256 === "string" ? raw.manifestSha256 : "";
    const nonce = typeof raw.nonce === "string" ? raw.nonce : "";
    const apiRaw = raw.api;
    const reqConcurrency = typeof raw.concurrency === "number" ? raw.concurrency : 0;

    if (
      !isValidPluginId(pluginId) ||
      !isValidSemver(pluginVersion) ||
      !isLowerHex64(manifestSha256) ||
      !isLowerHex32(nonce) ||
      !isPlainObject(apiRaw) ||
      typeof apiRaw.major !== "number" ||
      typeof apiRaw.minMinor !== "number" ||
      typeof apiRaw.maxMinor !== "number"
    ) {
      const perr = new PluginError("protocol_error", "invalid hello request payload");
      void this.sendError(env.id, perr.toWireError(), true, true).finally(() => this.failSession(perr));
      return;
    }

    const helloReq: HelloRequest = {
      pluginId,
      pluginVersion,
      manifestSha256,
      nonce,
      api: {
        major: apiRaw.major,
        minMinor: apiRaw.minMinor,
        maxMinor: apiRaw.maxMinor,
      },
      concurrency: reqConcurrency || undefined,
    };

    const id = this.server.identity;
    if (helloReq.pluginId !== id.id || helloReq.pluginVersion !== id.version) {
      const perr = new PluginError("incompatible", "plugin identity mismatch");
      void this.sendError(env.id, perr.toWireError(), true, true).finally(() => this.failSession(perr));
      return;
    }

    let selected: Version;
    try {
      selected = negotiateVersion(helloReq.api, id.api);
    } catch (err) {
      const perr = err instanceof PluginError ? err : new PluginError("incompatible", "version negotiation failed");
      void this.sendError(env.id, perr.toWireError(), true, true).finally(() => this.failSession(perr));
      return;
    }

    let negotiated = this.server.toolConcurrency;
    if (helloReq.concurrency && helloReq.concurrency > 0 && helloReq.concurrency < negotiated) {
      negotiated = helloReq.concurrency;
    }
    negotiated = Math.max(MIN_TOOL_CONCURRENCY, Math.min(MAX_TOOL_CONCURRENCY, negotiated));
    this.limits.tool = negotiated;
    this.handshaked = true;

    const resp: HelloResponse = {
      pluginId: id.id,
      pluginVersion: id.version,
      manifestSha256: helloReq.manifestSha256,
      selected,
      nonce: helloReq.nonce,
      concurrency: negotiated,
      features: [...this.server.features],
    };
    void this.sendOk(env.id, resp as unknown as Record<string, unknown>, true);
  }

  private handleInboundResponse(env: ResponseEnvelope): void {
    const parsed = parseRequestId(env.id);
    if (!parsed || parsed.prefix !== "p") {
      this.failSession(new PluginError("protocol_error", "response id must match plugin-initiated p: request"));
      return;
    }
    const pending = this.pendingOutbound.get(env.id);
    if (pending) {
      this.pendingOutbound.delete(env.id);
      clearTimeout(pending.timer);
      pending.cleanupAbort?.();
      this.tombstones.add(env.id);
      if (env.ok) {
        pending.resolve(env.body);
      } else {
        pending.reject(PluginError.fromWireError(env.error));
      }
      return;
    }
    if (this.tombstones.has(env.id)) {
      return;
    }
    this.failSession(new PluginError("protocol_error", "response for unknown request id"));
  }

  private handleInboundNotify(env: Envelope & { kind: "notify" }): void {
    if (!this.handshaked) {
      this.failSession(new PluginError("protocol_error", "received notify before handshake"));
      return;
    }
    if (env.op === "cancel") {
      const reqId = typeof env.body.requestId === "string" ? env.body.requestId : "";
      const parsed = parseRequestId(reqId);
      if (!parsed || parsed.prefix !== "h") {
        this.failSession(new PluginError("protocol_error", "host cancel notify may only cancel h: requests"));
        return;
      }
      const ctrl = this.activeInbound.get(reqId);
      if (ctrl) {
        ctrl.abort(new PluginError("cancelled", "request cancelled by host"));
      }
      return;
    }

    if (env.op === "engine.turn_cancel") {
      this.handleEngineTurnCancel(env.body);
      return;
    }

    if (env.op === "process.stdio_event") {
      if (!this.draining) {
        this.server.dispatchProcessStdioEvent(env.body);
      }
      return;
    }

    const ch = inboundNotifyChannel(env.op);
    if (!ch) {
      this.failSession(new PluginError("protocol_error", "invalid host-to-plugin notify op"));
      return;
    }
    if (this.draining) return;

    if (this.inFlight[ch] >= this.limits[ch]) {
      this.server.recordDroppedEvent();
      return;
    }
    this.inFlight[ch]++;

    const task = this.dispatchNotify(env.op, env.body, ch);
    this.activeTasks.add(task);
    void task.finally(() => {
      this.activeTasks.delete(task);
    });
  }

  private handleEngineTurnCancel(body: Record<string, unknown>): void {
    const turnId = typeof body.turnId === "string" ? body.turnId : "";
    if (!turnId) return;
    const cancelBody: EngineTurnCancelBody = {
      turnId,
      sessionId: typeof body.sessionId === "string" ? body.sessionId : undefined,
      reason: typeof body.reason === "string" ? body.reason : undefined,
    };
    const active = this.activeTurns.get(turnId);
    if (active && !active.controller.signal.aborted) {
      active.controller.abort(new PluginError("cancelled", cancelBody.reason || "turn cancelled by host"));
    }
    if (this.draining) return;
    const task = this.server
      .dispatchEngineTurnCancel(cancelBody, active?.engineId)
      .catch(() => {
        // 异步取消回调异常不打断协议会话。
      });
    this.activeTasks.add(task);
    void task.finally(() => {
      this.activeTasks.delete(task);
    });
  }

  private async dispatchRequest(
    env: RequestEnvelope,
    ch: ChannelKind,
    controller: AbortController,
    timer: ReturnType<typeof setTimeout>,
    deadlineMs: number,
  ): Promise<void> {
    let responseBody: Record<string, unknown> | null = null;
    let wireErr: WireError | null = null;
    try {
      responseBody = await this.server.executeRequestOp(this, env, controller.signal, deadlineMs);
    } catch (err) {
      wireErr = mapHandlerError(controller.signal, err);
    } finally {
      clearTimeout(timer);
      // 先将终态响应入写队列，再释放通道并发槽位，避免并发上限为 1 时误撞 busy。
      if (wireErr) {
        this.sendResponseError(env.id, wireErr);
      } else if (responseBody !== null) {
        this.sendOk(env.id, responseBody, false).catch((err) => {
          const fallback = err instanceof PluginError ? err.toWireError() : createWireError("busy", "failed to enqueue response");
          this.sendResponseError(env.id, fallback);
        });
      }
      this.activeInbound.delete(env.id);
      if (this.inFlight[ch] > 0) {
        this.inFlight[ch]--;
      }
    }
  }

  private async dispatchNotify(
    op: NotifyOp,
    body: Record<string, unknown>,
    ch: ChannelKind,
  ): Promise<void> {
    try {
      await this.server.executeNotifyOp(this, op, body, this.sessionAbort.signal);
    } catch {
      // 异步只读通知不向宿主回传错误，防止级联打断协议会话。
    } finally {
      if (this.inFlight[ch] > 0) {
        this.inFlight[ch]--;
      }
    }
  }

  private sendOk(
    id: string,
    body: Record<string, unknown>,
    control: boolean,
    waitFlush = false,
  ): Promise<void> {
    return this.writer.enqueue(
      {
        v: PROTOCOL_VERSION,
        kind: "response",
        id,
        ok: true,
        body,
      },
      control,
      waitFlush,
    );
  }

  private sendError(
    id: string,
    error: WireError,
    control: boolean,
    waitFlush = false,
  ): Promise<void> {
    return this.writer.enqueue(
      {
        v: PROTOCOL_VERSION,
        kind: "response",
        id,
        ok: false,
        error,
      },
      control,
      waitFlush,
    );
  }

  private sendResponseError(id: string, error: WireError): void {
    this.sendError(id, error, false).catch(() => {
      void this.sendError(id, error, true).catch(() => {});
    });
  }

  private failSession(err: Error): void {
    if (!this.termErr) {
      this.termErr = err;
    }
    this.draining = true;
    for (const [id, pending] of this.pendingOutbound) {
      this.pendingOutbound.delete(id);
      clearTimeout(pending.timer);
      pending.cleanupAbort?.();
      this.tombstones.add(id);
      pending.reject(new PluginError("process_exited", "connection closed"));
    }
    for (const [id, ctrl] of this.activeInbound) {
      this.activeInbound.delete(id);
      ctrl.abort(new PluginError("process_exited", "connection closed"));
    }
    for (const [turnId, active] of this.activeTurns) {
      this.activeTurns.delete(turnId);
      active.controller.abort(new PluginError("process_exited", "connection closed"));
    }
    this.sessionAbort.abort(err);
    this.markFinished();
  }

  private finishGracefully(): void {
    this.draining = true;
    for (const [id, ctrl] of this.activeInbound) {
      this.activeInbound.delete(id);
      ctrl.abort(new PluginError("cancelled", "plugin shutting down"));
    }
    for (const [turnId, active] of this.activeTurns) {
      this.activeTurns.delete(turnId);
      active.controller.abort(new PluginError("cancelled", "plugin shutting down"));
    }
    for (const [id, pending] of this.pendingOutbound) {
      this.pendingOutbound.delete(id);
      clearTimeout(pending.timer);
      pending.cleanupAbort?.();
      this.tombstones.add(id);
      pending.reject(new PluginError("cancelled", "plugin shutting down"));
    }
    this.sessionAbort.abort(new PluginError("cancelled", "plugin shutting down"));
    this.markFinished();
  }

  private markFinished(): void {
    if (this.finished) return;
    this.finished = true;
    this.resolveFinished();
  }
}

export class PluginServer {
  private readonly explicitApi: boolean;
  private identityValue: Identity;
  readonly toolConcurrency: number;
  readonly syncHookConcurrency: number;
  readonly uiEventConcurrency: number;
  readonly features: readonly string[];

  private readonly scopeStorage = new AsyncLocalStorage<CallScope>();
  private readonly tools = new Map<string, ToolHandler>();
  private readonly toolAliases = new Map<string, string>();
  private readonly engines = new Map<string, EngineHandler>();
  private readonly processStdioListeners = new Map<string, Set<ProcessStdioEventHandler>>();
  private readonly processStdioAnyListeners = new Set<ProcessStdioEventHandler>();
  private readonly hooks = new Map<EventHook, HookHandler>();
  private readonly interceptors = new Map<string, InterceptHandler>();
  private readonly commands = new Map<string, CommandHandler>();
  private commandListHandler: CommandListHandler | null = null;
  private mentionHandler: MentionHandler | null = null;
  private providerHandlers: ProviderHandlers | null = null;
  private readonly resources = new Map<string, ResourceHandlers>();
  private readonly services = new Map<string, ServiceHandler>();
  private sessionEventHandler: SessionEventHandler | null = null;
  private stateSyncHandler: StateSyncHandler | null = null;
  private uiMountHandler: UIMountHandler | null = null;
  private uiUnmountHandler: UIUnmountHandler | null = null;
  private uiRpcCatchAll: UIRPCHandler | null = null;
  private readonly uiRpcMethods = new Map<string, UIRPCMethodHandler>();
  private uiActionHandler: UIActionHandler | null = null;

  private activePeer: PeerSession | null = null;
  private setupPromise: Promise<void> | null = null;
  private serving = false;
  private droppedEventCount = 0;

  constructor(def: PluginDefinition) {
    if (!isValidPluginId(def.id)) {
      throw new PluginError("invalid_manifest", `invalid plugin id: ${def.id}`);
    }
    if (!isValidSemver(def.version)) {
      throw new PluginError("invalid_manifest", `invalid plugin version: ${def.version}`);
    }
    const api = def.api ?? { ...V2_0_RANGE };
    if (api.major !== PROTOCOL_VERSION || api.minMinor > api.maxMinor) {
      throw new PluginError("incompatible", "plugin API range must target v2");
    }
    this.explicitApi = Boolean(def.api);
    this.identityValue = Object.freeze({ id: def.id, version: def.version, api: Object.freeze({ ...api }) });

    const toolConc = def.concurrency?.tool ?? DEFAULT_TOOL_CONCURRENCY;
    const syncConc = def.concurrency?.syncHook ?? DEFAULT_SYNC_HOOK_CONCURRENCY;
    const uiConc = def.concurrency?.uiEvent ?? DEFAULT_UI_EVENT_CONCURRENCY;
    if (!Number.isInteger(toolConc) || toolConc < MIN_TOOL_CONCURRENCY || toolConc > MAX_TOOL_CONCURRENCY) {
      throw new PluginError("invalid_argument", `tool concurrency must be in ${MIN_TOOL_CONCURRENCY}..${MAX_TOOL_CONCURRENCY}`);
    }
    if (!Number.isInteger(syncConc) || syncConc < 1 || syncConc > 16) {
      throw new PluginError("invalid_argument", "syncHook concurrency must be in 1..16");
    }
    if (!Number.isInteger(uiConc) || uiConc < 1 || uiConc > 32) {
      throw new PluginError("invalid_argument", "uiEvent concurrency must be in 1..32");
    }
    this.toolConcurrency = toolConc;
    this.syncHookConcurrency = syncConc;
    this.uiEventConcurrency = uiConc;
    const baseFeatures = def.features ? [...def.features] : ["channels-v2"];
    if (baseFeatures.length > 32) {
      throw new PluginError("invalid_argument", "features exceeds 32 items");
    }
    if (!baseFeatures.includes(FEATURE_UI_MOUNT_SEQ) && baseFeatures.length < 32) {
      baseFeatures.push(FEATURE_UI_MOUNT_SEQ);
    }
    this.features = Object.freeze(baseFeatures);

    const ctx = this.createPluginContext();
    const maybePromise = def.setup(ctx);
    if (maybePromise && typeof (maybePromise as Promise<void>).then === "function") {
      this.setupPromise = maybePromise;
    }
  }

  get identity(): Identity {
    return this.identityValue;
  }

  get droppedEvents(): number {
    return this.droppedEventCount;
  }

  recordDroppedEvent(): void {
    this.droppedEventCount++;
  }

  currentScope(): CallScope | undefined {
    return this.scopeStorage.getStore();
  }

  /** 在给定的双向流上运行 Plume v2 协议主循环（适用于内存 PassThrough 测试与自定义传输层）。 */
  async serve(input: Readable, output: Writable, opts?: ServeOptions): Promise<void> {
    if (this.serving) {
      throw new PluginError("busy", "plugin server is already running");
    }
    if (this.setupPromise) {
      await this.setupPromise;
      this.setupPromise = null;
    }
    this.serving = true;
    const peer = new PeerSession(this, output, opts?.signal);
    this.activePeer = peer;
    try {
      await peer.run(input);
    } finally {
      this.activePeer = null;
      this.serving = false;
    }
  }

  /** 绑定标准 `process.stdin` / `process.stdout` 启动插件，并自动将 `console.log` 重定向至 `stderr`。 */
  async run(opts?: ServeOptions): Promise<void> {
    const origLog = console.log;
    const origInfo = console.info;
    const origDebug = console.debug;
    const origWarn = console.warn;
    const writeStderr = (...args: unknown[]) => {
      this.writeLogLine(args);
    };
    console.log = writeStderr;
    console.info = writeStderr;
    console.debug = writeStderr;
    console.warn = writeStderr;
    try {
      await this.serve(process.stdin, process.stdout, opts);
    } finally {
      console.log = origLog;
      console.info = origInfo;
      console.debug = origDebug;
      console.warn = origWarn;
    }
  }

  async executeRequestOp(
    peer: PeerSession,
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    switch (env.op) {
      case "tool.call":
        return this.execToolCall(peer, env, signal, deadlineMs);
      case "command.list":
        return this.execCommandList(env, signal, deadlineMs);
      case "command.exec":
        return this.execCommandExec(env, signal, deadlineMs);
      case "hook.intercept":
        return this.execHookIntercept(env, signal, deadlineMs);
      case "mention.query":
        return this.execMentionQuery(env, signal, deadlineMs);
      case "provider.list":
      case "provider.save":
      case "provider.remove":
      case "provider.failed":
        return this.execProviderOp(env, signal, deadlineMs);
      case "resource.list":
      case "resource.read":
        return this.execResourceOp(env, signal, deadlineMs);
      case "service.call":
        return this.execServiceCall(env, signal, deadlineMs);
      case "ui.mount":
        return this.execUIMount(peer, env, signal, deadlineMs);
      case "ui.unmount":
        return this.execUIUnmount(peer, env, signal, deadlineMs);
      case "ui.rpc":
        return this.execUIRPC(env, signal, deadlineMs);
      case "ui.action":
        return this.execUIAction(env, signal, deadlineMs);
      case "hook.event":
        return this.execHookEventRequest(env, signal, deadlineMs);
      case "engine.models":
        return this.execEngineModels(env, signal, deadlineMs);
      case "engine.turn_start":
        return this.execEngineTurnStart(peer, env, signal, deadlineMs);
      case "engine.turn_steer":
        return this.execEngineTurnSteer(peer, env, signal, deadlineMs);
      default:
        throw new PluginError("unsupported", "unsupported operation");
    }
  }

  async executeNotifyOp(
    peer: PeerSession,
    op: NotifyOp,
    body: Record<string, unknown>,
    signal: AbortSignal,
  ): Promise<void> {
    switch (op) {
      case "hook.event": {
        const ev = parseHookEvent(body);
        const fn = this.hooks.get(ev.name);
        if (fn) {
          await this.scopeStorage.run({ sessionId: ev.sessionId, signal }, () => fn(ev));
        }
        return;
      }
      case "session.event": {
        if (typeof body.event !== "string" || typeof body.sessionId !== "string") return;
        const fn = this.sessionEventHandler;
        if (fn) {
          const ev: SessionEventBody = {
            event: body.event,
            sessionId: body.sessionId,
            draft: typeof body.draft === "string" ? body.draft : undefined,
            payload: body.payload,
          };
          await this.scopeStorage.run({ sessionId: ev.sessionId, signal }, () => fn(ev));
        }
        return;
      }
      case "state.sync": {
        const syncBody = parseStateSyncBody(body);
        const fn = this.stateSyncHandler;
        if (fn) {
          await this.scopeStorage.run({ sessionId: syncBody.sessionId, signal }, () => fn(syncBody));
        }
        return;
      }
      case "ui.mount": {
        const req = parseUIMountRequest(body);
        await peer.serializeUISurface(
          req.surfaceId,
          async () => {
            if (!peer.acceptUIMount(req.surfaceId, req.mountSeq)) {
              return;
            }
            const fn = this.uiMountHandler;
            if (fn) {
              try {
                await this.scopeStorage.run(
                  {
                    sessionId: req.sessionId,
                    surfaceId: req.surfaceId,
                    slotId: req.slotId,
                    mountSeq: req.mountSeq,
                    signal,
                  },
                  () => fn(req, signal),
                );
              } catch (err) {
                peer.rollbackUIMount(req.surfaceId, req.mountSeq);
                throw err;
              }
            }
          },
          signal,
        );
        return;
      }
      case "ui.unmount": {
        const unmount = parseUIUnmountBody(body);
        await peer.serializeUISurface(
          unmount.surfaceId,
          async () => {
            if (!peer.acceptUIUnmount(unmount.surfaceId, unmount.mountSeq)) {
              return;
            }
            const fn = this.uiUnmountHandler;
            if (fn) {
              await this.scopeStorage.run({ surfaceId: unmount.surfaceId, signal }, () => fn(unmount, signal));
            }
          },
          signal,
        );
        return;
      }
      default:
        return;
    }
  }

  private async execToolCall(
    peer: PeerSession,
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const raw = env.body;
    const callId = typeof raw.callId === "string" ? raw.callId : "";
    const toolName = typeof raw.tool === "string" ? raw.tool : "";
    if (!callId || !isValidLocalName(toolName) || !isPlainObject(raw.input)) {
      throw new PluginError("invalid_argument", "invalid tool.call payload");
    }
    const canonical = this.toolAliases.get(toolName) ?? toolName;
    const handler = this.tools.get(canonical);
    if (!handler) {
      throw new PluginError("not_found", `tool ${toolName} not registered`);
    }

    const call: ToolCall = {
      callId,
      tool: toolName,
      sessionId: typeof raw.sessionId === "string" ? raw.sessionId : undefined,
      cwd: typeof raw.cwd === "string" ? raw.cwd : undefined,
      readOnly: typeof raw.readOnly === "boolean" ? raw.readOnly : undefined,
      permissionMode: typeof raw.permissionMode === "string" ? raw.permissionMode : undefined,
      shell: typeof raw.shell === "string" ? raw.shell : undefined,
      input: raw.input,
    };

    const scope: CallScope = {
      requestId: env.id,
      callId: call.callId,
      sessionId: call.sessionId,
      signal,
      deadlineMs,
    };

    const runCtx = this.createToolRunContext(peer, call, signal);
    const result = await this.scopeStorage.run(scope, () => handler(call.input, runCtx));
    if (!isPlainObject(result)) {
      throw new PluginError("invalid_result", "tool result must be an object");
    }
    validateToolResult(result as ToolResult);
    return result as Record<string, unknown>;
  }

  private async execCommandList(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    if (Object.keys(env.body).length !== 0) {
      throw new PluginError("invalid_argument", "command.list body must be {}");
    }
    if (!this.commandListHandler) {
      throw new PluginError("unsupported", "command.list handler not registered");
    }
    const list = await this.scopeStorage.run({ requestId: env.id, signal, deadlineMs }, () =>
      this.commandListHandler!(signal),
    );
    return { commands: Array.isArray(list) ? list : [] };
  }

  private async execCommandExec(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const command = typeof env.body.command === "string" ? env.body.command : "";
    if (!command) {
      throw new PluginError("invalid_argument", "command.exec requires command");
    }
    const prefix = typeof env.body.prefix === "string" ? env.body.prefix : "";
    const req: CommandExecRequest = {
      command,
      prefix: prefix || undefined,
      args: typeof env.body.args === "string" ? env.body.args : undefined,
      sessionId: typeof env.body.sessionId === "string" ? env.body.sessionId : undefined,
      cwd: typeof env.body.cwd === "string" ? env.body.cwd : undefined,
    };
    const handler =
      this.commands.get(`${prefix}${command}`) ??
      this.commands.get(command) ??
      this.commands.get(`/${command}`) ??
      this.commands.get(`$${command}`);
    if (!handler) {
      throw new PluginError("not_found", "command handler not registered");
    }
    const res = await this.scopeStorage.run(
      { requestId: env.id, sessionId: req.sessionId, signal, deadlineMs },
      () => handler(req, signal),
    );
    return res as unknown as Record<string, unknown>;
  }

  private async execHookIntercept(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const hook = typeof env.body.hook === "string" ? env.body.hook : "";
    const phase = typeof env.body.phase === "string" ? env.body.phase : "";
    if (!isValidInterceptorHook(hook) || (phase !== "before" && phase !== "after") || !isPlainObject(env.body.payload)) {
      throw new PluginError("invalid_argument", "invalid hook.intercept request");
    }
    const fn = this.interceptors.get(`${hook}:${phase}`) ?? this.interceptors.get(`${hook}:both`);
    if (!fn) {
      throw new PluginError("not_found", "interceptor handler not registered");
    }
    const req: HookInterceptRequest = {
      hook,
      phase,
      sessionId: typeof env.body.sessionId === "string" ? env.body.sessionId : undefined,
      payload: env.body.payload,
    };
    const res = await this.scopeStorage.run(
      { requestId: env.id, sessionId: req.sessionId, signal, deadlineMs },
      () => fn(req, signal),
    );
    return (isPlainObject(res) ? res : {}) as Record<string, unknown>;
  }

  private async execMentionQuery(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    if (!this.mentionHandler) {
      throw new PluginError("unsupported", "mention handler not registered");
    }
    const req: MentionQueryRequest = {
      query: typeof env.body.query === "string" ? env.body.query : "",
      sessionId: typeof env.body.sessionId === "string" ? env.body.sessionId : undefined,
      cwd: typeof env.body.cwd === "string" ? env.body.cwd : undefined,
      limit: typeof env.body.limit === "number" ? env.body.limit : undefined,
    };
    const res = await this.scopeStorage.run(
      { requestId: env.id, sessionId: req.sessionId, signal, deadlineMs },
      () => this.mentionHandler!(req, signal),
    );
    return { items: Array.isArray(res?.items) ? res.items : [] };
  }

  private async execProviderOp(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const handlers = this.providerHandlers;
    if (!handlers) {
      throw new PluginError("unsupported", "provider handlers not registered");
    }
    const scope: CallScope = { requestId: env.id, signal, deadlineMs };
    switch (env.op) {
      case "provider.list": {
        if (!handlers.list) throw new PluginError("unsupported", "provider.list handler not registered");
        const providers = await this.scopeStorage.run(scope, () => handlers.list!(signal));
        return { providers: Array.isArray(providers) ? providers : [] };
      }
      case "provider.save": {
        if (!handlers.save) throw new PluginError("unsupported", "provider.save handler not registered");
        if (!isPlainObject(env.body.provider)) {
          throw new PluginError("invalid_argument", "invalid provider.save request");
        }
        await this.scopeStorage.run(scope, () =>
          handlers.save!(env.body as unknown as ProviderSaveRequest, signal),
        );
        return {};
      }
      case "provider.remove": {
        if (!handlers.remove) throw new PluginError("unsupported", "provider.remove handler not registered");
        if (typeof env.body.providerId !== "string" || !env.body.providerId) {
          throw new PluginError("invalid_argument", "invalid provider.remove request");
        }
        await this.scopeStorage.run(scope, () =>
          handlers.remove!(env.body as unknown as ProviderRemoveRequest, signal),
        );
        return {};
      }
      case "provider.failed": {
        if (!handlers.failed) throw new PluginError("unsupported", "provider.failed handler not registered");
        if (typeof env.body.providerId !== "string" || !env.body.providerId) {
          throw new PluginError("invalid_argument", "invalid provider.failed request");
        }
        await this.scopeStorage.run(scope, () =>
          handlers.failed!(env.body as unknown as ProviderFailedRequest, signal),
        );
        return {};
      }
      default:
        throw new PluginError("unsupported", "unsupported provider operation");
    }
  }

  private async execResourceOp(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const sessionId = typeof env.body.sessionId === "string" ? env.body.sessionId : undefined;
    const scope: CallScope = { requestId: env.id, sessionId, signal, deadlineMs };

    if (env.op === "resource.list") {
      const req: ResourceListRequest = {
        scheme: typeof env.body.scheme === "string" ? env.body.scheme : undefined,
        prefix: typeof env.body.prefix === "string" ? env.body.prefix : undefined,
        sessionId,
      };
      if (req.scheme) {
        const h = this.resources.get(req.scheme);
        if (!h) throw new PluginError("not_found", "resource scheme not registered");
        if (!h.list) throw new PluginError("unsupported", "resource.list handler not registered");
        const entries = await this.scopeStorage.run(scope, () => h.list!(req, signal));
        return { resources: Array.isArray(entries) ? entries : [] };
      }
      if (this.resources.size === 0) {
        throw new PluginError("not_found", "no resource schemes registered");
      }
      const all: ResourceEntry[] = [];
      for (const [scheme, h] of this.resources) {
        if (!h.list) continue;
        const entries = await this.scopeStorage.run(scope, () => h.list!({ ...req, scheme }, signal));
        if (Array.isArray(entries)) all.push(...entries);
      }
      return { resources: all };
    }

    const uri = typeof env.body.uri === "string" ? env.body.uri : "";
    const sep = uri.indexOf("://");
    if (sep <= 0) {
      throw new PluginError("invalid_argument", "resource URI must include scheme://");
    }
    const scheme = uri.slice(0, sep);
    const h = this.resources.get(scheme);
    if (!h) throw new PluginError("not_found", "resource scheme not registered");
    if (!h.read) throw new PluginError("unsupported", "resource.read handler not registered");
    const res = await this.scopeStorage.run(scope, () => h.read!({ uri, sessionId }, signal));
    return { ...res, uri: res.uri || uri };
  }

  private async execServiceCall(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const service = typeof env.body.service === "string" ? env.body.service : "";
    const method = typeof env.body.method === "string" ? env.body.method : "";
    if (!service || !method) {
      throw new PluginError("invalid_argument", "service.call requires service and method");
    }
    const fn = this.services.get(service);
    if (!fn) {
      throw new PluginError("not_found", "service handler not registered");
    }
    const req: ServiceCallRequest = {
      service,
      method,
      sessionId: typeof env.body.sessionId === "string" ? env.body.sessionId : undefined,
      payload: env.body.payload ?? {},
    };
    const out = await this.scopeStorage.run(
      { requestId: env.id, sessionId: req.sessionId, signal, deadlineMs },
      () => fn(req, signal),
    );
    if (isPlainObject(out) && "data" in out && Object.keys(out).length === 1) {
      return { data: out.data ?? {} };
    }
    return { data: out ?? {} };
  }

  private async execUIMount(
    peer: PeerSession,
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const req = parseUIMountRequest(env.body);
    const fn = this.uiMountHandler;
    if (!fn) {
      throw new PluginError("unsupported", "ui.mount handler not registered");
    }
    return await peer.serializeUISurface(
      req.surfaceId,
      async () => {
        if (!peer.acceptUIMount(req.surfaceId, req.mountSeq)) {
          return {};
        }
        try {
          await this.scopeStorage.run(
            {
              requestId: env.id,
              sessionId: req.sessionId,
              surfaceId: req.surfaceId,
              slotId: req.slotId,
              mountSeq: req.mountSeq,
              signal,
              deadlineMs,
            },
            () => fn(req, signal),
          );
        } catch (err) {
          peer.rollbackUIMount(req.surfaceId, req.mountSeq);
          throw err;
        }
        return {};
      },
      signal,
    );
  }

  private async execUIUnmount(
    peer: PeerSession,
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const body = parseUIUnmountBody(env.body);
    const fn = this.uiUnmountHandler;
    if (!fn) {
      throw new PluginError("unsupported", "ui.unmount handler not registered");
    }
    return await peer.serializeUISurface(
      body.surfaceId,
      async () => {
        if (!peer.acceptUIUnmount(body.surfaceId, body.mountSeq)) {
          return {};
        }
        await this.scopeStorage.run(
          { requestId: env.id, surfaceId: body.surfaceId, signal, deadlineMs },
          () => fn(body, signal),
        );
        return {};
      },
      signal,
    );
  }

  private async execUIRPC(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const surfaceId = typeof env.body.surfaceId === "string" ? env.body.surfaceId : "";
    const method = typeof env.body.method === "string" ? env.body.method : "";
    if (!surfaceId || !method) {
      throw new PluginError("invalid_argument", "invalid ui.rpc request");
    }
    const req: UIRPCRequest = {
      surfaceId,
      method,
      sessionId: typeof env.body.sessionId === "string" ? env.body.sessionId : undefined,
      args: env.body.args,
    };
    const scope: CallScope = {
      requestId: env.id,
      sessionId: req.sessionId,
      surfaceId: req.surfaceId,
      signal,
      deadlineMs,
    };
    const methodFn = this.uiRpcMethods.get(method);
    if (methodFn) {
      const result = await this.scopeStorage.run(scope, () => methodFn(req.args, req, signal));
      const resp: UIRPCResponse = { result: result ?? {} };
      return resp as unknown as Record<string, unknown>;
    }
    if (!this.uiRpcCatchAll) {
      throw new PluginError("unsupported", "ui.rpc handler not registered");
    }
    const out = await this.scopeStorage.run(scope, () => this.uiRpcCatchAll!(req, signal));
    if (isPlainObject(out) && "result" in out && Object.keys(out).length === 1) {
      return { result: out.result ?? {} };
    }
    return { result: out ?? {} };
  }

  private async execUIAction(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const surfaceId =
      typeof env.body.surfaceId === "string"
        ? env.body.surfaceId
        : typeof env.body.documentId === "string"
          ? env.body.documentId
          : "";
    const actionId = typeof env.body.actionId === "string" ? env.body.actionId : "";
    if (!surfaceId || !actionId) {
      throw new PluginError("invalid_argument", "invalid ui.action request");
    }
    if (!this.uiActionHandler) {
      throw new PluginError("unsupported", "ui.action handler not registered");
    }
    const req: UIActionRequest = {
      surfaceId,
      slotId:
        typeof env.body.slotId === "string"
          ? env.body.slotId
          : typeof env.body.slot === "string"
            ? env.body.slot
            : undefined,
      actionId,
      sessionId: typeof env.body.sessionId === "string" ? env.body.sessionId : undefined,
      payload: "payload" in env.body ? env.body.payload : env.body,
    };
    await this.scopeStorage.run(
      { requestId: env.id, sessionId: req.sessionId, surfaceId: req.surfaceId, slotId: req.slotId, signal, deadlineMs },
      () => this.uiActionHandler!(req, signal),
    );
    return {};
  }

  private async execHookEventRequest(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const ev = parseHookEvent(env.body);
    const fn = this.hooks.get(ev.name);
    if (!fn) {
      throw new PluginError("not_found", "hook handler not registered");
    }
    await this.scopeStorage.run({ requestId: env.id, sessionId: ev.sessionId, signal, deadlineMs }, () => fn(ev));
    return {};
  }

  private async execEngineModels(
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    if (this.engines.size === 0) {
      throw new PluginError("unsupported", "no engine handlers registered");
    }
    const engineId = typeof env.body.engineId === "string" ? env.body.engineId : undefined;
    const scope: CallScope = { requestId: env.id, signal, deadlineMs };

    const normalizeModels = (raw: EngineModel[] | EngineModelsResponse, fallbackEngineId: string): EngineModel[] => {
      const list: EngineModel[] = Array.isArray(raw)
        ? raw
        : isPlainObject(raw) && Array.isArray(raw.models)
          ? (raw.models as EngineModel[])
          : [];
      return list.map((m) => ({
        ...m,
        engineId: m.engineId || fallbackEngineId,
        name: m.name || m.modelId,
        ...(Array.isArray(m.thinkingOptions)
          ? {
              thinkingOptions: m.thinkingOptions.map((o) => ({
                ...o,
                label: o.label || o.id,
              })),
            }
          : {}),
      }));
    };

    const normalizeCommands = (
      raw: EngineModel[] | EngineModelsResponse,
      fallbackEngineId: string,
    ): EngineSlashCommand[] | undefined => {
      if (Array.isArray(raw) || !isPlainObject(raw) || !Array.isArray(raw.commands)) {
        return undefined;
      }
      const list: EngineSlashCommand[] = [];
      for (const item of raw.commands) {
        if (list.length >= MAX_ENGINE_SLASH_COMMANDS) break;
        if (!isPlainObject(item)) continue;
        const name = typeof item.name === "string" ? item.name.trim() : "";
        if (!isValidEngineSlashCommandName(name)) continue;
        const rawEngineId = typeof item.engineId === "string" ? item.engineId.trim() : "";
        const resolvedEngineId = isValidTagName(rawEngineId)
          ? rawEngineId
          : isValidTagName(fallbackEngineId)
            ? fallbackEngineId
            : "";
        const cmd: EngineSlashCommand = resolvedEngineId ? { engineId: resolvedEngineId, name } : { name };
        if (typeof item.description === "string") {
          const desc = sanitizeDisplayText(item.description, 256);
          if (desc.length > 0) {
            cmd.description = desc;
          }
        }
        if (typeof item.argumentHint === "string") {
          const hint = sanitizeDisplayText(item.argumentHint, 128);
          if (hint.length > 0) {
            cmd.argumentHint = hint;
          }
        }
        list.push(cmd);
      }
      return list;
    };

    if (engineId) {
      const handler = this.engines.get(engineId);
      if (!handler) {
        throw new PluginError("not_found", `engine ${engineId} not registered`);
      }
      const req: EngineModelsRequest = { engineId };
      const out = await this.scopeStorage.run(scope, () => handler.listModels(req, signal));
      const cmds = normalizeCommands(out, engineId);
      const resp: EngineModelsResponse =
        cmds !== undefined
          ? { models: normalizeModels(out, engineId), commands: cmds }
          : { models: normalizeModels(out, engineId) };
      return resp as unknown as Record<string, unknown>;
    }

    const all: EngineModel[] = [];
    const allCommands: EngineSlashCommand[] = [];
    let hasCommands = false;
    for (const [id, handler] of this.engines) {
      const out = await this.scopeStorage.run(scope, () => handler.listModels({ engineId: id }, signal));
      all.push(...normalizeModels(out, id));
      const cmds = normalizeCommands(out, id);
      if (cmds !== undefined) {
        hasCommands = true;
        const remaining = MAX_ENGINE_SLASH_COMMANDS - allCommands.length;
        if (remaining > 0) {
          allCommands.push(...cmds.slice(0, remaining));
        }
      }
    }
    const resp: EngineModelsResponse = hasCommands
      ? { models: all, commands: allCommands }
      : { models: all };
    return resp as unknown as Record<string, unknown>;
  }

  private async execEngineTurnStart(
    peer: PeerSession,
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const raw = env.body;
    const turnId = typeof raw.turnId === "string" ? raw.turnId : "";
    const sessionId = typeof raw.sessionId === "string" ? raw.sessionId : "";
    const engineId = typeof raw.engineId === "string" ? raw.engineId : "";
    if (
      !turnId ||
      !sessionId ||
      !engineId ||
      (raw.modelId !== undefined && typeof raw.modelId !== "string") ||
      (raw.text !== undefined && typeof raw.text !== "string") ||
      (raw.action !== undefined && typeof raw.action !== "string") ||
      (raw.resetSession !== undefined && typeof raw.resetSession !== "boolean")
    ) {
      throw new PluginError("invalid_argument", "invalid engine.turn_start request");
    }
    const rawAction = typeof raw.action === "string" ? raw.action : "";
    if (!isValidEngineTurnAction(rawAction)) {
      throw new PluginError("invalid_argument", `invalid engine.turn_start action: ${rawAction}`);
    }
    const modelId = typeof raw.modelId === "string" ? raw.modelId : "";
    const text = typeof raw.text === "string" ? raw.text : "";
    const handler = this.engines.get(engineId);
    if (!handler) {
      throw new PluginError("not_found", `engine ${engineId} not registered`);
    }

    const req: EngineTurnRequest = {
      turnId,
      sessionId,
      engineId,
      modelId,
      text,
      displayText: typeof raw.displayText === "string" ? raw.displayText : undefined,
      cwd: typeof raw.cwd === "string" ? raw.cwd : undefined,
      permissionMode: typeof raw.permissionMode === "string" ? raw.permissionMode : undefined,
      readOnly: typeof raw.readOnly === "boolean" ? raw.readOnly : undefined,
      thinkingEffort: typeof raw.thinkingEffort === "string" ? raw.thinkingEffort : undefined,
      continue: typeof raw.continue === "boolean" ? raw.continue : undefined,
      attachments: Array.isArray(raw.attachments) ? (raw.attachments as MediaRef[]) : undefined,
      systemPromptAppend:
        typeof raw.systemPromptAppend === "string" ? raw.systemPromptAppend : undefined,
      briefing: typeof raw.briefing === "string" ? raw.briefing : undefined,
      mcpServers: Array.isArray(raw.mcpServers)
        ? (raw.mcpServers as EngineMCPServer[])
        : undefined,
      action: rawAction === "" ? undefined : rawAction,
      resetSession: typeof raw.resetSession === "boolean" ? raw.resetSession : undefined,
    };

    const turnController = new AbortController();
    const onReqAbort = () => {
      if (!turnController.signal.aborted) {
        turnController.abort(signal.reason ?? new PluginError("cancelled", "turn cancelled"));
      }
    };
    if (signal.aborted) {
      onReqAbort();
    } else {
      signal.addEventListener("abort", onReqAbort, { once: true });
    }

    peer.registerActiveTurn(turnId, engineId, sessionId, turnController);
    const scope: CallScope = {
      requestId: env.id,
      callId: turnId,
      sessionId,
      signal: turnController.signal,
      deadlineMs,
    };
    const runCtx = this.createEngineTurnRun(peer, req, turnController.signal);
    try {
      let result: EngineTurnResult;
      try {
        result = await this.scopeStorage.run(scope, () => handler.runTurn(req, runCtx));
      } catch (err) {
        if (err instanceof PluginError) {
          throw err;
        }
        if (turnController.signal.aborted) {
          throw abortReasonToPluginError(turnController.signal);
        }
        throw err;
      }
      if (!isPlainObject(result) || typeof result.stopReason !== "string" || !isValidEngineStopReason(result.stopReason)) {
        throw new PluginError("invalid_result", "engine turn result must be an object with valid stopReason");
      }
      return result as unknown as Record<string, unknown>;
    } finally {
      signal.removeEventListener("abort", onReqAbort);
      peer.unregisterActiveTurn(turnId);
    }
  }

  private async execEngineTurnSteer(
    peer: PeerSession,
    env: RequestEnvelope,
    signal: AbortSignal,
    deadlineMs: number,
  ): Promise<Record<string, unknown>> {
    const raw = env.body;
    const turnId = typeof raw.turnId === "string" ? raw.turnId : "";
    const sessionId = typeof raw.sessionId === "string" ? raw.sessionId : "";
    const engineId = typeof raw.engineId === "string" && raw.engineId ? raw.engineId : undefined;
    if (!turnId || !sessionId || typeof raw.text !== "string") {
      throw new PluginError("invalid_argument", "invalid engine.turn_steer request");
    }

    const resolvedEngineId =
      engineId ??
      peer.getActiveTurnEngineId(turnId) ??
      (this.engines.size === 1 ? this.engines.keys().next().value : undefined);
    const handler = resolvedEngineId ? this.engines.get(resolvedEngineId) : undefined;
    if (!handler) {
      throw new PluginError("not_found", "engine handler not found for turn steer");
    }
    if (!handler.steerTurn) {
      const fallback: EngineTurnSteerResponse = {
        accepted: false,
        message: "engine does not support steering",
      };
      return fallback as unknown as Record<string, unknown>;
    }

    const req: EngineTurnSteerRequest = {
      turnId,
      sessionId,
      engineId: resolvedEngineId,
      text: raw.text,
    };
    const scope: CallScope = {
      requestId: env.id,
      callId: turnId,
      sessionId,
      signal,
      deadlineMs,
    };
    const res = await this.scopeStorage.run(scope, () => handler.steerTurn!(req, signal));
    const normalized: EngineTurnSteerResponse = {
      accepted: Boolean(res?.accepted),
      message: typeof res?.message === "string" ? res.message : undefined,
    };
    return normalized as unknown as Record<string, unknown>;
  }

  async dispatchEngineTurnCancel(body: EngineTurnCancelBody, engineId?: string): Promise<void> {
    if (engineId) {
      const handler = this.engines.get(engineId);
      if (handler?.cancelTurn) {
        await this.scopeStorage.run({ callId: body.turnId, sessionId: body.sessionId }, () =>
          handler.cancelTurn!(body),
        );
      }
      return;
    }
    for (const handler of this.engines.values()) {
      if (!handler.cancelTurn) continue;
      await this.scopeStorage.run({ callId: body.turnId, sessionId: body.sessionId }, () =>
        handler.cancelTurn!(body),
      );
    }
  }

  dispatchProcessStdioEvent(body: Record<string, unknown>): void {
    const procId = typeof body.procId === "string" ? body.procId : "";
    const kind = body.kind;
    if (!procId || (kind !== "stdout" && kind !== "stderr" && kind !== "exit" && kind !== "error")) {
      return;
    }
    const ev: ProcessStdioEvent = {
      procId,
      kind,
      dataBase64: typeof body.dataBase64 === "string" ? body.dataBase64 : undefined,
      text: typeof body.text === "string" ? body.text : undefined,
      exitCode: typeof body.exitCode === "number" ? body.exitCode : undefined,
      signal: typeof body.signal === "string" ? body.signal : undefined,
      message: typeof body.message === "string" ? body.message : undefined,
    };
    const perProc = this.processStdioListeners.get(procId);
    const snapshot: ProcessStdioEventHandler[] = [];
    if (perProc) {
      for (const fn of perProc) snapshot.push(fn);
    }
    for (const fn of this.processStdioAnyListeners) {
      snapshot.push(fn);
    }
    for (const fn of snapshot) {
      try {
        const ret = fn(ev);
        if (ret && typeof (ret as Promise<void>).catch === "function") {
          (ret as Promise<void>).catch(() => {});
        }
      } catch {
        // 单个监听器异常不阻断其他订阅者与协议循环。
      }
    }
  }

  private requirePeer(): PeerSession {
    if (!this.activePeer) {
      throw new PluginError("process_exited", "host transport is not initialized");
    }
    return this.activePeer;
  }

  private async callCapability(
    capability: Capability,
    action: string,
    payload: Record<string, unknown> = {},
    opts?: { callId?: string; sessionId?: string; signal?: AbortSignal; timeoutMs?: number },
  ): Promise<CapabilityResult> {
    if (!isValidCapability(capability)) {
      throw new PluginError("invalid_argument", `unknown capability: ${capability}`);
    }
    const scope = this.currentScope();
    const callId = opts?.callId ?? scope?.callId;
    const sessionId = opts?.sessionId ?? scope?.sessionId;
    const req: CapabilityRequest = {
      capability,
      action: action || undefined,
      callId: callId || undefined,
      sessionId: sessionId || undefined,
      payload,
    };
    const encodedSize = Buffer.byteLength(JSON.stringify(req.payload), "utf8");
    if (encodedSize > MAX_PAYLOAD_BYTES) {
      throw new PluginError("invalid_argument", "capability payload exceeds 256 KiB limit");
    }
    const defaultTimeoutMs =
      capability === "human.request" ? DEFAULT_HUMAN_REQUEST_BUDGET_MS : undefined;
    const resp = await this.requirePeer().sendRequest(
      "capability.request",
      req as unknown as Record<string, unknown>,
      { signal: opts?.signal, timeoutMs: opts?.timeoutMs ?? defaultTimeoutMs },
    );
    if (!("data" in resp)) {
      throw new PluginError("protocol_error", "capability response missing data field");
    }
    return { data: resp.data };
  }

  private createSettingsClient(fixed?: { callId?: string; sessionId?: string; signal?: AbortSignal }): SettingsClient {
    return {
      getEntry: async <T = unknown>(key: string): Promise<KeyValueEntry<T>> => {
        const res = await this.callCapability("settings.read", "get", { key }, fixed);
        const obj = isPlainObject(res.data) ? res.data : {};
        return obj.found ? { found: true, value: obj.value as T } : { found: false };
      },
      get: async <T = unknown>(key: string): Promise<T | undefined> => {
        const res = await this.callCapability("settings.read", "get", { key }, fixed);
        const obj = isPlainObject(res.data) ? res.data : {};
        return obj.found ? (obj.value as T) : undefined;
      },
      set: async (key: string, value: unknown): Promise<void> => {
        await this.callCapability("settings.write", "set", { key, value }, fixed);
      },
    };
  }

  private createStoreClient(fixed?: { callId?: string; sessionId?: string; signal?: AbortSignal }): StoreClient {
    return {
      getEntry: async <T = unknown>(key: string): Promise<KeyValueEntry<T>> => {
        const res = await this.callCapability("store.read", "get", { key }, fixed);
        const obj = isPlainObject(res.data) ? res.data : {};
        return obj.found ? { found: true, value: obj.value as T } : { found: false };
      },
      get: async <T = unknown>(key: string): Promise<T | undefined> => {
        const res = await this.callCapability("store.read", "get", { key }, fixed);
        const obj = isPlainObject(res.data) ? res.data : {};
        return obj.found ? (obj.value as T) : undefined;
      },
      set: async (key: string, value: unknown): Promise<void> => {
        await this.callCapability("store.write", "set", { key, value }, fixed);
      },
      delete: async (key: string): Promise<boolean> => {
        const res = await this.callCapability("store.write", "delete", { key }, fixed);
        return isPlainObject(res.data) ? Boolean(res.data.deleted) : false;
      },
    };
  }

  private createSessionStoreClient(
    fixed?: { callId?: string; sessionId?: string; signal?: AbortSignal },
  ): SessionStoreClient {
    const resolveOpts = (sessionId?: string) => ({
      callId: fixed?.callId,
      sessionId: sessionId ?? fixed?.sessionId,
      signal: fixed?.signal,
    });
    return {
      getEntry: async <T = unknown>(key: string, sessionId?: string): Promise<KeyValueEntry<T>> => {
        const res = await this.callCapability("session_store.read", "get", { key }, resolveOpts(sessionId));
        const obj = isPlainObject(res.data) ? res.data : {};
        return obj.found ? { found: true, value: obj.value as T } : { found: false };
      },
      get: async <T = unknown>(key: string, sessionId?: string): Promise<T | undefined> => {
        const res = await this.callCapability("session_store.read", "get", { key }, resolveOpts(sessionId));
        const obj = isPlainObject(res.data) ? res.data : {};
        return obj.found ? (obj.value as T) : undefined;
      },
      set: async (key: string, value: unknown, sessionId?: string): Promise<void> => {
        await this.callCapability("session_store.write", "set", { key, value }, resolveOpts(sessionId));
      },
      delete: async (key: string, sessionId?: string): Promise<boolean> => {
        const res = await this.callCapability("session_store.write", "delete", { key }, resolveOpts(sessionId));
        return isPlainObject(res.data) ? Boolean(res.data.deleted) : false;
      },
      forSession: (sessionId: string): SessionStoreClient =>
        this.createSessionStoreClient({ callId: fixed?.callId, sessionId, signal: fixed?.signal }),
    };
  }

  private createSecretsClient(fixed?: { callId?: string; sessionId?: string; signal?: AbortSignal }): SecretsClient {
    return {
      seal: async (plaintext: string): Promise<string> => {
        const res = await this.callCapability("secrets.seal", "seal", { plaintext }, fixed);
        const obj = isPlainObject(res.data) ? res.data : {};
        if (typeof obj.sealed !== "string") {
          throw new PluginError("protocol_error", "secrets.seal response missing sealed field");
        }
        return obj.sealed;
      },
      unseal: async (sealed: string): Promise<string> => {
        const res = await this.callCapability("secrets.unseal", "unseal", { sealed }, fixed);
        const obj = isPlainObject(res.data) ? res.data : {};
        if (typeof obj.plaintext !== "string") {
          throw new PluginError("protocol_error", "secrets.unseal response missing plaintext field");
        }
        return obj.plaintext;
      },
    };
  }

  private createWorkspaceClient(
    fixed?: { callId?: string; sessionId?: string; signal?: AbortSignal },
  ): WorkspaceClient {
    return {
      read: async (path: string): Promise<FileReadResult> => {
        const res = await this.callCapability("workspace.read", "read", { path }, fixed);
        return res.data as FileReadResult;
      },
      fileReadLock: async (path: string): Promise<FileReadResult> => {
        const res = await this.callCapability("workspace.file_read_lock", "read_lock", { path }, fixed);
        return res.data as FileReadResult;
      },
      fileCommit: async (req: FileCommitRequest): Promise<FileCommitResult> => {
        const res = await this.callCapability(
          "workspace.file_commit",
          "commit",
          req as unknown as Record<string, unknown>,
          fixed,
        );
        return res.data as FileCommitResult;
      },
      scratchWrite: async (name: string, content: string): Promise<string> => {
        const res = await this.callCapability("scratch.write", "write", { name, content }, fixed);
        const obj = isPlainObject(res.data) ? res.data : {};
        return typeof obj.uri === "string" ? obj.uri : "";
      },
      artifactSpill: async (name: string, content: string, mimeType = "text/plain"): Promise<string> => {
        const res = await this.callCapability("artifact.spill", "spill", { name, content, mimeType }, fixed);
        const obj = isPlainObject(res.data) ? res.data : {};
        return typeof obj.uri === "string" ? obj.uri : "";
      },
      git: async (req: GitRequest): Promise<GitResult> => {
        const res = await this.callCapability(
          "workspace.git",
          "git",
          req as unknown as Record<string, unknown>,
          fixed,
        );
        if (!isPlainObject(res.data)) {
          throw new PluginError("protocol_error", "workspace.git response must be a JSON object");
        }
        return res.data as unknown as GitResult;
      },
    };
  }

  private createSessionsClient(fixed?: { callId?: string; sessionId?: string; signal?: AbortSignal }): SessionsClient {
    return {
      list: async (): Promise<SessionSummary[]> => {
        const res = await this.callCapability("sessions.read", "list", {}, fixed);
        const obj = isPlainObject(res.data) ? res.data : {};
        return Array.isArray(obj.sessions) ? (obj.sessions as SessionSummary[]) : [];
      },
      get: async (sessionId: string): Promise<SessionSummary> => {
        const res = await this.callCapability("sessions.read", "get", { sessionId }, fixed);
        const obj = isPlainObject(res.data) ? res.data : {};
        return obj.session as SessionSummary;
      },
      send: async (req: SessionSendRequest): Promise<SessionSendResult> => {
        const res = await this.callCapability(
          "sessions.write",
          "send",
          req as unknown as Record<string, unknown>,
          fixed,
        );
        return res.data as SessionSendResult;
      },
      spawnSubsession: async (req: SpawnSubsessionRequest): Promise<string> => {
        const res = await this.callCapability(
          "sessions.subsession",
          "spawn",
          req as unknown as Record<string, unknown>,
          fixed,
        );
        const obj = isPlainObject(res.data) ? res.data : {};
        return typeof obj.sessionId === "string" ? obj.sessionId : "";
      },
    };
  }

  private createModelClient(fixed?: { callId?: string; sessionId?: string; signal?: AbortSignal }): ModelClient {
    return {
      complete: async (req: ModelCompleteRequest): Promise<ModelCompleteResult> => {
        const res = await this.callCapability(
          "model.complete",
          "complete",
          req as unknown as Record<string, unknown>,
          fixed,
        );
        return res.data as ModelCompleteResult;
      },
      generateImage: async (req: ImageGenRequest): Promise<ImageGenResult> => {
        const res = await this.callCapability(
          "model.image",
          "generate",
          req as unknown as Record<string, unknown>,
          fixed,
        );
        return res.data as ImageGenResult;
      },
      scanUsage: async (req: UsageScanRequest = {}): Promise<UsageScanResult> => {
        const res = await this.callCapability(
          "usage.scan",
          "scan",
          req as unknown as Record<string, unknown>,
          fixed,
        );
        return res.data as UsageScanResult;
      },
    };
  }

  private createMediaClient(fixed?: { callId?: string; sessionId?: string; signal?: AbortSignal }): MediaClient {
    return {
      save: async (req: MediaSaveRequest): Promise<MediaObject> => {
        const res = await this.callCapability(
          "media.rw",
          "save",
          req as unknown as Record<string, unknown>,
          fixed,
        );
        return res.data as MediaObject;
      },
      read: async (uri: string): Promise<MediaObject> => {
        const MAX_MEDIA_BYTES = 16 * 1024 * 1024;
        const firstRes = await this.callCapability(
          "media.rw",
          "read",
          { uri, offset: 0, maxBytes: MAX_STDIO_CHUNK_BYTES },
          fixed,
        );
        const first = (firstRes.data ?? {}) as MediaObject & {
          mime?: string;
          eof?: boolean;
          nextOffset?: number;
        };
        const declaredSize =
          typeof first.size === "number" && Number.isFinite(first.size) ? first.size : 0;
        if (declaredSize > MAX_MEDIA_BYTES) {
          throw new PluginError("invalid_result", "media object exceeds 16 MiB limit");
        }
        if (first.eof !== false || typeof first.nextOffset !== "number") {
          const b64 = typeof first.dataBase64 === "string" ? first.dataBase64 : "";
          const rawBuf = b64 ? Buffer.from(b64, "base64") : Buffer.alloc(0);
          if (rawBuf.byteLength > MAX_MEDIA_BYTES) {
            throw new PluginError("invalid_result", "media object exceeds 16 MiB limit");
          }
          return {
            uri: typeof first.uri === "string" && first.uri ? first.uri : uri,
            mimeType: first.mimeType ?? first.mime,
            dataBase64: b64,
            size: declaredSize || rawBuf.byteLength,
          };
        }
        const chunks: Buffer[] = [];
        let totalBytes = 0;
        const pushChunk = (b64: unknown): void => {
          if (typeof b64 !== "string" || b64.length === 0) return;
          const buf = Buffer.from(b64, "base64");
          totalBytes += buf.byteLength;
          if (totalBytes > MAX_MEDIA_BYTES) {
            throw new PluginError("invalid_result", "media object exceeds 16 MiB limit");
          }
          chunks.push(buf);
        };
        pushChunk(first.dataBase64);
        let offset = first.nextOffset;
        if (offset <= 0) {
          throw new PluginError("invalid_result", "media.read returned non-advancing nextOffset before EOF");
        }
        let guard = 0;
        let reachedEof = false;
        while (guard < 256) {
          guard += 1;
          const nextRes = await this.callCapability(
            "media.rw",
            "read",
            { uri, offset, maxBytes: MAX_STDIO_CHUNK_BYTES },
            fixed,
          );
          const part = (nextRes.data ?? {}) as MediaObject & {
            eof?: boolean;
            nextOffset?: number;
          };
          pushChunk(part.dataBase64);
          if (part.eof !== false) {
            reachedEof = true;
            break;
          }
          if (
            typeof part.nextOffset !== "number" ||
            !Number.isFinite(part.nextOffset) ||
            part.nextOffset <= offset
          ) {
            throw new PluginError("invalid_result", "media.read chunk stream stalled before EOF");
          }
          offset = part.nextOffset;
        }
        if (!reachedEof) {
          throw new PluginError("invalid_result", "media.read exceeded maximum chunk count before EOF");
        }
        const combined = Buffer.concat(chunks);
        return {
          uri: typeof first.uri === "string" && first.uri ? first.uri : uri,
          mimeType: first.mimeType ?? first.mime,
          dataBase64: combined.toString("base64"),
          size: declaredSize || combined.byteLength,
        };
      },
    };
  }

  private createProcessStdioClient(
    fixed?: { callId?: string; sessionId?: string; signal?: AbortSignal },
  ): ProcessStdioClient {
    const resolveCallOpts = (opts?: ProcessStdioCallOptions) => ({
      callId: fixed?.callId,
      sessionId: fixed?.sessionId,
      signal: opts?.signal ?? fixed?.signal,
      timeoutMs: opts?.timeoutMs,
    });

    const write = (async (
      procIdOrReq: string | ProcessStdioWriteRequest,
      dataOrOpts?: string | Uint8Array | ProcessStdioCallOptions,
      maybeOpts?: ProcessStdioCallOptions,
    ): Promise<ProcessStdioWriteResponse> => {
      let procId: string;
      let buf: Buffer;
      let callOpts: ProcessStdioCallOptions | undefined;

      if (typeof procIdOrReq === "string") {
        procId = procIdOrReq;
        if (typeof dataOrOpts === "string") {
          buf = Buffer.from(dataOrOpts, "utf8");
        } else if (dataOrOpts instanceof Uint8Array) {
          buf = Buffer.from(dataOrOpts.buffer, dataOrOpts.byteOffset, dataOrOpts.byteLength);
        } else {
          throw new PluginError("invalid_argument", "process.stdio write requires string or Uint8Array data");
        }
        callOpts = maybeOpts;
      } else if (isPlainObject(procIdOrReq)) {
        procId = typeof procIdOrReq.procId === "string" ? procIdOrReq.procId : "";
        if (typeof procIdOrReq.dataBase64 !== "string") {
          throw new PluginError("invalid_argument", "process.stdio write requires dataBase64");
        }
        buf = Buffer.from(procIdOrReq.dataBase64, "base64");
        callOpts = isPlainObject(dataOrOpts) ? (dataOrOpts as ProcessStdioCallOptions) : undefined;
      } else {
        throw new PluginError("invalid_argument", "invalid process.stdio write arguments");
      }

      if (!procId) {
        throw new PluginError("invalid_argument", "process.stdio write requires procId");
      }

      const opts = resolveCallOpts(callOpts);
      if (buf.byteLength === 0) {
        const res = await this.callCapability("process.stdio", "write", { procId, dataBase64: "" }, opts);
        const obj = isPlainObject(res.data) ? res.data : {};
        return { bytesWritten: typeof obj.bytesWritten === "number" ? obj.bytesWritten : 0 };
      }

      let totalBytes = 0;
      for (let offset = 0; offset < buf.byteLength; offset += MAX_STDIO_CHUNK_BYTES) {
        const chunk = buf.subarray(offset, Math.min(offset + MAX_STDIO_CHUNK_BYTES, buf.byteLength));
        const res = await this.callCapability(
          "process.stdio",
          "write",
          { procId, dataBase64: chunk.toString("base64") },
          opts,
        );
        const obj = isPlainObject(res.data) ? res.data : {};
        totalBytes += typeof obj.bytesWritten === "number" ? obj.bytesWritten : chunk.byteLength;
      }
      return { bytesWritten: totalBytes };
    }) as ProcessStdioClient["write"];

    return {
      resolve: async (
        req: ProcessStdioResolveRequest,
        opts?: ProcessStdioCallOptions,
      ): Promise<ProcessStdioResolveResponse> => {
        if (!req || typeof req.binary !== "string" || !req.binary) {
          throw new PluginError("invalid_argument", "process.stdio resolve requires binary");
        }
        const res = await this.callCapability(
          "process.stdio",
          "resolve",
          req as unknown as Record<string, unknown>,
          resolveCallOpts(opts),
        );
        return res.data as ProcessStdioResolveResponse;
      },
      spawn: async (
        req: ProcessStdioSpawnRequest,
        opts?: ProcessStdioCallOptions,
      ): Promise<ProcessStdioSpawnResponse> => {
        if (!req || typeof req.binary !== "string" || !req.binary) {
          throw new PluginError("invalid_argument", "process.stdio spawn requires binary");
        }
        const res = await this.callCapability(
          "process.stdio",
          "spawn",
          req as unknown as Record<string, unknown>,
          resolveCallOpts(opts),
        );
        return res.data as ProcessStdioSpawnResponse;
      },
      write,
      closeStdin: async (
        procIdOrReq: string | ProcessStdioCloseStdinRequest,
        opts?: ProcessStdioCallOptions,
      ): Promise<ProcessStdioCloseStdinResponse> => {
        const procId =
          typeof procIdOrReq === "string"
            ? procIdOrReq
            : isPlainObject(procIdOrReq) && typeof procIdOrReq.procId === "string"
              ? procIdOrReq.procId
              : "";
        if (!procId) {
          throw new PluginError("invalid_argument", "process.stdio close_stdin requires procId");
        }
        const res = await this.callCapability("process.stdio", "close_stdin", { procId }, resolveCallOpts(opts));
        return res.data as ProcessStdioCloseStdinResponse;
      },
      kill: async (
        procIdOrReq: string | ProcessStdioKillRequest,
        forceOrOpts?: boolean | ProcessStdioCallOptions,
        maybeOpts?: ProcessStdioCallOptions,
      ): Promise<ProcessStdioKillResponse> => {
        let req: ProcessStdioKillRequest;
        let callOpts: ProcessStdioCallOptions | undefined;
        if (typeof procIdOrReq === "string") {
          if (typeof forceOrOpts === "boolean") {
            req = { procId: procIdOrReq, force: forceOrOpts };
            callOpts = maybeOpts;
          } else {
            req = { procId: procIdOrReq };
            callOpts = forceOrOpts;
          }
        } else if (isPlainObject(procIdOrReq)) {
          const procId = typeof procIdOrReq.procId === "string" ? procIdOrReq.procId : "";
          const force = typeof procIdOrReq.force === "boolean" ? procIdOrReq.force : undefined;
          req = force !== undefined ? { procId, force } : { procId };
          callOpts = isPlainObject(forceOrOpts) ? (forceOrOpts as ProcessStdioCallOptions) : maybeOpts;
        } else {
          throw new PluginError("invalid_argument", "invalid process.stdio kill arguments");
        }
        if (!req.procId || typeof req.procId !== "string") {
          throw new PluginError("invalid_argument", "process.stdio kill requires procId");
        }
        const res = await this.callCapability(
          "process.stdio",
          "kill",
          req as unknown as Record<string, unknown>,
          {
            callId: fixed?.callId,
            sessionId: fixed?.sessionId,
            // 取消收尾常在 turn signal 已 abort 的 finally 中调用 kill，默认改用会话级 signal 避免误拒。
            signal: callOpts?.signal ?? this.activePeer?.sessionSignal,
            timeoutMs: callOpts?.timeoutMs,
          },
        );
        return res.data as ProcessStdioKillResponse;
      },
      onEvent: (procId: string, fn: ProcessStdioEventHandler): (() => void) => {
        if (!procId || typeof fn !== "function") {
          throw new PluginError("invalid_argument", "process.stdio onEvent requires procId and callback");
        }
        let bucket = this.processStdioListeners.get(procId);
        if (!bucket) {
          bucket = new Set<ProcessStdioEventHandler>();
          this.processStdioListeners.set(procId, bucket);
        }
        bucket.add(fn);
        return () => {
          const cur = this.processStdioListeners.get(procId);
          if (!cur) return;
          cur.delete(fn);
          if (cur.size === 0) {
            this.processStdioListeners.delete(procId);
          }
        };
      },
      onAnyEvent: (fn: ProcessStdioEventHandler): (() => void) => {
        if (typeof fn !== "function") {
          throw new PluginError("invalid_argument", "process.stdio onAnyEvent requires callback");
        }
        this.processStdioAnyListeners.add(fn);
        return () => {
          this.processStdioAnyListeners.delete(fn);
        };
      },
    };
  }

  private createEngineTurnRun(peer: PeerSession, req: EngineTurnRequest, signal: AbortSignal): EngineTurnRun {
    const fixed = { callId: req.turnId, sessionId: req.sessionId, signal };
    return {
      turnId: req.turnId,
      sessionId: req.sessionId,
      signal,
      emit: async (event: EngineTurnEmitInput): Promise<void> => {
        if (!event || typeof event.kind !== "string" || !isValidEngineTurnEventKind(event.kind)) {
          throw new PluginError("invalid_argument", "invalid engine.turn_event kind");
        }
        validateEngineTurnEventDiff(event);
        const body: EngineTurnEvent = {
          ...event,
          turnId: event.turnId || req.turnId,
          sessionId: event.sessionId || req.sessionId,
        };
        await peer.sendNotify("engine.turn_event", body as unknown as Record<string, unknown>, false);
      },
      approve: async (
        approveReq: ApproveRequest,
        opts?: { timeoutMs?: number; signal?: AbortSignal },
      ): Promise<ApproveResult> => {
        const res = await this.callCapability(
          "approval.request",
          "request",
          approveReq as unknown as Record<string, unknown>,
          {
            ...fixed,
            signal: opts?.signal ?? fixed.signal,
            timeoutMs: opts?.timeoutMs,
          },
        );
        return res.data as ApproveResult;
      },
      askHuman: async (
        askReq: AskHumanRequest,
        opts?: { timeoutMs?: number; signal?: AbortSignal },
      ): Promise<AskHumanResult> => {
        const res = await this.callCapability(
          "human.request",
          "ask",
          buildAskHumanPayload(askReq),
          {
            ...fixed,
            signal: opts?.signal ?? fixed.signal,
            timeoutMs: opts?.timeoutMs ?? DEFAULT_HUMAN_REQUEST_BUDGET_MS,
          },
        );
        return res.data as AskHumanResult;
      },
      processStdio: this.createProcessStdioClient(fixed),
      sessionStore: this.createSessionStoreClient(fixed),
      settings: this.createSettingsClient(fixed),
      store: this.createStoreClient(fixed),
      secrets: this.createSecretsClient(fixed),
      media: this.createMediaClient(fixed),
    };
  }

  private createToolRunContext(peer: PeerSession, call: ToolCall, signal: AbortSignal): ToolRunContext {
    const fixed = { callId: call.callId, sessionId: call.sessionId, signal };
    return {
      call,
      callId: call.callId,
      tool: call.tool,
      sessionId: call.sessionId ?? "",
      cwd: call.cwd ?? "",
      readOnly: Boolean(call.readOnly),
      permissionMode: call.permissionMode ?? "",
      shell: call.shell ?? "",
      signal,
      progress: async (msgOrProgress) => {
        const body: ToolProgress =
          typeof msgOrProgress === "string"
            ? { callId: call.callId, message: msgOrProgress }
            : { ...msgOrProgress, callId: msgOrProgress.callId || call.callId };
        await peer.sendNotify("tool.progress", body as unknown as Record<string, unknown>, false);
      },
      secrets: this.createSecretsClient(fixed),
      settings: this.createSettingsClient(fixed),
      store: this.createStoreClient(fixed),
      sessionStore: this.createSessionStoreClient(fixed),
      workspace: this.createWorkspaceClient(fixed),
      exec: async (req: ExecRequest): Promise<ExecResult> => {
        const merged: ExecRequest = { ...req, cwd: req.cwd || call.cwd };
        const res = await this.callCapability(
          "process.exec",
          "exec",
          merged as unknown as Record<string, unknown>,
          fixed,
        );
        return res.data as ExecResult;
      },
      approve: async (req: ApproveRequest): Promise<ApproveResult> => {
        const res = await this.callCapability(
          "approval.request",
          "request",
          req as unknown as Record<string, unknown>,
          fixed,
        );
        return res.data as ApproveResult;
      },
      askHuman: async (
        req: AskHumanRequest,
        opts?: { timeoutMs?: number; signal?: AbortSignal },
      ): Promise<AskHumanResult> => {
        const res = await this.callCapability(
          "human.request",
          "ask",
          buildAskHumanPayload(req),
          {
            ...fixed,
            signal: opts?.signal ?? fixed.signal,
            timeoutMs: opts?.timeoutMs ?? DEFAULT_HUMAN_REQUEST_BUDGET_MS,
          },
        );
        return res.data as AskHumanResult;
      },
      fetch: async (req: FetchRequest): Promise<FetchResponse> => {
        const res = await this.callCapability(
          "net.fetch",
          "fetch",
          req as unknown as Record<string, unknown>,
          fixed,
        );
        return wrapFetchResponse(res.data as FetchResult);
      },
      sessions: this.createSessionsClient(fixed),
      peerSessions: createPeerSessionsClient((cap, action, payload) =>
        this.callCapability(cap, action, payload, fixed),
      ),
      model: this.createModelClient(fixed),
      media: this.createMediaClient(fixed),
      service: async (service: string, method: string, payload: unknown = {}): Promise<ServiceCallResponse> => {
        const req: ServiceCallRequest = {
          service,
          method,
          sessionId: call.sessionId,
          payload,
        };
        const resp = await peer.sendRequest("service.call", req as unknown as Record<string, unknown>, { signal });
        return { data: resp.data ?? {} };
      },
    };
  }

  private createPluginContext(): PluginContext {
    const onUIRPC = ((
      methodOrHandler: string | UIRPCHandler,
      handler?: UIRPCMethodHandler<never, unknown>,
    ): void => {
      if (typeof methodOrHandler === "string") {
        if (!methodOrHandler || !handler) {
          throw new PluginError("invalid_argument", "onUIRPC(method, handler) requires method name and handler");
        }
        this.uiRpcMethods.set(methodOrHandler, handler as unknown as UIRPCMethodHandler);
        return;
      }
      this.uiRpcCatchAll = methodOrHandler;
    }) as PluginContext["onUIRPC"];

    return {
      tool: <TInput = Record<string, unknown>>(
        name: string,
        handlerOrDef: ToolHandler<TInput> | ToolRegistration<TInput>,
      ): void => {
        if (!isValidLocalName(name)) {
          throw new PluginError("invalid_argument", `invalid tool local name: ${name}`);
        }
        if (typeof handlerOrDef === "function") {
          this.tools.set(name, handlerOrDef as unknown as ToolHandler);
          return;
        }
        if (!handlerOrDef || typeof handlerOrDef.run !== "function") {
          throw new PluginError("invalid_argument", `tool ${name} requires a run handler`);
        }
        this.tools.set(name, handlerOrDef.run as unknown as ToolHandler);
        if (Array.isArray(handlerOrDef.aliases)) {
          for (const alias of handlerOrDef.aliases) {
            if (!isValidLocalName(alias)) {
              throw new PluginError("invalid_argument", `invalid tool alias: ${alias}`);
            }
            this.toolAliases.set(alias, name);
          }
        }
      },
      engine: (engineId: string, handler: EngineHandler): void => {
        if (typeof engineId !== "string" || !/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/.test(engineId)) {
          throw new PluginError("invalid_argument", `invalid engine id: ${engineId}`);
        }
        if (
          !handler ||
          typeof handler.listModels !== "function" ||
          typeof handler.runTurn !== "function"
        ) {
          throw new PluginError("invalid_argument", `engine ${engineId} requires listModels and runTurn handlers`);
        }
        if (!this.engines.has(engineId) && this.engines.size >= MAX_ENGINES_PER_MANIFEST) {
          throw new PluginError("invalid_argument", `engines exceeds ${MAX_ENGINES_PER_MANIFEST} limit`);
        }
        this.engines.set(engineId, handler);
        if (!this.explicitApi && this.identityValue.api.maxMinor < V2_1_RANGE.maxMinor) {
          this.identityValue = Object.freeze({
            id: this.identityValue.id,
            version: this.identityValue.version,
            api: V2_1_RANGE,
          });
        }
      },
      onHook: (event, handler) => {
        if (!isValidEventHook(event)) {
          throw new PluginError("invalid_argument", `unsupported event hook: ${event}`);
        }
        this.hooks.set(event, handler);
      },
      onIntercept: (hook, phase, handler) => {
        if (!isValidInterceptorHook(hook) || (phase !== "before" && phase !== "after" && phase !== "both")) {
          throw new PluginError("invalid_argument", "invalid interceptor hook or phase");
        }
        this.interceptors.set(`${hook}:${phase}`, handler);
      },
      onCommand: (name, handler) => {
        if (!name) {
          throw new PluginError("invalid_argument", "command name is required");
        }
        this.commands.set(name, handler);
      },
      onCommandList: (handler) => {
        this.commandListHandler = handler;
      },
      onMention: (handler) => {
        this.mentionHandler = handler;
      },
      onProvider: (handlers) => {
        this.providerHandlers = handlers;
      },
      onResource: (scheme, handlers) => {
        if (!scheme) {
          throw new PluginError("invalid_argument", "resource scheme is required");
        }
        this.resources.set(scheme, handlers);
      },
      onService: (serviceName, handler) => {
        if (!serviceName) {
          throw new PluginError("invalid_argument", "service name is required");
        }
        this.services.set(serviceName, handler);
      },
      onSessionEvent: (handler) => {
        this.sessionEventHandler = handler;
      },
      onStateSync: (handler) => {
        this.stateSyncHandler = handler;
      },
      onUIMount: (handler) => {
        this.uiMountHandler = handler;
      },
      onUIUnmount: (handler) => {
        this.uiUnmountHandler = handler;
      },
      onUIRPC,
      onUIAction: (handler) => {
        this.uiActionHandler = handler;
      },

      settings: this.createSettingsClient(),
      store: this.createStoreClient(),
      sessionStore: this.createSessionStoreClient(),
      secrets: this.createSecretsClient(),
      workspace: this.createWorkspaceClient(),
      sessions: this.createSessionsClient(),
      peerSessions: createPeerSessionsClient((cap, action, payload) =>
        this.callCapability(cap, action, payload),
      ),
      model: this.createModelClient(),
      media: this.createMediaClient(),
      processStdio: this.createProcessStdioClient(),

      askHuman: async (
        req: AskHumanRequest,
        opts?: { callId?: string; sessionId?: string; timeoutMs?: number; signal?: AbortSignal },
      ): Promise<AskHumanResult> => {
        const res = await this.callCapability(
          "human.request",
          "ask",
          buildAskHumanPayload(req),
          {
            callId: opts?.callId,
            sessionId: opts?.sessionId,
            signal: opts?.signal,
            timeoutMs: opts?.timeoutMs ?? DEFAULT_HUMAN_REQUEST_BUDGET_MS,
          },
        );
        return res.data as AskHumanResult;
      },
      publishUI: async (body: UIPublishBody): Promise<void> => {
        const scope = this.currentScope();
        const surfaceId = body.surfaceId || scope?.surfaceId || "";
        const slotId = body.slotId ?? scope?.slotId;
        if (!surfaceId || (!body.document && !body.event)) {
          throw new PluginError("invalid_argument", "ui.publish requires surfaceId and document or event");
        }
        if (body.document && (!body.revision || !Number.isSafeInteger(body.revision) || body.revision < 1)) {
          throw new PluginError("invalid_argument", "ui.publish document requires integer revision >= 1");
        }
        if (body.revision !== undefined && (!Number.isSafeInteger(body.revision) || body.revision < 1)) {
          throw new PluginError("invalid_argument", "ui.publish revision must be in 1..2^53-1");
        }
        let mountSeq = body.mountSeq;
        if (mountSeq !== undefined) {
          if (!isValidMountSeq(mountSeq)) {
            throw new PluginError("invalid_argument", "ui.publish mountSeq must be in 1..2^53-1");
          }
        } else if (scope?.mountSeq !== undefined && scope.surfaceId === surfaceId) {
          mountSeq = scope.mountSeq;
        } else if (body.event) {
          mountSeq = this.activePeer?.activeUIMountSeq(surfaceId);
        }
        const merged: UIPublishBody = { ...body, surfaceId };
        if (slotId !== undefined) {
          merged.slotId = slotId;
        } else {
          delete merged.slotId;
        }
        if (mountSeq !== undefined) {
          merged.mountSeq = mountSeq;
        } else {
          delete merged.mountSeq;
        }
        await this.requirePeer().sendNotify("ui.publish", merged as unknown as Record<string, unknown>, false);
      },
      publishStartPaneItem: async (revision: number, item: StartPaneItem): Promise<void> => {
        await publishStartPaneItemHelper(
          {
            publishUI: async (body: UIPublishBody): Promise<void> => {
              await this.requirePeer().sendNotify("ui.publish", body as unknown as Record<string, unknown>, false);
            },
          },
          revision,
          item,
        );
      },
      hostAction: async (action: HostAction): Promise<void> => {
        validateHostAction(action);
        const scope = this.currentScope();
        const req: UIHostActionRequest = {
          action: action.kind,
          surfaceId: scope?.surfaceId,
          sessionId: scope?.sessionId,
          gestureToken: action.gestureToken,
          payload: action,
        };
        await this.requirePeer().sendRequest("ui.host_action", req as unknown as Record<string, unknown>);
      },
      syncTools: async (tools: ToolDefV2[]): Promise<void> => {
        await this.requirePeer().sendNotify("tools.sync", { tools: tools ?? [] }, false);
      },
      notifyProviderChanged: async (reason?: string): Promise<void> => {
        const body: Record<string, unknown> = reason ? { reason } : {};
        await this.requirePeer().sendNotify("provider.changed", body, false);
      },
      emitStateSync: async (body: StateSyncBody): Promise<void> => {
        if (body.scope !== "settings" && body.scope !== "store" && body.scope !== "sessionStore") {
          throw new PluginError("invalid_argument", "invalid state.sync scope");
        }
        await this.requirePeer().sendNotify("state.sync", body as unknown as Record<string, unknown>, true);
      },
      callService: async (
        service: string,
        method: string,
        payload: unknown = {},
        sessionId?: string,
      ): Promise<ServiceCallResponse> => {
        if (!service || !method) {
          throw new PluginError("invalid_argument", "service and method are required");
        }
        const scope = this.currentScope();
        const req: ServiceCallRequest = {
          service,
          method,
          sessionId: sessionId ?? scope?.sessionId,
          payload,
        };
        const resp = await this.requirePeer().sendRequest("service.call", req as unknown as Record<string, unknown>);
        return { data: resp.data ?? {} };
      },
      capability: (capability, action, payload, opts) => this.callCapability(capability, action, payload, opts),
      log: (...args: unknown[]) => this.writeLogLine(args),
    };
  }

  private writeLogLine(args: unknown[]): void {
    const rendered = args
      .map((a) => {
        if (typeof a === "string") return a;
        try {
          return JSON.stringify(a);
        } catch {
          return String(a);
        }
      })
      .join(" ");
    process.stderr.write(`[${this.identity.id}] ${rendered}\n`);
  }
}

/** 定义并返回一个 Plume v2 插件服务端实例；入口文件可调用 `plugin.run()` 或导出给 `createTestHarness`。 */
export function definePlugin(def: PluginDefinition): PluginServer {
  return new PluginServer(def);
}

/** 启动插件的 stdio 协议循环（等价于 `plugin.run(opts)`）。 */
export function serveStdio(plugin: PluginServer, opts?: ServeOptions): Promise<void> {
  return plugin.run(opts);
}

function requestChannel(op: Op): ChannelKind | null {
  switch (op) {
    case "tool.call":
    case "command.exec":
    case "engine.turn_start":
      return "tool";
    case "engine.turn_steer":
      return "control";
    case "hook.intercept":
    case "mention.query":
    case "command.list":
    case "provider.list":
    case "provider.save":
    case "provider.remove":
    case "provider.failed":
    case "engine.models":
      return "syncHook";
    case "ui.mount":
    case "ui.unmount":
    case "ui.rpc":
    case "ui.action":
    case "service.call":
    case "resource.list":
    case "resource.read":
    case "hook.event":
      return "uiEvent";
    default:
      return null;
  }
}

function inboundNotifyChannel(op: NotifyOp): ChannelKind | null {
  switch (op) {
    case "state.sync":
    case "engine.turn_cancel":
    case "process.stdio_event":
      return "control";
    case "hook.event":
    case "session.event":
    case "ui.mount":
    case "ui.unmount":
      return "uiEvent";
    default:
      return null;
  }
}

function busyMessage(ch: ChannelKind): string {
  switch (ch) {
    case "tool":
      return "tool channel concurrency limit reached";
    case "syncHook":
      return "sync hook channel concurrency limit reached";
    case "uiEvent":
      return "ui/event channel concurrency limit reached";
    default:
      return "control channel is busy";
  }
}

function abortReasonToPluginError(signal: AbortSignal): PluginError {
  if (signal.reason instanceof PluginError) {
    return signal.reason;
  }
  return new PluginError("cancelled", "request cancelled");
}

function mapHandlerError(signal: AbortSignal, err: unknown): WireError {
  if (err instanceof PluginError) {
    return err.toWireError();
  }
  if (signal.aborted) {
    return abortReasonToPluginError(signal).toWireError();
  }
  // 严禁把未分类异常原文、路径或堆栈发上协议线。
  return createWireError("handler_error", "plugin handler failed");
}

function buildAskHumanPayload(req: AskHumanRequest): Record<string, unknown> {
  validateAskHumanAction(req.actionUrl, req.actionLabel);
  const payload: Record<string, unknown> = {
    question: req.question,
  };
  if (req.placeholder !== undefined) {
    payload.placeholder = req.placeholder;
  }
  if (req.options !== undefined) {
    payload.options = req.options;
  }
  if (req.multiline !== undefined) {
    payload.multiline = req.multiline;
  }
  if (typeof req.actionUrl === "string" && req.actionUrl.length > 0) {
    payload.actionUrl = req.actionUrl;
  }
  if (typeof req.actionLabel === "string" && req.actionLabel.length > 0) {
    payload.actionLabel = req.actionLabel;
  }
  return payload;
}

function wrapFetchResponse(raw: FetchResult): FetchResponse {
  const status = typeof raw?.status === "number" ? raw.status : 0;
  const body = typeof raw?.body === "string" ? raw.body : "";
  const headers = isPlainObject(raw?.headers) ? (raw.headers as Record<string, string>) : {};
  return {
    status,
    headers,
    body,
    ok: status >= 200 && status < 300,
    async text(): Promise<string> {
      return body;
    },
    async json<T = unknown>(): Promise<T> {
      return JSON.parse(body) as T;
    },
  };
}

function validateToolResult(res: ToolResult): void {
  if (res.content !== undefined) {
    if (typeof res.content !== "string" || Buffer.byteLength(res.content, "utf8") > MAX_PAYLOAD_BYTES) {
      throw new PluginError("invalid_result", "invalid tool result content");
    }
  }
  if (res.details !== undefined && !isPlainObject(res.details)) {
    throw new PluginError("invalid_result", "tool result details must be an object");
  }
  if (res.terminate !== undefined && res.terminate !== "done" && res.terminate !== "stop") {
    throw new PluginError("invalid_result", "invalid tool result terminate value");
  }
  if (res.images !== undefined && (!Array.isArray(res.images) || res.images.length > 16)) {
    throw new PluginError("invalid_result", "invalid tool result images");
  }
  if (res.shownImages !== undefined && (!Array.isArray(res.shownImages) || res.shownImages.length > 16)) {
    throw new PluginError("invalid_result", "invalid tool result shownImages");
  }
}

function parseHookEvent(body: Record<string, unknown>): HookEvent {
  const name = typeof body.name === "string" ? body.name : "";
  const eventId = typeof body.eventId === "string" ? body.eventId : "";
  const sessionId = typeof body.sessionId === "string" ? body.sessionId : "";
  if (!isValidEventHook(name) || !eventId || !sessionId) {
    throw new PluginError("invalid_argument", "invalid hook.event payload");
  }
  return {
    name,
    eventId,
    sessionId,
    turnId: typeof body.turnId === "string" ? body.turnId : undefined,
    outcome:
      body.outcome === "completed" || body.outcome === "cancelled" || body.outcome === "failed"
        ? body.outcome
        : undefined,
    payload: body.payload,
  };
}

function parseStateSyncBody(body: Record<string, unknown>): StateSyncBody {
  const scope = body.scope;
  if (scope !== "settings" && scope !== "store" && scope !== "sessionStore") {
    throw new PluginError("invalid_argument", "invalid state.sync scope");
  }
  return {
    scope,
    sessionId: typeof body.sessionId === "string" ? body.sessionId : undefined,
    revision: typeof body.revision === "number" ? body.revision : undefined,
    data: body.data,
  };
}

const ALLOWED_UI_MOUNT_KEYS = new Set(["surfaceId", "slotId", "kind", "sessionId", "context", "mountSeq"]);
const ALLOWED_UI_UNMOUNT_KEYS = new Set(["surfaceId", "reason", "mountSeq"]);

function parseUIMountRequest(body: Record<string, unknown>): UIMountRequest {
  for (const key of Object.keys(body)) {
    if (!ALLOWED_UI_MOUNT_KEYS.has(key)) {
      throw new PluginError("invalid_argument", `unknown ui.mount field: ${key}`);
    }
    if (body[key] === null) {
      throw new PluginError("invalid_argument", `ui.mount field ${key} must not be null`);
    }
  }
  const surfaceId = typeof body.surfaceId === "string" ? body.surfaceId : "";
  const slotId = typeof body.slotId === "string" ? body.slotId : "";
  const kind = typeof body.kind === "string" ? body.kind : "";
  if (
    !isValidDisplayText(surfaceId, 1, 256) ||
    !isValidDisplayText(slotId, 1, 128) ||
    !isValidUISlotKind(kind)
  ) {
    throw new PluginError("invalid_argument", "invalid ui.mount request");
  }
  if (body.sessionId !== undefined && typeof body.sessionId !== "string") {
    throw new PluginError("invalid_argument", "invalid ui.mount sessionId");
  }
  let mountSeq: number | undefined;
  if (body.mountSeq !== undefined) {
    if (!isValidMountSeq(body.mountSeq)) {
      throw new PluginError("invalid_argument", "ui.mount mountSeq must be in 1..2^53-1");
    }
    mountSeq = body.mountSeq;
  }
  return {
    surfaceId,
    slotId,
    kind,
    sessionId: typeof body.sessionId === "string" ? body.sessionId : undefined,
    context: body.context,
    mountSeq,
  };
}

function parseUIUnmountBody(body: Record<string, unknown>): UIUnmountBody {
  for (const key of Object.keys(body)) {
    if (!ALLOWED_UI_UNMOUNT_KEYS.has(key)) {
      throw new PluginError("invalid_argument", `unknown ui.unmount field: ${key}`);
    }
    if (body[key] === null) {
      throw new PluginError("invalid_argument", `ui.unmount field ${key} must not be null`);
    }
  }
  const surfaceId = typeof body.surfaceId === "string" ? body.surfaceId : "";
  if (!isValidDisplayText(surfaceId, 1, 256)) {
    throw new PluginError("invalid_argument", "invalid ui.unmount body");
  }
  if (body.reason !== undefined && typeof body.reason !== "string") {
    throw new PluginError("invalid_argument", "invalid ui.unmount reason");
  }
  let mountSeq: number | undefined;
  if (body.mountSeq !== undefined) {
    if (!isValidMountSeq(body.mountSeq)) {
      throw new PluginError("invalid_argument", "ui.unmount mountSeq must be in 1..2^53-1");
    }
    mountSeq = body.mountSeq;
  }
  return {
    surfaceId,
    reason: typeof body.reason === "string" ? body.reason : undefined,
    mountSeq,
  };
}
