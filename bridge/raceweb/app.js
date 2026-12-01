"use strict";

(function () {
  const DEFAULT_SVG_SUBJECT = "a pelican riding a bicycle";
  const SVG_PROMPT_PREFIX = "Draw ";
  const SVG_PROMPT_SUFFIX =
    ' as a complete standalone SVG. Output only valid standalone <svg xmlns="http://www.w3.org/2000/svg" ...> markup with an explicit viewBox. Do not use any tools, do not browse or search the web, do not run any tests or commands, do not include scripts or external linked assets, and do not output any prose or explanation outside the SVG.';

  const SVG_SUBJECT_CHIPS = [
    { label: "Pelican on bicycle", subject: "a pelican riding a bicycle" },
    {
      label: "Clock 10:10",
      subject:
        "an analog wall clock showing 10:10 with numbered hour marks 1-12 and distinct hour, minute, and second hands",
    },
    {
      label: "Ramen shop",
      subject: "a cozy isometric Japanese ramen shop at night with warm lantern glow",
    },
    {
      label: "Cyberpunk cat",
      subject: "a cyberpunk cat wearing neon visors on a rainy rooftop",
    },
  ];

  const FREE_PROMPT_CHIPS = [
    {
      label: "Go RWMutex bug",
      prompt:
        "Find the subtle concurrency bug in a Go map cache that uses RWMutex double-checked locking, explain the exact interleaving that fails, and write the minimal safe fix.",
    },
    {
      label: "SQL N+1 vs JOIN",
      prompt:
        "Given orders(id, user_id, created_at, total_cents) and users(id, plan), write a single PostgreSQL query returning the top 5 pro-plan users by 30-day spend with their most recent order ID, and explain which composite index makes it index-only.",
    },
    {
      label: "Explain clearly",
      prompt:
        "Explain why TCP uses a 3-way handshake instead of a 2-way handshake in under 150 words, using one concrete failure scenario.",
    },
  ];

  const state = {
    maxSlots: 6,
    presets: [],
    modeltrace: { url: "http://127.0.0.1:7860", reachable: false, detail: "" },
    instances: [],
    instanceId: "",
    instanceIdentity: "",
    catalog: [],
    runs: [],
    liveRunId: "",
    selectedRunId: "",
    viewingHistory: false,
    cols: "auto",
    batchOpen: false,
    batchMode: "svg",
    batchSvgSubject: DEFAULT_SVG_SUBJECT,
    batchCustomPrompt: "",
    slots: [],
    slotUI: {},
    nextSlotUID: 1,
    starting: false,
    eventSource: null,
    timerHandle: null,
    initialQueryModel: "",
    initialQueryInstance: "",
    openComboUID: null,
    modalContent: null,
  };

  const els = {};

  document.addEventListener("DOMContentLoaded", init);

  function init() {
    els.instanceSelect = document.getElementById("instanceSelect");
    els.instanceMeta = document.getElementById("instanceMeta");
    els.refreshBtn = document.getElementById("refreshBtn");
    els.historySelect = document.getElementById("historySelect");
    els.stopServerBtn = document.getElementById("stopServerBtn");
    els.historyBanner = document.getElementById("historyBanner");
    els.historyBannerText = document.getElementById("historyBannerText");
    els.loadHistorySlotsBtn = document.getElementById("loadHistorySlotsBtn");
    els.backToLiveBtn = document.getElementById("backToLiveBtn");
    els.commandBar = document.getElementById("commandBar");
    els.addSlotBtn = document.getElementById("addSlotBtn");
    els.suiteBtn = document.getElementById("suiteBtn");
    els.batchToggleBtn = document.getElementById("batchToggleBtn");
    els.batchDrawer = document.getElementById("batchDrawer");
    els.batchModeGroup = document.getElementById("batchModeGroup");
    els.applyAllBtn = document.getElementById("applyAllBtn");
    els.batchSvgBody = document.getElementById("batchSvgBody");
    els.batchSvgSubject = document.getElementById("batchSvgSubject");
    els.batchSvgChips = document.getElementById("batchSvgChips");
    els.batchPromptBody = document.getElementById("batchPromptBody");
    els.batchCustomPrompt = document.getElementById("batchCustomPrompt");
    els.batchPromptChips = document.getElementById("batchPromptChips");
    els.batchInfoBody = document.getElementById("batchInfoBody");
    els.batchInfoText = document.getElementById("batchInfoText");
    els.estimatePill = document.getElementById("estimatePill");
    els.clearResultsBtn = document.getElementById("clearResultsBtn");
    els.cancelRunBtn = document.getElementById("cancelRunBtn");
    els.runAllBtn = document.getElementById("runAllBtn");
    els.slotsGrid = document.getElementById("slotsGrid");
    els.toastStack = document.getElementById("toastStack");
    els.modalBackdrop = document.getElementById("modalBackdrop");
    els.modalTitle = document.getElementById("modalTitle");
    els.modalBody = document.getElementById("modalBody");
    els.modalCopyBtn = document.getElementById("modalCopyBtn");
    els.modalDownloadBtn = document.getElementById("modalDownloadBtn");
    els.modalCloseBtn = document.getElementById("modalCloseBtn");

    const params = new URLSearchParams(window.location.search);
    state.initialQueryInstance = params.get("instance") || "";
    state.initialQueryModel = params.get("model") || "";

    els.batchSvgSubject.value = state.batchSvgSubject;

    bindGlobalEvents();
    renderBatchChips();
    syncBatchDrawer();
    bootstrap();
  }

  function bindGlobalEvents() {
    els.instanceSelect.addEventListener("change", () => {
      selectInstance(els.instanceSelect.value, { preserveSlots: false });
    });

    els.refreshBtn.addEventListener("click", () => {
      refreshAll();
    });

    els.historySelect.addEventListener("change", () => {
      const val = els.historySelect.value;
      if (!val) {
        state.selectedRunId = "";
        state.viewingHistory = false;
      } else {
        state.selectedRunId = val;
        state.viewingHistory = true;
      }
      renderAll();
    });

    els.backToLiveBtn.addEventListener("click", () => {
      state.selectedRunId = "";
      state.viewingHistory = false;
      renderAll();
    });

    els.loadHistorySlotsBtn.addEventListener("click", loadSelectedHistoryIntoEditor);

    els.stopServerBtn.addEventListener("click", stopServer);

    els.addSlotBtn.addEventListener("click", () => {
      if (state.slots.length >= state.maxSlots) {
        toast("Maximum " + state.maxSlots + " slots reached.", "warn");
        return;
      }
      const prev = state.slots[state.slots.length - 1];
      const nextModel = pickNextCatalogModel(prev ? prev.model : "");
      state.slots.push(
        makeSlot({
          model: nextModel,
          mode: prev ? prev.mode : "custom",
          customKind: prev ? prev.customKind : "svg",
          svgSubject: prev ? prev.svgSubject : DEFAULT_SVG_SUBJECT,
          prompt: prev ? prev.prompt : "",
        })
      );
      renderAll();
    });

    els.suiteBtn.addEventListener("click", applyOneRouteSuite);

    els.batchToggleBtn.addEventListener("click", () => {
      state.batchOpen = !state.batchOpen;
      syncBatchDrawer();
    });

    els.batchModeGroup.querySelectorAll(".pill-tab").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.batchMode = btn.dataset.batchMode || "svg";
        syncBatchDrawer();
      });
    });

    els.batchSvgSubject.addEventListener("input", () => {
      state.batchSvgSubject = els.batchSvgSubject.value;
      syncBatchSvgChipHighlight();
    });

    els.batchCustomPrompt.addEventListener("input", () => {
      state.batchCustomPrompt = els.batchCustomPrompt.value;
    });

    els.applyAllBtn.addEventListener("click", applyBatchToAllSlots);

    document.querySelectorAll(".layout-toggle .seg-btn").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.cols = btn.dataset.cols || "auto";
        document.querySelectorAll(".layout-toggle .seg-btn").forEach((b) => {
          b.classList.toggle("active", b === btn);
        });
        applyGridLayoutClass();
      });
    });

    els.clearResultsBtn.addEventListener("click", () => {
      state.liveRunId = "";
      state.slots.forEach((s) => {
        s.detachedResult = false;
      });
      renderAll();
    });

    els.runAllBtn.addEventListener("click", startRun);
    els.cancelRunBtn.addEventListener("click", cancelActiveRun);

    els.modalCloseBtn.addEventListener("click", closeModal);
    els.modalBackdrop.addEventListener("click", (e) => {
      if (e.target === els.modalBackdrop) closeModal();
    });
    els.modalCopyBtn.addEventListener("click", () => {
      if (state.modalContent && state.modalContent.text) {
        copyText(state.modalContent.text, "Copied output to clipboard.");
      }
    });
    els.modalDownloadBtn.addEventListener("click", () => {
      if (state.modalContent && state.modalContent.svgText) {
        downloadSVG(state.modalContent.svgText, state.modalContent.filename || "harbor-race.svg");
      }
    });

    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape") {
        if (!els.modalBackdrop.classList.contains("hidden")) {
          closeModal();
          return;
        }
        if (state.openComboUID !== null) {
          closeAllComboMenus();
        }
      }
      if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
        if (!state.viewingHistory && !activeRun() && !state.starting) {
          e.preventDefault();
          startRun();
        }
      }
    });

    document.addEventListener("click", (e) => {
      if (state.openComboUID !== null && !e.target.closest(".combo")) {
        closeAllComboMenus();
      }
    });
  }

  // ---------- Prompt Helpers ----------

  function buildSvgPrompt(subject) {
    const clean = String(subject || "").trim() || DEFAULT_SVG_SUBJECT;
    return SVG_PROMPT_PREFIX + clean + SVG_PROMPT_SUFFIX;
  }

  function parseSvgPromptSubject(prompt) {
    const p = String(prompt || "").trim();
    if (p.startsWith(SVG_PROMPT_PREFIX) && p.endsWith(SVG_PROMPT_SUFFIX)) {
      const mid = p.slice(SVG_PROMPT_PREFIX.length, p.length - SVG_PROMPT_SUFFIX.length).trim();
      if (mid) return mid;
    }
    return null;
  }

  function slotEffectivePrompt(slot) {
    if (slot.mode === "custom") {
      if (slot.customKind === "svg") {
        return buildSvgPrompt(slot.svgSubject);
      }
      return String(slot.prompt || "").trim();
    }
    return "";
  }

  function modeDisplayLabel(mode, customKind, prompt) {
    if (mode === "candy") return "Candy";
    if (mode === "fingerprint") return "Fingerprint";
    if (mode === "pelican") return "SVG · Pelican";
    if (mode === "custom") {
      if (customKind === "svg" || parseSvgPromptSubject(prompt)) return "SVG Draw";
      return "Prompt";
    }
    if (mode === "mixed") return "Mixed";
    return mode || "Custom";
  }

  // ---------- API Layer ----------

  async function apiFetch(path, options) {
    const opts = Object.assign({ credentials: "same-origin" }, options || {});
    opts.headers = Object.assign({ "X-Harbor-Race": "1" }, opts.headers || {});
    const res = await fetch(path, opts);
    let data = null;
    try {
      data = await res.json();
    } catch (_) {
      data = null;
    }
    if (!res.ok) {
      const msg = (data && data.error) || "HTTP " + res.status;
      throw new Error(msg);
    }
    return data;
  }

  async function bootstrap() {
    try {
      const [presetData, instData] = await Promise.all([
        apiFetch("/api/presets"),
        apiFetch("/api/instances"),
      ]);
      state.presets = presetData.presets || [];
      if (presetData.max_slots) state.maxSlots = presetData.max_slots;
      if (presetData.modeltrace) state.modeltrace = presetData.modeltrace;
      state.instances = instData.instances || [];
      renderBatchChips();
      syncBatchDrawer();
      renderInstances();

      const chosen = chooseInitialInstance();
      if (chosen) {
        await selectInstance(chosen, { preserveSlots: false });
      } else {
        renderAll();
        toast("No Magpie instances configured. Start or register Magpie in Harbor first.", "warn");
      }
    } catch (err) {
      toast("Failed to load Harbor Race Web: " + err.message, "bad");
    }
  }

  async function refreshAll() {
    try {
      const [presetData, instData] = await Promise.all([
        apiFetch("/api/presets"),
        apiFetch("/api/instances"),
      ]);
      state.presets = presetData.presets || [];
      if (presetData.modeltrace) state.modeltrace = presetData.modeltrace;
      state.instances = instData.instances || [];
      renderInstances();
      if (state.instanceId) {
        await loadCatalog(state.instanceId);
        await loadRuns(state.instanceId);
      }
      syncBatchDrawer();
      renderAll();
      toast("Refreshed instances and model catalog.", "ok");
    } catch (err) {
      toast("Refresh failed: " + err.message, "bad");
    }
  }

  function chooseInitialInstance() {
    if (!state.instances.length) return "";
    if (state.initialQueryInstance) {
      const match = state.instances.find((i) => i.id === state.initialQueryInstance);
      if (match) return match.id;
    }
    const verified = state.instances.find((i) => i.health === "verified");
    return verified ? verified.id : state.instances[0].id;
  }

  async function selectInstance(instanceId, opts) {
    const prevId = state.instanceId;
    state.instanceId = instanceId;
    state.selectedRunId = "";
    state.viewingHistory = false;
    state.liveRunId = "";
    state.runs = [];
    state.catalog = [];
    state.instanceIdentity = "";
    if (prevId && prevId !== instanceId && !(opts && opts.preserveSlots)) {
      state.slots = [];
    }
    els.instanceSelect.value = instanceId;
    updateInstanceMeta();
    closeEventStream();

    if (!instanceId) {
      renderAll();
      return;
    }

    await loadCatalog(instanceId);
    ensureInitialSlots();
    await loadRuns(instanceId);
    connectEventStream(instanceId);
    renderAll();
  }

  async function loadCatalog(instanceId) {
    try {
      const data = await apiFetch("/api/instances/" + encodeURIComponent(instanceId) + "/catalog");
      if (state.instanceId !== instanceId) return;
      state.catalog = data.models || [];
      state.instanceIdentity = data.identity || "";
      updateInstanceMeta();
    } catch (err) {
      state.catalog = [];
      updateInstanceMeta();
      toast("Catalog unavailable for " + instanceId + ": " + err.message, "warn");
    }
  }

  async function loadRuns(instanceId) {
    try {
      const data = await apiFetch("/api/instances/" + encodeURIComponent(instanceId) + "/runs");
      if (state.instanceId !== instanceId) return;
      applyRunsSnapshot(data.runs || [], data.history_error || "");
    } catch (err) {
      toast("Could not load runs: " + err.message, "warn");
    }
  }

  function connectEventStream(instanceId) {
    closeEventStream();
    const url = "/api/instances/" + encodeURIComponent(instanceId) + "/events";
    const es = new EventSource(url);
    es.addEventListener("runs", (ev) => {
      if (state.instanceId !== instanceId) return;
      try {
        const payload = JSON.parse(ev.data);
        applyRunsSnapshot(payload.runs || [], payload.history_error || "");
        renderHeaderAndToolbar();
        renderGrid();
      } catch (_) {
        // Ignore malformed SSE payload
      }
    });
    es.onerror = () => {
      // Browser EventSource retries automatically
    };
    state.eventSource = es;
  }

  function closeEventStream() {
    if (state.eventSource) {
      state.eventSource.close();
      state.eventSource = null;
    }
  }

  function applyRunsSnapshot(runs, historyError) {
    state.runs = runs || [];
    if (historyError) {
      toast("History warning: " + historyError, "warn");
    }

    // Only auto-attach liveRunId when a run is actively executing.
    // Completed historical runs from disk NEVER bleed into unrun live cards.
    const active = state.runs.find((r) => r.active);
    if (active) {
      state.liveRunId = active.id;
    } else if (state.liveRunId && !state.runs.some((r) => r.id === state.liveRunId)) {
      state.liveRunId = "";
    }

    if (state.selectedRunId && !state.runs.some((r) => r.id === state.selectedRunId)) {
      state.selectedRunId = "";
      state.viewingHistory = false;
    }

    syncLiveTimer();
  }

  // ---------- Slot State ----------

  function makeSlot(init) {
    const uid = state.nextSlotUID++;
    const rawMode = (init && init.mode) || "custom";
    let mode = rawMode;
    let customKind = (init && init.customKind) || "svg";
    let svgSubject = (init && init.svgSubject) || DEFAULT_SVG_SUBJECT;
    let prompt = (init && init.prompt) || "";

    if (rawMode === "pelican") {
      mode = "custom";
      customKind = "svg";
      svgSubject = DEFAULT_SVG_SUBJECT;
      prompt = "";
    } else if (rawMode === "custom" && !(init && init.customKind) && prompt) {
      const parsed = parseSvgPromptSubject(prompt);
      if (parsed) {
        customKind = "svg";
        svgSubject = parsed;
      } else {
        customKind = "prompt";
      }
    }

    state.slotUI[uid] = {
      tab: "auto",
      svgBg: "light",
      showPromptPreview: false,
    };

    return {
      uid,
      model: (init && init.model) || "",
      effort: (init && init.effort) || "",
      mode,
      customKind,
      svgSubject,
      prompt,
      max_output_tokens: (init && init.max_output_tokens) || 0,
      detachedResult: false,
    };
  }

  function ensureInitialSlots() {
    if (state.slots.length > 0) return;

    const firstModel =
      state.initialQueryModel ||
      (state.catalog.length > 0 ? state.catalog[0].id : "");
    const secondModel = pickNextCatalogModel(firstModel);

    state.slots = [
      makeSlot({
        model: firstModel,
        mode: "custom",
        customKind: "svg",
        svgSubject: DEFAULT_SVG_SUBJECT,
      }),
      makeSlot({
        model: secondModel,
        mode: "custom",
        customKind: "svg",
        svgSubject: DEFAULT_SVG_SUBJECT,
      }),
    ];
    state.initialQueryModel = "";
  }

  function pickNextCatalogModel(afterId) {
    if (!state.catalog.length) return "";
    if (!afterId) return state.catalog[0].id;
    const idx = state.catalog.findIndex((m) => m.id === afterId);
    if (idx >= 0 && state.catalog.length > 1) {
      return state.catalog[(idx + 1) % state.catalog.length].id;
    }
    return state.catalog[0].id === afterId ? "" : state.catalog[0].id;
  }

  function catalogModelById(id) {
    return state.catalog.find((m) => m.id === id) || null;
  }

  function activeRun() {
    return state.runs.find((r) => r.active) || null;
  }

  function liveRun() {
    if (!state.liveRunId) return null;
    return state.runs.find((r) => r.id === state.liveRunId) || null;
  }

  function selectedHistoryRun() {
    if (!state.viewingHistory || !state.selectedRunId) return null;
    return state.runs.find((r) => r.id === state.selectedRunId) || null;
  }

  function markSlotEdited(slot) {
    const lr = liveRun();
    if (lr && !lr.active) {
      slot.detachedResult = true;
    }
  }

  // ---------- Rendering ----------

  function renderAll() {
    renderHeaderAndToolbar();
    renderGrid();
  }

  function renderInstances() {
    els.instanceSelect.textContent = "";
    if (!state.instances.length) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = "No Magpie instances";
      els.instanceSelect.appendChild(opt);
      return;
    }
    for (const inst of state.instances) {
      const opt = document.createElement("option");
      opt.value = inst.id;
      const dot = inst.health === "verified" ? "● " : "○ ";
      opt.textContent = dot + inst.name;
      els.instanceSelect.appendChild(opt);
    }
    if (state.instanceId) {
      els.instanceSelect.value = state.instanceId;
    }
  }

  function updateInstanceMeta() {
    const inst = state.instances.find((i) => i.id === state.instanceId);
    if (!inst) {
      els.instanceMeta.textContent = "";
      return;
    }
    const cleanAddr = String(inst.address || "").replace(/^https?:\/\//, "");
    const parts = [];
    if (cleanAddr) parts.push(cleanAddr);
    parts.push(state.catalog.length + " models");
    els.instanceMeta.textContent = parts.join(" · ");
  }

  function renderBatchChips() {
    els.batchSvgChips.textContent = "";
    for (const item of SVG_SUBJECT_CHIPS) {
      const chip = document.createElement("button");
      chip.type = "button";
      chip.className = "chip";
      chip.dataset.subject = item.subject;
      chip.textContent = item.label;
      chip.addEventListener("click", () => {
        state.batchSvgSubject = item.subject;
        els.batchSvgSubject.value = item.subject;
        syncBatchSvgChipHighlight();
      });
      els.batchSvgChips.appendChild(chip);
    }
    syncBatchSvgChipHighlight();

    els.batchPromptChips.textContent = "";
    const promptChips = FREE_PROMPT_CHIPS.slice();
    for (const preset of state.presets) {
      if (preset.mode === "custom" && preset.prompt && preset.id !== "custom-svg-clock") {
        if (!promptChips.some((c) => c.prompt === preset.prompt)) {
          promptChips.push({
            label: preset.label.replace(/\s*\(Custom\)\s*$/i, ""),
            prompt: preset.prompt,
          });
        }
      }
    }
    for (const item of promptChips) {
      const chip = document.createElement("button");
      chip.type = "button";
      chip.className = "chip";
      chip.textContent = item.label;
      chip.addEventListener("click", () => {
        state.batchCustomPrompt = item.prompt;
        els.batchCustomPrompt.value = item.prompt;
      });
      els.batchPromptChips.appendChild(chip);
    }
  }

  function syncBatchSvgChipHighlight() {
    const current = String(state.batchSvgSubject || "").trim();
    els.batchSvgChips.querySelectorAll(".chip").forEach((chip) => {
      chip.classList.toggle("active", chip.dataset.subject === current);
    });
  }

  function syncBatchDrawer() {
    els.batchDrawer.classList.toggle("hidden", !state.batchOpen);
    els.batchToggleBtn.classList.toggle("is-active", state.batchOpen);
    els.batchToggleBtn.setAttribute("aria-expanded", state.batchOpen ? "true" : "false");

    els.batchModeGroup.querySelectorAll(".pill-tab").forEach((btn) => {
      btn.classList.toggle("active", btn.dataset.batchMode === state.batchMode);
    });

    els.batchSvgBody.classList.toggle("hidden", state.batchMode !== "svg");
    els.batchPromptBody.classList.toggle("hidden", state.batchMode !== "prompt");
    const isInfo = state.batchMode === "candy" || state.batchMode === "fingerprint";
    els.batchInfoBody.classList.toggle("hidden", !isInfo);

    if (state.batchMode === "candy") {
      els.batchInfoText.textContent =
        "Candy logic test — deterministic arithmetic & parity reasoning (1 request per slot, Magpie only).";
    } else if (state.batchMode === "fingerprint") {
      els.batchInfoText.textContent = state.modeltrace.reachable
        ? "Fingerprint attribution — 3 ModelTrace probes per slot (ModelTrace online at " +
          state.modeltrace.url +
          ")."
        : "Fingerprint attribution — 3 probes per slot. Local ModelTrace service is currently offline at " +
          state.modeltrace.url +
          " (configure via AGENT_HARBOR_MODELTRACE_URL).";
    }
  }

  function renderHeaderAndToolbar() {
    // History dropdown
    els.historySelect.textContent = "";
    const liveOpt = document.createElement("option");
    liveOpt.value = "";
    liveOpt.textContent =
      state.runs.length > 0 ? "Workbench (" + state.runs.length + " past)" : "Workbench";
    els.historySelect.appendChild(liveOpt);

    for (const run of state.runs) {
      const opt = document.createElement("option");
      opt.value = run.id;
      const status = run.active ? "● " : "";
      const timeLabel = formatShortTime(run.started_at);
      const count = (run.results || []).length;
      opt.textContent =
        status +
        timeLabel +
        " · " +
        count +
        " slot" +
        (count === 1 ? "" : "s") +
        " (" +
        summarizeRunMode(run) +
        ")";
      els.historySelect.appendChild(opt);
    }
    els.historySelect.value = state.viewingHistory ? state.selectedRunId : "";

    // History banner
    const hist = selectedHistoryRun();
    if (hist) {
      els.historyBanner.classList.remove("hidden");
      const count = (hist.results || []).length;
      els.historyBannerText.textContent =
        formatFullTime(hist.started_at) +
        " · " +
        count +
        " slot" +
        (count === 1 ? "" : "s") +
        " · " +
        summarizeRunMode(hist);
    } else {
      els.historyBanner.classList.add("hidden");
    }

    // Command bar visibility & controls
    const running = activeRun();
    const lr = liveRun();
    const locked = Boolean(running || state.viewingHistory || state.starting);

    els.commandBar.classList.toggle("hidden", state.viewingHistory);
    els.addSlotBtn.disabled = locked || state.slots.length >= state.maxSlots;
    els.suiteBtn.disabled = locked;
    els.batchToggleBtn.disabled = locked;
    els.applyAllBtn.disabled = locked;

    // Request estimate
    let filled = 0;
    let totalReqs = 0;
    for (const slot of state.slots) {
      if (!slot.model.trim()) continue;
      filled++;
      totalReqs += slot.mode === "fingerprint" ? 3 : 1;
    }
    els.estimatePill.textContent =
      totalReqs + " req · " + filled + "/" + state.slots.length + " ready";

    // Clear results button (only when a completed live run has visible results)
    const hasVisibleLiveResults =
      !state.viewingHistory &&
      Boolean(lr) &&
      !lr.active &&
      state.slots.some((s) => !s.detachedResult);
    els.clearResultsBtn.classList.toggle("hidden", !hasVisibleLiveResults);

    // Run / Cancel buttons
    if (running) {
      els.runAllBtn.classList.add("hidden");
      els.cancelRunBtn.classList.remove("hidden");
    } else {
      els.cancelRunBtn.classList.add("hidden");
      els.runAllBtn.classList.remove("hidden");
      els.runAllBtn.disabled = locked || filled === 0;
    }
  }

  function applyGridLayoutClass() {
    const count = state.viewingHistory
      ? ((selectedHistoryRun() || {}).results || []).length
      : state.slots.length;

    els.slotsGrid.classList.remove("grid-single", "grid-1", "grid-2", "grid-3");

    if (count <= 1) {
      els.slotsGrid.classList.add(state.cols === "1" ? "grid-1" : "grid-single");
      return;
    }

    if (state.cols === "1") {
      els.slotsGrid.classList.add("grid-1");
      return;
    }
    if (state.cols === "2") {
      els.slotsGrid.classList.add("grid-2");
      return;
    }
    if (state.cols === "3") {
      els.slotsGrid.classList.add(count === 2 ? "grid-2" : "grid-3");
      return;
    }

    // Auto layout: balanced 2 cols for 2 or 4 slots, 3 cols for 3, 5, 6 slots
    if (count === 2 || count === 4) {
      els.slotsGrid.classList.add("grid-2");
    } else {
      els.slotsGrid.classList.add("grid-3");
    }
  }

  function renderGrid() {
    els.slotsGrid.textContent = "";
    applyGridLayoutClass();

    const hist = selectedHistoryRun();
    if (hist) {
      renderHistoryCards(hist);
      return;
    }

    if (!state.slots.length) {
      const empty = document.createElement("div");
      empty.className = "empty-state";
      const title = document.createElement("div");
      title.className = "empty-state-title";
      title.textContent = "No race slots yet";
      const sub = document.createElement("div");
      sub.textContent = 'Click "+ Add slot" to pick models and start racing.';
      empty.appendChild(title);
      empty.appendChild(sub);
      els.slotsGrid.appendChild(empty);
      return;
    }

    const lr = liveRun();
    const isRunning = Boolean(activeRun());
    const resultByNumber = new Map();
    if (lr && lr.results) {
      lr.results.forEach((r, idx) => {
        const num = (r.slot && r.slot.number) || idx + 1;
        resultByNumber.set(num, { result: r, index: idx, run: lr });
      });
    }

    state.slots.forEach((slot, idx) => {
      const slotNum = idx + 1;
      const match = slot.detachedResult ? null : resultByNumber.get(slotNum) || null;
      const card = buildEditableSlotCard(slot, slotNum, match, isRunning);
      els.slotsGrid.appendChild(card);
    });
  }

  function renderHistoryCards(run) {
    const results = run.results || [];
    if (!results.length) {
      const empty = document.createElement("div");
      empty.className = "empty-state";
      empty.textContent = "This historical run has no slot results.";
      els.slotsGrid.appendChild(empty);
      return;
    }
    results.forEach((res, idx) => {
      const slotNum = (res.slot && res.slot.number) || idx + 1;
      const card = buildHistorySlotCard(run, res, idx, slotNum);
      els.slotsGrid.appendChild(card);
    });
  }

  function buildEditableSlotCard(slot, slotNum, match, isRunning) {
    const card = document.createElement("article");
    card.className = "slot-card";
    if (match && match.result && match.result.state) {
      card.classList.add("state-" + match.result.state);
    }

    // Header
    const head = document.createElement("div");
    head.className = "slot-header";

    const titleWrap = document.createElement("div");
    titleWrap.className = "slot-title-wrap";

    const idxBadge = document.createElement("span");
    idxBadge.className = "slot-index";
    idxBadge.textContent = "#" + slotNum;

    const modelTitle = document.createElement("span");
    modelTitle.className = "slot-model-title" + (slot.model ? "" : " is-empty");
    modelTitle.textContent = slot.model || "Select model…";
    modelTitle.title = slot.model || "";

    const modeBadge = document.createElement("span");
    modeBadge.className = "slot-mode-badge";
    modeBadge.textContent = modeDisplayLabel(slot.mode, slot.customKind, slot.prompt);

    titleWrap.appendChild(idxBadge);
    titleWrap.appendChild(modelTitle);
    titleWrap.appendChild(modeBadge);

    const actions = document.createElement("div");
    actions.className = "slot-header-actions";

    const cloneBtn = document.createElement("button");
    cloneBtn.type = "button";
    cloneBtn.className = "btn btn-ghost btn-xs";
    cloneBtn.textContent = "Clone";
    cloneBtn.disabled = isRunning || state.slots.length >= state.maxSlots;
    cloneBtn.title = "Duplicate this slot";
    cloneBtn.addEventListener("click", () => {
      const copy = makeSlot({
        model: slot.model,
        effort: slot.effort,
        mode: slot.mode,
        customKind: slot.customKind,
        svgSubject: slot.svgSubject,
        prompt: slot.prompt,
        max_output_tokens: slot.max_output_tokens,
      });
      state.slots.splice(slotNum, 0, copy);
      renderAll();
    });
    actions.appendChild(cloneBtn);

    if (state.slots.length > 1) {
      const delBtn = document.createElement("button");
      delBtn.type = "button";
      delBtn.className = "btn btn-ghost btn-icon btn-danger-subtle";
      delBtn.textContent = "×";
      delBtn.title = "Remove slot";
      delBtn.disabled = isRunning;
      delBtn.addEventListener("click", () => {
        state.slots.splice(slotNum - 1, 1);
        renderAll();
      });
      actions.appendChild(delBtn);
    }

    head.appendChild(titleWrap);
    head.appendChild(actions);
    card.appendChild(head);

    // Config section
    const cfg = document.createElement("div");
    cfg.className = "slot-config" + (match ? " has-result" : "");

    // 1. Model combobox (full width)
    const modelField = document.createElement("div");
    modelField.className = "field";
    const modelLabel = document.createElement("label");
    modelLabel.className = "field-label";
    modelLabel.textContent = "Model / Route";
    modelField.appendChild(modelLabel);
    modelField.appendChild(buildModelCombobox(slot, isRunning));
    cfg.appendChild(modelField);

    // 2. Effort + Max Tokens (2-column row, plenty of room so text never clips)
    const paramsRow = document.createElement("div");
    paramsRow.className = "field-row-2";

    const effortField = document.createElement("div");
    effortField.className = "field";
    const effortLabel = document.createElement("label");
    effortLabel.className = "field-label";
    effortLabel.textContent = "Reasoning effort";
    const effortSelect = buildEffortSelect(slot, isRunning);
    effortField.appendChild(effortLabel);
    effortField.appendChild(effortSelect);

    const tokField = document.createElement("div");
    tokField.className = "field";
    const tokLabel = document.createElement("label");
    tokLabel.className = "field-label";
    tokLabel.textContent = "Max tokens";
    const tokInput = document.createElement("input");
    tokInput.type = "number";
    tokInput.min = "0";
    tokInput.max = "65536";
    tokInput.step = "256";
    tokInput.className = "input";
    tokInput.placeholder = "Auto (4096)";
    tokInput.value = slot.max_output_tokens ? String(slot.max_output_tokens) : "";
    tokInput.disabled = isRunning;
    tokInput.addEventListener("input", () => {
      const n = parseInt(tokInput.value, 10);
      slot.max_output_tokens = Number.isFinite(n) && n > 0 ? n : 0;
      markSlotEdited(slot);
    });
    tokField.appendChild(tokLabel);
    tokField.appendChild(tokInput);

    paramsRow.appendChild(effortField);
    paramsRow.appendChild(tokField);
    cfg.appendChild(paramsRow);

    // 3. Test Mode segmented switcher (Custom | Candy | Fingerprint)
    const modeField = document.createElement("div");
    modeField.className = "field";
    const modeLabel = document.createElement("div");
    modeLabel.className = "field-label";
    const modeLabelText = document.createElement("span");
    modeLabelText.textContent = "Test mode";
    const modeReqHint = document.createElement("span");
    modeReqHint.className = "field-hint";
    modeReqHint.textContent = slot.mode === "fingerprint" ? "3 probes" : "1 request";
    modeLabel.appendChild(modeLabelText);
    modeLabel.appendChild(modeReqHint);

    const modeTabs = document.createElement("div");
    modeTabs.className = "pill-tabs is-full";
    const modes = [
      { value: "custom", label: "Custom" },
      { value: "candy", label: "Candy" },
      { value: "fingerprint", label: "Fingerprint" },
    ];
    for (const m of modes) {
      const tab = document.createElement("button");
      tab.type = "button";
      tab.className = "pill-tab" + (slot.mode === m.value ? " active" : "");
      tab.textContent = m.label;
      tab.disabled = isRunning;
      tab.addEventListener("click", () => {
        if (slot.mode === m.value) return;
        slot.mode = m.value;
        markSlotEdited(slot);
        renderAll();
      });
      modeTabs.appendChild(tab);
    }

    modeField.appendChild(modeLabel);
    modeField.appendChild(modeTabs);
    cfg.appendChild(modeField);

    // 4. Mode-specific detail panel
    cfg.appendChild(buildModePanel(slot, isRunning));

    card.appendChild(cfg);

    // Result section: ONLY render when this live session has a matching run result!
    if (match) {
      const uiState = state.slotUI[slot.uid] || (state.slotUI[slot.uid] = { tab: "auto", svgBg: "light" });
      card.appendChild(buildResultSection(match.run, match.result, match.index, uiState, false));
    }

    return card;
  }

  function buildModePanel(slot, isRunning) {
    const panel = document.createElement("div");
    panel.className = "mode-panel";

    if (slot.mode === "custom") {
      const head = document.createElement("div");
      head.className = "mode-panel-head";

      const subTabs = document.createElement("div");
      subTabs.className = "pill-tabs pill-tabs-sub";
      const kinds = [
        { id: "svg", label: "SVG Draw" },
        { id: "prompt", label: "Free Prompt" },
      ];
      for (const k of kinds) {
        const b = document.createElement("button");
        b.type = "button";
        b.className = "pill-tab" + (slot.customKind === k.id ? " active" : "");
        b.textContent = k.label;
        b.disabled = isRunning;
        b.addEventListener("click", () => {
          if (slot.customKind === k.id) return;
          slot.customKind = k.id;
          markSlotEdited(slot);
          renderAll();
        });
        subTabs.appendChild(b);
      }

      const hint = document.createElement("span");
      hint.className = "field-hint";
      hint.textContent = slot.customKind === "svg" ? "Pure SVG · no tools/search" : "Inline SVG auto-preview";

      head.appendChild(subTabs);
      head.appendChild(hint);
      panel.appendChild(head);

      if (slot.customKind === "svg") {
        const subjInput = document.createElement("input");
        subjInput.type = "text";
        subjInput.className = "input";
        subjInput.placeholder = "What should the model draw? e.g. a pelican riding a bicycle";
        subjInput.value = slot.svgSubject;
        subjInput.disabled = isRunning;
        subjInput.addEventListener("input", () => {
          slot.svgSubject = subjInput.value;
          markSlotEdited(slot);
          const previewEl = panel.querySelector(".prompt-preview-box");
          if (previewEl) {
            previewEl.textContent = buildSvgPrompt(slot.svgSubject);
          }
          panel.querySelectorAll(".chip").forEach((c) => {
            c.classList.toggle("active", c.dataset.subject === slot.svgSubject.trim());
          });
        });
        panel.appendChild(subjInput);

        const chips = document.createElement("div");
        chips.className = "chip-row";
        for (const item of SVG_SUBJECT_CHIPS) {
          const chip = document.createElement("button");
          chip.type = "button";
          chip.className = "chip" + (slot.svgSubject.trim() === item.subject ? " active" : "");
          chip.dataset.subject = item.subject;
          chip.textContent = item.label;
          chip.disabled = isRunning;
          chip.addEventListener("click", () => {
            slot.svgSubject = item.subject;
            markSlotEdited(slot);
            renderAll();
          });
          chips.appendChild(chip);
        }
        panel.appendChild(chips);

        const uiState = state.slotUI[slot.uid] || (state.slotUI[slot.uid] = { tab: "auto", svgBg: "light", showPromptPreview: false });
        const actionsRow = document.createElement("div");
        actionsRow.className = "prompt-actions-row";

        const toggleBtn = document.createElement("button");
        toggleBtn.type = "button";
        toggleBtn.className = "link-btn";
        toggleBtn.textContent = uiState.showPromptPreview ? "Hide compiled prompt" : "View compiled prompt";
        toggleBtn.addEventListener("click", () => {
          uiState.showPromptPreview = !uiState.showPromptPreview;
          renderGrid();
        });
        actionsRow.appendChild(toggleBtn);

        if (!isRunning) {
          const customizeBtn = document.createElement("button");
          customizeBtn.type = "button";
          customizeBtn.className = "link-btn";
          customizeBtn.textContent = "Edit full prompt →";
          customizeBtn.addEventListener("click", () => {
            slot.prompt = buildSvgPrompt(slot.svgSubject);
            slot.customKind = "prompt";
            markSlotEdited(slot);
            renderAll();
          });
          actionsRow.appendChild(customizeBtn);
        }
        panel.appendChild(actionsRow);

        if (uiState.showPromptPreview) {
          const preview = document.createElement("div");
          preview.className = "prompt-preview-box";
          preview.textContent = buildSvgPrompt(slot.svgSubject);
          panel.appendChild(preview);
        }
      } else {
        const ta = document.createElement("textarea");
        ta.className = "textarea";
        ta.rows = 3;
        ta.placeholder = "Write any prompt for this slot...";
        ta.value = slot.prompt || "";
        ta.disabled = isRunning;
        ta.addEventListener("input", () => {
          slot.prompt = ta.value;
          markSlotEdited(slot);
        });
        panel.appendChild(ta);

        const chips = document.createElement("div");
        chips.className = "chip-row";
        for (const item of FREE_PROMPT_CHIPS) {
          const chip = document.createElement("button");
          chip.type = "button";
          chip.className = "chip";
          chip.textContent = item.label;
          chip.disabled = isRunning;
          chip.addEventListener("click", () => {
            slot.prompt = item.prompt;
            markSlotEdited(slot);
            renderAll();
          });
          chips.appendChild(chip);
        }
        panel.appendChild(chips);
      }

      return panel;
    }

    if (slot.mode === "candy") {
      const note = document.createElement("div");
      note.className = "mode-panel-note";
      note.textContent =
        "Candy logic test — deterministic arithmetic & parity reasoning via Magpie (no external service needed).";
      panel.appendChild(note);
      return panel;
    }

    // Fingerprint
    const callout = document.createElement("div");
    callout.className =
      "trace-callout " + (state.modeltrace.reachable ? "is-online" : "is-offline");

    const title = document.createElement("div");
    title.className = "trace-callout-title";
    title.textContent = state.modeltrace.reachable
      ? "● ModelTrace connected · " + state.modeltrace.url
      : "○ ModelTrace offline · " + state.modeltrace.url;
    callout.appendChild(title);

    const sub = document.createElement("div");
    sub.className = "trace-callout-sub";
    if (state.modeltrace.reachable) {
      sub.textContent = "Runs 3 attribution probes to identify the upstream model behind this route.";
    } else {
      sub.appendChild(
        document.createTextNode(
          "Fingerprint probes require a local ModelTrace service (default "
        )
      );
      const urlCode = document.createElement("code");
      urlCode.textContent = state.modeltrace.url || "http://127.0.0.1:7860";
      sub.appendChild(urlCode);
      sub.appendChild(document.createTextNode(" or "));
      const envCode = document.createElement("code");
      envCode.textContent = "AGENT_HARBOR_MODELTRACE_URL";
      sub.appendChild(envCode);
      sub.appendChild(
        document.createTextNode("). Custom / SVG Draw and Candy work with Magpie alone.")
      );
    }
    callout.appendChild(sub);
    panel.appendChild(callout);
    return panel;
  }

  function buildHistorySlotCard(run, res, resIdx, slotNum) {
    const card = document.createElement("article");
    card.className = "slot-card state-" + (res.state || "completed");

    const head = document.createElement("div");
    head.className = "slot-header";

    const titleWrap = document.createElement("div");
    titleWrap.className = "slot-title-wrap";

    const idxBadge = document.createElement("span");
    idxBadge.className = "slot-index";
    idxBadge.textContent = "#" + slotNum;

    const modelTitle = document.createElement("span");
    modelTitle.className = "slot-model-title";
    modelTitle.textContent = (res.slot && res.slot.model) || "(unknown route)";

    const effMode = (res.slot && res.slot.mode) || run.mode;
    const modeBadge = document.createElement("span");
    modeBadge.className = "slot-mode-badge";
    modeBadge.textContent = modeDisplayLabel(effMode, "", res.slot && res.slot.prompt);

    titleWrap.appendChild(idxBadge);
    titleWrap.appendChild(modelTitle);
    titleWrap.appendChild(modeBadge);
    head.appendChild(titleWrap);

    if (res.slot && res.slot.effort) {
      const effChip = document.createElement("span");
      effChip.className = "metric-chip";
      effChip.textContent = res.slot.effort;
      head.appendChild(effChip);
    }

    card.appendChild(head);

    if (res.slot && res.slot.prompt) {
      const cfg = document.createElement("div");
      cfg.className = "slot-config has-result";
      const parsedSubject = parseSvgPromptSubject(res.slot.prompt);
      const summary = document.createElement("div");
      summary.className = "mode-panel-note";
      summary.textContent = parsedSubject
        ? "SVG subject: " + parsedSubject
        : "Prompt: " + truncate(res.slot.prompt, 140);
      summary.title = res.slot.prompt;
      cfg.appendChild(summary);
      card.appendChild(cfg);
    }

    const uiKey = "hist:" + run.id + ":" + resIdx;
    const uiState = state.slotUI[uiKey] || (state.slotUI[uiKey] = { tab: "auto", svgBg: "light" });
    card.appendChild(buildResultSection(run, res, resIdx, uiState, true));
    return card;
  }

  function buildModelCombobox(slot, disabled) {
    const wrap = document.createElement("div");
    wrap.className = "combo";

    const input = document.createElement("input");
    input.type = "text";
    input.className = "input combo-input";
    input.placeholder = state.catalog.length
      ? "Search or pick a route (" + state.catalog.length + " available)…"
      : "Enter model / route ID…";
    input.value = slot.model;
    input.disabled = disabled;
    input.autocomplete = "off";
    input.spellcheck = false;

    const menu = document.createElement("div");
    menu.className = "combo-menu hidden";

    const openMenu = (filterText) => {
      closeAllComboMenus();
      state.openComboUID = slot.uid;
      populateComboMenu(menu, slot, filterText, () => {
        menu.classList.add("hidden");
        state.openComboUID = null;
        markSlotEdited(slot);
        renderAll();
      });
      menu.classList.remove("hidden");
    };

    input.addEventListener("focus", () => {
      if (!disabled) openMenu("");
    });

    input.addEventListener("input", () => {
      slot.model = input.value;
      markSlotEdited(slot);
      openMenu(input.value);
      renderHeaderAndToolbar();
    });

    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter" && !menu.classList.contains("hidden")) {
        const first = menu.querySelector(".combo-item");
        if (first) {
          e.preventDefault();
          first.click();
        }
      }
    });

    wrap.appendChild(input);
    wrap.appendChild(menu);
    return wrap;
  }

  function populateComboMenu(menu, slot, query, onPick) {
    menu.textContent = "";
    const q = (query || "").trim().toLowerCase();
    const filtered = state.catalog.filter((m) => {
      if (!q) return true;
      return (
        m.id.toLowerCase().includes(q) ||
        (m.display_name || "").toLowerCase().includes(q) ||
        (m.provider || "").toLowerCase().includes(q) ||
        (m.group_title || "").toLowerCase().includes(q)
      );
    });

    if (!filtered.length) {
      const empty = document.createElement("div");
      empty.className = "combo-empty";
      empty.textContent = q
        ? 'No catalog match for "' + query + '" (custom route IDs still work)'
        : "No models returned by Magpie";
      menu.appendChild(empty);
      return;
    }

    const groups = new Map();
    for (const m of filtered) {
      const title = m.group_title || "Models";
      if (!groups.has(title)) groups.set(title, []);
      groups.get(title).push(m);
    }

    for (const [groupTitle, models] of groups.entries()) {
      const gHead = document.createElement("div");
      gHead.className = "combo-group";
      gHead.textContent = groupTitle;
      menu.appendChild(gHead);

      for (const m of models) {
        const item = document.createElement("div");
        item.className = "combo-item" + (m.id === slot.model ? " is-selected" : "");
        const idEl = document.createElement("div");
        idEl.className = "combo-item-id";
        idEl.textContent = m.id;
        item.appendChild(idEl);

        const metaParts = [];
        if (m.display_name && m.display_name !== m.id) metaParts.push(m.display_name);
        if (m.supported_efforts && m.supported_efforts.length) {
          metaParts.push("efforts: " + m.supported_efforts.join(", "));
        }
        if (metaParts.length) {
          const metaEl = document.createElement("div");
          metaEl.className = "combo-item-meta";
          metaEl.textContent = metaParts.join(" · ");
          item.appendChild(metaEl);
        }

        item.addEventListener("mousedown", (e) => {
          e.preventDefault();
          slot.model = m.id;
          if (slot.effort && m.supported_efforts && !m.supported_efforts.includes(slot.effort)) {
            slot.effort = "";
          }
          onPick();
        });
        menu.appendChild(item);
      }
    }
  }

  function closeAllComboMenus() {
    document.querySelectorAll(".combo-menu").forEach((m) => m.classList.add("hidden"));
    state.openComboUID = null;
  }

  function buildEffortSelect(slot, disabled) {
    const sel = document.createElement("select");
    sel.className = "select";
    sel.disabled = disabled;

    const cm = catalogModelById(slot.model);
    const efforts = (cm && cm.supported_efforts) || [];

    const defOpt = document.createElement("option");
    defOpt.value = "";
    defOpt.textContent =
      cm && cm.default_effort ? "Default (" + cm.default_effort + ")" : "Default";
    sel.appendChild(defOpt);

    for (const eff of efforts) {
      const opt = document.createElement("option");
      opt.value = eff;
      opt.textContent = eff;
      sel.appendChild(opt);
    }

    if (slot.effort && !efforts.includes(slot.effort)) {
      const extra = document.createElement("option");
      extra.value = slot.effort;
      extra.textContent = slot.effort;
      sel.appendChild(extra);
    }
    sel.value = slot.effort || "";
    sel.addEventListener("change", () => {
      slot.effort = sel.value;
      markSlotEdited(slot);
    });
    return sel;
  }

  function buildResultSection(run, res, resIdx, uiState, readOnly) {
    const wrap = document.createElement("div");
    wrap.className = "slot-result";

    // Metrics strip
    const metrics = document.createElement("div");
    metrics.className = "metrics-bar";

    const left = document.createElement("div");
    left.className = "metrics-left";

    const st = res.state || "queued";
    const statePill = document.createElement("span");
    statePill.className = "state-pill " + statePillTone(st);
    const dot = document.createElement("span");
    dot.className = "state-dot";
    statePill.appendChild(dot);
    statePill.appendChild(document.createTextNode(st));
    left.appendChild(statePill);

    if (res.first_text_ms > 0) {
      left.appendChild(makeMetricChip("TTFT " + formatDuration(res.first_text_ms)));
    }

    const elapsedChip = document.createElement("span");
    elapsedChip.className = "metric-chip";
    if (st === "running" && res.started_at) {
      elapsedChip.dataset.liveStartedAt = res.started_at;
      elapsedChip.textContent = formatLiveElapsed(res.started_at);
    } else if (res.elapsed_ms > 0) {
      elapsedChip.textContent = formatDuration(res.elapsed_ms);
    } else {
      elapsedChip.textContent = st === "queued" ? "queued" : "0.0s";
    }
    left.appendChild(elapsedChip);

    const effMode = (res.slot && res.slot.mode) || run.mode;

    if (res.probes_total > 1 || (effMode === "fingerprint" && res.probes_total > 0)) {
      left.appendChild(makeMetricChip("probes " + (res.probes_done || 0) + "/" + res.probes_total));
    }
    if (res.fallback) {
      left.appendChild(makeMetricChip("http fallback"));
    }

    metrics.appendChild(left);

    if (!readOnly && (st === "failed" || st === "cancelled")) {
      const retryBtn = document.createElement("button");
      retryBtn.type = "button";
      retryBtn.className = "btn btn-secondary btn-xs";
      retryBtn.textContent = "Retry";
      retryBtn.addEventListener("click", () => retrySlot(run.id, resIdx));
      metrics.appendChild(retryBtn);
    }

    wrap.appendChild(metrics);

    // Error box
    if (res.problem) {
      const errBox = document.createElement("div");
      errBox.className = "error-box";
      const msg = document.createElement("div");
      msg.className = "error-box-msg";
      msg.textContent = res.problem;
      errBox.appendChild(msg);
      wrap.appendChild(errBox);
    }

    // Fingerprint result
    if (effMode === "fingerprint") {
      const fp = document.createElement("div");
      fp.className = "fp-box";

      const verdict = document.createElement("div");
      const label =
        res.fingerprint ||
        (st === "running"
          ? "Probing (" + (res.probes_done || 0) + "/" + (res.probes_total || 3) + ")…"
          : st === "queued"
          ? "Waiting to start…"
          : "No attribution");
      verdict.className =
        "fp-verdict" +
        (label.toLowerCase().includes("unknown") || label.toLowerCase().includes("mixed")
          ? " is-unknown"
          : "");
      verdict.textContent = label;
      fp.appendChild(verdict);

      if (st === "running" && res.probes_total > 0) {
        const prog = document.createElement("progress");
        prog.className = "fp-progress";
        prog.value = res.probes_done || 0;
        prog.max = res.probes_total;
        fp.appendChild(prog);
      }

      const metaParts = [];
      if (res.model) metaParts.push("response model: " + res.model);
      if (res.reference) metaParts.push("ref: " + res.reference);
      if (metaParts.length) {
        const meta = document.createElement("div");
        meta.className = "fp-meta";
        meta.textContent = metaParts.join(" · ");
        fp.appendChild(meta);
      }
      wrap.appendChild(fp);
      return wrap;
    }

    // Running / queued placeholder before first token arrives
    if (!res.output && (st === "running" || st === "queued")) {
      const ph = document.createElement("div");
      ph.className = "running-placeholder";
      ph.textContent = st === "queued" ? "Queued…" : "Waiting for first token…";
      wrap.appendChild(ph);
      return wrap;
    }

    if (!res.output) return wrap;

    const hasSVG = Boolean(res.svg_data_url);
    const activeTab =
      uiState.tab === "auto" ? (hasSVG ? "svg" : "text") : hasSVG ? uiState.tab : "text";

    // Warning if SVG was expected but extraction failed
    const expectedSvg =
      effMode === "pelican" ||
      (effMode === "custom" && parseSvgPromptSubject(res.slot && res.slot.prompt));
    if (res.svg_error) {
      const warn = document.createElement("div");
      warn.className = "warn-box";
      warn.textContent = "SVG preview unavailable: " + res.svg_error;
      wrap.appendChild(warn);
    } else if (expectedSvg && !hasSVG && st === "completed") {
      const warn = document.createElement("div");
      warn.className = "warn-box";
      warn.textContent = "No standalone <svg> detected — showing raw output.";
      wrap.appendChild(warn);
    }

    // Unified single-row output toolbar
    const outBar = document.createElement("div");
    outBar.className = "output-toolbar";

    if (hasSVG) {
      const tabs = document.createElement("div");
      tabs.className = "pill-tabs pill-tabs-sub";

      const svgTab = document.createElement("button");
      svgTab.type = "button";
      svgTab.className = "pill-tab" + (activeTab === "svg" ? " active" : "");
      svgTab.textContent = "Preview";
      svgTab.addEventListener("click", () => {
        uiState.tab = "svg";
        renderGrid();
      });

      const srcTab = document.createElement("button");
      srcTab.type = "button";
      srcTab.className = "pill-tab" + (activeTab === "text" ? " active" : "");
      srcTab.textContent = "Source";
      srcTab.addEventListener("click", () => {
        uiState.tab = "text";
        renderGrid();
      });

      tabs.appendChild(svgTab);
      tabs.appendChild(srcTab);
      outBar.appendChild(tabs);
    } else {
      const lbl = document.createElement("span");
      lbl.className = "field-hint";
      lbl.textContent = "Output";
      outBar.appendChild(lbl);
    }

    const controls = document.createElement("div");
    controls.className = "output-controls";

    if (hasSVG && activeTab === "svg") {
      const swatches = document.createElement("div");
      swatches.className = "bg-swatches";
      const bgs = [
        { id: "light", title: "Light canvas" },
        { id: "checker", title: "Checkerboard canvas" },
        { id: "dark", title: "Dark canvas" },
      ];
      for (const bg of bgs) {
        const sBtn = document.createElement("button");
        sBtn.type = "button";
        sBtn.className =
          "swatch-btn swatch-" + bg.id + (uiState.svgBg === bg.id ? " active" : "");
        sBtn.title = bg.title;
        sBtn.setAttribute("aria-label", bg.title);
        sBtn.addEventListener("click", () => {
          uiState.svgBg = bg.id;
          renderGrid();
        });
        swatches.appendChild(sBtn);
      }
      controls.appendChild(swatches);
    }

    const expandBtn = document.createElement("button");
    expandBtn.type = "button";
    expandBtn.className = "btn btn-ghost btn-xs";
    expandBtn.textContent = "Expand";
    expandBtn.addEventListener("click", () => {
      openOutputModal(res, activeTab, uiState.svgBg);
    });
    controls.appendChild(expandBtn);

    const copyBtn = document.createElement("button");
    copyBtn.type = "button";
    copyBtn.className = "btn btn-ghost btn-xs";
    copyBtn.textContent = "Copy";
    copyBtn.addEventListener("click", () => {
      copyText(res.output, "Copied output to clipboard.");
    });
    controls.appendChild(copyBtn);

    if (hasSVG) {
      const dlBtn = document.createElement("button");
      dlBtn.type = "button";
      dlBtn.className = "btn btn-ghost btn-xs";
      dlBtn.textContent = ".svg";
      dlBtn.title = "Download standalone SVG";
      dlBtn.addEventListener("click", () => {
        downloadSVG(res.output, sanitizeFilename((res.slot && res.slot.model) || "race") + ".svg");
      });
      controls.appendChild(dlBtn);
    }

    outBar.appendChild(controls);
    wrap.appendChild(outBar);

    if (hasSVG && activeTab === "svg") {
      const stage = document.createElement("div");
      stage.className = "svg-stage bg-" + (uiState.svgBg || "light");
      const img = document.createElement("img");
      img.src = res.svg_data_url;
      img.alt = "Rendered SVG output";
      stage.appendChild(img);
      wrap.appendChild(stage);
    } else {
      const pre = document.createElement("pre");
      pre.className = "output-pre";
      pre.textContent = res.output;
      wrap.appendChild(pre);
    }

    return wrap;
  }

  // ---------- Actions ----------

  async function startRun() {
    if (state.starting || state.viewingHistory || activeRun()) return;
    if (!state.instanceId) {
      toast("Select a Magpie instance first.", "warn");
      return;
    }

    const payloadSlots = [];
    for (let i = 0; i < state.slots.length; i++) {
      const s = state.slots[i];
      const model = (s.model || "").trim();
      if (!model) continue;

      if (s.mode === "custom") {
        const prompt = slotEffectivePrompt(s);
        if (!prompt) {
          toast("Slot #" + (i + 1) + " is Custom (Free Prompt) with an empty prompt.", "warn");
          return;
        }
        payloadSlots.push({
          model,
          effort: s.effort || "",
          mode: "custom",
          prompt,
          max_output_tokens: s.max_output_tokens || 0,
          number: i + 1,
        });
      } else {
        payloadSlots.push({
          model,
          effort: s.effort || "",
          mode: s.mode,
          prompt: "",
          max_output_tokens: s.max_output_tokens || 0,
          number: i + 1,
        });
      }
    }

    if (!payloadSlots.length) {
      toast("Select at least one model route before running.", "warn");
      return;
    }

    state.starting = true;
    renderHeaderAndToolbar();

    try {
      const data = await apiFetch(
        "/api/instances/" + encodeURIComponent(state.instanceId) + "/runs",
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            identity: state.instanceIdentity,
            slots: payloadSlots,
          }),
        }
      );
      state.selectedRunId = "";
      state.viewingHistory = false;
      state.liveRunId = data.run_id || "";
      state.slots.forEach((s) => {
        s.detachedResult = false;
      });
      await loadRuns(state.instanceId);
      renderAll();
    } catch (err) {
      toast("Could not start run: " + err.message, "bad");
    } finally {
      state.starting = false;
      renderHeaderAndToolbar();
    }
  }

  async function cancelActiveRun() {
    const run = activeRun();
    if (!run) return;
    try {
      await apiFetch("/api/runs/" + encodeURIComponent(run.id) + "/cancel", { method: "POST" });
      toast("Cancelling active run…", "warn");
    } catch (err) {
      toast("Cancel failed: " + err.message, "bad");
    }
  }

  async function retrySlot(runId, slotIdx) {
    try {
      await apiFetch(
        "/api/runs/" + encodeURIComponent(runId) + "/slots/" + slotIdx + "/retry",
        { method: "POST" }
      );
      state.liveRunId = runId;
      toast("Retrying slot #" + (slotIdx + 1) + "…", "ok");
    } catch (err) {
      toast("Retry failed: " + err.message, "bad");
    }
  }

  function applyOneRouteSuite() {
    const route =
      (state.slots[0] && state.slots[0].model) ||
      (state.catalog[0] && state.catalog[0].id) ||
      "";
    const effort = (state.slots[0] && state.slots[0].effort) || "";

    const next = [
      makeSlot({
        model: route,
        effort,
        mode: "custom",
        customKind: "svg",
        svgSubject: DEFAULT_SVG_SUBJECT,
      }),
      makeSlot({ model: route, effort, mode: "candy" }),
    ];

    if (state.modeltrace.reachable) {
      next.push(makeSlot({ model: route, effort, mode: "fingerprint" }));
      toast(
        "Prepared 3-test suite for " + (route || "slot 1") + ": SVG Draw, Candy, Fingerprint.",
        "ok"
      );
    } else {
      toast(
        "Prepared 2-test suite for " +
          (route || "slot 1") +
          ": SVG Draw & Candy (Fingerprint skipped while ModelTrace is offline).",
        "ok"
      );
    }

    state.slots = next;
    state.liveRunId = "";
    renderAll();
  }

  function applyBatchToAllSlots() {
    if (!state.slots.length) return;

    if (state.batchMode === "svg") {
      const subj = String(state.batchSvgSubject || "").trim() || DEFAULT_SVG_SUBJECT;
      state.slots.forEach((s) => {
        s.mode = "custom";
        s.customKind = "svg";
        s.svgSubject = subj;
        markSlotEdited(s);
      });
      toast('Applied SVG Draw ("' + truncate(subj, 40) + '") to all slots.', "ok");
    } else if (state.batchMode === "prompt") {
      const prompt = String(state.batchCustomPrompt || "").trim();
      if (!prompt) {
        toast("Enter a prompt first before applying to all slots.", "warn");
        return;
      }
      state.slots.forEach((s) => {
        s.mode = "custom";
        s.customKind = "prompt";
        s.prompt = prompt;
        markSlotEdited(s);
      });
      toast("Applied shared custom prompt to all slots.", "ok");
    } else if (state.batchMode === "candy") {
      state.slots.forEach((s) => {
        s.mode = "candy";
        markSlotEdited(s);
      });
      toast("Applied Candy test to all slots.", "ok");
    } else if (state.batchMode === "fingerprint") {
      state.slots.forEach((s) => {
        s.mode = "fingerprint";
        markSlotEdited(s);
      });
      toast("Applied Fingerprint probes to all slots.", "ok");
    }

    state.batchOpen = false;
    syncBatchDrawer();
    renderAll();
  }

  function loadSelectedHistoryIntoEditor() {
    const run = selectedHistoryRun();
    if (!run || !run.results || !run.results.length) return;
    state.slots = run.results.slice(0, state.maxSlots).map((res) => {
      const effMode = (res.slot && res.slot.mode) || run.mode;
      return makeSlot({
        model: (res.slot && res.slot.model) || "",
        effort: (res.slot && res.slot.effort) || "",
        mode: effMode,
        prompt: (res.slot && res.slot.prompt) || "",
        max_output_tokens: (res.slot && res.slot.max_output_tokens) || 0,
      });
    });
    state.selectedRunId = "";
    state.viewingHistory = false;
    state.liveRunId = "";
    renderAll();
    toast("Loaded " + state.slots.length + " slot(s) into the workbench.", "ok");
  }

  async function stopServer() {
    if (!window.confirm("Stop the local Harbor Race Web server? Active runs will be cancelled.")) {
      return;
    }
    try {
      await apiFetch("/api/shutdown", { method: "POST" });
      closeEventStream();
      toast("Harbor Race Web stopped. You can close this tab.", "warn");
    } catch (err) {
      toast("Stop failed: " + err.message, "bad");
    }
  }

  // ---------- Modal ----------

  function openOutputModal(res, activeTab, svgBg) {
    const hasSVG = Boolean(res.svg_data_url);
    const showSVG = hasSVG && activeTab === "svg";
    const model = (res.slot && res.slot.model) || "Model Race Output";
    els.modalTitle.textContent = model;
    els.modalBody.textContent = "";

    state.modalContent = {
      text: res.output || "",
      svgText: hasSVG ? res.output : "",
      filename: sanitizeFilename(model) + ".svg",
    };
    els.modalDownloadBtn.classList.toggle("hidden", !hasSVG);

    if (showSVG) {
      const stage = document.createElement("div");
      stage.className = "svg-stage bg-" + (svgBg || "light");
      const img = document.createElement("img");
      img.src = res.svg_data_url;
      img.alt = "Expanded SVG preview";
      stage.appendChild(img);
      els.modalBody.appendChild(stage);
    } else {
      const pre = document.createElement("pre");
      pre.className = "output-pre";
      pre.textContent = res.output || "";
      els.modalBody.appendChild(pre);
    }

    els.modalBackdrop.classList.remove("hidden");
  }

  function closeModal() {
    els.modalBackdrop.classList.add("hidden");
    state.modalContent = null;
  }

  // ---------- Live Timers & Toasts ----------

  function syncLiveTimer() {
    const running = activeRun();
    if (running && !state.timerHandle) {
      state.timerHandle = window.setInterval(updateLiveTimers, 250);
    } else if (!running && state.timerHandle) {
      window.clearInterval(state.timerHandle);
      state.timerHandle = null;
    }
  }

  function updateLiveTimers() {
    document.querySelectorAll("[data-live-started-at]").forEach((el) => {
      el.textContent = formatLiveElapsed(el.dataset.liveStartedAt);
    });
  }

  function toast(message, kind) {
    const el = document.createElement("div");
    el.className = "toast" + (kind ? " is-" + kind : "");
    el.textContent = message;
    el.title = "Click to dismiss";
    const remove = () => {
      if (el.parentNode) el.parentNode.removeChild(el);
    };
    el.addEventListener("click", remove);
    els.toastStack.appendChild(el);
    while (els.toastStack.children.length > 3) {
      els.toastStack.removeChild(els.toastStack.firstChild);
    }
    const ttl = kind === "bad" ? 6500 : 3600;
    window.setTimeout(remove, ttl);
  }

  // ---------- Utilities ----------

  function summarizeRunMode(run) {
    const results = run.results || [];
    if (!results.length) return modeDisplayLabel(run.mode);
    const labels = new Set();
    for (const r of results) {
      const m = (r.slot && r.slot.mode) || run.mode;
      labels.add(modeDisplayLabel(m, "", r.slot && r.slot.prompt));
    }
    const list = Array.from(labels);
    return list.length === 1 ? list[0] : "Mixed";
  }

  function statePillTone(st) {
    if (st === "completed") return "is-ok";
    if (st === "running") return "is-running";
    if (st === "failed") return "is-bad";
    if (st === "cancelled") return "is-warn";
    return "";
  }

  function makeMetricChip(text) {
    const el = document.createElement("span");
    el.className = "metric-chip";
    el.textContent = text;
    return el;
  }

  function formatDuration(ms) {
    if (!ms || ms < 0) return "0.0s";
    if (ms < 1000) return Math.round(ms) + "ms";
    const sec = ms / 1000;
    if (sec < 60) return sec.toFixed(sec < 10 ? 2 : 1) + "s";
    const m = Math.floor(sec / 60);
    const s = Math.round(sec % 60);
    return m + "m " + (s < 10 ? "0" : "") + s + "s";
  }

  function formatLiveElapsed(iso) {
    const t = Date.parse(iso);
    if (!Number.isFinite(t)) return "0.0s";
    return formatDuration(Math.max(0, Date.now() - t));
  }

  function formatShortTime(iso) {
    const d = new Date(iso);
    if (isNaN(d.getTime())) return iso || "";
    return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  }

  function formatFullTime(iso) {
    const d = new Date(iso);
    if (isNaN(d.getTime())) return iso || "";
    return d.toLocaleString();
  }

  function truncate(str, max) {
    if (!str || str.length <= max) return str || "";
    return str.slice(0, max - 1) + "…";
  }

  function sanitizeFilename(name) {
    return (name || "harbor-race").replace(/[^a-zA-Z0-9._-]+/g, "-").replace(/^-+|-+$/g, "") || "harbor-race";
  }

  async function copyText(text, okMsg) {
    try {
      await navigator.clipboard.writeText(text);
      toast(okMsg || "Copied.", "ok");
    } catch (_) {
      const ta = document.createElement("textarea");
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      document.execCommand("copy");
      document.body.removeChild(ta);
      toast(okMsg || "Copied.", "ok");
    }
  }

  function downloadSVG(rawText, filename) {
    const start = rawText.indexOf("<svg");
    const end = rawText.lastIndexOf("</svg>");
    const body = start >= 0 && end > start ? rawText.slice(start, end + 6) : rawText;
    const blob = new Blob([body], { type: "image/svg+xml;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    setTimeout(() => URL.revokeObjectURL(url), 1500);
  }
})();
