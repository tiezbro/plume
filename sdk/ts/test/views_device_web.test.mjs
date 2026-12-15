import test from "node:test";
import assert from "node:assert/strict";

import {
  CAPABILITIES,
  CAP_BROWSER,
  CAP_WEB_PREVIEW,
  MAX_VIEW_LIST_LIMIT,
  MAX_WEB_PREVIEW_HTML_BYTES,
  MAX_WEB_PREVIEW_STATE_BYTES,
  PluginError,
  WEB_BROWSER_ACTION_ACT,
  WEB_BROWSER_ACTION_LINK_ROUTE,
  WEB_BROWSER_ACTION_OPEN,
  WEB_BROWSER_ACTION_SCREENSHOT,
  WEB_BROWSER_ACTION_SETTINGS,
  WEB_BROWSER_ACTION_TABS,
  WEB_BROWSER_ACTION_VIEWPORT,
  WEB_PREVIEW_ACTION_CAPTURE,
  WEB_PREVIEW_ACTION_CONTROL,
  WEB_PREVIEW_ACTION_CREATE,
  WEB_PREVIEW_ACTION_DELETE_SESSION,
  WEB_PREVIEW_ACTION_DRAIN_DIRTY,
  WEB_PREVIEW_ACTION_GET,
  WEB_PREVIEW_ACTION_LIST,
  WEB_PREVIEW_ACTION_SET_TWEAKS,
  WEB_SURFACE_RPC_ACTION,
  WEB_SURFACE_RPC_NAVIGATE,
  WEB_SURFACE_RPC_STATE,
  WEB_SURFACE_RPC_SYNC_MOUNT,
  WEB_SURFACE_RPC_TWEAKS,
  createWebBrowserClient,
  createWebPreviewClient,
  definePlugin,
  dispatchWebSurfaceRPC,
  isValidCapability,
  isValidWebPreviewSnapshotId,
  validateBrowserAgentLockView,
  validateBrowserBookmarkView,
  validateBrowserChromeProfileView,
  validateBrowserChromeSyncStatusView,
  validateBrowserDialogRecord,
  validateBrowserElementView,
  validateBrowserInspectCaptureView,
  validateBrowserPopupLoginView,
  validateBrowserSettingsView,
  validateBrowserTabView,
  validateBrowserViewportSpec,
  validateBrowserWallInfo,
  validatePreviewArtifactView,
  validatePreviewStateChangeView,
  validatePreviewTweakControl,
  validatePreviewTweakGroup,
  validatePreviewTweakSchema,
  validateUISlotPresentation,
  validateWebBrowserActRequest,
  validateWebBrowserActResponse,
  validateWebBrowserLinkRouteRequest,
  validateWebBrowserLinkRouteResponse,
  validateWebBrowserOpenRequest,
  validateWebBrowserOpenResponse,
  validateWebBrowserScreenshotRequest,
  validateWebBrowserScreenshotResponse,
  validateWebBrowserSettingsRequest,
  validateWebBrowserSettingsResponse,
  validateWebBrowserTabsRequest,
  validateWebBrowserTabsResponse,
  validateWebBrowserViewportRequest,
  validateWebPreviewCaptureRequest,
  validateWebPreviewCaptureResponse,
  validateWebPreviewControlRequest,
  validateWebPreviewCreateRequest,
  validateWebPreviewCreateResponse,
  validateWebPreviewDeleteSessionRequest,
  validateWebPreviewDrainDirtyRequest,
  validateWebPreviewDrainDirtyResponse,
  validateWebPreviewGetRequest,
  validateWebPreviewListRequest,
  validateWebPreviewListResponse,
  validateWebPreviewSetTweaksRequest,
  validateWebSurfaceActionRequest,
  validateWebSurfaceActionResponse,
  validateWebSurfaceApprovalView,
  validateWebSurfaceNavigateRequest,
  validateWebSurfaceStateRequest,
  validateWebSurfaceStateResponse,
  validateWebSurfaceSyncMountRequest,
  validateWebSurfaceSyncMountResponse,
  validateWebSurfaceTweaksRequest,
} from "../src/index.ts";
import { createTestHarness } from "../src/testing.ts";

