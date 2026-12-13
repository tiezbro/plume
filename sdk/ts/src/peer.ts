/**
 * Plume 插件体系宿主原生视图原型（host_native / NativeViewKind）、开始页通用摘要项（StartPaneItem）
 * 与同伴会话互通能力（sessions.peer）的 TypeScript 类型、校验器、客户端及发布辅助。
 * 与 Go 契约包 `pkg/pluginapi`、`pkg/uischema`、`pkg/pluginsdk` 严格 1:1 对齐。
 */

import {
  MAX_GESTURE_TOKEN_LEN,
  PluginError,
  isValidDisplayText,
} from "./protocol.ts";
import type {
  Capability,
  CapabilityResult,
  UINativeDocument,
  UIPublishBody,
  UITone,
} from "./protocol.ts";

/** 可挂载视图槽位允许声明的宿主呈现形态枚举。 */
export const UI_SLOT_PRESENTATIONS = ["html", "host_native"] as const;
export type UISlotPresentation = (typeof UI_SLOT_PRESENTATIONS)[number];
const UI_SLOT_PRESENTATION_SET: ReadonlySet<string> = new Set<string>(UI_SLOT_PRESENTATIONS);

export function isValidUISlotPresentation(v: string): v is UISlotPresentation {
  return UI_SLOT_PRESENTATION_SET.has(v);
}

/** 宿主原生视图渲染器支持的通用视图原型枚举（零 PluginID 硬编码）。 */
export const NATIVE_VIEW_KINDS = [
  "summary_card",
  "diff",
  "gallery",
  "child_session",
  "terminal",
  "web_surface",
  "diff_workspace",
  "media_gallery",
  "terminal_session",
] as const;
export type NativeViewKind = (typeof NATIVE_VIEW_KINDS)[number];
const NATIVE_VIEW_KIND_SET: ReadonlySet<string> = new Set<string>(NATIVE_VIEW_KINDS);

export function isValidNativeViewKind(v: string): v is NativeViewKind {
  return NATIVE_VIEW_KIND_SET.has(v);
}

/** 第一层可挂载视图槽位枚举（支持隔离 HTML 或 host_native 呈现）。 */
export const MOUNTABLE_VIEW_SLOT_KINDS = [
  "page",
  "panel",
  "settings",
  "tool_card",
  "request_card",
  "code_block",
  "document_viewer",
  "agent_delivery",
  "conversation_card",
] as const;
const MOUNTABLE_VIEW_SLOT_SET: ReadonlySet<string> = new Set<string>(MOUNTABLE_VIEW_SLOT_KINDS);

export function isMountableViewSlot(kind: string): boolean {
  return MOUNTABLE_VIEW_SLOT_SET.has(kind);
}

/** 校验 UISlotDecl 的 presentation、nativeView 与 kind/entry 组合约束（对齐 pkg/pluginapi）。 */
export function validateUISlotPresentation(slot: {
  kind: string;
  id: string;
  entry?: string;
  presentation?: string;
  nativeView?: string;
}): void {
  const presentation = slot.presentation ?? "";
  const nativeView = slot.nativeView ?? "";
  const entry = slot.entry ?? "";
  if (presentation !== "" && !isValidUISlotPresentation(presentation)) {
    throw new PluginError("invalid_manifest", `uiSlot "${slot.id}" has invalid presentation "${presentation}"`);
  }
  if (presentation === "host_native") {
    if (!isMountableViewSlot(slot.kind)) {
      throw new PluginError("invalid_manifest", `uiSlot "${slot.id}" (${slot.kind}) does not support host_native presentation`);
    }
    if (!isValidNativeViewKind(nativeView)) {
      throw new PluginError("invalid_manifest", `uiSlot "${slot.id}" (host_native) requires valid nativeView`);
    }
    if (entry !== "") {
      throw new PluginError("invalid_manifest", `uiSlot "${slot.id}" (host_native) must not declare html entry`);
    }
    return;
  }
  if (nativeView !== "") {
    throw new PluginError("invalid_manifest", `uiSlot "${slot.id}" must not declare nativeView without host_native presentation`);
  }
  if (presentation === "html" && !isMountableViewSlot(slot.kind)) {
    throw new PluginError("invalid_manifest", `uiSlot "${slot.id}" (${slot.kind}) does not support html presentation`);
  }
  if (slot.kind === "start_pane_item" && entry !== "") {
    throw new PluginError("invalid_manifest", `uiSlot "${slot.id}" (start_pane_item) must not declare html entry`);
  }
}

