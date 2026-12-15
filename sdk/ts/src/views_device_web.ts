/**
 * Plume web.preview 与 web.browser 受控能力契约、web_surface 标准 ui.rpc 强类型 DTO、
 * 快照 ID/状态 JSON/调参 12×12×12 与 URL/文本边界校验器、双客户端工厂及 RPC 分发器。
 * 与 Go 契约包 `pkg/pluginapi` 及 `pkg/pluginsdk/clients_views_device_web.go` 严格 1:1 对齐。
 */

import { MAX_PAYLOAD_BYTES, PluginError, isValidDisplayText } from "./protocol.ts";
import type { UIRPCRequest } from "./protocol.ts";
import type { CapabilityCaller } from "./peer.ts";
import {
  MAX_ATTACH_MEDIA_REFS,
  MAX_VIEW_LIST_LIMIT,
  MAX_VIEW_META_ENTRIES,
  MAX_VIEW_SHORT_TEXT_RUNES,
  MAX_VIEW_TEXT_BYTES,
  MAX_VIEW_TITLE_RUNES,
  MAX_VIEW_URL_LEN,
  isSafeHTTPURL,
  isSafeMediaRef,
  isSafeViewFilePath,
  validateViewPage,
} from "./views_device.ts";
import type { ViewRPCDispatchResult } from "./views_device.ts";

export const CAP_WEB_PREVIEW = "web.preview" as const;
export const CAP_BROWSER = "web.browser" as const;

export const WEB_PREVIEW_ACTION_CREATE = "create" as const;
export const WEB_PREVIEW_ACTION_GET = "get" as const;
export const WEB_PREVIEW_ACTION_LIST = "list" as const;
export const WEB_PREVIEW_ACTION_SET_TWEAKS = "set_tweaks" as const;
export const WEB_PREVIEW_ACTION_CAPTURE = "capture" as const;
export const WEB_PREVIEW_ACTION_DRAIN_DIRTY = "drain_dirty" as const;
export const WEB_PREVIEW_ACTION_CONTROL = "control" as const;
export const WEB_PREVIEW_ACTION_DELETE_SESSION = "delete_session" as const;

export const WEB_BROWSER_ACTION_OPEN = "open" as const;
export const WEB_BROWSER_ACTION_ACT = "act" as const;
export const WEB_BROWSER_ACTION_TABS = "tabs" as const;
export const WEB_BROWSER_ACTION_VIEWPORT = "viewport" as const;
export const WEB_BROWSER_ACTION_SCREENSHOT = "screenshot" as const;
export const WEB_BROWSER_ACTION_SETTINGS = "settings" as const;
export const WEB_BROWSER_ACTION_LINK_ROUTE = "link_route" as const;

export const WEB_SURFACE_RPC_STATE = "web_surface.state" as const;
export const WEB_SURFACE_RPC_ACTION = "web_surface.action" as const;
export const WEB_SURFACE_RPC_SYNC_MOUNT = "web_surface.sync_mount" as const;
export const WEB_SURFACE_RPC_TWEAKS = "web_surface.tweaks" as const;
export const WEB_SURFACE_RPC_NAVIGATE = "web_surface.navigate" as const;

export const MAX_WEB_PREVIEW_SNAPSHOT_ID_LEN = 64;
export const MAX_WEB_PREVIEW_STATE_BYTES = 16 * 1024;
export const MAX_WEB_PREVIEW_TWEAK_LIMIT = 12;
export const MAX_WEB_PREVIEW_HTML_BYTES = 192 * 1024;
export const MAX_WEB_PREVIEW_VIRTUAL_FILES = 64;
export const MAX_WEB_BROWSER_ELEMENTS = 120;
export const MAX_WEB_BROWSER_STEPS = 20;
export const MAX_WEB_BROWSER_TABS = 20;
export const MAX_WEB_BROWSER_BOOKMARKS = 200;
export const MAX_WEB_BROWSER_DIALOGS = 32;
const MAX_WEB_ID_BYTES = 128;

const SNAPSHOT_ID_RE = /^[a-z0-9-]{1,64}$/;
const TWEAK_TYPES: ReadonlySet<string> = new Set(["slider", "number", "toggle", "select", "color", "text"]);
const PREVIEW_SOURCES: ReadonlySet<string> = new Set(["", "html", "files", "path"]);
const PREVIEW_CONTROLS: ReadonlySet<string> = new Set([
  "activate",
  "deactivate",
  "move_to_panel",
  "return_from_panel",
  "reload",
  "resize",
  "toggle_tweaks",
  "close",
]);
const VIEWPORT_PRESETS: ReadonlySet<string> = new Set(["", "responsive", "desktop", "tablet", "mobile", "custom"]);
const DIALOG_TYPES: ReadonlySet<string> = new Set(["alert", "confirm", "prompt", "beforeunload"]);
const WALL_KINDS: ReadonlySet<string> = new Set(["", "sign-in", "verification"]);
const LOCK_PHASES: ReadonlySet<string> = new Set(["", "acting", "thinking"]);
const SEARCH_ENGINES: ReadonlySet<string> = new Set(["", "bing", "google", "duckduckgo", "baidu", "custom"]);
const ACT_ACTIONS: ReadonlySet<string> = new Set([
  "read",
  "click",
  "type",
  "hover",
  "move",
  "drag",
  "scroll",
  "press",
  "eval",
  "wait",
  "wait_for",
  "back",
  "forward",
  "reload",
]);
const WAIT_STATES: ReadonlySet<string> = new Set(["", "visible", "hidden", "attached", "detached"]);
const TABS_OPS: ReadonlySet<string> = new Set(["list", "switch", "close", "new", "clear_session"]);
const SETTINGS_OPS: ReadonlySet<string> = new Set([
  "get",
  "update",
  "add_bookmark",
  "remove_bookmark",
  "sync_chrome",
  "clear_site_data",
  "list_profiles",
]);
const LINK_ROUTES: ReadonlySet<string> = new Set(["in_app", "external", "blocked"]);
const APPROVAL_KINDS: ReadonlySet<string> = new Set(["navigation", "eval", "local_file", "wall", "custom"]);
const SURFACE_MODES: ReadonlySet<string> = new Set(["preview", "browser", "generic"]);
const NAVIGATE_OPS: ReadonlySet<string> = new Set([
  "goto",
  "search",
  "back",
  "forward",
  "reload",
  "stop",
  "new_tab",
  "switch_tab",
  "close_tab",
]);

export type PreviewTweakControlType = "slider" | "number" | "toggle" | "select" | "color" | "text";
export type BrowserViewportPreset = "" | "responsive" | "desktop" | "tablet" | "mobile" | "custom";
export type BrowserDialogType = "alert" | "confirm" | "prompt" | "beforeunload";
export type BrowserWallKind = "" | "sign-in" | "verification";
export type BrowserLockPhase = "" | "acting" | "thinking";
export type WebSurfaceMode = "preview" | "browser" | "generic";

export interface PreviewTweakOption {
  label: string;
  value: string;
}

export interface PreviewTweakControl {
  key: string;
  label?: string;
  type: PreviewTweakControlType | string;
  value?: unknown;
  min?: number;
  max?: number;
  step?: number;
  options?: PreviewTweakOption[];
}

export interface PreviewTweakGroup {
  id?: string;
  title?: string;
  controls: PreviewTweakControl[];
}

export interface PreviewTweakSchema {
  groups: PreviewTweakGroup[];
}

export interface PreviewStateChangeView {
  snapshotId: string;
  title?: string;
  state?: unknown;
  version?: number;
}

/** 交互网页快照脱敏制品视图（绝不含原生 WebView 句柄或私有路径）。 */
export interface PreviewArtifactView {
  snapshotId: string;
  sessionId?: string;
  title: string;
  sourceKind?: string;
  height?: number;
  checked?: boolean;
  checkedOk?: boolean;
  published?: boolean;
  lastCheckErrors?: string[];
  state?: unknown;
  tweak?: PreviewTweakSchema;
  stateVersion?: number;
  dirtyForModel?: boolean;
  tweakDirty?: boolean;
  readOnly?: boolean;
  posterMediaRef?: string;
  inPanel?: boolean;
  updatedAtUnix?: number;
}

export interface WebPreviewCreateRequest {
  snapshotId?: string;
  sessionId?: string;
  title?: string;
  html?: string;
  files?: Record<string, string>;
  path?: string;
  height?: number;
  check?: boolean;
  state?: unknown;
}

export interface WebPreviewCreateResponse {
  artifact: PreviewArtifactView;
  ok: boolean;
  exceptions?: string[];
  consoleErrors?: string[];
  screenshotRef?: string;
  width?: number;
}

export interface WebPreviewGetRequest {
  snapshotId: string;
}

export interface WebPreviewListRequest {
  sessionId?: string;
  offset?: number;
  limit?: number;
}

export interface WebPreviewListResponse {
  items: PreviewArtifactView[];
  total: number;
  offset: number;
  limit: number;
  hasMore: boolean;
  readOnly?: boolean;
}

