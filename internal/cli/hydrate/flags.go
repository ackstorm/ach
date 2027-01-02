// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/ackstorm/ach/internal/cli/conflict"
	"github.com/ackstorm/ach/internal/cli/state"
)

// Opts carries every engine flag the §6.7 14-step orchestrator
// consumes. The shape mirrors cmd/ach-cli/cmd/hydrate.go's
// hydrateInputs (Phase 6 D-09 surface-form) but extends with the
// Phase 7 engine flags from D-03.
//
// Fields are grouped: target selectors → scope filters → behavior
// toggles → I/O / locking → transport bag → test seams.
//
// Run(ctx, opts) is the single public engine entry point per
// CONTEXT.md `<code_context>` Integration Points #2. Callers
// construct an Opts directly; cmd/ach-cli/cmd/hydrate.go's D-03
// refactor wires cobra flags into this struct.
type Opts struct {
	// --- target selectors ---

	// Environment is the target Environment name. REQUIRED for pk_
	// credentials (D-12 / spec §5.7); OPTIONAL for ek_.
	Environment string

	// Platform is the adapter id. Empty → autodetect via the adapter
	// registry's Detect(). Multi-match autodetect
	// exits 1 with the candidate list.
	Platform string

	// Global selects $HOME/.ach/<env> scope instead of
	// <cwd>/.ach (spec §8.1). state.ResolvePath dispatches on this.
	Global bool

	// --- scope filters (STATE-10) ---

	// NoRuntime opts OUT of the default runtime wiring: context is still
	// reconciled, but the Environment's direct mcp/a2a endpoints are NOT
	// written to the adapter runtime-config (no credential lands on disk).
	// Mutually exclusive with OnlyRuntime (caller layer enforces).
	NoRuntime bool

	// OnlyRuntime restricts the diff to runtime entries only
	// (engine treats OnlyRuntime as having precedence over NoRuntime
	// per spec §6.3).
	OnlyRuntime bool

	// Models opts a PERSON hydrate (OAuth / pk_) into the model-endpoint
	// helper wiring (Claude Code `apiKeyHelper` + ANTHROPIC_BASE_URL, Codex
	// model_provider). Off by default: the tool keeps its own model login.
	Models bool

	// Telemetry wires the tools that export OpenTelemetry metrics (Claude
	// Code, Codex) to send them to the Hub's /otel/v1/metrics relay, with
	// `ach-cli token -o headers` as the credential. --global only.
	Telemetry bool

	// Only hydrates just this item and nothing else of the Environment: no
	// --sync, state MERGED into the prior state instead of replacing it.
	Only *Item

	// Whole installs the whole Environment and drops the picked list a target
	// keeps from earlier --only runs. Off, that target gets its picked items.
	Whole bool

	// EnvVersion is the Environment version fetched before this run: a full
	// hydrate records it in state, --only just its item's revision. Nil leaves
	// the recorded version as is.
	EnvVersion *state.EnvVersion

	// --- behavior toggles ---

	// Sync enables STATE-05 inverse-merge deletion of state entries
	// missing from the fresh manifest. Deepest-first; preserves
	// drift-bearing files with stderr warning (D-16).
	Sync bool

	// Force overrides STATE-03 environment guard (exit 4), STATE-04
	// drift refusal (exit 2 → write anyway), and STATE-02/09 schema
	// mismatch (exit 5 → treat state as empty and rewrite).
	// Single flag, multiple bypasses by design (CLI spec §6.7).
	Force bool

	// Conflict selects how cross-plugin destination collisions are
	// resolved during the projection leg. Default conflict.Namespace.
	Conflict conflict.Policy

	// DryRun extracts plugins/skills to the swept stage root and renders,
	// but publishes no file, runs no sync and skips step 12 (state write).
	// Result.Changes is what the real run would report.
	DryRun bool

	// AllowSymlinks relaxes the SAFE-01 tar policy's symlink reject
	// (CLI spec §6.4). Default false — symlinks are dropped from
	// archives. Documented as an unsafe escape hatch.
	AllowSymlinks bool

	// --- I/O / locking ---

	// Output is the workspace root override. Empty → use cwd in
	// workspace scope, or $HOME/.ach in global scope. The engine
	// passes (Output, Environment, Global) to state.ResolvePath
	// to derive <ach-dir>.
	Output string

	// Wait selects lock.AcquireWait — block indefinitely (subject to
	// ctx cancellation) until the workspace lock is granted. Mutually
	// exclusive with LockTimeout (caller layer enforces).
	Wait bool

	// LockTimeout caps the wait at the supplied duration; selects
	// lock.AcquireWithTimeout. Zero with Wait==false selects
	// lock.AcquireFailFast.
	LockTimeout time.Duration

	// --- transport bag ---

	// BaseURL is the platform-api root the manifest fetcher targets.
	// Caller layer resolves from ACH_URL or config (D-11).
	BaseURL string

	// Bearer is the resolved credential (pk-<…> or ek-<…>) for the
	// POST /platform/install Authorization header. Caller layer
	// resolves per D-11 mutex / D-12 pk- + --environment gate.
	Bearer string

	// --- behavior + test seams ---

	// Verbose mirrors `--verbose` — drives the Result-summary stderr
	// emit at end of Run (CONTEXT.md Integration Points).
	Verbose bool

	// Stdout / Stderr are I/O seams for testability — the cobra
	// layer wires cmd.OutOrStdout / cmd.ErrOrStderr; tests pass
	// bytes.Buffer. Both default-via-zero to os.Stdout / os.Stderr
	// when nil (commit.go normalizes).
	Stdout io.Writer
	Stderr io.Writer

	// --- DI seams (07-W5-01 gap closure) ---

	// Extractor is the concrete extractor impl that drives steps 7-9
	// of the §6.7 14-step commit sequence (FetchContent +
	// StageAndPublish). Production callers (cmd/ach-cli/cmd/hydrate.go
	// runHydrateEngine) supply hydrate.NewWiring's first return value;
	// unit tests leave nil to exercise the W1 stub fall-through in
	// commit.run().
	Extractor Extractor

	// AdapterDispatcher is the concrete dispatcher impl that drives
	// step 10 of the §6.7 14-step commit sequence (Lookup + Render +
	// SAFE-04 cascade). Production callers supply hydrate.NewWiring's
	// second return value; unit tests leave nil to exercise the W1
	// stub fall-through in commit.run().
	AdapterDispatcher AdapterDispatcher
}

// Item names one item of an Environment: --only <kind>/<name>.
type Item struct{ Kind, Name string } // Kind: kindPlugin | kindSkill | kindMCP | kindA2A

// ParseItem parses --only: "plugin/<name>", "skill/<name>", "mcp/<name>" or
// "a2a/<name>". Instructions and artifacts are refused: they are delivered
// with the whole Environment, never one by one.
func ParseItem(s string) (*Item, error) {
	kind, name, ok := strings.Cut(s, "/")
	if !ok || !slices.Contains([]string{kindPlugin, kindSkill, kindMCP, kindA2A}, kind) || name == "" || strings.Contains(name, "/") {
		return nil, errors.New("--only must be plugin/<name>, skill/<name>, mcp/<name> or a2a/<name>")
	}
	return &Item{Kind: kind, Name: name}, nil
}

// Key is the item as state.File.Only and the Environment version record it.
func (it Item) Key() string { return it.Kind + "/" + it.Name }

// isRuntime reports whether the item is an MCP server or an A2A agent: an
// entry in the tool's config, not files. False for no item.
func (it *Item) isRuntime() bool { return it != nil && isRuntimeKind(it.Kind) }
