/**
 * `@plumeai/plugin-sdk` 纯 Node 内置测试套件（零第三方依赖，需 Node >=22.18.0）。
 * 覆盖：v2 握手、四通道并发（含超限 busy 与慢工具期间 ping/intercept/ui.rpc 不阻塞）、
 * 精准取消、全部能力客户端（重点验证 model.image / usage.scan / workspace.git / sessions.write
 * 统一线协议与 30 分钟 askHuman 超时透传）、6 大洋葱拦截钩子及 testing.ts 假宿主闭环。
 */

import assert from "node:assert/strict";
import { PassThrough } from "node:stream";
import test from "node:test";

import {
  CAPABILITIES,
  DEFAULT_BUSY_RETRY_AFTER_MS,
  DEFAULT_HUMAN_REQUEST_TIMEOUT_MS,
  DIFF_WORKSPACE_RPC_ACTION,
  DIFF_WORKSPACE_RPC_DETAIL,
  DIFF_WORKSPACE_RPC_LIST,
  DIFF_WORKSPACE_RPC_PATCH,
  ENGINE_TURN_ACTIONS,
  ENGINE_TURN_EVENT_KINDS,
  FEATURE_UI_MOUNT_SEQ,
  MAX_ASK_HUMAN_ACTION_LABEL_LEN,
  MAX_ASK_HUMAN_ACTION_URL_LEN,
  MAX_ATTACH_MEDIA_REFS,
  MAX_BINARIES_PER_CAP,
  MAX_DIFF_WORKSPACE_PATCH_BYTES,
  MAX_ENGINES_PER_MANIFEST,
  MAX_ENGINE_DIFF_BYTES,
  MAX_ENGINE_DIFF_PATH_BYTES,
  MAX_ENGINE_SLASH_COMMANDS,
  MAX_START_PANE_PATH_LEN,
  MAX_STDIO_CHUNK_BYTES,
  MAX_TIMEOUT_MS,
  MAX_VIEW_LIST_LIMIT,
  MEDIA_GALLERY_RPC_ACTION,
  MEDIA_GALLERY_RPC_DETAIL,
  MEDIA_GALLERY_RPC_LIST,
  NOTIFY_OPS,
  OPS,
  PROTOCOL_VERSION,
  PluginError,
  UI_SLOT_KINDS,
  UI_SLOT_PRESENTATIONS,
  V2_0_RANGE,
  V2_1_RANGE,
  createAttachMediaDraftAction,
  createMediaMetaClient,
  decodeFrame,
  definePlugin,
  dispatchDiffWorkspaceRPC,
  dispatchMediaGalleryRPC,
  encodeFrame,
  isMountableViewSlot,
  isNotifyOp,
  isSafeHTTPURL,
  isSafeMediaRef,
  isSafeRelativePath,
  isSafeViewFilePath,
  isValidAllowedBinaryName,
  isValidCapability,
  isValidEngineTurnAction,
  isValidEngineTurnEventKind,
  isValidMountSeq,
  isValidOp,
  isValidUISlotKind,
  isValidUISlotPresentation,
  publishStartPaneItem,
  validateAskHumanAction,
  validateDiffWorkspaceActionResponse,
  validateDiffWorkspaceDetailResponse,
  validateDiffWorkspaceItem,
  validateDiffWorkspacePatchResponse,
  validateHostAction,
  validateMediaGalleryActionResponse,
  validateMediaGalleryDetailResponse,
  validateMediaGalleryItem,
  validateMediaListMetaRequest,
  validateMediaListMetaResponse,
  validateStartPaneItem,
  validateUISlotPresentation,
  validateViewPage,
} from "../src/index.ts";
import { createTestHarness } from "../src/testing.ts";

const TEST_SHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const TEST_NONCE = "0123456789abcdef0123456789abcdef";

