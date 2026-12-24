// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/gitignore"
	"github.com/ackstorm/ach/internal/cli/hash"
	"github.com/ackstorm/ach/internal/cli/httpclient"
	"github.com/ackstorm/ach/internal/cli/lock"
	"github.com/ackstorm/ach/internal/cli/manifest"
	"github.com/ackstorm/ach/internal/cli/state"
	"github.com/ackstorm/ach/internal/keys"
)

// manifestFetcher is the function-typed test seam for step 5. Production
// defaults to a closure over manifest.Fetch wrapping the resolved
// httpclient.Client; unit tests inject a fake that returns either a
// canned *manifest.Manifest or a wrapped manifest.ErrSchemaMismatch.
type manifestFetcher func(ctx context.Context, environment string) (*manifest.Manifest, error)

// commit is the unexported orchestrator struct. Run constructs one via
// newCommit(opts) and dispatches stepN methods sequentially. Every
// W2/W3 dependency is held as an interface field on this struct so
// unit tests can inject fakes (07-PATTERNS.md test seam discipline).
type commit struct {
	opts Opts

	// Wired siblings — all overridable for test.
	stateStore StateStore
	locker     lock.Locker
	fetcher    manifestFetcher
	extractor  Extractor
	adapter    AdapterDispatcher

	// Resolved paths from step 0/1.
	achDir    string
	statePath string
	// toolRoot is the base for adapter runtime-config writes (the tools'
	// native config files): the workspace root in project scope, $HOME in
	// --global scope. Distinct from achDir (ACH's private .ach/ cache).
	toolRoot string

	// TEST-ONLY SIGKILL injection seam consumed by 07-W4-01 sc2.
	//
	// injectSigkillAfterStep is populated once by readSigkillSeamFromEnv
	// at newCommit() entry. Under -tags=e2e the function reads
	// ACH_E2E_PHASE7_INJECT_SIGKILL_AFTER_STEP from the environment;
	// under the default (release) build the function is a stub that
	// always returns 0, so the env var is never read and the seam is
	// disabled. Zero/unset/unparsable disables the seam (killFn never
	// invoked, no syscall, no overhead on the production path).
	//
	// killFn defaults to the build-tag-resolved default — under
	// -tags=e2e it invokes the OS-level SIGKILL syscall; under the
	// default build it is a no-op. Tests override to a recorder that
	// captures the would-be-killed step number without actually
	// crashing the process. Without the killFn indirection there
	// would be no way to assert the seam fires for a known step in
	// a unit test.
	//
	// WR-01 (07-W5-04): the seam was split into
	// sigkill_seam_{e2e,prod}.go behind //go:build {e2e,!e2e} so
	// release binaries cannot honor the env var even if it is set.
	// commit.go no longer references the env-var literal.
	//
	// TODO(post-Phase-7-close): remove this seam once SC#2 stabilizes
	// via a less invasive mechanism (e.g. an in-process synchronous
	// crash injection that does not require the env-var read at all).
	// The TODO marker is duplicated in doc.go so a grep for
	// "post-Phase-7-close" finds both touch points.
	injectSigkillAfterStep int
	killFn                 killFn
}

// Run is the single public entry point of the Phase 7 hydrate engine
// (CONTEXT.md Integration Points #2). It constructs a *commit via
// newCommit(opts) and invokes run(ctx). Errors flow back unwrapped so
// the caller layer (cmd/ach-cli/cmd/hydrate.go D-03 refactor) can
// dispatch via errors.As into the *exit.CodedError envelope.
func Run(ctx context.Context, opts Opts) (Result, error) {
	c, err := newCommit(opts)
	if err != nil {
		return Result{}, err
	}
	return c.run(ctx)
}

// newCommit builds a *commit with default DI wiring. The achDir + lock
// path are resolved up-front so a lock-construction failure surfaces
// before any other work. The default extractor + adapter are nil — W1
// stubs the step-7+8 and step-10 dispatch; W3-05 cobra wiring supplies
// real instances by setting fields on the returned *commit before
// dispatching to run().
//
// The TEST-ONLY SIGKILL seam value is sourced here via
// readSigkillSeamFromEnv (build-tag-resolved). Under -tags=e2e the
// function reads ACH_E2E_PHASE7_INJECT_SIGKILL_AFTER_STEP from the
// environment exactly once; under the default build the function is a
// no-op stub that always returns 0. An invalid (non-numeric) env-var
// value silently disables the seam in the e2e build — fail-soft is
// correct because the seam is for test infrastructure, not the
// production exit-code contract.
func newCommit(opts Opts) (*commit, error) {
	// Normalize Stdout/Stderr to os.* if zero.
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}

	// Resolve workspaceCwd. The hydrate orchestrator does not call
	// os.Getwd itself — the cobra layer owns that resolution. If the
	// caller supplied opts.Output, that wins; otherwise we fall back
	// to "" which state.ResolvePath rejects in workspace scope (the
	// caller layer is expected to pre-resolve cwd before Run).
	workspaceCwd := opts.Output
	if workspaceCwd == "" && !opts.Global {
		// Best-effort cwd. ResolvePath will surface a clean
		// ErrInvalidPath if both Output and cwd are empty.
		if wd, err := os.Getwd(); err == nil {
			workspaceCwd = wd
		}
	}

	statePath, err := state.ResolvePath(workspaceCwd, opts.Environment, opts.Global)
	if err != nil {
		return nil, &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("resolve <ach-dir>: %v", err),
			Wrapped: err,
		}
	}
	achDir := filepath.Dir(statePath)

	// Per-platform state file: the engine tracks each agent target in its own
	// <ach-dir>/state-<platform>.json so a multi-target hydrate cannot let one
	// platform's render overwrite another's projection buckets (step12WriteState
	// replaces buckets wholesale). achDir stays the per-environment dir, so the
	// platform-independent content cache (artifact/, plugin/) is shared.
	if opts.Platform != "" {
		platformStatePath, perr := state.ResolvePlatformPath(workspaceCwd, opts.Environment, opts.Platform, opts.Global)
		if perr != nil {
			return nil, &exit.CodedError{
				Code:    exit.General,
				Msg:     fmt.Sprintf("resolve per-platform state path: %v", perr),
				Wrapped: perr,
			}
		}
		statePath = platformStatePath
	}

	if !opts.Global {
		if err := checkWorkspacePaths(workspaceCwd, achDir, statePath, opts.Platform); err != nil {
			return nil, err
		}
	}

	// Resolve toolRoot — the base for adapter runtime-config writes. In
	// project scope it is the workspace root (the dir that CONTAINS
	// .ach/). In --global scope adapter configs go under $HOME (the tools'
	// user-level config dirs, e.g. ~/.claude/settings.json), NOT under
	// ~/.ach/<env>/. This decouples the tool config location from achDir
	// so the tools actually read what we write.
	toolRoot := workspaceCwd
	if opts.Global {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return nil, &exit.CodedError{
				Code:    exit.General,
				Msg:     fmt.Sprintf("resolve $HOME for --global adapter config: %v", herr),
				Wrapped: herr,
			}
		}
		toolRoot = home
	}

	c := &commit{
		opts:       opts,
		stateStore: defaultStateStore{},
		locker:     lock.NewLocker(lock.Path(achDir)),
		extractor:  opts.Extractor,
		adapter:    opts.AdapterDispatcher,
		achDir:     achDir,
		statePath:  statePath,
		toolRoot:   toolRoot,
		killFn:     newDefaultKillFn(),
	}

	// Default fetcher closes over a Phase 6 httpclient.Client built
	// from opts.BaseURL + opts.Bearer + opts.Verbose. Production
	// callers populate BaseURL/Bearer before calling Run; unit tests
	// override c.fetcher with a fake so the closure's nil-BaseURL
	// path is never hit.
	hc := &httpclient.Client{
		BaseURL: opts.BaseURL,
		APIKey:  opts.Bearer,
		Verbose: opts.Verbose,
		Stderr:  opts.Stderr,
	}
	intent := "install"
	if opts.DryRun {
		intent = "preview"
	}
	c.fetcher = func(ctx context.Context, environment string) (*manifest.Manifest, error) {
		return manifest.Fetch(ctx, hc, environment, intent)
	}

	// Read the TEST-ONLY SIGKILL injection seam value exactly once.
	// Under -tags=e2e this reads ACH_E2E_PHASE7_INJECT_SIGKILL_AFTER_STEP
	// from the environment; under the default (release) build this is
	// a no-op stub that always returns 0 — the env-var literal is not
	// present in the release binary at all (WR-01).
	c.injectSigkillAfterStep = readSigkillSeamFromEnv()

	return c, nil
}

