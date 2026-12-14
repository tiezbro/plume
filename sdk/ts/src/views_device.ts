/**
 * Plume 通用宿主原生视图原型（diff_workspace / media_gallery）ui.rpc 强类型契约、
 * media.rw 元数据列表 DTO、分页与安全边界校验器、RPC 分发器及客户端辅助。
 * 与 Go 契约包 `pkg/pluginapi/views_device.go` 及 `pkg/pluginsdk/clients_views_device.go` 严格 1:1 对齐。
 */

import { MAX_PAYLOAD_BYTES, PluginError, isValidDisplayText } from "./protocol.ts";
import type { HostAction, UIRPCRequest } from "./protocol.ts";
import { isSafeRelativePath } from "./peer.ts";
import type { CapabilityCaller } from "./peer.ts";

export const NATIVE_VIEW_DIFF_WORKSPACE = "diff_workspace" as const;
export const NATIVE_VIEW_MEDIA_GALLERY = "media_gallery" as const;
export const DIFF_WORKSPACE_RPC_LIST = "diff_workspace.list" as const;
export const DIFF_WORKSPACE_RPC_DETAIL = "diff_workspace.detail" as const;
export const DIFF_WORKSPACE_RPC_PATCH = "diff_workspace.patch" as const;
export const DIFF_WORKSPACE_RPC_ACTION = "diff_workspace.action" as const;
export const MEDIA_GALLERY_RPC_LIST = "media_gallery.list" as const;
export const MEDIA_GALLERY_RPC_DETAIL = "media_gallery.detail" as const;
export const MEDIA_GALLERY_RPC_ACTION = "media_gallery.action" as const;

export const DEFAULT_VIEW_LIST_LIMIT = 50;
export const MAX_VIEW_LIST_LIMIT = 200;
export const MAX_VIEW_PATH_BYTES = 512;
export const MAX_VIEW_URL_LEN = 2048;
export const MAX_DIFF_WORKSPACE_FILES = 500;
export const MAX_DIFF_WORKSPACE_PATCH_BYTES = 192 * 1024;
export const MAX_ATTACH_MEDIA_REFS = 16;
export const MAX_VIEW_ACTIONS = 32;
export const MAX_VIEW_BADGES = 16;
export const MAX_VIEW_META_ENTRIES = 32;
export const MAX_VIEW_TEXT_BYTES = 64 * 1024;
export const MAX_VIEW_SHORT_TEXT_RUNES = 256;
export const MAX_VIEW_TITLE_RUNES = 512;
const MAX_VIEW_ID_BYTES = 128;

export interface DiffWorkspaceBadge { text: string; tone?: string; icon?: string; }
export interface DiffWorkspaceAction {
  id: string; label: string; icon?: string; tone?: string; style?: string;
  disabled?: boolean; confirm?: string; requiresBody?: boolean;
}
export interface DiffWorkspaceItem {
  id: string; title: string; subtitle?: string; repo?: string; number?: number;
  state?: string; author?: string; avatarUrl?: string; branchHead?: string; branchBase?: string;
  draft?: boolean; unread?: boolean; updatedAtUnix?: number; added?: number; removed?: number;
  changedFiles?: number; badges?: DiffWorkspaceBadge[]; url?: string; untrusted?: boolean;
  meta?: Record<string, string>;
}
export interface DiffWorkspaceListRequest {
  filter?: string; state?: string; repo?: string; query?: string; cursor?: string;
  offset?: number; limit?: number; refresh?: boolean;
}
export interface DiffWorkspaceListResponse {
  items: DiffWorkspaceItem[]; total: number; offset: number; limit: number; hasMore: boolean;
  nextCursor?: string; unread?: number; filters?: string[]; emptyHint?: string;
}
export interface DiffWorkspaceFile {
  path: string; oldPath?: string; status?: string; added?: number; removed?: number;
  binary?: boolean; tooLarge?: boolean; patchRef?: string; version?: string; inlinePatch?: string;
}
export interface DiffWorkspaceComment {
  id: string; author?: string; avatarUrl?: string; body: string; path?: string;
  line?: number; side?: string; createdAtUnix?: number; resolved?: boolean; untrusted?: boolean;
}
export interface DiffWorkspaceCheck {
  name: string; status: string; conclusion?: string; summary?: string; url?: string;
}
export interface DiffWorkspaceDetailRequest { itemId: string; refresh?: boolean; }
export interface DiffWorkspaceDetailResponse {
  item: DiffWorkspaceItem; body?: string; untrusted?: boolean; files: DiffWorkspaceFile[];
  totalFiles: number; truncatedFiles?: boolean; comments?: DiffWorkspaceComment[];
  checks?: DiffWorkspaceCheck[]; actions?: DiffWorkspaceAction[];
}
export interface DiffWorkspacePatchRequest {
  itemId: string; filePath: string; patchRef?: string; version?: string;
}
export interface DiffWorkspacePatchResponse {
  itemId: string; filePath: string; patchRef?: string; version?: string; patch?: string;
  oldText?: string; newText?: string; binary?: boolean; truncated?: boolean; byteSize?: number;
}
export interface DiffWorkspaceActionRequest {
  itemId: string; actionId: string; filePath?: string; line?: number;
  body?: string; params?: Record<string, string>;
}
export interface DiffWorkspaceActionResponse {
  ok: boolean; message?: string; refreshList?: boolean; refreshDetail?: boolean; unread?: boolean;
  promptText?: string; openUrl?: string; openSessionId?: string; draftText?: string; attachMediaRefs?: string[];
}

