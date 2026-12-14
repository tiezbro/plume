(() => {
  if (window.__plumeOverlayInstalled) return;

  const defineProp = Object.defineProperty;
  function lockProp(name, value) {
    try {
      defineProp(window, name, {
        value,
        writable: false,
        configurable: false,
        enumerable: false,
      });
    } catch (_) {}
  }

  lockProp("__plumeOverlayInstalled", true);

  const isTopFrame = (() => {
    try {
      return window === window.top;
    } catch (_) {
      return false;
    }
  })();

  let lockState = {
    locked: false,
    phase: "",
    actionLabel: "",
    stepIndex: 0,
    stepTotal: 0,
    thinkingLabel: "",
  };
  let internalDepth = 0;
  let hostEl = null;
  let shadow = null;
  let rootLayer = null;
  let shieldEl = null;
  let cursorEl = null;
  let pillEl = null;
  let inspectBoxEl = null;
  let inspectTagEl = null;
  let inspectNameEl = null;
  let inspectDimEl = null;

  let cursorX = 0;
  let cursorY = 0;
  let cursorPlaced = false;
  let curMode = "acting";
  let lastActionText = "";
  let thinkingStartMs = 0;
  let thinkingTickTimer = 0;
  let autoThinkTimer = 0;
  let pressTimer = 0;
  let hideCursorTimer = 0;
  let inspectPulseTimer = 0;
  let moveRafId = 0;

  function prefersReducedMotion() {
    try {
      return !!(window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches);
    } catch (_) {
      return false;
    }
  }

  function defaultThinkingWord() {
    if (lockState.thinkingLabel) return lockState.thinkingLabel;
    try {
      const lang = String(
        (navigator && navigator.language) ||
          (document.documentElement && document.documentElement.lang) ||
          ""
      ).toLowerCase();
      if (lang.startsWith("zh")) return "思考中";
    } catch (_) {}
    return "Thinking";
  }

  function parseCssAlphaLuma(bg) {
    if (!bg || bg === "transparent" || bg === "rgba(0, 0, 0, 0)") return null;
    const m = bg.match(/rgba?\(\s*([\d.]+)\s*,\s*([\d.]+)\s*,\s*([\d.]+)(?:\s*,\s*([\d.]+))?\s*\)/i);
    if (!m) return null;
    const a = m[4] === undefined ? 1 : parseFloat(m[4]);
    if (!Number.isFinite(a) || a < 0.15) return null;
    const r = parseFloat(m[1]) || 0;
    const g = parseFloat(m[2]) || 0;
    const b = parseFloat(m[3]) || 0;
    return (0.299 * r + 0.587 * g + 0.114 * b) / 255;
  }

  function detectPageDark() {
    try {
      if (typeof window.getComputedStyle !== "function") return false;
      const targets = [document.body, document.documentElement];
      for (let i = 0; i < targets.length; i++) {
        const el = targets[i];
        if (!el) continue;
        const luma = parseCssAlphaLuma(window.getComputedStyle(el).backgroundColor);
        if (luma !== null) return luma < 0.42;
      }
    } catch (_) {}
    return false;
  }

  function syncPageTone() {
    if (!rootLayer) return;
    rootLayer.classList.toggle("dark-page", detectPageDark());
  }

  function ensureOverlayDOM() {
    if (!isTopFrame) return false;
    const root = document.documentElement;
    if (!root) return false;
    if (hostEl && hostEl.isConnected && shadow && rootLayer) return true;

    hostEl = document.createElement("div");
    hostEl.setAttribute("data-plume-agent-overlay", "1");
    hostEl.style.cssText =
      "position:fixed;inset:0;width:0;height:0;pointer-events:none;z-index:2147483647;contain:layout style;";
    shadow = hostEl.attachShadow({ mode: "closed" });

    const style = document.createElement("style");
    style.textContent = `
      :host { all: initial; }
      .plume-root {
        position: fixed;
        inset: 0;
        pointer-events: none;
        --plume-arrow-fill: #111216;
        --plume-arrow-stroke: #ffffff;
        --plume-arrow-shadow: drop-shadow(0 1.5px 3.5px rgba(0, 0, 0, 0.24));
        --plume-dot-color: #2b2c30;
        --plume-pill-bg: #1a1a1e;
        --plume-pill-border: #2c2c32;
        --plume-pill-fg: #d4d4da;
        --plume-pill-shadow: 0 4px 12px rgba(0, 0, 0, 0.26);
        --plume-inspect-tag-bg: rgba(24, 24, 28, 0.94);
        --plume-inspect-tag-fg: #f4f4f6;
        --plume-inspect-tag-dim: #a1a1aa;
        --plume-inspect-tag-border: rgba(255, 255, 255, 0.12);
      }
      .plume-root.dark-page {
        --plume-arrow-fill: #e2e2e6;
        --plume-arrow-stroke: rgba(16, 16, 18, 0.78);
        --plume-arrow-shadow: drop-shadow(0 1.5px 4px rgba(0, 0, 0, 0.60));
        --plume-dot-color: #e2e2e6;
        --plume-pill-bg: #f1f1f4;
        --plume-pill-border: #d2d2d8;
        --plume-pill-fg: #2b2b30;
        --plume-pill-shadow: 0 4px 14px rgba(0, 0, 0, 0.48);
        --plume-inspect-tag-bg: rgba(241, 241, 244, 0.96);
        --plume-inspect-tag-fg: #18181b;
        --plume-inspect-tag-dim: #52525b;
        --plume-inspect-tag-border: rgba(24, 24, 27, 0.14);
      }
      .plume-shield {
        position: fixed;
        inset: 0;
        pointer-events: none;
        background: transparent;
        cursor: default;
        z-index: 1;
      }
      .plume-shield.locked {
        pointer-events: auto;
      }
      .plume-cursor {
        position: fixed;
        left: 0;
        top: 0;
        pointer-events: none;
        z-index: 6;
        opacity: 0;
        visibility: hidden;
        transform: translate3d(-80px, -80px, 0);
        transition: opacity 180ms ease, visibility 0s linear 180ms;
        will-change: auto;
      }
      .plume-cursor.visible {
        opacity: 1;
        visibility: visible;
        transition: opacity 180ms ease, visibility 0s;
        will-change: transform, opacity;
      }
      .plume-cursor-anchor {
        position: relative;
        width: 0;
        height: 0;
      }
      .plume-arrow-wrap {
        position: absolute;
        left: -3px;
        top: -2px;
        width: 18px;
        height: 20px;
        transform-origin: 3px 2px;
        opacity: 1;
        transform: scale(1);
        transition: opacity 150ms ease, transform 180ms cubic-bezier(0.22, 1, 0.36, 1);
      }
      .plume-cursor.thinking .plume-arrow-wrap {
        opacity: 0;
        visibility: hidden;
        transform: scale(0.72);
      }
      .plume-cursor.pressing .plume-arrow-wrap {
        transform: scale(0.60);
      }
      .plume-cursor-svg {
        display: block;
        width: 18px;
        height: 20px;
        overflow: visible;
        filter: var(--plume-arrow-shadow);
      }
      .plume-arrow-path {
        fill: var(--plume-arrow-fill);
        stroke: var(--plume-arrow-stroke);
        stroke-width: 1.65;
        stroke-linejoin: round;
        stroke-linecap: round;
        paint-order: stroke fill;
      }
      .plume-thinking-dots {
        position: absolute;
        left: -7px;
        top: -7px;
        width: 14px;
        height: 14px;
        display: grid;
        grid-template-columns: 5px 5px;
        grid-template-rows: 5px 5px;
        gap: 4px;
        opacity: 0;
        visibility: hidden;
        transform: scale(0.74);
        transition: opacity 160ms ease, transform 180ms cubic-bezier(0.22, 1, 0.36, 1), visibility 0s linear 160ms;
      }
      .plume-cursor.thinking .plume-thinking-dots {
        opacity: 1;
        visibility: visible;
        transform: scale(1);
        transition: opacity 160ms ease, transform 180ms cubic-bezier(0.22, 1, 0.36, 1), visibility 0s;
      }
      .plume-thinking-dot {
        width: 5px;
        height: 5px;
        border-radius: 50%;
        background: var(--plume-dot-color);
        box-shadow: 0 1px 2px rgba(0, 0, 0, 0.14);
        animation: none;
      }
      .plume-cursor.visible.thinking .plume-thinking-dot {
        animation: plumeDotPulse 1.32s ease-in-out infinite;
      }
      .plume-cursor.visible.thinking .plume-thinking-dot:nth-child(2) { animation-delay: 0.22s; }
      .plume-cursor.visible.thinking .plume-thinking-dot:nth-child(4) { animation-delay: 0.44s; }
      .plume-cursor.visible.thinking .plume-thinking-dot:nth-child(3) { animation-delay: 0.66s; }
      @keyframes plumeDotPulse {
        0%, 100% { opacity: 0.24; transform: scale(0.86); }
        45% { opacity: 1; transform: scale(1.04); }
      }
      .plume-cursor-pill {
        position: absolute;
        left: 18px;
        top: 8px;
        transform: translateY(-50%);
        height: 22px;
        max-width: 260px;
        padding: 0 11px;
        border-radius: 9999px;
        background: var(--plume-pill-bg);
        border: 1px solid var(--plume-pill-border);
        color: var(--plume-pill-fg);
        box-shadow: var(--plume-pill-shadow);
        font: 500 11.5px/22px -apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC", "Segoe UI", sans-serif;
        letter-spacing: 0.01em;
        white-space: nowrap;
        overflow: hidden;
        text-overflow: ellipsis;
        opacity: 1;
        transition: opacity 140ms ease, background 160ms ease, color 160ms ease, border-color 160ms ease;
      }
      .plume-cursor.thinking .plume-cursor-pill {
        top: 0;
        left: 14px;
      }
      .plume-cursor.flip-left .plume-cursor-pill {
        left: auto;
        right: 12px;
      }
      .plume-cursor.thinking.flip-left .plume-cursor-pill {
        left: auto;
        right: 14px;
      }
      .plume-cursor-pill.empty {
        opacity: 0;
      }
      .plume-ripple {
        position: fixed;
        width: 64px;
        height: 64px;
        margin-left: -32px;
        margin-top: -32px;
        border-radius: 50%;
        box-sizing: border-box;
        padding: 3px;
        border: 1.75px solid rgba(63, 112, 245, 0.68);
        background: rgba(68, 114, 246, 0.22);
        background-clip: content-box;
        box-shadow: 0 0 0 3px rgba(68, 114, 246, 0.14), 0 0 12px rgba(68, 114, 246, 0.18);
        pointer-events: none;
        z-index: 5;
        transform: scale(0.30);
        opacity: 0.96;
        transition: transform 480ms cubic-bezier(0.16, 1, 0.3, 1), opacity 480ms ease-out;
      }
      .plume-inspect-box.snap,
      .plume-inspect-tag.snap {
        transition: opacity 120ms ease !important;
      }
      .plume-inspect-box {
        position: fixed;
        left: 0;
        top: 0;
        width: 0;
        height: 0;
        box-sizing: border-box;
        pointer-events: none;
        z-index: 4;
        border-radius: 6px;
        border: 1.5px solid rgba(59, 130, 246, 0.88);
        background: rgba(59, 130, 246, 0.08);
        box-shadow: 0 0 0 2px rgba(59, 130, 246, 0.12);
        opacity: 0;
        visibility: hidden;
        transition:
          left 95ms cubic-bezier(0.22, 1, 0.36, 1),
          top 95ms cubic-bezier(0.22, 1, 0.36, 1),
          width 95ms cubic-bezier(0.22, 1, 0.36, 1),
          height 95ms cubic-bezier(0.22, 1, 0.36, 1),
          opacity 130ms ease,
          transform 180ms cubic-bezier(0.22, 1, 0.36, 1),
          background 150ms ease,
          visibility 0s linear 130ms;
      }
      .plume-inspect-box.visible {
        opacity: 1;
        visibility: visible;
        transition:
          left 95ms cubic-bezier(0.22, 1, 0.36, 1),
          top 95ms cubic-bezier(0.22, 1, 0.36, 1),
          width 95ms cubic-bezier(0.22, 1, 0.36, 1),
          height 95ms cubic-bezier(0.22, 1, 0.36, 1),
          opacity 130ms ease,
          transform 180ms cubic-bezier(0.22, 1, 0.36, 1),
          background 150ms ease,
          visibility 0s;
      }
      .plume-inspect-box.picked {
        background: rgba(59, 130, 246, 0.18);
        transform: scale(1.015);
      }
      .plume-inspect-tag {
        position: fixed;
        left: 0;
        top: 0;
        pointer-events: none;
        z-index: 5;
        display: inline-flex;
        align-items: center;
        gap: 6px;
        height: 20px;
        max-width: 260px;
        padding: 0 7px;
        border-radius: 6px;
        background: var(--plume-inspect-tag-bg);
        border: 1px solid var(--plume-inspect-tag-border);
        box-shadow: 0 3px 10px rgba(0, 0, 0, 0.20);
        font: 500 11px/20px ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
        white-space: nowrap;
        overflow: hidden;
        opacity: 0;
        visibility: hidden;
        transition:
          left 95ms cubic-bezier(0.22, 1, 0.36, 1),
          top 95ms cubic-bezier(0.22, 1, 0.36, 1),
          opacity 130ms ease,
          visibility 0s linear 130ms;
      }
      .plume-inspect-tag.visible {
        opacity: 1;
        visibility: visible;
        transition:
          left 95ms cubic-bezier(0.22, 1, 0.36, 1),
          top 95ms cubic-bezier(0.22, 1, 0.36, 1),
          opacity 130ms ease,
          visibility 0s;
      }
      .plume-inspect-name {
        color: var(--plume-inspect-tag-fg);
        overflow: hidden;
        text-overflow: ellipsis;
      }
      .plume-inspect-dim {
        color: var(--plume-inspect-tag-dim);
        flex-shrink: 0;
      }
      @media (prefers-reduced-motion: reduce) {
        .plume-thinking-dot,
        .plume-cursor.visible.thinking .plume-thinking-dot { animation: none; opacity: 0.8; }
        .plume-arrow-wrap, .plume-thinking-dots, .plume-inspect-box, .plume-inspect-tag { transition: opacity 90ms ease; }
      }
    `;
    shadow.appendChild(style);

    rootLayer = document.createElement("div");
    rootLayer.className = "plume-root";

    shieldEl = document.createElement("div");
    shieldEl.className = "plume-shield";
    rootLayer.appendChild(shieldEl);

    inspectBoxEl = document.createElement("div");
    inspectBoxEl.className = "plume-inspect-box";
    rootLayer.appendChild(inspectBoxEl);

    inspectTagEl = document.createElement("div");
    inspectTagEl.className = "plume-inspect-tag";
    inspectNameEl = document.createElement("span");
    inspectNameEl.className = "plume-inspect-name";
    inspectDimEl = document.createElement("span");
    inspectDimEl.className = "plume-inspect-dim";
    inspectTagEl.appendChild(inspectNameEl);
    inspectTagEl.appendChild(inspectDimEl);
    rootLayer.appendChild(inspectTagEl);

    cursorEl = document.createElement("div");
    cursorEl.className = "plume-cursor";
    const anchor = document.createElement("div");
    anchor.className = "plume-cursor-anchor";

    const arrowWrap = document.createElement("div");
    arrowWrap.className = "plume-arrow-wrap";
    arrowWrap.innerHTML =
      '<svg class="plume-cursor-svg" viewBox="0 0 20 22" fill="none">' +
      '<path class="plume-arrow-path" d="M 3.2 2.4 C 3.2 1.5 4.2 1.0 5.0 1.5 L 16.6 9.1 C 17.5 9.7 17.2 11.0 16.2 11.3 L 11.2 12.5 C 10.6 12.7 10.1 13.1 9.8 13.6 L 7.4 17.7 C 6.9 18.6 5.5 18.4 5.3 17.3 L 3.2 2.4 Z"/>' +
      "</svg>";
    anchor.appendChild(arrowWrap);

    const dots = document.createElement("div");
    dots.className = "plume-thinking-dots";
    for (let i = 0; i < 4; i++) {
      const d = document.createElement("span");
      d.className = "plume-thinking-dot";
      dots.appendChild(d);
    }
    anchor.appendChild(dots);

    pillEl = document.createElement("div");
    pillEl.className = "plume-cursor-pill empty";
    anchor.appendChild(pillEl);

    cursorEl.appendChild(anchor);
    rootLayer.appendChild(cursorEl);
    shadow.appendChild(rootLayer);
    root.appendChild(hostEl);
    syncPageTone();
    return true;
  }

  function estimatePillWidth(text) {
    if (!text) return 0;
    if (pillEl && pillEl.offsetWidth > 0) {
      return Math.min(260, pillEl.offsetWidth);
    }
    let px = 24;
    for (let i = 0; i < text.length; i++) {
      px += text.charCodeAt(i) > 127 ? 12 : 7;
    }
    return Math.min(260, px);
  }

  function updatePillFlip(x) {
    if (!cursorEl || !pillEl) return;
    const vw = window.innerWidth || 0;
    if (vw <= 0) return;
    const pillW = estimatePillWidth(pillEl.textContent || "");
    const shouldFlip = vw - x < pillW + 30 && x > pillW + 24;
    cursorEl.classList.toggle("flip-left", shouldFlip);
  }

  function setPillText(text) {
    if (!pillEl) return;
    const trimmed = String(text || "").trim();
    pillEl.textContent = trimmed;
    pillEl.classList.toggle("empty", trimmed.length === 0);
    updatePillFlip(cursorX);
  }

  function stopThinkingTicker() {
    if (thinkingTickTimer) {
      clearInterval(thinkingTickTimer);
      thinkingTickTimer = 0;
    }
    if (autoThinkTimer) {
      clearTimeout(autoThinkTimer);
      autoThinkTimer = 0;
    }
  }

  function renderThinkingText() {
    const elapsed = Math.max(1, Math.floor((Date.now() - thinkingStartMs) / 1000) + 1);
    setPillText(`${defaultThinkingWord()} (${elapsed}s)…`);
  }

  function setCursorMode(mode, actionText) {
    if (!ensureOverlayDOM()) return;
    syncPageTone();
    if (mode === "thinking") {
      if (curMode !== "thinking") {
        curMode = "thinking";
        thinkingStartMs = Date.now();
      }
      cursorEl.classList.add("thinking");
      renderThinkingText();
      if (!thinkingTickTimer) {
        thinkingTickTimer = setInterval(() => {
          if (!lockState.locked || curMode !== "thinking") {
            stopThinkingTicker();
            return;
          }
          renderThinkingText();
        }, 1000);
      }
      return;
    }
    stopThinkingTicker();
    curMode = "acting";
    cursorEl.classList.remove("thinking");
    if (typeof actionText === "string" && actionText.trim()) {
      lastActionText = actionText.trim();
    }
    setPillText(lastActionText);
  }

  function scheduleAutoThinking() {
    if (autoThinkTimer) clearTimeout(autoThinkTimer);
    if (!lockState.locked) return;
    autoThinkTimer = setTimeout(() => {
      autoThinkTimer = 0;
      if (lockState.locked && curMode === "acting") {
        setCursorMode("thinking");
      }
    }, 850);
  }

  function placeCursorImmediate(x, y) {
    cursorX = x;
    cursorY = y;
    cursorPlaced = true;
    if (cursorEl) {
      cursorEl.style.transform = `translate3d(${x}px, ${y}px, 0)`;
    }
    updatePillFlip(x);
  }

  function clampCoord(val, maxVal, pad) {
    const p = pad || 12;
    if (!Number.isFinite(val)) return p;
    if (maxVal <= p * 2) return Math.max(2, Math.round(val));
    return Math.max(p, Math.min(Math.round(maxVal - p), Math.round(val)));
  }

  function easeHuman(t) {
    return t < 0.5 ? 2 * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2;
  }

  function animateCursorTo(tx, ty, onArrive) {
    if (moveRafId && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(moveRafId);
      moveRafId = 0;
    }
    if (!cursorPlaced || prefersReducedMotion() || typeof requestAnimationFrame !== "function") {
      placeCursorImmediate(tx, ty);
      if (typeof onArrive === "function") onArrive(tx, ty);
      return;
    }
    const sx = cursorX;
    const sy = cursorY;
    const dx = tx - sx;
    const dy = ty - sy;
    const dist = Math.hypot(dx, dy);
    if (dist < 4) {
      placeCursorImmediate(tx, ty);
      if (typeof onArrive === "function") onArrive(tx, ty);
      return;
    }
    // 轻微自然弧度，无任何轨迹划线，使移动更接近人手推动鼠标的柔和曲线。
    const nx = -dy / dist;
    const ny = dx / dist;
    const bend = Math.min(20, dist * 0.08) * (dx >= 0 ? -1 : 1);
    const cx = (sx + tx) / 2 + nx * bend;
    const cy = (sy + ty) / 2 + ny * bend;
    const dur = Math.max(140, Math.min(300, 110 + dist * 0.32));
    let startTs = 0;
    // 立即记录目标逻辑坐标，保证同步读取 cursorPos 准确无漂移。
    cursorX = tx;
    cursorY = ty;
    cursorPlaced = true;

    function step(nowTs) {
      const ts = typeof nowTs === "number" && Number.isFinite(nowTs) ? nowTs : Date.now();
      if (!startTs) startTs = ts;
      const elapsed = Math.max(0, ts - startTs);
      const raw = Math.min(1, elapsed / dur);
      const t = easeHuman(raw);
      const inv = 1 - t;
      const x = inv * inv * sx + 2 * inv * t * cx + t * t * tx;
      const y = inv * inv * sy + 2 * inv * t * cy + t * t * ty;
      if (cursorEl) {
        cursorEl.style.transform = `translate3d(${x.toFixed(1)}px, ${y.toFixed(1)}px, 0)`;
      }
      updatePillFlip(x);
      if (raw < 1) {
        moveRafId = requestAnimationFrame(step);
      } else {
        moveRafId = 0;
        placeCursorImmediate(tx, ty);
        if (typeof onArrive === "function") onArrive(tx, ty);
      }
    }
    moveRafId = requestAnimationFrame(step);
  }

  function stopCursorMotion() {
    if (moveRafId && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(moveRafId);
      moveRafId = 0;
    }
    if (pressTimer) {
      clearTimeout(pressTimer);
      pressTimer = 0;
    }
  }

  function applyLockVisuals() {
    const on = !!lockState.locked;
    // 解锁态且从未挂载遮罩时无需懒建 Shadow DOM，避免空页长期挂出无用覆盖层。
    if (!on && !hostEl) {
      stopThinkingTicker();
      stopCursorMotion();
      curMode = "acting";
      return;
    }
    if (!ensureOverlayDOM()) return;
    syncPageTone();
    shieldEl.classList.toggle("locked", on);
    if (on) {
      if (hideCursorTimer) {
        clearTimeout(hideCursorTimer);
        hideCursorTimer = 0;
      }
      if (!cursorPlaced && window.innerWidth > 0 && window.innerHeight > 0) {
        const initX = clampCoord(window.innerWidth * 0.52, window.innerWidth, 24);
        const initY = clampCoord(window.innerHeight * 0.28, window.innerHeight, 24);
        placeCursorImmediate(initX, initY);
      }
      if (cursorPlaced) {
        cursorEl.classList.add("visible");
      }
      if (lockState.phase === "thinking") {
        setCursorMode("thinking");
      } else {
        setCursorMode("acting", lockState.actionLabel || lastActionText);
        scheduleAutoThinking();
      }
    } else {
      const wasThinking = curMode === "thinking";
      stopThinkingTicker();
      curMode = "acting";
      if (hideCursorTimer) clearTimeout(hideCursorTimer);
      // 思考态解锁立即摘除 visible，第一时间停掉 plumeDotPulse 动画并平滑淡出（保留 thinking 类至淡出完成，避免闪回箭头）。
      if (wasThinking) {
        cursorEl.classList.remove("visible");
      }
      hideCursorTimer = setTimeout(() => {
        hideCursorTimer = 0;
        if (!lockState.locked && cursorEl) {
          stopCursorMotion();
          cursorEl.classList.remove("visible");
          cursorEl.classList.remove("thinking");
          cursorEl.classList.remove("pressing");
        }
      }, 220);
    }
  }

  function setAgentLock(next) {
    lockState = {
      locked: !!(next && next.locked),
      phase: (next && next.phase) || "",
      actionLabel: (next && next.actionLabel) || "",
      stepIndex: (next && next.stepIndex) | 0,
      stepTotal: (next && next.stepTotal) | 0,
      thinkingLabel: (next && next.thinkingLabel) || "",
    };
    if (isTopFrame) {
      if (document.documentElement) {
        applyLockVisuals();
      } else {
        document.addEventListener("DOMContentLoaded", applyLockVisuals, { once: true });
      }
    }
  }

  function blockHumanInput(e) {
    if (!lockState.locked || internalDepth > 0) return;
    e.preventDefault();
    e.stopImmediatePropagation();
  }

  const blockedEvents = [
    "pointerdown",
    "pointerup",
    "pointermove",
    "mousedown",
    "mouseup",
    "mousemove",
    "click",
    "dblclick",
    "contextmenu",
    "wheel",
    "keydown",
    "keyup",
    "keypress",
    "touchstart",
    "touchmove",
    "touchend",
    "selectstart",
  ];
  for (let i = 0; i < blockedEvents.length; i++) {
    window.addEventListener(blockedEvents[i], blockHumanInput, { capture: true, passive: false });
  }

  function withPassthrough(fn) {
    internalDepth++;
    const hadShield = !!(shieldEl && shieldEl.classList.contains("locked"));
    if (hadShield) {
      shieldEl.style.pointerEvents = "none";
    }
    try {
      return fn();
    } finally {
      if (hadShield && shieldEl) {
        shieldEl.style.pointerEvents = "";
      }
      internalDepth = Math.max(0, internalDepth - 1);
    }
  }

  function showClickRipple(x, y) {
    if (!ensureOverlayDOM() || !rootLayer) return;
    const ring = document.createElement("div");
    ring.className = "plume-ripple";
    ring.style.left = x + "px";
    ring.style.top = y + "px";
    rootLayer.appendChild(ring);
    const expand = () => {
      ring.style.transform = "scale(1)";
      ring.style.opacity = "0";
    };
    if (typeof requestAnimationFrame === "function") {
      requestAnimationFrame(expand);
    } else {
      expand();
    }
    setTimeout(() => {
      if (typeof ring.remove === "function") ring.remove();
      else if (ring.parentNode) ring.parentNode.removeChild(ring);
    }, 500);
  }

  function moveCursor(x, y, tagText, opts) {
    if (!ensureOverlayDOM()) return;
    const tx = clampCoord(x, window.innerWidth, 10);
    const ty = clampCoord(y, window.innerHeight, 10);
    if (hideCursorTimer) {
      clearTimeout(hideCursorTimer);
      hideCursorTimer = 0;
    }
    const label = (tagText && String(tagText).trim()) || lockState.actionLabel || lastActionText;
    setCursorMode("acting", label);
    cursorEl.classList.add("visible");
    // 点击按压回弹与双环波纹严格在光标落抵目标坐标瞬间触发，确保零视觉错位。
    animateCursorTo(tx, ty, (ax, ay) => {
      if (opts && opts.press && cursorEl) {
        cursorEl.classList.add("pressing");
        if (pressTimer) clearTimeout(pressTimer);
        pressTimer = setTimeout(() => {
          if (cursorEl) cursorEl.classList.remove("pressing");
        }, 220);
      }
      if (opts && opts.ripple) {
        showClickRipple(ax, ay);
      }
    });
    if (lockState.locked) {
      scheduleAutoThinking();
    } else {
      hideCursorTimer = setTimeout(() => {
        hideCursorTimer = 0;
        if (!lockState.locked && cursorEl) {
          stopCursorMotion();
          cursorEl.classList.remove("visible");
          cursorEl.classList.remove("thinking");
          cursorEl.classList.remove("pressing");
        }
      }, 900);
    }
  }

  function inspectHover(rect, label, dimText) {
    if (!ensureOverlayDOM() || !rect || rect.width <= 0 || rect.height <= 0) return;
    syncPageTone();
    if (inspectPulseTimer) {
      clearTimeout(inspectPulseTimer);
      inspectPulseTimer = 0;
    }
    // 首次出现时先瞬时落位目标元素边界再平滑淡入，避免选框从视口左上角 (0,0) 拉出飞入。
    const firstShow = !inspectBoxEl.classList.contains("visible");
    if (firstShow) {
      inspectBoxEl.classList.add("snap");
      inspectTagEl.classList.add("snap");
    }
    inspectBoxEl.classList.remove("picked");
    inspectBoxEl.style.left = Math.round(rect.left) + "px";
    inspectBoxEl.style.top = Math.round(rect.top) + "px";
    inspectBoxEl.style.width = Math.max(2, Math.round(rect.width)) + "px";
    inspectBoxEl.style.height = Math.max(2, Math.round(rect.height)) + "px";

    const name = String(label || "").trim();
    const dim = String(dimText || "").trim();
    if (name || dim) {
      inspectNameEl.textContent = name;
      inspectDimEl.textContent = dim;
      const vw = window.innerWidth || 0;
      const vh = window.innerHeight || 0;
      const estW = Math.min(260, (name.length + dim.length) * 7 + 28);
      let tagLeft = Math.round(rect.left);
      if (vw > 0 && tagLeft + estW > vw - 8) {
        tagLeft = Math.max(8, vw - estW - 8);
      }
      if (tagLeft < 8) tagLeft = 8;
      let tagTop = Math.round(rect.top) - 23;
      if (tagTop < 6) {
        tagTop = Math.round(rect.bottom) + 4;
        if (vh > 0 && tagTop + 22 > vh - 6) {
          tagTop = Math.max(6, Math.round(rect.top) + 4);
        }
      }
      inspectTagEl.style.left = tagLeft + "px";
      inspectTagEl.style.top = tagTop + "px";
    }
    if (firstShow) {
      void inspectBoxEl.offsetWidth;
      inspectBoxEl.classList.remove("snap");
      inspectTagEl.classList.remove("snap");
    }
    inspectBoxEl.classList.add("visible");
    if (name || dim) {
      inspectTagEl.classList.add("visible");
    } else {
      inspectTagEl.classList.remove("visible");
    }
  }

  function inspectPickPulse(rect) {
    if (!ensureOverlayDOM()) return;
    if (rect && rect.width > 0 && rect.height > 0) {
      inspectBoxEl.style.left = Math.round(rect.left) + "px";
      inspectBoxEl.style.top = Math.round(rect.top) + "px";
      inspectBoxEl.style.width = Math.max(2, Math.round(rect.width)) + "px";
      inspectBoxEl.style.height = Math.max(2, Math.round(rect.height)) + "px";
      inspectBoxEl.classList.add("visible");
    }
    inspectTagEl.classList.remove("visible");
    inspectBoxEl.classList.add("picked");
    if (inspectPulseTimer) clearTimeout(inspectPulseTimer);
    inspectPulseTimer = setTimeout(() => {
      inspectPulseTimer = 0;
      if (inspectBoxEl) {
        inspectBoxEl.classList.remove("picked");
        inspectBoxEl.classList.remove("visible");
      }
    }, 200);
  }

  function inspectClear() {
    if (inspectPulseTimer) {
      clearTimeout(inspectPulseTimer);
      inspectPulseTimer = 0;
    }
    if (inspectBoxEl) {
      inspectBoxEl.classList.remove("picked");
      inspectBoxEl.classList.remove("visible");
    }
    if (inspectTagEl) {
      inspectTagEl.classList.remove("visible");
    }
  }

  function isOverlayNode(el) {
    return !!(el && hostEl && (el === hostEl || hostEl.contains(el)));
  }

  lockProp("__plumeBrowserSetLock", setAgentLock);
  lockProp("__plumeOverlay", {
    setLock: setAgentLock,
    isLocked: () => !!lockState.locked,
    getMode: () => curMode,
    withPassthrough,
    moveCursor,
    showClickRipple,
    inspectHover,
    inspectPickPulse,
    inspectClear,
    isOverlayNode,
    cursorPos: () => ({ x: cursorX, y: cursorY, placed: cursorPlaced }),
  });
})();
