# operator contract

`ach operator`: reconciles the ACH CRDs and is the sole writer of LiteLLM access groups, shell-team attachments and tag budgets. Read before changing `internal/controller/`.

## Source folder mode (`ach lite`)

With `ACH_SOURCE_DIR` set (`ach lite` sets it) `runOperator` skips the manager and runs `runOperatorFromDir` (`cmd/ach/cmd/operator_sourcedir.go`): the SAME reconcilers and runnables (`newOperatorReconcilers` / `newOperatorRunnables`, shared with the manager path) against controller-runtime's in-memory client, driven by `sourcedir.Loop`. Contract:
- **Admission**: every ACH document is pruned, defaulted and validated (OpenAPI + CEL) against the embedded CRDs (`config/crd` → `crdschema`); a folder with one invalid document is not applied and the last good one stays (startup refuses). The in-memory client applies the CRD defaults again on EVERY read — it round-trips through JSON, where omitempty drops a defaulted `[]` the projection's NOT NULL columns need.
- **Generation**: the loop sets 1 on create and bumps it on every spec change (the in-memory client never does); `shouldSkipFetch` gates on it.
- **Scheduling**: a folder change marks everything due; `RequeueAfter` and failures (2^n s, ≤ 5 min) schedule one object; the shared resync/refresh channels (one channel for every kind) name objects; a reconcile that changed its object's spec or metadata (finalizer add/drain) runs again at once, a status-only write does not. Kinds run in `newOperatorReconcilers` order, sequentially.
- **Reading**: the folder path resolves symlinks once (git-sync); server-set metadata and `status` are stripped; `metadata.name` must be a DNS-1123 subdomain. An object the folder does not own yet but the client already holds (ach lite's own `litellm-master-key` Secret) is refused; one re-added while its finalizer drains is skipped until a later read. A failed sync still schedules what it wrote.
- **LiteLLMConnection/default** comes from `ACH_LITELLM_BASE_URL` + `ACH_LITELLM_MASTER_KEY` (an in-memory Secret); a folder `LiteLLMConnection` is skipped. **KeyGrants are skipped** (they exchange ServiceAccount tokens). **State file**: with `ACH_STATE_DIR` set (`ach lite` sets it, default `/var/lib/ach`) every pass that reconciled something writes the folder's ACH objects whole (metadata incl. finalizers, generation, spec, status) plus each one's folder hash to `$ACH_STATE_DIR/sourcedir-state.json` (write + rename; Secrets never, they would put values on disk). On start they are re-created as saved, owned with their saved hash, BEFORE the first sync, so that sync bumps what changed and deletes what went while down through the finalizers — the role etcd plays on Kubernetes. Missing file = first start; unreadable = a full fetch, never a refusal.

## Budgets and the orphan-key reaper

Reconciles ACH CRDs; `Environment.spec.budget` → the `environment:<name>` tag budget (`budgetDuration` defaults to `30d` in the CRD, `none` = never resets; `litellm.UpsertTagBudget` owns the period rule for every budget ACH writes: a write without a period keeps the stored one, `30d` on a new budget; condition `BudgetSynced`; absent budget publishes no condition, and the §6.5 drain reaps the tag + its budget object unconditionally); hourly LiteLLM orphan-key reaper scoped to keys stamped `metadata.ach_issuer == ACH_BASE_URL` (required) — never another release's or foreign keys; managed set = every non-revoked row across `personal_keys`+`environment_keys` — suspended/expired/invalid `ek_` rows are never reaped, only a revoked row's lingering LiteLLM key is (that reap IS the revoke retry)

`ACH_ORGANIZATION_MAX_BUDGET` / `ACH_ORGANIZATION_BUDGET_DURATION` (default `none`; Helm `organizationBudget`) → the `organization` tag budget, rewritten every minute by `OrganizationBudget` (`internal/controller/ach/organization_budget.go`), which exports `ach_organization_budget_{spend,max}_usd`. Unset: nothing is written and the forwarder stops stamping the tag, so a budget left in LiteLLM caps nobody.

## Environment status (two axes)

- **Environment two-axis status**: `ExecutionResourcesResolved`
  (Plugin/Prompt/Instruction/Artifact/**Skill** closed-set; `context.skills`,
  `context.prompts` and `context.instructions` are content-gated like plugins:
  `status.unresolvedContext{Plugins,Skills,Prompts,Instructions}`; a Prompt has no
  content check, no size cap, any format, unlike an Instruction) + `AccessGroupSynced` (LiteLLM: names →
  IDs each reconcile, then `POST /v1/access_group`) — plus the per-Environment deny-all shell team (`ShellTeamFailed` when it cannot be provisioned/repaired). Composite `Available=True`
  rolls both up — that's what `ach-cli environment hydrate` / the demo gate on.
  While anything is unresolved (a runtime name missing from the LiteLLM
  snapshot, refreshed every 5 min, or context content not yet present) the
  Environment requeues every 30 s instead of 5 min, since neither enqueues it
  when it lands. A missing runtime name also asks the Snapshotter for a
  refresh ahead of its interval (`RequestRefresh`: at most one attempt per
  25 s, whoever asks) for its next reconcile to read, during the
  10 min after `ExecutionResourcesResolved` turned False: a model added in
  LiteLLM then resolves within about 60 s, for at most 20 extra refreshes
  (6 LiteLLM list calls each) per unresolved Environment. Past the 10 min
  (a name that never appears) it resolves within about 5.5 min.
  `spec.runtime.{modelGroups,mcpServerGroups,agentGroups}` take LiteLLM
  access-group TAGS, all expanded by the operator from the LiteLLM snapshot
  into `runtime_*` (`status.expandedRuntime`), which hydrate and the
  Environment views read. MCP/agent expansions also go to the access group by
  id; a model tag goes to the access group as-is and LiteLLM expands it at
  request time. No-match tags are ignored; stock LiteLLM stores
  no `agent_access_groups` — see `references/litellm-permission-model.md` §17.
  `spec.runtime.guardrails` (LiteLLM guardrail names) **requires a LiteLLM
  Enterprise licence** — team-scoped guardrails are premium-gated, so on an
  unlicensed proxy a non-empty list 403s at attach (the Environment never goes
  Available) AND on every request from a key in that team. Empty is exempt;
  global `default_on` guardrails run ungated and need no ACH config at all.
  It resolves against LiteLLM
  like the other runtime names; an unresolved one fails `AccessGroupSynced`,
  blocking new `ek_` mints but not hydrate or forwarded traffic; while it is unresolved, removals
  still land (teams and models shrink to existing ∩ desired, an unresolved team leaves
  `assigned_team_ids`, an MCP or agent id leaves only when LiteLLM lists it and the spec drops it) and nothing is added. Guardrail coverage is **EK-only**. `ek_` keys live in the
  Environment's shell team and inherit its guardrails; `pk_` keys live in
  `ach-user-<email>` and reach the Environment through the access group,
  which carries no guardrail field, so **human CLI traffic to the same
  models is unguarded**. This is a known v1 limitation, not a bug.

## Skill content kind

- **Skill content kind**: a `Skill` CR (agentskills.io `SKILL.md` directory)
  mirrors **Plugin** end-to-end (fetch → `SKILL.md` Stage-2 validation gate →
  `skill/<name>.tar.gz` → `skills` projection → content-service
  `/content/skill/{name}` gzip). On hydrate it rides the plugin-mirrored stage
  root: extract to `<tmp>/skill/<name>`, nest under a synthetic `skills/<name>/`,
  then the EXISTING claudecode `skills/**/* → .claude/skills/**/*` rule projects
  it via `route.Project` (`projectSkills`). `SkillMarketplace` is a follow-up.

## BIP and Environment read path

- **BIP + Environment forwarder read-path (Postgres-as-SoT)**: operator
  projects BIPs/Environments → tables, emitting `NOTIFY ach_*_changed` from the
  same tx via `with_tx_notify`. The forwarder's `internal/forwarder/bipcache` +
  `internal/forwarder/envstore` each run a `db.Listener` + 5-min periodic
  refresh (LISTEN/NOTIFY is at-most-once on session loss). JWT mint reads the
  in-memory cache — no per-request Postgres/k8s hit.
- **BackendQuota**: projected to `backend_quotas` with `NOTIFY
  ach_backend_quotas_changed` (read by `internal/forwarder/quota`). Duplicates
  coexist; every quota that an earlier-named one shadows on its target or a model
  gets the advisory `Synced=False/NameConflict` ("shadowed by BackendQuota/<winner>").

## Plugin manifests and marketplace parsing

- **Claude Code plugin / marketplace schemas**: JSON Schemas at schemastore.org
  (narrative: code.claude.com/docs/en/plugin-marketplaces). The parser
  (`internal/controller/ach/marketplace_parse.go`) follows the real schema with
  one drift ack: `url`-Kind entries carry an optional `path` (→ `git-subdir`).
  Plugin manifests (`.claude-plugin/plugin.json`) are **optional** per the
  schema; the Stage-2 gate (`verifyPluginContents`, `marketplace_manifest.go`)
  accepts a plugin that has the manifest OR ≥1 convention component
  (`commands/`/`agents/`/`skills/`/`hooks/`/`output-styles/`/`themes/`/
  `monitors/`, or root `SKILL.md`/`.mcp.json`/`.lsp.json`). Only a tar with
  none of these fails `UpstreamInvalid`.
- **Plugin CR filter and `spec.delivery`**: a Plugin CR's archive is reduced to
  Claude Code's files by `pluginpack.Filter`. With `spec.delivery: native` it is
  stored as fetched after the same Stage-2 gate (`VerifyPluginContents`), under
  the same size cap, so other tools' manifests and the plugin's own sources
  reach the workstation. The value is projected to `plugins.delivery`; changing
  it bumps the generation, which forces a re-fetch.

## SkillMarketplace discovery

- **SkillMarketplace discovery is convention-based, NOT index-based**: unlike
  `PluginMarketplace` (which parses `.claude-plugin/marketplace.json`), a
  `SkillMarketplace` fetches the repo as one tar.gz and tree-walks it
  (`skillmarketplace_discover.go` `discoverSkillsInTree`) for every directory
  one level under the skills-root (`spec.<git>.path`) whose
  `<dir>/SKILL.md` frontmatter `name` == `<dir>` (agentskills.io ships no index).
  For git sources an **unset `path` defaults to `skills`** (controller-side, in
  `skillMarketplaceSubPath`) — the dominant `anthropics/skills`-style monorepo
  layout; skill dirs at the **repo root** opt out with `path: "."`. The default
  is NOT a `+kubebuilder:default` on the shared `GitHubSource.Path` (that would
  wrongly fetch-narrow the OBJECT kinds Plugin/Artifact/Prompt/Instruction/Skill).
  A `SkillMarketplace` is a **discovery** kind (like `PluginMarketplace`), NOT a
  narrow-at-fetch object: it strips `spec.<git>.path` before fetch (whole-repo
  tar, via `withoutGitPath`) and uses `path` only as the POST-FETCH skills-root
  tree-walk hint (`discoverSkillsInTree` + `sliceSkillSubtree` per skill). Each
  discovered skill is sliced into its own `skill-marketplace/<mkt>/<name>.tar.gz`
  and folded into the admin SKILLS inventory as `<skill>@<marketplace>` (mirrors
  the plugin merge).

## `spec.<git>.path` fetch narrowing

- **`spec.<git>.path` narrows at FETCH time for OBJECT kinds**: the shared
  per-provider fetchers honor `spec.path` — a **directory** narrows to that
  subtree's contents (git on-disk via `git.tarSubtree`; legacy REST via
  `sources.NarrowArchiveSubtree`), a single **file** returns its raw bytes
  (Prompt, Instruction, Artifact `scope=object`). Applies to the served/hydrated objects:
  `Plugin`, `Skill`, `Artifact`, `Prompt`, `Instruction`. The fetcher infers file-vs-dir from
  the path shape (Artifact `scope` is orthogonal — it only drives cache-file
  naming; a CR's `scope` should match its path target). DISCOVERY kinds
  (`PluginMarketplace`, `SkillMarketplace`) opt OUT via `withoutGitPath` and
  walk the whole repo. Symlinked / traversal / missing paths →
  `UpstreamInvalid`.

## Content pinning (`spec.<git>.commit`)

- Every git fetch (`gitprovider.FetchViaProvider`) resolves `ref` with
  `ls-remote` and reports it as `LatestUpstreamRev`; the served revision is
  `spec.<git>.commit` when set, else that head. `PriorRev` equal to the served
  revision is `NotModified`, so a pinned CR clones once per commit and then
  costs one `ls-remote` per refresh. A CR whose cache file is missing (lost
  or replaced cache volume) is fetched on its next reconcile with no
  `PriorRev`, whatever its refresh interval.
- `status.latestUpstreamRev` + condition `UpdateAvailable` (`NewerRevision` /
  `UpToDate`, present only on a pinned CR) are set by `applyUpdateAvailable` in
  the shared driver and both marketplace `markSyncedTrue`s. On `NotModified` the
  driver writes `external_refs.latest_upstream_rev` alone
  (`SetExternalRefLatestRev`), since the full upsert does not run.
- Marketplaces: the catalog's served commit lands in `status.upstreamRev`, and
  `local-path` entries are fetched at that commit (`buildGitSpecForEntry` reads
  `mp.Status.UpstreamRev`), so they are the same snapshot as `marketplace.json`.
  External entries keep their own `sha`/`ref`; their heads are not tracked.
- Revisions reach the admin inventory through `external_refs` (standalone kinds,
  read by scalar subquery in `db.List{Plugins,Skills,Prompts,Instructions,Artifacts}`) and the
  `marketplaces` / `skill_marketplaces` `upstream_rev` + `latest_upstream_rev`
  columns. Content-service, hydrate and Environments never see a revision.
