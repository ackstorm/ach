# Environment

An Environment bundles what a set of LiteLLM teams may use (runtime) and what gets
installed into their agent tool (context). Short name: `env`.

## Full example

```yaml
# Backend developers: library docs over MCP, the shared model tiers, and the
# review plugin from the internal marketplace. Read-only tools only.
apiVersion: ach.ackstorm.ai/v1alpha1
kind: Environment
metadata:
  name: dev-backend
spec:
  description: |
    Backend dev: library docs (Context7), code-review plugin, PDF skill.
  notice: "Re-run ach-cli environment install after the weekly plugin update."
  authorizedTeams:
    - backend
    - platform
  runtime:
    models:
      - my-org.smart
      - my-org.fast
    modelGroups:
      - anthropic            # every model LiteLLM tags `anthropic`, now and later
    mcpServers:
      - mcp-context7
    mcpServerGroups: []
    a2aAgents: []
    agentGroups: []
    guardrails: []           # non-empty needs a LiteLLM Enterprise licence
  context:
    plugins:
      - code-review@my-org-plugins   # from PluginMarketplace my-org-plugins
      - caveman                      # standalone Plugin CR
    skills:
      - pdf@anthropic-skills         # from SkillMarketplace anthropic-skills
      - finops-audit                 # standalone Skill CR
    prompts:
      - backend-system-prompt        # Prompt CR
    instructions:
      - backend-conventions          # Instruction CR
    artifacts:
      - service-templates            # Artifact CR
  budget:
    maxBudget: 200          # USD, pooled across every ek- key of this Environment
    budgetDuration: 30d
```

## Fields

| Field | Required | Meaning |
|-------|----------|---------|
| `spec.authorizedTeams` | yes, >= 1 | LiteLLM team **aliases** whose members may use the Environment |
| `spec.runtime` | no (defaults `{}`) | What LiteLLM lets callers reach |
| `spec.context` | no (defaults `{}`) | What `ach-cli` installs |
| `spec.description` | no, <= 2048 chars | Catalog text shown by `ach-cli environment list` (truncated) and `environment describe` |
| `spec.notice` | no, <= 2048 chars | Shown only after `ach-cli environment install`; operational reminders |
| `spec.budget.maxBudget` | when `budget` is set, >= 0 | Spend ceiling in USD |
| `spec.budget.budgetDuration` | no | Reset window, e.g. `30d` or `7d`; defaults to `30d`, `none` means it never resets |

Every list field defaults to `[]`, so omit what you do not use. An empty Environment
with only `authorizedTeams` is valid.

### runtime

| Field | Holds | Resolution |
|-------|-------|------------|
| `models` | LiteLLM `model_name` values | Exact string match. Provider-prefixed names (`openai/gpt-4o`) are allowed |
| `modelGroups` | LiteLLM model access-group tags (`model_info.access_groups`) | Passed to LiteLLM as-is, which grants the tagged models at request time. The operator also expands them every reconcile so `ach-cli` and the console list them; extras show in `status.expandedRuntime.models`. No need to repeat a group's models under `models` |
| `mcpServers` | LiteLLM MCP `server_name` values | Must exist in LiteLLM. No `/` allowed: the name is the `/mcp/<name>` route |
| `mcpServerGroups` | MCP access-group tags (`mcp_access_groups`) | The operator expands them every reconcile; extras show in `status.expandedRuntime.mcpServers` |
| `a2aAgents` | LiteLLM A2A agent names | Must exist in LiteLLM. Same no-`/` rule as MCP |
| `agentGroups` | Agent access-group tags | Expanded like MCP groups, but stock LiteLLM does not store agent tags, so on a stock proxy this grants nothing |
| `guardrails` | LiteLLM `guardrail_name` values | Max 50, entries unique. See below |

A group tag that matches nothing is ignored, not an error. Tags widen automatically:
tagging a new model or server in LiteLLM grants it to every Environment naming the tag,
with no Git change (MCP and agents within the operator's 5-minute LiteLLM snapshot,
models immediately). Prefer explicit names when you need the Git history to be the
record of who can reach what.

An explicit name LiteLLM does not have yet leaves `ExecutionResourcesResolved=False`
until the operator sees it: within about a minute of it appearing in LiteLLM when
the Environment turned unresolved less than 10 minutes before, else within about
5 minutes.

A LiteLLM `model_group_alias` is not a model in LiteLLM's catalog. Listing an alias in
`models` works for inference but leaves `ExecutionResourcesResolved=False` forever, so
the Environment never reports `Available`. List the real model name instead.

### Guardrails

`guardrails` attaches LiteLLM guardrails to the Environment's `ek-` traffic. Know four
things before adding a name:

- **It requires a LiteLLM Enterprise licence.** Unlicensed, a non-empty list 403s when
  the operator writes it (`AccessGroupSynced=False`, the Environment never goes
  Available, new `ek-` keys cannot be minted) and again on every request those keys
  make. Empty is always safe.
- **Global `default_on` guardrails already run everywhere** with no licence and no ACH
  config. `ach-cli admin list guardrails` shows DEFAULT-ON; naming one here changes
  nothing except exposing you to the licence gate.
- **Coverage is `ek-` keys only.** People using their personal login reach the same
  models through the access group, which carries no guardrails.
- **Mode matters.** A `pre_call`/`post_call` guardrail inspects LLM completions, not
  `/mcp` traffic; MCP needs `pre_mcp_call` or `during_mcp_call`. The admin list shows
  each guardrail's MODE.

