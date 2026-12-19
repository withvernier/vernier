# syntax=docker/dockerfile:1

FROM golang:1.26-bookworm AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ctx ./cmd/vrn && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/vrn-agent ./cmd/vrn-agent && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/vrn-desk ./cmd/vrn-desk

FROM postgres:17-bookworm AS runtime

RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates curl git && \
    rm -rf /var/lib/apt/lists/* && \
    mkdir -p /data /workspace && \
    chown -R postgres:postgres /data && \
    chmod 0700 /data

COPY --from=builder /out/ctx /usr/local/bin/vrn
COPY --from=builder /out/vrn-agent /usr/local/bin/vrn-agent
COPY --from=builder /out/vrn-desk /usr/local/bin/vrn-desk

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
