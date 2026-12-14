import test from "node:test";
import assert from "node:assert/strict";

import {
  CAPABILITIES,
  CAP_SSH,
  MAX_VIEW_LIST_LIMIT,
  PluginError,
  SSH_ACTION_CANCEL_TRANSFER,
  SSH_ACTION_CONNECT,
  SSH_ACTION_DELETE,
  SSH_ACTION_DISCONNECT,
  SSH_ACTION_DOWNLOAD,
  SSH_ACTION_IMPORT_HOSTS,
  SSH_ACTION_LIST_APPROVALS,
  SSH_ACTION_LIST_FILES,
  SSH_ACTION_LIST_HOSTS,
  SSH_ACTION_LIST_SESSIONS,
  SSH_ACTION_LIST_TRANSFERS,
  SSH_ACTION_REMOVE_HOST,
  SSH_ACTION_RENAME,
  SSH_ACTION_RESOLVE_APPROVAL,
  SSH_ACTION_RUN,
  SSH_ACTION_SAVE_HOST,
  SSH_ACTION_SET_METRICS_ACTIVE,
  SSH_ACTION_TOGGLE_FAVORITE,
  SSH_ACTION_TRUST_HOST_KEY,
  SSH_ACTION_UPLOAD,
  TERMINAL_SESSION_RPC_ACTION,
  TERMINAL_SESSION_RPC_CONNECT,
  TERMINAL_SESSION_RPC_DISCONNECT,
  TERMINAL_SESSION_RPC_IMPORT_HOSTS,
  TERMINAL_SESSION_RPC_REMOVE_HOST,
  TERMINAL_SESSION_RPC_RESOLVE_APPROVAL,
  TERMINAL_SESSION_RPC_SAVE_HOST,
  TERMINAL_SESSION_RPC_SFTP_CANCEL,
  TERMINAL_SESSION_RPC_SFTP_DELETE,
  TERMINAL_SESSION_RPC_SFTP_DOWNLOAD,
  TERMINAL_SESSION_RPC_SFTP_LIST,
  TERMINAL_SESSION_RPC_SFTP_RENAME,
  TERMINAL_SESSION_RPC_SFTP_UPLOAD,
  TERMINAL_SESSION_RPC_STATE,
  TERMINAL_SESSION_RPC_TOGGLE_FAVORITE,
  TERMINAL_SESSION_RPC_TRUST_HOST_KEY,
  TERMINAL_SESSION_RPC_VISIBILITY,
  createSSHClient,
  definePlugin,
  dispatchTerminalSessionRPC,
  isSafeSSHRemotePath,
  isValidCapability,
  validateSSHApprovalResolveRequest,
  validateSSHApprovalView,
  validateSSHConnectRequest,
  validateSSHConnectResponse,
  validateSSHConnectionRef,
  validateSSHDeleteRequest,
  validateSSHDownloadRequest,
  validateSSHFileEntry,
  validateSSHFileListRequest,
  validateSSHFileListResponse,
  validateSSHHostImportRequest,
  validateSSHHostImportResponse,
  validateSSHHostImportResultRow,
  validateSSHHostListRequest,
  validateSSHHostListResponse,
  validateSSHHostSaveRequest,
  validateSSHHostView,
  validateSSHMetricsSnapshot,
  validateSSHRenameRequest,
  validateSSHRunRequest,
  validateSSHRunResponse,
  validateSSHTransferView,
  validateSSHTrustHostKeyRequest,
  validateSSHUploadRequest,
  validateTerminalSessionActionRequest,
  validateTerminalSessionActionResponse,
  validateTerminalSessionStateRequest,
  validateTerminalSessionStateResponse,
  validateTerminalSessionVisibilityRequest,
  validateUISlotPresentation,
} from "../src/index.ts";
import { createTestHarness } from "../src/testing.ts";

const sampleHost = () => ({
  id: "host-1",
  name: "prod-api-1",
  group: "prod",
  address: "198.51.100.10",
  port: 22,
  user: "ops",
  hasPassword: true,
  tags: ["api"],
  favorite: true,
  notes: "Primary node",
  lastConnectedAt: 1700000000000,
  fingerprint: "SHA256:abcdef",
});

