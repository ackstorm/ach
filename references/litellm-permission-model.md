# LiteLLM permission model — measured, not inferred

Every statement here was measured against the live ackstorm LiteLLM proxy on
2026-07-21 (ACH v0.6.16 / alitellm-operator v0.7.27). Re-measure before
trusting it against a different LiteLLM version.

## 1. Access groups only ADD. They never restrict.

A key's effective permission set is the union of its team's grants and the
grants of every access group it reaches. There is no deny list on either side
and no intersection semantics.

Measured: team `test` has `models: ['openai']` (excludes
`gemini.gemini-flash-latest`); access group `test-env` grants that model; a key
in both got HTTP 200 on it.

## 2. A group has two faces; only the mirror enforces.

- group side: `access_group.assigned_team_ids` / `assigned_key_ids`
- mirror:     `team.access_group_ids` / `key.access_group_ids`

Enforcement reads the mirror. A group with `assigned_team_ids: []` but a
populated mirror still grants. LiteLLM writes the mirror only for teams/keys
that ENTER or LEAVE the group side, so an idempotent PUT of an unchanged list
does NOT repair a broken mirror — that is why the Environment reconciler runs a
two-PUT delta repair (v0.6.16).

## 3. Key-level restriction is not a usable limiter.

`key.models` does restrict correctly. Key-level MCP restriction is rejected:

    POST /key/generate  {"team_id":"run","object_permission":{"mcp_servers":["mcp-slack"]}}
    403  Key requests MCP servers not allowed by team 'run': ['mcp-slack'].
         Team allows: []. Global (allow_all_keys) servers: [].

LiteLLM validates a key's requested MCP servers against `team.object_permission`
ONLY. Servers the team reaches through access groups do not count. A team whose
MCP access all comes from groups cannot narrow MCP at key level at all.

## 4. A key with no team is fail-open on models.

Measured on a teamless key:

| dimension | outside any group | inside the `test-env` group |
|---|---|---|
| models    | ALL allowed | ALL allowed — the group does not narrow it |
| MCP tools | 0 | 28 = exactly `mcp-slack` |
| agents    | 7 (all) | 1 = exactly `finops-advisor` |

MCP and agents scope correctly; models stay wide open.

## 5. Empty means EVERYTHING for models and agents.

An empty or absent `models` list means every model. An empty or absent `agents`
list means every agent. Both fail OPEN. `mcp_servers` is the exception and fails
closed. This is why ACH's shell team carries sentinels rather than empty lists:

    models                                 = ["no-default-models"]
    object_permission.mcp_servers          = []
    object_permission.mcp_access_groups    = []
    object_permission.mcp_tool_permissions = {}
    object_permission.agents               = ["00000000-0000-0000-0000-000000000000"]
    object_permission.agent_access_groups  = []

### The models sentinel must be `no-default-models` (measured 2026-09-22, e2e cluster)

Any impossible name denies. Only LiteLLM's OWN value stays out of the catalog:

| team `models:` | `GET /v1/models` | `POST /v1/chat/completions` |
|---|---|---|
| `["__deny_all__"]` | **1 row** — the sentinel leaks into the catalog as a phantom model | 403 `team not allowed to access model. This team can only access models=['__deny_all__']` |
| `["no-default-models"]` | **0 rows** | 403, identical shape |

Both deny equally; `no-default-models` is a value LiteLLM recognises and
filters out of the model list, an invented one is echoed back. ACH wrote
`__deny_all__` until 2026-09-22, so every caller in a shell team saw a bogus
model by that name — visible to ach-agent, OpenCode, anything listing models.

The switch is a two-sided rule, in `internal/litellm/shellteam.go`:
**writing** emits only `ShellTeamDenyAllModel` ("no-default-models");
**reading** accepts both (`IsDenyAllModel`) wherever ACH detects a deny-all
state — shell-team adoption (`IsShellTeamShaped` / `IsUserShellShaped`) and
the console's `provisioning` projection — because a shell written by an older
ACH still carries the legacy value until something rewrites it.
`ShellTeamDrifted` is the deliberate exception: it compares against the
current value only, so a legacy shell reads as DRIFTED and gets migrated.
`/model_group/info` (what the console reads) was NOT part of this measurement
— the 0-row result above is `/v1/models` — which is the other reason the
console still filters by name.

**Both shells repair, by different routes.** An `ach-env-<name>` shell is
repaired by the operator's `ensureShellTeam` on every Environment reconcile.
An `ach-user-<email>` shell has no reconciler: `MintPK`
(`internal/platformapi/auth/mint.go`) owns it, and since 2026-09-22 a
duplicate-team answer from `CreateTeam` (i.e. every login after the first)
triggers `repairUserShell` — one `GET /team/info`, and one `POST /team/update`
only when the team is ACH-owned (marker or shell shape, the same rule
`ensureShellTeam` follows) AND `ShellTeamDrifted` says so. Before that the
user shell was created-only, so ANY drift on it — not just the legacy
sentinel — was permanent, which is fail-OPEN (an empty models or agents list
means everything). Every failure in that path is logged and swallowed: the
shell already exists and already denies, so the fallback is "unchanged", and
a cosmetic repair must never cost the person a usable `pk_`.

These sentinels cover four axes — `models`, `mcp_servers` (+
`mcp_access_groups` and `mcp_tool_permissions`, both of which grant servers on
the same code path, §12), and `agents` (+ `agent_access_groups`).
`object_permission`'s other fields (`vector_stores`, `mcp_toolsets`,
`blocked_tools`, `search_tools`, `mcp_tool_search_enabled`) are left alone —
§12 says why each one is safe to leave.

Measured on env `test-env` (`gemini.gemini-flash-latest`, `mcp-slack`,
`finops-advisor`):

| shell team | models | MCP | agents |
|---|---|---|---|
| empty (`models: []`, no `agents`) | bedrock + openrouter **allowed** — fail open | 28 = mcp-slack | 1 = finops-advisor |
| with sentinels | gemini 200, bedrock + openrouter denied | 28 = mcp-slack | 1 = finops-advisor, others denied |

