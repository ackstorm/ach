# Repository layout (post-graft)

> Relocated from `CLAUDE.md` to keep the hub lean. Authoritative for the
> on-disk tree and the **synced-fixtures vs examples** distinction. Update
> this file in the SAME commit when the layout or fixture set changes
> (Documentation-hygiene rule).

```
ach/
├── .github/                 ← alitellm-graft; reconciled for ach
│   ├── workflows/           CI / release / docs / govulncheck / labeler
│   ├── CODEOWNERS, dependabot.yml, labeler.yml, ISSUE_TEMPLATE/, PR template
├── .goreleaser.yml          ← stable release config (single-binary)
├── .goreleaser.prerelease.yml   ← prerelease (alpha/beta/rc tags)
├── Dockerfile               ← runtime image (golang builder → alpine + git)
├── Dockerfile.devtools      ← devtools container (scripts/dev.sh)
├── Dockerfile.goreleaser    ← release image, consumed by goreleaser
├── api/                     ← CRD Go types (ach.ackstorm.ai/v1alpha1)
├── cmd/ach/main.go          ← service-mode entrypoint (exit.DispatchAndRender)
├── cmd/ach/cmd/              ← cobra root + service-mode subcommands
│   ├── root.go               (Version, services root cmd)
│   ├── operator.go, platform_api.go, forwarder.go,
│   ├── content_service.go, gateway.go, migrate.go
├── cmd/ach-cli/main.go      ← user-CLI entrypoint (shares exit.DispatchAndRender)
├── cmd/ach-cli/cmd/          ← cobra root + user-facing subcommands
│   ├── root.go               (Version, cli root cmd)
│   ├── login.go, logout.go, whoami.go, config.go,
│   ├── env.go, env_keys.go, hydrate.go, admin.go
├── internal/                ← controllers + service implementations
│   ├── controller/           controller-runtime reconcilers
│   ├── platformapi/, forwarder/, contentservice/   service-mode code
│   ├── gateway/             route table + reverse proxy for `ach gateway` mode
│   └── platformapi/console/dist/   Vite output of ui/ (go:embed; only .gitkeep tracked)
├── ee/                      ← Enterprise Go code (ACKstorm Enterprise License): classifier/, cmd/,
│                              observability/evidence/, platformapi/obsapi/, register/.
│                              Always linked, by cmd/ach/ee.go alone; core never imports it
├── internal/edition/        ← the seam: registration hooks, core stubs, CheckEnv
├── ui/                      ← React console (Vite + vitest); imported as-is from
│                              alitellm-auth src/ui — `make ui-build` / `make test-ui`;
│                              src/ee = Enterprise pages (own LICENSE), reached from core
│                              code only through the `@ee` alias
├── config/                  ← kubebuilder kustomize overlays
├── deploy/helm/ach/         ← Helm chart shipped on release (per-mode toggles)
│   │                          (templates/gateway-deployment.yaml = ach-gateway
│   │                           Deployment+Service; the prod edge router)
│   ├── crd-sources/          COPIED from config/crd/bases — see "Mirrored into
│   │                                                          the chart" below
│   ├── dashboards/           the Grafana dashboard JSON LIVES here (not a copy;
│   │                          docs + validator in examples/grafana/)
│                            (Helm is the only supported install)
├── docs/                    ← mkdocs site (api-reference auto-gen)
├── examples/                ← CURATED user-facing samples + golden hydrate.json
│   │                          (independent of the synced fixtures below; NOT
│   │                          auto-applied — copy/adapt by hand)
│   │                          (the legacy ToolHive 12-15 samples were deleted
│   │                           2026-07-17 — orphaned by the 2026-07-15
│   │                           architecture audit that removed all ToolHive
│   │                           scaffolding; see issue #59)
│   ├── prometheus-servicemonitor.yaml  example metrics scrape config
│   ├── test-mcp-jwt.sh        manual /mcp JWT trust-path helper
│   └── hydrate.json           Golden /platform/hydrate output (CLI e2e diffs vs this)
├── hack/boilerplate.go.txt  ← SPDX one-liner, prepended to generated files
├── .claude-plugin/marketplace.json  ← plugin marketplace `ach` (Claude Code; source of truth)
├── .agents/plugins/marketplace.json ← the same marketplace for Codex (hand-kept in step)
├── plugins/                 ← user-facing agent plugins (ach-cli, ach-gitops, ach-install);
│                              each: .claude-plugin/plugin.json + plugin.json (Codex) +
│                              skills/<name>/SKILL.md + references/
├── references/              ← agent-facing internal docs (NOT on public site)
│   ├── upstream-sync.md      ← what was grafted from alitellm and adapted
│   └── security/govulncheck-acknowledged.md
├── scripts/                 ← dev.sh, cluster.sh, ...
├── test/                    ← e2e + utils
│   ├── e2e/mcp-echo/        JWT-validating MCP fixture — its OWN Go module
│   │                        (go.mod; mcp-go stays out of the prod graph)
│   └── e2e/cluster/         numbered cluster bring-up stages (cluster.sh):
│       ├── 00-namespaces 01-base 02-ach(+secrets/, identity.values.yaml, secrets-identity/) 03-test-backends
│       │     (03's ach-local-gateway.yaml nginx is now a DEV SHIM —
│       │      adds /dex + /metrics/<svc>, falls through to the prod
│       │      ach-gateway pod; it is NOT the primary router anymore)
│       ├── 04-objects/      SYNCED FIXTURES — all non-Environment ACH CRs
│       │                    (incl. the phase5 CS-exercise valid/invalid
│       │                    matrix: {plugin,prompt,instruction,artifact}-{valid,invalid})
│       └── 05-environment/  SYNCED FIXTURES — demo + demo-unresolved + env-valid
│                            + env-team-denied (SC2 unauthorized_team negative)
│                            + guardrail-unresolved (P0-A provisioning barrier)
│                            + env-groups (runtime group tags only)
├── ROADMAP.md, CHANGELOG.md, SECURITY.md, MAINTAINERS.md, CONTRIBUTING.md
└── PROJECT, README.md, LICENSE, NOTICE
```

