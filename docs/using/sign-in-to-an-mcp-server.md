# Sign in to an MCP server

## Use the shell from any directory

Your active ACH credential can discover and call a remote tool without local MCP configuration. To look up a contact, start with `ach-cli search zoho contacts`. `ach-cli mcp describe <server>` shows the server's instructions and each tool's required parameters. Copy the tool name into `ach-cli mcp describe <server.tool>` to read its description and parameters. You can pass a JSON object inline or read it from a file. For example, if search returns `mcp-zoho-crm-ro.crm_search_contacts`, run:

```bash
ach-cli mcp describe mcp-zoho-crm-ro
ach-cli mcp describe mcp-zoho-crm-ro.crm_search_contacts
ach-cli mcp call mcp-zoho-crm-ro.crm_search_contacts - -o json < args.json
```

`mcp call` prints what the tool returned, as it returned it. With `-o json` it prints one object with the same fields for every tool:

```json
{"tool":"mcp-zoho-crm-ro.crm_search_contacts","isError":false,"output":{"count":1}}
```

`output` holds the tool's structured content, or its text when there is none, nested as JSON when it is a JSON object or list. When a tool fails, its error goes to stderr and the exit code is 1.

Search takes one or more words, and every word must match the tool or its server. It finds everything your Environments offer, with the MCP tools last (`KIND` `mcp-tool`), those that match by name on top; `--kind mcp,mcp-tool` keeps servers and tools only. When nothing matches, try a single word.

Search and `mcp list --tools` check your server grants on every run and reuse each server's tools for five minutes. Add `--refresh` to read them again. If some servers need your permission, a note on stderr names them (`note: searched 48 of 49 MCP servers; mcp-google-gmail needs your permission`) and the command succeeds when the other servers respond. If every queried server needs it or any query fails for another reason, the command exits nonzero.

If the server asks for provider consent, run `ach-cli mcp login <server> --device` with your personal login. Open the verification URL in any browser, confirm the short code, and approve provider access. The terminal waits for approval; then retry.

On your own computer you can leave out `--device`: the browser opens and returns to the terminal by itself. On Linux without a display (an SSH session, a container, a Coder workspace), `--device` is the default. To use callback paste, run `ach-cli mcp auth <server> --no-browser` and paste the final loopback URL into the waiting terminal.

The browser must be signed in to ACH with the same account as your ACH
profile. If it is signed in as someone else, ACH refuses the sign-in and says
which account you used and which one was expected, both in the browser and in
the terminal. This happens when you sign in as an agent identity (a shared
account such as `ai.run@example.com`) on a machine where your browser holds
your own session: open the authorization URL in a private window and sign in
there as the agent identity. The same applies to `ach-cli login` on an
existing profile; to switch a profile to another account, run `ach-cli logout`
first.

If the account has no access to the server, ACH says so instead of finishing
the sign-in. Ask an administrator to grant the server in one of your
Environments.

If you maintain a device-code client, use the `device_authorization_endpoint`
from ACH's OAuth metadata. Send the MCP server URL (for example,
`https://ach.example.com/mcp/zoho`) in the `resource` form field alongside
`client_id`. Poll the token endpoint at the advertised interval while the
user signs in and approves the provider. The client receives
`authorization_pending` while consent is in progress.

To call an A2A agent, find it with `ach-cli a2a list` or `ach-cli search <words...>` and use
`ach-cli a2a call <agent> '<message>'`. There is nothing to install. A call can take several
minutes; meanwhile the agent's progress messages show on stderr.

## Configure a server in your coding tool

Installing an Environment writes its MCP servers into your tool's
configuration. Each entry points at `https://ach.example.com/mcp/<server>`.
An A2A agent of the Environment appears as an MCP server named
`a2a-<agent>`.

When you install with your sign-in, the entries hold no credential. What gives
it depends on the tool:

