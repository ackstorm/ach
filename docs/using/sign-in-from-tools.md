# Use ACH models from Claude Code, Codex and OpenCode

By default a tool keeps its own model login, and ACH only gives it MCP
servers, plugins and skills. This page sends the tool's model requests
through ACH as well, so they use your ACH sign-in and count against your ACH
budget.

You need to be [signed in](sign-in.md) with `ach-cli login`, not with an
environment key, and `ach-cli` must be on your `PATH`: the tools start it
without your shell, so an alias is not enough.

## Claude Code on your Claude subscription

```bash
ach-cli launch claude                       # add --environment <env> to install first
alias claude='ach-cli launch claude --'     # every claude goes through ACH
```

`launch claude` keeps your Claude login, so your subscription pays Anthropic,
and still sends the model traffic through ACH. While claude runs, `ach-cli`
serves your ACH URL on a local port, adds your ACH sign-in to every request
(renewed before it expires) and passes the rest, your Claude login included,
untouched. `--profile` picks the profile; `--key ek-…` sends that key
instead, so spend also counts on the key and its Environment.

You set nothing yourself. `ANTHROPIC_BASE_URL` and `ANTHROPIC_CUSTOM_HEADERS`
in your shell are ignored with a warning. A Claude settings file whose `env`
sets `ANTHROPIC_BASE_URL` would send claude past ACH, so `launch` stops and
names the file. If your ACH session ends while claude runs, claude shows
`API Error: 401 …`: run `ach-cli login` in another terminal and the next
message works without restarting claude. `/remote-control` stays
unavailable: Claude Code turns it off behind any gateway.

## Codex on your ChatGPT subscription

```bash
ach-cli launch codex                        # add --environment <env> to install first
alias codex='ach-cli launch codex --'       # every codex goes through ACH
```

`launch codex` keeps Codex's own ChatGPT login (its `auth.json`) and sends
the model traffic through ACH, the same way as `launch claude`: a local port
adds your ACH sign-in (or `--key ek-…`) to every request, and Codex's
built-in OpenAI provider is pointed at it for that run only
(`-c openai_base_url=…`, `-c model_provider="openai"`, and
`-c features.enable_request_compression=false`, since ACH reads request
bodies as JSON); nothing is written to
your config. ACH passes your ChatGPT login on to models whose provider is
`chatgpt`, so they run on your subscription. Ask for a model by the name
your Environment lists, with `-m <name>` or `--model <name>`.

`launch codex --models` instead starts Codex on the ACH provider that
`--models` writes (below): no Codex login needed, and `chatgpt` models use
the login you stored with
[`ach-cli subscription login chatgpt`](use-your-chatgpt-subscription.md).

## Claude Code and Codex

Add `--models` when you install:

```bash
ach-cli environment install <environment> --target claude-code --models
ach-cli environment install <environment> --target codex --models --global
```

Codex reads its model provider only from your user config, never from a
project's `.codex/config.toml`, so for Codex `--models` needs `--global` and is
refused without it.

`environment clone` and `launch` take `--models` too, except `launch claude`,
which routes claude through ACH on its own (see above). Without `--models`,
`launch codex` also routes codex through ACH on its own.

Pass `--models` every time you install or `launch` in that folder. A run
without it removes what `--models` wrote, which is also how you go back to
the tool's own login.

### What `--models` writes

The tool gets your ACH as its model endpoint and `ach-cli token` as the
command that supplies the credential.

Claude Code, `.claude/settings.json`:

```json
{
  "apiKeyHelper": "ach-cli token",
  "env": { "ANTHROPIC_BASE_URL": "https://ach.example.com" }
}
```

Codex, `$CODEX_HOME/config.toml` (`~/.codex/config.toml` by default). Codex
runs `command` as a program, not through a shell, so the argument goes in
`args`:

```toml
model_provider = "ach"

[model_providers.ach]
name = "ACH"
base_url = "https://ach.example.com/v1"
wire_api = "responses"

[model_providers.ach.auth]
command = "ach-cli"
args = ["token"]
refresh_interval_ms = 300000
```

### Choose the model

`--models` sets where the tool sends its requests, never which model it asks
for: that choice stays yours. The install ends with the Environment's models and
the flag to start each tool on one:

```
      Models routed through ACH; choose one with claude --model <model> / codex -m <model>
             <model>, <model>, …
```

Start the tool with one of them, or set `model` in the tool's own
configuration to keep it. Without one, Claude Code asks for its own default
model, which your platform may not serve, and Codex takes the first entry of
the platform's model list, which can be an agent rather than a model of the
Environment.