// checkWorkspacePaths refuses a project-scope run before it touches anything
// when one of the paths the engine owns under the workspace leaves it. These
// are decided here, once; projected targets are checked in publishFile and
// deleted ones in Sync. <achDir>/tmp is absent from the list: SweepTmp discards
// a link there instead of refusing it. --global skips this, see
// state.CheckContained.
func checkWorkspacePaths(root, achDir, statePath, platform string) error {
	paths := []string{
		achDir,
		statePath,
		lock.Path(achDir),
		filepath.Join(root, ".gitignore"),
		filepath.Join(achDir, "runtime-"+platform),
	}
	for _, kind := range []string{kindPlugin, kindArtifact, kindSkill} {
		paths = append(paths, filepath.Join(achDir, kind))
	}
	for _, p := range paths {
		if err := state.CheckContained(root, p); err != nil {
			return &exit.CodedError{
				Code:    exit.General,
				Msg:     fmt.Sprintf("refusing to hydrate: %v", err),
				Wrapped: err,
			}
		}
	}
	return nil
}

// run executes the §6.7 14-step commit sequence. Each stepN is an
// unexported method on *commit; the dispatch loop here checks the
// TEST-ONLY SIGKILL seam after each step returns AND before stepN+1
// begins. Steps 7/8/9/10/11 short-circuit (W1 stub) when extractor +
// adapter are nil; the caller layer (W3-05) supplies concrete impls.
//
// Step 14 is implicit return.
func (c *commit) run(ctx context.Context) (result Result, err error) {
	// Record PlatformID up-front so the field is populated even on
	// early-exit paths (T-07-W5-01-02 — caller-supplied value reflected
	// in --verbose stderr only; residual log-spoofing accepted).
	result.PlatformID = c.opts.Platform
	result.Environment = c.opts.Environment

	cleanup := c.newDirCleanup() // stat before step 1 creates <achDir>

	// Step 1: lock.
	lease, err := c.step1Lock(ctx)
	if err != nil {
		return result, err
	}
	defer func() { c.release(lease, cleanup, c.opts.DryRun || err != nil) }()
	c.maybeKill(1)

	// Step 2: sweep tmp.
	c.step2SweepTmp()
	if !c.opts.Global {
		// The sweep's errors are benign, so a link it could not remove is
		// caught here, before anything is staged through it.
		if err := state.CheckContained(c.achDir, c.pluginStageRoot()); err != nil {
			return result, &exit.CodedError{
				Code:    exit.General,
				Msg:     fmt.Sprintf("refusing to hydrate: %v", err),
				Wrapped: err,
			}
		}
	}
	c.maybeKill(2)

	// Step 3: read state + GuardEnvironment.
	existingState, err := c.step3ReadState()
	if err != nil {
		return result, err
	}
	c.maybeKill(3)

	// Step 4: reconcile vs disk (silent prune of missing-but-recorded).
	existingState, pruned := c.step4ReconcileVsDisk(existingState)
	result.FilesPruned = pruned
	c.maybeKill(4)

	// Step 5: manifest.
	m, err := c.step5Manifest(ctx)
	if err != nil {
		return result, err
	}
	if m, err = c.pick(m, existingState); err != nil {
		return result, err
	}
	result.RuntimeSummary, result.Models = c.runtimeSummary(m)
	result.ContextSummary = c.contextSummary(m)
	result.Notice = m.Notice
	c.maybeKill(5)

	// Step 6: scope-aware diff.
	diffTargets := c.step6Diff(m)
	c.maybeKill(6)

	// Steps 7-9: fetch / extract / hash+classify. The W3-05 concrete
	// extractorImpl folds Steps 8 + 9 (StageAndPublish + per-file hash
	// classification) into ExtractContent, so the maybeKill(8) and
	// maybeKill(9) hooks bracket "after extract" boundaries with no
	// per-step intermediate work — that is the intended W3-05 design.
	//
	// --dry-run extracts plugins/skills too: they land in the per-run stage
	// root (swept at step 13), and the preview needs them to render.
	// Artifacts extract straight into <achDir>, so a dry run skips them.
	if c.extractor != nil {
		for _, dt := range diffTargets {
			if c.opts.DryRun && !isStagedKind(dt.Kind) {
				continue
			}
			// Runtime kinds (model / mcpServer / a2aAgent) are NOT extractable
			// content: their ContentRef carries an {id, endpoint} (e.g. /v1,
			// /mcp/<id>), not a /content/{kind}/{name} tarball. They are
			// projected by the adapter's RenderRuntime leg (which reads
			// m.Runtime directly, independent of diffTargets), never fetched +
			// extracted. Feeding one to ExtractContent yields an empty content
			// name → "content name: empty" (a historical runtime-scope crash). Skip
			// non-context kinds here; step6Diff still emits them for scope
			// symmetry, but extraction is a context-only leg.
			if !dt.isExtractableContent() {
				continue
			}
			// Plugins, skills AND instructions are projection CACHE
			// (projectPlugins / projectSkills disk-walk the extracted tree);
			// extract them to the per-run ephemeral stage root so the
			// projection source holds ONLY this run's diffTargets and a removed
			// item can never linger and be re-projected. Artifacts are
			// hydrator-core deliverables (CLI §6.4) and keep their
			// <achDir>/<kind> destination.
			extractBase := c.extractBase(dt.Kind)
			extractResult, err := c.extractor.ExtractContent(ctx, dt.Ref, extractBase, existingState)
			if err != nil {
				// adapter / extractor errors that already carry a
				// CodedError envelope (e.g. exit.CollisionRefuse) flow
				// through unwrapped so the cobra layer maps the exit
				// code correctly. Non-coded transport failures get
				// wrapped as exit.General.
				var ce *exit.CodedError
				if errors.As(err, &ce) {
					return result, err
				}
				return result, &exit.CodedError{
					Code:    exit.General,
					Msg:     fmt.Sprintf("extract content (%s): %v", dt.Kind, err),
					Wrapped: err,
				}
			}
			addExtractCounts(&result, dt.Kind, extractResult)
		}
	}
	c.maybeKill(7)
	c.maybeKill(8)
	c.maybeKill(9)

	// Step 10: adapter dispatch. RenderRuntime + per-FileWrite SAFE-04
	// cascade + atomic publish all live inside adapterDispatcherImpl;
	// the orchestrator just calls Render once after the extraction
	// loop completes.
	//
	// includeRuntime gates the DIRECT runtime block (m.Runtime mcp/a2a/
	// models): a default hydrate projects the Environment's direct mcp/a2a
	// runtime AND plugin-contributed mcps; --no-runtime opts out of the
	// direct-runtime leg. Hoisted here so both the Render call and the
	// runtime mirror (step 10b) share one definition.
	includeRuntime := c.includeRuntime()
	var renderResult RenderResult
	adapterRan := false
	// Under --dry-run the dispatcher renders and classifies but writes nothing
	// (withDryRun), so the item list below is the real run's.
	if c.adapter != nil {
		// ADAPT-03: the credential (and, for a person, the helper base URL)
		// travel to RenderRuntime by context key only — see renderContext.
		renderCtx := c.renderContext(ctx)
		// WIRE-04 / D-11 scope gate: plugin/resource projection is the
		// CONTEXT slice. Run it when NOT --only-runtime (the default and
		// --no-runtime scopes both project context; OnlyRuntime has
		// precedence per spec §6.3 and skips it). The gate lives here in
		// the orchestrator where c.opts is in scope (per D-11/PATTERNS),
		// NOT inside Render.
		projectPlugins := c.includeContext()
		// projectPlugins reads <base>/plugin; plugins were extracted to the
		// ephemeral pluginStageRoot above, so the projection source is
		// <achDir>/tmp/plugin (this run's diffTargets only). RenderRuntime
		// uses toolRoot, not this base, so the tmp base affects projection only.
		rr, err := c.adapter.Render(renderCtx, m, existingState, c.pluginStageRoot(), c.toolRoot, projectPlugins, includeRuntime)
		if err != nil {
			// Preserve any *exit.CodedError produced by the dispatcher
			// (e.g. CollisionRefuse from extract.WrapCollisionRefuseError)
			// so the exit code survives. Non-coded errors get wrapped.
			var ce *exit.CodedError
			if errors.As(err, &ce) {
				return result, err
			}
			return result, &exit.CodedError{
				Code:    exit.General,
				Msg:     fmt.Sprintf("adapter render: %v", err),
				Wrapped: err,
			}
		}
		renderResult = rr
		adapterRan = true
		// Split runtime + projected files by their per-file no-op verdict so
		// the summary distinguishes real writes from preserved (byte-identical)
		// files (D-05). publishFile sets Preserved on the no-op skip path; the
		// entry still flows to state composition either way.
		addPublishedCounts(&result, renderResult)
		result.DroppedComponents = append(result.DroppedComponents, renderResult.DroppedComponents...)
		result.InstructionLoaderWritten = result.InstructionLoaderWritten || renderResult.InstructionLoaderWritten
		if result.ProjectedByKind == nil {
			result.ProjectedByKind = map[string]int{}
		}
		for k, n := range renderResult.ProjectedByKind {
			result.ProjectedByKind[k] += n
		}
		result.SourceSummaries = append(result.SourceSummaries, renderResult.SourceSummaries...)
		if result.DroppedByKind == nil {
			result.DroppedByKind = map[string][]string{}
		}
		for k, plugins := range renderResult.DroppedByKind {
			for _, p := range plugins {
				result.DroppedByKind[k] = appendUniqueSorted(result.DroppedByKind[k], p)
			}
		}
		result.ConflictWarnings = append(result.ConflictWarnings, renderResult.ConflictWarnings...)

		// WIRE-03 / D-12: end-of-hydration stderr warnings (attributed
		// per-kind + MCP-shadow). Exit code is UNCHANGED — these are
		// warnings, never errors. Skipped entirely when nothing was dropped.
		c.warnDropped(result.DroppedByKind, result.DroppedComponents)
		c.warnConflicts(result.ConflictWarnings)
		c.reportNative(renderResult)
	}
	c.maybeKill(10)

	// Step 10b: runtime mirror (gated on !DryRun && includeRuntime).
	runtimeFiles, err := c.step10bRuntimeMirror(m, includeRuntime, &result)
	if err != nil {
		return result, err
	}

	// Step 11: STATE-05 / D-16 inverse-merge sync. maybeKill(11)
	// fires BEFORE the syncFn call so the SIGKILL injection point
	// remains at the step-11 boundary as advertised by
	// sc2_commit_sequence_sigkill. T-07-W5-01-03 — gated on !DryRun.
	c.maybeKill(11)
	if err := c.step11Sync(existingState, m, renderResult, adapterRan, runtimeFiles, &result); err != nil {
		return result, err
	}
	if err := c.tidyInstructionLoader(result.PlatformID); err != nil {
		return result, err
	}

	// Step 12: atomic state write. next also feeds the per-item summary.
	result.FirstRun = existingState == nil
	next := c.composeNextState(existingState, m, renderResult, adapterRan, result.PlatformID, runtimeFiles)
	result.Changes, result.Unchanged = DiffItems(existingState, next)
	if !c.opts.DryRun {
		if err := c.step12WriteState(next); err != nil {
			return result, err
		}
	}
	c.maybeKill(12)

	// Step 12b: ensure the project .gitignore ignores the credential-bearing
	// agent config this hydrate wrote (project scope only).
	c.step12bGitignore(renderResult)

	// Step 13: cleanup tmp.
	c.step13Cleanup()
	c.maybeKill(13)

	// Step 14: return is implicit.
	return result, nil
}