const sampleTweakSchema = () => ({
  groups: [
    {
      id: "layout",
      title: "Layout",
      controls: [
        { key: "speed", label: "Speed", type: "slider", value: 1.5, min: 0, max: 5, step: 0.5 },
        { key: "mode", label: "Mode", type: "select", value: "grid", options: [{ label: "Grid", value: "grid" }] },
      ],
    },
  ],
});

const sampleArtifact = () => ({
  snapshotId: "snap-1",
  sessionId: "sess-1",
  title: "Interactive Chart",
  sourceKind: "html",
  height: 420,
  checked: true,
  checkedOk: true,
  published: true,
  state: { speed: 1.5 },
  tweak: sampleTweakSchema(),
  stateVersion: 2,
  dirtyForModel: true,
  tweakDirty: true,
  readOnly: true,
  posterMediaRef: "media://sess-1/poster.png",
  inPanel: true,
  updatedAtUnix: 1700000100,
});

const sampleTab = () => ({
  id: "tab-1",
  sessionId: "sess-1",
  url: "https://example.com/docs",
  title: "Docs",
  activeForUser: true,
  activeForAgent: true,
  loaded: true,
  creating: false,
  isCrashed: true,
  canGoBack: true,
  viewport: { preset: "desktop", width: 1280, height: 800, zoom: 1.25 },
  lastPopupLogin: {
    popupUrl: "https://auth.example.com/oauth",
    openerUrl: "https://example.com/docs",
    openerTitle: "Docs",
    wall: "sign-in",
    wallCleared: true,
    completedAtUnix: 1700000105,
  },
});

const sampleSettings = () => ({
  defaultOpenLinks: true,
  defaultZoom: 1.0,
  searchEngine: "custom",
  customSearchUrl: "https://example.com/search?q=%s",
  bookmarks: [{ id: "bm-1", title: "Example", url: "https://example.com" }],
  chromeCookieSync: true,
  chromeSyncConfirmed: true,
  chromeProfile: "Profile 1",
  chromeProfiles: [{ dir: "Profile 1", displayName: "Work", active: true, hasCookies: true }],
  chromeSyncStatus: {
    supported: true,
    enabled: true,
    syncedCount: 5,
    skippedPart: 1,
    lastSyncAtUnix: 1700000120,
    activeProfile: "Profile 1",
  },
});

