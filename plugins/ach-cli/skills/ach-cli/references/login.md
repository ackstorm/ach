# Sign in, profiles, tokens

## Sign in

```bash
ach-cli login            # URL from the argument, else ACH_URL, else a prompt
ach-cli whoami           # who you are, your budget and how many keys you may create
ach-cli whoami -o json   # {profile,url,user,auth,budget,keys}; budget and keys are null when unavailable
ach-cli refresh          # after joining an SSO group: pick up its teams, no browser
```

The URL is the platform's base URL (`https://…`). Pass it as the argument when you know
it, or let `ACH_URL` supply it. Single sign-on happens in a browser: on a desktop,
`ach-cli login` opens one and the result comes back on its own. On Linux without a
display (an SSH session, a container, a Coder workspace) it prints a URL and a code to
enter in a browser on any other device; `--no-browser` does the same anywhere. Never rewrite the
host of a sign-in link or of its `127.0.0.1` callback: the sign-in fails.

### Running the login yourself

`ach-cli login` waits up to 10 minutes for the browser, so in the foreground your shell
tool shows nothing until it times out. Start it in the background, read the link from
its log, and hand it to the user:

```bash
LOG="${TMPDIR:-/tmp}/ach-login.log"
nohup ach-cli login "$ACH_URL" --no-browser --profile default </dev/null >"$LOG" 2>&1 &
for i in $(seq 1 20); do grep -q 'Waiting for you' "$LOG" && break; sleep 1; done; cat "$LOG"
```

Replace `"$ACH_URL"` with the URL if the variable is not set. The URL, `--profile` and
`--no-browser` keep `ach-cli` from prompting on a stdin it does not have; it exits by
itself when the code expires. Give the user the URL and code from the output, then wait
for them to say they signed in (do not poll). Check with `ach-cli whoami`; if it is not
signed in yet, `cat "${TMPDIR:-/tmp}/ach-login.log"` shows why (an expired code: run it
again). On Windows, run it from Git Bash.

## Profiles

A profile is a URL plus a credential, in `~/.config/ach/config.yaml`. Most users have
one, `default`.

```bash
ach-cli profile list                 # * marks the default
ach-cli profile show [name]          # its URL and auth (a machine key masked; --reveal prints it)
ach-cli profile list -o json         # [{name,url,auth,current}]; show -o json is one such object, never a key
ach-cli profile use <name>           # make it the default
ach-cli profile rename <old> <new>
ach-cli profile remove <name>        # --force for the default one
ach-cli logout                       # end the session; the URL stays
```

Any command takes `--profile <name>` (or `ACH_PROFILE`) to use another profile once.

Logging in again to a profile keeps its account: ACH refuses a browser signed in as
anyone else and names both accounts. To sign in as an agent identity, open the link in a
private window. To switch a profile to another account, `ach-cli logout` first.

### A machine that cannot open a browser for good (CI, an agent box)

Make an environment key on a signed-in machine (see [keys](keys.md)), then on
the target machine:

```bash
ach-cli profile add ci --url <platform URL> --key ek-…
```

Or skip the config file entirely: with both `ACH_URL` and `ACH_KEY` set, `ach-cli` runs
in "synthetic mode" from those two variables alone. In that mode `login`, `logout` and
`profile` exit 1 on purpose.

## Tokens for other tools

`ach-cli token` prints a fresh access token for the active profile (or its key for a key
profile). It is meant as a credential helper that other tools call; never print it to
the chat yourself. `ach-cli token -o json` prints `{"token","type","expires_at"}` (`type` is
`jwt` or `ek`; `expires_at` is `null` for a key). `ach-cli token -o headers` prints
`{"x-ach-key": <token>}`, the header map an OpenTelemetry headers helper returns
(`environment install --telemetry` writes it into Claude Code and Codex).
`ach-cli token -o bearer` prints `{"Authorization": "Bearer <token>"}`, the header map an MCP
headers helper returns, and `--url <ACH URL>` picks the profile of that ACH instead of the active
one; the install writes both for the MCP servers.
`ach-cli token -o oauth` prints `{"access_token","expires_in","token_type"}`, the OAuth
token response: use it for a tool whose credential command must report the token's
lifetime (`expires_in` is the seconds left; a key has none).
