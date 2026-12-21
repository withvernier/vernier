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

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
COPY --from=ui-builder /src/internal/desk/ui/dist ./internal/desk/ui/dist
RUN LDFLAGS="-s -w -X main.buildVersion=${VERSION} -X main.buildCommit=${COMMIT} -X main.buildTime=${BUILD_TIME}" && \
    CGO_ENABLED=0 go build -trimpath -ldflags="${LDFLAGS}" -o /out/vrn ./cmd/vrn && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/vrn-agent ./cmd/vrn-agent && \
    CGO_ENABLED=0 go build -trimpath -ldflags="${LDFLAGS}" -o /out/vrn-desk ./cmd/vrn-desk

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

USER postgres
WORKDIR /workspace

ENV HOME=/var/lib/postgresql \
    VRN_DOCKER_PUBLIC_HOST=127.0.0.1:8791 \
    PATH="/usr/lib/postgresql/17/bin:/usr/local/bin:${PATH}"

EXPOSE 8791

HEALTHCHECK --interval=15s --timeout=3s --start-period=20s --retries=3 \
  CMD test "$(curl -fsS --noproxy '*' -o /dev/null -w '%{http_code}' -H "Host: ${VRN_DOCKER_PUBLIC_HOST}" http://127.0.0.1:8791/readyz)" = 204

ENTRYPOINT ["/usr/local/bin/vrn-desk"]
CMD ["-listen", "0.0.0.0", "-port", "8791", "-data", "/data"]
