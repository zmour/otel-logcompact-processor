# Builds the lab collector with the OpenTelemetry Collector Builder (OCB).
FROM golang:1.26.12-bookworm AS build
RUN go install go.opentelemetry.io/collector/cmd/builder@v0.167.0
WORKDIR /src
COPY logcompactprocessor /src/logcompactprocessor
COPY lab/collector/builder-config.yaml /build/builder-config.yaml
RUN CGO_ENABLED=0 builder --config /build/builder-config.yaml

FROM debian:12.8-slim
COPY --from=build /build/out/otelcol-logcompact /otelcol-logcompact
RUN mkdir -p /var/lib/otelcol/storage
ENTRYPOINT ["/otelcol-logcompact"]
CMD ["--config", "/etc/otelcol/config.yaml"]
