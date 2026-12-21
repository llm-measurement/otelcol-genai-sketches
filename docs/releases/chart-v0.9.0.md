# Helm Chart 0.9.0

This stable chart pins the published collector v0.9.0 multi-architecture image
index. App version is 0.9.0. Chart configuration and feature defaults remain
unchanged from intermediate chart 0.9.0-rc.1.

```text
ghcr.io/llm-measurement/otelcol-genai-sketches@sha256:fa91eaa7f4726254d33fa6256dbae2d548474c4065c2283cd603140c1c608895
```

The [runtime release](v0.9.0.md) fixes six vulnerabilities that affect v0.8.0
and refuses four more raw identity attributes as slice labels. Check that
release's upgrade note before moving a deployment from chart 0.8.0.

Stable chart 0.9.0 uses its own signed `chart-v0.9.0` tag and
`chart-release.yml` identity. It does not rebuild or republish the runtime image.
Verify chart provenance and the runtime image signature separately, using
their respective workflow identities and exact digests.
