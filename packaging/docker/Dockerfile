# syntax=docker/dockerfile:1.7@sha256:a57df69d0ea827fb7266491f2813635de6f17269be881f696fbfdf2d83dda33e
# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex

ARG GO_IMAGE=golang:1.26.12-bookworm@sha256:3b99e9aac875be108f84977411858dff8155b1ee26f154a4c025139f7b3353ff
ARG RUNTIME_IMAGE=gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION
WORKDIR /src

COPY go.mod go.sum builder.yaml otel.version LICENSE ./
COPY scripts/collector-version/*.go ./scripts/collector-version/
COPY connector/genaisketchconnector/go.mod connector/genaisketchconnector/go.sum ./connector/genaisketchconnector/
COPY connector/genaisketchconnector/*.go ./connector/genaisketchconnector/
COPY connector/genaisketchconnector/LICENSE ./connector/genaisketchconnector/LICENSE
COPY converter/otlphttpkeepaliveconverter/go.mod converter/otlphttpkeepaliveconverter/go.sum ./converter/otlphttpkeepaliveconverter/
COPY converter/otlphttpkeepaliveconverter/*.go ./converter/otlphttpkeepaliveconverter/
COPY converter/otlphttpkeepaliveconverter/LICENSE ./converter/otlphttpkeepaliveconverter/LICENSE

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOWORK=off go build -o /usr/local/bin/go-licenses \
      github.com/haproxytech/go-licenses/v2 && \
    GOWORK=off go run ./scripts/collector-version --distribution "$VERSION" /tmp/builder.yaml && \
    env "dist.output_path=/out" \
      GOWORK=off CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go run go.opentelemetry.io/collector/cmd/builder@$(cat otel.version) \
      --config=/tmp/builder.yaml && \
    cp /src/LICENSE /out/LICENSE && \
    cd /out && \
    GOWORK=off CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
      /usr/local/bin/go-licenses save . \
      --save_path=/out/licenses/third-party

FROM ${RUNTIME_IMAGE}
COPY --from=build /out/otelcol-genai-sketches /otelcol-genai-sketches
COPY --from=build /out/licenses/third-party /licenses/third-party
COPY configs/production.yaml /etc/otelcol-genai-sketches/config.yaml
COPY LICENSE /licenses/otelcol-genai-sketches/LICENSE

USER 65532:65532
ENV GENAI_SKETCH_MEMORY_LIMIT_MIB=1843 \
    GENAI_SKETCH_MEMORY_SPIKE_MIB=307
EXPOSE 4317 4318 8889 13133
ENTRYPOINT ["/otelcol-genai-sketches"]
CMD ["--config", "/etc/otelcol-genai-sketches/config.yaml"]
