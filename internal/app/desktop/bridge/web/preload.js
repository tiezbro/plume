(() => {
  if (window.__plumeBrowserInstalled) return;

  const defineProp = Object.defineProperty;
  const stringifyJSON = JSON.stringify;
  const arrayFrom = Array.from;

  function lockBridgeProp(name, value) {
    try {
      defineProp(window, name, {
        value,
        writable: false,
        configurable: false,
        enumerable: false,
      });
    } catch (_) {}
  }

  lockBridgeProp("__plumeBrowserInstalled", true);

  // 彻底隐藏根文档原生 15px 占宽滚动条（避免 macOS WebKit 18+ 在 scrollbar-width:thin 下屏蔽 ::-webkit-scrollbar
  // 回退 15px 占位灰轨并挤出底边横向条），根文档改由 preload_overlay.js 封闭 Shadow DOM 提供 Plume 同款悬浮细滚动条；
  // 因为在 macOS 上对局部容器覆写 ::-webkit-scrollbar{width:5px} 会把原生 0px 悬浮滚动条降级为 5px 占宽经典滚动条，
  // 从而在评论区等高度临界容器引发折行与重排振荡，所以 macOS 保留局部容器原生悬浮滚动条，仅在非 macOS 平台细化局部滚动条。
  const isMacPlatform = (() => {
    try {
      const p = String((navigator && (navigator.platform || navigator.userAgent)) || "");
      return /Mac|iPhone|iPad|iPod/i.test(p);
    } catch (_) {
      return false;
    }
  })();
  const PLUME_SCROLLBAR_ID = "__plume_browser_scrollbar__";
  const PLUME_SCROLLBAR_ROOT_CSS = [
    "html,body{scrollbar-width:none !important;}",
    "html::-webkit-scrollbar,body::-webkit-scrollbar{display:none !important;width:0 !important;height:0 !important;background:transparent !important;}",
  ].join("");
  const PLUME_SCROLLBAR_LOCAL_CSS = [
    "*:not(html):not(body)::-webkit-scrollbar{width:5px;height:5px;background:transparent;}",
    "*:not(html):not(body)::-webkit-scrollbar-track{background:transparent;}",
    "*:not(html):not(body)::-webkit-scrollbar-corner{background:transparent;}",
    "*:not(html):not(body)::-webkit-scrollbar-thumb{background:rgba(120,125,135,0.34);border-radius:999px;border:1px solid transparent;background-clip:content-box;}",
    "*:not(html):not(body)::-webkit-scrollbar-thumb:hover{background:rgba(120,125,135,0.58);}",
    "*:not(html):not(body)::-webkit-scrollbar-thumb:active{background:rgba(120,125,135,0.74);}",
    "@media (prefers-color-scheme:dark){",
    "*:not(html):not(body)::-webkit-scrollbar-thumb{background:rgba(190,196,208,0.36);}",
    "*:not(html):not(body)::-webkit-scrollbar-thumb:hover{background:rgba(190,196,208,0.60);}",
    "*:not(html):not(body)::-webkit-scrollbar-thumb:active{background:rgba(190,196,208,0.76);}",
    "}",
  ].join("");
  const PLUME_SCROLLBAR_CSS = isMacPlatform
    ? PLUME_SCROLLBAR_ROOT_CSS
    : PLUME_SCROLLBAR_ROOT_CSS + PLUME_SCROLLBAR_LOCAL_CSS;

  function ensurePlumeScrollbarStyle() {
    try {
      const root = document.head || document.documentElement;
      if (!root || document.getElementById(PLUME_SCROLLBAR_ID)) return;
      const st = document.createElement("style");
      st.id = PLUME_SCROLLBAR_ID;
      st.textContent = PLUME_SCROLLBAR_CSS;
      root.appendChild(st);
    } catch (_) {}
  }
  ensurePlumeScrollbarStyle();
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", ensurePlumeScrollbarStyle, { once: true });
  }

  let agentMode = false;
  let inspectMode = false;
  const dialogLog = [];
  const refMap = new Map();
  const elToRef = typeof WeakMap === "function" ? new WeakMap() : null;
  let refSeq = 0;
  let lastInspect = null;

  const nativeAlert = window.alert ? window.alert.bind(window) : () => {};
  const nativeConfirm = window.confirm ? window.confirm.bind(window) : () => false;
  const nativePrompt = window.prompt ? window.prompt.bind(window) : () => null;

  window.alert = function (msg) {
    if (agentMode) {
      dialogLog.push({ type: "alert", message: String(msg ?? "") });
      return;
    }
    return nativeAlert(msg);
  };
  window.confirm = function (msg) {
    if (agentMode) {
      dialogLog.push({ type: "confirm", message: String(msg ?? "") });
      return false;
    }
    return nativeConfirm(msg);
  };
  function drainDialogs() {
    if (!dialogLog.length) return [];
    return dialogLog.splice(0, dialogLog.length);
  }
  window.prompt = function (msg, defVal) {
    if (agentMode) {
      dialogLog.push({ type: "prompt", message: String(msg ?? "") });
      return defVal ?? "";
    }
    return nativePrompt(msg, defVal);
  };
  window.addEventListener("beforeunload", function (e) {
    if (agentMode) {
      e.stopImmediatePropagation();
      try { delete e.returnValue; } catch (_) {}
    }
  }, true);

  function setBrowserMode(isAgent) {
    agentMode = !!isAgent;
  }

  function isVisible(el) {
    if (!el || el.nodeType !== 1) return false;
    const style = window.getComputedStyle(el);
    if (!style || style.display === "none" || style.visibility === "hidden" || parseFloat(style.opacity || "1") <= 0.01) {
      return false;
    }
    // 后台未挂载视口（0x0）下跳过几何宽高检查，确保隐藏 WebView 仍能提取可见元素。
    if (window.innerWidth === 0 && window.innerHeight === 0) {
      return true;
    }
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  }

  function cssPath(el) {
    if (!el || el.nodeType !== 1) return "";
    if (el.id) return "#" + CSS.escape(el.id);
    const parts = [];
    let cur = el;
    while (cur && cur.nodeType === 1 && parts.length < 5) {
      let seg = cur.tagName.toLowerCase();
      if (cur.id) {
        parts.unshift("#" + CSS.escape(cur.id));
        break;
      }
      if (cur.parentElement) {
        const sibs = arrayFrom(cur.parentElement.children).filter(c => c.tagName === cur.tagName);
        if (sibs.length > 1) {
          seg += ":nth-of-type(" + (sibs.indexOf(cur) + 1) + ")";
        }
      }
      parts.unshift(seg);
      cur = cur.parentElement;
    }
    return parts.join(" > ");
  }

  function collectWallSignals() {
    const inputs = [];
    const widgets = [];
    function scanDoc(doc, sameOriginFrame) {
      if (!doc) return;
      doc.querySelectorAll("input").forEach(inp => {
        inputs.push({
          type: (inp.getAttribute("type") || "text").toLowerCase(),
          name: inp.getAttribute("name") || "",
          id: inp.id || "",
          autocomplete: inp.getAttribute("autocomplete") || "",
          inputMode: inp.getAttribute("inputmode") || "",
          placeholder: inp.getAttribute("placeholder") || "",
          ariaLabel: inp.getAttribute("aria-label") || "",
          visible: isVisible(inp),
          inSameOrigin: sameOriginFrame,
        });
      });
      doc.querySelectorAll("iframe, div[class*='captcha'], div[class*='turnstile'], div[class*='geetest'], div[id*='captcha'], div[id*='tcaptcha'], div[class*='nc-container']").forEach(node => {
        const r = node.getBoundingClientRect();
        widgets.push({
          tag: node.tagName.toLowerCase(),
          src: node.getAttribute("src") || "",
          id: node.id || "",
          className: typeof node.className === "string" ? node.className : "",
          title: node.getAttribute("title") || "",
          text: (node.textContent || "").slice(0, 80),
          visible: isVisible(node),
          width: Math.round(r.width),
          height: Math.round(r.height),
        });
      });
      doc.querySelectorAll("iframe").forEach(fr => {
        try {
          if (fr.contentDocument) scanDoc(fr.contentDocument, true);
        } catch (_) {}
      });
    }
    scanDoc(document, false);
    return { url: location.href, title: document.title || "", inputs, widgets };
  }

  function getOverlay() {
    return window.__plumeOverlay || null;
  }

  function withPassthrough(fn) {
    const ov = getOverlay();
    if (ov && typeof ov.withPassthrough === "function") {
      return ov.withPassthrough(fn);
    }
    return fn();
  }

  function isOverlayEl(el) {
    const ov = getOverlay();
    return !!(ov && typeof ov.isOverlayNode === "function" && ov.isOverlayNode(el));
  }

  function moveVirtualCursor(x, y, tagText, opts) {
    const ov = getOverlay();
    if (ov && typeof ov.moveCursor === "function") {
      ov.moveCursor(x, y, tagText, opts);
      return;
    }
    if (opts && opts.ripple) {
      showVirtualClick(x, y);
    }
  }

  function elementReadableText(el) {
    if (!el) return "";
    const txt = (
      el.getAttribute("aria-label") ||
      el.innerText ||
      el.getAttribute("placeholder") ||
      el.getAttribute("title") ||
      el.value ||
      ""
    ).trim();
    return txt.length > 48 ? txt.slice(0, 48) + "…" : txt;
  }

  function isSensitiveField(el, req) {
    const tp = el && el.getAttribute ? (el.getAttribute("type") || "").toLowerCase() : "";
    if (tp === "password") return true;
    const joined = (
      (req && req.selector ? req.selector : "") +
      " " +
      (req && req.label ? req.label : "") +
      " " +
      (el && el.getAttribute ? (el.getAttribute("name") || "") + " " + (el.getAttribute("autocomplete") || "") : "")
    ).toLowerCase();
    return /password|passwd|pwd|passcode|secret|token|otp|密码|验证码/.test(joined);
  }

  function dispatchPointerAndMouse(el, names, x, y, buttons) {
    if (!el) return;
    const base = { bubbles: true, cancelable: true, clientX: x, clientY: y, button: 0, buttons: buttons || 0 };
    for (let i = 0; i < names.length; i++) {
      const name = names[i];
      try {
        if (name.startsWith("pointer") && typeof PointerEvent === "function") {
          el.dispatchEvent(new PointerEvent(name, Object.assign({ pointerId: 1, pointerType: "mouse", isPrimary: true }, base)));
        } else {
          el.dispatchEvent(new MouseEvent(name, base));
        }
      } catch (_) {}
    }
  }

  function setNativeInputValue(el, value) {
    const str = String(value ?? "");
    const tag = el.tagName ? el.tagName.toLowerCase() : "";
    let setter = null;
    if (tag === "input" && window.HTMLInputElement) {
      const desc = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, "value");
      setter = desc && desc.set;
    } else if (tag === "textarea" && window.HTMLTextAreaElement) {
      const desc = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, "value");
      setter = desc && desc.set;
    }
    if (setter) {
      setter.call(el, str);
    } else if ("value" in el) {
      el.value = str;
    } else if (el.isContentEditable) {
      el.textContent = str;
    }
    try {
      el.dispatchEvent(new InputEvent("beforeinput", { bubbles: true, cancelable: true, data: str, inputType: "insertText" }));
    } catch (_) {}
    try {
      el.dispatchEvent(new InputEvent("input", { bubbles: true, data: str, inputType: "insertText" }));
    } catch (_) {
      el.dispatchEvent(new Event("input", { bubbles: true }));
    }
    el.dispatchEvent(new Event("change", { bubbles: true }));
  }

  function resolveRef(ref) {
    const key = String(ref || "").trim();
    if (!key) return null;
    const el = refMap.get(key);
    if (!el || !el.isConnected) return null;
    return el;
  }

  function resolvePointTarget(selector, x, y, ref) {
    let el = null;
    let cx = x || 0;
    let cy = y || 0;
    let rect = null;
    if (ref) {
      el = resolveRef(ref);
      if (!el) return { err: "element ref not found or detached: " + ref };
      el.scrollIntoView({ block: "center", inline: "center" });
      rect = el.getBoundingClientRect();
      cx = Math.round(rect.left + rect.width / 2);
      cy = Math.round(rect.top + rect.height / 2);
    } else if (selector) {
      el = document.querySelector(selector);
      if (!el) return { err: "element not found: " + selector };
      el.scrollIntoView({ block: "center", inline: "center" });
      rect = el.getBoundingClientRect();
      cx = Math.round(rect.left + rect.width / 2);
      cy = Math.round(rect.top + rect.height / 2);
    } else {
      el = document.elementFromPoint(cx, cy);
      if (!el || isOverlayEl(el)) return { err: "no element at point" };
      rect = el.getBoundingClientRect();
    }
    return { el, cx, cy, rect };
  }

  function showVirtualClick(x, y) {
    const ov = getOverlay();
    if (ov && typeof ov.showClickRipple === "function") {
      ov.showClickRipple(x, y);
    }
  }

  function allocateStableRef(el) {
    if (elToRef && elToRef.has(el)) {
      const existing = elToRef.get(el);
      if (existing && refMap.get(existing) === el) {
        return existing;
      }
    }
    refSeq++;
    const ref = "e" + refSeq;
    refMap.set(ref, el);
    if (elToRef) {
      elToRef.set(el, ref);
    }
    return ref;
  }

  function pruneRefMap() {
    for (const [k, node] of refMap) {
      if (!node || !node.isConnected) {
        refMap.delete(k);
      }
    }
    while (refMap.size > 512) {
      const oldest = refMap.keys().next();
      if (oldest.done) break;
      refMap.delete(oldest.value);
    }
  }

  function probeStable() {
    const body = document.body;
    const textLen = body && body.textContent ? body.textContent.trim().length : 0;
    const bodyKids = body ? body.childElementCount : 0;
    return stringifyJSON({
      readyState: document.readyState || "",
      url: location.href,
      title: document.title || "",
      bodyKids,
      textLen,
    });
  }

  function readSnapshot(selector, offset, maxChars) {
    if (!document.body && !document.documentElement) return "";
    let root = document.body || document.documentElement;
    let fallbackFullPage = false;
    if (selector) {
      try {
        const found = document.querySelector(selector);
        if (found) root = found;
        else fallbackFullPage = true;
      } catch (_) {
        fallbackFullPage = true;
      }
    }
    const fullText = (root && root.innerText ? root.innerText : "").trim();
    if (document.readyState === "loading" && fullText.length === 0) {
      return "";
    }
    const chars = arrayFrom(fullText);
    const totalChars = chars.length;
    const off = Math.max(0, offset | 0);
    const limit = Math.min(40000, Math.max(1, (maxChars | 0) || 8000));
    const slice = chars.slice(off, off + limit).join("");
    const nextOffset = off + limit < totalChars ? off + limit : 0;

    // 仅清理已脱离 DOM 的旧引用而不整表清空，使多 Agent 协作同一标签页时各自持有的 ref 保持稳定有效。
    pruneRefMap();
    const interactiveSel =
      "a[href],button,input,textarea,select,summary,label[for]," +
      "[role='button'],[role='link'],[role='menuitem'],[role='tab'],[role='checkbox']," +
      "[role='switch'],[role='option'],[role='radio'],[role='combobox']," +
      "[onclick],[contenteditable]:not([contenteditable='false']),[tabindex]:not([tabindex='-1'])";
    const elements = [];
    const seen = new Set();
    function pushElement(el) {
      if (elements.length >= 120 || !el || seen.has(el) || isOverlayEl(el) || !isVisible(el)) return;
      seen.add(el);
      const ref = allocateStableRef(el);
      elements.push({
        index: elements.length,
        ref,
        tag: el.tagName.toLowerCase(),
        role: el.getAttribute("role") || "",
        type: el.getAttribute("type") || "",
        text: (
          el.innerText ||
          el.value ||
          el.getAttribute("aria-label") ||
          el.getAttribute("placeholder") ||
          el.getAttribute("title") ||
          el.getAttribute("alt") ||
          ""
        ).trim().slice(0, 120),
        selector: cssPath(el),
        href: el.getAttribute("href") || "",
        disabled: !!el.disabled,
      });
    }
    const nodes = document.querySelectorAll(interactiveSel);
    for (let i = 0; i < nodes.length && elements.length < 120; i++) {
      pushElement(nodes[i]);
    }
    // 补充扫描具有 cursor:pointer 的可点击自定义控件（跳过已收录元素的子节点与全屏大容器）。
    if (elements.length < 120) {
      const extraNodes = document.querySelectorAll("div,span,li,article,section,tr,td,img,svg,p,h1,h2,h3,h4,dt,dd");
      const maxScan = Math.min(extraNodes.length, 1500);
      for (let i = 0; i < maxScan && elements.length < 120; i++) {
        const el = extraNodes[i];
        if (seen.has(el) || isOverlayEl(el) || !isVisible(el)) continue;
        const cs = window.getComputedStyle(el);
        if (!cs || cs.cursor !== "pointer") continue;
        let hasSeenAncestor = false;
        let p = el.parentElement;
        while (p && p !== document.body && p !== document.documentElement) {
          if (seen.has(p)) {
            hasSeenAncestor = true;
            break;
          }
          p = p.parentElement;
        }
        if (hasSeenAncestor) continue;
        const r = el.getBoundingClientRect();
        if (window.innerWidth > 0 && window.innerHeight > 0 && r.width >= window.innerWidth * 0.9 && r.height >= window.innerHeight * 0.9) {
          continue;
        }
        const label = (
          el.innerText ||
          el.getAttribute("aria-label") ||
          el.getAttribute("title") ||
          el.getAttribute("alt") ||
          ""
        ).trim();
        if (!label && (r.width > 120 || r.height > 120)) continue;
        pushElement(el);
      }
    }
    return stringifyJSON({
      url: location.href,
      title: document.title || "",
      text: slice,
      totalChars,
      offset: off,
      nextOffset,
      fallbackFullPage,
      viewportWidth: Math.round(window.innerWidth || 0),
      viewportHeight: Math.round(window.innerHeight || 0),
      elements,
      dialogs: drainDialogs(),
      wallSignals: collectWallSignals(),
    });
  }

  function performAct(req) {
    const out = withPassthrough(() => performActInner(req));
    const dialogs = drainDialogs();
    if (dialogs.length > 0) {
      out.dialogs = dialogs;
    }
    return stringifyJSON(out);
  }

  function performActInner(req) {
    const action = (req && req.action) || "";
    const reqLabel = (req && req.label ? String(req.label) : "").trim();
    if (action === "click" || action === "hover" || action === "type" || action === "move") {
      const res = resolvePointTarget(req.selector, req.x, req.y, req.ref);
      if (res.err) {
        if (action === "move" && !req.selector && !req.ref) {
          const mx = req.x || 0, my = req.y || 0;
          moveVirtualCursor(mx, my, reqLabel || "移动", {});
          return { ok: true, message: "moved to " + mx + "," + my };
        }
        return { ok: false, message: res.err };
      }
      const { el, cx, cy, rect } = res;
      const targetText = reqLabel || elementReadableText(el);
      if (action === "click") {
        const hit = document.elementFromPoint(cx, cy);
        if (hit && !isOverlayEl(hit) && hit !== el && !el.contains(hit) && !hit.contains(el)) {
          return {
            ok: false,
            occluded: true,
            occludedBy: hit.tagName.toLowerCase() + (hit.className ? "." + String(hit.className).trim().split(/\s+/).join(".") : ""),
            occludedSelector: cssPath(hit),
          };
        }
        moveVirtualCursor(cx, cy, targetText ? "点击 " + targetText : "点击", { press: true, ripple: true });
        dispatchPointerAndMouse(el, ["pointerover", "pointerenter", "pointermove", "mouseover", "mouseenter", "mousemove", "pointerdown", "mousedown"], cx, cy, 1);
        el.focus && el.focus();
        dispatchPointerAndMouse(el, ["pointerup", "mouseup"], cx, cy, 0);
        const submitBtn = el.closest && el.closest("button,input[type='submit']");
        const mayNavigate = !!(
          (el.closest && el.closest("a[href]")) ||
          (submitBtn && submitBtn.type === "submit" && !!submitBtn.form)
        );
        el.click();
        return { ok: true, message: "clicked " + cssPath(el), targetText, mayNavigate };
      }
      if (action === "hover" || action === "move") {
        moveVirtualCursor(cx, cy, targetText || (action === "hover" ? "悬停" : "移动"), {});
        dispatchPointerAndMouse(el, ["pointerover", "pointerenter", "pointermove", "mouseover", "mouseenter", "mousemove"], cx, cy, 0);
        return { ok: true, message: (action === "hover" ? "hovered " : "moved to ") + cssPath(el), targetText };
      }
      if (action === "type") {
        const sensitive = isSensitiveField(el, req);
        moveVirtualCursor(cx, cy, sensitive ? "输入敏感内容" : (targetText ? "填写 " + targetText : "输入"), { press: true, ripple: true });
        dispatchPointerAndMouse(el, ["pointerdown", "mousedown", "pointerup", "mouseup"], cx, cy, 0);
        el.focus && el.focus();
        setNativeInputValue(el, req.text ?? "");
        return { ok: true, message: "typed into " + cssPath(el), targetText: sensitive ? "" : targetText };
      }
    }
    if (action === "drag") {
      const start = resolvePointTarget(req.selector, req.x, req.y, req.ref);
      if (start.err) return { ok: false, message: "drag start: " + start.err };
      let tx = req.toX || 0, ty = req.toY || 0, endEl = null, endRect = null;
      if (req.toRef || req.toSelector) {
        const endRes = resolvePointTarget(req.toSelector, 0, 0, req.toRef);
        if (endRes.err) return { ok: false, message: "drag target: " + endRes.err };
        tx = endRes.cx;
        ty = endRes.cy;
        endEl = endRes.el;
        endRect = endRes.rect;
      } else {
        endEl = document.elementFromPoint(tx, ty) || document.body;
      }
      const targetText = reqLabel || elementReadableText(start.el);
      moveVirtualCursor(start.cx, start.cy, targetText ? "拖拽 " + targetText : "拖拽", { press: true });
      dispatchPointerAndMouse(start.el, ["pointerdown", "mousedown"], start.cx, start.cy, 1);
      try {
        start.el.dispatchEvent(new DragEvent("dragstart", { bubbles: true, cancelable: true, clientX: start.cx, clientY: start.cy }));
      } catch (_) {}
      const steps = 6;
      for (let i = 1; i <= steps; i++) {
        const px = Math.round(start.cx + ((tx - start.cx) * i) / steps);
        const py = Math.round(start.cy + ((ty - start.cy) * i) / steps);
        dispatchPointerAndMouse(document.elementFromPoint(px, py) || start.el, ["pointermove", "mousemove"], px, py, 1);
      }
      moveVirtualCursor(tx, ty, targetText ? "松开 " + targetText : "完成拖拽", { ripple: true });
      if (endEl) {
        try {
          endEl.dispatchEvent(new DragEvent("dragover", { bubbles: true, cancelable: true, clientX: tx, clientY: ty }));
          endEl.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, clientX: tx, clientY: ty }));
        } catch (_) {}
        dispatchPointerAndMouse(endEl, ["pointerup", "mouseup"], tx, ty, 0);
      }
      try {
        start.el.dispatchEvent(new DragEvent("dragend", { bubbles: true, cancelable: true, clientX: tx, clientY: ty }));
      } catch (_) {}
      return { ok: true, message: "dragged to " + tx + "," + ty, targetText };
    }
    if (action === "scroll") {
      const dx = req.dx || 0;
      const dy = req.dy || 0;
      const ov = getOverlay();
      if (ov && window.innerWidth > 0 && window.innerHeight > 0) {
        const pos = ov.cursorPos();
        const cx = pos.placed ? pos.x : Math.round(window.innerWidth * 0.5);
        const cy = pos.placed ? pos.y : Math.round(window.innerHeight * 0.5);
        moveVirtualCursor(cx, cy, dy < 0 ? "向上滚动" : "向下滚动", {});
      }
      window.scrollBy(dx, dy);
      return { ok: true, message: "scrolled" };
    }
    if (action === "press") {
      const target = document.activeElement || document.body;
      const key = req.key || "Enter";
      const code = key.length === 1 ? "Key" + key.toUpperCase() : key;
      const keyEvt = { key, code, bubbles: true, cancelable: true };
      const downOk = target.dispatchEvent(new KeyboardEvent("keydown", keyEvt));
      if (key.length === 1 || key === "Enter") {
        target.dispatchEvent(new KeyboardEvent("keypress", keyEvt));
      }
      let mayNavigate = false;
      if (downOk && key === "Enter" && target && target.form) {
        mayNavigate = true;
        try {
          if (typeof target.form.requestSubmit === "function") target.form.requestSubmit();
          else target.form.submit();
        } catch (_) {}
      } else if (downOk && key === "Escape" && target && typeof target.blur === "function") {
        target.blur();
      }
      target.dispatchEvent(new KeyboardEvent("keyup", keyEvt));
      return { ok: true, message: "pressed " + key, mayNavigate };
    }
    if (action === "wait_for") {
      const state = (req.state || "visible").toLowerCase();
      let selMatched = true;
      if (req.ref || req.selector) {
        const found = req.ref ? resolveRef(req.ref) : document.querySelector(req.selector);
        if (state === "attached") selMatched = !!found;
        else if (state === "detached") selMatched = !found;
        else if (state === "hidden") selMatched = !found || !isVisible(found);
        else selMatched = !!found && isVisible(found);
      }
      let textMatched = true;
      if (req.text) {
        const bodyText = (document.body && document.body.innerText) || "";
        const hasText = bodyText.includes(String(req.text));
        textMatched = state === "hidden" || state === "detached" ? !hasText : hasText;
      }
      if (selMatched && textMatched) {
        return { ok: true, message: "condition satisfied" };
      }
      return { ok: false, message: "waiting for condition (" + (req.ref || req.selector || req.text || state) + ")" };
    }
    if (action === "eval") {
      if (!agentMode) {
        return { ok: false, message: "eval disabled outside approved agent mode" };
      }
      try {
        const val = (0, eval)(String(req.script || ""));
        return { ok: true, value: val };
      } catch (err) {
        return { ok: false, message: String(err) };
      }
    }
    return { ok: false, message: "unsupported action: " + action };
  }

  function compactInspectLabel(el) {
    if (!el || !el.tagName) return "";
    let out = el.tagName.toLowerCase();
    if (el.id) {
      out += "#" + String(el.id).trim().slice(0, 24);
      return out;
    }
    if (typeof el.className === "string" && el.className.trim()) {
      const cls = el.className.trim().split(/\s+/).filter(Boolean).slice(0, 2);
      if (cls.length) out += "." + cls.join(".");
    }
    return out.slice(0, 36);
  }
  function onInspectMove(e) {
    if (!inspectMode) return;
    const el = document.elementFromPoint(e.clientX, e.clientY);
    if (!el || isOverlayEl(el)) return;
    const r = el.getBoundingClientRect();
    const ov = getOverlay();
    if (ov && typeof ov.inspectHover === "function") {
      ov.inspectHover(r, compactInspectLabel(el), `${Math.round(r.width)}×${Math.round(r.height)}`);
    }
  }
  function setInspect(on, keepPulse) {
    inspectMode = !!on;
    const ov = getOverlay();
    if (!keepPulse && ov && typeof ov.inspectClear === "function") {
      ov.inspectClear();
    }
    if (inspectMode) {
      lastInspect = null;
      document.addEventListener("mousemove", onInspectMove, true);
      document.addEventListener("click", onInspectClick, true);
    } else {
      document.removeEventListener("mousemove", onInspectMove, true);
      document.removeEventListener("click", onInspectClick, true);
    }
  }
  function onInspectClick(e) {
    if (!inspectMode) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    const el = document.elementFromPoint(e.clientX, e.clientY);
    if (!el || isOverlayEl(el)) return;
    const cs = window.getComputedStyle(el);
    const r = el.getBoundingClientRect();
    const ov = getOverlay();
    if (ov && typeof ov.inspectPickPulse === "function") {
      ov.inspectPickPulse(r);
    }
    lastInspect = {
      url: location.href,
      title: document.title || "",
      selector: cssPath(el),
      tag: el.tagName.toLowerCase(),
      text: (el.innerText || "").trim().slice(0, 300),
      outerHTML: (el.outerHTML || "").slice(0, 1200),
      styles: {
        display: cs.display,
        color: cs.color,
        backgroundColor: cs.backgroundColor,
        fontSize: cs.fontSize,
        fontFamily: cs.fontFamily,
        padding: cs.padding,
        margin: cs.margin,
        width: Math.round(r.width) + "px",
        height: Math.round(r.height) + "px",
      },
    };
    setInspect(false, true);
  }
  function popInspect() {
    if (!lastInspect) return "";
    const out = stringifyJSON(lastInspect);
    lastInspect = null;
    return out;
  }

  // 顶层帧 SPA 路由变更监听：拦截 history.pushState / replaceState 与 popstate / hashchange，
  // 轻量防抖并去重后记录与上报最新 location.href 与 document.title，避免单页应用登录后地址栏滞留旧路径。
  const isTopFrame = (() => {
    try {
      return window === window.top;
    } catch (_) {
      return false;
    }
  })();
  let routeSeq = 0;
  let routeTimer = 0;
  let lastRouteState = { url: "", title: "", seq: 0 };

  function isBlankRouteURL(raw) {
    const low = String(raw || "").trim().toLowerCase();
    return low === "" || low === "about:blank" || low === "about:srcdoc";
  }

  function flushRouteChange() {
    routeTimer = 0;
    if (!isTopFrame) return;
    let href = "";
    let title = "";
    try {
      href = String((window.location && window.location.href) || "").trim();
      title = String(document.title || "").trim();
    } catch (_) {
      return;
    }
    if (isBlankRouteURL(href)) return;
    if (href === lastRouteState.url && title === lastRouteState.title) return;
    routeSeq++;
    lastRouteState = { url: href, title, seq: routeSeq };
    const payload = stringifyJSON(lastRouteState);
    try {
      if (typeof window.__plumeReportRoute === "function") {
        window.__plumeReportRoute(payload);
      }
    } catch (_) {}
  }

  function scheduleRouteChange() {
    if (!isTopFrame) return;
    if (routeTimer) {
      clearTimeout(routeTimer);
    }
    routeTimer = setTimeout(flushRouteChange, 40);
  }

  if (isTopFrame) {
    try {
      const hist = window.history;
      if (hist) {
        if (typeof hist.pushState === "function") {
          const origPushState = hist.pushState;
          hist.pushState = function (...args) {
            const ret = origPushState.apply(this, args);
            scheduleRouteChange();
            return ret;
          };
        }
        if (typeof hist.replaceState === "function") {
          const origReplaceState = hist.replaceState;
          hist.replaceState = function (...args) {
            const ret = origReplaceState.apply(this, args);
            scheduleRouteChange();
            return ret;
          };
        }
      }
    } catch (_) {}
    try {
      window.addEventListener("popstate", scheduleRouteChange, true);
      window.addEventListener("hashchange", scheduleRouteChange, true);
    } catch (_) {}
    flushRouteChange();
  }

  function readRouteState() {
    if (isTopFrame) {
      try {
        const href = String((window.location && window.location.href) || "").trim();
        const title = String(document.title || "").trim();
        if (!isBlankRouteURL(href) && (href !== lastRouteState.url || title !== lastRouteState.title)) {
          routeSeq++;
          lastRouteState = { url: href, title, seq: routeSeq };
        }
      } catch (_) {}
    }
    return stringifyJSON(lastRouteState);
  }

  lockBridgeProp("__plumeBrowserSetMode", setBrowserMode);
  lockBridgeProp("__plumeProbeStable", probeStable);
  lockBridgeProp("__plumeReadSnapshot", readSnapshot);
  lockBridgeProp("__plumeReadRouteState", readRouteState);
  lockBridgeProp("__plumeAct", performAct);
  lockBridgeProp("__plumeSetInspect", setInspect);
  lockBridgeProp("__plumePopInspect", popInspect);
  lockBridgeProp("__plumeDrainDialogs", function () { return stringifyJSON(drainDialogs()); });
})();
