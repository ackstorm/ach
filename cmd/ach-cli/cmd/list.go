// SPDX-License-Identifier: Apache-2.0

// `ach-cli environment status` is the read-only installed-resource inventory surface
// (LIFE-03 / D-31). It is a STATIC read of <ach-dir>/state.json v2 — NO
// network, NO re-derivation, NO drift column. It loads the state file for
// the active workspace+environment scope, walks the projection buckets
// (Instructions / Plugins / Artifacts / RuntimeFiles / Adapter.Files), derives
// each entry's Kind from its owning bucket (state.FileEntry carries no
// kind field) and Environment from File.Environment, then renders a
// KIND / TARGET / ENVIRONMENT table by default or machine JSON under
// -o json. The plugin inventory is a FLAT list over Plugins[] (D-25 — no
// per-plugin grouping, no owner tag).
//
// Empty/missing state.json yields the stable empty-state output
// ("No resources installed" for the table, "[]" for -o json) and exit 0 —
// list never writes, never mutates, and never panics on a fresh workspace
// (state.Load returns (nil,nil) on a missing file).

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/adapter/claudecode"
	"github.com/ackstorm/ach/internal/cli/config"
	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/hash"
	"github.com/ackstorm/ach/internal/cli/httpclient"
	"github.com/ackstorm/ach/internal/cli/hydrate"
	"github.com/ackstorm/ach/internal/cli/render"
	"github.com/ackstorm/ach/internal/cli/state"
)

// listWorkspaceCwd is a test-only package-level seam. nil → os.Getwd at
// RunE time (production). Tests set it to a fixed temp dir so workspace-
// scope state resolution is deterministic without chdir.
var listWorkspaceCwd func() (string, error)

// resolveListWorkspaceCwd returns the workspace cwd, honoring the
// listWorkspaceCwd test seam when set.
func resolveListWorkspaceCwd() (string, error) {
	if listWorkspaceCwd != nil {
		return listWorkspaceCwd()
	}
	return os.Getwd()
}

