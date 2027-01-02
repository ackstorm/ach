# Errors, exit codes, admin commands

## Exit codes (`environment install`, `environment clone`, most network commands)

| Code | Meaning | Do |
|---|---|---|
| 0 | success | |
| 1 | usage or credential error | Read the message; `ach-cli whoami` to check the sign-in |
| 2 | local edits would be lost | Show the user the file; keep it, or `--force` on their say-so |
| 3 | not authorized | No access to that Environment or command: an administrator grants it |
| 4 | wrong Environment for this key | An `ek-` works for its own Environment only |
| 5 | state mismatch | The `.ach/` state does not match the files; `environment status`, then install again |
| 6 | network error | Check the URL in `ach-cli whoami` and the connection; retry |
| 7 | a file `ach-cli` did not install is in the way | A plugin or skill would replace a file that exists with other content. Show the user the file; move it away, or `--force` on their say-so. Also from `local plugin|skill install` and `update` |
| 8 | config read/write error | `~/.config/ach/config.yaml` or the tool's config is unreadable or not writable |

## Common situations

- **A tool or agent call answers `429 quota_exceeded`**: a quota for that MCP server or agent is
  used up: yours, your team's or everyone's, for the day, week or month. The message says which
  and when it resets (`ach-cli mcp call` shows only `Too Many Requests`; `ach-cli a2a call` shows
  the message); `Retry-After` gives the seconds. **`503 quota_unavailable`**: ACH cannot check the quota right
  now; retry later.
- **`ach-cli whoami` says not signed in, or a command returns 401**: sign in again
  ([login](login.md)). When the identity provider refuses a user, their session ends at its
  next renewal and their `ek-` keys within about an hour. With SAML, or a Dex that does not report
  the refusal, the keys work until an admin runs `ach-cli admin keys revoke --owner <email>`.
- **`oauth session: … sign in again from any client`**: the sign-in at the identity provider
  was lost, not ended. One `ach-cli login` (or a sign-in from any other tool) brings every
  tool back. An `oauth session` error ending in `retry`, or `rotation in progress`, needs no
  sign-in: retry. Signing in replaces the sign-in every other tool uses.
- **An Environment is missing from `environment list`**: no access ([environments](environments.md)).
  If the user was just added to an SSO group, run `ach-cli refresh` (or `ach-cli login`)
  and allow a few minutes for the Environment to reconcile.
- **`warning: ach-cli X is older than the server (Y)`** (older CLIs say `does not match
  server`): run `ach-cli upgrade` ([install](install.md)). Commands usually keep working
  until then. An `unknown field` error from the install has this same cause, and older CLIs
  print no warning, so upgrade on that error too.
- **An MCP server from ACH or from `local plugin install` gives no tools in OpenCode**: one
  from ACH needs the user's permission ([mcp](mcp.md)) and another its own sign-in, not a restart:
  OpenCode (checked on 2.6.7) loads added servers and plugins by itself. In OpenChamber, `opencode mcp list` without `--server` describes another
  OpenCode server. An install made in an OpenChamber chat works only in that chat.
- **The install says another install holds the lock**: one is still running in that folder.
  Wait for it, or pass `--lock-timeout 2m`.
- **Install or uninstall fails `refusing to install:` / `refusing to uninstall:`** (exit 1): a path
  in the workspace is a symlink that leaves it. Remove the link or point it inside the folder;
  links that stay inside are fine, and `-g` (global) is exempt from the symlink rule.
  `ach-cli local plugin|skill install|update|uninstall` refuse the same way (`commit:` /
  `uninstall:` ... `leaves the workspace`, exit 1), for example a `.claude` or `.mcp.json`
  linked outside the project.
  `state file tracks "<path>"` (install exit 1, uninstall exit 8) means a recorded target is outside
  the tool's root: restore the config-dir variable used at install time, or remove the state file.
- **The install cannot detect the tool**: pass `--target`.
- **Two plugins write the same file**: by default the second is namespaced with its
  plugin name. `--conflict skip|overwrite|refuse` changes that.
- **Budget exceeded**: `ach-cli whoami` shows spend against the ceiling. Only an
  administrator raises a user's ceiling; a key's own cap is `ach-cli keys budget`.
- **`--verbose`** prints the request headers (credentials redacted): useful to see which
  URL and profile a command really used.

## Admin commands

Only for users on the platform's admin allowlist; everyone else gets `403 not_admin`
(exit 3). They never work with an `ek-` key.

```bash
ach-cli admin list <kind|all>              # environments, plugins, prompts, instructions, skills, marketplaces, bips, models, mcp, a2a, teams, guardrails…
ach-cli admin refresh <kind> <name>        # re-fetch a plugin, skill, prompt, instruction, artifact or marketplace now
ach-cli admin keys list --owner <email>    # every key, any owner
ach-cli admin keys revoke <id> | --owner <email>
ach-cli admin users budget <email> --max-budget <USD> --budget-duration 30d
ach-cli admin users limits <email> --max-keys <N>
ach-cli admin users primary-team <email> --team <team> | --auto   # the one team their spend counts toward
ach-cli admin teams budget <team> --max-budget <USD> --budget-duration 30d
ach-cli environment list --admin                   # every Environment, not only your teams'
```

`admin list` shows sync status per object (`Synced`, `Degraded(<reason>)`, `STALE`),
the first place to look when an Environment's plugin or skill does not show up after a
change. Its `AVAILABLE` column shows a newer commit on the watched branch of a source
pinned to a commit (`-` when none): the upstream changed and the platform still serves
the pinned one until it is promoted. Writing or changing those objects is done in the
platform's GitOps repo, not with `ach-cli`.