export const MAX_START_PANE_PATH_LEN = 256;
const MIN_START_PANE_ORDER = -10_000;
const MAX_START_PANE_ORDER = 10_000;
const MAX_START_PANE_LABEL_RUNES = 128;
const MAX_START_PANE_SUBTITLE_RUNES = 256;
const MAX_START_PANE_SURFACE_ID_BYTES = 128;
const UI_SCHEMA_ID_RE = /^[a-z][a-z0-9_-]{0,63}$/;
const SESSION_REF_RE = /^[A-Za-z0-9._:-]{1,128}$/;
const UI_TONE_SET: ReadonlySet<string> = new Set(["neutral", "info", "success", "warning", "danger"]);

/** 右侧开始页通用制品、任务或摘要条目契约（对齐 pkg/uischema StartPaneItem）。 */
export interface StartPaneItem {
  id: string;
  kind: string;
  title: string;
  subtitle?: string;
  badge?: string;
  icon?: string;
  tone?: UITone;
  targetSlotId?: string;
  targetPath?: string;
  sessionId?: string;
  actionId?: string;
  order?: number;
  updatedAt?: number;
}

/** 校验安全相对路径，拒绝绝对路径、反斜杠、冒号、控制字符、空段与 "."/".." 路径穿越。 */
export function isSafeRelativePath(p: string): boolean {
  if (typeof p !== "string" || p.length === 0 || Buffer.byteLength(p, "utf8") > MAX_START_PANE_PATH_LEN) {
    return false;
  }
  if (p.startsWith("/") || p.endsWith("/") || p.includes("\\") || p.includes(":")) {
    return false;
  }
  for (const ch of p) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp < 0x20 || cp === 0x7f || (cp >= 0xd800 && cp <= 0xdfff)) {
      return false;
    }
  }
  for (const seg of p.split("/")) {
    if (seg === "" || seg === "." || seg === "..") {
      return false;
    }
  }
  return true;
}

/** 严格校验 StartPaneItem 全部字段边界（对齐 pkg/uischema StartPaneItem.Validate）。 */
export function validateStartPaneItem(item: StartPaneItem): void {
  if (!item || typeof item !== "object") {
    throw new PluginError("invalid_argument", "startPaneItem must be an object");
  }
  if (typeof item.id !== "string" || !UI_SCHEMA_ID_RE.test(item.id)) {
    throw new PluginError("invalid_argument", "invalid startPaneItem id");
  }
  if (typeof item.kind !== "string" || !UI_SCHEMA_ID_RE.test(item.kind)) {
    throw new PluginError("invalid_argument", `startPaneItem "${item.id}": invalid kind`);
  }
  if (typeof item.title !== "string" || !isValidDisplayText(item.title, 1, MAX_START_PANE_LABEL_RUNES)) {
    throw new PluginError("invalid_argument", `startPaneItem "${item.id}": invalid title`);
  }
  if (item.subtitle !== undefined && item.subtitle !== "") {
    if (typeof item.subtitle !== "string" || !isValidDisplayText(item.subtitle, 1, MAX_START_PANE_SUBTITLE_RUNES)) {
      throw new PluginError("invalid_argument", `startPaneItem "${item.id}": invalid subtitle`);
    }
  }
  if (item.badge !== undefined && item.badge !== "") {
    if (typeof item.badge !== "string" || !isValidDisplayText(item.badge, 1, MAX_START_PANE_LABEL_RUNES)) {
      throw new PluginError("invalid_argument", `startPaneItem "${item.id}": invalid badge`);
    }
  }
  if (item.icon !== undefined && item.icon !== "") {
    if (typeof item.icon !== "string" || !UI_SCHEMA_ID_RE.test(item.icon)) {
      throw new PluginError("invalid_argument", `startPaneItem "${item.id}": invalid icon`);
    }
  }
  if (item.tone !== undefined && (item.tone as string) !== "") {
    if (typeof item.tone !== "string" || !UI_TONE_SET.has(item.tone)) {
      throw new PluginError("invalid_argument", `startPaneItem "${item.id}": unsupported tone`);
    }
  }
  if (item.targetSlotId !== undefined && item.targetSlotId !== "") {
    if (typeof item.targetSlotId !== "string" || !UI_SCHEMA_ID_RE.test(item.targetSlotId)) {
      throw new PluginError("invalid_argument", `startPaneItem "${item.id}": invalid targetSlotId`);
    }
  }
  if (item.targetPath !== undefined && item.targetPath !== "") {
    if (typeof item.targetPath !== "string" || !isSafeRelativePath(item.targetPath)) {
      throw new PluginError("invalid_argument", `startPaneItem "${item.id}": unsafe targetPath`);
    }
  }
  if (item.sessionId !== undefined && item.sessionId !== "") {
    if (
      typeof item.sessionId !== "string" ||
      item.sessionId.length > MAX_GESTURE_TOKEN_LEN ||
      !SESSION_REF_RE.test(item.sessionId)
    ) {
      throw new PluginError("invalid_argument", `startPaneItem "${item.id}": invalid sessionId`);
    }
  }
  if (item.actionId !== undefined && item.actionId !== "") {
    if (typeof item.actionId !== "string" || !UI_SCHEMA_ID_RE.test(item.actionId)) {
      throw new PluginError("invalid_argument", `startPaneItem "${item.id}": invalid actionId`);
    }
  }
  if (item.order !== undefined) {
    if (
      typeof item.order !== "number" ||
      !Number.isInteger(item.order) ||
      item.order < MIN_START_PANE_ORDER ||
      item.order > MAX_START_PANE_ORDER
    ) {
      throw new PluginError(
        "invalid_argument",
        `startPaneItem "${item.id}": order out of range [${MIN_START_PANE_ORDER}..${MAX_START_PANE_ORDER}]`,
      );
    }
  }
  if (item.updatedAt !== undefined) {
    if (typeof item.updatedAt !== "number" || !Number.isSafeInteger(item.updatedAt) || item.updatedAt < 0) {
      throw new PluginError("invalid_argument", `startPaneItem "${item.id}": invalid updatedAt`);
    }
  }
}

