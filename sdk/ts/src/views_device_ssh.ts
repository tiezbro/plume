/**
 * Plume ops.ssh 受控能力契约与 terminal_session 标准 ui.rpc 强类型 DTO、
 * 远端路径与安全边界校验器、SSHClient 工厂及 RPC 分发器。
 * 与 Go 契约包 `pkg/pluginapi/views_device_ssh.go` 及 `pkg/pluginsdk/clients_views_device_ssh.go` 严格 1:1 对齐。
 */

import { MAX_PAYLOAD_BYTES, PluginError, isValidDisplayText } from "./protocol.ts";
import type { UIRPCRequest } from "./protocol.ts";
import type { CapabilityCaller } from "./peer.ts";
import {
  MAX_VIEW_LIST_LIMIT,
  MAX_VIEW_META_ENTRIES,
  MAX_VIEW_SHORT_TEXT_RUNES,
  MAX_VIEW_TEXT_BYTES,
  validateViewPage,
} from "./views_device.ts";
import type { ViewRPCDispatchResult } from "./views_device.ts";

export const CAP_SSH = "ops.ssh" as const;

export const SSH_ACTION_LIST_HOSTS = "list_hosts" as const;
export const SSH_ACTION_SAVE_HOST = "save_host" as const;
export const SSH_ACTION_REMOVE_HOST = "remove_host" as const;
export const SSH_ACTION_TOGGLE_FAVORITE = "toggle_favorite" as const;
export const SSH_ACTION_IMPORT_HOSTS = "import_hosts" as const;
export const SSH_ACTION_TRUST_HOST_KEY = "trust_host_key" as const;
export const SSH_ACTION_CONNECT = "connect" as const;
export const SSH_ACTION_DISCONNECT = "disconnect" as const;
export const SSH_ACTION_LIST_SESSIONS = "list_sessions" as const;
export const SSH_ACTION_RUN = "run" as const;
export const SSH_ACTION_LIST_APPROVALS = "list_approvals" as const;
export const SSH_ACTION_RESOLVE_APPROVAL = "resolve_approval" as const;
export const SSH_ACTION_LIST_FILES = "list_files" as const;
export const SSH_ACTION_UPLOAD = "upload" as const;
export const SSH_ACTION_DOWNLOAD = "download" as const;
export const SSH_ACTION_LIST_TRANSFERS = "list_transfers" as const;
export const SSH_ACTION_CANCEL_TRANSFER = "cancel_transfer" as const;
export const SSH_ACTION_RENAME = "rename" as const;
export const SSH_ACTION_DELETE = "delete" as const;
export const SSH_ACTION_SET_METRICS_ACTIVE = "set_metrics_active" as const;

export const TERMINAL_SESSION_RPC_STATE = "terminal_session.state" as const;
export const TERMINAL_SESSION_RPC_CONNECT = "terminal_session.connect" as const;
export const TERMINAL_SESSION_RPC_DISCONNECT = "terminal_session.disconnect" as const;
export const TERMINAL_SESSION_RPC_SAVE_HOST = "terminal_session.save_host" as const;
export const TERMINAL_SESSION_RPC_REMOVE_HOST = "terminal_session.remove_host" as const;
export const TERMINAL_SESSION_RPC_TOGGLE_FAVORITE = "terminal_session.toggle_favorite" as const;
export const TERMINAL_SESSION_RPC_TRUST_HOST_KEY = "terminal_session.trust_host_key" as const;
export const TERMINAL_SESSION_RPC_IMPORT_HOSTS = "terminal_session.import_hosts" as const;
export const TERMINAL_SESSION_RPC_RESOLVE_APPROVAL = "terminal_session.resolve_approval" as const;
export const TERMINAL_SESSION_RPC_SFTP_LIST = "terminal_session.sftp_list" as const;
export const TERMINAL_SESSION_RPC_SFTP_UPLOAD = "terminal_session.sftp_upload" as const;
export const TERMINAL_SESSION_RPC_SFTP_DOWNLOAD = "terminal_session.sftp_download" as const;
export const TERMINAL_SESSION_RPC_SFTP_RENAME = "terminal_session.sftp_rename" as const;
export const TERMINAL_SESSION_RPC_SFTP_DELETE = "terminal_session.sftp_delete" as const;
export const TERMINAL_SESSION_RPC_SFTP_CANCEL = "terminal_session.sftp_cancel" as const;
export const TERMINAL_SESSION_RPC_VISIBILITY = "terminal_session.visibility" as const;
export const TERMINAL_SESSION_RPC_ACTION = "terminal_session.action" as const;

export const MAX_SSH_PORT = 65535;
export const MAX_SSH_REMOTE_PATH_BYTES = 1024;
export const MAX_SSH_LOCAL_PATH_BYTES = 4096;
export const MAX_SSH_PASSWORD_BYTES = 4096;
export const MAX_SSH_HOST_TAGS = 32;
export const MAX_SSH_IMPORT_ROWS = 1000;
export const MAX_SSH_TIMEOUT_SEC = 1800;
export const MAX_SSH_TERM_COLS = 1000;
export const MAX_SSH_TERM_ROWS = 500;
const MAX_SSH_ID_BYTES = 128;

export type SSHTransferDirection = "upload" | "download";
export type SSHTransferState = "pending" | "running" | "completed" | "cancelled" | "failed";

const SSH_TRANSFER_DIR_SET: ReadonlySet<string> = new Set(["upload", "download"]);
const SSH_TRANSFER_STATE_SET: ReadonlySet<string> = new Set([
  "pending",
  "running",
  "completed",
  "cancelled",
  "failed",
]);

export interface SSHMetricsSnapshot {
  cpuPercent: number;
  memUsedBytes: number;
  memTotalBytes: number;
  diskUsedBytes: number;
  diskTotalBytes: number;
  netRxBps: number;
  netTxBps: number;
  updatedAt: number;
  err?: string;
}

/** 面向插件与界面的脱敏主机视图，结构上绝不含 password 或私钥字段。 */
export interface SSHHostView {
  id: string;
  name: string;
  group?: string;
  address: string;
  port: number;
  user: string;
  hasPassword: boolean;
  tags?: string[];
  favorite?: boolean;
  notes?: string;
  lastConnectedAt?: number;
  fingerprint?: string;
}

export interface SSHHostSaveRequest {
  id?: string;
  name: string;
  group?: string;
  address: string;
  port?: number;
  user: string;
  password?: string;
  tags?: string[];
  favorite?: boolean;
  notes?: string;
}

export interface SSHHostListRequest {
  group?: string;
  query?: string;
  offset?: number;
  limit?: number;
}

export interface SSHHostListResponse {
  items: SSHHostView[];
  groups?: string[];
  total: number;
  offset: number;
  limit: number;
  hasMore: boolean;
  recoveredNotice?: string;
}

export interface SSHHostRemoveRequest {
  hostId: string;
}

export interface SSHHostFavoriteRequest {
  hostId: string;
}

