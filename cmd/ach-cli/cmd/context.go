// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/hydrate"
	"github.com/ackstorm/ach/internal/cli/state"
	"github.com/ackstorm/ach/internal/contentkit"
)

// bytesPerToken is the measured size of one token of Markdown instructions.
const bytesPerToken = 2.7

// contextCost is what a tool loads into every session, in estimated tokens:
// instruction files in full, and the name and description of each skill.
type contextCost struct{ instructions, skills int }

func (c contextCost) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Tokens       int `json:"tokens"`
		Instructions int `json:"instructions"`
		Skills       int `json:"skills"`
	}{c.total(), c.instructions, c.skills})
}

func (c contextCost) total() int { return c.instructions + c.skills }

func (c contextCost) add(o contextCost) contextCost {
	return contextCost{c.instructions + o.instructions, c.skills + o.skills}
}

// split names the non-empty parts of c.
func (c contextCost) split() string {
	var parts []string
	if c.instructions > 0 {
		parts = append(parts, "instructions "+tokens(c.instructions))
	}
	if c.skills > 0 {
		parts = append(parts, "skill descriptions "+tokens(c.skills))
	}
	return strings.Join(parts, ", ")
}

// tokens renders a token count.
func tokens(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%.1fk", float64(n)/1000)
}

// loaded is what a tool loads from one file in every session: an instruction
// or a rule in full, or the name and description of a skill.
type loaded struct {
	bytes int
	skill bool
}

// targetFiles returns, by absolute path, what the tool of one target's state
// loads in every session from the files the state records under root.
func targetFiles(f *state.File, root string) map[string]loaded {
	out := map[string]loaded{}
	abs := func(p string) string {
		if a, err := filepath.Abs(p); err == nil {
			return a
		}
		return p
	}
	full := func(p string) {
		if info, err := os.Stat(p); err == nil {
			out[abs(p)] = loaded{bytes: int(info.Size())}
		}
	}
	for _, e := range f.Instructions {
		full(adapter.ResolveDest(root, e.Target))
	}
	// Claude Code loads every Markdown file under its rules folder, and a
	// plugin's rules land there.
	var rules []string
	if f.Adapter.ID == claudeCodeID {
		for _, dir := range []string{".claude/rules", adapter.RemapGlobalPath(claudeCodeID, root, ".claude/rules")} {
			rules = append(rules, adapter.ResolveDest(root, dir)+string(filepath.Separator))
		}
	}
	var skills []string
	isRule := func(p string) bool {
		under := func(dir string) bool { return strings.HasPrefix(p, dir) }
		return filepath.Ext(p) == ".md" && slices.ContainsFunc(rules, under)
	}
	for _, e := range slices.Concat(f.Skills, f.Plugins) {
		p := adapter.ResolveDest(root, e.Target)
		switch {
		case e.Merge == hydrate.MergeNative:
			found, _ := filepath.Glob(filepath.Join(p, "skills", "*", "SKILL.md"))
			skills = append(skills, found...)
		case filepath.Base(p) == "SKILL.md":
			skills = append(skills, p)
		case isRule(p):
			full(p)
		}
	}
	for _, p := range skills {
		body, err := os.ReadFile(p) // #nosec G304 — a SKILL.md ach-cli wrote
		if err != nil {
			continue
		}
		if fm, err := contentkit.ParseSkillFrontmatter(body); err == nil {
			out[abs(p)] = loaded{bytes: len(fm.Name) + len(fm.Description), skill: true}
		}
	}
	return out
}

// costOf adds up files, skipping and recording the paths in seen so a file
// several Environments record counts once.
func costOf(files map[string]loaded, seen map[string]bool) contextCost {
	var instructions, skills int
	for p, l := range files {
		if seen[p] {
			continue
		}
		seen[p] = true
		if l.skill {
			skills += l.bytes
		} else {
			instructions += l.bytes
		}
	}
	estimate := func(bytes int) int { return int(math.Round(float64(bytes) / bytesPerToken)) }
	return contextCost{estimate(instructions), estimate(skills)}
}

// targetCost is the context cost of the files one target's state records
// under root.
func targetCost(f *state.File, root string) contextCost {
	return costOf(targetFiles(f, root), map[string]bool{})
}

// environmentCosts returns the context cost of each Environment in files. A
// session runs one tool, so an Environment hydrated for several counts as its
// most expensive target.
func environmentCosts(files []*state.File, root string) map[string]contextCost {
	out := map[string]contextCost{}
	for _, f := range files {
		if c := targetCost(f, root); c.total() > out[f.Environment].total() {
			out[f.Environment] = c
		}
	}
	return out
}

