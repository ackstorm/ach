# Install, update and remove an Environment

Global or a folder, and OpenChamber chats: "Global or a folder" in the main guide.

## Globally: always available, in every folder

```bash
ach-cli environment status <environment> -g                         # already there?
ach-cli environment install <environment> -g --target <tool>         # e.g. --target claude-code
```

Use this for the organization's baseline and your team's Environment. It writes into the tool's global
config (`~/.claude/`, `~/.codex/`, `~/.config/opencode/`, …).

## One folder per Environment

Recommended layout:

```
<workspace>/            e.g. ~/Projects (the user picks it)
  <environment>/        one folder per Environment
    <project>/          the actual work; may or may not be its own git repo
```

```bash
cd ~/Projects && ach-cli environment clone <environment> --target claude-code   # creates ~/Projects/<environment>
```

`environment clone` works like `git clone`: it creates the folder (default: the Environment
name; a second argument picks another), refuses one that exists and is not empty,
installs the Environment in it, and removes the folder again if that fails. Every project under that
folder picks the Environment up, git repo or not, in Claude Code and OpenCode: they read
the config of each parent folder of the directory they start in. Codex and Antigravity read a parent
`.codex/` or `.agents/` only up to the git root, so for those two install inside the project
or use `-g`. The install lists
`.ach/` in the `.gitignore` there, plus each tool config file that holds a key (an install with
an `ek-` key); the rest stays visible to git, and the user decides whether to commit it.

To install into the folder the user is in now ("install finops here"), run
`ach-cli environment install <environment> --target <tool>` without `--dir`. Confirm the folder
with the user first. Avoid installing two Environments into the same folder chain unless
the user wants both merged in one tool.

Several tools at once: `--target claude-code,opencode`.

## Keep it up to date

```bash
cd ~/Projects/<environment> && ach-cli environment install          # every Environment recorded here, with its targets
ach-cli environment install <environment> --sync                    # also remove what the Environment dropped
ach-cli environment install <environment> --dry-run                 # preview the diff, write nothing
```

The install prints a per-item diff framed by `Installing …` / `Finished …`: `+` added,
`~` changed, `-` removed, `!` kept because the user edited it. A file the user edited is
never overwritten silently: the install stops with exit code 2. Show the user which file,
then either keep their edit (do nothing) or, only on their say-so, `--force`.
That is for whole files (skills, agents, commands). The entries the install adds to a
tool's own config file (MCP servers, the `--models` settings) are rewritten on every
install with no stop: a field the user added inside one (`disabled`) stays, a field
the install writes (the URL) is restored, and the rest of the file is never touched.
A file `ach-cli` did not install (the user's own agent, command or skill of the same
name) is not replaced either: the install stops with exit code 7 and names it. Move it
away, or `--force` on the user's say-so.

## Install and start the tool in one step

```bash
ach-cli launch claude --environment <environment>                  # or agy, codex, opencode, pi
ach-cli launch opencode                                            # as the folder is, no install
ach-cli launch opencode --update-environments                      # update the folder's Environments first
ach-cli launch codex --environment <environment> --dir ~/work/infra -- --model <model>
ach-cli launch claude --profile <profile> -- -c                    # another profile; claude's own flags after --
```

`launch` starts the tool in `--dir` (default: the current folder) and exits with the
tool's exit code. It installs first only when asked, with the same install for that one
tool (same flags as `environment install`, minus `--target`, `--only` and `--dry-run`):
`--environment` (or `ACH_ENVIRONMENT`) installs that Environment, `--update-environments`
(`--update-envs`) updates every Environment already installed in that folder (`.ach/`; a
global install does not count). With neither, the tool starts as the folder is, with a warning
that names the Environments that changed on the server and the command that updates them. Nothing
starts when the tool is not on the `PATH` or the install fails. Arguments after the tool name go to it; its own flags go after `--`.

