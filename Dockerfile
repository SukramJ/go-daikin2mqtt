# SPDX-License-Identifier: MIT
# Copyright (C) 2026 The go-daikin2mqtt Authors.
# Multi-stage build for go-daikin2mqtt.
#
# CGO is disabled so the resulting binary is statically linked against
# Go's net package — that means the runtime image can be distroless,
# carrying no shell, no package manager and no userland to attack.
#
# characteristics.yaml is copied alongside the binary (the operator-editable
# ONECTA characteristic catalog is deliberately NOT embedded) so it can be
# overridden via a bind-mount without rebuilding.

# ---------- Stage 1: build ----------
FROM golang:1.27.5-alpine AS builder
WORKDIR /src

# Cache go.mod / go.sum separately so unrelated source edits don't
# bust the dependency-download layer.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
ARG COMMIT=none
ARG BUILD_DATE=unknown

ENV CGO_ENABLED=0
RUN go build -trimpath \
      -ldflags="-s -w \
        -X github.com/SukramJ/go-daikin2mqtt/internal/version.Version=${VERSION} \
        -X github.com/SukramJ/go-daikin2mqtt/internal/version.Commit=${COMMIT} \
        -X github.com/SukramJ/go-daikin2mqtt/internal/version.BuildDate=${BUILD_DATE}" \
      -o /out/daikin2mqtt ./cmd/daikin2mqtt && \
    go build -trimpath \
      -ldflags="-s -w \
        -X github.com/SukramJ/go-daikin2mqtt/internal/version.Version=${VERSION} \
        -X github.com/SukramJ/go-daikin2mqtt/internal/version.Commit=${COMMIT} \
        -X github.com/SukramJ/go-daikin2mqtt/internal/version.BuildDate=${BUILD_DATE}" \
      -o /out/daikin2mqtt-util ./cmd/daikin2mqtt-util && \
    mkdir /out/data

# ---------- Stage 2: runtime ----------
FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app

# Binaries + YAML assets — characteristics.yaml lives next to the binary
# so the daemon's locator picks it up via os.Executable.
COPY --from=builder /out/daikin2mqtt /out/daikin2mqtt-util /app/
COPY --from=builder /src/characteristics.yaml /src/config-template.yaml /app/
COPY --from=builder /src/LICENSE /src/THIRD-PARTY-NOTICES.md /app/

# /config is the canonical mount point for the operator's config.yaml.
# XDG_CONFIG_HOME steers config.Locate at the mount so a `docker run -v
# ./my-config:/config:ro` Just Works.
# /data is for what the daemon writes. It belongs to the user the daemon runs
# as, and a new named volume takes that over. The token and the schedules stay
# under /config unless the README's `docker run` or your own sends them to
# /data: a container that keeps them there must not lose them with an update.
COPY --from=builder --chown=nonroot:nonroot /out/data /data
VOLUME ["/config", "/data"]
ENV XDG_CONFIG_HOME=/config \
    DAIKIN_DATA_DIR=/data

# Diagnostic web UI / OAuth callback. When enabled set WEB_BIND to
# 0.0.0.0:8080 (the 127.0.0.1 default is unreachable from outside the
# container) and publish the port with `docker run -p 8080:8080`.
EXPOSE 8080

USER nonroot:nonroot
ENTRYPOINT ["/app/daikin2mqtt"]
