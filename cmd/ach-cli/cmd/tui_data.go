// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/render"
	"github.com/ackstorm/ach/internal/cli/state"
)

// tuiEnv is one hydrated Environment of the status report, with what its
// context cost is made of.
type tuiEnv struct {
	*statusEnv
	costs []tuiItemCost // largest first
}

func (e tuiEnv) global() bool { return e.Scope == scopeGlobal }

type tuiItemCost struct {
	kind, name string
	tokens     int
}

// tuiDeps is everything the view reads or runs.
type tuiDeps struct {
	cwd string
	// installed is the hydrated Environments, global ones first, and what a
	// session started in the folder loads.
	installed func() ([]tuiEnv, *statusContext, error)
	// environments is the first request of a load: the Environments the user
	// may use, the profile that answered and the version warning, if any.
	environments func(ctx context.Context) (envs []render.EnvView, profile, warning string, err error)
	// check returns a copy of each Environment carrying the server's answer.
	check       func(ctx context.Context, envs []tuiEnv) ([]*statusEnv, error)
	describe    func(ctx context.Context, name string) (*render.HydrateView, error)
	mcpServers  func(ctx context.Context) ([]runtimeTarget, error)
	mcpTools    func(ctx context.Context, server string) ([]*mcp.Tool, error)
	detected    func() []string
	run         func(args []string) (string, error) // ach-cli <args>, output captured
	interactive func(args []string) *exec.Cmd       // ach-cli <args>, on this terminal
}

func newTUIDeps(cwd string) tuiDeps {
	self := func(args []string) *exec.Cmd { return tuiCommand(cwd, args) }
	return tuiDeps{
		cwd:       cwd,
		installed: func() ([]tuiEnv, *statusContext, error) { return tuiInstalled(cwd) },
		check:     tuiCheckEnvs,
		environments: func(ctx context.Context) ([]render.EnvView, string, string, error) {
			c, err := resolveCred(ctx, credFlags{})
			if err != nil {
				return nil, "", "", err
			}
			// The client prints its version warning once per process, on its
			// first response: the view owns the screen, so it lands here.
			var warning bytes.Buffer
			hc := newAPIClient(c.BaseURL, c.Bearer, envHTTPClient, false, &warning)
			envs, err := paginateEnvironments(ctx, hc, defaultEnvListLimit, false)
			first, _, _ := strings.Cut(strings.TrimSpace(warning.String()), "\n")
			return envs, c.ProfileName, strings.TrimPrefix(first, "warning: "), err
		},
		describe: func(ctx context.Context, name string) (*render.HydrateView, error) {
			c, err := resolveCred(ctx, credFlags{})
			if err != nil {
				return nil, err
			}
			return callHydrate(ctx, newAPIClient(c.BaseURL, c.Bearer, envHTTPClient, false, io.Discard), name)
		},
		mcpServers: func(ctx context.Context) ([]runtimeTarget, error) {
			c, err := resolveCred(ctx, credFlags{})
			if err != nil {
				return nil, err
			}
			return runtimeCatalog(ctx, c, false, "mcp")
		},
		mcpTools: func(ctx context.Context, server string) ([]*mcp.Tool, error) {
			c, err := resolveCred(ctx, credFlags{})
			if err != nil {
				return nil, err
			}
			return cachedMCPTools(ctx, c, false, server, false)
		},
		detected: func() []string {
			var ids []string
			for _, a := range adapter.Iter() {
				if m, err := a.Detect(cwd); err == nil && m.ID != "" && m.Confidence > 0 {
					ids = append(ids, m.ID)
				}
			}
			return ids
		},
		run: func(args []string) (string, error) {
			out, err := self(args).CombinedOutput()
			return string(out), err
		},
		interactive: self,
	}
}

// tuiCommand is ach-cli <args> run in cwd. The view names the Environment and
// the targets of every command itself, so the variables that stand in for
// them stay out of its environment.
func tuiCommand(cwd string, args []string) *exec.Cmd {
	exe, err := os.Executable()
	if err != nil {
		exe = os.Args[0]
	}
	c := exec.Command(exe, args...) // #nosec G204 — this binary, with arguments the view builds
	c.Dir = cwd
	c.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "ACH_ENVIRONMENT=") || strings.HasPrefix(kv, "ACH_TARGET=")
	})
	return c
}

// tuiInstalled reads the status report of the home folder and of cwd.
func tuiInstalled(cwd string) ([]tuiEnv, *statusContext, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}
	var out []tuiEnv
	var total *statusContext
	for _, global := range []bool{true, false} {
		root := cwd
		if global {
			root = home
		}
		files, err := loadAllWorkspaceStates(root)
		if err != nil {
			return nil, nil, err
		}
		report, err := buildStatus(files, cwd, global, true)
		if err != nil {
			return nil, nil, err
		}
		if !global {
			total = report.Context
		}
		// The home folder's Environments are the global ones.
		if !global && cwd == home {
			break
		}
		for _, e := range report.Environments {
			env := tuiEnv{statusEnv: e}
			for _, f := range e.states {
				if env.costs == nil && targetCost(f, root) == e.Context {
					env.costs = tuiItemCosts(f, root)
				}
			}
			out = append(out, env)
		}
	}
	return out, total, nil
}

// tuiItemCosts splits one target's context cost by instruction, skill and
// plugin, largest first.
func tuiItemCosts(f *state.File, root string) []tuiItemCost {
	var out []tuiItemCost
	add := func(kind string, entries []state.FileEntry, part func([]state.FileEntry) *state.File) {
		bySource := map[string][]state.FileEntry{}
		for _, e := range entries {
			bySource[e.Source] = append(bySource[e.Source], e)
		}
		for source, es := range bySource {
			if c := targetCost(part(es), root); c.total() > 0 {
				out = append(out, tuiItemCost{kind: kind, name: source, tokens: c.total()})
			}
		}
	}
	add("instruction", f.Instructions, func(es []state.FileEntry) *state.File { return &state.File{Instructions: es} })
	add("skill", f.Skills, func(es []state.FileEntry) *state.File { return &state.File{Skills: es} })
	add("plugin", f.Plugins, func(es []state.FileEntry) *state.File { return &state.File{Plugins: es} })
	sort.Slice(out, func(i, j int) bool {
		if out[i].tokens != out[j].tokens {
			return out[i].tokens > out[j].tokens
		}
		return out[i].name < out[j].name
	})
	return out
}

// tuiCheckEnvs asks the server what changed in each hydrated Environment.
func tuiCheckEnvs(ctx context.Context, envs []tuiEnv) ([]*statusEnv, error) {
	// checkServer records its answer on the Environment; the view is reading
	// the model's meanwhile.
	answers := make([]*statusEnv, len(envs))
	for i, e := range envs {
		answer := *e.statusEnv
		answers[i] = &answer
	}
	cmd := &cobra.Command{}
	cmd.SetContext(ctx)
	cmd.SetErr(io.Discard)
	asked := false
	// Past the credential, each Environment carries its own error.
	if err := checkServer(cmd, credFlags{}, answers, func() { asked = true }); err != nil && !asked {
		return nil, err
	}
	return answers, nil
}
