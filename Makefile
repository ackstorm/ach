# Image URL to use all building/pushing image targets
VERSION ?= dev
IMG ?= ghcr.io/ackstorm/ach:$(VERSION)

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set).
# Guarded with `command -v go` so host-only targets (hooks, cluster-up, ...) do
# not surface a "make: go: No such file or directory" error: go lives inside the
# devtools container (see scripts/dev.sh), not on PATH.
ifeq (,$(shell command -v go >/dev/null 2>&1 && go env GOBIN))
GOBIN=$(shell command -v go >/dev/null 2>&1 && go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# Be aware that the target commands are only tested with Docker which is
# scaffolded by default. However, you might want to replace it to use other
# tools. (i.e. podman)
CONTAINER_TOOL ?= docker

# --- execution-context routing (explicit opt-in; NO magic-by-prefix) -------
# container_target re-runs a PRIVATE target ($1, conventionally _name) inside
# the devtools container, unless we are already inside it. Each public target
# that needs the Go/helm toolchain calls this explicitly, so `make help` stays
# honest and a future host-only target is never auto-wrapped by accident.
#
# $(MAKEOVERRIDES) forwards the caller's command-line variable assignments
# (e.g. PKG=… FOCUS=… RUN=… TIMEOUT=… BASE_REF=…). It is REQUIRED on the
# dev.sh path: scripts/dev.sh only forwards an explicit -e allowlist into the
# container, so MAKEFLAGS (which normally carries command-line overrides to a
# sub-make) does NOT cross the docker boundary. Without this, arg-taking
# wrappers like test-envtest-pkg/e2e-focus would see empty $(PKG)/$(RUN).
ACH_IN_DEVTOOLS ?= 0
# MAKEOVERRIDES is raw `VAR=value` text spliced straight into the recipe line
# below, which make hands to bash — so a value carrying shell metacharacters
# gets re-parsed AS SHELL. `FOCUS='TestA|TestB'` became a PIPELINE:
#   ./scripts/dev.sh make ... FOCUS=TestA | TestB PKG=...
# which silently truncated -run to TestA, ran `TestB` as a command
# ("TestB: command not found"), and failed with Error 127 — a green-looking
# selector that never ran half the tests you asked for.
# Re-quote each override so bash sees one literal word per assignment.
# Values containing spaces or single quotes are still not supported (foreach
# splits on whitespace); no caller needs them, and they were already broken.
SAFE_OVERRIDES = $(foreach o,$(MAKEOVERRIDES),'$(o)')
define container_target
	@if [ "$(ACH_IN_DEVTOOLS)" = "1" ]; then \
		$(MAKE) --no-print-directory $(1) $(SAFE_OVERRIDES); \
	else \
		./scripts/dev.sh $(MAKE) --no-print-directory $(1) $(SAFE_OVERRIDES); \
	fi
endef

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

# Host-only kubectl targets (wait-*, logs-*) must resolve the kind
# cluster's API server through the kubeconfig scripts/cluster.sh writes
# (.gocache/kube/config), NOT the host's ambient ~/.kube/config: a stale
# same-named context there points at a dead API-server loopback port and
# yields "connection refused" against a perfectly healthy cluster
# (observed: wait-ach reaching :43541 after a cluster recreate moved the
# port to :37325). Only pin when the file exists, so a no-cluster host
# falls back to its ambient config. Container targets are unaffected:
# scripts/dev.sh hardcodes -e KUBECONFIG=/workspace/.gocache/kube/config
# in `docker run`, overriding this inherited value. Inside devtools the container's own
# KUBECONFIG is already right, so it is never re-pinned there.
ifneq (,$(wildcard $(CURDIR)/.gocache/kube/config))
ifneq (1,$(ACH_IN_DEVTOOLS))
export KUBECONFIG := $(CURDIR)/.gocache/kube/config
endif
endif

.PHONY: all
all: build-all

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Diagnostics

.PHONY: doctor
doctor: ## Fast local preflight: docker, devtools image, socket, cache paths, in-container tools, kubeconfig (if present). No network.
	@echo "== ach doctor (fast) =="
	@docker info >/dev/null 2>&1 && echo "OK   docker daemon reachable" || { echo "FAIL docker daemon unreachable"; exit 1; }
	@test -S /var/run/docker.sock && echo "OK   /var/run/docker.sock present" || echo "WARN /var/run/docker.sock not a socket on host"
	@docker image inspect ach-devtools:latest >/dev/null 2>&1 && echo "OK   ach-devtools:latest present" || echo "WARN ach-devtools:latest absent (built on first ./scripts/dev.sh use)"
	@for d in .gocache/gopath .gocache/envtest .gocache/kube; do test -d "$$d" && echo "OK   $$d" || echo "WARN $$d missing (created on first dev.sh run)"; done
	@./scripts/dev.sh bash -c 'for t in go helm kind kubectl golangci-lint controller-gen setup-envtest; do command -v $$t >/dev/null 2>&1 && echo "OK   (container) $$t" || echo "FAIL (container) $$t MISSING"; done'
	@test -f .gocache/kube/config && echo "OK   kubeconfig present (.gocache/kube/config)" || echo "INFO no kubeconfig yet (run make cluster-up)"

.PHONY: disk-check
disk-check: ## Refuse to start a cluster or e2e run with under 5 GB free on the workspace disk.
	@free=$$(df -Pk . | awk 'NR==2 {print int($$4/1048576)}'); \
	test "$$free" -ge 5 || { echo "ERROR: $$free GB free on the workspace disk; a cluster or e2e run needs 5" >&2; exit 1; }

.PHONY: doctor-cluster
doctor-cluster: ## Deep cluster preflight: free ports, values files, chart pins, helm template, image pull/build, kind→docker socket. Touches network.
	$(call container_target,_doctor-cluster)
_doctor-cluster:
	bash scripts/cluster.sh preflight

.PHONY: shell
shell: ## Interactive shell inside the devtools container.
	./scripts/dev.sh bash

.PHONY: clean-cache
clean-cache: ## Remove ./.gocache, unlocking Go's read-only modcache first (fixes 'Permission denied' on rm / worktree deletion). Host-only; re-created on next dev.sh use.
	@if [ ! -e .gocache ]; then echo "No ./.gocache here — nothing to clean."; exit 0; fi
	@echo "Unlocking read-only Go modcache dirs under ./.gocache ..."
	@chmod -R u+w .gocache 2>/dev/null || true
	rm -rf .gocache
	@echo "Removed ./.gocache (re-created on next ./scripts/dev.sh use)."

.PHONY: clean
clean: clean-cache ## Remove all build artifacts: bin/, dist/, testbin/, and ./.gocache. Host-only.
	rm -rf bin dist testbin
	@echo "Removed bin/ dist/ testbin/ cover*.out (tool + service binaries re-fetched/rebuilt on next make)."

# clean-docker is intentionally NOT a dependency of `clean` — `clean` is a
# docker-free, host-only fs sweep. This target reclaims docker disk and is
# opt-in (and SAFE to run with a kind cluster up): it prunes ONLY build cache
# (always 0-active) and DANGLING/untagged images. It never touches running
# containers, tagged images (kind node / ach-devtools / ach), or volumes — so
# the e2e cluster survives. NOT `docker system prune` and NOT `image prune -a`
# (both would evict the kind node + devtools images, forcing an expensive
# re-pull/re-build). Build cache is the big reclaim (tens of GB on a busy host).
.PHONY: clean-docker
clean-docker: ## Reclaim docker disk: prune ALL build cache + DANGLING images only. Safe with a cluster up (never touches running containers, tagged images, or volumes). Host-only.
	@command -v docker >/dev/null 2>&1 || { echo "docker not on PATH — nothing to prune."; exit 0; }
	@echo "Pruning docker build cache (all) + dangling images — active containers/tagged images/volumes untouched ..."
	docker builder prune -af
	docker image prune -f
	@echo "Reclaimed build cache + dangling images. Kind cluster, devtools/ach/kind images, and volumes preserved."

.PHONY: clear
clear: clean-cache clean-docker ## Reclaim BOTH ./.gocache and docker disk (build cache + dangling images). Host-only; clean-cache + clean-docker combined.

##@ Development

# NOTE: paths is scoped to ./api/... and ./internal/... (NOT the kubebuilder
# default ./...) because the repo also hosts a separate Go module under
# verification/ for the Phase 0 spike (plan 01-01). With paths="./...",
# controller-gen descends into verification/ and fails on its read-only
# Go module cache. ./internal/... was added in plan 01-04 so the
# NoOpReconciler's RBAC markers (+kubebuilder:rbac:...) are picked up.
.PHONY: gen-manifests
gen-manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	# crd:allowDangerousTypes=true is required because Team.spec.budget.limit
	# is *float64 (per spec §6.7 "Float64 precision is adopted for v1alpha1").
	# controller-gen rejects float types by default; the spec explicitly chose
	# this contract, so the flag is the documented kubebuilder escape hatch.
	$(CONTROLLER_GEN) rbac:roleName=ach-manager-role crd:allowDangerousTypes=true webhook paths="./api/..." paths="./internal/..." output:crd:artifacts:config=config/crd/bases

.PHONY: gen-code
gen-code: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	$(CONTROLLER_GEN) object:headerFile=hack/boilerplate.go.txt paths="./api/..."
	scripts/fix-spdx.sh

.PHONY: fix-spdx
fix-spdx: ## Prepend the SPDX header to any in-scope *.go file missing it.
	scripts/fix-spdx.sh

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: fmt-check
fmt-check: ## Fail if any Go file is not gofmt-clean (no mutation).
	$(call container_target,_fmt-check)
_fmt-check:
	@out=$$(gofmt -l $$(git ls-files '*.go' | grep -v -E 'zz_generated|/vendor/')); \
	if [ -n "$$out" ]; then echo "Not gofmt-clean:"; echo "$$out"; exit 1; fi; \
	echo "OK gofmt-clean"

.PHONY: test-full
test-full: ## All non-cluster tests (unit + envtest, race-enabled).
	$(call container_target,_test-full)
_test-full: _test-unit _test-envtest

.PHONY: test-unit
test-unit: ## Pure-logic unit tests (~10s warm).
	$(call container_target,_test-unit)
_test-unit: _fmt-check vet
	# `go test` defaults to -p=GOMAXPROCS across packages (speedup-ideas §5 confirmed).
	# Exclusions: internal/controller (envtest), test/e2e (cluster).
	# Anything else is pure-logic.
	go test -v -race -shuffle=on -count=1 \
		$$(go list ./... | grep -v -E "/internal/controller|/test/e2e")

.PHONY: test-ui
test-ui: ## Console unit tests (tsc type-check + vitest) — npm ci runs if ui/node_modules is absent.
	$(call container_target,_test-ui)
_test-ui:
	@test -d ui/node_modules || npm --prefix ui ci
	npm --prefix ui run type-check
	npm --prefix ui test

.PHONY: test-scripts
test-scripts: ## Self-check the release and CI shell scripts.
	bash scripts/release-scripts-test.sh

.PHONY: test-envtest
test-envtest: ## Controller envtest with -race (CI gate, ~7m).
	$(call container_target,_test-envtest)
_test-envtest: gen-manifests gen-code fmt vet setup-envtest
	@# Runs envtest packages concurrently. Green runs show package status
	@# plus slow tests; failed packages dump their captured logs.
	@KUBEBUILDER_ASSETS="$$($(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(ENVTEST_BIN_DIR) -p path)"; \
	export KUBEBUILDER_ASSETS; \
	scripts/run-envtest-packages.sh --race --timeout 15m -- ./internal/controller/...

.PHONY: test-envtest-fast
test-envtest-fast: ## Controller envtest WITHOUT -race (dev loop, ~3m).
	$(call container_target,_test-envtest-fast)
_test-envtest-fast: setup-envtest
	@# Runs envtest packages concurrently. Green runs show package status
	@# plus slow tests; failed packages dump their captured logs.
	@KUBEBUILDER_ASSETS="$$($(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(ENVTEST_BIN_DIR) -p path)"; \
	export KUBEBUILDER_ASSETS; \
	scripts/run-envtest-packages.sh --timeout 10m -- ./internal/controller/...

.PHONY: test-integration
test-integration: ## Integration tests (build tag: integration; testcontainers).
	$(call container_target,_test-integration)
_test-integration:
	go test -tags=integration -count=1 -timeout=15m ./...

.PHONY: test-integration-pkg
test-integration-pkg: ## Integration tests for one package. Usage: make test-integration-pkg PKG=./internal/db [FOCUS=TestX]
	$(call container_target,_test-integration-pkg)
_test-integration-pkg:
	@test -n "$(PKG)" || (echo "ERROR: PKG=... required" >&2; exit 1)
	go test -tags=integration -v -count=1 -timeout=15m $(if $(FOCUS),-run '$(FOCUS)',) $(PKG)

.PHONY: test-unit-pkg
test-unit-pkg: ## Unit tests for one package. Usage: make test-unit-pkg PKG=./internal/litellm/...
	$(call container_target,_test-unit-pkg)
_test-unit-pkg:
	@test -n "$(PKG)" || (echo "ERROR: PKG=... required" >&2; exit 1)
	go test -v -race -count=1 $(PKG)

.PHONY: test-envtest-pkg
test-envtest-pkg: ## envtest for one package. Usage: make test-envtest-pkg PKG=./internal/controller/... [FOCUS=TestX] [TIMEOUT=10m]
	$(call container_target,_test-envtest-pkg)
_test-envtest-pkg: setup-envtest
	@test -n "$(PKG)" || (echo "ERROR: PKG=... required" >&2; exit 1)
	@# No `script -q /dev/null -c "..."` TTY fake here. It re-evaluated its -c
	@# string in a second shell, so an alternation FOCUS was parsed as a
	@# PIPELINE: FOCUS='TestA|TestB' ran `go test -run TestA | TestB ./pkg`,
	@# which silently dropped TestB from -run, piped go test into a
	@# nonexistent command, and died "write /dev/stdout: broken pipe" /
	@# Error 127. -v streams without the fake (same as _test-unit-pkg and
	@# run-envtest-packages.sh), so drop it and single-quote FOCUS.
	@KUBEBUILDER_ASSETS="$$($(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(ENVTEST_BIN_DIR) -p path)"; \
	export KUBEBUILDER_ASSETS; \
	go test -v -count=1 -timeout $(or $(TIMEOUT),10m) $(if $(FOCUS),-run '$(FOCUS)',) $(PKG)

.PHONY: test-smoke-idempotency
test-smoke-idempotency: ## Accelerated AC-R1 idempotency smoke (10s window).
	$(call container_target,_test-smoke-idempotency)
_test-smoke-idempotency: gen-manifests gen-code fmt vet setup-envtest
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(ENVTEST_BIN_DIR) -p path)" go test -count=1 -timeout 60s -run TestIdempotencyNoMutationSteadyState ./internal/controller/...