// includeRuntime reports whether this run writes the direct runtime block:
// on by default, off under NoRuntime and under --only for a plugin or Skill
// (which (re)installs that one item and nothing else).
func (c *commit) includeRuntime() bool {
	return !c.opts.NoRuntime && (c.opts.Only == nil || c.opts.Only.isRuntime())
}

// includeContext reports whether this run projects context: off under
// OnlyRuntime and under --only for an MCP server or an A2A agent.
func (c *commit) includeContext() bool {
	return !c.opts.OnlyRuntime && !c.opts.Only.isRuntime()
}

// pick cuts the manifest down to what this run installs: the --only item, or
// the items the folder holds when the Environment was installed with --only
// (state.File.Only). Any other run takes the whole manifest.
func (c *commit) pick(m *manifest.Manifest, existing *state.File) (*manifest.Manifest, error) {
	if it := c.opts.Only; it != nil {
		m = pickItems(m, []string{it.Key()})
		if len(itemRefs(m, it.Kind)) == 0 {
			return nil, &exit.CodedError{
				Code: exit.General,
				Msg:  fmt.Sprintf("%s %q is not in environment %q", it.Kind, it.Name, c.opts.Environment),
			}
		}
		return m, nil
	}
	if existing != nil && len(existing.Only) > 0 {
		return pickItems(m, existing.Only), nil
	}
	return m, nil
}

// itemRefs returns the manifest's refs of one --only kind.
func itemRefs(m *manifest.Manifest, kind string) []manifest.ContentRef {
	switch {
	case isRuntimeKind(kind) && m.Runtime == nil, !isRuntimeKind(kind) && m.Context == nil:
		return nil
	case kind == kindMCP:
		return m.Runtime.MCPServers
	case kind == kindA2A:
		return m.Runtime.A2AAgents
	case kind == kindSkill:
		return m.Context.Skills
	}
	return m.Context.Plugins
}

// runtimeSummary tallies the runtime block and lists its model ids.
func (c *commit) runtimeSummary(m *manifest.Manifest) (RuntimeSummary, []string) {
	if c.opts.Only != nil || !c.includeRuntime() || m == nil || m.Runtime == nil {
		return RuntimeSummary{}, nil
	}
	models := make([]string, 0, len(m.Runtime.Models))
	for _, r := range m.Runtime.Models {
		models = append(models, r.ID)
	}
	return RuntimeSummary{
		Models:     len(m.Runtime.Models),
		MCPServers: len(m.Runtime.MCPServers),
		A2AAgents:  len(m.Runtime.A2AAgents),
		Guardrails: len(m.Runtime.Guardrails),
	}, models
}

func (c *commit) contextSummary(m *manifest.Manifest) ContextSummary {
	if !c.includeContext() || m == nil || m.Context == nil {
		return ContextSummary{}
	}
	return ContextSummary{
		Plugins:      len(m.Context.Plugins),
		Instructions: len(m.Context.Instructions),
		Artifacts:    len(m.Context.Artifacts),
		Skills:       len(m.Context.Skills),
	}
}

// syncFn is the package-level test seam wrapping Sync. Production
// callers leave it at its default (= Sync); unit tests in this package
// swap it for a recorder to verify the step-11 wiring fires (or does
// not fire) under the expected conditions. Restoring the default is
// the test's responsibility (t.Cleanup).
var syncFn = Sync

// maybeKill is the TEST-ONLY SIGKILL injection dispatch. It is called
// after each stepN returns AND BEFORE stepN+1 begins. When
// injectSigkillAfterStep matches N, c.killFn(N) fires — under
// -tags=e2e c.killFn invokes the OS-level SIGKILL syscall so the
// process dies before the next step; test killFn records the step
// into a recorder so the test can assert the seam fired at the
// expected boundary. Under the default (release) build c.killFn is
// a no-op.
//
// Zero/unset injectSigkillAfterStep short-circuits before any call —
// no overhead on the production path beyond the int comparison.
func (c *commit) maybeKill(step int) {
	if c.injectSigkillAfterStep == step {
		c.killFn(step)
	}
}

// noopLease is the safe zero-value Lease used when step1 fails before
// acquiring a real lease — the deferred Release call in run() still
// has a non-nil receiver and the defer is a no-op.
type noopLease struct{}

func (noopLease) Release() error { return nil }

// step1Lock — flock(LOCK_EX) on <ach-dir>/lock. Mode dispatch on
// opts.Wait + opts.LockTimeout per spec §6.7 step 1.
//
// Mode dispatch:
//   - opts.Wait                                → lock.AcquireWait
//   - opts.LockTimeout > 0 (and !opts.Wait)    → lock.AcquireWithTimeout
//   - otherwise (default)                      → lock.AcquireFailFast
//
// ErrLockContended + ErrLockTimeout both map to exit.General (1) per
// spec §6.7; the user-facing message is set here so the caller layer
// can rely on a stable surface.
// release ends a run. Plugins and skills are staged under <achDir>/tmp: step 13
// sweeps them after a real success, leaveNoTrace does it here, under the lock.
func (c *commit) release(lease lock.Lease, cleanup func(), leaveNoTrace bool) {
	if leaveNoTrace {
		_ = state.SweepTmp(c.achDir)
	}
	_ = lease.Release()
	if leaveNoTrace {
		cleanup()
	}
}

