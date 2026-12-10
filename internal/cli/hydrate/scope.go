// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"slices"

	"github.com/ackstorm/ach/internal/cli/manifest"
	"github.com/ackstorm/ach/internal/cli/state"
)

// BuildScopedEmpty constructs the "new" state.File that the uninstall
// command (D-25/D-26) feeds to Sync as its set-difference target.
//
// Sync computes the to-delete set as the set-difference of prev's
// Targets minus newFile's Targets: a Target present in newFile SURVIVES,
// a Target absent from newFile is pruned. So to express "remove bucket
// X, keep bucket Y", the returned File must RETAIN the rows of bucket Y
// verbatim and leave bucket X empty. The returned File is therefore the
// scope-filtered SURVIVOR set, not the removal set.
//
// Scope semantics derive from the hydrate orchestrator's context/runtime
// split seam (commit.go:636-637), but INVERTED: this is the survivor set,
// so includeContext here means "context survives", which is the opposite
// of the forward orchestrator's "context is (re)hydrated" sense. The
// implemented derivation is:
//
//   - includeContext := onlyRuntime          (context survives only when removing runtime)
//   - removeRuntime  := onlyRuntime || includeRuntime
//
// where context buckets are Instructions/Plugins/Artifacts and runtime is
// RuntimeFiles + Adapter.Files. A bucket being REMOVED is left empty in
// the returned File; a bucket being RETAINED is copied through verbatim.
// The three flag combinations therefore map to:
//
//   - includeRuntime=true (full teardown): every bucket removed →
//     all-empty File → Sync prunes everything.
//   - default (both false, context-only): context removed, runtime
//     retained → returned File carries RuntimeFiles + Adapter.Files.
//   - onlyRuntime=true: runtime removed, context retained → returned
//     File carries Instructions/Plugins/Artifacts.
//
// The returned File always carries SchemaVersion "3" and prev's
// Environment/Profile so a subsequent state.Save round-trips a valid
// v2 document. The Adapter.ID is preserved whenever runtime survives
// (so the retained adapter section stays addressable). prev is never
// mutated — every retained slice is shallow-copied into a fresh File.
func BuildScopedEmpty(prev *state.File, includeRuntime, onlyRuntime bool) *state.File {
	out := &state.File{
		SchemaVersion: "3",
	}
	if prev == nil {
		return out
	}
	out.Environment = prev.Environment
	out.Profile = prev.Profile

	// includeContext: context buckets are RETAINED (only runtime is
	// being removed). removeRuntime: runtime buckets are REMOVED.
	includeContext := onlyRuntime
	removeRuntime := onlyRuntime || includeRuntime

	if includeContext {
		out.Instructions = slices.Clone(prev.Instructions)
		out.Plugins = slices.Clone(prev.Plugins)
		out.Artifacts = slices.Clone(prev.Artifacts)
		out.Skills = slices.Clone(prev.Skills)
	}
	if !removeRuntime {
		out.RuntimeFiles = slices.Clone(prev.RuntimeFiles)
		out.Adapter = state.AdapterSection{
			ID:    prev.Adapter.ID,
			Files: slices.Clone(prev.Adapter.Files),
		}
	}
	// A scoped removal keeps the picked list: without it the next hydrate
	// would install the whole Environment.
	if includeContext || !removeRuntime {
		out.Only = slices.Clone(prev.Only)
	}

	return out
}