An unknown guardrail name is a fail-open hole in LiteLLM, so ACH reports it as
unresolved and blocks new `ek-` minting until you fix the name. Existing keys, installs
and traffic keep working, unprotected.

### context

| Field | Bare `name` resolves to | `name@marketplace` resolves to |
|-------|------------------------|-------------------------------|
| `plugins` | a `Plugin` CR | that `PluginMarketplace`'s plugin |
| `skills` | a `Skill` CR | that `SkillMarketplace`'s skill |
| `prompts` | a `Prompt` CR | (not supported) |
| `instructions` | an `Instruction` CR | (not supported) |
| `artifacts` | an `Artifact` CR | (not supported) |

Names may not contain `/`, `\`, `?`, `#`, `%` or whitespace. All referenced CRs must
live in the ACH namespace. A plugin, skill, prompt or instruction must not only exist but have content
fetched at least once; until then it is listed in `status.unresolvedContextPlugins` /
`status.unresolvedContextSkills` / `status.unresolvedContextPrompts` / `status.unresolvedContextInstructions` and the Environment stays not Available.

### authorizedTeams

Team aliases, as LiteLLM stores them (`ach-cli admin list teams`). ACH never creates
these teams: create them in LiteLLM (or let the chart's login enrolment add users to
them) first. An alias LiteLLM does not know makes `AccessGroupSynced=False` with
`UnresolvedReferences`, and that team loses access to the Environment until the alias
resolves.

What happens behind it, so you can reason about access:

- The operator writes one LiteLLM access group `ach-env-<environment>` holding the
  runtime grants, bound to every authorized team.
- It also creates a deny-all shell team `ach-env-<environment>`. Every `ek-` key for this
  Environment is minted into that shell team, which is what caps the key to this
  Environment only.
- A person's own login key lives in a per-user shell team; the operator attaches it to
  the access group of every Environment whose authorized teams the person belongs to.
  One person therefore reaches the union of all their Environments.

An install scopes what a client loads; `authorizedTeams` is the actual access control.

### budget

`budget` caps the **pooled** spend of every `ek-` key issued for this Environment, all
owners together. ACH writes it onto the LiteLLM tag `environment:<name>`, which the
forwarder stamps on each `ek-` request. It is independent of the per-user and per-key
ceilings: whichever is crossed first refuses the request (HTTP 422). It does not cap
people using their personal login.

- Enforcement is post-paid: the request that crosses the line is served, the next one
  is refused.
- `budgetDuration` follows LiteLLM's calendar grid: `30d` resets on the 1st of the
  month, `7d` on Monday, `1d` at midnight.
- Removing `spec.budget` from a live Environment does not remove the ceiling; it stays
  until the Environment is deleted. To lift it, set a high `maxBudget` instead.
- Without `budget`, no `BudgetSynced` condition is published at all.

## Status

| Condition | True means | Common False reasons |
|-----------|-----------|----------------------|
| `ExecutionResourcesResolved` | Every runtime name exists in LiteLLM and every plugin/skill has content | `ResourceUnresolved` (message lists counts and names) |
| `AccessGroupSynced` | The LiteLLM access group and shell team match the spec | `UnresolvedReferences` (removals still apply, nothing is added), `ShellTeamFailed`, `AccessGroupCreateFailed`, `AccessGroupUpdateFailed`, `ResolveFailed`, `MirrorUnconverged` |
| `Available` | Both of the above are True | `SubConditionsNotReady`, `PendingSubConditions` |
| `BudgetSynced` | The `environment:<name>` tag carries the budget | `TagWriteFailed` |

Useful status fields: `status.unresolvedRuntime.{models,mcpServers,a2aAgents,guardrails}`,
`status.unresolvedContextPlugins`, `status.unresolvedContextSkills`,
`status.unresolvedContextPrompts`, `status.unresolvedContextInstructions`,
`status.expandedRuntime.{models,mcpServers,a2aAgents}` (granted only through a group).

What each condition blocks:

- `AccessGroupSynced=False` blocks minting **new** `ek-` keys (503 `not_ready`). Existing
  keys, installs and forwarded traffic keep working on the last good grants.
- `ExecutionResourcesResolved=False` only drops `Available`; LiteLLM gets the grants
  anyway.

## Patterns

- **Layers, named by prefix.** The name says who uses an Environment and where it is
  installed:
  - a baseline everyone gets (`authorizedTeams: [default]`), installed globally;
  - `team-<dept>`, installed globally by that team: its instructions and generic skills.
    Keep MCP servers out of it, or they load in every member's session;
  - `tools-<what>`: one system or data source (a cloud, mail, chat, search, the web) with
    its MCP servers, skills and A2A agents together, installed where it is used: the
    project folders that need it, or globally for one used in every project. An add-on
    to a system is a suffix on the same name (`-ro`, `-rw`, `-admin`), not a new prefix;
  - `extras-<what>`, opt-in and installed globally: ways of working that reach no system
    (commands, voice);
  - `grants-<what>`: access only, never installed;
  - `agents-<name>`: one per service agent (below).

  Grants are a union, so a layer lists only what it adds to the baseline: models the
  baseline grants are not repeated in `tools-*`. An Environment that a key is scoped to
  (`agents-<name>`, automations) lists every model its key needs.
- **Read-only vs read-write.** Keep `-ro` and `-rw` MCP servers in separate
  Environments and authorize the write one to fewer teams.
- **One Environment per service agent.** An automated agent gets its own Environment,
  its own team, a `budget`, and one `ek-` key; revoking it never touches people.
- **One file per Environment**, named after it, in a folder named after its prefix: any
  Environment is found from its name. A comment above each says who it is for and why.
