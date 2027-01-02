// SPDX-License-Identifier: Apache-2.0

// `ach-cli environment uninstall` (LIFE-01, D-25/D-27/D-28/D-29) is a THIN cobra leaf
// that tears down the active workspace+environment projection by reusing
// the existing hydrate.Sync inverse-merge engine — it creates NO second
// deletion path.
//
// Flow:
//  1. Resolve the <ach-dir>/state.json scope exactly as the hydrate
//     orchestrator does (state.ResolvePath; achDir=dir(statePath);
//     toolRoot=workspaceCwd, $HOME under --global).
//  2. Load prev state. Missing → "nothing installed", exit 0.
//  3. Acquire the <ach-dir>/lock flock (fail-fast, or timeout under
//     --lock-timeout), mirroring commit.go:step1Lock. Serializes against
//     concurrent ach-cli mutation (T-04-06).
//  4. Build the scope-filtered survivor File (hydrate.BuildScopedEmpty)
//     and feed it to Sync as the set-difference target. Sync owns the
//     entire inverse model: deepest-first delete, deep-key subtraction,
//     and the drift-wins gate that preserves
//     user-edited co-owned files unless --force (T-04-02/T-04-03).
//  5. State cleanup (D-28): --dry-run writes nothing; a full teardown
//     removes state.json; a scoped uninstall rewrites it via the atomic
//     state.Save to retain the un-removed rows (T-04-04).
//
// Every failure is wrapped in *exit.CodedError; the leaf never os.Exit.

package cmd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/hydrate"
	"github.com/ackstorm/ach/internal/cli/lock"
	"github.com/ackstorm/ach/internal/cli/state"
)

// uninstallSyncFn is the engine-dispatch test seam. Production callers
// inherit hydrate.Sync; unit tests swap it for a fake that records the
// (prev, scopedEmpty) inputs without touching disk. Mirrors
// hydrate.go's hydrateRunFn / commit.go's syncFn convention.
var uninstallSyncFn = hydrate.Sync

// uninstallInputs is the resolved-flag snapshot the RunE body consumes,
// keeping the flow flat (low cyclomatic complexity).
type uninstallInputs struct {
	environment string
	force       bool
	dryRun      bool
	global      bool
	lockTimeout time.Duration
	onlyRuntime bool
	output      string        // --dir
	only        *hydrate.Item // --only
}

// newUninstallCmd returns a fresh `ach-cli environment uninstall` cobra.Command.
// Factory shape matches the other ach-cli leaves so tests construct an
// isolated tree per t.Run.
func newUninstallCmd() *cobra.Command {
	var (
		flagForce       bool
		flagDryRun      bool
		flagGlobal      bool
		flagLockTimeout time.Duration
		flagOnlyRuntime bool
		flagDir         string
		flagOnly        string
	)

	cmd := &cobra.Command{
		Use:        "uninstall <name>",
		SuggestFor: []string{"remove", "rm"},
		Args:       cobra.ExactArgs(1),
		Short:      "Remove the projected resource set for the active workspace+environment",
		Long: `Tear down the projected resources ach-cli environment install installed for the
active workspace+environment, reusing the same inverse-merge engine that
environment install --sync uses. uninstall removes the WHOLE projection in scope, or
one item with --only; preview with --dry-run.

The positional <name> is the target Environment — REQUIRED, it namespaces
the <ach-dir> in project and --global scope.

Scope (mirrors install):
  (default)           Remove EVERYTHING the install wrote: context (instructions /
                      plugins / artifacts / skills) AND runtime config.
  --only-runtime      Strip ONLY runtime config (MCP servers / A2A agents).
  --only <kind>/<name>
                      Remove just one item (plugin/<name>, skill/<name>,
                      mcp/<name> or a2a/<name>) installed from this
                      environment. Removing the last item picked with
                      install --only removes the environment from the
                      folder.

Co-owned files (.mcp.json, .codex/config.toml, .opencode/opencode.json)
are inverse-merged: only the engine's keys are removed; other
contributors' and the user's keys survive.
User-edited projected files are preserved unless --force (drift-wins).
Files another Environment installed in the same scope also uses are kept.

Example:
  ach-cli environment uninstall frontend-dev --only plugin/code-review -g`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var only *hydrate.Item
			if flagOnly != "" {
				var err error
				if only, err = hydrate.ParseItem(flagOnly); err != nil {
					return &exit.CodedError{Code: exit.General, Msg: err.Error()}
				}
				if flagOnlyRuntime {
					return &exit.CodedError{Code: exit.General, Msg: "--only and --only-runtime are mutually exclusive"}
				}
			}
			return runUninstall(cmd, uninstallInputs{
				environment: args[0],
				force:       flagForce,
				dryRun:      flagDryRun,
				global:      flagGlobal,
				lockTimeout: flagLockTimeout,
				onlyRuntime: flagOnlyRuntime,
				output:      flagDir,
				only:        only,
			})
		},
	}

	// Reused hydrate flags (D-29) plus the --only-runtime scope.
	cmd.Flags().BoolVar(&flagForce, "force", false,
		"Bypass drift refusal — remove user-edited projected files too")
	cmd.Flags().BoolVar(&flagDryRun, "dry-run", false,
		"Print planned removals but write nothing to disk")
	cmd.Flags().BoolVarP(&flagGlobal, "global", "g", false,
		"Use $HOME/.ach/<env> scope instead of cwd/.ach")
	cmd.Flags().DurationVar(&flagLockTimeout, "lock-timeout", 0,
		"Wait up to <d> for the workspace lock instead of failing fast")
	cmd.Flags().BoolVar(&flagOnlyRuntime, "only-runtime", false,
		"Strip ONLY runtime config, leaving context in place")
	cmd.Flags().StringVar(&flagOnly, "only", "",
		"Remove just one item: plugin/<name>, skill/<name>, mcp/<name> or a2a/<name>")
	cmd.Flags().StringVar(&flagDir, "dir", "",
		"Workspace root override (default: cwd)")

	return cmd
}