export interface WebPreviewSetTweaksRequest {
  snapshotId: string;
  schema?: PreviewTweakSchema;
  values?: Record<string, unknown>;
  state?: unknown;
  reset?: boolean;
  markDirty?: boolean;
  sendText?: string;
}

export interface WebPreviewCaptureRequest {
  snapshotId: string;
  fullPage?: boolean;
  width?: number;
  height?: number;
}

export interface WebPreviewCaptureResponse {
  snapshotId: string;
  mediaRef: string;
  mime?: string;
  width: number;
  height: number;
  bytes?: number;
}

export interface WebPreviewDrainDirtyRequest {
  sessionId: string;
}

export interface WebPreviewDrainDirtyResponse {
  sessionId: string;
  changes: PreviewStateChangeView[];
}

export interface WebPreviewControlRequest {
  snapshotId: string;
  surfaceId?: string;
  mountSeq?: number;
  op: string;
  width?: number;
  height?: number;
}

export interface WebPreviewDeleteSessionRequest {
  sessionId: string;
}

export interface BrowserViewportSpec {
  preset?: BrowserViewportPreset | string;
  width?: number;
  height?: number;
  zoom?: number;
}

/** 登录弹窗关闭后回写来源页与登录墙校验的脱敏视图。 */
export interface BrowserPopupLoginView {
  popupUrl?: string;
  openerUrl?: string;
  openerTitle?: string;
  wall?: BrowserWallKind | string;
  wallCleared?: boolean;
  completedAtUnix?: number;
}

/** 受控浏览器标签页脱敏视图（绝不含原生页面句柄或私有路径）。 */
export interface BrowserTabView {
  id: string;
  sessionId?: string;
  url?: string;
  title?: string;
  activeForUser?: boolean;
  activeForAgent?: boolean;
  loaded?: boolean;
  loading?: boolean;
  creating?: boolean;
  isCrashed?: boolean;
  canGoBack?: boolean;
  canGoForward?: boolean;
  viewport?: BrowserViewportSpec;
  lastPopupLogin?: BrowserPopupLoginView;
}

export interface BrowserElementView {
  index: number;
  ref?: string;
  tag: string;
  role?: string;
  type?: string;
  text?: string;
  selector: string;
  href?: string;
  disabled?: boolean;
}

export interface BrowserDialogRecord {
  type: BrowserDialogType | string;
  message?: string;
}

export interface BrowserWallInfo {
  kind?: BrowserWallKind | string;
  provider?: string;
  reason?: string;
  hint?: string;
}

export interface BrowserAgentLockView {
  locked: boolean;
  phase?: BrowserLockPhase | string;
  tabId?: string;
  actionLabel?: string;
  stepIndex?: number;
  stepTotal?: number;
  reason?: string;
  updatedAtUnix?: number;
}

export interface BrowserInspectCaptureView {
  tabId?: string;
  url?: string;
  title?: string;
  selector: string;
  tag?: string;
  text?: string;
  outerHtml?: string;
  styles?: Record<string, string>;
  mediaRef?: string;
}

export interface BrowserBookmarkView {
  id?: string;
  title: string;
  url: string;
}

/** Chrome 配置目录脱敏元数据（绝不含 Cookie 值或本机文件系统路径）。 */
export interface BrowserChromeProfileView {
  dir: string;
  displayName: string;
  active?: boolean;
  hasCookies?: boolean;
}

/** Chrome Cookie 单向同步脱敏状态（结构上绝不含 Cookie 值）。 */
export interface BrowserChromeSyncStatusView {
  supported: boolean;
  enabled: boolean;
  needsFda?: boolean;
  syncedCount?: number;
  skippedPart?: number;
  lastSyncAtUnix?: number;
  lastErrMessage?: string;
  paused?: boolean;
  activeProfile?: string;
}

export interface BrowserSettingsView {
  defaultOpenLinks: boolean;
  defaultZoom?: number;
  searchEngine: string;
  customSearchUrl?: string;
  bookmarks?: BrowserBookmarkView[];
  chromeCookieSync?: boolean;
  chromeSyncConfirmed?: boolean;
  chromeProfile?: string;
  chromeProfiles?: BrowserChromeProfileView[];
  chromeSyncStatus?: BrowserChromeSyncStatusView;
}

export interface WebBrowserOpenRequest {
  sessionId?: string;
  url: string;
  newTab?: boolean;
  fromAgent?: boolean;
  viewport?: BrowserViewportSpec;
}

export interface WebBrowserOpenResponse {
  tab: BrowserTabView;
  text?: string;
  totalChars?: number;
  offset?: number;
  nextOffset?: number;
  fallbackFullPage?: boolean;
  elements?: BrowserElementView[];
  dialogs?: BrowserDialogRecord[];
  wall?: BrowserWallInfo;
  denied?: boolean;
  denyReason?: string;
}

export interface WebBrowserActRequest {
  tabId?: string;
  action?: string;
  ref?: string;
  selector?: string;
  text?: string;
  x?: number;
  y?: number;
  toX?: number;
  toY?: number;
  toRef?: string;
  toSelector?: string;
  dx?: number;
  dy?: number;
  key?: string;
  script?: string;
  waitMs?: number;
  timeoutMs?: number;
  state?: string;
  label?: string;
  steps?: WebBrowserActRequest[];
  read?: boolean;
  userInitiated?: boolean;
  offset?: number;
  maxChars?: number;
}

export interface WebBrowserActResponse {
  tabId: string;
  url?: string;
  title?: string;
  action?: string;
  ok: boolean;
  message?: string;
  value?: unknown;
  targetText?: string;
  occluded?: boolean;
  occludedBy?: string;
  occludedSelector?: string;
  completedSteps?: number;
  totalSteps?: number;
  dialogs?: BrowserDialogRecord[];
  page?: WebBrowserOpenResponse;
  denied?: boolean;
}

export interface WebBrowserTabsRequest {
  sessionId?: string;
  op: string;
  tabId?: string;
  fromAgent?: boolean;
}

export interface WebBrowserTabsResponse {
  tabs: BrowserTabView[];
  activeTab?: BrowserTabView;
  closedId?: string;
  maxTabs?: number;
  agentLock?: BrowserAgentLockView;
}

export interface WebBrowserViewportRequest {
  tabId?: string;
  viewport: BrowserViewportSpec;
  fromAgent?: boolean;
}

export interface WebBrowserScreenshotRequest {
  tabId?: string;
}

export interface WebBrowserScreenshotResponse {
  tabId: string;
  url?: string;
  title?: string;
  mediaRef: string;
  mime?: string;
  width: number;
  height: number;
  bytes?: number;
}

export interface WebBrowserSettingsRequest {
  op: string;
  settings?: BrowserSettingsView;
  bookmark?: BrowserBookmarkView;
  bookmarkKey?: string;
  gestureToken?: string;
}

export interface WebBrowserSettingsResponse {
  settings: BrowserSettingsView;
}

export interface WebBrowserLinkRouteRequest {
  url: string;
  forceExternal?: boolean;
}

export interface WebBrowserLinkRouteResponse {
  route: string;
  scheme?: string;
  reason?: string;
  tab?: BrowserTabView;
  handled: boolean;
}

export interface WebSurfaceApprovalView {
  approvalId: string;
  kind: string;
  title: string;
  summary?: string;
  origin?: string;
  allowAlways?: boolean;
  createdAt?: number;
}

export interface WebSurfaceStateRequest {
  resourceId?: string;
  mountSeq?: number;
  offset?: number;
  limit?: number;
}

export interface WebSurfaceStateResponse {
  mode: WebSurfaceMode | string;
  mountSeq?: number;
  activeId?: string;
  artifacts?: PreviewArtifactView[];
  tabs?: BrowserTabView[];
  approvals?: WebSurfaceApprovalView[];
  agentLock?: BrowserAgentLockView;
  inspect?: BrowserInspectCaptureView;
  settings?: BrowserSettingsView;
  wall?: BrowserWallInfo;
  inspectActive?: boolean;
  tweakOpen?: boolean;
  tweakDirty?: boolean;
  readOnly?: boolean;
  blurred?: boolean;
  notice?: string;
}

export interface WebSurfaceActionRequest {
  actionId: string;
  resourceId?: string;
  mountSeq?: number;
  text?: string;
  gestureToken?: string;
  params?: Record<string, string>;
}

export interface WebSurfaceActionResponse {
  ok: boolean;
  message?: string;
  refresh?: boolean;
  activeId?: string;
  openUrl?: string;
  openSessionId?: string;
  draftText?: string;
  appendDraft?: boolean;
  attachMediaRefs?: string[];
}

export interface WebSurfaceSyncMountRequest {
  resourceId?: string;
  mountSeq: number;
  windowId?: string;
  popout?: boolean;
  isPanel?: boolean;
  visible?: boolean;
  focused?: boolean;
  width?: number;
  height?: number;
}