export interface SSHHostImportRow {
  name: string;
  address: string;
  port?: number;
  user: string;
  password?: string;
  group?: string;
  tags?: string[];
  notes?: string;
}

/** 批量导入预览/结果单行脱敏回执，结构上绝不含 password 字段。 */
export interface SSHHostImportResultRow {
  rowNum: number;
  name?: string;
  address?: string;
  port?: number;
  user?: string;
  group?: string;
  tags?: string[];
  notes?: string;
  hasFormula?: boolean;
  duplicate?: boolean;
  selectable?: boolean;
  selected?: boolean;
  reason?: string;
}

export interface SSHHostImportRequest {
  filePath?: string;
  gestureToken?: string;
  rows?: SSHHostImportRow[];
  selectedRowNums?: number[];
  commit?: boolean;
}

export interface SSHHostImportResponse {
  rows: SSHHostImportResultRow[];
  validCount: number;
  formulaCount: number;
  errorCount: number;
  duplicateCount: number;
  imported: number;
  skipped: number;
}

export interface SSHTrustHostKeyRequest {
  hostId?: string;
  addr: string;
  keyType: string;
  fingerprint: string;
}

export interface SSHConnectionRef {
  connectionId: string;
  hostId: string;
  hostName: string;
  group?: string;
  user: string;
  addr: string;
  fingerprint?: string;
  connected: boolean;
  connectedAt?: number;
  metrics?: SSHMetricsSnapshot;
}

export interface SSHConnectRequest {
  hostId: string;
  cols?: number;
  rows?: number;
}

export interface SSHConnectResponse {
  session?: SSHConnectionRef;
  hostKeyUnknown?: boolean;
  addr?: string;
  keyType?: string;
  fingerprint?: string;
}

export interface SSHDisconnectRequest {
  connectionId: string;
}

export interface SSHSessionListResponse {
  sessions: SSHConnectionRef[];
}

export interface SSHRunRequest {
  connectionId: string;
  command: string;
  timeoutSec?: number;
  callId?: string;
}

export interface SSHRunResponse {
  connectionId: string;
  hostName?: string;
  user?: string;
  addr?: string;
  proposedCommand?: string;
  executedCommand?: string;
  output?: string;
  exitCode: number;
  unknown?: boolean;
  unknownWhy?: string;
  truncated?: boolean;
  denied?: boolean;
  denyReason?: string;
  durationMs?: number;
}

export interface SSHApprovalView {
  approvalId: string;
  callId?: string;
  sessionId?: string;
  connectionId: string;
  hostId: string;
  hostName: string;
  user: string;
  addr: string;
  fingerprint?: string;
  command: string;
  createdAt?: number;
}

export interface SSHApprovalListResponse {
  approvals: SSHApprovalView[];
}

export interface SSHApprovalResolveRequest {
  approvalId: string;
  approved: boolean;
  editedCommand?: string;
  rejectReason?: string;
}

export interface SSHFileEntry {
  name: string;
  path: string;
  size: number;
  isDir?: boolean;
  mode?: number;
  modTimeUnix?: number;
}

export interface SSHFileListRequest {
  connectionId: string;
  path?: string;
  offset?: number;
  limit?: number;
}

export interface SSHFileListResponse {
  connectionId: string;
  path: string;
  homeDir?: string;
  items: SSHFileEntry[];
  total: number;
  offset: number;
  limit: number;
  hasMore: boolean;
}

export interface SSHTransferView {
  transferId: string;
  connectionId: string;
  direction: SSHTransferDirection;
  remotePath: string;
  localPath: string;
  bytesDone: number;
  totalBytes: number;
  state: SSHTransferState;
  error?: string;
  updatedAtUnix?: number;
}

export interface SSHUploadRequest {
  connectionId: string;
  localPath: string;
  remoteDir: string;
  gestureToken?: string;
  wait?: boolean;
}

export interface SSHDownloadRequest {
  connectionId: string;
  remotePath: string;
  localDir: string;
  gestureToken?: string;
  wait?: boolean;
}

export interface SSHTransferListRequest {
  connectionId?: string;
  transferId?: string;
}

export interface SSHTransferListResponse {
  transfers: SSHTransferView[];
}

export interface SSHCancelTransferRequest {
  transferId: string;
}

export interface SSHRenameRequest {
  connectionId: string;
  oldPath: string;
  newPath: string;
}

export interface SSHDeleteRequest {
  connectionId: string;
  remotePath: string;
  isDir?: boolean;
}

export interface SSHMetricsActiveRequest {
  active: boolean;
  connectionId?: string;
}

export interface TerminalSessionStateRequest {
  group?: string;
  query?: string;
  connectionId?: string;
  sftpPath?: string;
  offset?: number;
  limit?: number;
}

export interface TerminalSessionStateResponse {
  hosts: SSHHostView[];
  groups?: string[];
  totalHosts: number;
  sessions: SSHConnectionRef[];
  approvals: SSHApprovalView[];
  transfers: SSHTransferView[];
  activeConnectionId?: string;
  metricsPaused?: boolean;
  recoveredNotice?: string;
}

export interface TerminalSessionVisibilityRequest {
  visible: boolean;
  focused: boolean;
  connectionId?: string;
}

export interface TerminalSessionActionRequest {
  actionId: string;
  connectionId?: string;
  hostId?: string;
  text?: string;
  params?: Record<string, string>;
}

export interface TerminalSessionActionResponse {
  ok: boolean;
  message?: string;
  refresh?: boolean;
  openSessionId?: string;
  draftText?: string;
}

const isObj = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);

function validSSHChars(s: unknown, maxBytes: number, allowCRLF: boolean): s is string {
  if (typeof s !== "string" || Buffer.byteLength(s, "utf8") > maxBytes) return false;
  for (const ch of s) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp === 0x7f || (cp >= 0x80 && cp <= 0x9f) || (cp >= 0xd800 && cp <= 0xdfff)) return false;
    if (cp < 0x20 && (!allowCRLF || (cp !== 0x0a && cp !== 0x0d && cp !== 0x09))) return false;
  }
  return true;
}

function isSafeSSHPath(p: unknown, maxBytes: number, allowBackslash: boolean): p is string {
  if (typeof p !== "string" || p.length === 0) return false;
  if (!allowBackslash && p.includes("\\")) return false;
  if (!validSSHChars(p, maxBytes, false)) return false;
  return !`/${p.replaceAll("\\", "/")}/`.includes("/../");
}

/** 校验远端 POSIX/SFTP 路径安全（对齐 pkg/pluginapi.IsSafeSSHRemotePath）。 */
export function isSafeSSHRemotePath(p: string): boolean {
  return isSafeSSHPath(p, MAX_SSH_REMOTE_PATH_BYTES, false);
}

const ok = (cond: boolean, msg: string): void => {
  if (!cond) throw new PluginError("invalid_argument", msg);
};

const isOpaqueId = (v: unknown): v is string =>
  typeof v === "string" &&
  Buffer.byteLength(v, "utf8") <= MAX_SSH_ID_BYTES &&
  isValidDisplayText(v, 1, MAX_SSH_ID_BYTES);

