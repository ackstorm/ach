# Concepts

ACH decides which person or workload may use which models, tools and agent
context, and delivers that context into their coding tools. It sits between
your identity provider (through Dex) and LiteLLM.

## Environment

The central object. One Environment binds three things, reviewed together in
one pull request:

- **Runtime**: the models, MCP servers, A2A agents and guardrails its users
  may call, resolved against LiteLLM.
- **Context**: the plugins, skills, prompts, instructions and artifacts written into a
  user's workspace.
- **Access**: the LiteLLM teams (`authorizedTeams`) whose members may use it,
  and an optional spend ceiling (`budget`).

An Environment is `Available` once its content is fetched and its LiteLLM
access group is in sync.

## Credentials

| Term | What it is |
|------|------------|
| Login | `ach-cli login` signs you in through your company's identity provider. Your tools then act as you. |
| Personal key (`pk_`) | The key behind your login. ACH manages it; you rarely see it. |
| Environment key (`ek_`) | A key for one Environment, for an agent, a CI job or a script. Created with `ach-cli keys create <environment>`, shown once. It can expire, be suspended, resumed and revoked. |
| Key exchange | A pod trades its Kubernetes ServiceAccount token for a short-lived token acting for one Environment. No key is stored in the pod. |
| KeyGrant | The resource an admin writes to allow a key exchange: which ServiceAccount may act as which person in which Environment. |

When your identity provider refuses you (for example, you left the company),
your login and every Environment key you own stop working, within about an hour.
This depends on the Dex version and connector, and does not happen with SAML:
[When someone leaves](../platform/configure-sso.md#when-someone-leaves).

## Content

| Kind | What it is |
|------|------------|
| Plugin | A Claude Code-style plugin (commands, skills, agents, hooks, MCP config). |
| PluginMarketplace | A repository of plugins, listed by its `marketplace.json`. |
| Skill | One agent skill: a directory with a `SKILL.md`. |
| SkillMarketplace | A repository of skills, discovered by its directory layout. |
| Prompt | One prompt file, served to whoever names it (an agent's system prompt). |
| Instruction | One Markdown text the tool always loads. |
| Artifact | Any other file or directory delivered to the workspace. |

Each object, a marketplace included, can carry a `description`: one or two
sentences saying what it is for. `ach-cli search`, `ach-cli environment
describe` and the console show it. An item from a marketplace shows its
marketplace's.

Content comes from GitHub, GitLab, Bitbucket, S3, Google Cloud Storage or
HTTP, and is refreshed on an interval.

## Delivery

`ach-cli environment install <environment>` writes an Environment's content and
MCP configuration into Antigravity, Claude Code, Codex, OpenCode or Pi. It
records what it wrote, keeps your local edits, and `environment uninstall`
removes exactly what it installed.

## Runtime access

| Term | What it is |
|------|------------|
| Forwarder | The ACH endpoint your tools call for models (`/v1`, `/gemini`), MCP servers (`/mcp/<name>`) and A2A agents (`/a2a/<name>`, or as an MCP server at `/a2a/<name>/mcp`). It checks your credential and passes the request to LiteLLM. When the administrator turns it on, it also relays Claude Code and Codex usage metrics (`/otel/v1/metrics`) to a metrics backend with your identity on them. |
| BackendIdentityPolicy | Tells the forwarder to send an MCP server or A2A agent a short-lived token naming the caller. Without one, the backend receives no identity. |
| BackendQuota | Caps the calls an MCP server or A2A agent accepts from people with an ACH key, per person, per team and in total, each per day, week or month. Past a limit, the forwarder answers 429. |
| Shell team | A LiteLLM team that allows nothing by itself. Each key lives in one, so it reaches only what its Environments grant. |
| LiteLLMConnection | How ACH reaches LiteLLM and where its master key is. |

## Which controls apply

It depends on how the request gets in:

| Control | Signed in as yourself | Environment key (`ek_`) | Tool with its own model login |
|---------|-----------------------|-------------------------|-------------------------------|
| What can be called | Everything in every Environment your teams may use | Only what its Environment holds | MCP servers and agents as when signed in; its models are not ACH's |
| Person, team and organization budgets | Yes | Yes | MCP and agent calls only |
| The Environment's `budget` | No | Yes | No |
| The key's own budget and expiry | No | Yes | No |
| The Environment's `guardrails` | No | Yes | No |
| Guardrails LiteLLM runs on every request | Yes | Yes | MCP and agent calls only |
| `BackendQuota` call limits | Yes | Yes | Yes |
| Usage and cost recorded | Yes | Yes | MCP and agent calls only |

The last column is what a tool does by default: ACH gives it MCP servers and
agents through your sign-in, and its model requests go straight to the
provider. `--models` sends them through ACH
([Sign in from your tools](../using/sign-in-from-tools.md)). To hold people to
an Environment's budget or guardrails, have them use a key of that
Environment.

## Budgets

Four ceilings apply independently: per person (covering their login and every
Environment key they own), per team, per Environment, and per Environment key
(set by the key's owner; a key from a ServiceAccount token exchange has none,
so its Environment's budget caps it). A person's spend counts toward one team,
their primary team: the one an admin fixed for them, else the first of the
platform's department teams they belong to, else the first team they joined.
LiteLLM enforces the ceilings; the request that crosses one is served and the
next one is refused, with an error naming the crossed ceiling's tag:
`user:<email>`, `team:<alias>`, `environment:<name>` or `key:<id>`.
