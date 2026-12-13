#!/usr/bin/env bash
#
# scripts/dev.sh — run a command inside the devtools container.
#
# Host has no Go toolchain. All `go`, `kubebuilder`, `controller-gen`,
# `kustomize`, `setup-envtest`, `make`, etc. invocations must go through
# this wrapper.
#
# The wrapper:
#   * mounts the repo at /workspace (read-write, host UID:GID preserved)
#   * mounts /var/run/docker.sock so the container can drive the host
#     Docker daemon (used by kind / docker-based test harnesses)
#   * adds the docker group so the in-container user can write to the socket
#   * persists Go module and build caches under .gocache/ for fast reruns
#   * leaves ENVTEST_BIN_DIR at the image default (/opt/envtest, set in
#     Dockerfile.devtools) so the Makefile's setup-envtest --bin-dir reads the
#     BAKED k8s control-plane assets with zero download
#
# Usage:
#   ./scripts/dev.sh go build ./...
#   ./scripts/dev.sh kubebuilder init --domain ackstorm.ai --multigroup
#   ./scripts/dev.sh make manifests
#   ./scripts/dev.sh bash         # interactive shell inside the container

set -euo pipefail

WORKSPACE="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# Content-address the local image on sha256(Dockerfile.devtools) — the SAME
# key .github/workflows/devtools-image.yml uses for the GHCR image. The tag
# used to be a fixed `:latest`, and the build below only fires when the image
# is ABSENT, so editing Dockerfile.devtools changed nothing: every caller kept
# running the stale toolchain (old Go, old pinned tools, old GOFLAGS) with no
# signal, while CI ran the new one. Keying on the hash makes an edit miss the
# cache and rebuild by itself. Old images linger as garbage — `make
# clean-docker` reclaims them.
DEVTOOLS_HASH="$(sha256sum "${WORKSPACE}/Dockerfile.devtools" | cut -c1-12)"
IMAGE="${ACH_DEVTOOLS_IMAGE:-ach-devtools:${DEVTOOLS_HASH}}"

# If we are already inside the devtools container, run the command directly.
# Auto-wrapping make targets (Makefile `container_target` macro) re-invoke
# ./scripts/dev.sh from within; this prevents nested containers.
if [[ "${ACH_IN_DEVTOOLS:-0}" == "1" ]]; then
    exec "${@:-bash}"
fi

# Host requirement: docker only. Fail fast with a clear message rather than
# letting a downstream `kind`/`helm` call die cryptically.
if ! docker info >/dev/null 2>&1; then
    echo "scripts/dev.sh: docker daemon not reachable — is Docker running and is your user in the docker group?" >&2
    exit 1
fi

# One Go build + module cache per machine, shared by every checkout and worktree:
# Go's own default locations, safe across concurrent builds. A cache per worktree
# costs ~6 GB each and a cold build every time. Per-workspace state stays under
# .gocache (gitignored). Pre-create so docker doesn't mkdir them as root.
GO_BUILD_CACHE="${HOME}/.cache/go-build"
GO_MOD_CACHE="${HOME}/go/pkg/mod"
mkdir -p "${GO_BUILD_CACHE}" \
         "${GO_MOD_CACHE}" \
         "${WORKSPACE}/.gocache/gopath" \
         "${WORKSPACE}/.gocache/kube"

# Keep the container-mounted kubeconfig (.gocache/kube/config, exported as
# KUBECONFIG below) in lock-step with the live kind cluster. kind binds a
# fresh random API-server port per `up` and writes only the host's
# ~/.kube/config; our container copy can go stale, or end up the empty
# skeleton kind leaves on a failed read — in which case kubectl silently
# falls back to its legacy http://localhost:8080 default and 404s. The
# authoritative sync lives in scripts/cluster.sh (create_cluster); this is the
# safety net for clusters created out-of-band (e.g. `kind create cluster` by
# hand). Best-effort, atomic, and a no-op when no kind cluster exists, so
# non-k8s commands (go build, lint) are unaffected.
KIND_CLUSTER="${ACH_KIND_CLUSTER:-ach-e2e}"
if command -v kind >/dev/null 2>&1 && kind get clusters 2>/dev/null | grep -qx "${KIND_CLUSTER}"; then
    if kind get kubeconfig --name "${KIND_CLUSTER}" > "${WORKSPACE}/.gocache/kube/config.tmp" 2>/dev/null \
       && [[ -s "${WORKSPACE}/.gocache/kube/config.tmp" ]]; then
        mv -f "${WORKSPACE}/.gocache/kube/config.tmp" "${WORKSPACE}/.gocache/kube/config"
    else
        rm -f "${WORKSPACE}/.gocache/kube/config.tmp"
    fi