.PHONY: test-smoke-idempotency-long
test-smoke-idempotency-long: ## Real 35-min AC-R1 idempotency test (local-only, on demand).
	$(call container_target,_test-smoke-idempotency-long)
_test-smoke-idempotency-long: gen-manifests gen-code fmt vet setup-envtest
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(ENVTEST_BIN_DIR) -p path)" go test -count=1 -timeout 40m -tags=longidempotency -run TestIdempotency35MinReal ./internal/controller/...

.PHONY: test-leak-soak
test-leak-soak: ## REL-03 1000-reconcile leak harness (local-only, on demand).
	$(call container_target,_test-leak-soak)
_test-leak-soak: gen-manifests gen-code fmt vet setup-envtest
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(ENVTEST_BIN_DIR) -p path)" go test -count=1 -timeout 5m -tags=longidempotency -run TestLeakHarness_1000Reconciles ./internal/controller/...

.PHONY: qa-lint
# v1.62 predates default type aliases; drop GODEBUG=gotypesalias=1 when golangci-lint is bumped
qa-lint: ## golangci-lint full sweep.
	$(call container_target,_qa-lint)
_qa-lint: golangci-lint
	GODEBUG=gotypesalias=1 $(GOLANGCI_LINT) run --timeout=10m
	# test/e2e/mcp-echo is a nested module: the root ./... sweep does not see it.
	cd test/e2e/mcp-echo && $(GOLANGCI_LINT) run --timeout=10m ./...