export interface MediaGalleryAction {
  id: string; label: string; icon?: string; tone?: string; disabled?: boolean;
}
export interface MediaGalleryLineageEdge { parentId: string; childId: string; relation?: string; }
export interface MediaGalleryItem {
  id: string; mediaRef: string; thumbRef?: string; mime?: string; width?: number; height?: number;
  title?: string; prompt?: string; model?: string; aspectRatio?: string; sessionId?: string;
  sessionTitle?: string; createdAtUnix?: number; batchIndex?: number; kind?: string;
  familySize?: number; parentIds?: string[]; childIds?: string[]; actions?: MediaGalleryAction[];
}
export interface MediaGalleryListRequest {
  sessionId?: string; kind?: string; query?: string; cursor?: string;
  offset?: number; limit?: number; refresh?: boolean;
}
export interface MediaGalleryListResponse {
  items: MediaGalleryItem[]; total: number; offset: number; limit: number;
  hasMore: boolean; nextCursor?: string; emptyLibrary?: boolean;
}
export interface MediaGalleryDetailRequest { itemId: string; }
export interface MediaGalleryDetailResponse {
  item: MediaGalleryItem; family?: MediaGalleryItem[];
  edges?: MediaGalleryLineageEdge[]; actions?: MediaGalleryAction[];
}
export interface MediaGalleryActionRequest {
  itemId: string; actionId: string; params?: Record<string, string>;
}
export interface MediaGalleryActionResponse {
  ok: boolean; message?: string; selectItemId?: string; refresh?: boolean; attachMediaRefs?: string[];
  draftText?: string; copyMediaRef?: string; annotateMediaRef?: string; openSessionId?: string;
}
export interface MediaMetaItem {
  mediaRef: string; thumbRef?: string; sessionId?: string; mime?: string;
  size?: number; width?: number; height?: number; updatedAtUnix?: number;
}
export interface MediaListMetaRequest { sessionId?: string; offset?: number; limit?: number; }
export interface MediaListMetaResponse {
  sessionId?: string; items: MediaMetaItem[]; total: number; offset: number; limit: number; hasMore: boolean;
}

const VIEW_TONE_SET = new Set(["", "neutral", "info", "success", "warning", "danger"]);
const ACTION_STYLE_SET = new Set(["", "primary", "secondary", "ghost", "danger"]);

/** 校验 media:// 引用是否安全（对齐 pkg/pluginapi.IsSafeMediaRef）。 */
export function isSafeMediaRef(ref: string): boolean {
  return typeof ref === "string" && ref.startsWith("media://") && isSafeRelativePath(ref.slice(8));
}

/** 校验视图中展示的仓库相对文件路径是否安全（对齐 pkg/pluginapi.IsSafeViewFilePath）。 */
export function isSafeViewFilePath(p: string): boolean {
  if (typeof p !== "string" || p.length === 0 || p.startsWith("/") || p.endsWith("/") || p.includes("\\") || p.includes(":")) return false;
  if (!validViewChars(p, MAX_VIEW_PATH_BYTES, false)) return false;
  return p.split("/").every((seg) => seg !== "" && seg !== "." && seg !== "..");
}

