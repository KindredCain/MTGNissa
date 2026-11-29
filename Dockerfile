# syntax=docker/dockerfile:1

FROM busybox:1.37.0-musl AS runtime-base

FROM --platform=$BUILDPLATFORM golang:1.25-bookworm AS go-toolchain

FROM --platform=$BUILDPLATFORM node:24-bookworm-slim AS build
COPY --from=go-toolchain /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}" \
    GOPATH=/go \
    CGO_ENABLED=0
WORKDIR /src
RUN corepack enable

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY web/package.json web/pnpm-lock.yaml ./web/
RUN --mount=type=cache,target=/pnpm/store \
    cd web && corepack pnpm install --frozen-lockfile --store-dir=/pnpm/store

COPY scripts/build.mjs ./scripts/build.mjs
COPY docs/openapi.json ./docs/openapi.json
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
COPY web ./web
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH node scripts/build.mjs
COPY docker/entrypoint.sh /runtime/docker-entrypoint.sh
COPY --from=runtime-base /etc/passwd /runtime/etc/passwd
COPY --from=runtime-base /etc/group /runtime/etc/group
RUN mkdir -p /runtime/tmp /runtime/data \
    && chmod 1777 /runtime/tmp \
    && sed -i 's/\r$//' /runtime/docker-entrypoint.sh \
    && printf 'nissa:x:30542:30542:MTGNissa:/nonexistent:/bin/false\n' >> /runtime/etc/passwd \
    && printf 'nissa:x:30542:\n' >> /runtime/etc/group

FROM runtime-base
COPY --from=build /runtime/ /
COPY --from=build /src/bin/mtgnissa /mtgnissa
ENV GIN_MODE=release \
    CONFIG_FILE=/data/conf/mtgnissa.yaml \
    HTTP_ADDR=:8080 \
    LOG_DIR=/data/logs
USER 0:0
EXPOSE 8080
STOPSIGNAL SIGTERM
ENTRYPOINT ["/bin/sh", "/docker-entrypoint.sh"]
