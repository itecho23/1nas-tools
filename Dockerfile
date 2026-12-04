# Development image (and deploy/test/compose.yaml). The build stage calls the
# same ./build.sh as the release workflow so both produce identical binaries;
# the frontend is built in the web stage and embedded via internal/webassets.
#
# Web stage: build the Vue frontend (web/dist).
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

# Build stage: static Go binary (pure Go SQLite, no cgo) via build.sh.
FROM golang:1.26-alpine AS build
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
ARG TARGETARCH=amd64
ARG VERSION=0.0.0-dev
ARG UPDATE_REPO="itecho23/1nas-tools"
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY build.sh ./
COPY cmd ./cmd
COPY internal ./internal
# The catalog is source data embedded into the binary (catalog/embed.go).
# internal/api tests also load ../web/public/apps (system entry icons).
COPY catalog ./catalog
COPY web/public/apps ./web/public/apps
COPY --from=web /web/dist ./web/dist
RUN chmod +x ./build.sh \
    && VERSION="${VERSION}" UPDATE_REPO="${UPDATE_REPO}" \
       ./build.sh --skip-web --arch "${TARGETARCH}" --out /out

# Test stage: used by deploy/test/compose.yaml (test-runner service).
FROM build AS test
RUN go test ./... -count=1

# Runtime stage: minimal image. The manager runs as root inside the
# container because it needs access to the host Docker socket (equivalent to
# host root by design).
FROM alpine:3.22 AS runtime
ARG TARGETARCH=amd64
ARG VERSION=0.0.0-dev
ARG UPDATE_REPO="itecho23/1nas-tools"
LABEL org.opencontainers.image.title="1NAS-TOOLS" \
      org.opencontainers.image.description="家庭 NAS 的 Docker 应用桌面（源码公开，非商业许可）" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.source="https://github.com/${UPDATE_REPO}" \
      org.opencontainers.image.licenses="PolyForm-Noncommercial-1.0.0"

# docker-cli provides /usr/bin/docker. docker-cli-compose installs the compose
# plugin so `docker compose` works inside the manager container. Both packages
# are available in Alpine 3.22's community repository (verified on the actual
# image: docker-cli 28.3.3-r5, docker-cli-compose 2.36.2-r5).
# ALPINE_MIRROR lets restricted/offline build networks point apk at a mirror
# without changing the default upstream repository.
ARG ALPINE_MIRROR=""
RUN if [ -n "${ALPINE_MIRROR}" ]; then \
        cp /etc/apk/repositories /tmp/apk-repositories.orig; \
        sed -i "s|dl-cdn.alpinelinux.org|${ALPINE_MIRROR}|g" /etc/apk/repositories; \
    fi \
    && apk add --no-cache ca-certificates tzdata docker-cli docker-cli-compose \
    && if [ -f /tmp/apk-repositories.orig ]; then \
        mv /tmp/apk-repositories.orig /etc/apk/repositories; \
    fi

COPY --from=build /out/1nas-tools_linux_${TARGETARCH} /usr/local/bin/1nas-tools
# Compatibility symlink: older images, scripts and docs invoke /usr/local/bin/panel.
RUN ln -s 1nas-tools /usr/local/bin/panel

# PANEL_DATA_DIR has no default here on purpose: the Compose_File must set it to
# the absolute host path that is mounted at the same path (Same_Path_Mount).
ENV PANEL_INSTALL_MODE=docker \
    PANEL_PORT=9080 \
    PANEL_HOST_ROOT=/host \
    PANEL_DOCKER_HOST=unix:///var/run/docker.sock \
    PANEL_COMPOSE_BIN="docker compose"
EXPOSE 9080
HEALTHCHECK --interval=10s --timeout=5s --start-period=5s --retries=6 \
    CMD wget -qO- http://127.0.0.1:9080/healthz >/dev/null || exit 1
STOPSIGNAL SIGTERM
ENTRYPOINT ["/usr/local/bin/1nas-tools"]
