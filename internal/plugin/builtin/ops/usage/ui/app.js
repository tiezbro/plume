(() => {
  "use strict";

  const SVG_NS = "http://www.w3.org/2000/svg";
  const OTHER_SERIES_KEY = "__other__";
  const REFRESH_STEPS = [0, 5, 30, 60];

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
    querySeq: 0,
    lastHeight: 0,
    report: null,
    providers: [],
    hoveredBucket: -1,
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
    contentPanels: document.getElementById("content-panels"),
    kpiGrid: document.getElementById("kpi-grid"),
    stackedTitle: document.getElementById("stacked-title"),
    metricSeg: document.getElementById("metric-seg"),
    groupSeg: document.getElementById("group-seg"),
    stackedTip: document.getElementById("stacked-tip"),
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

  function formatCompact(v) {
    const n = Number(v) || 0;
    const av = Math.abs(n);
    if (av >= 1e9) return (n / 1e9).toFixed(2) + "B";
    if (av >= 1e6) return (n / 1e6).toFixed(2) + "M";
    if (av >= 1e3) return (n / 1e3).toFixed(1) + "K";
    return String(Math.round(n));
  }

  function formatCost(v, unpriced) {
    const n = Number(v) || 0;
    const prefix = unpriced ? "≥ $" : "$";
    if (n > 0 && n < 0.01) return prefix + n.toFixed(4);
    return prefix + n.toFixed(2);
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
    if (!window.plume || typeof window.plume.resize !== "function" || !el.root) return;
    const raw = Math.ceil(el.root.scrollHeight + 16);
    const clamped = Math.max(320, Math.min(2400, raw));
    if (Math.abs(clamped - state.lastHeight) < 2) return;
    state.lastHeight = clamped;
    window.plume.resize(clamped).catch(() => {});
  }

  function scheduleResize() {
    window.requestAnimationFrame(notifyResize);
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
    clearNode(el.kpiGrid);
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

    for (let i = 0; i < cards.length; i += 1) {
      const card = document.createElement("article");
      card.className = "kpi-card";
      const lbl = document.createElement("div");
      lbl.className = "kpi-label";
      lbl.textContent = cards[i].label;
      const val = document.createElement("div");
      val.className = "kpi-value" + (cards[i].tone ? " " + cards[i].tone : "");
      val.textContent = cards[i].value;
      const sub = document.createElement("div");
      sub.className = "kpi-sub";
      sub.textContent = cards[i].sub;
      card.appendChild(lbl);
      card.appendChild(val);
      card.appendChild(sub);
      el.kpiGrid.appendChild(card);
    }
  }

  function renderStackedChart(sc) {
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
    el.stackedTip.textContent = "";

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

    let maxY = 0;
    const totalsPerBucket = new Array(buckets.length).fill(0);
    for (let bi = 0; bi < buckets.length; bi += 1) {
      const vals = buckets[bi].values || {};
      let sum = 0;
      for (let si = 0; si < visibleSeries.length; si += 1) {
        const v = Number(vals[visibleSeries[si].key]) || 0;
        if (v > 0) sum += v;
      }
      totalsPerBucket[bi] = sum;
      if (sum > maxY) maxY = sum;
    }
    if (maxY <= 0) maxY = 1;

    const width = 680;
    const height = 196;
    const padL = 56;
    const padR = 12;
    const padT = 10;
    const padB = 26;
    const plotW = width - padL - padR;
    const plotH = height - padT - padB;
    const svg = svgEl("svg", {
      viewBox: "0 0 " + width + " " + height,
      class: "stacked-svg",
      role: "img",
      "aria-label": t("stackedTitle"),
    });

    const tickCount = 4;
    for (let ti = 0; ti <= tickCount; ti += 1) {
      const frac = ti / tickCount;
      const y = padT + plotH * (1 - frac);
      svg.appendChild(svgEl("line", { x1: padL, y1: y, x2: width - padR, y2: y, class: "grid-line" }));
      const lbl = svgEl("text", { x: padL - 6, y: y + 3.5, "text-anchor": "end", class: "axis-label" });
      lbl.textContent = formatMetricValue(sc.metric, maxY * frac);
      svg.appendChild(lbl);
    }

    const slotW = plotW / Math.max(1, buckets.length);
    const barW = Math.max(3, Math.min(28, slotW * 0.72));
    const maxXTicks = 8;
    const xStep = Math.max(1, Math.ceil(buckets.length / maxXTicks));
    const rectRefsByBucket = new Array(buckets.length);

    function setHoverBucket(idx) {
      state.hoveredBucket = idx;
      for (let bi = 0; bi < rectRefsByBucket.length; bi += 1) {
        const list = rectRefsByBucket[bi];
        if (!list) continue;
        const dim = idx >= 0 && bi !== idx;
        for (let k = 0; k < list.length; k += 1) {
          list[k].classList.toggle("is-dimmed", dim);
        }
      }
      if (idx >= 0 && idx < buckets.length) {
        const b = buckets[idx];
        el.stackedTip.textContent =
          b.label + " · " + formatMetricValue(sc.metric, totalsPerBucket[idx]) + " (" + (b.requests || 0) + " req)";
      } else {
        el.stackedTip.textContent = "";
      }
    }

    for (let bi = 0; bi < buckets.length; bi += 1) {
      const b = buckets[bi];
      const cx = padL + bi * slotW + slotW / 2;
      const x = cx - barW / 2;
      let accY = 0;
      const bucketRects = [];
      const vals = b.values || {};
      for (let si = 0; si < visibleSeries.length; si += 1) {
        const sItem = visibleSeries[si];
        const v = Number(vals[sItem.key]) || 0;
        if (v <= 0) continue;
        const segH = Math.max(1, (v / maxY) * plotH);
        const y = padT + plotH - ((accY + v) / maxY) * plotH;
        const rect = svgEl("rect", {
          x: x.toFixed(1),
          y: y.toFixed(1),
          width: barW.toFixed(1),
          height: segH.toFixed(1),
          rx: 1.5,
          class: "bar-rect c-s" + sItem.colorIdx,
        });
        svg.appendChild(rect);
        bucketRects.push(rect);
        accY += v;
      }
      rectRefsByBucket[bi] = bucketRects;

      const hit = svgEl("rect", {
        x: (padL + bi * slotW).toFixed(1),
        y: padT,
        width: slotW.toFixed(1),
        height: plotH,
        fill: "transparent",
      });
      hit.addEventListener("mouseenter", () => setHoverBucket(bi));
      hit.addEventListener("mouseleave", () => setHoverBucket(-1));
      svg.appendChild(hit);

      if (bi % xStep === 0 || bi === buckets.length - 1) {
        const xl = svgEl("text", { x: cx.toFixed(1), y: height - 6, "text-anchor": "middle", class: "axis-label" });
        xl.textContent = b.label;
        svg.appendChild(xl);
      }
    }

    el.stackedChart.appendChild(svg);

    for (let i = 0; i < series.length; i += 1) {
      const sKey = series[i];
      const hidden = state.hiddenStacked.has(sKey);
      const name = sKey === OTHER_SERIES_KEY ? t("otherSeries") : sKey;
      const totVal = sc.totals ? Number(sc.totals[sKey] || 0) : 0;
      let valText = formatMetricValue(sc.metric, totVal);
      if (sc.metric !== "speed" && sc.shares && Object.prototype.hasOwnProperty.call(sc.shares, sKey)) {
        valText += " (" + (Number(sc.shares[sKey] || 0) * 100).toFixed(1) + "%)";
      }
      el.stackedLegend.appendChild(
        createLegendChip(name, valText, "c-s" + (i % 10), hidden, () => {
          if (state.hiddenStacked.has(sKey)) state.hiddenStacked.delete(sKey);
          else state.hiddenStacked.add(sKey);
          renderStackedChart(sc);
        }),
      );
    }
  }

  function createLegendChip(label, valText, colorClass, hidden, onToggle) {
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
    return btn;
  }

  function renderDonutSVG(container, slices, centerText) {
    clearNode(container);
    const size = 124;
    const cx = 62;
    const cy = 62;
    const r = 46;
    const strokeW = 18;
    const circ = 2 * Math.PI * r;
    const svg = svgEl("svg", { viewBox: "0 0 " + size + " " + size, width: size, height: size });

    svg.appendChild(
      svgEl("circle", {
        cx,
        cy,
        r,
        "stroke-width": strokeW,
        class: "donut-track",
      }),
    );

    let total = 0;
    for (let i = 0; i < slices.length; i += 1) {
      total += slices[i].value;
    }

    if (total > 0) {
      let offset = 0;
      const gap = slices.length > 1 ? 1.5 : 0;
      for (let i = 0; i < slices.length; i += 1) {
        const segLen = Math.max(0, (slices[i].value / total) * circ - gap);
        if (segLen <= 0) {
          offset += (slices[i].value / total) * circ;
          continue;
        }
        const arc = svgEl("circle", {
          cx,
          cy,
          r,
          fill: "none",
          stroke: slices[i].strokeVar || "currentColor",
          "stroke-width": strokeW,
          "stroke-dasharray": segLen.toFixed(2) + " " + (circ - segLen).toFixed(2),
          "stroke-dashoffset": (-offset).toFixed(2),
          transform: "rotate(-90 " + cx + " " + cy + ")",
        });
        svg.appendChild(arc);
        offset += (slices[i].value / total) * circ;
      }
    }

    const txt = svgEl("text", {
      x: cx,
      y: cy + 4,
      "text-anchor": "middle",
      class: "donut-center-text",
    });
    txt.textContent = centerText;
    svg.appendChild(txt);
    container.appendChild(svg);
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
        active.push({ value: sl.value, colorClass: "", strokeVar: "var(--u-s" + (i % 10) + ")" });
        visibleTotal += sl.value;
      }
    }
    renderDonutSVG(el.tokenDonut, active, formatCompact(visibleTotal));

    clearNode(el.tokenLegend);
    for (let i = 0; i < allSlices.length; i += 1) {
      const sl = allSlices[i];
      const valText = formatCompact(sl.value) + " (" + Math.round(Number(sl.share || 0) * 100) + "%)";
      el.tokenLegend.appendChild(
        createLegendChip(tokenPartLabel(sl.key), valText, "c-s" + (i % 10), state.hiddenTokenParts.has(sl.key), () => {
          if (state.hiddenTokenParts.has(sl.key)) state.hiddenTokenParts.delete(sl.key);
          else state.hiddenTokenParts.add(sl.key);
          renderTokenDonut(tb);
        }),
      );
    }
  }

  function renderTimingDonut(tm) {
    el.timingTitle.textContent = t("timingTitle");
    const stageVars = ["var(--u-s2)", "var(--u-s3)", "var(--u-s0)", "var(--u-s1)"];
    const stageClasses = ["c-tm0", "c-tm1", "c-tm2", "c-tm3"];
    const allSlices = Array.isArray(tm.slices) ? tm.slices : [];
    const active = [];
    let visibleTotal = 0;
    for (let i = 0; i < allSlices.length; i += 1) {
      const sl = allSlices[i];
      if (!state.hiddenTiming.has(sl.key) && sl.value > 0) {
        active.push({ value: sl.value, colorClass: "", strokeVar: stageVars[i % stageVars.length] });
        visibleTotal += sl.value;
      }
    }
    renderDonutSVG(el.timingDonut, active, formatDurationMS(visibleTotal));

    clearNode(el.timingLegend);
    for (let i = 0; i < allSlices.length; i += 1) {
      const sl = allSlices[i];
      const valText = formatDurationMS(sl.value) + " (" + Math.round(Number(sl.share || 0) * 100) + "%)";
      el.timingLegend.appendChild(
        createLegendChip(timingStageLabel(sl.key), valText, stageClasses[i % stageClasses.length], state.hiddenTiming.has(sl.key), () => {
          if (state.hiddenTiming.has(sl.key)) state.hiddenTiming.delete(sl.key);
          else state.hiddenTiming.add(sl.key);
          renderTimingDonut(tm);
        }),
      );
    }

    clearNode(el.timingMeta);
    el.timingMeta.appendChild(makeBadge(t("statSessions") + " " + (tm.sessionCount || 0) + " (" + (tm.archivedSessions || 0) + ")", ""));
    el.timingMeta.appendChild(makeBadge(t("statTurns") + " " + (tm.totalTurns || 0), ""));
    el.timingMeta.appendChild(makeBadge(t("statTools") + " " + (tm.totalTools || 0), ""));
  }

  function renderCacheMiss(cm) {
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
      const barSvg = svgEl("svg", { viewBox: "0 0 100 6", preserveAspectRatio: "none", class: "miss-bar-svg" });
      barSvg.appendChild(svgEl("rect", { x: 0, y: 0, width: 100, height: 6, rx: 3, class: "miss-bar-track" }));
      barSvg.appendChild(svgEl("rect", { x: 0, y: 0, width: barPct.toFixed(1), height: 6, rx: 3, class: "miss-bar-fill" }));

      row.appendChild(head);
      row.appendChild(barSvg);
      el.missBody.appendChild(row);
    }
  }

  function renderHeatmap(hm) {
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

    const svg = svgEl("svg", {
      viewBox: "0 0 " + svgW + " " + svgH,
      class: "heatmap-svg",
      role: "img",
      "aria-label": t("heatmapTitle"),
    });

    for (let i = 0; i < monthLabels.length; i += 1) {
      const ml = monthLabels[i];
      const lbl = svgEl("text", { x: (ml.week * step).toFixed(1), y: 11, class: "axis-label" });
      lbl.textContent = ml.month + "M";
      svg.appendChild(lbl);
    }

    let hoveredRect = null;
    for (let i = 0; i < cells.length; i += 1) {
      const c = cells[i];
      if (c.inFuture) continue;
      const lvl = state.hiddenHeatLevels.has(c.level) ? 0 : Math.max(0, Math.min(4, Number(c.level) || 0));
      const rect = svgEl("rect", {
        x: (c.week * step).toFixed(1),
        y: (topH + c.weekday * step).toFixed(1),
        width: cellSize,
        height: cellSize,
        rx: 2,
        class: "hm-cell hm-l" + lvl,
      });
      rect.addEventListener("mouseenter", () => {
        if (hoveredRect) hoveredRect.classList.remove("is-hovered");
        hoveredRect = rect;
        rect.classList.add("is-hovered");
        el.heatmapReadout.textContent =
          c.date + " · " + formatCompact(c.tokens) + " tok · " + formatCost(c.cost, false) + " · " + (c.requests || 0) + " req";
      });
      rect.addEventListener("mouseleave", () => {
        rect.classList.remove("is-hovered");
        if (hoveredRect === rect) hoveredRect = null;
        el.heatmapReadout.textContent = "";
      });
      svg.appendChild(rect);
    }
    el.heatmapChart.appendChild(svg);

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
        renderHeatmap(hm);
      });
      el.heatmapLegend.appendChild(btn);
    }
  }

  function renderReport() {
    renderToolbar();
    const rep = state.report;
    if (!rep) {
      el.emptyState.classList.add("is-hidden");
      el.contentPanels.classList.add("is-hidden");
      scheduleResize();
      return;
    }

    const isEmpty = (!rep.kpi || !rep.kpi.requestCount) && (!rep.heatmap || !rep.heatmap.activeDays);
    el.emptyState.classList.toggle("is-hidden", !isEmpty);
    el.contentPanels.classList.toggle("is-hidden", isEmpty);

    if (isEmpty) {
      el.emptyTitle.textContent = t("emptyTitle");
      el.emptySub.textContent = t("emptySub");
      scheduleResize();
      return;
    }

    renderKPI(rep.kpi || {});
    renderStackedChart(rep.stacked || {});
    renderTokenDonut(rep.tokenParts || {});
    renderTimingDonut(rep.timing || {});
    renderCacheMiss(rep.cacheMiss || {});
    renderHeatmap(rep.heatmap || {});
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
          loadReport();
        }
      }, sec * 1000);
    }
  }

  async function loadReport() {
    if (!window.plume || !window.plume.remote) return;
    const seq = ++state.querySeq;
    state.loading = true;
    updateActionButtons();
    showError("");
    try {
      const resp = await window.plume.remote.call("usage.query", { filter: buildFilterPayload() });
      if (seq !== state.querySeq) return;
      if (resp && typeof resp.locale === "string" && I18N[resp.locale]) {
        state.locale = resp.locale;
        document.documentElement.lang = resp.locale;
      }
      state.providers = Array.isArray(resp && resp.providers)
        ? resp.providers
        : (resp && resp.report && Array.isArray(resp.report.providers) ? resp.report.providers : []);
      state.report = resp && resp.report ? resp.report : null;
      renderReport();
    } catch (err) {
      if (seq !== state.querySeq) return;
      showError(err && err.message ? err.message : String(err || "Query failed"));
      scheduleResize();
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

  bindEvents();
  renderToolbar();
  loadReport();
})();
