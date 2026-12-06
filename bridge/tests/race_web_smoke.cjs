const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const source = fs.readFileSync(path.join(__dirname, "../raceweb/app.js"), "utf8");
const end = source.lastIndexOf("})();");
assert.ok(end > 0);

function workbench() {
  const requests = [];
  const context = vm.createContext({
    document: { addEventListener() {} },
    fetch: (url) => new Promise((resolve) => {
      assert.equal(url, "/api/presets");
      requests.push((lmfpd) => resolve({ ok: true, json: async () => ({ lmfpd }) }));
    }),
  });
  vm.runInContext(source.slice(0, end) + `
    renderAll = renderGrid = syncBatchDrawer = syncLiveTimer = toast = () => {};
    globalThis.race = { state, applyOneRouteSuite, applyRunsSnapshot, fingerprintStatusText };
  })();`, context);
  return { ...context.race, requests };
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
  console.log("PASS: lmfpd status, three-slot suite, first-frame refresh, zero-probe refresh, and run-ID deduplication");
}

main().catch((error) => { throw error; });
