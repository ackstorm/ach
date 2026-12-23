# CLAUDE.md — `ach-cli` (internal/cli + cmd/ach-cli)

Navigation hub for the **user-facing CLI**. Read this before touching any
`internal/cli/**` or `cmd/ach-cli/**` code. The repo-root `CLAUDE.md` is the
project hub; this is the CLI subsystem hub. Keep it lean; update it IN THE SAME
COMMIT when CLI behavior/contracts change (same hygiene rule as the root doc).

> **Why this file exists:** the CLI's architecture (unified projection,
> adapter transforms, the local package manager) is non-obvious and we kept
> re-deriving it every session. This captures the hard-won detail + the
> external reference provenance so we stop losing it.

## What the CLI is

Two binaries are built from this tree:

| Binary | Built from | Purpose | k8s deps? |
|--------|-----------|---------|-----------|
| `ach`     | `cmd/ach` | long-running services (operator/platform-api/…) | yes |
| `ach-cli` | `cmd/ach-cli` | user CLI (login, env, repo/plugin/skill) | **NO** |

Both share `internal/cli/*`. `make build-cli` → `bin/ach-cli`.

### ⚠ Hard dependency boundary (the reason `internal/gitfetch` + `internal/contentkit` exist)

`ach-cli` MUST NOT import `k8s.io/*` or `sigs.k8s.io/controller-runtime`.
`sigs.k8s.io/yaml` IS allowed (used in `admin.go`). Go resolves imports
per-package, so any code shared with the operator must live in a package whose
WHOLE import closure is k8s-free:

- `internal/gitfetch` — the git clone/checkout/subtree/auth engine (shared with
  the operator; extracted from `internal/sources/git`).
- `internal/contentkit` — marketplace parse, skill discovery, plugin/skill
  verify, tar safety (extracted from the k8s-tainted `internal/controller/ach`).
- `internal/sourceserr` — k8s-free sentinel errors.

Boundary regression test: `go list -deps ./cmd/ach-cli` must show no
`k8s.io/api` / controller-runtime.

## Command surface

Command groups. `--target` is the platform selector everywhere: a
StringSlice (comma OR repeat), ONE parser (`parseTargets`, pkgcmd.go) shared by
`environment hydrate` and `local`, ids + aliases from `adapter.Lookup`.

```
# agent guide: the embedded plugins/ach-cli skill (package plugins)
ach-cli --skill

# session + profiles
ach-cli login [url] [--profile p] [--no-browser] | logout | whoami | token [-o json|headers|oauth]
ach-cli profile list | show [name] [--reveal] | use <name> | add <name> --url U --key ek-… | rename | remove

# shell access to granted remote tools and agents
ach-cli search [words...] [--kind skill,mcp-tool,…] [--admin] [--refresh]
ach-cli mcp list [--tools] [--refresh]
ach-cli mcp describe <server> [tool] | describe <server.tool>
ach-cli mcp call <server> <tool> [json-object|-] | call <server.tool> [json-object|-]
ach-cli mcp login <server> [--device | --no-browser] (alias: auth)
ach-cli a2a list | call <agent> <message> [--context-id <id>]

# governed remote object (CR-defined, server-mediated)
ach-cli environment list [-o] | describe <env> | fetch <env> <kind> <name> [--file f]
ach-cli environment hydrate [env] [--only plugin|skill|mcp|a2a/<name>] [--dir d] [-g] [--target a,b] [--only-runtime] [--sync] [--dry-run] [--models] [--telemetry]
ach-cli environment clone <env> [dir] --target a,b [--only-runtime] [--models]   # git-clone shape: mkdir ./<env>, refuse non-empty, hydrate; rm the dir it created on failure. Bare `environment hydrate` updates every env recorded under .ach/
ach-cli environment status [env] [-g] [--dir d] [--files] [--offline] [-o] | uninstall <env> [--only kind/name] [--dir d] [-g] [--only-runtime]
ach-cli tui   # full-screen view of the folder (bubbletea): tabs Installed, Add, MCP servers, Context; needs a terminal on stdin and stdout
ach-cli launch <agy|claude|codex|opencode|pi> [--environment <env> | --update-environments] [hydrate flags] [-- tool args]   # runHydrate for that one target only when --environment/ACH_ENVIRONMENT (that env) or --update-environments/--update-envs (hidden alias, same var) (every env recorded under the folder's .ach/, or ~/.ach/ with -g, like bare environment hydrate); then exec.Command the tool in --dir with this terminal; exits with the tool's code, 128+signal when a signal killed it (silent: empty CodedError Msg). On Linux and macOS, when stdin is a terminal ach-cli holds in the foreground, the tool runs as a job (`runJob`, launch_unix.go): its own process group, made the terminal's foreground group, so the tool and not ach-cli leads it (pane UIs such as Ovis find the agent session from that process); Ctrl-C reaches the tool's group only; when the tool stops (Ctrl-Z) ach-cli stops its own group and waits for the terminal before continuing the tool. Otherwise, and on Windows, the tool shares ach-cli's group. Tool looked up on PATH BEFORE hydrating (`agy` starts Antigravity). Shares flags with environment hydrate via hydrateFlags (hydrate.go); no --dry-run/--only/--allow-symlinks/--target. Neither = no hydrate, the tool starts as the folder is (an alias claude='ach-cli launch claude --' must not rewrite the folder on every start). claude, and codex without --models: a loopback reverse proxy (launch_proxy.go) to the profile URL for the tool's lifetime, ANTHROPIC_BASE_URL → it; it sets x-ach-key from resolveCred (refresh under token.lock, JWT cached until 6 min before exp) and drops any other ek-/pk- header, Authorization (the Claude subscription) passes untouched; shell ANTHROPIC_BASE_URL/ANTHROPIC_CUSTOM_HEADERS warned + removed; a Claude settings env.ANTHROPIC_BASE_URL refuses (Claude Code applies it over the process env); --models refused for claude; codex gets `-c openai_base_url="<proxy>/v1" -c model_provider="openai" -c features.enable_request_compression=false` (ACH refuses compressed /v1 bodies) before its own args (its auth.json ChatGPT login passes untouched, OpenAI-shaped proxy errors), codex --models skips the proxy; warns (`claudeTrustWarning`, claude only) when the folder holds native Claude Code plugins and Claude Code does not trust it
ach-cli upgrade [--version X.Y.Z]   # GitHub release (latest by default), sha256 vs checksums.txt, renamed over os.Executable(); Windows renames the running .exe to .old first
ach-cli keys create <env> --name n [--expires 90d] [--max-budget X] [-o] | list [--environment e] [--status …] [-o]
ach-cli keys revoke|suspend|resume <name|id> | budget <name|id> --max-budget X
ach-cli admin list <kind|all> [-o table|json|yaml]     # objects + models|mcp|a2a|teams|guardrails
ach-cli admin keys list [--owner e] [--type pk|ek] [--status …] | revoke <id> | revoke --owner <email>
ach-cli admin users budget <email> --max-budget X | limits <email> --max-keys N | admin refresh <kind> <name>

# local-first serverless package manager (no k8s, no CRD)
ach-cli local repo   add <source> --name <n> [--token] [--auth bearer|basic-oauth2] [--path] | list | remove | update
ach-cli local plugin list [--repo] | install <name@repo>… --target … [-g] [--dir d] [--conflict …] [--dry-run] [--force] [--verbose] | uninstall [--dry-run] | update [--force] | outdated
ach-cli local skill  list [--repo] | install <name@repo>… --target … [--dry-run] [--force] | uninstall [--dry-run] | update [--force] | outdated
```

