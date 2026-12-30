# Release pipeline + docs site

> Relocated from `CLAUDE.md` to keep the hub lean. Authoritative narrative
> for the goreleaser/`release.yml` flow and the mkdocs site. Update in the
> SAME commit when `release.yml`, the goreleaser configs, the bump flow, or
> the docs deploy change (Documentation-hygiene rule).
>
> See also: `.goreleaser.yml` + `.github/workflows/release.yml` (authoritative
> source), and `references/makefile.md` for `release-cut` / `release-bump`.

## Release pipeline

Release artifacts are produced by **goreleaser** orchestrated by
`.github/workflows/release.yml`. A release is a PR: `make release-cut` opens
`chore(release): vX.Y.Z` with the rotated CHANGELOG and manifest bumps in one
commit, and sets auto-merge, so **running it publishes the release**. The merge
pushes that commit to `main`, which fires the pipeline. The workflow builds the
console, **tags exactly that commit**, then runs goreleaser to build and sign
artifacts. It runs no tests: branch protection, admins included, means the
commit already passed `ci-ok`. Because the tag precedes the build, a failure in
goreleaser or the chart push **does leave an orphan tag on origin** — see
"Orphan-tag posture" below.

## Versioning

ACH follows [Semantic Versioning](https://semver.org). The version covers
everything a user or operator touches: `ach-cli` commands, flags and output
formats, the HTTP API, Helm values, CRD fields and their defaults.

| Change | Bump |
|--------|------|
| Removes or renames any of the above, changes a default, or makes a working setup fail | major |
| Adds something, backward compatible | minor |
| Fixes behaviour to match what is documented | patch |

The CRDs are `v1alpha1`, but a breaking CRD change still bumps the major
version. A breaking change is listed under `### Breaking` in `CHANGELOG.md`,
first in its release section, with the step an operator takes.

`make release-cut` merges the release PR only after every check passes; a
failed check leaves the PR open and nothing is published. `e2e.yml` runs on the
`release/v*` branch (~22 min) and is the only E2E a change is sure to get, so merge
nothing else into `main` meanwhile: the release branch would fall behind and need
an update and another run. When it fails, fix it in a PR of its own, close the
release PR, delete its branch and cut again.

Cutting a release (stable example, `v0.1.0`):

Before cutting, check whether the range since the last tag changes anything the
agent guidance tells users' agents to do: the `<provider>-ach` bootstrap
(`internal/platformapi/opencode/skill/SKILL.md` — install, login, `environment list`,
named and default hydrate, the OpenCode sign-in flow) and the `plugins/` marketplace
(`ach-cli` commands/flags, CRD fields for `ach-gitops`, chart values for
`ach-install`). If it does, fix it in the release, not after, and bump the
plugin's `version` (both manifests):

```bash
git diff "$(git describe --tags --abbrev=0)"..HEAD --stat -- cmd/ach-cli internal/cli internal/platformapi/opencode api deploy/helm/ach/values.yaml plugins
```

Then check that `[Unreleased]` covers the range: each commit below is either
in it or deliberately left out (tests, CI, agent-only docs). The release notes
are that section, so a missing entry is missing from the release page.

```bash
git log --oneline "$(git describe --tags --abbrev=0)"..HEAD
```

```bash
# `[Unreleased]` must not be empty: `scripts/changelog.sh rotate` refuses it.
# Preconditions: on main, clean tree, in sync with origin/main.
make release-cut VERSION=0.1.0
```

The PR only touches `CHANGELOG.md` and version lines, so `ci-ok` passes without
running tests (`scripts/ci-changes.sh`); E2E runs in full. The GitHub release notes are that
version's CHANGELOG section (`scripts/changelog.sh extract`), so upgrade and
rollback warnings written there reach the release page. Do not set
`changelog.disable` in the goreleaser configs: a disabled changelog pipe never
loads `--release-notes`.

After the release is confirmed OK (`Latest` in `gh release list`, the
`Release` run green), run the post-release cleanup in CLAUDE.md "After every
release — clean up".

Per-release flow (after the `chore(release): v0.1.0` PR merges):

1. **parse** job (job-level `if` skips non-release pushes): pulls
   `X.Y.Z` from the head commit message via regex.
2. **build-and-release** job, checked out at `github.sha` so a merge landing
   during the run does not ship:
   - Configures the github-actions[bot] identity.
   - Checks that `Chart.yaml` carries the version, then extracts the release
     notes from the CHANGELOG.
   - Picks the goreleaser config:
     - `vX.Y.Z`                  → `.goreleaser.yml`            (stable)
     - `vX.Y.Z-{alpha,beta,rc}*` → `.goreleaser.prerelease.yml`
   - Persists the **native** runner Go caches (`~/.cache/go-build` +
     `~/go/pkg/mod`) via `actions/cache` with a `restore-keys` prefix
     fallback — setup-go's built-in cache is disabled (`cache: false`)
     because its single-`go.sum`-key scheme cold-misses on any dep
     change. The per-GOOS/GOARCH cross-compile rebuilds the full
     k8s.io + controller-runtime tree; the prefix fallback keeps that
     heavy tree warm across releases even when `go.sum` shifts. This is
     what feeds goreleaser, which builds on the runner, outside the
     devtools container `make` targets use.
   - cosign + cyclonedx-gomod installed on PATH (HRD-09).
   - `actions/setup-node` (22, npm cache on `ui/package-lock.json`) +
     `npm --prefix ui ci && npm --prefix ui run build` — the
     console is `go:embed`ded from `internal/platformapi/console/dist`, and goreleaser
     builds the binaries on this runner, so **dist/ must be populated
     before goreleaser runs** (`Dockerfile.goreleaser` only copies the
     finished binaries). The source archive ships `ui/` sources by explicit
     path (never `ui/node_modules`).
   - `scripts/third-party-notices.sh > THIRD_PARTY_NOTICES`: the licence and
     notice files of every Go module and npm package in the binaries. It fails
     on a dependency without a licence, and runs before the tag so a failure burns no
     version. Gitignored. The archives ship it with `LICENSE`, `NOTICE` and, for
     `ach`, `ee/LICENSE`; the images hold the same files in `/licenses`.
   - Asserts a **clean working tree** (`git status --porcelain`) before
     tagging. goreleaser refuses to run dirty, and it runs after the tag is
     already public — so a build step that dirties the tree would burn the
     version number. v0.9.11 died exactly this way (`vite build`'s
     emptyOutDir deleted the tracked `dist/.gitkeep`); the assert now fails
     while the tag is still private.
   - Force-creates and pushes the annotated tag `v<X.Y.Z>` at HEAD, BEFORE
     goreleaser, which then runs against a real tag. `-f` is deliberate: it
     re-points a stale tag left by a previous failed attempt whose HEAD has
     since moved. Guard: the step refuses to move a tag whose GitHub release
     already exists.
     - cross-builds amd64 + arm64 (CGO_ENABLED=0, alpine runtime with
       git + ca-certificates baked).
     - builds multi-arch manifest list at
       `ghcr.io/ackstorm/ach:vX.Y.Z` (+ `:latest` on
       stable).
     - the Enterprise code is part of that same image; there is no second
       image. It runs only with Helm `enterprise.enabled` (`ACH_ENTERPRISE`).
     - builds the **ach-cli** image (G4) — multi-arch manifest list at
       `ghcr.io/ackstorm/ach-cli:vX.Y.Z` (+ `:latest` on stable) from
       `Dockerfile.ach-cli` (distroless static, server-free: no git, no
       migrations). Consumed by the `examples/ach-cli-initcontainer.yaml`
       headless-agent bootstrap.
     - `sboms:` block publishes one CycloneDX SBOM per binary via
       cyclonedx-gomod, which runs in `dist/`. `artifacts: source` matches
       nothing here: the source archive is a `meta` archive, not goreleaser's
       `source` artifact.
     - `signs:` block signs the checksums file with cosign keyless OIDC and
       publishes the signature (`checksums.txt.sig`) with its certificate
       (`checksums.txt.pem`), which `cosign verify-blob` needs.
     - `docker_signs:` block signs all image artifacts (per-arch +
       manifest list) with cosign keyless OIDC, by digest
       (`${artifact}@${digest}`), never by the mutable tag.
   - Pushes the chart to
     `oci://ghcr.io/ackstorm/charts/ach:<X.Y.Z>`.
Orphan-tag posture: **the tag is pushed BEFORE goreleaser runs**, so a
failure in goreleaser or the chart push leaves `refs/tags/vX.Y.Z` on origin
with no GitHub release, no image, and no chart behind it. This is not
theoretical — v0.6.13 and v0.9.11 both hit it. Recovery is one of:

- `gh run rerun --failed` — HEAD is unchanged, the tag already points at the
  right commit, and the run resumes.
- **abandoning that version** (what v0.9.11 did, moving on to v0.9.12) — then
  DELETE the orphan tag by hand: `git push origin :refs/tags/vX.Y.Z`. Left in
  place, the Go module proxy will still serve `@vX.Y.Z` and `helm pull
  --version X.Y.Z` 404s.

There is no snapshot config: `release.yml` selects `.goreleaser.yml`
(stable) or `.goreleaser.prerelease.yml` (`-alpha|beta|rc`).
`.goreleaser.snapshot.yml` was deleted 2026-09-21 — nothing invoked it.

`docker_signs:` and `signs:` blocks require:
- `id-token: write` in the workflow (already set).
- cosign on PATH (release.yml installs via `sigstore/cosign-installer`).

## Documentation site (mkdocs)

The public docs site at `docs/` is mkdocs-material based.

```bash
make gen-crd-ref-docs                    # regenerate docs/api-reference/ from CRDs
make gen-cli-ref-docs                    # regenerate docs/reference/cli.md from the ach-cli commands
make docs-build                          # build site/ via docker (host)
make docs-serve                          # local preview at :8000
```

`docs/.crd-ref-docs.yaml` is the config for the `crd-ref-docs` tool
(installed via `make crd-ref-docs`); it targets the ACH API groups
(`ach.ackstorm.ai/v1alpha1`).

`docs/reference/cli.md` holds the `--help` text of every `ach-cli` command.
`TestCLIReference` (`cmd/ach-cli/cmd/cliref_test.go`) renders it, so
`make test-unit` fails when the page does not match the commands.

The site publishes to `https://ackstorm.github.io/ach/`: one version, built
from `main`.

Pages live in one folder per tab, grouped by reader: `docs/overview/`,
`docs/platform/` (admins who install and run ACH), `docs/using/` (developers),
`docs/integrate/` (backend and agent builders) and `docs/reference/` (lookup
pages; the CRD page stays in `docs/api-reference/`). Each page is one kind:
tutorial, how-to, reference or explanation.

`.github/workflows/docs.yml` deploys to the `gh-pages` branch with
`mkdocs gh-deploy --strict` on pushes to `main`. PRs build with `--strict`
and do not deploy: a broken link, or a page missing from the nav, fails the
build. Never add `-q` to a strict build: quiet mode drops the warnings strict
mode counts, so it passes.

GitHub Pages must be enabled on the repo with `gh-pages` / root as its source
(`gh api repos/ackstorm/ach/pages`). With Pages disabled the workflow stays
green and the site answers 404.
