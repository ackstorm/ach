---
name: ach-cli
description: "Work with this organization's AI platform (ACH) through the ach-cli command line. Use whenever the user mentions ACH, ach-cli, an Environment, an environment key (ek-), or wants to sign in, list, search, describe, install (also called hydrate), clone, launch a tool on, update or uninstall Environments (globally or into a folder), lay out a workspace per Environment, share a setup with a teammate, look up a contact or use an organization tool when its MCP server is missing locally, find and call MCP tools or A2A agents from the shell, sign in to or troubleshoot an MCP server that came from ACH, create, list, suspend, cap or revoke a key for an agent, CI job or script, set up Antigravity, Claude Code, Codex, OpenCode or pi against the platform, or install a plugin or skill straight from a git repo with ach-cli local. Also use for ach-cli errors and exit codes, even if the user does not name the tool."
---

# ACH from the command line

ACH is the organization's gateway for models, MCP servers, A2A agents, skills and
plugins. `ach-cli` is its user CLI: it signs the user in, shows the Environments they
may use, and installs an Environment into an agent tool. Older guides say "hydrate" for
install: `environment hydrate` is the same command, and the only name in an `ach-cli` before
1.6.0 (`ach-cli upgrade`).

Never ask for, print, paste or commit a key or token. A key is shown once, on the
user's own terminal, and stays there.
Never run `ach-cli token` in the conversation or open `~/.config/ach/config.yaml`: both show
credentials. `ach-cli whoami` shows the URL and the sign-in. If a sign-in is missing, ask the user.

Commands that wait for a browser (`ach-cli login`, `ach-cli mcp login`) hang the session in the
foreground. Never run them directly: [login](references/login.md) and
[mcp](references/mcp.md) have the background recipe.

## Where ACH is

`ach-cli` already knows the platform URL once the user has signed in: it is saved in
the active profile (`~/.config/ach/config.yaml`). `ach-cli whoami` prints it. If no
profile exists yet, take the URL from the `ACH_URL` environment variable (`ach-cli
login` reads it on its own), or ask the user for it. Never guess a URL.

## Tools and agents from any repository

When a user asks for a lookup and the server is missing from the session, run
`ach-cli search <words...>`. For a contact lookup, try `ach-cli search zoho contacts`.
Use one or two keywords: every word must match. It finds tools (`mcp-tool`), servers (`mcp`),
agents (`a2a`), skills, plugins, models and more; `--kind mcp-tool,a2a` keeps only those.
Run `ach-cli mcp describe <server>` to read the server's instructions and each tool's required parameters, then
`ach-cli mcp describe <server.tool>` for the tool's description and parameters before calling
it. Pass only those parameters to `ach-cli mcp call <server.tool>` inline or from a file with
`- < args.json`. It prints what the tool returned; with `-o json`, read `.output`. A failure
prints the error on stderr and exits 1. These commands use the active ACH credential from any directory.
They work without a local server, an installed Environment or an edit to the repo.
When you use them because the session lacks the server, say so in one line. An agent or script you
deliver that relies on `ach-cli` needs each user's own sign-in: say that too.
See [MCP tools and A2A agents](references/mcp.md).

An A2A agent is called, not installed: find it with `ach-cli a2a list` (or `ach-cli search
<words...>`, kind `a2a`) and call it with `ach-cli a2a call <agent> '<message>'`. Never
install an Environment just to call an agent.
A call can take several minutes: run it in the background with a time limit (`timeout 900`)
and tell the user. Its stderr shows the agent's progress (`[02:05] Still working...`); the
reply comes on stdout when it ends. An agent that is not in the list: tell the
user it was not found.

## Before setting up a machine

Before changing anything, read the state yourself. These commands only read:

```bash
command -v ach-cli && ach-cli --version
ach-cli whoami          # profile, URL, user, auth (session or ek- key), budget, keys
ach-cli environment status      # what is installed here, and whether it is up to date (-g <env> for global)
```

`ach-cli tui` shows the same to a person in a full-screen view (Installed, Add, MCP servers,
Context). It needs a terminal, so do not run it yourself: keep to the commands, and
mention it when the user wants to browse or update Environments by hand.

