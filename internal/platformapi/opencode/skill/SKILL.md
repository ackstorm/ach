---
name: {{skill}}
description: Entry point to the organization's AI platform (ACH) at {{base}}. Environments are ACH objects, not local files or folders, so never search the disk for one. Use whenever the user mentions an Environment or wants to hydrate, install, list or find one, even by name alone ("hydrate the X environment here"); wants to set up, configure, get started with or onboard to ACH, in any language ("help me set up ACH", "ayúdame a configurar ACH"); wants to install or sign in to ach-cli; sees no ACH models in OpenCode; asks to look up a contact or call an ACH tool or agent from an unconfigured repo; or asks how to get the organization's MCP servers, skills and plugins into OpenCode.
---

# {{provider}} platform (ACH): first setup

The organization's gateway for models, MCP servers, A2A agents, skills and plugins is ACH, at
`{{base}}`. The user is already signed in to it in this OpenCode: the models of the
`{{provider}}` provider come from ACH through single sign-on, with no API key. If they
stop working, the user signs in again with `opencode auth login {{provider}}` (OpenCode
v1: `opencode auth login -p {{provider}}`). No plugin at all? `opencode auth login {{base}}`
installs it first. After installing or signing in, restart OpenCode: on OpenCode v2,
`opencode service restart` (the background service loads the plugin only when it
starts); the models appear a few seconds later.

This skill gets `ach-cli` working, the user's Environments visible and a named
Environment installed. For everything else (calling a tool or agent from the shell,
folder layouts, keys), run `ach-cli --skill` once `ach-cli` is installed: it prints the
guide that matches the installed `ach-cli`.

Never ask for, print, paste or commit a key or token.

Commands that wait for a browser (`ach-cli login`, `opencode mcp auth <server>`) hang the
session in the foreground. Never run them directly: start them in the background, give
the user the link from the log, and wait for them to say they approved.

## Steps

Check this machine yourself first, without asking (these only read):
`command -v ach-cli`, `ach-cli --version`, `ach-cli whoami`. Skip a step that is already
done, ask for a go-ahead before each command that changes something, show each
command's output, and stop to fix any error before moving on.

### 1. Install ach-cli

From the releases page <https://github.com/ackstorm/ach/releases/latest>. Linux and
macOS:

```bash
VERSION=$(curl -fsSL https://api.github.com/repos/ackstorm/ach/releases/latest | sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p')
OS=$(uname -s | tr '[:upper:]' '[:lower:]')            # linux or darwin
ARCH=$(uname -m); case "$ARCH" in x86_64) ARCH=amd64;; aarch64) ARCH=arm64;; esac
FILE="ach-cli_${VERSION}_${OS}_${ARCH}.tar.gz"
curl -fsSLO "https://github.com/ackstorm/ach/releases/download/v${VERSION}/${FILE}"
curl -fsSLO "https://github.com/ackstorm/ach/releases/download/v${VERSION}/checksums.txt"
grep " ${FILE}\$" checksums.txt | if command -v sha256sum >/dev/null; then sha256sum -c -; else shasum -a 256 -c -; fi  # must print "OK"
tar -xzf "$FILE" ach-cli
mkdir -p ~/.local/bin && mv ach-cli ~/.local/bin/    # ~/.local/bin must be on the PATH
ach-cli --version
```

Windows (PowerShell):

```powershell
$v = (Invoke-RestMethod https://api.github.com/repos/ackstorm/ach/releases/latest).tag_name.TrimStart('v')
Invoke-WebRequest "https://github.com/ackstorm/ach/releases/download/v$v/ach-cli_${v}_windows_amd64.zip" -OutFile ach-cli.zip
Expand-Archive ach-cli.zip -DestinationPath "$env:LOCALAPPDATA\ach-cli" -Force
[Environment]::SetEnvironmentVariable('Path', [Environment]::GetEnvironmentVariable('Path','User') + ";$env:LOCALAPPDATA\ach-cli", 'User')
# open a new terminal, then: ach-cli --version
```

An `ach-cli` that is already installed updates itself with `ach-cli upgrade`.

### 2. Sign in

Same single sign-on as OpenCode. `ach-cli login` waits up to 10 minutes for the browser,
so never run it in the foreground: start it in the background, read the link from its
log, and give it to the user.

```bash
LOG="${TMPDIR:-/tmp}/ach-login.log"
nohup ach-cli login {{base}} --no-browser --profile default </dev/null >"$LOG" 2>&1 &
for i in $(seq 1 20); do grep -q 'Waiting for you' "$LOG" && break; sleep 1; done; cat "$LOG"
```

Give the user the URL and the code from that output, then wait for them to say they
signed in (do not poll). Check with `ach-cli whoami`; if it is not signed in yet,
`cat "${TMPDIR:-/tmp}/ach-login.log"` shows why (an expired code: run it again). On
Windows, run it from Git Bash.

### 3. See your Environments

```bash
ach-cli environment list
```

If one the user needs is missing, they do not have access to it: an ACH administrator
grants it.

If the user named an Environment, install that one into the current folder:

```bash
ach-cli environment hydrate <name> --target opencode
```

If the user named one MCP server, plugin or skill, find its Environment and install only
that item:

```bash
ach-cli search <name>
ach-cli environment hydrate <environment> --only mcp/<name> --target opencode   # or plugin/, skill/
```

Never write the entry in `opencode.json` by hand, never use `opencode mcp add` for an ACH
server, and never guess an Environment's name from the server's.

{{#default_env}}
### 4. Install the baseline for every project

The organization's baseline Environment is `{{default_env}}`. Check whether it is
already installed (`ach-cli environment status {{default_env}} -g`); if not, propose it:

```bash
ach-cli environment hydrate {{default_env}} -g --target opencode
```

This writes into `~/.config/opencode/` its MCP servers (enabled), skills, commands and
agents, including the `ach-cli` skill. Do not restart OpenCode afterwards: it picks up
the new MCP servers by itself within seconds, and restarting from inside a session
breaks that session. For anything else (another Environment, a folder per project,
keys), run `ach-cli --skill`.

{{/default_env}}
### Call an agent (A2A)

An agent is called, not installed. Find it and call it from the shell:

```bash
ach-cli a2a list
timeout 900 ach-cli a2a call <agent> '<message>'
```

Calling an agent needs no hydrate. A call can take
several minutes: run it in the background and tell the user. Its stderr shows the agent's
progress (`[02:05] Still working...`); the reply comes on stdout when it ends. An agent that is not in the list: tell the user it was not found. A hydrated
Environment also writes each agent as an MCP server named `a2a-<agent>`: until the user signs
in to it, it may not show in the session at all; use `ach-cli a2a call`.

### Sign in to MCP servers

`opencode mcp list` shows which servers need sign-in. Over SSH, have the user run
`opencode mcp auth <server>` in their remote terminal, open the authorization link
in their browser, and paste the final loopback URL into the waiting sign-in prompt.
Keep the callback URL out of chat.

With a browser on the same machine, start sign-in for one server at a time:

```bash
LOG="${TMPDIR:-/tmp}/mcp-auth-<server>.log"
nohup opencode mcp auth <server> </dev/null >"$LOG" 2>&1 &
for i in $(seq 1 20); do grep -q http "$LOG" && break; sleep 1; done; cat "$LOG"
```

Give the user the authorization link. When they confirm approval, check with
`opencode mcp list`.