.PHONY: qa-edition
qa-edition: ## Core build links no ee/ package; core UI imports ui/src/ee only via @ee.
	$(call container_target,_qa-edition)
_qa-edition:
	bash scripts/edition-check.sh

.PHONY: qa-lint-fix
qa-lint-fix: ## golangci-lint with --fix.
	$(call container_target,_qa-lint-fix)
_qa-lint-fix: golangci-lint
	GODEBUG=gotypesalias=1 $(GOLANGCI_LINT) run --fix

.PHONY: qa-lint-config
qa-lint-config: ## Verify golangci-lint config.
	$(call container_target,_qa-lint-config)
_qa-lint-config: golangci-lint
	$(GOLANGCI_LINT) config verify

.PHONY: qa-lint-changed
qa-lint-changed: ## Lint packages touched vs BASE_REF (default origin/main): committed, uncommitted and untracked *.go.
	$(call container_target,_qa-lint-changed)
_qa-lint-changed: golangci-lint
	@BASE=$${BASE_REF:-origin/main}; \
	if ! git rev-parse --verify "$$BASE" >/dev/null 2>&1; then \
		BASE=main; \
		git rev-parse --verify "$$BASE" >/dev/null 2>&1 || { \
			echo "ERROR: neither origin/main nor main exists; pass BASE_REF=<ref>" >&2; exit 1; }; \
	fi; \
	CHANGED=$$( { git diff --name-only --diff-filter=d "$$(git merge-base "$$BASE" HEAD)" -- '*.go'; \
		git ls-files --others --exclude-standard -- '*.go'; } \
		| xargs -r -n1 dirname | sort -u | sed 's|^|./|; s|$$|/...|'); \
	if [ -z "$$CHANGED" ]; then \
		echo "No Go changes vs $$BASE"; \
	else \
		echo "Linting (vs $$BASE): $$CHANGED"; \
		GODEBUG=gotypesalias=1 $(GOLANGCI_LINT) run $$CHANGED; \
	fi

##@ Security

FUZZ_TIME_SHORT ?= 60s
FUZZ_TIME_LONG  ?= 10m

.PHONY: qa-security
qa-security: ## govulncheck + fuzz-short (gosec runs inside qa-lint, the CI lint job).
	$(call container_target,_qa-security)
_qa-security:
	bash scripts/govulncheck-gate.sh
	$(MAKE) _qa-fuzz-short

