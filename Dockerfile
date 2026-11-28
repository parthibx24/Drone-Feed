# StarWatch central server: drone-gateway (Go) serving the React UI.
#   docker build -t starwatch-server .

# The image is built on a small, shared server (2 CPUs, 8 GB, many other
# apps). Each stage uses one CPU and capped memory, so a build is slower
# but can't starve the server: building the UI and both Go programs at
# once froze it (load 92) on 2026-11-28.

# 1. React UI. The type check (TypeScript 7, a Go program) runs on one
# thread, and Node's heap is capped.
FROM node:22-slim AS web
ENV NODE_OPTIONS=--max-old-space-size=1536 GOMAXPROCS=1
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npx tsc --noEmit --singleThreaded && npx vite build

# 2. Go server, compiling one package at a time, with the compiler's
# garbage collector working harder (GOGC=25): the MAVLink dialects are
# huge generated packages, and this cuts the peak from 2.6 to 1.9 GB.
FROM golang:1.26-alpine AS server
ENV GOMAXPROCS=1 GOFLAGS=-p=1 GOGC=25
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal/ internal/
COPY server/ server/
COPY drone/ drone/
COPY tools/ tools/
ARG VERSION=docker
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/drone-gateway ./server/cmd/drone-gateway

# 3. Runtime: small image with ffmpeg/ffprobe for server-side recording.
# The package cache is a build cache mount, so on a slow or dropping link
# a retry (here, or the next deploy) keeps the packages already fetched.
FROM alpine:3.22
RUN --mount=type=cache,target=/etc/apk/cache,sharing=locked \
    set -e; \
    for i in 1 2 3 4 5 6; do \
      if apk add --update-cache ffmpeg ca-certificates tzdata wget; then break; fi; \
      [ "$i" = 6 ] && exit 1; \
      echo "apk add failed (try $i), retrying" >&2; sleep 10; \
    done; \
    adduser -D -H -u 10001 starwatch; \
    mkdir -p /recordings /config; \
    chown starwatch /recordings
COPY --from=server /out/drone-gateway /usr/local/bin/drone-gateway
COPY --from=web /src/frontend/dist /app/web
USER starwatch
EXPOSE 8091
VOLUME ["/recordings"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8091/healthz || exit 1
ENTRYPOINT ["drone-gateway", "-config", "/config/gateway.yaml", "-json-logs"]