// BuildItemRemoved returns prev minus the item — the survivor set
// `environment uninstall --only` feeds to Sync: its rows (plugin: Plugins
// where Source==name; skill: Skills where Source==name) or its entry in every
// adapter config (mcp, a2a), and its place in the picked list. Removing the
// last picked item removes everything: nothing of the Environment is left to
// hold. ok=false when prev did not hold the item. prev is never mutated.
func BuildItemRemoved(prev *state.File, it Item) (out *state.File, ok bool) {
	cp := *prev
	cp.SchemaVersion = "3"
	if it.isRuntime() {
		cp.Adapter.Files, ok = withoutServer(prev.Adapter.Files, it)
	} else {
		b := it.bucket(&cp)
		kept := slices.DeleteFunc(slices.Clone(*b), func(e state.FileEntry) bool { return it.owns(e, prev.Environment) })
		ok = len(kept) != len(*b)
		*b = kept
	}
	if i := slices.Index(prev.Only, it.Key()); i >= 0 {
		if len(prev.Only) == 1 {
			return BuildScopedEmpty(prev, true, false), true
		}
		cp.Only, ok = slices.Delete(slices.Clone(prev.Only), i, i+1), true
	}
	return &cp, ok
}

// serverName is the name the item's entry carries in a tool's MCP config: an
// A2A agent is listed by its MCP face, "a2a-<agent>".
func (it Item) serverName() string {
	if it.Kind == kindA2A {
		return "a2a-" + it.Name
	}
	return it.Name
}

// withoutServer returns the adapter rows minus the item's key; a row left
// with no key goes too. found reports whether any row held it.
func withoutServer(rows []state.FileEntry, it Item) (out []state.FileEntry, found bool) {
	for _, e := range rows {
		keys := slices.DeleteFunc(slices.Clone(e.Keys), func(k string) bool {
			name, ok := mcpServerNameFromKey(k)
			return ok && name == it.serverName()
		})
		if len(keys) == len(e.Keys) {
			out = append(out, e)
			continue
		}
		found = true
		if len(keys) > 0 {
			e.Keys = keys
			out = append(out, e)
		}
	}
	return out, found
}

// withServers returns the prior adapter section with the fresh render's keys
// added: an --only run writes one server and keeps the others' entries.
func withServers(prev, fresh state.AdapterSection) state.AdapterSection {
	out := state.AdapterSection{ID: fresh.ID, Files: slices.Clone(prev.Files)}
	for _, f := range fresh.Files {
		i := slices.IndexFunc(out.Files, func(e state.FileEntry) bool { return e.Target == f.Target })
		if i < 0 {
			out.Files = append(out.Files, f)
			continue
		}
		for _, k := range out.Files[i].Keys {
			if !slices.Contains(f.Keys, k) {
				f.Keys = append(f.Keys, k)
			}
		}
		slices.Sort(f.Keys)
		out.Files[i] = f
	}
	return out
}

// pickItems returns the manifest cut down to the items in only ("kind/name",
// matched on a ref's name or id). Instructions and artifacts are never picked;
// models are not items and stay.
func pickItems(m *manifest.Manifest, only []string) *manifest.Manifest {
	pick := func(kind string, refs []manifest.ContentRef) []manifest.ContentRef {
		return slices.DeleteFunc(slices.Clone(refs), func(r manifest.ContentRef) bool {
			return !slices.Contains(only, kind+"/"+r.Name) && !slices.Contains(only, kind+"/"+r.ID)
		})
	}
	out := *m
	if m.Context != nil {
		c := *m.Context
		c.Instructions, c.Artifacts = nil, nil
		c.Plugins, c.Skills = pick(kindPlugin, c.Plugins), pick(kindSkill, c.Skills)
		out.Context = &c
	}
	if m.Runtime != nil {
		r := *m.Runtime
		r.MCPServers, r.A2AAgents = pick(kindMCP, r.MCPServers), pick(kindA2A, r.A2AAgents)
		out.Runtime = &r
	}
	return &out
}

// owns reports whether state row e belongs to the item: its Source is the
// item's name or — for a skill de-collided across environments (see
// projectSkills) — "<env>-<name>".
func (it Item) owns(e state.FileEntry, env string) bool {
	return e.Source == it.Name || (it.Kind == kindSkill && e.Source == env+"-"+it.Name)
}

// bucket returns the item's state bucket in f.
func (it Item) bucket(f *state.File) *[]state.FileEntry {
	if it.Kind == kindSkill {
		return &f.Skills
	}
	return &f.Plugins
}