const isOptId = (v: unknown): boolean => v === undefined || v === "" || isOpaqueId(v);
const isOptDisp = (v: unknown, max: number): boolean =>
  v === undefined || v === "" || (typeof v === "string" && isValidDisplayText(v, 1, max));
const isSSHAddr = (v: unknown): v is string =>
  typeof v === "string" &&
  isValidDisplayText(v, 1, MAX_VIEW_SHORT_TEXT_RUNES) &&
  !v.includes(" ") &&
  !v.includes("\t");
const isOptAddr = (v: unknown): boolean => v === undefined || v === "" || isSSHAddr(v);
const isOptText = (v: unknown, max: number): boolean =>
  v === undefined || v === "" || validSSHChars(v, max, true);
const isSSHCmd = (v: unknown): boolean =>
  typeof v === "string" && v.trim() !== "" && validSSHChars(v, MAX_VIEW_TEXT_BYTES, true);
const isSSHOut = (v: unknown): boolean => {
  if (v === undefined || v === "") return true;
  if (typeof v !== "string" || Buffer.byteLength(v, "utf8") > MAX_VIEW_TEXT_BYTES) return false;
  for (const ch of v) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp === 0 || (cp >= 0xd800 && cp <= 0xdfff)) return false;
  }
  return true;
};
const isNonNegInt = (v: unknown): boolean =>
  typeof v === "number" && Number.isSafeInteger(v) && v >= 0;
const isOptNonNegInt = (v: unknown): boolean => v === undefined || isNonNegInt(v);
const isNonNegFinite = (v: unknown): boolean =>
  typeof v === "number" && Number.isFinite(v) && v >= 0;

function checkStrs(vals: unknown, maxItems: number, maxRunes: number, msg: string): void {
  if (vals === undefined) return;
  ok(Array.isArray(vals) && vals.length <= maxItems, msg);
  for (const s of vals as unknown[]) {
    ok(typeof s === "string" && isValidDisplayText(s, 1, maxRunes), msg);
  }
}

function checkMeta(m: unknown): void {
  if (m === undefined) return;
  ok(isObj(m), "params must be an object");
  const entries = Object.entries(m);
  ok(entries.length <= MAX_VIEW_META_ENTRIES, "params exceeds max entries");
  for (const [k, v] of entries) {
    ok(
      isValidDisplayText(k, 1, 64) &&
        typeof v === "string" &&
        (v === "" || isValidDisplayText(v, 1, MAX_VIEW_SHORT_TEXT_RUNES)),
      "invalid params entry",
    );
  }
}

function checkHostCore(
  h: { name?: unknown; group?: unknown; address?: unknown; port?: unknown; user?: unknown; notes?: unknown; tags?: unknown },
  minPort: number,
): void {
  ok(typeof h.name === "string" && isValidDisplayText(h.name, 1, MAX_VIEW_SHORT_TEXT_RUNES), "invalid host name");
  ok(isSSHAddr(h.address), "invalid host address");
  const port = h.port === undefined ? 0 : h.port;
  ok(typeof port === "number" && Number.isSafeInteger(port) && port >= minPort && port <= MAX_SSH_PORT, "invalid host port");
  ok(typeof h.user === "string" && isValidDisplayText(h.user, 1, 128), "invalid host user");
  ok(isOptDisp(h.group, MAX_VIEW_SHORT_TEXT_RUNES) && isOptText(h.notes, MAX_VIEW_TEXT_BYTES), "invalid host meta");
  checkStrs(h.tags, MAX_SSH_HOST_TAGS, 64, "invalid host tags");
}

export function validateSSHMetricsSnapshot(m: SSHMetricsSnapshot): void {
  ok(isObj(m), "metrics must be an object");
  ok(isNonNegFinite(m.cpuPercent) && isNonNegFinite(m.netRxBps) && isNonNegFinite(m.netTxBps), "invalid metrics rate");
  ok(
    isNonNegInt(m.memUsedBytes) &&
      isNonNegInt(m.memTotalBytes) &&
      isNonNegInt(m.diskUsedBytes) &&
      isNonNegInt(m.diskTotalBytes),
    "invalid metrics bytes",
  );
  ok(isNonNegInt(m.updatedAt) && isOptDisp(m.err, MAX_VIEW_SHORT_TEXT_RUNES), "invalid metrics metadata");
}

export function validateSSHHostView(h: SSHHostView): void {
  ok(isObj(h) && isOpaqueId(h.id), "invalid host id");
  checkHostCore(h, 1);
  ok(isOptNonNegInt(h.lastConnectedAt) && isOptDisp(h.fingerprint, MAX_VIEW_SHORT_TEXT_RUNES), "invalid host meta");
}

export function validateSSHHostSaveRequest(req: SSHHostSaveRequest): void {
  ok(isObj(req) && isOptId(req.id), "invalid host save request");
  checkHostCore(req, 0);
  ok(req.password === undefined || req.password === "" || validSSHChars(req.password, MAX_SSH_PASSWORD_BYTES, false), "invalid host password");
}

export function validateSSHHostListRequest(req: SSHHostListRequest): void {
  ok(isObj(req), "request must be an object");
  validateViewPage(req.offset, req.limit);
  ok(isOptDisp(req.group, MAX_VIEW_SHORT_TEXT_RUNES) && isOptDisp(req.query, MAX_VIEW_SHORT_TEXT_RUNES), "invalid host filter");
}

export function validateSSHHostListResponse(resp: SSHHostListResponse): void {
  ok(isObj(resp) && isNonNegInt(resp.total) && isOptDisp(resp.recoveredNotice, MAX_VIEW_SHORT_TEXT_RUNES), "invalid host list response");
  validateViewPage(resp.offset, resp.limit);
  checkStrs(resp.groups, MAX_VIEW_LIST_LIMIT, MAX_VIEW_SHORT_TEXT_RUNES, "invalid groups");
  ok(Array.isArray(resp.items) && resp.items.length <= MAX_VIEW_LIST_LIMIT, "invalid items");
  for (const item of resp.items) validateSSHHostView(item);
}

export function validateSSHHostRemoveRequest(req: SSHHostRemoveRequest): void {
  ok(isObj(req) && isOpaqueId(req.hostId), "invalid hostId");
}

export function validateSSHHostFavoriteRequest(req: SSHHostFavoriteRequest): void {
  ok(isObj(req) && isOpaqueId(req.hostId), "invalid hostId");
}

export function validateSSHHostImportRow(row: SSHHostImportRow): void {
  ok(isObj(row), "import row must be an object");
  checkHostCore(row, 0);
  ok(row.password === undefined || row.password === "" || validSSHChars(row.password, MAX_SSH_PASSWORD_BYTES, false), "invalid import password");
}

