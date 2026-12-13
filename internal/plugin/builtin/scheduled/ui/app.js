(() => {
  "use strict";

  const RENDER_BATCH_SIZE = 60;
  const DAILY_TIME_RE = /^([01]\d|2[0-3]):([0-5]\d)$/;

  const I18N = {
    "zh-Hans": {
      title: "定时任务",
      intro: "定时自动发起新会话执行提示词。启动 5 秒后对错过的启用任务补跑一次，上次会话未结束时不叠跑。",
      newTask: "新建任务",
      checkDue: "立即检查到期",
      markAllSeen: "全部标为已看",
      refresh: "刷新",
      filterAll: "全部",
      filterEnabled: "已启用",
      filterFailed: "未看失败",
      searchPlaceholder: "搜索任务名称、提示词或工作区…",
      statTotal: "任务总数",
      statEnabled: "已启用",
      statUnseen: "未看失败",
      emptyTitle: "还没有安排定时任务。",
      emptyHint: "常见用途：每天早上审一遍未提交改动、每小时跑一次测试并报告失败。",
      emptyFiltered: "当前筛选条件下没有匹配的定时任务。",
      daily: "每天",
      every: "每隔",
      minutes: "分钟",
      statusRunning: "正在执行",
      statusDone: "已完成",
      statusFailed: "失败",
      statusIdle: "未运行",
      badgeUnseen: "未查看失败",
      paused: "已停用",
      never: "从未",
      lastRun: "上次运行：",
      nextRun: "下次运行：",
      noWorkspace: "（未设置工作区）",
      runNow: "立即运行",
      edit: "编辑",
      remove: "删除",
      markSeen: "标为已看",
      openSession: "打开关联会话",
      enableLabel: "启用定时任务",
      failedPrefix: "失败：",
      unknownErr: "未知错误",
      bannerUnseen: (n) => "有 " + n + " 个定时任务最近运行失败尚未查看。",
      bannerFilterFailed: "仅看失败",
      loadMore: (rem) => "加载更多（剩余 " + rem + " 条）",
      listProgress: (shown, total) => "已显示 " + shown + " / " + total + " 条任务",
      editorCreateTitle: "新建定时任务",
      editorEditTitle: "编辑定时任务",
      fieldName: "任务名称",
      fieldPrompt: "提示词",
      fieldKind: "调度周期",
      fieldDailyTime: "每天运行时间（24 小时制 HH:MM）",
      fieldInterval: "间隔分钟数（1–1440）",
      fieldCwd: "工作区目录（可选）",
      pickCwd: "选择目录",
      pickCwdTitle: "选择任务工作区目录",
      defaultTaskName: "新任务",
      defaultPrompt: "检查一下未提交的改动，指出其中的问题。",
      cancel: "取消",
      save: "保存",
      deleteTitle: (name) => "删除「" + name + "」？",
      deleteDetail: "这条定时任务不会再运行，它的提示词和时间设置会一起删掉；已经跑出来的会话会保留。",
      errNameRequired: "请填写任务名称。",
      errPromptRequired: "请填写任务提示词。",
      errDailyTime: "每日运行时间必须为 24 小时制 HH:MM（00:00–23:59）。",
      errInterval: "间隔分钟数必须为 1 至 1440 的整数。",
      toastRunStarted: "已触发定时任务执行。",
      toastCheckNone: "当前没有到期的定时任务。",
      toastCheckTriggered: (n) => "已触发 " + n + " 个到期定时任务。",
    },
    en: {
      title: "Scheduled Tasks",
      intro: "Start a conversation on a schedule and run a prompt in it. Catches up missed enabled tasks once 5s after launch and skips overlapping runs.",
      newTask: "New Task",
      checkDue: "Check Due",
      markAllSeen: "Mark All Seen",
      refresh: "Refresh",
      filterAll: "All",
      filterEnabled: "Enabled",
      filterFailed: "Unseen Failures",
      searchPlaceholder: "Search name, prompt, or workspace…",
      statTotal: "Total",
      statEnabled: "Enabled",
      statUnseen: "Unseen Failures",
      emptyTitle: "Nothing scheduled yet.",
      emptyHint: "Common uses: review uncommitted changes each morning, or run tests hourly and report failures.",
      emptyFiltered: "No scheduled tasks match the current filter.",
      daily: "Daily",
      every: "Every",
      minutes: "minutes",
      statusRunning: "Working",
      statusDone: "Done",
      statusFailed: "Failed",
      statusIdle: "Idle",
      badgeUnseen: "Unseen failure",
      paused: "Paused",
      never: "Never",
      lastRun: "Last run: ",
      nextRun: "Next run: ",
      noWorkspace: "(no workspace set)",
      runNow: "Run Now",
      edit: "Edit",
      remove: "Delete",
      markSeen: "Mark Seen",
      openSession: "Open Session",
      enableLabel: "Enable scheduled task",
      failedPrefix: "Failed: ",
      unknownErr: "unknown error",
      bannerUnseen: (n) => n + (n === 1 ? " scheduled task failed and needs review." : " scheduled tasks failed and need review."),
      bannerFilterFailed: "Show Failed",
      loadMore: (rem) => "Load more (" + rem + " remaining)",
      listProgress: (shown, total) => "Showing " + shown + " of " + total + " tasks",
      editorCreateTitle: "New Scheduled Task",
      editorEditTitle: "Edit Scheduled Task",
      fieldName: "Task Name",
      fieldPrompt: "Prompt",
      fieldKind: "Schedule",
      fieldDailyTime: "Time of Day (24h HH:MM)",
      fieldInterval: "Interval Minutes (1–1440)",
      fieldCwd: "Workspace Directory (Optional)",
      pickCwd: "Browse",
      pickCwdTitle: "Select Task Workspace Directory",
      defaultTaskName: "New task",
      defaultPrompt: "Look over the uncommitted changes and tell me what is wrong with them.",
      cancel: "Cancel",
      save: "Save",
      deleteTitle: (name) => 'Delete "' + name + '"?',
      deleteDetail: "This scheduled task will no longer run and its prompt and timing will be removed. Conversations it already produced stay.",
      errNameRequired: "Task name is required.",
      errPromptRequired: "Task prompt is required.",
      errDailyTime: "Time of day must be 24-hour HH:MM (00:00–23:59).",
      errInterval: "Interval minutes must be an integer between 1 and 1440.",
      toastRunStarted: "Scheduled task run started.",
      toastCheckNone: "No scheduled tasks are currently due.",
      toastCheckTriggered: (n) => "Triggered " + n + (n === 1 ? " due scheduled task." : " due scheduled tasks."),
    },
  };

  const state = {
    locale: "zh-Hans",
    tasks: [],
    filtered: [],
    sessionStatus: {},
    unseenCount: 0,
    serverNowMs: 0,
    filter: "all",
    query: "",
    renderedCount: 0,
    loading: false,
    busyTaskIds: new Set(),
    focusTaskId: "",
    editingTaskId: "",
    editingProjectId: "",
    editingOriginCwd: "",
    editorKind: "daily",
    deletingTask: null,
    searchTimer: null,
    lastHeight: 0,
  };

  const el = {
    root: document.getElementById("scheduled-root"),
    pageTitle: document.getElementById("page-title"),
    pageIntro: document.getElementById("page-intro"),
    statsRow: document.getElementById("stats-row"),
    btnNew: document.getElementById("btn-new"),
    btnCheckDue: document.getElementById("btn-check-due"),
    btnMarkAllSeen: document.getElementById("btn-mark-all-seen"),
    btnRefresh: document.getElementById("btn-refresh"),
    filterSeg: document.getElementById("filter-seg"),
    searchInput: document.getElementById("search-input"),
    searchClear: document.getElementById("search-clear"),
    failureBanner: document.getElementById("failure-banner"),
    failureBannerText: document.getElementById("failure-banner-text"),
    btnBannerFilter: document.getElementById("btn-banner-filter"),
    btnBannerSeen: document.getElementById("btn-banner-seen"),
    statusBanner: document.getElementById("status-banner"),
    emptyState: document.getElementById("empty-state"),
    emptyTitle: document.getElementById("empty-title"),
    emptyHint: document.getElementById("empty-hint"),
    btnEmptyNew: document.getElementById("btn-empty-new"),
    taskList: document.getElementById("task-list"),
    listFooter: document.getElementById("list-footer"),
    listProgress: document.getElementById("list-progress"),
    btnLoadMore: document.getElementById("btn-load-more"),
    scrollSentinel: document.getElementById("scroll-sentinel"),

    editorBackdrop: document.getElementById("editor-backdrop"),
    editorTitle: document.getElementById("editor-title"),
    editorClose: document.getElementById("editor-close"),
    editorForm: document.getElementById("editor-form"),
    labelName: document.getElementById("label-name"),
    inputName: document.getElementById("input-name"),
    labelPrompt: document.getElementById("label-prompt"),
    inputPrompt: document.getElementById("input-prompt"),
    labelKind: document.getElementById("label-kind"),
    kindSeg: document.getElementById("kind-seg"),
    fieldDaily: document.getElementById("field-daily"),
    labelDailyTime: document.getElementById("label-daily-time"),
    inputDailyTime: document.getElementById("input-daily-time"),
    fieldInterval: document.getElementById("field-interval"),
    labelInterval: document.getElementById("label-interval"),
    inputInterval: document.getElementById("input-interval"),
    unitMinutes: document.getElementById("unit-minutes"),
    labelCwd: document.getElementById("label-cwd"),
    inputCwd: document.getElementById("input-cwd"),
    btnPickCwd: document.getElementById("btn-pick-cwd"),
    inputEnabled: document.getElementById("input-enabled"),
    labelEnabled: document.getElementById("label-enabled"),
    editorError: document.getElementById("editor-error"),
    editorCancel: document.getElementById("editor-cancel"),
    editorSubmit: document.getElementById("editor-submit"),

    deleteBackdrop: document.getElementById("delete-backdrop"),
    deleteTitle: document.getElementById("delete-title"),
    deleteClose: document.getElementById("delete-close"),
    deleteDetail: document.getElementById("delete-detail"),
    deleteCancel: document.getElementById("delete-cancel"),
    deleteConfirm: document.getElementById("delete-confirm"),
  };

  function dict() {
    return I18N[state.locale] || I18N["zh-Hans"];
  }

  function t(key) {
    const val = dict()[key];
    return val !== undefined ? val : I18N["zh-Hans"][key] || key;
  }

  function clearNode(node) {
    while (node && node.firstChild) {
      node.removeChild(node.firstChild);
    }
  }

  function showError(msg) {
    const text = String(msg || "").trim();
    el.statusBanner.textContent = text;
    el.statusBanner.classList.toggle("is-hidden", !text);
  }

  function formatTimestamp(ms) {
    if (!ms || ms <= 0) return t("never");
    try {
      return new Date(ms).toLocaleString(state.locale === "en" ? "en-US" : "zh-CN", {
        hour12: state.locale === "en",
      });
    } catch (_) {
      return new Date(ms).toISOString();
    }
  }

  function formatSchedule(task) {
    if (task.kind === "interval") {
      const mins = Number(task.intervalMinutes) || 60;
      if (state.locale === "en" && mins === 1) return t("every") + " 1 minute";
      return t("every") + " " + mins + " " + t("minutes");
    }
    return t("daily") + " " + (task.dailyTime || "09:00");
  }

  function statusBadgeSpec(task) {
    switch (task.lastStatus) {
      case "running":
        return { text: t("statusRunning"), cls: "badge badge-info" };
      case "done":
        return { text: t("statusDone"), cls: "badge badge-success" };
      case "failed":
        return { text: t("statusFailed"), cls: "badge badge-danger" };
      default:
        return { text: t("statusIdle"), cls: "badge" };
    }
  }

  function scheduleResize() {
    if (!window.plume || typeof window.plume.resize !== "function" || !el.root) return;
    const h = Math.ceil(el.root.scrollHeight || 0);
    if (h >= 32 && h <= 2400 && Math.abs(h - state.lastHeight) >= 4) {
      state.lastHeight = h;
      window.plume.resize(h).catch(() => {});
    }
  }

  function computeFilteredTasks() {
    const q = state.query.trim().toLowerCase();
    const out = [];
    for (let i = 0; i < state.tasks.length; i += 1) {
      const item = state.tasks[i];
      if (state.filter === "enabled" && !item.enabled) continue;
      if (state.filter === "failed" && !item.unseenFailure) continue;
      if (q) {
        const hay = (
          (item.name || "") + "\n" + (item.prompt || "") + "\n" + (item.cwd || "")
        ).toLowerCase();
        if (!hay.includes(q)) continue;
      }
      out.push(item);
    }
    state.filtered = out;
  }

  function renderHeader() {
    el.pageTitle.textContent = t("title");
    el.pageIntro.textContent = t("intro");
    el.btnNew.textContent = "+ " + t("newTask");
    el.btnCheckDue.textContent = t("checkDue");
    el.btnMarkAllSeen.textContent = t("markAllSeen");
    el.btnMarkAllSeen.classList.toggle("is-hidden", state.unseenCount <= 0);
    el.btnRefresh.textContent = t("refresh");
    el.searchInput.placeholder = t("searchPlaceholder");
    el.btnEmptyNew.textContent = "+ " + t("newTask");
    el.btnBannerFilter.textContent = t("bannerFilterFailed");
    el.btnBannerSeen.textContent = t("markAllSeen");

    let enabledCount = 0;
    for (let i = 0; i < state.tasks.length; i += 1) {
      if (state.tasks[i].enabled) enabledCount += 1;
    }

    clearNode(el.statsRow);
    const totalBadge = document.createElement("span");
    totalBadge.className = "badge";
    totalBadge.textContent = t("statTotal") + " " + state.tasks.length;
    el.statsRow.appendChild(totalBadge);

    const enabledBadge = document.createElement("span");
    enabledBadge.className = enabledCount > 0 ? "badge badge-success" : "badge";
    enabledBadge.textContent = t("statEnabled") + " " + enabledCount;
    el.statsRow.appendChild(enabledBadge);

    const unseenBadge = document.createElement("span");
    unseenBadge.className = state.unseenCount > 0 ? "badge badge-danger" : "badge";
    unseenBadge.textContent = t("statUnseen") + " " + state.unseenCount;
    el.statsRow.appendChild(unseenBadge);

    clearNode(el.filterSeg);
    const filters = [
      { id: "all", label: t("filterAll") },
      { id: "enabled", label: t("filterEnabled") },
      { id: "failed", label: t("filterFailed") + (state.unseenCount > 0 ? " (" + state.unseenCount + ")" : "") },
    ];
    for (let i = 0; i < filters.length; i += 1) {
      const f = filters[i];
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "seg-btn" + (state.filter === f.id ? " is-active" : "");
      btn.textContent = f.label;
      btn.addEventListener("click", () => {
        if (state.filter === f.id) return;
        state.filter = f.id;
        renderAll();
      });
      el.filterSeg.appendChild(btn);
    }

    const showBanner = state.unseenCount > 0;
    el.failureBanner.classList.toggle("is-hidden", !showBanner);
    if (showBanner) {
      el.failureBannerText.textContent = dict().bannerUnseen(state.unseenCount);
    }
  }

  function createTaskCard(task) {
    const busy = state.busyTaskIds.has(task.id);
    const card = document.createElement("article");
    card.className = "task-card"
      + (task.unseenFailure ? " is-unseen-failure" : "")
      + (state.focusTaskId === task.id ? " is-focused" : "");
    card.dataset.taskId = task.id;

    const header = document.createElement("div");
    header.className = "task-card-header";

    const titleGroup = document.createElement("div");
    titleGroup.className = "task-title-group";

    const nameEl = document.createElement("span");
    nameEl.className = "task-name";
    nameEl.textContent = task.name || task.id;
    nameEl.title = task.name || task.id;
    titleGroup.appendChild(nameEl);

    const schedBadge = document.createElement("span");
    schedBadge.className = "badge";
    schedBadge.textContent = formatSchedule(task);
    titleGroup.appendChild(schedBadge);

    const stSpec = statusBadgeSpec(task);
    const stBadge = document.createElement("span");
    stBadge.className = stSpec.cls;
    stBadge.textContent = stSpec.text;
    titleGroup.appendChild(stBadge);

    if (task.unseenFailure) {
      const unseenBadge = document.createElement("span");
      unseenBadge.className = "badge badge-danger";
      unseenBadge.textContent = t("badgeUnseen");
      titleGroup.appendChild(unseenBadge);
    }

    const actions = document.createElement("div");
    actions.className = "task-actions";

    const runBtn = document.createElement("button");
    runBtn.type = "button";
    runBtn.className = "btn btn-sm";
    runBtn.textContent = t("runNow");
    runBtn.disabled = busy || task.lastStatus === "running";
    runBtn.addEventListener("click", () => handleRunNow(task.id));
    actions.appendChild(runBtn);

    const editBtn = document.createElement("button");
    editBtn.type = "button";
    editBtn.className = "btn btn-sm";
    editBtn.textContent = t("edit");
    editBtn.disabled = busy;
    editBtn.addEventListener("click", () => openEditorModal(task));
    actions.appendChild(editBtn);

    const toggleLabel = document.createElement("label");
    toggleLabel.className = "switch-inline";
    toggleLabel.title = t("enableLabel");
    const toggleInput = document.createElement("input");
    toggleInput.type = "checkbox";
    toggleInput.className = "switch-input";
    toggleInput.checked = !!task.enabled;
    toggleInput.disabled = busy;
    toggleInput.setAttribute("aria-label", t("enableLabel"));
    toggleInput.addEventListener("change", () => handleToggleEnabled(task.id, toggleInput.checked));
    const toggleTrack = document.createElement("span");
    toggleTrack.className = "switch-track";
    toggleTrack.setAttribute("aria-hidden", "true");
    toggleLabel.appendChild(toggleInput);
    toggleLabel.appendChild(toggleTrack);
    actions.appendChild(toggleLabel);

    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "btn btn-sm btn-danger-soft";
    delBtn.textContent = t("remove");
    delBtn.disabled = busy;
    delBtn.addEventListener("click", () => openDeleteModal(task));
    actions.appendChild(delBtn);

    header.appendChild(titleGroup);
    header.appendChild(actions);
    card.appendChild(header);

    const body = document.createElement("div");
    body.className = "task-card-body";

    const promptEl = document.createElement("p");
    promptEl.className = "task-prompt";
    promptEl.textContent = task.prompt || "";
    body.appendChild(promptEl);

    const metaRow = document.createElement("div");
    metaRow.className = "task-meta-row";

    const lastRunSpan = document.createElement("span");
    lastRunSpan.textContent = t("lastRun") + formatTimestamp(task.lastRunAt);
    metaRow.appendChild(lastRunSpan);

    const nextRunSpan = document.createElement("span");
    nextRunSpan.textContent = t("nextRun") + (task.enabled ? formatTimestamp(task.nextRunAt) : t("paused"));
    metaRow.appendChild(nextRunSpan);

    const cwdSpan = document.createElement("span");
    cwdSpan.className = "task-cwd";
    cwdSpan.textContent = task.cwd ? task.cwd : t("noWorkspace");
    cwdSpan.title = task.cwd || "";
    metaRow.appendChild(cwdSpan);

    const sessInfo = task.lastSessionId ? state.sessionStatus[task.lastSessionId] : null;
    const canOpenSess = !!task.lastSessionId && (!sessInfo || sessInfo.exists !== false);
    if (canOpenSess) {
      const openBtn = document.createElement("button");
      openBtn.type = "button";
      openBtn.className = "btn btn-sm";
      openBtn.textContent = t("openSession");
      openBtn.addEventListener("click", () => handleOpenSession(task));
      metaRow.appendChild(openBtn);
    }

    body.appendChild(metaRow);

    if (task.lastError || task.unseenFailure) {
      const errBox = document.createElement("div");
      errBox.className = "task-error-box";

      const errText = document.createElement("span");
      errText.className = "task-error-text";
      errText.textContent = t("failedPrefix") + (task.lastError || t("unknownErr"));
      errBox.appendChild(errText);

      if (task.unseenFailure) {
        const seenBtn = document.createElement("button");
        seenBtn.type = "button";
        seenBtn.className = "btn btn-sm btn-danger-soft";
        seenBtn.textContent = t("markSeen");
        seenBtn.disabled = busy;
        seenBtn.addEventListener("click", () => handleMarkSeen(task.id));
        errBox.appendChild(seenBtn);
      }
      body.appendChild(errBox);
    }

    card.appendChild(body);
    return card;
  }

  function updateListFooter() {
    const total = state.filtered.length;
    const shown = state.renderedCount;
    const remaining = Math.max(0, total - shown);
    el.listFooter.classList.toggle("is-hidden", remaining <= 0);
    if (remaining > 0) {
      el.listProgress.textContent = dict().listProgress(shown, total);
      el.btnLoadMore.textContent = dict().loadMore(remaining);
    }
  }

  function appendNextBatch(minTarget) {
    const total = state.filtered.length;
    if (state.renderedCount >= total) {
      updateListFooter();
      return;
    }
    const target = Math.min(total, Math.max(state.renderedCount + RENDER_BATCH_SIZE, minTarget || 0));
    const frag = document.createDocumentFragment();
    for (let i = state.renderedCount; i < target; i += 1) {
      frag.appendChild(createTaskCard(state.filtered[i]));
    }
    el.taskList.appendChild(frag);
    state.renderedCount = target;
    updateListFooter();
  }

  function renderTaskList() {
    computeFilteredTasks();
    clearNode(el.taskList);
    state.renderedCount = 0;

    const total = state.filtered.length;
    const hasAnyTasks = state.tasks.length > 0;
    el.emptyState.classList.toggle("is-hidden", total > 0);
    el.taskList.classList.toggle("is-hidden", total === 0);

    if (total === 0) {
      el.emptyTitle.textContent = hasAnyTasks ? t("emptyFiltered") : t("emptyTitle");
      el.emptyHint.textContent = hasAnyTasks ? "" : t("emptyHint");
      el.btnEmptyNew.classList.toggle("is-hidden", hasAnyTasks);
      updateListFooter();
      return;
    }

    let initialTarget = RENDER_BATCH_SIZE;
    let focusIndex = -1;
    if (state.focusTaskId) {
      for (let i = 0; i < total; i += 1) {
        if (state.filtered[i].id === state.focusTaskId) {
          focusIndex = i;
          break;
        }
      }
      if (focusIndex >= initialTarget) {
        initialTarget = focusIndex + 1;
      }
    }

    appendNextBatch(initialTarget);

    if (focusIndex >= 0) {
      const targetId = state.focusTaskId;
      window.requestAnimationFrame(() => {
        let node = null;
        const cards = el.taskList.children;
        for (let i = 0; i < cards.length; i += 1) {
          if (cards[i].dataset && cards[i].dataset.taskId === targetId) {
            node = cards[i];
            break;
          }
        }
        if (node && typeof node.scrollIntoView === "function") {
          node.scrollIntoView({ behavior: "smooth", block: "center" });
        }
        window.setTimeout(() => {
          if (state.focusTaskId === targetId) {
            state.focusTaskId = "";
            if (node) node.classList.remove("is-focused");
          }
        }, 1600);
      });
    }
  }

  function renderAll() {
    renderHeader();
    renderTaskList();
    scheduleResize();
  }

  function applySnapshot(resp) {
    if (!resp || typeof resp !== "object") return;
    if (typeof resp.locale === "string" && I18N[resp.locale]) {
      state.locale = resp.locale;
      document.documentElement.lang = resp.locale;
    }
    if (Array.isArray(resp.tasks)) {
      state.tasks = resp.tasks;
    }
    if (typeof resp.unseenFailureCount === "number") {
      state.unseenCount = resp.unseenFailureCount;
    } else {
      let n = 0;
      for (let i = 0; i < state.tasks.length; i += 1) {
        if (state.tasks[i].unseenFailure) n += 1;
      }
      state.unseenCount = n;
    }
    if (typeof resp.serverNowUnixMs === "number") {
      state.serverNowMs = resp.serverNowUnixMs;
    }
    if (resp.sessionStatus && typeof resp.sessionStatus === "object") {
      state.sessionStatus = resp.sessionStatus;
    }
    if (typeof resp.focusTaskId === "string" && resp.focusTaskId) {
      state.focusTaskId = resp.focusTaskId;
    }
    renderAll();
  }

  async function callRPC(method, args) {
    if (!window.plume || !window.plume.remote) {
      throw new Error("Plume bridge unavailable");
    }
    return window.plume.remote.call(method, args || {});
  }

  async function loadTasks() {
    if (state.loading) return;
    state.loading = true;
    showError("");
    try {
      const resp = await callRPC("scheduled.list", {});
      applySnapshot(resp);
    } catch (err) {
      showError(err && err.message ? err.message : String(err || "Failed to load scheduled tasks"));
    } finally {
      state.loading = false;
    }
  }

  async function handleRunNow(taskId) {
    state.busyTaskIds.add(taskId);
    renderTaskList();
    showError("");
    try {
      const resp = await callRPC("scheduled.run_now", { taskId });
      applySnapshot(resp);
      if (window.plume && typeof window.plume.notify === "function") {
        window.plume.notify(t("toastRunStarted"), { type: "info" }).catch(() => {});
      }
    } catch (err) {
      showError(err && err.message ? err.message : String(err || "Run failed"));
    } finally {
      state.busyTaskIds.delete(taskId);
      renderAll();
    }
  }

  async function handleToggleEnabled(taskId, enabled) {
    state.busyTaskIds.add(taskId);
    showError("");
    try {
      const resp = await callRPC("scheduled.save", {
        task: { id: taskId },
        toggleEnabled: !!enabled,
      });
      applySnapshot(resp);
    } catch (err) {
      showError(err && err.message ? err.message : String(err || "Toggle failed"));
      await loadTasks();
    } finally {
      state.busyTaskIds.delete(taskId);
      renderAll();
    }
  }

  async function handleMarkSeen(taskId) {
    state.busyTaskIds.add(taskId);
    showError("");
    try {
      const resp = await callRPC("scheduled.mark_seen", { taskId });
      applySnapshot(resp);
    } catch (err) {
      showError(err && err.message ? err.message : String(err || "Mark seen failed"));
    } finally {
      state.busyTaskIds.delete(taskId);
      renderAll();
    }
  }

  async function handleMarkAllSeen() {
    showError("");
    try {
      const resp = await callRPC("scheduled.mark_all_seen", {});
      applySnapshot(resp);
    } catch (err) {
      showError(err && err.message ? err.message : String(err || "Mark all seen failed"));
    }
  }

  async function handleCheckDue() {
    el.btnCheckDue.disabled = true;
    showError("");
    try {
      const resp = await callRPC("scheduled.check_due", { notify: true });
      applySnapshot(resp);
    } catch (err) {
      showError(err && err.message ? err.message : String(err || "Check due failed"));
    } finally {
      el.btnCheckDue.disabled = false;
    }
  }

  async function handleOpenSession(task) {
    const sid = task && task.lastSessionId ? String(task.lastSessionId).trim() : "";
    if (!sid) return;
    showError("");
    try {
      if (window.plume && typeof window.plume.openSession === "function") {
        await window.plume.openSession(sid);
      }
      if (task.unseenFailure) {
        const resp = await callRPC("scheduled.mark_seen", { taskId: task.id });
        applySnapshot(resp);
      }
    } catch (err) {
      showError(err && err.message ? err.message : String(err || "Open session failed"));
    }
  }

  function renderEditorKindSeg() {
    clearNode(el.kindSeg);
    const kinds = [
      { id: "daily", label: t("daily") },
      { id: "interval", label: t("every") },
    ];
    for (let i = 0; i < kinds.length; i += 1) {
      const k = kinds[i];
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "seg-btn" + (state.editorKind === k.id ? " is-active" : "");
      btn.textContent = k.label;
      btn.addEventListener("click", () => {
        state.editorKind = k.id;
        renderEditorKindSeg();
      });
      el.kindSeg.appendChild(btn);
    }
    el.fieldDaily.classList.toggle("is-hidden", state.editorKind !== "daily");
    el.fieldInterval.classList.toggle("is-hidden", state.editorKind !== "interval");
  }

  function openEditorModal(task) {
    const isEdit = !!(task && task.id);
    state.editingTaskId = isEdit ? task.id : "";
    state.editingProjectId = isEdit && typeof task.projectId === "string" ? task.projectId.trim() : "";
    state.editingOriginCwd = isEdit && typeof task.cwd === "string" ? task.cwd.trim() : "";
    state.editorKind = isEdit && task.kind === "interval" ? "interval" : "daily";

    el.editorTitle.textContent = isEdit ? t("editorEditTitle") : t("editorCreateTitle");
    el.labelName.textContent = t("fieldName");
    el.labelPrompt.textContent = t("fieldPrompt");
    el.labelKind.textContent = t("fieldKind");
    el.labelDailyTime.textContent = t("fieldDailyTime");
    el.labelInterval.textContent = t("fieldInterval");
    el.unitMinutes.textContent = t("minutes");
    el.labelCwd.textContent = t("fieldCwd");
    el.btnPickCwd.textContent = t("pickCwd");
    el.btnPickCwd.classList.toggle("is-hidden", !(window.plume && typeof window.plume.pickDirectory === "function"));
    el.labelEnabled.textContent = t("enableLabel");
    el.editorCancel.textContent = t("cancel");
    el.editorSubmit.textContent = t("save");

    el.inputName.value = isEdit ? (task.name || "") : t("defaultTaskName");
    el.inputPrompt.value = isEdit ? (task.prompt || "") : t("defaultPrompt");
    el.inputDailyTime.value = isEdit && task.dailyTime ? task.dailyTime : "09:00";
    el.inputInterval.value = String(isEdit && task.intervalMinutes > 0 ? task.intervalMinutes : 60);
    el.inputCwd.value = isEdit ? (task.cwd || "") : "";
    el.inputEnabled.checked = isEdit ? !!task.enabled : true;

    el.editorError.textContent = "";
    el.editorError.classList.add("is-hidden");
    renderEditorKindSeg();
    el.editorBackdrop.classList.remove("is-hidden");
    el.inputName.focus();
  }

  function closeEditorModal() {
    el.editorBackdrop.classList.add("is-hidden");
    state.editingTaskId = "";
    state.editingProjectId = "";
    state.editingOriginCwd = "";
  }

  async function handleEditorSubmit(ev) {
    ev.preventDefault();
    const name = el.inputName.value.trim();
    const prompt = el.inputPrompt.value.trim();
    const kind = state.editorKind;
    const dailyTime = el.inputDailyTime.value.trim();
    const intervalNum = Number.parseInt(el.inputInterval.value, 10);
    const cwd = el.inputCwd.value.trim();
    const enabled = !!el.inputEnabled.checked;

    if (!name) {
      el.editorError.textContent = t("errNameRequired");
      el.editorError.classList.remove("is-hidden");
      return;
    }
    if (!prompt) {
      el.editorError.textContent = t("errPromptRequired");
      el.editorError.classList.remove("is-hidden");
      return;
    }
    if (kind === "daily" && !DAILY_TIME_RE.test(dailyTime)) {
      el.editorError.textContent = t("errDailyTime");
      el.editorError.classList.remove("is-hidden");
      return;
    }
    if (kind === "interval" && (!Number.isFinite(intervalNum) || intervalNum < 1 || intervalNum > 1440)) {
      el.editorError.textContent = t("errInterval");
      el.editorError.classList.remove("is-hidden");
      return;
    }

    el.editorError.classList.add("is-hidden");
    el.editorSubmit.disabled = true;
    try {
      const projectId = state.editingTaskId && cwd === state.editingOriginCwd
        ? state.editingProjectId
        : "";
      const taskPayload = {
        id: state.editingTaskId,
        name,
        prompt,
        projectId,
        cwd,
        enabled,
        kind,
        dailyTime: kind === "daily" ? dailyTime : "09:00",
        intervalMinutes: kind === "interval" ? intervalNum : 60,
      };
      const resp = await callRPC("scheduled.save", { task: taskPayload });
      closeEditorModal();
      applySnapshot(resp);
    } catch (err) {
      el.editorError.textContent = err && err.message ? err.message : String(err || "Save failed");
      el.editorError.classList.remove("is-hidden");
    } finally {
      el.editorSubmit.disabled = false;
    }
  }

  function openDeleteModal(task) {
    state.deletingTask = task;
    el.deleteTitle.textContent = dict().deleteTitle(task.name || task.id);
    el.deleteDetail.textContent = t("deleteDetail");
    el.deleteCancel.textContent = t("cancel");
    el.deleteConfirm.textContent = t("remove");
    el.deleteBackdrop.classList.remove("is-hidden");
  }

  function closeDeleteModal() {
    el.deleteBackdrop.classList.add("is-hidden");
    state.deletingTask = null;
  }

  async function handleDeleteConfirm() {
    if (!state.deletingTask) return;
    const taskId = state.deletingTask.id;
    el.deleteConfirm.disabled = true;
    showError("");
    try {
      const resp = await callRPC("scheduled.remove", { taskId });
      closeDeleteModal();
      applySnapshot(resp);
    } catch (err) {
      closeDeleteModal();
      showError(err && err.message ? err.message : String(err || "Delete failed"));
    } finally {
      el.deleteConfirm.disabled = false;
    }
  }

  async function handlePickCwd() {
    if (!window.plume || typeof window.plume.pickDirectory !== "function") return;
    try {
      const picked = await window.plume.pickDirectory({ title: t("pickCwdTitle") });
      if (picked && !picked.cancelled && picked.path) {
        el.inputCwd.value = picked.path;
      }
    } catch (err) {
      el.editorError.textContent = err && err.message ? err.message : String(err || "Pick directory failed");
      el.editorError.classList.remove("is-hidden");
    }
  }

  function bindEvents() {
    el.btnNew.addEventListener("click", () => openEditorModal(null));
    el.btnEmptyNew.addEventListener("click", () => openEditorModal(null));
    el.btnCheckDue.addEventListener("click", handleCheckDue);
    el.btnMarkAllSeen.addEventListener("click", handleMarkAllSeen);
    el.btnRefresh.addEventListener("click", loadTasks);
    el.btnBannerSeen.addEventListener("click", handleMarkAllSeen);
    el.btnBannerFilter.addEventListener("click", () => {
      state.filter = "failed";
      renderAll();
    });
    el.btnLoadMore.addEventListener("click", () => {
      appendNextBatch();
      scheduleResize();
    });

    el.searchInput.addEventListener("input", () => {
      state.query = el.searchInput.value || "";
      el.searchClear.classList.toggle("is-hidden", !state.query);
      if (state.searchTimer) window.clearTimeout(state.searchTimer);
      state.searchTimer = window.setTimeout(() => {
        renderTaskList();
        scheduleResize();
      }, 120);
    });
    el.searchClear.addEventListener("click", () => {
      el.searchInput.value = "";
      state.query = "";
      el.searchClear.classList.add("is-hidden");
      renderTaskList();
      scheduleResize();
    });

    el.editorClose.addEventListener("click", closeEditorModal);
    el.editorCancel.addEventListener("click", closeEditorModal);
    el.editorForm.addEventListener("submit", handleEditorSubmit);
    el.btnPickCwd.addEventListener("click", handlePickCwd);
    el.editorBackdrop.addEventListener("click", (ev) => {
      if (ev.target === el.editorBackdrop) closeEditorModal();
    });

    el.deleteClose.addEventListener("click", closeDeleteModal);
    el.deleteCancel.addEventListener("click", closeDeleteModal);
    el.deleteConfirm.addEventListener("click", handleDeleteConfirm);
    el.deleteBackdrop.addEventListener("click", (ev) => {
      if (ev.target === el.deleteBackdrop) closeDeleteModal();
    });

    document.addEventListener("keydown", (ev) => {
      if (ev.key !== "Escape") return;
      if (!el.deleteBackdrop.classList.contains("is-hidden")) {
        closeDeleteModal();
      } else if (!el.editorBackdrop.classList.contains("is-hidden")) {
        closeEditorModal();
      }
    });

    document.addEventListener("visibilitychange", () => {
      if (!document.hidden) {
        loadTasks();
      }
    });

    if (typeof IntersectionObserver === "function" && el.scrollSentinel) {
      const io = new IntersectionObserver((entries) => {
        for (let i = 0; i < entries.length; i += 1) {
          if (entries[i].isIntersecting && state.renderedCount < state.filtered.length) {
            appendNextBatch();
          }
        }
      }, { rootMargin: "240px 0px" });
      io.observe(el.scrollSentinel);
    }

    if (typeof ResizeObserver === "function" && el.root) {
      const ro = new ResizeObserver(() => scheduleResize());
      ro.observe(el.root);
    }
  }

  bindEvents();
  renderAll();
  loadTasks();
})();