test("web.preview & web.browser capabilities, constants, quotas and DTO validators", () => {
  assert.equal(CAP_WEB_PREVIEW, "web.preview");
  assert.equal(CAP_BROWSER, "web.browser");
  assert.ok(CAPABILITIES.includes("web.preview"));
  assert.ok(CAPABILITIES.includes("web.browser"));
  assert.equal(isValidCapability("web.preview"), true);
  assert.equal(isValidCapability("web.browser"), true);

  validateUISlotPresentation({
    kind: "panel",
    id: "web-surface",
    presentation: "html",
    entry: "ui/web.html",
  });
  assert.throws(
    () => validateUISlotPresentation({ kind: "panel", id: "web-surface", presentation: "host_native", nativeView: "web_surface" }),
    (err) => err instanceof PluginError && err.code === "invalid_manifest",
  );

  assert.deepEqual(
    [
      WEB_PREVIEW_ACTION_CREATE,
      WEB_PREVIEW_ACTION_GET,
      WEB_PREVIEW_ACTION_LIST,
      WEB_PREVIEW_ACTION_SET_TWEAKS,
      WEB_PREVIEW_ACTION_CAPTURE,
      WEB_PREVIEW_ACTION_DRAIN_DIRTY,
      WEB_PREVIEW_ACTION_CONTROL,
      WEB_PREVIEW_ACTION_DELETE_SESSION,
    ],
    ["create", "get", "list", "set_tweaks", "capture", "drain_dirty", "control", "delete_session"],
  );
  assert.deepEqual(
    [
      WEB_BROWSER_ACTION_OPEN,
      WEB_BROWSER_ACTION_ACT,
      WEB_BROWSER_ACTION_TABS,
      WEB_BROWSER_ACTION_VIEWPORT,
      WEB_BROWSER_ACTION_SCREENSHOT,
      WEB_BROWSER_ACTION_SETTINGS,
      WEB_BROWSER_ACTION_LINK_ROUTE,
    ],
    ["open", "act", "tabs", "viewport", "screenshot", "settings", "link_route"],
  );
  assert.deepEqual(
    [
      WEB_SURFACE_RPC_STATE,
      WEB_SURFACE_RPC_ACTION,
      WEB_SURFACE_RPC_SYNC_MOUNT,
      WEB_SURFACE_RPC_TWEAKS,
      WEB_SURFACE_RPC_NAVIGATE,
    ],
    ["web_surface.state", "web_surface.action", "web_surface.sync_mount", "web_surface.tweaks", "web_surface.navigate"],
  );

  for (const good of ["a", "snap-1", "a".repeat(64)]) {
    assert.equal(isValidWebPreviewSnapshotId(good), true);
  }
  for (const bad of ["", "Snap-1", "snap_1", "snap;csp", "a".repeat(65)]) {
    assert.equal(isValidWebPreviewSnapshotId(bad), false);
  }

  // 正例校验覆盖全部 DTO。
  const tweak = sampleTweakSchema();
  validatePreviewTweakControl(tweak.groups[0].controls[0]);
  validatePreviewTweakGroup(tweak.groups[0]);
  validatePreviewTweakSchema(tweak);
  validatePreviewStateChangeView({ snapshotId: "snap-1", title: "Demo", state: { s: "a".repeat(MAX_WEB_PREVIEW_STATE_BYTES - 8) }, version: 1 });
  validatePreviewArtifactView(sampleArtifact());
  validateWebPreviewCreateRequest({ html: "<h1>Hi</h1>", check: true, height: 400 });
  validateWebPreviewCreateRequest({ files: { "index.html": "<h1>Hi</h1>" } });
  validateWebPreviewCreateRequest({ path: "/tmp/demo.html" });
  validateWebPreviewCreateResponse({ artifact: sampleArtifact(), ok: true, screenshotRef: "media://sess-1/c.png", width: 640 });
  validateWebPreviewGetRequest({ snapshotId: "snap-1" });
  validateWebPreviewListRequest({ sessionId: "sess-1", offset: 0, limit: 20 });
  validateWebPreviewListResponse({ items: [sampleArtifact()], total: 1, offset: 0, limit: 20, hasMore: false, readOnly: true });
  validateWebPreviewSetTweaksRequest({ snapshotId: "snap-1", schema: tweak, values: { speed: 2 }, markDirty: true, sendText: "apply tweaks" });
  validateWebPreviewCaptureRequest({ snapshotId: "snap-1", fullPage: true, width: 800, height: 1200 });
  validateWebPreviewCaptureResponse({ snapshotId: "snap-1", mediaRef: "media://sess-1/p.png", width: 800, height: 1200, bytes: 1024 });
  validateWebPreviewDrainDirtyRequest({ sessionId: "sess-1" });
  validateWebPreviewDrainDirtyResponse({ sessionId: "sess-1", changes: [{ snapshotId: "snap-1", version: 1 }] });
  validateWebPreviewControlRequest({ snapshotId: "snap-1", op: "move_to_panel", mountSeq: 2 });
  validateWebPreviewDeleteSessionRequest({ sessionId: "sess-1" });

  validateBrowserViewportSpec({ preset: "desktop", width: 1280, height: 800, zoom: 1.25 });
  validateBrowserPopupLoginView(sampleTab().lastPopupLogin);
  validateBrowserTabView(sampleTab());
  validateBrowserElementView({ index: 0, ref: "e1", tag: "button", selector: "button.ok" });
  validateBrowserDialogRecord({ type: "alert", message: "ok" });
  validateBrowserWallInfo({ kind: "verification", provider: "Turnstile", reason: "challenge", hint: "complete in tab" });
  validateBrowserAgentLockView({ locked: true, phase: "acting", tabId: "tab-1", stepIndex: 1, stepTotal: 2 });
  validateBrowserInspectCaptureView({ tabId: "tab-1", url: "https://example.com", selector: "h1", styles: { color: "#000" } });
  validateBrowserBookmarkView({ id: "bm-1", title: "Ex", url: "https://example.com" });
  validateBrowserChromeProfileView({ dir: "Default", displayName: "Default", active: true });
  validateBrowserChromeSyncStatusView({ supported: true, enabled: false });
  validateBrowserSettingsView(sampleSettings());
  validateWebBrowserOpenRequest({ sessionId: "sess-1", url: "https://example.com", newTab: true });
  validateWebBrowserOpenRequest({ url: "https://example.com", viewport: { preset: "mobile" } });
  validateWebBrowserOpenResponse({ tab: sampleTab(), text: "hello", totalChars: 5, offset: 0 });
  validateWebBrowserActRequest({ tabId: "tab-1", action: "click", ref: "e1", read: true });
  validateWebBrowserActRequest({ tabId: "tab-1", action: "back", userInitiated: true });
  validateWebBrowserActRequest({ tabId: "tab-1", steps: [{ action: "type", ref: "e1", text: "hi" }, { action: "click", ref: "e2" }] });
  validateWebBrowserActResponse({ tabId: "tab-1", ok: true, completedSteps: 2, totalSteps: 2 });
  validateWebBrowserTabsRequest({ op: "switch", tabId: "tab-1" });
  validateWebBrowserTabsResponse({ tabs: [sampleTab()], activeTab: sampleTab(), maxTabs: 20 });
  validateWebBrowserViewportRequest({ tabId: "tab-1", viewport: { preset: "mobile", zoom: 1 } });
  validateWebBrowserScreenshotRequest({ tabId: "tab-1" });
  validateWebBrowserScreenshotResponse({ tabId: "tab-1", mediaRef: "media://sess-1/s.png", width: 800, height: 600 });
  validateWebBrowserSettingsRequest({ op: "update", settings: sampleSettings() });
  validateWebBrowserSettingsResponse({ settings: sampleSettings() });
  validateWebBrowserLinkRouteRequest({ url: "https://example.com" });
  validateWebBrowserLinkRouteResponse({ route: "in_app", scheme: "https", tab: sampleTab(), handled: true });

  validateWebSurfaceApprovalView({ approvalId: "a1", kind: "navigation", title: "Open site", allowAlways: true });
  validateWebSurfaceStateRequest({ resourceId: "tab-1", mountSeq: 1, offset: 0, limit: 50 });
  validateWebSurfaceStateResponse({ mode: "browser", mountSeq: 1, tabs: [sampleTab()], settings: sampleSettings(), tweakDirty: true, readOnly: true });
  validateWebSurfaceActionRequest({ actionId: "reload", resourceId: "tab-1", params: { force: "1" } });
  validateWebSurfaceActionResponse({ ok: true, openUrl: "https://example.com", draftText: "hi", appendDraft: true, attachMediaRefs: ["media://sess-1/a.png"] });
  validateWebSurfaceSyncMountRequest({ resourceId: "tab-1", mountSeq: 2, popout: true, width: 1000, height: 700 });
  validateWebSurfaceSyncMountResponse({ ok: true, mountSeq: 2, resourceId: "tab-1" });
  validateWebSurfaceTweaksRequest({ resourceId: "snap-1", mountSeq: 2, values: { speed: 2 }, send: true });
  validateWebSurfaceNavigateRequest({ resourceId: "tab-1", op: "goto", url: "https://example.com" });

  // 反例矩阵。
  const assertInvalid = (fn) =>
    assert.throws(fn, (err) => err instanceof PluginError && err.code === "invalid_argument");

  assertInvalid(() =>
    validatePreviewStateChangeView({
      snapshotId: "snap-1",
      state: { s: "a".repeat(MAX_WEB_PREVIEW_STATE_BYTES - 7) },
    }),
  );
  assertInvalid(() =>
    validatePreviewTweakSchema({
      groups: Array.from({ length: 13 }, (_, i) => ({ id: `g${i}`, controls: [] })),
    }),
  );
  assertInvalid(() =>
    validatePreviewTweakSchema({
      groups: [
        { controls: [{ key: "dup", type: "toggle" }] },
        { controls: [{ key: "dup", type: "text" }] },
      ],
    }),
  );
  assertInvalid(() => validatePreviewTweakControl({ key: "sel", type: "select", options: [] }));
  assertInvalid(() => validateWebPreviewCreateRequest({}));
  assertInvalid(() => validateWebPreviewCreateRequest({ html: "<h1>a</h1>", path: "/tmp/a.html" }));
  assertInvalid(() => validateWebPreviewCreateRequest({ html: "a".repeat(MAX_WEB_PREVIEW_HTML_BYTES + 1) }));
  assertInvalid(() => validateWebPreviewCreateRequest({ files: { "../index.html": "<h1>x</h1>" } }));
  assertInvalid(() => validateWebPreviewListRequest({ limit: MAX_VIEW_LIST_LIMIT + 1 }));
  assertInvalid(() => validateWebPreviewControlRequest({ snapshotId: "snap-1", op: "shell" }));
  assertInvalid(() => validateBrowserViewportSpec({ zoom: 0.1 }));
  assertInvalid(() => validateBrowserTabView({ id: "t1", url: "javascript:alert(1)" }));
  assertInvalid(() => validateBrowserPopupLoginView({ popupUrl: "javascript:alert(1)" }));
  assertInvalid(() => validateBrowserPopupLoginView({ popupUrl: "https://a.test", wall: "paywall" }));
  assertInvalid(() => validateBrowserChromeProfileView({ dir: "../Default", displayName: "Bad" }));
  assertInvalid(() => validateWebBrowserOpenRequest({ url: "javascript:alert(1)" }));
  assertInvalid(() => validateWebBrowserOpenRequest({ url: "https://example.com", viewport: { width: 3841 } }));
  assertInvalid(() => validateWebBrowserOpenRequest({ url: "\\\\host\\share\\a.html" }));
  assertInvalid(() => validateWebBrowserActRequest({ tabId: "t1" }));
  assertInvalid(() =>
    validateWebBrowserActRequest({ steps: [{ action: "click", steps: [{ action: "read" }] }] }),
  );
  assertInvalid(() =>
    validateWebBrowserActRequest({ tabId: "t1", action: "click", ref: "e1", userInitiated: true }),
  );
  assertInvalid(() =>
    validateWebBrowserActRequest({ tabId: "t1", userInitiated: true, steps: [{ action: "reload" }] }),
  );
  assertInvalid(() =>
    validateWebBrowserActRequest({ tabId: "t1", steps: [{ action: "reload", userInitiated: true }] }),
  );
  assertInvalid(() => validateWebBrowserTabsRequest({ op: "close" }));
  assertInvalid(() => validateWebBrowserSettingsRequest({ op: "update" }));
  assertInvalid(() => validateWebSurfaceStateResponse({ mode: "ssh" }));
  assertInvalid(() => validateWebSurfaceTweaksRequest({ resourceId: "BAD_ID" }));
  assertInvalid(() => validateWebSurfaceNavigateRequest({ op: "goto" }));
});