Every network command takes `--profile`, `--key <ek-…>`, `--verbose`
(`registerCredFlags`, cred.go). Only the list/read commands also take
`-o table|json` (`registerOutputFlag`): `search`, `environment list`, `environment describe`,
`environment status`, `keys list`, `keys create`, `admin list` (also `yaml`),
`admin keys list`, `profile list`, `profile show`, `whoami`, `token`, `subscription status`,
`mcp list|describe|call`, `a2a list|call`. JSON goes out on one line (`writeJSON`).
`mcp`/`a2a` rule: stdout is the result, stderr errors, warnings and progress (`progress`, ui.go: a
spinner on a terminal; without one, only a call's own messages, as `[mm:ss] text` lines), exit 0 or 1, no case per
server; `call -o json` is always `{tool|agent, isError, output}` (`toolOutput`, mcp.go).
Env vars: `ACH_PROFILE`, `ACH_KEY` (same rule as `--key`), `ACH_URL` (login
prefill), `ACH_URL`+`ACH_KEY` together = synthetic mode (no config file),
`ACH_TARGET`, `ACH_ENVIRONMENT`, `ACH_INSECURE`. Config `~/.config/ach/config.yaml`
profiles carry `url`, `key` (a machine profile's ek-) and `oauth`. `keys create`
prints the key once and stores it nowhere; a leftover `keys:` block (saved
copies from ach-cli ≤ 1.1.10) loads into `Profile.StaleKeys`, which `Load`
clears, so it is never read and the next write drops it. An old file with
`pk:`/`ek:` fails to load with a "delete and re-login" hint (no migration).

`keys list` shows the caller's own ek- keys only (`NAME ENVIRONMENT STATUS
EXPIRES ID`), `--status active` by default (`suspended|expired|invalid|revoked|all`).
`keys revoke|suspend|resume|budget` take a key name (looked up on the server,
unique among your non-revoked keys) or an `ekid_…`. Personal (pk-) keys are
not a user concept: they come from `login` and only `admin keys` sees them. `TestHelp_Vocabulary`
(help_jargon_test.go) fails the build if pk-/pk_/pkid_/ek_ appear in help
outside `admin`, or an example says `ach <cmd>` instead of `ach-cli`.

**Errors say what to do next.** Two shared hooks, use them instead of
per-command text: `exit.DispatchAndRender` prints a `hint:` line for a server
error code in `serverHints` (e.g. `environment_not_found` → `environment list`), and
`withUsageOnArgErrors` (root.go) appends the usage line to every bare cobra
arity error (a validator returning a `*exit.CodedError` is left alone).

`env*` = the governed path (platform-api → Dex → hydrate). `local repo`/`plugin`/
`skill` = the local quick path. Files: `cmd/ach-cli/cmd/{env,local,repo,plugin,skill}.go`
(parents) + `pkgcmd.go` (shared install/uninstall/update/outdated RunE for plugin+skill).

**Read-only verbs (mirror the governed path's preview/drift affordances):**
`install`/`uninstall --dry-run` resolve + project (or classify) and print the
plan — written/removed nothing. `outdated` re-resolves each installed ref's SHA
(`manager.ResolveWithCache`, read-only — discards the stage) and reports
`up to date` vs `outdated`. Uninstall's act/preview share one classifier:
`manager.classifyUninstall` → `Uninstall` (acts) and `UninstallPlan` (reports the
per-file `remove`/`modify`/`skip`/`absent` verdict), so the `--dry-run` preview
can never drift from the real removal.

### Output of the workspace verbs (`environment clone`/`hydrate`/`status`/`uninstall`)

One voice, rendered only through `cmd/ach-cli/cmd/ui.go`: a cargo-style
right-aligned 12-col verb column (`Cloning`, `Hydrating`, `Removing`,
`Finished`, `Environment`) framing a git-style per-item list (`+` added, `~`
updated, `-` removed, `!` kept/edited, `✓` installed in status), collapsed to
`… N more (--verbose)` after 8. `Finished` closes every successful run with the
result + elapsed time; the Environment's notice, the engine's `note:`/`warning:`
lines (buffered by the CLI, re-emitted as `Note`/`Warning`) and `hint`s come
AFTER it. Hints: a hydrate (not `--dry-run`) with an OAuth session asks the MCP
servers it added for their tools (`serversWithoutConsent`) and names those that want
the person's permission at their provider; one that writes the Codex instructions hook
(`InstructionLoaderWritten`) prints `codex, then /hooks`; a clone and a first
hydrate with a `pk-` have their own.
Color only on a TTY without `NO_COLOR`. Errors from every command are
`error: <msg>` + `hint: …` (`exit.DispatchAndRender`).
The item list is not tracked by the engine: `hydrate.DiffItems(prev, next)`
derives it from the state before/after (`FileEntry.Source` per
plugin/skill/instruction/artifact; MCP/A2A from the adapter deep-merge keys, so an
MCP server is only ever `+`/`-`, never `~`). `--dry-run` extracts plugins/skills
to the stage (swept on every dry-run exit, failures included, so a dry run
leaves no `.ach/` behind) and renders through a no-write dispatcher (`withDryRun` →
`publishFile` classifies, writes nothing), so its list is the real run's —
`~` included (#205). With several targets, each target's list is printed under
its name unless all are identical (`ui.targetItems`, shared by hydrate and
`environment uninstall`, #204); a target with no change gets its own row (`up to date`,
or `nothing to remove` on uninstall), so the others stay labelled.

`environment status` builds one value, `statusReport` (`buildStatus`, list.go),
and renders it as text (`renderStatus`, then `renderServer`) or as JSON (the
value marshalled as is): a field added to it reaches both. Rule: the JSON
carries what the text shows. `--offline` alone decides whether the server is
asked (`checkServer` fills each Environment's `Server`); `--files` adds the
file rows to the report. Keys are always present: `server` is `null` when the
server was not asked (`--offline`) and `state: "error"` on every Environment
when it could not be asked; the top-level `context` is `null` with `-g`.

The report carries the context cost (`cmd/ach-cli/cmd/context.go`), in whole
estimated tokens: per Environment (`◦ context ~N tokens`) and, in the folder
view, the total of the folder's Environments plus the global ones (`Context`;
the folder view reads `~/.ach` for this). An instruction counts by its size on
disk, a skill by the `name` and `description` of its `SKILL.md` (rows of the
`skills` and `plugins` buckets, and `skills/*/SKILL.md` inside a native
plugin), at 2.7 bytes per token; a plugin's Markdown rows under Claude Code's
rules folder count in full, as instructions. One rule for every figure: it is
the cost of the most expensive tool for what it describes, each file once. An
Environment's figure is its most expensive target (`environmentCosts`); the
folder total (`contextTotal`) is, per target, the union of the files of every
Environment, folder and global, keyed by absolute path, and the largest target
wins; the JSON names it (`context.target`), the text does not, since tools
load nearly the same and the name reads as a tool the user may not run. The
split under the total is for that target, a shared file counting for the first
Environment by name, so it can be lower than the sum of the Environments' own
figures. In the home folder the
folder's Environments are the global ones (`sameDir`). Plugin commands and
subagents are not counted.

`ach-cli tui` (`cmd/ach-cli/cmd/tui.go` the model and keys, `tui_data.go` what
it reads and runs, `tui_view.go` the rendering) is a view over the commands,
with no logic of its own. It reads through the same values the commands print:
`buildStatus` and `checkServer` for the home folder and the folder, the
Environment list and describe calls, the MCP catalog. Every change runs this
binary as a subprocess (`tuiCommand`: `environment hydrate`, `mcp login`), with
`ACH_ENVIRONMENT` and `ACH_TARGET` removed from its environment because the
view names the Environment and the targets itself. A load asks the server in
turn (environments, check, MCP servers) and stops at the first failure. Every
screen names the command it ran or will run on its last line. `tuiDeps` is the
seam the tests replace.

## Architecture: the UNIFIED projection engine

**Both** paths converge on `route.Project`:

- `environment hydrate` → `internal/cli/hydrate/wiring.go` type-asserts the adapter to
  `route.RuleProvider` → `route.ProjectPlugin(adapter.ProjectionRules(), stageDir, plugin)`
  for a plugin, `route.Project(…)` for a standalone Skill.
- local `plugin/skill install` → `manager.Project` (`localpkg/manager/manager.go`)
  → the same two calls (`plugin` = the plugin name, `""` for a skill).

There is essentially ONE transform engine. The only real duplication is the
disk-write mechanics: `hydrate/commit.go` vs `manager/commit.go`. A fix in a
rule/transform corrects BOTH paths at once (this is how the `.toml`-leak and
`.mcp.json`-routing fixes landed in one change).

### The rule model — `internal/cli/adapter/route/`

`route.Rule{FromGlob, ToGlob, Merge, Transform, Prefix, Sep, NameSep,
UserOnlyCommandDir}`. `route.Project` flow (`route.go`):

1. For each staged file, `topLevel := parts[0]` of its source-relative path.
2. `matchRule(rules, topLevel)` → first matching rule (glob on FromGlob).
3. If `rule.Transform != nil`, run it: `(srcRel, in) -> (out, keys, err)`.
4. Write to `ToGlob` destination with `rule.Merge`.
5. Unrouted top-level kinds in `KnownComponentKinds` (`route/kinds.go`) are
   recorded as **dropped** (reported to the user); anything else is silently
   skipped (manifests, README, LICENSE).

`Merge` kinds (`adapter.MergeKind`): `MergeReplace` (file-owned, default),
`MergeDeep` (keyed JSON/TOML merge — settings/MCP).

**Plugin content never lands in a file the user owns.** Every rule's
destination is the tool's own dot-prefixed config dir or file
(`TestProjectionRules_StayInsideToolConfig`, `adapter/conformance_test.go`),
on both install paths. A plugin's top-level `AGENTS.md` has no rule on any
tool: it is not part of a plugin format (Claude Code ignores a plugin-root
`CLAUDE.md`), and routing it would put a plugin author's text, always loaded,
into the user's own `CLAUDE.md`.

**Plugin namespacing** (`route/prefix.go`). `ProjectPlugin` gives every
plugin command and skill the plugin's name (the part before `@<marketplace>`),
so `bro`'s `ladder` cannot shadow a tool built-in or another source's
`ladder` (a git plugin's `branch` did). Standalone Skills and agents are never
prefixed, and `skill == plugin` is not special-cased (`/bro:bro`). A skill's
directory is renamed AND its `SKILL.md` `name:` rewritten (that one line
only): Claude Code registers the frontmatter name as an alias too, so
renaming the dir alone still answered `/ladder`. The form per tool was
measured, not guessed (2026-10-26), except antigravity, taken from
the tools' docs (skills and commands cannot be listed without a login):

| | claude-code | opencode | codex | pi | antigravity |
|---|---|---|---|---|---|
| skill dir + `name:` | `bro:ladder` (Windows: dir `bro-ladder`, name `bro:ladder`) | `bro-ladder` | `bro-ladder` | `bro-ladder` (`:` warns) | `bro-ladder` |
| command | `commands/bro/x.md` → `/bro:x` | `bro-x.md` | `bro-x.md` (codex 0.163 has no prompts) | `bro-x.md` (no subdirs read) | none (dropped) |

opencode ignores `disable-model-invocation` and has no slash invocation for
skills, so its skill rule also emits each such user-only skill as a command
(`UserOnlyCommandDir`) — the skill stays too, so the model may still pick it.

**Migration**: a plain hydrate (no `--sync`) prunes the rows of a plugin or
standalone Skill STILL in the Environment that it no longer writes
(`keptSourceRows` in `hydrate/commit.go` → `Sync`), so a path that moved
is removed, never orphaned; an edited file is kept with a warning. A plugin or Skill that LEFT
the Environment stays `--sync`'s call.

`KnownComponentKinds`: `rules, commands, agents, skills, mcp, .mcp.json,
prompts, AGENTS.md, hooks`. **INVARIANT** (`kinds_test.go`): every FromGlob
first-segment across all adapters MUST appear here; add in the same commit.

### Containment + conflict policies (local installer only)

Enforced in `manager.Project`, NOT in the shared adapter rules:

- **Containment** (`projection_containment_test.go`): write NOTHING outside the
  target's dot-dir, the project-root `.mcp.json` aside. This comes from the
  shared rules (above), not a filter here. We deliberately DROP OpenPackage's
  `root/**/*` catch-all fallback.
- **Read rule**: our inputs start at `plugins/`…`skills/`; a repo-root
  `CLAUDE.md`/`README.md` is NOT a component. A `README.md` INSIDE a skill
  (`skills/<n>/README.md`) IS part of it and rides through.
- **`.md` command scoping**: claude/opencode commands are markdown; a multi-tool
  plugin shipping `commands/*.toml` (another tool's format) must not leak `.toml` into
  `.claude/`/`.opencode/`. The `commands/**/*.md` glob enforces this.
- **Conflict** (`manager/conflict.go`): `--conflict` ∈
  {namespace(default), refuse, replace, skip}; only `MergeReplace` clashes
  count. `namespace` renames via `internal/cli/namespace.Leaf`. With plugin
  namespacing two DIFFERENT plugins no longer clash; only the same plugin name
  from two repos/marketplaces can.

### Files `ach-cli` does not own (both install paths)

A whole-file (`MergeReplace`) destination that already exists with other
content and has no record is the user's own file, or another tool's: it is
refused with `exit.CollisionRefuse` (7) unless `--force`. Identical content is
adopted. Deep writes share their file by key and never refuse.

- `environment hydrate`: `publishFile` (`hydrate/wiring.go`), record = the
  prior state row of that Environment and target, else a row another target
  of the same Environment recorded for the same destination (`sharedRows`:
  `.agents/skills` is written by four targets, so a target added later finds
  their files). `commit.run` hands Render the stage root (`.ach/<env>/tmp`), so
  `sharedRows` and the cross-env skill claims read the Environment's directory
  from the context (`withEnvDir`); a test calling Render directly does not
  exercise that path, so cover them through `commit.run`
  (`commit_envdir_test.go`). After writing its state, a target copies each whole-file hash
  into the other targets' rows for the same destination
  (`commit.refreshSharedRows`), so their next hydrate or uninstall sees no
  local edit. `--dry-run` refuses too. A file missing from disk is always
  written, whatever a row says: there is no edit to protect.
  A sibling Environment's row does not count, so the FIRST hydrate of an
  Environment into a folder (or `-g`) where a sibling installed the same
  plugin at an older revision stops here: hydrate the sibling first, or
  `--force`. Once both have a row, the "disk already equals what we write"
  rule keeps them in step.
- `local plugin|skill install|update`: `refuseUnowned` (`pkgcmd.go`) →
  `manager.CheckUnowned`, record = any `installed.json` entry at that
  location, whatever its target (`ownersAt` matches the same way): several
  targets write `.agents/skills`. Checked for every target before the first
  write or removal.
- `local … update` never writes a path `manager.Uninstall` skipped as
  user-modified: the write is dropped and the old `FileRec` kept. A write
  copies its hash into the same item's records for other targets at that
  location and path (`refreshSharedRecs`), so a shared skill is never taken
  for a local edit.
- `local … uninstall` keeps a whole file another record at that location
  still holds (`heldElsewhere`), so `--target codex` leaves opencode's copy of
  a shared skill. Key-merged files are never held: each install prunes its own
  keys.

### Multi-Environment workspaces — cross-env skill de-collision

Several specialist Environments (slides / sheets / images / frontend) hydrated
into ONE workspace is a supported, intended shape: a bare `ach-cli environment
hydrate` re-hydrates every env recorded under `.ach/` best-effort. State is per-env (`.ach/<env>/state-<platform>.json`) but the
adapter tree is single-path by construction, so the envs **union** in the same
`.claude/` (`state.ResolvePath`'s doc comment is the contract).

The union only collides on one axis: two envs shipping a skill of the SAME
name project to the same `.claude/skills/<name>/`. `state.ForeignSkillNames`
reads the sibling envs' per-platform state and `projectSkills` stages a
claimed name as `<env>-<name>` instead — the incumbent (first hydrated)
keeps the bare name. Two properties worth not re-deriving:

- **Prefixing is at SKILL granularity, not per file** — it is applied to
  `skillstage.Nest`'s name argument, so every file of the skill moves
  together. A per-file check would split a skill across two dirs when the
  incumbent's copy has fewer files.
- **Sticky via our own state** (`s.Skills[].Source`): a name we already
  project prefixed stays prefixed after the other env drops its copy, so the
  name a user types does not flap between hydrates.

The claim set reads the sibling states of every target whose skills rule
lands in the same directory (`skillPlatforms`, from `ProjectionRules`, after
the `--global` remap): codex, opencode, pi and antigravity share
`.agents/skills`; claude-code's `.claude/skills` is its own. NOT covered: `Plugin` (same problem);
artifacts extract to the per-env `<achDir>` so they cannot collide; adapter runtime files are
key-owned deep merges.

**A whole file another Environment of the folder records, for any target, is
never deleted** (`SiblingFiles`, `hydrate/wiring.go`): `environment uninstall`,
`--only` and every prune of a hydrate hand `Sync` the prior state without those
rows. The filter is for the deletion only; the state is rewritten from the
unfiltered rows, or `--only` would forget files it kept. Not covered: a key two
Environments write into one shared config (the same MCP server) goes with the
first uninstall and comes back with the other's next hydrate, because the entry
can carry the uninstalled Environment's key.

### Hydrate state invariants — `Sync` keep set + `--only` merge

- **`hydrate.Sync`'s keep set is per CONTRIBUTION, not per Target**
  (`syncKeep` in `wiring.go`). A prev row survives when the next state still
  records it: any row on the Target for a whole-file row, EVERY key for a deep
  row (else only the uncovered keys are pruned). Keying on Target alone skips a row dropped from a
  SHARED file, so `hydrate --sync` leaves a removed plugin's `.mcp.json` keys
  behind. Do NOT key on `Target+Keys` either: a runtime row whose key set
  GREW would then prune keys Render just wrote.
- **Adapter runtime keys are pruned on EVERY hydrate, `--sync` or not**
  (`commit.step11Sync`): without `--sync` it runs `Sync` over the
  `Adapter` bucket only, so keys the render stopped emitting (the `--models`
  helper after a run without `--models`, an MCP server dropped from the
  Environment) leave the file. They are ACH-generated, never user content.
  The `Instructions` bucket is pruned whole on every hydrate too (ACH-generated
  files). `--sync` widens it to every bucket (plugins/skills/instructions files).
- **The keys ACH writes into a shared config are ACH's: a deep row has no
  local-edit check.** `publishFile` merges our fields in on every hydrate (a
  field we write is restored, a field the user added inside our entry stays)
  and skips the rewrite when the merge would change nothing (`deepHash` →
  `merge.Holds`, on the same document the write merges);
  `syncOne` prunes our keys whatever they hold. Exit 2 and `--force` apply to
  whole files only, as in the local package manager. A per-key drift hash was
  tried and refused hydrates nobody had edited: the recorded hash covered the
  old key set, so a render that dropped and added keys together (one MCP
  server replaced by another, `mcp.<id>` → `mcp.servers.<id>`) never matched.
- **`environment hydrate <env> --only plugin|skill|mcp|a2a/<name>`** (`Opts.Only`):
  installs or refreshes that ONE item and nothing else. `commit.pick` cuts the
  manifest to it (`pickItems`, a ref's name or id; not in the Environment is an
  error), and `composeNextState` MERGES: every bucket is carried forward and
  only the item is swapped.
  - **plugin / skill**: runtime off, extracts just that item, swaps its rows
    (`Item.owns`: `Source==name`, or `<env>-<name>` for a de-collided skill;
    plus any Source the fresh render carries — the per-run stage holds only
    that item). Other items' installed replace-files are collision claims
    (`installedClaims`: raw or namespaced Target) — namespace/refuse act as in
    a full hydrate, skip/overwrite keep the incumbent; a plugin only takes its
    OWN row as publish prior; the runtime-wins MCP drop uses the prior state's
    `Adapter.Files` keys since runtime is not written. A reinstall whose new
    version drops/renames a file leaves the old file on disk untracked (same
    as a non-sync hydrate); a full `environment hydrate --sync` cleans it.
  - **mcp / a2a**: context off (`includeContext`), `RenderRuntime` gets the
    one server, and its key is ADDED to the prior adapter rows (`withServers`)
    so the every-hydrate adapter prune keeps the other servers. An agent is
    the server `a2a-<agent>` (`Item.serverName`). The runtime mirror is not
    rewritten.
  - Instructions/artifacts are refused: they are delivered with the whole
    Environment, never one by one.
- **Picked items (`state.File.Only`).** A target that got the Environment
  through `--only` (no state yet, or a list already) records each item as
  `kind/name`; a target holding the whole Environment has no list and `--only`
  leaves it whole. A hydrate WITHOUT `--only` (named, bare, `launch
  --update-environments`) cuts the manifest to the list (`commit.pick`) and
  then runs as any hydrate, so a folder that picked one server never fills up.
  There is no flag back to the whole Environment: uninstall, then hydrate.
  `environment status` compares only the listed items with the server, each at the
  revision it was hydrated at (`withItemVersion`: `--only` records its item's alone). The
  list is per target (one state file each). State is decoded strictly, so an
  ach-cli older than this field refuses a state file that carries a list.
- **`environment uninstall <env> --only …`** feeds `BuildItemRemoved` to the
  same `Sync`, skipping per-platform states without the item: prev minus the
  item's rows, or minus its key in every adapter row (`withoutServer`; a row
  left with no key goes), and minus its entry in the picked list. Removing the
  LAST picked item returns the all-empty state, so the Environment leaves the
  folder (an empty list would read as "whole" on the next hydrate). Any other
  scoped removal keeps the list (`BuildScopedEmpty` for `--only-runtime`), and
  `cleanupState` keeps a state file that holds a list and no row. On a whole
  Environment the item comes back with the next hydrate.
- `environment uninstall` default removes EVERYTHING hydrate wrote
  (`BuildScopedEmpty(prev, !onlyRuntime, onlyRuntime)`); `--only-runtime` keeps
  context. Once no `state*.json` is left in `.ach/<env>/`, it also removes the
  `lock`, the empty `tmp/`, `.ach/<env>/` and `.ach/` (each only when empty;
  not on `--dry-run`).

### Credential safety — the `.gitignore` block (`internal/cli/gitignore`)

The projected adapter config carries the forwarder bearer / LiteLLM key in
plaintext (project-root `.mcp.json`, `.codex/config.toml`,
`.opencode/opencode.json`, `.pi/mcp.json`,
`.agents/mcp_config.json`). mode `0600`
guards other local users; a `.gitignore` entry guards against an accidental
`git add`/commit. BOTH write paths call `gitignore.Ensure(projectRoot, entries)`
in PROJECT scope only (`--global` writes under the tool's global config dir, no repo):

- `environment hydrate` → `commit.go` `step12bGitignore` (entries = `.ach/` + the
  top-level dir/file of every projected/written file).
- local `plugin/skill install`/`update` → `pkgcmd.go` `ensureProjectGitignore`
  (entries = the top-level dir/file of every installed file).

`gitignore.Ensure` maintains a marker-bounded block (`# BEGIN ach-cli …` / `#
END ach-cli`), preserving any pre-existing `.gitignore` verbatim and
accumulating the sorted, deduped union across runs (idempotent — no rewrite of a
byte-identical file). It ignores **whole hydrated dirs** (`.claude/`, …), not
just credential files, so e.g. `.claude/skills/` is also covered. Best-effort:
a write failure warns but never fails the command. `TopLevelEntry` maps a
written path to its top-level name (`.claude/agents/x.md` → `.claude/`; `.mcp.json` →
`.mcp.json`), and `Ensure` writes every entry of the block anchored (`/.claude/`,
`/.mcp.json`), entries an older ach-cli wrote bare included: a bare name also
ignores it in every subfolder (a plugin's own `plugins/<name>/.mcp.json`).
NOT removed on uninstall (an ignored absent dir is harmless;
removal would need to know what every other Environment ignores). The hydrate engine guards
`toolRoot == ""` so direct-struct unit tests never pollute cwd.

## The 5 adapters + their transforms (`internal/cli/adapter/<id>/`)

Each adapter: `ID()`, `Aliases()`, `Detect()`, `RenderRuntime()` (governed-env
MCP runtime config: the Environment's MCP servers plus each A2A agent's MCP
face `a2a-<agent>` at `<endpoint>/mcp`, via `adapter.RuntimeMCPServers`),
`ProjectionRules()` (the plugin→tool routing). The
`RenderRuntime` path (remote MCP via the ACH forwarder: `url` + an `x-ach-key`
header, or for an OAuth session the `adapter.MCPTokenCommand` in claude-code
`headersHelper`, codex `http_headers_helper` and opencode `identity`;
`references/oauth-client-conformance.md` §4) is **separate** from `ProjectionRules` (local plugin MCP
merge) — don't conflate them. A render lists the other kind of credential in
`FileWrite.Stale`, removed before the merge, so a folder that changes from a key to
a personal session, or back, never holds both.

| input kind | claude-code | codex | opencode | pi | antigravity |
|---|---|---|---|---|---|
| commands | `.md`→`.claude/commands` | `.md`→`.codex/prompts` | `.md`→`.opencode/commands` (T) | `.md`→`.pi/prompts` | drop |
| agents | →`.claude/agents` | `.md`→`.codex/agents/*.toml` (T) | `.md`→`.opencode/agents` (T) | drop | `.md`→`.agents/agents` (T) |
| skills | →`.claude/skills` | →`.agents/skills` | →`.agents/skills` | →`.agents/skills` | →`.agents/skills` | →`.agents/skills` |
| mcp + `.mcp.json` | →`.mcp.json` project-root (T) | →`.codex/config.toml` (T) | →`.opencode/opencode.json` (T) | →`.pi/mcp.json` | →`.agents/mcp_config.json` (T) |
| rules | →`.claude/rules` | drop | drop | drop | drop | drop |
| AGENTS.md | drop | drop | drop | drop | drop | drop |
| hooks | drop | drop | drop | drop | drop | drop |

(T) = has a content Transform. `hooks` is dropped everywhere (documented gap,
asserted in e2e — not a bug).

**Model-endpoint helper wiring (opt-in `--models`, person hydrate only).**
Off by default — the tool keeps its own model login (and a helper that names
`ach-cli` breaks the tool when the binary is only a shell alias, not on PATH).
With `environment hydrate --models` and a PERSON bearer (OAuth JWS or `pk-`;
`commit.renderContext` → `adapter.WithHelperBaseURL`), claude-code additionally deep-merges
`.claude/settings.json` (`apiKeyHelper: "ach-cli token"` +
`env.ANTHROPIC_BASE_URL: <hub>`) and codex adds `model_provider = "ach"` +
`[model_providers.ach]` (`base_url <hub>/v1`, `wire_api responses`,
`[auth] command = "ach-cli"` + `args = ["token"]` (Codex runs `command` as a
program name, not through a shell), `refresh_interval_ms 300000`) to its
`config.toml` — keys tracked, so `environment uninstall` prunes them. Codex
0.171 ignores `model_provider`/`model_providers` in a project
`.codex/config.toml` (it warns "Ignored unsupported project-local config
keys"), so `--models` with a codex target is refused without `--global`
(`hydrateEnv`), and the `Models … add --models` line is not shown for codex in
project scope. Codex's built-in apps tools exceed Bedrock's 64-character tool
name limit; that is documented (`-c features.apps=false`), not written.
Hydrate never writes the tool's `model` either: it is the user's choice, so
`modelsLine` prints the Environment's models (`Result.Models`) and the flag
to start each wired tool on one (`helperTargets`), after a named hydrate and
after the bare form alike.
`Render` calls `RenderRuntime` for an Environment with an MCP server or agent
(`hasDirectRuntime`) or when the helper wiring is on (`wantsHelper`), and
drops a key-merged file with no key, so a models-only Environment gets the
helper wiring and no empty MCP file. Without a model Claude Code
sends its own default name and Codex takes the first entry of `/v1/models`,
which can be an A2A agent. An `ek-` bearer
(agents / CI) NEVER gets it: no interactive login to fall back on. `ach-cli
token` prints the OAuth access token or, for a machine profile, its `key`.

**The browser leg of `login` ends on the server's page.** After the loopback
redirect, `oauthlogin` sends the browser to the AS metadata's `signed_in_uri`
(ACH's "Signed in to ACH" page, in the deployment's theme); a failed sign-in,
and an AS with no such field (an older ACH, an MCP server's own AS under
`mcp login`), get the page `ach-cli` serves itself (`callbackPage`).

**Every refresh goes through `profileBearer` (bearer.go)**, whatever the
command: under `<configDir>/token.lock` it re-reads the profile, refreshes if
the token is still near expiry, and saves the rotated pair. The AS ends a
refresh token once the one it was rotated to is used, so a process that waited
takes the saved pair and never presents the spent token, and the refresh and
the save run detached from the caller's context: a tool that drops the
request that triggered the refresh (the `launch` proxy) must not leave the
profile with a dead refresh token.
A refresh whose answer is lost (transport error) is retried once: the AS
answers the spent token with the pair it issued for 60 s, and with a new
pair after that while the issued one is unused. The error advises
`ach-cli login` only for a bare `invalid_grant` (`oauthlogin.LoginRequired`):
a login replaces the user's Dex token for every other tool. The launch proxy
answers 503 for a retryable failure (`oauthlogin.Retryable`), 401 otherwise.

**Telemetry wiring (opt-in `--telemetry`, `--global` only, any bearer).**
`commit.renderContext` → `adapter.WithTelemetryURL(<hub>/otel/v1/metrics)`;
claude-code deep-merges `otelHeadersHelper: "ach-cli token -o headers"` plus
`env.CLAUDE_CODE_ENABLE_TELEMETRY`, `OTEL_METRICS_EXPORTER=otlp`,
`OTEL_EXPORTER_OTLP_METRICS_{PROTOCOL,ENDPOINT}` and
`OTEL_METRICS_INCLUDE_SESSION_ID=false` into `.claude/settings.json`; codex adds
`[otel] headers_helper` + `metrics_exporter = { otlp-http = { endpoint,
protocol = "binary" } }`. Both re-run the helper every 5 min
(`adapter.HelperRefreshMS`: Claude Code
`CLAUDE_CODE_OTEL_HEADERS_HELPER_DEBOUNCE_MS`, Codex
`headers_helper_refresh_interval_ms`): their 29-min default outlives the
token, which `ach-cli token` refreshes only within 6 min of expiry, and every
export then answers 401. Keys tracked like `--models` (a run without the flag
prunes them). Both tools ignore these in project config (Claude Code drops OTel
env vars from a project's settings; Codex refuses `headers_helper` there), hence
the `--global` refusal in `hydrateEnv`. Both run the helper through a shell
(Codex `http-headers-helper::shell_command`), so the args stay in the string.
Temporality is delta for both: Codex reads
`OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE` only from its environment,
never config, so Claude Code pins `delta` to match and the backend stores raw
deltas (Prometheus `otlp-native-delta-ingestion`, read with `sum_over_time`).
The other three adapters write nothing for it. Server side:
`references/services/forwarder.md` "OTLP metrics relay".

### Instruction delivery (`adapter.InstructionTarget`, `hydrate/wiring_instructions.go`)

Each Instruction of the Environment is written as an always-loaded rules file; the
target is the adapter's `InstructionFiles`, the global path goes through
`RemapGlobalPath`.

| tool | project file | frontmatter | global |
|---|---|---|---|
| claude-code | `.claude/rules/ach-<name>.md` | none | `~/.claude/rules/` |
| opencode | `.opencode/ach/<name>.md` | none | `~/.config/opencode/ach/` |
| antigravity | `.agents/rules/ach-<name>.md` | `trigger: always_on` | `~/.gemini/config/rules/` |
| pi | `.pi/ach/<name>.md` | none | `~/.pi/agent/ach/` |
| codex | `.codex/ach/<name>.md` | none | `$CODEX_HOME/ach/` |

- **Shared loader**: OpenCode needs the absolute glob `<folder>/.opencode/ach/*.md`
  (global `<XDG_CONFIG_HOME>/opencode/ach/*.md`) in `instructions` of `opencode.json`:
  a relative entry is searched only up to the git root, so a project inside an
  Environment folder misses it. Pi needs the
  extension `.pi/extensions/ach-instructions.ts` (global `~/.pi/agent/extensions/`).
  Codex has no setting listing extra instruction files (`developer_instructions` is
  one string a project value overrides, `rules/` is command policy), so it gets a
  `SessionStart` command hook in `.codex/hooks.json` (global `$CODEX_HOME/hooks.json`):
  `cat '<abs>/.codex/ach'/*.md`, no matcher (it also fires on compact, clear and
  fork), `additionalContextLimit` 25000 (default 2,500 tokens). Codex runs a hook
  only after the user approves a hash of its config (command, limit), so the command
  and limit must stay fixed; hydrate prints `codexHookHint`. None of the three
  is recorded in state: each exists exactly while its folder holds a `*.md`, created
  after the files are written and removed after pruning (`tidyInstructionLoader`) on
  hydrate and on uninstall; other entries of the shared file stay. Each is shared by
  every Environment of the folder.
- **State**: `state.Instructions` records the files. It is pruned whole on every
  hydrate (an Instruction that left the Environment loses its file); a recorded file
  missing on disk is rewritten.

### Native plugin delivery (`adapter.NativeTarget`, `hydrate/native.go`)

A plugin the hydrate manifest marks `delivery: "native"` (`ContentRef.Delivery`) is
not projected into files. Its tree is copied unchanged to
`.ach/<env>/native/<tool>/plugins/<plugin>/` (one copy per tool) and registered with
the tool's own plugin system. It writes ONE state row per plugin and tool
(`merge: "native"`, Target = the plugin folder, Hash = `treeHash` of the tree);
`syncOne` routes that row to `removeNative`, which unregisters, deletes the tree and
the folders it leaves empty. Native delivery is not a projection rule: nothing
changes in the per-kind table.

`adapter.NativeTarget` (`adapter/native.go`): `NativeSupports(dir)` (the tree carries
the tool's own plugin manifest), `NativeRegister(ctx, NativePlugin)` (idempotent,
returns the note to show), `NativeUnregister` (idempotent, runs before the tree goes).
A plugin without that tool's manifest gets a
warning and nothing: the plugin is never split into files instead. A missing tool
command (`ErrToolMissing`) warns, records no row, and the next hydrate tries again.

| tool | registration | note |
|---|---|---|
| claude-code | `extraKnownMarketplaces["ach-<env>-<8 hex>"]` (directory source = `.ach/<env>/native/claude-code`) and `enabledPlugins["<plugin>@ach-<env>-<8 hex>"]` in `.claude/settings.json` | loads once the folder is trusted |
| pi | absolute folder in `packages` of `.pi/settings.json` | loads only in a trusted project (`pi -a`) |
| opencode | absolute folder in `plugins` of `.opencode/opencode.json` | loads by itself |
| codex | `codex plugin marketplace add <abs>/.ach/<env>/native/codex`, then `codex plugin add <plugin>@ach-<env>-<8 hex>`; uninstall runs `plugin remove`, then `marketplace remove` | active for the user; Codex may ask to approve the plugin's hooks |
| antigravity | copy at `.agents/plugins/<plugin>/` plus the marker `.ach-native` | none |

Claude Code and Codex key a marketplace by name for the whole user, so the name carries
a hash of the folder path: two folders hydrating one Environment otherwise read each
other's plugin (Claude Code) or the second is refused (Codex).

Checked 2026-11-23 against the real tools, each with one headless session against a
fake model (the request shows what the tool loaded): Claude Code 2.1.330, Codex CLI
0.163.0, OpenCode 2.3.2, pi 1.6.0, Antigravity CLI 1.5.15.

| tool | measured |
|---|---|
| Claude Code | skill offered, SessionStart hook text reached the model, the plugin's local MCP server started. `claude plugin list` does NOT list the plugin ("No plugins installed"): Claude Code reads it in place. Uninstall removes both keys (the file when nothing else is in it) and the next session loads nothing |
| pi | with `pi -a`: the extension's session-start hook ran and its MCP server started. Uninstall stops the hook; a server entry the extension wrote to `~/.pi/agent/mcp.json` stays |
| opencode | `opencode run --standalone`: plugin loaded with no load error, skill offered, hook text reached the model, MCP server started. A plugin must be an OpenCode 2 module (default export with `id` and `setup`, `exports` in `package.json`) |
| codex | `codex plugin list` shows it `installed, enabled`; config gains `[marketplaces.<name>]` and `[plugins."<plugin>@<name>"]`; skill offered and MCP server started; hooks did not run headless (approval needed). Uninstall removes both tables. `plugin remove` exits 0 for an unknown plugin, `marketplace add` of a registered path exits 0, `marketplace remove` of an unknown name exits 1; an unchanged re-hydrate runs no `codex` command |
| antigravity | logged-in `agy -p`: the plugin's SessionStart hook ran; uninstall removes the copy and the `.agents/plugins/` and `.agents/` folders when empty |

Also measured:

- A plugin whose content changes between two hydrates shows as `~ plugin  <name>` and its tree is replaced. For Codex, `codex plugin marketplace add <root>` and `codex plugin add <plugin>@<marketplace>` run again, and that second `plugin add` refreshes the copy in Codex's own cache (`~/.codex/plugins/cache/<marketplace>/<plugin>/<version>/`) even when the plugin's version is unchanged. Claude Code reads the new files in place.
- With `--global` the tree is at `~/.ach/<env>/native/<tool>/plugins/<plugin>/` and the registration is in the tool's user-level file: `~/.claude/settings.json`, `~/.pi/agent/settings.json`, `~/.config/opencode/opencode.json`, Codex's user config (as in project scope), and for Antigravity a copy at `~/.gemini/config/plugins/<plugin>/`. Claude Code and pi load a user-level entry without the trust step, and ach-cli prints no trust note there. `environment uninstall --global` removes the entries and the tree.

Limits:

- Codex installs for the whole user, whatever the hydrate scope.
- Antigravity's copy lives in `.agents/plugins/<plugin>/`, one folder per plugin name for the whole workspace: two Environments holding a native plugin of the same name share it. Uninstalling one puts the other's version there (`siblingPlugin`).
- Claude Code and pi load a project-scope plugin only in a trusted folder. Claude Code keeps trust per exact folder in `~/.claude.json` (`$CLAUDE_CONFIG_DIR/.claude.json`) `projects[<abs dir>].hasTrustDialogAccepted`; a trusted parent does not count, and an untrusted folder drops the plugin silently (`--debug`: "Skipping orphaned enabledPlugins entry"), measured 2026-11-23 on 2.1.330. `environment status` and `launch claude` warn (`claudeTrustWarning`, `claudecode.FolderUntrusted`) when a folder holding native Claude Code plugins is recorded as untrusted; a missing or unreadable config shows nothing.
- Two Environments holding the same native plugin in one workspace load it twice in Claude Code, pi and OpenCode.
- What a plugin writes outside its folder (for example a server entry in pi's `mcp.json`) is not removed by uninstall.
- `claude plugin list` does not show a plugin Claude Code reads in place.

### Global-scope root resolution (`--global`)

`--global` does NOT mean "$HOME-relative". Each agent CLI exposes its own
config-dir env var, and `ach-cli` honors it so installed content lands where
that tool actually reads it. One table drives both write paths:
`internal/cli/adapter/globalpath.go` (`globalScopes` + `RemapGlobalPath`).

| adapter | env var | shape | redirected prefix | NOT redirected |
|---|---|---|---|---|
| claude-code | `CLAUDE_CONFIG_DIR` | dir itself | `.claude/` | `.mcp.json` |
| codex | `CODEX_HOME` | dir itself | `.codex/` | `.agents/skills/**` |
| opencode | `XDG_CONFIG_HOME` | **parent** (`$VAR/opencode/`) | `.opencode/` | — |
| pi | `PI_CODING_AGENT_DIR` | dir itself | `.pi/prompts/` → `.pi/agent/…` | `.pi/mcp.json` |
| antigravity | none | — | `.agents/` → `~/.gemini/config/` (skills, agents, `mcp_config.json`) | — |

Hard-won details — do NOT re-derive:

- **Pi's config dir defaults to `~/.pi/agent`, not `~/.pi` — but only
  globally.** In a project pi reads `.pi/prompts`
  (pi 0.83 `core/prompt-templates.js`); `.pi/agent/` there is read by nothing.
  So the rules write the project layout and `--global` maps just that subdir
  to `.pi/agent/` (`globalScope.subdirs`); `.pi/mcp.json` is outside it. Pi
  reads skills from the cross-tool `.agents/skills` (project and `~`), which
  no adapter redirects. (`ackstorm/agent-profile` documents `~/.pi` — off by
  one level.)
- **Redirection is keyed on the PATH PREFIX, not the adapter.** `.agents/` is a
  cross-tool convention dir that `CODEX_HOME` does not own, so codex's skills
  stay under `$HOME/.agents/skills/`. One adapter can therefore write to two
  roots in a single run. The prefix is read per adapter: Antigravity owns its
  `.agents/` paths, so they go to `~/.gemini/config/`, while codex,
  opencode and pi keep `.agents/skills` under `$HOME`.
- **A relative env value is IGNORED** (falls back to `$HOME`). The real tools
  resolve it against their own cwd, which is not ach-cli's.
- **Anti-churn rule:** when an override resolves to the location the relative
  form already names (`XDG_CONFIG_HOME=$HOME/.config` — very common), the
  RELATIVE form is returned. Recorded destinations are what `Sync`'s
  set-difference compares, and Render (write) precedes Sync (delete), so
  flipping relative→absolute for the same file would make Sync delete what
  Render just wrote.
- **Recorded destinations MAY be absolute under `--global`.** Join them with
  `adapter.ResolveDest`, NEVER bare `filepath.Join`. Applies to
  `state.FileEntry.Target` and `store.FileRec.RelPath`. An absolute target must
  sit under that adapter's `adapter.GlobalRoot`; `state.ValidateState` refuses
  any other, and every `Load` caller applies it.
- **Project scope never follows a link out of the workspace.** Hydrate and
  uninstall refuse (`refusing to hydrate:` / `refusing to uninstall:`, exit 1) a
  path that resolves outside the workspace, naming it; links staying inside are
  allowed. `--global` is exempt from the symlink rule, not from target
  validation. A tmp link is discarded, never followed. `Sync` is all or nothing
  on a containment refusal, and `environment uninstall` validates every per-platform
  state before removing anything. `ach-cli local plugin|skill install|update|
  uninstall` follow the same rule in `manager.Commit`/`manager.Uninstall` (they
  take `global`; `UninstallPlan` too): every destination is checked before the
  first write, merge, delete or prune, so a refusal leaves nothing behind;
  `update` and multi-target `install` check all targets before touching any.
- **Conflict namespacing is rooted to the configured destination.** An absolute
  config root whose name contains `skills` must not be mistaken for the
  adapter's `skills/<name>/` route when the resource leaf is prefixed.
- **Sync cleanup is boundary-safe.** `environment hydrate --sync` prunes empty
  directories only beneath its known ACH and tool roots. Redirected external
  config roots remain intact after managed files are removed; stale empty
  directories there are harmless and are not traversed.
- The remap MUST stay downstream of `route.Project` — its T-01-01 guard rejects
  absolute destinations and is what proves the path is `..`-free before a root
  is prepended.
- **Known ceilings:** `OPENCODE_CONFIG` (a file) and `OPENCODE_CONFIG_DIR` (a
  dir, additive per `paths.ts` but replacing per `global.ts` — verify against
  the real binary first) are NOT honored. Changing a config-dir variable between
  runs makes an absolute state row from the old value fail with `state file
  tracks ...` until the variable is restored or the state file removed.
- `ach-cli` only READS these vars; it never sets them. If your shell does not
  export the var, `--global` behaves exactly as before.

### Transform provenance — WHO is the reference

Every transform is written against the TARGET TOOL'S OWN documentation and
verified against the real binary. **Never port code from a third-party
project** (copying one in means honouring its license in `NOTICE`). The codex transforms (`codex/transform.go`)
were rewritten clean-room from the Codex docs on 2026-10-28 for that reason.

- **Codex** — https://developers.openai.com/codex/config-reference
  (`[mcp_servers]`: `bearer_token_env_var`, `http_headers`, `env_http_headers`,
  `startup_timeout_sec`) and the Codex custom-agent TOML docs.
- **ccplugin** — `~/workspace/local/ccplugin`, ACKstorm's own Python project, supports
  claude/opencode. `transforms.py` / `paths.py` / `mcp_config.py`.

### Status vs the references

**Faithful:** claude (no-op canonical), codex (field-lift + bearer/header
surgery per the Codex config reference).

**opencode MCP — OpenCode 2 format only, under `mcp.servers`; CONVERTS
per-entry shape (`opencodeMCPConvert`), NOT a bare rename.** Contributed keys
are `mcp.servers.<id>` (`adapter.OpencodeMCPKeyPrefix`; hydrate's `mcpOpencodePrefix`
parses them, and an item's name is `<id>`, never `servers.<id>`). Source of truth:
`anomalyco/opencode` v2.3.2, `packages/schema/src/mcp.ts` (`RemoteConfig`:
`type:"remote"`, `url`, optional `headers`, `oauth`, `disabled`, `timeout`;
`LocalConfig`: `type:"local"`, `command` string array, optional `cwd`,
`environment`, `disabled`, `timeout`) and `packages/schema/src/config/mcp.ts`
(`mcp: {timeout?, servers?}`). There is no `enabled` field: a source
`enabled:false` or `disabled:true` becomes `disabled:true`, otherwise nothing is
emitted. Conversion: stdio `{command,args,env}` → `{type:"local",
command:[cmd,…args], environment}`; remote `{url|type:streamable-http,…}` →
`{type:"remote", url, headers}`. Non-schema fields (description, …) dropped;
`type` normalized (streamable-http→remote); header/`environment` values have
env-var refs rewritten `${VAR}`→`{env:VAR}` (`convertEnvVarSyntax` — opencode
does NOT understand `${VAR}`, so a verbatim API-key ref would reach it
un-interpolated; ACH rewrites only the wrapper, never reads the secret).
Markdown agents under `.opencode/agents/` are decoded by OpenCode with the V1
frontmatter schema, so `tools: {name: true}` stays. **Lesson: validate adapter
output against the real tool's schema — OpenPackage's `{mcpServers→mcp}` rename
is not ground truth.**

**Checked against the real tools (2026-11-21)**
- OpenCode 2.3.2: `opencode mcp add <name> --url <u>` itself writes
  `{"mcp": {"servers": {"<name>": {"type": "remote", "url": "<u>"}}}}`, the shape
  the adapter emits; `opencode debug config` parses the adapter's output with no
  diagnostic and `opencode debug agents` lists a `.opencode/agents/*.md`
  subagent. An unknown key such as `enabled` is dropped silently, and an entry
  with an unknown `type` is dropped whole. `opencode mcp list` prints "No MCP
  servers configured" in a container without a login even for a server written
  by `opencode mcp add`, so it is not a usable check there. A running
  server loads an MCP server or a plugin folder added to the project or global config,
  and reloads a plugin whose files change, without a restart (measured on 2.6.7);
  an MCP server stays `needs_auth` and gives no tools until its own sign-in.
- OpenChamber 2.11.2 runs its own `opencode serve --port <n>`, apart from the
  background service `opencode mcp list|auth` uses. A sign-in through the service is
  stored but OpenChamber's server keeps `needs_auth`; `opencode mcp auth <name>
  --server http://127.0.0.1:<n>` connects it at once. Its session shells carry
  `OPENCODE_CLIENT=openchamber` and the server's `OPENCODE_PASSWORD`; the port is only
  in the server's command line. OpenChamber's Sign in button writes an `oauth` block
  into the entry in `opencode.json`; `--server` writes nothing.
- Antigravity CLI 1.5.14: `~/.gemini/config/mcp_config.json` loads, with
  `serverUrl` and also with `url` + `"type": "http"`; `agy mcp add` writes only
  that user file (`{"disabled": false, "serverUrl": …}`) and has no scope flag.
  `agy mcp list` does not show servers from a project `.agents/mcp_config.json`,
  trusted workspace or not; the docs (antigravity.google/docs/mcp) name that file
  as the workspace configuration, and whether a signed-in session loads it is NOT
  verified. Skills and subagents cannot be listed without a login. Whether
  Antigravity interpolates a plugin MCP entry's `${VAR}` is not verified.

- Instruction loading, checked by sending a request to a fake OpenAI-compatible
  server and looking for the text in the request body. OpenCode 1.19.6 (npm
  `opencode-ai`; no 2.x is published there): the entry `.opencode/ach/*.md` in a
  project `opencode.json` loads (relative to the project root; `ach/*.md` does
  not), and so does `~/.config/opencode/ach/*.md` or an absolute glob in the
  global one; an entry that matches nothing is silent. `opencode debug config` does
  not expand globs. Pi 1.6.0 (`@earendil-works/pi-coding-agent`): the extension
  loads from `.pi/extensions/` only in a trusted project (`-a`; untrusted is
  silently not loaded) and from `~/.pi/agent/extensions/`; the text reaches the
  system prompt once per request over two turns; a missing or empty `.pi/ach/` is
  silent; `import.meta.url` and `__dirname` both work.
- Instruction loading in a folder per Environment (`env/` hydrated, tool started in
  `env/proj`), checked 2026-11-22 the same way. OpenCode 2.3.2 (GitHub release
  binary): every case above behaves as on 1.19.6; a relative entry in `env/` is
  missed when `proj` is a git repo or no git exists (1.19.6: missed only with git),
  an absolute one always loads. Claude Code 2.1.330 (npm, `ANTHROPIC_BASE_URL` at a
  fake server, no login): loads `.claude/rules/*.md` from the folder and from every
  parent folder. Pi 1.6.0 loads `.pi/extensions/` only from the folder it starts in.
- Antigravity 1.5.15 (`agy -p`, signed in), checked 2026-11-23 with canary words:
  `.agents/rules/*.md` with `trigger: always_on` loads in the folder and from parent
  folders up to the git root (a project `env/proj` that is a git repo misses
  `env/.agents/rules`); a rule file without the frontmatter is ignored. Global
  `~/.gemini/config/rules/` not checked live.
- Codex instruction hook, checked 2026-11-23 on codex-cli 0.163.0 and 0.171.0 with a
  ChatGPT login (`codex exec`): an approved `SessionStart` hook's plain stdout reaches
  the model; an unapproved one is skipped silently (`--dangerously-bypass-hook-trust`
  overrides, tests only). Project `.codex/` folders are read from the cwd up to the
  git root only (`config/src/loader/mod.rs` `discover_project_layers`) and only in a
  trusted project: with `env/.codex/hooks.json` and a git repo `env/proj`, Codex in
  `env/proj` ran only the project's hook. `projects.<path>.trust_level` cannot be
  set with `-c`; test with a scratch `CODEX_HOME` whose `config.toml` trusts the path
  (`auth.json` symlinked).

**Deliberate divergences (keep):**
- codex `codexAgentTOML` drops `mcp_servers` from agent frontmatter (OpenPackage
  lifts it) — security hardening (no plugin-injected MCP registrations).
- opencode color→hex (`normalizeOpencodeColorField`) + command-frontmatter
  whitelist (`opencodeCommandFrontmatter`) — NOT in OpenPackage; added because
  opencode *strictly* validates `color` and chokes on claude's
  `argument-hint: [a] [b]` (invalid YAML). Verified empirically.
- containment: drop OpenPackage's `root/**/*` fallback.

**Hand-ported transforms (chosen over a data-driven port of the references):**
- ✅ **opencode agent tools** lowercase + rename map (`AskUserQuestion→question`,
  `NotebookEdit→notebook`, `ExitPlanMode→exitplan`) — `normalizeOpencodeToolName`
  in `opencode.go`. opencode's tool registry is lowercase; a PascalCase `Read`
  would not resolve. Verified live.

**Deliberately NOT doing** (fragile): OpenPackage/ccplugin body-regex rewrites
(`~/.claude/`→another tool's dir, `Bash`→`BashTool` via word-boundary regex over
arbitrary markdown) — mutates prose, edge-case-prone.

## `internal/cli/localpkg/` — the local package manager

- `source/source.go` — `Parse(ref)` over `github:owner/repo[#ref]`,
  `git:https://…[#ref]` (local paths are rejected — not yet supported). Derives clone URL + default `AuthScheme`
  (GitLab host → `AuthBasicOAuth2`, else `AuthBearer`). `GitLabHost` is also what lets `repo add` fall back to
  `GITLAB_TOKEN`: a `git:` source on any other host takes a token from `--token` only.
- `store/store.go` — local state under `~/.config/ach/local/`:
  `repos.json` (`hasToken:true` only — **token NEVER stored here**),
  `credentials.json` (mode `0600`, `{repo: token}`), `installed.json`
  (`{ref, repo, name, kind, target, dir|global, resolvedSHA, files:[{relPath,hash}]}`
  — the files ledger drives clean uninstall; designed as a superset of an
  Environment CR for future GitOps export). An install is keyed by ref + kind +
  target + location (`dir`, absolute, or `global` for `-g`; `location` in
  `pkgcmd.go`): `update`/`uninstall` and the ownership checks see only the
  current `--dir`/`-g` location's records, `list`/`outdated` show all with a
  LOCATION column. A record with neither field matches every location.
- `discover/discover.go` — repo capability detection (the 4 lenses:
  plugin-marketplace / skill-marketplace / direct-plugin / direct-skill),
  reusing `contentkit` parsers.
- `manager/manager.go` — install/uninstall/update orchestrator:
  `source → gitfetch → discover/contentkit verify → extract → route.Project →
  store`. `FetchCache` (`NewFetchCache`) memoizes git fetches per-invocation
  (keyed url+ref+subtree+scheme) — whole-repo cloned ONCE, then plugin/skill
  subtrees sliced from the cached tar (`contentkit.SliceSubtree`,
  `keepLeafDir=false` plugin / `true` skill). Measured 5.8× on the 17-plugin
  ackstorm install. `ResolveWithCache` is the cached entry; `Resolve` is the
  nil-cache wrapper.

## Server contracts the CLI depends on

- **Environment version.** A full hydrate fetches `POST /platform/hydrate/version`
  (`{version, items[{kind,name,rev}]}`) before writing and records it as
  `envVersion` in each target's state (`--only`/`--only-runtime` keep the old
  one; a failed fetch records nothing and the hydrate goes on). `environment
  status` fetches it again per Environment and diffs the item maps
  (`versionChanges`): `+`/`-` membership, `~` a moved revision. `--offline`,
  `--files` and `-o json` never call the server.
- **Environment visibility.** `environment list` (`GET /platform/environments`)
  shows only the Environments the caller's teams are authorized for, admins
  included. `environment list --admin` sends `?all=true`, the admin-only full
  inventory (403 `not_admin` otherwise); `admin list environments` always does.
  `environment describe`, hydrate and the console reads let an admin read any
  Environment. `keys create` stays team-scoped: the `ek_` mint has no admin
  bypass. The console's Environments tab mirrors this (admin-only "Show all
  environments" toggle).
- **`search [words...] [--kind k,…]`** (`search.go`) is the only search. It matches
  client-side every item of that same list by name, plus the descriptions the gateway
  gives for MCP servers and agents, plus the MCP tools (`mcp-tool`, the only kind that
  opens servers). Every word must match; one row per thing.
  `environment|mcp|a2a search` are hidden shortcuts with fixed kinds
  (`newSearchShortcut`), never a second implementation. `--admin` adds other teams'
  Environments; tools always come from the caller's own.
- **Version warning.** Every API response behind Authn carries
  `X-ACH-Server-Version`; `ach-cli` warns on stderr, once per run, when it is
  OLDER than the server (`hint: upgrade with \`ach-cli upgrade\``). A newer CLI
  is not warned; a version that is not plain major.minor.patch (`dev`) is not
  compared.
- **Strict hydrate manifest.** `internal/cli/manifest` decodes
  `POST /platform/hydrate` strictly, so a new response field breaks every older
  `ach-cli`: add it to `ContentRef` and release the CLI first.
- **Model limits.** `runtime.models[].limits` (`{context, output}`, either key
  absent when unknown, no defaults) comes from `litellm.CapsCache`
  (`DeploymentCaps`, aliases resolved), the same view as the per-user OpenCode
  config; a LiteLLM failure omits it and hydrate stays 200.
- **Targets without `--target`** (`resolvePlatformsOrAutodetect`): `ACH_TARGET`,
  else the targets the Environment is already hydrated for in that scope
  (`recordedTargets`: `.ach/<env>/state-<target>.json`, `~/.ach/` under `-g`;
  a state file of a target with no adapter is skipped), else the one agent
  detected in the workspace (none or several is an error). The same for a named
  hydrate and for the bare form, which reads the Environments from the same
  `.ach/` (`stateRoot`). `environment clone` requires `--target` (an empty
  folder has nothing to detect).
- **State layout.** `.ach/<env>/state-<platform>.json` is the only workspace
  state layout; there is no `ach.yaml` and no state migration.

## Build / test / gotchas

- Host has NO Go — `make build-cli`, `make test-unit`, `make qa-lint-changed`
  auto-route into the `ach-devtools` container. golangci is NOT on raw PATH; use
  `make qa-lint-changed` (don't call `golangci-lint` via `./scripts/dev.sh`).
- **Host `bin/ach-cli` reads host `~/.config/ach/local/`; the devtools
  container does NOT see host config.** Smoke-test the local package manager with
  the HOST binary, not inside the container.
- SPDX header on every new `*.go`: `// SPDX-License-Identifier: Apache-2.0`.
- **A file the user may also edit is rewritten only through
  `state.RewriteFile`** (tool config, `.gitignore`):
  it re-reads the file just before the rename and re-runs the merge when an
  editor saved it in between, so the save is kept. The `<achDir>/lock` flock
  only excludes other `ach-cli` runs. `state.WriteAtomic` alone is for files
  ACH owns outright (state, whole-file replace, the store).
- Memory rule: smoke-test the built `ach-cli` before any release — the gates
  miss the localpkg path.

### Failure modes we have actually hit

- **`.mcp.json` not installing** ("doesn't install mcp"): root `.mcp.json`
  (Claude Code's standard MCP location, distinct from the `mcp/` dir) needs its
  own rule in every adapter → runtime-config deep-merge. For **claude** the
  target IS the project-root `.mcp.json` (the file claude actually reads — NOT
  `.claude/settings.json`); the local-installer containment filter
  (`manager.Project`) allows exactly that one root file. Fixed; pinned by
  `TestProject_RootMcpJson_Routed`.
- **`.toml` leaking into `.claude`/`.opencode` commands**: fixed by the
  `commands/**/*.md` glob (claude/opencode).
- **`slice subtree "." empty`**: a whole-repo plugin entry (`source: "."`) must
  serve the cached repo tar directly, not slice — see the `path.Clean(Subtree)`
  switch in `resolvePluginMarketplace`.
- **Root-file overwrite**: no rule targets a project-root file other than
  `.mcp.json`; never write the user's `CLAUDE.md`/`README.md`.
