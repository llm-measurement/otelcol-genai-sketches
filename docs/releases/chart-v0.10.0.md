# Helm Chart 0.10.0

This stable chart pins the published collector v0.10.1 multi-architecture image
index. App version is 0.10.1. Chart configuration and feature defaults remain
unchanged from intermediate chart 0.10.0-rc.1.

```text
ghcr.io/llm-measurement/otelcol-genai-sketches@sha256:96f36843efd8705f336b1e7e96f72148cf186910a5f414628adec98d72e69571
```

The [runtime release](v0.10.1.md) includes opt-in agentgateway 1.8.1 identity
profiles and verifies the redaction processor and deployed privacy proof on the
exact image. The v0.10.0 runtime tag was rejected before artifact publication;
v0.10.1 is its fix-forward. This chart does not reference that failed tag.

Stable chart 0.10.0 uses its own signed `chart-v0.10.0` tag and
`chart-release.yml` identity. It does not rebuild or republish the runtime image.
Verify chart provenance and the runtime image signature separately, using
their respective workflow identities and exact digests.