test("createWebPreviewClient & createWebBrowserClient cover all 15 actions, normalization and boundaries", async () => {
  const seenPreview = [];
  const seenBrowser = [];
  let badAction = "";

  const preview = createWebPreviewClient(async (cap, action, payload) => {
    assert.equal(cap, CAP_WEB_PREVIEW);
    seenPreview.push({ action, payload });
    switch (action) {
      case WEB_PREVIEW_ACTION_CREATE:
        return { data: { artifact: sampleArtifact(), ok: true } };
      case WEB_PREVIEW_ACTION_GET:
      case WEB_PREVIEW_ACTION_SET_TWEAKS:
      case WEB_PREVIEW_ACTION_CONTROL:
        return { data: sampleArtifact() };
      case WEB_PREVIEW_ACTION_LIST:
      case WEB_PREVIEW_ACTION_DRAIN_DIRTY:
      case WEB_PREVIEW_ACTION_DELETE_SESSION:
        return { data: {} };
      case WEB_PREVIEW_ACTION_CAPTURE:
        return { data: { snapshotId: "snap-1", mediaRef: "media://sess-1/p.png", width: 640, height: 480 } };
      default:
        throw new Error(`unexpected preview action: ${action}`);
    }
  });

  const browser = createWebBrowserClient(async (cap, action, payload) => {
    assert.equal(cap, CAP_BROWSER);
    seenBrowser.push({ action, payload });
    if (badAction === action) {
      return { data: { tabId: "tab-1", mediaRef: "http://bad.example.com/a.png", width: 10, height: 10 } };
    }
    switch (action) {
      case WEB_BROWSER_ACTION_OPEN:
        return { data: { tab: sampleTab() } };
      case WEB_BROWSER_ACTION_ACT:
        return { data: { tabId: "tab-1", ok: true, page: { tab: sampleTab() } } };
      case WEB_BROWSER_ACTION_TABS:
        return { data: {} };
      case WEB_BROWSER_ACTION_VIEWPORT:
        return { data: sampleTab() };
      case WEB_BROWSER_ACTION_SCREENSHOT:
        return { data: { tabId: "tab-1", mediaRef: "media://sess-1/s.png", width: 1280, height: 800 } };
      case WEB_BROWSER_ACTION_SETTINGS:
        return { data: { settings: { defaultOpenLinks: true, searchEngine: "bing" } } };
      case WEB_BROWSER_ACTION_LINK_ROUTE:
        return { data: { route: "in_app", scheme: "https", handled: true } };
      default:
        throw new Error(`unexpected browser action: ${action}`);
    }
  });

  const cr = await preview.create({ html: "<h1>Hi</h1>", check: true });
  assert.deepEqual(cr.exceptions, []);
  assert.deepEqual(cr.consoleErrors, []);
  await preview.get({ snapshotId: "snap-1" });
  assert.deepEqual((await preview.list()).items, []);
  await preview.setTweaks({ snapshotId: "snap-1", values: { speed: 2 } });
  await preview.capture({ snapshotId: "snap-1", fullPage: true });
  assert.deepEqual((await preview.drainDirty({ sessionId: "sess-1" })).changes, []);
  await preview.control({ snapshotId: "snap-1", op: "reload" });
  await preview.deleteSession({ sessionId: "sess-1" });
  assert.equal(seenPreview.length, 8);

  const op = await browser.open({ url: "https://example.com" });
  assert.deepEqual(op.elements, []);
  assert.deepEqual(op.dialogs, []);
  const ac = await browser.act({ tabId: "tab-1", action: "click", ref: "e1", read: true });
  assert.deepEqual(ac.dialogs, []);
  assert.deepEqual(ac.page.elements, []);
  assert.deepEqual((await browser.tabs({ op: "list" })).tabs, []);
  await browser.viewport({ tabId: "tab-1", viewport: { preset: "mobile" } });
  await browser.screenshot({ tabId: "tab-1" });
  const st = await browser.settings({ op: "get" });
  assert.deepEqual(st.settings.bookmarks, []);
  assert.deepEqual(st.settings.chromeProfiles, []);
  await browser.linkRoute({ url: "https://example.com" });
  assert.equal(seenBrowser.length, 7);

  await assert.rejects(
    () => preview.get({ snapshotId: "BAD_ID" }),
    (err) => err instanceof PluginError && err.code === "invalid_argument",
  );
  badAction = WEB_BROWSER_ACTION_SCREENSHOT;
  await assert.rejects(
    () => browser.screenshot({ tabId: "tab-1" }),
    (err) => err instanceof PluginError && err.code === "invalid_result",
  );
});

