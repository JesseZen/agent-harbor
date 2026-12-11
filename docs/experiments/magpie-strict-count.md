# Optional add-on: native Anthropic token counting

Build this overlay **after** the frozen single-origin Messages overlay. It adds `harbor_strict_count_v1:true` to the gateway's capability response and a separate opaque `harbor_count_token` to each eligible manual native Anthropic model in the strict catalog. This is permission to ask this exact origin to count, **not** a claim that every eligible provider implements the endpoint. Listing the menu makes no paid or remote model capability probe.

Only forward a native Claude count with `POST /harbor/strict/v1/messages/count_tokens`, the reviewed full model in the body and the fresh count-specific receipt in `X-Harbor-Strict-Route`. Messages and count receipts do **not** authorize each other. A secure relay preserving operation, model, run and destination must be used on the client side too. The only outbound path is the same approved Messages URL plus `/count_tokens`, with the same conditional `?beta=true`, key, concrete wire model, no-redirect transport and cancellation (count capped at 30 seconds). No fallback model, local estimate, implicit Messages turn, model discovery or cross-provider retry.

Success means native HTTP 200, a small JSON object with a nonnegative integer `input_tokens`, and optionally null or `context_management.original_input_tokens` from the same response. Limits are 16 KiB and integers up to 2^63−1. Reject an unrecognized/duplicate/ambiguous response shape, unexpected media type or malformed number; do not silently count locally. These fields follow [Anthropic's CountTokens API](https://platform.claude.com/docs/en/api/http/beta/messages/count_tokens). They are the configured provider's report; the relay cannot establish how it tokenizes internally. Unsupported/unreachable providers and bad responses fail explicitly. A provider without the native API cannot regain this operation merely by enabling this feature.

**Reproduce:** build from source as in [strict Messages](magpie-strict-messages.md); use the frozen messages-only binary as the negative control. From the Harbor tree:

```sh
python3 bridge/tests/magpie_strict_count.py --count /path/to/count-capable/magpie --messages-only /path/to/frozen-v1/magpie
```

The two real gateways and two loopback fake providers are in disposable homes. A and B return deliberately different counts (317 and 907) for the same model name. Probe the exact provider/model, cross-operation/peer credentials, physical unavailable target, real 404 and 503, redirect, invalid/duplicate/nonnumeric/oversize output. The failed route never yields an estimated count or any hit on the alternative. The fully patched Magpie Go suite's `TestHarborStrictNativeCountProperties` checks generated native numbers and malformed envelopes. Raw conversations, authorization and route receipts are not written by these fixtures. This is a transport and shape test; an actual native Claude `/context` display and interactive user experience are separately verified on CNB.
