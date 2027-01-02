---
name: {{skill}}
description: Entry point to the organization's AI platform (ACH) at {{base}}. Environments are ACH objects, not local files or folders, so never search the disk for one. Use whenever the user mentions an Environment or wants to install (also called hydrate), list or find one, even by name alone ("install the X environment here"); wants to set up, configure, get started with or onboard to ACH, in any language ("help me set up ACH", "ayúdame a configurar ACH"); wants to install or sign in to ach-cli; sees no ACH models in OpenCode; asks to look up a contact or call an ACH tool or agent from an unconfigured repo; or asks how to get the organization's MCP servers, skills and plugins into OpenCode.
---

# {{provider}} platform (ACH): first setup

The organization's gateway for models, MCP servers, A2A agents, skills and plugins is ACH, at
`{{base}}`. The user is already signed in to it in this OpenCode: the models of the
`{{provider}}` provider come from ACH through single sign-on, with no API key. If they
stop working, the user signs in again with `opencode auth login {{provider}}` (OpenCode
v1: `opencode auth login -p {{provider}}`). No plugin at all? `opencode auth login {{base}}`
installs it first. After installing or signing in, the user restarts OpenCode from a
terminal (on OpenCode v2, `opencode service restart`); the models appear a few seconds later.
That is the only restart in this guide: MCP servers, skills and plugins that `ach-cli` installs
load by themselves within seconds. Never run `opencode service restart` or `opencode reload`
from inside a session: it can run the current turn twice.

This skill gets `ach-cli` working, the user's Environments visible and a named
Environment installed. For everything else (calling a tool or agent from the shell,
folder layouts, keys), run `ach-cli --skill` once `ach-cli` is installed: it prints the
guide that matches the installed `ach-cli`.

Never ask for, print, paste or commit a key or token.
Never run `ach-cli token` in the conversation or open `~/.config/ach/config.yaml`: both show
credentials. `ach-cli whoami` shows the URL and the sign-in. If a sign-in is missing, ask the user.

Commands that wait for a browser (`ach-cli login`, `ach-cli mcp login <server>`) hang the
session in the foreground. Never run them directly: start them in the background, give
the user the link from the log, and ask them to write "done" in this chat once they approved:
nothing else tells you. If you show the link as a card or a page, never mention a button that
continues the setup: there is none.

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

An `ach-cli` that is already installed updates itself with `ach-cli upgrade`. One before 1.6.0
does not know `environment install`: update it first.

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

If the user named one MCP server, plugin or skill, find its Environment and install only
that item:

```bash
ach-cli search <name>
ach-cli environment install <environment> --only mcp/<name> --target opencode   # or plugin/, skill/; -g for global
```

Never write the entry in `opencode.json` by hand, never use `opencode mcp add` for an ACH
server, and never guess an Environment's name from the server's.

### Where to install: global or a folder

Decide this with the user before every install, and say in one sentence where it will be
available:

| | Global (`-g`) | A folder |
|---|---|---|
| Available | always: in every folder and every chat | only in sessions opened in that folder or below it |
| Install here | what the user wants at hand everywhere: the organization's baseline, their team's Environment, tools they use every day | what only some work needs: the tools of one customer, system or task |
| Command | `ach-cli environment install <name> -g --target opencode` | `cd <folder>`, then `ach-cli environment install <name> --target opencode` |

If the user already said which ("everywhere", "here"), do that. Otherwise recommend one with
the reason and ask. Every global tool is loaded in every session, so do not make everything global.

**OpenChamber: a chat is not a folder.** `echo "$OPENCODE_CLIENT"` prints `openchamber` there.
A chat started without choosing a folder runs in its own directory under
`~/.config/openchamber/chats/`. If `pwd` is under it, tell the user before installing: "This is
a chat, not one of your folders. What I install here is temporary and works only in this chat."
Then let them choose: only this chat; a folder (they open a session in it, which OpenChamber
calls a project, and ask again there); or global.

