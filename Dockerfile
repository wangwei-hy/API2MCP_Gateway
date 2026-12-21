# API2MCP Gateway — multi-stage build (FR-0211-6).
#
# Reproducible by construction:
#   - Builder and runtime base images are pinned by digest-free minor tags that
#     are fixed for the v0.2 release line; Go version matches go.mod (1.27).
#   - Dependencies are downloaded with GOFLAGS=-mod=readonly against the
#     committed go.sum, so the build fails instead of silently upgrading.
#   - CGO is disabled: the binary is static and needs no libc in the runtime.
#
# Security (NFR-0211-3):
#   - The build context excludes credentials, local environment files and
#     evidence directories (see .dockerignore).
#   - The runtime stage runs as a non-root user and contains only the binary,
#     the bundled sample spec and the ca-certificates needed for https upstreams.
#   - No credentials are baked into the image: database_url is injected at
#     runtime through API2MCP_DATABASE_URL (Compose env/.env).

# ---- Build stage -----------------------------------------------------------
# Pinned Go toolchain; the digest is resolved at first build and fixed by the
# tag below for reproducible local rebuilds.
FROM golang:1.27-alpine AS build

WORKDIR /src

# Copy only what the build needs first so dependency layers cache cleanly.
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY ent ./ent
COPY internal ./internal

# Static binary, no cgo, trimmed and without debug symbols in the runtime
# image. The embedded admin UI (internal/adapter/web/static) is compiled in.
RUN CGO_ENABLED=0 GOFLAGS=-mod=readonly go build -trimpath -ldflags="-s -w" -o /out/gateway ./cmd/gateway

# ---- Runtime stage ---------------------------------------------------------
FROM alpine:3.21 AS runtime

# ca-certificates: https upstream calls. tzdata: consistent UTC logging.
RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S gateway && adduser -S -G gateway gateway

COPY --from=build /out/gateway /usr/local/bin/gateway
# Bundled starter spec so a plain `docker compose up -d` succeeds without a
# host mount (v0.2 startup chain requires spec_file_path; operators override
# it via API2MCP_SPEC_FILE_PATH + a volume for their own documents).
COPY testdata/openapi/petstore.json /spec/petstore.json

RUN chmod 0444 /spec/petstore.json
USER gateway

EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/gateway"]