/** 校验外部展示或跳转链接仅允许无凭证 http:// 或 https://（对齐 pkg/pluginapi.IsSafeHTTPURL）。 */
export function isSafeHTTPURL(raw: string): boolean {
  if (typeof raw !== "string" || raw.length === 0 || !validViewChars(raw, MAX_VIEW_URL_LEN, false) || raw.includes(" ")) return false;
  const rest = raw.startsWith("https://") ? raw.slice(8) : raw.startsWith("http://") ? raw.slice(7) : "";
  if (rest === "") return false;
  const idx = rest.search(/[/?#]/);
  const auth = idx === -1 ? rest : rest.slice(0, idx);
  if (auth.length === 0 || auth.includes("@") || auth.includes("\\")) return false;
  try {
    const u = new URL(raw);
    return (u.protocol === "http:" || u.protocol === "https:") && u.hostname.length > 0 && u.username === "" && u.password === "";
  } catch {
    return false;
  }
}

/** 校验分页参数范围（offset >= 0，limit ∈ [0, MAX_VIEW_LIST_LIMIT]）。 */
export function validateViewPage(offset?: number, limit?: number): void {
  if (offset !== undefined && (typeof offset !== "number" || !Number.isSafeInteger(offset) || offset < 0)) {
    throw new PluginError("invalid_argument", "offset must be non-negative");
  }
  if (limit !== undefined && (typeof limit !== "number" || !Number.isSafeInteger(limit) || limit < 0 || limit > MAX_VIEW_LIST_LIMIT)) {
    throw new PluginError("invalid_argument", `limit must be in 0..${MAX_VIEW_LIST_LIMIT}`);
  }
}

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);
const isOpaqueId = (v: unknown): v is string =>
  typeof v === "string" && Buffer.byteLength(v, "utf8") <= MAX_VIEW_ID_BYTES && isValidDisplayText(v, 1, MAX_VIEW_ID_BYTES);

function validViewChars(s: unknown, maxBytes: number, allowCRLF: boolean): s is string {
  if (typeof s !== "string" || Buffer.byteLength(s, "utf8") > maxBytes) return false;
  for (const ch of s) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp === 0x7f || (cp >= 0x80 && cp <= 0x9f) || (cp >= 0xd800 && cp <= 0xdfff)) return false;
    if (cp < 0x20 && (!allowCRLF || (cp !== 0x0a && cp !== 0x0d && cp !== 0x09))) return false;
  }
  return true;
}

const ok = (cond: boolean, msg: string): void => {
  if (!cond) throw new PluginError("invalid_argument", msg);
};
const isOptId = (v: unknown): boolean => v === undefined || v === "" || isOpaqueId(v);
const isOptURL = (v: unknown): boolean => v === undefined || v === "" || (typeof v === "string" && isSafeHTTPURL(v));
const isOptMedia = (v: unknown): boolean => v === undefined || v === "" || (typeof v === "string" && isSafeMediaRef(v));
const isOptAvatar = (v: unknown): boolean => isOptURL(v) || isOptMedia(v);
const isOptText = (v: unknown, max: number): boolean => v === undefined || v === "" || validViewChars(v, max, true);

function checkPage(offset?: number, limit?: number, cursor?: unknown): void {
  validateViewPage(offset, limit);
  ok(
    cursor === undefined || cursor === "" ||
      (typeof cursor === "string" && Buffer.byteLength(cursor, "utf8") <= MAX_VIEW_SHORT_TEXT_RUNES && isValidDisplayText(cursor, 1, MAX_VIEW_SHORT_TEXT_RUNES)),
    "invalid cursor",
  );
}

function checkOptLines(maxRunes: number, ...vals: unknown[]): void {
  for (const v of vals) ok(v === undefined || v === "" || (typeof v === "string" && isValidDisplayText(v, 1, maxRunes)), "invalid text field");
}

function checkNonNeg(...vals: unknown[]): void {
  for (const v of vals) ok(v === undefined || (typeof v === "number" && Number.isSafeInteger(v) && v >= 0), "numeric field must be non-negative");
}

function checkMediaRefs(refs: unknown): void {
  if (refs === undefined) return;
  ok(Array.isArray(refs) && refs.length <= MAX_ATTACH_MEDIA_REFS, "attachMediaRefs exceeds max items");
  for (const ref of refs as unknown[]) ok(typeof ref === "string" && isSafeMediaRef(ref), "invalid attachMediaRefs entry");
}

function checkMeta(m: unknown): void {
  if (m === undefined) return;
  ok(isObj(m), "meta must be an object");
  const entries = Object.entries(m as Record<string, unknown>);
  ok(entries.length <= MAX_VIEW_META_ENTRIES, "meta exceeds max entries");
  for (const [k, v] of entries) {
    ok(isValidDisplayText(k, 1, 64) && typeof v === "string" && (v === "" || isValidDisplayText(v, 1, MAX_VIEW_SHORT_TEXT_RUNES)), "invalid meta entry");
  }
}