function createDeferred() {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function createRawSession(plugin) {
  const hostToPlugin = new PassThrough();
  const pluginToHost = new PassThrough();
  const frames = [];
  const waiters = [];
  let buf = Buffer.alloc(0);

  pluginToHost.on("data", (chunk) => {
    const incoming = typeof chunk === "string" ? Buffer.from(chunk, "utf8") : chunk;
    buf = buf.byteLength === 0 ? incoming : Buffer.concat([buf, incoming]);
    while (true) {
      const nl = buf.indexOf(0x0a);
      if (nl < 0) break;
      const line = buf.subarray(0, nl);
      buf = buf.subarray(nl + 1);
      const env = decodeFrame(line);
      if (waiters.length > 0) {
        waiters.shift()(env);
      } else {
        frames.push(env);
      }
    }
  });

  const servePromise = plugin.serve(hostToPlugin, pluginToHost);

  return {
    send(env) {
      hostToPlugin.write(encodeFrame(env));
    },
    read(timeoutMs = 3_000) {
      if (frames.length > 0) {
        return Promise.resolve(frames.shift());
      }
      return new Promise((resolve, reject) => {
        const timer = setTimeout(() => {
          const idx = waiters.indexOf(onFrame);
          if (idx >= 0) waiters.splice(idx, 1);
          reject(new Error(`timed out waiting for frame (${timeoutMs}ms)`));
        }, timeoutMs);
        const onFrame = (env) => {
          clearTimeout(timer);
          resolve(env);
        };
        waiters.push(onFrame);
      });
    },
    async handshake(id, version, concurrency = 4) {
      this.send({
        v: PROTOCOL_VERSION,
        kind: "request",
        id: "h:1",
        op: "hello",
        timeoutMs: 3_000,
        body: {
          pluginId: id,
          pluginVersion: version,
          manifestSha256: TEST_SHA,
          api: { ...V2_0_RANGE },
          nonce: TEST_NONCE,
          concurrency,
        },
      });
      const resp = await this.read();
      assert.equal(resp.kind, "response");
      assert.equal(resp.id, "h:1");
      assert.equal(resp.ok, true);
      return resp.body;
    },
    async shutdown(id = "h:999") {
      this.send({
        v: PROTOCOL_VERSION,
        kind: "request",
        id,
        op: "shutdown",
        timeoutMs: 1_000,
        body: {},
      });
      const resp = await this.read();
      assert.equal(resp.kind, "response");
      assert.equal(resp.id, id);
      assert.equal(resp.ok, true);
      hostToPlugin.end();
      await servePromise;
    },
    servePromise,
    hostToPlugin,
    pluginToHost,
  };
}

test("protocol constants and 30-minute timeout frame bounds", () => {
  assert.equal(MAX_TIMEOUT_MS, 1_800_000);
  assert.equal(DEFAULT_HUMAN_REQUEST_TIMEOUT_MS, 1_800_000);

  const encoded = encodeFrame({
    v: 2,
    kind: "request",
    id: "p:1",
    op: "capability.request",
    timeoutMs: MAX_TIMEOUT_MS,
    body: { capability: "human.request", action: "ask", payload: { question: "ok?" } },
  });
  assert.equal(encoded[encoded.byteLength - 1], 0x0a);
  const decoded = decodeFrame(encoded.subarray(0, encoded.byteLength - 1));
  assert.equal(decoded.kind, "request");
  assert.equal(decoded.timeoutMs, 1_800_000);

  for (const badLine of [
    '{"v":1,"kind":"request","id":"h:1","op":"ping","timeoutMs":100,"body":{}}',
    '{"v":2,"kind":"request","id":"h:1","op":"ping","timeoutMs":0,"body":{}}',
    '{"v":2,"kind":"request","id":"h:1","op":"ping","timeoutMs":1800001,"body":{}}',
    '{"v":2,"kind":"request","id":"h:1","op":"ping","timeoutMs":100,"body":{},"error":null}',
    '{"v":2,"kind":"request","id":"h:1","op":"ping","timeoutMs":100,"body":{},"extra":1}',
  ]) {
    assert.throws(
      () => decodeFrame(badLine),
      (err) => err instanceof PluginError && err.code === "protocol_error",
    );
  }
});

test("v2 hello handshake negotiation, identity mismatch rejection, and graceful shutdown", async () => {
  const plugin = definePlugin({
    id: "com.example.hello",
    version: "2.1.0",
    concurrency: { tool: 6 },
    features: ["channels-v2", "ui.html"],
    setup() {},
  });

  const session = createRawSession(plugin);
  const hello = await session.handshake("com.example.hello", "2.1.0", 3);
  assert.equal(hello.pluginId, "com.example.hello");
  assert.equal(hello.pluginVersion, "2.1.0");
  assert.equal(hello.manifestSha256, TEST_SHA);
  assert.equal(hello.nonce, TEST_NONCE);
  assert.deepEqual(hello.selected, { major: 2, minor: 0 });
  assert.equal(hello.concurrency, 3);
  assert.deepEqual(hello.features, ["channels-v2", "ui.html", FEATURE_UI_MOUNT_SEQ]);
  await session.shutdown("h:2");

  // 身份不匹配时必须返回 incompatible 并终止会话。
  const mismatchSession = createRawSession(plugin);
  const serveErrPromise = mismatchSession.servePromise.catch((err) => err);
  mismatchSession.send({
    v: 2,
    kind: "request",
    id: "h:1",
    op: "hello",
    timeoutMs: 3_000,
    body: {
      pluginId: "com.example.other",
      pluginVersion: "2.1.0",
      manifestSha256: TEST_SHA,
      api: { ...V2_0_RANGE },
      nonce: TEST_NONCE,
    },
  });
  const badResp = await mismatchSession.read();
  assert.equal(badResp.kind, "response");
  assert.equal(badResp.ok, false);
  assert.equal(badResp.error.code, "incompatible");
  const serveErr = await serveErrPromise;
  mismatchSession.hostToPlugin.end();
  assert.ok(serveErr instanceof PluginError);
  assert.equal(serveErr.code, "incompatible");
});

test("four-channel concurrency returns retryable busy on overflow without blocking ping, intercept, or ui.rpc", async () => {
  const started = [createDeferred(), createDeferred()];
  let startIdx = 0;
  const releaseTools = createDeferred();
  const stateSyncGot = createDeferred();

  const plugin = definePlugin({
    id: "com.example.conc",
    version: "2.0.0",
    concurrency: { tool: 2 },
    setup(ctx) {
      ctx.tool("slow", async (_input, run) => {
        const slot = startIdx++;
        if (slot < started.length) {
          started[slot].resolve(run.callId);
        }
        await releaseTools.promise;
        return { content: `done:${run.callId}` };
      });
      ctx.onIntercept("prompt.submit", "before", async () => ({ action: "allow" }));
      ctx.onUIRPC("health", async (args) => ({ healthy: true, args }));
      ctx.onStateSync((body) => {
        stateSyncGot.resolve(body);
      });
    },
  });

  const session = createRawSession(plugin);
  try {
    const hello = await session.handshake("com.example.conc", "2.0.0", 2);
    assert.equal(hello.concurrency, 2);

    // 1. 占满 2 个工具并发槽。
    session.send({
      v: 2,
      kind: "request",
      id: "h:2",
      op: "tool.call",
      timeoutMs: 10_000,
      body: { callId: "c1", tool: "slow", input: {} },
    });
    session.send({
      v: 2,
      kind: "request",
      id: "h:3",
      op: "tool.call",
      timeoutMs: 10_000,
      body: { callId: "c2", tool: "slow", input: {} },
    });
    await Promise.all(started.map((d) => d.promise));

    // 2. 第 3 个工具调用必须立即返回可重试 busy。
    session.send({
      v: 2,
      kind: "request",
      id: "h:4",
      op: "tool.call",
      timeoutMs: 5_000,
      body: { callId: "c3", tool: "slow", input: {} },
    });
    const busyResp = await session.read();
    assert.equal(busyResp.id, "h:4");
    assert.equal(busyResp.ok, false);
    assert.equal(busyResp.error.code, "busy");
    assert.equal(busyResp.error.retryable, true);
    assert.equal(busyResp.error.retryAfterMs, DEFAULT_BUSY_RETRY_AFTER_MS);

    // 3. 慢工具满载期间，控制通道（ping / state.sync）、同步钩子通道与 UI 通道均零阻塞响应。
    session.send({ v: 2, kind: "request", id: "h:5", op: "ping", timeoutMs: 1_000, body: {} });
    const pingResp = await session.read();
    assert.equal(pingResp.id, "h:5");
    assert.equal(pingResp.ok, true);

    session.send({
      v: 2,
      kind: "notify",
      op: "state.sync",
      body: { scope: "settings", revision: 1, data: { enabled: true } },
    });
    const synced = await stateSyncGot.promise;
    assert.equal(synced.scope, "settings");
    assert.deepEqual(synced.data, { enabled: true });

    session.send({
      v: 2,
      kind: "request",
      id: "h:6",
      op: "hook.intercept",
      timeoutMs: 1_000,
      body: { hook: "prompt.submit", phase: "before", payload: { text: "hi" } },
    });
    const icResp = await session.read();
    assert.equal(icResp.id, "h:6");
    assert.equal(icResp.ok, true);
    assert.equal(icResp.body.action, "allow");

    session.send({
      v: 2,
      kind: "request",
      id: "h:7",
      op: "ui.rpc",
      timeoutMs: 1_000,
      body: { surfaceId: "s1", method: "health", args: { check: 1 } },
    });
    const rpcResp = await session.read();
    assert.equal(rpcResp.id, "h:7");
    assert.equal(rpcResp.ok, true);
    assert.deepEqual(rpcResp.body.result, { healthy: true, args: { check: 1 } });

    // 4. 释放慢工具并确认两个在途调用正常完成。
    releaseTools.resolve();
    const done1 = await session.read();
    const done2 = await session.read();
    const ids = [done1.id, done2.id].sort();
    assert.deepEqual(ids, ["h:2", "h:3"]);
    assert.equal(done1.ok, true);
    assert.equal(done2.ok, true);

    await session.shutdown("h:8");
  } finally {
    releaseTools.resolve();
  }
});

test("targeted cancel aborts only the specified in-flight request", async () => {
  const startedMap = new Map([
    ["c1", createDeferred()],
    ["c2", createDeferred()],
  ]);
  const signals = new Map();
  const release = createDeferred();

  const plugin = definePlugin({
    id: "com.example.cancel",
    version: "2.0.0",
    concurrency: { tool: 2 },
    setup(ctx) {
      ctx.tool("waiter", async (_input, run) => {
        signals.set(run.callId, run.signal);
        startedMap.get(run.callId).resolve();
        return await new Promise((resolve, reject) => {
          const onAbort = () => reject(new PluginError("cancelled", "aborted by signal"));
          if (run.signal.aborted) {
            onAbort();
            return;
          }
          run.signal.addEventListener("abort", onAbort, { once: true });
          release.promise.then(() => {
            run.signal.removeEventListener("abort", onAbort);
            resolve({ content: `completed:${run.callId}` });
          });
        });
      });
    },
  });

  const session = createRawSession(plugin);
  try {
    await session.handshake("com.example.cancel", "2.0.0", 2);
    session.send({
      v: 2,
      kind: "request",
      id: "h:2",
      op: "tool.call",
      timeoutMs: 10_000,
      body: { callId: "c1", tool: "waiter", input: {} },
    });
    session.send({
      v: 2,
      kind: "request",
      id: "h:3",
      op: "tool.call",
      timeoutMs: 10_000,
      body: { callId: "c2", tool: "waiter", input: {} },
    });
    await Promise.all([startedMap.get("c1").promise, startedMap.get("c2").promise]);

    // 仅精准取消 h:2，不应波及同插件在途的 h:3。
    session.send({
      v: 2,
      kind: "notify",
      op: "cancel",
      body: { requestId: "h:2" },
    });
    const cancelResp = await session.read();
    assert.equal(cancelResp.id, "h:2");
    assert.equal(cancelResp.ok, false);
    assert.equal(cancelResp.error.code, "cancelled");
    assert.equal(signals.get("c1").aborted, true);
    assert.equal(signals.get("c2").aborted, false);

    release.resolve();
    const okResp = await session.read();
    assert.equal(okResp.id, "h:3");
    assert.equal(okResp.ok, true);
    assert.equal(okResp.body.content, "completed:c2");

    await session.shutdown("h:4");
  } finally {
    release.resolve();
  }
});

test("30-minute askHuman timeout passthrough and unified 4 capability wire contracts", async () => {
  const plugin = definePlugin({
    id: "com.example.wire",
    version: "2.0.0",
    setup(ctx) {
      ctx.tool("verify_wire", async (_input, run) => {
        const askRes = await run.askHuman({
          question: "Deploy release?",
          options: ["yes", "no"],
        });
        const readRes = await run.workspace.read("README.md");
        const imgRes = await run.model.generateImage({
          prompt: "plume feather logo",
          size: "1024x1024",
          quality: "high",
          count: 1,
          sessionId: "sess-42",
        });
        const usageRes = await run.model.scanUsage({
          sinceUnix: 1700000000,
          untilUnix: 1700086400,
          since: "2026-01-01T00:00:00Z",
          until: "2026-01-02T00:00:00Z",
          sessionId: "sess-42",
        });
        const gitLogRes = await run.workspace.git({
          op: "log",
          cwd: "/repo",
          path: "src/index.ts",
          staged: false,
          limit: 5,
          args: ["--oneline"],
        });
        const sendDraftRes = await run.sessions.send({
          sessionId: "sess-42",
          text: "draft reply",
          draft: true,
        });
        let bareArrayRejected = false;
        try {
          await run.workspace.git({ op: "log", limit: 1 });
        } catch (err) {
          bareArrayRejected = err instanceof PluginError && err.code === "protocol_error";
        }
        return {
          output: {
            askRes,
            readContent: readRes.content,
            imgRes,
            usageRes,
            gitLogRes,
            sendDraftRes,
            bareArrayRejected,
          },
        };
      });
    },
  });

  const session = createRawSession(plugin);
  await session.handshake("com.example.wire", "2.0.0", 4);
  session.send({
    v: 2,
    kind: "request",
    id: "h:2",
    op: "tool.call",
    timeoutMs: MAX_TIMEOUT_MS,
    body: { callId: "c-wire", tool: "verify_wire", sessionId: "sess-42", input: {} },
  });

  // 1. human.request 必须透传 30 分钟超时（> 10m 且 <= 30m）。
  const askFrame = await session.read();
  assert.equal(askFrame.kind, "request");
  assert.equal(askFrame.id, "p:1");
  assert.equal(askFrame.op, "capability.request");
  assert.equal(askFrame.body.capability, "human.request");
  assert.equal(askFrame.body.action, "ask");
  assert.ok(
    askFrame.timeoutMs > 600_000 && askFrame.timeoutMs <= 1_800_000,
    `expected 30m human.request timeout, got ${askFrame.timeoutMs}`,
  );
  session.send({
    v: 2,
    kind: "response",
    id: askFrame.id,
    ok: true,
    body: { data: { answered: true, answer: "yes" } },
  });

  // 2. 其他能力仍维持 10s 默认超时预算。
  const readFrame = await session.read();
  assert.equal(readFrame.id, "p:2");
  assert.equal(readFrame.body.capability, "workspace.read");
  assert.equal(readFrame.timeoutMs, 10_000);
  session.send({
    v: 2,
    kind: "response",
    id: readFrame.id,
    ok: true,
    body: {
      data: {
        path: "README.md",
        content: "hello-plume",
        stamp: { mtimeUnixNano: 1, size: 11, sha256: TEST_SHA },
      },
    },
  });

  // 3. model.image 请求与响应线协议核对。
  const imgFrame = await session.read();
  assert.equal(imgFrame.body.capability, "model.image");
  assert.equal(imgFrame.body.action, "generate");
  assert.deepEqual(imgFrame.body.payload, {
    prompt: "plume feather logo",
    size: "1024x1024",
    quality: "high",
    count: 1,
    sessionId: "sess-42",
  });
  session.send({
    v: 2,
    kind: "response",
    id: imgFrame.id,
    ok: true,
    body: {
      data: {
        images: [
          {
            ref: "media://sess-42/logo.png",
            mime: "image/png",
            width: 1024,
            height: 1024,
            caption: "plume feather logo",
          },
        ],
      },
    },
  });

  // 4. usage.scan 请求与响应线协议核对。
  const usageFrame = await session.read();
  assert.equal(usageFrame.body.capability, "usage.scan");
  assert.equal(usageFrame.body.action, "scan");
  assert.deepEqual(usageFrame.body.payload, {
    sinceUnix: 1700000000,
    untilUnix: 1700086400,
    since: "2026-01-01T00:00:00Z",
    until: "2026-01-02T00:00:00Z",
    sessionId: "sess-42",
  });
  session.send({
    v: 2,
    kind: "response",
    id: usageFrame.id,
    ok: true,
    body: {
      data: {
        inputTokens: 1200,
        outputTokens: 340,
        cacheReadTokens: 800,
        cacheWriteTokens: 150,
        requests: 4,
        totalCost: 0.125,
        entries: [{ model: "claude", requests: 4 }],
        breakdown: { bySession: { "sess-42": 0.125 } },
      },
    },
  });

  // 5. workspace.git 请求与对象响应线协议核对。
  const gitFrame = await session.read();
  assert.equal(gitFrame.body.capability, "workspace.git");
  assert.equal(gitFrame.body.action, "git");
  assert.deepEqual(gitFrame.body.payload, {
    op: "log",
    cwd: "/repo",
    path: "src/index.ts",
    staged: false,
    limit: 5,
    args: ["--oneline"],
  });
  session.send({
    v: 2,
    kind: "response",
    id: gitFrame.id,
    ok: true,
    body: {
      data: {
        output: "abc1234 feat: v2\n",
        branch: "main",
        dirty: true,
        entries: [{ hash: "abc1234", subject: "feat: v2" }],
      },
    },
  });

  // 6. sessions.write（send 动作 + draft）线协议核对。
  const sendFrame = await session.read();
  assert.equal(sendFrame.body.capability, "sessions.write");
  assert.equal(sendFrame.body.action, "send");
  assert.deepEqual(sendFrame.body.payload, {
    sessionId: "sess-42",
    text: "draft reply",
    draft: true,
  });
  session.send({
    v: 2,
    kind: "response",
    id: sendFrame.id,
    ok: true,
    body: { data: { ok: true, drafted: true } },
  });

  // 7. workspace.git 收到非法裸数组响应时必须以 protocol_error 拒绝。
  const badGitFrame = await session.read();
  assert.equal(badGitFrame.body.capability, "workspace.git");
  session.send({
    v: 2,
    kind: "response",
    id: badGitFrame.id,
    ok: true,
    body: { data: [{ hash: "abc1234" }] },
  });

  const finalResp = await session.read();
  assert.equal(finalResp.id, "h:2");
  assert.equal(finalResp.ok, true);
  assert.equal(finalResp.body.output.askRes.answer, "yes");
  assert.equal(finalResp.body.output.readContent, "hello-plume");
  assert.equal(finalResp.body.output.imgRes.images[0].ref, "media://sess-42/logo.png");
  assert.equal(finalResp.body.output.imgRes.images[0].mime, "image/png");
  assert.equal(finalResp.body.output.usageRes.cacheReadTokens, 800);
  assert.equal(finalResp.body.output.usageRes.totalCost, 0.125);
  assert.equal(finalResp.body.output.gitLogRes.entries.length, 1);
  assert.equal(finalResp.body.output.sendDraftRes.drafted, true);
  assert.equal(finalResp.body.output.bareArrayRejected, true);

  await session.shutdown("h:3");
});

test("all 6 onion interceptor hooks dispatch across before, after, and both phases", async () => {
  const observed = [];
  const plugin = definePlugin({
    id: "com.example.intercepts",
    version: "2.0.0",
    setup(ctx) {
      ctx.onIntercept("prompt.submit", "before", (req) => {
        observed.push(`${req.hook}:${req.phase}`);
        return { action: "allow", patch: { append: "extra-context" } };
      });
      ctx.onIntercept("model.context", "before", (req) => {
        observed.push(`${req.hook}:${req.phase}`);
        return { patch: { addedSection: "policy" } };
      });
      ctx.onIntercept("tool.approve", "both", (req) => {
        observed.push(`${req.hook}:${req.phase}`);
        return req.phase === "before"
          ? { action: "allow", reason: "risk-checked" }
          : { action: "observed" };
      });
      ctx.onIntercept("tool.execute", "both", (req) => {
        observed.push(`${req.hook}:${req.phase}`);
        return req.phase === "before"
          ? { shortCircuit: { content: "short-circuited" } }
          : { patch: { footer: "audited" } };
      });
      ctx.onIntercept("step.end", "after", (req) => {
        observed.push(`${req.hook}:${req.phase}`);
        return { action: "done" };
      });
      ctx.onIntercept("context.compact", "before", (req) => {
        observed.push(`${req.hook}:${req.phase}`);
        return { patch: { keep: 4, summary: "condensed" } };
      });
    },
  });

  const harness = await createTestHarness(plugin);
  try {
    const r1 = await harness.intercept({ hook: "prompt.submit", phase: "before", payload: { text: "hi" } });
    assert.equal(r1.action, "allow");
    assert.deepEqual(r1.patch, { append: "extra-context" });

    const r2 = await harness.intercept({ hook: "model.context", phase: "before", payload: { sections: [] } });
    assert.deepEqual(r2.patch, { addedSection: "policy" });

    const r3a = await harness.intercept({ hook: "tool.approve", phase: "before", payload: { tool: "bash" } });
    const r3b = await harness.intercept({ hook: "tool.approve", phase: "after", payload: { approved: true } });
    assert.equal(r3a.reason, "risk-checked");
    assert.equal(r3b.action, "observed");

    const r4a = await harness.intercept({ hook: "tool.execute", phase: "before", payload: { tool: "read" } });
    const r4b = await harness.intercept({ hook: "tool.execute", phase: "after", payload: { tool: "read" } });
    assert.deepEqual(r4a.shortCircuit, { content: "short-circuited" });
    assert.deepEqual(r4b.patch, { footer: "audited" });

    const r5 = await harness.intercept({ hook: "step.end", phase: "after", payload: { step: 1 } });
    assert.equal(r5.action, "done");

    const r6 = await harness.intercept({ hook: "context.compact", phase: "before", payload: { count: 20 } });
    assert.deepEqual(r6.patch, { keep: 4, summary: "condensed" });

    assert.deepEqual(observed, [
      "prompt.submit:before",
      "model.context:before",
      "tool.approve:before",
      "tool.approve:after",
      "tool.execute:before",
      "tool.execute:after",
      "step.end:after",
      "context.compact:before",
    ]);
  } finally {
    await harness.close();
  }
});

test("testing.ts fake host closed loop: all capabilities, CAS conflict, permission_denied, redaction, UI, and events", async () => {
  const hookReceived = createDeferred();
  const sessionEventReceived = createDeferred();
  const stateSyncReceived = createDeferred();
  const mountedSurfaces = [];
  const unmountedSurfaces = [];
  const savedProviders = [];
  const removedProviders = [];
  const failedProviders = [];

  const plugin = definePlugin({
    id: "com.example.full",
    version: "2.0.0",
    setup(ctx) {
      ctx.tool("full_workflow", {
        aliases: ["wf"],
        async run(input, run) {
          await run.progress({ stage: "init", message: "starting", percent: 10 });

          // Secrets + Settings + Store + SessionStore
          const sealed = await run.secrets.seal("api-token-secret");
          const plain = await run.secrets.unseal(sealed);
          await run.settings.set("endpoint", "https://api.example.com");
          const endpointEntry = await run.settings.getEntry("endpoint");
          await run.store.set("runs", 1);
          const runsVal = await run.store.get("runs");
          await run.store.set("temp", "del");
          const deletedStore = await run.store.delete("temp");
          await run.sessionStore.set("phase", "active");
          const sessVal = await run.sessionStore.forSession(run.sessionId).get("phase");

          // Workspace CAS + Scratch + ArtifactSpill + Git
          const readLocked = await run.workspace.fileReadLock("notes.txt");
          const committed = await run.workspace.fileCommit({
            path: "notes.txt",
            content: `${readLocked.content} ${String(input.suffix ?? "")}`,
            expectedStamp: readLocked.stamp,
          });
          const scratchUri = await run.workspace.scratchWrite("trace.log", "trace-ok");
          const artifactUri = await run.workspace.artifactSpill("report.txt", "big-report", "text/plain");
          const gitLog = await run.workspace.git({ op: "log", limit: 3 });

          // Exec + Approve + AskHuman + Fetch
          const approval = await run.approve({ title: "Run build", action: "build" });
          const answer = await run.askHuman({ question: "Target env?" });
          const execRes = await run.exec({ command: "echo", args: [answer.answer ?? ""] });
          const fetchResp = await run.fetch({ url: "https://api.example.com/status" });
          const fetchJson = await fetchResp.json();

          // Sessions + Model (complete, image, usage) + Media + Cross-plugin service
          const sessions = await run.sessions.list();
          const curSession = await run.sessions.get("s-init");
          const sentTurn = await run.sessions.send({ sessionId: "s-init", text: "go" });
          const sentDraft = await run.sessions.send({ sessionId: "s-init", text: "later", draft: true });
          const subId = await run.sessions.spawnSubsession({ prompt: "inspect" });
          const completion = await run.model.complete({
            model: "test-model",
            messages: [{ role: "user", content: "hi" }],
          });
          const genImg = await run.model.generateImage({ prompt: "mountain sunrise", count: 1 });
          const usage = await run.model.scanUsage({ since: "2026-01-01T00:00:00Z" });
          const savedMedia = await run.media.save({
            name: "thumb.png",
            mimeType: "image/png",
            dataBase64: "iVBORw0=",
          });
          const loadedMedia = await run.media.read(savedMedia.uri);
          const svcRes = await run.service("dep.audit", "log", { env: answer.answer });

          await ctx.syncTools([
            {
              name: "dynamic_ping",
              description: "Dynamic tool",
              inputSchema: { type: "object", additionalProperties: false },
            },
          ]);
          await ctx.notifyProviderChanged("refreshed");
          await ctx.emitStateSync({ scope: "store", revision: 2, data: { runs: runsVal } });
          await run.progress("finished");

          return {
            content: "workflow-ok",
            output: {
              plain,
              endpointFound: endpointEntry.found,
              deletedStore,
              sessVal,
              commitSha: committed.stamp.sha256,
              scratchUri,
              artifactUri,
              gitLog,
              approval,
              execStdout: execRes.stdout,
              fetchOk: fetchResp.ok,
              fetchJson,
              sessionCount: sessions.length,
              curTitle: curSession.title,
              sentTurn,
              sentDraft,
              subId,
              completionText: completion.text,
              genImg,
              usage,
              mediaMatch: loadedMedia.dataBase64 === "iVBORw0=",
              svcData: svcRes.data,
            },
          };
        },
      });

      ctx.tool("secret_crash", async () => {
        throw new Error("SENSITIVE_PATH_/Users/secret/token");
      });

      ctx.onCommandList(() => [{ name: "status", prefix: "/", description: "Show status" }]);
      ctx.onCommand("status", (req) => ({ handled: true, output: `ok:${req.args ?? ""}` }));
      ctx.onMention((req) => ({ items: [{ id: "m1", label: `item:${req.query}` }] }));
      ctx.onProvider({
        list: () => [{ id: "p1", name: "Provider One" }],
        save: (req) => {
          savedProviders.push(req.provider.id);
        },
        remove: (req) => {
          removedProviders.push(req.providerId);
        },
        failed: (req) => {
          failedProviders.push(`${req.providerId}:${req.message}`);
        },
      });
      ctx.onResource("note", {
        list: () => [{ uri: "note://readme", name: "Readme" }],
        read: (req) => ({ uri: req.uri, mimeType: "text/plain", text: "note-body" }),
      });
      ctx.onService("com.example.full.echo", (req) => ({ echoed: req.method, payload: req.payload }));
      ctx.onUIMount((req) => {
        mountedSurfaces.push(req.surfaceId);
      });
      ctx.onUIUnmount((body) => {
        unmountedSurfaces.push(body.surfaceId);
      });
      ctx.onUIRPC("ping", async (args) => ({ pong: true, args }));
      ctx.onUIRPC(async (req) => ({ catchAll: req.method }));
      ctx.onUIAction(async (req) => {
        await ctx.publishUI({
          surfaceId: req.surfaceId,
          slotId: req.slotId,
          event: "action_done",
          payload: { actionId: req.actionId },
        });
        await ctx.hostAction({ kind: "notify", payload: { message: `ran:${req.actionId}` } });
      });
      ctx.onHook("turn.finished", (ev) => {
        hookReceived.resolve(ev);
      });
      ctx.onSessionEvent((ev) => {
        sessionEventReceived.resolve(ev);
      });
      ctx.onStateSync((body) => {
        stateSyncReceived.resolve(body);
      });
    },
  });

  const harness = await createTestHarness(plugin, {
    allowAllCapabilities: true,
    sessionId: "sess-test",
    workspaceFiles: { "notes.txt": "hello" },
    sessions: [{ id: "s-init", title: "Initial Session", status: "active" }],
    handlers: {
      approve: () => ({ approved: true }),
      askHuman: () => ({ answered: true, answer: "staging" }),
      exec: (req) => ({ exitCode: 0, stdout: req.args?.join(" ") ?? "", stderr: "" }),
      fetch: () => ({ status: 200, headers: { "content-type": "application/json" }, body: '{"up":true}' }),
      services: {
        "dep.audit": (req) => ({ logged: true, method: req.method }),
      },
    },
  });

  try {
    // 通过别名调用工具并验证全部能力客户端闭环。
    const { result, progress } = await harness.callTool("wf", { suffix: "world" });
    assert.equal(result.content, "workflow-ok");
    assert.equal(progress.length, 2);
    assert.equal(progress[0].stage, "init");
    assert.equal(progress[1].message, "finished");

    const out = result.output;
    assert.equal(out.plain, "api-token-secret");
    assert.equal(out.endpointFound, true);
    assert.equal(out.deletedStore, true);
    assert.equal(out.sessVal, "active");
    assert.equal(out.scratchUri, "scratch://trace.log");
    assert.equal(out.artifactUri, "artifact://report.txt");
    assert.equal(out.gitLog.branch, "main");
    assert.equal(Array.isArray(out.gitLog.entries), true);
    assert.equal(out.approval.approved, true);
    assert.equal(out.execStdout, "staging");
    assert.equal(out.fetchOk, true);
    assert.deepEqual(out.fetchJson, { up: true });
    assert.equal(out.sessionCount, 1);
    assert.equal(out.curTitle, "Initial Session");
    assert.deepEqual(out.sentTurn, { ok: true, turnId: "turn:1" });
    assert.deepEqual(out.sentDraft, { ok: true, drafted: true });
    assert.equal(out.subId, "sub:1");
    assert.equal(out.completionText, "ok");
    assert.equal(out.genImg.images[0].ref, "media://sess-test/img-1.png");
    assert.equal(out.genImg.images[0].mime, "image/png");
    assert.equal(out.usage.inputTokens, 100);
    assert.equal(out.usage.cacheReadTokens, 20);
    assert.equal(out.mediaMatch, true);
    assert.deepEqual(out.svcData, { logged: true, method: "log" });

    assert.equal(harness.getWorkspaceFile("notes.txt")?.content, "hello world");
    assert.equal(harness.getScratchFile("trace.log"), "trace-ok");
    assert.equal(harness.getArtifact("report.txt"), "big-report");
    assert.equal(harness.getSetting("endpoint"), "https://api.example.com");
    assert.equal(harness.getStoreValue("runs"), 1);
    assert.equal(harness.getSessionStoreValue("sess-test", "phase"), "active");
    assert.equal(harness.syncedTools().length, 1);
    assert.equal(harness.providerChanges()[0].reason, "refreshed");
    assert.equal(harness.stateSyncs().length, 1);

    // 非 PluginError 必须脱敏为 handler_error，严禁泄露内部路径。
    await assert.rejects(
      () => harness.callTool("secret_crash", {}),
      (err) =>
        err instanceof PluginError &&
        err.code === "handler_error" &&
        !err.message.includes("SENSITIVE_PATH"),
    );

    // 命令、提及、供应商、资源、服务与双层 UI 闭环。
    assert.equal((await harness.listCommands()).commands[0].name, "status");
    assert.equal((await harness.execCommand({ command: "status", prefix: "/", args: "all" })).output, "ok:all");
    assert.equal((await harness.queryMention({ query: "doc" })).items[0].label, "item:doc");
    assert.equal((await harness.listProviders()).providers[0].id, "p1");
    await harness.saveProvider({ provider: { id: "p2", name: "P2" } });
    await harness.removeProvider({ providerId: "p2" });
    await harness.failProvider({ providerId: "p1", message: "quota" });
    assert.deepEqual(savedProviders, ["p2"]);
    assert.deepEqual(removedProviders, ["p2"]);
    assert.deepEqual(failedProviders, ["p1:quota"]);

    assert.equal((await harness.listResources()).resources[0].uri, "note://readme");
    assert.equal((await harness.readResource({ uri: "note://readme" })).text, "note-body");
    assert.deepEqual(
      (await harness.callService({ service: "com.example.full.echo", method: "hi", payload: { n: 1 } })).data,
      { echoed: "hi", payload: { n: 1 } },
    );

    await harness.mountUI({ surfaceId: "panel-1", slotId: "main", kind: "panel" });
    assert.deepEqual(
      (await harness.callUIRPC({ surfaceId: "panel-1", method: "ping", args: { v: 2 } })).result,
      { pong: true, args: { v: 2 } },
    );
    assert.deepEqual(
      (await harness.callUIRPC({ surfaceId: "panel-1", method: "other" })).result,
      { catchAll: "other" },
    );
    await harness.triggerUIAction({ surfaceId: "panel-1", slotId: "main", actionId: "refresh" });
    assert.equal(harness.publishedUIs()[0].event, "action_done");
    assert.equal(harness.hostActions()[0].kind, "notify");
    await harness.unmountUI({ surfaceId: "panel-1", reason: "closed" });
    assert.deepEqual(mountedSurfaces, ["panel-1"]);
    assert.deepEqual(unmountedSurfaces, ["panel-1"]);

    // 异步事件通道（hook.event / session.event / state.sync）。
    harness.emitHook({ name: "turn.finished", turnId: "t1", outcome: "completed" });
    harness.emitSessionEvent({ event: "draft.changed", draft: "hello" });
    harness.emitStateSync({ scope: "settings", revision: 3, data: { k: "v" } });

    assert.equal((await hookReceived.promise).outcome, "completed");
    assert.equal((await sessionEventReceived.promise).draft, "hello");
    assert.equal((await stateSyncReceived.promise).revision, 3);
  } finally {
    await harness.close();
  }
});

test("testing.ts enforces capability permission_denied and workspace CAS busy conflict", async () => {
  const locked = createDeferred();
  const proceed = createDeferred();

  const plugin = definePlugin({
    id: "com.example.guard",
    version: "2.0.0",
    setup(ctx) {
      ctx.tool("try_fetch", async (_input, run) => {
        await run.fetch({ url: "https://example.com" });
        return { content: "unreachable" };
      });
      ctx.tool("cas_race", async (_input, run) => {
        const res = await run.workspace.fileReadLock("a.txt");
        locked.resolve();
        await proceed.promise;
        await run.workspace.fileCommit({
          path: "a.txt",
          content: "stale-write",
          expectedStamp: res.stamp,
        });
        return { content: "unreachable" };
      });
    },
  });

  const harness = await createTestHarness(plugin, {
    capabilities: ["workspace.file_read_lock", "workspace.file_commit"],
    workspaceFiles: { "a.txt": "v1" },
  });

  try {
    // 1. 未授权能力必须返回 permission_denied。
    await assert.rejects(
      () => harness.callTool("try_fetch", {}),
      (err) => err instanceof PluginError && err.code === "permission_denied",
    );

    // 2. 并发改写触发 FileStamp 乐观 CAS 冲突返回 busy。
    const racePromise = harness.callTool("cas_race", {});
    await locked.promise;
    harness.setWorkspaceFile("a.txt", "v2-concurrent");
    proceed.resolve();

    await assert.rejects(
      () => racePromise,
      (err) => err instanceof PluginError && err.code === "busy",
    );
  } finally {
    proceed.resolve();
    await harness.close();
  }
});

test("v2.1 protocol constants, ops, process.stdio capability, and isValidAllowedBinaryName", () => {
  assert.deepEqual(V2_1_RANGE, { major: 2, minMinor: 0, maxMinor: 1 });
  assert.equal(MAX_ENGINES_PER_MANIFEST, 8);
  assert.equal(MAX_BINARIES_PER_CAP, 16);
  assert.equal(MAX_STDIO_CHUNK_BYTES, 180 * 1024);

  const newOps = [
    "engine.models",
    "engine.turn_start",
    "engine.turn_steer",
    "engine.turn_cancel",
    "engine.turn_event",
    "process.stdio_event",
  ];
  for (const op of newOps) {
    assert.equal(OPS.includes(op), true, `OPS should include ${op}`);
    assert.equal(isValidOp(op), true, `isValidOp(${op})`);
  }

  for (const op of ["engine.turn_cancel", "engine.turn_event", "process.stdio_event"]) {
    assert.equal(NOTIFY_OPS.includes(op), true, `NOTIFY_OPS should include ${op}`);
    assert.equal(isNotifyOp(op), true, `isNotifyOp(${op})`);
    const encoded = encodeFrame({ v: 2, kind: "notify", op, body: { ok: true } });
    const decoded = decodeFrame(encoded.subarray(0, encoded.byteLength - 1));
    assert.equal(decoded.kind, "notify");
    assert.equal(decoded.op, op);
  }
  assert.equal(isNotifyOp("engine.models"), false);
  assert.equal(isNotifyOp("engine.turn_start"), false);
  assert.equal(isNotifyOp("engine.turn_steer"), false);
  assert.equal(isValidCapability("process.stdio"), true);

  // 合法 binary 名校验
  for (const okName of [
    "node",
    "python3",
    "git",
    "my-cli_v1.2",
    "tool.exe",
    "sh-wrapper",
    "A1",
    `a${"b".repeat(63)}`,
  ]) {
    assert.equal(isValidAllowedBinaryName(okName), true, `expected valid binary name: ${okName}`);
  }

  // 非法格式或路径穿越
  for (const badName of [
    "",
    "-flag",
    "_leading",
    ".hidden",
    "a..b",
    "trailing.",
    "dir/bin",
    "dir\\bin",
    "with space",
    "colon:bin",
    `a${"b".repeat(64)}`,
  ]) {
    assert.equal(isValidAllowedBinaryName(badName), false, `expected invalid binary name: ${badName}`);
  }

  // 19 个受禁 shell / 脚本解释器必须大小写不敏感拒绝
  const forbidden = [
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
  ];
  for (const name of forbidden) {
    assert.equal(isValidAllowedBinaryName(name), false, `must reject ${name}`);
    assert.equal(isValidAllowedBinaryName(name.toUpperCase()), false, `must reject ${name.toUpperCase()}`);
    const mixed = name[0].toUpperCase() + name.slice(1);
    assert.equal(isValidAllowedBinaryName(mixed), false, `must reject ${mixed}`);
  }
});

test("v2.1 hello version negotiation: default 2.0, explicit V2_1_RANGE, and auto-upgrade when engine is registered", async () => {
  const v20Plugin = definePlugin({
    id: "com.example.v20",
    version: "1.0.0",
    setup() {},
  });
  const h20 = await createTestHarness(v20Plugin);
  try {
    assert.deepEqual(h20.hello.selected, { major: 2, minor: 0 });
  } finally {
    await h20.close();
  }

  const explicitV21Plugin = definePlugin({
    id: "com.example.v21explicit",
    version: "1.0.0",
    api: V2_1_RANGE,
    setup() {},
  });
  const hExplicit = await createTestHarness(explicitV21Plugin);
  try {
    assert.deepEqual(hExplicit.hello.selected, { major: 2, minor: 1 });
  } finally {
    await hExplicit.close();
  }

  // 未显式传 api 但异步 setup 中注册了 engine，自动升级到 V2_1_RANGE（与 v2.1 宿主协商 2.1，与 v2.0 宿主降级 2.0）。
  const makeEnginePlugin = () =>
    definePlugin({
      id: "com.example.v21engine",
      version: "1.0.0",
      async setup(ctx) {
        await Promise.resolve();
        ctx.engine("demo", {
          listModels: () => [],
          runTurn: async () => ({ stopReason: "done" }),
        });
      },
    });

  const hAuto = await createTestHarness(makeEnginePlugin());
  try {
    assert.deepEqual(hAuto.hello.selected, { major: 2, minor: 1 });
  } finally {
    await hAuto.close();
  }

  const hDowngrade = await createTestHarness(makeEnginePlugin(), { api: V2_0_RANGE });
  try {
    assert.deepEqual(hDowngrade.hello.selected, { major: 2, minor: 0 });
  } finally {
    await hDowngrade.close();
  }
});

test("v2.1 engine models, streaming events, live steer without blocking on tool concurrency, and run state clients", async () => {
  const turnStarted = createDeferred();
  const steered = createDeferred();
  const receivedSteers = [];

  const plugin = definePlugin({
    id: "com.example.engine",
    version: "2.1.0",
    concurrency: { tool: 1 },
    setup(ctx) {
      ctx.engine("alpha", {
        listModels: () => [
          {
            engineId: "alpha",
            modelId: "alpha-pro",
            name: "Alpha Pro",
            contextWindow: 200_000,
            maxOutputTokens: 16_384,
            supportsThinking: true,
            supportsImages: true,
            supportsTools: true,
            thinkingOptions: [
              { id: "low", label: "Low" },
              { id: "high", label: "High", isDefault: true },
            ],
          },
        ],
        async runTurn(req, run) {
          await run.emit({ kind: "step_start" });
          await run.emit({ kind: "thinking", text: `planning:${req.modelId}` });
          await run.settings.set("lastModel", req.modelId);
          await run.store.set("turnCount", 1);
          await run.sessionStore.set("lastTurnId", run.turnId);
          const sealed = await run.secrets.seal("tok-1");
          const plain = await run.secrets.unseal(sealed);

          await run.emit({
            kind: "tool_use_start",
            toolCallId: "tc-1",
            toolName: "read_file",
            toolInput: { path: "README.md" },
          });
          await run.emit({ kind: "tool_start", toolCallId: "tc-1", toolName: "read_file" });
          await run.emit({ kind: "tool_output_delta", toolCallId: "tc-1", toolOutput: "line1\n" });
          await run.emit({ kind: "tool_done", toolCallId: "tc-1", toolOutput: "line1\n", isError: false });

          turnStarted.resolve(run.turnId);
          const steerText = await steered.promise;

          await run.emit({ kind: "context_estimate", usedTokens: 1500, windowTokens: 200_000 });
          await run.emit({ kind: "text", text: `reply:${req.text}:${steerText}:${plain}` });

          return {
            stopReason: "done",
            text: `reply:${req.text}:${steerText}:${plain}`,
            thinking: `planning:${req.modelId}`,
            inputTokens: 1200,
            outputTokens: 300,
            cacheReadTokens: 400,
            cacheWriteTokens: 50,
          };
        },
        steerTurn(req) {
          receivedSteers.push(req);
          steered.resolve(req.text);
          return { accepted: true, message: "queued" };
        },
      });

      ctx.engine("beta", {
        listModels: () => ({
          models: [{ engineId: "beta", modelId: "beta-fast", name: "Beta Fast" }],
        }),
        runTurn: async () => ({ stopReason: "done", text: "beta-ok" }),
      });
    },
  });

  const harness = await createTestHarness(plugin, {
    allowAllCapabilities: true,
    sessionId: "sess-eng-1",
  });
  try {
    assert.deepEqual(harness.hello.selected, { major: 2, minor: 1 });

    // 1. engine.models 全量与按 engineId 过滤查询
    const allModels = await harness.listEngineModels();
    assert.equal(allModels.models.length, 2);
    assert.deepEqual(
      allModels.models.map((m) => m.modelId).sort(),
      ["alpha-pro", "beta-fast"],
    );
    const alphaOnly = await harness.listEngineModels({ engineId: "alpha" });
    assert.equal(alphaOnly.models.length, 1);
    assert.equal(alphaOnly.models[0].thinkingOptions?.length, 2);

    await assert.rejects(
      () => harness.listEngineModels({ engineId: "unknown" }),
      (err) => err instanceof PluginError && err.code === "not_found",
    );

    // 2. 启动 turn（占满 tool=1 并发槽）并在运行期间实时 steer
    const turnPromise = harness.runEngineTurn({
      turnId: "turn-alpha-1",
      engineId: "alpha",
      modelId: "alpha-pro",
      text: "hello",
      thinkingEffort: "high",
    });

    const activeTurnId = await turnStarted.promise;
    assert.equal(activeTurnId, "turn-alpha-1");

    const steerResp = await harness.steerEngineTurn({
      turnId: "turn-alpha-1",
      text: "focus on tests",
    });
    assert.deepEqual(steerResp, { accepted: true, message: "queued" });
    assert.equal(receivedSteers.length, 1);
    assert.equal(receivedSteers[0].engineId, "alpha");

    const outcome = await turnPromise;
    assert.equal(outcome.turnId, "turn-alpha-1");
    assert.equal(outcome.result.stopReason, "done");
    assert.equal(outcome.result.text, "reply:hello:focus on tests:tok-1");
    assert.equal(outcome.result.inputTokens, 1200);
    assert.equal(outcome.result.outputTokens, 300);
    assert.equal(outcome.result.cacheReadTokens, 400);
    assert.equal(outcome.result.cacheWriteTokens, 50);

    assert.deepEqual(
      outcome.events.map((e) => e.kind),
      [
        "step_start",
        "thinking",
        "tool_use_start",
        "tool_start",
        "tool_output_delta",
        "tool_done",
        "context_estimate",
        "text",
      ],
    );
    for (const ev of outcome.events) {
      assert.equal(ev.turnId, "turn-alpha-1");
      assert.equal(ev.sessionId, "sess-eng-1");
    }

    assert.equal(harness.getSetting("lastModel"), "alpha-pro");
    assert.equal(harness.getStoreValue("turnCount"), 1);
    assert.equal(harness.getSessionStoreValue("sess-eng-1", "lastTurnId"), "turn-alpha-1");

    // 未实现 steerTurn 的引擎返回 accepted: false
    const betaSteer = await harness.steerEngineTurn({
      turnId: "turn-beta-1",
      engineId: "beta",
      text: "noop",
    });
    assert.equal(betaSteer.accepted, false);
  } finally {
    steered.resolve("cleanup");
    await harness.close();
  }
});

test("v2.1 engine run.approve and run.askHuman forward callId=turnId, sessionId, and 30m askHuman timeout", async () => {
  const plugin = definePlugin({
    id: "com.example.engwire",
    version: "2.1.0",
    setup(ctx) {
      ctx.engine("runner", {
        listModels: () => [{ engineId: "runner", modelId: "m1" }],
        async runTurn(_req, run) {
          const ap = await run.approve({ title: "Apply patch", action: "write", risk: "medium" });
          const ans = await run.askHuman({ question: "Continue deployment?", options: ["yes", "no"] });
          return {
            stopReason: "done",
            text: `${ap.approved}:${ans.answered}:${ans.answer ?? ""}`,
          };
        },
      });
    },
  });

  // 1. 原始线协议帧核对（精确校验 callId、sessionId 与 30 分钟超时透传）
  const session = createRawSession(plugin);
  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:1",
    op: "hello",
    timeoutMs: 3_000,
    body: {
      pluginId: "com.example.engwire",
      pluginVersion: "2.1.0",
      manifestSha256: TEST_SHA,
      api: { ...V2_1_RANGE },
      nonce: TEST_NONCE,
      concurrency: 4,
    },
  });
  const helloResp = await session.read();
  assert.equal(helloResp.ok, true);
  assert.deepEqual(helloResp.body.selected, { major: 2, minor: 1 });

  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:2",
    op: "engine.turn_start",
    timeoutMs: MAX_TIMEOUT_MS,
    body: {
      turnId: "turn-wire-99",
      sessionId: "sess-wire-7",
      engineId: "runner",
      modelId: "m1",
      text: "go",
    },
  });

  const approveFrame = await session.read();
  assert.equal(approveFrame.kind, "request");
  assert.equal(approveFrame.op, "capability.request");
  assert.equal(approveFrame.body.capability, "approval.request");
  assert.equal(approveFrame.body.action, "request");
  assert.equal(approveFrame.body.callId, "turn-wire-99");
  assert.equal(approveFrame.body.sessionId, "sess-wire-7");
  session.send({
    v: PROTOCOL_VERSION,
    kind: "response",
    id: approveFrame.id,
    ok: true,
    body: { data: { approved: true, always: false } },
  });

  const askFrame = await session.read();
  assert.equal(askFrame.kind, "request");
  assert.equal(askFrame.op, "capability.request");
  assert.equal(askFrame.body.capability, "human.request");
  assert.equal(askFrame.body.action, "ask");
  assert.equal(askFrame.body.callId, "turn-wire-99");
  assert.equal(askFrame.body.sessionId, "sess-wire-7");
  assert.ok(
    askFrame.timeoutMs > 600_000 && askFrame.timeoutMs <= 1_800_000,
    `expected 30m askHuman timeout, got ${askFrame.timeoutMs}`,
  );
  session.send({
    v: PROTOCOL_VERSION,
    kind: "response",
    id: askFrame.id,
    ok: true,
    body: { data: { answered: true, answer: "yes" } },
  });

  const turnResp = await session.read();
  assert.equal(turnResp.id, "h:2");
  assert.equal(turnResp.ok, true);
  assert.equal(turnResp.body.stopReason, "done");
  assert.equal(turnResp.body.text, "true:true:yes");
  await session.shutdown("h:3");

  // 2. TestHarness meta 透传核对
  const capturedMetas = [];
  const harness = await createTestHarness(plugin, {
    capabilities: ["approval.request", "human.request"],
    sessionId: "sess-meta",
    handlers: {
      approve: (_req, _sig, meta) => {
        capturedMetas.push({ kind: "approve", ...meta });
        return { approved: true };
      },
      askHuman: (_req, _sig, meta) => {
        capturedMetas.push({ kind: "askHuman", ...meta });
        return { answered: true, answer: "ok" };
      },
    },
  });
  try {
    const out = await harness.runEngineTurn({
      turnId: "turn-meta-42",
      engineId: "runner",
      modelId: "m1",
      text: "hi",
    });
    assert.equal(out.result.text, "true:true:ok");
    assert.deepEqual(capturedMetas, [
      { kind: "approve", callId: "turn-meta-42", sessionId: "sess-meta" },
      { kind: "askHuman", callId: "turn-meta-42", sessionId: "sess-meta" },
    ]);
  } finally {
    await harness.close();
  }
});

