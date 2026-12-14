/**
 * Plume 插件体系 v2 完整线协议类型、常量、Manifest v2 结构、错误脱敏与单行 LF-JSON 帧编解码。
 * 与 Go 契约子模块 `pkg/pluginapi` 和 `pkg/uischema` 严格 1:1 对齐，零第三方运行时依赖。
 */

import type { NativeViewKind, StartPaneItem, UISlotPresentation } from "./peer.ts";

export const PROTOCOL_VERSION = 2 as const;
export const MANIFEST_VERSION = 2 as const;
export const MANIFEST_SIGNATURE_DOMAIN_V2 = "plume.plugin.manifest.v2\0" as const;

export const MAX_MANIFEST_BYTES = 128 * 1024;
export const MAX_SIG_BYTES = 1024;
export const MAX_PAYLOAD_BYTES = 256 * 1024;
export const MAX_FRAME_BYTES = 1024 * 1024;
export const MAX_NODE_BUNDLE_BYTES = 32 * 1024 * 1024;
export const MAX_UI_ASSETS_TOTAL_BYTES = 32 * 1024 * 1024;
export const MAX_BINARY_BYTES = 256 * 1024 * 1024;
export const MAX_JSON_DEPTH = 16;
export const MAX_ENGINES_PER_MANIFEST = 8;
export const MAX_BINARIES_PER_CAP = 16;
export const MAX_STDIO_CHUNK_BYTES = 180 * 1024;
export const MAX_ENGINE_DIFF_BYTES = 256 * 1024;
export const MAX_ENGINE_DIFF_PATH_BYTES = 4096;
export const MAX_ENGINE_SLASH_COMMANDS = 128;
export const MAX_ASK_HUMAN_ACTION_URL_LEN = 2048;
export const MAX_ASK_HUMAN_ACTION_LABEL_LEN = 80;

export const MAX_ERROR_MESSAGE_RUNES = 256;
export const MIN_TIMEOUT_MS = 1;
export const MAX_TIMEOUT_MS = 1_800_000;
export const DEFAULT_HUMAN_REQUEST_TIMEOUT_MS = MAX_TIMEOUT_MS;
export const MIN_TOOL_TIMEOUT_MS = 50;
export const DEFAULT_TOOL_TIMEOUT_MS = 30_000;
export const DEFAULT_BUSY_RETRY_AFTER_MS = 100;

export const MIN_TOOL_CONCURRENCY = 1;
export const DEFAULT_TOOL_CONCURRENCY = 4;
export const MAX_TOOL_CONCURRENCY = 8;
export const DEFAULT_SYNC_HOOK_CONCURRENCY = 4;
export const DEFAULT_UI_EVENT_CONCURRENCY = 8;
export const DEFAULT_MEMORY_MB = 256;
export const MAX_MEMORY_MB = 512;

export const MIN_RESIZE_HEIGHT = 32;
export const MAX_RESIZE_HEIGHT = 2400;
export const MAX_GESTURE_TOKEN_LEN = 128;

/** 宣告插件支持 ui.mount / ui.unmount 载荷中的实例级单调序号 mountSeq，用于过滤过期挂载或卸载。 */
export const FEATURE_UI_MOUNT_SEQ = "ui.mount_seq" as const;

export interface Version {
  major: number;
  minor: number;
}

export interface VersionRange {
  major: number;
  minMinor: number;
  maxMinor: number;
}

export const V2_0_RANGE: Readonly<VersionRange> = Object.freeze({
  major: 2,
  minMinor: 0,
  maxMinor: 0,
});

export const V2_1_RANGE: Readonly<VersionRange> = Object.freeze({
  major: 2,
  minMinor: 0,
  maxMinor: 1,
});

export interface Identity {
  id: string;
  version: string;
  api: VersionRange;
}

export type RuntimeKind = "node" | "native-bin";
export type ActivationMode = "onDemand" | "onStartup";
export type StewardObserveScope = "" | "all";
export type StewardManageScope = "" | "sessions";

export type FrameKind = "request" | "response" | "notify";

/** Plume v2.1 线协议冻结的全部 35 个操作名。 */
export const OPS = [
  "hello",
  "ping",
  "shutdown",
  "cancel",
  "state.sync",
  "tool.call",
  "tool.progress",
  "tools.sync",
  "hook.event",
  "hook.intercept",
  "capability.request",
  "command.list",
  "command.exec",
  "mention.query",
  "provider.list",
  "provider.save",
  "provider.remove",
  "provider.failed",
  "provider.changed",
  "resource.list",
  "resource.read",
  "service.call",
  "session.event",
  "ui.mount",
  "ui.unmount",
  "ui.rpc",
  "ui.publish",
  "ui.action",
  "ui.host_action",
  "engine.models",
  "engine.turn_start",
  "engine.turn_steer",
  "engine.turn_cancel",
  "engine.turn_event",
  "process.stdio_event",
] as const;

export type Op = (typeof OPS)[number];

const OP_SET: ReadonlySet<string> = new Set<string>(OPS);

export const NOTIFY_OPS = [
  "cancel",
  "state.sync",
  "tool.progress",
  "tools.sync",
  "hook.event",
  "provider.changed",
  "session.event",
  "ui.mount",
  "ui.unmount",
  "ui.publish",
  "engine.turn_cancel",
  "engine.turn_event",
  "process.stdio_event",
] as const;

export type NotifyOp = (typeof NOTIFY_OPS)[number];

const NOTIFY_OP_SET: ReadonlySet<string> = new Set<string>(NOTIFY_OPS);

export function isValidOp(op: string): op is Op {
  return OP_SET.has(op);
}

export function isNotifyOp(op: string): op is NotifyOp {
  return NOTIFY_OP_SET.has(op);
}

/** Plume v2 冻结的 18 个稳定错误码。 */
export const ERROR_CODES = [
  "invalid_manifest",
  "incompatible",
  "untrusted",
  "isolation_unavailable",
  "permission_denied",
  "not_found",
  "invalid_argument",
  "invalid_result",
  "protocol_error",
  "unsupported",
  "handler_error",
  "cancelled",
  "deadline_exceeded",
  "process_exited",
  "busy",
  "circuit_open",
  "dependency_missing",
  "quota_exceeded",
] as const;

export type ErrorCode = (typeof ERROR_CODES)[number];

const ERROR_CODE_SET: ReadonlySet<string> = new Set<string>(ERROR_CODES);

export function isValidErrorCode(code: string): code is ErrorCode {
  return ERROR_CODE_SET.has(code);
}

/** v2 协议仅 busy、circuit_open 与 quota_exceeded 允许重试。 */
export function isRetryableCode(code: ErrorCode): boolean {
  return code === "busy" || code === "circuit_open" || code === "quota_exceeded";
}

export interface WireError {
  code: ErrorCode;
  message: string;
  retryable: boolean;
  retryAfterMs?: number;
}

