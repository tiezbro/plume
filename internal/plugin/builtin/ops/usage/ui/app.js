(() => {
  "use strict";

  const SVG_NS = "http://www.w3.org/2000/svg";
  const OTHER_SERIES_KEY = "__other__";
  const REFRESH_STEPS = [0, 5, 30, 60];
  const NICE_STEPS = [1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10];

  const I18N = {
    "zh-Hans": {
      rangeToday: "今天",
      range7D: "7 天",
      range30D: "30 天",
      rangeAll: "全部",
      rangeCustom: "自定义",
      providerAll: "全部供应商",
      searchPlaceholder: "搜索模型或供应商…",
      autoRefreshOff: "手刷",
      refreshNow: "刷新",
      exportCSV: "导出 CSV",
      kpiTokens: "有效 Token",
      kpiTokensSub: "输入+输出+缓存写（不含缓存读）",
      kpiRequests: "请求次数",
      kpiCost: "累计费用",
      kpiUnpricedHint: "含未定价记录，费用为下限",
      kpiCacheHit: "缓存命中率",
      kpiSpeed: "输出速度",
      metricTokens: "Token",
      metricCost: "费用",
      metricRequests: "请求数",
      metricSpeed: "速度",
      groupModel: "按模型",
      groupModelProvider: "模型 · 供应商",
      groupProvider: "按供应商",
      otherSeries: "其他",
      stackedTitle: "用量趋势",
      tokenPartsTitle: "Token 构成（10 类）",
      cacheReadShare: "缓存读取",
      cacheWriteShare: "缓存写入",
      uncachedInputShare: "未缓存",
      timingTitle: "耗时构成（4 段）",
      timingWaitFirst: "等待首字",
      timingThinking: "模型思考",
      timingReply: "模型回复",
      timingTools: "工具执行",
      statSessions: "会话（含归档）",
      statTurns: "轮次",
      statTools: "工具调用",
      partSystem: "系统提示词",
      partInstructions: "项目说明与记忆",
      partSkills: "技能与智能体",
      partToolDefs: "工具定义",
      partUser: "用户消息",
      partInjected: "注入内容",
      partAssistant: "助手消息",
      partToolResults: "工具结果",
      partOutputThinking: "输出思考",
      partOutputReply: "输出回复",
      missTitle: "缓存未命中分析（≥ 1024 Token）",
      missEmpty: "当前筛选区间内暂无达到 1024 Token 阈值的缓存未命中记录。",
      missTools: "工具列表变更",
      missPrompt: "系统提示词变更",
      missRewrite: "历史消息改写",
      missProvider: "服务商缓存驱逐",
      missCompaction: "上下文压缩",
      missRewind: "消息回退截断",
      missModel: "切换模型/供应商",
      missUnknown: "其他原因",
      heatmapTitle: "年度活动热力图（近 53 周）",
      heatmapNote: "热力图不受时间区间限制，仅随供应商与搜索条件联动。",
      emptyTitle: "当前筛选条件下暂无用量账本记录。",
      emptySub: "按区间、供应商与模型多维分析 Token、费用、缓存命中率、吐字速度、耗时构成与 53 周热力图。",
      pickExportDirTitle: "选择 CSV 导出目录",
      donutTotal: "总计",
      reqUnit: "次请求",
      moreSeriesSuffix: "项其他",
    },
    en: {
      rangeToday: "Today",
      range7D: "7d",
      range30D: "30d",
      rangeAll: "All",
      rangeCustom: "Custom",
      providerAll: "All providers",
      searchPlaceholder: "Search model or provider…",
      autoRefreshOff: "Manual",
      refreshNow: "Refresh",
      exportCSV: "Export CSV",
      kpiTokens: "Effective Tokens",
      kpiTokensSub: "Input + output + cache write (excl. cache read)",
      kpiRequests: "Requests",
      kpiCost: "Total Spend",
      kpiUnpricedHint: "Includes unpriced rows; total is a lower bound",
      kpiCacheHit: "Cache Hit Rate",
      kpiSpeed: "Output Speed",
      metricTokens: "Tokens",
      metricCost: "Cost",
      metricRequests: "Requests",
      metricSpeed: "Speed",
      groupModel: "Model",
      groupModelProvider: "Model · Provider",
      groupProvider: "Provider",
      otherSeries: "Other",
      stackedTitle: "Usage Trend",
      tokenPartsTitle: "Token Breakdown (10 categories)",
      cacheReadShare: "Cache read",
      cacheWriteShare: "Cache write",
      uncachedInputShare: "Uncached",
      timingTitle: "Latency Breakdown (4 stages)",
      timingWaitFirst: "Wait First Token",
      timingThinking: "Thinking",
      timingReply: "Reply",
      timingTools: "Tool Execution",
      statSessions: "Sessions (incl. archived)",
      statTurns: "Turns",
      statTools: "Tool Calls",
      partSystem: "System Prompt",
      partInstructions: "Instructions & Memory",
      partSkills: "Skills & Agents",
      partToolDefs: "Tool Definitions",
      partUser: "User Messages",
      partInjected: "Injected Context",
      partAssistant: "Assistant Messages",
      partToolResults: "Tool Results",
      partOutputThinking: "Output Thinking",
      partOutputReply: "Output Reply",
      missTitle: "Cache Miss Analysis (≥ 1024 Tokens)",
      missEmpty: "No cache misses reaching the 1024-token threshold in this range.",
      missTools: "Tools changed",
      missPrompt: "System prompt changed",
      missRewrite: "History rewritten",
      missProvider: "Provider cache eviction",
      missCompaction: "Context compaction",
      missRewind: "Conversation rewind",
      missModel: "Model/provider switch",
      missUnknown: "Unknown",
      heatmapTitle: "Activity Heatmap (Last 53 Weeks)",
      heatmapNote: "Heatmap ignores the date range filter and follows provider/search filters.",
      emptyTitle: "No spend records match the current filters.",
      emptySub: "Analyze tokens, spend, cache hit rate, throughput, latency breakdown, and 53-week activity heatmap.",
      pickExportDirTitle: "Select CSV Export Directory",
      donutTotal: "Total",
      reqUnit: "reqs",
      moreSeriesSuffix: "more",
    },
  };

  function todayDateStr(offsetDays) {
    const d = new Date();
    d.setDate(d.getDate() + (offsetDays || 0));
    const y = d.getFullYear();
    const m = String(d.getMonth() + 1).padStart(2, "0");
    const day = String(d.getDate()).padStart(2, "0");
    return y + "-" + m + "-" + day;
  }

  const reducedMotionMQ = typeof window.matchMedia === "function"
    ? window.matchMedia("(prefers-reduced-motion: reduce)")
    : null;

  function prefersReducedMotion() {
    return !!(reducedMotionMQ && reducedMotionMQ.matches);
  }

  // 同步宿主动态注入的 --plume-dark / color-scheme 至 :root[data-theme]，确保系统浅色 + 应用深色等组合配色完全准确。
  function syncHostTheme() {
    const root = document.documentElement;
    if (!root || typeof window.getComputedStyle !== "function") return;
    const cs = window.getComputedStyle(root);
    const darkVar = cs.getPropertyValue("--plume-dark").trim();
    if (darkVar !== "") {
      const n = Number(darkVar);
      if (!Number.isNaN(n)) {
        root.dataset.theme = n >= 0.5 ? "dark" : "light";
        return;
      }
    }
    const scheme = cs.getPropertyValue("color-scheme").trim().toLowerCase();
    if (scheme === "dark" || scheme === "light") {
      root.dataset.theme = scheme;
    }
  }

  function watchHostTheme() {
    syncHostTheme();
    if (typeof MutationObserver === "function") {
      const mo = new MutationObserver(() => syncHostTheme());
      if (document.head) {
        mo.observe(document.head, { childList: true, subtree: true, characterData: true });
      }
      mo.observe(document.documentElement, { attributes: true, attributeFilter: ["style", "class"] });
    }
    if (typeof window.matchMedia === "function") {
      const mq = window.matchMedia("(prefers-color-scheme: dark)");
      if (mq && typeof mq.addEventListener === "function") {
        mq.addEventListener("change", syncHostTheme);
      }
    }
  }

  const state = {
    locale: "zh-Hans",
    filter: {
      range: "7d",
      customStart: todayDateStr(-6),
      customEnd: todayDateStr(0),
      provider: "",
      query: "",
      metric: "tokens",
      groupBy: "model",
    },
    refreshSec: 0,
    refreshTimer: null,
    searchDebounce: null,
    loading: false,
    exportBusy: false,
    hasLoadedOnce: false,
    readySignaled: false,
    refreshDelayTimer: null,
    querySeq: 0,
    renderSeq: 0,
    lastHeight: 0,
    report: null,
    providers: [],
    kpiNodes: [],
    hoveredBucket: -1,
    hoveredSeriesKey: "",
    hiddenStacked: new Set(),
    hiddenTokenParts: new Set(),
    hiddenTiming: new Set(),
    hiddenHeatLevels: new Set(),
  };

  const el = {
    root: document.getElementById("usage-root"),
    rangeSeg: document.getElementById("range-seg"),
    refreshSeg: document.getElementById("refresh-seg"),
    refreshBtn: document.getElementById("refresh-btn"),
    exportBtn: document.getElementById("export-btn"),
    providerLabel: document.getElementById("provider-label"),
    providerSelect: document.getElementById("provider-select"),
    searchInput: document.getElementById("search-input"),
    searchClear: document.getElementById("search-clear"),
    customDateRow: document.getElementById("custom-date-row"),
    customStart: document.getElementById("custom-start"),
    customEnd: document.getElementById("custom-end"),
    customDateError: document.getElementById("custom-date-error"),
    statusBanner: document.getElementById("status-banner"),
    emptyState: document.getElementById("empty-state"),
    emptyTitle: document.getElementById("empty-title"),
    emptySub: document.getElementById("empty-sub"),
    loadingSkeleton: document.getElementById("loading-skeleton"),
    contentPanels: document.getElementById("content-panels"),
    kpiGrid: document.getElementById("kpi-grid"),
    stackedTitle: document.getElementById("stacked-title"),
    metricSeg: document.getElementById("metric-seg"),
    groupSeg: document.getElementById("group-seg"),
    stackedChart: document.getElementById("stacked-chart"),
    stackedLegend: document.getElementById("stacked-legend"),
    tokenPartsTitle: document.getElementById("token-parts-title"),
    cacheShareBadges: document.getElementById("cache-share-badges"),
    tokenDonut: document.getElementById("token-donut"),
    tokenLegend: document.getElementById("token-legend"),
    timingTitle: document.getElementById("timing-title"),
    timingDonut: document.getElementById("timing-donut"),
    timingLegend: document.getElementById("timing-legend"),
    timingMeta: document.getElementById("timing-meta"),
    missTitle: document.getElementById("miss-title"),
    missBadges: document.getElementById("miss-badges"),
    missBody: document.getElementById("miss-body"),
    heatmapTitle: document.getElementById("heatmap-title"),
    heatmapNote: document.getElementById("heatmap-note"),
    heatmapReadout: document.getElementById("heatmap-readout"),
    heatmapChart: document.getElementById("heatmap-chart"),
    heatmapLegend: document.getElementById("heatmap-legend"),
  };

  function t(key) {
    const table = I18N[state.locale] || I18N["zh-Hans"];
    return table[key] || I18N["zh-Hans"][key] || key;
  }

  function clearNode(node) {
    while (node && node.firstChild) {
      node.removeChild(node.firstChild);
    }
  }

  function svgEl(tag, attrs) {
    const node = document.createElementNS(SVG_NS, tag);
    if (attrs) {
      const keys = Object.keys(attrs);
      for (let i = 0; i < keys.length; i += 1) {
        node.setAttribute(keys[i], String(attrs[keys[i]]));
      }
    }
    return node;
  }

  function trimTrailingZeros(str) {
    return str.indexOf(".") >= 0 ? str.replace(/\.?0+$/, "") : str;
  }

  // niceMax 将坐标轴上限规整为干净整数刻度（如 12M / 9M / 6M / 3M / 0），避免 10.91M / 8.18M 怪小数。
  function niceMax(rawMax, tickCount) {
    const count = Math.max(1, tickCount || 4);
    const val = Number(rawMax) || 0;
    if (val <= 0) return count;
    const rawStep = val / count;
    const mag = Math.pow(10, Math.floor(Math.log10(rawStep)));
    const norm = rawStep / mag;
    let niceNorm = NICE_STEPS[NICE_STEPS.length - 1];
    for (let i = 0; i < NICE_STEPS.length; i += 1) {
      if (norm <= NICE_STEPS[i] + 1e-9) {
        niceNorm = NICE_STEPS[i];
        break;
      }
    }
    const niceStep = niceNorm * mag;
    return niceStep * count;
  }

  function formatCompact(v) {
    const n = Number(v) || 0;
    const av = Math.abs(n);
    if (av >= 1e9) return (n / 1e9).toFixed(2) + "B";
    if (av >= 1e6) return (n / 1e6).toFixed(2) + "M";
    if (av >= 1e3) return (n / 1e3).toFixed(1) + "K";
    return String(Math.round(n));
  }

  function formatAxisCompact(v) {
    const n = Number(v) || 0;
    const av = Math.abs(n);
    if (av === 0) return "0";
    if (av >= 1e9) return trimTrailingZeros((n / 1e9).toFixed(2)) + "B";
    if (av >= 1e6) return trimTrailingZeros((n / 1e6).toFixed(2)) + "M";
    if (av >= 1e3) return trimTrailingZeros((n / 1e3).toFixed(1)) + "K";
    return trimTrailingZeros(n.toFixed(1));
  }

  function formatCost(v, unpriced) {
    const n = Number(v) || 0;
    const prefix = unpriced ? "≥ $" : "$";
    if (n > 0 && n < 0.01) return prefix + n.toFixed(4);
    return prefix + n.toFixed(2);
  }

  function formatAxisCost(v) {
    const n = Number(v) || 0;
    if (n === 0) return "$0";
    if (n < 0.01) return "$" + trimTrailingZeros(n.toFixed(4));
    if (n >= 10) return "$" + trimTrailingZeros(n.toFixed(1));
    return "$" + trimTrailingZeros(n.toFixed(2));
  }

  function formatDurationMS(ms) {
    const n = Math.max(0, Math.round(Number(ms) || 0));
    if (n < 1000) return n + "ms";
    if (n < 60000) return (n / 1000).toFixed(1) + "s";
    return (n / 60000).toFixed(1) + "m";
  }

  function formatMetricValue(metric, v) {
    const n = Number(v) || 0;
    if (metric === "cost") return formatCost(n, false);
    if (metric === "requests") return String(Math.round(n));
    if (metric === "speed") return Math.round(n) + " t/s";
    return formatCompact(n);
  }

  function formatAxisMetricValue(metric, v) {
    const n = Number(v) || 0;
    if (metric === "cost") return formatAxisCost(n);
    if (metric === "requests") return formatAxisCompact(Math.round(n));
    if (metric === "speed") return Math.round(n) + " t/s";
    return formatAxisCompact(n);
  }

  function truncateLabel(text, maxChars) {
    const s = String(text || "");
    if (s.length <= maxChars) return s;
    return s.slice(0, Math.max(1, maxChars - 1)) + "…";
  }

  function tokenPartLabel(key) {
    const map = {
      system: "partSystem",
      instructions: "partInstructions",
      skills: "partSkills",
      tool_defs: "partToolDefs",
      user: "partUser",
      injected: "partInjected",
      assistant: "partAssistant",
      tool_results: "partToolResults",
      output_thinking: "partOutputThinking",
      output_reply: "partOutputReply",
    };
    return t(map[key] || "partOutputReply");
  }

  function timingStageLabel(key) {
    const map = {
      wait_first: "timingWaitFirst",
      thinking: "timingThinking",
      reply: "timingReply",
      tools: "timingTools",
    };
    return t(map[key] || "timingTools");
  }

  function missCauseLabel(cause) {
    const map = {
      tools: "missTools",
      prompt: "missPrompt",
      rewrite: "missRewrite",
      provider: "missProvider",
      compaction: "missCompaction",
      rewind: "missRewind",
      model: "missModel",
      unknown: "missUnknown",
    };
    return t(map[cause] || "missUnknown");
  }

  function showError(msg) {
    if (!msg) {
      el.statusBanner.textContent = "";
      el.statusBanner.classList.add("is-hidden");
      return;
    }
    el.statusBanner.textContent = msg;
    el.statusBanner.classList.remove("is-hidden");
  }

  function buildFilterPayload() {
    return {
      range: state.filter.range,
      customStart: state.filter.customStart,
      customEnd: state.filter.customEnd,
      provider: state.filter.provider,
      query: state.filter.query,
      metric: state.filter.metric,
      groupBy: state.filter.groupBy,
    };
  }

  function notifyResize() {
    if (!window.plume || typeof window.plume.resize !== "function" || !el.root) {
      return Promise.resolve();
    }
    const measured = Math.max(el.root.scrollHeight, el.root.getBoundingClientRect().height);
    const raw = Math.ceil(measured + 12);
    const clamped = Math.max(320, Math.min(2400, raw));
    if (Math.abs(clamped - state.lastHeight) < 2) {
      return Promise.resolve();
    }
    state.lastHeight = clamped;
    return window.plume.resize(clamped).catch(() => {});
  }

  function scheduleResize() {
    window.requestAnimationFrame(() => {
      notifyResize();
    });
  }

  async function signalSurfaceReady() {
    if (state.readySignaled) return;
    state.readySignaled = true;
    await notifyResize();
    const raf = typeof window.requestAnimationFrame === "function"
      ? window.requestAnimationFrame.bind(window)
      : (fn) => window.setTimeout(fn, 16);
    await new Promise((resolve) => raf(() => raf(resolve)));
    if (window.plume && typeof window.plume.ready === "function") {
      window.plume.ready().catch(() => {});
    }
  }

  function renderSegmented(container, items, activeValue, onSelect) {
    clearNode(container);
    for (let i = 0; i < items.length; i += 1) {
      const item = items[i];
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "seg-btn" + (item.value === activeValue ? " is-active" : "");
      btn.textContent = item.label;
      btn.setAttribute("aria-pressed", item.value === activeValue ? "true" : "false");
      btn.addEventListener("click", () => onSelect(item.value));
      container.appendChild(btn);
    }
  }

  function updateActionButtons() {
    el.refreshBtn.textContent = t("refreshNow");
    el.exportBtn.textContent = t("exportCSV");
    el.refreshBtn.disabled = state.loading;
    const rows = state.report ? Number(state.report.filteredCount || 0) : 0;
    el.exportBtn.disabled = state.exportBusy || state.loading || rows <= 0;
  }

  function renderToolbar() {
    renderSegmented(
      el.rangeSeg,
      [
        { value: "today", label: t("rangeToday") },
        { value: "7d", label: t("range7D") },
        { value: "30d", label: t("range30D") },
        { value: "all", label: t("rangeAll") },
        { value: "custom", label: t("rangeCustom") },
      ],
      state.filter.range,
      (val) => {
        if (state.filter.range === val) return;
        state.filter.range = val;
        state.hoveredBucket = -1;
        renderToolbar();
        loadReport();
      },
    );

    renderSegmented(
      el.refreshSeg,
      REFRESH_STEPS.map((sec) => ({
        value: sec,
        label: sec === 0 ? t("autoRefreshOff") : sec + "s",
      })),
      state.refreshSec,
      (sec) => {
        setAutoRefresh(sec);
        renderToolbar();
      },
    );

    el.providerLabel.textContent = t("providerAll");
    el.searchInput.placeholder = t("searchPlaceholder");
    el.searchClear.classList.toggle("is-hidden", !state.filter.query);

    const providers = Array.isArray(state.providers) ? state.providers : [];
    clearNode(el.providerSelect);
    const allOpt = document.createElement("option");
    allOpt.value = "";
    allOpt.textContent = t("providerAll");
    el.providerSelect.appendChild(allOpt);
    for (let i = 0; i < providers.length; i += 1) {
      const opt = document.createElement("option");
      opt.value = providers[i];
      opt.textContent = providers[i];
      el.providerSelect.appendChild(opt);
    }
    el.providerSelect.value = state.filter.provider;

    const isCustom = state.filter.range === "custom";
    el.customDateRow.classList.toggle("is-hidden", !isCustom);
    el.customStart.value = state.filter.customStart;
    el.customEnd.value = state.filter.customEnd;
    const rangeInvalid = isCustom && state.report && state.report.rangeValid === false;
    el.customDateError.classList.toggle("is-hidden", !rangeInvalid);
    el.customDateError.textContent = rangeInvalid
      ? "YYYY-MM-DD (" + state.filter.customStart + " ≤ " + state.filter.customEnd + ")"
      : "";

    updateActionButtons();
  }

  function renderKPI(kpi) {
    const costSub = kpi.hasUnpriced
      ? t("kpiUnpricedHint")
      : "avg " + formatCost(kpi.avgCostPerReq, false) + " / req";
    const hitVal = kpi.cacheHitValid ? (kpi.cacheHitRate * 100).toFixed(1) + "%" : "—";
    const speedVal = kpi.speedSamples > 0 ? Number(kpi.outputSpeedTps || 0).toFixed(1) + " tok/s" : "—";
    const ttftSub = kpi.firstTokenCount > 0 ? "TTFT " + formatDurationMS(kpi.avgFirstTokenMs) : "TTFT —";

    const cards = [
      { label: t("kpiTokens"), value: formatCompact(kpi.totalTokens), sub: t("kpiTokensSub"), tone: "" },
      { label: t("kpiRequests"), value: String(kpi.requestCount || 0), sub: "avg " + formatCompact(kpi.avgTokensPerReq) + " / req", tone: "" },
      { label: t("kpiCost"), value: formatCost(kpi.totalCost, !!kpi.hasUnpriced), sub: costSub, tone: "" },
      { label: t("kpiCacheHit"), value: hitVal, sub: "read " + formatCompact(kpi.cacheReadTokens), tone: "tone-success" },
      { label: t("kpiSpeed"), value: speedVal, sub: ttftSub, tone: "tone-accent" },
    ];

    // 复用 5 张 KPI 卡片 DOM 原地更新数值，彻底消除销毁重建与延迟显现造成的白洞闪烁。
    if (state.kpiNodes.length !== cards.length) {
      clearNode(el.kpiGrid);
      state.kpiNodes = [];
      for (let i = 0; i < cards.length; i += 1) {
        const card = document.createElement("article");
        card.className = "kpi-card";
        const lbl = document.createElement("div");
        lbl.className = "kpi-label";
        const val = document.createElement("div");
        val.className = "kpi-value";
        const sub = document.createElement("div");
        sub.className = "kpi-sub";
        card.appendChild(lbl);
        card.appendChild(val);
        card.appendChild(sub);
        el.kpiGrid.appendChild(card);
        state.kpiNodes.push({ lbl, val, sub });
      }
    }
    for (let i = 0; i < cards.length; i += 1) {
      const node = state.kpiNodes[i];
      node.lbl.textContent = cards[i].label;
      node.val.className = "kpi-value" + (cards[i].tone ? " " + cards[i].tone : "");
      node.val.textContent = cards[i].value;
      node.sub.textContent = cards[i].sub;
    }
  }

  function formatMonthLabel(month) {
    const m = Math.max(1, Math.min(12, Number(month) || 1));
    if (state.locale === "en") {
      const names = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
      return names[m - 1];
    }
    return m + "月";
  }

  function positionPopover(container, popover, opts) {
    const cw = container.clientWidth || 640;
    const ch = container.clientHeight || 196;
    const pw = popover.offsetWidth || 180;
    const ph = popover.offsetHeight || 64;
    const pad = 8;
    const minTop = typeof opts.minTop === "number" ? opts.minTop : pad;

    let left;
    if (opts.preferAbove) {
      left = opts.anchorX - pw / 2;
      if (left < pad) left = pad;
      if (left + pw > cw - pad) left = Math.max(pad, cw - pw - pad);
    } else {
      const gap = opts.gap || 12;
      const rightEdge = typeof opts.railRight === "number" ? opts.railRight : opts.anchorX;
      const leftEdge = typeof opts.railLeft === "number" ? opts.railLeft : opts.anchorX;
      left = rightEdge + gap;
      if (left + pw > cw - pad) {
        left = leftEdge - pw - gap;
      }
      if (left < pad) left = pad;
    }

    let top;
    if (opts.preferAbove) {
      const aboveTop = opts.anchorY - ph - 10;
      const belowTop = opts.anchorY + (opts.anchorH || 12) + 10;
      // 顶部空间不足（避免遮挡卡片标题与月份轴）时自动翻转至格子正下方弹出。
      top = aboveTop >= minTop ? aboveTop : belowTop;
      if (top + ph > ch - pad) {
        top = Math.max(minTop, ch - ph - pad);
      }
    } else {
      top = opts.anchorY - ph / 2;
      if (top < minTop) top = minTop;
      if (top + ph > ch - pad) top = Math.max(minTop, ch - ph - pad);
    }

    popover.style.left = Math.round(left) + "px";
    popover.style.top = Math.round(top) + "px";
  }

  function renderStackedChart(sc, instantReveal) {
    state.renderSeq += 1;
    const renderID = state.renderSeq;
    state.hoveredBucket = -1;
    state.hoveredSeriesKey = "";

    el.stackedTitle.textContent = t("stackedTitle");
    renderSegmented(
      el.metricSeg,
      [
        { value: "tokens", label: t("metricTokens") },
        { value: "cost", label: t("metricCost") },
        { value: "requests", label: t("metricRequests") },
        { value: "speed", label: t("metricSpeed") },
      ],
      state.filter.metric,
      (val) => {
        if (state.filter.metric === val) return;
        state.filter.metric = val;
        state.hoveredBucket = -1;
        loadReport();
      },
    );
    renderSegmented(
      el.groupSeg,
      [
        { value: "model", label: t("groupModel") },
        { value: "model_provider", label: t("groupModelProvider") },
        { value: "provider", label: t("groupProvider") },
      ],
      state.filter.groupBy,
      (val) => {
        if (state.filter.groupBy === val) return;
        state.filter.groupBy = val;
        state.hiddenStacked.clear();
        state.hoveredBucket = -1;
        loadReport();
      },
    );

    clearNode(el.stackedChart);
    clearNode(el.stackedLegend);

    const series = Array.isArray(sc.series) ? sc.series : [];
    const buckets = Array.isArray(sc.buckets) ? sc.buckets : [];
    if (buckets.length === 0 || series.length === 0) {
      const empty = document.createElement("div");
      empty.className = "miss-empty";
      empty.textContent = t("emptyTitle");
      el.stackedChart.appendChild(empty);
      return;
    }

    const visibleSeries = [];
    for (let i = 0; i < series.length; i += 1) {
      if (!state.hiddenStacked.has(series[i])) {
        visibleSeries.push({ key: series[i], colorIdx: i % 10 });
      }
    }

    let rawMaxY = 0;
    const totalsPerBucket = new Array(buckets.length).fill(0);
    for (let bi = 0; bi < buckets.length; bi += 1) {
      const vals = buckets[bi].values || {};
      let sum = 0;
      for (let si = 0; si < visibleSeries.length; si += 1) {
        const v = Number(vals[visibleSeries[si].key]) || 0;
        if (v > 0) sum += v;
      }
      totalsPerBucket[bi] = sum;
      if (sum > rawMaxY) rawMaxY = sum;
    }
    const tickCount = 3;
    const maxY = rawMaxY > 0 ? niceMax(rawMaxY, tickCount) : 3;

    const width = 680;
    const height = 200;
    const padL = 56;
    const padR = 14;
    const padT = 12;
    const padB = 26;
    const plotW = width - padL - padR;
    const plotH = height - padT - padB;
    const baseY = padT + plotH;

    const svg = svgEl("svg", {
      viewBox: "0 0 " + width + " " + height,
      class: "stacked-svg",
      role: "img",
      "aria-label": t("stackedTitle"),
    });
    const defs = svgEl("defs");
    svg.appendChild(defs);

    for (let ti = 0; ti <= tickCount; ti += 1) {
      const frac = ti / tickCount;
      const y = padT + plotH * (1 - frac);
      svg.appendChild(svgEl("line", { x1: padL, y1: y.toFixed(1), x2: width - padR, y2: y.toFixed(1), class: "grid-line" }));
      const lbl = svgEl("text", { x: padL - 7, y: (y + 3.5).toFixed(1), "text-anchor": "end", class: "axis-label" });
      lbl.textContent = formatAxisMetricValue(sc.metric, maxY * frac);
      svg.appendChild(lbl);
    }

    const slotW = plotW / Math.max(1, buckets.length);
    const barW = Math.max(4, Math.min(30, slotW * 0.68));
    const railW = Math.min(slotW - 2, barW + 12);
    const maxXTicks = 8;
    const xStep = Math.max(1, Math.ceil(buckets.length / maxXTicks));
    const reduced = prefersReducedMotion();

    const colWraps = new Array(buckets.length);
    const railRefs = new Array(buckets.length);
    const allSegRects = [];
    const legendChipsByKey = new Map();

    const popover = document.createElement("div");
    popover.className = "chart-popover";
    popover.setAttribute("role", "status");
    popover.setAttribute("aria-hidden", "true");

    function applySeriesHighlight(focusKey) {
      state.hoveredSeriesKey = focusKey || "";
      for (let i = 0; i < allSegRects.length; i += 1) {
        const rect = allSegRects[i];
        const sk = rect.dataset.series || "";
        const match = !focusKey || sk === focusKey;
        rect.classList.toggle("is-dimmed", !!focusKey && !match);
        rect.classList.toggle("is-series-focus", !!focusKey && match);
      }
      legendChipsByKey.forEach((chip, key) => {
        chip.classList.toggle("is-highlighted", !!focusKey && key === focusKey);
        chip.classList.toggle("is-dimmed", !!focusKey && key !== focusKey && !state.hiddenStacked.has(key));
      });
    }

    function updateStackedPopover(idx) {
      if (idx < 0 || idx >= buckets.length) {
        popover.classList.remove("is-visible");
        popover.setAttribute("aria-hidden", "true");
        return;
      }
      const b = buckets[idx];
      clearNode(popover);

      const head = document.createElement("div");
      head.className = "popover-head";
      const titleEl = document.createElement("span");
      titleEl.className = "popover-title";
      titleEl.textContent = b.label;
      const totEl = document.createElement("span");
      totEl.className = "popover-total";
      totEl.textContent = formatMetricValue(sc.metric, totalsPerBucket[idx]);
      head.appendChild(titleEl);
      head.appendChild(totEl);
      popover.appendChild(head);

      const vals = b.values || {};
      const breakdown = [];
      for (let si = 0; si < visibleSeries.length; si += 1) {
        const item = visibleSeries[si];
        const v = Number(vals[item.key]) || 0;
        if (v > 0) {
          breakdown.push({
            name: item.key === OTHER_SERIES_KEY ? t("otherSeries") : item.key,
            colorIdx: item.colorIdx,
            value: v,
          });
        }
      }
      breakdown.sort((a, bItem) => bItem.value - a.value);

      if (breakdown.length > 0) {
        const list = document.createElement("div");
        list.className = "popover-list";
        const maxRows = 6;
        const shown = Math.min(breakdown.length, maxRows);
        for (let r = 0; r < shown; r += 1) {
          const item = breakdown[r];
          const row = document.createElement("div");
          row.className = "popover-row";
          const dot = document.createElement("span");
          dot.className = "popover-dot c-s" + item.colorIdx;
          const nameEl = document.createElement("span");
          nameEl.className = "popover-name";
          nameEl.textContent = item.name;
          const valEl = document.createElement("span");
          valEl.className = "popover-val";
          valEl.textContent = formatMetricValue(sc.metric, item.value);
          row.appendChild(dot);
          row.appendChild(nameEl);
          row.appendChild(valEl);
          list.appendChild(row);
        }
        if (breakdown.length > maxRows) {
          const more = document.createElement("div");
          more.className = "popover-meta";
          more.textContent = "+" + (breakdown.length - maxRows) + " " + t("moreSeriesSuffix");
          list.appendChild(more);
        }
        popover.appendChild(list);
      }

      const meta = document.createElement("div");
      meta.className = "popover-meta";
      meta.textContent = (b.requests || 0) + " " + t("reqUnit");
      popover.appendChild(meta);

      const svgRect = svg.getBoundingClientRect();
      const chartRect = el.stackedChart.getBoundingClientRect();
      const scaleX = svgRect.width > 0 ? svgRect.width / width : 1;
      const scaleY = svgRect.height > 0 ? svgRect.height / height : 1;
      const cxSvg = padL + idx * slotW + slotW / 2;
      const topFrac = Math.min(1, totalsPerBucket[idx] / maxY);
      const topYSvg = baseY - topFrac * plotH;
      const baseLeft = svgRect.left - chartRect.left;
      const anchorX = baseLeft + cxSvg * scaleX;
      const railLeft = baseLeft + (cxSvg - railW / 2) * scaleX;
      const railRight = baseLeft + (cxSvg + railW / 2) * scaleX;
      const anchorY = (svgRect.top - chartRect.top) + Math.max(padT + 14, topYSvg) * scaleY;

      popover.classList.add("is-visible");
      popover.setAttribute("aria-hidden", "false");
      positionPopover(el.stackedChart, popover, {
        anchorX,
        anchorY,
        railLeft,
        railRight,
        gap: 12,
        preferAbove: false,
      });
    }

    function setHoverBucket(idx) {
      state.hoveredBucket = idx;
      for (let bi = 0; bi < colWraps.length; bi += 1) {
        const wrap = colWraps[bi];
        const rail = railRefs[bi];
        if (rail) rail.classList.toggle("is-active", bi === idx);
        if (wrap) {
          wrap.classList.toggle("is-dimmed", idx >= 0 && bi !== idx);
          wrap.classList.toggle("is-hovered", bi === idx);
        }
      }
      updateStackedPopover(idx);
    }

    const segGap = 1.5;
    const cornerR = Math.min(4, barW * 0.45);
    const staggerMs = buckets.length > 1 ? Math.min(6, Math.floor(48 / buckets.length)) : 0;
    const lastCx = padL + (buckets.length - 1) * slotW + slotW / 2;
    const minLabelGap = 44;
    let lastLabelX = -1e9;

    for (let bi = 0; bi < buckets.length; bi += 1) {
      const b = buckets[bi];
      const cx = padL + bi * slotW + slotW / 2;
      const x = cx - barW / 2;
      const vals = b.values || {};

      const rail = svgEl("rect", {
        x: (cx - railW / 2).toFixed(1),
        y: (padT - 2).toFixed(1),
        width: Math.max(4, railW).toFixed(1),
        height: (plotH + 4).toFixed(1),
        rx: 6,
        class: "bar-hover-rail",
      });
      svg.appendChild(rail);
      railRefs[bi] = rail;

      const activeSegs = [];
      for (let si = 0; si < visibleSeries.length; si += 1) {
        const sItem = visibleSeries[si];
        const v = Number(vals[sItem.key]) || 0;
        if (v > 0) activeSegs.push({ key: sItem.key, colorIdx: sItem.colorIdx, value: v });
      }

      const colWrap = svgEl("g", { class: "bar-col-wrap" });
      if (activeSegs.length > 0) {
        const totalH = Math.max(2, (totalsPerBucket[bi] / maxY) * plotH);
        const topY = baseY - totalH;
        const clipID = "bar-clip-" + renderID + "-" + bi;
        const clipPath = svgEl("clipPath", { id: clipID });
        const effR = Math.min(cornerR, totalH * 0.5);
        clipPath.appendChild(svgEl("rect", {
          x: x.toFixed(1),
          y: topY.toFixed(1),
          width: barW.toFixed(1),
          height: totalH.toFixed(1),
          rx: effR.toFixed(1),
          ry: effR.toFixed(1),
        }));
        if (totalH > effR * 2) {
          clipPath.appendChild(svgEl("rect", {
            x: x.toFixed(1),
            y: (topY + effR).toFixed(1),
            width: barW.toFixed(1),
            height: (totalH - effR).toFixed(1),
          }));
        }
        defs.appendChild(clipPath);

        const colAnim = svgEl("g", {
          class: "bar-col-anim" + (instantReveal ? " is-instant" : ""),
          "clip-path": "url(#" + clipID + ")",
        });
        colAnim.style.transformOrigin = cx.toFixed(1) + "px " + baseY.toFixed(1) + "px";
        if (!reduced && !instantReveal) {
          colAnim.style.animationDelay = Math.min(48, bi * staggerMs) + "ms";
        }

        const totalGapH = Math.max(0, (activeSegs.length - 1) * segGap);
        const usableH = Math.max(activeSegs.length * 1.5, totalH - (totalH > totalGapH + activeSegs.length * 2 ? totalGapH : 0));
        const effGap = totalH > totalGapH + activeSegs.length * 2 ? segGap : 0;
        let curBottom = baseY;
        const sumV = totalsPerBucket[bi] || 1;
        for (let si = 0; si < activeSegs.length; si += 1) {
          const seg = activeSegs[si];
          const isTop = si === activeSegs.length - 1;
          let segH = (seg.value / sumV) * usableH;
          if (segH < 1.5) segH = 1.5;
          let segY = curBottom - segH;
          if (isTop) {
            segY = Math.min(segY, topY);
            segH = Math.max(1.5, curBottom - segY);
          }
          const rect = svgEl("rect", {
            x: x.toFixed(1),
            y: segY.toFixed(1),
            width: barW.toFixed(1),
            height: segH.toFixed(1),
            class: "bar-rect c-s" + seg.colorIdx,
          });
          rect.dataset.series = seg.key;
          colAnim.appendChild(rect);
          allSegRects.push(rect);
          curBottom = segY - effGap;
        }
        colWrap.appendChild(colAnim);
      }
      svg.appendChild(colWrap);
      colWraps[bi] = colWrap;

      const hit = svgEl("rect", {
        x: (padL + bi * slotW).toFixed(1),
        y: padT,
        width: slotW.toFixed(1),
        height: plotH,
        fill: "transparent",
        class: "bar-hit",
      });
      hit.addEventListener("mouseenter", () => setHoverBucket(bi));
      hit.addEventListener("mouseleave", () => setHoverBucket(-1));
      svg.appendChild(hit);

      // 防 X 轴末位叠字：首/尾刻度优先保留，中间常规刻度距前一项和末位均需满足 minLabelGap。
      const isFirst = bi === 0;
      const isLast = bi === buckets.length - 1;
      const canDrawMid = !isFirst && !isLast && bi % xStep === 0 && (cx - lastLabelX >= minLabelGap) && (lastCx - cx >= minLabelGap);
      const canDrawLast = isLast && (isFirst || cx - lastLabelX >= minLabelGap);
      if (isFirst || canDrawMid || canDrawLast) {
        const xl = svgEl("text", { x: cx.toFixed(1), y: height - 6, "text-anchor": "middle", class: "axis-label" });
        xl.textContent = b.label;
        svg.appendChild(xl);
        lastLabelX = cx;
      }
    }

    el.stackedChart.appendChild(svg);
    el.stackedChart.appendChild(popover);

    for (let i = 0; i < series.length; i += 1) {
      const sKey = series[i];
      const hidden = state.hiddenStacked.has(sKey);
      const name = sKey === OTHER_SERIES_KEY ? t("otherSeries") : sKey;
      const totVal = sc.totals ? Number(sc.totals[sKey] || 0) : 0;
      let valText = formatMetricValue(sc.metric, totVal);
      if (sc.metric !== "speed" && sc.shares && Object.prototype.hasOwnProperty.call(sc.shares, sKey)) {
        valText += " (" + (Number(sc.shares[sKey] || 0) * 100).toFixed(1) + "%)";
      }
      const chip = createLegendChip(name, valText, "c-s" + (i % 10), hidden, () => {
        if (state.hiddenStacked.has(sKey)) state.hiddenStacked.delete(sKey);
        else state.hiddenStacked.add(sKey);
        renderStackedChart(sc);
      }, {
        onEnter: () => {
          if (!state.hiddenStacked.has(sKey)) applySeriesHighlight(sKey);
        },
        onLeave: () => applySeriesHighlight(""),
      });
      legendChipsByKey.set(sKey, chip);
      el.stackedLegend.appendChild(chip);
    }
  }

  function createLegendChip(label, valText, colorClass, hidden, onToggle, hoverHandlers) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "legend-chip" + (hidden ? " is-hidden-series" : "");
    btn.setAttribute("aria-pressed", hidden ? "false" : "true");
    const dot = document.createElement("span");
    dot.className = "legend-dot " + colorClass;
    const name = document.createElement("span");
    name.className = "legend-name";
    name.textContent = label;
    const val = document.createElement("span");
    val.className = "legend-val";
    val.textContent = valText;
    btn.appendChild(dot);
    btn.appendChild(name);
    if (valText) btn.appendChild(val);
    btn.addEventListener("click", onToggle);
    if (hoverHandlers && typeof hoverHandlers.onEnter === "function") {
      btn.addEventListener("mouseenter", hoverHandlers.onEnter);
    }
    if (hoverHandlers && typeof hoverHandlers.onLeave === "function") {
      btn.addEventListener("mouseleave", hoverHandlers.onLeave);
    }
    return btn;
  }

  // renderDonutSVG 绘制支持顺时针展开、扇区径向突出与图例双向悬停联动及中心数值动态切换的环形图。
  function renderDonutSVG(container, slices, defaultVal, defaultSub, onHoverKey) {
    clearNode(container);
    const size = 132;
    const cx = 66;
    const cy = 66;
    const r = 47;
    const baseStrokeW = 17;
    const activeStrokeW = 22;
    const circ = 2 * Math.PI * r;
    const svg = svgEl("svg", { viewBox: "0 0 " + size + " " + size, width: size, height: size, class: "donut-svg" });

    svg.appendChild(
      svgEl("circle", {
        cx,
        cy,
        r,
        "stroke-width": baseStrokeW,
        class: "donut-track",
      }),
    );

    let total = 0;
    for (let i = 0; i < slices.length; i += 1) {
      total += slices[i].value;
    }

    const arcByKey = new Map();
    const sliceByKey = new Map();
    const reduced = prefersReducedMotion();
    const targets = [];

    if (total > 0) {
      let offset = 0;
      const gap = slices.length > 1 ? 1.8 : 0;
      for (let i = 0; i < slices.length; i += 1) {
        const sl = slices[i];
        const frac = sl.value / total;
        const arcLen = frac * circ;
        const segLen = Math.max(0, arcLen - gap);
        if (segLen <= 0) {
          offset += arcLen;
          continue;
        }
        const targetDash = segLen.toFixed(2) + " " + Math.max(0, circ - segLen).toFixed(2);
        const targetOffset = (-offset).toFixed(2);
        const arc = svgEl("circle", {
          cx,
          cy,
          r,
          stroke: sl.strokeVar || "currentColor",
          "stroke-width": baseStrokeW,
          "stroke-dasharray": reduced ? targetDash : "0 " + circ.toFixed(2),
          "stroke-dashoffset": reduced ? targetOffset : "0",
          transform: "rotate(-90 " + cx + " " + cy + ")",
          class: "donut-arc",
        });
        arc.dataset.key = sl.key;
        arc.addEventListener("mouseenter", () => {
          setHighlight(sl.key);
          if (onHoverKey) onHoverKey(sl.key);
        });
        arc.addEventListener("mouseleave", () => {
          setHighlight("");
          if (onHoverKey) onHoverKey("");
        });
        svg.appendChild(arc);
        arcByKey.set(sl.key, arc);
        sliceByKey.set(sl.key, sl);
        targets.push({ arc, dash: targetDash, offset: targetOffset });
        offset += arcLen;
      }
    }

    const centerVal = svgEl("text", {
      x: cx,
      y: cy - 1,
      "text-anchor": "middle",
      class: "donut-center-val",
    });
    centerVal.textContent = defaultVal;
    const centerSub = svgEl("text", {
      x: cx,
      y: cy + 13,
      "text-anchor": "middle",
      class: "donut-center-sub",
    });
    centerSub.textContent = defaultSub || t("donutTotal");
    svg.appendChild(centerVal);
    svg.appendChild(centerSub);
    container.appendChild(svg);

    if (!reduced && targets.length > 0) {
      window.requestAnimationFrame(() => {
        window.requestAnimationFrame(() => {
          for (let i = 0; i < targets.length; i += 1) {
            targets[i].arc.setAttribute("stroke-dasharray", targets[i].dash);
            targets[i].arc.setAttribute("stroke-dashoffset", targets[i].offset);
          }
        });
      });
    }

    function setHighlight(activeKey) {
      const hasFocus = !!activeKey && arcByKey.has(activeKey);
      arcByKey.forEach((arc, key) => {
        const active = hasFocus && key === activeKey;
        arc.setAttribute("stroke-width", active ? String(activeStrokeW) : String(baseStrokeW));
        arc.classList.toggle("is-active", active);
        arc.classList.toggle("is-dimmed", hasFocus && !active);
      });
      if (hasFocus) {
        const sl = sliceByKey.get(activeKey);
        const pct = total > 0 ? Math.round((sl.value / total) * 100) : 0;
        centerVal.textContent = sl.formattedVal;
        centerSub.textContent = truncateLabel(sl.label, 6) + " · " + pct + "%";
      } else {
        centerVal.textContent = defaultVal;
        centerSub.textContent = defaultSub || t("donutTotal");
      }
    }

    return { setHighlight };
  }

  function makeBadge(text, tone) {
    const span = document.createElement("span");
    span.className = "badge" + (tone ? " " + tone : "");
    span.textContent = text;
    return span;
  }

  function renderTokenDonut(tb) {
    el.tokenPartsTitle.textContent = t("tokenPartsTitle");
    clearNode(el.cacheShareBadges);
    el.cacheShareBadges.appendChild(
      makeBadge(t("cacheReadShare") + " " + (Number(tb.cacheInputShare || 0) * 100).toFixed(1) + "%", "tone-success"),
    );
    el.cacheShareBadges.appendChild(
      makeBadge(t("cacheWriteShare") + " " + (Number(tb.cacheWriteShare || 0) * 100).toFixed(1) + "%", "tone-info"),
    );
    el.cacheShareBadges.appendChild(
      makeBadge(t("uncachedInputShare") + " " + (Number(tb.uncachedInputShare || 0) * 100).toFixed(1) + "%", ""),
    );

    const allSlices = Array.isArray(tb.slices) ? tb.slices : [];
    const active = [];
    let visibleTotal = 0;
    for (let i = 0; i < allSlices.length; i += 1) {
      const sl = allSlices[i];
      if (!state.hiddenTokenParts.has(sl.key) && sl.value > 0) {
        active.push({
          key: sl.key,
          label: tokenPartLabel(sl.key),
          value: sl.value,
          formattedVal: formatCompact(sl.value),
          strokeVar: "var(--u-s" + (i % 10) + ")",
        });
        visibleTotal += sl.value;
      }
    }

    const chipByKey = new Map();
    function syncLegendHover(activeKey) {
      chipByKey.forEach((chip, key) => {
        chip.classList.toggle("is-highlighted", !!activeKey && key === activeKey);
        chip.classList.toggle("is-dimmed", !!activeKey && key !== activeKey && !state.hiddenTokenParts.has(key));
      });
    }

    const ctrl = renderDonutSVG(el.tokenDonut, active, formatCompact(visibleTotal), t("donutTotal"), syncLegendHover);

    clearNode(el.tokenLegend);
    for (let i = 0; i < allSlices.length; i += 1) {
      const sl = allSlices[i];
      const valText = formatCompact(sl.value) + " (" + Math.round(Number(sl.share || 0) * 100) + "%)";
      const chip = createLegendChip(tokenPartLabel(sl.key), valText, "c-s" + (i % 10), state.hiddenTokenParts.has(sl.key), () => {
        if (state.hiddenTokenParts.has(sl.key)) state.hiddenTokenParts.delete(sl.key);
        else state.hiddenTokenParts.add(sl.key);
        renderTokenDonut(tb);
      }, {
        onEnter: () => {
          if (!state.hiddenTokenParts.has(sl.key) && sl.value > 0) {
            ctrl.setHighlight(sl.key);
            syncLegendHover(sl.key);
          }
        },
        onLeave: () => {
          ctrl.setHighlight("");
          syncLegendHover("");
        },
      });
      chipByKey.set(sl.key, chip);
      el.tokenLegend.appendChild(chip);
    }
  }

  function renderTimingDonut(tm) {
    el.timingTitle.textContent = t("timingTitle");
    const stageVars = ["var(--u-s4)", "var(--u-s2)", "var(--u-s0)", "var(--u-s1)"];
    const stageClasses = ["c-tm0", "c-tm1", "c-tm2", "c-tm3"];
    const allSlices = Array.isArray(tm.slices) ? tm.slices : [];
    const active = [];
    let visibleTotal = 0;
    for (let i = 0; i < allSlices.length; i += 1) {
      const sl = allSlices[i];
      if (!state.hiddenTiming.has(sl.key) && sl.value > 0) {
        active.push({
          key: sl.key,
          label: timingStageLabel(sl.key),
          value: sl.value,
          formattedVal: formatDurationMS(sl.value),
          strokeVar: stageVars[i % stageVars.length],
        });
        visibleTotal += sl.value;
      }
    }

    const chipByKey = new Map();
    function syncLegendHover(activeKey) {
      chipByKey.forEach((chip, key) => {
        chip.classList.toggle("is-highlighted", !!activeKey && key === activeKey);
        chip.classList.toggle("is-dimmed", !!activeKey && key !== activeKey && !state.hiddenTiming.has(key));
      });
    }

    const ctrl = renderDonutSVG(el.timingDonut, active, formatDurationMS(visibleTotal), t("donutTotal"), syncLegendHover);

    clearNode(el.timingLegend);
    for (let i = 0; i < allSlices.length; i += 1) {
      const sl = allSlices[i];
      const valText = formatDurationMS(sl.value) + " (" + Math.round(Number(sl.share || 0) * 100) + "%)";
      const chip = createLegendChip(timingStageLabel(sl.key), valText, stageClasses[i % stageClasses.length], state.hiddenTiming.has(sl.key), () => {
        if (state.hiddenTiming.has(sl.key)) state.hiddenTiming.delete(sl.key);
        else state.hiddenTiming.add(sl.key);
        renderTimingDonut(tm);
      }, {
        onEnter: () => {
          if (!state.hiddenTiming.has(sl.key) && sl.value > 0) {
            ctrl.setHighlight(sl.key);
            syncLegendHover(sl.key);
          }
        },
        onLeave: () => {
          ctrl.setHighlight("");
          syncLegendHover("");
        },
      });
      chipByKey.set(sl.key, chip);
      el.timingLegend.appendChild(chip);
    }

    clearNode(el.timingMeta);
    el.timingMeta.appendChild(makeBadge(t("statSessions") + " " + (tm.sessionCount || 0) + " (" + (tm.archivedSessions || 0) + ")", ""));
    el.timingMeta.appendChild(makeBadge(t("statTurns") + " " + (tm.totalTurns || 0), ""));
    el.timingMeta.appendChild(makeBadge(t("statTools") + " " + (tm.totalTools || 0), ""));
  }

  function renderCacheMiss(cm, instantReveal) {
    el.missTitle.textContent = t("missTitle");
    clearNode(el.missBadges);
    clearNode(el.missBody);

    if (!cm || !cm.missCount) {
      const empty = document.createElement("div");
      empty.className = "miss-empty";
      empty.textContent = t("missEmpty");
      el.missBody.appendChild(empty);
      return;
    }

    el.missBadges.appendChild(
      makeBadge(formatCompact(cm.totalMissTokens) + " (" + (Number(cm.missRate || 0) * 100).toFixed(1) + "%)", "tone-warning"),
    );
    el.missBadges.appendChild(makeBadge("+" + formatCost(cm.totalMissCost, false), "tone-danger"));

    const list = Array.isArray(cm.byCause) ? cm.byCause : [];
    const reduced = prefersReducedMotion();
    let rowIdx = 0;
    for (let i = 0; i < list.length; i += 1) {
      const st = list[i];
      if (!st.count) continue;
      const row = document.createElement("div");
      row.className = "miss-row";
      const head = document.createElement("div");
      head.className = "miss-row-head";
      const cause = document.createElement("span");
      cause.className = "miss-cause";
      cause.textContent = missCauseLabel(st.cause);
      const stat = document.createElement("span");
      stat.className = "miss-stat";
      stat.textContent =
        st.count + "x · " + formatCompact(st.missTokens) + " (" + (Number(st.share || 0) * 100).toFixed(1) + "%) · +" + formatCost(st.missCost, false);
      head.appendChild(cause);
      head.appendChild(stat);

      const barPct = Math.max(2, Math.min(100, Number(st.share || 0) * 100));
      const track = document.createElement("div");
      track.className = "miss-track";
      const fill = document.createElement("div");
      fill.className = "miss-fill" + (instantReveal ? " is-instant" : "");
      fill.style.width = barPct.toFixed(1) + "%";
      if (!reduced && !instantReveal) {
        fill.style.animationDelay = Math.min(72, rowIdx * 24) + "ms";
      }
      track.appendChild(fill);

      row.appendChild(head);
      row.appendChild(track);
      el.missBody.appendChild(row);
      rowIdx += 1;
    }
  }

  function renderHeatmap(hm, animateEntrance) {
    el.heatmapTitle.textContent = t("heatmapTitle");
    el.heatmapNote.textContent = t("heatmapNote");
    el.heatmapReadout.textContent = "";
    clearNode(el.heatmapChart);
    clearNode(el.heatmapLegend);

    const weeks = Number(hm && hm.weeks) || 53;
    const cells = Array.isArray(hm && hm.cells) ? hm.cells : [];
    const monthLabels = Array.isArray(hm && hm.monthLabels) ? hm.monthLabels : [];
    const cellSize = 10;
    const gap = 2.5;
    const topH = 16;
    const step = cellSize + gap;
    const svgW = Math.ceil(weeks * step);
    const svgH = Math.ceil(topH + 7 * step + 2);
    const reduced = prefersReducedMotion();
    const shouldEnter = !!animateEntrance && !reduced;

    const svg = svgEl("svg", {
      viewBox: "0 0 " + svgW + " " + svgH,
      class: "heatmap-svg",
      role: "img",
      "aria-label": t("heatmapTitle"),
    });

    for (let i = 0; i < monthLabels.length; i += 1) {
      const ml = monthLabels[i];
      const lbl = svgEl("text", { x: (ml.week * step).toFixed(1), y: 11, class: "axis-label" });
      lbl.textContent = formatMonthLabel(ml.month);
      svg.appendChild(lbl);
    }

    const heatHost = el.heatmapChart.closest(".card") || el.heatmapChart;
    const oldPop = heatHost.querySelector(":scope > .heatmap-popover");
    if (oldPop && oldPop.parentNode) oldPop.parentNode.removeChild(oldPop);
    const popover = document.createElement("div");
    popover.className = "chart-popover heatmap-popover";
    popover.setAttribute("role", "status");
    popover.setAttribute("aria-hidden", "true");

    function showHeatPopover(c, xSvg, ySvg) {
      clearNode(popover);
      const head = document.createElement("div");
      head.className = "popover-head";
      const dEl = document.createElement("span");
      dEl.className = "popover-title";
      dEl.textContent = c.date;
      const tEl = document.createElement("span");
      tEl.className = "popover-total";
      tEl.textContent = formatCompact(c.tokens) + " tok";
      head.appendChild(dEl);
      head.appendChild(tEl);
      popover.appendChild(head);

      const meta = document.createElement("div");
      meta.className = "popover-meta";
      meta.textContent = formatCost(c.cost, false) + " · " + (c.requests || 0) + " " + t("reqUnit");
      popover.appendChild(meta);

      const svgRect = svg.getBoundingClientRect();
      const hostRect = heatHost.getBoundingClientRect();
      const scaleX = svgRect.width > 0 ? svgRect.width / svgW : 1;
      const scaleY = svgRect.height > 0 ? svgRect.height / svgH : 1;
      const anchorX = (svgRect.left - hostRect.left) + (xSvg + cellSize / 2) * scaleX;
      const anchorY = (svgRect.top - hostRect.top) + ySvg * scaleY;
      // 以热力图网格上沿为安全天花板：前 3 行悬停时自动向下弹出，绝不遮盖卡片标题与月份轴。
      const gridTopY = (svgRect.top - hostRect.top) + topH * scaleY;

      popover.classList.add("is-visible");
      popover.setAttribute("aria-hidden", "false");
      positionPopover(heatHost, popover, {
        anchorX,
        anchorY,
        anchorH: cellSize * scaleY,
        minTop: gridTopY,
        preferAbove: true,
      });
    }

    function hideHeatPopover() {
      popover.classList.remove("is-visible");
      popover.setAttribute("aria-hidden", "true");
    }

    let hoveredRect = null;
    const cellRefs = [];
    for (let i = 0; i < cells.length; i += 1) {
      const c = cells[i];
      if (c.inFuture) continue;
      const rawLvl = Math.max(0, Math.min(4, Number(c.level) || 0));
      const hiddenLvl = state.hiddenHeatLevels.has(rawLvl);
      const lvl = hiddenLvl ? 0 : rawLvl;
      const xPos = c.week * step;
      const yPos = topH + c.weekday * step;
      const rect = svgEl("rect", {
        x: xPos.toFixed(1),
        y: yPos.toFixed(1),
        width: cellSize,
        height: cellSize,
        rx: 2.2,
        class: "hm-cell hm-l" + lvl + (shouldEnter ? " is-entering" : "") + (hiddenLvl ? " is-filtered-out" : ""),
      });
      if (shouldEnter) {
        rect.style.animationDelay = Math.min(48, Math.round((c.week / Math.max(1, weeks)) * 48)) + "ms";
      }
      rect.addEventListener("mouseenter", () => {
        if (hoveredRect) hoveredRect.classList.remove("is-hovered");
        hoveredRect = rect;
        rect.classList.add("is-hovered");
        el.heatmapReadout.textContent =
          c.date + " · " + formatCompact(c.tokens) + " tok · " + formatCost(c.cost, false) + " · " + (c.requests || 0) + " req";
        showHeatPopover(c, xPos, yPos);
      });
      rect.addEventListener("mouseleave", () => {
        rect.classList.remove("is-hovered");
        if (hoveredRect === rect) hoveredRect = null;
        el.heatmapReadout.textContent = "";
        hideHeatPopover();
      });
      svg.appendChild(rect);
      cellRefs.push({ rect, rawLvl });
    }
    el.heatmapChart.appendChild(svg);
    heatHost.appendChild(popover);

    function syncHeatmapFilterVisual() {
      for (let i = 0; i < cellRefs.length; i += 1) {
        const entry = cellRefs[i];
        const isHidden = state.hiddenHeatLevels.has(entry.rawLvl);
        const effLvl = isHidden ? 0 : entry.rawLvl;
        entry.rect.setAttribute(
          "class",
          "hm-cell hm-l" + effLvl + (isHidden ? " is-filtered-out" : "") + (entry.rect === hoveredRect ? " is-hovered" : ""),
        );
      }
    }

    for (let lvl = 0; lvl < 5; lvl += 1) {
      const level = lvl;
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "hm-lvl-btn" + (state.hiddenHeatLevels.has(level) ? " is-hidden-lvl" : "");
      const swatch = document.createElement("span");
      swatch.className = "hm-swatch hm-l" + level;
      const txt = document.createElement("span");
      txt.textContent = "L" + level;
      btn.appendChild(swatch);
      btn.appendChild(txt);
      btn.addEventListener("click", () => {
        if (state.hiddenHeatLevels.has(level)) state.hiddenHeatLevels.delete(level);
        else state.hiddenHeatLevels.add(level);
        btn.classList.toggle("is-hidden-lvl", state.hiddenHeatLevels.has(level));
        syncHeatmapFilterVisual();
      });
      el.heatmapLegend.appendChild(btn);
    }
  }

  function setSkeletonVisible(visible) {
    if (!el.loadingSkeleton) return;
    el.loadingSkeleton.classList.toggle("is-hidden", !visible);
    el.loadingSkeleton.setAttribute("aria-busy", visible ? "true" : "false");
  }

  function clearRefreshDelay() {
    if (state.refreshDelayTimer) {
      window.clearTimeout(state.refreshDelayTimer);
      state.refreshDelayTimer = null;
    }
  }

  function renderReport(initialReveal) {
    renderToolbar();
    const rep = state.report;
    if (!rep) {
      setSkeletonVisible(false);
      el.emptyState.classList.add("is-hidden");
      el.contentPanels.classList.add("is-hidden");
      scheduleResize();
      return;
    }

    const isEmpty = (!rep.kpi || !rep.kpi.requestCount) && (!rep.heatmap || !rep.heatmap.activeDays);
    setSkeletonVisible(false);
    el.emptyState.classList.toggle("is-hidden", !isEmpty);
    el.contentPanels.classList.toggle("is-hidden", isEmpty);

    if (isEmpty) {
      el.emptyTitle.textContent = t("emptyTitle");
      el.emptySub.textContent = t("emptySub");
      scheduleResize();
      return;
    }

    // 首次揭幕时直接完整到位（配合宿主 180ms 原生骨架 Cross-Fade 丝滑显影，零空洞零割裂）。
    renderKPI(rep.kpi || {});
    renderStackedChart(rep.stacked || {}, !!initialReveal);
    renderTokenDonut(rep.tokenParts || {});
    renderTimingDonut(rep.timing || {});
    renderCacheMiss(rep.cacheMiss || {}, !!initialReveal);
    renderHeatmap(rep.heatmap || {}, !initialReveal);
    scheduleResize();
  }

  function setAutoRefresh(sec) {
    state.refreshSec = sec;
    if (state.refreshTimer) {
      window.clearInterval(state.refreshTimer);
      state.refreshTimer = null;
    }
    if (sec > 0) {
      state.refreshTimer = window.setInterval(() => {
        if (!state.loading && !document.hidden) {
          // 自动定时刷新走后台静默模式，绝不切回骨架屏打断用户悬停看图。
          loadReport({ silent: true });
        }
      }, sec * 1000);
    }
  }

  async function loadReport(opts) {
    if (!window.plume || !window.plume.remote) return;
    const silent = !!(opts && opts.silent);
    const isFirstLoad = !state.hasLoadedOnce && !state.report;
    const seq = ++state.querySeq;

    clearRefreshDelay();
    if (!silent) {
      state.loading = true;
      updateActionButtons();
      showError("");
      if (isFirstLoad) {
        setSkeletonVisible(true);
        el.emptyState.classList.add("is-hidden");
        el.contentPanels.classList.add("is-hidden");
        scheduleResize();
      } else {
        // 已有数据时原地保持 5 张卡片与图表稳定展示，绝不在 150ms 级本地查询中拆页闪骨架造成抖动；
        // 仅极端慢查询超过 600ms 才温和退回等高统一骨架屏。
        state.refreshDelayTimer = window.setTimeout(() => {
          state.refreshDelayTimer = null;
          if (state.loading && seq === state.querySeq) {
            setSkeletonVisible(true);
            el.emptyState.classList.add("is-hidden");
            el.contentPanels.classList.add("is-hidden");
          }
        }, 600);
      }
    }

    try {
      const resp = await window.plume.remote.call("usage.query", { filter: buildFilterPayload() });
      if (seq !== state.querySeq) return;
      clearRefreshDelay();
      if (resp && typeof resp.locale === "string" && I18N[resp.locale]) {
        state.locale = resp.locale;
        document.documentElement.lang = resp.locale;
      }
      state.providers = Array.isArray(resp && resp.providers)
        ? resp.providers
        : (resp && resp.report && Array.isArray(resp.report.providers) ? resp.report.providers : []);
      state.report = resp && resp.report ? resp.report : null;
      const wasFirst = !state.hasLoadedOnce;
      state.hasLoadedOnce = true;
      renderReport(wasFirst);
      if (wasFirst) {
        await signalSurfaceReady();
      }
    } catch (err) {
      if (seq !== state.querySeq) return;
      clearRefreshDelay();
      setSkeletonVisible(false);
      if (!silent) {
        showError(err && err.message ? err.message : String(err || "Query failed"));
      }
      scheduleResize();
      if (!state.readySignaled) {
        await signalSurfaceReady();
      }
    } finally {
      if (seq === state.querySeq) {
        state.loading = false;
        updateActionButtons();
      }
    }
  }

  async function handleExportCSVClick() {
    if (state.exportBusy || state.loading || !state.report || !state.report.filteredCount) return;
    if (!window.plume || typeof window.plume.pickDirectory !== "function" || !window.plume.remote) return;
    state.exportBusy = true;
    updateActionButtons();
    showError("");
    try {
      // 在真实点击处理器中立即经 Bridge 申请带 GestureToken 的原生目录选择授权。
      const picked = await window.plume.pickDirectory({ title: t("pickExportDirTitle") });
      if (!picked || picked.cancelled || !picked.path) {
        return;
      }
      await window.plume.remote.call("usage.exportCsv", {
        dir: picked.path,
        filter: buildFilterPayload(),
      });
    } catch (err) {
      const msg = err && err.message ? err.message : String(err || "Export failed");
      showError(msg);
      if (window.plume && typeof window.plume.notify === "function") {
        window.plume.notify(msg, { type: "error" }).catch(() => {});
      }
    } finally {
      state.exportBusy = false;
      updateActionButtons();
      scheduleResize();
    }
  }

  function bindEvents() {
    el.refreshBtn.addEventListener("click", () => loadReport());
    el.exportBtn.addEventListener("click", handleExportCSVClick);

    el.providerSelect.addEventListener("change", () => {
      state.filter.provider = el.providerSelect.value || "";
      state.hoveredBucket = -1;
      loadReport();
    });

    el.searchInput.addEventListener("input", () => {
      state.filter.query = el.searchInput.value || "";
      el.searchClear.classList.toggle("is-hidden", !state.filter.query);
      if (state.searchDebounce) window.clearTimeout(state.searchDebounce);
      state.searchDebounce = window.setTimeout(() => loadReport(), 180);
    });

    el.searchClear.addEventListener("click", () => {
      el.searchInput.value = "";
      state.filter.query = "";
      el.searchClear.classList.add("is-hidden");
      loadReport();
    });

    el.customStart.addEventListener("change", () => {
      state.filter.customStart = el.customStart.value || "";
      loadReport();
    });
    el.customEnd.addEventListener("change", () => {
      state.filter.customEnd = el.customEnd.value || "";
      loadReport();
    });

    if (typeof ResizeObserver === "function" && el.root) {
      const ro = new ResizeObserver(() => scheduleResize());
      ro.observe(el.root);
    }
  }

  watchHostTheme();
  bindEvents();
  renderToolbar();
  loadReport();
})();