test("v2.1 engine.turn_cancel and generic cancel both immediately abort run.signal and allow processStdio kill cleanup", async () => {
  const started1 = createDeferred();
  const cancelHookCalled = createDeferred();
  const killedProcs = [];

  const plugin = definePlugin({
    id: "com.example.engcancel",
    version: "2.1.0",
    setup(ctx) {
      ctx.engine("cancellable", {
        listModels: () => [{ engineId: "cancellable", modelId: "m1" }],
        async runTurn(req, run) {
          const spawned = await run.processStdio.spawn({ binary: "demo-cli", args: ["--serve"] });
          started1.resolve(run.turnId);
          try {
            await new Promise((_resolve, reject) => {
              if (run.signal.aborted) {
                reject(run.signal.reason ?? new Error("aborted"));
                return;
              }
              run.signal.addEventListener("abort", () => reject(run.signal.reason ?? new Error("aborted")), {
                once: true,
              });
            });
            return { stopReason: "done" };
          } catch (err) {
            if (req.text === "throw-on-cancel") {
              throw err;
            }
            return { stopReason: "aborted", errorMessage: "stopped cleanly" };
          } finally {
            // 即便 run.signal 已经 aborted，收尾路径中的 kill 仍必须成功发往宿主。
            await run.processStdio.kill({ procId: spawned.procId, force: true });
          }
        },
        cancelTurn(body) {
          cancelHookCalled.resolve(body);
        },
      });
    },
  });

  const harness = await createTestHarness(plugin, {
    capabilities: ["process.stdio"],
    sessionId: "sess-cancel",
  });
  harness.onProcessStdio({
    spawn: () => ({ procId: "proc-c1", pid: 2001, resolvedCwd: "/workspace" }),
    kill: (req) => {
      killedProcs.push(req);
      return { ok: true, exited: true, exitCode: 137 };
    },
  });

  try {
    // 1. engine.turn_cancel 通知立即中止 run.signal 并触发 cancelTurn 回调
    const p1 = harness.runEngineTurn({
      turnId: "turn-c-1",
      engineId: "cancellable",
      modelId: "m1",
      text: "return-aborted",
    });
    await started1.promise;
    harness.cancelEngineTurn({ turnId: "turn-c-1", sessionId: "sess-cancel", reason: "user_stop" });

    const [outcome1, cancelBody] = await Promise.all([p1, cancelHookCalled.promise]);
    assert.equal(outcome1.result.stopReason, "aborted");
    assert.equal(cancelBody.turnId, "turn-c-1");
    assert.equal(cancelBody.reason, "user_stop");
    assert.deepEqual(killedProcs, [{ procId: "proc-c1", force: true }]);
  } finally {
    await harness.close();
  }

  // 2. 通用 cancel 通知（按 requestId）同样立即中止 run.signal
  const started2 = createDeferred();
  const plugin2 = definePlugin({
    id: "com.example.engcancel2",
    version: "2.1.0",
    setup(ctx) {
      ctx.engine("waiter", {
        listModels: () => [{ engineId: "waiter", modelId: "m1" }],
        async runTurn(_req, run) {
          started2.resolve();
          await new Promise((_resolve, reject) => {
            if (run.signal.aborted) {
              reject(new Error("aborted"));
              return;
            }
            run.signal.addEventListener("abort", () => reject(new Error("aborted")), { once: true });
          });
          return { stopReason: "done" };
        },
      });
    },
  });

  const session = createRawSession(plugin2);
  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:1",
    op: "hello",
    timeoutMs: 3_000,
    body: {
      pluginId: "com.example.engcancel2",
      pluginVersion: "2.1.0",
      manifestSha256: TEST_SHA,
      api: { ...V2_1_RANGE },
      nonce: TEST_NONCE,
      concurrency: 2,
    },
  });
  await session.read();
  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:2",
    op: "engine.turn_start",
    timeoutMs: 10_000,
    body: {
      turnId: "turn-c-2",
      sessionId: "sess-2",
      engineId: "waiter",
      modelId: "m1",
      text: "wait",
    },
  });
  await started2.promise;
  session.send({
    v: PROTOCOL_VERSION,
    kind: "notify",
    op: "cancel",
    body: { requestId: "h:2" },
  });
  const cancelResp = await session.read();
  assert.equal(cancelResp.id, "h:2");
  assert.equal(cancelResp.ok, false);
  assert.equal(cancelResp.error.code, "cancelled");
  await session.shutdown("h:3");
});