`launch claude` keeps the user's own Claude login (their subscription) and sends the model
traffic through ACH: for as long as claude runs, ach-cli serves the profile's URL on a local
port and adds the user's ACH sign-in to every request (`--key ek-…` sends that key instead,
so spend counts on the key and its Environment). Nothing else is needed: no
`ANTHROPIC_BASE_URL`, no `ANTHROPIC_CUSTOM_HEADERS`, no `apiKeyHelper`. Those two variables
in the shell are ignored with a warning; a Claude settings file (`~/.claude/settings.json`,
`.claude/settings.json`, `.claude/settings.local.json`) whose `env` sets
`ANTHROPIC_BASE_URL` stops the launch, and the user removes that line. `--models` is refused
for claude. If the ACH session ends while claude runs, claude shows `API Error: 401 …`: the user runs
`ach-cli login` in another terminal and the next message works without restarting.
Claude's `/remote-control` stays unavailable: Claude Code turns it off behind any gateway.
It takes over the terminal: tell the user to run it themselves, never run it yourself.

`launch codex` does the same with Codex's own ChatGPT login (its `auth.json`): the same
local port, and Codex's built-in OpenAI provider pointed at it for that run
(`-c openai_base_url=…`, `-c model_provider="openai"`, request compression off, written nowhere). ACH passes that
login on to models whose provider is `chatgpt`. `launch codex --models` skips the port and
starts Codex on the ACH provider `--models` writes (the ChatGPT login stored with
`ach-cli subscription login chatgpt`, no Codex login needed).

## Plugins the tool installs itself

A plugin the administrator marked for native delivery is installed whole under
`.ach/.native/<tool>/plugins/<plugin>/` and registered with the tool's own plugin
system (hooks and local MCP servers work). A folder holds one copy per plugin, whatever number of
Environments bring it, and so does `-g`; in a folder that has its own copy, the global one is off. The install lists it as `+ plugin  <name>`, then a note:

- Claude Code: `Claude Code loads <plugin> once you trust this folder`. `claude plugin list`
  does not show it; Claude Code reads it in place. Claude Code trusts each folder on its
  own (trusting a parent folder does not count) and skips the plugin without a word in a
  folder it does not trust; `ach-cli environment status` and `ach-cli launch claude` warn
  when that is the case.
- pi: `pi loads <plugin> only in a trusted project (pi -a)`.
- OpenCode: copied to `.opencode/plugins/<plugin>/` (with `-g`, an entry in the global
  `opencode.json`), no note.
- Codex: `Codex loads <plugin> once you trust this folder, and may ask you to approve its hooks`.
  It is enabled in the folder's `.codex/config.toml`, which Codex reads only inside that git
  repository (outside one, only when started in that folder): for a folder that holds several
  repositories, use `-g` or install in each. Needs Codex 0.151.0 or later; with an older one
  the install warns `too old` and does not install it in the folder (`-g` works).
- Antigravity: copied to `.agents/plugins/<plugin>/` (`~/.gemini/config/plugins/<plugin>/` with
  `--global`), no note.

