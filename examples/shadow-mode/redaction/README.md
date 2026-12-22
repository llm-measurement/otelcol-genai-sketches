# Redact Attributes On The Existing-Backend Branch

This opt-in recipe keeps raw identity and accounting inputs local to `genaisketch`
while sending an attribute-restricted copy to an existing OTLP gRPC backend.
It uses contrib `redactionprocessor` **v0.162.0**, matching this distribution.
It does not upgrade the distribution or change the default shadow-mode examples.

```text
                        -> batch/sketches -> genaisketch -> Prometheus / summaries
OTLP receiver fan-out --|
                        -> redaction/existing -> batch/existing -> existing backend
```

Split at the receiver, before any sampler. Do not put redaction in the shared
pipeline: removing user/session/prompt attributes there would change keyed
sketches. Keep the sketch branch's operation filters, token source precedence,
missing-usage behavior, deduplication, and any existing connector settings.
The Collector copies data for the mutating backend processor; the integration
test verifies that counters and serialized sketch payloads remain unchanged.

## Run

```bash
export GENAI_SKETCH_SECRET="$(openssl rand -hex 32)"
export EXISTING_OTLP_GRPC_ENDPOINT="collector.example.net:4317"
export EXISTING_OTLP_GRPC_INSECURE="false"
./dist/otelcol-genai-sketches validate \
  --config=examples/shadow-mode/redaction/collector-grpc.yaml
./dist/otelcol-genai-sketches \
  --config=examples/shadow-mode/redaction/collector-grpc.yaml
```

Keep the existing backend's TLS/authentication settings when adapting the exporter.
An OTLP HTTP exporter can use the same branch. The supplied recipe and new tests
exercise gRPC only. Listeners bind to loopback; apply normal transport and network
controls before exposing them elsewhere. No backend credentials are span attributes.

## Input Contract And Limits

**This is attribute redaction, not an arbitrary-trace sanitizer.** Use this recipe
only when instrumentation emits non-sensitive names, status messages, trace state,
scope metadata, schema URLs, link attributes, and IDs. Disable content capture in
those fields at the source, or add separately reviewed upstream sanitization before
enabling forwarding. When that contract cannot be met, keep forwarding disabled
and use [sketches-only.yaml](../sketches-only.yaml).

The allowlist retains only `service.name`, operation/model, and current/legacy
token usage fields. Their values must be non-sensitive: an allowed key does not
make its value safe. Numeric usage fields must actually be numeric. Service,
operation, and model values must be controlled identifiers, not user input.
Trace/span IDs, timing, parent relationships, and status codes are still forwarded.
This is not anonymization; even content-free trace metadata can be linkable.

All non-allowed attribute keys are removed, including current/legacy user,
session, prompt/message, document, email, authorization, and custom attributes.
The same allowlist applies to resource, instrumentation-scope, span, and event
attributes. Do not broaden it to preserve raw request/response IDs or identity
fields. `summary: silent` avoids adding diagnostic key-name attributes.

The implementation was checked against the pinned upstream
[README](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/processor/redactionprocessor/v0.162.0/processor/redactionprocessor/README.md),
[processor.go](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/processor/redactionprocessor/v0.162.0/processor/redactionprocessor/processor.go),
[config.go](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/processor/redactionprocessor/v0.162.0/processor/redactionprocessor/config.go),
and [factory.go](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/processor/redactionprocessor/v0.162.0/processor/redactionprocessor/factory.go).
Module tag commit: `ae8c507510f48f433ab47dd1c6b01a59d6c388b5`.

| Pinned code path | Behavior with this recipe |
| --- | --- |
| `processResourceSpan`, `processSpanEvents`, `processAttrs` | Filters resource, scope, span and event attribute maps, including non-string values under disallowed keys |
| `sanitizeSpanName` | Leaves span names unchanged; optional URL/DB sanitizers are not general-purpose PII removal and are not enabled here |
| `processResourceSpan` | Does not visit link attributes, event names, status messages, trace state, scope name/version or schema URLs |
| `processAttrs`, `shouldRedactKey` | Does not validate allowed values or recursively apply this allowlist within an allowed map/array |
| `addMetaAttrs` | Emits no redaction audit attributes with `summary: silent` |
| Factory `MutatesData: true` | Declares mutation so fan-out isolates the backend copy |

## Real-Binary Proof

Keep build caches outside the checkout:

```bash
export GOCACHE="$(go env GOCACHE)" GOMODCACHE="$(go env GOMODCACHE)"
GOMAXPROCS=4 GOFLAGS=-p=2 make dist
GOMAXPROCS=4 GOFLAGS=-p=2 go test -tags integration ./integration \
  -run '^TestRedaction' -count=1 -v
```

`TestRedactionPrivacyFanout` uses the privacy-proof probe and scanner. It sends
synthetic user/session/prompt/email/bearer values under
current/legacy keys through real OTLP gRPC into the built binary. Without
redaction the backend visibly receives every canary and scanning fails. With the
recipe the forwarded copy passes, while cleartext metrics/logs/summaries and decoded
sketch payloads pass in both modes. Exact counter, accounting ID, metric and sketch
payload comparisons protect the original branch.

`TestRedactionPrivacyProofRun` executes the complete privacy-proof check with this
recipe and real OTLP gRPC ingress. All four exports must provide fresh evidence:
the probe model in metrics and new top-k logs, an advancing summary request count,
and the retained hex trace ID in the forwarded OTLPJSON copy. The Collector's pdata
codec produces the OTLPJSON; generic protobuf JSON encodes IDs differently.

`TestRedactionAttributeCoverage` verifies resource/scope/event attributes too.
`TestRedactionKnownLimits` deliberately injects canaries into untouched metadata and
allowed values and requires scanning to fail. These are read-only boundary tests,
not claims that the recipe cleans those fields. A scanner pass covers the supplied
canaries and observed surfaces, not all possible sensitive data.

For a running deployment, follow [Privacy Proof](../../../docs/PRIVACY_PROOF.md)
to bind the configured exports to readable evidence during a quiet test window.
Supply a complete plan and run:

```bash
make privacy-proof PRIVACY_ARGS='--plan /private/proof/plan.json --wait 90s --json'
```

The command sends one synthetic probe without calling a model. A clean receipt
requires fresh evidence and absent canaries on every configured surface, not just
a successful send. Keep the plan, captures and receipt private.