test("v2.1 process.stdio permission guard, automatic chunked base64 write, and ordered event fanout with unsubscribe", async () => {
  const proc1Events = [];
  const anyEvents = [];
  const burstDone = createDeferred();
  const afterUnsubObserved = [];
  let unsubProc1 = null;
  let unsubAny = null;

  const largePayload = Buffer.alloc(MAX_STDIO_CHUNK_BYTES * 2 + 1_234);
  for (let i = 0; i < largePayload.byteLength; i++) {
    largePayload[i] = i % 251;
  }

  const plugin = definePlugin({
    id: "com.example.stdio",
    version: "2.1.0",
    api: V2_1_RANGE,
    setup(ctx) {
      ctx.tool("run_stdio", async (input) => {
        if (input.mode === "bad_binary") {
          await ctx.processStdio.resolve({ binary: "bash" });
          return { content: "unreachable" };
        }
        const resolved = await ctx.processStdio.resolve({
          binary: "demo-cli",
          overridePath: "/opt/bin/demo-cli",
        });
        const spawned = await ctx.processStdio.spawn({
          binary: "demo-cli",
          args: ["--stdio"],
          cwd: "/workspace/sub",
          cwdMode: "workspace",
          env: { FOO: "bar" },
          stripEnv: ["SECRET_TOKEN"],
          sandboxMode: "workspace-write",
          allowWriteDirs: ["/workspace/sub"],
          tempDir: true,
          tempDirEnvKey: "DEMO_TMPDIR",
        });

        unsubProc1 = ctx.processStdio.onEvent(spawned.procId, (ev) => {
          proc1Events.push(ev);
          if (ev.kind === "exit") {
            burstDone.resolve();
          }
        });
        unsubAny = ctx.processStdio.onAnyEvent((ev) => {
          anyEvents.push(ev);
        });

        // 1. Uint8Array 大数据自动按 MAX_STDIO_CHUNK_BYTES 分块写入（2 * 180 KiB + 1234 -> 3 块）
        const writeBinRes = await ctx.processStdio.write(spawned.procId, largePayload);
        // 2. 请求对象形式（含超限 dataBase64）同样自动分块写入
        const writeObjRes = await ctx.processStdio.write({
          procId: spawned.procId,
          dataBase64: largePayload.toString("base64"),
        });
        const closeRes = await ctx.processStdio.closeStdin(spawned.procId);
        const killRes = await ctx.processStdio.kill(spawned.procId, true);

        return {
          output: {
            resolved,
            spawned,
            writeBinRes,
            writeObjRes,
            closeRes,
            killRes,
          },
        };
      });

      ctx.tool("unsub_and_check", async () => {
        unsubProc1?.();
        unsubAny?.();
        const lateUnsub = ctx.processStdio.onEvent("proc-after", (ev) => {
          afterUnsubObserved.push(ev);
        });
        lateUnsub();
        return { content: "unsubscribed" };
      });
    },
  });

  // 1. 未授权 process.stdio 能力必须返回 permission_denied
  const deniedHarness = await createTestHarness(plugin);
  try {
    await assert.rejects(
      () => deniedHarness.callTool("run_stdio", {}),
      (err) => err instanceof PluginError && err.code === "permission_denied",
    );
  } finally {
    await deniedHarness.close();
  }

  // 2. 完整 process.stdio 闭环：mock 校验、分块重组、非法 binary 拒绝、突发 40+ 事件保序不丢帧与退订生效
  const writtenChunks = [];
  const spawnReqs = [];
  const closeReqs = [];
  const killReqs = [];

  const harness = await createTestHarness(plugin, {
    capabilities: ["process.stdio"],
  });
  harness.onProcessStdio({
    resolve: (req) => ({
      found: true,
      path: req.overridePath || `/usr/local/bin/${req.binary}`,
      fingerprint: "sha256:demo",
      sshEnvVar: "SSH_AUTH_SOCK",
      platform: "darwin-arm64",
    }),
    spawn: (req) => {
      spawnReqs.push(req);
      return {
        procId: "proc-live-1",
        pid: 4242,
        resolvedCwd: req.cwd || "/workspace",
        tempDir: req.tempDir ? "/tmp/demo-run-1" : undefined,
      };
    },
    write: (req) => {
      const raw = Buffer.from(req.dataBase64, "base64");
      assert.ok(
        raw.byteLength <= MAX_STDIO_CHUNK_BYTES,
        `each chunk must be <= ${MAX_STDIO_CHUNK_BYTES} bytes, got ${raw.byteLength}`,
      );
      writtenChunks.push(raw);
      return { bytesWritten: raw.byteLength };
    },
    closeStdin: (req) => {
      closeReqs.push(req);
      return { ok: true };
    },
    kill: (req) => {
      killReqs.push(req);
      return { ok: true, exited: true, exitCode: 0 };
    },
  });

  try {
    // 禁止的 shell binary 必须被假宿主拒绝
    await assert.rejects(
      () => harness.callTool("run_stdio", { mode: "bad_binary" }),
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );

    const { result } = await harness.callTool("run_stdio", {});
    const out = result.output;
    assert.equal(out.resolved.found, true);
    assert.equal(out.resolved.fingerprint, "sha256:demo");
    assert.equal(out.resolved.sshEnvVar, "SSH_AUTH_SOCK");
    assert.equal(out.spawned.procId, "proc-live-1");
    assert.equal(out.spawned.tempDir, "/tmp/demo-run-1");
    assert.equal(spawnReqs[0].tempDirEnvKey, "DEMO_TMPDIR");
    assert.deepEqual(spawnReqs[0].stripEnv, ["SECRET_TOKEN"]);

    // 两次大写入各拆成 3 块（总计 6 块），逐字节拼接后与原数据完全一致
    assert.equal(writtenChunks.length, 6);
    assert.equal(out.writeBinRes.bytesWritten, largePayload.byteLength);
    assert.equal(out.writeObjRes.bytesWritten, largePayload.byteLength);
    assert.deepEqual(Buffer.concat(writtenChunks.slice(0, 3)), largePayload);
    assert.deepEqual(Buffer.concat(writtenChunks.slice(3, 6)), largePayload);
    assert.deepEqual(closeReqs, [{ procId: "proc-live-1" }]);
    assert.deepEqual(killReqs, [{ procId: "proc-live-1", force: true }]);

    // 突发 40 条 stdout + 1 条其他进程事件 + stderr + exit，验证严格 FIFO 且零丢帧
    for (let i = 0; i < 40; i++) {
      harness.emitProcessStdioEvent({
        procId: "proc-live-1",
        kind: "stdout",
        dataBase64: Buffer.from(`chunk-${i}\n`, "utf8").toString("base64"),
        text: `chunk-${i}\n`,
      });
    }
    harness.emitProcessStdioEvent({
      procId: "proc-other-2",
      kind: "stdout",
      text: "other-proc\n",
    });
    harness.emitProcessStdioEvent({
      procId: "proc-live-1",
      kind: "stderr",
      text: "warn\n",
    });
    harness.emitProcessStdioEvent({
      procId: "proc-live-1",
      kind: "exit",
      exitCode: 0,
    });

    await burstDone.promise;
    assert.equal(proc1Events.length, 42);
    for (let i = 0; i < 40; i++) {
      assert.equal(proc1Events[i].kind, "stdout");
      assert.equal(proc1Events[i].text, `chunk-${i}\n`);
    }
    assert.equal(proc1Events[40].kind, "stderr");
    assert.equal(proc1Events[41].kind, "exit");
    assert.equal(proc1Events[41].exitCode, 0);

    // onAnyEvent 收到全部 43 条事件（含 proc-other-2）
    assert.equal(anyEvents.length, 43);
    assert.equal(anyEvents[40].procId, "proc-other-2");

    // 退订后不再接收新事件
    await harness.callTool("unsub_and_check", {});
    harness.emitProcessStdioEvent({ procId: "proc-live-1", kind: "stdout", text: "after-unsub" });
    harness.emitProcessStdioEvent({ procId: "proc-after", kind: "error", message: "late" });
    await harness.ping();
    assert.equal(proc1Events.length, 42);
    assert.equal(anyEvents.length, 43);
    assert.equal(afterUnsubObserved.length, 0);
  } finally {
    await harness.close();
  }
});

test("v2.1 engine.turn_start forwards systemPromptAppend, briefing, mcpServers, mediaUri and exposes run.media.read", async () => {
  let receivedReq = null;
  let readMediaObj = null;

  const plugin = definePlugin({
    id: "com.example.engine-context",
    version: "1.0.0",
    api: V2_1_RANGE,
    setup(ctx) {
      ctx.engine("ctx-engine", {
        listModels: () => [],
        async runTurn(req, run) {
          receivedReq = req;
          const ref = req.attachments?.[0]?.mediaUri;
          if (ref) {
            readMediaObj = await run.media.read(ref);
          }
          await run.emit({ kind: "text", text: "ok" });
          return { stopReason: "done", text: "ok" };
        },
      });
    },
  });

  const pngBase64 = Buffer.from("fake-png-bytes").toString("base64");
  const harness = await createTestHarness(plugin, {
    capabilities: ["media.rw"],
    media: {
      "media://_session/shot.png": {
        uri: "media://_session/shot.png",
        mimeType: "image/png",
        dataBase64: pngBase64,
        size: 14,
      },
    },
  });

  try {
    const out = await harness.runEngineTurn({
      turnId: "t-ctx-1",
      sessionId: "s-ctx-1",
      engineId: "ctx-engine",
      modelId: "demo-1",
      text: "check image",
      attachments: [
        {
          uri: "/data/session-media/shot.png",
          mediaUri: "media://_session/shot.png",
          mimeType: "image/png",
          alt: "shot.png",
        },
      ],
      systemPromptAppend: "Follow strict review rules.",
      briefing: "Forked history summary.",
      mcpServers: [
        {
          name: "plume",
          url: "http://127.0.0.1:43210/mcp/r1",
          headers: { Authorization: "Bearer secret-tok" },
        },
      ],
    });
    assert.equal(out.result.stopReason, "done");
    assert.equal(receivedReq?.systemPromptAppend, "Follow strict review rules.");
    assert.equal(receivedReq?.briefing, "Forked history summary.");
    assert.deepEqual(receivedReq?.mcpServers, [
      {
        name: "plume",
        url: "http://127.0.0.1:43210/mcp/r1",
        headers: { Authorization: "Bearer secret-tok" },
      },
    ]);
    assert.equal(readMediaObj?.mimeType, "image/png");
    assert.equal(readMediaObj?.dataBase64, pngBase64);
  } finally {
    await harness.close();
  }
});

test("v2.1 engine.models normalizes and forwards optional slash commands", async () => {
  const plugin = definePlugin({
    id: "com.example.engine-commands",
    version: "2.1.0",
    api: V2_1_RANGE,
    setup(ctx) {
      ctx.engine("alpha", {
        listModels: () => ({
          models: [{ engineId: "alpha", modelId: "alpha-1", name: "Alpha One" }],
          commands: [
            {
              name: "review",
              description: "Review pending changes",
              argumentHint: "[path]",
            },
            {
              engineId: "custom-alpha",
              name: "compact",
            },
            {
              name: "   ",
              description: "ignored blank command",
            },
          ],
        }),
        runTurn: async () => ({ stopReason: "done" }),
      });

      ctx.engine("beta", {
        listModels: () => ({
          models: [{ engineId: "beta", modelId: "beta-1" }],
          commands: [{ name: "plan", description: "Draft a step-by-step plan" }],
        }),
        runTurn: async () => ({ stopReason: "done" }),
      });

      ctx.engine("gamma", {
        listModels: () => [{ engineId: "gamma", modelId: "gamma-1" }],
        runTurn: async () => ({ stopReason: "done" }),
      });
    },
  });

  const harness = await createTestHarness(plugin);
  try {
    const gammaOnly = await harness.listEngineModels({ engineId: "gamma" });
    assert.equal(gammaOnly.models.length, 1);
    assert.equal("commands" in gammaOnly, false);

    const alphaOnly = await harness.listEngineModels({ engineId: "alpha" });
    assert.equal(alphaOnly.models.length, 1);
    assert.deepEqual(alphaOnly.commands, [
      {
        engineId: "alpha",
        name: "review",
        description: "Review pending changes",
        argumentHint: "[path]",
      },
      {
        engineId: "custom-alpha",
        name: "compact",
      },
    ]);

    const all = await harness.listEngineModels();
    assert.equal(all.models.length, 3);
    assert.deepEqual(all.commands, [
      {
        engineId: "alpha",
        name: "review",
        description: "Review pending changes",
        argumentHint: "[path]",
      },
      {
        engineId: "custom-alpha",
        name: "compact",
      },
      {
        engineId: "beta",
        name: "plan",
        description: "Draft a step-by-step plan",
      },
    ]);
  } finally {
    await harness.close();
  }
});

test("v2.1 engine.turn_start forwards action and resetSession, and emit forwards diff fields, compaction, and session_title", async () => {
  assert.equal(ENGINE_TURN_EVENT_KINDS.includes("compaction"), true);
  assert.equal(ENGINE_TURN_EVENT_KINDS.includes("session_title"), true);
  assert.equal(isValidEngineTurnEventKind("compaction"), true);
  assert.equal(isValidEngineTurnEventKind("session_title"), true);
  assert.equal(isValidEngineTurnEventKind("unknown_kind"), false);

  const receivedReqs = [];
  const plugin = definePlugin({
    id: "com.example.engine-v21-ux",
    version: "2.1.0",
    api: V2_1_RANGE,
    setup(ctx) {
      ctx.engine("ux-engine", {
        listModels: () => [{ engineId: "ux-engine", modelId: "ux-1" }],
        async runTurn(req, run) {
          receivedReqs.push(req);
          if (req.action === "compact") {
            await run.emit({
              kind: "compaction",
              text: "Compacted 16 messages into summary",
              usedTokens: 4200,
              windowTokens: 200_000,
            });
            return { stopReason: "done", text: "compacted" };
          }
          if (req.action === "title") {
            await run.emit({
              kind: "session_title",
              text: "Fix streaming diff rendering",
            });
            return { stopReason: "done", text: "Fix streaming diff rendering" };
          }
          await run.emit({
            kind: "tool_done",
            toolCallId: "tc-edit-1",
            toolName: "edit_file",
            toolOutput: "updated src/app.ts",
            diffPath: "src/app.ts",
            diffOld: "const count = 1;\n",
            diffNew: "const count = 2;\n",
          });
          await run.emit({
            kind: "tool_done",
            toolCallId: "tc-create-2",
            toolName: "write_file",
            toolOutput: "created src/new.ts",
            diffPath: "src/new.ts",
            diffOld: "",
            diffNew: "export const ready = true;\n",
          });
          await run.emit({
            kind: "session_title",
            text: "Update counter module",
          });
          return { stopReason: "done", text: "applied" };
        },
      });
    },
  });

  const harness = await createTestHarness(plugin, { sessionId: "sess-ux-1" });
  try {
    const mainTurn = await harness.runEngineTurn({
      turnId: "t-ux-1",
      engineId: "ux-engine",
      modelId: "ux-1",
      text: "update counter",
      resetSession: true,
      systemPromptAppend: "Keep diffs minimal.",
      briefing: "Previous work summary.",
      mcpServers: [{ name: "local", url: "http://127.0.0.1:4100/mcp" }],
    });
    assert.equal(mainTurn.result.stopReason, "done");
    assert.equal(receivedReqs[0].resetSession, true);
    assert.equal(receivedReqs[0].action, undefined);
    assert.equal(receivedReqs[0].systemPromptAppend, "Keep diffs minimal.");
    assert.equal(receivedReqs[0].briefing, "Previous work summary.");
    assert.deepEqual(receivedReqs[0].mcpServers, [{ name: "local", url: "http://127.0.0.1:4100/mcp" }]);
    assert.deepEqual(
      mainTurn.events.map((e) => e.kind),
      ["tool_done", "tool_done", "session_title"],
    );
    assert.equal(mainTurn.events[0].diffPath, "src/app.ts");
    assert.equal(mainTurn.events[0].diffOld, "const count = 1;\n");
    assert.equal(mainTurn.events[0].diffNew, "const count = 2;\n");
    assert.equal(mainTurn.events[1].diffPath, "src/new.ts");
    assert.equal(mainTurn.events[1].diffOld, "");
    assert.equal(mainTurn.events[1].diffNew, "export const ready = true;\n");
    assert.equal(mainTurn.events[2].text, "Update counter module");

    const compactTurn = await harness.runEngineTurn({
      turnId: "t-ux-2",
      engineId: "ux-engine",
      action: "compact",
      resetSession: false,
    });
    assert.equal(compactTurn.result.text, "compacted");
    assert.equal(receivedReqs[1].action, "compact");
    assert.equal(receivedReqs[1].resetSession, false);
    assert.equal(compactTurn.events.length, 1);
    assert.equal(compactTurn.events[0].kind, "compaction");
    assert.equal(compactTurn.events[0].text, "Compacted 16 messages into summary");
    assert.equal(compactTurn.events[0].usedTokens, 4200);
    assert.equal(compactTurn.events[0].windowTokens, 200_000);

    const titleTurn = await harness.runEngineTurn({
      turnId: "t-ux-3",
      engineId: "ux-engine",
      action: "title",
    });
    assert.equal(titleTurn.result.text, "Fix streaming diff rendering");
    assert.equal(receivedReqs[2].action, "title");
    assert.equal(titleTurn.events[0].kind, "session_title");
    assert.equal(titleTurn.events[0].text, "Fix streaming diff rendering");

    const emptyActionTurn = await harness.runEngineTurn({
      turnId: "t-ux-4",
      engineId: "ux-engine",
      action: "",
    });
    assert.equal(emptyActionTurn.result.stopReason, "done");
    assert.equal(receivedReqs[3].action, undefined);

    const beforeInvalidCount = receivedReqs.length;
    for (const badAction of ["invalid", "sync_state", "COMPACT"]) {
      await assert.rejects(
        () =>
          harness.runEngineTurn({
            turnId: `t-ux-bad-${badAction}`,
            engineId: "ux-engine",
            action: badAction,
          }),
        (err) => err instanceof PluginError && err.code === "invalid_argument",
      );
    }
    assert.equal(receivedReqs.length, beforeInvalidCount);

    const allEvents = harness.engineEvents();
    assert.equal(allEvents.filter((e) => e.kind === "compaction").length, 1);
    assert.equal(allEvents.filter((e) => e.kind === "session_title").length, 3);
  } finally {
    await harness.close();
  }

  // 非法类型校验：action 非字符串或 resetSession 非布尔必须返回 invalid_argument。
  const session = createRawSession(plugin);
  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:1",
    op: "hello",
    timeoutMs: 3_000,
    body: {
      pluginId: "com.example.engine-v21-ux",
      pluginVersion: "2.1.0",
      manifestSha256: TEST_SHA,
      api: { ...V2_1_RANGE },
      nonce: TEST_NONCE,
      concurrency: 2,
    },
  });
  await session.read();

  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:2",
    op: "engine.turn_start",
    timeoutMs: 5_000,
    body: {
      turnId: "t-bad-action",
      sessionId: "sess-ux-1",
      engineId: "ux-engine",
      action: 42,
    },
  });
  const badActionResp = await session.read();
  assert.equal(badActionResp.ok, false);
  assert.equal(badActionResp.error.code, "invalid_argument");

  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:3",
    op: "engine.turn_start",
    timeoutMs: 5_000,
    body: {
      turnId: "t-bad-reset",
      sessionId: "sess-ux-1",
      engineId: "ux-engine",
      resetSession: "yes",
    },
  });
  const badResetResp = await session.read();
  assert.equal(badResetResp.ok, false);
  assert.equal(badResetResp.error.code, "invalid_argument");

  await session.shutdown("h:4");
});

