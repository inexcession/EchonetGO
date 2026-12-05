# Build from repo root context:
#   docker build -f addon_echonetgo_beta/Dockerfile --build-arg BUILD_VERSION=1.0.0-rc.1 --build-arg BUILD_ARCH=amd64 .
#
# Home Assistant overrides BUILD_FROM and BUILD_ARCH automatically during add-on builds.
ARG BUILD_FROM=ghcr.io/hassio-addons/base:20.1.0
FROM --platform=$BUILDPLATFORM golang:1.26.5-alpine AS builder
ARG TARGETOS
ARG TARGETARCH
ARG BUILD_VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . /src
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -buildvcs=false -ldflags="-s -w -X main.version=${BUILD_VERSION}" -o /echonetgo ./cmd/echonetgo

FROM ${BUILD_FROM}
ARG BUILD_VERSION=dev
ARG BUILD_ARCH=amd64
COPY --from=builder /echonetgo /usr/bin/echonetgo
COPY --chmod=0755 addon_echonetgo_beta/rootfs/run.sh /run.sh
# Default specs shipped with the addon (can be overridden by /config/specs)
COPY --from=builder /src/etc/specs /usr/share/echonetgo/specs

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD addr=$([ -f /data/options.json ] && jq -r '.listen_addr // empty' /data/options.json 2>/dev/null || printf '%s' "${ECHONET_LISTEN_ADDR:-}") && \
      addr=${addr:-:9191} && host=${addr%:*} && port=${addr##*:} && \
      case "$host" in ""|0.0.0.0|"[::]") host=127.0.0.1 ;; esac && \
      curl --noproxy '*' -gfsS "http://${host}:${port}/health" >/dev/null

LABEL \
  org.opencontainers.image.title="EchonetGO (Beta)" \
  org.opencontainers.image.description="ECHONET Lite polling service in Go" \
  org.opencontainers.image.version="${BUILD_VERSION}" \
  org.opencontainers.image.licenses="MIT" \
  org.opencontainers.image.source="https://github.com/inexcession/EchonetGO" \
  io.hass.name="EchonetGO (Beta)" \
  io.hass.description="ECHONET Lite polling service in Go" \
  io.hass.version="${BUILD_VERSION}" \
  io.hass.type="addon" \
  io.hass.arch="${BUILD_ARCH}"

CMD [ "/run.sh" ]