// newDirCleanup returns what a dry run or a failed one must undo so it leaves
// no trace: the <achDir> step 1 creates for the lock, when it did not exist
// before. Every
// removal is non-recursive, so a concurrent real hydrate that took the lock
// after ours keeps its files (the dir then simply stays).
func (c *commit) newDirCleanup() func() {
	if _, err := os.Stat(c.achDir); !errors.Is(err, os.ErrNotExist) {
		return func() {}
	}
	return func() {
		for _, p := range []string{lock.Path(c.achDir), c.pluginStageRoot(), c.achDir, filepath.Dir(c.achDir)} {
			_ = os.Remove(p) // .ach/ last, only if now empty
		}
	}
}

func (c *commit) step1Lock(ctx context.Context) (lock.Lease, error) {
	// Ensure parent dir exists so the locker can create the lock file.
	if err := os.MkdirAll(c.achDir, 0o755); err != nil {
		return noopLease{}, &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("create <ach-dir>: %v", err),
			Wrapped: err,
		}
	}

	mode := lock.AcquireFailFast
	timeout := time.Duration(0)
	switch {
	case c.opts.Wait:
		mode = lock.AcquireWait
	case c.opts.LockTimeout > 0:
		mode = lock.AcquireWithTimeout
		timeout = c.opts.LockTimeout
	}

	lease, err := c.locker.Acquire(ctx, mode, timeout)
	if err != nil {
		switch {
		case errors.Is(err, lock.ErrLockContended):
			return noopLease{}, &exit.CodedError{
				Code:    exit.General,
				Msg:     "another ach-cli is running on this workspace; use --wait or --lock-timeout",
				Wrapped: err,
			}
		case errors.Is(err, lock.ErrLockTimeout):
			return noopLease{}, &exit.CodedError{
				Code:    exit.General,
				Msg:     "lock acquisition timed out",
				Wrapped: err,
			}
		default:
			return noopLease{}, &exit.CodedError{
				Code:    exit.General,
				Msg:     fmt.Sprintf("acquire lock: %v", err),
				Wrapped: err,
			}
		}
	}
	return lease, nil
}

// step2SweepTmp — unconditional state.SweepTmp(achDir). Errors are
// swallowed per spec §6.7 step 2 ("benign cleanup, never aborts
// hydrate").
func (c *commit) step2SweepTmp() {
	_ = state.SweepTmp(c.achDir)
}

// pluginStageRoot is the per-run ephemeral base under which plugin content is
// extracted (<root>/plugin/<name>) AND from which projectPlugins reads. It
// lives under <achDir>/tmp so SweepTmp (steps 2 + 13) reclaims it every run —
// the projection source therefore only ever contains the current run's plugins
// (no persistent cache, no orphan re-projection of a removed plugin). The
// extract call and the Render call MUST use this same root or projection reads
// an empty tree, so it is centralized here rather than duplicated at both sites.
func (c *commit) pluginStageRoot() string {
	return filepath.Join(c.achDir, "tmp")
}

// isStagedKind reports whether a context kind extracts to the per-run stage
// root (so a dry run can extract it too) rather than into <achDir>.
func isStagedKind(kind string) bool {
	return kind == kindPlugin || kind == kindSkill || kind == kindInstruction
}

// extractBase is the directory a context kind is extracted under. Skills and
// instructions share the plugin tmp base: ExtractContent appends the
// /<kind>/ subdir, and SweepTmp reclaims everything each run.
func (c *commit) extractBase(kind string) string {
	if isStagedKind(kind) {
		return c.pluginStageRoot()
	}
	return c.achDir
}

// step3ReadState — state.Load + GuardEnvironment. Schema mismatch
// → exit.SchemaMismatch (5) unless opts.Force. Environment mismatch
// → exit.EnvironmentMismatch (4) unless opts.Force. Both bypasses
// log a warning to opts.Stderr before proceeding.
//
// When state.Load fails with ErrSchemaMismatch and --force is set,
// the caller proceeds with a fresh File (nil-equivalent) so the
// next state.Save rewrites the file to the v2 schema.
func (c *commit) step3ReadState() (*state.File, error) {
	loaded, err := c.stateStore.Load(c.statePath)
	if err != nil {
		if errors.Is(err, state.ErrSchemaMismatch) {
			if !c.opts.Force {
				return nil, &exit.CodedError{
					Code:    exit.SchemaMismatch,
					Msg:     fmt.Sprintf("state.json schema mismatch: %v (use --force to overwrite)", err),
					Wrapped: err,
				}
			}
			// --force path: warn + proceed with fresh state.
			_, _ = fmt.Fprintf(c.opts.Stderr,
				"warning: --force bypassing state.json schemaVersion mismatch (%v); state will be rewritten on commit\n", err)
			loaded = nil
		} else {
			return nil, &exit.CodedError{
				Code:    exit.General,
				Msg:     fmt.Sprintf("read state.json: %v", err),
				Wrapped: err,
			}
		}
	}

	// No --force bypass: every later step trusts these targets.
	if err := ValidateState(loaded, c.opts.Platform, c.toolRoot, c.opts.Global); err != nil {
		return nil, &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("read state.json: %v", err),
			Wrapped: err,
		}
	}

	if err := c.stateStore.GuardEnvironment(loaded, c.opts.Environment, c.opts.Force); err != nil {
		if errors.Is(err, state.ErrEnvironmentGuard) {
			return nil, &exit.CodedError{
				Code:    exit.EnvironmentMismatch,
				Msg:     fmt.Sprintf("environment guard tripped: %v (use --force to override)", err),
				Wrapped: err,
			}
		}
		return nil, &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("guard environment: %v", err),
			Wrapped: err,
		}
	}
	if c.opts.Force && loaded != nil && loaded.Environment != "" && loaded.Environment != c.opts.Environment {
		// --force override of environment mismatch — warn loudly.
		_, _ = fmt.Fprintf(c.opts.Stderr,
			"warning: --force bypassing environment guard (have=%q want=%q); state.json will be rebound\n",
			loaded.Environment, c.opts.Environment)
	}
	return loaded, nil
}

// ValidateState applies state.ValidateTargets for one platform's state file.
// Hydrate and uninstall both call it before acting on a loaded file. Under
// --global toolRoot is $HOME and an absolute target may live under the
// adapter's config root, the only place RemapGlobalPath records one.
func ValidateState(f *state.File, platform, toolRoot string, global bool) error {
	if global {
		return state.ValidateTargets(f, adapter.GlobalRoot(platform, toolRoot))
	}
	return state.ValidateTargets(f)
}

// step4ReconcileVsDisk — silent prune of state entries whose target
// is missing on disk (STATE-04 "tracked file missing on disk →
// silently pruned"). Returns the rebuilt File plus the prune count
// for Result.FilesPruned. A nil input means no prior state (fresh
// hydrate) — returns (nil, 0).
func (c *commit) step4ReconcileVsDisk(loaded *state.File) (*state.File, int) {
	if loaded == nil {
		return nil, 0
	}
	pruned := 0
	// Content buckets are workspace-relative (resolved against the workspace
	// root = achDir's parent). Adapter files live under toolRoot — the same
	// workspace root in project scope, but $HOME under --global (where achDir
	// is $HOME/.ach/<env>, so achDir/.. would wrongly point at $HOME/.ach).
	wsRoot := filepath.Join(c.achDir, "..")
	// Projected plugin resources are published under toolRoot (native resource
	// dirs), so their reconcile-vs-disk stat must resolve there too — symmetric
	// with the Adapter.Files line below and with walkEntriesTagged tagging every
	// Plugins entry ResolveAgainstToolRoot. Using wsRoot coincides with toolRoot
	// in project scope but points at $HOME/.ach under --global, silently pruning
	// live projected plugins from state on every re-hydrate (breaks FMT-05
	// idempotence and re-opens the survive-uninstall defect CR-01).
	loaded.Plugins, pruned = c.pruneMissing(loaded.Plugins, c.toolRoot, pruned)
	loaded.Artifacts, pruned = c.pruneMissing(loaded.Artifacts, wsRoot, pruned)
	// Projected skill resources land under toolRoot (.claude/skills/…), like
	// plugins — stat against toolRoot for the same --global correctness reason.
	loaded.Skills, pruned = c.pruneMissing(loaded.Skills, c.toolRoot, pruned)
	// Projected instruction files land under toolRoot too; a recorded file
	// deleted from disk (a sibling Environment's uninstall) is rewritten.
	loaded.Instructions, pruned = c.pruneMissing(loaded.Instructions, c.toolRoot, pruned)
	// RuntimeFiles live UNDER achDir (.ach/runtime/*.json) in BOTH scopes —
	// their Target is achDir-relative, so they stat against achDir (not wsRoot,
	// which points at $HOME/.ach under --global and would mis-prune).
	loaded.RuntimeFiles, pruned = c.pruneMissing(loaded.RuntimeFiles, c.achDir, pruned)
	loaded.Adapter.Files, pruned = c.pruneMissing(loaded.Adapter.Files, c.toolRoot, pruned)
	return loaded, pruned
}

