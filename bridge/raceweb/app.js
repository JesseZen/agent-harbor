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
    maxSlots: 8,
    presets: [],
    lmfpd: { state: "download_required" },
    lastRefreshedFingerprintRunId: "",
    targets: [],
    defaultTarget: null,
    catalogs: new Map(),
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
    initialQueryTarget: "",
    openComboUID: null,
    modalContent: null,
  };

  const els = {};

  document.addEventListener("DOMContentLoaded", init);

  function init() {
    els.targetSelect = document.getElementById("targetSelect");
    els.refreshBtn = document.getElementById("refreshBtn");
    els.historySelect = document.getElementById("historySelect");
    els.stopServerBtn = document.getElementById("stopServerBtn");
    els.historyBanner = document.getElementById("historyBanner");
    els.historyBannerText = document.getElementById("historyBannerText");
    els.loadHistorySlotsBtn = document.getElementById("loadHistorySlotsBtn");
    els.cancelHistoryRunBtn = document.getElementById("cancelHistoryRunBtn");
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
    state.initialQueryTarget = params.get("target") || (params.has("instance") ? "magpie:" + params.get("instance") : "");
    state.initialQueryModel = params.get("model") || "";

    els.batchSvgSubject.value = state.batchSvgSubject;

    bindGlobalEvents();
    renderBatchChips();
    syncBatchDrawer();
    bootstrap();
  }

  function bindGlobalEvents() {
    els.targetSelect.addEventListener("change", () => {
      selectDefaultTarget(els.targetSelect.value);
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
    els.cancelHistoryRunBtn.addEventListener("click", cancelActiveRun);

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
      await Promise.all([loadTargets(), loadRuns()]);
      connectEventStream();
      const chosen = state.initialQueryTarget || chooseInitialTarget();
      if (targetById(chosen)) {
        await selectDefaultTarget(chosen);
      } else {
        state.initialQueryModel = "";
        if (chosen) toast("The requested target is unavailable. Choose a target.", "warn");
        renderAll();
      }
    } catch (err) {
      toast("Failed to load Harbor Race Web: " + err.message, "bad");
    }
  }

  async function refreshAll() {
    try {
      await Promise.all([loadTargets(), loadRuns()]);
      state.catalogs.clear();
      const selected = [state.defaultTarget, ...state.slots.map(effectiveTarget)];
      await Promise.all(selected.filter(isCurrentTarget).map(loadCatalog));
      syncBatchDrawer();
      renderAll();
    } catch (err) {
      toast("Refresh failed: " + err.message, "bad");
    }
  }

  async function loadTargets() {
    const [presets, discovery] = await Promise.all([
      apiFetch("/api/presets"),
      apiFetch("/api/targets"),
    ]);
    state.presets = presets.presets || [];
    state.maxSlots = presets.max_slots || state.maxSlots;
    state.lmfpd = presets.lmfpd;
    state.targets = discovery.targets || [];
    for (const error of [discovery.native_error, discovery.magpie_error]) {
      if (error) toast(error, "warn");
    }
    syncBatchDrawer();
    renderTargets();
  }

  function targetById(id) {
    return state.targets.find((target) => target.id === id) || null;
  }

  function chooseInitialTarget() {
    const preferred = state.targets.find((target) => target.kind === "magpie") || state.targets[0];
    return preferred ? preferred.id : "";
  }

  function effectiveTarget(slot) {
    return (slot && slot.target) || state.defaultTarget;
  }

  function sameTarget(a, b) {
    return a === b || (a && b && a.id === b.id && a.identity === b.identity);
  }

  function isCurrentTarget(target) {
    return Boolean(target && sameTarget(target, targetById(target.id)));
  }

  function resetSlotModel(slot) {
    slot.model = "";
    slot.effort = "";
    slot.max_output_tokens = 0;
    markSlotEdited(slot);
  }

  async function selectDefaultTarget(id) {
    const previous = state.defaultTarget;
    const target = targetById(id);
    const prefill = state.initialQueryModel;
    state.initialQueryModel = "";
    state.defaultTarget = target;
    if (!sameTarget(previous, target)) {
      state.slots.filter((slot) => !slot.target).forEach(resetSlotModel);
    }

    renderTargets();
    renderAll();
    if (target) {
      await loadCatalog(target);
      if (sameTarget(state.defaultTarget, target)) {
        ensureInitialSlots(prefill);
        renderAll();
      }
    }
  }

  async function selectSlotTarget(slot, id) {
    const previous = effectiveTarget(slot);
    slot.target = targetById(id);
    const target = effectiveTarget(slot);
    if (!sameTarget(previous, target)) resetSlotModel(slot);
    renderAll();
    if (isCurrentTarget(target)) {
      await loadCatalog(target);
      renderAll();
    }
  }

  function catalogKey(target) {
    return target.id + "\n" + target.identity;
  }

  function catalogFor(target) {
    return (target && state.catalogs.get(catalogKey(target))?.models) || [];
  }

  function loadCatalog(target) {
    const key = catalogKey(target);
    const existing = state.catalogs.get(key);
    if (existing) return existing.request;
    const entry = { models: [] };
    entry.request = apiFetch("/api/targets/" + encodeURIComponent(target.id) + "/catalog")
      .then((data) => {
        if (data.identity !== target.identity) throw new Error("Target changed. Refresh and choose it again.");
        entry.models = data.models || [];
      })
      .catch((err) => {
        toast("Catalog unavailable for " + target.label + ". " + err.message, "warn");
      });
    state.catalogs.set(key, entry);
    return entry.request;
  }

  async function loadRuns() {
    try {
      const data = await apiFetch("/api/runs");
      applyRunsSnapshot(data.runs || [], data.history_error || "");
    } catch (err) {
      toast("Could not load runs: " + err.message, "warn");
    }
  }

  function connectEventStream() {
    closeEventStream();
    const es = new EventSource("/api/events");
    es.addEventListener("runs", (ev) => {
      try {
        const payload = JSON.parse(ev.data);
        const hadActiveRun = Boolean(activeRun());
        applyRunsSnapshot(payload.runs || [], payload.history_error || "");
        renderHeaderAndToolbar();
        if (hadActiveRun || activeRun() || state.viewingHistory) renderGrid();
      } catch (_) {
        // Ignore malformed SSE payload
      }
    });
    state.eventSource = es;
  }

  function closeEventStream() {
    if (state.eventSource) {
      state.eventSource.close();
      state.eventSource = null;
    }
  }

  function applyRunsSnapshot(runs, historyError) {
    state.runs = runs;
    const completed = runs.find((run) => !run.active && run.results.some((res) => res.slot.mode === "fingerprint"));
    if (state.lmfpd.state === "download_required" && completed && completed.id !== state.lastRefreshedFingerprintRunId) {
      state.lastRefreshedFingerprintRunId = completed.id;
      apiFetch("/api/presets").then((data) => {
        state.lmfpd = data.lmfpd;
        syncBatchDrawer();
        renderGrid();
      }).catch(() => {});
    }
    if (historyError) {
      toast("History warning: " + historyError, "warn");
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
      target: (init && init.target) || null,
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

  function ensureInitialSlots(prefill) {
    if (state.slots.length > 0) return;

    const firstModel = prefill || pickNextCatalogModel("");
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
  }

  function pickNextCatalogModel(afterId) {
    const catalog = catalogFor(state.defaultTarget);
    if (!catalog.length) return "";
    if (!afterId) return catalog[0].id;
    const idx = catalog.findIndex((m) => m.id === afterId);
    if (idx >= 0 && catalog.length > 1) {
      return catalog[(idx + 1) % catalog.length].id;
    }
    return catalog[0].id === afterId ? "" : catalog[0].id;
  }

  function activeRun() {
    const run = liveRun();
    return run && run.active ? run : null;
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

  function appendTargetOption(select, id, label) {
    const option = document.createElement("option");
    option.value = id;
    option.textContent = label;
    select.appendChild(option);
  }

  function fillTargetSelect(select, selected, fallbackLabel) {
    select.textContent = "";
    appendTargetOption(select, "", fallbackLabel);
    for (const [kind, label] of [["native", "Native Profiles"], ["magpie", "Magpie instances"]]) {
      const targets = state.targets.filter((target) => target.kind === kind);
      if (!targets.length) continue;
      const group = document.createElement("optgroup");
      group.label = label;
      for (const target of targets) appendTargetOption(group, target.id, target.label);
      select.appendChild(group);
    }
    if (selected && !isCurrentTarget(selected)) {
      appendTargetOption(select, "stale", (selected.label || selected.id) + " · Choose again");
      select.value = "stale";
    } else {
      select.value = selected ? selected.id : "";
    }
  }

  function renderTargets() {
    fillTargetSelect(els.targetSelect, state.defaultTarget,
      state.targets.length ? "Choose a target" : "No targets available");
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
      els.batchInfoText.textContent = "3 lmfpd probes per slot. " + fingerprintStatusText();
    }
  }

  function fingerprintStatusText() {
    const { state: status, model_count: count } = state.lmfpd;
    if (status === "cached") return "Ready · " + count + " cached reference models";
    if (status === "local") return "Ready · " + count + " local reference models";
    if (status === "unavailable") return "Reference data unavailable. Check the Harbor state or offline data directory.";
    return "The first run needs internet access to download and cache the reference data.";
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
      els.cancelHistoryRunBtn.classList.toggle("hidden", !hist.active);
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
    els.targetSelect.disabled = Boolean(running || state.starting);
    els.addSlotBtn.disabled = locked || state.slots.length >= state.maxSlots;
    els.suiteBtn.disabled = locked;
    els.batchToggleBtn.disabled = locked;
    els.applyAllBtn.disabled = locked;

    // Request estimate
    let filled = 0;
    let totalReqs = 0;
    for (const slot of state.slots) {
      if (!slot.model.trim() || !isCurrentTarget(effectiveTarget(slot))) continue;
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
    const isRunning = Boolean(activeRun() || state.starting);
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
        target: slot.target,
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

    const target = effectiveTarget(slot);
    const native = target && target.kind === "native";
    const agy = native && target.client === "agy";
    const locked = isRunning || state.starting;
    const targetField = document.createElement("label");
    targetField.className = "field";
    const targetLabel = document.createElement("span");
    targetLabel.className = "field-label";
    targetLabel.textContent = "Target";
    const targetSelect = document.createElement("select");
    targetSelect.className = "select slot-target-select";
    targetSelect.disabled = locked;
    fillTargetSelect(targetSelect, slot.target, "Use default");
    targetSelect.addEventListener("change", () => selectSlotTarget(slot, targetSelect.value));
    targetField.appendChild(targetLabel);
    targetField.appendChild(targetSelect);
    cfg.appendChild(targetField);

    const modelField = document.createElement("div");
    modelField.className = "field";
    const modelLabel = document.createElement("label");
    modelLabel.className = "field-label";
    modelLabel.textContent = native ? "Model" : "Model / Route";
    modelField.appendChild(modelLabel);
    cfg.appendChild(modelField);

    const paramsRow = document.createElement("div");
    paramsRow.className = native ? "field" : "field-row-2";
    const effortField = document.createElement("label");
    effortField.className = "field";
    const showEffort = () => {
      effortField.textContent = "";
      const label = document.createElement("span");
      label.className = "field-label";
      label.textContent = "Reasoning effort";
      effortField.appendChild(label);
      effortField.appendChild(buildEffortSelect(slot, locked));
    };
    if (agy) {
      const models = document.createElement("select");
      models.className = "select";
      models.setAttribute("aria-label", "Model");
      models.disabled = locked || !isCurrentTarget(target);
      appendTargetOption(models, "", "Choose a model");
      for (const model of catalogFor(target)) appendTargetOption(models, model.id, model.display_name || model.id);
      if (slot.model && !catalogFor(target).some((m) => m.id === slot.model)) {
        appendTargetOption(models, slot.model, slot.model);
      }
      models.value = slot.model;
      models.addEventListener("change", () => {
        slot.model = models.value;
        markSlotEdited(slot);
        renderAll();
      });
      modelField.appendChild(models);
    } else {
      modelField.appendChild(buildModelCombobox(slot, locked || !isCurrentTarget(target), () => {
        modelTitle.textContent = slot.model || "Select model…";
        modelTitle.title = slot.model;
        modelTitle.classList.toggle("is-empty", !slot.model);
        showEffort();
      }));
      showEffort();
      paramsRow.appendChild(effortField);
    }

    if (!native) {
      const tokField = document.createElement("label");
      tokField.className = "field";
      const tokLabel = document.createElement("span");
      tokLabel.className = "field-label";
      tokLabel.textContent = "Max tokens";
      const tokInput = document.createElement("input");
      tokInput.type = "number";
      tokInput.min = "0";
      tokInput.max = "131072";
      tokInput.className = "input";
      tokInput.placeholder = "Auto";
      tokInput.value = slot.max_output_tokens ? String(slot.max_output_tokens) : "";
      tokInput.disabled = locked;
      tokInput.addEventListener("input", () => {
        const n = parseInt(tokInput.value, 10);
        slot.max_output_tokens = Number.isFinite(n) && n > 0 ? n : 0;
        markSlotEdited(slot);
      });
      tokField.appendChild(tokLabel);
      tokField.appendChild(tokInput);
      paramsRow.appendChild(tokField);
    }
    if (!agy) cfg.appendChild(paramsRow);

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
        "Logic puzzle about drawing candy by shape.";
      panel.appendChild(note);
      return panel;
    }

    const note = document.createElement("div");
    note.className = "mode-panel-note";
    note.textContent = "lmfpd (lm.ikale.io) · " + fingerprintStatusText();
    panel.appendChild(note);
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

  function buildModelCombobox(slot, disabled, onModelInput) {
    const wrap = document.createElement("div");
    wrap.className = "combo";

    const input = document.createElement("input");
    input.type = "text";
    input.className = "input combo-input";
    const target = effectiveTarget(slot);
    const native = target && target.kind === "native";
    input.setAttribute("aria-label", native ? "Model ID" : "Model or route ID");
    input.placeholder = native ? "Choose or enter a model ID…" : "Search models and routes…";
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
      if (!effortsForSlot(slot).includes(slot.effort)) slot.effort = "";
      onModelInput();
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
    const target = effectiveTarget(slot);
    const native = target && target.kind === "native";
    const filtered = catalogFor(target).filter((m) => {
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
      empty.textContent = native
        ? "Enter a model ID to use it directly."
        : "No matching models or routes in this catalog.";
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

        item.addEventListener("mousedown", (e) => e.preventDefault());
        item.addEventListener("click", () => {
          slot.model = m.id;
          if (!effortsForSlot(slot).includes(slot.effort)) {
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

  function effortsForSlot(slot) {
    const target = effectiveTarget(slot);
    const model = catalogFor(target).find((m) => m.id === slot.model);
    if (model && model.supported_efforts?.length) return model.supported_efforts;
    if (target?.client === "codex") return ["none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"];
    if (target?.client === "claude") return ["low", "medium", "high", "xhigh", "max"];
    return [];
  }

  function buildEffortSelect(slot, disabled) {
    const sel = document.createElement("select");
    sel.className = "select";
    sel.disabled = disabled;

    const cm = catalogFor(effectiveTarget(slot)).find((m) => m.id === slot.model);
    const efforts = effortsForSlot(slot);
    sel.setAttribute("aria-label", "Reasoning effort");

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

    if (!readOnly && st === "failed") {
      const retryBtn = document.createElement("button");
      retryBtn.type = "button";
      retryBtn.className = "btn btn-secondary btn-xs";
      retryBtn.textContent = "Retry";
      retryBtn.addEventListener("click", () => retrySlot(run.id, resIdx));
      metrics.appendChild(retryBtn);
    }

    wrap.appendChild(metrics);
    const target = res.slot && res.slot.target;
    if (target) {
      const source = document.createElement("div");
      source.className = "result-source";
      const sourceKind = target.kind === "native" ? "Native CLI" : "Magpie";
      source.textContent = sourceKind + " · " + (target.label || targetById(target.id)?.label || target.client || target.id);
      wrap.appendChild(source);
    }
    if (res.warning) {
      const warning = document.createElement("div");
      warning.className = "result-warning";
      warning.textContent = res.warning;
      wrap.appendChild(warning);
    }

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
      if (target?.kind === "native") metaParts.push("requested model: " + res.slot.model);
      else if (res.model) metaParts.push("response model: " + res.model);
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
    const payloadSlots = [];
    for (let i = 0; i < state.slots.length; i++) {
      const s = state.slots[i];
      const model = (s.model || "").trim();
      if (!model) continue;

      const target = effectiveTarget(s);
      if (!isCurrentTarget(target)) {
        toast("Choose an available target for slot #" + (i + 1) + ".", "warn");
        return;
      }
      const prompt = s.mode === "custom" ? slotEffectivePrompt(s) : "";
      if (s.mode === "custom" && !prompt) {
        toast("Slot #" + (i + 1) + " is Custom (Free Prompt) with an empty prompt.", "warn");
        return;
      }
      const slot = { model, effort: s.effort || "", mode: s.mode, prompt, number: i + 1 };
      if (target.kind === "magpie") slot.max_output_tokens = s.max_output_tokens || 0;
      if (s.target) {
        slot.target_id = target.id;
        slot.target_identity = target.identity;
      }
      payloadSlots.push(slot);
    }

    if (!payloadSlots.length) {
      toast("Select at least one model route before running.", "warn");
      return;
    }

    state.starting = true;
    renderAll();

    try {
      const data = await apiFetch(
        "/api/runs",
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            default_target: state.defaultTarget && {
              id: state.defaultTarget.id, identity: state.defaultTarget.identity,
            },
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
      await loadRuns();
    } catch (err) {
      toast("Could not start run: " + err.message, "bad");
    } finally {
      state.starting = false;
      renderAll();
    }
  }

  async function cancelActiveRun() {
    const run = selectedHistoryRun() || activeRun();
    if (!run?.active) return;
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
      await loadRuns();
      renderAll();
      toast("Retrying slot #" + (slotIdx + 1) + "…", "ok");
    } catch (err) {
      toast("Retry failed: " + err.message, "bad");
    }
  }

  function applyOneRouteSuite() {
    const first = state.slots[0];
    const target = first?.target;
    const route = first?.model || catalogFor(effectiveTarget(first))[0]?.id || "";
    const effort = first?.effort || "";

    const next = [
      makeSlot({
        target,
        model: route,
        effort,
        mode: "custom",
        customKind: "svg",
        svgSubject: DEFAULT_SVG_SUBJECT,
      }),
      makeSlot({ target, model: route, effort, mode: "candy" }),
      makeSlot({ target, model: route, effort, mode: "fingerprint" }),
    ];

    state.slots = next;
    toast("Prepared SVG Draw, Candy, and Fingerprint for " + (route || "slot 1") + ".", "ok");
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

  async function loadSelectedHistoryIntoEditor() {
    const run = selectedHistoryRun();
    if (!run || !run.results || !run.results.length) return;
    state.slots = run.results.slice(0, state.maxSlots).map((res) => {
      const effMode = (res.slot && res.slot.mode) || run.mode;
      return makeSlot({
        target: res.slot?.target || null,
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
    await Promise.all(state.slots.map(effectiveTarget).filter(isCurrentTarget).map(loadCatalog));
    renderAll();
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
