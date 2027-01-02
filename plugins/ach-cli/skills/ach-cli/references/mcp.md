# MCP tools and A2A agents from ACH

## Call from the shell

Start with the action the user needs. For example, to look up a Zoho contact:

```bash
ach-cli search zoho contacts
ach-cli mcp describe <server>
ach-cli mcp describe <server.tool>
ach-cli mcp call <server.tool> - -o json < args.json
```

Copy the tool name from search. Search takes one or two keywords and every word must match the
tool or its server; when nothing matches, search a single word. `KIND` says what each row is:
`mcp-tool` for a tool, `mcp` for a server, `a2a` for an agent. `list --tools` and
`describe <server>` show each tool's required parameters in the `REQUIRED` column (`required`
in JSON); `describe <server>` first prints the server's instructions, which say which tool fits
which request. `describe <server.tool>` lists the parameters with their types and limits:
build the JSON object in `args.json` with only those. You can also pass a quoted JSON object
inline, and omit it for a tool with no arguments. Both commands accept separate
`<server> <tool>` arguments. Discovery prints this form when a dotted name would be ambiguous.

`call` prints what the tool returned. With `-o json` it is always
`{"tool":…,"isError":…,"output":…}`, on one line: read `.output`, which is an object or a list
when the tool returned one, else a string. Use it when a later step needs an id. When a
tool fails, its error is on stderr, stdout is empty without `-o json`, and the exit code is 1:
check it before using the output. Fix the arguments with `describe <server.tool>` before calling again.

Use `ach-cli mcp list` to see the servers, `ach-cli mcp describe <server>` for one
server's instructions and tools, or `ach-cli mcp list --tools` for the full inventory.
Search and `list --tools` check current server grants and reuse each server's tools for five minutes.
Use `--refresh` after a tool change. Servers that need the user's permission appear in one
`note: searched N of M MCP servers; …` line on stderr. Discovery succeeds if the other
servers respond. It exits nonzero if every queried server needs it or a
query fails for another reason.

If a server requires provider consent, ask the person to run
`ach-cli mcp login <server> --device` with their personal login, open the verification URL in any
browser, confirm the short code and approve the provider. On Linux without a display (an SSH
session, a container, a Coder workspace) `--device` is the default. For callback paste, use
`ach-cli mcp auth <server> --no-browser`. Paste the final loopback URL directly
into the waiting terminal. Keep it out of chat and shell history. Retry discovery
with the original credential. A grant is required for both discovery and calls.

The browser must be signed in to ACH as the profile's account. Otherwise ACH
refuses and names both accounts; for an agent identity (a shared account), tell
the person to open the authorization URL in a private window and sign in there
as that account. "<account> has no access to the MCP server <name>" means the
account is not granted that server in any Environment: an administrator has to
grant it.

For an A2A agent, list them or search by name, description or skill, then send a message:

```bash
ach-cli a2a list
ach-cli search <words...> --kind a2a
ach-cli a2a call <agent> 'Review the deployment'
ach-cli a2a call <agent> 'Explain the first finding' --context-id <id>
```

While the agent works, stderr shows its progress messages with the time waited
(`[02:05] Still working...`); `mcp call` shows the messages a server sends the same way.
The reply ends with a `context_id` line: use it for a follow-up. `a2a call -o json` prints
`{"agent":…,"isError":…,"output":…}`. Run these commands from the
user's current directory. Local MCP configuration is optional.

## Use a server inside a configured tool

Installing an Environment writes its MCP servers into the tool's config, enabled, each at
`<platform URL>/mcp/<server>`. With the user's sign-in, Claude Code, Codex and OpenCode (2.6.0 or
later; `opencode --version`, and update an older one) ask `ach-cli` for the credential: there is
nothing to sign in to, and the servers work while `ach-cli whoami` does. Never run `opencode mcp
auth`, `codex mcp login` or `claude mcp login` for them. Claude Code runs the command only in a
folder the user trusts. Pi and Antigravity still sign in to each server on their own.

With no `ach-cli` on the machine, see [Without ach-cli](#without-ach-cli).

List what the tool already has before adding anything: `claude mcp list`, `codex mcp list`,
`opencode mcp list`. Adding a listed server again creates a duplicate under another name.

## A server that needs the user's permission

Some servers act on the user's account at a provider (Google, GitLab, Zoho, Slack, AWS…) and the
user approves that once. The install prints `<server> needs your permission`; in the tool, the server
shows as connected and has no tools. The approval serves every tool and `ach-cli mcp call`.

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
3. If the server had no tools, reconnect it (after a 401 the open session just works again). Claude Code: the user picks it in `/mcp`. Codex: a new
   session. OpenCode, from the folder of the session:

   ```bash
   opencode api experimental.mcp.connect --param server=<server> --param "location[directory]=$PWD" --server <url>
   ```

4. Call one read-only tool of the server from this session. `connected` in a list is not enough.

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

"Could not get a token for ACH", or every server from ACH failing at once: `ach-cli` has no
sign-in or is older than 1.5.0 (`ach-cli --version`). The user signs in ([login](login.md)) or updates
it ([install](install.md)); then reconnect the servers.

## Without ach-cli

`command -v ach-cli` prints nothing. Offer to install it first ([install](install.md)): one sign-in
then covers every server. When the user cannot or does not want to, a server still works by its URL,
and the tool signs in to it on its own, once per server, with ACH single sign-on. The provider's
permission is part of that sign-in.

1. The user finds the server in the console, `<platform URL>/console/#/mcp`. Its address is
   `<platform URL>/mcp/<server>`; never guess either part.
2. Add it and sign in, one server at a time. Never add a key or a header.

   | Tool | Add | Sign in |
   |---|---|---|
   | Claude Code | `claude mcp add --transport http <server> <address>` (`-s user` for every folder) | the user: `/mcp` inside a session, pick the server, Authenticate |
   | Codex | `codex mcp add <server> --url <address>`, in the background like the one below: it starts the sign-in itself | `codex mcp login <server>` to repeat it |
   | OpenCode | below; `<url>` is OpenChamber's server, as above | below |

   ```bash
   opencode mcp add <server> --url <platform URL>/mcp/<server>          # --global for every folder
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

A web application such as ChatGPT or claude.ai takes the same address in its own connector settings.
If it answers `redirect_uris must be loopback http or https on an allowed host`, a platform
administrator has to allow that application first.

A folder installed by someone else names `ach-cli` in its entries. Without it Claude Code and Codex
sign in to each server on their own; OpenCode fails with "Could not get a token for ACH" and needs
`ach-cli` installed and signed in.

## A server the tool does not show

Install again (`ach-cli environment install`), then list again. If it is still missing:

```bash
ach-cli environment describe <environment>    # the MCP servers each Environment provides
ach-cli search <server> --kind mcp            # which of your Environments has it
```

If none of the user's Environments provides it, it is not available to them: say so and
stop. Never invent an MCP URL. A platform administrator can add it to an Environment.

Do not hand-edit an MCP entry the install wrote or add a header or a key to it: the next install
owns it.

## Errors

- **401**: `ach-cli whoami`; if it is not signed in, the user signs in and you reconnect the server.
- **403**: the account lacks access to that server. Signing in again will not help; a
  platform administrator grants it through an Environment.
- **A server missing after the Environment changed**: install again.