// pruneMissing walks a FileEntry slice and rebuilds it with only the
// entries whose Target stat'd successfully. fs.ErrNotExist is the
// silent-drop case; any other error keeps the entry (let the next
// stage error appropriately rather than masking a real I/O fault here).
func (c *commit) pruneMissing(entries []state.FileEntry, base string, pruned int) ([]state.FileEntry, int) {
	if len(entries) == 0 {
		return entries, pruned
	}
	kept := entries[:0]
	for _, e := range entries {
		target := adapter.ResolveDest(base, e.Target)
		if _, err := os.Stat(target); err != nil && errors.Is(err, fs.ErrNotExist) {
			pruned++
			continue
		}
		kept = append(kept, e)
	}
	return kept, pruned
}

// step5Manifest — POST /platform/hydrate via c.fetcher. Schema
// mismatch (manifest.ErrSchemaMismatch) → exit.SchemaMismatch (5)
// unless opts.Force. Other errors flow through as transport/general
// failures; *httpclient.ServerError unwrap is the caller layer's
// responsibility (exit.MapServerError owns 401/403/503/504).
func (c *commit) step5Manifest(ctx context.Context) (*manifest.Manifest, error) {
	m, err := c.fetcher(ctx, c.opts.Environment)
	if err != nil {
		if errors.Is(err, manifest.ErrSchemaMismatch) {
			if !c.opts.Force {
				return nil, &exit.CodedError{
					Code:    exit.SchemaMismatch,
					Msg:     fmt.Sprintf("manifest schema mismatch: %v (use --force to override)", err),
					Wrapped: err,
				}
			}
			// --force on manifest schema is dangerous — the engine has no
			// way to decode an unknown shape, so we still cannot proceed.
			// Warn and surface the original error.
			_, _ = fmt.Fprintf(c.opts.Stderr,
				"warning: --force cannot override manifest schemaVersion mismatch (no v2 reader code shipped)\n")
			return nil, &exit.CodedError{
				Code:    exit.SchemaMismatch,
				Msg:     fmt.Sprintf("manifest schema mismatch: %v", err),
				Wrapped: err,
			}
		}
		return nil, err
	}
	return m, nil
}

// diffTarget is the intermediate W1 typed-tuple step 6 emits. Each
// entry names the upstream content the orchestrator MAY fetch in step
// 7. W2/W3 consume this slice; W1 unit tests assert the right entries
// are produced for a given scope filter (STATE-10).
type diffTarget struct {
	// Kind names the resource category (instruction / plugin / artifact /
	// model / mcpServer / a2aAgent). Used for routing in step 7+.
	Kind string

	// Ref is the manifest entry whose downloadUrl/endpoint feeds the
	// next stage. The fields used depend on Kind: context Kinds use
	// Ref.DownloadURL, runtime Kinds use Ref.Endpoint.
	Ref manifest.ContentRef
}

// Context diffTarget kinds — extractable /content/{kind}/{name} resources.
// Runtime kinds (model / mcpServer / a2aAgent) are NOT extractable (see
// diffTarget.isExtractableContent).
const (
	kindInstruction = "instruction"
	kindPlugin      = "plugin"
	kindArtifact    = "artifact"
	kindSkill       = "skill"
)

// isExtractableContent reports whether dt is a context kind whose Ref points at
// a /content/{kind}/{name} tarball the extractor can fetch+stage. Runtime kinds
// (model / mcpServer / a2aAgent) carry an {id, endpoint} instead and are
// projected by the adapter RenderRuntime leg, never extracted — sending one to
// ExtractContent yields "content name: empty".
func (dt diffTarget) isExtractableContent() bool {
	switch dt.Kind {
	case kindInstruction, kindPlugin, kindArtifact, kindSkill:
		return true
	default:
		return false
	}
}

// step6Diff — STATE-10 scope-aware iteration. Builds the slice of
// upstream content refs that subsequent stages will fetch/extract/
// classify. Out-of-scope state slices are NOT touched per spec §6.3.
//
// Scope filter:
//   - opts.OnlyRuntime  → runtime only (skip context entirely)
//   - opts.NoRuntime    → context only (skip runtime entirely)
//   - default           → runtime + context (runtime-on-by-default)
//   - opts.Only         → that one item: pick already cut the manifest to it
func (c *commit) step6Diff(m *manifest.Manifest) []diffTarget {
	var targets []diffTarget
	if m == nil {
		return targets
	}

	includeContext := c.includeContext()
	includeRuntime := c.includeRuntime()

	if includeContext && m.Context != nil {
		for _, i := range m.Context.Instructions {
			targets = append(targets, diffTarget{Kind: kindInstruction, Ref: i})
		}
		for _, p := range m.Context.Plugins {
			targets = append(targets, diffTarget{Kind: kindPlugin, Ref: p})
		}
		for _, a := range m.Context.Artifacts {
			targets = append(targets, diffTarget{Kind: kindArtifact, Ref: a})
		}
		for _, s := range m.Context.Skills {
			targets = append(targets, diffTarget{Kind: kindSkill, Ref: s})
		}
	}
	if includeRuntime && m.Runtime != nil {
		for _, r := range m.Runtime.Models {
			targets = append(targets, diffTarget{Kind: "model", Ref: r})
		}
		for _, r := range m.Runtime.MCPServers {
			targets = append(targets, diffTarget{Kind: "mcpServer", Ref: r})
		}
		for _, r := range m.Runtime.A2AAgents {
			targets = append(targets, diffTarget{Kind: "a2aAgent", Ref: r})
		}
	}
	return targets
}

