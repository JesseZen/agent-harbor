const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const source = fs.readFileSync(path.join(__dirname, "../raceweb/app.js"), "utf8");
const end = source.lastIndexOf("})();");
assert.ok(end > 0);

function node(tag) {
  return {
    tag, children: [], dataset: {}, attributes: {}, handlers: {},
    classList: { add() {}, remove() {}, toggle() {} },
    set textContent(text) { this.text = text; this.children = []; },
    get textContent() { return (this.text || "") + this.children.map((child) => child.textContent).join(""); },
    appendChild(child) { this.children.push(child); },
    addEventListener(event, handler) { this.handlers[event] = handler; },
    setAttribute(name, value) { this.attributes[name] = value; },
  };
}

function descendants(root) {
  return [root, ...root.children.flatMap(descendants)];
}

function workbench(handleRequest) {
  const requests = [];
  const context = vm.createContext({
    document: {
      addEventListener() {}, createElement: node, querySelectorAll: () => [],
      createTextNode(text) { const el = node("#text"); el.textContent = text; return el; },
    },
    fetch: (url, options) => {
      if (handleRequest) {
        return Promise.resolve({ ok: true, json: async () => handleRequest(url, options) });
      }
      return new Promise((resolve) => {
        assert.equal(url, "/api/presets");
        requests.push((lmfpd) => resolve({ ok: true, json: async () => ({ lmfpd }) }));
      });
    },
  });
  vm.runInContext(source.slice(0, end) + `
    els.targetSelect = document.createElement("select");
    renderAll = renderGrid = renderHeaderAndToolbar = syncBatchDrawer = syncLiveTimer = toast = () => {};
    globalThis.race = { state, applyOneRouteSuite, applyRunsSnapshot, fingerprintStatusText,
      chooseInitialTarget, selectDefaultTarget, fillTargetSelect, makeSlot,
      buildEditableSlotCard, buildHistorySlotCard, startRun };
  })();`, context);
  return { ...context.race, requests };
}

async function mixedTargets() {
  const magpie = { id: "magpie:managed", kind: "magpie", label: "managed", identity: "magpie-v1" };
  const codex = { id: "native:codex:coding", kind: "native", client: "codex", label: "Codex · coding", identity: "codex-v1" };
  const agy = { id: "native:agy:local", kind: "native", client: "agy", label: "AGY · Antigravity environment", identity: "agy-v1" };
  let submission;
  const ui = workbench((url, opts) => {
    if (url.startsWith("/api/targets/")) {
      const id = decodeURIComponent(url.split("/")[3]);
      const target = [magpie, codex, agy].find((item) => item.id === id);
      const model = { [magpie.id]: "api/model", [codex.id]: "gpt-fixture", [agy.id]: "gemini-4-neon-low" }[id];
      assert.ok(target, url);
      return { identity: target.identity, models: [{ id: model, supported_efforts: ["high"] }] };
    }
    assert.equal(url, "/api/runs");
    if (opts.method === "POST") {
      submission = JSON.parse(opts.body);
      return { run_id: "mixed" };
    }
    return { runs: [] };
  });
  ui.state.targets = [codex, agy];
  assert.equal(ui.chooseInitialTarget(), codex.id, "native-only bootstrap selects a Profile");
  ui.state.targets.push(magpie);
  await ui.selectDefaultTarget(magpie.id);
  const first = ui.makeSlot({ model: "api/model", mode: "custom", prompt: "keep this prompt", effort: "high", max_output_tokens: 150 });
  const shared = ui.makeSlot({ model: "api/model", mode: "candy", max_output_tokens: 10 });
  ui.state.slots = [first, shared];

  const picker = (slot) => descendants(ui.buildEditableSlotCard(slot, 1, null, false)).find((el) => el.className === "select slot-target-select");
  const targets = picker(first);
  assert.equal(targets.children[0].textContent, "Use default");
  assert.deepEqual(targets.children.slice(1).map((group) => group.label), ["Native Profiles", "Magpie instances"]);
  assert.ok(descendants(targets).some((option) => option.value === codex.id && option.textContent === codex.label));

  targets.value = codex.id;
  await targets.handlers.change();
  assert.equal(first.model, "");
  assert.equal(first.effort, "");
  assert.equal(first.max_output_tokens, 0);
  assert.equal(first.mode, "custom");
  assert.equal(first.prompt, "keep this prompt");
  assert.equal(shared.model, "api/model");
  let card = ui.buildEditableSlotCard(first, 1, null, false);
  assert.doesNotMatch(card.textContent, /Max tokens/);
  const modelInput = descendants(card).find((el) => el.attributes["aria-label"] === "Model ID");
  modelInput.value = "manual-model";
  modelInput.handlers.input();
  const effort = descendants(card).find((el) => el.attributes["aria-label"] === "Reasoning effort");
  assert.ok(effort.children.some((option) => option.value === "high"), "typed native model still offers effort");
  effort.value = "high";
  effort.handlers.change();

  const third = ui.makeSlot({ mode: "fingerprint" });
  ui.state.slots.push(third);
  const agyPicker = picker(third);
  agyPicker.value = agy.id;
  await agyPicker.handlers.change();
  card = ui.buildEditableSlotCard(third, 3, null, false);
  assert.doesNotMatch(card.textContent, /Max tokens|Reasoning effort/);
  const agyModels = descendants(card).find((el) => el.attributes["aria-label"] === "Model");
  assert.ok(agyModels.children.some((option) => option.value === "gemini-4-neon-low"));
  agyModels.value = "gemini-4-neon-low";
  agyModels.handlers.change();

  // Switching the default only resets slots that inherit it.
  await ui.selectDefaultTarget(codex.id);
  assert.equal(shared.model, "");
  assert.equal(shared.max_output_tokens, 0);
  assert.equal(first.model, "manual-model");
  await ui.selectDefaultTarget(magpie.id);
  shared.model = "api/model";
  shared.max_output_tokens = 10;
  await ui.startRun();
  assert.deepEqual(submission.default_target, { id: magpie.id, identity: magpie.identity });
  assert.deepEqual(submission.slots.map((slot) => [slot.target_id, slot.target_identity, slot.model, slot.effort, slot.max_output_tokens]), [
    [codex.id, codex.identity, "manual-model", "high", undefined],
    [undefined, undefined, "api/model", "", 10],
    [agy.id, agy.identity, "gemini-4-neon-low", "", undefined],
  ]);
  assert.equal(submission.slots[0].prompt, "keep this prompt");

  const result = { state: "completed", slot: { model: third.model, target: agy, mode: "fingerprint" }, warning: "AGY cleanup unconfirmed" };
  const history = ui.buildHistorySlotCard({ id: "mixed" }, result, 0, 3);
  assert.match(history.textContent, /Native CLI · AGY · Antigravity environment/);
  assert.match(history.textContent, /AGY cleanup unconfirmed/);
}

