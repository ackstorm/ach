// SPDX-License-Identifier: Apache-2.0

package cmd

import (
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

// targetCost is the context cost of the files one target's state records
// under root.
func targetCost(f *state.File, root string) contextCost {
	var instructions, skillBytes int
	for _, e := range f.Instructions {
		if info, err := os.Stat(adapter.ResolveDest(root, e.Target)); err == nil {
			instructions += int(info.Size())
		}
	}
	var skills []string
	for _, e := range slices.Concat(f.Skills, f.Plugins) {
		p := adapter.ResolveDest(root, e.Target)
		switch {
		case e.Merge == hydrate.MergeNative:
			found, _ := filepath.Glob(filepath.Join(p, "skills", "*", "SKILL.md"))
			skills = append(skills, found...)
		case filepath.Base(p) == "SKILL.md":
			skills = append(skills, p)
		}
	}
	for _, p := range skills {
		body, err := os.ReadFile(p) // #nosec G304 — a SKILL.md ach-cli wrote
		if err != nil {
			continue
		}
		if fm, err := contentkit.ParseSkillFrontmatter(body); err == nil {
			skillBytes += len(fm.Name) + len(fm.Description)
		}
	}
	estimate := func(bytes int) int { return int(math.Round(float64(bytes) / bytesPerToken)) }
	return contextCost{estimate(instructions), estimate(skillBytes)}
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

// statusContext is what every session started in a folder loads, in
// estimated tokens: the folder's Environments plus the global ones.
type statusContext struct {
	Tokens  int            `json:"tokens"`
	Project int            `json:"project"`
	Global  map[string]int `json:"global"`
	// skills reports that a skill description is part of the figure.
	skills bool
}

func contextTotal(project, global map[string]contextCost) *statusContext {
	t := &statusContext{Global: map[string]int{}}
	var all contextCost
	for _, c := range project {
		t.Project += c.total()
		all = all.add(c)
	}
	for name, c := range global {
		t.Global[name] = c.total()
		all = all.add(c)
	}
	t.Tokens, t.skills = all.total(), all.skills > 0
	return t
}

// renderContextTotal prints t; nothing when it is nil or empty.
func renderContextTotal(u *ui, t *statusContext) {
	if t == nil || t.Tokens == 0 {
		return
	}
	u.verb("Context", "~%s tokens in every session started here", tokens(t.Tokens))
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
	if t.skills {
		_, _ = fmt.Fprintln(u.w, "* Note: a skill counts by its name and description; its body loads only when used")
	}
}