// runUninstall is the RunE body kept deliberately thin: it owns scope /
// lock / state-cleanup orchestration only — all removal logic lives in
// hydrate.Sync.
func runUninstall(cmd *cobra.Command, in uninstallInputs) error {
	// (b) Resolve scope exactly as commit.go:newCommit.
	workspaceCwd := in.output
	if workspaceCwd == "" && !in.global {
		wd, err := os.Getwd()
		if err != nil {
			return &exit.CodedError{
				Code:    exit.General,
				Msg:     fmt.Sprintf("resolve working directory: %v", err),
				Wrapped: err,
			}
		}
		workspaceCwd = wd
	}
	base, err := state.ResolvePath(workspaceCwd, in.environment, in.global)
	if err != nil {
		return &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("resolve <ach-dir>: %v", err),
			Wrapped: err,
		}
	}
	achDir := filepath.Dir(base)
	toolRoot := workspaceCwd
	if in.global {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return &exit.CodedError{
				Code:    exit.General,
				Msg:     fmt.Sprintf("resolve $HOME for --global scope: %v", herr),
				Wrapped: herr,
			}
		}
		toolRoot = home
	}

	// (c) Enumerate every state file for the env — one per-platform
	// state-<platform>.json per hydrated target. Missing
	// → nothing installed, clean exit 0.
	statePaths, err := state.ListStatePaths(workspaceCwd, in.environment, in.global)
	if err != nil {
		return &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("enumerate state files: %v", err),
			Wrapped: err,
		}
	}
	if len(statePaths) == 0 {
		if in.only != nil {
			return notInstalled(in)
		}
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), nothingInstalledMessage(in.environment, filepath.Dir(achDir)))
		return nil
	}

	// Project scope: nothing below may act through a path that leaves the
	// workspace (--global skips this, see state.CheckContained).
	if !in.global {
		gitignorePath := filepath.Join(workspaceCwd, ".gitignore")
		for _, p := range append([]string{achDir, lock.Path(achDir), gitignorePath}, statePaths...) {
			if cerr := state.CheckContained(workspaceCwd, p); cerr != nil {
				return &exit.CodedError{
					Code:    exit.General,
					Msg:     fmt.Sprintf("refusing to uninstall: %v", cerr),
					Wrapped: cerr,
				}
			}
		}
	}

	// (d) Acquire the env lock ONCE (achDir is shared across the env's
	// per-platform states) mirroring commit.go:step1Lock.
	lease, err := acquireUninstallLock(cmd, achDir, in.lockTimeout)
	if err != nil {
		return err
	}
	defer removeEmptyAchDir(achDir, in.dryRun) // runs after the lease is released
	defer func() { _ = lease.Release() }()

	// Load every state before tearing any down, so one unsafe file stops the
	// run with nothing removed.
	prevs := make([]*state.File, len(statePaths))
	for i, sp := range statePaths {
		prev, lerr := state.Load(sp)
		if lerr == nil {
			lerr = hydrate.ValidateState(prev, platformOfState(sp), toolRoot, in.global)
		}
		if lerr != nil {
			return &exit.CodedError{
				Code:    exit.ConfigFile,
				Msg:     fmt.Sprintf("read %s: %v", filepath.Base(sp), lerr),
				Wrapped: lerr,
			}
		}
		prevs[i] = prev
	}

	// (e-g) Tear down each platform's state in turn: scope-filtered survivor set
	// → inverse-merge teardown → state cleanup. Shared workspace content
	// (artifacts) removed by the first state is a graceful no-op for the rest.
	u := newUI(cmd.OutOrStdout(), false)
	scope := scopeProject
	if in.global {
		scope = scopeGlobal
	}
	u.verb("Removing", "%s (%s)", in.environment, scope)
	start := time.Now()
	// Sync's per-file warnings (a kept, locally edited file) are held back and
	// re-emitted on stderr after the Finished line — or before an error.
	var notes bytes.Buffer
	defer newUI(cmd.ErrOrStderr(), false).relay(&notes)
	removed := make([]hydrate.Result, 0, len(statePaths)) // one per matched target, empty or not, so rows stay labelled
	var totalPruned, totalPreserved, totalShared int
	siblings := hydrate.NewSiblingFiles(achDir, toolRoot)
	matched := false
	for i, sp := range statePaths {
		prev := prevs[i]
		if prev == nil {
			continue
		}
		var scopedEmpty *state.File
		if in.only != nil {
			// --only: survivor = prev minus the item's rows; a platform state
			// that never installed the item is left alone.
			var ok bool
			if scopedEmpty, ok = hydrate.BuildItemRemoved(prev, *in.only); !ok {
				continue
			}
		} else {
			scopedEmpty = hydrate.BuildScopedEmpty(prev, !in.onlyRuntime, in.onlyRuntime)
		}
		matched = true
		// The state keeps its rows as recorded; only the deletion skips the
		// files another Environment still uses.
		ownPrev, ownNext := siblings.Without(prev), siblings.Without(scopedEmpty)
		totalShared += rowCount(prev) - rowCount(ownPrev) - (rowCount(scopedEmpty) - rowCount(ownNext))
		stats, serr := uninstallSyncFn(ownPrev, scopedEmpty, achDir, toolRoot, hydrate.SyncOptions{
			Force:  in.force,
			Stderr: &notes,
			// CR-01: under --dry-run the engine must classify only and
			// mutate nothing. SyncOptions.DryRun gates every os.Remove /
			// WriteAtomic / dir-prune inside Sync; the !in.dryRun guard
			// below covers only the state.json write.
			DryRun: in.dryRun,
			Global: in.global,
		})
		if serr != nil {
			return &exit.CodedError{
				Code:    exit.General,
				Msg:     fmt.Sprintf("uninstall: %v", serr),
				Wrapped: serr,
			}
		}
		if !in.dryRun {
			if terr := hydrate.TidyInstructionLoader(platformOfState(sp), toolRoot, in.global); terr != nil {
				return &exit.CodedError{Code: exit.General, Msg: fmt.Sprintf("uninstall: %v", terr), Wrapped: terr}
			}
			if cerr := cleanupState(sp, scopedEmpty); cerr != nil {
				return cerr
			}
		}
		totalPruned += stats.Pruned
		totalPreserved += stats.Preserved
		changes, _ := hydrate.DiffItems(ownPrev, ownNext)
		removed = append(removed, hydrate.Result{PlatformID: platformOfState(sp), Changes: changes})
	}

	if in.only != nil && !matched {
		return notInstalled(in)
	}

	if !in.global && !in.dryRun {
		updateGitignore(&notes, toolRoot)
	}

	// (h) Removed items + Finished line.
	u.targetItems(removed, "nothing to remove")
	result := uninstallResult(totalPruned, totalPreserved, totalShared, in.dryRun)
	u.verb("Finished", "%s in %s", result, elapsed(time.Since(start)))
	return nil
}

