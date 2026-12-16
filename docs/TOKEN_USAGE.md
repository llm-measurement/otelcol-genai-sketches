# Investigating Token Consumption

Find where reported token volume is accumulating and which slice, user, session,
or prompt carries it. Use this guide to investigate unexpected consumption,
sometimes called "token maxing."

## What You Can Answer

The exported signals can help answer:

- Did token volume rise because request volume rose?
- Did the average reported tokens per request increase?
- Which bounded team, model, provider, or route slice carries the increase?
- Is reported token volume concentrated in a small number of prompt signatures?
- How much of the request stream has incomplete aggregate token usage?

## Instrumentation Requirements

Matched LLM request spans should carry:

- `gen_ai.operation.name`, or a span-level `gen_ai.request.model` for compatibility;
- `gen_ai.usage.input_tokens` when input usage is available; and
- `gen_ai.usage.output_tokens` when output usage is available.

The attribute names are configurable in `weights`. Input and output usage are
independently optional on spans. See [Token Fields](ACCOUNTING.md#token-fields)
for missing usage and cache/reasoning subset accounting.

Configure a small number of bounded, non-sensitive slices for dimensions operators
can act on, such as team, model, provider, or route. Slice values are exported as
plaintext Prometheus labels. Do not use user IDs, prompt text, request IDs, session
IDs, or other sensitive or high-cardinality values as slices.

## Run The Example

```bash
git clone https://github.com/llm-measurement/otelcol-genai-sketches.git
cd otelcol-genai-sketches
sh examples/demo.sh up
```

The command returns after the containers start. After at least a minute, open the
provisioned dashboard at [http://localhost:3000](http://localhost:3000). The example
deliberately emits uneven model traffic, high-cardinality prompt signatures, and
some requests without usage so each investigation surface is visible.

Only Docker with Compose v2 and a shell are needed after checkout. The first run
builds the collector inside Docker and can take several minutes.

For controlled examples with exact expected results, see
[tool spans versus model requests](investigations/TOOL_SPANS.md) and
[missing usage versus lower consumption](investigations/MISSING_USAGE.md).
Run both against the live stack with `sh examples/demo.sh investigate`.

## PromQL Workflow

Reported token rate by bounded slice:

```promql
sum by (slice, slice_value, overflow) (
  rate(gen_ai_sketch_total_tokens_total[5m])
)
```

Request rate over the same dimensions:

```promql
sum by (slice, slice_value, overflow) (
  rate(gen_ai_sketch_requests_total[5m])
)
```

Average reported tokens per matched request:

```promql
sum by (slice, slice_value, overflow) (
  rate(gen_ai_sketch_total_tokens_total[5m])
)
/
sum by (slice, slice_value, overflow) (
  rate(gen_ai_sketch_requests_total[5m])
)
```

The denominator is observed model attempts, including failed attempts and retries
that emit matching spans, and attempts with no reported usage. It is not unique
user requests. Read this ratio alongside the missing-usage fraction below.

Input and output token rates can be compared independently:

```promql
sum by (slice, slice_value, overflow) (
  rate(gen_ai_sketch_input_tokens_total[5m])
)
```

```promql
sum by (slice, slice_value, overflow) (
  rate(gen_ai_sketch_output_tokens_total[5m])
)
```

Fraction of matched requests missing input or output usage:

```promql
sum(rate(gen_ai_sketch_missing_token_usage_total[5m]))
/
sum(rate(gen_ai_sketch_requests_total[5m]))
```

Overflow traffic by slice:

```promql
sum by (slice) (
  rate(gen_ai_sketch_requests_total{overflow="true"}[5m])
)
```

A non-zero overflow result means the configured slice capacity was exceeded. The
traffic remains counted under one `__overflow__` value, but that portion cannot be
localized to a newly observed slice value.

## Interpreting The Signals

| Observation | Supported interpretation | Check next |
| --- | --- | --- |
| Token rate and request rate rise together while tokens/request stays stable | More matched request traffic is carrying more reported tokens | Slice by team, model, provider, or route |
| Token rate and tokens/request rise while request rate is stable | Matched requests or responses report more tokens on average | Compare input and output rates; inspect top-k signatures |
| One bounded slice rises while peers remain stable | The reported increase is localized to that configured dimension | Investigate the owning service or team |
| A few top-k signatures carry much of the window weight | Reported token volume is concentrated in recurring keyed prompt signatures | Correlate hashes in a controlled application-owned mapping |
| Missing-usage fraction rises | Token totals cover a shrinking portion of matched requests | Repair instrumentation before drawing completeness conclusions |
| Attempts rise, recorded tokens per attempt fall, and missing usage rises | Failures or retries may be increasing; telemetry loss can give the same pattern | Inspect errors, retry settings, and usage provenance; do not infer lower consumption or a loop |
| Overflow traffic rises | Slice cardinality exceeded the configured retained-state capacity | Revisit slice choice or capacity; do not promote identifiers into labels |

When usage is missing, Fleetdiff keeps the counters visible but returns
`cannot_determine` for its volume split. The ratio above is an investigation
clue; inspect coverage before interpreting the change.

## Inspecting Token-Weighted Top-K

With `topk` greater than zero, the collector emits periodic `genaisketch topk
snapshot` structured log records. Set `topk: 0` to omit this surface and its
frequent-items state. In the example stack:

```bash
sh examples/demo.sh topk user_key
sh examples/demo.sh topk prompt_key
```

Each slice entry includes the window, total reported weight, maximum error, and
ranked keyed hashes with `estimate`, `lower_bound`, and `upper_bound`. The snapshot
uses no-false-negative mode, favoring recall when selecting candidate heavy hitters.
The bounds, rather than the estimate alone, describe what the sketch guarantees.

The connector ranks prompt signatures by default. From v0.3.0, you can opt into
user/session keys with [topk_keys](TOPK_KEYS.md). The demo configuration enables
users and prompts, so both commands above work without changes.
The displayed unit is tokens unless that entry explicitly uses request weights.

An authorized application owner can look up a controlled set of known prompt
templates by recomputing their hashes using
`llm-sketchkit`, the same secret, and the `prompt:v1` domain. Keep that mapping and
the secret inside the same restricted trust boundary; do not export them to a broad
dashboard or log index.

## Acting On Results

For a tested rule set over existing bounded team slices, see
[Per-Team Token-Budget Burn Alerts](../examples/prometheus/token-budget/README.md).

Prometheus-compatible backends can alert on token rate, tokens per request,
missing-usage fraction, or overflow. Structured-log tooling can route top-k snapshots
to a restricted investigation surface. Budget enforcement, loop termination, model
routing, and context management belong in an application or control component that
consumes these signals and has authority to act.

## Limits

The report narrows an investigation; a flag is not proof of a loop, waste, or a
causal explanation for a change. Missing usage limits completeness. Prompt hashes
support authorized lookup, not recovery of unknown text. These signals measure
consumption and concentration, not task value or remaining model context capacity.
For invoice reconciliation, see [Accounting](ACCOUNTING.md#attribution-and-reconciliation).

For complete signal semantics, see [Metrics](METRICS.md). For field mappings and
capacity controls, see [Configuration](CONFIGURATION.md).