function checkAction(a: { id?: unknown; label?: unknown; icon?: unknown; tone?: unknown; style?: unknown; confirm?: unknown }): void {
  ok(isObj(a) && isOpaqueId(a.id) && typeof a.label === "string" && isValidDisplayText(a.label, 1, 80), "invalid action");
  ok(a.tone === undefined || (typeof a.tone === "string" && VIEW_TONE_SET.has(a.tone)), "invalid action.tone");
  ok(a.style === undefined || (typeof a.style === "string" && ACTION_STYLE_SET.has(a.style)), "invalid action.style");
  checkOptLines(MAX_VIEW_SHORT_TEXT_RUNES, a.icon, a.confirm);
}

export function validateDiffWorkspaceItem(it: DiffWorkspaceItem): void {
  ok(isObj(it) && isOpaqueId(it.id) && typeof it.title === "string" && isValidDisplayText(it.title, 1, MAX_VIEW_TITLE_RUNES), "invalid item");
  checkOptLines(MAX_VIEW_SHORT_TEXT_RUNES, it.subtitle, it.repo, it.state, it.author, it.branchHead, it.branchBase);
  ok(isOptAvatar(it.avatarUrl) && isOptURL(it.url), "invalid item url");
  checkNonNeg(it.number, it.updatedAtUnix, it.added, it.removed, it.changedFiles);
  if (it.badges !== undefined) {
    ok(Array.isArray(it.badges) && it.badges.length <= MAX_VIEW_BADGES, "invalid item.badges");
    for (const b of it.badges) {
      ok(isObj(b) && typeof b.text === "string" && isValidDisplayText(b.text, 1, 64), "invalid badge");
      ok(b.tone === undefined || (typeof b.tone === "string" && VIEW_TONE_SET.has(b.tone)), "invalid badge.tone");
      checkOptLines(64, b.icon);
    }
  }
  checkMeta(it.meta);
}

export function validateDiffWorkspaceListRequest(req: DiffWorkspaceListRequest): void {
  ok(isObj(req), "request must be an object");
  checkPage(req.offset, req.limit, req.cursor);
  checkOptLines(MAX_VIEW_SHORT_TEXT_RUNES, req.filter, req.state, req.repo, req.query);
}

export function validateDiffWorkspaceListResponse(resp: DiffWorkspaceListResponse): void {
  ok(isObj(resp), "response must be an object");
  checkPage(resp.offset, resp.limit, resp.nextCursor);
  checkNonNeg(resp.total, resp.unread);
  checkOptLines(MAX_VIEW_SHORT_TEXT_RUNES, resp.emptyHint);
  if (resp.filters !== undefined) {
    ok(Array.isArray(resp.filters) && resp.filters.length <= 32, "invalid filters");
    for (const f of resp.filters) ok(typeof f === "string" && isValidDisplayText(f, 1, 64), "invalid filters entry");
  }
  ok(Array.isArray(resp.items) && resp.items.length <= MAX_VIEW_LIST_LIMIT, "invalid items");
  for (const item of resp.items) validateDiffWorkspaceItem(item);
}

export function validateDiffWorkspaceDetailRequest(req: DiffWorkspaceDetailRequest): void {
  ok(isObj(req) && isOpaqueId(req.itemId), "invalid itemId");
}

export function validateDiffWorkspaceDetailResponse(resp: DiffWorkspaceDetailResponse): void {
  ok(isObj(resp), "response must be an object");
  validateDiffWorkspaceItem(resp.item);
  ok(isOptText(resp.body, MAX_VIEW_TEXT_BYTES) && Array.isArray(resp.files) && resp.files.length <= MAX_DIFF_WORKSPACE_FILES, "invalid detail");
  checkNonNeg(resp.totalFiles);
  ok(resp.totalFiles === 0 || resp.totalFiles >= resp.files.length, "invalid totalFiles");
  for (const f of resp.files) {
    ok(isObj(f) && isSafeViewFilePath(f.path) && (f.oldPath === undefined || f.oldPath === "" || isSafeViewFilePath(f.oldPath)), "unsafe file path");
    ok(isOptId(f.patchRef) && isOptId(f.version) && isOptText(f.inlinePatch, MAX_DIFF_WORKSPACE_PATCH_BYTES), "invalid file");
    checkOptLines(32, f.status);
    checkNonNeg(f.added, f.removed);
  }
  if (resp.comments !== undefined) {
    ok(Array.isArray(resp.comments) && resp.comments.length <= MAX_DIFF_WORKSPACE_FILES, "invalid comments");
    for (const c of resp.comments) {
      ok(isObj(c) && isOpaqueId(c.id) && typeof c.body === "string" && c.body.length > 0 && isOptText(c.body, MAX_VIEW_TEXT_BYTES), "invalid comment");
      ok(isOptAvatar(c.avatarUrl) && (c.path === undefined || c.path === "" || isSafeViewFilePath(c.path)), "invalid comment path");
      ok(c.side === undefined || c.side === "" || c.side === "left" || c.side === "right", "invalid comment.side");
      checkOptLines(128, c.author);
      checkNonNeg(c.line, c.createdAtUnix);
    }
  }
  if (resp.checks !== undefined) {
    ok(Array.isArray(resp.checks) && resp.checks.length <= MAX_VIEW_LIST_LIMIT, "invalid checks");
    for (const chk of resp.checks) {
      ok(isObj(chk) && typeof chk.name === "string" && isValidDisplayText(chk.name, 1, 128) && typeof chk.status === "string" && isValidDisplayText(chk.status, 1, 64) && isOptURL(chk.url), "invalid check");
      checkOptLines(MAX_VIEW_SHORT_TEXT_RUNES, chk.conclusion, chk.summary);
    }
  }
  if (resp.actions !== undefined) {
    ok(Array.isArray(resp.actions) && resp.actions.length <= MAX_VIEW_ACTIONS, "invalid actions");
    for (const act of resp.actions) checkAction(act);
  }
}