// statusContext is what a session started in a folder loads, in estimated
// tokens, for the folder's tool that loads the most: the folder's Environments
// plus the global ones, each file once.
type statusContext struct {
	Target  string         `json:"target"`
	Tokens  int            `json:"tokens"`
	Project int            `json:"project"`
	Global  map[string]int `json:"global"`
	// MCPServers counts the servers those Environments install; their tools are
	// not part of Tokens.
	MCPServers statusServers `json:"mcp_servers"`
	// skills reports that a skill description is part of the figure.
	skills bool
}

// statusServers counts MCP servers, a global one only when the folder does not
// install it too.
type statusServers struct {
	Project int `json:"project"`
	Global  int `json:"global"`
}

func (s statusServers) total() int { return s.Project + s.Global }

// countServers counts the MCP servers, A2A agents included, that files install
// for target, skipping and recording the names in seen.
func countServers(files []*state.File, target string, seen map[string]bool) int {
	n := 0
	for _, f := range files {
		if f.Adapter.ID != target {
			continue
		}
		for _, it := range hydrate.ItemsOf(f) {
			if (it.Kind == kindMCP || it.Kind == a2aKind) && !seen[it.Name] {
				seen[it.Name] = true
				n++
			}
		}
	}
	return n
}

// contextTotal returns the statusContext of the states recorded under root
// (project) and under home (global), for the folder's own tools, or the global
// ones when the folder has none. Of several, the one that loads the most.
func contextTotal(project, global []*state.File, root, home string) *statusContext {
	best := &statusContext{Global: map[string]int{}}
	var targets []string
	files := project
	if len(files) == 0 {
		files = global
	}
	for _, f := range files {
		if !slices.Contains(targets, f.Adapter.ID) {
			targets = append(targets, f.Adapter.ID)
		}
	}
	sort.Strings(targets)
	for _, target := range targets {
		t := &statusContext{Target: target, Global: map[string]int{}}
		seen := map[string]bool{}
		for _, c := range targetCosts(project, root, target, seen) {
			t.Project += c.total()
			t.skills = t.skills || c.skills > 0
		}
		t.Tokens = t.Project
		for name, c := range targetCosts(global, home, target, seen) {
			t.Global[name] = c.total()
			t.Tokens += c.total()
			t.skills = t.skills || c.skills > 0
		}
		servers := map[string]bool{}
		t.MCPServers.Project = countServers(project, target, servers)
		t.MCPServers.Global = countServers(global, target, servers)
		if cmp.Or(cmp.Compare(t.Tokens, best.Tokens), cmp.Compare(t.MCPServers.total(), best.MCPServers.total())) > 0 {
			best = t
		}
	}
	return best
}

// targetCosts returns what target loads from each Environment in files. A
// file several Environments record counts for the first of them by name.
func targetCosts(files []*state.File, root, target string, seen map[string]bool) map[string]contextCost {
	files = slices.Clone(files)
	sort.SliceStable(files, func(i, j int) bool { return files[i].Environment < files[j].Environment })
	out := map[string]contextCost{}
	for _, f := range files {
		if f.Adapter.ID == target {
			out[f.Environment] = out[f.Environment].add(costOf(targetFiles(f, root), seen))
		}
	}
	return out
}

// renderContextTotal prints t; nothing when it is nil or empty.
func renderContextTotal(u *ui, t *statusContext) {
	if t == nil {
		return
	}
	servers := t.MCPServers
	if t.Tokens > 0 {
		uncounted := ""
		if servers.total() > 0 {
			uncounted = ", MCP servers not counted"
		}
		u.verb("Context", "~%s tokens in every session started here%s", tokens(t.Tokens), uncounted)
	}
	var names []string
	for name, n := range t.Global {
		if n > 0 {
			names = append(names, name+" "+tokens(n))
		}
	}
	sort.Strings(names)
	if len(names) > 0 {
		line := fmt.Sprintf("%s global (%s)", tokens(t.Tokens-t.Project), strings.Join(names, ", "))
		if t.Project > 0 {
			line = tokens(t.Project) + " this folder + " + line
		}
		u.verb("", "%s", line)
	}
	if n := servers.total(); n > 0 {
		u.verb("MCP", "%s: %d this folder + %d global", countNoun(n, "server", "servers"), servers.Project, servers.Global)
	}
	if t.skills {
		_, _ = fmt.Fprintln(u.w, "* Note: a skill counts by its name and description; its body loads only when used")
	}
}