// removeEmptyAchDir removes the lock, the stage and the folders around them
// once achDir holds no state file: nothing uses them then. A dry run removes
// nothing. Every removal is non-recursive, so anything still in them stays.
func removeEmptyAchDir(achDir string, dryRun bool) {
	if left, _ := filepath.Glob(filepath.Join(achDir, "state*.json")); dryRun || len(left) > 0 {
		return
	}
	for _, p := range []string{lock.Path(achDir), filepath.Join(achDir, "tmp"), achDir, filepath.Dir(achDir)} {
		_ = os.Remove(p)
	}
}

// uninstallResult is the text of the Finished line.
func uninstallResult(pruned, preserved, shared int, dryRun bool) string {
	result := fmt.Sprintf("%d removed", pruned)
	if preserved > 0 {
		result += fmt.Sprintf(", %d kept (edited locally)", preserved)
	}
	if dryRun {
		result = fmt.Sprintf("nothing removed (dry run); would remove %d", pruned)
	}
	if shared > 0 {
		result += fmt.Sprintf(", %d kept (used by another Environment)", shared)
	}
	return result
}

func rowCount(f *state.File) int { return len(state.WalkEntries(f)) }

// platformOfState returns the platform of a state-<platform>.json path.
func platformOfState(statePath string) string {
	return strings.TrimSuffix(strings.TrimPrefix(filepath.Base(statePath), "state-"), ".json")
}