export function validateDiffWorkspacePatchRequest(req: DiffWorkspacePatchRequest): void {
  ok(isObj(req) && isOpaqueId(req.itemId) && isSafeViewFilePath(req.filePath) && isOptId(req.patchRef) && isOptId(req.version), "invalid patch request");
}

export function validateDiffWorkspacePatchResponse(resp: DiffWorkspacePatchResponse): void {
  ok(isObj(resp) && isOpaqueId(resp.itemId) && isSafeViewFilePath(resp.filePath) && isOptId(resp.patchRef) && isOptId(resp.version), "invalid patch metadata");
  ok(isOptText(resp.patch, MAX_DIFF_WORKSPACE_PATCH_BYTES) && isOptText(resp.oldText, MAX_DIFF_WORKSPACE_PATCH_BYTES) && isOptText(resp.newText, MAX_DIFF_WORKSPACE_PATCH_BYTES), "invalid patch text");
  const combined = Buffer.byteLength(resp.patch ?? "", "utf8") + Buffer.byteLength(resp.oldText ?? "", "utf8") + Buffer.byteLength(resp.newText ?? "", "utf8");
  ok(combined <= MAX_DIFF_WORKSPACE_PATCH_BYTES, "patch payload exceeds maximum bytes");
  checkNonNeg(resp.byteSize);
}

export function validateDiffWorkspaceActionRequest(req: DiffWorkspaceActionRequest): void {
  ok(isObj(req) && isOpaqueId(req.itemId) && isOpaqueId(req.actionId), "invalid itemId or actionId");
  ok((req.filePath === undefined || req.filePath === "" || isSafeViewFilePath(req.filePath)) && isOptText(req.body, MAX_VIEW_TEXT_BYTES), "invalid action args");
  checkNonNeg(req.line);
  checkMeta(req.params);
}

export function validateDiffWorkspaceActionResponse(resp: DiffWorkspaceActionResponse): void {
  ok(isObj(resp), "response must be an object");
  checkOptLines(MAX_VIEW_SHORT_TEXT_RUNES, resp.message);
  ok(isOptText(resp.promptText, MAX_VIEW_TEXT_BYTES) && isOptText(resp.draftText, MAX_VIEW_TEXT_BYTES) && isOptURL(resp.openUrl) && isOptId(resp.openSessionId), "invalid action response");
  checkMediaRefs(resp.attachMediaRefs);
}

export function validateMediaGalleryItem(it: MediaGalleryItem): void {
  ok(isObj(it) && isOpaqueId(it.id) && isSafeMediaRef(it.mediaRef) && isOptMedia(it.thumbRef), "invalid item mediaRef");
  checkOptLines(MAX_VIEW_SHORT_TEXT_RUNES, it.mime, it.model, it.aspectRatio, it.sessionTitle, it.kind);
  checkOptLines(MAX_VIEW_TITLE_RUNES, it.title);
  ok(isOptText(it.prompt, MAX_VIEW_TEXT_BYTES) && isOptId(it.sessionId), "invalid item metadata");
  checkNonNeg(it.width, it.height, it.createdAtUnix, it.batchIndex, it.familySize);
  for (const ids of [it.parentIds, it.childIds]) {
    if (ids !== undefined) {
      ok(Array.isArray(ids) && ids.length <= 64, "invalid lineage ids");
      for (const id of ids) ok(isOpaqueId(id), "invalid lineage id");
    }
  }
  if (it.actions !== undefined) {
    ok(Array.isArray(it.actions) && it.actions.length <= MAX_VIEW_ACTIONS, "invalid item.actions");
    for (const act of it.actions) checkAction(act);
  }
}