export function validateSSHHostImportResultRow(row: SSHHostImportResultRow): void {
  ok(isObj(row) && isNonNegInt(row.rowNum), "invalid import result row");
  const port = row.port === undefined ? 0 : row.port;
  ok(typeof port === "number" && Number.isSafeInteger(port) && port >= 0 && port <= MAX_SSH_PORT, "invalid import port");
  ok(
    isOptDisp(row.name, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptDisp(row.address, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptDisp(row.user, 128) &&
      isOptDisp(row.group, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptDisp(row.reason, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptText(row.notes, MAX_VIEW_TEXT_BYTES),
    "invalid import result text",
  );
  checkStrs(row.tags, MAX_SSH_HOST_TAGS, 64, "invalid import result tags");
}

export function validateSSHHostImportRequest(req: SSHHostImportRequest): void {
  ok(isObj(req), "import request must be an object");
  const hasFile = typeof req.filePath === "string" && req.filePath.length > 0;
  const hasRows = Array.isArray(req.rows) && req.rows.length > 0;
  ok(hasFile || hasRows, "import requires filePath or rows");
  ok(!hasFile || isSafeSSHPath(req.filePath, MAX_SSH_LOCAL_PATH_BYTES, true), "unsafe import filePath");
  ok(isOptId(req.gestureToken), "invalid gestureToken");
  if (req.selectedRowNums !== undefined) {
    ok(Array.isArray(req.selectedRowNums) && req.selectedRowNums.length <= MAX_SSH_IMPORT_ROWS, "invalid selectedRowNums");
    for (const num of req.selectedRowNums) {
      ok(typeof num === "number" && Number.isSafeInteger(num) && num >= 1, "invalid selectedRowNum");
    }
  }
  if (req.rows !== undefined) {
    ok(Array.isArray(req.rows) && req.rows.length <= MAX_SSH_IMPORT_ROWS, "invalid import rows");
    for (const row of req.rows) validateSSHHostImportRow(row);
  }
}

export function validateSSHHostImportResponse(resp: SSHHostImportResponse): void {
  ok(
    isObj(resp) &&
      isNonNegInt(resp.validCount) &&
      isNonNegInt(resp.formulaCount) &&
      isNonNegInt(resp.errorCount) &&
      isNonNegInt(resp.duplicateCount) &&
      isNonNegInt(resp.imported) &&
      isNonNegInt(resp.skipped),
    "invalid import counts",
  );
  ok(Array.isArray(resp.rows) && resp.rows.length <= MAX_SSH_IMPORT_ROWS, "invalid import rows");
  for (const row of resp.rows) validateSSHHostImportResultRow(row);
}

export function validateSSHTrustHostKeyRequest(req: SSHTrustHostKeyRequest): void {
  ok(
    isObj(req) &&
      isOptId(req.hostId) &&
      isSSHAddr(req.addr) &&
      typeof req.keyType === "string" &&
      isValidDisplayText(req.keyType, 1, 64) &&
      typeof req.fingerprint === "string" &&
      isValidDisplayText(req.fingerprint, 1, MAX_VIEW_SHORT_TEXT_RUNES),
    "invalid trust host key request",
  );
}

export function validateSSHConnectionRef(c: SSHConnectionRef): void {
  ok(
    isObj(c) &&
      isOpaqueId(c.connectionId) &&
      isOpaqueId(c.hostId) &&
      typeof c.hostName === "string" &&
      isValidDisplayText(c.hostName, 1, MAX_VIEW_SHORT_TEXT_RUNES) &&
      typeof c.user === "string" &&
      isValidDisplayText(c.user, 1, 128) &&
      isSSHAddr(c.addr) &&
      isOptDisp(c.group, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptDisp(c.fingerprint, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptNonNegInt(c.connectedAt),
    "invalid connection ref",
  );
  if (c.metrics !== undefined) validateSSHMetricsSnapshot(c.metrics);
}

export function validateSSHConnectRequest(req: SSHConnectRequest): void {
  ok(isObj(req) && isOpaqueId(req.hostId), "invalid hostId");
  const cols = req.cols ?? 0;
  const rows = req.rows ?? 0;
  ok(
    typeof cols === "number" &&
      Number.isSafeInteger(cols) &&
      cols >= 0 &&
      cols <= MAX_SSH_TERM_COLS &&
      typeof rows === "number" &&
      Number.isSafeInteger(rows) &&
      rows >= 0 &&
      rows <= MAX_SSH_TERM_ROWS,
    "invalid terminal size",
  );
}

export function validateSSHConnectResponse(resp: SSHConnectResponse): void {
  ok(isObj(resp), "response must be an object");
  if (resp.hostKeyUnknown) {
    ok(
      isSSHAddr(resp.addr) &&
        typeof resp.keyType === "string" &&
        isValidDisplayText(resp.keyType, 1, 64) &&
        typeof resp.fingerprint === "string" &&
        isValidDisplayText(resp.fingerprint, 1, MAX_VIEW_SHORT_TEXT_RUNES),
      "invalid host key challenge",
    );
    if (resp.session !== undefined && resp.session.connectionId) {
      validateSSHConnectionRef(resp.session);
    }
    return;
  }
  ok(resp.session !== undefined, "connect response requires session");
  validateSSHConnectionRef(resp.session as SSHConnectionRef);
  ok(isOptAddr(resp.addr) && isOptDisp(resp.keyType, 64) && isOptDisp(resp.fingerprint, MAX_VIEW_SHORT_TEXT_RUNES), "invalid connect response");
}

export function validateSSHDisconnectRequest(req: SSHDisconnectRequest): void {
  ok(isObj(req) && isOpaqueId(req.connectionId), "invalid connectionId");
}

export function validateSSHSessionListResponse(resp: SSHSessionListResponse): void {
  ok(isObj(resp) && Array.isArray(resp.sessions) && resp.sessions.length <= MAX_VIEW_LIST_LIMIT, "invalid sessions");
  for (const s of resp.sessions) validateSSHConnectionRef(s);
}

export function validateSSHRunRequest(req: SSHRunRequest): void {
  const timeout = req?.timeoutSec ?? 0;
  ok(
    isObj(req) &&
      isOpaqueId(req.connectionId) &&
      isOptId(req.callId) &&
      typeof timeout === "number" &&
      Number.isSafeInteger(timeout) &&
      timeout >= 0 &&
      timeout <= MAX_SSH_TIMEOUT_SEC &&
      isSSHCmd(req.command),
    "invalid run request",
  );
}

export function validateSSHRunResponse(resp: SSHRunResponse): void {
  ok(
    isObj(resp) &&
      isOpaqueId(resp.connectionId) &&
      isOptAddr(resp.addr) &&
      isOptDisp(resp.hostName, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptDisp(resp.user, 128) &&
      isOptDisp(resp.unknownWhy, 64) &&
      isOptDisp(resp.denyReason, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptText(resp.proposedCommand, MAX_VIEW_TEXT_BYTES) &&
      isOptText(resp.executedCommand, MAX_VIEW_TEXT_BYTES) &&
      isSSHOut(resp.output) &&
      typeof resp.exitCode === "number" &&
      Number.isSafeInteger(resp.exitCode) &&
      isOptNonNegInt(resp.durationMs),
    "invalid run response",
  );
}

export function validateSSHApprovalView(a: SSHApprovalView): void {
  ok(
    isObj(a) &&
      isOpaqueId(a.approvalId) &&
      isOpaqueId(a.connectionId) &&
      isOpaqueId(a.hostId) &&
      isOptId(a.callId) &&
      isOptId(a.sessionId) &&
      typeof a.hostName === "string" &&
      isValidDisplayText(a.hostName, 1, MAX_VIEW_SHORT_TEXT_RUNES) &&
      typeof a.user === "string" &&
      isValidDisplayText(a.user, 1, 128) &&
      isSSHAddr(a.addr) &&
      isOptDisp(a.fingerprint, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isSSHCmd(a.command) &&
      isOptNonNegInt(a.createdAt),
    "invalid approval view",
  );
}

export function validateSSHApprovalListResponse(resp: SSHApprovalListResponse): void {
  ok(isObj(resp) && Array.isArray(resp.approvals) && resp.approvals.length <= MAX_VIEW_LIST_LIMIT, "invalid approvals");
  for (const a of resp.approvals) validateSSHApprovalView(a);
}

export function validateSSHApprovalResolveRequest(req: SSHApprovalResolveRequest): void {
  ok(
    isObj(req) &&
      isOpaqueId(req.approvalId) &&
      typeof req.approved === "boolean" &&
      isOptText(req.editedCommand, MAX_VIEW_TEXT_BYTES) &&
      isOptDisp(req.rejectReason, MAX_VIEW_SHORT_TEXT_RUNES),
    "invalid resolve approval request",
  );
}

export function validateSSHFileEntry(e: SSHFileEntry): void {
  ok(
    isObj(e) &&
      typeof e.name === "string" &&
      isValidDisplayText(e.name, 1, MAX_VIEW_SHORT_TEXT_RUNES) &&
      !e.name.includes("/") &&
      !e.name.includes("\\") &&
      e.name !== "." &&
      e.name !== ".." &&
      isSafeSSHRemotePath(e.path) &&
      isNonNegInt(e.size) &&
      isOptNonNegInt(e.mode) &&
      isOptNonNegInt(e.modTimeUnix),
    "invalid file entry",
  );
}

export function validateSSHFileListRequest(req: SSHFileListRequest): void {
  ok(
    isObj(req) &&
      isOpaqueId(req.connectionId) &&
      (req.path === undefined || req.path === "" || isSafeSSHRemotePath(req.path)),
    "invalid file list request",
  );
  validateViewPage(req.offset, req.limit);
}

export function validateSSHFileListResponse(resp: SSHFileListResponse): void {
  ok(
    isObj(resp) &&
      isOpaqueId(resp.connectionId) &&
      isSafeSSHRemotePath(resp.path) &&
      (resp.homeDir === undefined || resp.homeDir === "" || isSafeSSHRemotePath(resp.homeDir)) &&
      isNonNegInt(resp.total),
    "invalid file list response",
  );
  validateViewPage(resp.offset, resp.limit);
  ok(Array.isArray(resp.items) && resp.items.length <= MAX_VIEW_LIST_LIMIT, "invalid file items");
  for (const item of resp.items) validateSSHFileEntry(item);
}

export function validateSSHTransferView(t: SSHTransferView): void {
  ok(
    isObj(t) &&
      isOpaqueId(t.transferId) &&
      isOpaqueId(t.connectionId) &&
      typeof t.direction === "string" &&
      SSH_TRANSFER_DIR_SET.has(t.direction) &&
      typeof t.state === "string" &&
      SSH_TRANSFER_STATE_SET.has(t.state) &&
      isSafeSSHRemotePath(t.remotePath) &&
      isSafeSSHPath(t.localPath, MAX_SSH_LOCAL_PATH_BYTES, true) &&
      isNonNegInt(t.bytesDone) &&
      isNonNegInt(t.totalBytes) &&
      isOptNonNegInt(t.updatedAtUnix) &&
      isOptDisp(t.error, MAX_VIEW_SHORT_TEXT_RUNES),
    "invalid transfer view",
  );
}

export function validateSSHUploadRequest(req: SSHUploadRequest): void {
  ok(
    isObj(req) &&
      isOpaqueId(req.connectionId) &&
      isOptId(req.gestureToken) &&
      isSafeSSHPath(req.localPath, MAX_SSH_LOCAL_PATH_BYTES, true) &&
      isSafeSSHRemotePath(req.remoteDir),
    "invalid upload request",
  );
}

export function validateSSHDownloadRequest(req: SSHDownloadRequest): void {
  ok(
    isObj(req) &&
      isOpaqueId(req.connectionId) &&
      isOptId(req.gestureToken) &&
      isSafeSSHRemotePath(req.remotePath) &&
      isSafeSSHPath(req.localDir, MAX_SSH_LOCAL_PATH_BYTES, true),
    "invalid download request",
  );
}

export function validateSSHTransferListRequest(req: SSHTransferListRequest): void {
  ok(isObj(req) && isOptId(req.connectionId) && isOptId(req.transferId), "invalid transfer list request");
}

export function validateSSHTransferListResponse(resp: SSHTransferListResponse): void {
  ok(isObj(resp) && Array.isArray(resp.transfers) && resp.transfers.length <= MAX_VIEW_LIST_LIMIT, "invalid transfers");
  for (const t of resp.transfers) validateSSHTransferView(t);
}

export function validateSSHCancelTransferRequest(req: SSHCancelTransferRequest): void {
  ok(isObj(req) && isOpaqueId(req.transferId), "invalid transferId");
}

export function validateSSHRenameRequest(req: SSHRenameRequest): void {
  ok(
    isObj(req) && isOpaqueId(req.connectionId) && isSafeSSHRemotePath(req.oldPath) && isSafeSSHRemotePath(req.newPath),
    "invalid rename request",
  );
}

export function validateSSHDeleteRequest(req: SSHDeleteRequest): void {
  ok(
    isObj(req) && isOpaqueId(req.connectionId) && isSafeSSHRemotePath(req.remotePath) && req.remotePath !== "/",
    "invalid delete request",
  );
}

export function validateSSHMetricsActiveRequest(req: SSHMetricsActiveRequest): void {
  ok(isObj(req) && typeof req.active === "boolean" && isOptId(req.connectionId), "invalid metrics active request");
}

export function validateTerminalSessionStateRequest(req: TerminalSessionStateRequest): void {
  ok(
    isObj(req) &&
      isOptDisp(req.group, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptDisp(req.query, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptId(req.connectionId) &&
      (req.sftpPath === undefined || req.sftpPath === "" || isSafeSSHRemotePath(req.sftpPath)),
    "invalid terminal session state request",
  );
  validateViewPage(req.offset, req.limit);
}

export function validateTerminalSessionStateResponse(resp: TerminalSessionStateResponse): void {
  ok(
    isObj(resp) &&
      isNonNegInt(resp.totalHosts) &&
      isOptId(resp.activeConnectionId) &&
      isOptDisp(resp.recoveredNotice, MAX_VIEW_SHORT_TEXT_RUNES),
    "invalid terminal session state response",
  );
  checkStrs(resp.groups, MAX_VIEW_LIST_LIMIT, MAX_VIEW_SHORT_TEXT_RUNES, "invalid groups");
  ok(Array.isArray(resp.hosts) && resp.hosts.length <= MAX_VIEW_LIST_LIMIT, "invalid hosts");
  for (const h of resp.hosts) validateSSHHostView(h);
  ok(Array.isArray(resp.sessions) && resp.sessions.length <= MAX_VIEW_LIST_LIMIT, "invalid sessions");
  for (const s of resp.sessions) validateSSHConnectionRef(s);
  ok(Array.isArray(resp.approvals) && resp.approvals.length <= MAX_VIEW_LIST_LIMIT, "invalid approvals");
  for (const a of resp.approvals) validateSSHApprovalView(a);
  ok(Array.isArray(resp.transfers) && resp.transfers.length <= MAX_VIEW_LIST_LIMIT, "invalid transfers");
  for (const t of resp.transfers) validateSSHTransferView(t);
}

export function validateTerminalSessionVisibilityRequest(req: TerminalSessionVisibilityRequest): void {
  ok(
    isObj(req) && typeof req.visible === "boolean" && typeof req.focused === "boolean" && isOptId(req.connectionId),
    "invalid visibility request",
  );
}

export function validateTerminalSessionActionRequest(req: TerminalSessionActionRequest): void {
  ok(
    isObj(req) &&
      isOpaqueId(req.actionId) &&
      isOptId(req.connectionId) &&
      isOptId(req.hostId) &&
      isOptText(req.text, MAX_VIEW_TEXT_BYTES),
    "invalid action request",
  );
  checkMeta(req.params);
}

export function validateTerminalSessionActionResponse(resp: TerminalSessionActionResponse): void {
  ok(
    isObj(resp) &&
      typeof resp.ok === "boolean" &&
      isOptDisp(resp.message, MAX_VIEW_SHORT_TEXT_RUNES) &&
      isOptId(resp.openSessionId) &&
      isOptText(resp.draftText, MAX_VIEW_TEXT_BYTES),
    "invalid action response",
  );
}

/** 封装 ops.ssh 全部 20 项受控能力动作的强类型客户端接口（对齐 Go pluginsdk.SSHClient）。 */
export interface SSHClient {
  listHosts(req?: SSHHostListRequest): Promise<SSHHostListResponse>;
  saveHost(req: SSHHostSaveRequest): Promise<SSHHostView>;
  removeHost(req: SSHHostRemoveRequest): Promise<void>;
  toggleFavorite(req: SSHHostFavoriteRequest): Promise<SSHHostView>;
  importHosts(req: SSHHostImportRequest): Promise<SSHHostImportResponse>;
  trustHostKey(req: SSHTrustHostKeyRequest): Promise<void>;
  connect(req: SSHConnectRequest): Promise<SSHConnectResponse>;
  disconnect(req: SSHDisconnectRequest): Promise<void>;
  listSessions(): Promise<SSHSessionListResponse>;
  run(req: SSHRunRequest): Promise<SSHRunResponse>;
  listApprovals(): Promise<SSHApprovalListResponse>;
  resolveApproval(req: SSHApprovalResolveRequest): Promise<void>;
  listFiles(req: SSHFileListRequest): Promise<SSHFileListResponse>;
  upload(req: SSHUploadRequest): Promise<SSHTransferView>;
  download(req: SSHDownloadRequest): Promise<SSHTransferView>;
  listTransfers(req?: SSHTransferListRequest): Promise<SSHTransferListResponse>;
  cancelTransfer(req: SSHCancelTransferRequest): Promise<void>;
  rename(req: SSHRenameRequest): Promise<void>;
  delete(req: SSHDeleteRequest): Promise<void>;
  setMetricsActive(req: SSHMetricsActiveRequest): Promise<void>;
}

function validateResult<T>(value: T, validate: (v: T) => void): T {
  try {
    validate(value);
  } catch (err) {
    throw new PluginError("invalid_result", err instanceof Error ? err.message : String(err));
  }
  return value;
}

/** 基于受控能力调用函数构造 SSHClient（对齐 Go pluginsdk.Host.SSH）。 */
export function createSSHClient(callCapability: CapabilityCaller): SSHClient {
  const callData = async (action: string, payload?: unknown): Promise<Record<string, unknown>> => {
    const res = await callCapability(CAP_SSH, action, (payload ?? {}) as Record<string, unknown>);
    return isObj(res.data) ? res.data : {};
  };

  return {
    listHosts: async (req: SSHHostListRequest = {}): Promise<SSHHostListResponse> => {
      validateSSHHostListRequest(req);
      const raw = (await callData(SSH_ACTION_LIST_HOSTS, req)) as Partial<SSHHostListResponse>;
      return validateResult(
        {
          items: Array.isArray(raw.items) ? raw.items : [],
          groups: Array.isArray(raw.groups) ? raw.groups : [],
          total: typeof raw.total === "number" ? raw.total : 0,
          offset: typeof raw.offset === "number" ? raw.offset : 0,
          limit: typeof raw.limit === "number" ? raw.limit : 0,
          hasMore: Boolean(raw.hasMore),
        },
        validateSSHHostListResponse,
      );
    },
    saveHost: async (req: SSHHostSaveRequest): Promise<SSHHostView> => {
      validateSSHHostSaveRequest(req);
      const raw = (await callData(SSH_ACTION_SAVE_HOST, req)) as unknown as SSHHostView;
      return validateResult(raw, validateSSHHostView);
    },
    removeHost: async (req: SSHHostRemoveRequest): Promise<void> => {
      validateSSHHostRemoveRequest(req);
      await callData(SSH_ACTION_REMOVE_HOST, req);
    },
    toggleFavorite: async (req: SSHHostFavoriteRequest): Promise<SSHHostView> => {
      validateSSHHostFavoriteRequest(req);
      const raw = (await callData(SSH_ACTION_TOGGLE_FAVORITE, req)) as unknown as SSHHostView;
      return validateResult(raw, validateSSHHostView);
    },
    importHosts: async (req: SSHHostImportRequest): Promise<SSHHostImportResponse> => {
      validateSSHHostImportRequest(req);
      const raw = (await callData(SSH_ACTION_IMPORT_HOSTS, req)) as Partial<SSHHostImportResponse>;
      return validateResult(
        {
          rows: Array.isArray(raw.rows) ? raw.rows : [],
          validCount: typeof raw.validCount === "number" ? raw.validCount : 0,
          formulaCount: typeof raw.formulaCount === "number" ? raw.formulaCount : 0,
          errorCount: typeof raw.errorCount === "number" ? raw.errorCount : 0,
          duplicateCount: typeof raw.duplicateCount === "number" ? raw.duplicateCount : 0,
          imported: typeof raw.imported === "number" ? raw.imported : 0,
          skipped: typeof raw.skipped === "number" ? raw.skipped : 0,
        },
        validateSSHHostImportResponse,
      );
    },
    trustHostKey: async (req: SSHTrustHostKeyRequest): Promise<void> => {
      validateSSHTrustHostKeyRequest(req);
      await callData(SSH_ACTION_TRUST_HOST_KEY, req);
    },
    connect: async (req: SSHConnectRequest): Promise<SSHConnectResponse> => {
      validateSSHConnectRequest(req);
      const raw = (await callData(SSH_ACTION_CONNECT, req)) as unknown as SSHConnectResponse;
      return validateResult(raw, validateSSHConnectResponse);
    },
    disconnect: async (req: SSHDisconnectRequest): Promise<void> => {
      validateSSHDisconnectRequest(req);
      await callData(SSH_ACTION_DISCONNECT, req);
    },
    listSessions: async (): Promise<SSHSessionListResponse> => {
      const raw = (await callData(SSH_ACTION_LIST_SESSIONS)) as Partial<SSHSessionListResponse>;
      return validateResult(
        { sessions: Array.isArray(raw.sessions) ? raw.sessions : [] },
        validateSSHSessionListResponse,
      );
    },
    run: async (req: SSHRunRequest): Promise<SSHRunResponse> => {
      validateSSHRunRequest(req);
      const raw = (await callData(SSH_ACTION_RUN, req)) as unknown as SSHRunResponse;
      return validateResult(
        { ...raw, exitCode: typeof raw.exitCode === "number" ? raw.exitCode : 0 },
        validateSSHRunResponse,
      );
    },
    listApprovals: async (): Promise<SSHApprovalListResponse> => {
      const raw = (await callData(SSH_ACTION_LIST_APPROVALS)) as Partial<SSHApprovalListResponse>;
      return validateResult(
        { approvals: Array.isArray(raw.approvals) ? raw.approvals : [] },
        validateSSHApprovalListResponse,
      );
    },
    resolveApproval: async (req: SSHApprovalResolveRequest): Promise<void> => {
      validateSSHApprovalResolveRequest(req);
      await callData(SSH_ACTION_RESOLVE_APPROVAL, req);
    },
    listFiles: async (req: SSHFileListRequest): Promise<SSHFileListResponse> => {
      validateSSHFileListRequest(req);
      const raw = (await callData(SSH_ACTION_LIST_FILES, req)) as Partial<SSHFileListResponse>;
      return validateResult(
        {
          connectionId: typeof raw.connectionId === "string" ? raw.connectionId : "",
          path: typeof raw.path === "string" ? raw.path : "",
          homeDir: raw.homeDir,
          items: Array.isArray(raw.items) ? raw.items : [],
          total: typeof raw.total === "number" ? raw.total : 0,
          offset: typeof raw.offset === "number" ? raw.offset : 0,
          limit: typeof raw.limit === "number" ? raw.limit : 0,
          hasMore: Boolean(raw.hasMore),
        },
        validateSSHFileListResponse,
      );
    },
    upload: async (req: SSHUploadRequest): Promise<SSHTransferView> => {
      validateSSHUploadRequest(req);
      const raw = (await callData(SSH_ACTION_UPLOAD, req)) as unknown as SSHTransferView;
      return validateResult(raw, validateSSHTransferView);
    },
    download: async (req: SSHDownloadRequest): Promise<SSHTransferView> => {
      validateSSHDownloadRequest(req);
      const raw = (await callData(SSH_ACTION_DOWNLOAD, req)) as unknown as SSHTransferView;
      return validateResult(raw, validateSSHTransferView);
    },
    listTransfers: async (req: SSHTransferListRequest = {}): Promise<SSHTransferListResponse> => {
      validateSSHTransferListRequest(req);
      const raw = (await callData(SSH_ACTION_LIST_TRANSFERS, req)) as Partial<SSHTransferListResponse>;
      return validateResult(
        { transfers: Array.isArray(raw.transfers) ? raw.transfers : [] },
        validateSSHTransferListResponse,
      );
    },
    cancelTransfer: async (req: SSHCancelTransferRequest): Promise<void> => {
      validateSSHCancelTransferRequest(req);
      await callData(SSH_ACTION_CANCEL_TRANSFER, req);
    },
    rename: async (req: SSHRenameRequest): Promise<void> => {
      validateSSHRenameRequest(req);
      await callData(SSH_ACTION_RENAME, req);
    },
    delete: async (req: SSHDeleteRequest): Promise<void> => {
      validateSSHDeleteRequest(req);
      await callData(SSH_ACTION_DELETE, req);
    },
    setMetricsActive: async (req: SSHMetricsActiveRequest): Promise<void> => {
      validateSSHMetricsActiveRequest(req);
      await callData(SSH_ACTION_SET_METRICS_ACTIVE, req);
    },
  };
}

type TerminalRPCHandler<TReq, TResp> = (
  req: TReq,
  rpcReq: UIRPCRequest,
  signal?: AbortSignal,
) => TResp | Promise<TResp>;

/** 汇总 terminal_session 原生视图全部 17 类强类型 ui.rpc 处理器（对齐 Go TerminalSessionRPCHandlers）。 */
export interface TerminalSessionRPCHandlers {
  state?: TerminalRPCHandler<TerminalSessionStateRequest, TerminalSessionStateResponse>;
  connect?: TerminalRPCHandler<SSHConnectRequest, SSHConnectResponse>;
  disconnect?: TerminalRPCHandler<SSHDisconnectRequest, TerminalSessionActionResponse>;
  saveHost?: TerminalRPCHandler<SSHHostSaveRequest, SSHHostView>;
  removeHost?: TerminalRPCHandler<SSHHostRemoveRequest, TerminalSessionActionResponse>;
  toggleFavorite?: TerminalRPCHandler<SSHHostFavoriteRequest, SSHHostView>;
  trustHostKey?: TerminalRPCHandler<SSHTrustHostKeyRequest, TerminalSessionActionResponse>;
  importHosts?: TerminalRPCHandler<SSHHostImportRequest, SSHHostImportResponse>;
  resolveApproval?: TerminalRPCHandler<SSHApprovalResolveRequest, TerminalSessionActionResponse>;
  sftpList?: TerminalRPCHandler<SSHFileListRequest, SSHFileListResponse>;
  sftpUpload?: TerminalRPCHandler<SSHUploadRequest, SSHTransferView>;
  sftpDownload?: TerminalRPCHandler<SSHDownloadRequest, SSHTransferView>;
  sftpRename?: TerminalRPCHandler<SSHRenameRequest, TerminalSessionActionResponse>;
  sftpDelete?: TerminalRPCHandler<SSHDeleteRequest, TerminalSessionActionResponse>;
  sftpCancel?: TerminalRPCHandler<SSHCancelTransferRequest, TerminalSessionActionResponse>;
  visibility?: TerminalRPCHandler<TerminalSessionVisibilityRequest, TerminalSessionActionResponse>;
  action?: TerminalRPCHandler<TerminalSessionActionRequest, TerminalSessionActionResponse>;
}

const TS_STATE_KEYS = new Set(["group", "query", "connectionId", "sftpPath", "offset", "limit"]);
const TS_CONNECT_KEYS = new Set(["hostId", "cols", "rows"]);
const TS_DISCONNECT_KEYS = new Set(["connectionId"]);
const TS_SAVE_HOST_KEYS = new Set(["id", "name", "group", "address", "port", "user", "password", "tags", "favorite", "notes"]);
const TS_HOST_ID_KEYS = new Set(["hostId"]);
const TS_TRUST_KEY_KEYS = new Set(["hostId", "addr", "keyType", "fingerprint"]);
const TS_IMPORT_KEYS = new Set(["filePath", "gestureToken", "rows", "commit"]);
const TS_RESOLVE_KEYS = new Set(["approvalId", "approved", "editedCommand", "rejectReason"]);
const TS_SFTP_LIST_KEYS = new Set(["connectionId", "path", "offset", "limit"]);
const TS_SFTP_UPLOAD_KEYS = new Set(["connectionId", "localPath", "remoteDir", "gestureToken", "wait"]);
const TS_SFTP_DOWNLOAD_KEYS = new Set(["connectionId", "remotePath", "localDir", "gestureToken", "wait"]);
const TS_SFTP_RENAME_KEYS = new Set(["connectionId", "oldPath", "newPath"]);
const TS_SFTP_DELETE_KEYS = new Set(["connectionId", "remotePath", "isDir"]);
const TS_SFTP_CANCEL_KEYS = new Set(["transferId"]);
const TS_VISIBILITY_KEYS = new Set(["visible", "focused", "connectionId"]);
const TS_ACTION_KEYS = new Set(["actionId", "connectionId", "hostId", "text", "params"]);

async function runTerminalRPC<TReq, TResp>(
  rpcReq: UIRPCRequest,
  handler: TerminalRPCHandler<TReq, TResp> | undefined,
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

/** 按 method 分发 terminal_session.* ui.rpc 请求并执行请求/响应边界校验（对齐 Go DispatchTerminalSessionRPC）。 */
export async function dispatchTerminalSessionRPC(
  req: UIRPCRequest,
  handlers: TerminalSessionRPCHandlers,
  signal?: AbortSignal,
): Promise<ViewRPCDispatchResult> {
  switch (req.method) {
    case TERMINAL_SESSION_RPC_STATE:
      return runTerminalRPC(
        req,
        handlers.state,
        TS_STATE_KEYS,
        validateTerminalSessionStateRequest,
        validateTerminalSessionStateResponse,
        (r) => ({
          ...r,
          hosts: r.hosts ?? [],
          groups: r.groups ?? [],
          sessions: r.sessions ?? [],
          approvals: r.approvals ?? [],
          transfers: r.transfers ?? [],
        }),
        signal,
      );
    case TERMINAL_SESSION_RPC_CONNECT:
      return runTerminalRPC(req, handlers.connect, TS_CONNECT_KEYS, validateSSHConnectRequest, validateSSHConnectResponse, undefined, signal);
    case TERMINAL_SESSION_RPC_DISCONNECT:
      return runTerminalRPC(req, handlers.disconnect, TS_DISCONNECT_KEYS, validateSSHDisconnectRequest, validateTerminalSessionActionResponse, undefined, signal);
    case TERMINAL_SESSION_RPC_SAVE_HOST:
      return runTerminalRPC(req, handlers.saveHost, TS_SAVE_HOST_KEYS, validateSSHHostSaveRequest, validateSSHHostView, undefined, signal);
    case TERMINAL_SESSION_RPC_REMOVE_HOST:
      return runTerminalRPC(req, handlers.removeHost, TS_HOST_ID_KEYS, validateSSHHostRemoveRequest, validateTerminalSessionActionResponse, undefined, signal);
    case TERMINAL_SESSION_RPC_TOGGLE_FAVORITE:
      return runTerminalRPC(req, handlers.toggleFavorite, TS_HOST_ID_KEYS, validateSSHHostFavoriteRequest, validateSSHHostView, undefined, signal);
    case TERMINAL_SESSION_RPC_TRUST_HOST_KEY:
      return runTerminalRPC(req, handlers.trustHostKey, TS_TRUST_KEY_KEYS, validateSSHTrustHostKeyRequest, validateTerminalSessionActionResponse, undefined, signal);
    case TERMINAL_SESSION_RPC_IMPORT_HOSTS:
      return runTerminalRPC(
        req,
        handlers.importHosts,
        TS_IMPORT_KEYS,
        validateSSHHostImportRequest,
        validateSSHHostImportResponse,
        (r) => ({ ...r, rows: r.rows ?? [] }),
        signal,
      );
    case TERMINAL_SESSION_RPC_RESOLVE_APPROVAL:
      return runTerminalRPC(req, handlers.resolveApproval, TS_RESOLVE_KEYS, validateSSHApprovalResolveRequest, validateTerminalSessionActionResponse, undefined, signal);
    case TERMINAL_SESSION_RPC_SFTP_LIST:
      return runTerminalRPC(
        req,
        handlers.sftpList,
        TS_SFTP_LIST_KEYS,
        validateSSHFileListRequest,
        validateSSHFileListResponse,
        (r) => ({ ...r, items: r.items ?? [] }),
        signal,
      );
    case TERMINAL_SESSION_RPC_SFTP_UPLOAD:
      return runTerminalRPC(req, handlers.sftpUpload, TS_SFTP_UPLOAD_KEYS, validateSSHUploadRequest, validateSSHTransferView, undefined, signal);
    case TERMINAL_SESSION_RPC_SFTP_DOWNLOAD:
      return runTerminalRPC(req, handlers.sftpDownload, TS_SFTP_DOWNLOAD_KEYS, validateSSHDownloadRequest, validateSSHTransferView, undefined, signal);
    case TERMINAL_SESSION_RPC_SFTP_RENAME:
      return runTerminalRPC(req, handlers.sftpRename, TS_SFTP_RENAME_KEYS, validateSSHRenameRequest, validateTerminalSessionActionResponse, undefined, signal);
    case TERMINAL_SESSION_RPC_SFTP_DELETE:
      return runTerminalRPC(req, handlers.sftpDelete, TS_SFTP_DELETE_KEYS, validateSSHDeleteRequest, validateTerminalSessionActionResponse, undefined, signal);
    case TERMINAL_SESSION_RPC_SFTP_CANCEL:
      return runTerminalRPC(req, handlers.sftpCancel, TS_SFTP_CANCEL_KEYS, validateSSHCancelTransferRequest, validateTerminalSessionActionResponse, undefined, signal);
    case TERMINAL_SESSION_RPC_VISIBILITY:
      return runTerminalRPC(req, handlers.visibility, TS_VISIBILITY_KEYS, validateTerminalSessionVisibilityRequest, validateTerminalSessionActionResponse, undefined, signal);
    case TERMINAL_SESSION_RPC_ACTION:
      return runTerminalRPC(req, handlers.action, TS_ACTION_KEYS, validateTerminalSessionActionRequest, validateTerminalSessionActionResponse, undefined, signal);
    default:
      return { handled: false };
  }
}
