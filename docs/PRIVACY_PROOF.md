# Check Your Collector's Exported Surfaces

`make privacy-proof` sends one synthetic OTLP trace through your running
collector and prints a result for each configured export. No model is called.
The canaries are a fake user, session, prompt, email and bearer token. The
receipt contains the config digest, probe ID, output digests and results, not
the canary values or captured telemetry.
The existing fake user also populates `agentgateway.user` and `agentgateway.group`,
and the fake session populates `agentgateway.session`; these remain collector
canaries, not a check of JWT resolution or gateway stdout.

## Run

Use a quiet test window with no unrelated traffic, or an isolated deployment of
the exact config you use. Supply that config after resolving includes and
environment-dependent structure. The command does not rewrite it or restart
your collector. Keep the config, captures and receipt private.

1. Make each output readable: the Prometheus scrape, a complete collector-log
   capture, the summary directory, and a readback of **each** forwarded trace
   destination. Start captures before the check. Forwarded copies must be OTLP
   JSON/JSONL trace exports, retaining trace IDs; an arbitrary backend API response
   or a screenshot is not that evidence. A local file may be refreshed while the
   command waits. Readback URLs must return the same supported formats.
2. Create a private plan such as the one below. Paths are relative to the plan.
   The keys identify pipeline signal plus exporter ID, and connector log/summary
   IDs. The tool checks the complete set against your config; an omitted or
   unreadable destination fails before sending the probe.
3. Run from this repository with Go and Make:

```sh
make privacy-proof PRIVACY_ARGS='--plan /private/proof/plan.json --wait 90s --json'
```

```json
{
  "config": "collector.yaml",
  "quiet_window": true,
  "otlp_http": {"url": "http://127.0.0.1:4318/v1/traces"},
  "surfaces": {
    "metrics/prometheus": {"url": "http://127.0.0.1:8889/metrics"},
    "logs/genaisketch": {"file": "collector.log"},
    "summaries/genaisketch": {"directory": "summaries"},
    "traces/otlp_grpc/existing": {"file": "forwarded-otlp.jsonl"}
  }
}
```

Match the IDs to your config. Remove bindings only when that export is absent;
disabled top-k or summary output is reported as `NOT_CONFIGURED`, not `PASS`.
Multiple collector log writers require `logs/genaisketch/0`, `/1`, and so on,
in the config's `service.telemetry.logs.output_paths` order; none is skipped.
Supported layouts have one active `genaisketch` connector, Prometheus metric
exports, and readable forwarded trace copies. Unknown pipeline signals or metric
exporters fail rather than disappearing from the checklist. Use an existing
receiver; the check does not enable one for you. For gRPC replace `otlp_http` with
`"otlp_grpc": {"endpoint": "127.0.0.1:4317", "insecure": true}`. Remote gRPC
uses TLS by default; optional `ca_file`, `certificate_file` and private `key_file`
support your deployed trust configuration.

For authentication, add `headers_file` to the relevant URL binding. That file
contains a JSON object of header names and values and must be mode 0600 or
stricter. Ingress and each readback have separate credentials. Never put real
credentials in the plan URL, arguments or public evidence. HTTPS is required
except on loopback; redirects and ambient HTTP proxies are disabled.

## Read The Result

`PASS` requires fresh evidence, not merely a successful send: a request metric
with the unique non-sensitive probe model, a new top-k snapshot with that model,
an advancing request count in a current summary, and the probe trace ID in every
forwarded copy. This needs a model slice in the config and a quiet window for the
summary comparison. Filtering, sampling, overflow or a missing slice can make the
check incomplete; none is reported as clean. Wait up to the configured export
interval (maximum five minutes). There is no automatic resend.

Each surface is scanned for raw and JSON-escaped canaries; JSON log strings and
base64 sketch payloads are decoded and scanned too. Missing, stale, oversized or
unreadable evidence and a partial OTLP acknowledgement cause a nonzero exit.
Bounds are 16 MiB per file/HTTP response, 512 summaries and 64 MiB total summary
data, with a shared 64 MiB decode/work budget and a 250,000-value structure cap.
Only regular files are read; pipes are refused without waiting for a writer.
Incomplete structured tails fail rather than certifying a partial log as clean.
Use bounded captures for a probe rather than an entire production log.

Unmodified shadow forwarding is expected to **fail** on the forwarded copy:
hashing inside the connector does not redact another branch. This check does not
claim that a backend deleted historical data, that the supplied config matches a
remote process automatically, or that five canaries prove every possible field
safe. Keep application content out of other span metadata as well.

For attribute-restricted forwarding, use the opt-in [redaction recipe](../examples/shadow-mode/redaction/README.md).
It keeps sketch inputs local and applies `allowed_keys` to the backend copy;
read its non-sensitive-metadata contract before enabling that branch.

The integration suite runs the same scanner on real collector exports and plants
leaks in every surface, including decoded sketch state. To reproduce:

```sh
make dist
go test ./internal/privacyproof ./cmd/privacy-proof
go test -tags integration ./integration -run '^TestPrivacyProofOnDeployedConfig$' -count=1 -v
```