export function validateMediaGalleryListRequest(req: MediaGalleryListRequest): void {
  ok(isObj(req) && isOptId(req.sessionId), "invalid request");
  checkPage(req.offset, req.limit, req.cursor);
  checkOptLines(MAX_VIEW_SHORT_TEXT_RUNES, req.kind, req.query);
}

export function validateMediaGalleryListResponse(resp: MediaGalleryListResponse): void {
  ok(isObj(resp), "response must be an object");
  checkPage(resp.offset, resp.limit, resp.nextCursor);
  checkNonNeg(resp.total);
  ok(Array.isArray(resp.items) && resp.items.length <= MAX_VIEW_LIST_LIMIT, "invalid items");
  for (const item of resp.items) validateMediaGalleryItem(item);
}

export function validateMediaGalleryDetailRequest(req: MediaGalleryDetailRequest): void {
  ok(isObj(req) && isOpaqueId(req.itemId), "invalid itemId");
}

export function validateMediaGalleryDetailResponse(resp: MediaGalleryDetailResponse): void {
  ok(isObj(resp), "response must be an object");
  validateMediaGalleryItem(resp.item);
  if (resp.family !== undefined) {
    ok(Array.isArray(resp.family) && resp.family.length <= MAX_VIEW_LIST_LIMIT, "invalid family");
    for (const item of resp.family) validateMediaGalleryItem(item);
  }
  if (resp.edges !== undefined) {
    ok(Array.isArray(resp.edges) && resp.edges.length <= MAX_VIEW_LIST_LIMIT * 2, "invalid edges");
    for (const e of resp.edges) {
      ok(isObj(e) && isOpaqueId(e.parentId) && isOpaqueId(e.childId) && e.parentId !== e.childId, "invalid lineage edge");
      checkOptLines(64, e.relation);
    }
  }
  if (resp.actions !== undefined) {
    ok(Array.isArray(resp.actions) && resp.actions.length <= MAX_VIEW_ACTIONS, "invalid actions");
    for (const act of resp.actions) checkAction(act);
  }
}

export function validateMediaGalleryActionRequest(req: MediaGalleryActionRequest): void {
  ok(isObj(req) && isOpaqueId(req.itemId) && isOpaqueId(req.actionId), "invalid itemId or actionId");
  checkMeta(req.params);
}

export function validateMediaGalleryActionResponse(resp: MediaGalleryActionResponse): void {
  ok(isObj(resp), "response must be an object");
  checkOptLines(MAX_VIEW_SHORT_TEXT_RUNES, resp.message);
  ok(isOptId(resp.selectItemId) && isOptId(resp.openSessionId) && isOptText(resp.draftText, MAX_VIEW_TEXT_BYTES), "invalid action response");
  ok(isOptMedia(resp.copyMediaRef) && isOptMedia(resp.annotateMediaRef), "invalid mediaRef");
  checkMediaRefs(resp.attachMediaRefs);
}

export function validateMediaMetaItem(m: MediaMetaItem): void {
  ok(isObj(m) && isSafeMediaRef(m.mediaRef) && isOptMedia(m.thumbRef) && isOptId(m.sessionId), "invalid media meta");
  checkOptLines(128, m.mime);
  checkNonNeg(m.size, m.width, m.height, m.updatedAtUnix);
}

export function validateMediaListMetaRequest(req: MediaListMetaRequest): void {
  ok(isObj(req) && isOptId(req.sessionId), "invalid sessionId");
  validateViewPage(req.offset, req.limit);
}

export function validateMediaListMetaResponse(resp: MediaListMetaResponse): void {
  ok(isObj(resp) && isOptId(resp.sessionId), "invalid sessionId");
  validateViewPage(resp.offset, resp.limit);
  checkNonNeg(resp.total);
  ok(Array.isArray(resp.items) && resp.items.length <= MAX_VIEW_LIST_LIMIT, "invalid items");
  for (const item of resp.items) validateMediaMetaItem(item);
}