fi

DOCKER_GID="$(getent group docker 2>/dev/null | cut -d: -f3 || true)"
DOCKER_GROUP_ADD=()
if [[ -n "${DOCKER_GID}" ]]; then
    DOCKER_GROUP_ADD=(--group-add "${DOCKER_GID}")
fi

# TTY only if stdin is a terminal — keeps CI / non-interactive callers working.
TTY_ARGS=()
if [[ -t 0 && -t 1 ]]; then
    TTY_ARGS=(-it)
fi

# Build image on first use (or when forced).
if [[ "${ACH_DEVTOOLS_REBUILD:-0}" = "1" ]] || \
   ! docker image inspect "${IMAGE}" >/dev/null 2>&1; then
    echo "scripts/dev.sh: building ${IMAGE} (first run or rebuild requested)" >&2
    docker build -t "${IMAGE}" -f "${WORKSPACE}/Dockerfile.devtools" "${WORKSPACE}"
fi

# Worktree gitdir mount (#3097): when WORKSPACE is a git worktree, its
# `.git` is a FILE (`gitdir: /path/to/main/.git/worktrees/agent-XXX`),
# not a directory. The referenced gitdir lives OUTSIDE the worktree, so
# without a second mount any `git` invocation inside the container
# fatals with "not a git repository". Detect the worktree case and also
# bind-mount the main repo's `.git/` dir at the SAME absolute path the
# `.git` file points at — that path is what `git rev-parse` follows.
WORKTREE_GIT_MOUNT=()
if [[ -f "${WORKSPACE}/.git" ]]; then
    # `.git` is a file → worktree. Resolve the main repo's .git/ dir.
    GITDIR_PATH="$(awk '/^gitdir: /{print $2; exit}' "${WORKSPACE}/.git")"
    if [[ -n "${GITDIR_PATH}" ]]; then
        # GITDIR_PATH looks like /home/.../ach/.git/worktrees/agent-XXX
        # The main .git is the parent of the `worktrees` dir.
        MAIN_GIT_DIR="$(dirname "$(dirname "${GITDIR_PATH}")")"
        if [[ -d "${MAIN_GIT_DIR}" ]]; then
            WORKTREE_GIT_MOUNT=(-v "${MAIN_GIT_DIR}:${MAIN_GIT_DIR}:ro")
        fi
    fi
fi

# Default command: drop into bash if no args.
if [[ $# -eq 0 ]]; then
    set -- bash
fi

# Half the Docker host's memory: a process past it is killed in the container
# before the host runs out.
MEMORY_LIMIT=$(($(docker info --format '{{.MemTotal}}') / 2))

# --init: make as PID 1 ignores a forwarded SIGTERM, so a killed client would
# leave the container running forever with its recipe already dead.
exec docker run --rm --init "${TTY_ARGS[@]}" \
    --memory "${MEMORY_LIMIT}" --memory-swap "${MEMORY_LIMIT}" \
    --user "$(id -u):$(id -g)" \
    "${DOCKER_GROUP_ADD[@]}" \
    --add-host=host.docker.internal:host-gateway \
    --add-host=ach.e2e.local:127.0.0.1 \
    --network=host \
    -v "${WORKSPACE}:/workspace" \
    -v "${GO_BUILD_CACHE}:/gocache/build" \
    -v "${GO_MOD_CACHE}:/gocache/mod" \
    "${WORKTREE_GIT_MOUNT[@]}" \
    -v /var/run/docker.sock:/var/run/docker.sock \
    -e ACH_IN_DEVTOOLS=1 \
    -e DELETE_ON_FAILURE="${DELETE_ON_FAILURE:-0}" \
    -e HOME=/workspace/.gocache \
    -e GOPATH=/workspace/.gocache/gopath \
    -e GOCACHE=/gocache/build \
    -e GOMODCACHE=/gocache/mod \
    -e KUBECONFIG=/workspace/.gocache/kube/config \
    -e HOST_PWD="${WORKSPACE}" \
    -w /workspace \
    "${IMAGE}" \
    "$@"