const sampleMetrics = () => ({
  cpuPercent: 18.5,
  memUsedBytes: 1024 * 1024 * 256,
  memTotalBytes: 1024 * 1024 * 2048,
  diskUsedBytes: 1024 * 1024 * 4096,
  diskTotalBytes: 1024 * 1024 * 20480,
  netRxBps: 2048.5,
  netTxBps: 1024.25,
  updatedAt: 1700000100000,
});

const sampleConn = () => ({
  connectionId: "conn-1",
  hostId: "host-1",
  hostName: "prod-api-1",
  group: "prod",
  user: "ops",
  addr: "198.51.100.10:22",
  fingerprint: "SHA256:abcdef",
  connected: true,
  connectedAt: 1700000050000,
  metrics: sampleMetrics(),
});

const sampleApproval = () => ({
  approvalId: "appr-1",
  callId: "call-1",
  sessionId: "sess-1",
  connectionId: "conn-1",
  hostId: "host-1",
  hostName: "prod-api-1",
  user: "ops",
  addr: "198.51.100.10:22",
  fingerprint: "SHA256:abcdef",
  command: "systemctl status nginx",
  createdAt: 1700000060000,
});

const sampleTransfer = () => ({
  transferId: "xfer-1",
  connectionId: "conn-1",
  direction: "upload",
  remotePath: "/tmp/release.tar.gz",
  localPath: "C:\\exports\\release.tar.gz",
  bytesDone: 512,
  totalBytes: 2048,
  state: "running",
  updatedAtUnix: 1700000080,
});