.PHONY: qa-fuzz-short
qa-fuzz-short: ## Go fuzz targets, 60s budget each (CI cadence).
	$(call container_target,_qa-fuzz-short)
_qa-fuzz-short:
	@if [ -d ./internal/substitution ]; then go test -run='^$$' -fuzz=FuzzSubstitute -fuzztime=$(FUZZ_TIME_SHORT) ./internal/substitution/...; else echo "qa-fuzz-short: skip — ./internal/substitution absent"; fi
	@if [ -d ./internal/normalize    ]; then go test -run='^$$' -fuzz=FuzzNormalize  -fuzztime=$(FUZZ_TIME_SHORT) ./internal/normalize/...;    else echo "qa-fuzz-short: skip — ./internal/normalize absent";    fi

.PHONY: qa-fuzz-long
qa-fuzz-long: ## Go fuzz targets, 10-minute budget each (local-only, on demand).
	$(call container_target,_qa-fuzz-long)
_qa-fuzz-long:
	@if [ -d ./internal/substitution ]; then go test -run='^$$' -fuzz=FuzzSubstitute -fuzztime=$(FUZZ_TIME_LONG)  ./internal/substitution/...; else echo "qa-fuzz-long: skip — ./internal/substitution absent";  fi
	@if [ -d ./internal/normalize    ]; then go test -run='^$$' -fuzz=FuzzNormalize  -fuzztime=$(FUZZ_TIME_LONG)  ./internal/normalize/...;    else echo "qa-fuzz-long: skip — ./internal/normalize absent";     fi

##@ Release

.PHONY: release-bump
release-bump: ## Internal: bump version across all manifests. Used by release-cut.
	@test -n "$(VERSION)" || (echo "ERROR: VERSION=X.Y.Z required (no leading 'v')" >&2; exit 1)
	@echo "$(VERSION)" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.-]+)?$$' || \
		(echo "ERROR: VERSION must be semver without leading 'v' (e.g. 0.0.3 or 0.1.0-rc1)" >&2; exit 1)
	@echo "Bumping all manifests to v$(VERSION)..."
	@sed -i -E 's/^version: .*/version: $(VERSION)/' deploy/helm/ach/Chart.yaml
	@sed -i -E 's/^appVersion: .*/appVersion: v$(VERSION)/' deploy/helm/ach/Chart.yaml
	@sed -i -E 's|^([[:space:]]+)tag: v.*|\1tag: v$(VERSION)|' deploy/helm/ach/values.yaml
	@sed -i -E 's|^([[:space:]]+)newTag: v.*|\1newTag: v$(VERSION)|' config/manager/kustomization.yaml
	@echo "Manifests bumped to v$(VERSION)."

.PHONY: release-cut
release-cut: ## Cut a release: open the `chore(release): vX.Y.Z` PR, wait for every check and merge. Usage: make release-cut VERSION=X.Y.Z
	@test -n "$(VERSION)" || (echo "ERROR: VERSION=X.Y.Z required (no leading 'v')" >&2; exit 1)
	@echo "$(VERSION)" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.-]+)?$$' || \
		(echo "ERROR: VERSION must be semver without leading 'v' (e.g. 0.0.3 or 0.1.0-rc1)" >&2; exit 1)
	@branch=$$(git rev-parse --abbrev-ref HEAD); \
	test "$$branch" = "main" || (echo "ERROR: must be on main (current: $$branch)" >&2; exit 1)
	@git diff --quiet || (echo "ERROR: working tree dirty; commit or stash first" >&2; exit 1)
	@git diff --cached --quiet || (echo "ERROR: index has staged changes; commit or reset first" >&2; exit 1)
	@git fetch origin main --quiet
	@local=$$(git rev-parse HEAD); remote=$$(git rev-parse origin/main); \
	test "$$local" = "$$remote" || (echo "ERROR: local main differs from origin/main; rebase or pull first" >&2; exit 1)
	scripts/changelog.sh rotate $(VERSION) $$(date -u +%F)
	$(MAKE) release-bump VERSION=$(VERSION)
	git switch -c release/v$(VERSION)
	git add CHANGELOG.md deploy/helm/ach/Chart.yaml deploy/helm/ach/values.yaml config/manager/kustomization.yaml
	git commit -m "chore(release): v$(VERSION)"
	git push -u origin release/v$(VERSION)
	gh pr create --base main --title "chore(release): v$(VERSION)" --body "Release v$(VERSION). Merging fires release.yml."
	git switch main
	@pr=$$(gh pr view release/v$(VERSION) --json number -q .number); \
	sha=$$(git rev-parse release/v$(VERSION)); \
	for i in $$(seq 1 30); do \
		ci=$$(gh run list --commit $$sha --workflow ci.yml --json databaseId -q '.[0].databaseId'); \
		[ -n "$$ci" ] && break; sleep 10; \
	done; \
	[ -n "$$ci" ] || { echo "ERROR: no ci run started for $$sha within 5 min" >&2; exit 1; }; \
	echo "Waiting for every workflow run on $$sha (up to 60 min)..."; \
	for run in $$(gh run list --commit $$sha --json databaseId -q '.[].databaseId'); do \
		timeout 3600 gh run watch $$run --exit-status --interval 30 >/dev/null || \
			{ echo "ERROR: run $$run failed or timed out on PR #$$pr; nothing was merged" >&2; exit 1; }; \
	done; \
	gh pr merge $$pr --rebase --delete-branch; \
	echo "Merged; release.yml publishes v$(VERSION)."

##@ Build

.PHONY: build-all
build-all: ## Build both binaries (ach services + ach-cli).
	$(call container_target,_build-all)
_build-all: _build-server _build-cli

.PHONY: build-server
build-server: ## Build bin/ach (services: operator/platform-api/forwarder/content-service/migrate).
	$(call container_target,_build-server)
_build-server: gen-manifests gen-code fmt vet
	go build -trimpath -ldflags="-s -w -X github.com/ackstorm/ach/cmd/ach/cmd.Version=$(VERSION)" -o bin/ach ./cmd/ach

.PHONY: ui-build
ui-build: ## Build the React console into internal/platformapi/console/dist (embedded by build-server; build-image does it in the Dockerfile).
	$(call container_target,_ui-build)