/** 清理错误消息为受控单行纯文本，去除控制字符并截断至最多 256 个 Unicode 码点。 */
export function sanitizeErrorMessage(msg: string): string {
  if (!msg) return "";
  const out: string[] = [];
  let count = 0;
  for (const ch of msg) {
    if (count >= MAX_ERROR_MESSAGE_RUNES) break;
    const cp = ch.codePointAt(0) ?? 0;
    if (cp < 0x20 || cp === 0x7f) {
      if (cp === 0x0a || cp === 0x0d || cp === 0x09) {
        out.push(" ");
        count++;
      }
      continue;
    }
    out.push(ch);
    count++;
  }
  return out.join("").trim();
}

export function createWireError(
  code: ErrorCode,
  message: string,
  retryAfterMs?: number,
): WireError {
  const safeCode: ErrorCode = isValidErrorCode(code) ? code : "handler_error";
  const retryable = isRetryableCode(safeCode);
  const err: WireError = {
    code: safeCode,
    message: sanitizeErrorMessage(message),
    retryable,
  };
  if (retryable) {
    if (typeof retryAfterMs === "number" && Number.isFinite(retryAfterMs) && retryAfterMs >= 0) {
      const rounded = Math.trunc(retryAfterMs);
      if (rounded > 0) {
        err.retryAfterMs = rounded;
      }
    } else if (safeCode === "busy") {
      err.retryAfterMs = DEFAULT_BUSY_RETRY_AFTER_MS;
    }
  }
  return err;
}

/** 可在插件处理器中主动抛出的结构化协议错误（非 PluginError 将被统一脱敏为 handler_error）。 */
export class PluginError extends Error {
  readonly code: ErrorCode;
  readonly retryable: boolean;
  readonly retryAfterMs?: number;

  constructor(code: ErrorCode, message: string, retryAfterMs?: number) {
    const wire = createWireError(code, message, retryAfterMs);
    super(wire.message || wire.code);
    this.name = "PluginError";
    this.code = wire.code;
    this.retryable = wire.retryable;
    if (wire.retryAfterMs !== undefined) {
      this.retryAfterMs = wire.retryAfterMs;
    }
  }

  toWireError(): WireError {
    return createWireError(this.code, this.message, this.retryAfterMs);
  }

  static fromWireError(err: WireError): PluginError {
    return new PluginError(err.code, err.message, err.retryAfterMs);
  }
}

/** 异步只读生命周期事件名枚举。 */
export const EVENT_HOOKS = [
  "session.opened",
  "session.closed",
  "session.deleted",
  "session.archived",
  "session.stopped",
  "context.reset",
  "turn.finished",
] as const;

export type EventHook = (typeof EVENT_HOOKS)[number];
const EVENT_HOOK_SET: ReadonlySet<string> = new Set<string>(EVENT_HOOKS);

export function isValidEventHook(h: string): h is EventHook {
  return EVENT_HOOK_SET.has(h);
}

export type HookOutcome = "completed" | "cancelled" | "failed";

/** 六大分阶段洋葱拦截钩子名枚举。 */
export const INTERCEPTOR_HOOKS = [
  "prompt.submit",
  "model.context",
  "tool.approve",
  "tool.execute",
  "step.end",
  "context.compact",
] as const;

export type InterceptorHook = (typeof INTERCEPTOR_HOOKS)[number];
const INTERCEPTOR_HOOK_SET: ReadonlySet<string> = new Set<string>(INTERCEPTOR_HOOKS);

export function isValidInterceptorHook(h: string): h is InterceptorHook {
  return INTERCEPTOR_HOOK_SET.has(h);
}

export type InterceptorPhase = "before" | "after" | "both";

/** 受控宿主能力声明枚举（覆盖核心及设备扩展能力域）。 */
export const CAPABILITIES = [
  "tools.list",
  "tools.sync",
  "approval.request",
  "approval.ask_layer",
  "human.request",
  "workspace.read",
  "workspace.write",
  "workspace.file_read_lock",
  "workspace.file_commit",
  "workspace.git",
  "workspace.worktree",
  "scratch.write",
  "artifact.spill",
  "changes.include",
  "changes.manage",
  "process.exec",
  "process.escalate",
  "process.stdio",
  "bgjobs.track",
  "wakeups.schedule",
  "delivery.send",
  "parent.enqueue",
  "settings.read",
  "settings.write",
  "store.read",
  "store.write",
  "session_store.read",
  "session_store.write",
  "secrets.seal",
  "secrets.unseal",
  "sessions.read",
  "sessions.write",
  "sessions.subsession",
  "sessions.peer",
  "session.observe.all",
  "session.manage",
  "model.complete",
  "model.image",
  "usage.scan",
  "media.rw",
  "resources.register",
  "net.fetch",
  "system.trash",
  "ui.publish",
  "ui.host_action",
  "ops.ssh",
  "web.preview",
  "web.browser",
] as const;

export type Capability = (typeof CAPABILITIES)[number];
const CAPABILITY_SET: ReadonlySet<string> = new Set<string>(CAPABILITIES);

export function isValidCapability(cap: string): cap is Capability {
  return CAPABILITY_SET.has(cap);
}

/** 隔离 HTML 视图槽位（9 类）与原生轻槽位/菜单/接管者（24 类）完整枚举。 */
export const UI_SLOT_KINDS = [
  "page",
  "panel",
  "settings",
  "tool_card",
  "request_card",
  "code_block",
  "document_viewer",
  "agent_delivery",
  "conversation_card",
  "composer_item",
  "composer_chip",
  "composer_above",
  "session_toolbar",
  "turn_footer",
  "reply_action",
  "environment_section",
  "session_mark",
  "welcome_line",
  "composer_hint",
  "delete_note",
  "session_menu_item",
  "queue_action",
  "quote_action",
  "mentions",
  "tool_line",
  "skin",
  "reply_transform",
  "link_opener",
  "terminal_opener",
  "terminal_runner",
  "rail_meter",
  "page_sidebar",
  "start_pane_item",
] as const;

export type UISlotKind = (typeof UI_SLOT_KINDS)[number];
const UI_SLOT_KIND_SET: ReadonlySet<string> = new Set<string>(UI_SLOT_KINDS);

export function isValidUISlotKind(kind: string): kind is UISlotKind {
  return UI_SLOT_KIND_SET.has(kind);
}

/** 侧栏双自定义导航入口槽位：顶部横向胶囊导航栏与新对话下方快捷列表。 */
export const NAV_SLOTS = ["top_bar", "shortcut_list"] as const;
export type NavSlot = (typeof NAV_SLOTS)[number];

/** page 槽位导航入口位置声明：自由双入口或锁定唯一入口。 */
export const NAV_PLACEMENTS = ["any", "top_bar", "shortcut_list"] as const;
export type NavPlacement = (typeof NAV_PLACEMENTS)[number];

export interface Artifact {
  path: string;
  sha256: string;
  size?: number;
}

export interface AssetDigest {
  path: string;
  sha256: string;
  size?: number;
}

export interface ActivationSpec {
  mode?: ActivationMode;
  reason?: string;
}

export interface ServiceDecl {
  name: string;
  version?: string;
  description?: string;
}

export type JSONSchema = Record<string, unknown>;

export interface ToolDefV2 {
  name: string;
  title?: string;
  description: string;
  kind?: string;
  category?: string;
  aliases?: string[];
  readOnly?: boolean;
  topLevelOnly?: boolean;
  dangerous?: boolean;
  inputSchema: JSONSchema;
  timeoutMs?: number;
}