test("ops.ssh capability, terminal_session RPC constants, path guard and validators", () => {
  assert.equal(CAP_SSH, "ops.ssh");
  assert.ok(CAPABILITIES.includes("ops.ssh"));
  assert.equal(isValidCapability("ops.ssh"), true);

  validateUISlotPresentation({
    kind: "page",
    id: "ssh-console",
    presentation: "html",
    entry: "ui/ssh.html",
  });
  assert.throws(
    () => validateUISlotPresentation({ kind: "page", id: "ssh-console", presentation: "host_native", nativeView: "terminal_session" }),
    (err) => err instanceof PluginError && err.code === "invalid_manifest",
  );

  // 全部 20 项 ops.ssh 动作名与 17 项 terminal_session RPC 方法名与 Go 1:1 对齐。
  assert.deepEqual(
    [
      SSH_ACTION_LIST_HOSTS,
      SSH_ACTION_SAVE_HOST,
      SSH_ACTION_REMOVE_HOST,
      SSH_ACTION_TOGGLE_FAVORITE,
      SSH_ACTION_IMPORT_HOSTS,
      SSH_ACTION_TRUST_HOST_KEY,
      SSH_ACTION_CONNECT,
      SSH_ACTION_DISCONNECT,
      SSH_ACTION_LIST_SESSIONS,
      SSH_ACTION_RUN,
      SSH_ACTION_LIST_APPROVALS,
      SSH_ACTION_RESOLVE_APPROVAL,
      SSH_ACTION_LIST_FILES,
      SSH_ACTION_UPLOAD,
      SSH_ACTION_DOWNLOAD,
      SSH_ACTION_LIST_TRANSFERS,
      SSH_ACTION_CANCEL_TRANSFER,
      SSH_ACTION_RENAME,
      SSH_ACTION_DELETE,
      SSH_ACTION_SET_METRICS_ACTIVE,
    ],
    [
      "list_hosts",
      "save_host",
      "remove_host",
      "toggle_favorite",
      "import_hosts",
      "trust_host_key",
      "connect",
      "disconnect",
      "list_sessions",
      "run",
      "list_approvals",
      "resolve_approval",
      "list_files",
      "upload",
      "download",
      "list_transfers",
      "cancel_transfer",
      "rename",
      "delete",
      "set_metrics_active",
    ],
  );
  assert.deepEqual(
    [
      TERMINAL_SESSION_RPC_STATE,
      TERMINAL_SESSION_RPC_CONNECT,
      TERMINAL_SESSION_RPC_DISCONNECT,
      TERMINAL_SESSION_RPC_SAVE_HOST,
      TERMINAL_SESSION_RPC_REMOVE_HOST,
      TERMINAL_SESSION_RPC_TOGGLE_FAVORITE,
      TERMINAL_SESSION_RPC_TRUST_HOST_KEY,
      TERMINAL_SESSION_RPC_IMPORT_HOSTS,
      TERMINAL_SESSION_RPC_RESOLVE_APPROVAL,
      TERMINAL_SESSION_RPC_SFTP_LIST,
      TERMINAL_SESSION_RPC_SFTP_UPLOAD,
      TERMINAL_SESSION_RPC_SFTP_DOWNLOAD,
      TERMINAL_SESSION_RPC_SFTP_RENAME,
      TERMINAL_SESSION_RPC_SFTP_DELETE,
      TERMINAL_SESSION_RPC_SFTP_CANCEL,
      TERMINAL_SESSION_RPC_VISIBILITY,
      TERMINAL_SESSION_RPC_ACTION,
    ],
    [
      "terminal_session.state",
      "terminal_session.connect",
      "terminal_session.disconnect",
      "terminal_session.save_host",
      "terminal_session.remove_host",
      "terminal_session.toggle_favorite",
      "terminal_session.trust_host_key",
      "terminal_session.import_hosts",
      "terminal_session.resolve_approval",
      "terminal_session.sftp_list",
      "terminal_session.sftp_upload",
      "terminal_session.sftp_download",
      "terminal_session.sftp_rename",
      "terminal_session.sftp_delete",
      "terminal_session.sftp_cancel",
      "terminal_session.visibility",
      "terminal_session.action",
    ],
  );

  // isSafeSSHRemotePath 正反例。
  for (const good of ["/", ".", "/home/ops/app.log", "logs/a..b.tar.gz", "/var/..."]) {
    assert.equal(isSafeSSHRemotePath(good), true, `expected valid remote path: ${good}`);
  }
  for (const bad of ["", "..", "../etc/passwd", "/a/../b", "a/..", "a\\b", "/a\x00b", "/a\nb", "/" + "a".repeat(1024)]) {
    assert.equal(isSafeSSHRemotePath(bad), false, `expected unsafe remote path: ${bad}`);
  }

  // 正例校验覆盖。
  validateSSHMetricsSnapshot(sampleMetrics());
  validateSSHHostView(sampleHost());
  validateSSHHostSaveRequest({ name: "prod-1", address: "198.51.100.10", port: 2222, user: "ops", password: "placeholder-value" });
  validateSSHHostListRequest({ group: "prod", query: "api", offset: 0, limit: 50 });
  validateSSHHostListResponse({ items: [sampleHost()], groups: ["prod"], total: 1, offset: 0, limit: 50, hasMore: false, recoveredNotice: "ssh-hosts.vault.bad-1" });
  validateSSHHostImportRequest({ filePath: "C:\\imports\\hosts.xlsx", gestureToken: "gest-1", selectedRowNums: [2, 4], commit: false });
  validateSSHHostImportResultRow({ rowNum: 2, name: "web-1", selectable: true, selected: true });
  validateSSHHostImportResponse({
    rows: [{ rowNum: 2, name: "web-1", selectable: true }],
    validCount: 1,
    formulaCount: 0,
    errorCount: 0,
    duplicateCount: 0,
    imported: 1,
    skipped: 0,
  });
  validateSSHTrustHostKeyRequest({ hostId: "host-1", addr: "198.51.100.10:22", keyType: "ssh-ed25519", fingerprint: "SHA256:abc" });
  validateSSHConnectionRef(sampleConn());
  validateSSHConnectRequest({ hostId: "host-1", cols: 120, rows: 40 });
  validateSSHConnectResponse({ session: sampleConn() });
  validateSSHConnectResponse({ hostKeyUnknown: true, addr: "198.51.100.10:22", keyType: "ssh-ed25519", fingerprint: "SHA256:new" });
  validateSSHRunRequest({ connectionId: "conn-1", command: "uname -a", timeoutSec: 60, callId: "call-1" });
  validateSSHRunResponse({ connectionId: "conn-1", output: "\x1b[32mok\x1b[0m\n", exitCode: 0, durationMs: 12 });
  validateSSHApprovalView(sampleApproval());
  validateSSHApprovalResolveRequest({ approvalId: "appr-1", approved: true, editedCommand: "id" });
  validateSSHFileEntry({ name: "nginx.conf", path: "/etc/nginx/nginx.conf", size: 1024, mode: 0o644, modTimeUnix: 1700000000 });
  validateSSHFileListRequest({ connectionId: "conn-1", path: "/etc/nginx", offset: 0, limit: 50 });
  validateSSHFileListResponse({
    connectionId: "conn-1",
    path: "/etc/nginx",
    homeDir: "/home/ops",
    items: [{ name: "nginx.conf", path: "/etc/nginx/nginx.conf", size: 1024 }],
    total: 1,
    offset: 0,
    limit: 50,
    hasMore: false,
  });
  validateSSHTransferView(sampleTransfer());
  validateSSHUploadRequest({ connectionId: "conn-1", localPath: "/tmp/a.bin", remoteDir: "/tmp", wait: true });
  validateSSHDownloadRequest({ connectionId: "conn-1", remotePath: "/tmp/a.bin", localDir: "/tmp" });
  validateSSHRenameRequest({ connectionId: "conn-1", oldPath: "/tmp/a", newPath: "/tmp/b" });
  validateSSHDeleteRequest({ connectionId: "conn-1", remotePath: "/tmp/b", isDir: false });
  validateTerminalSessionStateRequest({ group: "prod", sftpPath: "/tmp", offset: 0, limit: 20 });
  validateTerminalSessionStateResponse({
    hosts: [sampleHost()],
    groups: ["prod"],
    totalHosts: 1,
    sessions: [sampleConn()],
    approvals: [sampleApproval()],
    transfers: [sampleTransfer()],
    activeConnectionId: "conn-1",
    metricsPaused: false,
  });
  validateTerminalSessionVisibilityRequest({ visible: true, focused: true, connectionId: "conn-1" });
  validateTerminalSessionActionRequest({ actionId: "copy", connectionId: "conn-1", text: "hi", params: { fmt: "text" } });
  validateTerminalSessionActionResponse({ ok: true, message: "ok", refresh: true, openSessionId: "sess-1" });

  // 反例矩阵。
  const assertInvalid = (fn) =>
    assert.throws(fn, (err) => err instanceof PluginError && err.code === "invalid_argument");

  assertInvalid(() => validateSSHMetricsSnapshot({ ...sampleMetrics(), cpuPercent: Number.NaN }));
  assertInvalid(() => validateSSHHostView({ ...sampleHost(), port: 0 }));
  assertInvalid(() => validateSSHHostView({ ...sampleHost(), port: 65536 }));
  assertInvalid(() => validateSSHHostListRequest({ limit: MAX_VIEW_LIST_LIMIT + 1 }));
  assertInvalid(() => validateSSHHostImportRequest({}));
  assertInvalid(() => validateSSHHostImportRequest({ filePath: "/tmp/../etc/passwd" }));
  assertInvalid(() => validateSSHHostImportRequest({ filePath: "/tmp/hosts.xlsx", selectedRowNums: [0] }));
  assertInvalid(() => validateSSHHostImportRequest({ filePath: "/tmp/hosts.xlsx", selectedRowNums: [-1] }));
  assertInvalid(() => validateSSHHostImportRequest({ filePath: "/tmp/hosts.xlsx", selectedRowNums: [1.5] }));
  assertInvalid(() => validateSSHHostListResponse({ items: [], total: 0, offset: 0, limit: 50, hasMore: false, recoveredNotice: "bad\nnotice" }));
  assertInvalid(() => validateSSHConnectResponse({ hostKeyUnknown: true, addr: "198.51.100.10:22" }));
  assertInvalid(() => validateSSHConnectResponse({ hostKeyUnknown: false }));
  assertInvalid(() => validateSSHRunRequest({ connectionId: "conn-1", command: "   " }));
  assertInvalid(() => validateSSHRunResponse({ connectionId: "conn-1", output: "bad\x00out", exitCode: 0 }));
  assertInvalid(() => validateSSHTransferView({ ...sampleTransfer(), direction: "sync" }));
  assertInvalid(() => validateSSHTransferView({ ...sampleTransfer(), state: "paused" }));
  assertInvalid(() => validateSSHTransferView({ ...sampleTransfer(), remotePath: "/a/../b" }));
  assertInvalid(() => validateSSHDeleteRequest({ connectionId: "conn-1", remotePath: "/" }));
  assertInvalid(() => validateTerminalSessionStateRequest({ sftpPath: "../escape" }));
});