export interface StartPanePublisher {
  publishUI(body: UIPublishBody): Promise<void>;
}

/** 校验并将单条 StartPaneItem 封装为 start_pane_item 文档经 ui.publish 推送给宿主。 */
export async function publishStartPaneItem(
  publisher: StartPanePublisher,
  revision: number,
  item: StartPaneItem,
): Promise<void> {
  if (!publisher || typeof publisher.publishUI !== "function") {
    throw new PluginError("invalid_argument", "publishStartPaneItem requires a publishUI target");
  }
  if (typeof revision !== "number" || !Number.isSafeInteger(revision) || revision < 1) {
    throw new PluginError("invalid_argument", "revision must be an integer in 1..2^53-1");
  }
  validateStartPaneItem(item);

  const normalized: StartPaneItem = {
    id: item.id,
    kind: item.kind,
    title: item.title,
  };
  if (item.subtitle) normalized.subtitle = item.subtitle;
  if (item.badge) normalized.badge = item.badge;
  if (item.icon) normalized.icon = item.icon;
  if (item.tone) normalized.tone = item.tone;
  if (item.targetSlotId) normalized.targetSlotId = item.targetSlotId;
  if (item.targetPath) normalized.targetPath = item.targetPath;
  if (item.sessionId) normalized.sessionId = item.sessionId;
  if (item.actionId) normalized.actionId = item.actionId;
  if (item.order !== undefined && item.order !== 0) normalized.order = item.order;
  if (item.updatedAt !== undefined && item.updatedAt !== 0) normalized.updatedAt = item.updatedAt;

  const doc: UINativeDocument = {
    schemaVersion: 2,
    slot: "start_pane_item",
    id: normalized.id,
    title: normalized.title,
    startPaneItem: normalized,
  };
  if (normalized.subtitle) doc.subtitle = normalized.subtitle;
  if (normalized.order !== undefined) doc.priority = normalized.order;
  if (normalized.badge) doc.badge = normalized.badge;
  if (normalized.icon) doc.icon = normalized.icon;

  const surfaceId = normalized.sessionId
    ? `session:${normalized.sessionId}:${normalized.id}`
    : normalized.id;
  if (Buffer.byteLength(surfaceId, "utf8") > MAX_START_PANE_SURFACE_ID_BYTES) {
    throw new PluginError("invalid_argument", "start_pane_item surfaceId exceeds 128 bytes");
  }

  await publisher.publishUI({
    surfaceId,
    slotId: "start_pane_item",
    revision,
    document: doc,
  });
}