export interface InterceptorDecl {
  hook: InterceptorHook;
  phase: InterceptorPhase;
  order?: number;
}

export interface CommandDecl {
  name: string;
  prefix?: "/" | "$";
  title?: string;
  description: string;
  usage?: string;
}

export interface ResourceSchemeDecl {
  scheme: string;
  description?: string;
  readOnly?: boolean;
}

export interface EngineDecl {
  id: string;
  displayName: string;
  description?: string;
}

export interface CapabilityGrant {
  name: Capability;
  scope?: string;
  domains?: string[];
  binaries?: string[];
  reason?: string;
}

export interface SkinBackdropSpec {
  from: string;
  to: string;
  darkFrom?: string;
  darkTo?: string;
  angle?: number;
  effect?: "" | "none" | "gradient" | "mesh" | "grain";
}

export interface SkinManifest {
  id: string;
  name: string;
  description?: string;
  light?: Record<string, string>;
  dark?: Record<string, string>;
  backdrop?: SkinBackdropSpec;
}

export type ReplyTransformScope = "all" | "prose" | "code";

export interface ReplyTransformRule {
  id: string;
  match: string;
  replace: string;
  scope?: ReplyTransformScope;
}

export interface UISlotDecl {
  kind: UISlotKind;
  id: string;
  title?: string;
  entry?: string;
  presentation?: UISlotPresentation;
  nativeView?: NativeViewKind;
  icon?: string;
  pageId?: string;
  extensions?: string[];
  languages?: string[];
  tools?: string[];
  order?: number;
  multiInstance?: boolean;
  toolbar?: boolean;
  navPlacement?: NavPlacement;
  defaultNavSlot?: NavSlot;
  toolLine?: ToolLineRule;
  skin?: SkinManifest;
  replyTransform?: ReplyTransformRule;
}

export interface ResourceLimits {
  maxToolConcurrency?: number;
  maxMemoryMB?: number;
}

export interface ManifestV2 {
  manifestVersion: 2;
  id: string;
  version: string;
  displayName: string;
  description?: string;
  api: VersionRange;
  runtime: RuntimeKind;
  artifacts: Record<string, Artifact>;
  uiAssets?: AssetDigest[];
  activation?: ActivationSpec;
  observe?: StewardObserveScope;
  manage?: StewardManageScope;
  inject?: string[];
  provides?: ServiceDecl[];
  tools?: ToolDefV2[];
  events?: EventHook[];
  interceptors?: InterceptorDecl[];
  commands?: CommandDecl[];
  resources?: ResourceSchemeDecl[];
  providers?: boolean;
  engines?: EngineDecl[];
  capabilities?: CapabilityGrant[];
  uiSlots?: UISlotDecl[];
  limits?: ResourceLimits;
}

/** 零 IPC 工具行摘要规则类型（对齐 pkg/uischema/toolline.go）。 */
export type ToolLineFieldKind = "text" | "path" | "code" | "badge" | "count";

export interface ToolLineField {
  label: string;
  expr: string;
  kind?: ToolLineFieldKind;
}

export interface ToolLineRule {
  tool: string;
  aliases?: string[];
  verb: string;
  verbByLang?: Record<string, string>;
  targetExpr?: string;
  pathExpr?: string;
  detailExpr?: string;
  expandFields?: ToolLineField[];
}

/** 12 类受控宿主动作（对齐 pkg/uischema/host_action.go）。 */
export const HOST_ACTION_KINDS = [
  "notify",
  "openPanel",
  "closePanel",
  "openSession",
  "openExternal",
  "draftInSession",
  "send",
  "pickDirectory",
  "setBadge",
  "setTitle",
  "setUnread",
  "resize",
] as const;

export type HostActionKind = (typeof HOST_ACTION_KINDS)[number];
const HOST_ACTION_KIND_SET: ReadonlySet<string> = new Set<string>(HOST_ACTION_KINDS);

export function isValidHostActionKind(kind: string): kind is HostActionKind {
  return HOST_ACTION_KIND_SET.has(kind);
}

export function hostActionRequiresGesture(kind: HostActionKind): boolean {
  return (
    kind === "openPanel" ||
    kind === "openSession" ||
    kind === "openExternal" ||
    kind === "draftInSession" ||
    kind === "send" ||
    kind === "pickDirectory"
  );
}

export interface HostAction {
  kind: HostActionKind;
  target?: string;
  payload?: Record<string, unknown>;
  gestureToken?: string;
}

export function validateHostAction(action: HostAction): void {
  if (!action || typeof action !== "object" || !isValidHostActionKind(action.kind)) {
    throw new PluginError("invalid_argument", "unsupported host action kind");
  }
  if (hostActionRequiresGesture(action.kind)) {
    if (!action.gestureToken || action.gestureToken.length > MAX_GESTURE_TOKEN_LEN) {
      throw new PluginError("invalid_argument", `host action ${action.kind} requires a valid gestureToken`);
    }
  }
  if (action.kind === "openPanel" || action.kind === "openSession") {
    if (!action.target) {
      throw new PluginError("invalid_argument", `host action ${action.kind} requires target`);
    }
  }
  if (action.kind === "openExternal") {
    const url = action.target || (typeof action.payload?.url === "string" ? action.payload.url : "");
    if (!url || !/^https?:\/\//i.test(url)) {
      throw new PluginError("invalid_argument", "host action openExternal requires http(s) URL");
    }
  }
  if (action.kind === "resize") {
    const h = action.payload?.height;
    if (typeof h !== "number" || !Number.isFinite(h) || h < MIN_RESIZE_HEIGHT || h > MAX_RESIZE_HEIGHT) {
      throw new PluginError(
        "invalid_argument",
        `host action resize height must be in ${MIN_RESIZE_HEIGHT}..${MAX_RESIZE_HEIGHT}`,
      );
    }
  }
}

/** 线协议信封结构。 */
export interface RequestEnvelope {
  v: 2;
  kind: "request";
  id: string;
  op: Op;
  timeoutMs: number;
  body: Record<string, unknown>;
}

export interface ResponseOkEnvelope {
  v: 2;
  kind: "response";
  id: string;
  ok: true;
  body: Record<string, unknown>;
}

export interface ResponseErrorEnvelope {
  v: 2;
  kind: "response";
  id: string;
  ok: false;
  error: WireError;
}

export type ResponseEnvelope = ResponseOkEnvelope | ResponseErrorEnvelope;

export interface NotifyEnvelope {
  v: 2;
  kind: "notify";
  op: NotifyOp;
  body: Record<string, unknown>;
}

export type Envelope = RequestEnvelope | ResponseEnvelope | NotifyEnvelope;

export interface HelloRequest {
  pluginId: string;
  pluginVersion: string;
  manifestSha256: string;
  api: VersionRange;
  nonce: string;
  concurrency?: number;
  features?: string[];
}

export interface HelloResponse {
  pluginId: string;
  pluginVersion: string;
  manifestSha256: string;
  selected: Version;
  nonce: string;
  concurrency?: number;
  features?: string[];
}