## 6. A team is the only thing that reliably caps a key.

Two configurations scope all three dimensions correctly: a team carrying the
three lists directly, and a deny-all shell team with the access group attached
to it. ACH uses the shell because it keeps the grants in ONE place (the access
group) — no second copy of the lists, no second drift surface. Adding the access
group to the key itself changed nothing measurable and is forbidden (see 7).

## 7. Agent-permission collapse bug — do not put a key in both.

When a key has a team AND belongs to an access group, and the team's agent list
differs from the group's, the effective agent set collapses to EVERY agent on
the proxy instead of the union. Measured: team granting `support-triage` + group
granting `finops-advisor` produced all 7 agents, and `architecture-reviewer` —
granted by neither — returned HTTP 200 on `POST /a2a/{id}/message/send`. With
identical lists the bug does not appear.

Treat "key has a team and also belongs to a group that grants agents" as unsafe.
ACH never adds an `ek_` to an access group.

## 8. Deletion order is load-bearing.

Deleting the shell team FIRST leaves its keys answering 200 for up to ~60s
(LiteLLM key-cache TTL), and during that window the key cannot be revoked by any
route — `POST /key/delete` (by `keys` and by `tokens`), `POST /key/block` and
`POST /key/update` all return 404 while the key still serves traffic. A key never
used before the team was deleted is rejected immediately, so the window only
exists for recently-active keys. Orphaned keys keep the deleted team's
restrictions (models outside the list stayed denied), so this is a
revocation-LATENCY problem, not privilege escalation — but a deleted environment
can still serve traffic for a minute.

Correct order, which ACH's Environment finalizer implements:

1. `POST /key/delete` for every EK of the environment
2. delete the access group
3. `POST /team/delete` for the shell team

Deleting the keys first makes revocation immediate and verifiable: `key/delete`
returns 200 and the very next request returns 401. A 404 inside the orphan
window must NEVER be logged as a successful revocation.

## 9. API shapes (read from LiteLLM source, `main` @ 2026-07-21)

`object_permission` is `LiteLLM_ObjectPermissionBase` (`litellm/proxy/_types.py`),
every key optional: `mcp_servers`, `mcp_access_groups`, `mcp_tool_permissions`,
`mcp_toolsets`, `blocked_tools`, `vector_stores`, `agents`,
`agent_access_groups`, `models`, `search_tools`, `mcp_tool_search_enabled`.
ACH manages the five it measured (§5); the rest are left alone (§12).

| endpoint | accepts `object_permission` | returns it inline |
|---|---|---|
| `POST /team/new` | yes | **no** (`include` omits the relation) |
| `POST /team/update` | yes | **yes** |
| `GET /team/info?team_id=` | — | **yes** (`include={"object_permission": True}`) |
| `GET /v2/team/list`, `GET /team/list` | — | **NO — serialises as `null`**, only `object_permission_id` is present |

So **drift detection cannot use the team list**: it must read `GET /team/info`
per shell team (or trust the `/team/update` response). A `null` there means "the
endpoint did not resolve the relation", never "the team has no permissions".

`POST /team/update` merges `object_permission` **per key** (shallow
`dict.update` over the existing row in `object_permission_utils.py`): keys you
omit are preserved, keys you send replace that list wholesale, and clearing a key
requires sending it explicitly as `null`.

`POST /team/delete` body: `{"team_ids": ["<id>"]}` (`DeleteTeamRequest`).

`POST /key/generate` accepts `team_id`, and the membership check
(`_team_key_generation_check`) **returns early for `PROXY_ADMIN`** — the master
key ACH uses. So a key may be minted into a team the `user_id` does not belong
to. `POST /key/update` is the asymmetric one: moving an existing key to a team
raises `403 User=… is not a member of the team=…` and is NOT admin-exempt.

Team `models: []` means ALL models (`_check_model_access_helper`:
`len(filtered_models) == 0 and len(models) == 0 → all_model_access`). LiteLLM's
`no-default-models` sentinel is USER-level only — it has no enforcement site in
the team model-access path — which is why ACH uses an impossible model name.

## 10. Consequences for ACH

- `ek_` keys are minted with `team_id: ach-env-<environment>` and NOTHING else —
  no `models`, no `object_permission`, no `access_group_ids`.
- `ek_` expiry is a deliberate decision, not an oversight: no `Duration` is set
  on mint, so the key never expires — its lifetime is the Environment's. It is
  revoked only by explicit `DELETE /platform/keys/{id}` or by deleting the
  Environment (the shell-team delete cascades to its keys). This is the
  opposite of `pk_` below (168h sliding window, re-minted on every SSO login)
  because an `ek_` has no renewal path — a finite window with no re-mint would
  silently break long-running agents once it elapsed.
- A `pk_`'s 168h window is **slid on both sides**. ACH slides its own
  `personal_keys.expires_at` in `PkCheckAndExtend`; because LiteLLM stamps the
  key's expiry once at `/key/generate` time, `keystore.NewLiteLLMPkExtendHook`
  must mirror each slide with `POST /key/update {"key": <litellm_token>,
  "duration": "168h"}`. Skip the mirror and the LiteLLM key expires at mint+7d
  while ACH keeps honouring the `pk_` up to the 90-day cap: `ach-cli` reports
  the key active, platform-api accepts it, and only the forwarded LLM call
  fails — 401 from LiteLLM. Measured in prod 2026-07-31 before the fix.
- The environment's grants live only in the access group; the shell team is
  constant boilerplate, identical for every environment.