A tool the plugin ships no manifest for gets a warning and nothing else: `plugin <name> uses
native delivery and carries no <tool> plugin manifest: not installed`. `environment uninstall`
removes the plugin; files the plugin wrote elsewhere (pi's `mcp.json`) stay. If the tool's own
command is missing (Codex), nothing is installed for it, with the warning `plugin <name> not installed
for codex: codex: not found on PATH`.

## One item only

```bash
ach-cli environment install <environment> --only mcp/<name>      # or a2a/<name>, plugin/<name>, skill/<name>
ach-cli environment uninstall <environment> --only mcp/<name>
```

`--only` installs or refreshes that one item and touches nothing else of the Environment. Use
it when the user wants a single MCP server or agent in a folder without the rest of its
Environment (`ach-cli environment describe <environment>` lists the names).

A folder that got an Environment through `--only` remembers the picked items: an
`environment install` with no name (and `launch --update-environments`) updates those and
installs nothing more; each further `--only` adds its item; removing the last picked item
removes the Environment from the folder. Naming the Environment without `--only`
(`environment install <environment>`) installs all of it and drops the list, so never name it
to update a picked folder. In a folder that holds the whole Environment,
`--only` refreshes the item and the Environment stays whole. Instructions and artifacts come
with the whole Environment only.

## See what is installed

```bash
ach-cli environment status                          # this folder: every installed Environment
ach-cli environment status <environment> -g         # the global install
ach-cli environment status --files                  # also every file the install wrote, with its path
ach-cli environment status --offline                # local state only, no server
ach-cli environment status -o json                  # the same report as one JSON object
```

`environment status` shows what is installed, then asks the server whether
each Environment changed since its last install: `up to date`, or `+` added
to the Environment, `-` removed, `~` new content. It downloads nothing. A
folder installed by an older ach-cli says `version unknown` until its next
install. Only `--offline` skips the server.

`-o json` carries what the text shows: `environments[]` with `name`, `scope`
(`project` or `global`), `targets`, `items[]` (`kind`, `name`, `targets`),
`edited[]`, `context` (`tokens`, `instructions`, `skills`) and `server`
(`state`: `up_to_date`, `changed`, `unknown` or `error`; `changes[]` with `op`,
`kind`, `name`; `error`), plus the folder total `context` (`target`, the tool it
is for, `tokens`, `project`, `global` by Environment name, `mcp_servers` with the
`project` and `global` counts). `server` is `null`
only with `--offline`; when the server cannot be asked (no login), every
Environment has `state: "error"` and the command exits 1. The top-level
`context` is `null` with `-g`, and `--files` adds `files[]` (`kind`,
`target`, `environment`, `source`) to each Environment.

Each Environment also gets a `◦ context ~N tokens` line: an estimate of what it
adds to every session (its instructions in full, and the name and description of
each skill; a skill's body loads only when used, and MCP servers are not counted).
In a folder, the closing `Context` line is the total of a session started there,
global Environments included, for the tool that loads the most, each file once. The `MCP`
line under it counts the MCP servers and A2A agents that session connects to.

## Remove it

```bash
ach-cli environment uninstall <environment> --dry-run    # preview
ach-cli environment uninstall <environment>              # this folder (-g for the global install)
```

Only what the install wrote is removed. In shared files (`.mcp.json`,
`.claude/settings.json`, `.codex/config.toml`, `.opencode/opencode.json`)
only ACH's own keys go; the user's settings stay. Plugin and skill files another
Environment in the same scope also uses stay. `--only-runtime`
removes just the MCP entries.

Each A2A agent of the Environment is written as an MCP server named `a2a-<agent>` with
one tool, `send_message`: the tool shows the agent's progress while it works and returns
its answer with a `context_id` the model passes back to continue the conversation. It uses
the `ach-cli` sign-in, like the MCP servers.

## Don't edit the tool's config while the install runs

The install reads the tool's config file, merges its entries in and writes it back. An editor
save in between is lost (the next install re-adds ACH's part, not the user's edit). Let
the install finish, then edit.

## Model traffic through ACH

```bash
ach-cli environment install <environment> --target claude-code --models
ach-cli environment install <environment> --target codex --models -g
```

Wires Claude Code (an `apiKeyHelper` + base URL) or Codex (a model provider) to send its
model requests through ACH, billed to the user's ACH budget. Codex reads its model provider
only from the user config, so for Codex `--models` is refused without `-g`. With a model
served from Amazon Bedrock, Codex's built-in apps tools have names over Bedrock's
64-character limit and the request fails; run Codex with `-c features.apps=false`. Needs `ach-cli` on the
`PATH`, because the tool calls it for a fresh token. Without `--models` the tool keeps
its own login.

## Usage metrics to ACH

```bash
ach-cli environment install <environment> --target claude-code,codex --telemetry -g
```

Turns on Claude Code's and Codex's OpenTelemetry metrics (lines of code, commits, pull
requests, edit decisions, tool calls) and sends them to ACH's `/otel/v1/metrics`, which adds
the user's identity and relays them to the administrator's metrics backend. The credential
comes from `ach-cli token -o headers`, so `ach-cli` must be on the `PATH`. Both tools read
telemetry settings only from the user config: `--telemetry` is refused without `-g`. A global
install without the flag removes the settings again. Answers 404 when the administrator has
not set `forwarder.otel.metricsURL`. OpenCode, pi and Antigravity have no such metrics.
Claude Code does not re-run the headers helper during a session (anthropics/claude-code#116040), so its metrics stop when the token it got at startup expires, within an hour; a new session sends them again.