export interface CancelBody {
  requestId: string;
}

export interface StateSyncBody {
  scope: "settings" | "store" | "sessionStore";
  sessionId?: string;
  revision?: number;
  data: unknown;
}

export interface ToolCall {
  callId: string;
  tool: string;
  sessionId?: string;
  cwd?: string;
  readOnly?: boolean;
  permissionMode?: string;
  shell?: string;
  input: Record<string, unknown>;
}

export interface ToolProgress {
  callId: string;
  message?: string;
  stage?: string;
  percent?: number;
  stream?: "stdout" | "stderr";
  chunk?: string;
}

export interface ToolsSyncBody {
  tools: ToolDefV2[];
}

export interface MediaRef {
  uri: string;
  mediaUri?: string;
  mimeType?: string;
  alt?: string;
}

export interface ToolResult {
  content?: string;
  output?: unknown;
  images?: MediaRef[];
  shownImages?: MediaRef[];
  summary?: string;
  details?: Record<string, unknown>;
  terminate?: "done" | "stop";
  uneventful?: boolean;
  instructions?: string;
  isError?: boolean;
}

export interface HookEvent {
  name: EventHook;
  eventId: string;
  sessionId: string;
  turnId?: string;
  outcome?: HookOutcome;
  payload?: unknown;
}

export interface HookInterceptRequest {
  hook: InterceptorHook;
  phase: "before" | "after";
  sessionId?: string;
  payload: Record<string, unknown>;
}

export interface HookInterceptResponse {
  action?: string;
  patch?: unknown;
  block?: boolean;
  reason?: string;
  shortCircuit?: unknown;
}

export interface CapabilityRequest {
  capability: Capability;
  action?: string;
  callId?: string;
  sessionId?: string;
  payload: Record<string, unknown>;
}

export interface CapabilityResult {
  data: unknown;
}

export interface CommandListResponse {
  commands: CommandDecl[];
}

export interface CommandExecRequest {
  command: string;
  prefix?: string;
  args?: string;
  sessionId?: string;
  cwd?: string;
}

export interface CommandExecResponse {
  handled: boolean;
  output?: string;
  prompt?: string;
  data?: unknown;
}

export interface MentionQueryRequest {
  query: string;
  sessionId?: string;
  cwd?: string;
  limit?: number;
}

export interface MentionCandidate {
  id: string;
  label: string;
  description?: string;
  insertText?: string;
  kind?: string;
}

export interface MentionQueryResponse {
  items: MentionCandidate[];
}

export interface ProviderInfo {
  id: string;
  name: string;
  kind?: string;
  baseUrl?: string;
  models?: string[];
  config?: unknown;
}

export interface ProviderListResponse {
  providers: ProviderInfo[];
}

export interface ProviderSaveRequest {
  provider: ProviderInfo;
}

export interface ProviderRemoveRequest {
  providerId: string;
}

export interface ProviderFailedRequest {
  providerId: string;
  model?: string;
  code?: string;
  message: string;
}

export interface ProviderChangedBody {
  reason?: string;
}

export interface ResourceEntry {
  uri: string;
  name?: string;
  description?: string;
  mimeType?: string;
}

export interface ResourceListRequest {
  scheme?: string;
  prefix?: string;
  sessionId?: string;
}

export interface ResourceListResponse {
  resources: ResourceEntry[];
}

export interface ResourceReadRequest {
  uri: string;
  sessionId?: string;
}

export interface ResourceReadResponse {
  uri: string;
  mimeType?: string;
  text?: string;
  mediaUri?: string;
}

export interface ServiceCallRequest {
  service: string;
  method: string;
  sessionId?: string;
  payload: unknown;
}

export interface ServiceCallResponse {
  data: unknown;
}

export interface SessionEventBody {
  event: string;
  sessionId: string;
  draft?: string;
  payload?: unknown;
}

export interface UIMountRequest {
  surfaceId: string;
  slotId: string;
  kind: UISlotKind;
  sessionId?: string;
  context?: unknown;
  mountSeq?: number;
}

export interface UIUnmountBody {
  surfaceId: string;
  reason?: string;
  mountSeq?: number;
}

export interface UIRPCRequest {
  surfaceId: string;
  method: string;
  sessionId?: string;
  args?: unknown;
}

export interface UIRPCResponse {
  result: unknown;
}

/** 原生轻槽位文档与节点的语义色阶枚举（对齐 pkg/uischema/document.go）。 */
export type UITone = "neutral" | "info" | "success" | "warning" | "danger";

/** session_mark 原生轻槽位的声明式侧栏行装饰契约（对齐 pkg/uischema/document.go）。 */
export interface SessionMarkSpec {
  tone?: UITone;
  pillText?: string;
  pillIcon?: string;
  pillTooltip?: string;
  pillMono?: boolean;
  trailingIcon?: string;
  trailingTooltip?: string;
  hideLeadingStatus?: boolean;
  hideUpdatedAt?: boolean;
  hideDefaultBadges?: boolean;
  refreshAfterMs?: number;
}

/** 原生轻槽位声明式文档基础结构（对齐 pkg/uischema/document.go）。 */
export interface UINativeDocument extends Record<string, unknown> {
  schemaVersion: 2;
  slot: UISlotKind;
  id: string;
  title?: string;
  subtitle?: string;
  priority?: number;
  position?: string;
  badge?: string;
  icon?: string;
  tooltip?: string;
  disabled?: boolean;
  nodes?: Record<string, unknown>[];
  sessionMark?: SessionMarkSpec;
  startPaneItem?: StartPaneItem;
}

export interface UIPublishBody {
  surfaceId: string;
  slotId?: string;
  mountSeq?: number;
  revision?: number;
  document?: Record<string, unknown> & {
    sessionMark?: SessionMarkSpec;
    startPaneItem?: StartPaneItem;
  };
  event?: string;
  payload?: unknown;
}

export interface UIActionRequest {
  surfaceId: string;
  slotId?: string;
  actionId: string;
  sessionId?: string;
  payload?: unknown;
}

export interface UIHostActionRequest {
  action: string;
  surfaceId?: string;
  sessionId?: string;
  gestureToken?: string;
  payload?: unknown;
}

/** 宿主能力类型化请求与响应模型（对齐 pkg/pluginsdk/clients*.go）。 */
export interface FileStamp {
  mtimeUnixNano: number;
  size: number;
  sha256: string;
}

export interface FileReadResult {
  path: string;
  content: string;
  stamp: FileStamp;
}

export interface FileCommitRequest {
  path: string;
  content: string;
  expectedStamp?: FileStamp;
  create?: boolean;
}

export interface FileCommitResult {
  path: string;
  stamp: FileStamp;
}

export interface GitRequest {
  op: string;
  cwd?: string;
  path?: string;
  staged?: boolean;
  limit?: number;
  args?: string[];
}

export interface GitResult {
  output: string;
  branch?: string;
  dirty?: boolean;
  entries?: unknown[];
}

export interface ExecRequest {
  command: string;
  args?: string[];
  cwd?: string;
  env?: Record<string, string>;
  timeoutMs?: number;
  recordChanges?: boolean;
}