// newEnvStatusCmd returns the `ach-cli environment status` leaf: RunE loads
// the state files, builds one statusReport, asks the server unless --offline,
// and renders the report as text or JSON.
func newEnvStatusCmd() *cobra.Command {
	var (
		out         outputFlag
		flagGlobal  bool
		flagFiles   bool
		flagDir     string
		flagOffline bool
		cred        credFlags
	)
	c := &cobra.Command{
		Use:   "status [env]",
		Short: "Show what is installed here and whether it is up to date",
		Long: `Show the installed/projected resources recorded in state.json, and whether
each Environment changed since it was hydrated.

By default it prints, per Environment, its targets and scope, the installed
items grouped by kind, its context cost, and every projected file you edited
since the last hydrate. The context cost is an estimate of the tokens a tool
loads in every session: the instructions in full, and the name and description
of each skill (a skill's body loads only when used). An Environment hydrated
for several tools counts as the one that loads the most. The folder view ends
with the total of a session started there, global Environments included: the
figure of the tool that loads the most, named on the line, each file once.

It then asks the server whether each Environment changed since that hydrate:
"up to date", or + added to the Environment, - removed from it, ~ new content.
It downloads nothing. --offline skips the server.

--files (-f) adds every projected file with its on-disk TARGET path. -o json
prints the same report as one object: "environments" (name, scope, targets,
items, edited, context, server, and files with --files) and "context", the
folder total. "server" is null with --offline, "context" is null with -g.

Without [env] (project scope) it lists every hydrated environment; -g
(global scope) requires [env].

An empty or missing state.json prints "No resources installed" (or an
empty "environments" list under -o json) and exits 0.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env := ""
			if len(args) > 0 {
				env = args[0]
			}
			if flagGlobal && env == "" {
				return &exit.CodedError{Code: exit.General, Msg: "an environment is required with -g"}
			}

			cwd, err := resolveListWorkspaceCwd()
			if err != nil {
				return &exit.CodedError{
					Code:    exit.General,
					Msg:     fmt.Sprintf("list: resolve workspace directory: %v", err),
					Wrapped: err,
				}
			}
			if flagDir != "" {
				cwd = flagDir
			}

			// Per-environment namespacing (spec §8.1): in project scope with no
			// [env], enumerate EVERY .ach/<env>/state.json so a multi-env
			// project lists all its installed sets. A specific [env] (always
			// present under -g) resolves a single environment.
			var files []*state.File
			if env == "" {
				all, lerr := loadAllWorkspaceStates(cwd)
				if lerr != nil {
					return &exit.CodedError{
						Code:    exit.ConfigFile,
						Msg:     fmt.Sprintf("list: enumerate environments: %v", lerr),
						Wrapped: lerr,
					}
				}
				files = all
			} else {
				// One env may now hold several per-platform state-<platform>.json
				// files — enumerate and show them all.
				paths, err := state.ListStatePaths(cwd, env, flagGlobal)
				if err != nil {
					return &exit.CodedError{
						Code:    exit.ConfigFile,
						Msg:     fmt.Sprintf("list: resolve state path: %v", err),
						Wrapped: err,
					}
				}
				for _, p := range paths {
					f, lerr := state.Load(p)
					if lerr != nil {
						return &exit.CodedError{
							Code:    exit.ConfigFile,
							Msg:     fmt.Sprintf("list: read state: %v", lerr),
							Wrapped: lerr,
						}
					}
					if f != nil {
						files = append(files, f)
					}
				}
			}

			report, err := buildStatus(files, cwd, flagGlobal, flagFiles)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			u := newUI(w, cred.Verbose)
			asJSON := out.v == outputJSON
			if !asJSON {
				renderStatus(u, report, cwd, flagGlobal)
			}
			var serr error
			asked := false
			if !flagOffline && len(report.Environments) > 0 {
				serr = checkServer(cmd, cred, report.Environments, func() {
					asked = true
					if !asJSON {
						u.verb("Checking", "%s against the server",
							countNoun(len(report.Environments), "environment", "environments"))
					}
				})
			}
			if !asJSON {
				if asked {
					renderServer(u, report.Environments)
				}
				return serr
			}
			js, jerr := json.MarshalIndent(report, "", "  ")
			if jerr != nil {
				return &exit.CodedError{Code: exit.General, Msg: fmt.Sprintf("list: render JSON: %v", jerr), Wrapped: jerr}
			}
			_, _ = fmt.Fprintln(w, string(js))
			return serr
		},
	}
	registerOutputFlag(c, &out, "table", "json")
	c.Flags().BoolVarP(&flagGlobal, "global", "g", false, "Use $HOME/.ach/<env> scope instead of cwd/.ach")
	c.Flags().BoolVarP(&flagFiles, "files", "f", false, "Also list every projected file")
	c.Flags().StringVar(&flagDir, "dir", "", "Workspace root override (default: cwd)")
	c.Flags().BoolVar(&flagOffline, "offline", false, "Show local state only; do not ask the server what changed")
	registerCredFlags(c, &cred)
	return c
}

// Server states of an Environment, as `server.state` carries them.
const (
	serverUpToDate = "up_to_date"
	serverChanged  = "changed"
	serverUnknown  = "unknown"
	serverError    = "error"
)

// checkServer asks the server what changed in each Environment since its last
// hydrate and records the answer on it; every Environment records the error
// when no request can be made. begin runs once the credential is resolved,
// before the first request.
func checkServer(cmd *cobra.Command, cred credFlags, envs []*statusEnv, begin func()) error {
	c, err := resolveCred(cmd.Context(), cred)
	if err == nil {
		if uerr := config.ValidateSecureURL(c.BaseURL, config.InsecureFromEnv()); uerr != nil {
			err = &exit.CodedError{Code: exit.General, Msg: uerr.Error(), Wrapped: uerr}
		}
	}
	if err != nil {
		for _, e := range envs {
			e.Server = &statusServer{State: serverError, Changes: []statusChange{}, Error: err.Error()}
		}
		return err
	}
	hc := newAPIClient(c.BaseURL, c.Bearer, hydrateHTTPClient, cred.Verbose, cmd.ErrOrStderr())
	begin()
	failed := 0
	for _, e := range envs {
		changes, unrecorded, err := pendingChanges(cmd.Context(), hc, e.Name, e.states)
		e.Server = &statusServer{State: serverUpToDate, Changes: []statusChange{}}
		switch {
		case err != nil:
			failed++
			e.Server.State, e.Server.Error = serverError, err.Error()
		case unrecorded:
			e.Server.State = serverUnknown
		case len(changes) > 0:
			e.Server.State = serverChanged
			for _, ch := range changes {
				e.Server.Changes = append(e.Server.Changes,
					statusChange{Op: string(rune(ch.Op)), Kind: ch.Kind, Name: ch.Name})
			}
		}
	}
	if failed > 0 {
		return &exit.CodedError{
			Code: exit.General,
			Msg:  fmt.Sprintf("%d of %d environment(s) could not be checked (--offline skips the server)", failed, len(envs)),
		}
	}
	return nil
}

// renderServer prints the server's answer for each Environment that has one.
func renderServer(u *ui, envs []*statusEnv) {
	for _, e := range envs {
		if e.Server == nil {
			continue
		}
		switch e.Server.State {
		case serverError:
			u.verb(e.Name, "%s %s", u.paint(red, "error"), e.Server.Error)
		case serverUnknown:
			u.verb(e.Name, "version unknown: hydrate once to record its version")
		case serverUpToDate:
			u.verb(e.Name, "up to date")
		default:
			changes := make([]hydrate.ItemChange, len(e.Server.Changes))
			for i, ch := range e.Server.Changes {
				changes[i] = hydrate.ItemChange{Op: hydrate.Op(ch.Op[0]), Kind: ch.Kind, Name: ch.Name}
			}
			u.items(e.Name, changes)
		}
	}
}

// pendingChanges lists what changed in env on the server since each of its
// targets in files was hydrated. unrecorded reports a target hydrated before
// versions were recorded.
func pendingChanges(ctx context.Context, hc *httpclient.Client, env string, files []*state.File) (
	changes []hydrate.ItemChange, unrecorded bool, err error) {
	current, err := fetchEnvVersion(ctx, hc, env)
	if err != nil {
		return nil, false, err
	}
	seen := map[hydrate.ItemChange]bool{}
	for _, f := range files {
		if f.EnvVersion == nil {
			return nil, true, nil
		}
		for _, ch := range versionChanges(f.EnvVersion, current) {
			// A folder holding picked items (hydrate --only) follows those alone.
			if len(f.Only) > 0 && !slices.Contains(f.Only, ch.Kind+"/"+ch.Name) {
				continue
			}
			if !seen[ch] {
				seen[ch] = true
				changes = append(changes, ch)
			}
		}
	}
	sortChanges(changes)
	return changes, false, nil
}

// loadAllWorkspaceStates enumerates <cwd>/.ach/<env>/state-<platform>.json
// across every per-environment subdir and returns the loaded *state.File set
// (skipping unreadable / wrong-schema files so one bad env never blocks the
// listing). An absent .ach/ yields an empty slice (→ "No resources
// installed"). A legacy flat .ach/state.json is ignored.
func loadAllWorkspaceStates(cwd string) ([]*state.File, error) {
	achRoot := filepath.Join(cwd, ".ach")
	dirents, err := os.ReadDir(achRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []*state.File
	for _, d := range dirents {
		if !d.IsDir() {
			continue
		}
		// Each env dir may hold several per-platform state-<platform>.json files;
		// load them all.
		paths, perr := state.ListStatePaths(cwd, d.Name(), false)
		if perr != nil {
			continue
		}
		for _, p := range paths {
			f, lerr := state.Load(p)
			if lerr != nil || f == nil {
				continue
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// buildStateEntryViews flattens a loaded state.File into the render view
// rows, deriving Kind from the owning bucket and Environment from
// f.Environment. A nil File (missing/fresh state) yields nil → the
// renderers emit their stable empty-state output. The bucket order
// mirrors state.WalkEntries (Instructions → Plugins → Artifacts →
// RuntimeFiles → Adapter.Files); the plugin inventory is a flat list over
// f.Plugins (D-25, no per-plugin grouping).
func buildStateEntryViews(f *state.File) []render.StateEntryView {
	if f == nil {
		return nil
	}
	env := f.Environment
	var out []render.StateEntryView
	appendBucket := func(kind string, entries []state.FileEntry) {
		for _, e := range entries {
			out = append(out, render.StateEntryView{
				Kind:        kind,
				Target:      e.Target,
				Environment: env,
				Source:      e.Source,
			})
		}
	}
	appendBucket("instruction", f.Instructions)
	appendBucket("plugin", f.Plugins)
	appendBucket("artifact", f.Artifacts)
	appendBucket("skill", f.Skills)
	appendBucket("runtime", f.RuntimeFiles)
	appendBucket("adapter", f.Adapter.Files)
	return out
}

// statusReport is what `environment status` shows. The text and the JSON
// both render from it.
type statusReport struct {
	Environments []*statusEnv `json:"environments"`
	// Context is nil in the global view, which describes no folder.
	Context *statusContext `json:"context"`
}

// statusEnv is one hydrated Environment.
type statusEnv struct {
	Name    string       `json:"name"`
	Scope   string       `json:"scope"`
	Targets []string     `json:"targets"`
	Items   []statusItem `json:"items"`
	// Edited lists the projected files changed since the last hydrate (a
	// missing file is not edited: the next hydrate re-creates it).
	Edited  []string    `json:"edited"`
	Context contextCost `json:"context"`
	// Server is nil until the server is asked.
	Server *statusServer           `json:"server"`
	Files  []render.StateEntryView `json:"files,omitempty"`
	states []*state.File
}

type statusItem struct {
	Kind    string   `json:"kind"`
	Name    string   `json:"name"`
	Targets []string `json:"targets"`
}

// statusServer is what changed in an Environment on the server since its last
// hydrate.
type statusServer struct {
	State   string         `json:"state"`
	Changes []statusChange `json:"changes"`
	Error   string         `json:"error"`
}

type statusChange struct {
	Op   string `json:"op"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// buildStatus reads what files record under cwd (or the home folder when
// global) into a report, with each Environment's file rows when withFiles.
func buildStatus(files []*state.File, cwd string, global, withFiles bool) (*statusReport, error) {
	toolRoot, scope := cwd, scopeProject
	if global {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, &exit.CodedError{Code: exit.General, Msg: fmt.Sprintf("resolve $HOME: %v", err), Wrapped: err}
		}
		toolRoot, scope = home, scopeGlobal
	}
	// Artifacts resolve against <achDir>/.. = <root>/.ach, as in the engine's
	// reconcile-vs-disk step.
	wsRoot := filepath.Join(toolRoot, ".ach")

	// The context total covers the whole folder, also when one Environment is shown.
	folder := files
	if !global {
		folder, _ = loadAllWorkspaceStates(cwd)
	}
	costs := environmentCosts(folder, toolRoot)

	report := &statusReport{Environments: []*statusEnv{}}
	byName := map[string]*statusEnv{}
	for _, f := range files {
		e := byName[f.Environment]
		if e == nil {
			e = &statusEnv{Name: f.Environment, Scope: scope, Targets: []string{}, Items: []statusItem{},
				Edited: []string{}, Context: costs[f.Environment]}
			byName[f.Environment] = e
			report.Environments = append(report.Environments, e)
		}
		e.states = append(e.states, f)
		if f.Adapter.ID != "" {
			e.Targets = append(e.Targets, f.Adapter.ID)
		}
		for _, it := range hydrate.ItemsOf(f) {
			i := slices.IndexFunc(e.Items, func(x statusItem) bool { return x.Kind == it.Kind && x.Name == it.Name })
			if i < 0 {
				i = len(e.Items)
				e.Items = append(e.Items, statusItem{Kind: it.Kind, Name: it.Name, Targets: []string{}})
			}
			if f.Adapter.ID != "" {
				e.Items[i].Targets = append(e.Items[i].Targets, f.Adapter.ID)
			}
		}
		edited := slices.Concat(editedFiles(f.Plugins, toolRoot), editedFiles(f.Skills, toolRoot),
			editedFiles(f.Instructions, toolRoot), editedFiles(f.Artifacts, wsRoot))
		for _, p := range edited {
			if rel, err := filepath.Rel(cwd, p); err == nil && !strings.HasPrefix(rel, "..") {
				p = rel
			}
			e.Edited = append(e.Edited, p)
		}
		if withFiles {
			e.Files = append(e.Files, buildStateEntryViews(f)...)
		}
	}
	envs := report.Environments
	sort.Slice(envs, func(i, j int) bool { return envs[i].Name < envs[j].Name })
	for _, e := range envs {
		sort.Strings(e.Targets)
		for i := range e.Items {
			sort.Strings(e.Items[i].Targets)
		}
	}
	if !global {
		// In the home folder, the folder's Environments are the global ones.
		var globalStates []*state.File
		home, err := os.UserHomeDir()
		if err == nil && !sameDir(home, toolRoot) {
			globalStates, _ = loadAllWorkspaceStates(home)
		}
		report.Context = contextTotal(folder, globalStates, toolRoot, home)
	}
	return report, nil
}

func sameDir(a, b string) bool {
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

// renderStatus prints the local part of a report: per Environment, its
// targets and scope, the installed items grouped by kind, its context cost and
// the files edited since the last hydrate; then the context cost of a session
// started in the folder, and every file row the report carries.
func renderStatus(u *ui, report *statusReport, cwd string, global bool) {
	if len(report.Environments) == 0 {
		where := filepath.Join(cwd, ".ach")
		if global {
			where = "the global scope ($HOME/.ach)"
		}
		_, _ = fmt.Fprintf(u.w,
			"No resources installed in %s; run `ach-cli environment hydrate <env>` (see `ach-cli environment list`)\n", where)
	}
	anyEdited := false
	var states []*state.File
	var files []render.StateEntryView
	for _, e := range report.Environments {
		u.verb("Environment", "%s (%s · %s)", e.Name, strings.Join(e.Targets, ", "), e.Scope)
		names := map[string][]string{}
		var kinds []string
		for _, it := range e.Items {
			if names[it.Kind] == nil {
				kinds = append(kinds, it.Kind)
			}
			names[it.Kind] = append(names[it.Kind], it.Name)
		}
		for _, k := range kinds {
			ns := names[k]
			more := ""
			if len(ns) > 6 {
				more = fmt.Sprintf("  (+%d)", len(ns)-6)
				ns = ns[:6]
			}
			u.verb("", "%s %-7s %s%s", u.paint(green, "✓"), k, strings.Join(ns, ", "), more)
		}
		if c := e.Context; c.total() > 0 {
			u.verb("", "%s %-7s ~%s tokens (%s)", u.paint(dim, "◦"), "context", tokens(c.total()), c.split())
		}
		for _, p := range e.Edited {
			u.verb("", "%s %-7s %s", u.paint(red, "!"), "edited", p)
		}
		anyEdited = anyEdited || len(e.Edited) > 0
		states = append(states, e.states...)
		files = append(files, e.Files...)
	}
	renderContextTotal(u, report.Context)
	if !global {
		if w := claudeTrustWarning(cwd, states); w != "" {
			u.verb("Warning", "%s", w)
		}
	}
	if anyEdited {
		u.verb("hint", "ach-cli environment hydrate --force  — discards local edits")
	}
	if len(files) > 0 {
		_, _ = fmt.Fprint(u.w, render.FormatStateList(files, true))
	}
}

// claudeTrustWarning names the native Claude Code plugins hydrated into dir
// when Claude Code does not trust dir, which drops them without a word; ""
// otherwise.
func claudeTrustWarning(dir string, files []*state.File) string {
	var names []string
	for _, f := range files {
		if f.Adapter.ID != claudeCodeID {
			continue
		}
		for _, e := range f.Plugins {
			if e.Merge == hydrate.MergeNative {
				names = append(names, e.Source)
			}
		}
	}
	if len(names) == 0 || !claudecode.FolderUntrusted(dir) {
		return ""
	}
	sort.Strings(names)
	return "Claude Code does not trust this folder, so it does not load " + strings.Join(slices.Compact(names), ", ") +
		": start claude here and accept the trust prompt"
}

// editedFiles returns the plain (non-merged) projected files whose on-disk
// content no longer matches the hash recorded at hydrate time.
func editedFiles(entries []state.FileEntry, root string) []string {
	var out []string
	for _, e := range entries {
		if e.Merge != "" && e.Merge != "replace" {
			continue
		}
		p := adapter.ResolveDest(root, e.Target)
		if h, err := hash.HashFile(p); err == nil && h != e.Hash {
			out = append(out, p)
		}
	}
	return out
}