export interface DiffWorkspaceRPCHandlers {
  list?: (req: DiffWorkspaceListRequest, rpcReq: UIRPCRequest, signal?: AbortSignal) => DiffWorkspaceListResponse | Promise<DiffWorkspaceListResponse>;
  detail?: (req: DiffWorkspaceDetailRequest, rpcReq: UIRPCRequest, signal?: AbortSignal) => DiffWorkspaceDetailResponse | Promise<DiffWorkspaceDetailResponse>;
  patch?: (req: DiffWorkspacePatchRequest, rpcReq: UIRPCRequest, signal?: AbortSignal) => DiffWorkspacePatchResponse | Promise<DiffWorkspacePatchResponse>;
  action?: (req: DiffWorkspaceActionRequest, rpcReq: UIRPCRequest, signal?: AbortSignal) => DiffWorkspaceActionResponse | Promise<DiffWorkspaceActionResponse>;
}

export interface MediaGalleryRPCHandlers {
  list?: (req: MediaGalleryListRequest, rpcReq: UIRPCRequest, signal?: AbortSignal) => MediaGalleryListResponse | Promise<MediaGalleryListResponse>;
  detail?: (req: MediaGalleryDetailRequest, rpcReq: UIRPCRequest, signal?: AbortSignal) => MediaGalleryDetailResponse | Promise<MediaGalleryDetailResponse>;
  action?: (req: MediaGalleryActionRequest, rpcReq: UIRPCRequest, signal?: AbortSignal) => MediaGalleryActionResponse | Promise<MediaGalleryActionResponse>;
}

export type ViewRPCDispatchResult = { handled: true; result: unknown } | { handled: false };

const DIFF_LIST_KEYS = new Set(["filter", "state", "repo", "query", "cursor", "offset", "limit", "refresh"]);
const DIFF_DETAIL_KEYS = new Set(["itemId", "refresh"]);
const DIFF_PATCH_KEYS = new Set(["itemId", "filePath", "patchRef", "version"]);
const DIFF_ACTION_KEYS = new Set(["itemId", "actionId", "filePath", "line", "body", "params"]);
const MEDIA_LIST_KEYS = new Set(["sessionId", "kind", "query", "cursor", "offset", "limit", "refresh"]);
const MEDIA_DETAIL_KEYS = new Set(["itemId"]);
const MEDIA_ACTION_KEYS = new Set(["itemId", "actionId", "params"]);

async function runTypedRPC<TReq, TResp>(
  rpcReq: UIRPCRequest,
  handler: ((req: TReq, rpcReq: UIRPCRequest, signal?: AbortSignal) => TResp | Promise<TResp>) | undefined,
  allowedKeys: ReadonlySet<string>,
  validateReq: (req: TReq) => void,
  validateResp: (resp: TResp) => void,
  normalizeResp?: (resp: TResp) => TResp,
  signal?: AbortSignal,
): Promise<ViewRPCDispatchResult> {
  if (!handler) throw new PluginError("unsupported", `ui.rpc method "${rpcReq.method}" handler is not registered`);
  const rawArgs = rpcReq.args === undefined || rpcReq.args === null ? {} : rpcReq.args;
  ok(isObj(rawArgs), `invalid ${rpcReq.method} args: expected object`);
  for (const key of Object.keys(rawArgs as Record<string, unknown>)) {
    ok(allowedKeys.has(key), `unknown ${rpcReq.method} field "${key}"`);
  }
  validateReq(rawArgs as TReq);
  let out = await handler(rawArgs as TReq, rpcReq, signal);
  if (normalizeResp) out = normalizeResp(out);
  try {
    validateResp(out);
  } catch (err) {
    throw new PluginError("invalid_result", err instanceof Error ? err.message : String(err));
  }
  if (Buffer.byteLength(JSON.stringify(out), "utf8") > MAX_PAYLOAD_BYTES) {
    throw new PluginError("invalid_result", "ui.rpc response exceeds 256 KiB payload limit");
  }
  return { handled: true, result: out };
}

/** 按 method 分发 diff_workspace.* ui.rpc 请求并执行请求/响应边界校验。 */
export async function dispatchDiffWorkspaceRPC(
  req: UIRPCRequest,
  handlers: DiffWorkspaceRPCHandlers,
  signal?: AbortSignal,
): Promise<ViewRPCDispatchResult> {
  switch (req.method) {
    case DIFF_WORKSPACE_RPC_LIST:
      return runTypedRPC(req, handlers.list, DIFF_LIST_KEYS, validateDiffWorkspaceListRequest, validateDiffWorkspaceListResponse, (r) => ({ ...r, items: r.items ?? [] }), signal);
    case DIFF_WORKSPACE_RPC_DETAIL:
      return runTypedRPC(req, handlers.detail, DIFF_DETAIL_KEYS, validateDiffWorkspaceDetailRequest, validateDiffWorkspaceDetailResponse, (r) => ({ ...r, files: r.files ?? [] }), signal);
    case DIFF_WORKSPACE_RPC_PATCH:
      return runTypedRPC(req, handlers.patch, DIFF_PATCH_KEYS, validateDiffWorkspacePatchRequest, validateDiffWorkspacePatchResponse, undefined, signal);
    case DIFF_WORKSPACE_RPC_ACTION:
      return runTypedRPC(req, handlers.action, DIFF_ACTION_KEYS, validateDiffWorkspaceActionRequest, validateDiffWorkspaceActionResponse, undefined, signal);
    default:
      return { handled: false };
  }
}

