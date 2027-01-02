# Find, install and update Environments

An Environment is a named set your platform team publishes: models, MCP
servers and A2A agents, plus plugins, skills, prompts, instructions and artifacts.
Installing one writes it into the configuration of your agent tool.

You need to be [signed in](sign-in.md). `<tool>` below is one of
`antigravity`, `claude-code`, `codex`, `opencode` or `pi`.

## Find an Environment

```bash
ach-cli environment list                    # the Environments your teams may use
ach-cli environment describe <environment>  # what one contains
ach-cli search <words...>                    # which Environment has a plugin, skill, MCP server…
```

`search` matches the name and description of each Environment and the name of
everything it serves, ignoring case. Several words must all match. It does not
search inside a skill or a plugin.

All three take `-o json`.

## Global or a folder

| | Global (`-g`) | A folder |
|---|---|---|
| Available | always, in every folder | only from that folder down |
| Use it for | what you want at hand everywhere: the organisation's baseline, your team's Environment, tools you use every day | what only some work needs: one customer, system or task |

Every global tool is loaded in every session, so keep global what you really use
everywhere.

In OpenChamber, a chat started without choosing a folder is not a folder of yours:
it runs in its own directory, and what you install there is temporary and works only in
that chat. Open a session in a folder (OpenChamber calls it a project) or install
globally.

## Install one globally

```bash
ach-cli environment install <environment> -g --target <tool>
```

`-g` writes into the tool's own global configuration, so every project on the
machine gets the Environment. This suits an organisation-wide baseline.

To update it later, leave `--target` out: `ach-cli environment install <environment> -g`
updates the tools it is already installed for, and `ach-cli environment install -g`
updates every Environment installed globally.

## Install one into a folder

```bash
cd ~/Projects
ach-cli environment clone <environment> --target <tool>
```

`clone` creates `./<environment>`, installs the Environment in it, and removes the folder
again if that fails. It refuses a folder that exists and is not empty. A second
argument names another folder.

Everything under that folder gets the Environment, because Claude Code and
OpenCode read the configuration of each parent folder. Codex and Antigravity read
a parent folder's `.codex/` or `.agents/` only up to the git root: a project that is
a git repository misses the Environment's Instructions (and, in Codex, its MCP
servers), so for those two install inside the project or use `-g`.

```
~/Projects/
  <environment>/      one folder per Environment
    <project>/        your work; a git repository or not
```

To install into the folder you are in instead:

```bash
ach-cli environment install <environment> --target <tool>
```

`--target` takes several tools (`--target claude-code,opencode`). Leave it out
to update an Environment the folder already holds: the tools it was installed
for are updated, so adding a tool takes `--target` once. In a folder that holds
one tool's configuration and no Environment yet, that tool is detected.

Skills go to `.claude/skills` for Claude Code and to the shared `.agents/skills`
for Codex, OpenCode and pi (`~/.agents/skills` with `-g`), so those three
tools read one copy. Antigravity reads everything from `.agents/` (MCP servers in
`.agents/mcp_config.json`, skills in `.agents/skills`, subagents in
`.agents/agents`) and from `~/.gemini/config/` with `-g`, its user directory.
It has no command directory, so a plugin's commands are not installed for it.

An Instruction is a Markdown text the tool always loads. The install writes each one
as a rules file:

| Tool | File (in a project) | With `-g` |
|---|---|---|
| Claude Code | `.claude/rules/ach-<name>.md` | `~/.claude/rules/` |
| OpenCode | `.opencode/ach/<name>.md`, plus the absolute path of `.opencode/ach/*.md` in `instructions` of `.opencode/opencode.json` | `~/.config/opencode/ach/` |
| Antigravity | `.agents/rules/ach-<name>.md` (`trigger: always_on`) | `~/.gemini/config/rules/` |
| Pi | `.pi/ach/<name>.md`, plus the extension `.pi/extensions/ach-instructions.ts` | `~/.pi/agent/ach/` and `~/.pi/agent/extensions/` |
| Codex | `.codex/ach/<name>.md`, plus a `SessionStart` hook in `.codex/hooks.json` that prints `.codex/ach/*.md` | `~/.codex/ach/` and `~/.codex/hooks.json` |

The OpenCode entry, the Pi extension and the Codex hook exist while their folder
holds an Instruction file and go when the last one goes; other hooks in
`hooks.json` stay. Pi loads a project extension only in a project it trusts.
Codex runs a hook only after you approve it: Codex asks when it starts (or use
`/hooks`), and `codex exec` skips a hook nobody approved. A project hook also
needs a trusted project. Approval holds while the folder stays put, so a changed
or added Instruction needs none. In a folder per Environment, Claude Code and
OpenCode load the Instructions in every project below it; Codex and Antigravity
in every folder below it up to the git root; Pi only when started in that folder. An Instruction the Environment drops is removed on
the next install. Antigravity caps all always-on rules together at about
20,000 tokens.

A Prompt is a different thing: it is served to whoever names it, for example an
agent whose system prompt is that Prompt, and `ach-cli` does not write it into a
tool.