export interface ExecResult {
  exitCode: number;
  stdout: string;
  stderr: string;
  timedOut?: boolean;
}

export interface ApproveRequest {
  title: string;
  description?: string;
  action?: string;
  risk?: string;
  details?: unknown;
}

export interface ApproveResult {
  approved: boolean;
  always?: boolean;
  reason?: string;
}

export interface AskHumanRequest {
  question: string;
  placeholder?: string;
  options?: string[];
  multiline?: boolean;
  actionUrl?: string;
  actionLabel?: string;
}

export interface AskHumanResult {
  answered: boolean;
  answer?: string;
  declined?: boolean;
}

export interface FetchRequest {
  method?: string;
  url: string;
  headers?: Record<string, string>;
  body?: string;
  timeoutMs?: number;
}

export interface FetchResult {
  status: number;
  headers?: Record<string, string>;
  body: string;
}

export interface FetchResponse extends FetchResult {
  readonly ok: boolean;
  text(): Promise<string>;
  json<T = unknown>(): Promise<T>;
}

export interface SessionSummary {
  id: string;
  title?: string;
  cwd?: string;
  status?: string;
  updatedAtUnix?: number;
  userUtterances?: string[];
  approvedPlanTitle?: string;
  approvedPlanFile?: string;
  isTopLevel?: boolean;
  projectId?: string;
}

export interface SessionSendRequest {
  sessionId: string;
  text: string;
  draft?: boolean;
}

export interface SessionSendResult {
  ok: boolean;
  turnId?: string;
  drafted?: boolean;
}

export interface SpawnSubsessionRequest {
  prompt: string;
  title?: string;
  cwd?: string;
}

export interface ModelMessage {
  role: string;
  content: string;
}

export interface ModelCompleteRequest {
  model?: string;
  system?: string;
  messages: ModelMessage[];
  maxTokens?: number;
  temperature?: number;
}

export interface ModelCompleteResult {
  text: string;
  model?: string;
  inputTokens?: number;
  outputTokens?: number;
}

export interface ImageGenRequest {
  prompt: string;
  size?: string;
  quality?: string;
  count?: number;
  sessionId?: string;
}

export interface GeneratedImage {
  ref: string;
  mime: string;
  width?: number;
  height?: number;
  caption?: string;
}

export interface ImageGenResult {
  images: GeneratedImage[];
}

export interface UsageScanRequest {
  sinceUnix?: number;
  untilUnix?: number;
  since?: string;
  until?: string;
  sessionId?: string;
  limit?: number;
  cursor?: string;
}

/** 单条账本记录的分段 token 构成（对齐 pkg/pluginsdk UsageSpendParts）。 */
export interface UsageSpendParts {
  system?: number;
  instructions?: number;
  skills?: number;
  toolDefs?: number;
  user?: number;
  injected?: number;
  assistant?: number;
  toolResults?: number;
  outputThinking?: number;
  outputReply?: number;
}

/** 单条无损用量账本明细记录（对齐 pkg/pluginsdk UsageSpendRecord）。 */
export interface UsageSpendRecord {
  id: number;
  sessionId?: string;
  createdAtMs: number;
  provider?: string;
  model?: string;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens?: number;
  cacheWriteTokens?: number;
  costUsd?: number;
  priced: boolean;
  attemptOutput?: number;
  streamMs?: number;
  firstTokenMs?: number;
  durationMs?: number;
  thinkingMs?: number;
  prompt?: number;
  parts?: UsageSpendParts;
  turns?: number;
  tools?: number;
  toolErrors?: number;
  toolMs?: number;
  missTokens?: number;
  missCost?: number;
  missCause?: string;
}

export interface UsageScanResult {
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens?: number;
  cacheWriteTokens?: number;
  requests: number;
  totalCost?: number;
  entries?: number | unknown[];
  records?: UsageSpendRecord[];
  nextCursor?: string;
  breakdown?: unknown;
}

export interface MediaSaveRequest {
  name?: string;
  mimeType: string;
  dataBase64: string;
}

export interface MediaObject {
  uri: string;
  mimeType?: string;
  dataBase64?: string;
  size?: number;
}

/** v2.1 外部对话引擎协议类型（engine.*）。 */
export interface EngineThinkingOption {
  id: string;
  label?: string;
  isDefault?: boolean;
}

export interface EngineModel {
  engineId: string;
  modelId: string;
  name?: string;
  contextWindow?: number;
  maxOutputTokens?: number;
  supportsThinking?: boolean;
  supportsImages?: boolean;
  supportsTools?: boolean;
  thinkingOptions?: EngineThinkingOption[];
}

export interface EngineSlashCommand {
  engineId?: string;
  name: string;
  description?: string;
  argumentHint?: string;
}

export interface EngineModelsRequest {
  engineId?: string;
}

export interface EngineModelsResponse {
  models: EngineModel[];
  commands?: EngineSlashCommand[];
}

export interface EngineMCPServer {
  name: string;
  url: string;
  headers?: Record<string, string>;
}

export const ENGINE_TURN_ACTIONS = ["compact", "title"] as const;

export type EngineTurnAction = "" | "compact" | "title";
const ENGINE_TURN_ACTION_SET: ReadonlySet<string> = new Set<string>(ENGINE_TURN_ACTIONS);

export function isValidEngineTurnAction(action: string): action is EngineTurnAction {
  return action === "" || ENGINE_TURN_ACTION_SET.has(action);
}

export interface EngineTurnRequest {
  turnId: string;
  sessionId: string;
  engineId: string;
  modelId: string;
  text: string;
  displayText?: string;
  cwd?: string;
  permissionMode?: string;
  readOnly?: boolean;
  thinkingEffort?: string;
  continue?: boolean;
  attachments?: MediaRef[];
  systemPromptAppend?: string;
  briefing?: string;
  mcpServers?: EngineMCPServer[];
  action?: EngineTurnAction;
  resetSession?: boolean;
}

export interface EngineTurnSteerRequest {
  turnId: string;
  sessionId: string;
  engineId?: string;
  text: string;
}

export interface EngineTurnSteerResponse {
  accepted: boolean;
  message?: string;
}

export interface EngineTurnCancelBody {
  turnId: string;
  sessionId?: string;
  reason?: string;
}

export const ENGINE_TURN_EVENT_KINDS = [
  "thinking",
  "text",
  "tool_use_start",
  "tool_use_delta",
  "tool_start",
  "tool_output_delta",
  "tool_done",
  "retry",
  "context_estimate",
  "step_start",
  "compaction",
  "session_title",
] as const;

export type EngineTurnEventKind = (typeof ENGINE_TURN_EVENT_KINDS)[number];
const ENGINE_TURN_EVENT_KIND_SET: ReadonlySet<string> = new Set<string>(ENGINE_TURN_EVENT_KINDS);

export function isValidEngineTurnEventKind(kind: string): kind is EngineTurnEventKind {
  return ENGINE_TURN_EVENT_KIND_SET.has(kind);
}