test("createSSHClient covers all 20 actions, normalization and boundary errors", async () => {
  const seen = [];
  let badAction = "";
  const ssh = createSSHClient(async (cap, action, payload) => {
    assert.equal(cap, CAP_SSH);
    seen.push({ action, payload });
    if (badAction === action) {
      return { data: { ...sampleTransfer(), state: "invalid_state" } };
    }
    switch (action) {
      case SSH_ACTION_LIST_HOSTS:
      case SSH_ACTION_IMPORT_HOSTS:
      case SSH_ACTION_LIST_SESSIONS:
      case SSH_ACTION_LIST_APPROVALS:
      case SSH_ACTION_LIST_TRANSFERS:
        return { data: {} };
      case SSH_ACTION_SAVE_HOST:
      case SSH_ACTION_TOGGLE_FAVORITE:
        return { data: sampleHost() };
      case SSH_ACTION_CONNECT:
        return { data: { session: sampleConn() } };
      case SSH_ACTION_RUN:
        return { data: { connectionId: "conn-1", output: "ok\n", exitCode: 0 } };
      case SSH_ACTION_LIST_FILES:
        return { data: { connectionId: "conn-1", path: "/tmp" } };
      case SSH_ACTION_UPLOAD:
      case SSH_ACTION_DOWNLOAD:
        return { data: sampleTransfer() };
      default:
        return { data: {} };
    }
  });

  const hosts = await ssh.listHosts({ group: "prod" });
  assert.deepEqual(hosts.items, []);
  assert.deepEqual(hosts.groups, []);
  await ssh.saveHost({ name: "prod-1", address: "198.51.100.10", user: "ops" });
  await ssh.removeHost({ hostId: "host-1" });
  await ssh.toggleFavorite({ hostId: "host-1" });
  const imp = await ssh.importHosts({ rows: [{ name: "n1", address: "example.com", user: "ops" }] });
  assert.deepEqual(imp.rows, []);
  await ssh.trustHostKey({ addr: "198.51.100.10:22", keyType: "ssh-ed25519", fingerprint: "SHA256:abc" });
  await ssh.connect({ hostId: "host-1", cols: 80, rows: 24 });
  await ssh.disconnect({ connectionId: "conn-1" });
  assert.deepEqual((await ssh.listSessions()).sessions, []);
  await ssh.run({ connectionId: "conn-1", command: "id" });
  assert.deepEqual((await ssh.listApprovals()).approvals, []);
  await ssh.resolveApproval({ approvalId: "appr-1", approved: true });
  assert.deepEqual((await ssh.listFiles({ connectionId: "conn-1", path: "/tmp" })).items, []);
  await ssh.upload({ connectionId: "conn-1", localPath: "/tmp/a.bin", remoteDir: "/tmp" });
  await ssh.download({ connectionId: "conn-1", remotePath: "/tmp/a.bin", localDir: "/tmp" });
  assert.deepEqual((await ssh.listTransfers({ connectionId: "conn-1" })).transfers, []);
  await ssh.cancelTransfer({ transferId: "xfer-1" });
  await ssh.rename({ connectionId: "conn-1", oldPath: "/tmp/a", newPath: "/tmp/b" });
  await ssh.delete({ connectionId: "conn-1", remotePath: "/tmp/b" });
  await ssh.setMetricsActive({ active: false, connectionId: "conn-1" });

  assert.equal(seen.length, 20);

  await assert.rejects(
    () => ssh.listHosts({ limit: MAX_VIEW_LIST_LIMIT + 1 }),
    (err) => err instanceof PluginError && err.code === "invalid_argument",
  );
  badAction = SSH_ACTION_UPLOAD;
  await assert.rejects(
    () => ssh.upload({ connectionId: "conn-1", localPath: "/tmp/a.bin", remoteDir: "/tmp" }),
    (err) => err instanceof PluginError && err.code === "invalid_result",
  );
});