- `pk_` keys are now minted with `team_id: ach-user-<email>` — a
  per-user deny-all shell, symmetric to the per-Environment one. The shell
  carries no grants of its own; the operator (sole writer of
  `assigned_team_ids`) attaches every entitled Environment's access group onto
  it, live-resolved from `GET /team/info` member `user_id == email`
  (`internal/controller/ach/environment_usershells.go`). One pk_ therefore
  reaches exactly the union of the caller's entitlements — no more, no less.
  A first sign-in waits for those attaches before it gets a credential
  (`references/services/platform-api.md`), asking the operator for the
  reconciles (`NOTIFY ach_refresh`).
  `platform-api` provisions the shell (idempotent `POST /team/new`, 400
  "already exists" = success) and sets the key's own `duration` to match
  `pkExpiryWindow` at mint time (`internal/platformapi/auth/sso.go`).
  **Residual (locked, decision iii):** PKs minted BEFORE this change keep
  `team_id=NULL` + `expires:None` — not migrated — and stay fail-open on
  models until revoked by hand.
- ACH must track which EKs belong to an environment so it can enumerate them at
  deletion time (it does: `environment_keys.environment`). Do not rely on
  `team_id` for that mapping — it disappears with the team.

## 11. Guardrails (measured against api.ackstorm.ai / LiteLLM v1.93.0, 2026-07-28)

- Access groups carry **no** guardrail field; `object_permission` has none
  either. Only the key and the team can carry guardrails.
- Team attachment is `metadata.guardrails`. Enforcement unions key ∪ team ∪
  project and then **appends** the request body — a caller can add but never
  subtract.
- `guardrails` is in `LiteLLM_ManagementEndpoint_MetadataFields_Premium`: a
  non-empty write is **403** without an Enterprise licence, at attach time and
  again per request. Empty/omitted is exempt. Both halves measured directly
  2026-07-29 (scratch teams + keys, since deleted):

  | action | unlicensed result |
  |---|---|
  | `POST /team/new` top-level `"guardrails": ["x"]` | 403 `...Enterprise users: guardrails` |
  | `POST /team/new` `"guardrails": []` or key absent | 200 |
  | `POST /team/update` `metadata: {"guardrails": ["x"]}` | **200 — NOT gated** |
  | `/chat/completions` with a key in a team carrying `metadata.guardrails` | **403 every request** |
  | same, team with no team-scoped guardrails | 200, `x-litellm-applied-guardrails: credential-filter` |

  The `metadata` write path being ungated is why the LiteLLM UI can save a team
  guardrail on an unlicensed proxy and brick that team — the failure only shows
  up per request. ACH is unaffected: it writes the top-level field, so it fails
  loudly at attach instead.
- **Global `default_on` guardrails are NOT gated** and run with no licence and
  no ACH configuration. Only team/key/request-scoped guardrails are premium.
  Naming a `default_on` guardrail in an Environment therefore buys nothing and
  costs you the gate above.
- Unknown guardrail names are accepted and silently never run — **fail-open**.
- Discovery needs BOTH list endpoints; neither is a superset. Measured: config
  `[]`, v2 both live guardrails.
- `mode` serialises as a bare string on one guardrail and an array on another
  in the same response.
- Opt-out (`opted_out_global_guardrails`, `disable_global_guardrails`) applies
  **only** to `default_on` guardrails; a team-attached non-default guardrail
  has no opt-out at any level.
- `x-litellm-applied-guardrails` names what actually ran, per request.
- A request body can set guardrails itself (`guardrails`, `guardrail_config`,
  `metadata.guardrails`), and
  LiteLLM honours them per request. ACH's ceiling lives on the team, not the
  key, so the forwarder refuses those fields with 400 `client_param_not_allowed`
  instead of stripping them.
- Team-scoped guardrails do not run on `/gemini`, and `embedContent` and
  `batchEmbedContents` record no spend there. A guardrail ceiling and a budget
  are therefore not complete on that surface.
- Team metadata mixes non-string values alongside ACH's ownership markers —
  the reason `teamMetadataStrings` exists (§12).
- **Not measured**: whether `POST /team/update` omitting `guardrails` keeps
  the prior set (this doc's general "omitted = keep" claim in §? for other
  team fields) or clears it. Our unlicensed instance 403s on any non-empty
  guardrail write, so removal-by-omission was never observable end-to-end.
  ACH does not rely on this either way — `TeamUpdateRequest.Guardrails` has
  no `omitempty`; the field is always sent explicitly (`[]` when clearing).

## 12. Team metadata is a shared blob — LiteLLM writes non-string fields into it.