{{#default_env}}
### 4. Install the baseline globally

The organization's baseline Environment is `{{default_env}}`. Check whether it is
already installed (`ach-cli environment status {{default_env}} -g`); if not, propose it:

```bash
ach-cli environment install {{default_env}} -g --target opencode
```

This writes into `~/.config/opencode/` its MCP servers (enabled), skills, commands and
agents, including the `ach-cli` skill. Its MCP servers use the `ach-cli` sign-in; some also
want the user's permission (below). For anything else (a folder per Environment, keys), run `ach-cli --skill`.

{{/default_env}}
Setup ends here. Say so in one sentence and offer the next step: you create, from this same
chat, a folder for the user's first customer or task, with only the tools that work needs.

### Call an agent (A2A)

An agent is called, not installed. Find it and call it from the shell:

```bash
ach-cli a2a list
timeout 900 ach-cli a2a call <agent> '<message>'
```

Calling an agent needs no install. A call can take
several minutes: run it in the background and tell the user. Its stderr shows the agent's
progress (`[02:05] Still working...`); the reply comes on stdout when it ends. An agent that is not in the list: tell the user it was not found. An installed
Environment also writes each agent as an MCP server named `a2a-<agent>`.

### MCP servers

OpenCode loads a new MCP server by itself and asks `ach-cli` for the credential: there is nothing
to sign in to. This needs OpenCode 2.6.0 or later (`opencode --version`): with an older one, ask the
user to update it. Never run `opencode mcp auth` for these servers. "Could not get a token for ACH":
`ach-cli` is not installed or has no sign-in: do steps 1 and 2 again, then reconnect the server.

Some servers act on the user's account at a provider (Google, GitLab, Zoho, Slack…) and the user
approves that once. The install names them with `needs your permission`; until then the server shows as
connected and has no tools.

It is missing when the server has no tools, or when every call, `authenticate` included, fails with
`upstream authentication required (HTTP 401)`: the permission was withdrawn or expired during the
session. `ach-cli mcp describe <server>` confirms it with `provider sign-in required`. Do not call
`authenticate`, and do not send the user to sign in again in the tool.

1. Start it in the background, one server at a time:

   ```bash
   LOG="${TMPDIR:-/tmp}/mcp-login-<server>.log"
   nohup ach-cli mcp login <server> --device </dev/null >"$LOG" 2>&1 &
   for i in $(seq 1 20); do grep -q http "$LOG" && break; sleep 1; done; cat "$LOG"
   ```

2. Give the user the link and the code, and wait for them to say they approved; do not poll. The
   log then ends with `Signed in to <server>`.
3. If the server had no tools, reconnect it from the folder of the session (after a 401 the open
   session just works again):

   ```bash
   opencode api experimental.mcp.connect --param server=<server> --param "location[directory]=$PWD" --server <url>
   ```

4. Call one read-only tool of the server from this session.

**In OpenChamber** (`OPENCODE_CLIENT` is `openchamber`), OpenChamber runs its own OpenCode server and
a plain `opencode` command talks to a different one. Find OpenChamber's; the address this prints
is `<url>` below:

```bash
p=$$
while [ "${p:-0}" -gt 1 ]; do
  port=$(ps -o args= -p "$p" | sed -n 's/.*opencode serve .*--port[ =]\([0-9][0-9]*\).*/\1/p')
  [ -n "$port" ] && { echo "http://127.0.0.1:$port"; break; }
  p=$(ps -o ppid= -p "$p" | tr -d ' ')
done
```

Its password is already in the environment: never print it. **Anywhere else**, leave
`--server <url>` out of the commands below.

### Without ach-cli

Only when the user cannot or does not want to install `ach-cli`: an MCP server still works by its
URL, with one sign-in per server; the provider's permission is part of it. Environments, skills,
plugins and agents need `ach-cli`.

1. The user finds the server in {{base}}/console/#/mcp. Never guess its name.
2. Add it and sign in, one server at a time (`<url>` as above). Never add a key or a header.

   ```bash
   opencode mcp add <server> --url {{base}}/mcp/<server>          # --global for every folder
   LOG="${TMPDIR:-/tmp}/mcp-auth-<server>.log"
   nohup opencode mcp auth <server> --server <url> </dev/null >"$LOG" 2>&1 &
   for i in $(seq 1 20); do grep -q http "$LOG" && break; sleep 1; done; cat "$LOG"
   ```

3. Give the user the link and wait for them to say they approved; do not poll. The browser ends on
   a `http://127.0.0.1` page. If it runs on another machine (OpenChamber, SSH) that page does not
   open: the user copies its full address, which never goes in the chat. With the
   `openchamber_secret` tool, call it (action `secret.run`) asking for the address as `CALLBACK_URL`
   and running `curl -sS "$CALLBACK_URL"`. Without it, in OpenChamber the user presses **Sign in** in
   the MCP panel instead; elsewhere they run the sign-in command in their own terminal and paste the
   address there.
4. Call one read-only tool of the server from this session.

Say "installed", never "connected" or "ready", until one read-only call has returned data the way
you will use it: from this session, or with `ach-cli mcp call`. A list or a config file is not proof.
