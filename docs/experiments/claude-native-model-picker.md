# Claude native model selection: optional experiment

**Default recommendation:** use Harbor's explicit per-Session model selection when the selected model must be reproducible, or provider isolation matters. It records the route on the bound Session and uses it at the next launch/resume. It does not require any hook dependency or edit the Claude Profile's default. A newer or differently configured client is not evidence that every auxiliary/background request follows the primary model.

The alternative here is opt-in with `AGENT_HARBOR_EXPERIMENTAL_CLAUDE_MODEL_HOOK=1` on the Linux Harbor pane launcher. It requires a live SQLite workspace, working Herdr SessionStart identity observation, a verified Magpie instance, the recorded Claude executable and Claude Code 2.1.251+. There is no alternative transport or authority fallback. A managed policy may prohibit the hooks. Without an accepted Post the saved selection does not change.

## What the user is choosing

* The experiment mirrors explicit **main-session** Claude model changes with an exact registered Magpie route into the current Harbor Session. Harbor injects that saved route using its normal per-run settings and `--model` on the next launch. It does not copy conversation contents, change the UUID, switch gateway, or write a shared Claude configuration.
* To change only this Claude session, open **/model**, highlight the route and press **s**. Native picker **Enter** and typing **/model NAME** normally also update Claude's shared user default. The native event does not say which picker key was used. Mirroring a verified choice is not enforcement of session-only intent; Harbor does not undo user settings. See the [model selection rules](https://code.claude.com/docs/en/model-config#set-your-model).
* The main interactive turn and subagent/auxiliary requests are different. A hot switch need not redirect all traffic away from the old provider. For a boundary that cannot tolerate any data going to the old route, do not rely on this prototype; isolate the approved gateway/provider and verify actual egress.
* Claude can retain a session-only selection in its own conversation history. A successful native resume without an override does **not** prove Harbor stored that selection: the control is a fresh process started with the original Harbor route, versus Harbor's targeted persisted route. Check the request at the endpoint as well as the saved row.

## Implementation and refusal cases

The opt-in augments the private, per-run `--settings` file with [modelPicker.options](https://code.claude.com/docs/en/settings-reference#modelpicker) from the bound instance's filtered catalog and per-run loopback HTTP [PreModelSwitch and PostModelSwitch](https://code.claude.com/docs/en/hooks#postmodelswitch) hooks. Menu text is an ID, not authority. The picker configuration does not override a managed model allowlist. Harbor never creates a global hook.

An inherited token, an HTTP POST to localhost, or a helper process with the same UID is not proof. An authenticated kernel TCP tuple and open file descriptor must belong to the recorded Claude main process, with its executable, Profile/environment, foreground process group, pane, run, fresh native UUID and current DB set verified. Both model IDs must be explicit, unambiguous routes; the locally registered instance and catalog must still agree before saving. Hooks can report automatic, restore or SDK changes: they cannot authorize a durable change. A bounded final local Herdr observation and a cancellable SQLite transaction guard the actual write. This is sampled evidence, not uninterrupted observation of every client event.

Native hooks have no monotonic sequence number. An unambiguous matching Pre/Post pair can advance a stored route once. An overlapping selection, missing half, repeated directed edge, mid-pair epoch change, or ambiguous input retains the previous saved route. Some subsequent selections must be made explicitly in Harbor or in a fresh run. This deliberately refuses more cases than a permissive mirror. Unobserved native events and events the upstream never delivers are outside the proof.

## First-hand acceptance matrix

Use a disposable Linux workspace with a real Herdr, real Claude executable, isolated real Magpie and two local recording providers. No production authentication or external model inference. Use independent native UUIDs and harmless distinguishable markers. Only record booleans, model IDs, ref hashes, version, and durations, not request bodies or keys.

1. Compare launch argument, process environment and private settings independently. Distinguish what the UI reports, what Claude puts on the wire, and what Magpie forwards to each provider.
2. Run two concurrent Sessions in one Profile with the same original route. Select the other route using **s** in the first. Read the actual provider request containing that turn's full user block; separately count other calls that contain it. Verify the other window's request and the shared default remain unchanged.
3. Check that only the intended Session row changed. Stop the process; restart Harbor, resume the captured exact UUID in a new run, and send a new turn. Check model, endpoint and expected synthetic history for both. Repeat without the opt-in as the no-Harbor-write control.
4. Test the interactive typed command separately and check the shared Profile's model before/after. Do not treat this as the session-only case. Do not infer data isolation from the first routed response.
5. Negative tests include duplicate catalog IDs, aliases and defaults, subagent/SDK/automatic sources, foreign socket owner, stale UUID/pane/run, overlapping or replayed reports, ABA, and cancellation while another SQLite writer is holding the lock. Run `go test -run '^TestClaudeModelHook'` from the bridge module on the isolated test host. State-machine enumeration is bounded; it is not a formal proof of upstream event delivery.