_ui-build:
	npm --prefix ui ci
	npm --prefix ui run build

.PHONY: build-cli
build-cli: ## Build bin/ach-cli (user CLI; container glibc — NOT host-runnable, use build-cli-host for that).
	$(call container_target,_build-cli)
_build-cli:
	go build -trimpath -ldflags="-s -w -X github.com/ackstorm/ach/cmd/ach-cli/cmd.Version=$(VERSION)" -o bin/ach-cli ./cmd/ach-cli

.PHONY: build-cli-host
build-cli-host: ## Build bin/ach-cli-host (static, CGO off — runs on the host outside the devtools container).
	$(call container_target,_build-cli-host)
_build-cli-host:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X github.com/ackstorm/ach/cmd/ach-cli/cmd.Version=$(VERSION)" -o bin/ach-cli-host ./cmd/ach-cli

.PHONY: build-e2e
build-e2e: ## Build ach + ach-cli binaries with -tags=e2e (required for TestPhase7CLIEngine/sc2_commit_sequence_sigkill per 07-W5-04 WR-01)
	$(call container_target,_build-e2e)
_build-e2e: gen-manifests gen-code fmt vet
	go build \
	  -trimpath \
	  -tags=e2e \
	  -ldflags="-s -w -X github.com/ackstorm/ach/cmd/ach/cmd.Version=$(VERSION)" \
	  -o bin/ach \
	  ./cmd/ach
	go build \
	  -trimpath \
	  -tags=e2e \
	  -ldflags="-s -w -X github.com/ackstorm/ach/cmd/ach-cli/cmd.Version=$(VERSION)" \
	  -o bin/ach-cli \
	  ./cmd/ach-cli

# If you wish to build the manager image targeting other platforms you can use the --platform flag.
# (i.e. docker build --platform linux/arm64). However, you must enable docker buildKit for it.
# More info: https://docs.docker.com/develop/develop-images/build_enhancements/
.PHONY: build-image
build-image: ## Build the ach services container image. Usage: make build-image IMG=ach:e2e
	$(CONTAINER_TOOL) build -t ${IMG} .

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

# Directory envtest reads/writes its k8s control-plane assets (kube-apiserver,
# etcd, kubectl). Defaults to $(LOCALBIN) for the host-native fallback; the
# devtools container overrides it to the BAKED /opt/envtest (Dockerfile.devtools
# ENV) so CI/release/local runs resolve the pre-downloaded assets with ZERO
# fetch. Previously every envtest run re-downloaded into the empty fresh-checkout
# $(LOCALBIN), ignoring the baked assets entirely (#34 follow-up).
ENVTEST_BIN_DIR ?= $(LOCALBIN)

## Tool Binaries
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint
CRD_REF_DOCS ?= $(LOCALBIN)/crd-ref-docs

## Tool Versions
CONTROLLER_TOOLS_VERSION ?= v0.17.0
# ENVTEST_VERSION + ENVTEST_K8S_VERSION are derived from go.mod by shelling
# out to `go list`. The host has no `go` on PATH (see scripts/dev.sh), so
# we guard each call with `command -v go` and fall back to an empty value
# on the host. Targets that actually need these vars run via dev.sh, where
# go IS available — make then re-evaluates the Makefile inside the
# container and the derivation succeeds. This avoids the cosmetic
# `make: go: No such file or directory` noise on host-only targets such
# as `make cluster-up`, etc.
#
# (i.e. release-0.20)
ENVTEST_VERSION ?= $(shell command -v go >/dev/null 2>&1 && go list -m -f "{{ .Version }}" sigs.k8s.io/controller-runtime | awk -F'[v.]' '{printf "release-%d.%d", $$2, $$3}')
# (i.e. 1.31)
ENVTEST_K8S_VERSION ?= $(shell command -v go >/dev/null 2>&1 && go list -m -f "{{ .Version }}" k8s.io/api | awk -F'[v.]' '{printf "1.%d", $$3}')
GOLANGCI_LINT_VERSION ?= v1.62.2
CRD_REF_DOCS_VERSION ?= v0.2.0

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): $(LOCALBIN)
	$(call go-install-tool,$(CONTROLLER_GEN),sigs.k8s.io/controller-tools/cmd/controller-gen,$(CONTROLLER_TOOLS_VERSION))

.PHONY: setup-envtest
setup-envtest: envtest ## Download the binaries required for ENVTEST in the local bin directory.
	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
	@$(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(ENVTEST_BIN_DIR) -p path || { \
		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
		exit 1; \
	}

.PHONY: envtest
envtest: $(ENVTEST) ## Download setup-envtest locally if necessary.
$(ENVTEST): $(LOCALBIN)
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): $(LOCALBIN)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))

.PHONY: crd-ref-docs
crd-ref-docs: $(CRD_REF_DOCS) ## Download crd-ref-docs locally if necessary (renders docs/api-reference from CRD Go types).
$(CRD_REF_DOCS): $(LOCALBIN)
	$(call go-install-tool,$(CRD_REF_DOCS),github.com/elastic/crd-ref-docs,$(CRD_REF_DOCS_VERSION))

##@ Documentation
include docs/Makefile

# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
define go-install-tool
@[ -f "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f $(1) || true ;\
GOBIN=$(LOCALBIN) go install $${package} ;\
mv $(1) $(1)-$(3) ;\
} ;\
ln -sf $(1)-$(3) $(1)
endef

# --- helm / chart packaging ---

.PHONY: helm-sync
helm-sync: gen-manifests ## Sync the generated CRDs into the Helm chart (crd-sources/ — the chart's ONLY copied surface; everything else is hand-authored).
	# CRDs land in crd-sources/ (NOT the reserved crds/ dir name) so the
	# templates/crds.yaml loop can range over them and emit each one as a
	# Helm-managed template. helm-inject-crd-annotation.py adds
	# `helm.sh/resource-policy: keep` so `helm uninstall` preserves
	# CRDs and the user's CR data.
	cp -f config/crd/bases/ach.ackstorm.ai_*.yaml deploy/helm/ach/crd-sources/
	python3 scripts/helm-inject-crd-annotation.py deploy/helm/ach/crd-sources/*.yaml

.PHONY: helm-sync-check
helm-sync-check: helm-sync ## CI gate: fail if `make helm-sync` left uncommitted CRD drift in the chart, or config/crd/kustomization.yaml misses a CRD.
	# `git status --porcelain`, NOT `git diff`: diff sees neither untracked nor
	# newly-staged-only paths, so a NEWLY ADDED CRD sailed through the gate
	# while the released chart shipped without it.
	@for f in config/crd/bases/*.yaml; do \
	  grep -qxF -- "- bases/$$(basename $$f)" config/crd/kustomization.yaml || { \
	    echo "config/crd/kustomization.yaml does not list $$f: \`kubectl apply -k config/crd\` would skip that CRD."; exit 1; }; \
	done
	@sed -n 's/^- //p' config/crd/kustomization.yaml | while read -r f; do \
	  [ -f "config/crd/$$f" ] || { \
	    echo "config/crd/kustomization.yaml lists $$f, which does not exist: \`kubectl apply -k config/crd\` would fail."; exit 1; }; \
	done
	@drift="$$(git status --porcelain -- deploy/helm/ach/crd-sources/)"; \
	if [ -n "$$drift" ]; then \
	  echo "CHART DRIFT: deploy/helm/ach/crd-sources/ is out of sync with config/crd/bases. Run \`make helm-sync\` and commit."; \
	  echo "$$drift"; \
	  exit 1; \
	fi

.PHONY: helm-render-check
helm-render-check: ## Render-smoke the non-default Helm topologies (gateway off, ingress on, standalone content-service, dashboards on).
	$(call container_target,_helm-render-check)
_helm-render-check:
	bash scripts/helm-render-check.sh

.PHONY: qa-dashboards
qa-dashboards: ## Validate the Grafana dashboard JSON against the current metric names.
	$(call container_target,_qa-dashboards)
_qa-dashboards:
	bash examples/grafana/check-metric-names.sh

##@ E2E (cluster + mocks)

.PHONY: build-image-mock
build-image-mock: ## Build the ach-mock:e2e image (LiteLLM-shaped chat-completion mock).
	$(CONTAINER_TOOL) build -t ach-mock:e2e -f test/e2e/mock/Dockerfile .

.PHONY: build-image-mcp-echo
build-image-mcp-echo: ## Build the ach-mcp-echo:e2e image (JWT-verifying MCP backend, issue #35).
	$(CONTAINER_TOOL) build -t ach-mcp-echo:e2e -f test/e2e/mcp-echo/Dockerfile .

# --- inotify preflight (host-only) -----------------------------------------
# kind runs each Kubernetes node as a docker container; kubelet, containerd,
# and the API server each consume fs.inotify instances. The common distro
# default (max_user_instances=128) gets exhausted partway through hydration
# and the API server crashes with "connection refused" mid-bringup (e.g. while
# helm installs valkey, right after postgres). These are HOST kernel knobs
# (not namespaced), so they must be raised on the host BEFORE cluster-up
# routes into the devtools container — hence a plain prerequisite, not a
# container_target. Override the thresholds with INOTIFY_MIN_* if needed.
INOTIFY_MIN_INSTANCES ?= 512
INOTIFY_MIN_WATCHES   ?= 524288

.PHONY: ensure-inotify
ensure-inotify: ## Host-only: raise fs.inotify limits if below kind's needs (best-effort, non-fatal).
	@if [ "$(ACH_IN_DEVTOOLS)" = "1" ]; then exit 0; fi; \
	cur_i=$$(sysctl -n fs.inotify.max_user_instances 2>/dev/null || echo 0); \
	cur_w=$$(sysctl -n fs.inotify.max_user_watches 2>/dev/null || echo 0); \
	if [ "$$cur_i" -ge "$(INOTIFY_MIN_INSTANCES)" ] && [ "$$cur_w" -ge "$(INOTIFY_MIN_WATCHES)" ]; then \
	  echo "OK   inotify limits sufficient (instances=$$cur_i watches=$$cur_w)"; \
	else \
	  echo "INFO raising inotify limits for kind (instances=$$cur_i->$(INOTIFY_MIN_INSTANCES), watches=$$cur_w->$(INOTIFY_MIN_WATCHES))"; \
	  if sudo -n sysctl -w fs.inotify.max_user_instances=$(INOTIFY_MIN_INSTANCES) fs.inotify.max_user_watches=$(INOTIFY_MIN_WATCHES) >/dev/null 2>&1; then \
	    echo "OK   inotify limits raised (live only; add an /etc/sysctl.d drop-in to persist across reboots)"; \
	  else \
	    echo "WARN could not raise inotify limits (no passwordless sudo). kind may die mid-bringup with 'connection refused'."; \
	    echo "WARN raise them manually, then re-run:"; \
	    echo "       sudo sysctl -w fs.inotify.max_user_instances=$(INOTIFY_MIN_INSTANCES) fs.inotify.max_user_watches=$(INOTIFY_MIN_WATCHES)"; \
	  fi; \
	fi

.PHONY: cluster-up cluster-down cluster-reset cluster-sync cluster-status cluster-image-load
cluster-up: ensure-inotify disk-check ## Bring up canonical kind cluster + hydration (transactional).
	$(call container_target,_cluster-up)
_cluster-up:
	bash scripts/cluster.sh up
cluster-down: ## Tear down canonical kind cluster.
	$(call container_target,_cluster-down)
_cluster-down:
	bash scripts/cluster.sh down
cluster-reset: ensure-inotify ## Tear down then bring up a clean cluster.
	$(call container_target,_cluster-reset)
_cluster-reset:
	bash scripts/cluster.sh reset
cluster-sync: ## Reconcile infra/fixtures on a RUNNING cluster (does NOT recreate).
	$(call container_target,_cluster-sync)
_cluster-sync:
	bash scripts/cluster.sh sync
cluster-status: ## Print status of hydration fixtures.
	$(call container_target,_cluster-status)
_cluster-status:
	bash scripts/cluster.sh status
cluster-image-load: ## Build + kind-load the ach image. Usage: make cluster-image-load IMG=ach:e2e
	$(call container_target,_cluster-image-load)
_cluster-image-load:
	$(MAKE) build-image
	kind load docker-image $(IMG) --name $${KIND_CLUSTER:-ach-e2e}

##@ Waiters (use these; never write ad-hoc until/while loops)

WAIT_TIMEOUT ?= 300s

.PHONY: wait-cr-ready
wait-cr-ready: ## Wait for a CR Ready condition. Usage: make wait-cr-ready KIND=litellmconnection NAME=default NS=default
	@test -n "$(KIND)" -a -n "$(NAME)" -a -n "$(NS)" || { echo "ERROR: KIND= NAME= NS= all required" >&2; exit 1; }
	kubectl -n $(NS) wait --for=condition=Ready --timeout=$(WAIT_TIMEOUT) $(KIND)/$(NAME)

# wait_deploy <namespace> <deployment>: bounded rollout wait.
wait_deploy = kubectl -n $(1) rollout status deploy/$(2) --timeout=$(WAIT_TIMEOUT)

.PHONY: wait-operator
wait-operator: ## Wait operator Deployment Ready (bounded).
	$(call wait_deploy,ach-system,ach-operator)

.PHONY: wait-litellm
wait-litellm: ## Wait LiteLLM Deployment Ready (bounded).
	$(call wait_deploy,litellm-system,litellm)

.PHONY: wait-mocks
wait-mocks: ## Wait all mock Pods Ready (bounded).
	kubectl -n mocks wait --for=condition=Ready --timeout=$(WAIT_TIMEOUT) pod --all

.PHONY: wait-postgres
wait-postgres: ## Wait for postgres StatefulSet Ready
	kubectl -n ach-system rollout status statefulset/ach-postgres --timeout=$(WAIT_TIMEOUT)

.PHONY: wait-redis
wait-redis: ## Wait for redis (valkey) StatefulSet Ready
	kubectl -n ach-system rollout status statefulset/valkey-primary --timeout=$(WAIT_TIMEOUT)

.PHONY: wait-dex
wait-dex: ## Wait for dex pod Ready
	kubectl wait --for=condition=Ready pod -l app=dex -n ach-system --timeout=$(WAIT_TIMEOUT)

.PHONY: wait-platform-api
wait-platform-api: ## Wait for platform-api Deployment Available
	$(call wait_deploy,ach-system,ach-platform-api)

.PHONY: wait-forwarder
wait-forwarder: ## Wait for forwarder Deployment Available
	$(call wait_deploy,ach-system,ach-forwarder)

.PHONY: wait-gateway
wait-gateway: ## Wait for the ach-gateway Deployment Available.
	$(call wait_deploy,ach-system,ach-gateway)

# Context C (host kubectl), consistent with the sibling wait-* targets.
# Mirrors scripts/cluster.sh wait_ach but does NOT shell into cluster.sh,
# which refuses to run outside the devtools container — calling it here made
# `make wait-ach` fail with "run via 'make cluster-up'... not directly".
.PHONY: wait-ach
wait-ach: ## Wait for all ach Deployments (operator+platform-api+forwarder+gateway+local-gateway shim) Ready.
	@rc=0; \
	for d in ach-operator ach-platform-api ach-forwarder ach-gateway ach-local-gateway; do \
	  kubectl -n ach-system rollout status deploy/"$$d" --timeout=$(WAIT_TIMEOUT) || rc=$$?; \
	done; \
	if [ "$$rc" -ne 0 ]; then \
	  echo "one or more ach Deployments failed to become Ready — dumping pods:" >&2; \
	  kubectl -n ach-system get pods >&2 || true; \
	  exit "$$rc"; \
	fi

.PHONY: wait-content-service
wait-content-service: ## Wait for content-service container (co-located in operator Pod) Ready (bounded).
	# Co-located: content-service is the second container in the ach-operator Pod
	# (no Deployment of its own); the Pod readinessProbe covers CS :8082/healthz.
	$(call wait_deploy,ach-system,ach-operator)

.PHONY: wait-mcp-echo
wait-mcp-echo: ## Wait for ach-mcp-echo Deployment Available (bounded) (issue #35)
	$(call wait_deploy,ach-system,ach-mcp-echo)

.PHONY: wait-container
wait-container: ## Wait for named container exit + PASS/FAIL marker. Usage: make wait-container NAME=<container> [TIMEOUT=600]
	@test -n "$(NAME)" || { echo "ERROR: NAME= required" >&2; exit 1; }
	@cid=$$(docker ps -q -f name=$(NAME)); \
	test -n "$$cid" || { echo "ERROR: no running container named '$(NAME)'" >&2; exit 1; }; \
	timeout $${TIMEOUT:-600} docker logs -f $$cid 2>&1 \
		| grep -m1 -E "PASS|FAIL|ok\s+github|--- FAIL" \
		|| { echo "FAIL: marker not seen within $${TIMEOUT:-600}s (container may have exited early)" >&2; exit 1; }

.PHONY: logs-operator logs-platform-api logs-forwarder logs-litellm
logs-operator:     ## Tail operator logs.
	kubectl -n ach-system logs -f --timestamps deploy/ach-operator
logs-platform-api: ## Tail platform-api logs.
	kubectl -n ach-system logs -f --timestamps deploy/ach-platform-api
logs-forwarder:    ## Tail forwarder logs.
	kubectl -n ach-system logs -f --timestamps deploy/ach-forwarder
logs-litellm:      ## Tail LiteLLM logs.
	kubectl -n litellm-system logs -f --timestamps deploy/litellm

# --- E2E harness wiring ----------------------------------------------------
# Everything reaches the synced cluster through the gateway (localhost:8080;
# kind extraPortMapping + devtools --network=host). Data-plane URLs ARE the
# gateway base (it routes /v1 /v2 /content /platform /mcp /a2a /.well-known /dex);
# metrics get distinct /metrics/<svc> routes (a bare /metrics can't
# disambiguate four services behind one base). Phases run BY DEFAULT against
# the synced cluster — opt OUT of a phase with ACH_SKIP_PHASE<n>=1 for focused
# dev (e.g. `make e2e-focus ACH_SKIP_PHASE4=1`). A missing prerequisite under a
# non-opted-out phase is a hard FAILURE, not a silent skip — a half-up cluster
# turns red instead of green. Phases 6 & 7 are CLI suites that additionally
# need a human-minted pk_ (ACH_E2E_PHASE6_PK / ACH_E2E_PHASE7_PK), inherited
# from the caller's environment.
ACH_BASE_URL   ?= http://ach.e2e.local:8080

# Shared env block prefixed onto EVERY e2e go-test invocation (run + focus)
# so URL-gated tests actually exercise the synced cluster. Make variables are
# not exported to recipe shells unless referenced inline, so both _e2e-run and
# _e2e-focus expand this explicitly. The ACH_SKIP_PHASE<n> passthroughs default
# to empty (= run); set one to 1 on the command line to opt that phase out.
E2E_RUN_ENV = \
	ACH_BASE_URL=$(ACH_BASE_URL) \
	ACH_FORWARDER_URL=$(ACH_BASE_URL) \
	ACH_CONTENT_SERVICE_URL=$(ACH_BASE_URL) \
	ACH_PLATFORM_API_URL=$(ACH_BASE_URL) \
	ACH_FORWARDER_METRICS_URL=$(ACH_BASE_URL)/metrics/forwarder \
	ACH_CONTENT_METRICS_URL=$(ACH_BASE_URL)/metrics/content \
	ACH_PLATFORM_METRICS_URL=$(ACH_BASE_URL)/metrics/platform \
	ACH_OPERATOR_METRICS_URL=$(ACH_BASE_URL)/metrics/operator \
	ACH_SKIP_PHASE4=$(ACH_SKIP_PHASE4) ACH_SKIP_PHASE5=$(ACH_SKIP_PHASE5) \
	ACH_SKIP_PHASE6=$(ACH_SKIP_PHASE6) ACH_SKIP_PHASE7=$(ACH_SKIP_PHASE7)

.PHONY: e2e-run e2e-focus e2e-full
e2e-run: disk-check ## Build e2e binaries, then run e2e suite against an already-up cluster.
	$(call container_target,_e2e-run)
_e2e-run: _build-e2e
	# E2E_SKIP_SETUP=1 hands cluster lifecycle to scripts/cluster.sh; without
	# it, test/e2e/e2e_suite_test.go's TestMain calls setupCluster() which
	# tries `kind load docker-image ach-operator:latest` — a per-binary
	# image name from ach-old that does not exist under the single-binary
	# `ach` layout. cluster-up handles the actual image load. The synced
	# cluster is reached entirely through the gateway — zero port-forwards.
	#
	# All three go-test groups run unconditionally (set +e captures each exit
	# instead of -ec aborting after the first), then a single ">>> E2E RESULT:"
	# marker is printed as the LAST line and the real failure is propagated as
	# a non-zero exit. The marker survives lossy capture (`| tail`, truncation)
	# so a piped run can never silently read as green — grep for the marker, not
	# the (pipe-masked) exit code.
	@set +e; \
	E2E_SKIP_SETUP=1 $(E2E_RUN_ENV) \
		go test -tags=e2e -v -count=1 -timeout 45m ./test/e2e; suite=$$?; \
	E2E_SKIP_SETUP=1 $(E2E_RUN_ENV) \
		go test -tags=e2e -v -count=1 ./test/e2e/mock; backends=$$?; \
	(cd test/e2e/mcp-echo && $(E2E_RUN_ENV) go test -tags=e2e -v -count=1 ./...); mcpecho=$$?; \
	if [ $$suite -eq 0 ] && [ $$backends -eq 0 ] && [ $$mcpecho -eq 0 ]; then \
		echo ">>> E2E RESULT: PASS"; exit 0; \
	else \
		echo ">>> E2E RESULT: FAIL (suite=$$suite backends=$$backends mcp-echo=$$mcpecho)" >&2; exit 1; \
	fi

e2e-focus: ## Focused subtest. RUN='TestPhase4Promotion/SC11a' (go test -run pattern).
	$(call container_target,_e2e-focus)
_e2e-focus:
	@test -n "$(RUN)" || { echo "ERROR: pass RUN=<go-test -run pattern>" >&2; exit 1; }
	# Same gateway-URL + skip-passthrough env as _e2e-run so focused runs
	# execute against the synced cluster (opt out per phase via ACH_SKIP_PHASE<n>=1).
	E2E_SKIP_SETUP=1 $(E2E_RUN_ENV) \
	    go test -tags=e2e -v -count=1 -timeout 15m \
	    -run "$(RUN)" ./test/e2e/...

e2e-full: ## cluster-up → e2e-run (cluster KEPT up; run `make cluster-down` to reclaim).
	# No trap/teardown: the cluster is intentionally left running after the
	# suite (pass OR fail) so a red run can be diagnosed live. Reclaim with
	# `make cluster-down`. For a clean-room run: `make cluster-down && make
	# e2e-full`. NOTE: NO workflow calls this target, or runs e2e at all —
	# ci.yml dropped e2e (#110) and nightly.yml (which did run cluster-up /
	# e2e-run / cluster-down as separate steps) was deleted 2026-07-17. This
	# target is the only e2e path there is; nothing runs it but a human.
	$(MAKE) cluster-up
	$(MAKE) e2e-run

# ach lite end to end: examples/lite in Docker Compose with this tree's image
# (tagged ghcr.io/ackstorm/ach:e2e-lite, never pushed), a canned model reply
# and a copy of resources/ under .gocache/e2e-lite that the test edits. The
# stack stays up, pass or fail; e2e-lite-down removes it. Ports 8080 and 5556.
E2E_LITE_COMPOSE = ACH_VERSION=e2e-lite E2E_LITE_DIR=$(CURDIR)/test/e2e/lite \
	E2E_LITE_RESOURCES=$(CURDIR)/.gocache/e2e-lite/resources \
	docker compose -p ach-lite-e2e -f examples/lite/compose.yaml -f test/e2e/lite/compose.e2e.yaml

.PHONY: e2e-lite e2e-lite-down
e2e-lite: e2e-lite-down ## ach lite end to end against examples/lite (stack KEPT up; `make e2e-lite-down` removes it).
	$(MAKE) build-image IMG=ghcr.io/ackstorm/ach:e2e-lite
	mkdir -p .gocache/e2e-lite && cp -r examples/lite/resources .gocache/e2e-lite/resources
	$(E2E_LITE_COMPOSE) up -d --wait
	$(call container_target,_e2e-lite)
_e2e-lite:
	go test -tags=e2e_lite -v -count=1 -timeout 15m ./test/e2e/lite

e2e-lite-down: ## Remove the e2e-lite stack, its volumes and its resources copy.
	$(E2E_LITE_COMPOSE) down -v --remove-orphans
	rm -rf .gocache/e2e-lite