test("dispatchTerminalSessionRPC end-to-end across all 17 methods and error boundaries", async () => {
  const ack = (message) => ({ ok: true, message, refresh: true });
  const handlers = {
    state: async (req) => {
      if (req.query === "bad-resp") return { hosts: [], totalHosts: -1, sessions: [], approvals: [], transfers: [] };
      return { totalHosts: 0, metricsPaused: true };
    },
    connect: async () => ({ session: sampleConn() }),
    disconnect: async () => ack("disconnected"),
    saveHost: async () => sampleHost(),
    removeHost: async () => ack("removed"),
    toggleFavorite: async () => sampleHost(),
    trustHostKey: async () => ack("trusted"),
    importHosts: async () => ({ validCount: 1, formulaCount: 0, errorCount: 0, duplicateCount: 0, imported: 1, skipped: 0 }),
    resolveApproval: async () => ack("resolved"),
    sftpList: async (req) => ({ connectionId: req.connectionId, path: "/tmp", total: 0, offset: 0, limit: 50, hasMore: false }),
    sftpUpload: async () => sampleTransfer(),
    sftpDownload: async () => ({ ...sampleTransfer(), direction: "download" }),
    sftpRename: async () => ack("renamed"),
    sftpDelete: async () => ack("deleted"),
    sftpCancel: async () => ack("cancelled"),
    visibility: async () => ack("visibility"),
    // 刻意不注册 action 以验证返回 unsupported。
  };

  const plugin = definePlugin({
    id: "com.example.sshview",
    version: "1.0.0",
    setup(ctx) {
      ctx.onUIRPC(async (req, signal) => {
        const res = await dispatchTerminalSessionRPC(req, handlers, signal);
        if (res.handled) return res.result;
        return { fallback: req.method };
      });
    },
  });

  const harness = await createTestHarness(plugin, { sessionId: "sess-1" });
  try {
    const state = (await harness.callUIRPC({ surfaceId: "ts", method: TERMINAL_SESSION_RPC_STATE })).result;
    assert.deepEqual(state.hosts, []);
    assert.deepEqual(state.sessions, []);
    assert.deepEqual(state.approvals, []);
    assert.deepEqual(state.transfers, []);

    const rpcCases = [
      [TERMINAL_SESSION_RPC_CONNECT, { hostId: "host-1", cols: 80, rows: 24 }],
      [TERMINAL_SESSION_RPC_DISCONNECT, { connectionId: "conn-1" }],
      [TERMINAL_SESSION_RPC_SAVE_HOST, { name: "prod-1", address: "198.51.100.10", user: "ops" }],
      [TERMINAL_SESSION_RPC_REMOVE_HOST, { hostId: "host-1" }],
      [TERMINAL_SESSION_RPC_TOGGLE_FAVORITE, { hostId: "host-1" }],
      [TERMINAL_SESSION_RPC_TRUST_HOST_KEY, { addr: "198.51.100.10:22", keyType: "ssh-ed25519", fingerprint: "SHA256:abc" }],
      [TERMINAL_SESSION_RPC_IMPORT_HOSTS, { rows: [{ name: "n1", address: "example.com", user: "ops" }] }],
      [TERMINAL_SESSION_RPC_RESOLVE_APPROVAL, { approvalId: "appr-1", approved: true }],
      [TERMINAL_SESSION_RPC_SFTP_LIST, { connectionId: "conn-1", path: "/tmp" }],
      [TERMINAL_SESSION_RPC_SFTP_UPLOAD, { connectionId: "conn-1", localPath: "/tmp/a", remoteDir: "/tmp" }],
      [TERMINAL_SESSION_RPC_SFTP_DOWNLOAD, { connectionId: "conn-1", remotePath: "/tmp/a", localDir: "/tmp" }],
      [TERMINAL_SESSION_RPC_SFTP_RENAME, { connectionId: "conn-1", oldPath: "/tmp/a", newPath: "/tmp/b" }],
      [TERMINAL_SESSION_RPC_SFTP_DELETE, { connectionId: "conn-1", remotePath: "/tmp/b" }],
      [TERMINAL_SESSION_RPC_SFTP_CANCEL, { transferId: "xfer-1" }],
      [TERMINAL_SESSION_RPC_VISIBILITY, { visible: true, focused: false, connectionId: "conn-1" }],
    ];
    for (const [method, args] of rpcCases) {
      const out = await harness.callUIRPC({ surfaceId: "ts", method, args });
      assert.ok(out.result);
    }

    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "ts", method: TERMINAL_SESSION_RPC_ACTION, args: { actionId: "copy" } }),
      (err) => err instanceof PluginError && err.code === "unsupported",
    );
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "ts", method: TERMINAL_SESSION_RPC_STATE, args: { unknownField: 1 } }),
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "ts", method: TERMINAL_SESSION_RPC_SFTP_DELETE, args: { connectionId: "conn-1", remotePath: "/" } }),
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "ts", method: TERMINAL_SESSION_RPC_STATE, args: { query: "bad-resp" } }),
      (err) => err instanceof PluginError && err.code === "invalid_result",
    );

    const fallback = (await harness.callUIRPC({ surfaceId: "ts", method: "custom.echo" })).result;
    assert.deepEqual(fallback, { fallback: "custom.echo" });
  } finally {
    await harness.close();
  }
});