test("v2.1 run.askHuman and ctx.askHuman forward actionUrl and actionLabel end-to-end", async () => {
  const plugin = definePlugin({
    id: "com.example.ask-action",
    version: "2.1.0",
    api: V2_1_RANGE,
    setup(ctx) {
      ctx.engine("auth-engine", {
        listModels: () => [{ engineId: "auth-engine", modelId: "m1" }],
        async runTurn(_req, run) {
          const res = await run.askHuman({
            question: "Complete device sign-in in browser",
            options: ["Completed", "Cancel"],
            actionUrl: "https://example.com/device?code=ABCD",
            actionLabel: "Open Sign-in Page",
          });
          return { stopReason: "done", text: res.answer ?? "" };
        },
      });

      ctx.tool("confirm_link", async (_input, run) => {
        const res = await run.askHuman({
          question: "Verify release checklist",
          actionUrl: "https://example.com/releases/2.1",
          actionLabel: "View Checklist",
        });
        return { content: res.answer ?? "" };
      });

      ctx.onCommand("login", async () => {
        const res = await ctx.askHuman({
          question: "Authorize CLI session",
          actionUrl: "https://example.com/oauth/start",
          actionLabel: "Authorize",
        });
        return { handled: true, output: res.answer ?? "" };
      });
    },
  });

  // 1. TestHarness 端到端往返（EngineTurnRun.askHuman、ToolRunContext.askHuman、PluginContext.askHuman）
  const captured = [];
  const harness = await createTestHarness(plugin, {
    capabilities: ["human.request"],
    sessionId: "sess-ask-1",
    handlers: {
      askHuman: (req, _sig, meta) => {
        captured.push({ req, meta });
        return { answered: true, answer: `ok:${req.actionLabel ?? ""}` };
      },
    },
  });

  try {
    const turnOut = await harness.runEngineTurn({
      turnId: "turn-ask-1",
      engineId: "auth-engine",
      modelId: "m1",
      text: "sign in",
    });
    assert.equal(turnOut.result.text, "ok:Open Sign-in Page");

    const toolOut = await harness.callTool("confirm_link", {}, { callId: "call-ask-2" });
    assert.equal(toolOut.result.content, "ok:View Checklist");

    const cmdOut = await harness.execCommand({ command: "login", prefix: "/" });
    assert.equal(cmdOut.handled, true);
    assert.equal(cmdOut.output, "ok:Authorize");

    assert.equal(captured.length, 3);
    assert.deepEqual(captured[0], {
      req: {
        question: "Complete device sign-in in browser",
        options: ["Completed", "Cancel"],
        actionUrl: "https://example.com/device?code=ABCD",
        actionLabel: "Open Sign-in Page",
      },
      meta: { callId: "turn-ask-1", sessionId: "sess-ask-1" },
    });
    assert.deepEqual(captured[1], {
      req: {
        question: "Verify release checklist",
        actionUrl: "https://example.com/releases/2.1",
        actionLabel: "View Checklist",
      },
      meta: { callId: "call-ask-2", sessionId: "sess-ask-1" },
    });
    assert.deepEqual(captured[2], {
      req: {
        question: "Authorize CLI session",
        actionUrl: "https://example.com/oauth/start",
        actionLabel: "Authorize",
      },
      meta: { callId: undefined, sessionId: "sess-ask-1" },
    });

    assert.deepEqual(harness.humanRequests(), [
      captured[0].req,
      captured[1].req,
      captured[2].req,
    ]);
  } finally {
    await harness.close();
  }

  // 2. 原始线协议帧校验 ctx.askHuman 的 payload 与 30 分钟超时预算
  const session = createRawSession(plugin);
  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:1",
    op: "hello",
    timeoutMs: 3_000,
    body: {
      pluginId: "com.example.ask-action",
      pluginVersion: "2.1.0",
      manifestSha256: TEST_SHA,
      api: { ...V2_1_RANGE },
      nonce: TEST_NONCE,
      concurrency: 2,
    },
  });
  await session.read();

  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:2",
    op: "command.exec",
    timeoutMs: MAX_TIMEOUT_MS,
    body: { command: "login", prefix: "/", sessionId: "sess-raw-ask" },
  });
  const askFrame = await session.read();
  assert.equal(askFrame.kind, "request");
  assert.equal(askFrame.op, "capability.request");
  assert.equal(askFrame.body.capability, "human.request");
  assert.equal(askFrame.body.action, "ask");
  assert.equal(askFrame.body.sessionId, "sess-raw-ask");
  assert.deepEqual(askFrame.body.payload, {
    question: "Authorize CLI session",
    actionUrl: "https://example.com/oauth/start",
    actionLabel: "Authorize",
  });
  assert.ok(
    askFrame.timeoutMs > 600_000 && askFrame.timeoutMs <= 1_800_000,
    `expected 30m ctx.askHuman timeout, got ${askFrame.timeoutMs}`,
  );
  session.send({
    v: PROTOCOL_VERSION,
    kind: "response",
    id: askFrame.id,
    ok: true,
    body: { data: { answered: true, answer: "authorized" } },
  });
  const cmdResp = await session.read();
  assert.equal(cmdResp.id, "h:2");
  assert.equal(cmdResp.ok, true);
  assert.equal(cmdResp.body.output, "authorized");
  await session.shutdown("h:3");
});

test("v2.1 media.read throws invalid_result when chunk stream stalls before EOF", async () => {
  const plugin = definePlugin({
    id: "com.example.media-stall",
    version: "2.1.0",
    setup(ctx) {
      ctx.tool("read_stalled", {
        description: "read stalled chunked media",
        inputSchema: { type: "object", properties: {} },
        async run(_input, callCtx) {
          await callCtx.media.read("media://_session/stalled.png");
          return { content: "should-not-succeed" };
        },
      });
    },
  });

  const session = createRawSession(plugin);
  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:1",
    op: "hello",
    timeoutMs: 3_000,
    body: {
      pluginId: "com.example.media-stall",
      pluginVersion: "2.1.0",
      manifestSha256: TEST_SHA,
      api: { ...V2_1_RANGE },
      nonce: TEST_NONCE,
      concurrency: 2,
    },
  });
  await session.read();

  session.send({
    v: PROTOCOL_VERSION,
    kind: "request",
    id: "h:2",
    op: "tool.call",
    timeoutMs: 5_000,
    body: { callId: "c-stall", sessionId: "s-stall", tool: "read_stalled", input: {} },
  });

  const firstReq = await session.read();
  assert.equal(firstReq.op, "capability.request");
  assert.equal(firstReq.body.capability, "media.rw");
  session.send({
    v: PROTOCOL_VERSION,
    kind: "response",
    id: firstReq.id,
    ok: true,
    body: {
      data: {
        uri: "media://_session/stalled.png",
        mimeType: "image/png",
        dataBase64: Buffer.from("part1").toString("base64"),
        size: 100,
        eof: false,
        nextOffset: 5,
      },
    },
  });

  const secondReq = await session.read();
  assert.equal(secondReq.op, "capability.request");
  session.send({
    v: PROTOCOL_VERSION,
    kind: "response",
    id: secondReq.id,
    ok: true,
    body: {
      data: {
        uri: "media://_session/stalled.png",
        mimeType: "image/png",
        dataBase64: "",
        size: 100,
        eof: false,
        nextOffset: 5, // 停滞的 nextOffset：不得静默返回截断字节
      },
    },
  });

  const toolResp = await session.read();
  assert.equal(toolResp.id, "h:2");
  assert.equal(toolResp.ok, false);
  assert.equal(toolResp.error.code, "invalid_result");
  await session.shutdown("h:3");
});

function createRawFakePlugin(onRequest) {
  return {
    identity: {
      id: "com.example.raw-peer",
      version: "2.1.0",
      api: { ...V2_1_RANGE },
    },
    serve(input, output) {
      return new Promise((resolve) => {
        let buf = Buffer.alloc(0);
        const send = (env) => {
          output.write(encodeFrame(env));
        };
        const onEnd = () => resolve();
        input.on("data", (chunk) => {
          const incoming = typeof chunk === "string" ? Buffer.from(chunk, "utf8") : chunk;
          buf = buf.byteLength === 0 ? incoming : Buffer.concat([buf, incoming]);
          while (true) {
            const nl = buf.indexOf(0x0a);
            if (nl < 0) break;
            const line = buf.subarray(0, nl);
            buf = buf.subarray(nl + 1);
            const env = decodeFrame(line);
            if (env.kind !== "request") continue;
            if (env.op === "hello") {
              send({
                v: PROTOCOL_VERSION,
                kind: "response",
                id: env.id,
                ok: true,
                body: {
                  pluginId: env.body.pluginId,
                  pluginVersion: env.body.pluginVersion,
                  manifestSha256: env.body.manifestSha256,
                  selected: { major: 2, minor: 1 },
                  nonce: env.body.nonce,
                  concurrency: 4,
                  features: ["channels-v2"],
                },
              });
              continue;
            }
            if (env.op === "shutdown") {
              send({ v: PROTOCOL_VERSION, kind: "response", id: env.id, ok: true, body: {} });
              continue;
            }
            onRequest(env, send);
          }
        });
        input.on("end", onEnd);
        input.on("close", onEnd);
      });
    },
  };
}

test("v2.1 protocol alignment constants, action whitelist, and validateAskHumanAction edge cases", () => {
  assert.equal(MAX_ENGINE_DIFF_BYTES, 256 * 1024);
  assert.equal(MAX_ENGINE_DIFF_PATH_BYTES, 4096);
  assert.equal(MAX_ENGINE_SLASH_COMMANDS, 128);
  assert.equal(MAX_ASK_HUMAN_ACTION_URL_LEN, 2048);
  assert.equal(MAX_ASK_HUMAN_ACTION_LABEL_LEN, 80);
  assert.deepEqual(ENGINE_TURN_ACTIONS, ["compact", "title"]);

  assert.equal(isValidEngineTurnAction(""), true);
  assert.equal(isValidEngineTurnAction("compact"), true);
  assert.equal(isValidEngineTurnAction("title"), true);
  assert.equal(isValidEngineTurnAction("invalid"), false);
  assert.equal(isValidEngineTurnAction("COMPACT"), false);

  const exactUrl = `https://example.com/${"p".repeat(MAX_ASK_HUMAN_ACTION_URL_LEN - "https://example.com/".length)}`;
  const exactLabel = "验".repeat(MAX_ASK_HUMAN_ACTION_LABEL_LEN);
  assert.doesNotThrow(() => validateAskHumanAction(undefined, undefined));
  assert.doesNotThrow(() => validateAskHumanAction("", ""));
  assert.doesNotThrow(() => validateAskHumanAction(exactUrl, exactLabel));
  assert.doesNotThrow(() => validateAskHumanAction("https://example.com/@user?email=a@b.com", "Open Sign-in"));
  assert.doesNotThrow(() => validateAskHumanAction("https://[::1]:8443/auth", "Sign in"));

  const badUrls = [
    "http://example.com/auth",
    "HTTPS://example.com/auth",
    "javascript:alert(1)",
    "file:///etc/passwd",
    "https:///only-path",
    "https://:443/no-host",
    "https://user:pass@example.com/auth",
    "https://user@example.com/auth",
    "https://@example.com/auth",
    "https://:@example.com/auth",
    "https://example.com\\@evil.com",
    "https://example.com/a\nb",
    "https://example.com/a\x00b",
    "https://example.com/a b",
    "https://example.com/a\tb",
    `${exactUrl}x`,
    `https://example.com/${"中".repeat(680)}`,
  ];
  for (const url of badUrls) {
    assert.throws(
      () => validateAskHumanAction(url, "Open"),
      (err) => err instanceof PluginError && err.code === "invalid_argument",
      `expected actionUrl to be rejected: ${url.slice(0, 64)}`,
    );
  }

  const badLabels = [
    "验".repeat(MAX_ASK_HUMAN_ACTION_LABEL_LEN + 1),
    "a".repeat(MAX_ASK_HUMAN_ACTION_LABEL_LEN + 1),
    "   ",
    "bad\nlabel",
    "bad\tlabel",
    "bad\x00label",
  ];
  for (const label of badLabels) {
    assert.throws(
      () => validateAskHumanAction("https://example.com/ok", label),
      (err) => err instanceof PluginError && err.code === "invalid_argument",
      `expected actionLabel to be rejected: ${JSON.stringify(label.slice(0, 32))}`,
    );
  }
});

test("v2.1 engine.turn_event diff limits enforced in EngineTurnRun.emit and testing.ts fake host", async () => {
  const plugin = definePlugin({
    id: "com.example.diff-bounds",
    version: "2.1.0",
    api: V2_1_RANGE,
    setup(ctx) {
      ctx.engine("diff-engine", {
        listModels: () => [{ engineId: "diff-engine", modelId: "m1" }],
        async runTurn(req, run) {
          switch (req.text) {
            case "exact":
              await run.emit({
                kind: "tool_done",
                toolCallId: "tc-exact",
                toolName: "edit_file",
                diffPath: "a".repeat(MAX_ENGINE_DIFF_PATH_BYTES),
                diffOld: "o".repeat(MAX_ENGINE_DIFF_BYTES),
                diffNew: "n".repeat(MAX_ENGINE_DIFF_BYTES),
              });
              return { stopReason: "done", text: "exact-ok" };
            case "diffOld-over":
              await run.emit({
                kind: "tool_done",
                diffPath: "src/app.ts",
                diffOld: "o".repeat(MAX_ENGINE_DIFF_BYTES + 1),
              });
              return { stopReason: "done" };
            case "diffOld-utf8-over":
              await run.emit({
                kind: "tool_done",
                diffPath: "src/app.ts",
                diffOld: "中".repeat(Math.floor(MAX_ENGINE_DIFF_BYTES / 3) + 1),
              });
              return { stopReason: "done" };
            case "diffNew-over":
              await run.emit({
                kind: "tool_done",
                diffPath: "src/app.ts",
                diffNew: "n".repeat(MAX_ENGINE_DIFF_BYTES + 1),
              });
              return { stopReason: "done" };
            case "diffPath-over":
              await run.emit({
                kind: "tool_done",
                diffPath: "a".repeat(MAX_ENGINE_DIFF_PATH_BYTES + 1),
              });
              return { stopReason: "done" };
            case "diffPath-nul":
              await run.emit({
                kind: "tool_done",
                diffPath: "src/a\0.ts",
              });
              return { stopReason: "done" };
            default:
              return { stopReason: "done" };
          }
        },
      });
    },
  });

  const harness = await createTestHarness(plugin, { sessionId: "sess-diff" });
  try {
    const exactOut = await harness.runEngineTurn({
      engineId: "diff-engine",
      text: "exact",
    });
    assert.equal(exactOut.result.text, "exact-ok");
    assert.equal(exactOut.events.length, 1);
    assert.equal(exactOut.events[0].diffPath.length, MAX_ENGINE_DIFF_PATH_BYTES);
    assert.equal(exactOut.events[0].diffOld.length, MAX_ENGINE_DIFF_BYTES);
    assert.equal(exactOut.events[0].diffNew.length, MAX_ENGINE_DIFF_BYTES);

    for (const mode of [
      "diffOld-over",
      "diffOld-utf8-over",
      "diffNew-over",
      "diffPath-over",
      "diffPath-nul",
    ]) {
      await assert.rejects(
        () => harness.runEngineTurn({ engineId: "diff-engine", text: mode }),
        (err) => err instanceof PluginError && err.code === "invalid_argument",
        `expected emit failure for ${mode}`,
      );
    }
  } finally {
    await harness.close();
  }

  // testing.ts 假宿主拦截原始帧绕过：超限 diffOld/diffNew/diffPath 与 NUL 均被丢弃，仅合法事件入列。
  const rawPeer = createRawFakePlugin((env, send) => {
    if (env.op === "engine.turn_start") {
      const turnId = env.body.turnId;
      const sessionId = env.body.sessionId;
      send({
        v: PROTOCOL_VERSION,
        kind: "notify",
        op: "engine.turn_event",
        body: { turnId, sessionId, kind: "tool_done", diffOld: "o".repeat(MAX_ENGINE_DIFF_BYTES + 1) },
      });
      send({
        v: PROTOCOL_VERSION,
        kind: "notify",
        op: "engine.turn_event",
        body: { turnId, sessionId, kind: "tool_done", diffNew: "n".repeat(MAX_ENGINE_DIFF_BYTES + 1) },
      });
      send({
        v: PROTOCOL_VERSION,
        kind: "notify",
        op: "engine.turn_event",
        body: { turnId, sessionId, kind: "tool_done", diffPath: "a".repeat(MAX_ENGINE_DIFF_PATH_BYTES + 1) },
      });
      send({
        v: PROTOCOL_VERSION,
        kind: "notify",
        op: "engine.turn_event",
        body: { turnId, sessionId, kind: "tool_done", diffPath: "bad\0path" },
      });
      send({
        v: PROTOCOL_VERSION,
        kind: "notify",
        op: "engine.turn_event",
        body: { turnId, sessionId, kind: "text", text: "valid-event" },
      });
      send({
        v: PROTOCOL_VERSION,
        kind: "response",
        id: env.id,
        ok: true,
        body: { stopReason: "done", text: "ok" },
      });
    }
  });

  const rawHarness = await createTestHarness(rawPeer, { sessionId: "sess-raw-diff" });
  try {
    const out = await rawHarness.runEngineTurn({ engineId: "raw", text: "go" });
    assert.equal(out.result.stopReason, "done");
    assert.equal(out.events.length, 1);
    assert.equal(out.events[0].kind, "text");
    assert.equal(out.events[0].text, "valid-event");
    assert.equal(rawHarness.engineEvents().length, 1);
  } finally {
    await rawHarness.close();
  }
});