export interface EngineTurnEvent {
  turnId: string;
  sessionId?: string;
  kind: EngineTurnEventKind;
  text?: string;
  toolCallId?: string;
  toolName?: string;
  toolInput?: Record<string, unknown>;
  toolOutput?: string;
  isError?: boolean;
  attempt?: number;
  maxAttempts?: number;
  retryAfterMs?: number;
  usedTokens?: number;
  windowTokens?: number;
  diffPath?: string;
  diffOld?: string;
  diffNew?: string;
}

export const ENGINE_STOP_REASONS = [
  "done",
  "aborted",
  "error",
  "max_turns",
  "stalled",
] as const;

export type EngineStopReason = (typeof ENGINE_STOP_REASONS)[number];
const ENGINE_STOP_REASON_SET: ReadonlySet<string> = new Set<string>(ENGINE_STOP_REASONS);

export function isValidEngineStopReason(reason: string): reason is EngineStopReason {
  return ENGINE_STOP_REASON_SET.has(reason);
}

export interface EngineTurnResult {
  stopReason: EngineStopReason;
  errorMessage?: string;
  text?: string;
  thinking?: string;
  inputTokens?: number;
  outputTokens?: number;
  cacheReadTokens?: number;
  cacheWriteTokens?: number;
}

/** v2.1 长生命周期受控子进程 stdio 协议类型（process.stdio / process.stdio_event）。 */
export type ProcessStdioEventKind = "stdout" | "stderr" | "exit" | "error";

export interface ProcessStdioEvent {
  procId: string;
  kind: ProcessStdioEventKind;
  dataBase64?: string;
  text?: string;
  exitCode?: number;
  signal?: string;
  message?: string;
}

export interface ProcessStdioResolveRequest {
  binary: string;
  overridePath?: string;
}

export interface ProcessStdioResolveResponse {
  found: boolean;
  path?: string;
  fingerprint?: string;
  sshEnvVar?: string;
  platform?: string;
  protectedDirs?: string[];
}

export interface ProcessStdioSpawnRequest {
  binary: string;
  overridePath?: string;
  args?: string[];
  cwd?: string;
  cwdMode?: string;
  env?: Record<string, string>;
  stripEnv?: string[];
  sandboxMode?: string;
  allowWriteDirs?: string[];
  tempDir?: boolean;
  tempDirEnvKey?: string;
}

export interface ProcessStdioSpawnResponse {
  procId: string;
  pid: number;
  resolvedCwd: string;
  tempDir?: string;
}

export interface ProcessStdioWriteRequest {
  procId: string;
  dataBase64: string;
}

export interface ProcessStdioWriteResponse {
  bytesWritten: number;
}

export interface ProcessStdioCloseStdinRequest {
  procId: string;
}

export interface ProcessStdioCloseStdinResponse {
  ok: boolean;
}

export interface ProcessStdioKillRequest {
  procId: string;
  force?: boolean;
}

export interface ProcessStdioKillResponse {
  ok: boolean;
  exited: boolean;
  exitCode?: number;
}

const REQUEST_ID_RE = /^([hp]):([1-9][0-9]*)$/;
const PLUGIN_ID_RE = /^[a-z][a-z0-9-]*(?:\.[a-z][a-z0-9-]*)+$/;
const SEMVER_RE = /^(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)$/;
const LOCAL_NAME_RE = /^[a-z][a-z0-9_]{0,31}$/;
const TAG_NAME_RE = /^[a-z][a-z0-9_-]{0,31}$/;
const WHITESPACE_OR_CONTROL_RE = /[\x00-\x1f\x7f\p{Cc}\s]/u;
const MAX_ENGINE_SLASH_COMMAND_NAME_LEN = 64;
const MAX_ENGINE_SLASH_COMMAND_DESC_LEN = 256;
const MAX_ENGINE_SLASH_COMMAND_HINT_LEN = 128;
const ALLOWED_BINARY_NAME_RE = /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/;
const FORBIDDEN_BINARY_NAMES: ReadonlySet<string> = new Set([
  "sh",
  "bash",
  "zsh",
  "fish",
  "dash",
  "ksh",
  "csh",
  "tcsh",
  "cmd",
  "cmd.exe",
  "powershell",
  "powershell.exe",
  "pwsh",
  "pwsh.exe",
  "osascript",
  "wscript",
  "wscript.exe",
  "cscript",
  "cscript.exe",
]);
const LOWER_HEX_64_RE = /^[0-9a-f]{64}$/;
const LOWER_HEX_32_RE = /^[0-9a-f]{32}$/;

export function isValidPluginId(id: string): boolean {
  return id.length >= 3 && id.length <= 96 && PLUGIN_ID_RE.test(id) && !id.includes("--") && !id.endsWith("-");
}

export function isValidSemver(version: string): boolean {
  return version.length > 0 && version.length <= 35 && SEMVER_RE.test(version);
}

export function isValidLocalName(name: string): boolean {
  return LOCAL_NAME_RE.test(name);
}

export function isValidTagName(name: string): boolean {
  return typeof name === "string" && TAG_NAME_RE.test(name);
}

function hasLoneSurrogate(s: string): boolean {
  for (const ch of s) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp >= 0xd800 && cp <= 0xdfff) {
      return true;
    }
  }
  return false;
}

/** 校验展示文本不含控制字符/孤立代理项，且 Unicode 码点数位于 [minRunes, maxRunes] 闭区间。 */
export function isValidDisplayText(s: string, minRunes: number, maxRunes: number): boolean {
  if (typeof s !== "string") return false;
  let count = 0;
  for (const ch of s) {
    const cp = ch.codePointAt(0) ?? 0;
    if (
      cp < 0x20 ||
      cp === 0x7f ||
      (cp >= 0x80 && cp <= 0x9f) ||
      (cp >= 0xd800 && cp <= 0xdfff)
    ) {
      return false;
    }
    count++;
    if (count > maxRunes) {
      return false;
    }
  }
  return count >= minRunes;
}

/** 清理展示文本中的控制字符与孤立代理项并按 Unicode 码点安全裁剪上限。 */
export function sanitizeDisplayText(text: string, maxRunes: number): string {
  if (typeof text !== "string" || !text || maxRunes <= 0) return "";
  const out: string[] = [];
  let count = 0;
  for (const ch of text) {
    if (count >= maxRunes) break;
    const cp = ch.codePointAt(0) ?? 0;
    if (cp >= 0xd800 && cp <= 0xdfff) {
      continue;
    }
    if (cp < 0x20 || cp === 0x7f || (cp >= 0x80 && cp <= 0x9f)) {
      if (cp === 0x0a || cp === 0x0d || cp === 0x09) {
        out.push(" ");
        count++;
      }
      continue;
    }
    out.push(ch);
    count++;
  }
  return out.join("").trim();
}

/** 校验引擎斜杠命令名（1..64 码点，禁止空白字符与控制字符，对齐 pkg/pluginapi）。 */
export function isValidEngineSlashCommandName(name: string): boolean {
  if (!isValidDisplayText(name, 1, MAX_ENGINE_SLASH_COMMAND_NAME_LEN)) {
    return false;
  }
  return !WHITESPACE_OR_CONTROL_RE.test(name);
}

