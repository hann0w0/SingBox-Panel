# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:26-alpine@sha256:86e5f875d14818ce8131f24a3e8936c20694140045b8f03b645e60534852424e AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web /src/web/dist/ ./internal/assets/web/
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT
# Every panel embeds both Linux Agent architectures and the compiled frontend so
# the runtime image only ships a single self-contained binary.
RUN --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    cp cmd/agent/VERSION internal/assets/agents/VERSION && \
    for arch in amd64 arm64; do \
      out="internal/assets/agents/singbox-panel-agent-linux-$arch"; \
      CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -buildvcs=false \
        -ldflags "-s -w -X main.version=$(cat cmd/agent/VERSION)" \
        -o "$out" ./cmd/agent || exit 1; \
      checksum="$(sha256sum "$out")" || exit 1; \
      printf '%s\n' "${checksum%% *}" > "${out}.sha256" || exit 1; \
      gzip -9 -f "$out" || exit 1; \
    done && \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} \
    go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/singbox-panel ./cmd/panel

FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS runtime
RUN apk add --no-cache ca-certificates && \
    addgroup -g 10001 panel && adduser -D -H -u 10001 -G panel panel && \
    mkdir -p -m 0700 /app/data && chown 10001:10001 /app/data
WORKDIR /app
COPY --from=backend /out/singbox-panel /usr/local/bin/singbox-panel
ENV SINGBOX_PANEL_DEPLOYMENT=docker \
    SINGBOX_PANEL_LISTEN=:8080 \
    SINGBOX_PANEL_DB_DSN=/app/data/singbox-panel.db
USER 10001:10001
VOLUME ["/app/data"]
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD sh -c 'wget -q -T 3 -O /dev/null "http://127.0.0.1:${SINGBOX_PANEL_LISTEN##*:}/api/ready"' || exit 1
ENTRYPOINT ["/usr/local/bin/singbox-panel"]