test("v2.1 askHuman rejects invalid actionUrl and actionLabel in both server.ts and testing.ts fake host", async () => {
  const exactUrl = `https://example.com/${"p".repeat(MAX_ASK_HUMAN_ACTION_URL_LEN - "https://example.com/".length)}`;
  const exactLabel = "验".repeat(MAX_ASK_HUMAN_ACTION_LABEL_LEN);

  const plugin = definePlugin({
    id: "com.example.ask-guard",
    version: "2.1.0",
    api: V2_1_RANGE,
    setup(ctx) {
      ctx.engine("guard-engine", {
        listModels: () => [{ engineId: "guard-engine", modelId: "m1" }],
        async runTurn(req, run) {
          const payload = JSON.parse(req.text);
          const res = await run.askHuman({
            question: "Please confirm",
            actionUrl: payload.actionUrl,
            actionLabel: payload.actionLabel,
          });
          return { stopReason: "done", text: res.answer ?? "" };
        },
      });

      // 通过底层 ctx.capability 直接发送原始 human.request 帧，验证 testing.ts 假宿主独立拦截能力。
      ctx.tool("raw_human_cap", async (input) => {
        const res = await ctx.capability("human.request", "ask", {
          question: "Raw wire ask",
          ...(input.actionUrl !== undefined ? { actionUrl: input.actionUrl } : {}),
          ...(input.actionLabel !== undefined ? { actionLabel: input.actionLabel } : {}),
        });
        return { output: res.data };
      });
    },
  });

  let hostCalls = 0;
  const harness = await createTestHarness(plugin, {
    capabilities: ["human.request"],
    sessionId: "sess-ask-guard",
    handlers: {
      askHuman: () => {
        hostCalls++;
        return { answered: true, answer: "confirmed" };
      },
    },
  });

  try {
    const okOut = await harness.runEngineTurn({
      engineId: "guard-engine",
      text: JSON.stringify({ actionUrl: exactUrl, actionLabel: exactLabel }),
    });
    assert.equal(okOut.result.text, "confirmed");
    assert.equal(hostCalls, 1);
    assert.equal(harness.humanRequests().length, 1);

    const invalidCases = [
      { actionUrl: "http://example.com/auth" },
      { actionUrl: "javascript:alert(1)" },
      { actionUrl: "https://user:pass@example.com/auth" },
      { actionUrl: "https://@example.com/auth" },
      { actionUrl: `${exactUrl}x` },
      { actionUrl: "https://example.com/a\nb" },
      { actionUrl: "https://example.com/a b" },
      { actionLabel: "验".repeat(MAX_ASK_HUMAN_ACTION_LABEL_LEN + 1) },
      { actionLabel: "   " },
      { actionLabel: "bad\nlabel" },
    ];

    for (const bad of invalidCases) {
      await assert.rejects(
        () => harness.runEngineTurn({ engineId: "guard-engine", text: JSON.stringify(bad) }),
        (err) => err instanceof PluginError && err.code === "invalid_argument",
        `run.askHuman should reject ${JSON.stringify(bad)}`,
      );
      await assert.rejects(
        () => harness.callTool("raw_human_cap", bad),
        (err) => err instanceof PluginError && err.code === "invalid_argument",
        `testing.ts fake host should reject raw wire human.request ${JSON.stringify(bad)}`,
      );
    }
    // 非法请求不得进入假宿主处理函数或记录列表。
    assert.equal(hostCalls, 1);
    assert.equal(harness.humanRequests().length, 1);
  } finally {
    await harness.close();
  }
});

test("v2.1 engine.models commands 128 cap and strict validation in server.ts and testing.ts fake host", async () => {
  // 1. server.ts 安全规范化：过滤非法 name、裁剪超长 description/argumentHint，单引擎与多引擎汇总均不超过 128 条。
  const plugin = definePlugin({
    id: "com.example.cmd-limits",
    version: "2.1.0",
    api: V2_1_RANGE,
    setup(ctx) {
      ctx.engine("eng-a", {
        listModels: () => {
          const commands = [
            { name: "has space", description: "invalid name with space" },
            { name: "bad\tcmd", description: "invalid name with tab" },
            { name: "a".repeat(65), description: "invalid name > 64 chars" },
            { name: "   ", description: "blank" },
            {
              engineId: "BadEngineId",
              name: "sanitized",
              description: `${"d".repeat(255)}x\nmore-overflow`,
              argumentHint: "h".repeat(150),
            },
          ];
          for (let i = 0; i < 135; i++) {
            commands.push({ name: `cmd-a-${i}`, description: `desc ${i}` });
          }
          return {
            models: [{ engineId: "eng-a", modelId: "m-a" }],
            commands,
          };
        },
        runTurn: async () => ({ stopReason: "done" }),
      });

      ctx.engine("eng-b", {
        listModels: () => {
          const commands = [];
          for (let i = 0; i < 80; i++) {
            commands.push({ name: `cmd-b-${i}` });
          }
          return {
            models: [{ engineId: "eng-b", modelId: "m-b" }],
            commands,
          };
        },
        runTurn: async () => ({ stopReason: "done" }),
      });
    },
  });

  const harness = await createTestHarness(plugin);
  try {
    const aRes = await harness.listEngineModels({ engineId: "eng-a" });
    assert.equal(aRes.commands.length, MAX_ENGINE_SLASH_COMMANDS);
    assert.equal(aRes.commands[0].name, "sanitized");
    assert.equal(aRes.commands[0].engineId, "eng-a");
    assert.equal(aRes.commands[0].description.length, 256);
    assert.equal(aRes.commands[0].argumentHint.length, 128);
    assert.equal(aRes.commands[1].name, "cmd-a-0");
    assert.equal(aRes.commands[127].name, "cmd-a-126");

    const allRes = await harness.listEngineModels();
    assert.equal(allRes.commands.length, MAX_ENGINE_SLASH_COMMANDS);
  } finally {
    await harness.close();
  }

  // 2. testing.ts 假宿主严格校验原始 engine.models 响应（对齐 Go DecodeEngineModelsResponse）。
  let nextRespBody = { models: [], commands: [] };
  const rawPeer = createRawFakePlugin((env, send) => {
    if (env.op === "engine.models") {
      send({
        v: PROTOCOL_VERSION,
        kind: "response",
        id: env.id,
        ok: true,
        body: nextRespBody,
      });
    }
  });

  const rawHarness = await createTestHarness(rawPeer);
  try {
    const exact128 = Array.from({ length: MAX_ENGINE_SLASH_COMMANDS }, (_, i) => ({ name: `c-${i}` }));
    nextRespBody = { models: [], commands: exact128 };
    const okRes = await rawHarness.listEngineModels();
    assert.equal(okRes.commands.length, MAX_ENGINE_SLASH_COMMANDS);

    const invalidResponses = [
      { models: [], commands: [...exact128, { name: "overflow-129" }] },
      { models: [], commands: [{ name: "" }] },
      { models: [], commands: [{ name: "has space" }] },
      { models: [], commands: [{ name: "bad\ncmd" }] },
      { models: [], commands: [{ name: "a".repeat(65) }] },
      { models: [], commands: [{ engineId: "BadEngine", name: "ok" }] },
      { models: [], commands: [{ name: "ok", description: "d".repeat(257) }] },
      { models: [], commands: [{ name: "ok", argumentHint: "h".repeat(129) }] },
      { models: [], commands: [{ name: "ok", extra: true }] },
    ];
    for (const badBody of invalidResponses) {
      nextRespBody = badBody;
      await assert.rejects(
        () => rawHarness.listEngineModels(),
        (err) => err instanceof PluginError && err.code === "invalid_result",
      );
    }
  } finally {
    await rawHarness.close();
  }
});

test("protocol accepts page_sidebar native slot kind", () => {
  assert.ok(UI_SLOT_KINDS.includes("page_sidebar"));
  assert.equal(isValidUISlotKind("page_sidebar"), true);
});

test("ui.mount_seq feature advertisement and stale mount/unmount guard across request and notify paths", async () => {
  assert.equal(FEATURE_UI_MOUNT_SEQ, "ui.mount_seq");
  assert.equal(isValidMountSeq(1), true);
  assert.equal(isValidMountSeq(Number.MAX_SAFE_INTEGER), true);
  assert.equal(isValidMountSeq(0), false);
  assert.equal(isValidMountSeq(-1), false);
  assert.equal(isValidMountSeq(1.5), false);
  assert.equal(isValidMountSeq(Number.MAX_SAFE_INTEGER + 1), false);

  // 32 项自定义特性不得超出 hello 32 项上限。
  const full32Plugin = definePlugin({
    id: "com.example.uiseq.cap",
    version: "1.0.0",
    features: Array.from({ length: 32 }, (_, i) => `feat-${i}`),
    setup() {},
  });
  const capHarness = await createTestHarness(full32Plugin);
  try {
    assert.equal(capHarness.hello.features?.length, 32);
  } finally {
    await capHarness.close();
  }

  const activeSlots = new Map();
  const mountedEvents = [];
  const unmountedEvents = [];
  let notifyMountB = createDeferred();
  let notifyUnmountDone = createDeferred();

  const plugin = definePlugin({
    id: "com.example.uiseq.guard",
    version: "1.0.0",
    setup(ctx) {
      ctx.onUIMount((req) => {
        activeSlots.set(req.surfaceId, req.slotId);
        mountedEvents.push({ surfaceId: req.surfaceId, slotId: req.slotId, mountSeq: req.mountSeq });
        if (req.surfaceId === "surf-ntf" && req.mountSeq === 11) {
          notifyMountB.resolve();
        }
      });
      ctx.onUIUnmount((body) => {
        activeSlots.delete(body.surfaceId);
        unmountedEvents.push({ surfaceId: body.surfaceId, reason: body.reason, mountSeq: body.mountSeq });
        if (body.surfaceId === "surf-ntf") {
          notifyUnmountDone.resolve();
        }
      });
      ctx.onUIRPC("ping", (_args, req) => {
        const slot = activeSlots.get(req.surfaceId);
        if (!slot) {
          throw new PluginError("not_found", "surface not mounted");
        }
        return { slot, surfaceId: req.surfaceId };
      });
    },
  });

  const harness = await createTestHarness(plugin);
  try {
    assert.ok(harness.hello.features?.includes(FEATURE_UI_MOUNT_SEQ));

    // 1. 请求入口：mount A(1) -> mount B(2) -> 延迟 unmount A(1) -> 延迟 mount A(1) -> B 仍正常收发 ui.rpc。
    await harness.mountUI({ surfaceId: "surf-req", slotId: "slot-A", kind: "panel", mountSeq: 1 });
    await harness.mountUI({ surfaceId: "surf-req", slotId: "slot-B", kind: "panel", mountSeq: 2 });
    await harness.unmountUI({ surfaceId: "surf-req", reason: "replaced", mountSeq: 1 });
    await harness.mountUI({ surfaceId: "surf-req", slotId: "slot-A", kind: "panel", mountSeq: 1 });

    assert.deepEqual(
      (await harness.callUIRPC({ surfaceId: "surf-req", method: "ping" })).result,
      { slot: "slot-B", surfaceId: "surf-req" },
    );
    assert.equal(unmountedEvents.length, 0);

    // 非法 mountSeq 必须拒绝。
    for (const badSeq of [0, -1, 1.5, Number.MAX_SAFE_INTEGER + 1]) {
      await assert.rejects(
        () => harness.unmountUI({ surfaceId: "surf-req", mountSeq: badSeq }),
        (err) => err instanceof PluginError && err.code === "invalid_argument",
      );
    }

    // 匹配序号卸载 B(2) 成功清理。
    await harness.unmountUI({ surfaceId: "surf-req", reason: "closed", mountSeq: 2 });
    assert.equal(unmountedEvents.length, 1);
    assert.deepEqual(unmountedEvents[0], { surfaceId: "surf-req", reason: "closed", mountSeq: 2 });

    // 2. 通知入口：mount A(10) -> mount B(11) -> 延迟 unmount A(10) -> 延迟 mount A(10) -> B 仍正常收发 ui.rpc。
    harness.emitUIMount({ surfaceId: "surf-ntf", slotId: "slot-A", kind: "panel", mountSeq: 10 });
    harness.emitUIMount({ surfaceId: "surf-ntf", slotId: "slot-B", kind: "panel", mountSeq: 11 });
    await notifyMountB.promise;
    harness.emitUIUnmount({ surfaceId: "surf-ntf", reason: "replaced", mountSeq: 10 });
    harness.emitUIMount({ surfaceId: "surf-ntf", slotId: "slot-A", kind: "panel", mountSeq: 10 });
    await harness.ping();

    assert.deepEqual(
      (await harness.callUIRPC({ surfaceId: "surf-ntf", method: "ping" })).result,
      { slot: "slot-B", surfaceId: "surf-ntf" },
    );
    assert.equal(unmountedEvents.length, 1);

    // 通知入口匹配序号卸载 B(11) 成功卸载。
    harness.emitUIUnmount({ surfaceId: "surf-ntf", reason: "closed", mountSeq: 11 });
    await notifyUnmountDone.promise;
    assert.equal(unmountedEvents.length, 2);
    assert.deepEqual(unmountedEvents[1], { surfaceId: "surf-ntf", reason: "closed", mountSeq: 11 });
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "surf-ntf", method: "ping" }),
      (err) => err instanceof PluginError && err.code === "not_found",
    );

    // 无序号兼容卸载直接生效。
    notifyUnmountDone = createDeferred();
    await harness.mountUI({ surfaceId: "surf-ntf", slotId: "slot-C", kind: "panel", mountSeq: 12 });
    harness.emitUIUnmount({ surfaceId: "surf-ntf", reason: "legacy_close" });
    await notifyUnmountDone.promise;
    assert.equal(unmountedEvents.length, 3);
    assert.equal(unmountedEvents[2].mountSeq, undefined);
  } finally {
    await harness.close();
  }
});

test("ui.mount_seq retains monotonic unmountedSeq high-water mark across explicit and legacy unmounts", async () => {
  const activeSlots = new Map();
  const mounted = [];
  const unmounted = [];

  const plugin = definePlugin({
    id: "com.example.uiseq.hwm",
    version: "1.0.0",
    setup(ctx) {
      ctx.onUIMount((req) => {
        activeSlots.set(req.surfaceId, req.slotId);
        mounted.push({ surfaceId: req.surfaceId, slotId: req.slotId, mountSeq: req.mountSeq });
      });
      ctx.onUIUnmount((body) => {
        activeSlots.delete(body.surfaceId);
        unmounted.push({ surfaceId: body.surfaceId, reason: body.reason, mountSeq: body.mountSeq });
      });
      ctx.onUIRPC("ping", (_args, req) => {
        const slot = activeSlots.get(req.surfaceId);
        if (!slot) {
          throw new PluginError("not_found", "surface not mounted");
        }
        return { slot };
      });
    },
  });

  const harness = await createTestHarness(plugin);
  try {
    // 1. 先到 unmount(1) 再到延迟 mount(1)：不得复活已卸载表面。
    await harness.unmountUI({ surfaceId: "surf-early", reason: "closed", mountSeq: 1 });
    await harness.mountUI({ surfaceId: "surf-early", slotId: "slot-A", kind: "panel", mountSeq: 1 });
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "surf-early", method: "ping" }),
      (err) => err instanceof PluginError && err.code === "not_found",
    );

    // 2. mount(1) -> mount(2) -> unmount(2) -> stale mount(1) / stale unmount(1) 均被忽略，后续 mount(3) 正常生效。
    await harness.mountUI({ surfaceId: "surf-seq", slotId: "slot-A", kind: "panel", mountSeq: 1 });
    await harness.mountUI({ surfaceId: "surf-seq", slotId: "slot-B", kind: "panel", mountSeq: 2 });
    await harness.unmountUI({ surfaceId: "surf-seq", reason: "closed", mountSeq: 2 });
    await harness.mountUI({ surfaceId: "surf-seq", slotId: "slot-A", kind: "panel", mountSeq: 1 });
    await harness.unmountUI({ surfaceId: "surf-seq", reason: "replaced", mountSeq: 1 });
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "surf-seq", method: "ping" }),
      (err) => err instanceof PluginError && err.code === "not_found",
    );
    await harness.mountUI({ surfaceId: "surf-seq", slotId: "slot-C", kind: "panel", mountSeq: 3 });
    assert.deepEqual(
      (await harness.callUIRPC({ surfaceId: "surf-seq", method: "ping" })).result,
      { slot: "slot-C" },
    );

    // 3. mount(10) -> 无序号 unmount -> stale mount(10) 仍被高水位拦截；无序号重挂后迟到 unmount(10) 也被拦截。
    await harness.mountUI({ surfaceId: "surf-legacy", slotId: "slot-10", kind: "panel", mountSeq: 10 });
    await harness.unmountUI({ surfaceId: "surf-legacy", reason: "legacy_close" });
    await harness.mountUI({ surfaceId: "surf-legacy", slotId: "slot-10", kind: "panel", mountSeq: 10 });
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "surf-legacy", method: "ping" }),
      (err) => err instanceof PluginError && err.code === "not_found",
    );
    await harness.mountUI({ surfaceId: "surf-legacy", slotId: "slot-unseq", kind: "panel" });
    await harness.unmountUI({ surfaceId: "surf-legacy", reason: "stale", mountSeq: 10 });
    assert.deepEqual(
      (await harness.callUIRPC({ surfaceId: "surf-legacy", method: "ping" })).result,
      { slot: "slot-unseq" },
    );

    assert.equal(mounted.length, 5);
    assert.equal(unmounted.length, 3);
  } finally {
    await harness.close();
  }
});