function run(id, mode, active = false, probesDone = 0) {
  return { id, active, results: [{ slot: { mode }, probes_done: probesDone }] };
}

async function main() {
  const suite = workbench();
  suite.state.slots = [{ model: "api/model", effort: "high" }];
  for (const [state, label] of Object.entries({ cached: /22 cached/, local: /22 local/,
    download_required: /internet/, unavailable: /unavailable/ })) {
    suite.state.lmfpd = { state, model_count: 22 };
    suite.applyOneRouteSuite();
    assert.deepEqual(Array.from(suite.state.slots, ({ mode }) => mode), ["custom", "candy", "fingerprint"]);
    assert.ok(suite.state.slots.every((slot) => slot.model === "api/model" && slot.effort === "high"));
    assert.match(suite.fingerprintStatusText(), label);
  }

  const failed = workbench();
  failed.applyRunsSnapshot([run("failed", "fingerprint", true)], "");
  assert.equal(failed.requests.length, 0);
  const failedSnapshot = [run("failed", "fingerprint")];
  failed.applyRunsSnapshot(failedSnapshot, "");
  failed.applyRunsSnapshot(failedSnapshot, "");
  assert.equal(failed.requests.length, 1);
  failed.requests[0]({ state: "cached", model_count: 22 });

  const firstFrame = workbench();
  const history = [run("candy", "candy"), run("done", "fingerprint", false, 3), run("older", "fingerprint")];
  firstFrame.applyRunsSnapshot(history.slice(0, 1), "");
  assert.equal(firstFrame.requests.length, 0);
  firstFrame.applyRunsSnapshot(history, "");
  firstFrame.applyRunsSnapshot(history, "");
  assert.equal(firstFrame.requests.length, 1);
  assert.equal(firstFrame.state.lastRefreshedFingerprintRunId, "done");
  firstFrame.requests[0]({ state: "download_required" });

  await new Promise(setImmediate);
  assert.match(failed.fingerprintStatusText(), /22 cached/);
  firstFrame.applyRunsSnapshot(history, "");
  assert.equal(firstFrame.requests.length, 1);
  firstFrame.applyRunsSnapshot([run("newest", "fingerprint"), ...history], "");
  assert.equal(firstFrame.requests.length, 2);
  firstFrame.requests[1]({ state: "cached", model_count: 22 });

  await new Promise(setImmediate);
  assert.match(firstFrame.fingerprintStatusText(), /22 cached/);
  await mixedTargets();
  console.log("PASS: lmfpd refresh, three-slot suite, grouped targets, mixed slots, native controls, and history warnings");
}

main().catch((error) => { throw error; });