test("dispatchWebSurfaceRPC end-to-end across all 5 methods and error boundaries", async () => {
  const handlers = {
    state: async (req) => {
      if (req.resourceId === "bad-resp") return { mode: "ssh" };
      return { mode: "browser", mountSeq: req.mountSeq, settings: { defaultOpenLinks: true, searchEngine: "bing" } };
    },
    action: async (req) => ({ ok: true, message: req.actionId, refresh: true }),
    syncMount: async (req) => ({ ok: true, mountSeq: req.mountSeq + 1, resourceId: req.resourceId }),
    tweaks: async (req) => ({ ok: true, activeId: req.resourceId }),
    // 刻意不注册 navigate 以验证返回 unsupported。
  };

  const plugin = definePlugin({
    id: "com.example.webview",
    version: "1.0.0",
    setup(ctx) {
      ctx.onUIRPC(async (req, signal) => {
        const res = await dispatchWebSurfaceRPC(req, handlers, signal);
        if (res.handled) return res.result;
        return { fallback: req.method };
      });
    },
  });

  const harness = await createTestHarness(plugin, { sessionId: "sess-1" });
  try {
    const state = (await harness.callUIRPC({ surfaceId: "ws", method: WEB_SURFACE_RPC_STATE, args: { mountSeq: 3 } })).result;
    assert.deepEqual(state.artifacts, []);
    assert.deepEqual(state.tabs, []);
    assert.deepEqual(state.approvals, []);
    assert.deepEqual(state.settings.bookmarks, []);
    assert.deepEqual(state.settings.chromeProfiles, []);

    for (const [method, args] of [
      [WEB_SURFACE_RPC_ACTION, { actionId: "reload", resourceId: "tab-1", mountSeq: 3 }],
      [WEB_SURFACE_RPC_SYNC_MOUNT, { resourceId: "tab-1", mountSeq: 3, popout: true, width: 800, height: 600 }],
      [WEB_SURFACE_RPC_TWEAKS, { resourceId: "snap-1", mountSeq: 3, values: { speed: 2 }, send: true }],
    ]) {
      const out = await harness.callUIRPC({ surfaceId: "ws", method, args });
      assert.ok(out.result);
    }

    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "ws", method: WEB_SURFACE_RPC_NAVIGATE, args: { op: "reload" } }),
      (err) => err instanceof PluginError && err.code === "unsupported",
    );
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "ws", method: WEB_SURFACE_RPC_STATE, args: { unknown: 1 } }),
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "ws", method: WEB_SURFACE_RPC_TWEAKS, args: { resourceId: "BAD_ID" } }),
      (err) => err instanceof PluginError && err.code === "invalid_argument",
    );
    await assert.rejects(
      () => harness.callUIRPC({ surfaceId: "ws", method: WEB_SURFACE_RPC_STATE, args: { resourceId: "bad-resp" } }),
      (err) => err instanceof PluginError && err.code === "invalid_result",
    );

    const fallback = (await harness.callUIRPC({ surfaceId: "ws", method: "custom.web_echo" })).result;
    assert.deepEqual(fallback, { fallback: "custom.web_echo" });
  } finally {
    await harness.close();
  }
});