/** 按 method 分发 media_gallery.* ui.rpc 请求并执行请求/响应边界校验。 */
export async function dispatchMediaGalleryRPC(
  req: UIRPCRequest,
  handlers: MediaGalleryRPCHandlers,
  signal?: AbortSignal,
): Promise<ViewRPCDispatchResult> {
  switch (req.method) {
    case MEDIA_GALLERY_RPC_LIST:
      return runTypedRPC(req, handlers.list, MEDIA_LIST_KEYS, validateMediaGalleryListRequest, validateMediaGalleryListResponse, (r) => ({ ...r, items: r.items ?? [] }), signal);
    case MEDIA_GALLERY_RPC_DETAIL:
      return runTypedRPC(req, handlers.detail, MEDIA_DETAIL_KEYS, validateMediaGalleryDetailRequest, validateMediaGalleryDetailResponse, undefined, signal);
    case MEDIA_GALLERY_RPC_ACTION:
      return runTypedRPC(req, handlers.action, MEDIA_ACTION_KEYS, validateMediaGalleryActionRequest, validateMediaGalleryActionResponse, undefined, signal);
    default:
      return { handled: false };
  }
}

/** 封装 media.rw 的列表与元数据分页检索客户端接口。 */
export interface MediaMetaClient {
  list(): Promise<string[]>;
  listMeta(req?: MediaListMetaRequest): Promise<MediaListMetaResponse>;
}

/** 基于受控能力调用函数构造 MediaMetaClient（对应 Go MediaClient.List / ListMeta）。 */
export function createMediaMetaClient(callCapability: CapabilityCaller): MediaMetaClient {
  return {
    list: async (): Promise<string[]> => {
      const res = await callCapability("media.rw", "list", {});
      const data = isObj(res.data) ? res.data : {};
      const arr = Array.isArray(data.items) ? data.items : Array.isArray(data.mediaRefs) ? data.mediaRefs : [];
      return arr.filter((v): v is string => typeof v === "string");
    },
    listMeta: async (req: MediaListMetaRequest = {}): Promise<MediaListMetaResponse> => {
      validateMediaListMetaRequest(req);
      const res = await callCapability("media.rw", "list_meta", req as unknown as Record<string, unknown>);
      const raw = (isObj(res.data) ? res.data : {}) as Partial<MediaListMetaResponse>;
      const normalized: MediaListMetaResponse = {
        sessionId: raw.sessionId,
        items: Array.isArray(raw.items) ? raw.items : [],
        total: typeof raw.total === "number" ? raw.total : 0,
        offset: typeof raw.offset === "number" ? raw.offset : 0,
        limit: typeof raw.limit === "number" ? raw.limit : 0,
        hasMore: Boolean(raw.hasMore),
      };
      try {
        validateMediaListMetaResponse(normalized);
      } catch (err) {
        throw new PluginError("invalid_result", err instanceof Error ? err.message : String(err));
      }
      return normalized;
    },
  };
}

/** 构造附带 media:// 附件的 draftInSession 宿主动作所需参数（对齐 Go pluginsdk.AttachMediaDraftOptions）。 */
export interface AttachMediaDraftOptions {
  sessionId?: string;
  text?: string;
  mediaRefs?: readonly string[];
  append?: boolean;
  focusWindow?: boolean;
}

/** 构造附带 media:// 附件的 draftInSession 宿主动作（对齐 Go pluginsdk.NewAttachMediaDraftAction）。 */
export function createAttachMediaDraftAction(opts: AttachMediaDraftOptions): HostAction {
  const payload: Record<string, unknown> = {};
  if (opts.text) payload.text = opts.text;
  const refs = (opts.mediaRefs ?? []).map((ref) => ref.trim()).filter((ref) => ref !== "");
  if (refs.length > 0) payload.attachMediaRefs = refs;
  if (opts.append) payload.append = true;
  if (opts.focusWindow) payload.focusWindow = true;
  const target = (opts.sessionId ?? "").trim();
  const action: HostAction = { kind: "draftInSession" };
  if (target !== "") action.target = target;
  if (Object.keys(payload).length > 0) action.payload = payload;
  return action;
}