export interface WebSurfaceSyncMountResponse {
  ok: boolean;
  mountSeq: number;
  resourceId?: string;
  reloadNeeded?: boolean;
  message?: string;
}

export interface WebSurfaceTweaksRequest {
  resourceId: string;
  mountSeq?: number;
  values?: Record<string, unknown>;
  reset?: boolean;
  send?: boolean;
}

export interface WebSurfaceNavigateRequest {
  resourceId?: string;
  mountSeq?: number;
  op: string;
  url?: string;
  query?: string;
  newTab?: boolean;
}

const isObj = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);

const ok = (cond: boolean, msg: string): void => {
  if (!cond) throw new PluginError("invalid_argument", msg);
};

function validWebChars(s: unknown, maxBytes: number, allowCRLF: boolean): s is string {
  if (typeof s !== "string" || Buffer.byteLength(s, "utf8") > maxBytes) return false;
  for (const ch of s) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp === 0x7f || (cp >= 0x80 && cp <= 0x9f) || (cp >= 0xd800 && cp <= 0xdfff)) return false;
    if (cp < 0x20 && (!allowCRLF || (cp !== 0x0a && cp !== 0x0d && cp !== 0x09))) return false;
  }
  return true;
}

/** 校验交互网页快照 ID 仅由小写字母、数字和连字符构成（^[a-z0-9-]+$，长度 1..64）。 */
export function isValidWebPreviewSnapshotId(id: unknown): id is string {
  return typeof id === "string" && SNAPSHOT_ID_RE.test(id);
}

const isOptSnap = (v: unknown): boolean => v === undefined || v === "" || isValidWebPreviewSnapshotId(v);
const isOpaqueId = (v: unknown): v is string =>
  typeof v === "string" &&
  Buffer.byteLength(v, "utf8") <= MAX_WEB_ID_BYTES &&
  isValidDisplayText(v, 1, MAX_WEB_ID_BYTES);
const isOptId = (v: unknown): boolean => v === undefined || v === "" || isOpaqueId(v);
const isOptDisp = (v: unknown, max: number): boolean =>
  v === undefined || v === "" || (typeof v === "string" && isValidDisplayText(v, 1, max));
const isOptText = (v: unknown, max: number): boolean =>
  v === undefined || v === "" || validWebChars(v, max, true);
const isOptMedia = (v: unknown): boolean => v === undefined || v === "" || (typeof v === "string" && isSafeMediaRef(v));
const isOptURL = (v: unknown): boolean => v === undefined || v === "" || (typeof v === "string" && isSafeHTTPURL(v));
const isNonNegInt = (v: unknown): boolean => typeof v === "number" && Number.isSafeInteger(v) && v >= 0;
const isOptNonNegInt = (v: unknown): boolean => v === undefined || isNonNegInt(v);
const isFiniteNum = (v: unknown): v is number => typeof v === "number" && Number.isFinite(v);
const isOptFiniteNum = (v: unknown): boolean => v === undefined || isFiniteNum(v);
const isWebDims = (w: unknown, h: unknown): boolean => {
  const wv = w === undefined ? 0 : w;
  const hv = h === undefined ? 0 : h;
  return isNonNegInt(wv) && (wv as number) <= 16384 && isNonNegInt(hv) && (hv as number) <= 32767;
};
const isWebZoom = (z: unknown, lo: number, hi: number): boolean =>
  z === undefined || z === 0 || (isFiniteNum(z) && z >= lo && z <= hi);
const isWebProfile = (s: unknown): boolean =>
  typeof s === "string" &&
  isValidDisplayText(s, 1, 128) &&
  s !== "." &&
  !s.includes("..") &&
  !s.includes("/") &&
  !s.includes("\\");
const isWebSearchURL = (raw: unknown): boolean => {
  if (raw === undefined || raw === "") return true;
  if (typeof raw !== "string" || raw.length > MAX_VIEW_URL_LEN) return false;
  return isSafeHTTPURL(raw.replaceAll("%s", "q").replaceAll("{query}", "q"));
};
const isWebLocalHTML = (p: unknown): boolean => {
  if (typeof p !== "string" || p.length === 0 || !validWebChars(p, 4096, false)) return false;
  if (`/${p.replaceAll("\\", "/")}/`.includes("/../")) return false;
  const low = p.toLowerCase();
  return low.endsWith(".html") || low.endsWith(".htm");
};

function isWebStateJSON(val: unknown, maxBytes: number): boolean {
  if (val === undefined) return true;
  try {
    const raw = JSON.stringify(val);
    if (typeof raw !== "string") return false;
    return Buffer.byteLength(raw, "utf8") <= maxBytes;
  } catch {
    return false;
  }
}

function isWebURL(raw: unknown, openMode: boolean): boolean {
  if (raw === undefined || raw === "") return !openMode;
  if (typeof raw !== "string") return false;
  if (raw === "about:blank" || isSafeHTTPURL(raw)) return true;
  if (!validWebChars(raw, MAX_VIEW_URL_LEN, false) || raw.startsWith("\\\\") || raw.startsWith("//")) return false;
  if (`/${raw.replaceAll("\\", "/")}/`.includes("/../")) return false;
  const low = raw.toLowerCase();
  if (low.startsWith("file://")) {
    const rest = low.slice(7);
    return rest.endsWith(".html") || rest.endsWith(".htm");
  }
  if (openMode) {
    for (const bad of ["javascript:", "data:", "vbscript:", "smb:"]) {
      if (low.startsWith(bad)) return false;
    }
    return true;
  }
  if (raw.includes(" ")) return false;
  for (const pfx of ["plume-local://", "plume-preview://"]) {
    if (low.startsWith(pfx)) {
      const rest = low.slice(pfx.length);
      const slash = rest.indexOf("/");
      const host = slash >= 0 ? rest.slice(0, slash) : rest;
      return isValidWebPreviewSnapshotId(host);
    }
  }
  return false;
}

function isWebTweakVal(v: unknown): boolean {
  if (v === undefined || v === null || typeof v === "boolean") return true;
  if (typeof v === "number") return Number.isFinite(v);
  if (typeof v === "string") return validWebChars(v, 512, true);
  return false;
}

function checkTweakMap(m: unknown): void {
  if (m === undefined) return;
  ok(isObj(m), "tweak values must be an object");
  const entries = Object.entries(m);
  ok(entries.length <= MAX_WEB_PREVIEW_TWEAK_LIMIT * MAX_WEB_PREVIEW_TWEAK_LIMIT, "tweak values exceed max entries");
  for (const [k, v] of entries) {
    ok(isValidDisplayText(k, 1, 64) && isWebTweakVal(v), "invalid tweak value entry");
  }
}

function checkStrList(vals: unknown, maxN: number, maxBytes: number, msg: string): void {
  if (vals === undefined) return;
  ok(Array.isArray(vals) && vals.length <= maxN, msg);
  for (const s of vals as unknown[]) {
    ok(validWebChars(s, maxBytes, true), msg);
  }
}

function checkMeta(m: unknown): void {
  if (m === undefined) return;
  ok(isObj(m), "meta must be an object");
  const entries = Object.entries(m);
  ok(entries.length <= MAX_VIEW_META_ENTRIES, "meta exceeds max entries");
  for (const [k, v] of entries) {
    ok(
      isValidDisplayText(k, 1, 64) &&
        typeof v === "string" &&
        (v === "" || isValidDisplayText(v, 1, MAX_VIEW_SHORT_TEXT_RUNES)),
      "invalid meta entry",
    );
  }
}

function checkVirtualFiles(files: unknown): void {
  if (files === undefined) return;
  ok(isObj(files), "files must be an object");
  const entries = Object.entries(files);
  ok(entries.length <= MAX_WEB_PREVIEW_VIRTUAL_FILES, "files exceeds max entries");
  let total = 0;
  for (const [k, v] of entries) {
    ok(isSafeViewFilePath(k) && typeof v === "string" && !v.includes("\0"), "invalid virtual file");
    total += Buffer.byteLength(v as string, "utf8");
    ok(total <= MAX_WEB_PREVIEW_HTML_BYTES, "virtual files exceed max bytes");
  }
}

export function validatePreviewTweakControl(c: PreviewTweakControl): void {
  ok(isObj(c) && typeof c.key === "string" && isValidDisplayText(c.key, 1, 64), "invalid tweak key");
  ok(isOptDisp(c.label, 128) && typeof c.type === "string" && TWEAK_TYPES.has(c.type), "invalid tweak type");
  ok(isWebTweakVal(c.value) && isOptFiniteNum(c.min) && isOptFiniteNum(c.max), "invalid tweak bounds");
  ok(c.step === undefined || (isFiniteNum(c.step) && c.step >= 0), "invalid tweak step");
  const opts = c.options ?? [];
  ok(Array.isArray(opts) && opts.length <= MAX_WEB_PREVIEW_TWEAK_LIMIT, "tweak options exceed limit");
  ok(c.type !== "select" || opts.length > 0, "select tweak requires options");
  for (const o of opts) {
    ok(
      isObj(o) &&
        typeof o.label === "string" &&
        isValidDisplayText(o.label, 1, 128) &&
        typeof o.value === "string" &&
        isValidDisplayText(o.value, 1, 128),
      "invalid tweak option",
    );
  }
}

