(() => {
  if (window.__plumePluginUIInstalled) return;
  const defineProp = Object.defineProperty;
  const freeze = Object.freeze;
  const stringifyJSON = JSON.stringify;
  const encodeComp = encodeURIComponent;
  const nowFn = Date.now;
  const fetchFn = typeof window.fetch === "function" ? window.fetch.bind(window) : null;

  function lockProp(target, name, value, enumerable) {
    try {
      defineProp(target, name, {
        value,
        writable: false,
        configurable: false,
        enumerable: !!enumerable,
      });
    } catch (_) {}
  }

  lockProp(window, "__plumePluginUIInstalled", true, false);

  const boot = window.__PLUME_PLUGIN_BOOT__ && typeof window.__PLUME_PLUGIN_BOOT__ === "object"
    ? window.__PLUME_PLUGIN_BOOT__
    : {};
  const pluginId = typeof boot.pluginId === "string" ? boot.pluginId : "";
  const surfaceId = typeof boot.surfaceId === "string" ? boot.surfaceId : "";
  try {
    delete window.__PLUME_PLUGIN_BOOT__;
  } catch (_) {}

  const surfacePrefix = "/" + encodeComp(surfaceId);
  const bridgeURL = surfacePrefix + "/__plume_bridge";
  const gestureURL = surfacePrefix + "/__plume_gesture";
  const fileBaseURL = surfacePrefix + "/__plume_file";

  // 仅在捕获阶段记录浏览器原生 isTrusted 用户交互，敏感动作触发时向宿主 /__plume_gesture 申请一次性短期令牌。
  const GESTURE_WINDOW_MS = 2000;
  let lastTrustedAt = 0;
  let lastTrustedType = "";
  let lastTrustedUsed = true;

  function recordTrustedGesture(e) {
    if (!e || e.isTrusted !== true) return;
    lastTrustedAt = nowFn();
    lastTrustedType = typeof e.type === "string" && e.type ? e.type : "click";
    lastTrustedUsed = false;
  }

  document.addEventListener("click", recordTrustedGesture, true);
  document.addEventListener("pointerdown", recordTrustedGesture, true);
  document.addEventListener("pointerup", recordTrustedGesture, true);
  document.addEventListener("submit", recordTrustedGesture, true);
  document.addEventListener("keydown", recordTrustedGesture, true);

  function consumeTrustedEvent() {
    if (lastTrustedUsed || !lastTrustedAt || nowFn() - lastTrustedAt > GESTURE_WINDOW_MS) {
      lastTrustedUsed = true;
      lastTrustedAt = 0;
      lastTrustedType = "";
      return "";
    }
    const evType = lastTrustedType || "click";
    lastTrustedUsed = true;
    lastTrustedAt = 0;
    lastTrustedType = "";
    return evType;
  }

  function normalizePayload(obj) {
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) {
      return undefined;
    }
    return Object.assign({}, obj);
  }

  function makeBridgeError(errObj, status) {
    const msg = errObj && typeof errObj.message === "string" && errObj.message
      ? errObj.message
      : ("plume bridge request failed (" + status + ")");
    const err = new Error(msg);
    if (errObj && typeof errObj.code === "string") err.code = errObj.code;
    if (errObj && typeof errObj.retryable === "boolean") err.retryable = errObj.retryable;
    if (errObj && typeof errObj.retryAfterMs === "number") err.retryAfterMs = errObj.retryAfterMs;
    err.status = status;
    return err;
  }

  async function postJSON(url, body) {
    if (!fetchFn) {
      throw new Error("plume bridge fetch is unavailable");
    }
    const resp = await fetchFn(url, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: stringifyJSON(body),
    });
    let parsed = null;
    try {
      parsed = await resp.json();
    } catch (_) {
      parsed = null;
    }
    if (!resp.ok || (parsed && parsed.ok === false)) {
      throw makeBridgeError(parsed && parsed.error, resp.status);
    }
    return parsed ? parsed.data : null;
  }

  function postBridge(req) {
    return postJSON(bridgeURL, req);
  }

  async function requestHostGestureToken(eventType) {
    const data = await postJSON(gestureURL, { eventType, trusted: true });
    const tok = data && typeof data.gestureToken === "string" ? data.gestureToken : "";
    if (!tok) {
      throw new Error("plume host did not issue gestureToken");
    }
    return tok;
  }

  async function postBridgeWithGesture(req, missingMsg) {
    const evType = consumeTrustedEvent();
    if (!evType) {
      throw new Error(missingMsg || "action must be triggered by a trusted user interaction");
    }
    const gestureToken = await requestHostGestureToken(evType);
    return postBridge(Object.assign({}, req, { gestureToken }));
  }

  const listenersByTopic = Object.create(null);

  function subscribeTopic(topic, fn) {
    if (typeof fn !== "function") {
      throw new TypeError("subscribe listener must be a function");
    }
    let set = listenersByTopic[topic];
    if (!set) {
      set = new Set();
      listenersByTopic[topic] = set;
    }
    set.add(fn);
    let active = true;
    return function unsubscribe() {
      if (!active) return;
      active = false;
      set.delete(fn);
    };
  }

  function applyThemeCSS(cssText) {
    const css = typeof cssText === "string" ? cssText : "";
    let styleEl = document.getElementById("plume-theme-vars");
    if (!styleEl) {
      styleEl = document.createElement("style");
      styleEl.id = "plume-theme-vars";
      const parent = document.head || document.documentElement;
      if (parent) parent.appendChild(styleEl);
    }
    styleEl.textContent = css;
  }

  function dispatchHostEvent(event) {
    if (!event || typeof event !== "object") return;
    const topic = typeof event.topic === "string" && event.topic
      ? event.topic
      : (typeof event.type === "string" ? event.type : "");
    if (!topic) return;

    const payload = event.payload;
    if (topic === "theme") {
      const css = typeof event.css === "string"
        ? event.css
        : (payload && typeof payload.css === "string"
          ? payload.css
          : (typeof payload === "string" ? payload : ""));
      applyThemeCSS(css);
    }

    const set = listenersByTopic[topic];
    if (topic === "beforeUnmount") {
      const token = payload && typeof payload.token === "string" ? payload.token : "";
      const ack = () => {
        if (token) postBridge({ kind: "surface.flush_ack", target: token }).catch(() => {});
      };
      if (!set || set.size === 0) {
        ack();
        return;
      }
      const tasks = Array.from(set).map((fn) => Promise.resolve().then(() => fn(payload)).catch(() => {}));
      const timer = new Promise((resolve) => setTimeout(resolve, 90));
      Promise.race([Promise.all(tasks), timer]).finally(ack);
      return;
    }
    if (!set || set.size === 0) return;
    const snapshot = Array.from(set);
    for (let i = 0; i < snapshot.length; i += 1) {
      try {
        snapshot[i](payload);
      } catch (_) {}
    }
  }

  lockProp(window, "__plumeDispatch", dispatchHostEvent, false);

  function mediaUrl(ref) {
    const raw = String(ref == null ? "" : ref).trim();
    if (!raw) return "";
    const lower = raw.toLowerCase();
    if (lower.startsWith("javascript:") || lower.startsWith("data:") || lower.startsWith("vbscript:")) {
      return "";
    }
    const ownEncoded = "plume-plugin-ui://" + pluginId + surfacePrefix + "/";
    const ownRaw = "plume-plugin-ui://" + pluginId + "/" + surfaceId + "/";
    if (raw.startsWith(ownEncoded) || raw.startsWith(ownRaw)) {
      return raw;
    }
    return fileBaseURL + "?path=" + encodeComp(raw);
  }

  const remoteAPI = freeze({
    call(method, args) {
      return postBridge({
        kind: "remote.call",
        method: String(method == null ? "" : method),
        args: args === undefined ? {} : args,
      });
    },
  });

  const settingsAPI = freeze({
    get(key) {
      return postBridge({
        kind: "settings.get",
        key: key == null ? "" : String(key),
      });
    },
    set(key, val) {
      return postBridge({
        kind: "settings.set",
        key: String(key == null ? "" : key),
        value: val === undefined ? null : val,
      });
    },
    subscribe(fn) {
      return subscribeTopic("settings", fn);
    },
  });

  const storeAPI = freeze({
    get(key) {
      return postBridge({
        kind: "store.get",
        key: key == null ? "" : String(key),
      });
    },
    subscribe(fn) {
      return subscribeTopic("store", fn);
    },
  });

  const sessionStoreAPI = freeze({
    get(key) {
      return postBridge({
        kind: "sessionStore.get",
        key: key == null ? "" : String(key),
      });
    },
    subscribe(fn) {
      return subscribeTopic("sessionStore", fn);
    },
  });

  const sessionAPI = freeze({
    current() {
      return postBridge({ kind: "session.current" });
    },
    subscribe(fn) {
      return subscribeTopic("session", fn);
    },
  });

  const requestAPI = freeze({
    answer(reqId, payload) {
      return postBridgeWithGesture({
        kind: "request.answer",
        requestId: String(reqId == null ? "" : reqId),
        decision: "answer",
        value: payload === undefined ? null : payload,
      }, "plume.request.answer must be triggered by a trusted user interaction");
    },
    decline(reqId) {
      return postBridgeWithGesture({
        kind: "request.decline",
        requestId: String(reqId == null ? "" : reqId),
        decision: "decline",
      }, "plume.request.decline must be triggered by a trusted user interaction");
    },
    allowAuto(reqId) {
      return postBridgeWithGesture({
        kind: "request.allowAuto",
        requestId: String(reqId == null ? "" : reqId),
        decision: "allowAuto",
      }, "plume.request.allowAuto must be triggered by a trusted user interaction");
    },
  });

  const plumeAPI = freeze({
    pluginId,
    surfaceId,
    remote: remoteAPI,
    settings: settingsAPI,
    store: storeAPI,
    sessionStore: sessionStoreAPI,
    session: sessionAPI,
    request: requestAPI,
    onBeforeUnmount(fn) {
      return subscribeTopic("beforeUnmount", fn);
    },
    notify(msg, opts) {
      const text = String(msg == null ? "" : msg);
      const payload = Object.assign({ message: text }, normalizePayload(opts) || {});
      return postBridge({
        kind: "host_action",
        action: "notify",
        text,
        payload,
      });
    },
    openPanel(id, opts) {
      return postBridgeWithGesture({
        kind: "host_action",
        action: "openPanel",
        target: String(id == null ? "" : id),
        payload: normalizePayload(opts),
      }, "plume.openPanel must be triggered by a trusted user interaction");
    },
    closePanel(id) {
      return postBridge({
        kind: "host_action",
        action: "closePanel",
        target: id == null ? "" : String(id),
      });
    },
    openSession(id) {
      const sid = String(id == null ? "" : id);
      return postBridgeWithGesture({
        kind: "host_action",
        action: "openSession",
        target: sid,
        sessionId: sid,
      }, "plume.openSession must be triggered by a trusted user interaction");
    },
    openExternal(url) {
      const target = String(url == null ? "" : url);
      return postBridgeWithGesture({
        kind: "host_action",
        action: "openExternal",
        target,
        payload: { url: target },
      }, "plume.openExternal must be triggered by a trusted user interaction");
    },
    draftInSession(sid, text) {
      const sessionId = String(sid == null ? "" : sid);
      const body = String(text == null ? "" : text);
      return postBridgeWithGesture({
        kind: "host_action",
        action: "draftInSession",
        target: sessionId,
        sessionId,
        text: body,
        payload: { sessionId, text: body },
      }, "plume.draftInSession must be triggered by a trusted user interaction");
    },
    pickDirectory(opts) {
      return postBridgeWithGesture({
        kind: "host_action",
        action: "pickDirectory",
        payload: normalizePayload(opts),
      }, "plume.pickDirectory must be triggered by a trusted user interaction");
    },
    setBadge(count, target) {
      const numeric = Number(count);
      const safeCount = Number.isFinite(numeric) ? Math.max(0, Math.floor(numeric)) : 0;
      return postBridge({
        kind: "host_action",
        action: "setBadge",
        target: target == null ? "" : String(target),
        payload: { count: safeCount },
      });
    },
    setTitle(title, target) {
      return postBridge({
        kind: "host_action",
        action: "setTitle",
        target: target == null ? "" : String(target),
        payload: { title: title == null ? "" : String(title) },
      });
    },
    setUnread(unread, target) {
      return postBridge({
        kind: "host_action",
        action: "setUnread",
        target: target == null ? "" : String(target),
        payload: { unread: !!unread },
      });
    },
    send(text) {
      return postBridgeWithGesture({
        kind: "send",
        text: String(text == null ? "" : text),
      }, "plume.send must be triggered by a trusted user click");
    },
    mediaUrl,
    resize(height) {
      const numeric = Number(height);
      if (!Number.isFinite(numeric)) {
        return Promise.reject(new TypeError("plume.resize height must be a finite number"));
      }
      return postBridge({
        kind: "resize",
        height: numeric,
      });
    },
    ready() {
      return notifySurfaceReady();
    },
  });

  let surfaceReadySent = false;
  function notifySurfaceReady() {
    if (surfaceReadySent) {
      return Promise.resolve({ ok: true });
    }
    surfaceReadySent = true;
    return postBridge({ kind: "surface.ready" }).catch(() => {
      surfaceReadySent = false;
      return null;
    });
  }

  function scheduleAutoReady() {
    const root = document.documentElement;
    if (root && root.getAttribute("data-plume-manual-ready") === "1") {
      return;
    }
    const raf = typeof window.requestAnimationFrame === "function"
      ? window.requestAnimationFrame.bind(window)
      : (fn) => window.setTimeout(fn, 16);
    raf(() => raf(() => {
      notifySurfaceReady();
    }));
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", scheduleAutoReady, { once: true });
  } else {
    scheduleAutoReady();
  }

  if (!window.plume) {
    lockProp(window, "plume", plumeAPI, true);
  }
})();