OpenCode loads the MCP servers, skills and plugins an install adds by itself,
with no restart. When you install with your sign-in, Claude Code, Codex and
OpenCode take it from `ach-cli`, so there is no sign-in per server. A server that
needs your permission at the service behind it gives no tools until you
[approve it](sign-in-to-an-mcp-server.md#give-a-server-permission) once; the install
names it:

```
        hint mcp-zoho-crm-ro needs your permission: ach-cli mcp login mcp-zoho-crm-ro --device
```

The install lists `.ach/` in the folder's `.gitignore`, and each tool
configuration file that holds your key, which happens when you install with an
`ek-` key. Everything else it writes stays visible to git: commit it or ignore
it, as you prefer. Uninstalling the last Environment removes those lines.

## Plugins your tool installs itself

An administrator can mark a plugin so that your tool's own plugin system loads
it. The plugin then keeps everything it ships, hooks and local MCP servers
included, instead of being split into files. The install lists it like any plugin
(`+ plugin  ach-memory`) and may print a note:

| Tool | What the install does | What you do |
|---|---|---|
| Claude Code | registers the folder `.ach/.native/claude-code/` in `.claude/settings.json` | trust the folder; the note reads `Claude Code loads <plugin> once you trust this folder` |
| pi | adds the plugin folder to `packages` in `.pi/settings.json` | start pi with `pi -a`; the note reads `pi loads <plugin> only in a trusted project (pi -a)` |
| OpenCode | copies the plugin to `.opencode/plugins/<plugin>/` | nothing |
| Codex (0.151.0 or later) | adds the plugin to Codex's cache and enables it in `.codex/config.toml` | trust the folder, and approve the plugin's hooks when Codex asks; the note reads `Codex loads <plugin> once you trust this folder, and may ask you to approve its hooks` |
| Antigravity | copies the plugin to `.agents/plugins/<plugin>/` | nothing |

With `--global` the plugin goes to your user configuration instead, and no
folder has to be trusted.

A folder, and your user configuration, each hold one copy of a plugin, whatever
number of Environments bring it: the last one installed decides the version. When
you have a plugin both with `--global` and in a folder, the folder's copy runs in
that folder and the global one everywhere else. Antigravity is the exception not
yet checked: it may load both.

Codex reads a folder's configuration only inside its git repository, or, outside
one, only when started in that very folder. A plugin installed into a folder that
holds several repositories does not load inside them: install it with `--global`,
or in each repository. An older Codex cannot load a plugin for one folder:
the install prints a warning and leaves the plugin out.

Claude Code does not list the plugin in `claude plugin list`: it reads it from
the folder under `.ach/`. Claude Code trusts each folder on its own (trusting a parent folder does not count) and skips the plugin without a word in a folder it does not trust; `ach-cli environment status` and `ach-cli launch claude` warn when that is the case.

If you already installed the same plugin yourself, from its own marketplace,
remove your copy: depending on the tool, it runs beside the Environment's or
instead of it.

A tool the plugin ships no manifest for gets a warning and nothing else:
`plugin <name> uses native delivery and carries no <tool> plugin manifest: not
installed`. When a tool's own command is not installed (Codex without `codex`
on your PATH), nothing is installed for that tool and it prints `plugin <name>
not installed for codex: codex: not found on PATH`; the next install tries again.

`ach-cli environment uninstall <environment>` unregisters the plugin and removes
its folder. What the plugin wrote on its own outside that folder, for example a
server entry in pi's `mcp.json`, stays.

## Update

```bash
cd ~/Projects/<environment>
ach-cli environment install                       # every Environment recorded here
ach-cli environment install <environment> --sync      # also remove what the Environment dropped
ach-cli environment install <environment> --dry-run   # show the changes, write nothing
```

The install lists what it changed, one line per item: `+` added, `~` changed,
`-` removed. After eight lines it prints a count; `--verbose` shows them all.

The install does not overwrite a file you edited: it stops, names the file and
exits 2. Keep your edit, or pass `--force` to take the Environment's version.
`environment status` marks such files with `! edited`.

This covers the files installed whole (skills, agents, commands). The
entries it adds to a tool's own configuration file (the MCP servers, the
`--models` settings) are the Environment's: every install writes them again
and removes the ones the Environment dropped, without stopping. A field you
add inside one of them, such as `disabled` on a server, stays; a field the install
writes, such as the URL, goes back to the Environment's value. The rest of
that file is yours and is never touched.

The install does not replace a file of your own either. When a plugin or skill
would write a file that already exists with other content and that `ach-cli` did
not install, it stops, names the file and exits 7. Move your file away, or
pass `--force` to replace it.

Do not edit the tool's configuration while the install runs: it reads the
file, merges its entries and writes it back, so a save in between is lost.

## Install one item only

```bash
ach-cli environment install <environment> --only mcp/<name>   # or a2a/<name>, plugin/<name>, skill/<name>
ach-cli environment uninstall <environment> --only mcp/<name>
```

`--only` installs or refreshes that one item and touches nothing else of the
Environment. Use it to take a single MCP server into a folder without the
rest, or to refresh one skill. `ach-cli search <name>` shows which Environment
has it.