| Tool | How a server gets your sign-in |
|---|---|
| Claude Code, Codex, OpenCode 2.6.0 or later | The entry names a command, `ach-cli token`, that prints your current token. There is nothing to sign in to, on any server or agent |
| Pi, Antigravity, an older OpenCode, a client without `ach-cli` | The tool signs in to each server once, with your single sign-on ([below](#a-tool-without-ach-cli)) |

The command needs `ach-cli` 1.5.0 or later on the tool's `PATH` and a valid sign-in
(`ach-cli whoami`). Claude Code runs it only in a folder you trust. An install
with an environment key writes that key into the entries instead.

You need an Environment [installed](use-environments.md) into the tool.

## Give a server permission

Some servers act on your account at another service (for example Google, GitLab
or Zoho). You approve that once per server, and the approval serves every tool
and `ach-cli mcp call`. The install names the servers that need it:

```
        hint mcp-gcp-gke needs your permission: ach-cli mcp login mcp-gcp-gke --device
```

Run that command, open the link in any browser, confirm the code and approve.
Then reconnect the server in the tool, if it was already open:

| Tool | List | Reconnect |
|---|---|---|
| Claude Code | `claude mcp list` | `/mcp` inside a session, pick the server, Reconnect |
| Codex | `codex mcp list` | Start a new session |
| OpenCode | `opencode mcp list` | `opencode api experimental.mcp.connect --param server=<server>` |

OpenChamber runs its own OpenCode server: add
`--server http://127.0.0.1:<port>` with the port of OpenChamber's
`opencode serve` process, or ask the assistant to do it.

A server that waits for your permission shows as connected and has no tools.

## A tool without ach-cli

Any MCP client can use a server by its URL,
`https://ach.example.com/mcp/<server>`, and sign in with your single sign-on;
the approval of the service behind it is part of that sign-in. Finish it in the
browser that opened it. A link copied into another browser or browser profile is
refused.

The browser redirects to `localhost` on the machine where you opened the
authorization link. Over SSH, paste the full final URL into the tool's callback
prompt if it has one, and keep it out of chat and shell history. For a tool that
requires a loopback connection, forward its callback port with
`ssh -L <port>:localhost:<port> <host>` before finishing sign-in.

A web application (one that does not run on your machine) can sign in only if
your administrator [listed its host](../platform/configure-sso.md#oauth-redirect-hosts).

## The tool does not show a server

1. Install again and list again:

    ```bash
    ach-cli environment install
    ```

2. Check that one of your Environments provides it:

    ```bash
    ach-cli environment describe <environment>
    ach-cli search <server> --kind mcp
    ```

If none does, the server is not available to you. A platform admin adds it to
an Environment.

## Errors

| Symptom | Cause | Do |
|---|---|---|
| Every server fails, or `Could not get a token for ACH` | `ach-cli` has no valid sign-in, is older than 1.5.0, or is not on the tool's `PATH` | `ach-cli whoami`; sign in with `ach-cli login`, then reconnect |
| `401` in a tool that signs in on its own | The tool never signed in to that server, or its sign-in is no longer valid | Sign out of that server in the tool, then sign in again |
| `403` | Your teams have no access to that server | Signing in again does not help. A platform admin grants it through an Environment |
| Connected, but no tools | The service behind the server has no permission from you | [Give it permission](#give-a-server-permission) and reconnect. If it stays empty, ask a platform admin |
| `upstream authentication required (HTTP 401)` on every call | Your permission was withdrawn or expired | [Give it permission](#give-a-server-permission) again; the open session works again without reconnecting |
| "this browser did not start the authorization request" | The sign-in finished in another browser than the one that started it, or cookies are blocked for your ACH | Start the sign-in again from the tool |
| A server disappeared | The Environment changed | Install again |

## Leave the entries as the install wrote them

Do not add a header, a key or an OAuth setting to an MCP entry that `ach-cli`
wrote: it can replace the credential, and the next install rewrites the entry.

## Related

- [Use ACH models from Claude Code, Codex and OpenCode](sign-in-from-tools.md)
  for model traffic.
- [Troubleshoot ach-cli](troubleshoot.md).
