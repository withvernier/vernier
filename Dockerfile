# syntax=docker/dockerfile:1

FROM oven/bun:1.4.4 AS ui-builder

WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile

COPY web/ ./
RUN bun run build

FROM golang:1.26.10-bookworm@sha256:5de7c99eb78ca5e515a4c340235d0955ec5964a5071c492c15503d7c267da473 AS go-builder

ARG VERSION=dev
ARG COMMIT=none
ARG BUILD_TIME=unknown
ARG OFFICIAL_PLUGINS="office research jira telegram trace-import hindsight github confluence secret-scan"

WORKDIR /src
COPY go.mod go.sum ./
COPY pkg/pluginapi/go.mod ./pkg/pluginapi/
COPY plugins/office/go.mod plugins/office/go.sum ./plugins/office/
COPY plugins/research/go.mod plugins/research/go.sum ./plugins/research/
COPY plugins/jira/go.mod plugins/jira/go.sum ./plugins/jira/
COPY plugins/telegram/go.mod ./plugins/telegram/
COPY plugins/trace-import/go.mod plugins/trace-import/go.sum ./plugins/trace-import/
COPY plugins/hindsight/go.mod ./plugins/hindsight/
COPY plugins/github/go.mod plugins/github/go.sum ./plugins/github/
COPY plugins/confluence/go.mod plugins/confluence/go.sum ./plugins/confluence/
COPY plugins/secret-scan/go.mod plugins/secret-scan/go.sum ./plugins/secret-scan/
RUN go mod download && \
    for plugin in ${OFFICIAL_PLUGINS}; do \
      (cd "plugins/${plugin}" && go mod download) || exit 1; \
    done

COPY . .
COPY --from=ui-builder /src/internal/desk/ui/dist ./internal/desk/ui/dist
RUN LDFLAGS="-s -w -X main.buildVersion=${VERSION} -X main.buildCommit=${COMMIT} -X main.buildTime=${BUILD_TIME}" && \
    CGO_ENABLED=0 go build -trimpath -ldflags="${LDFLAGS}" -o /out/vrn ./cmd/vrn && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/vrn-agent ./cmd/vrn-agent && \
    CGO_ENABLED=0 go build -trimpath -ldflags="${LDFLAGS}" -o /out/vrn-desk ./cmd/vrn-desk && \
    mkdir -p /out/plugins && \
    for plugin in ${OFFICIAL_PLUGINS}; do \
      mkdir -p "/out/plugins/${plugin}" && \
      (cd "plugins/${plugin}" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
        -o "/out/plugins/${plugin}/vrn-plugin-${plugin}" "./cmd/vrn-plugin-${plugin}") && \
      cp "plugins/${plugin}/manifest.json" "/out/plugins/${plugin}/manifest.json" && \
      chmod 0755 "/out/plugins/${plugin}/vrn-plugin-${plugin}" && \
      chmod 0644 "/out/plugins/${plugin}/manifest.json" || exit 1; \
    done && \
    (cd /out/plugins && find . -type f ! -name SHA256SUMS | sed 's|^\./||' | LC_ALL=C sort | xargs sha256sum > SHA256SUMS) && \
    chmod 0644 /out/plugins/SHA256SUMS && \
    (cd /out/plugins && sha256sum -c SHA256SUMS) && \
    chmod -R a+rX,go-w /out/plugins

FROM postgres:17.12-bookworm@sha256:b05ed042e6779f57c6a9b67eb475035c254a7ac8b6dfb1280491aa5bd83da3b8 AS runtime

RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates curl git && \
    rm -rf /var/lib/apt/lists/* && \
    mkdir -p /data /workspace && \
    chown -R postgres:postgres /data && \
    chmod 0700 /data

COPY --from=go-builder /out/vrn /usr/local/bin/vrn
COPY --from=go-builder /out/vrn-agent /usr/local/bin/vrn-agent
COPY --from=go-builder /out/vrn-desk /usr/local/bin/vrn-desk
COPY --from=go-builder --chown=root:root /out/plugins /usr/local/lib/vernier/plugins

USER postgres
WORKDIR /workspace

ENV HOME=/var/lib/postgresql \
    VRN_DOCKER_PUBLIC_HOST=127.0.0.1:8791 \
    VRN_PLUGINS_DIR=/usr/local/lib/vernier/plugins \
    PATH="/usr/lib/postgresql/17/bin:/usr/local/bin:${PATH}"

EXPOSE 8791

HEALTHCHECK --interval=15s --timeout=3s --start-period=20s --retries=3 \
  CMD test "$(curl -fsS --noproxy '*' -o /dev/null -w '%{http_code}' -H "Host: ${VRN_DOCKER_PUBLIC_HOST}" http://127.0.0.1:8791/readyz)" = 204

ENTRYPOINT ["/usr/local/bin/vrn-desk"]
CMD ["-listen", "0.0.0.0", "-port", "8791", "-data", "/data"]