test("ui.mount and ui.unmount serialize FIFO per surfaceId without blocking other surfaces or read loop", async () => {
  const activeSlots = new Map();
  const trace = [];
  const unmount1Started = createDeferred();
  const releaseUnmount1 = createDeferred();
  const unmountCStarted = createDeferred();
  const releaseUnmountC = createDeferred();
  let mount2Started = false;
  let cancel2Started = false;
  let cancel3Started = false;

  const plugin = definePlugin({
    id: "com.example.uiseq.fifo",
    version: "1.0.0",
    setup(ctx) {
      ctx.onUIMount(async (req) => {
        if (req.surfaceId === "surf-race" && req.mountSeq === 2) {
          mount2Started = true;
        }
        if (req.surfaceId === "surf-cancel" && req.mountSeq === 2) {
          cancel2Started = true;
        }
        if (req.surfaceId === "surf-cancel" && req.mountSeq === 3) {
          cancel3Started = true;
        }
        if (req.surfaceId === "surf-race") {
          trace.push(`mount:${req.mountSeq}:start`);
        }
        activeSlots.set(req.surfaceId, req.slotId);
        if (req.surfaceId === "surf-race") {
          trace.push(`mount:${req.mountSeq}:end`);
        }
      });
      ctx.onUIUnmount(async (body) => {
        if (body.surfaceId === "surf-race" && body.mountSeq === 1) {
          trace.push("unmount:1:start");
          unmount1Started.resolve();
          await releaseUnmount1.promise;
          activeSlots.delete(body.surfaceId);
          trace.push("unmount:1:end");
          return;
        }
        if (body.surfaceId === "surf-cancel" && body.mountSeq === 1) {
          unmountCStarted.resolve();
          await releaseUnmountC.promise;
        }
        activeSlots.delete(body.surfaceId);
      });
      ctx.onUIRPC("ping", (_args, req) => {
        const slot = activeSlots.get(req.surfaceId);
        if (!slot) {
          throw new PluginError("not_found", "surface not mounted");
        }
        return { slot };
      });
    },
  });

  const session = createRawSession(plugin);
  try {
    await session.handshake("com.example.uiseq.fifo", "1.0.0", 4);

    // 1. 挂载 A(1) 后无人工同步屏障连续发 notify unmount(1) 紧接 request mount(2)。
    session.send({
      v: 2,
      kind: "request",
      id: "h:2",
      op: "ui.mount",
      timeoutMs: 1_000,
      body: { surfaceId: "surf-race", slotId: "slot-A", kind: "panel", mountSeq: 1 },
    });
    assert.equal((await session.read()).ok, true);

    session.send({
      v: 2,
      kind: "notify",
      op: "ui.unmount",
      body: { surfaceId: "surf-race", reason: "replaced", mountSeq: 1 },
    });
    session.send({
      v: 2,
      kind: "request",
      id: "h:3",
      op: "ui.mount",
      timeoutMs: 2_000,
      body: { surfaceId: "surf-race", slotId: "slot-B", kind: "panel", mountSeq: 2 },
    });

    await unmount1Started.promise;

    // 慢 unmount(1) 暂停期间：跨 surfaceId 挂载与 ping 并行完成，同 surfaceId 的 mount(2) 不得抢跑。
    session.send({
      v: 2,
      kind: "request",
      id: "h:4",
      op: "ui.mount",
      timeoutMs: 1_000,
      body: { surfaceId: "surf-other", slotId: "slot-other", kind: "panel", mountSeq: 1 },
    });
    const otherResp = await session.read();
    assert.equal(otherResp.id, "h:4");
    assert.equal(otherResp.ok, true);

    session.send({
      v: 2,
      kind: "request",
      id: "h:5",
      op: "ping",
      timeoutMs: 1_000,
      body: {},
    });
    const pingResp = await session.read();
    assert.equal(pingResp.id, "h:5");
    assert.equal(pingResp.ok, true);
    assert.equal(mount2Started, false);

    releaseUnmount1.resolve();
    const mount2Resp = await session.read();
    assert.equal(mount2Resp.id, "h:3");
    assert.equal(mount2Resp.ok, true);

    assert.deepEqual(trace, [
      "mount:1:start",
      "mount:1:end",
      "unmount:1:start",
      "unmount:1:end",
      "mount:2:start",
      "mount:2:end",
    ]);

    session.send({
      v: 2,
      kind: "request",
      id: "h:6",
      op: "ui.rpc",
      timeoutMs: 1_000,
      body: { surfaceId: "surf-race", method: "ping" },
    });
    const rpcResp = await session.read();
    assert.equal(rpcResp.id, "h:6");
    assert.equal(rpcResp.ok, true);
    assert.deepEqual(rpcResp.body.result, { slot: "slot-B" });

    // 2. 排队期间被取消的请求提前返回 cancelled、跳过 handler，且后继仍等待前驱完成后再执行。
    session.send({
      v: 2,
      kind: "notify",
      op: "ui.unmount",
      body: { surfaceId: "surf-cancel", reason: "replaced", mountSeq: 1 },
    });
    session.send({
      v: 2,
      kind: "request",
      id: "h:7",
      op: "ui.mount",
      timeoutMs: 2_000,
      body: { surfaceId: "surf-cancel", slotId: "slot-cancelled", kind: "panel", mountSeq: 2 },
    });
    session.send({
      v: 2,
      kind: "request",
      id: "h:8",
      op: "ui.mount",
      timeoutMs: 2_000,
      body: { surfaceId: "surf-cancel", slotId: "slot-after", kind: "panel", mountSeq: 3 },
    });
    await unmountCStarted.promise;

    session.send({
      v: 2,
      kind: "notify",
      op: "cancel",
      body: { requestId: "h:7" },
    });
    const cancelResp = await session.read();
    assert.equal(cancelResp.id, "h:7");
    assert.equal(cancelResp.ok, false);
    assert.equal(cancelResp.error.code, "cancelled");
    assert.equal(cancel2Started, false);
    assert.equal(cancel3Started, false);

    releaseUnmountC.resolve();
    const afterResp = await session.read();
    assert.equal(afterResp.id, "h:8");
    assert.equal(afterResp.ok, true);

    session.send({
      v: 2,
      kind: "request",
      id: "h:9",
      op: "ui.rpc",
      timeoutMs: 1_000,
      body: { surfaceId: "surf-cancel", method: "ping" },
    });
    const afterRpc = await session.read();
    assert.equal(afterRpc.id, "h:9");
    assert.equal(afterRpc.ok, true);
    assert.deepEqual(afterRpc.body.result, { slot: "slot-after" });

    await session.shutdown("h:10");
  } finally {
    releaseUnmount1.resolve();
    releaseUnmountC.resolve();
  }
});

test("session_mark declarative document and paginated usage.scan wire contracts", async () => {
  const seenUsageReqs = [];
  const plugin = definePlugin({
    id: "com.example.p4s1",
    version: "2.1.0",
    setup(ctx) {
      ctx.tool("publish_mark_and_scan", async (_input, run) => {
        await ctx.publishUI({
          surfaceId: "session:sess-1:row",
          slotId: "session_mark",
          revision: 1,
          document: {
            schemaVersion: 2,
            slot: "session_mark",
            id: "row:sess-1",
            sessionMark: {
              tone: "warning",
              pillText: "01:43",
              pillTooltip: "Awaiting approval",
              pillMono: true,
              trailingIcon: "circle-help",
              trailingTooltip: "Approval required",
              hideLeadingStatus: true,
              hideUpdatedAt: true,
              hideDefaultBadges: false,
              refreshAfterMs: 1000,
            },
          },
        });
        const page1 = await run.model.scanUsage({
          sessionId: "sess-1",
          limit: 1,
          cursor: "0",
        });
        const page2 = await run.model.scanUsage({
          sessionId: "sess-1",
          limit: 1,
          cursor: page1.nextCursor,
        });
        return { output: { page1, page2 } };
      });
    },
  });

  const harness = await createTestHarness(plugin, {
    allowAllCapabilities: true,
    handlers: {
      usageScan(req) {
        seenUsageReqs.push(req);
        if (req.cursor === "0") {
          return {
            inputTokens: 120,
            outputTokens: 80,
            requests: 2,
            totalCost: 0.42,
            entries: 2,
            records: [
              {
                id: 11,
                sessionId: "sess-1",
                createdAtMs: 1700000000123,
                provider: "openai",
                model: "gpt-5",
                inputTokens: 120,
                outputTokens: 80,
                costUsd: 0.42,
                priced: true,
                parts: { system: 10, user: 30, outputReply: 80 },
              },
            ],
            nextCursor: "11",
          };
        }
        return {
          inputTokens: 120,
          outputTokens: 80,
          requests: 2,
          totalCost: 0.42,
          entries: 2,
          records: [
            {
              id: 10,
              sessionId: "sess-1",
              createdAtMs: 1699999999000,
              inputTokens: 10,
              outputTokens: 5,
              priced: false,
              missCause: "prefix_changed",
            },
          ],
        };
      },
    },
  });

  try {
    const { result } = await harness.callTool("publish_mark_and_scan", {});
    const published = harness.publishedUIs();
    assert.equal(published.length, 1);
    assert.equal(published[0].document?.id, "row:sess-1");
    assert.equal(published[0].document?.sessionMark?.tone, "warning");
    assert.equal(published[0].document?.sessionMark?.trailingIcon, "circle-help");
    assert.equal(published[0].document?.sessionMark?.refreshAfterMs, 1000);

    assert.equal(seenUsageReqs.length, 2);
    assert.deepEqual(seenUsageReqs[0], { sessionId: "sess-1", limit: 1, cursor: "0" });
    assert.deepEqual(seenUsageReqs[1], { sessionId: "sess-1", limit: 1, cursor: "11" });

    const out = result.output;
    assert.equal(out.page1.entries, 2);
    assert.equal(out.page1.nextCursor, "11");
    assert.equal(out.page1.records[0].parts.outputReply, 80);
    assert.equal(out.page2.records[0].priced, false);
    assert.equal(out.page2.records[0].missCause, "prefix_changed");
  } finally {
    await harness.close();
  }
});