/** 严格校验单条 engine.models 斜杠命令元数据（对齐 pkg/pluginapi DecodeEngineModelsResponse）。 */
export function validateEngineSlashCommand(item: unknown): void {
  if (!isPlainObject(item)) {
    throw new PluginError("invalid_result", "invalid engine.models slash command entry");
  }
  for (const key of Object.keys(item)) {
    if (key !== "engineId" && key !== "name" && key !== "description" && key !== "argumentHint") {
      throw new PluginError("invalid_result", `unknown engine.models slash command field: ${key}`);
    }
  }
  if (typeof item.name !== "string" || !isValidEngineSlashCommandName(item.name)) {
    throw new PluginError("invalid_result", "invalid engine.models slash command name");
  }
  if (item.engineId !== undefined) {
    if (typeof item.engineId !== "string" || (item.engineId !== "" && !isValidTagName(item.engineId))) {
      throw new PluginError("invalid_result", "invalid engine.models slash command engineId");
    }
  }
  if (item.description !== undefined) {
    if (
      typeof item.description !== "string" ||
      (item.description !== "" && !isValidDisplayText(item.description, 1, MAX_ENGINE_SLASH_COMMAND_DESC_LEN))
    ) {
      throw new PluginError("invalid_result", "invalid engine.models slash command description");
    }
  }
  if (item.argumentHint !== undefined) {
    if (
      typeof item.argumentHint !== "string" ||
      (item.argumentHint !== "" && !isValidDisplayText(item.argumentHint, 1, MAX_ENGINE_SLASH_COMMAND_HINT_LEN))
    ) {
      throw new PluginError("invalid_result", "invalid engine.models slash command argumentHint");
    }
  }
}

/** 校验 engine.turn_event 的 diffPath/diffOld/diffNew 尺寸与空字节边界（对齐 pkg/pluginapi DecodeEngineTurnEvent）。 */
export function validateEngineTurnEventDiff(event: {
  diffPath?: unknown;
  diffOld?: unknown;
  diffNew?: unknown;
}): void {
  if (event.diffPath !== undefined) {
    if (
      typeof event.diffPath !== "string" ||
      event.diffPath.includes("\0") ||
      Buffer.byteLength(event.diffPath, "utf8") > MAX_ENGINE_DIFF_PATH_BYTES
    ) {
      throw new PluginError("invalid_argument", "invalid engine.turn_event diffPath");
    }
  }
  if (event.diffOld !== undefined) {
    if (
      typeof event.diffOld !== "string" ||
      Buffer.byteLength(event.diffOld, "utf8") > MAX_ENGINE_DIFF_BYTES
    ) {
      throw new PluginError("invalid_argument", "engine.turn_event diffOld exceeds 256 KiB limit");
    }
  }
  if (event.diffNew !== undefined) {
    if (
      typeof event.diffNew !== "string" ||
      Buffer.byteLength(event.diffNew, "utf8") > MAX_ENGINE_DIFF_BYTES
    ) {
      throw new PluginError("invalid_argument", "engine.turn_event diffNew exceeds 256 KiB limit");
    }
  }
}