With a model served from Amazon Bedrock, Codex's built-in apps tools have
names longer than Bedrock's 64-character limit and Bedrock rejects the request
(`toolSpec.name ... length less than or equal to 64`). Turn the apps off for
that session with `codex -c features.apps=false`, or set `apps = false` under
`[features]` in your Codex config.

### `ach-cli token`

[`ach-cli token`](../reference/cli.md#ach-cli-token) prints the access
token of the active profile on one line and nothing else. It renews the token
when it is close to expiry. `ach-cli token -o json` adds the token's type and
expiry; `ach-cli token -o headers` prints `{"x-ach-key": "<token>"}`, the shape an
OpenTelemetry headers helper returns; `ach-cli token -o bearer` prints
`{"Authorization": "Bearer <token>"}`, the shape an MCP headers helper returns;
`ach-cli token -o oauth` prints
`{"access_token": "<token>", "expires_in": 3377, "token_type": "Bearer"}`, the OAuth
token response, for a tool that reads the lifetime from its credential command and
asks again before the token expires (a key has no `expires_in`). With
`--url https://ach.example.com` it uses the profile of that ACH, whatever the
active one is.

Any other tool that takes a command for its credential can use it the same
way, with `https://ach.example.com/v1` as an OpenAI-compatible base URL.

## Send usage metrics from Claude Code and Codex

If your administrator turned on the metrics relay, add `--telemetry` to a
global install:

```bash
ach-cli environment install <environment> --target claude-code,codex --telemetry --global
```

Claude Code and Codex then send their OpenTelemetry metrics (lines of code,
commits, pull requests, edits accepted or rejected, tool calls) to ACH, with
`ach-cli token -o headers` as the command that supplies the credential. ACH adds
who you are (`user.email`, your teams as `user.groups`) and passes them on to
your organization's metrics backend; it stores nothing. Both tools read these
settings only from your user config, never from a project's, so `--telemetry`
needs `--global` and is refused without it. OpenCode, pi and Antigravity export
no such metrics: what they spend still shows from the model traffic.

As with `--models`, pass `--telemetry` every time you install globally: a run
without it removes what it wrote. Claude Code writes, in `~/.claude/settings.json`:

```json
{
  "otelHeadersHelper": "ach-cli token -o headers",
  "env": {
    "CLAUDE_CODE_ENABLE_TELEMETRY": "1",
    "OTEL_METRICS_EXPORTER": "otlp",
    "OTEL_EXPORTER_OTLP_METRICS_PROTOCOL": "http/protobuf",
    "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": "https://ach.example.com/otel/v1/metrics",
    "OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE": "delta",
    "CLAUDE_CODE_OTEL_HEADERS_HELPER_DEBOUNCE_MS": "300000",
    "OTEL_METRICS_INCLUDE_SESSION_ID": "false"
  }
}
```

and Codex, in `$CODEX_HOME/config.toml`:

```toml
[otel]
headers_helper = "ach-cli token -o headers"
headers_helper_refresh_interval_ms = 300000

[otel.metrics_exporter.otlp-http]
endpoint = "https://ach.example.com/otel/v1/metrics"
protocol = "binary"
```

The headers helper serves every OpenTelemetry export of the tool: if you also
send its logs or traces to a collector of your own, that collector receives
your ACH credential too.

Claude Code does not re-run the headers helper during a session
([anthropics/claude-code#116040](https://github.com/anthropics/claude-code/issues/116040)),
so its metrics stop when the token it got at startup expires, within an hour; a
new session sends them again.

## OpenCode

OpenCode signs in to ACH with its own plugin and needs neither `--models` nor
`ach-cli`:

```bash
opencode auth login https://ach.example.com   # installs the ACH sign-in plugin
opencode auth login <provider>                # signs you in
opencode service restart                      # OpenCode v2: plugins load when the service starts
```

`<provider>` is the name your platform team chose for ACH; they have it. On
OpenCode v1 the second command is `opencode auth login -p <provider>`.

After the restart, the models of `<provider>` come from ACH.

## Verify

Start the tool and send a prompt. Then:

```bash
ach-cli whoami
```

The spend after `Budget` grows with your requests.

## What you can reach

The models you get are those of the Environments your teams may use, as
listed by `ach-cli environment describe <environment>`.

## Related

- [Sign in to an MCP server](sign-in-to-an-mcp-server.md) for the MCP servers
  of an Environment.
- [Create and manage environment keys](manage-keys.md) for an agent or a CI
  job, which cannot sign in with a browser.