A folder that got an Environment through `--only` remembers the items you
picked: an update that names no Environment (`ach-cli environment install`,
`ach-cli launch --update-environments`) updates those items and installs nothing
more. Each further `--only` adds its item. Removing the last picked item removes
the Environment from the folder. To install the whole Environment there, name it
without `--only`: `ach-cli environment install <environment>`.

In a folder that holds the whole Environment, `--only` refreshes the item and
the Environment stays whole. Instructions and artifacts come with the whole
Environment only.

## See what is installed

```bash
ach-cli environment status                    # this folder
ach-cli environment status <environment> -g   # the global install
ach-cli environment status --files            # also every file the install wrote
ach-cli environment status --offline          # without asking the server
ach-cli environment status -o json            # the same report, for a script or an agent
```

`status` lists what is installed and the files you edited, then asks the
server whether each Environment changed since you installed it: `up to date`,
or `+` added, `-` removed, `~` new content. It downloads nothing.

It also estimates the context cost: the tokens a tool loads in every session
before you type anything.

```text
 Environment tools-gitlab-rw (claude-code, opencode · project)
             ✓ plugin  git
             ✓ mcp     gitlab
             ◦ context ~900 tokens (skill descriptions 900)
     Context ~9.5k tokens in every session started here, MCP servers not counted
             900 this folder + 8.6k global (ackstorm 5.4k, team-run 3.2k)
         MCP 9 servers: 1 this folder + 8 global
* Note: a skill counts by its name and description; its body loads only when used
```

An instruction counts in full, and so does a rule a plugin installs for
Claude Code. A skill counts by its name and description: its body loads only
when the skill is used. The `MCP` line counts the MCP servers and A2A agents the
session connects to; what their tools add to the context is not part of the
figures. An Environment installed
for several tools shows the figure of the one that loads the most.

The last lines add up a session started in this folder, global Environments
included. A session runs one tool, so the total is the figure of the tool
that loads the most, and a file two Environments install counts once. To
lower it, uninstall an Environment you do not use here.

`-o json` prints what the text shows as one object:

```json
{
  "environments": [{
    "name": "tools-gitlab-rw",
    "scope": "project",
    "targets": ["claude-code", "opencode"],
    "items": [{"kind": "plugin", "name": "git", "targets": ["claude-code", "opencode"]}],
    "edited": [],
    "context": {"tokens": 900, "instructions": 0, "skills": 900},
    "server": {"state": "changed", "changes": [{"op": "+", "kind": "mcp", "name": "gitlab"}], "error": ""}
  }],
  "context": {"target": "claude-code", "tokens": 9500, "project": 900,
              "global": {"ackstorm": 5400, "team-run": 3200},
              "mcp_servers": {"project": 1, "global": 8}}
}
```

`scope` is `project` or `global`. `server.state` is `up_to_date`, `changed`,
`unknown` (installed before versions were recorded) or `error`, also when the
server could not be asked at all (no login); `server` is `null` only with
`--offline`. The top-level `context` is for the tool in `target` and is `null`
with `-g`, which describes no folder. `--files` adds `files` to each Environment, one
`{kind, target, environment, source}` per file.

## Do it from a full-screen view

```bash
ach-cli tui
```

`tui` shows the folder you are in, in four tabs. Move between them with `1` to
`4` or `tab`, reload with `r`, leave with `q`.

| Tab | Shows | Keys |
|-----|-------|------|
| Installed | The Environments installed globally and in this folder, their tools, context cost and whether the server changed them | `enter` opens one: its items per tool, the pending changes, the files you edited (`f` lists its files). `u` updates it, `U` updates all |
| Add | The Environments you may use, with what each holds | `/` filters, `space` ticks one or several, `enter` asks for this folder or global and for the tools, then installs |
| MCP servers | The servers a session started here gets, and the ones not installed here, with their tools | `l` signs in to the selected server |
| Context | The context cost of each Environment and the items that make it | |

The bottom line names the `ach-cli` command the view ran or is about to run,
and updating and adding run `ach-cli environment install` for you, with its
output shown when it ends. The view needs a terminal: in a script, use
`ach-cli environment status`.

## Remove

```bash
ach-cli environment uninstall <environment> --dry-run   # show what would go
ach-cli environment uninstall <environment>             # this folder; -g for the global install
```

Only what the install wrote is removed. In files it shares with you (`.mcp.json`,
`.agents/mcp_config.json`, `.codex/config.toml`, `.opencode/opencode.json`) only its own
entries go. A plugin or skill file that another Environment in the same folder also
uses stays. `--only plugin/<name>` removes one item; `--only-runtime` removes
just the MCP entries.

## An Environment is not listed

You do not have access to it. Signing in again does not help: a platform
admin grants it by adding one of your teams to that Environment. If you were
just added to a single sign-on group, run `ach-cli refresh` and wait a few
minutes.

## Related

- [Start a tool on an Environment](launch-a-tool.md) starts the tool, installing
  it first when asked, in one command.
- [Sign in to an MCP server](sign-in-to-an-mcp-server.md) for the servers an
  Environment brought.
- [`ach-cli environment`](../reference/cli.md#ach-cli-environment) in the
  command reference.