test("UI slot presentation, I21 external entry rejection, StartPaneItem validation and enums", () => {
  assert.deepEqual([...UI_SLOT_PRESENTATIONS], ["html"]);
  assert.equal(isValidUISlotPresentation("html"), true);
  assert.equal(isValidUISlotPresentation("host_native"), false);
  assert.equal(isValidUISlotPresentation("webview"), false);

  assert.ok(UI_SLOT_KINDS.includes("start_pane_item"));
  assert.equal(isValidUISlotKind("start_pane_item"), true);
  assert.ok(UI_SLOT_KINDS.includes("general_settings"));
  assert.equal(isValidUISlotKind("general_settings"), true);
  assert.ok(CAPABILITIES.includes("sessions.peer"));
  assert.equal(isValidCapability("sessions.peer"), true);

  assert.equal(isMountableViewSlot("tool_card"), true);
  assert.equal(isMountableViewSlot("page"), true);
  assert.equal(isMountableViewSlot("start_pane_item"), false);
  assert.equal(isMountableViewSlot("composer_item"), false);

  // 合法 slot presentation 组合。
  validateUISlotPresentation({
    kind: "panel",
    id: "html-panel",
    presentation: "html",
    entry: "ui/panel.html",
  });
  validateUISlotPresentation({
    kind: "page",
    id: "html-page",
    entry: "ui/page.html",
  });
  validateUISlotPresentation({
    kind: "start_pane_item",
    id: "start-item",
  });
  validateUISlotPresentation({
    kind: "native_settings",
    id: "prefs",
  });

  // 非法 slot presentation、废弃 host_native/nativeView 与外置空入口第一层槽位全部抛 invalid_manifest。
  for (const badSlot of [
    { kind: "tool_card", id: "s1", presentation: "host_native" },
    { kind: "tool_card", id: "s1", presentation: "host_native", nativeView: "summary_card" },
    { kind: "panel", id: "s1", presentation: "host_native", nativeView: "diff", entry: "ui/p.html" },
    { kind: "panel", id: "s1", nativeView: "diff", entry: "ui/p.html" },
    { kind: "panel", id: "s1", presentation: "html", nativeView: "diff", entry: "ui/p.html" },
    { kind: "panel", id: "s1", presentation: "html" },
    { kind: "page", id: "s1" },
    { kind: "panel", id: "s1" },
    { kind: "settings", id: "s1" },
    { kind: "tool_card", id: "s1" },
    { kind: "request_card", id: "s1" },
    { kind: "start_pane_item", id: "s1", presentation: "html" },
    { kind: "start_pane_item", id: "s1", entry: "ui/p.html" },
  ]) {
    assert.throws(
      () => validateUISlotPresentation(badSlot),
      (err) => err instanceof PluginError && err.code === "invalid_manifest",
    );
  }

  // StartPaneItem 与安全相对路径正反例。
  assert.equal(isSafeRelativePath("review/intent.md"), true);
  for (const badPath of [
    "",
    "../secret.md",
    "a/../b.md",
    "./a.md",
    "/etc/passwd",
    "a/",
    "a//b",
    "a\\b.md",
    "file://a.md",
    "a".repeat(MAX_START_PANE_PATH_LEN + 1),
  ]) {
    assert.equal(isSafeRelativePath(badPath), false, `expected unsafe path rejected: ${badPath}`);
  }

  validateStartPaneItem({
    id: "review-intent",
    kind: "review",
    title: "审阅简报",
    subtitle: "review/intent.md",
    badge: "待审阅",
    icon: "file-text",
    tone: "info",
    targetSlotId: "review-card",
    targetPath: "review/intent.md",
    sessionId: "sess-1",
    actionId: "open-intent",
    order: 10,
    updatedAt: 1700000100,
  });

  for (const badItem of [
    { id: "BadID", kind: "review", title: "x" },
    { id: "ok", kind: "bad kind", title: "x" },
    { id: "ok", kind: "review", title: "" },
    { id: "ok", kind: "review", title: "x", tone: "amber" },
    { id: "ok", kind: "review", title: "x", targetPath: "../escape.md" },
    { id: "ok", kind: "review", title: "x", sessionId: "bad session" },
    { id: "ok", kind: "review", title: "x", order: 10001 },
    { id: "ok", kind: "review", title: "x", updatedAt: -1 },
  ]) {
    assert.throws(
      () => validateStartPaneItem(badItem),
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
  }
});

test("PeerSessionsClient, extended SessionSummary and publishStartPaneItem end-to-end", async () => {
  const seenActions = [];
  const plugin = definePlugin({
    id: "com.example.p7s1",
    version: "1.0.0",
    setup(ctx) {
      ctx.tool("peer_and_start_pane", async (_input, run) => {
        const sum = await run.sessions.get("sess-1");
        assert.deepEqual(sum.userUtterances, ["first prompt", "second prompt"]);
        assert.equal(sum.approvedPlanTitle, "Plan 07");
        assert.equal(sum.approvedPlanFile, "plans/plan07.md");
        assert.equal(sum.isTopLevel, true);
        assert.equal(sum.projectId, "proj-1");

        await assert.rejects(
          () => run.peerSessions.read({ to: "  " }),
          (err) => err instanceof PluginError && err.code === "invalid_argument",
        );
        await assert.rejects(
          () => run.peerSessions.send({ to: "rev", message: "  " }),
          (err) => err instanceof PluginError && err.code === "invalid_argument",
        );

        const listed = await run.peerSessions.list({ linked: true, limit: 20, query: "rev" });
        const readRes = await run.peerSessions.read({ to: "reviewer", start: "tail", maxChars: 4000 });
        const sent = await ctx.peerSessions.send({ to: "reviewer", message: "please check" });
        const recs = await ctx.peerSessions.receipts({ letterIds: [sent.letterId] });

        await assert.rejects(
          () => ctx.publishStartPaneItem(0, { id: "bad", kind: "plan", title: "Bad" }),
          (err) => err instanceof PluginError && err.code === "invalid_argument",
        );
        await assert.rejects(
          () =>
            publishStartPaneItem(ctx, 1, {
              id: "bad-path",
              kind: "review",
              title: "Bad",
              targetPath: "../escape.md",
            }),
          (err) => err instanceof PluginError && err.code === "invalid_argument",
        );

        await ctx.publishStartPaneItem(1, {
          id: "review-intent",
          kind: "review",
          title: "Review Intent",
          targetPath: "review/intent.md",
          sessionId: "sess-1",
          tone: "info",
          order: 5,
        });
        await publishStartPaneItem(ctx, 2, {
          id: "global-summary",
          kind: "summary",
          title: "Global Summary",
        });

        return { output: { listed, readRes, sent, recs } };
      });
    },
  });

  const harness = await createTestHarness(plugin, {
    sessionId: "sess-1",
    capabilities: ["sessions.read", "sessions.peer", "ui.publish"],
    sessions: [
      {
        id: "sess-1",
        title: "Main",
        cwd: "/workspace",
        status: "active",
        updatedAtUnix: 1700000000,
        userUtterances: ["first prompt", "second prompt"],
        approvedPlanTitle: "Plan 07",
        approvedPlanFile: "plans/plan07.md",
        isTopLevel: true,
        projectId: "proj-1",
      },
    ],
    handlers: {
      capabilities: {
        "sessions.peer": (req) => {
          seenActions.push({ action: req.action, sessionId: req.sessionId });
          switch (req.action) {
            case "list":
              return {
                data: {
                  self: { sessionId: req.sessionId, name: "main" },
                  items: [{ id: "sess-rev", address: "reviewer [sess-rev]", status: "idle", linked: true }],
                  total: 1,
                  offset: 0,
                  limit: 20,
                  hasMore: false,
                },
              };
            case "read":
              return {
                data: {
                  sessionId: "sess-rev",
                  start: "tail",
                  offset: 0,
                  returned: 1,
                  totalMatched: 1,
                  totalMessages: 1,
                  hasMore: false,
                  messages: [{ seq: 1, role: "assistant", text: "looks good" }],
                },
              };
            case "send":
              return {
                data: {
                  letterId: "let-99",
                  fromSession: req.sessionId,
                  toSession: "sess-rev",
                  fate: "queued",
                },
              };
            case "receipts":
              return {
                data: {
                  receipts: [
                    {
                      letterId: "let-99",
                      fromSession: req.sessionId,
                      toSession: "sess-rev",
                      fate: "delivered",
                    },
                  ],
                },
              };
            default:
              throw new PluginError("invalid_argument", "unexpected action");
          }
        },
      },
    },
  });

  try {
    const { result } = await harness.callTool("peer_and_start_pane", {});
    assert.deepEqual(seenActions, [
      { action: "list", sessionId: "sess-1" },
      { action: "read", sessionId: "sess-1" },
      { action: "send", sessionId: "sess-1" },
      { action: "receipts", sessionId: "sess-1" },
    ]);
    assert.equal(result.output.listed.items[0].id, "sess-rev");
    assert.equal(result.output.readRes.messages[0].text, "looks good");
    assert.equal(result.output.sent.letterId, "let-99");
    assert.equal(result.output.recs.receipts[0].fate, "delivered");

    const published = harness.publishedUIs();
    assert.equal(published.length, 2);
    assert.equal(published[0].surfaceId, "session:sess-1:review-intent");
    assert.equal(published[0].slotId, "start_pane_item");
    assert.equal(published[0].revision, 1);
    assert.equal(published[0].document?.slot, "start_pane_item");
    assert.equal(published[0].document?.startPaneItem?.targetPath, "review/intent.md");
    assert.equal(published[1].surfaceId, "global-summary");
    assert.equal(published[1].slotId, "start_pane_item");
    assert.equal(published[1].document?.startPaneItem?.id, "global-summary");
  } finally {
    await harness.close();
  }

  // 未授权 sessions.peer 必须被拒绝。
  const deniedPlugin = definePlugin({
    id: "com.example.p7deny",
    version: "1.0.0",
    setup(ctx) {
      ctx.tool("try_peer", async (_input, run) => {
        await run.peerSessions.list();
        return { content: "ok" };
      });
    },
  });
  const deniedHarness = await createTestHarness(deniedPlugin);
  try {
    await assert.rejects(
      () => deniedHarness.callTool("try_peer", {}),
      (err) => err instanceof PluginError && err.code === "permission_denied",
    );
  } finally {
    await deniedHarness.close();
  }
});

test("diff_workspace and media_gallery RPC constants, validators, and safety bounds", () => {
  assert.equal(DIFF_WORKSPACE_RPC_LIST, "diff_workspace.list");
  assert.equal(DIFF_WORKSPACE_RPC_DETAIL, "diff_workspace.detail");
  assert.equal(DIFF_WORKSPACE_RPC_PATCH, "diff_workspace.patch");
  assert.equal(DIFF_WORKSPACE_RPC_ACTION, "diff_workspace.action");
  assert.equal(MEDIA_GALLERY_RPC_LIST, "media_gallery.list");
  assert.equal(MEDIA_GALLERY_RPC_DETAIL, "media_gallery.detail");
  assert.equal(MEDIA_GALLERY_RPC_ACTION, "media_gallery.action");

  validateUISlotPresentation({
    kind: "page",
    id: "diff-bench",
    presentation: "html",
    entry: "ui/diff.html",
  });
  validateUISlotPresentation({
    kind: "panel",
    id: "media-lib",
    presentation: "html",
    entry: "ui/gallery.html",
  });
  assert.throws(
    () => validateUISlotPresentation({ kind: "page", id: "diff-bench", presentation: "host_native", nativeView: "diff_workspace" }),
    (err) => err instanceof PluginError && err.code === "invalid_manifest",
  );
  assert.throws(
    () => validateUISlotPresentation({ kind: "panel", id: "media-lib", presentation: "host_native", nativeView: "media_gallery" }),
    (err) => err instanceof PluginError && err.code === "invalid_manifest",
  );

  // 安全路径、媒体引用与 URL 校验正反例。
  assert.equal(isSafeMediaRef("media://sess-1/img.png"), true);
  for (const badRef of ["", "https://example.com/a.png", "media://../x.png", "media://s\\a.png"]) {
    assert.equal(isSafeMediaRef(badRef), false);
  }
  assert.equal(isSafeViewFilePath("sdk/ts/src/views_device.ts"), true);
  for (const badPath of ["", "/abs/path.ts", "../escape.ts", "a/../b.ts", "a\\b.ts", "C:a.ts"]) {
    assert.equal(isSafeViewFilePath(badPath), false);
  }
  assert.equal(isSafeHTTPURL("https://example.com/org/repo/pull/1"), true);
  for (const badUrl of ["javascript:alert(1)", "file:///etc/passwd", "https://user:pass@example.com/a", "https:///nohost"]) {
    assert.equal(isSafeHTTPURL(badUrl), false);
  }
  validateViewPage(0, MAX_VIEW_LIST_LIMIT);
  assert.throws(() => validateViewPage(-1, 10), (err) => err instanceof PluginError && err.code === "invalid_argument");
  assert.throws(() => validateViewPage(0, MAX_VIEW_LIST_LIMIT + 1), (err) => err instanceof PluginError && err.code === "invalid_argument");

  // DTO 正反例覆盖。
  const dwItem = {
    id: "pr-7",
    title: "Add device views",
    repo: "acme/plume",
    number: 7,
    state: "open",
    author: "alice",
    avatarUrl: "https://example.com/alice.png",
    branchHead: "feat/views",
    branchBase: "main",
    unread: true,
    added: 42,
    removed: 5,
    changedFiles: 2,
    badges: [{ text: "ready", tone: "success" }],
    url: "https://example.com/acme/plume/pull/7",
    untrusted: true,
    meta: { sha: "deadbeef" },
  };
  validateDiffWorkspaceItem(dwItem);
  validateDiffWorkspaceDetailResponse({
    item: dwItem,
    untrusted: true,
    files: [{ path: "sdk/ts/src/views_device.ts", added: 40, removed: 0 }],
    totalFiles: 1,
    comments: [{ id: "c1", body: "LGTM\nShip it", side: "right", untrusted: true }],
    checks: [{ name: "ci", status: "completed", conclusion: "success", url: "https://example.com/run/1" }],
    actions: [{ id: "approve", label: "Approve", style: "primary", tone: "success" }],
  });
  validateDiffWorkspacePatchResponse({
    itemId: "pr-7",
    filePath: "sdk/ts/src/views_device.ts",
    patch: "@@ -1 +1 @@\n-a\n+b\n",
    byteSize: 18,
  });
  validateDiffWorkspaceActionResponse({
    ok: true,
    unread: false,
    openUrl: "https://example.com/acme/plume/pull/7",
    attachMediaRefs: ["media://sess-1/shot.png"],
  });

  assert.throws(
    () => validateDiffWorkspaceItem({ id: "pr-7", title: "x", url: "javascript:alert(1)" }),
    (err) => err instanceof PluginError && err.code === "invalid_argument",
  );
  assert.throws(
    () =>
      validateDiffWorkspacePatchResponse({
        itemId: "pr-7",
        filePath: "a.ts",
        oldText: "a".repeat(MAX_DIFF_WORKSPACE_PATCH_BYTES / 2 + 1),
        newText: "b".repeat(MAX_DIFF_WORKSPACE_PATCH_BYTES / 2 + 1),
      }),
    (err) => err instanceof PluginError && err.code === "invalid_argument",
  );

  const mgItem = {
    id: "img-1",
    mediaRef: "media://sess-1/gen.png",
    thumbRef: "media://sess-1/gen-thumb.webp",
    mime: "image/png",
    width: 1024,
    height: 1024,
    prompt: "Feather logo\nclean lines",
    familySize: 2,
    parentIds: ["img-0"],
    childIds: ["img-2"],
  };
  validateMediaGalleryItem(mgItem);
  validateMediaGalleryDetailResponse({
    item: mgItem,
    family: [mgItem],
    edges: [{ parentId: "img-0", childId: "img-1", relation: "edit" }],
  });
  validateMediaGalleryActionResponse({
    ok: true,
    selectItemId: "img-1",
    attachMediaRefs: ["media://sess-1/gen.png"],
    copyMediaRef: "media://sess-1/gen.png",
    annotateMediaRef: "media://sess-1/gen.png",
    openSessionId: "sess-1",
  });
  assert.throws(
    () => validateMediaGalleryDetailResponse({ item: mgItem, edges: [{ parentId: "img-1", childId: "img-1" }] }),
    (err) => err instanceof PluginError && err.code === "invalid_argument",
  );
  assert.throws(
    () => validateMediaGalleryItem({ id: "img-1", mediaRef: "https://example.com/a.png" }),
    (err) => err instanceof PluginError && err.code === "invalid_argument",
  );

  validateMediaListMetaRequest({ sessionId: "sess-1", offset: 0, limit: 20 });
  validateMediaListMetaResponse({
    sessionId: "sess-1",
    items: [{ mediaRef: "media://sess-1/gen.png", size: 1024, width: 512, height: 512 }],
    total: 1,
    offset: 0,
    limit: 20,
    hasMore: false,
  });

  assert.equal(MAX_ATTACH_MEDIA_REFS, 16);
  const maxRefs = Array.from({ length: MAX_ATTACH_MEDIA_REFS }, (_, i) => `media://sess-1/img-${i}.png`);
  validateMediaGalleryActionResponse({ ok: true, attachMediaRefs: maxRefs });
  assert.throws(
    () => validateMediaGalleryActionResponse({ ok: true, attachMediaRefs: [...maxRefs, "media://sess-1/overflow.png"] }),
    (err) => err instanceof PluginError && err.code === "invalid_argument",
  );
  assert.throws(
    () => validateDiffWorkspaceActionResponse({ ok: true, attachMediaRefs: [...maxRefs, "media://sess-1/overflow.png"] }),
    (err) => err instanceof PluginError && err.code === "invalid_argument",
  );

  const draftAct = createAttachMediaDraftAction({
    sessionId: " sess-1 ",
    text: "Refine image",
    mediaRefs: [" media://sess-1/gen.png ", ""],
    append: true,
    focusWindow: true,
  });
  draftAct.gestureToken = "tok-1";
  validateHostAction(draftAct);
  assert.equal(draftAct.kind, "draftInSession");
  assert.equal(draftAct.target, "sess-1");
  assert.deepEqual(draftAct.payload, {
    text: "Refine image",
    attachMediaRefs: ["media://sess-1/gen.png"],
    append: true,
    focusWindow: true,
  });
});

test("dispatchDiffWorkspaceRPC, dispatchMediaGalleryRPC and createMediaMetaClient end-to-end", async () => {
  const diffHandlers = {
    list: async (req) => {
      if (req.query === "bad-resp") {
        return { items: [{ id: "p1", title: "bad", url: "file:///etc/passwd" }], total: 1, offset: 0, limit: 10, hasMore: false };
      }
      return { items: [], total: 0, offset: req.offset ?? 0, limit: req.limit ?? 20, hasMore: false };
    },
    detail: async (req) => ({
      item: { id: req.itemId, title: "Change 1", untrusted: true },
      untrusted: true,
      files: [{ path: "src/index.ts", added: 2, removed: 1 }],
      totalFiles: 1,
    }),
    patch: async (req) => ({
      itemId: req.itemId,
      filePath: req.filePath,
      patch: "@@ -1 +1 @@\n-old\n+new\n",
      byteSize: 22,
    }),
    action: async (req) => ({
      ok: true,
      message: `ok:${req.actionId}`,
      refreshDetail: true,
      unread: false,
    }),
  };

  const galleryHandlers = {
    list: async (req) => ({
      items: [],
      total: 0,
      offset: req.offset ?? 0,
      limit: req.limit ?? 20,
      hasMore: false,
      emptyLibrary: true,
    }),
    detail: async (req) => ({
      item: { id: req.itemId, mediaRef: "media://sess-1/a.png" },
      edges: [{ parentId: "img-0", childId: req.itemId, relation: "edit" }],
    }),
  };

  const plugin = definePlugin({
    id: "com.example.p8views",
    version: "1.0.0",
    setup(ctx) {
      ctx.onUIRPC(async (req, signal) => {
        const dRes = await dispatchDiffWorkspaceRPC(req, diffHandlers, signal);
        if (dRes.handled) return dRes.result;
        const gRes = await dispatchMediaGalleryRPC(req, galleryHandlers, signal);
        if (gRes.handled) return gRes.result;
        return { fallback: req.method };
      });
    },
  });

  const harness = await createTestHarness(plugin, { sessionId: "sess-1" });
  try {
    const dwList = (await harness.callUIRPC({ surfaceId: "dw", method: DIFF_WORKSPACE_RPC_LIST })).result;
    assert.deepEqual(dwList.items, []);
    const dwDetail = (await harness.callUIRPC({ surfaceId: "dw", method: DIFF_WORKSPACE_RPC_DETAIL, args: { itemId: "pr-1" } })).result;
    assert.equal(dwDetail.item.id, "pr-1");
    const dwPatch = (await harness.callUIRPC({ surfaceId: "dw", method: DIFF_WORKSPACE_RPC_PATCH, args: { itemId: "pr-1", filePath: "src/index.ts" } })).result;
    assert.equal(dwPatch.byteSize, 22);
    const dwAction = (await harness.callUIRPC({ surfaceId: "dw", method: DIFF_WORKSPACE_RPC_ACTION, args: { itemId: "pr-1", actionId: "approve" } })).result;
    assert.equal(dwAction.ok, true);
    assert.equal(dwAction.unread, false);

    const mgList = (await harness.callUIRPC({ surfaceId: "mg", method: MEDIA_GALLERY_RPC_LIST })).result;
    assert.equal(mgList.emptyLibrary, true);
    const mgDetail = (await harness.callUIRPC({ surfaceId: "mg", method: MEDIA_GALLERY_RPC_DETAIL, args: { itemId: "img-1" } })).result;
    assert.equal(mgDetail.edges.length, 1);

    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "mg", method: MEDIA_GALLERY_RPC_ACTION, args: { itemId: "img-1", actionId: "attach" } }),
      (err) => err instanceof PluginError && err.code === "unsupported",
    );
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "dw", method: DIFF_WORKSPACE_RPC_LIST, args: { unknownField: 1 } }),
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "dw", method: DIFF_WORKSPACE_RPC_PATCH, args: { itemId: "pr-1", filePath: "../escape.ts" } }),
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "dw", method: DIFF_WORKSPACE_RPC_LIST, args: { query: "bad-resp" } }),
      (err) => err instanceof PluginError && err.code === "invalid_result",
    );

    const fallback = (await harness.callUIRPC({ surfaceId: "dw", method: "custom.echo" })).result;
    assert.deepEqual(fallback, { fallback: "custom.echo" });
  } finally {
    await harness.close();
  }

  // 验证 createMediaMetaClient list / listMeta 正反例。
  const seen = [];
  let badResp = false;
  const mediaMeta = createMediaMetaClient(async (cap, action, payload) => {
    seen.push({ cap, action, payload });
    if (action === "list") {
      return { data: { mediaRefs: ["media://sess-1/a.png", "media://sess-1/b.png"] } };
    }
    if (action === "list_meta") {
      if (badResp) {
        return { data: { items: [{ mediaRef: "media://../bad.png" }], total: 1, offset: 0, limit: 10, hasMore: false } };
      }
      return {
        data: {
          sessionId: "sess-1",
          items: [{ mediaRef: "media://sess-1/a.png", mime: "image/png", size: 2048, width: 640, height: 480 }],
          total: 2,
          offset: 0,
          limit: 10,
          hasMore: true,
        },
      };
    }
    throw new PluginError("invalid_argument", "unexpected action");
  });

  const refs = await mediaMeta.list();
  assert.deepEqual(refs, ["media://sess-1/a.png", "media://sess-1/b.png"]);
  const meta = await mediaMeta.listMeta({ sessionId: "sess-1", offset: 0, limit: 10 });
  assert.equal(meta.total, 2);
  assert.equal(meta.hasMore, true);
  assert.equal(meta.items[0].width, 640);
  assert.equal(seen[0].cap, "media.rw");
  assert.equal(seen[0].action, "list");
  assert.equal(seen[1].action, "list_meta");

  await assert.rejects(
    () => mediaMeta.listMeta({ limit: MAX_VIEW_LIST_LIMIT + 1 }),
    (err) => err instanceof PluginError && err.code === "invalid_argument",
  );
  badResp = true;
  await assert.rejects(
    () => mediaMeta.listMeta({ sessionId: "sess-1" }),
    (err) => err instanceof PluginError && err.code === "invalid_result",
  );
});

test("ui.publish mountSeq auto-fill, explicit override, active mount tracking, and validation", async () => {
  const notifyMounted = createDeferred();

  const plugin = definePlugin({
    id: "com.example.uipub.seq",
    version: "1.0.0",
    setup(ctx) {
      ctx.onUIMount(async (req) => {
        if (req.surfaceId === "surf-fail") {
          throw new PluginError("handler_error", "mount rejected");
        }
        if (req.surfaceId === "surf-a" && req.mountSeq === 3) {
          await ctx.publishUI({
            surfaceId: "",
            event: "mount_auto",
            payload: { k: "a" },
          });
          await ctx.publishUI({
            surfaceId: "surf-a",
            event: "mount_override",
            mountSeq: 77,
            payload: { k: "override" },
          });
          await ctx.publishUI({
            surfaceId: "surf-a",
            event: "mount_max",
            mountSeq: Number.MAX_SAFE_INTEGER,
            payload: { k: "max" },
          });
        }
        if (req.surfaceId === "surf-b") {
          await ctx.publishUI({
            surfaceId: "",
            event: "notify_auto",
            payload: { k: "b" },
          });
          // 跨 surface 发布不得将 surf-b 的 scope.mountSeq(11) 错填到 surf-a，而应命中 surf-a 的 activeSeq(3)。
          await ctx.publishUI({
            surfaceId: "surf-a",
            event: "cross_surface",
            payload: { k: "cross" },
          });
          notifyMounted.resolve();
        }
      });

      ctx.onUIUnmount(() => {});

      ctx.onUIRPC("push", async () => {
        await ctx.publishUI({
          surfaceId: "",
          event: "rpc_auto",
          payload: { from: "rpc" },
        });
        await ctx.publishUI({
          surfaceId: "",
          event: "rpc_override",
          mountSeq: 88,
          payload: { from: "rpc-override" },
        });
        return { ok: true };
      });

      ctx.tool("emit", async (input) => {
        const req = input;
        if (req.badSeq) {
          const invalidValues = [
            0,
            -1,
            1.5,
            Number.MAX_SAFE_INTEGER + 1,
            Number.NaN,
            Number.POSITIVE_INFINITY,
            "1",
            null,
            true,
          ];
          for (const bad of invalidValues) {
            await assert.rejects(
              () =>
                ctx.publishUI({
                  surfaceId: req.surfaceId,
                  event: "invalid_seq",
                  mountSeq: bad,
                }),
              (err) => err instanceof PluginError && err.code === "invalid_argument",
            );
          }
          return { content: "validated" };
        }
        if (req.docOnly) {
          await ctx.publishUI({
            surfaceId: req.surfaceId,
            slotId: "environment_section",
            revision: 1,
            document: {
              schemaVersion: 2,
              slot: "environment_section",
              id: req.surfaceId,
              title: "Light Slot",
            },
          });
          return { content: "doc" };
        }
        await ctx.publishUI({
          surfaceId: req.surfaceId,
          event: req.event,
          payload: {},
        });
        return { content: "event" };
      });
    },
  });

  const harness = await createTestHarness(plugin);
  try {
    // 1. ui.mount 请求路径：自动回填 scope.mountSeq=3，显式 mountSeq=77 与 MAX_SAFE_INTEGER 优先透传。
    await harness.mountUI({ surfaceId: "surf-a", slotId: "slot-a", kind: "panel", mountSeq: 3 });

    // 2. ui.mount 通知路径：回填自身 scope.mountSeq=11，且跨 surface 发布不串用当前 scope。
    harness.emitUIMount({ surfaceId: "surf-b", slotId: "slot-b", kind: "panel", mountSeq: 11 });
    await notifyMounted.promise;
    await harness.ping();

    // 3. ui.rpc 上下文自动回填 activeSeq=3，显式覆盖为 88。
    await harness.callUIRPC({ surfaceId: "surf-a", method: "push" });

    // 4. 替换挂载 surf-a(4) 后收到陈旧 unmount(3)：activeSeq 仍保持 4。
    await harness.mountUI({ surfaceId: "surf-a", slotId: "slot-a2", kind: "panel", mountSeq: 4 });
    await harness.unmountUI({ surfaceId: "surf-a", reason: "replaced", mountSeq: 3 });
    await harness.callTool("emit", { surfaceId: "surf-a", event: "bg_active" });

    // 5. 匹配序号 unmount(4) 精确清理 activeSeq，后续事件省略 mountSeq。
    await harness.unmountUI({ surfaceId: "surf-a", reason: "closed", mountSeq: 4 });
    await harness.callTool("emit", { surfaceId: "surf-a", event: "bg_cleared" });

    // 6. 挂载失败自动回滚 activeSeq，后续事件不得携带失效 mountSeq。
    await assert.rejects(
      () => harness.mountUI({ surfaceId: "surf-fail", slotId: "slot-f", kind: "panel", mountSeq: 9 }),
      (err) => err instanceof PluginError && err.code === "handler_error",
    );
    await harness.callTool("emit", { surfaceId: "surf-fail", event: "after_fail" });

    // 7. 轻槽位纯文档发布不回填 activeSeq（即使与已挂载 surface 同名），非法 mountSeq 全量拒绝且不发出帧。
    await harness.callTool("emit", { surfaceId: "surf-b", docOnly: true });
    await harness.callTool("emit", { surfaceId: "surf-b", badSeq: true });
    await harness.ping();

    const pubs = harness.publishedUIs();
    const expected = [
      { surfaceId: "surf-a", event: "mount_auto", mountSeq: 3 },
      { surfaceId: "surf-a", event: "mount_override", mountSeq: 77 },
      { surfaceId: "surf-a", event: "mount_max", mountSeq: Number.MAX_SAFE_INTEGER },
      { surfaceId: "surf-b", event: "notify_auto", mountSeq: 11 },
      { surfaceId: "surf-a", event: "cross_surface", mountSeq: 3 },
      { surfaceId: "surf-a", event: "rpc_auto", mountSeq: 3 },
      { surfaceId: "surf-a", event: "rpc_override", mountSeq: 88 },
      { surfaceId: "surf-a", event: "bg_active", mountSeq: 4 },
      { surfaceId: "surf-a", event: "bg_cleared", mountSeq: undefined },
      { surfaceId: "surf-fail", event: "after_fail", mountSeq: undefined },
      { surfaceId: "surf-b", event: undefined, mountSeq: undefined },
    ];
    assert.equal(pubs.length, expected.length);
    for (let i = 0; i < expected.length; i++) {
      const got = pubs[i];
      const want = expected[i];
      assert.equal(got.surfaceId, want.surfaceId, `pubs[${i}].surfaceId`);
      assert.equal(got.event, want.event, `pubs[${i}].event`);
      assert.equal(got.mountSeq, want.mountSeq, `pubs[${i}].mountSeq`);
      if (want.mountSeq === undefined) {
        assert.equal("mountSeq" in got, false, `pubs[${i}] must omit mountSeq key`);
      }
    }
  } finally {
    await harness.close();
  }
});

await import("./views_device_ssh.test.mjs");
await import("./views_device_web.test.mjs");