ACH stores its shell-team ownership markers (`ShellTeamManagedMetadataKey`,
`ShellTeamManagedEnvKey`/`UserShellManagedMetadataValue`) as string entries in
`TeamListEntry.Metadata`. That JSON object is NOT exclusive to ACH: saving a
team in the LiteLLM UI (any save, no enterprise feature required) writes
LiteLLM's own management fields into the SAME blob — `guardrails` (`[]`),
`model_rpm_limit`/`model_tpm_limit` (`{}`), `disable_global_guardrails`
(`false`), `allowed_passthrough_routes`/`opted_out_global_guardrails`/
`soft_budget_alerting_emails` (`[]`) — even when nothing enterprise-related is
configured (LiteLLM issue #20304). Measured against two live teams saved
through the UI on 2026-07-28.

Consequence: decoding the blob as `map[string]string` is wrong.
`encoding/json` fails the WHOLE document on the first type mismatch, so one UI
save of a team makes `json.Unmarshal` fail, both ownership checks
(`IsShellTeamManaged`/`IsUserShellManaged`) fall through their fail-safe `false`
branch, and the operator disowns its own shell team — recreating a duplicate on
the next reconcile, unbounded. ACH decodes into `map[string]any` and keeps only
the string-valued entries (`internal/litellm/shellteam.go`
`teamMetadataStrings`), so LiteLLM's non-string siblings are silently ignored
instead of poisoning the whole decode. Apply the same pattern to any future
code reading `TeamListEntry.Metadata` — never `map[string]string` on that
field.

## 13. The JWT `groups` claim exports team ALIASES, never shell teams.

The Forwarder's `/mcp` + `/a2a` identity JWT
(`docs/reference/jwt.md`) carries whatever LiteLLM's
`team_alias` resolves to (falling back to `team_id` when the alias is
empty) in its optional `groups` claim; ACH performs no UUID→alias
translation of its own, so an `authorizedTeams` entry authored as a raw
team UUID ships through unchanged. That's the only
identifier ACH exports to a backend for group-owned-resource authorization.
A target whose `BackendIdentityPolicy` sets `forwardTeams` also gets `teams`:
every alias the caller belongs to, where `groups` holds only the ones that
grant the target.
`ach-env-<name>` and `ach-user-<email>` (§6, §10) are ACH's own permission
plumbing and are filtered out before minting
(`internal/forwarder/proxy/groups.go`) — they never leave the forwarder, so
a backend never sees ACH's internal shell-team names.

## 12. Which object_permission fields can GRANT (measured against LiteLLM v1.99.1, 2026-09-09)

Read from the v1.99.1 tree, prompted by a live incident: an admin granted an
MCP server to a shell team through the LiteLLM UI, the operator reverted
`mcp_servers` on the next reconcile, and the grant kept working anyway.

`mcp_tool_permissions` is a per-server map of allowed tool names, so it reads
as a NARROWING field. It is also a GRANT: a team's allowed-server set is

    expand_permission_list(mcp_servers)
    | legacy mcp_access_groups servers
    | expand_tool_permissions(mcp_tool_permissions).keys()      # ← the grant
    | team access_group_ids → access_mcp_server_ids

(`_team_granted_servers`, `_experimental/mcp_server/auth/user_api_key_auth_mcp.py`).
An entry there reaches its server even when `mcp_servers` is the empty deny-all
list, and `get_allowed_tools_for_server` then caps that server's tools to the
map's values — so a leftover entry both **widens** the server set past what the
Environment granted and **narrows** the tools of a server the access group
granted in full. Neither is visible in the UI's "MCP Servers / Access Groups"
panel. This is why the shell team now sends `mcp_tool_permissions = {}` and
`ShellTeamDrifted` treats any content as drift.

The other unmanaged fields, and why each is safe to leave alone at v1.99.1:

| field | grants? | why ACH leaves it |
|---|---|---|
| `mcp_toolsets` | key path only | absent from `_team_granted_servers` and from the team branch of `get_allowed_tools_for_server` — inert on a TEAM |
| `models` | no | no reader in the auth path; team model access is `team.models` (already sentinelled) + access-group `access_model_names` |
| `vector_stores` | yes, but | strict allow-list: `_object_permission_allows_vector_store` returns False on empty/null, so the empty default is already closed |
| `search_tools`, `mcp_tool_search_enabled` | no | no enforcement reader in the auth path |
| `blocked_tools` | no | deny-list — a hand-edit can only restrict |

Re-check this table on a LiteLLM upgrade: `models` and `search_tools` are
inert TODAY, not inert by design.

### Access-group grants are cached per replica for 600s

`get_access_object` caches the group under `access_group_id:<id>` with
`DEFAULT_ACCESS_GROUP_CACHE_TTL` (default **600**, `litellm/constants.py`).
`PUT /v1/access_group/{id}` re-caches only on the replica that served the
write, so with N replicas an Environment's new grant is live on one pod and
absent on the others until their own TTL expires. Symptom: the operator
reports `AccessGroupSynced=True`, the group row is correct, and a share of
requests still 403 for up to ten minutes. It is cache, not the permission
model — do not go looking for a mirror bug. Deployments should pin the TTL
down (ackstorm prod runs `DEFAULT_ACCESS_GROUP_CACHE_TTL=60`).

## 14. EK effective states — what LiteLLM sees vs what ACH enforces

The console EK state model (unified-console-spec §7.1) adds two ACH-only
mechanisms — manual suspension and optional expiry — on top of the existing
revoke. None of the three new states below are anything LiteLLM knows about:
the backing LiteLLM virtual key is untouched by a suspend, a resume, or an
expiry — only ACH's own `environment_keys.status`/`expires_at` and the
resolver cache move.

| UI state | API value | Meaning | Recovery |
|---|---|---|---|
| Active | `active` | Enabled, unexpired, not revoked, and owner has Environment access. | None required. |
| Suspended | `suspended` | Manually disabled by the owner. | Explicit resume, subject to current access and validity. |
| Expired | `expired` | Optional expiration time has been reached. | Create a new credential; expiry is not editable in v1. |
| Invalid | `invalid` | Owner no longer has authorization for the Environment, or the identity provider refused the owner (`idp_refusals`). | Automatically usable when access returns, unless another condition prevents it; an IdP refusal clears at the owner's next login. |
| Revoked | `revoked` | Permanently withdrawn. | Cannot be recovered; create a new credential. |

Effective-state priority: **Revoked → Expired → Suspended → Invalid → Active.**
Persisted: `status ∈ {active, suspended, revoked}` + nullable `expires_at`
(migration `000022_ek_state`). `expired` and `invalid` are derived, never
written — `expired` from `expires_at` against the clock, `invalid` from the
same `authorizedTeams ∩ TeamsResolver(owner_email)` rule pk_ traffic already
runs (D-30).

**ACH-only, LiteLLM untouched:**
- Suspend/resume flips `status` and `DEL`s the resolver cache entry; no
  `POST /key/block` or `/key/update` is ever sent to LiteLLM. The backing key
  keeps answering LiteLLM's own admin/UI reads throughout — only ACH's
  resolver refuses it.
- `expires_at` is enforced by ACH alone: no LiteLLM `Duration`/`duration` is
  ever set on an `ek_` (this repo's long-standing §10 decision that an `ek_`
  has no LiteLLM-side expiry — the optional console expiry sits entirely on
  top of that, in ACH's own cache-hit and resolve-time checks).
- `invalid` never mutates the row: when access returns, the SAME key
  authorizes again on the next TeamsResolver cache refresh — no re-mint.
- No admin bypass: the caller-scoped list (`GET /platform/keys`) and resume
  (`POST .../resume`) both derive the verdict from the key OWNER's actual
  Environment membership — an admin caller's own `ek_` is never treated as
  having access it does not have.

---

## 15. Budgets live on tags (measured 2026-09-22, kind cluster, LiteLLM as shipped in `test/e2e/cluster/01-base`)

These were **measured, not derived**. Do NOT re-litigate them; do re-measure
if a LiteLLM upgrade lands.

Everything here was measured on an **unlicensed** LiteLLM (the e2e values
carry no `LITELLM_LICENSE`): tag budgets are NOT Enterprise-gated. What is
Enterprise-gated is the **key object's** `tags` field at `/key/generate`
(403 "only available for LiteLLM Enterprise users: tags"), which ACH never
sends — a different surface from the `x-litellm-tags` request header and the
`/tag/*` + `/budget/*` APIs this section describes.

Measured on ach lite (compose), 2026-12-12, v1.108.1: unlicensed, a `key:`
ceiling of 0 served one call (priced 1.35e-05 by the `mock_response` model)
and refused the next, 3 s later, with 422 naming the tag, while the same
owner's uncapped `ek_` kept answering 200; an `environment:` ceiling of 0
added in the resources folder refused that key too within 10 s
(`test/e2e/lite`).

### Why tags and not teams or users

| Fact | Evidence |
|---|---|
| A LiteLLM **user object**'s `max_budget` is **not enforced** for keys that belong to a team (neither `pk_` nor `ek_`), even with `spend > max_budget`. | 200 throughout |
| A **team** `max_budget` and a **team-member** `max_budget_in_team` DO cap keys minted into that team. Not used: tags cover the same ground and also cross Environments. | refusal measured on both |

ACH therefore writes **no `max_budget` onto any LiteLLM team or user
object**. Teams stay pure scoping (deny-all shells + access groups).

### The ACH tag namespaces

| Tag | Caps | Written by |
|---|---|---|
| `user:<normalized email>` | the person's whole footprint — their `pk_` AND every `ek_` they own, across Environments | platform-api — `provisionUser` SEEDS it at login from `platformApi.userDefaults` (`ACH_USER_MAX_BUDGET` / `ACH_USER_BUDGET_DURATION`) **only while the tag has no budget**; an admin retunes it with `PATCH /platform/admin/users/{email}/budget` |
| `team:<alias>` | the POOLED spend of everyone whose **primary team** it is, their `pk_` AND every `ek_` they own | platform-api — `PATCH /platform/admin/teams/{alias}/budget` |
| `environment:<name>` | the POOLED spend of every `ek_` issued for that Environment, all owners together | the operator, from `Environment.spec.budget` (condition `BudgetSynced`) |
| `organization` | every ACH caller together, only when configured | the operator, from `ACH_ORGANIZATION_MAX_BUDGET` (Helm `organizationBudget`) |
| `key:<ACH key id>` | one `ek_` on its own | platform-api — `POST /platform/keys {budget}` at create, `PATCH /platform/keys/{id}/budget` later |

**One primary team per person.** A person's spend goes to exactly one
`team:` tag, so a team's ceiling is the sum of its people and nobody is
counted twice. The forwarder picks it per request (cached, see
`references/services/forwarder.md`): the alias an admin fixed in the LiteLLM
user's metadata key `ach_primary_team` while the person belongs to that team
(`PATCH /platform/admin/users/{email}/primary-team`), else the first team of
`platformApi.teams.departments` they belong to, else the first team they
joined. Shell teams never count; a person with no team gets no `team:` tag.

Measured on the LiteLLM user object (compose, 2026-12-13, v1.108.1,
unlicensed), which is what makes that rule computable:

- `GET /user/info` → `user_info.teams` is the list of team ids **in join
  order** (leaving removes, rejoining appends last). The sibling top-level
  `teams` array of team objects comes in another order (sorted by alias).
  `GET /user/list` returns the same `teams` and `metadata` per user.
- `POST /user/update {user_id, metadata}` **replaces** the whole metadata
  object; `metadata: {}` changes nothing, so a key is cleared by writing an
  empty value, never by removing it. An update without `metadata` leaves it.
  LiteLLM writes nothing of its own there (a new user's is `{}`).
- A user's own virtual key gets 401 on `/user/update` and can read its own
  `/user/info`.

**The chart default is a seed, not a per-login reassertion.**
`provisionUser` reads `/tag/info` first and writes `platformApi.userDefaults`
only when the tag carries no budget object — so an admin's
`PATCH /platform/admin/users/{email}/budget` survives every later login. Two
consequences: one extra `/tag/info` per login (logins are rare; the upsert
already costs three calls), and **changing the chart default no longer
retunes anyone already seeded** — that is the admin route's job. Both shapes
of "no budget" seed: no tag at all (`TagInfo` → nil) and the budgetless row
LiteLLM auto-creates from traffic. A failed `/tag/info` fails the login: it
cannot tell "unbudgeted" from "already budgeted", and either guess is worse
(seed and you clobber an admin's ceiling; skip and a new user is uncapped).

**A never-logged-in user is a legitimate target.** `UpsertTagBudget` creates
the budget object and binds the tag whether or not LiteLLM already knows the
name — and since LiteLLM auto-creates budgetless tag rows from traffic, a
tag's presence says nothing about whether the person exists. The admin route
therefore never probes for the user: pre-setting a ceiling is the only way to
cap someone from their first request.

The forwarder stamps them on EVERY authenticated request, in that order, via
`x-litellm-tags` (`internal/forwarder/proxy/tags.go`). A `pk_` carries only
`user:`; a request with no ACH identity carries none.

**Client body tags are stripped (review #5).** LiteLLM merges body `tags`,
`metadata.tags` and `litellm_metadata.tags` with the header and checks/charges
every tag's budget, and its `reject_clientside_metadata_tags` covers only
`metadata.tags`. Left alone, a caller could write `"tags":["user:victim@corp"]`
and bill someone else. The `/v1`, `/gemini` and `/a2a` handlers
(`internal/forwarder/proxy/bodytags.go`) therefore read each
request body once (32 MiB cap, else 413
`request_too_large`) and drop those three keys (on `/a2a` also inside the
JSON-RPC `params` object, since LiteLLM's A2A handler lifts params.* to the
top level); untouched bodies are forwarded
byte-identical, and responses still stream. It fails closed because LiteLLM's
body parser is more lenient than Go's: every non-form body is scanned as JSON
regardless of Content-Type (a string-valued `metadata` is parsed and
re-encoded as an object), an unparseable non-empty body (e.g. `NaN`) is 400
`invalid_request`, and a multipart/urlencoded form with a `tags`, `metadata`
or `litellm_metadata` field is 400 `client_tags_not_allowed`. Wherever Go and
Starlette/python-multipart could read the same bytes differently (Content-Type
classified LiteLLM's way, non-object JSON, unparseable string metadata, several
or odd Content-Disposition headers, zero-part or truncated multipart) the answer
is 400 `invalid_request`.

### Enforcement

| Fact | Evidence |
|---|---|
| A tag budget is a **budget object**: `LiteLLM_TagTable.budget_id` → `LiteLLM_BudgetTable {max_budget, budget_duration, budget_reset_at, soft_budget, tpm_limit, rpm_limit, max_parallel_requests}`. `/tag/info` returns it nested as `litellm_budget_table`. | `SELECT tag_name, budget_id FROM "LiteLLM_TagTable"` → non-null FK; `/tag/info` body |
| Tags stamped via the `x-litellm-tags` header are enforced on `/v1/chat/completions`, the Gemini-compatible `/v1beta/models/<m>:generateContent`, the `/gemini` passthrough, and `/mcp/<server>` tools/call. | 422 on all four with a tag over budget |
| Enforcement runs **before** the upstream call (a `/gemini` passthrough that would 500 upstream is still refused). | refusal vs 500 baseline |
| Several tags on one request are enforced **independently and in parallel**; the first tag whose spend exceeds its budget blocks, with **no hierarchy**. Raising that tag's budget unblocks; the next tag to cross then blocks. | user=10/env=0.6/key=1.1, cost 0.25/call: blocked at 0.75 by `environment:`; env→5 unblocks; blocked again at 1.25 by `key:`; user→0.1 blocks immediately |
| The comparison is `spend > max_budget` (**post-paid**): the request that crosses the line is served, the NEXT one is refused. | measured |
| The refusal is **HTTP 422** with no `Retry-After`. `/v1`, `/gemini` and `/a2a` answer `{"error":{"message":"Budget has been exceeded! Tag=<tag> Current cost: <x>, Max budget: <y>","type":"budget_exceeded","param":null,"code":"422"}}`, OpenAI-shaped even on `/v1/messages` and `/gemini`; `/mcp/<server>` tools/call answers `{"detail":"Budget has been exceeded! …"}`. `/mcp` initialize and tools/list, `/v1/models` and `/v2/model/info` stay 200. The forwarder passes all of it through unchanged. | measured through the forwarder, v1.108.1 |
| ACH keeps LiteLLM's 422 default; `litellm_settings.budget_exceeded_status_code: 429` would change every route above and `exception_status`, never `exception_class` (`BudgetExceededError` either way). An exhausted budget is not transient: on 429 Claude Code, OpenCode, Gemini CLI and pi retry for 16 s to 3.7 min and Codex drops the budget message; on 422 all five stop within seconds and show it. | measured 2026-11-06, v1.108.1 |
| Budget changes take effect in ≈10 s (cache) on an idle proxy, no key or team touch needed. A **raised** ceiling took **longer than 30 s** to start serving again on the e2e box — allow ~2 min before calling an unblock broken. | measured |
| Enforcement compares the cache counter `spend:tag:<name>`, falling back to `LiteLLM_TagTable.spend` (`auth_checks._tag_max_budget_check`). That column IS the tag's current-cycle spend: every booked request increments it, and the reset job zeroes it (and the counter) at `budget_reset_at`. A hand-edited column changes nothing while the counter is warm. `LiteLLM_DailyTagSpend` holds the same spend as per-UTC-day history. *(Corrected 2026-10-27: this row used to say the column was NOT the counter.)* | forced `TagTable.spend` had no effect (counter warm); 4 costed calls at 0.25 → `TagTable.spend` 1 and `DailyTagSpend` 1, 4 requests (kind, v1.99.1) |
| **`/tag/info` carries no spend at all** — the handler builds each entry without the key (`created_at`, `created_by`, `description`, `litellm_budget_table`, `model_info`, `models`, `name`, `updated_at`), and neither does `/tag/list`. A tag's spend is readable only from `GET /tag/daily/activity?tags=<name>&start_date=&end_date=` (whole UTC days, inclusive; `metadata.total_spend` covers ONE page, so page through `has_more`). | key list before and after traffic (kind, v1.99.1); production returned `"spend": null` |
| `budget_reset_at` sits on a **calendar grid** (`duration_parser.get_next_standardized_reset_time`, in LiteLLM's configured timezone): `1d` the next midnight, `7d` the next Monday, **`30d` the 1st of next month**, other `Nd` N days on, `Nmo` N months on, `h`/`m`/`s` that many units on. So a `30d` cycle is a calendar month, not 30 days. | a `30d` budget created 2026-10-27 → `budget_reset_at` `2026-11-01T00:00:00Z` (kind, UTC); production (Europe/Madrid) → `2026-10-31T23:00:00Z` |
| MCP calls can carry cost: register the server with `mcp_info.mcp_server_cost_info.default_cost_per_query` (or `tool_name_to_cost_per_query`) and each `tools/call` books that amount to key + tag spend. Without it an MCP call costs 0 and consumes no budget. `PUT /v1/mcp/server` updates a registration **in place** (same `server_id`), so pricing an existing server does not disturb an access group that binds it by id. | key spend 0.5 after 2 calls at 0.25 |
| **On the e2e cluster a costed MCP server is the ONLY priced path.** `ach-mock` answers every completion with `usage {0,0,0}`, so `/v1` traffic books spend **0** however much you send — `LiteLLM_DailyTagSpend` showed 86 api_requests at spend 0 — and `spend > max_budget` is then false even against a ceiling of 0. A budget test that drives `demo-model` can never go 429. | `select tag, spend, api_requests from "LiteLLM_DailyTagSpend"` |
| `max_budget: 0` is storable and bindable — `/budget/new` returns `max_budget: 0.0` and `/tag/info` reports it on the bound tag. 0 is a real "refuse everything once any spend lands" ceiling, not a synonym for unset. | measured |
| LiteLLM's `x-litellm-api-key` header requires the `Bearer ` prefix on `/mcp` (the forwarder already does this, `proxy.go`). | 401 "Malformed API Key" without it |

### Writing a budget: the friendly-id upsert (`internal/litellm/tags.go`)

Every ACH budget object uses **the tag name as its `budget_id`**
(`user:<email>`, `environment:<env>`, `key:<id>`) so `/budget/list` is
legible instead of a wall of uuids.

| Probe | Result |
|---|---|
| `POST /budget/new {"budget_id":"user:probe@kilgore.trout", "max_budget":5, "budget_duration":"30d"}` | accepted — `:` and `@` are legal in a `budget_id` |
| `POST /budget/new` on an existing id | HTTP **400** `{"detail":{"error":"Budget with id 'X' already exists."}}` |
| `POST /budget/update {"budget_id":"<missing>"}` | HTTP **200**, body `null` — a silent no-op. **New-first is mandatory**; update-first would quietly do nothing. |
| `POST /tag/new {"name":N,"budget_id":N}` | binds; `/tag/info` then reports `litellm_budget_table.budget_id == N` |
| `POST /tag/update {"name":N,"budget_id":N}` | HTTP **500** — `BudgetNewRequest() got multiple values` when the budget exists, `Foreign key constraint failed on LiteLLM_TagTable_budget_id` when it does not. **An existing tag can NEVER be re-bound to a budget object.** |
| `POST /tag/update {"name":N,"max_budget":9}` (inline) | succeeds and mints a **uuid** budget — the path ACH deliberately does NOT take |
| `POST /tag/info` on a tag LiteLLM does not know | HTTP **500** with `{"detail":"404: Tags not found: ['<tag>']"}` — **not** a 200 with an empty map. The handler's 404 is re-wrapped as a 500, so neither the status nor an error string that excludes the body carries the 404: the body is the only signal (`internal/litellm.tagAbsent`). Reading this as an outage breaks `UpsertTagBudget` for **every** tag that does not exist yet — which is every tag the first time ACH budgets it. |
| `POST /budget/update` without `budget_duration`, on a budget of `30d` (2026-12-13, prod) | 200, and the budget keeps `30d`: a field left out is not touched. With `"budget_duration": null` it answers 200 and both `budget_duration` and `budget_reset_at` become null; `"30d"` again restores the same reset date. `UpsertTagBudget` therefore always sends the period: the caller's; when the caller names none, the one the budget has, or `30d` (`DefaultBudgetDuration`) on a new budget; and `null` for `none` (`NoBudgetReset`) or to keep a budget that has no period |
| `POST /tag/delete {"name":N}` | deletes the tag row only; a linked budget row is **orphaned** — always pair it with `POST /budget/delete` |
| `POST /budget/delete {"id":N}` | deletes it; a repeat returns `null` with no error (idempotent) |

**Tags auto-create from traffic, budgetless.** LiteLLM writes a tag row the
first time a name appears in `x-litellm-tags` (description *"This is just a
spend tag that was passed dynamically in a request. It does not control any
LLM models."*). So "the tag already exists without our budget" is the NORMAL
case, not an edge case. Because `/tag/update` cannot bind a budget, such a
tag must be **deleted and recreated** to receive one — which
`UpsertTagBudget` does. The rebind recreates the tag row, so
`LiteLLM_TagTable.spend` restarts at 0; `LiteLLM_DailyTagSpend` (keyed by
tag name in its own table) keeps the history. The warm cache counter
`spend:tag:<name>` survives the rebind: a ceiling of 0 bound to a tag that
already had spend refused with a `Current cost` of every call since the tag
first appeared (7 calls, 9.45e-05; ach lite, v1.108.1, 2026-12-12). The
console counts
a tag's spend from its `created_at` at the earliest, so right after a rebind
it shows spend since the rebind only.

The resulting upsert, in order: `POST /tag/info` → return if already bound to
an identical ceiling → `POST /budget/update` alone if bound with a different
one → else `POST /budget/new` (fallback `POST /budget/update`) →
`POST /tag/delete` (only when the tag exists) → `POST /tag/new {name,
budget_id}`. Steady state is ONE read: the operator re-asserts every
Environment budget on each 5-minute resync, and the former write-first order
paid a `/budget/new` 400 + `/budget/update` per budgeted Environment per tick
(measured in prod 2026-10-20).

### Lifecycle

- **Environment delete** reaps `environment:<name>` AND its budget object,
  unconditionally — not gated on `spec.budget`, because the budgetless row
  LiteLLM auto-created from traffic must go too.
- **`ek_` revoke** reaps `key:<id>` and its budget object, best-effort: the
  credential is already dead, so a failed tag delete never fails the revoke.
  Both the owner-scoped (`DELETE /platform/keys/{id}`) and the admin routes go
  through `litellm.DeleteKeyBudget`. The operator's **orphan reaper** does
  NOT: it revokes LiteLLM keys it finds unmanaged, by LiteLLM key id, and has
  no ACH `key_id` to build the tag name from — a key reaped that way leaves
  its `key:<id>` tag and budget object behind. Harmless (nothing stamps that
  tag once the key is gone) but not tidy.
- **Dropping `spec.budget`** from a live Environment does NOT remove the
  ceiling — nothing deletes the tag until the Environment is deleted.
- Nothing reaps a `user:<email>` tag; a user's ceiling outlives their keys,
  which is the point of it.

### What the console shows

`GET /platform/console/stats` reports `budget` from the caller's OWN
`user:<email>` tag (`source: "tag"`), read with the MASTER client —
`/tag/info` is an admin route and the tag is ACH-owned metadata about the
caller, not a LiteLLM user read. `/tag/info` gives the ceiling and
`budget_reset_at` (served verbatim as `reset_at`), never the spend. The spend
(`budget.current`) is `GET /tag/daily/activity` for that tag, all pages, from
the start of the running cycle to today. The cycle start is one calendar step
before `budget_reset_at` (a month for `30d`), or `created_at` if that is later
or there is no resetting budget (`litellm.TagInfoEntry.SpendWindowStart`).
The start rounds to the nearest UTC-day bucket boundary, so the figure can be
off by up to 12 h of spend at the cycle's first day (never later than today's
bucket), and a sub-day budget (`1h`) still reads whole days. Exact would need LiteLLM
to expose `TagTable.spend`. Measured end to end on kind 2026-10-27: 4 forwarded
costed MCP calls at 0.25 → `budget.current` 1, `TagTable.spend` 1, and
`ach-cli whoami` `1.00 / 100.00 USD (30d)`. A failed `/tag/info` read degrades to
`source: "unknown"`; a failed spend read (or an unreadable cycle start) keeps
the ceiling and reports `budget.current` (bootstrap `spend`) as `null` —
never a fake 0, never a lost ceiling. Neither fails the response. `/stats`
runs its three reads (current window, prior window, budget) concurrently. The §10.4 `team_member`
source is gone: it was unreachable in ACH's topology.

## 16. `model_group_alias` in LiteLLM's reads (measured 2026-11-06, api.ackstorm.ai, `pk_` and `ek_`)

A LiteLLM `model_group_alias` routes requests and is listed per caller, but it
is not a deployment, so `/v2/model/info` has no row for it. Under the caller's
own key:

| Read | granted alias | alias not granted | target of a granted alias |
|---|---|---|---|
| `GET /v1/models` | listed | absent | absent |
| `GET /v2/model/info?model=<name>` | **200, no row** | **403** | **403** |
| `GET /v2/model/info` (no filter) | no row | no row | row |

`?model=<name>` is LiteLLM's own entitlement check: it answers 403 `team not
allowed to access model` unless the caller is granted that exact name, whether
or not the name exists. The 200 for a granted alias carries only rows
unrelated to the filter (the caller's `a2a/*` agents).

The caller is granted the alias, not its target. Rewriting `?model=` to the
target therefore always fails; the caps of an alias can only come from the
master-key view.

The unfiltered listing is not scoped to the caller's grants: a key with 5
models read 165 deployments, `litellm_params` included (`api_base`,
`vertex_project`, no `api_key`).

**Where LiteLLM declares aliases:** `GET /get/config/callbacks` carries
`router_settings.model_group_alias`, and `GET /router/settings` lists the field
among its `fields[]` descriptors. Both are proxy-admin only: a non-admin
virtual key gets 401, not 404.

**What ACH does with them.** The alias map only ever DESCRIBES a model, never
authorizes one. `litellm.CapsCache` holds it next to the deployments' caps, and
`litellm.DeploymentCaps` follows one hop to the target for every publisher:

| Publisher | Who says the caller may see the name |
|---|---|
| `GET /clients/opencode/config` | the caller's own `/model_group/info` |
| `POST /platform/hydrate` (`runtime.models[].limits`) | the Environment's projection |
| forwarder `GET /v2/model/info?model=<alias>` | LiteLLM's 200 on that same request |

An Environment may name an alias in `spec.runtime.models`
(`agent-slide-designer` names `ackstorm.smart` and is Available). On the
`/gemini` native route, where the model rides in the URL path, the forwarder
strips configured vendor prefixes instead: see
`forwarder.gemini.stripModelPrefixes` in CLAUDE.md.

## 17. Runtime groups: tags, not names (measured 2026-09-24, kind cluster)

`Environment.spec.runtime` takes LiteLLM access-group TAGS beside the
concrete names (mirrors alitellm-operator's `LiteLLMAccessGroup`):

| Field | LiteLLM tag | Who expands it |
|-------|-------------|----------------|
| `modelGroups` | `model_info.access_groups` | **LiteLLM**, at request time: the tag is unioned into the access group's `access_model_names` as-is, so a newly tagged model is callable at once. **The operator** also expands it every reconcile from the cached `LiteLLMSnapshot` into `runtime_models`, which is what hydrate, `/platform/hydrate/version` and the Environment views list; a tag change shows there within the snapshot refresh plus the next reconcile (up to ~10 min). |
| `mcpServerGroups` | `mcp_access_groups` | **The operator**, every reconcile, from the cached `LiteLLMSnapshot` (tag → names). `access_mcp_server_ids` takes IDs, and the forwarder precheck + hydrate read concrete names from `runtime_mcp_servers`, so the expanded names join that projection and the IDs join the access group. |
| `agentGroups` | `agent_access_groups` | The operator, as above. **Stock LiteLLM does not store `agent_access_groups` on an agent** (POST accepts it, GET returns none) — only a proxy with the ackstorm patch does; on stock LiteLLM the field grants nothing. |

- Measured: an `ek_` in an Environment with only `modelGroups: [e2e-grp]` got
  200 on a model tagged `e2e-grp` and 403 `team_model_access_denied` on an
  untagged one ("This team can only access models=['e2e-grp']") — LiteLLM
  expands a tag inside `access_model_names`.
- While an Environment has unresolved references, the reconcile writes only
  removals: teams and models shrink to existing ∩ desired, an unresolved team
  leaves `assigned_team_ids`, and an MCP server or agent id leaves only when
  LiteLLM lists it and the spec no longer wants it. An id LiteLLM does not
  list stays until the next full write. Nothing is added until every
  reference resolves.
- A tag matching nothing is ignored, not unresolved. A group member that
  vanished from the live list after the snapshot is dropped silently.
- `status.expandedRuntime` lists the names granted ONLY through a group.
- The operator never expands against a snapshot that has not refreshed yet
  (it requeues in 15s instead): expanding to empty would PUT a narrower
  access group — a revocation.
- **Security:** tagging a resource in LiteLLM grants it to every Environment
  naming the tag, with no CR change — within the 5-min snapshot refresh for
  MCP/agents, immediately for models.
