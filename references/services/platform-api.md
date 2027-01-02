# platform-api contract

`ach platform-api`: the REST API, keys, OAuth 2.1 sign-in over Dex, the console, the OpenCode endpoints and the Enterprise observability routes. Read before changing `internal/platformapi/`. Key exchange is in [`key-exchange.md`](key-exchange.md); LiteLLM semantics in [`../litellm-permission-model.md`](../litellm-permission-model.md).

## Every request

A request body above 1 MiB is cut off, so the handler's decode fails (400). Every response carries `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Content-Security-Policy: frame-ancestors 'none'` and `Referrer-Policy: same-origin`; HSTS is the TLS terminator's job. Authenticated routes accept an ACH credential only: an `Authorization` that is not ACH's (Basic, a raw `sk-` key) is 401 `missing_key`, because nothing here proxies to an upstream that could judge it (`AuthnOptions.AllowForeign` is the forwarder's alone).

## Keys

REST + `pk_`/`ek_` lifecycle (an `ek_` is minted ONLY into its Environment's deny-all shell team `ach-env-<env>` — no models, no object_permission, no access-group binding; a `pk_` is minted into the caller's per-user deny-all shell team `ach-user-<email>` (provisioned idempotently at mint; a duplicate answer then triggers one drift-repair — `GET /team/info`, and `POST /team/update` only when the team is ACH-owned AND drifted — the user shell's only repair path, since no reconciler owns it; failures are logged, never fatal to the login) with a matching key expiry — grants attach via the operator, not platform-api; see `references/litellm-permission-model.md`; `POST /platform/keys` (ek_ create, optional future-dated `expires_at` else 400 `invalid_argument`, enforced by ACH only — no LiteLLM `duration`; optional `budget: {max_budget, budget_duration?}` capping THAT key through its own `key:<id>` tag, written after the row commits — a refused write is 502 `litellm_rejected`, never a silently uncapped key) + `PATCH /platform/keys/{id}/budget` (owner-scoped like suspend/resume, 400 unless `max_budget` is present and >= 0, 409 on a revoked key, 409 `budget_managed_by_environment` on an exchange key (its Environment's `spec.budget` is the ceiling), 204; ~10s to take effect through LiteLLM's tag cache) + `POST /platform/keys/{id}/suspend`/`/resume` (ek_ only, idempotent; suspend `DEL`s the resolver cache entry, ≤60s enforcement bound, which also covers requests already running (re-checked every 60 s, see the forwarder row); resume 409 on revoked/expired, 403 `unauthorized_team` when access is lost) + `DELETE /platform/keys/{id}` (ek_ revoke from any state, idempotent; also caller-scoped pk self-revoke, owner==caller, NOT admin-gated, `?force=true` overrides the active-key 409 guard; a pk_ revoke (self or admin) also ends the owner's OAuth sessions — they must log in again); combined read `GET /platform/keys` (pk_ callers only — an ek_ is 401 `invalid_key_type`, as is an ek_ on the pkid_ revoke branch; five effective states active/suspended/expired/invalid/revoked, priority Revoked→Expired→Suspended→Invalid→Active, `invalid`=owner lost Environment access or the IdP refused the owner (`idp_refusals`), `?status=` filters on the effective state, `reasons` subset of `suspended|expired|no_access|access_unverified|idp_refused`) + `GET /platform/admin/keys` (SQL-level status only, no Invalid derivation, reason `idp_refused` on an IdP-refused owner's ek_, `?status=` also accepts `suspended`)

## Admin and UI objects

Admin is decided once per request in `Authn`, for `pk_` callers only: the
owner email is in `platformApi.admins.users` (`/etc/ach/admins/admins.txt`,
read at start), or Valkey holds `ach:oauth:sso_admin:<email>`. That record is
written at login and rewritten at every IdP revalidation (`/token` refresh,
console revalidation, `POST /platform/refresh`, the idp sweep) from the Dex
`groups` claim against `platformApi.admins.sso` (`ACH_ADMINS_SSO`); groups Dex
could not deliver clear it until the next revalidation. `AdminOnly` and every
handler read `KeyContext.IsAdmin`.

admin object inventory (read) + UI Objects API (write, Environment only — `/platform/objects`) + `PATCH /platform/admin/users/{email}/budget` (admin-gated; sets that person's whole-footprint ceiling on their `user:<email>` tag — same body and rule as the ek_ route, 204, a never-logged-in user is created not refused; durable — a login never overwrites it) + `PATCH /platform/admin/teams/{alias}/budget` (admin-gated; the same body on the `team:<alias>` tag, which caps the pooled spend of everyone whose primary team it is; 204, 404 `team_not_found` when no LiteLLM team carries that exact alias) + `PATCH /platform/admin/users/{email}/primary-team` (admin-gated; body `{"team": "<alias>"}` fixes the one team that person's spend is charged to, `{"team": ""}` returns them to the automatic rule: first of `platformApi.teams.departments` they belong to, else the first team they joined; 204, 404 `user_not_found`, 400 `not_a_team_member`, 400 `invalid_argument`; stored in the LiteLLM user's metadata key `ach_primary_team` by reading the object and writing it back whole, so two admins changing the same person at once can lose one change; the forwarder applies it within 60 s) + admin runtime catalog read (`GET /platform/admin/runtime/{models,mcp-servers,a2a-agents,teams,catalog}`)

## OAuth 2.1 sign-in

**Trusted-IdP setup** (`POST /platform/oauth/provision`, mounted only with `ACH_TRUSTED_IDP_PROVISION_URL`): the forwarder's call for a user without a live oauth `pk_`, authenticated by the user's own trusted-IdP access token, which this route verifies itself. Runs the sign-in's `provisionUser`, Environment wait (15 s) and `ensureOAuthPK`; 204 ready, 401 bad token, 403 `login_required` when `db.OAuthPKRenewable` is false (newest oauth row revoked and not `replaced` by ACH, or `idp_refusals`), checked before the wait, after it and once an old row is out of the way, 503 retry. It never writes the SSO admin record: that stays with an ACH sign-in.

**OAuth 2.1 AS — the only login** (`/platform/oauth/{register,authorize,as-callback,setup,signed-in,device_authorization,device,token}`: DCR (`/register` checks the metadata and returns a random `client_id` but stores nothing: `/authorize` and `/device_authorization` never look a client up, so an id never expires, and refuse only an empty `client_id` (400); a redirect is not tied to its client, see `references/known-gaps.md`; `/register` answers 413 over 4 KiB, 400 on a bad record, each logged as `oauth: registration refused` with `code`, `reason`, `redirect_host`, `client_name` and `user_agent`; https redirect_uris only on `platformApi.oauth.redirectHosts` -> `ACH_OAUTH_REDIRECT_HOSTS` (an exact host, or `*.example.com` for every host under `example.com` at any depth, not `example.com` itself), default: loopback only; enforced at register AND on every `/authorize`), code+PKCE S256 via Dex (discovery of the issuer is lazy, `auth.DexDiscovery`: platform-api starts while Dex does not answer, tries once at start and then on each use at most every 5 s, and until it succeeds `/authorize`, `/device` and the console's `/login` answer an HTML 503 before parking anything, so a device code is not spent, and a refresh answers 503 `temporarily_unavailable`; a wrong issuer does not stop the start either: the log line `dex: discovery failed` carries the reason), RFC 8628 device grant for headless hosts (`ach-cli login --no-browser`), refresh rotation **re-validated at the IdP** — `offline_access` at Dex, ONE Dex refresh token per user in Valkey (Dex keeps one per user+client and a new login replaces it, so every tool of the user shares and rotates it), an ACH refresh token is rotated on use and works until the token it was rotated to is used in a refresh (a grant claims it with a `rotating` marker and changes its record only in the transaction that stores the new pair, so a failed grant or a replica killed mid-grant leaves it valid once the marker goes): for 60 s after a refresh the spent one answers 200 with the same pair again (same `client_id`, session not ended; no second Dex replay), and after that it is a grant of its own, revalidated at Dex, that replaces the pair nobody used (log `oauth: refresh token presented again after its rotation`), so a client that never received or saved the answer recovers whenever it retries; a refresh with the new token ends the one before it, and of two grants racing on a token and its successor the second to end answers `invalid_grant`; every pair issued logs `oauth: token pair issued` with `sub`, `client_id` and `grant`; every ACH refresh replays it (replays of one user run one at a time: concurrent ones on a replica share a single Dex call, and replicas take turns under the Valkey lock `ach:oauth:dex_replay:<email>` (TTL 6 min; a replica waits at most 20 s, then answers 503) — Dex answers overlapping replays of one token with a 500; a caller waits at most 20 s (under platform-api's 30 s write timeout, so the answer is not cut) and then answers 503, but the replay goes on until Dex answers (up to 5 min) and stores the rotated token, retries a connection error or a Dex 5xx at once with the same token (Dex's `reuseInterval` answers it with the rotated pair), and shutdown waits for running replays; a login stores the user's new Dex token outside that lock, so the replay stores, deletes and retries against the token it presented (compare-and-swap) and a login during a replay wins), only Dex's upstream rejection (below) ends the user's sessions (session generation bumped, Dex token deleted, oauth `pk_` revoked); Dex's other `invalid_grant` answers (reuse, unknown or expired token) and no Dex token in Valkey mean ACH lost the user's Dex token, not that the IdP refused the user: the dead token is dropped, nothing ends, each refresh answers 503 `temporarily_unavailable` with "sign in again from any client (ach-cli login) and every session resumes" and keeps its refresh token and the `pk_`, the console sends that browser to sign in, `POST /platform/refresh` answers 401 `ach_login_required`, and the next login from any client restores every session; any other Dex answer (a 400 without Dex's error body, 401, 403, 429, a 500 for a connector failure Dex does not classify as an upstream rejection) and an unreachable Dex are a plain 503 and end nothing; a Dex answer of the upstream rejection (`invalid_grant`, "The upstream identity provider rejected the refresh token.") also records the owner in `idp_refusals`, and every `ek_` they own (exchange keys included) stops resolving until they log in again (the login deletes the row); an hourly platform-api sweep replays, once per owner across replicas (Valkey `idp_check` claim, 50 min), the Dex token of every owner whose `ek_` was used in the last 7 days, so a leaver who never logs in again is caught within about an hour, whatever IdP Dex fronts, provided the Dex build includes dexidp/dex#5132 (the upstream rejection) and the connector's own fix (dexidp/dex#5142 for `google`, dexidp/dex#5144 for `gitlab`, `microsoft`, `github`, `gitea` and `bitbucketcloud`; none of the three is in Dex v2.46.1); connectors that never contact the upstream on refresh (`saml`, `oauth`, `keystone`, `authproxy`) cannot, and their offboarding stays `POST /platform/admin/users/{email}/revoke-keys`; an owner with no Dex token in Valkey is only logged ("owner not verifiable at the IdP"); other Dex 400s end nothing and never refuse keys; `revoke-keys` (`ach-cli admin keys revoke --owner`; email normalised, every page walked, 500 if a list page fails, safe to rerun) remains the explicit offboarding step; no `pk_` is minted at login; `provisionUser` SEEDS the chart-configured default ceiling (`platformApi.userDefaults` → `ACH_USER_MAX_BUDGET`/`ACH_USER_BUDGET_DURATION`) onto the caller's `user:<email>` tag at login, but only while that tag carries no budget (one `/tag/info` read first), so an admin's `PATCH /platform/admin/users/{email}/budget` survives later logins and changing the chart default does NOT retune anyone already seeded; both the read and the write are fail-loud AT THE CALLBACK. The same seed also runs from `ensureOAuthPK`, the funnel EVERY grant crosses (login, `/token` refresh, device grant, console revalidation): a user provisioned before the default existed only ever refreshes and would otherwise never be seeded at all. There it is BEST-EFFORT — this path carries token refresh, so failing it on a LiteLLM blip would sign out every active user at once; what is missing is a ceiling, not a credential, and the next grant retries. The no-clobber guard lives inside `upsertUserBudgetTag`, so an admin's ceiling is safe on every call site — one ceiling covers their pk_ and every ek_ they own; issues 1h Ed25519 JWTs signed with the mounted `ach-jwt-signing-keys` seed (`ACH_JWT_SECRET_DIR`, re-read every 30 s so a rotation needs no restart); each user's JWT resolves to one `personal_keys` row with `purpose='oauth'`, slid 7 days on every grant (`/token`, the console's revalidation; `db.OAuthPKCheckAndExtend`, up to 90 days from its creation, mirrored onto the LiteLLM key) and replaced only when it expired unused, LiteLLM no longer lists its key (one `GET /key/list` per issue) or it reached the 90 days (log `oauth: replacing the oauth pk_` with `reason=idle|litellm_missing|max_age`): a replacement ends the user's streams and orphans their open MCP sessions, which LiteLLM binds to the key; a grant whose re-mint loses to a concurrent grant of the same user (unique index `personal_keys_one_active_oauth_per_owner`) uses the winner's row; RFC 8414/9728 documents are served by the forwarder)

## OpenCode install manifest

the **OpenCode install manifest** for that AS (`GET /.well-known/opencode`, anonymous, public data only; the gateway routes that exact path to platform-api, the rest of `/.well-known/` stays on the forwarder: `opencode auth login https://<ACH_BASE_URL>` (engines v1 and v2) installs the plugin `genai.opencodePluginSpec` → `ACH_OPENCODE_PLUGIN_SPEC` (default `git+https://github.com/ackstorm/opencode-oidc-provider.git#v<tag>`, empty = unmounted) with options `{api, platform, provider}`, plus `config.enabled_providers: [<provider>, ...genai.opencodeExtraProviders]` (→ `ACH_OPENCODE_EXTRA_PROVIDERS`, comma-separated, same id rule, refused at start otherwise; only those providers in the picker; v1: the user's opencode.json overrides it; v2: it cannot, anomalyco/opencode#59267) — `provider` is `genai.providerName` → `ACH_GENAI_PROVIDER_NAME`, default `ai-platform`; `auth.command` is `echo ok` filler (OpenCode requires an auth block and spawns it shell-less via cross-spawn; the plugin ignores its credential; `/bin/echo` exists on Linux/macOS and cross-spawn runs a non-.exe name through `cmd.exe /c` on Windows — `opencode` itself is often not on PATH); the user then signs in with `opencode auth login <provider>` (v1: `-p <provider>`), browser loopback or the RFC 8628 device grant; ACH ships no plugin code — `github.com/ackstorm/opencode-oidc-provider` owns it (shared with alitellm-auth); `ACH_GENAI_PROVIDER_NAME` must match the plugin's `^[a-z0-9][a-z0-9-]{0,63}$` or platform-api refuses to start)

## Per-user OpenCode config

**per-user OpenCode config** `GET /clients/opencode/config` (outside Authn; schema `ackstorm.opencode-config/1`, shared with alitellm-auth; 200 for ANY Bearer — an ACH OAuth token that does not verify, or whose oauth `pk_` is revoked, gets the empty baseline `auth:"invalid"`; 401 only without a Bearer; never 5xx — a LiteLLM/DB failure serves the user's last good body from Valkey (`opencode_config`, 30 d, `stale:true`; an answer with no model is served as it is and never stored there); `no-store`. Optional `config.model`/`config.small_model` = `<provider>/<name>` from `genai.defaultModel`/`defaultSmallModel` (`ACH_GENAI_DEFAULT_MODEL`/`_SMALL_MODEL`, bare names, empty = off), emitted ONLY when the name is a key in the user's own model map (else omitted, OpenCode picks the first); never in the static `/.well-known/opencode`; the user's own opencode.json wins (the plugin merges `config` under it); part of `version` via `config`. Models = the user's own chat and responses `/model_group/info` rows, plus those with no mode (absent or `""`; the deployment's mode from `/v2/model/info` decides when LiteLLM knows it — same rule as the forwarder's `/v1/models`) (minus `a2a/<agent>`: LiteLLM lists a granted agent there but refuses it as a model) under provider `genai.providerName`; every field the caller's row carries comes from it (LiteLLM resolves a re-pointed alias there at once), and only the fields it lacks (cache read cost, pdf/audio/video input, a missing limit or price) are filled — never widened — by master-key `/v2/model/info` + `router_settings.model_group_alias`, cached per replica 5 min stale-while-revalidate; NO `mcp` key (the plugin treats a missing `mcp` as none): MCP servers reach OpenCode only through an installed Environment (`ach-cli environment install --target opencode`); `skills` = ONE embedded skill named `<provider>-ach` (`internal/platformapi/opencode/skill/SKILL.md`, a single self-contained file — the plugin writes only `files["SKILL.md"]`, ≤256 KB; platform-api refuses to start when `<provider>-ach` breaks the plugin's kebab-case ≤64 rule; the plugin deletes a skill the server stops listing); its `slash` = `{name: "ach-setup", description}`: the plugin registers `/ach-setup`, which loads the skill, and writes the prompt itself, because `config` never carries `command` (a template can run shell on the user's machine); a plugin older than v0.6.0 ignores `slash`; `tuiPlugins` = `genai.opencodeTuiPlugins` → `ACH_OPENCODE_TUI_PLUGINS` (comma-separated npm specs at one exact version, `name@1.2.3`; platform-api refuses to start on a range, dist-tag or git spec; `[]` in the invalid baseline; part of `version`): the plugin (v2 only) keeps them in the user's `cli.json` `plugins`, because OpenCode v2 loads a TUI-only package from there and fails it from the server config ("Plugin entrypoint not found"): a minimal bootstrap — install `ach-cli` from the GitHub release, login, `environment list`, install an Environment the user named into the folder, and `genai.defaultEnvironment` → `ACH_GENAI_DEFAULT_ENVIRONMENT` globally (`{{default_env}}`; step cut when empty); everything after that comes from the `ach-cli` plugin that Environment carries (`plugins/ach-cli`), so the default Environment should list `ach-cli@<marketplace>` — update the bootstrap when those commands change)

## Console session

**web console session** (`/platform/console/session/{login,logout}`: the same AS in-process — a `Console` pending, cookie `__Host-ach_console` HttpOnly/Lax, revalidated at the IdP every AccessTTL through the shared Dex refresh token, logout deletes the web session ONLY) + the cookie→`KeyContext` adapter (`middleware.AuthnOptions.Cookie`: same handlers as a bearer; cookie + any API credential = 400 `ambiguous_credentials`; non-safe methods need `Sec-Fetch-Site: same-origin` or `Origin`==host)

## Console bootstrap

`/platform/console/{bootstrap,capabilities}` (bootstrap carries `apps`: the `platformApi.console.apps` tiles (`ACH_CONSOLE_APPS`, JSON, unknown fields refused at start) the caller may see — `admin: true` needs `is_admin`, `teams` needs one alias in the caller's live LiteLLM membership (`teams.LookupCallerTeams`, read only when a tile has `teams`; a failed read hides the team tiles, never an HTTP error); bootstrap also carries `budget` for personal (pk) callers only: the caller's `user:<email>` tag as `{spend, max_budget, budget_duration, reset_at}` — `max_budget`/`budget_duration`/`reset_at` null without a ceiling (`reset_at` = LiteLLM's `budget_reset_at`, verbatim; `/stats`'s `budget.reset_at` is the same value; `spend` = the tag's OWN spend over the current cycle (never before the tag's `created_at`) → now, summed from master-key `/tag/daily/activity` across all pages — `/tag/info` carries no spend; the cycle start is one CALENDAR step before `budget_reset_at` (`30d` = a month — LiteLLM's reset grid), rounded to the nearest UTC-day bucket (≤12 h skew); `/stats`'s `budget.current` is the same figure), `spend` null (ceiling still shown) when the cycle spend cannot be read, the whole field null when the tag is absent, the caller is an ek_ (no `/tag/info` call is made — mirrors `/platform/console/stats`, which 401s an ek_), or `/tag/info` fails, never an HTTP error; `ach-cli whoami` prints it (`Budget   unavailable` for an ek_ credential); Personal scope = LiteLLM reads as the user's OWN key via `litellm.UserView`, public projections only, deny-all-only or empty = `provisioning` (both sentinels recognised — `no-default-models`, and `__deny_all__` on shells an older ACH wrote); Environment scope = the projection behind `environments.CallerMayRead`)

## Console stats and latency

`/platform/console/{stats,latency}` (GET, pk_-only — same guard as `capabilities`, 401 `invalid_key_type` for an `ek_`; each folds the caller's OWN LiteLLM window into `observability.{Stats,Latency}Contract` plus a top-level `"data_scope":"user"` always — user-global, never Environment-scoped, and includes traffic sent through any `ek_` the same owner holds; `stats`'s per-key rows relabel an ACH-managed key's alias to its ek_ `name`, or `"personal"` for the pk_ row, and folds every row the owner's OWN key set does not account for (another product's key, a sibling ACH release's, one made by hand in LiteLLM) into a single `external key` row — summed, never dropped, so the block still covers the whole user-global window; ownership is decided by the owner's key rows, not a metadata issuer check, since each release tracks its keys in its own DB; independent degradation — a failed prior-window read only drops `capabilities.deltas` (all `totals.deltas.*` null), a failed `/tag/info` read only degrades `budget.source` to `"unknown"` (the budget panel reports the caller's own `user:<email>` tag — the ceiling the forwarder enforces — read with the MASTER client, `source: "tag"`), a failed CURRENT-window read is a hard 502 `litellm_rejected` (4xx/`Auth401Error`) or 503 `litellm_unreachable` (transport/5xx) — never a master-key retry, §10.1; `latency`'s `/spend/logs/v2` fetch degrades to 200 `{"available":false,"reason":"unavailable"}` on a 401 `role=unknown`, or `"fetch_failed"` on any other error, never an HTTP error)

## Enterprise observability

**personal traces** `GET /platform/observability/traces[/{trace_id}]` (Enterprise: `ee/platformapi/obsapi` over `ee/observability/evidence`, enabled by `enterprise.enabled`; without it every `/platform/observability/*` route answers 403 `enterprise_only` (core serves none); the guard, window and error mapping are `internal/platformapi/obsapi`'s; pk_-only, an ek_ or no key context is 401 `invalid_key_type` before any read; the caller's email comes ONLY from the key context via `evidence.NewUserScope`, never from the request; thin net/http ClickHouse client as the read-only `ach_observability_ro` user (metadata columns, never input/output), `FINAL`+`is_deleted=0` on `events_full`; a trace holding any span of another user is never served; a list row is a call, not a trace, because a client that propagates a traceparent shares one trace_id across requests: the server span parenting one of the caller's chat generations plus its children (`call_id`), or the rest of a trace (`call_id` null, an MCP session), and `traces/{trace_id}?call=<call_id>` answers that call alone; unknown or foreign trace = 404 `trace_not_found` (no oracle), source failure = 503 `not_ready`, never upstream text; dates `YYYY-MM-DD` UTC, default 30 d, max 31 d; `ACH_OBSERVABILITY_CLICKHOUSE_URL` unset = 503 `not_ready` (not `performance` or `coding`, which read Thanos alone), set = `_USER`, `_PASSWORD` and `ACH_OBSERVABILITY_LANGFUSE_PROJECT_IDS` all required or startup fails; chart `platformApi.observability.{clickhouseUrl,secretName,projectIds,thanosUrl}`) + the same guard and window on the Enterprise `GET /platform/observability/{sessions[/{session_id}],context,workloads,cost,latency,performance,classification,coding}` (`sessions` groups the caller's generations by session, `sessions/{id}` is its turn-and-tool execution, one turn per gateway request (the generations under one server span; a turn's `call_id` is its row in the traces list; a session's `status` is its last model call's outcome, `error`, `success`, or `unknown` while that call is open, and `errors` counts every failed call, retried ones included); whole-window aggregates of the caller's generations; a measurement no row carries is null with a reason, never 0; `workloads` takes the User-Agent from the trace's unowned gateway span and sums tokens + cost per runtime; `classification` joins the caller's in-window sessions to the classifier's `ach_classification_category` v3 scores in `default.scores` (granted columns only, never `comment`/`string_value`; no grant = unavailable provenance, never a 5xx) and reports per category + `coverage` labelled/sessions; `cost` keeps zero-cost (subscription) generations out of every denominator and prices the cache saving from LiteLLM list prices scaled per model by recorded/list — Vertex `eu` bills `regional_endpoint_uplift_multiplier` 1.1x; `performance` reads LiteLLM gateway series from Thanos by `user=<email>` (`ACH_OBSERVABILITY_THANOS_URL`, Enterprise-only, refused at start while disabled; optional, unset = `not_instrumented`); `coding` reads the caller's Claude Code OTLP series (relayed by the forwarder's `/otel/v1/metrics`) from the same Thanos by `user_email=<email>`, summed with `sum_over_time` because Prometheus stores them as native deltas); `/platform/console/stats` `budget.projection` carries the cycle's spend linearly to `reset_at` (null `no_cycle`/`too_early`/`spend_unknown`) and `budget.cycle_series` (`[{date, spend}]`) the same tag read's per-day rows, summing to `budget.current`

**organization (admins)** `GET /platform/observability/organization[/{teams,usage,patterns,context,workloads,latency,classification,budgets}]` (Enterprise, `ee/platformapi/obsapi/organization.go`): pk_ only (401 `invalid_key_type`), then the admin allowlist (`IsAdmin`, `platformApi.admins`; 403 `not_admin`); scope `evidence.NewOrgScope()` (every project row) or, with `?team=<alias>`, `evidence.NewTeamScope(members)`: a row counts when its user, the key's owner, is a member, so a member's Environment-key traffic counts too; an alias that is not a department is 400 `invalid_argument`, a failed LiteLLM team read 503 `not_ready`. Departments are LiteLLM teams minus the `ach-user-`/`ach-env-` shells and `platformApi.teams.default`, members restricted to emails (LiteLLM's `default_user_id` is no one), teams without people dropped; `/teams` lists them `[{name, members}]` and takes no window. Every other route takes the usual window (default 30 d, max 31). `organization` joins Postgres members (`ListMembers` in `members.go`: first `personal_keys` row per owner, active Environment keys) and Environment-key refs to ClickHouse activity: twelve rolling weeks per user ending at the window end (no metadata read, to stay under the memory cap) plus per user and key id for the window (key id from `metadata_values[...user_api_key_alias]`, recorded since 2026-11-16; `ekid_` rows become per-Environment agents); a failed team read nulls `teams` with `teams_reason`, any other source failure is 503. `usage` reads the LiteLLM counters from Thanos (`sum by (team_alias, model)` over the window, daily `[1d]` points for complete days, `model!~"MCP: .*"`; a team adds `user=~"^(?:<emails>)$"`); unset Thanos = `not_instrumented`. `patterns` runs two ClickHouse window-function queries over people's sessions (per person, org bands; `ekid_` excluded). `context`, `workloads`, `latency`, `classification` are the personal readers at org or team scope. Members' state is their last call: last hour, day, week, month, older, or inactive in 12 weeks.

**organization report cache** (`ee/platformapi/obsapi/reportcache.go`): every organization route but `budgets` serves its last 200 answer again for 5 minutes, in process and per replica, keyed on path and sorted query, to any admin (the admin check runs before the lookup; a refused request never reads or fills it). Failures are not kept, nor an `organization` answer whose team read failed (`Cache-Control: no-store`). The console keeps each answer 5 more minutes in the browser.

**organization budgets (admins)** `GET /platform/observability/organization/budgets` (Enterprise, `ee/platformapi/obsapi/budgets.go`): the read behind the console's Budgets page, same guard as the other organization routes, no window and no ClickHouse (503 `not_ready` without LiteLLM or Postgres, or when a source fails). `teams`: every LiteLLM team but the `ach-user-`/`ach-env-` shells (default teams included), with `people` = how many people are charged to it. `people`: every LiteLLM user whose id is an email, with `teams` (aliases in join order), `primary_team` and `fixed` (`teams.Primary` over `ACH_TEAMS_DEPARTMENTS`, the forwarder's rule; `fixed` = an admin set it) and `max_keys` (`user_limits`, null = `default_max_keys`). Both carry the budget of their tag (`team:<alias>` / `user:<email>`: `max_budget` null = none, `budget_duration`, `budget_reset_at`), `spend` and `spend_since` (the budget's running cycle, `TagInfoEntry.SpendWindowStart`; the 1st of the UTC month for a tag without a budget). LiteLLM reads per request: `/user/list` (paged), `/v2/team/list`, `/tag/list`, and `/tag/daily/activity` for 100 tags at a time (`TagsSpend`). The spend read is cached in process for 5 minutes, keyed on every tag's first counted day, so a budget set on the page is read fresh; budgets, primary teams and key limits are never cached. The page writes through `PATCH /platform/admin/{teams/{alias}/budget,users/{email}/{budget,primary-team,limits}}`. `organization` carries each person's `primary_team` from the same rule, and the console's Teams page counts a person in that team only.

## Console SPA

the console SPA at `/console/` (`internal/platformapi/console`, `go:embed all:dist`, chi `NotFound` handler: `index.html` at exactly `/console/`, the build's files under it as is (`ui/vite.config.ts` `base`), `/`, `/console`, `/ui` and `/ui/` a 302 to `/console/`, every other path a JSON 404 `not_found` — the console routes by hash, `/console/#/…`; "console not built" until `make ui-build`). `platformApi.console.theme` -> `ACH_CONSOLE_THEME` (`dark`, `light`, `pastel`, `red`; any other value fails startup) is the default skin: platform-api writes it as `data-default-theme` on the `<html>` of `index.html` and of the OAuth AS pages (`auth/page.html`), whose pre-paint scripts use it when the browser stores no `alitellm-theme`; empty follows the browser's light/dark preference

## BIP-declared consent

**BIP-declared consent** (an MCP `BackendIdentityPolicy` may name one `consentBroker` + `consentAudience` — never `ach`, `ach-ek` or an `mcp:`/`a2a:` prefix, refused by the CRD rule and again in `chainStart`, since the hint is signed with the token key; ACH probes the backend through the forwarder, performs one broker metadata/DCR/PKCE hop only when the outcome is `auth_required`, then re-probes before issuing the code; no broker code is redeemed)

Device clients can send the MCP server URL as the `resource` form field on
`POST /platform/oauth/device_authorization`, alongside their registered
`client_id`. The user confirms the code and signs in on the verification page.
For servers with a consent broker, ACH checks access as that user and opens
provider consent if needed. While the browser is at the provider, polling
`POST /platform/oauth/token` returns `authorization_pending`. A successful
check releases the ordinary ACH token. Refused consent yields `access_denied`.
The gateway enforces the caller's existing grants on every MCP request.

**Refusals with a reason.** `/authorize` and `/device_authorization` accept an
OIDC `login_hint` (ach-cli sends its profile's account). After Dex, a
different signed-in account issues no code. A consent probe the forwarder
answers 403 issues no code either: the user has no access to that server.
Both reach the client as `access_denied` with an `error_description` naming
the account (loopback redirect, or `/token` for a device, whose page shows
the same text). Any other probe failure still issues the code, as before.
Every probe logs `oauth: consent probe` with its outcome and HTTP status.

## UI write path

**GitOps-wins UI write path**: the platform-api UI
Objects API (`/platform/objects`, Environment only in v1) also writes
`origin='ui'` draft rows; the operator is always authoritative and TAKES OVER a
matching `ui` row on CR apply (`origin` 'ui'→'cr', `locked=TRUE`), while the UI
is fenced from operator-owned rows (`403 immutable_via_ui`). Round-trip: draft
in UI → `GET …/yaml` export → commit + `kubectl apply` → operator takeover.
The export renders the spec stored verbatim in `environments.spec` (jsonb,
migration 000024 — written by the operator and the UI path), NOT the per-field
columns: those carry the operator's runtime-group expansion and lack e.g.
`budget`; they are rebuilt only for a row older than 000024.

## ChatGPT subscription login

`/platform/subscriptions/chatgpt` (`internal/platformapi/subscriptions`), pk_ callers only (an ek_ is 401 `invalid_key_type`: it uses its owner's login but never manages it). `PUT {access_token, refresh_token}` (unknown fields refused) reads the access token's claims without verifying its signature (it is only ever sent for the caller who stored it): `https://api.openai.com/auth.chatgpt_account_id` and a future `exp` are required, else 400 `invalid_argument`; both tokens are sealed with the DEK into `chatgpt_logins` (migration 000035), replacing any earlier login; audit `platform.subscription.login`. `GET` answers `{provider, connected, plan, chatgpt_email, access_expires_at, last_refresh_at}`, never a token. `DELETE` drops the row, 204 either way; audit `platform.subscription.logout` when one existed. The device login itself runs in `ach-cli subscription login chatgpt` against `auth.openai.com` with Codex's client id (`internal/chatgpt`); platform-api never calls OpenAI. The ChatGPT account may be unrelated to the ACH user. The forwarder uses and refreshes the login (`forwarder.md`).

## Per-user key ceiling

Per-user `ek_` key ceiling: `POST /platform/keys` returns 403
`key_limit_reached` once the caller holds `max_keys` non-revoked rows (active,
suspended, or expired; revoked never counts). The ceiling is the Postgres
`user_limits` row for that email, otherwise
`platformApi.userDefaults.maxKeys` → `ACH_USER_MAX_KEYS` (0 = deny by default).
It is read fresh on every create and never seeded at login; admins are not
exempt and grant themselves with `PATCH /platform/admin/users/{email}/limits`.
That admin route accepts `{"max_keys": N}` (N >= 0), upserts the Postgres row,
returns 204, and takes effect on the next create without a cache delay.

## Login team enrolment

`platformApi.teams.departments` → `ACH_TEAMS_DEPARTMENTS` (JSON list; also on the forwarder, which
stamps the `team:` tag): the Enterprise organization routes read it to show each person's primary team.

Login team enrolment (`platformApi.teams` → `ACH_TEAMS_DEFAULT`/`_USER`/`_SSO`, JSON):
at every interactive login (`as-callback` — CLI loopback, device grant, console;
never token refresh) `provisionUser` adds the USER (never a key) to LiteLLM teams
by alias. `default` teams (chart default `[default]`, ≥1 required at start) are
mandatory — a missing one fails the login (`default_team_missing`; the operator self-bootstraps only the alias `default`, any other default team must already exist). `users`
(email → teams) and `sso` (Dex `groups` claim value → teams; the Dex scope
`groups` is requested, the upstream connector must emit it) are best-effort and
additive: a team absent from LiteLLM is skipped (log `login: team does not
exist`) and retried at the next login, a LiteLLM error never blocks the login, a
removed mapping never detaches. LiteLLM is the source of truth — ACH never
creates these teams. The `ek_`-create fallback that provisions a user LiteLLM does not know uses the same default list. Keys match case-insensitively. Access to an Environment
follows at its next reconcile (the operator attaches the user's shell team), which
platform-api asks for at once: a first sign-in, a mint that creates the shell
team, and a login or `POST /platform/refresh` that adds a membership, fire
`NOTIFY ach_refresh 'environment/<name>'` for each Environment the person's teams
reach (`db.RefreshEnvironments`; a failed signal is logged, never fatal to the login).
The operator drops its LiteLLM read cache before it enqueues them, so the
reconcile sees the new team.

**A first sign-in waits for that attach** (`oauth_setup.go`; browser, device
grant and console alike). A person with no active `purpose='oauth'` `pk_` row
gets no code, device approval or console session from `as-callback` until, for
every `Available` Environment their teams reach, the shell team's own
`access_group_ids` hold that Environment's access group (the side LiteLLM
enforces; `as-callback` creates the shell team when it is missing; each check
reads the shell team and the access-group list once). While any
is missing the authorization is parked (Valkey `setup`, 10 min) and the browser
goes to `GET /platform/oauth/setup?state=<id>`, bound to the browser that
started it by the same cookie as `as-callback`: a "Setting up your account"
page that asks the same URL every 2 s with `Accept: application/json`
(`{"done", "waiting"}`: the Environments still missing, which it shows as
progress; that request ends nothing) and loads the URL again once `done`,
which completes the authorization when nothing is missing. Without JavaScript
the page reloads itself every 2 s instead. After 4 minutes (`setupLimit`, under the 5 minutes
after which the OpenCode plugin abandons a browser login) the sign-in is
refused: `access_denied` with the reason to the client, the refused page for a
device code and the console, and no credential. The next attempt waits again,
since the person still has no key. An Environment that is not `Available`
attaches nobody and is not waited for; a LiteLLM error at `as-callback` is a
503 page, during the wait it counts as "still missing". platform-api logs
`oauth: first sign-in set up` with the time waited, or `oauth: first sign-in
refused: the account was not set up in time` with the Environments still
missing.
`GET /platform/oauth/signed-in` is the static "Signed in to ACH" page a
terminal sign-in ends on: a device approval renders it, and the AS metadata
names it (`signed_in_uri`, not in RFC 8414) so `ach-cli login` sends the
browser there after its loopback redirect.
A membership changed in LiteLLM directly waits for the operator's resync (up to
5 min).
`ach-cli refresh` → `POST /platform/refresh` (pk_ only, else 401
`invalid_key_type`) re-runs the `users`/`sso` enrolment on demand without a
browser: it replays the user's shared Dex refresh token (the same IdP
revalidation as `/token`; refused = 401 `ach_login_required`, Dex down = 503
`idp_unreachable`) and reads `groups` from the refreshed id_token (the Google
connector re-reads the Directory API on refresh); 204. The `/token` refresh and
console revalidation never enrol, by design: the per-team LiteLLM lookups stay
off the hourly path.

## Install intent

`/platform/hydrate` and `/platform/hydrate/version` are the same two handlers under
the name `ach-agent` and an `ach-cli` before 1.6.0 call; the audit event's `route` says
which one a request used.

`POST /platform/install` takes an optional `?intent=describe|preview|install`:
what the client does with the manifest (`environment describe` and
`environment install --raw`, `environment install --dry-run`, an install). Every `platform.hydrate`
audit event, refusals included, carries it as `hydrate.intent`; a request
without it (an older `ach-cli`, ach-agent) gets events without the field, and
any other value answers 400 `invalid_argument`. It is a query parameter
because the body is decoded with `DisallowUnknownFields`: a new body field
would make every older server refuse the install.

## Descriptions

`GET /platform/environments[/{name}]` carries `descriptions`: kind (`plugin`, `skill`,
`prompt`, `instruction`, `artifact`) → name as the Environment writes it → `spec.description`.
An item without one is absent, and `name@marketplace` takes its marketplace's. They are not in
`POST /platform/install`: `ach-cli` decodes that manifest strictly, so a new field there breaks
every older `ach-cli`.

## Environment version

`POST /platform/install/version` takes the install body (`{"environment": …}`)
and the same caller rules (a `pk_` names the Environment, an `ek_` is bound to
one, a non-admin needs a shared team), and writes no audit event: a full
install calls it before `POST /platform/install`, which records the request and
any refusal. It answers
`{environment, version, items[{kind, name, rev, description}]}` (`description` is
the item's `spec.description`, no part of `version`): every item the environment lists
(`prompt|instruction|plugin|artifact|skill|model|mcp|a2a`, sorted by kind then name), `rev`
the revision it serves (the content row's `upstream_rev`; a `name@marketplace`
item takes its marketplace's; empty for model/mcp/a2a), and `version` the
sha256 of the sorted items. A full `ach-cli environment install` records it and
`environment status` compares it. A marketplace item reads as updated whenever
its marketplace moves, even if its own files did not change. A plugin whose
Plugin CR has `spec.delivery: native` reports `<upstream_rev>+native`, so a
change of delivery reads as a change. In the install manifest such a plugin's
`context.plugins[]` entry carries `"delivery": "native"`; every other entry,
`name@marketplace` ones included, omits the field, because ach-cli before 1.3.1
decodes the manifest strictly and rejects it. A failed lookup of the native set
answers 500.
The manifest's `context.prompts` (`[{name, id, downloadUrl}]`) is always present,
`[]` when empty; `ach-cli environment install` decodes it and writes nothing for it,
because a Prompt is loaded only by whoever names it (an ach-agent Agent's
`prompt.system`). `context.instructions` is omitted when empty.