// warnDropped emits up to two end-of-hydration stderr warnings; exit code is
// never affected.
//
//  1. byKind (attributed projection drops): for each KNOWN component kind the
//     active platform has no rule for, a line naming the kind and the plugins
//     that shipped it. Skipped entirely when empty.
//  2. flat (the runtime-wins MCP-shadow drops still carried in
//     DroppedComponents): MCP server ids a runtime-owned definition shadowed.
//     These are NOT "unsupported" — they were intentionally superseded — so
//     they get a distinct, correctly-worded line.
func (c *commit) warnDropped(byKind map[string][]string, flat []string) {
	if len(byKind) > 0 {
		kinds := make([]string, 0, len(byKind))
		for k := range byKind {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		_, _ = fmt.Fprintf(c.opts.Stderr,
			"warning: platform %s does not support some plugin components — they were skipped:\n",
			c.opts.Platform)
		for _, k := range kinds {
			_, _ = fmt.Fprintf(c.opts.Stderr,
				"    %s (plugins: %s)\n", k, strings.Join(byKind[k], ", "))
		}
	}

	if len(flat) > 0 {
		isKind := func(s string) bool { _, ok := byKind[s]; return ok }
		seen := map[string]bool{}
		var shadow []string
		for _, s := range flat {
			if s == "" || isKind(s) || seen[s] {
				continue
			}
			seen[s] = true
			// "mcp:<id> (runtime-owned)" → "<id>" for the user-facing line.
			shadow = append(shadow, strings.TrimSuffix(strings.TrimPrefix(s, "mcp:"), " (runtime-owned)"))
		}
		if len(shadow) > 0 {
			sort.Strings(shadow)
			_, _ = fmt.Fprintf(c.opts.Stderr,
				"note: %s: a plugin also ships MCP server(s) %s; the Environment's own definition is used\n",
				c.opts.Platform, strings.Join(shadow, ", "))
		}
	}
}

// warnConflicts prints one stderr line per --only collision that
// --conflict=skip resolved by keeping another item's already-installed file
// untouched (resolvePluginCollisions). Exit code is UNCHANGED — these are
// warnings, never errors.
func (c *commit) warnConflicts(lines []string) {
	for _, line := range lines {
		_, _ = fmt.Fprintf(c.opts.Stderr, "warning: %s\n", line)
	}
}

// reportNative prints the notes and warnings of natively delivered plugins.
func (c *commit) reportNative(render RenderResult) {
	for _, line := range render.NativeNotes {
		_, _ = fmt.Fprintf(c.opts.Stderr, "note: %s\n", line)
	}
	c.warnConflicts(render.NativeWarnings)
}

// tidyInstructionLoader removes the target's instruction loader once pruning
// left its folder without instruction files.
func (c *commit) tidyInstructionLoader(platformID string) error {
	if c.opts.DryRun || c.toolRoot == "" {
		return nil
	}
	return TidyInstructionLoader(platformID, c.toolRoot, c.opts.Global)
}

// step11Sync is the STATE-05 / D-16 inverse-merge sync. With --sync it prunes
// every state entry (and its projected file) for resources dropped from the
// Environment. Without --sync it still prunes the adapter runtime-config keys
// this render no longer emits (e.g. the --models helper wiring after a run
// without --models): those keys are ACH-generated, never user content, and a
// leftover apiKeyHelper naming a missing binary breaks the tool. composeNextState
// is PURE (no I/O), so state.json is still untouched at the maybeKill(11)
// boundary (the sc2 invariant). Gated on !DryRun (T-07-W5-01-03).
func (c *commit) step11Sync(existing *state.File, m *manifest.Manifest, render RenderResult, adapterRan bool,
	runtimeFiles []state.FileEntry, result *Result) error {
	if c.opts.DryRun || existing == nil {
		return nil
	}
	composed := c.composeNextState(existing, m, render, adapterRan, result.PlatformID, runtimeFiles)
	prev := NewSiblingFiles(c.achDir, c.toolRoot).Without(existing)
	if !c.opts.Sync {
		if !adapterRan {
			return nil
		}
		// Files a plugin or Skill STILL in the Environment no longer writes (a
		// path it moved, e.g. namespacing .claude/skills/x → .claude/skills/p:x,
		// or a component it dropped) are ours alone: prune them like adapter
		// keys, or they linger untracked once composed replaces the bucket. One
		// that left the Environment stays --sync's call.
		prev = &state.File{
			Adapter: existing.Adapter,
			Plugins: keptSourceRows(prev.Plugins, composed.Plugins),
			Skills:  keptSourceRows(prev.Skills, composed.Skills),
			// Instruction files are ACH-generated like adapter keys: the whole
			// bucket is pruned, so an Instruction that left the Environment
			// does not stay on disk untracked and still loaded.
			Instructions: prev.Instructions,
		}
		composed = &state.File{Adapter: composed.Adapter, Plugins: composed.Plugins, Skills: composed.Skills, Instructions: composed.Instructions}
	}
	stats, err := syncFn(prev, composed, c.achDir, c.toolRoot, SyncOptions{
		Force:  c.opts.Force,
		Stderr: c.opts.Stderr,
		Global: c.opts.Global,
	})
	if err != nil {
		var ce *exit.CodedError
		if errors.As(err, &ce) {
			return err
		}
		return &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("sync inverse-merge: %v", err),
			Wrapped: err,
		}
	}
	result.FilesPruned += stats.Pruned
	result.FilesPreserved += stats.Preserved
	return nil
}

// keptSourceRows returns the prev rows whose Source still projects in next.
func keptSourceRows(prev, next []state.FileEntry) []state.FileEntry {
	live := map[string]bool{}
	for _, e := range next {
		live[e.Source] = true
	}
	var out []state.FileEntry
	for _, e := range prev {
		if live[e.Source] {
			out = append(out, e)
		}
	}
	return out
}

// step12WriteState — atomic state.json publication via state.Save
// (= state.WriteAtomic, STATE-07 four-step contract). The caller skips it
// under opts.DryRun so a `hydrate --dry-run` is genuinely read-only.
//
// Content buckets (Plugins/Skills/Instructions/Artifacts/RuntimeFiles) are carried
// forward from the prior state (their composition from ExtractResult is a
// separate follow-up; see issue tracker / W6-01 notes). The ADAPTER section,
// however, IS composed from the fresh render (W6-01): recording the adapter
// FileEntries is what gives the next hydrate a prior state — without it the
// Adapter.Files lookup always misses, so the no-op skip never fires and
// keys the render dropped are never pruned. The adapter section is replaced
// only when the adapter actually ran this hydrate; a context-only run leaves
// the prior adapter section untouched (spec §8.2 field rules).
// composeNextState builds the post-hydrate state.File in memory. PURE — no
// I/O. Used by BOTH step 11 (the --sync prune target / newFile, STATE-05) and
// step 12 (the persisted state), so the set the sync diffs against and the set
// actually written are guaranteed identical. Keeping it I/O-free is what lets
// step 11 run AFTER the maybeKill(11) SIGKILL boundary without ever touching
// state.json (the sc2 invariant — see step12WriteState's caller).
func (c *commit) composeNextState(existing *state.File, m *manifest.Manifest, render RenderResult, adapterRan bool, platformID string, runtimeFiles []state.FileEntry) *state.File {
	// Build the next-state from the prior + the manifest environment.
	next := &state.File{
		SchemaVersion: "3",
		Environment:   c.opts.Environment,
	}
	if existing != nil {
		// Preserve everything not (re)composed this hydrate.
		next.Profile = existing.Profile
		next.Instructions = existing.Instructions
		next.Plugins = existing.Plugins
		next.Artifacts = existing.Artifacts
		next.Skills = existing.Skills
		next.RuntimeFiles = existing.RuntimeFiles
		next.Adapter = existing.Adapter
		next.EnvVersion = existing.EnvVersion
		next.Only = existing.Only
	}
	if m != nil && m.Environment != "" && next.Environment == "" {
		next.Environment = m.Environment
	}

	// --only MERGES: everything is carried forward and only the item is
	// swapped for the fresh render's. A folder that does not hold the whole
	// Environment (no state yet, or a picked list) records the item as picked.
	//
	// An MCP server or A2A agent adds its key to the adapter rows. A plugin or
	// Skill swaps its rows in its bucket: the render holds just this item (the
	// per-run stage root only has it), so every fresh row of that bucket is
	// the item's; a prior row is the item's when owns() says so or it shares a
	// fresh row's Source (an item picked by id, or a skill staged under its
	// <env>-<name> de-collision prefix).
	if it := c.opts.Only; it != nil {
		if (existing == nil || len(existing.Only) > 0) && !slices.Contains(next.Only, it.Key()) {
			next.Only = append(slices.Clone(next.Only), it.Key())
		}
		if v := c.opts.EnvVersion; v != nil && (next.EnvVersion != nil || len(next.Only) > 0) {
			next.EnvVersion = withItemVersion(next.EnvVersion, v, it.Key())
		}
		if !adapterRan {
			return next
		}
		if it.isRuntime() {
			next.Adapter = withServers(next.Adapter, adapterSectionFromRender(platformID, render))
			return next
		}
		fresh := *it.bucket(&state.File{Plugins: pluginsSectionFromRender(render), Skills: skillsSectionFromRender(render)})
		b := it.bucket(next)
		*b = slices.DeleteFunc(slices.Clone(*b), func(e state.FileEntry) bool {
			return it.owns(e, next.Environment) ||
				slices.ContainsFunc(fresh, func(f state.FileEntry) bool { return f.Source == e.Source })
		})
		*b = append(*b, fresh...)
		return next
	}

	if c.opts.EnvVersion != nil && !c.opts.OnlyRuntime {
		next.EnvVersion = c.opts.EnvVersion
	}

	// Compose the adapter section from the fresh render. publishRuntimeFile
	// returns its FileWrite even on a no-op skip, so render.WrittenFiles is the
	// complete set of adapter files this hydrate is responsible for.
	if adapterRan {
		next.Adapter = adapterSectionFromRender(platformID, render)
	}

	// Compose the Plugins[] bucket (D-07 / WIRE-02) from the fresh
	// projected files — one FileEntry per projected file, carrying
	// Target/Hash/SourceHash/Merge/Keys VERBATIM (the Keys faithfulness
	// is the T-01-04 invariant: Phase 2-3 deep-merge resources inherit
	// correct per-plugin key scoping so Phase 4 uninstall subtracts
	// exactly the plugin's keys). Replace the bucket only when the
	// adapter ran AND projection was in scope (NOT --only-runtime);
	// otherwise carry forward existing.Plugins unchanged (mirroring the
	// adapter-section field rule — spec §8.2).
	if adapterRan && !c.opts.OnlyRuntime {
		next.Plugins = pluginsSectionFromRender(render)
		next.Skills = skillsSectionFromRender(render)
		next.Instructions = instructionsSectionFromRender(render)
	}

	// RuntimeFiles is composed from the fresh runtime mirror written at
	// step 10b (replaces the carried-forward set). The mirror always runs
	// on a non-dry-run hydrate, so an empty slice here means "the manifest
	// exposed no runtime entries" — recorded faithfully so --sync prunes a
	// now-empty bucket.
	next.RuntimeFiles = runtimeFiles

	return next
}