/** 同伴会话互通能力（sessions.peer）强类型载荷定义（对齐 pkg/pluginapi/native_and_peer.go）。 */
export interface PeerSelfContext {
  sessionId: string;
  address?: string;
  name?: string;
  title?: string;
  originId?: string;
  originAddress?: string;
  originTitle?: string;
  reportBack?: boolean;
  callIn?: string;
  worktreeBranch?: string;
}

export interface PeerSessionInfo {
  id: string;
  address: string;
  name?: string;
  title?: string;
  linked?: boolean;
  status: string;
  statusLabel?: string;
  waitingReason?: string;
  currentTodo?: string;
  projectId?: string;
  cwd?: string;
  updatedAtUnix?: number;
}

export interface PeerListRequest {
  linked?: boolean;
  offset?: number;
  limit?: number;
  query?: string;
}

export interface PeerListResponse {
  self: PeerSelfContext;
  items: PeerSessionInfo[];
  total: number;
  offset: number;
  limit: number;
  hasMore: boolean;
}

export interface PeerReadRequest {
  to: string;
  start?: string;
  offset?: number;
  limit?: number;
  maxChars?: number;
  query?: string;
}

export interface PeerReadMessage {
  seq: number;
  role: string;
  text: string;
  createdAtUnix?: number;
  truncated?: boolean;
}

export interface PeerReadResponse {
  sessionId: string;
  address?: string;
  label?: string;
  title?: string;
  start: string;
  offset: number;
  returned: number;
  totalMatched: number;
  totalMessages: number;
  hasMore: boolean;
  nextOffset?: number;
  messages: PeerReadMessage[];
  formatted?: string;
}

export interface PeerSendRequest {
  to: string;
  message: string;
}

export interface PeerSendResponse {
  letterId: string;
  fromSession: string;
  toSession: string;
  toAddress?: string;
  toLabel?: string;
  toName?: string;
  preview?: string;
  fate: string;
  reason?: string;
  sentAtUnix?: number;
}

export interface PeerReceiptsRequest {
  sessionId?: string;
  letterIds?: string[];
  limit?: number;
}

export interface PeerReceipt {
  letterId: string;
  fromSession: string;
  toSession: string;
  toLabel?: string;
  toName?: string;
  preview?: string;
  fate: string;
  reason?: string;
  updatedAtUnix?: number;
}

export interface PeerReceiptsResponse {
  receipts: PeerReceipt[];
}

/** 封装同伴会话互通能力（sessions.peer）的类型化客户端接口。 */
export interface PeerSessionsClient {
  list(req?: PeerListRequest): Promise<PeerListResponse>;
  read(req: PeerReadRequest): Promise<PeerReadResponse>;
  send(req: PeerSendRequest): Promise<PeerSendResponse>;
  receipts(req?: PeerReceiptsRequest): Promise<PeerReceiptsResponse>;
}

export type CapabilityCaller = (
  capability: Capability,
  action: string,
  payload?: Record<string, unknown>,
) => Promise<CapabilityResult>;

/** 基于受控能力调用函数构造 PeerSessionsClient 实例。 */
export function createPeerSessionsClient(callCapability: CapabilityCaller): PeerSessionsClient {
  return {
    list: async (req: PeerListRequest = {}): Promise<PeerListResponse> => {
      const res = await callCapability("sessions.peer", "list", req as unknown as Record<string, unknown>);
      return (res.data ?? {}) as PeerListResponse;
    },
    read: async (req: PeerReadRequest): Promise<PeerReadResponse> => {
      if (!req || typeof req.to !== "string" || req.to.trim() === "") {
        throw new PluginError("invalid_argument", "sessions.peer read requires non-empty to");
      }
      const res = await callCapability("sessions.peer", "read", req as unknown as Record<string, unknown>);
      return (res.data ?? {}) as PeerReadResponse;
    },
    send: async (req: PeerSendRequest): Promise<PeerSendResponse> => {
      if (
        !req ||
        typeof req.to !== "string" ||
        req.to.trim() === "" ||
        typeof req.message !== "string" ||
        req.message.trim() === ""
      ) {
        throw new PluginError("invalid_argument", "sessions.peer send requires non-empty to and message");
      }
      const res = await callCapability("sessions.peer", "send", req as unknown as Record<string, unknown>);
      return (res.data ?? {}) as PeerSendResponse;
    },
    receipts: async (req: PeerReceiptsRequest = {}): Promise<PeerReceiptsResponse> => {
      const res = await callCapability("sessions.peer", "receipts", req as unknown as Record<string, unknown>);
      return (res.data ?? {}) as PeerReceiptsResponse;
    },
  };
}
