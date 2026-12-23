# Investigate A LiteLLM Application Change

Use one application first: did recorded token volume rise because there were
more model requests, or because each request used more tokens? Send LiteLLM's
OTLP spans to this collector, keep your existing backend, and compare its private
summary exports with fleetdiff.

## Proxy Security

Use a patched LiteLLM proxy. The December 18, 2026
[security advisories](https://github.com/BerriAI/litellm/security/advisories)
include credential exposure, admin takeover and incorrect recorded spend.
[LiteLLM 1.114.2](https://github.com/BerriAI/litellm/releases/tag/v1.114.2)
is the current stable release checked on December 20 and contains the fixes.
Keep the patched release's request-body and outbound-URL checks enabled.

The versions in this recipe's compatibility and validation records describe
historical telemetry, not secure deployment recommendations. The optional
provenance callback now requires exactly 1.114.2. Eight local mock cases passed
through the installed callback and real collector; see [Validation](VALIDATION.md).
The paid provider trial remains suspended pending full-stack revalidation.
Historical evidence and versioned served-model profiles retain their original
contracts.

## Connect An Existing Proxy

### Prerequisites

Use a checkout of this repository, Go 1.26.12 or later, Make, OpenSSL, and an
existing patched LiteLLM proxy. The [tested scope](#compatibility-scope) records
historical captures rather than a deployment version recommendation. Run from the
repository root. Install fleetdiff and prepare a private summary directory before
starting the collector:

```sh
make dist
GOWORK=off go install github.com/llm-measurement/fleetdiff/cmd/fleetdiff@v0.15.0
export PATH="$(go env GOPATH)/bin:$PATH"
umask 077
export SUMMARY_DIRECTORY="$PWD/private-summaries/litellm"
mkdir -p "$SUMMARY_DIRECTORY"
chmod 700 "$SUMMARY_DIRECTORY"
export GENAI_SKETCH_SECRET="$(openssl rand -hex 32)"
export SUMMARY_KEY_ID=local-comparison-v1
```

`make dist` builds the current source checkout; it is not a released binary.
For the collector v0.10.1 image, use the [Docker path](#collector-in-docker)
below. The fleetdiff command builds the pinned v0.15.0 source; a
[verified release binary](https://github.com/llm-measurement/fleetdiff/blob/v0.15.0/docs/OPERATIONS.md#install-and-verify)
is also available.

Keep that secret and key ID unchanged across the comparison windows. Re-running
the secret-generation line breaks comparability. Do not put secrets, summary
files, provider responses, or real identities in an issue or source control.
The collector and fleetdiff do not require provider credentials; the proxy's
model calls use its existing provider configuration.

### Host Processes

In the existing LiteLLM configuration, enable its OpenTelemetry callback once:

```yaml
litellm_settings:
  callbacks: [otel]
  turn_off_message_logging: true
```

For the reviewed callback, configure generic OTLP and disable content capture:

```sh
export OTEL_SEMCONV_STABILITY_OPT_IN=gen_ai_latest_experimental
export OTEL_EXPORTER=otlp_http
export OTEL_ENDPOINT=http://127.0.0.1:4318
export OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=NO_CONTENT
```

These loopback endpoints assume both processes run on the same host. LiteLLM
v1.114.2 registers the callback as `otel`, not `opentelemetry`. Do not enable a
second tracing callback that records the same model operation into
this connector. Preserve unrelated existing callbacks as appropriate, but review
their content-export behavior independently.

### Capture Source Provenance

For **LiteLLM 1.114.2 only**, this directory includes an opt-in callback for
non-streaming OpenAI-compatible chat. Place `provenance_callback.py` and
`usage_provenance.py` together on the proxy's `PYTHONPATH`, for example by mounting
this directory read-only at `/callbacks` and setting `PYTHONPATH=/callbacks`.
Replace `otel` in the callback list; do not register both:

```yaml
litellm_settings:
  callbacks: [provenance_callback.callback]
  turn_off_message_logging: true
```

Keep the OTLP and content-capture environment settings above. The callback uses
the documented [raw-response callback](https://docs.litellm.ai/docs/observability/custom_callback)
and [custom callback registration](https://docs.litellm.ai/docs/proxy/call_hooks).
In the pinned OpenAI path, `log_post_api_call` observes raw JSON before response
normalization. Only four optional integer counts are retained in request-local state;
the existing OpenTelemetry callback exports the declarations on the model span.
No global response interception or extra model span is added.

Streaming, other providers, unsupported response shapes, and oversized responses
stay unknown. The callback does not guess which streaming fields were estimated.
It refuses to start with an unreviewed LiteLLM version. The unit tests use a stub
for the logger base; the separate live test checks real LiteLLM integration.
The [validation record](VALIDATION.md) separates current mock checks from
historical real-provider checks with pinned GPT-4.1 mini, o4-mini, and GPT-5.4
snapshots, including retries, interrupted streams, cache reads, and reasoning.

The callback also maps `prompt_tokens_details.cached_tokens` and
`completion_tokens_details.reasoning_tokens` from the raw non-streaming response
to cache-read and reasoning subset attributes. A subset must be a non-negative
integer no larger than its parent total. Changed parent totals, conflicting
normalized subsets, and malformed values suppress that subset. Absent subsets
are not filled with zero; genuine provider zeros are preserved. Neither subset
is added to token totals. No count is inferred from a cost attribute.

Stock LiteLLM 1.102.1 omitted both subset token attributes in the tested path,
even when the client response included them. Enabling this mapping can make
previously invisible cache/reasoning usage visible. Treat that as an instrumentation
change, not evidence that a deployment changed model behavior.

Unavailable-as-missing accounting was introduced in collector v0.2.0;
collector v0.1.0 does not read these declarations. Use the current verified
release rather than these historical minimum versions. Enabling annotations
can change measured coverage, not just add metadata. Treat that boundary as an
instrumentation change, not a token-saving deployment.

### Failures And Retries

In the tested version, one failed attempt followed by a successful retry emits
two model spans. Both count as model attempts in the `requests` counter; the
failure with no usage counts as missing. This is not a count of distinct client
calls. Do not deduplicate different
provider attempts merely because they belong to one user request.

More attempts, lower recorded tokens per attempt, and more missing usage can be
a reason to investigate failures or retries. Check traces and instrumentation
coverage together; fleetdiff splits volume only when usage is complete.

A timed-out attempt may still complete at the provider and incur cost without
delivering usage to LiteLLM. An interrupted stream can also end with LiteLLM's
own estimated counts and a normal-looking completion marker. Streaming provenance
remains unknown in this callback. See [validation limits](VALIDATION.md#limits)
when interpreting completion and coverage.

Start the collector with a strong secret in `GENAI_SKETCH_SECRET`, a non-secret
key-version ID in `SUMMARY_KEY_ID`, and an existing private (0700) directory in
`SUMMARY_DIRECTORY`. Keep the same key and key ID across the comparison windows.

```sh
./dist/otelcol-genai-sketches --config=examples/integrations/litellm/collector.yaml
```

### Collector In Docker

The host configuration deliberately listens on `127.0.0.1`. A receiver bound to
container loopback cannot accept Docker-published traffic. For a container, use
the small endpoint override below and publish only host loopback ports.
First install Docker and cosign, then [verify a release image](../../../docs/DEPLOYMENT.md#verify-an-image)
to set `IMAGE_REF`, selecting `RELEASE=v0.10.1`.
The [release digest](https://github.com/llm-measurement/otelcol-genai-sketches/releases/download/v0.10.1/image-digest.txt)
must be `ghcr.io/llm-measurement/otelcol-genai-sketches@sha256:96f36843efd8705f336b1e7e96f72148cf186910a5f414628adec98d72e69571`.
Anonymous published-image installation checks passed on both architectures,
as noted in Deployment.
The default recipe uses `topk_keys`. The Docker path does not need `make dist`, but still
needs fleetdiff, the exports, and the private directory above.

Run as your regular, non-root host user so the private directory remains owned
and writable by that user:

```sh
docker run --rm --name genai-litellm-collector \
  --user "$(id -u):$(id -g)" --read-only --cap-drop=ALL \
  --security-opt=no-new-privileges --pids-limit=256 --memory=512m \
  -p 127.0.0.1:4318:4318 -p 127.0.0.1:8889:8889 \
  -e GENAI_SKETCH_SECRET -e SUMMARY_KEY_ID -e SUMMARY_DIRECTORY=/summaries \
  --mount "type=bind,src=$SUMMARY_DIRECTORY,dst=/summaries" \
  --mount "type=bind,src=$PWD/examples/integrations/litellm/collector.yaml,dst=/etc/collector.yaml,readonly" \
  --mount "type=bind,src=$PWD/examples/integrations/litellm/collector-container.yaml,dst=/etc/container.yaml,readonly" \
  "${IMAGE_REF:?verify the release image first}" \
  --config=/etc/collector.yaml --config=/etc/container.yaml
```

The override binds `0.0.0.0` only inside the container; do not change the published
addresses to `0.0.0.0`. Host LiteLLM still sends to `http://127.0.0.1:4318`.
If LiteLLM is also containerized, use the collector's service name on a private
Docker network instead of the proxy container's own loopback. Do not run both
host and container collectors on the same ports or summary directory.

Only bounded non-sensitive model labels are exported to Prometheus. The optional
application prompt-template annotation is keyed-hashed and never a metric label.
Leave raw-content capture disabled; counters still work without prompt keys.
The collector does not automatically sanitize a separate raw-trace pipeline.
Use the [shadow-mode recipes](../../../docs/SHADOW_MODE.md) to preserve an existing
destination, and the [deployment guide](../../../docs/DEPLOYMENT.md) for TLS,
authentication, resource limits, and private storage outside this local example.

## Compare Before And After

Allow complete collector windows on each side of the deployment, then copy one
window's unmodified summaries into each input directory. Windows follow arrival
time, not span event time: replaying old traces now is not historical backfill.
Do not edit timestamps or accounting IDs to make exports compatible.

With fleetdiff v0.2.0 or later:

```sh
fleetdiff investigate --before ./before --after ./after --expected app
```

The [single-app example](https://github.com/llm-measurement/fleetdiff/tree/main/examples/single-app)
also runs without LiteLLM, Docker, provider credentials, or model calls. It shows
200 -> 600 recorded tokens, 2 -> 3 model requests, and a missing-usage case that
refuses to explain the increase. It uses this collector's fixture exports.

## Add A Second Stack

A separately instrumented application can produce a second export. Use different
producer IDs but matching scope, keys, and extraction rules, and select the same
time windows. The default recipe uses producer `app`; set distinct IDs before
combining independently running collectors.

```sh
fleetdiff investigate --before ./before --after ./after --expected gateway,direct
```

The two producers must own disjoint model requests. Assign each inference to one
observer. The test partitions a single synthetic stream and verifies identical
counters and sketch bytes after merging. Follow the
[summary-exchange trust requirements](../../../docs/SUMMARY_EXCHANGE.md#limits-and-privacy).

## Reproduce The Checks

For real-provider accounting, use the [opt-in synthetic trial](provider-trial/README.md).
It includes the relay, fault injection, request generator, and reconciliation
command behind the GPT-5.4 table. Credentials come from your environment; raw
results stay private. The offline checks below do not make provider calls.

```sh
GOWORK=off go -C connector/genaisketchconnector test -run TestLiteLLMInvestigationFixtures -count=1
make dist
GOWORK=off go test -tags integration ./integration -run TestLiteLLMRecipeOTLPHTTP -count=1
```

## Compatibility Scope

The current recipe targets
[LiteLLM 1.114.2](https://github.com/BerriAI/litellm/tree/v1.114.2), with
experimental GenAI conventions and generic OTLP. Its installed SDK callback
passed eight local mock cases and real-binary collector readback. Historical
proxy/provider checks used 1.102.1 and 1.108.1. Test each new version, tracing
mode, or vendor preset against your traffic.
Current readback uses default request-model attribution; the served-model
profiles below remain qualified for their named producer versions.

Stock LiteLLM in this path turns absent provider usage into zeros or estimates.
The opt-in callback records what the provider sent for supported **non-streaming
OpenAI-compatible responses**, so absent usage is counted as missing. Streaming
origin remains unknown. See [source provenance](../../../docs/USAGE_PROVENANCE.md).

| Measurement | Required input | Notes |
|---|---|---|
| Model attempts | Supported `gen_ai.operation.name`, or model-attribute fallback | Includes failures and retries; wrappers are excluded |
| Input/output tokens | `gen_ai.usage.input_tokens`, `gen_ai.usage.output_tokens` | Use source provenance to distinguish provider counts from normalized output |
| Cache reads | `gen_ai.usage.cache_read.input_tokens` | Validated non-streaming subset of input |
| Reasoning tokens | `gen_ai.usage.reasoning.output_tokens` | Validated non-streaming subset of output |
| Prompt-template contributors | Optional `app.prompt.template` on model spans | Supply this application annotation |
| Distinct users and `top_users` | `llm.user` on LiteLLM model spans | The recipe maps and ranks it with legacy `enduser.id` and `user.id`; checked on 1.114.2, with historical checks on 1.102.1, 1.104.0 and 1.108.1 |
| Session contributors | Collector v0.3.0 `topk_keys` and a configured session attribute on model spans | Extend the recipe with [session attribution](../../../docs/TOPK_KEYS.md); MCP session IDs alone do not link model usage |

The synthetic `before.json` and `after.json` fixtures exercise the receiver,
accounting, disjoint-partition merge, and privacy scans. Separate live mock and
real-provider runs are recorded in [Validation](VALIDATION.md), with versions,
results, and scope. Canonical attributes pass directly to the connector.

For dynamic routing, collector v0.5.0's [served-identity profiles](../../../docs/MODEL_USAGE_SUMMARIES.md#verified-request-scope)
cover pinned LiteLLM 1.104.0 nonstreaming Chat, streaming Chat and Responses.
Choose `litellm-1.104.0-v1` for mixed traffic under one summary contract, or a
standalone profile for a single traffic class. Review its selected/response-model maps and telemetry
prerequisites before enabling per-model summaries.

### Combined LiteLLM v2 In v0.6.0

Collector/image v0.6.0 and chart 0.6.0 add
[`litellm-1.104.0-v2`](../../../docs/MODEL_USAGE_SUMMARIES.md#combined-litellm-v2-in-v060)
for mixed Chat, streaming Chat, Responses and native Messages under one summary
contract. It selects the existing standalone rules using exact native call-type
and route pairs, with no change to their stream or response validation. Both
exact selected/response maps are bound to the new contract; `responseModels` is
required and may be empty. Approve the v2 contract before comparison and do not
mix it with v1 or standalone summaries. V1 remains unchanged and rejects Messages.
Installed collector/image/chart v0.5.0 does not support v2. No recipe version pin
is changed, and selecting a profile alone does not upgrade the runtime.

### Native Messages Profile In v0.6.0

The separate [`litellm-1.104.0-messages-v1` profile](../../../docs/MODEL_USAGE_SUMMARIES.md#native-messages-profile-in-v060)
also requires collector/image v0.6.0 and chart 0.6.0. It uses the same Messages
rule as combined v2; installed v0.5.0 does not support it.

Use the stock `otel` callback with
`OTEL_SEMCONV_STABILITY_OPT_IN=gen_ai_latest_experimental`. Native spans must have
`llm.request.type=anthropic_messages` and `http.route=/v1/messages`; their "chat"
span name is not a protocol marker. Map `litellm.provider.model` exactly, not the
requested route or client response alias. Nonstreaming verifies a present
response model through the required `response_models` map, or uses selected-only
attribution when absent. Typed native `gen_ai.request.stream=true` selects the
streaming rule, which ignores echoed response names. The map may be empty;
malformed/duplicate/conflicting flags and legacy-only true remain unpriced.

Pinned native default/raw Auto Routing and recovery retained selected dispatch;
nonstreaming native responses retained provider snapshots even when client model
names differed. No native deployment/API-base field was established. These
synthetic observations do not prove actual Claude Code or translated-backend
coverage. A malformed nonstreaming response without a model lost native telemetry,
and pre-content recovery did not expose every physical attempt. The profile
cannot fill missing spans/usage and makes no new streaming finality claim.

### Limits

In the checked LiteLLM 1.108.1 Chat capture, the request's session ID appeared
only inside the stringified `metadata.requester_metadata` value. Session ranking
needs a separately tested transform that lifts a stable session attribute before
the connector; this recipe does not parse that string. The recipe does not use
`metadata.user_api_key_end_user_id` as a user fallback because it follows proxy
authentication's end-user resolution and may identify someone other than the
request's `llm.user`. The first present attribute wins; an empty `llm.user`
does not fall through to `enduser.id` or `user.id`.
