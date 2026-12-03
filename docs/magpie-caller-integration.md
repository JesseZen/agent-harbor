# Magpie caller-only candidate

The joined Codex connection uses a local Magpie patch in
[`magpie-caller-only.patch`](magpie-caller-only.patch). It is a development
candidate: it has not been submitted to, accepted by, or released by Magpie.
The source-build candidate uses Magpie 0.1.4786. ZCode's provider is a
community plugin on this version and on the previous 0.1.3528 package base.

With `MAGPIE_CODEX_CALLER_ONLY=1`, a Codex request for an official model is
relayed using the initiating client's authorization and account ID. Magpie
does not load Codex login files, add that login to its account pool, switch
accounts, or retry an official request through its account routing. Official
responses and errors pass through an ordinary HTTP transport. Magpie may adapt
third-party compaction or reasoning items when a conversation returns to an
official model, or reject an incompatible checkpoint; the identity boundary
is not a promise of byte-for-byte request transparency. An
explicit operating-system or environment proxy may still affect network
traffic. After handing an official request to the upstream transport, the
gateway no longer applies its pre-route 30-second watchdog to the upstream
response wait. It waits at most 10 minutes for response headers; that limit
does not cap an SSE stream after headers arrive. Requests still held before
upstream handoff retain the pre-route guard.
Magpie models and groups continue to use their configured providers.

Joined Codex sessions use the client's HTTP fallback by default. An opt-in
[caller WebSocket candidate](magpie-caller-websocket.patch) is available in
Magpie source builds. It serves standard Responses on the gateway's loopback
listener. Codex sends an official model's `response.create` and continuation ID
to the official WebSocket using the initiating client's authorization and
account ID. Magpie keeps the upstream connection private to that caller's
handshake. It applies the existing compatibility checks to official input so a
foreign checkpoint still receives the same refusal. Namespaced models and
groups use Magpie's existing routing and credentials. A continuation ID is
only valid on the side that issued it and a change between official and
Magpie routes requires a fresh request. Joined Responses Lite and proxied or
remote callers continue to use HTTP.

For a developer trial, rebuild Harbor and its Magpie companion from this
checkout. In **Connections › Magpie gateways**, select the Harbor-managed
gateway and press `v` or click **Codex WebSocket**. Harbor saves the choice.
If the row shows **On next start**, use the existing Stop and Start actions to
restart the managed gateway when its sessions can tolerate the interruption.
The row then displays **On** when the listener reports it. An older companion
requires a new source or fork build. External instances own their own
configuration.

Open a new Codex runtime if the current runtime has already fallen back to
HTTP. The setting covers eligible connections to this managed gateway.

An established official socket can carry incremental turns without replaying
the image history to the upstream. Its first request and a reconnect without
server-side continuation can still include the full history. The native
client fixture checks that the upstream sees a large first request and a small
continuation, alongside the existing request-identity and HTTP fallback tests.

Groups with third-party members work. A Magpie stored Codex-account member
cannot currently act as the caller's official account, and is refused in this
mode. Harbor changes its Profile login and refreshes the official App Server for
a signed-in Codex window; the gateway, route and provider credentials stay the
same. Independent API sessions do not participate. Cache entries and
model listings do not prove the current account is eligible for every model.
The policy has synthetic identity and real-client evidence; it has not yet
completed the full multi-account and platform acceptance described in the
[coordination spec](magpie-codex-coordination-spec.md).

New Harbor-managed instances enable the mode. Existing managed instances and
external gateways retain their configuration; joined sessions require a gateway
whose `/api/hello` reports both `codex_caller_only: true` and
`antigravity_isolation: true` (preventing Codex from fetching unfiltered
Antigravity routes from `/backend-api/codex/models`). Legacy sessions retain
their recorded connection rather than being migrated automatically.

To build a package dependency from a clean Magpie checkout:

```sh
git checkout 58cf2ad413d0175810629dd20127361e5277582c
git apply /path/to/agent-harbor/docs/magpie-caller-only.patch
git apply /path/to/agent-harbor/docs/magpie-profile-isolation.patch
git apply /path/to/agent-harbor/docs/magpie-responses-lite.patch
git apply /path/to/agent-harbor/docs/magpie-antigravity-isolation.patch
git apply /path/to/agent-harbor/docs/magpie-caller-websocket.patch
go test -tags nogui ./internal/appdir ./internal/plugin ./internal/provider ./internal/gateway \
  -run '^(TestCallerOnly|TestCodexCallerOnly|TestCodexCallerWebSocket|TestCodexCallerTransport|TestCodexAsSent|TestHarborResponsesLite|TestAntigravityIsolation)' -count=1
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags nogui -trimpath \
  -ldflags '-s -w -X main.version=0.1.4786-harbor-dev' \
  -o /path/to/dependencies/magpie/magpie-caller-candidate-linux-amd64 .
```

The package script also expects the executable's SHA-256 in a sibling
`.sha256` file and the exact base commit above in a sibling `.source` file.
These files are local build attestations, not upstream signatures. Set
`HARBOR_TEST_CODEX_BIN` to a native Codex binary when running the tests to
also exercise HTTP fallback and incremental WebSocket continuation with a
synthetic API key and loopback official endpoints. No real login is needed
for these tests.

## Profile discovery/write isolation candidate

Isolated Profiles additionally require [magpie-profile-isolation.patch](magpie-profile-isolation.patch),
applied after the caller-only patch. It disables enumeration of Codex
homes/history and direct login writes/deletion while caller-only mode is
active, and reports `codex_profile_isolation: true` from `/api/hello`.
An isolated Profile requires both capability fields. Harbor management
verifies its own environment before launching Magpie's TUI.

## Responses Lite candidate

[magpie-responses-lite.patch](magpie-responses-lite.patch) adds
`codex_responses_lite` to `/api/hello` and an opt-in
`?responses_format=lite` variant of both `/v1/codex/models` and
`/backend-api/codex/models`. The variant advertises
`use_responses_lite: true` for the direct `aihub/gpt-6.2-sol` model when
the provider is configured for Responses. For a Codex turn that sends the Lite
header to that direct route, Magpie uses the as-sent transport for that request.
Regular requests still use the provider's configured transport. Magpie retains
the same provider, model ID and credential for both formats. The default
catalogs keep their regular behavior.

Harbor uses a private copy of the variant catalog for independent API
sessions. Joined sessions use the session's Lite base URL so Codex fetches
its combined model catalog with the initiating login. Magpie passes the
regular model list and request routes through their existing authentication
checks. Harbor verifies the saved route's Lite capability before the session
starts or recovers. If the capability is missing, launch stops with a repair
message.

Package the source build with the executable's `.source` and `.sha256`
and the `.profiles-patch.sha256`, `.responses-lite-patch.sha256`, and
`.antigravity-isolation-patch.sha256` attestations. The prebuilt path requires
new fork assets and matching lock entries for all four platforms. See
[release maintenance](../distribution/README.md).

## Antigravity isolation candidate

[magpie-antigravity-isolation.patch](magpie-antigravity-isolation.patch) adds
`antigravity_isolation: true` to local `GET /` and `GET /api/hello` when
`MAGPIE_ANTIGRAVITY_ISOLATION=1` or `MAGPIE_CODEX_CALLER_ONLY=1` is set. At the
automatic discovery, background maintenance, and network/routing choke points,
this mode disables Antigravity CLI settings and login-shell discovery
(`readAgySettings`, `agyEnv`), background Antigravity warmup, saved Google login
loading, and automatic retired-provider/plugin maintenance (`KeepAgyWindowsWarm`,
`agyWarmUsableLogins`, `googleSavedLogins`, `keepMovedCurrent`,
`InstallMissing` / `CheckUpdates`), Antigravity plugin host loading and provider
listing (`antigravity`, `agy-cli`, `antigravity-plugin`,
`opencode-agy-cli-auth`, `opencode-antigravity-auth`), and catalog/egress
dispatch (`sharedAll`, `perKeyBarred`) for direct routes and routing groups.
Explicitly initiated manual CLI subcommands (such as `magpie accounts import`,
which talks to Google when invoked manually), UI forms, and internal file
parsing inside Magpie's own data directory are outside this isolation boundary
and are left unchanged upstream. Harbor preserves `MAGPIE_ANTIGRAVITY_ISOLATION`
when opening `magpie tui` for a verified external gateway, and refuses managed
Magpie operations when a running managed instance lacks
`antigravity_isolation: true`, instructing the user to stop and restart it
explicitly.