## Mirrored into the chart (never hand-edit the copy)

`deploy/helm/ach/crd-sources/` is COPIED from `config/crd/bases/` by
`make helm-sync` because Helm cannot
`.Files.Glob` outside the chart directory. Never edit it in place — the next
sync reverts the edit. `templates/crds.yaml` ranges over it.

`config/crd/kustomization.yaml` is the published way to install the CRDs
without the chart (`kubectl apply -k "https://github.com/ackstorm/ach/config/crd?ref=v<X.Y.Z>"`,
required with Helm `scope=namespace`). It is hand-edited: a new kind adds its
`bases/` file there, and `make helm-sync-check` fails when one is missing.

`config/crd/crd.go` embeds `bases/*.yaml` into the `ach` binary: `ach lite`
admits the resources it reads from a folder against them
(`internal/operator/crdschema`). The image build copies `config/crd/` for it.
`examples/lite/` is the Docker Compose quick start for `ach lite`.

`make helm-sync-check` re-syncs and hard-fails on any resulting change — added,
deleted, or modified (it reads `git status --porcelain`, not `git diff`, so a
NEW file is caught too). It is a CI step.

**The Grafana dashboards are NOT mirrored.** `deploy/helm/ach/dashboards/*.json`
is where they live and where you edit them; there is no second copy.
`examples/grafana/` holds their docs (`README.md`) and
the validator `check-metric-names.sh`, wired as `make qa-dashboards`.

## Synced fixtures vs examples (independent collections)

`test/e2e/cluster/{04-objects,05-environment}/` holds the **synced test
fixtures** — the complete demo-ready ACH object set `scripts/cluster.sh`
applies as bring-up stages, gated healthy by `06-verify` (the `verify_all`
step). The e2e suite **asserts** against this synced state; tests do NOT apply
their own copies of these objects. The set includes a **valid/invalid matrix**
for the content-service exercise (`plugin-valid`/`plugin-invalid`,
`prompt-valid`/`prompt-invalid`, `instruction-valid`/`instruction-invalid` (plus `instruction-oversize`, `Synced=False` `UpstreamInvalid`), `artifact-valid`/`artifact-invalid`,
`env-valid`): `verify_all` gates the valid half to its healthy condition
(`SourceReachable`/`Available`) and the invalid half to its **expected failure
state** (`SourceReachable=False`, nonexistent upstream), so "everything is in
its known state" before tests run. `env-team-denied` is a third Environment
fixture for the SC2 `unauthorized_team` case: same context as `env-valid` but
`authorizedTeams` names a sentinel team absent from LiteLLM + the e2e user, so
it is `Available=False` BY DESIGN and `verify_all` gates it on
`ExecutionResourcesResolved=True` (the condition set in the same reconcile that
writes the projection row the content-service reads). `guardrail-unresolved` is
a fourth Environment fixture exercising the P0-A provisioning barrier: it
declares a guardrail name that does not exist on the (unlicensed) e2e LiteLLM,
so it is `Available=False` BY DESIGN and `verify_all` gates it on the
**failure** state (`ExecutionResourcesResolved=False`), mirroring the
`instruction-invalid` idiom — the unresolved name makes `reconcileAccessGroup` bail
before the (premium-gated) shell-team guardrail write ever runs. Tests only create/delete throwaways for
mutation-specific checks (e.g. the SC4 staleness patch, the §11f drains).
A synced fixture whose source is a repository ACH does not own sets
`spec.<git>.commit` (or a release tag as `ref`): the suite compares
`status.upstreamRev` across a force-refresh, and an upstream commit landing
mid-run fails it. Bump a pin deliberately, in its own change.
`examples/` holds **curated, user-facing
samples** (the ServiceMonitor, the alert rules, the ach-cli initContainer, the
manual JWT helper) plus the golden `hydrate.json`. The two are independent —
moving or editing one does not touch the other.
