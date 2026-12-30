# syntax=docker/dockerfile:1.7
ARG GO_VERSION=1.26
# React console — built once here, embedded by the Go builder below
# (internal/platformapi/console/dist; go:embed).
# No Node in the runtime image.
FROM node:22-alpine AS ui
WORKDIR /ui
COPY ui/package.json ui/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY ui/ ./
# One number/date format for every viewer; empty = en-US with European separators.
ARG CONSOLE_LOCALE=
RUN VITE_CONSOLE_LOCALE=${CONSOLE_LOCALE} npm run build

FROM golang:${GO_VERSION} AS builder
WORKDIR /workspace
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
# Explicit per-directory COPY (allow-list) — keeps the builder layer cache
# tight: edits to docs/, test/, examples/, deploy/, scripts/, top-level
# *.md, etc. do NOT bust this layer. If a new top-level Go package is ever
# added (e.g. pkg/), it must be added here or `go build` fails with
# "package not found".
COPY cmd/ ./cmd/
COPY api/ ./api/
COPY internal/ ./internal/
COPY ee/ ./ee/
# The embedded CRDs: `ach lite` admits resources against them.
COPY config/crd/ ./config/crd/
# Vite outDir is ../internal/platformapi/console/dist relative to /ui — keep the
# paths in sync with ui/vite.config.ts.
COPY --from=ui /internal/platformapi/console/ ./internal/platformapi/console/
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} \
    go build \
      -trimpath \
      -ldflags="-s -w -X github.com/ackstorm/ach/cmd/ach/cmd.Version=${VERSION}" \
      -o /out/ach \
      ./cmd/ach
# Runtime image: alpine + git + ca-certificates.
#
# git is required at runtime by internal/sources/git/Fetcher, which the
# operator invokes to clone Plugin/Instruction/Artifact/PluginMarketplace
# upstreams. gcr.io/distroless/static:nonroot does NOT ship git, so any
# external-ref reconcile fails with "exec: git: not found". alpine is
# the smallest base that ships git + ca-certs via apk; the resulting
# image is ~40 MB (vs ~6 MB for distroless static), which is acceptable
# given the operator is the only mode that needs git.
#
# Security posture: CGO_ENABLED=0 so the ach binary has no libc deps;
# alpine's musl is unused. nonroot user (uid 65532) is created so the
# binary runs unprivileged, matching the prior distroless behaviour and
# the chart's securityContext.runAsNonRoot=true.
FROM alpine:3.23
# /var/cache/ach and /var/lib/ach are owned by nonroot so a volume mounted
# there by `ach lite` (no Kubernetes) starts writable.
RUN apk add --no-cache git ca-certificates && \
    addgroup -g 65532 -S nonroot && \
    adduser -u 65532 -S nonroot -G nonroot && \
    mkdir -p /var/cache/ach /var/lib/ach && \
    chown 65532:65532 /var/cache/ach /var/lib/ach
WORKDIR /
COPY --from=builder /out/ach /ach
# Bake the SQL migrations into the image at /db/migrations so the
# `ach migrate` subcommand (Plan 08 init container) finds them at the
# default ACH_MIGRATIONS_PATH without needing a configmap mount.
COPY db/migrations /db/migrations
COPY LICENSE NOTICE /licenses/
COPY ee/LICENSE /licenses/ee/LICENSE
USER 65532:65532
ENTRYPOINT ["/ach"]
