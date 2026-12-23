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
Use `--refresh` after a tool change. Servers needing sign-in appear in one `warning:` line on
stderr. Discovery succeeds if the other
servers respond. It exits nonzero if every queried server needs sign-in or a
query fails for another reason.

If a server requires provider consent, ask the person to run
`ach-cli mcp login <server>` with their personal login and approve the provider in the browser. Over SSH, the user can run
`ach-cli mcp auth <server> --device`, open the verification URL in any browser,
and confirm the short code shown in the terminal. For callback paste, use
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

Hydrating an Environment writes its MCP servers into the tool's config, enabled. Each
points at `<platform URL>/mcp/<server>` and signs in with the user's ACH single sign-on
(then, for some servers, the provider's own consent screen).

## Check first, then sign in

Always list what the tool already has before adding anything. A server that is listed is
already configured, even when it says it needs authentication: only sign in to it.
Adding it again creates a duplicate under another name.

Signing in here is the tool's own sign-in, once per server. `ach-cli mcp login` is another one,
only for `ach-cli mcp call`: it does not connect a server in Claude Code, Codex or OpenCode.

The Codex and OpenCode sign-in commands wait for a browser and hang the session in the
foreground. Never run them directly: use the recipes below.

| Tool | List | Sign in |
|---|---|---|
| Claude Code | `claude mcp list` | `/mcp` inside a session, pick the server, Authenticate |
| Codex | `codex mcp list` | `codex mcp login <server>` |
| OpenCode | `opencode mcp list` | `opencode mcp auth <server>` |

Codex, one server at a time:

```bash
LOG="${TMPDIR:-/tmp}/mcp-auth-<server>.log"
nohup codex mcp login <server> </dev/null >"$LOG" 2>&1 &
for i in $(seq 1 20); do grep -q http "$LOG" && break; sleep 1; done; cat "$LOG"
```

Give the link to the user and wait for them to say they approved; do not poll. Then
check the tool's list.

### OpenCode

**In OpenChamber** (`OPENCODE_CLIENT` is `openchamber`), OpenChamber runs its own OpenCode server.
A plain `opencode mcp` command talks to a different one: it says "connected" and this session
gets nothing. Find OpenChamber's server; the address this prints is `<url>` below:

```bash
p=$$
while [ "${p:-0}" -gt 1 ]; do
  port=$(ps -o args= -p "$p" | sed -n 's/.*opencode serve .*--port[ =]\([0-9][0-9]*\).*/\1/p')
  [ -n "$port" ] && { echo "http://127.0.0.1:$port"; break; }
  p=$(ps -o ppid= -p "$p" | tr -d ' ')
done
```

Its password is already in the environment: never print it. If this prints nothing, ask the user
to press **Sign in** next to the server in OpenChamber's MCP panel instead.

**Anywhere else**, leave `--server <url>` out of the commands below.

1. From the folder of the install, `opencode mcp list --server <url>` shows which servers need
   sign-in. "No MCP servers configured" right after an install: wait 3 seconds and run it again.
2. Start the sign-in in the background, one server at a time:

   ```bash
   LOG="${TMPDIR:-/tmp}/mcp-auth-<server>.log"
   nohup opencode mcp auth <server> --server <url> </dev/null >"$LOG" 2>&1 &
   for i in $(seq 1 20); do grep -q http "$LOG" && break; sleep 1; done; cat "$LOG"
   ```

3. Give the user the authorization link. If their browser is on another machine (OpenChamber,
   SSH), it ends on a `http://127.0.0.1` page that does not open: they copy that full address.
   It never goes in the chat.
   - With the `openchamber_secret` tool: call it right after giving the link (action
     `secret.run`), asking for the address as `CALLBACK_URL` and running
     `curl -sS "$CALLBACK_URL"`.
   - Without it: in OpenChamber, the user presses **Sign in** in the MCP panel instead. Elsewhere
     they run `opencode mcp auth <server>` in their own terminal on this machine and paste the
     address into its prompt.
4. Check with `opencode mcp list --server <url>`, then call one read-only tool of the server from
   this session. `connected` in the list is not enough.

If the browser shows "OpenChamber cannot finish this sign-in from here", that server was set up
with OpenChamber's **Sign in** button: the user presses that button again. A server shown as
disabled is turned on in the same panel. Never edit its entry.

## A server the tool does not show

Hydrate again (`ach-cli environment hydrate`), then list again. If it is still missing:

```bash
ach-cli environment describe <environment>    # the MCP servers each Environment provides
ach-cli search <server> --kind mcp            # which of your Environments has it
```

If none of the user's Environments provides it, it is not available to them: say so and
stop. Never invent an MCP URL. A platform administrator can add it to an Environment.

Do not add a header, a key, or anything that disables OAuth to an MCP entry hydrate
wrote, and do not hand-edit those entries: the next hydrate owns them.

## Errors

- **401 after signing in**: sign out of that server in the tool, then sign in again.
- **403**: the account lacks access to that server. Signing in again will not help; a
  platform administrator grants it through an Environment.
- **A server missing after the Environment changed**: hydrate again.
- **Remote sign-in**: use the client's callback prompt when available, or forward
  the displayed loopback port to the remote host over SSH.