// updateGitignore drops from root's .gitignore block what the removed
// Environment no longer needs. A failure is a warning: the uninstall is done.
func updateGitignore(notes io.Writer, root string) {
	changed, _, err := hydrate.UpdateGitignore(root)
	if err != nil {
		_, _ = fmt.Fprintf(notes, "warning: could not update .gitignore: %v\n", err)
	} else if changed {
		_, _ = fmt.Fprintln(notes, "notice: updated .gitignore")
	}
}

// nothingInstalledMessage names where uninstall looked and which
// Environments ARE hydrated there, so a typo is not mistaken for a clean
// workspace.
func nothingInstalledMessage(env, achRoot string) string {
	msg := fmt.Sprintf("nothing installed for environment %q in %s", env, achRoot)
	entries, _ := os.ReadDir(achRoot)
	var envs []string
	for _, e := range entries {
		if m, _ := filepath.Glob(filepath.Join(achRoot, e.Name(), "state*.json")); e.IsDir() && len(m) > 0 {
			envs = append(envs, e.Name())
		}
	}
	if len(envs) == 0 {
		return msg
	}
	return msg + "; installed there: " + strings.Join(envs, ", ")
}

// notInstalled is the --only error for an item absent from every state file.
func notInstalled(in uninstallInputs) error {
	return &exit.CodedError{
		Code: exit.General,
		Msg:  fmt.Sprintf("%s %q is not installed from environment %q", in.only.Kind, in.only.Name, in.environment),
	}
}

// acquireUninstallLock mirrors commit.go:step1Lock: ensure <ach-dir>
// exists, then flock fail-fast (or timeout under --lock-timeout).
func acquireUninstallLock(cmd *cobra.Command, achDir string, lockTimeout time.Duration) (lock.Lease, error) {
	if err := os.MkdirAll(achDir, 0o755); err != nil {
		return nil, &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("create <ach-dir>: %v", err),
			Wrapped: err,
		}
	}
	locker := lock.NewLocker(lock.Path(achDir))
	mode := lock.AcquireFailFast
	timeout := time.Duration(0)
	if lockTimeout > 0 {
		mode = lock.AcquireWithTimeout
		timeout = lockTimeout
	}
	lease, err := locker.Acquire(cmd.Context(), mode, timeout)
	if err != nil {
		return nil, &exit.CodedError{
			Code:    exit.General,
			Msg:     fmt.Sprintf("acquire workspace lock: %v", err),
			Wrapped: err,
		}
	}
	return lease, nil
}

// cleanupState applies D-28: a full teardown (scopedEmpty has zero
// entries across every bucket and no picked item) removes state.json so a
// subsequent `list` shows nothing; a scoped uninstall rewrites state
// retaining the survivor rows via the atomic state.Save. A picked list with
// no row left (its other items wrote nothing for this tool) keeps the file:
// without the list the next hydrate would install the whole Environment.
// os.Remove tolerates an already-absent file.
func cleanupState(statePath string, scopedEmpty *state.File) error {
	if len(state.WalkEntries(scopedEmpty)) == 0 && len(scopedEmpty.Only) == 0 {
		if err := os.Remove(statePath); err != nil && !os.IsNotExist(err) {
			return &exit.CodedError{
				Code:    exit.ConfigFile,
				Msg:     fmt.Sprintf("remove state.json after full teardown: %v", err),
				Wrapped: err,
			}
		}
		return nil
	}
	if err := state.Save(statePath, scopedEmpty); err != nil {
		return &exit.CodedError{
			Code:    exit.ConfigFile,
			Msg:     fmt.Sprintf("rewrite state.json after scoped uninstall: %v", err),
			Wrapped: err,
		}
	}
	return nil
}