func (c *commit) step12WriteState(next *state.File) error {
	if err := c.stateStore.Save(c.statePath, next); err != nil {
		return &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("write state.json: %v", err),
			Wrapped: err,
		}
	}
	if err := c.refreshSharedRows(next); err != nil {
		return &exit.CodedError{Code: exit.General, Msg: fmt.Sprintf("write state.json: %v", err), Wrapped: err}
	}
	return nil
}

// refreshSharedRows copies the hash of every whole-file plugin and Skill row
// this target recorded into the rows the Environment's other targets hold for
// the same destination. Several targets write one .agents/skills tree; with one
// hash per file in every state, no target mistakes another's write for a local
// edit on its next hydrate or uninstall.
func (c *commit) refreshSharedRows(next *state.File) error {
	written := map[string]state.FileEntry{}
	for _, bucket := range [][]state.FileEntry{next.Plugins, next.Skills} {
		for _, e := range bucket {
			if e.Merge != mergeStrDeep {
				written[adapter.ResolveDest(c.toolRoot, e.Target)] = e
			}
		}
	}
	if len(written) == 0 {
		return nil
	}
	paths, err := filepath.Glob(filepath.Join(filepath.Dir(c.statePath), "state-*.json"))
	if err != nil {
		return err
	}
	for _, p := range paths {
		if p == c.statePath {
			continue
		}
		f, err := c.stateStore.Load(p)
		if err != nil || f == nil {
			continue
		}
		changed := false
		for _, bucket := range [][]state.FileEntry{f.Plugins, f.Skills} {
			for i := range bucket {
				w, ok := written[adapter.ResolveDest(c.toolRoot, bucket[i].Target)]
				if ok && bucket[i].Merge != mergeStrDeep && bucket[i].Hash != w.Hash {
					bucket[i].Hash, bucket[i].SourceHash = w.Hash, w.SourceHash
					changed = true
				}
			}
		}
		if changed {
			if err := c.stateStore.Save(p, f); err != nil {
				return err
			}
		}
	}
	return nil
}

// runtimeMirrorBuckets is the closed set of runtime mirror files, in a
// deterministic order so the written set + state rows are byte-stable.
var runtimeMirrorBuckets = []string{"mcp", "a2a", "model"}

// addExtractCounts folds one extract outcome into the written/preserved
// tallies. Plugins extract to the ephemeral pluginStageRoot (swept, never a
// final write) and are re-counted as renderResult.ProjectedFiles when
// published — counting them here would double-count (observed 110 reported
// vs 54 on disk), as would skills and instructions (staged the same way), so
// only artifacts (final dest extractBase==achDir) count. A re-hydrate no-op reports zero WrittenFiles + a Preserved count
// (the on-disk tree was left untouched) → "N preserved", not "N written".
func addExtractCounts(result *Result, kind string, er ExtractResult) {
	if isStagedKind(kind) {
		// Skills and instructions, like plugins, extract to the ephemeral stage root and are
		// re-counted as render ProjectedSkillFiles when published — counting
		// the extract WrittenFiles here would double-count.
		return
	}
	result.FilesWritten += len(er.WrittenFiles)
	result.FilesPreserved += er.Preserved
	fileCount := len(er.WrittenFiles) + er.Preserved
	switch kind {
	case kindArtifact:
		result.ContextSummary.ArtifactFiles += fileCount
	}
}

// addPublishedCounts splits a RenderResult's published files (runtime
// WrittenFiles + plugin ProjectedFiles) into the written vs preserved
// tallies by each entry's D-05 no-op verdict (FileWrite.Preserved).
func addPublishedCounts(result *Result, rr RenderResult) {
	for _, fw := range rr.WrittenFiles {
		if fw.Preserved {
			result.FilesPreserved++
		} else {
			result.FilesWritten++
		}
	}
	for _, fw := range rr.ProjectedFiles {
		if fw.Preserved {
			result.FilesPreserved++
		} else {
			result.FilesWritten++
		}
	}
	for _, fw := range rr.ProjectedSkillFiles {
		if fw.Preserved {
			result.FilesPreserved++
		} else {
			result.FilesWritten++
		}
	}
	// Standalone-skill projected files feed the summary's Skills line (distinct
	// from the plugin ProjectedByKind aggregate).
	result.ContextSummary.SkillFiles += len(rr.ProjectedSkillFiles)
	result.ContextSummary.InstructionFiles += len(rr.ProjectedInstructionFiles)
}

// step10bRuntimeMirror writes the credential-free runtime mirror and folds
// its file count into result. Gated on !DryRun && includeRuntime (on by
// default; off under NoRuntime and --only, see commit.includeRuntime), so a
// run without runtime reads no runtime objects and writes no mirror —
// consistent with the gated RenderRuntime projection. The mirror is the
// canonical secret-free cache + the state rows that let --sync/uninstall and
// drift see runtime entries (incl. models, which have no adapter destination).
func (c *commit) step10bRuntimeMirror(m *manifest.Manifest, includeRuntime bool, result *Result) ([]state.FileEntry, error) {
	// An --only run writes one server: the mirror keeps the last whole run's.
	if c.opts.DryRun || !includeRuntime || c.opts.Only != nil {
		return nil, nil
	}
	rf, err := c.writeRuntimeMirror(m)
	if err != nil {
		return nil, &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("runtime mirror: %v", err),
			Wrapped: err,
		}
	}
	result.FilesWritten += len(rf)
	return rf, nil
}

// writeRuntimeMirror serializes the manifest runtime block into
// credential-free <achDir>/runtime/{mcp,a2a,model}.json snapshots and returns
// the state.FileEntry rows (achDir-relative Target) for state.RuntimeFiles.
//
// The ContentRefs carry only {id, name, downloadUrl, endpoint, limits} — the bearer
// credential is injected exclusively at adapter render (RenderRuntime), never
// here, so the cache holds NO secret (OBS-02). A bucket with no entries is not
// written and any stale snapshot from a prior hydrate is removed so .ach/runtime
// always reflects the current Environment. Returns the rows in
// runtimeMirrorBuckets order.
func (c *commit) writeRuntimeMirror(m *manifest.Manifest) ([]state.FileEntry, error) {
	// Per-platform runtime mirror dir so a multi-target hydrate does not let one
	// platform's MCP/A2A snapshot overwrite another's (the snapshots differ per
	// tool) and trigger false drift on the other's next hydrate.
	runtimeRel := "runtime-" + c.opts.Platform
	runtimeDir := filepath.Join(c.achDir, runtimeRel)
	bucketRefs := map[string][]manifest.ContentRef{}
	if m != nil && m.Runtime != nil {
		bucketRefs["mcp"] = m.Runtime.MCPServers
		bucketRefs["a2a"] = m.Runtime.A2AAgents
		bucketRefs["model"] = m.Runtime.Models
	}

	entries := make([]state.FileEntry, 0, len(runtimeMirrorBuckets))
	var madeDir bool
	for _, name := range runtimeMirrorBuckets {
		rel := filepath.Join(runtimeRel, name+".json")
		abs := filepath.Join(runtimeDir, name+".json")
		refs := bucketRefs[name]
		if len(refs) == 0 {
			// Empty bucket: drop any stale snapshot so the cache is accurate.
			if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("remove stale %s: %w", rel, err)
			}
			continue
		}
		data, err := json.MarshalIndent(refs, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("marshal %s: %w", rel, err)
		}
		data = append(data, '\n')
		if !madeDir {
			if err := os.MkdirAll(runtimeDir, 0o755); err != nil {
				return nil, fmt.Errorf("mkdir runtime dir: %w", err)
			}
			madeDir = true
		}
		if err := state.WriteAtomic(abs, data, 0o644); err != nil {
			return nil, fmt.Errorf("write %s: %w", rel, err)
		}
		h := hash.HashBytes(data)
		entries = append(entries, state.FileEntry{Target: rel, Hash: h, SourceHash: h})
	}
	return entries, nil
}