No `ach-cli` and the user cannot or does not want to install it: the MCP servers still work by
their URL, with one sign-in each ([mcp](references/mcp.md#without-ach-cli)). Everything else here
needs it.

Then ask once whether the user is setting up THIS machine (where you run) or another
one (their laptop, a server, CI). On this machine, run each step yourself and ask for a
go-ahead before every command that changes something (install, login,
uninstall, keys). On another machine, show each command for the user to run there and
ask them to paste back the output. Skip what is already done. Never end a reply by
announcing a next step: run it in the same reply, or end with a question.

## Route the request

| The user wants to… | Read |
|---|---|
| Install or update ach-cli itself | [install](references/install.md) |
| Sign in, switch profiles, sign out, a machine/CI profile, `ach-cli token` | [login](references/login.md) |
| See, search or describe Environments | [environments](references/environments.md) |
| Install an Environment globally or into a folder, start a tool on it (`launch`), keep it updated, remove it | [install-environment](references/install-environment.md) |
| Find or call an MCP tool or A2A agent, or sign in to an MCP server | [mcp](references/mcp.md) |
| A key for an agent, CI job or script (`ek-`) | [keys](references/keys.md) |
| Run models on the user's own ChatGPT subscription, `chatgpt_login_required` | [subscription](references/subscription.md) |
| Install a plugin or skill straight from a git repo, without an Environment | [local](references/local.md) |
| An error, an exit code, admin commands | [troubleshooting](references/troubleshooting.md) |

## The model in one paragraph

An **Environment** is a named bundle the platform team publishes: models, MCP servers,
A2A agents (runtime) plus plugins, skills, prompts, instructions and artifacts (context). Access is
by team: `ach-cli environment list` shows only the Environments the user's teams may use.
**Installing** writes an Environment into an agent tool's own config, either globally
(`-g`, every project) or into a folder (that folder and everything under it). A
**target** is the tool: `antigravity`, `claude-code`, `codex`, `opencode`, `pi`. The install
records what it wrote under `.ach/<env>/` (or `~/.ach/<env>/` with `-g`), so it can update
or remove exactly that later without touching the user's own settings.

## Global or a folder

Decide this with the user before every install, and say in one sentence where it will be
available:

- **Global** (`ach-cli environment install <env> -g --target <tool>`): always available, in every
  folder and every chat. For what the user wants at hand everywhere: the organization's baseline,
  their team's Environment, tools they use every day (search, mail).
- **A folder** (`cd <folder>`, then `ach-cli environment install <env> --target <tool>`): available
  only from that folder down. For what only some work needs: one customer, system or task.

If the user already said which ("everywhere", "here"), do that; otherwise recommend one with the
reason and ask. Every global tool is loaded in every session, so do not make everything global.
Where the organization names Environments by prefix, the name helps: `team-*` and `extras-*` go
global, `tools-*` in the folders that use them.

**In OpenChamber a chat is not a folder.** `OPENCODE_CLIENT=openchamber` says you are there. A chat
started without choosing a folder runs under `~/.config/openchamber/chats/`: if `pwd` is there, tell
the user that what you install is temporary and works only in that chat, and let them choose: only
this chat, a folder (they open a session in it, which OpenChamber calls a project), or global.

## After an install: no sign-in, no restart

OpenCode loads new MCP servers, skills and plugins by itself, and the servers use the `ach-cli`
sign-in. Only a server the install names with `needs your permission` wants something from the user:
offer to do it, as [mcp](references/mcp.md) says. Never run `opencode service restart` or
`opencode reload` from inside a session: it can run the turn twice.

Say "installed", never "connected" or "ready", until one read-only call has returned data the way
you will use it: from this session, or with `ach-cli mcp call`. A list or a config file is not proof.

## Defaults worth knowing

- `--target` is needed the first time an Environment goes somewhere (`environment clone`, a
  first `environment install`, with or without `-g`). After that leave it out: an install updates
  the tools the Environment is already installed for, and adding a tool takes `--target` once.
  Without a name, `environment install` updates every Environment of the folder and
  `environment install -g` every global one. In a folder with one tool's config and no
  Environment yet the tool is autodetected (none or several is an error). `ACH_TARGET` is the same.
- One item, not the whole Environment: `environment install <env> --only mcp/<name>` (or
  `a2a/`, `plugin/`, `skill/`) puts just that item in the folder, and an `environment install` with no name keeps
  the folder to the picked items ([install-environment](references/install-environment.md)). When the user names a
  server, plugin or skill, run `ach-cli search <name>` to get its Environment and install only
  that item. Never write the entry by hand or with the tool's own `mcp add`, and never guess an
  Environment's name from the server's. Install a whole Environment only when the user names it.
- Models: by default a tool keeps its own model login. `--models` also sends that tool's
  model traffic through ACH (Claude Code and Codex; needs `ach-cli` on the `PATH`). For Codex
  it needs `-g`: Codex reads its model provider only from the user config. It never sets
  which model the tool uses: the install prints the Environment's models, and the tool is started
  on one (`claude --model <model>`, `codex -m <model>`). Without that, Codex takes the first
  entry of the platform's list, which may be an agent, so pick a model with the user.
  OpenCode signed in with ACH already gets its models from ACH and never needs it.
- Plugin commands and skills land namespaced by the plugin name (`/bro:ladder` in
  Claude Code, `bro-ladder` elsewhere), so they never shadow a built-in.
- Every network command takes `--profile <name>`, `--key <ek-…>` and
  `--verbose` (request headers to stderr, credentials redacted). List and read commands
  take `-o json` for machine-readable output: prefer it when you parse the result. So do
  `token`, `whoami`, `keys create`, `environment describe` and `profile list|show`.
