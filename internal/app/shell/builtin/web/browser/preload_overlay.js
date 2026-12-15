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
    agentLabel: "",
    colorIndex: 0,
    actionLabel: "",
    stepIndex: 0,
    stepTotal: 0,
    activeCount: 0,
    queuedCount: 0,
    thinkingLabel: "",
  };
  const agentColorPalette = [
    { fill: "#3b82f6", border: "rgba(59, 130, 246, 0.72)", rippleBg: "rgba(59, 130, 246, 0.22)", glow: "rgba(59, 130, 246, 0.18)" },
    { fill: "#8b5cf6", border: "rgba(139, 92, 246, 0.72)", rippleBg: "rgba(139, 92, 246, 0.22)", glow: "rgba(139, 92, 246, 0.18)" },
    { fill: "#10b981", border: "rgba(16, 185, 129, 0.72)", rippleBg: "rgba(16, 185, 129, 0.22)", glow: "rgba(16, 185, 129, 0.18)" },
    { fill: "#f59e0b", border: "rgba(245, 158, 11, 0.72)", rippleBg: "rgba(245, 158, 11, 0.22)", glow: "rgba(245, 158, 11, 0.18)" },
    { fill: "#ec4899", border: "rgba(236, 72, 153, 0.72)", rippleBg: "rgba(236, 72, 153, 0.22)", glow: "rgba(236, 72, 153, 0.18)" },
    { fill: "#06b6d4", border: "rgba(6, 182, 212, 0.72)", rippleBg: "rgba(6, 182, 212, 0.22)", glow: "rgba(6, 182, 212, 0.18)" },
  ];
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
  let sbVTrackEl = null;
  let sbVThumbEl = null;
  let sbHTrackEl = null;
  let sbHThumbEl = null;

  let scrollCfg = {
    scale: 1,
    holdMs: 800,
    hitW: 10,
    wakeW: 10,
    restW: 4,
    hoverW: 6,
    minThumb: 28,
    rightInset: 2,
    pageJumpRatio: 0.85,
    restAlpha: 0.36,
    hoverAlpha: 0.60,
    dragAlpha: 0.74,
    inkMutedRGB: "100,106,118",
    inkRGB: "24,24,27",
    isDark: false,
  };
  let sbBound = false;
  let sbRafId = 0;
  let sbVActive = false;
  let sbHActive = false;
  let sbVEdgeHot = false;
  let sbHEdgeHot = false;
  let sbVDragging = false;
  let sbHDragging = false;
  let sbVHoldTimer = 0;
  let sbHHoldTimer = 0;
  let sbLastX = 0;
  let sbLastY = 0;
  let sbHasLastPos = false;
  let sbResizeObserver = null;
  let sbDragState = null;
  let sbLastRender = {
    vOverflow: false,
    hOverflow: false,
    vVisible: false,
    hVisible: false,
    vThumbW: 0,
    vThumbH: 0,
    vThumbTop: 0,
    hThumbH: 0,
    hThumbW: 0,
    hThumbLeft: 0,
    maxX: 0,
    maxY: 0,
  };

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
    // 禁止使用 contain:layout 与 0x0 尺寸：contain:layout 会把 hostEl 变成后代 position:fixed 的包含块，
    // 导致贴边滚动条（right:0/bottom:0）与全屏遮罩塌缩到左上角 0x0；用 inset:0 + pointer-events:none 严密贴合视口。
    hostEl.style.cssText =
      "position:fixed;inset:0;pointer-events:none;z-index:2147483647;contain:style;";
    shadow = hostEl.attachShadow({ mode: "closed" });

    const style = document.createElement("style");
    style.textContent = `
      :host { all: initial; }
      .plume-root {
        position: fixed;
        inset: 0;
        pointer-events: none;
        --plume-arrow-fill: #3b82f6;
        --plume-arrow-stroke: #ffffff;
        --plume-arrow-shadow: drop-shadow(0 1.5px 3.5px rgba(0, 0, 0, 0.24));
        --plume-dot-color: #3b82f6;
        --plume-pill-bg: #3b82f6;
        --plume-pill-border: rgba(255, 255, 255, 0.28);
        --plume-pill-fg: #ffffff;
        --plume-pill-shadow: 0 4px 12px rgba(0, 0, 0, 0.22);
        --plume-ripple-border: rgba(59, 130, 246, 0.72);
        --plume-ripple-bg: rgba(59, 130, 246, 0.22);
        --plume-ripple-glow: rgba(59, 130, 246, 0.18);
        --plume-inspect-tag-bg: rgba(24, 24, 28, 0.94);
        --plume-inspect-tag-fg: #f4f4f6;
        --plume-inspect-tag-dim: #a1a1aa;
        --plume-inspect-tag-border: rgba(255, 255, 255, 0.12);
      }
      .plume-root.dark-page {
        --plume-arrow-stroke: rgba(16, 16, 18, 0.85);
        --plume-arrow-shadow: drop-shadow(0 1.5px 4px rgba(0, 0, 0, 0.60));
        --plume-pill-border: rgba(255, 255, 255, 0.22);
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
        z-index: 3;
      }
      .plume-shield.locked {
        pointer-events: auto;
      }
      .plume-sb-track {
        position: fixed;
        pointer-events: none;
        z-index: 2;
        user-select: none;
        -webkit-user-select: none;
        touch-action: none;
      }
      .plume-sb-track.interactive {
        pointer-events: auto;
      }
      .plume-sb-v {
        top: 0;
        right: 0;
        bottom: 0;
      }
      .plume-sb-h {
        left: 0;
        right: 0;
        bottom: 0;
      }
      .plume-sb-thumb {
        position: absolute;
        border-radius: 9999px;
        opacity: 0;
        pointer-events: none;
        will-change: transform, opacity, width, height;
        transition:
          opacity 280ms cubic-bezier(0.22, 1, 0.36, 1),
          width 120ms cubic-bezier(0.22, 1, 0.36, 1),
          height 120ms cubic-bezier(0.22, 1, 0.36, 1),
          background-color 120ms ease;
      }
      .plume-sb-thumb.visible {
        transition:
          opacity 150ms cubic-bezier(0.22, 1, 0.36, 1),
          width 120ms cubic-bezier(0.22, 1, 0.36, 1),
          height 120ms cubic-bezier(0.22, 1, 0.36, 1),
          background-color 120ms ease;
      }
      .plume-sb-thumb.dragging {
        transition: background-color 80ms ease;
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
        border: 1.75px solid var(--plume-ripple-border);
        background: var(--plume-ripple-bg);
        background-clip: content-box;
        box-shadow: 0 0 0 3px var(--plume-ripple-glow), 0 0 12px var(--plume-ripple-glow);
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
        .plume-sb-thumb, .plume-sb-thumb.visible { transition: none; }
      }
    `;
    shadow.appendChild(style);

    rootLayer = document.createElement("div");
    rootLayer.className = "plume-root";

    shieldEl = document.createElement("div");
    shieldEl.className = "plume-shield";
    rootLayer.appendChild(shieldEl);

    sbVTrackEl = document.createElement("div");
    sbVTrackEl.className = "plume-sb-track plume-sb-v";
    sbVThumbEl = document.createElement("div");
    sbVThumbEl.className = "plume-sb-thumb";
    sbVTrackEl.appendChild(sbVThumbEl);
    rootLayer.appendChild(sbVTrackEl);

    sbHTrackEl = document.createElement("div");
    sbHTrackEl.className = "plume-sb-track plume-sb-h";
    sbHThumbEl = document.createElement("div");
    sbHThumbEl.className = "plume-sb-thumb";
    sbHTrackEl.appendChild(sbHThumbEl);
    rootLayer.appendChild(sbHTrackEl);
    bindScrollbarTrackEvents();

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

  function formatActorPill(baseText) {
    const body = String(baseText || "").trim();
    const who = String(lockState.agentLabel || "").trim();
    const extra = (lockState.activeCount | 0) > 1 ? ` (+${(lockState.activeCount | 0) - 1})` : "";
    if (who && body) return `${who} · ${body}${extra}`;
    if (body) return `${body}${extra}`;
    if (who) return `${who}${extra}`;
    return "";
  }

  function renderThinkingText() {
    const elapsed = Math.max(1, Math.floor((Date.now() - thinkingStartMs) / 1000) + 1);
    setPillText(formatActorPill(`${defaultThinkingWord()} (${elapsed}s)…`));
  }

  function applyAgentColorTheme() {
    if (!rootLayer) return;
    const idx = Math.abs(lockState.colorIndex | 0) % agentColorPalette.length;
    const theme = agentColorPalette[idx];
    rootLayer.style.setProperty("--plume-arrow-fill", theme.fill);
    rootLayer.style.setProperty("--plume-dot-color", theme.fill);
    rootLayer.style.setProperty("--plume-pill-bg", theme.fill);
    rootLayer.style.setProperty("--plume-pill-fg", "#ffffff");
    rootLayer.style.setProperty("--plume-ripple-border", theme.border);
    rootLayer.style.setProperty("--plume-ripple-bg", theme.rippleBg);
    rootLayer.style.setProperty("--plume-ripple-glow", theme.glow);
  }

  function setCursorMode(mode, actionText) {
    if (!ensureOverlayDOM()) return;
    syncPageTone();
    applyAgentColorTheme();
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
    setPillText(formatActorPill(lastActionText));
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
      agentLabel: (next && next.agentLabel) || "",
      colorIndex: (next && next.colorIndex) | 0,
      actionLabel: (next && next.actionLabel) || "",
      stepIndex: (next && next.stepIndex) | 0,
      stepTotal: (next && next.stepTotal) | 0,
      activeCount: (next && next.activeCount) | 0,
      queuedCount: (next && next.queuedCount) | 0,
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

  function sbInvScale() {
    const s = Number(scrollCfg.scale);
    if (!Number.isFinite(s) || s <= 0) return 1;
    return 1 / Math.max(0.25, Math.min(3.0, s));
  }

  function getRootScrollMetrics() {
    const docEl = document.documentElement;
    const se = document.scrollingElement || docEl || document.body;
    if (!se || !docEl) {
      return { x: 0, y: 0, maxX: 0, maxY: 0, vw: 0, vh: 0, sw: 0, sh: 0 };
    }
    const vw = docEl.clientWidth || window.innerWidth || 0;
    const vh = docEl.clientHeight || window.innerHeight || 0;
    const sw = Math.max(se.scrollWidth || 0, vw);
    const sh = Math.max(se.scrollHeight || 0, vh);
    const x = typeof window.scrollX === "number" ? window.scrollX : (se.scrollLeft || 0);
    const y = typeof window.scrollY === "number" ? window.scrollY : (se.scrollTop || 0);
    return {
      x,
      y,
      maxX: Math.max(0, sw - vw),
      maxY: Math.max(0, sh - vh),
      vw,
      vh,
      sw,
      sh,
    };
  }

  function resolveThumbColor(dragging, hovered, active) {
    const pageDark = detectPageDark();
    const samePolarity = pageDark === !!scrollCfg.isDark;
    const mutedRGB = samePolarity ? (scrollCfg.inkMutedRGB || "100,106,118") : (pageDark ? "204,210,222" : "82,88,100");
    const inkRGB = samePolarity ? (scrollCfg.inkRGB || "24,24,27") : (pageDark ? "244,246,250" : "24,24,27");
    const restA = pageDark ? Math.max(0.44, Number(scrollCfg.restAlpha) || 0.44) : Math.min(0.40, Number(scrollCfg.restAlpha) || 0.36);
    const hoverA = pageDark ? Math.max(0.68, Number(scrollCfg.hoverAlpha) || 0.68) : Math.min(0.64, Number(scrollCfg.hoverAlpha) || 0.60);
    const dragA = pageDark ? Math.max(0.82, Number(scrollCfg.dragAlpha) || 0.82) : Math.min(0.78, Number(scrollCfg.dragAlpha) || 0.74);
    if (dragging) return { color: `rgb(${inkRGB})`, opacity: dragA };
    if (hovered) return { color: `rgb(${mutedRGB})`, opacity: hoverA };
    if (active) return { color: `rgb(${mutedRGB})`, opacity: restA };
    return { color: `rgb(${mutedRGB})`, opacity: 0 };
  }

  function bumpScrollAxis(axis) {
    const hold = Math.max(250, Number(scrollCfg.holdMs) || 800);
    if (axis === "v") {
      sbVActive = true;
      if (sbVHoldTimer) clearTimeout(sbVHoldTimer);
      sbVHoldTimer = setTimeout(() => {
        sbVHoldTimer = 0;
        sbVActive = false;
        scheduleScrollbarRender();
      }, hold);
    } else {
      sbHActive = true;
      if (sbHHoldTimer) clearTimeout(sbHHoldTimer);
      sbHHoldTimer = setTimeout(() => {
        sbHHoldTimer = 0;
        sbHActive = false;
        scheduleScrollbarRender();
      }, hold);
    }
    scheduleScrollbarRender();
  }

  function scheduleScrollbarRender() {
    if (!isTopFrame) return;
    if (sbRafId) return;
    if (typeof requestAnimationFrame === "function") {
      sbRafId = requestAnimationFrame(() => {
        sbRafId = 0;
        renderOverlayScrollbars();
      });
      return;
    }
    renderOverlayScrollbars();
  }

  function renderOverlayScrollbars() {
    if (!isTopFrame) return;
    const m = getRootScrollMetrics();
    const hasV = m.maxY > 1 && m.vh > 24;
    const hasH = m.maxX > 2 && m.vw > 24;
    if (!hasV && !hasH && !hostEl) {
      sbLastRender.vOverflow = false;
      sbLastRender.hOverflow = false;
      sbLastRender.vVisible = false;
      sbLastRender.hVisible = false;
      sbLastRender.maxX = m.maxX;
      sbLastRender.maxY = m.maxY;
      return;
    }
    if (!ensureOverlayDOM() || !sbVTrackEl || !sbVThumbEl || !sbHTrackEl || !sbHThumbEl) return;

    const inv = sbInvScale();
    const hitW = (Number(scrollCfg.hitW) || 10) * inv;
    const inset = (Number(scrollCfg.rightInset) || 2) * inv;
    const restW = (Number(scrollCfg.restW) || 4) * inv;
    const hoverW = (Number(scrollCfg.hoverW) || 6) * inv;
    const minThumb = (Number(scrollCfg.minThumb) || 28) * inv;
    const cornerGap = hasV && hasH ? hitW : 0;

    // 竖向 Overlay 滚动条（按 1/scale 反向补偿物理尺寸，保证窄面板与宽屏屏幕上恒定 4dp→6dp）。
    const vInteractive = hasV && !lockState.locked && (sbVDragging || sbVEdgeHot);
    sbVTrackEl.style.width = hitW.toFixed(2) + "px";
    sbVTrackEl.style.bottom = cornerGap.toFixed(2) + "px";
    sbVTrackEl.classList.toggle("interactive", vInteractive);
    if (hasV) {
      const trackLen = Math.max(0, m.vh - inset * 2 - cornerGap);
      const thumbLen = Math.min(trackLen, Math.max(minThumb, (m.vh / m.sh) * trackLen));
      const travel = Math.max(0, trackLen - thumbLen);
      const ratio = m.maxY > 0 ? Math.max(0, Math.min(1, m.y / m.maxY)) : 0;
      const top = inset + ratio * travel;
      const w = (sbVDragging || sbVEdgeHot) ? hoverW : restW;
      const tone = resolveThumbColor(sbVDragging, sbVEdgeHot, sbVActive);
      const vis = tone.opacity > 0.005;
      sbVThumbEl.style.right = inset.toFixed(2) + "px";
      sbVThumbEl.style.top = "0px";
      sbVThumbEl.style.width = w.toFixed(2) + "px";
      sbVThumbEl.style.height = thumbLen.toFixed(2) + "px";
      sbVThumbEl.style.transform = `translate3d(0, ${top.toFixed(2)}px, 0)`;
      sbVThumbEl.style.backgroundColor = tone.color;
      sbVThumbEl.style.opacity = String(tone.opacity);
      sbVThumbEl.classList.toggle("visible", vis);
      sbVThumbEl.classList.toggle("dragging", sbVDragging);
      sbLastRender.vThumbW = w;
      sbLastRender.vThumbH = thumbLen;
      sbLastRender.vThumbTop = top;
      sbLastRender.vVisible = vis;
    } else {
      sbVThumbEl.style.opacity = "0";
      sbVThumbEl.classList.remove("visible", "dragging");
      sbLastRender.vVisible = false;
      sbLastRender.vThumbW = 0;
      sbLastRender.vThumbH = 0;
      sbLastRender.vThumbTop = 0;
    }

    // 横向 Overlay 滚动条：仅当内容真实存在横向溢出（maxX > 2）时按需浮现，平时零占位零拦截。
    const hInteractive = hasH && !lockState.locked && (sbHDragging || sbHEdgeHot);
    sbHTrackEl.style.height = hitW.toFixed(2) + "px";
    sbHTrackEl.style.right = cornerGap.toFixed(2) + "px";
    sbHTrackEl.classList.toggle("interactive", hInteractive);
    if (hasH) {
      const trackLen = Math.max(0, m.vw - inset * 2 - cornerGap);
      const thumbLen = Math.min(trackLen, Math.max(minThumb, (m.vw / m.sw) * trackLen));
      const travel = Math.max(0, trackLen - thumbLen);
      const ratio = m.maxX > 0 ? Math.max(0, Math.min(1, m.x / m.maxX)) : 0;
      const left = inset + ratio * travel;
      const h = (sbHDragging || sbHEdgeHot) ? hoverW : restW;
      const tone = resolveThumbColor(sbHDragging, sbHEdgeHot, sbHActive);
      const vis = tone.opacity > 0.005;
      sbHThumbEl.style.bottom = inset.toFixed(2) + "px";
      sbHThumbEl.style.left = "0px";
      sbHThumbEl.style.height = h.toFixed(2) + "px";
      sbHThumbEl.style.width = thumbLen.toFixed(2) + "px";
      sbHThumbEl.style.transform = `translate3d(${left.toFixed(2)}px, 0, 0)`;
      sbHThumbEl.style.backgroundColor = tone.color;
      sbHThumbEl.style.opacity = String(tone.opacity);
      sbHThumbEl.classList.toggle("visible", vis);
      sbHThumbEl.classList.toggle("dragging", sbHDragging);
      sbLastRender.hThumbH = h;
      sbLastRender.hThumbW = thumbLen;
      sbLastRender.hThumbLeft = left;
      sbLastRender.hVisible = vis;
    } else {
      sbHThumbEl.style.opacity = "0";
      sbHThumbEl.classList.remove("visible", "dragging");
      sbLastRender.hVisible = false;
      sbLastRender.hThumbH = 0;
      sbLastRender.hThumbW = 0;
      sbLastRender.hThumbLeft = 0;
    }

    sbLastRender.vOverflow = hasV;
    sbLastRender.hOverflow = hasH;
    sbLastRender.maxX = m.maxX;
    sbLastRender.maxY = m.maxY;
  }

  function handleTrackPointerDown(axis, e) {
    if (!e || e.button !== 0 || lockState.locked) return;
    const m = getRootScrollMetrics();
    const inv = sbInvScale();
    const inset = (Number(scrollCfg.rightInset) || 2) * inv;
    const hitW = (Number(scrollCfg.hitW) || 10) * inv;
    const minThumb = (Number(scrollCfg.minThumb) || 28) * inv;
    const jumpRatio = Number(scrollCfg.pageJumpRatio) || 0.85;
    const hasV = m.maxY > 1 && m.vh > 24;
    const hasH = m.maxX > 2 && m.vw > 24;
    const cornerGap = hasV && hasH ? hitW : 0;

    if (axis === "v") {
      if (!hasV) return;
      const trackLen = Math.max(0, m.vh - inset * 2 - cornerGap);
      const thumbLen = Math.min(trackLen, Math.max(minThumb, (m.vh / m.sh) * trackLen));
      const travel = Math.max(0, trackLen - thumbLen);
      const thumbTop = inset + (m.maxY > 0 ? (m.y / m.maxY) * travel : 0);
      const y = e.clientY;
      e.preventDefault();
      e.stopPropagation();
      if (y < thumbTop || y > thumbTop + thumbLen) {
        const dir = y < thumbTop ? -1 : 1;
        const target = Math.max(0, Math.min(m.maxY, m.y + dir * m.vh * jumpRatio));
        window.scrollTo({ top: target, behavior: prefersReducedMotion() ? "instant" : "smooth" });
        bumpScrollAxis("v");
        return;
      }
      sbVDragging = true;
      sbDragState = {
        axis: "v",
        pointerId: e.pointerId,
        startClient: y,
        startScroll: m.y,
        travel: Math.max(1, travel),
        maxScroll: m.maxY,
      };
      try { sbVTrackEl.setPointerCapture(e.pointerId); } catch (_) {}
      bumpScrollAxis("v");
      renderOverlayScrollbars();
      return;
    }

    if (!hasH) return;
    const trackLen = Math.max(0, m.vw - inset * 2 - cornerGap);
    const thumbLen = Math.min(trackLen, Math.max(minThumb, (m.vw / m.sw) * trackLen));
    const travel = Math.max(0, trackLen - thumbLen);
    const thumbLeft = inset + (m.maxX > 0 ? (m.x / m.maxX) * travel : 0);
    const x = e.clientX;
    e.preventDefault();
    e.stopPropagation();
    if (x < thumbLeft || x > thumbLeft + thumbLen) {
      const dir = x < thumbLeft ? -1 : 1;
      const target = Math.max(0, Math.min(m.maxX, m.x + dir * m.vw * jumpRatio));
      window.scrollTo({ left: target, behavior: prefersReducedMotion() ? "instant" : "smooth" });
      bumpScrollAxis("h");
      return;
    }
    sbHDragging = true;
    sbDragState = {
      axis: "h",
      pointerId: e.pointerId,
      startClient: x,
      startScroll: m.x,
      travel: Math.max(1, travel),
      maxScroll: m.maxX,
    };
    try { sbHTrackEl.setPointerCapture(e.pointerId); } catch (_) {}
    bumpScrollAxis("h");
    renderOverlayScrollbars();
  }

  function handleTrackPointerMove(e) {
    if (!sbDragState || !e) return;
    if (e.pointerId !== undefined && sbDragState.pointerId !== undefined && e.pointerId !== sbDragState.pointerId) return;
    e.preventDefault();
    if (sbDragState.axis === "v") {
      const delta = e.clientY - sbDragState.startClient;
      const target = Math.max(0, Math.min(sbDragState.maxScroll, sbDragState.startScroll + (delta / sbDragState.travel) * sbDragState.maxScroll));
      window.scrollTo({ top: target, behavior: "instant" });
      bumpScrollAxis("v");
      renderOverlayScrollbars();
    } else {
      const delta = e.clientX - sbDragState.startClient;
      const target = Math.max(0, Math.min(sbDragState.maxScroll, sbDragState.startScroll + (delta / sbDragState.travel) * sbDragState.maxScroll));
      window.scrollTo({ left: target, behavior: "instant" });
      bumpScrollAxis("h");
      renderOverlayScrollbars();
    }
  }

  function finishTrackDrag(e) {
    if (!sbDragState) return;
    const axis = sbDragState.axis;
    const pid = sbDragState.pointerId;
    sbDragState = null;
    if (axis === "v") {
      sbVDragging = false;
      try { if (sbVTrackEl && pid !== undefined) sbVTrackEl.releasePointerCapture(pid); } catch (_) {}
      bumpScrollAxis("v");
    } else {
      sbHDragging = false;
      try { if (sbHTrackEl && pid !== undefined) sbHTrackEl.releasePointerCapture(pid); } catch (_) {}
      bumpScrollAxis("h");
    }
    renderOverlayScrollbars();
  }

  function bindScrollbarTrackEvents() {
    if (!sbVTrackEl || !sbHTrackEl) return;
    sbVTrackEl.addEventListener("pointerdown", (e) => handleTrackPointerDown("v", e));
    sbVTrackEl.addEventListener("pointermove", handleTrackPointerMove);
    sbVTrackEl.addEventListener("pointerup", finishTrackDrag);
    sbVTrackEl.addEventListener("pointercancel", finishTrackDrag);
    sbHTrackEl.addEventListener("pointerdown", (e) => handleTrackPointerDown("h", e));
    sbHTrackEl.addEventListener("pointermove", handleTrackPointerMove);
    sbHTrackEl.addEventListener("pointerup", finishTrackDrag);
    sbHTrackEl.addEventListener("pointercancel", finishTrackDrag);
  }

  function bindGlobalScrollbarListeners() {
    if (!isTopFrame || sbBound) return;
    sbBound = true;
    window.addEventListener("scroll", () => {
      const m = getRootScrollMetrics();
      if (!sbHasLastPos) {
        sbHasLastPos = true;
        sbLastX = m.x;
        sbLastY = m.y;
        if (m.y > 0.5) bumpScrollAxis("v");
        if (m.x > 0.5) bumpScrollAxis("h");
        return;
      }
      if (Math.abs(m.y - sbLastY) > 0.5) {
        sbLastY = m.y;
        bumpScrollAxis("v");
      }
      if (Math.abs(m.x - sbLastX) > 0.5) {
        sbLastX = m.x;
        bumpScrollAxis("h");
      }
    }, { passive: true });

    window.addEventListener("pointermove", (e) => {
      if (!e || sbVDragging || sbHDragging) return;
      const m = getRootScrollMetrics();
      const wake = (Number(scrollCfg.wakeW) || 10) * sbInvScale();
      const nextV = m.maxY > 1 && m.vw > 0 && e.clientX >= m.vw - wake;
      const nextH = m.maxX > 2 && m.vh > 0 && e.clientY >= m.vh - wake;
      if (nextV !== sbVEdgeHot || nextH !== sbHEdgeHot) {
        const leftV = sbVEdgeHot && !nextV;
        const leftH = sbHEdgeHot && !nextH;
        sbVEdgeHot = nextV;
        sbHEdgeHot = nextH;
        if (leftV) bumpScrollAxis("v");
        if (leftH) bumpScrollAxis("h");
        scheduleScrollbarRender();
      }
    }, { passive: true });

    window.addEventListener("pointerleave", () => {
      if (sbVEdgeHot || sbHEdgeHot) {
        if (sbVEdgeHot) bumpScrollAxis("v");
        if (sbHEdgeHot) bumpScrollAxis("h");
        sbVEdgeHot = false;
        sbHEdgeHot = false;
        scheduleScrollbarRender();
      }
    }, { passive: true });

    window.addEventListener("resize", scheduleScrollbarRender, { passive: true });
    const observeRoot = () => {
      if (typeof ResizeObserver === "function" && document.documentElement && !sbResizeObserver) {
        sbResizeObserver = new ResizeObserver(scheduleScrollbarRender);
        sbResizeObserver.observe(document.documentElement);
      }
      scheduleScrollbarRender();
    };
    if (document.readyState === "loading") {
      document.addEventListener("DOMContentLoaded", observeRoot, { once: true });
    } else {
      observeRoot();
    }
  }

  function setScrollChrome(next) {
    if (next && typeof next === "object") {
      scrollCfg = Object.assign({}, scrollCfg, next);
    }
    bindGlobalScrollbarListeners();
    scheduleScrollbarRender();
  }

  bindGlobalScrollbarListeners();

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
    setScrollChrome,
    scrollOverlayState: () => ({
      installed: !!sbVThumbEl,
      scale: Number(scrollCfg.scale) || 1,
      invScale: sbInvScale(),
      vOverflow: sbLastRender.vOverflow,
      hOverflow: sbLastRender.hOverflow,
      vVisible: sbLastRender.vVisible,
      hVisible: sbLastRender.hVisible,
      vThumbW: sbLastRender.vThumbW,
      vThumbH: sbLastRender.vThumbH,
      vThumbTop: sbLastRender.vThumbTop,
      hThumbH: sbLastRender.hThumbH,
      hThumbW: sbLastRender.hThumbW,
      hThumbLeft: sbLastRender.hThumbLeft,
      maxX: sbLastRender.maxX,
      maxY: sbLastRender.maxY,
    }),
    cursorPos: () => ({ x: cursorX, y: cursorY, placed: cursorPlaced }),
  });
})();
