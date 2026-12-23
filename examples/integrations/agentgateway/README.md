# Who Used The Tokens? Which Session Took Over?

One user goes from **1,200 to 10,920 tokens**. One session goes from **10% to 91%
of model attempts**. The application total stays at 12,000 tokens per window, so
a totals chart alone would miss the change.

This recipe targets **agentgateway v1.8.1**, **collector v0.10.1** and
**fleetdiff v0.15.0** with synthetic requests to find the change:

`fleetdiff investigate`, opening lines:

<!-- investigate-output -->
```text
1 of 10 tracked sessions flagged for review: 91.00% of attributed model attempts.
Reported tokens: 12000 -> 12000; model attempts: 100 -> 100.
```

`fleetdiff scan`, findings for the changed window:

<!-- scan-output -->
```text
  session-1 now holds 91% of model attempts (newly prominent in this scan).
  user-1 now holds 91% of tokens (newly prominent in this scan).
```

Users rank by reported tokens; sessions rank by model attempts, including attempts
without usage. A custom workflow ranking appears in the collector's snapshot logs.
The same recipe also runs through [Agent Router, captured as Envoy AI Gateway 1.1.0](../envoy-ai-gateway/README.md).

## Run It

Verify the pinned collector v0.10.1 image's signature and provenance using
[Deployment](../../../docs/DEPLOYMENT.md#verify-an-image), selecting `RELEASE=v0.10.1`
and this recipe's image-index digest:
`sha256:96f36843efd8705f336b1e7e96f72148cf186910a5f414628adec98d72e69571`.
The [release digest](https://github.com/llm-measurement/otelcol-genai-sketches/releases/download/v0.10.1/image-digest.txt)
must match that pin. The published image passed anonymous fresh-cache installation
on both architectures, including deployed privacy proof and native-capture profile
replays. Run the full recipe to check its gateway-specific behavior too.

The earlier December 22, 2026 pin refresh checked the official
[Collector release digest](https://github.com/llm-measurement/otelcol-genai-sketches/releases/download/v0.9.0/image-digest.txt),
[stable chart digest](https://github.com/llm-measurement/otelcol-genai-sketches/releases/download/chart-v0.9.0/chart-digest.txt)
and registry manifest bytes. Agentgateway's
[v1.8.1 release workflow](https://github.com/agentgateway/agentgateway/blob/v1.8.1/.github/workflows/release.yml)
publishes the pinned GHCR image; the configuration matches its
[released schema](https://github.com/agentgateway/agentgateway/blob/v1.8.1/schema/config.json).
These checks do not qualify container runtime. The report excerpts and captured
gateway mappings below are historical checks on agentgateway 1.6.0. Rerun the
full recipe to qualify the refreshed stack; retain the assertions as acceptance gates.

From the repository root, with Docker Compose, Python 3.10+, OpenSSL, curl and
[GitHub CLI](https://cli.github.com/) installed. Install the released fleetdiff
binary using its checksum-pinned installer; the installer verifies the release
attestation and archive checksum:

```sh
mkdir -p .cache
curl --fail --location --proto '=https' --tlsv1.2 \
  https://raw.githubusercontent.com/llm-measurement/fleetdiff/v0.15.0/scripts/install.sh \
  -o .cache/install-fleetdiff.sh
printf '%s\n' '60a981c2b729d6f42e2c85ffb7b47cd3fc25fc930a12940038ff21d0047a77c6  .cache/install-fleetdiff.sh' | shasum -a 256 -c -
sh .cache/install-fleetdiff.sh v0.15.0 .cache/fleetdiff-recipe
python3 -B examples/integrations/agentgateway/check.py \
  --fleetdiff .cache/fleetdiff-recipe/fleetdiff \
  --output .cache/agentgateway-recipe
```

Allow about three minutes after the images download: the test collects eight real
20-second windows. No provider account or key is needed. Images are pinned by
digest, no host ports are opened, and the test removes its containers and temporary
signing keys when it finishes. Use a new output directory on each run.

Read the saved reports, or rerun the released commands yourself:

```sh
.cache/fleetdiff-recipe/fleetdiff investigate \
  --before .cache/agentgateway-recipe/before.json \
  --after .cache/agentgateway-recipe/after.json --expected app
.cache/fleetdiff-recipe/fleetdiff scan .cache/agentgateway-recipe/archive \
  --expected app --baseline 6 --as-of "$(cat .cache/agentgateway-recipe/as-of.txt)"
```

`scan` returns **3** for this planted change. The quiet control returns **0**.
The saved reference time makes the scan reproducible after the demo finishes.

## Use It With Your Gateway

Keep your current trace destination. The recipe fans out the same spans:

```text
agentgateway -> collector -> existing trace backend
                         -> metrics, snapshot logs and summary files
```

[gateway.yaml](gateway.yaml) obtains `user.id` from the verified JWT subject,
not from a caller's user header. JWT authentication is strict; the test rejects
missing and tampered credentials and attempts to spoof the user header. Replace
the synthetic issuer, audience and JWKS with your own authentication settings.
On native agentgateway 1.8.1, the access log also includes raw
`agentgateway.user`, `agentgateway.group` and `agentgateway.session`. Removing
only `jwt.sub` leaves those identities visible at info level. The recipe removes
all four names from stdout; keep those removals when changing log verbosity.

Removal also affects database-backed request-log identity columns. The separate
`accessLog.database.add` map restores the verified JWT subject only to the private
database. `config.standardAttributes.session` sets the application's explicit
session-header source, and the database mapping uses resolved
`request.agent.session` so native agent-header fallbacks are preserved. Directly
mapping the database field to just `agent-session-id` would erase those fallbacks.
YAML anchors keep the JWT source and explicit session-header expression shared
with the existing custom tracing mappings; tracing still exports `user.id` and
`session.id` to the collector. A shared `jwt.groups[0]` expression supplies
`config.standardAttributes.group` and the database-only `agentgateway.group`.
It selects the first verified JWT group, never a caller-supplied group header.
When `groups` is absent or empty, native expression evaluation supplies no group
value and the database column remains NULL; no group is invented. The issuer's
group claim must be appropriately scoped for your deployment. Group identity
remains removed from stdout and is not added to the collector's tracing mappings.

The database-only map does not enable database storage. If storage is enabled,
its identities remain private; `llm: metadata` avoids requesting prompt/completion
payload storage. Database rows and the raw trace backend are not sanitized
outputs. The full recipe still scans gateway stdout separately. Native syntax
validation and unit projections do not replace that runtime privacy gate.

For database snapshots instead of collector summaries, see fleetdiff's
[agentgateway source-reader guide](https://github.com/llm-measurement/fleetdiff/blob/main/docs/AGENTGATEWAY.md).
That reader is unreleased and requires a build from main; it is absent from
v0.15.0. The released binary used in this recipe reads collector summaries.

The historical mappings were checked against both the
[v1.6.0 tracing implementation](https://github.com/agentgateway/agentgateway/blob/v1.6.0/crates/agentgateway/src/telemetry/trc.rs)
and captured spans. The refreshed configuration retains them using the
[v1.8.1 tracing fields](https://github.com/agentgateway/agentgateway/blob/v1.8.1/crates/agentgateway/src/telemetry/trc.rs);
the runtime test must verify them again:

| Request source | Span attribute | Ranking |
| --- | --- | --- |
| Verified `jwt.sub` | `user.id` | User tokens |
| `agent-session-id` header | `session.id` | Session model attempts |
| `x-workflow` header, prefixed with `workflow:` | `app.workflow` | Workflow tokens in snapshot logs |

Use your application's stable session and workflow identifiers. The device and
MCP-resource mappings in the example are privacy test inputs; omit them when they
are not needed. Content capture remains off.

[collector.yaml](collector.yaml) hashes the mapped fields and requests these rankings:

```yaml
topk_keys:
  - {field: user_key, weight: tokens}
  - {field: session_key, weight: requests}
  - {field: workflow_key, weight: tokens}
```

It also explicitly maps native 1.8.1 `gen_ai.usage.reasoning_tokens` before the
standard `gen_ai.usage.reasoning.output_tokens` alias. The Helm recipe carries
the same `connector.weights.reasoning_output_tokens_from` override. Core defaults
are unchanged: the first valid alias wins, a differing later alias is flagged
as conflicting, and absent reasoning stays unreported. Reasoning is an output
subset: output 3 with reasoning 1 still contributes 3 output tokens, not 4.

Keep identity attributes out of `slices`. This test's **17 metric series stay the
same as the number of active identities rises from one to ten**; series depend on
the slice configuration, not the ranked identities. See the
[metric cardinality contract](../../../docs/METRICS.md).

Point `otlp/existing` at your own destination and follow the
[shadow-mode configuration](../../../docs/SHADOW_MODE.md) for TLS and production
export queues. Use a persistent secret from your secret manager, and archive
summary files before their retention expires, as described in
[summary exchange](../../../docs/SUMMARY_EXCHANGE.md) and
[fleetdiff scan](https://github.com/llm-measurement/fleetdiff/blob/v0.15.0/docs/SCAN.md).

## Workflow Rankings In Loki

Forward the collector's JSON stdout to your existing Loki destination with the
fixed stream label `service_name="otelcol-genai-sketches"`. Keep hashes in the log
body, never as stream labels. Paste [workflows.logql](workflows.logql) into Grafana
Explore:

```logql
# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
{service_name="otelcol-genai-sketches"}
| json
| msg="genaisketch topk snapshot"
| line_format `{{.payload_json}}`
| json slices="slices"
| line_format `{{range $s := fromJson .slices}}{{if eq $s.field "workflow_key"}}window={{$s.window_start_unix_nano}} total={{$s.total_weight}} {{range $i := $s.items}}rank={{$i.rank}} hash={{$i.hash}} tokens={{$i.estimate}} bounds=[{{$i.lower_bound}},{{$i.upper_bound}}] {{end}}{{end}}{{end}}`
|~ "hash="
```

The leading workflow has `tokens=10920 bounds=[10920,10920]` in the changed window.
The test loads actual collector snapshots into isolated **Loki 3.7.8**, runs this
query, and checks that the only stored label is the fixed service name.

## Helm Mapping

[chart-values.yaml](chart-values.yaml) applies the same field mappings and shadow
destination to **chart 0.10.0**, using the collector v0.10.1 image digest.
Chart and collector versions advance independently. The command uses the
published chart 0.10.0 OCI digest, verified independently from the runtime image:

```sh
helm template rankings \
  oci://ghcr.io/llm-measurement/charts/otelcol-genai-sketches@sha256:2d6f501f36044f5554829e1258d8cc0ee31465aed0c350f60f03f0a57e31ed58 \
  -f examples/integrations/agentgateway/chart-values.yaml
```

Set up the hashing secret and receiver security using the
[deployment guide](../../../docs/DEPLOYMENT.md) before deploying.
The example egress rule allows TCP 4317 only to pods labelled
`app.kubernetes.io/name=existing-collector` in namespace `observability`.
Replace the endpoint and both selectors together to match your approved backend;
do not disable the chart's network policy to make forwarding work.
For summary files and local investigation, add the storage and readback settings
from [Summary Export With Helm](../../../docs/SUMMARY_EXPORT_HELM.md).

## What The Test Checks

The `gateway-rankings` CI matrix runs both released gateways without credentials.
Each run checks 800 model spans, exact counters, the preserved shadow copy, top-N
membership and bounds in populated snapshots for all three fields in all eight
windows, user/session investigation, an unusual scan, and a quiet control. It also
checks label names and unchanged metric-series identities.

User, session, workflow, device, MCP-resource and prompt sentinels are checked
against metrics, all container logs, summary files and decoded sketch state,
fleetdiff text/JSON, and Loki results and labels. Positive controls confirm that
the scanner detects each sentinel and the mapped identities reached the gateway's
real spans. **`backend.jsonl` is the private raw shadow copy and intentionally
contains the synthetic identities. Do not share it as a sanitized report.**

## Limits

The [served-identity profile](../../../docs/MODEL_USAGE_SUMMARIES.md#verified-request-scope)
has also been checked on agentgateway 1.6.0 streaming Chat and recovery, using the
same response-model contract as nonstreaming Chat. That section states the
separate identity and usage-coverage limits. Those captures do not qualify
agentgateway 1.8.1 or rename the versioned 1.6.0 profile.

This is a synthetic functional test, not a load or billing study. Hashes are
pseudonymous; the existing trace backend keeps its own data policy. Workflow values
use the existing `user:v1` hash domain with a `workflow:` prefix in their own field,
not a newly registered domain. Session and workflow headers describe activity;
they are not authorization decisions. **fleetdiff v0.15.0 does not read custom keys
yet; `workflow_key` is shown in snapshot logs only.** A separate Kubernetes test
checks these field mappings with synthetic OTLP input, summary storage, and
readback; it does not deploy the gateway runtime in Kubernetes. The Loki test verifies
the query and labels by replaying logs, not a production log-shipping deployment.