export function validatePreviewTweakGroup(g: PreviewTweakGroup): void {
  ok(isObj(g) && isOptDisp(g.id, 64) && isOptDisp(g.title, 128), "invalid tweak group");
  ok(Array.isArray(g.controls) && g.controls.length <= MAX_WEB_PREVIEW_TWEAK_LIMIT, "tweak controls exceed limit");
  for (const c of g.controls) validatePreviewTweakControl(c);
}

export function validatePreviewTweakSchema(s: PreviewTweakSchema): void {
  ok(isObj(s) && Array.isArray(s.groups) && s.groups.length <= MAX_WEB_PREVIEW_TWEAK_LIMIT, "tweak groups exceed limit");
  const seen = new Set<string>();
  for (const g of s.groups) {
    validatePreviewTweakGroup(g);
    for (const c of g.controls) {
      ok(!seen.has(c.key), "duplicate tweak control key");
      seen.add(c.key);
    }
  }
}

export function validatePreviewStateChangeView(c: PreviewStateChangeView): void {
  ok(
    isObj(c) &&
      isValidWebPreviewSnapshotId(c.snapshotId) &&
      isOptDisp(c.title, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isWebStateJSON(c.state, MAX_WEB_PREVIEW_STATE_BYTES) &&
      isOptNonNegInt(c.version),
    "invalid preview state change",
  );
}

export function validatePreviewArtifactView(a: PreviewArtifactView): void {
  ok(
    isObj(a) &&
      isValidWebPreviewSnapshotId(a.snapshotId) &&
      isOptId(a.sessionId) &&
      typeof a.title === "string" &&
      isValidDisplayText(a.title, 1, MAX_VIEW_SHORT_TEXT_RUNES) &&
      PREVIEW_SOURCES.has(a.sourceKind ?? ""),
    "invalid preview artifact",
  );
  const h = a.height ?? 0;
  ok(isNonNegInt(h) && h <= 32767, "invalid artifact height");
  checkStrList(a.lastCheckErrors, 64, 1024, "invalid artifact check errors");
  ok(
    isWebStateJSON(a.state, MAX_WEB_PREVIEW_STATE_BYTES) &&
      isOptNonNegInt(a.stateVersion) &&
      isOptMedia(a.posterMediaRef) &&
      isOptNonNegInt(a.updatedAtUnix),
    "invalid artifact metadata",
  );
  if (a.tweak !== undefined) validatePreviewTweakSchema(a.tweak);
}

export function validateWebPreviewCreateRequest(req: WebPreviewCreateRequest): void {
  ok(isObj(req) && isOptSnap(req.snapshotId) && isOptId(req.sessionId) && isOptDisp(req.title, MAX_VIEW_SHORT_TEXT_RUNES), "invalid create request");
  const hasHTML = typeof req.html === "string" && req.html.length > 0;
  const hasFiles = isObj(req.files) && Object.keys(req.files).length > 0;
  const hasPath = typeof req.path === "string" && req.path.length > 0;
  const srcCount = Number(hasHTML) + Number(hasFiles) + Number(hasPath);
  ok(srcCount <= 1 && (srcCount === 1 || Boolean(req.snapshotId)), "specify exactly one source or snapshotId");
  if (req.html !== undefined) {
    ok(typeof req.html === "string" && !req.html.includes("\0") && Buffer.byteLength(req.html, "utf8") <= MAX_WEB_PREVIEW_HTML_BYTES, "invalid html");
  }
  checkVirtualFiles(req.files);
  ok(!hasPath || isWebLocalHTML(req.path), "invalid local html path");
  const h = req.height ?? 0;
  ok(isNonNegInt(h) && h <= 2400 && isWebStateJSON(req.state, MAX_WEB_PREVIEW_STATE_BYTES), "invalid create height or state");
}

export function validateWebPreviewCreateResponse(resp: WebPreviewCreateResponse): void {
  ok(isObj(resp) && typeof resp.ok === "boolean", "invalid create response");
  validatePreviewArtifactView(resp.artifact);
  checkStrList(resp.exceptions, 64, 1024, "invalid exceptions");
  checkStrList(resp.consoleErrors, 64, 1024, "invalid consoleErrors");
  const w = resp.width ?? 0;
  ok(isOptMedia(resp.screenshotRef) && isNonNegInt(w) && w <= 16384, "invalid screenshotRef or width");
}

export function validateWebPreviewGetRequest(req: WebPreviewGetRequest): void {
  ok(isObj(req) && isValidWebPreviewSnapshotId(req.snapshotId), "invalid snapshotId");
}

export function validateWebPreviewListRequest(req: WebPreviewListRequest): void {
  ok(isObj(req) && isOptId(req.sessionId), "invalid list request");
  validateViewPage(req.offset, req.limit);
}

export function validateWebPreviewListResponse(resp: WebPreviewListResponse): void {
  ok(isObj(resp) && isNonNegInt(resp.total), "invalid list response");
  validateViewPage(resp.offset, resp.limit);
  ok(Array.isArray(resp.items) && resp.items.length <= MAX_VIEW_LIST_LIMIT, "invalid items");
  for (const it of resp.items) validatePreviewArtifactView(it);
}

export function validateWebPreviewSetTweaksRequest(req: WebPreviewSetTweaksRequest): void {
  ok(
    isObj(req) &&
      isValidWebPreviewSnapshotId(req.snapshotId) &&
      isWebStateJSON(req.state, MAX_WEB_PREVIEW_STATE_BYTES) &&
      isOptText(req.sendText, MAX_VIEW_TEXT_BYTES),
    "invalid set_tweaks request",
  );
  if (req.schema !== undefined) validatePreviewTweakSchema(req.schema);
  checkTweakMap(req.values);
}

export function validateWebPreviewCaptureRequest(req: WebPreviewCaptureRequest): void {
  ok(isObj(req) && isValidWebPreviewSnapshotId(req.snapshotId) && isWebDims(req.width, req.height), "invalid capture request");
}

export function validateWebPreviewCaptureResponse(resp: WebPreviewCaptureResponse): void {
  ok(
    isObj(resp) &&
      isValidWebPreviewSnapshotId(resp.snapshotId) &&
      typeof resp.mediaRef === "string" &&
      isSafeMediaRef(resp.mediaRef) &&
      isOptDisp(resp.mime, 128) &&
      isWebDims(resp.width, resp.height) &&
      isOptNonNegInt(resp.bytes),
    "invalid capture response",
  );
}

export function validateWebPreviewDrainDirtyRequest(req: WebPreviewDrainDirtyRequest): void {
  ok(isObj(req) && isOpaqueId(req.sessionId), "invalid sessionId");
}

export function validateWebPreviewDrainDirtyResponse(resp: WebPreviewDrainDirtyResponse): void {
  ok(
    isObj(resp) &&
      isOpaqueId(resp.sessionId) &&
      Array.isArray(resp.changes) &&
      resp.changes.length <= MAX_VIEW_LIST_LIMIT,
    "invalid drain_dirty response",
  );
  for (const ch of resp.changes) validatePreviewStateChangeView(ch);
}

export function validateWebPreviewControlRequest(req: WebPreviewControlRequest): void {
  ok(
    isObj(req) &&
      isValidWebPreviewSnapshotId(req.snapshotId) &&
      isOptId(req.surfaceId) &&
      isOptNonNegInt(req.mountSeq) &&
      typeof req.op === "string" &&
      PREVIEW_CONTROLS.has(req.op) &&
      isWebDims(req.width, req.height),
    "invalid control request",
  );
}

export function validateWebPreviewDeleteSessionRequest(req: WebPreviewDeleteSessionRequest): void {
  ok(isObj(req) && isOpaqueId(req.sessionId), "invalid sessionId");
}

export function validateBrowserViewportSpec(v: BrowserViewportSpec): void {
  const w = v?.width ?? 0;
  const h = v?.height ?? 0;
  ok(
    isObj(v) &&
      VIEWPORT_PRESETS.has(v.preset ?? "") &&
      isNonNegInt(w) &&
      w <= 3840 &&
      isNonNegInt(h) &&
      h <= 2160 &&
      isWebZoom(v.zoom, 0.25, 3.0),
    "invalid viewport spec",
  );
}

export function validateBrowserPopupLoginView(p: BrowserPopupLoginView): void {
  ok(
    isObj(p) &&
      isWebURL(p.popupUrl, false) &&
      isWebURL(p.openerUrl, false) &&
      isOptDisp(p.openerTitle, MAX_VIEW_TITLE_RUNES) &&
      WALL_KINDS.has(p.wall ?? "") &&
      isOptNonNegInt(p.completedAtUnix),
    "invalid popup login",
  );
}

export function validateBrowserTabView(t: BrowserTabView): void {
  ok(
    isObj(t) &&
      isOpaqueId(t.id) &&
      isOptId(t.sessionId) &&
      isWebURL(t.url, false) &&
      isOptDisp(t.title, MAX_VIEW_TITLE_RUNES),
    "invalid browser tab",
  );
  if (t.viewport !== undefined) validateBrowserViewportSpec(t.viewport);
  if (t.lastPopupLogin !== undefined) validateBrowserPopupLoginView(t.lastPopupLogin);
}

export function validateBrowserElementView(e: BrowserElementView): void {
  ok(
    isObj(e) &&
      isNonNegInt(e.index) &&
      isOptDisp(e.ref, 64) &&
      typeof e.tag === "string" &&
      isValidDisplayText(e.tag, 1, 64) &&
      isOptDisp(e.role, 64) &&
      isOptDisp(e.type, 64) &&
      isOptText(e.text, 2048) &&
      typeof e.selector === "string" &&
      isValidDisplayText(e.selector, 1, 1024) &&
      isOptDisp(e.href, MAX_VIEW_URL_LEN),
    "invalid browser element",
  );
}

export function validateBrowserDialogRecord(d: BrowserDialogRecord): void {
  ok(isObj(d) && typeof d.type === "string" && DIALOG_TYPES.has(d.type) && isOptText(d.message, 4096), "invalid dialog");
}

export function validateBrowserWallInfo(w: BrowserWallInfo): void {
  ok(
    isObj(w) &&
      WALL_KINDS.has(w.kind ?? "") &&
      isOptDisp(w.provider, 128) &&
      isOptDisp(w.reason, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptDisp(w.hint, MAX_VIEW_TITLE_RUNES),
    "invalid wall info",
  );
}

export function validateBrowserAgentLockView(l: BrowserAgentLockView): void {
  const stepIdx = l?.stepIndex ?? 0;
  const stepTot = l?.stepTotal ?? 0;
  ok(
    isObj(l) &&
      typeof l.locked === "boolean" &&
      LOCK_PHASES.has(l.phase ?? "") &&
      isOptId(l.tabId) &&
      isOptDisp(l.actionLabel, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isNonNegInt(stepIdx) &&
      isNonNegInt(stepTot) &&
      stepTot <= MAX_WEB_BROWSER_STEPS &&
      isOptDisp(l.reason, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptNonNegInt(l.updatedAtUnix),
    "invalid agent lock",
  );
}

export function validateBrowserInspectCaptureView(c: BrowserInspectCaptureView): void {
  ok(
    isObj(c) &&
      isOptId(c.tabId) &&
      isWebURL(c.url, false) &&
      isOptDisp(c.title, MAX_VIEW_TITLE_RUNES) &&
      typeof c.selector === "string" &&
      isValidDisplayText(c.selector, 1, 1024) &&
      isOptDisp(c.tag, 64) &&
      isOptText(c.text, 4096) &&
      isOptText(c.outerHtml, 16384) &&
      isOptMedia(c.mediaRef),
    "invalid inspect capture",
  );
  checkMeta(c.styles);
}

export function validateBrowserBookmarkView(b: BrowserBookmarkView): void {
  ok(
    isObj(b) &&
      isOptId(b.id) &&
      typeof b.title === "string" &&
      isValidDisplayText(b.title, 1, MAX_VIEW_SHORT_TEXT_RUNES) &&
      typeof b.url === "string" &&
      isSafeHTTPURL(b.url),
    "invalid bookmark",
  );
}

export function validateBrowserChromeProfileView(p: BrowserChromeProfileView): void {
  ok(
    isObj(p) && isWebProfile(p.dir) && typeof p.displayName === "string" && isValidDisplayText(p.displayName, 1, 256),
    "invalid chrome profile",
  );
}

export function validateBrowserChromeSyncStatusView(s: BrowserChromeSyncStatusView): void {
  ok(
    isObj(s) &&
      typeof s.supported === "boolean" &&
      typeof s.enabled === "boolean" &&
      isOptNonNegInt(s.syncedCount) &&
      isOptNonNegInt(s.skippedPart) &&
      isOptNonNegInt(s.lastSyncAtUnix) &&
      isOptDisp(s.lastErrMessage, MAX_VIEW_SHORT_TEXT_RUNES) &&
      (s.activeProfile === undefined || s.activeProfile === "" || isWebProfile(s.activeProfile)),
    "invalid chrome sync status",
  );
}

export function validateBrowserSettingsView(s: BrowserSettingsView): void {
  ok(
    isObj(s) &&
      typeof s.defaultOpenLinks === "boolean" &&
      isWebZoom(s.defaultZoom, 0.5, 2.0) &&
      SEARCH_ENGINES.has(s.searchEngine ?? "") &&
      isWebSearchURL(s.customSearchUrl) &&
      (s.chromeProfile === undefined || s.chromeProfile === "" || isWebProfile(s.chromeProfile)),
    "invalid browser settings",
  );
  if (s.bookmarks !== undefined) {
    ok(Array.isArray(s.bookmarks) && s.bookmarks.length <= MAX_WEB_BROWSER_BOOKMARKS, "invalid bookmarks");
    for (const b of s.bookmarks) validateBrowserBookmarkView(b);
  }
  if (s.chromeProfiles !== undefined) {
    ok(Array.isArray(s.chromeProfiles) && s.chromeProfiles.length <= 64, "invalid chrome profiles");
    for (const p of s.chromeProfiles) validateBrowserChromeProfileView(p);
  }
  if (s.chromeSyncStatus !== undefined) validateBrowserChromeSyncStatusView(s.chromeSyncStatus);
}

export function validateWebBrowserOpenRequest(req: WebBrowserOpenRequest): void {
  ok(isObj(req) && isOptId(req.sessionId) && isWebURL(req.url, true), "invalid open request");
  if (req.viewport !== undefined) validateBrowserViewportSpec(req.viewport);
}

export function validateWebBrowserOpenResponse(resp: WebBrowserOpenResponse): void {
  ok(isObj(resp), "invalid open response");
  if (!resp.denied || (resp.tab && resp.tab.id)) {
    validateBrowserTabView(resp.tab);
  }
  ok(
    isOptText(resp.text, MAX_VIEW_TEXT_BYTES) &&
      isOptNonNegInt(resp.totalChars) &&
      isOptNonNegInt(resp.offset) &&
      isOptNonNegInt(resp.nextOffset) &&
      isOptDisp(resp.denyReason, MAX_VIEW_TITLE_RUNES),
    "invalid open response meta",
  );
  if (resp.elements !== undefined) {
    ok(Array.isArray(resp.elements) && resp.elements.length <= MAX_WEB_BROWSER_ELEMENTS, "invalid elements");
    for (const el of resp.elements) validateBrowserElementView(el);
  }
  if (resp.dialogs !== undefined) {
    ok(Array.isArray(resp.dialogs) && resp.dialogs.length <= MAX_WEB_BROWSER_DIALOGS, "invalid dialogs");
    for (const d of resp.dialogs) validateBrowserDialogRecord(d);
  }
  if (resp.wall !== undefined) validateBrowserWallInfo(resp.wall);
}

function validateActStepFields(s: WebBrowserActRequest): void {
  const waitMs = s.waitMs ?? 0;
  const timeoutMs = s.timeoutMs ?? 0;
  ok(
    typeof s.action === "string" &&
      ACT_ACTIONS.has(s.action) &&
      WAIT_STATES.has(s.state ?? "") &&
      isOptDisp(s.ref, 64) &&
      isOptDisp(s.toRef, 64) &&
      isOptDisp(s.selector, 1024) &&
      isOptDisp(s.toSelector, 1024) &&
      isOptDisp(s.key, 64) &&
      isOptDisp(s.label, 128) &&
      isOptText(s.text, MAX_VIEW_TEXT_BYTES) &&
      isOptText(s.script, MAX_VIEW_TEXT_BYTES) &&
      isNonNegInt(waitMs) &&
      waitMs <= 10000 &&
      isNonNegInt(timeoutMs) &&
      timeoutMs <= 10000,
    "invalid act step",
  );
}

export function validateWebBrowserActRequest(req: WebBrowserActRequest): void {
  const maxChars = req?.maxChars ?? 0;
  ok(
    isObj(req) &&
      isOptId(req.tabId) &&
      isOptNonNegInt(req.offset) &&
      isNonNegInt(maxChars) &&
      maxChars <= MAX_VIEW_TEXT_BYTES,
    "invalid act request",
  );
  const hasAction = typeof req.action === "string" && req.action.length > 0;
  const hasSteps = Array.isArray(req.steps) && req.steps.length > 0;
  ok(hasAction !== hasSteps, "specify either action or steps");
  if (hasAction) {
    if (req.userInitiated) {
      ok(req.action === "back" || req.action === "forward" || req.action === "reload", "userInitiated only allows back/forward/reload");
    }
    validateActStepFields(req);
    return;
  }
  ok(!req.userInitiated, "userInitiated does not allow batched steps");
  ok((req.steps?.length ?? 0) <= MAX_WEB_BROWSER_STEPS, "steps exceeds max limit");
  for (const step of req.steps ?? []) {
    ok(isObj(step) && (!step.steps || step.steps.length === 0) && !step.userInitiated, "nested steps or userInitiated steps are not allowed");
    validateActStepFields(step);
  }
}

export function validateWebBrowserActResponse(resp: WebBrowserActResponse): void {
  const totalSteps = resp?.totalSteps ?? 0;
  ok(
    isObj(resp) &&
      (resp.denied ? isOptId(resp.tabId) : isOpaqueId(resp.tabId)) &&
      isWebURL(resp.url, false) &&
      isOptDisp(resp.title, MAX_VIEW_TITLE_RUNES) &&
      isOptDisp(resp.action, 64) &&
      typeof resp.ok === "boolean" &&
      isOptText(resp.message, 4096) &&
      isWebStateJSON(resp.value, 32 * 1024) &&
      isOptText(resp.targetText, 2048) &&
      isOptDisp(resp.occludedBy, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptDisp(resp.occludedSelector, 1024) &&
      isOptNonNegInt(resp.completedSteps) &&
      isNonNegInt(totalSteps) &&
      totalSteps <= MAX_WEB_BROWSER_STEPS,
    "invalid act response",
  );
  if (resp.dialogs !== undefined) {
    ok(Array.isArray(resp.dialogs) && resp.dialogs.length <= MAX_WEB_BROWSER_DIALOGS, "invalid dialogs");
    for (const d of resp.dialogs) validateBrowserDialogRecord(d);
  }
  if (resp.page !== undefined) validateWebBrowserOpenResponse(resp.page);
}

export function validateWebBrowserTabsRequest(req: WebBrowserTabsRequest): void {
  const needsTab = req?.op === "switch" || req?.op === "close";
  ok(
    isObj(req) &&
      isOptId(req.sessionId) &&
      typeof req.op === "string" &&
      TABS_OPS.has(req.op) &&
      (needsTab ? isOpaqueId(req.tabId) : isOptId(req.tabId)),
    "invalid tabs request",
  );
}

export function validateWebBrowserTabsResponse(resp: WebBrowserTabsResponse): void {
  const maxTabs = resp?.maxTabs ?? 0;
  ok(
    isObj(resp) &&
      Array.isArray(resp.tabs) &&
      resp.tabs.length <= MAX_WEB_BROWSER_TABS &&
      isOptId(resp.closedId) &&
      isNonNegInt(maxTabs) &&
      maxTabs <= MAX_WEB_BROWSER_TABS,
    "invalid tabs response",
  );
  for (const t of resp.tabs) validateBrowserTabView(t);
  if (resp.activeTab !== undefined) validateBrowserTabView(resp.activeTab);
  if (resp.agentLock !== undefined) validateBrowserAgentLockView(resp.agentLock);
}

export function validateWebBrowserViewportRequest(req: WebBrowserViewportRequest): void {
  ok(isObj(req) && isOptId(req.tabId), "invalid viewport request");
  validateBrowserViewportSpec(req.viewport);
}

export function validateWebBrowserScreenshotRequest(req: WebBrowserScreenshotRequest): void {
  ok(isObj(req) && isOptId(req.tabId), "invalid screenshot request");
}

export function validateWebBrowserScreenshotResponse(resp: WebBrowserScreenshotResponse): void {
  ok(
    isObj(resp) &&
      isOpaqueId(resp.tabId) &&
      isWebURL(resp.url, false) &&
      isOptDisp(resp.title, MAX_VIEW_TITLE_RUNES) &&
      typeof resp.mediaRef === "string" &&
      isSafeMediaRef(resp.mediaRef) &&
      isOptDisp(resp.mime, 128) &&
      isWebDims(resp.width, resp.height) &&
      isOptNonNegInt(resp.bytes),
    "invalid screenshot response",
  );
}

export function validateWebBrowserSettingsRequest(req: WebBrowserSettingsRequest): void {
  ok(
    isObj(req) &&
      typeof req.op === "string" &&
      SETTINGS_OPS.has(req.op) &&
      isOptDisp(req.bookmarkKey, MAX_VIEW_URL_LEN) &&
      isOptId(req.gestureToken),
    "invalid settings request",
  );
  ok(req.op !== "update" || req.settings !== undefined, "update requires settings");
  ok(req.op !== "add_bookmark" || req.bookmark !== undefined, "add_bookmark requires bookmark");
  ok(req.op !== "remove_bookmark" || Boolean(req.bookmarkKey), "remove_bookmark requires bookmarkKey");
  if (req.settings !== undefined) validateBrowserSettingsView(req.settings);
  if (req.bookmark !== undefined) validateBrowserBookmarkView(req.bookmark);
}

export function validateWebBrowserSettingsResponse(resp: WebBrowserSettingsResponse): void {
  ok(isObj(resp), "invalid settings response");
  validateBrowserSettingsView(resp.settings);
}

export function validateWebBrowserLinkRouteRequest(req: WebBrowserLinkRouteRequest): void {
  ok(isObj(req) && typeof req.url === "string" && req.url.length > 0 && validWebChars(req.url, MAX_VIEW_URL_LEN, false), "invalid link route request");
}

export function validateWebBrowserLinkRouteResponse(resp: WebBrowserLinkRouteResponse): void {
  ok(
    isObj(resp) &&
      typeof resp.route === "string" &&
      LINK_ROUTES.has(resp.route) &&
      isOptDisp(resp.scheme, 32) &&
      isOptDisp(resp.reason, MAX_VIEW_SHORT_TEXT_RUNES) &&
      typeof resp.handled === "boolean",
    "invalid link route response",
  );
  if (resp.tab !== undefined) validateBrowserTabView(resp.tab);
}

export function validateWebSurfaceApprovalView(a: WebSurfaceApprovalView): void {
  ok(
    isObj(a) &&
      isOpaqueId(a.approvalId) &&
      typeof a.kind === "string" &&
      APPROVAL_KINDS.has(a.kind) &&
      typeof a.title === "string" &&
      isValidDisplayText(a.title, 1, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptDisp(a.summary, MAX_VIEW_TITLE_RUNES) &&
      isOptDisp(a.origin, MAX_VIEW_URL_LEN) &&
      isOptNonNegInt(a.createdAt),
    "invalid web surface approval",
  );
}

export function validateWebSurfaceStateRequest(req: WebSurfaceStateRequest): void {
  ok(isObj(req) && isOptId(req.resourceId) && isOptNonNegInt(req.mountSeq), "invalid surface state request");
  validateViewPage(req.offset, req.limit);
}

export function validateWebSurfaceStateResponse(resp: WebSurfaceStateResponse): void {
  ok(
    isObj(resp) &&
      typeof resp.mode === "string" &&
      SURFACE_MODES.has(resp.mode) &&
      isOptNonNegInt(resp.mountSeq) &&
      isOptId(resp.activeId) &&
      isOptDisp(resp.notice, MAX_VIEW_SHORT_TEXT_RUNES),
    "invalid surface state response",
  );
  if (resp.artifacts !== undefined) {
    ok(Array.isArray(resp.artifacts) && resp.artifacts.length <= MAX_VIEW_LIST_LIMIT, "invalid artifacts");
    for (const a of resp.artifacts) validatePreviewArtifactView(a);
  }
  if (resp.tabs !== undefined) {
    ok(Array.isArray(resp.tabs) && resp.tabs.length <= MAX_WEB_BROWSER_TABS, "invalid tabs");
    for (const t of resp.tabs) validateBrowserTabView(t);
  }
  if (resp.approvals !== undefined) {
    ok(Array.isArray(resp.approvals) && resp.approvals.length <= MAX_VIEW_LIST_LIMIT, "invalid approvals");
    for (const ap of resp.approvals) validateWebSurfaceApprovalView(ap);
  }
  if (resp.agentLock !== undefined) validateBrowserAgentLockView(resp.agentLock);
  if (resp.inspect !== undefined) validateBrowserInspectCaptureView(resp.inspect);
  if (resp.settings !== undefined) validateBrowserSettingsView(resp.settings);
  if (resp.wall !== undefined) validateBrowserWallInfo(resp.wall);
}

export function validateWebSurfaceActionRequest(req: WebSurfaceActionRequest): void {
  ok(
    isObj(req) &&
      isOpaqueId(req.actionId) &&
      isOptId(req.resourceId) &&
      isOptNonNegInt(req.mountSeq) &&
      isOptText(req.text, MAX_VIEW_TEXT_BYTES) &&
      isOptId(req.gestureToken),
    "invalid surface action request",
  );
  checkMeta(req.params);
}

export function validateWebSurfaceActionResponse(resp: WebSurfaceActionResponse): void {
  ok(
    isObj(resp) &&
      typeof resp.ok === "boolean" &&
      isOptDisp(resp.message, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptId(resp.activeId) &&
      isOptURL(resp.openUrl) &&
      isOptId(resp.openSessionId) &&
      isOptText(resp.draftText, MAX_VIEW_TEXT_BYTES),
    "invalid surface action response",
  );
  if (resp.attachMediaRefs !== undefined) {
    ok(Array.isArray(resp.attachMediaRefs) && resp.attachMediaRefs.length <= MAX_ATTACH_MEDIA_REFS, "invalid attachMediaRefs");
    for (const ref of resp.attachMediaRefs) {
      ok(typeof ref === "string" && isSafeMediaRef(ref), "invalid attachMediaRefs entry");
    }
  }
}

export function validateWebSurfaceSyncMountRequest(req: WebSurfaceSyncMountRequest): void {
  ok(
    isObj(req) &&
      isOptId(req.resourceId) &&
      isNonNegInt(req.mountSeq) &&
      isOptId(req.windowId) &&
      isWebDims(req.width, req.height),
    "invalid sync_mount request",
  );
}

export function validateWebSurfaceSyncMountResponse(resp: WebSurfaceSyncMountResponse): void {
  ok(
    isObj(resp) &&
      typeof resp.ok === "boolean" &&
      isNonNegInt(resp.mountSeq) &&
      isOptId(resp.resourceId) &&
      isOptDisp(resp.message, MAX_VIEW_SHORT_TEXT_RUNES),
    "invalid sync_mount response",
  );
}

export function validateWebSurfaceTweaksRequest(req: WebSurfaceTweaksRequest): void {
  ok(
    isObj(req) && isValidWebPreviewSnapshotId(req.resourceId) && isOptNonNegInt(req.mountSeq),
    "invalid surface tweaks request",
  );
  checkTweakMap(req.values);
}

export function validateWebSurfaceNavigateRequest(req: WebSurfaceNavigateRequest): void {
  ok(
    isObj(req) &&
      isOptId(req.resourceId) &&
      isOptNonNegInt(req.mountSeq) &&
      typeof req.op === "string" &&
      NAVIGATE_OPS.has(req.op),
    "invalid surface navigate request",
  );
  ok(req.op === "goto" ? isWebURL(req.url, true) : req.url === undefined || req.url === "" || isWebURL(req.url, true), "invalid navigate url");
  ok(req.op === "search" ? typeof req.query === "string" && isValidDisplayText(req.query, 1, 1024) : isOptDisp(req.query, 1024), "invalid navigate query");
}

function validateResult<T>(value: T, validate: (v: T) => void): T {
  try {
    validate(value);
  } catch (err) {
    throw new PluginError("invalid_result", err instanceof Error ? err.message : String(err));
  }
  return value;
}

/** 封装 web.preview 全部 8 项受控能力动作的强类型客户端接口（对齐 Go WebPreviewClient）。 */
export interface WebPreviewClient {
  create(req: WebPreviewCreateRequest): Promise<WebPreviewCreateResponse>;
  get(req: WebPreviewGetRequest): Promise<PreviewArtifactView>;
  list(req?: WebPreviewListRequest): Promise<WebPreviewListResponse>;
  setTweaks(req: WebPreviewSetTweaksRequest): Promise<PreviewArtifactView>;
  capture(req: WebPreviewCaptureRequest): Promise<WebPreviewCaptureResponse>;
  drainDirty(req: WebPreviewDrainDirtyRequest): Promise<WebPreviewDrainDirtyResponse>;
  control(req: WebPreviewControlRequest): Promise<PreviewArtifactView>;
  deleteSession(req: WebPreviewDeleteSessionRequest): Promise<void>;
}

/** 基于受控能力调用函数构造 WebPreviewClient（对齐 Go Host.WebPreview）。 */
export function createWebPreviewClient(callCapability: CapabilityCaller): WebPreviewClient {
  const callData = async (action: string, payload?: unknown): Promise<Record<string, unknown>> => {
    const res = await callCapability(CAP_WEB_PREVIEW, action, (payload ?? {}) as Record<string, unknown>);
    return isObj(res.data) ? res.data : {};
  };

  return {
    create: async (req: WebPreviewCreateRequest): Promise<WebPreviewCreateResponse> => {
      validateWebPreviewCreateRequest(req);
      const raw = (await callData(WEB_PREVIEW_ACTION_CREATE, req)) as Partial<WebPreviewCreateResponse>;
      return validateResult(
        {
          artifact: raw.artifact as PreviewArtifactView,
          ok: Boolean(raw.ok),
          exceptions: Array.isArray(raw.exceptions) ? raw.exceptions : [],
          consoleErrors: Array.isArray(raw.consoleErrors) ? raw.consoleErrors : [],
          screenshotRef: raw.screenshotRef,
          width: raw.width,
        },
        validateWebPreviewCreateResponse,
      );
    },
    get: async (req: WebPreviewGetRequest): Promise<PreviewArtifactView> => {
      validateWebPreviewGetRequest(req);
      const raw = (await callData(WEB_PREVIEW_ACTION_GET, req)) as unknown as PreviewArtifactView;
      return validateResult(raw, validatePreviewArtifactView);
    },
    list: async (req: WebPreviewListRequest = {}): Promise<WebPreviewListResponse> => {
      validateWebPreviewListRequest(req);
      const raw = (await callData(WEB_PREVIEW_ACTION_LIST, req)) as Partial<WebPreviewListResponse>;
      return validateResult(
        {
          items: Array.isArray(raw.items) ? raw.items : [],
          total: typeof raw.total === "number" ? raw.total : 0,
          offset: typeof raw.offset === "number" ? raw.offset : 0,
          limit: typeof raw.limit === "number" ? raw.limit : 0,
          hasMore: Boolean(raw.hasMore),
        },
        validateWebPreviewListResponse,
      );
    },
    setTweaks: async (req: WebPreviewSetTweaksRequest): Promise<PreviewArtifactView> => {
      validateWebPreviewSetTweaksRequest(req);
      const raw = (await callData(WEB_PREVIEW_ACTION_SET_TWEAKS, req)) as unknown as PreviewArtifactView;
      return validateResult(raw, validatePreviewArtifactView);
    },
    capture: async (req: WebPreviewCaptureRequest): Promise<WebPreviewCaptureResponse> => {
      validateWebPreviewCaptureRequest(req);
      const raw = (await callData(WEB_PREVIEW_ACTION_CAPTURE, req)) as unknown as WebPreviewCaptureResponse;
      return validateResult(raw, validateWebPreviewCaptureResponse);
    },
    drainDirty: async (req: WebPreviewDrainDirtyRequest): Promise<WebPreviewDrainDirtyResponse> => {
      validateWebPreviewDrainDirtyRequest(req);
      const raw = (await callData(WEB_PREVIEW_ACTION_DRAIN_DIRTY, req)) as Partial<WebPreviewDrainDirtyResponse>;
      return validateResult(
        {
          sessionId: typeof raw.sessionId === "string" ? raw.sessionId : req.sessionId,
          changes: Array.isArray(raw.changes) ? raw.changes : [],
        },
        validateWebPreviewDrainDirtyResponse,
      );
    },
    control: async (req: WebPreviewControlRequest): Promise<PreviewArtifactView> => {
      validateWebPreviewControlRequest(req);
      const raw = (await callData(WEB_PREVIEW_ACTION_CONTROL, req)) as unknown as PreviewArtifactView;
      return validateResult(raw, validatePreviewArtifactView);
    },
    deleteSession: async (req: WebPreviewDeleteSessionRequest): Promise<void> => {
      validateWebPreviewDeleteSessionRequest(req);
      await callData(WEB_PREVIEW_ACTION_DELETE_SESSION, req);
    },
  };
}

/** 封装 web.browser 全部 7 项受控能力动作的强类型客户端接口（对齐 Go WebBrowserClient）。 */
export interface WebBrowserClient {
  open(req: WebBrowserOpenRequest): Promise<WebBrowserOpenResponse>;
  act(req: WebBrowserActRequest): Promise<WebBrowserActResponse>;
  tabs(req: WebBrowserTabsRequest): Promise<WebBrowserTabsResponse>;
  viewport(req: WebBrowserViewportRequest): Promise<BrowserTabView>;
  screenshot(req?: WebBrowserScreenshotRequest): Promise<WebBrowserScreenshotResponse>;
  settings(req: WebBrowserSettingsRequest): Promise<WebBrowserSettingsResponse>;
  linkRoute(req: WebBrowserLinkRouteRequest): Promise<WebBrowserLinkRouteResponse>;
}

/** 基于受控能力调用函数构造 WebBrowserClient（对齐 Go Host.WebBrowser）。 */
export function createWebBrowserClient(callCapability: CapabilityCaller): WebBrowserClient {
  const callData = async (action: string, payload?: unknown): Promise<Record<string, unknown>> => {
    const res = await callCapability(CAP_BROWSER, action, (payload ?? {}) as Record<string, unknown>);
    return isObj(res.data) ? res.data : {};
  };

  return {
    open: async (req: WebBrowserOpenRequest): Promise<WebBrowserOpenResponse> => {
      validateWebBrowserOpenRequest(req);
      const raw = (await callData(WEB_BROWSER_ACTION_OPEN, req)) as Partial<WebBrowserOpenResponse>;
      return validateResult(
        {
          ...(raw as WebBrowserOpenResponse),
          elements: Array.isArray(raw.elements) ? raw.elements : [],
          dialogs: Array.isArray(raw.dialogs) ? raw.dialogs : [],
        },
        validateWebBrowserOpenResponse,
      );
    },
    act: async (req: WebBrowserActRequest): Promise<WebBrowserActResponse> => {
      validateWebBrowserActRequest(req);
      const raw = (await callData(WEB_BROWSER_ACTION_ACT, req)) as Partial<WebBrowserActResponse>;
      const page = raw.page
        ? {
            ...raw.page,
            elements: Array.isArray(raw.page.elements) ? raw.page.elements : [],
            dialogs: Array.isArray(raw.page.dialogs) ? raw.page.dialogs : [],
          }
        : undefined;
      return validateResult(
        {
          ...(raw as WebBrowserActResponse),
          ok: Boolean(raw.ok),
          dialogs: Array.isArray(raw.dialogs) ? raw.dialogs : [],
          page,
        },
        validateWebBrowserActResponse,
      );
    },
    tabs: async (req: WebBrowserTabsRequest): Promise<WebBrowserTabsResponse> => {
      validateWebBrowserTabsRequest(req);
      const raw = (await callData(WEB_BROWSER_ACTION_TABS, req)) as Partial<WebBrowserTabsResponse>;
      return validateResult(
        {
          ...raw,
          tabs: Array.isArray(raw.tabs) ? raw.tabs : [],
        },
        validateWebBrowserTabsResponse,
      );
    },
    viewport: async (req: WebBrowserViewportRequest): Promise<BrowserTabView> => {
      validateWebBrowserViewportRequest(req);
      const raw = (await callData(WEB_BROWSER_ACTION_VIEWPORT, req)) as unknown as BrowserTabView;
      return validateResult(raw, validateBrowserTabView);
    },
    screenshot: async (req: WebBrowserScreenshotRequest = {}): Promise<WebBrowserScreenshotResponse> => {
      validateWebBrowserScreenshotRequest(req);
      const raw = (await callData(WEB_BROWSER_ACTION_SCREENSHOT, req)) as unknown as WebBrowserScreenshotResponse;
      return validateResult(raw, validateWebBrowserScreenshotResponse);
    },
    settings: async (req: WebBrowserSettingsRequest): Promise<WebBrowserSettingsResponse> => {
      validateWebBrowserSettingsRequest(req);
      const raw = (await callData(WEB_BROWSER_ACTION_SETTINGS, req)) as Partial<WebBrowserSettingsResponse>;
      const st = isObj(raw.settings) ? (raw.settings as unknown as BrowserSettingsView) : ({} as BrowserSettingsView);
      return validateResult(
        {
          settings: {
            ...st,
            bookmarks: Array.isArray(st.bookmarks) ? st.bookmarks : [],
            chromeProfiles: Array.isArray(st.chromeProfiles) ? st.chromeProfiles : [],
          },
        },
        validateWebBrowserSettingsResponse,
      );
    },
    linkRoute: async (req: WebBrowserLinkRouteRequest): Promise<WebBrowserLinkRouteResponse> => {
      validateWebBrowserLinkRouteRequest(req);
      const raw = (await callData(WEB_BROWSER_ACTION_LINK_ROUTE, req)) as unknown as WebBrowserLinkRouteResponse;
      return validateResult({ ...raw, handled: Boolean(raw.handled) }, validateWebBrowserLinkRouteResponse);
    },
  };
}

type WebSurfaceRPCHandler<TReq, TResp> = (
  req: TReq,
  rpcReq: UIRPCRequest,
  signal?: AbortSignal,
) => TResp | Promise<TResp>;

/** 汇总 web_surface 通用原生视图全部 5 类强类型 ui.rpc 处理器（对齐 Go WebSurfaceRPCHandlers）。 */
export interface WebSurfaceRPCHandlers {
  state?: WebSurfaceRPCHandler<WebSurfaceStateRequest, WebSurfaceStateResponse>;
  action?: WebSurfaceRPCHandler<WebSurfaceActionRequest, WebSurfaceActionResponse>;
  syncMount?: WebSurfaceRPCHandler<WebSurfaceSyncMountRequest, WebSurfaceSyncMountResponse>;
  tweaks?: WebSurfaceRPCHandler<WebSurfaceTweaksRequest, WebSurfaceActionResponse>;
  navigate?: WebSurfaceRPCHandler<WebSurfaceNavigateRequest, WebSurfaceActionResponse>;
}

const WS_STATE_KEYS = new Set(["resourceId", "mountSeq", "offset", "limit"]);
const WS_ACTION_KEYS = new Set(["actionId", "resourceId", "mountSeq", "text", "gestureToken", "params"]);
const WS_SYNC_MOUNT_KEYS = new Set([
  "resourceId",
  "mountSeq",
  "windowId",
  "popout",
  "isPanel",
  "visible",
  "focused",
  "width",
  "height",
]);
const WS_TWEAKS_KEYS = new Set(["resourceId", "mountSeq", "values", "reset", "send"]);
const WS_NAVIGATE_KEYS = new Set(["resourceId", "mountSeq", "op", "url", "query", "newTab"]);

async function runWebSurfaceRPC<TReq, TResp>(
  rpcReq: UIRPCRequest,
  handler: WebSurfaceRPCHandler<TReq, TResp> | undefined,
  allowedKeys: ReadonlySet<string>,
  validateReq: (req: TReq) => void,
  validateResp: (resp: TResp) => void,
  normalizeResp?: (resp: TResp) => TResp,
  signal?: AbortSignal,
): Promise<ViewRPCDispatchResult> {
  if (!handler) throw new PluginError("unsupported", `ui.rpc method "${rpcReq.method}" handler is not registered`);
  const rawArgs = rpcReq.args === undefined || rpcReq.args === null ? {} : rpcReq.args;
  ok(isObj(rawArgs), `invalid ${rpcReq.method} args: expected object`);
  for (const key of Object.keys(rawArgs)) {
    ok(allowedKeys.has(key), `unknown ${rpcReq.method} field "${key}"`);
  }
  validateReq(rawArgs as TReq);
  let out = await handler(rawArgs as TReq, rpcReq, signal);
  if (normalizeResp) out = normalizeResp(out);
  validateResult(out, validateResp);
  if (Buffer.byteLength(JSON.stringify(out), "utf8") > MAX_PAYLOAD_BYTES) {
    throw new PluginError("invalid_result", "ui.rpc response exceeds 256 KiB payload limit");
  }
  return { handled: true, result: out };
}

/** 按 method 分发 web_surface.* ui.rpc 请求并执行请求/响应边界校验（对齐 Go DispatchWebSurfaceRPC）。 */
export async function dispatchWebSurfaceRPC(
  req: UIRPCRequest,
  handlers: WebSurfaceRPCHandlers,
  signal?: AbortSignal,
): Promise<ViewRPCDispatchResult> {
  switch (req.method) {
    case WEB_SURFACE_RPC_STATE:
      return runWebSurfaceRPC(
        req,
        handlers.state,
        WS_STATE_KEYS,
        validateWebSurfaceStateRequest,
        validateWebSurfaceStateResponse,
        (r) => ({
          ...r,
          artifacts: r.artifacts ?? [],
          tabs: r.tabs ?? [],
          approvals: r.approvals ?? [],
          settings: r.settings
            ? {
                ...r.settings,
                bookmarks: r.settings.bookmarks ?? [],
                chromeProfiles: r.settings.chromeProfiles ?? [],
              }
            : undefined,
        }),
        signal,
      );
    case WEB_SURFACE_RPC_ACTION:
      return runWebSurfaceRPC(
        req,
        handlers.action,
        WS_ACTION_KEYS,
        validateWebSurfaceActionRequest,
        validateWebSurfaceActionResponse,
        undefined,
        signal,
      );
    case WEB_SURFACE_RPC_SYNC_MOUNT:
      return runWebSurfaceRPC(
        req,
        handlers.syncMount,
        WS_SYNC_MOUNT_KEYS,
        validateWebSurfaceSyncMountRequest,
        validateWebSurfaceSyncMountResponse,
        undefined,
        signal,
      );
    case WEB_SURFACE_RPC_TWEAKS:
      return runWebSurfaceRPC(
        req,
        handlers.tweaks,
        WS_TWEAKS_KEYS,
        validateWebSurfaceTweaksRequest,
        validateWebSurfaceActionResponse,
        undefined,
        signal,
      );
    case WEB_SURFACE_RPC_NAVIGATE:
      return runWebSurfaceRPC(
        req,
        handlers.navigate,
        WS_NAVIGATE_KEYS,
        validateWebSurfaceNavigateRequest,
        validateWebSurfaceActionResponse,
        undefined,
        signal,
      );
    default:
      return { handled: false };
  }
}