/** 严格校验 human.request 的可选外部操作链接（仅允许无凭证 https:// 且 ≤ 2048 字节）与按钮文案（1..80 字符）。 */
export function validateAskHumanAction(actionUrl?: string, actionLabel?: string): void {
  if (actionUrl !== undefined) {
    if (typeof actionUrl !== "string") {
      throw new PluginError("invalid_argument", "invalid human.request actionUrl");
    }
    if (actionUrl.length > 0) {
      if (
        Buffer.byteLength(actionUrl, "utf8") > MAX_ASK_HUMAN_ACTION_URL_LEN ||
        !actionUrl.startsWith("https://") ||
        hasLoneSurrogate(actionUrl) ||
        WHITESPACE_OR_CONTROL_RE.test(actionUrl)
      ) {
        throw new PluginError("invalid_argument", "invalid human.request actionUrl");
      }
      // WHATWG URL 会静默吞掉 `https://@host` 空 userinfo 与 `https:///path` 空 host，须先按 authority 严格拦截。
      const rest = actionUrl.slice("https://".length);
      const authEnd = rest.search(/[/?#]/);
      const authority = authEnd === -1 ? rest : rest.slice(0, authEnd);
      if (authority.length === 0 || authority.includes("@") || authority.includes("\\")) {
        throw new PluginError("invalid_argument", "invalid human.request actionUrl");
      }
      let parsed: URL;
      try {
        parsed = new URL(actionUrl);
      } catch {
        throw new PluginError("invalid_argument", "invalid human.request actionUrl");
      }
      if (
        parsed.protocol !== "https:" ||
        !parsed.hostname ||
        parsed.username !== "" ||
        parsed.password !== ""
      ) {
        throw new PluginError("invalid_argument", "invalid human.request actionUrl");
      }
    }
  }
  if (actionLabel !== undefined) {
    if (typeof actionLabel !== "string") {
      throw new PluginError("invalid_argument", "invalid human.request actionLabel");
    }
    if (actionLabel.length > 0) {
      if (
        !isValidDisplayText(actionLabel, 1, MAX_ASK_HUMAN_ACTION_LABEL_LEN) ||
        actionLabel.trim().length === 0
      ) {
        throw new PluginError("invalid_argument", "invalid human.request actionLabel");
      }
    }
  }
}

/** 校验 `process.stdio` 白名单可执行文件名，拒绝路径段、尾部点号及常见交互式 shell/脚本解释器。 */
export function isValidAllowedBinaryName(name: string): boolean {
  if (typeof name !== "string" || !ALLOWED_BINARY_NAME_RE.test(name)) {
    return false;
  }
  if (name.includes("..") || name.endsWith(".")) {
    return false;
  }
  return !FORBIDDEN_BINARY_NAMES.has(name.toLowerCase());
}

export function isLowerHex64(s: string): boolean {
  return LOWER_HEX_64_RE.test(s);
}

export function isLowerHex32(s: string): boolean {
  return LOWER_HEX_32_RE.test(s);
}

/** 校验可选实例挂载序号 mountSeq 是否为 1..Number.MAX_SAFE_INTEGER 范围内的正安全整数。 */
export function isValidMountSeq(v: unknown): v is number {
  return typeof v === "number" && Number.isSafeInteger(v) && v >= 1;
}

export function parseRequestId(id: string): { prefix: "h" | "p"; seq: number } | null {
  const m = REQUEST_ID_RE.exec(id);
  if (!m) return null;
  const seq = Number(m[2]);
  if (!Number.isSafeInteger(seq) || seq < 1) return null;
  return { prefix: m[1] as "h" | "p", seq };
}

export function formatRequestId(prefix: "h" | "p", seq: number): string {
  if (!Number.isSafeInteger(seq) || seq < 1) {
    throw new PluginError("protocol_error", "request sequence must be a positive safe integer");
  }
  return `${prefix}:${seq}`;
}

export function negotiateVersion(host: VersionRange, peer: VersionRange): Version {
  if (
    host.major !== PROTOCOL_VERSION ||
    peer.major !== PROTOCOL_VERSION ||
    host.minMinor > host.maxMinor ||
    peer.minMinor > peer.maxMinor
  ) {
    throw new PluginError("incompatible", "invalid v2 API version range");
  }
  const low = Math.max(host.minMinor, peer.minMinor);
  const high = Math.min(host.maxMinor, peer.maxMinor);
  if (low > high) {
    throw new PluginError("incompatible", "no overlapping v2 minor version");
  }
  return { major: PROTOCOL_VERSION, minor: high };
}

export function isPlainObject(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

export function checkJsonDepth(value: unknown, maxDepth: number = MAX_JSON_DEPTH): boolean {
  const walk = (node: unknown, depth: number): boolean => {
    if (depth > maxDepth) return false;
    if (Array.isArray(node)) {
      for (const item of node) {
        if (!walk(item, depth + 1)) return false;
      }
      return true;
    }
    if (isPlainObject(node)) {
      for (const key of Object.keys(node)) {
        if (!walk(node[key], depth + 1)) return false;
      }
      return true;
    }
    return true;
  };
  return walk(value, 0);
}

/** 校验并编码单个 v2 信封为紧凑单行 UTF-8 JSON + LF 字节缓冲（严格 ≤ 1 MiB）。 */
export function encodeFrame(env: Envelope): Buffer {
  validateEnvelopeShape(env);
  if (!checkJsonDepth(env, MAX_JSON_DEPTH)) {
    throw new PluginError("protocol_error", `frame JSON depth exceeds ${MAX_JSON_DEPTH}`);
  }
  const json = JSON.stringify(env);
  if (json.includes("\n") || json.includes("\r")) {
    throw new PluginError("protocol_error", "encoded frame must be a single line");
  }
  const bodyBuf = Buffer.from(json, "utf8");
  if (bodyBuf.byteLength > MAX_FRAME_BYTES) {
    throw new PluginError("protocol_error", "encoded frame exceeds 1 MiB limit");
  }
  return Buffer.concat([bodyBuf, Buffer.from([0x0a])]);
}

/** 严格解析单行 UTF-8 JSON（不含末尾 LF）为 v2 Envelope。 */
export function decodeFrame(line: Buffer | string): Envelope {
  const buf = typeof line === "string" ? Buffer.from(line, "utf8") : line;
  if (buf.byteLength === 0) {
    throw new PluginError("protocol_error", "empty frame");
  }
  if (buf.byteLength > MAX_FRAME_BYTES) {
    throw new PluginError("protocol_error", "frame exceeds 1 MiB limit");
  }
  if (buf.includes(0x0a) || buf.includes(0x0d)) {
    throw new PluginError("protocol_error", "frame must be a single LF-terminated line");
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(buf.toString("utf8"));
  } catch {
    throw new PluginError("protocol_error", "malformed JSON frame");
  }
  if (!isPlainObject(parsed)) {
    throw new PluginError("protocol_error", "frame must be a JSON object");
  }
  if (!checkJsonDepth(parsed, MAX_JSON_DEPTH)) {
    throw new PluginError("protocol_error", `frame JSON depth exceeds ${MAX_JSON_DEPTH}`);
  }
  validateEnvelopeShape(parsed);
  return parsed as unknown as Envelope;
}

const ALLOWED_ENVELOPE_KEYS = new Set(["v", "kind", "id", "op", "timeoutMs", "ok", "body", "error"]);

function validateEnvelopeShape(raw: unknown): void {
  if (!isPlainObject(raw)) {
    throw new PluginError("protocol_error", "envelope must be a JSON object");
  }
  for (const key of Object.keys(raw)) {
    if (!ALLOWED_ENVELOPE_KEYS.has(key)) {
      throw new PluginError("protocol_error", `unknown envelope field: ${key}`);
    }
    if (raw[key] === null) {
      throw new PluginError("protocol_error", `envelope field ${key} must not be null`);
    }
  }
  if (raw.v !== PROTOCOL_VERSION) {
    throw new PluginError("protocol_error", "envelope v must be integer 2");
  }
  const kind = raw.kind;
  if (kind === "request") {
    if (raw.ok !== undefined || raw.error !== undefined) {
      throw new PluginError("protocol_error", "request envelope must not contain ok or error");
    }
    if (typeof raw.id !== "string" || !parseRequestId(raw.id)) {
      throw new PluginError("protocol_error", "invalid request id format");
    }
    if (typeof raw.op !== "string" || raw.op.length === 0 || raw.op.length > 64) {
      throw new PluginError("protocol_error", "request envelope requires valid op");
    }
    if (
      typeof raw.timeoutMs !== "number" ||
      !Number.isInteger(raw.timeoutMs) ||
      raw.timeoutMs < MIN_TIMEOUT_MS ||
      raw.timeoutMs > MAX_TIMEOUT_MS
    ) {
      throw new PluginError("protocol_error", `request timeoutMs must be integer ${MIN_TIMEOUT_MS}..${MAX_TIMEOUT_MS}`);
    }
    if (!isPlainObject(raw.body)) {
      throw new PluginError("protocol_error", "request envelope requires JSON object body");
    }
    return;
  }
  if (kind === "response") {
    if (raw.op !== undefined || raw.timeoutMs !== undefined) {
      throw new PluginError("protocol_error", "response envelope must not contain op or timeoutMs");
    }
    if (typeof raw.id !== "string" || !parseRequestId(raw.id)) {
      throw new PluginError("protocol_error", "invalid response id format");
    }
    if (typeof raw.ok !== "boolean") {
      throw new PluginError("protocol_error", "response envelope requires boolean ok");
    }
    if (raw.ok) {
      if (raw.error !== undefined || !isPlainObject(raw.body)) {
        throw new PluginError("protocol_error", "ok=true response requires object body and forbids error");
      }
    } else {
      if (raw.body !== undefined || !isPlainObject(raw.error)) {
        throw new PluginError("protocol_error", "ok=false response requires error object and forbids body");
      }
      const errObj = raw.error;
      if (
        typeof errObj.code !== "string" ||
        !isValidErrorCode(errObj.code) ||
        typeof errObj.message !== "string" ||
        typeof errObj.retryable !== "boolean" ||
        errObj.retryable !== isRetryableCode(errObj.code)
      ) {
        throw new PluginError("protocol_error", "invalid response error object");
      }
      if (errObj.retryAfterMs !== undefined) {
        if (
          typeof errObj.retryAfterMs !== "number" ||
          !Number.isInteger(errObj.retryAfterMs) ||
          errObj.retryAfterMs < 0 ||
          (!errObj.retryable && errObj.retryAfterMs !== 0)
        ) {
          throw new PluginError("protocol_error", "invalid response error retryAfterMs");
        }
      }
    }
    return;
  }
  if (kind === "notify") {
    if (raw.id !== undefined || raw.timeoutMs !== undefined || raw.ok !== undefined || raw.error !== undefined) {
      throw new PluginError("protocol_error", "notify envelope must not contain id, timeoutMs, ok, or error");
    }
    if (typeof raw.op !== "string" || !isNotifyOp(raw.op)) {
      throw new PluginError("protocol_error", "unsupported notify op");
    }
    if (!isPlainObject(raw.body)) {
      throw new PluginError("protocol_error", "notify envelope requires JSON object body");
    }
    return;
  }
  throw new PluginError("protocol_error", "unknown envelope kind");
}