// adapterSectionFromRender projects a RenderResult into the
// state.AdapterSection recorded at step 12 — the prior state the next
// hydrate reads via findEntry(Adapter.Files). Each FileWrite maps 1:1 to a
// state.FileEntry (Target/Hash/SourceHash carry the canonical hash of OUR
// contributed subtree; Merge/Keys drive the inverse-merge).
func adapterSectionFromRender(platformID string, render RenderResult) state.AdapterSection {
	sec := state.AdapterSection{ID: platformID}
	for _, fw := range render.WrittenFiles {
		sec.Files = append(sec.Files, state.FileEntry{
			Target:     fw.Target,
			Hash:       fw.Hash,
			SourceHash: fw.SourceHash,
			Merge:      fw.Merge,
			Keys:       fw.Keys,
		})
	}
	return sec
}

// pluginsSectionFromRender projects RenderResult.ProjectedFiles into the
// state.File.Plugins bucket recorded at step 12 (D-07 / WIRE-02). Each
// projected FileWrite maps 1:1 to a state.FileEntry. Keys is copied
// VERBATIM for every MergeKind (T-01-04): the recording path never filters
// or rewrites Keys, so a MergeDeep co-owned resource's contributed dotted
// paths survive into state.Plugins[] and Phase 4 uninstall/--sync subtracts
// exactly the plugin's keys (and never the user's other keys). Phase-1
// passthrough resources use Merge=replace/Keys=nil; the faithful-Keys
// guarantee is what lets Phase 2-3 deep-merge resources inherit correct
// per-plugin scoping unchanged.
func pluginsSectionFromRender(render RenderResult) []state.FileEntry {
	if len(render.ProjectedFiles) == 0 {
		return nil
	}
	out := make([]state.FileEntry, 0, len(render.ProjectedFiles))
	for _, fw := range render.ProjectedFiles {
		out = append(out, state.FileEntry{
			Target:     fw.Target,
			Hash:       fw.Hash,
			SourceHash: fw.SourceHash,
			Merge:      fw.Merge,
			Keys:       fw.Keys,
			Source:     fw.Source,
		})
	}
	return out
}

// skillsSectionFromRender projects RenderResult.ProjectedSkillFiles into the
// state.File.Skills bucket recorded at step 12 — the standalone-Skill analogue
// of pluginsSectionFromRender. One projected FileWrite maps 1:1 to a
// state.FileEntry (Keys copied verbatim, always nil for the passthrough
// skills/** MergeReplace rule).
func skillsSectionFromRender(render RenderResult) []state.FileEntry {
	if len(render.ProjectedSkillFiles) == 0 {
		return nil
	}
	out := make([]state.FileEntry, 0, len(render.ProjectedSkillFiles))
	for _, fw := range render.ProjectedSkillFiles {
		out = append(out, state.FileEntry{
			Target:     fw.Target,
			Hash:       fw.Hash,
			SourceHash: fw.SourceHash,
			Merge:      fw.Merge,
			Keys:       fw.Keys,
			Source:     fw.Source,
		})
	}
	return out
}

// instructionsSectionFromRender projects RenderResult.ProjectedInstructionFiles
// into the state.File.Instructions bucket, one FileEntry per file.
func instructionsSectionFromRender(render RenderResult) []state.FileEntry {
	if len(render.ProjectedInstructionFiles) == 0 {
		return nil
	}
	out := make([]state.FileEntry, 0, len(render.ProjectedInstructionFiles))
	for _, fw := range render.ProjectedInstructionFiles {
		out = append(out, state.FileEntry{
			Target: fw.Target, Hash: fw.Hash, SourceHash: fw.SourceHash,
			Merge: fw.Merge, Keys: fw.Keys, Source: fw.Source,
		})
	}
	return out
}

// step12bGitignore appends an ach-managed block to <toolRoot>/.gitignore listing
// the top-level dirs/files this hydrate wrote under the project root (the adapter
// dirs, a project-root .mcp.json when claude generated one, and ACH's own .ach/
// cache) so the credential-bearing agent config is not accidentally committed.
//
// Project scope only — under --global toolRoot is $HOME (no repo to guard) — and
// never on --dry-run. Best-effort: a .gitignore write failure warns but never
// fails the hydrate (the config files are already published; the ignore block is
// defense-in-depth on top of their 0600 mode).
func (c *commit) step12bGitignore(render RenderResult) {
	// toolRoot is always set in production (newCommit resolves workspaceCwd or
	// $HOME). An empty toolRoot only occurs in direct-struct unit tests; guard
	// it so we never write a .gitignore into the current working directory.
	if c.opts.Global || c.opts.DryRun || c.toolRoot == "" {
		return
	}
	entries := []string{".ach/"}
	for _, set := range [][]FileWrite{render.WrittenFiles, render.ProjectedFiles, render.ProjectedSkillFiles, render.ProjectedInstructionFiles} {
		for _, fw := range set {
			if e := gitignore.TopLevelEntry(fw.Target); e != "" {
				entries = append(entries, e)
			}
		}
	}
	wrote, err := gitignore.Ensure(c.toolRoot, entries)
	if err != nil {
		_, _ = fmt.Fprintf(c.opts.Stderr,
			"warning: could not update .gitignore (agent config may be committable): %v\n", err)
		return
	}
	if wrote {
		_, _ = fmt.Fprintln(c.opts.Stderr,
			"notice: updated .gitignore (ach-cli block: agent config carries credentials)")
	}
}

// step13Cleanup — final state.SweepTmp(achDir). Errors swallowed per
// spec §6.7.
func (c *commit) step13Cleanup() {
	_ = state.SweepTmp(c.achDir)
}

// defaultStateStore is the package-private StateStore wrapping
// state.Load + state.Save + state.GuardEnvironment verbatim. Unit
// tests inject their own StateStore implementation.
type defaultStateStore struct{}

func (defaultStateStore) Load(path string) (*state.File, error) {
	return state.Load(path)
}

func (defaultStateStore) Save(path string, f *state.File) error {
	return state.Save(path, f)
}

func (defaultStateStore) GuardEnvironment(existing *state.File, requested string, force bool) error {
	return state.GuardEnvironment(existing, requested, force)
}

// renderContext stuffs what the adapters need to know about the caller:
// the credential to embed (an OAuth JWS is NOT rendered — the tool runs
// ach-cli for it, or its own ceremony on the 401 + RFC 9728 pointer when it
// has no such setting; references/oauth-client-conformance.md §4) and, for a PERSON hydrate (OAuth or pk_)
// run with --models, the Hub base URL for the model-endpoint helper wiring. An ek_ (agents / CI) has
// no interactive login to lean on and keeps the key-in-file contract, so
// it gets no helper wiring.
func (c *commit) renderContext(ctx context.Context) context.Context {
	renderCred := c.opts.Bearer
	if keys.LooksLikeJWS(renderCred) {
		renderCred = ""
		ctx = adapter.WithMCPToken(ctx, c.opts.BaseURL)
	}
	ctx = adapter.WithCredential(ctx, renderCred)
	if c.opts.Models && personBearer(c.opts.Bearer) {
		ctx = adapter.WithHelperBaseURL(ctx, c.opts.BaseURL)
	}
	if c.opts.Telemetry {
		ctx = adapter.WithTelemetryURL(ctx, c.opts.BaseURL)
	}
	if c.opts.Only != nil {
		ctx = withPartialRun(ctx)
	}
	if c.opts.DryRun {
		ctx = withDryRun(ctx)
	}
	return withEnvDir(ctx, c.achDir)
}

// personBearer reports whether the bearer stands for a person at a keyboard
// (an OAuth access token or a pk_) rather than an Environment key.
func personBearer(bearer string) bool {
	if keys.LooksLikeJWS(bearer) {
		return true
	}
	prefix, err := keys.ClassifyBearer(bearer)
	return err == nil && prefix == keys.PrefixPk
}

// withItemVersion is recorded with one item's revision taken from current. The
// other items keep theirs: they were not hydrated, so they may be behind.
func withItemVersion(recorded, current *state.EnvVersion, key string) *state.EnvVersion {
	next := &state.EnvVersion{Items: map[string]string{}}
	if recorded != nil {
		next.Version = recorded.Version
		maps.Copy(next.Items, recorded.Items)
	}
	if rev, ok := current.Items[key]; ok {
		next.Items[key] = rev
	}
	return next
}
