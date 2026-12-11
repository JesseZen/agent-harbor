# Strict single-origin Messages (optional Magpie overlay)

A qualified request is sent directly to **one configured native Anthropic Messages URL, with one exact wire model**. A refusal is returned; the gateway does not select another key, model, provider, plugin, subscription, fallback or redirect. A provider's internal routing, DNS, aliases implemented by a vendor, auxiliary traffic outside this endpoint, and what a remote third-party service does after it accepts the request are outside this claim. An already-admitted request cannot be recalled.

**Why a separate endpoint:** pinned upstream Magpie `58cf2ad413d0175810629dd20127361e5277582c` registers ordinary Messages in `internal/gateway/gateway.go:1226`. Its routing intentionally adapts helpers/tiers and expands even an explicit provider's fallback list (:3392–3460); forwarding knows additional retries (:6559 onward). Counting tokens has its own resolver (:2292–2443). The five earlier Harbor patches preserve that behavior. A provider/model label is not single-destination authorization.

**Protocol:** require `harbor_strict_messages_v1:true` in `GET /api/hello`. Authenticate `GET /harbor/strict/v1/models` with the appropriate gateway credential. Each eligible row gives an exact `id`, nonsecret `harbor_route_binding`, and opaque `harbor_route_token` (do not log it or pass it to an end client). For `POST /harbor/strict/v1/messages`, use that exact full ID in the Anthropic body and its token in `X-Harbor-Strict-Route`. The relay supplies the one provider's own key, never this receipt or incoming credentials. The list and POST share the same eligibility logic. A named credential follows the normal gateway authentication stack. The explicit local placeholder is accepted from a non-proxied loopback request only. Unsupported/restricted keys cannot broaden themselves using this endpoint. **No capability, matching receipt or supported path: refuse; never retry ordinary Messages.** This version does not proxy count_tokens or fetch arbitrary URLs.

* Only manually configured, enabled, unambiguous native Anthropic API-key/provider/model triples qualify. Other protocol URLs and the normal fallback list may coexist, but this handler never dispatches them. Unknown provider-file root/transport fields, malformed policy data, unavailable mandatory masking/proxy/middleware, unsupported routing policy, subscriptions, groups, alternate keys, and translated/non-native routes are declined. This is not certification of arbitrary future global settings or of a third party beyond the configured origin.
* Keys in the menu are exact local registrations, not names discovered at runtime. A run-time HMAC over provider ID, wire name, exact URL and key binds the entry to this Magpie process. Changing the destination or its key, or restarting Magpie, invalidates the old receipt. A separate stable digest is SHA-256 of the JSON array `["harbor-strict-binding-v1", providerID, wireModel, normalizedMessagesURL]`. No key enters that stable digest. It can recognize the same configured origin on cold resume; **it cannot prove the vendor account/key stayed the same**. Harbor must not silently adopt a new live receipt.
* App-level policy is checked at admission; the guarantee is not a simultaneous lock with a third-party process. The strict path does not reuse normal routing/trace inference. Compare the actual first-hop request and provider counters. Ordinary endpoint behavior is unchanged; existing prebuilt binaries are not given a new attestation by this experiment. No upstream release or promotion is claimed.

## Reproduction (isolated Linux/CNB)

From the Harbor checkout:

```sh
repo=$PWD
work=$(mktemp -d)
. "$repo/distribution/magpie-build.sh"
build_magpie "$repo" "$work/magpie.git" "$work/magpie"
python3 "$repo/bridge/tests/magpie_strict_boundary.py" --strict "$work/magpie" --unpatched /path/to/previous-pinned-magpie
```

Use an old binary built on the same base with the five original overlays. The local source recipe adds `docs/magpie-strict-messages.patch` last (Go 1.26.8, nogui, CGO disabled). The black box starts two separate real gateway binaries in independent temporary homes, plus two recording loopback providers under dummy keys. Output contains only booleans, HTTP decisions, counts and binary digests, not receipts or bodies. No personal profile or external inference is required. Run focused tests inside the fully patched Magpie source tree:

```sh
GOWORK=off CGO_ENABLED=0 go test -tags nogui ./internal/gateway -run '^(TestHarborStrict|TestReadOnlyKeyEveryRoute|TestKeySlotEveryRoute)' -count=1
```

Required controls: old GET/POST 404, both recorders zero; ordinary fallback on 429 hits both; strict 429 and 307 hit original once, alternative zero; wrong receipt, rebinding, restricted key, open circuit and unsupported path do not forward. The native Claude/Codex/Harbor lifecycle and background-traffic controls are independent gates, not measured by this fixture.
